import { cx } from './cx'

export type CheckStatus =
  | 'ok'
  | 'region_blocked'
  | 'risk_blocked'
  | 'timeout'
  | 'tls_failed'
  | 'dns_failed'
  | 'skipped'

interface StatusMeta {
  label: string
  glyph: string
}

const STATUS_META: Record<CheckStatus, StatusMeta> = {
  ok: { label: '正常', glyph: '●' },
  region_blocked: { label: '区域受限', glyph: '▲' },
  risk_blocked: { label: '风控/拦截', glyph: '✦' },
  timeout: { label: '超时', glyph: '■' },
  tls_failed: { label: 'TLS 失败', glyph: '◆' },
  dns_failed: { label: 'DNS 失败', glyph: '⬡' },
  skipped: { label: '跳过/未测', glyph: '○' },
}

export interface StatusBadgeProps {
  status: CheckStatus
  label?: string
  size?: 'sm' | 'md'
  className?: string
}

export function StatusBadge({ status, label, size = 'md', className }: StatusBadgeProps) {
  const meta = STATUS_META[status]
  return (
    <span
      className={cx('ui-status', `ui-status--${status}`, size === 'sm' && 'ui-status--sm', className)}
    >
      <span className="ui-status__glyph" aria-hidden="true">
        {meta.glyph}
      </span>
      <span className="ui-status__label">{label ?? meta.label}</span>
    </span>
  )
}

export type EnginePillStatus = 'ready' | 'starting' | 'unavailable' | 'restarting' | 'stopped'

const ENGINE_LABEL: Record<EnginePillStatus, string> = {
  ready: '引擎已就绪',
  starting: '引擎启动中',
  unavailable: '引擎不可用',
  restarting: '引擎重启中',
  stopped: '引擎已停止',
}

export interface EnginePillProps {
  status: EnginePillStatus
  version?: string
  detail?: string
  className?: string
}

export function EnginePill({ status, version, detail, className }: EnginePillProps) {
  return (
    <span
      className={cx('ui-engine-pill', `ui-engine-pill--${status}`, className)}
      title={detail}
      role="status"
      aria-live="polite"
    >
      <span className="ui-engine-pill__dot" aria-hidden="true" />
      <span className="ui-engine-pill__label">{ENGINE_LABEL[status]}</span>
      {version && <span className="ui-engine-pill__version mono">{version}</span>}
    </span>
  )
}
