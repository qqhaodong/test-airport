import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import type { RecommendationCandidate, RunJob, RunNodeResult } from '@ipcheck/contracts'
import { M4_CAPABILITIES } from '@ipcheck/contracts'
import { TEST_SUBSCRIPTION, clearGuideState, installBridge, m4Meta, makeNode, renderRoute, resetHarness } from '../test/harness'
import { json, mockApi, apiError } from '../test/api-mock'

/**
 * 概览页（表1/表2）接线回归：四个指标卡、AI 与流媒体矩阵、推荐 Top3、
 * 最近运行记录全部来自真实持久化结果；没有检查历史时显示「完成检查后统计」。
 */

const LATEST: Record<string, RunNodeResult> = {
  'node-hk': {
    nodeId: 'node-hk',
    nodeName: '香港-01',
    protocol: 'ss',
    status: 'ok',
    google: { status: 'ok', latencyMs: 120 },
    ai: {
      chatgpt: { status: 'ok', latencyMs: 300 },
      claude: { status: 'ok', latencyMs: 280 },
      gemini: { status: 'ok', latencyMs: 260 },
    },
    durationMs: 1000,
  },
}

/**
 * 一条契约形状的推荐候选（字段与 Go 侧 recommend.Candidate 的 JSON 一一对应）。
 * 预览卡只读 nodeId 与 eligible，但夹具必须保持引擎真实结构，否则「eligible
 * 与 candidates 不一致」会让测试替一个不存在的响应背书。
 */
function makeCandidate(
  nodeId: string,
  overrides: Partial<RecommendationCandidate> = {},
): RecommendationCandidate {
  return {
    nodeId,
    nodeName: nodeId,
    protocol: 'ss',
    exitIp: '203.0.113.7',
    rank: 1,
    total: 94,
    ai: { key: 'ai', label: 'AI 可用性', score: 34, max: 40, measured: true, detail: '' },
    latency: { key: 'latency', label: '延迟表现', score: 24, max: 25, measured: true, detail: '' },
    purityDimension: { key: 'purity', label: '纯净度', score: 26, max: 25, measured: true, detail: '' },
    speed: { key: 'speed', label: '下载速度', score: 10, max: 10, measured: true, detail: '' },
    purity: {
      score: 88,
      finalScore: 88,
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
    },
    latencyMs: 120,
    mbps: 12,
    eligible: true,
    reasons: [],
    ...overrides,
  }
}

function routes(runItems?: RunJob[]) {
  return [
    { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
    { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [makeNode({ id: 'node-hk' })], total: 1, matched: 1 }) },
    { method: 'GET', path: '/api/v1/nodes/latest-results', respond: () => json({ generatedAt: '2026-11-07T05:00:00Z', results: LATEST }) },
    {
      method: 'GET',
      path: '/api/v1/recommendations',
      respond: () =>
        json({
          hasRun: true,
          // 引擎在 hasRun=true 时总会回填 runId（m4.go 的 envelope["runId"]），
          // 推荐卡要按它回到来源运行核对覆盖，所以夹具必须给。
          runId: 'run-1',
          report: {
            generatedAt: '2026-11-07T05:00:00Z',
            thresholds: {},
            evaluated: 1,
            eligible: 1,
            candidates: [
              {
                nodeId: 'node-hk',
                nodeName: '香港-01',
                protocol: 'ss',
                exitIp: '203.0.113.7',
                rank: 1,
                total: 1,
                ai: { label: 'AI', score: 40, max: 40, measured: true, detail: '' },
                latency: { label: '延迟', score: 25, max: 25, measured: true, detail: '' },
                purityDimension: { label: '纯净', score: 25, max: 25, measured: true, detail: '' },
                speed: { label: '速度', score: 10, max: 10, measured: true, detail: '' },
                purity: {
                  score: 86,
                  finalScore: 86,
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
                },
                latencyMs: 120,
                mbps: 12,
                eligible: true,
                reasons: [],
              },
            ],
            nonCandidates: [],
            explain: [],
          },
        }),
    },
    {
      method: 'GET',
      path: '/api/v1/runs',
      respond: () =>
        json({
          items: runItems ?? [
            {
              id: 'run-1',
              status: 'done',
              createdAt: '2026-11-07T05:00:00Z',
              startedAt: '2026-11-07T05:00:00Z',
              finishedAt: '2026-11-07T05:00:10Z',
              // 通过率口径：实际通过数 / 检查总数。这里 2 个节点里 1 个通过 → 50%。
              total: 2,
              completed: 2,
              results: [
                { ...LATEST['node-hk'], status: 'ok' },
                {
                  nodeId: 'node-jp',
                  nodeName: '日本-01',
                  protocol: 'vmess',
                  status: 'blocked',
                  durationMs: 800,
                },
              ],
              speedTest: false,
              trigger: 'manual',
            } as RunJob,
          ],
          total: 1,
        }),
    },
  ]
}

beforeEach(() => {
  resetHarness()
})

describe('OverviewPage 表1/表2 接线', () => {
  it('四指标卡、矩阵、Top3 与最近运行记录来自真实结果', async () => {
    mockApi(routes(), m4Meta())
    installBridge()
    renderRoute('/overview')

    // AI 全可用 1 个（100% 占比）——等 latest-results 异步到位。
    // 注意：目录查询在途时脚注是「节点目录尚未就绪」（不再是「完成检查后统计」），
    // 所以等待条件要盯真正的落定信号「100% 占比」，否则会在加载窗口里提前通过。
    await waitFor(() =>
      expect(screen.getByTestId('metric-ai-all').textContent).toContain('100% 占比'),
    )
    expect(screen.getByTestId('metric-ai-all').textContent).toContain('1')
    // 平均延迟 120 ms + P95 120 ms
    expect(screen.getByTestId('metric-latency').textContent).toContain('120')
    expect(screen.getByTestId('metric-latency').textContent).toContain('P95: 120 ms')
    // 优质推荐 = 推荐报告 eligible 1
    expect(screen.getByTestId('metric-eligible').textContent).toContain('1')
    // 矩阵：Google 稳定（100%）
    expect(screen.getByTestId('matrix-google').textContent).toContain('稳定')
    // Top3 出口与协议
    expect(await screen.findByText('203.0.113.7 · SS')).toBeTruthy()
    // 最近运行记录：手动发起 + 通过率按「实际通过数 / 检查总数」= 1/2
    expect(screen.getByText('手动发起')).toBeTruthy()
    expect(screen.getByText('通过率 50%')).toBeTruthy()
  })

  it('进行中的运行不显示最终通过率，只显示进行中', async () => {
    mockApi(
      routes([
        {
          id: 'run-running',
          status: 'running',
          createdAt: '2026-11-07T06:00:00Z',
          startedAt: '2026-11-07T06:00:00Z',
          total: 3,
          completed: 1,
          // 已跑完的 1 个还是失败：不能按 1/3 或 0/1 提前发一个「最终通过率」。
          results: [
            {
              nodeId: 'node-jp',
              nodeName: '日本-01',
              protocol: 'vmess',
              status: 'blocked',
              durationMs: 800,
            },
          ],
          speedTest: false,
          trigger: 'manual',
        } as RunJob,
      ]),
      m4Meta(),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByText('手动发起')).toBeTruthy()
    expect(screen.getByText('通过率 进行中')).toBeTruthy()
    expect(screen.queryByText(/通过率 \d+%/)).toBeNull()
  })

  it('没有检查历史时指标如实显示「完成检查后统计」', async () => {
    mockApi(
      [
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [], total: 0 }) },
        { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [], total: 0, matched: 0 }) },
        { method: 'GET', path: '/api/v1/nodes/latest-results', respond: () => json({ generatedAt: '2026-11-07T05:00:00Z', results: {} }) },
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () =>
            json({ hasRun: false, report: { generatedAt: '', thresholds: {}, evaluated: 0, eligible: 0, candidates: [], nonCandidates: [], explain: [] } }),
        },
        { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
      ],
      m4Meta(),
    )
    installBridge()
    renderRoute('/overview')

    // 目录查询落定（空目录）后脚注才是「完成检查后统计」；加载窗口里是
    // 「节点目录尚未就绪」，所以用 waitFor 等真正的目标态，不用同步取值。
    await waitFor(() =>
      expect(screen.getByTestId('metric-ai-all').textContent).toContain('完成检查后统计'),
    )
    // mock 数据确实为空：等查询真实落定后空态出现（冷启动窗口内这里是加载态，
    // 不能像旧实现那样在 meta 窗口期就提前显示假空态让断言侥幸通过）。
    expect((await screen.findAllByText('还没有检查结果')).length).toBeGreaterThan(0)
  })
})


/**
 * 概览 KPI 的「未测」与「测出 0」必须分开。两张卡**不共用同一套口径**，各自守
 * 同一条纪律：拿不到证据就出「—」，出数时必须同时披露覆盖范围。
 *
 * 查询状态优先于数据口径（本任务新增）：能力关闭 / 目录读取失败 / 目录在途 三种情形都
 * 等于「拿不到当前节点范围」，主值一律「—」，脚注分别写清是哪一种，绝不冒称
 * 「完成检查后统计」或「该次检查没有可判定节点」——那两句是数据结论，不是查询状态。
 *
 * - AI 卡的数据源是 latest-results（跨运行聚合）；「已测」= 该节点至少有一项
 *   chatgpt/claude/gemini 判定不是 unknown。没勾 AI 服务的成功结果（引擎不初始化
 *   result.AI，加上 `json:"ai,omitempty"`，连 ai 键都没有）与三项全 unknown 都不
 *   进分母：主数值「—」，脚注「最近结果未含 AI 判定」；只有真的取得 AI 判定才算分母，
 *   全失败保留真实 0，有通过则是正数。
 * - 「完整覆盖」要两个条件同时成立：每个当前节点都测到了 AI，且三个维度都有可判定
 *   证据。单节点只回 chatgpt（claude/gemini unknown 或缺键）时节点覆盖面够了、维度
 *   没齐，此时只报「已测 AI m/t · 缺证 Claude、Gemini」，绝不输出「x% 占比」——否则
 *   「缺证」会被读成「测过且全部不可用」。「AI 全可用」主值始终只计三项全 ok 的节点。
 * - 推荐卡的数据源是报告所属的那一次运行；「已测」= 该运行对当前节点有非节点级
 *   跳过的结果。原因逐档分开：推荐能力关闭 →「当前引擎未启用推荐能力」；订阅/检查
 *   能力缺失 →「…不可用，无法核对运行历史」；/runs 在途 →「运行历史尚未就绪」；
 *   /runs 失败 →「运行历史读取失败，无法核对来源运行」；列表里没有该 runId →
 *   「未能匹配到本次推荐对应的运行记录」；来源存在但一条可判定结果都没有 →
 *   「该次检查没有可判定节点」；从未检查过 →「完成检查后统计」。
 * - 检查确实跑完且覆盖全部当前节点 → 真实 0 显示 0，正数显示正数。
 * - 覆盖不完整（历史结果叠加新未测节点、混合有效与跳过、推荐运行只覆盖部分当前
 *   节点）→ 两卡按各自数据源披露缺口，且不再声称「x% 占比」「通过当前推荐门槛」。
 * 旧实现里 AI 卡把「非 error」当「已测」、推荐卡只看 recommendations.hasRun：于是一次
 * 没勾 AI 服务的检查会显示「0 个 · 0% 占比」，同一份全跳过数据还会同时渲染出「—」
 * 与「0 个达标」两种互斥结论。
 *
 * 推荐卡的两条硬约束（operator 预检）：① 无法从来源运行独立证明「至少测到一个
 * 当前节点」时一律按未知处理（fail-closed），不拿占位 0 冒充真实 0；② 覆盖统计
 * 只能来自报告所属运行，不能借 latest-results 的跨运行聚合给单次运行背书。
 *
 * 第三条（operator 第二轮）：主数值也不能用 report.eligible——引擎把完整来源 job
 * 交给 Evaluate，它包含该次运行里之后被删除的节点。达标数必须按当前目录过滤
 * report.candidates 计数，被排除的历史达标候选单独披露；夹具保持引擎真实结构
 * （eligible === candidates.length，含已删除候选与当前不达标候选）。
 */
