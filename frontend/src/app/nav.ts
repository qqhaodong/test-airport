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
  description: string
  icon: ComponentType<IconProps>
}

/** 七个一级产品页；顺序与 Stitch 侧栏一致。 */
export const NAV_ITEMS: readonly NavItem[] = [
  { path: '/overview', label: '概览', description: '全部结论一屏读完', icon: IconOverview },
  { path: '/nodes', label: '节点管理', description: '订阅与节点的唯一总账', icon: IconNodes },
  { path: '/runs', label: '检查任务', description: '发起、跟踪与回看检查', icon: IconRuns },
  { path: '/trends', label: '趋势分析', description: '节点长期稳定性', icon: IconTrends },
  { path: '/recommend', label: '节点推荐', description: '按门槛筛出的主力候选', icon: IconRecommend },
  { path: '/export', label: '配置导出', description: '把结论变成可用配置', icon: IconExport },
  { path: '/settings', label: '设置', description: '订阅、调度与判定口径', icon: IconSettings },
]

export interface SettingsTab {
  key: string
  label: string
  description: string
  icon: ComponentType<IconProps>
}

export const SETTINGS_TABS: readonly SettingsTab[] = [
  {
    key: 'subscriptions',
    label: '订阅管理',
    description: '导入、刷新与停用订阅',
    icon: IconFolder,
  },
  { key: 'schedule', label: '定时任务', description: '自动检查与订阅更新', icon: IconClock },
  { key: 'runtime', label: '运行参数', description: '并发、日志与本地路径', icon: IconTerminal },
  { key: 'endpoints', label: '检查端点', description: 'AI、流媒体与 IP 画像', icon: IconGlobe },
  { key: 'scoring', label: '评分与推荐', description: '门槛与权重', icon: IconSparkles },
  { key: 'cache', label: '缓存与数据', description: '备份、恢复与清理', icon: IconDatabase },
  { key: 'security', label: '安全', description: '令牌、权限与脱敏', icon: IconShield },
]

export const SETTINGS_DEFAULT_TAB = 'subscriptions'

export function isSettingsTab(value: string | undefined): boolean {
  return Boolean(value && SETTINGS_TABS.some((tab) => tab.key === value))
}

export interface PageIdentity {
  title: string
  subtitle: string
}

export function pageIdentity(pathname: string): PageIdentity {
  if (pathname.startsWith('/settings')) {
    const key = pathname.split('/')[2]
    const tab = SETTINGS_TABS.find((item) => item.key === key)
    return { title: '设置', subtitle: tab ? tab.label : '订阅、调度与判定口径' }
  }
  const item = NAV_ITEMS.find((nav) => pathname === nav.path || pathname.startsWith(`${nav.path}/`))
  if (item) {
    return { title: item.label, subtitle: item.description }
  }
  return { title: 'IPCheck 节点体检台', subtitle: '给自己电脑上的订阅做体检' }
}
