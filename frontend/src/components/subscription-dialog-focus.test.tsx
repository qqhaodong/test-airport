/**
 * 订阅弹窗的键盘与无障碍回归：真实 AppShell + 合成引擎数据（只替换 fetch）。
 *
 * 主线是回焦的提交顺序。壳层在模态层注销之后的**下一次**提交里才撤掉背景的 inert；回焦若早于
 * 这一次提交，focus-target 会以「背景仍被隔离」拒绝，焦点留在 body 上（原生验收 run-KotCLq 里
 * 两个真实触发器都是这样失败的）。所以这些用例都在关闭的这一次调用返回时同步断言三件事：
 * 弹窗已卸载、背景已不再 inert、焦点在触发控件上；并记录「请求聚焦触发器的那一刻」背景是否
 * 还带着 inert。
 *
 * jsdom 的边界如实说明：它不实现 inert 的聚焦屏蔽，这里靠 focus-target 的属性筛选与 DOM 里
 * 真实存在的 inert / aria-hidden 断言顺序；「被隔离的元素在浏览器里真的聚焦不了」只在真实
 * Chromium 验收里验证。
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import type {
  AppSettings,
  EngineMeta,
  ScheduleEntry,
  SchedulerState,
  SettingsResponse,
  Subscription,
} from '@ipcheck/contracts'
import { requestGuideOpen } from '../lib/guide'
import {
  installBridge,
  makeNode,
  m1Meta,
  m4Meta,
  m5Meta,
  renderRoute,
  resetHarness,
  TEST_SUBSCRIPTION,
} from '../test/harness'
import { apiError, json, mockApi } from '../test/api-mock'
import type { MockRoute } from '../test/api-mock'

const SUB: Subscription = { ...TEST_SUBSCRIPTION, updateCron: '0 9 * * *', autoCheck: true }

const CREATED: Subscription = {
  ...TEST_SUBSCRIPTION,
  id: 'sub-new',
  name: '合成订阅',
  url: 'https://subs.example.invalid/list',
}

/** 合成的导入成功响应：一条 URL 订阅、两个节点、没有解析问题。 */
const IMPORT_RESULT = {
  subscription: CREATED,
  imported: 2,
  duplicated: 0,
  sourceCount: 2,
  skipped: 0,
  parsedDuplicates: 0,
  storedDuplicates: 0,
  accountingDegraded: false,
  sourceKinds: { ss: 2 },
  issues: [],
  nodes: [],
  parsedKinds: { ss: 2 },
  source: { kind: 'url', url: 'https://subs.example.invalid/list' },
}

const NODE = makeNode({
  id: 'node-focus',
  name: '合成节点甲',
  host: 'node.example.invalid',
  port: 8443,
})

const APP_SETTINGS: AppSettings = {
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
}

const SCHEDULER: SchedulerState = {
  total: 1,
  enabled: 1,
  queued: 0,
  running: false,
  nextRunAt: '2026-11-06T01:00:00Z',
  timezone: 'Asia/Shanghai',
  misfireGraceSeconds: 3600,
  subscriptionTotal: 1,
  subscriptionEnabled: 1,
  lastResult: 'started 每日体检',
}

const SCHEDULE: ScheduleEntry = {
  id: 'sch-1',
  name: '每日体检',
  enabled: true,
  cron: '0 9 * * *',
  checkItems: ['ai', 'purity'],
  scope: 'all',
  nextRunAt: new Date(Date.now() + 3 * 3600_000).toISOString(),
  misfireMerged: 0,
  coverage: 1,
  createdAt: '2026-11-01T00:00:00Z',
  updatedAt: '2026-11-05T00:00:00Z',
}

const SETTINGS: SettingsResponse = {
  settings: APP_SETTINGS,
  defaults: APP_SETTINGS,
  updatedAt: '2026-11-05T02:00:00Z',
  pendingRestart: [],
  recordedOnly: [],
  scheduler: SCHEDULER,
  security: {
    listenAddr: '127.0.0.1:53127',
    tokenMasked: '••••a1b2',
    lanAccessApplied: false,
    tokenNote: '合成数据',
  },
  stats: { nodes: 1, subscriptions: 1, runs: 0, schedules: 1, dbBytes: 4096, ipProfiles: 0 },
}

