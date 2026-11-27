import { engineStatusLine, menuBarTitle } from './tray-menu'
import type { TraySnapshot } from './tray-menu'

/**
 * 「运行中任务的托盘进度」取证（v1 审查问题 6）。
 *
 * 之前只证明了空闲态：托盘在**真跑任务时**到底显示什么、进度是不是真的随节点增长，
 * 没有任何证据。这个模块负责三件事，全部走真实引擎 HTTP：
 *   1. 用 paste 方式导入一批本机节点（不发网络请求，只是把链接喂给解析器）；
 *   2. 真的 POST /api/v1/runs 起一次检查；
 *   3. 高频采样托盘快照，把「第几个节点 / 百分比」逐帧记下来。
 *
 * 采样不造假：每一帧都来自 `fetchTraySnapshot`，即引擎 `/api/v1/runs` 的真实返回。
 */

export interface RunEvidenceSource {
  baseUrl: string
  token: string
}

export interface RunSample {
  at: string
  label: string
  runKnown: boolean
  completed: number
  total: number
}

export interface RunEvidenceReport {
  /** 导入的节点数（真实落库数量）。 */
  seeded: number
  runId: string
  /** 采样到的帧；按时间顺序。 */
  samples: RunSample[]
  /** 任务终态（读引擎队列得到）。 */
  finalStatus: string
  /** 采样期间是否真的观察到「正在检查」。 */
  sawRunning: boolean
  /** 进度是否真的前进过（completed 出现两个不同值）。 */
  sawProgress: boolean
  error?: string
}

type FetchLike = (input: string, init?: RequestInit) => Promise<Response>

/** 造一条最小可解析的 ss 链接：凭据是 base64(cipher:password)。 */
export function nodeLink(index: number): string {
  const credential = Buffer.from(`aes-256-gcm:evidence-${index}`, 'utf8').toString('base64')
  return `ss://${credential}@127.0.0.1:${20000 + index}#evidence-${index}`
}

/** 用 paste 方式导入节点：内容是本机生成的链接，不触网。 */
export async function seedNodes(
  source: RunEvidenceSource,
  count: number,
  fetchImpl: FetchLike = (input, init) => fetch(input, init),
): Promise<{ subscriptionId: string; nodes: number }> {
  const content = Array.from({ length: count }, (_, index) => nodeLink(index)).join('\n')
  const response = await fetchImpl(`${source.baseUrl}/api/v1/subscriptions`, {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${source.token}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({ kind: 'paste', name: 'tray-evidence', content }),
  })
  if (!response.ok) {
    throw new Error(`导入节点失败: HTTP ${response.status}`)
  }
  const payload = (await response.json()) as {
    subscription?: { id?: unknown }
    imported?: unknown
  }
  const subscriptionId =
    typeof payload.subscription?.id === 'string' ? payload.subscription.id : ''
  // 引擎回的是 `imported`（真正落库的节点数），不是我们自己数链接。
  return {
    subscriptionId,
    nodes: typeof payload.imported === 'number' ? payload.imported : 0,
  }
}

/**
 * 取全部节点 id（导入后立刻读一次，顺序由引擎给）。
 *
 * 引擎的分页上限是 200：只读一页的话，导入 3000 个节点也只有 200 个真的进了
 * 这次检查——「运行中的任务」会短到看不清，取消也会刚好撞上它已经跑完。
 * 这里按 offset 翻页把 maxNodes 之内的都取回来。
 */
export async function listNodeIds(
  source: RunEvidenceSource,
  fetchImpl: FetchLike = (input, init) => fetch(input, init),
  maxNodes = 4000,
): Promise<string[]> {
  const pageSize = 200
  const ids: string[] = []
  while (ids.length < maxNodes) {
    const response = await fetchImpl(
      `${source.baseUrl}/api/v1/nodes?limit=${pageSize}&offset=${ids.length}`,
      { headers: { Authorization: `Bearer ${source.token}` } },
    )
    if (!response.ok) throw new Error(`读取节点失败: HTTP ${response.status}`)
    const payload = (await response.json()) as { items?: Array<{ id?: unknown }> }
    const items = Array.isArray(payload.items) ? payload.items : []
    const page = items
      .map((item) => (typeof item.id === 'string' ? item.id : ''))
      .filter((id) => id !== '')
    ids.push(...page)
    if (page.length < pageSize) break
  }
  return ids.slice(0, maxNodes)
}

