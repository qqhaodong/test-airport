import { createHash } from 'node:crypto'
import { lstatSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const targetExtensions = new Map([
  ['darwin-arm64', 'gz'],
  ['darwin-amd64', 'gz'],
  ['windows-amd64', 'zip'],
  ['linux-amd64', 'gz'],
])
const sha256Pattern = /^[a-f0-9]{64}$/

export function selectClashKernelAsset(target, evidence) {
  const canonicalTarget = typeof target === 'string'
    ? target.replace(/^win32-/, 'windows-').replace(/-x64$/, '-amd64')
    : target
  const extension = targetExtensions.get(canonicalTarget)
  if (!extension) throw new Error(`Unsupported Clash kernel target: ${target}`)
  const version = evidence?.version
  if (typeof version !== 'string' || !/^\d+\.\d+\.\d+$/.test(version) || !Array.isArray(evidence.assets)) {
    throw new Error('Invalid Clash kernel lock evidence')
  }
  const name = `mihomo-${canonicalTarget}-v${version}.${extension}`
  const matches = evidence.assets.filter((asset) => asset?.name === name)
  const [asset] = matches
  if (matches.length !== 1 || !sha256Pattern.test(asset.archiveSha256) ||
      !sha256Pattern.test(asset.productSha256) || asset.archiveSha256 !== asset.officialPageDigest ||
      !Number.isSafeInteger(asset.archiveBytes) || asset.archiveBytes <= 0) {
    throw new Error(`Missing or invalid Clash kernel lock for ${name}`)
  }
  return {
    target: canonicalTarget, version, name, archiveSha256: asset.archiveSha256,
    binarySha256: asset.productSha256, archiveBytes: asset.archiveBytes,
  }
}

export function verifyClashKernelArchive(asset, bytes) {
  if (bytes.length !== asset.archiveBytes ||
      createHash('sha256').update(bytes).digest('hex') !== asset.archiveSha256) {
    throw new Error(`Clash kernel archive does not match the lock: ${asset.name}`)
  }
}

export function stageClashKernel(target, resourcesDir) {
  const root = fileURLToPath(new URL('../', import.meta.url))
  const evidencePath = path.join(root, 'docs/evidence/m2/mihomo-v1.19.14-lock-verification.json')
  const archiveDirectory = path.join(root, 'clash-kernel', 'archives')
  const asset = selectClashKernelAsset(target, JSON.parse(readFileSync(evidencePath, 'utf8')))
  const filename = path.join(archiveDirectory, asset.name)
  if (!lstatSync(filename, { throwIfNoEntry: false })?.isFile()) {
    throw new Error(`Place the locked archive in ${filename} before packaging`)
  }
  const bytes = readFileSync(filename)
  verifyClashKernelArchive(asset, bytes)

  const destination = path.join(resourcesDir, 'clash-kernel')
  mkdirSync(destination)
  writeFileSync(path.join(destination, asset.name), bytes, { flag: 'wx' })
  writeFileSync(path.join(destination, 'manifest.json'), `${JSON.stringify(asset, null, 2)}\n`, { flag: 'wx' })
  return asset
}

if (import.meta.url.startsWith('file:') && process.argv[1] &&
    path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [target, resourcesDir, ...extra] = process.argv.slice(2)
  try {
    if (!target || !resourcesDir || extra.length) {
      throw new Error('Usage: node scripts/stage_clash_kernel.mjs <os-arch> <existing resources directory>')
    }
    const asset = stageClashKernel(target, resourcesDir)
    console.log(`${asset.target}: ${asset.name} ${asset.archiveSha256}`)
  } catch (error) {
    console.error(error.message)
    process.exitCode = 1
  }
}
