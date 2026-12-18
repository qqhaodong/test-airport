import { useEffect, useMemo, useState } from 'react'
import { useNavigate, useParams, Navigate } from 'react-router-dom'
import { Button, Card, PageHeader, SegmentedControl, StatusBadge } from '@ipcheck/ui'
import { DEFAULT_THRESHOLDS } from '@ipcheck/contracts'
import type { AppSettings, RecommendationThresholds } from '@ipcheck/contracts'
import { useEngine } from '../api/engine-context'
import { useSaveThresholds } from '../api/m4'
import {
  useClearProfiles,
  useRestoreBackup,
  useSaveBackup,
  useSaveSettings,
  useSettings,
} from '../api/m5'
import { SubscriptionsPanel } from '../components/subscriptions-panel'
import { SchedulePanel } from '../components/schedule-panel'
import {
  CachePanel,
  EndpointsPanel,
  RunPanel,
  SaveBar,
  ScoringPanel,
  SecurityPanel,
  weightsAreValid,
} from '../components/settings-panels'
import type { PanelContext } from '../components/settings-panels'
import { useConfirmDialog } from '../components/confirm-dialog'
import {
  SETTINGS_DEFAULT_TAB,
  SETTINGS_TABS,
  isSettingsTab,
} from '../app/nav'
import {
  dismissGuidePrompt,
  onGuideChange,
  readGuideState,
  requestGuideOpen,
  restoreGuideAutoPrompt,
} from '../lib/guide'

/** 五个表单式 Tab 各自对应的设置分组；订阅管理与定时任务是独立子页面。 */
const TAB_GROUP = {
  runtime: 'run',
  endpoints: 'endpoints',
  scoring: 'scoring',
  cache: 'data',
  security: 'security',
} as const

type FormTab = keyof typeof TAB_GROUP

/** 保存后的提示文案，照 PRD 5.1.7「后置条件」的口径。 */
const TAB_SAVED: Record<FormTab, string> = {
  runtime: '运行参数已保存',
  endpoints: '检查端点已保存',
  scoring: '评分配置已保存',
  cache: '缓存与数据已保存',
  security: '安全设置已保存',
}

/** 需要重启引擎才完全生效的字段，翻成人话；未知字段原样露出，不藏。 */
const FIELD_LABELS: Record<string, string> = {
  'run.mihomoPath': 'mihomo 路径',
  'run.testPort': '测试实例端口',
  'run.listenPortStart': '监听端口起始',
  'run.nodeConcurrency': '节点并发',
  'run.connectTimeout': '连接超时',
  'run.requestTimeout': '请求超时',
  'data.ipCacheDays': 'IP 画像缓存有效期',
  'data.torListHours': 'Tor 名单更新周期',
  'security.lanAccess': '局域网访问',
}

function labelFields(keys: string[]): string {
  return keys.map((key) => FIELD_LABELS[key] ?? key).join('、')
}

/** 每个设置分组各自的改动量：只记「改过什么」，服务端整份变了也不会被冲掉。 */
type GroupEdits = Partial<{ [K in keyof AppSettings]: Partial<AppSettings[K]> }>

