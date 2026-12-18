import type { EngineState } from '@ipcheck/contracts'
import type { TraySnapshot } from './tray-menu'

/**
 * 托盘的真实状态来源。
 *
 * 壳层自己知道引擎进程活没活（`EngineSupervisor`），但「正在检查第几个节点」
 * 只有引擎知道，所以这里用壳层持有的令牌直接问引擎，**不经过渲染层**：
 * 托盘在窗口关掉之后仍然要显示进度，而窗口关掉时没有渲染进程可问。
 */

export interface TrayStatusSource {
  baseUrl: string
  token: string
}

interface RunItem {
  id?: unknown
  status?: unknown
  total?: unknown
  completed?: unknown
  finishedAt?: unknown
}

interface RunsPayload {
  items?: unknown
}

interface DistributionPayload {
  running?: unknown
  port?: unknown
}

type FetchLike = (input: string, init?: RequestInit) => Promise<Response>

function asNumber(value: unknown, fallback = 0): number {
  return typeof value === 'number' && Number.isFinite(value) ? value : fallback
}

function asString(value: unknown): string {
  return typeof value === 'string' ? value : ''
}

function normalizeRuns(payload: unknown): RunItem[] {
  const items = (payload as RunsPayload | null)?.items
  return Array.isArray(items) ? (items as RunItem[]) : []
}

/**
 * 取一次托盘快照。任何一路失败都不影响其它字段，但「读失败」与「确实没有任务」
 * 必须能区分开：`runKnown` 为 false 表示这次没读到，界面只能说「未知」，
 * 不能把超时当成「引擎空闲」（v1 审查问题 4）。
 */
export async function fetchTraySnapshot(
  source: TrayStatusSource,
  engine: EngineState,
  fetchImpl: FetchLike = (input, init) => fetch(input, init),
  timeoutMs = 1200,
): Promise<TraySnapshot> {
  const empty: TraySnapshot = { engine, runKnown: false, run: null, distribution: null, lastRun: null }
  if (!source.baseUrl || !source.token) return empty

  const headers = { Authorization: `Bearer ${source.token}` }
  const signal = AbortSignal.timeout(timeoutMs)

  const [runsResult, distributionResult] = await Promise.allSettled([
    fetchImpl(`${source.baseUrl}/api/v1/runs`, { headers, signal }),
    fetchImpl(`${source.baseUrl}/api/v1/distribution`, { headers, signal }),
  ])

  let run: TraySnapshot['run'] = null
  let lastRun: TraySnapshot['lastRun'] = null
  let runKnown = false
  if (runsResult.status === 'fulfilled' && runsResult.value.ok) {
    try {
      const payload = await runsResult.value.json()
      const items = normalizeRuns(payload)
      // 只有真的解析出结构才算读到了；否则宁可说「未知」。
      runKnown = Array.isArray((payload as RunsPayload | null)?.items)
      const running = items.find((item) => asString(item.status) === 'running')
      if (running && asString(running.id)) {
        run = {
          id: asString(running.id),
          total: asNumber(running.total),
          completed: asNumber(running.completed),
        }
      }
      const finished = items
        .filter((item) => ['done', 'canceled', 'failed'].includes(asString(item.status)))
        .map((item) => ({
          id: asString(item.id),
          status: asString(item.status),
          finishedAt: asString(item.finishedAt),
        }))
        .filter((item) => item.id !== '' && item.finishedAt !== '')
        .sort((left, right) => Date.parse(right.finishedAt) - Date.parse(left.finishedAt))
      const latest = finished[0]
      if (latest) lastRun = latest
    } catch {
      // 响应不是 JSON 就当作没读到，保持空值
    }
  }

  let distribution: TraySnapshot['distribution'] = null
  if (distributionResult.status === 'fulfilled' && distributionResult.value.ok) {
    try {
      const payload = (await distributionResult.value.json()) as DistributionPayload
      distribution = {
        running: payload.running === true,
        port: asNumber(payload.port),
      }
    } catch {
      distribution = null
    }
  }

  return { engine, runKnown, run, distribution, lastRun }
}

export interface CancelOutcome {
  ok: boolean
  /** 引擎真实回的 HTTP 状态；没发出去（参数缺失/网络异常）时为 0。 */
  status: number
  reason?: string
}

/**
 * 退出时若有任务在跑，先让引擎自己取消（中止任务，不丢已完成结果）。
 *
 * 返回引擎的真实答复，供退出痕迹如实记录：`status=0` 是没发出去，
 * `409` 通常是任务已经结束——都不阻塞退出。
 */
export async function cancelRunningCheck(
  source: TrayStatusSource,
  runId: string,
  fetchImpl: FetchLike = (input, init) => fetch(input, init),
  timeoutMs = 1500,
): Promise<CancelOutcome> {
  if (!source.baseUrl || !source.token || !runId) {
    return { ok: false, status: 0, reason: 'missing-endpoint-or-run' }
  }
  try {
    const response = await fetchImpl(
      `${source.baseUrl}/api/v1/runs/${encodeURIComponent(runId)}/cancel`,
      {
        method: 'POST',
        headers: { Authorization: `Bearer ${source.token}` },
        signal: AbortSignal.timeout(timeoutMs),
      },
    )
    return { ok: response.ok, status: response.status }
  } catch (error) {
    return {
      ok: false,
      status: 0,
      reason: error instanceof Error ? error.message : String(error),
    }
  }
}
