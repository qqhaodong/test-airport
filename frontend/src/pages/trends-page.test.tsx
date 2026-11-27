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
