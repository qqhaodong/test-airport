import { act, renderHook, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AppConfig, EngineMeta, EngineState } from '@ipcheck/contracts'
import { DEFAULT_THRESHOLDS } from '@ipcheck/contracts'
import { EngineProvider, useEngine } from './engine-context'
import {
  apiRequest,
  getConfigGeneration,
  invalidateRuntimeConfig,
  loadConfig,
  resetRuntimeConfig,
  StaleEngineResponseError,
} from './client'
import type { IpCheckBridge } from '../types/bridge'

/**
 * 这些用例针对审查确认的真实缺陷：
 * 1) meta 有缓存时直接判 ready，盖过后续失败与生命周期事件；
 * 2) client 永久缓存 config，引擎重启换端口后无法恢复；
 * 3) 旧实例的迟到响应可能覆盖新实例状态。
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

function createBridge(initial: { config: AppConfig; engineState: EngineState }) {
  const state = { ...initial }
  const listeners = new Set<(next: EngineState) => void>()
  const bridge: IpCheckBridge = {
    getConfig: vi.fn(async () => state.config),
    getEngineState: vi.fn(async () => state.engineState),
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
      state.config = next
    },
    emitState: (next: EngineState) => {
      state.engineState = next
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
  fetchMock.mockReset()
  vi.stubGlobal('fetch', fetchMock)
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('引擎连接后的断连', () => {
  it('已 ready 后请求失败：不再显示 ready，旧能力不可用', async () => {
    const harness = createBridge({
      config: configA,
      engineState: { status: 'ready', restarts: 0 },
    })
    window.ipcheck = harness.bridge
    fetchMock.mockResolvedValue({
      ok: true,
      status: 200,
      json: async () => makeMeta(),
    })

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })
    await waitFor(() => expect(result.current.status).toBe('ready'))
    expect(result.current.meta?.counts.nodes).toBe(5)
    expect(result.current.hasCapability('checks')).toBe(true)

    // 引擎被杀：后续请求全部失败
    fetchMock.mockRejectedValue(new Error('ECONNREFUSED'))
    result.current.refresh()

    await waitFor(() => expect(result.current.status).not.toBe('ready'))
    expect(result.current.status).toBe('unavailable')
    expect(result.current.meta).toBeNull()
    expect(result.current.hasCapability('checks')).toBe(false)
  })

  it('生命周期事件报 unavailable 时即使 meta 仍可读到也不显示 ready', async () => {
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
    expect(result.current.error).toContain('引擎退出')
  })
})

describe('启动未就绪后的恢复', () => {
  it('初始 apiBase 为空 → unavailable；引擎就绪后重新取配置并恢复 ready', async () => {
    const harness = createBridge({
      config: { ...configA, apiBase: '', token: '' },
      engineState: { status: 'starting', restarts: 0 },
    })
    window.ipcheck = harness.bridge
    fetchMock.mockResolvedValue({ ok: true, status: 200, json: async () => makeMeta() })

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })
    await waitFor(() => expect(result.current.status).toBe('unavailable'))
    expect(fetchMock).not.toHaveBeenCalled()

    harness.setConfig(configA)
    harness.emitState({ status: 'ready', restarts: 0 })

    await waitFor(() => expect(result.current.status).toBe('ready'))
    expect(result.current.config?.apiBase).toBe(configA.apiBase)
    expect(fetchMock).toHaveBeenCalled()
  })
})

describe('引擎重启到新端口', () => {
  it('重新获取配置并使用新地址与新令牌查询', async () => {
    const harness = createBridge({
      config: configA,
      engineState: { status: 'ready', restarts: 0 },
    })
    window.ipcheck = harness.bridge
    fetchMock.mockImplementation(async (url: string) => ({
      ok: true,
      status: 200,
      json: async () => makeMeta({ runtime: { ...makeMeta().runtime, dataDir: url } }),
    }))

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })
    await waitFor(() => expect(result.current.status).toBe('ready'))
    expect(fetchMock.mock.calls[0]?.[0]).toBe('http://127.0.0.1:8787/api/v1/meta')

    // 崩溃 → 退避重启到另一个端口，令牌也换了
    harness.emitState({ status: 'restarting', restarts: 1, detail: '引擎退出，1 秒后重启' })
    await waitFor(() => expect(result.current.status).toBe('restarting'))

    harness.setConfig({ ...configA, apiBase: 'http://127.0.0.1:8899', token: 'token-b' })
    harness.emitState({ status: 'ready', restarts: 1 })

    await waitFor(() => expect(result.current.status).toBe('ready'))
    const urls = fetchMock.mock.calls.map((call) => call[0] as string)
    const headers = fetchMock.mock.calls.map((call) => (call[1] as RequestInit).headers as Headers)
    expect(urls.at(-1)).toBe('http://127.0.0.1:8899/api/v1/meta')
    expect(headers.at(-1)?.get('Authorization')).toBe('Bearer token-b')
  })
})

describe('过期响应不得覆盖新实例', () => {
  it('配置失效后才返回的旧请求结果被丢弃', async () => {
    let release: () => void = () => {}
    const pending = new Promise<void>((resolve) => {
      release = () => resolve()
    })
    fetchMock.mockImplementation(async () => {
      await pending
      return { ok: true, status: 200, json: async () => makeMeta() }
    })

    const request = apiRequest<EngineMeta>('/api/v1/meta')
    // 请求已经发出（真实场景：引擎此时崩溃重启）
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalled())
    const before = getConfigGeneration()
    invalidateRuntimeConfig()
    expect(getConfigGeneration()).toBe(before + 1)
    release()

    await expect(request).rejects.toBeInstanceOf(StaleEngineResponseError)
  })
})

describe('restarting 期间不得暴露旧实例数据', () => {
  it('重启中 meta 为 null 且能力不可用', async () => {
    const harness = createBridge({
      config: configA,
      engineState: { status: 'ready', restarts: 0 },
    })
    window.ipcheck = harness.bridge
    fetchMock.mockResolvedValue({ ok: true, status: 200, json: async () => makeMeta() })

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })
    await waitFor(() => expect(result.current.status).toBe('ready'))
    expect(result.current.hasCapability('checks')).toBe(true)

    harness.emitState({ status: 'restarting', restarts: 1, detail: '引擎退出，1 秒后重启' })

    await waitFor(() => expect(result.current.status).toBe('restarting'))
    expect(result.current.meta).toBeNull()
    expect(result.current.hasCapability('checks')).toBe(false)
  })
})

describe('配置读取竞态', () => {
  it('旧 getConfig 迟于失效返回时被拒绝，不污染新代际', async () => {
    let resolveOld: (config: AppConfig) => void = () => {}
    const oldPending = new Promise<AppConfig>((resolve) => {
      resolveOld = resolve
    })
    const newConfig: AppConfig = { ...configA, apiBase: 'http://127.0.0.1:8901', token: 'token-new' }
    let calls = 0
    window.ipcheck = {
      ...createBridge({ config: configA, engineState: { status: 'ready', restarts: 0 } }).bridge,
      getConfig: vi.fn(() => {
        calls += 1
        return calls === 1 ? oldPending : Promise.resolve(newConfig)
      }),
    }

    const first = loadConfig()
    await vi.waitFor(() => expect(window.ipcheck?.getConfig).toHaveBeenCalledTimes(1))
    invalidateRuntimeConfig()
    resolveOld(configA)

    await expect(first).rejects.toBeInstanceOf(StaleEngineResponseError)

    const second = await loadConfig()
    expect(second.apiBase).toBe('http://127.0.0.1:8901')
    expect(second.token).toBe('token-new')
  })

  it('响应体解析期间跨代际也不回写', async () => {
    let resolveJson: (value: unknown) => void = () => {}
    const jsonPending = new Promise<unknown>((resolve) => {
      resolveJson = resolve
    })
    fetchMock.mockResolvedValue({
      ok: true,
      status: 200,
      json: () => jsonPending,
    })

    const request = apiRequest<EngineMeta>('/api/v1/meta')
    await vi.waitFor(() => expect(fetchMock).toHaveBeenCalled())
    invalidateRuntimeConfig()
    resolveJson(makeMeta())

    await expect(request).rejects.toBeInstanceOf(StaleEngineResponseError)
  })
})

describe('初始快照与事件竞态', () => {
  it('事件先到、快照后到：过期快照不得恢复 ready', async () => {
    let resolveSnapshot: (state: EngineState) => void = () => {}
    const snapshot = new Promise<EngineState>((resolve) => {
      resolveSnapshot = resolve
    })
    const harness = createBridge({
      config: configA,
      engineState: { status: 'ready', restarts: 0 },
    })
    window.ipcheck = { ...harness.bridge, getEngineState: vi.fn(() => snapshot) }
    fetchMock.mockResolvedValue({ ok: true, status: 200, json: async () => makeMeta() })

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })
    await vi.waitFor(() => expect(result.current.status).toBe('ready'))

    // 事件先到：引擎已断开
    harness.emitState({ status: 'unavailable', restarts: 1, detail: '引擎退出' })
    await waitFor(() => expect(result.current.status).toBe('unavailable'))

    // 初始快照迟到，内容是旧的 ready
    await act(async () => {
      resolveSnapshot({ status: 'ready', restarts: 0 })
      // 确定性屏障：排空微任务/React 提交后再断言，不用固定 sleep 赌时序
      await new Promise<void>((resolve) => {
        setImmediate(resolve)
      })
    })

    expect(result.current.status).toBe('unavailable')
    expect(result.current.meta).toBeNull()
  })
})

describe('B3：缓存配置与同步失效竞态', () => {
  it('配置已缓存时同步失效：请求不得用旧配置冒领新代际', async () => {
    window.ipcheck = createBridge({
      config: configA,
      engineState: { status: 'ready', restarts: 0 },
    }).bridge
    await loadConfig() // 让配置 A 进入缓存

    fetchMock.mockResolvedValue({ ok: true, status: 200, json: async () => makeMeta() })
    const request = apiRequest<EngineMeta>('/api/v1/meta')
    // 同步失效：发生在 apiRequest 恢复执行之前
    invalidateRuntimeConfig()

    await expect(request).rejects.toBeInstanceOf(StaleEngineResponseError)
  })
})

describe('B3：首个 ready 事件与空配置', () => {
  it('快照挂起 + 空配置已缓存时，首个 ready 事件必须触发配置刷新', async () => {
    const pendingSnapshot = new Promise<EngineState>(() => {})
    let configCalls = 0
    const emptyConfig: AppConfig = { ...configA, apiBase: '', token: '' }
    const harness = createBridge({
      config: emptyConfig,
      engineState: { status: 'starting', restarts: 0 },
    })
    window.ipcheck = {
      ...harness.bridge,
      getEngineState: vi.fn(() => pendingSnapshot),
      getConfig: vi.fn(async () => {
        configCalls += 1
        return configCalls === 1 ? emptyConfig : configA
      }),
    }
    fetchMock.mockResolvedValue({ ok: true, status: 200, json: async () => makeMeta() })

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })
    await waitFor(() => expect(result.current.status).toBe('unavailable'))

    // 首个生命周期事件就是 ready，此前没有快照到达（previous 为 null）
    harness.emitState({ status: 'ready', restarts: 0 })

    await waitFor(() => expect(result.current.status).toBe('ready'))
    expect(result.current.config?.apiBase).toBe(configA.apiBase)
    expect(fetchMock).toHaveBeenCalled()
  })
})

describe('B3：meta 未确认时不得显示 ready', () => {
  it('引擎自报 ready 但 meta 仍在途：状态必须是连接中', async () => {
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

    expect(result.current.status).toBe('starting')
    expect(result.current.meta).toBeNull()

    resolveJson(makeMeta())
    await waitFor(() => expect(result.current.status).toBe('ready'))
  })
})
