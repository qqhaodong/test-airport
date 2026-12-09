import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import type * as NodeChildProcess from 'node:child_process'
import path from 'node:path'
import { afterEach, describe, expect, it, vi } from 'vitest'

const childProcessMocks = vi.hoisted(() => ({
  execFileSync: vi.fn(),
  spawn: vi.fn(),
}))

vi.mock('node:child_process', async (importOriginal) => {
  const actual = await importOriginal<typeof NodeChildProcess>()
  return {
    ...actual,
    execFileSync: childProcessMocks.execFileSync,
    spawn: childProcessMocks.spawn,
  }
})

import { EngineSupervisor } from './engine'

const windowsEnginePath = String.raw`C:\Program Files\IPCheck\ipcheck-engine.exe`
const originalPlatform = Object.getOwnPropertyDescriptor(process, 'platform')

let root: string | undefined
let supervisor: EngineSupervisor | undefined
let restorePlatform: (() => void) | undefined

function useWindowsPlatformForThisTest(): void {
  if (!originalPlatform) throw new Error('process.platform descriptor is unavailable')
  Object.defineProperty(process, 'platform', { ...originalPlatform, value: 'win32' })
  restorePlatform = () => Object.defineProperty(process, 'platform', originalPlatform)
}

function useDarwinPlatformForThisTest(): void {
  if (!originalPlatform) throw new Error('process.platform descriptor is unavailable')
  Object.defineProperty(process, 'platform', { ...originalPlatform, value: 'darwin' })
  restorePlatform = () => Object.defineProperty(process, 'platform', originalPlatform)
}

function buildSupervisor(spawnProcess?: typeof NodeChildProcess.spawn): EngineSupervisor {
  root = mkdtempSync(path.join(tmpdir(), 'ipcheck-orphan-startup-'))
  const dataDir = path.join(root, 'data')
  mkdirSync(dataDir, { recursive: true })
  mkdirSync(path.join(root, 'logs'), { recursive: true })
  writeFileSync(
    path.join(dataDir, 'engine.json'),
    JSON.stringify({
      pid: 4812,
      processCreatedAt: '2026-12-09T01:02:03.1234567Z',
    }),
  )
  return new EngineSupervisor({
    enginePath: windowsEnginePath,
    dataDir,
    logsDir: path.join(root, 'logs'),
    appVersion: '0.0.0-test',
    backoffMs: [10, 10, 10],
    spawnProcess,
  })
}

async function waitForUnavailable(current: EngineSupervisor): Promise<void> {
  const deadline = Date.now() + 3000
  while (Date.now() < deadline) {
    if (current.getState().status === 'unavailable') return
    await new Promise((resolve) => setTimeout(resolve, 10))
  }
  throw new Error(`supervisor did not stop recovery: ${JSON.stringify(current.getState())}`)
}

afterEach(async () => {
  await supervisor?.stop().catch(() => undefined)
  supervisor = undefined
  restorePlatform?.()
  restorePlatform = undefined
  if (root) rmSync(root, { recursive: true, force: true })
  root = undefined
  vi.restoreAllMocks()
  vi.clearAllMocks()
})

describe('Unix orphan cleanup before engine launch', () => {
  it('stops a stale engine only after the recorded PID resolves to ipcheck-engine', async () => {
    useDarwinPlatformForThisTest()
    supervisor = buildSupervisor()
    childProcessMocks.execFileSync
      .mockReturnValueOnce('ipcheck-engine')
      .mockReturnValue('')
    const processKill = vi.spyOn(process, 'kill').mockReturnValue(true)
    const internals = supervisor as unknown as { cleanupOrphan: () => Promise<void> }

    await internals.cleanupOrphan()

    expect(childProcessMocks.execFileSync).toHaveBeenCalledWith(
      '/bin/ps',
      ['-p', '4812', '-o', 'ucomm='],
      expect.objectContaining({ encoding: 'utf8' }),
    )
    expect(childProcessMocks.execFileSync).toHaveBeenCalledTimes(2)
    expect(processKill).toHaveBeenCalledWith(4812, 'SIGTERM')
  })

  it('leaves a reused PID alone when its command is not ipcheck-engine', async () => {
    useDarwinPlatformForThisTest()
    supervisor = buildSupervisor()
    childProcessMocks.execFileSync.mockReturnValue('/usr/bin/unrelated-process --label ipcheck-engine')
    const processKill = vi.spyOn(process, 'kill').mockReturnValue(true)
    const internals = supervisor as unknown as { cleanupOrphan: () => Promise<void> }

    await internals.cleanupOrphan()

    expect(processKill).not.toHaveBeenCalled()
  })

  it('does not launch when process identity cannot be confirmed', async () => {
    useDarwinPlatformForThisTest()
    childProcessMocks.execFileSync.mockImplementation(() => {
      throw Object.assign(new Error('ps permission denied'), {
        status: 1,
        stdout: '',
        stderr: 'ps permission denied',
      })
    })
    const spawnProcess = vi.fn()
    spawnProcess.mockImplementation(() => {
      throw new Error('spawn must not follow uncertain orphan cleanup')
    })
    supervisor = buildSupervisor(spawnProcess)

    await supervisor.start()

    expect(childProcessMocks.execFileSync).toHaveBeenCalledTimes(1)
    expect(spawnProcess).not.toHaveBeenCalled()
    expect(supervisor.getState().detail).toContain('ps permission denied')
  })

  it('does not launch when the confirmed stale engine cannot be signaled', async () => {
    useDarwinPlatformForThisTest()
    childProcessMocks.execFileSync.mockReturnValue('ipcheck-engine')
    vi.spyOn(process, 'kill').mockImplementation(() => {
      throw new Error('operation not permitted')
    })
    const spawnProcess = vi.fn()
    spawnProcess.mockImplementation(() => {
      throw new Error('spawn must not follow uncertain orphan cleanup')
    })
    supervisor = buildSupervisor(spawnProcess)

    await supervisor.start()

    expect(childProcessMocks.execFileSync).toHaveBeenCalledTimes(1)
    expect(spawnProcess).not.toHaveBeenCalled()
    expect(supervisor.getState().detail).toContain('operation not permitted')
  })
})

