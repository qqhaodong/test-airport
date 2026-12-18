import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import type { ProxyNode, RunEvent, RunJob } from '@ipcheck/contracts'
import { TEST_SUBSCRIPTION, installBridge, m2Meta, makeNode, renderRoute, resetHarness } from '../test/harness'
import { apiError, json, mockApi } from '../test/api-mock'
import type { MockRoute } from '../test/api-mock'

/**
 * 检查页的端到端页面测试：节点来自引擎、发起走真实 POST、进度来自 SSE、
 * 取消走真实 POST。这里不 mock 页面内部状态，只替换 HTTP。
 */

const NODES: ProxyNode[] = [
  makeNode({ id: 'node-hk', name: '香港-01', protocol: 'ss', host: 'hk1.example.com', port: 8388 }),
  makeNode({ id: 'node-jp', name: '日本-02', protocol: 'vmess', host: 'jp.example.com', port: 443 }),
]

function runningJob(): RunJob {
  return {
    id: 'run_live_1',
    status: 'running',
    createdAt: '2026-11-05T07:00:00+08:00',
    startedAt: '2026-11-05T07:00:00+08:00',
    total: 2,
    completed: 0,
    results: [],
    speedTest: false,
  }
}

function finishedJob(): RunJob {
  return {
    ...runningJob(),
    status: 'done',
    completed: 2,
    finishedAt: '2026-11-05T07:00:04+08:00',
    results: [
      {
        nodeId: 'node-hk',
        nodeName: '香港-01',
        protocol: 'ss',
        status: 'ok',
        exitIp: { status: 'ok', latencyMs: 120, ip: '203.0.113.7', httpStatus: 200 },
        purity: { status: 'ok', latencyMs: 210, httpStatus: 200, detail: '双接口一致' },
        ai: {
          chatgpt: { status: 'ok', latencyMs: 300, httpStatus: 200 },
          claude: { status: 'unknown', latencyMs: 8000, detail: '超时' },
        },
        streaming: { netflix: { status: 'restricted', latencyMs: 400, httpStatus: 404 } },
        durationMs: 1500,
      },
      {
        nodeId: 'node-jp',
        nodeName: '日本-02',
        protocol: 'vmess',
        status: 'unknown',
        durationMs: 12,
        error: '内核未安装：版本锁缺少官方 sha256，未下载',
      },
    ],
  }
}

function sseBody(events: RunEvent[]): Response {
  const encoder = new TextEncoder()
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(encoder.encode('retry: 1000\n\n'))
      for (const event of events) {
        controller.enqueue(
          encoder.encode(
            `id: ${event.id}\nevent: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`,
          ),
        )
      }
      controller.close()
    },
  })
  return new Response(stream, { status: 200, headers: { 'Content-Type': 'text/event-stream' } })
}

/** 只发 started 然后挂住：用来验证「运行中」的取消入口。 */
function hangingStream(job: RunJob): Response {
  const encoder = new TextEncoder()
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      const event: RunEvent = { id: 1, type: 'started', job }
      controller.enqueue(
        encoder.encode(`id: 1\nevent: started\ndata: ${JSON.stringify(event)}\n\n`),
      )
    },
  })
  return new Response(stream, { status: 200, headers: { 'Content-Type': 'text/event-stream' } })
}

function routes(
  options: {
    events?: Response
    createStatus?: number
    runs?: RunJob[]
    nodes?: ProxyNode[]
    /** 本机联网状态桩：offline/online/unknown，error=接口失败（按 unknown 处理）。 */
    network?: 'online' | 'offline' | 'unknown' | 'error'
    /** 入队场景：POST 返回的任务快照（默认是正在跑的 runningJob）。 */
    createJob?: () => RunJob
  } = {},
) {
  const state = { runs: options.runs ?? ([] as RunJob[]), created: 0 }
  const nodeList = options.nodes ?? NODES
  const networkRoute: MockRoute | null = options.network
    ? {
        method: 'GET',
        path: '/api/v1/network/status',
        respond: () =>
          options.network === 'error'
            ? json({ error: { code: 'INTERNAL', message: '探测失败' } }, 500)
            : json({
                state: options.network,
                basis: options.network === 'unknown' ? 'unavailable' : 'local-interface',
                checkedAt: '2026-11-10T06:00:00Z',
              }),
      }
    : null
  const list: MockRoute[] = [
    {
      method: 'GET',
      path: '/api/v1/nodes',
      respond: () => json({ items: nodeList, total: nodeList.length, matched: nodeList.length }),
    },
    ...(networkRoute ? [networkRoute] : []),
    {
      method: 'GET',
      path: '/api/v1/runs',
      respond: () =>
        json({
          // 完成后列表里多出的那条终态记录用独立 id，避免与正在跑的快照撞 key。
          items: state.created > 0 ? [{ ...finishedJob(), id: 'run_done_1' }, ...state.runs] : state.runs,
          total: state.created > 0 ? state.runs.length + 1 : state.runs.length,
        }),
    },
    {
      method: 'POST',
      path: '/api/v1/runs',
      respond: () => {
        state.created += 1
        if (options.createStatus && options.createStatus >= 400) {
          return json({ error: { code: 'CHECKS_BUSY', message: '已有检查任务在运行，请等待或取消' } }, options.createStatus)
        }
        const job = options.createJob ? options.createJob() : runningJob()
        // 保留已有任务（运行中/排队中），新任务排在最前，贴近引擎的倒序列表口径。
        state.runs = [job, ...state.runs.filter((run) => run.id !== job.id)]
        return json(job, 202)
      },
    },
    {
      method: 'GET',
      path: /^\/api\/v1\/runs\/[^/]+\/events$/,
      respond: () => options.events ?? sseBody([
        { id: 1, type: 'started', job: runningJob() },
        { id: 2, type: 'finished', job: finishedJob() },
      ]),
    },
    {
      method: 'POST',
      path: /^\/api\/v1\/runs\/[^/]+\/cancel$/,
      respond: () => json({ ...runningJob(), status: 'canceled' }, 202),
    },
  ]
  return { list, state }
}

beforeEach(() => {
  resetHarness()
  installBridge()
})

