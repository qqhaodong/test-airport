import { useEffect, useRef, useState } from 'react'
import type {
  CreateRunRequest,
  NodeExitHistoryResponse,
  RunEvent,
  RunJob,
  RunListResponse,
} from '@ipcheck/contracts'
import {
  ApiRequestError,
  StaleEngineResponseError,
  apiRequest,
  getConfigGeneration,
  loadConfig,
} from './client'

/**
 * 检查任务：发起、查询、取消，以及进度事件流。
 *
 * 事件流**不能**复用 `apiRequest`：那里有一个 12 秒的总超时，会把正在进行的
 * 长任务当成失败掐断。这里单独实现，超时语义换成「空闲超时」——服务端每
 * 15 秒发一次心跳，连续错过就重连，而不是靠总时长猜。
 */

export const RUNS_KEY = ['runs', 'list'] as const
export const RUN_KEY = ['runs', 'one'] as const

export function listRuns(signal?: AbortSignal): Promise<RunListResponse> {
  return apiRequest<RunListResponse>('/api/v1/runs', { signal })
}

export function getRun(id: string, signal?: AbortSignal): Promise<RunJob> {
  return apiRequest<RunJob>(`/api/v1/runs/${encodeURIComponent(id)}`, { signal })
}

export function createRun(body: CreateRunRequest, signal?: AbortSignal): Promise<RunJob> {
  return apiRequest<RunJob>('/api/v1/runs', {
    method: 'POST',
    body: JSON.stringify(body),
    signal,
  })
}

export function cancelRun(id: string, signal?: AbortSignal): Promise<RunJob> {
  return apiRequest<RunJob>(`/api/v1/runs/${encodeURIComponent(id)}/cancel`, {
    method: 'POST',
    signal,
  })
}

/**
 * INT-03: 补写失败的终态和失败记录。
 * 只对保留的失败快照有效，成功后 persistencePending 消除。
 */
export function retryPersist(id: string, signal?: AbortSignal): Promise<RunJob> {
  return apiRequest<RunJob>(`/api/v1/runs/${encodeURIComponent(id)}/retry`, {
    method: 'POST',
    signal,
  })
}

/**
 * 出口漂移基线（Word 表7 / 5.2.2④）：最近两次已完成检查的出口对比。
 * 没有可比基线时 message 为空字符串——界面不能把「没得比」显示成「一致」。
 */
export function getNodeExitHistory(
  nodeId: string,
  signal?: AbortSignal,
): Promise<NodeExitHistoryResponse> {
  return apiRequest<NodeExitHistoryResponse>(
    `/api/v1/nodes/${encodeURIComponent(nodeId)}/exit-history`,
    { signal },
  )
}

/* ------------------------------------------------------------------ *
 * SSE 解码
 * ------------------------------------------------------------------ */

/** 一帧解析结果。注释帧（心跳 `: ping`）也会返回，用于喂空闲看门狗。 */
export interface SseFrame {
  id?: string
  event?: string
  data?: string
  retry?: number
  comment?: string
}

/**
 * 增量 SSE 解码器。
 *
 * 按 `\n\n` 切帧、按行解析字段，`data:` 多行以 `\n` 连接（HTML 规范要求）。
 * 之所以不用 `EventSource`：它无法带 `Authorization` 头，而引擎的每条路由都要 Bearer。
 */
export function createSseDecoder(): { push: (chunk: string) => SseFrame[] } {
  let buffer = ''

  return {
    push(chunk: string): SseFrame[] {
      buffer += chunk
      const frames: SseFrame[] = []
      let index = buffer.search(/\r?\n\r?\n/)
      while (index >= 0) {
        const raw = buffer.slice(0, index)
        // 跳过紧随其后的空行分隔符（\r\n\r\n 与 \n\n 长度不同）
        const consumed = buffer.slice(index).match(/^\r?\n\r?\n/) as RegExpMatchArray
        buffer = buffer.slice(index + consumed[0].length)
        const frame = parseFrame(raw)
        if (frame) frames.push(frame)
        index = buffer.search(/\r?\n\r?\n/)
      }
      return frames
    },
  }
}

