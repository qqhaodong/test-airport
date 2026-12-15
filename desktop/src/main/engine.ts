import { execFileSync, spawn } from 'node:child_process'
import type { ChildProcess } from 'node:child_process'
import { randomBytes } from 'node:crypto'
import { EventEmitter } from 'node:events'
import { chmodSync, createWriteStream, fchmodSync, mkdirSync } from 'node:fs'
import type { WriteStream } from 'node:fs'
import { readFile, rm } from 'node:fs/promises'
import path from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import type { AppConfig, EngineState } from '@ipcheck/contracts'
import { serveProxyResolver, type ProxyResolvingSession } from './proxy-resolver'

export interface EngineOptions {
  enginePath: string
  dataDir: string
  logsDir: string
  appVersion: string
  externalUrl?: string
  externalToken?: string
  /**
   * 阶段 A：系统代理解析能力通道的会话工厂（专用内存 Session）。
   * 惰性创建：session.fromPartition 必须在 app ready 之后调用，而本模块
   * 在模块加载期构造——工厂在首次 spawn 引擎时（已 ready）才执行。
   * 缺省 = 无桥接能力：Go 侧 networkMode=system 将显式返回
   * SUB_NETWORK_CAPABILITY_UNAVAILABLE，绝不静默降级。
   */
  proxyBridgeSessionFactory?: () => ProxyResolvingSession
  /** 退避表（毫秒）。生产用默认值；测试注入短退避，避免用 sleep 赌时序。 */
  backoffMs?: number[]
  /** 握手超时（毫秒）。生产用默认 8 秒；测试注入短超时以真实驱动超时路径。 */
  handshakeTimeoutMs?: number
  /** 子进程创建入口。生产使用 node:child_process.spawn，生命周期测试注入受控 fake。 */
  spawnProcess?: typeof spawn
}

interface HandshakeInfo {
  pid?: number
  port?: number
  startedAt?: string
  processCreatedAt?: string
  version?: string
  baseUrl?: string
}

export function buildWindowsOrphanCleanupArgs(
  info: Pick<HandshakeInfo, 'pid' | 'processCreatedAt'>,
  enginePath: string,
): string[] {
  if (!Number.isSafeInteger(info.pid) || info.pid! <= 0 || info.pid! > 0x7fffffff) {
    throw new Error(`cleanupOrphan: invalid Windows PID ${String(info.pid)}`)
  }
  if (typeof info.processCreatedAt !== 'string' || info.processCreatedAt.trim() === '') {
    throw new Error(`cleanupOrphan: PID ${info.pid} handshake lacks processCreatedAt`)
  }
  const createdAt = new Date(info.processCreatedAt)
  if (!Number.isFinite(createdAt.getTime())) {
    throw new Error(
      `cleanupOrphan: PID ${info.pid} has invalid processCreatedAt=${JSON.stringify(info.processCreatedAt)}`,
    )
  }
  if (!path.win32.isAbsolute(enginePath)) {
    throw new Error(`cleanupOrphan: expected executable path must be absolute: ${enginePath}`)
  }
  return [
    '--cleanup-orphan-pid',
    String(info.pid),
    '--cleanup-orphan-path',
    enginePath,
    '--cleanup-orphan-started',
    info.processCreatedAt,
  ]
}

const HANDSHAKE_TIMEOUT_MS = 8000
// 引擎侧 stopActiveRuns 的活动任务清理上限是 8 秒（含内核进程组回收）；
// 这里必须等得比它更久，否则慢清理会被 SIGTERM/SIGKILL 中断——引擎一旦被
// SIGKILL，它的内核子进程（Setpgid 独立进程组）就没有人回收了（孤儿内核）。
// 9 秒 = 8 秒上限 + 1 秒余量；回归钉在 engine-stop.test.ts（真实子进程）。
const ENGINE_GRACEFUL_EXIT_WAIT_MS = 9000
// SIGTERM 之后引擎走信号优雅路径（requestShutdown 幂等，继续同一套清理），
// 再给 2 秒让它收尾；仍不退出才 SIGKILL 兜底（此时孤儿风险由
// platform.WatchParent 之外的 Go 侧测试如实记录为不可完全避免）。
const ENGINE_TERM_EXIT_WAIT_MS = 2000
const RESTART_WINDOW_MS = 10 * 60 * 1000
const MAX_RESTARTS = 3
/** 首次启动（还没 everReady）的有界自动恢复：耗尽后交给用户手动重试。 */
const MAX_FIRST_START_ATTEMPTS = 3
/** Go 孤儿清理在终止后还会等待最多 3 秒；外层还需覆盖 helper 启动与身份查询。 */
const ORPHAN_CLEANUP_HELPER_TIMEOUT_MS = 5000
/** Unix 向已确认的遗留引擎发送 SIGTERM 后，最多等待它退出的时间。 */
const UNIX_ORPHAN_EXIT_WAIT_MS = 3000
const UNIX_ORPHAN_POLL_INTERVAL_MS = 50
const UNIX_PROCESS_QUERY_TIMEOUT_MS = 1000
const DEFAULT_BACKOFF_MS = [1000, 2000, 4000]

