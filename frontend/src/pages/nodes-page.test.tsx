import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type {
  EngineState,
  ProxyNode,
  PurityScore,
  RunJob,
  RunNodeResult,
  Subscription,
} from '@ipcheck/contracts'
import {
  TEST_SUBSCRIPTION,
  installBridge,
  m1Meta,
  m4Meta,
  makeNode,
  renderRoute,
  resetHarness,
} from '../test/harness'
import { apiError, json, mockApi } from '../test/api-mock'
import type { MockRequest } from '../test/api-mock'
import type { MockRoute } from '../test/api-mock'
import { ImportSubscriptionDialog } from '../components/import-subscription-dialog'

const NODES: ProxyNode[] = [
  makeNode({
    id: 'node-hk',
    name: '香港-01',
    protocol: 'ss',
    host: 'hk1.example.com',
    port: 8388,
    transport: '',
    tls: true,
    hasCredential: true,
  }),
  makeNode({
    id: 'node-jp',
    name: '日本-02',
    protocol: 'vmess',
    host: 'jp.example.com',
    port: 443,
    transport: 'ws',
    tls: true,
    hasCredential: true,
  }),
]

/** 敏感串只存在于引擎内部，任何情况下都不该出现在界面里。 */
const SECRET = 'super-secret-uuid-4f9a'

const PURITY: PurityScore = {
  score: 75,
  finalScore: 75,
  measured: true,
  available: true,
  limited: false,
  rating: '干净',
  ratingKey: 'clean',
  ipType: 'datacenter',
  ipTypeLabel: '机房 IP',
  basis: [],
  deductions: ['机房 ASN −25'],
  unmeasured: [],
  breakdown: [
    {
      key: 'datacenter-asn',
      label: '机房 ASN',
      status: 'hit',
      measured: true,
      count: 1,
      unitDeduct: 25,
      deducted: 25,
      detail: 'AS9009',
    },
  ],
}

/** 表7 八类信息列的数据源：node-hk 有完整检查结果（含漂移），node-jp 从未检查。 */
const LATEST: Record<string, RunNodeResult> = {
  'node-hk': {
    nodeId: 'node-hk',
    nodeName: '香港-01',
    protocol: 'ss',
    status: 'ok',
    exitIp: { status: 'ok', latencyMs: 12, ip: '203.0.113.7' },
    ai: {
      chatgpt: { status: 'ok', latencyMs: 200 },
      claude: { status: 'restricted', latencyMs: 180 },
      gemini: { status: 'unknown', latencyMs: 0, detail: '网络超时' },
    },
    google: { status: 'ok', latencyMs: 42 },
    purity: { status: 'ok', latencyMs: 300 },
    speed: { status: 'ok', latencyMs: 900, mbps: 12.34 },
    drift: {
      previousExitIp: '203.0.113.6',
      changed: true,
      message: '本次检查检测到 IP 变化，纯净度已重新计算',
    },
    durationMs: 1,
  },
}

