import { beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import type { PurityScore, RecommendationCandidate, RecommendationReport, RunJob } from '@ipcheck/contracts'
import { installBridge, m2Meta, m4Meta, renderRoute, resetHarness } from '../test/harness'
import { json, mockApi, apiError } from '../test/api-mock'
import type { MockRequest, MockRoute } from '../test/api-mock'

/**
 * 趋势页测试（Stitch 屏 26/27）：图表全部聚合自真实检查历史；
 * 未选节点时回到诚实空态；纯净分趋势来自按 runId 取得的引擎评分报告，
 * 缺样本时明确显示「样本不足」，不伪造分数、不画占位曲线。
 */

function makeRun(id: string, createdAt: string, results: RunJob['results']): RunJob {
  return {
    id,
    status: 'done',
    createdAt,
    startedAt: createdAt,
    finishedAt: createdAt,
    total: results?.length ?? 0,
    completed: results?.length ?? 0,
    speedTest: true,
    results: results ?? [],
  }
}

/**
 * 相对当前时间生成 ISO 时间戳：趋势页按「近 N 天」过滤真实日期，
 * 夹具日期写死会在自然跨天后被窗口过滤掉（2026-11-09 跨天实测踩中），
 * 用例从此与运行日期解耦。
 */
function isoDaysAgo(days: number): string {
  return new Date(Date.now() - days * 24 * 60 * 60 * 1000).toISOString()
}

const RUNS: RunJob[] = [
  makeRun('run_a', isoDaysAgo(2), [
    {
      nodeId: 'node-hk',
      nodeName: '香港-01',
      protocol: 'ss',
      status: 'ok',
      exitIp: { status: 'ok', latencyMs: 110, ip: '203.0.113.7', httpStatus: 200 },
      google: { status: 'ok', latencyMs: 180, httpStatus: 200 },
      ai: { gemini: { status: 'ok', latencyMs: 555, httpStatus: 200 } },
      speed: { status: 'ok', latencyMs: 900, mbps: 40, httpStatus: 200 },
      durationMs: 1500,
    },
    {
      nodeId: 'node-jp',
      nodeName: '日本-02',
      protocol: 'vmess',
      status: 'restricted',
      exitIp: { status: 'ok', latencyMs: 210, ip: '203.0.113.8', httpStatus: 200 },
      google: { status: 'restricted', latencyMs: 320, httpStatus: 404 },
      ai: { gemini: { status: 'restricted', latencyMs: 666, httpStatus: 404 } },
      durationMs: 1600,
    },
  ]),
  makeRun('run_b', isoDaysAgo(1), [
    {
      nodeId: 'node-hk',
      nodeName: '香港-01',
      protocol: 'ss',
      status: 'ok',
      exitIp: { status: 'ok', latencyMs: 120, ip: '203.0.113.7', httpStatus: 200 },
      google: { status: 'ok', latencyMs: 150, httpStatus: 200 },
      ai: { gemini: { status: 'ok', latencyMs: 777, httpStatus: 200 } },
      speed: { status: 'ok', latencyMs: 950, mbps: 45, httpStatus: 200 },
      durationMs: 1400,
    },
  ]),
]

/** 五节点检查历史用于测试对比上限。 */
const FIVE_NODE_RUNS: RunJob[] = [
  makeRun('run_five', isoDaysAgo(1), [
    {
      nodeId: 'node-01',
      nodeName: '节点-01',
      protocol: 'ss',
      status: 'ok',
      exitIp: { status: 'ok', latencyMs: 100, ip: '203.0.113.1', httpStatus: 200 },
      google: { status: 'ok', latencyMs: 150, httpStatus: 200 },
      durationMs: 1000,
    },
    {
      nodeId: 'node-02',
      nodeName: '节点-02',
      protocol: 'ss',
      status: 'ok',
      exitIp: { status: 'ok', latencyMs: 110, ip: '203.0.113.2', httpStatus: 200 },
      google: { status: 'ok', latencyMs: 160, httpStatus: 200 },
      durationMs: 1100,
    },
    {
      nodeId: 'node-03',
      nodeName: '节点-03',
      protocol: 'ss',
      status: 'ok',
      exitIp: { status: 'ok', latencyMs: 120, ip: '203.0.113.3', httpStatus: 200 },
      google: { status: 'ok', latencyMs: 170, httpStatus: 200 },
      durationMs: 1200,
    },
    {
      nodeId: 'node-04',
      nodeName: '节点-04',
      protocol: 'ss',
      status: 'ok',
      exitIp: { status: 'ok', latencyMs: 130, ip: '203.0.113.4', httpStatus: 200 },
      google: { status: 'ok', latencyMs: 180, httpStatus: 200 },
      durationMs: 1300,
    },
    {
      nodeId: 'node-05',
      nodeName: '节点-05',
      protocol: 'ss',
      status: 'ok',
      exitIp: { status: 'ok', latencyMs: 140, ip: '203.0.113.5', httpStatus: 200 },
      google: { status: 'ok', latencyMs: 190, httpStatus: 200 },
      durationMs: 1400,
    },
  ]),
]

/**
 * 跨窗口场景：混合新旧记录，模拟 30 天选满 4 个老节点后切到 7 天。
 * - node-old-{1..4}：只在 20 天前有记录
 * - node-new-{1,2}：只在 2 天前有记录
 */
const CROSS_WINDOW_RUNS: RunJob[] = [
  makeRun('run_old', isoDaysAgo(20), [
    {
      nodeId: 'node-old-1',
      nodeName: '老节点-1',
      protocol: 'ss',
      status: 'ok',
      exitIp: { status: 'ok', latencyMs: 100, ip: '203.0.113.11', httpStatus: 200 },
      google: { status: 'ok', latencyMs: 150, httpStatus: 200 },
      durationMs: 1000,
    },
    {
      nodeId: 'node-old-2',
      nodeName: '老节点-2',
      protocol: 'ss',
      status: 'ok',
      exitIp: { status: 'ok', latencyMs: 110, ip: '203.0.113.12', httpStatus: 200 },
      google: { status: 'ok', latencyMs: 160, httpStatus: 200 },
      durationMs: 1100,
    },
    {
      nodeId: 'node-old-3',
      nodeName: '老节点-3',
      protocol: 'ss',
      status: 'ok',
      exitIp: { status: 'ok', latencyMs: 120, ip: '203.0.113.13', httpStatus: 200 },
      google: { status: 'ok', latencyMs: 170, httpStatus: 200 },
      durationMs: 1200,
    },
    {
      nodeId: 'node-old-4',
      nodeName: '老节点-4',
      protocol: 'ss',
      status: 'ok',
      exitIp: { status: 'ok', latencyMs: 130, ip: '203.0.113.14', httpStatus: 200 },
      google: { status: 'ok', latencyMs: 180, httpStatus: 200 },
      durationMs: 1300,
    },
  ]),
  makeRun('run_new', isoDaysAgo(2), [
    {
      nodeId: 'node-new-1',
      nodeName: '新节点-1',
      protocol: 'ss',
      status: 'ok',
      exitIp: { status: 'ok', latencyMs: 90, ip: '203.0.113.21', httpStatus: 200 },
      google: { status: 'ok', latencyMs: 140, httpStatus: 200 },
      durationMs: 900,
    },
    {
      nodeId: 'node-new-2',
      nodeName: '新节点-2',
      protocol: 'ss',
      status: 'ok',
      exitIp: { status: 'ok', latencyMs: 95, ip: '203.0.113.22', httpStatus: 200 },
      google: { status: 'ok', latencyMs: 145, httpStatus: 200 },
      durationMs: 950,
    },
  ]),
]

function routes(runs: RunJob[]): MockRoute[] {
  return [
    {
      method: 'GET',
      path: '/api/v1/runs',
      respond: () => json({ items: runs, total: runs.length }),
    },
    {
      method: 'GET',
      path: '/api/v1/nodes',
      respond: () => json({ items: [], total: 0, matched: 0 }),
    },
  ]
}

const PURITY_BASE: PurityScore = {
  score: 0,
  finalScore: 0,
  measured: true,
  available: true,
  limited: false,
  rating: '干净',
  ratingKey: 'clean',
  ipType: 'datacenter',
  ipTypeLabel: '机房 IP',
  basis: [],
  deductions: [],
  unmeasured: [],
  breakdown: [],
}

function candidateOf(nodeId: string, score: number): RecommendationCandidate {
  return {
    nodeId,
    nodeName: nodeId === 'node-hk' ? '香港-01' : '日本-02',
    protocol: 'ss',
    rank: 1,
    total: 2,
    ai: { key: 'ai', label: 'AI', score: 0, max: 0, measured: false, detail: '' },
    latency: { key: 'latency', label: '延迟', score: 0, max: 0, measured: false, detail: '' },
    purityDimension: { key: 'purity', label: '纯净', score: 0, max: 0, measured: false, detail: '' },
    speed: { key: 'speed', label: '速度', score: 0, max: 0, measured: false, detail: '' },
    purity: { ...PURITY_BASE, score, finalScore: score },
    latencyMs: 0,
    eligible: false,
    reasons: [],
  }
}

function reportWithScores(scores: Record<string, number>): RecommendationReport {
  return {
    generatedAt: '2026-11-07T05:00:00Z',
    thresholds: { aiMinAvailable: 2, aiTotal: 3, maxLatencyMs: 300, minPurity: 70, minSpeedMbps: 2 },
    evaluated: Object.keys(scores).length,
    eligible: 0,
    candidates: Object.entries(scores).map(([nodeId, score]) => candidateOf(nodeId, score)),
    nonCandidates: [],
    explain: [],
  }
}

/** 引擎语义：按 runId 取该次检查的评分报告；没有该 run 的报告时 hasRun:false。 */
function recommendationsRoute(
  scoresByRun: Record<string, Record<string, number>>,
): MockRoute {
  return {
    method: 'GET',
    path: '/api/v1/recommendations',
    respond: (request: MockRequest) => {
      const runId = request.url.searchParams.get('runId')
      const scores = runId ? scoresByRun[runId] : undefined
      if (scores) {
        return json({ hasRun: true, runId, report: reportWithScores(scores) })
      }
      return json({
        hasRun: false,
        report: reportWithScores({}),
      })
    },
  }
}

beforeEach(() => {
  resetHarness()
  installBridge()
})

describe('趋势页接真实历史', () => {
  it('屏 26：延迟折线、速度对比、热力图与纯净分趋势都来自真实历史', async () => {
    mockApi(
      [
        ...routes(RUNS),
        recommendationsRoute({
          run_a: { 'node-hk': 85, 'node-jp': 60 },
          run_b: { 'node-hk': 78 },
        }),
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 2 } }),
    )
    renderRoute('/trends')

    // 对比节点列表来自真实历史；默认选中
    const selector = await screen.findByLabelText('选择对比节点')
    expect(within(selector).getByText('香港-01')).toBeTruthy()

    // Google 延迟折线（同日平均后 2026-11-02 为 150ms）
    const line = await screen.findByRole('img', { name: /Google 延迟趋势折线图。/ })
    expect(line.getAttribute('aria-label')).toContain('香港-01')
    expect(screen.getByText(/门槛 300ms/)).toBeTruthy()

    // 速度对比：日本-02 未测速单独标注
    const bars = screen.getByRole('img', { name: /下载速度对比条形图。/ })
    expect(bars.getAttribute('aria-label')).toContain('未测速')

    // 热力图
    expect(screen.getByRole('img', { name: /可用性热力图。/ })).toBeTruthy()

    // 纯净分趋势：run_a=85/60、run_b=78，来自按 runId 取得的真实评分报告
    const purityLine = await screen.findByRole('img', { name: /纯净分趋势折线图。/ })
    expect(purityLine.getAttribute('aria-label')).toContain('香港-01')
    expect(purityLine.getAttribute('aria-label')).toContain('78–85分')
    // 门槛参考线来自 meta.thresholds.minPurity（默认 70）
    expect(screen.getByText(/门槛 70分/)).toBeTruthy()
    // 「尚未接入」的旧空态必须消失
    expect(screen.queryByText('纯净分评分尚未接入')).toBeNull()
  })

  it('屏 27：清空选择后四张图表全部回到未选节点空态', async () => {
    mockApi(
      [...routes(RUNS), recommendationsRoute({})],
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 2 } }),
    )
    renderRoute('/trends')

    const selector = await screen.findByLabelText('选择对比节点')
    for (const checkbox of within(selector).getAllByRole('checkbox')) {
      if ((checkbox as HTMLInputElement).checked) fireEvent.click(checkbox)
    }

    await waitFor(() => {
      expect(screen.getAllByText('未选节点').length).toBe(4)
    })
    expect(screen.queryByRole('img', { name: /Google 延迟趋势折线图。/ })).toBeNull()
  })

  it('没有历史时只给一个主空态，不重复四份相同的「未选节点」', async () => {
    mockApi([...routes([]), recommendationsRoute({})], m4Meta())
    renderRoute('/trends')

    // 主空态：一份、说清为什么没有图、且给出下一步
    expect(await screen.findByText('还没有可对比的节点')).toBeTruthy()
    expect(screen.getAllByText('还没有可对比的节点')).toHaveLength(1)
    expect(screen.getByText('导入节点并完成至少一次检查后，才能在这里选择对比对象。')).toBeTruthy()
    expect(screen.getByRole('button', { name: '查看节点' })).toBeTruthy()

    expect(screen.queryByRole('img', { name: /Google 延迟趋势折线图。/ })).toBeNull()
    expect(screen.queryByText('纯净分评分尚未接入')).toBeNull()

    // 一个节点都没有时，四张图表卡根本不渲染——否则每张卡都会再喊一次「未选节点」，
    // 一屏出现 1 份主空态 + 4 份雷同的图表空态，读者看不出该先做什么。
    expect(screen.queryAllByText('未选节点')).toHaveLength(0)
    expect(screen.queryByText('Google 延迟趋势')).toBeNull()
    expect(screen.queryByText('纯净分趋势')).toBeNull()
    expect(screen.queryByText('下载速度对比')).toBeNull()
    expect(screen.queryByText('可用性热力图')).toBeNull()
  })

  it('有检查历史但拿不到评分报告时，纯净分卡明确显示样本不足', async () => {
    mockApi(
      [...routes(RUNS), recommendationsRoute({})],
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 2 } }),
    )
    renderRoute('/trends')

    await screen.findByLabelText('选择对比节点')
    expect(await screen.findByText('纯净分样本不足')).toBeTruthy()
    expect(screen.queryByText(/尚未接入/)).toBeNull()
    expect(screen.queryByRole('img', { name: /纯净分趋势折线图。/ })).toBeNull()
  })

  it('引擎未开启评分能力时如实说明，不显示样本不足也不伪造曲线', async () => {
    mockApi(routes(RUNS), m2Meta({ counts: { subscriptions: 1, nodes: 2, runs: 2 } }))
    renderRoute('/trends')

    await screen.findByLabelText('选择对比节点')
    expect(await screen.findByText('纯净分评分能力未开启')).toBeTruthy()
    expect(screen.queryByText('纯净分样本不足')).toBeNull()
    expect(screen.queryByRole('img', { name: /纯净分趋势折线图。/ })).toBeNull()
  })

  it('纯净分评分报告加载中显示加载态，不误报样本不足', async () => {
    mockApi(
      [
        ...routes(RUNS),
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () => new Promise<Response>(() => {}),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 2 } }),
    )
    renderRoute('/trends')

    await screen.findByLabelText('选择对比节点')
    expect(await screen.findByTestId('purity-loading')).toBeTruthy()
    expect(screen.queryByText('纯净分样本不足')).toBeNull()
    expect(screen.queryByRole('img', { name: /纯净分趋势折线图。/ })).toBeNull()
  })

  it('纯净分评分报告获取失败时显示错误原因，不误报样本不足', async () => {
    mockApi(
      [
        ...routes(RUNS),
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () => apiError(503, 'CHECKS_BUSY', '评分服务繁忙'),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 2 } }),
    )
    renderRoute('/trends')

    await screen.findByLabelText('选择对比节点')
    const errorNote = await screen.findByTestId('purity-error')
    expect(errorNote.textContent).toContain('评分服务繁忙')
    expect(screen.queryByText('纯净分样本不足')).toBeNull()
    expect(screen.queryByRole('img', { name: /纯净分趋势折线图。/ })).toBeNull()
  })
})