/**
 * 引擎看护：托管模式下 spawn Go sidecar、等握手、健康检查、崩溃退避重启与退出回收。
 * 开发态可由 scripts/dev.mjs 启动引擎，此时只做连接与健康检查。
 */
export class EngineSupervisor extends EventEmitter {
  private readonly options: EngineOptions
  private readonly mode: 'managed' | 'external'
  private readonly handshakePath: string
  private readonly token: string
  private baseUrl = ''
  private child: ChildProcess | null = null
  private readonly failedSpawnChildren = new WeakSet<ChildProcess>()
  private shutdownUnconfirmed = false
  private stopInFlight: Promise<void> | null = null
  private logStream: WriteStream | null = null
  private spawnError: Error | null = null
  private state: EngineState = { status: 'starting', restarts: 0 }
  private stopping = false
  private everReady = false
  private restartTimer: NodeJS.Timeout | null = null
  private restartTimes: number[] = []
  /** 首次启动阶段已经用掉的自动恢复次数（成功启动后归零，界面计数不清零）。 */
  private firstStartAttempts = 0
  /**
   * 恢复入账窗口：从「调度下一轮自动恢复」起，到该轮 launch 落地为止为真。
   * 旧守卫只看 restartTimer 是否存在——timer 回调会先把它置 null 再 launch，
   * 同一次失败的第二路触发（launch 抛错 / 迟到的 exit 事件）此时绕过守卫，
   * 把 firstStartAttempts 双重入账，恢复预算提前「耗尽」，并叠出并发 launch。
   */
  private recoveryActive = false
  /** launch 串行化队列：任何时刻最多一个 launch 在执行，杜绝并发 spawn。 */
  private launchQueue: Promise<void> = Promise.resolve()
  /** 正在运行或排队的 launch 数；重试不能为同一恢复过程重复排入启动。 */
  private launchesPending = 0
  /** supervisor 主动终止中的孩子：它们的退出是预期结果，不得驱动状态机。 */
  private readonly terminatingChildren = new Set<ChildProcess>()
  private launchGeneration = 0
  private readonly backoffMs: number[]
  private readonly handshakeTimeoutMs: number

  constructor(options: EngineOptions) {
    super()
    this.options = options
    this.mode = options.externalUrl ? 'external' : 'managed'
    this.handshakePath = path.join(options.dataDir, 'engine.json')
    this.token = options.externalToken ?? randomBytes(32).toString('base64url')
    this.backoffMs =
      options.backoffMs && options.backoffMs.length > 0 ? options.backoffMs : DEFAULT_BACKOFF_MS
    this.handshakeTimeoutMs = options.handshakeTimeoutMs ?? HANDSHAKE_TIMEOUT_MS
  }

  get engineMode(): 'managed' | 'external' {
    return this.mode
  }

  getState(): EngineState {
    return { ...this.state }
  }

  getConfig(): AppConfig {
    return {
      apiBase: this.baseUrl,
      token: this.token,
      platform: process.platform,
      appVersion: this.options.appVersion,
      logsDir: this.options.logsDir,
      engineMode: this.mode,
    }
  }

