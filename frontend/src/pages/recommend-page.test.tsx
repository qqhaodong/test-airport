import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import type { RecommendationReport, RecommendationsResponse } from '@ipcheck/contracts'
import { DEFAULT_THRESHOLDS } from '@ipcheck/contracts'
import { installBridge, m4Meta, renderRoute, resetHarness } from '../test/harness'
import { json, mockApi } from '../test/api-mock'
import type { MockRequest, MockRoute } from '../test/api-mock'

/**
 * 推荐页（Stitch 屏 22）：只渲染真实结论，每个分数都带拆解；
 * 没跑过检查 / 零候选 / 未入选原因都必须是可读的真实状态。
 */

function dimension(key: string, label: string, score: number, max: number, detail: string) {
  return { key, label, score, max, measured: key !== 'speed', detail }
}

function candidate(nodeId: string, nodeName: string, overrides: Partial<RecommendationReport['candidates'][number]> = {}) {
  return {
    nodeId,
    nodeName,
    protocol: 'ss',
    exitIp: '203.0.113.7',
    rank: 1,
    total: 87,
    ai: dimension('ai', 'AI 可用性', 40, 40, 'AI 全通 3/3'),
    latency: dimension('latency', '延迟表现', 20, 25, 'Google 延迟 120 ms（600ms 归零）'),
    purityDimension: dimension('purity', '纯净度', 25, 25, '纯净分 ≤100（上限） · 评级 极净（上限）（有限口径）'),
    speed: {
      key: 'speed',
      label: '下载速度',
      score: 0,
      max: 10,
      measured: false,
      detail: '未测速：该维不计，总分按其余三维 ÷ 0.9 回填',
    },
    purity: {
      score: 100,
      finalScore: 100,
      measured: true,
      available: true,
      limited: true,
      rating: '极净',
      ratingKey: 'extreme-clean',
      ipType: 'residential',
      ipTypeLabel: '住宅 IP',
      basis: ['两个独立接口出口一致'],
      deductions: [],
      unmeasured: ['DNSBL 命中（−8/条）'],
      breakdown: [
        {
          key: 'datacenter-asn',
          label: '机房 ASN（−25）',
          status: 'miss',
          measured: true,
          count: 1,
          unitDeduct: 25,
          deducted: 0,
          detail: '实测未命中机房段',
        },
        {
          key: 'dnsbl',
          label: 'DNSBL 命中（−8/条）',
          status: 'unknown',
          measured: false,
          count: 0,
          unitDeduct: 8,
          deducted: 0,
          detail: '数据源未配置',
        },
      ],
    },
    latencyMs: 120,
    eligible: true,
    ...overrides,
  }
}

function report(overrides: Partial<RecommendationReport> = {}): RecommendationReport {
  return {
    generatedAt: '2026-11-05T16:00:00+08:00',
    runId: 'run-1',
    runFinishedAt: '2026-11-05T15:59:00+08:00',
    thresholds: DEFAULT_THRESHOLDS,
    evaluated: 2,
    eligible: 1,
    candidates: [candidate('node-hk', '香港-01')],
    nonCandidates: [
      candidate('node-jp', '日本-02', {
        rank: 0,
        total: 42.5,
        eligible: false,
        reasons: ['节点判定为「受限」，状态非正常不参与推荐', 'AI 可用 1/3 低于门槛 2/3'],
      }),
    ],
    explain: ['综合分 = AI 40 + 延迟 25 + 纯净度 25 + 速度 10'],
    ...overrides,
  }
}

function routes(payload: RecommendationsResponse): MockRoute[] {
  return [{ method: 'GET', path: '/api/v1/recommendations', respond: () => json(payload) }]
}