export function SettingsPage() {
  const { tab } = useParams<{ tab: string }>()
  const navigate = useNavigate()
  const { config, meta, status, error, refresh, hasCapability } = useEngine()

  const ready = status === 'ready'
  const settingsQuery = useSettings(ready)
  const saveSettings = useSaveSettings()
  const saveThresholds = useSaveThresholds()
  const saveBackup = useSaveBackup()
  const restore = useRestoreBackup()
  const clearProfiles = useClearProfiles()

  const [edits, setEdits] = useState<GroupEdits>({})
  const [thresholdEdit, setThresholdEdit] = useState<RecommendationThresholds | null>(null)
  const [message, setMessage] = useState<string | null>(null)
  const [lanConfirm, setLanConfirm] = useState(false)
  const [restoreMessage, setRestoreMessage] = useState<string | null>(null)
  const [clearMessage, setClearMessage] = useState<string | null>(null)
  const [guideState, setGuideState] = useState(() => readGuideState())
  const { confirm: confirmRestore, dialog: restoreDialog } = useConfirmDialog()

  useEffect(() => onGuideChange(setGuideState), [])

  const data = settingsQuery.data
  const serverSettings = data?.settings

  const activeTab: string = tab ?? SETTINGS_DEFAULT_TAB
  const formTab = (activeTab in TAB_GROUP ? activeTab : null) as FormTab | null
  const thresholds = meta?.thresholds ?? DEFAULT_THRESHOLDS
  const currentThresholds = thresholdEdit ?? thresholds
  const canReveal = Boolean(window.ipcheck)

  /**
   * 草稿 = 服务端基线 + 本地改动，**在渲染里算出来**而不是用 effect 同步。
   *
   * 用 effect 把服务端值灌进本地 state 会变成「两次渲染 + 覆盖用户正在输入的值」，
   * 这条路径在保存成功、后台重取、恢复备份三种时机都会触发；改成派生之后，
   * 服务端更新只会换基线，用户改过的字段仍然叠在上面。
   */
  const draft = useMemo<AppSettings | null>(() => {
    if (!serverSettings) return null
    return {
      run: { ...serverSettings.run, ...edits.run },
      endpoints: { ...serverSettings.endpoints, ...edits.endpoints },
      scoring: { ...serverSettings.scoring, ...edits.scoring },
      data: { ...serverSettings.data, ...edits.data },
      security: { ...serverSettings.security, ...edits.security },
    }
  }, [serverSettings, edits])

  const revealLogs = () => {
    if (window.ipcheck && config) {
      void window.ipcheck.revealPath(config.logsDir)
    }
  }

  const patch = <K extends keyof AppSettings>(group: K, value: Partial<AppSettings[K]>) => {
    setEdits((previous) => ({
      ...previous,
      [group]: { ...previous[group], ...value },
    }))
    setMessage(null)
  }

  const patchContext: PanelContext | null = draft
    ? { draft, patch, disabled: !ready || saveSettings.isPending || saveThresholds.isPending }
    : null

  const touched = (group: keyof AppSettings): boolean =>
    Object.keys(edits[group] ?? {}).length > 0

  const dirty =
    formTab === 'scoring'
      ? touched('scoring') || thresholdEdit !== null
      : formTab
        ? touched(TAB_GROUP[formTab])
        : false

  // 路由守卫放在**所有 hook 之后**：早退会让「非法 Tab」与「合法 Tab」两次渲染的
  // hook 数量不同，React 会直接报 Rendered more hooks than during the previous render。
  if (!isSettingsTab(tab)) {
    return <Navigate to={`/settings/${SETTINGS_DEFAULT_TAB}`} replace />
  }

  const resetDraft = () => {
    if (!formTab) return
    // INT-05 修复：重置只清空当前表单组的改动，不影响其他页草稿
    if (formTab === 'scoring') {
      setEdits((prev) => {
        const next = { ...prev }
        delete next.scoring
        return next
      })
      setThresholdEdit(null)
    } else {
      const group = TAB_GROUP[formTab]
      setEdits((prev) => {
        const next = { ...prev }
        delete next[group]
        return next
      })
    }
    setMessage(null)
  }

  const submit = async () => {
    if (!draft || !formTab || !serverSettings) return
    setMessage(null)

    // INT-05 修复：只提交当前组，用服务端基线合入
    const group = formTab === 'scoring' ? 'scoring' : TAB_GROUP[formTab]
    const payload: AppSettings = { ...serverSettings, [group]: draft[group] }

    try {
      if (formTab === 'scoring') {
        if (!weightsAreValid(payload)) {
          setMessage('权重合计需为 100，保存被拦住')
          return
        }
        // INT-06 修复：分步保存，记录阈值保存状态
        let thresholdSaved = false
        if (thresholdEdit) {
          try {
            await saveThresholds.mutateAsync(thresholdEdit)
            thresholdSaved = true
            setThresholdEdit(null)
          } catch (thresholdError) {
            // 阈值失败，终止后续保存并明确反馈
            setMessage(
              thresholdError instanceof Error
                ? `评分门槛保存失败：${thresholdError.message}`
                : '评分门槛保存失败'
            )
            return
          }
        }

        // 阈值成功（或无需保存），继续保存设置
        try {
          await saveSettings.mutateAsync(payload)
          setEdits((prev) => {
            const next = { ...prev }
            delete next.scoring
            return next
          })
          setMessage('评分配置已保存')
        } catch (settingsError) {
          setMessage(
            thresholdSaved
              ? `评分门槛已保存，但权重保存失败：${settingsError instanceof Error ? settingsError.message : '未知错误'}`
              : `权重保存失败：${settingsError instanceof Error ? settingsError.message : '未知错误'}`
          )
        }
      } else {
        await saveSettings.mutateAsync(payload)
        // 保存成功：只清空当前组的本地改动
        setEdits((prev) => {
          const next = { ...prev }
          delete next[group]
          return next
        })
        setMessage(TAB_SAVED[formTab])
      }
    } catch (submitError) {
      setMessage(submitError instanceof Error ? submitError.message : '保存失败')
    }
  }

  const onRestoreFile = async (file: File) => {
    if (restore.isPending) return

    setRestoreMessage(null)

    // INT-06 修复：前置检查文件大小
    const maxSize = 16 * 1024 * 1024
    if (file.size > maxSize) {
      setRestoreMessage(`备份文件过大（${(file.size / 1024 / 1024).toFixed(1)} MB），不能超过 16 MB`)
      return
    }

    if (file.size === 0) {
      setRestoreMessage('备份文件为空，无法恢复')
      return
    }

    let text: string
    try {
      text = await file.text()
    } catch (readError) {
      setRestoreMessage(readError instanceof Error ? readError.message : '读取文件失败')
      return
    }

    let payload: unknown
    try {
      payload = JSON.parse(text)
    } catch (parseError) {
      setRestoreMessage(
        parseError instanceof Error
          ? `备份文件格式错误：${parseError.message}`
          : '备份文件不是有效的 JSON'
      )
      return
    }

    // 解析备份内容以显示影响范围
    const backup = payload as {
      settings?: { security?: { lanAccess?: boolean } }
      schedules?: unknown[]
    }

    const schedulesCount = Array.isArray(backup.schedules) ? backup.schedules.length : 0
    const currentLAN = serverSettings?.security.lanAccess ?? false
    const backupLAN = backup.settings?.security?.lanAccess ?? false
    const lanWillChange = currentLAN !== backupLAN

    const formatBytes = (value: number): string => {
      if (!Number.isFinite(value) || value <= 0) return '0 B'
      if (value < 1024) return `${value} B`
      if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KB`
      return `${(value / 1024 / 1024).toFixed(1)} MB`
    }

    const confirmed = await confirmRestore({
      title: '恢复备份？',
      description: (
        <>
          <p className="app-muted">
            文件：<span className="mono">{file.name}</span>（{formatBytes(file.size)}）
          </p>
          <p className="app-muted">
            <strong>将覆盖：</strong>
          </p>
          <ul className="app-muted" style={{ marginLeft: '1.5rem', marginTop: '0.5rem' }}>
            <li>当前所有设置（运行参数、端点、评分、缓存、安全）</li>
            <li>评分门槛配置</li>
            <li>定时任务（{schedulesCount} 条）</li>
            {lanWillChange && (
              <li>
                <strong>局域网访问将{backupLAN ? '开启' : '关闭'}</strong>
              </li>
            )}
          </ul>
        </>
      ),
      confirmLabel: '恢复',
      cancelLabel: '取消',
      testId: 'restore-confirm',
    })

    if (!confirmed) return

    try {
      const result = await restore.mutateAsync(payload)
      setEdits({})
      setThresholdEdit(null)

      const lanStatus = result.settings?.security
      const lanWarning = lanStatus?.lanApplyError
        ? `；局域网访问切换失败：${lanStatus.lanApplyError}`
        : ''

      setRestoreMessage(
        `已恢复 ${file.name}：设置${result.result.settingsApplied ? '已应用' : '未变更'}，` +
          `定时任务还原 ${result.result.schedulesRestored} 条（替换 ${result.result.schedulesReplaced} 条）${lanWarning}。` +
          `恢复只覆盖设置、门槛与定时任务；检查端点的 query 已被移除，需要时请重新配置。`,
      )
    } catch (restoreError) {
      setRestoreMessage(restoreError instanceof Error ? restoreError.message : '恢复失败')
    }
  }

  const onClearProfiles = async () => {
    setClearMessage(null)
    try {
      const result = await clearProfiles.mutateAsync()
      setClearMessage(`已清理 ${result.deleted} 条 IP 画像缓存；下次检查会重新请求接口`)
    } catch (error) {
      setClearMessage(error instanceof Error ? error.message : '清理失败')
    }
  }

  const onReopenGuide = () => {
    requestGuideOpen()
    setMessage('已打开首检引导')
  }

  const onToggleGuideDismiss = () => {
    // 表35：不再提示 = dismissed；恢复自动提示 = 切回未完成态，
    // GuideHost 会收到 change 事件并**立即自动弹出遮罩**，不是只改状态文字。
    if (guideState === 'dismissed') {
      restoreGuideAutoPrompt()
      setMessage('已恢复自动提示，首检引导已自动打开')
    } else {
      dismissGuidePrompt()
      setMessage('已关闭自动提示')
    }
    setGuideState(readGuideState())
  }

  const onBackup = async () => {
    setRestoreMessage(null)
    try {
      await saveBackup.mutateAsync()
    } catch (backupError) {
      setRestoreMessage(backupError instanceof Error ? backupError.message : '备份失败')
    }
  }

  const tabOptions = SETTINGS_TABS.map((item) => ({
    value: item.key,
    label: (
      <>
        <item.icon size={14} />
        {item.label}
      </>
    ),
  }))

  const schedulerBadge = (() => {
    if (!hasCapability('scheduler')) return { status: 'skipped' as const, label: '调度器未启用' }
    // scheduler.running 的真实语义是「调度守护循环在跑」（循环体活跃），不是
    // 「正在执行节点检查」——检查任务页没有活动任务时，旧文案会误导用户
    // （final-ui-backdrop-and-scheduler-label ②）。是否真有检查在跑要看
    // runs 队列状态，不在这里混用两个状态源。
    if (data?.scheduler.running) return { status: 'ok' as const, label: '守护循环活跃' }
    if ((data?.scheduler.enabled ?? 0) > 0) return { status: 'ok' as const, label: '守护循环待运行' }
    return { status: 'ok' as const, label: '守护循环待命' }
  })()

  const lanError =
    formTab === 'security' && message && /局域网/.test(message) ? message : null
  const pendingKeys = data?.pendingRestart ?? []
  const pendingGroup = formTab && formTab !== 'scoring' ? TAB_GROUP[formTab] : null
  const relevantPending = pendingGroup
    ? pendingKeys.filter((key) => key.startsWith(`${pendingGroup}.`))
    : []

  return (
    <>
      <div className="app-page app-page--t15-text">
      <PageHeader
        title="设置"
        actions={
          <div className="app-row">
            <StatusBadge status={schedulerBadge.status} label={schedulerBadge.label} size="sm" />
            <Button size="sm" onClick={revealLogs} disabled={!canReveal}>
              打开日志目录
            </Button>
          </div>
        }
      />

      <SegmentedControl
        className="app-settings-tabs"
        ariaLabel="设置分页"
        variant="tabs"
        options={tabOptions}
        value={activeTab}
        onChange={(value) => {
          setMessage(null)
          setLanConfirm(false)
          navigate(`/settings/${value}`)
        }}
      />

      {activeTab === 'subscriptions' && <SubscriptionsPanel />}

      {activeTab === 'schedule' && (
        <SchedulePanel enabled={hasCapability('scheduler')} checksReady={hasCapability('checks')} />
      )}

      {formTab && !patchContext && (
        <Card title="设置" meta="引擎未就绪时表单只读">
          <p className="app-muted">
            {settingsQuery.isLoading
              ? '正在读取引擎设置…'
              : (error ?? '引擎未就绪，暂时读不到设置；订阅与历史仍可浏览。')}
          </p>
          <div className="app-row">
            <Button size="sm" onClick={refresh}>
              重新连接
            </Button>
          </div>
        </Card>
      )}

      {formTab === 'runtime' && patchContext && (
        <Card title="运行参数" meta="下一次任务开始时生效">
          <RunPanel
            ctx={patchContext}
            runtime={{
              dataDir: meta?.runtime.dataDir ?? '',
              logsDir: config?.logsDir ?? '',
              engineMode: config?.engineMode ?? 'managed',
              version: meta?.version ?? '',
            }}
            onRestoreDefaults={() => {
              if (!data) return
              patch('run', { mihomoPath: data.defaults.run.mihomoPath })
              setMessage('已恢复默认路径')
            }}
          />
          {relevantPending.length > 0 && (
            <p className="app-note-inline app-note-inline--warn">
              已保存但需要重启引擎才完全生效：{labelFields(relevantPending)}
            </p>
          )}
          <SaveBar
            dirty={dirty}
            pending={saveSettings.isPending}
            disabled={!ready}
            message={message}
            onSave={() => void submit()}
            onReset={resetDraft}
          />
        </Card>
      )}

      {formTab === 'endpoints' && patchContext && (
        <Card title="检查端点" meta="判定列为引擎只读口径">
          <EndpointsPanel
            ctx={patchContext}
            onRestoreDefaults={() => {
              if (!data) return
              patch('endpoints', data.defaults.endpoints)
              setMessage('已恢复默认')
            }}
          />
          <SaveBar
            dirty={dirty}
            pending={saveSettings.isPending}
            disabled={!ready}
            message={message}
            onSave={() => void submit()}
            onReset={resetDraft}
          />
        </Card>
      )}

      {formTab === 'scoring' && patchContext && (
        <Card title="评分与推荐" meta="权重合计须为 100">
          <ScoringPanel
            ctx={patchContext}
            thresholds={currentThresholds}
            onThresholdsChange={(value) => {
              setThresholdEdit(value)
              setMessage(null)
            }}
          />
          <SaveBar
            dirty={dirty}
            pending={saveSettings.isPending || saveThresholds.isPending}
            disabled={!ready || !weightsAreValid(patchContext.draft)}
            disabledReason={weightsAreValid(patchContext.draft) ? undefined : '权重合计需为 100'}
            message={message}
            onSave={() => void submit()}
            onReset={resetDraft}
          />
        </Card>
      )}

      {formTab === 'cache' && patchContext && (
        <Card
          title="缓存与数据"
          subtitle="所有数据保存在本机；备份默认不含导出目录与真实凭据"
          actions={<span className="app-tag">SQLite 已启用</span>}
        >
          <CachePanel
            ctx={patchContext}
            stats={data?.stats ?? null}
            backupResult={saveBackup.data ?? null}
            backupPending={saveBackup.isPending}
            restoreMessage={restoreMessage}
            restorePending={restore.isPending}
            guideState={guideState}
            clearPending={clearProfiles.isPending}
            clearMessage={clearMessage}
            onBackup={() => void onBackup()}
            onRestoreFile={(file) => void onRestoreFile(file)}
            onRevealBackup={(target) => {
              if (window.ipcheck) void window.ipcheck.revealPath(target)
            }}
            onReopenGuide={onReopenGuide}
            onToggleGuideDismiss={onToggleGuideDismiss}
            onClearProfiles={() => void onClearProfiles()}
          />
          {relevantPending.length > 0 && (
            <p className="app-note-inline app-note-inline--warn">
              已保存但尚未被引擎消费：{labelFields(relevantPending)}
            </p>
          )}
          <SaveBar
            dirty={dirty}
            pending={saveSettings.isPending}
            disabled={!ready}
            message={message}
            onSave={() => void submit()}
            onReset={resetDraft}
          />
        </Card>
      )}

      {formTab === 'security' && patchContext && (
        <Card title="安全">
          <SecurityPanel
            ctx={patchContext}
            security={
              data?.security ?? {
                listenAddr: '127.0.0.1',
                tokenMasked: '••••',
                lanAccessApplied: false,
                tokenNote: '',
              }
            }
            lanConfirmOpen={lanConfirm}
            lanError={lanError}
            onLanToggle={(next) => {
              if (next) {
                setLanConfirm(true)
                return
              }
              patch('security', { lanAccess: false })
            }}
            onLanConfirm={() => {
              setLanConfirm(false)
              patch('security', { lanAccess: true })
            }}
            onLanCancel={() => setLanConfirm(false)}
          />
          <SaveBar
            dirty={dirty}
            pending={saveSettings.isPending}
            disabled={!ready}
            message={lanError ? null : message}
            onSave={() => void submit()}
            onReset={resetDraft}
          />
        </Card>
      )}
      </div>
      {restoreDialog}
    </>
  )
}