function listRoutes(
  nodes: ProxyNode[],
  subscription: Subscription = TEST_SUBSCRIPTION,
  latestPayload: Record<string, unknown> = {
    generatedAt: '2026-11-07T04:00:00Z',
    results: LATEST,
  },
): MockRoute[] {
  return [
    {
      method: 'GET',
      path: '/api/v1/subscriptions',
      respond: () => json({ items: [subscription], total: 1 }),
    },
    {
      method: 'GET',
      path: '/api/v1/nodes',
      respond: () => json({ items: nodes, total: nodes.length, matched: nodes.length }),
    },
    {
      method: 'GET',
      path: '/api/v1/nodes/latest-results',
      respond: () => json(latestPayload),
    },
    {
      method: 'GET',
      path: /^\/api\/v1\/nodes\/[^/]+$/,
      respond: (request) => {
        const id = request.url.pathname.split('/').pop()
        const found = nodes.find((node) => node.id === id)
        return found ? json(found) : apiError(404, 'NOT_FOUND', '无')
      },
    },
    {
      method: 'GET',
      path: '/api/v1/recommendations',
      respond: () =>
        json({
          hasRun: true,
          report: {
            generatedAt: '2026-11-07T04:00:00Z',
            evaluated: 2,
            eligible: 1,
            candidates: [
              {
                nodeId: 'node-hk',
                nodeName: '香港-01',
                protocol: 'ss',
                rank: 1,
                total: 2,
                ai: { label: 'AI', score: 100, max: 100, measured: true, detail: '' },
                latency: { label: '延迟', score: 100, max: 100, measured: true, detail: '' },
                purityDimension: { label: '纯净', score: 75, max: 100, measured: true, detail: '' },
                speed: { label: '速度', score: 100, max: 100, measured: true, detail: '' },
                purity: PURITY,
                latencyMs: 42,
                mbps: 12.34,
                eligible: true,
                reasons: [],
              },
            ],
            nonCandidates: [],
            explain: [],
            thresholds: { minPurity: 70, minSpeedMbps: 2 },
          },
        }),
    },
    { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
  ]
}

function renderNodes(routes: MockRoute[], meta = m4Meta()) {
  const handle = mockApi(routes, meta)
  installBridge()
  renderRoute('/nodes')
  return handle
}

/** 筛选区计数条（「共 N 个节点 · M 个订阅 · 命中 K」）的当前文本。 */
function filterCountText(): string {
  return document.querySelector('.app-filter-count')?.textContent ?? ''
}

beforeEach(() => {
  resetHarness()
})

describe('节点总账接真实数据', () => {
  it('渲染分组表与八类信息列，检查结论来自最新结果且不带凭据', async () => {
    renderNodes(listRoutes(NODES))

    expect(await screen.findByText('香港-01')).toBeTruthy()
    expect(screen.getByText('日本-02')).toBeTruthy()
    // 表头 + 订阅分组头 + 两行节点
    expect(screen.getAllByRole('row')).toHaveLength(4)
    // 出口 IP 来自最新检查结果，并带「漂移」标记（与上次出口不同）
    await waitFor(() => expect(screen.getByTestId('exitip-node-hk').textContent).toBe('203.0.113.7'))
    expect(screen.getByTestId('drift-node-hk')).toBeTruthy()
    expect(screen.getByTitle('与上次检查的出口 IP 不同')).toBeTruthy()
    // Google 延迟、纯净分、速度、三态状态
    expect(screen.getByText('42 ms')).toBeTruthy()
    expect(screen.getByText('75')).toBeTruthy()
    expect(screen.getByText('12.3 Mbps')).toBeTruthy()
    expect(screen.getByTitle('本次检查结论：可用')).toBeTruthy()
    // 没有检查记录的节点如实显示「—」：出口、延迟、纯净分、速度都是缺数据
    const jpRow = screen.getByText('日本-02').closest('[role="row"]')
    expect(jpRow?.textContent).toContain('—')
    expect(jpRow?.textContent).not.toContain('漂移')
    // 未检查的节点状态按三态兜底为「超时」，title 如实说明「还没有检查记录」
    expect(screen.getByTitle('还没有检查记录')).toBeTruthy()
    // 订阅分组头只留名称、节点数与更新时间，不再展示订阅地址（也就没有 token 外露的可能）
    expect(screen.getByRole('button', { name: /订阅分组 示例订阅/ })).toBeTruthy()
    expect(screen.queryByText('https://example.com/***')).toBeNull()
    expect(document.body.textContent).not.toContain(SECRET)
  })

  it('搜索会带 query 参数重新请求，并且只显示命中的节点', async () => {
    mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }),
        },
        {
          method: 'GET',
          path: '/api/v1/nodes',
          respond: (request) =>
            request.url.searchParams.get('query') === 'hk'
              ? json({ items: [NODES[0]], total: 2, matched: 1 })
              : json({ items: NODES, total: 2, matched: 2 }),
        },
      ],
      m1Meta({ counts: { subscriptions: 1, nodes: 2, runs: 0 } }),
    )
    installBridge()
    renderRoute('/nodes')

    expect(await screen.findByText('日本-02')).toBeTruthy()
    fireEvent.change(screen.getByLabelText('搜索节点'), { target: { value: 'hk' } })

    await waitFor(() => {
      expect(screen.queryByText('日本-02')).toBeNull()
    })
    // useAllNodes 分页取全是异步到达：断言用 findBy 而非同步 get
    expect(await screen.findByText('香港-01')).toBeTruthy()
  })

  it('选中节点打开四 Tab 详情抽屉，未知值显示「—」且不暴露凭据', async () => {
    renderNodes(listRoutes(NODES))
    // 等表格真实渲染（latest 列有值）再点开抽屉
    await waitFor(() => expect(screen.getByTestId('exitip-node-hk').textContent).toBe('203.0.113.7'))

    fireEvent.click(screen.getAllByRole('button', { name: '详情 ›' })[0] as HTMLElement)

    const drawer = await screen.findByTestId('node-detail-drawer')
    expect(drawer).toBeTruthy()
    // 服务状态 Tab：Google / AI 三项用八态口径
    expect(await screen.findByTestId('drawer-tab-services')).toBeTruthy()
    expect(screen.getByText('可用 · 42 ms')).toBeTruthy()
    expect(screen.getByText('区域受限 · 180 ms')).toBeTruthy()
    expect(screen.getByText('超时 · —')).toBeTruthy()
    expect(screen.getByText('Netflix')).toBeTruthy()
    // 纯净度 Tab：复用 PurityBreakdown（分数 + 评级 + IP 类型）
    fireEvent.click(screen.getByRole('tab', { name: '纯净度' }))
    expect(await screen.findByTestId('purity-score')).toBeTruthy()
    expect(screen.getByTestId('purity-ip-type').textContent).toContain('机房 IP')
    // 延迟趋势 Tab：没有运行记录时如实说没有数据
    fireEvent.click(screen.getByRole('tab', { name: '延迟趋势' }))
    expect(screen.getByText(/还没有 Google 延迟记录/)).toBeTruthy()
    // 原始节点 Tab：展示非敏感参数，凭据不出现在界面
    fireEvent.click(screen.getByRole('tab', { name: '原始节点' }))
    const rawTab = await screen.findByTestId('drawer-tab-raw')
    expect(rawTab.textContent).toContain('hk1.example.com:8388')
    expect(document.body.textContent).not.toContain(SECRET)
    // Esc 关闭抽屉
    fireEvent.keyDown(window, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByTestId('node-detail-drawer')).toBeNull())
  })

  it('延迟趋势 Tab 支持 7/14/30 天切换，显示延迟抖动与出口 IP 漂移说明', async () => {
    const runAt = (daysAgo: number, ms: number): RunJob => {
      const createdAt = new Date(Date.now() - daysAgo * 24 * 60 * 60 * 1000).toISOString()
      return {
        id: `run-${daysAgo}d`,
        status: 'done',
        createdAt,
        startedAt: createdAt,
        finishedAt: createdAt,
        total: 1,
        completed: 1,
        speedTest: false,
        results: [
          {
            nodeId: 'node-hk',
            nodeName: '香港-01',
            protocol: 'ss',
            status: 'ok',
            google: { status: 'ok', latencyMs: ms, httpStatus: 200 },
            durationMs: 10,
          },
        ],
      }
    }
    const runs = [runAt(1, 100), runAt(10, 200), runAt(20, 400)]
    const checkedAt = new Date(Date.now() - 24 * 60 * 60 * 1000).toISOString()
    const base = listRoutes(NODES).slice(0, -1) // 去掉空 runs 路由，换成带历史的
    renderNodes([
      ...base,
      { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: runs, total: runs.length }) },
      {
        method: 'GET',
        path: '/api/v1/nodes/node-hk/exit-history',
        respond: () =>
          json({
            nodeId: 'node-hk',
            current: { nodeId: 'node-hk', runId: 'run-1d', exitIp: '203.0.113.7', checkedAt },
            previous: { nodeId: 'node-hk', runId: 'run-10d', exitIp: '203.0.113.6', checkedAt },
            changed: true,
            message: '最近两次检查出口 IP 发生变化',
            items: [],
          }),
      },
    ])

    await waitFor(() => expect(screen.getByTestId('exitip-node-hk').textContent).toBe('203.0.113.7'))
    fireEvent.click(screen.getAllByRole('button', { name: '详情 ›' })[0] as HTMLElement)
    fireEvent.click(await screen.findByRole('tab', { name: '延迟趋势' }))

    // 默认 7 天：窗口内只有 1 次检查 → 明确样本不足，不画误导性单点曲线
    expect(await screen.findByText(/历史数据还不够画出趋势/)).toBeTruthy()
    // 范围切换控件存在且含 7/14/30 三档
    const rangeControl = screen.getByRole('radiogroup', { name: '延迟趋势范围' })
    expect(within(rangeControl).getByRole('radio', { name: '7 天' })).toBeTruthy()
    expect(within(rangeControl).getByRole('radio', { name: '14 天' })).toBeTruthy()
    expect(within(rangeControl).getByRole('radio', { name: '30 天' })).toBeTruthy()

    // 切到 30 天：三次检查全部进入曲线
    fireEvent.click(within(rangeControl).getByRole('radio', { name: '30 天' }))
    expect(await screen.findByTestId('latency-trend')).toBeTruthy()
    // 抖动 = 400 − 100 = 300 ms，口径来自真实延迟历史
    expect(screen.getByTestId('latency-jitter').textContent).toContain('300')
    // 出口 IP 漂移说明：来自 exit-history 真实对比（203.0.113.6 → 203.0.113.7）
    const drift = screen.getByTestId('exit-drift-note')
    expect(drift.textContent).toContain('203.0.113.6')
    expect(drift.textContent).toContain('203.0.113.7')

    // 切回 14 天：只剩 1 天前 + 10 天前两次 → 抖动 100 ms
    fireEvent.click(within(rangeControl).getByRole('radio', { name: '14 天' }))
    await waitFor(() => expect(screen.getByTestId('latency-jitter').textContent).toContain('100'))
    // 20 天前那次已离开窗口
    expect(screen.getByTestId('latency-trend').textContent).not.toContain('400 ms')
  })

  it('AI 状态筛选按最新结果过滤，全可用能排除未检查节点', async () => {
    renderNodes(listRoutes(NODES))

    expect(await screen.findByText('香港-01')).toBeTruthy()
    // AI 筛选读的是 latest-results 查询：等它真实到位再筛选，避免拿空数据判定
    await waitFor(() => expect(screen.getByTestId('exitip-node-hk').textContent).toBe('203.0.113.7'))
    fireEvent.change(screen.getByLabelText('AI 状态筛选'), { target: { value: 'ChatGPT 可用' } })
    expect(screen.getByText('香港-01')).toBeTruthy()
    expect(screen.queryByText('日本-02')).toBeNull()

    fireEvent.change(screen.getByLabelText('AI 状态筛选'), { target: { value: 'AI 全可用' } })
    // 客户端筛选造成的空结果同样归「筛空态」：不该借用搜索态的文案
    expect(await screen.findByText('没有符合条件的节点')).toBeTruthy()
    expect(screen.getByTestId('nodes-empty-filter')).toBeTruthy()
    expect(screen.queryByTestId('nodes-empty-search')).toBeNull()
  })

  it('勾选出现批量操作条，批量检查以手动范围 + AI/纯净度发起', async () => {
    const post = vi.fn((request: MockRequest) => {
  void request
  return json({ id: 'run-1', status: 'queued', results: [] }, 201)
})
    renderNodes([...listRoutes(NODES), { method: 'POST', path: '/api/v1/runs', respond: post }])

    fireEvent.click(await screen.findByLabelText('勾选节点 香港-01'))
    expect(screen.getByTestId('batch-bar').textContent).toContain('已选择 1 个节点')
    fireEvent.click(screen.getByRole('button', { name: '批量检查' }))

    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    const body = post.mock.calls[0]?.[0]?.body as Record<string, unknown>
    expect(body.nodeIds).toEqual(['node-hk'])
    expect(body.scope).toEqual({ kind: 'manual', nodeIds: ['node-hk'] })
    expect(body.checkItems).toEqual(['ai', 'purity'])
    expect(body.clientRequestId).toMatch(/^[\w-]{22}$/)
    await waitFor(() => expect(screen.getByRole('link', { name: '检查任务' }).getAttribute('aria-current')).toBe('page'))
  })

  it('分组返回未确认结果时，保留范围并阻止该订阅的节点再次发起', async () => {
    const subscription = { ...TEST_SUBSCRIPTION, id: 'unknown-group' }
    const node = makeNode({ id: 'unknown-group-node', name: '未确认组节点', subscriptionId: subscription.id })
    const post = vi.fn(() => json({ id: 'unconfirmed-run', status: 'pending' }, 202))
    renderNodes([...listRoutes([node], subscription), { method: 'POST', path: '/api/v1/runs', respond: post }])

    await screen.findByText(node.name)
    fireEvent.click(screen.getByRole('button', { name: '检查本组' }))
    expect(await screen.findByText(/请先查看检查记录，避免重复提交/)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '详情 ›' }))

    const drawer = await screen.findByRole('dialog', { name: `节点详情：${node.name}` })
    expect((within(drawer).getByRole('button', { name: '重新检查' }) as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(within(drawer).getByRole('button', { name: '查看检查记录' }))
    await waitFor(() => expect(screen.getByRole('link', { name: '检查任务' }).getAttribute('aria-current')).toBe('page'))
    fireEvent.click(screen.getByRole('link', { name: '节点管理' }))
    fireEvent.click(await screen.findByRole('button', { name: '详情 ›' }))
    const reopened = await screen.findByRole('dialog', { name: `节点详情：${node.name}` })
    expect((within(reopened).getByRole('button', { name: '重新检查' }) as HTMLButtonElement).disabled).toBe(true)
    expect(post).toHaveBeenCalledTimes(1)
  })

  it('右键菜单五项动作可用，复制走剪贴板并提示，Esc 关闭', async () => {
    const writeText = vi.fn(async () => undefined)
    Object.assign(navigator, { clipboard: { writeText } })
    const post = vi.fn((request: MockRequest) => {
  void request
  return json({ id: 'run-2', status: 'queued', results: [] }, 201)
})
    renderNodes([...listRoutes(NODES), { method: 'POST', path: '/api/v1/runs', respond: post }])

    await waitFor(() => expect(screen.getByTestId('exitip-node-hk').textContent).toBe('203.0.113.7'))
    const row = (await screen.findByText('香港-01')).closest('[role="row"]') as HTMLElement
    fireEvent.contextMenu(row)
    const menu = await screen.findByTestId('node-context-menu')
    expect(menu.textContent).toContain('查看详情')
    expect(menu.textContent).toContain('重新检查此节点')
    expect(menu.textContent).toContain('复制出口 IP')
    expect(menu.textContent).toContain('复制节点名')
    expect(menu.textContent).toContain('复制订阅地址')

    fireEvent.click(screen.getByRole('menuitem', { name: '复制出口 IP' }))
    await waitFor(() => expect(writeText).toHaveBeenCalledWith('203.0.113.7'))
    expect(await screen.findByTestId('node-toast')).toBeTruthy()
    expect(screen.getByTestId('node-toast').textContent).toBe('已复制出口 IP')
    expect(screen.queryByTestId('node-context-menu')).toBeNull()

    // 重新检查此节点 → 以手动范围 + AI + 纯净度发起
    fireEvent.contextMenu(row)
    fireEvent.click(await screen.findByRole('menuitem', { name: '重新检查此节点' }))
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    const body = post.mock.calls[0]?.[0]?.body as Record<string, unknown>
    expect(body.nodeIds).toEqual(['node-hk'])
    expect(body.checkItems).toEqual(['ai', 'purity'])

    // Esc 关闭
    fireEvent.contextMenu(row)
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(screen.queryByTestId('node-context-menu')).toBeNull()
  })

  it('点击复制订阅地址时才读取原始地址并写入剪贴板', async () => {
    const writeText = vi.fn(async () => undefined)
    Object.assign(navigator, { clipboard: { writeText } })
    const rawSubscriptionURL = 'https://example.com/private?%70rivate-key=value%2Bfragment&region=hk'
    const fetchSource = vi.fn(() => json({ url: rawSubscriptionURL }))
    renderNodes([
      ...listRoutes(NODES),
      {
        method: 'GET',
        path: `/api/v1/subscriptions/${TEST_SUBSCRIPTION.id}/source-url`,
        respond: fetchSource,
      },
    ])

    await screen.findByText('香港-01')
    const row = screen.getByText('香港-01').closest('[role="row"]') as HTMLElement
    fireEvent.contextMenu(row)
    const copy = await screen.findByRole('menuitem', { name: '复制订阅地址' })
    expect(fetchSource).not.toHaveBeenCalled()
    expect(writeText).not.toHaveBeenCalled()
    fireEvent.click(copy)

    await waitFor(() => expect(writeText).toHaveBeenCalledExactlyOnceWith(rawSubscriptionURL))
    expect(fetchSource).toHaveBeenCalledTimes(1)
    expect(await screen.findByTestId('node-toast')).toBeTruthy()
    expect(screen.getByTestId('node-toast').textContent).toBe('已复制订阅地址')
    expect(screen.queryByTestId('node-context-menu')).toBeNull()
  })

  it('键盘 Menu 键等价打开右键菜单；无记录节点的复制出口 IP 禁用', async () => {
    renderNodes(listRoutes(NODES))
    const row = (await screen.findByText('日本-02')).closest('[role="row"]') as HTMLElement
    fireEvent.keyDown(row, { key: 'ContextMenu' })
    expect(await screen.findByTestId('node-context-menu')).toBeTruthy()
    expect(
      (screen.getByRole('menuitem', { name: '复制出口 IP' }) as HTMLButtonElement).disabled,
    ).toBe(true)
  })

  it('没有节点时保持真实空态，不渲染表头', async () => {
    renderNodes(
      [
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [], total: 0 }) },
        {
          method: 'GET',
          path: '/api/v1/nodes',
          respond: () => json({ items: [], total: 0, matched: 0 }),
        },
      ],
      m1Meta(),
    )

    expect(await screen.findByText('还没有导入订阅')).toBeTruthy()
    expect(screen.queryByRole('row')).toBeNull()
  })

  it('仅筛选造成空结果时显示筛选空态与「清除筛选」，不改节点记录与总数', async () => {
    const handle = renderNodes([
      {
        method: 'GET',
        path: '/api/v1/subscriptions',
        respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }),
      },
      {
        method: 'GET',
        path: '/api/v1/nodes',
        respond: (request) =>
          request.url.searchParams.get('protocol') === 'trojan'
            ? json({ items: [], total: 2, matched: 0 })
            : json({ items: NODES, total: 2, matched: 2 }),
      },
    ])

    expect(await screen.findByText('香港-01')).toBeTruthy()
    fireEvent.change(screen.getByLabelText('协议筛选'), { target: { value: 'trojan' } })

    const empty = await screen.findByTestId('nodes-empty-filter')
    expect(within(empty).getByText('没有符合条件的节点')).toBeTruthy()
    expect(within(empty).getByText('数据还在，只是被当前筛选条件隐藏了。')).toBeTruthy()
    // 没有搜索词：只能出现「清除筛选」，不能冒出「清空搜索」
    expect(within(empty).queryByRole('button', { name: '清空搜索' })).toBeNull()
    // 库内总数如实保留（2），不因为这一屏没命中就报 0
    expect(filterCountText()).toContain('共 2 个节点')
    expect(filterCountText()).toContain('命中 0')

    fireEvent.click(within(empty).getByRole('button', { name: '清除筛选' }))
    expect(await screen.findByText('香港-01')).toBeTruthy()
    expect(filterCountText()).toContain('共 2 个节点')
    // 清理动作只重读列表，没有任何写请求（节点记录与总数不受影响）
    expect(handle.count('/api/v1/nodes', 'POST')).toBe(0)
    expect(handle.count('/api/v1/nodes', 'DELETE')).toBe(0)
    expect(handle.count('/api/v1/subscriptions', 'PATCH')).toBe(0)
  })

  it('搜索词无命中时显示含关键词的搜索空态与「清空搜索」，清空后回到全量', async () => {
    const handle = renderNodes([
      {
        method: 'GET',
        path: '/api/v1/subscriptions',
        respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }),
      },
      {
        method: 'GET',
        path: '/api/v1/nodes',
        respond: (request) =>
          request.url.searchParams.get('query') === 'zzz'
            ? json({ items: [], total: 2, matched: 0 })
            : json({ items: NODES, total: 2, matched: 2 }),
      },
    ])

    expect(await screen.findByText('香港-01')).toBeTruthy()
    fireEvent.change(screen.getByLabelText('搜索节点'), { target: { value: 'zzz' } })

    const empty = await screen.findByTestId('nodes-empty-search')
    // 标题必须带上用户已输入的关键词，说明与动作按「搜不到态」口径
    expect(within(empty).getByText('没找到含『zzz』的节点')).toBeTruthy()
    expect(within(empty).getByText('换个关键词试试，或者清空搜索看全部节点。')).toBeTruthy()
    // 没有其他筛选：不该出现「清除筛选」
    expect(within(empty).queryByRole('button', { name: '清除筛选' })).toBeNull()
    expect(filterCountText()).toContain('共 2 个节点')

    fireEvent.click(within(empty).getByRole('button', { name: '清空搜索' }))
    expect(await screen.findByText('香港-01')).toBeTruthy()
    expect((screen.getByLabelText('搜索节点') as HTMLInputElement).value).toBe('')
    // 真正回到全量：最后一次列表请求不再带 query
    const nodeReads = handle.calls.filter(
      (call) => call.method === 'GET' && call.url.pathname === '/api/v1/nodes',
    )
    expect(nodeReads[nodeReads.length - 1]?.url.searchParams.get('query')).toBeNull()
    expect(handle.count('/api/v1/nodes', 'DELETE')).toBe(0)
  })

  it('搜索与筛选同时无结果时可区分两者，清空搜索保留筛选、清除筛选不改记录', async () => {
    const handle = renderNodes([
      {
        method: 'GET',
        path: '/api/v1/subscriptions',
        respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }),
      },
      {
        method: 'GET',
        path: '/api/v1/nodes',
        respond: (request) => {
          const params = request.url.searchParams
          const narrowed = params.get('protocol') === 'trojan' || params.get('query') === 'zzz'
          return narrowed
            ? json({ items: [], total: 2, matched: 0 })
            : json({ items: NODES, total: 2, matched: 2 })
        },
      },
    ])

    expect(await screen.findByText('香港-01')).toBeTruthy()
    fireEvent.change(screen.getByLabelText('搜索节点'), { target: { value: 'zzz' } })
    await screen.findByTestId('nodes-empty-search')
    fireEvent.change(screen.getByLabelText('协议筛选'), { target: { value: 'trojan' } })

    // 搜索词非空优先给出搜索空态，同时如实说明还有筛选在生效，两个出口都在
    const empty = await screen.findByTestId('nodes-empty-search')
    expect(within(empty).getByText('没找到含『zzz』的节点')).toBeTruthy()
    expect(empty.textContent).toContain('1 项筛选在生效')
    expect(within(empty).getByRole('button', { name: '清空搜索' })).toBeTruthy()
    expect(within(empty).getByRole('button', { name: '清除筛选' })).toBeTruthy()

    // 清空搜索只清关键词：协议筛选仍生效，于是如实退回筛选空态（而不是假装列表全空）
    fireEvent.click(within(empty).getByRole('button', { name: '清空搜索' }))
    const filterEmpty = await screen.findByTestId('nodes-empty-filter')
    expect(within(filterEmpty).getByText('没有符合条件的节点')).toBeTruthy()
    expect((screen.getByLabelText('搜索节点') as HTMLInputElement).value).toBe('')
    expect((screen.getByLabelText('协议筛选') as HTMLSelectElement).value).toBe('trojan')

    fireEvent.click(within(filterEmpty).getByRole('button', { name: '清除筛选' }))
    expect(await screen.findByText('香港-01')).toBeTruthy()
    expect((screen.getByLabelText('协议筛选') as HTMLSelectElement).value).toBe('')
    expect(filterCountText()).toContain('共 2 个节点')
    // 三次清理动作全程只读：没有创建 / 删除节点，也没有改订阅
    expect(handle.count('/api/v1/nodes', 'POST')).toBe(0)
    expect(handle.count('/api/v1/nodes', 'DELETE')).toBe(0)
    expect(handle.count('/api/v1/subscriptions', 'PATCH')).toBe(0)
    expect(handle.count('/api/v1/runs', 'POST')).toBe(0)
  })

  it('引擎不可用时禁用导入并说明原因', async () => {
    renderNodes([], m1Meta({ capabilities: { ...m1Meta().capabilities, subscriptions: false } }))

    expect(await screen.findByText('订阅能力当前不可用')).toBeTruthy()
    const [importButton] = screen.getAllByRole('button', { name: '导入订阅' })
    expect(importButton?.hasAttribute('disabled')).toBe(true)
  })
})