  async start(): Promise<void> {
    if (this.stopping) return
    // Windows 数据目录修复：不在 Node.js 层预先创建 dataDir，让 Go 引擎通过
    // store_acl_windows.go 的 ensureSecureDBDir 以安全 ACL 原子创建。
    // 预先 mkdir 会留下宽继承 ACL 的目录，导致 WAL/SHM 文件继承不安全权限。
    // 非 Windows 平台保持原有行为。
    if (process.platform !== 'win32') {
      mkdirSync(this.options.dataDir, { recursive: true, mode: 0o700 })
    }
    // 日志目录 0700：同机其他账号不得读到引擎日志。
    // mkdir 的 mode 只对**新建**目录生效，历史版本留下的 0755 目录必须显式收紧。
    mkdirSync(this.options.logsDir, { recursive: true, mode: 0o700 })
    try {
      chmodSync(this.options.logsDir, 0o700)
    } catch (error) {
      // 收紧失败不阻塞启动，但必须留痕：不能假装权限已经对了。
      console.warn('[engine] 日志目录权限收紧失败', error)
    }

    try {
      await this.launch(true)
    } catch (error) {
      if (this.shutdownUnconfirmed) return
      this.scheduleFirstStartRecovery(error)
    }
  }

  /**
   * 手动重试（界面「重试」按钮 / 托盘「重启本地服务」）。
   *
   * 只清空退避窗口与首次启动预算，**不清** `restarts`：计数是已经发生过的历史，
   * 把它归零会让用户以为「从来没失败过」。
   */
  async retry(): Promise<void> {
    if (
      this.stopInFlight ||
      this.launchesPending > 0 ||
      (this.stopping && !this.shutdownUnconfirmed)
    ) return
    if (this.shutdownUnconfirmed) {
      this.stopping = false
    }
    if (this.restartTimer) {
      clearTimeout(this.restartTimer)
      this.restartTimer = null
    }
    this.firstStartAttempts = 0
    // 手动 retry 接管恢复：清掉预算的同时必须落恢复旗——被上面 clearTimeout
    // 取消的那轮恢复再也不会走到自己的 finally，旗不落会堵死后续自动恢复。
    this.recoveryActive = false
    this.restartTimes = []
    this.setState({ status: 'starting', detail: undefined, canRetry: false })

    try {
      await this.launch(true)
    } catch (error) {
      if (this.shutdownUnconfirmed) return
      this.scheduleFirstStartRecovery(error)
    }
  }

  async stop(): Promise<void> {
    if (this.stopInFlight) return this.stopInFlight
    const operation = this.performStop()
    this.stopInFlight = operation
    try {
      await operation
    } finally {
      if (this.stopInFlight === operation) this.stopInFlight = null
    }
  }

  private async performStop(): Promise<void> {
    this.stopping = true
    this.launchGeneration++
    if (this.restartTimer) {
      clearTimeout(this.restartTimer)
      this.restartTimer = null
    }
    this.recoveryActive = false

    const child = this.child
    if (this.shutdownUnconfirmed && !child) {
      throw new Error('本地引擎退出状态仍未确认，保留退出拦截')
    }
    if (!child || this.isChildExited(child)) {
      await this.launchQueue
      if (this.child === child) this.child = null
      this.shutdownUnconfirmed = false
      this.setState({ status: 'stopped', detail: undefined, canRetry: false })
      this.closeLog()
      return
    }
    this.terminatingChildren.add(child)

    if (this.baseUrl) {
      try {
        await fetch(`${this.baseUrl}/internal/shutdown`, {
          method: 'POST',
          headers: { Authorization: `Bearer ${this.token}` },
          signal: AbortSignal.timeout(1500),
        })
      } catch {
        // 引擎可能已经在退出，继续走进程兜底
      }
    }

    const exited = await waitForExit(child, ENGINE_GRACEFUL_EXIT_WAIT_MS)
    if (!exited) {
      this.killTree(child, 'SIGTERM')
      const exitedAfterTerm = await waitForExit(child, ENGINE_TERM_EXIT_WAIT_MS)
      if (!exitedAfterTerm) {
        this.killTree(child, 'SIGKILL')
        // 修复：SIGKILL 后必须等待确认退出，不能立即清引用
        const exitedAfterKill = await waitForExit(child, ENGINE_TERM_EXIT_WAIT_MS)
        if (!exitedAfterKill) {
          throw this.markChildShutdownUnconfirmed(child)
        }
      }
    }
    // 兜底清扫：等第一个子进程退出期间，并发的 launch 可能已经 spawn 出
    // 「迟到的孩子」。stop 的语义是全部收干净——不能把它漏成孤儿进程。
    const late = this.child
    if (late && late !== child && !this.isChildExited(late)) {
      try {
        await this.terminateLiveChild(late)
      } catch (error) {
        throw this.markChildShutdownUnconfirmed(late, error)
      }
      if (this.child === late) this.child = null
    }
    await this.launchQueue
    if (this.child === child || (this.child && this.isChildExited(this.child))) this.child = null
    this.shutdownUnconfirmed = false
    this.setState({ status: 'stopped', detail: undefined, canRetry: false })
    this.closeLog()
  }

