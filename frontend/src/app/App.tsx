import { useEffect } from 'react'
import { BrowserRouter, Navigate, Route, Routes, useNavigate } from 'react-router-dom'
import { AppProviders } from './providers'
import { AppShell } from './AppShell'
import { OverviewPage } from '../pages/OverviewPage'
import { NodesPage } from '../pages/NodesPage'
import { RunsPage } from '../pages/RunsPage'
import { TrendsPage } from '../pages/TrendsPage'
import { RecommendPage } from '../pages/RecommendPage'
import { ExportPage } from '../pages/ExportPage'
import { SettingsPage } from '../pages/SettingsPage'
import { NotFoundPage } from '../pages/NotFoundPage'

export function AppRoutes() {
  return (
    <Routes>
      <Route element={<AppShell />}>
        <Route index element={<Navigate to="/overview" replace />} />
        <Route path="overview" element={<OverviewPage />} />
        <Route path="nodes" element={<NodesPage />} />
        <Route path="runs" element={<RunsPage />} />
        <Route path="trends" element={<TrendsPage />} />
        <Route path="recommend" element={<RecommendPage />} />
        <Route path="export" element={<ExportPage />} />
        <Route path="settings" element={<Navigate to="/settings/subscriptions" replace />} />
        <Route path="settings/:tab" element={<SettingsPage />} />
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

export function App() {
  return (
    <AppProviders>
      <BrowserRouter>
        <TrayNavigationBridge />
        <AppRoutes />
      </BrowserRouter>
    </AppProviders>
  )
}
