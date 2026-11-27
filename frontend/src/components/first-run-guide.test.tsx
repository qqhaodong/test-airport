import { beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import type { ProxyNode, RunEvent, RunJob, Subscription } from '@ipcheck/contracts'
import {
  installBridge,
  m1Meta,
  m2Meta,
  m4Meta,
  makeNode,
  renderRoute,
  resetHarness,
  TEST_SUBSCRIPTION,
} from '../test/harness'
import { apiError, json, mockApi } from '../test/api-mock'
import type { MockRoute } from '../test/api-mock'

/**
 * 首检引导的页面级测试（Stitch 屏 02-10）。
 *
 * 本文件覆盖 PRD 5.1.1（1）②③ 的真实行为：
 *  - 第 2 步范围（全部可用节点 / 按订阅 / 按地区）、检查项、测速 10/25/50 MB
 *    与随真实节点数变化的预估；
 *  - 有候选 → 「看全部推荐」→ /recommend 且引导记 completed；
 *  - 零候选 → 「放宽门槛再看」→ /settings/scoring 且引导记 skipped（入口条保留）；
 *  - 中止 → 留在第 2 步、保留已完成结果与 runId、按实际完成数计分母、可重新发起；
 *  - 200+ 节点的预览列表有界滚动，不把向导撑长。
 *
 * 只替换 HTTP（含 SSE），页面内部状态机是真实实现。所有节点、订阅与报告
 * 都是 example.com 合成夹具，不对应任何真实订阅或节点。
 */

const NODES = [
  makeNode({ id: 'node-hk', name: '香港-01', protocol: 'ss', host: 'hk1.example.com', port: 8388 }),
  makeNode({ id: 'node-jp', name: '日本-02', protocol: 'vmess', host: 'jp.example.com', port: 443 }),
]

/**
 * 回归夹具（first-run-import-query-refresh）：首检导入成功后的 5 个合成节点。
 * 全部为 example.com 假主机与合成凭据占位——不对应任何真实订阅或节点。
 */
const IMPORTED_NODES = [
  makeNode({ id: 'guide-hk', name: '香港-01', protocol: 'ss', host: 'hk1.example.com', port: 8388 }),
  makeNode({ id: 'guide-jp', name: '日本-02', protocol: 'vmess', host: 'jp.example.com', port: 443 }),
  makeNode({ id: 'guide-sg', name: '新加坡-03', protocol: 'ss', host: 'sg1.example.com', port: 8388 }),
  makeNode({ id: 'guide-us', name: '美国-04', protocol: 'trojan', host: 'us1.example.com', port: 443 }),
  makeNode({ id: 'guide-de', name: '德国-05', protocol: 'ss', host: 'de1.example.com', port: 8389 }),
]

const SUBSCRIPTION_2: Subscription = {
  ...TEST_SUBSCRIPTION,
  id: 'sub-2',
  name: '备用订阅',
  nodeCount: 19,
}

/**
 * 49 个节点 / 2 个订阅 / 2 个地区：正好是 PRD 预估口径的基准规模
 * （基础检查 2–3 分钟、含测速 4–6 分钟，按节点数相对 49 的倍率折算）。
 */
const SCOPE_NODES: ProxyNode[] = [
  ...Array.from({ length: 30 }, (_, index) =>
    makeNode({
      id: `guide-hk-${index + 1}`,
      subscriptionId: TEST_SUBSCRIPTION.id,
      name: `香港-${String(index + 1).padStart(2, '0')}`,
      region: 'HK',
      host: `hk${index + 1}.example.com`,
      port: 8388,
    }),
  ),
  ...Array.from({ length: 19 }, (_, index) =>
    makeNode({
      id: `guide-jp-${index + 1}`,
      subscriptionId: SUBSCRIPTION_2.id,
      name: `日本-${String(index + 1).padStart(2, '0')}`,
      region: 'JP',
      host: `jp${index + 1}.example.com`,
      port: 443,
    }),
  ),
]

/** 200+ 节点：只用于验证列表有界滚动，全部为合成节点。 */
const MANY_NODES: ProxyNode[] = Array.from({ length: 220 }, (_, index) =>
  makeNode({
    id: `guide-many-${index + 1}`,
    subscriptionId: TEST_SUBSCRIPTION.id,
    name: `批量-${String(index + 1).padStart(3, '0')}`,
    region: index % 2 === 0 ? 'HK' : 'JP',
    host: `many${index + 1}.example.com`,
    port: 8388,
  }),
)

function runningJob(overrides: Partial<RunJob> = {}): RunJob {
  return {
    id: 'run_guide_1',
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

const OK_RESULT: RunJob['results'][number] = {
  nodeId: 'node-hk',
  nodeName: '香港-01',
  protocol: 'ss',
  status: 'ok',
  exitIp: { status: 'ok', latencyMs: 120, ip: '203.0.113.7', httpStatus: 200 },
  // Google 延迟来自 204 探针（88ms）；Gemini 的 260ms 是另一项，不能冒充。
  google: { status: 'ok', latencyMs: 88, httpStatus: 204 },
  ai: { gemini: { status: 'ok', latencyMs: 260, httpStatus: 200 } },
  durationMs: 1500,
}

const FAILED_RESULT: RunJob['results'][number] = {
  nodeId: 'node-jp',
  nodeName: '日本-02',
  protocol: 'vmess',
  status: 'unknown',
  durationMs: 12,
  error: '内核未安装',
}

const BLOCKED_RESULT: RunJob['results'][number] = {
  nodeId: 'node-jp',
  nodeName: '日本-02',
  protocol: 'vmess',
  status: 'blocked',
  exitIp: { status: 'blocked', latencyMs: 80, httpStatus: 403 },
  durationMs: 300,
}

function finishedJob(results: RunJob['results'], total = results.length): RunJob {
  return {
    ...runningJob(),
    status: 'done',
    total,
    completed: results.length,
    finishedAt: '2026-11-05T07:00:04+08:00',
    results,
  }
}

function canceledJob(results: RunJob['results'], total: number): RunJob {
  return {
    ...runningJob(),
    status: 'canceled',
    total,
    completed: results.length,
    finishedAt: '2026-11-05T07:00:02+08:00',
    results,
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

/** 只发 started 就挂住（流不关闭）：用来验证「检查进行中」的剩余时间与中止入口。 */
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

/** M4 推荐报告样张：门槛、候选与 Top 3 都来自引擎，前端只如实渲染。 */
function recommendationsPayload() {
  const dimension = (key: string, label: string, score: number) => ({
    key,
    label,
    score,
    max: 100,
    measured: true,
    detail: `${label} ${score}`,
  })
  return {
    hasRun: true,
    runId: 'run_guide_1',
    report: {
      generatedAt: '2026-11-05T07:00:05+08:00',
      runId: 'run_guide_1',
      thresholds: { aiMinAvailable: 2, aiTotal: 3, maxLatencyMs: 300, minPurity: 70, minSpeedMbps: 2 },
      evaluated: 2,
      eligible: 1,
      candidates: [
        {
          nodeId: 'node-hk',
          nodeName: '香港-01',
          protocol: 'ss',
          exitIp: '203.0.113.7',
          rank: 1,
          total: 88,
          ai: dimension('ai', 'AI 可用性', 90),
          latency: dimension('latency', '延迟', 85),
          purityDimension: dimension('purity', '纯净度', 92),
          speed: { key: 'speed', label: '速度', score: 0, max: 100, measured: false, detail: '未测速' },
          purity: {
            score: 92,
            finalScore: 92,
            measured: true,
            available: true,
            limited: false,
            rating: '极净',
            ratingKey: 'extreme-clean',
            ipType: 'datacenter',
            ipTypeLabel: '数据中心',
            basis: [],
          },
          latencyMs: 120,
          mbps: 5.2,
          eligible: true,
          reasons: [],
        },
        {
          nodeId: 'node-jp',
          nodeName: '日本-02',
          protocol: 'vmess',
          rank: 2,
          total: 41,
          ai: dimension('ai', 'AI 可用性', 20),
          latency: dimension('latency', '延迟', 10),
          purityDimension: dimension('purity', '纯净度', 40),
          speed: { key: 'speed', label: '速度', score: 0, max: 100, measured: false, detail: '未测速' },
          purity: {
            score: 40,
            finalScore: 40,
            measured: true,
            available: true,
            limited: false,
            rating: '高风控',
            ratingKey: 'high-risk',
            ipType: 'datacenter',
            ipTypeLabel: '数据中心',
            basis: [],
          },
          latencyMs: 400,
          eligible: false,
          reasons: ['纯净度 40 未达到门槛 70'],
        },
      ],
      nonCandidates: [],
      explain: [],
    },
  }
}

/** 零候选报告：门槛没变，但没有任何节点同时满足，候选列表仍保留未入选原因。 */
function zeroCandidatePayload() {
  const payload = recommendationsPayload()
  return {
    ...payload,
    report: {
      ...payload.report,
      eligible: 0,
      candidates: payload.report.candidates.map((candidate) => ({
        ...candidate,
        eligible: false,
        reasons: ['延迟 400ms 未达到门槛 300ms'],
      })),
    },
  }
}

/** 4 个入选候选：验证只列前 3 并注明其余在推荐页，不把完整列表塞进向导。 */
function fourEligiblePayload() {
  const payload = recommendationsPayload()
  const first = payload.report.candidates[0]
  const extra = [1, 2, 3].map((index) => ({
    ...first,
    nodeId: `node-extra-${index}`,
    nodeName: `候选-0${index + 1}`,
    rank: index + 1,
    exitIp: `203.0.113.${10 + index}`,
    latencyMs: 100 + index,
    total: 90 - index,
  }))
  return {
    ...payload,
    report: {
      ...payload.report,
      eligible: 4,
      candidates: [first, ...extra],
    },
  }
}

const SETTINGS_RESPONSE = {
  settings: {
    run: {
      mihomoPath: '/opt/homebrew/bin/mihomo',
      testPort: 17890,
      listenPortStart: 20001,
      nodeConcurrency: 12,
      connectTimeout: 5,
      requestTimeout: 8,
    },
    endpoints: {
      google: 'https://www.gstatic.com/generate_204',
      chatgpt: 'https://chatgpt.com/backend-api/models',
      claude: 'https://api.anthropic.com/v1/messages',
      gemini: 'https://generativelanguage.googleapis.com/v1beta/models',
      speedTest: 'https://speed.cloudflare.com/__down?bytes=10000000',
    },
    scoring: { aiMax: 40, latencyMax: 25, purityMax: 25, speedMax: 10 },
    data: { ipCacheDays: 7, torListHours: 24 },
    security: { lanAccess: false },
  },
  defaults: {
    run: {
      mihomoPath: '',
      testPort: 17890,
      listenPortStart: 20001,
      nodeConcurrency: 8,
      connectTimeout: 5,
      requestTimeout: 8,
    },
    endpoints: {
      google: 'https://www.gstatic.com/generate_204',
      chatgpt: 'https://chatgpt.com/backend-api/models',
      claude: 'https://api.anthropic.com/v1/messages',
      gemini: 'https://generativelanguage.googleapis.com/v1beta/models',
      speedTest: 'https://speed.cloudflare.com/__down?bytes=10000000',
    },
    scoring: { aiMax: 40, latencyMax: 25, purityMax: 25, speedMax: 10 },
    data: { ipCacheDays: 7, torListHours: 24 },
    security: { lanAccess: false },
  },
  updatedAt: '2026-11-05T02:00:00Z',
  pendingRestart: [],
  recordedOnly: [],
  scheduler: {
    total: 0,
    enabled: 0,
    queued: 0,
    running: false,
    timezone: 'Asia/Shanghai',
    misfireGraceSeconds: 3600,
    subscriptionTotal: 0,
    subscriptionEnabled: 0,
  },
  security: {
    listenAddr: '127.0.0.1:8787',
    tokenMasked: 'test-****',
    lanAccessApplied: false,
    lanAccessSaved: false,
    distributionRunning: false,
    tokenNote: '令牌只保存在本机',
  },
  stats: { nodes: 2, subscriptions: 1, runs: 0, schedules: 0, dbBytes: 4096, ipProfiles: 0 },
}

interface RouteOptions {
  nodes?: ProxyNode[]
  subscriptions?: Subscription[]
  importStatus?: number
  /** 合成失败响应：与导入弹窗共用同一套分类，用于验证两处口径一致。 */
  importError?: { status: number; code: string; message: string }
  events?: Response
  recommendations?: unknown
  cancelJob?: RunJob
  runTotal?: number
}

function routes(options: RouteOptions = {}): MockRoute[] {
  const nodes = options.nodes ?? NODES
  const subscriptions = options.subscriptions ?? [TEST_SUBSCRIPTION]
  return [
    {
      method: 'GET',
      path: '/api/v1/subscriptions',
      respond: () => json({ items: subscriptions, total: subscriptions.length }),
    },
    {
      method: 'GET',
      path: '/api/v1/nodes',
      respond: (request) => {
        const limit = Number(request.url.searchParams.get('limit') ?? nodes.length) || nodes.length
        const offset = Number(request.url.searchParams.get('offset') ?? 0) || 0
        return json({
          items: nodes.slice(offset, offset + limit),
          total: nodes.length,
          matched: nodes.length,
        })
      },
    },
    {
      method: 'GET',
      path: '/api/v1/runs',
      respond: () => json({ items: [], total: 0 }),
    },
    {
      method: 'GET',
      path: '/api/v1/settings',
      respond: () => json(SETTINGS_RESPONSE),
    },
    {
      method: 'POST',
      path: '/api/v1/subscriptions',
      respond: () => {
        if (options.importError) {
          return apiError(
            options.importError.status,
            options.importError.code,
            options.importError.message,
          )
        }
        if (options.importStatus && options.importStatus >= 400) {
          return apiError(options.importStatus, 'SUBSCRIPTION_INVALID', '订阅内容解析失败：没有可用节点')
        }
        return json({
          subscription: TEST_SUBSCRIPTION,
          imported: 2,
          duplicated: 0,
          sourceCount: 2,
          skipped: 0,
          parsedDuplicates: 0,
          storedDuplicates: 0,
          accountingDegraded: false,
          sourceKinds: { ss: 1, vmess: 1 },
          issues: [],
          nodes: NODES,
          parsedKinds: { ss: 1, vmess: 1 },
          source: { kind: 'url', url: 'https://example.com/sub' },
        })
      },
    },
    {
      method: 'POST',
      path: '/api/v1/runs',
      respond: () => json(runningJob({ total: options.runTotal ?? 2 }), 202),
    },
    {
      method: 'POST',
      path: /^\/api\/v1\/runs\/[^/]+\/cancel$/,
      respond: () =>
        json(options.cancelJob ?? canceledJob([], options.runTotal ?? 2), 202),
    },
    {
      method: 'GET',
      path: /^\/api\/v1\/recommendations$/,
      respond: () => json(options.recommendations ?? recommendationsPayload()),
    },
    {
      method: 'GET',
      path: /^\/api\/v1\/runs\/[^/]+\/events$/,
      respond: () =>
        options.events ??
        sseBody([
          { id: 1, type: 'started', job: runningJob() },
          { id: 2, type: 'finished', job: finishedJob([OK_RESULT, FAILED_RESULT]) },
        ]),
    },
  ]
}

beforeEach(() => {
  resetHarness()
  // 概览入口条只在「未完成 / 已跳过」出现；这里预置已跳过，
  // 既不触发首次自动弹出，又保留可点击的入口条。
  window.localStorage.setItem('ipcheck.guide.state', 'skipped')
  installBridge()
})

async function openGuide() {
  renderRoute('/overview')
  const entry = await screen.findByTestId('first-run-entry-bar')
  fireEvent.click(within(entry).getByRole('button', { name: '开始首检' }))
  return screen.findByTestId('first-run-guide')
}

/** 已有节点时从第 1 步直达第 2 步，避免每个用例都重复导入。 */
async function openStep2(list: MockRoute[] = routes(), meta = m2Meta()) {
  const api = mockApi(list, meta)
  await openGuide()
  fireEvent.click(await screen.findByRole('button', { name: '跳到检查' }))
  await screen.findByTestId('guide-step-2')
  await screen.findByTestId('guide-scope-summary')
  return api
}

describe('首检引导三步流程', () => {
  it('入口条 → 导入 → 检查 → 有候选时主操作去 /recommend，引导记 completed', async () => {
    const api = mockApi(routes(), m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 0 } }))
    await openGuide()

    // 屏 03：第 1 步导入
    expect(await screen.findByTestId('guide-step-1')).toBeTruthy()
    fireEvent.change(screen.getByLabelText('订阅地址'), {
      target: { value: 'https://example.com/sub?token=abc' },
    })
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))

    // 屏 05：第 2 步范围与预估（默认全部可用节点）
    await screen.findByTestId('guide-step-2')
    expect(screen.getByTestId('guide-scope-summary').textContent).toContain('共 2 个节点')
    expect(screen.getByTestId('guide-estimate').textContent).toContain('预计 1–2 分钟')

    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))
    await waitFor(() => {
      const created = api.calls.find(
        (call) => call.method === 'POST' && call.url.pathname === '/api/v1/runs',
      )
      expect(created?.body).toEqual({
        scope: { kind: 'all' },
        speedTest: false,
        checkItems: ['ai', 'streaming', 'purity'],
        speedVolumeMB: 10,
        runMode: 'incremental',
      })
    })

    // 屏 08：第 3 步按真实推荐报告报总数与候选
    await screen.findByTestId('guide-step-3')
    const candidates = await screen.findByTestId('guide-candidates')
    expect(candidates.textContent).toContain('2 个节点跑完了')
    expect(candidates.textContent).toContain('按当前门槛筛出 1 个可推荐')
    expect(candidates.textContent).toContain('凡通过门槛的都入选，不按地区去重')
    // 静态「评分模型属于后续阶段」的旧口径必须消失
    expect(screen.queryByText(/综合评分模型属于后续阶段/)).toBeNull()
    // Top 3 只列报告里入选的节点，并展示真实拆解数据
    expect(candidates.textContent).toContain('香港-01')
    expect(candidates.textContent).toContain('203.0.113.7')
    expect(candidates.textContent).toContain('Google 120 ms')
    expect(candidates.textContent).toContain('纯净 92')
    expect(candidates.textContent).toContain('综合 88')
    expect(candidates.textContent).not.toContain('日本-02')

    fireEvent.click(screen.getByRole('button', { name: '看全部推荐' }))
    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBe('completed')
    // 真实导航到 /recommend：推荐页的说明文案是唯一的
    expect(await screen.findByText(/检查结论的兑现页/)).toBeTruthy()
  })

  it('首检第 1 步可导入本地 YAML 文件（kind=file）', async () => {
    const api = mockApi(routes(), m2Meta())
    await openGuide()

    expect(await screen.findByTestId('guide-step-1')).toBeTruthy()
    fireEvent.click(screen.getByRole('radio', { name: '本地 YAML' }))

    const file = new File(
      ['proxies:\n  - name: "香港-01"\n    type: ss\n    server: hk.example.com\n    port: 8388\n'],
      'clash.yaml',
      { type: 'text/yaml' },
    )
    fireEvent.change(screen.getByLabelText('选择本地订阅文件'), { target: { files: [file] } })

    expect((await screen.findByTestId('guide-file-name')).textContent).toContain('clash.yaml')

    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))
    await screen.findByTestId('guide-step-2')

    await waitFor(() => {
      const post = api.calls.find(
        (call) => call.method === 'POST' && call.url.pathname === '/api/v1/subscriptions',
      )
      const body = post?.body as { kind?: string; content?: string } | undefined
      expect(body?.kind).toBe('file')
      // 文件内容按文本提交给本地引擎解析，YAML 走同一条契约。
      expect(body?.content).toContain('proxies:')
    })
  })

  it('导入失败显示屏 04 的错误态并可重试', async () => {
    mockApi(routes({ importStatus: 400 }), m2Meta())
    await openGuide()

    fireEvent.change(await screen.findByLabelText('订阅地址'), {
      target: { value: 'https://example.com/sub' },
    })
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))

    const error = await screen.findByTestId('guide-import-error')
    expect(error.textContent).toContain('订阅内容解析失败')
    // 失败后停留在第 1 步，不跳步
    expect(screen.getByTestId('guide-step-1')).toBeTruthy()
  })

  /**
   * P1：首检第 1 步与导入弹窗必须给出一致的标题、原因与就地出路。
   * 安全拒绝（目标指向内网）不提供重试，改给不经过网络的替代入口。
   */
  it('安全拒绝显示屏 04 的结构化提示：与弹窗同标题、无重试、可切到粘贴', async () => {
    mockApi(
      routes({
        importError: {
          status: 403,
          code: 'SUB_TARGET_BLOCKED',
          message: '订阅目标属于本机、内网或保留网段，已按安全策略拒绝',
        },
      }),
      m2Meta(),
    )
    await openGuide()

    fireEvent.change(await screen.findByLabelText('订阅地址'), {
      target: { value: 'https://example.com/sub' },
    })
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))

    const failure = await screen.findByTestId('guide-import-error')
    expect(failure.getAttribute('data-failure-code')).toBe('SUB_TARGET_BLOCKED')
    expect(failure.getAttribute('data-failure-severity')).toBe('blocked')
    // 与导入弹窗的标题一致（同一个分类来源）。
    expect(failure.textContent).toContain('订阅目标被安全策略拒绝')
    expect(within(failure).queryByRole('button', { name: '重试' })).toBeNull()
    expect(within(failure).getByRole('button', { name: '改用粘贴内容' })).toBeTruthy()
    expect(within(failure).getByRole('button', { name: '改用本地文件' })).toBeTruthy()

    // 就地出路：切到粘贴方式，失败卡片消失且仍停留在第 1 步。
    fireEvent.click(within(failure).getByRole('button', { name: '改用粘贴内容' }))
    expect(await screen.findByLabelText('订阅内容')).toBeTruthy()
    expect(screen.queryByTestId('guide-import-error')).toBeNull()
    expect(screen.getByTestId('guide-step-1')).toBeTruthy()
  })

  it('内核不可用显示屏 07 的异常态，重试后仍如实保持', async () => {
    mockApi(routes(), m1Meta({ counts: { subscriptions: 1, nodes: 2, runs: 0 } }))
    await openGuide()

    // 已有节点时可跳过导入直达第 2 步
    fireEvent.click(await screen.findByRole('button', { name: '跳到检查' }))
    await screen.findByTestId('guide-step-2')

    const panel = await screen.findByTestId('guide-kernel-unavailable')
    expect(panel.textContent).toContain('内核不可用')
    expect(panel.textContent).toContain('checks=false')
    // PRD 异常场景：给出去运行参数修复的出口，而不是只能反复重试
    expect(within(panel).getByRole('button', { name: '去运行参数修复' })).toBeTruthy()

    fireEvent.click(within(panel).getByRole('button', { name: '重试' }))
    // 能力仍为 false：面板保持，不伪造可检查状态
    await waitFor(() => {
      expect(screen.getByTestId('guide-kernel-unavailable')).toBeTruthy()
    })
  })

  it('零候选时主操作去评分门槛页，引导记 skipped 并保留入口条', async () => {
    mockApi(
      routes({ recommendations: zeroCandidatePayload() }),
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 0 } }),
    )
    await openGuide()

    fireEvent.change(await screen.findByLabelText('订阅地址'), {
      target: { value: 'https://example.com/sub' },
    })
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))
    await screen.findByTestId('guide-step-2')
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))

    const empty = await screen.findByTestId('guide-zero-candidates')
    expect(empty.textContent).toContain('当前门槛下没有可用节点')
    expect(empty.textContent).toContain('没有节点同时满足今天的门槛')
    expect(within(empty).getByRole('button', { name: '放宽门槛再看' })).toBeTruthy()
    // 不显示 0 行表格，也不显示「看全部推荐」
    expect(within(empty).queryByRole('button', { name: '看全部推荐' })).toBeNull()

    fireEvent.click(within(empty).getByRole('button', { name: '放宽门槛再看' }))
    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBe('skipped')
    // 真实导航到 /settings/scoring：评分与推荐卡片标题唯一
    expect(await screen.findByText('门槛即时生效；权重合计必须为 100')).toBeTruthy()
    // skipped 时概览入口条仍然保留：回到概览可直接看到续做入口
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBe('skipped')
    const nav = screen.getByRole('navigation', { name: '主导航' })
    fireEvent.click(within(nav).getByRole('link', { name: /概览/ }))
    expect(await screen.findByTestId('first-run-entry-bar')).toBeTruthy()
  })
})

