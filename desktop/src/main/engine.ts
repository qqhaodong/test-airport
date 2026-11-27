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
}

interface HandshakeInfo {
  pid?: number
  port?: number
  startedAt?: string
  version?: string
  baseUrl?: string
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
  /** supervisor 主动终止中的孩子：它们的退出是预期结果，不得驱动状态机。 */
  private readonly terminatingChildren = new Set<ChildProcess>()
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
    mkdirSync(this.options.dataDir, { recursive: true, mode: 0o700 })
    // 日志目录 0700：同机其他账号不得读到引擎日志。
    // mkdir 的 mode 只对**新建**目录生效，历史版本留下的 0755 目录必须显式收紧。
    mkdirSync(this.options.logsDir, { recursive: true, mode: 0o700 })
    try {
      chmodSync(this.options.logsDir, 0o700)
    } catch (error) {
      // 收紧失败不阻塞启动，但必须留痕：不能假装权限已经对了。
      console.warn('[engine] 日志目录权限收紧失败', error)
    }

    if (this.mode === 'external') {
      this.baseUrl = (this.options.externalUrl ?? '').replace(/\/+$/, '')
      try {
        await this.waitForHealth(5000)
        this.everReady = true
        this.setState({ status: 'ready', detail: undefined, canRetry: false })
      } catch (error) {
        this.fail(error)
      }
      return
    }

    try {
      await this.cleanupOrphan()
      // cleanupOrphan 是异步的：await 期间 stop() 可能已经把 stopping 置真。
      // 不复查就会在「用户刚点了退出」之后又拉起一个无人看管的引擎。
      if (this.stopping) return
      await this.launch()
    } catch (error) {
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
    if (this.stopping) return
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

    if (this.mode === 'external') {
      this.baseUrl = (this.options.externalUrl ?? '').replace(/\/+$/, '')
      try {
        await this.waitForHealth(5000)
        this.everReady = true
        this.setState({ status: 'ready', detail: undefined, canRetry: false })
      } catch (error) {
        this.fail(error)
      }
      return
    }

    try {
      await this.cleanupOrphan()
      // 同 start()：await cleanupOrphan 期间 stop() 可能已经置 stopping——
      // 复查一次，绝不与 stop 赛跑抢着 spawn。
      if (this.stopping) return
      await this.launch()
    } catch (error) {
      this.scheduleFirstStartRecovery(error)
    }
  }

