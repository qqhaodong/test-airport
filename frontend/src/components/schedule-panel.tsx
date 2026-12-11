import { useEffect, useMemo, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { Button, Card, EmptyState, SegmentedControl, StatusBadge } from '@ipcheck/ui'
import {
  CHECK_ITEM_LABELS,
  CRON_PRESETS,
  validateCron,
} from '@ipcheck/contracts'
import type {
  CheckItem,
  ScheduleCreateRequest,
  ScheduleEntry,
  ScheduleScope,
  SchedulerState,
  Subscription,
} from '@ipcheck/contracts'
import {
  useCreateSchedule,
  useDeleteSchedule,
  useRunScheduleNow,
  useSchedules,
  useUpdateSchedule,
} from '../api/m5'
import { SubscriptionEditDialog } from './subscription-edit-dialog'
import { CHECKS_UNAVAILABLE_HINT, CHECKS_UNAVAILABLE_NOTICE } from './checks-gate'
import { useRefreshSubscription, useSubscriptions } from '../api/catalog'
import { describeSourceAccounting } from './import-accounting'
import { getMenuItems, handleMenuKeyboard } from '../lib/menu-keyboard'
import { moveFocusRelative } from '../lib/focus-navigation'

const ALL_ITEMS: CheckItem[] = ['ai', 'streaming', 'purity', 'speed']

/** Cron 的中文频率文案：把五段式翻成「每天 09:00」这种人话。 */
export function describeCron(cron: string): string {
  const preset = CRON_PRESETS.find((item) => item.cron === cron)
  if (preset) return preset.label
  const fields = cron.trim().split(/\s+/)
  if (fields.length !== 5) return '自定义频率'
  const [minute, hour, day, month, weekday] = fields as [string, string, string, string, string]
  if (day === '*' && month === '*' && weekday === '*') {
    if (hour.startsWith('*/')) return `每 ${hour.slice(2)} 小时`
    if (/^\d+$/.test(hour) && /^\d+$/.test(minute)) {
      return `每天 ${hour.padStart(2, '0')}:${minute.padStart(2, '0')}`
    }
  }
  if (/^\d+$/.test(weekday) && /^\d+$/.test(hour) && /^\d+$/.test(minute)) {
    const names = ['周日', '周一', '周二', '周三', '周四', '周五', '周六']
    const index = Number(weekday) % 7
    return `每${names[index]} ${hour.padStart(2, '0')}:${minute.padStart(2, '0')}`
  }
  return '自定义频率'
}

/** 下次运行注记，四态与 PRD 5.1.7（2）任务行一致。 */
export function describeNextRun(schedule: ScheduleEntry, now: number): string {
  if (!schedule.enabled) return '暂停中'
  if (schedule.lastStatus === 'queued') return '即将运行（队列就绪）'
  if (!schedule.nextRunAt) return '等待首次触发'
  const next = new Date(schedule.nextRunAt).getTime()
  if (Number.isNaN(next)) return '等待首次触发'
  const diff = next - now
  if (diff <= 0) return '即将运行（队列就绪）'
  const hours = Math.floor(diff / 3_600_000)
  if (hours >= 1) return `剩余 ${hours} 小时`
  const minutes = Math.max(1, Math.floor(diff / 60_000))
  return `剩余 ${minutes} 分钟`
}

function formatTime(iso?: string): string {
  if (!iso) return '—'
  const value = new Date(iso)
  if (Number.isNaN(value.getTime())) return '—'
  return value.toLocaleString('zh-CN', { hour12: false })
}

type Draft = {
  name: string
  cron: string
  checkItems: CheckItem[]
  scope: ScheduleScope
}

const EMPTY_DRAFT: Draft = {
  name: '每日体检',
  cron: CRON_PRESETS[0].cron,
  checkItems: ['ai', 'purity'],
  scope: 'all',
}

/** 定时任务面板：检查任务与订阅更新两条队列（表30），共用 /api/v1/schedules 与订阅接口。 */
export function SchedulePanel({ enabled, checksReady }: { enabled: boolean; checksReady: boolean }) {
  const query = useSchedules(enabled)
  const create = useCreateSchedule()
  const update = useUpdateSchedule()
  const remove = useDeleteSchedule()
  const runNow = useRunScheduleNow()

  const subscriptionsQuery = useSubscriptions(enabled)
  const refreshSubscription = useRefreshSubscription()

  const [editing, setEditing] = useState<{ id?: string; draft: Draft } | null>(null)
  const [cronMode, setCronMode] = useState<'preset' | 'custom'>('preset')
  const [editSub, setEditSub] = useState<Subscription | null>(null)
  const [queueTab, setQueueTab] = useState<'checks' | 'subscriptions'>('checks')
  const [menuFor, setMenuFor] = useState<string | null>(null)
  const [message, setMessage] = useState<string | null>(null)
  const [formError, setFormError] = useState<string | null>(null)
  const menuTriggerRefs = useRef<Map<string, HTMLElement>>(new Map())
  const menuListRefs = useRef<Map<string, HTMLDivElement>>(new Map())

  const scheduler: SchedulerState | undefined = query.data?.scheduler
  const items = query.data?.items ?? []
  const subscriptions = useMemo(() => subscriptionsQuery.data?.items ?? [], [subscriptionsQuery.data])
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 30_000)
    return () => clearInterval(timer)
  }, [])

  const checksRef = useRef<HTMLDivElement>(null)
  const subsRef = useRef<HTMLDivElement>(null)

  const switchQueue = (next: 'checks' | 'subscriptions') => {
    setQueueTab(next)
    const target = next === 'checks' ? checksRef.current : subsRef.current
    target?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  }

  const openCreate = () => {
    setEditing({ draft: EMPTY_DRAFT })
    setCronMode('preset')
    setFormError(null)
    setMessage(null)
  }

  const openEdit = (schedule: ScheduleEntry) => {
    setEditing({
      id: schedule.id,
      draft: {
        name: schedule.name,
        cron: schedule.cron,
        checkItems: schedule.checkItems,
        scope: schedule.scope,
      },
    })
    setCronMode(CRON_PRESETS.some((preset) => preset.cron === schedule.cron) ? 'preset' : 'custom')
    setFormError(null)
    setMessage(null)
    setMenuFor(null)
  }

  const submit = (event: FormEvent) => {
    event.preventDefault()
    if (!editing) return
    const draft = editing.draft
    if (!draft.name.trim()) {
      setFormError('请输入任务名称')
      return
    }
    const cronError = validateCron(draft.cron)
    if (cronError) {
      setFormError(cronError)
      return
    }
    if (draft.checkItems.length === 0) {
      setFormError('至少选择一个检查项')
      return
    }
    const payload: ScheduleCreateRequest = {
      name: draft.name.trim(),
      cron: draft.cron.trim(),
      checkItems: draft.checkItems,
      scope: draft.scope,
    }
    const onError = (error: unknown) => {
      setFormError(error instanceof Error ? error.message : '保存失败')
    }
    if (editing.id) {
      update.mutate(
        { id: editing.id, patch: payload },
        {
          onSuccess: () => {
            setEditing(null)
            setMessage('任务已保存')
          },
          onError,
        },
      )
      return
    }
    create.mutate(payload, {
      onSuccess: () => {
        setEditing(null)
        setMessage('已创建定时任务')
      },
      onError,
    })
  }


  const toggle = (schedule: ScheduleEntry) => {
    update.mutate(
      { id: schedule.id, patch: { enabled: !schedule.enabled } },
      {
        onSuccess: () => setMessage(schedule.enabled ? '已停用定时任务' : '已启用定时任务'),
        onError: (error) => setMessage(error instanceof Error ? error.message : '切换失败'),
      },
    )
  }

  const runOnce = (schedule: ScheduleEntry) => {
    setMenuFor(null)
    // 与节点页共用同一个 checks 能力边界：能力未就绪时「立即执行」不建任务。
    if (!checksReady) {
      setMessage(CHECKS_UNAVAILABLE_HINT)
      return
    }
    runNow.mutate(schedule.id, {
      onSuccess: (data) => setMessage(`已发起检查：${data.runId}`),
      onError: (error) => setMessage(error instanceof Error ? error.message : '立即执行失败'),
    })
  }

  const drop = (schedule: ScheduleEntry) => {
    setMenuFor(null)
    remove.mutate(schedule.id, {
      onSuccess: () => setMessage('已删除定时任务'),
      onError: (error) => setMessage(error instanceof Error ? error.message : '删除失败'),
    })
  }

  const openSyncEdit = (subscription: Subscription) => {
    setEditSub(subscription)
    setMessage(null)
  }

  const openSyncCreate = () => {
    const candidate = subscriptions.find((item) => !item.updateCron) ?? subscriptions[0]
    if (!candidate) {
      setMessage('先在订阅管理导入订阅，再为它设置同步规则')
      return
    }
    setEditSub(candidate)
    setMessage(null)
  }

  const manualPull = (subscription: Subscription) => {
    refreshSubscription.mutate(subscription.id, {
      onSuccess: (result) => {
        // 刷新成功 ≠ 一切正常：结构化 autoCheck 说「联动检查没起来」时，
        // 必须原样给出原因与下一步，绝不能退回「已拉取」的成功态。
        const auto = result.autoCheck
        if (auto && !auto.started) {
          setMessage(
            `联动检查未发起：${auto.message ?? '原因未说明'}` +
              (auto.advice ? `（下一步：${auto.advice}）` : ''),
          )
          return
        }
        setMessage(
          `已拉取「${result.subscription.name}」：${describeSourceAccounting(result)}` +
            (result.removed > 0 ? `，下线 ${result.removed} 个节点` : ''),
        )
      },
      onError: (error) => setMessage(error instanceof Error ? error.message : '拉取失败'),
    })
  }

  // 椭圆菜单打开时聚焦第一项，键盘导航与焦点管理
  useEffect(() => {
    if (!menuFor) return

    const menuList = menuListRefs.current.get(menuFor)
    if (!menuList) return
    const triggerWrapper = menuTriggerRefs.current.get(menuFor)

    // 聚焦第一个可用项
    const items = getMenuItems(menuList)
    const firstItem = items[0]
    if (firstItem) {
      firstItem.focus()
    }

    const onKeyDown = (event: KeyboardEvent) => {
      // Escape: 关闭菜单并立即恢复焦点到触发按钮
      if (event.key === 'Escape') {
        event.preventDefault()
        event.stopPropagation()
        setMenuFor(null)
        setTimeout(() => {
          const triggerButton = triggerWrapper?.querySelector('button')
          if (triggerButton && document.body.contains(triggerButton)) {
            triggerButton.focus()
          }
        }, 0)
        return
      }

      // Tab/Shift+Tab: 关闭菜单，移动焦点到 trigger 的前/后控件
      if (event.key === 'Tab') {
        event.preventDefault()
        event.stopPropagation()
        const direction = event.shiftKey ? -1 : 1
        setMenuFor(null)
        setTimeout(() => {
          const triggerButton = triggerWrapper?.querySelector('button')
          if (triggerButton && document.body.contains(triggerButton)) {
            // 尝试移动到相邻控件，失败则回到 trigger
            if (!moveFocusRelative(triggerButton, direction)) {
              triggerButton.focus()
            }
          }
        }, 0)
        return
      }

      // 方向键、Home/End 导航
      if (handleMenuKeyboard(event, menuList)) {
        event.preventDefault()
        event.stopPropagation()
      }
    }

    const onPointerDown = (event: MouseEvent) => {
      if (menuList && !menuList.contains(event.target as Node)) {
        // 点击菜单外关闭（但允许点击触发按钮切换）
        if (triggerWrapper && triggerWrapper.contains(event.target as Node)) {
          return
        }
        // 点击菜单外，不恢复焦点（尊重点击目标）
        setMenuFor(null)
      }
    }

    window.addEventListener('keydown', onKeyDown)
    window.addEventListener('mousedown', onPointerDown)

    return () => {
      window.removeEventListener('keydown', onKeyDown)
      window.removeEventListener('mousedown', onPointerDown)
    }
  }, [menuFor])

  if (!enabled) {
    return (
      <Card title="定时任务">
        <EmptyState
          compact
          title="引擎尚未就绪"
          description="定时任务需要本地引擎与数据库；引擎就绪后这里会显示真实队列。"
        />
      </Card>
    )
  }

  const queueOptions = [
    { value: 'checks', label: `检查任务调度 ${items.length}` },
    { value: 'subscriptions', label: `订阅更新调度 ${subscriptions.length}` },
  ]

  return (
    <div className="app-stack">
      <Card
        title="定时任务"
        meta={`系统时区 ${scheduler?.timezone ?? '—'}`}
        actions={
          <div className="app-row">
            <Button size="sm" variant="ghost" onClick={openSyncCreate}>
              新建同步规则
            </Button>
            <Button size="sm" variant="primary" onClick={openCreate}>
              新建定时检查
            </Button>
          </div>
        }
      >
        <SegmentedControl
          ariaLabel="调度队列"
          variant="tabs"
          options={queueOptions}
          value={queueTab}
          onChange={(value) => switchQueue(value as 'checks' | 'subscriptions')}
        />
        <div className="app-facts">
          <dt>调度器</dt>
          <dd>
            {scheduler?.running ? (
              <StatusBadge status="ok" label="守护循环活跃" size="sm" />
            ) : (
              <StatusBadge status="skipped" label="未启动" size="sm" />
            )}
          </dd>
          <dt>检查队列</dt>
          <dd className="mono">
            {scheduler?.enabled ?? 0} 个启用 · {scheduler?.queued ?? 0} 个排队
          </dd>
          <dt>订阅队列</dt>
          <dd className="mono">
            {scheduler?.subscriptionEnabled ?? 0} 个自动更新 · 下次{' '}
            {formatTime(scheduler?.subscriptionNextRunAt)}
          </dd>
          <dt>下次运行</dt>
          <dd className="mono">{formatTime(scheduler?.nextRunAt)}</dd>
        </div>

        {message && (
          <p className="app-note-inline" data-testid="schedule-refresh-note">
            {message}
          </p>
        )}

        {editing && (
          <form className="app-form-grid" aria-label={editing.id ? '编辑定时任务' : '新建定时任务'} onSubmit={submit}>
            <span className="app-form-label">任务名称</span>
            <span className="app-form-value">
              <input
                className="app-input"
                value={editing.draft.name}
                aria-label="任务名称"
                placeholder="例如：每日体检"
                onChange={(event) =>
                  setEditing({ ...editing, draft: { ...editing.draft, name: event.target.value } })
                }
              />
            </span>

            <span className="app-form-label">执行频率</span>
            <span className="app-form-value">
              <select
                className="app-input"
                aria-label="执行频率"
                value={cronMode === 'preset' ? editing.draft.cron : 'custom'}
                onChange={(event) => {
                  if (event.target.value === 'custom') {
                    setCronMode('custom')
                    return
                  }
                  setCronMode('preset')
                  setEditing({ ...editing, draft: { ...editing.draft, cron: event.target.value } })
                }}
              >
                {CRON_PRESETS.map((preset) => (
                  <option key={preset.cron} value={preset.cron}>
                    {preset.label}
                  </option>
                ))}
                <option value="custom">自定义 Cron</option>
              </select>
              {cronMode === 'custom' && (
                <input
                  className="app-input mono"
                  aria-label="Cron 表达式"
                  placeholder="0 9 * * *"
                  value={editing.draft.cron}
                  onChange={(event) =>
                    setEditing({ ...editing, draft: { ...editing.draft, cron: event.target.value } })
                  }
                />
              )}
              <span className="app-muted mono">
                {editing.draft.cron} · {describeCron(editing.draft.cron)}
              </span>
            </span>

            <span className="app-form-label">检查项</span>
            <span className="app-form-value">
              {ALL_ITEMS.map((item) => (
                <label key={item} className="app-check">
                  <input
                    type="checkbox"
                    checked={editing.draft.checkItems.includes(item)}
                    aria-label={CHECK_ITEM_LABELS[item]}
                    onChange={(event) => {
                      const next = event.target.checked
                        ? [...editing.draft.checkItems, item]
                        : editing.draft.checkItems.filter((value) => value !== item)
                      setEditing({ ...editing, draft: { ...editing.draft, checkItems: next } })
                    }}
                  />
                  {CHECK_ITEM_LABELS[item]}
                </label>
              ))}
            </span>

            <span className="app-form-label">检查范围</span>
            <span className="app-form-value">
              <select
                className="app-input"
                aria-label="检查范围"
                value={editing.draft.scope}
                onChange={(event) =>
                  setEditing({
                    ...editing,
                    draft: { ...editing.draft, scope: event.target.value as ScheduleScope },
                  })
                }
              >
                <option value="all">全部节点</option>
                <option value="ai-available">仅 AI 可用节点</option>
              </select>
            </span>

            {formError && <p className="app-note-inline app-note-inline--danger">{formError}</p>}

            <span className="app-form-label" />
            <span className="app-form-value">
              <div className="app-row">
                <Button type="submit" size="sm" variant="primary" loading={create.isPending || update.isPending}>
                  {editing.id ? '保存' : '创建'}
                </Button>
                <Button size="sm" variant="ghost" onClick={() => setEditing(null)}>
                  取消
                </Button>
              </div>
            </span>
          </form>
        )}

        {query.isLoading && <p className="app-muted">正在读取定时任务…</p>}
        {query.isError && (
          <p className="app-note-inline app-note-inline--danger">
            读取定时任务失败：{query.error instanceof Error ? query.error.message : '未知错误'}
          </p>
        )}

        <div ref={checksRef}>
          <h4>健康巡检定时队列</h4>
          {/* 降级只读态：原因写在队列上方，别让用户对着一排禁用按钮猜。 */}
          {!checksReady && (
            <p className="app-note-inline" data-testid="schedule-checks-gate" role="status">
              {CHECKS_UNAVAILABLE_NOTICE}
            </p>
          )}
          {!query.isLoading && !query.isError && items.length === 0 && (
            <EmptyState
              compact
              title="还没有定时任务"
              description="新建一条定时检查后，这里会按 Cron 显示真实的下次运行时间与上次结果。"
            />
          )}
          {items.length > 0 && (
            <ul className="app-schedule-list" aria-label="检查任务调度列表">
              {items.map((schedule, index) => (
                <li className="app-schedule-row" key={schedule.id}>
                  <div className="app-schedule-row__main">
                    <span className="app-schedule-row__name">
                      {schedule.name}
                      <span className="app-tag">#{String(index + 1).padStart(2, '0')}</span>
                    </span>
                    <span className="app-schedule-row__meta mono">
                      {schedule.cron} · {describeCron(schedule.cron)} ·{' '}
                      {schedule.scope === 'all' ? '全部节点' : '仅 AI 可用节点'} · 覆盖{' '}
                      {schedule.coverage ?? '—'}
                    </span>
                    <span className="app-schedule-row__meta">
                      {schedule.checkItems.map((item) => CHECK_ITEM_LABELS[item]).join(' / ')}
                      {!schedule.checkItems.includes('speed') && <span className="app-tag">免测速</span>}
                    </span>
                    <span className="app-schedule-row__meta">
                      下次：{formatTime(schedule.nextRunAt)} · {describeNextRun(schedule, now)}
                    </span>
                    {schedule.lastStatus && (
                      <span className="app-schedule-row__meta">
                        上次：{schedule.lastStatus}
                        {schedule.lastRunId ? ` · ${schedule.lastRunId}` : ''}
                        {schedule.misfireMerged > 0 ? ` · 已合并 ${schedule.misfireMerged} 次错过的触发` : ''}
                        {schedule.lastError ? ` · ${schedule.lastError}` : ''}
                      </span>
                    )}
                  </div>
                  <div className="app-schedule-row__actions">
                    <label className="app-check">
                      <input
                        type="checkbox"
                        checked={schedule.enabled}
                        aria-label={`启用 ${schedule.name}`}
                        onChange={() => toggle(schedule)}
                      />
                      启用
                    </label>
                    <Button
                      size="sm"
                      variant="ghost"
                      onClick={() => runOnce(schedule)}
                      loading={runNow.isPending}
                      disabled={!checksReady}
                      title={checksReady ? '立即执行一次检查' : CHECKS_UNAVAILABLE_HINT}
                    >
                      立即执行
                    </Button>
                    <div
                      className="app-schedule-menu"
                      ref={(el: HTMLDivElement | null) => {
                        if (el) menuTriggerRefs.current.set(schedule.id, el)
                        else menuTriggerRefs.current.delete(schedule.id)
                      }}
                    >
                      <Button
                        size="sm"
                        variant="ghost"
                        aria-label={`更多操作 ${schedule.name}`}
                        aria-expanded={menuFor === schedule.id}
                      aria-haspopup="menu"
                        onClick={() => setMenuFor(menuFor === schedule.id ? null : schedule.id)}
                      >
                        ⋯
                      </Button>
                      {menuFor === schedule.id && (
                      <div
                        className="app-schedule-menu__list"
                        role="menu"
                        aria-label={`${schedule.name} 操作菜单`}
                        ref={(el) => {
                          if (el) menuListRefs.current.set(schedule.id, el)
                          else menuListRefs.current.delete(schedule.id)
                        }}
                      >
                          <button
                            type="button"
                            role="menuitem"
                            disabled={!checksReady}
                            title={checksReady ? undefined : CHECKS_UNAVAILABLE_HINT}
                            onClick={() => runOnce(schedule)}
                          >
                            立即执行
                          </button>
                          <button type="button" role="menuitem" onClick={() => openEdit(schedule)}>
                            编辑任务
                          </button>
                          <hr />
                          <button
                            type="button"
                            role="menuitem"
                            className="app-schedule-menu__danger"
                            onClick={() => drop(schedule)}
                          >
                            删除任务
                          </button>
                        </div>
                      )}
                    </div>
                  </div>
                </li>
              ))}
            </ul>
          )}
        </div>

        <div ref={subsRef}>
          <h4>订阅自动更新调度</h4>
          {subscriptions.length === 0 ? (
            <EmptyState
              compact
              title="还没有订阅"
              description="订阅更新调度与「订阅管理」共用同一份配置：先在订阅管理导入，再回来设置更新频率。"
            />
          ) : (
            <ul className="app-schedule-list" aria-label="订阅更新调度列表">
              {subscriptions.map((subscription) => {
                const running = subscription.enabled && Boolean(subscription.updateCron)
                return (
                  <li className="app-schedule-row" key={subscription.id}>
                    <div className="app-schedule-row__main">
                      <span className="app-schedule-row__name">
                        {subscription.name}
                        <StatusBadge
                          status={running ? 'ok' : 'skipped'}
                          label={running ? '运行中' : '已暂停'}
                          size="sm"
                        />
                      </span>
                      <span className="app-schedule-row__meta mono">
                        {subscription.updateCron
                          ? `${subscription.updateCron} · ${describeCron(subscription.updateCron)}`
                          : '仅手动更新'}{' '}
                        · 下次 {subscription.updateCron ? formatTime(subscription.nextUpdateAt) : '—'}
                      </span>
                      <span className="app-schedule-row__meta">
                        关联体检 {subscription.autoCheck ? '是' : '否'} · {subscription.nodeCount} 节点
                      </span>
                    </div>
                    <div className="app-schedule-row__actions">
                      <Button
                        size="sm"
                        variant="ghost"
                        loading={refreshSubscription.isPending}
                        onClick={() => manualPull(subscription)}
                      >
                        手动拉取
                      </Button>
                      <Button size="sm" variant="ghost" onClick={() => openSyncEdit(subscription)}>
                        编辑
                      </Button>
                    </div>
                  </li>
                )
              })}
            </ul>
          )}
        </div>

        <section className="app-note-inline" aria-label="互斥与合并说明">
          <h4>单队列互斥与休眠合并机制</h4>
          <p>
            所有定时任务与手动检查共用全局串行队列，运行中的触发自动排队；休眠错过的多次触发唤醒后合并为一次执行，
            绝不重复轰炸外部探测端点。订阅更新与检查任务共用同一份调度配置，两边同步生效。
          </p>
          <ul className="app-schedule-status-lines">
            <li>调度器防重放守护: {scheduler?.running ? '正常' : '待命'}</li>
            <li>休眠恢复合并策略: MisfireGraceTime = {scheduler?.misfireGraceSeconds ?? 3600}s</li>
          </ul>
        </section>
        <SubscriptionEditDialog
          open={Boolean(editSub)}
          item={editSub}
          onClose={() => setEditSub(null)}
          onSaved={(text) => setMessage(text)}
        />
      </Card>
    </div>
  )
}
