import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Banner,
  Button,
  Card,
  EmptyState,
  IconPlay,
  IconRefresh,
  PageHeader,
  StatusBadge,
  cx,
} from '@ipcheck/ui'
import type { CheckStatus as BadgeStatus } from '@ipcheck/ui'
import { CHECK_ITEM_LABELS, PROTOCOL_LABELS } from '@ipcheck/contracts'
import type {
  CheckEvidence,
  CheckStatus,
  CreateRunRequest,
  NetworkState,
  PurityScore,
  RunJob,
  RunMode,
  RunNodeResult,
} from '@ipcheck/contracts'
import { useEngine } from '../api/engine-context'
import { ENGINE_META_KEY, useAllNodes, useSubscriptions } from '../api/catalog'
import { useRecommendations } from '../api/m4'
import { errorBannerText, errorMessage } from '../api/client'
import {
  RUNS_KEY,
  cancelRun,
  createRun,
  findActiveRun,
  listRuns,
  retryPersist,
  useRunStream,
} from '../api/runs'
import { getNetworkStatus } from '../api/network'
import { RunReport } from '../components/run-report'
import { useConfirmDialog } from '../components/confirm-dialog'
import { formatDateTime, formatDuration, formatNumber } from '../lib/format'

/** 检查项（Word 表14）：默认勾选前三项，测速不勾。 */
const CHECK_ITEM_OPTIONS = [
  { key: 'ai', label: 'AI 服务' },
  { key: 'streaming', label: '流媒体' },
  { key: 'purity', label: '纯净度' },
  { key: 'speed', label: '测速' },
]

/** 运行模式（Word 表14）：默认增量。 */
const RUN_MODE_OPTIONS: { value: RunMode; label: string }[] = [
  { value: 'incremental', label: '增量（复用 IP 画像缓存）' },
  { value: 'full-refresh', label: '全量刷新（绕过缓存并刷新名单）' },
  { value: 'offline-recalc', label: '离线重算（只读本地缓存）' },
]

const RUN_MODE_LABELS: Record<RunMode, string> = {
  incremental: '增量',
  'full-refresh': '全量刷新',
  'offline-recalc': '离线重算',
}

/** 单节点下载量（Word 表14）：10 / 25 / 50 MB，默认 10 MB。 */
const SPEED_VOLUME_OPTIONS = [10, 25, 50]

/**
 * 运行历史每页条数（Qoder v4 第4项）。
 *
 * PRD 表13 只写了「取值 = 历史运行记录，倒序」，没有给运行历史定义分页；
 * 表17 的明细分页口径是「每页 10 条，显示共 N 条」。这里沿用同一口径：
 * 记录全量保留（引擎不再有 200 条静默上限），界面按页展示并显式写出总数，
 * 不静默丢弃、也不让第 201 条之后不可见。
 */
const HISTORY_PAGE_SIZE = 10

/** 待检查节点列表每页条数：10k 节点一次全渲染会拖慢翻页。 */
const NODE_PAGE_SIZE = 250

/** 判定 → 徽标。`unknown` 必须显示成「无法判定」，不能借用「正常」的绿色。 */
const STATUS_BADGE: Record<CheckStatus, { badge: BadgeStatus; label: string }> = {
  ok: { badge: 'ok', label: '正常' },
  restricted: { badge: 'region_blocked', label: '受限' },
  blocked: { badge: 'risk_blocked', label: '拦截' },
  unknown: { badge: 'skipped', label: '无法判定' },
}

function statusLabel(status: CheckStatus): { badge: BadgeStatus; label: string } {
  return STATUS_BADGE[status] ?? { badge: 'skipped', label: status }
}

/**
 * 读一次本机联网状态（PRD 5.1.1（1）②）。
 *
 * 引擎只枚举本机接口，不发外部请求；这里失败一律按 `unknown` 处理——
 * 「问不到」既不能当成在线，也不能当成离线，更不能凭它拦住用户。
 */
async function probeNetworkState(): Promise<NetworkState> {
  try {
    const status = await getNetworkStatus()
    return status.state
  } catch {
    return 'unknown'
  }
}

function evidenceSummary(evidence: CheckEvidence | undefined): string {
  if (!evidence) return '未测'
  const parts: string[] = []
  if (evidence.httpStatus) parts.push(`HTTP ${evidence.httpStatus}`)
  parts.push(`${evidence.latencyMs}ms`)
  if (typeof evidence.mbps === 'number') parts.push(`${evidence.mbps.toFixed(1)} Mbps`)
  if (evidence.detail) parts.push(evidence.detail)
  return parts.join(' · ')
}

function availability(items: Record<string, CheckEvidence> | undefined): string {
  if (!items) return '未测'
  const entries = Object.values(items)
  if (entries.length === 0) return '未测'
  const ok = entries.filter((item) => item.status === 'ok').length
  return `${ok}/${entries.length}`
}

/** 结果行的展开详情：把每个探测的原始证据都摊开，让人能复核判定。 */
function ResultDetail({ result }: { result: RunNodeResult }) {
  const groups: Array<[string, Record<string, CheckEvidence> | undefined]> = [
    ['AI', result.ai],
    ['流媒体', result.streaming],
  ]
  return (
    <div className="app-run-detail">
      <dl className="app-run-detail__list">
        <div>
          <dt>出口 IP</dt>
          <dd className="mono">
            {result.exitIp?.ip ?? '—'}
            {result.exitIp ? ` · ${evidenceSummary(result.exitIp)}` : ''}
          </dd>
        </div>
        <div>
          <dt>纯度</dt>
          <dd>{result.purity ? evidenceSummary(result.purity) : '未测'}</dd>
        </div>
        {groups.map(([label, items]) =>
          items
            ? Object.entries(items).map(([name, evidence]) => (
                <div key={`${label}-${name}`}>
                  <dt>
                    {label} · {name}
                  </dt>
                  <dd>
                    {statusLabel(evidence.status).label} · {evidenceSummary(evidence)}
                  </dd>
                </div>
              ))
            : null,
        )}
        {result.speed && (
          <div>
            <dt>测速</dt>
            <dd>{evidenceSummary(result.speed)}</dd>
          </div>
        )}
      </dl>
      {result.error && <p className="app-run-detail__error">节点错误：{result.error}</p>}
    </div>
  )
}

