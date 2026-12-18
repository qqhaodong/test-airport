import { beforeEach, describe, expect, it, vi } from 'vitest'
import { StrictMode } from 'react'
import { cleanup, fireEvent, render, screen, waitFor, within, act } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import type { ImportSubscriptionRequest, ProxyNode, RunEvent, RunJob, SettingsResponse } from '@ipcheck/contracts'
import { ApiTimeoutError } from '../api/client'
import {
  clearGuideState,
  installBridge,
  m2Meta,
  m4Meta,
  makeNode,
  renderRoute,
  resetHarness,
  setGuideState,
  TEST_CONFIG,
  TEST_SUBSCRIPTION,
} from '../test/harness'
import { AppRoutes } from '../app/App'
import { AppProviders } from '../app/providers'
import { readGuideState } from '../lib/guide'
import { resetGuideSession } from './guide-session'
import { apiError, json, mockApi } from '../test/api-mock'
import type { MockApiHandle, MockRequest, MockRoute } from '../test/api-mock'

/**
 * 首检引导（全窗改版）的页面级测试：导入 → 检查 → 系统。
 *
 * 只替换 HTTP（含 SSE），引导内部状态机、批量导入与事件流解析都是真实实现。
 * 所有订阅地址、token、节点与报告都是 example.com 合成夹具，不对应任何真实订阅。
 */

const TOKEN = 'synthetic-token-9b1e'

const NODES: ProxyNode[] = [
  makeNode({ id: 'node-hk', name: '香港-01', host: 'hk1.example.com', port: 8388 }),
  makeNode({ id: 'node-jp', name: '日本-02', protocol: 'vmess', host: 'jp.example.com', port: 443 }),
]

const DEFAULT_RUN_BODY = {
  scope: { kind: 'all' },
  speedTest: false,
  checkItems: ['ai', 'streaming', 'purity'],
  speedVolumeMB: 10,
  runMode: 'incremental',
}

const OK_RESULT: RunJob['results'][number] = {
  nodeId: 'node-hk',
  nodeName: '香港-01',
  protocol: 'ss',
  status: 'ok',
  exitIp: { status: 'ok', latencyMs: 120, ip: '203.0.113.7', httpStatus: 200 },
  durationMs: 900,
}

const UNKNOWN_RESULT: RunJob['results'][number] = {
  nodeId: 'node-jp',
  nodeName: '日本-02',
  protocol: 'vmess',
  status: 'unknown',
  error: '内核未安装',
  durationMs: 12,
}

function runningJob(overrides: Partial<RunJob> = {}): RunJob {
  return {
    id: 'run_guide_1',
    status: 'running',
    createdAt: '2026-11-30T07:00:00+08:00',
    startedAt: '2026-11-30T07:00:00+08:00',
    total: 2,
    completed: 0,
    results: [],
    speedTest: false,
    ...overrides,
  }
}

function terminalJob(status: RunJob['status'], results: RunJob['results'], total = 2): RunJob {
  return {
    ...runningJob(),
    status,
    total,
    completed: results.length,
    finishedAt: '2026-11-30T07:00:04+08:00',
    results,
  }
}

const DONE_JOB = terminalJob('done', [OK_RESULT, UNKNOWN_RESULT])

function sseFrame(event: RunEvent): string {
  return `id: ${event.id}\nevent: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`
}

function sseBody(events: RunEvent[]): Response {
  const encoder = new TextEncoder()
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(encoder.encode('retry: 1000\n\n'))
      for (const event of events) controller.enqueue(encoder.encode(sseFrame(event)))
      controller.close()
    },
  })
  return new Response(stream, { status: 200, headers: { 'Content-Type': 'text/event-stream' } })
}

/** 测试手里握着的事件流：不推就一直挂着，用来验证「回报前 / 回报后」与竞态。 */
interface ControlledStream {
  push: (event: RunEvent) => void
}

function controlledStream(): { stream: ControlledStream; response: Response } {
  const encoder = new TextEncoder()
  let controller: ReadableStreamDefaultController<Uint8Array> | null = null
  const body = new ReadableStream<Uint8Array>({
    start(value) {
      controller = value
    },
  })
  return {
    stream: { push: (event) => controller?.enqueue(encoder.encode(sseFrame(event))) },
    response: new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } }),
  }
}

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((done) => {
    resolve = done
  })
  return { promise, resolve }
}

/** 单来源导入的成功响应：订阅名按引擎口径（链接 = 主机，文件 = 传入名称）。 */
function importOk(body: ImportSubscriptionRequest | undefined, nodes: ProxyNode[] = NODES): Response {
  const name =
    body?.kind === 'url' && body.url
      ? new URL(body.url).host
      : body?.kind === 'file'
        ? (body.name ?? '文件导入')
        : '粘贴导入'
  return json(
    {
      subscription: { ...TEST_SUBSCRIPTION, id: `sub-${name}`, name },
      imported: nodes.length,
      duplicated: 0,
      sourceCount: nodes.length,
      skipped: 0,
      parsedDuplicates: 0,
      storedDuplicates: 0,
      accountingDegraded: false,
      sourceKinds: { ss: nodes.length },
      issues: [],
      nodes,
      parsedKinds: { ss: nodes.length },
      source: { kind: body?.kind ?? 'url' },
    },
    201,
  )
}

function recommendationsPayload(runId: string, eligible: boolean) {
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
    runId,
    report: {
      generatedAt: '2026-11-30T07:00:05+08:00',
      runId,
      thresholds: { aiMinAvailable: 2, aiTotal: 3, maxLatencyMs: 300, minPurity: 70, minSpeedMbps: 2 },
      evaluated: 2,
      eligible: eligible ? 1 : 0,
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
          eligible,
          reasons: eligible ? [] : ['延迟 400ms 未达到门槛 300ms'],
        },
      ],
      nonCandidates: [],
      explain: [],
    },
  }
}

interface RouteOptions {
  /** 节点目录：传函数可模拟「导入后才有节点」。 */
  nodes?: ProxyNode[] | (() => ProxyNode[])
  importResponder?: (request: MockRequest) => Response | Promise<Response>
  createRun?: (request: MockRequest) => Response | Promise<Response>
  events?: (request: MockRequest) => Response | Promise<Response>
  getRun?: (request: MockRequest) => Response | Promise<Response>
  cancel?: (request: MockRequest) => Response | Promise<Response>
  recommendations?: unknown
}

function routes(options: RouteOptions = {}): MockRoute[] {
  // 有状态的合成引擎：任意一次导入成功后，节点目录里就有节点（与真实引擎一致）。
  const state = { imported: false }
  const nodesOf = () => {
    const base = typeof options.nodes === 'function' ? options.nodes() : (options.nodes ?? NODES)
    return state.imported && base.length === 0 ? NODES : base
  }
  return [
    {
      method: 'GET',
      path: '/api/v1/subscriptions',
      respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }),
    },
    {
      method: 'GET',
      path: '/api/v1/nodes',
      respond: () => {
        const items = nodesOf()
        return json({ items, total: items.length, matched: items.length })
      },
    },
    {
      method: 'GET',
      path: '/api/v1/nodes/latest-results',
      respond: () => json({ generatedAt: '2026-11-30T07:00:00Z', results: {}, configStale: {} }),
    },
    { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
    {
      method: 'POST',
      path: '/api/v1/subscriptions',
      respond: async (request) => {
        const response = options.importResponder
          ? await options.importResponder(request)
          : importOk(request.body as ImportSubscriptionRequest)
        if (response.status < 300) state.imported = true
        return response
      },
    },
    {
      method: 'POST',
      path: '/api/v1/runs',
      respond: (request) => (options.createRun ? options.createRun(request) : json(runningJob(), 202)),
    },
    {
      method: 'POST',
      path: /^\/api\/v1\/runs\/[^/]+\/cancel$/,
      respond: (request) =>
        options.cancel ? options.cancel(request) : json(terminalJob('canceled', []), 202),
    },
    {
      method: 'GET',
      path: /^\/api\/v1\/runs\/[^/]+\/events$/,
      respond: (request) =>
        options.events
          ? options.events(request)
          : sseBody([
              { id: 1, type: 'started', job: runningJob() },
              { id: 2, type: 'finished', job: DONE_JOB },
            ]),
    },
    {
      method: 'GET',
      path: /^\/api\/v1\/runs\/[^/]+$/,
      respond: (request) => (options.getRun ? options.getRun(request) : json(DONE_JOB)),
    },
    {
      method: 'GET',
      path: '/api/v1/recommendations',
      respond: () =>
        json(options.recommendations ?? recommendationsPayload('run_guide_1', true)),
    },
  ]
}

function calls(api: MockApiHandle, method: string, path: string | RegExp): MockRequest[] {
  return api.calls.filter(
    (call) =>
      call.method === method &&
      (typeof path === 'string' ? call.url.pathname === path : path.test(call.url.pathname)),
  )
}

/** 首次启动：未完成态自动打开全窗引导。 */
async function openFirstRun(list: MockRoute[], meta = m2Meta()) {
  const api = mockApi(list, meta)
  clearGuideState()
  renderRoute('/overview')
  await screen.findByTestId('first-run-guide')
  return api
}

function guide(): HTMLElement {
  return screen.getByTestId('first-run-guide')
}

/** 批次进行中 antd 会给按钮加上 loading 图标（可访问名多出「loading」），按包含匹配。 */
function nextButton(): HTMLButtonElement {
  return within(guide()).getByRole('button', { name: /下一步/ }) as HTMLButtonElement
}

/**
 * 等本批导入彻底收尾（汇总先于解锁出现，中间仍处于锁定态）。
 * 任一非主要动作按钮（关闭窗口或暂缓）只在批次执行期间禁用，是最直接的解锁信号（antd 的 loading 图标有退场动画，
 * jsdom 里不会结束，不能拿它判断）。
 */
async function waitForImportIdle() {
  await waitFor(() => {
    expect(within(guide()).queryByTestId('guide-import-progress')).toBeNull()
    // 任一非主要动作按钮解锁即可
    const closeButton = within(guide()).queryByRole('button', { name: /关闭窗口/ }) as HTMLButtonElement | null
    const deferButton = within(guide()).queryByRole('button', { name: /暂缓/ }) as HTMLButtonElement | null
    const unlockedButton = closeButton || deferButton
    expect(unlockedButton).toBeTruthy()
    expect(unlockedButton!.disabled).toBe(false)
  })
}

function urlInput(index: number): HTMLInputElement {
  return within(guide()).getByLabelText(`订阅链接 ${index}`) as HTMLInputElement
}

function setUrl(index: number, value: string) {
  fireEvent.change(urlInput(index), { target: { value } })
}

/** 点击"下一步"并在范围确认屏点击"开始体检"，完成导入到检查的流程 */
async function proceedToCheck() {
  fireEvent.click(nextButton())
  // 等待导入完成和节点刷新，然后范围确认屏出现
  await waitFor(
    () => {
      const confirmScreen = screen.queryByTestId('guide-scope-confirm')
      if (!confirmScreen) {
        throw new Error('Scope confirm screen not visible yet')
      }
    },
    { timeout: 5000 },
  )
  // 等待一个宏任务，让 React 完成渲染提交（waitFor 在 mutation 之后立即 resolve，
  // 此时按钮可能还是上一次渲染的孤立节点，click 不会触发 onClick）
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0))
  })
  const startButton = screen.getByRole('button', { name: /开始体检/ })
  fireEvent.click(startButton)
}

beforeEach(() => {
  resetHarness()
  installBridge()
})