describe('OverviewPage KPI 未测状态与真实 0 的区分', () => {
  /** 指标卡主数值（去掉单位文本）；占位符状态返回「—」。 */
  function kpiValue(testId: string): string {
    const value = screen.getByTestId(testId).querySelector('.ui-metric__value')
    if (!value) return '<no-value>'
    const unit = value.querySelector('.ui-metric__unit')?.textContent ?? ''
    return (value.textContent ?? '').replace(unit, '').trim()
  }

  function nodeResult(overrides: Partial<RunNodeResult> & { nodeId: string }): RunNodeResult {
    return {
      nodeName: '香港-01',
      protocol: 'ss',
      status: 'ok',
      google: { status: 'ok', latencyMs: 120 },
      ai: {
        chatgpt: { status: 'ok', latencyMs: 300 },
        claude: { status: 'ok', latencyMs: 280 },
        gemini: { status: 'ok', latencyMs: 260 },
      },
      durationMs: 1000,
      ...overrides,
    }
  }

  const doneRun = (results: RunNodeResult[], overrides: Partial<RunJob> = {}): RunJob =>
    ({
      id: 'run-1',
      status: 'done',
      createdAt: '2026-11-07T05:00:00Z',
      startedAt: '2026-11-07T05:00:00Z',
      finishedAt: '2026-11-07T05:00:10Z',
      total: results.length,
      completed: results.length,
      results,
      speedTest: false,
      trigger: 'manual',
      ...overrides,
    }) as RunJob

  /** 节点级跳过（内核未安装等）：有结果对象，但整条没有可判定证据。 */
  const skippedResult = (nodeId: string): RunNodeResult =>
    nodeResult({
      nodeId,
      status: 'unknown',
      error: '没有可用的测试内核，本次未探测',
      google: { status: 'unknown', latencyMs: 0 },
      ai: {},
    })

  /**
   * 本次运行没勾选 AI 服务的成功结果：engine/internal/check/executor.go 在
   * Options.AI=false 时根本不初始化 result.AI，加上 runner.go 的
   * `json:"ai,omitempty"`，返回的 JSON 里**连 ai 键都没有**，也没有 error。
   * 用 delete 造出「键不存在」而不是 `ai: undefined`，贴合真实响应形状。
   */
  const noAiResult = (nodeId: string): RunNodeResult => {
    const result = nodeResult({ nodeId })
    delete result.ai
    return result
  }

  /** 勾了 AI 但三项证据全为 unknown：有 ai 键，却没有一条可判定结论。 */
  const unknownAiResult = (nodeId: string): RunNodeResult =>
    nodeResult({
      nodeId,
      status: 'unknown',
      google: { status: 'ok', latencyMs: 120 },
      ai: {
        chatgpt: { status: 'unknown', latencyMs: 0 },
        claude: { status: 'unknown', latencyMs: 0 },
        gemini: { status: 'unknown', latencyMs: 0 },
      },
    })

  function kpiRoutes(options: {
    nodeIds?: string[]
    results?: Record<string, RunNodeResult>
    hasRun?: boolean
    runs?: RunJob[]
    /** null = 引擎没回 runId（无法定位来源运行）；缺省 'run-1'。 */
    recommendRunId?: string | null
    evaluated?: number
    /** 达标候选（引擎契约：report.eligible === candidates.length）。 */
    candidates?: RecommendationCandidate[]
    /** 未达标候选（含节点级跳过）。 */
    nonCandidates?: RecommendationCandidate[]
  }) {
    const nodeIds = options.nodeIds ?? []
    const results = options.results ?? {}
    const hasRun = options.hasRun ?? false
    const runs = options.runs ?? []
    const recommendRunId = options.recommendRunId === undefined ? 'run-1' : options.recommendRunId
    const candidates = options.candidates ?? []
    const nonCandidates = options.nonCandidates ?? []
    return [
      {
        method: 'GET',
        path: '/api/v1/subscriptions',
        respond: () => json({ items: nodeIds.length > 0 ? [TEST_SUBSCRIPTION] : [], total: nodeIds.length > 0 ? 1 : 0 }),
      },
      {
        method: 'GET',
        path: '/api/v1/nodes',
        respond: () =>
          json({
            items: nodeIds.map((id) => makeNode({ id })),
            total: nodeIds.length,
            matched: nodeIds.length,
          }),
      },
      {
        method: 'GET',
        path: '/api/v1/nodes/latest-results',
        respond: () => json({ generatedAt: '2026-11-07T05:00:00Z', results }),
      },
      {
        method: 'GET',
        path: '/api/v1/recommendations',
        respond: () =>
          json({
            hasRun,
            ...(hasRun && recommendRunId ? { runId: recommendRunId } : {}),
            report: {
              generatedAt: hasRun ? '2026-11-07T05:00:00Z' : '',
              thresholds: {},
              // Evaluate 对每条结果都计数、并把每条结果放进 candidates 或
              // nonCandidates，因此 eligible 恒等于 candidates.length。
              evaluated: hasRun
                ? (options.evaluated ?? candidates.length + nonCandidates.length)
                : 0,
              eligible: candidates.length,
              candidates,
              nonCandidates,
              explain: [],
            },
          }),
      },
      { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: runs, total: runs.length }) },
    ]
  }

  it('空项目：两个 KPI 主数值都是「—」，不显示 0', async () => {
    mockApi(kpiRoutes({}), m4Meta({ counts: { subscriptions: 0, nodes: 0, runs: 0 } }))
    installBridge()
    renderRoute('/overview')

    // 两个空态都出现 = 检查结果与推荐查询都真实落定（不是加载中的假空态）
    expect((await screen.findAllByText('还没有检查结果')).length).toBeGreaterThan(0)
    expect((await screen.findAllByText('还没有推荐结果')).length).toBeGreaterThan(0)

    expect(kpiValue('metric-ai-all')).toBe('—')
    expect(kpiValue('metric-eligible')).toBe('—')
    expect(screen.getByTestId('metric-ai-all').textContent).toContain('完成检查后统计')
    expect(screen.getByTestId('metric-eligible').textContent).toContain('完成检查后统计')
  })

  it('已导入节点但全部未检测：两个 KPI 主数值仍是「—」，不把空对象当结果', async () => {
    mockApi(
      kpiRoutes({ nodeIds: ['node-hk', 'node-jp', 'node-sg'] }),
      m4Meta({ counts: { subscriptions: 1, nodes: 3, runs: 0 } }),
    )
    installBridge()
    renderRoute('/overview')

    // 矩阵渲染 = latest-results 已返回且节点已就绪；此时真实结论就是「没测过」
    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    expect(screen.getByTestId('metric-nodes').textContent).toContain('3')

    expect(kpiValue('metric-ai-all')).toBe('—')
    expect(kpiValue('metric-eligible')).toBe('—')
    // 节点总数卡如实给出「未检测 3」，与 KPI 的「—」口径一致
    expect(screen.getByTestId('metric-nodes').textContent).toContain('未检测 3')
  })

  it('成功检查后真实 0：两个 KPI 显示 0（不是「—」，也不是沿用未测状态）', async () => {
    const blocked = nodeResult({
      nodeId: 'node-hk',
      status: 'blocked',
      google: { status: 'blocked', latencyMs: 240 },
      ai: {
        chatgpt: { status: 'blocked', latencyMs: 240 },
        claude: { status: 'blocked', latencyMs: 240 },
        gemini: { status: 'blocked', latencyMs: 240 },
      },
    })
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk'],
        results: { 'node-hk': blocked },
        hasRun: true,
        nonCandidates: [makeCandidate('node-hk', { eligible: false, total: 41, reasons: ['节点判定为「阻断」'] })],
        runs: [doneRun([blocked])],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    // 报告脚注出现 = hasRun 为真的推荐结论已到位；0 个达标不得写成「通过当前推荐门槛」
    await waitFor(() =>
      expect(screen.getByTestId('metric-eligible').textContent).toContain('无节点通过门槛'),
    )
    expect(screen.getByTestId('metric-eligible').textContent).not.toContain('通过当前推荐门槛')

    // AI 已真实探测（三项均 blocked，不是 unknown）→ 这是「测过且全部失败」的真实 0
    expect(kpiValue('metric-ai-all')).toBe('0')
    expect(screen.getByTestId('metric-ai-all').textContent).toContain('0% 占比')
    expect(kpiValue('metric-eligible')).toBe('0')
  })

  it('成功检查后正数：两个 KPI 显示真实计算值', async () => {
    const hk = nodeResult({ nodeId: 'node-hk' })
    const jp = nodeResult({
      nodeId: 'node-jp',
      status: 'restricted',
      ai: {
        chatgpt: { status: 'restricted', latencyMs: 300 },
        claude: { status: 'blocked', latencyMs: 300 },
        gemini: { status: 'ok', latencyMs: 260 },
      },
    })
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk', 'node-jp'],
        results: { 'node-hk': hk, 'node-jp': jp },
        hasRun: true,
        candidates: [makeCandidate('node-hk'), makeCandidate('node-jp', { rank: 2 })],
        runs: [doneRun([hk, jp])],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await waitFor(() =>
      expect(screen.getByTestId('metric-eligible').textContent).toContain('通过当前推荐门槛'),
    )

    // 只有香港-01 三项 AI 全通 → 1；两个都过门槛 → 2
    expect(kpiValue('metric-ai-all')).toBe('1')
    expect(kpiValue('metric-eligible')).toBe('2')
  })

  it('本次检查没勾 AI 服务：AI 卡显示「—」并说明未测，推荐卡仍按引擎口径出数', async () => {
    // Runs 允许只勾流媒体/纯净度。此时引擎不初始化 result.AI，runner.go 的
    // `json:"ai,omitempty"` 让整条结果连 ai 键都没有，而且没有 error——旧实现把
    // 「非 error」当「已测」，于是渲染成「0 个 · 0% 占比」，把未测冒充成测过且零可用。
    const noAi = noAiResult('node-hk')
    expect('ai' in noAi).toBe(false)
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk'],
        results: { 'node-hk': noAi },
        hasRun: true,
        candidates: [makeCandidate('node-hk')],
        runs: [doneRun([noAi])],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    // AI 维度一条判定都没有 → 占位「—」，不许出 0。（等脚注落定，别用加载态的「—」侥幸通过）
    await waitFor(() =>
      expect(screen.getByTestId('metric-ai-all').textContent).toContain('最近结果未含 AI 判定'),
    )
    expect(kpiValue('metric-ai-all')).toBe('—')
    expect(screen.getByTestId('metric-ai-all').textContent).not.toContain('占比')

    // 推荐卡的数据源是那次运行本身（节点非节点级跳过）→ 结论成立，如实出数
    await waitFor(() => expect(kpiValue('metric-eligible')).toBe('1'))
    expect(screen.getByTestId('metric-eligible').textContent).toContain('通过当前推荐门槛')
  })

  it('三项 AI 证据全为 unknown：同样按未测算，不把「没证据」当「测过且零可用」', async () => {
    const unknownAi = unknownAiResult('node-hk')
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk'],
        results: { 'node-hk': unknownAi },
        hasRun: true,
        nonCandidates: [
          makeCandidate('node-hk', { eligible: false, total: 41, reasons: ['AI 可用 0/3 低于门槛 2/3'] }),
        ],
        runs: [doneRun([unknownAi])],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await waitFor(() =>
      expect(screen.getByTestId('metric-ai-all').textContent).toContain('最近结果未含 AI 判定'),
    )
    expect(kpiValue('metric-ai-all')).toBe('—')
    expect(screen.getByTestId('metric-ai-all').textContent).not.toContain('0% 占比')

    // 推荐卡不受影响：那次运行确实测到节点、只是不达标 → 真实 0，不是「—」
    await waitFor(() => expect(kpiValue('metric-eligible')).toBe('0'))
    expect(screen.getByTestId('metric-eligible').textContent).toContain('无节点通过门槛')
  })

  it('部分节点未测 AI：分母只算已测，缺口单列「未测 AI」而不并进「跳过」', async () => {
    const hk = nodeResult({ nodeId: 'node-hk' })
    const jp = noAiResult('node-jp')
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk', 'node-jp'],
        results: { 'node-hk': hk, 'node-jp': jp },
        hasRun: true,
        candidates: [makeCandidate('node-hk')],
        runs: [doneRun([hk, jp])],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await waitFor(() => expect(kpiValue('metric-ai-all')).toBe('1'))
    const aiText = screen.getByTestId('metric-ai-all').textContent ?? ''
    // 只有 hk 真的有 AI 判定 → 分母 1/2；jp 有结果却没测 AI，必须单列
    expect(aiText).toContain('已测 AI 1/2 · 未测 AI 1')
    expect(aiText).not.toContain('跳过')
    expect(aiText).not.toContain('占比')

    // 推荐卡按来源运行的覆盖：两个当前节点都有非跳过结果 → 完整口径
    await waitFor(() => expect(kpiValue('metric-eligible')).toBe('1'))
    expect(screen.getByTestId('metric-eligible').textContent).toContain('通过当前推荐门槛')
  })

  it('结果全部是节点级跳过（本次未探测）时不算有效结果：两张卡都显示「—」', async () => {
    const skipped = skippedResult('node-hk')
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk'],
        results: { 'node-hk': skipped },
        hasRun: true,
        nonCandidates: [makeCandidate('node-hk', { eligible: false, total: 0, reasons: ['节点判定为「未知」'] })],
        runs: [doneRun([skipped])],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    // 跳过 ≠ 测出 0：没有一条可判定结果时不能声称「AI 全可用 = 0」
    expect(kpiValue('metric-ai-all')).toBe('—')

    // 同一份数据下推荐卡此前显示「0 个达标 · 通过当前推荐门槛」——那是占位 0。
    // 等推荐查询真实落定（hasRun=true 且无候选 → 空态出现）再断言，避免用
    // 加载态里的「—」侥幸通过。来源运行存在但一条可判定结果都没有，
    // 脚注要说清这个原因，而不是和「没跑过检查」共用「完成检查后统计」。
    await screen.findAllByText('还没有推荐结果')
    await waitFor(() => expect(kpiValue('metric-eligible')).toBe('—'))
    expect(screen.getByTestId('metric-eligible').textContent).toContain('该次检查没有可判定节点')
    expect(screen.getByTestId('metric-eligible').textContent).not.toContain('通过当前推荐门槛')
  })

  it('历史结果叠加新未测节点：两卡都按「已测」口径出数并披露覆盖缺口', async () => {
    // node-hk 有历史判定，node-new 导入后还没测过：覆盖不完整。两卡各按自己的
    // 数据源（AI 卡=latest-results 聚合，推荐卡=报告所属运行）披露缺口，任何一张
    // 都不得声称结论覆盖全部当前节点。此处两个数据源覆盖恰好一致，但措辞各自
    // 独立（AI 卡写「已测 AI m/t」，推荐卡写「已测 m/t」），所以分开断言。
    const hk = nodeResult({ nodeId: 'node-hk' })
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk', 'node-new'],
        results: { 'node-hk': hk },
        hasRun: true,
        candidates: [makeCandidate('node-hk')],
        runs: [doneRun([hk])],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await waitFor(() => expect(kpiValue('metric-ai-all')).toBe('1'))

    expect(screen.getByTestId('metric-ai-all').textContent).toContain('已测 AI 1/2 · 未检测 1')
    // 覆盖不全时不再给出「x% 占比」这种以节点总数为分母的完整结论口径
    expect(screen.getByTestId('metric-ai-all').textContent).not.toContain('占比')

    await waitFor(() => expect(kpiValue('metric-eligible')).toBe('1'))
    expect(screen.getByTestId('metric-eligible').textContent).toContain(
      '已测 1/2 · 跳过 0 · 未检测 1',
    )
    expect(screen.getByTestId('metric-eligible').textContent).not.toContain('通过当前推荐门槛')
  })

  it('混合有效与跳过：两卡都只按已测节点给结论，并披露跳过数', async () => {
    const hk = nodeResult({ nodeId: 'node-hk' })
    const jp = skippedResult('node-jp')
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk', 'node-jp'],
        results: { 'node-hk': hk, 'node-jp': jp },
        hasRun: true,
        candidates: [makeCandidate('node-hk')],
        nonCandidates: [makeCandidate('node-jp', { eligible: false, total: 42, reasons: ['AI 可用 1/3 低于门槛 2/3'] })],
        runs: [doneRun([hk, jp])],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await waitFor(() => expect(kpiValue('metric-ai-all')).toBe('1'))

    // AI 卡：jp 整条跳过、没有任何 AI 判定，不进分母，跳过单独披露
    expect(screen.getByTestId('metric-ai-all').textContent).toContain('已测 AI 1/2 · 跳过 1')

    // 本次运行确实测到了 hk：推荐结论成立，但覆盖不完整，同样要披露。
    await waitFor(() => expect(kpiValue('metric-eligible')).toBe('1'))
    expect(screen.getByTestId('metric-eligible').textContent).toContain(
      '已测 1/2 · 跳过 1 · 未检测 0',
    )
    expect(screen.getByTestId('metric-eligible').textContent).toContain('按已测节点评估')
  })

  it('历史结果叠加「本次新节点全跳过」：推荐卡不把占位 0 冒充当前结论', async () => {
    // 真实时序：老节点有历史判定，新导入的 node-new 在最近一次检查里整条跳过。
    // 那次运行 evaluated=1、eligible=0，但一个节点都没测到——这个 0 是占位，
    // 推荐卡必须与「没有可判定结果」同口径，而 AI 卡只报已测口径并披露跳过。
    const hk = nodeResult({ nodeId: 'node-hk' })
    const newSkipped = skippedResult('node-new')
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk', 'node-new'],
        results: { 'node-hk': hk, 'node-new': newSkipped },
        hasRun: true,
        nonCandidates: [makeCandidate('node-new', { eligible: false, total: 0, reasons: ['节点判定为「未知」'] })],
        recommendRunId: 'run-2',
        evaluated: 1,
        runs: [
          doneRun([newSkipped], { id: 'run-2', createdAt: '2026-11-07T06:00:00Z' }),
          doneRun([hk], { id: 'run-1' }),
        ],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 2 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await waitFor(() => expect(kpiValue('metric-ai-all')).toBe('1'))
    expect(screen.getByTestId('metric-ai-all').textContent).toContain('已测 AI 1/2 · 跳过 1')

    await screen.findAllByText('还没有推荐结果')
    expect(kpiValue('metric-eligible')).toBe('—')
    // run-2 确实在 /runs 里，只是它对当前节点一条可判定结果都没有——这与
    // 「/runs 成功但列表里没有该 runId」是两种原因，措辞必须分开（见下方用例）。
    expect(screen.getByTestId('metric-eligible').textContent).toContain('该次检查没有可判定节点')
    expect(screen.getByTestId('metric-eligible').textContent).not.toContain('完成检查后统计')
  })

  it('覆盖完整的成功检查仍保留既有完整口径（占比 / 通过当前推荐门槛）', async () => {
    const hk = nodeResult({ nodeId: 'node-hk' })
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk'],
        results: { 'node-hk': hk },
        hasRun: true,
        candidates: [makeCandidate('node-hk')],
        runs: [doneRun([hk])],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await waitFor(() =>
      expect(screen.getByTestId('metric-eligible').textContent).toContain('通过当前推荐门槛'),
    )
    expect(screen.getByTestId('metric-ai-all').textContent).toContain('100% 占比')
    expect(kpiValue('metric-ai-all')).toBe('1')
    expect(kpiValue('metric-eligible')).toBe('1')
  })

  /**
   * 推荐卡「无法独立证明」的三种情形：/runs 未返回、/runs 失败、引擎没回
   * report.runId（定位不到来源运行）。三者都等于「拿不到那次运行有没有非 error
   * 的当前节点测量」——此时全量跳过的 eligible=0 只是占位，必须与 unknown 同口径，
   * 而不是沿用「report 非空即有效」的 fail-open。
   */
  const allSkippedFixture = () => {
    const skipped = skippedResult('node-hk')
    return {
      skipped,
      routes: kpiRoutes({
        nodeIds: ['node-hk'],
        results: { 'node-hk': skipped },
        hasRun: true,
        nonCandidates: [makeCandidate('node-hk', { eligible: false, total: 0, reasons: ['节点判定为「未知」'] })],
        runs: [doneRun([skipped])],
      }),
    }
  }

  /**
   * 断言推荐卡停在「未知」口径：主数值「—」+ 与真实原因对应的说明。
   * · /runs 还没返回 →「运行历史尚未就绪」；/runs 失败 →「运行历史读取失败，无法核对来源运行」；
   * · /runs 成功但列表里没有该 runId →「未能匹配到本次推荐对应的运行记录」；
   * · 来源运行存在、但对当前节点一条可判定结果都没有 →「该次检查没有可判定节点」。
   * 四种原因都不许退化成「完成检查后统计」（那是「从未检查过」的说法）。
   */
  async function expectRecommendUnknown(
    note:
      | '未能匹配到本次推荐对应的运行记录'
      | '该次检查没有可判定节点'
      | '运行历史尚未就绪'
      | '运行历史读取失败，无法核对来源运行' = '未能匹配到本次推荐对应的运行记录',
  ): Promise<void> {
    // 脚注从加载态的「完成检查后统计」切成这个具体原因，就是推荐查询真实落定的信号。
    // 用它做等待条件：既不会用加载态的「—」侥幸通过，也不依赖空态文案——有候选的
    // 夹具里推荐列表非空，「还没有推荐结果」根本不会出现。
    await waitFor(() =>
      expect(screen.getByTestId('metric-eligible').textContent).toContain(note),
    )
    expect(kpiValue('metric-eligible')).toBe('—')
    expect(screen.getByTestId('metric-eligible').textContent).not.toContain('完成检查后统计')
    expect(screen.getByTestId('metric-eligible').textContent).not.toContain('通过当前推荐门槛')
  }

  it('全量跳过 + 运行历史还没返回：无法证明测量，推荐卡显示「—」', async () => {
    const { routes } = allSkippedFixture()
    const hang = () => new Promise<Response>(() => {})
    mockApi(
      [
        ...routes.filter((route) => route.path !== '/api/v1/runs'),
        { method: 'GET', path: '/api/v1/runs', respond: hang },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await expectRecommendUnknown('运行历史尚未就绪')
    // AI 卡同口径：一条可判定结果都没有 → 同样是「—」
    expect(kpiValue('metric-ai-all')).toBe('—')
  })

  it('全量跳过 + 运行历史接口失败：证书不明时同样显示「—」，不退化成 0', async () => {
    const { routes } = allSkippedFixture()
    mockApi(
      [
        ...routes.filter((route) => route.path !== '/api/v1/runs'),
        {
          method: 'GET',
          path: '/api/v1/runs',
          respond: () => apiError(500, 'INTERNAL', '运行历史读取失败'),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await expectRecommendUnknown('运行历史读取失败，无法核对来源运行')
  })

  it('全量跳过 + 引擎未回 runId：定位不到来源运行，显示「—」', async () => {
    const skipped = skippedResult('node-hk')
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk'],
        results: { 'node-hk': skipped },
        hasRun: true,
        nonCandidates: [makeCandidate('node-hk', { eligible: false, total: 0, reasons: ['节点判定为「未知」'] })],
        recommendRunId: null,
        runs: [doneRun([skipped])],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await expectRecommendUnknown()
  })

  it('/runs 请求成功但列表里没有该 runId：定位不到来源，措辞区别于「全跳过」', async () => {
    // 运行历史会被裁剪或被列表上限截断（frontend/src/api/runs.ts 的 listRuns 不带
    // 分页参数），来源运行可能已不在 /runs 返回里。此时无法独立核对那次运行有没有
    // 测到当前节点 → 与 pending/失败同口径出「—」，但措辞要点明「定位不到来源」，
    // 不能写成「该次检查没有可判定节点」（那是来源存在时的原因），更不能写成
    // 「完成检查后统计」（那是从未检查过）。
    const hk = nodeResult({ nodeId: 'node-hk' })
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk'],
        results: { 'node-hk': hk },
        hasRun: true,
        candidates: [makeCandidate('node-hk')],
        recommendRunId: 'run-9',
        runs: [doneRun([hk], { id: 'run-1' })],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 2 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await expectRecommendUnknown('未能匹配到本次推荐对应的运行记录')
    expect(screen.getByTestId('metric-eligible').textContent).not.toContain(
      '该次检查没有可判定节点',
    )
    // AI 卡数据源不同：hk 有真实 AI 判定 → 仍是真实值，不被推荐卡的定位失败带偏
    expect(kpiValue('metric-ai-all')).toBe('1')
  })

  it('推荐结论查询挂起 + 运行历史成功空：未决不冒称「从未检查」', async () => {
    // recommendations 还没返回时 data 是 undefined，`!hasRun` 同样成立——若先判
    // hasRun 就会写「完成检查后统计」，把「未决」说成「没检查过」。
    const hk = nodeResult({ nodeId: 'node-hk' })
    const routes = kpiRoutes({ nodeIds: ['node-hk'], results: { 'node-hk': hk }, runs: [] })
    const hang = () => new Promise<Response>(() => {})
    mockApi(
      [
        ...routes.filter((route) => route.path !== '/api/v1/recommendations'),
        { method: 'GET', path: '/api/v1/recommendations', respond: hang },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 0 } }),
    )
    installBridge()
    renderRoute('/overview')

    await waitFor(() =>
      expect(screen.getByTestId('metric-eligible').textContent).toContain('推荐结论尚未就绪'),
    )
    expect(kpiValue('metric-eligible')).toBe('—')
    expect(screen.getByTestId('metric-eligible').textContent).not.toContain('完成检查后统计')
    // AI 卡与推荐链路无关：节点三项 AI 全通 → 照常出 1
    await waitFor(() => expect(kpiValue('metric-ai-all')).toBe('1'))
  })

  it('推荐结论查询失败 + 运行历史成功空：失败不冒称「从未检查」', async () => {
    const hk = nodeResult({ nodeId: 'node-hk' })
    const routes = kpiRoutes({ nodeIds: ['node-hk'], results: { 'node-hk': hk }, runs: [] })
    mockApi(
      [
        ...routes.filter((route) => route.path !== '/api/v1/recommendations'),
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () => apiError(500, 'INTERNAL', '推荐结论读取失败'),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 0 } }),
    )
    installBridge()
    renderRoute('/overview')

    await waitFor(() =>
      expect(screen.getByTestId('metric-eligible').textContent).toContain(
        '推荐结论读取失败，无法核对',
      ),
    )
    expect(kpiValue('metric-eligible')).toBe('—')
    expect(screen.getByTestId('metric-eligible').textContent).not.toContain('完成检查后统计')
  })

  it('推荐查询 hasRun=false 但运行历史挂起：查询未就绪优先于「无历史」', async () => {
    // 引擎说「没有终态运行」、可 /runs 还没回来，两个信号可能冲突：此时不能挑对
    // 自己有利的那个当结论，必须按「运行历史尚未就绪」处理。
    const hk = nodeResult({ nodeId: 'node-hk' })
    const routes = kpiRoutes({
      nodeIds: ['node-hk'],
      results: { 'node-hk': hk },
      hasRun: false,
      runs: [],
    })
    const hang = () => new Promise<Response>(() => {})
    mockApi(
      [
        ...routes.filter((route) => route.path !== '/api/v1/runs'),
        { method: 'GET', path: '/api/v1/runs', respond: hang },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 0 } }),
    )
    installBridge()
    renderRoute('/overview')

    await waitFor(() =>
      expect(screen.getByTestId('metric-eligible').textContent).toContain('运行历史尚未就绪'),
    )
    expect(kpiValue('metric-eligible')).toBe('—')
    expect(screen.getByTestId('metric-eligible').textContent).not.toContain('完成检查后统计')
  })

  it('推荐查询 hasRun=false 且运行历史失败：错误优先于「无历史」', async () => {
    const hk = nodeResult({ nodeId: 'node-hk' })
    const routes = kpiRoutes({
      nodeIds: ['node-hk'],
      results: { 'node-hk': hk },
      hasRun: false,
      runs: [],
    })
    mockApi(
      [
        ...routes.filter((route) => route.path !== '/api/v1/runs'),
        {
          method: 'GET',
          path: '/api/v1/runs',
          respond: () => apiError(500, 'INTERNAL', '运行历史读取失败'),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 0 } }),
    )
    installBridge()
    renderRoute('/overview')

    await waitFor(() =>
      expect(screen.getByTestId('metric-eligible').textContent).toContain(
        '运行历史读取失败，无法核对来源运行',
      ),
    )
    expect(kpiValue('metric-eligible')).toBe('—')
    expect(screen.getByTestId('metric-eligible').textContent).not.toContain('完成检查后统计')
  })

  it('两个节点都有历史值但推荐运行只覆盖其中一个：不声称覆盖全量节点', async () => {
    // latest-results 是跨运行聚合（hk 来自旧运行、jp 来自另一次），而 eligible
    // 来自 run-2 单次运行——它只测了 hk。用聚合覆盖给这次运行的结论背书，会错误
    // 显示「通过当前推荐门槛」。推荐卡必须按来源运行的覆盖如实披露。
    const hk = nodeResult({ nodeId: 'node-hk' })
    const jp = nodeResult({ nodeId: 'node-jp' })
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk', 'node-jp'],
        results: { 'node-hk': hk, 'node-jp': jp },
        hasRun: true,
        candidates: [makeCandidate('node-hk')],
        recommendRunId: 'run-2',
        evaluated: 1,
        runs: [
          doneRun([hk], { id: 'run-2', createdAt: '2026-11-07T06:00:00Z' }),
          doneRun([hk, jp], { id: 'run-1' }),
        ],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 2 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    // AI 卡的口径是 latest-results：两个当前节点都有可判定结果 → 完整口径
    await waitFor(() => expect(kpiValue('metric-ai-all')).toBe('2'))
    expect(screen.getByTestId('metric-ai-all').textContent).toContain('100% 占比')

    // 推荐卡只报 run-2 的覆盖：已测 1 / 共 2，另 1 个未检测
    await waitFor(() => expect(kpiValue('metric-eligible')).toBe('1'))
    const eligibleText = screen.getByTestId('metric-eligible').textContent ?? ''
    expect(eligibleText).toContain('已测 1/2 · 跳过 0 · 未检测 1 · 按已测节点评估')
    expect(eligibleText).not.toContain('通过当前推荐门槛')
  })

  /** 当前节点「有效但不达标」的检查结果（blocked 不是节点级跳过，有可判定证据）。 */
  const notEligibleResult = (nodeId: string): RunNodeResult =>
    nodeResult({
      nodeId,
      status: 'blocked',
      google: { status: 'blocked', latencyMs: 240 },
      ai: {
        chatgpt: { status: 'blocked', latencyMs: 240 },
        claude: { status: 'blocked', latencyMs: 240 },
        gemini: { status: 'blocked', latencyMs: 240 },
      },
    })

  it('已删除节点曾达标 + 当前节点不达标：KPI 显示 0，不拿历史总 eligible 冒充当前计数', async () => {
    // 真实时序：run-1 当时跑过 node-a（有效但不达标）与 node-b（达标），之后 node-b
    // 被删除。引擎把完整 job 交给 Evaluate，report.eligible=1（含 node-b），而当前
    // 目录只有 node-a。旧实现直接展示 report.eligible + 「当前覆盖完整」＝ 声称
    // 「当前有 1 个节点达标」，而当前节点实际一个都不达标。
    const a = notEligibleResult('node-a')
    const b = nodeResult({ nodeId: 'node-b' })
    mockApi(
      kpiRoutes({
        nodeIds: ['node-a'],
        results: { 'node-a': a },
        hasRun: true,
        candidates: [makeCandidate('node-b')],
        nonCandidates: [makeCandidate('node-a', { eligible: false, total: 41 })],
        runs: [doneRun([a, b])],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await waitFor(() => expect(kpiValue('metric-eligible')).toBe('0'))

    const text = screen.getByTestId('metric-eligible').textContent ?? ''
    // 覆盖确实完整（run-1 覆盖了唯一的当前节点），但达标候选全在已删除节点上
    expect(text).toContain('已覆盖全部当前节点')
    expect(text).toContain('另有 1 个已删除节点曾达标')
    expect(text).not.toContain('通过当前推荐门槛')
  })

  it('当前候选与已删除候选混合：主数值只数当前节点，历史残留单独披露', async () => {
    const a = nodeResult({ nodeId: 'node-a' })
    const b = nodeResult({ nodeId: 'node-b' })
    const z = nodeResult({ nodeId: 'node-z' })
    mockApi(
      kpiRoutes({
        nodeIds: ['node-a', 'node-b'],
        results: { 'node-a': a, 'node-b': b },
        hasRun: true,
        candidates: [makeCandidate('node-a'), makeCandidate('node-z', { rank: 2 })],
        runs: [doneRun([a, b, z])],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await waitFor(() => expect(kpiValue('metric-eligible')).toBe('1'))

    const text = screen.getByTestId('metric-eligible').textContent ?? ''
    expect(text).toContain('已覆盖全部当前节点')
    expect(text).toContain('另有 1 个已删除节点曾达标')
    expect(text).not.toContain('通过当前推荐门槛')
  })
  it('冷启动 meta 未就绪：不得把「还不知道能力」说成能力不可用', async () => {
    // meta 未成功时 hasCapability 对任何能力都返回 false。若能力分支不先要求 meta
    // 就绪，冷启动会被误报成「当前引擎未启用推荐能力 / 检查能力不可用」——那是把
    // 尚未得知的状态当成已知结论，与「完成检查后统计」混报同样属于冒称。
    const hang = () => new Promise<Response>(() => {})
    mockApi([{ method: 'GET', path: '/api/v1/nodes/latest-results', respond: hang }], hang)
    installBridge()
    renderRoute('/overview')

    await waitFor(() => expect(screen.getByTestId('metric-eligible')).toBeTruthy())
    const aiText = screen.getByTestId('metric-ai-all').textContent ?? ''
    const eligibleText = screen.getByTestId('metric-eligible').textContent ?? ''
    expect(aiText).not.toContain('检查能力不可用')
    expect(eligibleText).not.toContain('当前引擎未启用推荐能力')
    // 主值仍然 fail-closed
    expect(kpiValue('metric-ai-all')).toBe('—')
    expect(kpiValue('metric-eligible')).toBe('—')
  })

  it('部分 AI 维度缺证（claude/gemini unknown）：不报占比，单列缺证维度', async () => {
    // 单节点只回了 chatgpt，claude/gemini 是 unknown。节点层面算「测过 AI」，但 AI
    // 服务维度并没有被完整覆盖——旧判据只比节点数，会判成 coverageComplete 并输出
    // 「0 个 · 0% 占比」，把「缺证」读成「测过且全部不可用」。
    const partial = nodeResult({
      nodeId: 'node-hk',
      ai: {
        chatgpt: { status: 'ok', latencyMs: 300 },
        claude: { status: 'unknown', latencyMs: 0 },
        gemini: { status: 'unknown', latencyMs: 0 },
      },
    })
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk'],
        results: { 'node-hk': partial },
        hasRun: true,
        candidates: [makeCandidate('node-hk')],
        runs: [doneRun([partial])],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    await waitFor(() => expect(kpiValue('metric-ai-all')).toBe('0'))
    const text = screen.getByTestId('metric-ai-all').textContent ?? ''
    // 缺证范围必须写出来，不能只报「已测 1/1」就当完整结论
    expect(text).toContain('已测 AI 1/1 · 缺证 Claude、Gemini')
    expect(text).not.toContain('占比')
    // 「AI 全可用」仍只计三项全 ok 的节点：claude/gemini 未判定 → 不算全可用
    expect(kpiValue('metric-ai-all')).toBe('0')
    // 推荐卡不受影响：那次运行确实测到了节点且过门槛
    await waitFor(() => expect(kpiValue('metric-eligible')).toBe('1'))
  })

  it('部分 AI 维度缺键（只回 chatgpt）：与 unknown 同样按缺证披露', async () => {
    // 引擎对没探测的维度可以直接不给键（ai 是 omitempty 的 map）：与 unknown 同义，
    // 都不能算「维度已覆盖」。
    const partial = nodeResult({
      nodeId: 'node-hk',
      ai: { chatgpt: { status: 'ok', latencyMs: 300 } },
    })
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk'],
        results: { 'node-hk': partial },
        hasRun: true,
        candidates: [makeCandidate('node-hk')],
        runs: [doneRun([partial])],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    await waitFor(() => expect(kpiValue('metric-ai-all')).toBe('0'))
    const text = screen.getByTestId('metric-ai-all').textContent ?? ''
    expect(text).toContain('缺证 Claude、Gemini')
    expect(text).not.toContain('占比')
  })

  it('节点目录查询挂起：两卡主值 fail-closed，并说明目录尚未就绪', async () => {
    const hk = nodeResult({ nodeId: 'node-hk' })
    const routes = kpiRoutes({
      nodeIds: ['node-hk'],
      results: { 'node-hk': hk },
      hasRun: true,
      candidates: [makeCandidate('node-hk')],
      runs: [doneRun([hk])],
    })
    const hang = () => new Promise<Response>(() => {})
    mockApi(
      [
        ...routes.filter((route) => route.path !== '/api/v1/nodes'),
        { method: 'GET', path: '/api/v1/nodes', respond: hang },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    // 目录在途 = 拿不到「当前节点范围」：宁可「—」也不报数
    await waitFor(() =>
      expect(screen.getByTestId('metric-ai-all').textContent).toContain('节点目录尚未就绪'),
    )
    expect(kpiValue('metric-ai-all')).toBe('—')
    // 加载 ≠ 没检查过：不许退化成「完成检查后统计」
    expect(screen.getByTestId('metric-ai-all').textContent).not.toContain('完成检查后统计')

    await waitFor(() =>
      expect(screen.getByTestId('metric-eligible').textContent).toContain('节点目录尚未就绪'),
    )
    expect(kpiValue('metric-eligible')).toBe('—')
    // 延迟卡的占位脚注同样按查询状态说话：目录不明时不能写「完成检查后统计」
    expect(screen.getByTestId('metric-latency').textContent).toContain('节点目录尚未就绪')
    // 目录不明 ≠ 该次检查没有可判定节点，不能借后者的文案糊过去
    expect(screen.getByTestId('metric-eligible').textContent).not.toContain(
      '该次检查没有可判定节点',
    )
  })

  it('节点目录读取失败：两卡主值 fail-closed，并说明目录不可用', async () => {
    const hk = nodeResult({ nodeId: 'node-hk' })
    const routes = kpiRoutes({
      nodeIds: ['node-hk'],
      results: { 'node-hk': hk },
      hasRun: true,
      candidates: [makeCandidate('node-hk')],
      runs: [doneRun([hk])],
    })
    mockApi(
      [
        ...routes.filter((route) => route.path !== '/api/v1/nodes'),
        {
          method: 'GET',
          path: '/api/v1/nodes',
          respond: () => apiError(500, 'INTERNAL', '节点目录读取失败'),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    await waitFor(() =>
      expect(screen.getByTestId('metric-ai-all').textContent).toContain(
        '节点目录读取失败，暂无法统计',
      ),
    )
    expect(kpiValue('metric-ai-all')).toBe('—')
    expect(screen.getByTestId('metric-ai-all').textContent).not.toContain('完成检查后统计')

    await waitFor(() =>
      expect(screen.getByTestId('metric-eligible').textContent).toContain(
        '节点目录读取失败，暂无法统计',
      ),
    )
    expect(kpiValue('metric-eligible')).toBe('—')
    expect(screen.getByTestId('metric-latency').textContent).toContain('节点目录读取失败，暂无法统计')
  })

  it('检查能力关闭：KPI 说清能力不可用，不冒充「完成检查后统计」', async () => {
    // checks 能力关闭时 allNodesQuery/latestQuery/runsQuery 全部被禁用，isPending
    // 恒为真——只看 isPending 会把它当成「目录还没来」，所以必须能力先判。
    mockApi(
      kpiRoutes({ nodeIds: ['node-hk'] }),
      m4Meta({ capabilities: { ...M4_CAPABILITIES, checks: false } }),
    )
    installBridge()
    renderRoute('/overview')

    await waitFor(() =>
      expect(screen.getByTestId('metric-ai-all').textContent).toContain(
        '检查能力不可用，无法统计',
      ),
    )
    expect(kpiValue('metric-ai-all')).toBe('—')
    expect(screen.getByTestId('metric-ai-all').textContent).not.toContain('完成检查后统计')

    await waitFor(() =>
      expect(screen.getByTestId('metric-eligible').textContent).toContain(
        '检查能力不可用，无法核对运行历史',
      ),
    )
    expect(kpiValue('metric-eligible')).toBe('—')
    expect(screen.getByTestId('metric-eligible').textContent).not.toContain('完成检查后统计')
  })

  it('推荐能力关闭：推荐卡说明能力不可用，AI 卡照常出数', async () => {
    const hk = nodeResult({ nodeId: 'node-hk' })
    mockApi(
      kpiRoutes({
        nodeIds: ['node-hk'],
        results: { 'node-hk': hk },
        hasRun: true,
        candidates: [makeCandidate('node-hk')],
        runs: [doneRun([hk])],
      }),
      m4Meta({ capabilities: { ...M4_CAPABILITIES, recommendations: false } }),
    )
    installBridge()
    renderRoute('/overview')

    // AI 卡的数据源与推荐能力无关：目录与检查能力都在，照常出完整口径
    await waitFor(() => expect(kpiValue('metric-ai-all')).toBe('1'))
    expect(screen.getByTestId('metric-ai-all').textContent).toContain('100% 占比')

    await waitFor(() =>
      expect(screen.getByTestId('metric-eligible').textContent).toContain(
        '当前引擎未启用推荐能力',
      ),
    )
    expect(kpiValue('metric-eligible')).toBe('—')
    expect(screen.getByTestId('metric-eligible').textContent).not.toContain('完成检查后统计')
  })
})

describe('OverviewPage 均延涨跌基准（Qoder v4 第6项）', () => {
  const result = (nodeId: string, latencyMs: number): RunNodeResult => ({
    nodeId,
    nodeName: nodeId === 'node-hk' ? '香港-01' : '美国-03',
    protocol: 'ss',
    status: 'ok',
    google: { status: 'ok', latencyMs },
    durationMs: 1000,
  })

  const run = (overrides: Partial<RunJob>): RunJob => ({
    id: 'run-x',
    status: 'done',
    createdAt: '2026-11-07T05:00:00Z',
    startedAt: '2026-11-07T05:00:00Z',
    finishedAt: '2026-11-07T05:00:10Z',
    total: 1,
    completed: 1,
    results: [],
    speedTest: false,
    trigger: 'manual',
    scope: { kind: 'manual', nodeIds: ['node-hk'] },
    ...overrides,
  })

  const routesWith = (
    runs: RunJob[],
    latest: Record<string, RunNodeResult> = LATEST,
    nodeIds: string[] = ['node-hk'],
  ) => [
    { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
    {
      method: 'GET',
      path: '/api/v1/nodes',
      respond: () =>
        json({ items: nodeIds.map((id) => makeNode({ id })), total: nodeIds.length, matched: nodeIds.length }),
    },
    { method: 'GET', path: '/api/v1/nodes/latest-results', respond: () => json({ generatedAt: '2026-11-07T05:00:00Z', results: latest }) },
    {
      method: 'GET',
      path: '/api/v1/recommendations',
      respond: () => json({ hasRun: false, report: { generatedAt: '', thresholds: {}, evaluated: 0, eligible: 0, candidates: [], nonCandidates: [], explain: [] } }),
    },
    { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: runs, total: runs.length }) },
  ]

  it('全部样本来自同一次 done 运行且存在同范围更早记录时，标明比较对象', async () => {
    const current = run({ id: 'run-2', createdAt: '2026-11-07T06:00:00Z', finishedAt: '2026-11-07T06:00:10Z', results: [result('node-hk', 120)] })
    const previous = run({ id: 'run-1', createdAt: '2026-11-07T05:00:00Z', finishedAt: '2026-11-07T05:00:10Z', results: [result('node-hk', 160)] })
    mockApi(routesWith([current, previous]), m4Meta())
    installBridge()
    renderRoute('/overview')

    await waitFor(() =>
      // 目录查询在途时脚注是「节点目录尚未就绪」，不再等于「完成检查后统计」；
      // 等待条件改成真正的落定信号（有样本才会出现 P95），否则会在加载窗口里
      // 提前通过并读到「—」。
      expect(screen.getByTestId('metric-latency').textContent).toContain('P95'),
    )
    const text = screen.getByTestId('metric-latency').textContent ?? ''
    expect(text).toContain('↓ 40 ms')
    expect(text).toContain('同范围 1 个节点')
  })

  it('来源运行已中止时不比较，并说明中止原因', async () => {
    const current = run({ id: 'run-2', status: 'canceled', createdAt: '2026-11-07T06:00:00Z', results: [result('node-hk', 120)] })
    const previous = run({ id: 'run-1', createdAt: '2026-11-07T05:00:00Z', results: [result('node-hk', 160)] })
    mockApi(routesWith([current, previous]), m4Meta())
    installBridge()
    renderRoute('/overview')

    await waitFor(() =>
      // 目录查询在途时脚注是「节点目录尚未就绪」，不再等于「完成检查后统计」；
      // 等待条件改成真正的落定信号（有样本才会出现 P95），否则会在加载窗口里
      // 提前通过并读到「—」。
      expect(screen.getByTestId('metric-latency').textContent).toContain('P95'),
    )
    const text = screen.getByTestId('metric-latency').textContent ?? ''
    expect(text).not.toContain('↓')
    expect(text).not.toContain('↑')
    expect(text).toContain('最近一次检查已中止')
  })

  it('当前均值跨多次运行时不做错误比较', async () => {
    const latest = { ...LATEST, 'node-us': result('node-us', 200) }
    const current = run({ id: 'run-2', createdAt: '2026-11-07T06:00:00Z', results: [result('node-hk', 120)] })
    const previous = run({ id: 'run-1', createdAt: '2026-11-07T05:00:00Z', results: [result('node-hk', 160), result('node-us', 200)] })
    mockApi(routesWith([current, previous], latest, ['node-hk', 'node-us']), m4Meta())
    installBridge()
    renderRoute('/overview')

    await waitFor(() =>
      // 目录查询在途时脚注是「节点目录尚未就绪」，不再等于「完成检查后统计」；
      // 等待条件改成真正的落定信号（有样本才会出现 P95），否则会在加载窗口里
      // 提前通过并读到「—」。
      expect(screen.getByTestId('metric-latency').textContent).toContain('P95'),
    )
    const text = screen.getByTestId('metric-latency').textContent ?? ''
    expect(text).not.toContain('↓')
    expect(text).not.toContain('↑')
    expect(text).toContain('当前均值来自多次运行')
  })
})

describe('首检引导关闭后入口条稳定可见（Task 7 attempt 3 · 真实窗口链回归）', () => {
  /**
   * 复刻独立验收的真实窗口链（a7-window-chain stage-0）：
   * 默认 userData 首启 → 引导自动弹出 → 真实点击「关闭首检引导」→
   * 概览入口条（稍后再说）必须在 8 秒内出现且可点。此前真实链在这里超时。
   */
  function guideClosedRoutes() {
    return [
      { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
      { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [makeNode({ id: 'node-hk' })], total: 1, matched: 1 }) },
      { method: 'GET', path: '/api/v1/nodes/latest-results', respond: () => json({ generatedAt: '2026-11-07T05:00:00Z', results: {} }) },
      { method: 'GET', path: '/api/v1/recommendations', respond: () => json({ hasRun: false, report: { generatedAt: '', thresholds: {}, evaluated: 0, eligible: 0, candidates: [], nonCandidates: [], explain: [] } }) },
      { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
    ]
  }

  it('首次启动自动弹出引导，点击「关闭首检引导」后入口条出现且「稍后再说」可点', async () => {
    clearGuideState() // 默认 userData：无引导记录 → unfinished，唯一自动弹出态
    mockApi(guideClosedRoutes(), m4Meta({ counts: { subscriptions: 1, nodes: 3, runs: 0 } }))
    installBridge()
    renderRoute('/overview')

    const guide = await screen.findByTestId('first-run-guide')
    fireEvent.click(within(guide).getByRole('button', { name: '关闭首检引导' }))
    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())

    const entry = await screen.findByTestId('first-run-entry-bar', {}, { timeout: 8000 })
    expect(within(entry).getByRole('button', { name: '稍后再说' })).toBeTruthy()
    // skipped 语义：关闭遮罩写「已跳过」，不是「不再提示」
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBe('skipped')
  })

  it('Esc 键盘关闭引导后入口条同样出现（键盘关闭语义保持）', async () => {
    clearGuideState()
    mockApi(guideClosedRoutes(), m4Meta({ counts: { subscriptions: 1, nodes: 3, runs: 0 } }))
    installBridge()
    renderRoute('/overview')

    await screen.findByTestId('first-run-guide')
    fireEvent.keyDown(window, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())

    const entry = await screen.findByTestId('first-run-entry-bar', {}, { timeout: 8000 })
    expect(within(entry).getByRole('button', { name: '稍后再说' })).toBeTruthy()
  })

  it('meta 首发失败时自动快速重试，恢复后入口条出现（真实窗口链 8 秒窗口回归）', async () => {
    /**
     * 复现真实验收失败：启动窗口内 /api/v1/meta 首发 503（引擎就绪晚/负载抖动），
     * metaQuery 此前 retry:0、下一次轮询要等 15 秒——入口条依赖 counts.runs，
     * 在验收的 8 秒窗口内一直缺失。本用例要求 meta 失败后在秒级内重试并恢复。
     */
    clearGuideState()
    let metaCalls = 0
    mockApi(guideClosedRoutes(), () => {
      metaCalls += 1
      if (metaCalls === 1) {
        return json({ error: { code: 'ENGINE_UNAVAILABLE', message: '引擎未就绪' } }, 503)
      }
      return json(m4Meta({ counts: { subscriptions: 1, nodes: 3, runs: 0 } }))
    })
    installBridge()
    renderRoute('/overview')

    const guide = await screen.findByTestId('first-run-guide')
    fireEvent.click(within(guide).getByRole('button', { name: '关闭首检引导' }))
    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())

    // 重试成功后入口条必须出现——远小于 15 秒的轮询间隔
    const entry = await screen.findByTestId('first-run-entry-bar', {}, { timeout: 4000 })
    expect(within(entry).getByRole('button', { name: '稍后再说' })).toBeTruthy()
    expect(metaCalls).toBeGreaterThanOrEqual(2)
  })
})

describe('加载/空/错误态区分与页面文案（Task 8）', () => {
  it('PageHeader 在有操作按钮时仍显示 description', async () => {
    mockApi(routes(), m4Meta())
    installBridge()
    renderRoute('/overview')

    // description 与「刷新数据」按钮同时可见（此前有 actions 时 description 被吞掉）
    expect(
      await screen.findByText(
        '打开应用先看全局：节点规模、AI 可用性、延迟与推荐结论。所有数字都来自本机真实数据。',
      ),
    ).toBeTruthy()
    expect(screen.getByRole('button', { name: '刷新数据' })).toBeTruthy()
  })

  it('冷启动查询挂起时显示加载态，三个卡片都不显示假空态', async () => {
    const hang = () => new Promise<Response>(() => {})
    mockApi(
      [
        { method: 'GET', path: '/api/v1/nodes/latest-results', respond: hang },
        { method: 'GET', path: '/api/v1/nodes', respond: hang },
        { method: 'GET', path: '/api/v1/recommendations', respond: hang },
        { method: 'GET', path: '/api/v1/runs', respond: hang },
      ],
      m4Meta(),
    )
    installBridge()
    renderRoute('/overview')

    await waitFor(() => {
      expect(screen.getByTestId('matrix-loading')).toBeTruthy()
      expect(screen.getByTestId('top3-loading')).toBeTruthy()
      expect(screen.getByTestId('recent-runs-loading')).toBeTruthy()
    })
    expect(screen.queryByText('还没有检查结果')).toBeNull()
    expect(screen.queryByText('还没有推荐结果')).toBeNull()
    expect(screen.queryByText('还没有检查记录')).toBeNull()
  })

  it('查询失败时显示错误态而不是空态', async () => {
    mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/nodes/latest-results',
          respond: () => apiError(500, 'INTERNAL', '引擎内部错误'),
        },
        { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [], total: 0, matched: 0 }) },
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () =>
            json({
              hasRun: false,
              report: {
                generatedAt: '2026-11-07T05:00:00Z',
                thresholds: {},
                evaluated: 0,
                eligible: 0,
                candidates: [],
                nonCandidates: [],
                explain: [],
              },
            }),
        },
        { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
      ],
      m4Meta(),
    )
    installBridge()
    renderRoute('/overview')

    const errorNote = await screen.findByTestId('matrix-error')
    expect(errorNote.textContent).toContain('引擎内部错误')
    expect(screen.queryByText('还没有检查结果')).toBeNull()
  })

  it('能力边界文案不再声称评分推荐与配置导出未接入', async () => {
    mockApi(routes(), m4Meta())
    installBridge()
    renderRoute('/overview')

    await screen.findByText('203.0.113.7 · SS')
    expect(document.body.textContent).not.toContain('将在后续阶段接入')
  })

  it('真实冷启动 meta 挂起时三卡显示加载态，不显示假空态（引擎门禁）', async () => {
    // meta 一直未成功（冷启动窗口）：此时数据查询被能力门禁禁用，
    // 三卡必须停留在加载态，绝不能落进「还没有检查结果/推荐结果/检查记录」假空态。
    const hang = () => new Promise<Response>(() => {})
    mockApi(
      [
        { method: 'GET', path: '/api/v1/nodes/latest-results', respond: hang },
        { method: 'GET', path: '/api/v1/nodes', respond: hang },
        { method: 'GET', path: '/api/v1/recommendations', respond: hang },
        { method: 'GET', path: '/api/v1/runs', respond: hang },
      ],
      hang,
    )
    installBridge()
    renderRoute('/overview')

    await waitFor(() => {
      expect(screen.getByTestId('matrix-loading')).toBeTruthy()
      expect(screen.getByTestId('top3-loading')).toBeTruthy()
      expect(screen.getByTestId('recent-runs-loading')).toBeTruthy()
    })
    expect(screen.queryByText('还没有检查结果')).toBeNull()
    expect(screen.queryByText('还没有推荐结果')).toBeNull()
    expect(screen.queryByText('还没有检查记录')).toBeNull()
  })

  it('真实冷启动 meta 失败（503）时三卡同样保持加载态，不把失败当空', async () => {
    const hang = () => new Promise<Response>(() => {})
    mockApi(
      [
        { method: 'GET', path: '/api/v1/nodes/latest-results', respond: hang },
        { method: 'GET', path: '/api/v1/nodes', respond: hang },
        { method: 'GET', path: '/api/v1/recommendations', respond: hang },
        { method: 'GET', path: '/api/v1/runs', respond: hang },
      ],
      () => json({ error: { code: 'ENGINE_UNAVAILABLE', message: '引擎未就绪' } }, 503),
    )
    installBridge()
    renderRoute('/overview')

    await waitFor(() => {
      expect(screen.getByTestId('matrix-loading')).toBeTruthy()
      expect(screen.getByTestId('top3-loading')).toBeTruthy()
      expect(screen.getByTestId('recent-runs-loading')).toBeTruthy()
    })
    expect(screen.queryByText('还没有检查结果')).toBeNull()
    expect(screen.queryByText('还没有推荐结果')).toBeNull()
    expect(screen.queryByText('还没有检查记录')).toBeNull()
  })

  it('recommendations 失败时 Top3 显示错误原因与下一步，而不是空态', async () => {
    mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () => apiError(503, 'CHECKS_BUSY', '评分服务繁忙'),
        },
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
        { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [], total: 0, matched: 0 }) },
        { method: 'GET', path: '/api/v1/nodes/latest-results', respond: () => json({ generatedAt: '2026-11-07T05:00:00Z', results: {} }) },
        { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
      ],
      m4Meta(),
    )
    installBridge()
    renderRoute('/overview')

    const errorNote = await screen.findByTestId('top3-error')
    expect(errorNote.textContent).toContain('评分服务繁忙')
    expect(errorNote.textContent).toContain('刷新数据')
    expect(screen.queryByText('还没有推荐结果')).toBeNull()
  })

  it('runs 失败时最近运行记录显示错误原因与下一步，而不是空态', async () => {
    mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/runs',
          respond: () => apiError(500, 'INTERNAL', '运行历史读取失败'),
        },
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
        { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [], total: 0, matched: 0 }) },
        { method: 'GET', path: '/api/v1/nodes/latest-results', respond: () => json({ generatedAt: '2026-11-07T05:00:00Z', results: {} }) },
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () =>
            json({
              hasRun: false,
              report: {
                generatedAt: '2026-11-07T05:00:00Z',
                thresholds: {},
                evaluated: 0,
                eligible: 0,
                candidates: [],
                nonCandidates: [],
                explain: [],
              },
            }),
        },
      ],
      m4Meta(),
    )
    installBridge()
    renderRoute('/overview')

    const errorNote = await screen.findByTestId('recent-runs-error')
    expect(errorNote.textContent).toContain('运行历史读取失败')
    expect(errorNote.textContent).toContain('刷新数据')
    expect(screen.queryByText('还没有检查记录')).toBeNull()
  })
})

