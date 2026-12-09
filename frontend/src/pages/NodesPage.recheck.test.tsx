import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { apiError, json, mockApi } from '../test/api-mock'
import type { MockRoute } from '../test/api-mock'
import { installBridge, m2Meta, makeNode, renderRoute, resetHarness, TEST_SUBSCRIPTION } from '../test/harness'

function renderNode(id: string, respond: MockRoute['respond']) {
  const node = makeNode({ id, name: `测试节点-${id}` })
  const api = mockApi([
    { method: 'GET', path: '/api/v1/subscriptions', respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }) },
    { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [node], total: 1, matched: 1 }) },
    { method: 'GET', path: `/api/v1/nodes/${id}`, respond: () => json(node) },
    { method: 'GET', path: `/api/v1/nodes/${id}/exit-history`, respond: () => json({ current: null, previous: null }) },
    { method: 'GET', path: '/api/v1/nodes/latest-results', respond: () => json({ results: {}, configStale: {} }) },
    { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
    { method: 'POST', path: '/api/v1/runs', respond },
  ], m2Meta({ counts: { subscriptions: 1, nodes: 1, runs: 0 } }))
  installBridge()
  renderRoute('/nodes')
  return {
    async openDrawer() {
      fireEvent.click(await screen.findByRole('button', { name: '详情 ›' }))
      return screen.findByRole('dialog', { name: `节点详情：${node.name}` })
    },
    postCount: () => api.count('/api/v1/runs', 'POST'),
  }
}

function recheck(drawer: HTMLElement): HTMLButtonElement {
  return within(drawer).getByRole<HTMLButtonElement>('button', { name: /^(重新检查|检查中\.\.\.)$/ })
}

function closeDrawer(drawer: HTMLElement) {
  fireEvent.click(within(drawer).getByRole('button', { name: '关闭节点详情' }))
}

function heldResponse() {
  let release!: (response: Response) => void
  const response = new Promise<Response>((resolve) => { release = resolve })
  return { response, release }
}

const globalCSS = readFileSync(resolve(process.cwd(), 'frontend/src/styles/global.css'), 'utf8')

function readLayerToken(name: string): number {
  const match = globalCSS.match(new RegExp(`--z-${name}:\\s*(\\d+)`))
  if (!match) throw new Error(`missing --z-${name} token`)
  return Number(match[1])
}

function readFixedLayer(selector: string): number {
  const match = globalCSS.match(new RegExp(`${selector}[^}]*z-index:\\s*(?:var\\(--z-([^)]+)\\)|(\\d+))`, 's'))
  if (!match) throw new Error(`missing z-index for ${selector}`)
  return match[1] ? readLayerToken(match[1]) : Number(match[2])
}

beforeEach(resetHarness)
afterEach(resetHarness)

