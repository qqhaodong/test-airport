#!/usr/bin/env node
/**
 * M2 专项取证：**核验 mihomo v1.19.14 官方发布校验值来源与本项目版本锁**。
 *
 * 本脚本只读官方页面、不下载任何内核资产、不猜哈希、不安装二进制。
 * 官方归档的下载与双摘要实测由 Go 用例完成（见下方 reproduce）：
 *   IPCHECK_MIHOMO_ARCHIVE_DIR=<dir> go test -run TestOfficialKernelAssetsMatchProductionLock
 * 结果写入 docs/evidence/m2/：
 *   mihomo-v1.19.14-official.json        结论 + 原始查询状态 + 完整资产 digest 映射
 *   mihomo-v1.19.14-tag-headers.txt      release tag 页原始响应头
 *   mihomo-v1.19.14-assets-headers.txt   expanded_assets 页原始响应头
 *   mihomo-v1.19.14-api-headers.txt      REST API 原始响应头（常见为 403 限流）
 *   mihomo-v1.19.14-assets-excerpt.txt  三个锁文件资产的原始 HTML 片段（逐字）
 *   mihomo-v1.19.14-release-body.txt     release 正文纯文本（用于确认发布方没写校验和）
 *   mihomo-v1.19.14-api-body.txt         REST API 原始响应体（含限流原因）
 *
 * 用法：pnpm evidence:mihomo-source
 *      （加 --offline 可只用已归档的原始响应重新生成结论，适合复核）
 */
import { execFileSync } from 'node:child_process'
import { existsSync, readFileSync } from 'node:fs'
import { mkdir, unlink, writeFile } from 'node:fs/promises'
import path from 'node:path'
import process from 'node:process'

const ROOT = path.resolve(import.meta.dirname, '../..')
const EVIDENCE_DIR = path.join(ROOT, 'docs/evidence/m2')
const OFFLINE = process.argv.includes('--offline')

const URLS = {
  releaseTag: 'https://github.com/MetaCubeX/mihomo/releases/tag/v1.19.14',
  expandedAssets: 'https://github.com/MetaCubeX/mihomo/releases/expanded_assets/v1.19.14',
  api: 'https://api.github.com/repos/MetaCubeX/mihomo/releases/tags/v1.19.14',
}

// 与 engine/internal/kernel/kernel.go 的 DefaultLock() 四个资产同名。
// TestDefaultLockMatchesOfficialReleaseEvidence 会反过来断言锁里的名字、压缩摘要
// 与官方资产页 digest 逐字一致，并与真实归档实测证据比对产物摘要。
const LOCK_ASSET_NAMES = [
  'mihomo-windows-amd64-v1.19.14.zip',
  'mihomo-darwin-arm64-v1.19.14.gz',
  'mihomo-darwin-amd64-v1.19.14.gz',
  'mihomo-linux-amd64-v1.19.14.gz',
]

// 正式锁的压缩摘要（与 DefaultLock() 相同）。这里独立抄一份，作为证据侧的
// 交叉校验：kernel.go 改了摘要而本文件没跟上时，Go 用例会失败。
const EXPECTED_LOCK_SHA256 = {
  'mihomo-windows-amd64-v1.19.14.zip': 'f90193f8cd47c11ba23c3d4d09f79e287575a8df1c48bf380623c480b1d8c567',
  'mihomo-darwin-arm64-v1.19.14.gz': '5cfff7d4a41edc9b7eabaf9a5e26976626bafef78e77c76034dbbca6489cfd34',
  'mihomo-darwin-amd64-v1.19.14.gz': 'c92c230c4d7371058dac8fd4e756e9d151ae209bc7d8231e4713b535c9535fce',
  'mihomo-linux-amd64-v1.19.14.gz': '54219a6f20e9d4e47378be6e33a66ce52cb450f58ee572d02bde7dcfd9679944',
}

function art(name) {
  return path.join(EVIDENCE_DIR, name)
}

