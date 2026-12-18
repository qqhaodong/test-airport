import type { ConfigStale } from '@ipcheck/contracts'
import { Button } from '@ipcheck/ui'
import { formatDateTime } from '../lib/format'
import { staleMessage } from '../lib/config-stale'

/**
 * 「节点参数已更新，需重新体检」行内提示（配置修订失效段）。
 *
 * 语义纪律：
 *  - 这是提示条不是错误态：不带 danger 色调（warn 色即止），不把过期结果
 *    映射成节点故障或系统故障；
 *  - 历史快照不被改写：条目只说明「结论基于旧参数」，不说结论作废；
 *  - 重新体检入口是真实 Button（键盘可达、可聚焦），checks 能力未就绪时
 *    禁用并给出原因（与页面其他检查入口同一边界）。
 * 使用的类全部来自既有 token（app-note-inline--warn），深浅色主题由
 * design token 自动适配，不新增样式。
 */
export interface ConfigStaleHintProps {
  stale: ConfigStale
  /** 发起重新体检的动作；不传则只提示不提供入口（如历史快照视图）。 */
  onRecheck?: () => void
  /** checks 能力未就绪时禁用重新体检按钮并说明原因。 */
  checksReady?: boolean
  /** 按钮禁用时的原因（checks=false 等场景）。 */
  recheckDisabledReason?: string
  testId?: string
}

export function ConfigStaleHint({
  stale,
  onRecheck,
  checksReady = true,
  recheckDisabledReason,
  testId = 'config-stale-hint',
}: ConfigStaleHintProps) {
  const message = staleMessage(stale) ?? ''
  return (
    <p className="app-note-inline app-note-inline--warn" role="status" data-testid={testId}>
      <span>
        {message}
        {stale.changedAt ? `（参数更新于 ${formatDateTime(stale.changedAt)}）` : ''}
        {' 历史结论不会被改写；重新体检后会按当前参数重新评估。'}
      </span>
      {onRecheck && (
        <Button
          size="sm"
          disabled={!checksReady}
          title={checksReady ? '按当前参数重新检查该节点' : recheckDisabledReason}
          onClick={onRecheck}
        >
          重新体检
        </Button>
      )}
    </p>
  )
}