describe('全窗容器：首次自动打开、背景隔离、没有跳过', () => {
  it('不透明全窗覆盖标题区、侧栏与主面板，背景 inert 且对读屏隐藏', async () => {
    await openFirstRun(routes({ nodes: [] }))

    const overlay = guide()
    for (const selector of ['.app-skip-link', '.app-titlebar', '.app-body']) {
      const region = document.querySelector(selector)
      expect(region, selector).toBeTruthy()
      expect(region?.hasAttribute('inert'), `${selector} inert`).toBe(true)
      expect(region?.getAttribute('aria-hidden'), `${selector} aria-hidden`).toBe('true')
      // 引导自身不在任何 inert 区域里，否则它也会跟着失去交互。
      expect(region?.contains(overlay)).toBe(false)
    }
    expect(overlay.closest('[inert]')).toBeNull()
  })

  it('居中标题「开始前导入节点」，旧标题与副标题移除；打开后焦点在标题上', async () => {
    await openFirstRun(routes({ nodes: [] }))

    const dialog = screen.getByRole('dialog', { name: '开始前导入节点' })
    expect(dialog.getAttribute('aria-modal')).toBe('true')
    const heading = within(dialog).getByRole('heading', { name: '开始前导入节点' })
    await waitFor(() => expect(document.activeElement).toBe(heading))
    expect(screen.queryByText('第一次检查，三步搞定')).toBeNull()
    expect(screen.queryByText(/第 1 步 \/ 共 3 步/)).toBeNull()
    // 显示名称字段取消
    expect(within(dialog).queryByLabelText('显示名称')).toBeNull()
  })

  it('遮罩点击、Esc 与右上角都不能跳过，状态保持未完成；有暂缓和关闭窗口入口', async () => {
    await openFirstRun(routes({ nodes: [] }))

    // 有暂缓和关闭窗口按钮，但没有直接跳过
    expect(within(guide()).getByRole('button', { name: /暂缓/ })).toBeTruthy()
    expect(within(guide()).getByRole('button', { name: /关闭窗口/ })).toBeTruthy()
    expect(within(guide()).queryByRole('button', { name: /跳过/ })).toBeNull()
    fireEvent.click(guide())
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(screen.getByTestId('first-run-guide')).toBeTruthy()
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBeNull()
  })

  it('步骤条：导入 / 检查 / 系统三段，当前步 aria-current，步骤不可点击', async () => {
    await openFirstRun(routes({ nodes: [] }))

    const steps = within(guide()).getByRole('group', { name: '首检步骤' })
    const items = steps.querySelectorAll('.ant-steps-item')
    expect(items).toHaveLength(3)
    expect(Array.from(items).map((item) => item.querySelector('.ant-steps-item-title')?.textContent)).toEqual([
      '导入',
      '检查',
      '系统',
    ])
    expect(items[0]?.getAttribute('aria-current')).toBe('step')
    expect(items[1]?.getAttribute('aria-current')).toBeNull()
    // 不可点击：没有按钮语义、不可聚焦
    expect(within(steps).queryAllByRole('button')).toHaveLength(0)
    expect(steps.querySelectorAll('[tabindex]')).toHaveLength(0)
  })

  it('已跳过 / 已完成 / 不再提示的历史状态不自动打开', async () => {
    for (const state of ['skipped', 'completed', 'dismissed'] as const) {
      resetHarness()
      installBridge()
      mockApi(routes(), m2Meta())
      setGuideState(state)
      const { unmount } = renderRoute('/overview')
      await screen.findByRole('heading', { level: 1, name: '概览' })
      expect(screen.queryByTestId('first-run-guide'), state).toBeNull()
      unmount()
    }
  })
})

