import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { renderHook } from '@testing-library/react'
import type { AppConfig, RunEvent, RunJob } from '@ipcheck/contracts'
import { ApiRequestError, resetRuntimeConfig } from './client'
import { createSseDecoder, createRun, streamRunEvents, useRunStream } from './runs'
import type { IpCheckBridge } from '../types/bridge'

/**
 * 进度流的真实链路测试。
 *
 * fetch 被替换成「按帧吐字节」的 Response，但解码、重连、`Last-Event-ID` 补发、
 * 空闲超时全部走产品自己的实现——否则测到的只是 mock 的分支。
 */

const config: AppConfig = {
  apiBase: 'http://127.0.0.1:8787',
  token: 'token-m2',
  platform: 'darwin',
  appVersion: '0.1.0',
  logsDir: '/tmp/ipcheck/logs',
  engineMode: 'managed',
}

function stubBridge(): void {
  window.ipcheck = {
    getConfig: vi.fn(async () => config),
    getEngineState: vi.fn(async () => ({ status: 'ready' as const, restarts: 0 })),
    onEngineState: vi.fn(() => () => undefined),
  } as unknown as IpCheckBridge
}

function job(overrides: Partial<RunJob> = {}): RunJob {
  return {
    id: 'run_1',
    status: 'running',
    createdAt: '2026-11-05T07:00:00+08:00',
    startedAt: '2026-11-05T07:00:00+08:00',
    total: 2,
    completed: 0,
    results: [],
    speedTest: false,
    ...overrides,
  }
}

function frame(event: RunEvent): string {
  return `id: ${event.id}\nevent: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`
}

/** 把若干段文本包成一个可读流；`hang` 为真时流保持打开（用来触发空闲超时）。 */
function sseResponse(chunks: string[], options: { hang?: boolean } = {}): Response {
  const encoder = new TextEncoder()
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks) controller.enqueue(encoder.encode(chunk))
      if (!options.hang) controller.close()
    },
  })
  return new Response(stream, {
    status: 200,
    headers: { 'Content-Type': 'text/event-stream' },
  })
}

beforeEach(() => {
  resetRuntimeConfig()
  stubBridge()
})

afterEach(() => {
  vi.unstubAllGlobals()
  resetRuntimeConfig()
})

describe('SSE 解码', () => {
  it('按规范解析多行 data、注释心跳、retry 与 CRLF 分隔', () => {
    const decoder = createSseDecoder()
    const frames = decoder.push('retry: 1500\n\n: ping\n\nid: 7\r\nevent: progress\r\ndata: {"a":1}\r\ndata: {"b":2}\r\n\r\n')
    expect(frames).toEqual([
      { retry: 1500 },
      { comment: 'ping' },
      { id: '7', event: 'progress', data: '{"a":1}\n{"b":2}' },
    ])
  })

  it('把分片的帧拼接完整，不会丢弃半截事件', () => {
    const decoder = createSseDecoder()
    expect(decoder.push('id: 1\nevent: star')).toEqual([])
    expect(decoder.push('ted\ndata: {"id":1}\n\n')).toEqual([
      { id: '1', event: 'started', data: '{"id":1}' },
    ])
  })
})

