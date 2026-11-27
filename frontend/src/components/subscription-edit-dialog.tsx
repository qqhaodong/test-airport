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
}: {
  open: boolean
  item: Subscription | null
  onClose: () => void
  onSaved?: (message: string) => void
}) {
  if (!open || !item) return null
  // key 绑定订阅 id：换一条订阅就重挂载，表单状态天然重置，
  // 不需要在 effect 里 setState（那会触发级联渲染，也被 lint 禁止）。
  return <SubscriptionEditDialogContent key={item.id} item={item} onClose={onClose} onSaved={onSaved} />
}

function SubscriptionEditDialogContent({
  item,
  onClose,
  onSaved,
}: {
  item: Subscription
  onClose: () => void
  onSaved?: (message: string) => void
}) {
  const update = useUpdateSubscription()
  const initialCron = item.updateCron ?? ''
  const startsCustom = !isPresetCron(initialCron)
  const [name, setName] = useState(item.name)
  const [url, setUrl] = useState(item.url ?? '')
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
    // 列表里的地址是脱敏值：只有用户真的改了才提交，避免把 *** 写回库。
    if (item.kind === 'url' && url.trim() !== (item.url ?? '')) {
      patch.url = url.trim()
    }
    update.mutate(
      { id: item.id, patch },
      {
        onSuccess: () => {
          onSaved?.(`已保存「${name.trim()}」，${SUBSCRIPTION_SYNC_NOTE}`)
          onClose()
        },
        onError: (mutationError) => setError(errorMessage(mutationError)),
      },
    )
  }

  return (
    <div className="app-dialog" role="presentation">
      <div className="app-dialog__backdrop" onClick={onClose} />
      <div className="app-dialog__panel" role="dialog" aria-modal="true" aria-label="编辑订阅">
        <header className="app-dialog__head">
          <div>
            <h2 className="app-dialog__title">编辑订阅</h2>
            <p className="app-dialog__subtitle">
              地址、更新频率、启停与关联体检在同一处修改；{SUBSCRIPTION_SYNC_NOTE}，
              订阅管理与定时任务两边同步生效。
            </p>
          </div>
        </header>
        <div className="app-dialog__body">
        <form className="app-form-grid" onSubmit={submit}>
          <span className="app-form-label">名称</span>
          <span className="app-form-value">
            <input
              className="app-input"
              aria-label="订阅名称"
              value={name}
              onChange={(event) => setName(event.target.value)}
            />
          </span>

          <span className="app-form-label">订阅地址</span>
          <span className="app-form-value">
            {item.kind === 'url' ? (
              <input
                className="app-input mono"
                aria-label="订阅地址"
                value={url}
                onChange={(event) => setUrl(event.target.value)}
              />
            ) : (
              <span className="app-muted">该订阅来自粘贴或文件，没有可更新的地址</span>
            )}
          </span>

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

          <span className="app-form-label">更新频率</span>
          <span className="app-form-value">
            <select
              className="app-input mono"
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
                  {preset.label}（{preset.cron}）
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
            <span className="app-muted mono">
              {effectiveCron
                ? `${effectiveCron} · ${describeCron(effectiveCron)}`
                : '仅手动更新'}
            </span>
            <span className="app-muted">
              {SUBSCRIPTION_SYNC_NOTE}；与「定时任务 · 订阅更新」共用同一份配置。
            </span>
          </span>

          <span className="app-form-label">启用</span>
          <span className="app-form-value">
            <label className="app-check">
              <input
                type="checkbox"
                aria-label="启用订阅"
                checked={enabled}
                onChange={(event) => setEnabled(event.target.checked)}
              />
              启用该订阅
            </label>
          </span>

          <span className="app-form-label">关联体检</span>
          <span className="app-form-value">
            <label className="app-check">
              <input
                type="checkbox"
                aria-label="更新后自动检查"
                checked={autoCheck}
                onChange={(event) => setAutoCheck(event.target.checked)}
              />
              更新后自动检查（AI + 纯净度）
            </label>
          </span>

          {error && <p className="app-note-inline app-note-inline--danger">{error}</p>}

          <span className="app-form-label" />
          <span className="app-form-value">
            <div className="app-row">
              <Button type="submit" variant="primary" loading={update.isPending}>
                保存
              </Button>
              <Button variant="ghost" type="button" onClick={onClose}>
                取消
              </Button>
            </div>
          </span>
        </form>
        </div>
      </div>
    </div>
  )
}