/**
 * 概览页配置修订失效提示（订阅兼容补缺 4）：latest-results 的 configStale
 * 非空时给出如实的失效说明与出口；数字卡照常来自历史快照（不改写历史、
 * 不把过期当故障）；无失效或历史缺字段时不渲染、无空占位。
 */
describe('概览页配置修订失效提示（configStale）', () => {
  function staleRoutes(configStale: Record<string, unknown>) {
    return [
      { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
      { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [makeNode({ id: 'node-hk' })], total: 1, matched: 1 }) },
      {
        method: 'GET',
        path: '/api/v1/nodes/latest-results',
        respond: () =>
          json({
            generatedAt: '2026-11-07T05:30:00Z',
            results: LATEST,
            ...(Object.keys(configStale).length > 0 ? { configStale } : {}),
          }),
      },
      {
        method: 'GET',
        path: '/api/v1/recommendations',
        respond: () =>
          json({
            hasRun: true,
            // 保持引擎契约：eligible === candidates.length（旧夹具 evaluated 1 /
            // eligible 1 却给空 candidates，等于让测试替一个不存在的响应背书）。
            report: { generatedAt: '2026-11-07T05:00:00Z', thresholds: {}, evaluated: 1, eligible: 1, candidates: [makeCandidate('node-hk')], nonCandidates: [], explain: [] },
          }),
      },
      { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
    ]
  }

  it('存在失效结果时显示横幅：历史快照不改写、过期不是节点故障，并给出口', async () => {
    mockApi(
      staleRoutes({
        'node-hk': { changedAt: '2026-11-07T05:20:00Z', message: '节点参数已更新，需重新体检' },
      }),
      m4Meta(),
    )
    installBridge()
    renderRoute('/')

    const banner = await screen.findByTestId('overview-stale-banner')
    expect(banner.textContent).toContain('1 个节点的检查结果基于旧参数')
    expect(banner.textContent).toContain('不会被改写')
    expect(banner.textContent).toContain('不代表节点故障')
    expect(screen.getByRole('button', { name: '去节点管理重新体检' })).toBeTruthy()
  })

  it('无失效或历史缺字段时不渲染横幅，页面无空占位', async () => {
    mockApi(staleRoutes({}), m4Meta())
    installBridge()
    renderRoute('/')

    expect(await screen.findByTestId('metric-nodes')).toBeTruthy()
    expect(screen.queryByTestId('overview-stale-banner')).toBeNull()
  })
})

