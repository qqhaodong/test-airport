/**
 * 按需加载的一级页面（真实壳层）：页面块还在路上或没取到时，等待与失败只占 Outlet，
 * 壳层的导航、标题、外观、主内容落点与菜单 / 托盘切页照常可用。
 *
 * 每个用例先 doMock 一个页面模块，让它的 import() 挂起、由用例决定取到还是失败，再重置
 * 模块表并重新载入壳层：页面块的加载状态是模块级的，这样每例都从「还没取过」起步。
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'

type Attempt = { resolve: () => void; reject: (error: Error) => void }

/** 把一个页面模块换成可控的 import()：每次 import 都挂起，等用例 resolve / reject。 */
function controlPage(path: string, exportName: string, testId: string): Attempt[] {
  const attempts: Attempt[] = []
  vi.doMock(path, async () => {
    await new Promise<void>((resolve, reject) => attempts.push({ resolve, reject }))
    const { createElement } = await import('react')
    return { [exportName]: () => createElement('p', { 'data-testid': testId }, `${exportName} 已加载`) }
  })
  return attempts
}

async function freshHarness() {
  vi.resetModules()
  const harness = await import('../test/harness')
  harness.resetHarness()
  harness.mockMetaFetch()
  return harness
}

function navigation(): HTMLElement {
  return screen.getByRole('navigation', { name: '主导航' })
}

function navLink(name: string): HTMLElement {
  return within(navigation()).getByRole('link', { name })
}

function mainContent(): HTMLElement {
  const main = document.getElementById('main-content')
  expect(main).not.toBeNull()
  return main as HTMLElement
}

function titlebarTitle(): string | null | undefined {
  return document.querySelector('.app-titlebar__title')?.textContent
}

function expectBackgroundInteractive() {
  for (const selector of ['.app-skip-link', '.app-titlebar', '.app-body']) {
    const region = document.querySelector(selector)
    expect(region, selector).not.toBeNull()
    expect(region?.hasAttribute('inert'), `${selector} inert`).toBe(false)
    expect(region?.getAttribute('aria-hidden'), `${selector} aria-hidden`).not.toBe('true')
  }
}

beforeEach(() => {
  window.history.replaceState(null, '', '/')
})

describe('按需加载的一级页面：等待与失败只占 Outlet', () => {
  it('首次进入还没取到的页面：导航高亮、标题与等待态立刻切过去，背景不隔离，外观与侧栏照常；取到后换成真实页面', async () => {
    const attempts = controlPage('../pages/TrendsPage', 'TrendsPage', 'trends-stub')
    const harness = await freshHarness()
    harness.installBridge()
    harness.renderRoute('/overview')
    expect(await screen.findByRole('heading', { level: 1, name: '概览' })).toBeTruthy()

    fireEvent.click(navLink('趋势分析'))

    const pending = screen.getByTestId('route-page-pending')
    expect(pending.getAttribute('role')).toBe('status')
    expect(pending.textContent).toContain('正在加载「趋势分析」')
    expect(mainContent().contains(pending)).toBe(true)
    expect(navLink('趋势分析').getAttribute('aria-current')).toBe('page')
    expect(titlebarTitle()).toBe('趋势分析')
    expect(screen.getByRole('link', { name: '跳到主要内容' }).getAttribute('href')).toBe('#main-content')
    expectBackgroundInteractive()

    fireEvent.click(screen.getByRole('radio', { name: '深色' }))
    expect(document.documentElement.dataset.theme).toBe('dark')

    // 加载途中离开再回来：不重复发起，取到之后直接是真实页面
    fireEvent.click(navLink('概览'))
    expect(await screen.findByRole('heading', { level: 1, name: '概览' })).toBeTruthy()
    await waitFor(() => expect(attempts).toHaveLength(1))
    await act(async () => attempts[0]!.resolve())

    fireEvent.click(navLink('趋势分析'))
    expect(screen.getByTestId('trends-stub')).toBeTruthy()
    expect(screen.queryByTestId('route-page-pending')).toBeNull()
    expect(attempts).toHaveLength(1)
  })

  it('深链接直接进入、页面块取不到：失败与重试只在主内容区，侧栏照常；回来时自动重读，重试成功后焦点在主内容', async () => {
    const attempts = controlPage('../pages/RecommendPage', 'RecommendPage', 'recommend-stub')
    const harness = await freshHarness()
    harness.installBridge()
    harness.renderRoute('/recommend')

    // 壳层同步就位：导航、标题、等待态（在主内容里）
    expect(within(navigation()).getAllByRole('link')).toHaveLength(7)
    expect(titlebarTitle()).toBe('节点推荐')
    expect(mainContent().contains(screen.getByTestId('route-page-pending'))).toBe(true)

    await waitFor(() => expect(attempts).toHaveLength(1))
    await act(async () => attempts[0]!.reject(new Error('模拟：页面资源读取失败')))

    const failed = screen.getByTestId('route-page-failed')
    expect(failed.getAttribute('role')).toBe('alert')
    expect(mainContent().contains(failed)).toBe(true)
    expect(failed.textContent).toContain('「节点推荐」没有加载成功')
    expect(failed.textContent).toContain('原因：')
    expectBackgroundInteractive()

    // 侧栏照常：去概览，再回来时自动重新读取（这一次仍失败）
    fireEvent.click(navLink('概览'))
    expect(await screen.findByRole('heading', { level: 1, name: '概览' })).toBeTruthy()
    fireEvent.click(navLink('节点推荐'))
    expect(screen.getByTestId('route-page-pending')).toBeTruthy()
    expect(screen.queryByTestId('route-page-failed')).toBeNull()
    await waitFor(() => expect(attempts).toHaveLength(2))
    await act(async () => attempts[1]!.reject(new Error('模拟：页面资源仍读取失败')))

    // 重试：失败提示与按钮一起换成等待态，焦点交给主内容而不是落在 body
    const retry = screen.getByRole('button', { name: '重试加载' })
    retry.focus()
    fireEvent.click(retry)
    expect(screen.getByTestId('route-page-pending')).toBeTruthy()
    expect(document.activeElement).toBe(mainContent())

    await waitFor(() => expect(attempts).toHaveLength(3))
    await act(async () => attempts[2]!.resolve())
    expect(screen.getByTestId('recommend-stub')).toBeTruthy()
    expect(document.activeElement).toBe(mainContent())
  })

  it('菜单 / 托盘切页（Cmd+N、偏好设置走同一桥接）进入按需页面：先给等待态，取到后显示', async () => {
    const attempts = controlPage('../pages/RunsPage', 'RunsPage', 'runs-stub')
    const harness = await freshHarness()
    const bridge = harness.installBridge()
    let navigateFromMain: (path: string) => void = () => undefined
    bridge.onNavigate = vi.fn((listener: (path: string) => void) => {
      navigateFromMain = listener
      return () => undefined
    })
    const { App } = await import('./App')
    render(<App />)
    expect(await screen.findByRole('heading', { level: 1, name: '概览' })).toBeTruthy()

    act(() => navigateFromMain('/runs'))

    expect(navLink('检查任务').getAttribute('aria-current')).toBe('page')
    expect(titlebarTitle()).toBe('检查任务')
    expect(mainContent().contains(screen.getByTestId('route-page-pending'))).toBe(true)

    await waitFor(() => expect(attempts).toHaveLength(1))
    await act(async () => attempts[0]!.resolve())
    expect(screen.getByTestId('runs-stub')).toBeTruthy()
  })
})