  /**
   * 有界终止一个仍活着的子进程：SIGTERM → 等 ENGINE_TERM_EXIT_WAIT_MS →
   * SIGKILL → 再等它真正退出。调用方拿到的承诺是「返回时进程已死」，
   * 而不是「信号已发出」——只发不等，等于把孤儿问题和端口占用留给下一次启动。
   *
   * 修复：超时后保留进程所有权，返回错误而不是假装成功。
   */
  private async terminateLiveChild(child: ChildProcess): Promise<void> {
    if (!child || this.isChildExited(child)) return
    // 标记「这是 supervisor 主动终止」：exit 事件据此不计入失败、不驱动
    // 恢复/重启，否则一次失败会被入账两次。标记在 exit 事件里清除。
    this.terminatingChildren.add(child)
    this.killTree(child, 'SIGTERM')
    if (await waitForExit(child, ENGINE_TERM_EXIT_WAIT_MS)) return
    this.killTree(child, 'SIGKILL')
    const exitedAfterKill = await waitForExit(child, ENGINE_TERM_EXIT_WAIT_MS)
    if (!exitedAfterKill) {
      throw this.markChildShutdownUnconfirmed(child)
    }
  }

  private isChildExited(child: ChildProcess): boolean {
    return (
      child.exitCode !== null ||
      child.signalCode !== null ||
      this.failedSpawnChildren.has(child)
    )
  }

  private markChildShutdownUnconfirmed(child: ChildProcess, cause?: unknown): Error {
    const detail =
      `本地引擎退出超时，目前无法确认它已停止（PID ${child.pid ?? '未知'}）` +
      (cause ? `：${cause instanceof Error ? cause.message : String(cause)}` : '')
    this.shutdownUnconfirmed = true
    this.stopping = true
    this.setState({
      status: 'unavailable',
      detail,
      canRetry: true,
      restarts: this.state.restarts,
    })
    return new Error(detail, cause === undefined ? undefined : { cause })
  }

  /**
   * launch 串行化入口：所有 spawn 请求（start / retry / 自动恢复定时器 /
   * 崩溃重启定时器）排进同一条队列，任何时刻最多一个 launch 在执行。
   * 并发 launch 会让 this.child 被最后者覆盖、握手文件互相踩写、启动计数
   * 错账，被替换的孩子则成为无人看管的孤儿引擎（Task 11 泄漏的根因）。
   */
  private launch(checkOrphan = false): Promise<void> {
    if (this.stopping) return Promise.resolve()
    this.launchesPending++
    const generation = this.launchGeneration
    const isCurrent = () => !this.stopping && this.launchGeneration === generation
    const run = this.launchQueue.then(async () => {
      if (!isCurrent()) return
      if (this.mode === 'external') {
        this.baseUrl = (this.options.externalUrl ?? '').replace(/\/+$/, '')
        try {
          await this.waitForHealth(5000)
          if (!isCurrent()) return
          this.everReady = true
          this.setState({ status: 'ready', detail: undefined, canRetry: false })
        } catch (error) {
          if (isCurrent()) this.fail(error)
        }
        return
      }
      if (checkOrphan) await this.cleanupOrphan()
      if (isCurrent()) await this.doLaunch()
    })
    const trackedRun = run.finally(() => {
      this.launchesPending--
    })
    this.launchQueue = trackedRun.then(
      () => undefined,
      () => undefined,
    )
    return trackedRun
  }

