import { NavLink, Outlet, useLocation, useNavigate } from 'react-router-dom'
import { Banner, Button, IconNodes, IconPlay, SegmentedControl, cx } from '@ipcheck/ui'
import { useEngine } from '../api/engine-context'
import { GuideHost, useGuideHost } from '../components/guide-host'
import { ModalLayersProvider, useOpenModalCount } from './modal-layers'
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

/** 壳层同时是模态层登记表的宿主：整窗模态都挂在它下面，背景隔离由它统一持有。 */
export function AppShell() {
  return (
    <ModalLayersProvider>
      <AppShellFrame />
    </ModalLayersProvider>
  )
}

function AppShellFrame() {
  const location = useLocation()
  const navigate = useNavigate()
  const identity = pageIdentity(location.pathname)
  const { preference, setPreference } = useTheme()
  const { config, meta, status, error, canRetry, refresh, retryEngine } = useEngine()
  const exitUnconfirmed = error?.includes('目前无法确认它已停止') ?? false
  const revealEngineLogs = () => {
    if (config?.logsDir) void window.ipcheck?.revealPath(config.logsDir)
  }
  const isMac = config?.platform === 'darwin'
  const guide = useGuideHost()
  const openLayers = useOpenModalCount()
  // 整窗模态层（首检引导、节点详情抽屉…）打开时它就是整个窗口：背景整体 inert，键盘到不了、
  // 读屏读不到。壳层是背景隔离的唯一属主：只要还有任一层打开，关闭其中一层也不会撤掉
  // 其余层仍然需要的隔离。
  const background = guide.open || openLayers > 0 ? { inert: true, 'aria-hidden': true } : {}

  return (
    <div className="app-shell">
      <a className="app-skip-link" href="#main-content" {...background}>
        跳到主要内容
      </a>

      <header className={cx('app-titlebar', isMac && 'app-titlebar--mac')} {...background}>
        <div className="app-titlebar__drag">
          <span className="app-titlebar__title">{identity.title}</span>
        </div>
        <div className="app-titlebar__actions">
          <SegmentedControl
            ariaLabel="外观"
            size="sm"
            options={THEME_OPTIONS}
            value={preference}
            onChange={(value) => setPreference(value as ThemePreference)}
          />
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

          <div className="app-sidebar__footer">
            {/* 全局「新建检查」入口：与托盘、应用菜单 Cmd+N 同一条流程。 */}
            <Button
              variant="primary"
              block
              iconLeft={<IconPlay size={13} />}
              onClick={() => navigate('/runs')}
            >
              新建检查
            </Button>
            {/* 引擎状态只在这里常驻展示一处；异常时顶部横幅提供恢复动作。 */}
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
              {status !== 'ready' && canRetry && (
                <button type="button" className="app-link-button" onClick={() => void retryEngine()}>
                  重试引擎
                </button>
              )}
              {status !== 'ready' && !canRetry && (
                <button type="button" className="app-link-button" onClick={refresh}>
                  刷新引擎状态
                </button>
              )}
              {exitUnconfirmed && config?.logsDir && (
                <button type="button" className="app-link-button" onClick={revealEngineLogs}>
                  查看引擎日志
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
                title={exitUnconfirmed ? '本地引擎退出超时' : '本地引擎未连接'}
                description={
                  error ??
                  '界面可以浏览，但订阅、检查与导出都不可用。请重试，或查看日志定位引擎启动失败的原因。'
                }
                actions={
                  <div className="app-engine-recovery-actions">
                    {canRetry && (
                      <Button size="sm" onClick={() => void retryEngine()}>
                        重试启动本地服务
                      </Button>
                    )}
                    {exitUnconfirmed && config?.logsDir && (
                      <Button size="sm" variant="secondary" onClick={revealEngineLogs}>
                        查看引擎日志
                      </Button>
                    )}
                    {!canRetry && <span>确认引擎退出前，启动已暂停。</span>}
                  </div>
                }
              />
            )}
            <Outlet />
          </div>
        </main>
      </div>

      {/* 常驻引导宿主：挂在背景四块之外（它们 inert 时引导本身仍可操作），
          任何页面都能「重新打开引导」并真正看到全窗引导。 */}
      <GuideHost
        open={guide.open}
        onFinish={() => {
          navigate('/overview')
          guide.finish()
        }}
        onDefer={() => {
          navigate('/overview')
          guide.defer()
        }}
      />
    </div>
  )
}
