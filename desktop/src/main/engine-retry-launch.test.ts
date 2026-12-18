import { afterEach, describe, expect, it, vi } from 'vitest'
import { EngineSupervisor } from './engine'

let supervisor: EngineSupervisor | undefined

afterEach(async () => {
  await supervisor?.stop().catch(() => undefined)
  supervisor = undefined
  vi.useRealTimers()
})

describe('EngineSupervisor retry during automatic recovery', () => {
  it('does not queue a second launch while automatic recovery is already launching', async () => {
    vi.useFakeTimers()
    supervisor = new EngineSupervisor({
      enginePath: '/tmp/ipcheck-engine',
      dataDir: '/tmp/ipcheck-engine-data',
      logsDir: '/tmp/ipcheck-engine-logs',
      appVersion: 'test',
      backoffMs: [10],
    })

    const internal = supervisor as unknown as {
      cleanupOrphan: () => Promise<void>
      doLaunch: () => Promise<void>
      launchQueue: Promise<void>
      scheduleFirstStartRecovery: (error: unknown) => void
    }
    let enterCleanup!: () => void
    let releaseCleanup!: () => void
    const cleanupStarted = new Promise<void>((resolve) => {
      enterCleanup = resolve
    })
    const pendingCleanup = new Promise<void>((resolve) => {
      releaseCleanup = resolve
    })
    const cleanupOrphan = vi.fn(() => {
      enterCleanup()
      return pendingCleanup
    })
    const doLaunch = vi.fn(async () => undefined)
    internal.cleanupOrphan = cleanupOrphan
    internal.doLaunch = doLaunch

    internal.scheduleFirstStartRecovery(new Error('temporary startup failure'))
    await vi.advanceTimersByTimeAsync(10)
    await cleanupStarted

    const retrying = supervisor.retry()
    releaseCleanup()
    await retrying
    await internal.launchQueue

    expect(cleanupOrphan).toHaveBeenCalledTimes(1)
    expect(doLaunch).toHaveBeenCalledTimes(1)
  })
})
