import { useEffect, useRef, useState } from 'react'
import type { ChangeEvent, FormEvent } from 'react'
import {
  Button,
  InlineNote,
  SegmentedControl,
  IconAlert,
} from '@ipcheck/ui'
import { MAX_SUBSCRIPTION_BYTES } from '@ipcheck/contracts'
import type {
  ImportSubscriptionRequest,
  ImportSubscriptionResponse,
  ParseIssue,
  Subscription,
  SubscriptionKind,
  SubscriptionNetworkMode,
  SubscriptionRequestProfile,
} from '@ipcheck/contracts'
import { errorMessage } from '../api/client'
import {
  describeSubscriptionFailure,
  type SubscriptionFailure,
  type SubscriptionFailureActionKind,
} from '../api/subscription-errors'
import { useImportSubscription, useUpdateSubscription } from '../api/catalog'
import { SUBSCRIPTION_CRON_OPTIONS } from '../lib/node-result'
import { describeSourceAccounting } from './import-accounting'
import { validateRemoteUrl } from './validate-remote-url'
import { SubscriptionFailureNotice } from './subscription-failure-notice'
import { DialogShell } from './dialog-shell'
import { useDialogFocus } from './use-dialog-focus'

/**
 * 检测脱敏占位符：路径被整体替换为 /***，或任意参数值在 URL 解码后恰好为 ***。
 * 不检测子串（如 prefix***suffix 是合法令牌）、不检测 Base64 形式（如 Kioq）。
 */
function isSanitizedPlaceholder(url: string): boolean {
  try {
    const urlObj = new URL(url)
    let path = urlObj.pathname
    try {
      path = decodeURIComponent(path)
    } catch {
      // 路径不是合法百分号编码时按原样比较；后端仍会做最终校验。
    }
    if (path === '/***') {
      return true
    }
    for (const [, value] of urlObj.searchParams) {
      if (value === '***') {
        return true
      }
    }
    return false
  } catch {
    // 解析失败当作合法 URL，由后端校验
    return false
  }
}

const KIND_OPTIONS: Array<{ value: SubscriptionKind; label: string }> = [
  { value: 'url', label: '订阅链接' },
  { value: 'paste', label: '粘贴内容' },
  { value: 'file', label: '本地文件' },
]

/** 阶段 A：网络模式与请求口径选项（默认 system + clash，设计 §5.1/§6）。 */
export const NETWORK_MODE_OPTIONS: Array<{ value: SubscriptionNetworkMode; label: string }> = [
  { value: 'system', label: '跟随系统网络' },
  { value: 'direct', label: '直连' },
]

export const REQUEST_PROFILE_OPTIONS: Array<{ value: SubscriptionRequestProfile; label: string }> = [
  { value: 'clash', label: 'Clash 兼容' },
  { value: 'generic', label: '通用' },
  { value: 'custom', label: '自定义' },
]

/** 网络模式与请求口径的共享控件（导入与编辑共用，保存值供手动/定时刷新一致读取）。 */
export function NetworkRequestProfileFields({
  networkMode,
  requestProfile,
  customUA,
  onChange,
}: {
  networkMode: SubscriptionNetworkMode
  requestProfile: SubscriptionRequestProfile
  customUA: string
  disabled?: boolean
  onChange: (patch: {
    networkMode?: SubscriptionNetworkMode
    requestProfile?: SubscriptionRequestProfile
    customUA?: string
  }) => void
}) {
  return (
    <>
      <div className="app-field app-field--span">
        <span className="app-field__label">网络模式</span>
        <SegmentedControl
          ariaLabel="网络模式"
          options={NETWORK_MODE_OPTIONS}
          value={networkMode}
          onChange={(value) => onChange({ networkMode: value as SubscriptionNetworkMode })}
        />
        <InlineNote>
          {networkMode === 'system'
            ? '经系统代理解析通道获取代理候选后由本引擎受控下载；不修改任何系统网络设置。'
            : '跳过应用层代理发现，由引擎受控直连（已有 TUN 仍可能接管流量，不等同于绕过 VPN）。'}
        </InlineNote>
      </div>
      <div className="app-field app-field--span">
        <span className="app-field__label">请求配置</span>
        <SegmentedControl
          ariaLabel="请求配置"
          options={REQUEST_PROFILE_OPTIONS}
          value={requestProfile}
          onChange={(value) => onChange({ requestProfile: value as SubscriptionRequestProfile })}
        />
        {requestProfile === 'custom' && (
          <label className="app-field">
            <span className="app-field__label">自定义 UA</span>
            <input
              className="app-input mono"
              value={customUA}
              maxLength={512}
              placeholder="例如：ClashforWindows/0.19.23"
              onChange={(event) => onChange({ customUA: event.target.value })}
              aria-label="自定义 UA"
            />
            <InlineNote>最长 512 字符，不接受换行符；自定义 UA 只影响订阅下载请求头。</InlineNote>
          </label>
        )}
      </div>
    </>
  )
}