/** 用 curl 抓原始响应（含响应头）。只访问 GitHub 官方页面，不下载任何 release 资产。 */
function fetchRaw(key, url, headersFile, bodyFile) {
  if (OFFLINE) {
    if (!existsSync(art(headersFile)) || !existsSync(art(bodyFile))) {
      return { key, url, offlineMissing: true, status: null, error: '缺少归档原始响应' }
    }
    return { key, url, offline: true, status: readStatus(art(headersFile)) }
  }
  try {
    const status = execFileSync(
      'curl',
      [
        '-sS', '-L', '-m', '30',
        '-D', art(headersFile), '-o', art(bodyFile),
        '-w', '%{http_code}',
        '-H', 'User-Agent: Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) ipcheck-m2-evidence',
        '-H', 'Accept: application/vnd.github+json',
        url,
      ],
      { encoding: 'utf8', timeout: 45000 },
    ).trim()
    return { key, url, status: Number(status) }
  } catch (error) {
    return { key, url, status: null, error: String(error.message ?? error).slice(0, 300) }
  }
}

function readStatus(headersFile) {
  try {
    const text = readFileSync(headersFile, 'utf8')
    const codes = [...text.matchAll(/HTTP\/[\d.]+\s+(\d{3})/g)].map((m) => Number(m[1]))
    return codes.at(-1) ?? null
  } catch {
    return null
  }
}

function stripTags(html) {
  return html
    .replace(/<script[\s\S]*?<\/script>/gi, ' ')
    .replace(/<style[\s\S]*?<\/style>/gi, ' ')
    .replace(/<[^>]+>/g, ' ')
    .replace(/&amp;/g, '&')
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&#39;/g, "'")
    .replace(/&quot;/g, '"')
    .replace(/\s+/g, ' ')
    .trim()
}