  async stop(): Promise<void> {
    this.stopping = true
    if (this.restartTimer) {
      clearTimeout(this.restartTimer)
      this.restartTimer = null
    }
    if (this.mode === 'external') {
      this.setState({ status: 'stopped' })
      return
    }

    const child = this.child
    if (!child || child.exitCode !== null) {
      this.setState({ status: 'stopped' })
      this.closeLog()
      return
    }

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
      if (!exitedAfterTerm) this.killTree(child, 'SIGKILL')
    }
    // 兜底清扫：等第一个子进程退出期间，并发的 launch 可能已经 spawn 出
    // 「迟到的孩子」。stop 的语义是全部收干净——不能把它漏成孤儿进程。
    const late = this.child
    if (late && late !== child && late.exitCode === null) {
      this.child = null
      await this.terminateLiveChild(late)
    }
    this.child = null
    this.setState({ status: 'stopped' })
    this.closeLog()
  }

  /**
   * 有界终止一个仍活着的子进程：SIGTERM → 等 ENGINE_TERM_EXIT_WAIT_MS →
   * SIGKILL → 再等它真正退出。调用方拿到的承诺是「返回时进程已死」，
   * 而不是「信号已发出」——只发不等，等于把孤儿问题和端口占用留给下一次启动。
   */
  private async terminateLiveChild(child: ChildProcess): Promise<void> {
    if (!child || child.exitCode !== null) return
    // 标记「这是 supervisor 主动终止」：exit 事件据此不计入失败、不驱动
    // 恢复/重启，否则一次失败会被入账两次。标记在 exit 事件里清除。
    this.terminatingChildren.add(child)
    this.killTree(child, 'SIGTERM')
    if (await waitForExit(child, ENGINE_TERM_EXIT_WAIT_MS)) return
    this.killTree(child, 'SIGKILL')
    await waitForExit(child, ENGINE_TERM_EXIT_WAIT_MS)
  }

  /**
   * launch 串行化入口：所有 spawn 请求（start / retry / 自动恢复定时器 /
   * 崩溃重启定时器）排进同一条队列，任何时刻最多一个 launch 在执行。
   * 并发 launch 会让 this.child 被最后者覆盖、握手文件互相踩写、启动计数
   * 错账，被替换的孩子则成为无人看管的孤儿引擎（Task 11 泄漏的根因）。
   */
  private launch(): Promise<void> {
    const run = this.launchQueue.then(() => this.doLaunch())
    this.launchQueue = run.then(
      () => undefined,
      () => undefined,
    )
    return run
  }

  private async doLaunch(): Promise<void> {
    // 状态守卫：stopping 之后的 launch 一律拒绝，绝不与 stop 赛跑 spawn。
    if (this.stopping) return
    this.setState({ status: 'starting', detail: undefined })
    // 换代收尾：上一个孩子若仍活着（retry / 恢复 / 重启定时器与上一轮
    // launch 交叉），必须先有界终止并等到真正退出再 spawn——否则旧引擎
    // 无人看管，端口与进程组一起泄漏。
    const previous = this.child
    if (previous && previous.exitCode === null) {
      await this.terminateLiveChild(previous)
      if (this.stopping) return
    }
    await rm(this.handshakePath, { force: true })
    this.spawnError = null

    const child = spawn(this.options.enginePath, [], {
      env: {
        ...process.env,
        IPCHECK_TOKEN: this.token,
        IPCHECK_DATA_DIR: this.options.dataDir,
        IPCHECK_LOG_LEVEL: process.env.IPCHECK_LOG_LEVEL ?? 'info',
        // 阶段 A 返工：托管模式通知 Go 侧接入代理解析桥（fd 3/4 继承管道）；
        // 独立引擎无此标志，system 模式显式 503，不静默直连。
        IPCHECK_PROXY_BRIDGE: '1',
      },
      // fd 3/4 是阶段 A 的代理解析能力通道（请求/响应两个专用继承管道）；
      // stdout/stderr 照旧只接日志，通道不复用会落盘的流。
      stdio: ['ignore', 'pipe', 'pipe', 'pipe', 'pipe'],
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
    })
    child.once('exit', (code, signal) => {
      if (this.child === child) this.child = null
      this.handleExit(child, code, signal)
    })

    // spawn 之后 stop() 仍可能已经开始：把刚拉起的孩子收掉再走，不留孤儿。
    if (this.stopping) {
      await this.terminateLiveChild(child)
      throw new Error('引擎正在停止，已终止本次启动的子进程')
    }

    try {
      await this.waitForHandshake(child)
      await this.waitForHealth(2000)
    } catch (error) {
      // 握手/健康检查失败但子进程可能还活着（握手超时是最典型场景）：
      // 返回前必须有界终止并等到实际退出，否则端口与内核进程组都会漏。
      await this.terminateLiveChild(child)
      throw error
    }
    // 握手/健康检查期间 stop() 可能已经开始：收掉刚就绪的孩子并如实报错，
    // 不允许在 stopping 之后仍对外宣布 ready。
    if (this.stopping) {
      await this.terminateLiveChild(child)
      throw new Error('引擎正在停止，本次启动已中止')
    }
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
      if (this.spawnError) throw this.spawnError
      if (child.exitCode !== null) {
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
    if (this.child === child) this.child = null
    // supervisor 主动终止的孩子（握手超时收尾、换代收尾）：退出是预期结果，
    // 不计入失败、不驱动恢复/重启，否则同一次失败会被入账两次。
    if (this.terminatingChildren.delete(child)) return
    if (this.stopping) {
      this.setState({ status: 'stopped' })
      return
    }
    // 被换代的孩子迟到退出：当前孩子还活着说明看护对象已经换代，这次退出
    // 只是历史噪音——据此调度重启只会叠出并发 launch 与孤儿引擎。
    if (this.child && this.child.exitCode === null) return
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
    if (this.stopping) return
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

    // 上一次尝试可能留下了活着的子进程（握手超时但进程没退）：先收干净再重试，
    // 否则重试会堆出多个引擎，端口与内核进程组都会漏。launch 的失败路径已经
    // await 过 terminateLiveChild，这里是兜底；异步收尾不阻塞状态机。
    const live = this.child
    if (live && live.exitCode === null) void this.terminateLiveChild(live)

    this.restartTimer = setTimeout(() => {
      this.restartTimer = null
      this.launch()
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

  /** 上一次壳层被强杀时留下的引擎：校验命令行后再清理，不按端口盲杀。 */
  private async cleanupOrphan(): Promise<void> {
    if (process.platform === 'win32') return
    try {
      const raw = await readFile(this.handshakePath, 'utf8')
      const info = JSON.parse(raw) as HandshakeInfo
      if (typeof info.pid !== 'number' || info.pid <= 0 || info.pid === process.pid) return
      // 自己正在看护的孩子不是「孤儿」：它的生命周期由 launch/stop 的
      // 有界终止路径负责，这里补一刀只会把一次受控重启搅成失控重启。
      if (info.pid === this.child?.pid) return
      const command = execFileSync('ps', ['-p', String(info.pid), '-o', 'command='], {
        encoding: 'utf8',
      }).trim()
      if (!command.includes('ipcheck-engine')) return
      process.kill(info.pid, 'SIGTERM')
    } catch {
      // 没有残留、进程已退出或无法读取命令行时都不处理
    }
  }
}

/** 退避时长的人话：整秒用「秒」，不足一秒用「毫秒」（测试注入的是毫秒级）。 */
function backoffLabel(ms: number): string {
  if (ms < 1000) return `${ms} 毫秒`
  const seconds = Math.round((ms / 1000) * 10) / 10
  return `${seconds} 秒`
}

function waitForExit(child: ChildProcess, timeoutMs: number): Promise<boolean> {
  if (child.exitCode !== null) return Promise.resolve(true)
  return new Promise((resolve) => {
    let settled = false
    const timer = setTimeout(() => {
      if (settled) return
      settled = true
      resolve(false)
    }, timeoutMs)
    child.once('exit', () => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      resolve(true)
    })
  })
}