function parseFrame(raw: string): SseFrame | null {
  if (raw === '') return null
  const frame: SseFrame = {}
  const data: string[] = []
  let hasField = false
  for (const line of raw.split(/\r?\n/)) {
    if (line === '') continue
    if (line.startsWith(':')) {
      frame.comment = line.slice(1).trim()
      hasField = true
      continue
    }
    const colon = line.indexOf(':')
    const field = colon === -1 ? line : line.slice(0, colon)
    // 规范规定字段值前的单个空格要吃掉
    const value = colon === -1 ? '' : line.slice(colon + 1).replace(/^ /, '')
    switch (field) {
      case 'id':
        frame.id = value
        hasField = true
        break
      case 'event':
        frame.event = value
        hasField = true
        break
      case 'data':
        data.push(value)
        hasField = true
        break
      case 'retry': {
        const parsed = Number(value)
        if (Number.isInteger(parsed) && parsed >= 0) {
          frame.retry = parsed
          hasField = true
        }
        break
      }
      default:
        break
    }
  }
  if (data.length > 0) frame.data = data.join('\n')
  // `retry:` 常常单独成帧（服务端就是这样发的），不能因为「没有 data」被丢掉。
  if (!hasField) return null
  return frame
}

/* ------------------------------------------------------------------ *
 * 事件流
 * ------------------------------------------------------------------ */

export interface RunStreamOptions {
  signal: AbortSignal
  /** 已收到的事件序号；重连时作为 `Last-Event-ID` 请求头补发。 */
  lastEventId?: number
  /** 连续重试上限；超过后把最后一次错误抛给调用方。 */
  maxRetries?: number
  /** 服务端没给 `retry:` 时的重连间隔。 */
  retryDelayMs?: number
  /** 重连退避上限。 */
  maxRetryDelayMs?: number
  /** 空闲超时：服务端 15 秒一次心跳，默认 45 秒没动静判死。 */
  idleTimeoutMs?: number
}

export interface RunStreamHandlers {
  onEvent: (event: RunEvent) => void
  /** 每一次准备重连都会通知：`attempt` 从 1 开始，`delayMs` 是真实等待时长。 */
  onReconnect?: (attempt: number, delayMs: number) => void
}

const DEFAULT_RETRY_DELAY_MS = 1000
const DEFAULT_MAX_RETRY_DELAY_MS = 10_000
const DEFAULT_IDLE_TIMEOUT_MS = 45_000
const DEFAULT_MAX_RETRIES = 5

class StreamIdleTimeoutError extends Error {
  constructor(ms: number) {
    super(`进度流 ${ms} 毫秒没有任何数据，已判定连接失效`)
    this.name = 'StreamIdleTimeoutError'
  }
}

function sleep(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal.aborted) {
      reject(abortError(signal))
      return
    }
    const timer = setTimeout(() => {
      signal.removeEventListener('abort', onAbort)
      resolve()
    }, ms)
    function onAbort(): void {
      clearTimeout(timer)
      reject(abortError(signal))
    }
    signal.addEventListener('abort', onAbort, { once: true })
  })
}

function abortError(signal: AbortSignal): Error {
  const reason: unknown = signal.reason
  if (reason instanceof Error) return reason
  return new DOMException('请求已取消', 'AbortError')
}

/**
 * 订阅一个任务的进度事件流，直到收到 `finished` 或调用方中止。
 *
 * 断线处理：EOF、网络错误、空闲超时都会**从上次收到的事件序号继续**，
 * 服务端按 `Last-Event-ID` 重放，因此界面不会跳帧，也不会把旧任务的结果
 * 当成当前结果。
 */
export async function streamRunEvents(
  id: string,
  handlers: RunStreamHandlers,
  options: RunStreamOptions,
): Promise<void> {
  const { signal } = options
  const maxRetries = options.maxRetries ?? DEFAULT_MAX_RETRIES
  const idleTimeoutMs = options.idleTimeoutMs ?? DEFAULT_IDLE_TIMEOUT_MS
  const maxDelay = options.maxRetryDelayMs ?? DEFAULT_MAX_RETRY_DELAY_MS
  let lastEventId = options.lastEventId
  let serverRetry: number | undefined
  let attempt = 0

  while (!signal.aborted) {
    const generation = getConfigGeneration()
    try {
      const finished = await readOnce({
        id,
        signal,
        lastEventId,
        idleTimeoutMs,
        handlers,
        onEventId: (value) => {
          lastEventId = value
        },
        onRetry: (value) => {
          serverRetry = value
        },
      })
      if (finished) return
      // 服务端在没有 finished 的情况下关了流：当作断线，按同一序号续传。
      attempt += 1
      if (attempt > maxRetries) {
        throw new ApiRequestError(0, 'STREAM_INTERRUPTED', '进度流多次中断，已停止重连')
      }
      if (generation !== getConfigGeneration()) throw new StaleEngineResponseError()
    } catch (error) {
      if (signal.aborted) return
      if (error instanceof StaleEngineResponseError) throw error
      if (error instanceof ApiRequestError) throw error
      attempt += 1
      if (attempt > maxRetries) throw toError(error)
    }
    const base = serverRetry ?? options.retryDelayMs ?? DEFAULT_RETRY_DELAY_MS
    const delay = Math.min(base * 2 ** (attempt - 1), maxDelay)
    handlers.onReconnect?.(attempt, delay)
    try {
      await sleep(delay, signal)
    } catch {
      return
    }
  }
}

