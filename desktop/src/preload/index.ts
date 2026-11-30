import { contextBridge, ipcRenderer } from 'electron'
import type { IpcRendererEvent } from 'electron'
import type { AppConfig, AppInfo, EngineState } from '@ipcheck/contracts'
import { IPC, assertAllowedInvokeChannel, isAllowedAppRoute } from '../shared/ipc-contract'

/**
 * 运行期二次校验后转发：即使有人把任意 channel 传到这里，也会在真正 invoke 前被拒绝。
 */
function invoke<T>(channel: string, ...args: unknown[]): Promise<T> {
  assertAllowedInvokeChannel(channel)
  return ipcRenderer.invoke(channel, ...args) as Promise<T>
}

/**
 * 只暴露白名单方法；不暴露 ipcRenderer 本体，也不接受任意 channel。
 */
const bridge = {
  getConfig: (): Promise<AppConfig> => invoke<AppConfig>(IPC.getConfig),
  getEngineState: (): Promise<EngineState> => invoke<EngineState>(IPC.getEngineState),
  /** 手动重试：让主进程重新拉起本地引擎（无参数，结果走状态事件）。 */
  retryEngine: (): Promise<EngineState> => invoke<EngineState>(IPC.retryEngine),
  onEngineState: (listener: (state: EngineState) => void): (() => void) => {
    const handler = (_event: IpcRendererEvent, state: EngineState) => listener(state)
    ipcRenderer.on(IPC.engineState, handler)
    return () => {
      ipcRenderer.removeListener(IPC.engineState, handler)
    }
  },
  /** 托盘菜单要求窗口切页；只转发布尔通过的固定路由（主进程侧同样白名单）。 */
  onNavigate: (listener: (path: string) => void): (() => void) => {
    const handler = (_event: IpcRendererEvent, path: unknown) => {
      if (typeof path === 'string' && isAllowedAppRoute(path)) listener(path)
    }
    ipcRenderer.on(IPC.navigate, handler)
    return () => {
      ipcRenderer.removeListener(IPC.navigate, handler)
    }
  },
  windowControl: (action: 'minimize' | 'maximize' | 'close'): Promise<void> =>
    invoke<void>(IPC.windowControl, action),
  openExternal: (url: string): Promise<boolean> => invoke<boolean>(IPC.openExternal, url),
  revealPath: (target: string): Promise<boolean> => invoke<boolean>(IPC.revealPath, target),
  getAppInfo: (): Promise<AppInfo> => invoke<AppInfo>(IPC.getAppInfo),
  /** 退出整个应用（无参数）：主进程校验来源后调用 app.quit()。 */
  quitApp: (): Promise<void> => invoke<void>(IPC.quitApp),
}

contextBridge.exposeInMainWorld('ipcheck', bridge)