describe('导入：三种方式、草稿保留与单来源批量提交', () => {
  it('导入响应丢失后重试沿用请求编号，编辑链接后换编号', async () => {
    let attempts = 0
    const api = await openFirstRun(routes({
      nodes: [],
      importResponder: () => {
        attempts += 1
        if (attempts === 1) throw new TypeError('连接断开')
        return apiError(502, 'SUB_FETCH_STATUS', '订阅暂不可用')
      },
    }))
    setUrl(1, 'https://a.example.com/sub')
    fireEvent.click(nextButton())
    const row = await within(guide()).findByTestId('guide-url-row')
    await within(row).findByTestId('guide-item-failure')
    await waitForImportIdle()
    const first = calls(api, 'POST', '/api/v1/subscriptions')[0]?.body as ImportSubscriptionRequest
    expect(first.clientRequestId).toMatch(/^[0-9a-f-]{36}$/i)
    fireEvent.click(within(row).getByRole('button', { name: '重试' }))
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(2))
    await waitForImportIdle()
    const retry = calls(api, 'POST', '/api/v1/subscriptions')[1]?.body as ImportSubscriptionRequest
    expect(retry.clientRequestId).toBe(first.clientRequestId)
    setUrl(1, 'https://a.example.com/changed')
    fireEvent.click(nextButton())
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(3))
    const edited = calls(api, 'POST', '/api/v1/subscriptions')[2]?.body as ImportSubscriptionRequest
    expect(edited.clientRequestId).toMatch(/^[0-9a-f-]{36}$/i)
    expect(edited.clientRequestId).not.toBe(first.clientRequestId)
  })

  it('系统代理解析不可用时自动改用直连并换新请求编号，用户无需选择', async () => {
    const api = await openFirstRun(routes({
      nodes: [],
      importResponder: (request) => {
        const body = request.body as ImportSubscriptionRequest
        if (body.kind === 'url' && body.networkMode === 'direct') return importOk(body)
        return apiError(503, 'SUB_NETWORK_CAPABILITY_UNAVAILABLE', '系统代理解析服务不可用')
      },
    }))
    setUrl(1, 'https://a.example.com/sub?token=synthetic-secret')
    fireEvent.click(nextButton())
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(2))
    const [first, second] = calls(api, 'POST', '/api/v1/subscriptions').map(
      (call) => call.body as ImportSubscriptionRequest,
    )
    expect(first?.networkMode).toBeUndefined()
    expect(second?.networkMode).toBe('direct')
    expect(second?.clientRequestId).toMatch(/^[0-9a-f-]{36}$/i)
    expect(second?.clientRequestId).not.toBe(first?.clientRequestId)
    // 自动成功：进入范围确认屏，点击开始体检进入检查，不弹窗、不出现失败卡片，token 也不进界面。
    await waitFor(() => screen.getByTestId('guide-scope-confirm'))
    fireEvent.click(screen.getByRole('button', { name: /开始体检/ }))
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(1))
    expect(screen.queryByTestId('guide-skip-prompt')).toBeNull()
    expect(guide().textContent).not.toContain('synthetic-secret')
  })

  it('自动直连后仍失败且没有任何节点：不弹窗，停在导入页并显示失败', async () => {
    const api = await openFirstRun(routes({
      nodes: [],
      importResponder: () => apiError(503, 'SUB_NETWORK_CAPABILITY_UNAVAILABLE', '系统代理解析服务不可用'),
    }))
    setUrl(1, 'https://a.example.com/sub')
    fireEvent.click(nextButton())
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(2))
    await within(guide()).findByTestId('guide-item-failure')
    await waitForImportIdle()
    // 直连只自动尝试一次，不会无限重试。
    expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(2)
    expect(screen.queryByTestId('guide-skip-prompt')).toBeNull()
    expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(0)
  })

  it('部分导入失败但已有可检查节点：弹窗让用户选择重新编辑或略过继续', async () => {
    const api = await openFirstRun(routes({
      importResponder: (request) => {
        const body = request.body as ImportSubscriptionRequest
        if (body.kind === 'url' && (body.url ?? '').includes('bad')) {
          return apiError(502, 'SUB_FETCH_STATUS', '订阅暂不可用')
        }
        return importOk(body)
      },
    }))
    setUrl(1, 'https://good.example.com/sub')
    fireEvent.click(within(guide()).getByRole('button', { name: /添加链接/ }))
    setUrl(2, 'https://bad.example.com/sub')
    fireEvent.click(nextButton())
    await screen.findByTestId('guide-skip-prompt')
    expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(0)
    // 重新编辑：关闭弹窗，停在导入页。
    fireEvent.click(screen.getByRole('button', { name: '重新编辑' }))
    await waitFor(() => expect(screen.queryByTestId('guide-skip-prompt')).toBeNull())
    expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(0)
    // 再次点下一步：成功项不重复提交，失败项再失败后再次询问；这次选择略过。
    fireEvent.click(nextButton())
    await screen.findByTestId('guide-skip-prompt')
    fireEvent.click(screen.getByRole('button', { name: '略过失败项，继续检查' }))
    // 进入范围确认屏，点击开始体检
    await waitFor(() => screen.getByTestId('guide-scope-confirm'))
    fireEvent.click(screen.getByRole('button', { name: /开始体检/ }))
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(1))
    const subs = calls(api, 'POST', '/api/v1/subscriptions').map((call) => (call.body as { url?: string }).url ?? '')
    expect(subs.filter((url) => url.includes('good'))).toHaveLength(1)
  })

  it('粘贴导入失败重试沿用编号，修改内容后换编号', async () => {
    const api = await openFirstRun(routes({
      nodes: [],
      importResponder: () => apiError(502, 'SUB_FETCH_STATUS', '暂不可用'),
    }))
    fireEvent.click(within(guide()).getByRole('tab', { name: '粘贴内容' }))
    const input = within(guide()).getByLabelText('订阅内容')
    fireEvent.change(input, { target: { value: 'ss://first' } })
    fireEvent.click(nextButton())
    await within(guide()).findByTestId('guide-item-failure')
    await waitForImportIdle()
    fireEvent.click(within(guide()).getByRole('button', { name: '重试' }))
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(2))
    await waitForImportIdle()
    fireEvent.change(input, { target: { value: 'ss://second' } })
    fireEvent.click(nextButton())
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(3))
    const bodies = calls(api, 'POST', '/api/v1/subscriptions').map((call) => call.body as ImportSubscriptionRequest)
    expect(bodies[0]?.clientRequestId).toMatch(/^[0-9a-f-]{36}$/i)
    expect(bodies[1]?.clientRequestId).toBe(bodies[0]?.clientRequestId)
    expect(bodies[2]?.clientRequestId).not.toBe(bodies[0]?.clientRequestId)
  })

  it('本地文件导入响应丢失后重试沿用编号', async () => {
    let first = true
    const api = await openFirstRun(routes({
      nodes: [],
      importResponder: (request) => {
        if (first) {
          first = false
          throw new TypeError('连接断开')
        }
        return importOk(request.body as ImportSubscriptionRequest)
      },
    }))
    fireEvent.click(within(guide()).getByRole('tab', { name: '本地 YAML' }))
    const files = [new File(['proxies: []'], 'nodes.yaml')]
    fireEvent.change(within(guide()).getByLabelText('选择本地订阅文件'), { target: { files } })
    await waitFor(() => expect(within(guide()).queryByTestId('guide-file-reading')).toBeNull())
    fireEvent.click(nextButton())
    await within(guide()).findByTestId('guide-item-failure')
    await waitForImportIdle()
    fireEvent.click(within(guide()).getByRole('button', { name: '重试' }))
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(2))
    const bodies = calls(api, 'POST', '/api/v1/subscriptions').map((call) => call.body as ImportSubscriptionRequest)
    expect(bodies[0]?.clientRequestId).toMatch(/^[0-9a-f-]{36}$/i)
    expect(bodies[1]?.clientRequestId).toBe(bodies[0]?.clientRequestId)
  })
  it('三个标签等分；切换标签保留各自草稿', async () => {
    await openFirstRun(routes({ nodes: [] }))

    const tabs = within(guide()).getAllByRole('tab')
    expect(tabs.map((tab) => tab.textContent)).toEqual(['订阅链接', '粘贴内容', '本地 YAML'])

    setUrl(1, 'https://draft.example.com/sub')
    fireEvent.click(within(guide()).getByRole('tab', { name: '粘贴内容' }))
    fireEvent.change(within(guide()).getByLabelText('订阅内容'), {
      target: { value: 'ss://draft-content' },
    })
    fireEvent.click(within(guide()).getByRole('tab', { name: '本地 YAML' }))
    fireEvent.click(within(guide()).getByRole('tab', { name: '订阅链接' }))

    expect(urlInput(1).value).toBe('https://draft.example.com/sub')
    fireEvent.keyDown(tabs[0]!, { key: 'ArrowRight' })
    expect(document.activeElement).toBe(tabs[1])
    expect(tabs[1]?.getAttribute('aria-selected')).toBe('true')
    fireEvent.keyDown(tabs[1]!, { key: 'Home' })
    expect(document.activeElement).toBe(tabs[0])
    expect(tabs[0]?.getAttribute('aria-selected')).toBe('true')
    fireEvent.keyDown(tabs[0]!, { key: 'End' })
    expect(document.activeElement).toBe(tabs[2])
    expect(tabs[2]?.getAttribute('aria-selected')).toBe('true')
    fireEvent.keyDown(tabs[2]!, { key: 'ArrowLeft' })
    expect(document.activeElement).toBe(tabs[1])
    expect(tabs[1]?.getAttribute('aria-selected')).toBe('true')
    expect((within(guide()).getByLabelText('订阅内容') as HTMLTextAreaElement).value).toBe(
      'ss://draft-content',
    )
  })

  it('链接逐行添加、删除与校验：格式不合规与重复在行内说明，校验不过不提交', async () => {
    const api = await openFirstRun(routes({ nodes: [] }))

    fireEvent.click(within(guide()).getByRole('button', { name: '添加链接' }))
    fireEvent.click(within(guide()).getByRole('button', { name: '添加链接' }))
    setUrl(1, 'https://a.example.com/sub')
    setUrl(2, 'ftp://b.example.com/sub')
    setUrl(3, 'https://a.example.com/sub')
    fireEvent.click(nextButton())

    expect(await within(guide()).findByText('订阅地址只支持 http/https')).toBeTruthy()
    expect(within(guide()).getByText('与第 1 条链接重复')).toBeTruthy()
    expect(urlInput(2).getAttribute('aria-invalid')).toBe('true')
    expect(within(guide()).getByTestId('guide-import-notice').textContent).toContain('没有通过校验')
    expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(0)

    fireEvent.click(within(guide()).getByRole('button', { name: '删除第 3 条链接' }))
    fireEvent.click(within(guide()).getByRole('button', { name: '删除第 2 条链接' }))
    expect(within(guide()).getAllByTestId('guide-url-row')).toHaveLength(1)
    expect(within(guide()).queryByText('与第 1 条链接重复')).toBeNull()
  })

  it('局部失败逐项报告且只用脱敏来源；成功项保留，重试只重提失败项', async () => {
    let failB = true
    const api = await openFirstRun(
      routes({
        nodes: [],
        importResponder: (request) => {
          const body = request.body as ImportSubscriptionRequest
          if (failB && body.url?.includes('b.example.com')) {
            return apiError(
              502,
              'SUB_FETCH_STATUS',
              `订阅服务器返回 HTTP 403：https://b.example.com/api/sub?token=${TOKEN}`,
            )
          }
          return importOk(body)
        },
      }),
    )

    fireEvent.click(within(guide()).getByRole('button', { name: '添加链接' }))
    setUrl(1, 'https://a.example.com/api/sub?token=aaa111')
    setUrl(2, `https://b.example.com/api/sub?token=${TOKEN}`)
    fireEvent.click(nextButton())

    const summary = await within(guide()).findByTestId('guide-import-summary')
    await waitForImportIdle()
    expect(summary.textContent).toContain('1 项导入失败')
    expect(summary.textContent).toContain('https://b.example.com/***（订阅源返回异常）')
    expect(summary.textContent).toContain('已导入的 1 项已保留，不会重复提交')
    // 错误汇总、逐项原因与整页文本都不含 token
    expect(guide().textContent).not.toContain(TOKEN)
    expect(guide().textContent).not.toContain('aaa111')

    const posts = calls(api, 'POST', '/api/v1/subscriptions')
    expect(posts.map((call) => call.body)).toEqual([
      { kind: 'url', url: 'https://a.example.com/api/sub?token=aaa111', clientRequestId: expect.any(String) },
      { kind: 'url', url: `https://b.example.com/api/sub?token=${TOKEN}`, clientRequestId: expect.any(String) },
    ])
    // 仍在导入页；成功项锁定
    expect(screen.getByTestId('guide-step-1')).toBeTruthy()
    const [rowA, rowB] = within(guide()).getAllByTestId('guide-url-row')
    expect(within(rowA as HTMLElement).getByTestId('guide-item-success').textContent).toContain(
      'a.example.com',
    )
    expect(urlInput(1).readOnly).toBe(true)
    expect(
      within(rowB as HTMLElement).getByTestId('guide-item-failure').getAttribute('data-failure-code'),
    ).toBe('SUB_FETCH_STATUS')

    // 重试只提交失败项
    failB = false
    fireEvent.click(within(rowB as HTMLElement).getByRole('button', { name: '重试' }))
    await waitFor(() => expect(within(guide()).queryByTestId('guide-import-summary')).toBeNull())
    await waitForImportIdle()
    expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(3)

    // 全部成功后「下一步」进入范围确认，点击开始体检不再重复提交任何一项，直接开始检查
    await proceedToCheck()
    await screen.findByTestId('guide-step-2')
    expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(3)
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(1))
  })

  it('删除失败项后继续：成功项不重复提交，直接进入检查', async () => {
    const api = await openFirstRun(
      routes({
        importResponder: (request) => {
          const body = request.body as ImportSubscriptionRequest
          return body.url?.includes('bad.example.com')
            ? apiError(422, 'NO_NODES', '没有解析出任何可用节点')
            : importOk(body)
        },
      }),
    )

    fireEvent.click(within(guide()).getByRole('button', { name: '添加链接' }))
    setUrl(1, 'https://good.example.com/sub')
    setUrl(2, 'https://bad.example.com/sub')
    fireEvent.click(nextButton())
    await within(guide()).findByTestId('guide-import-summary')
    await waitForImportIdle()

    fireEvent.click(within(guide()).getByRole('button', { name: '删除第 2 条链接' }))
    expect(within(guide()).queryByTestId('guide-import-summary')).toBeNull()
    await proceedToCheck()

    await screen.findByTestId('guide-step-2')
    expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(2)
    await waitFor(() =>
      expect(calls(api, 'POST', '/api/v1/runs')[0]?.body).toMatchObject(DEFAULT_RUN_BODY),
    )
  })

  it('本地 YAML 一次多选：完整文件名作订阅名，可移除，超限文件本地拦截', async () => {
    const api = await openFirstRun(routes({ nodes: [] }))
    fireEvent.click(within(guide()).getByRole('tab', { name: '本地 YAML' }))

    const yaml = 'proxies:\n  - name: "香港-01"\n    type: ss\n    server: hk.example.com\n    port: 8388\n'
    const files = [
      new File([yaml], 'clash-main.yaml', { type: 'text/yaml' }),
      new File(['ss://YWVzLTI1Ni1nY206cHc@jp.example.com:443#JP'], 'backup.list.yml'),
      new File([new Uint8Array(4 * 1024 * 1024 + 1)], 'too-big.yaml'),
    ]
    fireEvent.change(within(guide()).getByLabelText('选择本地订阅文件'), { target: { files } })

    await waitFor(() => expect(within(guide()).queryByTestId('guide-file-reading')).toBeNull())
    const rows = within(guide()).getAllByTestId('guide-file-row')
    expect(rows.map((row) => row.querySelector('.app-guide-file__name')?.textContent)).toEqual([
      'clash-main.yaml',
      'backup.list.yml',
      'too-big.yaml',
    ])
    expect(within(rows[2] as HTMLElement).getByTestId('guide-item-failure').textContent).toContain(
      '文件超过 4 MiB 上限',
    )

    fireEvent.click(nextButton())
    expect((await within(guide()).findByTestId('guide-import-notice')).textContent).toContain(
      '请先移除这些文件',
    )
    expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(0)

    fireEvent.click(within(guide()).getByRole('button', { name: '移除 too-big.yaml' }))
    await proceedToCheck()
    await screen.findByTestId('guide-step-2')
    const posts = calls(api, 'POST', '/api/v1/subscriptions').map((call) => call.body as ImportSubscriptionRequest)
    expect(posts.map((body) => [body.kind, body.name])).toEqual([
      ['file', 'clash-main.yaml'],
      ['file', 'backup.list.yml'],
    ])
    expect(posts[0]?.content).toContain('proxies:')
    expect(posts[0]?.clientRequestId).toMatch(/^[0-9a-f-]{36}$/i)
    expect(posts[1]?.clientRequestId).toMatch(/^[0-9a-f-]{36}$/i)
    expect(posts[0]?.clientRequestId).not.toBe(posts[1]?.clientRequestId)
  })

  it('粘贴内容按既有格式提交，不带名称字段', async () => {
    const api = await openFirstRun(routes({ nodes: [] }))
    fireEvent.click(within(guide()).getByRole('tab', { name: '粘贴内容' }))
    fireEvent.change(within(guide()).getByLabelText('订阅内容'), {
      target: { value: 'trojan://pw@jp.example.com:443#JP' },
    })
    await proceedToCheck()

    await screen.findByTestId('guide-step-2')
    expect(calls(api, 'POST', '/api/v1/subscriptions')[0]?.body).toEqual({
      kind: 'paste',
      content: 'trojan://pw@jp.example.com:443#JP',
      clientRequestId: expect.any(String),
    })
  })

  it('已有节点且当前方式没有新输入：下一步直接用已有节点检查', async () => {
    const api = await openFirstRun(routes({ nodes: NODES }))

    expect((await within(guide()).findByTestId('guide-existing-nodes')).textContent).toContain(
      '本机已有 2 个节点',
    )
    await proceedToCheck()

    await screen.findByTestId('guide-step-2')
    expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(0)
    await waitFor(() =>
      expect(calls(api, 'POST', '/api/v1/runs')[0]?.body).toMatchObject(DEFAULT_RUN_BODY),
    )
  })

  it('没有节点也没有输入：如实提示，不发起检查', async () => {
    const api = await openFirstRun(routes({ nodes: [] }))
    fireEvent.click(nextButton())

    expect((await within(guide()).findByTestId('guide-import-notice')).textContent).toContain(
      '请先填写至少一条订阅链接',
    )
    expect(screen.getByTestId('guide-step-1')).toBeTruthy()
    expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(0)
  })

  it('导入成功后先刷新节点目录，再发起检查', async () => {
    let imported = false
    const api = await openFirstRun(
      routes({
        nodes: () => (imported ? NODES : []),
        importResponder: (request) => {
          imported = true
          return importOk(request.body as ImportSubscriptionRequest)
        },
      }),
    )

    setUrl(1, 'https://a.example.com/sub')
    await proceedToCheck()
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(1))

    const indexOf = (predicate: (call: MockRequest) => boolean) => api.calls.findIndex(predicate)
    const lastIndexOf = (predicate: (call: MockRequest) => boolean) =>
      api.calls.length - 1 - [...api.calls].reverse().findIndex(predicate)
    const importAt = indexOf((call) => call.method === 'POST' && call.url.pathname === '/api/v1/subscriptions')
    const runAt = indexOf((call) => call.method === 'POST' && call.url.pathname === '/api/v1/runs')
    const nodesBeforeRun = lastIndexOf(
      (call) =>
        call.method === 'GET' &&
        call.url.pathname === '/api/v1/nodes' &&
        api.calls.indexOf(call) < runAt,
    )
    expect(nodesBeforeRun).toBeGreaterThan(importAt)
    expect(nodesBeforeRun).toBeLessThan(runAt)
  })
})