/** 真的起一次检查（测速关掉：取证不需要额外下载流量）。 */
export async function startEvidenceRun(
  source: RunEvidenceSource,
  nodeIds: string[],
  fetchImpl: FetchLike = (input, init) => fetch(input, init),
): Promise<string> {
  const response = await fetchImpl(`${source.baseUrl}/api/v1/runs`, {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${source.token}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({ nodeIds, speedTest: false }),
  })
  const text = await response.text()
  if (!response.ok) {
    throw new Error(`启动检查失败: HTTP ${response.status} ${text.slice(0, 120)}`)
  }
  const payload = JSON.parse(text) as { id?: unknown }
  return typeof payload.id === 'string' ? payload.id : ''
}

/** 读任务终态；读不到就返回空串（不编造状态）。 */
export async function readRunStatus(
  source: RunEvidenceSource,
  runId: string,
  fetchImpl: FetchLike = (input, init) => fetch(input, init),
): Promise<string> {
  const response = await fetchImpl(`${source.baseUrl}/api/v1/runs/${encodeURIComponent(runId)}`, {
    headers: { Authorization: `Bearer ${source.token}` },
  })
  if (!response.ok) return ''
  const payload = (await response.json()) as { status?: unknown }
  return typeof payload.status === 'string' ? payload.status : ''
}

/** 读任务的完整记录（含 completed/total 与终态时间）；读不到返回 null。 */
export async function readRunJob(
  source: RunEvidenceSource,
  runId: string,
  fetchImpl: FetchLike = (input, init) => fetch(input, init),
): Promise<Record<string, unknown> | null> {
  const response = await fetchImpl(`${source.baseUrl}/api/v1/runs/${encodeURIComponent(runId)}`, {
    headers: { Authorization: `Bearer ${source.token}` },
  })
  if (!response.ok) return null
  try {
    return (await response.json()) as Record<string, unknown>
  } catch {
    return null
  }
}

export interface CancelFinalReport {
  seeded: number
  runId: string
  /** 引擎对取消请求的真实答复（202=接受）；0=没发出去。 */
  cancelStatus: number
  cancelOk: boolean
  /** 轮询到的真实终态（'canceled' 预期；'' = 超时没等到，如实记录）。 */
  finalStatus: string
  /** 终态任务的完整快照（completed/total 等），供持久化与审查核对。 */
  finalJob: Record<string, unknown> | null
  pollAttempts: number
  /** 从取消被接受到观察到终态的毫秒数。 */
  waitMs: number
  error?: string
}

/**
 * 「取消之后真的走到 canceled 终态」的取证（attempt2 / rework1 审查点）。
 *
 * attempt1 的运行中退出证据只证明了「取消请求被引擎接受（202）」，没有该
 * runId 随后的终态——审查指出 tray.json 里的 done 属于另一任务，不能替代。
 * 这里走完整链：真导入 → 真起任务 → 真取消 → **轮询同一个 runId 直到终态**，
 * 把终态与任务快照如实带回；超时没等到也如实记录（error 字段），不冒充。
 */
export async function collectCancelFinalEvidence(
  source: RunEvidenceSource,
  options: CollectOptions & { timeoutMs?: number } = {},
): Promise<CancelFinalReport> {
  const { cancelRunningCheck } = await import('./tray-status')
  const fetchImpl: FetchLike = options.fetchImpl ?? ((input, init) => fetch(input, init))
  const wait =
    options.wait ?? ((ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms)))
  const nodes = options.nodes ?? 3000
  const timeoutMs = options.timeoutMs ?? 10_000

  const report: CancelFinalReport = {
    seeded: 0,
    runId: '',
    cancelStatus: 0,
    cancelOk: false,
    finalStatus: '',
    finalJob: null,
    pollAttempts: 0,
    waitMs: 0,
  }
  try {
    const seeded = await seedNodes(source, nodes, fetchImpl)
    report.seeded = seeded.nodes
    if (seeded.nodes === 0) throw new Error('导入后没有解析出任何节点')
    const ids = await listNodeIds(source, fetchImpl)
    if (ids.length === 0) throw new Error('节点列表为空，无法起检查')
    report.runId = await startEvidenceRun(source, ids, fetchImpl)
    if (report.runId === '') throw new Error('启动检查后没有拿到任务 id')

    // 等任务真的 running（最多 5 秒），避免取消打在还没开跑的任务上。
    const runningDeadline = Date.now() + 5_000
    while (Date.now() < runningDeadline) {
      const status = await readRunStatus(source, report.runId, fetchImpl)
      if (status === 'running') break
      if (status !== '' && status !== 'running') throw new Error(`任务在取消前已进入终态 ${status}`)
      await wait(50)
    }

    const outcome = await cancelRunningCheck(source, report.runId, fetchImpl)
    report.cancelStatus = outcome.status
    report.cancelOk = outcome.ok
    if (!outcome.ok) throw new Error(`取消请求未成功：status=${outcome.status}`)

    // 轮询**同一个 runId**直到终态；超时如实记录，不冒充。
    const startedAt = Date.now()
    while (Date.now() - startedAt < timeoutMs) {
      report.pollAttempts += 1
      const status = await readRunStatus(source, report.runId, fetchImpl)
      if (['canceled', 'done', 'failed'].includes(status)) {
        report.finalStatus = status
        report.finalJob = await readRunJob(source, report.runId, fetchImpl)
        report.waitMs = Date.now() - startedAt
        return report
      }
      await wait(100)
    }
    report.waitMs = Date.now() - startedAt
    report.error = `取消后 ${timeoutMs}ms 内未观察到终态（最后读到「${report.finalStatus || '空'}」）`
    return report
  } catch (error) {
    report.error = error instanceof Error ? error.message : String(error)
    return report
  }
}

