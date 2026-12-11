import { existsSync, mkdtempSync, readFileSync, rmSync, statSync, writeFileSync, mkdirSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { spawn, type SpawnOptions } from 'node:child_process'
import { afterEach, describe, expect, it } from 'vitest'
import type { EngineState } from '@ipcheck/contracts'
import { EngineSupervisor } from './engine'

/**
 * 引擎恢复与日志权限的真实行为回归（Task 6：M3 / m10）。
 *
 * 覆盖三条当前实现做不到的事：
 * 1. **首次启动失败也要有界自动恢复**——旧实现一旦 `!everReady` 就直接
 *    unavailable，用户只能重启应用；这里要求真的重试（真实子进程）。
 * 2. **恢复有上限**：次数耗尽后如实失败，并给出 `canRetry`，支持手动 `retry()`。
 * 3. **日志权限 0700 / 0600**：旧实现 `mkdirSync(logsDir)` 与默认
 *    `createWriteStream` 得到的是 0755 / 0644，同机其他账号可读引擎日志。
 *
 * 假引擎是真子进程：真的监听端口、真的写握手、真的按次数失败/恢复。
 */

function buildFakeEngineSource(): string {
  return `import { appendFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'

const dataDir = process.argv[2]
const counterPath = process.argv[3]
const failTimes = Number(process.argv[4])
const mode = process.argv[5] ?? 'normal' // normal | silent
const healPath = dataDir + '/heal'
const handshakePath = dataDir + '/engine.json'
const pidsPath = dataDir + '/pids'
const spawnPidsPath = dataDir + '/spawn-pids'
const token = process.env.IPCHECK_TOKEN ?? ''

// Task 11：每次 spawn（含故意失败的尝试）都先记下自己的精确 PID——
// 失败路径在 /pids 里不留痕（server.listen 之前就退出），没有这份记录
// 就无法证明「失败尝试的子进程也退干净了」。
try {
  appendFileSync(spawnPidsPath, process.pid + '\\n')
} catch {}

let attempts = 0
try {
  attempts = Number(readFileSync(counterPath, 'utf8'))
} catch {
  attempts = 0
}
attempts += 1
writeFileSync(counterPath, String(attempts))

// 前 failTimes 次启动故意失败（模拟首次启动时内核/目录还没就绪）；
// 写入 heal 标记后立即恢复，用于验证手动重试。
if (!existsSync(healPath) && attempts <= failTimes) {
  process.stderr.write('fake engine: failing on purpose #' + attempts + '\\n')
  process.exit(3)
}

// silent 模式：进程活着、端口也听了，但握手迟迟不写出——模拟「握手超时但
// 子进程没死」。它故意忽略 SIGTERM：只有 SIGKILL 能杀掉。用于验证看护器在
// 握手超时后有界终止（SIGTERM → 等 → SIGKILL）并等到进程真正退出。
if (mode === 'silent') {
  process.on('SIGTERM', () => {
    process.stderr.write('fake engine: ignoring SIGTERM\\n')
  })
}

const server = createServer((req, res) => {
  const auth = req.headers.authorization ?? ''
  if (auth !== 'Bearer ' + token) {
    res.writeHead(401).end('{}')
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
    // 400ms 后才退出：给「retry 与 stop 并发」留出可观察的竞态窗口
    //（stop 在等退出时，retry 的 launch 可能已经 spawn 出第二个引擎）。
    setTimeout(() => process.exit(0), 400)
    return
  }
  res.writeHead(404).end('{}')
})

server.listen(0, '127.0.0.1', () => {
  // 每次成功启动都记下 pid：测试据此断言「没有留下活着的引擎」。
  appendFileSync(pidsPath, process.pid + '\\n')
  const writeHandshake = () => {
    writeFileSync(
      handshakePath,
      JSON.stringify({ pid: process.pid, port: server.address().port, startedAt: new Date().toISOString(), version: 'fake' }),
    )
  }
  if (mode !== 'silent') {
    writeHandshake()
    return
  }
  // silent：等测试写入 write-handshake 标记后再握手（用于验证手动 retry 能恢复）。
  const poll = setInterval(() => {
    if (existsSync(dataDir + '/write-handshake')) {
      clearInterval(poll)
      writeHandshake()
    }
  }, 25)
})
`
}

interface Harness {
  supervisor: EngineSupervisor
  root: string
  dataDir: string
  logsDir: string
  counterPath: string
}

function makeHarness(
  failTimes: number,
  backoffMs: number[],
  mode: 'normal' | 'silent' = 'normal',
  handshakeTimeoutMs?: number,
): Harness {
  const root = mkdtempSync(path.join(tmpdir(), 'ipcheck-engine-recovery-'))
  const dataDir = path.join(root, 'data')
  const logsDir = path.join(root, 'logs')
  mkdirSync(dataDir, { recursive: true })
  mkdirSync(logsDir, { recursive: true })
  const counterPath = path.join(root, 'attempts.txt')
  const script = path.join(root, 'fake-engine.mjs')
  writeFileSync(script, buildFakeEngineSource())
  const supervisor = new EngineSupervisor({
    enginePath: script,
    dataDir,
    logsDir,
    appVersion: '0.0.0-test',
    backoffMs,
    handshakeTimeoutMs,
    spawnProcess: ((command: string, args?: readonly string[], options?: SpawnOptions) => {
      const baseArgs = [command, dataDir, counterPath, String(failTimes), mode]
      const spawnArgs = args ? [...baseArgs, ...args] : baseArgs
      return spawn(process.execPath, spawnArgs, options ?? {})
    }) as unknown as typeof spawn,
  })
  return { supervisor, root, dataDir, logsDir, counterPath }
}

async function waitForStatus(
  supervisor: EngineSupervisor,
  wanted: EngineState['status'],
  timeoutMs = 8000,
): Promise<EngineState> {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    const state = supervisor.getState()
    if (state.status === wanted) return state
    await new Promise((resolve) => setTimeout(resolve, 20))
  }
  throw new Error(`等待引擎进入 ${wanted} 超时，当前 ${JSON.stringify(supervisor.getState())}`)
}