const KIND_TIPS: Record<SubscriptionKind, string> = {
  url: '支持 HTTP 和 HTTPS，拉取超时为 15 秒。订阅列表和编辑窗口会隐藏地址中的路径和查询参数。',
  paste:
    '每行一条 ss:// vmess:// vless:// trojan:// hysteria2:// socks5:// 链接、整份 base64 订阅，或 Clash / mihomo YAML（proxies 段）。YAML 里不支持的协议和缺字段条目会逐条列出并标出行号，其余节点照常导入。',
  file:
    '读取本地 .txt / .conf / .yaml / .yml 订阅文件（链接列表、base64 或 Clash / mihomo YAML），内容不会离开本机，只提交给本地引擎解析。',
}

export { validateRemoteUrl }

/**
 * 图22：粘贴内容既不含 proxies 段、也没有链接前缀、也不像 base64 时，提交前就地提示。
 * 只是提前挡掉明显不是订阅的内容，真正的格式判定仍以引擎为准（YAML / base64 / 链接列表）。
 */
export function pasteMissingProxies(content: string): boolean {
  const trimmed = content.trim()
  if (!trimmed) return false
  if (trimmed.includes('proxies') || trimmed.includes('://')) return false
  // 整份 base64 订阅没有这些关键字：只含 base64 字符集且较长时放行，交给引擎解析。
  const compact = trimmed.replace(/\s+/g, '')
  if (compact.length >= 64 && /^[A-Za-z0-9+/=_-]+$/.test(compact)) return false
  return true
}

/**
 * 导入失败的分类与出路统一在 `../api/subscription-errors`：
 * 表11 的超时 / 非 200 / 解析失败三类保持原文案与出路，设计 §8 的安全拒绝
 * （目标被拒、证书失败、代理认证等）不再落进「导入失败 + 重试」的兜底，
 * 而是给出对应标题与不经网络的安全出路。首检第 1 步复用同一份分类。
 */

export interface ImportSubscriptionDialogProps {
  open: boolean
  onClose: () => void
  onImported?: (result: ImportSubscriptionResponse) => void
  /** 编辑模式（表11）：传入订阅后展示地址 / 启用 / 频率 / 自动检查等编辑字段。 */
  editing?: Subscription | null
  scopeClassName?: string
}

export function ImportSubscriptionDialog({
  open,
  onClose,
  onImported,
  editing = null,
  scopeClassName,
}: ImportSubscriptionDialogProps) {
  // 关闭时直接卸载：状态随挂载重置，比在 effect 里逐项 setState 更可靠，
  // 也不会出现「打开第一帧还残留上一次结果」的闪烁。
  if (!open) return null
  if (editing) {
    return <ImportEditContent key={editing.id} item={editing} onClose={onClose} scopeClassName={scopeClassName} />
  }
  return <ImportDialogContent onClose={onClose} onImported={onImported} scopeClassName={scopeClassName} />
}