describe('RecommendPage', () => {
  beforeEach(() => {
    resetHarness()
    installBridge()
  })

  it('渲染 Top 3 四维拆解、全部候选与未入选原因', async () => {
    mockApi(routes({ hasRun: true, runId: 'run-1', report: report() }), m4Meta())
    renderRoute('/recommend')

    expect(await screen.findByText('#1 香港-01')).toBeTruthy()
    // 四维拆解：每一维都有分值 + 一句话解释
    expect(screen.getByText('40.0/40')).toBeTruthy()
    expect(screen.getByText('20.0/25')).toBeTruthy()
    expect(screen.getByText('25.0/25')).toBeTruthy()
    expect(screen.getByText('0.0/10')).toBeTruthy()
    expect(screen.getByText('AI 全通 3/3')).toBeTruthy()
    expect(screen.getByText('未测速：该维不计，总分按其余三维 ÷ 0.9 回填')).toBeTruthy()
    // 有限口径必须写在界面上，不能把纯净分说成全量 IPPurity
    expect(screen.getAllByText(/有限口径/).length).toBeGreaterThan(0)

    // 表9：评级 / IP 类型 / 逐条拆解 / 最终得分与顶部纯净分一致。
    // 该候选还有维度未测量 → 分数与评级都是上限，不能写成「100 · 极净」。
    expect(screen.getByTestId('purity-score').textContent).toBe('≤100')
    expect(screen.getByTestId('purity-rating').textContent).toContain('极净（上限）')
    expect(screen.getByTestId('purity-ip-type').textContent).toContain('住宅 IP')
    expect(screen.getByTestId('purity-final-score').textContent).toBe('≤100')
    expect(screen.getByText('暂无扣分项')).toBeTruthy()
    // 未知与已测量在界面上必须能区分，未测量维度不得显示成「未命中」
    expect(screen.getByText('已测量 · 未命中')).toBeTruthy()
    expect(screen.getAllByText('未测量').length).toBeGreaterThan(0)

    const table = screen.getByRole('table', { name: '全部候选' })
    expect(within(table).getByText('香港-01')).toBeTruthy()
    expect(within(table).getByText('87.0')).toBeTruthy()

    const reasons = screen.getByText('日本-02').closest('li') as HTMLElement
    expect(within(reasons).getByText(/AI 可用 1\/3 低于门槛 2\/3/)).toBeTruthy()
  })

  it('没跑过检查时给引导空态，不编造候选', async () => {
    mockApi(routes({ hasRun: false, report: report({ candidates: [], nonCandidates: [], eligible: 0 }) }), m4Meta())
    renderRoute('/recommend')

    expect(await screen.findByText('还没跑过检查')).toBeTruthy()
    expect(screen.queryByRole('table', { name: '全部候选' })).toBeNull()
  })

  it('零候选时给放宽门槛出口，不显示空表格', async () => {
    mockApi(
      routes({
        hasRun: true,
        report: report({ candidates: [], eligible: 0 }),
      }),
      m4Meta(),
    )
    renderRoute('/recommend')

    expect(await screen.findByText('当前门槛下没有可用节点')).toBeTruthy()
    expect(screen.queryByRole('table', { name: '全部候选' })).toBeNull()
    expect(screen.getByRole('button', { name: '放宽门槛' })).toBeTruthy()
  })

  it('门槛说明条显示引擎返回的门槛', async () => {
    mockApi(
      routes({
        hasRun: true,
        report: report({
          thresholds: { ...DEFAULT_THRESHOLDS, maxLatencyMs: 150, minPurity: 80 },
        }),
      }),
      m4Meta(),
    )
    renderRoute('/recommend')

    expect(await screen.findByText(/Google 延迟 ≤ 150 ms/)).toBeTruthy()
    expect(screen.getByText(/纯净分 ≥ 80/)).toBeTruthy()
  })

  // 审查 rework2 ①：零候选时所有节点都被淘汰，恰恰最需要看到「为什么」。
  it('零候选时仍逐条显示未入选原因（rework2）', async () => {
    mockApi(
      routes({
        hasRun: true,
        report: report({ candidates: [], eligible: 0, evaluated: 1 }),
      }),
      m4Meta(),
    )
    renderRoute('/recommend')

    expect(await screen.findByText('当前门槛下没有可用节点')).toBeTruthy()
    expect(screen.getByText('未入选节点')).toBeTruthy()
    const reasons = screen.getByText('日本-02').closest('li') as HTMLElement
    expect(within(reasons).getByText(/节点判定为「受限」/)).toBeTruthy()
    expect(within(reasons).getByText(/AI 可用 1\/3 低于门槛 2\/3/)).toBeTruthy()
  })
})