describe('首检引导交互完备性', () => {
  /** 走到第 2 步并点「开始检查」，返回 mockApi 句柄供断言请求。 */
  async function startGuideCheck(list: MockRoute[], meta = m2Meta()) {
    const api = mockApi(list, meta)
    await openGuide()
    fireEvent.change(await screen.findByLabelText('订阅地址'), {
      target: { value: 'https://example.com/sub' },
    })
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))
    await screen.findByTestId('guide-step-2')
    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))
    return api
  }

  it('按 Esc 关闭向导（Esc 是 PRD 明确的关闭路径之一）', async () => {
    mockApi(routes(), m2Meta())
    await openGuide()
    expect(await screen.findByTestId('guide-step-1')).toBeTruthy()

    fireEvent.keyDown(window, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())
  })

  /**
   * 回归（final-ui-backdrop-and-scheduler-label ①）：PRD 明确要求点击首检
   * 遮罩空白处**不**关闭向导——误触遮罩会丢掉导入进度。卡内明确的关闭按钮
   * 与 Esc 仍按既有路径关闭；关闭按钮内部点击不因冒泡被误判成遮罩点击。
   */
  it('点击遮罩空白处不关闭向导；卡内关闭按钮仍可关闭', async () => {
    mockApi(routes(), m2Meta())
    await openGuide()
    expect(await screen.findByTestId('guide-step-1')).toBeTruthy()

    const backdrop = document.querySelector('.app-dialog__backdrop')
    expect(backdrop).toBeTruthy()
    fireEvent.click(backdrop as Element)
    expect(screen.queryByTestId('first-run-guide')).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: '关闭首检引导' }))
    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())
  })

  it('标题与步骤标签采用 PRD/原型口径，第三步为「看推荐结论」', async () => {
    mockApi(routes(), m2Meta())
    await openGuide()
    expect(await screen.findByTestId('guide-step-1')).toBeTruthy()

    expect(screen.getByText('第一次检查，三步搞定')).toBeTruthy()
    expect(screen.getByRole('dialog', { name: '第一次检查，三步搞定' })).toBeTruthy()
    const steps = screen.getByRole('list', { name: '首检步骤' })
    expect(within(steps).getByText('看推荐结论')).toBeTruthy()
    expect(within(steps).queryByText('查看结果')).toBeNull()
    fireEvent.click(document.querySelector('.app-dialog__backdrop') as Element)
    expect(screen.queryByTestId('first-run-guide')).toBeTruthy()
  })

  it('检查进行中显示剩余时间与「中止检查」入口', async () => {
    await startGuideCheck(routes({ events: hangingStream(runningJob()) }))

    await screen.findByTestId('guide-check-running')
    // 剩余时间来自已回填节点的耗时估算；没有样本时也必须如实说明，而不是消失
    expect(screen.getByTestId('guide-eta').textContent).toContain('剩余')
    expect(screen.getByRole('progressbar', { name: '检查进度' })).toBeTruthy()
    expect(screen.getByRole('button', { name: '中止检查' })).toBeTruthy()
  })

  it('中止后留在第 2 步：明确已中止、保留 runId/已完成结果、按实际完成数计分母、可重新发起', async () => {
    const partial = [OK_RESULT, BLOCKED_RESULT]
    const api = await startGuideCheck(
      routes({
        events: hangingStream(runningJob({ total: 5 })),
        cancelJob: canceledJob(partial, 5),
        runTotal: 5,
      }),
    )

    await screen.findByTestId('guide-check-running')
    fireEvent.click(screen.getByRole('button', { name: '中止检查' }))
    const confirm = await screen.findByTestId('guide-cancel-confirm')
    fireEvent.click(within(confirm).getByRole('button', { name: '确认中止' }))

    await waitFor(() =>
      expect(
        api.calls.some(
          (call) =>
            call.method === 'POST' &&
            call.url.pathname === '/api/v1/runs/run_guide_1/cancel',
        ),
      ).toBe(true),
    )

    // 关键：仍然留在第 2 步，不伪装成第 3 步「完成」
    expect(screen.getByTestId('guide-step-2')).toBeTruthy()
    expect(screen.queryByTestId('guide-step-3')).toBeNull()
    const aborted = await screen.findByTestId('guide-aborted')
    expect(aborted.textContent).toContain('检查已中止')
    expect(aborted.textContent).toContain('已完成的节点结果会保留，不会当成全部结论')
    // 实际分母：已完成 2 / 共 5，通过率分母为实际完成的 2 个节点
    expect(aborted.textContent).toContain('已完成 2 / 共 5 个节点')
    expect(aborted.textContent).toContain('正常 1 / 已完成 2')
    expect(aborted.textContent).toContain('50%')
    expect(aborted.textContent).toContain('实际完成的 2 个节点')
    // 报告来源不丢：本次运行编号仍是 run_guide_1
    expect(aborted.textContent).toContain('run_guide_1')
    // 已完成节点结果保留
    expect(aborted.textContent).toContain('香港-01')
    expect(aborted.textContent).toContain('日本-02')

    // 重新发起：新建一次运行，回到检查中视图
    fireEvent.click(within(aborted).getByRole('button', { name: '重新发起' }))
    await screen.findByTestId('guide-check-running')
    const created = api.calls.filter(
      (call) => call.method === 'POST' && call.url.pathname === '/api/v1/runs',
    )
    expect(created).toHaveLength(2)
    expect(screen.queryByTestId('guide-aborted')).toBeNull()
  })

  it('第 3 步展示候选门槛与 Top 3（来自真实推荐报告）', async () => {
    await startGuideCheck(routes(), m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 0 } }))

    await screen.findByTestId('guide-step-3')
    const top3 = await screen.findByTestId('guide-top3')
    expect(top3.textContent).toContain('Top 3')
    expect(top3.textContent).toContain('纯净度 ≥ 70')
    expect(top3.textContent).toContain('速度 ≥ 2 Mbps')
    expect(top3.textContent).toContain('延迟 ≤ 300ms')
    expect(within(top3).getByText('香港-01')).toBeTruthy()
    expect(within(top3).queryByText('日本-02')).toBeNull()
  })

  it('候选多于 3 个时只列前 3，并注明其余在推荐页完整列表', async () => {
    await startGuideCheck(
      routes({ recommendations: fourEligiblePayload() }),
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 0 } }),
    )

    const top3 = await screen.findByTestId('guide-top3')
    expect(within(top3).getAllByRole('listitem')).toHaveLength(3)
    expect(top3.textContent).toContain('其余 1 个在推荐页完整列表')
    expect(within(top3).queryByText('候选-04')).toBeNull()
  })
})

