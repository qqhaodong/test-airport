import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ChildProcess } from 'node:child_process'
import { EventEmitter } from 'node:events'
import { EngineSupervisor } from './engine'

function createChild(): ChildProcess {
  const child = new EventEmitter() as ChildProcess
  Object.assign(child, {
    pid: 41823,
    exitCode: null,
    signalCode: null,
    killed: false,
    stdout: null,
    stderr: null,
    stdio: [],
  })
  return child
}

function createSupervisor(child: ChildProcess) {
  const spawnProcess = vi.fn(() => {
    throw new Error('replacement spawn must not happen while old child is unconfirmed')
  })
  const supervisor = new EngineSupervisor({
    enginePath: '/unused/engine',
    dataDir: '/unused/data',
    logsDir: '/unused/logs',
    appVersion: 'test',
    spawnProcess,
  })
  const internal = supervisor as unknown as {
    child: ChildProcess | null
    killTree: (child: ChildProcess, signal: NodeJS.Signals) => void
    shutdownUnconfirmed: boolean
    handleExit: (child: ChildProcess, code: number | null, signal: NodeJS.Signals | null) => void
  }
  internal.child = child
  internal.killTree = vi.fn()
  child.once('exit', (code, signal) => internal.handleExit(child, code, signal))
  return { supervisor, internal, spawnProcess }
}

describe('EngineSupervisor stop lifecycle', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('fails closed when the child has no exit event after SIGKILL', async () => {
    const child = createChild()
    const { supervisor, internal, spawnProcess } = createSupervisor(child)
    const stop = supervisor.stop()
    let settled = false
    const settledPromise = stop.then(() => {
      settled = true
    }, () => {
      settled = true
    })

    await vi.advanceTimersByTimeAsync(9000)
    await vi.advanceTimersByTimeAsync(2000)
    expect((internal.killTree as ReturnType<typeof vi.fn>).mock.calls).toEqual([
      [child, 'SIGTERM'],
      [child, 'SIGKILL'],
    ])

    await vi.advanceTimersByTimeAsync(2000)
    await expect(stop).rejects.toThrow('目前无法确认它已停止')
    await settledPromise

    expect(supervisor.getState().status).toBe('unavailable')
    expect(supervisor.getState().canRetry).toBe(true)
    expect(internal.child).toBe(child)
    expect(internal.shutdownUnconfirmed).toBe(true)
    expect(spawnProcess).not.toHaveBeenCalled()
    expect(settled).toBe(true)
  })

  it('keeps a late replacement child owned when its termination times out', async () => {
    const original = createChild()
    const late = createChild()
    const { supervisor, internal } = createSupervisor(original)
    const stop = supervisor.stop()
    const settled = stop.then(() => undefined, () => undefined)

    await vi.advanceTimersByTimeAsync(9000)
    internal.child = late
    Object.assign(original, { signalCode: 'SIGTERM' })
    original.emit('exit', null, 'SIGTERM')

    await vi.advanceTimersByTimeAsync(2000)
    await vi.advanceTimersByTimeAsync(2000)
    await expect(stop).rejects.toThrow('目前无法确认它已停止')
    await settled

    expect(internal.child).toBe(late)
    expect(supervisor.getState().status).toBe('unavailable')
    expect((internal.killTree as ReturnType<typeof vi.fn>).mock.calls).toContainEqual([late, 'SIGKILL'])
  })

  it('waits for a late exit after SIGKILL before reporting stopped', async () => {
    const child = createChild()
    const { supervisor, internal } = createSupervisor(child)
    const stop = supervisor.stop()
    let settled = false
    void stop.then(() => {
      settled = true
    })

    await vi.advanceTimersByTimeAsync(9000)
    await vi.advanceTimersByTimeAsync(2000)
    expect(settled).toBe(false)

    Object.assign(child, { signalCode: 'SIGKILL' })
    child.emit('exit', null, 'SIGKILL')
    await stop

    expect(settled).toBe(true)
    expect(supervisor.getState().status).toBe('stopped')
    expect(internal.child).toBeNull()
  })

  it('re-enables controlled retry after the unconfirmed child later exits', async () => {
    const child = createChild()
    const { supervisor, internal } = createSupervisor(child)
    const stop = supervisor.stop()
    const settled = stop.then(() => undefined, () => undefined)
    await vi.advanceTimersByTimeAsync(9000)
    await vi.advanceTimersByTimeAsync(2000)
    await vi.advanceTimersByTimeAsync(2000)
    await expect(stop).rejects.toThrow('目前无法确认它已停止')
    await settled

    Object.assign(child, { signalCode: 'SIGKILL' })
    child.emit('exit', null, 'SIGKILL')
    expect(internal.child).toBeNull()
    expect(supervisor.getState().status).toBe('unavailable')
    expect(supervisor.getState().canRetry).toBe(true)
  })

  it('does not spawn a replacement when a controlled retry cannot stop the old child', async () => {
    const child = createChild()
    const { supervisor, internal, spawnProcess } = createSupervisor(child)
    // The retry must exercise the owned-child path. No handshake exists in
    // this fixture, so keep filesystem I/O out of the fake-timer schedule.
    vi.spyOn(supervisor as unknown as { cleanupOrphan: () => Promise<void> }, 'cleanupOrphan')
      .mockResolvedValue(undefined)
    const stop = supervisor.stop()
    const settledStop = stop.then(() => undefined, () => undefined)

    await vi.advanceTimersByTimeAsync(9000)
    await vi.advanceTimersByTimeAsync(2000)
    await vi.advanceTimersByTimeAsync(2000)
    await expect(stop).rejects.toThrow('目前无法确认它已停止')
    await settledStop

    const retry = supervisor.retry()
    // retry first performs asynchronous orphan cleanup before scheduling the
    // termination timers. Drain timers until that complete path settles.
    await vi.runAllTimersAsync()
    await retry

    expect(internal.child).toBe(child)
    expect(internal.shutdownUnconfirmed).toBe(true)
    expect(supervisor.getState().status).toBe('unavailable')
    expect(spawnProcess).not.toHaveBeenCalled()
  })

  it('treats a signal exit as confirmed even when exitCode is null', async () => {
    const child = createChild()
    Object.assign(child, { signalCode: 'SIGTERM' })
    const { supervisor, internal } = createSupervisor(child)

    await supervisor.stop()

    expect(supervisor.getState().status).toBe('stopped')
    expect(internal.child).toBeNull()
    expect(internal.killTree).not.toHaveBeenCalled()
  })
})
