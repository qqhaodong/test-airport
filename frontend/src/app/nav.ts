import type { ComponentType } from 'react'
import {
  IconClock,
  IconDatabase,
  IconExport,
  IconFolder,
  IconGlobe,
  IconNodes,
  IconOverview,
  IconRecommend,
  IconRuns,
  IconSettings,
  IconShield,
  IconSparkles,
  IconTerminal,
  IconTrends,
} from '@ipcheck/ui'
import type { IconProps } from '@ipcheck/ui'

export interface NavItem {
  path: string
  label: string
  icon: ComponentType<IconProps>
}

/** 七个一级产品页；顺序与 Stitch 侧栏一致。 */
export const NAV_ITEMS: readonly NavItem[] = [
  { path: '/overview', label: '概览', icon: IconOverview },
  { path: '/nodes', label: '节点管理', icon: IconNodes },
  { path: '/runs', label: '检查任务', icon: IconRuns },
  { path: '/trends', label: '趋势分析', icon: IconTrends },
  { path: '/recommend', label: '节点推荐', icon: IconRecommend },
  { path: '/export', label: '配置导出', icon: IconExport },
  { path: '/settings', label: '设置', icon: IconSettings },
]

export interface SettingsTab {
  key: string
  label: string
  icon: ComponentType<IconProps>
}

export const SETTINGS_TABS: readonly SettingsTab[] = [
  {
    key: 'subscriptions',
    label: '订阅管理',
    icon: IconFolder,
  },
  { key: 'schedule', label: '定时任务', icon: IconClock },
  { key: 'runtime', label: '运行参数', icon: IconTerminal },
  { key: 'endpoints', label: '检查端点', icon: IconGlobe },
  { key: 'scoring', label: '评分与推荐', icon: IconSparkles },
  { key: 'cache', label: '缓存与数据', icon: IconDatabase },
  { key: 'security', label: '安全', icon: IconShield },
]

export const SETTINGS_DEFAULT_TAB = 'subscriptions'

export function isSettingsTab(value: string | undefined): boolean {
  return Boolean(value && SETTINGS_TABS.some((tab) => tab.key === value))
}

export interface PageIdentity {
  title: string
}

/** 顶栏只显示当前页名；说明性副标题不再常驻。 */
export function pageIdentity(pathname: string): PageIdentity {
  if (pathname.startsWith('/settings')) return { title: '设置' }
  const item = NAV_ITEMS.find((nav) => pathname === nav.path || pathname.startsWith(`${nav.path}/`))
  return { title: item ? item.label : 'IPCheck 节点体检台' }
}