describe('节点全量分页（Qoder v3：消除 200 截断）', () => {
  it('250 个节点跨两页取全，尾部节点出现在列表', async () => {
    const all = Array.from({ length: 250 }, (_, index) =>
      makeNode({ id: `node-p${index}`, name: `批量-${index + 1}` }),
    )
    mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }),
        },
        {
          method: 'GET',
          path: '/api/v1/nodes',
          respond: (request) => {
            const offset = Number(request.url.searchParams.get('offset') ?? 0)
            const limit = Number(request.url.searchParams.get('limit') ?? 200)
            return json({
              items: all.slice(offset, offset + limit),
              total: all.length,
              matched: all.length,
            })
          },
        },
      ],
      m4Meta(),
    )
    installBridge()
    renderRoute('/nodes')

    // 分页循环取全后：尾部节点（第 250 个）必须可见
    expect(await screen.findByText('批量-250')).toBeTruthy()
    expect(screen.getByText('批量-1')).toBeTruthy()
  })

  it('251+ 节点分页：首屏 250 行、第二页 1 行，边界禁用、翻页焦点可达、搜索后回到首屏', async () => {
    const all = Array.from({ length: 251 }, (_, index) =>
      makeNode({ id: `node-p${index}`, name: `分页-${String(index + 1).padStart(3, '0')}` }),
    )
    renderNodes([
      {
        method: 'GET',
        path: '/api/v1/subscriptions',
        respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }),
      },
      {
        method: 'GET',
        path: '/api/v1/nodes',
        respond: (request) => {
          const offset = Number(request.url.searchParams.get('offset') ?? 0)
          const limit = Number(request.url.searchParams.get('limit') ?? 200)
          const query = request.url.searchParams.get('query') ?? ''
          const filtered = all.filter((node) => node.name.includes(query))
          const items = filtered.slice(offset, offset + limit)
          return json({
            items,
            total: all.length,
            matched: items.length,
          })
        },
      },
    ])

    await screen.findByText('分页-001')
    await screen.findByText('分页-250')
    expect(screen.queryByText('分页-251')).toBeNull()
    expect(screen.getByTestId('nodes-pager-info').textContent).toContain('第 1 / 2 页')
    expect(screen.getByTestId('nodes-pager-info').textContent).toContain('共 251 个节点')
    expect((screen.getByRole('button', { name: '上一页' }) as HTMLButtonElement).disabled).toBe(true)
    expect((screen.getByRole('button', { name: '下一页' }) as HTMLButtonElement).disabled).toBe(false)

    fireEvent.click(screen.getByRole('button', { name: '下一页' }))
    await screen.findByText('分页-251')
    expect(screen.queryByText('分页-001')).toBeNull()
    expect(screen.getByTestId('nodes-pager-info').textContent).toContain('第 2 / 2 页')
    expect((screen.getByRole('button', { name: '下一页' }) as HTMLButtonElement).disabled).toBe(true)
    // 翻页后焦点落在可用按钮上，键盘可继续翻页
    expect(document.activeElement).toBe(screen.getByRole('button', { name: '上一页' }))
    fireEvent.click(document.activeElement as HTMLElement)
    await screen.findByText('分页-001')
    expect(document.activeElement).toBe(screen.getByRole('button', { name: '下一页' }))

    // 勾选跨页保留：第二页勾选后回到第一页，勾选仍在
    fireEvent.click(screen.getByRole('button', { name: '下一页' }))
    await screen.findByText('分页-251')
    fireEvent.click(screen.getByLabelText('勾选节点 分页-251'))
    fireEvent.click(screen.getByRole('button', { name: '上一页' }))
    await screen.findByText('分页-001')

    // 搜索收窄到单页：分页控件消失且回到首屏
    fireEvent.change(screen.getByLabelText('搜索节点'), { target: { value: '分页-251' } })
    await screen.findByText('分页-251')
    expect((screen.getByLabelText('勾选节点 分页-251') as HTMLInputElement).checked).toBe(true)
    expect(screen.queryByRole('button', { name: '上一页' })).toBeNull()
    expect(screen.queryByRole('button', { name: '下一页' })).toBeNull()
    expect(screen.queryByTestId('nodes-pager-info')).toBeNull()
  })

  it('250 个节点单页时不渲染分页信息', async () => {
    const all = Array.from({ length: 250 }, (_, index) =>
      makeNode({ id: `node-s${index}`, name: `单页-${String(index + 1).padStart(3, '0')}` }),
    )
    mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }),
        },
        {
          method: 'GET',
          path: '/api/v1/nodes',
          respond: (request) => {
            const offset = Number(request.url.searchParams.get('offset') ?? 0)
            const limit = Number(request.url.searchParams.get('limit') ?? 200)
            return json({ items: all.slice(offset, offset + limit), total: all.length, matched: all.length })
          },
        },
      ],
      m4Meta(),
    )
    installBridge()
    renderRoute('/nodes')

    await screen.findByText('单页-250')
    expect(screen.queryByTestId('nodes-pager-info')).toBeNull()
    expect(screen.queryByRole('button', { name: '下一页' })).toBeNull()
  })

  it('多订阅跨页分组：组头不占分页行，折叠组不产生空页', async () => {
    const subA = { ...TEST_SUBSCRIPTION, id: 'sub-a', name: '订阅A' }
    const subB = { ...TEST_SUBSCRIPTION, id: 'sub-b', name: '订阅B' }
    const nodesA = Array.from({ length: 250 }, (_, index) =>
      makeNode({ id: `a-${index}`, name: `A-${String(index + 1).padStart(3, '0')}`, subscriptionId: 'sub-a' }),
    )
    const nodesB = Array.from({ length: 2 }, (_, index) =>
      makeNode({ id: `b-${index}`, name: `B-${index + 1}`, subscriptionId: 'sub-b' }),
    )
    const all = [...nodesA, ...nodesB]
    renderNodes([
      {
        method: 'GET',
        path: '/api/v1/subscriptions',
        respond: () => json({ items: [subA, subB], total: 2 }),
      },
      {
        method: 'GET',
        path: '/api/v1/nodes',
        respond: (request) => {
          const offset = Number(request.url.searchParams.get('offset') ?? 0)
          const limit = Number(request.url.searchParams.get('limit') ?? 200)
          return json({ items: all.slice(offset, offset + limit), total: all.length, matched: all.length })
        },
      },
    ])

    // 第 1 页装满 A 组 250 个节点；B 组整体落到第 2 页。
    await screen.findByText('A-250')
    expect(screen.queryByText('B-1')).toBeNull()
    expect(screen.getByTestId('nodes-pager-info').textContent).toContain('第 1 / 2 页')
    // 组头仍按全组计数，折叠不占行
    expect(screen.getByRole('button', { name: '折叠订阅分组 订阅A' })).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: '折叠订阅分组 订阅A' }))
    // A 组折叠后可见节点只剩 B 组 2 个 → 单页，不产生空的第 2 页；
    // B 组可直接展开看到全部节点（折叠不占分页行）
    expect(screen.queryByRole('button', { name: '下一页' })).toBeNull()
    expect(screen.queryByTestId('nodes-pager-info')).toBeNull()
    expect(screen.getByText('B-1')).toBeTruthy()
    expect(screen.getByText('B-2')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: '展开订阅分组 订阅A' }))
    expect(await screen.findByRole('button', { name: '下一页' })).toBeTruthy()
  })
})