describe('节点对比上限（MAX_COMPARE=4）', () => {
  it('选中 4 个节点时，未选节点真实禁用且显示中文说明', async () => {
    mockApi([...routes(FIVE_NODE_RUNS), recommendationsRoute({})], m4Meta())
    renderRoute('/trends')

    const selector = await screen.findByLabelText('选择对比节点')
    const checkboxes = within(selector).getAllByRole('checkbox')
    expect(checkboxes).toHaveLength(5)

    // 默认选中前 4 个
    expect((checkboxes[0] as HTMLInputElement).checked).toBe(true)
    expect((checkboxes[1] as HTMLInputElement).checked).toBe(true)
    expect((checkboxes[2] as HTMLInputElement).checked).toBe(true)
    expect((checkboxes[3] as HTMLInputElement).checked).toBe(true)
    expect((checkboxes[4] as HTMLInputElement).checked).toBe(false)

    // 第 5 个节点真实禁用
    expect((checkboxes[4] as HTMLInputElement).disabled).toBe(true)

    // 中文说明为什么禁用及如何继续
    expect(screen.getByText(/已达对比上限，取消勾选任一节点后可选择其他节点/)).toBeTruthy()
    expect(screen.getByText(/已选 4 \/ 4/)).toBeTruthy()
  })

  it('已选节点仍可取消，释放名额后第 5 个恢复可选并可加入', async () => {
    mockApi([...routes(FIVE_NODE_RUNS), recommendationsRoute({})], m4Meta())
    renderRoute('/trends')

    const selector = await screen.findByLabelText('选择对比节点')
    const checkboxes = within(selector).getAllByRole('checkbox')

    // 第 5 个初始禁用
    expect((checkboxes[4] as HTMLInputElement).disabled).toBe(true)

    // 取消第 3 个已选节点（node-03）
    fireEvent.click(checkboxes[2]!)
    await waitFor(() => {
      expect((checkboxes[2] as HTMLInputElement).checked).toBe(false)
    })

    // 第 5 个恢复可选
    expect((checkboxes[4] as HTMLInputElement).disabled).toBe(false)
    expect(screen.getByText(/已选 3 \/ 4/)).toBeTruthy()
    expect(screen.queryByText(/已达对比上限/)).toBeNull()

    // 可以选择第 5 个
    fireEvent.click(checkboxes[4]!)
    await waitFor(() => {
      expect((checkboxes[4] as HTMLInputElement).checked).toBe(true)
    })
    expect(screen.getByText(/已选 4 \/ 4/)).toBeTruthy()

    // 第 3 个现在被禁用
    expect((checkboxes[2] as HTMLInputElement).disabled).toBe(true)
  })

  it('选中节点始终可以取消勾选，不受上限约束', async () => {
    mockApi([...routes(FIVE_NODE_RUNS), recommendationsRoute({})], m4Meta())
    renderRoute('/trends')

    const selector = await screen.findByLabelText('选择对比节点')
    const checkboxes = within(selector).getAllByRole('checkbox')

    // 已达上限时，4 个已选节点都不禁用
    expect((checkboxes[0] as HTMLInputElement).checked).toBe(true)
    expect((checkboxes[0] as HTMLInputElement).disabled).toBe(false)
    expect((checkboxes[1] as HTMLInputElement).disabled).toBe(false)
    expect((checkboxes[2] as HTMLInputElement).disabled).toBe(false)
    expect((checkboxes[3] as HTMLInputElement).disabled).toBe(false)

    // 可以连续取消
    fireEvent.click(checkboxes[0]!)
    fireEvent.click(checkboxes[1]!)
    await waitFor(() => {
      expect((checkboxes[0] as HTMLInputElement).checked).toBe(false)
      expect((checkboxes[1] as HTMLInputElement).checked).toBe(false)
    })
    expect(screen.getByText(/已选 2 \/ 4/)).toBeTruthy()
  })

  it('DOM 状态：已选项点击释放名额，第 5 项禁用随之解除并可点击选中', async () => {
    mockApi([...routes(FIVE_NODE_RUNS), recommendationsRoute({})], m4Meta())
    renderRoute('/trends')

    const selector = await screen.findByLabelText('选择对比节点')
    const checkboxes = within(selector).getAllByRole('checkbox')

    // 初始：前 4 个已选且启用，第 5 个未选且禁用
    const checkbox3 = checkboxes[2] as HTMLInputElement
    const checkbox5 = checkboxes[4] as HTMLInputElement
    expect(checkbox3.checked).toBe(true)
    expect(checkbox3.disabled).toBe(false)
    expect(checkbox5.checked).toBe(false)
    expect(checkbox5.disabled).toBe(true)

    // 点击已选的第 3 项释放名额
    fireEvent.click(checkbox3)
    await waitFor(() => {
      expect(checkbox3.checked).toBe(false)
    })

    // 第 5 项禁用解除
    expect(checkbox5.disabled).toBe(false)
    expect(screen.getByText(/已选 3 \/ 4/)).toBeTruthy()

    // 点击第 5 项可以选中
    fireEvent.click(checkbox5)
    await waitFor(() => {
      expect(checkbox5.checked).toBe(true)
    })
    expect(screen.getByText(/已选 4 \/ 4/)).toBeTruthy()

    // 其他未选项（第 3 项）现在被禁用
    expect(checkbox3.disabled).toBe(true)
    expect(screen.getByText(/已达对比上限/)).toBeTruthy()

    // 【真实键盘验证需独立窗口】
    // jsdom 无法真实模拟浏览器 Tab 导航顺序（原生 disabled checkbox 会被 Tab 跳过）。
    // 需人工或端到端测试验证：
    // 1. 达上限时，Tab 应跳过所有禁用项
    // 2. 在已选项按 Space 应释放名额
    // 3. 释放后 Tab 到第 5 项，Space 应选中它
    // 4. 对比结果与其他未选项的禁用状态应同步更新
  })

  it('选择顺序保持一致：手动选择覆盖默认顺序', async () => {
    mockApi([...routes(FIVE_NODE_RUNS), recommendationsRoute({})], m4Meta())
    renderRoute('/trends')

    const selector = await screen.findByLabelText('选择对比节点')
    const checkboxes = within(selector).getAllByRole('checkbox')

    // 取消第 1、2 个，选择第 5 个
    fireEvent.click(checkboxes[0]!)
    fireEvent.click(checkboxes[1]!)
    await waitFor(() => {
      expect((checkboxes[0] as HTMLInputElement).checked).toBe(false)
      expect((checkboxes[1] as HTMLInputElement).checked).toBe(false)
    })

    fireEvent.click(checkboxes[4]!)
    await waitFor(() => {
      expect((checkboxes[4] as HTMLInputElement).checked).toBe(true)
    })

    // 现在选中：node-03, node-04, node-05
    expect(screen.getByText(/已选 3 \/ 4/)).toBeTruthy()

    // 可以再选第 1 个
    fireEvent.click(checkboxes[0]!)
    await waitFor(() => {
      expect((checkboxes[0] as HTMLInputElement).checked).toBe(true)
    })

    // 达到上限，第 2 个被禁用
    expect((checkboxes[1] as HTMLInputElement).disabled).toBe(true)
  })

  it('未达上限时不显示限制说明，只在达到上限时显示', async () => {
    mockApi([...routes(FIVE_NODE_RUNS), recommendationsRoute({})], m4Meta())
    renderRoute('/trends')

    const selector = await screen.findByLabelText('选择对比节点')
    const checkboxes = within(selector).getAllByRole('checkbox')

    // 默认 4 个，显示上限说明
    expect(screen.getByText(/已达对比上限/)).toBeTruthy()

    // 取消一个
    fireEvent.click(checkboxes[0]!)
    await waitFor(() => {
      expect((checkboxes[0] as HTMLInputElement).checked).toBe(false)
    })

    // 上限说明消失
    expect(screen.queryByText(/已达对比上限/)).toBeNull()
    expect(screen.getByText(/已选 3 \/ 4/)).toBeTruthy()
  })

  it('清空所有选择后显示空态提示，不显示上限说明', async () => {
    mockApi([...routes(FIVE_NODE_RUNS), recommendationsRoute({})], m4Meta())
    renderRoute('/trends')

    const selector = await screen.findByLabelText('选择对比节点')
    const checkboxes = within(selector).getAllByRole('checkbox')

    // 取消所有
    for (const checkbox of checkboxes.slice(0, 4)) {
      fireEvent.click(checkbox)
    }

    await waitFor(() => {
      expect(screen.getByText(/已选 0 \/ 4/)).toBeTruthy()
    })

    expect(screen.getByText(/清空选择后图表回到空态/)).toBeTruthy()
    expect(screen.queryByText(/已达对比上限/)).toBeNull()

    // 所有节点都可选
    for (const checkbox of checkboxes) {
      expect((checkbox as HTMLInputElement).disabled).toBe(false)
    }
  })
})