  private async doLaunch(): Promise<void> {
    // 状态守卫：stopping 之后的 launch 一律拒绝，绝不与 stop 赛跑 spawn。
    if (this.stopping) return
    this.setState({ status: 'starting', detail: undefined, canRetry: false })
    // 换代收尾：上一个孩子若仍活着（retry / 恢复 / 重启定时器与上一轮
    // launch 交叉），必须先有界终止并等到真正退出再 spawn——否则旧引擎
    // 无人看管，端口与进程组一起泄漏。
    const previous = this.child
    if (previous && this.isChildExited(previous)) {
      if (this.child === previous) this.child = null
      this.shutdownUnconfirmed = false
    } else if (previous) {
      try {
        await this.terminateLiveChild(previous)
      } catch (error) {
        throw this.markChildShutdownUnconfirmed(previous, error)
      }
      if (this.child === previous) this.child = null
      if (!this.isChildExited(previous)) throw this.markChildShutdownUnconfirmed(previous)
      this.shutdownUnconfirmed = false
      if (this.stopping) return
    } else if (this.shutdownUnconfirmed) {
      throw new Error('本地引擎仍有未确认退出的进程，拒绝启动替代引擎')
    }
    await rm(this.handshakePath, { force: true })
    this.spawnError = null
    if (this.stopping || this.shutdownUnconfirmed) return

    const hasLauncherLifetime = process.platform === 'darwin'
    const child = (this.options.spawnProcess ?? spawn)(this.options.enginePath, [], {
      env: {
        ...process.env,
        IPCHECK_TOKEN: this.token,
        IPCHECK_DATA_DIR: this.options.dataDir,
        IPCHECK_LOG_LEVEL: process.env.IPCHECK_LOG_LEVEL ?? 'info',
        // 阶段 A 返工：托管模式通知 Go 侧接入代理解析桥（fd 3/4 继承管道）；
        // 独立引擎无此标志，system 模式显式 503，不静默直连。
        IPCHECK_PROXY_BRIDGE: '1',
        ...(hasLauncherLifetime ? { IPCHECK_LAUNCHER_LIFETIME: '1' } : {}),
      },
      // fd 3/4 是阶段 A 的代理解析能力通道（请求/响应两个专用继承管道）；
      // macOS 的 fd 5 持有到 Electron 退出，由系统关闭，单独用于监测应用生命周期。
      stdio: ['ignore', 'pipe', 'pipe', 'pipe', 'pipe', ...(hasLauncherLifetime ? ['pipe' as const] : [])],
      detached: process.platform !== 'win32',
      windowsHide: true,
    })
    this.child = child
    this.attachProxyResolverBridge(child)

    const logStream = createWriteStream(path.join(this.options.logsDir, 'engine.log'), {
      flags: 'a',
      mode: 0o600,
    })
    // mode 只在文件**首次创建**时生效；历史版本留下的 0644 日志需要显式收紧。
    logStream.on('open', (fd) => {
      try {
        fchmodSync(fd as number, 0o600)
      } catch (error) {
        console.warn('[engine] 引擎日志权限收紧失败', error)
      }
    })
    this.logStream = logStream
    child.stdout?.pipe(logStream)
    child.stderr?.pipe(logStream)

    child.once('error', (error) => {
      this.spawnError = error
      if (child.pid == null) this.failedSpawnChildren.add(child)
    })
    child.once('exit', (code, signal) => this.handleExit(child, code, signal))

    try {
      await this.waitForHandshake(child)
      if (!this.stopping) await this.waitForHealth(2000)
    } catch (error) {
      // 握手/健康检查失败但子进程可能还活着（握手超时是最典型场景）：
      // 返回前必须有界终止并等到实际退出，否则端口与内核进程组都会漏。
      if (!this.stopping) await this.terminateLiveChild(child)
      throw error
    }
    // 握手/健康检查期间 stop() 可能已经开始：收掉刚就绪的孩子并如实报错，
    // 不允许在 stopping 之后仍对外宣布 ready。
    if (this.stopping || this.child !== child || this.isChildExited(child)) return
    this.everReady = true
    // 启动成功即清空「首次启动预算」，但不动 restarts——那是历史计数。
    this.firstStartAttempts = 0
    this.setState({ status: 'ready', detail: undefined, canRetry: false })
  }

  /**
   * 阶段 A：把 fd 3/4 接成系统代理解析能力通道。
   * Electron 用专用内存 Session 只读解析（resolveProxy），不修改任何系统
   * 网络设置；通道只传输代理解析请求/结果，不复用会落盘的 stdout/stderr。
   * EOF/子进程退出时读循环自然结束；引擎重启后新通道随新子进程重新建立，
   * 迟到响应随旧流一起消失，不会交给新一代引擎。
   */
  private attachProxyResolverBridge(child: ChildProcess): void {
    if (!this.options.proxyBridgeSessionFactory) return
    const request = child.stdio?.[3]
    const response = child.stdio?.[4]
    if (!request || !response || !('write' in response)) return
    try {
      const session = this.options.proxyBridgeSessionFactory()
      serveProxyResolver(session, request as NodeJS.ReadableStream, (frame: string) => {
        ;(response as NodeJS.WriteStream).write(frame + '\n')
      })
    } catch {
      // 桥接失败不打日志（帧里可能有 URL）：system 模式将在 Go 侧因
      // 无响应而超时，显式返回 SUB_NETWORK_CAPABILITY_UNAVAILABLE。
    }
  }