describe('F2 节点详情重新检查', () => {
  it('从键盘右键菜单打开并关闭详情后将焦点恢复到原节点行', async () => {
    const fixture = renderNode('keyboard-context-focus', () =>
      json({ id: 'queued-keyboard-context-focus', status: 'queued' }, 202),
    )
    const row = (await screen.findByText('测试节点-keyboard-context-focus')).closest('[role="row"]')
    if (!(row instanceof HTMLElement)) throw new Error('node row was not rendered')
    row.focus()

    fireEvent.keyDown(row, { key: 'ContextMenu' })
    fireEvent.click(await screen.findByRole('menuitem', { name: '查看详情' }))
    const drawer = await screen.findByRole('dialog', { name: '节点详情：测试节点-keyboard-context-focus' })
    fireEvent.click(within(drawer).getByRole('button', { name: '关闭节点详情' }))

    expect(screen.queryByRole('dialog', { name: '节点详情：测试节点-keyboard-context-focus' })).toBeNull()
    expect(document.activeElement).toBe(row)
    expect(fixture.postCount()).toBe(0)
  })

  it('在抽屉打开时使用横幅层级令牌，状态可访问且关闭抽屉仍可交互', async () => {
    const pending = heldResponse()
    const fixture = renderNode('banner-layer', () => pending.response)
    const drawer = await fixture.openDrawer()
    fireEvent.click(recheck(drawer))
    await waitFor(() => expect(fixture.postCount()).toBe(1))

    const banner = screen
      .getAllByText('正在提交检查请求…')
      .find((item) => item.textContent === '正在提交检查请求…' && item.getAttribute('style')?.includes('position: fixed'))
    expect(banner).toBeDefined()
    if (!banner) throw new Error('pending status banner was not rendered')
    expect(banner.getAttribute('role')).toBe('status')
    expect(banner.getAttribute('aria-live')).toBe('polite')
    expect(banner.getAttribute('style')).toContain('z-index: var(--z-banner)')

    const bannerLayer = readLayerToken('banner')
    const drawerLayer = readFixedLayer('\\.app-drawer\\s*\\{')
    const dialogBackdropLayer = readLayerToken('overlay')
    const dialogPanelLayer = readLayerToken('sheet')
    expect(bannerLayer).toBeLessThan(drawerLayer)
    expect(bannerLayer).toBeLessThan(dialogBackdropLayer)
    expect(bannerLayer).toBeLessThan(dialogPanelLayer)
    expect((within(drawer).getByRole('button', { name: '关闭节点详情' }) as HTMLButtonElement).disabled).toBe(false)

    closeDrawer(drawer)
    expect(screen.queryByRole('dialog', { name: '节点详情：测试节点-banner-layer' })).toBeNull()
    expect(
      screen.getAllByText('正在提交检查请求…').some((item) => item.getAttribute('role') === 'status' && item.getAttribute('style')?.includes('position: fixed')),
    ).toBe(true)

    await act(async () => pending.release(json({ id: 'queued-banner-layer', status: 'queued' }, 202)))
  })

  it('关闭抽屉并往返路由，迟到的失败仍保留原任务的锁', async () => {
    const pending = heldResponse()
    const fixture = renderNode('late-unknown', () => pending.response)
    const drawer = await fixture.openDrawer()
    fireEvent.click(recheck(drawer))
    await waitFor(() => expect(fixture.postCount()).toBe(1))
    closeDrawer(drawer)
    fireEvent.click(screen.getByRole('link', { name: '趋势分析' }))
    fireEvent.click(screen.getByRole('link', { name: '节点管理' }))
    const reopened = await fixture.openDrawer()
    expect(recheck(reopened).disabled).toBe(true)
    fireEvent.click(recheck(reopened))
    await act(async () => pending.release(apiError(500, 'UNKNOWN', 'synthetic-internal-message')))
    expect(await within(reopened).findByText(/未能确认任务是否创建/)).toBeTruthy()
    expect(within(reopened).queryByText(/synthetic-internal-message/)).toBeNull()
    expect(recheck(reopened).disabled).toBe(true)
    expect(fixture.postCount()).toBe(1)
  })

  it('从旧页面迟到的有效响应不覆盖新路由或焦点', async () => {
    const pending = heldResponse()
    const fixture = renderNode('late-accepted', () => pending.response)
    const drawer = await fixture.openDrawer()
    fireEvent.click(recheck(drawer))
    await waitFor(() => expect(fixture.postCount()).toBe(1))
    closeDrawer(drawer)
    const trends = screen.getByRole('link', { name: '趋势分析' })
    fireEvent.click(trends)
    trends.focus()
    await act(async () => pending.release(json({ id: 'queued-run', status: 'queued' }, 202)))
    expect(trends.getAttribute('aria-current')).toBe('page')
    expect(document.activeElement).toBe(trends)
    expect(fixture.postCount()).toBe(1)
  })

  it('无法证明 408 请求没有受理时，阻止重试', async () => {
    const fixture = renderNode('unknown-408', () => apiError(408, 'TIMEOUT', 'synthetic timeout'))
    const drawer = await fixture.openDrawer()
    fireEvent.click(recheck(drawer))
    expect(await within(drawer).findByText(/未能确认任务是否创建/)).toBeTruthy()
    expect(recheck(drawer).disabled).toBe(true)
    fireEvent.click(recheck(drawer))
    expect(fixture.postCount()).toBe(1)
  })

  it('队列明确拒绝受理时，用户可在条件恢复后重新提交', async () => {
    let attempts = 0
    const fixture = renderNode('queue-full', () => {
      attempts += 1
      return attempts === 1
        ? apiError(429, 'QUEUE_FULL', 'synthetic queue response')
        : json({ id: 'queued-run', status: 'queued' }, 202)
    })
    const drawer = await fixture.openDrawer()
    fireEvent.click(recheck(drawer))
    expect(await within(drawer).findByText(/检查队列已满/)).toBeTruthy()
    expect(recheck(drawer).disabled).toBe(false)
    fireEvent.click(recheck(drawer))
    await waitFor(() => expect(screen.getByRole('link', { name: '检查任务' }).getAttribute('aria-current')).toBe('page'))
    expect(fixture.postCount()).toBe(2)
  })
})