function subscriptionRoutes(extra: MockRoute[] = []): MockRoute[] {
  return [
    {
      method: 'GET',
      path: '/api/v1/subscriptions',
      respond: () => json({ items: [SUB], total: 1 }),
    },
    { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [], total: 0, matched: 0 }) },
    ...extra,
  ]
}

function nodesRoutes(extra: MockRoute[] = []): MockRoute[] {
  return [
    {
      method: 'GET',
      path: '/api/v1/subscriptions',
      respond: () => json({ items: [SUB], total: 1 }),
    },
    { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [NODE], total: 1, matched: 1 }) },
    {
      method: 'GET',
      path: '/api/v1/nodes/latest-results',
      respond: () => json({ generatedAt: '2026-12-05T00:00:00Z', results: {}, configStale: {} }),
    },
    { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
    { method: 'GET', path: '/api/v1/recommendations', respond: () => json({ hasRun: false }) },
    ...extra,
  ]
}

function scheduleRoutes(): MockRoute[] {
  return [
    { method: 'GET', path: '/api/v1/settings', respond: () => json(SETTINGS) },
    { method: 'GET', path: '/api/v1/schedules', respond: () => json({ items: [SCHEDULE], scheduler: SCHEDULER }) },
    ...subscriptionRoutes(),
  ]
}

/** 一直挂起的写入，直到用例调用 release()：模拟导入 / 后置调度 / 保存正在进行。 */
function hanging(method: string, path: string, body: unknown, status = 200) {
  let release: () => void = () => undefined
  const route: MockRoute = {
    method,
    path,
    respond: () =>
      new Promise<Response>((resolve) => {
        release = () => resolve(json(body, status))
      }),
  }
  return { route, release: () => release() }
}

/** 页头的「导入订阅」：引擎能力到位前、列表刷新期间它是 disabled，等它可用再操作（与真实操作一致）。 */
async function enabledImportButton(): Promise<HTMLButtonElement> {
  const button = (await screen.findByRole('button', { name: '导入订阅' })) as HTMLButtonElement
  await waitFor(() => expect(button.disabled).toBe(false))
  return button
}

/** 四个生产入口：各自的真实触发控件与它打开的弹窗。 */
const SUBSCRIPTIONS_IMPORT = {
  name: '订阅管理页头「导入订阅」',
  path: '/settings/subscriptions',
  routes: () => subscriptionRoutes(),
  meta: m1Meta,
  dialogName: '导入订阅',
  trigger: enabledImportButton,
}
const SUBSCRIPTIONS_EDIT = {
  ...SUBSCRIPTIONS_IMPORT,
  name: '订阅管理行内「编辑」',
  dialogName: '编辑订阅',
  trigger: async () =>
    within(await screen.findByRole('table', { name: '订阅列表' })).getByRole('button', {
      name: '编辑',
    }) as HTMLElement,
}
const SCHEDULE_EDIT = {
  name: '订阅更新调度行内「编辑」',
  path: '/settings/schedule',
  routes: () => scheduleRoutes(),
  meta: m5Meta,
  dialogName: '编辑订阅',
  trigger: async () =>
    within(await screen.findByLabelText('订阅更新调度列表')).getByRole('button', {
      name: '编辑',
    }) as HTMLElement,
}
const NODES_IMPORT = {
  name: '节点页页头「导入订阅」',
  path: '/nodes',
  routes: () => nodesRoutes(),
  meta: m4Meta,
  dialogName: '导入订阅',
  trigger: enabledImportButton,
}
/** 生产入口：各自的真实触发控件与它打开的弹窗。 */
interface Entry {
  name: string
  path: string
  routes: () => MockRoute[]
  meta: () => EngineMeta
  dialogName: string
  trigger: () => Promise<HTMLElement>
}
const ENTRIES: Entry[] = [SUBSCRIPTIONS_IMPORT, SUBSCRIPTIONS_EDIT, SCHEDULE_EDIT, NODES_IMPORT]

