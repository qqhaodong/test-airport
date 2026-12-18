import { useRef, useState } from 'react'
import { Button, StatusBadge } from '@ipcheck/ui'
import { DEFAULT_THRESHOLDS } from '@ipcheck/contracts'
import { guideStateLabel } from '../lib/guide'
import type { GuideState } from '../lib/guide'
import type {
  AppSettings,
  BackupSaveResponse,
  RecommendationThresholds,
  SettingsResponse,
  SettingsStats,
} from '@ipcheck/contracts'
import type { ReactNode } from 'react'

/**
 * 设置页五个表单式 Tab（PRD 5.1.7（3）–（7））。
 *
 * 三条约定的写法：
 * - 每个 Tab 只把**自己那组**字段交给 `patch`，保存由页面统一提交（一次 PUT 全量覆盖）；
 * - 「判定」这类引擎口径列一律只读，界面不重复实现判定逻辑；
 * - 引擎明确说「还没接消费方」的字段（`recordedOnly`）照样能存，但必须当场说清楚。
 */

export interface PanelContext {
  draft: AppSettings
  patch: <K extends keyof AppSettings>(group: K, value: Partial<AppSettings[K]>) => void
  /** 引擎未就绪 / 保存中 / 备份中时为 true，所有输入只读。 */
  disabled: boolean
}

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <span className="app-form-label">{label}</span>
      <span className="app-form-value">{children}</span>
    </>
  )
}

function NumberInput({
  value,
  onChange,
  label,
  min,
  max,
  step = 1,
  disabled,
  suffix,
}: {
  value: number
  onChange: (value: number) => void
  label: string
  min: number
  max: number
  step?: number
  disabled: boolean
  suffix?: string
}) {
  return (
    <span className="app-inline-field">
      <input
        className="app-input app-input--inline mono"
        type="number"
        aria-label={label}
        min={min}
        max={max}
        step={step}
        value={value}
        disabled={disabled}
        onChange={(event) => onChange(Number(event.target.value))}
      />
      {suffix && <span className="app-inline-field__suffix">{suffix}</span>}
    </span>
  )
}

/* ------------------------------------------------------------------ *
 * （3）运行参数
 * ------------------------------------------------------------------ */

export function RunPanel({
  ctx,
  runtime,
  onRestoreDefaults,
}: {
  ctx: PanelContext
  runtime: { dataDir: string; logsDir: string; engineMode: string; version: string }
  onRestoreDefaults?: () => void
}) {
  const run = ctx.draft.run
  const patch = (value: Partial<AppSettings['run']>) => ctx.patch('run', value)
  return (
    <>
      <div className="app-form-grid">
        <Row label="mihomo 路径">
          <div style={{ display: 'flex', flexDirection: 'column', gap: '0.5rem' }}>
            <div style={{ display: 'flex', gap: '0.5rem', alignItems: 'center' }}>
              <input
                className="app-input mono"
                aria-label="mihomo 路径"
                style={{ flex: 1 }}
                value={run.mihomoPath}
                disabled={ctx.disabled}
                onChange={(event) => patch({ mihomoPath: event.target.value })}
              />
              {onRestoreDefaults && (
                <Button size="sm" variant="ghost" onClick={onRestoreDefaults} disabled={ctx.disabled} aria-label="恢复默认 mihomo 路径">
                  恢复默认路径
                </Button>
              )}
            </div>
            <p className="app-note-inline" style={{ margin: 0 }}>
              路径存在但完整性校验失败会阻止检查；使用"恢复默认路径"清除误配。不存在的路径会按启动逻辑使用数据目录中的默认内核路径。
            </p>
          </div>
        </Row>
        <Row label="测试实例端口">
          <NumberInput
            label="测试实例端口"
            value={run.testPort}
            min={1024}
            max={65000}
            disabled={ctx.disabled}
            onChange={(value) => patch({ testPort: value })}
          />
        </Row>
        <Row label="监听端口起始">
          <NumberInput
            label="监听端口起始"
            value={run.listenPortStart}
            min={1024}
            max={65000}
            disabled={ctx.disabled}
            onChange={(value) => patch({ listenPortStart: value })}
          />
        </Row>
        <Row label="节点并发">
          <NumberInput
            label="节点并发"
            value={run.nodeConcurrency}
            min={1}
            max={32}
            disabled={ctx.disabled}
            onChange={(value) => patch({ nodeConcurrency: value })}
            suffix="1–32"
          />
        </Row>
        <Row label="连接超时（秒）">
          <NumberInput
            label="连接超时"
            value={run.connectTimeout}
            min={1}
            max={120}
            disabled={ctx.disabled}
            onChange={(value) => patch({ connectTimeout: value })}
          />
        </Row>
        <Row label="请求超时（秒）">
          <NumberInput
            label="请求超时"
            value={run.requestTimeout}
            min={1}
            max={600}
            disabled={ctx.disabled}
            onChange={(value) => patch({ requestTimeout: value })}
          />
        </Row>
      </div>
      <hr className="app-divider" />
      <dl className="app-facts">
        <dt>数据目录</dt>
        <dd className="app-code">{runtime.dataDir || '—'}</dd>
        <dt>日志目录</dt>
        <dd className="app-code">{runtime.logsDir || '—'}</dd>
        <dt>引擎模式</dt>
        <dd>{runtime.engineMode === 'external' ? '开发态外部引擎' : '壳层托管 sidecar'}</dd>
        <dt>引擎版本</dt>
        <dd className="mono">{runtime.version || '—'}</dd>
      </dl>
      <details className="app-fold">
        <summary>运行参数生效时机</summary>
        <p className="app-dev-note">
          修改运行参数会在下一次任务开始时生效，不会中断当前检查。测试实例端口、监听端口起始、
          检查端点与两项超时都在每次任务开始时重新装配，保存后下一次检查就用新值；
          内核路径与节点并发上限在引擎启动时装配，改动需要重启后完全生效（保存后本页会如实标出）。
        </p>
      </details>
    </>
  )
}