describe('订阅导入弹窗（表11）', () => {
  it('订阅名称必填，粘贴内容既没有链接也不是 YAML / base64 时提交前就地提示', async () => {
    renderNodes(listRoutes(NODES))
    fireEvent.click(await screen.findByRole('button', { name: '导入订阅' }))
    const dialog = await screen.findByTestId('import-dialog')

    // 名称必填
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))
    expect(screen.getByText('请填写订阅名称')).toBeTruthy()

    // 切到粘贴内容：普通文本没有链接、也不是 base64 时提交前提示
    fireEvent.click(screen.getByRole('radio', { name: '粘贴内容' }))
    fireEvent.change(screen.getByLabelText('订阅内容'), { target: { value: 'hello world' } })
    fireEvent.change(screen.getByLabelText('订阅名称'), { target: { value: '我的订阅' } })
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))
    expect(screen.getByText('粘贴内容里没有节点链接、YAML 或 base64 订阅')).toBeTruthy()
    expect(dialog).toBeTruthy()
  })

  it('15 秒超时 / 非 200 / 解析失败三类错误各有出路按钮，失败不创建订阅', async () => {
    const post = vi.fn(() => apiError(504, 'SUB_FETCH_TIMEOUT', '等待 15 秒后超时，订阅源没有响应'))
    renderNodes([
      ...listRoutes(NODES),
      { method: 'POST', path: '/api/v1/subscriptions', respond: post },
    ])
    fireEvent.click(await screen.findByRole('button', { name: '导入订阅' }))
    fireEvent.change(await screen.findByLabelText('订阅名称'), { target: { value: '超时订阅' } })
    fireEvent.change(screen.getByLabelText('订阅地址'), {
      target: { value: 'https://example.com/sub?token=abc' },
    })
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))

    const failure = await screen.findByTestId('import-failure')
    expect(failure.textContent).toContain('订阅源没有响应')
    expect(failure.textContent).toContain('等待 15 秒后超时')
    expect(failure.textContent).toContain('改用本地文件')

    // 非 200：重试后返回 SUB_FETCH_STATUS
    post.mockImplementation(() => apiError(502, 'SUB_FETCH_STATUS', '订阅服务器返回 HTTP 403'))
    fireEvent.click(screen.getByRole('button', { name: '重试' }))
    const statusFailure = await screen.findByTestId('import-failure')
    expect(statusFailure.textContent).toContain('订阅源返回异常')
    expect(statusFailure.textContent).toContain('不是 200（多为 403 / 404）')
    expect(statusFailure.textContent).toContain('重新复制订阅地址')

    // 解析失败
    post.mockImplementation(() => apiError(422, 'PARSE_FAILED', '订阅内容既不是链接列表，也不是可解码的 base64'))
    fireEvent.click(screen.getByRole('button', { name: '重试' }))
    const parseFailure = await screen.findByTestId('import-failure')
    expect(parseFailure.textContent).toContain('订阅内容读不出节点')
    expect(parseFailure.textContent).toContain('改用粘贴内容')
    // 失败时弹窗保持打开、没有创建订阅（结果视图未出现）
    expect(screen.queryByTestId('import-result')).toBeNull()
  })

  it('导入成功后把更新频率与自动检查同步到订阅调度', async () => {
    const post = vi.fn(() =>
      json(
        {
          subscription: { ...TEST_SUBSCRIPTION, id: 'sub-new', name: '新订阅' },
          imported: 3,
          duplicated: 0,
          sourceCount: 3,
          skipped: 0,
          parsedDuplicates: 0,
          storedDuplicates: 0,
          accountingDegraded: false,
          sourceKinds: { ss: 3 },
          issues: [],
          parsedKinds: { ss: 3 },
          source: { kind: 'url' },
        },
        201,
      ),
    )
    const patch = vi.fn((request: MockRequest) => {
  void request
  return json({ ...TEST_SUBSCRIPTION, updateCron: '0 2 * * *', autoCheck: true })
})
    renderNodes([
      ...listRoutes(NODES),
      { method: 'POST', path: '/api/v1/subscriptions', respond: post },
      { method: 'PATCH', path: /^\/api\/v1\/subscriptions\/[^/]+$/, respond: patch },
    ])
    fireEvent.click(await screen.findByRole('button', { name: '导入订阅' }))
    fireEvent.change(await screen.findByLabelText('订阅名称'), { target: { value: '新订阅' } })
    fireEvent.change(screen.getByLabelText('订阅地址'), {
      target: { value: 'https://example.com/sub?token=abc' },
    })
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))

    expect(await screen.findByTestId('import-result')).toBeTruthy()
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1))
    const body = patch.mock.calls[0]?.[0]?.body as Record<string, unknown>
    expect(body.updateCron).toBe('0 2 * * *')
    expect(body.autoCheck).toBe(true)
    expect(screen.getByText(/自动拉取/)).toBeTruthy()
  })

  it('编辑模式展示地址 / 启用开关 / 频率 / 自动检查，保存走 PATCH', async () => {
    installBridge()
    const patch = vi.fn((request: MockRequest) => {
  void request
  return json({ ...TEST_SUBSCRIPTION, enabled: false })
})
    mockApi([{ method: 'PATCH', path: /^\/api\/v1\/subscriptions\/[^/]+$/, respond: patch }], m1Meta())
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const { render } = await import('@testing-library/react')
    render(
      <QueryClientProvider client={client}>
        <ImportSubscriptionDialog open editing={TEST_SUBSCRIPTION} onClose={() => {}} />
      </QueryClientProvider>,
    )

    const form = await screen.findByTestId('import-edit-form')
    expect(form).toBeTruthy()
    expect((screen.getByLabelText('订阅名称') as HTMLInputElement).value).toBe('示例订阅')
    fireEvent.change(screen.getByLabelText('订阅名称'), { target: { value: '改名订阅' } })
    const enabledSwitch = screen.getByLabelText('启用订阅')
    expect(enabledSwitch.getAttribute('aria-checked')).toBe('true')
    fireEvent.click(enabledSwitch)
    fireEvent.change(screen.getByLabelText('更新频率'), { target: { value: '0 3 * * 1' } })
    fireEvent.click(screen.getByRole('button', { name: '保存' }))

    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1))
    const body = patch.mock.calls[0]?.[0]?.body as Record<string, unknown>
    expect(body.name).toBe('改名订阅')
    expect(body.enabled).toBe(false)
    expect(body.updateCron).toBe('0 3 * * 1')
  })
})