describe('检查任务页接真实队列', () => {
  it('选择节点后发起检查，进度与证据都来自引擎事件流', async () => {
    const { list, state } = routes()
    const api = mockApi(list, m2Meta())
    renderRoute('/runs')

    const selector = await screen.findByLabelText('选择待检查节点')
    expect(within(selector).getByText('香港-01')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: '全选' }))
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    await waitFor(() => expect(state.created).toBe(1))
    const created = api.calls.find((call) => call.method === 'POST' && call.url.pathname === '/api/v1/runs')
    expect(created?.body).toEqual({
      nodeIds: ['node-hk', 'node-jp'],
      speedTest: false,
      checkItems: ['ai', 'streaming', 'purity'],
      speedVolumeMB: 10,
      runMode: 'incremental',
    })

    // 结果表：ok 显示为「正常」，unknown 显示为「无法判定」，并带出真实出口 IP
    const table = await screen.findByRole('table', { name: '检查结果' })
    await waitFor(() => expect(within(table).getByText('203.0.113.7')).toBeTruthy())
    expect(within(table).getAllByText('正常').length).toBeGreaterThan(0)
    expect(within(table).getByText('无法判定')).toBeTruthy()

    // 展开证据：状态码、延迟与 detail 都要能复核
    const row = within(table).getByText('香港-01').closest('[role="row"]') as HTMLElement
    fireEvent.click(row)
    await waitFor(() => expect(screen.getByText(/HTTP 200 · 120ms/)).toBeTruthy())
    expect(screen.getByText(/双接口一致/)).toBeTruthy()

    // 内核缺位的节点必须如实报错，不能被渲染成正常
    const failedRow = within(table).getByText('日本-02').closest('[role="row"]') as HTMLElement
    fireEvent.click(failedRow)
    await waitFor(() =>
      expect(screen.getByText(/内核未安装：版本锁缺少官方 sha256/)).toBeTruthy(),
    )
  })

  it('运行中 SSE 发来 results:null 也不崩溃，显示「正在跑第一个节点」', async () => {
    // 回归 P1-1：旧引擎 Job.clone() 把空结果序列化成 null，页面读
    // job.results.length 会 TypeError。这里故意把畸形帧喂给真实的 SSE 解码链路。
    const malformed = {
      ...runningJob(),
      results: null,
    } as unknown as RunJob
    mockApi(routes({ events: hangingStream(malformed) }).list, m2Meta())
    renderRoute('/runs')

    await screen.findByLabelText('选择待检查节点')
    fireEvent.click(screen.getByRole('button', { name: '全选' }))
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    await waitFor(() => expect(screen.getByText('正在跑第一个节点')).toBeTruthy())
    expect(screen.getByRole('button', { name: '取消任务' })).toBeTruthy()
    expect(screen.queryByText(/TypeError|Cannot read properties of null/)).toBeNull()
  })

  it('取消前先确认：说明已完成部分与不可续跑，确认后才发请求', async () => {
    const { list } = routes({ events: hangingStream(runningJob()) })
    const api = mockApi(list, m2Meta())
    renderRoute('/runs')

    const selector = await screen.findByLabelText('选择待检查节点')
    expect(within(selector).getByText('香港-01')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '全选' }))
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    const cancelSent = () =>
      api.calls.some(
        (call) => call.method === 'POST' && call.url.pathname === '/api/v1/runs/run_live_1/cancel',
      )

    // 运行中点「取消任务」：先弹确认框、说明后果，此时不发任何请求
    fireEvent.click(await screen.findByRole('button', { name: '取消任务' }))
    const confirm = await screen.findByTestId('cancel-confirm')
    expect(confirm.textContent).toContain('已完成')
    expect(confirm.textContent).toContain('保留')
    expect(confirm.textContent).toContain('不可续跑')
    expect(cancelSent()).toBe(false)

    // 「继续运行」只是关掉确认框，检查继续跑
    fireEvent.click(within(confirm).getByRole('button', { name: '继续运行' }))
    await waitFor(() => expect(screen.queryByTestId('cancel-confirm')).toBeNull())
    expect(cancelSent()).toBe(false)
    expect(screen.getByRole('button', { name: '取消任务' })).toBeTruthy()

    // 再次取消并确认：这时才真正 POST 到取消端点，确认框随后关闭
    fireEvent.click(screen.getByRole('button', { name: '取消任务' }))
    fireEvent.click(
      within(await screen.findByTestId('cancel-confirm')).getByRole('button', {
        name: '确认取消',
      }),
    )
    await waitFor(() => expect(cancelSent()).toBe(true))
    await waitFor(() => expect(screen.queryByTestId('cancel-confirm')).toBeNull())
  })

  it('已有任务在跑时把 409 如实显示，不假装成功', async () => {
    const { list } = routes({ createStatus: 409 })
    mockApi(list, m2Meta())
    renderRoute('/runs')

    const selector = await screen.findByLabelText('选择待检查节点')
    expect(within(selector).getByText('香港-01')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '全选' }))
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    await waitFor(() => expect(screen.getByText('操作未完成')).toBeTruthy())
    expect(screen.getByText(/已有检查任务在运行/)).toBeTruthy()
  })

  it('四种判定各自有独立文案，blocked/unknown 不借用「正常」', async () => {
    const job: RunJob = {
      ...finishedJob(),
      results: [
        {
          nodeId: 'node-hk',
          nodeName: '香港-01',
          protocol: 'ss',
          status: 'blocked',
          exitIp: { status: 'ok', latencyMs: 90, ip: '203.0.113.8', httpStatus: 200 },
          purity: { status: 'restricted', latencyMs: 150, httpStatus: 200, detail: '代理头泄漏：x-forwarded-for' },
          ai: { chatgpt: { status: 'blocked', latencyMs: 210, httpStatus: 403 } },
          durationMs: 900,
        },
        {
          nodeId: 'node-jp',
          nodeName: '日本-02',
          protocol: 'vmess',
          status: 'restricted',
          exitIp: { status: 'ok', latencyMs: 110, ip: '203.0.113.9', httpStatus: 200 },
          purity: { status: 'ok', latencyMs: 160, httpStatus: 200 },
          streaming: { netflix: { status: 'restricted', latencyMs: 320, httpStatus: 404 } },
          durationMs: 1100,
        },
      ],
    }
    mockApi(
      routes({
        events: sseBody([
          { id: 1, type: 'started', job: runningJob() },
          { id: 2, type: 'finished', job },
        ]),
      }).list,
      m2Meta(),
    )
    renderRoute('/runs')

    await screen.findByLabelText('选择待检查节点')
    fireEvent.click(screen.getByRole('button', { name: '全选' }))
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    const table = await screen.findByRole('table', { name: '检查结果' })
    const blockedRow = within(table).getByText('香港-01').closest('[role="row"]') as HTMLElement
    const restrictedRow = within(table).getByText('日本-02').closest('[role="row"]') as HTMLElement
    // 第 2 格是「判定」徽标：四种判定必须各有独立文案
    const statusCell = (row: HTMLElement) => {
      const cell = within(row).getAllByRole('cell')[1]
      if (!cell) throw new Error('结果行缺少判定单元格')
      return cell
    }
    await waitFor(() => expect(within(statusCell(blockedRow)).getByText('拦截')).toBeTruthy())
    expect(within(statusCell(restrictedRow)).getByText('受限')).toBeTruthy()
    expect(within(statusCell(blockedRow)).queryByText('正常')).toBeNull()
    expect(within(statusCell(restrictedRow)).queryByText('正常')).toBeNull()
  })
})