export interface CollectOptions {
  nodes?: number
  /** 采样上限（毫秒）。 */
  windowMs?: number
  /** 采样间隔（毫秒）。 */
  intervalMs?: number
  now?: () => number
  wait?: (ms: number) => Promise<void>
  /** 注入假 fetch 供单测使用；生产走真实 fetch。 */
  fetchImpl?: FetchLike
}

/**
 * 起一次真实检查并采样托盘状态。
 *
 * 这里的每一步失败都如实写进 `error`，由取证脚本判失败——不能因为"采样窗口内
 * 任务太快结束"就默默放过，那等于没验证。
 */
export async function collectRunningEvidence(
  source: RunEvidenceSource,
  snapshot: () => Promise<TraySnapshot>,
  options: CollectOptions = {},
): Promise<RunEvidenceReport> {
  const nodes = options.nodes ?? 600
  const windowMs = options.windowMs ?? 8000
  // 默认不留间隔：本机一次检查可能只有几十毫秒，采样必须比它更快。
  const intervalMs = options.intervalMs ?? 0
  const now = options.now ?? (() => Date.now())
  const wait = options.wait ?? ((ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms)))
  const fetchImpl: FetchLike = options.fetchImpl ?? ((input, init) => fetch(input, init))

  const report: RunEvidenceReport = {
    seeded: 0,
    runId: '',
    samples: [],
    finalStatus: '',
    sawRunning: false,
    sawProgress: false,
  }
  try {
    const seeded = await seedNodes(source, nodes, fetchImpl)
    report.seeded = seeded.nodes
    if (seeded.nodes === 0) {
      report.error = '导入后没有解析出任何节点'
      return report
    }
    const ids = await listNodeIds(source, fetchImpl)
    if (ids.length === 0) {
      report.error = '节点列表为空，无法起检查'
      return report
    }
    report.runId = await startEvidenceRun(source, ids, fetchImpl)
    if (report.runId === '') {
      report.error = '启动检查后没有拿到任务 id'
      return report
    }

    const deadline = now() + windowMs
    let lastLabel = ''
    let iterations = 0
    while (now() < deadline) {
      iterations += 1
      const state = await snapshot()
      // 记的就是菜单/菜单栏上真正会显示的那两行文案，不是另写一套口径。
      const label = `${engineStatusLine(state)}${menuBarTitle(state) ? ` ｜ ${menuBarTitle(state)}` : ''}`
      // 只记状态变化帧：同样的一帧记 300 次没有信息量。
      if (label !== lastLabel) {
        lastLabel = label
        report.samples.push({
          at: new Date().toISOString(),
          label,
          runKnown: state.runKnown,
          completed: state.run?.completed ?? 0,
          total: state.run?.total ?? 0,
        })
      }
      // 一次检查在本机可能只跑几十毫秒：终态探测不能每帧都打一次，
      // 否则采样频率全被这次请求吃掉，进度就只剩最后一帧。
      if (iterations % 5 === 0) {
        const status = await readRunStatus(source, report.runId, fetchImpl)
        if (status !== '' && status !== 'running') {
          report.finalStatus = status
          break
        }
      }
      if (intervalMs > 0) await wait(intervalMs)
    }
    if (report.finalStatus === '') {
      report.finalStatus = await readRunStatus(source, report.runId, fetchImpl)
    }
    const progressValues = new Set(report.samples.filter((item) => item.total > 0).map((item) => item.completed))
    report.sawRunning = report.samples.some((item) => item.total > 0)
    report.sawProgress = progressValues.size > 1
    return report
  } catch (error) {
    report.error = error instanceof Error ? error.message : String(error)
    return report
  }
}
