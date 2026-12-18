#!/usr/bin/env node
/**
 * Task 10 attempt3（Qoder revise 两项 P1）——qa_package 显式集成阶段。
 *
 * 背景（修复目标）：
 * 1. 此前 scripts/qa_package.test.mjs 在 `pnpm test` 中直接 spawn 真实打包
 *    脚本，把 build/qa/smoke-evidence/qa-package-results.json 从真实汇总
 *    覆盖成单条测试结果，并重建 build/qa/IPCheck-qa-darwin-amd64.app。
 * 2. 该测试要求 frontend/dist、desktop/dist 已存在，而官方门禁顺序是
 *    `pnpm test` 先于 `pnpm build`——干净检出上 `pnpm test` 不可复现。
 *
 * 修复方式：
 * - `pnpm test` 不再运行任何真实打包（qa_package.test.mjs 已移除，纯函数
 *   覆盖保留在 scripts/lib/qa_package_lib.test.mjs 等处）。
 * - 本脚本是把打包回归挪到 **build 之后的显式集成阶段**（pnpm qa:integration）：
 *   全部输出经 IPCHECK_QA_ROOT 重定向到临时目录，结束后用前后 sha256 证明
 *   正式 build/qa 产物与汇总证据未被改写。
 *
 * 前置：必须先运行 `pnpm build`（需要 frontend/dist、desktop/dist、
 * build/engine 缓存）；缺失即失败并给出明确指引。
 *
 * 用法：node scripts/qa_package_integration.mjs
 */
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import {
  existsSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { assertNoticeText } from './lib/qa_package_lib.mjs'

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const script = path.join(ROOT, 'scripts', 'qa_package.mjs')
const officialQaDir = path.join(ROOT, 'build', 'qa')

let failures = 0
let total = 0
function check(name, pass, detail = '') {
  const ok = Boolean(pass)
  total += 1
  if (!ok) failures += 1
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? ` — ${detail}` : ''}`)
}

const sha256Of = (file) =>
  createHash('sha256').update(readFileSync(file)).digest('hex')

/** 正式产物快照：存在的文件记哈希，不存在的记缺失（结束后逐一复核）。 */
function snapshotOfficial() {
  const targets = [
    { label: '正式汇总 qa-package-results.json', file: path.join(officialQaDir, 'smoke-evidence', 'qa-package-results.json') },
    { label: '正式 amd64 bundle 引擎', file: path.join(officialQaDir, 'IPCheck-qa-darwin-amd64.app', 'Contents', 'Resources', 'engine', 'ipcheck-engine') },
    { label: '正式 amd64 bundle 清单', file: path.join(officialQaDir, 'IPCheck-qa-darwin-amd64.app', 'Contents', 'Resources', 'qa-manifest.json') },
    { label: '正式 arm64 bundle 引擎', file: path.join(officialQaDir, 'IPCheck-qa-darwin-arm64.app', 'Contents', 'Resources', 'engine', 'ipcheck-engine') },
  ]
  return targets.map(({ label, file }) => ({
    label,
    file,
    existed: existsSync(file),
    sha: existsSync(file) ? sha256Of(file) : '',
  }))
}

function verifyUnchanged(snapshot) {
  for (const { label, file, existed, sha } of snapshot) {
    if (!existed) {
      check(`正式产物未被集成测试创建：${label}`, !existsSync(file))
      continue
    }
    const nowExists = existsSync(file)
    const nowSha = nowExists ? sha256Of(file) : ''
    check(`正式产物字节未被集成测试改写：${label}`, nowExists && nowSha === sha)
  }
}

function stagingLeftoversIn(qaDir) {
  try {
    return readdirSync(qaDir)
      .filter((name) => name.startsWith('.staging-'))
      .join(',')
  } catch {
    return ''
  }
}

/** 前置：集成阶段依赖构建产物（属于 build 之后的门禁）。 */
function requireBuildArtifacts() {
  const missing = [
    path.join(ROOT, 'frontend', 'dist'),
    path.join(ROOT, 'desktop', 'dist'),
    path.join(ROOT, 'desktop', 'package.json'),
  ].filter((p) => !existsSync(p))
  if (missing.length > 0) {
    console.error(
      `[qa-integration] 缺少构建产物：${missing.join(', ')}\n` +
        '[qa-integration] 本脚本是 build 之后的显式集成阶段：请先运行 pnpm build 再运行 pnpm qa:integration。',
    )
    process.exit(1)
  }
}

async function main() {
  requireBuildArtifacts()
  const snapshot = snapshotOfficial()

  // 输出全部隔离到临时 QA 根目录（临时目录用完即删）。
  const tempRoot = mkdtempSync(path.join(os.tmpdir(), 'ipcheck-qa-integration-'))
  const tempQaDir = path.join(tempRoot, 'build', 'qa')
  const amd64Bundle = path.join(tempQaDir, 'IPCheck-qa-darwin-amd64.app')
  try {
    // 场景 1：正常 amd64 打包进临时根（幂等，可重复运行）。
    const build = spawnSync('node', [script, '--arch', 'amd64', '--skip-smoke'], {
      cwd: ROOT,
      encoding: 'utf8',
      timeout: 240_000,
      env: { ...process.env, IPCHECK_QA_ROOT: tempRoot },
    })
    check('集成：amd64 打包（临时根）退出码 0', build.status === 0, `exit=${build.status}`)
    check(
      '集成：临时根 bundle 结构完整（app package.json 就位）',
      existsSync(path.join(amd64Bundle, 'Contents', 'Resources', 'app', 'package.json')),
    )
    const engineSha = existsSync(path.join(amd64Bundle, 'Contents', 'Resources', 'engine', 'ipcheck-engine'))
      ? sha256Of(path.join(amd64Bundle, 'Contents', 'Resources', 'engine', 'ipcheck-engine'))
      : ''
    check('集成：临时根 bundle 引擎存在', engineSha !== '')
    const appIcon = path.join(amd64Bundle, 'Contents', 'Resources', 'icon.icns')
    check(
      '集成：amd64 bundle 使用项目图标',
      existsSync(appIcon) &&
        sha256Of(appIcon) === sha256Of(path.join(ROOT, 'desktop', 'assets', 'icon.icns')) &&
        /<key>CFBundleIconFile<\/key>\s*<string>icon\.icns<\/string>/.test(
          readFileSync(path.join(amd64Bundle, 'Contents', 'Info.plist'), 'utf8'),
        ),
    )
    check(
      '集成：amd64 bundle 包含匹配的 Dock 图标资源',
      existsSync(path.join(amd64Bundle, 'Contents', 'Resources', 'icon.png')) &&
        sha256Of(path.join(amd64Bundle, 'Contents', 'Resources', 'icon.png')) ===
          sha256Of(path.join(ROOT, 'desktop', 'assets', 'icon.png')),
    )
    const stubRuntime = path.join(tempRoot, 'External Electron')
    writeFileSync(stubRuntime, '#!/bin/sh\nprintf "%s\\n" "$IPCHECK_QA_RESOURCES" "$1"\n', {
      mode: 0o755,
    })
    const launch = spawnSync(path.join(amd64Bundle, 'Contents', 'MacOS', 'IPCheck'), [], {
      encoding: 'utf8',
      timeout: 5000,
      env: { ...process.env, IPCHECK_QA_ELECTRON: stubRuntime },
    })
    const bundleResources = path.join(amd64Bundle, 'Contents', 'Resources')
    check(
      '集成：amd64 启动器将 bundle 资源目录与 app 传给外置 Electron',
      launch.status === 0 &&
        launch.stdout === `${bundleResources}\n${path.join(bundleResources, 'app')}\n` &&
        existsSync(path.join(bundleResources, 'frontend', 'index.html')) &&
        !existsSync(path.join(bundleResources, 'frontend', 'dist', 'index.html')),
    )

    // 产物内 NOTICE 真实文本断言（非硬编码）。
    let noticeError = ''
    try {
      assertNoticeText(
        readFileSync(path.join(amd64Bundle, 'Contents', 'Resources', 'RUNTIME-NOTICE.txt'), 'utf8'),
      )
    } catch (error) {
      noticeError = String(error)
    }
    check('集成：临时根 bundle RUNTIME-NOTICE 通过 assertNoticeText', noticeError === '', noticeError)

    // 场景 2：注入失败后无半成品且原产物保留（staging + 原子替换回归）。
    const failed = spawnSync(
      'node',
      [script, '--arch', 'amd64', '--skip-smoke'],
      {
        cwd: ROOT,
        encoding: 'utf8',
        timeout: 240_000,
        env: { ...process.env, IPCHECK_QA_ROOT: tempRoot, QA_PACKAGE_FAIL_AT: 'resources' },
      },
    )
    check('集成：注入失败退出码非 0', failed.status !== 0, `exit=${failed.status}`)
    check('集成：失败原因可定位（stderr 含注入失败）', (failed.stderr ?? '').includes('注入的失败'))
    check(
      '集成：原产物保留（引擎字节不变）',
      engineSha !== '' &&
        existsSync(path.join(amd64Bundle, 'Contents', 'Resources', 'engine', 'ipcheck-engine')) &&
        sha256Of(path.join(amd64Bundle, 'Contents', 'Resources', 'engine', 'ipcheck-engine')) === engineSha,
    )
    check(
      '集成：无 staging 半成品残留（临时根）',
      stagingLeftoversIn(tempQaDir) === '',
      stagingLeftoversIn(tempQaDir),
    )
    check(
      '集成：证据汇总写在临时根（不在正式 build/qa/smoke-evidence）',
      existsSync(path.join(tempQaDir, 'smoke-evidence', 'qa-package-results.json')),
    )

    // 污染证明：正式 build/qa 产物与汇总前后哈希逐一比对。
    verifyUnchanged(snapshot)
  } finally {
    rmSync(tempRoot, { recursive: true, force: true })
  }

  console.log(`\n[qa-integration] 汇总：${total - failures}/${total} 通过，失败 ${failures}`)
  console.log('[qa-integration] 输出隔离：临时 QA 根目录已删除；正式 build/qa 未被改写（哈希比对见上）。')
  if (failures > 0) process.exitCode = 1
}

main().catch((error) => {
  console.error('[qa-integration] 执行失败:', error)
  process.exitCode = 1
})