describe('检查任务页的运行语义（Word 表14 / 5.2.2④）', () => {
  it('运行模式、检查项与测速体积随请求下发', async () => {
    const { list } = routes()
    const api = mockApi(list, m2Meta())
    renderRoute('/runs')

    const selector = await screen.findByLabelText('选择待检查节点')
    const [firstNodeCheckbox] = within(selector).getAllByRole('checkbox')
    fireEvent.click(firstNodeCheckbox as HTMLInputElement)
    fireEvent.change(screen.getByLabelText('运行模式'), { target: { value: 'full-refresh' } })
    fireEvent.click(screen.getByLabelText('测速'))
    fireEvent.change(await screen.findByLabelText('单节点下载量'), { target: { value: '25' } })
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    await waitFor(() => expect(api.calls.some((call) => call.method === 'POST')).toBe(true))
    const created = api.calls.find((call) => call.method === 'POST' && call.url.pathname === '/api/v1/runs')
    expect(created?.body).toEqual({
      nodeIds: ['node-hk'],
      speedTest: true,
      checkItems: ['ai', 'streaming', 'purity', 'speed'],
      speedVolumeMB: 25,
      runMode: 'full-refresh',
    })
  })

  it('完成后运行计数取当前列表并失效 meta（第8项）', async () => {
    const { list } = routes()
    mockApi(list, m2Meta({ counts: { subscriptions: 1, nodes: 2, runs: 0 } }))
    renderRoute('/runs')

    // 完成事件前：需要先发起一次检查（POST），SSE finished 后重取列表
    const selector = await screen.findByLabelText('选择待检查节点')
    const [firstNodeCheckbox] = within(selector).getAllByRole('checkbox')
    fireEvent.click(firstNodeCheckbox as HTMLInputElement)
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    // Qoder v4 第8项：meta 计数陈旧（counts.runs=0），运行计数必须取当前列表
    // （2 条=注入的 finished + 内存中的任务），而不是陈旧 meta；handleFinished
    // 同时 invalidate ENGINE_META_KEY（下一个挂载 meta 查询的页面会取到新值）。
    await waitFor(() => expect(screen.getByTestId('runs-count').textContent).toContain('2'), { timeout: 8000 })
    await waitFor(() => expect(screen.queryByText('0 次运行')).toBeNull())
  })

  it('排队中的任务显示排队位置与运行模式', async () => {
    const queued: RunJob = {
      ...runningJob(),
      status: 'queued',
      queuePosition: 2,
      runMode: 'offline-recalc',
    }
    const { list } = routes({ runs: [queued], events: hangingStream(queued) })
    mockApi(list, m2Meta())
    renderRoute('/runs')

    expect(await screen.findByTestId('run-queue-position')).toBeTruthy()
    expect(screen.getByTestId('run-queue-position').textContent).toContain('排队中 · 第 2 位')
    expect(screen.getAllByText('离线重算').length).toBeGreaterThan(0)
  })

  it('出口漂移在结果里标出「漂移」或「一致」', async () => {
    const running = runningJob()
    const finished = finishedJob()
    finished.runMode = 'full-refresh'
    const [hongKong, japan] = finished.results
    if (!hongKong || !japan) throw new Error('夹具应含两个节点结果')
    hongKong.drift = {
      previousExitIp: '198.51.100.1',
      changed: true,
      message: '本次检查检测到 IP 变化，纯净度已重新计算',
    }
    japan.drift = {
      previousExitIp: '203.0.113.7',
      changed: false,
      message: '与上次检查一致',
    }
    const { list } = routes({
      runs: [running],
      events: sseBody([
        { id: 1, type: 'started', job: running },
        { id: 2, type: 'finished', job: finished },
      ]),
    })
    mockApi(list, m2Meta())
    renderRoute('/runs')

    const table = await screen.findByRole('table', { name: '检查结果' })
    await waitFor(() => expect(within(table).getByTestId('drift-node-hk')).toBeTruthy())
    expect(within(table).getByTestId('drift-node-hk').textContent).toBe('漂移')
    expect(within(table).getByTestId('drift-node-jp').textContent).toBe('一致')
    expect(within(table).getByTestId('drift-node-hk').getAttribute('title')).toBe(
      '本次检查检测到 IP 变化，纯净度已重新计算',
    )
  })
})

describe('检查范围（Word 表14 按地区）', () => {
  it('全部节点不需要勾选节点，请求带 scope.all', async () => {
    const { list } = routes()
    const api = mockApi(list, m2Meta())
    renderRoute('/runs')

    await screen.findByLabelText('选择待检查节点')
    fireEvent.change(screen.getByLabelText('检查范围'), { target: { value: 'all' } })
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    await waitFor(() => expect(api.calls.some((call) => call.method === 'POST')).toBe(true))
    const created = api.calls.find(
      (call) => call.method === 'POST' && call.url.pathname === '/api/v1/runs',
    )
    expect(created?.body).toEqual({
      speedTest: false,
      checkItems: ['ai', 'streaming', 'purity'],
      speedVolumeMB: 10,
      runMode: 'incremental',
      scope: { kind: 'all' },
    })
  })

  it('按订阅范围带 subscriptionId，流量告警按订阅节点数计算', async () => {
    const { list } = routes()
    const api = mockApi(
      [
        ...list,
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () =>
            json({ items: [{ ...TEST_SUBSCRIPTION, nodeCount: 2 }], total: 1 }),
        },
      ],
      m2Meta(),
    )
    renderRoute('/runs')

    await screen.findByLabelText('选择待检查节点')
    fireEvent.change(screen.getByLabelText('检查范围'), { target: { value: 'subscription' } })
    fireEvent.change(await screen.findByLabelText('按订阅选择'), {
      target: { value: TEST_SUBSCRIPTION.id },
    })
    fireEvent.click(screen.getByLabelText('测速'))
    // 表14：流量告警分母 = 该订阅节点数（2 × 10 MB = 0.02 GB）
    expect(screen.getByTestId('traffic-warning').textContent).toContain('2 节点 × 10 MB')
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    await waitFor(() => expect(api.calls.some((call) => call.method === 'POST')).toBe(true))
    const created = api.calls.find(
      (call) => call.method === 'POST' && call.url.pathname === '/api/v1/runs',
    )
    expect((created?.body as { scope?: { kind?: string; subscriptionId?: string } }).scope).toEqual({
      kind: 'subscription',
      subscriptionId: TEST_SUBSCRIPTION.id,
    })
  })

  it('按地区只把选中的地区代码发给引擎', async () => {
    const regional = [
      makeNode({ id: 'node-hk', name: '香港-01', region: 'HK' }),
      makeNode({ id: 'node-jp', name: '日本-02', region: 'JP' }),
      makeNode({ id: 'node-xx', name: '未知地区-03' }),
    ]
    const { list } = routes({ nodes: regional })
    const api = mockApi(list, m2Meta())
    renderRoute('/runs')

    await screen.findByLabelText('选择待检查节点')
    const regionOption = screen.getByRole('option', { name: '按地区' }) as HTMLOptionElement
    expect(regionOption.disabled).toBe(false)
    fireEvent.change(screen.getByLabelText('检查范围'), { target: { value: 'region' } })
    fireEvent.click(await screen.findByLabelText('HK'))
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    await waitFor(() => expect(api.calls.some((call) => call.method === 'POST')).toBe(true))
    const created = api.calls.find(
      (call) => call.method === 'POST' && call.url.pathname === '/api/v1/runs',
    )
    expect(created?.body).toEqual({
      speedTest: false,
      checkItems: ['ai', 'streaming', 'purity'],
      speedVolumeMB: 10,
      runMode: 'incremental',
      scope: { kind: 'region', regions: ['HK'] },
    })
  })
})