interface Opened {
  trigger: HTMLElement
  dialog: HTMLElement
}

/** 与真实的键盘确认、鼠标点击一致：先让按钮获得焦点，再触发点击（fireEvent.click 不移动焦点）。 */
function activate(trigger: HTMLElement) {
  trigger.focus()
  expect(document.activeElement).toBe(trigger)
  fireEvent.click(trigger)
}

async function openEntry(entry: Entry, extra: MockRoute[] = []): Promise<Opened> {
  mockApi([...entry.routes(), ...extra], entry.meta())
  installBridge()
  renderRoute(entry.path)
  const trigger = await entry.trigger()
  activate(trigger)
  const dialog = await screen.findByRole('dialog', { name: entry.dialogName })
  return { trigger, dialog }
}

/** 壳层直接持有的三块背景。 */
function expectBackground(state: 'isolated' | 'interactive') {
  for (const selector of ['.app-skip-link', '.app-titlebar', '.app-body']) {
    const region = document.querySelector(selector)
    expect(region, selector).not.toBeNull()
    expect(region?.hasAttribute('inert'), `${selector} inert`).toBe(state === 'isolated')
    expect(region?.getAttribute('aria-hidden') === 'true', `${selector} aria-hidden`).toBe(
      state === 'isolated',
    )
  }
}

function mainContent(): HTMLElement {
  const main = document.getElementById('main-content')
  expect(main).not.toBeNull()
  return main as HTMLElement
}

/** 弹窗打开时：背景整体隔离，弹窗自身在隔离区之外、对辅助技术可达。 */
function expectOpenIsolated(dialog: HTMLElement) {
  expectBackground('isolated')
  expect(dialog.closest('[inert], [aria-hidden="true"]')).toBeNull()
  expect(dialog.getAttribute('aria-modal')).toBe('true')
  expect(screen.queryByRole('navigation', { name: '主导航' })).toBeNull()
  expect(dialog.contains(document.activeElement)).toBe(true)
}

/**
 * 记录「请求聚焦触发器的那一刻」背景是否还带着 inert。
 * 回焦只该请求一次，且那一刻 inert 必须已经撤掉。
 */
function trackTriggerFocus(trigger: HTMLElement): boolean[] {
  const inertAtFocus: boolean[] = []
  const focus = trigger.focus.bind(trigger)
  vi.spyOn(trigger, 'focus').mockImplementation(() => {
    inertAtFocus.push(document.querySelector('.app-body')?.hasAttribute('inert') ?? false)
    focus()
  })
  return inertAtFocus
}

function expectClosedOnTrigger(trigger: HTMLElement, inertAtFocus: boolean[]) {
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(document.querySelector('.app-dialog')).toBeNull()
  expectBackground('interactive')
  expect(document.activeElement).toBe(trigger)
  expect(inertAtFocus).toEqual([false])
}

/** 在当前焦点元素上派发一次按键（冒泡到 window）。 */
function pressKey(key: string, shiftKey = false) {
  document.activeElement?.dispatchEvent(
    new KeyboardEvent('keydown', { key, shiftKey, bubbles: true, cancelable: true }),
  )
}

function backdrop(): HTMLElement {
  return document.querySelector('.app-dialog__backdrop') as HTMLElement
}

/** 弹窗里的按钮：带 disabled 等按钮属性。 */
function buttonIn(dialog: HTMLElement, name: string | RegExp): HTMLButtonElement {
  return within(dialog).getByRole<HTMLButtonElement>('button', { name })
}

beforeEach(() => {
  resetHarness()
})

