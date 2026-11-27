import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AppConfig } from '@ipcheck/contracts'
import { ApiRequestError, apiRequest, loadConfig, resetRequestTimeout, resetRuntimeConfig } from './client'

/**
 * 取消语义的回归测试：**被取消不是错误，但也不能变成没有人处理的拒绝**。
 *
 * react-query 在查询卸载、key 被替换时会 abort 传下去的 signal。真实触发路径有两条：
 * 1. 进入请求层时信号已经中止（例如 `loadConfig()` 读桥接配置期间组件就卸载了）；
 * 2. 请求进行中调用方主动取消。
 *
 * 两条都要求：`apiRequest` 抛出 `AbortError`（react-query 据此判定取消而不是失败），
 * 且**不产生 `unhandledRejection`**。
 *
 * 第一版实现里 `raceWithAbort()` 在入口直接 `return Promise.reject(...)`，
 * 传进来的 `fetch` 承诺一个处理器都没挂；再叠加「信号已中止也照样发请求」，
 * 渲染进程就会收到一个没人处理的 `AbortError`。这里把两条都钉住。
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

function stubBridge(getConfig: () => Promise<AppConfig> = async () => config): void {
  window.ipcheck = {
    getConfig: vi.fn(getConfig),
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
  }
}

/** 收集窗口内的未处理拒绝：Node 在同一个 tick 结束时才判定「没人管这个拒绝」。 */
function watchUnhandledRejections(): { reasons: unknown[]; stop: () => void } {
  const reasons: unknown[] = []
  const onRejection = (reason: unknown): void => {
    reasons.push(reason)
  }
  process.on('unhandledRejection', onRejection)
  return {
    reasons,
    stop: () => {
      process.off('unhandledRejection', onRejection)
    },
  }
}

/** 跑完微任务再等一个宏任务，未处理拒绝的判定才真正发生。 */
function flushRejectionCheck(): Promise<void> {
  return new Promise((resolve) => {
    setTimeout(resolve, 0)
  })
}

beforeEach(async () => {
  resetRuntimeConfig()
  resetRequestTimeout()
  fetchMock.mockReset()
  vi.stubGlobal('fetch', fetchMock)
  stubBridge()
  await loadConfig()
})

afterEach(() => {
  vi.unstubAllGlobals()
  resetRuntimeConfig()
  resetRequestTimeout()
})

describe('取消不产生未处理拒绝', () => {
  it('进入时信号已中止：一个请求都不发，直接抛 AbortError', async () => {
    const watch = watchUnhandledRejections()
    try {
      fetchMock.mockImplementation(() =>
        Promise.reject(new DOMException('请求已取消', 'AbortError')),
      )

      const controller = new AbortController()
      controller.abort()

      await expect(
        apiRequest('/api/v1/meta', { signal: controller.signal }),
      ).rejects.toMatchObject({ name: 'AbortError' })

      // 已经作废的请求没有任何理由再打到引擎上
      expect(fetchMock).not.toHaveBeenCalled()

      await flushRejectionCheck()
      expect(watch.reasons).toEqual([])
    } finally {
      watch.stop()
    }
  })

  it('读桥接配置期间被取消：配置回来后同样不发请求，也不留未处理拒绝', async () => {
    const watch = watchUnhandledRejections()
    try {
      let releaseConfig: (() => void) | undefined
      stubBridge(
        () =>
          new Promise<AppConfig>((resolve) => {
            releaseConfig = () => {
              resolve(config)
            }
          }),
      )
      resetRuntimeConfig()
      fetchMock.mockImplementation(() =>
        Promise.reject(new DOMException('请求已取消', 'AbortError')),
      )

      const controller = new AbortController()
      const pending = apiRequest('/api/v1/meta', { signal: controller.signal })
      await flushRejectionCheck()

      controller.abort()
      releaseConfig?.()

      await expect(pending).rejects.toMatchObject({ name: 'AbortError' })
      expect(fetchMock).not.toHaveBeenCalled()

      await flushRejectionCheck()
      expect(watch.reasons).toEqual([])
    } finally {
      watch.stop()
    }
  })

  it('请求进行中被取消：只抛 AbortError，且不残留计时器与未处理拒绝', async () => {
    vi.useFakeTimers()
    const watch = watchUnhandledRejections()
    try {
      let rejectFetch: ((reason: unknown) => void) | undefined
      fetchMock.mockImplementation(
        (_url: string, init: RequestInit) =>
          new Promise<Response>((_resolve, reject) => {
            rejectFetch = reject
            init.signal?.addEventListener('abort', () => {
              reject(new DOMException('请求已取消', 'AbortError'))
            })
          }),
      )

      const controller = new AbortController()
      const pending = apiRequest('/api/v1/meta', { signal: controller.signal })
      await vi.advanceTimersByTimeAsync(0)

      controller.abort()
      expect(rejectFetch).toBeTypeOf('function')

      await expect(pending).rejects.toMatchObject({ name: 'AbortError' })
      expect(vi.getTimerCount()).toBe(0)
      expect(watch.reasons).toEqual([])
    } finally {
      watch.stop()
      vi.useRealTimers()
    }
  })

  it('取消之后可以立刻重发并成功（取消不污染配置缓存）', async () => {
    const controller = new AbortController()
    controller.abort()

    await expect(
      apiRequest('/api/v1/meta', { signal: controller.signal }),
    ).rejects.toMatchObject({ name: 'AbortError' })

    fetchMock.mockResolvedValueOnce({
      ok: true,
      status: 200,
      json: async () => ({ version: '0.1.0', capabilities: { subscriptions: true } }),
    })
    await expect(apiRequest('/api/v1/meta')).resolves.toEqual({
      version: '0.1.0',
      capabilities: { subscriptions: true },
    })
  })

  it('非 200 仍然按真实错误上抛，不会被取消语义吞掉', async () => {
    fetchMock.mockResolvedValueOnce({
      ok: false,
      status: 422,
      json: async () => ({ error: { code: 'INVALID_PAYLOAD', message: '订阅内容为空' } }),
    })

    await expect(apiRequest('/api/v1/subscriptions')).rejects.toMatchObject({
      name: 'ApiRequestError',
      status: 422,
    })
  })
})

describe('取消原因的来源', () => {
  it('调用方给出的取消原因被原样抛出，不被包装成超时', async () => {
    const reason = new Error('用户关掉了面板')
    const controller = new AbortController()
    controller.abort(reason)

    await expect(
      apiRequest('/api/v1/meta', { signal: controller.signal }),
    ).rejects.toBe(reason)
    expect(reason).not.toBeInstanceOf(ApiRequestError)
  })
})
