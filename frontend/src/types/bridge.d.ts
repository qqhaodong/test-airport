import type { AppConfig, AppInfo, EngineState } from '@ipcheck/contracts'

/** preload 暴露给渲染层的全部能力；不暴露 ipcRenderer 本体。 */
export interface IpCheckBridge {
  getConfig: () => Promise<AppConfig>
  getEngineState: () => Promise<EngineState>
  onEngineState: (listener: (state: EngineState) => void) => () => void
  /**
   * 手动重试启动本地引擎（主进程重新 spawn）。
   * 旧版 preload 没有这个方法，调用方必须容忍 undefined。
   */
  retryEngine?: () => Promise<EngineState>
  /** 托盘菜单切页；主进程已按白名单过滤，这里拿到的都是产品内固定路由。 */
  onNavigate?: (listener: (path: string) => void) => () => void
  windowControl: (action: 'minimize' | 'maximize' | 'close') => Promise<void>
  openExternal: (url: string) => Promise<boolean>
  revealPath: (path: string) => Promise<boolean>
  getAppInfo: () => Promise<AppInfo>
  /**
   * 退出整个应用（主进程 app.quit()，复用既有退出确认与引擎清理）。
   * 旧版 preload 没有这个方法，调用方必须容忍 undefined。
   */
  quitApp?: () => Promise<void>
}

declare global {
  interface Window {
    ipcheck?: IpCheckBridge
  }
}

export {}