describe('第 2 步：范围、检查项、测速档与动态预估', () => {
  it('默认全部可用节点按 49 个节点口径预估 2–3 分钟、0 MB', async () => {
    await openStep2(routes({ nodes: SCOPE_NODES, subscriptions: [TEST_SUBSCRIPTION, SUBSCRIPTION_2] }))

    expect(screen.getByTestId('guide-scope-summary').textContent).toContain('共 49 个节点')
    const estimate = screen.getByTestId('guide-estimate')
    expect(estimate.textContent).toContain('预计 2–3 分钟')
    expect(estimate.textContent).toContain('约 0 MB')
    expect(screen.getByText(/测速未勾选 · 不产生下载流量/)).toBeTruthy()
    // 范围与检查项都是 PRD 指定的控件
    const scope = screen.getByRole('radiogroup', { name: '检查范围' })
    expect(within(scope).getByRole('radio', { name: '全部可用节点' })).toBeTruthy()
    expect(within(scope).getByRole('radio', { name: '按订阅' })).toBeTruthy()
    expect(within(scope).getByRole('radio', { name: '按地区' })).toBeTruthy()
    expect(screen.getByRole('checkbox', { name: 'AI 服务' })).toBeTruthy()
    expect(screen.getByRole('checkbox', { name: '流媒体' })).toBeTruthy()
    expect(screen.getByRole('checkbox', { name: '纯净度' })).toBeTruthy()
  })

  it('勾选测速后出现 10/25/50 MB 三档，时长与流量随档位实时重算', async () => {
    await openStep2(routes({ nodes: SCOPE_NODES, subscriptions: [TEST_SUBSCRIPTION, SUBSCRIPTION_2] }))

    fireEvent.click(screen.getByRole('checkbox', { name: '测速' }))
    const volume = await screen.findByRole('radiogroup', { name: '单节点下载量' })
    expect(within(volume).getByRole('radio', { name: '10 MB' })).toBeTruthy()
    expect(within(volume).getByRole('radio', { name: '25 MB' })).toBeTruthy()
    expect(within(volume).getByRole('radio', { name: '50 MB' })).toBeTruthy()

    let estimate = screen.getByTestId('guide-estimate')
    // 含测速的 PRD 基准是 49 个节点 4–6 分钟；流量 = 49 × 10 MB
    expect(estimate.textContent).toContain('预计 4–6 分钟')
    expect(estimate.textContent).toContain('约 490 MB')
    expect(screen.getByText(/按 49 个节点 × 10 MB 计/)).toBeTruthy()

    fireEvent.click(within(volume).getByRole('radio', { name: '25 MB' }))
    estimate = screen.getByTestId('guide-estimate')
    expect(estimate.textContent).toContain('约 1.2 GB')

    fireEvent.click(within(volume).getByRole('radio', { name: '50 MB' }))
    estimate = screen.getByTestId('guide-estimate')
    expect(estimate.textContent).toContain('约 2.4 GB')
  })

  it('按订阅切换真实订阅后节点数与预估同步变化，并按 scope 发起', async () => {
    const api = await openStep2(
      routes({ nodes: SCOPE_NODES, subscriptions: [TEST_SUBSCRIPTION, SUBSCRIPTION_2] }),
    )

    fireEvent.click(screen.getByRole('radio', { name: '按订阅' }))
    const select = (await screen.findByLabelText('选择订阅')) as HTMLSelectElement
    // 默认第一个订阅：30 个节点
    expect(select.value).toBe(TEST_SUBSCRIPTION.id)
    expect(screen.getByTestId('guide-scope-summary').textContent).toContain('共 30 个节点')
    expect(screen.getByTestId('guide-estimate').textContent).toContain('预计 2–3 分钟')

    fireEvent.change(select, { target: { value: SUBSCRIPTION_2.id } })
    expect(screen.getByTestId('guide-scope-summary').textContent).toContain('共 19 个节点')

    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))
    await waitFor(() => {
      const created = api.calls.find(
        (call) => call.method === 'POST' && call.url.pathname === '/api/v1/runs',
      )
      expect(created?.body).toMatchObject({
        scope: { kind: 'subscription', subscriptionId: SUBSCRIPTION_2.id },
      })
    })
  })

  it('按地区多选真实地区后节点数变化，并发起 region scope（含测速档位）', async () => {
    const api = await openStep2(
      routes({ nodes: SCOPE_NODES, subscriptions: [TEST_SUBSCRIPTION, SUBSCRIPTION_2] }),
    )

    fireEvent.click(screen.getByRole('radio', { name: '按地区' }))
    const regions = await screen.findByRole('group', { name: '选择地区' })
    // 地区来自真实节点；数量随节点集合计算
    const hk = within(regions).getByRole('checkbox', { name: /HK/ })
    const jp = within(regions).getByRole('checkbox', { name: /JP/ })
    expect(hk).toBeTruthy()
    expect(jp).toBeTruthy()

    fireEvent.click(jp)
    expect(screen.getByTestId('guide-scope-summary').textContent).toContain('共 19 个节点')

    fireEvent.click(screen.getByRole('checkbox', { name: '测速' }))
    fireEvent.click(within(screen.getByRole('radiogroup', { name: '单节点下载量' })).getByRole('radio', { name: '25 MB' }))

    fireEvent.click(screen.getByRole('button', { name: /开始检查/ }))
    await waitFor(() => {
      const created = api.calls.find(
        (call) => call.method === 'POST' && call.url.pathname === '/api/v1/runs',
      )
      expect(created?.body).toEqual({
        scope: { kind: 'region', regions: ['JP'] },
        speedTest: true,
        checkItems: ['ai', 'streaming', 'purity', 'speed'],
        speedVolumeMB: 25,
        runMode: 'incremental',
      })
    })
  })

  it('200+ 节点的预览列表有界滚动且可键盘聚焦，不撑破向导', async () => {
    await openStep2(routes({ nodes: MANY_NODES }))

    expect(screen.getByTestId('guide-scope-summary').textContent).toContain('共 220 个节点')
    const list = screen.getByRole('list', { name: '本次范围节点预览' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(220)
    expect(list.getAttribute('tabindex')).toBe('0')
    expect(list.style.overflowY).toBe('auto')
    expect(list.style.maxHeight).not.toBe('')
    // 向导卡本身仍是有界容器（class 承载 max-height + overflow）
    expect(screen.getByRole('dialog', { name: '第一次检查，三步搞定' }).className).toContain(
      'app-guide',
    )
  })
})

