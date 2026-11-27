import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { ChangeEvent } from 'react'
import { useNavigate } from 'react-router-dom'
import {
  Button,
  EmptyState,
  IconAlert,
  IconClose,
  IconPlay,
  IconRefresh,
  SegmentedControl,
} from '@ipcheck/ui'
import type {
  ImportSubscriptionRequest,
  RunJob,
  RunScope,
  SubscriptionKind,
} from '@ipcheck/contracts'
import { MAX_SUBSCRIPTION_BYTES } from '@ipcheck/contracts'
import { errorMessage } from '../api/client'
import {
  describeSubscriptionFailure,
  type SubscriptionFailure,
  type SubscriptionFailureActionKind,
} from '../api/subscription-errors'
import { useAllNodes, useImportSubscription, useSubscriptions } from '../api/catalog'
import { createRun, cancelRun, useRunStream } from '../api/runs'
import { useRecommendations } from '../api/m4'
import { useEngine } from '../api/engine-context'
import { validateRemoteUrl } from './import-subscription-dialog'
import { SubscriptionFailureNotice } from './subscription-failure-notice'
import { describeSourceAccounting } from './import-accounting'

/**
 * 首检引导：Stitch 屏 02-10 的产品化实现。
 *
 *  - FirstRunEntryBar：屏 02/10「未完成入口态」——本机还没有任何检查记录时出现。
 *  - FirstRunGuide：屏 03-09 全屏遮罩三步向导。
 *      第 1 步 导入订阅（03 默认态 / 04 导入失败）
 *      第 2 步 发起检查（05 默认态 / 06 检查中 / 07 内核不可用 / 中止）
 *      第 3 步 看推荐结论（08 候选列表 / 09 0 候选空态）
 *
 * 原则（PRD 5.1.1（1）②③）：
 *  - 第 2 步的范围、节点数、时长与流量全部来自真实节点与订阅；预估按 PRD
 *    的 49 节点基准折算，不写死数字。
 *  - 第 3 步只认本次 runId 命中的真实推荐报告：有候选 → /recommend，
 *    零候选 → /settings/scoring；不再用「判定正常即候选」的旧静态口径。
 *  - 中止留在第 2 步，保留已完成结果与 runId，按实际完成节点数计分母。
 */

export interface FirstRunEntryBarProps {
  onStart: () => void
  /** 「稍后再说」＝跳过（skipped），入口条继续保留；不是「不再提示」。 */
  onSkip?: () => void
}

/** 屏 02/10：首检引导入口条。 */
export function FirstRunEntryBar({ onStart, onSkip }: FirstRunEntryBarProps) {
  /**
   * 无障碍（Task 16R）：`section` 带可访问名后成为 region 地标，VoiceOver 的「地标」
   * 列表能直接跳到这条入口条；标题与说明各自挂 id，读屏按「标题 → 说明 → 两个按钮」
   * 的原次序播报，不改变任何按钮与其行为。
   */
  return (
    <section
      className="app-entry-bar"
      data-testid="first-run-entry-bar"
      aria-labelledby="first-run-entry-title"
      aria-describedby="first-run-entry-desc"
    >
      <div className="app-entry-bar__text">
        <h2 className="app-entry-bar__title" id="first-run-entry-title">
          开始第一次节点体检
        </h2>
        <p className="app-entry-bar__desc" id="first-run-entry-desc">
          三步走完导入 → 检查 → 结果：体检只针对你自己的订阅节点，数据留在本机。
        </p>
      </div>
      <div className="app-entry-bar__actions">
        <Button variant="primary" onClick={onStart}>
          开始首检
        </Button>
        {onSkip && (
          <Button variant="ghost" onClick={onSkip}>
            稍后再说
          </Button>
        )}
      </div>
    </section>
  )
}

export interface FirstRunGuideProps {
  open: boolean
  onClose: () => void
  /** 走到第三步「看全部推荐」时回调（用于记住「已完成」四态）。 */
  onFinish?: () => void
}

/** 屏 03-09：全屏遮罩三步向导；关闭即卸载，状态随挂载重置。 */
export function FirstRunGuide({ open, onClose, onFinish }: FirstRunGuideProps) {
  if (!open) return null
  return <FirstRunGuideContent onClose={onClose} onFinish={onFinish} />
}

const STEP_LABELS = ['导入订阅', '发起检查', '看推荐结论'] as const

const KIND_OPTIONS: Array<{ value: SubscriptionKind; label: string }> = [
  { value: 'url', label: '订阅链接' },
  { value: 'paste', label: '粘贴内容' },
  { value: 'file', label: '本地 YAML' },
]

type ScopeKind = 'all' | 'subscription' | 'region'
type CheckItemKey = 'ai' | 'streaming' | 'purity' | 'speed'

const CHECK_ITEM_OPTIONS: Array<{ key: CheckItemKey; label: string }> = [
  { key: 'ai', label: 'AI 服务' },
  { key: 'streaming', label: '流媒体' },
  { key: 'purity', label: '纯净度' },
  { key: 'speed', label: '测速' },
]

/** PRD 表 14：测速单节点下载量三档，默认 10 MB。 */
const SPEED_VOLUMES = [10, 25, 50] as const

/** 复选/单选行：只补布局，不新增全局 CSS（样式表不在本任务改动范围）。 */
const CHECK_OPTION_STYLE = {
  display: 'flex',
  alignItems: 'center',
  gap: 8,
  padding: '4px 0',
} as const

/** PRD 口径：基础检查 49 个节点 2–3 分钟，含测速 4–6 分钟，按节点数折算。 */
const ESTIMATE_BASE_NODES = 49
const ESTIMATE_BASE_MINUTES = { check: [2, 3] as const, withSpeed: [4, 6] as const }

function formatTraffic(mb: number): string {
  if (mb <= 0) return '约 0 MB'
  if (mb >= 1024) return `约 ${(mb / 1024).toFixed(1)} GB`
  return `约 ${mb} MB`
}

