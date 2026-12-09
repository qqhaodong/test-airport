import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import { NAV_ITEMS, SETTINGS_TABS } from './nav'
import {
  installBridge,
  mockFetchFailure,
  mockMetaFetch,
  renderRoute,
  resetHarness,
  TEST_CONFIG,
} from '../test/harness'

beforeEach(() => {
  resetHarness()
})

const ROUTES: Array<[string, string]> = [
  ['/overview', '概览'],
  ['/nodes', '节点管理'],
  ['/runs', '检查任务'],
  ['/trends', '趋势分析'],
  ['/recommend', '节点推荐'],
  ['/export', '配置导出'],
  ['/settings/subscriptions', '设置'],
]

describe('导航与路由', () => {
  it('声明七个一级页面且路径唯一', () => {
    expect(NAV_ITEMS).toHaveLength(7)
    expect(new Set(NAV_ITEMS.map((item) => item.path)).size).toBe(7)
    expect(NAV_ITEMS.map((item) => item.path)).toEqual([
      ...ROUTES.slice(0, 6).map(([path]) => path),
      '/settings',
    ])
  })

  it.each(ROUTES)('路由 %s 渲染「%s」且侧栏有 7 项', async (path, heading) => {
    installBridge()
    mockMetaFetch()
    renderRoute(path)

    expect(await screen.findByRole('heading', { level: 1, name: heading })).toBeTruthy()
    const navigation = screen.getByRole('navigation', { name: '主导航' })
    expect(within(navigation).getAllByRole('link')).toHaveLength(7)
  })

  it('设置页有七个 Tab', async () => {
    installBridge()
    mockMetaFetch()
    renderRoute('/settings/scoring')

    expect(await screen.findByRole('tablist', { name: '设置分页' })).toBeTruthy()
    expect(screen.getAllByRole('tab')).toHaveLength(SETTINGS_TABS.length)
    // 这个桩把同一份 meta 回给所有路径，`/api/v1/settings` 因此拿不到设置：
    // 表单区必须如实说「引擎未就绪」而不是渲染一张空表单（真实数据见 settings-engine.test.tsx）。
    expect(await screen.findByText('引擎未就绪时表单只读')).toBeTruthy()
  })

  it('外观切换写入 data-theme', async () => {
    installBridge()
    mockMetaFetch()
    renderRoute('/overview')

    fireEvent.click(await screen.findByRole('radio', { name: '深色' }))
    expect(document.documentElement.dataset.theme).toBe('dark')
  })

  it('未知设置 Tab 回到订阅管理', async () => {
    installBridge()
    mockMetaFetch()
    renderRoute('/settings/unknown')

    expect(await screen.findByRole('heading', { level: 1, name: '设置' })).toBeTruthy()
    expect(screen.getByRole('tab', { name: '订阅管理' }).getAttribute('aria-selected')).toBe('true')
  })

  it('侧栏「新建检查」可从任意页面进入检查任务页（Task 7 全局入口）', async () => {
    installBridge()
    mockMetaFetch()
    renderRoute('/overview')

    // 全局入口是按钮不是导航链接：与托盘「新建检查」、Cmd+N 同一条流程
    const newCheck = await screen.findByRole('button', { name: '新建检查' })
    fireEvent.click(newCheck)

    expect(await screen.findByRole('heading', { level: 1, name: '检查任务' })).toBeTruthy()
  })

  it('引擎状态只在侧栏常驻一处，没有底栏与顶栏胶囊', async () => {
    installBridge()
    mockMetaFetch()
    renderRoute('/overview')

    expect(await screen.findByText('引擎已就绪')).toBeTruthy()
    expect(screen.getAllByText('引擎已就绪')).toHaveLength(1)
    expect(screen.queryByRole('contentinfo')).toBeNull()
    expect(document.querySelector('.app-statusbar')).toBeNull()
    expect(document.querySelector('.ui-engine-pill')).toBeNull()
    expect(screen.queryByText(/数据只在本机/)).toBeNull()
    // 顶栏只剩页面名，没有口号式副标题
    expect(document.querySelector('.app-titlebar__subtitle')).toBeNull()
    // 外壳瘦身后七项导航与全局「新建检查」入口原样保留
    const navigation = screen.getByRole('navigation', { name: '主导航' })
    expect(within(navigation).getAllByRole('link')).toHaveLength(7)
    expect(screen.getByRole('button', { name: '新建检查' })).toBeTruthy()
  })

  it('退出状态未确认时显示准确的 banner、重试动作和日志入口', async () => {
    const bridge = installBridge()
    const retryEngine = vi.fn(async () => ({ status: 'starting' as const, restarts: 0 }))
    const revealPath = vi.fn(async () => true)
    bridge.getEngineState = vi.fn(async () => ({
      status: 'unavailable' as const,
      restarts: 0,
      canRetry: true,
      detail: '本地引擎退出超时，目前无法确认它已停止（PID 1234）',
    }))
    bridge.retryEngine = retryEngine
    bridge.revealPath = revealPath
    mockMetaFetch()
    renderRoute('/overview')

    expect(await screen.findByText('本地引擎退出超时', { exact: true })).toBeTruthy()
    expect(screen.getAllByRole('button', { name: '重试引擎' })).toHaveLength(1)
    expect(screen.getByRole('button', { name: '重试启动本地服务' })).toBeTruthy()
    expect(screen.getAllByRole('button', { name: '查看引擎日志' })).toHaveLength(2)

    fireEvent.click(screen.getAllByRole('button', { name: '查看引擎日志' })[0]!)
    expect(revealPath).toHaveBeenCalledWith(TEST_CONFIG.logsDir)

    fireEvent.click(screen.getByRole('button', { name: '重试启动本地服务' }))
    await waitFor(() => expect(retryEngine).toHaveBeenCalledTimes(1))
  })
})

describe('空态与引擎状态的真实性', () => {
  it('节点页显示导入空态，不出现节点行', async () => {
    installBridge()
    mockMetaFetch()
    renderRoute('/nodes')

    expect(await screen.findByText('还没有导入订阅')).toBeTruthy()
    expect(screen.queryByRole('row')).toBeNull()
  })

  it('概览不伪造检查指标', async () => {
    installBridge()
    mockMetaFetch()
    renderRoute('/overview')

    expect((await screen.findAllByText('完成检查后统计')).length).toBe(3)
    await waitFor(() => {
      expect(screen.getByTestId('metric-nodes').textContent).toContain('0')
    })
  })

  it('引擎不可用时给出真实的断连提示', async () => {
    installBridge()
    mockFetchFailure()
    renderRoute('/overview')

    expect(await screen.findByText('本地引擎未连接')).toBeTruthy()
  })
})
