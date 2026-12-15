import { useState } from 'react'
import { Button } from '@ipcheck/ui'
import { CRON_PRESETS } from '@ipcheck/contracts'
import type { FormEvent } from 'react'
import type {
  Subscription,
  SubscriptionNetworkMode,
  SubscriptionRequestProfile,
} from '@ipcheck/contracts'
import { useUpdateSubscription } from '../api/catalog'
import { errorMessage } from '../api/client'
import { describeCron } from './schedule-panel'
import { NetworkRequestProfileFields } from './import-subscription-dialog'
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

/**
 * 订阅编辑弹窗（表29「编辑」与表30 订阅更新行「编辑」共用）。
 *
 * 两处入口在 Word 里都指向 5.1.2（3）的编辑模式，所以必须同一套字段：
 * 名称、地址（仅订阅链接）、更新频率、启用、更新后自动检查。
 * 分开做两个表单会让「频率」与「地址」在两个地方各说一套。
 *
 * 更新频率按 Word 表31 / P397 的口径用**预设下拉**（每天 09:00 / 每 6 小时 /
 * 每周一 10:00），另留「自定义 Cron」输入并做五段式校验；不再是自由文本随便填。
 * 后置条件 P372 与（1）订阅管理 P379 要求「订阅改动同步到 5.1.2 分组与
 * 5.1.7（2）订阅更新调度」，所以弹窗与保存反馈都明示保存后立即同步。
 */
const CUSTOM_CRON = '__custom__'

/** Word 后置条件与表29 说明要求的保存提示（逐字）。 */
export const SUBSCRIPTION_SYNC_NOTE = '保存后立即同步到订阅更新调度'

const isPresetCron = (value: string): boolean =>
  value === '' || CRON_PRESETS.some((preset) => preset.cron === value)

export function SubscriptionEditDialog({
  open,
  item,
  onClose,
  onSaved,
  scopeClassName,
}: {
  open: boolean
  item: Subscription | null
  onClose: () => void
  onSaved?: (message: string) => void
  scopeClassName?: string
}) {
  if (!open || !item) return null
  // key 绑定订阅 id：换一条订阅就重挂载，表单状态天然重置，
  // 不需要在 effect 里 setState（那会触发级联渲染，也被 lint 禁止）。
  return <SubscriptionEditDialogContent
    key={item.id}
    item={item}
    onClose={onClose}
    onSaved={onSaved}
    scopeClassName={scopeClassName}
  />
}

