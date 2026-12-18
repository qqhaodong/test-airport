import { useEffect, useLayoutEffect } from 'react'
import { BrowserRouter, Navigate, Route, Routes, useNavigate } from 'react-router-dom'
import { AppProviders } from './providers'
import { AppShell } from './AppShell'
import { lazyChunk } from './lazy-chunk'
import { RoutePage } from './route-page'
import { restoreFocusAfterClose } from './focus-target'
import { OverviewPage } from '../pages/OverviewPage'
import { NotFoundPage } from '../pages/NotFoundPage'

/*
 * 默认首屏（概览）与壳层、Provider、路由、托盘接线同步加载；其余一级页面各自一个按需
 * 加载块，第一次进入时才取（等待与失败只占 Outlet，见 route-page）。
 */
const nodesPage = lazyChunk(() => import('../pages/NodesPage').then((module) => module.NodesPage))
const runsPage = lazyChunk(() => import('../pages/RunsPage').then((module) => module.RunsPage))
const trendsPage = lazyChunk(() => import('../pages/TrendsPage').then((module) => module.TrendsPage))
const recommendPage = lazyChunk(() =>
  import('../pages/RecommendPage').then((module) => module.RecommendPage),
)
const exportPage = lazyChunk(() => import('../pages/ExportPage').then((module) => module.ExportPage))
const settingsPage = lazyChunk(() =>
  import('../pages/SettingsPage').then((module) => module.SettingsPage),
)

export function AppRoutes() {
  return (
    <Routes>
      <Route element={<AppShell />}>
        <Route index element={<Navigate to="/overview" replace />} />
        <Route path="overview" element={<OverviewPage />} />
        <Route path="nodes" element={<RoutePage chunk={nodesPage} />} />
        <Route path="runs" element={<RoutePage chunk={runsPage} />} />
        <Route path="trends" element={<RoutePage chunk={trendsPage} />} />
        <Route path="recommend" element={<RoutePage chunk={recommendPage} />} />
        <Route path="export" element={<RoutePage chunk={exportPage} />} />
        <Route path="settings" element={<Navigate to="/settings/subscriptions" replace />} />
        <Route path="settings/:tab" element={<RoutePage chunk={settingsPage} />} />
        <Route path="*" element={<NotFoundPage />} />
      </Route>
    </Routes>
  )
}

/**
 * 托盘菜单的「偏好设置 / 最近一次报告」需要把窗口带到对应页面。
 * 主进程只发固定路由，这里再做一次防御：拿不到 bridge 就什么都不做。
 */
function TrayNavigationBridge() {
  const navigate = useNavigate()
  useEffect(() => {
    const unsubscribe = window.ipcheck?.onNavigate?.((path) => navigate(path))
    return () => unsubscribe?.()
  }, [navigate])
  return null
}

export function RoutedApp({ handoff }: { handoff?: 'defer' | 'finish' | 'workspace' }) {
  useLayoutEffect(() => {
    if (handoff !== 'defer' && handoff !== 'finish') return
    const entry = handoff === 'defer' ? document.querySelector<HTMLElement>('[data-testid="first-run-entry-start"]') : null
    restoreFocusAfterClose(entry)
  }, [handoff])

  return (
    <BrowserRouter>
      <TrayNavigationBridge />
      <AppRoutes />
    </BrowserRouter>
  )
}

export function App() {
  return (
    <AppProviders>
      <RoutedApp />
    </AppProviders>
  )
}