/* ------------------------------------------------------------------ *
 * （4）检查端点
 * ------------------------------------------------------------------ */

const ENDPOINT_ROWS: Array<{
  key: keyof AppSettings['endpoints']
  name: string
  /** 判定列只读：口径写在引擎里，界面只复述，不重复实现。 */
  verdict: string
}> = [
  { key: 'google', name: 'Google', verdict: 'HTTP 204' },
  { key: 'chatgpt', name: 'ChatGPT', verdict: '401 可用 · 403 区域受限' },
  { key: 'claude', name: 'Claude', verdict: '400/401 可用' },
  { key: 'gemini', name: 'Gemini', verdict: 'HTTP 200' },
  { key: 'speedTest', name: '测速', verdict: '下载 10 MB 计时' },
]

export function EndpointsPanel({
  ctx,
  onRestoreDefaults,
}: {
  ctx: PanelContext
  onRestoreDefaults: () => void
}) {
  return (
    <>
      <div className="app-stack" role="table" aria-label="检查端点">
        <div className="app-endpoint-row app-endpoint-row--head" role="row">
          <span className="app-endpoint-row__name" role="columnheader">
            服务
          </span>
          <span className="app-endpoint-row__input" role="columnheader">
            端点
          </span>
          <span className="app-endpoint-row__meta" role="columnheader">
            判定
          </span>
        </div>
        {ENDPOINT_ROWS.map((row) => (
          <div className="app-endpoint-row" role="row" key={row.key}>
            <span className="app-endpoint-row__name" role="cell">
              {row.name}
            </span>
            <span className="app-endpoint-row__input" role="cell">
              <input
                className="app-input mono"
                aria-label={`${row.name} 端点`}
                value={ctx.draft.endpoints[row.key]}
                disabled={ctx.disabled}
                onChange={(event) => ctx.patch('endpoints', { [row.key]: event.target.value })}
              />
            </span>
            <span className="app-endpoint-row__meta" role="cell">
              {row.verdict}
            </span>
          </div>
        ))}
      </div>
      <hr className="app-divider" />
      <div className="app-row">
        <Button size="sm" variant="ghost" onClick={onRestoreDefaults} disabled={ctx.disabled}>
          恢复默认
        </Button>
      </div>
      <details className="app-fold">
        <summary>端点与判定口径说明</summary>
        <p className="app-dev-note">
          「判定」列是引擎的只读口径：改端点不会改判据，只换探测目标。保存后端点在下一次检查开始时生效。
        </p>
      </details>
    </>
  )
}