describe('回归：批次执行期间锁定输入、删除与切换（review 1）', () => {
  it('提交的是批次开始时的地址；执行中编辑、删除、添加与切换方式都被拒绝', async () => {
    const gate = deferred<void>()
    let first = true
    const api = await openFirstRun(
      routes({
        nodes: [],
        importResponder: async (request) => {
          if (first) {
            first = false
            await gate.promise
          }
          return importOk(request.body as ImportSubscriptionRequest)
        },
      }),
    )

    fireEvent.click(within(guide()).getByRole('button', { name: '添加链接' }))
    setUrl(1, 'https://a.example.com/sub')
    setUrl(2, 'https://b.example.com/original')
    fireEvent.click(nextButton())

    expect((await within(guide()).findByTestId('guide-import-progress')).textContent).toContain(
      '第 1 / 2 项',
    )
    // 执行中：输入只读、删除与添加禁用、其他方式标签禁用
    expect(urlInput(1).readOnly).toBe(true)
    expect(urlInput(2).readOnly).toBe(true)
    expect(
      (within(guide()).getByRole('button', { name: '删除第 2 条链接' }) as HTMLButtonElement).disabled,
    ).toBe(true)
    expect(
      (within(guide()).getByRole('button', { name: '添加链接' }) as HTMLButtonElement).disabled,
    ).toBe(true)
    const pasteTab = within(guide()).getByRole('tab', { name: '粘贴内容' })
    expect(pasteTab.getAttribute('aria-disabled')).toBe('true')

    // 即使有事件漏进来，处理函数也拒绝：值不变、方式不变
    setUrl(2, 'https://b.example.com/edited-during-batch')
    fireEvent.click(pasteTab)
    expect(urlInput(2).value).toBe('https://b.example.com/original')
    expect(within(guide()).getByRole('tab', { name: '订阅链接' }).getAttribute('aria-selected')).toBe(
      'true',
    )

    gate.resolve()
    // 导入完成后先经过范围确认屏，再进入检查
    await waitFor(() => screen.getByTestId('guide-scope-confirm'), { timeout: 5000 })
    await act(async () => { await new Promise(r => setTimeout(r, 0)) })
    fireEvent.click(screen.getByRole('button', { name: /开始体检/ }))
    await screen.findByTestId('guide-step-2')
    expect(calls(api, 'POST', '/api/v1/subscriptions').map((call) => call.body)).toEqual([
      { kind: 'url', url: 'https://a.example.com/sub', clientRequestId: expect.any(String) },
      { kind: 'url', url: 'https://b.example.com/original', clientRequestId: expect.any(String) },
    ])
  })
})

describe('回归：多文件读取期间不能继续（review 2）', () => {
  it('读取中显示状态并禁用下一步；已有节点也不会提前开跑，读完后整批提交', async () => {
    const readA = deferred<string>()
    const readB = deferred<string>()
    const api = await openFirstRun(routes({ nodes: NODES }))
    fireEvent.click(within(guide()).getByRole('tab', { name: '本地 YAML' }))

    const fileA = new File(['placeholder'], 'a.yaml')
    const fileB = new File(['placeholder'], 'b.yaml')
    Object.defineProperty(fileA, 'text', { value: () => readA.promise })
    Object.defineProperty(fileB, 'text', { value: () => readB.promise })
    fireEvent.change(within(guide()).getByLabelText('选择本地订阅文件'), {
      target: { files: [fileA, fileB] },
    })

    // 选中即入列表，标记读取中；整页显示读取状态，「下一步」禁用
    expect(await within(guide()).findAllByTestId('guide-file-reading-item')).toHaveLength(2)
    expect(within(guide()).getByTestId('guide-file-reading')).toBeTruthy()
    expect(nextButton().disabled).toBe(true)
    fireEvent.click(nextButton())
    // 切到其他方式也不能绕过读取闸门
    fireEvent.click(within(guide()).getByRole('tab', { name: '订阅链接' }))
    expect(nextButton().disabled).toBe(true)
    fireEvent.click(nextButton())
    fireEvent.click(within(guide()).getByRole('tab', { name: '本地 YAML' }))
    expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(0)
    expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(0)

    readA.resolve('proxies:\n  - name: a\n')
    expect(nextButton().disabled).toBe(true)
    readB.resolve('proxies:\n  - name: b\n')
    await waitFor(() => expect(nextButton().disabled).toBe(false))
    expect(within(guide()).queryByTestId('guide-file-reading')).toBeNull()

    await proceedToCheck()
    await screen.findByTestId('guide-step-2')
    expect(
      calls(api, 'POST', '/api/v1/subscriptions').map((call) => (call.body as ImportSubscriptionRequest).name),
    ).toEqual(['a.yaml', 'b.yaml'])
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(1))
  })
})

/** 已有节点、直接点「下一步」进入检查：多数检查用例从这里起步。 */
async function startCheckFromExistingNodes(list: MockRoute[], meta = m2Meta()) {
  const api = await openFirstRun(list, meta)
  await within(guide()).findByTestId('guide-existing-nodes')
  await proceedToCheck()
  await screen.findByTestId('guide-step-2')
  return api
}

function streamRecorder() {
  const streams: ControlledStream[] = []
  return {
    streams,
    respond: () => {
      const { stream, response } = controlledStream()
      streams.push(stream)
      return response
    },
  }
}

describe('检查：自动发起默认检查，只认真实 done', () => {
  it('事件流回报前只显示加载与状态文案，回报后显示实际已完成和总数', async () => {
    const recorder = streamRecorder()
    const api = await startCheckFromExistingNodes(
      routes({ createRun: () => json(runningJob({ total: 3 }), 202), events: recorder.respond }),
    )

    await waitFor(() =>
      expect(calls(api, 'POST', '/api/v1/runs')[0]?.body).toMatchObject(DEFAULT_RUN_BODY),
    )
    expect(within(guide()).getByRole('heading', { name: '正在检查节点' })).toBeTruthy()
    expect(guide().querySelector('.ant-spin')).toBeTruthy()
    await waitFor(() =>
      expect(within(guide()).getByTestId('guide-check-status').textContent).toContain('正在等待进度回报'),
    )
    // 创建快照里的 total 不冒充进度：事件流回报之前不显示数字
    expect(within(guide()).queryByTestId('guide-check-count')).toBeNull()

    await waitFor(() => expect(recorder.streams).toHaveLength(1))
    recorder.streams[0]?.push({
      id: 1,
      type: 'progress',
      job: runningJob({ total: 3, completed: 1, results: [OK_RESULT] }),
    })
    expect((await within(guide()).findByTestId('guide-check-count')).textContent).toContain(
      '已完成 1 / 共 3 个节点',
    )
  })

  it('finished 但状态为 failed：留在检查页，可重连引擎、重试或返回导入', async () => {
    const failed = { ...terminalJob('failed', [OK_RESULT]), error: '内核进程异常退出（合成）' }
    const api = await startCheckFromExistingNodes(
      routes({
        events: () =>
          sseBody([
            { id: 1, type: 'started', job: runningJob() },
            { id: 2, type: 'finished', job: failed },
          ]),
      }),
    )

    const panel = await within(guide()).findByTestId('guide-check-failed')
    expect(panel.textContent).toContain('引擎报告检查失败：内核进程异常退出（合成）')
    expect(panel.textContent).toContain('已完成 1 / 共 2 个节点')
    expect(screen.queryByTestId('guide-step-3')).toBeNull()
    for (const name of ['返回导入', '重新连接引擎', '重试检查']) {
      expect(within(guide()).getByRole('button', { name })).toBeTruthy()
    }
    fireEvent.click(within(guide()).getByRole('button', { name: '重试检查' }))
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(2))
  })

  it('发起失败（引擎拒绝）：留在检查页，可重试', async () => {
    let first = true
    const api = await startCheckFromExistingNodes(
      routes({
        createRun: () => {
          if (first) {
            first = false
            return apiError(503, 'RUNS_UNAVAILABLE', '检查队列未就绪（合成）')
          }
          return json(runningJob(), 202)
        },
      }),
    )

    const panel = await within(guide()).findByTestId('guide-check-start-failed')
    expect(panel.textContent).toContain('检查队列未就绪（合成）')
    fireEvent.click(within(guide()).getByRole('button', { name: '重试检查' }))
    await screen.findByTestId('guide-step-3')
    expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(2)
  })

  it('创建请求超时后重试复用幂等键，服务端可返回已受理的原任务', async () => {
    let firstRequest = true
    const api = await startCheckFromExistingNodes(
      routes({
        createRun: () => {
          if (firstRequest) {
            firstRequest = false
            throw new ApiTimeoutError('/api/v1/runs', 12_000)
          }
          return json(runningJob(), 202)
        },
      }),
    )

    const panel = await within(guide()).findByTestId('guide-check-start-unknown')
    expect(panel.textContent).toContain('同一个请求编号')
    expect(within(guide()).queryByRole('button', { name: '返回导入' })).toBeNull()

    const firstBody = calls(api, 'POST', '/api/v1/runs')[0]?.body as
      | (typeof DEFAULT_RUN_BODY & { clientRequestId?: string })
      | undefined
    expect(firstBody?.clientRequestId).toMatch(/^[0-9a-f-]{36}$/i)

    fireEvent.click(within(guide()).getByRole('button', { name: '重新连接并确认检查' }))
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(2))
    const retryBody = calls(api, 'POST', '/api/v1/runs')[1]?.body as
      | (typeof DEFAULT_RUN_BODY & { clientRequestId?: string })
      | undefined
    expect(retryBody?.clientRequestId).toBe(firstBody?.clientRequestId)
  })

  it.each(['连接断开', '响应体不完整'])('创建请求%s时保留请求编号并恢复原任务', async (failure) => {
    let firstRequest = true
    const api = await startCheckFromExistingNodes(
      routes({
        createRun: () => {
          if (firstRequest) {
            firstRequest = false
            if (failure === '连接断开') throw new TypeError('Failed to fetch')
            return new Response('{', { status: 202, headers: { 'Content-Type': 'application/json' } })
          }
          return json(runningJob(), 202)
        },
      }),
    )

    const panel = await within(guide()).findByTestId('guide-check-start-unknown')
    expect(panel.textContent).toContain('无法确认')
    expect(within(guide()).queryByRole('button', { name: '返回导入' })).toBeNull()
    const firstBody = calls(api, 'POST', '/api/v1/runs')[0]?.body as { clientRequestId: string }
    fireEvent.click(within(guide()).getByRole('button', { name: '重新连接并确认检查' }))
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(2))
    const retryBody = calls(api, 'POST', '/api/v1/runs')[1]?.body as { clientRequestId: string }
    expect(retryBody.clientRequestId).toBe(firstBody.clientRequestId)
  })
})

