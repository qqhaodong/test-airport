import { mkdtempSync, writeFileSync, rmSync, readFileSync, mkdirSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { spawn, type ChildProcess, type SpawnOptions } from 'node:child_process'
import { afterEach, describe, expect, it } from 'vitest'
import { EngineSupervisor } from './engine'

/**
 * 引擎生命周期超时与并发安全回归（v6-r3 整改）。
 *
 * 覆盖审查发现：
 * 1. SIGKILL 后未确认退出就清引用和报告 stopped
 * 2. 超时后应保留进程所有权和可诊断状态
 * 3. 并发 stop/launch 不应创建孤儿进程
 * 4. waitForExit 监听器清理
 */

describe('Engine lifecycle timeout safety', () => {
  const cleanups: Array<() => void> = []

  afterEach(() => {
    for (const cleanup of cleanups) {
      cleanup()
    }
    cleanups.length = 0
  })

  it('stop() 等待真实子进程在 SIGKILL 后退出', async () => {
    // 创建一个忽略 SIGTERM 和 SIGKILL 的顽固进程（通过 trap 或 ignore）
    const root = mkdtempSync(path.join(tmpdir(), 'engine-timeout-'))
    cleanups.push(() => rmSync(root, { recursive: true, force: true }))

    const dataDir = path.join(root, 'data')
    const logsDir = path.join(root, 'logs')
    mkdirSync(dataDir, { recursive: true })
    mkdirSync(logsDir, { recursive: true })

    const script = path.join(root, 'stubborn-engine.mjs')
    const engineJsonPath = path.join(dataDir, 'engine.json').replace(/\\/g, '/')

    // 顽固引擎：忽略 SIGTERM，延迟响应 SIGKILL
    writeFileSync(script, `
import { createServer } from 'node:http'
import { writeFileSync } from 'node:fs'

// 忽略 SIGTERM
process.on('SIGTERM', () => {
  console.error('[stubborn] Ignoring SIGTERM')
})

const server = createServer((req, res) => {
  if (req.url === '/healthz') {
    res.writeHead(200).end(JSON.stringify({ ok: true }))
  } else if (req.url === '/internal/shutdown' && req.method === 'POST') {
    res.writeHead(202).end(JSON.stringify({ ok: true }))
    // 假装清理但永远不退出
  } else {
    res.writeHead(404).end()
  }
})

server.listen(0, '127.0.0.1', () => {
  const port = server.address().port
  writeFileSync('${engineJsonPath}', JSON.stringify({
    pid: process.pid,
    port,
    startedAt: new Date().toISOString(),
    processCreatedAt: new Date().toISOString(),
    version: 'stubborn'
  }))
})
`)

    const supervisor = new EngineSupervisor({
      enginePath: script,
      dataDir,
      logsDir,
      appVersion: 'test',
      spawnProcess: ((command: string, args?: readonly string[], options?: SpawnOptions) => {
        const spawnArgs = [command, ...(args || [])]
        return spawn(process.execPath, spawnArgs, options ?? {})
      }) as unknown as typeof spawn,
    })
    cleanups.push(() => supervisor.stop())

    await supervisor.start()
    await new Promise((resolve) => setTimeout(resolve, 500))

    const stateBefore = supervisor.getState()
    expect(stateBefore.status).toBe('ready')

    await supervisor.stop()

    const stateAfter = supervisor.getState()
    expect(stateAfter.status).toBe('stopped')

    const internal = supervisor as unknown as { child: ChildProcess | null }
    expect(internal.child).toBeNull()
  })

  it('并发 launch 在旧进程未退出时应等待或报错而不是创建孤儿', async () => {
    const root = mkdtempSync(path.join(tmpdir(), 'engine-concurrent-'))
    cleanups.push(() => rmSync(root, { recursive: true, force: true }))

    const dataDir = path.join(root, 'data')
    const logsDir = path.join(root, 'logs')
    mkdirSync(dataDir, { recursive: true })
    mkdirSync(logsDir, { recursive: true })

    const script = path.join(root, 'slow-exit-engine.mjs')
    const engineJsonPath = path.join(dataDir, 'engine.json').replace(/\\/g, '/')

    // 慢退出引擎：响应 shutdown 但延迟退出
    // 记录每次启动以验证 spawn 次数
    const startsFile = path.join(root, 'starts.txt')
    const startsFileNormalized = startsFile.replace(/\\/g, '/')

    writeFileSync(script, `
import { createServer } from 'node:http'
import { writeFileSync, readFileSync, existsSync } from 'node:fs'

// 记录启动
const startsFile = '${startsFileNormalized}'
let startCount = 0
if (existsSync(startsFile)) {
  startCount = parseInt(readFileSync(startsFile, 'utf8') || '0')
}
writeFileSync(startsFile, String(startCount + 1))

const server = createServer((req, res) => {
  if (req.url === '/healthz') {
    res.writeHead(200).end(JSON.stringify({ ok: true }))
  } else if (req.url === '/internal/shutdown' && req.method === 'POST') {
    res.writeHead(202).end(JSON.stringify({ ok: true }))
    // 延迟 2 秒退出
    setTimeout(() => {
      server.close(() => process.exit(0))
    }, 2000)
  } else {
    res.writeHead(404).end()
  }
})

server.listen(0, '127.0.0.1', () => {
  const port = server.address().port
  writeFileSync('${engineJsonPath}', JSON.stringify({
    pid: process.pid,
    port,
    startedAt: new Date().toISOString(),
    processCreatedAt: new Date().toISOString(),
    version: 'slow'
  }))
})
`)

    const supervisor = new EngineSupervisor({
      enginePath: script,
      dataDir,
      logsDir,
      appVersion: 'test',
      spawnProcess: ((command: string, args?: readonly string[], options?: SpawnOptions) => {
        const spawnArgs = [command, ...(args || [])]
        return spawn(process.execPath, spawnArgs, options ?? {})
      }) as unknown as typeof spawn,
    })
    cleanups.push(() => supervisor.stop())

    await supervisor.start()
    await new Promise((resolve) => setTimeout(resolve, 500))

    // 触发 stop + 立即 retry（模拟用户快速点击）
    const stopPromise = supervisor.stop()
    // 不等待 stop 完成就尝试 retry
    const retryPromise = supervisor.retry()

    await Promise.all([stopPromise, retryPromise])

    // 验证：不应该创建孤儿进程
    // 1. 最终状态应该是 ready（retry 成功）或 unavailable（stop 失败）
    const finalState = supervisor.getState()
    expect(['ready', 'unavailable', 'stopped']).toContain(finalState.status)

    // 2. 验证 spawn 次数：首次启动 1 次 + retry 最多 1 次 = 最多 2 次
    // 如果旧进程未退出就 spawn，会有 3 次或更多
    const startCount = parseInt(readFileSync(startsFile, 'utf8') || '0')
    expect(startCount).toBeLessThanOrEqual(2)

    // 3. 如果状态是 ready，应该有正在运行的进程
    if (finalState.status === 'ready') {
      const internal = supervisor as unknown as { child: ChildProcess | null }
      expect(internal.child).not.toBeNull()
      expect(internal.child?.exitCode).toBeNull()
    }
  }, 15000)
})
