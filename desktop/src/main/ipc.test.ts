import { beforeEach, describe, expect, it, vi } from 'vitest'

/**
 * 首检「关闭窗口」的主进程侧行为：受信页面调用 → 只调 app.quit()。
 *
 * 要盯死的不是「函数被调过」，而是退出走的是**整个应用**的退出链：
 * 只关 BrowserWindow 或收进托盘，在 macOS 上应用会继续驻留，引导与引擎都还活着。
 * app.quit() 触发的 before-quit（运行中确认 → 托盘销毁 → 停引擎）由 index.ts 负责。
 */

type Listener = (event: unknown, ...args: unknown[]) => unknown

const mocks = vi.hoisted(() => ({
  handlers: new Map<string, Listener>(),
  quit: vi.fn(),
  windowClose: vi.fn(),
  windowHide: vi.fn(),
}))

vi.mock('electron', () => ({
  ipcMain: {
    handle: (channel: string, listener: Listener) => {
      mocks.handlers.set(channel, listener)
    },
  },
  app: {
    quit: () => mocks.quit(),
    getVersion: () => '0.1.0',
  },
  BrowserWindow: {
    fromWebContents: () => ({
      close: () => mocks.windowClose(),
      hide: () => mocks.windowHide(),
      minimize() {},
      isMaximized: () => false,
      maximize() {},
      unmaximize() {},
    }),
  },
  shell: { openExternal: async () => undefined, showItemInFolder() {} },
}))

import { registerIpc } from './ipc'
import { IPC } from '../shared/ipc-contract'

const DEV = 'http://127.0.0.1:5173'

function senderEvent(url: string) {
  return { senderFrame: { url }, sender: {} }
}

beforeEach(() => {
  mocks.handlers.clear()
  mocks.quit.mockReset()
  mocks.windowClose.mockReset()
  mocks.windowHide.mockReset()
  registerIpc({
    supervisor: {} as never,
    devServerUrl: DEV,
    revealRoots: [],
  })
})

describe('quitApp：受信退出桥接', () => {
  it('注册在白名单通道 app:quit 上', () => {
    expect(mocks.handlers.has(IPC.quitApp)).toBe(true)
  })

  it('受信页面调用：调用 app.quit()，不只关窗口、也不收进托盘', async () => {
    const handler = mocks.handlers.get(IPC.quitApp)
    await handler?.(senderEvent('app://ipcheck/overview'))
    expect(mocks.quit).toHaveBeenCalledTimes(1)
    expect(mocks.windowClose).not.toHaveBeenCalled()
    expect(mocks.windowHide).not.toHaveBeenCalled()
  })

  it('开发态 Vite 页面同样受信', async () => {
    const handler = mocks.handlers.get(IPC.quitApp)
    await handler?.(senderEvent(`${DEV}/overview`))
    expect(mocks.quit).toHaveBeenCalledTimes(1)
  })

  it('非受信页面调用被拒绝，应用不会退出', async () => {
    const handler = mocks.handlers.get(IPC.quitApp)
    expect(() => handler?.(senderEvent('https://example.com/phish'))).toThrow(/非受信页面/)
    expect(() => handler?.(senderEvent('http://127.0.0.1:51730/overview'))).toThrow(/非受信页面/)
    expect(mocks.quit).not.toHaveBeenCalled()
  })
})