export function RunsPage() {
  const queryClient = useQueryClient()
  const { hasCapability } = useEngine()
  const checksReady = hasCapability('checks')

  const [selectedNodeIds, setSelectedNodeIds] = useState<string[]>([])
  // Word 表14 的检查范围：默认「手动选择」是本页原有的选节点流程；
  // 「全部节点 / 按地区」由引擎正向筛选，地区来自节点名（未知地区不参与）。
  const [scopeKind, setScopeKind] = useState<'manual' | 'all' | 'region' | 'subscription'>('manual')
  const [selectedRegions, setSelectedRegions] = useState<string[]>([])
  // 表14：按订阅范围——选项为「订阅名」，检查分母 = 该订阅节点数
  const [scopeSubscriptionId, setScopeSubscriptionId] = useState('')
  // Word 表14 的四项任务口径：默认 AI/流媒体/纯净度、测速不勾、10 MB、增量。
  const [checkItems, setCheckItems] = useState<string[]>(['ai', 'streaming', 'purity'])
  const [speedVolumeMB, setSpeedVolumeMB] = useState(10)
  const [runMode, setRunMode] = useState<RunMode>('incremental')
  const speedTest = checkItems.includes('speed')
  const [startedRunId, setStartedRunId] = useState<string | null>(null)
  const [expanded, setExpanded] = useState<string | null>(null)
  const [actionError, setActionError] = useState<string | null>(null)
  const [starting, setStarting] = useState(false)
  const [reportRunId, setReportRunId] = useState<string | null>(null)
  // 用户选「改检查项」后回到检查项编辑：给出明确提示并把焦点交还。
  const [checkItemsHint, setCheckItemsHint] = useState(false)
  // 运行中提交的下一项：显示真实排队位置，且不把「当前任务」视图顶掉。
  const [queuedNext, setQueuedNext] = useState<RunJob | null>(null)
  const checkItemsRef = useRef<HTMLFieldSetElement | null>(null)
  // 发起/确认两条路径共用的一次性闸门：连点也只能落一个任务。
  const submitLock = useRef(false)
  const [retrying, setRetrying] = useState<string | null>(null)
  const [retryOverride, setRetryOverride] = useState<RunJob | null>(null)
  const cancelConfirm = useConfirmDialog()
  const offlineConfirm = useConfirmDialog()

  const nodesQuery = useAllNodes({}, checksReady)
  const subscriptionsQuery = useSubscriptions(checksReady)
  const runsQuery = useQuery({
    queryKey: RUNS_KEY,
    queryFn: ({ signal }) => listRuns(signal),
    enabled: checksReady,
    retry: 0,
    refetchOnWindowFocus: false,
  })

  const nodes = useMemo(() => nodesQuery.data?.items ?? [], [nodesQuery.data])
  // 按地区只列「真的有地区」的代码：未知地区不出现在选项里，避免选了却 0 个节点。
  const availableRegions = useMemo(() => {
    const codes = new Set<string>()
    for (const node of nodes) {
      if (node.region) codes.add(node.region)
    }
    return Array.from(codes).sort()
  }, [nodes])
  const runs = useMemo(() => runsQuery.data?.items ?? [], [runsQuery.data])
  /**
   * 上次退出时被中断的任务（Task 6）。
   *
   * 它们既不能续跑，也不该永远沉默在列表里：用户需要知道「有一次检查没跑完」，
   * 并且能一键按原范围重跑。只取非终态被对账的那批，不影响正常历史。
   */
  const interruptedRuns = useMemo(
    () => runs.filter((run) => run.status === 'interrupted'),
    [runs],
  )
  // 运行历史分页（Qoder v4 第4项）：记录全量来自引擎，按页渲染；
  // 页数随记录增长，超出当前页时钳制到最后一页而不是显示空白。
  const [historyPage, setHistoryPage] = useState(1)
  const historyTotalPages = Math.max(1, Math.ceil(runs.length / HISTORY_PAGE_SIZE))
  const safeHistoryPage = Math.min(Math.max(1, historyPage), historyTotalPages)
  const historyRuns = useMemo(
    () => runs.slice((safeHistoryPage - 1) * HISTORY_PAGE_SIZE, safeHistoryPage * HISTORY_PAGE_SIZE),
    [runs, safeHistoryPage],
  )
  // 待检查节点分页：节点全量仍来自目录，勾选跨页保留，只 slice 渲染。
  const [nodePage, setNodePage] = useState(1)
  const nodeTotalPages = Math.max(1, Math.ceil(nodes.length / NODE_PAGE_SIZE))
  const safeNodePage = Math.min(Math.max(1, nodePage), nodeTotalPages)
  const selectedNodeIdSet = useMemo(() => new Set(selectedNodeIds), [selectedNodeIds])
  const pageNodes = useMemo(
    () => nodes.slice((safeNodePage - 1) * NODE_PAGE_SIZE, safeNodePage * NODE_PAGE_SIZE),
    [nodes, safeNodePage],
  )
  const subscriptions = useMemo(() => subscriptionsQuery.data?.items ?? [], [subscriptionsQuery.data])
  // 表14 流量告警的分母：范围决定检查节点数（手动=勾选数；订阅=该订阅节点数；
  // 全部=库内节点数；地区=命中地区数）。没有真实分母就不显示 GB 数值。
  const scopedNodeCount = useMemo(() => {
    if (scopeKind === 'manual') return selectedNodeIds.length
    if (scopeKind === 'subscription') {
      return subscriptions.find((item) => item.id === scopeSubscriptionId)?.nodeCount ?? 0
    }
    if (scopeKind === 'region') {
      return nodes.filter((node) => node.region && selectedRegions.includes(node.region)).length
    }
    return nodes.length
  }, [scopeKind, selectedNodeIds.length, subscriptions, scopeSubscriptionId, nodes, selectedRegions])
  const activeFromList = findActiveRun(runs)
  const [selectedRunId, setSelectedRunId] = useState<string | null>(null)

  /**
   * 当前任务由两处派生：本页刚发起的那一条，或列表里已在跑的那一条。
   * 用派生值而不是 effect 同步，避免「挂载后再补一次 state」的级联渲染。
   */
  const activeRunId = startedRunId ?? activeFromList?.id ?? null

  const focusedRunId = selectedRunId ?? activeRunId
  const focusedRun = useMemo(
    () => runs.find((run) => run.id === focusedRunId) ?? null,
    [focusedRunId, runs],
  )

  /** 屏 24/25：单次检查报告只展示真实运行快照，不做补算。 */
  const reportRun = useMemo(
    () => runs.find((run) => run.id === reportRunId) ?? null,
    [reportRunId, runs],
  )
  /**
   * 屏 24/25 的可达性：报告卡挂在运行历史之后，点开时它在视口下方（真实
   * 1280×800 窗口实测 KPI 停在 y=1031，用户点「查看报告」看不到任何变化）。
   * 这里只做「打开即滚到报告卡顶部」的定位，不新增数据、动作或页面；
   * jsdom 没有实现 scrollIntoView，故按能力判断后调用。
   */
  const reportCardRef = useRef<HTMLDivElement | null>(null)
  useEffect(() => {
    if (!reportRunId) return
    const node = reportCardRef.current
    if (!node || typeof node.scrollIntoView !== 'function') return
    node.scrollIntoView({ block: 'start' })
  }, [reportRunId])
  // 表15/16 纯净度口径：按报告 runId 从推荐接口取 PurityScore（含拆解与评级）
  const reportRecommendQuery = useRecommendations(
    checksReady && hasCapability('recommendations') && Boolean(reportRunId),
    reportRunId ?? undefined,
  )
  const reportPurityByNode = useMemo(() => {
    const report = reportRecommendQuery.data?.report
    if (!report) return {} as Record<string, PurityScore>
    const map: Record<string, PurityScore> = {}
    for (const candidate of [...report.candidates, ...report.nonCandidates]) {
      map[candidate.nodeId] = candidate.purity
    }
    return map
  }, [reportRecommendQuery.data])
  // 表16 地区可用率：结果本身不带地区，从节点目录补归属
  const nodeRegions = useMemo(() => {
    const map: Record<string, string> = {}
    for (const node of nodes) {
      if (node.region) map[node.id] = node.region
    }
    return map
  }, [nodes])
  // 表16 对比上次：同范围里更早的一条（列表为倒序，取当前之后的第一条）
  const previousRun = useMemo(() => {
    if (!reportRun) return undefined
    const index = runs.findIndex((run) => run.id === reportRun.id)
    if (index < 0) return undefined
    const sameScope = (a: typeof reportRun, b: NonNullable<typeof reportRun>) => {
      // Qoder v2：同范围 = kind + subscriptionId + regions/nodeIds 实际集合一致；
      // 任一不匹配就不比较（显示「没有可对比的历史记录」）。
      if (!a || !b) return false
      if ((a.scope?.kind ?? 'manual') !== (b.scope?.kind ?? 'manual')) return false
      if ((a.scope?.subscriptionId ?? '') !== (b.scope?.subscriptionId ?? '')) return false
      const setEq = (x?: string[], y?: string[]) =>
        JSON.stringify([...(x ?? [])].sort()) === JSON.stringify([...(y ?? [])].sort())
      return setEq(a.scope?.regions, b.scope?.regions) && setEq(a.scope?.nodeIds, b.scope?.nodeIds)
    }
    return runs.slice(index + 1).find((run) => sameScope(run, reportRun))
  }, [reportRun, runs])
  // 表16 对比上次：前次运行的纯净分按其 runId 单独取得（两次检查的拆解不同源）
  const prevRecommendQuery = useRecommendations(
    checksReady && hasCapability('recommendations') && Boolean(previousRun),
    previousRun?.id,
  )
  const prevPurityByNode = useMemo(() => {
    const report = prevRecommendQuery.data?.report
    if (!report) return {} as Record<string, PurityScore>
    const map: Record<string, PurityScore> = {}
    for (const candidate of [...report.candidates, ...report.nonCandidates]) {
      map[candidate.nodeId] = candidate.purity
    }
    return map
  }, [prevRecommendQuery.data])

  const handleFinished = useCallback(
    (finished: RunJob) => {
      setStartedRunId(null)
      setSelectedRunId(finished.id)
      // Qoder v4 第8项：完成瞬间就把终态快照并入列表缓存——只靠 refetch 会有一个
      // 窗口期：SSE 已显示「已完成」，运行历史那一行仍是「运行中」、计数也还是旧值。
      queryClient.setQueryData<{ items: RunJob[]; total: number }>(RUNS_KEY, (current) => {
        const items = current?.items ?? []
        const exists = items.some((run) => run.id === finished.id)
        const next = exists
          ? items.map((run) => (run.id === finished.id ? finished : run))
          : [finished, ...items]
        return { items: next, total: Math.max(next.length, current?.total ?? 0) }
      })
      // meta 计数同样失效，避免概览页沿用陈旧 runs 数。
      void queryClient.invalidateQueries({ queryKey: ENGINE_META_KEY })
      void runsQuery.refetch()
    },
    [queryClient, runsQuery],
  )

  const stream = useRunStream(
    activeRunId,
    focusedRun,
    checksReady && Boolean(activeRunId),
    handleFinished,
  )
  const effectiveRetryOverride = retryOverride?.id === activeRunId ? retryOverride : null
  const job: RunJob | null = effectiveRetryOverride ?? stream.job ?? focusedRun

  const cancelTargetJob = useMemo(() => {
    if (!job || (job.status !== 'running' && job.status !== 'queued')) return null
    return job
  }, [job])

  /**
   * INT-01: 打开取消确认时从 cancelTargetJob 冻结 ID，确认时校验该任务状态。
   * A 再续修 2: 确认时使用最新 stream job 或直接调用 cancelRun 交服务端判断。
   */
  const openCancelConfirm = useCallback(async () => {
    const target = cancelTargetJob
    if (!target) return

    const confirmed = await cancelConfirm.confirm({
      title: '取消检查任务？',
      description: (
        <>
          <p>任务 {target.id}（{statusOfRun(target)}）</p>
          <p>
            已完成 {formatNumber(target.completed)} 个节点的结果会保留；剩余节点不会继续
            检查，本次运行不可续跑（需要时可按原范围重新发起）。
          </p>
        </>
      ),
      confirmLabel: '确认取消',
      cancelLabel: '继续运行',
      testId: 'cancel-confirm',
    })

    if (!confirmed) return

    // A 再续修 2: 使用最新 stream job（若同 ID）或直接调用 cancelRun 让服务端判断
    const latestJob = stream.job
    if (latestJob?.id === target.id) {
      if (latestJob.status !== 'running' && latestJob.status !== 'queued') {
        setActionError(`任务 ${target.id} 已不在运行中，无需取消`)
        return
      }
    }

    setActionError(null)
    try {
      await cancelRun(target.id)
    } catch (error) {
      // 服务端返回 409 表示任务已终态，如实显示
      setActionError(errorBannerText(error))
    }
  }, [cancelTargetJob, cancelConfirm, stream.job])
  /**
   * 屏 24/25：报告只展示真实运行快照，不做补算。
   * Qoder v4/a7：刚结束的任务可能还没被列表刷新合并进来——这时列表里那条仍是
   * 「运行中」的空结果快照，直接用它会让报告先显示「0 个可检查节点」。
   * SSE 的终态快照就是刚刚跑完这一次的真实结果，优先用它。
   */
  const reportRunView = reportRun && stream.job?.id === reportRun.id ? stream.job : reportRun
  // 引擎侧已保证运行中 results 是 []；这里再兜一层，兼容旧引擎/畸形 SSE 发来的
  // `results: null`，避免 job.results.length 直接抛 TypeError 让整页白屏。
  // 引擎侧已保证运行中 results 是 []；这里再兜一层，兼容旧引擎/畸形 SSE 发来的
  // `results: null`，避免 job.results.length 直接抛 TypeError 让整页白屏。
  const results = useMemo(
    () => (job && Array.isArray(job.results) ? job.results : []),
    [job],
  )
  // 表12 排队数：除当前任务外仍在排队的数量（真实来自运行列表）
  const queuedCount = runs.filter((run) => run.status === 'queued' && run.id !== job?.id).length
  // 表12 预计剩余：按已完成节点均耗时外推；没有样本时如实显示「计算中」
  const etaText = useMemo(() => {
    if (!job || job.status !== 'running') return null
    const done = results.filter((item) => item.durationMs > 0)
    if (done.length === 0) return '计算中'
    const avg = done.reduce((sum, item) => sum + item.durationMs, 0) / done.length
    const remaining = Math.max(0, job.total - job.completed)
    return `约 ${formatNumber(Math.round((avg * remaining) / 1000))} 秒`
  }, [job, results])

  /**
   * 进度条读数（Task 14R 视觉层）：
   *
   * 只把既有的 completed / total 画成大字百分比与进度条，不引入新数据源、
   * 不改变进度语义；进度文字行（第 N / 共 M）照旧原样渲染，两者同源。
   * total 为 0（排队中/异常快照）时按 0% 显示，不做除零推算。
   */
  const progressPercent = useMemo(() => {
    if (!job || !Number.isFinite(job.total) || job.total <= 0) return 0
    const ratio = Math.round((job.completed / job.total) * 100)
    return Math.min(100, Math.max(0, ratio))
  }, [job])

  const toggleNode = useCallback((id: string) => {
    setSelectedNodeIds((prev) =>
      prev.includes(id) ? prev.filter((item) => item !== id) : [...prev, id],
    )
  }, [])

  const toggleCheckItem = useCallback((item: string) => {
    setCheckItems((prev) =>
      prev.includes(item) ? prev.filter((value) => value !== item) : [...prev, item],
    )
  }, [])

  const toggleRegion = useCallback((code: string) => {
    setSelectedRegions((prev) =>
      prev.includes(code) ? prev.filter((value) => value !== code) : [...prev, code],
    )
  }, [])

  // 范围就绪：全部节点不需要选；按地区至少选一个；手动选择沿用勾选节点。
  const scopeReady =
    scopeKind === 'all'
      ? true
      : scopeKind === 'subscription'
        ? Boolean(scopeSubscriptionId)
        : scopeKind === 'region'
          ? selectedRegions.length > 0
          : selectedNodeIds.length > 0

  /**
   * 按当前表单构造并提交一次检查。
   *
   * 单独抽出来是因为它有两个入口：正常「开始/排入队列」，以及离线确认后的
   * 「仍然现在跑」。两个入口共用同一份请求体构造，确认路径不能少传范围或检查项。
   */
  const createFromForm = useCallback(() => {
    const base = { speedTest, checkItems, speedVolumeMB, runMode }
    return createRun(
      scopeKind === 'all'
        ? { ...base, scope: { kind: 'all' as const } }
        : scopeKind === 'subscription'
          ? { ...base, scope: { kind: 'subscription' as const, subscriptionId: scopeSubscriptionId } }
          : scopeKind === 'region'
            ? { ...base, scope: { kind: 'region' as const, regions: selectedRegions } }
            : { ...base, nodeIds: selectedNodeIds },
    )
  }, [
    scopeKind,
    scopeSubscriptionId,
    selectedNodeIds,
    selectedRegions,
    speedTest,
    checkItems,
    speedVolumeMB,
    runMode,
  ])

  /**
   * 发起成功后的落点。
   *
   * 已经有活跃任务时**不**把视图切到新任务：用户要看的仍是正在跑的那条进度，
   * 新任务只报真实排队位置（queuePosition 来自引擎，不自己推算）。
   */
  const applyCreated = useCallback(
    (created: RunJob) => {
      if (findActiveRun(runsQuery.data?.items)) {
        setQueuedNext(created)
      } else {
        setQueuedNext(null)
        setSelectedRunId(created.id)
        setStartedRunId(created.id)
      }
      void runsQuery.refetch()
    },
    [runsQuery],
  )

  /**
   * 发起检查（PRD 5.1.1（1）② / 5.1.3）。
   *
   * 只有勾了 AI 服务才需要先看本机联网状态；离线才弹确认，在线与未知都不打断。
   * 已有任务运行时直接入队，按钮语义与排队位置都是真实的。
   * INT-02: 使用 useConfirmDialog 管理离线确认。
   */
  const startRun = useCallback(async () => {
    if (!scopeReady || checkItems.length === 0 || submitLock.current) return
    submitLock.current = true
    setStarting(true)
    setActionError(null)
    setCheckItemsHint(false)
    try {
      if (checkItems.includes('ai')) {
        const state = await probeNetworkState()
        if (state === 'offline') {
          const confirmed = await offlineConfirm.confirm({
            title: '本机当前检测不到外网',
            description: (
              <>
                <p>现在跑会得到「全部不通」的结论，那个结论不是节点的问题</p>
                <p>出口 IP、AI 可用性与流媒体检查都会超时。建议先恢复本机网络，或先取消勾选 AI 服务。</p>
              </>
            ),
            confirmLabel: '仍然现在跑',
            cancelLabel: '改检查项',
            testId: 'offline-confirm',
          })

          if (!confirmed) {
            setCheckItemsHint(true)
            checkItemsRef.current?.focus()
            return
          }
        }
      }
      applyCreated(await createFromForm())
    } catch (error) {
      // 队列满（429 QUEUE_FULL）是唯一的拒绝：如实显示而不是静默重试。
      setActionError(errorBannerText(error))
    } finally {
      submitLock.current = false
      setStarting(false)
    }
  }, [applyCreated, checkItems, createFromForm, scopeReady, offlineConfirm])

  /**
   * 中断任务的重跑路径：用那条运行自己记下的范围 / 检查项 / 模式重建一次任务。
   *
   * 为什么按历史口径而不是当前表单：用户点的是「这次没跑完，再来一次」，
   * 不是「用我现在勾的东西跑」。当前表单可能是别的一组节点，静默换范围等于
   * 让他以为在复现同一次检查。引擎会校验范围是否还有效（节点被删则 422 如实报错）。
   */
  const rerun = useCallback(
    async (run: RunJob) => {
      setStarting(true)
      setActionError(null)
      try {
        const created = await createRun(rerunRequest(run))
        setSelectedRunId(created.id)
        setStartedRunId(created.id)
        void runsQuery.refetch()
      } catch (error) {
        setActionError(errorBannerText(error))
      } finally {
        setStarting(false)
      }
    },
    [runsQuery],
  )

  const handleRetryPersist = useCallback(
    async (id: string) => {
      setRetrying(id)
      setActionError(null)
      try {
        const updated = await retryPersist(id)
        queryClient.setQueryData<{ items: RunJob[]; total: number }>(RUNS_KEY, (current) => {
          const items = current?.items ?? []
          const next = items.map((run) => (run.id === id ? updated : run))
          return { items: next, total: current?.total ?? next.length }
        })
        if (activeRunId === id) {
          setRetryOverride(updated)
        }
        void runsQuery.refetch()
      } catch (error) {
        setActionError(errorBannerText(error))
      } finally {
        setRetrying(null)
      }
    },
    [queryClient, runsQuery, activeRunId],
  )

  const busy = Boolean(activeFromList) || Boolean(activeRunId)
  const allSelected = nodes.length > 0 && selectedNodeIds.length === nodes.length
  /**
   * 运行中提交的下一项：只在它仍处于排队时提示。
   * 一旦引擎把它转成运行中，当前任务卡就是它的真实进度，这里不再重复。
   */
  const queuedNextRun = useMemo(() => {
    if (!queuedNext) return null
    const live = runs.find((run) => run.id === queuedNext.id) ?? queuedNext
    return live.status === 'queued' ? live : null
  }, [queuedNext, runs])

  return (
    <div className="app-page app-page--t14-text">{cancelConfirm.dialog}{offlineConfirm.dialog}
      <PageHeader
        title="检查任务"
        actions={
          <Button
            size="sm"
            variant="primary"
            iconLeft={<IconPlay size={13} />}
            disabled={!checksReady || !scopeReady || checkItems.length === 0 || starting}
            title={
              !checksReady
                ? '引擎未上报 checks 能力'
                : !scopeReady
                  ? scopeKind === 'region'
                    ? '先选择至少一个地区'
                    : '先选择要检查的节点'
                  : checkItems.length === 0
                    ? '至少选择一个检查项'
                    : busy
                      ? '当前有任务在跑：本次会入队并显示排队位置'
                      : '开始检查'
            }
            onClick={() => void startRun()}
          >
            {starting ? '正在启动…' : `${busy ? '排入队列' : '开始检查'}${selectedNodeIds.length > 0 ? `（${selectedNodeIds.length}）` : ''}`}
          </Button>
        }
      />

      {!checksReady && (
        <Banner
          tone="warning"
          title="检查引擎尚未接入"
          description="引擎当前上报 checks=false。为避免把模拟结果当成真实检测，发起入口保持禁用。"
        />
      )}

      {actionError && (
        <Banner
          tone="danger"
          title="操作未完成"
          description={actionError}
          actions={
            <Button size="sm" variant="ghost" onClick={() => setActionError(null)}>
              知道了
            </Button>
          }
        />
      )}

      {queuedNextRun && (
        <div data-testid="queued-next">
          <Banner
            tone="info"
            title={`已排入队列：${queuedNextRun.id}${
              typeof queuedNextRun.queuePosition === 'number' && queuedNextRun.queuePosition > 0
                ? ` · 第 ${formatNumber(queuedNextRun.queuePosition)} 位`
                : ''
            }`}
            description="当前任务结束后会自动开始；排队位置来自引擎，不是界面估算。"
          />
        </div>
      )}

      <Card
        title="待检查节点"
        meta={
          scopeKind === 'manual' && nodes.length > 0
            ? `已选 ${formatNumber(selectedNodeIds.length)} / ${formatNumber(nodes.length)}`
            : undefined
        }
        actions={
          <Button
            size="sm"
            variant="ghost"
            disabled={!checksReady || nodes.length === 0 || scopeKind !== 'manual' || starting}
            onClick={() => setSelectedNodeIds(allSelected ? [] : nodes.map((node) => node.id))}
          >
            {allSelected ? '取消全选' : '全选'}
          </Button>
        }
      >
        <div className="app-run-semantics">
          <label className="app-run-field">
            <span>检查范围</span>
            <select
              aria-label="检查范围"
              value={scopeKind}
              disabled={!checksReady || starting}
              onChange={(event) =>
                setScopeKind(event.target.value as 'manual' | 'all' | 'region' | 'subscription')
              }
            >
              <option value="manual">手动选择</option>
              <option value="all">全部节点</option>
              <option
                value="subscription"
                disabled={subscriptions.length === 0}
                title={subscriptions.length === 0 ? '还没有订阅，先到节点管理导入' : undefined}
              >
                按订阅
              </option>
              <option value="region" disabled={availableRegions.length === 0}>
                按地区
              </option>
            </select>
          </label>
          {scopeKind === 'subscription' && (
            <label className="app-run-field">
              <span>订阅</span>
              <select
                aria-label="按订阅选择"
                value={scopeSubscriptionId}
                disabled={!checksReady || starting || subscriptions.length === 0}
                onChange={(event) => setScopeSubscriptionId(event.target.value)}
              >
                <option value="">选择订阅</option>
                {subscriptions.map((item) => (
                  <option key={item.id} value={item.id}>
                    {item.name}
                  </option>
                ))}
              </select>
            </label>
          )}
          {scopeKind === 'region' && (
            <fieldset className="app-run-field" aria-label="按地区">
              <legend>地区</legend>
              {availableRegions.length === 0 ? (
                <span className="app-muted">节点名里没有可识别的地区</span>
              ) : (
                availableRegions.map((code) => (
                  <label key={code} className="app-check-option">
                    <input
                      type="checkbox"
                      checked={selectedRegions.includes(code)}
                      disabled={!checksReady || starting}
                      onChange={() => toggleRegion(code)}
                    />
                    <span>{code}</span>
                  </label>
                ))
              )}
            </fieldset>
          )}
          <fieldset
            className="app-run-field"
            aria-label="检查项"
            ref={checkItemsRef}
            tabIndex={-1}
          >
            <legend>检查项</legend>
            {CHECK_ITEM_OPTIONS.map((item) => (
              <label key={item.key} className="app-check-option">
                <input
                  type="checkbox"
                  checked={checkItems.includes(item.key)}
                  disabled={!checksReady || starting}
                  onChange={() => toggleCheckItem(item.key)}
                />
                <span>{item.label}</span>
              </label>
            ))}
          </fieldset>
          {checkItemsHint && (
            <p className="app-run-hint" data-testid="check-items-hint" role="note">
              已取消发起：请先调整检查项，再点「{busy ? '排入队列' : '开始检查'}」。
            </p>
          )}
          <label className="app-run-field">
            <span>运行模式</span>
            <select
              aria-label="运行模式"
              value={runMode}
              disabled={!checksReady || starting}
              onChange={(event) => setRunMode(event.target.value as RunMode)}
            >
              {RUN_MODE_OPTIONS.map((option) => (
                <option key={option.value} value={option.value}>
                  {option.label}
                </option>
              ))}
            </select>
          </label>
          {speedTest && (
            <label className="app-run-field">
              <span>单节点下载量</span>
              <select
                aria-label="单节点下载量"
                value={speedVolumeMB}
                disabled={!checksReady || starting}
                onChange={(event) => setSpeedVolumeMB(Number(event.target.value))}
              >
                {SPEED_VOLUME_OPTIONS.map((mb) => (
                  <option key={mb} value={mb}>
                    {mb} MB
                  </option>
                ))}
              </select>
            </label>
          )}
        </div>
        {speedTest && scopedNodeCount > 0 && (
          <p className="app-run-hint" data-testid="traffic-warning" role="note">
            测速将额外产生约 {formatNumber((scopedNodeCount * speedVolumeMB) / 1000)} GB 流量（
            {formatNumber(scopedNodeCount)} 节点 × {speedVolumeMB} MB），任务耗时增加约 2–3 分钟。
          </p>
        )}
        {scopeKind !== 'manual' && (
          <p className="app-run-hint">
            当前范围是「
            {scopeKind === 'all' ? '全部节点' : scopeKind === 'subscription' ? '按订阅' : '按地区'}
            」，节点由引擎筛选，这里的勾选不参与本次检查。
          </p>
        )}
        {nodesQuery.isError ? (
          <Banner
            tone="danger"
            title="读取节点失败"
            description={errorMessage(nodesQuery.error)}
            actions={
              <Button
                size="sm"
                iconLeft={<IconRefresh size={13} />}
                onClick={() => void nodesQuery.refetch()}
              >
                重试
              </Button>
            }
          />
        ) : nodes.length === 0 ? (
          <EmptyState
            compact
            title="还没有可检查的节点"
            description="先在「节点管理」导入订阅，检查只针对你自己的节点。"
          />
        ) : (
          <>
          <ul
            className="app-check-list"
            aria-label="选择待检查节点"
            key={safeNodePage}
          >
            {pageNodes.map((node) => (
              <li key={node.id}>
                <label className={cx('app-check-item', selectedNodeIdSet.has(node.id) && 'is-selected')}>
                  <input
                    type="checkbox"
                    checked={selectedNodeIdSet.has(node.id)}
                    // 运行中仍可勾选：下一次检查要跑哪些节点，用户现在就要能定
                    // （PRD 5.1.1（1）②：只在能力未就绪、提交中、非手动范围时禁用）。
                    disabled={!checksReady || starting || scopeKind !== 'manual'}
                    onChange={() => toggleNode(node.id)}
                  />
                  <span className="app-check-item__name">{node.name}</span>
                  <span className="app-tag">{PROTOCOL_LABELS[node.protocol] ?? node.protocol}</span>
                  <span className="mono app-cell-ellipsis">
                    {node.host}:{node.port}
                  </span>
                </label>
              </li>
            ))}
          </ul>
          {nodeTotalPages > 1 && (
            <div className="app-detail-pagination" data-testid="node-list-pagination">
              <span className="app-muted">
                共 {formatNumber(nodes.length)} 个节点 · 第 {formatNumber(safeNodePage)} /{' '}
                {formatNumber(nodeTotalPages)} 页
              </span>
              <div className="app-row">
                <button
                  type="button"
                  className="app-icon-button"
                  aria-label="待检查节点上一页"
                  disabled={safeNodePage <= 1}
                  onClick={() => setNodePage(safeNodePage - 1)}
                >
                  ‹
                </button>
                <button
                  type="button"
                  className="app-icon-button"
                  aria-label="待检查节点下一页"
                  disabled={safeNodePage >= nodeTotalPages}
                  onClick={() => setNodePage(safeNodePage + 1)}
                >
                  ›
                </button>
              </div>
            </div>
          )}
          </>
        )}
      </Card>

      <Card
        title="当前任务"
        actions={
          job?.status === 'running' || job?.status === 'queued' ? (
            <div className="app-run-actions">
              {stream.reconnects > 0 && (
                <span className="app-tag" role="status">
                  重连 {formatNumber(stream.reconnects)} 次
                </span>
              )}
              <Button size="sm" variant="ghost" onClick={() => void openCancelConfirm()}>
                取消任务
              </Button>
            </div>
          ) : (
            <StatusBadge status="skipped" label={job ? statusOfRun(job) : '引擎空闲'} />
          )
        }
      >
        {/* INT-03: 持久化失败告警 */}
        {job?.persistencePending && (
          <Banner
            tone="warning"
            title="结果尚未持久化"
            description="任务已完成但写入数据库失败，结果仅在内存中。进程退出后将丢失，请尽快重试保存。"
            actions={
              <Button
                size="sm"
                variant="primary"
                disabled={retrying === job.id}
                onClick={() => void handleRetryPersist(job.id)}
              >
                {retrying === job.id ? '保存中…' : '重试保存'}
              </Button>
            }
          />
        )}
        {stream.error && (
          <Banner tone="danger" title="进度流已断开" description={stream.error} />
        )}
        {!job ? (
          <EmptyState
            compact
            icon={<IconPlay size={22} />}
            title="还没有运行中的任务"
            description="选择节点后开始检查，这里会显示第 N / 共 M 个节点、滚动结果与每条判定背后的证据。"
          />
        ) : (
          <>
            {/* 进度可视化（Task 14R 视觉层）：同一 completed/total 的大字读数 +
                进度条；aria-hidden 是因为下方进度文字行已有等价完整信息，
                避免读屏重复播报同一进度。 */}
            <div className="app-run-meter" aria-hidden="true">
              <span className="app-run-meter__pct">{formatNumber(progressPercent)}%</span>
              <span className="app-run-meter__track">
                <span className="app-run-meter__fill" style={{ width: `${progressPercent}%` }} />
              </span>
            </div>
            <div className="app-run-progress" role="status" aria-live="polite">
              <span>
                第 {formatNumber(job.completed)} / 共 {formatNumber(job.total)} 个节点 ·{' '}
                {statusOfRun(job)}
              </span>
              {job.runMode && <span className="app-tag">{RUN_MODE_LABELS[job.runMode]}</span>}
              <span className="app-muted" data-testid="run-scope-summary">
                范围：{scopeLabel(job, subscriptions)} · 检查项：{itemsLabel(job)}
              </span>
              {etaText && (
                <span className="app-muted" data-testid="run-eta">
                  预计剩余 {etaText}
                </span>
              )}
              {job.status === 'queued' && (
                <span className="app-tag" data-testid="run-queue-position">
                  排队中 · 第 {formatNumber(job.queuePosition ?? 0)} 位
                </span>
              )}
              {job.status === 'queued' && queuedCount > 0 && (
                <span className="app-tag" data-testid="run-queue-behind">
                  后面还排着 {formatNumber(queuedCount)} 个任务
                </span>
              )}
              <span className="app-tag">{job.id}</span>
              {job.finishedAt && (
                <span className="app-tag">
                  {/* 中断运行按状态写「中断于」，与报告副标题口径一致。 */}
                  {job.status === 'interrupted' ? '中断于' : '结束于'} {formatDateTime(job.finishedAt)}
                </span>
              )}
              {job.error && <span className="app-tag">任务错误：{job.error}</span>}
            </div>
            {results.length === 0 ? (
              <EmptyState compact title="正在跑第一个节点" description="结果按节点逐个回填，不做占位假数据。" />
            ) : (
              <div className="app-table app-table--results" role="table" aria-label="检查结果">
                <div className="app-table__head" role="row">
                  <span role="columnheader">节点</span>
                  <span role="columnheader">判定</span>
                  <span role="columnheader">出口 IP</span>
                  <span role="columnheader">纯度</span>
                  <span role="columnheader">AI</span>
                  <span role="columnheader">流媒体</span>
                  <span role="columnheader">耗时</span>
                  <span role="columnheader">证据</span>
                </div>
                {results.map((result) => {
                  const label = statusLabel(result.status)
                  const open = expanded === result.nodeId
                  return (
                    <div key={result.nodeId} className="app-table__row-group">
                      <div
                        role="row"
                        tabIndex={0}
                        className={cx('app-table__row', 'app-table__row--clickable', open && 'is-selected')}
                        onClick={() => setExpanded(open ? null : result.nodeId)}
                        onKeyDown={(event) => {
                          // 行内的按钮/输入自己处理按键：行级 Space/Enter 不能再
                          // preventDefault，否则子控件的默认激活会被吃掉（a7 键盘证据发现）。
                          if (event.target !== event.currentTarget) return
                          if (event.key === 'Enter' || event.key === ' ') {
                            event.preventDefault()
                            setExpanded(open ? null : result.nodeId)
                          }
                        }}
                      >
                        <span role="cell" className="app-cell-ellipsis" title={result.nodeName}>
                          {result.nodeName}
                        </span>
                        <span role="cell">
                          <StatusBadge status={label.badge} label={label.label} size="sm" />
                        </span>
                        <span role="cell" className="mono app-cell-ellipsis">
                          {result.exitIp?.ip ?? '—'}
                          {/* 出口漂移（Word 表7 / 5.2.2④）：变化打标，相同明说一致 */}
                          {result.drift && (
                            <span
                              className={cx('app-tag', result.drift.changed && 'app-tag--drift')}
                              title={result.drift.message}
                              data-testid={`drift-${result.nodeId}`}
                            >
                              {result.drift.changed ? '漂移' : '一致'}
                            </span>
                          )}
                        </span>
                        <span role="cell">{result.purity ? statusLabel(result.purity.status).label : '未测'}</span>
                        <span role="cell">{availability(result.ai)}</span>
                        <span role="cell">{availability(result.streaming)}</span>
                        <span role="cell">{formatDuration(result.durationMs)}</span>
                        <span role="cell">
                          <Button size="sm" variant="ghost">
                            {open ? '收起' : '展开'}
                          </Button>
                        </span>
                      </div>
                      {open && <ResultDetail result={result} />}
                    </div>
                  )
                })}
              </div>
            )}
          </>
        )}
      </Card>

      <Card
        title="运行历史"
        actions={
          <div className="app-run-actions">
            <span className="app-tag" data-testid="runs-count">
              {formatNumber(runs.length)} 次运行
            </span>
            <Button
              size="sm"
              variant="ghost"
              iconLeft={<IconRefresh size={13} />}
              disabled={!checksReady}
              onClick={() => void runsQuery.refetch()}
            >
              刷新
            </Button>
          </div>
        }
      >
        {interruptedRuns.length > 0 && (
          <Banner
            tone="warning"
            title={`${formatNumber(interruptedRuns.length)} 个任务在上次退出时被中断`}
            description="中断的任务不能续跑：已完成节点的结果已保留，未完成节点没有结果、也不会被补算。需要完整结论请按原范围重新发起检查。"
            actions={
              <Button
                size="sm"
                variant="primary"
                disabled={starting}
                onClick={() => {
                  const target = interruptedRuns[0]
                  if (target) void rerun(target)
                }}
              >
                重新发起
              </Button>
            }
          />
        )}
        {runs.length === 0 ? (
          <div className="app-table__empty">
            <EmptyState
              compact
              title="还没有检查记录"
              description="完成第一次检查后，每次运行的摘要都会留在这里，并进入单次检查报告。"
            />
          </div>
        ) : (
          <div className="app-table app-table--history" role="table" aria-label="运行历史" data-testid="run-history">
            <div className="app-table__head" role="row">
              <span role="columnheader">任务编号</span>
              <span role="columnheader">状态</span>
              <span role="columnheader">开始时间</span>
              <span role="columnheader">触发方式</span>
              <span role="columnheader">范围</span>
              <span role="columnheader">检查项</span>
              <span role="columnheader">完成</span>
              <span role="columnheader">测速</span>
              <span role="columnheader">耗时</span>
              <span role="columnheader" className="app-table__cell--actions">
                操作
              </span>
            </div>
            {historyRuns.map((run) => (
              <div
                key={run.id}
                role="row"
                tabIndex={0}
                className={cx('app-table__row', 'app-table__row--clickable', run.id === focusedRunId && 'is-selected')}
                onClick={() => setSelectedRunId(run.id)}
                onKeyDown={(event) => {
                  // 同上：Space/Enter 属于行内「查看 / 查看报告」按钮时不要抢。
                  if (event.target !== event.currentTarget) return
                  if (event.key === 'Enter' || event.key === ' ') {
                    event.preventDefault()
                    setSelectedRunId(run.id)
                  }
                }}
              >
                <span role="cell" className="mono app-cell-ellipsis" title={run.id}>
                  {run.id}
                </span>
                <span role="cell">{statusOfRun(run)}</span>
                <span role="cell" title={formatDateTime(run.startedAt)}>
                  {formatDateTime(run.startedAt)}
                </span>
                <span role="cell" className="app-cell-ellipsis" title={triggerLabel(run.trigger)}>
                  {triggerLabel(run.trigger)}
                </span>
                <span role="cell" className="app-cell-ellipsis" title={scopeLabel(run, subscriptions)}>
                  {scopeLabel(run, subscriptions)}
                </span>
                <span role="cell" className="app-cell-ellipsis" title={itemsLabel(run)}>
                  {itemsLabel(run)}
                </span>
                <span role="cell">
                  {formatNumber(run.completed)} / {formatNumber(run.total)}
                </span>
                <span role="cell">{run.speedTest ? '已测' : '未测'}</span>
                <span role="cell">{formatDuration(durationOf(run))}</span>
                <span role="cell" className="app-cell-actions">
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={(event) => {
                      event.stopPropagation()
                      setSelectedRunId(run.id)
                    }}
                  >
                    查看
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    onClick={(event) => {
                      event.stopPropagation()
                      setReportRunId(run.id)
                    }}
                  >
                    查看报告
                  </Button>
                  {/* INT-03: 持久化失败的任务提供重试入口 */}
                  {run.persistencePending && (
                    <Button
                      size="sm"
                      variant="primary"
                      disabled={retrying === run.id}
                      onClick={(event) => {
                        event.stopPropagation()
                        void handleRetryPersist(run.id)
                      }}
                    >
                      {retrying === run.id ? '保存中…' : '重试保存'}
                    </Button>
                  )}
                  {/* 中断的任务给一条直接的恢复路径：不能续跑，但可以重跑。 */}
                  {run.status === 'interrupted' && (
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={starting}
                      onClick={(event) => {
                        event.stopPropagation()
                        void rerun(run)
                      }}
                    >
                      重新发起
                    </Button>
                  )}
                </span>
              </div>
            ))}
          </div>
        )}
        {runs.length > 0 && (
          <div className="app-detail-pagination" data-testid="run-history-pagination">
            <span className="app-muted">
              共 {formatNumber(runs.length)} 条 · 第 {formatNumber(safeHistoryPage)} /{' '}
              {formatNumber(historyTotalPages)} 页
            </span>
            <div className="app-row">
              <button
                type="button"
                className="app-icon-button"
                aria-label="运行历史上一页"
                disabled={safeHistoryPage <= 1}
                onClick={() => setHistoryPage(safeHistoryPage - 1)}
              >
                ‹
              </button>
              <button
                type="button"
                className="app-icon-button"
                aria-label="运行历史下一页"
                disabled={safeHistoryPage >= historyTotalPages}
                onClick={() => setHistoryPage(safeHistoryPage + 1)}
              >
                ›
              </button>
            </div>
          </div>
        )}
        <p className="app-dev-note">
          中止的任务按实际完成的节点数记账：分母是 total，已完成数是 completed，不会把没跑的节点算成失败。
        </p>
      </Card>

      {reportRun && (
        <div className="app-report-anchor" ref={reportCardRef}>
          <Card
            title="单次检查报告"
            subtitle={`任务 ${reportRun.id} · 汇总与节点证据明细`}
            actions={
              <Button size="sm" variant="ghost" onClick={() => setReportRunId(null)}>
                关闭报告
              </Button>
            }
          >
            <RunReport
              job={reportRunView ?? reportRun}
              purityByNode={reportPurityByNode}
              nodeRegions={nodeRegions}
              previousRun={previousRun}
              previousPurityByNode={prevPurityByNode}
            />
          </Card>
        </div>
      )}
    </div>
  )
}

