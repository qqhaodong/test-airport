import { describe, expect, it, vi } from 'vitest'

/**
 * preload 暴露的 quitApp：只转发到固定通道 app:quit，不带任何参数，
 * 也不暴露 ipcRenderer 本体（渲染层拿不到通用 invoke）。
 */

const mocks = vi.hoisted(() => ({
  exposed: new Map<string, unknown>(),
  invoke: vi.fn(async () => undefined),
}))

vi.mock('electron', () => ({
  contextBridge: {
    exposeInMainWorld: (key: string, api: unknown) => {
      mocks.exposed.set(key, api)
    },
  },
  ipcRenderer: {
    invoke: (...args: unknown[]) => mocks.invoke(...(args as [])),
    on() {},
    removeListener() {},
  },
}))

await import('./index')

describe('preload 退出桥接', () => {
  it('quitApp 只调用固定通道 app:quit，且不透传参数', async () => {
    const bridge = mocks.exposed.get('ipcheck') as Record<string, unknown>
    expect(typeof bridge.quitApp).toBe('function')
    // 白名单之外的能力不出现在桥上
    expect(bridge).not.toHaveProperty('invoke')
    expect(bridge).not.toHaveProperty('ipcRenderer')

    await (bridge.quitApp as (...args: unknown[]) => Promise<void>)('ignored-arg')
    expect(mocks.invoke).toHaveBeenCalledTimes(1)
    expect(mocks.invoke).toHaveBeenCalledWith('app:quit')
  })
})