describe('节点页手动拉取的联动检查可见性（Task 6 rework）', () => {
  it('拉取成功但联动检查未发起时给出可见失败通知与下一步，不显示成功文案', async () => {
    const subscription: Subscription = { ...TEST_SUBSCRIPTION }
    const routes: MockRoute[] = [
      ...listRoutes(NODES, subscription),
      {
        method: 'POST',
        path: '/api/v1/subscriptions/sub-1/refresh',
        // 刷新本身成功（HTTP 200），但结构化 autoCheck 说「联动检查没起来」。
        respond: () =>
          json({
            subscription,
            imported: 0,
            duplicated: 2,
            issues: [],
            autoCheck: {
              started: false,
              code: 'queue_full',
              message: '检查队列已满（正在跑 1 个 + 排队已达上限），本次联动检查未发起',
              advice: '等当前任务结束后，在「检查任务」页手动发起一次检查',
            },
          }),
      },
    ]
    renderNodes(routes)

    // 分组头上的「拉取」按钮：旧实现 mutate 后完全静默，用户以为一切正常。
    fireEvent.click(await screen.findByRole('button', { name: '拉取' }))

    const notice = await screen.findByTestId('group-refresh-notice')
    expect(notice.textContent).toContain('联动检查未发起')
    expect(notice.textContent).toContain('检查队列已满')
    expect(notice.textContent).toContain('手动发起一次检查')
    // 失败不得显示成功态
    expect(screen.queryByText(/已拉取/)).toBeNull()
  })
})

