import type { ReactNode, SVGProps } from 'react'

export interface IconProps extends Omit<SVGProps<SVGSVGElement>, 'children'> {
  size?: number
}

function IconBase({ size = 18, children, ...props }: IconProps & { children: ReactNode }) {
  return (
    <svg
      aria-hidden="true"
      focusable="false"
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.7}
      strokeLinecap="round"
      strokeLinejoin="round"
      {...props}
    >
      {children}
    </svg>
  )
}

export function IconOverview(props: IconProps) {
  return (
    <IconBase {...props}>
      <rect x="3.5" y="3.5" width="7" height="7" rx="2" />
      <rect x="13.5" y="3.5" width="7" height="7" rx="2" />
      <rect x="3.5" y="13.5" width="7" height="7" rx="2" />
      <rect x="13.5" y="13.5" width="7" height="7" rx="2" />
    </IconBase>
  )
}

export function IconNodes(props: IconProps) {
  return (
    <IconBase {...props}>
      <circle cx="6" cy="6" r="2.4" />
      <circle cx="18" cy="6" r="2.4" />
      <circle cx="12" cy="18" r="2.4" />
      <path d="M8.4 6h7.2M7.1 8.2l3.7 7.4M16.9 8.2l-3.7 7.4" />
    </IconBase>
  )
}

export function IconRuns(props: IconProps) {
  return (
    <IconBase {...props}>
      <circle cx="12" cy="12" r="8.2" />
      <path d="M12 7.6V12l3.1 2" />
    </IconBase>
  )
}

export function IconTrends(props: IconProps) {
  return (
    <IconBase {...props}>
      <path d="M4 4.5v15h16" />
      <path d="M7.2 15.2l3.4-4 2.9 2.4 4.9-6" />
    </IconBase>
  )
}

export function IconRecommend(props: IconProps) {
  return (
    <IconBase {...props}>
      <path d="M12 3.7l2.4 4.9 5.4.8-3.9 3.8.9 5.4-4.8-2.6-4.8 2.6.9-5.4-3.9-3.8 5.4-.8z" />
    </IconBase>
  )
}

export function IconExport(props: IconProps) {
  return (
    <IconBase {...props}>
      <path d="M12 15.2V4.4M8.2 8.2L12 4.4l3.8 3.8" />
      <path d="M5 14.2v3.9a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2v-3.9" />
    </IconBase>
  )
}

export function IconSettings(props: IconProps) {
  return (
    <IconBase {...props}>
      <path d="M4 7h8.4M17.4 7H20M4 12h2.6M10.6 12H20M4 17h7.4M16.4 17H20" />
      <circle cx="15" cy="7" r="2.1" />
      <circle cx="8.2" cy="12" r="2.1" />
      <circle cx="13.8" cy="17" r="2.1" />
    </IconBase>
  )
}

export function IconSearch(props: IconProps) {
  return (
    <IconBase {...props}>
      <circle cx="10.8" cy="10.8" r="6.2" />
      <path d="M15.4 15.4L20 20" />
    </IconBase>
  )
}

export function IconRefresh(props: IconProps) {
  return (
    <IconBase {...props}>
      <path d="M19.6 11a7.7 7.7 0 1 0-2.1 5.9" />
      <path d="M19.8 4.6v6.2h-6.2" />
    </IconBase>
  )
}

export function IconPlus(props: IconProps) {
  return (
    <IconBase {...props}>
      <path d="M12 5v14M5 12h14" />
    </IconBase>
  )
}

export function IconChevronRight(props: IconProps) {
  return (
    <IconBase {...props}>
      <path d="M9.5 5.5L16 12l-6.5 6.5" />
    </IconBase>
  )
}

export function IconArrowRight(props: IconProps) {
  return (
    <IconBase {...props}>
      <path d="M4.5 12h15M13.5 6l6 6-6 6" />
    </IconBase>
  )
}

