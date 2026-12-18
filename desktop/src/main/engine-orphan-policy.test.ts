import { describe, expect, it } from 'vitest'
import { buildWindowsOrphanCleanupArgs } from './engine'

describe('Windows orphan cleanup identity', () => {
  const enginePath = String.raw`C:\Program Files\IPCheck\ipcheck-engine.exe`
  const processCreatedAt = '2026-12-09T01:02:03.1234567Z'

  it('passes only a complete, valid process identity to the native same-handle verifier', () => {
    expect(
      buildWindowsOrphanCleanupArgs(
        { pid: 3816, processCreatedAt },
        enginePath,
      ),
    ).toEqual([
      '--cleanup-orphan-pid',
      '3816',
      '--cleanup-orphan-path',
      enginePath,
      '--cleanup-orphan-started',
      processCreatedAt,
    ])
  })

  it.each([
    ['NaN pid', { pid: Number.NaN, processCreatedAt }],
    ['fractional pid', { pid: 1.5, processCreatedAt }],
    ['overflow pid', { pid: 2 ** 31, processCreatedAt }],
    ['legacy handshake', { pid: 3816 }],
    ['empty process creation time', { pid: 3816, processCreatedAt: '' }],
    ['invalid process creation time', { pid: 3816, processCreatedAt: 'not-a-date' }],
  ])('rejects %s before spawning the native verifier', (_name, identity) => {
    expect(() => buildWindowsOrphanCleanupArgs(identity, enginePath)).toThrow()
  })

  it('rejects a relative expected executable path', () => {
    expect(() =>
      buildWindowsOrphanCleanupArgs({ pid: 3816, processCreatedAt }, 'ipcheck-engine.exe'),
    ).toThrow(/absolute/i)
  })
})