/**
 * 配置修订失效提示（订阅兼容补缺 4）：RecommendationsResponse.configStale
 * 缺省视为空。验收口径：受影响节点的推荐标注「需重新体检」并提供重新体检
 * 入口；推荐本身照常展示（历史快照不改写、不把旧推荐伪装为有效、不把
 * 过期映射成节点故障）；无失效时无空占位。
 */
describe('推荐页配置修订失效提示（configStale）', () => {
  // 与引导无关：从「引导已完成」起步，避免首检全窗引导盖住推荐页。
  beforeEach(() => {
    resetHarness()
  })

  const runPost = (calls: Array<Record<string, unknown>>) =>
    vi.fn((request: MockRequest) => {
      calls.push(request.body as Record<string, unknown>)
      return json({ id: 'run-new', status: 'queued', results: [] }, 201)
    })

  it('受影响候选显示横幅、Top3 提示与重新体检入口，点击发起该节点检查', async () => {
    const bodies: Array<Record<string, unknown>> = []
    mockApi(
      [
        ...routes({
          hasRun: true,
          runId: 'run-1',
          report: report(),
          configStale: {
            'node-hk': { changedAt: '2026-11-06T10:00:00+08:00', message: '节点参数已更新，需重新体检' },
          },
        }),
        { method: 'POST', path: '/api/v1/runs', respond: runPost(bodies) },
      ],
      m4Meta(),
    )
    renderRoute('/recommend')

    // 横幅：说明推荐只反映历史快照、不会被改写、不是节点故障
    const banner = await screen.findByTestId('recommend-stale-banner')
    expect(banner.textContent).toContain('1 个节点的推荐基于旧参数')
    expect(banner.textContent).toContain('历史快照')
    expect(banner.textContent).toContain('不代表节点故障')

    // Top3 卡内提示 + 重新体检入口；全部候选表内同样标注
    const hint = screen.getByTestId('recommend-stale-note-node-hk')
    expect(hint.textContent).toContain('节点参数已更新，需重新体检')
    expect(within(screen.getByRole('table', { name: '全部候选' })).getByTestId('recommend-stale-node-hk')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: '重新体检' }))
    await waitFor(() => expect(bodies).toHaveLength(1))
    expect(bodies[0]?.nodeIds).toEqual(['node-hk'])
    expect(bodies[0]?.checkItems).toEqual(['ai', 'purity'])
  })

  it('无失效（空对象或缺省字段）时不显示提示，推荐视图保持原样', async () => {
    mockApi(
      routes({
        hasRun: true,
        runId: 'run-1',
        report: report(),
        configStale: {},
      }),
      m4Meta(),
    )
    const fresh = renderRoute('/recommend')

    expect(await screen.findByText('#1 香港-01')).toBeTruthy()
    expect(screen.queryByTestId('recommend-stale-banner')).toBeNull()
    expect(screen.queryByTestId('recommend-stale-note-node-hk')).toBeNull()
    expect(screen.queryByRole('button', { name: '重新体检' })).toBeNull()
    fresh.unmount()

    // 历史缺字段：configStale 整个缺省同样按空处理，不报错、不显示提示
    mockApi(routes({ hasRun: true, runId: 'run-1', report: report() }), m4Meta())
    renderRoute('/recommend')
    expect(await screen.findByText('#1 香港-01')).toBeTruthy()
    expect(screen.queryByTestId('recommend-stale-banner')).toBeNull()
    expect(screen.queryByTestId('recommend-stale-node-hk')).toBeNull()
  })
})
