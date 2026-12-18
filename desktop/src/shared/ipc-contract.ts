/**
 * 主进程、preload 与测试共享的 IPC 边界定义。
 * 这里不依赖 node 内置模块：sandbox 下的 preload 只能使用受限 require。
 */
export const IPC = {
  getConfig: 'app:config',
  getEngineState: 'app:engine-state:get',
  engineState: 'app:engine-state',
  retryEngine: 'app:engine:retry',
  navigate: 'app:navigate',
  windowControl: 'app:windowControl',
  openExternal: 'app:openExternal',
  revealPath: 'app:revealPath',
  getAppInfo: 'app:info',
  /** 首检引导「关闭窗口」：退出整个应用（无参数），复用 before-quit 清理链。 */
  quitApp: 'app:quit',
} as const

export const INVOKE_CHANNELS = [
  IPC.getConfig,
  IPC.getEngineState,
  IPC.retryEngine,
  IPC.windowControl,
  IPC.openExternal,
  IPC.revealPath,
  IPC.getAppInfo,
  IPC.quitApp,
] as const

export type InvokeChannel = (typeof INVOKE_CHANNELS)[number]

export function isAllowedInvokeChannel(channel: string): channel is InvokeChannel {
  return (INVOKE_CHANNELS as readonly string[]).includes(channel)
}

/**
 * 运行期二次校验：preload 与主进程在真正 invoke / handle 之前各校一次。
 * 白名单只在编译期起作用，运行期仍需可执行的守卫，避免后续改动把任意通道透传出去。
 */
export function assertAllowedInvokeChannel(channel: string): void {
  if (!isAllowedInvokeChannel(channel)) {
    throw new Error(`拒绝非白名单 IPC 通道：${String(channel).slice(0, 64)}`)
  }
}

const WINDOW_ACTIONS = ['minimize', 'maximize', 'close'] as const

export type WindowAction = (typeof WINDOW_ACTIONS)[number]

export function isWindowAction(value: unknown): value is WindowAction {
  return typeof value === 'string' && (WINDOW_ACTIONS as readonly string[]).includes(value)
}

export function isSafeExternalUrl(value: unknown): value is string {
  if (typeof value !== 'string') return false
  const trimmed = value.trim()
  if (!trimmed || trimmed.length > 2048) return false
  try {
    const url = new URL(trimmed)
    return url.protocol === 'https:' && url.username === '' && url.password === ''
  } catch {
    return false
  }
}

const LOOPBACK_HOSTS = ['127.0.0.1', 'localhost', '[::1]']

/**
 * 托盘菜单能把窗口带到某个页面，但只允许产品自己的一级路由与设置分页。
 *
 * 托盘是主进程驱动的入口，渲染层拿到的是一个字符串；不做白名单就等于
 * 给主进程开了一条「往渲染层塞任意路径」的路，所以这里按前缀精确匹配。
 */
const APP_ROUTES = [
  '/overview',
  '/nodes',
  '/runs',
  '/trends',
  '/recommend',
  '/export',
] as const

const SETTINGS_TAB_ROUTES = [
  '/settings/subscriptions',
  '/settings/schedule',
  '/settings/runtime',
  '/settings/endpoints',
  '/settings/scoring',
  '/settings/cache',
  '/settings/security',
] as const

export const ALLOWED_APP_ROUTES = [...APP_ROUTES, ...SETTINGS_TAB_ROUTES] as const

export type AppRoute = (typeof ALLOWED_APP_ROUTES)[number]

export function isAllowedAppRoute(value: unknown): value is AppRoute {
  return typeof value === 'string' && (ALLOWED_APP_ROUTES as readonly string[]).includes(value)
}

/** 开发态地址只接受回环的 http(s) 来源，且不允许内嵌凭据。 */
function parseDevOrigin(devServerUrl: string): URL | null {
  let parsed: URL
  try {
    parsed = new URL(devServerUrl)
  } catch {
    return null
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') return null
  if (parsed.username !== '' || parsed.password !== '') return null
  if (!LOOPBACK_HOSTS.includes(parsed.hostname)) return null
  return parsed
}

/**
 * 只允许 app://ipcheck 与开发态 Vite 地址成为可交互的渲染页面。
 *
 * 开发态必须**按 origin 精确比较**协议、主机与端口：
 * `startsWith` 会把 `http://127.0.0.1:51730`、`http://127.0.0.1:5173.evil.com`
 * 这类伪装来源当成可信页面，进而放行 IPC。
 */
export function isTrustedRendererUrl(url: string, devServerUrl?: string): boolean {
  let parsed: URL
  try {
    parsed = new URL(url)
  } catch {
    return false
  }
  if (parsed.username !== '' || parsed.password !== '') return false
  if (parsed.protocol === 'app:') return parsed.host === 'ipcheck'
  if (!devServerUrl) return false

  const dev = parseDevOrigin(devServerUrl)
  if (!dev) return false
  return parsed.protocol === dev.protocol && parsed.host === dev.host
}