/* ------------------------------------------------------------------ *
 * （5）评分与推荐：门槛（即时生效）+ 权重（合计 100）
 * ------------------------------------------------------------------ */

export function ScoringPanel({
  ctx,
  thresholds,
  onThresholdsChange,
}: {
  ctx: PanelContext
  thresholds: RecommendationThresholds
  onThresholdsChange: (value: RecommendationThresholds) => void
}) {
  const scoring = ctx.draft.scoring
  const total = scoring.aiMax + scoring.latencyMax + scoring.purityMax + scoring.speedMax
  const weightsOK = total === 100

  const thresholdField = (
    key: keyof RecommendationThresholds,
    label: string,
    min: number,
    max: number,
    step = 1,
  ) => (
    <Row label={label}>
      <NumberInput
        label={label}
        value={thresholds[key]}
        min={min}
        max={max}
        step={step}
        disabled={ctx.disabled}
        onChange={(value) => onThresholdsChange({ ...thresholds, [key]: value })}
      />
    </Row>
  )

  const weightField = (key: keyof AppSettings['scoring'], label: string) => (
    <Row label={label}>
      <NumberInput
        label={`${label}权重`}
        value={scoring[key]}
        min={0}
        max={100}
        disabled={ctx.disabled}
        onChange={(value) => ctx.patch('scoring', { [key]: value })}
      />
    </Row>
  )

  return (
    <>
      <h3 className="app-subhead">推荐门槛</h3>
      <div className="app-form-grid">
        {thresholdField('aiMinAvailable', 'AI 可用数 ≥', 0, thresholds.aiTotal)}
        {thresholdField('maxLatencyMs', '延迟 ≤（ms）', 1, 60000)}
        {thresholdField('minPurity', '纯净分 ≥', 0, 100)}
        {thresholdField('minSpeedMbps', '速度 ≥（Mbps）', 0, 10000, 0.5)}
      </div>
      <p className="app-muted app-note-inline">
        门槛即时生效：节点推荐、节点表的「通过门槛」标记、配置导出的「全部通过门槛」预设与分发服务
        结果使用同一份门槛。
      </p>
      <hr className="app-divider" />
      <h3 className="app-subhead">权重（合计 100）</h3>
      <div className="app-form-grid">
        {weightField('aiMax', 'AI 可用性')}
        {weightField('latencyMax', '延迟')}
        {weightField('purityMax', '纯净度')}
        {weightField('speedMax', '速度')}
        <Row label="合计">
          <span className={weightsOK ? 'mono' : 'mono app-danger-text'}>
            当前合计：{total}
            {weightsOK ? '' : '（需为 100）'}
          </span>
        </Row>
      </div>
      <details className="app-fold">
        <summary>评分折算规则</summary>
        <p className="app-dev-note">
          四维分项按权重折算；未测速节点的速度维不参与评分，综合分按其余三维占比回填。
          权重合计不为 100 时保存按钮禁用。
        </p>
      </details>
    </>
  )
}

export function weightsAreValid(settings: AppSettings): boolean {
  const scoring = settings.scoring
  return (
    scoring.aiMax + scoring.latencyMax + scoring.purityMax + scoring.speedMax === 100 &&
    scoring.aiMax > 0
  )
}

/* ------------------------------------------------------------------ *
 * （6）缓存与数据
 * ------------------------------------------------------------------ */