/**
 * P1：降级只读态（checks=false）下所有节点检查入口必须与同一个 checks 能力边界一致。
 *
 * 验收口径：节点页「批量检查 / 检查本组」、详情「重新检查」、
 * 右键「重新检查此节点」全部禁用并给出可读原因；点击与键盘都不产生
 * POST /api/v1/runs；节点数据与历史（只读 GET）照常可用；checks=true 时入口自动恢复。
 */
describe('降级只读态：checks=false 时节点检查入口全部禁用（P1 eaaa4588）', () => {
  /** 引擎降级：订阅与节点读取正常，但 checks 能力未就绪（内核不可用）。 */
  const degradedMeta = () =>
    m1Meta({
      capabilities: { ...m1Meta().capabilities, checks: false },
      counts: { subscriptions: 2, nodes: 2, runs: 3 },
    })

  const runPost = () =>
    vi.fn((request: MockRequest) => {
      void request
      return json({ id: 'run-new', status: 'queued', results: [] }, 201)
    })

  it('节点页检查入口禁用且原因可见，点击与键盘都不创建任务，历史仍照常读取', async () => {
    const post = runPost()
    const handle = mockApi(
      [...listRoutes(NODES), { method: 'POST', path: '/api/v1/runs', respond: post }],
      degradedMeta(),
    )
    installBridge()
    renderRoute('/nodes')

    // 只读浏览保留：节点列表与检查结论照常渲染
    expect(await screen.findByText('香港-01')).toBeTruthy()
    await waitFor(() => expect(screen.getByTestId('exitip-node-hk').textContent).toBe('203.0.113.7'))

    // 页内统一说明降级原因，不只靠 hover title
    const banner = screen.getByTestId('checks-gate-banner')
    expect(banner.textContent).toContain('checks=false')

    // 历史是只读 GET：不因 checks 降级被关闭
    await waitFor(() => expect(handle.count('/api/v1/runs', 'GET')).toBeGreaterThan(0))

    // 勾选后批量条出现，唯一的批量入口「批量检查」禁用（原卡片头「检查所选」已并入批量条）
    fireEvent.click(screen.getByLabelText('勾选节点 香港-01'))
    const bulk = screen.getByRole('button', { name: '批量检查' }) as HTMLButtonElement
    expect(bulk.disabled).toBe(true)
    expect(bulk.title).toContain('checks=false')

    // 分组头「检查本组」同样遵守能力边界
    const groupButton = screen.getByRole('button', { name: '检查本组' }) as HTMLButtonElement
    expect(groupButton.disabled).toBe(true)
    expect(groupButton.title).toContain('checks=false')

    // 鼠标点击与键盘激活都不能创建任务
    fireEvent.click(bulk)
    fireEvent.click(groupButton)
    fireEvent.keyDown(groupButton, { key: ' ' })
    fireEvent.keyDown(bulk, { key: 'Enter' })
    expect(post).not.toHaveBeenCalled()
    expect(handle.count('/api/v1/runs', 'POST')).toBe(0)
  })

  it('详情「重新检查」与右键「重新检查此节点」同样禁用并说明原因，只读动作不受影响', async () => {
    const post = runPost()
    const handle = mockApi(
      [...listRoutes(NODES), { method: 'POST', path: '/api/v1/runs', respond: post }],
      degradedMeta(),
    )
    installBridge()
    renderRoute('/nodes')

    await waitFor(() => expect(screen.getByTestId('exitip-node-hk').textContent).toBe('203.0.113.7'))
    fireEvent.click(screen.getAllByRole('button', { name: '详情 ›' })[0] as HTMLElement)

    const drawer = await screen.findByTestId('node-detail-drawer')
    const recheck = within(drawer).getByRole('button', { name: '重新检查' }) as HTMLButtonElement
    expect(recheck.disabled).toBe(true)
    expect(recheck.title).toContain('checks=false')
    // 抽屉里也要有可见原因（disabled 控件的 title 在部分平台不出现）
    expect(within(drawer).getByTestId('drawer-checks-gate').textContent).toContain('checks=false')
    // 抽屉其它只读内容仍在
    expect(await within(drawer).findByTestId('drawer-tab-services')).toBeTruthy()
    fireEvent.click(recheck)
    expect(post).not.toHaveBeenCalled()

    fireEvent.keyDown(window, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByTestId('node-detail-drawer')).toBeNull())

    const row = (await screen.findByText('香港-01')).closest('[role="row"]') as HTMLElement
    fireEvent.contextMenu(row)
    const recheckItem = (await screen.findByRole('menuitem', {
      name: '重新检查此节点',
    })) as HTMLButtonElement
    expect(recheckItem.disabled).toBe(true)
    expect(recheckItem.title).toContain('checks=false')
    fireEvent.click(recheckItem)
    expect(post).not.toHaveBeenCalled()
    expect(handle.count('/api/v1/runs', 'POST')).toBe(0)
    // 只读的查看详情仍可用
    expect(
      (screen.getByRole('menuitem', { name: '查看详情' }) as HTMLButtonElement).disabled,
    ).toBe(false)
  })

  it('同一会话内引擎恢复 checks=true 后入口自动解除禁用', async () => {
    let checksReady = false
    const post = runPost()
    const handle = mockApi(
      [...listRoutes(NODES), { method: 'POST', path: '/api/v1/runs', respond: post }],
      () => json(checksReady ? m4Meta() : degradedMeta()),
    )
    const bridge = installBridge()
    renderRoute('/nodes')

    expect(await screen.findByTestId('checks-gate-banner')).toBeTruthy()
    // 节点列表到位后再看入口状态：分组头与卡片头此时才渲染。
    expect(await screen.findByText('香港-01')).toBeTruthy()
    expect((screen.getByRole('button', { name: '检查本组' }) as HTMLButtonElement).disabled).toBe(
      true,
    )

    // 引擎重启完成：restarting → ready 会推进配置代际并重取 meta（能力随之为真）
    checksReady = true
    const listener = vi.mocked(bridge.onEngineState).mock.calls[0]?.[0]
    await act(async () => {
      listener?.({ status: 'restarting', restarts: 1 } as EngineState)
      listener?.({ status: 'ready', restarts: 1 } as EngineState)
    })

    await waitFor(() => expect(screen.queryByTestId('checks-gate-banner')).toBeNull())
    // 重启后节点列表会重新取一次；等它回来再看入口是否已解除禁用。
    expect(await screen.findByText('香港-01')).toBeTruthy()
    expect((screen.getByRole('button', { name: '检查本组' }) as HTMLButtonElement).disabled).toBe(
      false,
    )

    // 右键菜单同时解除禁用，且不能残留「检查能力未就绪」的禁用原因
    const restoredRow = (await screen.findByText('香港-01')).closest('[role="row"]') as HTMLElement
    fireEvent.contextMenu(restoredRow)
    const restoredRecheck = (await screen.findByRole('menuitem', {
      name: '重新检查此节点',
    })) as HTMLButtonElement
    expect(restoredRecheck.disabled).toBe(false)
    expect(restoredRecheck.title).toBe('')
    fireEvent.keyDown(window, { key: 'Escape' })

    // 恢复后「批量检查」能真实创建任务（能力边界解除，不是空壳可用）
    fireEvent.click(await screen.findByLabelText('勾选节点 香港-01'))
    const checkedButton = screen.getByRole('button', { name: '批量检查' }) as HTMLButtonElement
    expect(checkedButton.disabled).toBe(false)
    fireEvent.click(checkedButton)
    await waitFor(() => expect(handle.count('/api/v1/runs', 'POST')).toBe(1))
  })
})

/**
 * 配置修订失效提示（订阅兼容补缺 4）：后端在 latest-results 里返回
 * configStale（始终存在，空对象=无失效）、在节点摘要里返回 needsRefresh。
 * 验收口径：过期结果有可见提示 + 真实重新体检入口；历史快照不改写、
 * 不把过期映射成节点故障；无失效时无空占位；needsRefresh 与 stale 语义分开。
 */
