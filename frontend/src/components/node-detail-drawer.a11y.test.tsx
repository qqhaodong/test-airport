/**
 * F2 节点详情抽屉的模态无障碍回归（在真实壳层上）。
 *
 * 抽屉打开后是模态层登记表里的一层：背景的 inert / aria-hidden 由壳层统一持有，抽屉自己
 * 不往壳层的背景区域写属性。所以这些用例在真实的 AppShell + NodesPage 上打开抽屉，断言
 * DOM 里真实存在的属性与焦点，而不是在一个手搭的 DOM 里单独渲染抽屉。
 *
 * jsdom 的边界如实说明，不用它冒充浏览器：
 *  - jsdom 没有实现 inert 的聚焦屏蔽。旧版 F2.6「背景按钮 focus() 应失败」在这里永远不
 *    成立；本文件断言的是承载它的 inert / aria-hidden 属性，「背景不可聚焦」在真实 Chromium
 *    探针里验证（docs/evidence/f2-modal-layers-20261205）。
 *  - 派发 keydown 只验证抽屉自己的 Tab 回环处理逻辑：焦点在边缘时按键被接住
 *    （preventDefault）并送到另一端。浏览器的默认 Tab 移动不在 jsdom 里执行，同样只在
 *    真实 Chromium 里验证。
 *  - 测试之间不手动清空 body：Testing Library 的 afterEach cleanup 负责卸载。
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { installBridge, makeNode, m4Meta, renderRoute, resetHarness, TEST_SUBSCRIPTION } from '../test/harness'
import { json, mockApi } from '../test/api-mock'
import type { MockRoute } from '../test/api-mock'
import { completeGuide, requestGuideOpen } from '../lib/guide'
import { NodeDetailDrawer } from './node-detail-drawer'

const NODE = makeNode({
  id: 'node-a11y',
  name: '离线节点甲',
  host: 'node.example.invalid',
  port: 8443,
})

/** 节点页需要的最小合成引擎：一个节点、一条订阅、没有检查记录。 */
function nodesRoutes(): MockRoute[] {
  return [
    {
      method: 'GET',
      path: '/api/v1/subscriptions',
      respond: () => json({ items: [TEST_SUBSCRIPTION], total: 1 }),
    },
    {
      method: 'GET',
      path: '/api/v1/nodes',
      respond: () => json({ items: [NODE], total: 1, matched: 1 }),
    },
    {
      method: 'GET',
      path: '/api/v1/nodes/latest-results',
      respond: () => json({ generatedAt: '2026-12-05T00:00:00Z', results: {}, configStale: {} }),
    },
    { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
    { method: 'GET', path: '/api/v1/recommendations', respond: () => json({ hasRun: false }) },
  ]
}

const SHELL_REGIONS = ['.app-skip-link', '.app-titlebar', '.app-body'] as const

/** 壳层直接持有的三块背景：inert 与 aria-hidden 都在。 */
function expectBackgroundIsolated() {
  for (const selector of SHELL_REGIONS) {
    const region = document.querySelector(selector)
    expect(region, selector).not.toBeNull()
    expect(region?.hasAttribute('inert'), `${selector} inert`).toBe(true)
    expect(region?.getAttribute('aria-hidden'), `${selector} aria-hidden`).toBe('true')
  }
  // 侧栏与主内容在 .app-body 里面：随祖先一起 inert。
  expect(document.querySelector('.app-sidebar')?.closest('[inert]')).not.toBeNull()
  expect(document.getElementById('main-content')?.closest('[inert]')).not.toBeNull()
}

function expectBackgroundInteractive() {
  for (const selector of SHELL_REGIONS) {
    const region = document.querySelector(selector)
    expect(region, selector).not.toBeNull()
    expect(region?.hasAttribute('inert'), `${selector} inert`).toBe(false)
    expect(region?.getAttribute('aria-hidden'), `${selector} aria-hidden`).not.toBe('true')
  }
}

function drawer(): HTMLElement {
  return screen.getByTestId('node-detail-drawer')
}

/** 关闭按钮。抽屉被压住时带 aria-hidden，按可见性过滤的角色查询找不到它，所以显式包含隐藏元素。 */
function closeButton(dialog: HTMLElement = drawer()): HTMLButtonElement {
  return within(dialog).getByRole('button', { name: '关闭节点详情', hidden: true }) as HTMLButtonElement
}

/** 与抽屉 Tab 回环处理相同的「可聚焦」口径：排除 disabled 与 tabindex="-1"。 */
function focusableIn(dialog: HTMLElement): HTMLElement[] {
  return Array.from<HTMLElement>(
    dialog.querySelectorAll(
      'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]',
    ),
  ).filter((element) => element.getAttribute('tabindex') !== '-1')
}

/** 在当前焦点元素上派发一次按键；返回事件是否被处理函数接住（preventDefault）。 */
function pressKey(key: string, shiftKey = false): boolean {
  const event = new KeyboardEvent('keydown', { key, shiftKey, bubbles: true, cancelable: true })
  document.activeElement?.dispatchEvent(event)
  return event.defaultPrevented
}

/** 背景里的「详情」按钮：背景被 aria-hidden 隐藏，按可见性过滤的查询找不到它。 */
function detailOpener(): HTMLElement {
  return screen.getAllByRole('button', { name: '详情 ›', hidden: true })[0] as HTMLElement
}

async function openDrawer(): Promise<HTMLElement> {
  const opener = (await screen.findAllByRole('button', { name: '详情 ›' }))[0]
  expect(opener).toBeTruthy()
  fireEvent.click(opener as HTMLElement)
  const dialog = await screen.findByRole('dialog', { name: '节点详情：离线节点甲' })
  await waitFor(() => expect(document.activeElement).toBe(closeButton(dialog)))
  return dialog
}

beforeEach(() => {
  resetHarness()
  installBridge()
  mockApi(nodesRoutes(), m4Meta())
})

describe('节点详情抽屉：模态层与背景隔离', () => {
  it('F2.1: 打开抽屉时，所有背景元素设为 inert（由壳层统一持有）', async () => {
    renderRoute('/nodes')
    expectBackgroundInteractive()

    const dialog = await openDrawer()

    // 抽屉是对话框，挂在 body 下，不在被隔离的背景里
    expect(dialog.getAttribute('aria-modal')).toBe('true')
    expect(dialog.getAttribute('aria-label')).toBe('节点详情：离线节点甲')
    expect(dialog.closest('[inert]')).toBeNull()
    expectBackgroundIsolated()
    // 页面里只有这一个对话框
    expect(screen.getAllByRole('dialog')).toHaveLength(1)
  })

  it('F2.2: 关闭抽屉时恢复背景可交互', async () => {
    renderRoute('/nodes')
    await openDrawer()
    expectBackgroundIsolated()

    // 关闭抽屉：背景恢复
    fireEvent.click(closeButton())
    await waitFor(() => expect(screen.queryByTestId('node-detail-drawer')).toBeNull())
    expectBackgroundInteractive()
  })

  it('F2.2b: 关闭被压住的抽屉不撤掉上层仍需要的隔离，焦点不逃到背景', async () => {
    renderRoute('/nodes')
    await openDrawer()
    // 首检引导打开在抽屉上面（应用的打开事件）
    act(() => {
      requestGuideOpen()
    })
    const guide = await screen.findByTestId('first-run-guide')
    const opener = detailOpener()
    // 被压住的抽屉整层 inert 并对辅助技术隐藏；背景隔离仍在
    expect(drawer().closest('.app-drawer')?.hasAttribute('inert')).toBe(true)
    expect(drawer().closest('.app-drawer')?.getAttribute('aria-hidden')).toBe('true')
    expectBackgroundIsolated()

    // 抽屉在下层被关闭（这里直接触发它的关闭入口）
    fireEvent.click(closeButton())
    await waitFor(() => expect(screen.queryByTestId('node-detail-drawer')).toBeNull())

    // 上层的首检仍开着：隔离必须保留，焦点仍停在首检里，没有回到背景的「详情」按钮
    expect(screen.getByTestId('first-run-guide')).toBe(guide)
    expectBackgroundIsolated()
    expect(guide.contains(document.activeElement)).toBe(true)
    expect(document.activeElement).not.toBe(opener)

    // 之后上层也关闭：隔离随之全部解除，没有残留的层把背景锁死
    act(() => {
      completeGuide()
    })
    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())
    expect(screen.queryByTestId('node-detail-drawer')).toBeNull()
    expectBackgroundInteractive()
  })

  it('F2.2c: 首检在抽屉上方暂缓：两层都离开后背景恢复，不残留隔离', async () => {
    renderRoute('/nodes')
    await openDrawer()
    act(() => {
      requestGuideOpen()
    })
    const guide = await screen.findByTestId('first-run-guide')
    expectBackgroundIsolated()

    // 走首检自己的「暂缓」入口：引导关闭并回到概览，节点页连同抽屉一起卸载
    const defer = within(guide).getByRole('button', { name: '暂缓，稍后再说' })
    await waitFor(() => expect((defer as HTMLButtonElement).disabled).toBe(false))
    fireEvent.click(defer)
    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())
    expect(screen.queryByTestId('node-detail-drawer')).toBeNull()
    await waitFor(() =>
      expect(document.querySelector('a[href="/overview"]')?.getAttribute('aria-current')).toBe(
        'page',
      ),
    )
    // 两层都不在了：背景三块都不再隔离，页面里没有残留的对话框
    expectBackgroundInteractive()
    expect(screen.queryByRole('dialog')).toBeNull()
    // 宿主的暂缓回焦照常工作：本夹具已有检查记录（入口条不出现），焦点退到主内容，不留在 body
    expect(screen.queryByTestId('first-run-entry-bar')).toBeNull()
    const main = document.getElementById('main-content')
    expect(main).not.toBeNull()
    await waitFor(() => expect(document.activeElement).toBe(main))
  })

  it('F2.3: 打开抽屉时，初始焦点在关闭按钮', async () => {
    renderRoute('/nodes')
    const dialog = await openDrawer()
    expect(document.activeElement).toBe(closeButton(dialog))
  })

  it('F2.4: Tab 在抽屉末尾被接住并回到第一个可聚焦元素，不逃逸到背景', async () => {
    renderRoute('/nodes')
    const dialog = await openDrawer()
    const focusable = focusableIn(dialog)
    expect(focusable.length).toBeGreaterThan(2)
    const first = focusable[0]
    const last = focusable[focusable.length - 1]
    if (!first || !last) throw new Error('抽屉内可聚焦元素不足')

    last.focus()
    // 边缘处的 Tab 由抽屉接住（不交给浏览器默认行为），焦点回到第一个
    expect(pressKey('Tab')).toBe(true)
    expect(document.activeElement).toBe(first)
    expect(dialog.contains(document.activeElement)).toBe(true)
    // 反复在边缘派发，焦点始终留在抽屉里
    for (let round = 0; round < 5; round += 1) {
      expect(pressKey('Tab')).toBe(false)
      expect(dialog.contains(document.activeElement)).toBe(true)
      last.focus()
      expect(pressKey('Tab')).toBe(true)
      expect(document.activeElement).toBe(first)
    }
    // 背景控件不在抽屉内
    expect(document.activeElement).not.toBe(document.querySelector('.app-titlebar'))
  })

  it('F2.5: Shift+Tab 在抽屉开头被接住并循环到最后一个可聚焦元素', async () => {
    renderRoute('/nodes')
    const dialog = await openDrawer()
    const focusable = focusableIn(dialog)
    const first = focusable[0]
    const last = focusable[focusable.length - 1]
    if (!first || !last) throw new Error('抽屉内可聚焦元素不足')

    first.focus()
    expect(pressKey('Tab', true)).toBe(true)
    expect(document.activeElement).toBe(last)
    expect(document.activeElement).not.toBe(document.body)
    expect(document.activeElement).not.toBe(closeButton())
  })

  it('F2.6: 背景元素被 inert 隔离（属性由壳层持有；聚焦屏蔽在真实 Chromium 验证）', async () => {
    renderRoute('/nodes')
    await openDrawer()
    // jsdom 不实现 inert 的聚焦屏蔽，这里断言承载它的属性；真实浏览器里
    // skip link / 标题栏 / 侧栏都聚焦不了，见 Chromium 探针的 backgroundFocus 记录。
    expectBackgroundIsolated()
    // 抽屉自己的遮罩与面板不在 inert 子树里
    expect(drawer().closest('[inert]')).toBeNull()
  })

  it('F2.7: Esc 关闭抽屉并恢复背景；焦点在这一次按键里回到触发按钮，不经过 body', async () => {
    renderRoute('/nodes')
    await openDrawer()
    expectBackgroundIsolated()
    const opener = detailOpener()

    act(() => {
      pressKey('Escape')
    })
    // 关闭的调用返回时：抽屉已卸载、背景已恢复、焦点已在触发按钮上（不等下一帧）
    expect(screen.queryByTestId('node-detail-drawer')).toBeNull()
    expectBackgroundInteractive()
    expect(document.activeElement).toBe(opener)
    expect(document.activeElement).not.toBe(document.body)
    // 关闭后按键监听随之卸载：再按 Esc 不会出错
    pressKey('Escape')
    expect(screen.queryByTestId('node-detail-drawer')).toBeNull()
  })

  it('F2.7b: 被更高的模态层压住时，抽屉不响应 Esc 也不拦截 Tab', async () => {
    renderRoute('/nodes')
    await openDrawer()
    act(() => {
      requestGuideOpen()
    })
    await screen.findByTestId('first-run-guide')
    const guideTitle = screen.getByRole('heading', { name: '开始前导入节点' })

    // 按键在 act 里派发：处理函数里的状态更新先落地，再断言「什么都没变」。
    // 否则错误实现下的关闭还没提交，同步断言会空过。
    await act(async () => {
      expect(pressKey('Escape')).toBe(false)
    })
    expect(screen.getByTestId('node-detail-drawer')).toBeTruthy()
    expect(screen.getByTestId('first-run-guide')).toBeTruthy()
    expectBackgroundIsolated()
    expect(document.activeElement).toBe(guideTitle)

    // 焦点停在首检标题上按正向 Tab：首检在此处不接键，被压住的抽屉也不接、不把焦点拉回自己
    await act(async () => {
      expect(pressKey('Tab')).toBe(false)
    })
    expect(document.activeElement).toBe(guideTitle)
    // Shift+Tab：首检自己的回环照常工作，焦点留在首检里，不会进入抽屉或落到背景
    await act(async () => {
      pressKey('Tab', true)
    })
    expect(screen.getByTestId('first-run-guide').contains(document.activeElement)).toBe(true)
    expect(screen.getByTestId('node-detail-drawer').contains(document.activeElement)).toBe(false)
  })

  it('F2.7c: 回到栈顶后焦点接回抽屉，抽屉自身的 inert 解除', async () => {
    renderRoute('/nodes')
    const dialog = await openDrawer()
    act(() => {
      requestGuideOpen()
    })
    await screen.findByTestId('first-run-guide')
    expect(dialog.closest('.app-drawer')?.hasAttribute('inert')).toBe(true)

    // 上层关闭（这里用应用自己的完成入口关掉首检），抽屉回到栈顶
    act(() => {
      completeGuide()
    })
    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())
    expect(drawer().closest('.app-drawer')?.hasAttribute('inert')).toBe(false)
    expect(drawer().closest('.app-drawer')?.getAttribute('aria-hidden')).not.toBe('true')
    expectBackgroundIsolated()
    await waitFor(() => expect(document.activeElement).toBe(closeButton()))
  })

  it('F2.8: 确保 #main-content 可作为 fallback 聚焦目标', async () => {
    renderRoute('/nodes')
    await openDrawer()
    const main = document.getElementById('main-content')
    expect(main?.getAttribute('tabindex')).toBe('-1')

    // 受控变更：触发按钮消失后再关闭抽屉，焦点落到主内容而不是 body
    const opener = detailOpener()
    opener.remove()
    fireEvent.click(closeButton())
    await waitFor(() => expect(screen.queryByTestId('node-detail-drawer')).toBeNull())
    expect(document.activeElement).toBe(main)
    expect(document.activeElement).not.toBe(document.body)
    expectBackgroundInteractive()
  })

  it('F2.9: Tab 陷阱正确排除 tabindex="-1" 的 ARIA tabs', async () => {
    renderRoute('/nodes')
    const dialog = await openDrawer()
    const serviceTab = within(dialog).getByRole('tab', { name: '服务状态' })
    const purityTab = within(dialog).getByRole('tab', { name: '纯净度' })
    const latencyTab = within(dialog).getByRole('tab', { name: '延迟趋势' })
    const rawTab = within(dialog).getByRole('tab', { name: '原始节点' })

    // 漫游 tabindex：只有当前激活的页签在 Tab 序列里
    expect(serviceTab.getAttribute('tabindex')).toBe('0')
    expect(purityTab.getAttribute('tabindex')).toBe('-1')
    expect(latencyTab.getAttribute('tabindex')).toBe('-1')
    expect(rawTab.getAttribute('tabindex')).toBe('-1')

    // 回环处理的候选集不包含 tabindex="-1" 的页签；在边缘回环时焦点也不会落到它们上
    const focusable = focusableIn(dialog)
    expect(focusable).toContain(serviceTab)
    expect(focusable).not.toContain(purityTab)
    expect(focusable).not.toContain(latencyTab)
    expect(focusable).not.toContain(rawTab)
    const first = focusable[0]
    const last = focusable[focusable.length - 1]
    if (!first || !last) throw new Error('抽屉内可聚焦元素不足')
    last.focus()
    expect(pressKey('Tab')).toBe(true)
    expect(document.activeElement).toBe(first)
    expect([purityTab, latencyTab, rawTab]).not.toContain(document.activeElement)
    first.focus()
    expect(pressKey('Tab', true)).toBe(true)
    expect(document.activeElement).toBe(last)
    expect([purityTab, latencyTab, rawTab]).not.toContain(document.activeElement)
  })
})

describe('节点详情抽屉：未接入登记表时仍按唯一模态处理', () => {
  it('单独渲染（没有壳层登记表）时：聚焦关闭按钮，Esc 关闭', async () => {
    // 其它测试可能直接渲染抽屉组件：没有登记表就按唯一的一层处理，键盘行为不退化。
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const onClose = vi.fn()
    render(
      <QueryClientProvider client={queryClient}>
        <NodeDetailDrawer
          node={NODE}
          latest={undefined}
          purity={undefined}
          latencyHistory={[]}
          subscriptionName="离线订阅"
          checksReady
          onClose={onClose}
          onRecheck={vi.fn()}
        />
      </QueryClientProvider>,
    )
    const dialog = await screen.findByRole('dialog', { name: '节点详情：离线节点甲' })
    await waitFor(() => expect(document.activeElement).toBe(closeButton(dialog)))
    // 只有被压住才有的 inert / aria-hidden 不存在
    expect(dialog.closest('.app-drawer')?.hasAttribute('inert')).toBe(false)
    expect(dialog.closest('.app-drawer')?.getAttribute('aria-hidden')).not.toBe('true')
    pressKey('Escape')
    expect(onClose).toHaveBeenCalledTimes(1)
  })
})