describe('运行历史保留与分页（Qoder v4 第4项）', () => {  /** 250 条终态记录：超过旧实现 200 条静默上限，用来证明不丢弃、可见、可翻页。 */
  function manyRuns(total: number): RunJob[] {
    return Array.from({ length: total }, (_, index) => {
      const sequence = total - index
      return {
        ...finishedJob(),
        id: `run_${String(sequence).padStart(3, '0')}`,
        createdAt: `2026-11-0${1 + (index % 5)}T07:00:00+08:00`,
        startedAt: `2026-11-0${1 + (index % 5)}T07:00:00+08:00`,
        finishedAt: `2026-11-0${1 + (index % 5)}T07:00:04+08:00`,
      }
    })
  }

  it('250 条记录全量可见：首屏 10 行、总数写明、翻到末页能看到第 250 条', async () => {
    const runs = manyRuns(250)
    const { list } = routes({ runs })
    mockApi(list, m2Meta())

    renderRoute('/runs')
    const table = await screen.findByTestId('run-history')
    expect(screen.getByTestId('runs-count').textContent).toContain('250')

    // 每页 10 条（表17 同口径），表头 1 行 + 数据 10 行
    const firstPageRows = within(table).getAllByRole('row')
    expect(firstPageRows).toHaveLength(11)
    const pagination = screen.getByTestId('run-history-pagination')
    expect(pagination.textContent).toContain('共 250 条')
    expect(pagination.textContent).toContain('第 1 / 25 页')
    // 操作列结构：每行都有独立操作单元，10 列不再把按钮挤出表格
    expect(table.querySelectorAll('.app-cell-actions')).toHaveLength(10)

    fireEvent.click(screen.getByRole('button', { name: '运行历史下一页' }))
    await waitFor(() =>
      expect(screen.getByTestId('run-history-pagination').textContent).toContain('第 2 / 25 页'),
    )
    expect(within(table).getAllByRole('row')[1]?.textContent).toContain('run_240')

    // 直接翻到最后一页：第 250 条（run_001）仍在，没有被静默截断
    const next = screen.getByRole('button', { name: '运行历史下一页' })
    for (let index = 2; index < 25; index += 1) {
      fireEvent.click(next)
    }
    await waitFor(() =>
      expect(screen.getByTestId('run-history-pagination').textContent).toContain('第 25 / 25 页'),
    )
    const lastRows = within(table).getAllByRole('row')
    expect(lastRows).toHaveLength(11)
    expect(lastRows[10]?.textContent).toContain('run_001')
    // 末页每行仍带「查看报告」，可进入单次检查报告
    expect(within(lastRows[10] as HTMLElement).getByRole('button', { name: '查看报告' })).toBeTruthy()
    expect(lastRows[10]?.querySelector('.app-cell-actions')).toBeTruthy()
  })

  it('记录数不是整页时末页只显示剩余行，并且不把上一页的行漏到末页', async () => {
    const runs = manyRuns(13)
    const { list } = routes({ runs })
    mockApi(list, m2Meta())

    renderRoute('/runs')
    const table = await screen.findByTestId('run-history')
    expect(screen.getByTestId('run-history-pagination').textContent).toContain('第 1 / 2 页')
    fireEvent.click(screen.getByRole('button', { name: '运行历史下一页' }))
    await waitFor(() =>
      expect(screen.getByTestId('run-history-pagination').textContent).toContain('第 2 / 2 页'),
    )
    const rows = within(table).getAllByRole('row')
    expect(rows).toHaveLength(4) // 表头 + 3 条
    expect(rows[3]?.textContent).toContain('run_001')
  })
})

describe('强退留下的中断运行（Task 6）', () => {
  /** 上次退出时还没跑完的任务：对账后状态是 interrupted，已完成 1 / 共 2。 */
  function interruptedJob(): RunJob {
    const done = finishedJob()
    const [firstResult] = done.results
    if (!firstResult) throw new Error('夹具应含节点结果')
    return {
      ...done,
      id: 'run_interrupted_1',
      status: 'interrupted',
      finishedAt: undefined,
      completed: 1,
      total: 2,
      results: [firstResult],
      scope: { kind: 'manual', nodeIds: ['node-hk', 'node-jp'] },
      checkItems: ['ai', 'streaming', 'purity'],
      speedTest: false,
      speedVolumeMb: 10,
      runMode: 'incremental',
      trigger: 'manual',
    }
  }

  it('历史里显示「已中断」：不当成在跑，也不给取消入口，进度如实保留', async () => {
    const { list } = routes({ runs: [interruptedJob()] })
    mockApi(list, m2Meta())
    renderRoute('/runs')

    const table = await screen.findByTestId('run-history')
    await waitFor(() => expect(within(table).getByText('已中断')).toBeTruthy())
    // 幽灵任务的关键症状是「永远运行中」：这里必须已经不成立
    expect(within(table).queryByText('运行中')).toBeNull()
    expect(screen.queryByRole('button', { name: '取消任务' })).toBeNull()
    // 已完成进度保留：1 / 2，不是 0 / 2 也不是 2 / 2
    expect(within(table).getByText('1 / 2')).toBeTruthy()
  })

  it('给出可见的重跑路径：按原范围与原检查项重新发起', async () => {
    const { list } = routes({ runs: [interruptedJob()] })
    const api = mockApi(list, m2Meta())
    renderRoute('/runs')

    const table = await screen.findByTestId('run-history')
    await waitFor(() =>
      expect(within(table).getAllByRole('button', { name: '重新发起' }).length).toBeGreaterThan(0),
    )
    fireEvent.click(within(table).getAllByRole('button', { name: '重新发起' })[0] as HTMLElement)

    await waitFor(() =>
      expect(
        api.calls.some((call) => call.method === 'POST' && call.url.pathname === '/api/v1/runs'),
      ).toBe(true),
    )
    const created = api.calls.find(
      (call) => call.method === 'POST' && call.url.pathname === '/api/v1/runs',
    )
    expect(created?.body).toEqual({
      scope: { kind: 'manual', nodeIds: ['node-hk', 'node-jp'] },
      speedTest: false,
      checkItems: ['ai', 'streaming', 'purity'],
      speedVolumeMB: 10,
      runMode: 'incremental',
    })
  })

  it('报告里写明不可续跑，已完成部分仍可复核', async () => {
    const { list } = routes({ runs: [interruptedJob()] })
    mockApi(list, m2Meta())
    renderRoute('/runs')

    const table = await screen.findByTestId('run-history')
    await waitFor(() => expect(within(table).getByText('已中断')).toBeTruthy())
    fireEvent.click(within(table).getByRole('button', { name: '查看报告' }))

    const notice = await screen.findByTestId('report-interrupted')
    expect(notice.textContent).toContain('不能续跑')
    expect(notice.textContent).toContain('重新发起')
    expect(screen.getByTestId('kpi-reach').textContent).toContain('实际完成 1')
  })

  it('报告副标题按状态写「中断于」与有限终止时间，不给永远走字的「进行中」', async () => {
    // 对账后的记录带有限 finishedAt（与 interruptedAt 同值）：副标题必须按状态
    // 写「中断于 <时间>」，而不是退回「完成 进行中」、耗时一直增长。
    const job = { ...interruptedJob(), finishedAt: '2026-11-07T04:10:00Z' }
    const { list } = routes({ runs: [job] })
    mockApi(list, m2Meta())
    renderRoute('/runs')

    const table = await screen.findByTestId('run-history')
    await waitFor(() => expect(within(table).getByText('已中断')).toBeTruthy())
    fireEvent.click(within(table).getByRole('button', { name: '查看报告' }))

    await waitFor(() => expect(screen.getByText(/中断于/)).toBeTruthy())
    expect(screen.queryByText(/进行中/)).toBeNull()
  })
})

