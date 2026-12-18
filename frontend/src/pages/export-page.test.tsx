import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import type {
  PurityScore,
  DistributionStatus,
  ExportDraft,
  ExportListResponse,
  ExportPreviewResponse,
  ExportRecord,
  ProxyNodeListResponse,
  PullRecordListResponse,
  RecommendationCandidate,
  RecommendationsResponse,
} from '@ipcheck/contracts'
import { DEFAULT_THRESHOLDS, DISTRIBUTION_REAL_CREDENTIALS_SCOPE } from '@ipcheck/contracts'
import { installBridge, m4Meta, renderRoute, resetHarness } from '../test/harness'
import { json, mockApi } from '../test/api-mock'
import type { MockRoute } from '../test/api-mock'

/**
 * 导出页（Stitch 屏 28–40，PRD 5.1.6）：
 * 默认必须写占位凭据、真实凭据需要二次确认、落盘固定 0600；
 * 分发服务与导出历史都只渲染引擎真实返回的记录。
 */

const NODE_ID = 'node-hk'
const FILE_NAME = 'ipcheck-20261105-1600.yaml'

function candidate(): RecommendationCandidate {
  return {
    nodeId: NODE_ID,
    nodeName: '香港-01',
    protocol: 'ss',
    exitIp: '203.0.113.7',
    rank: 1,
    total: 87,
    ai: { key: 'ai', label: 'AI 可用性', score: 40, max: 40, measured: true, detail: 'AI 全通 3/3' },
    latency: {
      key: 'latency',
      label: '延迟表现',
      score: 20,
      max: 25,
      measured: true,
      detail: 'Google 延迟 120 ms（600ms 归零）',
    },
    purityDimension: {
      key: 'purity',
      label: '纯净度',
      score: 25,
      max: 25,
      measured: true,
      detail: '纯净分 ≤100（上限）（有限口径）',
    },
    speed: {
      key: 'speed',
      label: '下载速度',
      score: 10,
      max: 10,
      measured: true,
      detail: '下载 45 Mbps',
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
      unmeasured: ['机房 ASN（−25）'],
      breakdown: [
        {
          key: 'datacenter-asn',
          label: '机房 ASN（−25）',
          status: 'unknown',
          measured: false,
          count: 0,
          unitDeduct: 25,
          deducted: 0,
          detail: '数据源未配置',
        },
      ],
    },
    latencyMs: 120,
    mbps: 45,
    eligible: true,
  }
}

function recommendations(): RecommendationsResponse {
  return {
    hasRun: true,
    runId: 'run-1',
    report: {
      generatedAt: '2026-11-05T16:00:00+08:00',
      runId: 'run-1',
      runFinishedAt: '2026-11-05T15:59:00+08:00',
      thresholds: DEFAULT_THRESHOLDS,
      evaluated: 1,
      eligible: 1,
      candidates: [candidate()],
      nonCandidates: [],
      explain: ['综合分 = AI 40 + 延迟 25 + 纯净度 25 + 速度 10'],
    },
  }
}

const DRAFT: ExportDraft = {
  template: 'minimal',
  placeholder: true,
  nodeIds: [],
  mixedPort: 7890,
  sortByScore: true,
}

const NODES: ProxyNodeListResponse = {
  items: [
    {
      id: NODE_ID,
      subscriptionId: 'sub-1',
      name: '香港-01',
      protocol: 'ss',
      host: 'hk.example.com',
      port: 8388,
      transport: '',
      tls: true,
      hasCredential: true,
      createdAt: '2026-11-05T00:00:00Z',
      updatedAt: '2026-11-05T00:00:00Z',
    },
  ],
  total: 1,
  matched: 1,
}

const RECORD: ExportRecord = {
  id: 'exp-1',
  createdAt: '2026-11-05T16:00:00+08:00',
  template: 'minimal',
  nodeCount: 1,
  credentialMode: 'placeholder',
  fileName: FILE_NAME,
  validatedAt: '2026-11-05T16:00:01+08:00',
  nodeIds: [NODE_ID],
}

function previewBody(realCredentials: boolean, overrides: Partial<ExportPreviewResponse> = {}) {
  return {
    content: realCredentials
      ? 'proxies:\n  - name: "香港-01"\n    password: "real-pass"\n'
      : 'proxies:\n  - name: "香港-01"\n    password: "<YOUR_PASSWORD>"\n',
    fileName: FILE_NAME,
    credential: realCredentials ? 'real' : 'placeholder',
    valid: true,
    ...overrides,
  }
}

interface HarnessState {
  distribution: DistributionStatus
  pulls: PullRecordListResponse
  exports: ExportListResponse
  created: unknown[]
  saved: unknown[]
  authorizations: unknown[]
  revocations: number
  authorizeError: string | null
  confirmResult: boolean
  previewOverride: Partial<ExportPreviewResponse> | null
  createExportError: string | null
  saveExportError: string | null
}

function unauthorized() {
  return {
    realCredentialsAuthorized: false,
    reason: '未授权真实凭据分发',
    scope: DISTRIBUTION_REAL_CREDENTIALS_SCOPE,
  }
}

function authorized() {
  return {
    realCredentialsAuthorized: true,
    reason: '已授权',
    scope: DISTRIBUTION_REAL_CREDENTIALS_SCOPE,
    draftFingerprint: 'abcdef1234567890',
    contentDigest: 'fedcba0987654321',
    expiresAt: '2026-11-05T18:40:00+08:00',
  }
}

function state(): HarnessState {
  return {
    distribution: { running: false, token: 'token-old', portShifted: false, authorization: unauthorized() },
    pulls: { items: [], total: 0, retentionDays: 30 },
    exports: { items: [RECORD], total: 1 },
    created: [],
    saved: [],
    authorizations: [],
    revocations: 0,
    authorizeError: null,
    confirmResult: true,
    previewOverride: null,
    createExportError: null,
    saveExportError: null,
  }
}

function routes(store: HarnessState): MockRoute[] {
  const running: DistributionStatus = {
    running: true,
    port: 18090,
    address: '127.0.0.1:18090',
    url: 'http://127.0.0.1:18090/sub/token-old.yaml',
    token: 'token-old',
    portShifted: true,
    requestedPort: 18080,
    startedAt: '2026-11-05T16:10:00+08:00',
    authorization: unauthorized(),
  }

  return [
    { method: 'GET', path: '/api/v1/recommendations', respond: () => json(recommendations()) },
    { method: 'GET', path: '/api/v1/nodes', respond: () => json(NODES) },
    { method: 'GET', path: '/api/v1/exports/draft', respond: () => json(DRAFT) },
    { method: 'PUT', path: '/api/v1/exports/draft', respond: () => json(DRAFT) },
    {
      method: 'POST',
      path: '/api/v1/exports/preview',
      respond: (request) => {
        const body = request.body as { draft: ExportDraft }
        const real = body.draft.placeholder === false
        return json(previewBody(real, store.previewOverride ?? {}))
      },
    },
    {
      method: 'POST',
      path: '/api/v1/exports/save',
      respond: (request) => {
        if (store.saveExportError) {
          return json({ error: { code: 'SAVE_FAILED', message: store.saveExportError } }, 500)
        }
        store.saved.push(request.body)
        return json(
          {
            path: `/tmp/ipcheck/exports/${FILE_NAME}`,
            fileName: FILE_NAME,
            content: previewBody(false).content,
            credential: 'placeholder',
            fileMode: '0600',
            dirMode: '0700',
          },
          201,
        )
      },
    },
    {
      method: 'GET',
      path: '/api/v1/exports',
      respond: () => json(store.exports),
    },
    {
      method: 'POST',
      path: '/api/v1/exports',
      respond: (request) => {
        if (store.createExportError) {
          return json({ error: { code: 'CREATE_FAILED', message: store.createExportError } }, 500)
        }
        store.created.push(request.body)
        return json({
          record: RECORD,
          content: previewBody(false).content,
          fileName: FILE_NAME,
          path: `/tmp/ipcheck/exports/${FILE_NAME}`,
        })
      },
    },
    {
      method: 'GET',
      path: /^\/api\/v1\/exports\/[^/]+$/,
      respond: () =>
        json({ record: store.exports.items[0] ?? RECORD, content: previewBody(false).content, fileName: FILE_NAME }),
    },
    {
      method: 'GET',
      path: '/api/v1/distribution',
      respond: () => json(store.distribution),
    },
    {
      method: 'POST',
      path: '/api/v1/distribution/start',
      respond: () => {
        store.distribution = running
        store.pulls = {
          items: [
            {
              id: 'pull-1',
              at: '2026-11-05T16:12:00+08:00',
              client: 'mihomo',
              ip: '127.0.0.1',
              template: 'minimal',
              status: 200,
              note: 'ok',
            },
            {
              id: 'pull-2',
              at: '2026-11-05T16:13:00+08:00',
              client: 'mihomo',
              ip: '127.0.0.1',
              template: '',
              status: 401,
              note: '令牌失效',
            },
          ],
          total: 2,
          retentionDays: 30,
        }
        return json(store.distribution)
      },
    },
    {
      method: 'POST',
      path: '/api/v1/distribution/stop',
      respond: () => {
        store.distribution = { running: false, token: 'token-old', portShifted: false, authorization: unauthorized() }
        return json(store.distribution)
      },
    },
    {
      method: 'POST',
      path: '/api/v1/distribution/token/reset',
      respond: () => {
        store.distribution = {
          ...store.distribution,
          token: 'token-new',
          url: 'http://127.0.0.1:18090/sub/token-new.yaml',
          authorization: unauthorized(),
        }
        return json(store.distribution)
      },
    },
    {
      method: 'POST',
      path: '/api/v1/distribution/authorize',
      respond: (request) => {
        store.authorizations.push(request.body)
        if (store.authorizeError) {
          return json({ error: { code: store.authorizeError, message: '授权内容与当前导出草稿不一致，请刷新后重新确认' } }, 409)
        }
        const body = request.body as { scope: string; confirmRealCredentials: boolean }
        if (body.scope !== DISTRIBUTION_REAL_CREDENTIALS_SCOPE || !body.confirmRealCredentials) {
          return json({ error: { code: 'CONFIRM_REQUIRED', message: '需要明确确认' } }, 400)
        }
        store.distribution = { ...store.distribution, authorization: authorized() }
        return json({
          authorized: true,
          scope: DISTRIBUTION_REAL_CREDENTIALS_SCOPE,
          credential: 'real',
          draftFingerprint: 'abcdef1234567890',
          contentDigest: 'fedcba0987654321',
          expiresAt: '2026-11-05T18:40:00+08:00',
        })
      },
    },
    {
      method: 'POST',
      path: '/api/v1/distribution/revoke',
      respond: () => {
        store.revocations += 1
        store.distribution = { ...store.distribution, authorization: unauthorized() }
        return json({ authorized: false, revoked: true })
      },
    },
    { method: 'GET', path: '/api/v1/distribution/pulls', respond: () => json(store.pulls) },
  ]
}