  private async waitForHandshake(child: ChildProcess): Promise<void> {
    const deadline = Date.now() + this.handshakeTimeoutMs
    while (Date.now() < deadline) {
      if (this.stopping) return
      if (this.spawnError) throw this.spawnError
      if (this.isChildExited(child)) {
        throw new Error(`引擎进程提前退出（code ${child.exitCode ?? 'null'}）`)
      }
      try {
        const raw = await readFile(this.handshakePath, 'utf8')
        const info = JSON.parse(raw) as HandshakeInfo
        if (
          info.pid === child.pid &&
          typeof info.port === 'number' &&
          info.port > 0 &&
          info.port <= 65535
        ) {
          this.baseUrl = `http://127.0.0.1:${info.port}`
          return
        }
      } catch {
        // 握手文件还没写出或正在 rename，继续轮询
      }
      await delay(50)
    }
    throw new Error(`引擎在 ${Math.round(this.handshakeTimeoutMs / 100) / 10} 秒内未完成启动握手`)
  }

  private async waitForHealth(timeoutMs: number): Promise<void> {
    if (!this.baseUrl) throw new Error('引擎地址尚未就绪')
    const deadline = Date.now() + timeoutMs
    let lastError: unknown = null
    while (Date.now() < deadline) {
      try {
        const response = await fetch(`${this.baseUrl}/healthz`, {
          headers: { Authorization: `Bearer ${this.token}` },
          signal: AbortSignal.timeout(800),
        })
        if (response.ok) {
          const payload = (await response.json()) as { ok?: boolean }
          if (payload.ok) return
        }
        lastError = new Error(`健康检查返回 HTTP ${response.status}`)
      } catch (error) {
        lastError = error
      }
      await delay(100)
    }
    throw lastError instanceof Error ? lastError : new Error('健康检查超时')
  }

  private handleExit(child: ChildProcess, code: number | null, signal: NodeJS.Signals | null): void {
    const wasCurrentChild = this.child === child
    if (this.child === child) this.child = null
    // supervisor 主动终止的孩子（握手超时收尾、换代收尾）：退出是预期结果，
    // 不计入失败、不驱动恢复/重启，否则同一次失败会被入账两次。
    const wasTerminating = this.terminatingChildren.delete(child)
    if (!wasCurrentChild || this.stopInFlight) return
    if (this.shutdownUnconfirmed) {
      this.shutdownUnconfirmed = false
      this.stopping = false
      this.setState({
        status: 'unavailable',
        detail: `本地引擎已确认退出（code ${code ?? 'null'}${signal ? `, ${signal}` : ''}）。可安全重试。`,
        canRetry: true,
      })
      return
    }
    if (wasTerminating || this.stopping) return
    const detail = `引擎退出（code ${code ?? 'null'}${signal ? `, ${signal}` : ''}）`
    if (!this.everReady) {
      // 首次启动失败也要恢复：用户第一次打开应用时内核可能还在安装/校验，
      // 一次失败就判死刑只能让他重启应用。
      this.scheduleFirstStartRecovery(new Error(detail))
      return
    }

    const now = Date.now()
    this.restartTimes = this.restartTimes.filter((time) => now - time < RESTART_WINDOW_MS)
    if (this.restartTimes.length >= MAX_RESTARTS) {
      this.setState({
        status: 'unavailable',
        detail: '引擎在 10 分钟内连续退出 3 次，已停止自动重启',
        canRetry: true,
      })
      return
    }

    const attempt = this.restartTimes.length
    this.restartTimes.push(now)
    const backoff = this.backoffFor(attempt)
    this.setState({
      status: 'restarting',
      restarts: this.state.restarts + 1,
      detail: `引擎退出，${backoffLabel(backoff)}后重启`,
      canRetry: true,
    })

    this.restartTimer = setTimeout(() => {
      this.restartTimer = null
      this.launch().catch((error) => this.scheduleFirstStartRecovery(error))
    }, backoff)
  }