describe('检查任务请求', () => {
  it('发起检查只提交节点与测速开关，不夹带凭据', async () => {
    const fetchMock = vi.fn<(input: string, init?: RequestInit) => Promise<Response>>(
      async () =>
        new Response(JSON.stringify(job()), {
          status: 202,
          headers: { 'Content-Type': 'application/json' },
        }),
    )
    vi.stubGlobal('fetch', fetchMock)

    const created = await createRun({ nodeIds: ['n1', 'n2'], speedTest: true })
    expect(created.id).toBe('run_1')
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit | undefined]
    expect(url).toBe('http://127.0.0.1:8787/api/v1/runs')
    expect(init?.method).toBe('POST')
    expect(JSON.parse(init?.body as string)).toEqual({ nodeIds: ['n1', 'n2'], speedTest: true })
    expect((init?.headers as Headers).get('Authorization')).toBe('Bearer token-m2')
  })

  it('已有任务在跑时把 409 如实上抛为 CHECKS_BUSY', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        new Response(JSON.stringify({ error: { code: 'CHECKS_BUSY', message: '已有检查任务在运行' } }), {
          status: 409,
          headers: { 'Content-Type': 'application/json' },
        }),
      ),
    )
    await expect(createRun({ nodeIds: ['n1'] })).rejects.toMatchObject({
      code: 'CHECKS_BUSY',
      status: 409,
    })
  })

  it('503 PERSISTENCE_BACKLOG 映射为 ApiRequestError', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        new Response(
          JSON.stringify({ error: { code: 'PERSISTENCE_BACKLOG', message: '补写队列已满，请稍后重试' } }),
          {
            status: 503,
            headers: { 'Content-Type': 'application/json' },
          },
        ),
      ),
    )
    await expect(createRun({ nodeIds: ['n1'] })).rejects.toMatchObject({
      code: 'PERSISTENCE_BACKLOG',
      status: 503,
      message: '补写队列已满，请稍后重试',
    })
  })
})

