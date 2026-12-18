/**
 * 首检引导块的按需加载（真实壳层、首次启动自动打开）：完整引导连同 antd 不进首屏，
 * 块还在路上或没取到时，宿主先给出同一套整窗层——打开态照常成立、背景照常隔离、
 * 有可读状态，出口照常可用。
 *
 * 每个用例先 doMock 引导块，让它的 import() 挂起、由用例决定取到还是失败，再重置模块表并
 * 重新载入壳层：块的加载状态与首检会话内存都是模块级的，这样每例都是「新 renderer」。
 */
import { describe, expect, it, vi } from 'vitest'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import type { MockRoute } from '../test/api-mock'

type Attempt = { resolve: () => void; reject: (error: Error) => void }

function controlGuideDialog(): Attempt[] {
  const attempts: Attempt[] = []
  vi.doMock('./guide-dialog', async (importOriginal) => {
    await new Promise<void>((resolve, reject) => attempts.push({ resolve, reject }))
    return importOriginal()
  })
  return attempts
}

async function firstLaunch() {
  vi.resetModules()
  const harness = await import('../test/harness')
  const { json, mockApi } = await import('../test/api-mock')
  const guide = await import('../lib/guide')
  harness.resetHarness()
  harness.installBridge()
  harness.clearGuideState()
  const node = harness.makeNode()
  const routes: MockRoute[] = [
    {
      method: 'GET',
      path: '/api/v1/subscriptions',
      respond: () => json({ items: [harness.TEST_SUBSCRIPTION], total: 1 }),
    },
    { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [node], total: 1, matched: 1 }) },
    {
      method: 'GET',
      path: '/api/v1/nodes/latest-results',
      respond: () => json({ generatedAt: '2026-12-12T00:00:00Z', results: {}, configStale: {} }),
    },
    { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
    { method: 'GET', path: '/api/v1/recommendations', respond: () => json({ hasRun: false }) },
  ]
  mockApi(routes, harness.m2Meta())
  harness.renderRoute('/overview')
  return { guide }
}

function loadingLayer(): HTMLElement {
  return screen.getByTestId('first-run-guide-loading')
}

function expectBackgroundIsolated() {
  for (const selector of ['.app-skip-link', '.app-titlebar', '.app-body']) {
    const region = document.querySelector(selector)
    expect(region, selector).not.toBeNull()
    expect(region?.hasAttribute('inert'), `${selector} inert`).toBe(true)
    expect(region?.getAttribute('aria-hidden'), `${selector} aria-hidden`).toBe('true')
  }
}

function expectBackgroundInteractive() {
  for (const selector of ['.app-skip-link', '.app-titlebar', '.app-body']) {
    const region = document.querySelector(selector)
    expect(region?.hasAttribute('inert'), `${selector} inert`).toBe(false)
    expect(region?.getAttribute('aria-hidden'), `${selector} aria-hidden`).not.toBe('true')
  }
}

function pressTab(shiftKey = false): KeyboardEvent {
  const event = new KeyboardEvent('keydown', { key: 'Tab', shiftKey, bubbles: true, cancelable: true })
  ;(document.activeElement ?? document.body).dispatchEvent(event)
  return event
}

/** 真实点击会先让按钮获得焦点：先聚焦再点，按钮随状态卸载后的丢焦才复现得出来。 */
function activate(button: HTMLElement) {
  button.focus()
  fireEvent.click(button)
}