export function CachePanel({
  ctx,
  stats,
  backupResult,
  backupPending,
  restoreMessage,
  restorePending,
  guideState,
  clearPending,
  clearMessage,
  onBackup,
  onRestoreFile,
  onRevealBackup,
  onReopenGuide,
  onToggleGuideDismiss,
  onClearProfiles,
}: {
  ctx: PanelContext
  stats: SettingsStats | null
  backupResult: BackupSaveResponse | null
  backupPending: boolean
  restoreMessage: string | null
  restorePending: boolean
  guideState: GuideState
  clearPending: boolean
  clearMessage: string | null
  onBackup: () => void
  onRestoreFile: (file: File) => void
  onRevealBackup: (path: string) => void
  onReopenGuide: () => void
  onToggleGuideDismiss: () => void
  onClearProfiles: () => void
}) {
  const fileInput = useRef<HTMLInputElement>(null)
  const [clearConfirm, setClearConfirm] = useState(false)
  const dismissed = guideState === 'dismissed'

  return (
    <>
      {/* 表35：四张统计卡 = 节点数 / IP 画像缓存条数 / 数据库大小 / 历史运行次数 */}
      <div className="app-stat-grid">
        <StatCard label="节点数" value={stats ? String(stats.nodes) : '—'} />
        <StatCard label="IP 画像缓存" value={stats ? `${stats.ipProfiles} 条` : '—'} />
        <StatCard label="数据库大小" value={stats ? formatBytes(stats.dbBytes) : '—'} />
        <StatCard label="历史运行" value={stats ? String(stats.runs) : '—'} />
      </div>
      <hr className="app-divider" />
      <div className="app-form-grid">
        <Row label="IP 画像缓存有效期">
          <NumberInput
            label="IP 画像缓存有效期"
            value={ctx.draft.data.ipCacheDays}
            min={1}
            max={365}
            disabled={ctx.disabled}
            onChange={(value) => ctx.patch('data', { ipCacheDays: value })}
            suffix="天"
          />
        </Row>
        <Row label="Tor 名单更新周期">
          <NumberInput
            label="Tor 名单更新周期"
            value={ctx.draft.data.torListHours}
            min={1}
            max={720}
            disabled={ctx.disabled}
            onChange={(value) => ctx.patch('data', { torListHours: value })}
            suffix="小时"
          />
        </Row>
      </div>
      <hr className="app-divider" />
      <div className="app-form-grid">
        <Row label="首检引导状态">
          <span data-testid="guide-state">{guideStateLabel(guideState)}</span>
        </Row>
      </div>
      <p className="app-muted">
        引导会带着走完「导入 → 检查 → 系统」三步；未完成（首次启动会自动弹出）时全窗打开，
        走完三步（「进入系统」记为已完成），或在导入页点「暂缓，稍后再说」先去忙别的——暂缓不改写
        这里的状态，之后从概览顶部的入口或这里的「重新打开引导」继续；也可以点「关闭窗口」退出应用、下次启动继续。
        已跳过的历史状态在概览页顶部保留入口；「不再提示」关闭自动弹出策略，恢复自动提示会立即重新打开引导。
        重新打开引导只显示引导，不会改变状态或清空节点；检查在引导里点「下一步」后才发起。
      </p>
      <div className="app-row">
        <Button size="sm" onClick={onReopenGuide} disabled={ctx.disabled}>
          重新打开引导
        </Button>
        <Button size="sm" variant="ghost" onClick={onToggleGuideDismiss} disabled={ctx.disabled}>
          {dismissed ? '恢复自动提示' : '不再提示'}
        </Button>
      </div>
      <hr className="app-divider" />
      {clearConfirm ? (
        <div className="app-note-inline app-note-inline--danger" role="alert">
          <p>清理 IP 画像缓存？</p>
          <p>下次检查会重新请求所有免费接口，可能触发限速。</p>
          <div className="app-row">
            <Button
              size="sm"
              variant="danger"
              loading={clearPending}
              onClick={() => {
                onClearProfiles()
                setClearConfirm(false)
              }}
            >
              清理
            </Button>
            <Button size="sm" variant="ghost" onClick={() => setClearConfirm(false)}>
              取消
            </Button>
          </div>
        </div>
      ) : (
        <div className="app-row">
          <Button size="sm" variant="danger" onClick={() => setClearConfirm(true)} disabled={ctx.disabled}>
            清理 IP 画像
          </Button>
        </div>
      )}
      {clearMessage && <p className="app-note-inline">{clearMessage}</p>}
      <hr className="app-divider" />
      <div className="app-row">
        <Button size="sm" onClick={onBackup} loading={backupPending} disabled={ctx.disabled}>
          备份数据库
        </Button>
        <Button
          size="sm"
          variant="ghost"
          onClick={() => fileInput.current?.click()}
          disabled={ctx.disabled || restorePending}
        >
          恢复备份
        </Button>
        <input
          ref={fileInput}
          type="file"
          accept="application/json,.json"
          aria-label="选择备份文件"
          hidden
          disabled={restorePending}
          onChange={(event) => {
            const file = event.target.files?.[0]
            if (file) onRestoreFile(file)
            event.target.value = ''
          }}
        />
      </div>
      {backupResult && (
        <p className="app-note-inline">
          已导出数据库备份 · <span className="mono">{backupResult.fileName}</span> ·{' '}
          {formatBytes(backupResult.bytes)} ·{' '}
          <button type="button" className="app-link" onClick={() => onRevealBackup(backupResult.path)}>
            在 Finder 中显示
          </button>
        </p>
      )}
      {restoreMessage && <p className="app-note-inline">{restoreMessage}</p>}
      <details className="app-fold">
        <summary>备份与恢复范围（恢复前请阅读）</summary>
        <p className="app-dev-note">
          备份只含订阅/节点/导出记录的元信息与设置、门槛、定时任务，不含订阅地址里的令牌、节点凭据与导出正文。
          恢复范围：恢复只覆盖设置、推荐门槛与定时任务（整份替换）；节点与导出记录仅随备份留档，恢复不会重建它们。
          检查端点 URL 里的凭据（userinfo 密码与 query 令牌）会被剥离：恢复后端点只剩 scheme://host/path，
          端点的 query 部分被移除后需要手动重新配置。恢复前会整体校验，任何一项不合法都整份拒绝，不做部分恢复。
          备份写在数据目录下的 backups/（目录 0700、文件 0600）。
        </p>
      </details>
    </>
  )
}

