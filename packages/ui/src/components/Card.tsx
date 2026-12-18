import type { ReactNode } from 'react'
import { cx } from './cx'

export interface CardProps {
  title?: ReactNode
  subtitle?: ReactNode
  /** 标题右侧的动态摘要（范围、计数、单位）：和操作按钮同一行，不另起一行占高度。 */
  meta?: ReactNode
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
  meta,
  actions,
  children,
  className,
  bodyClassName,
  dense = false,
  'data-testid': testId,
}: CardProps) {
  const hasHeader = Boolean(title || subtitle || meta || actions)
  return (
    <section className={cx('ui-card', dense && 'ui-card--dense', className)} data-testid={testId}>
      {hasHeader && (
        <header className="ui-card__header">
          <div className="ui-card__titles">
            {title && <h2 className="ui-card__title">{title}</h2>}
            {subtitle && <p className="ui-card__subtitle">{subtitle}</p>}
          </div>
          {(meta || actions) && (
            <div className="ui-card__actions">
              {meta && <span className="ui-card__meta">{meta}</span>}
              {actions}
            </div>
          )}
        </header>
      )}
      <div className={cx('ui-card__body', bodyClassName)}>{children}</div>
    </section>
  )
}
