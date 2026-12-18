import type { ReactNode } from 'react'
import { IconInfo } from './icons'
import { cx } from './cx'

export interface EmptyStateProps {
  icon?: ReactNode
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  hint?: ReactNode
  compact?: boolean
  className?: string
  'data-testid'?: string
}

export function EmptyState({
  icon,
  title,
  description,
  actions,
  hint,
  compact = false,
  className,
  'data-testid': testId,
}: EmptyStateProps) {
  return (
    <div
      className={cx('ui-empty', compact && 'ui-empty--compact', className)}
      data-testid={testId}
    >
      <span className="ui-empty__icon" aria-hidden="true">
        {icon ?? <IconInfo size={22} />}
      </span>
      <h3 className="ui-empty__title">{title}</h3>
      {description && <p className="ui-empty__description">{description}</p>}
      {actions && <div className="ui-empty__actions">{actions}</div>}
      {hint && <p className="ui-empty__hint">{hint}</p>}
    </div>
  )
}
