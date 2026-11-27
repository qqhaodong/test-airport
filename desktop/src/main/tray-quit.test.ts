import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { TraySnapshot } from './tray-menu'
import type { TrayController } from './tray'

/**
 * 托盘退出的行为回归（M5 attempt3）。
 *
 * 这里要盯死的是一条真实的用户路径，不是「函数被调过」：
 * 托盘每 5 秒采样一次，用户在两次采样之间起了检查，然后点「退出 IPCheck」。
 * attempt2 的实现拿缓存里的旧快照回答，于是确认框说「当前没有正在运行的检查任务」，
 * 点「退出并中止」也不会取消——引擎被直接停掉，任务等于被硬杀。
 * 独立复现日志：supervisor-evidence/2026-11-05-continue/m5-independent/tray-independent-stale.log
 *
 * 所以下面的用例断言的顺序是：**退出判定必须现读** → 文案跟着真实状态 →
 * 点「退出并中止」时按真实 runId 取消 → 才允许 confirmQuit。
 */

const mocks = vi.hoisted(() => ({
  fetchSnapshot: vi.fn(),
  cancel: vi.fn(),
  showMessageBox: vi.fn(),
}))

vi.mock('electron', () => ({
  nativeImage: { createFromBuffer: () => ({ setTemplateImage() {} }) },
  Tray: class {
    setToolTip() {}
    setContextMenu() {}
    setTitle() {}
    on() {}
    destroy() {}
  },
  Menu: { buildFromTemplate: (items: unknown[]) => ({ items }) },
  dialog: { showMessageBox: mocks.showMessageBox },
}))

vi.mock('./tray-status', () => ({
  fetchTraySnapshot: mocks.fetchSnapshot,
  cancelRunningCheck: mocks.cancel,
}))

import { createAppTray } from './tray'

const ENGINE = { status: 'ready' as const, restarts: 0 }

function idle(): TraySnapshot {
  return { engine: ENGINE, runKnown: true, run: null, distribution: null, lastRun: null }
}

function running(id: string, completed = 0, total = 3): TraySnapshot {
  return { ...idle(), run: { id, completed, total } }
}

function unreadable(): TraySnapshot {
  return { ...idle(), runKnown: false, run: null }
}

interface Harness {
  tray: TrayController
  quit: ReturnType<typeof vi.fn>
  stay: ReturnType<typeof vi.fn>
}

function buildTray(): Harness {
  const quit = vi.fn()
  const stay = vi.fn()
  const tray = createAppTray({
    supervisor: {
      getState: () => ENGINE,
      getConfig: () => ({ apiBase: 'http://127.0.0.1:53127', token: 'token-1' }),
    } as never,
    showWindow() {},
    stayInTray: stay,
    confirmQuit: quit,
    pollIntervalMs: 60_000,
  })
  return { tray, quit, stay }
}

let current: TraySnapshot = idle()
let tray: TrayController | null = null
let quit: ReturnType<typeof vi.fn>
let stay: ReturnType<typeof vi.fn>

beforeEach(() => {
  // 默认走「真实弹窗」分支；需要脚本化按钮的用例自己设环境变量。
  delete process.env.IPCHECK_TRAY_DIALOG_RESPONSE
  current = idle()
  mocks.fetchSnapshot.mockImplementation(async () => current)
  mocks.fetchSnapshot.mockClear()
  mocks.cancel.mockReset()
  mocks.cancel.mockResolvedValue({ ok: true, status: 202 })
  mocks.showMessageBox.mockReset()
  mocks.showMessageBox.mockResolvedValue({ response: 2 })
  const harness = buildTray()
  tray = harness.tray
  quit = harness.quit
  stay = harness.stay
})

afterEach(() => {
  tray?.destroy()
  tray = null
  delete process.env.IPCHECK_TRAY_DIALOG_RESPONSE
})