describe('配置修订失效提示（configStale / needsRefresh）', () => {
  const STALE: Record<string, { changedAt: string; message: string }> = {
    'node-hk': {
      changedAt: '2026-11-07T05:00:00Z',
      message: '节点参数已更新，需重新体检',
    },
  }

  const runPost = () =>
    vi.fn((request: MockRequest) => {
      void request
      return json({ id: 'run-new', status: 'queued', results: [] }, 201)
    })

  it('过期结果显示汇总横幅、行内「需重新体检」标记与重新体检入口（仅过期节点）', async () => {
    const post = runPost()
    renderNodes(
      [
        ...listRoutes(NODES, TEST_SUBSCRIPTION, {
          generatedAt: '2026-11-07T05:30:00Z',
          results: LATEST,
          configStale: STALE,
        }),
        { method: 'POST', path: '/api/v1/runs', respond: post },
      ],
      m4Meta(),
    )

    // 汇总横幅：说明历史快照不被改写、过期不是节点故障，并给出批量入口
    const banner = await screen.findByTestId('config-stale-banner')
    expect(banner.textContent).toContain('1 个节点的检查结果基于旧参数')
    expect(banner.textContent).toContain('不会被改写')
    expect(banner.textContent).toContain('不代表节点故障')

    // 行内标记只出现在过期节点上；未过期节点不显示
    expect(screen.getByTestId('config-stale-node-hk').textContent).toContain('需重新体检')
    expect(screen.queryByTestId('config-stale-node-jp')).toBeNull()

    // 过期节点的行内「重新体检」按钮：键盘可达的真实按钮，点击创建 AI+纯净度任务
    const staleRow = screen.getByTestId('config-stale-node-hk').closest('[role="row"]') as HTMLElement
    const rowRecheck = within(staleRow).getByRole('button', { name: '重新体检' }) as HTMLButtonElement
    expect(rowRecheck.disabled).toBe(false)
    fireEvent.click(rowRecheck)
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    const body = post.mock.calls[0]?.[0]?.body as Record<string, unknown>
    expect(body.nodeIds).toEqual(['node-hk'])
    expect(body.checkItems).toEqual(['ai', 'purity'])
  })

  it('横幅批量「重新体检」对全部过期节点发起一次检查', async () => {
    const post = runPost()
    renderNodes(
      [
        ...listRoutes(NODES, TEST_SUBSCRIPTION, {
          generatedAt: '2026-11-07T05:30:00Z',
          results: LATEST,
          configStale: {
            'node-hk': STALE['node-hk'],
            'node-jp': { changedAt: '2026-11-07T05:00:00Z', message: '节点参数已更新，需重新体检' },
          },
        }),
        { method: 'POST', path: '/api/v1/runs', respond: post },
      ],
      m4Meta(),
    )

    await screen.findByTestId('config-stale-banner')
    fireEvent.click(screen.getByRole('button', { name: /重新体检（2 个节点）/ }))
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1))
    const body = post.mock.calls[0]?.[0]?.body as Record<string, unknown>
    expect([...(body.nodeIds as string[])].sort()).toEqual(['node-hk', 'node-jp'])
  })

  it('fresh（无失效）时不渲染横幅与行内标记，不产生空占位', async () => {
    renderNodes(
      listRoutes(NODES, TEST_SUBSCRIPTION, {
        generatedAt: '2026-11-07T05:30:00Z',
        results: LATEST,
        configStale: {},
      }),
      m4Meta(),
    )

    await screen.findByText('香港-01')
    expect(screen.queryByTestId('config-stale-banner')).toBeNull()
    expect(screen.queryByTestId('config-stale-node-hk')).toBeNull()
    expect(screen.queryByRole('button', { name: '重新体检' })).toBeNull()
  })

  it('历史缺字段：latest-results 不带 configStale 字段时按无失效处理，不报错', async () => {
    renderNodes(listRoutes(NODES))
    await screen.findByText('香港-01')
    expect(screen.queryByTestId('config-stale-banner')).toBeNull()
    expect(screen.queryByTestId('config-stale-node-hk')).toBeNull()
  })

  it('重新体检完成后（新结果不再带失效段）提示与入口随之清除', async () => {
    mockApi(
      listRoutes(NODES, TEST_SUBSCRIPTION, {
        generatedAt: '2026-11-07T05:30:00Z',
        results: LATEST,
        configStale: STALE,
      }),
      m4Meta(),
    )
    installBridge()
    const first = renderRoute('/nodes')
    await screen.findByTestId('config-stale-banner')
    first.unmount()

    // 新一次结果（重新体检完成）不再带失效段：同一界面由同一份数据驱动，
    // 横幅、行内标记与批量入口全部消失，无残留占位。
    mockApi(
      listRoutes(NODES, TEST_SUBSCRIPTION, {
        generatedAt: '2026-11-07T06:30:00Z',
        results: LATEST,
        configStale: {},
      }),
      m4Meta(),
    )
    installBridge()
    renderRoute('/nodes')
    await screen.findByText('香港-01')
    expect(screen.queryByTestId('config-stale-banner')).toBeNull()
    expect(screen.queryByTestId('config-stale-node-hk')).toBeNull()
    expect(screen.queryByRole('button', { name: '重新体检' })).toBeNull()
  })

  it('needsRefresh 节点显示「参数不完整」并在抽屉里给出拉取订阅指引，不与 stale 混淆', async () => {
    const incompleteNodes: ProxyNode[] = [
      makeNode({
        id: 'node-hk',
        name: '香港-01',
        protocol: 'vless',
        host: 'hk1.example.com',
        port: 443,
        needsRefresh: true,
        refreshReason: '缺少 WS path 等执行参数，重新拉取订阅后可获得完整配置',
      }),
      NODES[1] as ProxyNode,
    ]
    renderNodes(
      listRoutes(incompleteNodes, TEST_SUBSCRIPTION, {
        generatedAt: '2026-11-07T05:30:00Z',
        results: LATEST,
        configStale: {},
      }),
      m4Meta(),
    )

    await screen.findByText('香港-01')
    // 行内标记：参数不完整（出路是拉取订阅），且不冒充「需重新体检」
    const tag = screen.getByTestId('needs-refresh-node-hk')
    expect(tag.textContent).toContain('参数不完整')
    expect(tag.getAttribute('title')).toContain('重新拉取订阅')
    expect(screen.queryByTestId('config-stale-banner')).toBeNull()

    // 抽屉里给出如实的出路说明；正常节点不显示
    fireEvent.click(screen.getAllByRole('button', { name: '详情 ›' })[0] as HTMLElement)
    const drawer = await screen.findByTestId('node-detail-drawer')
    expect(within(drawer).getByTestId('drawer-needs-refresh').textContent).toContain('重新拉取订阅')
    expect(within(drawer).queryByTestId('drawer-config-stale')).toBeNull()
  })

  it('过期节点的详情抽屉显示失效提示与重新体检入口；无过期时不显示', async () => {
    renderNodes(
      listRoutes(NODES, TEST_SUBSCRIPTION, {
        generatedAt: '2026-11-07T05:30:00Z',
        results: LATEST,
        configStale: STALE,
      }),
      m4Meta(),
    )
    await screen.findByTestId('config-stale-banner')
    fireEvent.click(screen.getAllByRole('button', { name: '详情 ›' })[0] as HTMLElement)
    const drawer = await screen.findByTestId('node-detail-drawer')
    const hint = within(drawer).getByTestId('drawer-config-stale')
    expect(hint.textContent).toContain('节点参数已更新，需重新体检')
    expect(hint.textContent).toContain('不会被改写')
    expect(within(drawer).getByRole('button', { name: '重新体检' })).toBeTruthy()
    // 抽屉原本的「重新检查」按钮仍在，两条入口指向同一动作
    expect(within(drawer).getByRole('button', { name: '重新检查' })).toBeTruthy()
  })
})

