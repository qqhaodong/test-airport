import type { ApiErrorBody, AppConfig } from '@ipcheck/contracts'

export class BridgeUnavailableError extends Error {
  constructor() {
    super('桌面桥接不可用：请通过 Electron 应用启动，而不是直接打开浏览器页面。')
    this.name = 'BridgeUnavailableError'
  }
}

export class ApiRequestError extends Error {
  readonly status: number
  readonly code: string
  /**
   * PRD 5.4 的契约码值（run_busy / parse_failed / readonly_mode …）。
   * 引擎的边缘码（PRD 未定义）没有这一项——不要在这里替它编一个。
   */
  readonly prdCode?: string
  /** PRD 四段结构里的「下一步」：由引擎给出，界面直接显示。 */
  readonly advice?: string

  constructor(
    status: number,
    code: string,
    message: string,
    extra: { prdCode?: string; advice?: string } = {},
  ) {
    super(message)
    this.name = 'ApiRequestError'
    this.status = status
    this.code = code
    this.prdCode = extra.prdCode
    this.advice = extra.advice
  }
}

/**
 * 引擎实例已经切换（重启/换端口/换凭据）后才返回的旧响应。
 * 调用方必须丢弃，不能把旧实例的数据写进新状态。
 */
export class StaleEngineResponseError extends Error {
  constructor() {
    super('引擎实例已切换，已丢弃过期响应')
    this.name = 'StaleEngineResponseError'
  }
}

/**
 * 请求在限定时间内没有拿到**完整响应**（含响应体）时抛出。
 *
 * 为什么必须是产品里的真实计时器：引擎进程卡死、accept 后不写响应、或响应体
 * 只发了一半时，`fetch` 会永久挂起。若只在测试里手工 `reject(new AbortError())`，
 * 产品路径依旧没有边界，界面会一直停在「连接中」。
 */
export class ApiTimeoutError extends Error {
  readonly path: string
  readonly timeoutMs: number

  constructor(path: string, timeoutMs: number) {
    super(`请求 ${path} 超过 ${timeoutMs} 毫秒未完成，已取消`)
    this.name = 'ApiTimeoutError'
    this.path = path
    this.timeoutMs = timeoutMs
  }
}

/** 有界超时默认值：本地回环请求，12 秒足够完成一次 meta 往返。 */
export const DEFAULT_REQUEST_TIMEOUT_MS = 12_000

let requestTimeoutMs = DEFAULT_REQUEST_TIMEOUT_MS

/** 调整请求超时（测试与诊断用）。生产不调用即使用默认值。 */
export function setRequestTimeoutMs(ms: number): void {
  if (!Number.isFinite(ms) || ms <= 0) {
    throw new RangeError(`请求超时必须是正数，收到 ${String(ms)}`)
  }
  requestTimeoutMs = ms
}

export function getRequestTimeoutMs(): number {
  return requestTimeoutMs
}

export function resetRequestTimeout(): void {
  requestTimeoutMs = DEFAULT_REQUEST_TIMEOUT_MS
}

let cachedConfig: AppConfig | null = null
let cachedConfigEpoch = 0
let configGeneration = 0

/**
 * 让下一次请求重新从桌面桥读取配置。
 * 引擎重启会换端口、托管模式下还会换 Bearer 凭据，必须显式失效。
 */
export function invalidateRuntimeConfig(): void {
  cachedConfig = null
  cachedConfigEpoch = configGeneration + 1
  configGeneration += 1
}

/** 测试用：清空配置缓存并把代际推进一格。 */
export function resetRuntimeConfig(): void {
  invalidateRuntimeConfig()
}

/** 当前配置代际；每次失效自增，用于丢弃旧实例的迟到响应。 */
export function getConfigGeneration(): number {
  return configGeneration
}

export async function loadConfig(): Promise<AppConfig> {
  if (cachedConfig) return cachedConfig
  if (!window.ipcheck) throw new BridgeUnavailableError()
  // 在 await 之前记录代际：读取期间若实例已切换，这次读到的配置属于旧实例，
  // 不能写进缓存，更不能被标成新代际。
  const startedAt = configGeneration
  const config = await window.ipcheck.getConfig()
  if (startedAt !== configGeneration) {
    throw new StaleEngineResponseError()
  }
  cachedConfig = config
  cachedConfigEpoch = startedAt
  return config
}

function assertSameInstance(usedEpoch: number): void {
  if (usedEpoch !== configGeneration) {
    throw new StaleEngineResponseError()
  }
}

interface RequestDeadline {
  /** 传给 fetch 的信号：超时或调用方取消都会触发。 */
  signal: AbortSignal
  /** 中止原因（超时是 ApiTimeoutError，取消是调用方给的 reason）。 */
  reason: () => unknown
  aborted: () => boolean
  timedOut: () => boolean
  /** 清除计时器与监听，必须在 finally 里调用。 */
  finish: () => void
}

/**
 * 有界超时：自己持有 `setTimeout` + `AbortController`，而不是 `AbortSignal.timeout`，
 * 这样超时点是产品可控、可注入、可被假计时器精确推进的。
 */
function startDeadline(path: string, timeoutMs: number, outer: AbortSignal | null): RequestDeadline {
  const controller = new AbortController()
  let timedOut = false
  let reason: unknown = new DOMException('请求已取消', 'AbortError')

  const timer = setTimeout(() => {
    timedOut = true
    reason = new ApiTimeoutError(path, timeoutMs)
    controller.abort(reason)
  }, timeoutMs)

  const onOuterAbort = (): void => {
    reason = outer?.reason ?? new DOMException('请求已取消', 'AbortError')
    controller.abort(reason)
  }

  if (outer) {
    if (outer.aborted) onOuterAbort()
    else outer.addEventListener('abort', onOuterAbort, { once: true })
  }

  return {
    signal: controller.signal,
    reason: () => reason,
    aborted: () => controller.signal.aborted,
    timedOut: () => timedOut,
    finish: () => {
      clearTimeout(timer)
      outer?.removeEventListener('abort', onOuterAbort)
    },
  }
}