describe('中止：保留确认，取消竞态以引擎终态为准', () => {
  it('确认后等事件流的 canceled 才显示已中止；返回导入时各方式草稿仍在', async () => {
    const recorder = streamRecorder()
    const api = await openFirstRun(
      routes({
        events: recorder.respond,
        // 取消已受理，任务还在收尾：响应里仍是 running
        cancel: () => json(runningJob({ completed: 1, results: [OK_RESULT] }), 202),
      }),
    )
    // 粘贴方式留一份草稿，再回到链接方式（空）用已有节点开跑
    fireEvent.click(within(guide()).getByRole('tab', { name: '粘贴内容' }))
    fireEvent.change(within(guide()).getByLabelText('订阅内容'), { target: { value: 'ss://kept-draft' } })
    fireEvent.click(within(guide()).getByRole('tab', { name: '订阅链接' }))
    await within(guide()).findByTestId('guide-existing-nodes')
    await proceedToCheck()
    await screen.findByTestId('guide-step-2')
    await waitFor(() => expect(recorder.streams).toHaveLength(1))
    recorder.streams[0]?.push({ id: 1, type: 'started', job: runningJob() })

    fireEvent.click(await within(guide()).findByRole('button', { name: '中止检查' }))
    const confirm = await screen.findByTestId('guide-cancel-confirm')
    expect(confirm.textContent).toContain('本次运行不可续跑')
    fireEvent.click(within(confirm).getByRole('button', { name: /确认中止/ }))
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/runs/run_guide_1/cancel')).toHaveLength(1))

    // 受理不等于终态：不提前说「已中止」
    expect(await within(guide()).findByRole('heading', { name: '正在中止检查' })).toBeTruthy()
    expect(within(guide()).queryByTestId('guide-check-canceled')).toBeNull()

    recorder.streams[0]?.push({ id: 2, type: 'finished', job: terminalJob('canceled', [OK_RESULT]) })
    const panel = await within(guide()).findByTestId('guide-check-canceled')
    expect(panel.textContent).toContain('已完成 1 / 共 2 个节点')
    expect(screen.queryByTestId('guide-step-3')).toBeNull()

    fireEvent.click(within(guide()).getByRole('button', { name: '返回导入' }))
    await screen.findByTestId('guide-step-1')
    fireEvent.click(within(guide()).getByRole('tab', { name: '粘贴内容' }))
    expect((within(guide()).getByLabelText('订阅内容') as HTMLTextAreaElement).value).toBe(
      'ss://kept-draft',
    )
  })

  it('取消与完成撞车：取消受理后事件流回报 done → 如实进入系统页', async () => {
    const recorder = streamRecorder()
    await startCheckFromExistingNodes(
      routes({ events: recorder.respond, cancel: () => json(runningJob(), 202) }),
    )
    await waitFor(() => expect(recorder.streams).toHaveLength(1))
    recorder.streams[0]?.push({ id: 1, type: 'started', job: runningJob() })
    fireEvent.click(await within(guide()).findByRole('button', { name: '中止检查' }))
    fireEvent.click(
      within(await screen.findByTestId('guide-cancel-confirm')).getByRole('button', { name: /确认中止/ }),
    )
    await within(guide()).findByRole('heading', { name: '正在中止检查' })

    recorder.streams[0]?.push({ id: 2, type: 'finished', job: DONE_JOB })
    await screen.findByTestId('guide-step-3')
    expect(within(guide()).getByRole('heading', { name: '检查已完成' })).toBeTruthy()
  })

  it('取消回 409（任务已经结束）：读取引擎记录的终态，done 则进入系统页', async () => {
    const recorder = streamRecorder()
    const api = await startCheckFromExistingNodes(
      routes({
        events: recorder.respond,
        cancel: () => apiError(409, 'NOT_RUNNING', 'check: 任务 run_guide_1 已结束（done）'),
        getRun: () => json(DONE_JOB),
      }),
    )
    await waitFor(() => expect(recorder.streams).toHaveLength(1))
    recorder.streams[0]?.push({ id: 1, type: 'started', job: runningJob() })
    fireEvent.click(await within(guide()).findByRole('button', { name: '中止检查' }))
    fireEvent.click(
      within(await screen.findByTestId('guide-cancel-confirm')).getByRole('button', { name: /确认中止/ }),
    )

    await screen.findByTestId('guide-step-3')
    expect(calls(api, 'GET', '/api/v1/runs/run_guide_1')).toHaveLength(1)
  })

  it('Esc 只关闭中止确认，不跳过引导，也不取消任务', async () => {
    const recorder = streamRecorder()
    const api = await startCheckFromExistingNodes(routes({ events: recorder.respond }))
    await waitFor(() => expect(recorder.streams).toHaveLength(1))
    recorder.streams[0]?.push({ id: 1, type: 'started', job: runningJob() })
    fireEvent.click(await within(guide()).findByRole('button', { name: '中止检查' }))
    await screen.findByTestId('guide-cancel-confirm')

    fireEvent.keyDown(window, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByTestId('guide-cancel-confirm')).toBeNull())
    expect(screen.getByTestId('guide-step-2')).toBeTruthy()
    expect(calls(api, 'POST', /\/cancel$/)).toHaveLength(0)
  })
})

describe('回归：断流后不丢 runId、不重复发起（review 3）', () => {
  it('断流时不给返回导入 / 重试；重新连接恢复同一个任务直到真实 done', async () => {
    let eventCalls = 0
    const api = await startCheckFromExistingNodes(
      routes({
        events: () => {
          eventCalls += 1
          return eventCalls === 1
            ? apiError(500, 'INTERNAL', '合成断流')
            : sseBody([{ id: 3, type: 'finished', job: DONE_JOB }])
        },
        getRun: () => json(runningJob({ completed: 1, results: [OK_RESULT] })),
      }),
    )

    await within(guide()).findByTestId('guide-check-lost')
    expect(within(guide()).getByRole('heading', { name: '检查进度连接中断' })).toBeTruthy()
    // 任务可能还在跑：不能丢掉 runId 另起一次
    expect(within(guide()).queryByRole('button', { name: '返回导入' })).toBeNull()
    expect(within(guide()).queryByRole('button', { name: /重试检查|重新检查/ })).toBeNull()
    expect(within(guide()).getByRole('button', { name: '中止检查' })).toBeTruthy()

    fireEvent.click(within(guide()).getByRole('button', { name: /重新连接引擎/ }))
    await screen.findByTestId('guide-step-3')
    expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(1)
    expect(calls(api, 'GET', '/api/v1/runs/run_guide_1')).toHaveLength(1)
    expect(eventCalls).toBe(2)
  })

  it('断流时仍可中止同一个任务：取消受理后重新订阅，等到 canceled 终态才放开返回导入', async () => {
    let eventCalls = 0
    const api = await startCheckFromExistingNodes(
      routes({
        events: () => {
          eventCalls += 1
          return eventCalls === 1
            ? apiError(500, 'INTERNAL', '合成断流')
            : sseBody([{ id: 4, type: 'finished', job: terminalJob('canceled', [OK_RESULT]) }])
        },
        cancel: () => json(runningJob({ completed: 1, results: [OK_RESULT] }), 202),
      }),
    )

    await within(guide()).findByTestId('guide-check-lost')
    fireEvent.click(within(guide()).getByRole('button', { name: '中止检查' }))
    fireEvent.click(
      within(await screen.findByTestId('guide-cancel-confirm')).getByRole('button', { name: /确认中止/ }),
    )

    await within(guide()).findByTestId('guide-check-canceled')
    expect(calls(api, 'POST', '/api/v1/runs/run_guide_1/cancel')).toHaveLength(1)
    expect(eventCalls).toBe(2)
    expect(calls(api, 'POST', '/api/v1/runs')).toHaveLength(1)
    expect(within(guide()).getByRole('button', { name: '返回导入' })).toBeTruthy()
  })
})

describe('系统：检查已完成与进入系统', () => {
  it('展示节点摘要与本次推荐；步骤显示已完成；进入系统 → 概览并记住已完成', async () => {
    await startCheckFromExistingNodes(routes(), m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 0 } }))

    await screen.findByTestId('guide-step-3')
    expect(within(guide()).getByRole('heading', { name: '检查已完成' })).toBeTruthy()
    expect(screen.getByTestId('guide-summary-total').textContent).toContain('本次检查了 2 个节点')
    expect(screen.getByTestId('guide-summary').textContent).toBe('正常1受限0拦截0无法判定1')
    expect(
      await screen.findByText('按当前门槛可推荐 1 个节点，进入系统后在「推荐」页查看。'),
    ).toBeTruthy()

    const steps = within(guide()).getByRole('group', { name: '首检步骤' })
    expect(steps.querySelectorAll('.ant-steps-item-finish')).toHaveLength(2)
    expect(steps.querySelectorAll('.ant-steps-item-finish .anticon-check')).toHaveLength(2)
    expect(steps.querySelectorAll('.ant-steps-item')[2]?.getAttribute('aria-current')).toBe('step')

    fireEvent.click(within(guide()).getByRole('button', { name: '进入系统' }))
    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBe('completed')
    expect(await screen.findByRole('heading', { level: 1, name: '概览' })).toBeTruthy()
    expect(document.querySelector('.app-body')?.hasAttribute('inert')).toBe(false)
  })

  it('零候选也能进入系统', async () => {
    await startCheckFromExistingNodes(
      routes({ recommendations: recommendationsPayload('run_guide_1', false) }),
      m4Meta({ counts: { subscriptions: 1, nodes: 2, runs: 0 } }),
    )
    expect(await screen.findByText(/当前门槛下暂无可推荐节点/)).toBeTruthy()
    fireEvent.click(within(guide()).getByRole('button', { name: '进入系统' }))
    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBe('completed')
  })

  it('推荐能力不可用也能进入系统', async () => {
    await startCheckFromExistingNodes(routes(), m2Meta())
    await screen.findByTestId('guide-step-3')
    expect(screen.getByTestId('guide-recommend-line').textContent).toBe(
      '推荐结论暂不可用，不影响进入系统。',
    )
    fireEvent.click(within(guide()).getByRole('button', { name: '进入系统' }))
    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBe('completed')
  })
})

describe('关闭窗口与重启', () => {
  it('关闭窗口走受信退出桥接（不只关窗口）；首检保持未完成，重启后仍自动打开', async () => {
    const bridge = installBridge()
    mockApi(routes({ nodes: [] }), m2Meta())
    clearGuideState()
    const first = renderRoute('/overview')
    await screen.findByTestId('first-run-guide')

    fireEvent.click(within(guide()).getByRole('button', { name: '关闭窗口' }))
    await waitFor(() => expect(bridge.quitApp).toHaveBeenCalledTimes(1))
    expect(bridge.windowControl).not.toHaveBeenCalled()
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBeNull()

    // 模拟重启：卸载整棵树，用同一份本机偏好重新启动
    first.unmount()
    renderRoute('/overview')
    expect(await screen.findByTestId('first-run-guide')).toBeTruthy()
    expect(screen.getByRole('heading', { name: '开始前导入节点' })).toBeTruthy()
  })

  it('旧版 preload 没有退出桥接：如实提示，不假装已经退出', async () => {
    const bridge = installBridge()
    window.ipcheck = { ...bridge, quitApp: undefined }
    mockApi(routes({ nodes: [] }), m2Meta())
    clearGuideState()
    renderRoute('/overview')
    await screen.findByTestId('first-run-guide')

    fireEvent.click(within(guide()).getByRole('button', { name: '关闭窗口' }))
    expect((await within(guide()).findByTestId('guide-quit-error')).textContent).toContain(
      '无法退出应用',
    )
    expect(screen.getByTestId('first-run-guide')).toBeTruthy()
  })
})

