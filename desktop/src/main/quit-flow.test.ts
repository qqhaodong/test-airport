import { describe, expect, it, vi } from 'vitest'
import { createBeforeQuitHandler } from './quit-flow'

function createDependencies() {
  let confirmed = false
  return {
    isQuitConfirmed: () => confirmed,
    setQuitConfirmed: vi.fn((value: boolean) => {
      confirmed = value
    }),
    hasTray: vi.fn(() => false),
    hasActiveOrUnknownRun: vi.fn(async () => false),
    requestTrayQuit: vi.fn(async () => undefined),
    stopEngine: vi.fn(async () => undefined),
    reportStopFailure: vi.fn(async () => false),
    onQuit: vi.fn(),
  }
}

describe('before-quit coordination', () => {
  it('allows only one cleanup attempt while concurrent quit requests arrive', async () => {
    const dependencies = createDependencies()
    let releaseStop!: () => void
    dependencies.stopEngine.mockImplementation(
      () => new Promise<undefined>((resolve) => {
        releaseStop = () => resolve(undefined)
      }),
    )
    const beforeQuit = createBeforeQuitHandler(dependencies)

    const first = beforeQuit()
    const second = beforeQuit()
    await Promise.resolve()

    expect(dependencies.stopEngine).toHaveBeenCalledTimes(1)
    expect(dependencies.onQuit).not.toHaveBeenCalled()

    releaseStop()
    await Promise.all([first, second])

    expect(dependencies.onQuit).toHaveBeenCalledTimes(1)
  })

  it('keeps retry available after stop fails and stops after a later successful attempt', async () => {
    const dependencies = createDependencies()
    dependencies.stopEngine
      .mockRejectedValueOnce(new Error('stop timed out'))
      .mockResolvedValueOnce(undefined)
    const beforeQuit = createBeforeQuitHandler(dependencies)

    await beforeQuit()

    expect(dependencies.reportStopFailure).toHaveBeenCalledWith(expect.objectContaining({
      message: 'stop timed out',
    }))
    expect(dependencies.onQuit).not.toHaveBeenCalled()

    await beforeQuit()

    expect(dependencies.stopEngine).toHaveBeenCalledTimes(2)
    expect(dependencies.onQuit).toHaveBeenCalledTimes(1)
  })

  it('rechecks active runs after a failed stop before offering the next quit attempt', async () => {
    const dependencies = createDependencies()
    dependencies.hasTray.mockReturnValue(true)
    dependencies.hasActiveOrUnknownRun
      .mockResolvedValueOnce(false)
      .mockResolvedValueOnce(true)
    dependencies.stopEngine
      .mockRejectedValueOnce(new Error('stop timed out'))
      .mockResolvedValueOnce(undefined)
    dependencies.reportStopFailure.mockResolvedValueOnce(true)
    dependencies.requestTrayQuit.mockImplementation(async () => {
      dependencies.setQuitConfirmed(true)
    })

    await createBeforeQuitHandler(dependencies)()

    expect(dependencies.hasActiveOrUnknownRun).toHaveBeenCalledTimes(2)
    expect(dependencies.requestTrayQuit).toHaveBeenCalledTimes(1)
    expect(dependencies.stopEngine).toHaveBeenCalledTimes(2)
    expect(dependencies.onQuit).toHaveBeenCalledTimes(1)
  })
})
