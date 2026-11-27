import { act, renderHook, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AppConfig, EngineMeta, EngineState } from '@ipcheck/contracts'
import { DEFAULT_THRESHOLDS } from '@ipcheck/contracts'
import { EngineProvider, useEngine } from './engine-context'
import { resetRequestTimeout, resetRuntimeConfig, setRequestTimeoutMs } from './client'
import type { IpCheckBridge } from '../types/bridge'

/**
 * Provider 级确定性时序矩阵：配置空/非空 × 快照/事件先后 × 首个 ready 无后续事件 ×
 * 重启换端口 × 旧实例迟到响应。
 *
 * 每个用例都用「手动 resolve 的 promise」把时序钉死，不依赖真实计时器；
 * 目标是把初始快照与事件收敛到同一个状态接收入口，而不是在快照分支上打补丁。
 */

function makeMeta(overrides: Partial<EngineMeta> = {}): EngineMeta {
  return {
    version: '0.1.0',
    apiVersion: 'v1',
    platform: 'darwin',
    arch: 'arm64',
    goVersion: 'go1.26.2',
    dev: true,
    startedAt: '2026-11-05T00:00:00+08:00',
    uptimeMs: 1000,
    state: 'ready',
    capabilities: {
      subscriptions: true,
      checks: true,
      trends: false,
      recommendations: false,
      exports: false,
      scheduler: false,
      distribution: false,
    },
    counts: { subscriptions: 2, nodes: 5, runs: 1 },
    thresholds: { ...DEFAULT_THRESHOLDS },
    runtime: { dataDir: '/tmp/ipcheck/data', logLevel: 'info', maxNodeConcurrency: 4 },
    ...overrides,
  }
}

function deferred<T>() {
  let resolve: (value: T) => void = () => {}
  let reject: (reason?: unknown) => void = () => {}
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

/**
 * 确定性同步屏障：让出到宏任务边界，把当前 Promise/await 链全部排空后再断言。
 * 这里不用「固定 sleep N 毫秒」当顺序证据——那只是在赌时序，不是屏障。
 */
function settle(): Promise<void> {
  return new Promise<void>((resolve) => {
    setImmediate(resolve)
  })
}

function createBridge(initial: { config: AppConfig; engineState: EngineState }) {
  let config = initial.config
  const listeners = new Set<(next: EngineState) => void>()
  const bridge: IpCheckBridge = {
    getConfig: vi.fn(async () => config),
    getEngineState: vi.fn(async () => initial.engineState),
    onEngineState: vi.fn((listener: (next: EngineState) => void) => {
      listeners.add(listener)
      return () => listeners.delete(listener)
    }),
    windowControl: vi.fn(async () => undefined),
    openExternal: vi.fn(async () => true),
    revealPath: vi.fn(async () => true),
    getAppInfo: vi.fn(async () => ({
      appVersion: '0.1.0',
      electronVersion: '45.2.2',
      platform: 'darwin',
      arch: 'arm64',
    })),
  }
  return {
    bridge,
    setConfig: (next: AppConfig) => {
      config = next
    },
    emitState: (next: EngineState) => {
      for (const listener of listeners) listener(next)
    },
  }
}

const configA: AppConfig = {
  apiBase: 'http://127.0.0.1:8787',
  token: 'token-a',
  platform: 'darwin',
  appVersion: '0.1.0',
  logsDir: '/tmp/ipcheck/logs',
  engineMode: 'managed',
}

const emptyConfig: AppConfig = { ...configA, apiBase: '', token: '' }

function wrapper() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false } },
  })
  return ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={client}>
      <EngineProvider>{children}</EngineProvider>
    </QueryClientProvider>
  )
}

const fetchMock = vi.fn()

beforeEach(() => {
  resetRuntimeConfig()
  resetRequestTimeout()
  fetchMock.mockReset()
  vi.stubGlobal('fetch', fetchMock)
})

afterEach(() => {
  resetRequestTimeout()
  vi.unstubAllGlobals()
})