/** 表13 触发方式：引擎 Job.trigger 原样转译；空值=旧任务，如实显示「—」。 */
function triggerLabel(trigger: string | undefined): string {
  switch (trigger) {
    case 'manual':
      return '手动发起'
    case 'schedule':
      return '定时任务'
    case 'subscription-auto-check':
      return '订阅关联体检'
  }
  return '—'
}

/** 表13/表12：范围的可读口径（引擎 scope 字段原样转译，未知不编造）。 */
function scopeLabel(run: RunJob, subscriptions: Array<{ id: string; name: string }>): string {
  const scope = run.scope
  if (!scope || !scope.kind) return '—'
  switch (scope.kind) {
    case 'all':
      return '全部节点'
    case 'manual':
      return `手动选择（${formatNumber(scope.nodeIds?.length ?? 0)} 个）`
    case 'subscription': {
      const name = subscriptions.find((item) => item.id === scope.subscriptionId)?.name
      return name ? `订阅：${name}` : '按订阅'
    }
    case 'region':
      return `按地区（${(scope.regions ?? []).join('、') || '—'}）`
  }
  return scope.kind
}

/** 表13：检查项中文名，以「 / 」连接（表12 范围与检查项行同口径）。 */
function itemsLabel(run: RunJob): string {
  const items = run.checkItems ?? []
  if (items.length === 0) return '—'
  return items.map((item) => CHECK_ITEM_LABELS[item as keyof typeof CHECK_ITEM_LABELS] ?? item).join(' / ')
}