/** 编辑模式（表11 仅编辑字段：订阅地址 / 启用订阅；名称 / 频率 / 自动检查共用）。 */
function ImportEditContent({
  item,
  onClose,
  scopeClassName,
}: {
  item: Subscription
  onClose: () => void
  scopeClassName?: string
}) {
  const update = useUpdateSubscription()
  // 遮罩、关闭按钮、Esc 与取消 / 保存成功共用 dialog.close：保存进行中一律不关闭，关闭后回焦触发器。
  const dialog = useDialogFocus(onClose, { busy: update.isPending })
  const [name, setName] = useState(item.name)
  // 问题 01 修复：地址替换采用明确的交互模式
  const [replaceUrl, setReplaceUrl] = useState(false) // 是否选择替换地址
  const [newUrl, setNewUrl] = useState('') // 新地址输入（只在替换模式下使用）
  const [cron, setCron] = useState(item.updateCron ?? '0 2 * * *')
  const [enabled, setEnabled] = useState(item.enabled)
  const [autoCheck, setAutoCheck] = useState(item.autoCheck ?? true)
  // 阶段 A：编辑模式显示并保存网络模式 / 请求配置（缺省回落 system + clash）。
  const [networkMode, setNetworkMode] = useState<SubscriptionNetworkMode>(item.networkMode ?? 'system')
  const [requestProfile, setRequestProfile] = useState<SubscriptionRequestProfile>(item.requestProfile ?? 'clash')
  const [customUA, setCustomUA] = useState(item.customUA ?? '')
  const [error, setError] = useState<string | null>(null)

  const submit = (event: FormEvent) => {
    event.preventDefault()
    if (!name.trim()) {
      setError('请填写订阅名称')
      return
    }
    const patch: Record<string, unknown> = {
      name: name.trim(),
      updateCron: cron,
      enabled,
      autoCheck,
      networkMode,
      requestProfile,
      ...(requestProfile === 'custom' ? { customUA: customUA.trim() } : {}),
    }
    // 问题 01 修复：只有在明确选择替换地址时才提交 url
    if (item.kind === 'url' && replaceUrl) {
      const trimmedNewUrl = newUrl.trim()
      if (!trimmedNewUrl) {
        setError('请输入新的订阅地址')
        return
      }
      // 检测脱敏占位符：解码后的参数值是否恰好为 ***
      if (isSanitizedPlaceholder(trimmedNewUrl)) {
        setError('订阅地址不能包含脱敏占位符，请输入完整的真实地址（含完整 token）')
        return
      }
      const invalid = validateRemoteUrl(trimmedNewUrl)
      if (invalid) {
        setError(invalid)
        return
      }
      patch.url = trimmedNewUrl
    }
    update.mutate(
      { id: item.id, patch },
      {
        onSuccess: () => dialog.close(),
        onError: (mutationError) => setError(errorMessage(mutationError)),
      },
    )
  }

  return (
    <DialogShell
      title="编辑订阅"
      subtitle="保存后同步到 5.1.7（2）订阅更新调度；停用后保留节点但不再自动拉取。"
      closeLabel="关闭编辑对话框"
      edit
      testId="import-dialog"
      scopeClassName={scopeClassName}
      dialog={dialog}
    >
      <div className="app-dialog__body">
        <form className="app-form-grid" onSubmit={submit} data-testid="import-edit-form">
            <label className="app-field app-field--span">
              <span className="app-field__label">订阅名称</span>
              <input
                className="app-input"
                value={name}
                aria-label="订阅名称"
                onChange={(event) => setName(event.target.value)}
              />
            </label>
            {/* 问题 01 修复：现有地址只读展示，单独的替换入口 */}
            <div className="app-field app-field--span">
              <span className="app-field__label">订阅地址</span>
              {item.kind === 'url' ? (
                <>
                  <div className="app-input mono" style={{ backgroundColor: 'var(--color-bg-inset)', cursor: 'not-allowed' }}>
                    {item.url}
                  </div>
                  <label className="app-check" style={{ marginTop: '8px' }}>
                    <input
                      type="checkbox"
                      checked={replaceUrl}
                      onChange={(event) => {
                        setReplaceUrl(event.target.checked)
                        if (!event.target.checked) {
                          setNewUrl('')
                        }
                      }}
                      aria-label="替换订阅地址"
                    />
                    替换为新地址
                  </label>
                  {replaceUrl && (
                    <>
                      <input
                        className="app-input mono"
                        style={{ marginTop: '8px' }}
                        placeholder="输入完整的新订阅地址（含完整 token）"
                        value={newUrl}
                        onChange={(event) => setNewUrl(event.target.value)}
                        aria-label="新订阅地址"
                      />
                      <InlineNote>
                        请输入完整的真实地址，包含完整的 token 或 key 参数。不要粘贴已脱敏的地址（含 *** 占位符）。
                      </InlineNote>
                    </>
                  )}
                </>
              ) : (
                <span className="app-muted">该订阅来自粘贴或文件，没有可更新的地址</span>
              )}
            </div>
            {item.kind === 'url' && (
              <NetworkRequestProfileFields
                networkMode={networkMode}
                requestProfile={requestProfile}
                customUA={customUA}
                disabled={update.isPending}
                onChange={(patch) => {
                  if (patch.networkMode !== undefined) setNetworkMode(patch.networkMode)
                  if (patch.requestProfile !== undefined) setRequestProfile(patch.requestProfile)
                  if (patch.customUA !== undefined) setCustomUA(patch.customUA)
                }}
              />
            )}
            <label className="app-field app-field--span">
              <span className="app-field__label">更新频率</span>
              <select
                className="app-select"
                aria-label="更新频率"
                value={cron}
                onChange={(event) => setCron(event.target.value)}
              >
                {SUBSCRIPTION_CRON_OPTIONS.map((option) => (
                  <option key={option.cron || 'manual'} value={option.cron}>
                    {option.label}
                  </option>
                ))}
              </select>
            </label>
            <div className="app-field app-field--span app-switch-field">
              <span className="app-field__label">启用订阅</span>
              <button
                type="button"
                role="switch"
                aria-checked={enabled}
                aria-label="启用订阅"
                className={('app-switch ' + (enabled ? 'is-on' : '')).trim()}
                onClick={() => setEnabled((prev) => !prev)}
              >
                <span className="app-switch__knob" />
              </button>
              <span className="app-muted">{enabled ? '启用' : '停用'}</span>
            </div>
            <div className="app-field app-field--span app-switch-field">
              <span className="app-field__label">更新后自动检查</span>
              <button
                type="button"
                role="switch"
                aria-checked={autoCheck}
                aria-label="更新后自动检查"
                className={('app-switch ' + (autoCheck ? 'is-on' : '')).trim()}
                onClick={() => setAutoCheck((prev) => !prev)}
              >
                <span className="app-switch__knob" />
              </button>
              <span className="app-muted">开启时订阅拉取成功后自动创建一次 AI + 纯净度检查</span>
            </div>
            {error && (
              <div className="app-inline-error app-field--span" role="alert">
                <IconAlert size={14} />
                <span>{error}</span>
              </div>
            )}
            <div className="app-row app-field--span">
              <Button type="button" onClick={dialog.close} disabled={update.isPending}>
                取消
              </Button>
              <Button type="submit" variant="primary" loading={update.isPending}>
                保存
              </Button>
            </div>
          </form>
      </div>
    </DialogShell>
  )
}

