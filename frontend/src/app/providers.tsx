import { useMemo, useState } from 'react'
import type { ReactNode } from 'react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ConfigProvider, theme as antdTheme } from 'antd'
import type { ThemeConfig } from 'antd'
import { EngineProvider } from '../api/engine-context'
import { ThemeProvider, useTheme } from './theme'

/*
 * Ant Design 主题桥接：把项目既有设计令牌接到 antd 的 Alias Token 上。
 *
 * 约定：
 * - 值一律写成 CSS 变量名，运行时从根元素读取当前主题的计算值，
 *   因此深浅主题切换、以及 global.css 对生成令牌的局部覆盖都原样生效。
 * - 这里不重复声明任何具体颜色 / 字号 / 圆角 / 阴影，避免出现第二份真值；
 *   变量读不到时（如无样式的测试环境）直接不写该 token，交回 antd 默认值。
 * - 只做令牌级映射，不注册组件级覆盖，也不引入 antd 的全局 reset 样式。
 */

/** 颜色类令牌（含 rgba，原样透传）。 */
const COLOR_TOKENS = {
  colorPrimary: '--color-accent',
  colorPrimaryHover: '--color-accent-strong',
  colorPrimaryActive: '--color-accent-strong',
  colorPrimaryBg: '--color-accent-soft',
  colorPrimaryBgHover: '--color-accent-soft',
  colorInfo: '--color-info',
  colorSuccess: '--color-success',
  colorWarning: '--color-warning',
  colorError: '--color-danger',
  colorLink: '--color-link',
  colorLinkHover: '--color-accent-strong',
  colorLinkActive: '--color-accent-strong',
  colorInfoBg: '--status-dns-soft',
  colorSuccessBg: '--status-ok-soft',
  colorWarningBg: '--status-warn-soft',
  colorErrorBg: '--status-error-soft',
  colorText: '--color-text-primary',
  colorTextHeading: '--color-text-primary',
  colorTextSecondary: '--color-text-secondary',
  colorTextLabel: '--color-text-secondary',
  colorTextDescription: '--color-text-secondary',
  colorTextTertiary: '--color-text-tertiary',
  colorTextQuaternary: '--color-text-tertiary',
  colorTextPlaceholder: '--color-text-tertiary',
  colorTextDisabled: '--color-text-tertiary',
  colorIcon: '--color-text-secondary',
  colorIconHover: '--color-text-primary',
  colorBgContainer: '--color-bg-card',
  colorBgElevated: '--color-bg-card',
  colorBgLayout: '--color-bg-window',
  colorBgSpotlight: '--color-bg-inset-strong',
  colorBgMask: '--color-bg-overlay',
  colorBgContainerDisabled: '--color-bg-inset',
  colorBorder: '--color-border-control',
  colorBorderSecondary: '--color-border-hairline',
  colorSplit: '--color-border-hairline',
  colorFill: '--color-bg-hover',
  colorFillSecondary: '--color-bg-inset',
  colorFillTertiary: '--color-bg-inset',
  colorFillQuaternary: '--color-bg-inset',
  colorFillAlter: '--color-bg-inset',
  colorFillContent: '--color-bg-inset',
  controlOutline: '--color-focus-ring',
} as const

/** 尺寸类令牌：变量以 px 声明，antd 侧要求纯数字。 */
const LENGTH_TOKENS = {
  borderRadius: '--radius-control',
  borderRadiusSM: '--radius-inset',
  borderRadiusLG: '--radius-card',
  fontSize: '--text-body',
  fontSizeSM: '--text-body-sm',
  fontSizeLG: '--text-card-title',
  controlHeight: '--control-height-lg',
  controlHeightSM: '--control-height',
  lineHeight: '--leading-normal',
} as const

/** 其余字符串令牌：字体栈、阴影、动效曲线与时长。 */
const RAW_TOKENS = {
  fontFamily: '--font-ui',
  fontFamilyCode: '--font-mono',
  boxShadow: '--shadow-card',
  boxShadowSecondary: '--shadow-sheet',
  motionDurationFast: '--motion-fast',
  motionDurationMid: '--motion-base',
  motionEaseInOut: '--ease-standard',
} as const

type TokenPatch = NonNullable<ThemeConfig['token']>

/**
 * 读取令牌对应的计算值。
 * ThemeProvider 在外观切换事件中先更新根元素主题标记，再通知 React；
 * 因此这里按 resolved 读取到的就是当前主题变量。
 */
function resolveTokenPatch(): TokenPatch {
  if (typeof document === 'undefined') return {}

  const style = getComputedStyle(document.documentElement)

  const patch: Record<string, string | number> = {}

  for (const [token, variable] of Object.entries(COLOR_TOKENS)) {
    const value = style.getPropertyValue(variable).trim()
    if (value) patch[token] = value
  }

  for (const [token, variable] of Object.entries(LENGTH_TOKENS)) {
    const value = Number.parseFloat(style.getPropertyValue(variable))
    if (Number.isFinite(value)) patch[token] = value
  }

  for (const [token, variable] of Object.entries(RAW_TOKENS)) {
    const value = style.getPropertyValue(variable).trim()
    if (value) patch[token] = value
  }

  return patch as TokenPatch
}

/** 消费既有浅色 / 深色状态，为 antd 组件提供与项目一致的令牌。 */
function AntThemeProvider({ children }: { children: ReactNode }) {
  const { resolved } = useTheme()
  const token = resolveTokenPatch()

  const theme = useMemo<ThemeConfig>(
    () => ({
      algorithm: resolved === 'dark' ? antdTheme.darkAlgorithm : antdTheme.defaultAlgorithm,
      token,
    }),
    [resolved, token],
  )

  return <ConfigProvider theme={theme}>{children}</ConfigProvider>
}

export function AppProviders({ children }: { children: ReactNode }) {
  const [queryClient] = useState(
    () =>
      new QueryClient({
        defaultOptions: {
          queries: {
            retry: 0,
            refetchOnWindowFocus: false,
          },
        },
      }),
  )

  return (
    <ThemeProvider>
      <AntThemeProvider>
        <QueryClientProvider client={queryClient}>
          <EngineProvider>{children}</EngineProvider>
        </QueryClientProvider>
      </AntThemeProvider>
    </ThemeProvider>
  )
}