describe('回归：导入成功后第 2 步立即看到新节点（first-run-import-query-refresh）', () => {
  /**
   * 复现路径（审查截图 05/06 的确定性等价场景）：
   * 1. 首开应用时 FirstRunGuide 的 useAllNodes({}, true) 随向导挂载立即发起
   *    （enabled 恒为 true），引擎此时还没有节点 → 「空列表」进缓存；
   * 2. 第 1 步本地导入成功，引擎返回 5 个合成节点并进入第 2 步；
   * 3. 同一个已挂载向导不卸载、不重载——第 2 步必须立即显示新节点，
   *    开始检查按钮可用；不能停留在「还没有可检查的节点」，也不能
   *    等窗口重载才恢复。
   *
   * 修复前根因：导入后的 useInvalidateCatalog 只失效 ['catalog','nodes']
   * 前缀，而 useAllNodes 的查询键是 ['catalog','nodes-all',query]——
   * 两者不是相同前缀，空缓存永不刷新。
   */
  it('节点查询先挂载且缓存为空 → 导入成功 → 第 2 步立即显示 5 个新节点', async () => {
    let imported = false
    const api = mockApi(
      [
        // 状态化节点路由：导入前引擎无节点（空列表进缓存），导入后有 5 个。
        // 必须排在 routes() 的固定节点路由之前（mock 路由先到先得）。
        {
          method: 'GET',
          path: '/api/v1/nodes',
          respond: () =>
            imported
              ? json({
                  items: IMPORTED_NODES,
                  total: IMPORTED_NODES.length,
                  matched: IMPORTED_NODES.length,
                })
              : json({ items: [], total: 0, matched: 0 }),
        },
        // 状态化导入路由：成功即把引擎侧状态切到「已有 5 个节点」，
        // 之后任何一次 /api/v1/nodes 重拉都应看到新节点。
        {
          method: 'POST',
          path: '/api/v1/subscriptions',
          respond: () => {
            imported = true
            return json({
              subscription: TEST_SUBSCRIPTION,
              imported: IMPORTED_NODES.length,
              duplicated: 0,
              sourceCount: IMPORTED_NODES.length,
              skipped: 0,
              parsedDuplicates: 0,
              storedDuplicates: 0,
              accountingDegraded: false,
              sourceKinds: { ss: 3, vmess: 1, trojan: 1 },
              issues: [],
              nodes: IMPORTED_NODES,
              parsedKinds: { ss: 3, vmess: 1, trojan: 1 },
              source: { kind: 'url', url: 'https://example.com/sub' },
            })
          },
        },
        ...routes(),
      ],
      m2Meta(),
    )
    await openGuide()

    // 第 1 步：此刻全量节点查询已经挂载并把空列表写入缓存。
    expect(await screen.findByTestId('guide-step-1')).toBeTruthy()
    fireEvent.change(screen.getByLabelText('订阅地址'), {
      target: { value: 'https://example.com/sub?token=abc' },
    })
    fireEvent.click(screen.getByRole('button', { name: '开始导入' }))

    // 导入成功（引擎返回 5 个合成节点）并进入第 2 步。
    await screen.findByTestId('guide-step-2')
    const importedCall = api.calls.find(
      (call) => call.method === 'POST' && call.url.pathname === '/api/v1/subscriptions',
    )
    expect(importedCall).toBeTruthy()

    // 同一已挂载向导内，第 2 步立即列出全部 5 个新节点。
    const list = await screen.findByRole('list', { name: '本次范围节点预览' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(5)
    expect(screen.getByText('香港-01')).toBeTruthy()
    expect(screen.getByText('德国-05')).toBeTruthy()
    // 不再停留在空态，开始检查按钮可用（默认全部 5 个）。
    expect(screen.queryByText('还没有可检查的节点')).toBeNull()
    const startButton = screen.getByRole('button', { name: /开始检查/ })
    expect(startButton.textContent).toContain('5')
    expect((startButton as HTMLButtonElement).disabled).toBe(false)
  })
})
