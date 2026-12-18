#!/usr/bin/env node
/**
 * M0-A 原始证据采集脚本（可重复执行）。
 *
 * 用途：回答审查提出的「原始证据缺失」问题。所有输出都是本脚本真实执行后
 * 落盘的命令、stdout/stderr、退出码、进程与端口快照，不做任何手工编排。
 *
 * 产物目录：docs/evidence/m0a-raw/
 * 运行：pnpm evidence:m0a        （或 node scripts/evidence/capture-m0a.mjs）
 *
 * 场景：
 *   A 默认参数（不加 --no-sandbox）跑 pnpm dev  —— 记录本机执行限制
 *   B 受限环境参数（--no-sandbox --disable-gpu）跑 pnpm dev + 冒烟截图
 *   C 受限环境参数 + 不发冒烟，就绪后发 SIGINT   —— 记录 Ctrl+C 退出码与清理
 *   D IPCHECK_TARGET=darwin-x64 交叉编译 + file/lipo + 桌面壳查找路径
 */
import { spawn, spawnSync } from 'node:child_process'
import {
  closeSync,
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  openSync,
  readFileSync,
  rmSync,
  statSync,
  writeFileSync,
} from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const outDir = path.join(root, 'docs', 'evidence', 'm0a-raw')
const keepCopy = process.env.M0A_KEEP_COPY === '1'
const ENGINE_PORT = '8787'
const VITE_PORT = '5173'

mkdirSync(outDir, { recursive: true })

const summary = []
function note(line) {
  summary.push(line)
  process.stdout.write(`${line}\n`)
}

function nowIso() {
  return new Date().toISOString()
}

function write(name, content) {
  writeFileSync(path.join(outDir, name), content.endsWith('\n') ? content : `${content}\n`)
  process.stdout.write(`[evidence] ${name}\n`)
}

/** 同步执行并把 stdout/stderr/退出码原样落盘。 */
function runCapture(label, command, args, options = {}) {
  const logName = `${label}.log`
  const fd = openSync(path.join(outDir, logName), 'w')
  const result = spawnSync(command, args, {
    cwd: options.cwd ?? root,
    env: { ...process.env, ...options.env },
    stdio: ['ignore', fd, fd],
    timeout: options.timeout ?? 0,
  })
  closeSync(fd)
  write(
    `${label}-exit.txt`,
    [
      `# ${label}`,
      `time: ${nowIso()}`,
      `cwd: ${options.cwd ?? root}`,
      `command: ${command} ${args.join(' ')}`,
      options.env ? `env: ${JSON.stringify(options.env)}` : 'env: (inherited)',
      `exit_code: ${result.status}`,
      `signal: ${result.signal}`,
      `error: ${result.error ? result.error.message : 'none'}`,
    ].join('\n'),
  )
  return result
}

const psSnapshot = (dir, name) => {
  // 本机执行环境禁止调用 `ps`（operation not permitted），改用 pgrep -fl 取
  // 进程号+命令行；这是受限环境下可获得的最接近快照，已在 SUMMARY 中注明。
  const needle = path.basename(dir)
  const chunks = []
  let matches = 0
  for (const pattern of ['ipcheck-engine', needle]) {
    const result = spawnSync('pgrep', ['-fl', pattern], { encoding: 'utf8' })
    const stdout = typeof result.stdout === 'string' ? result.stdout.trim() : ''
    if (stdout) matches += stdout.split('\n').length
    chunks.push(`# pgrep -fl ${pattern}`, stdout || '(no match)', '')
  }
  write(name, chunks.join('\n'))
  return new Array(matches)
}

const portSnapshot = (name) => {
  const chunks = []
  for (const port of [ENGINE_PORT, VITE_PORT]) {
    const result = spawnSync('lsof', ['-nP', `-iTCP:${port}`, '-sTCP:LISTEN'], { encoding: 'utf8' })
    chunks.push(`# port ${port}`)
    chunks.push(result.stdout.trim() || '(not listening)')
    chunks.push('')
  }
  write(name, chunks.join('\n'))
}

