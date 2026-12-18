import { useRef } from 'react'
import type { KeyboardEvent, ReactNode } from 'react'
import { cx } from './cx'

export interface SegmentedOption {
  value: string
  label: ReactNode
  disabled?: boolean
}

export interface SegmentedControlProps {
  options: readonly SegmentedOption[]
  value: string
  onChange: (value: string) => void
  ariaLabel: string
  variant?: 'segmented' | 'tabs'
  size?: 'sm' | 'md'
  className?: string
}

export function SegmentedControl({
  options,
  value,
  onChange,
  ariaLabel,
  variant = 'segmented',
  size = 'md',
  className,
}: SegmentedControlProps) {
  const refs = useRef<Record<string, HTMLButtonElement | null>>({})
  const enabled = options.filter((option) => !option.disabled)

  function move(delta: number) {
    if (enabled.length === 0) return
    const current = enabled.findIndex((option) => option.value === value)
    const base = current < 0 ? 0 : current
    const next = enabled[(base + delta + enabled.length) % enabled.length]
    if (!next) return
    onChange(next.value)
    refs.current[next.value]?.focus()
  }

  function onKeyDown(event: KeyboardEvent<HTMLDivElement>) {
    if (event.key === 'ArrowRight' || event.key === 'ArrowDown') {
      event.preventDefault()
      move(1)
    } else if (event.key === 'ArrowLeft' || event.key === 'ArrowUp') {
      event.preventDefault()
      move(-1)
    } else if (event.key === 'Home') {
      event.preventDefault()
      const first = enabled[0]
      if (first) {
        onChange(first.value)
        refs.current[first.value]?.focus()
      }
    } else if (event.key === 'End') {
      event.preventDefault()
      const last = enabled[enabled.length - 1]
      if (last) {
        onChange(last.value)
        refs.current[last.value]?.focus()
      }
    }
  }

  const isTabs = variant === 'tabs'

  return (
    <div
      className={cx(
        'ui-segmented',
        isTabs && 'ui-segmented--tabs',
        size === 'sm' && 'ui-segmented--sm',
        className,
      )}
      role={isTabs ? 'tablist' : 'radiogroup'}
      aria-label={ariaLabel}
      onKeyDown={onKeyDown}
    >
      {options.map((option) => {
        const selected = option.value === value
        return (
          <button
            key={option.value}
            ref={(node) => {
              refs.current[option.value] = node
            }}
            type="button"
            role={isTabs ? 'tab' : 'radio'}
            aria-selected={isTabs ? selected : undefined}
            aria-checked={isTabs ? undefined : selected}
            tabIndex={selected || (!value && option === enabled[0]) ? 0 : -1}
            disabled={option.disabled}
            className={cx('ui-segmented__item', selected && 'is-selected')}
            onClick={() => onChange(option.value)}
          >
            {option.label}
          </button>
        )
      })}
    </div>
  )
}
