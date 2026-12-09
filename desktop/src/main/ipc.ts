import { BrowserWindow, app, ipcMain, shell } from 'electron'
import type { IpcMainInvokeEvent } from 'electron'
import { existsSync, realpathSync } from 'node:fs'
import path from 'node:path'
import type { AppConfig, AppInfo, EngineState } from '@ipcheck/contracts'
import type { EngineSupervisor } from './engine'
import {
  IPC,
  assertAllowedInvokeChannel,
  isSafeExternalUrl,
  isTrustedRendererUrl,
  isWindowAction,
} from '../shared/ipc-contract'
import type { InvokeChannel } from '../shared/ipc-contract'

export interface IpcDeps {
  supervisor: EngineSupervisor
  devServerUrl?: string
  revealRoots: string[]
}

function assertTrustedSender(event: IpcMainInvokeEvent, devServerUrl?: string): void {
  const frame = event.senderFrame
  if (!frame || event.sender.isDestroyed() || frame !== event.sender.mainFrame ||
      !isTrustedRendererUrl(frame.url, devServerUrl)) {
    throw new Error('拒绝来自非受信页面的 IPC 调用')
  }
}

function isInside(root: string, target: string): boolean {
  try {
    // 解析符号链接到真实路径，防止 root 内 symlink 指向外部
    const realRoot = realpathSync(root)
    const realTarget = realpathSync(target)
    return realTarget === realRoot || realTarget.startsWith(realRoot + path.sep)
  } catch {
    // 如果路径不存在或无法访问，拒绝（安全默认）
    return false
  }
}

type InvokeListener = (event: IpcMainInvokeEvent, ...args: unknown[]) => unknown

/** 注册前先做一次运行期通道校验，与 preload 侧构成双重检查。 */
function handle(channel: InvokeChannel, listener: InvokeListener): void {
  assertAllowedInvokeChannel(channel)
  ipcMain.handle(channel, listener)
}

/** 注册 preload 白名单对应的全部 invoke handler。 */
export function registerIpc(deps: IpcDeps): void {
  handle(IPC.getConfig, (event): AppConfig => {
    assertTrustedSender(event, deps.devServerUrl)
    return deps.supervisor.getConfig()
  })

  handle(IPC.getEngineState, (event): EngineState => {
    assertTrustedSender(event, deps.devServerUrl)
    return deps.supervisor.getState()
  })

  /**
   * 手动重试：引擎起不来（或恢复次数耗尽）时由用户触发。
   * 无参数、无返回值副作用 —— 真实结果通过 engineState 事件回到界面。
   */
  handle(IPC.retryEngine, async (event): Promise<EngineState> => {
    assertTrustedSender(event, deps.devServerUrl)
    await deps.supervisor.retry()
    return deps.supervisor.getState()
  })

  handle(IPC.windowControl, (event, action): void => {
    assertTrustedSender(event, deps.devServerUrl)
    if (!isWindowAction(action)) throw new Error('未知的窗口操作')
    const window = BrowserWindow.fromWebContents(event.sender)
    if (!window) return
    if (action === 'minimize') window.minimize()
    if (action === 'maximize') {
      if (window.isMaximized()) window.unmaximize()
      else window.maximize()
    }
    if (action === 'close') window.close()
  })

  handle(IPC.openExternal, async (event, url): Promise<boolean> => {
    assertTrustedSender(event, deps.devServerUrl)
    if (!isSafeExternalUrl(url)) return false
    await shell.openExternal(url)
    return true
  })

  handle(IPC.revealPath, (event, target): boolean => {
    assertTrustedSender(event, deps.devServerUrl)
    if (typeof target !== 'string' || target.length === 0 || target.length > 4096) return false
    if (!deps.revealRoots.some((root) => isInside(root, target))) return false
    if (!existsSync(target)) return false
    shell.showItemInFolder(path.resolve(target))
    return true
  })

  handle(IPC.getAppInfo, (event): AppInfo => {
    assertTrustedSender(event, deps.devServerUrl)
    return {
      appVersion: app.getVersion(),
      platform: process.platform,
      arch: process.arch,
      electronVersion: process.versions.electron,
    }
  })

  /**
   * 首检引导「关闭窗口」：退出整个应用，而不是只关 BrowserWindow 或收进托盘
   * （macOS 关掉最后一个窗口应用仍驻留，引导会在下次激活时又弹出来）。
   * 只调用 app.quit()：before-quit 里既有的「运行中检查确认 → 托盘销毁 → 停引擎」
   * 清理链原样复用，这里不重复实现，也不接受任何参数。
   */
  handle(IPC.quitApp, (event): void => {
    assertTrustedSender(event, deps.devServerUrl)
    app.quit()
  })
}