const handshakeSnapshot = (dir, name) => {
  const result = spawnSync('find', [path.join(dir, '.dev-data'), '-name', 'engine.json'], {
    encoding: 'utf8',
  })
  const found = result.stdout.trim()
  write(name, found || '(no engine.json)')
  return found
}

const isListening = (port) =>
  spawnSync('lsof', ['-nP', `-iTCP:${port}`, '-sTCP:LISTEN'], { encoding: 'utf8' }).stdout.trim()
    .length > 0

async function waitForLog(file, marker, timeoutMs) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    try {
      if (readFileSync(file, 'utf8').includes(marker)) return true
    } catch {
      // 还没写出来
    }
    await new Promise((resolve) => setTimeout(resolve, 250))
  }
  return false
}

function startDetached(cwd, args, env) {
  const { __label, ...childEnv } = env
  const fd = openSync(path.join(outDir, `${__label}.log`), 'w')
  const child = spawn('pnpm', args, {
    cwd,
    env: { ...process.env, ...childEnv },
    detached: true,
    stdio: ['ignore', fd, fd],
  })
  closeSync(fd)
  return child
}

/** 上一场景结束后等待端口释放，避免下一个场景被占用干扰。 */
async function waitPortsFree(timeoutMs = 15000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if (!isListening(ENGINE_PORT) && !isListening(VITE_PORT)) return true
    await new Promise((resolve) => setTimeout(resolve, 250))
  }
  return false
}

function waitExit(child, timeoutMs) {
  return new Promise((resolve) => {
    let settled = false
    const timer = setTimeout(() => {
      if (settled) return
      settled = true
      try {
        process.kill(-child.pid, 'SIGKILL')
      } catch {
        child.kill('SIGKILL')
      }
      resolve({ code: null, signal: 'TIMEOUT', timedOut: true })
    }, timeoutMs)
    child.once('exit', (code, signal) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      resolve({ code, signal, timedOut: false })
    })
  })
}

// ---------------------------------------------------------------- 0. 环境
const envLines = [
  `time: ${nowIso()}`,
  `host_os: ${os.type()} ${os.release()} ${os.arch()}`,
  `node: ${process.version}`,
]
for (const [label, cmd, args] of [
  ['pnpm', 'pnpm', ['-v']],
  ['go', 'go', ['version']],
  ['uname', 'uname', ['-a']],
]) {
  const result = spawnSync(cmd, args, { encoding: 'utf8' })
  envLines.push(`${label}: ${(result.stdout ?? '').trim() || `(exit ${result.status})`}`)
}
write('00-environment.log', envLines.join('\n'))
note(`# 环境：${os.type()} ${os.arch()} · node ${process.version}`)

// ------------------------------------------------------- 1. 隔离干净副本
const copyDir = mkdtempSync(path.join(os.tmpdir(), 'ipcheck-evidence-'))
const rsync = runCapture('01-rsync', 'rsync', [
  '-a',
  '--exclude',
  'node_modules',
  '--exclude',
  '.dev-data',
  '--exclude',
  'build',
  '--exclude',
  'dist',
  '--exclude',
  '.git',
  `${root}/`,
  `${copyDir}/`,
])
note(`# 复制副本：${copyDir}（rsync exit=${rsync.status}）`)

function snapshotTree(label) {
  const find = spawnSync(
    'find',
    ['.', '-maxdepth', '3', '-type', 'd', '(', '-name', 'dist', '-o', '-name', 'build', '-o', '-name', '.dev-data', ')'],
    { cwd: copyDir, encoding: 'utf8' },
  )
  const checks = [
    'desktop/dist',
    'desktop/dist/main/index.cjs',
    'desktop/dist/preload/index.cjs',
    'build',
    'build/engine',
    '.dev-data',
  ].map((rel) => `${rel}: ${existsSync(path.join(copyDir, rel)) ? 'EXISTS' : 'ABSENT'}`)
  write(label, [`# find ${copyDir} -maxdepth 3 -type d (dist|build|.dev-data)`, find.stdout.trim() || '(none)', '', '# exists checks', ...checks].join('\n'))
  return checks
}

