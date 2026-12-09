/**
 * 模态层关闭后的回焦回归：首检引导「暂缓」与节点详情抽屉关闭共用一套口径（见 app/focus-target）。
 *
 * 这些用例在真实的 AppShell 上走关闭路径，断言 DOM 里真实存在的属性与焦点。回焦本身不经过
 * 定时器，所以都在关闭的这一次调用返回时同步断言，不用 waitFor 等它发生；只有「入口条迟到后的
 * 接力」本来就是有界的延后动作，那几例才等它。
 *
 * jsdom 的边界如实说明，不用它冒充浏览器：
 *  - jsdom 不实现 inert 的聚焦屏蔽，也不看 aria-hidden：被隔离的元素在这里 focus() 会成功。
 *  - jsdom 自己会拒绝聚焦 disabled、display:none（内联）与 hidden 的元素。
 *  所以「候选不可用」的用例断言的是两件事：没有去聚焦那个不可用的候选（监听它的 focus 调用），
 *  以及焦点最终落在哪里。「被隔离的元素在浏览器里真的聚焦不了」与「逐帧不落 body」只在真实
 *  Chromium 探针里验证（docs/evidence/f1f2-focus-rework-20261205）。
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { createPortal } from 'react-dom'
import type { RunEvent, RunJob } from '@ipcheck/contracts'
import {
  focusMainContent,
  isFocusTarget,
  isIsolated,
  moveFocusTo,
  restoreFocusAfterClose,
} from './focus-target'
import { ModalLayersProvider, useModalLayer, useOpenModalCount } from './modal-layers'
import { AppProviders } from './providers'
import { GuideHost, useGuideHost } from '../components/guide-host'
import { readGuideState, requestGuideOpen } from '../lib/guide'
import {
  clearGuideState,
  installBridge,
  makeNode,
  m2Meta,
  m4Meta,
  renderRoute,
  resetHarness,
  TEST_SUBSCRIPTION,
} from '../test/harness'
import { json, mockApi } from '../test/api-mock'
import type { MockRoute } from '../test/api-mock'

const NODE = makeNode({
  id: 'node-focus',
  name: '离线节点甲',
  host: 'node.example.invalid',
  port: 8443,
})

/** 概览与节点页需要的最小合成引擎：一个节点、一条订阅，检查记录数由 meta 决定。 */
function apiRoutes(): MockRoute[] {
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

/** 壳层直接持有的三块背景：关闭之后既没有 inert，也没有 aria-hidden。 */
function expectBackgroundInteractive() {
  for (const selector of ['.app-skip-link', '.app-titlebar', '.app-body']) {
    const region = document.querySelector(selector)
    expect(region, selector).not.toBeNull()
    expect(region?.hasAttribute('inert'), `${selector} inert`).toBe(false)
    expect(region?.getAttribute('aria-hidden'), `${selector} aria-hidden`).not.toBe('true')
  }
}

function expectBackgroundIsolated() {
  for (const selector of ['.app-skip-link', '.app-titlebar', '.app-body']) {
    const region = document.querySelector(selector)
    expect(region?.hasAttribute('inert'), `${selector} inert`).toBe(true)
    expect(region?.getAttribute('aria-hidden'), `${selector} aria-hidden`).toBe('true')
  }
}

function mainContent(): HTMLElement {
  const main = document.getElementById('main-content')
  expect(main).not.toBeNull()
  return main as HTMLElement
}

function guide(): HTMLElement {
  return screen.getByTestId('first-run-guide')
}

/** 引导被更高的层压住时自身带 aria-hidden，按可见性过滤的角色查询找不到它，所以显式包含隐藏元素。 */
function deferButton(): HTMLButtonElement {
  return within(guide()).getByRole('button', { name: /暂缓/, hidden: true }) as HTMLButtonElement
}

/** 首次启动：引导自动打开，等它的「暂缓」可点。 */
async function openFirstLaunchGuide(
  path: string,
  options: { meta?: Parameters<typeof mockApi>[1]; routes?: MockRoute[] } = {},
) {
  clearGuideState()
  mockApi(options.routes ?? apiRoutes(), options.meta ?? m2Meta())
  renderRoute(path)
  await screen.findByTestId('first-run-guide')
  await waitFor(() => expect(deferButton().disabled).toBe(false))
}

async function openDrawer(): Promise<HTMLElement> {
  const opener = (await screen.findAllByRole('button', { name: '详情 ›' }))[0] as HTMLElement
  fireEvent.click(opener)
  const dialog = await screen.findByRole('dialog', { name: '节点详情：离线节点甲' })
  await waitFor(() => expect(document.activeElement).toBe(closeButton(dialog)))
  return opener
}

function drawer(): HTMLElement {
  return screen.getByTestId('node-detail-drawer')
}

function closeButton(dialog: HTMLElement = drawer()): HTMLButtonElement {
  return within(dialog).getByRole('button', { name: '关闭节点详情', hidden: true })
}

/** 背景里的「详情」按钮：背景被 aria-hidden 隐藏，按可见性过滤的查询找不到它。 */
function detailOpener(): HTMLElement {
  return screen.getAllByRole('button', { name: '详情 ›', hidden: true })[0] as HTMLElement
}

/** 在当前焦点元素上派发一次按键。 */
function pressKey(key: string) {
  document.activeElement?.dispatchEvent(new KeyboardEvent('keydown', { key, bubbles: true }))
}

beforeEach(() => {
  resetHarness()
  installBridge()
})

describe('回焦口径：isIsolated / isFocusTarget / moveFocusTo / focusMainContent', () => {
  // 手搭的 DOM 不归 Testing Library 的 cleanup 管：每个用例各自一个宿主，用完移除，
  // 不让上一例的 #main-content 或候选按钮漏进下一例。
  let host: HTMLElement
  beforeEach(() => {
    host = document.createElement('div')
    document.body.appendChild(host)
  })
  afterEach(() => {
    host.remove()
  })

  function mountButton(): HTMLButtonElement {
    const button = document.createElement('button')
    button.type = 'button'
    button.textContent = '候选'
    host.appendChild(button)
    return button
  }

  it('isIsolated：自身或祖先带 inert / aria-hidden="true" / hidden 都算被隔离', () => {
    host.innerHTML =
      '<button id="plain"></button>' +
      '<button id="self-inert" inert></button>' +
      '<div id="aria-parent" aria-hidden="true"><button id="in-aria"></button></div>' +
      '<div id="hidden-parent" hidden><button id="in-hidden"></button></div>' +
      '<div aria-hidden="false"><button id="not-hidden"></button></div>'
    const byId = (id: string) => host.querySelector('#' + id) as HTMLElement
    expect(isIsolated(byId('plain'))).toBe(false)
    expect(isIsolated(byId('not-hidden'))).toBe(false)
    expect(isIsolated(byId('self-inert'))).toBe(true)
    expect(isIsolated(byId('in-aria'))).toBe(true)
    expect(isIsolated(byId('in-hidden'))).toBe(true)
  })

  const UNUSABLE: Array<[string, (button: HTMLButtonElement) => void]> = [
    ['已从文档移除', (button) => button.remove()],
    ['自身 disabled', (button) => {
      button.disabled = true
    }],
    ['位于 disabled 的 fieldset 里', (button) => {
      const fieldset = document.createElement('fieldset')
      fieldset.disabled = true
      host.appendChild(fieldset)
      fieldset.appendChild(button)
    }],
    ['自身 aria-hidden', (button) => button.setAttribute('aria-hidden', 'true')],
    ['祖先 aria-hidden', (button) => {
      const wrapper = document.createElement('div')
      wrapper.setAttribute('aria-hidden', 'true')
      host.appendChild(wrapper)
      wrapper.appendChild(button)
    }],
    ['自身 inert', (button) => button.setAttribute('inert', '')],
    ['祖先 inert', (button) => {
      const wrapper = document.createElement('div')
      wrapper.setAttribute('inert', '')
      host.appendChild(wrapper)
      wrapper.appendChild(button)
    }],
    ['自身 hidden', (button) => button.setAttribute('hidden', '')],
    ['祖先 hidden', (button) => {
      const wrapper = document.createElement('div')
      wrapper.setAttribute('hidden', '')
      host.appendChild(wrapper)
      wrapper.appendChild(button)
    }],
    ['自身 display:none', (button) => {
      button.style.display = 'none'
    }],
    ['祖先 display:none', (button) => {
      const wrapper = document.createElement('div')
      wrapper.style.display = 'none'
      host.appendChild(wrapper)
      wrapper.appendChild(button)
    }],
  ]

  it.each(UNUSABLE)('isFocusTarget：%s → 不是回焦目标', (_name, apply) => {
    const button = mountButton()
    apply(button)
    expect(isFocusTarget(button)).toBe(false)
  })

  it('isFocusTarget：仍在文档里、可操作的按钮是回焦目标；body 与非元素不是', () => {
    expect(isFocusTarget(mountButton())).toBe(true)
    expect(isFocusTarget(document.body)).toBe(true) // 判定只看「能不能聚焦」；body 由调用方单独排除
    expect(isFocusTarget(null)).toBe(false)
    // 类型上不收非元素；这里故意绕过类型，确认运行时的守卫也拦得住
    expect(isFocusTarget(document.createTextNode('文本') as unknown as Element)).toBe(false)
  })

  it('moveFocusTo：以聚焦后的 activeElement 为准，不能聚焦的元素返回 false', () => {
    const button = mountButton()
    expect(moveFocusTo(button)).toBe(true)
    const plain = document.createElement('div')
    host.appendChild(plain)
    expect(moveFocusTo(plain)).toBe(false)
    expect(document.activeElement).toBe(button)
    plain.tabIndex = -1
    expect(moveFocusTo(plain)).toBe(true)
  })

  describe('主内容与 restoreFocusAfterClose（手搭的最小 DOM）', () => {
    let background: HTMLElement
    let preferred: HTMLButtonElement
    beforeEach(() => {
      background = document.createElement('main')
      background.id = 'main-content'
      background.innerHTML = '<button>优先目标</button><button>其它控件</button>'
      host.appendChild(background)
      preferred = background.children[0] as HTMLButtonElement
    })

    it('focusMainContent：让主内容可被程序聚焦后聚焦', () => {
      expect(focusMainContent()).toBe(true)
      expect(background.getAttribute('tabindex')).toBe('-1')
      expect(document.activeElement).toBe(background)
    })

    it('focusMainContent：主内容不存在时不做任何事', () => {
      background.remove()
      expect(focusMainContent()).toBe(false)
      expect(document.activeElement).not.toBe(background)
    })

    it('焦点已经在仍可操作的元素上：保持不动，不抢', () => {
      const other = background.children[1] as HTMLButtonElement
      other.focus()
      const preferredSpy = vi.spyOn(preferred, 'focus')
      expect(restoreFocusAfterClose(preferred)).toBe('kept')
      expect(document.activeElement).toBe(other)
      expect(preferredSpy).not.toHaveBeenCalled()
    })

    it('焦点在 body、优先目标可操作：送到优先目标', () => {
      expect(document.activeElement).toBe(document.body)
      expect(restoreFocusAfterClose(preferred)).toBe('preferred')
      expect(document.activeElement).toBe(preferred)
    })

    it('优先目标不可用：不聚焦它，退到主内容', () => {
      preferred.disabled = true
      const preferredSpy = vi.spyOn(preferred, 'focus')
      expect(restoreFocusAfterClose(preferred)).toBe('main')
      expect(document.activeElement).toBe(background)
      expect(preferredSpy).not.toHaveBeenCalled()
    })

    it('优先目标仍连在文档里，但落在了被隔离的子树中：不聚焦它，退到主内容', () => {
      const inert = document.createElement('div')
      inert.setAttribute('inert', '')
      host.appendChild(inert)
      inert.appendChild(preferred)
      const preferredSpy = vi.spyOn(preferred, 'focus')
      expect(restoreFocusAfterClose(preferred)).toBe('main')
      expect(document.activeElement).toBe(background)
      expect(preferredSpy).not.toHaveBeenCalled()
    })

    it('优先目标通过了筛选、focus() 却没有生效：以聚焦后的 activeElement 为准，退到主内容', () => {
      // 一个不能聚焦的元素（没有 tabindex 的普通容器）能通过「元素属性」层面的筛选；
      // 这里验证的是聚焦之后那一步核对。
      const notFocusable = document.createElement('div')
      host.appendChild(notFocusable)
      expect(isFocusTarget(notFocusable)).toBe(true)
      expect(restoreFocusAfterClose(notFocusable)).toBe('main')
      expect(document.activeElement).toBe(background)
    })

    it('背景仍被隔离、上面还有对话框：不进背景，落空的焦点交给那个对话框', () => {
      background.setAttribute('inert', '')
      background.setAttribute('aria-hidden', 'true')
      const upper = document.createElement('section')
      upper.setAttribute('role', 'dialog')
      upper.innerHTML = '<button>上层按钮</button>'
      host.appendChild(upper)
      const preferredSpy = vi.spyOn(preferred, 'focus')
      const mainSpy = vi.spyOn(background, 'focus')
      expect(restoreFocusAfterClose(preferred)).toBe('covered-dialog')
      expect(document.activeElement).toBe(upper)
      expect(upper.getAttribute('tabindex')).toBe('-1')
      expect(preferredSpy).not.toHaveBeenCalled()
      expect(mainSpy).not.toHaveBeenCalled()
    })

    it('背景仍被隔离、焦点已在上层对话框里：保持不动', () => {
      background.setAttribute('aria-hidden', 'true')
      const upper = document.createElement('section')
      upper.setAttribute('role', 'dialog')
      upper.innerHTML = '<button>上层按钮</button>'
      host.appendChild(upper)
      const upperButton = upper.querySelector('button') as HTMLButtonElement
      upperButton.focus()
      expect(restoreFocusAfterClose(preferred)).toBe('kept')
      expect(document.activeElement).toBe(upperButton)
    })

    it('被压住的对话框（自身 inert）不接焦点', () => {
      background.setAttribute('inert', '')
      const covered = document.createElement('section')
      covered.setAttribute('role', 'dialog')
      covered.setAttribute('inert', '')
      covered.innerHTML = '<button>被压住的按钮</button>'
      host.appendChild(covered)
      expect(restoreFocusAfterClose(preferred)).toBe('covered')
      expect(document.activeElement).toBe(document.body)
    })

    it('背景被隔离、没有任何上层对话框、焦点落空：不动，等隔离解除', () => {
      background.setAttribute('inert', '')
      const preferredSpy = vi.spyOn(preferred, 'focus')
      expect(restoreFocusAfterClose(preferred)).toBe('covered')
      expect(document.activeElement).toBe(document.body)
      expect(preferredSpy).not.toHaveBeenCalled()
    })

    it('没有任何安全落点：返回 nowhere', () => {
      background.remove()
      expect(restoreFocusAfterClose(null)).toBe('nowhere')
      expect(document.activeElement).toBe(document.body)
    })
  })
})

describe('F1 暂缓后的回焦（真实壳层）', () => {
  it('正常入口：暂缓的这一次调用返回时，引导已卸载、背景已恢复、焦点已在「开始首检」上', async () => {
    await openFirstLaunchGuide('/overview')
    await screen.findByTestId('first-run-entry-bar')

    fireEvent.click(deferButton())

    expect(screen.queryByTestId('first-run-guide')).toBeNull()
    expectBackgroundInteractive()
    const entry = screen.getByTestId('first-run-entry-start')
    expect(document.activeElement).toBe(entry)
    expect(document.activeElement).not.toBe(document.body)
  })

  it('从别的页面暂缓：关闭的这一次调用返回时焦点已在安全落点上，入口条出现后接到入口', async () => {
    await openFirstLaunchGuide('/nodes')

    fireEvent.click(deferButton())

    // 路由切换是 React Router 的 transition，入口条随它提交：关闭的此刻焦点先在主内容上
    expect(screen.queryByTestId('first-run-guide')).toBeNull()
    expect(document.activeElement).toBe(mainContent())
    expect(document.activeElement).not.toBe(document.body)
    await waitFor(() => expect(document.activeElement).toBe(screen.getByTestId('first-run-entry-start')))
  })

  const ENTRY_UNUSABLE: Array<[string, (entry: HTMLElement, bar: HTMLElement) => void]> = [
    ['入口自身 aria-hidden', (entry) => entry.setAttribute('aria-hidden', 'true')],
    ['入口条 aria-hidden', (_entry, bar) => bar.setAttribute('aria-hidden', 'true')],
    ['入口条 inert', (_entry, bar) => bar.setAttribute('inert', '')],
    ['入口条 hidden', (_entry, bar) => bar.setAttribute('hidden', '')],
    ['入口 disabled', (entry) => {
      ;(entry as HTMLButtonElement).disabled = true
    }],
    ['入口条 display:none', (_entry, bar) => {
      bar.style.display = 'none'
    }],
    ['入口条被移除', (_entry, bar) => bar.remove()],
  ]

  it.each(ENTRY_UNUSABLE)('入口不可用（%s）：不聚焦它，焦点退到主内容', async (_name, apply) => {
    await openFirstLaunchGuide('/overview')
    // 先暂缓一次，让入口条自然出现；再从键盘聚焦入口重新打开，使入口成为引导「打开前的焦点」
    fireEvent.click(deferButton())
    const entry = await screen.findByTestId('first-run-entry-start')
    entry.focus()
    fireEvent.click(entry)
    await screen.findByTestId('first-run-guide')
    await waitFor(() => expect(deferButton().disabled).toBe(false))
    const entryFocus = vi.spyOn(entry, 'focus')
    apply(entry, screen.getByTestId('first-run-entry-bar'))

    fireEvent.click(deferButton())

    expect(screen.queryByTestId('first-run-guide')).toBeNull()
    expectBackgroundInteractive()
    expect(document.activeElement).toBe(mainContent())
    expect(document.activeElement).not.toBe(document.body)
    expect(entryFocus).not.toHaveBeenCalled()
  })

  it('入口条比关闭晚到（引擎计数未就绪）：焦点先退到主内容，入口条出现后接过去', async () => {
    let releaseCounts: () => void = () => undefined
    const countsGate = new Promise<void>((resolve) => {
      releaseCounts = resolve
    })
    await openFirstLaunchGuide('/overview', { meta: () => countsGate.then(() => json(m2Meta())) })
    expect(screen.queryByTestId('first-run-entry-bar')).toBeNull()

    fireEvent.click(deferButton())
    expect(screen.queryByTestId('first-run-guide')).toBeNull()
    expect(document.activeElement).toBe(mainContent())
    expect(document.activeElement).not.toBe(document.body)

    await act(async () => {
      releaseCounts()
      await countsGate
    })
    const entry = await screen.findByTestId('first-run-entry-start')
    await waitFor(() => expect(document.activeElement).toBe(entry))
  })

  it('入口条迟到且不可用（aria-hidden）：接力回焦不聚焦它，焦点留在主内容', async () => {
    let releaseCounts: () => void = () => undefined
    const countsGate = new Promise<void>((resolve) => {
      releaseCounts = resolve
    })
    await openFirstLaunchGuide('/overview', { meta: () => countsGate.then(() => json(m2Meta())) })
    // 入口条一插入文档就把它标成对辅助技术隐藏：MutationObserver 回调是微任务，先于接力的定时器执行，
    // 所以接力看到的入口条一定是「已隐藏」的。
    let entryFocus: ReturnType<typeof vi.spyOn> | null = null
    const observer = new MutationObserver(() => {
      const entry = document.querySelector<HTMLElement>('[data-testid="first-run-entry-start"]')
      if (entry && !entry.hasAttribute('aria-hidden')) {
        entry.setAttribute('aria-hidden', 'true')
        entryFocus = vi.spyOn(entry, 'focus')
      }
    })
    observer.observe(document.body, { childList: true, subtree: true })

    fireEvent.click(deferButton())
    expect(document.activeElement).toBe(mainContent())
    await act(async () => {
      releaseCounts()
      await countsGate
    })
    const entry = await screen.findByTestId('first-run-entry-start')
    observer.disconnect()
    expect(entry.getAttribute('aria-hidden')).toBe('true')
    // 走完接力回焦的整个有界窗口：焦点仍在主内容上，入口条一次都没有被聚焦
    await new Promise((resolve) => setTimeout(resolve, 400))
    expect(document.activeElement).toBe(mainContent())
    expect(entryFocus).not.toBeNull()
    expect(entryFocus).not.toHaveBeenCalled()
  })

  it('入口条迟到，但用户已经把焦点移走：不抢', async () => {
    let releaseCounts: () => void = () => undefined
    const countsGate = new Promise<void>((resolve) => {
      releaseCounts = resolve
    })
    await openFirstLaunchGuide('/overview', { meta: () => countsGate.then(() => json(m2Meta())) })

    fireEvent.click(deferButton())
    expect(document.activeElement).toBe(mainContent())
    // 用户继续用键盘：焦点离开主内容（放在不随数据到达而重渲染的侧栏导航上）
    const navLink = document.querySelector<HTMLElement>('a[href="/nodes"]')
    expect(navLink).not.toBeNull()
    navLink?.focus()
    expect(document.activeElement).toBe(navLink)
    await act(async () => {
      releaseCounts()
      await countsGate
    })
    await screen.findByTestId('first-run-entry-bar')
    // 走完接力回焦的整个有界窗口：焦点仍在用户放的位置
    await new Promise((resolve) => setTimeout(resolve, 400))
    expect(document.activeElement).toBe(navLink)
  })

  it('入口条迟到，用户点击了非可聚焦元素使焦点从主内容变回 body：不抢（pointer-handoff 反例）', async () => {
    // 复现 Codex REPORT SHA 2f92724619…：
    // 暂缓后焦点在 MAIN（程序设置），meta 被扣留，入口条未出现；
    // 用户随后点击标题等非可聚焦元素，焦点从 MAIN 变回 body；
    // 释放 meta 后入口出现，接力不应把焦点送到入口。
    let releaseCounts: () => void = () => undefined
    const countsGate = new Promise<void>((resolve) => {
      releaseCounts = resolve
    })
    await openFirstLaunchGuide('/overview', { meta: () => countsGate.then(() => json(m2Meta())) })

    fireEvent.click(deferButton())
    // 程序回焦到主内容
    expect(document.activeElement).toBe(mainContent())

    // 用户点击非可聚焦元素（如页面标题）：jsdom 里直接 blur 主内容，焦点退到 body
    // （真实 Chrome 里点击非可聚焦元素同样会让焦点变为 body）
    mainContent().blur()
    expect(document.activeElement).toBe(document.body)

    // 程序此时不在主内容上——释放 meta 后入口出现，接力不应抢焦
    const entryFocus = vi.fn()
    await act(async () => {
      releaseCounts()
      await countsGate
    })
    const entry = await screen.findByTestId('first-run-entry-start')
    // 在入口条已出现后监听它的 focus
    entry.addEventListener('focus', entryFocus)
    // 走完接力回焦的整个有界窗口
    await new Promise((resolve) => setTimeout(resolve, 400))
    entry.removeEventListener('focus', entryFocus)

    // 焦点不应被抢到入口（仍在 body 上——用户操作的结果）
    expect(entryFocus).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(document.body)
  })

  it('入口条迟到，焦点始终在主内容上（用户未操作）：入口出现后正常接力（正向回归）', async () => {
    // 保证修复后正向场景不受影响：焦点从未离开 #main-content，接力正常发生。
    let releaseCounts: () => void = () => undefined
    const countsGate = new Promise<void>((resolve) => {
      releaseCounts = resolve
    })
    await openFirstLaunchGuide('/overview', { meta: () => countsGate.then(() => json(m2Meta())) })
    expect(screen.queryByTestId('first-run-entry-bar')).toBeNull()

    fireEvent.click(deferButton())
    expect(document.activeElement).toBe(mainContent())
    // 不做任何额外操作——焦点保持在主内容

    await act(async () => {
      releaseCounts()
      await countsGate
    })
    const entry = await screen.findByTestId('first-run-entry-start')
    await waitFor(() => expect(document.activeElement).toBe(entry))
  })

  it('入口条迟到，用户滚轮滚动：不抢焦（wheel scroll 反例）', async () => {
    // 复现 Codex wheel 反例：用户滚动后，迟到入口不应抢焦或重置视口。
    let releaseCounts: () => void = () => undefined
    const countsGate = new Promise<void>((resolve) => {
      releaseCounts = resolve
    })
    await openFirstLaunchGuide('/overview', { meta: () => countsGate.then(() => json(m2Meta())) })

    fireEvent.click(deferButton())
    expect(document.activeElement).toBe(mainContent())

    // 用户滚轮滚动：触发 wheel 事件（jsdom 不实现真实滚动，但事件监听器会触发）
    const wheelEvent = new WheelEvent('wheel', { deltaY: 100, bubbles: true, cancelable: true })
    mainContent().dispatchEvent(wheelEvent)
    // 焦点仍在主内容上（用户滚动不改变焦点）
    expect(document.activeElement).toBe(mainContent())

    // 监听入口的 focus 事件
    const entryFocus = vi.fn()
    await act(async () => {
      releaseCounts()
      await countsGate
    })
    const entry = await screen.findByTestId('first-run-entry-start')
    entry.addEventListener('focus', entryFocus)
    await new Promise((resolve) => setTimeout(resolve, 400))
    entry.removeEventListener('focus', entryFocus)

    // 焦点不应被抢到入口（用户滚动后不抢）
    expect(entryFocus).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(mainContent())
  })

  it('入口条迟到，用户点击 MAIN 内元素（焦点仍在 MAIN）：不抢（mousedown on MAIN 反例）', async () => {
    // 复现 Codex 反例：用户点击 MAIN 内非可聚焦元素，焦点保持在 MAIN，不应抢焦。
    let releaseCounts: () => void = () => undefined
    const countsGate = new Promise<void>((resolve) => {
      releaseCounts = resolve
    })
    await openFirstLaunchGuide('/overview', { meta: () => countsGate.then(() => json(m2Meta())) })

    fireEvent.click(deferButton())
    expect(document.activeElement).toBe(mainContent())

    // 用户在 MAIN 内触发 mousedown（点击非可聚焦元素，焦点保持在 MAIN）
    const mousedownEvent = new MouseEvent('mousedown', { bubbles: true, cancelable: true })
    mainContent().dispatchEvent(mousedownEvent)
    // 焦点仍在主内容上
    expect(document.activeElement).toBe(mainContent())

    const entryFocus = vi.fn()
    await act(async () => {
      releaseCounts()
      await countsGate
    })
    const entry = await screen.findByTestId('first-run-entry-start')
    entry.addEventListener('focus', entryFocus)
    await new Promise((resolve) => setTimeout(resolve, 400))
    entry.removeEventListener('focus', entryFocus)

    // 焦点不应被抢到入口（用户点击后不抢）
    expect(entryFocus).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(mainContent())
  })

  it('入口条迟到，用户按键：不抢（keyboard 反例）', async () => {
    // 用户按任意键后，迟到入口不应抢焦。
    let releaseCounts: () => void = () => undefined
    const countsGate = new Promise<void>((resolve) => {
      releaseCounts = resolve
    })
    await openFirstLaunchGuide('/overview', { meta: () => countsGate.then(() => json(m2Meta())) })

    fireEvent.click(deferButton())
    expect(document.activeElement).toBe(mainContent())

    // 用户按键
    const keydownEvent = new KeyboardEvent('keydown', { key: 'ArrowDown', bubbles: true, cancelable: true })
    document.dispatchEvent(keydownEvent)
    // 焦点仍在主内容上
    expect(document.activeElement).toBe(mainContent())

    const entryFocus = vi.fn()
    await act(async () => {
      releaseCounts()
      await countsGate
    })
    const entry = await screen.findByTestId('first-run-entry-start')
    entry.addEventListener('focus', entryFocus)
    await new Promise((resolve) => setTimeout(resolve, 400))
    entry.removeEventListener('focus', entryFocus)

    // 焦点不应被抢到入口（用户按键后不抢）
    expect(entryFocus).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(mainContent())
  })
})

/** 测试专用的最外壳层：背景隔离与真实壳层同一条规则（引导打开或有登记层时整体 inert）。 */
function MiniShell({ upperOpen }: { upperOpen: boolean }) {
  const guide = useGuideHost()
  const layers = useOpenModalCount()
  const background = guide.open || layers > 0 ? { inert: true, 'aria-hidden': true } : {}
  return (
    <>
      <main id="main-content" {...background}>
        <button type="button" data-testid="first-run-entry-start">
          开始首检
        </button>
      </main>
      <GuideHost open={guide.open} onFinish={guide.finish} onDefer={guide.defer} />
      {upperOpen && <UpperLayer />}
    </>
  )
}

/** 叠在引导上面的另一层：登记进同一个模态层登记表，但自己不接管焦点。 */
function UpperLayer() {
  const layer = useModalLayer(true)
  return createPortal(
    <div data-testid="upper-layer" {...(layer.covered ? { inert: true, 'aria-hidden': true } : {})}>
      <section role="dialog" aria-label="上层模态" aria-modal="true" data-testid="upper-dialog">
        <button type="button">上层按钮</button>
      </section>
    </div>,
    document.body,
  )
}

function renderMiniShell(upperOpen: boolean) {
  return render(
    <AppProviders>
      <MemoryRouter initialEntries={['/overview']}>
        <ModalLayersProvider>
          <MiniShell upperOpen={upperOpen} />
        </ModalLayersProvider>
      </MemoryRouter>
    </AppProviders>,
  )
}

describe('F1 暂缓时上面还有别的模态层（真实登记表；该状态没有自然的用户路径，受控构造）', () => {
  it('不把焦点送进仍被隔离的背景：落空的焦点交给仍在的上层；上层离开后背景侧的回焦才执行', async () => {
    clearGuideState()
    mockApi(apiRoutes(), m2Meta())
    const view = renderMiniShell(false)
    await screen.findByTestId('first-run-guide')
    await waitFor(() => expect(deferButton().disabled).toBe(false))
    // 引导上面再叠一层（真实界面里引导被压住后自身 inert、按钮点不到；这里直接触发它的暂缓入口）
    view.rerender(
      <AppProviders>
        <MemoryRouter initialEntries={['/overview']}>
          <ModalLayersProvider>
            <MiniShell upperOpen />
          </ModalLayersProvider>
        </MemoryRouter>
      </AppProviders>,
    )
    expect(screen.getByTestId('first-run-guide').hasAttribute('inert')).toBe(true)
    const entry = screen.getByTestId('first-run-entry-start')
    const entryFocus = vi.spyOn(entry, 'focus')
    const mainFocus = vi.spyOn(mainContent(), 'focus')

    fireEvent.click(deferButton())

    // 引导已关闭，上层仍在：背景仍被隔离，焦点没有进背景，也不在 body
    expect(screen.queryByTestId('first-run-guide')).toBeNull()
    expect(screen.getByTestId('upper-layer')).toBeTruthy()
    expect(mainContent().hasAttribute('inert')).toBe(true)
    expect(mainContent().getAttribute('aria-hidden')).toBe('true')
    expect(document.activeElement).toBe(screen.getByTestId('upper-dialog'))
    expect(entryFocus).not.toHaveBeenCalled()
    expect(mainFocus).not.toHaveBeenCalled()

    // 上层也离开：背景恢复，暂缓时挂起的回焦这时才执行
    view.rerender(
      <AppProviders>
        <MemoryRouter initialEntries={['/overview']}>
          <ModalLayersProvider>
            <MiniShell upperOpen={false} />
          </ModalLayersProvider>
        </MemoryRouter>
      </AppProviders>,
    )
    expect(screen.queryByTestId('upper-layer')).toBeNull()
    expect(mainContent().hasAttribute('inert')).toBe(false)
    expect(mainContent().getAttribute('aria-hidden')).not.toBe('true')
    expect(document.activeElement).toBe(entry)
    expect(document.activeElement).not.toBe(document.body)
  })
})

describe('F2 关闭抽屉后的回焦（真实壳层）', () => {
  function renderNodesPage() {
    mockApi(apiRoutes(), m4Meta())
    renderRoute('/nodes')
  }

  function rowOf(element: HTMLElement): HTMLElement {
    return element.closest('tr') ?? (element.parentElement as HTMLElement)
  }

  const OPENER_UNUSABLE: Array<[string, (opener: HTMLElement, row: HTMLElement) => void]> = [
    ['disabled', (opener) => {
      ;(opener as HTMLButtonElement).disabled = true
    }],
    ['display:none', (opener) => {
      opener.style.display = 'none'
    }],
    ['所在行 aria-hidden', (_opener, row) => row.setAttribute('aria-hidden', 'true')],
    ['所在行 inert', (_opener, row) => row.setAttribute('inert', '')],
    ['所在行 hidden', (_opener, row) => row.setAttribute('hidden', '')],
    ['被移除', (opener) => opener.remove()],
  ]

  it.each(OPENER_UNUSABLE)('触发器不可用（%s）：不聚焦它，Esc 关闭的这一次调用里焦点落到主内容', async (_name, apply) => {
    renderNodesPage()
    const opener = await openDrawer()
    const openerFocus = vi.spyOn(opener, 'focus')
    apply(opener, rowOf(opener))

    act(() => {
      pressKey('Escape')
    })

    expect(screen.queryByTestId('node-detail-drawer')).toBeNull()
    expectBackgroundInteractive()
    expect(document.activeElement).toBe(mainContent())
    expect(document.activeElement).not.toBe(document.body)
    expect(openerFocus).not.toHaveBeenCalled()
  })

  it('触发器可用时照常回到触发器（回归保护）', async () => {
    renderNodesPage()
    const opener = await openDrawer()

    act(() => {
      pressKey('Escape')
    })

    expect(document.activeElement).toBe(opener)
    expectBackgroundInteractive()
  })

  it('抽屉在首检下面关闭、焦点原本落空：不进背景，交给仍在的首检对话框', async () => {
    renderNodesPage()
    await openDrawer()
    act(() => {
      requestGuideOpen()
    })
    await screen.findByTestId('first-run-guide')
    // 受控：让焦点落空（真实界面里焦点停在首检里，见 F2.2b）
    act(() => {
      ;(document.activeElement as HTMLElement | null)?.blur()
    })
    expect(document.activeElement).toBe(document.body)
    const openerFocus = vi.spyOn(detailOpener(), 'focus')
    const mainFocus = vi.spyOn(mainContent(), 'focus')

    fireEvent.click(closeButton())

    expect(screen.queryByTestId('node-detail-drawer')).toBeNull()
    expect(screen.getByTestId('first-run-guide')).toBeTruthy()
    expectBackgroundIsolated()
    expect(document.activeElement).not.toBe(document.body)
    expect(screen.getByTestId('first-run-guide').contains(document.activeElement)).toBe(true)
    expect(openerFocus).not.toHaveBeenCalled()
    expect(mainFocus).not.toHaveBeenCalled()
  })
})

/** 首检完成流程需要的合成检查：创建后立刻由事件流回报 done，一个节点正常。 */
const QUEUED_JOB: RunJob = {
  id: 'focus-fixture-run',
  status: 'queued',
  createdAt: '2026-12-05T00:00:00Z',
  startedAt: '2026-12-05T00:00:00Z',
  total: 1,
  completed: 0,
  results: [],
  speedTest: false,
}
const DONE_JOB: RunJob = {
  ...QUEUED_JOB,
  status: 'done',
  finishedAt: '2026-12-05T00:00:01Z',
  completed: 1,
  results: [{ nodeId: NODE.id, nodeName: NODE.name, protocol: 'ss', status: 'ok', durationMs: 1 }],
}
const FINISHED_EVENT: RunEvent = { id: 1, type: 'finished', job: DONE_JOB }

function sseBody(event: RunEvent): Response {
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(
        new TextEncoder().encode(`id: ${event.id}\nevent: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`),
      )
      controller.close()
    },
  })
  return new Response(stream, { status: 200, headers: { 'Content-Type': 'text/event-stream' } })
}

