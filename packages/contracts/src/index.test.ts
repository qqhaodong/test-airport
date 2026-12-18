import { describe, expect, it } from 'vitest'
import { API_ROUTES, DEFAULT_THRESHOLDS, M0_CAPABILITIES, PROTOCOL_LABELS } from './index'
import type { CreateRunRequest, NodeProtocol, NodesLatestResultsResponse, ParseIssue, ProxyNode, RecommendationsResponse, RunJob, RunNodeResult } from './index'

describe('OpenAPI 生成的路由表', () => {
  it('覆盖 M0 的三个端点', () => {
    expect(API_ROUTES).toHaveLength(3)
    expect(API_ROUTES.map((route) => `${route.method} ${route.path}`)).toEqual([
      'GET /healthz',
      'GET /api/v1/meta',
      'POST /internal/shutdown',
    ])
  })

  it('健康检查免鉴权，其余接口要求 Bearer', () => {
    expect(API_ROUTES.find((route) => route.path === '/healthz')?.auth).toBe(false)
    expect(API_ROUTES.find((route) => route.path === '/api/v1/meta')?.auth).toBe(true)
    expect(API_ROUTES.find((route) => route.path === '/internal/shutdown')?.auth).toBe(true)
  })
})

describe('节点协议契约', () => {
  it('协议标签表覆盖全部协议并含 vless 和 socks5', () => {
    const keys = Object.keys(PROTOCOL_LABELS) as NodeProtocol[]
    expect(keys.sort()).toEqual(['hysteria2', 'socks5', 'ss', 'trojan', 'vless', 'vmess'])
    expect(PROTOCOL_LABELS.vless).toBe('VLESS')
    expect(PROTOCOL_LABELS.socks5).toBe('SOCKS5')
  })

  it('vless 节点可按公开摘要契约表达（不含凭据明文）', () => {
    const node: ProxyNode = {
      id: 'node_vless',
      subscriptionId: 'sub_1',
      name: '合成-VLESS',
      protocol: 'vless',
      host: 'vless.example.com',
      port: 443,
      transport: 'ws',
      tls: true,
      hasCredential: true,
      createdAt: '2026-01-02T00:00:00Z',
      updatedAt: '2026-01-02T00:00:00Z',
      runtimeConfigVersion: 1,
      configState: 'canonical',
      configChangedAt: '2026-01-02T00:00:00Z',
      needsRefresh: false,
    }
    expect(node.protocol).toBe('vless')
    expect(Object.keys(node)).not.toContain('credential')
  })
})

describe('M0 契约默认值', () => {  it('默认门槛与 PRD 5.1.5 一致', () => {
    expect(DEFAULT_THRESHOLDS).toEqual({
      aiMinAvailable: 2,
      aiTotal: 3,
      maxLatencyMs: 300,
      minPurity: 70,
      minSpeedMbps: 2,
    })
  })

  it('M0 不宣称任何业务能力', () => {
    expect(Object.values(M0_CAPABILITIES).every((enabled) => enabled === false)).toBe(true)
  })
})

describe('订阅解析问题契约：字段级诊断可选', () => {
  it('旧问题不带 field 仍然合法', () => {
    const legacy: ParseIssue = { line: 3, reason: '与前面的节点重复，已跳过', kind: 'duplicate' }
    expect(legacy.field).toBeUndefined()
  })

  it('规范配置解析可以点名具体字段', () => {
    const modern: ParseIssue = {
      line: 12,
      field: 'reality.publicKey',
      reason: '字段 reality.publicKey：REALITY 缺少公钥',
      kind: 'missing_field',
    }
    expect(modern.field).toBe('reality.publicKey')
  })
})

describe('运行结果契约：新版可选证据字段', () => {
  const base: RunNodeResult = {
    nodeId: 'node-1',
    nodeName: '香港-01',
    protocol: 'ss',
    status: 'ok',
    durationMs: 12,
  }

  it('旧结果（没有 torExit / purityFacts）仍然合法', () => {
    expect(base.torExit).toBeUndefined()
    expect(base.purityFacts).toBeUndefined()
  })

  it('新结果能带 Tor 结论与四维纯净度事实', () => {
    const modern: RunNodeResult = {
      ...base,
      torExit: { status: 'hit', detail: '出口 IP 命中 Tor 出口名单' },
      purityFacts: {
        datacenterAsn: { status: 'hit', count: 1, detail: 'AS15169' },
        dnsbl: { status: 'hit', count: 3 },
        abuse: { status: 'miss' },
        regCountry: { status: 'unknown', detail: '数据源未配置' },
      },
    }
    expect(modern.torExit?.status).toBe('hit')
    expect(modern.purityFacts?.dnsbl.count).toBe(3)
    // 未测量与已测量在同一结构里可区分
    expect(modern.purityFacts?.regCountry.status).toBe('unknown')
  })
})