describe('EngineSupervisor 首次启动恢复（真实子进程）', () => {
  let harness: Harness | null = null

  afterEach(async () => {
    if (!harness) return
    await harness.supervisor.stop().catch(() => undefined)
    // Task 11：临时根删除**之前**，本 harness spawn 的每个精确 PID（含失败
    // 与被终止的尝试）都必须已退出；随后确认临时根真的被删掉。
    await assertSpawnedPidsExitedBeforeRootRemoval(harness)
    rmSync(harness.root, { recursive: true, force: true })
    expect(existsSync(harness.root)).toBe(false)
    harness = null
  })

  it('首次启动失败要有界自动恢复，最终 ready 且重试计数真实累加', { timeout: 30_000 }, async () => {
    // 前两次失败、第三次成功：旧实现会停在 unavailable，永远起不来。
    harness = makeHarness(2, [20, 20, 20])
    await harness.supervisor.start()

    // start() 只等首次尝试；恢复由后台退避调度，这里等它真的就绪。
    const state = await waitForStatus(harness.supervisor, 'ready')
    expect(state.restarts).toBeGreaterThanOrEqual(2)
    expect(readFileSync(harness.counterPath, 'utf8')).toBe('3')
  })

  it('恢复次数耗尽后如实失败、给出 canRetry，手动 retry 能恢复且不重置计数', { timeout: 30_000 }, async () => {
    harness = makeHarness(999, [10, 10, 10])
    await harness.supervisor.start()

    const failed = await waitForStatus(harness.supervisor, 'unavailable')
    expect(failed.canRetry).toBe(true)
    expect(failed.detail ?? '').toContain('自动恢复')

    const restartsBeforeRetry = failed.restarts
    // 修好引擎（真实文件标记）后手动重试：必须真的重新拉起。
    writeFileSync(path.join(harness.dataDir, 'heal'), '1')
    await harness.supervisor.retry()

    const recovered = await waitForStatus(harness.supervisor, 'ready')
    expect(recovered.canRetry).toBeFalsy()
    // 计数只增不减：手动重试不能把恢复次数清零冒充「第一次」。
    expect(recovered.restarts).toBeGreaterThanOrEqual(restartsBeforeRetry)

    // Task 11 根因修复钉死：恢复只对真实失败入账一次——初始 1 次 + 自动恢复
    // 3 次 + 手动 retry 1 次 = 5 次 spawn，counter 与 spawn-pids 必须一致。
    // 旧实现的双重入账会让这两个数字变少（预算提前耗尽）且互相矛盾。
    expect(readFileSync(harness.counterPath, 'utf8')).toBe('5')
    expect(recordedSpawnPids(harness.dataDir)).toHaveLength(5)
    // 4 次失败尝试此刻必须全部退出；现任引擎仍在服役，由 afterEach 的
    // stop + 「全部 spawn PID 已退出」断言收尾。
    const currentPid = recordedPids(harness.dataDir).at(-1)
    expect(currentPid).toBeDefined()
    const retired = recordedSpawnPids(harness.dataDir).filter((pid) => pid !== currentPid)
    expect(await waitForPidsExit(retired)).toEqual([])
  })

  it('健康运行中手动 retry：旧引擎必须先被收掉再换代，不得留下孤儿', { timeout: 30_000 }, async () => {
    harness = makeHarness(0, [20])
    await harness.supervisor.start()
    await waitForStatus(harness.supervisor, 'ready')
    const firstPid = recordedPids(harness.dataDir)[0]
    expect(firstPid).toBeDefined()

    // 托盘「重启本地服务」语义：retry 必须先有界终止仍在运行的旧引擎、
    // 等它真正退出，再拉起新引擎。旧实现的 launch 直接覆盖 this.child，
    // 旧引擎从此无人看管——这就是 Task 11 抓到的孤儿泄漏引擎。
    await harness.supervisor.retry()
    await waitForStatus(harness.supervisor, 'ready')

    // 恰好一次换代：只允许再多 spawn 一个新引擎。
    expect(readFileSync(harness.counterPath, 'utf8')).toBe('2')
    expect(recordedPids(harness.dataDir)).toHaveLength(2)
    // 被换代的旧引擎必须已真正退出（孤儿 = 依然存活）；现任引擎仍在服役，
    // 由 afterEach 的 stop + 「全部 spawn PID 已退出」断言收尾。
    const currentPid = recordedPids(harness.dataDir).at(-1)
    expect(currentPid).not.toBe(firstPid)
    const retired = recordedSpawnPids(harness.dataDir).filter((pid) => pid !== currentPid)
    expect(await waitForPidsExit(retired)).toEqual([])
    expect(() => process.kill(firstPid!, 0)).toThrow()
  })
})