/** 带检查接口的合成引擎：合成节点已存在，所以引导走「下一步 → 开始体检 → 进入系统」。 */
function finishRoutes(): MockRoute[] {
  return [
    ...apiRoutes(),
    { method: 'POST', path: '/api/v1/runs', respond: () => json(QUEUED_JOB, 201) },
    { method: 'GET', path: /^\/api\/v1\/runs\/[^/]+\/events$/, respond: () => sseBody(FINISHED_EVENT) },
    { method: 'GET', path: /^\/api\/v1\/runs\/[^/]+$/, respond: () => json(DONE_JOB) },
  ]
}

function guideButton(name: RegExp): HTMLButtonElement {
  return within(guide()).getByRole('button', { name, hidden: true }) as HTMLButtonElement
}

/**
 * 真实的鼠标点击与键盘确认都会先让按钮获得焦点，再触发点击；Testing Library 的 fireEvent.click
 * 只派发 click、不移动焦点。这里先把焦点放到按钮上，与真实操作一致——否则「原本有焦点的按钮
 * 被卸载」在 jsdom 里根本不会发生，换屏丢焦也就复现不出来。
 */
function activate(name: RegExp) {
  const button = guideButton(name)
  button.focus()
  expect(document.activeElement).toBe(button)
  fireEvent.click(button)
}