function StatCard({ label, value }: { label: string; value: string }) {
  return (
    <div className="app-stat-card">
      <span className="app-stat-card__label">{label}</span>
      <span className="app-stat-card__value mono">{value}</span>
    </div>
  )
}

function formatBytes(value: number): string {
  if (!Number.isFinite(value) || value <= 0) return '0 B'
  if (value < 1024) return `${value} B`
  if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KB`
  return `${(value / 1024 / 1024).toFixed(1)} MB`
}

/* ------------------------------------------------------------------ *
 * （7）安全
 * ------------------------------------------------------------------ */

export function SecurityPanel({
  ctx,
  security,
  lanConfirmOpen,
  onLanToggle,
  onLanConfirm,
  onLanCancel,
  lanError,
}: {
  ctx: PanelContext
  security: SettingsResponse['security']
  lanConfirmOpen: boolean
  onLanToggle: (next: boolean) => void
  onLanConfirm: () => void
  onLanCancel: () => void
  lanError: string | null
}) {
  const [revealToken, setRevealToken] = useState(false)
  return (
    <>
      <div className="app-form-grid">
        <Row label="监听地址">
          <span className="mono">{security.listenAddr || '127.0.0.1'}</span>
          <span className="app-tag" style={{ marginLeft: 8 }}>
            只读
          </span>
        </Row>
        <Row label="局域网访问">
          <span className="app-inline-field">
            <button
              type="button"
              role="switch"
              aria-checked={ctx.draft.security.lanAccess}
              aria-label="局域网访问"
              className={`app-switch${ctx.draft.security.lanAccess ? ' is-on' : ''}`}
              disabled={ctx.disabled}
              onClick={() => onLanToggle(!ctx.draft.security.lanAccess)}
            >
              <span className="app-switch__knob" />
            </button>
            <span className="app-muted">
              {ctx.draft.security.lanAccess ? '已开启（保存需二次确认）' : '已关闭（只监听 127.0.0.1）'}
            </span>
            {/* Task 9 attempt3：区分「已保存偏好」与「真实监听」——
                applied=服务运行中且监听 LAN；未启动=已保存下次生效；
                运行中未生效=切换未生效；lanApplyError=切换失败必须可见。 */}
            {security.lanApplyError ? (
              <span className="app-tag" role="status">
                切换失败：{security.lanApplyError}
              </span>
            ) : security.lanAccessApplied ? (
              <span className="app-tag">引擎已生效（局域网监听）</span>
            ) : security.lanAccessSaved && security.distributionRunning === false ? (
              <span className="app-tag">已保存，下次启动生效</span>
            ) : security.lanAccessSaved && security.distributionRunning ? (
              <span className="app-tag">已保存，但引擎当前仍仅本机监听（切换未生效）</span>
            ) : (
              <span className="app-tag">引擎当前仅本机监听</span>
            )}
          </span>
        </Row>
        <Row label="访问令牌">
          <span className="app-inline-field">
            <input
              className="app-input app-input--inline mono"
              type={revealToken ? 'text' : 'password'}
              aria-label="访问令牌"
              value={security.tokenMasked}
              readOnly
            />
            <Button size="sm" variant="ghost" onClick={() => setRevealToken((value) => !value)}>
              {revealToken ? '隐藏' : '显示'}
            </Button>
          </span>
        </Row>
        <Row label="Host 校验">
          <span>只接受 127.0.0.1 / localhost / ::1 且端口匹配</span>
        </Row>
        <Row label="渲染进程">
          <span>Chromium sandbox · contextIsolation · nodeIntegration=false</span>
        </Row>
      </div>

      {lanConfirmOpen && (
        <div className="app-confirm" role="dialog" aria-label="确认开启局域网访问">
          <p className="app-confirm__title">开启局域网访问？</p>
          <p className="app-muted">
            开启后其他设备可用本机局域网地址拉取配置，配置导出里的分发服务会沿用该开关。需要访问令牌。
          </p>
          <div className="app-row">
            <Button size="sm" variant="primary" onClick={onLanConfirm}>
              确认开启
            </Button>
            <Button size="sm" variant="ghost" onClick={onLanCancel}>
              取消
            </Button>
          </div>
        </div>
      )}

      {lanError && <p className="app-note-inline app-note-inline--danger">{lanError}</p>}

      <p className="app-note-inline app-note-inline--warn">
        导出文件包含代理凭据，默认写入占位符；请勿将 exports 目录同步到公共位置。
      </p>
      <p className="app-dev-note">{security.tokenNote}</p>
      <dl className="app-facts">
        <dt>系统代理</dt>
        <dd>不接管系统代理、路由与 DNS；不占用 7890 / 9090</dd>
        <dt>日志</dt>
        <dd>令牌、密码、订阅地址统一脱敏</dd>
        <dt>IPC</dt>
        <dd>preload 白名单方法，不暴露 ipcRenderer 本体</dd>
      </dl>
    </>
  )
}

export function securityStatusLabel(applied: boolean): string {
  return applied ? '已生效' : '当前构建未接入'
}

export function SecurityBadge({ applied }: { applied: boolean }) {
  return applied ? (
    <StatusBadge status="ok" label="已生效" size="sm" />
  ) : (
    <StatusBadge status="skipped" label={securityStatusLabel(applied)} size="sm" />
  )
}

/* ------------------------------------------------------------------ *
 * 保存条：所有 Tab 共用
 * ------------------------------------------------------------------ */

export function SaveBar({
  dirty,
  pending,
  disabled,
  disabledReason,
  message,
  onSave,
  onReset,
}: {
  dirty: boolean
  pending: boolean
  disabled: boolean
  disabledReason?: string
  message: string | null
  onSave: () => void
  onReset: () => void
}) {
  return (
    <>
      <hr className="app-divider" />
      <div className="app-row">
        <Button
          variant="primary"
          size="sm"
          onClick={onSave}
          loading={pending}
          disabled={disabled || pending || !dirty}
        >
          保存
        </Button>
        <Button size="sm" variant="ghost" onClick={onReset} disabled={!dirty || pending}>
          撤销修改
        </Button>
        {disabledReason && <span className="app-muted">{disabledReason}</span>}
      </div>
      {message && <p className="app-note-inline">{message}</p>}
    </>
  )
}

/** 门槛默认值：引擎没给值时用它，避免出现空白输入框。 */
export const FALLBACK_THRESHOLDS = DEFAULT_THRESHOLDS