async function openQuickTab() {
  // 快速导出是默认 Tab；等预览真正拿到内容，确保请求链路已经跑完
  return screen.findByLabelText('配置预览内容')
}

describe('ExportPage 快速导出', () => {
  beforeEach(() => {
    resetHarness()
    installBridge()
  })

  it('UI-04：纯净分≥75 预设只认完整实测，有限上限/未测量/非有限值不冒充达标', async () => {
    const store = state()
    const base = candidate()
    const withPurity = (id: string, purity: PurityScore): RecommendationCandidate => ({
      ...base,
      nodeId: id,
      nodeName: id,
      purity,
    })
    const limited80: PurityScore = {
      ...base.purity,
      score: 80,
      finalScore: 80,
      limited: true,
      rating: '干净',
      ratingKey: 'clean',
    }
    const resp = recommendations()
    resp.report.candidates = [
      // 有限口径上限 80：真实下限未知，不得算进「纯净分 ≥75」
      withPurity('node-limited', limited80),
      // 六维全实测的 80：确定结论，入选
      withPurity('node-full', { ...limited80, limited: false, unmeasured: [] }),
      // 未测量：score 0 不冒充，也不冒充达标
      withPurity('node-unmeasured', { ...base.purity, measured: false, score: 0 }),
      // 非有限输入：归一化后不得当作达标
      withPurity('node-nan', { ...base.purity, score: Number.NaN }),
    ]
    resp.report.evaluated = 4
    const routesForThis: MockRoute[] = routes(store).filter(
      (route) => route.path !== '/api/v1/recommendations',
    )
    mockApi(
      [
        ...routesForThis,
        { method: 'GET', path: '/api/v1/recommendations', respond: () => json(resp) },
      ],
      m4Meta(),
    )
    renderRoute('/export')

    // 等待页面数据加载完成后再查找预设按钮
    await openQuickTab()

    const preset = await screen.findByRole('button', { name: /纯净分 ≥75 · 1/ })
    expect(preset.hasAttribute('disabled')).toBe(false)
  })

  it('默认写占位凭据，生成时不需要确认真实凭据', async () => {
    const store = state()
    const api = mockApi(routes(store), m4Meta())
    renderRoute('/export')

    const preview = await openQuickTab()
    expect(preview.textContent).toContain('<YOUR_PASSWORD>')
    expect(preview.textContent).not.toContain('real-pass')
    expect(screen.getByText('占位凭据')).toBeTruthy()
    // 验证文件名标签包含下载时追加唯一后缀的提示
    expect(screen.getByText(/下载时追加唯一后缀/)).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: '生成并下载' }))

    await waitFor(() => expect(api.count('/api/v1/exports', 'POST')).toBe(1))
    const created = store.created.at(0) as { draft: ExportDraft; confirmRealCredentials: boolean }
    expect(created.confirmRealCredentials).toBe(false)
    expect(created.draft.placeholder).toBe(true)
    expect(created.draft.nodeIds).toEqual([NODE_ID])

    // 成功时显示已保存状态，包含 API 返回的实际路径
    expect(await screen.findByText('已保存')).toBeTruthy()
    expect(screen.getByText(/文件位置：\/tmp\/ipcheck\/exports\//)).toBeTruthy()
  })

  it('关闭占位后用产品内受控对话框二次确认：写明范围与失效影响，取消不发请求', async () => {
    const store = state()
    const api = mockApi(routes(store), m4Meta())
    const nativeConfirm = vi.spyOn(window, 'confirm')
    renderRoute('/export')

    await openQuickTab()
    fireEvent.click(screen.getByLabelText(/写入占位凭据/))

    // 预览跟着草稿重新生成：凭据口径变成真实
    await waitFor(() => expect(screen.getByText('真实凭据')).toBeTruthy())

    const trigger = screen.getByRole('button', { name: '生成并下载' })
    trigger.focus()
    fireEvent.click(trigger)

    const dialog = await screen.findByRole('alertdialog', { name: /导出写入真实凭据/ })
    // 凭据范围 / 失效影响 / 危险动作三段说明必须落在确认框里
    expect(dialog.textContent).toContain('模板「精简配置」')
    expect(dialog.textContent).toContain('1 个节点')
    expect(dialog.textContent).toContain('真实密码 / UUID')
    expect(dialog.textContent).toContain('不会自动失效')
    expect(dialog.textContent).toContain('0600')
    expect(dialog.textContent).toContain('确认后立即写入真实凭据')
    // 初始焦点落在「取消」（PRD 5.3.1（4）退出确认基线）
    expect(document.activeElement).toBe(within(dialog).getByRole('button', { name: '取消' }))

    fireEvent.click(within(dialog).getByRole('button', { name: '取消' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(api.count('/api/v1/exports', 'POST')).toBe(0)
    expect(store.created).toHaveLength(0)
    // 焦点归还触发按钮
    expect(document.activeElement).toBe(trigger)

    fireEvent.click(trigger)
    const confirmed = await screen.findByRole('alertdialog')
    fireEvent.click(
      within(confirmed).getByRole('button', { name: '确认写入真实凭据' }),
    )
    await waitFor(() => expect(api.count('/api/v1/exports', 'POST')).toBe(1))
    const created = store.created.at(0) as { draft: ExportDraft; confirmRealCredentials: boolean }
    expect(created.confirmRealCredentials).toBe(true)
    expect(created.draft.placeholder).toBe(false)
    // 同步 window.confirm 已彻底退场
    expect(nativeConfirm).not.toHaveBeenCalled()
  })

  it('受控对话框按 Escape 等价取消，焦点回到触发按钮且不发写请求', async () => {
    const store = state()
    const api = mockApi(routes(store), m4Meta())
    renderRoute('/export')

    await openQuickTab()
    fireEvent.click(screen.getByLabelText(/写入占位凭据/))
    await waitFor(() => expect(screen.getByText('真实凭据')).toBeTruthy())

    const trigger = screen.getByRole('button', { name: '仅下载预览' })
    trigger.focus()
    fireEvent.click(trigger)
    const dialog = await screen.findByRole('alertdialog')

    // Tab 焦点圈定在对话框内：从最后一枚按钮继续 Tab 不会逃到页面
    const confirmButton = within(dialog).getByRole('button', { name: '确认写入真实凭据' })
    confirmButton.focus()
    fireEvent.keyDown(dialog, { key: 'Tab' })
    expect(dialog.contains(document.activeElement)).toBe(true)
    expect(document.activeElement).not.toBe(confirmButton)

    fireEvent.keyDown(dialog, { key: 'Escape' })

    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(api.count('/api/v1/exports/save', 'POST')).toBe(0)
    expect(document.activeElement).toBe(trigger)
  })

  it('结构校验失败时如实标注原因，不伪装成通过', async () => {
    const store = state()
    store.previewOverride = { valid: false, validationError: '第 1 个节点缺少 server' }
    mockApi(routes(store), m4Meta())
    renderRoute('/export')

    await openQuickTab()
    expect(await screen.findByText(/校验失败：第 1 个节点缺少 server/)).toBeTruthy()
    expect(screen.queryByText(/结构校验通过/)).toBeNull()
  })

  it('UI-S04：生成并下载失败时显示 alert 错误、保留草稿和已选节点、不产生伪历史', async () => {
    const store = state()
    store.createExportError = '磁盘空间不足，无法写入文件'
    const api = mockApi(routes(store), m4Meta())
    renderRoute('/export')

    await openQuickTab()

    // 记录失败前的草稿状态
    const portInput = screen.getByLabelText('导出配置 mixed-port') as HTMLInputElement
    expect(portInput.value).toBe('7890')

    // 点击生成并下载
    fireEvent.click(screen.getByRole('button', { name: '生成并下载' }))

    // 等待请求完成
    await waitFor(() => expect(api.count('/api/v1/exports', 'POST')).toBe(1))

    // 验证错误显示（Banner 标题 + 描述）
    expect(await screen.findByText('导出失败')).toBeTruthy()
    expect(screen.getByText(/磁盘空间不足/)).toBeTruthy()

    // 验证草稿值保留（端口仍然是 7890）
    expect(portInput.value).toBe('7890')

    // 验证已选节点保留
    expect(screen.getByText(/已选节点（1）/)).toBeTruthy()

    // 验证没有成功状态显示
    expect(screen.queryByText('已保存')).toBeNull()

    // 验证导出历史没有新增记录（store.created 被调用但失败不应写历史）
    fireEvent.click(screen.getByRole('tab', { name: '导出历史' }))
    const historyTable = await screen.findByRole('table', { name: '导出历史' })
    // 只有初始的 1 条记录，没有新增失败记录
    expect(within(historyTable).getAllByRole('row').length).toBe(2) // header + 1 data row
  })

  it('UI-S04：仅下载预览失败时显示 alert 错误', async () => {
    const store = state()
    store.saveExportError = '文件路径无效'
    mockApi(routes(store), m4Meta())
    renderRoute('/export')

    await openQuickTab()

    fireEvent.click(screen.getByRole('button', { name: '仅下载预览' }))

    // 验证错误显示
    expect(await screen.findByText('导出失败')).toBeTruthy()
    expect(screen.getByText(/文件路径无效/)).toBeTruthy()

    // 验证没有成功状态
    expect(screen.queryByText('已保存')).toBeNull()
  })

  it('UI-S04：失败后修改草稿重试成功，旧错误清除且显示 API 返回的实际路径', async () => {
    const store = state()
    store.createExportError = '首次失败：权限不足'
    const api = mockApi(routes(store), m4Meta())
    renderRoute('/export')

    await openQuickTab()

    // 第一次失败
    fireEvent.click(screen.getByRole('button', { name: '生成并下载' }))
    await waitFor(() => expect(api.count('/api/v1/exports', 'POST')).toBe(1))

    expect(await screen.findByText('导出失败')).toBeTruthy()
    expect(screen.getByText(/首次失败：权限不足/)).toBeTruthy()

    // 用户修改草稿
    const portInput = screen.getByLabelText('导出配置 mixed-port')
    fireEvent.change(portInput, { target: { value: '7891' } })

    // 清除错误标志，模拟问题已解决
    store.createExportError = null

    // 重试
    fireEvent.click(screen.getByRole('button', { name: '生成并下载' }))
    await waitFor(() => expect(api.count('/api/v1/exports', 'POST')).toBe(2))

    // 验证旧错误已清除
    expect(screen.queryByText('导出失败')).toBeNull()
    expect(screen.queryByText(/首次失败/)).toBeNull()

    // 验证成功状态显示，包含 API 返回的实际路径
    expect(await screen.findByText('已保存')).toBeTruthy()
    expect(screen.getByText(/文件位置：\/tmp\/ipcheck\/exports\//)).toBeTruthy()
  })

  it('UI-S04：敏感凭据信息已脱敏，显示通用安全提示', async () => {
    const store = state()
    // 模拟后端返回包含敏感信息的错误（实际场景：调试信息泄露）
    store.createExportError = '写入失败：/tmp/exports/file.yaml (credential: password123)'
    mockApi(routes(store), m4Meta())
    renderRoute('/export')

    await openQuickTab()

    fireEvent.click(screen.getByRole('button', { name: '生成并下载' }))
    await waitFor(() => expect(screen.queryByText('导出失败')).toBeTruthy())

    // 验证敏感信息已脱敏（不显示原始凭据）
    expect(screen.queryByText(/password123/)).toBeNull()
    expect(screen.queryByText(/credential: password/)).toBeNull()

    // 验证显示通用安全提示（包含操作失败和重试指引）
    expect(screen.getByText(/权限不足或配置错误/)).toBeTruthy()
    expect(screen.getByText(/请检查后重试/)).toBeTruthy()
  })

  it('UI-S04：脱敏各类敏感模式（token、URL 认证、api_key）', async () => {
    const store = state()
    mockApi(routes(store), m4Meta())
    renderRoute('/export')
    await openQuickTab()

    // 测试 token 模式
    store.createExportError = '导出失败：token: abc123def456'
    fireEvent.click(screen.getByRole('button', { name: '生成并下载' }))
    await waitFor(() => expect(screen.queryByText('导出失败')).toBeTruthy())
    expect(screen.queryByText(/abc123def456/)).toBeNull()
    expect(screen.getByText(/请检查后重试/)).toBeTruthy()

    // 测试 URL 认证模式
    store.createExportError = '连接失败：http://admin:secret@api.example.com/export'
    fireEvent.click(screen.getByRole('button', { name: '生成并下载' }))
    await waitFor(() => expect(screen.queryByText('导出失败')).toBeTruthy())
    expect(screen.queryByText(/admin:secret/)).toBeNull()
    expect(screen.getByText(/网络请求失败/)).toBeTruthy()

    // 测试 api_key 模式
    store.createExportError = '导出写入失败 api_key=sk-proj-1234567890abcdef'
    fireEvent.click(screen.getByRole('button', { name: '生成并下载' }))
    await waitFor(() => expect(screen.queryByText('导出失败')).toBeTruthy())
    expect(screen.queryByText(/sk-proj-1234567890abcdef/)).toBeNull()
  })

  it('UI-S04：安全错误原样显示，仍可辨识问题', async () => {
    const store = state()
    mockApi(routes(store), m4Meta())
    renderRoute('/export')
    await openQuickTab()

    // 测试安全错误（磁盘空间）
    store.createExportError = '磁盘空间不足，无法写入文件'
    fireEvent.click(screen.getByRole('button', { name: '生成并下载' }))
    await waitFor(() => expect(screen.queryByText('导出失败')).toBeTruthy())
    // 安全错误应原样显示，帮助用户诊断问题
    expect(screen.getByText('磁盘空间不足，无法写入文件')).toBeTruthy()

    // 测试安全错误（文件路径）
    store.createExportError = '文件路径无效'
    fireEvent.click(screen.getByRole('button', { name: '生成并下载' }))
    await waitFor(() => expect(screen.queryByText('导出失败')).toBeTruthy())
    expect(screen.getByText('文件路径无效')).toBeTruthy()
  })

  it('UI-S04：下载预览失败时同样脱敏敏感信息', async () => {
    const store = state()
    store.saveExportError = '保存失败 pwd: mysecret123'
    mockApi(routes(store), m4Meta())
    renderRoute('/export')
    await openQuickTab()

    fireEvent.click(screen.getByRole('button', { name: '仅下载预览' }))
    await waitFor(() => expect(screen.queryByText('导出失败')).toBeTruthy())

    // 验证密码已脱敏
    expect(screen.queryByText(/mysecret123/)).toBeNull()
    expect(screen.getByText(/权限不足或配置错误/)).toBeTruthy()
  })
})

describe('ExportPage 导出服务', () => {
  beforeEach(() => {
    resetHarness()
    installBridge()
  })

  it('启动服务后给出真实地址、端口顺延警示与拉取记录', async () => {
    const store = state()
    mockApi(routes(store), m4Meta())
    renderRoute('/export')

    await openQuickTab()
    fireEvent.click(screen.getByRole('tab', { name: '导出服务' }))

    expect(await screen.findByText('服务已停止')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '启动服务' }))

    expect(await screen.findByText('订阅地址已变更')).toBeTruthy()
    expect(screen.getByText(/请求端口 18080 被占用，已顺延到 18090/)).toBeTruthy()
    // attempt3：配置示例也会联动展示地址，这里断言「地址可见」而非「唯一」
    expect((await screen.findAllByText(/127\.0\.0\.1:18090\/sub\/token-old\.yaml/)).length).toBeGreaterThan(0)

    const pulls = await screen.findByRole('table', { name: '拉取记录' })
    expect(within(pulls).getByText('200 · ok')).toBeTruthy()
    expect(within(pulls).getByText('401 · 令牌失效')).toBeTruthy()
  })

  it('重置令牌走受控确认：取消不发请求，确认后地址随之变化', async () => {
    const store = state()
    const api = mockApi(routes(store), m4Meta())
    renderRoute('/export')

    await openQuickTab()
    fireEvent.click(screen.getByRole('tab', { name: '导出服务' }))
    await screen.findByText('服务已停止')

    fireEvent.click(screen.getByRole('button', { name: '重置令牌' }))
    const dialog = await screen.findByRole('alertdialog', { name: /重置分发令牌/ })
    expect(dialog.textContent).toContain('旧订阅地址立即失效')
    expect(dialog.textContent).toContain('已配置该地址的客户端')
    expect(dialog.textContent).toContain('旧令牌无法恢复')

    fireEvent.click(within(dialog).getByRole('button', { name: '取消' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(api.count('/api/v1/distribution/token/reset', 'POST')).toBe(0)
    expect(screen.queryByText('token-new')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: '重置令牌' }))
    const confirmed = await screen.findByRole('alertdialog')
    fireEvent.click(within(confirmed).getByRole('button', { name: '确认重置' }))
    expect(await screen.findByText('token-new')).toBeTruthy()
  })

  it('Task 9：运行中服务给出真实二维码、分段客户端接入指引与 LAN 状态', async () => {
    const store = state()
    mockApi(routes(store), m4Meta())
    renderRoute('/export')

    await openQuickTab()
    fireEvent.click(screen.getByRole('tab', { name: '导出服务' }))
    expect(await screen.findByText('服务已停止')).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: '启动服务' }))
    expect((await screen.findAllByText(/127\.0\.0\.1:18090\/sub\/token-old\.yaml/)).length).toBeGreaterThan(0)

    // 真实二维码：内联 SVG，且有可读的可达性名称
    const qr = screen.getByRole('img', { name: '订阅地址二维码' })
    expect(qr.tagName.toLowerCase()).toBe('svg')

    // 客户端分段指引（PRD 5.1.6：Clash Verge / Stash / Shadowrocket + 配置示例）
    expect(screen.getByRole('button', { name: 'Clash Verge' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Stash' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Shadowrocket' })).toBeTruthy()
    // 默认 Clash Verge 段：配置示例联动真实订阅地址
    expect(screen.getByText(/proxy-providers/)).toBeTruthy()

    // 切到 Shadowrocket 段：步骤随客户端变化
    fireEvent.click(screen.getByRole('button', { name: 'Shadowrocket' }))
    expect(screen.getByText(/在 Shadowrocket 中/)).toBeTruthy()

    // LAN 状态如实展示：未开局域网时明确「仅本机」，并写明令牌门禁边界
    expect(screen.getByText('仅本机 127.0.0.1')).toBeTruthy()
    expect(screen.getAllByText(/令牌即唯一门禁/).length).toBeGreaterThan(0)
  })

  it('Task 9 attempt3：二维码内容超长时给出可操作错误，不静默消失', async () => {
    const store = state()
    const longHost = `${'a'.repeat(120)}.example.com`
    store.distribution = {
      running: true,
      port: 18080,
      address: `${longHost}:18080`,
      url: `http://${longHost}:18080/sub/token-old.yaml`,
      token: 'token-old',
      portShifted: false,
      authorization: unauthorized(),
    }
    mockApi(routes(store), m4Meta())
    renderRoute('/export')

    await openQuickTab()
    fireEvent.click(screen.getByRole('tab', { name: '导出服务' }))
    expect(await screen.findByText(/地址过长，无法生成二维码/)).toBeTruthy()
    expect(screen.queryByRole('img', { name: '订阅地址二维码' })).toBeNull()
  })

  it('Task 9 attempt4：LAN 无本机地址时如实显示「运行中 · 未检测到本机局域网地址」，复制禁用并说明原因', async () => {
    const store = state()
    store.distribution = {
      running: true,
      listenScope: 'lan',
      lanAddressUnavailable: true,
      token: 'token-old',
      portShifted: false,
      authorization: unauthorized(),
    }
    mockApi(routes(store), m4Meta())
    renderRoute('/export')

    await openQuickTab()
    fireEvent.click(screen.getByRole('tab', { name: '导出服务' }))

    // 徽标：running=true 必须显示运行中，但不得出现 undefined 或「服务已停止」
    expect(await screen.findByText('运行中 · 未检测到本机局域网地址')).toBeTruthy()
    expect(screen.queryByText(/undefined/)).toBeNull()
    expect(screen.queryByText('服务已停止')).toBeNull()

    // 订阅地址行：明确不可用，而不是显示「服务未启动」
    expect(screen.getByText(/订阅地址不可用/)).toBeTruthy()
    expect(screen.queryByText('服务未启动')).toBeNull()

    // 复制地址按钮禁用（无地址可复制）
    expect(
      (screen.getByRole('button', { name: '复制地址' }) as HTMLButtonElement).disabled,
    ).toBe(true)

    // 副标题随监听范围动态（不再硬编码「仅监听 127.0.0.1」）
    expect(screen.getByText('局域网监听')).toBeTruthy()

    // 客户端接入卡：说明原因与出路，不显示误导性的「服务启动后出现二维码」
    expect(screen.getByText(/检测到本机局域网地址后/)).toBeTruthy()
    expect(screen.queryByText('服务启动后出现二维码')).toBeNull()
  })
})

