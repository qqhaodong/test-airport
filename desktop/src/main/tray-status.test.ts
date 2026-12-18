import { describe, expect, it } from 'vitest'
import { cancelRunningCheck, fetchTraySnapshot } from './tray-status'

/**
 * 托盘轮询的解析与容错。
 *
 * 这里用假 fetch 打真实的响应形状（引擎 `/api/v1/runs` 是 `{items:[]}`），
 * 断言的是「取哪一个任务、取哪一条报告、坏了怎么退化」，而不是 HTTP 细节。
 */

const READY = { status: 'ready' as const, restarts: 0 }
const source = { baseUrl: 'http://127.0.0.1:53127', token: 'token-1' }

function respond(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

describe('取托盘快照', () => {
  it('从真实响应里挑出正在跑的任务与最近一次已完成的报告', async () => {
    const calls: string[] = []
    const snapshot = await fetchTraySnapshot(source, READY, async (input) => {
      calls.push(input)
      if (input.endsWith('/api/v1/runs')) {
        return respond({
          items: [
            { id: 'run-old', status: 'done', total: 49, completed: 49, finishedAt: '2026-11-04T10:00:00Z' },
            { id: 'run-new', status: 'done', total: 49, completed: 49, finishedAt: '2026-11-05T09:30:00Z' },
            { id: 'run-live', status: 'running', total: 49, completed: 18 },
          ],
          total: 3,
        })
      }
      return respond({ running: true, port: 18080 })
    })

    expect(calls).toHaveLength(2)
    expect(snapshot.run).toEqual({ id: 'run-live', total: 49, completed: 18 })
    expect(snapshot.lastRun?.id).toBe('run-new')
    expect(snapshot.distribution).toEqual({ running: true, port: 18080 })
    expect(snapshot.engine.status).toBe('ready')
    expect(snapshot.runKnown).toBe(true)
  })

  it('没有任何任务时 run / lastRun 都是 null，但「读到了」仍是 true', async () => {
    const snapshot = await fetchTraySnapshot(source, READY, async (input) =>
      input.endsWith('/api/v1/runs') ? respond({ items: [] }) : respond({ running: false }),
    )
    expect(snapshot.run).toBeNull()
    expect(snapshot.lastRun).toBeNull()
    expect(snapshot.distribution).toEqual({ running: false, port: 0 })
    // 空列表是有效读取，跟读失败必须能区分。
    expect(snapshot.runKnown).toBe(true)
  })

  it('某一路挂了只影响那一路，引擎状态仍按壳层本地值报', async () => {
    const snapshot = await fetchTraySnapshot(source, READY, async (input) => {
      if (input.endsWith('/api/v1/runs')) throw new Error('ECONNREFUSED')
      return respond({ running: true, port: 18081 })
    })
    expect(snapshot.run).toBeNull()
    expect(snapshot.engine.status).toBe('ready')
    expect(snapshot.distribution).toEqual({ running: true, port: 18081 })
    // 引擎还报 ready，但这次没读到任务：runKnown 必须是 false，否则托盘会误报空闲。
    expect(snapshot.runKnown).toBe(false)
  })

  it('/runs 返回非 2xx、非 JSON 或结构不对时都算没读到', async () => {
    const notOk = await fetchTraySnapshot(source, READY, async (input) =>
      input.endsWith('/api/v1/runs') ? respond({ items: [] }, 500) : respond({ running: false }),
    )
    expect(notOk.runKnown).toBe(false)

    const notJson = await fetchTraySnapshot(source, READY, async (input) =>
      input.endsWith('/api/v1/runs') ? new Response('boom', { status: 200 }) : respond({ running: false }),
    )
    expect(notJson.runKnown).toBe(false)

    const wrongShape = await fetchTraySnapshot(source, READY, async (input) =>
      input.endsWith('/api/v1/runs') ? respond({ runs: [] }) : respond({ running: false }),
    )
    expect(wrongShape.runKnown).toBe(false)
    expect(wrongShape.run).toBeNull()
  })

  it('响应不是 JSON 或字段类型不对时不崩、不编造数字', async () => {
    const snapshot = await fetchTraySnapshot(source, READY, async (input) => {
      if (input.endsWith('/api/v1/runs')) {
        return respond({ items: [{ id: 'run-live', status: 'running', total: '49', completed: null }] })
      }
      return new Response('not json', { status: 200 })
    })
    expect(snapshot.run).toEqual({ id: 'run-live', total: 0, completed: 0 })
    expect(snapshot.distribution).toBeNull()
  })

  it('没有引擎地址时直接返回空快照，不发请求', async () => {
    let called = 0
    const snapshot = await fetchTraySnapshot({ baseUrl: '', token: '' }, READY, async () => {
      called += 1
      return respond({})
    })
    expect(called).toBe(0)
    expect(snapshot.run).toBeNull()
    expect(snapshot.runKnown).toBe(false)
  })
})

describe('退出前中止任务', () => {
  it('取消成功返回 true，并打到正确的 run id', async () => {
    const seen: string[] = []
    const outcome = await cancelRunningCheck(source, 'run-1', async (input, init) => {
      seen.push(`${init?.method ?? 'GET'} ${input}`)
      return respond({ ok: true }, 202)
    })
    expect(outcome).toEqual({ ok: true, status: 202 })
    expect(seen).toEqual(['POST http://127.0.0.1:53127/api/v1/runs/run-1/cancel'])
  })

  it('引擎已经结束该任务（409）或网络断了都算「没取消成」，不阻塞退出', async () => {
    const conflict = await cancelRunningCheck(source, 'run-1', async () => respond({}, 409))
    expect(conflict).toEqual({ ok: false, status: 409 })
    const broken = await cancelRunningCheck(source, 'run-1', async () => {
      throw new Error('ECONNRESET')
    })
    expect(broken.ok).toBe(false)
    expect(broken.status).toBe(0)
    expect(broken.reason).toContain('ECONNRESET')
    expect(await cancelRunningCheck(source, '', async () => respond({}))).toEqual({
      ok: false,
      status: 0,
      reason: 'missing-endpoint-or-run',
    })
  })
})