describe('关键回归：空配置 + 首个有效 ready 快照 + 无后续事件', () => {
  it('快照到达后必须重取配置并拿到当前 meta 恢复 ready，而不是永久 unavailable', async () => {
    const snapshot = deferred<EngineState>()
    let configCalls = 0
    const harness = createBridge({
      config: emptyConfig,
      engineState: { status: 'starting', restarts: 0 },
    })
    window.ipcheck = {
      ...harness.bridge,
      getEngineState: vi.fn(() => snapshot.promise),
      getConfig: vi.fn(async () => {
        configCalls += 1
        return configCalls === 1 ? emptyConfig : configA
      }),
    }
    fetchMock.mockImplementation(async (url: string) => ({
      ok: true,
      status: 200,
      json: async () =>
        makeMeta({ runtime: { ...makeMeta().runtime, dataDir: String(url) } }),
    }))

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })

    // 空配置先被缓存：界面先如实显示不可用，且不会发出任何请求
    await waitFor(() => expect(result.current.status).toBe('unavailable'))
    expect(configCalls).toBe(1)
    expect(fetchMock).not.toHaveBeenCalled()

    // 快照此刻才返回，内容是 ready，且此后没有任何生命周期事件
    snapshot.resolve({ status: 'ready', restarts: 0 })

    await waitFor(() => expect(result.current.status).toBe('ready'))
    expect(result.current.config?.apiBase).toBe(configA.apiBase)
    expect(result.current.meta?.capabilities.checks).toBe(true)
    expect(fetchMock.mock.calls.at(-1)?.[0]).toBe(`${configA.apiBase}/api/v1/meta`)
    expect(configCalls).toBeGreaterThanOrEqual(2)
  })
})

describe('统一入口：快照与事件行为一致', () => {
  it('非空配置 + 有效 ready 快照 + 无事件：与事件路径一样重取一次配置', async () => {
    const snapshot = deferred<EngineState>()
    let configCalls = 0
    const harness = createBridge({
      config: configA,
      engineState: { status: 'starting', restarts: 0 },
    })
    window.ipcheck = {
      ...harness.bridge,
      getEngineState: vi.fn(() => snapshot.promise),
      getConfig: vi.fn(async () => {
        configCalls += 1
        return configA
      }),
    }
    fetchMock.mockResolvedValue({ ok: true, status: 200, json: async () => makeMeta() })

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })
    await waitFor(() => expect(configCalls).toBe(1))

    snapshot.resolve({ status: 'ready', restarts: 0 })

    await waitFor(() => expect(result.current.status).toBe('ready'))
    await waitFor(() => expect(configCalls).toBe(2))
  })

  it('事件先到、快照后到：过期快照不得把 unavailable 拉回 ready', async () => {
    const snapshot = deferred<EngineState>()
    const harness = createBridge({
      config: configA,
      engineState: { status: 'ready', restarts: 0 },
    })
    window.ipcheck = { ...harness.bridge, getEngineState: vi.fn(() => snapshot.promise) }
    fetchMock.mockResolvedValue({ ok: true, status: 200, json: async () => makeMeta() })

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })
    await waitFor(() => expect(result.current.status).toBe('ready'))

    harness.emitState({ status: 'unavailable', restarts: 1, detail: '引擎退出' })
    await waitFor(() => expect(result.current.status).toBe('unavailable'))

    await act(async () => {
      snapshot.resolve({ status: 'ready', restarts: 0 })
      await settle()
    })

    expect(result.current.status).toBe('unavailable')
    expect(result.current.meta).toBeNull()
    expect(result.current.hasCapability('checks')).toBe(false)
  })

  it('快照先到、事件后到：事件如实覆盖为 unavailable 且清空能力', async () => {
    const harness = createBridge({
      config: configA,
      engineState: { status: 'ready', restarts: 0 },
    })
    window.ipcheck = harness.bridge
    fetchMock.mockResolvedValue({ ok: true, status: 200, json: async () => makeMeta() })

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })
    await waitFor(() => expect(result.current.status).toBe('ready'))

    harness.emitState({ status: 'unavailable', restarts: 1, detail: '引擎退出' })

    await waitFor(() => expect(result.current.status).toBe('unavailable'))
    expect(result.current.meta).toBeNull()
    expect(result.current.hasCapability('checks')).toBe(false)
  })

  it('重复的 ready 事件不得重复失效配置', async () => {
    const snapshot = deferred<EngineState>()
    let configCalls = 0
    const harness = createBridge({
      config: configA,
      engineState: { status: 'starting', restarts: 0 },
    })
    window.ipcheck = {
      ...harness.bridge,
      getEngineState: vi.fn(() => snapshot.promise),
      getConfig: vi.fn(async () => {
        configCalls += 1
        return configA
      }),
    }
    fetchMock.mockResolvedValue({ ok: true, status: 200, json: async () => makeMeta() })

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })

    harness.emitState({ status: 'ready', restarts: 0 })
    await waitFor(() => expect(result.current.status).toBe('ready'))
    const afterFirstReady = configCalls

    await act(async () => {
      harness.emitState({ status: 'ready', restarts: 0 })
      await settle()
    })

    expect(configCalls).toBe(afterFirstReady)
    expect(result.current.status).toBe('ready')
  })

  it('断连 → 重启到新端口：使用新地址与新令牌恢复', async () => {
    const harness = createBridge({
      config: configA,
      engineState: { status: 'ready', restarts: 0 },
    })
    window.ipcheck = harness.bridge
    fetchMock.mockImplementation(async (url: string) => ({
      ok: true,
      status: 200,
      json: async () =>
        makeMeta({ runtime: { ...makeMeta().runtime, dataDir: String(url) } }),
    }))

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })
    await waitFor(() => expect(result.current.status).toBe('ready'))

    harness.emitState({ status: 'restarting', restarts: 1, detail: '引擎退出，1 秒后重启' })
    await waitFor(() => expect(result.current.status).toBe('restarting'))
    expect(result.current.meta).toBeNull()

    harness.setConfig({ ...configA, apiBase: 'http://127.0.0.1:8899', token: 'token-b' })
    harness.emitState({ status: 'ready', restarts: 1 })

    await waitFor(() => expect(result.current.status).toBe('ready'))
    const urls = fetchMock.mock.calls.map((call) => call[0] as string)
    const headers = fetchMock.mock.calls.map((call) => (call[1] as RequestInit).headers as Headers)
    expect(urls.at(-1)).toBe('http://127.0.0.1:8899/api/v1/meta')
    expect(headers.at(-1)?.get('Authorization')).toBe('Bearer token-b')
    expect(result.current.meta?.runtime.dataDir).toBe('http://127.0.0.1:8899/api/v1/meta')
  })
})