function resultStatusLabel(status: string): string {
  switch (status) {
    case 'ok':
      return '正常'
    case 'restricted':
      return '受限'
    case 'blocked':
      return '拦截'
    default:
      return '无法判定'
  }
}

function FirstRunGuideContent({ onClose, onFinish }: { onClose: () => void; onFinish?: () => void }) {
  const navigate = useNavigate()
  const { hasCapability, refresh, isLoading: engineLoading } = useEngine()
  const checksReady = hasCapability('checks')

  const [step, setStep] = useState<1 | 2 | 3>(1)

  /* ---- 第 1 步：导入（屏 03 / 04） ---- */
  const [kind, setKind] = useState<SubscriptionKind>('url')
  const [url, setUrl] = useState('')
  const [content, setContent] = useState('')
  const [name, setName] = useState('')
  const [localError, setLocalError] = useState<string | null>(null)
  /** 引擎返回的失败：与导入弹窗共用同一份分类（标题 / 原因 / 出路完全一致）。 */
  const [importFailure, setImportFailure] = useState<SubscriptionFailure | null>(null)
  const importMutation = useImportSubscription()
  const [importedNote, setImportedNote] = useState<string | null>(null)
  const [fileName, setFileName] = useState('')
  const fileInputRef = useRef<HTMLInputElement>(null)

  /* ---- 第 2 步：范围 / 检查项 / 预估（屏 05 / 06 / 07） ---- */
  const nodesQuery = useAllNodes({}, true)
  const nodes = useMemo(() => nodesQuery.data?.items ?? [], [nodesQuery.data])
  const subscriptionsQuery = useSubscriptions(true)
  const subscriptions = useMemo(
    () => subscriptionsQuery.data?.items ?? [],
    [subscriptionsQuery.data],
  )

  const [scopeKind, setScopeKind] = useState<ScopeKind>('all')
  /** 空串表示跟随订阅列表的第一项（导入后列表会刷新，不把默认值写死）。 */
  const [subscriptionId, setSubscriptionId] = useState('')
  const [regions, setRegions] = useState<string[]>([])
  const [checks, setChecks] = useState<Record<CheckItemKey, boolean>>({
    ai: true,
    streaming: true,
    purity: true,
    speed: false,
  })
  const [speedVolumeMB, setSpeedVolumeMB] = useState<number>(10)

  const [runId, setRunId] = useState<string | null>(null)
  /** 只控制 SSE 事件流：中止后保留 runId 作为报告来源，但不再订阅终态任务。 */
  const [streamRunId, setStreamRunId] = useState<string | null>(null)
  /** createRun 返回的首个快照：填满 SSE 建立前的空窗，避免点完「开始检查」闪回表单。 */
  const [startedJob, setStartedJob] = useState<RunJob | null>(null)
  const [starting, setStarting] = useState(false)
  const [startError, setStartError] = useState<string | null>(null)
  const [finishedJob, setFinishedJob] = useState<RunJob | null>(null)
  const [abortedJob, setAbortedJob] = useState<RunJob | null>(null)
  const abortingRef = useRef(false)
  /** 中止请求在途时如果任务真的跑完了，用它兜底，避免界面停在既非运行也非完成的空档。 */
  const finishedRef = useRef<RunJob | null>(null)
  const abortHeadingRef = useRef<HTMLHeadingElement>(null)
  /** 首检卡本体：脚本聚焦（tabIndex=-1）与焦点环内含的作用域（Task 16R）。 */
  const dialogRef = useRef<HTMLDivElement>(null)

  /* ---- Task 7：剩余时间、中止确认与 Esc 行为 ---- */
  const [cancelConfirmOpen, setCancelConfirmOpen] = useState(false)
  const [cancelling, setCancelling] = useState(false)
  const [abortError, setAbortError] = useState<string | null>(null)
  const speedTest = checks.speed

  const activeSubscriptionId = subscriptionId || subscriptions[0]?.id || ''
  const activeSubscription = useMemo(
    () => subscriptions.find((item) => item.id === activeSubscriptionId),
    [subscriptions, activeSubscriptionId],
  )

  /** 地区来自节点名推导的真实 region；空地区不参与「按地区」。 */
  const regionOptions = useMemo(() => {
    const counts = new Map<string, number>()
    for (const node of nodes) {
      const code = node.region?.trim().toUpperCase()
      if (!code) continue
      counts.set(code, (counts.get(code) ?? 0) + 1)
    }
    return [...counts.entries()].sort(([a], [b]) => a.localeCompare(b))
  }, [nodes])

  const scopedNodes = useMemo(() => {
    if (scopeKind === 'all') return nodes
    if (scopeKind === 'subscription') {
      if (!activeSubscriptionId) return []
      return nodes.filter((node) => node.subscriptionId === activeSubscriptionId)
    }
    const wanted = new Set(regions.map((code) => code.toUpperCase()))
    return nodes.filter((node) => {
      const code = node.region?.trim().toUpperCase()
      return Boolean(code && wanted.has(code))
    })
  }, [nodes, scopeKind, activeSubscriptionId, regions])

  const nodeCount = scopedNodes.length
  const selectedCheckItems = useMemo(
    () => CHECK_ITEM_OPTIONS.filter((item) => checks[item.key]).map((item) => item.key),
    [checks],
  )

  /**
   * PRD 预估口径：分钟数按节点数相对 49 个节点的倍率折算；测速未勾选时
   * 额外流量为 0，勾选后 = 范围节点数 × 单节点下载量。没有节点时不编数字。
   */
  const estimate = useMemo(() => {
    const base = speedTest ? ESTIMATE_BASE_MINUTES.withSpeed : ESTIMATE_BASE_MINUTES.check
    const factor = nodeCount / ESTIMATE_BASE_NODES
    const low = Math.max(1, Math.ceil(base[0] * factor))
    const high = Math.max(low + 1, Math.ceil(base[1] * factor))
    const trafficMB = speedTest ? nodeCount * speedVolumeMB : 0
    return { low, high, trafficMB }
  }, [nodeCount, speedTest, speedVolumeMB])

  const handleFinished = useCallback((job: RunJob) => {
    finishedRef.current = job
    setFinishedJob(job)
    // 用户已经点了中止：取消请求与 finished 事件可能同时到达，
    // 这时不能把中止伪装成「跑完了」，等 cancel 的真实响应决定停留位置。
    if (abortingRef.current) return
    setStep(3)
  }, [])

  const stream = useRunStream(streamRunId, startedJob, Boolean(streamRunId), handleFinished)
  const liveJob: RunJob | null = stream.job
  const running = Boolean(streamRunId) && (liveJob?.status === 'running' || stream.streaming)

  /**
   * Esc 关闭向导（PRD 明确关闭路径之一）：与卡内关闭按钮同一条 onClose，
   * 但与遮罩不同——遮罩空白处点击不关闭（final-ui-backdrop-and-scheduler-label）。
   * 发起中/中止请求进行中时不响应——这时关掉会让用户失去对本次运行的控制入口。
   *
   * 无障碍（Task 16R）：同一条监听里补**焦点环内含**。真实窗口实测（Tab×14）原来
   * 焦点会直接走到遮罩背后的标题栏、侧栏与 KPI 卡——键盘用户打开首检后按 Tab
   * 根本到不了「开始导入 / 下一步」。这里让 Tab / Shift+Tab 在当前最内层 dialog
   * 内双向回环（中止确认是卡内第二层），不新增任何控件、不改关闭条件与顺序。
   */
  useEffect(() => {
    const focusablesIn = (scope: HTMLElement): HTMLElement[] =>
      Array.from(
        scope.querySelectorAll<HTMLElement>(
          'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])',
        ),
      ).filter((node) => !node.hasAttribute('hidden') && node.getAttribute('aria-hidden') !== 'true')

    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        if (starting || cancelling) return
        onClose()
        return
      }
      if (event.key !== 'Tab') return
      const dialog = dialogRef.current
      if (!dialog) return
      const active = document.activeElement
      const scope =
        (active instanceof HTMLElement
          ? active.closest<HTMLElement>('[role="dialog"]')
          : null) ?? dialog
      const items = focusablesIn(scope)
      if (items.length === 0) {
        event.preventDefault()
        scope.focus()
        return
      }
      const first = items[0]
      const last = items[items.length - 1]
      if (!first || !last) {
        event.preventDefault()
        scope.focus()
        return
      }
      const inside = active instanceof HTMLElement && scope.contains(active)
      if (!event.shiftKey && (!inside || active === last)) {
        event.preventDefault()
        first.focus()
      } else if (event.shiftKey && (!inside || active === first || active === scope)) {
        event.preventDefault()
        last.focus()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [onClose, starting, cancelling])

  /**
   * 打开时把焦点送进遮罩（读屏先播报「第一次检查，三步搞定 · dialog」），关闭/卸载时
   * 归还给打开它的元素（入口条「开始首检」或设置页「重新打开引导」）。实测原来打开后
   * activeElement 仍是 body、关闭后焦点落回 body——键盘用户每一步都要从头 Tab。
   */
  useEffect(() => {
    const previous = document.activeElement instanceof HTMLElement ? document.activeElement : null
    dialogRef.current?.focus()
    return () => {
      if (previous && document.contains(previous)) previous.focus()
    }
  }, [])

  /**
   * 剩余时间（Task 7）：按已回填节点的实际耗时估算（均值 × 剩余节点数）。
   * 没有任何样本时如实说「暂无法估算」，不编一个假数字。
   */
  const etaText = useMemo(() => {
    if (!running) return null
    const durations = (liveJob?.results ?? [])
      .map((item) => item.durationMs)
      .filter((value): value is number => typeof value === 'number' && value > 0)
    if (durations.length === 0) {
      return '剩余时间 · 暂无法估算（第 1 个节点回填后按实际耗时估算）'
    }
    const remaining = Math.max((liveJob?.total ?? 0) - (liveJob?.completed ?? 0), 0)
    const avgMs = durations.reduce((sum, value) => sum + value, 0) / durations.length
    const seconds = Math.max(Math.round((avgMs * remaining) / 1000), 1)
    return seconds >= 60
      ? `预计剩余约 ${Math.ceil(seconds / 60)} 分钟（按已完成节点均耗时估算）`
      : `预计剩余约 ${seconds} 秒（按已完成节点均耗时估算）`
  }, [running, liveJob])

  /** 本地 YAML / 文本订阅：只在本机按文本读取，内容随导入请求提交给本地引擎。 */
  const pickFile = useCallback(async (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0]
    // 同一文件重选时也要触发 onChange，否则第二次点击没有任何反应。
    event.target.value = ''
    if (!file) return
    if (file.size > MAX_SUBSCRIPTION_BYTES) {
      setLocalError(`文件超过 4 MiB 上限（当前 ${(file.size / 1024 / 1024).toFixed(1)} MiB）`)
      setContent('')
      setFileName('')
      return
    }
    try {
      const text = await file.text()
      setContent(text)
      setFileName(file.name)
      setName((prev) => (prev.trim() ? prev : file.name.replace(/\.[^.]+$/, '')))
      setLocalError(null)
    } catch {
      setLocalError('读取文件失败，请确认文件是可读的纯文本')
    }
  }, [])

  const submitImport = useCallback(() => {
    setLocalError(null)
    setImportFailure(null)
    if (kind === 'url') {
      const invalid = validateRemoteUrl(url)
      if (invalid) {
        setLocalError(invalid)
        return
      }
    } else if (content.trim() === '') {
      setLocalError(kind === 'file' ? '请先选择一个订阅文件' : '请先粘贴订阅内容')
      return
    }
    const body: ImportSubscriptionRequest = {
      kind,
      ...(name.trim() ? { name: name.trim() } : {}),
      ...(kind === 'url' ? { url: url.trim() } : { content }),
    }
    importMutation.mutate(body, {
      onSuccess: (data) => {
        setImportedNote(`已导入「${data.subscription.name}」：${describeSourceAccounting(data)}`)
        setStep(2)
      },
      // 与导入弹窗同一套分类：标题、原因、出路一致，安全阻断不给重试。
      onError: (error) => setImportFailure(describeSubscriptionFailure(error)),
    })
  }, [content, importMutation, kind, name, url])

  /** 出路按钮：重试重新提交，其余切到对应的导入方式（不经过网络）。 */
  const handleImportFailureAction = useCallback(
    (action: SubscriptionFailureActionKind) => {
      if (action === 'retry') {
        submitImport()
        return
      }
      setKind(action)
      setLocalError(null)
      setImportFailure(null)
    },
    [submitImport],
  )

  const toggleCheck = useCallback((key: CheckItemKey) => {
    setChecks((prev) => ({ ...prev, [key]: !prev[key] }))
  }, [])

  const toggleRegion = useCallback((code: string) => {
    setRegions((prev) => (prev.includes(code) ? prev.filter((item) => item !== code) : [...prev, code]))
  }, [])

  const startRun = useCallback(async () => {
    if (nodeCount === 0 || selectedCheckItems.length === 0) return
    setStarting(true)
    setStartError(null)
    setAbortError(null)
    setAbortedJob(null)
    setFinishedJob(null)
    setStartedJob(null)
    finishedRef.current = null
    try {
      const scope: RunScope =
        scopeKind === 'all'
          ? { kind: 'all' }
          : scopeKind === 'subscription'
            ? { kind: 'subscription', subscriptionId: activeSubscriptionId }
            : {
                kind: 'region',
                regions: regions.map((code) => code.toUpperCase()).sort(),
              }
      const created = await createRun({
        scope,
        speedTest,
        checkItems: selectedCheckItems,
        speedVolumeMB,
        runMode: 'incremental',
      })
      setRunId(created.id)
      setStartedJob(created)
      setStreamRunId(created.id)
    } catch (error) {
      // 屏 07：引擎不可用 / 启动失败都如实进入异常态，保留重试入口。
      setStartError(errorMessage(error))
    } finally {
      setStarting(false)
    }
  }, [
    activeSubscriptionId,
    nodeCount,
    regions,
    scopeKind,
    selectedCheckItems,
    speedTest,
    speedVolumeMB,
  ])

  const retryCheck = useCallback(async () => {
    if (!checksReady) {
      // 引擎还没上报检查能力：先重新探测，能力恢复后表单会自动回来。
      setStartError(null)
      await refresh()
      return
    }
    await startRun()
  }, [checksReady, refresh, startRun])

  /** 有候选：真实完成引导（completed），主操作落在推荐页。 */
  const finishToRecommend = useCallback(() => {
    onFinish?.()
    onClose()
    navigate('/recommend')
  }, [navigate, onClose, onFinish])

  /** 零候选：按 PRD 按「已跳过」处理并保留入口条，主操作落在评分与推荐设置。 */
  const goToScoring = useCallback(() => {
    onClose()
    navigate('/settings/scoring')
  }, [navigate, onClose])

  /** 推荐结论不可用时的诚实出路：关闭遮罩（记 skipped）去看完整报告。 */
  const goToRuns = useCallback(() => {
    onClose()
    navigate('/runs')
  }, [navigate, onClose])

  /** 内核未通过校验时的修复出口（PRD 5.1.1（1）② 异常场景 → 5.1.7（3））。 */
  const goToRuntime = useCallback(() => {
    onClose()
    navigate('/settings/runtime')
  }, [navigate, onClose])

  /** 中止视图出现时把焦点移到标题，读屏能立即读到「检查已中止」。 */
  useEffect(() => {
    if (abortedJob) abortHeadingRef.current?.focus()
  }, [abortedJob])

  /**
   * 确认中止（PRD 5.1.1（1）②）：留在第 2 步的「检查已中止」视图。
   * 取消返回的任务就是报告来源：保留 runId 与已回填结果，分母只用实际
   * 完成的节点数；绝不把中止显示成「完成」或跳到第 3 步。
   */
  const confirmAbort = useCallback(async () => {
    if (!runId || cancelling) return
    abortingRef.current = true
    setCancelling(true)
    setAbortError(null)
    try {
      const job = await cancelRun(runId)
      // 任务已终态：关闭事件流，但保留 runId 作为报告来源。
      setStreamRunId(null)
      setCancelConfirmOpen(false)
      if (job.status === 'done') {
        // 取消与完成撞车：只认引擎返回的完成事实，如实进入第 3 步。
        setAbortedJob(null)
        setFinishedJob(job)
        setStep(3)
      } else {
        setAbortedJob(job)
        setFinishedJob(job)
        setStep(2)
      }
    } catch (error) {
      const settled = finishedRef.current
      if (settled?.status === 'done') {
        // 取消没成功但任务已经完成：只认完成事实，如实进入第 3 步。
        setStreamRunId(null)
        setCancelConfirmOpen(false)
        setAbortedJob(null)
        setFinishedJob(settled)
        setStep(3)
        return
      }
      // 中止失败留在运行中，如实显示原因，可以再试或继续等它跑完。
      setAbortError(errorMessage(error))
    } finally {
      abortingRef.current = false
      setCancelling(false)
    }
  }, [runId, cancelling])

  /* ---- 第 3 步：结果（屏 08 / 09） ---- */
  const results = useMemo(() => finishedJob?.results ?? [], [finishedJob])
  const recommendationsReady = hasCapability('recommendations')
  const recommendationsEnabled =
    step === 3 && checksReady && recommendationsReady && Boolean(runId)
  const recommendationsQuery = useRecommendations(recommendationsEnabled, runId ?? undefined)
  const reportData = recommendationsQuery.data
  const report = reportData?.hasRun ? reportData.report : null
  /** 报告必须与本次 runId 同源；旧缓存或上一次运行的报告不得冒充本次结论。 */
  const reportMatchesRun = Boolean(
    report && runId && (reportData?.runId ?? report.runId) === runId,
  )
  const eligibleCandidates = useMemo(
    () => (reportMatchesRun ? (report?.candidates ?? []).filter((item) => item.eligible) : []),
    [report, reportMatchesRun],
  )
  const top3 = eligibleCandidates.slice(0, 3)

  const kernelUnavailable = !checksReady || startError !== null
  const abortedResults = abortedJob?.results ?? []
  const abortedCompleted = abortedResults.length || abortedJob?.completed || 0
  const abortedTotal = abortedJob?.total ?? abortedCompleted
  const abortedOk = abortedResults.filter((item) => item.status === 'ok').length
  const abortedRate =
    abortedCompleted > 0 ? Math.round((abortedOk / abortedCompleted) * 100) : null

  const completedCount = report?.evaluated ?? results.length
  const scopeLabel =
    scopeKind === 'all'
      ? '全部可用节点'
      : scopeKind === 'subscription'
        ? `订阅「${activeSubscription?.name ?? '—'}」`
        : regions.length > 0
          ? `地区 ${regions.join('、')}`
          : '地区（未选择）'

  return (
    <div className="app-guide-overlay" data-testid="first-run-guide">
      {/* PRD：点击遮罩空白处不关闭首检向导（误触会丢掉导入进度）。
          明确关闭路径只有卡内关闭按钮与 Esc。 */}
      <div className="app-dialog__backdrop" aria-hidden="true" />
      <div
        className="app-guide"
        role="dialog"
        aria-modal="true"
        aria-label="第一次检查，三步搞定"
        data-testid={`guide-step-${step}`}
        ref={dialogRef}
        tabIndex={-1}
      >
        <header className="app-dialog__head">
          <div>
            <h2 className="app-dialog__title">第一次检查，三步搞定</h2>
            {/* 步骤变化是「同页内容替换」：aria-live 播报第 N 步，读屏不必自己重新探索。 */}
            <p className="app-dialog__subtitle" aria-live="polite">
              第 {step} 步 / 共 3 步 · {STEP_LABELS[step - 1]}
            </p>
          </div>
          <button
            type="button"
            className="app-icon-button"
            onClick={onClose}
            aria-label="关闭首检引导"
            disabled={starting}
          >
            <IconClose size={14} />
          </button>
        </header>

        <ol className="app-guide__steps" aria-label="首检步骤">
          {STEP_LABELS.map((label, index) => (
            <li key={label} data-active={step === index + 1} aria-current={step === index + 1 ? 'step' : undefined}>
              <span className="app-guide__step-no">{index + 1}</span>
              {label}
            </li>
          ))}
        </ol>

        <div className="app-dialog__body">
          {step === 1 && (
            <div data-testid="guide-import">
              <SegmentedControl
                ariaLabel="导入方式"
                options={KIND_OPTIONS}
                value={kind}
                onChange={(value) => {
                  setKind(value as SubscriptionKind)
                  setLocalError(null)
                  setImportFailure(null)
                }}
              />
              {kind === 'url' && (
                <label className="app-field">
                  <span className="app-field__label">订阅地址</span>
                  <input
                    className="app-input"
                    type="url"
                    inputMode="url"
                    placeholder="https://example.com/api/v1/client/subscribe?token=..."
                    value={url}
                    disabled={importMutation.isPending}
                    onChange={(event) => setUrl(event.target.value)}
                    aria-label="订阅地址"
                  />
                </label>
              )}
              {kind === 'paste' && (
                <label className="app-field">
                  <span className="app-field__label">订阅内容</span>
                  <textarea
                    className="app-textarea"
                    rows={6}
                    placeholder={
                      '每行一条 ss:// vmess:// vless:// trojan:// hysteria2:// 链接，或整份 base64 订阅\n也可以直接粘贴 Clash / mihomo YAML（含 proxies: 段）'
                    }
                    value={content}
                    disabled={importMutation.isPending}
                    onChange={(event) => setContent(event.target.value)}
                    aria-label="订阅内容"
                  />
                </label>
              )}
              {kind === 'file' && (
                <div className="app-field">
                  <span className="app-field__label">本地订阅文件</span>
                  <div className="app-row">
                    <Button
                      size="sm"
                      onClick={() => fileInputRef.current?.click()}
                      disabled={importMutation.isPending}
                    >
                      选择本地 YAML
                    </Button>
                    <span className="app-muted" data-testid="guide-file-name">
                      {fileName || '尚未选择文件'}
                    </span>
                  </div>
                  <input
                    ref={fileInputRef}
                    type="file"
                    accept=".txt,.conf,.yaml,.yml,text/plain"
                    className="sr-only"
                    aria-label="选择本地订阅文件"
                    onChange={(event) => void pickFile(event)}
                  />
                  <span className="app-muted">
                    支持 .txt / .conf / .yaml / .yml：链接列表、base64 订阅或 Clash / mihomo YAML。
                  </span>
                </div>
              )}
              <label className="app-field">
                <span className="app-field__label">显示名称（可选）</span>
                <input
                  className="app-input"
                  type="text"
                  placeholder="留空时按来源自动命名"
                  value={name}
                  disabled={importMutation.isPending}
                  onChange={(event) => setName(event.target.value)}
                  aria-label="显示名称"
                />
              </label>
              {localError && (
                <div
                  className="app-inline-error"
                  role="alert"
                  data-testid="guide-import-local-error"
                >
                  <IconAlert size={14} />
                  <span>{localError}</span>
                </div>
              )}
              {importFailure && (
                <SubscriptionFailureNotice
                  failure={importFailure}
                  testId="guide-import-error"
                  onAction={handleImportFailureAction}
                  note="失败时向导停留在第 1 步，本次没有创建订阅。"
                />
              )}
              {nodes.length > 0 && (
                <p className="app-muted">
                  本机已有 {nodes.length} 个节点；也可以直接
                  <Button size="sm" variant="ghost" onClick={() => setStep(2)}>
                    跳到检查
                  </Button>
                  。
                </p>
              )}
            </div>
          )}

          {step === 2 && (
            <div data-testid="guide-check">
              {importedNote && <p className="app-muted">{importedNote}</p>}
              {abortedJob ? (
                <div className="app-guide__error" data-testid="guide-aborted">
                  <IconAlert size={18} />
                  <h3 tabIndex={-1} ref={abortHeadingRef}>
                    检查已中止
                  </h3>
                  <p role="status" aria-live="polite">
                    已完成的节点结果会保留，不会当成全部结论。
                  </p>
                  <p>
                    已完成 {abortedCompleted} / 共 {abortedTotal} 个节点
                    {abortedRate !== null
                      ? ` · 正常 ${abortedOk} / 已完成 ${abortedCompleted} · 通过率 ${abortedRate}%（分母为实际完成的 ${abortedCompleted} 个节点）`
                      : ' · 还没有节点回填结果，无法计算通过率'}
                    。
                  </p>
                  <p className="app-muted" data-testid="guide-aborted-run">
                    本次运行编号 <span className="mono">{runId}</span>
                    ：已完成结果与报告来源均已保留，可在检查任务页按此编号回看。
                  </p>
                  {abortedResults.length > 0 && (
                    <ul className="app-check-list" aria-label="已完成的节点结果">
                      {abortedResults.map((item) => (
                        <li key={item.nodeId}>
                          <div className="app-check-item">
                            <span className="app-check-item__name">{item.nodeName}</span>
                            <span className="app-muted">
                              {resultStatusLabel(item.status)}
                              {item.exitIp?.ip ? ` · ${item.exitIp.ip}` : ''}
                            </span>
                          </div>
                        </li>
                      ))}
                    </ul>
                  )}
                  <Button
                    variant="primary"
                    iconLeft={<IconPlay size={13} />}
                    loading={starting}
                    disabled={nodeCount === 0}
                    onClick={() => void startRun()}
                  >
                    重新发起
                  </Button>
                  <p className="app-muted">
                    重新发起会按当前范围与检查项创建一次新运行，不会覆盖上面这次的中止记录。
                  </p>
                </div>
              ) : kernelUnavailable ? (
                <div
                  className="app-guide__error"
                  role="alert"
                  data-testid="guide-kernel-unavailable"
                >
                  <IconAlert size={18} />
                  <h3>{checksReady ? '启动检查失败' : '内核不可用'}</h3>
                  <p>
                    {checksReady
                      ? (startError ?? '引擎拒绝了本次检查请求')
                      : '本地引擎尚未上报检查能力（checks=false），无法发起真实检查。不显示任何模拟结果。'}
                  </p>
                  <Button
                    variant="primary"
                    iconLeft={<IconRefresh size={13} />}
                    loading={starting || engineLoading}
                    onClick={() => void retryCheck()}
                  >
                    重试
                  </Button>
                  {!checksReady && (
                    <Button variant="ghost" onClick={goToRuntime}>
                      去运行参数修复
                    </Button>
                  )}
                </div>
              ) : running ? (
                <div className="app-guide__running" data-testid="guide-check-running">
                  <p role="status" aria-live="polite">
                    正在检查：第 {liveJob?.completed ?? 0} / 共 {liveJob?.total ?? nodeCount} 个节点
                  </p>
                  <progress
                    aria-label="检查进度"
                    value={liveJob?.completed ?? 0}
                    max={Math.max(liveJob?.total ?? nodeCount, 1)}
                    style={{ width: '100%' }}
                  />
                  {liveJob?.results?.length ? (
                    <p className="app-muted">
                      最近完成节点：{liveJob.results[liveJob.results.length - 1]?.nodeName}
                    </p>
                  ) : null}
                  {etaText && (
                    <p className="app-muted" data-testid="guide-eta">
                      {etaText}
                    </p>
                  )}
                  <ul className="app-issue-list" aria-label="已完成节点">
                    {(liveJob?.results ?? []).map((item) => (
                      <li key={item.nodeId}>
                        {item.nodeName} · {resultStatusLabel(item.status)}
                      </li>
                    ))}
                  </ul>
                  <div className="app-row">
                    <Button
                      size="sm"
                      variant="ghost"
                      disabled={cancelling}
                      onClick={() => setCancelConfirmOpen(true)}
                    >
                      中止检查
                    </Button>
                  </div>
                  {abortError && (
                    <p className="app-inline-error" role="alert" data-testid="guide-abort-error">
                      <IconAlert size={14} />
                      <span>中止失败：{abortError}。任务仍在运行，可重试或继续等待。</span>
                    </p>
                  )}
                  <p className="app-muted">进度来自引擎事件流；结果按节点逐个回填，不做占位假数据。</p>
                </div>
              ) : nodesQuery.isError ? (
                <div className="app-inline-error" role="alert">
                  <IconAlert size={14} />
                  <span>读取节点失败：{errorMessage(nodesQuery.error)}</span>
                </div>
              ) : nodes.length === 0 ? (
                <EmptyState
                  compact
                  title="还没有可检查的节点"
                  description="请先在第 1 步导入订阅，检查只针对你自己的节点。"
                  actions={
                    <Button size="sm" onClick={() => setStep(1)}>
                      返回导入
                    </Button>
                  }
                />
              ) : (
                <div>
                  <h3 className="app-guide__section-title">发起第一次检查</h3>
                  <div className="app-field">
                    <span className="app-field__label" id="guide-scope-label">
                      检查范围
                    </span>
                    <div role="radiogroup" aria-labelledby="guide-scope-label" style={{ display: 'flex', flexDirection: 'column' }}>
                      {(
                        [
                          ['all', '全部可用节点'],
                          ['subscription', '按订阅'],
                          ['region', '按地区'],
                        ] as Array<[ScopeKind, string]>
                      ).map(([value, label]) => (
                        <label key={value} className="app-check-option" style={CHECK_OPTION_STYLE}>
                          <input
                            type="radio"
                            name="guide-scope"
                            value={value}
                            checked={scopeKind === value}
                            onChange={() => setScopeKind(value)}
                          />
                          <span>{label}</span>
                        </label>
                      ))}
                    </div>
                  </div>

                  {scopeKind === 'subscription' && (
                    <label className="app-field">
                      <span className="app-field__label">订阅</span>
                      <select
                        className="app-input"
                        aria-label="选择订阅"
                        value={activeSubscriptionId}
                        onChange={(event) => setSubscriptionId(event.target.value)}
                      >
                        {subscriptions.length === 0 ? (
                          <option value="">还没有订阅</option>
                        ) : (
                          subscriptions.map((item) => (
                            <option key={item.id} value={item.id}>
                              {item.name}（{nodes.filter((node) => node.subscriptionId === item.id).length}）
                            </option>
                          ))
                        )}
                      </select>
                      {subscriptionsQuery.isError && (
                        <span className="app-inline-error" role="alert">
                          读取订阅失败：{errorMessage(subscriptionsQuery.error)}
                        </span>
                      )}
                    </label>
                  )}

                  {scopeKind === 'region' && (
                    <fieldset className="app-field" style={{ border: 'none', padding: 0, margin: 0 }}>
                      <legend className="app-field__label">选择地区</legend>
                      {regionOptions.length === 0 ? (
                        <span className="app-muted">
                          当前节点没有可识别的地区；地区来自节点名里的旗帜或地区词。
                        </span>
                      ) : (
                        <div style={{ maxHeight: 160, overflowY: 'auto' }}>
                          {regionOptions.map(([code, count]) => (
                            <label key={code} className="app-check-option" style={CHECK_OPTION_STYLE}>
                              <input
                                type="checkbox"
                                checked={regions.includes(code)}
                                onChange={() => toggleRegion(code)}
                                aria-label={`${code}（${count} 个节点）`}
                              />
                              <span>
                                {code}（{count}）
                              </span>
                            </label>
                          ))}
                        </div>
                      )}
                    </fieldset>
                  )}

                  <div className="app-field">
                    <span className="app-field__label" id="guide-checks-label">
                      检查项
                    </span>
                    <div role="group" aria-labelledby="guide-checks-label" style={{ display: 'flex', flexDirection: 'column' }}>
                      {CHECK_ITEM_OPTIONS.map((item) => (
                        <label key={item.key} className="app-check-option" style={CHECK_OPTION_STYLE}>
                          <input
                            type="checkbox"
                            checked={checks[item.key]}
                            onChange={() => toggleCheck(item.key)}
                          />
                          <span>{item.label}</span>
                        </label>
                      ))}
                    </div>
                  </div>

                  {speedTest && (
                    <div className="app-field">
                      <span className="app-field__label" id="guide-volume-label">
                        单节点下载量
                      </span>
                      <div role="radiogroup" aria-labelledby="guide-volume-label" style={{ display: 'flex', flexDirection: 'column' }}>
                        {SPEED_VOLUMES.map((volume) => (
                          <label key={volume} className="app-check-option" style={CHECK_OPTION_STYLE}>
                            <input
                              type="radio"
                              name="guide-speed-volume"
                              value={volume}
                              checked={speedVolumeMB === volume}
                              onChange={() => setSpeedVolumeMB(volume)}
                            />
                            <span>{volume} MB</span>
                          </label>
                        ))}
                      </div>
                    </div>
                  )}

                  <p className="app-muted" data-testid="guide-scope-summary">
                    本次范围：{scopeLabel} · 共 {nodeCount} 个节点
                  </p>

                  {nodeCount > 0 && (
                    <ul
                      className="app-check-list"
                      aria-label="本次范围节点预览"
                      data-testid="guide-scope-preview"
                      tabIndex={0}
                      style={{ maxHeight: 180, overflowY: 'auto' }}
                    >
                      {scopedNodes.map((node) => (
                        <li key={node.id}>
                          <div className="app-check-item">
                            <span className="app-check-item__name">{node.name}</span>
                            <span className="mono app-cell-ellipsis">
                              {node.host}:{node.port}
                            </span>
                          </div>
                        </li>
                      ))}
                    </ul>
                  )}

                  <p className="app-muted" data-testid="guide-estimate" aria-live="polite">
                    {nodeCount === 0 ? (
                      <>
                        共 0 个节点 · 预计 — · 额外流量 约 0 MB
                      </>
                    ) : (
                      <>
                        共 {nodeCount} 个节点 · 预计 {estimate.low}–{estimate.high} 分钟 · 额外流量{' '}
                        {formatTraffic(estimate.trafficMB)}
                      </>
                    )}
                  </p>
                  <p className="app-muted">
                    {speedTest
                      ? `流量按 ${nodeCount} 个节点 × ${speedVolumeMB} MB 计；测速会占用额外带宽。`
                      : '测速未勾选 · 不产生下载流量；勾选后可选 10 / 25 / 50 MB。'}
                  </p>

                  <p className="app-muted">
                    想手动挑节点、改运行模式，跳过引导后用右下角「新建检查」，那些选项在那里。
                  </p>

                  {nodeCount === 0 && (
                    <p className="app-inline-error" role="alert">
                      <IconAlert size={14} />
                      <span>
                        当前范围没有可检查的节点；换一个范围，或回第 1 步导入订阅。
                      </span>
                    </p>
                  )}
                  {selectedCheckItems.length === 0 && (
                    <p className="app-inline-error" role="alert">
                      <IconAlert size={14} />
                      <span>至少选择一项检查项，否则这次运行没有可执行的探测。</span>
                    </p>
                  )}

                  <Button
                    variant="primary"
                    iconLeft={<IconPlay size={13} />}
                    loading={starting}
                    disabled={nodeCount === 0 || selectedCheckItems.length === 0}
                    onClick={() => void startRun()}
                  >
                    开始检查（{nodeCount}）
                  </Button>
                </div>
              )}
            </div>
          )}

          {step === 3 && (
            <div data-testid="guide-result">
              <h3 className="app-guide__section-title">看推荐结论</h3>
              {!recommendationsReady ? (
                <div data-testid="guide-recommend-unavailable">
                  <EmptyState
                    icon={<IconAlert size={22} />}
                    title="推荐结论暂不可用"
                    description="引擎当前未上报推荐能力（recommendations=false）。这里不会用「判定正常」冒充按门槛筛出的候选。"
                    actions={
                      <Button onClick={goToRuns}>查看完整报告</Button>
                    }
                  />
                </div>
              ) : recommendationsQuery.isLoading ? (
                <p className="app-muted" role="status">
                  正在读取本次运行的推荐结论…
                </p>
              ) : recommendationsQuery.isError ? (
                <div className="app-inline-error" role="alert">
                  <IconAlert size={14} />
                  <span>推荐报告读取失败：{errorMessage(recommendationsQuery.error)}</span>
                  <Button size="sm" onClick={() => void recommendationsQuery.refetch()}>
                    重试
                  </Button>
                </div>
              ) : !reportMatchesRun ? (
                <div data-testid="guide-recommend-unavailable">
                  <EmptyState
                    icon={<IconAlert size={22} />}
                    title="还没有本次运行的推荐报告"
                    description="推荐结论必须由本次 runId 的真实结果生成；没有就先看完整报告，不会展示其他运行的旧结论。"
                    actions={
                      <Button onClick={goToRuns}>查看完整报告</Button>
                    }
                  />
                </div>
              ) : eligibleCandidates.length === 0 ? (
                <div data-testid="guide-zero-candidates">
                  <EmptyState
                    icon={<IconAlert size={22} />}
                    title="当前门槛下没有可用节点"
                    description="没有节点同时满足今天的门槛。可以放宽门槛，也可以先看全部节点的原始判定。"
                    actions={
                      <Button variant="primary" onClick={() => void goToScoring()}>
                        放宽门槛再看
                      </Button>
                    }
                  />
                </div>
              ) : (
                <div data-testid="guide-candidates">
                  <p className="app-muted">
                    本次 {completedCount} 个节点跑完了，按当前门槛筛出 {eligibleCandidates.length}{' '}
                    个可推荐（凡通过门槛的都入选，不按地区去重）。
                  </p>
                  <div data-testid="guide-top3" className="app-guide__top3">
                    <h3 className="app-guide__section-title">Top 3 推荐节点</h3>
                    {report && (
                      <p className="app-muted">
                        当前门槛：纯净度 ≥ {report.thresholds.minPurity} · 速度 ≥{' '}
                        {report.thresholds.minSpeedMbps} Mbps · 延迟 ≤{' '}
                        {report.thresholds.maxLatencyMs}ms
                      </p>
                    )}
                    <ol className="app-check-list" aria-label="Top 3 推荐节点列表">
                      {top3.map((item) => (
                        <li key={item.nodeId}>
                          <div className="app-check-item is-selected">
                            <span className="app-guide__rank">第 {item.rank} 名</span>
                            <span className="app-check-item__name">{item.nodeName}</span>
                            <span className="mono app-cell-ellipsis">
                              {item.exitIp ?? '—'} · Google {item.latencyMs} ms · 纯净{' '}
                              {item.purity.finalScore}
                              {' · '}综合 {item.total}
                            </span>
                          </div>
                        </li>
                      ))}
                    </ol>
                    {eligibleCandidates.length > 3 && (
                      <p className="app-muted">
                        其余 {eligibleCandidates.length - 3} 个在推荐页完整列表。
                      </p>
                    )}
                  </div>
                </div>
              )}
            </div>
          )}
        </div>

        <footer className="app-dialog__foot app-guide__footer">
          {step > 1 && step < 3 && (
            <Button variant="ghost" onClick={() => setStep(1)}>
              上一步
            </Button>
          )}
          <div className="app-row">
            {step === 3 && reportMatchesRun && eligibleCandidates.length > 0 && (
              <Button variant="primary" onClick={finishToRecommend}>
                看全部推荐
              </Button>
            )}
            {step === 1 && (
              <Button variant="primary" loading={importMutation.isPending} onClick={submitImport}>
                开始导入
              </Button>
            )}
          </div>
        </footer>
      </div>

      {/* 中止确认（Task 7）：讲清已完成部分会保留、不可续跑，确认后才取消。 */}
      {cancelConfirmOpen && (
        <div className="app-dialog" role="presentation">
          <div
            className="app-dialog__backdrop"
            onClick={() => !cancelling && setCancelConfirmOpen(false)}
          />
          <div
            className="app-dialog__panel"
            role="dialog"
            aria-modal="true"
            aria-labelledby="guide-cancel-title"
            data-testid="guide-cancel-confirm"
          >
            <header className="app-dialog__head">
              <div>
                <h2 className="app-dialog__title" id="guide-cancel-title">
                  中止本次检查？
                </h2>
                <p className="app-dialog__subtitle">中止会立即停止剩余节点的检查</p>
              </div>
            </header>
            <div className="app-dialog__body">
              <p>
                已完成 {liveJob?.completed ?? 0} 个节点的结果会保留；剩余节点不会继续检查，
                本次运行不可续跑。中止后会停留在这一步，可重新发起。
              </p>
            </div>
            <footer className="app-dialog__foot app-row">
              <Button variant="ghost" disabled={cancelling} onClick={() => setCancelConfirmOpen(false)}>
                继续检查
              </Button>
              <Button variant="danger" loading={cancelling} onClick={() => void confirmAbort()}>
                确认中止
              </Button>
            </footer>
          </div>
        </div>
      )}
    </div>
  )
}