describe('关闭后的回焦：回焦发生在壳层撤掉 inert 之后（真实壳层，四个生产入口）', () => {
  it.each(ENTRIES)(
    '$name：Esc 关闭的这一次调用返回时，弹窗已卸载、背景已恢复、焦点回到触发器',
    async (entry) => {
      const { trigger, dialog } = await openEntry(entry)
      expectOpenIsolated(dialog)
      const inertAtFocus = trackTriggerFocus(trigger)

      act(() => {
        pressKey('Escape')
      })

      expectClosedOnTrigger(trigger, inertAtFocus)
    },
  )

  const CLOSE_ENTRIES: Array<[string, (dialog: HTMLElement) => void]> = [
    ['遮罩', () => fireEvent.click(backdrop())],
    [
      '关闭按钮',
      (dialog) => fireEvent.click(within(dialog).getByRole('button', { name: /关闭.+对话框/ })),
    ],
    ['取消', (dialog) => fireEvent.click(within(dialog).getByRole('button', { name: '取消' }))],
  ]

  it.each(CLOSE_ENTRIES)('导入弹窗经「%s」关闭：同样回到触发器，回焦时背景已不再 inert', async (_name, close) => {
    const { trigger, dialog } = await openEntry(SUBSCRIPTIONS_IMPORT)
    const inertAtFocus = trackTriggerFocus(trigger)

    close(dialog)

    expectClosedOnTrigger(trigger, inertAtFocus)
  })

  it.each(CLOSE_ENTRIES)('编辑弹窗经「%s」关闭：同样回到触发器，回焦时背景已不再 inert', async (_name, close) => {
    const { trigger, dialog } = await openEntry(SUBSCRIPTIONS_EDIT)
    const inertAtFocus = trackTriggerFocus(trigger)

    close(dialog)

    expectClosedOnTrigger(trigger, inertAtFocus)
  })

  it('触发器在弹窗打开期间被移除：不聚焦它，焦点退到主内容', async () => {
    const { trigger } = await openEntry(SUBSCRIPTIONS_IMPORT)
    const triggerFocus = vi.spyOn(trigger, 'focus')
    trigger.remove()

    act(() => {
      pressKey('Escape')
    })

    expect(screen.queryByRole('dialog')).toBeNull()
    expectBackground('interactive')
    expect(document.activeElement).toBe(mainContent())
    expect(triggerFocus).not.toHaveBeenCalled()
  })

  it('编辑保存成功：写入完成后弹窗关闭，焦点回到该行「编辑」', async () => {
    const save = hanging('PATCH', '/api/v1/subscriptions/sub-1', SUB)
    const { trigger, dialog } = await openEntry(SUBSCRIPTIONS_EDIT, [save.route])
    const inertAtFocus = trackTriggerFocus(trigger)

    fireEvent.click(within(dialog).getByRole('button', { name: '保存' }))
    await waitFor(() => expect(screen.getByRole('button', { name: '保存' }).className).toContain('is-loading'))
    await act(async () => {
      save.release()
    })

    expectClosedOnTrigger(trigger, inertAtFocus)
  })

  it('导入成功后的「完成」：关闭后焦点回到「导入订阅」', async () => {
    const { trigger, dialog } = await openEntry(SUBSCRIPTIONS_IMPORT, [
      { method: 'POST', path: '/api/v1/subscriptions', respond: () => json(IMPORT_RESULT, 201) },
      { method: 'PATCH', path: '/api/v1/subscriptions/sub-new', respond: () => json(CREATED) },
    ])
    const inertAtFocus = trackTriggerFocus(trigger)
    fireEvent.change(within(dialog).getByLabelText('订阅名称'), { target: { value: '合成订阅' } })
    fireEvent.change(within(dialog).getByLabelText('订阅地址'), {
      target: { value: 'https://subs.example.invalid/list' },
    })
    fireEvent.click(within(dialog).getByRole('button', { name: '开始导入' }))
    await within(dialog).findByTestId('import-result')
    const done = within(dialog).getByRole('button', { name: '完成' }) as HTMLButtonElement
    // 关闭前列表已刷新完、页头按钮恢复可用：触发器此刻可聚焦
    await waitFor(() => expect(done.disabled).toBe(false))
    await waitFor(() => expect((trigger as HTMLButtonElement).disabled).toBe(false))

    fireEvent.click(done)

    expectClosedOnTrigger(trigger, inertAtFocus)
  })
})