  /**
   * 首次启动阶段的有界恢复：最多 MAX_FIRST_START_ATTEMPTS 次，次数耗尽后
   * 置 unavailable + canRetry，把决定权交回用户（而不是无限重启或直接投降）。
   */
  private scheduleFirstStartRecovery(error: unknown): void {
    if (this.stopping || this.shutdownUnconfirmed) return
    // 恢复已在进行（定时器已调度，或该轮恢复的 launch 尚未落地）时忽略
    // 重复触发：只看 restartTimer 不够——timer 回调先把它置 null 再 launch，
    // 同一次失败的第二路触发（launch 抛错 / 迟到的 exit 事件）会绕过守卫，
    // 把 firstStartAttempts 双重入账、提前耗尽预算并叠出并发 launch。
    if (this.recoveryActive || this.restartTimer) return
    const detail = error instanceof Error ? error.message : String(error)
    if (this.firstStartAttempts >= MAX_FIRST_START_ATTEMPTS) {
      this.setState({
        status: 'unavailable',
        detail: `引擎连续 ${MAX_FIRST_START_ATTEMPTS} 次启动失败，已停止自动恢复（最后一次：${detail}）`,
        canRetry: true,
      })
      return
    }

    const attempt = this.firstStartAttempts
    this.firstStartAttempts += 1
    this.recoveryActive = true
    const backoff = this.backoffFor(attempt)
    this.setState({
      status: 'restarting',
      restarts: this.state.restarts + 1,
      detail: `${detail}；自动恢复 ${this.firstStartAttempts}/${MAX_FIRST_START_ATTEMPTS} 次将在 ${backoffLabel(backoff)}后重试`,
      canRetry: true,
    })

    this.restartTimer = setTimeout(() => {
      this.restartTimer = null
      this.launch(true)
        .catch((next) => {
          // 先落旗再重入：catch 里可能重新调度下一轮恢复。
          this.recoveryActive = false
          this.scheduleFirstStartRecovery(next)
        })
        .finally(() => {
          // launch 成功、或失败但预算耗尽（没有下一轮定时器）时落旗；
          // catch 已重新调度时不许误清，否则又回到双重入账。
          if (!this.restartTimer) this.recoveryActive = false
        })
    }, backoff)
  }

  /** 取第 attempt 次重试的退避时长；表越界时沿用最后一档（不会退化成 0）。 */
  private backoffFor(attempt: number): number {
    const index = Math.min(Math.max(0, attempt), this.backoffMs.length - 1)
    return this.backoffMs[index] ?? DEFAULT_BACKOFF_MS[DEFAULT_BACKOFF_MS.length - 1] ?? 1000
  }

  private fail(error: unknown): void {
    const detail = error instanceof Error ? error.message : String(error)
    this.setState({ status: 'unavailable', detail, canRetry: true })
  }

  private setState(patch: Partial<EngineState>): void {
    this.state = { ...this.state, ...patch }
    this.emit('state', this.getState())
  }

  private closeLog(): void {
    this.logStream?.end()
    this.logStream = null
  }

  private killTree(child: ChildProcess, signal: NodeJS.Signals): void {
    if (process.platform === 'win32') {
      child.kill(signal)
      return
    }
    if (typeof child.pid === 'number') {
      try {
        process.kill(-child.pid, signal)
        return
      } catch {
        // 进程组可能已经不存在，退回单进程 kill
      }
    }
    child.kill(signal)
  }