describe('首检引导块按需加载：等待与失败时的整窗层', () => {
  it('首次启动自动打开、块还在路上：按原语义隔离背景，焦点在本层标题、Tab 不出层、Esc 不跳过，有可读状态；取到后换成完整引导', async () => {
    const attempts = controlGuideDialog()
    const { guide } = await firstLaunch()

    const layer = loadingLayer()
    expect(layer.dataset.state).toBe('pending')
    const dialog = screen.getByRole('dialog', { name: '正在打开首检引导' })
    expect(dialog.getAttribute('aria-modal')).toBe('true')
    expect(within(dialog).getByRole('status').textContent).toContain('正在读取引导界面')
    expectBackgroundIsolated()
    expect(document.activeElement).toBe(within(dialog).getByRole('heading', { name: '正在打开首检引导' }))

    // Tab 回环在层的边界接住（层内的顺序交给浏览器）：标题上 Shift+Tab、最后一个按钮上 Tab、
    // 焦点落到层外时，都回到本层的按钮上。
    const defer = within(dialog).getByRole('button', { name: '暂缓，稍后再说' })
    expect(pressTab(true).defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(defer)
    expect(pressTab().defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(defer)
    act(() => defer.blur())
    expect(pressTab().defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(defer)
    document.activeElement?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    expect(screen.getByTestId('first-run-guide-loading')).toBe(layer)

    await waitFor(() => expect(attempts).toHaveLength(1))
    await act(async () => attempts[0]!.resolve())

    const full = await screen.findByTestId('first-run-guide')
    expect(screen.queryByTestId('first-run-guide-loading')).toBeNull()
    expectBackgroundIsolated()
    expect(full.contains(document.activeElement)).toBe(true)
    expect(document.activeElement).toBe(screen.getByRole('heading', { name: '开始前导入节点' }))
    expect(guide.readGuideState()).toBe('unfinished')
  })

  it('块没取到：如实说明并给出重试；重试时焦点留在本层标题，不落在 body；取到后进入完整引导', async () => {
    const attempts = controlGuideDialog()
    await firstLaunch()

    await waitFor(() => expect(attempts).toHaveLength(1))
    await act(async () => attempts[0]!.reject(new Error('模拟：引导块读取失败')))

    const layer = loadingLayer()
    expect(layer.dataset.state).toBe('failed')
    const dialog = screen.getByRole('dialog', { name: '首检引导没有加载成功' })
    expect(within(dialog).getByRole('alert').textContent).toContain('引导界面没有读取成功')
    expect(dialog.textContent).toContain('原因：')
    expectBackgroundIsolated()
    expect(dialog.contains(document.activeElement)).toBe(true)

    activate(within(dialog).getByRole('button', { name: '重试加载' }))
    expect(loadingLayer().dataset.state).toBe('pending')
    expect(document.activeElement).toBe(screen.getByRole('heading', { name: '正在打开首检引导' }))
    expectBackgroundIsolated()

    await waitFor(() => expect(attempts).toHaveLength(2))
    await act(async () => attempts[1]!.resolve())
    expect(await screen.findByTestId('first-run-guide')).toBeTruthy()
    expect(screen.queryByTestId('first-run-guide-loading')).toBeNull()
  })

  it('块没取到时「暂缓」：只关闭不写持久状态，焦点回到概览入口，本会话不再自动弹出；从入口再开会重新读取，之后关闭再开不再等待', async () => {
    const attempts = controlGuideDialog()
    const { guide } = await firstLaunch()

    await waitFor(() => expect(attempts).toHaveLength(1))
    await act(async () => attempts[0]!.reject(new Error('模拟：引导块读取失败')))
    activate(within(loadingLayer()).getByRole('button', { name: '暂缓，稍后再说' }))

    expect(screen.queryByTestId('first-run-guide-loading')).toBeNull()
    expect(guide.readGuideState()).toBe('unfinished')
    expectBackgroundInteractive()
    const entry = await screen.findByTestId('first-run-entry-start')
    await waitFor(() => expect(document.activeElement).toBe(entry))

    // 状态通知照旧是「未完成」：本会话暂缓过，不自动重开
    act(() => guide.writeGuideState('unfinished'))
    expect(screen.queryByTestId('first-run-guide-loading')).toBeNull()
    expect(screen.queryByTestId('first-run-guide')).toBeNull()

    // 从入口手动打开：上次没取到，这次重新读取
    activate(entry)
    expect(loadingLayer().dataset.state).toBe('pending')
    expectBackgroundIsolated()
    await waitFor(() => expect(attempts).toHaveLength(2))
    await act(async () => attempts[1]!.resolve())
    const full = await screen.findByTestId('first-run-guide')
    await waitFor(() =>
      expect(within(full).getByRole('button', { name: /暂缓/ }).hasAttribute('disabled')).toBe(false),
    )

    // 引导块已在本会话取到：暂缓后再开，同一次点击里就是完整引导
    activate(within(full).getByRole('button', { name: /暂缓/ }))
    expect(screen.queryByTestId('first-run-guide')).toBeNull()
    activate(await screen.findByTestId('first-run-entry-start'))
    expect(screen.getByTestId('first-run-guide')).toBeTruthy()
    expect(screen.queryByTestId('first-run-guide-loading')).toBeNull()
    expect(attempts).toHaveLength(2)
  })
})
