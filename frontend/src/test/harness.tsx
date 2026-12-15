import { render } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { vi } from 'vitest'
import type {
  AppConfig,
  EngineMeta,
  EngineState,
  ProxyNode,
  Subscription,
} from '@ipcheck/contracts'
import {
  DEFAULT_THRESHOLDS,
  M0_CAPABILITIES,
  M1_CAPABILITIES,
  M2_CAPABILITIES,
  M4_CAPABILITIES,
  M5_CAPABILITIES,
} from '@ipcheck/contracts'
import { AppRoutes } from '../app/App'
import { AppProviders } from '../app/providers'
import { resetRuntimeConfig } from '../api/client'
import { resetGuideSession } from '../components/guide-session'
import type { IpCheckBridge } from '../types/bridge'
// 完整首检引导连同 antd 在产品里按需加载；jsdom 里第一次载入 antd 要 1 秒以上，会吃掉
// findBy 的默认等待。这里只把它放进模块缓存（与拆分前静态导入时的载入时机一致），引导块
// 的加载状态本身仍从空白开始；块的等待、失败与重试由 guide-host / lazy-chunk 的用例验证。
import '../components/first-run-guide'

export const TEST_CONFIG: AppConfig = {
  apiBase: 'http://127.0.0.1:8787',
  token: 'test-token',
  platform: 'darwin',
  appVersion: '0.1.0',
  logsDir: '/tmp/ipcheck/logs',
  engineMode: 'external',
}

export const TEST_META: EngineMeta = {
  version: '0.1.0',
  apiVersion: 'v1',
  platform: 'darwin',
  arch: 'arm64',
  goVersion: 'go1.26.2',
  dev: true,
  startedAt: '2026-11-05T00:00:00+08:00',
  uptimeMs: 5200,
  state: 'ready',
  capabilities: { ...M0_CAPABILITIES },
  counts: { subscriptions: 0, nodes: 0, runs: 0 },
  thresholds: { ...DEFAULT_THRESHOLDS },
  runtime: {
    dataDir: '/tmp/ipcheck/data',
    logLevel: 'info',
    maxNodeConcurrency: 4,
  },
}

export function resetHarness(): void {
  resetRuntimeConfig()
  window.localStorage.clear()
  // 首检的会话内存（本会话是否暂缓过、导入草稿）只存在于模块实例里：每个用例都从
  // 「新 renderer」的初始状态起步，需要验证暂缓抑制的用例自己在用例内暂缓。
  resetGuideSession()
  // 表35「未完成」会自动弹出全屏引导遮罩。与引导无关的用例默认从「已完成」
  // 起步，避免常驻 GuideHost 的遮罩及其节点请求干扰断言；要验证首次自动弹出
  // 的用例显式调用 clearGuideState() 回到未完成态。
  window.localStorage.setItem('ipcheck.guide.state', 'completed')
}

/** 模拟首次启动：清掉引导偏好，回到「未完成（首次启动会自动弹出）」。 */
export function clearGuideState(): void {
  window.localStorage.removeItem('ipcheck.guide.state')
}

/** 预置某个表35 引导四态；从概览验证「已跳过」入口时用。 */
export function setGuideState(state: 'unfinished' | 'completed' | 'dismissed' | 'skipped'): void {
  window.localStorage.setItem('ipcheck.guide.state', state)
}

/** M1 的引擎元信息：订阅能力为真，计数可按用例覆盖。 */
export function m1Meta(overrides: Partial<EngineMeta> = {}): EngineMeta {
  const base: EngineMeta = {
    ...TEST_META,
    capabilities: { ...M1_CAPABILITIES },
  }
  return { ...base, ...overrides }
}

/** M2 的引擎元信息：检查能力为真，运行计数可按用例覆盖。 */
export function m2Meta(overrides: Partial<EngineMeta> = {}): EngineMeta {
  const base: EngineMeta = {
    ...TEST_META,
    capabilities: { ...M2_CAPABILITIES },
    counts: { subscriptions: 1, nodes: 2, runs: 0 },
  }
  return { ...base, ...overrides }
}

/** M4 的引擎元信息：推荐/导出/分发能力为真。 */
export function m4Meta(overrides: Partial<EngineMeta> = {}): EngineMeta {
  const base: EngineMeta = {
    ...TEST_META,
    capabilities: { ...M4_CAPABILITIES },
    counts: { subscriptions: 1, nodes: 2, runs: 1 },
  }
  return { ...base, ...overrides }
}

/** M5 的引擎元信息：定时任务能力为真（设置与备份随之可用）。 */
export function m5Meta(overrides: Partial<EngineMeta> = {}): EngineMeta {
  const base: EngineMeta = {
    ...TEST_META,
    capabilities: { ...M5_CAPABILITIES },
    counts: { subscriptions: 1, nodes: 2, runs: 1 },
  }
  return { ...base, ...overrides }
}

export const TEST_SUBSCRIPTION: Subscription = {
  id: 'sub-1',
  name: '示例订阅',
  kind: 'url',
  url: 'https://example.com/***',
  enabled: true,
  nodeCount: 2,
  createdAt: '2026-11-05T00:00:00Z',
  updatedAt: '2026-11-05T00:00:00Z',
  lastRefreshedAt: '2026-11-05T00:00:00Z',
}

export function makeNode(overrides: Partial<ProxyNode> = {}): ProxyNode {
  return {
    id: 'node-1',
    subscriptionId: TEST_SUBSCRIPTION.id,
    name: '节点一',
    protocol: 'ss',
    host: 'node.example.com',
    port: 8388,
    transport: '',
    tls: true,
    hasCredential: true,
    createdAt: '2026-11-05T00:00:00Z',
    updatedAt: '2026-11-05T00:00:00Z',
    ...overrides,
  }
}

export function installBridge(config: AppConfig = TEST_CONFIG): IpCheckBridge {
  const listeners = new Set<(state: EngineState) => void>()
  const bridge: IpCheckBridge = {
    getConfig: vi.fn(async () => config),
    getEngineState: vi.fn(async () => ({ status: 'ready', restarts: 0 }) as EngineState),
    onEngineState: vi.fn((listener: (state: EngineState) => void) => {
      listeners.add(listener)
      return () => {
        listeners.delete(listener)
      }
    }),
    windowControl: vi.fn(async () => undefined),
    openExternal: vi.fn(async () => true),
    revealPath: vi.fn(async () => true),
    getAppInfo: vi.fn(async () => ({
      appVersion: '0.1.0',
      platform: 'darwin',
      arch: 'arm64',
      electronVersion: '45.0.0',
    })),
    quitApp: vi.fn(async () => undefined),
  }
  window.ipcheck = bridge
  return bridge
}

export function mockMetaFetch(meta: EngineMeta = TEST_META): void {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => {
      return new Response(JSON.stringify(meta), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      })
    }),
  )
}

export function mockFetchFailure(): void {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => {
      throw new Error('connect ECONNREFUSED 127.0.0.1:8787')
    }),
  )
}

export function renderRoute(path: string) {
  return render(
    <AppProviders>
      <MemoryRouter initialEntries={[path]}>
        <AppRoutes />
      </MemoryRouter>
    </AppProviders>,
  )
}