  /**
   * 上一次壳层被强杀时留下的引擎：严格校验身份后再清理。
   *
   * 身份验证要求（双重校验）：
   * - PID 必须来自握手文件
   * - Unix: ps 报告的可执行文件名必须为 ipcheck-engine，且 SIGTERM 后确认旧进程退出。
   * - Windows: engine 子命令会通过同一进程句柄核对完整路径与进程创建时间，
   *   再终止该句柄指向的进程。
   *
   * 身份不明时 fail-closed：宁可留下孤儿进程让用户手动清理，也不误杀无关进程。
   * Windows 查询失败、超时或身份资料不完整时都 fail-closed。
   */
  private async cleanupOrphan(): Promise<void> {
    let raw: string
    try {
      raw = await readFile(this.handshakePath, 'utf8')
    } catch (error) {
      // 只有握手文件本身不存在才能证明「没有记录过孤儿」。不要把 helper
      // 不存在、权限错误或其他 ENOENT 也当成清理成功。
      if (error && typeof error === 'object' && 'code' in error && error.code === 'ENOENT') return
      throw new Error('cleanupOrphan: unable to read engine handshake', { cause: error })
    }

    let parsedHandshake: unknown
    try {
      parsedHandshake = JSON.parse(raw)
    } catch (error) {
      throw new Error('cleanupOrphan: invalid engine handshake JSON', { cause: error })
    }
    if (!parsedHandshake || typeof parsedHandshake !== 'object' || Array.isArray(parsedHandshake)) {
      throw new Error('cleanupOrphan: invalid engine handshake shape')
    }
    const info = parsedHandshake as HandshakeInfo

    if (info.pid === process.pid) return
    // 自己正在看护的孩子不是「孤儿」：它的生命周期由 launch/stop 的
    // 有界终止路径负责，这里补一刀只会把一次受控重启搅成失控重启。
    if (typeof info.pid === 'number' && info.pid === this.child?.pid) return
    const pid = info.pid
    if (typeof pid !== 'number' || !Number.isSafeInteger(pid) || pid <= 0 || pid > 0x7fffffff) {
      throw new Error(`cleanupOrphan: invalid PID ${String(pid)}`)
    }

    if (process.platform === 'win32') {
      // 身份不完整、查询失败、身份不匹配和终止失败都必须阻止启动新实例；
      // start/retry 会将错误交给已有的有界恢复状态机和用户可见状态。
      const cleanupArgs = buildWindowsOrphanCleanupArgs(info, this.options.enginePath)
      execFileSync(this.options.enginePath, cleanupArgs, {
        encoding: 'utf8',
        windowsHide: true,
        timeout: ORPHAN_CLEANUP_HELPER_TIMEOUT_MS,
      })
      return
    }

    // Unix 只终止可执行文件名匹配的引擎。身份查询或终止失败时阻止替代进程
    // 启动，避免与仍存活的旧引擎争用端口。
    if (readUnixExecutableName(pid) !== 'ipcheck-engine') return
    try {
      process.kill(pid, 'SIGTERM')
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === 'ESRCH') return
      const detail = error instanceof Error ? error.message : String(error)
      throw new Error(`cleanupOrphan: unable to terminate Unix engine PID ${pid}: ${detail}`, {
        cause: error,
      })
    }

    const deadline = Date.now() + UNIX_ORPHAN_EXIT_WAIT_MS
    while (Date.now() < deadline) {
      await delay(UNIX_ORPHAN_POLL_INTERVAL_MS)
      if (readUnixExecutableName(pid) !== 'ipcheck-engine') return
    }
    throw new Error(`cleanupOrphan: timed out waiting for Unix engine PID ${pid} to exit`)
  }
}

function readUnixExecutableName(pid: number): string | null {
  try {
    return execFileSync('/bin/ps', ['-p', String(pid), '-o', 'ucomm='], {
      encoding: 'utf8',
      timeout: UNIX_PROCESS_QUERY_TIMEOUT_MS,
    }).trim()
  } catch (error) {
    // ps reports no matching row with status 1 and both streams empty.
    const result = error as { status?: number; stdout?: string; stderr?: string }
    if (result.status === 1 && result.stdout === '' && result.stderr === '') return null
    const detail = error instanceof Error ? error.message : String(error)
    throw new Error(`cleanupOrphan: unable to verify Unix process PID ${pid}: ${detail}`, {
      cause: error,
    })
  }
}

/** 退避时长的人话：整秒用「秒」，不足一秒用「毫秒」（测试注入的是毫秒级）。 */
function backoffLabel(ms: number): string {
  if (ms < 1000) return `${ms} 毫秒`
  const seconds = Math.round((ms / 1000) * 10) / 10
  return `${seconds} 秒`
}

function waitForExit(child: ChildProcess, timeoutMs: number): Promise<boolean> {
  if (child.exitCode !== null || child.signalCode !== null) return Promise.resolve(true)
  return new Promise((resolve) => {
    let settled = false
    const timer = setTimeout(() => {
      if (settled) return
      settled = true
      // 超时时移除 exit 监听器，防止内存泄漏
      child.off('exit', exitHandler)
      resolve(false)
    }, timeoutMs)
    const exitHandler = () => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      resolve(true)
    }
    child.once('exit', exitHandler)
  })
}