describe('进度事件流', () => {
  it('依次收到 started/progress/finished，并在 finished 后结束', async () => {
    const events: RunEvent[] = []
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        sseResponse([
          'retry: 1000\n\n',
          frame({ id: 1, type: 'started', job: job() }),
          frame({ id: 2, type: 'progress', job: job({ completed: 1 }) }),
          frame({
            id: 3,
            type: 'finished',
            job: job({ status: 'done', completed: 2, finishedAt: '2026-11-05T07:00:09+08:00' }),
          }),
        ]),
      ),
    )
    const controller = new AbortController()
    await streamRunEvents('run_1', { onEvent: (event) => events.push(event) }, {
      signal: controller.signal,
      retryDelayMs: 1,
    })

    expect(events.map((event) => event.type)).toEqual(['started', 'progress', 'finished'])
    expect(events[events.length - 1]?.job.status).toBe('done')
  })

  it('断线后带 Last-Event-ID 重连，并补齐错过的事件', async () => {
    const seen: string[] = []
    const headers: (string | null)[] = []
    vi.stubGlobal(
      'fetch',
      vi.fn(async (_url: string, init?: RequestInit) => {
        const head = init?.headers as Headers
        headers.push(head.get('Last-Event-ID'))
        if (headers.length === 1) {
          // 第一次：只发出 started 就断线，没有 finished
          return sseResponse([frame({ id: 1, type: 'started', job: job() })])
        }
        return sseResponse([
          frame({ id: 2, type: 'progress', job: job({ completed: 1 }) }),
          frame({ id: 3, type: 'finished', job: job({ status: 'done', completed: 2 }) }),
        ])
      }),
    )

    const controller = new AbortController()
    const reconnects: number[] = []
    await streamRunEvents(
      'run_1',
      {
        onEvent: (event) => seen.push(`${event.id}:${event.type}`),
        onReconnect: (attempt) => reconnects.push(attempt),
      },
      { signal: controller.signal, retryDelayMs: 1 },
    )

    expect(seen).toEqual(['1:started', '2:progress', '3:finished'])
    expect(headers).toEqual([null, '1'])
    expect(reconnects).toEqual([1])
  })

  it('首次连接晚于 run 创建时，从 id=2 开始，断线后带 Last-Event-ID=3 重连', async () => {
    const seen: string[] = []
    const headers: (string | null)[] = []
    let callCount = 0
    vi.stubGlobal(
      'fetch',
      vi.fn(async (_url: string, init?: RequestInit) => {
        const head = init?.headers as Headers
        headers.push(head.get('Last-Event-ID'))
        callCount++
        if (callCount === 1) {
          // 第一次连接：没有 Last-Event-ID，收到 id=2,3 后断线（无 finished）
          return sseResponse([
            frame({ id: 2, type: 'progress', job: job({ completed: 1 }) }),
            frame({ id: 3, type: 'progress', job: job({ completed: 2 }) }),
          ])
        }
        // 第二次连接：带 Last-Event-ID=3，收到 id=4 (finished)
        return sseResponse([
          frame({ id: 4, type: 'finished', job: job({ status: 'done', completed: 3 }) }),
        ])
      }),
    )

    const controller = new AbortController()
    await streamRunEvents(
      'run_1',
      { onEvent: (event) => seen.push(`${event.id}:${event.type}`) },
      { signal: controller.signal, retryDelayMs: 1 },
    )

    // 验证：收到 id=2,3,4，旧 id 不重复
    expect(seen).toEqual(['2:progress', '3:progress', '4:finished'])
    // 验证：第二次请求带 Last-Event-ID=3
    expect(headers).toEqual([null, '3'])
  })

  it('已结束 run 的 from 重连行为：服务端返回 EOF，客户端不重试', async () => {
    const seen: string[] = []
    const headers: (string | null)[] = []
    let callCount = 0
    vi.stubGlobal(
      'fetch',
      vi.fn(async (_url: string, init?: RequestInit) => {
        const head = init?.headers as Headers
        headers.push(head.get('Last-Event-ID'))
        callCount++
        if (callCount === 1) {
          // 第一次：收到 finished 后流关闭
          return sseResponse([
            frame({ id: 1, type: 'started', job: job() }),
            frame({ id: 2, type: 'finished', job: job({ status: 'done', completed: 1 }) }),
          ])
        }
        // 不应该有第二次请求
        throw new Error('不应重连已结束的 run')
      }),
    )

    const controller = new AbortController()
    await streamRunEvents(
      'run_1',
      { onEvent: (event) => seen.push(`${event.id}:${event.type}`) },
      { signal: controller.signal, retryDelayMs: 1 },
    )

    // 验证：收到 finished 后不重连
    expect(seen).toEqual(['1:started', '2:finished'])
    expect(headers).toEqual([null])
    expect(callCount).toBe(1)
  })

  it('服务端长时间没有数据时按空闲超时判死并重连', async () => {
    let calls = 0
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => {
        calls += 1
        if (calls === 1) return sseResponse(['retry: 5\n\n'], { hang: true })
        return sseResponse([frame({ id: 5, type: 'finished', job: job({ status: 'done' }) })])
      }),
    )

    const events: RunEvent[] = []
    const controller = new AbortController()
    await streamRunEvents('run_1', { onEvent: (event) => events.push(event) }, {
      signal: controller.signal,
      idleTimeoutMs: 30,
      retryDelayMs: 1,
    })

    expect(calls).toBe(2)
    expect(events.map((event) => event.id)).toEqual([5])
  })

  it('调用方取消后立即停止，不把取消当成超时错误', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => sseResponse([frame({ id: 1, type: 'started', job: job() })], { hang: true })),
    )
    const controller = new AbortController()
    const events: RunEvent[] = []
    const running = streamRunEvents('run_1', { onEvent: (event) => events.push(event) }, {
      signal: controller.signal,
      idleTimeoutMs: 5_000,
      retryDelayMs: 1,
    })
    // 等第一帧真的被消费后再取消
    await vi.waitFor(() => expect(events.length).toBe(1))
    controller.abort()
    await expect(running).resolves.toBeUndefined()
  })

  it('任务不存在时直接失败，不做无意义的重连', async () => {
    const fetchMock = vi.fn(
      async () =>
        new Response(JSON.stringify({ error: { code: 'NOT_FOUND', message: '任务不存在' } }), {
          status: 404,
          headers: { 'Content-Type': 'application/json' },
        }),
    )
    vi.stubGlobal('fetch', fetchMock)
    const controller = new AbortController()
    await expect(
      streamRunEvents('run_missing', { onEvent: () => undefined }, {
        signal: controller.signal,
        retryDelayMs: 1,
      }),
    ).rejects.toBeInstanceOf(ApiRequestError)
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('useRunStream A→B 切换后不保留 A 的 job', async () => {
    const jobA: RunJob = {
      id: 'run_A',
      status: 'running',
      createdAt: '2024-01-01T00:00:00Z',
      startedAt: '2024-01-01T00:00:00Z',
      total: 10,
      completed: 0,
      trigger: 'manual',
      checkItems: [],
      results: [],
      speedTest: false,
    }

    const jobB: RunJob = {
      id: 'run_B',
      status: 'running',
      createdAt: '2024-01-01T00:01:00Z',
      startedAt: '2024-01-01T00:01:00Z',
      total: 20,
      completed: 0,
      trigger: 'manual',
      checkItems: [],
      results: [],
      speedTest: false,
    }

    const fetchMock = vi.fn(async () => {
      return new Response('', { status: 200 })
    })
    vi.stubGlobal('fetch', fetchMock)

    const { result, rerender } = renderHook(
      ({ id, initial }) => useRunStream(id, initial, true),
      { initialProps: { id: 'run_A', initial: jobA } },
    )

    await vi.waitFor(() => {
      expect(result.current.job?.id).toBe('run_A')
    })

    rerender({ id: 'run_B', initial: jobB })

    await vi.waitFor(() => {
      const currentJob = result.current.job
      if (currentJob) {
        expect(currentJob.id).not.toBe('run_A')
      }
    })
  })

  it('EVD-SSE-01: A→B→A 切换时旧 stream 的事件不污染新 stream', async () => {
    const jobA1: RunJob = {
      id: 'run_A',
      status: 'running',
      createdAt: '2024-01-01T00:00:00Z',
      startedAt: '2024-01-01T00:00:00Z',
      total: 10,
      completed: 1,
      trigger: 'manual',
      checkItems: [],
      results: [],
      speedTest: false,
    }

    const jobA2: RunJob = {
      ...jobA1,
      completed: 5,
    }

    const jobB: RunJob = {
      id: 'run_B',
      status: 'running',
      createdAt: '2024-01-01T00:01:00Z',
      startedAt: '2024-01-01T00:01:00Z',
      total: 20,
      completed: 10,
      trigger: 'manual',
      checkItems: [],
      results: [],
      speedTest: false,
    }

    let callCount = 0
    const fetchMock = vi.fn(async (url: string) => {
      callCount++
      const runId = url.match(/runs\/([^/]+)\/events/)?.[1]

      // 第 1 次：run_A 的第一个 stream，返回 jobA1
      if (callCount === 1 && runId === 'run_A') {
        return sseResponse([frame({ id: 1, type: 'started', job: jobA1 })])
      }
      // 第 2 次：run_B 的 stream，返回 jobB
      if (callCount === 2 && runId === 'run_B') {
        return sseResponse([frame({ id: 1, type: 'started', job: jobB })])
      }
      // 第 3 次：run_A 的第二个 stream（切回来），返回 jobA2
      if (callCount === 3 && runId === 'run_A') {
        return sseResponse([frame({ id: 1, type: 'started', job: jobA2 })])
      }
      return new Response('', { status: 404 })
    })
    vi.stubGlobal('fetch', fetchMock)

    const { result, rerender } = renderHook(
      ({ id, initial }) => useRunStream(id, initial, true),
      { initialProps: { id: 'run_A', initial: null } },
    )

    // 等待 run_A 的第一个 stream
    await vi.waitFor(() => {
      expect(result.current.job?.id).toBe('run_A')
      expect(result.current.job?.completed).toBe(1)
    })

    // 切换到 run_B
    rerender({ id: 'run_B', initial: null })

    await vi.waitFor(() => {
      expect(result.current.job?.id).toBe('run_B')
      expect(result.current.job?.completed).toBe(10)
    })

    // 切换回 run_A（新 stream）
    rerender({ id: 'run_A', initial: null })

    await vi.waitFor(() => {
      expect(result.current.job?.id).toBe('run_A')
      // 关键断言：是新 stream 的 jobA2 (completed=5)，不是旧的 jobA1 (completed=1) 或 jobB
      expect(result.current.job?.completed).toBe(5)
    })

    // 验证旧 stream 被 abort，不会继续处理事件
    expect(result.current.job?.id).toBe('run_A')
    expect(result.current.job?.completed).toBe(5)
  })
})