describe('引擎未就绪', () => {
  it('标题栏被盖住后，导入页自己给出引擎状态与重连入口', async () => {
    const bridge = installBridge()
    bridge.getEngineState = vi.fn(async () => ({
      status: 'unavailable' as const,
      restarts: 3,
      canRetry: true,
      detail: '引擎启动失败（合成）',
    }))
    bridge.retryEngine = vi.fn(async () => ({ status: 'starting' as const, restarts: 0 }))
    mockApi(routes({ nodes: [] }), m2Meta())
    clearGuideState()
    renderRoute('/overview')

    const notice = await within(await screen.findByTestId('first-run-guide')).findByTestId(
      'guide-engine-notice',
    )
    expect(notice.textContent).toContain('本地引擎未连接')
    expect(notice.textContent).toContain('引擎启动失败（合成）')
    fireEvent.click(within(notice).getByRole('button', { name: '重试引擎' }))
    await waitFor(() => expect(bridge.retryEngine).toHaveBeenCalledTimes(1))
  })

  it('引擎退出状态未确认时只给出安全重试和日志入口', async () => {
    const bridge = installBridge()
    bridge.getEngineState = vi.fn(async () => ({
      status: 'unavailable' as const,
      restarts: 0,
      canRetry: false,
      detail: '本地引擎退出超时，目前无法确认它已停止（PID 1234）',
    }))
    bridge.retryEngine = vi.fn(async () => ({ status: 'starting' as const, restarts: 0 }))
    const revealPath = vi.fn(async () => true)
    bridge.revealPath = revealPath
    mockApi(routes({ nodes: [] }), m2Meta())
    clearGuideState()
    renderRoute('/overview')

    const notice = await screen.findByTestId('guide-engine-notice')
    expect(notice.textContent).toContain('本地引擎退出超时')
    expect(notice.textContent).toContain('目前无法确认它已停止')
    expect(screen.queryByRole('button', { name: '重试启动本地服务' })).toBeNull()
    fireEvent.click(within(notice).getByRole('button', { name: '查看引擎日志' }))
    await waitFor(() => expect(revealPath).toHaveBeenCalledWith(TEST_CONFIG.logsDir))
    expect(bridge.retryEngine).not.toHaveBeenCalled()
  })

  describe('UI-S01: 部分导入失败弹窗焦点和无障碍', () => {
    it('弹窗内正向和反向Tab可遍历所有操作，Escape关闭后焦点回到下一步按钮', async () => {
      await openFirstRun(routes({
        importResponder: (request) => {
          const body = request.body
          if (body && typeof body === 'object' && 'url' in body && typeof body.url === 'string' && body.url.includes('fail')) {
            return apiError(422, 'INVALID_SUBSCRIPTION', '订阅格式无效')
          }
          return importOk(body as ImportSubscriptionRequest | undefined)
        },
      }))

      setUrl(1, 'https://example.com/ok')
      fireEvent.click(within(guide()).getByRole('button', { name: /添加链接/ }))
      setUrl(2, 'https://example.com/fail')

      fireEvent.click(nextButton())
      await waitFor(() => screen.getByTestId('guide-skip-prompt'))

      const modal = screen.getByRole('dialog', { name: '部分订阅没有导入成功' })
      const editButton = within(modal).getByRole('button', { name: '重新编辑' })
      const continueButton = within(modal).getByRole('button', { name: /略过失败项/ })
      // 关闭按钮是 ant-modal-close 本身（可通过中文可访问名定位）
      const closeButton = within(modal).getByRole('button', { name: '关闭' })

      // 自动焦点：弹窗打开后焦点应自动落在「重新编辑」上（不手动 focus）
      await waitFor(
        () => expect(document.activeElement).toBe(editButton),
        { timeout: 1000 },
      )

      // 等待useEffect设置事件监听器（同一宏任务批次后 React 渲染提交完成）
      await act(async () => {
        await new Promise(resolve => setTimeout(resolve, 50))
      })

      // 触发 document 级捕获监听器：在 documentElement 上分发，让事件完整走
      // 捕获 → 目标 → 冒泡，capture:true 的 document 监听器能接收到
      const pressTab = (shiftKey = false) => {
        const event = new KeyboardEvent('keydown', {
          key: 'Tab',
          code: 'Tab',
          keyCode: 9,
          which: 9,
          shiftKey,
          bubbles: true,
          cancelable: true,
        })
        document.documentElement.dispatchEvent(event)
      }

      // 正向Tab: 编辑 -> 继续 -> 关闭 -> 编辑
      pressTab()
      expect(document.activeElement).toBe(continueButton)
      pressTab()
      expect(document.activeElement).toBe(closeButton)
      pressTab()
      expect(document.activeElement).toBe(editButton)

      // 反向Tab: 编辑 -> 关闭 -> 继续 -> 编辑
      pressTab(true)
      expect(document.activeElement).toBe(closeButton)
      pressTab(true)
      expect(document.activeElement).toBe(continueButton)
      pressTab(true)
      expect(document.activeElement).toBe(editButton)

      // Escape关闭弹窗，焦点应回到下一步按钮
      fireEvent.keyDown(document.activeElement!, { key: 'Escape' })
      await waitFor(() => expect(screen.queryByTestId('guide-skip-prompt')).toBeNull())
      // 等待焦点恢复
      await waitFor(() => {
        const next = nextButton()
        expect(document.activeElement).toBe(next)
      }, { timeout: 1000 })
    })

    it('关闭按钮有中文可访问名', async () => {
      await openFirstRun(routes({
        importResponder: (request) => {
          const body = request.body
          if (body && typeof body === 'object' && 'url' in body && typeof body.url === 'string' && body.url.includes('fail')) {
            return apiError(422, 'INVALID_SUBSCRIPTION', '订阅格式无效')
          }
          return importOk(body as ImportSubscriptionRequest | undefined)
        },
      }))

      setUrl(1, 'https://example.com/ok')
      fireEvent.click(within(guide()).getByRole('button', { name: /添加链接/ }))
      setUrl(2, 'https://example.com/fail')

      fireEvent.click(nextButton())
      await waitFor(() => screen.getByTestId('guide-skip-prompt'))

      const modal = screen.getByRole('dialog', { name: '部分订阅没有导入成功' })
      const closeButton = within(modal).getByRole('button', { name: '关闭' })
      expect(closeButton).toBeTruthy()
      expect(closeButton.getAttribute('aria-label')).toBe('关闭')
    })
  })

  describe('UI-S02: 首检范围确认', () => {
    it('导入成功后显示范围确认屏，确认后才发起检查', async () => {
      let createRunCalled = 0
      await openFirstRun(routes({
        nodes: NODES, // 确保有节点
        createRun: () => {
          createRunCalled += 1
          return json(runningJob())
        },
        events: () => sseBody([
          { id: 1, type: 'progress', job: runningJob({ completed: 1 }) },
          { id: 2, type: 'finished', job: DONE_JOB },
        ]),
      }))

      setUrl(1, `https://example.com/api/v1/client/subscribe?token=${TOKEN}`)

      fireEvent.click(nextButton())

      // 等待导入完成和范围确认屏出现（导入 -> 刷新节点 -> 显示范围确认屏）
      await waitFor(() => screen.getByTestId('guide-scope-confirm'), { timeout: 5000 })
      expect(createRunCalled).toBe(0)

      // 验证范围信息显示
      expect(screen.getByText('即将开始检查')).toBeTruthy()
      expect(screen.getByText('全部可用节点')).toBeTruthy()
      expect(screen.getByText('2 个')).toBeTruthy()
      expect(screen.getByText('AI 服务、流媒体、纯净度')).toBeTruthy()
      expect(screen.getByText('关闭')).toBeTruthy()
      expect(screen.getByText('增量模式')).toBeTruthy()

      // 验证有暂缓、返回和开始体检按钮
      const deferButton = screen.getByRole('button', { name: /暂缓/ })
      const backButton = screen.getByRole('button', { name: '返回' })
      const startButton = screen.getByRole('button', { name: /开始体检/ })
      expect(deferButton).toBeTruthy()
      expect(backButton).toBeTruthy()
      expect(startButton).toBeTruthy()

      // 点击开始体检才发起检查
      fireEvent.click(startButton)
      await waitFor(() => expect(createRunCalled).toBeGreaterThan(0))
    })

    it('范围确认屏可以返回继续编辑', async () => {
      await openFirstRun(routes({ nodes: NODES })) // 确保有节点

      setUrl(1, `https://example.com/api/v1/client/subscribe?token=${TOKEN}`)

      fireEvent.click(nextButton())
      // 等待导入完成和范围确认屏出现
      await waitFor(() => screen.getByTestId('guide-scope-confirm'), { timeout: 5000 })

      // 点击返回应回到导入页
      fireEvent.click(screen.getByRole('button', { name: '返回' }))
      await waitFor(() => screen.getByTestId('guide-import'))
      expect(screen.queryByTestId('guide-scope-confirm')).toBeNull()
    })
  })
})

/* ------------------------------------------------------------------ *
 * F1：暂缓首检——真正关闭常驻宿主、不改写四态、会话内抑制、内存草稿、回焦。
 *
 * 路由断言看真实导航项的 aria-current（测试路由是 MemoryRouter，不改 window.location）；
 * 关闭态看壳层背景的 inert / aria-hidden 是否真的撤掉；四态看应用自己的 readGuideState()
 * 与持久键。所有订阅地址、token、节点都是 example.com 合成夹具。
 * ------------------------------------------------------------------ */

const SETTINGS_FIXTURE: SettingsResponse = {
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
  updatedAt: '2026-11-05T02:00:00Z',
  pendingRestart: [],
  recordedOnly: [],
  scheduler: {
    total: 0,
    enabled: 0,
    queued: 0,
    running: false,
    nextRunAt: '2026-11-06T01:00:00Z',
    timezone: 'Asia/Shanghai',
    misfireGraceSeconds: 3600,
    subscriptionTotal: 0,
    subscriptionEnabled: 0,
    lastResult: '',
  },
  security: {
    listenAddr: '127.0.0.1:53127',
    tokenMasked: '••••a1b2',
    lanAccessApplied: false,
    tokenNote: '访问令牌由桌面壳启动时生成。',
  },
  stats: { nodes: 2, subscriptions: 1, runs: 0, schedules: 0, dbBytes: 40960, ipProfiles: 0 },
}

/** 带设置接口的合成引擎：设置页「缓存与数据」里的引导入口可操作（就绪只看引擎状态）。 */
function settingsRoutes(options: RouteOptions = {}): MockRoute[] {
  return [
    ...routes(options),
    { method: 'GET', path: '/api/v1/settings', respond: () => json(SETTINGS_FIXTURE) },
  ]
}

async function expectOverviewRoute() {
  await waitFor(() =>
    expect(document.querySelector('a[href="/overview"]')?.getAttribute('aria-current')).toBe('page'),
  )
}

/** 引导打开期间壳层背景整体隔离。 */
function expectBackgroundIsolated() {
  for (const selector of ['.app-skip-link', '.app-titlebar', '.app-body']) {
    const region = document.querySelector(selector)
    expect(region?.hasAttribute('inert'), `${selector} inert`).toBe(true)
    expect(region?.getAttribute('aria-hidden'), `${selector} aria-hidden`).toBe('true')
  }
}

/** 引导关闭后壳层背景恢复交互：既没有 inert，也没有 aria-hidden。 */
function expectBackgroundInteractive() {
  for (const selector of ['.app-skip-link', '.app-titlebar', '.app-body']) {
    const region = document.querySelector(selector)
    expect(region, selector).not.toBeNull()
    expect(region?.hasAttribute('inert'), `${selector} inert`).toBe(false)
    expect(region?.getAttribute('aria-hidden'), `${selector} aria-hidden`).not.toBe('true')
  }
}