// ── P2：节点表操作列 / 断点与「状态 + 双操作」不变式（源码级 + 真实量测结论）──
//
// 量测基线（docs/evidence/ui-review/p2-2026-11-21/before-measurements.json，真实 Electron）：
//   - stale 行的「重新体检」按钮 80px、「详情 ›」60.4px；≤1120 档操作列原本只有 64px，
//     按钮溢出 16px 并被表格右边缘裁掉；1121–1279 又退回 10 列，表格需要 936px 而
//     可用只有 813px，整列「操作」被切掉。
//   - AI 可用列的 3 枚徽标实测 141.5px，84px 轨道让它们溢出 57.5px 压到「速度」列。
// 这里锁住修复后的**语义约束**（列宽/断点/sticky/wrap），不复制像素级快照。
describe('节点表列轨与窄窗口策略不变式', () => {
  const css = readFileSync(resolve(process.cwd(), 'frontend/src/styles/global.css'), 'utf8')
  const nodesSource = readFileSync(resolve(process.cwd(), 'frontend/src/pages/NodesPage.tsx'), 'utf8')

  it('10 列轨道一次定义，节点列最小 190px，AI 列 128px 放下三枚徽标，操作列 104px', () => {
    expect(css).toContain(
      '--app-table-cols: 32px minmax(190px, 1.6fr) 76px minmax(104px, 1fr) 68px 128px 92px 76px 76px 104px;',
    )
    expect(css).toMatch(/--app-table-min: \d+px;/)
  })

  it('窄窗口不再按断点整列收起：全部 10 列保留，表格在自身内部横向滚动', () => {
    // 旧方案在 ≤1279 隐藏协议/纯净分/速度/状态四列，窄窗口下关键数据直接消失。
    const nodesMedia = [...css.matchAll(/@media[^{]*\{[\s\S]*?\n\}/g)]
      .map((match) => match[0])
      .filter((block) => block.includes('.app-table--nodes'))
    expect(nodesMedia).toEqual([])
    expect(css).toMatch(/\.app-table--nodes \{[^}]*overflow-x: auto;/)
    expect(css).toMatch(/min-width: var\(--app-table-min\);/)
  })

  it('操作列 sticky 在右缘：内部横向滚动时两个按钮仍完整可见可点', () => {
    expect(nodesSource).toContain('className="app-cell-actions"')
    expect(css).toMatch(
      /\.app-table--nodes \.app-cell-actions \{\s*position: sticky;\s*right: 0;[\s\S]{0,120}flex-wrap: wrap;/,
    )
    // 表头与行内两个按钮同处一个操作单元格（stale 行才多一个「重新体检」）。
    expect(nodesSource).toMatch(
      /<span role="cell" className="app-cell-actions">[\s\S]*?重新体检[\s\S]*?详情 ›[\s\S]*?<\/span>/,
    )
  })

  it('AI 三枚徽标固定同一行；状态列双胶囊允许换行，不压住相邻列', () => {
    expect(css).toMatch(/\.app-table--nodes \.app-ai-badges \{\s*flex-wrap: nowrap;/)
    expect(css).toMatch(
      /\.app-table--nodes \[role='row'\] > \[role='cell'\]:nth-child\(9\) \{\s*display: flex;\s*flex-wrap: wrap;/,
    )
  })

  it('节点名与接入点分两级：名称 15px 半粗，host:port 12px 弱化', () => {
    expect(css).toMatch(
      /\.app-node-name \{\s*font-size: var\(--text-body\);\s*font-weight: var\(--weight-semibold\);/,
    )
    expect(css).toMatch(
      /\.app-node-endpoint \{[^}]*font-size: var\(--text-caption\);[^}]*color: var\(--color-text-tertiary\);/,
    )
  })
})

// ── 订阅导入 CTA 层级收敛（Gemini 正式 UI/UX 审查）──
//
// 审查结论：节点管理页与订阅管理页曾同时把「导入订阅」标成 primary，页头与空态
// 重复强调同一个动作。这里只锁主次层级：页头导入降为 ghost 但仍可用，空态保留
// 「前往订阅管理」作为唯一 primary 出口；两个动作目的不同，都不删、不合并。
describe('订阅导入 CTA 层级（Gemini UI/UX 审查）', () => {
  /** Button 的层级来自设计系统的 variant 类名，不引入自定义样式。 */
  const classesOf = (element: HTMLElement) => element.className.split(/\s+/)

  it('有节点时页头「导入订阅」仍可用但降为 ghost；「订阅管理」入口保留且行为不变', async () => {
    renderNodes(listRoutes(NODES))
    expect(await screen.findByText('香港-01')).toBeTruthy()

    // 页头只有一个「导入订阅」（空态此时不渲染）
    const headerImport = screen.getByRole('button', { name: '导入订阅' }) as HTMLButtonElement
    expect(headerImport.disabled).toBe(false)
    expect(classesOf(headerImport)).toContain('ui-button--ghost')
    expect(classesOf(headerImport)).not.toContain('ui-button--primary')

    // 「订阅管理」是另一个目的（浏览/维护订阅），入口保留、仍可点、行为不变
    const manage = screen.getByRole('button', { name: '订阅管理' }) as HTMLButtonElement
    expect(manage.disabled).toBe(false)
    expect(classesOf(manage)).not.toContain('ui-button--ghost')

    // 页头导入仍打开既有导入对话框；Esc 关闭后回到本页
    fireEvent.click(headerImport)
    expect(await screen.findByTestId('import-dialog')).toBeTruthy()
    fireEvent.keyDown(window, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByTestId('import-dialog')).toBeNull())

    fireEvent.click(screen.getByRole('button', { name: '订阅管理' }))
    expect(await screen.findByRole('heading', { name: '设置' })).toBeTruthy()
    expect(screen.queryByRole('heading', { name: '节点管理' })).toBeNull()
    expect(await screen.findByRole('table', { name: '订阅列表' })).toBeTruthy()
  })

  it('无订阅空态「前往订阅管理」为 primary，直接「导入订阅」为次级；两者各自保持原行为', async () => {
    renderNodes(
      [
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [], total: 0 }) },
        {
          method: 'GET',
          path: '/api/v1/nodes',
          respond: () => json({ items: [], total: 0, matched: 0 }),
        },
      ],
      m1Meta({ counts: { subscriptions: 0, nodes: 0, runs: 0 } }),
    )

    expect(await screen.findByText('还没有导入订阅')).toBeTruthy()

    // meta 未到位前能力一律按不可用处理：等真实能力就绪再断言层级，
    // 否则测到的是冷启动窗口，不是本次要锁的视觉层级。
    await waitFor(
      () =>
        expect(
          (screen.getAllByRole('button', { name: '导入订阅' })[0] as HTMLButtonElement).disabled,
        ).toBe(false),
      { timeout: 3000 },
    )

    // 空态里同时有页头入口与空态直连入口：页头那枚必须已经降级
    const importButtons = screen.getAllByRole('button', { name: '导入订阅' }) as HTMLButtonElement[]
    expect(importButtons).toHaveLength(2)
    const [headerImport, inlineImport] = importButtons as [HTMLButtonElement, HTMLButtonElement]
    expect(classesOf(headerImport)).toContain('ui-button--ghost')
    expect(classesOf(headerImport)).not.toContain('ui-button--primary')
    expect(inlineImport.disabled).toBe(false)
    expect(classesOf(inlineImport)).not.toContain('ui-button--primary')

    // 「前往订阅管理」是空态唯一的 primary：引导优先，直连导入退居其次
    const manage = screen.getByRole('button', { name: '前往订阅管理' }) as HTMLButtonElement
    expect(classesOf(manage)).toContain('ui-button--primary')

    // 直连导入仍打开既有对话框（同一组件、同一入口），不新造第二个弹窗
    fireEvent.click(inlineImport)
    expect(await screen.findByTestId('import-dialog')).toBeTruthy()
    fireEvent.keyDown(window, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByTestId('import-dialog')).toBeNull())

    // 「前往订阅管理」仍导航到订阅管理
    fireEvent.click(manage)
    expect(await screen.findByRole('heading', { name: '设置' })).toBeTruthy()
    expect(screen.queryByRole('heading', { name: '节点管理' })).toBeNull()
  })

  it('subscriptions 能力不可用时页头导入继续禁用并保留真实说明，空态仍提供订阅管理入口', async () => {
    renderNodes(
      [],
      m1Meta({
        capabilities: { ...m1Meta().capabilities, subscriptions: false },
      }),
    )

    expect(await screen.findByText('订阅能力当前不可用')).toBeTruthy()
    // meta 未返回时能力同样按不可用处理：先等「引擎已就绪」证明 meta 真的到位，
    // 否则这里测到的只是冷启动窗口，不是 subscriptions=false 这个真实能力态。
    await waitFor(
      () =>
        expect(
          (document.querySelector('.app-engine-card__label')?.textContent ?? '').trim(),
        ).toBe('引擎已就绪'),
      { timeout: 3000 },
    )

    const [headerImport, inlineImport] = screen.getAllByRole('button', {
      name: '导入订阅',
    }) as HTMLButtonElement[]

    // 降级只改主次，不改可用性语义：能力缺失时两处导入照样禁用且有真实原因
    expect(headerImport?.disabled).toBe(true)
    expect(headerImport?.title).toBe('本地引擎未就绪，订阅能力暂不可用')
    expect(classesOf(headerImport as HTMLButtonElement)).toContain('ui-button--ghost')
    expect(inlineImport?.disabled).toBe(true)

    // 空态仍指向「订阅管理」作为 primary，说明文字保持原样（空就是真实状态）
    const manage = screen.getByRole('button', { name: '前往订阅管理' }) as HTMLButtonElement
    expect(manage.disabled).toBe(false)
    expect(classesOf(manage)).toContain('ui-button--primary')
    expect(screen.getByText(/本页不会生成演示节点；空态就是真实状态/)).toBeTruthy()
  })
})