describe('ExportPage 其他', () => {
  it('表23：候选可分组搜索，组级全选写入已选，已选列表支持移除本组', async () => {
    // 本用例不在带 beforeEach 的 describe 里：显式从「引导已完成」起步，
    // 否则首检全窗引导会自动打开，背景（导出页）对读屏与键盘都不可见。
    resetHarness()
    const store = state()
    const api = mockApi(routes(store), m4Meta())
    installBridge()
    renderRoute('/export')
    await openQuickTab()

    fireEvent.change(screen.getByLabelText('候选搜索'), { target: { value: '不存在的节点' } })
    expect(screen.queryByLabelText('全选分组 订阅 sub-1')).toBeNull()

    // 候选筛选：先清空选择，测试空选择下的过滤行为
    fireEvent.change(screen.getByLabelText('候选搜索'), { target: { value: '' } })
    // 取消全选，使选择为空
    fireEvent.click(screen.getByLabelText('全选分组 订阅 sub-1'))
    await waitFor(() =>
      expect(screen.queryByRole('button', { name: '移除本组' })).toBeNull(),
    )

    // 空选择下「已选」过滤没有分组行；「未选」过滤则仍然可见
    fireEvent.change(screen.getByLabelText('候选筛选'), { target: { value: 'picked' } })
    expect(screen.queryByLabelText('全选分组 订阅 sub-1')).toBeNull()
    fireEvent.change(screen.getByLabelText('候选筛选'), { target: { value: 'unpicked' } })
    expect(screen.getByLabelText('全选分组 订阅 sub-1')).toBeTruthy()
    expect(api.count('/api/v1/exports', 'POST')).toBe(0)
  })
})