describe('写入期间所有关闭入口一致（导入 / 后置调度 / 保存）', () => {
  it('编辑保存进行中：Esc、遮罩不关闭，关闭按钮与取消 disabled；写入完成后才关闭', async () => {
    const save = hanging('PATCH', '/api/v1/subscriptions/sub-1', SUB)
    const { trigger, dialog } = await openEntry(SUBSCRIPTIONS_EDIT, [save.route])

    fireEvent.click(within(dialog).getByRole('button', { name: '保存' }))
    await waitFor(() => expect(buttonIn(dialog, '关闭编辑对话框').disabled).toBe(true))
    expect(buttonIn(dialog, '取消').disabled).toBe(true)

    fireEvent.click(backdrop())
    fireEvent.click(within(dialog).getByRole('button', { name: '取消' }))
    act(() => {
      pressKey('Escape')
    })

    expect(screen.getByRole('dialog', { name: '编辑订阅' })).toBeTruthy()
    expectBackground('isolated')

    await act(async () => {
      save.release()
    })
    expect(screen.queryByRole('dialog')).toBeNull()
    expectBackground('interactive')
    expect(document.activeElement).toBe(trigger)
  })

  it('导入进行中、随后的调度写入进行中：Esc、遮罩不关闭，关闭按钮 / 取消 / 完成 disabled', async () => {
    const importPost = hanging('POST', '/api/v1/subscriptions', IMPORT_RESULT, 201)
    const schedulePatch = hanging('PATCH', '/api/v1/subscriptions/sub-new', CREATED)
    const handle = mockApi(
      subscriptionRoutes([importPost.route, schedulePatch.route]),
      m1Meta(),
    )
    installBridge()
    renderRoute('/settings/subscriptions')
    const trigger = await enabledImportButton()
    activate(trigger)
    const dialog = await screen.findByRole('dialog', { name: '导入订阅' })
    fireEvent.change(within(dialog).getByLabelText('订阅名称'), { target: { value: '合成订阅' } })
    fireEvent.change(within(dialog).getByLabelText('订阅地址'), {
      target: { value: 'https://subs.example.invalid/list' },
    })
    fireEvent.click(within(dialog).getByRole('button', { name: '开始导入' }))
    await waitFor(() => expect(handle.count('/api/v1/subscriptions', 'POST')).toBe(1))

    // 导入写入进行中
    expect(buttonIn(dialog, '关闭导入对话框').disabled).toBe(true)
    expect(buttonIn(dialog, '取消').disabled).toBe(true)
    fireEvent.click(backdrop())
    act(() => {
      pressKey('Escape')
    })
    expect(screen.getByRole('dialog', { name: '导入订阅' })).toBeTruthy()

    // 导入成功，后置的调度写入进行中：结果页的「完成」同样不关闭
    await act(async () => {
      importPost.release()
    })
    await within(dialog).findByTestId('import-result')
    await waitFor(() => expect(handle.count('/api/v1/subscriptions/sub-new', 'PATCH')).toBe(1))
    const done = within(dialog).getByRole('button', { name: '完成' }) as HTMLButtonElement
    expect(done.disabled).toBe(true)
    fireEvent.click(backdrop())
    fireEvent.click(done)
    act(() => {
      pressKey('Escape')
    })
    expect(screen.getByRole('dialog', { name: '导入订阅' })).toBeTruthy()
    expectBackground('isolated')

    // 调度写入完成：「完成」可点，关闭后回到触发器
    await act(async () => {
      schedulePatch.release()
    })
    await waitFor(() => expect(done.disabled).toBe(false))
    await waitFor(() => expect((trigger as HTMLButtonElement).disabled).toBe(false))
    fireEvent.click(done)
    expect(screen.queryByRole('dialog')).toBeNull()
    expectBackground('interactive')
    expect(document.activeElement).toBe(trigger)
  })
})