describe('meta 响应挂起：绝不能提前 ready', () => {
  it('快照 ready 已到但 meta 响应被挂起：状态停留在连接中，meta 与能力为空', async () => {
    let resolveJson: (value: unknown) => void = () => {}
    const jsonPending = new Promise<unknown>((resolve) => {
      resolveJson = resolve
    })
    const harness = createBridge({
      config: configA,
      engineState: { status: 'ready', restarts: 0 },
    })
    window.ipcheck = harness.bridge
    fetchMock.mockResolvedValue({ ok: true, status: 200, json: () => jsonPending })

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalled())

    // 快照已到达（引擎自报 ready），但本次 meta 尚未成功：不得提前 ready
    expect(result.current.status).not.toBe('ready')
    expect(result.current.status).toBe('starting')
    expect(result.current.meta).toBeNull()
    expect(result.current.hasCapability('checks')).toBe(false)

    await act(async () => {
      resolveJson(makeMeta())
      await settle()
    })
    await waitFor(() => expect(result.current.status).toBe('ready'))
    expect(result.current.meta?.counts.nodes).toBe(5)
    expect(result.current.hasCapability('checks')).toBe(true)
  })

  it('ready 事件先到但 meta 响应被挂起：同样不得提前 ready', async () => {
    let resolveJson: (value: unknown) => void = () => {}
    const jsonPending = new Promise<unknown>((resolve) => {
      resolveJson = resolve
    })
    const pendingSnapshot = new Promise<EngineState>(() => {})
    const harness = createBridge({
      config: configA,
      engineState: { status: 'starting', restarts: 0 },
    })
    window.ipcheck = { ...harness.bridge, getEngineState: vi.fn(() => pendingSnapshot) }
    fetchMock.mockResolvedValue({ ok: true, status: 200, json: () => jsonPending })

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })

    await act(async () => {
      harness.emitState({ status: 'ready', restarts: 0 })
      await settle()
    })
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalled())

    expect(result.current.status).toBe('starting')
    expect(result.current.meta).toBeNull()
    expect(result.current.hasCapability('checks')).toBe(false)

    await act(async () => {
      resolveJson(makeMeta())
      await settle()
    })
    await waitFor(() => expect(result.current.status).toBe('ready'))
    expect(result.current.hasCapability('checks')).toBe(true)
  })
})