// ── Task 13R：Antigravity UI 2/5 设计层不变式（源码级，同 startup-posture 先例）──

describe('Task 13R：概览与节点管理设计层不变式', () => {
  const css = readFileSync(
    resolve(process.cwd(), 'frontend/src/styles/global.css'),
    'utf8',
  )
  // 本批覆盖块的边界：从 Task 13R 分节注释到文件末尾。作用域纪律与字号基线
  // 都应只在这段内成立，因此所有断言都只针对这段文本。
  const blockStart = css.indexOf('Antigravity UI 2/5（Task 13R）')
  const block = blockStart >= 0 ? css.slice(blockStart) : ''

  it('补齐 --color-border / --color-surface-muted 主题感知令牌（深色不再回退浅灰 #d4d4d8）', () => {
    // 页面作用域内补齐，映射到既有的主题感知角色令牌，不新增全局令牌。
    expect(block).toMatch(/\.app-page--t13-text\s*\{[^}]*--color-border:\s*var\(--color-border-strong\)/)
    expect(block).toMatch(/\.app-page--t13-text\s*\{[^}]*--color-surface-muted:/)
    // 生成基线确实没有这两个令牌（缺口是真实存在的，不是臆造）。
    const tokens = readFileSync(
      resolve(process.cwd(), 'packages/ui/src/styles/tokens.css'),
      'utf8',
    )
    expect(tokens).not.toMatch(/--color-border:/)
    expect(tokens).not.toMatch(/--color-surface-muted:/)
  })

  it('概览页 8pt 栅格与 0.5pt 分割线基线', () => {
    expect(block).toMatch(/\.app-page--t13-text\s*\{[^}]*gap:\s*16px/)
    expect(block).toMatch(
      /\.app-page--t13-text \.app-top3 li\s*\{[^}]*border-bottom:\s*0\.5px solid var\(--color-border-hairline\)/,
    )
    expect(block).toMatch(/\.app-page--t13-text \.app-dist\s*\{[^}]*gap:\s*8px/)
    expect(block).toMatch(/\.app-page--t13-text \.app-avail-row\s*\{[^}]*padding:\s*8px 0/)
  })

  it('节点管理分割线/栅格/胶囊基线', () => {
    expect(block).toMatch(/\.app-page--t13-text \.app-batchbar\s*\{[^}]*padding:\s*12px 16px/)
    expect(block).toMatch(
      /\.app-page--t13-text \.app-batchbar\s*\{[^}]*border:\s*0\.5px solid var\(--color-border\)/,
    )
    expect(block).toMatch(
      /\.app-page--t13-text \.app-table\s*\{[^}]*border:\s*0\.5px solid var\(--color-border-hairline\)/,
    )
    expect(block).toMatch(
      /\.app-page--t13-text \.app-table__head,\s*\n\.app-page--t13-text \.app-table__row\s*\{[^}]*border-bottom:\s*0\.5px solid var\(--color-border-hairline\)/,
    )
    expect(block).toMatch(
      /\.app-page--t13-text \.app-table__group-head\s*\{[^}]*border-top:\s*0\.5px solid var\(--color-border-hairline\)/,
    )
    expect(block).toMatch(/\.app-page--t13-text \.app-search\s*\{[^}]*gap:\s*8px/)
    expect(block).toMatch(/\.app-page--t13-text \.app-table__empty\s*\{[^}]*padding:\s*12px/)
  })

  // 验收澄清（2026-11-11）：UI 基线「字体不小于 11pt」≈ 14.67 CSS px（96dpi），
  // 不是 11px。Task 12 把 --text-micro 抬到 11px 并报告「11pt 达成」是单位
  // 换算错误——全局文本阶梯（micro/caption/body-sm/body/card-title）实测均
  // 低于 11pt，属已核实偏差；全局令牌抬升波及全部页面（避免无关全局重构），
  // 登记为全局字号批次待办。本批按任务范围给概览与节点管理做**页面作用域**
  // 覆盖（根类 .app-page--t13-text），页面内文本 ≥15px（≥11pt）。
  it('11pt 文本基线：两页页面作用域内文本 ≥15px（≥11pt）', () => {
    expect(block).toMatch(/\.app-page--t13-text\s*\{[^}]*font-size:\s*15px/)
    // 页面专属类（app-*）与 ui 组件类同处一个 :is() 列表，整体 15px。
    expect(block).toMatch(/:is\([^)]*\.app-muted,/)
    expect(block).toMatch(/:is\([^)]*\.app-tag,/)
    expect(block).toMatch(/:is\([^)]*\.app-table__sort-arrow,/)
    expect(block).toMatch(/:is\([^)]*\.app-toast,/)
    expect(block).toMatch(/:is\([^)]*\.app-guide__steps,/)
    expect(block).toMatch(/:is\([^)]*\.ui-card__title,/)
    expect(block).toMatch(/:is\([^)]*\.ui-metric__label,/)
    expect(block).toMatch(/:is\([^)]*\.ui-button,/)
    expect(block).toMatch(/:is\([^)]*\.ui-status,/)
    // :is() 之后紧跟的声明块必须是 15px（否则列表形同虚设）。
    expect(block).toMatch(/\.ui-engine-pill__version\s*\)\s*\{\s*font-size:\s*15px;/)
    // 排序箭头不得再退回 --text-micro（11px = 8.25pt，低于 11pt 基线）。
    expect(block).not.toMatch(/\.app-table__sort-arrow\s*\{\s*font-size:\s*var\(--text-micro\)/)
  })

  it('作用域纪律：本批没有对共享类的全局覆盖（不扩大无关改动）', () => {
    // 覆盖块内每一条选择器都必须包含 .app-page--t13-text 作用域，否则会外溢到
    // 检查记录/导出/推荐/设置等非本批页面（这些页面复用 .app-table/.app-tag 等类）。
    const ruleSelectors = [...block.matchAll(/(?:^|\n)\s*([^{}\n][^{}]*?)\{/g)]
      .map((m) => (m[1] ?? '').replace(/\/\*[\s\S]*?\*\//g, '').trim())
      .filter((sel) => sel.length > 0)
    expect(ruleSelectors.length).toBeGreaterThan(9)
    for (const sel of ruleSelectors) {
      expect(
        sel.includes('.app-page--t13-text'),
        `越界选择器（未挂页面作用域）：${sel}`,
      ).toBe(true)
    }
  })

  it('两页根元素挂载 11pt 作用域类（源码级）', () => {
    const overview = readFileSync(
      resolve(process.cwd(), 'frontend/src/pages/OverviewPage.tsx'),
      'utf8',
    )
    const nodes = readFileSync(
      resolve(process.cwd(), 'frontend/src/pages/NodesPage.tsx'),
      'utf8',
    )
    expect(overview).toContain('app-page app-page--t13-text')
    expect(nodes).toContain('app-page app-page--t13-text')
  })

  // P2：层级不再靠「整页一律 15px」冒充，而是按语义角色分三级。
  it('字号按语义分三级：页面标题 17px / 功能文本 15px / 辅助说明 13px', () => {
    // ① 页面标题（标题栏里的 display 文本）回到 --text-section=17px，与正文拉开层级。
    expect(css).toMatch(/\.app-titlebar__title\s*\{\s*font-size:\s*var\(--text-section\)/)

    /** 取出块内所有「:is(...) { font-size: Npx }」里的角色清单。 */
    const rolesOf = (size: number): string =>
      [...block.matchAll(/:is\(([\s\S]*?)\)\s*\{\s*font-size:\s*(\d+)px/g)]
        .filter((match) => match[2] === String(size))
        .map((match) => match[1] ?? '')
        .join('\n')

    // ② 功能文本必须仍是 15px：表单标签、状态、交互按钮、表头、关键表格数据。
    for (const cls of [
      '.app-form-label',
      '.app-table__head',
      '.app-table__row',
      '.app-table__sort',
      '.app-tag',
      '.app-node-endpoint',
      '.app-filter-count',
      '.ui-button',
      '.ui-status',
    ]) {
      expect(rolesOf(15), `${cls} 应保持 15px`).toContain(cls)
    }

    // ③ 只有逐项列出的解释性文字才允许 13px，且不得同时留在 15px 列表里。
    for (const cls of [
      '.ui-page-header__description',
      '.ui-card__subtitle',
      '.app-inline-note',
      '.ui-inline-note',
      '.app-dev-note',
      '.ui-empty__hint',
      '.app-table__loading',
    ]) {
      expect(rolesOf(13), `${cls} 应在辅助说明 13px 档`).toContain(cls)
      expect(rolesOf(15), `${cls} 不得留在 15px 角色清单里`).not.toContain(cls)
    }
  })
})

describe('OverviewPage 窄范围修复：查询三态分离与服务矩阵口径', () => {
  function kpiValue(testId: string): string {
    const value = screen.getByTestId(testId).querySelector('.ui-metric__value')
    if (!value) return '<no-value>'
    const unit = value.querySelector('.ui-metric__unit')?.textContent ?? ''
    return (value.textContent ?? '').replace(unit, '').trim()
  }

  function makeResult(overrides: Partial<RunNodeResult> & { nodeId: string }): RunNodeResult {
    return {
      nodeName: '香港-01',
      protocol: 'ss',
      status: 'ok',
      google: { status: 'ok', latencyMs: 120 },
      ai: {
        chatgpt: { status: 'ok', latencyMs: 300 },
        claude: { status: 'ok', latencyMs: 280 },
        gemini: { status: 'ok', latencyMs: 260 },
      },
      durationMs: 1000,
      ...overrides,
    }
  }

  function makeRun(results: RunNodeResult[], overrides: Partial<RunJob> = {}): RunJob {
    return {
      id: 'run-1',
      status: 'done',
      createdAt: new Date().toISOString(),
      startedAt: new Date().toISOString(),
      finishedAt: new Date().toISOString(),
      total: results.length,
      completed: results.length,
      results,
      speedTest: false,
      trigger: 'manual',
      scope: { kind: 'manual', nodeIds: results.map((r) => r.nodeId) },
      ...overrides,
    } as RunJob
  }

  it('1. pending 状态：latest-results、runs、节点目录挂起时不显示空态或假结论', async () => {
    const hang = () => new Promise<Response>(() => {})
    mockApi(
      [
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
        { method: 'GET', path: '/api/v1/nodes', respond: hang },
        { method: 'GET', path: '/api/v1/nodes/latest-results', respond: hang },
        { method: 'GET', path: '/api/v1/runs', respond: hang },
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () =>
            json({ hasRun: false, report: { generatedAt: '', thresholds: {}, evaluated: 0, eligible: 0, candidates: [], nonCandidates: [], explain: [] } }),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    await waitFor(() => {
      expect(screen.getByTestId('matrix-loading')).toBeTruthy()
      expect(screen.getByTestId('trend-loading')).toBeTruthy()
      expect(screen.getByTestId('region-loading')).toBeTruthy()
      expect(screen.getByTestId('recent-runs-loading')).toBeTruthy()
      expect(screen.getByTestId('metric-nodes').textContent).toContain('节点目录尚未就绪')
    })

    expect(screen.queryByText('还没有检查结果')).toBeNull()
    expect(screen.queryByText('还没有检查记录')).toBeNull()
    expect(screen.queryByText('「—」还没有可归属地区的检查结果。')).toBeNull()
    expect(screen.queryByText('离岸骨干链路接入率需先完成检查')).toBeNull()

    expect(kpiValue('metric-ai-all')).toBe('—')
    expect(kpiValue('metric-latency')).toBe('—')
    expect(screen.getByTestId('metric-ai-all').textContent).toContain('节点目录尚未就绪')
    expect(screen.getByTestId('metric-latency').textContent).toContain('节点目录尚未就绪')
  })

  it('1b. latest-results 挂起但目录已就绪：KPI、地区分布与矩阵保持加载态，不落空态或「完成检查后统计」', async () => {
    const hang = () => new Promise<Response>(() => {})
    mockApi(
      [
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
        { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [makeNode({ id: 'node-hk', region: 'HK' })], total: 1, matched: 1 }) },
        { method: 'GET', path: '/api/v1/nodes/latest-results', respond: hang },
        { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () =>
            json({ hasRun: false, report: { generatedAt: '', thresholds: {}, evaluated: 0, eligible: 0, candidates: [], nonCandidates: [], explain: [] } }),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 0 } }),
    )
    installBridge()
    renderRoute('/overview')

    await waitFor(() => {
      expect(screen.getByTestId('matrix-loading')).toBeTruthy()
      expect(screen.getByTestId('region-loading')).toBeTruthy()
      expect(screen.getByTestId('metric-nodes').textContent).toContain('检查结果尚未就绪')
    })
    expect(screen.getByTestId('metric-ai-all').textContent).toContain('检查结果尚未就绪')
    expect(screen.getByTestId('metric-latency').textContent).toContain('检查结果尚未就绪')
    expect(screen.getByTestId('metric-ai-all').textContent).not.toContain('完成检查后统计')
    expect(screen.getByTestId('metric-latency').textContent).not.toContain('完成检查后统计')
    // 推荐链路与 latest-results 独立：recommendations hasRun=false & runs=[] 已成功返回
    expect(screen.getByTestId('metric-eligible').textContent).toContain('完成检查后统计')
  })

  it('1c. runs 挂起但 latest-results 就绪：延迟卡披露运行历史尚未就绪，7天趋势与最近运行显示加载态', async () => {
    const hk = makeResult({ nodeId: 'node-hk' })
    const hang = () => new Promise<Response>(() => {})
    mockApi(
      [
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
        { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [makeNode({ id: 'node-hk', region: 'HK' })], total: 1, matched: 1 }) },
        { method: 'GET', path: '/api/v1/nodes/latest-results', respond: () => json({ generatedAt: '2026-11-07T05:00:00Z', results: { 'node-hk': hk } }) },
        { method: 'GET', path: '/api/v1/runs', respond: hang },
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () =>
            json({ hasRun: false, report: { generatedAt: '', thresholds: {}, evaluated: 0, eligible: 0, candidates: [], nonCandidates: [], explain: [] } }),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    await waitFor(() => {
      expect(screen.getByTestId('trend-loading')).toBeTruthy()
      expect(screen.getByTestId('recent-runs-loading')).toBeTruthy()
      expect(screen.getByTestId('metric-latency').textContent).toContain('运行历史尚未就绪')
    })
    expect(screen.getByTestId('metric-latency').textContent).not.toContain('没有同范围的更早完成记录')
  })

  it('1d. error 状态：latest-results、runs、节点目录分别失败时显示错误态而非空态', async () => {
    mockApi(
      [
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
        { method: 'GET', path: '/api/v1/nodes', respond: () => apiError(500, 'INTERNAL', '目录服务异常') },
        { method: 'GET', path: '/api/v1/nodes/latest-results', respond: () => apiError(500, 'INTERNAL', '最新结果读取失败') },
        { method: 'GET', path: '/api/v1/runs', respond: () => apiError(500, 'INTERNAL', '历史记录读取失败') },
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () =>
            json({ hasRun: false, report: { generatedAt: '', thresholds: {}, evaluated: 0, eligible: 0, candidates: [], nonCandidates: [], explain: [] } }),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect((await screen.findByTestId('matrix-error')).textContent).toContain('最新结果读取失败')
    expect((await screen.findByTestId('region-error')).textContent).toContain('目录服务异常')
    expect((await screen.findByTestId('trend-error')).textContent).toContain('历史记录读取失败')
    expect((await screen.findByTestId('recent-runs-error')).textContent).toContain('历史记录读取失败')

    expect(screen.getByTestId('metric-nodes').textContent).toContain('节点目录读取失败，暂无法统计')
    expect(screen.getByTestId('metric-ai-all').textContent).toContain('节点目录读取失败，暂无法统计')
    expect(screen.getByTestId('metric-latency').textContent).toContain('节点目录读取失败，暂无法统计')

    expect(screen.queryByText('还没有检查结果')).toBeNull()
    expect(screen.queryByText('还没有检查记录')).toBeNull()
    expect(screen.queryByText('「—」还没有可归属地区的检查结果。')).toBeNull()
  })

  it('1e. runs 失败但 latest-results 就绪：延迟卡披露运行历史读取失败，不冒称无基线', async () => {
    const hk = makeResult({ nodeId: 'node-hk' })
    mockApi(
      [
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
        { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [makeNode({ id: 'node-hk', region: 'HK' })], total: 1, matched: 1 }) },
        { method: 'GET', path: '/api/v1/nodes/latest-results', respond: () => json({ generatedAt: '2026-11-07T05:00:00Z', results: { 'node-hk': hk } }) },
        { method: 'GET', path: '/api/v1/runs', respond: () => apiError(500, 'INTERNAL', '历史记录读取失败') },
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () =>
            json({ hasRun: false, report: { generatedAt: '', thresholds: {}, evaluated: 0, eligible: 0, candidates: [], nonCandidates: [], explain: [] } }),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect((await screen.findByTestId('trend-error')).textContent).toContain('历史记录读取失败')
    await waitFor(() =>
      expect(screen.getByTestId('metric-latency').textContent).toContain('运行历史读取失败，暂无法比较'),
    )
    expect(screen.getByTestId('metric-latency').textContent).not.toContain('没有同范围的更早完成记录')
  })

  it('2. 混合 unknown 与缺键：矩阵分母、均值与失败计数剔除 unknown 与缺键并披露缺证', async () => {
    const n1 = makeResult({
      nodeId: 'node-1',
      google: { status: 'ok', latencyMs: 100 },
      ai: {
        chatgpt: { status: 'ok', latencyMs: 200 },
        claude: { status: 'unknown', latencyMs: 9999 },
        // gemini 缺键
      },
    })
    const n2 = makeResult({
      nodeId: 'node-2',
      status: 'restricted',
      google: { status: 'unknown', latencyMs: 8888 },
      ai: {
        chatgpt: { status: 'restricted', latencyMs: 400 },
        claude: { status: 'blocked', latencyMs: 500 },
        gemini: { status: 'unknown', latencyMs: 7777 },
      },
    })
    const n3 = makeResult({
      nodeId: 'node-3',
      google: { status: 'ok', latencyMs: 200 },
      // 完全缺 ai 键
    })
    delete n3.ai

    mockApi(
      [
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
        {
          method: 'GET',
          path: '/api/v1/nodes',
          respond: () =>
            json({
              items: [makeNode({ id: 'node-1', region: 'HK' }), makeNode({ id: 'node-2', region: 'JP' }), makeNode({ id: 'node-3', region: 'SG' })],
              total: 3,
              matched: 3,
            }),
        },
        {
          method: 'GET',
          path: '/api/v1/nodes/latest-results',
          respond: () => json({ generatedAt: '2026-11-07T05:00:00Z', results: { 'node-1': n1, 'node-2': n2, 'node-3': n3 } }),
        },
        { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [makeRun([n1, n2, n3])], total: 1 }) },
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () =>
            json({ hasRun: false, report: { generatedAt: '', thresholds: {}, evaluated: 0, eligible: 0, candidates: [], nonCandidates: [], explain: [] } }),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 3, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    // 标题与四行服务内容保持一致
    expect(await screen.findByText('Google 与 AI 服务可用矩阵')).toBeTruthy()
    expect(await screen.findByTestId('matrix-google')).toBeTruthy()

    // Google: n1(ok 100), n3(ok 200), n2(unknown 8888 排除) => 2/2 = 100%, 均 150 ms, 缺证 1
    const googleText = screen.getByTestId('matrix-google').textContent ?? ''
    expect(googleText).toContain('100%')
    expect(googleText).toContain('缺证 1')
    expect(googleText).toContain('均 150 ms')

    // ChatGPT: n1(ok 200), n2(restricted 400), n3(缺键排除) => 1/2 = 50%, 受限 1, 缺证 1, 均 300 ms
    const chatgptText = screen.getByTestId('matrix-chatgpt').textContent ?? ''
    expect(chatgptText).toContain('50%')
    expect(chatgptText).toContain('受限 1')
    expect(chatgptText).toContain('缺证 1')
    expect(chatgptText).toContain('均 300 ms')

    // Claude: n1(unknown 9999 排除), n2(blocked 500), n3(缺键排除) => 0/1 = 0%, 受限 0, 缺证 2, 均 500 ms
    const claudeText = screen.getByTestId('matrix-claude').textContent ?? ''
    expect(claudeText).toContain('0%')
    expect(claudeText).toContain('受限 0')
    expect(claudeText).toContain('缺证 2')
    expect(claudeText).toContain('均 500 ms')

    // Gemini: n1(缺键), n2(unknown 7777), n3(缺键) => 分母 0 => 显示「—」与「未测（缺证）」
    const geminiText = screen.getByTestId('matrix-gemini').textContent ?? ''
    expect(geminiText).toContain('—')
    expect(geminiText).toContain('未测（缺证）')
    expect(geminiText).not.toContain('7777')
    expect(geminiText).not.toContain('0%')
  })

  it('3. 全 unknown：矩阵分母为 0 显示「—」且不进入均值或算作失败', async () => {
    const unknownOnly = makeResult({
      nodeId: 'node-hk',
      status: 'unknown',
      google: { status: 'unknown', latencyMs: 5000 },
      ai: {
        chatgpt: { status: 'unknown', latencyMs: 5000 },
        claude: { status: 'unknown', latencyMs: 5000 },
        gemini: { status: 'unknown', latencyMs: 5000 },
      },
    })
    mockApi(
      [
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
        { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [makeNode({ id: 'node-hk', region: 'HK' })], total: 1, matched: 1 }) },
        { method: 'GET', path: '/api/v1/nodes/latest-results', respond: () => json({ generatedAt: '2026-11-07T05:00:00Z', results: { 'node-hk': unknownOnly } }) },
        { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [makeRun([unknownOnly])], total: 1 }) },
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () =>
            json({ hasRun: false, report: { generatedAt: '', thresholds: {}, evaluated: 0, eligible: 0, candidates: [], nonCandidates: [], explain: [] } }),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    for (const key of ['google', 'chatgpt', 'claude', 'gemini']) {
      const text = screen.getByTestId(`matrix-${key}`).textContent ?? ''
      expect(text).toContain('—')
      expect(text).toContain('未测（缺证）')
      expect(text).not.toContain('0%')
      expect(text).not.toContain('5000')
    }
  })

  it('4. 已删除节点：服务矩阵与地区分布只按当前节点过滤，不混入已删除节点历史结果', async () => {
    const currentNode = makeResult({
      nodeId: 'node-current',
      status: 'blocked',
      google: { status: 'blocked', latencyMs: 100 },
      ai: {
        chatgpt: { status: 'blocked', latencyMs: 200 },
        claude: { status: 'blocked', latencyMs: 200 },
        gemini: { status: 'blocked', latencyMs: 200 },
      },
    })
    const deletedNode = makeResult({
      nodeId: 'node-deleted',
      status: 'ok',
      google: { status: 'ok', latencyMs: 50 },
      ai: {
        chatgpt: { status: 'ok', latencyMs: 50 },
        claude: { status: 'ok', latencyMs: 50 },
        gemini: { status: 'ok', latencyMs: 50 },
      },
    })

    mockApi(
      [
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
        { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [makeNode({ id: 'node-current', region: 'HK' })], total: 1, matched: 1 }) },
        {
          method: 'GET',
          path: '/api/v1/nodes/latest-results',
          respond: () =>
            json({
              generatedAt: '2026-11-07T05:00:00Z',
              results: { 'node-current': currentNode, 'node-deleted': deletedNode },
            }),
        },
        { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [makeRun([currentNode, deletedNode])], total: 1 }) },
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () =>
            json({ hasRun: false, report: { generatedAt: '', thresholds: {}, evaluated: 0, eligible: 0, candidates: [], nonCandidates: [], explain: [] } }),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    // 若混入 node-deleted，Google 会变成 50% / 均 75 ms；只按当前节点过滤应为 0% / 均 100 ms
    const googleText = screen.getByTestId('matrix-google').textContent ?? ''
    expect(googleText).toContain('0%')
    expect(googleText).toContain('均 100 ms')
    expect(googleText).not.toContain('50%')
    expect(googleText).not.toContain('75 ms')

    // 地区接入率：node-deleted 虽然 ok，但不属于当前节点，当前节点 node-current 为 blocked => 0% (可用 0 ÷ 节点总数 1)
    expect(screen.getByText(/离岸骨干链路接入率 0%（可用 0 ÷ 节点总数 1）/)).toBeTruthy()
  })

  it('5. 成功零值与成功正值：全 blocked（真实 0%）与混合 ok（正百分比）正确区分且不误报稳定', async () => {
    const blockedNode = makeResult({
      nodeId: 'node-hk',
      status: 'blocked',
      google: { status: 'blocked', latencyMs: 220 },
      ai: {
        chatgpt: { status: 'blocked', latencyMs: 310 },
        claude: { status: 'restricted', latencyMs: 280 },
        gemini: { status: 'ok', latencyMs: 260 },
      },
    })
    const okNode = makeResult({
      nodeId: 'node-jp',
      status: 'ok',
      google: { status: 'ok', latencyMs: 80 },
      ai: {
        chatgpt: { status: 'ok', latencyMs: 190 },
        claude: { status: 'ok', latencyMs: 200 },
        gemini: { status: 'ok', latencyMs: 140 },
      },
    })

    mockApi(
      [
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
        {
          method: 'GET',
          path: '/api/v1/nodes',
          respond: () =>
            json({
              items: [makeNode({ id: 'node-hk', region: 'HK' }), makeNode({ id: 'node-jp', region: 'JP' })],
              total: 2,
              matched: 2,
            }),
        },
        {
          method: 'GET',
          path: '/api/v1/nodes/latest-results',
          respond: () =>
            json({
              generatedAt: '2026-11-07T05:00:00Z',
              results: { 'node-hk': blockedNode, 'node-jp': okNode },
            }),
        },
        { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [makeRun([blockedNode, okNode])], total: 1 }) },
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () =>
            json({ hasRun: false, report: { generatedAt: '', thresholds: {}, evaluated: 0, eligible: 0, candidates: [], nonCandidates: [], explain: [] } }),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    // 正值 50%：Google 1/2
    const googleText = screen.getByTestId('matrix-google').textContent ?? ''
    expect(googleText).toContain('50%')
    expect(googleText).toContain('均 150 ms')
    // 正值 100% 且无缺证：Gemini 2/2 => 稳定
    const geminiText = screen.getByTestId('matrix-gemini').textContent ?? ''
    expect(geminiText).toContain('100%')
    expect(geminiText).toContain('稳定')
    expect(geminiText).toContain('均 200 ms')

    // 另一组：全部 blocked 的成功零值（0% 而非「—」）
    resetHarness()
    mockApi(
      [
        { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
        { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [makeNode({ id: 'node-hk', region: 'HK' })], total: 1, matched: 1 }) },
        {
          method: 'GET',
          path: '/api/v1/nodes/latest-results',
          respond: () =>
            json({
              generatedAt: '2026-11-07T05:00:00Z',
              results: {
                'node-hk': makeResult({
                  nodeId: 'node-hk',
                  status: 'blocked',
                  google: { status: 'blocked', latencyMs: 220 },
                  ai: {
                    chatgpt: { status: 'blocked', latencyMs: 310 },
                    claude: { status: 'blocked', latencyMs: 280 },
                    gemini: { status: 'blocked', latencyMs: 260 },
                  },
                }),
              },
            }),
        },
        { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () =>
            json({ hasRun: false, report: { generatedAt: '', thresholds: {}, evaluated: 0, eligible: 0, candidates: [], nonCandidates: [], explain: [] } }),
        },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    await waitFor(() => {
      const texts = ['google', 'chatgpt', 'claude', 'gemini'].map(
        (key) => screen.getAllByTestId(`matrix-${key}`).at(-1)?.textContent ?? '',
      )
      expect(texts.every((t) => t.includes('0%'))).toBe(true)
    })
  })
})

/**
 * 服务矩阵长脚注在 1024×680（应用最小窗口）下必须完整可读。
 *
 * 概览根元素挂的是 `app-page--t13-text`，而基线规则 `.app-avail-row` 是
 * `128px minmax(0,1fr) 44px 104px` + `.app-kpi__footnote { white-space: nowrap }`：
 * 脚注被钉在 104px 的固定列里且禁止折行，而「受限 N · 缺证 N · 均 NNN ms」在 15px
 * 字号下远超 104px，于是向右溢出、压到卡片边缘甚至被裁掉。t14 作用域已有「脚注
 * 移到第二行整宽」的同类修复，t13（概览）此前只覆盖了行高，漏了列结构。
 *
 * jsdom 没有排版引擎，量不到真实溢出，所以这里分两层守：源码级守列结构（脚注占据
 * 独立的整行区域并允许折行），行为级守文案本身不被丢段、且分母只算有判定的证据。
 */
describe('Overview 服务矩阵长脚注（1024×680 布局不变式）', () => {
  const css = readFileSync(resolve(process.cwd(), 'frontend/src/styles/global.css'), 'utf8')

  const nodeResult = (
    nodeId: string,
    overrides: Partial<RunNodeResult> = {},
  ): RunNodeResult => ({
    nodeId,
    nodeName: nodeId,
    protocol: 'ss',
    status: 'ok',
    google: { status: 'ok', latencyMs: 120 },
    durationMs: 1000,
    ...overrides,
  })

  const routes = (nodeIds: string[], results: Record<string, RunNodeResult>) => [
    {
      method: 'GET',
      path: '/api/v1/subscriptions',
      respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }),
    },
    {
      method: 'GET',
      path: '/api/v1/nodes',
      respond: () =>
        json({
          items: nodeIds.map((id) => makeNode({ id })),
          total: nodeIds.length,
          matched: nodeIds.length,
        }),
    },
    {
      method: 'GET',
      path: '/api/v1/nodes/latest-results',
      respond: () => json({ generatedAt: '2026-11-07T05:00:00Z', results }),
    },
    {
      method: 'GET',
      path: '/api/v1/recommendations',
      respond: () =>
        json({
          hasRun: false,
          report: {
            generatedAt: '',
            thresholds: {},
            evaluated: 0,
            eligible: 0,
            candidates: [],
            nonCandidates: [],
            explain: [],
          },
        }),
    },
    { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
  ]

  it('概览作用域把脚注放到独立的整行区域，并允许折行', () => {
    // 列结构：首行 name/bar/pct，脚注独占第二行且横跨全部三列（foot foot foot）。
    // 不能写成 `'name bar pct' / 'name foot foot'`——那样 name 跨了两行，foot 只能
    // 落在第 2、3 列，第 1 列（128px 名称列）仍被 name 占着，脚注就不是整行了。
    expect(css).toMatch(
      /\.app-page--t13-text \.app-avail-row\s*\{[^}]*grid-template-areas:\s*'name bar pct'\s*'foot foot foot'\s*;/,
    )
    // 显式排除「name 跨两行」的旧写法，避免回归成半行脚注
    expect(css).not.toMatch(
      /\.app-page--t13-text \.app-avail-row\s*\{[^}]*grid-template-areas:\s*'name bar pct'\s*'name foot foot'/,
    )
    // 脚注声明：占据 foot 区域 + 允许折行（缺一不可，否则仍会裁切/溢出）
    expect(css).toMatch(
      /\.app-page--t13-text \.app-avail-row \.app-kpi__footnote\s*\{[^}]*grid-area:\s*foot[^}]*white-space:\s*normal[^}]*overflow-wrap:\s*anywhere/,
    )
  })

  it('长脚注三段（受限 / 缺证 / 均值）完整渲染，且未知与缺键不进分母', async () => {
    const ok = nodeResult('node-hk')
    const restricted = nodeResult('node-jp', {
      status: 'restricted',
      google: { status: 'restricted', latencyMs: 240 },
    })
    // node-sg 整条节点级跳过：不进分母（measured），但要计入缺证（missing）
    const skipped = nodeResult('node-sg', {
      status: 'unknown',
      error: '没有可用的测试内核，本次未探测',
      google: { status: 'unknown', latencyMs: 0 },
    })
    mockApi(
      routes(['node-hk', 'node-jp', 'node-sg'], {
        'node-hk': ok,
        'node-jp': restricted,
        'node-sg': skipped,
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 3, runs: 0 } }),
    )
    installBridge()
    renderRoute('/overview')

    const row = await screen.findByTestId('matrix-google')
    const footnote = row.querySelector('.app-kpi__footnote')
    expect(footnote).toBeTruthy()
    const text = footnote?.textContent ?? ''

    // 三段都不丢，也不能被 JS 层截断成「受限…」
    expect(text).toContain('受限 1')
    expect(text).toContain('缺证 1')
    expect(text).toContain('均 180 ms')
    // 分母只算两个有判定的节点（1 ok / 2），跳过的那个只算缺证
    expect(row.textContent).toContain('50%')
    expect(footnote?.getAttribute('title')).toBeNull()
  })
})