describe('引擎日志权限', () => {
  let harness: Harness | null = null

  afterEach(async () => {
    if (!harness) return
    await harness.supervisor.stop().catch(() => undefined)
    // Task 11：临时根删除**之前**，本 harness spawn 的每个精确 PID（含失败
    // 与被终止的尝试）都必须已退出；随后确认临时根真的被删掉。
    await assertSpawnedPidsExitedBeforeRootRemoval(harness)
    rmSync(harness.root, { recursive: true, force: true })
    expect(existsSync(harness.root)).toBe(false)
    harness = null
  })

  it('创建日志目录和引擎日志，并在 POSIX 系统限制权限', { timeout: 30_000 }, async () => {
    harness = makeHarness(0, [10])
    await harness.supervisor.start()
    await waitForStatus(harness.supervisor, 'ready')

    const dirInfo = statSync(harness.logsDir)
    expect(dirInfo.isDirectory()).toBe(true)

    const logPath = path.join(harness.logsDir, 'engine.log')
    expect(existsSync(logPath)).toBe(true)
    const fileInfo = statSync(logPath)
    expect(fileInfo.isFile()).toBe(true)
    if (process.platform !== 'win32') {
      expect(dirInfo.mode & 0o777).toBe(0o700)
      expect(fileInfo.mode & 0o777).toBe(0o600)
    }
  })
})

/** 读出 /pids 里记录的所有成功启动过的 pid。 */
function recordedPids(dataDir: string): number[] {
  return readFileSync(path.join(dataDir, 'pids'), 'utf8')
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => line !== '')
    .map(Number)
}

/**
 * Task 11：读出 /spawn-pids 里记录的所有 spawn 过的精确 PID
 * （含故意失败的尝试）。文件缺失（该 harness 从未 spawn 成功）返回空。
 */
function recordedSpawnPids(dataDir: string): number[] {
  try {
    return readFileSync(path.join(dataDir, 'spawn-pids'), 'utf8')
      .split('\n')
      .map((line) => line.trim())
      .filter((line) => line !== '')
      .map(Number)
  } catch {
    return []
  }
}

/**
 * 有界等待一组 PID 真正退出；返回仍存活的 PID（空数组 = 全部退出）。
 * kill(pid, 0)：ESRCH = 已退出；EPERM 等其他错误 = 进程还在（不属于我们的也不能算死）。
 */
async function waitForPidsExit(pids: number[], timeoutMs = 8000): Promise<number[]> {
  const alive = new Set(pids)
  const deadline = Date.now() + timeoutMs
  while (alive.size > 0 && Date.now() < deadline) {
    for (const pid of [...alive]) {
      try {
        process.kill(pid, 0)
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code === 'ESRCH') alive.delete(pid)
      }
    }
    if (alive.size > 0) await new Promise((resolve) => setTimeout(resolve, 25))
  }
  return [...alive]
}

/**
 * Task 11 核心证明：本 harness spawn 的每一个精确 PID（含失败与被终止的尝试）
 * 都必须在唯一临时根删除**之前**退出。任何残留 = 孤儿引擎，测试直接失败。
 */
