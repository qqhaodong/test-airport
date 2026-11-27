import type { ReactNode } from 'react'
import { cx } from './cx'

export interface CardProps {
  title?: ReactNode
  subtitle?: ReactNode
  actions?: ReactNode
  children?: ReactNode
  className?: string
  bodyClassName?: string
  dense?: boolean
  'data-testid'?: string
}

export function Card({
  title,
  subtitle,
  actions,
  children,
  className,
  bodyClassName,
  dense = false,
  'data-testid': testId,
}: CardProps) {
  const hasHeader = Boolean(title || subtitle || actions)
  return (
    <section className={cx('ui-card', dense && 'ui-card--dense', className)} data-testid={testId}>
      {hasHeader && (
        <header className="ui-card__header">
          <div className="ui-card__titles">
            {title && <h2 className="ui-card__title">{title}</h2>}
            {subtitle && <p className="ui-card__subtitle">{subtitle}</p>}
          </div>
          {actions && <div className="ui-card__actions">{actions}</div>}
        </header>
      )}
      <div className={cx('ui-card__body', bodyClassName)}>{children}</div>
    </section>
  )
}