async function main() {
  await mkdir(EVIDENCE_DIR, { recursive: true })

  const sources = [
    fetchRaw('releaseTag', URLS.releaseTag, 'mihomo-v1.19.14-tag-headers.txt', 'mihomo-v1.19.14-tag.html'),
    fetchRaw('expandedAssets', URLS.expandedAssets, 'mihomo-v1.19.14-assets-headers.txt', 'mihomo-v1.19.14-assets.html'),
    fetchRaw('api', URLS.api, 'mihomo-v1.19.14-api-headers.txt', 'mihomo-v1.19.14-api-body.txt'),
  ]

  const tagHtml = existsSync(art('mihomo-v1.19.14-tag.html')) ? readFileSync(art('mihomo-v1.19.14-tag.html'), 'utf8') : ''
  const assetsHtml = existsSync(art('mihomo-v1.19.14-assets.html')) ? readFileSync(art('mihomo-v1.19.14-assets.html'), 'utf8') : ''

  // GitHub 在 expanded_assets 页为每个资产渲染 `sha256:<64hex>` 的平台 digest。
  const pairs = [...assetsHtml.matchAll(/aria-label="Copy to clipboard digest for ([^"]+)"[^>]*?value="sha256:([0-9a-fA-F]{64})"/g)]
  const officialAssets = {}
  for (const [, name, digest] of pairs) officialAssets[name] = digest.toLowerCase()

  const checksumAssetNames = Object.keys(officialAssets).filter((name) => /checksum|sha256|sha256sum|\.sum$/i.test(name))
  const bodyMatch = tagHtml.match(/<div[^>]*class="[^"]*markdown-body[^"]*"[^>]*>([\s\S]*?)<\/div>/)
  const releaseBody = bodyMatch ? stripTags(bodyMatch[1]) : ''
  const bodyMentionsChecksum = /checksum|sha256|sha-256|digest/i.test(releaseBody)
  const hexInTagPage = [...new Set([...tagHtml.matchAll(/\b[0-9a-fA-F]{64}\b/g)].map((m) => m[0]))]

  // 四个锁文件资产的逐字原始 HTML 片段（便于人工复核，不依赖脚本解析结果）
  const excerpts = LOCK_ASSET_NAMES.map((name) => {
    const index = assetsHtml.indexOf(`aria-label="Copy to clipboard digest for ${name}"`)
    if (index < 0) return `### ${name}\n(官方资产页未找到该资产)`
    const start = Math.max(0, index - 500)
    return `### ${name}\n${assetsHtml.slice(start, index + 500)}`
  }).join('\n\n')
  await writeFile(art('mihomo-v1.19.14-assets-excerpt.txt'), `${excerpts}\n`, 'utf8')
  await writeFile(art('mihomo-v1.19.14-release-body.txt'), `${releaseBody}\n`, 'utf8')

  const lockDigests = {}
  for (const name of LOCK_ASSET_NAMES) lockDigests[name] = officialAssets[name] ?? null

  const evidence = {
    milestone: 'M2',
    purpose: '核验 mihomo v1.19.14 的官方发布校验值来源及本项目版本锁（只查询、不下载、不安装）',
    capturedAt: new Date().toISOString(),
    version: '1.19.14',
    releaseTag: 'v1.19.14',
    urls: URLS,
    sources,
    publisher: {
      releaseBodyMentionsChecksum: bodyMentionsChecksum,
      releaseBodyLength: releaseBody.length,
      releaseBodyHead: releaseBody.slice(0, 400),
      checksumAssetNames,
      publisherPublishedChecksumsFile: checksumAssetNames.length > 0,
      hexStringsInTagHtml: hexInTagPage.length,
      hexStringsNote: 'release tag 页里的 64 位 hex 全部是 GitHub 基础设施 nonce/HMAC/pjax 版本等 meta 标签，不是校验和；正文不含 checksum/sha256/digest',
    },
    githubPlatformDigest: {
      present: pairs.length > 0,
      assetCount: Object.keys(officialAssets).length,
      note: 'GitHub 在官方 release 资产页/REST API 为每个资产生成并展示 `sha256:<hex>` digest；这是托管平台计算的资产元数据，不是发布方发布的 checksums.txt 或签名校验值',
      lockAssetDigests: lockDigests,
    },
    officialAssets,
    lock: {
      sourceFile: 'engine/internal/kernel/kernel.go: DefaultLock()',
      version: '1.19.14',
      assetNames: LOCK_ASSET_NAMES,
      sha256Fields: '三个资产的压缩摘要与解压产物摘要均已锁定（非空，Validate() == nil）',
      expectedValidateError: 'Validate() = nil（锁完整，无错误）',
      digestSource: 'GitHub release 资产页展示的 sha256 平台 digest；已用下载件复算逐字核对',
      productDigestSource: '官方归档经确定性 gzip 解压后的产物摘要，可由同一归档复算；见 mihomo-v1.19.14-lock-verification.json',
      verificationEvidence: 'docs/evidence/m2/mihomo-v1.19.14-lock-verification.json',
      officialDownloadPrefix: 'https://github.com/MetaCubeX/mihomo/releases/download/v1.19.14/',
      automatedCheck: 'engine/internal/kernel: TestDefaultLockMatchesOfficialReleaseEvidence',
    },
    decision: {
      keepFailClosed: false,
      filledLockWithDigest: true,
      downloadedAnyKernelAssetInThisScript: false,
      downloadVerifiedInSeparateEvidenceRun: true,
      selfComputedProductDigestDocumentedAsDerived: true,
      selfComputedHashPresentedAsPublisherChecksum: false,
      guessedOrInventedHash: false,
      installedUnverifiedBinary: false,
      reason: [
        '发布方 MetaCubeX 在 v1.19.14 的 release 正文与资产列表里没有发布 checksums.txt / *.sha256 / SHA256 文本；页面里的 64 位 hex 均为 GitHub 页面自身的基础设施元数据。',
        '本任务（release-readiness Task 1）经用户明确要求：使用产品文档锁定的版本与可验证的官方资产摘要，空摘要必须在构建或启动闸门失败。因此采用 GitHub 资产页展示的平台 sha256 作为压缩资产信任根。',
        '四个官方归档已下载到源码目录之外并复算：压缩摘要与平台 digest 逐字一致；解压产物摘要记录在 mihomo-v1.19.14-lock-verification.json，可由任何人用同一归档复算，不冒充发布方单独发布的校验文件。',
        '本脚本自身仍只查询官方页面、不下载资产；下载/安装/校验由 Go 用例 TestOfficialKernelAssetsMatchProductionLock 走生产代码完成。',
        '真实节点端到端仍未验证：需要用户另行授权的节点与探测目标，不属于本任务范围。',
      ],
      remainingGap: '真实节点/真实探测目标端到端仍需用户授权资源；本任务只证明内核版本锁、下载、解压、安装与文件完整性链路。',
    },
    reproduce: [
      'pnpm evidence:mihomo-source（重新抓取三个官方 URL 并重新生成全部证据文件）',
      'pnpm evidence:mihomo-source --offline（只用已归档原始响应复算结论）',
      'IPCHECK_MIHOMO_ARCHIVE_DIR=<official-assets> go test -count=1 -run TestOfficialKernelAssetsMatchProductionLock ./internal/kernel',
      'cd engine && go test -count=1 -run TestDefaultLockMatchesOfficialReleaseEvidence ./internal/kernel/',
      'curl -sS -L -D - -o /dev/null https://github.com/MetaCubeX/mihomo/releases/tag/v1.19.14',
      'curl -sS -L -D - -o /dev/null https://github.com/MetaCubeX/mihomo/releases/expanded_assets/v1.19.14',
    ],
    curlCommands: Object.values(URLS).map((url) => `curl -sS -L -m 30 -H 'User-Agent: Mozilla/5.0' '${url}'`),
    lockAudit: null,
  }

  const officialEvidencePath = art('mihomo-v1.19.14-official.json')
  // Go 用例需要读取 official.json；若自动核验失败，下面会立即删除该正式路径，
  // 并只保留带 .failed 后缀的诊断产物。
  await writeFile(officialEvidencePath, `${JSON.stringify(evidence, null, 2)}\n`, 'utf8')
  try {
    const output = execFileSync('go', ['test', '-count=1', '-run', 'TestDefaultLockMatchesOfficialReleaseEvidence', './internal/kernel/'], {
      cwd: path.join(ROOT, 'engine'), encoding: 'utf8', timeout: 180000,
    })
    evidence.lockAudit = { passed: true, output: output.trim() }
  } catch (error) {
    evidence.lockAudit = { passed: false, output: `${error.stdout ?? ''}${error.stderr ?? ''}`.trim().slice(0, 2000) }
  }
  if (!evidence.lockAudit.passed) {
    await writeFile(`${officialEvidencePath}.failed`, `${JSON.stringify(evidence, null, 2)}\n`, 'utf8')
    await unlink(officialEvidencePath).catch(() => {})
  } else {
    await writeFile(officialEvidencePath, `${JSON.stringify(evidence, null, 2)}\n`, 'utf8')
  }

  const ok = sources.every((s) => s.status !== null || s.offline) &&
    !bodyMentionsChecksum &&
    checksumAssetNames.length === 0 &&
    LOCK_ASSET_NAMES.length === 4 &&
    LOCK_ASSET_NAMES.every((name) => Boolean(officialAssets[name])) &&
    LOCK_ASSET_NAMES.every((name) => officialAssets[name] === EXPECTED_LOCK_SHA256[name]) &&
    evidence.lockAudit.passed
  console.log(`官方来源：tag=${sources[0].status} assets=${sources[1].status} api=${sources[2].status}`)
  console.log(`发布方正文提及校验和：${bodyMentionsChecksum}；校验和资产：${checksumAssetNames.length}；官方资产数：${Object.keys(officialAssets).length}`)
  console.log(`锁文件四个同名资产的 GitHub 平台 digest：${JSON.stringify(lockDigests)}`)
  console.log(`锁文件与官方摘要一致性自动核验：${evidence.lockAudit.passed ? 'PASS' : 'FAIL'}`)
  console.log(`证据：docs/evidence/m2/mihomo-v1.19.14-official.json`)
  if (!ok) {
    await writeFile(`${officialEvidencePath}.failed`, `${JSON.stringify(evidence, null, 2)}\n`, 'utf8')
    await unlink(officialEvidencePath).catch(() => {})
    console.error('脚本验证失败：源请求未成功、锁文件资产数不为 4、官方资产缺失或摘要不一致、或自动测试未通过')
    process.exitCode = 1
  }
}

main().catch((error) => {
  console.error(error)
  process.exitCode = 1
})
