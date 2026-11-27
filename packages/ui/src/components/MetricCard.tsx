import type { ReactNode } from 'react'
import { cx } from './cx'

export interface MetricCardProps {
  label: string
  value: ReactNode
  unit?: string
  footnote?: ReactNode
  tone?: 'default' | 'positive' | 'warning' | 'accent'
  onClick?: () => void
  /**
   * 卡片可点击时的**动作说明**（例如「查看节点管理（清空筛选）」）。它只是可访问
   * 名称的一部分，追加在「指标 / 数值 / 单位 / 脚注」之后，不会覆盖这些可见信息。
   */
  ariaLabel?: string
  'data-testid'?: string
}

export function MetricCard({
  label,
  value,
  unit,
  footnote,
  tone = 'default',
  onClick,
  ariaLabel,
  'data-testid': testId,
}: MetricCardProps) {
  const empty = value === null || value === undefined || value === ''
  const content = (
    <>
      <span className="ui-metric__label">{label}</span>
      <span className={cx('ui-metric__value', empty && 'is-empty')}>
        {empty ? '—' : value}
        {unit && !empty && <span className="ui-metric__unit">{unit}</span>}
      </span>
      {footnote && <span className="ui-metric__footnote">{footnote}</span>}
    </>
  )

  if (onClick) {
    return (
      <button
        type="button"
        className={cx('ui-metric', 'ui-metric--interactive', `ui-metric--${tone}`)}
        onClick={onClick}
        data-testid={testId}
      >
        {content}
        {/*
         * 动作说明用「视觉隐藏文本 + 内容命名」追加，而不是 `aria-label`。
         *
         * button 的可访问名称默认取自内容，本来就已经包含「指标 / 数值 / 单位 /
         * 脚注」。一旦写 `aria-label`，它会**整体覆盖**内容，读屏用户就只剩一句
         * 「查看节点管理（清空筛选）」，听不到 0、128 ms、100% 占比，也听不到脚注
         * 里「完成检查后统计」「跳过 3」这类口径说明——可见信息与可访问名称脱节。
         * 追加一段 sr-only 文本，则名称 = 可见信息 + 动作，两者都在。
         */}
        {ariaLabel && <span className="sr-only">{ariaLabel}</span>}
      </button>
    )
  }

  return (
    <div className={cx('ui-metric', `ui-metric--${tone}`)} data-testid={testId}>
      {content}
    </div>
  )
}