describe('运行中排队与离线 AI 确认（PRD 5.1.1（1）② / 5.1.3）', () => {
  function queuedNextJob(): RunJob {
    return { ...runningJob(), id: 'run_queued_2', status: 'queued', queuePosition: 1 }
  }

  it('运行中仍可调整手动范围节点，并把下一项排入队列', async () => {
    const running = runningJob()
    const { list } = routes({
      runs: [running],
      events: hangingStream(running),
      createJob: queuedNextJob,
    })
    const api = mockApi(list, m2Meta())
    renderRoute('/runs')

    const selector = await screen.findByLabelText('选择待检查节点')
    const checkboxes = within(selector).getAllByRole('checkbox') as HTMLInputElement[]
    // 运行中不该锁住勾选：用户要选的是「下一项」的节点
    expect(checkboxes.every((box) => !box.disabled)).toBe(true)

    fireEvent.click(checkboxes[1] as HTMLInputElement)
    // 按钮保持「排队」语义，而不是含糊的「开始检查」
    const startButton = screen.getByRole('button', { name: /排入队列/ })
    fireEvent.click(startButton)

    await waitFor(() => expect(screen.getByTestId('queued-next')).toBeTruthy())
    expect(screen.getByTestId('queued-next').textContent).toContain('第 1 位')
    // 当前任务卡仍显示真正在跑的那条，不被排队任务顶掉
    expect(screen.getByText(/第 0 \/ 共 2 个节点/)).toBeTruthy()
    expect(screen.queryByTestId('run-queue-position')).toBeNull()

    const created = api.calls.find(
      (call) => call.method === 'POST' && call.url.pathname === '/api/v1/runs',
    )
    expect(created?.body).toEqual(expect.objectContaining({ nodeIds: ['node-jp'] }))
  })

  it('离线且勾了 AI 时先确认；改检查项不创建任务并回到检查项编辑', async () => {
    const { list } = routes({ network: 'offline' })
    const api = mockApi(list, m2Meta())
    renderRoute('/runs')

    const selector = await screen.findByLabelText('选择待检查节点')
    fireEvent.click(within(selector).getAllByRole('checkbox')[0] as HTMLInputElement)
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    const dialog = await screen.findByTestId('offline-confirm')
    // 文案口径来自 PRD 5.1.1（1）② 异常场景：不能把结论归咎于节点
    expect(dialog.textContent).toContain('检测不到外网')
    expect(dialog.textContent).toContain('不是节点的问题')
    expect(api.count('/api/v1/runs', 'POST')).toBe(0)

    fireEvent.click(within(dialog).getByRole('button', { name: '改检查项' }))
    await waitFor(() => expect(screen.queryByTestId('offline-confirm')).toBeNull())
    // 取消 = 不创建任务，并把焦点交还检查项
    expect(api.count('/api/v1/runs', 'POST')).toBe(0)
    expect(screen.getByTestId('check-items-hint')).toBeTruthy()
    expect(document.activeElement).toBe(screen.getByLabelText('检查项'))
  })

  it('离线确认后明确继续：只创建一次任务', async () => {
    const { list } = routes({ network: 'offline' })
    const api = mockApi(list, m2Meta())
    renderRoute('/runs')

    const selector = await screen.findByLabelText('选择待检查节点')
    fireEvent.click(within(selector).getAllByRole('checkbox')[0] as HTMLInputElement)
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    const dialog = await screen.findByTestId('offline-confirm')
    const continueButton = within(dialog).getByRole('button', { name: '仍然现在跑' })
    // 连点两下也只能落一次任务：确认路径必须自己防重入
    fireEvent.click(continueButton)
    fireEvent.click(continueButton)

    await waitFor(() => expect(api.count('/api/v1/runs', 'POST')).toBe(1))
    await waitFor(() => expect(screen.queryByTestId('offline-confirm')).toBeNull())
    await new Promise((resolve) => setTimeout(resolve, 30))
    expect(api.count('/api/v1/runs', 'POST')).toBe(1)
  })

  it('在线时不弹确认，直接创建任务', async () => {
    const { list } = routes({ network: 'online' })
    const api = mockApi(list, m2Meta())
    renderRoute('/runs')

    const selector = await screen.findByLabelText('选择待检查节点')
    fireEvent.click(within(selector).getAllByRole('checkbox')[0] as HTMLInputElement)
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    await waitFor(() => expect(api.count('/api/v1/runs', 'POST')).toBe(1))
    expect(screen.queryByTestId('offline-confirm')).toBeNull()
  })

  it('未勾 AI 服务时不探测联网状态，也不弹确认', async () => {
    const { list } = routes({ network: 'offline' })
    const api = mockApi(list, m2Meta())
    renderRoute('/runs')

    const selector = await screen.findByLabelText('选择待检查节点')
    fireEvent.click(within(selector).getAllByRole('checkbox')[0] as HTMLInputElement)
    fireEvent.click(screen.getByLabelText('AI 服务'))
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    await waitFor(() => expect(api.count('/api/v1/runs', 'POST')).toBe(1))
    expect(api.count('/api/v1/network/status')).toBe(0)
    expect(screen.queryByTestId('offline-confirm')).toBeNull()
  })

  it('联网状态未知时不冒充离线：不弹确认，照常创建', async () => {
    const { list } = routes({ network: 'unknown' })
    const api = mockApi(list, m2Meta())
    renderRoute('/runs')

    const selector = await screen.findByLabelText('选择待检查节点')
    fireEvent.click(within(selector).getAllByRole('checkbox')[0] as HTMLInputElement)
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    await waitFor(() => expect(api.count('/api/v1/runs', 'POST')).toBe(1))
    expect(screen.queryByTestId('offline-confirm')).toBeNull()
  })

  it('联网探测失败时按未知处理：不弹确认，照常创建', async () => {
    const { list } = routes({ network: 'error' })
    const api = mockApi(list, m2Meta())
    renderRoute('/runs')

    const selector = await screen.findByLabelText('选择待检查节点')
    fireEvent.click(within(selector).getAllByRole('checkbox')[0] as HTMLInputElement)
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    await waitFor(() => expect(api.count('/api/v1/runs', 'POST')).toBe(1))
    expect(screen.queryByTestId('offline-confirm')).toBeNull()
  })
})

describe('报告快照新鲜度（a7：刚结束就点查看报告）', () => {
  it('列表还没刷新到终态时，报告用 SSE 的终态快照而不是列表里的空结果', async () => {

    // GET /runs 永远返回「运行中、results 为空」的旧快照：模拟 refetch 尚未落地。
    const stale: RunJob = { ...runningJob(), id: 'run_stale_1' }
    const finished: RunJob = { ...finishedJob(), id: 'run_stale_1' }
    const list: MockRoute[] = [
      {
        method: 'GET',
        path: '/api/v1/nodes',
        respond: () => json({ items: NODES, total: NODES.length, matched: NODES.length }),
      },
      { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [stale], total: 1 }) },
      { method: 'POST', path: '/api/v1/runs', respond: () => json(stale, 202) },
      {
        method: 'GET',
        path: /^\/api\/v1\/runs\/[^/]+\/events$/,
        respond: () =>
          sseBody([
            { id: 1, type: 'started', job: stale },
            { id: 2, type: 'finished', job: finished },
          ]),
      },
    ]
    mockApi(list, m2Meta())
    renderRoute('/runs')

    const pending = await screen.findByLabelText('选择待检查节点')
    fireEvent.click(within(pending).getAllByRole('checkbox')[0] as HTMLInputElement)
    // 列表里已有运行中的旧快照：按钮按排队语义显示「排入队列」。
    fireEvent.click(screen.getByRole('button', { name: /排入队列|开始检查/ }))
    await waitFor(() => expect(screen.getByTestId('runs-count')).toBeTruthy())
    // SSE 终态落地后，列表里那条仍是空结果的运行中快照
    await waitFor(() => expect(screen.getAllByRole('button', { name: '查看报告' }).length).toBeGreaterThan(0))
    fireEvent.click(screen.getAllByRole('button', { name: '查看报告' })[0] as HTMLElement)

    const reach = await screen.findByTestId('kpi-reach')
    // 结果是 1 个 ok + 1 个 unknown(带 error)：分母只算可检查的 1 个 → 100%
    expect(reach.textContent).toContain('100%')
    expect(reach.textContent).not.toContain('分母 0')
  })
})

// ── Task 14R：报告卡可达性（真实 1280×800 窗口里点开报告必须看得见）──

