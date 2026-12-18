import { cx } from './cx'

export interface SkeletonProps {
  width?: string | number
  height?: string | number
  radius?: string | number
  className?: string
}

export function Skeleton({ width = '100%', height = 12, radius = 6, className }: SkeletonProps) {
  return (
    <span
      className={cx('ui-skeleton', className)}
      aria-hidden="true"
      style={{ width, height, borderRadius: radius }}
    />
  )
}

export function SkeletonCard() {
  return (
    <div className="ui-skeleton-card" aria-hidden="true">
      <Skeleton width="34%" height={11} />
      <Skeleton width="52%" height={24} />
      <Skeleton width="64%" height={10} />
    </div>
  )
}