/**
 * AI KPI 状态口径：`/nodes/latest-results` 是「按节点取最近一次结果」的**跨运行
 * 聚合**（引擎侧逐节点覆盖，多次运行的结果会混在同一份快照里）。这带来两条纪律：
 *
 *  1. 脚注不能说「本次检查」——聚合口径里并不存在单次运行这个主语；
 *  2. `checkableCount === 0` 有两种成因完全不同的情形，不能共用同一句文案：
 *     a) 当前节点一条结果都没有 → 真的还没检查过 →「完成检查后统计」（初始态）；
 *     b) 有结果、但每条都带 error（节点级跳过 / 探测失败）→ 已经跑过了，只是
 *        没拿到可用结果 → 这是数据结论，不是初始态。
 * 把 b 说成 a，等于把「跑过但无有效结果」冒称为「从未检查」。
 */
describe('Overview AI KPI 状态口径（latest-results 跨运行聚合）', () => {
  function kpiValue(testId: string): string {
    const value = screen.getByTestId(testId).querySelector('.ui-metric__value')
    if (!value) return '<no-value>'
    const unit = value.querySelector('.ui-metric__unit')?.textContent ?? ''
    return (value.textContent ?? '').replace(unit, '').trim()
  }

  function nodeResult(overrides: Partial<RunNodeResult> & { nodeId: string }): RunNodeResult {
    return {
      nodeName: '香港-01',
      protocol: 'ss',
      status: 'ok',
      google: { status: 'ok', latencyMs: 120 },
      ai: {
        chatgpt: { status: 'ok', latencyMs: 300 },
        claude: { status: 'ok', latencyMs: 280 },
        gemini: { status: 'ok', latencyMs: 260 },
      },
      durationMs: 1000,
      ...overrides,
    }
  }

  /** 节点级跳过 / 探测失败：有结果对象、带 error，整条不构成可判定证据。 */
  const failedResult = (nodeId: string, reason: string): RunNodeResult =>
    nodeResult({
      nodeId,
      status: 'unknown',
      error: reason,
      google: { status: 'unknown', latencyMs: 0 },
      ai: {},
    })

  const doneRun = (results: RunNodeResult[]): RunJob =>
    ({
      id: 'run-1',
      status: 'done',
      createdAt: '2026-11-07T05:00:00Z',
      startedAt: '2026-11-07T05:00:00Z',
      finishedAt: '2026-11-07T05:00:10Z',
      total: results.length,
      completed: results.length,
      results,
      speedTest: false,
      trigger: 'manual',
    }) as RunJob

  /** 已运行但无有效结果的统一文案（b 档）：只描述聚合口径，不说「本次检查」。 */
  const NO_USABLE = '最近结果均为跳过或失败，无可用判定'

  function routes(options: {
    nodeIds: string[]
    results?: Record<string, RunNodeResult>
    latestError?: boolean
    hasRun?: boolean
    nonCandidates?: RecommendationCandidate[]
    runs?: RunJob[]
  }) {
    const results = options.results ?? {}
    const hasRun = options.hasRun ?? false
    const runs = options.runs ?? []
    const nonCandidates = options.nonCandidates ?? []
    return [
      {
        method: 'GET',
        path: '/api/v1/subscriptions',
        respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }),
      },
      {
        method: 'GET',
        path: '/api/v1/nodes',
        respond: () =>
          json({
            items: options.nodeIds.map((id) => makeNode({ id })),
            total: options.nodeIds.length,
            matched: options.nodeIds.length,
          }),
      },
      {
        method: 'GET',
        path: '/api/v1/nodes/latest-results',
        respond: () =>
          options.latestError
            ? apiError(500, 'INTERNAL', '检查结果读取失败')
            : json({ generatedAt: '2026-11-07T05:00:00Z', results }),
      },
      {
        method: 'GET',
        path: '/api/v1/recommendations',
        respond: () =>
          json({
            hasRun,
            ...(hasRun ? { runId: 'run-1' } : {}),
            report: {
              generatedAt: hasRun ? '2026-11-07T05:00:00Z' : '',
              thresholds: {},
              evaluated: hasRun ? nonCandidates.length : 0,
              eligible: 0,
              candidates: [],
              nonCandidates,
              explain: [],
            },
          }),
      },
      { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: runs, total: runs.length }) },
    ]
  }

  it('全跳过：已运行但无可用结果，不得说「完成检查后统计」', async () => {
    mockApi(
      routes({
        nodeIds: ['node-hk'],
        results: { 'node-hk': failedResult('node-hk', '没有可用的测试内核，本次未探测') },
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    const ai = screen.getByTestId('metric-ai-all')
    await waitFor(() => expect(ai.textContent).toContain(NO_USABLE))
    // 跳过 ≠ 真实 0：主值仍是占位
    expect(kpiValue('metric-ai-all')).toBe('—')
    // 跑过就是跑过，不能说成「从未检查」
    expect(ai.textContent).not.toContain('完成检查后统计')
    // 跨运行聚合口径：脚注不得出现「本次检查」这个单次运行的主语
    expect(ai.textContent).not.toContain('本次检查')
  })

  it('全失败：探测失败与全跳过走同一档，且仍与「无历史」区分', async () => {
    mockApi(
      routes({
        nodeIds: ['node-hk', 'node-jp'],
        results: {
          'node-hk': failedResult('node-hk', '探测失败：连接超时'),
          'node-jp': failedResult('node-jp', '探测失败：TLS 握手失败'),
        },
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    const ai = screen.getByTestId('metric-ai-all')
    await waitFor(() => expect(ai.textContent).toContain(NO_USABLE))
    expect(kpiValue('metric-ai-all')).toBe('—')
    expect(ai.textContent).not.toContain('完成检查后统计')
    // 跳过/失败明细仍然如实披露在节点总数卡，不被这档文案吞掉
    expect(screen.getByTestId('metric-nodes').textContent).toContain('跳过 2')
  })

  it('无历史：仍然保留初始状态文案「完成检查后统计」', async () => {
    mockApi(
      routes({ nodeIds: ['node-hk', 'node-jp'] }),
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 0 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    const ai = screen.getByTestId('metric-ai-all')
    await waitFor(() => expect(ai.textContent).toContain('完成检查后统计'))
    expect(kpiValue('metric-ai-all')).toBe('—')
    // 从来没有结果 ≠ 跑过但没结果：不能借用 b 档文案
    expect(ai.textContent).not.toContain(NO_USABLE)
  })

  it('部分结果：只按已测节点出数，并如实披露跳过数', async () => {
    const hk = nodeResult({ nodeId: 'node-hk' })
    mockApi(
      routes({
        nodeIds: ['node-hk', 'node-jp'],
        results: { 'node-hk': hk, 'node-jp': failedResult('node-jp', '探测失败：连接超时') },
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await waitFor(() => expect(kpiValue('metric-ai-all')).toBe('1'))
    const ai = screen.getByTestId('metric-ai-all')
    expect(ai.textContent).toContain('已测 AI 1/2')
    expect(ai.textContent).toContain('跳过 1')
    expect(ai.textContent).not.toContain('完成检查后统计')
    expect(ai.textContent).not.toContain(NO_USABLE)
  })

  it('查询失败：说查询状态，不说「完成检查后统计」', async () => {
    mockApi(
      routes({ nodeIds: ['node-hk'], latestError: true }),
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    const ai = screen.getByTestId('metric-ai-all')
    await waitFor(() => expect(ai.textContent).toContain('检查结果读取失败，暂无法统计'))
    expect(kpiValue('metric-ai-all')).toBe('—')
    expect(ai.textContent).not.toContain('完成检查后统计')
    expect(ai.textContent).not.toContain(NO_USABLE)
  })

  it('真实 0：三项 AI 都取得判定但全不通过时仍出 0 与占比，不被未测档吞掉', async () => {
    const blocked = nodeResult({
      nodeId: 'node-hk',
      status: 'blocked',
      google: { status: 'blocked', latencyMs: 240 },
      ai: {
        chatgpt: { status: 'blocked', latencyMs: 240 },
        claude: { status: 'blocked', latencyMs: 240 },
        gemini: { status: 'blocked', latencyMs: 240 },
      },
    })
    mockApi(
      routes({ nodeIds: ['node-hk'], results: { 'node-hk': blocked } }),
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await waitFor(() => expect(kpiValue('metric-ai-all')).toBe('0'))
    const ai = screen.getByTestId('metric-ai-all')
    expect(ai.textContent).toContain('0% 占比')
    expect(ai.textContent).not.toContain(NO_USABLE)
    expect(ai.textContent).not.toContain('完成检查后统计')
  })

  it('推荐单次运行口径不变：AI 卡走聚合档文案时，推荐卡仍按来源运行判定', async () => {
    const skipped = failedResult('node-hk', '没有可用的测试内核，本次未探测')
    mockApi(
      routes({
        nodeIds: ['node-hk'],
        results: { 'node-hk': skipped },
        hasRun: true,
        nonCandidates: [
          makeCandidate('node-hk', { eligible: false, total: 0, reasons: ['节点判定为「未知」'] }),
        ],
        runs: [doneRun([skipped])],
      }),
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 1 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    // AI 卡：跨运行聚合口径
    const ai = screen.getByTestId('metric-ai-all')
    await waitFor(() => expect(ai.textContent).toContain(NO_USABLE))
    // 推荐卡：仍然只按「报告所属的那一次运行」判定，措辞与口径都不动
    await waitFor(() =>
      expect(screen.getByTestId('metric-eligible').textContent).toContain('该次检查没有可判定节点'),
    )
    expect(kpiValue('metric-eligible')).toBe('—')
    expect(screen.getByTestId('metric-eligible').textContent).not.toContain('通过当前推荐门槛')
  })
})

/**
 * 刷新语义与地区计数一致性。
 *
 * `useEngine().refresh()` 只做一件事：清运行时配置缓存并把 `configEpoch` 加一。
 * 而 `configEpoch` 只进 `config` / `meta` 两个 query 的 key，节点目录、latest-results、
 * 推荐、运行历史的 key 里都没有代际——所以只调 refresh() 时，这四个数据源**一次都
 * 不会重新请求**，界面会一直停在旧缓存上，用户点「刷新」看不出任何变化。
 * 这里把「点刷新必须真的发新请求、并且渲染新数据」固化成回归。
 *
 * 另一条是地区率的同源性：分子（reachable）只数「当前目录快照 ∩ latest 结果」，
 * 分母若取 `meta.counts.nodes` 就跨源了——目录与 meta 是两次独立请求，短暂不一致时
 * 会算出 >100% 或被凭空稀释的比例。
 */
describe('Overview 刷新与地区计数一致性', () => {
  function kpiValue(testId: string): string {
    const value = screen.getByTestId(testId).querySelector('.ui-metric__value')
    if (!value) return '<no-value>'
    const unit = value.querySelector('.ui-metric__unit')?.textContent ?? ''
    return (value.textContent ?? '').replace(unit, '').trim()
  }

  function nodeResult(overrides: Partial<RunNodeResult> & { nodeId: string }): RunNodeResult {
    return {
      nodeName: '香港-01',
      protocol: 'ss',
      status: 'ok',
      google: { status: 'ok', latencyMs: 120 },
      ai: {
        chatgpt: { status: 'ok', latencyMs: 300 },
        claude: { status: 'ok', latencyMs: 280 },
        gemini: { status: 'ok', latencyMs: 260 },
      },
      durationMs: 1000,
      ...overrides,
    }
  }

  const doneRun = (results: RunNodeResult[]): RunJob =>
    ({
      id: 'run-1',
      status: 'done',
      createdAt: '2026-11-07T05:00:00Z',
      startedAt: '2026-11-07T05:00:00Z',
      finishedAt: '2026-11-07T05:00:10Z',
      total: results.length,
      completed: results.length,
      results,
      speedTest: false,
      trigger: 'manual',
    }) as RunJob

  /**
   * 「首屏一次、刷新后换一份」的路由桩。每条路径独立计数：只有真的发了第二次
   * 请求，第二次的数据才会出现——这就是「缓存存在时能验证新请求与新数据」。
   */
  function stagedRoutes(state: {
    first: { nodeIds: string[]; results: Record<string, RunNodeResult> }
    next: { nodeIds: string[]; results: Record<string, RunNodeResult> }
  }) {
    const calls = { nodes: 0, latest: 0, recommend: 0, runs: 0 }
    const routes = [
      {
        method: 'GET',
        path: '/api/v1/subscriptions',
        respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }),
      },
      {
        method: 'GET',
        path: '/api/v1/nodes',
        respond: () => {
          calls.nodes += 1
          const ids = calls.nodes === 1 ? state.first.nodeIds : state.next.nodeIds
          return json({
            items: ids.map((id) => makeNode({ id, region: 'HK' })),
            total: ids.length,
            matched: ids.length,
          })
        },
      },
      {
        method: 'GET',
        path: '/api/v1/nodes/latest-results',
        respond: () => {
          calls.latest += 1
          const results = calls.latest === 1 ? state.first.results : state.next.results
          return json({ generatedAt: '2026-11-07T05:00:00Z', results })
        },
      },
      {
        method: 'GET',
        path: '/api/v1/recommendations',
        respond: () => {
          calls.recommend += 1
          const hasRun = calls.recommend > 1
          return json({
            hasRun,
            ...(hasRun ? { runId: 'run-1' } : {}),
            report: {
              generatedAt: hasRun ? '2026-11-07T05:00:00Z' : '',
              thresholds: {},
              evaluated: hasRun ? 1 : 0,
              eligible: hasRun ? 1 : 0,
              candidates: hasRun ? [makeCandidate('node-hk')] : [],
              nonCandidates: [],
              explain: [],
            },
          })
        },
      },
      {
        method: 'GET',
        path: '/api/v1/runs',
        respond: () => {
          calls.runs += 1
          const items = calls.runs === 1 ? [] : [doneRun(Object.values(state.next.results))]
          return json({ items, total: items.length })
        },
      },
    ]
    return { routes, calls }
  }

  it('主刷新：缓存已存在时点「刷新数据」会重新请求四个数据源并显示新数据', async () => {
    const staged = stagedRoutes({
      first: { nodeIds: ['node-hk'], results: { 'node-hk': nodeResult({ nodeId: 'node-hk' }) } },
      next: {
        nodeIds: ['node-hk', 'node-jp'],
        results: {
          'node-hk': nodeResult({ nodeId: 'node-hk' }),
          'node-jp': nodeResult({ nodeId: 'node-jp' }),
        },
      },
    })
    const api = mockApi(staged.routes, m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 0 } }))
    installBridge()
    renderRoute('/overview')

    // 首屏：只有 1 个节点、AI 全可用 1
    await waitFor(() => expect(kpiValue('metric-ai-all')).toBe('1'))
    const before = {
      nodes: api.count('/api/v1/nodes'),
      latest: api.count('/api/v1/nodes/latest-results'),
      recommend: api.count('/api/v1/recommendations'),
      runs: api.count('/api/v1/runs'),
    }
    expect(before.nodes).toBeGreaterThan(0)
    expect(before.latest).toBeGreaterThan(0)

    fireEvent.click(screen.getByRole('button', { name: '刷新数据' }))

    // 四个数据源都必须真的再发一次请求（只加 configEpoch 时这里会原地不动）
    await waitFor(() => {
      expect(api.count('/api/v1/nodes')).toBeGreaterThan(before.nodes)
      expect(api.count('/api/v1/nodes/latest-results')).toBeGreaterThan(before.latest)
      expect(api.count('/api/v1/recommendations')).toBeGreaterThan(before.recommend)
      expect(api.count('/api/v1/runs')).toBeGreaterThan(before.runs)
    })
    // 新请求的新数据必须落到界面上，不能被旧缓存挡住
    await waitFor(() => expect(kpiValue('metric-ai-all')).toBe('2'))
    expect(screen.getByTestId('metric-ai-all').textContent).toContain('100% 占比')
  })

  it('矩阵刷新：卡片上的「刷新」同样重新请求四个数据源并显示新矩阵数据', async () => {
    const restricted = nodeResult({
      nodeId: 'node-hk',
      status: 'restricted',
      google: { status: 'restricted', latencyMs: 240 },
      ai: {
        chatgpt: { status: 'restricted', latencyMs: 240 },
        claude: { status: 'ok', latencyMs: 280 },
        gemini: { status: 'ok', latencyMs: 260 },
      },
    })
    const staged = stagedRoutes({
      first: { nodeIds: ['node-hk'], results: { 'node-hk': restricted } },
      next: {
        nodeIds: ['node-hk', 'node-jp'],
        results: {
          'node-hk': nodeResult({ nodeId: 'node-hk' }),
          'node-jp': nodeResult({ nodeId: 'node-jp' }),
        },
      },
    })
    const api = mockApi(staged.routes, m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 0 } }))
    installBridge()
    renderRoute('/overview')

    // 首屏矩阵：Google 0%（1 个可判定节点，受限）
    const row = await screen.findByTestId('matrix-google')
    await waitFor(() => expect(row.textContent).toContain('0%'))

    const before = {
      nodes: api.count('/api/v1/nodes'),
      latest: api.count('/api/v1/nodes/latest-results'),
      recommend: api.count('/api/v1/recommendations'),
      runs: api.count('/api/v1/runs'),
    }

    // 矩阵卡片标题栏上的按钮，可访问名就是「刷新」
    const matrixCard = row.closest('.ui-card') ?? row.parentElement
    const matrixRefresh = within(matrixCard as HTMLElement).getByRole('button', { name: '刷新' })
    fireEvent.click(matrixRefresh)

    await waitFor(() => {
      expect(api.count('/api/v1/nodes/latest-results')).toBeGreaterThan(before.latest)
      expect(api.count('/api/v1/nodes')).toBeGreaterThan(before.nodes)
      expect(api.count('/api/v1/recommendations')).toBeGreaterThan(before.recommend)
      expect(api.count('/api/v1/runs')).toBeGreaterThan(before.runs)
    })
    // 矩阵换成新数据：两个节点都可用 → 100%
    await waitFor(() =>
      expect(screen.getByTestId('matrix-google').textContent).toContain('100%'),
    )
  })

  it('地区率分子分母同源：meta 节点数偏大时分母仍取同一目录快照', async () => {
    // 目录快照 2 个节点都可用；meta.counts.nodes=5（两次请求短暂不一致）。
    // 分子 reachable 只来自目录快照，分母若取 meta 就会算成 2/5=40%。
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
          respond: () =>
            json({
              items: [makeNode({ id: 'node-hk', region: 'HK' }), makeNode({ id: 'node-jp', region: 'HK' })],
              total: 2,
              matched: 2,
            }),
        },
        {
          method: 'GET',
          path: '/api/v1/nodes/latest-results',
          respond: () =>
            json({
              generatedAt: '2026-11-07T05:00:00Z',
              results: {
                'node-hk': nodeResult({ nodeId: 'node-hk' }),
                'node-jp': nodeResult({ nodeId: 'node-jp' }),
              },
            }),
        },
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () =>
            json({
              hasRun: false,
              report: { generatedAt: '', thresholds: {}, evaluated: 0, eligible: 0, candidates: [], nonCandidates: [], explain: [] },
            }),
        },
        { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
      ],
      // meta 说 5 个节点，目录只有 2 个：这就是「目录与 meta 短暂不一致」
      m4Meta({ counts: { subscriptions: 1, nodes: 5, runs: 0 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await waitFor(() =>
      expect(
        screen.getByText(/离岸骨干链路接入率 100%（可用 2 ÷ 节点总数 2）/),
      ).toBeTruthy(),
    )
    // 同屏的节点总数卡仍来自 meta（5），证明这两处确实是不同数据源，
    // 而地区率没有把 meta 的数字拿来当分母。
    expect(screen.getByTestId('metric-nodes').textContent).toContain('5')
  })

  it('地区率分子分母同源：meta 节点数偏小时也不会算出超过 100% 的比例', async () => {
    // 反过来：目录 2 个节点里只有 1 个可用，meta 却说只有 1 个节点。
    // 跨源分母会得到 1/1=100%，同源分母才是 1/2=50%。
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
          respond: () =>
            json({
              items: [makeNode({ id: 'node-hk', region: 'HK' }), makeNode({ id: 'node-jp', region: 'HK' })],
              total: 2,
              matched: 2,
            }),
        },
        {
          method: 'GET',
          path: '/api/v1/nodes/latest-results',
          respond: () =>
            json({
              generatedAt: '2026-11-07T05:00:00Z',
              results: {
                'node-hk': nodeResult({ nodeId: 'node-hk' }),
                'node-jp': nodeResult({
                  nodeId: 'node-jp',
                  status: 'blocked',
                  google: { status: 'blocked', latencyMs: 240 },
                  ai: {
                    chatgpt: { status: 'blocked', latencyMs: 240 },
                    claude: { status: 'blocked', latencyMs: 240 },
                    gemini: { status: 'blocked', latencyMs: 240 },
                  },
                }),
              },
            }),
        },
        {
          method: 'GET',
          path: '/api/v1/recommendations',
          respond: () =>
            json({
              hasRun: false,
              report: { generatedAt: '', thresholds: {}, evaluated: 0, eligible: 0, candidates: [], nonCandidates: [], explain: [] },
            }),
        },
        { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
      ],
      m4Meta({ counts: { subscriptions: 1, nodes: 1, runs: 0 } }),
    )
    installBridge()
    renderRoute('/overview')

    expect(await screen.findByTestId('matrix-google')).toBeTruthy()
    await waitFor(() =>
      expect(
        screen.getByText(/离岸骨干链路接入率 50%（可用 1 ÷ 节点总数 2）/),
      ).toBeTruthy(),
    )
  })
})
