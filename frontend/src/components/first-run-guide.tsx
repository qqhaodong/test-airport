import { cloneElement, isValidElement, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { ChangeEvent, ReactElement, ReactNode } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { Alert, Button, Spin, Steps } from 'antd'
import type { StepsProps } from 'antd'
import Input from 'antd/es/input/Input'
import TextArea from 'antd/es/input/TextArea'
import type ModalComponent from 'antd/es/modal/Modal'
import {
  IconAlert,
  IconCheck,
  IconClose,
  IconFolder,
  IconPlus,
} from '@ipcheck/ui'
import type { EnginePillStatus } from '@ipcheck/ui'
import type { CreateRunRequest, RunJob, SubscriptionKind } from '@ipcheck/contracts'
import { MAX_SUBSCRIPTION_BYTES } from '@ipcheck/contracts'
import {
  ApiRequestError,
  errorBannerText,
  errorMessage,
} from '../api/client'
import { failureOffersRetry } from '../api/subscription-errors'
import {
  CATALOG_NODES_ALL_KEY,
  importSubscription,
  listAllNodes,
  useAllNodes,
  useInvalidateCatalog,
} from '../api/catalog'
import { cancelRun, createRun, getRun, streamRunEvents } from '../api/runs'
import { useRecommendations } from '../api/m4'
import { useEngine } from '../api/engine-context'
import type { ModalLayerPosition } from '../app/modal-layers'
import { isFocusTarget } from '../app/focus-target'
import {
  clearGuideDraft,
  readGuideDraft,
  saveGuideDraft,
} from './guide-session'
import type { GuideDraft } from './guide-session'
import {
  SUBSCRIPTION_LIMIT_LABEL,
  formatMiB,
  importFailureSummary,
  isSubmittable,
  localImportFailure,
  newPasteItem,
  newUrlItem,
  nextImportItemId,
  runImportBatch,
  urlItemProblem,
  utf8Bytes,
} from './guide-import'
import type {
  FileImportItem,
  ImportItem,
  ImportItemPatch,
  PasteImportItem,
  UrlImportItem,
} from './guide-import'

/**
 * 首检引导：入口条 + 全窗三步引导（导入 → 检查 → 系统）。
 *
 *  - FirstRunEntryBar：概览顶部的入口条（历史「已跳过」状态保留它）。定义在
 *      first-run-entry-bar，这里转出原有导入名；概览直接从那里取，不经过本文件。
 *  - FirstRunGuide：全窗不透明容器，盖住标题区、侧栏、主面板与状态条。本文件连同 antd
 *      只经 guide-dialog 按需加载（见 guide-host），不进首屏。
 *      第 1 步 导入：订阅链接逐行 / 粘贴内容 / 本地 YAML 多选，一批提交当前方式，
 *              每项各走一次单来源导入接口，逐项报告失败、成功项不重复提交；
 *      第 2 步 检查：自动发起一次默认检查，只认事件流里真实的 done；
 *      第 3 步 系统：检查已完成 + 节点摘要，「进入系统」记住已完成。
 *
 * 出口有三个：走完三步（记 completed）；导入页与范围确认页的「暂缓，稍后再说」——只关闭
 * 整窗遮罩并回到概览，四态原样保留，未完成态在本会话内不再自动弹出，导入草稿留在内存里；
 * 或「关闭窗口」经受信桥接退出整个应用（首检保持未完成，下次启动继续）。
 * 遮罩、Esc 与右上角都不提供跳过。
 */

export { FirstRunEntryBar } from './first-run-entry-bar'
export type { FirstRunEntryBarProps } from './first-run-entry-bar'

export interface FirstRunGuideProps {
  open: boolean
  /** 「进入系统」：记住已完成并关闭引导（由宿主写入表35 四态）。 */
  onFinish: () => void
  /** 「暂缓，稍后再说」：只关闭引导，不写任何持久状态（会话内的抑制由宿主处理）。 */
  onDefer: () => void
  /** 本层在模态层栈里的位置：只有栈顶响应 Esc 与 Tab；被压住时自身 inert。 */
  layer: ModalLayerPosition
}

/** 全窗三步引导；关闭即卸载。导入页的草稿经会话内存保留，检查进度不保留。 */
export function FirstRunGuide({ open, onFinish, onDefer, layer }: FirstRunGuideProps) {
  if (!open) return null
  return <FirstRunGuideContent onFinish={onFinish} onDefer={onDefer} layer={layer} />
}

type GuideStep = 0 | 1 | 2

/**
 * 检查页的阶段：
 *  starting/tracking/aborting 是「进行中」；canceled/failed/start-failed/lost 留在检查页
 *  给出恢复入口；done 只由引擎回报的真实终态 done 触发，随后进入系统页。
 */
type CheckPhase =
  | 'starting'
  | 'tracking'
  | 'aborting'
  | 'canceled'
  | 'failed'
  | 'start-failed'
  | 'start-unknown'
  | 'lost'
  | 'done'

const STEP_TITLES = ['导入', '检查', '系统'] as const

const KIND_LABELS: Record<SubscriptionKind, string> = {
  url: '订阅链接',
  paste: '粘贴内容',
  file: '本地 YAML',
}

/** 现有默认检查：全部可用节点 · AI 服务 / 流媒体 / 纯净度 · 测速关 · 增量模式。 */
export const GUIDE_DEFAULT_RUN: CreateRunRequest = {
  scope: { kind: 'all' },
  speedTest: false,
  checkItems: ['ai', 'streaming', 'purity'],
  speedVolumeMB: 10,
  runMode: 'incremental',
}

const TERMINAL_STATUSES: ReadonlySet<RunJob['status']> = new Set([
  'done',
  'canceled',
  'failed',
  'interrupted',
])

const ENGINE_NOTICE_TITLE: Record<EnginePillStatus, string> = {
  ready: '本地引擎已就绪',
  starting: '本地引擎启动中',
  restarting: '本地引擎重启中',
  unavailable: '本地引擎未连接',
  stopped: '本地引擎已停止',
}

const FOCUSABLE =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

function isRunning(phase: CheckPhase): boolean {
  return phase === 'starting' || phase === 'tracking' || phase === 'aborting'
}

function checkTitle(phase: CheckPhase): string {
  switch (phase) {
    case 'aborting':
      return '正在中止检查'
    case 'canceled':
      return '检查已中止'
    case 'failed':
      return '检查未完成'
    case 'start-failed':
      return '无法发起检查'
    case 'start-unknown':
      return '正在确认检查请求'
    case 'lost':
      return '检查进度连接中断'
    default:
      return '正在检查节点'
  }
}

function emptyInputMessage(kind: SubscriptionKind): string {
  if (kind === 'url') return '请先填写至少一条订阅链接。'
  if (kind === 'paste') return '请先粘贴订阅内容。'
  return '请先选择至少一个订阅文件。'
}

function formatSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${formatMiB(bytes)} MiB`
}

/** 选中即入列表的占位条目：读取完成前 reading=true、不可提交。 */
function filePlaceholder(file: File): FileImportItem {
  return {
    id: nextImportItemId('file'),
    clientRequestId: crypto.randomUUID(),
    kind: 'file',
    fileName: file.name,
    size: file.size,
    fingerprint: `${file.name}:${file.size}:${file.lastModified}`,
    content: null,
    status: 'idle',
    reading: true,
  }
}

/** 读出文本并给出终态条目：超限 / 读取失败都是本地失败，只能移除。 */
async function readFileItem(file: File, placeholder: FileImportItem): Promise<FileImportItem> {
  if (file.size > MAX_SUBSCRIPTION_BYTES) {
    return {
      ...placeholder,
      reading: false,
      status: 'failed',
      failure: localImportFailure(
        `文件超过 ${SUBSCRIPTION_LIMIT_LABEL} 上限`,
        `当前 ${formatMiB(file.size)} MiB；请精简后重新选择，或移除此文件后继续。`,
      ),
    }
  }
  try {
    const text = await file.text()
    return { ...placeholder, reading: false, content: text, status: 'idle' }
  } catch {
    return {
      ...placeholder,
      reading: false,
      status: 'failed',
      failure: localImportFailure(
        '读取文件失败',
        '请确认文件是可读的纯文本；也可以移除此文件后继续。',
      ),
    }
  }
}

/** antd Steps 的序号/勾选图标只是装饰：读屏读标题与「已完成」，不读英文图标名。 */
const renderStepIcon: NonNullable<StepsProps['iconRender']> = (node) =>
  isValidElement(node)
    ? cloneElement(node as ReactElement<{ 'aria-hidden'?: boolean }>, { 'aria-hidden': true })
    : node

interface ImportItemStateProps {
  item: ImportItem
  busy: boolean
  onRetry?: () => void
}

/** 单项导入状态：导入中 / 已导入（锁定）/ 失败（脱敏原因 + 可重试时给重试）。 */
function ImportItemState({ item, busy, onRetry }: ImportItemStateProps) {
  if (item.kind === 'file' && item.reading) {
    return (
      <div className="app-guide-item-state" data-testid="guide-file-reading-item">
        <Spin size="small" /> 正在读取…
      </div>
    )
  }
  if (item.status === 'pending') {
    return (
      <div className="app-guide-item-state" role="status">
        <Spin size="small" /> 正在导入…
      </div>
    )
  }
  if (item.status === 'success' && item.outcome) {
    return (
      <p className="app-guide-item-state is-success" data-testid="guide-item-success">
        <IconCheck size={14} /> 已导入「{item.outcome.subscriptionName}」：{item.outcome.accounting}
        {item.outcome.viaDirect ? '（系统代理不可用，已自动改用直连）' : ''}
      </p>
    )
  }
  if (item.status === 'failed' && item.failure) {
    const canRetry = Boolean(onRetry) && isSubmittable(item) && failureOffersRetry(item.failure)
    return (
      <div
        className="app-guide-item-failure"
        data-testid="guide-item-failure"
        data-failure-code={item.failure.code || 'unknown'}
        data-failure-severity={item.failure.severity}
      >
        <p className="app-guide-item-failure__title">
          <IconAlert size={14} /> {item.failure.title}
        </p>
        <p className="app-guide-item-failure__reason">{item.failure.reason}</p>
        {item.failure.detail && <p className="app-guide-item-failure__detail">{item.failure.detail}</p>}
        {item.failure.advice && (
          <p className="app-guide-item-failure__detail">下一步：{item.failure.advice}</p>
        )}
        {canRetry && (
          // 关掉 antd 的两字中文按钮自动插空格（「重 试」），与全站按钮文案一致。
          <Button size="small" onClick={onRetry} disabled={busy} autoInsertSpace={false}>
            重试
          </Button>
        )}
      </div>
    )
  }
  return null
}

interface EngineNoticeProps {
  status: EnginePillStatus
  error: string | null
  canRetry: boolean
  readonly: boolean
  busy: boolean
  onReconnect: () => void
  onViewLogs: () => void
}

/** 标题栏与侧栏被引导盖住后，引擎状态与重连入口只能在引导里给出。 */
function EngineNotice({
  status,
  error,
  canRetry,
  readonly,
  busy,
  onReconnect,
  onViewLogs,
}: EngineNoticeProps) {
  if (readonly) {
    return (
      <Alert
        className="app-guide-alert"
        type="error"
        showIcon
        title="内核校验未通过，当前为只读模式"
        description="导入与检查都不会写入数据。请重新安装或校验内核后重启应用；可以先点「关闭窗口」退出。"
      />
    )
  }
  if (status === 'ready') return null
  return (
    <Alert
      className="app-guide-alert"
      data-testid="guide-engine-notice"
      type={status === 'unavailable' || status === 'stopped' ? 'error' : 'info'}
      showIcon
      title={error?.includes('目前无法确认它已停止') ? '本地引擎退出超时' : ENGINE_NOTICE_TITLE[status]}
      description={error ?? '正在连接本地 Go 引擎，就绪后即可导入与检查。'}
      action={
        <div className="app-engine-recovery-actions">
          {canRetry && (
            <Button size="small" loading={busy} onClick={onReconnect}>
              重试引擎
            </Button>
          )}
          {!canRetry && <span>确认引擎退出前，启动已暂停。</span>}
          {error?.includes('目前无法确认它已停止') && (
            <Button size="small" type="default" onClick={onViewLogs}>
              查看引擎日志
            </Button>
          )}
        </div>
      }
    />
  )
}

function FirstRunGuideContent({
  onFinish,
  onDefer,
  layer,
}: {
  onFinish: () => void
  onDefer: () => void
  layer: ModalLayerPosition
}) {
  const queryClient = useQueryClient()
  const invalidateCatalog = useInvalidateCatalog()
  const {
    config,
    status: engineStatus,
    error: engineError,
    meta,
    canRetry,
    refresh,
    retryEngine,
    hasCapability,
  } = useEngine()
  const titleId = useId()
  const cancelTitleId = useId()
  const cancelDescId = useId()

  const [step, setStep] = useState<GuideStep>(0)
  /** 导入完成后进入范围确认屏，确认后才发起检查 */
  const [showScopeConfirm, setShowScopeConfirm] = useState(false)
  const [scopeNodeCount, setScopeNodeCount] = useState(0)

  /* ---- 第 1 步：导入（三种方式各自保留草稿） ---- */
  // 同一会话里暂缓过：从会话内存恢复上次的草稿。已导入的条目保持已导入，不会重复提交。
  const [restoredDraft] = useState(() => readGuideDraft())
  const [kind, setKind] = useState<SubscriptionKind>(() => restoredDraft?.kind ?? 'url')
  const [urlItems, setUrlItems] = useState<UrlImportItem[]>(
    () => restoredDraft?.urlItems ?? [newUrlItem()],
  )
  const [pasteItem, setPasteItem] = useState<PasteImportItem>(
    () => restoredDraft?.pasteItem ?? newPasteItem(),
  )
  const [fileItems, setFileItems] = useState<FileImportItem[]>(() => restoredDraft?.fileItems ?? [])
  /** 失焦过的链接行才显示行内校验；点过「下一步」后全部显示。 */
  const [touchedUrls, setTouchedUrls] = useState<ReadonlySet<string>>(() => new Set())
  const [validateAllUrls, setValidateAllUrls] = useState(false)
  const [lastAddedUrlId, setLastAddedUrlId] = useState<string | null>(null)
  const [importing, setImporting] = useState(false)
  /** 本批进度（第 current / total 项）：批次进行中显示，并说明为何输入被锁定。 */
  const [batchProgress, setBatchProgress] = useState<{ current: number; total: number } | null>(
    null,
  )
  /** 正在读取的文件批次数：大于 0 时整页不能继续。 */
  const [readingFiles, setReadingFiles] = useState(0)
  const [importNotice, setImportNotice] = useState<string | null>(null)
  /** 部分导入失败、但已有可检查节点时，问用户重新编辑还是略过失败项继续。 */
  const [skipPromptOpen, setSkipPromptOpen] = useState(false)
  const [Modal, setModal] = useState<typeof ModalComponent | null>(null)
  const [quitting, setQuitting] = useState(false)
  const [quitError, setQuitError] = useState<string | null>(null)
  const [engineBusy, setEngineBusy] = useState(false)
  const fileInputRef = useRef<HTMLInputElement>(null)
  const addUrlRef = useRef<HTMLButtonElement>(null)
  /**
   * 批次与读取的同步闸门。批次开始时已经按条目快照了请求内容，执行期间任何编辑、
   * 删除或切换方式都会让「提交的旧地址」与「被标为已导入的新文本」错位，
   * 所以处理函数先查这两个 ref（同一事件循环里 state 还没来得及重渲染）。
   */
  const importingRef = useRef(false)
  const readingRef = useRef(0)

  const subscriptionsReady = hasCapability('subscriptions')
  const nodesQuery = useAllNodes({}, subscriptionsReady)
  const existingNodes = nodesQuery.data?.items.length ?? 0

  /* ---- 第 2 步：检查 ---- */
  const [phase, setPhase] = useState<CheckPhase>('starting')
  const [liveJob, setLiveJob] = useState<RunJob | null>(null)
  /** 事件流是否已经回报过：回报之前只显示加载与状态文案，不拿创建快照冒充进度。 */
  const [hasProgress, setHasProgress] = useState(false)
  const [reconnects, setReconnects] = useState(0)
  /** 事件流订阅键：epoch 变化即重新订阅（重连后从头补发，以引擎记录为准）。 */
  const [trackKey, setTrackKey] = useState<{ id: string; epoch: number } | null>(null)
  const [checkError, setCheckError] = useState<string | null>(null)
  const [abortError, setAbortError] = useState<string | null>(null)
  const [cancelConfirmOpen, setCancelConfirmOpen] = useState(false)
  const [doneJob, setDoneJob] = useState<RunJob | null>(null)
  /** 检查创建进行中状态：响应式 state 用于 disabled/loading，ref 用于同步防重复 */
  const [starting, setStarting] = useState(false)
  /** 当前运行：异步回调（事件、取消响应、重连读取）都先核对它，旧运行的回报一律丢弃。 */
  const runIdRef = useRef<string | null>(null)
  /** 超时后重试创建请求时复用同一个键，由引擎返回原任务而不是再开一个。 */
  const clientRequestIdRef = useRef<string | null>(null)
  const startingRef = useRef(false)
  const epochRef = useRef(0)

  const dialogRef = useRef<HTMLElement>(null)
  const headingRef = useRef<HTMLHeadingElement>(null)
  const scopeTitleRef = useRef<HTMLParagraphElement>(null)
  const confirmRef = useRef<HTMLDivElement>(null)
  const keepCheckingRef = useRef<HTMLButtonElement>(null)
  const abortTriggerRef = useRef<HTMLButtonElement>(null)
  const skipModalRef = useRef<HTMLDivElement>(null)
  const skipEditButtonRef = useRef<HTMLButtonElement>(null)
  const nextButtonRef = useRef<HTMLButtonElement>(null)

  // 暂缓会把引导卸载：导入页（step 0）的草稿写回会话内存，下次打开原样恢复。
  // 进入检查之后导入阶段已经结束，卸载时不再保留草稿。
  useEffect(() => {
    const draft: GuideDraft = { kind, urlItems, pasteItem, fileItems }
    return () => {
      if (step >= 1) clearGuideDraft()
      else saveGuideDraft(draft)
    }
  }, [fileItems, kind, pasteItem, step, urlItems])

  /* ------------------------------------------------------------------ *
   * 焦点与键盘：打开/切换步骤后焦点到标题；Tab 在最内层对话框内回环；
   * Esc 不跳过引导，只关闭卡内的中止确认。背景由壳层 inert 隔离。
   * ------------------------------------------------------------------ */

  useEffect(() => {
    const previous = document.activeElement instanceof HTMLElement ? document.activeElement : null
    return () => {
      // 只回到现在仍可操作的元素：原触发器若已被隐藏、禁用或落在仍被隔离的区域里，聚焦会被
      // 浏览器拒绝，或把焦点送进键盘与读屏到不了的位置。暂缓时的回焦由宿主在提交之后按
      // 回焦口径处理（见 app/focus-target）。
      if (previous && isFocusTarget(previous)) previous.focus()
    }
  }, [])

  /** 换屏后的焦点落点：范围确认屏是它自己的说明标题，其余各屏是步骤标题。 */
  const screenKey =
    step === 1
      ? `check:${phase === 'starting' || phase === 'tracking' ? 'running' : phase}`
      : `step:${step}${step === 0 && showScopeConfirm ? ':scope' : ''}`
  // 每换一屏都把焦点送到这一屏的标题。原来有焦点的按钮（「下一步」「开始体检」「返回」…）
  // 会随上一屏一起卸载，不接住焦点就落在 body 上，直到用户下一次操作。范围确认屏要等节点
  // 目录刷新之后才出现，不是点击的同步结果，所以放在 layout effect 里：与换屏同一次提交，
  // 不留空窗。本层被更高的模态层压住时不抢焦点；嵌套模态（中止确认、跳过提示）打开时不抢其焦点。
  // cancelConfirmOpen/skipPromptOpen 只作为守卫使用，不希望它们变化时触发 effect（有专门的回焦逻辑）。
  useLayoutEffect(() => {
    if (dialogRef.current?.closest('[inert]') || cancelConfirmOpen || skipPromptOpen) return
    const target = step === 0 && showScopeConfirm ? scopeTitleRef.current : headingRef.current
    target?.focus()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [screenKey, showScopeConfirm, step])

  // 中止确认的焦点管理：打开时聚焦「继续检查」，关闭时回到原「中止检查」触发器。
  useEffect(() => {
    if (cancelConfirmOpen) {
      keepCheckingRef.current?.focus()
    } else {
      // 确认框关闭：若用户点「继续检查」（phase 不是 'aborting'），回焦到原触发器；
      // 若 cancel 响应期间（202/409）触发器被禁用，回焦到标题作为顶层安全落点。
      if (abortTriggerRef.current && isFocusTarget(abortTriggerRef.current)) {
        abortTriggerRef.current.focus()
      } else if (headingRef.current && isFocusTarget(headingRef.current)) {
        // 原触发器不可用（disabled 或已移除），回到当前屏标题
        headingRef.current.focus()
      }
    }
  }, [cancelConfirmOpen])

  useEffect(() => {
    if (!skipPromptOpen) return
    // 等 Modal 挂载完成后再 focus；若 afterOpenChange 更早触发则由其负责
    const id = setTimeout(() => {
      skipEditButtonRef.current?.focus()
    }, 0)
    return () => clearTimeout(id)
  }, [skipPromptOpen])

  const closeSkipPrompt = useCallback(() => {
    setSkipPromptOpen(false)
    // 弹窗卸载会重置焦点；等卸载完成后再回到「下一步」按钮
    setTimeout(() => {
      nextButtonRef.current?.focus()
    }, 0)
  }, [])

  // 被更高的模态层压住后回到栈顶：焦点原在刚关闭的那一层里，接回本层标题。
  const wasCovered = useRef(false)
  useEffect(() => {
    if (layer.covered) {
      wasCovered.current = true
    } else if (wasCovered.current) {
      wasCovered.current = false
      headingRef.current?.focus()
    }
  }, [layer.covered])

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      // 只有栈顶的模态层处理键盘：被压住时不响应 Esc，也不把 Tab 拉回自己。
      if (!layer.isTop) return
      if (event.key === 'Escape') {
        // 部分导入失败弹窗优先
        if (skipPromptOpen) {
          event.preventDefault()
          closeSkipPrompt()
          return
        }
        if (cancelConfirmOpen && phase !== 'aborting') {
          event.preventDefault()
          setCancelConfirmOpen(false)
          abortTriggerRef.current?.focus()
        }
        return
      }
      if (event.key !== 'Tab') return
      // 部分导入失败弹窗有专门的 Tab 循环处理器（见下方 useEffect）
      if (skipPromptOpen) return
      const scope = cancelConfirmOpen ? confirmRef.current ?? dialogRef.current : dialogRef.current
      if (!scope) return
      const items = Array.from(scope.querySelectorAll<HTMLElement>(FOCUSABLE)).filter(
        (node) =>
          node.tabIndex >= 0 &&
          !node.hasAttribute('hidden') &&
          !node.closest('[aria-hidden="true"], [hidden]'),
      )
      const first = items[0]
      const last = items[items.length - 1]
      if (!first || !last) {
        event.preventDefault()
        return
      }
      const active = document.activeElement
      const inside = active instanceof HTMLElement && scope.contains(active)
      if (!event.shiftKey && (!inside || active === last)) {
        event.preventDefault()
        first.focus()
      } else if (
        event.shiftKey &&
        (!inside ||
          active === first ||
          active === headingRef.current ||
          active === scopeTitleRef.current ||
          active === scope)
      ) {
        event.preventDefault()
        last.focus()
      }
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [cancelConfirmOpen, closeSkipPrompt, layer.isTop, phase, skipPromptOpen])

  /* ------------------------------------------------------------------ *
   * 第 1 步：导入
   * ------------------------------------------------------------------ */

  const patchItem = useCallback((id: string, patch: ImportItemPatch) => {
    setUrlItems((prev) =>
      prev.some((item) => item.id === id)
        ? prev.map((item) => (item.id === id ? { ...item, ...patch } : item))
        : prev,
    )
    setFileItems((prev) =>
      prev.some((item) => item.id === id)
        ? prev.map((item) => (item.id === id ? { ...item, ...patch } : item))
        : prev,
    )
    setPasteItem((prev) => (prev.id === id ? { ...prev, ...patch } : prev))
  }, [])

  const currentItems = useMemo<ImportItem[]>(
    () => (kind === 'url' ? urlItems : kind === 'file' ? fileItems : [pasteItem]),
    [fileItems, kind, pasteItem, urlItems],
  )
  const failureSummary = importFailureSummary(currentItems)

  const submitOne = useCallback(
    (request: Parameters<typeof importSubscription>[0]) => importSubscription(request),
    [],
  )

  /** 刷新节点目录（订阅、节点、meta 计数一起失效），返回最新的可检查节点数。 */
  const refreshNodeCatalog = useCallback(async () => {
    await invalidateCatalog()
    const data = await queryClient.fetchQuery({
      queryKey: [...CATALOG_NODES_ALL_KEY, {}],
      queryFn: ({ signal }) => listAllNodes({}, signal),
      // 刚被失效刷新过的结果直接复用，不再重复拉取。
      staleTime: 2_000,
    })
    return data.items.length
  }, [invalidateCatalog, queryClient])

  /** 批次执行期间：输入只读、删除与添加禁用、不能切换导入方式（处理函数同样拒绝）。 */
  const switchKind = (next: string) => {
    if (importingRef.current) return
    setKind(next as SubscriptionKind)
    setImportNotice(null)
  }

  const updateUrl = (id: string, value: string) => {
    if (importingRef.current) return
    const clientRequestId = crypto.randomUUID()
    setUrlItems((prev) =>
      prev.map((item) =>
        item.id === id && item.status !== 'success' && item.status !== 'pending'
          ? { ...item, url: value, clientRequestId: item.url === value ? item.clientRequestId : clientRequestId, status: 'idle', failure: undefined }
          : item,
      ),
    )
  }

  const touchUrl = (id: string) => {
    setTouchedUrls((prev) => (prev.has(id) ? prev : new Set(prev).add(id)))
  }

  const addUrl = () => {
    if (importingRef.current) return
    const item = newUrlItem()
    setUrlItems((prev) => [...prev, item])
    setLastAddedUrlId(item.id)
  }

  const removeUrl = (id: string) => {
    if (importingRef.current) return
    setUrlItems((prev) => {
      const next = prev.filter((item) => item.id !== id || item.status === 'success')
      return next.length > 0 ? next : [newUrlItem()]
    })
    setImportNotice(null)
    // 被删的那一行（连同它的删除按钮）即将消失，焦点交给「添加链接」而不是落回 body。
    addUrlRef.current?.focus()
  }

  const updatePaste = (value: string) => {
    if (importingRef.current) return
    const clientRequestId = crypto.randomUUID()
    setPasteItem((prev) =>
      prev.status === 'success' || prev.status === 'pending'
        ? prev
        : { ...prev, content: value, clientRequestId: prev.content === value ? prev.clientRequestId : clientRequestId, status: 'idle', failure: undefined },
    )
  }

  /**
   * 多选文件：先以「读取中」占位入列（用户立刻看到选了什么），再逐个读出文本。
   * 读取期间 readingRef > 0，「下一步」禁用且处理函数拒绝继续，读完才放行。
   */
  const pickFiles = async (event: ChangeEvent<HTMLInputElement>) => {
    const picked = Array.from(event.target.files ?? [])
    // 同一批文件重选也要触发 onChange。
    event.target.value = ''
    if (picked.length === 0 || importingRef.current) return
    setImportNotice(null)
    const placeholders = picked.map((file) => ({ file, item: filePlaceholder(file) }))
    setFileItems((prev) => {
      const known = new Set(prev.map((item) => item.fingerprint))
      const fresh: FileImportItem[] = []
      for (const { item } of placeholders) {
        if (known.has(item.fingerprint)) continue
        known.add(item.fingerprint)
        fresh.push(item)
      }
      return [...prev, ...fresh]
    })
    readingRef.current += 1
    setReadingFiles((count) => count + 1)
    try {
      for (const { file, item } of placeholders) {
        const resolved = await readFileItem(file, item)
        // 去重掉的占位、或读取期间被移除的条目都找不到 id，这里自然不会写回。
        setFileItems((prev) => prev.map((entry) => (entry.id === item.id ? resolved : entry)))
      }
    } finally {
      readingRef.current -= 1
      setReadingFiles((count) => count - 1)
    }
  }

  const removeFile = (id: string) => {
    if (importingRef.current) return
    setFileItems((prev) => prev.filter((item) => item.id !== id || item.status === 'success'))
    setImportNotice(null)
  }

  /** 加锁：从批次开始到「刷新目录 → 进入检查」结束，整段都不接受编辑、删除与切换。 */
  const lockImport = () => {
    importingRef.current = true
    setImporting(true)
  }

  const unlockImport = () => {
    importingRef.current = false
    setImporting(false)
    setBatchProgress(null)
  }

  /** 逐项提交（调用方已加锁）；逐项进度写进 batchProgress。 */
  const runBatchWithProgress = (items: readonly ImportItem[]) => {
    let current = 0
    return runImportBatch(items, submitOne, (id, patch) => {
      if (patch.status === 'pending') {
        current += 1
        setBatchProgress({ current, total: items.length })
      }
      patchItem(id, patch)
    })
  }

  const retryItem = async (item: ImportItem) => {
    if (importingRef.current || readingRef.current > 0) return
    setImportNotice(null)
    lockImport()
    try {
      const result = await runBatchWithProgress([item])
      if (result.succeeded > 0) void invalidateCatalog()
    } finally {
      unlockImport()
    }
  }

  /* ------------------------------------------------------------------ *
   * 第 2 步：检查（只认真实终态；断流与取消竞态都以引擎记录为准）
   * ------------------------------------------------------------------ */

  const track = useCallback((id: string) => {
    epochRef.current += 1
    setTrackKey({ id, epoch: epochRef.current })
  }, [])

  /** 收口：拿到引擎回报的终态。只有 done 进入系统页，其余留在检查页。 */
  const settle = useCallback((job: RunJob) => {
    if (job.id !== runIdRef.current) return
    setLiveJob(job)
    setTrackKey(null)
    setCancelConfirmOpen(false)
    if (job.status === 'done') {
      setDoneJob(job)
      setPhase('done')
      setStep(2)
      return
    }
    setPhase(job.status === 'canceled' ? 'canceled' : 'failed')
  }, [])

  useEffect(() => {
    if (!trackKey) return
    const { id } = trackKey
    const controller = new AbortController()
    void streamRunEvents(
      id,
      {
        onEvent: (event) => {
          if (runIdRef.current !== id) return
          setLiveJob(event.job)
          setHasProgress(true)
          setReconnects(0)
          if (event.type === 'finished') settle(event.job)
        },
        onReconnect: (attempt) => {
          if (runIdRef.current === id) setReconnects(attempt)
        },
      },
      { signal: controller.signal },
    ).catch((error: unknown) => {
      if (controller.signal.aborted || runIdRef.current !== id) return
      // 重连用尽 / 进度流打不开 / 引擎换了实例：不知道任务是否已结束，留在检查页。
      setTrackKey(null)
      setCheckError(errorMessage(error))
      setPhase('lost')
    })
    return () => controller.abort()
  }, [settle, trackKey])

  const startCheck = useCallback(async () => {
    if (startingRef.current) return
    startingRef.current = true
    setStarting(true)
    const clientRequestId = clientRequestIdRef.current ??= window.crypto.randomUUID()
    runIdRef.current = null
    setTrackKey(null)
    setLiveJob(null)
    setHasProgress(false)
    setReconnects(0)
    setCheckError(null)
    setAbortError(null)
    setDoneJob(null)
    setCancelConfirmOpen(false)
    setPhase('starting')
    try {
      const job = await createRun({ ...GUIDE_DEFAULT_RUN, clientRequestId })
      runIdRef.current = job.id
      setLiveJob(job)
      if (TERMINAL_STATUSES.has(job.status)) {
        settle(job)
        return
      }
      setPhase('tracking')
      track(job.id)
    } catch (error) {
      setCheckError(errorBannerText(error))
      // 只有引擎明确拒绝（或请求尚未发出）才允许返回导入并清除请求编号。
      // 连接断开、响应体解析失败和未知服务端错误都可能发生在受理之后。
      const rejected = error instanceof ApiRequestError && (
        (error.status >= 400 && error.status < 500 && error.code !== 'INTERNAL') ||
        ['ENGINE_UNAVAILABLE', 'CHECKS_UNAVAILABLE', 'RUNS_UNAVAILABLE', 'STORE_UNAVAILABLE'].includes(error.code)
      )
      setPhase(rejected ? 'start-failed' : 'start-unknown')
    } finally {
      startingRef.current = false
      setStarting(false)
    }
  }, [settle, track])

  const retryCheck = () => {
    if (phase === 'canceled' || phase === 'failed') {
      clientRequestIdRef.current = null
    }
    void startCheck()
  }

  /** 请求超时 / 引擎切换后，用同一幂等键重发，让服务端返回已受理的原任务。 */
  const recoverUnknownStart = async () => {
    await reconnectEngine()
    void startCheck()
  }

  const enterCheck = () => {
    setShowScopeConfirm(false)
    setStep(1)
    void startCheck()
  }

  const confirmScope = () => {
    // 防止重复点击
    if (startingRef.current || importing) return
    enterCheck()
  }

  const backToImportFromScope = () => {
    setShowScopeConfirm(false)
  }

  /**
   * 暂缓首检（F1）：关闭整窗遮罩、回概览、不改持久四态。
   * 只在导入页与范围确认页提供；检查已受理后不再出现，所以不会丢掉进行中的 runId，
   * 也不会重置未确定请求的幂等键。不新建检查、不调用退出桥接。
   * 持久四态保持原样：unfinished 仍 unfinished，completed/dismissed/skipped 也不降级。
   */
  const deferGuide = useCallback(() => {
    // 同一事件循环内的同步闸门：按钮的 disabled 要等下一次渲染才生效，先查 ref。
    // 导入批次、文件读取、检查创建进行中都不能暂缓。
    if (importingRef.current || readingRef.current > 0 || startingRef.current) return
    // 不写任何持久状态：既不调用 onFinish（写 completed），也不调用 skipGuide（写 skipped）。
    // 关闭引导与本会话的抑制交给宿主。
    onDefer()
  }, [onDefer])

  /**
   * 「下一步」：一批提交当前方式。没有新输入且本机已有节点时直接检查已有节点；
   * 有失败项就停在导入页（成功项已保留）；全部成功后先刷新节点目录再开始检查。
   */
  /** 弹窗里选择「略过失败项」：失败项保留在列表里,用已导入的节点开始检查。 */
  const skipFailedAndContinue = async () => {
    if (importingRef.current) return
    setSkipPromptOpen(false)
    // 进入范围确认屏，不直接发起检查
    try {
      const nodeCount = await refreshNodeCatalog()
      setScopeNodeCount(nodeCount)
      setShowScopeConfirm(true)
    } catch (error) {
      setImportNotice(`读取节点目录失败：${errorBannerText(error)}`)
    }
  }

  const handleSkipModalAfterOpen = (open: boolean) => {
    // 弹窗动画完成后把焦点放到「重新编辑」，避免停留在遮罩
    if (open) skipEditButtonRef.current?.focus()
  }

  // 焦点陷阱：skip prompt 弹窗打开时，在 document 级别拦截 Tab 键。
  // 三个操作按钮按 DOM 顺序循环：重新编辑 -> 略过失败项 -> 关闭。
  // 关闭按钮在 header 中、由 antd 渲染，每次按键时实时查询，不依赖
  // afterOpenChange 的时机（jsdom / 快速操作下回调可能延迟）。
  useEffect(() => {
    if (!skipPromptOpen) return

    const cycleInModal = (): HTMLElement[] => {
      const editButton = skipEditButtonRef.current
      const skipButton = skipModalRef.current?.querySelector(
        'button.ant-btn-primary',
      ) as HTMLButtonElement | null
      const closeButton = document.querySelector<HTMLElement>('.ant-modal-close')
      const cycle: HTMLElement[] = []
      if (editButton) cycle.push(editButton)
      if (skipButton) cycle.push(skipButton)
      if (closeButton) cycle.push(closeButton)
      return cycle
    }

    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Tab') return
      // 被更高的模态层压住时不拦截：按键属于栈顶。
      if (!layer.isTop) return

      const cycle = cycleInModal()
      if (cycle.length === 0) return

      const active = document.activeElement instanceof HTMLElement ? document.activeElement : null
      // 焦点不在循环内时拉回第一个操作，保证弹窗内 Tab 不逃逸
      const currentIndex = active ? cycle.indexOf(active) : -1
      event.preventDefault()
      const nextIndex =
        currentIndex === -1
          ? 0
          : event.shiftKey
            ? (currentIndex - 1 + cycle.length) % cycle.length
            : (currentIndex + 1) % cycle.length
      cycle[nextIndex]?.focus()
    }

    document.addEventListener('keydown', handleKeyDown, { capture: true })
    return () => {
      document.removeEventListener('keydown', handleKeyDown, { capture: true })
    }
  }, [layer.isTop, skipPromptOpen])

  const handleNext = async () => {
    if (importingRef.current) return
    setImportNotice(null)
    setQuitError(null)
    if (readingRef.current > 0) {
      // 按钮在读取期间已禁用；这里兜底，读完之前绝不拿已有节点直接开跑。
      setImportNotice('正在读取所选文件，读取完成后再继续。')
      return
    }
    if (kind === 'url') {
      setValidateAllUrls(true)
      if (urlItems.some((_, index) => urlItemProblem(urlItems, index))) {
        setImportNotice('有链接没有通过校验：按行内提示修改，或删除该行后再继续。')
        return
      }
    }
    if (kind === 'file' && fileItems.some((item) => !item.reading && item.content === null)) {
      setImportNotice('有文件超过上限或无法读取：请先移除这些文件再继续。')
      return
    }
    if (kind === 'paste' && pasteItem.status !== 'success') {
      const bytes = utf8Bytes(pasteItem.content)
      if (bytes > MAX_SUBSCRIPTION_BYTES) {
        setImportNotice(
          `粘贴内容超过 ${SUBSCRIPTION_LIMIT_LABEL} 上限（当前 ${formatMiB(bytes)} MiB），请精简后重试或改用本地文件。`,
        )
        return
      }
    }

    const batch = currentItems.filter(isSubmittable)
    lockImport()
    let pendingScopeNodeCount = 0
    try {
      if (batch.length > 0) {
        const result = await runBatchWithProgress(batch)
        if (result.failed > 0) {
          if (result.succeeded > 0) void invalidateCatalog()
          // 自动处理（如系统代理不可用时改直连）之后仍有失败：已有可检查节点就问用户，
          // 没有任何节点则只能停在导入页。
          try {
            const nodeCount = await refreshNodeCatalog()
            if (nodeCount > 0) {
              try {
                const { default: LoadedModal } = await import('antd/es/modal/Modal')
                setModal(() => LoadedModal)
                setSkipPromptOpen(true)
              } catch {
                setImportNotice('确认窗口加载失败，请再次点击「下一步」重试，已导入的节点会保留。')
              }
            }
          } catch {
            // 读取目录失败时保持原行为：停在导入页，失败汇总仍然可见。
          }
          return
        }
      }
      const nodeCount = await refreshNodeCatalog()
      if (nodeCount === 0) {
        setImportNotice(
          batch.length === 0
            ? emptyInputMessage(kind)
            : '导入已完成，但节点目录里还没有可检查的节点；请换一个订阅再试。',
        )
        return
      }
      // 记录节点数，在 finally 解锁后再显示范围确认屏，确保 importing=false 时按钮可用
      pendingScopeNodeCount = nodeCount
    } catch (error) {
      setImportNotice(`读取节点目录失败：${errorBannerText(error)}`)
    } finally {
      unlockImport()
    }
    // 在 importing=false 之后才显示范围确认屏，避免「开始体检」被 disabled 拦截
    if (pendingScopeNodeCount > 0) {
      setScopeNodeCount(pendingScopeNodeCount)
      setShowScopeConfirm(true)
    }
  }

  const reconnectEngine = useCallback(async () => {
    setEngineBusy(true)
    try {
      if (engineStatus === 'unavailable' || engineStatus === 'stopped' || canRetry) {
        await retryEngine()
      }
      refresh()
    } finally {
      setEngineBusy(false)
    }
  }, [canRetry, engineStatus, refresh, retryEngine])

  /** 检查页的「重新连接引擎」：重连后按引擎记录的状态收口或继续跟踪，不猜结果。 */
  const recoverCheck = async () => {
    const id = runIdRef.current
    setCheckError(null)
    await reconnectEngine()
    if (!id) return
    setEngineBusy(true)
    try {
      const job = await getRun(id)
      if (runIdRef.current !== id) return
      if (TERMINAL_STATUSES.has(job.status)) {
        settle(job)
        return
      }
      setLiveJob(job)
      setPhase('tracking')
      track(id)
    } catch (error) {
      if (runIdRef.current === id) setCheckError(errorBannerText(error))
    } finally {
      setEngineBusy(false)
    }
  }

  const closeConfirm = () => {
    setCancelConfirmOpen(false)
    abortTriggerRef.current?.focus()
  }

  /**
   * 确认中止：取消受理后任务可能还在收尾，最终状态以事件流的 finished 为准——
   * 可能是 canceled，也可能恰好已经 done（撞车时如实进入系统页）。
   * 任务已结束（409）时读取引擎记录的终态，不把它说成「已中止」。
   * 断流（lost）时同样可以中止同一个任务：受理后重新订阅事件流等它收口。
   */
  const confirmAbort = async () => {
    const id = runIdRef.current
    if (!id || phase === 'aborting') return
    const resumePhase: CheckPhase = phase === 'lost' ? 'lost' : 'tracking'
    setPhase('aborting')
    setAbortError(null)
    try {
      const job = await cancelRun(id)
      if (runIdRef.current !== id) return
      setCancelConfirmOpen(false)
      if (TERMINAL_STATUSES.has(job.status)) {
        settle(job)
        return
      }
      // 断流状态下没有在听的事件流：重新订阅，以引擎回报的终态为准。
      if (resumePhase === 'lost') track(id)
    } catch (error) {
      if (runIdRef.current !== id) return
      setCancelConfirmOpen(false)
      if (error instanceof ApiRequestError && error.status === 409) {
        try {
          const job = await getRun(id)
          settle(job)
        } catch (readError) {
          if (runIdRef.current !== id) return
          setTrackKey(null)
          setCheckError(errorBannerText(readError))
          setPhase('lost')
        }
        return
      }
      setAbortError(errorBannerText(error))
      // 中止没成功：任务仍在跑（除非期间已经收口），回到中止前的跟踪 / 断流状态。
      setPhase((prev) => (prev === 'aborting' ? resumePhase : prev))
    }
  }

  /**
   * 返回导入只在终态已确认时可用（canceled / failed / start-failed）：断流或进行中的
   * 任务可能还在跑，丢掉 runId 再「下一步」就会重复发起检查。
   */
  const backToImport = () => {
    if (phase !== 'canceled' && phase !== 'failed' && phase !== 'start-failed') return
    runIdRef.current = null
    clientRequestIdRef.current = null
    setTrackKey(null)
    setCancelConfirmOpen(false)
    setImportNotice(null)
    setStep(0)
  }

  /* ------------------------------------------------------------------ *
   * 第 3 步：系统
   * ------------------------------------------------------------------ */

  const recommendationsEnabled =
    step === 2 && hasCapability('recommendations') && Boolean(doneJob)
  const recommendationsQuery = useRecommendations(recommendationsEnabled, doneJob?.id)
  const reportData = recommendationsQuery.data
  const report = reportData?.hasRun ? reportData.report : null
  /** 推荐必须与本次运行同源：其他运行的旧报告不冒充本次结论。 */
  const reportForRun =
    report && doneJob && (reportData?.runId ?? report.runId) === doneJob.id ? report : null
  const eligibleCount = reportForRun
    ? reportForRun.candidates.filter((item) => item.eligible).length
    : 0

  const summary = useMemo(() => {
    const results = doneJob?.results ?? []
    const count = (status: string) => results.filter((item) => item.status === status).length
    return {
      total: doneJob?.total ?? results.length,
      checked: results.length,
      ok: count('ok'),
      restricted: count('restricted'),
      blocked: count('blocked'),
      unknown: count('unknown'),
    }
  }, [doneJob])

  const enterSystem = () => {
    onFinish()
  }

  /**
   * 「关闭窗口」：经 renderer → preload → main 的受信桥接调用 app.quit()，
   * 复用既有退出确认与引擎清理。引导状态不改写：首检保持未完成，下次启动继续。
   */
  const quitApp = async () => {
    setQuitError(null)
    const quit = window.ipcheck?.quitApp
    if (!quit) {
      setQuitError('当前不在桌面应用里运行，无法退出应用。')
      return
    }
    setQuitting(true)
    try {
      await quit()
    } catch (error) {
      setQuitError(`退出失败：${errorMessage(error)}`)
    } finally {
      setQuitting(false)
    }
  }

  /* ------------------------------------------------------------------ *
   * 渲染
   * ------------------------------------------------------------------ */

  const title = step === 0 ? '开始前导入节点' : step === 1 ? checkTitle(phase) : '检查已完成'
  const busy = importing || quitting
  const running = isRunning(phase)
  const completed = liveJob?.completed ?? 0
  const total = liveJob?.total ?? 0
  const readonly = Boolean(meta?.readonly)

  const stepItems = STEP_TITLES.map((label, index) => ({
    key: label,
    title:
      index < step ? (
        <>
          {label}
          <span className="sr-only">（已完成）</span>
        </>
      ) : (
        label
      ),
    ...(index === step ? { 'aria-current': 'step' as const } : {}),
  }))

  const engineNotice = (
    <EngineNotice
      status={engineStatus}
      error={engineError}
      canRetry={canRetry}
      readonly={readonly}
      busy={engineBusy}
      onReconnect={() => void reconnectEngine()}
      onViewLogs={() => {
        if (config?.logsDir) void window.ipcheck?.revealPath(config.logsDir)
      }}
    />
  )

  const urlPane = (
    <div className="app-guide-pane" data-testid="guide-url-pane">
      <ol className="app-guide-list" aria-label="订阅链接列表">
        {urlItems.map((item, index) => {
          const problem =
            validateAllUrls || touchedUrls.has(item.id) ? urlItemProblem(urlItems, index) : null
          const problemId = `guide-${item.id}-problem`
          const locked = item.status === 'success'
          return (
            <li
              key={item.id}
              className="app-guide-row"
              data-status={item.status}
              data-testid="guide-url-row"
            >
              <div className="app-guide-row__main">
                <Input
                  aria-label={`订阅链接 ${index + 1}`}
                  className="app-guide-row__input"
                  value={item.url}
                  placeholder="https://example.com/api/v1/client/subscribe?token=…"
                  inputMode="url"
                  autoComplete="off"
                  spellCheck={false}
                  autoFocus={item.id === lastAddedUrlId}
                  readOnly={locked || importing}
                  disabled={item.status === 'pending'}
                  status={problem ? 'error' : undefined}
                  aria-invalid={problem ? true : undefined}
                  aria-describedby={problem ? problemId : undefined}
                  onChange={(event) => updateUrl(item.id, event.target.value)}
                  onBlur={() => touchUrl(item.id)}
                />
                <Button
                  aria-label={`删除第 ${index + 1} 条链接`}
                  icon={<IconClose size={12} />}
                  disabled={locked || item.status === 'pending' || importing}
                  onClick={() => removeUrl(item.id)}
                />
              </div>
              {problem && (
                <p id={problemId} className="app-guide-row__problem">
                  {problem}
                </p>
              )}
              <ImportItemState item={item} busy={busy} onRetry={() => void retryItem(item)} />
            </li>
          )
        })}
      </ol>
      <Button
        ref={addUrlRef}
        type="dashed"
        block
        icon={<IconPlus size={12} />}
        onClick={addUrl}
        disabled={importing}
      >
        添加链接
      </Button>
      <p className="app-guide-hint">每行一条 http(s) 订阅链接，逐条提交；失败的链接可以单独重试或删除。</p>
    </div>
  )

  const pasteLocked = pasteItem.status === 'success'
  const pastePane = (
    <div className="app-guide-pane" data-testid="guide-paste-pane">
      <TextArea
        aria-label="订阅内容"
        className="app-guide-textarea"
        value={pasteItem.content}
        rows={7}
        readOnly={pasteLocked || importing}
        disabled={pasteItem.status === 'pending'}
        spellCheck={false}
        placeholder={
          '每行一条 ss:// vmess:// vless:// trojan:// hysteria2:// socks5:// 链接，或整份 base64 订阅\n也可以直接粘贴 Clash / mihomo YAML（含 proxies: 段）'
        }
        onChange={(event) => updatePaste(event.target.value)}
      />
      <ImportItemState item={pasteItem} busy={busy} onRetry={() => void retryItem(pasteItem)} />
      {pasteLocked && (
        <Button size="small" disabled={importing} onClick={() => setPasteItem(newPasteItem())}>
          粘贴新的内容
        </Button>
      )}
      <p className="app-guide-hint">
        支持链接列表、base64 订阅或 Clash / mihomo YAML；单次不超过 {SUBSCRIPTION_LIMIT_LABEL}。
      </p>
    </div>
  )

  const filePane = (
    <div className="app-guide-pane" data-testid="guide-file-pane">
      <div className="app-guide-file-pick">
        <Button
          icon={<IconFolder size={14} />}
          onClick={() => fileInputRef.current?.click()}
          disabled={importing}
        >
          选择本地 YAML
        </Button>
        <span className="app-guide-hint">可一次多选；订阅名使用完整文件名。</span>
      </div>
      <input
        ref={fileInputRef}
        type="file"
        multiple
        accept=".txt,.conf,.yaml,.yml,text/plain"
        className="sr-only"
        tabIndex={-1}
        aria-label="选择本地订阅文件"
        onChange={(event) => void pickFiles(event)}
      />
      {fileItems.length === 0 ? (
        <p className="app-guide-empty" data-testid="guide-file-empty">
          尚未选择文件
        </p>
      ) : (
        <ul className="app-guide-list" aria-label="已选择的文件">
          {fileItems.map((item) => (
            <li
              key={item.id}
              className="app-guide-row"
              data-status={item.status}
              data-testid="guide-file-row"
            >
              <div className="app-guide-row__main">
                <span className="app-guide-file__name" title={item.fileName}>
                  {item.fileName}
                </span>
                <span className="app-guide-file__size">{formatSize(item.size)}</span>
                <Button
                  aria-label={`移除 ${item.fileName}`}
                  icon={<IconClose size={12} />}
                  disabled={item.status === 'success' || item.status === 'pending' || importing}
                  onClick={() => removeFile(item.id)}
                />
              </div>
              <ImportItemState item={item} busy={busy} onRetry={() => void retryItem(item)} />
            </li>
          ))}
        </ul>
      )}
      <p className="app-guide-hint">
        支持 .txt / .conf / .yaml / .yml：链接列表、base64 订阅或 Clash / mihomo YAML；单个文件不超过{' '}
        {SUBSCRIPTION_LIMIT_LABEL}。
      </p>
    </div>
  )

  const importBody = (
    <div className="app-guide-import" data-testid="guide-import">
      {engineNotice}
      <div
        className="app-guide-tabs"
        role="tablist"
        aria-label="导入方式"
        onKeyDown={(event) => {
          if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return
          event.preventDefault()
          if (importingRef.current) return
          const order = ['url', 'paste', 'file'] as const
          const index = order.indexOf(kind)
          const next =
            event.key === 'Home'
              ? order[0]
              : event.key === 'End'
                ? order[order.length - 1]
                : event.key === 'ArrowLeft'
                  ? order[(index - 1 + order.length) % order.length]
                  : order[(index + 1) % order.length]
          if (!next) return
          switchKind(next)
          event.currentTarget.querySelector<HTMLButtonElement>(`[id="${titleId}-${next}"]`)?.focus()
        }}
      >
        {(['url', 'paste', 'file'] as const).map((key) => (
          <Button
            type="text"
            role="tab"
            key={key}
            id={`${titleId}-${key}`}
            aria-controls={`${titleId}-pane`}
            aria-selected={key === kind}
            aria-disabled={importing && key !== kind}
            disabled={importing && key !== kind}
            tabIndex={kind === key ? 0 : -1}
            onClick={() => switchKind(key)}
            autoInsertSpace={false}
          >
            {KIND_LABELS[key]}
          </Button>
        ))}
      </div>
      <div
        className="app-guide-pane"
        role="tabpanel"
        id={`${titleId}-pane`}
        aria-labelledby={`${titleId}-${kind}`}
      >
        {kind === 'url' ? urlPane : kind === 'paste' ? pastePane : filePane}
      </div>
      {batchProgress && (
        <p className="app-guide-hint" role="status" data-testid="guide-import-progress">
          正在逐项导入（第 {batchProgress.current} / {batchProgress.total} 项），完成前不能修改、删除或切换导入方式。
        </p>
      )}
      {readingFiles > 0 && (
        <p className="app-guide-hint" role="status" data-testid="guide-file-reading">
          正在读取所选文件，读取完成后才能继续。
        </p>
      )}
      {existingNodes > 0 && (
        <p className="app-guide-hint" data-testid="guide-existing-nodes">
          本机已有 {existingNodes} 个节点：当前方式没有新的输入时，直接点「下一步」会用这些节点检查。
        </p>
      )}
      {skipPromptOpen && Modal && <Modal
        open
        title="部分订阅没有导入成功"
        centered
        mask={{ closable: false }}
        closable={{
          closeIcon: <IconClose size={16} aria-hidden="true" />,
          'aria-label': '关闭',
        }}
        onCancel={closeSkipPrompt}
        afterOpenChange={handleSkipModalAfterOpen}
        getContainer={() => dialogRef.current ?? document.body}
        footer={
          <div ref={skipModalRef}>
            <Button key="edit" ref={skipEditButtonRef} onClick={closeSkipPrompt} autoInsertSpace={false}>
              重新编辑
            </Button>
            <Button key="skip" type="primary" onClick={skipFailedAndContinue} autoInsertSpace={false}>
              略过失败项，继续检查
            </Button>
          </div>
        }
      >
        <p data-testid="guide-skip-prompt">{failureSummary}</p>
        <p>可以回去修改失败的链接，或略过它们，用已经导入的节点进入下一环节。</p>
      </Modal>}
      {failureSummary && (
        <div className="app-guide-notice is-error" role="alert" data-testid="guide-import-summary">
          <IconAlert size={14} />
          <span>{failureSummary}</span>
        </div>
      )}
      {importNotice && (
        <div className="app-guide-notice is-error" role="alert" data-testid="guide-import-notice">
          <IconAlert size={14} />
          <span>{importNotice}</span>
        </div>
      )}
      {quitError && (
        <div className="app-guide-notice is-error" role="alert" data-testid="guide-quit-error">
          <IconAlert size={14} />
          <span>{quitError}</span>
        </div>
      )}
    </div>
  )

  const scopeConfirmBody = (
    <div className="app-guide-scope" data-testid="guide-scope-confirm">
      {engineNotice}
      <div className="app-guide-scope-info">
        {/* 换到这一屏后的焦点落点（见 screenKey 的 layout effect）：说明本屏是什么。 */}
        <p className="app-guide-scope-info__title" ref={scopeTitleRef} tabIndex={-1}>
          即将开始检查
        </p>
        <dl className="app-guide-scope-details">
          <div>
            <dt>检查范围</dt>
            <dd>全部可用节点</dd>
          </div>
          <div>
            <dt>节点数量</dt>
            <dd>{scopeNodeCount} 个</dd>
          </div>
          <div>
            <dt>检查项目</dt>
            <dd>AI 服务、流媒体、纯净度</dd>
          </div>
          <div>
            <dt>下载测速</dt>
            <dd>关闭</dd>
          </div>
          <div>
            <dt>运行模式</dt>
            <dd>增量模式</dd>
          </div>
        </dl>
        <p className="app-guide-hint">
          下载测速已关闭，但检测仍会产生少量网络请求（连接性探测、AI服务访问等），实际耗时取决于节点数量和网络状况。进入系统后可在「检查任务」页自定义检查配置。
        </p>
      </div>
    </div>
  )

  const showCount = hasProgress && liveJob !== null && liveJob.status !== 'queued'
  const runStatusText =
    phase === 'starting'
      ? '正在发起检查…'
      : phase === 'aborting'
        ? '正在中止，最终状态以引擎回报为准'
        : !hasProgress
          ? '检查已提交，正在等待进度回报…'
          : liveJob?.status === 'queued'
            ? liveJob.queuePosition
              ? `排队中（第 ${liveJob.queuePosition} 位），前面的检查结束后开始`
              : '排队中，前面的检查结束后开始'
            : '正在检查节点，结果按节点逐个回填'

  const problemReason =
    phase === 'canceled'
      ? '本次检查已中止：已完成的结果会保留，但不会当成完整结论。'
      : phase === 'failed'
        ? liveJob?.status === 'interrupted'
          ? '引擎重启或退出，本次检查被中断。'
          : liveJob?.error
            ? `引擎报告检查失败：${liveJob.error}`
            : '引擎报告本次检查失败。'
        : phase === 'start-failed'
          ? '检查没有发起：引擎没有受理这次请求。'
          : phase === 'start-unknown'
            ? '无法确认检查是否已受理。重新连接时会使用同一个请求编号，服务端会恢复已经受理的任务，避免重复创建。'
          : '与引擎的进度连接中断，暂时无法确认检查是否已经结束；重新连接后以引擎记录的状态为准。'

  const checkBody = (
    <div className="app-guide-check" data-testid="guide-check">
      {engineNotice}
      {running ? (
        <div className="app-guide-progress" data-testid="guide-check-running">
          <Spin size="large" />
          <p className="app-guide-progress__status" role="status" data-testid="guide-check-status">
            {runStatusText}
            {showCount && (
              <span className="app-guide-progress__count" data-testid="guide-check-count">
                已完成 {completed} / 共 {total} 个节点
              </span>
            )}
          </p>
          {reconnects > 0 && (
            <p className="app-guide-hint" data-testid="guide-stream-reconnecting">
              进度连接中断，正在第 {reconnects} 次重连…
            </p>
          )}
          {abortError && (
            <div className="app-guide-notice is-error" role="alert" data-testid="guide-abort-error">
              <IconAlert size={14} />
              <span>中止失败：{abortError}。任务仍在运行，可以再试一次或继续等待。</span>
            </div>
          )}
          <p className="app-guide-hint">
            默认检查：全部可用节点 · AI 服务 · 流媒体 · 纯净度 · 不测速 · 增量模式
          </p>
        </div>
      ) : (
        <div className="app-guide-problem" data-testid={`guide-check-${phase}`}>
          <span className="app-guide-problem__icon" aria-hidden="true">
            <IconAlert size={22} />
          </span>
          <p className="app-guide-problem__reason">{problemReason}</p>
          {(phase === 'canceled' || phase === 'failed') && liveJob && (
            <p className="app-guide-hint" data-testid="guide-check-partial">
              已完成 {completed} / 共 {total} 个节点；结果已保留，进入系统后可在「检查任务」页回看。
            </p>
          )}
          {phase === 'lost' && hasProgress && liveJob && (
            <p className="app-guide-hint" data-testid="guide-check-last-known">
              断开前最后一次回报：已完成 {completed} / 共 {total} 个节点。重新连接会继续跟踪同一个任务，不会另起一次检查。
            </p>
          )}
          {checkError && (
            <p className="app-guide-problem__detail" data-testid="guide-check-error">
              {checkError}
            </p>
          )}
        </div>
      )}
    </div>
  )

  const recommendLine = !hasCapability('recommendations')
    ? '推荐结论暂不可用，不影响进入系统。'
    : recommendationsQuery.isLoading
      ? '正在读取本次推荐结论…'
      : recommendationsQuery.isError
        ? '推荐结论读取失败，不影响进入系统；可在「推荐」页重试。'
        : !reportForRun
          ? '还没有本次运行的推荐报告，不影响进入系统。'
          : eligibleCount > 0
            ? `按当前门槛可推荐 ${eligibleCount} 个节点，进入系统后在「推荐」页查看。`
            : '当前门槛下暂无可推荐节点，进入系统后可在「设置 · 评分与推荐」调整门槛。'

  const systemBody = (
    <div className="app-guide-system" data-testid="guide-result">
      <span className="app-guide-system__icon" aria-hidden="true">
        <IconCheck size={24} />
      </span>
      <p className="app-guide-system__lead" data-testid="guide-summary-total">
        本次检查了 {summary.checked} 个节点
        {summary.total > summary.checked ? `（共 ${summary.total} 个）` : ''}
      </p>
      <dl className="app-guide-summary" data-testid="guide-summary">
        <div>
          <dt>正常</dt>
          <dd>{summary.ok}</dd>
        </div>
        <div>
          <dt>受限</dt>
          <dd>{summary.restricted}</dd>
        </div>
        <div>
          <dt>拦截</dt>
          <dd>{summary.blocked}</dd>
        </div>
        <div>
          <dt>无法判定</dt>
          <dd>{summary.unknown}</dd>
        </div>
      </dl>
      <p className="app-guide-hint" data-testid="guide-recommend-line">
        {recommendLine}
      </p>
    </div>
  )

  let footer: ReactNode
  if (step === 0) {
    if (showScopeConfirm) {
      // 范围确认屏的按钮：可以暂缓或继续
      // 范围确认屏与导入页的页脚都是「三个按钮」，React 会按位置复用 Button 实例：这一屏的
      // 「开始体检」会继承导入页「下一步」的实例，连同它批次结束后还在退场中的 loading 图标
      // （折叠不可见，但 role=img aria-label=loading 留在无访问树里，读屏念成「loading 开始体检」）。
      // 固定 key 让每个动作各自挂载，空闲状态的可访问名就是按钮自己的文字。
      footer = (
        <>
          <Button
            key="scope-defer"
            size="large"
            onClick={deferGuide}
            disabled={importing || readingFiles > 0 || starting}
            autoInsertSpace={false}
          >
            暂缓，稍后再说
          </Button>
          <Button
            key="scope-back"
            size="large"
            onClick={backToImportFromScope}
            disabled={importing || starting}
            autoInsertSpace={false}
          >
            返回
          </Button>
          <Button
            key="scope-start"
            size="large"
            type="primary"
            onClick={confirmScope}
            disabled={importing || starting}
            loading={starting}
            autoInsertSpace={false}
          >
            开始体检
          </Button>
        </>
      )
    } else {
      footer = (
        <>
          <Button size="large" onClick={() => void quitApp()} loading={quitting} disabled={importing} autoInsertSpace={false}>
            关闭窗口
          </Button>
          <Button
            size="large"
            onClick={deferGuide}
            disabled={importing || readingFiles > 0}
            autoInsertSpace={false}
          >
            暂缓，稍后再说
          </Button>
          <Button
            ref={nextButtonRef}
            size="large"
            type="primary"
            onClick={() => void handleNext()}
            loading={importing}
            disabled={readingFiles > 0}
          >
            下一步
          </Button>
        </>
      )
    }
  } else if (step === 1 && running) {
    footer = (
      <Button
        ref={abortTriggerRef}
        size="large"
        disabled={phase !== 'tracking'}
        onClick={() => setCancelConfirmOpen(true)}
      >
        中止检查
      </Button>
    )
  } else if (step === 1 && phase === 'lost') {
    // 断流：任务可能还在跑。不给「返回导入 / 重试检查」（会丢掉 runId、重复发起），
    // 只给恢复同一个任务的重连，以及对它的中止控制。
    footer = (
      <>
        <Button
          ref={abortTriggerRef}
          size="large"
          disabled={engineBusy}
          onClick={() => setCancelConfirmOpen(true)}
        >
          中止检查
        </Button>
        <Button size="large" type="primary" loading={engineBusy} onClick={() => void recoverCheck()}>
          重新连接引擎
        </Button>
      </>
    )
  } else if (step === 1 && phase === 'start-unknown') {
    footer = (
      <Button
        size="large"
        type="primary"
        loading={engineBusy}
        disabled={engineBusy}
        onClick={() => void recoverUnknownStart()}
      >
        重新连接并确认检查
      </Button>
    )
  } else if (step === 1) {
    footer = (
      <>
        <Button size="large" onClick={backToImport}>
          返回导入
        </Button>
        {phase !== 'canceled' && (
          <Button size="large" loading={engineBusy} onClick={() => void recoverCheck()}>
            重新连接引擎
          </Button>
        )}
        <Button size="large" type="primary" disabled={engineBusy} onClick={retryCheck}>
          {phase === 'canceled' ? '重新检查' : '重试检查'}
        </Button>
      </>
    )
  } else {
    footer = (
      <Button size="large" type="primary" onClick={enterSystem}>
        进入系统
      </Button>
    )
  }

  return (
    <div
      className="app-guide-overlay"
      data-testid="first-run-guide"
      data-engine-status={engineStatus}
      {...(layer.covered ? { inert: true, 'aria-hidden': true } : {})}
    >
      {/* 标题栏被盖住后窗口仍要能拖动：顶部留一条与原标题栏等高的拖拽区。 */}
      <div className="app-guide-overlay__drag" aria-hidden="true" />
      <div className="app-guide-overlay__center">
        <section
          ref={dialogRef}
          className="app-guide"
          role="dialog"
          aria-modal="true"
          aria-labelledby={titleId}
          data-testid={`guide-step-${step + 1}`}
        >
          <header className="app-guide__head">
            <h2 id={titleId} ref={headingRef} className="app-guide__title" tabIndex={-1}>
              {title}
            </h2>
            <div className="app-guide__steps" role="group" aria-label="首检步骤">
              <Steps
                current={step}
                titlePlacement="vertical"
                iconRender={renderStepIcon}
                classNames={{ item: 'app-guide__step' }}
                items={stepItems}
              />
            </div>
          </header>
          <div className="app-guide__body">
            {step === 0 && showScopeConfirm
              ? scopeConfirmBody
              : step === 0
                ? importBody
                : step === 1
                  ? checkBody
                  : systemBody}
          </div>
          <footer className="app-guide__footer">{footer}</footer>
        </section>
      </div>

      {/* 中止确认（保留既有口径）：讲清已完成部分会保留、不可续跑，确认后才取消。 */}
      {cancelConfirmOpen && (
        <div className="app-guide-confirm" role="presentation">
          <div
            className="app-guide-confirm__backdrop"
            aria-hidden="true"
            onClick={() => {
              if (phase !== 'aborting') closeConfirm()
            }}
          />
          <div
            ref={confirmRef}
            className="app-guide-confirm__panel"
            role="dialog"
            aria-modal="true"
            aria-labelledby={cancelTitleId}
            aria-describedby={cancelDescId}
            data-testid="guide-cancel-confirm"
          >
            <h3 id={cancelTitleId} className="app-guide-confirm__title">
              中止本次检查？
            </h3>
            <p id={cancelDescId} className="app-guide-confirm__desc">
              已完成 {completed} 个节点的结果会保留；剩余节点不会继续检查，本次运行不可续跑。中止后停留在这一步，可以重新检查或返回导入。
            </p>
            <div className="app-guide-confirm__actions">
              <Button ref={keepCheckingRef} disabled={phase === 'aborting'} onClick={closeConfirm}>
                继续检查
              </Button>
              <Button
                type="primary"
                danger
                loading={phase === 'aborting'}
                onClick={() => void confirmAbort()}
              >
                确认中止
              </Button>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}