describe('待检查节点分页（251 节点回归）', () => {
  const MANY_NODES: ProxyNode[] = Array.from({ length: 251 }, (_, index) =>
    makeNode({ id: `node-${index + 1}`, name: `节点-${String(index + 1).padStart(3, '0')}` }),
  )

  const checkboxes = () =>
    within(screen.getByLabelText('选择待检查节点')).getAllByRole('checkbox')

  it('每页 250、跨页勾选保留、全选覆盖末页、取消全选清空', async () => {
    const { list } = routes({ nodes: MANY_NODES })
    mockApi(list, m2Meta())
    renderRoute('/runs')

    await screen.findByLabelText('选择待检查节点')
    expect(checkboxes()).toHaveLength(250)
    const pagination = screen.getByTestId('node-list-pagination')
    expect(pagination.textContent).toContain('共 251 个节点')
    expect(pagination.textContent).toContain('第 1 / 2 页')

    // 第一页勾选一个节点，翻到第二页再勾选
    fireEvent.click(checkboxes()[0] as HTMLInputElement)
    fireEvent.click(screen.getByRole('button', { name: '待检查节点下一页' }))
    await waitFor(() =>
      expect(screen.getByTestId('node-list-pagination').textContent).toContain('第 2 / 2 页'),
    )
    const pageTwo = checkboxes()
    expect(pageTwo).toHaveLength(1)
    fireEvent.click(pageTwo[0] as HTMLInputElement)

    // 返回第一页：勾选保留，计数为 2
    fireEvent.click(screen.getByRole('button', { name: '待检查节点上一页' }))
    await waitFor(() =>
      expect(screen.getByTestId('node-list-pagination').textContent).toContain('第 1 / 2 页'),
    )
    expect((checkboxes()[0] as HTMLInputElement).checked).toBe(true)
    expect(screen.getByText(/已选 2 \/ 251/)).toBeTruthy()

    // 全选覆盖所有页（含末页）：已选计数变成 251
    fireEvent.click(screen.getByRole('button', { name: '全选' }))
    expect(screen.getByText(/已选 251 \/ 251/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '待检查节点下一页' }))
    await waitFor(() =>
      expect(screen.getByTestId('node-list-pagination').textContent).toContain('第 2 / 2 页'),
    )
    expect((checkboxes()[0] as HTMLInputElement).checked).toBe(true)

    // 取消全选：全部节点计数清零
    fireEvent.click(screen.getByRole('button', { name: '取消全选' }))
    expect(screen.getByText(/已选 0 \/ 251/)).toBeTruthy()
    expect((checkboxes()[0] as HTMLInputElement).checked).toBe(false)
  })
})

describe('报告卡可达性（a7：点「查看报告」后要看得见报告）', () => {
  it('打开报告时把报告卡滚入视口，关闭后不再继续滚', async () => {
    const { list } = routes({ runs: [finishedJob()] })
    mockApi(list, m2Meta())
    renderRoute('/runs')

    // jsdom 不实现 scrollIntoView：装一个探针，记录「谁在什么时候被滚过」。
    const calls: Array<{ cls: string; options: unknown }> = []
    const proto = Element.prototype as unknown as Record<string, unknown>
    const original = proto.scrollIntoView
    proto.scrollIntoView = function (this: Element, options?: unknown) {
      calls.push({ cls: String(this.className ?? ''), options })
    }
    try {
      const reportButton = await screen.findByRole('button', { name: '查看报告' })
      fireEvent.click(reportButton)
      await screen.findByTestId('kpi-reach')

      expect(calls).toHaveLength(1)
      expect(calls[0]?.options).toEqual({ block: 'start' })
      // 滚的是报告卡的定位包裹层，不是别的元素（也不改页面结构）。
      expect(calls[0]?.cls).toContain('app-report-anchor')

      // 关闭报告后不该再触发滚动（只在「打开」这一下发生）。
      fireEvent.click(screen.getByRole('button', { name: '关闭报告' }))
      await waitFor(() => expect(screen.queryByTestId('kpi-reach')).toBeNull())
      expect(calls).toHaveLength(1)
    } finally {
      proto.scrollIntoView = original
    }
  })
})

// ── 检查任务 / 趋势 / 推荐 设计层不变式（源码级，同概览页先例）──