interface ReadOnceOptions {
  id: string
  signal: AbortSignal
  lastEventId?: number
  idleTimeoutMs: number
  handlers: RunStreamHandlers
  onEventId: (value: number) => void
  onRetry: (value: number) => void
}

/** 跑一次连接；返回 true 表示收到 `finished`，false 表示流被提前关掉。 */
async function readOnce(options: ReadOnceOptions): Promise<boolean> {
  const config = await loadConfig()
  if (!config.apiBase) {
    throw new ApiRequestError(0, 'ENGINE_UNAVAILABLE', '本地引擎尚未就绪')
  }
  const headers = new Headers({
    Accept: 'text/event-stream',
    Authorization: `Bearer ${config.token}`,
  })
  if (typeof options.lastEventId === 'number') {
    headers.set('Last-Event-ID', String(options.lastEventId))
  }

  // 空闲看门狗要能单独掐断这一次连接，又不能连带取消调用方的整体订阅，
  // 因此这里再套一层 controller。
  const controller = new AbortController()

  /**
   * 失败信号：空闲超时与外部取消都会让它 reject，`reader.read()` 与它赛跑。
   *
   * 为什么不只靠 `controller.abort()`：中止能否让**读取端**立刻报错取决于实现，
   * 一旦底层连接不响应中止，`read()` 会永久挂住，界面就卡在「进行中」。
   * 这里让每条等待都有确定的失败边界。
   */
  let failWith: ((reason: unknown) => void) | null = null
  const failure = new Promise<never>((_, reject) => {
    failWith = reject
  })
  // 提前挂上处理器：循环正常结束（finished）时这个承诺永远不会被等待，
  // 不能让它在 GC 前变成一个未处理的 rejection。
  void failure.catch(() => undefined)

  const fail = (reason: unknown): void => {
    controller.abort(reason)
    failWith?.(reason)
  }

  const onOuterAbort = (): void => fail(abortError(options.signal))
  if (options.signal.aborted) onOuterAbort()
  else options.signal.addEventListener('abort', onOuterAbort, { once: true })

  let idleTimer: ReturnType<typeof setTimeout> | null = null
  const armIdle = (): void => {
    if (idleTimer) clearTimeout(idleTimer)
    idleTimer = setTimeout(() => {
      fail(new StreamIdleTimeoutError(options.idleTimeoutMs))
    }, options.idleTimeoutMs)
  }

  try {
    armIdle()
    const response = await fetch(
      `${config.apiBase}/api/v1/runs/${encodeURIComponent(options.id)}/events`,
      { headers, signal: controller.signal, cache: 'no-store' },
    )
    if (!response.ok) {
      throw new ApiRequestError(
        response.status,
        response.status === 404 ? 'NOT_FOUND' : 'STREAM_FAILED',
        response.status === 404 ? '任务不存在' : `进度流打开失败（HTTP ${response.status}）`,
      )
    }
    if (!response.body) {
      throw new ApiRequestError(0, 'STREAM_FAILED', '进度流没有响应体')
    }

    const reader = response.body.getReader()
    const textDecoder = new TextDecoder()
    const decoder = createSseDecoder()
    try {
      for (;;) {
        const { value, done } = await Promise.race([reader.read(), failure])
        if (done) return false
        armIdle()
        const chunks = decoder.push(textDecoder.decode(value, { stream: true }))
        for (const chunk of chunks) {
          if (chunk.retry !== undefined) options.onRetry(chunk.retry)
          if (chunk.data === undefined) continue
          const event = decodeEvent(chunk.data)
          if (!event) continue
          options.onEventId(event.id)
          options.handlers.onEvent(event)
          if (event.type === 'finished') return true
        }
      }
    } finally {
      // 提前返回时必须主动释放读取端，否则连接会挂到 GC。
      void reader.cancel().catch(() => undefined)
    }
  } finally {
    if (idleTimer) clearTimeout(idleTimer)
    options.signal.removeEventListener('abort', onOuterAbort)
  }
}