function SubscriptionEditDialogContent({
  item,
  onClose,
  onSaved,
  scopeClassName,
}: {
  item: Subscription
  onClose: () => void
  onSaved?: (message: string) => void
  scopeClassName?: string
}) {
  const update = useUpdateSubscription()
  // 遮罩、关闭按钮、Esc 与下面的取消 / 保存成功共用 dialog.close：保存进行中一律不关闭，关闭后回焦触发器。
  const dialog = useDialogFocus(onClose, { busy: update.isPending })
  const initialCron = item.updateCron ?? ''
  const startsCustom = !isPresetCron(initialCron)
  const [name, setName] = useState(item.name)
  // 问题 01 修复：地址替换采用明确的交互模式
  const [replaceUrl, setReplaceUrl] = useState(false) // 是否选择替换地址
  const [newUrl, setNewUrl] = useState('') // 新地址输入（只在替换模式下使用）
  const [presetCron, setPresetCron] = useState(startsCustom ? '' : initialCron)
  const [customCron, setCustomCron] = useState(startsCustom ? initialCron : '')
  const [customMode, setCustomMode] = useState(startsCustom)
  const [enabled, setEnabled] = useState(item.enabled)
  const [autoCheck, setAutoCheck] = useState(item.autoCheck ?? false)
  // 阶段 A：编辑入口同样显示并保存下载网络模式 / 请求配置（缺省 system + clash）。
  // 之前只有导入弹窗内部带着这组字段，生产编辑弹窗缺这一段，编辑过的订阅
  // 无法改「跟随系统/直连」与请求口径——刷新仍按旧值走，口径不一致。
  const [networkMode, setNetworkMode] = useState<SubscriptionNetworkMode>(item.networkMode ?? 'system')
  const [requestProfile, setRequestProfile] = useState<SubscriptionRequestProfile>(
    item.requestProfile ?? 'clash',
  )
  const [customUA, setCustomUA] = useState(item.customUA ?? '')
  const [error, setError] = useState<string | null>(null)

  const effectiveCron = customMode ? customCron.trim() : presetCron

  const submit = (event: FormEvent) => {
    event.preventDefault()
    if (!name.trim()) {
      setError('订阅名称不能为空')
      return
    }
    // 表31 / P397：自定义 Cron 必须五段式，非法时不发写请求。
    if (effectiveCron && effectiveCron.split(/\s+/).filter(Boolean).length !== 5) {
      setError('Cron 需要是 5 个字段（分 时 日 月 周），例如 0 9 * * *')
      return
    }
    const patch: Record<string, unknown> = {
      name: name.trim(),
      enabled,
      updateCron: effectiveCron,
      autoCheck,
    }
    // 阶段 A：网络下载配置只对 URL 订阅有意义（粘贴/文件不联网拉取），
    // 与导入请求同口径保存；custom 口径才带 customUA，其余由后端 Normalize 清空。
    if (item.kind === 'url') {
      patch.networkMode = networkMode
      patch.requestProfile = requestProfile
      if (requestProfile === 'custom') {
        patch.customUA = customUA.trim()
      }
    }
    // 问题 01 修复：只有在明确选择替换地址时才提交 url；
    // 防止把响应中的脱敏掩码当作真实令牌写回数据库。
    if (item.kind === 'url' && replaceUrl) {
      const trimmedNewUrl = newUrl.trim()
      if (!trimmedNewUrl) {
        setError('请输入新的订阅地址')
        return
      }
      // 检测脱敏占位符：解码后的参数值是否恰好为 ***
      // （禁止任意子串匹配，如 prefix***suffix 是合法令牌）
      if (isSanitizedPlaceholder(trimmedNewUrl)) {
        setError('订阅地址不能包含脱敏占位符，请输入完整的真实地址（含完整 token）')
        return
      }
      patch.url = trimmedNewUrl
    }
    update.mutate(
      { id: item.id, patch },
      {
        onSuccess: () => {
          onSaved?.(`已保存「${name.trim()}」，${SUBSCRIPTION_SYNC_NOTE}`)
          dialog.close()
        },
        onError: (mutationError) => setError(errorMessage(mutationError)),
      },
    )
  }

  return (
    <DialogShell
      title="编辑订阅"
      closeLabel="关闭编辑对话框"
      edit
      testId="subscription-edit-dialog"
      scopeClassName={scopeClassName}
      dialog={dialog}
    >
      <form className="app-dialog__form" onSubmit={submit}>
        <div className="app-dialog__body app-edit-form">
            <label className="app-field">
              <span className="app-field__label">名称</span>
              <input
                className="app-input"
                aria-label="订阅名称"
                value={name}
                onChange={(event) => setName(event.target.value)}
              />
            </label>

            {/* 问题 01 修复：现有地址只读展示，单独的替换入口 */}
            {item.kind === 'url' ? (
              <div className="app-field">
                <span className="app-field__label">订阅地址</span>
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
                        setNewUrl('') // 取消替换时清空输入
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
                    <span className="app-muted app-edit-form__hint">
                      请输入完整的真实地址，包含完整的 token 或 key 参数。不要粘贴已脱敏的地址（含 *** 占位符）。
                    </span>
                  </>
                )}
              </div>
            ) : (
              <label className="app-field">
                <span className="app-field__label">订阅地址</span>
                <span className="app-muted">该订阅来自粘贴或文件，没有可更新的地址</span>
              </label>
            )}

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

            <div className="app-field">
              <span className="app-field__label">更新频率</span>
              <select
                className="app-input"
                aria-label="更新频率"
                value={customMode ? CUSTOM_CRON : presetCron}
                onChange={(event) => {
                  const value = event.target.value
                  if (value === CUSTOM_CRON) {
                    setCustomMode(true)
                  } else {
                    setCustomMode(false)
                    setPresetCron(value)
                  }
                }}
              >
                <option value="">仅手动更新</option>
                {CRON_PRESETS.map((preset) => (
                  <option key={preset.cron} value={preset.cron}>
                    {preset.label}
                  </option>
                ))}
                <option value={CUSTOM_CRON}>自定义 Cron（五段式）</option>
              </select>
              {customMode && (
                <input
                  className="app-input mono"
                  aria-label="自定义 Cron"
                  placeholder="0 9 * * *"
                  value={customCron}
                  onChange={(event) => setCustomCron(event.target.value)}
                />
              )}
              {effectiveCron && (
                <span className="app-muted app-edit-form__hint">
                  {describeCron(effectiveCron)} · <span className="mono">{effectiveCron}</span>
                </span>
              )}
            </div>

            <div className="app-edit-form__checks">
              <label className="app-check">
                <input
                  type="checkbox"
                  aria-label="启用订阅"
                  checked={enabled}
                  onChange={(event) => setEnabled(event.target.checked)}
                />
                启用该订阅
              </label>
              <label className="app-check">
                <input
                  type="checkbox"
                  aria-label="更新后自动检查"
                  checked={autoCheck}
                  onChange={(event) => setAutoCheck(event.target.checked)}
                />
                更新后自动检查（AI + 纯净度）
              </label>
            </div>

            {error && <p className="app-note-inline app-note-inline--danger" role="alert">{error}</p>}
          </div>
          <div className="app-dialog__foot">
            <Button variant="ghost" type="button" onClick={dialog.close} disabled={update.isPending}>
              取消
            </Button>
            <Button type="submit" variant="primary" loading={update.isPending}>
              保存
            </Button>
          </div>
        </form>
    </DialogShell>
  )
}