describe('检查任务 / 趋势 / 推荐设计层不变式', () => {
  const css = readFileSync(resolve(process.cwd(), 'frontend/src/styles/global.css'), 'utf8')
  // 页面作用域块：从 t14 分节注释到 t13 分节注释之前。
  const start = css.indexOf('页面作用域：检查任务 / 趋势 / 推荐（.app-page--t14-text）')
  const end = css.indexOf('页面作用域：概览 / 节点管理（.app-page--t13-text）')
  const block = start >= 0 && end > start ? css.slice(start, end) : ''

  it('三页根元素挂载本批页面作用域类（源码级）', () => {
    for (const file of ['RunsPage.tsx', 'TrendsPage.tsx', 'RecommendPage.tsx']) {
      const src = readFileSync(resolve(process.cwd(), `frontend/src/pages/${file}`), 'utf8')
      expect(src, file).toContain('app-page app-page--t14-text')
    }
  })

  it('页面作用域只放栅格与组件尺寸，不再整页覆盖字号', () => {
    expect(block.length).toBeGreaterThan(0)
    expect(block).toMatch(/\.app-page--t14-text\s*\{[^}]*gap:\s*14px/)
    expect(block).not.toMatch(/\.app-page--t14-text\s*\{[^}]*font-size:/)
    expect(block).not.toMatch(/:is\(/)
    expect(block).toMatch(/\.app-page--t14-text \.app-chart-grid\s*\{[^}]*gap:\s*16px/)
    expect(block).toMatch(/\.app-page--t14-text \.app-recommend-grid\s*\{[^}]*gap:\s*16px/)
    // 表格行高自适应：文本换行时不会被固定行高裁切。
    expect(block).toMatch(/\.app-page--t14-text \.app-table__row\s*\{[^}]*min-height:\s*40px/)
    expect(block).toMatch(/\.app-page--t14-text \.app-table__head\s*\{[^}]*height:\s*32px/)
  })

  it('发起表单压成横向参数栏，节点列表两列并限高', () => {
    expect(block).toMatch(/\.app-page--t14-text \.app-run-semantics\s*\{[^}]*margin:\s*0 0 12px/)
    expect(block).toMatch(
      /\.app-page--t14-text \.app-check-list\s*\{[^}]*grid-template-columns:\s*repeat\(2, minmax\(0, 1fr\)\);[^}]*max-height:\s*152px/,
    )
    expect(block).toMatch(/\.app-page--t14-text fieldset\.app-run-field\s*\{[^}]*flex-direction:\s*row/)
  })

  it('图表与运行进度条：进度条走强调色，图例/热力图说明用辅助字号令牌', () => {
    expect(block).toMatch(/\.app-page--t14-text \.app-chart__svg text\s*\{[^}]*font-size:\s*15px/)
    expect(block).toMatch(
      /\.app-page--t14-text \.app-run-meter__fill\s*\{[^}]*background:\s*var\(--color-accent\)/,
    )
    expect(block).toMatch(/\.app-page--t14-text \.app-run-meter__pct\s*\{[^}]*font-size:\s*var\(--text-metric\)/)
    expect(block).toMatch(/\.app-page--t14-text \.app-chart-legend\s*\{[^}]*font-size:\s*var\(--text-body-sm\)/)
  })

  it('作用域纪律：页面作用域块内每条选择器都挂 .app-page--t14-text', () => {
    const ruleSelectors = [...block.matchAll(/(?:^|\n)\s*([^{}\n][^{}]*?)\{/g)]
      .map((m) => (m[1] ?? '').replace(/\/\*[\s\S]*?\*\//g, '').trim())
      .filter((sel) => sel.length > 0)
    expect(ruleSelectors.length).toBeGreaterThan(20)
    for (const sel of ruleSelectors) {
      expect(sel.includes('.app-page--t14-text') || sel.startsWith('@media'), `越界选择器（未挂页面作用域）：${sel}`).toBe(true)
    }
  })

  it('推荐页：Top 3 综合分用核心指标字号，评分维度 2×2，纯净度明细默认折叠', () => {
    expect(css).toMatch(/\.app-score\s*\{[^}]*font-size:\s*var\(--text-metric\)/)
    expect(css).toMatch(/\.app-dimension-list\s*\{[^}]*grid-template-columns:\s*repeat\(2, minmax\(0, 1fr\)\)/)
    const recommend = readFileSync(resolve(process.cwd(), 'frontend/src/pages/RecommendPage.tsx'), 'utf8')
    expect(recommend).toMatch(/<details className="app-fold">\s*<summary>纯净度评分明细<\/summary>/)
  })
})

/**
 * 运行页的表格语义与键盘激活回归。
 *
 * 这张表是 div 画的（不是 `<table>`），所以 table / row / columnheader / cell 四层
 * 角色必须由 ARIA 自己补齐，否则读屏用户听到的只是一堆无结构的文本。行本身要靠
 * `tabIndex=0` 进入 Tab 序列，再用 Space / Enter 激活——这是「可点击 div 行」的最低
 * 无障碍要求。
 *
 * 这部分现有实现已经是对的（行级 onKeyDown 会先判断 `event.target !== event.currentTarget`，
 * 避免抢走行内「展开 / 查看报告」按钮自己的按键），所以这里只补回归，不改实现。
 */
describe('运行页表格语义与键盘激活（无障碍回归）', () => {
  it('检查结果表：table/row/columnheader/cell 四层角色齐全，行可聚焦', async () => {
    const job = finishedJob()
    mockApi(
      routes({
        events: sseBody([
          { id: 1, type: 'started', job: runningJob() },
          { id: 2, type: 'finished', job },
        ]),
      }).list,
      m2Meta(),
    )
    renderRoute('/runs')

    await screen.findByLabelText('选择待检查节点')
    fireEvent.click(screen.getByRole('button', { name: '全选' }))
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    const table = await screen.findByRole('table', { name: '检查结果' })
    const headers = within(table).getAllByRole('columnheader')
    expect(headers.length).toBeGreaterThan(0)
    expect(headers.map((node) => node.textContent)).toContain('节点')

    const dataRow = (await within(table).findByText('香港-01')).closest(
      '[role="row"]',
    ) as HTMLElement
    // 每行单元格数与表头列数对齐，读屏才不会读到「错列」的结论
    expect(within(dataRow).getAllByRole('cell')).toHaveLength(headers.length)
    // 行必须能 Tab 到
    expect(dataRow.getAttribute('tabindex')).toBe('0')
  })

  it('检查结果行：Space 与 Enter 都能展开/收起详情，且不抢行内按钮的按键', async () => {
    const job = finishedJob()
    mockApi(
      routes({
        events: sseBody([
          { id: 1, type: 'started', job: runningJob() },
          { id: 2, type: 'finished', job },
        ]),
      }).list,
      m2Meta(),
    )
    renderRoute('/runs')

    await screen.findByLabelText('选择待检查节点')
    fireEvent.click(screen.getByRole('button', { name: '全选' }))
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    const table = await screen.findByRole('table', { name: '检查结果' })
    const row = (await within(table).findByText('香港-01')).closest('[role="row"]') as HTMLElement

    // 行内按钮初始是「展开」
    expect(within(row).getByRole('button', { name: '展开' })).toBeTruthy()

    row.focus()
    fireEvent.keyDown(row, { key: ' ' })
    await waitFor(() => expect(within(row).getByRole('button', { name: '收起' })).toBeTruthy())

    // 再按一次 Space 收回
    fireEvent.keyDown(row, { key: ' ' })
    await waitFor(() => expect(within(row).getByRole('button', { name: '展开' })).toBeTruthy())

    // Enter 与 Space 等价
    fireEvent.keyDown(row, { key: 'Enter' })
    await waitFor(() => expect(within(row).getByRole('button', { name: '收起' })).toBeTruthy())
  })

  it('运行历史表：table/row/columnheader/cell 齐全，Space 与 Enter 都能选中该行', async () => {
    const first = { ...finishedJob(), id: 'run_a' }
    const second = { ...finishedJob(), id: 'run_b' }
    const { list } = routes({ runs: [first, second] })
    mockApi(list, m2Meta())
    renderRoute('/runs')

    const history = await screen.findByTestId('run-history')
    expect(history.getAttribute('role')).toBe('table')
    expect(history.getAttribute('aria-label')).toBe('运行历史')

    const headers = within(history).getAllByRole('columnheader')
    expect(headers.length).toBeGreaterThan(0)
    // 表头 1 行 + 2 条历史记录 = 3 行
    expect(within(history).getAllByRole('row')).toHaveLength(3)

    const rowA = within(history).getByText('run_a').closest('[role="row"]') as HTMLElement
    const rowB = within(history).getByText('run_b').closest('[role="row"]') as HTMLElement
    expect(within(rowA).getAllByRole('cell')).toHaveLength(headers.length)
    expect(rowA.getAttribute('tabindex')).toBe('0')
    expect(rowB.getAttribute('tabindex')).toBe('0')

    // Space 选中第二行
    rowB.focus()
    fireEvent.keyDown(rowB, { key: ' ' })
    await waitFor(() => expect(rowB.className).toContain('is-selected'))
    expect(rowA.className).not.toContain('is-selected')

    // Enter 把选中移到第一行
    rowA.focus()
    fireEvent.keyDown(rowA, { key: 'Enter' })
    await waitFor(() => expect(rowA.className).toContain('is-selected'))
    expect(rowB.className).not.toContain('is-selected')
  })
})

describe('EVD-SSE-01: retryPersist 持久化重试', () => {
  function jobWithPersistencePending(): RunJob {
    return {
      ...finishedJob(),
      id: 'run_pending',
      persistencePending: true,
    }
  }

  it('persistencePending 任务显示告警和「重试保存」按钮', async () => {
    const job = jobWithPersistencePending()
    const { list } = routes({
      runs: [job],
      events: sseBody([
        { id: 1, type: 'started', job: runningJob() },
        { id: 2, type: 'finished', job },
      ]),
    })
    mockApi(list, m2Meta())
    renderRoute('/runs')

    // 等待页面加载，点击该任务查看详情
    const history = await screen.findByTestId('run-history')
    const row = within(history).getByText('run_pending').closest('[role="row"]') as HTMLElement
    fireEvent.click(row)

    // 验证显示告警和重试按钮
    await screen.findByText('结果尚未持久化')
    expect(screen.getByText(/任务已完成但写入数据库失败/)).toBeTruthy()
    // 页面上可能有多个「重试保存」（当前任务卡片和历史列表），选第一个（当前任务卡片）
    expect(screen.getAllByRole('button', { name: '重试保存' })[0]).toBeTruthy()
  })

  it('retryPersist 成功（200）后 persistencePending 消失', async () => {
    const jobBefore = jobWithPersistencePending()
    const jobAfter = { ...jobBefore, persistencePending: false }

    const { list, state } = routes({
      runs: [jobBefore],
      events: sseBody([
        { id: 1, type: 'started', job: jobBefore },
        { id: 2, type: 'finished', job: jobBefore },
      ]),
    })

    // 使用 deferred 响应：先捕获 resolve 函数，测试控制何时完成响应
    let resolveRetry: (response: Response) => void = () => {}
    const deferredRetry = new Promise<Response>((resolve) => {
      resolveRetry = resolve
    })

    list.push({
      method: 'POST',
      path: /^\/api\/v1\/runs\/run_pending\/retry$/,
      respond: () => deferredRetry,
    })

    const handle = mockApi(list, m2Meta())
    renderRoute('/runs')

    const history = await screen.findByTestId('run-history')
    const row = within(history).getByText('run_pending').closest('[role="row"]') as HTMLElement
    fireEvent.click(row)

    await screen.findByText('结果尚未持久化')
    const retryButton = screen.getAllByRole('button', { name: '重试保存' })[0]
    expect(retryButton).toBeTruthy()

    // 触发重试请求
    fireEvent.click(retryButton!)

    // 断言请求已发出（恰好一次 POST /retry）
    await waitFor(() => {
      expect(handle.count(/\/retry$/, 'POST')).toBe(1)
    })

    // 验证请求详情：方法和路径
    const retryCall = handle.calls.find((c) => c.method === 'POST' && /\/retry$/.test(c.url.pathname))
    expect(retryCall).toBeTruthy()
    expect(retryCall?.url.pathname).toBe('/api/v1/runs/run_pending/retry')

    // 断言请求进行中：按钮 disabled 且文案为"保存中…"
    await waitFor(() => {
      const savingButtons = screen.queryAllByRole('button', { name: '保存中…' })
      expect(savingButtons.length).toBeGreaterThan(0)
      expect(savingButtons[0]?.hasAttribute('disabled')).toBe(true)
    })

    // 完成响应：更新 state 并返回成功
    state.runs = state.runs.map((r) => (r.id === 'run_pending' ? jobAfter : r))
    resolveRetry(json(jobAfter, 200))

    // 等待响应处理完成：告警消失
    await waitFor(() => {
      expect(screen.queryByText('结果尚未持久化')).toBeNull()
    }, { timeout: 3000 })

    // 重试按钮消失（persistencePending 为 false）
    expect(screen.queryByRole('button', { name: '重试保存' })).toBeNull()
    expect(screen.queryByRole('button', { name: '保存中…' })).toBeNull()
  })

  it('retryPersist 409 冲突时显示具体错误文本', async () => {
    const job = jobWithPersistencePending()
    const { list } = routes({
      runs: [job],
      events: sseBody([
        { id: 1, type: 'started', job },
        { id: 2, type: 'finished', job },
      ]),
    })

    // 使用 deferred 响应
    let resolve409: (response: Response) => void = () => {}
    const deferred409 = new Promise<Response>((resolve) => {
      resolve409 = resolve
    })

    list.push({
      method: 'POST',
      path: /^\/api\/v1\/runs\/run_pending\/retry$/,
      respond: () => deferred409,
    })

    const handle = mockApi(list, m2Meta())
    renderRoute('/runs')

    const history = await screen.findByTestId('run-history')
    const row = within(history).getByText('run_pending').closest('[role="row"]') as HTMLElement
    fireEvent.click(row)

    await screen.findByText('结果尚未持久化')
    const retryBtn = screen.getAllByRole('button', { name: '重试保存' })[0]
    expect(retryBtn).toBeTruthy()

    // 触发请求
    fireEvent.click(retryBtn!)

    // 断言请求已发出
    await waitFor(() => {
      expect(handle.count(/\/retry$/, 'POST')).toBe(1)
    })

    // 断言请求中：按钮 disabled
    await waitFor(() => {
      const savingButtons = screen.queryAllByRole('button', { name: '保存中…' })
      expect(savingButtons.length).toBeGreaterThan(0)
      expect(savingButtons[0]?.hasAttribute('disabled')).toBe(true)
    })

    // 完成响应：返回 409 错误
    resolve409(apiError(409, 'CONFLICT', '任务已被其他进程持久化'))

    // 断言错误 Banner 显示且包含具体错误文本
    await waitFor(() => {
      expect(screen.getByText('操作未完成')).toBeTruthy()
    })

    // 断言具体服务端错误文本可见
    await waitFor(() => {
      expect(screen.getByText(/任务已被其他进程持久化/)).toBeTruthy()
    }, { timeout: 2000 })

    // persistencePending 仍在（失败不改变状态）
    expect(screen.getByText('结果尚未持久化')).toBeTruthy()

    // 重试按钮恢复可点（不再是"保存中…"）
    await waitFor(() => {
      const retryButtons = screen.queryAllByRole('button', { name: '重试保存' })
      expect(retryButtons.length).toBeGreaterThan(0)
      expect(retryButtons[0]?.hasAttribute('disabled')).toBe(false)
    })
  })

  it('retryPersist 503 服务不可用时显示具体错误文本', async () => {
    const job = jobWithPersistencePending()
    const { list } = routes({
      runs: [job],
      events: sseBody([
        { id: 1, type: 'started', job },
        { id: 2, type: 'finished', job },
      ]),
    })

    // 使用 deferred 响应
    let resolve503: (response: Response) => void = () => {}
    const deferred503 = new Promise<Response>((resolve) => {
      resolve503 = resolve
    })

    list.push({
      method: 'POST',
      path: /^\/api\/v1\/runs\/run_pending\/retry$/,
      respond: () => deferred503,
    })

    const handle = mockApi(list, m2Meta())
    renderRoute('/runs')

    const history = await screen.findByTestId('run-history')
    const row = within(history).getByText('run_pending').closest('[role="row"]') as HTMLElement
    fireEvent.click(row)

    await screen.findByText('结果尚未持久化')
    const retryBtn = screen.getAllByRole('button', { name: '重试保存' })[0]
    expect(retryBtn).toBeTruthy()

    // 触发请求
    fireEvent.click(retryBtn!)

    // 断言请求已发出
    await waitFor(() => {
      expect(handle.count(/\/retry$/, 'POST')).toBe(1)
    })

    // 断言请求中：按钮 disabled
    await waitFor(() => {
      const savingButtons = screen.queryAllByRole('button', { name: '保存中…' })
      expect(savingButtons.length).toBeGreaterThan(0)
      expect(savingButtons[0]?.hasAttribute('disabled')).toBe(true)
    })

    // 完成响应：返回 503 错误
    resolve503(apiError(503, 'SERVICE_UNAVAILABLE', '数据库连接失败'))

    // 断言错误 Banner 显示且包含具体错误文本
    await waitFor(() => {
      expect(screen.getByText('操作未完成')).toBeTruthy()
    })

    // 断言具体服务端错误文本可见
    await waitFor(() => {
      expect(screen.getByText(/数据库连接失败/)).toBeTruthy()
    }, { timeout: 2000 })

    // persistencePending 仍在（失败不改变状态）
    expect(screen.getByText('结果尚未持久化')).toBeTruthy()

    // 重试按钮恢复可点（不再是"保存中…"）
    await waitFor(() => {
      const retryButtons = screen.queryAllByRole('button', { name: '重试保存' })
      expect(retryButtons.length).toBeGreaterThan(0)
      expect(retryButtons[0]?.hasAttribute('disabled')).toBe(false)
    })
  })
})
