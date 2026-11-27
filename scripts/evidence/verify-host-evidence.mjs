#!/usr/bin/env node
/**
 * 校验「宿主独立复测」用的源与当前产品源是否一致。
 *
 * Codex 在非受限宿主对一份项目外干净副本做了默认安全启动复测，并导出了
 * `source-sha256.json`（该副本 82 个源文件的 SHA256）。本脚本只做一件事：
 * 用当前产品 root 重新计算同一批文件的 SHA256 并逐条比对，输出
 * `docs/evidence/m0gate-host/hash-match.json`。
 *
 * 运行：node scripts/evidence/verify-host-evidence.mjs
 * 前置：docs/evidence/m0gate-host/source-sha256.json 已由导出证据复制而来。
 */
import { createHash } from 'node:crypto'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const hostDir = path.join(root, 'docs', 'evidence', 'm0gate-host')
const sourceHashesPath = path.join(hostDir, 'source-sha256.json')
const outPath = path.join(hostDir, 'hash-match.json')

if (!existsSync(sourceHashesPath)) {
  console.error(`[verify] 缺少 ${path.relative(root, sourceHashesPath)}`)
  process.exit(1)
}

const expected = JSON.parse(readFileSync(sourceHashesPath, 'utf8'))
const results = []
let matched = 0
let mismatched = 0
let missing = 0

for (const [relativePath, expectedHash] of Object.entries(expected)) {
  const absolute = path.join(root, relativePath)
  if (!existsSync(absolute)) {
    missing += 1
    results.push({ path: relativePath, status: 'missing', expected: expectedHash })
    continue
  }
  const actual = createHash('sha256').update(readFileSync(absolute)).digest('hex')
  if (actual === expectedHash) {
    matched += 1
    results.push({ path: relativePath, status: 'match', sha256: actual })
  } else {
    mismatched += 1
    results.push({ path: relativePath, status: 'mismatch', expected: expectedHash, actual })
  }
}

const report = {
  checkedAt: new Date().toISOString(),
  productRoot: root,
  total: results.length,
  matched,
  mismatched,
  missing,
  conclusion:
    mismatched === 0 && missing === 0
      ? '当前产品源与宿主复测副本逐文件一致，宿主证据可用于当前源'
      : '存在差异：宿主证据只对匹配的那部分文件有效，差异文件需重新独立复测',
  files: results,
}

writeFileSync(outPath, `${JSON.stringify(report, null, 2)}\n`)
process.stdout.write(
  `[verify] total=${report.total} matched=${matched} mismatched=${mismatched} missing=${missing}\n`,
)
process.stdout.write(`[verify] ${report.conclusion}\n`)
process.stdout.write(`[verify] 输出：${path.relative(root, outPath)}\n`)
if (mismatched > 0) process.exitCode = 2
