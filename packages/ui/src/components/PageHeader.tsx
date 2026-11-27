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
 * 页面头部（Stitch 壳层：页面标题在 52px 统一工具栏里，画布内不再重复一遍）。
 *
 * 有页面级操作时：说明文字在左、操作区右对齐同排显示；标题仍以视觉隐藏的 h1
 * 保留，供读屏与文档大纲使用——不把同一句标题在工具栏和画布里写两遍。
 * 没有操作时（例如 404）：退回紧凑的可见标题 + 说明，页面不至于只剩一句话。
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
