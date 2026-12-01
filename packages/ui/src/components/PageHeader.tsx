import type { ReactNode } from 'react'
import { cx } from './cx'

export interface PageHeaderProps {
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  meta?: ReactNode
  className?: string
}

/**
 * 页面头部（壳层：页面标题在 52px 统一工具栏里，画布内不再重复一遍）。
 *
 * 标题始终以视觉隐藏的 h1 保留，供读屏与文档大纲使用。
 * - 有页面级操作：操作区右对齐成一行；`description` 只在确有必要时才传。
 * - 既没有操作也没有说明（常态）：只输出隐藏的 h1，不占画布高度。
 * - 只有说明没有操作（例如 404）：退回紧凑的可见标题 + 说明，页面不至于只剩一句话。
 */
export function PageHeader({ title, description, actions, meta, className }: PageHeaderProps) {
  if (actions) {
    return (
      <header
        className={cx(
          'ui-page-actions',
          description ? 'ui-page-actions--with-description' : undefined,
          className,
        )}
      >
        <h1 className="ui-page-actions__title sr-only">{title}</h1>
        {description && <p className="ui-page-header__description">{description}</p>}
        <div className="ui-page-actions__row">
          {meta && <div className="ui-page-header__meta">{meta}</div>}
          {actions}
        </div>
      </header>
    )
  }

  if (!description) {
    return <h1 className={cx('sr-only', className)}>{title}</h1>
  }

  return (
    <header className={cx('ui-page-header', className)}>
      <div className="ui-page-header__text">
        <div className="ui-page-header__title-row">
          <h1 className="ui-page-header__title">{title}</h1>
          {meta && <div className="ui-page-header__meta">{meta}</div>}
        </div>
        {description && <p className="ui-page-header__description">{description}</p>}
      </div>
    </header>
  )
}
