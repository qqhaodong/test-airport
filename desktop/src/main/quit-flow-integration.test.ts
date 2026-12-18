import { describe, expect, it, vi } from 'vitest'
import { createBeforeQuitHandler, registerBeforeQuitListener } from './quit-flow'

/**
 * v6-r4: quit-flow Electron integration 回归测试
 *
 * 覆盖 Codex review #7 和 Miaoshou review #5:
 * before-quit integration behavior is not covered by a real Electron event path.
 * 单元测试覆盖了协调器，但 tray/window 保留、重试对话框接线需要集成验证。
 *
 * 这是 macOS 可运行的模拟 seam，不做 Windows 专属适配。
 */

describe('quit-flow Electron integration seam', () => {
  it('prevents the Electron quit event and delegates to the quit handler', async () => {
    let listener: ((event: { preventDefault: () => void }) => void) | undefined
    const app = {
      on: vi.fn((_event: 'before-quit', callback: (event: { preventDefault: () => void }) => void) => {
        listener = callback
      }),
    }
    const stopEngine = vi.fn().mockResolvedValue(undefined)
    const onQuit = vi.fn()
    const beforeQuit = createBeforeQuitHandler({
      isQuitConfirmed: () => false,
      setQuitConfirmed: vi.fn(),
      hasTray: () => false,
      hasActiveOrUnknownRun: vi.fn().mockResolvedValue(false),
      requestTrayQuit: vi.fn(),
      stopEngine,
      reportStopFailure: vi.fn().mockResolvedValue(false),
      onQuit,
    })
    const attempt = vi.fn(beforeQuit)
    const event = { preventDefault: vi.fn() }

    registerBeforeQuitListener(app, attempt)
    listener?.(event)
    await attempt.mock.results[0]?.value

    expect(app.on).toHaveBeenCalledWith('before-quit', expect.any(Function))
    expect(event.preventDefault).toHaveBeenCalledTimes(1)
    expect(attempt).toHaveBeenCalledTimes(1)
    expect(stopEngine).toHaveBeenCalledTimes(1)
    expect(onQuit).toHaveBeenCalledTimes(1)
  })

  it('stop 失败时保留应用运行状态，不调用 onQuit', async () => {
    let quitConfirmed = false
    const stopEngine = vi.fn().mockRejectedValue(new Error('引擎退出超时'))
    const reportStopFailure = vi.fn().mockResolvedValue(false) // 用户选择不重试
    const onQuit = vi.fn()

    const beforeQuit = createBeforeQuitHandler({
      isQuitConfirmed: () => quitConfirmed,
      setQuitConfirmed: vi.fn((value) => { quitConfirmed = value }),
      hasTray: () => false,
      hasActiveOrUnknownRun: vi.fn().mockResolvedValue(false),
      requestTrayQuit: vi.fn(),
      stopEngine,
      reportStopFailure,
      onQuit,
    })

    await beforeQuit()

    // 验证：stop 失败后
    expect(stopEngine).toHaveBeenCalled()
    expect(reportStopFailure).toHaveBeenCalledWith(expect.objectContaining({
      message: '引擎退出超时',
    }))
    expect(onQuit).not.toHaveBeenCalled() // 应用保留运行状态
    expect(quitConfirmed).toBe(false) // quitConfirmed 被重置
  })

  it('stop 失败后用户选择重试，第二次成功时调用 onQuit', async () => {
    let quitConfirmed = false
    const stopEngine = vi.fn()
      .mockRejectedValueOnce(new Error('首次失败'))
      .mockResolvedValueOnce(undefined) // 第二次成功
    const reportStopFailure = vi.fn().mockResolvedValue(true) // 用户选择重试
    const onQuit = vi.fn()

    const beforeQuit = createBeforeQuitHandler({
      isQuitConfirmed: () => quitConfirmed,
      setQuitConfirmed: vi.fn((value) => { quitConfirmed = value }),
      hasTray: () => false,
      hasActiveOrUnknownRun: vi.fn().mockResolvedValue(false),
      requestTrayQuit: vi.fn(),
      stopEngine,
      reportStopFailure,
      onQuit,
    })

    // 第一次尝试（失败）和自动重试
    await beforeQuit()

    // 验证：重试后成功
    expect(stopEngine).toHaveBeenCalledTimes(2)
    expect(reportStopFailure).toHaveBeenCalledTimes(1)
    expect(onQuit).toHaveBeenCalledTimes(1) // 成功后调用 onQuit
  })

  it('重复的 quit 请求被 inFlight guard 拦截，只执行一次 stop', async () => {
    let quitConfirmed = false
    let stopResolve: (() => void) | null = null
    const stopEngine = vi.fn(() => new Promise<void>((resolve) => {
      stopResolve = resolve
    }))
    const onQuit = vi.fn()

    const beforeQuit = createBeforeQuitHandler({
      isQuitConfirmed: () => quitConfirmed,
      setQuitConfirmed: vi.fn((value) => { quitConfirmed = value }),
      hasTray: () => false,
      hasActiveOrUnknownRun: vi.fn().mockResolvedValue(false),
      requestTrayQuit: vi.fn(),
      stopEngine,
      reportStopFailure: vi.fn().mockResolvedValue(false),
      onQuit,
    })

    // 发起两个并发的 quit 请求
    const first = beforeQuit()
    const second = beforeQuit()

    await Promise.resolve()
    await Promise.resolve()

    // 验证：只调用一次 stopEngine
    expect(stopEngine).toHaveBeenCalledTimes(1)
    expect(onQuit).not.toHaveBeenCalled() // 还未完成

    // 完成 stop
    stopResolve!()
    await Promise.all([first, second])

    // 验证：只调用一次 onQuit
    expect(onQuit).toHaveBeenCalledTimes(1)
  })

  it('stop 失败后 quitConfirmed 被重置，后续 quit 请求继续被拦截', async () => {
    let quitConfirmed = false
    const stopEngine = vi.fn()
      .mockRejectedValueOnce(new Error('首次失败'))
      .mockResolvedValueOnce(undefined) // 第二次成功
    const reportStopFailure = vi.fn().mockResolvedValue(false) // 不自动重试
    const onQuit = vi.fn()

    const beforeQuit = createBeforeQuitHandler({
      isQuitConfirmed: () => quitConfirmed,
      setQuitConfirmed: vi.fn((value) => { quitConfirmed = value }),
      hasTray: () => false,
      hasActiveOrUnknownRun: vi.fn().mockResolvedValue(false),
      requestTrayQuit: vi.fn(),
      stopEngine,
      reportStopFailure,
      onQuit,
    })

    // 第一次尝试（失败）
    await beforeQuit()

    expect(quitConfirmed).toBe(false) // 被重置
    expect(onQuit).not.toHaveBeenCalled()

    // 用户手动重试（第二次 quit 请求）
    await beforeQuit()

    expect(stopEngine).toHaveBeenCalledTimes(2)
    expect(onQuit).toHaveBeenCalledTimes(1) // 第二次成功
  })

  it('有 tray 且有活动任务时，先请求 tray quit 确认', async () => {
    let quitConfirmed = false
    const requestTrayQuit = vi.fn(async () => {
      quitConfirmed = true // 模拟用户确认
    })
    const stopEngine = vi.fn().mockResolvedValue(undefined)
    const onQuit = vi.fn()

    const beforeQuit = createBeforeQuitHandler({
      isQuitConfirmed: () => quitConfirmed,
      setQuitConfirmed: vi.fn((value) => { quitConfirmed = value }),
      hasTray: () => true,
      hasActiveOrUnknownRun: vi.fn().mockResolvedValue(true),
      requestTrayQuit,
      stopEngine,
      reportStopFailure: vi.fn(),
      onQuit,
    })

    await beforeQuit()

    // 验证：先请求 tray quit，然后 stop engine
    expect(requestTrayQuit).toHaveBeenCalled()
    expect(stopEngine).toHaveBeenCalled()
    expect(onQuit).toHaveBeenCalled()
  })
})