describe('退出确认必须现读状态', () => {
  it('上次采样之后才开跑的检查，不会被说成「当前没有正在运行」，并且真的被取消', async () => {
    // 第一次采样：确实空闲
    await tray!.refresh()
    expect(tray!.snapshot().run).toBeNull()

    // 用户在两次采样之间起了检查（轮询还没轮到）
    current = running('run-new')
    const before = mocks.fetchSnapshot.mock.calls.length

    const trace = await tray!.requestQuit()

    // 文案来自真实状态，而不是 5 秒前的缓存
    expect(trace.dialog.message).toContain('当前有 1 个检查任务正在运行（第 0/3 个节点）')
    expect(trace.dialog.message).not.toContain('当前没有正在运行的检查任务')
    expect(trace.runAtDialog).toEqual({ id: 'run-new', completed: 0, total: 3 })
    // 退出前现读了一次（弹框）+ 点下按钮后再读一次，没有复用缓存
    expect(mocks.fetchSnapshot.mock.calls.length).toBe(before + 2)
    // 真的按这个 runId 发了取消，而不是「跳过取消直接停引擎」
    expect(mocks.cancel).toHaveBeenCalledTimes(1)
    expect(mocks.cancel).toHaveBeenCalledWith(expect.anything(), 'run-new')
    expect(trace.cancelled).toEqual([{ runId: 'run-new', ok: true, status: 202 }])
    expect(quit).toHaveBeenCalledTimes(1)
  })

  it('状态读不到时不谎称空闲，仍用最近见过的任务兜底取消', async () => {
    current = running('run-1', 2, 9)
    await tray!.refresh()

    // 退出那一刻 /runs 超时
    current = unreadable()
    const trace = await tray!.requestQuit()

    expect(trace.dialog.message).toContain('无法确认是否还有检查任务在运行')
    expect(trace.dialog.message).not.toContain('当前没有正在运行的检查任务')
    expect(trace.runKnownAtDialog).toBe(false)
    // 读不到也不能「当作没有」：上一次真看到的任务要拿去取消（失败也只是 409）
    expect(trace.cancelled.map((item) => item.runId)).toContain('run-1')
    expect(quit).toHaveBeenCalledTimes(1)
  })

  it('对话框停留期间又起了一次检查：点「退出并中止」按这一刻的任务取消', async () => {
    // 弹框时确实空闲
    mocks.showMessageBox.mockImplementation(async () => {
      // 用户还没点按钮，后台的定时任务刚好触发
      current = running('run-during', 1, 5)
      return { response: 2 }
    })

    const trace = await tray!.requestQuit()

    // 文案描述的是弹框那一刻的事实（空闲），这不算谎报
    expect(trace.dialog.message).toContain('当前没有正在运行的检查任务')
    expect(trace.runAtDialog).toBeNull()
    // 但点下按钮时状态已经变了：按这一刻的状态取消，不能漏
    expect(trace.runAtQuit).toEqual({ id: 'run-during', completed: 1, total: 5 })
    expect(mocks.cancel).toHaveBeenCalledWith(expect.anything(), 'run-during')
    expect(trace.cancelled).toEqual([{ runId: 'run-during', ok: true, status: 202 }])
    expect(quit).toHaveBeenCalledTimes(1)
  })

  it('对话框期间任务已经跑完：取消回 409 也算如实记录，不阻塞退出', async () => {
    current = running('run-fast')
    mocks.cancel.mockResolvedValue({ ok: false, status: 409 })
    mocks.showMessageBox.mockImplementation(async () => {
      current = idle()
      return { response: 2 }
    })

    const trace = await tray!.requestQuit()

    expect(trace.runAtDialog).toEqual({ id: 'run-fast', completed: 0, total: 3 })
    expect(trace.runAtQuit).toBeNull()
    expect(trace.cancelled).toEqual([{ runId: 'run-fast', ok: false, status: 409 }])
    expect(quit).toHaveBeenCalledTimes(1)
  })
})

describe('三枚按钮的后果', () => {
  it('取消：不取消任务、不退出、也不收起窗口', async () => {
    process.env.IPCHECK_TRAY_DIALOG_RESPONSE = '0'
    current = running('run-live')

    const trace = await tray!.requestQuit()

    expect(trace.action).toBe('cancel')
    expect(trace.scripted).toBe(true)
    expect(mocks.cancel).not.toHaveBeenCalled()
    expect(quit).not.toHaveBeenCalled()
    expect(stay).not.toHaveBeenCalled()
  })

  it('保留在托盘：不取消任务、不退出，只把窗口收起来', async () => {
    process.env.IPCHECK_TRAY_DIALOG_RESPONSE = '1'
    current = running('run-live')

    const trace = await tray!.requestQuit()

    expect(trace.action).toBe('stay-in-tray')
    expect(mocks.cancel).not.toHaveBeenCalled()
    expect(quit).not.toHaveBeenCalled()
    expect(stay).toHaveBeenCalledTimes(1)
  })

  it('退出并中止：只在取消之后才 confirmQuit，顺序不能反', async () => {
    process.env.IPCHECK_TRAY_DIALOG_RESPONSE = '2'
    current = running('run-live')
    const order: string[] = []
    mocks.cancel.mockImplementation(async () => {
      order.push('cancel')
      return { ok: true, status: 202 }
    })
    const harnessQuit = quit
    harnessQuit.mockImplementation(() => order.push('quit'))

    const trace = await tray!.requestQuit()

    expect(trace.action).toBe('quit')
    expect(order).toEqual(['cancel', 'quit'])
  })

  it('越界或非法按钮索引一律按取消处理，不会误退出', async () => {
    process.env.IPCHECK_TRAY_DIALOG_RESPONSE = '9'
    current = running('run-live')

    const trace = await tray!.requestQuit()

    expect(trace.action).toBe('cancel')
    expect(quit).not.toHaveBeenCalled()
    expect(mocks.cancel).not.toHaveBeenCalled()
  })

  it('脚本化标记如实反映「没弹真窗」，不会被读成真点过按钮', async () => {
    current = idle()
    mocks.showMessageBox.mockResolvedValue({ response: 2 })

    const trace = await tray!.requestQuit()

    expect(trace.scripted).toBe(false)
    expect(mocks.showMessageBox).toHaveBeenCalledTimes(1)
    // 真弹窗时交给 Electron 的口径：三枚按钮、取消是初始焦点也是 Esc
    const options = mocks.showMessageBox.mock.calls[0]?.[0] as {
      buttons: string[]
      defaultId: number
      cancelId: number
      detail: string
    }
    expect(options.buttons).toEqual(['取消', '保留在托盘', '退出并中止'])
    expect(options.defaultId).toBe(0)
    expect(options.cancelId).toBe(0)
    expect(options.detail).toContain('当前没有正在运行的检查任务')
  })
})