/**
 * 让一个 promise 与中止信号赛跑。
 *
 * 不能只依赖 `fetch(signal)`：响应体解析（`response.json()`）不在 fetch 的
 * 中止语义里一定会被拒绝，只写一半的响应体可以永久挂住。所有可挂起的等待
 * 都必须自己与信号赛跑。
 *
 * **必须无论如何都给传进来的承诺挂上处理器**：入口若直接
 * `return Promise.reject(reason())`，参数里的 `fetch(...)` / `response.json()`
 * 就一个处理器都没有，它会变成渲染进程里没人处理的 `AbortError`——取消是正常
 * 控制流，不该以「未处理异常」的形式冒出来。
 */
function raceWithAbort<T>(
  promise: Promise<T>,
  signal: AbortSignal,
  reason: () => unknown,
): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    let settled = false
    let onAbort: (() => void) | null = null

    const settle = (act: () => void): void => {
      if (settled) return
      settled = true
      if (onAbort) signal.removeEventListener('abort', onAbort)
      act()
    }

    onAbort = () => {
      settle(() => reject(reason()))
    }
    if (signal.aborted) onAbort()
    else signal.addEventListener('abort', onAbort, { once: true })

    promise.then(
      (value) => {
        settle(() => resolve(value))
      },
      (error: unknown) => {
        settle(() => reject(error))
      },
    )
  })
}

/** 把中止原因规范成 Error：取消必须保持 `name === 'AbortError'`，不能被包装成超时。 */
function abortReasonOf(signal: AbortSignal): Error {
  const reason: unknown = signal.reason
  if (reason instanceof Error) return reason
  return new DOMException('请求已取消', 'AbortError')
}


export async function apiRequest<T>(
  path: string,
  init: RequestInit = {},
  options: { timeoutMs?: number } = {},
): Promise<T> {
  const callerSignal = init.signal ?? null
  // 调用方在进入请求层之前就取消了：一个字节都不该再发出去。
  if (callerSignal?.aborted) throw abortReasonOf(callerSignal)

  // 必须在 await 之前捕获代际：若配置已缓存，await 只让出一次微任务，
  // 期间若发生失效，恢复执行时读到的已是新代际，旧配置会被误标成新实例。
  const entryGeneration = configGeneration
  const config = await loadConfig()
  if (entryGeneration !== configGeneration) {
    throw new StaleEngineResponseError()
  }
  const usedEpoch = cachedConfigEpoch
  if (!config.apiBase) {
    throw new ApiRequestError(0, 'ENGINE_UNAVAILABLE', '本地引擎尚未就绪')
  }
  // 读配置期间同样可能被取消（组件卸载、查询 key 被替换），发请求前再确认一次。
  if (callerSignal?.aborted) throw abortReasonOf(callerSignal)

  const timeoutMs = options.timeoutMs ?? requestTimeoutMs
  const deadline = startDeadline(path, timeoutMs, callerSignal)

  try {
    const headers = new Headers(init.headers)
    headers.set('Authorization', `Bearer ${config.token}`)
    if (init.body && !headers.has('Content-Type')) {
      headers.set('Content-Type', 'application/json')
    }

    const response = await raceWithAbort(
      fetch(`${config.apiBase}${path}`, { ...init, headers, signal: deadline.signal }),
      deadline.signal,
      deadline.reason,
    )
    assertSameInstance(usedEpoch)
    if (!response.ok) {
      let payload: ApiErrorBody | null = null
      try {
        payload = (await raceWithAbort(
          response.json(),
          deadline.signal,
          deadline.reason,
        )) as ApiErrorBody
      } catch (bodyError) {
        // 超时/取消要如实上抛；响应体不是 JSON 则保留 HTTP 状态码
        if (deadline.aborted()) throw bodyError
        payload = null
      }
      // 解析响应体期间实例也可能切换，必须再校验一次
      assertSameInstance(usedEpoch)
      throw new ApiRequestError(
        response.status,
        payload?.error.code ?? 'INTERNAL',
        payload?.error.message ?? `请求失败（HTTP ${response.status}）`,
        { prdCode: payload?.error.prdCode, advice: payload?.error.advice },
      )
    }
    if (response.status === 204) {
      return undefined as T
    }
    const payload = (await raceWithAbort(
      response.json(),
      deadline.signal,
      deadline.reason,
    )) as T
    assertSameInstance(usedEpoch)
    return payload
  } catch (error) {
    if (deadline.timedOut()) {
      throw new ApiTimeoutError(path, timeoutMs)
    }
    if (deadline.aborted()) {
      const reason = deadline.reason()
      throw reason instanceof Error ? reason : new DOMException('请求已取消', 'AbortError')
    }
    throw error
  } finally {
    deadline.finish()
  }
}

export function errorMessage(error: unknown): string {
  if (error instanceof Error && error.message) return error.message
  return '未知错误'
}

/**
 * 错误横幅的可见文案：**原因 + PRD 的「下一步」**。
 *
 * PRD 5.4 给每条错误都定义了用户可见提示，四段结构里还要求一个可照做的下一步。
 * 只显示原因会让用户停在「操作未完成」，所以引擎下发了 advice 就一并显示；
 * 没有（边缘码 / 网络层错误）时只给原因，不编造建议。
 */
export function errorBannerText(error: unknown): string {
  const message = errorMessage(error)
  const advice = error instanceof ApiRequestError ? error.advice : undefined
  return advice ? `${message} · 下一步：${advice}` : message
}
