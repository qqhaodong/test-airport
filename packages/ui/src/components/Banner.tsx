import type { ReactNode } from 'react'
import { IconAlert, IconCheck, IconClose, IconInfo } from './icons'
import { cx } from './cx'

export type BannerTone = 'info' | 'success' | 'warning' | 'danger'

export interface BannerProps {
  tone?: BannerTone
  title: ReactNode
  description?: ReactNode
  actions?: ReactNode
  onDismiss?: () => void
  className?: string
}

function BannerIcon({ tone }: { tone: BannerTone }) {
  if (tone === 'success') return <IconCheck size={16} />
  if (tone === 'warning' || tone === 'danger') return <IconAlert size={16} />
  return <IconInfo size={16} />
}

export function Banner({
  tone = 'info',
  title,
  description,
  actions,
  onDismiss,
  className,
}: BannerProps) {
  return (
    <div
      className={cx('ui-banner', `ui-banner--${tone}`, className)}
      role={tone === 'danger' ? 'alert' : 'status'}
    >
      <span className="ui-banner__icon" aria-hidden="true">
        <BannerIcon tone={tone} />
      </span>
      <div className="ui-banner__content">
        <p className="ui-banner__title">{title}</p>
        {description && <p className="ui-banner__description">{description}</p>}
      </div>
      {actions && <div className="ui-banner__actions">{actions}</div>}
      {onDismiss && (
        <button className="ui-banner__dismiss" type="button" onClick={onDismiss} aria-label="关闭提示">
          <IconClose size={14} />
        </button>
      )}
    </div>
  )
}

export interface InlineNoteProps {
  children: ReactNode
  tone?: 'neutral' | 'warning'
  className?: string
}

export function InlineNote({ children, tone = 'neutral', className }: InlineNoteProps) {
  return <p className={cx('ui-inline-note', `ui-inline-note--${tone}`, className)}>{children}</p>
}