function deferButton(): HTMLButtonElement {
  return within(guide()).getByRole('button', { name: /暂缓/ }) as HTMLButtonElement
}

/** 暂缓之后应有的完整关闭态：整窗遮罩卸载、回到概览、背景恢复交互。 */
async function expectGuideDeferredToOverview() {
  await expectOverviewRoute()
  await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())
  expectBackgroundInteractive()
}

async function clickDefer() {
  const button = deferButton()
  await waitFor(() => expect(button.disabled).toBe(false))
  fireEvent.click(button)
  await expectGuideDeferredToOverview()
}

/** 经设置页「缓存与数据」的「重新打开引导」打开：四态下都可达的手动入口。 */
async function openGuideFromSettings() {
  fireEvent.click(await screen.findByRole('button', { name: '重新打开引导' }))
  await screen.findByTestId('first-run-guide')
  expectBackgroundIsolated()
}

describe('F1: 暂缓首检——关闭宿主、四态保护与会话抑制', () => {
  it('导入页暂缓：关闭整窗遮罩回概览，不改写持久四态（unfinished 保持 unfinished）', async () => {
    clearGuideState()
    const bridge = installBridge()
    const api = mockApi(routes({ nodes: NODES }), m2Meta())
    renderRoute('/nodes')
    await screen.findByTestId('first-run-guide')
    // 前提：引导打开时整窗背景被隔离；首次启动没有持久键，状态是未完成。
    expectBackgroundIsolated()
    expect(readGuideState()).toBe('unfinished')

    // 点击「暂缓，稍后再说」
    fireEvent.click(deferButton())

    await expectGuideDeferredToOverview()
    // 持久四态不应改变：没有写入 completed / dismissed / skipped（首次启动连持久键都没有）。
    expect(readGuideState()).toBe('unfinished')
    expect(['completed', 'dismissed', 'skipped']).not.toContain(
      window.localStorage.getItem('ipcheck.guide.state'),
    )
    // 不新建检查，也不调用退出桥接。
    expect(api.count('/api/v1/runs', 'POST')).toBe(0)
    expect(bridge.quitApp).not.toHaveBeenCalled()
  })

  it('范围确认页暂缓：关闭整窗遮罩回概览，不改写持久四态', async () => {
    clearGuideState()
    setGuideState('unfinished')
    const api = mockApi(routes({ nodes: NODES }), m2Meta())
    renderRoute('/overview')
    await screen.findByTestId('first-run-guide')

    setUrl(1, `https://example.com/api/v1/client/subscribe?token=${TOKEN}`)
    fireEvent.click(nextButton())
    // 等待范围确认屏出现，且导入批次已经收尾
    await screen.findByTestId('guide-scope-confirm', {}, { timeout: 5000 })
    await waitForImportIdle()

    // 点击「暂缓，稍后再说」
    fireEvent.click(deferButton())

    await expectGuideDeferredToOverview()
    // 持久四态不应改变
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBe('unfinished')
    expect(readGuideState()).toBe('unfinished')
    expect(api.count('/api/v1/runs', 'POST')).toBe(0)
  })

  it.each(['completed', 'dismissed', 'skipped'] as const)(
    '暂缓不降级 %s 状态（设置页手动重开后暂缓）',
    async (state) => {
      clearGuideState()
      setGuideState(state)
      const api = mockApi(settingsRoutes({ nodes: NODES }), m2Meta())
      renderRoute('/settings/cache')
      await openGuideFromSettings()

      fireEvent.click(deferButton())

      await expectGuideDeferredToOverview()
      // 已完成 / 不再提示 / 已跳过都不应被降级为别的状态
      expect(window.localStorage.getItem('ipcheck.guide.state')).toBe(state)
      expect(readGuideState()).toBe(state)
      expect(api.count('/api/v1/runs', 'POST')).toBe(0)
    },
  )

  it('导入 pending 时暂缓按钮禁用：点击不关闭引导、不离开、不改状态', async () => {
    clearGuideState()
    const gate = deferred<void>()
    const api = mockApi(
      routes({
        nodes: NODES,
        importResponder: async () => {
          await gate.promise
          return importOk(undefined)
        },
      }),
      m2Meta(),
    )
    renderRoute('/overview')
    await screen.findByTestId('first-run-guide')
    setUrl(1, `https://example.com/api/v1/client/subscribe?token=${TOKEN}`)
    fireEvent.click(nextButton())
    await waitFor(() => expect(api.count('/api/v1/subscriptions', 'POST')).toBe(1))

    // 导入批次进行中：暂缓按钮禁用
    await waitFor(() => expect(deferButton().disabled).toBe(true))
    expect(screen.getByTestId('guide-import-progress')).toBeTruthy()
    // 禁用状态下点击：不关闭、不离开
    deferButton().click()
    expect(screen.getByTestId('first-run-guide')).toBeTruthy()
    expectBackgroundIsolated()
    expect(readGuideState()).toBe('unfinished')

    // 完成导入：批次收尾后恢复可操作
    await act(async () => {
      gate.resolve()
    })
    await waitForImportIdle()
    expect(screen.queryByTestId('guide-import-progress')).toBeNull()
  })

  it('范围确认页检查创建 pending：没有暂缓入口，Esc 不暂缓也不跳过，检查只创建一次', async () => {
    clearGuideState()
    const gate = deferred<void>()
    const api = mockApi(
      routes({
        nodes: NODES,
        createRun: async () => {
          await gate.promise
          return json(runningJob(), 202)
        },
      }),
      m2Meta(),
    )
    renderRoute('/overview')
    await screen.findByTestId('first-run-guide')
    fireEvent.click(nextButton())
    await screen.findByTestId('guide-scope-confirm', {}, { timeout: 5000 })
    await waitForImportIdle()
    const start = screen.getByRole('button', { name: '开始体检' }) as HTMLButtonElement
    expect(start.disabled).toBe(false)

    // 点击开始体检；同一轮里再点一次已经失效的按钮
    fireEvent.click(start)
    fireEvent.click(start)
    await waitFor(() => expect(api.count('/api/v1/runs', 'POST')).toBe(1))

    // 创建请求 pending 期间：已进入检查页，范围确认屏连同暂缓按钮一起消失
    expect(screen.getByTestId('guide-step-2')).toBeTruthy()
    expect(screen.queryByRole('button', { name: /暂缓/ })).toBeNull()
    // Esc：不暂缓、不跳过、不关闭
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(screen.getByTestId('first-run-guide')).toBeTruthy()
    expect(screen.getByTestId('guide-step-2')).toBeTruthy()
    expect(readGuideState()).toBe('unfinished')
    expect(api.count('/api/v1/runs', 'POST')).toBe(1)

    // 创建被受理后按事件流的真实终态收口
    await act(async () => {
      gate.resolve()
    })
    await screen.findByRole('heading', { name: '检查已完成' })
  })

  it('范围确认屏空闲状态：各按钮的可访问名就是自己的文字，不继承「下一步」的 loading 图标', async () => {
    clearGuideState()
    mockApi(routes({ nodes: NODES }), m2Meta())
    renderRoute('/overview')
    await screen.findByTestId('first-run-guide')
    await within(guide()).findByTestId('guide-existing-nodes')
    fireEvent.click(nextButton())
    await screen.findByTestId('guide-scope-confirm', {}, { timeout: 5000 })
    await waitForImportIdle()
    // 精确名称：两个页脚的按钮不能按位置复用同一个实例，否则「开始体检」会带着
    // 「下一步」批次结束后还在退场中的 loading 图标，被读屏念成「loading 开始体检」。
    const start = within(guide()).getByRole('button', { name: '开始体检' })
    expect(start.querySelector('[aria-label="loading"]')).toBeNull()
    expect(start.hasAttribute('aria-busy')).toBe(false)
    expect(within(guide()).getByRole('button', { name: '返回' })).toBeTruthy()
    expect(within(guide()).getByRole('button', { name: '暂缓，稍后再说' })).toBeTruthy()
  })

  it('文件读取期间暂缓按钮禁用，读完后恢复', async () => {
    clearGuideState()
    mockApi(routes({ nodes: NODES }), m2Meta())
    renderRoute('/overview')
    await screen.findByTestId('first-run-guide')
    fireEvent.click(within(guide()).getByRole('tab', { name: '本地 YAML' }))
    const read = deferred<string>()
    const file = new File(['placeholder'], 'a.yaml')
    Object.defineProperty(file, 'text', { value: () => read.promise })
    fireEvent.change(within(guide()).getByLabelText('选择本地订阅文件'), {
      target: { files: [file] },
    })

    expect(await within(guide()).findAllByTestId('guide-file-reading-item')).toHaveLength(1)
    await waitFor(() => expect(deferButton().disabled).toBe(true))
    deferButton().click()
    expect(screen.getByTestId('first-run-guide')).toBeTruthy()
    expect(readGuideState()).toBe('unfinished')

    read.resolve('proxies: []')
    await waitFor(() => expect(deferButton().disabled).toBe(false))
    expect(within(guide()).queryByTestId('guide-file-reading')).toBeNull()
  })

  it('Esc 不静默暂缓或跳过：引导与未完成态都保持', async () => {
    clearGuideState()
    const bridge = installBridge()
    mockApi(routes({ nodes: NODES }), m2Meta())
    renderRoute('/overview')
    await screen.findByTestId('first-run-guide')

    fireEvent.keyDown(window, { key: 'Escape' })

    expect(screen.getByTestId('first-run-guide')).toBeTruthy()
    expectBackgroundIsolated()
    expect(readGuideState()).toBe('unfinished')
    expect(bridge.quitApp).not.toHaveBeenCalled()
  })

  it('零节点：可以暂缓离开，但不能发起空检查', async () => {
    clearGuideState()
    const api = mockApi(routes({ nodes: [] }), m2Meta())
    renderRoute('/overview')
    await screen.findByTestId('first-run-guide')

    fireEvent.click(nextButton())
    await waitFor(() =>
      expect(screen.getByTestId('guide-import-notice').textContent).toContain('请先填写至少一条订阅链接'),
    )
    expect(screen.queryByTestId('guide-scope-confirm')).toBeNull()

    await clickDefer()

    expect(readGuideState()).toBe('unfinished')
    expect(api.count('/api/v1/runs', 'POST')).toBe(0)
  })

  it('暂缓后概览「开始首检」与设置「重新打开引导」都能立即重新打开', async () => {
    clearGuideState()
    mockApi(settingsRoutes({ nodes: NODES }), m2Meta())
    renderRoute('/overview')
    await screen.findByTestId('first-run-guide')
    await clickDefer()

    // 概览入口条保留：手动打开立即生效
    expect(screen.getByTestId('first-run-entry-bar')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '开始首检' }))
    await screen.findByTestId('first-run-guide')
    expectBackgroundIsolated()
    await clickDefer()

    // 设置页入口：导航到设置，切到「缓存与数据」，重新打开引导
    fireEvent.click(document.querySelector('a[href="/settings"]')!)
    fireEvent.click(await screen.findByRole('tab', { name: /缓存与数据/ }))
    await openGuideFromSettings()
    expect(readGuideState()).toBe('unfinished')
  })

  it('暂缓是会话内抑制：导航、重渲染与状态通知不自动重开；重挂载不等于进程重启', async () => {
    clearGuideState()
    mockApi(routes({ nodes: NODES }), m2Meta())
    const first = renderRoute('/overview')
    await screen.findByTestId('first-run-guide')
    await clickDefer()

    // 普通导航来回
    fireEvent.click(document.querySelector('a[href="/nodes"]')!)
    await waitFor(() =>
      expect(document.querySelector('a[href="/nodes"]')?.getAttribute('aria-current')).toBe('page'),
    )
    fireEvent.click(document.querySelector('a[href="/overview"]')!)
    await expectOverviewRoute()
    expect(screen.queryByTestId('first-run-guide')).toBeNull()
    // 非显式的状态通知：应用自己的 change 事件带着 unfinished
    act(() => {
      window.dispatchEvent(new CustomEvent('ipcheck:guide:change', { detail: 'unfinished' }))
    })
    expect(screen.queryByTestId('first-run-guide')).toBeNull()

    // 同一 renderer 内整棵树重挂载（模块内存还在）：仍然不自动重开
    first.unmount()
    renderRoute('/overview')
    await expectOverviewRoute()
    expect(screen.queryByTestId('first-run-guide')).toBeNull()

    // 内存被清空后的新实例：未完成态照常自动打开。这里用 resetGuideSession 模拟 renderer
    // reload / 完整重启之后的内存状态；它证明的是「内存丢失后的行为」，不等于验证过真实的
    // renderer reload、窗口重建或进程重启。
    cleanup()
    resetGuideSession()
    renderRoute('/overview')
    await screen.findByTestId('first-run-guide')
    expectBackgroundIsolated()
  })

  it('设置「恢复自动提示」是显式打开：本会话暂缓过也立即打开', async () => {
    clearGuideState()
    setGuideState('dismissed')
    mockApi(settingsRoutes({ nodes: NODES }), m2Meta())
    renderRoute('/settings/cache')
    await openGuideFromSettings()
    await clickDefer()
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBe('dismissed')

    fireEvent.click(document.querySelector('a[href="/settings"]')!)
    fireEvent.click(await screen.findByRole('tab', { name: /缓存与数据/ }))
    fireEvent.click(await screen.findByRole('button', { name: '恢复自动提示' }))
    await screen.findByTestId('first-run-guide')
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBe('unfinished')
    expectBackgroundIsolated()
  })

  it('同一会话的内存草稿：暂缓再打开保留未提交链接、粘贴、文件、已导入与失败条目，成功项不重复提交', async () => {
    clearGuideState()
    let failBad = true
    const api = mockApi(
      routes({
        nodes: [],
        importResponder: (request) => {
          const body = request.body as ImportSubscriptionRequest
          if (body.kind === 'url' && (body.url ?? '').includes('bad') && failBad) {
            return apiError(502, 'SUB_FETCH_STATUS', '订阅暂不可用')
          }
          return importOk(body)
        },
      }),
      m2Meta(),
    )
    renderRoute('/overview')
    await screen.findByTestId('first-run-guide')

    // 两行链接一好一坏：部分导入失败弹窗 → 选择重新编辑，停在导入页
    setUrl(1, 'https://good.example.com/sub')
    fireEvent.click(within(guide()).getByRole('button', { name: /添加链接/ }))
    setUrl(2, 'https://bad.example.com/sub')
    fireEvent.click(nextButton())
    await screen.findByTestId('guide-skip-prompt')
    fireEvent.click(screen.getByRole('button', { name: '重新编辑' }))
    await waitFor(() => expect(screen.queryByTestId('guide-skip-prompt')).toBeNull())
    await waitForImportIdle()
    // 第三行：还没提交的草稿
    fireEvent.click(within(guide()).getByRole('button', { name: /添加链接/ }))
    setUrl(3, 'https://draft.example.com/sub')
    // 粘贴草稿与文件条目
    fireEvent.click(within(guide()).getByRole('tab', { name: '粘贴内容' }))
    fireEvent.change(within(guide()).getByLabelText('订阅内容'), {
      target: { value: 'proxies:\n  - name: draft\n' },
    })
    fireEvent.click(within(guide()).getByRole('tab', { name: '本地 YAML' }))
    const file = new File(['proxies:\n  - name: f\n'], 'draft.yaml', { type: 'text/yaml' })
    fireEvent.change(within(guide()).getByLabelText('选择本地订阅文件'), {
      target: { files: [file] },
    })
    await waitFor(() => expect(within(guide()).queryByTestId('guide-file-reading')).toBeNull())

    await clickDefer()
    expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(2)

    // 重新打开：全部原样恢复
    fireEvent.click(screen.getByRole('button', { name: '开始首检' }))
    await screen.findByTestId('first-run-guide')
    expect((await within(guide()).findByTestId('guide-file-row')).textContent).toContain('draft.yaml')
    fireEvent.click(within(guide()).getByRole('tab', { name: '粘贴内容' }))
    expect((within(guide()).getByLabelText('订阅内容') as HTMLTextAreaElement).value).toBe(
      'proxies:\n  - name: draft\n',
    )
    fireEvent.click(within(guide()).getByRole('tab', { name: '订阅链接' }))
    const rows = within(guide()).getAllByTestId('guide-url-row')
    expect(rows).toHaveLength(3)
    expect(rows[0]?.getAttribute('data-status')).toBe('success')
    expect(rows[1]?.getAttribute('data-status')).toBe('failed')
    expect(rows[2]?.getAttribute('data-status')).toBe('idle')
    expect((within(rows[2]!).getByLabelText('订阅链接 3') as HTMLInputElement).value).toBe(
      'https://draft.example.com/sub',
    )

    // 继续：成功项不重复提交，只有失败的那一行与新的草稿行再提交
    failBad = false
    fireEvent.click(nextButton())
    await waitFor(() => expect(calls(api, 'POST', '/api/v1/subscriptions')).toHaveLength(4))
    const resubmitted = calls(api, 'POST', '/api/v1/subscriptions')
      .slice(2)
      .map((call) => (call.body as ImportSubscriptionRequest).url)
    expect(resubmitted).toContain('https://bad.example.com/sub')
    expect(resubmitted).toContain('https://draft.example.com/sub')
    expect(resubmitted).not.toContain('https://good.example.com/sub')
  })

  it('草稿只留在内存：暂缓与重开都不写 localStorage、sessionStorage 或 IndexedDB', async () => {
    clearGuideState()
    // 随机合成的哨兵：只记录「是否命中」，不记录任何存储值。
    const sentinel = `synthetic-${crypto.randomUUID()}`
    const originalSetItem = Storage.prototype.setItem
    const hit = { localStorage: false, sessionStorage: false, indexedDB: false }
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(function (this: Storage, key, value) {
      if (String(value).includes(sentinel)) {
        if (this === window.localStorage) hit.localStorage = true
        if (this === window.sessionStorage) hit.sessionStorage = true
      }
      return originalSetItem.call(this, key, value)
    })
    vi.stubGlobal('indexedDB', {
      open: () => {
        hit.indexedDB = true
        throw new Error('IndexedDB 不应被使用')
      },
    })
    try {
      mockApi(routes({ nodes: [] }), m2Meta())
      renderRoute('/overview')
      await screen.findByTestId('first-run-guide')
      setUrl(1, `https://example.com/api/v1/client/subscribe?token=${sentinel}`)
      fireEvent.click(within(guide()).getByRole('tab', { name: '粘贴内容' }))
      fireEvent.change(within(guide()).getByLabelText('订阅内容'), {
        target: { value: `proxies:\n  - name: ${sentinel}\n` },
      })
      await clickDefer()
      fireEvent.click(screen.getByRole('button', { name: '开始首检' }))
      await screen.findByTestId('first-run-guide')
      await clickDefer()
      expect(hit).toEqual({ localStorage: false, sessionStorage: false, indexedDB: false })
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('「进入系统」后不保留下一次的草稿', async () => {
    clearGuideState()
    mockApi(settingsRoutes({ nodes: NODES }), m2Meta())
    renderRoute('/overview')
    await screen.findByTestId('first-run-guide')
    // 一行导入成功的链接 + 一行未提交的草稿
    setUrl(1, `https://example.com/api/v1/client/subscribe?token=${TOKEN}`)
    fireEvent.click(within(guide()).getByRole('button', { name: /添加链接/ }))
    setUrl(2, 'https://draft.example.com/sub')
    await proceedToCheck()
    await screen.findByTestId('guide-step-2')
    await screen.findByRole('heading', { name: '检查已完成' })
    fireEvent.click(screen.getByRole('button', { name: '进入系统' }))
    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())
    expect(readGuideState()).toBe('completed')

    // 走完三步之后的再次打开：导入页从空开始
    fireEvent.click(document.querySelector('a[href="/settings"]')!)
    fireEvent.click(await screen.findByRole('tab', { name: /缓存与数据/ }))
    await openGuideFromSettings()
    expect(within(guide()).getAllByTestId('guide-url-row')).toHaveLength(1)
    expect((within(guide()).getByLabelText('订阅链接 1') as HTMLInputElement).value).toBe('')
  })

  it('暂缓后焦点落到可见可操作的「开始首检」，不落 body', async () => {
    clearGuideState()
    mockApi(routes({ nodes: NODES }), m2Meta())
    renderRoute('/nodes')
    await screen.findByTestId('first-run-guide')
    await waitFor(() => expect(document.activeElement?.tagName).toBe('H2'))

    fireEvent.click(deferButton())
    await expectGuideDeferredToOverview()

    const start = screen.getByRole('button', { name: '开始首检' }) as HTMLButtonElement
    await waitFor(() => expect(document.activeElement).toBe(start))
    expect(start.disabled).toBe(false)
    expect(document.activeElement).not.toBe(document.body)
  })

  it('焦点 fallback：入口条件不成立（已有检查记录）时落到主内容，不落 body', async () => {
    clearGuideState()
    // 已有历史运行：概览不再显示入口条
    mockApi(routes({ nodes: NODES }), m4Meta())
    renderRoute('/nodes')
    await screen.findByTestId('first-run-guide')

    fireEvent.click(deferButton())
    await expectGuideDeferredToOverview()

    expect(screen.queryByTestId('first-run-entry-bar')).toBeNull()
    const main = document.getElementById('main-content')
    expect(main).not.toBeNull()
    await waitFor(() => expect(document.activeElement).toBe(main))
    expect(document.activeElement).not.toBe(document.body)
  })

  it('回焦只跟随这一次暂缓：焦点落定后不会被之后的重渲染抢走', async () => {
    clearGuideState()
    mockApi(routes({ nodes: NODES }), m2Meta())
    renderRoute('/overview')
    await screen.findByTestId('first-run-guide')
    await clickDefer()
    // 用户把焦点移到别的控件
    const refresh = screen.getByRole('button', { name: /刷新数据/ })
    refresh.focus()
    // 走完宿主回焦的整个有界窗口：焦点仍在用户放的位置
    vi.useFakeTimers()
    try {
      act(() => {
        vi.advanceTimersByTime(1000)
      })
    } finally {
      vi.useRealTimers()
    }
    expect(document.activeElement).toBe(refresh)
  })

  it('严格模式（挂载后模拟一次卸载）下暂缓同样干净：背景恢复、不残留隔离', async () => {
    clearGuideState()
    mockApi(routes({ nodes: NODES }), m2Meta())
    render(
      <StrictMode>
        <AppProviders>
          <MemoryRouter initialEntries={['/overview']}>
            <AppRoutes />
          </MemoryRouter>
        </AppProviders>
      </StrictMode>,
    )
    await screen.findByTestId('first-run-guide')
    expectBackgroundIsolated()

    await clickDefer()
    expect(readGuideState()).toBe('unfinished')

    // 再次手动打开也正常
    fireEvent.click(screen.getByRole('button', { name: '开始首检' }))
    await screen.findByTestId('first-run-guide')
    expectBackgroundIsolated()
  })
})
