import { describe, expect, it } from 'vitest'
import type { PurityScore, RecommendationCandidate, RecommendationReport, RunJob } from '@ipcheck/contracts'
import {
  availabilityMatrix,
  dateKey,
  deriveTrends,
  latencySeries,
  purityScoresOfReport,
  puritySeries,
  speedBars,
} from './trends'

function run(overrides: Partial<RunJob> & Pick<RunJob, 'id' | 'createdAt'>): RunJob {
  return {
    status: 'done',
    startedAt: overrides.createdAt,
    total: 1,
    completed: 1,
    results: [],
    speedTest: false,
    ...overrides,
  }
}

const RUNS: RunJob[] = [
  run({
    id: 'run-1',
    createdAt: '2026-11-01T10:00:00+08:00',
    results: [
      {
        nodeId: 'n1',
        nodeName: '香港-01',
        protocol: 'ss',
        status: 'ok',
        exitIp: { status: 'ok', latencyMs: 100, httpStatus: 200 },
        google: { status: 'ok', latencyMs: 220, httpStatus: 200 },
        ai: { gemini: { status: 'ok', latencyMs: 999, httpStatus: 200 } },
        purity: { status: 'ok', latencyMs: 150, httpStatus: 200 },
        durationMs: 900,
      },
    ],
  }),
  run({
    id: 'run-2',
    createdAt: '2026-11-02T10:00:00+08:00',
    results: [
      {
        nodeId: 'n1',
        nodeName: '香港-01',
        protocol: 'ss',
        status: 'restricted',
        exitIp: { status: 'ok', latencyMs: 300, httpStatus: 200 },
        google: { status: 'restricted', latencyMs: 420, httpStatus: 404 },
        ai: { gemini: { status: 'restricted', latencyMs: 888, httpStatus: 404 } },
        speed: { status: 'ok', latencyMs: 2000, mbps: 42.5, httpStatus: 200 },
        durationMs: 1200,
      },
      {
        nodeId: 'n2',
        nodeName: '日本-02',
        protocol: 'vmess',
        status: 'unknown',
        durationMs: 12,
        error: '内核未安装',
      },
    ],
  }),
  run({
    id: 'run-3',
    createdAt: '2026-11-02T18:00:00+08:00',
    results: [
      {
        nodeId: 'n1',
        nodeName: '香港-01',
        protocol: 'ss',
        status: 'blocked',
        exitIp: { status: 'ok', latencyMs: 500, httpStatus: 200 },
        durationMs: 800,
      },
    ],
  }),
]

describe('dateKey', () => {
  it('按本地时区取 YYYY-MM-DD', () => {
    expect(dateKey('2026-11-02T18:00:00+08:00')).toMatch(/^\d{4}-\d{2}-\d{2}$/)
    expect(dateKey('不是日期')).toBe('未知日期')
  })
})

describe('deriveTrends', () => {
  it('按节点聚合、按时间升序、不为缺失指标补点', () => {
    const trends = deriveTrends(RUNS)
    expect(trends.map((trend) => trend.nodeId)).toEqual(['n1', 'n2'])
    const n1 = trends[0]!
    expect(n1.points.map((point) => point.runId)).toEqual(['run-1', 'run-2', 'run-3'])
    // run-2 没测纯净度 → 缺口，不是 0
    expect(n1.points[1]!.purityStatus).toBeUndefined()
    // run-3 没测速 → 缺口
    expect(n1.points[2]!.speedMbps).toBeUndefined()
    // run-3 没测 Google → 缺口
    expect(n1.points[2]!.googleLatencyMs).toBeUndefined()
  })

  it('results 为空或缺失时不产生节点序列', () => {
    const trends = deriveTrends([run({ id: 'r', createdAt: '2026-11-03T00:00:00+08:00' })])
    expect(trends).toEqual([])
  })
})

describe('latencySeries', () => {
  it('只取有延迟数据的点，同日多次取平均', () => {
    const trends = deriveTrends(RUNS)
    const series = latencySeries(trends, 'googleLatencyMs')
    const n1 = series.find((item) => item.nodeId === 'n1')
    expect(n1?.points).toEqual([
      { date: dateKey('2026-11-01T10:00:00+08:00'), ms: 220 },
      { date: dateKey('2026-11-02T10:00:00+08:00'), ms: 420 },
    ])
    const n2 = series.find((item) => item.nodeId === 'n2')
    expect(n2?.points).toEqual([])
  })

  it('Google 延迟只取 generate_204 探针，Gemini 的延迟不顶替', () => {
    const onlyGemini = run({
      id: 'gemini-only',
      createdAt: '2026-11-06T10:00:00+08:00',
      results: [
        {
          nodeId: 'n1',
          nodeName: '香港-01',
          protocol: 'ss',
          status: 'ok',
          // Gemini 可达且很快，但本次没有 Google 204 证据：延迟必须留空。
          ai: { gemini: { status: 'ok', latencyMs: 180, httpStatus: 200 } },
          durationMs: 1,
        },
      ],
    })
    const trends = deriveTrends([onlyGemini])
    expect(trends[0]!.points[0]!.googleLatencyMs).toBeUndefined()
    expect(latencySeries(trends, 'googleLatencyMs')[0]!.points).toEqual([])
  })

  it('同日多点取平均后取整', () => {
    const sameDay = [
      run({
        id: 'a',
        createdAt: '2026-11-05T08:00:00+08:00',
        results: [
          {
            nodeId: 'n1',
            nodeName: '香港-01',
            protocol: 'ss',
            status: 'ok',
            google: { status: 'ok', latencyMs: 100, httpStatus: 200 },
            ai: { gemini: { status: 'ok', latencyMs: 700, httpStatus: 200 } },
            durationMs: 1,
          },
        ],
      }),
      run({
        id: 'b',
        createdAt: '2026-11-05T20:00:00+08:00',
        results: [
          {
            nodeId: 'n1',
            nodeName: '香港-01',
            protocol: 'ss',
            status: 'ok',
            google: { status: 'ok', latencyMs: 150, httpStatus: 200 },
            ai: { gemini: { status: 'ok', latencyMs: 800, httpStatus: 200 } },
            durationMs: 1,
          },
        ],
      }),
    ]
    const series = latencySeries(deriveTrends(sameDay), 'googleLatencyMs')
    expect(series[0]!.points).toEqual([{ date: dateKey('2026-11-05T08:00:00+08:00'), ms: 125 }])
  })
})