describe('ExportPage 导出历史', () => {
  beforeEach(() => {
    resetHarness()
    installBridge()
  })

  it('记录表来自引擎，查看时按记录重建内容', async () => {
    const store = state()
    mockApi(routes(store), m4Meta())
    renderRoute('/export')

    await openQuickTab()
    fireEvent.click(screen.getByRole('tab', { name: '导出历史' }))

    const table = await screen.findByRole('table', { name: '导出历史' })
    expect(within(table).getByText('minimal')).toBeTruthy()
    expect(within(table).getByText('占位符')).toBeTruthy()

    fireEvent.click(within(table).getByRole('button', { name: '查看' }))
    const content = await screen.findByLabelText('导出记录内容')
    expect(content.textContent).toContain(`proxies:`)
    expect(screen.getByText(/导出记录 exp-1/)).toBeTruthy()
  })

  it('历史详情如实展示当时的端口与顺序口径（自定义导出）', async () => {
    const store = state()
    store.exports = {
      items: [{ ...RECORD, mixedPort: 17890, sortByScore: false, resolvedNodeIds: [NODE_ID] }],
      total: 1,
    }
    mockApi(routes(store), m4Meta())
    renderRoute('/export')

    await openQuickTab()
    fireEvent.click(screen.getByRole('tab', { name: '导出历史' }))
    const table = await screen.findByRole('table', { name: '导出历史' })
    fireEvent.click(within(table).getByRole('button', { name: '查看' }))
    await screen.findByLabelText('导出记录内容')

    expect(screen.getByText(/端口 17890 · 按节点管理顺序/)).toBeTruthy()
    expect(screen.getByText(/不会随后续检查结果变化/)).toBeTruthy()
  })

  it('老记录缺字段时按文档口径回落，不编造参数', async () => {
    mockApi(routes(state()), m4Meta())
    renderRoute('/export')

    await openQuickTab()
    fireEvent.click(screen.getByRole('tab', { name: '导出历史' }))
    const table = await screen.findByRole('table', { name: '导出历史' })
    fireEvent.click(within(table).getByRole('button', { name: '查看' }))
    await screen.findByLabelText('导出记录内容')

    expect(screen.getByText(/端口 7890 · 按综合分排序/)).toBeTruthy()
  })

  it('表23：候选搜索不隐藏已选面板（Qoder v4 第3项边界回归）', async () => {
    const store = state()
    mockApi(routes(store), m4Meta())
    renderRoute('/export')
    await openQuickTab()

    // 默认已选=通过门槛全集 → 已选面板有内容
    expect(await screen.findByText(/已选节点（1）/)).toBeTruthy()
    // 输入不命中的关键词：候选列表隐藏，但已选面板必须仍然可见
    fireEvent.change(screen.getByLabelText('候选搜索'), { target: { value: '不存在的节点' } })
    expect(screen.queryByLabelText('全选分组 订阅 sub-1')).toBeNull()
    expect(await screen.findByText(/已选节点（1）/)).toBeTruthy()
  })

  it('表27：历史含编号列，重新生成按记录参数重发 POST 并提示', async () => {
    const store = state()
    const api = mockApi(routes(store), m4Meta())
    renderRoute('/export')

    fireEvent.click(await screen.findByRole('tab', { name: '导出历史' }))
    const historyTable = await screen.findByRole('table', { name: '导出历史' })
    expect(historyTable.textContent).toContain('exp-1')
    fireEvent.click(within(historyTable).getByRole('button', { name: '重新生成' }))

    await waitFor(() => expect(api.count('/api/v1/exports', 'POST')).toBe(1))
    const created = store.created.at(0) as { draft: ExportDraft; confirmRealCredentials: boolean }
    expect(created.draft.template).toBe('minimal')
    expect(created.draft.nodeIds).toEqual([NODE_ID])
    expect(created.draft.placeholder).toBe(true)
    expect((created.draft.mixedPort ?? 7890)).toBe(7890)
    expect(created.confirmRealCredentials).toBe(false)
    expect(await screen.findByTestId('regen-note')).toBeTruthy()
  })

  it('真实凭据记录重新生成走受控确认：取消不发请求，确认后按真实口径重发', async () => {
    const store = state()
    store.exports = { items: [{ ...RECORD, credentialMode: 'real' }], total: 1 }
    const api = mockApi(routes(store), m4Meta())
    renderRoute('/export')

    fireEvent.click(await screen.findByRole('tab', { name: '导出历史' }))
    const historyTable = await screen.findByRole('table', { name: '导出历史' })
    expect(within(historyTable).getByText('真实凭据')).toBeTruthy()

    fireEvent.click(within(historyTable).getByRole('button', { name: '重新生成' }))
    const dialog = await screen.findByRole('alertdialog', { name: /按真实凭据记录重新生成/ })
    expect(dialog.textContent).toContain('exp-1')
    expect(dialog.textContent).toContain('0600')
    expect(dialog.textContent).toContain('旧文件不会被删除或改写')

    fireEvent.click(within(dialog).getByRole('button', { name: '取消' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(api.count('/api/v1/exports', 'POST')).toBe(0)
    expect(screen.queryByTestId('regen-note')).toBeNull()

    fireEvent.click(within(historyTable).getByRole('button', { name: '重新生成' }))
    const confirmed = await screen.findByRole('alertdialog')
    fireEvent.click(
      within(confirmed).getByRole('button', { name: '重新生成真实凭据文件' }),
    )

    await waitFor(() => expect(api.count('/api/v1/exports', 'POST')).toBe(1))
    const created = store.created.at(0) as { draft: ExportDraft; confirmRealCredentials: boolean }
    expect(created.confirmRealCredentials).toBe(true)
    expect(created.draft.placeholder).toBe(false)
    expect(await screen.findByTestId('regen-note')).toBeTruthy()
  })

  it('占位记录查看直接显示内容，不弹确认框', async () => {
    const store = state()
    store.exports = { items: [{ ...RECORD, credentialMode: 'placeholder' }], total: 1 }
    const api = mockApi(routes(store), m4Meta())
    renderRoute('/export')

    fireEvent.click(await screen.findByRole('tab', { name: '导出历史' }))
    const historyTable = await screen.findByRole('table', { name: '导出历史' })
    expect(within(historyTable).getByText('占位符')).toBeTruthy()

    fireEvent.click(within(historyTable).getByRole('button', { name: '查看' }))

    // 验证没有弹出确认对话框
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())

    // 验证直接发送了 GET 请求并显示内容
    await waitFor(() => expect(api.count('/api/v1/exports/exp-1', 'GET')).toBe(1))
    const content = await screen.findByLabelText('导出记录内容')
    expect(content.textContent).toContain('proxies:')
  })

  it('真实凭据记录查看走受控确认：取消不发 GET 请求', async () => {
    const store = state()
    store.exports = { items: [{ ...RECORD, credentialMode: 'real' }], total: 1 }
    const api = mockApi(routes(store), m4Meta())
    renderRoute('/export')

    fireEvent.click(await screen.findByRole('tab', { name: '导出历史' }))
    const historyTable = await screen.findByRole('table', { name: '导出历史' })
    expect(within(historyTable).getByText('真实凭据')).toBeTruthy()

    fireEvent.click(within(historyTable).getByRole('button', { name: '查看' }))

    // 验证弹出确认对话框
    const dialog = await screen.findByRole('alertdialog', { name: /查看真实凭据记录/ })
    expect(dialog.textContent).toContain('exp-1')
    expect(dialog.textContent).toContain('会按历史记录重建配置文件')
    expect(dialog.textContent).toContain('显示真实密码')
    expect(within(dialog).getByRole('button', { name: '查看真实凭据内容' })).toBeTruthy()

    // 点击取消
    fireEvent.click(within(dialog).getByRole('button', { name: '取消' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())

    // 验证没有发送 GET 请求
    expect(api.count('/api/v1/exports/exp-1', 'GET')).toBe(0)

    // 验证没有显示内容区域
    expect(screen.queryByLabelText('导出记录内容')).toBeNull()
  })

  it('真实凭据记录查看确认后发送 GET 并显示内容', async () => {
    const store = state()
    store.exports = { items: [{ ...RECORD, credentialMode: 'real' }], total: 1 }
    const api = mockApi(routes(store), m4Meta())
    renderRoute('/export')

    fireEvent.click(await screen.findByRole('tab', { name: '导出历史' }))
    const historyTable = await screen.findByRole('table', { name: '导出历史' })

    fireEvent.click(within(historyTable).getByRole('button', { name: '查看' }))
    const dialog = await screen.findByRole('alertdialog', { name: /查看真实凭据记录/ })

    // 点击确认
    fireEvent.click(within(dialog).getByRole('button', { name: '查看真实凭据内容' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())

    // 验证发送了 GET 请求
    await waitFor(() => expect(api.count('/api/v1/exports/exp-1', 'GET')).toBe(1))

    // 验证显示了内容
    const content = await screen.findByLabelText('导出记录内容')
    expect(content.textContent).toContain('proxies:')
    expect(screen.getByText(/导出记录 exp-1/)).toBeTruthy()
  })
})

describe('ExportPage 审查 rework2 回归', () => {
  beforeEach(() => {
    resetHarness()
    installBridge()
  })

  it('切换按综合分排序会重新生成预览（rework2 ②）', async () => {
    const store = state()
    const api = mockApi(routes(store), m4Meta())
    renderRoute('/export')
    await openQuickTab()
    const before = api.count('/api/v1/exports/preview', 'POST')

    fireEvent.click(screen.getByRole('checkbox', { name: /按综合分降序排列 proxies/ }))

    await waitFor(() => expect(api.count('/api/v1/exports/preview', 'POST')).toBeGreaterThan(before))
    const last = api.calls
      .filter((call) => call.url.pathname === '/api/v1/exports/preview' && call.method === 'POST')
      .at(-1)
    expect((last?.body as { draft: ExportDraft }).draft.sortByScore).toBe(false)
  })

  it('仅下载预览走可验证权限的保存路径，不再用浏览器 Blob（rework2 ③）', async () => {
    const store = state()
    const api = mockApi(routes(store), m4Meta())
    renderRoute('/export')
    await openQuickTab()

    fireEvent.click(screen.getByRole('button', { name: '仅下载预览' }))

    await waitFor(() => expect(api.count('/api/v1/exports/save', 'POST')).toBe(1))
    // 验证成功状态显示，包含 API 返回的实际路径
    expect(await screen.findByText('已保存')).toBeTruthy()
    expect(screen.getByText(/文件位置：\/tmp\/ipcheck\/exports\//)).toBeTruthy()
  })

  it('两个下载动作都落到可验证权限的保存路径（rework2 ③）', async () => {
    const store = state()
    const api = mockApi(routes(store), m4Meta())
    renderRoute('/export')
    await openQuickTab()

    fireEvent.click(screen.getByRole('button', { name: '生成并下载' }))
    await waitFor(() => expect(api.count('/api/v1/exports', 'POST')).toBe(1))
    fireEvent.click(screen.getByRole('button', { name: '仅下载预览' }))
    await waitFor(() => expect(api.count('/api/v1/exports/save', 'POST')).toBe(1))

    expect(store.created).toHaveLength(1)
    expect(store.saved).toHaveLength(1)
    const saved = store.saved.at(0) as { draft: ExportDraft; confirmRealCredentials: boolean }
    expect(saved.confirmRealCredentials).toBe(false)
    expect(saved.draft.nodeIds).toEqual([NODE_ID])
    // 最后一次操作（仅下载预览）的成功状态应显示，包含路径
    expect(await screen.findByText('已保存')).toBeTruthy()
    expect(screen.getByText(/文件位置：\/tmp\/ipcheck\/exports\//)).toBeTruthy()
  })

  it('仅下载预览写真实凭据时也必须二次确认（rework2 ③）', async () => {
    const store = state()
    const api = mockApi(routes(store), m4Meta())
    renderRoute('/export')
    await openQuickTab()
    fireEvent.click(screen.getByLabelText(/写入占位凭据/))
    await waitFor(() => expect(screen.getByText('真实凭据')).toBeTruthy())

    fireEvent.click(screen.getByRole('button', { name: '仅下载预览' }))
    const dialog = await screen.findByRole('alertdialog', { name: /导出写入真实凭据/ })
    // 同一个确认框必须点名具体动作，不能只说「导出」而分不清落盘路径
    expect(dialog.textContent).toContain('仅下载预览')
    fireEvent.click(within(dialog).getByRole('button', { name: '取消' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(api.count('/api/v1/exports/save', 'POST')).toBe(0)

    fireEvent.click(screen.getByRole('button', { name: '仅下载预览' }))
    const confirmed = await screen.findByRole('alertdialog')
    fireEvent.click(within(confirmed).getByRole('button', { name: '确认写入真实凭据' }))
    await waitFor(() => expect(api.count('/api/v1/exports/save', 'POST')).toBe(1))
    const saved = store.saved.at(0) as { confirmRealCredentials: boolean }
    expect(saved.confirmRealCredentials).toBe(true)
  })

  it('不再使用浏览器 Blob 直接写文件（rework2 ③）', async () => {
    const store = state()
    mockApi(routes(store), m4Meta())
    if (typeof URL.createObjectURL !== 'function') {
      Object.defineProperty(URL, 'createObjectURL', {
        value: vi.fn(),
        configurable: true,
        writable: true,
      })
    }
    const createObjectURL = vi.spyOn(URL, 'createObjectURL')
    renderRoute('/export')
    await openQuickTab()

    fireEvent.click(screen.getByRole('button', { name: '仅下载预览' }))

    await waitFor(() => expect(store.saved).toHaveLength(1))
    expect(createObjectURL).not.toHaveBeenCalled()
  })
})

describe('ExportPage 关闭占位后的凭据去向如实告知', () => {
  beforeEach(() => {
    resetHarness()
    installBridge()
  })

  it('预览与复制已带出真实凭据时：页面说明如实，两个下载入口共用同一份确认文案，Esc 不落盘，确认后才写入', async () => {
    const store = state()
    const api = mockApi(routes(store), m4Meta())
    const writeText = vi.fn<(text: string) => Promise<void>>(async () => undefined)
    Object.assign(navigator, { clipboard: { writeText } })
    const nativeConfirm = vi.spyOn(window, 'confirm')
    renderRoute('/export')

    // 默认占位：预览、剪贴板与复制反馈都只有占位凭据
    const preview = await openQuickTab()
    expect(preview.textContent).toContain('<YOUR_PASSWORD>')
    expect(preview.textContent).not.toContain('real-pass')
    fireEvent.click(screen.getByRole('button', { name: '复制' }))
    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1))
    expect(writeText.mock.calls[0]?.[0]).toContain('<YOUR_PASSWORD>')
    expect(await screen.findByText('配置全文已复制到剪贴板')).toBeTruthy()
    expect(screen.queryByRole('alertdialog')).toBeNull()

    // 关闭占位是既有产品约定：预览立即按真实凭据重新生成，这一步不弹确认
    fireEvent.click(screen.getByLabelText(/写入占位凭据/))
    await waitFor(() =>
      expect(screen.getByLabelText('配置预览内容').textContent).toContain('real-pass'),
    )
    expect(screen.getByText('真实凭据')).toBeTruthy()
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(nativeConfirm).not.toHaveBeenCalled()

    // 页面说明必须跟上实际：点名预览与复制，不再承诺「凭据不出现在界面」
    expect(
      screen.getByText(/关闭占位后，本页预览、「复制」与导出文件都会包含真实凭据/),
    ).toBeTruthy()
    expect(screen.getByText('当前预览与导出文件都含真实密码，请勿外发或外传')).toBeTruthy()
    for (const stale of [
      '不会出现在',
      '只写进该文件',
      '仅写入导出文件',
      '关闭占位需要二次确认',
      '界面不展示真实凭据',
    ]) {
      expect(document.body.textContent).not.toContain(stale)
    }

    // 复制：剪贴板拿到的是含真实凭据的全文，反馈如实说明
    fireEvent.click(screen.getByRole('button', { name: '复制' }))
    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(2))
    expect(writeText.mock.calls[1]?.[0]).toContain('real-pass')
    expect(writeText.mock.calls[1]?.[0]).not.toContain('<YOUR_PASSWORD>')
    expect(
      await screen.findByText(/配置全文已复制到剪贴板，其中含真实凭据，粘贴前请确认目标位置可信/),
    ).toBeTruthy()

    // 两个下载入口共用同一份确认文案：如实点名预览与剪贴板，只差动作名
    const expectTruthfulCopy = (dialog: HTMLElement, action: string) => {
      expect(dialog.textContent).toContain(`本次「${action}」`)
      expect(dialog.textContent).toContain('模板「精简配置」')
      expect(dialog.textContent).toContain('1 个节点')
      expect(dialog.textContent).toContain('真实密码 / UUID')
      expect(dialog.textContent).toContain('本页实时预览正在显示真实凭据')
      expect(dialog.textContent).toContain('「复制」还会把含凭据的全文放进剪贴板')
      expect(dialog.textContent).toContain('看到预览或读出剪贴板')
      expect(dialog.textContent).toContain('不会自动失效')
      expect(dialog.textContent).toContain('0600')
      expect(dialog.textContent).toContain('确认后立即写入真实凭据')
      expect(dialog.textContent).not.toContain('不会出现在')
      expect(dialog.textContent).not.toContain('只写进该文件')
    }

    const create = screen.getByRole('button', { name: '生成并下载' })
    create.focus()
    fireEvent.click(create)
    const createDialog = await screen.findByRole('alertdialog', { name: /导出写入真实凭据/ })
    expectTruthfulCopy(createDialog, '生成并下载')
    const sharedCopy = createDialog.textContent ?? ''

    // Esc 等价取消：不落盘，焦点归还触发按钮
    fireEvent.keyDown(createDialog, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(api.count('/api/v1/exports', 'POST')).toBe(0)
    expect(store.created).toHaveLength(0)
    expect(document.activeElement).toBe(create)

    const download = screen.getByRole('button', { name: '仅下载预览' })
    download.focus()
    fireEvent.click(download)
    const downloadDialog = await screen.findByRole('alertdialog', { name: /导出写入真实凭据/ })
    expectTruthfulCopy(downloadDialog, '仅下载预览')
    expect(downloadDialog.textContent).toBe(sharedCopy.replace('生成并下载', '仅下载预览'))
    fireEvent.click(within(downloadDialog).getByRole('button', { name: '取消' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(api.count('/api/v1/exports/save', 'POST')).toBe(0)
    expect(api.count('/api/v1/exports', 'POST')).toBe(0)
    expect(document.activeElement).toBe(download)

    // 明确确认后才写入：请求带显式确认位，仅下载预览仍不写导出历史
    fireEvent.click(download)
    fireEvent.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', { name: '确认写入真实凭据' }),
    )
    await waitFor(() => expect(api.count('/api/v1/exports/save', 'POST')).toBe(1))
    const saved = store.saved.at(0) as { draft: ExportDraft; confirmRealCredentials: boolean }
    expect(saved.confirmRealCredentials).toBe(true)
    expect(saved.draft.placeholder).toBe(false)
    expect(saved.draft.nodeIds).toEqual([NODE_ID])
    expect(api.count('/api/v1/exports', 'POST')).toBe(0)

    // 重新打开占位：预览、剪贴板与复制反馈都回到占位口径
    fireEvent.click(screen.getByLabelText(/当前预览与导出文件都含真实密码/))
    await waitFor(() =>
      expect(screen.getByLabelText('配置预览内容').textContent).not.toContain('real-pass'),
    )
    fireEvent.click(screen.getByRole('button', { name: '复制' }))
    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(3))
    expect(writeText.mock.calls[2]?.[0]).not.toContain('real-pass')
    await waitFor(() => expect(screen.getByText('配置全文已复制到剪贴板')).toBeTruthy())
    expect(screen.queryByText(/其中含真实凭据/)).toBeNull()

    // 源码级兜底：本页任何位置都不再写「凭据不出现在界面」一类与实际不符的承诺
    const source = readFileSync(resolve(process.cwd(), 'frontend/src/pages/ExportPage.tsx'), 'utf8')
    for (const stale of ['不会出现在', '只写进该文件', '仅写入导出文件', '界面不展示真实凭据']) {
      expect(source).not.toContain(stale)
    }
  })
})

describe('ExportPage 分发真实凭据显式授权（安全门）', () => {
  beforeEach(() => {
    resetHarness()
    installBridge()
  })

  /** 关闭占位 → 切到导出服务 → 启动服务。 */
  async function openRunningService(store: HarnessState) {
    mockApi(routes(store), m4Meta())
    renderRoute('/export')
    await openQuickTab()
    fireEvent.click(screen.getByLabelText(/写入占位凭据/))
    fireEvent.click(screen.getByRole('tab', { name: '导出服务' }))
    await screen.findByText('服务已停止')
    fireEvent.click(screen.getByRole('button', { name: '启动服务' }))
    await screen.findByText('订阅地址已变更')
  }

  it('未授权时如实提示只分发占位凭据，并提供独立的授权入口', async () => {
    const store = state()
    mockApi(routes(store), m4Meta())
    renderRoute('/export')

    await openQuickTab()
    fireEvent.click(screen.getByRole('tab', { name: '导出服务' }))
    await screen.findByText('服务已停止')

    expect(await screen.findByText(/始终只分发占位凭据/)).toBeTruthy()
    expect(screen.getByRole('button', { name: '授权真实凭据分发' })).toBeTruthy()
  })

  it('授权必须二次确认，请求绑定当前草稿、唯一范围与显式确认', async () => {
    const store = state()
    await openRunningService(store)
    const nativeConfirm = vi.spyOn(window, 'confirm')

    fireEvent.click(screen.getByRole('button', { name: '授权真实凭据分发' }))

    const dialog = await screen.findByRole('alertdialog', { name: /授权订阅地址分发真实凭据/ })
    // 授权范围（模板 / 节点 / 端口 / 排序）与失效条件必须写清
    expect(dialog.textContent).toContain('模板「精简配置」')
    expect(dialog.textContent).toContain('1 个节点')
    expect(dialog.textContent).toContain('混合端口 7890')
    expect(dialog.textContent).toContain('按综合分排序')
    expect(dialog.textContent).toContain('令牌重置')
    expect(dialog.textContent).toContain('10 分钟到期')
    expect(dialog.textContent).toContain('立即失效')
    expect(nativeConfirm).not.toHaveBeenCalled()

    fireEvent.click(within(dialog).getByRole('button', { name: '确认授权' }))

    await waitFor(() => expect(store.authorizations).toHaveLength(1))
    const body = store.authorizations[0] as {
      scope: string
      confirmRealCredentials: boolean
      draft: ExportDraft
    }
    expect(body.scope).toBe(DISTRIBUTION_REAL_CREDENTIALS_SCOPE)
    expect(body.confirmRealCredentials).toBe(true)
    expect(body.draft.placeholder).toBe(false)
    expect(await screen.findByText(/已对当前草稿与内容授权/)).toBeTruthy()
  })

  it('取消二次确认不发授权请求，状态保持未授权', async () => {
    const store = state()
    await openRunningService(store)

    fireEvent.click(screen.getByRole('button', { name: '授权真实凭据分发' }))
    const dialog = await screen.findByRole('alertdialog')
    fireEvent.click(within(dialog).getByRole('button', { name: '取消' }))

    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(store.authorizations).toHaveLength(0)
    expect(screen.getByText(/始终只分发占位凭据/)).toBeTruthy()
  })

  it('撤销授权后状态如实回到未授权', async () => {
    const store = state()
    await openRunningService(store)
    fireEvent.click(screen.getByRole('button', { name: '授权真实凭据分发' }))
    fireEvent.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', { name: '确认授权' }),
    )
    await screen.findByText(/已对当前草稿与内容授权/)

    fireEvent.click(screen.getByRole('button', { name: '撤销授权' }))

    await waitFor(() => expect(store.revocations).toBe(1))
    expect(await screen.findByText(/始终只分发占位凭据/)).toBeTruthy()
  })

  it('服务端拒绝授权时如实显示错误，不伪装成已授权', async () => {
    const store = state()
    store.authorizeError = 'DRAFT_MISMATCH'
    await openRunningService(store)

    fireEvent.click(screen.getByRole('button', { name: '授权真实凭据分发' }))
    fireEvent.click(
      within(await screen.findByRole('alertdialog')).getByRole('button', { name: '确认授权' }),
    )

    await waitFor(() => expect(store.authorizations).toHaveLength(1))
    expect(await screen.findByText('操作失败')).toBeTruthy()
    expect(screen.queryByText(/已对当前草稿与内容授权/)).toBeNull()
  })
})

describe('表23 已选面板（Qoder v4 第3项）', () => {
  // 与引导无关：从「引导已完成」起步，避免首检全窗引导盖住导出页。
  beforeEach(() => {
    resetHarness()
  })

  it('固定按订阅分组：搜索不隐藏已选、排序开关不改形态、移除本组删完整订阅', async () => {
    const store = state()
    mockApi(
      [
        {
          method: 'GET',
          path: '/api/v1/subscriptions',
          respond: () =>
            json({
              items: [
                {
                  id: 'sub-1',
                  name: '冒烟订阅',
                  kind: 'paste',
                  enabled: true,
                  nodeCount: 1,
                  createdAt: '2026-11-05T00:00:00Z',
                  updatedAt: '2026-11-05T00:00:00Z',
                },
              ],
              total: 1,
            }),
        },
        ...routes(store),
      ],
      m4Meta(),
    )
    installBridge()
    renderRoute('/export')

    // 默认草稿为空时，候选即默认已选；面板固定按订阅分组
    expect(await screen.findByText('已选节点（1）· 按订阅分组')).toBeTruthy()
    expect(screen.getAllByTestId('picked-group').length).toBe(1)
    expect(screen.getAllByText('冒烟订阅').length).toBeGreaterThan(0)

    // 搜索不隐藏已选项（搜索只过滤候选）
    fireEvent.change(screen.getByLabelText('候选搜索'), { target: { value: '完全不存在的节点' } })
    expect(screen.getByText('已选节点（1）· 按订阅分组')).toBeTruthy()
    expect(screen.getAllByText('香港-01').length).toBeGreaterThan(0)

    // 排序开关只改变导出顺序，不改变面板形态
    fireEvent.click(screen.getByLabelText(/按综合分降序排列 proxies/))
    expect(screen.getByText('已选节点（1）· 按订阅分组')).toBeTruthy()
    expect(screen.getAllByTestId('picked-group').length).toBe(1)

    // 移除本组 = 移除该订阅下的全部已选节点
    fireEvent.click(screen.getByRole('button', { name: '移除本组' }))
    await waitFor(() => expect(screen.queryByText(/已选节点（/)).toBeNull())
  })
})

describe('ExportPage 推荐深链（Task 9）', () => {
  beforeEach(() => {
    resetHarness()
    installBridge()
  })

  it('深链选择优先于旧草稿，并明确显示生效选择', async () => {
    const store = state()
    const previews: ExportDraft[] = []
    const patched = routes(store).map((route) => {
      if (route.method === 'GET' && route.path === '/api/v1/exports/draft') {
        // 已保存草稿带着旧的节点选择：深链必须优先于它
        return { ...route, respond: () => json({ ...DRAFT, nodeIds: ['node-old'] }) }
      }
      if (route.method === 'POST' && route.path === '/api/v1/exports/preview') {
        return {
          ...route,
          respond: (request: { body: unknown }) => {
            const body = request.body as { draft: ExportDraft }
            previews.push(body.draft)
            return json(previewBody(body.draft.placeholder === false, store.previewOverride ?? {}))
          },
        }
      }
      return route
    })
    mockApi(patched, m4Meta())
    renderRoute('/export?nodes=node-hk')
    await openQuickTab()

    // 生效选择必须有明确展示（标题固定，正文带节点信息）
    expect(screen.getByText('已应用推荐深链')).toBeTruthy()

    // 预览请求里的最终选择 = 深链节点，而不是旧草稿里的 node-old
    await waitFor(() => expect(previews.length).toBeGreaterThan(0))
    const lastPreview = previews[previews.length - 1]
    expect(lastPreview?.nodeIds).toEqual(['node-hk'])
  })

  it('attempt3：深链 nodes 按候选过滤并去重，横幅显示节点名而非原始 ID', async () => {
    const store = state()
    const previews: ExportDraft[] = []
    const patched = routes(store).map((route) => {
      if (route.method === 'GET' && route.path === '/api/v1/exports/draft') {
        return { ...route, respond: () => json({ ...DRAFT, nodeIds: ['node-old'] }) }
      }
      if (route.method === 'POST' && route.path === '/api/v1/exports/preview') {
        return {
          ...route,
          respond: (request: { body: unknown }) => {
            const body = request.body as { draft: ExportDraft }
            previews.push(body.draft)
            return json(previewBody(body.draft.placeholder === false, store.previewOverride ?? {}))
          },
        }
      }
      return route
    })
    mockApi(patched, m4Meta())
    // 重复 ID 去重、候选外的 ID 过滤掉（不会进 preview 请求）
    renderRoute('/export?nodes=node-hk,node-bad,node-hk')
    await openQuickTab()

    expect(screen.getByText('已应用推荐深链')).toBeTruthy()
    // 横幅显示节点名，不显示被过滤的 ID
    expect(screen.getByText(/生效选择 1 个节点（香港-01）/)).toBeTruthy()
    expect(screen.queryByText(/node-bad/)).toBeNull()

    await waitFor(() => expect(previews.length).toBeGreaterThan(0))
    const lastPreview = previews[previews.length - 1]
    expect(lastPreview?.nodeIds).toEqual(['node-hk'])
  })
})

// ── 配置导出 / 设置 设计层不变式（源码级，同概览页先例）──

describe('配置导出 / 设置设计层不变式', () => {
  const css = readFileSync(resolve(process.cwd(), 'frontend/src/styles/global.css'), 'utf8')
  // 页面作用域块的边界：从 t15 分节注释到 t14 分节注释之前。
  const start = css.indexOf('页面作用域：配置导出 / 设置（.app-page--t15-text）')
  const end = css.indexOf('页面作用域：检查任务 / 趋势 / 推荐（.app-page--t14-text）')
  const block = start >= 0 && end > start ? css.slice(start, end) : ''

  /**
   * 括号感知地取出每条规则的选择器（跨行选择器也能取全），
   * 跳过 @media 这类 at-rule 前言——它们不是选择器。
   */
  function ruleSelectors(source: string): string[] {
    const out: string[] = []
    let depth = 0
    let prelude = ''
    for (const ch of source) {
      if (ch === '{') {
        const selector = prelude.trim()
        if (depth >= 0 && selector && !selector.startsWith('@')) out.push(selector)
        prelude = ''
        depth += 1
      } else if (ch === '}') {
        prelude = ''
        depth -= 1
      } else if (ch === ';' && depth === 0) {
        prelude = ''
      } else {
        prelude += ch
      }
    }
    return out
  }

  it('两页根元素挂载本批页面作用域类（源码级）', () => {
    for (const file of ['ExportPage.tsx', 'SettingsPage.tsx']) {
      const src = readFileSync(resolve(process.cwd(), `frontend/src/pages/${file}`), 'utf8')
      expect(src, file).toContain('app-page app-page--t15-text')
    }
  })

  it('8pt 节奏与 140pt 标签列写在页面作用域内，整页不覆盖字号', () => {
    expect(block).toMatch(/\.app-page--t15-text\s*\{[^}]*gap:\s*16px/)
    expect(block).not.toMatch(/\.app-page--t15-text\s*\{[^}]*font-size:/)
    // 整页字号角色清单（:is(...) { font-size }）已移除；:is 仅用于状态选择器。
    expect(block).not.toMatch(/:is\([^)]*\)\s*\{\s*font-size:/)
    // 表单栅格：标签列 140pt、行列间距 16pt（原 150px/12px）。
    expect(block).toMatch(
      /\.app-page--t15-text \.app-form-grid\s*\{[^}]*grid-template-columns:\s*140px minmax\(0, 1fr\)/,
    )
    expect(block).toMatch(/\.app-page--t15-text \.app-form-grid\s*\{[^}]*gap:\s*16px/)
    // 控件高度统一 32pt：同一行里 input/select/内联数字框不再各自 34/28/28。
    expect(block).toMatch(/\.app-page--t15-text \.app-input\s*\{[^}]*height:\s*32px/)
    expect(block).toMatch(/\.app-page--t15-text \.app-select\s*\{[^}]*height:\s*32px/)
    // 数字字段不铺满整行。
    expect(block).toMatch(/input\[type='number'\]\s*\{[^}]*max-width:\s*160px/)
  })

  it('错误/禁用/焦点态都有页面作用域内的规则', () => {
    expect(block).toMatch(/:is\(\.app-input, \.app-select, \.app-textarea\):disabled\s*\{[^}]*opacity:\s*0\.6/)
    // Task A：本块焦点环改用与全局同一枚主题令牌 --focus-ink，不得再写回 --color-accent
    // （深色 --color-accent = #0066cc 对卡片/内嵌表面只有 2.03–3.06:1，低于 1.4.11 的 3:1）。
    expect(block).toMatch(/:is\([^)]*\):focus-visible\s*\{[^}]*outline:\s*2px solid var\(--focus-ink\)/)
    expect(block).toMatch(/\.ui-button:focus-visible\s*\{[^}]*outline:\s*2px solid var\(--focus-ink\)/)
    expect(block).not.toMatch(/focus-visible[^{]*\{[^}]*outline:\s*2px solid var\(--color-accent\)/)
    expect(block).toMatch(/\.app-note-inline--danger\s*\{[^}]*border-left:\s*2px solid var\(--status-error-ink\)/)
    expect(block).toMatch(/\.app-note-inline--warn[^{]*\{[^}]*border-left:\s*2px solid var\(--status-warn-ink\)/)
  })

  it('作用域纪律：本批没有对共享类的全局覆盖（不扩大无关改动）', () => {
    // 导出/设置与节点管理、检查任务复用 .app-table/.ui-card/.ui-segmented 等类：
    // 覆盖块内每条规则都必须挂 .app-page--t15-text，否则会外溢到其他页面。
    // 先剥掉注释：否则「注释 + @media」会被当成一条选择器。
    const selectors = ruleSelectors(block.replace(/\/\*[\s\S]*?\*\//g, ''))
    expect(selectors.length).toBeGreaterThan(20)
    for (const selector of selectors) {
      expect(
        selector.includes('.app-page--t15-text'),
        `越界选择器（未挂页面作用域）：${selector}`,
      ).toBe(true)
    }
    expect(block).not.toContain('!important')
  })

  it('页面作用域块顺序：t15 在 t14 之前，t14 在 t13 之前（各块按分节注释截取）', () => {
    expect(start).toBeGreaterThan(0)
    expect(end).toBeGreaterThan(start)
    expect(css.indexOf('页面作用域：概览 / 节点管理（.app-page--t13-text）')).toBeGreaterThan(end)
  })

  it('导出历史表按实测内容宽度排轨道：校验列宽窗 176px、窄窗 120px + 徽标换行', () => {
    // 15px 下「yyyy/mm/dd hh:mm:ss」徽标实测 176px；120px 轨道会让它溢出 56px 压住操作按钮。
    expect(css).toMatch(/\.app-table--exports\s*\{\s*--app-table-cols:\s*96px 152px 76px 56px 72px 176px 88px/)
    // ≤1120 可用轨道只有 716px：保留 120px 轨道，徽标改两行，而不是溢出压住按钮。
    expect(css).toMatch(
      /@media \(max-width: 1120px\) \{\s*\.app-table--exports\s*\{\s*--app-table-cols:\s*96px 132px 72px 56px 64px 120px 88px/,
    )
    expect(css).toMatch(/\.app-table--exports \.ui-status \{[\s\S]{0,160}white-space: normal/)
    // 操作列维持 88px（实测「重新生成」80px 放得下，两个按钮换行竖排时行高由内容撑开）。
    expect(css).toMatch(/\.app-table--exports\s*\{\s*--app-table-cols:[^;]*88px;/)
  })
})

// ── Task A：焦点环与首检步骤序号的颜色不变式（源码级 + 令牌实测）──
//
// 只读 tokens.css 与 global.css：tokens.css 不在本批 allowed_paths（哈希锁定），
// 这里把它当输入，并叠上 global.css 里同主题的变量覆盖（`:root[data-theme='light']` 等），
// 还原「浏览器实际用到的值」——accent 的应用级值就是被 global.css 覆盖成 #0071e3 的，
// 只读 tokens.css 会算错（#007aff 白字 4.02:1 是令牌原值，不是运行值）。

describe('Task A：焦点环与首检步骤序号颜色', () => {
  const globalCss = readFileSync(resolve(process.cwd(), 'frontend/src/styles/global.css'), 'utf8')
  const tokensCss = readFileSync(resolve(process.cwd(), 'packages/ui/src/styles/tokens.css'), 'utf8')
  const darkAt = tokensCss.indexOf("[data-theme='dark']")
  const lightSource = tokensCss.slice(0, darkAt)
  const darkSource = tokensCss.slice(darkAt)
  const t15Start = globalCss.indexOf('页面作用域：配置导出 / 设置（.app-page--t15-text）')
  const t15Block = t15Start >= 0 ? globalCss.slice(t15Start) : ''

  function rawToken(name: string, theme: 'light' | 'dark'): string {
    const source = theme === 'dark' ? darkSource : lightSource
    const hit = new RegExp(`--${name}:\\s*([^;]+);`).exec(source)
    if (hit) return (hit[1] ?? '').trim()
    // 深色块只覆盖差异项（如 --color-accent-contrast 沿用浅色的 #ffffff）。
    if (theme === 'light') throw new Error(`tokens.css 缺少 --${name}`)
    return rawToken(name, 'light')
  }

  /** global.css 里该主题的变量覆盖，按出现顺序叠加（同特异性后者胜，与级联一致）。 */
  function overrides(theme: 'light' | 'dark'): Record<string, string> {
    const marker = theme === 'dark' ? "[data-theme='dark']" : ":root[data-theme='light']"
    const escaped = marker.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
    const blockRe = new RegExp(`${escaped}\\s*\\{([^}]*)\\}`, 'g')
    const out: Record<string, string> = {}
    let block = blockRe.exec(globalCss)
    while (block !== null) {
      const declRe = /(--[a-z0-9-]+):\s*([^;]+);/g
      let decl = declRe.exec(block[1] ?? '')
      while (decl !== null) {
        out[decl[1] ?? ''] = (decl[2] ?? '').trim()
        decl = declRe.exec(block[1] ?? '')
      }
      block = blockRe.exec(globalCss)
    }
    return out
  }
  const appOverrides = { light: overrides('light'), dark: overrides('dark') }

  /** 浏览器真正用到的值：global.css 覆盖优先，否则回落到 tokens.css。 */
  function appToken(name: string, theme: 'light' | 'dark'): string {
    return appOverrides[theme][`--${name}`] ?? rawToken(name, theme)
  }

  type Rgba = { rgb: [number, number, number]; alpha: number }

  function parseColor(raw: string): Rgba {
    const hex = /^#([0-9a-f]{6})$/i.exec(raw)
    if (hex) {
      const v = hex[1] ?? ''
      return {
        rgb: [
          parseInt(v.slice(0, 2), 16),
          parseInt(v.slice(2, 4), 16),
          parseInt(v.slice(4, 6), 16),
        ],
        alpha: 1,
      }
    }
    const fn = /^rgba?\(([^)]+)\)$/i.exec(raw)
    if (!fn) throw new Error(`无法解析颜色：${raw}`)
    const parts = (fn[1] ?? '').split(/[,/\s]+/).filter(Boolean).map(Number)
    const r = parts[0]
    const g = parts[1]
    const b = parts[2]
    if (r === undefined || g === undefined || b === undefined) {
      throw new Error(`无法解析颜色：${raw}`)
    }
    return { rgb: [r, g, b], alpha: parts[3] ?? 1 }
  }

  /** 半透明前景叠在不透明背景上的等效实色（与浏览器渲染一致）。 */
  function composite(fg: Rgba, bg: Rgba): [number, number, number] {
    return [
      fg.rgb[0] * fg.alpha + bg.rgb[0] * (1 - fg.alpha),
      fg.rgb[1] * fg.alpha + bg.rgb[1] * (1 - fg.alpha),
      fg.rgb[2] * fg.alpha + bg.rgb[2] * (1 - fg.alpha),
    ]
  }

  function luminance(rgb: [number, number, number]): number {
    const [r, g, b] = rgb.map((v) => {
      const s = v / 255
      return s <= 0.04045 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4
    }) as [number, number, number]
    return 0.2126 * r + 0.7152 * g + 0.0722 * b
  }

  function ratio(a: [number, number, number], b: [number, number, number]): number {
    const la = luminance(a)
    const lb = luminance(b)
    return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05)
  }

  /** 文本色（可能半透明）叠在实底上的对比度。 */
  function textRatio(fgName: string, bgName: string, theme: 'light' | 'dark'): number {
    const bg = parseColor(appToken(bgName, theme))
    const fg = parseColor(appToken(fgName, theme))
    return ratio(composite(fg, bg), bg.rgb)
  }

  it('首检步骤序号四态对比度 ≥4.5:1，且不靠 secondary 达标', () => {
    // inactive：浅色 #e8e8ed / 深色 #34343a 上的 caption。
    expect(textRatio('color-text-caption', 'color-bg-inset-strong', 'light')).toBeGreaterThanOrEqual(4.5)
    expect(textRatio('color-text-caption', 'color-bg-inset-strong', 'dark')).toBeGreaterThanOrEqual(4.5)
    // 为什么不能用 secondary：浅色 inset 上只有 4.48:1（不足 4.5）——钉住，别被「顺手改回去」。
    expect(textRatio('color-text-secondary', 'color-bg-inset-strong', 'light')).toBeLessThan(4.5)
    // active：两主题都继续用 accent（浅色应用级 #0071e3，深色 #0066cc），白字 ≥4.5。
    expect(textRatio('color-accent-contrast', 'color-accent', 'light')).toBeGreaterThanOrEqual(4.5)
    expect(textRatio('color-accent-contrast', 'color-accent', 'dark')).toBeGreaterThanOrEqual(4.5)
    // 对照：深色若改用 accent-strong（#2897ff）白字只有 3.02:1，所以它不是「更保守的选择」。
    expect(textRatio('color-accent-contrast', 'color-accent-strong', 'dark')).toBeLessThan(4.5)
    // 应用级 accent 与 tokens 原值不同：这正是「只读 tokens.css 会算错」的地方。
    expect(appToken('color-accent', 'light')).toBe('#0071e3')
  })

  it('旧的步骤序号圆点规则已随全窗引导改版移除，不留第二套步骤样式', () => {
    const bare = globalCss.replace(/\/\*[\s\S]*?\*\//g, '')
    // 步骤条改用 antd Steps（配色来自 AntThemeProvider 的令牌桥接），旧类不再有任何生效规则。
    expect(bare).not.toMatch(/\.app-guide__step-no/)
    expect(bare).not.toMatch(/\.app-guide__steps li/)
    // 注释不得再写「首检步骤序号 → --color-text-secondary」这类与实现相反的说法。
    expect(globalCss).not.toMatch(/首检步骤序号[^\n]*→\s*--color-text-secondary/)
  })

  it('焦点环 --focus-ink 对设置/导出页的实际相邻表面 ≥3:1', () => {
    // --focus-ink 定义在 global.css（16R），值是两主题的 accent / accent-strong；
    // 绑定关系由下一条用例守住，这里只对「实际被引用的 token」做数值核验。
    const focusInkToken = { light: 'color-accent', dark: 'color-accent-strong' } as const
    const surfaces = ['color-bg-window', 'color-bg-card', 'color-bg-inset', 'color-bg-inset-strong', 'color-bg-selected']
    for (const theme of ['light', 'dark'] as const) {
      const ink = parseColor(appToken(focusInkToken[theme], theme))
      expect(ink.alpha, `${theme} --focus-ink 必须不透明`).toBe(1)
      for (const surface of surfaces) {
        const bg = parseColor(appToken(surface, theme)).rgb
        expect(ratio(ink.rgb, bg), `${theme} ${surface}`).toBeGreaterThanOrEqual(3)
      }
    }
    // 深色下被覆盖掉的旧写法（--color-accent #0066cc）确实不达标——这是本包存在的原因。
    const darkAccent = parseColor(appToken('color-accent', 'dark')).rgb
    const darkCard = parseColor(appToken('color-bg-card', 'dark')).rgb
    expect(ratio(darkAccent, darkCard)).toBeLessThan(3)
  })

  it('两页作用域与全局焦点环用同一枚令牌，宽度/偏移未被改动', () => {
    expect(t15Block).toMatch(/\.app-page--t15-text :is\([^)]*\):focus-visible\s*\{[^}]*outline:\s*2px solid var\(--focus-ink\);[^}]*outline-offset:\s*2px/)
    expect(t15Block).toMatch(/\.app-page--t15-text \.ui-segmented__item:focus-visible,\s*\.app-page--t15-text \.ui-button:focus-visible\s*\{[^}]*outline:\s*2px solid var\(--focus-ink\)/)
    // --focus-ink 现在由令牌层统一提供（gen_tokens.mjs → tokens.css），不再散落在 global.css。
    expect(lightSource).toMatch(/--focus-ink:\s*var\(--color-accent\)/)
    expect(darkSource).toMatch(/--focus-ink:\s*var\(--color-accent-strong\)/)
  })
})