describe('Windows orphan cleanup before engine launch', () => {
  it('does not spawn on automatic retries when orphan identity cleanup keeps failing', async () => {
    useWindowsPlatformForThisTest()
    supervisor = buildSupervisor()
    childProcessMocks.execFileSync.mockImplementation(() => {
      throw new Error('orphan identity verification failed')
    })
    childProcessMocks.spawn.mockImplementation(() => {
      throw new Error('spawn must not follow uncertain orphan cleanup')
    })

    await supervisor.start()
    await waitForUnavailable(supervisor)

    expect(childProcessMocks.execFileSync).toHaveBeenCalledTimes(4)
    expect(childProcessMocks.spawn).not.toHaveBeenCalled()
    expect(supervisor.getState().detail).toContain('orphan identity verification failed')
  })

  it.each([
    ['permission denied', 'Access denied while querying process identity'],
    ['query failure', 'GetProcessTimes failed'],
    ['identity mismatch', 'orphan executable path did not match'],
  ])('keeps manual retry and every automatic recovery fail-closed after %s', async (_case, failure) => {
    useWindowsPlatformForThisTest()
    supervisor = buildSupervisor()
    childProcessMocks.execFileSync.mockImplementation(() => {
      throw new Error(failure)
    })
    childProcessMocks.spawn.mockImplementation(() => {
      throw new Error('spawn must not follow uncertain orphan cleanup')
    })

    await supervisor.start()
    await waitForUnavailable(supervisor)
    expect(childProcessMocks.execFileSync).toHaveBeenCalledTimes(4)

    await supervisor.retry()
    await waitForUnavailable(supervisor)

    expect(childProcessMocks.execFileSync).toHaveBeenCalledTimes(8)
    expect(childProcessMocks.spawn).not.toHaveBeenCalled()
    expect(supervisor.getState().detail).toContain(failure)
  })

  it('keeps manual retry and its automatic recovery fail-closed for identity errors', async () => {
    useWindowsPlatformForThisTest()
    supervisor = buildSupervisor()
    childProcessMocks.execFileSync.mockImplementation(() => {
      throw new Error('Access denied while querying process identity')
    })
    childProcessMocks.spawn.mockImplementation(() => {
      throw new Error('spawn must not follow uncertain orphan cleanup')
    })

    await supervisor.start()
    await waitForUnavailable(supervisor)
    expect(childProcessMocks.execFileSync).toHaveBeenCalledTimes(4)

    await supervisor.retry()
    await waitForUnavailable(supervisor)

    expect(childProcessMocks.execFileSync).toHaveBeenCalledTimes(8)
    expect(childProcessMocks.spawn).not.toHaveBeenCalled()
    expect(supervisor.getState().detail).toContain('Access denied')
  })

  it('gives the native orphan helper more time than its three-second process wait', async () => {
    useWindowsPlatformForThisTest()
    supervisor = buildSupervisor()
    childProcessMocks.execFileSync.mockImplementation(() => {
      throw new Error('verification stopped for this test')
    })
    childProcessMocks.spawn.mockImplementation(() => {
      throw new Error('spawn must not follow uncertain orphan cleanup')
    })

    await supervisor.start()

    expect(childProcessMocks.execFileSync).toHaveBeenCalledWith(
      windowsEnginePath,
      expect.arrayContaining(['--cleanup-orphan-pid', '4812']),
      expect.objectContaining({ timeout: 5000 }),
    )
  })

  it('reports a non-object handshake as invalid and does not launch', async () => {
    useWindowsPlatformForThisTest()
    supervisor = buildSupervisor()
    writeFileSync(path.join(root!, 'data', 'engine.json'), 'null')
    childProcessMocks.spawn.mockImplementation(() => {
      throw new Error('spawn must not follow an invalid handshake')
    })

    await supervisor.start()
    await waitForUnavailable(supervisor)

    expect(childProcessMocks.execFileSync).not.toHaveBeenCalled()
    expect(childProcessMocks.spawn).not.toHaveBeenCalled()
    expect(supervisor.getState().detail).toContain('invalid engine handshake')
  })
})