describe('键盘循环、栈顶与错误播报', () => {
  // 与 use-dialog-focus 里同一个可聚焦选择器：断言的是首尾循环，不是选择器本身。
  const FOCUSABLE =
    'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

  it.each([SUBSCRIPTIONS_IMPORT, SUBSCRIPTIONS_EDIT])(
    '$name：Tab 从最后一个控件绕回第一个，Shift+Tab 从第一个绕回最后一个',
    async (entry) => {
      const { dialog } = await openEntry(entry)
      const focusable = Array.from(dialog.querySelectorAll<HTMLElement>(FOCUSABLE))
      expect(focusable.length).toBeGreaterThan(3)
      const first = focusable[0]!
      const last = focusable[focusable.length - 1]!

      last.focus()
      act(() => {
        pressKey('Tab')
      })
      expect(document.activeElement).toBe(first)

      act(() => {
        pressKey('Tab', true)
      })
      expect(document.activeElement).toBe(last)
    },
  )

  it('文件导入模式：Tab / Shift+Tab 不落到 sr-only 的文件输入', async () => {
    const { dialog } = await openEntry(SUBSCRIPTIONS_IMPORT)
    // 切到「本地文件」：sr-only 的 input[type=file] 出现在 DOM 里，但不可见。
    fireEvent.click(within(dialog).getByRole('radio', { name: '本地文件' }))
    const fileInput = dialog.querySelector<HTMLInputElement>('input[type="file"]')
    expect(fileInput).not.toBeNull()
    expect(fileInput?.classList.contains('sr-only')).toBe(true)

    // Tab 应在「可见」控件间循环：文件输入不在候选里。
    const focusable = Array.from(dialog.querySelectorAll<HTMLElement>(FOCUSABLE)).filter(
      (element) => !element.classList.contains('sr-only'),
    )
    expect(focusable.length).toBeGreaterThan(0)
    const first = focusable[0]!
    const last = focusable[focusable.length - 1]!

    // 从最后一个可见控件 Tab：绕回第一个，绝不能落到 sr-only 文件输入。
    last.focus()
    act(() => {
      pressKey('Tab')
    })
    expect(document.activeElement).toBe(first)
    expect(document.activeElement).not.toBe(fileInput)

    // 从第一个 Shift+Tab：绕回最后一个，同样不落到文件输入。
    act(() => {
      pressKey('Tab', true)
    })
    expect(document.activeElement).toBe(last)
    expect(document.activeElement).not.toBe(fileInput)
  })

  it('文件导入模式：隐藏的文件输入退出原生 Tab 序列，可见的「选择文件」按钮仍打开选择器，忙时一并禁用', async () => {
    const importPost = hanging('POST', '/api/v1/subscriptions', IMPORT_RESULT, 201)
    const { dialog } = await openEntry(SUBSCRIPTIONS_IMPORT, [
      importPost.route,
      { method: 'PATCH', path: '/api/v1/subscriptions/sub-new', respond: () => json(CREATED) },
    ])
    fireEvent.click(within(dialog).getByRole('radio', { name: '本地文件' }))
    const fileInput = dialog.querySelector<HTMLInputElement>('input[type="file"]')!
    expect(fileInput.classList.contains('sr-only')).toBe(true)
    expect(fileInput.tabIndex).toBe(-1)
    expect(fileInput.disabled).toBe(false)
    const choose = within(dialog).getByRole<HTMLButtonElement>('button', { name: '选择文件' })
    const nameInput = within(dialog).getByLabelText('订阅名称')
    const tabOrder = Array.from(
      dialog.querySelectorAll<HTMLElement>('button, [href], input, select, textarea, [tabindex]'),
    ).filter((element) => element.tabIndex >= 0 && !element.matches(':disabled'))
    expect(tabOrder).not.toContain(fileInput)
    expect(tabOrder).toContain(choose)
    expect(tabOrder[tabOrder.indexOf(choose) + 1]).toBe(nameInput)

    const openPicker = vi.spyOn(fileInput, 'click').mockImplementation(() => undefined)
    fireEvent.click(choose)
    expect(openPicker).toHaveBeenCalledTimes(1)

    const file = new File(['ss://YWVzLWI1Ni1nY206cGFzcw@file.example.com:8388#文件节点'], 'nodes.txt', {
      type: 'text/plain',
    })
    await act(async () => {
      fireEvent.change(fileInput, { target: { files: [file] } })
    })
    expect(await within(dialog).findByText('nodes.txt')).toBeTruthy()

    fireEvent.click(within(dialog).getByRole('button', { name: '开始导入' }))
    await waitFor(() => expect(choose.disabled).toBe(true))
    expect(fileInput.disabled).toBe(true)
    fireEvent.click(choose)
    expect(openPicker).toHaveBeenCalledTimes(1)

    await act(async () => {
      importPost.release()
    })
  })

  it('被首检引导压住：Esc 不落到被压住的弹窗；它关闭时焦点不进背景，交给仍在的首检', async () => {
    const { trigger, dialog } = await openEntry(NODES_IMPORT)
    act(() => {
      requestGuideOpen()
    })
    const guide = await screen.findByTestId('first-run-guide')
    await waitFor(() =>
      expect(
        within(guide).getByRole<HTMLButtonElement>('button', { name: /暂缓/, hidden: true }).disabled,
      ).toBe(false),
    )
    expect(dialog.hasAttribute('inert')).toBe(true)
    expect(dialog.getAttribute('aria-hidden')).toBe('true')
    const triggerFocus = vi.spyOn(trigger, 'focus')

    // 栈顶是引导：Esc 不关闭被压住的弹窗
    act(() => {
      pressKey('Escape')
    })
    expect(screen.getByTestId('import-dialog')).toBeTruthy()

    // 受控构造：真实界面里被压住的弹窗点不到；这里直接派发它的「取消」
    fireEvent.click(within(dialog).getByRole('button', { name: '取消', hidden: true }))

    expect(screen.queryByTestId('import-dialog')).toBeNull()
    expectBackground('isolated')
    expect(document.activeElement).not.toBe(document.body)
    expect(screen.getByTestId('first-run-guide').contains(document.activeElement)).toBe(true)
    expect(triggerFocus).not.toHaveBeenCalled()
  })

  it('校验错误与请求错误都以 role="alert" 播报，弹窗保持打开', async () => {
    const handle = mockApi(
      subscriptionRoutes([
        {
          method: 'PATCH',
          path: '/api/v1/subscriptions/sub-1',
          respond: () => apiError(400, 'INVALID_CRON', 'Cron 表达式无效（合成）'),
        },
      ]),
      m1Meta(),
    )
    installBridge()
    renderRoute('/settings/subscriptions')

    const importTrigger = await enabledImportButton()
    activate(importTrigger)
    const importDialog = await screen.findByRole('dialog', { name: '导入订阅' })
    fireEvent.click(within(importDialog).getByRole('button', { name: '开始导入' }))
    expect(within(importDialog).getByRole('alert').textContent).toContain('请填写订阅名称')
    expect(handle.count('/api/v1/subscriptions', 'POST')).toBe(0)

    act(() => {
      pressKey('Escape')
    })
    const editTrigger = within(screen.getByRole('table', { name: '订阅列表' })).getByRole('button', {
      name: '编辑',
    }) as HTMLElement
    activate(editTrigger)
    const editDialog = await screen.findByRole('dialog', { name: '编辑订阅' })
    fireEvent.change(within(editDialog).getByLabelText('订阅名称'), { target: { value: '' } })
    fireEvent.click(within(editDialog).getByRole('button', { name: '保存' }))
    expect(within(editDialog).getByRole('alert').textContent).toContain('订阅名称不能为空')

    fireEvent.change(within(editDialog).getByLabelText('订阅名称'), { target: { value: '改名' } })
    fireEvent.click(within(editDialog).getByRole('button', { name: '保存' }))
    expect((await within(editDialog).findByRole('alert')).textContent).toContain('Cron 表达式无效')
    expect(editDialog).toBeTruthy()
    expectBackground('isolated')
  })
})
