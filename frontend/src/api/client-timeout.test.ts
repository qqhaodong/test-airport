import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AppConfig } from '@ipcheck/contracts'
import {
  ApiTimeoutError,
  apiRequest,
  loadConfig,
  resetRequestTimeout,
  resetRuntimeConfig,
  setRequestTimeoutMs,
} from './client'
import type { IpCheckBridge } from '../types/bridge'
import { importSubscription, refreshSubscription } from './catalog'

/**
 * 有界超时的确定性计时测试。
 *
 * 这里**不手工抛 AbortError**：产品自己持有 setTimeout + AbortController，
 * 测试只用假计时器把时间精确推进到边界，验证「4999ms 还挂着、5000ms 就结束」。
 * 覆盖三种真实挂起形态：请求未响应、响应体只来一半、错误响应体挂起。
 */

const config: AppConfig = {
  apiBase: 'http://127.0.0.1:8787',
  token: 'token-a',
  platform: 'darwin',
  appVersion: '0.1.0',
  logsDir: '/tmp/ipcheck/logs',
  engineMode: 'managed',
}

const fetchMock = vi.fn()

function stubBridge(): void {
  window.ipcheck = {
    getConfig: vi.fn(async () => config),
    getEngineState: vi.fn(async () => ({ status: 'ready' as const, restarts: 0 })),
    onEngineState: vi.fn(() => () => undefined),
    windowControl: vi.fn(async () => undefined),
    openExternal: vi.fn(async () => true),
    revealPath: vi.fn(async () => true),
    getAppInfo: vi.fn(async () => ({
      appVersion: '0.1.0',
      electronVersion: '45.2.2',
      platform: 'darwin',
      arch: 'arm64',
    })),
  } satisfies IpCheckBridge
}

/** 记录一个悬空请求的结果，不产生未处理的 rejection。 */
function track<T>(promise: Promise<T>): { settled: () => boolean; result: () => unknown } {
  let done = false
  let outcome: unknown = null
  void promise.then(
    (value) => {
      done = true
      outcome = value
    },
    (error: unknown) => {
      done = true
      outcome = error
    },
  )
  return { settled: () => done, result: () => outcome }
}

beforeEach(async () => {
  resetRuntimeConfig()
  resetRequestTimeout()
  fetchMock.mockReset()
  vi.stubGlobal('fetch', fetchMock)
  stubBridge()
  // 先把配置读进缓存，后续请求不再经过 IPC，计时只由产品超时决定。
  await loadConfig()
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
  resetRequestTimeout()
})

describe('有界超时的真实计时边界', () => {
  it.each([
    ['导入', () => importSubscription({ kind: 'url', url: 'https://example.com/sub' })],
    ['刷新', () => refreshSubscription('subscription-1')],
  ])('%s订阅允许引擎在 12 秒后完成下载', async (_operation, request) => {
    vi.useFakeTimers()
    fetchMock.mockImplementation(() => new Promise<Response>((resolve) => {
      setTimeout(() => resolve({
        ok: true,
        status: 200,
        json: async () => ({ imported: 1 }),
      } as Response), 14_000)
    }))

    const pending = track<unknown>(request())
    await vi.advanceTimersByTimeAsync(12_000)
    expect(pending.settled()).toBe(false)
    await vi.advanceTimersByTimeAsync(2_000)
    expect(pending.result()).toEqual({ imported: 1 })
  })

  it('5000ms 超时：4999ms 仍挂起，5000ms 才以 ApiTimeoutError 结束', async () => {
    vi.useFakeTimers()
    setRequestTimeoutMs(5000)
    const never = new Promise<Response>(() => undefined)
    fetchMock.mockImplementation(() => never)

    const pending = track(apiRequest('/api/v1/meta'))

    await vi.advanceTimersByTimeAsync(4999)
    expect(pending.settled()).toBe(false)
    expect(vi.getTimerCount()).toBe(1)

    await vi.advanceTimersByTimeAsync(1)
    expect(pending.settled()).toBe(true)
    expect(pending.result()).toBeInstanceOf(ApiTimeoutError)
    expect((pending.result() as ApiTimeoutError).timeoutMs).toBe(5000)

    const init = fetchMock.mock.calls[0]?.[1] as RequestInit
    expect(init.signal).toBeInstanceOf(AbortSignal)
    expect((init.signal as AbortSignal).aborted).toBe(true)
    // 计时器必须被清掉，否则每次请求都会漏一个定时器
    expect(vi.getTimerCount()).toBe(0)
  })

  it('响应体挂起（响应头已到、body 永不结束）同样会被超时切断', async () => {
    vi.useFakeTimers()
    setRequestTimeoutMs(800)
    const hangingBody = new Promise<unknown>(() => undefined)
    fetchMock.mockImplementation(async () => ({
      ok: true,
      status: 200,
      json: () => hangingBody,
    }))

    const pending = track(apiRequest('/api/v1/meta'))

    await vi.advanceTimersByTimeAsync(799)
    expect(pending.settled()).toBe(false)

    await vi.advanceTimersByTimeAsync(1)
    expect(pending.result()).toBeInstanceOf(ApiTimeoutError)
    expect(vi.getTimerCount()).toBe(0)
  })

  it('错误响应体挂起时按超时处理，不会伪装成正常 HTTP 错误', async () => {
    vi.useFakeTimers()
    setRequestTimeoutMs(300)
    fetchMock.mockImplementation(async () => ({
      ok: false,
      status: 503,
      json: () => new Promise<unknown>(() => undefined),
    }))

    const pending = track(apiRequest('/api/v1/meta'))
    await vi.advanceTimersByTimeAsync(300)

    expect(pending.result()).toBeInstanceOf(ApiTimeoutError)
  })

  it('调用方取消：抛 AbortError 而不是超时，并且不残留计时器', async () => {
    vi.useFakeTimers()
    setRequestTimeoutMs(60_000)
    fetchMock.mockImplementation(() => new Promise<Response>(() => undefined))

    const controller = new AbortController()
    const pending = track(apiRequest('/api/v1/meta', { signal: controller.signal }))

    await vi.advanceTimersByTimeAsync(10)
    expect(pending.settled()).toBe(false)

    controller.abort()
    await vi.advanceTimersByTimeAsync(0)

    expect(pending.result()).not.toBeInstanceOf(ApiTimeoutError)
    expect((pending.result() as Error).name).toBe('AbortError')
    expect(vi.getTimerCount()).toBe(0)

    // 已经取消的请求不应再被 60 秒后的超时二次触发
    await vi.advanceTimersByTimeAsync(120_000)
    expect(pending.result()).not.toBeInstanceOf(ApiTimeoutError)
  })

  it('超时后可以立刻重发并成功恢复（不缓存失败状态）', async () => {
    vi.useFakeTimers()
    setRequestTimeoutMs(1000)
    fetchMock
      .mockImplementationOnce(() => new Promise<Response>(() => undefined))
      .mockResolvedValueOnce({
        ok: true,
        status: 200,
        json: async () => ({ version: '0.1.0', capabilities: { checks: true } }),
      })

    const first = track(apiRequest('/api/v1/meta'))
    await vi.advanceTimersByTimeAsync(1000)
    expect(first.result()).toBeInstanceOf(ApiTimeoutError)

    const second = track(apiRequest('/api/v1/meta'))
    await vi.advanceTimersByTimeAsync(0)
    expect(second.result()).toEqual({ version: '0.1.0', capabilities: { checks: true } })
    expect(vi.getTimerCount()).toBe(0)
  })
})