describe('meta 请求超时失败与再恢复（走产品真实超时，不手工抛 AbortError）', () => {
  it('meta 挂起：先停在连接中，产品超时后转 unavailable 且能力清空；迟到响应体不得复活；重启后恢复', async () => {
    // 这是产品真实超时配置，不是测试里的固定 sleep：断言顺序由「fetch 永不返回」
    // 这个屏障保证，时间只负责让产品自己的计时器到点。
    setRequestTimeoutMs(120)
    let releaseHang: (value: unknown) => void = () => {}
    fetchMock.mockImplementationOnce(async () => ({
      ok: true,
      status: 200,
      json: () =>
        new Promise<unknown>((resolve) => {
          releaseHang = resolve
        }),
    }))
    fetchMock.mockResolvedValue({ ok: true, status: 200, json: async () => makeMeta() })

    const harness = createBridge({
      config: configA,
      engineState: { status: 'ready', restarts: 0 },
    })
    window.ipcheck = harness.bridge

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalled())

    // 屏障：请求既没有响应头，也没有响应体，任何微任务推进都不可能产生数据
    await act(async () => {
      await settle()
    })
    expect(result.current.status).toBe('starting')
    expect(result.current.meta).toBeNull()
    expect(result.current.hasCapability('checks')).toBe(false)

    // 产品计时器到点后必须自己结束这次等待，而不是永久停在 starting
    await waitFor(() => expect(result.current.status).toBe('unavailable'))
    expect(result.current.meta).toBeNull()
    expect(result.current.hasCapability('checks')).toBe(false)

    // 迟到的响应体不得把状态拉回 ready
    await act(async () => {
      releaseHang(makeMeta())
      await settle()
    })
    expect(result.current.status).toBe('unavailable')
    expect(result.current.meta).toBeNull()

    // 引擎重启后走统一入口重新拉配置与 meta
    await act(async () => {
      harness.emitState({ status: 'restarting', restarts: 1 })
      await settle()
    })
    await act(async () => {
      harness.emitState({ status: 'ready', restarts: 1 })
      await settle()
    })

    await waitFor(() => expect(result.current.status).toBe('ready'))
    expect(result.current.hasCapability('checks')).toBe(true)
  })
})

describe('并发与迟到响应', () => {
  it('旧实例的响应体迟到：不得覆盖新实例的 meta', async () => {
    const oldBody = deferred<unknown>()
    fetchMock.mockImplementation(async (url: string) => {
      if (url.startsWith('http://127.0.0.1:8787')) {
        return { ok: true, status: 200, json: () => oldBody.promise }
      }
      return {
        ok: true,
        status: 200,
        json: async () =>
          makeMeta({ runtime: { ...makeMeta().runtime, dataDir: 'http://127.0.0.1:8899' } }),
      }
    })
    const harness = createBridge({
      config: configA,
      engineState: { status: 'ready', restarts: 0 },
    })
    window.ipcheck = harness.bridge

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })
    await vi.waitFor(() =>
      expect(fetchMock).toHaveBeenCalledWith(
        'http://127.0.0.1:8787/api/v1/meta',
        expect.anything(),
      ),
    )
    expect(result.current.status).not.toBe('ready')

    harness.setConfig({ ...configA, apiBase: 'http://127.0.0.1:8899', token: 'token-b' })
    harness.emitState({ status: 'restarting', restarts: 1 })
    harness.emitState({ status: 'ready', restarts: 1 })

    await waitFor(() => expect(result.current.status).toBe('ready'))
    expect(result.current.meta?.runtime.dataDir).toBe('http://127.0.0.1:8899')

    await act(async () => {
      oldBody.resolve(
        makeMeta({ runtime: { ...makeMeta().runtime, dataDir: 'http://127.0.0.1:8787' } }),
      )
      await settle()
    })

    expect(result.current.meta?.runtime.dataDir).toBe('http://127.0.0.1:8899')
    expect(result.current.status).toBe('ready')
  })
})
