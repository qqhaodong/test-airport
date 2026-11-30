import { NavLink, Outlet, useLocation, useNavigate } from 'react-router-dom'
import {
  Banner,
  Button,
  EnginePill,
  IconNodes,
  IconPlay,
  IconRefresh,
  SegmentedControl,
  cx,
} from '@ipcheck/ui'
import { useEngine } from '../api/engine-context'
import { GuideHost, useGuideHost } from '../components/guide-host'
import { NAV_ITEMS, pageIdentity } from './nav'
import { useTheme } from './theme'
import type { ThemePreference } from './theme'

const ENGINE_LABEL = {
  ready: '引擎已就绪',
  starting: '引擎启动中',
  unavailable: '引擎不可用',
  restarting: '引擎重启中',
  stopped: '引擎已停止',
} as const

const THEME_OPTIONS = [
  { value: 'system', label: '自动' },
  { value: 'light', label: '浅色' },
  { value: 'dark', label: '深色' },
]

export function AppShell() {
  const location = useLocation()
  const navigate = useNavigate()
  const identity = pageIdentity(location.pathname)
  const { preference, setPreference } = useTheme()
  const { config, meta, status, error, refresh, retryEngine } = useEngine()
  const isMac = config?.platform === 'darwin'
  const guide = useGuideHost()
  // 首检引导打开时它就是整个窗口：背景四块整体 inert，键盘到不了、读屏读不到。
  const background = guide.open ? { inert: true, 'aria-hidden': true } : {}

  return (
    <div className="app-shell">
      <a className="app-skip-link" href="#main-content" {...background}>
        跳到主要内容
      </a>

      <header className={cx('app-titlebar', isMac && 'app-titlebar--mac')} {...background}>
        <div className="app-titlebar__drag">
          <span className="app-titlebar__title">{identity.title}</span>
          <span className="app-titlebar__subtitle">{identity.subtitle}</span>
        </div>
        <div className="app-titlebar__actions">
          <SegmentedControl
            ariaLabel="外观"
            size="sm"
            options={THEME_OPTIONS}
            value={preference}
            onChange={(value) => setPreference(value as ThemePreference)}
          />
          <button
            type="button"
            className="app-icon-button"
            onClick={refresh}
            aria-label="刷新引擎状态"
            title="刷新引擎状态"
          >
            <IconRefresh size={15} />
          </button>
          <EnginePill status={status} version={meta?.version} detail={error ?? undefined} />
        </div>
      </header>

      <div className="app-body" {...background}>
        <aside className="app-sidebar">
          <div className="app-brand">
            <span className="app-brand__mark" aria-hidden="true">
              <IconNodes size={16} />
            </span>
            <span className="app-brand__text">
              <span className="app-brand__name">IPCheck</span>
              <span className="app-brand__sub">节点体检台</span>
            </span>
          </div>

          <nav className="app-nav" aria-label="主导航">
            {NAV_ITEMS.map((item) => (
              <NavLink
                key={item.path}
                to={item.path}
                className={({ isActive }) => cx('app-nav__item', isActive && 'is-active')}
              >
                <item.icon size={18} />
                <span className="app-nav__label">{item.label}</span>
                <span className="app-nav__dot" aria-hidden="true" />
              </NavLink>
            ))}
          </nav>

          {/* 全局「新建检查」入口（Task 7）：与托盘、应用菜单 Cmd+N 同一条流程。 */}
          <div className="app-sidebar__actions">
            <Button
              variant="primary"
              size="sm"
              iconLeft={<IconPlay size={13} />}
              onClick={() => navigate('/runs')}
            >
              新建检查
            </Button>
          </div>

          <div className="app-sidebar__footer">
            <div className="app-engine-card" data-status={status}>
              <div className="app-engine-card__row">
                <span className="app-engine-card__dot" aria-hidden="true" />
                <span className="app-engine-card__label">{ENGINE_LABEL[status]}</span>
                <span className="app-engine-card__version mono">{meta?.version ?? '—'}</span>
              </div>
              <p className="app-engine-card__meta">
                {status === 'ready'
                  ? `${meta?.platform ?? 'macOS'} · ${meta?.arch ?? ''} · 本地回环`
                  : (error ?? '正在连接本地 Go 引擎')}
              </p>
              {status !== 'ready' && (
                <button type="button" className="app-link-button" onClick={refresh}>
                  重新连接
                </button>
              )}
            </div>
          </div>
        </aside>

        <main className="app-main" id="main-content">
          <div className="app-canvas">
            {status === 'unavailable' && (
              <Banner
                className="app-global-banner"
                tone="danger"
                title="本地引擎未连接"
                description={
                  error ??
                  '界面可以浏览，但订阅、检查与导出都不可用。请重试，或查看日志定位引擎启动失败的原因。'
                }
                actions={
                  <Button size="sm" onClick={() => void retryEngine()}>
                    重试启动本地服务
                  </Button>
                }
              />
            )}
            <Outlet />
          </div>
        </main>
      </div>

      {/* 底部状态条（Task 12 外壳基线 ~40pt）：只读呈现引擎状态与隐私口径，
          内容全部来自既有状态，不引入新数据、新入口或新行为。 */}
      <footer className="app-statusbar" {...background}>
        <span className="app-statusbar__engine" data-status={status}>
          <span className="app-statusbar__dot" aria-hidden="true" />
          {ENGINE_LABEL[status]}
          {meta?.version ? (
            <span className="app-statusbar__version mono">v{meta.version}</span>
          ) : null}
        </span>
        <span className="app-statusbar__hint">数据只在本机 · 不上传、不埋点</span>
      </footer>

      {/* 常驻引导宿主：挂在背景四块之外（它们 inert 时引导本身仍可操作），
          任何页面都能「重新打开引导」并真正看到全窗引导。 */}
      <GuideHost open={guide.open} onFinish={guide.finish} />
    </div>
  )
}