/** 等一次宏任务：范围确认屏在节点目录刷新之后才出现，不是点击的同步结果。 */
async function settleScreen() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0))
  })
}

/** 「下一步」→ 等范围确认屏出现。 */
async function goToScopeConfirm() {
  activate(/下一步/)
  await screen.findByTestId('guide-scope-confirm')
  await settleScreen()
}

/** 范围确认屏 →「开始体检」→ 等结果页与「进入系统」出现。 */
async function goToResult() {
  activate(/开始体检/)
  await screen.findByTestId('guide-result')
  await waitFor(() => expect(guideButton(/进入系统/)).toBeTruthy())
  await settleScreen()
}

describe('首检步骤换屏与完成出口的回焦（真实壳层，合成检查事件链）', () => {
  it('换屏：「下一步」切到范围确认屏后，焦点落在本屏的说明标题上，不停在 body', async () => {
    await openFirstLaunchGuide('/overview')
    await screen.findByTestId('guide-existing-nodes')

    await goToScopeConfirm()

    const scopeTitle = within(screen.getByTestId('guide-scope-confirm')).getByText('即将开始检查')
    expect(document.activeElement).toBe(scopeTitle)
    expect(document.activeElement).not.toBe(document.body)
  })

  it('换屏：焦点在范围确认屏的说明标题上时，Shift+Tab 被引导接住并回到本屏最后一个可操作控件', async () => {
    await openFirstLaunchGuide('/overview')
    await screen.findByTestId('guide-existing-nodes')
    await goToScopeConfirm()
    expect(document.activeElement).toBe(screen.getByText('即将开始检查'))

    // 在当前焦点元素上派发 Shift+Tab：引导的回环处理应接住它（preventDefault），并把焦点送到最后一个控件
    const event = new KeyboardEvent('keydown', { key: 'Tab', shiftKey: true, bubbles: true, cancelable: true })
    document.activeElement?.dispatchEvent(event)
    expect(event.defaultPrevented).toBe(true)
    expect(document.activeElement).toBe(guideButton(/开始体检/))
  })

  it('换屏：范围确认屏「返回」导入屏后，焦点回到引导的步骤标题', async () => {
    await openFirstLaunchGuide('/overview')
    await screen.findByTestId('guide-existing-nodes')
    await goToScopeConfirm()

    activate(/^返回$/)
    expect(screen.queryByTestId('guide-scope-confirm')).toBeNull()
    expect(document.activeElement).toBe(screen.getByRole('heading', { name: '开始前导入节点' }))
    expect(document.activeElement).not.toBe(document.body)
  })

  it('换屏：「开始体检」进入检查步骤后，焦点在检查步骤的标题上', async () => {
    await openFirstLaunchGuide('/overview', { routes: finishRoutes() })
    await screen.findByTestId('guide-existing-nodes')
    await goToScopeConfirm()

    activate(/开始体检/)
    await screen.findByTestId('guide-check')

    expect(guide().contains(document.activeElement)).toBe(true)
    expect(document.activeElement?.tagName).toBe('H2')
    expect(document.activeElement).not.toBe(document.body)
  })

  it.each(['从概览开始', '从节点页开始'])('完成出口（%s）：「进入系统」后状态与路由不变，焦点落到主内容', async (label) => {
    const start = label === '从概览开始' ? '/overview' : '/nodes'
    await openFirstLaunchGuide(start, { routes: finishRoutes() })
    await screen.findByTestId('guide-existing-nodes')
    await goToScopeConfirm()
    await goToResult()
    expect(readGuideState()).toBe('unfinished')

    activate(/进入系统/)

    expect(screen.queryByTestId('first-run-guide')).toBeNull()
    expect(readGuideState()).toBe('completed')
    expectBackgroundInteractive()
    expect(document.querySelector('a[href="/overview"]')?.getAttribute('aria-current')).toBe('page')
    expect(screen.queryByTestId('first-run-entry-bar')).toBeNull()
    expect(document.activeElement).toBe(mainContent())
    expect(document.activeElement).not.toBe(document.body)
  })

  it('完成出口：上面还有别的模态层时不进背景，那一层离开后才落到主内容', async () => {
    // 受控构造：引导先开，再在它上面叠一层抽屉（真实界面里背景 inert、点不到入口；这里直接派发点击）。
    // 「进入系统」会把路由切到概览，抽屉随节点页卸载——在这之前焦点不能进背景。
    clearGuideState()
    mockApi(finishRoutes(), m2Meta())
    renderRoute('/nodes')
    await screen.findByTestId('first-run-guide')
    await screen.findByTestId('guide-existing-nodes')
    const opener = screen.getAllByRole('button', { name: '详情 ›', hidden: true })[0] as HTMLElement
    fireEvent.click(opener)
    const dialog = await screen.findByRole('dialog', { name: '节点详情：离线节点甲' })
    await waitFor(() => expect(document.activeElement).toBe(closeButton(dialog)))
    expect(guide().hasAttribute('inert')).toBe(true)

    // 被压住的引导内部走到结果页（真实界面里按钮点不到；这里直接派发点击，不移动焦点）
    fireEvent.click(guideButton(/下一步/))
    await screen.findByTestId('guide-scope-confirm')
    await settleScreen()
    fireEvent.click(guideButton(/开始体检/))
    await screen.findByTestId('guide-result')
    await waitFor(() => expect(guideButton(/进入系统/)).toBeTruthy())
    await settleScreen()
    fireEvent.click(guideButton(/进入系统/))

    // 引导已关闭；抽屉随路由切换卸载后背景恢复，焦点落在主内容
    expect(screen.queryByTestId('first-run-guide')).toBeNull()
    await waitFor(() => expect(screen.queryByTestId('node-detail-drawer')).toBeNull())
    expectBackgroundInteractive()
    expect(readGuideState()).toBe('completed')
    expect(document.activeElement).toBe(mainContent())
    expect(document.activeElement).not.toBe(document.body)
  })

  it('引导被更高的模态层压住时换屏：不抢上层的焦点', async () => {
    clearGuideState()
    mockApi(apiRoutes(), m2Meta())
    renderRoute('/nodes')
    await screen.findByTestId('first-run-guide')
    await screen.findByTestId('guide-existing-nodes')
    // 受控：引导打开后再在它上面叠一层抽屉（真实界面里背景 inert、点不到；这里直接派发点击）
    const opener = screen.getAllByRole('button', { name: '详情 ›', hidden: true })[0] as HTMLElement
    fireEvent.click(opener)
    const dialog = await screen.findByRole('dialog', { name: '节点详情：离线节点甲' })
    await waitFor(() => expect(document.activeElement).toBe(closeButton(dialog)))
    expect(guide().hasAttribute('inert')).toBe(true)

    // 被压住的引导内部换屏（真实界面里按钮点不到；这里只派发点击，焦点仍停在上层抽屉里）
    fireEvent.click(guideButton(/下一步/))
    await screen.findByTestId('guide-scope-confirm')
    await settleScreen()

    expect(guide().hasAttribute('inert')).toBe(true)
    expect(document.activeElement).toBe(closeButton(dialog))
  })
})
