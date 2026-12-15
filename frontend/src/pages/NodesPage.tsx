import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { flushSync } from 'react-dom'
import type { KeyboardEvent as ReactKeyboardEvent, MouseEvent as ReactMouseEvent } from 'react'
import { useLocation, useNavigate, useSearchParams } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import {
  Banner,
  Button,
  Card,
  EmptyState,
  IconNodes,
  IconPlus,
  IconRefresh,
  IconSearch,
  PageHeader,
  cx,
} from '@ipcheck/ui'
import { PROTOCOL_LABELS } from '@ipcheck/contracts'
import type { CreateRunRequest, ProxyNode, PurityScore, RunNodeResult, Subscription } from '@ipcheck/contracts'
import { useEngine } from '../api/engine-context'
import { useAllNodes, useNode, useRefreshSubscription, useSubscriptions } from '../api/catalog'
import { useNodesLatestResults } from '../api/latest'
import { useRecommendations } from '../api/m4'
import { RUNS_KEY, createRun, listRuns } from '../api/runs'
import { ApiRequestError, errorMessage } from '../api/client'
import { formatDateTime, formatNumber } from '../lib/format'
import { createNodeCheckSession, isAcceptedNodeCheck } from '../lib/node-check-session'
import type { NodeCheckScope } from '../lib/node-check-session'
import { generateRequestId } from '../lib/request-id'
import { describeAutoCheckFailure, describeSourceAccounting } from '../components/import-accounting'
import { describeCron } from '../components/schedule-panel'
import { CHECKS_UNAVAILABLE_HINT, CHECKS_UNAVAILABLE_NOTICE } from '../components/checks-gate'
import { ImportSubscriptionDialog } from '../components/import-subscription-dialog'
import { NodeContextMenu } from '../components/node-context-menu'
import { NodeDetailDrawer } from '../components/node-detail-drawer'
import { needsRefreshHint, staleFor, staleMessage } from '../lib/config-stale'
import { restoreFocusAfterClose, focusMainContent } from '../app/focus-target'
import {
  badgeTone,
  driftChanged,
  exitIpText,
  latencyText,
  matchesAiFilter,
  nodeOverallState,
  purityCellText,
  purityRatingHint,
  serviceState,
  speedText,
} from '../lib/node-result'

const PROTOCOL_OPTIONS = Object.entries(PROTOCOL_LABELS) as Array<[NodeProtocolKey, string]>
type NodeProtocolKey = ProxyNode['protocol']

const AI_FILTERS = ['全部 AI 状态', 'AI 全可用', 'ChatGPT 可用', 'Claude 可用', 'Gemini 可用', '含区域受限']

/** 表7 可排序的三列（Google 延迟 / 纯净分 / 速度）。 */
type SortKey = 'google' | 'purity' | 'speed'

const AI_SERVICE_KEYS = ['chatgpt', 'claude', 'gemini'] as const
const AI_BADGE_LABELS: Record<(typeof AI_SERVICE_KEYS)[number], string> = {
  chatgpt: 'GPT',
  claude: 'CLD',
  gemini: 'GEM',
}

const CHECK_ITEMS_FOR_NODE_ACTIONS = ['ai', 'purity']

const REGION_LOCAL = '__local__'

const NODES_PAGE_SIZE = 250

type PageGroup = { id: string; nodes: ProxyNode[]; count: number }

const recheckSession = createNodeCheckSession()
const CHECK_FEEDBACK = {
  pending: '已有相关检查正在提交，请等待结果。',
  unknown: '未能确认任务是否创建。请先查看检查记录，避免重复提交。',
  not_started: '未能准备检查请求，未提交任务。',
  queue_full: '检查队列已满，请等待当前任务结束后再试。',
  scope_empty: '该订阅没有可检查的节点，请先刷新订阅。',
}

async function submitNodeCheck(scope: NodeCheckScope, body: CreateRunRequest, onStarted: () => void) {
  let clientRequestId: string
  try {
    clientRequestId = generateRequestId()
  } catch {
    return 'not_started'
  }
  const reservation = recheckSession.reserve(scope)
  if (reservation.status !== 'reserved') return reservation.status
  let releaseReservation = false
  try {
    onStarted()
    releaseReservation = isAcceptedNodeCheck(await createRun({ ...body, clientRequestId }))
    return releaseReservation ? 'accepted' : 'unknown'
  } catch (error) {
    if (error instanceof ApiRequestError) {
      if (error.status === 429 && error.code === 'QUEUE_FULL') {
        releaseReservation = true
        return 'queue_full'
      }
      if (scope.kind === 'subscription' && error.status === 422 && error.code === 'SCOPE_EMPTY') {
        releaseReservation = true
        return 'scope_empty'
      }
    }
    return 'unknown'
  } finally {
    reservation.finish(releaseReservation)
  }
}

