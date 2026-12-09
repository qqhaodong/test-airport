import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { EngineSupervisor } from './engine'

let root: string | undefined
let supervisor: EngineSupervisor | undefined

afterEach(async () => {
  await supervisor?.stop().catch(() => undefined)
  supervisor = undefined
  if (root) rmSync(root, { recursive: true, force: true })
  root = undefined
})

describe('EngineSupervisor stop and orphan-cleanup ordering', () => {
  it('drains the pending launch before reporting stopped and ignores a concurrent retry', async () => {
    root = mkdtempSync(path.join(tmpdir(), 'engine-stop-launch-drain-'))
    const spawnProcess = vi.fn(() => {
      throw new Error('unexpected spawn')
    })
    supervisor = new EngineSupervisor({
      enginePath: path.join(root, 'engine'),
      dataDir: path.join(root, 'data'),
      logsDir: path.join(root, 'logs'),
      appVersion: 'test',
      spawnProcess,
    })

    const internal = supervisor as unknown as {
      cleanupOrphan: () => Promise<void>
      launchQueue: Promise<void>
    }
    let enterCleanup!: () => void
    let releaseCleanup!: () => void
    const cleanupStarted = new Promise<void>((resolve) => {
      enterCleanup = resolve
    })
    const pendingCleanup = new Promise<void>((resolve) => {
      releaseCleanup = resolve
    })
    internal.cleanupOrphan = vi.fn(() => {
      enterCleanup()
      return pendingCleanup
    })

    const stateChanged = vi.fn()
    supervisor.on('state', stateChanged)
    const starting = supervisor.start()
    await cleanupStarted

    let launchQueueSettled = false
    void internal.launchQueue.then(() => {
      launchQueueSettled = true
    })
    let stopSettled = false
    const stopping = supervisor.stop().finally(() => {
      stopSettled = true
    })
    const retrying = supervisor.retry()
    await new Promise((resolve) => setImmediate(resolve))
    const launchSettledBeforeCleanup = launchQueueSettled
    const stoppedBeforeCleanup =
      stopSettled || stateChanged.mock.calls.some(([state]) => state.status === 'stopped')

    releaseCleanup()
    await Promise.all([starting, stopping, retrying])

    expect(launchSettledBeforeCleanup).toBe(false)
    expect(stoppedBeforeCleanup).toBe(false)
    expect(internal.cleanupOrphan).toHaveBeenCalledTimes(1)
    expect(spawnProcess).not.toHaveBeenCalled()
    expect(stateChanged.mock.calls.map(([state]) => state.status)).toEqual(['stopped'])
    expect(supervisor.getState().status).toBe('stopped')
  })
})