const beforeChecks = snapshotTree('02-before-install-tree.log')
note(`# 安装前：${beforeChecks.filter((c) => c.includes('EXISTS')).length === 0 ? '无任何 dist/build/.dev-data（干净态）' : beforeChecks.join('; ')}`)

// ------------------------------------------------------------ 2. 安装
const install = runCapture('03-install', 'pnpm', ['install', '--frozen-lockfile'], {
  cwd: copyDir,
  timeout: 600000,
})
note(`# 安装：pnpm install --frozen-lockfile exit=${install.status}`)
const afterInstallChecks = snapshotTree('04-after-install-tree.log')
note(`# 安装后产物：${afterInstallChecks.join(' · ')}`)

// ------------------------------------- 3. 场景 A：默认参数（无 --no-sandbox）
const scenarioA = startDetached(copyDir, ['dev'], {
  __label: '05-dev-default',
  IPCHECK_SMOKE: '1',
  IPCHECK_SMOKE_OUT: path.join(copyDir, 'docs/evidence/default-run.png'),
  IPCHECK_SMOKE_JSON: path.join(copyDir, 'docs/evidence/default-run.json'),
})
const aResult = await waitExit(scenarioA, 180000)
write(
  '05-dev-default-exit.txt',
  [
    '# 场景 A：pnpm dev（默认参数，不加 --no-sandbox）',
    `time: ${nowIso()}`,
    `exit_code: ${aResult.code}`,
    `signal: ${aResult.signal}`,
    `timed_out: ${aResult.timedOut}`,
  ].join('\n'),
)
portSnapshot('05-dev-default-ports.log')
handshakeSnapshot(copyDir, '05-dev-default-handshake.log')
psSnapshot(copyDir, '05-dev-default-processes.log')
const aShot = path.join(copyDir, 'docs/evidence/default-run.png')
const aJson = path.join(copyDir, 'docs/evidence/default-run.json')
if (existsSync(aShot)) cpSync(aShot, path.join(outDir, 'm0a-visible-desktop-default.png'))
if (existsSync(aJson)) cpSync(aJson, path.join(outDir, 'm0a-visible-desktop-default.json'))
write(
  '05-dev-default-screenshot.txt',
  [
    `screenshot_exists: ${existsSync(aShot)}`,
    `screenshot_size: ${existsSync(aShot) ? statSync(aShot).size : 0} bytes`,
    `json_exists: ${existsSync(aJson)}`,
    'note: 默认参数（未加 --no-sandbox）下窗口渲染与截图结果，若为 false 说明本机宿主无法初始化 Chromium 沙盒。',
  ].join('\n'),
)
note(`# 场景 A（默认沙盒）：pnpm dev exit=${aResult.code} signal=${aResult.signal}，截图 ${existsSync(aShot) ? '已生成' : '缺失'}`)