export function NodesPage() {
  const navigate = useNavigate()
  const location = useLocation()
  // 表1 跳转预设：概览 AI 全可用卡带 ?ai=AI 全可用；?ai=（空）= 清空筛选进入
  const [searchParams, setSearchParams] = useSearchParams()
  const { meta, hasCapability } = useEngine()
  const subscriptionsEnabled = hasCapability('subscriptions')
  /**
   * 检查能力的唯一边界（PRD 5.1.2 / 5.1.7）：`checks=false` 时本页任何入口都不得
   * 创建检查任务。它只关闭「发起检查」，不关闭只读浏览——节点、详情与历史照常。
   */
  const checksReady = hasCapability('checks')
  const counts = meta?.counts

  const [search, setSearch] = useState('')
  const [debouncedSearch, setDebouncedSearch] = useState('')
  const [protocol, setProtocol] = useState('')
  const [subscriptionId, setSubscriptionId] = useState('')
  const [selectedId, setSelectedId] = useState<string | null>(null)
  const [triggerElement, setTriggerElement] = useState<HTMLElement | null>(null)
  const [importOpen, setImportOpen] = useState(false)
  // f623 ③（表7）：多选批量「检查所选」 + 地区筛选（表7 地区字段）。
  const [checkedIds, setCheckedIds] = useState<string[]>([])
  const [region, setRegion] = useState('')
  const [batchError, setBatchError] = useState<string | null>(null)
  const [batchBusy, setBatchBusy] = useState(false)
  // 表6 AI 状态筛选（从概览跳入时可带预设）与表7 列排序。
  const [aiFilter, setAiFilter] = useState(() => searchParams.get('ai') ?? '')
  const [sort, setSort] = useState<{ key: SortKey; dir: 'asc' | 'desc' } | null>(null)
  // 表7 订阅分组折叠；表10 右键菜单；复制成功的轻提示。
  const [collapsedGroups, setCollapsedGroups] = useState<string[]>([])
  const [page, setPage] = useState(1)
  const [focusPager, setFocusPager] = useState(false)
  const [contextMenu, setContextMenu] = useState<{ nodeId: string; x: number; y: number } | null>(null)
  const [contextMenuRow, setContextMenuRow] = useState<HTMLElement | null>(null)
  const [toast, setToast] = useState<string | null>(null)
  const { hasPending: hasPendingCheck } = useSyncExternalStore(
    recheckSession.subscribe, recheckSession.getSnapshot,
  )
  const [recheckErrors, setRecheckErrors] = useState(new Map<string, string>())
  const recheckGenerationRef = useRef(0)

  // 输入即查会把每次按键都变成一次请求，250ms 足够让用户打完一个词
  useEffect(() => {
    const timer = setTimeout(() => setDebouncedSearch(search), 250)
    return () => clearTimeout(timer)
  }, [search])

  // 复制提示自动消失；aria-live 让读屏用户也能听到结果。
  useEffect(() => {
    if (!toast) return
    const timer = setTimeout(() => setToast(null), 2600)
    return () => clearTimeout(timer)
  }, [toast])

  useLayoutEffect(() => {
    return () => {
      recheckGenerationRef.current += 1
    }
  }, [location.key])

  // Qoder v2/v3：搜索列表全量分页取回，不静默截断 200
  const nodeQuery = useMemo(
    () => ({ query: debouncedSearch, protocol, subscriptionId }),
    [debouncedSearch, protocol, subscriptionId],
  )

  const subscriptionsQuery = useSubscriptions(subscriptionsEnabled)
  const nodesQuery = useAllNodes(nodeQuery, subscriptionsEnabled)
  const detailQuery = useNode(selectedId, subscriptionsEnabled)
  // 表7 八类信息列：出口 IP/漂移、Google、AI、纯净分、速度、状态都来自最新检查结果。
  const latestQuery = useNodesLatestResults(subscriptionsEnabled)
  // 表7 纯净分列与表9 拆解：推荐报告带 PurityScore（六维扣分、评级、IP 类型）。
  const recommendQuery = useRecommendations(
    subscriptionsEnabled && hasCapability('recommendations'),
  )
  // 表7「延迟趋势」Tab：历次 Google 延迟来自落库任务结果。
  // 这是只读 GET，不吃 checks 能力边界：引擎降级时历史结论仍要能看，
  // 否则「历史与只读浏览保留」就成了空话。
  const runsQuery = useQuery({
    queryKey: RUNS_KEY,
    queryFn: ({ signal }) => listRuns(signal),
    enabled: subscriptionsEnabled,
    retry: 0,
    refetchOnWindowFocus: false,
  })

  const subscriptions = subscriptionsQuery.data?.items ?? []
  // 稳定引用：query 未返回时保持空数组，避免下游 useMemo 每次渲染都重算
  const allNodes = useMemo(() => nodesQuery.data?.items ?? [], [nodesQuery.data])
  const latestResults = latestQuery.data?.results
  // 配置修订失效段（契约始终返回该字段；旧数据缺省视为空）：key 是节点 id。
  const staleById = useMemo(() => latestQuery.data?.configStale ?? {}, [latestQuery.data])
  // 只统计当前节点列表里仍存在的失效条目：已删除节点的残留记录不吓人。
  const staleNodes = useMemo(
    () => allNodes.filter((node) => staleFor(staleById, node.id) !== undefined),
    [allNodes, staleById],
  )
  const latestFor = useCallback(
    (id: string): RunNodeResult | undefined => latestResults?.[id],
    [latestResults],
  )
  const purityByNode = useMemo(() => {
    const report = recommendQuery.data?.report
    if (!report) return new Map<string, PurityScore>()
    const map = new Map<string, PurityScore>()
    for (const candidate of [...report.candidates, ...report.nonCandidates]) {
      map.set(candidate.nodeId, candidate.purity)
    }
    return map
  }, [recommendQuery.data])
  // 延迟趋势：按时间正序取该节点历次 Google 延迟（任务倒序进来，反转一次）。
  const latencyHistoryFor = (id: string) => {
    const items = runsQuery.data?.items ?? []
    const points: Array<{ at: string; ms: number }> = []
    for (let index = items.length - 1; index >= 0; index -= 1) {
      const job = items[index]
      if (!job) continue
      const result = job.results?.find((item) => item.nodeId === id)
      const google = result?.google
      if (google?.status === 'ok' && Number.isFinite(google.latencyMs)) {
        points.push({ at: job.finishedAt ?? job.createdAt, ms: google.latencyMs })
      }
    }
    return points
  }

  // 地区筛选（表7）：地区来自引擎推导（node.region）；未知地区不参与地区范围，
  // 在筛选项里以「未知地区」如实呈现；「🏠 本地」按 region=local 过滤（引擎当前
  // 不会推导出 local，选项存在但结果如实为空，不编造本地节点）。
  const regions = useMemo(() => {
    const seen = new Set<string>()
    for (const node of allNodes) {
      if (node.region) seen.add(node.region)
    }
    return Array.from(seen).sort()
  }, [allNodes])
  const filteredNodes = useMemo(() => {
    let list = allNodes
    if (region === '__unknown__') list = list.filter((node) => !node.region)
    else if (region === REGION_LOCAL) list = list.filter((node) => node.region === 'local')
    else if (region) list = list.filter((node) => node.region === region)
    if (aiFilter) list = list.filter((node) => matchesAiFilter(aiFilter, latestFor(node.id)))
    return list
    // latestResults 变化时 AI 筛选结论要跟着更新
  }, [allNodes, region, aiFilter, latestFor])
  const nodes = useMemo(() => {
    if (!sort) return filteredNodes
    const dir = sort.dir === 'asc' ? 1 : -1
    const value = (node: ProxyNode): number => {
      const result = latestFor(node.id)
      if (sort.key === 'google') {
        const google = result?.google
        if (!google || google.status !== 'ok') return Number.POSITIVE_INFINITY
        return google.latencyMs
      }
      if (sort.key === 'speed') {
        const mbps = result?.speed?.mbps
        return Number.isFinite(mbps ?? NaN) ? (mbps as number) : Number.POSITIVE_INFINITY
      }
      const purity = purityByNode.get(node.id)
      if (!purity || !purity.measured) return Number.NEGATIVE_INFINITY
      return purity.score
    }
    return [...filteredNodes].sort((a, b) => (value(a) - value(b)) * dir)
  }, [filteredNodes, sort, latestFor, purityByNode])

  const total = nodesQuery.data?.total ?? counts?.nodes ?? 0
  // 空结果的原因必须能分清（PRD 5.1.2 图 78/79）：搜索词与筛选项各自独立统计，
  // 两者叠加时才同时给出两条出路。搜索用已生效的防抖值，保证标题里的关键词
  // 就是真正产生这批结果的那一个，不会先说「找不到 a」再闪成「找不到 ab」。
  const searchTerm = debouncedSearch.trim()
  const activeFilterCount = [protocol, subscriptionId, region, aiFilter].filter(Boolean).length
  const filtering = Boolean(searchTerm) || activeFilterCount > 0
  const selected = allNodes.find((node) => node.id === selectedId) ?? null
  const detail = detailQuery.data ?? selected
  const drawerSubscription = detail
    ? (subscriptions.find((item) => item.id === detail.subscriptionId) ?? null)
    : null

  // 表7 订阅分组：按订阅聚合（订阅顺序保持接口返回序），组内已筛选+排序。
  const groups = useMemo(() => {
    const map = new Map<string, ProxyNode[]>()
    for (const node of nodes) {
      const bucket = map.get(node.subscriptionId)
      if (bucket) bucket.push(node)
      else map.set(node.subscriptionId, [node])
    }
    return Array.from(map.entries())
  }, [nodes])

  const visibleCount = groups.reduce(
    (sum, [id, list]) => sum + (collapsedGroups.includes(id) ? 0 : list.length),
    0,
  )
  const totalPages = Math.max(1, Math.ceil(visibleCount / NODES_PAGE_SIZE))
  const safePage = Math.min(Math.max(1, page), totalPages)
  const pageStart = (safePage - 1) * NODES_PAGE_SIZE
  const pageEnd = pageStart + NODES_PAGE_SIZE
  const pageGroups = useMemo<PageGroup[]>(() => {
    const out: PageGroup[] = []
    let offset = 0
    for (const [id, list] of groups) {
      if (collapsedGroups.includes(id)) {
        out.push({ id, nodes: [], count: list.length })
        continue
      }
      const groupStart = offset
      offset += list.length
      const from = Math.max(pageStart, groupStart)
      const to = Math.min(pageEnd, offset)
      if (from < to) out.push({ id, nodes: list.slice(from - groupStart, to - groupStart), count: list.length })
    }
    return out
  }, [groups, collapsedGroups, pageStart, pageEnd])
  const topPagerRef = useRef<HTMLElement>(null)
  const listTopRef = useRef<HTMLElement>(null)
  const prevPageRef = useRef(safePage)

  useLayoutEffect(() => {
    if (prevPageRef.current === safePage) return
    prevPageRef.current = safePage
    listTopRef.current?.scrollIntoView?.({ block: 'start' })
  }, [safePage])

  useLayoutEffect(() => {
    if (!focusPager || totalPages <= 1) return
    const label = safePage >= totalPages ? '上一页' : '下一页'
    const button = topPagerRef.current?.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`)
    if (button) {
      button.focus({ preventScroll: true })
      setFocusPager(false)
    }
  }, [focusPager, safePage, totalPages])

  /**
   * 「清空搜索」只撤关键词（PRD 5.1.2 搜不到态）：协议、订阅、地区、AI 状态与
   * URL 预设全部保留，否则用户刚设好的筛选会被一次点击顺手抹掉。
   */
  const clearSearch = () => {
    setPage(1)
    setSearch('')
    setDebouncedSearch('')
  }

  /**
   * 「清除筛选」只撤筛选项（PRD 5.1.2 筛空态），保留搜索词：
   * 它由筛空态的按钮触发，那个状态本身就没有搜索词；这里不越权清掉输入框。
   */
  const clearFilters = () => {
    setPage(1)
    setProtocol('')
    setSubscriptionId('')
    setRegion('')
    setAiFilter('')
    setSearchParams({}, { replace: true })
  }

  const toggleChecked = (id: string) => {
    setCheckedIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))
  }

  // 表7 批量操作：对勾选节点发起「检查所选」（表6：手动选择范围 + AI + 纯净度）。
  const runChecked = async () => {
    // 入口在 checks=false 时已禁用；这一层防线保证键盘/程序化触发也不会建任务。
    if (!checksReady) {
      setBatchError(CHECKS_UNAVAILABLE_HINT)
      return
    }
    if (checkedIds.length === 0 || batchBusy) return
    const generation = recheckGenerationRef.current
    const nodes = checkedIds.map((id) => ({
      id,
      subscriptionId: allNodes.find((node) => node.id === id)?.subscriptionId,
    }))
    let started = false
    try {
      const outcome = await submitNodeCheck({ kind: 'nodes', nodes }, {
        nodeIds: checkedIds,
        scope: { kind: 'manual', nodeIds: checkedIds },
        checkItems: CHECK_ITEMS_FOR_NODE_ACTIONS,
      }, () => {
        started = true
        setBatchBusy(true)
        setBatchError(null)
      })
      if (generation !== recheckGenerationRef.current) return
      if (outcome === 'accepted') {
        const submittedIds = new Set(checkedIds)
        setCheckedIds((current) => current.filter((id) => !submittedIds.has(id)))
        navigate('/runs')
      } else {
        setBatchError(CHECK_FEEDBACK[outcome])
      }
    } finally {
      if (started) setBatchBusy(false)
    }
  }

  // 表7 分组头「检查本组」：以该订阅为范围发起 AI + 纯净度检查。
  const [groupBusyId, setGroupBusyId] = useState<string | null>(null)
  const [groupError, setGroupError] = useState<string | null>(null)
  const refreshSubscription = useRefreshSubscription()

  // Task 6 rework：手动拉取的结果必须可见——联动检查失败要原样给出原因与
  // 下一步动作，不能像旧实现那样 mutate 后完全静默，让用户误以为一切正常。
  const [refreshNotice, setRefreshNotice] = useState<{ tone: 'ok' | 'danger'; text: string } | null>(
    null,
  )

  const pullSubscription = (subscription: Subscription | null) => {
    if (!subscription) return
    setRefreshNotice(null)
    refreshSubscription.mutate(subscription.id, {
      onSuccess: (result) => {
        const failure = describeAutoCheckFailure(result.autoCheck)
        if (failure) {
          setRefreshNotice({ tone: 'danger', text: failure })
          return
        }
        setRefreshNotice({
          tone: 'ok',
          text:
            `已拉取「${result.subscription.name}」：${describeSourceAccounting(result)}` +
            (result.removed > 0 ? `，下线 ${result.removed} 个节点` : ''),
        })
      },
      onError: (error) => setRefreshNotice({ tone: 'danger', text: errorMessage(error) }),
    })
  }

  const runGroup = async (id: string) => {
    if (!checksReady) {
      setGroupError(CHECKS_UNAVAILABLE_HINT)
      return
    }
    if (groupBusyId) return
    const generation = recheckGenerationRef.current
    let started = false
    try {
      const outcome = await submitNodeCheck({ kind: 'subscription', subscriptionId: id }, {
        scope: { kind: 'subscription', subscriptionId: id },
        checkItems: CHECK_ITEMS_FOR_NODE_ACTIONS,
      }, () => {
        started = true
        setGroupBusyId(id)
        setGroupError(null)
      })
      if (generation !== recheckGenerationRef.current) return
      if (outcome === 'accepted') navigate('/runs')
      else setGroupError(CHECK_FEEDBACK[outcome])
    } finally {
      if (started) setGroupBusyId(null)
    }
  }

  const recheckNode = async (node: ProxyNode) => {
    const { id } = node
    const setError = (message?: string) => setRecheckErrors((prev) => {
      const next = new Map(prev)
      if (message) next.set(id, message)
      else next.delete(id)
      return next
    })
    if (!checksReady) {
      setError(CHECKS_UNAVAILABLE_HINT)
      return
    }
    const generation = recheckGenerationRef.current
    const outcome = await submitNodeCheck({ kind: 'nodes', nodes: [node] }, {
      nodeIds: [id],
      scope: { kind: 'manual', nodeIds: [id] },
      checkItems: CHECK_ITEMS_FOR_NODE_ACTIONS,
    }, () => setError())
    if (generation !== recheckGenerationRef.current) return
    if (outcome === 'accepted') {
      const interaction = new AbortController()
      for (const event of ['pointerdown', 'keydown', 'wheel']) {
        window.addEventListener(event, () => interaction.abort(), { capture: true, signal: interaction.signal })
      }
      navigate('/runs')
      requestAnimationFrame(() => {
        const uninterrupted = !interaction.signal.aborted
        interaction.abort()
        if (uninterrupted && document.querySelector('a[href="/runs"][aria-current="page"]') &&
            document.activeElement === document.body) focusMainContent()
      })
    } else if (selectedId !== id) {
      setBatchError(CHECK_FEEDBACK[outcome])
    } else if (outcome !== 'pending' && outcome !== 'unknown') {
      setError(CHECK_FEEDBACK[outcome])
    }
  }

  // 配置修订失效段的批量出口：对所有「检查结果基于旧参数」的当前节点
  // 一次性发起 AI + 纯净度检查；跑完后 configStale 会随新结果清空，
  // 提示条与行内标记由同一份数据驱动自动消失。
  const [staleBusy, setStaleBusy] = useState(false)
  const runStale = async () => {
    if (!checksReady) {
      setBatchError(CHECKS_UNAVAILABLE_HINT)
      return
    }
    if (staleNodes.length === 0 || staleBusy) return
    const generation = recheckGenerationRef.current
    const ids = staleNodes.map((node) => node.id)
    let started = false
    try {
      const outcome = await submitNodeCheck({ kind: 'nodes', nodes: staleNodes }, {
        nodeIds: ids,
        scope: { kind: 'manual', nodeIds: ids },
        checkItems: CHECK_ITEMS_FOR_NODE_ACTIONS,
      }, () => {
        started = true
        setStaleBusy(true)
        setBatchError(null)
      })
      if (generation !== recheckGenerationRef.current) return
      if (outcome === 'accepted') navigate('/runs')
      else setBatchError(CHECK_FEEDBACK[outcome])
    } finally {
      if (started) setStaleBusy(false)
    }
  }

  const toggleGroup = (id: string) => {
    setCollapsedGroups((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]))
  }

  /**
   * F2 modal accessibility: 统一节点详情打开入口，保存触发元素用于关闭后焦点回归。
   * 三条路径：详情按钮、行 Enter/Space、右键菜单"查看详情"。
   */
  const openDetail = (nodeId: string, origin: HTMLElement | null) => {
    recheckGenerationRef.current += 1
    setSelectedId(nodeId)
    setTriggerElement(origin)
  }

  /**
   * 关闭节点详情抽屉并恢复焦点。flushSync 确保背景解除隔离与焦点恢复在同一次提交。
   * 卸载先同步提交：背景隔离随登记表在这次提交里解除，随后聚焦才不会被 inert 拒绝。
   * 不延到下一帧——对话框移除后焦点会先落到 body，下一帧才回来。
   * 回焦口径与首检引导「暂缓」共用（见 app/focus-target）：触发器现在不可用（被移除、禁用、
   * 隐藏或仍在被隔离的子树里）就退到 #main-content，并以聚焦后的 activeElement 为准。
   * 抽屉上面还有别的模态层时（背景仍被隔离），焦点属于那一层，不送回背景。
   *
   * F2 上下文失效：关闭时递增代数，使在途的重新检查请求响应到达时不覆盖新上下文。
   */
  const closeDetail = () => {
    recheckGenerationRef.current += 1
    const trigger = triggerElement
    flushSync(() => {
      setSelectedId(null)
      setTriggerElement(null)
    })
    restoreFocusAfterClose(trigger)
  }

  const onRowContextMenu = (node: ProxyNode) => (event: ReactMouseEvent) => {
    event.preventDefault()
    recheckGenerationRef.current += 1
    const row = event.currentTarget as HTMLElement
    setContextMenuRow(row)
    setContextMenu({ nodeId: node.id, x: event.clientX, y: event.clientY })
  }

  // 键盘等价操作（表10 可访问性）：行上按 Menu 键 / Shift+F10 打开右键菜单。
  const onRowKeyDown = (node: ProxyNode) => (event: ReactKeyboardEvent) => {
    if (event.key === 'ContextMenu' || (event.shiftKey && event.key === 'F10')) {
      event.preventDefault()
      const row = event.currentTarget as HTMLElement
      setContextMenuRow(row)
      const rect = row.getBoundingClientRect()
      setContextMenu({ nodeId: node.id, x: rect.left + 24, y: rect.top + 8 })
    }
  }

  const sortHeader = (key: SortKey, label: string) => (
    <span
      role="columnheader"
      aria-sort={sort?.key === key ? (sort.dir === 'asc' ? 'ascending' : 'descending') : 'none'}
    >
      <button
        type="button"
        className="app-table__sort"
        onClick={() => {
          setPage(1)
          setSort((prev) =>
            prev?.key === key ? { key, dir: prev.dir === 'asc' ? 'desc' : 'asc' } : { key, dir: 'asc' },
          )
        }}
      >
        {label}
        <span className="app-table__sort-arrow" aria-hidden="true">
          {sort?.key === key ? (sort.dir === 'asc' ? '↑' : '↓') : '↕'}
        </span>
      </button>
    </span>
  )

  const contextNode = contextMenu ? allNodes.find((node) => node.id === contextMenu.nodeId) ?? null : null
  const contextSubscription = contextNode
    ? subscriptions.find((item) => item.id === contextNode.subscriptionId) ?? null
    : null

  return (
    <div className="app-page app-page--t13-text">
      <PageHeader
        title="节点管理"
        actions={
          <>
            {/* 两个动作目的不同，都保留：本页主职是「看清节点」，导入只是补充入口，
                所以页头导入降为 ghost——空态才是导入的主场（见下方 EmptyState）。
                页头不能再出现第二个 primary 与「检查所选」抢同一屏的视觉重心。 */}
            <Button size="sm" onClick={() => navigate('/settings/subscriptions')}>
              订阅管理
            </Button>
            <Button
              size="sm"
              variant="ghost"
              iconLeft={<IconPlus size={13} />}
              disabled={!subscriptionsEnabled}
              title={subscriptionsEnabled ? '导入订阅' : '本地引擎未就绪，订阅能力暂不可用'}
              onClick={() => {
                recheckGenerationRef.current += 1
                setImportOpen(true)
              }}
            >
              导入订阅
            </Button>
          </>
        }
      />

      {/* F2 全局在途反馈：从所有入口（抽屉、右键、行内）都可见，不依赖抽屉打开状态 */}
      {hasPendingCheck && (
        <div
          role="status"
          aria-live="polite"
          style={{
            position: 'fixed',
            top: '80px',
            right: '24px',
            padding: '12px 20px',
            backgroundColor: 'var(--color-bg-card)',
            border: '1px solid var(--color-accent)',
            borderRadius: '6px',
            boxShadow: 'var(--shadow-sheet)',
            zIndex: 'var(--z-banner)',
            color: 'var(--color-text-primary)',
            fontSize: '14px',
            fontWeight: 500,
          }}
        >
          正在提交检查请求…
        </div>
      )}

      {!subscriptionsEnabled && (
        <Banner
          tone="warning"
          title="订阅能力当前不可用"
          description="引擎未连接或未上报 subscriptions=true。本页不会生成演示节点；空态就是真实状态。"
        />
      )}

      {/* 降级只读态：checks 能力是节点页所有检查入口的同一个边界，原因写在这里，
          键盘与读屏用户也能拿到，不必靠 hover title。 */}
      {subscriptionsEnabled && !checksReady && (
        <div data-testid="checks-gate-banner">
          <Banner
            tone="warning"
            title="检查能力未就绪，检查入口已禁用"
            description={CHECKS_UNAVAILABLE_NOTICE}
          />
        </div>
      )}

      <Card dense bodyClassName="app-filterbar">
        <label className="app-search">
          <IconSearch size={15} />
          <span className="sr-only">搜索节点</span>
          <input
            type="search"
            placeholder="搜索节点、IP 或域名"
            value={search}
            disabled={!subscriptionsEnabled}
            onChange={(event) => {
              setPage(1)
              setSearch(event.target.value)
            }}
            aria-label="搜索节点"
          />
        </label>
        <select
          className="app-select"
          aria-label="订阅筛选"
          value={subscriptionId}
          disabled={!subscriptionsEnabled || subscriptions.length === 0}
          onChange={(event) => {
            setPage(1)
            setSubscriptionId(event.target.value)
          }}
        >
          <option value="">全部订阅</option>
          {subscriptions.map((item) => (
            <option key={item.id} value={item.id}>
              {item.name}
            </option>
          ))}
        </select>
        <select
          className="app-select"
          aria-label="协议筛选"
          value={protocol}
          disabled={!subscriptionsEnabled}
          onChange={(event) => {
            setPage(1)
            setProtocol(event.target.value)
          }}
        >
          <option value="">全部协议</option>
          {PROTOCOL_OPTIONS.map(([value, label]) => (
            <option key={value} value={value}>
              {label}
            </option>
          ))}
        </select>
        <select
          className="app-select"
          aria-label="地区筛选"
          value={region}
          onChange={(event) => {
            setPage(1)
            setRegion(event.target.value)
          }}
        >
          <option value="">全部地区</option>
          {regions.map((code) => (
            <option key={code} value={code}>
              {code}
            </option>
          ))}
          <option value="__unknown__">未知地区</option>
          <option value={REGION_LOCAL}>🏠 本地</option>
        </select>
        <select
          className="app-select"
          aria-label="AI 状态筛选"
          value={aiFilter}
          disabled={!subscriptionsEnabled}
          onChange={(event) => {
            setPage(1)
            setAiFilter(event.target.value)
            if (searchParams.get('ai') !== null) setSearchParams({}, { replace: true })
          }}
        >
          {AI_FILTERS.map((filter) => (
            <option key={filter} value={filter === '全部 AI 状态' ? '' : filter}>
              {filter}
            </option>
          ))}
        </select>
        <span className="app-filter-count">
          共 {formatNumber(total)} 个节点 · {formatNumber(counts?.subscriptions ?? subscriptions.length)} 个订阅
          {filtering && ` · 命中 ${formatNumber(nodes.length)}`}
        </span>
      </Card>

      {/* 表6 批量操作条：勾选后出现，是本页唯一的批量检查入口（含「批量检查」与「取消选择」）。 */}
      {checkedIds.length > 0 && (
        <div className="app-batchbar" role="status" data-testid="batch-bar">
          <span>已选择 {formatNumber(checkedIds.length)} 个节点</span>
          <div className="app-row">
            <Button
              size="sm"
              variant="primary"
              disabled={!checksReady || batchBusy}
              title={checksReady ? '对勾选的节点发起 AI + 纯净度检查' : CHECKS_UNAVAILABLE_HINT}
              onClick={() => void runChecked()}
            >
              {batchBusy ? '正在发起…' : '批量检查'}
            </Button>
            <Button size="sm" onClick={() => setCheckedIds([])}>
              取消选择
            </Button>
          </div>
        </div>
      )}

      <section
        ref={listTopRef}
        className="app-nodes-section"
        aria-label="节点列表"
      >
        {batchError && <Banner tone="warning" title="检查未确认" description={batchError} />}
        {groupError && <Banner tone="warning" title="本组检查未确认" description={groupError} />}
        {/* 配置修订失效提示（最新体检结果视图）：过期 ≠ 故障——历史结论照旧展示，
            只是明确说它跑在旧参数上，并给出重新体检的真实入口。无失效时本条不渲染，
            不产生空占位。 */}
        {staleNodes.length > 0 && (
          <div data-testid="config-stale-banner">
            <Banner
              tone="warning"
              title={`${formatNumber(staleNodes.length)} 个节点的检查结果基于旧参数`}
              description="这些节点的参数在最近一次检查之后发生了变化：现有结论来自历史快照，不会被改写，也不代表节点故障；重新体检后会按当前参数重新评估。"
              actions={
                <Button
                  size="sm"
                  variant="primary"
                  disabled={!checksReady || staleBusy}
                  title={checksReady ? '对全部过期节点发起 AI + 纯净度检查' : CHECKS_UNAVAILABLE_HINT}
                  onClick={() => void runStale()}
                >
                  {staleBusy ? '正在发起…' : `重新体检（${formatNumber(staleNodes.length)} 个节点）`}
                </Button>
              }
            />
          </div>
        )}
        {refreshNotice && (
          <p
            data-testid="group-refresh-notice"
            role="status"
            className={
              refreshNotice.tone === 'danger'
                ? 'app-note-inline app-note-inline--danger'
                : 'app-note-inline'
            }
          >
            {refreshNotice.text}
          </p>
        )}
        {nodesQuery.isError ? (
          <Banner
            tone="danger"
            title="读取节点失败"
            description={errorMessage(nodesQuery.error)}
            actions={
              <Button size="sm" iconLeft={<IconRefresh size={13} />} onClick={() => void nodesQuery.refetch()}>
                重试
              </Button>
            }
          />
        ) : !subscriptionsEnabled || total === 0 ? (
          <EmptyState
            icon={<IconNodes size={22} />}
            title="还没有导入订阅"
            description="导入后所有结论都来自你自己的节点——订阅链接、粘贴内容或本地文件都可以。"
            actions={
              <>
                <Button variant="primary" onClick={() => navigate('/settings/subscriptions')}>
                  前往订阅管理
                </Button>
                <Button
                  disabled={!subscriptionsEnabled}
                  onClick={() => setImportOpen(true)}
                  title={subscriptionsEnabled ? '导入订阅' : '本地引擎未就绪'}
                >
                  导入订阅
                </Button>
              </>
            }
            hint="不支持在界面里手写或伪造节点；节点只能来自真实订阅解析结果。"
          />
        ) : nodes.length === 0 ? (
          searchTerm ? (
            /* 搜不到态（图 78）：标题带用户已输入的关键词，出路是「清空搜索」。
               若同时还有筛选在生效，如实说明并额外给「清除筛选」，不把两种原因混成一句。 */
            <EmptyState
              compact
              data-testid="nodes-empty-search"
              title={`没找到含『${searchTerm}』的节点`}
              description={
                activeFilterCount > 0
                  ? `换个关键词试试，或者清空搜索看全部节点；当前还有 ${formatNumber(activeFilterCount)} 项筛选在生效，也可能是它们一起把结果挡住了。`
                  : '换个关键词试试，或者清空搜索看全部节点。'
              }
              actions={
                <>
                  <Button size="sm" variant="primary" onClick={clearSearch}>
                    清空搜索
                  </Button>
                  {activeFilterCount > 0 && (
                    <Button size="sm" onClick={clearFilters}>
                      清除筛选
                    </Button>
                  )}
                </>
              }
              hint={`搜索只影响这一屏的显示：本机 ${formatNumber(total)} 个节点都还在，节点记录与总数不会被改动。`}
            />
          ) : (
            /* 筛空态（图 79）：没有搜索词，空结果只可能来自筛选 */
            <EmptyState
              compact
              data-testid="nodes-empty-filter"
              title="没有符合条件的节点"
              description="数据还在，只是被当前筛选条件隐藏了。"
              actions={
                <Button size="sm" variant="primary" onClick={clearFilters}>
                  清除筛选
                </Button>
              }
              hint={`清除筛选只放开这一屏的显示条件：本机 ${formatNumber(total)} 个节点都还在，节点记录与总数不会被改动。`}
            />
          )
        ) : (
          <div className="app-table app-table--nodes" role="table" aria-label="全部节点">
            <div className="app-table__head" role="row">
              <span role="columnheader">勾选</span>
              <span role="columnheader">节点</span>
              <span role="columnheader">协议</span>
              <span role="columnheader">出口 IP</span>
              {sortHeader('google', 'Google')}
              <span role="columnheader">AI 可用</span>
              {sortHeader('purity', '纯净分')}
              {sortHeader('speed', '速度')}
              <span role="columnheader">状态</span>
              {/* 操作列 sticky 在可视区右缘（样式见 global.css `.app-cell-actions`）：
                  窄窗内部横向滚动时，「重新体检 / 详情」仍然完整可见可点。 */}
              <span role="columnheader" className="app-cell-actions">
                操作
              </span>
            </div>
            {nodesQuery.isFetching && (
              <div className="app-table__loading" role="status">
                正在更新…
              </div>
            )}
            {pageGroups.map(({ id: groupId, nodes: groupNodes, count: groupCount }) => {
              const subscription = subscriptions.find((item) => item.id === groupId)
              const collapsed = collapsedGroups.includes(groupId)
              const groupOnPage = groupNodes.length > 0
              const showHead = groupOnPage || collapsed
              return (
                <div key={groupId} className="app-table__group-block" data-testid={`node-group-${groupId}`}>
                  {showHead && (
                    <div className="app-table__group-head" role="row">
                      <button
                        type="button"
                        className="app-table__group-toggle"
                        aria-expanded={!collapsed}
                        aria-label={`${collapsed ? '展开' : '折叠'}订阅分组 ${subscription?.name ?? groupId}`}
                        title={
                          subscription
                            ? `${subscription.name}\n更新频率：${describeCron(subscription.updateCron ?? '')}`
                            : undefined
                        }
                        onClick={() => toggleGroup(groupId)}
                      >
                        <span className="app-table__group-dot" aria-hidden="true" />
                        <span className="app-table__group-name">{subscription?.name ?? groupId}</span>
                        <span className="app-tag app-table__group-count">{formatNumber(groupCount)} 个节点</span>
                        <span className="app-muted app-table__group-time">
                          {subscription?.lastRefreshedAt ? `更新于 ${formatDateTime(subscription.lastRefreshedAt)}` : '尚未拉取'}
                        </span>
                      </button>
                      <div className="app-row">
                        <Button
                          size="sm"
                          disabled={!subscription || refreshSubscription.isPending}
                          onClick={() => subscription && pullSubscription(subscription)}
                          title="拉取最新订阅并刷新该组节点"
                        >
                          拉取
                        </Button>
                        <Button
                          size="sm"
                          disabled={!checksReady || !subscription || groupBusyId !== null}
                          onClick={() => subscription && void runGroup(subscription.id)}
                          title={
                            checksReady
                              ? '以该订阅为范围发起 AI + 纯净度检查'
                              : CHECKS_UNAVAILABLE_HINT
                          }
                        >
                          检查本组
                        </Button>
                      </div>
                    </div>
                  )}
                  {!collapsed && groupOnPage && groupNodes.map((node) => {
                      const latest = latestFor(node.id)
                      const overall = nodeOverallState(latest)
                      const purity = purityByNode.get(node.id)
                      const drift = driftChanged(latest)
                      // 配置修订失效与参数不完整是两回事：stale 是「结果跑在旧参数上」
                      // （出路：重新体检）；needsRefresh 是「节点自身缺完整参数」
                      // （出路：重新拉取订阅）。两者都不改写历史、都不算节点故障。
                      const stale = staleFor(staleById, node.id)
                      const refreshHint = needsRefreshHint(node)
                      return (
                        <div
                          key={node.id}
                          role="row"
                          tabIndex={0}
                          className={cx(
                            'app-table__row',
                            'app-table__row--clickable',
                            node.id === selectedId && 'is-selected',
                          )}
                          onClick={(event) => openDetail(node.id, event.currentTarget)}
                          onContextMenu={onRowContextMenu(node)}
                          onKeyDown={(event) => {
                            // 行内含复选框：来自子控件的 Space/Enter 交给子控件自己处理。
                            if (event.target !== event.currentTarget) return
                            if (event.key === 'Enter' || event.key === ' ') {
                              event.preventDefault()
                              openDetail(node.id, event.currentTarget)
                              return
                            }
                            onRowKeyDown(node)(event)
                          }}
                        >
                          <span role="cell">
                            <input
                              type="checkbox"
                              aria-label={`勾选节点 ${node.name}`}
                              checked={checkedIds.includes(node.id)}
                              onClick={(event) => event.stopPropagation()}
                              onChange={() => toggleChecked(node.id)}
                            />
                          </span>
                          <span role="cell" className="app-cell-ellipsis" title={`${node.name} · ${node.host}:${node.port}`}>
                            {node.region ? `${flagOf(node.region)} ` : ''}
                            <span className="app-node-name">{node.name}</span>
                            {refreshHint && (
                              <span
                                className="app-tag"
                                title={refreshHint}
                                data-testid={`needs-refresh-${node.id}`}
                              >
                                参数不完整
                              </span>
                            )}
                            <span className="app-muted mono app-node-endpoint">
                              {node.host}:{node.port}
                            </span>
                          </span>
                          <span role="cell">
                            <span className="app-tag">{PROTOCOL_LABELS[node.protocol] ?? node.protocol}</span>
                          </span>
                          <span role="cell" className="mono app-cell-ellipsis">
                            <span data-testid={`exitip-${node.id}`}>{exitIpText(latest)}</span>
                            {drift && (
                              <span
                                className="app-tag app-tag--drift"
                                title="与上次检查的出口 IP 不同"
                                data-testid={`drift-${node.id}`}
                              >
                                漂移
                              </span>
                            )}
                          </span>
                          <span role="cell">{latencyText(latest?.google)}</span>
                          <span role="cell" className="app-ai-badges" aria-label="AI 可用状态">
                            {AI_SERVICE_KEYS.map((key) => {
                              const state = serviceState(latest?.ai?.[key], Boolean(latest?.error))
                              return (
                                <span
                                  key={key}
                                  className={cx('app-ai-badge', `is-${badgeTone(state)}`)}
                                  title={`${AI_BADGE_LABELS[key]}：${state}`}
                                >
                                  {AI_BADGE_LABELS[key]}
                                </span>
                              )
                            })}
                          </span>
                          <span role="cell" title={purityRatingHint(purity)}>
                            {purity?.measured && (
                              <span className="app-purity-bar" aria-hidden="true">
                                <span style={{ width: `${Math.max(0, Math.min(100, purity.score))}%` }} />
                              </span>
                            )}
                            {purityCellText(purity)}
                          </span>
                          <span role="cell">{speedText(latest?.speed)}</span>
                          <span role="cell">
                            <span className={cx('app-tag', `is-${overall.tone}`)} title={overall.title}>
                              {overall.label}
                            </span>
                            {stale && (
                              <span
                                className="app-tag is-warn"
                                title={staleMessage(stale) ?? undefined}
                                data-testid={`config-stale-${node.id}`}
                              >
                                需重新体检
                              </span>
                            )}
                          </span>
                          <span role="cell" className="app-cell-actions">
                            {stale && (
                              <Button
                                size="sm"
                                variant="ghost"
                                disabled={!checksReady || Boolean(recheckSession.getNodeStatus(node))}
                                title={
                                  !checksReady ? CHECKS_UNAVAILABLE_HINT
                                    : describeNodeCheckStatus(node) ?? `按当前参数重新检查「${node.name}」`
                                }
                                onClick={(event) => {
                                  event.stopPropagation()
                                  void recheckNode(node)
                                }}
                              >
                                重新体检
                              </Button>
                            )}
                            <Button
                              size="sm"
                              variant="ghost"
                              onClick={(event) => {
                                event.stopPropagation()
                                openDetail(node.id, event.currentTarget as HTMLElement)
                              }}
                            >
                              详情 ›
                            </Button>
                          </span>
                        </div>
                      )
                  })}
                </div>
              )
            })}
          </div>
        )}
      </section>

      {totalPages > 1 && (
        <nav ref={topPagerRef} className="app-pager" aria-label="节点分页">
          <span className="app-filter-count" aria-live="polite" data-testid="nodes-pager-info">
            第 {safePage} / {totalPages} 页 · 共 {formatNumber(visibleCount)} 个节点
          </span>
          <Button
            size="sm"
            disabled={safePage <= 1}
            onClick={() => {
              setFocusPager(true)
              setPage((prev) => Math.max(1, Math.min(prev, totalPages) - 1))
            }}
            aria-label="上一页"
          >
            上一页
          </Button>
          <Button
            size="sm"
            disabled={safePage >= totalPages}
            onClick={() => {
              setFocusPager(true)
              setPage((prev) => Math.min(totalPages, Math.max(prev, 1) + 1))
            }}
            aria-label="下一页"
          >
            下一页
          </Button>
        </nav>
      )}

      {selectedId && detail && (
        <NodeDetailDrawer
          node={detail}
          latest={latestFor(detail.id)}
          purity={purityByNode.get(detail.id)}
          latencyHistory={latencyHistoryFor(detail.id)}
          subscriptionName={drawerSubscription?.name ?? ''}
          checksReady={checksReady}
          configStale={staleFor(staleById, detail.id)}
          recheckError={recheckErrors.get(detail.id)}
          recheckUnknown={recheckSession.getNodeStatus(detail) === 'unknown'}
          recheckBusy={recheckSession.getNodeStatus(detail) === 'pending'}
          onNavigateToRuns={() => navigate('/runs')}
          onClose={closeDetail}
          onRecheck={() => void recheckNode(detail)}
        />
      )}

      {contextMenu && contextNode && (
        <NodeContextMenu
          x={contextMenu.x}
          y={contextMenu.y}
          exitIp={latestFor(contextNode.id)?.exitIp?.ip ?? ''}
          nodeName={contextNode.name}
          subscriptionUrl={contextSubscription?.url ?? ''}
          subscriptionId={contextSubscription?.id}
          checksReady={checksReady}
          recheckUnavailable={describeNodeCheckStatus(contextNode)}
          onDetail={() => openDetail(contextNode.id, contextMenuRow)}
          onRecheck={() => void recheckNode(contextNode)}
          onCopied={(message) => setToast(message)}
          triggerElement={contextMenuRow}
          onClose={() => {
            setContextMenu(null)
            setContextMenuRow(null)
          }}
        />
      )}

      {toast && (
        <div className="app-toast" role="status" aria-live="polite" data-testid="node-toast">
          {toast}
        </div>
      )}

      <ImportSubscriptionDialog open={importOpen} onClose={() => setImportOpen(false)} />
    </div>
  )
}

function describeNodeCheckStatus(node: ProxyNode): string | undefined {
  const status = recheckSession.getNodeStatus(node)
  return status ? CHECK_FEEDBACK[status] : undefined
}

function flagOf(region: string): string {
  if (!/^[A-Z]{2}$/.test(region)) return ''
  return String.fromCodePoint(
    ...region.split('').map((char) => 0x1f1e6 + (char.charCodeAt(0) - 65)),
  )
}
