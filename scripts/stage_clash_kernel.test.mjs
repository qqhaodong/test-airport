import { createHash } from 'node:crypto'
import { describe, expect, it } from 'vitest'
import { selectClashKernelAsset, verifyClashKernelArchive } from './stage_clash_kernel.mjs'

const bytes = Buffer.from('fixture')
const digest = createHash('sha256').update(bytes).digest('hex')
const names = [
  'mihomo-darwin-arm64-v1.2.3.gz',
  'mihomo-darwin-amd64-v1.2.3.gz',
  'mihomo-windows-amd64-v1.2.3.zip',
  'mihomo-linux-amd64-v1.2.3.gz',
]
const assets = names.map((name) => ({
  name, archiveSha256: digest, productSha256: 'a'.repeat(64),
  officialPageDigest: digest, archiveBytes: bytes.length,
}))
const evidence = { version: '1.2.3', assets }

describe('Clash kernel packaging', () => {
  it.each([
    ['darwin-arm64', names[0]],
    ['darwin-x64', names[1]],
    ['win32-x64', names[2]],
    ['linux-amd64', names[3]],
  ])('selects the single locked archive for %s', (target, filename) => {
    expect(selectClashKernelAsset(target, evidence).name).toBe(filename)
  })

  it('rejects unsupported, missing, ambiguous or conflicting records', () => {
    expect(() => selectClashKernelAsset('windows-arm64', evidence)).toThrow(/unsupported/i)
    expect(() => selectClashKernelAsset('darwin-arm64', { ...evidence, assets: assets.slice(1) })).toThrow(/lock/)
    expect(() => selectClashKernelAsset('darwin-arm64', { ...evidence, assets: [...assets, assets[0]] })).toThrow(/lock/)
    expect(() => selectClashKernelAsset('darwin-arm64', {
      ...evidence, assets: [{ ...assets[0], officialPageDigest: 'b'.repeat(64) }],
    })).toThrow(/lock/)
  })

  it('rejects corrupted archive bytes even at the expected length', () => {
    const asset = selectClashKernelAsset('darwin-arm64', evidence)
    expect(() => verifyClashKernelArchive(asset, bytes)).not.toThrow()
    expect(() => verifyClashKernelArchive(asset, Buffer.from('example'))).toThrow(/does not match/)
  })
})