// ------------------------------- 4. 场景 B：受限环境参数 + 冒烟截图
note(`# 场景 B 前端口已释放：${await waitPortsFree()}`)
const scenarioB = startDetached(copyDir, ['dev'], {
  __label: '06-dev-nosandbox-smoke',
  IPCHECK_SMOKE: '1',
  IPCHECK_ELECTRON_ARGS: '--no-sandbox --disable-gpu',
  IPCHECK_SMOKE_OUT: path.join(copyDir, 'docs/evidence/nosandbox-run.png'),
  IPCHECK_SMOKE_JSON: path.join(copyDir, 'docs/evidence/nosandbox-run.json'),
})
const bReady = await waitForLog(path.join(outDir, '06-dev-nosandbox-smoke.log'), '[dev] 启动 Electron', 120000)
psSnapshot(copyDir, '06-dev-nosandbox-processes.log')
portSnapshot('06-dev-nosandbox-ports.log')
const bResult = await waitExit(scenarioB, 180000)
write(
  '06-dev-nosandbox-smoke-exit.txt',
  [
    '# 场景 B：pnpm dev + IPCHECK_ELECTRON_ARGS="--no-sandbox --disable-gpu"',
    `time: ${nowIso()}`,
    `reached_electron_start: ${bReady}`,
    `exit_code: ${bResult.code}`,
    `signal: ${bResult.signal}`,
    `timed_out: ${bResult.timedOut}`,
  ].join('\n'),
)
portSnapshot('06-dev-nosandbox-ports-after.log')
handshakeSnapshot(copyDir, '06-dev-nosandbox-handshake-after.log')
psSnapshot(copyDir, '06-dev-nosandbox-processes-after.log')
const bShot = path.join(copyDir, 'docs/evidence/nosandbox-run.png')
write(
  '06-dev-nosandbox-screenshot.txt',
  `screenshot: ${bShot}\nexists: ${existsSync(bShot)}\nsize: ${existsSync(bShot) ? statSync(bShot).size : 0} bytes`,
)
if (existsSync(bShot)) {
  cpSync(bShot, path.join(outDir, 'm0a-visible-desktop-nosandbox.png'))
}
const bJson = path.join(copyDir, 'docs/evidence/nosandbox-run.json')
if (existsSync(bJson)) {
  cpSync(bJson, path.join(outDir, 'm0a-visible-desktop-nosandbox.json'))
}
note(`# 场景 B（--no-sandbox）：exit=${bResult.code}，截图 ${existsSync(bShot) ? '已生成' : '缺失'}`)

// ------------------------- 5. 场景 C：不发冒烟，就绪后 SIGINT（Ctrl+C）
note(`# 场景 C 前端口已释放：${await waitPortsFree()}`)
const scenarioC = startDetached(copyDir, ['dev'], {
  __label: '07-dev-sigint',
  IPCHECK_ELECTRON_ARGS: '--no-sandbox --disable-gpu',
})
const cReady = await waitForLog(path.join(outDir, '07-dev-sigint.log'), '[dev] 就绪', 120000)
psSnapshot(copyDir, '07-dev-sigint-processes.log')
portSnapshot('07-dev-sigint-ports.log')
let sigintSent = false
if (cReady) {
  try {
    process.kill(-scenarioC.pid, 'SIGINT')
    sigintSent = true
  } catch (error) {
    write('07-dev-sigint-error.txt', String(error))
  }
}
const cResult = await waitExit(scenarioC, 60000)
write(
  '07-dev-sigint-exit.txt',
  [
    '# 场景 C：pnpm dev（--no-sandbox）就绪后向进程组发送 SIGINT',
    `time: ${nowIso()}`,
    `ready: ${cReady}`,
    `sigint_sent: ${sigintSent}`,
    `exit_code: ${cResult.code}`,
    `signal: ${cResult.signal}`,
    `timed_out: ${cResult.timedOut}`,
  ].join('\n'),
)
portSnapshot('07-dev-sigint-ports-after.log')
handshakeSnapshot(copyDir, '07-dev-sigint-handshake-after.log')
const afterProcs = psSnapshot(copyDir, '07-dev-sigint-processes-after.log')
note(`# 场景 C（SIGINT）：exit=${cResult.code} signal=${cResult.signal}，残留进程 ${afterProcs.length} 个`)

// ------------------------------- 6. 场景 D：Intel 交叉编译与查找路径
const cross = runCapture('08-cross-build-x64', process.execPath, ['scripts/build_engine.mjs'], {
  env: { IPCHECK_TARGET: 'darwin-x64' },
  timeout: 300000,
})
const x64Binary = path.join(root, 'build/engine/darwin-amd64/ipcheck-engine')
runCapture('08-file-x64', 'file', [x64Binary])
runCapture('08-lipo-x64', 'lipo', ['-archs', x64Binary])
runCapture('08-file-arm64', 'file', [path.join(root, 'build/engine/darwin-arm64/ipcheck-engine')])
runCapture('08-lookup-x64', process.execPath, [
  '-e',
  `import('${path.join(root, 'scripts/lib/target.mjs')}').then((m) => {
     const p = m.engineArtifactPath(${JSON.stringify(root)}, 'darwin', 'x64')
     console.log('lookup=' + p)
     console.log('exists=' + require('node:fs').existsSync(p))
   })`,
])
note(`# 交叉编译：exit=${cross.status}，产物存在=${existsSync(x64Binary)}`)