export function IconCheck(props: IconProps) {
  return (
    <IconBase {...props}>
      <path d="M4.8 12.4l4.4 4.4L19.2 6.8" />
    </IconBase>
  )
}

export function IconAlert(props: IconProps) {
  return (
    <IconBase {...props}>
      <path d="M12 4.4L21 19.6H3z" />
      <path d="M12 9.4v4.4M12 16.6v.2" />
    </IconBase>
  )
}

export function IconInfo(props: IconProps) {
  return (
    <IconBase {...props}>
      <circle cx="12" cy="12" r="8.4" />
      <path d="M12 11v5.4M12 7.8v.2" />
    </IconBase>
  )
}

export function IconClose(props: IconProps) {
  return (
    <IconBase {...props}>
      <path d="M6 6l12 12M18 6L6 18" />
    </IconBase>
  )
}

export function IconFolder(props: IconProps) {
  return (
    <IconBase {...props}>
      <path d="M3.8 7.4a2 2 0 0 1 2-2h3.4l2 2.4h7a2 2 0 0 1 2 2v7.8a2 2 0 0 1-2 2H5.8a2 2 0 0 1-2-2z" />
    </IconBase>
  )
}

export function IconTerminal(props: IconProps) {
  return (
    <IconBase {...props}>
      <rect x="3.4" y="4.6" width="17.2" height="14.8" rx="2.4" />
      <path d="M7.4 9.4l2.6 2.6-2.6 2.6M12.8 15h3.8" />
    </IconBase>
  )
}

export function IconShield(props: IconProps) {
  return (
    <IconBase {...props}>
      <path d="M12 3.6l7 2.6v5.4c0 4.2-2.8 7.2-7 8.8-4.2-1.6-7-4.6-7-8.8V6.2z" />
      <path d="M9 12.2l2 2 4-4.2" />
    </IconBase>
  )
}

export function IconDatabase(props: IconProps) {
  return (
    <IconBase {...props}>
      <ellipse cx="12" cy="6.4" rx="7.4" ry="2.8" />
      <path d="M4.6 6.4v11.2c0 1.6 3.3 2.8 7.4 2.8s7.4-1.2 7.4-2.8V6.4" />
      <path d="M4.6 12c0 1.6 3.3 2.8 7.4 2.8s7.4-1.2 7.4-2.8" />
    </IconBase>
  )
}

export function IconClock(props: IconProps) {
  return (
    <IconBase {...props}>
      <circle cx="12" cy="12" r="8.2" />
      <path d="M12 7.4V12l3 1.9" />
    </IconBase>
  )
}

export function IconGlobe(props: IconProps) {
  return (
    <IconBase {...props}>
      <circle cx="12" cy="12" r="8.4" />
      <path d="M3.8 12h16.4M12 3.6c2.4 2.4 3.6 5.2 3.6 8.4s-1.2 6-3.6 8.4c-2.4-2.4-3.6-5.2-3.6-8.4s1.2-6 3.6-8.4z" />
    </IconBase>
  )
}

export function IconPlay(props: IconProps) {
  return (
    <IconBase {...props}>
      <path d="M8.4 5.6l9.6 6.4-9.6 6.4z" />
    </IconBase>
  )
}

export function IconStop(props: IconProps) {
  return (
    <IconBase {...props}>
      <rect x="6.4" y="6.4" width="11.2" height="11.2" rx="2" />
    </IconBase>
  )
}

export function IconSparkles(props: IconProps) {
  return (
    <IconBase {...props}>
      <path d="M12 4.2l1.5 4.2 4.2 1.5-4.2 1.5L12 15.6l-1.5-4.2L6.3 9.9l4.2-1.5z" />
      <path d="M18.2 15.2l.8 2.1 2.1.8-2.1.8-.8 2.1-.8-2.1-2.1-.8 2.1-.8z" />
    </IconBase>
  )
}