function decodeEvent(raw: string): RunEvent | null {
  try {
    const parsed = JSON.parse(raw) as RunEvent
    if (!parsed || typeof parsed.id !== 'number' || typeof parsed.type !== 'string') return null
    if (!parsed.job) return null
    return parsed
  } catch {
    return null
  }
}

function toError(error: unknown): Error {
  if (error instanceof Error) return error
  return new Error(String(error))
}

/* ------------------------------------------------------------------ *
 * React 绑定
 * ------------------------------------------------------------------ */

export interface RunStreamState {
  /** 最近一次收到的事件（可能来自重连补发）。 */
  event: RunEvent | null
  /** 当前任务快照；事件里带全量 job，因此不需要另外轮询。 */
  job: RunJob | null
  /** 已用掉的重连次数；0 表示流是通的。 */
  reconnects: number
  /** 流彻底断开（重试用尽 / 404）时的原因。 */
  error: string | null
  streaming: boolean
}

/**
 * 订阅某个任务的进度。
 *
 * `initial` 用来给首帧（SSE 连上之前）一个真实快照，避免界面先闪空再回填；
 * 后续一律以事件里的 job 为准，不从别处拼状态。
 *
 * effect 体内**不直接 setState**：状态只在事件回调里更新，`streaming` 等标志
 * 由状态派生。这样避免「挂载即触发一轮额外渲染」，也避免把上一轮订阅的
 * 错误带进新一轮。
 */
export function useRunStream(
  id: string | null,
  initial: RunJob | null,
  enabled: boolean,
  onFinished?: (job: RunJob) => void,
): RunStreamState {
  interface Internal {
    forId: string | null
    event: RunEvent | null
    job: RunJob | null
    reconnects: number
    error: string | null
    finished: boolean
  }

  const [state, setState] = useState<Internal>({
    forId: null,
    event: null,
    job: null,
    reconnects: 0,
    error: null,
    finished: false,
  })

  const finishedRef = useRef(onFinished)
  useEffect(() => {
    finishedRef.current = onFinished
  }, [onFinished])

  const initialRef = useRef(initial)
  useEffect(() => {
    initialRef.current = initial
  }, [initial])

  useEffect(() => {
    if (!id || !enabled) return
    const controller = new AbortController()
    const forId = id

    void streamRunEvents(
      id,
      {
        onEvent: (event) => {
          if (controller.signal.aborted) return
          setState((prev) => ({
            forId,
            event,
            job: event.job,
            reconnects: prev.forId === forId ? prev.reconnects : 0,
            error: null,
            finished: event.type === 'finished',
          }))
          if (event.type === 'finished') finishedRef.current?.(event.job)
        },
        onReconnect: (attempt) => {
          if (controller.signal.aborted) return
          setState((prev) => ({
            forId,
            event: prev.forId === forId ? prev.event : null,
            job: prev.forId === forId ? prev.job : (prev.forId === null ? initialRef.current : null),
            reconnects: attempt,
            error: null,
            finished: prev.forId === forId ? prev.finished : false,
          }))
        },
      },
      { signal: controller.signal },
    ).catch((error: unknown) => {
      if (controller.signal.aborted) return
      setState((prev) => ({
        forId,
        event: prev.forId === forId ? prev.event : null,
        job: prev.forId === forId ? prev.job : (prev.forId === null ? initialRef.current : null),
        reconnects: prev.forId === forId ? prev.reconnects : 0,
        error: error instanceof Error ? error.message : '进度流已断开',
        finished: true,
      }))
    })

    return () => {
      controller.abort()
    }
  }, [enabled, id])

  const current = state.forId === id ? state : null
  return {
    event: current?.event ?? null,
    job: current?.job ?? initial,
    reconnects: current?.reconnects ?? 0,
    error: current?.error ?? null,
    streaming: Boolean(id) && enabled && current !== null && !current.finished && !current.error,
  }
}

/** 让「发起检查」的按钮知道当前是否已有任务在跑（单任务队列的真实约束）。 */
export function findActiveRun(runs: RunJob[] | undefined): RunJob | null {
  // 排队中的任务也算「活跃」：它已经受理、位置会变，界面必须能显示排第几。
  // 但「当前任务」优先取真正在跑的那条：列表是倒序的，刚入队的任务排在最前，
  // 直接取第一条会把正在跑的进度从眼前顶掉（运行中可以继续排下一项）。
  const active = runs?.filter((run) => run.status === 'running' || run.status === 'queued') ?? []
  return active.find((run) => run.status === 'running') ?? active[0] ?? null
}