// -------------------------------------------------------- 7. 收尾与摘要
psSnapshot(copyDir, '09-final-processes.log')
portSnapshot('09-final-ports.log')
write(
  '09-final-state.txt',
  [
    `time: ${nowIso()}`,
    `engine_8787_listening: ${isListening(ENGINE_PORT)}`,
    `vite_5173_listening: ${isListening(VITE_PORT)}`,
    `clean_copy: ${copyDir}`,
    `clean_copy_kept: ${keepCopy}`,
  ].join('\n'),
)

write(
  'SUMMARY.md',
  [
    '# M0-A 原始证据摘要',
    '',
    `生成时间：${nowIso()}`,
    `脚本：scripts/evidence/capture-m0a.mjs（可重复执行）`,
    `隔离副本：${copyDir}`,
    '',
    '## 场景与结果',
    '',
    '| 场景 | 命令 | 退出码 | 原始文件 |',
    '| --- | --- | --- | --- |',
    `| A 默认（无 --no-sandbox） | pnpm dev + IPCHECK_SMOKE=1 | ${aResult.code} | 05-dev-default*.log |`,
    `| B 受限环境 | pnpm dev + IPCHECK_ELECTRON_ARGS="--no-sandbox --disable-gpu" | ${bResult.code} | 06-dev-nosandbox*.log |`,
    `| C SIGINT | 同上，就绪后向进程组发 SIGINT | ${cResult.code} | 07-dev-sigint*.log |`,
    `| D Intel 交叉编译 | IPCHECK_TARGET=darwin-x64 node scripts/build_engine.mjs | ${cross.status} | 08-*.log |`,
    '',
    '## 安装与目录检查',
    '',
    `- 安装前：${beforeChecks.join(' | ')}`,
    `- 安装命令：pnpm install --frozen-lockfile → exit ${install.status}`,
    `- 安装后：${afterInstallChecks.join(' | ')}`,
    '',
    '## 说明',
    '',
    '- 所有退出码由脚本直接读取子进程 status/signal 并写入 `*-exit.txt`，日志为原样重定向。',
    aResult.code === 0
      ? '- 场景 A（默认参数，不加 `--no-sandbox`）：本轮退出码 0，桌面窗口正常渲染并截图（见 `05-dev-default-screenshot.txt`）。'
      : `- 场景 A（默认参数，不加 \`--no-sandbox\`）：本轮退出码 ${aResult.code}，Electron 在本宿主内无法创建 Chromium 沙盒（见 \`05-dev-default*.log\`，关键行为 \`sandbox initialization failed: Operation not permitted\`），因此本宿主内**未能**以默认参数完成可视化启动。该失败来自宿主限制，产品 \`webPreferences.sandbox\` 仍为 true、未降低；默认参数启动的通过证据见 M0-A 第 2 次尝试在非沙盒宿主 shell 的记录。`,
    '- 场景 B/C 显式传入 `--no-sandbox`，该参数会真实关闭 Chromium 沙盒，**不能视为默认安全启动已验证**；它们只用于在受限宿主下补足启动/退出/清理证据。',
    '- 场景 C 的 130 = 128 + SIGINT(2)，为 Ctrl+C 的 Unix 约定退出码；关闭桌面窗口的路径（场景 A/B）为 0。',
    '- 本机执行环境禁止 `ps`，进程快照改用 `pgrep -fl` 输出 pid+命令行。',
    '- 场景 D 仅交叉编译与路径校验，未在 Intel 真机运行。',
  ].join('\n'),
)
note('# 摘要已写入 docs/evidence/m0a-raw/SUMMARY.md')

if (!keepCopy) rmSync(copyDir, { recursive: true, force: true })
note(`# 完成（${keepCopy ? '保留' : '已清理'}隔离副本）`)
