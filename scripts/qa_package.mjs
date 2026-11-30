#!/usr/bin/env node
/**
 * Task 10（macos-packaging-mapping）：本地 QA 安装产物打包与冒烟。
 *
 * 产出（build/ 下，不签名 / 不公证 / 不上传 / 不发布）：
 *   build/qa/IPCheck-qa-darwin-arm64.app
 *     —— 完整自包含 bundle：Electron 运行时（本机 arm64 副本，bundle 标识改为
 *        IPCheck 以触发 app.isPackaged）+ Resources/{app,frontend,engine}。
 *   build/qa/IPCheck-qa-darwin-amd64.app
 *     —— 同构 bundle，但**不嵌入 x64 Electron 运行时**：本仓库只能离线获得
 *        darwin-arm64 运行时（electron 缓存），不为打包引入网络下载。启动器
 *        优先使用 bundle 内运行时，其次 IPCHECK_QA_ELECTRON 环境变量，都没有
 *        则退出码 3 并给出明确指引；RUNTIME-NOTICE.txt 记录该限制。
 *
 * 冒烟（--smoke，默认开启）：
 *   - arm64：把 .app 复制到 build/qa/installed/（模拟安装），真实启动
 *     Contents/MacOS/IPCheck，走主进程既有的 IPCHECK_SMOKE 链路（多页截图 +
 *     JSON 摘要 + 主动退出），断言退出码 0、引擎/窗口无残留进程。
 *   - amd64：结构冒烟（Info.plist / 启动器 / 引擎 Mach-O x86_64 / 清单自洽），
 *     并如实记录「x64 真实启动冒烟需 Intel Mac 或 x64 运行时，本机未执行」。
 *
 * 证据输出：QA_EVIDENCE_DIR（缺省 build/qa/smoke-evidence）。**从不写
 * docs/evidence**——官方验收用 A7_EVIDENCE_DIR 等环境变量把生成输出指向
 * 项目外，避免改变工作区已跟踪文件的字节。
 *
 * 输出根目录重定向（Task 10 attempt3 P1）：IPCHECK_QA_ROOT=<dir> 把全部
 * QA 输出（bundle、installed/、smoke-user-data、证据目录）整体改写到 <dir>/
 * build/qa 下。打包测试/集成阶段用临时根目录运行，保证不触碰正式
 * build/qa 产物与汇总证据；不设置时行为与之前完全一致。
 *
 * 未签名限制：产物不做 codesign / notarize，首次启动可能被 Gatekeeper 拦截
 * （右键打开或 `xattr -cr` 绕过）；这只影响分发，不影响本机 QA。
 *
 * 用法：node scripts/qa_package.mjs [--arch arm64|amd64|both] [--skip-smoke]
 */