describe('运行语义契约：运行模式 / 范围 / 排队 / 漂移', () => {
  it('排队中的任务带排队位置，历史任务可缺省口径字段', () => {
    const queued: RunJob = {
      id: 'run_q',
      status: 'queued',
      createdAt: '2026-11-06T20:00:00+08:00',
      startedAt: '0001-01-01T00:00:00Z',
      total: 2,
      completed: 0,
      results: [],
      speedTest: false,
      runMode: 'incremental',
      scope: { kind: 'all' },
      checkItems: ['ai', 'streaming', 'purity'],
      speedVolumeMb: 10,
      queuePosition: 1,
    }
    expect(queued.status).toBe('queued')
    expect(queued.queuePosition).toBe(1)

    const legacy: RunJob = {
      id: 'run_old',
      status: 'done',
      createdAt: '2026-01-01T00:00:00Z',
      startedAt: '2026-01-01T00:00:00Z',
      total: 1,
      completed: 1,
      results: [],
      speedTest: false,
    }
    expect(legacy.runMode).toBeUndefined()
  })

  it('漂移与离线重算标记可区分「一致 / 变化 / 复用缓存」', () => {
    const same: RunNodeResult = {
      nodeId: 'n1',
      nodeName: '香港-01',
      protocol: 'ss',
      status: 'ok',
      durationMs: 5,
      drift: { previousExitIp: '203.0.113.1', changed: false, message: '与上次检查一致' },
    }
    const changed: RunNodeResult = {
      ...same,
      drift: { previousExitIp: '203.0.113.1', changed: true, message: '本次检查检测到 IP 变化，纯净度已重新计算' },
      recalculated: true,
      cacheRunId: 'run_prev',
    }
    expect(same.drift?.changed).toBe(false)
    expect(changed.drift?.changed).toBe(true)
    expect(changed.recalculated).toBe(true)
    expect(changed.cacheRunId).toBe('run_prev')
  })

  it('请求契约允许只给范围（全部节点）而不带 nodeIds', () => {
    const request: CreateRunRequest = { scope: { kind: 'all' }, checkItems: ['ai'] }
    expect(request.nodeIds).toBeUndefined()
    expect(request.scope?.kind).toBe('all')
  })
})

describe('规范运行配置契约：只暴露摘要，私密参数不进接口', () => {
  const baseNode: ProxyNode = {
    id: 'node_1',
    subscriptionId: 'sub_1',
    name: '合成-HY',
    protocol: 'hysteria2',
    host: 'hy.example.com',
    port: 443,
    transport: 'quic',
    tls: true,
    hasCredential: true,
    createdAt: '2026-01-02T00:00:00Z',
    updatedAt: '2026-01-02T00:00:00Z',
    runtimeConfigVersion: 1,
    configState: 'canonical',
    configChangedAt: '2026-01-02T00:00:00Z',
    needsRefresh: false,
  }

  it('有规范配置的节点不需要刷新，且不携带配置原文', () => {
    expect(baseNode.configState).toBe('canonical')
    expect(baseNode.needsRefresh).toBe(false)
    expect(Object.keys(baseNode)).not.toContain('runtimeConfig')
    expect(Object.keys(baseNode)).not.toContain('credential')
  })

  it('旧数据与本次未生成都要求刷新，并给出原因', () => {
    for (const state of ['legacy', 'incomplete'] as const) {
      const node: ProxyNode = { ...baseNode, runtimeConfigVersion: 0, configState: state, needsRefresh: true, refreshReason: '需刷新订阅或重新导入' }
      expect(node.needsRefresh).toBe(true)
      expect(node.refreshReason).toBeTruthy()
    }
  })

  it('参数修订变化后用 configStale 显式说明结果过期（空对象表示全部有效）', () => {
    const fresh: NodesLatestResultsResponse = { generatedAt: '2026-01-02T02:00:00Z', results: {}, configStale: {} }
    const stale: NodesLatestResultsResponse = {
      ...fresh,
      configStale: { node_1: { changedAt: '2026-01-02T01:00:00Z', message: '节点参数已更新，需重新体检' } },
    }
    expect(Object.keys(fresh.configStale)).toHaveLength(0)
    expect(stale.configStale.node_1?.message).toContain('重新体检')
  })

  it('推荐响应声明 configStale 段，前端按「可缺失则视为全部有效」消费（回归：B2 审查 Minor）', () => {
    // 后端自 B2 起始终返回该字段；类型上保持可选是历史 mock 的兼容口径
    // （见 docs/implementation-progress.md 5.37）。消费方必须用可选链读取。
    const withStale: RecommendationsResponse = {
      hasRun: true,
      runId: 'run_1',
      report: {
        generatedAt: '2026-01-02T02:00:00Z',
        thresholds: { aiMinAvailable: 2, aiTotal: 3, maxLatencyMs: 300, minPurity: 70, minSpeedMbps: 2 },
        evaluated: 1,
        eligible: 0,
        candidates: [],
        nonCandidates: [],
        explain: [],
      },
      configStale: { node_1: { changedAt: '2026-01-02T01:00:00Z', message: '节点参数已更新，需重新体检' } },
    }
    const withoutStale: RecommendationsResponse = { ...withStale, configStale: {} }
    // 前端消费回归：可选链读取，缺失或空对象都不产生过期提示。
    const staleIds = (response: RecommendationsResponse): string[] =>
      Object.keys(response.configStale ?? {})
    expect(staleIds(withStale)).toEqual(['node_1'])
    expect(staleIds(withoutStale)).toHaveLength(0)
    expect(withStale.configStale?.node_1?.message).toContain('重新体检')
  })
})