describe('speedBars', () => {
  it('未测速节点标记 measured=false，而不是画 0 条', () => {
    const bars = speedBars(deriveTrends(RUNS))
    const n1 = bars.find((bar) => bar.nodeId === 'n1')
    expect(n1).toMatchObject({ measured: true, avgMbps: 42.5 })
    const n2 = bars.find((bar) => bar.nodeId === 'n2')
    expect(n2).toMatchObject({ measured: false })
    expect(n2?.avgMbps).toBeUndefined()
  })
})

describe('availabilityMatrix', () => {
  it('日期升序、同日多测取最差档位、无记录格子为 null', () => {
    const matrix = availabilityMatrix(deriveTrends(RUNS))
    expect(matrix.dates).toEqual([
      dateKey('2026-11-01T10:00:00+08:00'),
      dateKey('2026-11-02T10:00:00+08:00'),
    ])
    const n1 = matrix.rows.find((row) => row.nodeId === 'n1')
    // 11-02 有 restricted + blocked 两次 → 取最差 down
    expect(n1?.cells).toEqual(['ok', 'down'])
    const n2 = matrix.rows.find((row) => row.nodeId === 'n2')
    // n2 只在 11-02 有记录 → 11-01 是 null（留白）
    expect(n2?.cells).toEqual([null, 'unknown'])
  })
})

/** 纯净分（PurityScore）与推荐候选的最小完整夹具。 */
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

function candidateOf(nodeId: string, score: number, measured = true): RecommendationCandidate {
  return {
    nodeId,
    nodeName: `节点-${nodeId}`,
    protocol: 'ss',
    rank: 1,
    total: 1,
    ai: { key: 'ai', label: 'AI', score: 0, max: 0, measured: false, detail: '' },
    latency: { key: 'latency', label: '延迟', score: 0, max: 0, measured: false, detail: '' },
    purityDimension: { key: 'purity', label: '纯净', score: 0, max: 0, measured: false, detail: '' },
    speed: { key: 'speed', label: '速度', score: 0, max: 0, measured: false, detail: '' },
    purity: {
      ...PURITY_BASE,
      score,
      finalScore: score,
      measured,
      // 与引擎语义一致：未测量时 Score=0 只是占位
      rating: measured ? '干净' : '—',
      ratingKey: measured ? 'clean' : 'unknown',
    },
    latencyMs: 0,
    eligible: false,
    reasons: [],
  }
}

function reportWith(
  entries: Array<{ nodeId: string; score: number; measured?: boolean }>,
): RecommendationReport {
  return {
    generatedAt: '2026-11-02T10:00:00+08:00',
    thresholds: { aiMinAvailable: 2, aiTotal: 3, maxLatencyMs: 300, minPurity: 70, minSpeedMbps: 2 },
    evaluated: entries.length,
    eligible: 0,
    candidates: entries.map((entry) =>
      candidateOf(entry.nodeId, entry.score, entry.measured ?? true),
    ),
    nonCandidates: [],
    explain: [],
  }
}

describe('purityScoresOfReport', () => {
  it('只取实测的纯净分；未测量（Score=0 占位）与空报告不产生分数', () => {
    const scores = purityScoresOfReport(
      reportWith([
        { nodeId: 'n1', score: 85 },
        { nodeId: 'n2', score: 78 },
        { nodeId: 'n3', score: 0, measured: false },
      ]),
    )
    expect(scores.get('n1')).toBe(85)
    expect(scores.get('n2')).toBe(78)
    expect(scores.has('n3')).toBe(false)
    // 没有报告（hasRun:false 时调用方不传）→ 空 Map
    expect(purityScoresOfReport(undefined).size).toBe(0)
  })
})

describe('puritySeries', () => {
  it('按 run 的报告把分数接到趋势点上；缺报告或缺分的点跳过，不补点', () => {
    const trends = deriveTrends(RUNS)
    const scoresByRun = new Map<string, Map<string, number>>([
      ['run-1', new Map([['n1', 85]])],
      ['run-2', new Map([['n1', 78]])],
      // run-3 没有评分报告 → n1 的第三个点跳过
    ])
    const series = puritySeries(trends, scoresByRun)
    const n1 = series.find((item) => item.nodeId === 'n1')
    expect(n1?.points).toEqual([
      { date: dateKey('2026-11-01T10:00:00+08:00'), ms: 85 },
      { date: dateKey('2026-11-02T10:00:00+08:00'), ms: 78 },
    ])
    const n2 = series.find((item) => item.nodeId === 'n2')
    expect(n2?.points).toEqual([])
  })
})
