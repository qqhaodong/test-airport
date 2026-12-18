import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync, mkdirSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { spawn, type SpawnOptions } from 'node:child_process'
import { afterEach, describe, expect, it } from 'vitest'
import { EngineSupervisor } from './engine'

/**
 * 引擎停机时序的真实行为回归（托盘退出专项 attempt2 / rework1）。
 *
 * 监督核实点：Electron 旧实现在 /internal/shutdown 后只等 3 秒就 SIGTERM、再
 * 1 秒 SIGKILL，而引擎侧 stopActiveRuns 的活动任务清理上限是 **8 秒**（含内核
 * 进程组回收）。慢清理时引擎会被 SIGKILL 中断——它的内核子进程（Setpgid 独立
 * 进程组）从此无人回收（孤儿内核）。
 *
 * 这里不用 mock：假引擎是**真实子进程**（node 脚本经 shell 包装），真实监听
 * 端口、写真实握手（pid+port 必须与子进程一致）、真实处理 /internal/shutdown、
 * 真实地「清理 N 毫秒」后才退出。断言 supervisor.stop() 到底等了它、还是把它
 * 强杀了——判据是「清理完成标记文件」是否出现。
 *
 * 反向场景也钉住：清理超过上限时，兜底必须真的 terminate（不能无限等待）。
 */

const GRACEFUL_CLEANUP_MS = 5000
const STUCK_CLEANUP_MS = 15_000

function buildFakeEngineSource(): string {
  return `import { createServer } from 'node:http'
import { writeFileSync, appendFileSync, existsSync, unlinkSync } from 'node:fs'

const dataDir = process.argv[2]
const cleanupMs = Number(process.argv[3])
const markerPath = process.argv[4]
const handshakePath = dataDir + '/engine.json'
const spawnPidsPath = dataDir + '/spawn-pids'
const token = process.env.IPCHECK_TOKEN ?? ''

// Task 11：spawn 一刻就记下精确 PID，供测试证明「临时根删除前已退出」。
try {
  appendFileSync(spawnPidsPath, process.pid + '\\n')
} catch {}

if (existsSync(markerPath)) unlinkSync(markerPath)

const server = createServer((req, res) => {
  const auth = req.headers.authorization ?? ''
  if (auth !== 'Bearer ' + token) {
    res.writeHead(401).end(JSON.stringify({ error: 'unauthorized' }))
    return
  }
  if (req.url === '/healthz') {
    res.writeHead(200, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ ok: true }))
    return
  }
  if (req.url === '/internal/shutdown' && req.method === 'POST') {
    res.writeHead(202, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ ok: true }))
    // 真实地占用清理窗口：期间被 SIGTERM/SIGKILL 的话标记不会出现。
    setTimeout(() => {
      writeFileSync(markerPath, String(Date.now()))
      server.close(() => process.exit(0))
    }, cleanupMs)
    return
  }
  res.writeHead(404).end()
})

server.listen(0, '127.0.0.1', () => {
  const port = server.address().port
  writeFileSync(handshakePath, JSON.stringify({ pid: process.pid, port, startedAt: new Date().toISOString(), version: 'fake' }))
})
`
}

interface Harness {
  supervisor: EngineSupervisor
  dataDir: string
  markerPath: string
}

async function startFakeEngine(cleanupMs: number): Promise<Harness> {
  const root = mkdtempSync(path.join(tmpdir(), 'ipcheck-engine-stop-'))
  const dataDir = path.join(root, 'data')
  const logsDir = path.join(root, 'logs')
  mkdirSync(dataDir, { recursive: true })
  mkdirSync(logsDir, { recursive: true })

  const markerPath = path.join(root, 'cleanup-done.marker')
  const script = path.join(root, 'fake-engine.mjs')
  writeFileSync(script, buildFakeEngineSource())
  const supervisor = new EngineSupervisor({
    enginePath: script,
    dataDir,
    logsDir,
    appVersion: '0.0.0-test',
    spawnProcess: ((command: string, args?: readonly string[], options?: SpawnOptions) => {
      const baseArgs = [command, dataDir, String(cleanupMs), markerPath]
      const spawnArgs = args ? [...baseArgs, ...args] : baseArgs
      return spawn(process.execPath, spawnArgs, options ?? {})
    }) as unknown as typeof spawn,
  })
  await supervisor.start()
  expect(supervisor.getState().status).toBe('ready')
  return { supervisor, dataDir, markerPath }
}

describe('EngineSupervisor.stop 停机时序（真实子进程）', () => {
  let harness: Harness | null = null

  afterEach(async () => {
    if (!harness) return
    // Task 11：临时根删除**之前**证明本 harness spawn 的精确 PID 已退出
    //（优雅路径=引擎自己退完；超限路径=SIGKILL 兜底之后必须真死）。
    try {
      const spawned = readFileSync(path.join(harness.dataDir, 'spawn-pids'), 'utf8')
        .split('\n')
        .map((line) => line.trim())
        .filter((line) => line !== '')
        .map(Number)
      expect(spawned.length).toBeGreaterThan(0)
      const alive: number[] = []
      for (const pid of spawned) {
        try {
          process.kill(pid, 0)
          alive.push(pid)
        } catch (error) {
          if ((error as NodeJS.ErrnoException).code !== 'ESRCH') alive.push(pid)
        }
      }
      expect(alive).toEqual([])
    } finally {
      const root = path.dirname(harness.dataDir)
      rmSync(root, { recursive: true, force: true })
      expect(existsSync(root)).toBe(false)
      harness = null
    }
  })

  it('清理 5 秒的引擎：stop 必须等它优雅退出，不得 SIGTERM/SIGKILL 中断', { timeout: 40_000 }, async () => {
    harness = await startFakeEngine(GRACEFUL_CLEANUP_MS)
    const startedAt = Date.now()
    await harness.supervisor.stop()
    const elapsed = Date.now() - startedAt

    // 引擎自己跑完了清理并退出：标记存在、耗时覆盖整个清理窗口。
    // 旧实现（等 3 秒就 SIGTERM）会把 5 秒的清理拦腰杀断，标记不会出现。
    expect(existsSync(harness.markerPath)).toBe(true)
    expect(elapsed).toBeGreaterThanOrEqual(GRACEFUL_CLEANUP_MS)
    expect(harness.supervisor.getState().status).toBe('stopped')
  })

  it('清理超过上限：兜底 terminate 必须生效，不能无限等待', { timeout: 40_000 }, async () => {
    // 15 秒清理 > 9 秒优雅等待 + 2 秒 SIGTERM 等待：SIGKILL 兜底必须终止它。
    harness = await startFakeEngine(STUCK_CLEANUP_MS)
    const startedAt = Date.now()
    await harness.supervisor.stop()
    const elapsed = Date.now() - startedAt

    // 被兜底终止：标记不可能出现（清理没跑完）；总耗时被上限封住。
    expect(existsSync(harness.markerPath)).toBe(false)
    expect(elapsed).toBeLessThan(20_000)
    expect(harness.supervisor.getState().status).toBe('stopped')
  })
})