async function assertSpawnedPidsExitedBeforeRootRemoval(harness: Harness): Promise<void> {
  const spawned = recordedSpawnPids(harness.dataDir)
  expect(spawned.length).toBeGreaterThan(0)
  const alive = await waitForPidsExit(spawned)
  if (alive.length > 0) {
    // 诊断信息：spawn-pids 按 spawn 顺序追加，标出存活的第几次尝试。
    const detail = alive
      .map((pid) => `第 ${spawned.indexOf(pid) + 1} 次 spawn 的 PID ${pid} 仍存活`)
      .join('；')
    throw new Error(`临时根删除前仍有测试子进程未退出（共 spawn ${spawned.length} 次）：${detail}`)
  }
}

describe('retry / stop / exit 竞态（真实子进程，Task 6 rework）', () => {
  let harness: Harness | null = null

  afterEach(async () => {
    if (!harness) return
    await harness.supervisor.stop().catch(() => undefined)
    // Task 11：临时根删除**之前**，本 harness spawn 的每个精确 PID（含失败
    // 与被终止的尝试）都必须已退出；随后确认临时根真的被删掉。
    await assertSpawnedPidsExitedBeforeRootRemoval(harness)
    rmSync(harness.root, { recursive: true, force: true })
    expect(existsSync(harness.root)).toBe(false)
    harness = null
  })

  it('retry 与 stop 并发时不得留下活着的引擎，最终停在 stopped', { timeout: 60_000 }, async () => {
    harness = makeHarness(0, [30])
    await harness.supervisor.start()
    await waitForStatus(harness.supervisor, 'ready')

    // 并发窗口：retry 先过入口守卫（stopping 还是 false），在它 await
    // cleanupOrphan 期间 stop() 把 stopping 置真并开始等第一个引擎退出。
    // 假引擎 400ms 才退，足够 retry 的 launch 走到 spawn——旧实现会在这里
    // 再拉起一个无人看管的引擎（状态却显示 stopped）。
    const retryPromise = harness.supervisor.retry()
    const stopPromise = harness.supervisor.stop()
    await Promise.all([retryPromise, stopPromise])
    // 留出收尾余量：迟到的子进程如果存在，也应已被清扫。
    await new Promise((resolve) => setTimeout(resolve, 300))

    const state = harness.supervisor.getState()
    expect(state.status).toBe('stopped')

    // 不允许重复 spawn：一次成功的 start + 一次被拦截的 retry，只该有 1 个进程。
    expect(readFileSync(harness.counterPath, 'utf8')).toBe('1')
    const pids = recordedPids(harness.dataDir)
    expect(pids).toHaveLength(1)
    for (const pid of pids) {
      // 进程已死：kill(pid, 0) 必须 ESRCH。活着就是留下了孤儿引擎。
      expect(() => process.kill(pid, 0)).toThrow()
    }
  })

  it('握手超时但子进程活着：有界终止并等真退出，预算耗尽后如实失败、retry 可恢复', { timeout: 120_000 }, async () => {
    // silent 模式：进程活着、端口在听，但握手不写出；它忽略 SIGTERM，
    // 只有 SIGKILL 能杀掉——用来钉住「必须等实际退出，不能只发信号」。
    // handshakeTimeoutMs 压到 1000ms（green 阶段新增的可注入选项；red 阶段
    // 该项不存在，运行时回退 8s 默认值，用例同样真实跑红）。
    harness = makeHarness(0, [30, 30, 30], 'silent', 1000)
    await harness.supervisor.start()

    const failed = await waitForStatus(harness.supervisor, 'unavailable', 60_000)
    expect(failed.canRetry).toBe(true)

    // 每次失败的尝试都必须带走自己的子进程：三次自动恢复 + 初始 = 4 个 spawn。
    // 某次握手超时可能发生在 fake engine 写入成功监听 PID 之前，所以生命周期
    // 断言以 spawn-pids 为准；已成功监听的 PID 也必须全部退出。
    const spawnedPids = recordedSpawnPids(harness.dataDir)
    expect(spawnedPids).toHaveLength(4)
    const pids = recordedPids(harness.dataDir)
    expect(pids.length).toBeLessThanOrEqual(spawnedPids.length)
    for (const pid of spawnedPids) {
      expect(() => process.kill(pid, 0)).toThrow()
    }
    expect(readFileSync(harness.counterPath, 'utf8')).toBe('4')

    // 修好引擎（写出握手标记）后手动 retry 能真正恢复 ready。
    writeFileSync(path.join(harness.dataDir, 'write-handshake'), '1')
    await harness.supervisor.retry()
    await waitForStatus(harness.supervisor, 'ready', 15_000)
    expect(readFileSync(harness.counterPath, 'utf8')).toBe('5')
  })
})