function ImportDialogContent({
  onClose,
  onImported,
  scopeClassName,
}: Omit<ImportSubscriptionDialogProps, 'open' | 'editing'>) {
  const [kind, setKind] = useState<SubscriptionKind>('url')
  const [url, setUrl] = useState('')
  const [pasteDraft, setPasteDraft] = useState('')
  const [fileSource, setFileSource] = useState<{ name: string; content: string } | null>(null)
  const [name, setName] = useState('')
  const [cron, setCron] = useState('0 2 * * *')
  const [autoCheck, setAutoCheck] = useState(true)
  // 阶段 A：网络模式与请求配置（url 导入用；默认 system + clash）。
  const [networkMode, setNetworkMode] = useState<SubscriptionNetworkMode>('system')
  const [requestProfile, setRequestProfile] = useState<SubscriptionRequestProfile>('clash')
  const [customUA, setCustomUA] = useState('')
  const [localError, setLocalError] = useState<string | null>(null)
  const [noticeSeq, setNoticeSeq] = useState(0)
  const [failure, setFailure] = useState<SubscriptionFailure | null>(null)
  const [result, setResult] = useState<ImportSubscriptionResponse | null>(null)
  const [scheduleNote, setScheduleNote] = useState<string | null>(null)

  const importMutation = useImportSubscription()
  const updateMutation = useUpdateSubscription()
  const urlInputRef = useRef<HTMLInputElement>(null)
  const fileInputRef = useRef<HTMLInputElement>(null)
  const bodyRef = useRef<HTMLDivElement>(null)
  const resultTitleRef = useRef<HTMLParagraphElement>(null)
  // 每次选文件与切换导入方式都递增：更早的异步读取结果一律丢弃。
  const readSeq = useRef(0)

  const pending = importMutation.isPending
  const busy = pending || updateMutation.isPending
  // 遮罩、关闭按钮、Esc 与取消 / 完成共用 dialog.close：导入与后置调度写入期间一律不关闭，关闭后回焦触发器。
  const dialog = useDialogFocus(onClose, { busy, initialFocus: urlInputRef })

  // 粘贴草稿与已读取的文件快照互不相通：当前方式只能提交自己的内容。
  const content = kind === 'paste' ? pasteDraft : (fileSource?.content ?? '')
  const fileName = fileSource?.name ?? ''

  // 同一条提示再次出现时序号也会变化，滚动随之重新触发。
  function reportLocalError(message: string) {
    setLocalError(message)
    setNoticeSeq((seq) => seq + 1)
  }

  async function onPickFile(event: ChangeEvent<HTMLInputElement>) {
    const file = event.target.files?.[0]
    // 清掉已选值：重选同一个文件（同名重试）仍会触发下一次 change。
    event.target.value = ''
    if (!file) return
    const read = ++readSeq.current
    // 新读取开始即作废旧快照：失败、超限或空内容时没有可提交的文件内容。
    setFileSource(null)
    setLocalError(null)
    setFailure(null)
    if (file.size > MAX_SUBSCRIPTION_BYTES) {
      reportLocalError(`文件超过 4 MiB 上限（当前 ${(file.size / 1024 / 1024).toFixed(1)} MiB）`)
      return
    }
    try {
      const text = await file.text()
      if (read !== readSeq.current) return
      if (!text.trim()) {
        reportLocalError('文件内容为空，请选择其他订阅文件')
        return
      }
      setFileSource({ name: file.name, content: text })
      // 表11：本地 YAML 导入时订阅名称自动带文件名（用户已填则不覆盖）。
      setName((prev) => (prev.trim() ? prev : file.name.replace(/\.[^.]+$/, '')))
    } catch {
      if (read !== readSeq.current) return
      reportLocalError('读取文件失败，请确认文件是可读的纯文本')
    }
  }

  function switchKind(next: SubscriptionKind) {
    if (busy) return
    readSeq.current++
    setKind(next)
    setLocalError(null)
    setFailure(null)
  }

  // 校验与导入失败的提示出现在滚动区底部：出现时滚入可视区；jsdom 没有实现 scrollIntoView。
  useEffect(() => {
    if (!localError && !failure) return
    const node = bodyRef.current?.querySelector<HTMLElement>('[role="alert"]')
    if (!node || node.closest('[inert]')) return
    if (typeof node.scrollIntoView === 'function') node.scrollIntoView({ block: 'start' })
    if (!failure) return
    const active = document.activeElement
    if (!active || active === document.body || active.matches(':disabled') || !active.isConnected) node.focus({ preventScroll: true })
  }, [localError, noticeSeq, failure])

  // 导入成功后结果视图替换表单：焦点随切换落到标题，不停在已卸载的控件上。
  useEffect(() => {
    if (!result || resultTitleRef.current?.closest('[inert]')) return
    resultTitleRef.current?.focus({ preventScroll: true })
  }, [result])

  /** 失败卡片上的出路：重试重新提交；其余三项切到对应的导入方式。 */
  function handleFailureAction(action: SubscriptionFailureActionKind) {
    if (action === 'retry') {
      submit()
      return
    }
    switchKind(action)
  }

  function submit() {
    setLocalError(null)
    setFailure(null)
    // 表11：订阅名称必填，为空提交提示「请填写订阅名称」。
    if (!name.trim()) {
      reportLocalError('请填写订阅名称')
      return
    }
    if (kind === 'url') {
      const invalid = validateRemoteUrl(url)
      if (invalid) {
        reportLocalError(invalid)
        return
      }
    }
    if (kind !== 'url' && content.trim() === '') {
      reportLocalError(kind === 'file' ? '请先选择一个订阅文件' : '请先粘贴订阅内容')
      return
    }
    if (kind === 'paste' && pasteMissingProxies(content)) {
      reportLocalError('粘贴内容里没有节点链接、YAML 或 base64 订阅')
      return
    }
    const body: ImportSubscriptionRequest = {
      kind,
      name: name.trim(),
      ...(kind === 'url' ? { url: url.trim() } : { content }),
      // 阶段 A：url 导入携带网络模式与请求配置（粘贴/文件无网络下载，不带）。
      ...(kind === 'url' ? { networkMode, requestProfile, ...(customUA.trim() ? { customUA: customUA.trim() } : {}) } : {}),
    }

    importMutation.mutate(body, {
      onSuccess: (data) => {
        // 表11：更新频率 / 更新后自动检查在保存后的订阅调度上生效。
        updateMutation.mutate(
          { id: data.subscription.id, patch: { updateCron: cron, autoCheck } },
          {
            onSuccess: () =>
              setScheduleNote(`已按「${cronLabel(cron)}」自动拉取${autoCheck ? '，拉取成功后自动检查' : ''}。`),
            onError: () =>
              setScheduleNote('订阅已导入，但更新频率 / 自动检查设置保存失败——可在订阅管理里再次保存。'),
          },
        )
        setResult(data)
        onImported?.(data)
      },
      onError: (error) => setFailure(describeSubscriptionFailure(error)),
    })
  }

  const issuePreview = result ? result.issues.slice(0, 5) : []
  // 解析问题分两类，文案必须如实区分：
  // - 已跳过：该行没有形成节点（畸形行/不支持的协议/重复项，以及缺 server、
  //   port、uuid 等摘要必需字段——field 为空的 missing_field）；
  // - 已入库待刷新：条目已入库但规范执行参数不完整（字段级诊断：gRPC 等不
  //   支持组合、字段冲突、REALITY 缺公钥等），需要重新导入获取完整参数。
  // 字段级诊断一律带 field 名；摘要层缺失字段的 missing_field 没有 field。
  const pendingRefreshIssue = (issue: ParseIssue): boolean =>
    ['unsupported_field', 'conflicting_field', 'invalid_field'].includes(issue.kind) ||
    (issue.kind === 'missing_field' && Boolean(issue.field))
  const hiddenIssues = result ? result.issues.slice(issuePreview.length) : []
  const hiddenPending = hiddenIssues.filter(pendingRefreshIssue).length
  const hiddenSkipped = hiddenIssues.length - hiddenPending
  const parsedEntries = result ? Object.entries(result.parsedKinds) : []
  const sourceEntries = result ? Object.entries(result.sourceKinds ?? {}) : []

  return (
    <DialogShell
      title="导入订阅"
      subtitle="解析成功后会按协议与指纹去重后写入本机 SQLite；不向任何第三方上传内容。"
      closeLabel="关闭导入对话框"
      testId="import-dialog"
      scopeClassName={scopeClassName}
      dialog={dialog}
    >

        {result ? (
          <div className="app-dialog__body" data-testid="import-result">
            <p ref={resultTitleRef} tabIndex={-1} className="app-dialog__result-title">
              已导入「{result.subscription.name}」：{describeSourceAccounting(result)}
            </p>
            {scheduleNote && <InlineNote tone="neutral">{scheduleNote}</InlineNote>}
            <dl className="app-facts">
              <dt>来源</dt>
              <dd>{result.source.kind}</dd>
              {result.source.url && (
                <>
                  <dt>地址</dt>
                  <dd className="mono">{result.source.url}</dd>
                </>
              )}
              <dt>协议分布</dt>
              <dd>
                {parsedEntries.length === 0
                  ? '—'
                  : parsedEntries.map(([key, value]) => `${key} ${value}`).join(' · ')}
              </dd>
              {sourceEntries.length > 0 && (
                <>
                  <dt>源协议统计</dt>
                  <dd>
                    {sourceEntries.map(([key, value]) => `${key} ${value}`).join(' · ')}
                  </dd>
                </>
              )}
              <dt>解析问题</dt>
              <dd>{result.issues.length === 0 ? '无' : `${result.issues.length} 行`}</dd>
            </dl>
            {issuePreview.length > 0 && (
              <>
                <hr className="app-divider" />
                <ul className="app-issue-list" aria-label="解析问题列表">
                  {issuePreview.map((issue) => (
                    <li key={`${issue.line}-${issue.kind}-${issue.reason}`}>
                      第 {issue.line} 行 · {issue.kind} · {issue.reason}
                    </li>
                  ))}
                </ul>
                {result.issues.length > issuePreview.length && (
                  <InlineNote tone="warning">
                    {hiddenPending > 0 && hiddenSkipped > 0
                      ? `还有 ${hiddenIssues.length} 条问题未展开；其中 ${hiddenPending} 行的节点已入库但执行参数不完整、需重新导入，另外 ${hiddenSkipped} 行已被跳过。`
                      : hiddenPending > 0
                        ? `还有 ${hiddenPending} 条问题未展开；这些行的节点已入库但执行参数不完整，需重新导入获取完整参数。`
                        : `还有 ${hiddenSkipped} 条问题未展开；这些行被跳过，其余节点已正常入库。`}
                  </InlineNote>
                )}
              </>
            )}
          </div>
        ) : (
          <div className="app-dialog__body" ref={bodyRef}>
            <SegmentedControl
              ariaLabel="导入方式"
              options={KIND_OPTIONS.map((option) => ({ ...option, disabled: busy }))}
              value={kind}
              onChange={(value) => switchKind(value as SubscriptionKind)}
            />

            <InlineNote>{KIND_TIPS[kind]}</InlineNote>

            {kind === 'url' && (
              <>
                <label className="app-field">
                  <span className="app-field__label">订阅地址</span>
                  <input
                    ref={urlInputRef}
                    className="app-input"
                    type="url"
                    inputMode="url"
                    placeholder="https://example.com/api/v1/client/subscribe?token=..."
                    value={url}
                    disabled={pending}
                    onChange={(event) => setUrl(event.target.value)}
                    aria-label="订阅地址"
                  />
                </label>
                <NetworkRequestProfileFields
                  networkMode={networkMode}
                  requestProfile={requestProfile}
                  customUA={customUA}
                  disabled={pending}
                  onChange={(patch) => {
                    if (patch.networkMode !== undefined) setNetworkMode(patch.networkMode)
                    if (patch.requestProfile !== undefined) setRequestProfile(patch.requestProfile)
                    if (patch.customUA !== undefined) setCustomUA(patch.customUA)
                  }}
                />
              </>
            )}

            {kind === 'paste' && (
              <label className="app-field">
                <span className="app-field__label">订阅内容</span>
                <textarea
                  className="app-textarea"
                  rows={8}
                  placeholder={'proxies:\n  - name: "香港-01"\n    type: ss\n    server: example.com\n    port: 8388\n    ...'}
                  value={pasteDraft}
                  disabled={pending}
                  onChange={(event) => setPasteDraft(event.target.value)}
                  aria-label="订阅内容"
                />
              </label>
            )}

            {kind === 'file' && (
              <div className="app-field">
                <span className="app-field__label">订阅文件</span>
                <div className="app-row">
                  <Button size="sm" onClick={() => fileInputRef.current?.click()} disabled={pending}>
                    选择文件
                  </Button>
                  <span className="app-muted">{fileName || '尚未选择文件'}</span>
                </div>
                <input
                  ref={fileInputRef}
                  type="file"
                  accept=".txt,.conf,.yaml,.yml,text/plain"
                  className="sr-only"
                  // 与首检引导的文件输入同一口径：负 tabIndex 让它退出原生 Tab 序列（Tab / Shift+Tab 都不停在
                  // 这个看不见的控件上），只由上面的「选择文件」按钮以脚本打开选择器。
                  tabIndex={-1}
                  aria-label="选择订阅文件"
                  disabled={pending}
                  onChange={onPickFile}
                />
              </div>
            )}

            <label className="app-field">
              <span className="app-field__label">订阅名称</span>
              <input
                className="app-input"
                type="text"
                placeholder="例如：CatNet 主订阅"
                value={name}
                disabled={pending}
                onChange={(event) => setName(event.target.value)}
                aria-label="订阅名称"
              />
            </label>

            <label className="app-field">
              <span className="app-field__label">更新频率</span>
              <select
                className="app-select"
                aria-label="更新频率"
                value={cron}
                disabled={pending}
                onChange={(event) => setCron(event.target.value)}
              >
                {SUBSCRIPTION_CRON_OPTIONS.map((option) => (
                  <option key={option.cron || 'manual'} value={option.cron}>
                    {option.label}
                  </option>
                ))}
              </select>
            </label>

            <div className="app-field app-switch-field">
              <span className="app-field__label">更新后自动检查</span>
              <button
                type="button"
                role="switch"
                aria-checked={autoCheck}
                aria-label="更新后自动检查"
                className={('app-switch ' + (autoCheck ? 'is-on' : '')).trim()}
                disabled={pending}
                onClick={() => setAutoCheck((prev) => !prev)}
              >
                <span className="app-switch__knob" />
              </button>
              <span className="app-muted">开启时订阅拉取成功后自动创建一次 AI + 纯净度检查</span>
            </div>

            {failure ? (
              <SubscriptionFailureNotice
                failure={failure}
                testId="import-failure"
                onAction={handleFailureAction}
                note="失败时弹窗保持打开，本次没有创建订阅。"
              />
            ) : (
              localError && (
                <div className="app-inline-error" role="alert">
                  <IconAlert size={14} />
                  <span>{localError}</span>
                </div>
              )
            )}
          </div>
        )}

        <footer className="app-dialog__foot">
          {result ? (
            <Button variant="primary" onClick={dialog.close} disabled={busy}>
              完成
            </Button>
          ) : (
            <>
              <Button onClick={dialog.close} disabled={pending}>
                取消
              </Button>
              <Button
                variant="primary"
                onClick={submit}
                loading={pending}
                disabled={kind === 'file' && !fileSource}
              >
                开始导入
              </Button>
            </>
          )}
        </footer>
    </DialogShell>
  )
}

function cronLabel(cron: string): string {
  return SUBSCRIPTION_CRON_OPTIONS.find((option) => option.cron === cron)?.label ?? cron
}