/**
 * 把一条历史运行还原成「再跑一次」的请求体。
 *
 * 口径全部取自那条运行自己记下的字段：范围（scope）、检查项、测速体积、运行模式。
 * 旧任务没有 scope 时按引擎的默认口径（全部节点）下发——与引擎读取历史任务时
 * 补的默认值一致，避免这里悄悄换成用户当前勾选的另一组节点。
 */
function rerunRequest(run: RunJob): CreateRunRequest {
  return {
    scope: run.scope ?? { kind: 'all' },
    speedTest: run.speedTest,
    checkItems: run.checkItems ?? ['ai', 'streaming', 'purity'],
    speedVolumeMB: run.speedVolumeMb ?? 10,
    runMode: run.runMode ?? 'incremental',
  }
}

function durationOf(run: RunJob): number | undefined {
  if (!run.startedAt) return undefined
  const end = run.finishedAt ? Date.parse(run.finishedAt) : Date.now()
  const start = Date.parse(run.startedAt)
  if (!Number.isFinite(start)) return undefined
  return Math.max(0, end - start)
}

function statusOfRun(run: RunJob): string {
  switch (run.status) {
    case 'queued':
      return '排队中'
    case 'running':
      return '运行中'
    case 'done':
      return '已完成'
    case 'canceled':
      return '已取消'
    case 'failed':
      return '失败'
    // Task 6：强退后启动对账把非终态运行改成 interrupted。它不是「运行中」，
    // 也绝不能显示成「已完成」——那会让用户以为结论齐了。
    case 'interrupted':
      return '已中断'
    default:
      return run.status
  }
}