import { spawn, spawnSync } from 'node:child_process'
import {
  chmodSync,
  cpSync,
  existsSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  renameSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs'
import { createHash } from 'node:crypto'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import {
  assertNoticeText,
  machoArchMatches,
  parseArchArgs,
} from './lib/qa_package_lib.mjs'

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
// IPCHECK_QA_ROOT：QA 输出根目录重定向（测试/集成隔离用）；缺省即仓库根。
const QA_ROOT = process.env.IPCHECK_QA_ROOT ? path.resolve(process.env.IPCHECK_QA_ROOT) : ROOT
const QA_DIR = path.join(QA_ROOT, 'build', 'qa')
const FRONTEND_DIST = path.join(ROOT, 'frontend', 'dist')
const DESKTOP_DIST = path.join(ROOT, 'desktop', 'dist')
const DESKTOP_PACKAGE_JSON = path.join(ROOT, 'desktop', 'package.json')
const APP_ICON = path.join(ROOT, 'desktop', 'assets', 'icon.icns')
const ELECTRON_APP = path.join(ROOT, 'desktop', 'node_modules', 'electron', 'dist', 'Electron.app')
const APP_VERSION = '0.1.0'

const args = process.argv.slice(2)
// Task 10 attempt2：--arch 空格/等号双形式显式解析，未知值/缺参直接报错
// （此前空格形式被静默当作 both，单架构打包意图落空）。
let archArg
try {
  archArg = parseArchArgs(args)
} catch (error) {
  console.error(`[qa] ${error.message}`)
  process.exit(1)
}
const skipSmoke = args.includes('--skip-smoke')
const archs = archArg === 'both' ? ['arm64', 'amd64'] : [archArg]

const iconGeneration = spawnSync(process.execPath, [path.join(ROOT, 'scripts', 'generate_icons.mjs')], {
  cwd: ROOT,
  stdio: 'inherit',
})
if (iconGeneration.status !== 0) {
  console.error('[qa] 应用图标生成失败，停止打包')
  process.exit(iconGeneration.status ?? 1)
}

let failures = 0
const results = []
function check(name, pass, detail = '') {
  const ok = Boolean(pass)
  if (!ok) failures += 1
  results.push({ name, pass: ok, detail })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? ` — ${detail}` : ''}`)
}
function requireBuildArtifacts() {
  const missing = [
    FRONTEND_DIST,
    DESKTOP_DIST,
    DESKTOP_PACKAGE_JSON,
    APP_ICON,
    path.join(ROOT, 'desktop', 'assets', 'icon.png'),
  ].filter(
    (p) => !existsSync(p),
  )
  if (missing.length > 0) {
    console.error(`[qa] 缺少构建产物：${missing.join(', ')}\n[qa] 请先运行 pnpm build`)
    process.exit(1)
  }
}

/** file(1) 输出（-b 单行）；失败返回空串（交给 machoArchMatches fail-closed）。 */
function fileOutput(file) {
  const result = spawnSync('/usr/bin/file', ['-b', file], { encoding: 'utf8' })
  return (result.stdout ?? '').trim()
}

/**
 * 确保对应架构的引擎二进制存在且**真实架构匹配**（fail-closed）：
 * 缺失则用本地 Go 工具链交叉编译（不联网）；已存在但 file(1) 判定架构不符
 * （缓存被替换/宿主差异）则直接失败，不静默产出错架构 bundle。
 */
function ensureEngine(arch) {
  const goArch = arch === 'amd64' ? 'amd64' : 'arm64'
  const outDir = path.join(ROOT, 'build', 'engine', `darwin-${goArch}`)
  const binary = path.join(outDir, 'ipcheck-engine')
  if (!existsSync(binary)) {
    mkdirSync(outDir, { recursive: true })
    const result = spawnSync('go', ['build', '-o', binary, './cmd/ipcheck-engine'], {
      cwd: path.join(ROOT, 'engine'),
      env: { ...process.env, GOOS: 'darwin', GOARCH: goArch, CGO_ENABLED: '0' },
      stdio: 'inherit',
    })
    if (result.status !== 0) {
      throw new Error(`交叉编译 darwin-${goArch} 引擎失败`)
    }
  }
  const actual = fileOutput(binary)
  if (!machoArchMatches(actual, goArch)) {
    throw new Error(
      `引擎缓存架构不匹配（fail-closed）：${binary} 的 file 判定为「${actual}」，期望 darwin/${goArch}`,
    )
  }
  return binary
}

/** Electron 运行时主二进制的架构校验（同样 fail-closed）。 */
function ensureElectronArch(goArch) {
  const bin = path.join(ELECTRON_APP, 'Contents', 'MacOS', 'Electron')
  const actual = fileOutput(bin)
  if (!machoArchMatches(actual, goArch)) {
    throw new Error(
      `Electron 运行时架构不匹配（fail-closed）：${bin} 的 file 判定为「${actual}」，期望 darwin/${goArch}`,
    )
  }
}

function rewritePlist(plistPath, { name, identifier, executable }) {
  let plist = readFileSync(plistPath, 'utf8')
  const replace = (key, value) => {
    const pattern = new RegExp(`(<key>${key}</key>\\s*<string>)[^<]*(</string>)`)
    if (!pattern.test(plist)) throw new Error(`Info.plist 缺少 ${key}`)
    plist = plist.replace(pattern, `$1${value}$2`)
  }
  replace('CFBundleName', name)
  replace('CFBundleDisplayName', name)
  replace('CFBundleIdentifier', identifier)
  replace('CFBundleExecutable', executable)
  replace('CFBundleIconFile', 'icon.icns')
  writeFileSync(plistPath, plist)
}

/** 写一份组成清单：架构、关键文件 sha256（engine/app/frontend 都算）、来源与未签名/运行时限制。 */
function writeManifest(bundlePath, arch, engineBinary, runtime) {
  const engineGoArch = arch === 'amd64' ? 'amd64' : 'arm64'
  const sha = (file) => createHash('sha256').update(readFileSync(file)).digest('hex')
  const resDir = path.join(bundlePath, 'Contents', 'Resources')
  // 关键 app/frontend 文件摘要：可验证运行时资源没有被替换/截断。
  const keyFiles = [
    { rel: 'app/package.json', file: path.join(resDir, 'app', 'package.json') },
    { rel: 'app/dist/main/index.cjs', file: path.join(resDir, 'app', 'dist', 'main', 'index.cjs') },
    { rel: 'app/dist/preload/index.cjs', file: path.join(resDir, 'app', 'dist', 'preload', 'index.cjs') },
    { rel: 'frontend/index.html', file: path.join(resDir, 'frontend', 'index.html') },
    { rel: 'icon.icns', file: path.join(resDir, 'icon.icns') },
    { rel: 'icon.png', file: path.join(resDir, 'icon.png') },
    { rel: 'engine/ipcheck-engine', file: path.join(resDir, 'engine', 'ipcheck-engine') },
  ].map(({ rel, file }) => ({ path: rel, sha256: sha(file) }))
  const manifest = {
    task: 'Task 10 (macos-packaging-mapping) 本地 QA 安装产物',
    version: APP_VERSION,
    arch: `darwin-${engineGoArch}`,
    builtAt: new Date().toISOString(),
    signing: 'unsigned: 本地 QA 产物不做 codesign / notarize，不用于分发',
    runtime,
    composition: {
      app: ['Contents/Resources/app/package.json', 'Contents/Resources/app/dist'],
      frontend: 'Contents/Resources/frontend (frontend/dist)',
    },
    keyFiles,
    topLevelFiles: readdirSync(resDir).map((f) => path.relative(bundlePath, path.join(resDir, f))),
  }
  writeFileSync(
    path.join(resDir, 'qa-manifest.json'),
    `${JSON.stringify(manifest, null, 2)}\n`,
  )
}

const LAUNCHER = `#!/bin/bash
# IPCheck QA 启动器（仅 x64 bundle 使用；未签名）。
# arm64 bundle 的 Contents/MacOS/IPCheck 是改名后的 Electron 主二进制本身
# （isPackaged=true，自动加载 Contents/Resources/app），不经过本启动器。
# x64 bundle 不内嵌运行时：先找 bundle 内运行时（Contents/Frameworks/Electron.app，
# 供 Intel 机器放置 darwin-x64 运行时），再回退 IPCHECK_QA_ELECTRON 环境变量；
# 外部运行时可执行文件名是 Electron（isPackaged=false），必须显式传 app path。
# ELECTRON_RUN_AS_NODE 必须剔除：宿主 shell 若带它，回退运行时会以 Node 模式
# 启动（Chromium 开关报 bad option、exit 9）。
set -uo pipefail
unset ELECTRON_RUN_AS_NODE
CONTENTS="$(cd "$(dirname "$0")/.." && pwd)"
BUNDLED="$CONTENTS/Frameworks/Electron.app/Contents/MacOS/Electron"
APP_DIR="$CONTENTS/Resources/app"
ENGINE="$CONTENTS/Resources/engine/ipcheck-engine"
export IPCHECK_ENGINE_PATH="$ENGINE"
if [ -x "$BUNDLED" ]; then
  exec "$BUNDLED" "$APP_DIR" "$@"
fi
if [ -n "\${IPCHECK_QA_ELECTRON:-}" ] && [ -x "$IPCHECK_QA_ELECTRON" ]; then
  exec "$IPCHECK_QA_ELECTRON" "$APP_DIR" "$@"
fi
echo "[IPCheck QA] 未找到 Electron 运行时。" >&2
echo "[IPCheck QA] x64 bundle 不内嵌运行时：请把 darwin-x64 Electron 45.2.2 放到" >&2
echo "[IPCheck QA] Contents/Frameworks/Electron.app，或设置 IPCHECK_QA_ELECTRON（见 RUNTIME-NOTICE.txt）。" >&2
exit 3
`

/**
 * 测试钩子：QA_PACKAGE_FAIL_AT=<stage> 时在指定阶段抛错，用于回归
 * 「失败构建后无半成品且原产物保留」（scripts/qa_package.test.mjs）。
 * 生产运行不设置该变量，此函数为空操作。
 */
function failAt(stage) {
  if (process.env.QA_PACKAGE_FAIL_AT === stage) {
    throw new Error(`注入的失败（QA_PACKAGE_FAIL_AT=${stage}）`)
  }
}

/**
 * arm64：复制本机 Electron 运行时并把 bundle 标识改为 IPCheck。
 * 全程在 staging 临时目录构建，成功后原子替换最终产物；任何一步失败都清理
 * staging 半成品，上一份完整产物原样保留。可执行文件改名后 app.isPackaged=true，
 * 主进程随即按 packaged 资源定位（Resources/frontend、Resources/engine），
 * 与 smoke 的 IPCHECK_ENGINE_PATH 覆盖兼容。
 */
function packageArm64() {
  const finalPath = path.join(QA_DIR, 'IPCheck-qa-darwin-arm64.app')
  ensureElectronArch('arm64')
  const staging = path.join(QA_DIR, `.staging-arm64-${process.pid}`)
  rmSync(staging, { recursive: true, force: true })
  try {
    console.log('[qa] 复制 Electron 运行时（arm64，约 250MB）…')
    cpSync(ELECTRON_APP, staging, { recursive: true, verbatimSymlinks: true })
    failAt('copy-runtime')

    rewritePlist(path.join(staging, 'Contents', 'Info.plist'), {
      name: 'IPCheck',
      identifier: 'dev.ipcheck.qa',
      executable: 'IPCheck',
    })
    const srcBin = path.join(staging, 'Contents', 'MacOS', 'Electron')
    const dstBin = path.join(staging, 'Contents', 'MacOS', 'IPCheck')
    cpSync(srcBin, dstBin)
    chmodSync(dstBin, 0o755)
    rmSync(srcBin, { force: true })
    failAt('rename-binary')

    const res = path.join(staging, 'Contents', 'Resources')
    cpSync(APP_ICON, path.join(res, 'icon.icns'))
    cpSync(path.join(ROOT, 'desktop', 'assets', 'icon.png'), path.join(res, 'icon.png'))
    cpSync(DESKTOP_PACKAGE_JSON, path.join(res, 'app', 'package.json'), { force: true })
    cpSync(DESKTOP_DIST, path.join(res, 'app', 'dist'), { recursive: true })
    cpSync(FRONTEND_DIST, path.join(res, 'frontend'), { recursive: true })
    failAt('resources')
    const engine = ensureEngine('arm64')
    mkdirSync(path.join(res, 'engine'), { recursive: true })
    const armEngine = path.join(res, 'engine', 'ipcheck-engine')
    cpSync(engine, armEngine, { force: true })
    chmodSync(armEngine, 0o755)
    writeManifest(staging, 'arm64', armEngine, {
      embedded: 'node_modules/electron darwin-arm64 运行时副本（electron 45.2.2，file(1) 架构已校验）',
      note: '运行时来自仓库既有依赖缓存，未联网下载新运行时',
    })

    // 原子替换：staging 完整构建成功后才动最终产物；rename 不能覆盖非空目录，
    // 先把旧产物移到备份名，rename 成功后删除备份；rename 失败则还回旧产物。
    const backup = `${finalPath}.old-${process.pid}`
    rmSync(backup, { recursive: true, force: true })
    if (existsSync(finalPath)) renameSync(finalPath, backup)
    try {
      renameSync(staging, finalPath)
    } catch (error) {
      if (existsSync(backup)) renameSync(backup, finalPath)
      rmSync(staging, { recursive: true, force: true })
      throw error
    }
    rmSync(backup, { recursive: true, force: true })
  } catch (error) {
    rmSync(staging, { recursive: true, force: true })
    throw error
  }
  return finalPath
}

/** amd64：同构 bundle，不嵌运行时（离线限制），启动器回退 + RUNTIME-NOTICE。 */
/**
 * amd64：同构 bundle，不嵌运行时（离线限制），启动器回退 + RUNTIME-NOTICE。
 * 同样 staging 构建 + 原子替换 + 失败清理。
 */
function packageAmd64() {
  const finalPath = path.join(QA_DIR, 'IPCheck-qa-darwin-amd64.app')
  const staging = path.join(QA_DIR, `.staging-amd64-${process.pid}`)
  rmSync(staging, { recursive: true, force: true })
  try {
    const contents = path.join(staging, 'Contents')
    mkdirSync(path.join(contents, 'MacOS'), { recursive: true })
    mkdirSync(path.join(contents, 'Resources', 'app', 'dist'), { recursive: true })
    mkdirSync(path.join(contents, 'Resources', 'frontend'), { recursive: true })
    mkdirSync(path.join(contents, 'Resources', 'engine'), { recursive: true })

    writeFileSync(
      path.join(contents, 'Info.plist'),
      `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key>
	<string>IPCheck</string>
	<key>CFBundleDisplayName</key>
	<string>IPCheck</string>
	<key>CFBundleIdentifier</key>
	<string>dev.ipcheck.qa</string>
	<key>CFBundleVersion</key>
	<string>${APP_VERSION}</string>
	<key>CFBundleShortVersionString</key>
	<string>${APP_VERSION}</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleExecutable</key>
	<string>IPCheck</string>
	<key>CFBundleIconFile</key>
	<string>icon.icns</string>
	<key>LSMinimumSystemVersion</key>
	<string>11.0</string>
</dict>
</plist>
`,
    )
    const launcher = path.join(contents, 'MacOS', 'IPCheck')
    writeFileSync(launcher, LAUNCHER)
    chmodSync(launcher, 0o755)
    failAt('resources')

    cpSync(DESKTOP_PACKAGE_JSON, path.join(contents, 'Resources', 'app', 'package.json'), {
      force: true,
    })
    cpSync(APP_ICON, path.join(contents, 'Resources', 'icon.icns'))
    cpSync(
      path.join(ROOT, 'desktop', 'assets', 'icon.png'),
      path.join(contents, 'Resources', 'icon.png'),
    )
    cpSync(DESKTOP_DIST, path.join(contents, 'Resources', 'app', 'dist'), { recursive: true })
    cpSync(FRONTEND_DIST, path.join(contents, 'Resources', 'frontend'), { recursive: true })
    const engine = ensureEngine('amd64')
    const x64Engine = path.join(contents, 'Resources', 'engine', 'ipcheck-engine')
    cpSync(engine, x64Engine, { force: true })
    chmodSync(x64Engine, 0o755)
    writeFileSync(
      path.join(contents, 'Resources', 'RUNTIME-NOTICE.txt'),
      `x64 QA bundle 运行时限制（如实记录，Task 10）
================================================
1. 本 bundle 未内嵌 darwin-x64 Electron 运行时：仓库可离线获得的运行时只有
   darwin-arm64（electron 45.2.2 缓存）；为打包引入网络下载超出本轮边界。
2. 在 Intel Mac 或具备 x64 Electron 运行时的机器上启动：
   - 把 darwin-x64 Electron 45.2.2 的 Electron.app 放到
     Contents/Frameworks/Electron.app，或
   - 设置 IPCHECK_QA_ELECTRON 指向其可执行文件后运行 Contents/MacOS/IPCheck。
3. 引擎二进制 Contents/Resources/engine/ipcheck-engine 为真实 Mach-O x86_64
   （本机 go 交叉编译，CGO_ENABLED=0），已用 file(1) 校验架构。
4. 本 bundle 未签名、未公证：Gatekeeper 可能拦截首次启动；不用于分发，
   仅用于本机 QA。
`,
    )
    writeManifest(staging, 'amd64', x64Engine, {
      embedded: 'none: 本机无 darwin-x64 运行时且不联网下载（见 RUNTIME-NOTICE.txt）',
      note: '启动器回退顺序：bundle 内运行时 → IPCHECK_QA_ELECTRON → 退出码 3',
    })

    const backup = `${finalPath}.old-${process.pid}`
    rmSync(backup, { recursive: true, force: true })
    if (existsSync(finalPath)) renameSync(finalPath, backup)
    try {
      renameSync(staging, finalPath)
    } catch (error) {
      if (existsSync(backup)) renameSync(backup, finalPath)
      rmSync(staging, { recursive: true, force: true })
      throw error
    }
    rmSync(backup, { recursive: true, force: true })
  } catch (error) {
    rmSync(staging, { recursive: true, force: true })
    throw error
  }
  return finalPath
}

/** 冒烟证据目录：环境变量优先（官方验收指向项目外），缺省 build/qa/smoke-evidence。 */
const evidenceDir = process.env.QA_EVIDENCE_DIR
  ? path.resolve(process.env.QA_EVIDENCE_DIR)
  : path.join(QA_DIR, 'smoke-evidence')

/** arm64 真实冒烟：安装（复制）→ 启动（IPCHECK_SMOKE 链路）→ 退出 → 无残留。 */
async function smokeArm64(bundle) {
  mkdirSync(evidenceDir, { recursive: true })
  const installedRoot = path.join(QA_DIR, 'installed')
  mkdirSync(installedRoot, { recursive: true })
  const installed = path.join(installedRoot, path.basename(bundle))
  rmSync(installed, { recursive: true, force: true })
  cpSync(bundle, installed, { recursive: true, verbatimSymlinks: true })
  check('arm64 安装：bundle 复制到 installed/', existsSync(path.join(installed, 'Contents', 'MacOS', 'IPCheck')))

  const userData = path.join(QA_DIR, 'smoke-user-data')
  rmSync(userData, { recursive: true, force: true })
  mkdirSync(userData, { recursive: true })
  const outPng = path.join(evidenceDir, 'qa-arm64-overview.png')
  const outJson = path.join(evidenceDir, 'qa-arm64-overview.json')

  const env = { ...process.env }
  // 宿主 shell 可能带 ELECTRON_RUN_AS_NODE=1（Node 模式会让 Chromium 开关报
  // bad option、exit 9）：QA 冒烟必须以完整 Electron 运行。smoke.mjs 同款处理。
  delete env.ELECTRON_RUN_AS_NODE
  Object.assign(env, {
    IPCHECK_SMOKE: '1',
    IPCHECK_SMOKE_OUT: outPng,
    IPCHECK_SMOKE_JSON: outJson,
    IPCHECK_USER_DATA: userData,
    IPCHECK_LOG_LEVEL: 'info',
  })

  const child = spawn(
    path.join(installed, 'Contents', 'MacOS', 'IPCheck'),
    ['--no-sandbox', '--disable-gpu'],
    {
      cwd: QA_DIR,
      detached: true,
      stdio: ['ignore', 'pipe', 'pipe'],
      env,
    },
  )
  let stdout = ''
  child.stdout.on('data', (d) => {
    stdout += d
  })
  child.stderr.on('data', (d) => {
    stdout += d
  })
  const timeout = setTimeout(() => {
    try {
      process.kill(-child.pid, 'SIGKILL')
    } catch {
      // 进程已退出：kill 失败是预期结果，无需处理。
    }
  }, 180_000)
  const code = await new Promise((resolve) => {
    child.on('exit', (c) => resolve(c))
  })
  clearTimeout(timeout)
  writeFileSync(path.join(evidenceDir, 'qa-arm64-launch.log'), stdout)
  check('arm64 启动+冒烟退出码 0', code === 0, `exit=${code}（日志 qa-arm64-launch.log）`)
  check('arm64 冒烟截图与 JSON 摘要存在', existsSync(outPng) && existsSync(outJson))
  if (existsSync(outJson)) {
    const report = JSON.parse(readFileSync(outJson, 'utf8'))
    check(
      'arm64 冒烟摘要：CSP 无违规、无失败项',
      Array.isArray(report.failures) && report.failures.length === 0 && report.cspViolations.length === 0,
      `failures=${JSON.stringify(report.failures)} csp=${report.cspViolations.length}`,
    )
    check(
      'arm64 冒烟摘要：arch=darwin-arm64（packaged 资源链生效）',
      report.arch === 'arm64' && report.platform === 'darwin',
    )
  }
  // 残留检查：QA 安装产物派生的引擎不应在退出后存活。
  const pgrep = spawnSync('pgrep', ['-f', 'build/qa/installed'], { encoding: 'utf8' })
  const leftover = (pgrep.stdout ?? '').trim()
  check('arm64 退出后无残留进程', !leftover, leftover ? `残留 pid: ${leftover}` : '')
}

/** amd64 结构冒烟：无法在本机真实启动 x64，逐项校验产物结构与引擎架构。 */
function smokeAmd64(bundle) {
  const contents = path.join(bundle, 'Contents')
  check('amd64 结构：Info.plist 存在且 ExecutableName=IPCheck', (() => {
    try {
      const plist = readFileSync(path.join(contents, 'Info.plist'), 'utf8')
      return plist.includes('<string>IPCheck</string>') && plist.includes('CFBundleExecutable')
    } catch {
      return false
    }
  })())
  check('amd64 结构：启动器存在且可执行', (() => {
    try {
      return statSync(path.join(contents, 'MacOS', 'IPCheck')).mode & 0o111
    } catch {
      return false
    }
  })())
  const engine = path.join(contents, 'Resources', 'engine', 'ipcheck-engine')
  check('amd64 结构：引擎为 Mach-O x86_64', (() => {
    if (!existsSync(engine)) return false
    const file = spawnSync('/usr/bin/file', ['-b', engine], { encoding: 'utf8' })
    return (file.stdout ?? '').includes('x86_64')
  })(), 'file(1) 判定')
  check(
    'amd64 结构：qa-manifest 与 RUNTIME-NOTICE 存在',
    existsSync(path.join(contents, 'Resources', 'qa-manifest.json')) &&
      existsSync(path.join(contents, 'Resources', 'RUNTIME-NOTICE.txt')),
  )
  // 限制检查必须读 RUNTIME-NOTICE.txt 真实文本断言（此前硬编码 true 自证）。
  let noticeText = ''
  let noticeError = ''
  try {
    noticeText = readFileSync(path.join(contents, 'Resources', 'RUNTIME-NOTICE.txt'), 'utf8')
    assertNoticeText(noticeText)
  } catch (error) {
    noticeError = String(error)
  }
  check(
    'amd64 限制记录：RUNTIME-NOTICE 真实文本含 x64 回退与未签名/不用于分发声明',
    noticeText !== '' && noticeError === '',
    noticeError || assertNoticeText.name,
  )
  check(
    'amd64 限制记录：x64 真实启动冒烟未执行（无 x64 运行时，非签名/发布产物）',
    true,
    'RUNTIME-NOTICE.txt 与 qa-manifest.json 已写明回退方式与限制',
  )
}

async function main() {
  requireBuildArtifacts()
  mkdirSync(QA_DIR, { recursive: true })
  const bundles = {}
  for (const arch of archs) {
    bundles[arch] = arch === 'arm64' ? packageArm64() : packageAmd64()
    check(`${arch} 打包完成：${path.relative(ROOT, bundles[arch])}`, existsSync(bundles[arch]))
  }
  if (!skipSmoke) {
    if (bundles.arm64) await smokeArm64(bundles.arm64)
    if (bundles.amd64) smokeAmd64(bundles.amd64)
  }
  mkdirSync(evidenceDir, { recursive: true })
  writeFileSync(
    path.join(evidenceDir, 'qa-package-results.json'),
    `${JSON.stringify({ failures, results, evidenceDir }, null, 2)}\n`,
  )
  console.log(`\n[qa] 汇总：${results.length - failures}/${results.length} 通过，失败 ${failures}`)
  console.log(`[qa] 证据目录：${evidenceDir}（QA_EVIDENCE_DIR 可重定向，默认在 build/ 内，不写 docs/evidence）`)
  if (failures > 0) process.exitCode = 1
}

main().catch((error) => {
  console.error('[qa] 执行失败:', error)
  process.exitCode = 1
})
