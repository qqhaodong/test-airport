import { act, renderHook, waitFor } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AppConfig, EngineMeta, EngineState } from '@ipcheck/contracts'
import { DEFAULT_THRESHOLDS } from '@ipcheck/contracts'
import { EngineProvider, useEngine } from './engine-context'
import { resetRuntimeConfig } from './client'
import type { IpCheckBridge } from '../types/bridge'

/**
 * Task 6（M3）：引擎起不来时，界面必须能**真的重试启动本地服务**。
 *
 * 旧实现的「重试连接」只调用 refresh()——它重取配置与 meta，但引擎进程已经死了，
 * 再取多少次都不会变，用户只能重启应用。这里把「重试」钉到 preload 的
 * retryEngine 通道上，并验证重试后引擎事件能把界面带回 ready。
 */

function makeMeta(): EngineMeta {
  return {
    version: '0.1.0',
    apiVersion: 'v1',
    platform: 'darwin',
    arch: 'arm64',
    goVersion: 'go1.26.2',
    dev: true,
    startedAt: '2026-11-08T00:00:00+08:00',
    uptimeMs: 1000,
    state: 'ready',
    capabilities: {
      subscriptions: true,
      checks: true,
      trends: false,
      recommendations: true,
      exports: true,
      scheduler: true,
      distribution: true,
    },
    counts: { subscriptions: 0, nodes: 0, runs: 0 },
    thresholds: { ...DEFAULT_THRESHOLDS },
    runtime: { dataDir: '/tmp/ipcheck/data', logLevel: 'info', maxNodeConcurrency: 4 },
  }
}

const config: AppConfig = {
  apiBase: '',
  token: '',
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

function makeBridge(initial: EngineState) {
  const state = { config, engineState: initial }
  const listeners = new Set<(next: EngineState) => void>()
  const retryEngine = vi.fn(async (): Promise<EngineState> => {
    // 真实主进程会在这里重新 spawn 引擎并返回最新状态；测试用一次状态事件
    // 表达「恢复中」，同时按契约返回同一份状态。
    const next: EngineState = { status: 'restarting', restarts: 1, canRetry: true }
    for (const listener of listeners) listener(next)
    return next
  })
  const bridge: IpCheckBridge = {
    getConfig: vi.fn(async () => state.config),
    getEngineState: vi.fn(async () => state.engineState),
    onEngineState: vi.fn((listener: (next: EngineState) => void) => {
      listeners.add(listener)
      return () => listeners.delete(listener)
    }),
    retryEngine,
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
    retryEngine,
    recover: () => {
      state.config = { ...config, apiBase: 'http://127.0.0.1:8899', token: 'token-new' }
      for (const listener of listeners) listener({ status: 'ready', restarts: 1 })
    },
  }
}

describe('引擎不可用时的重试入口', () => {
  it('重试会调用主进程 retryEngine，而不是只重取配置', async () => {
    const harness = makeBridge({ status: 'unavailable', restarts: 0, canRetry: true, detail: '引擎连续 3 次启动失败' })
    window.ipcheck = harness.bridge
    fetchMock.mockResolvedValue({ ok: true, status: 200, json: async () => makeMeta() })

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })
    await waitFor(() => expect(result.current.status).toBe('unavailable'))
    expect(result.current.canRetry).toBe(true)

    await act(async () => {
      await result.current.retryEngine()
    })

    expect(harness.retryEngine).toHaveBeenCalledTimes(1)
    // 只 refresh 是无法把死掉的进程拉起来的，重试必须走主进程；
    // 这里断言主进程返回/推送的状态真的被界面吃下（本夹具 apiBase 为空，
    // 所以胶囊仍显示不可用，但引擎状态本身必须前进到 restarting）。
    await waitFor(() => expect(result.current.engineState?.status).toBe('restarting'))
  })

  it('重试后引擎就绪：重新取配置并恢复 ready', async () => {
    const harness = makeBridge({ status: 'unavailable', restarts: 2, canRetry: true, detail: '启动失败' })
    window.ipcheck = harness.bridge
    fetchMock.mockResolvedValue({ ok: true, status: 200, json: async () => makeMeta() })

    const { result } = renderHook(() => useEngine(), { wrapper: wrapper() })
    await waitFor(() => expect(result.current.status).toBe('unavailable'))

    harness.recover()

    await waitFor(() => expect(result.current.status).toBe('ready'))
    expect(result.current.config?.apiBase).toBe('http://127.0.0.1:8899')
  })
})