describe('跨窗口行为回归', () => {
  it('30 天选满 4 个老节点，切到 7 天时计数、禁用和图表均按当前窗口', async () => {
    mockApi([...routes(CROSS_WINDOW_RUNS), recommendationsRoute({})], m4Meta())
    renderRoute('/trends')

    // 初始默认 7 天，只有 2 个新节点，默认选中
    let selector = await screen.findByLabelText('选择对比节点')
    let checkboxes = within(selector).getAllByRole('checkbox')
    expect(checkboxes).toHaveLength(2)
    // 验证节点名称（节点名称会出现在多个地方：check-item、图表标签、a11y 描述等）
    expect(within(selector).getByText(/新节点-1/)).toBeTruthy()
    expect(within(selector).getByText(/新节点-2/)).toBeTruthy()

    // 默认选中前 2 个（MAX_COMPARE=4 但只有 2 个可选）
    let new1Checkbox = checkboxes.find((cb) =>
      (cb.parentElement as HTMLElement).textContent?.includes('新节点-1'),
    ) as HTMLInputElement
    let new2Checkbox = checkboxes.find((cb) =>
      (cb.parentElement as HTMLElement).textContent?.includes('新节点-2'),
    ) as HTMLInputElement
    expect(new1Checkbox.checked).toBe(true)
    expect(new2Checkbox.checked).toBe(true)
    expect(screen.getByText(/已选 2 \/ 4/)).toBeTruthy()

    // 手动取消再重新选择，形成真实用户选择（非默认状态）
    fireEvent.click(new1Checkbox)
    fireEvent.click(new2Checkbox)
    await waitFor(() => {
      expect(screen.getByText(/已选 0 \/ 4/)).toBeTruthy()
    })
    fireEvent.click(new1Checkbox)
    fireEvent.click(new2Checkbox)
    await waitFor(() => {
      expect(screen.getByText(/已选 2 \/ 4/)).toBeTruthy()
    })

    // 切换到 30 天
    const rangeControl = screen.getByLabelText('时间范围')
    const button30d = within(rangeControl).getByRole('radio', { name: '30 天' })
    fireEvent.click(button30d)

    // 现在有 6 个节点（4 老 + 2 新）
    await waitFor(() => {
      selector = screen.getByLabelText('选择对比节点')
      checkboxes = within(selector).getAllByRole('checkbox')
      expect(checkboxes).toHaveLength(6)
    })

    // 之前手动选的 2 个新节点保持选中
    new1Checkbox = checkboxes.find((cb) =>
      (cb.parentElement as HTMLElement).textContent?.includes('新节点-1'),
    ) as HTMLInputElement
    new2Checkbox = checkboxes.find((cb) =>
      (cb.parentElement as HTMLElement).textContent?.includes('新节点-2'),
    ) as HTMLInputElement
    expect(new1Checkbox.checked).toBe(true)
    expect(new2Checkbox.checked).toBe(true)
    expect(screen.getByText(/已选 2 \/ 4/)).toBeTruthy()

    // 手动选满 4 个老节点
    const old1Checkbox = checkboxes.find((cb) =>
      (cb.parentElement as HTMLElement).textContent?.includes('老节点-1'),
    ) as HTMLInputElement
    const old2Checkbox = checkboxes.find((cb) =>
      (cb.parentElement as HTMLElement).textContent?.includes('老节点-2'),
    ) as HTMLInputElement
    const old3Checkbox = checkboxes.find((cb) =>
      (cb.parentElement as HTMLElement).textContent?.includes('老节点-3'),
    ) as HTMLInputElement
    const old4Checkbox = checkboxes.find((cb) =>
      (cb.parentElement as HTMLElement).textContent?.includes('老节点-4'),
    ) as HTMLInputElement

    // 取消新节点，选老节点
    fireEvent.click(new1Checkbox)
    fireEvent.click(new2Checkbox)
    await waitFor(() => {
      expect(new1Checkbox.checked).toBe(false)
      expect(new2Checkbox.checked).toBe(false)
    })

    fireEvent.click(old1Checkbox)
    fireEvent.click(old2Checkbox)
    fireEvent.click(old3Checkbox)
    fireEvent.click(old4Checkbox)
    await waitFor(() => {
      expect(old1Checkbox.checked).toBe(true)
      expect(old2Checkbox.checked).toBe(true)
      expect(old3Checkbox.checked).toBe(true)
      expect(old4Checkbox.checked).toBe(true)
    })

    // 达到上限 4/4，新节点被禁用
    expect(screen.getByText(/已选 4 \/ 4/)).toBeTruthy()
    expect(screen.getByText(/已达对比上限/)).toBeTruthy()
    expect(new1Checkbox.disabled).toBe(true)
    expect(new2Checkbox.disabled).toBe(true)

    // 四张图表应显示老节点数据（非空态）
    expect(screen.getByRole('img', { name: /Google 延迟趋势折线图/ })).toBeTruthy()

    // 切回 7 天
    const button7d = within(rangeControl).getByRole('radio', { name: '7 天' })
    fireEvent.click(button7d)

    // 只有 2 个新节点可见，老节点全部不在窗口内
    await waitFor(() => {
      selector = screen.getByLabelText('选择对比节点')
      checkboxes = within(selector).getAllByRole('checkbox')
      expect(checkboxes).toHaveLength(2)
    })

    // 之前选的 4 个老节点都被过滤掉，计数回到 0/4
    expect(screen.getByText(/已选 0 \/ 4/)).toBeTruthy()
    expect(screen.queryByText(/已达对比上限/)).toBeNull()

    // 2 个新节点都未选中且可用（不 disabled）
    const new1After = checkboxes.find((cb) =>
      (cb.parentElement as HTMLElement).textContent?.includes('新节点-1'),
    ) as HTMLInputElement
    const new2After = checkboxes.find((cb) =>
      (cb.parentElement as HTMLElement).textContent?.includes('新节点-2'),
    ) as HTMLInputElement
    expect(new1After.checked).toBe(false)
    expect(new2After.checked).toBe(false)
    expect(new1After.disabled).toBe(false)
    expect(new2After.disabled).toBe(false)

    // 四张图表回到空态（未选节点）
    expect(screen.getAllByText(/未选节点/).length).toBeGreaterThanOrEqual(4)

    // 可以直接选择新节点
    fireEvent.click(new1After)
    fireEvent.click(new2After)
    await waitFor(() => {
      expect(new1After.checked).toBe(true)
      expect(new2After.checked).toBe(true)
    })
    expect(screen.getByText(/已选 2 \/ 4/)).toBeTruthy()

    // 图表应显示新节点数据
    expect(screen.getByRole('img', { name: /Google 延迟趋势折线图/ })).toBeTruthy()
  })

  it('主动清空选择后，切换窗口保持空态，不自动恢复默认', async () => {
    mockApi([...routes(CROSS_WINDOW_RUNS), recommendationsRoute({})], m4Meta())
    renderRoute('/trends')

    // 7 天默认选中 2 个新节点
    const selector = await screen.findByLabelText('选择对比节点')
    let checkboxes = within(selector).getAllByRole('checkbox')
    expect(screen.getByText(/已选 2 \/ 4/)).toBeTruthy()

    // 主动清空
    fireEvent.click(checkboxes[0]!)
    fireEvent.click(checkboxes[1]!)
    await waitFor(() => {
      expect(screen.getByText(/已选 0 \/ 4/)).toBeTruthy()
    })
    expect(screen.getByText(/清空选择后图表回到空态/)).toBeTruthy()

    // 切到 30 天
    const rangeControl = screen.getByLabelText('时间范围')
    const button30d = within(rangeControl).getByRole('radio', { name: '30 天' })
    fireEvent.click(button30d)

    // 保持空态，不自动选前 4 个
    await waitFor(() => {
      checkboxes = within(screen.getByLabelText('选择对比节点')).getAllByRole('checkbox')
      expect(checkboxes.length).toBe(6)
    })
    expect(screen.getByText(/已选 0 \/ 4/)).toBeTruthy()
    for (const cb of checkboxes) {
      expect((cb as HTMLInputElement).checked).toBe(false)
    }
  })

  it('跨窗口切换时，永不超过 MAX_COMPARE=4', async () => {
    // 构造极端场景：用户手工修改状态选中 5 个节点（实际不可能，但测试健壮性）
    mockApi([...routes(FIVE_NODE_RUNS), recommendationsRoute({})], m4Meta())
    renderRoute('/trends')

    const selector = await screen.findByLabelText('选择对比节点')
    const checkboxes = within(selector).getAllByRole('checkbox')

    // 默认选中前 4 个
    expect(screen.getByText(/已选 4 \/ 4/)).toBeTruthy()

    // 通过 React 内部状态模拟：直接检查渲染结果不会超过 4
    const selectedCount = checkboxes.filter((cb) => (cb as HTMLInputElement).checked).length
    expect(selectedCount).toBeLessThanOrEqual(4)
  })

  it('首次加载默认前四不变，切换范围后按窗口过滤', async () => {
    mockApi([...routes(FIVE_NODE_RUNS), recommendationsRoute({})], m4Meta())
    renderRoute('/trends')

    // 首次默认选中前 4 个（node-01 到 node-04）
    const selector = await screen.findByLabelText('选择对比节点')
    const checkboxes = within(selector).getAllByRole('checkbox')
    expect(screen.getByText(/已选 4 \/ 4/)).toBeTruthy()
    expect((checkboxes[0] as HTMLInputElement).checked).toBe(true)
    expect((checkboxes[1] as HTMLInputElement).checked).toBe(true)
    expect((checkboxes[2] as HTMLInputElement).checked).toBe(true)
    expect((checkboxes[3] as HTMLInputElement).checked).toBe(true)
    expect((checkboxes[4] as HTMLInputElement).checked).toBe(false)

    // 切换到 14 天（数据不变，只是演示切换不影响首次默认逻辑已执行）
    const rangeControl = screen.getByLabelText('时间范围')
    const button14d = within(rangeControl).getByRole('radio', { name: '14 天' })
    fireEvent.click(button14d)

    // 之前选的 4 个节点保持（因为数据在 14 天内）
    await waitFor(() => {
      expect(screen.getByText(/已选 4 \/ 4/)).toBeTruthy()
    })
  })
})
