#!/usr/bin/env node
/**
 * 默认安全启动取证（当前源码哈希绑定）。
 *
 * 与 `capture-m0a.mjs` 场景 A 的区别：这里**不传任何 Electron 额外参数**
 * （不设 IPCHECK_ELECTRON_ARGS），并把本次运行的启动相关源码 SHA256 一起落盘，
 * 使证据能绑定到「哪一版源码」，而不是只对一个历史快照有效。
 *
 * 运行：node scripts/evidence/capture-default-startup.mjs --label=<标签>
 *   --label 仅用于区分运行环境（如 sandboxed / unrestricted），不影响启动参数。
 * 前置：无（pnpm dev 自己会构建 engine / desktop）。
 */
import { spawn, spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { cpSync, existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
const labelArg = process.argv.find((arg) => arg.startsWith('--label='))
const label = labelArg ? labelArg.slice('--label='.length) : 'default'
if (!/^[a-z0-9-]+$/.test(label)) {
  console.error(`[startup] --label 只允许小写字母、数字与连字符，收到 ${label}`)
  process.exit(1)
}
const outDir = path.join(root, 'docs', 'evidence', 'm0gate-startup', label)
mkdirSync(outDir, { recursive: true })

/** 启动相关的源码：这些文件的哈希决定这份证据对哪一版代码有效。 */
const STARTUP_SOURCES = [
  'desktop/src/main/index.ts',
  'desktop/src/main/security.ts',
  'desktop/src/main/ipc.ts',
  'desktop/src/main/protocol.ts',
  'desktop/src/main/engine.ts',
  'desktop/src/preload/index.ts',
  'desktop/src/shared/ipc-contract.ts',
  'scripts/dev.mjs',
  'package.json',
]

const sourceHashes = {}
for (const relative of STARTUP_SOURCES) {
  const absolute = path.join(root, relative)
  sourceHashes[relative] = existsSync(absolute)
    ? createHash('sha256').update(readFileSync(absolute)).digest('hex')
    : null
}

const env = { ...process.env }
delete env.IPCHECK_ELECTRON_ARGS
delete env.ELECTRON_RUN_AS_NODE
env.IPCHECK_SMOKE = '1'
env.IPCHECK_SMOKE_OUT = path.join(outDir, 'default.png')
env.IPCHECK_SMOKE_JSON = path.join(outDir, 'default.json')
env.IPCHECK_LOG_LEVEL = 'info'

const startedAt = new Date().toISOString()
const child = spawn('pnpm', ['dev'], { cwd: root, env, stdio: ['ignore', 'pipe', 'pipe'] })

let output = ''
child.stdout.on('data', (chunk) => {
  output += chunk.toString()
  process.stdout.write(chunk)
})
child.stderr.on('data', (chunk) => {
  output += chunk.toString()
  process.stderr.write(chunk)
})

const TIMEOUT_MS = 240_000
let timedOut = false
const timer = setTimeout(() => {
  timedOut = true
  try {
    process.kill(-child.pid, 'SIGKILL')
  } catch {
    child.kill('SIGKILL')
  }
}, TIMEOUT_MS)

child.on('exit', (code, signal) => {
  clearTimeout(timer)
  writeFileSync(path.join(outDir, 'dev.log'), output)

  const smokePath = path.join(outDir, 'default.json')
  const smoke = existsSync(smokePath) ? JSON.parse(readFileSync(smokePath, 'utf8')) : null

  const portRows = ['8787', '5173'].map((port) => {
    const probe = spawnSync('lsof', ['-nP', `-iTCP:${port}`, '-sTCP:LISTEN'], { encoding: 'utf8' })
    return { port, listening: probe.status === 0 && probe.stdout.trim().length > 0 }
  })

  const engineProcs = spawnSync('pgrep', ['-fl', 'ipcheck-engine'], { encoding: 'utf8' })
    .stdout.split('\n')
    .map((line) => line.trim())
    .filter(Boolean)
  const electronProcs = spawnSync('pgrep', ['-fl', 'Electron'], { encoding: 'utf8' })
    .stdout.split('\n')
    .map((line) => line.trim())
    .filter((line) => line.includes(root))

  // 可重建产物：引擎二进制不进版本库，按取证规则挪到 build/dev-runtime 保管
  const devEngine = path.join(root, '.dev-data', 'bin', 'ipcheck-engine')
  let devEngineMoved = false
  if (existsSync(devEngine)) {
    const targetDir = path.join(root, 'build', 'dev-runtime')
    mkdirSync(targetDir, { recursive: true })
    cpSync(devEngine, path.join(targetDir, 'ipcheck-engine'))
    rmSync(devEngine, { force: true })
    devEngineMoved = true
  }

  const sandboxFailure = /sandbox initialization failed/i.test(output)
  const failures = []
  if (timedOut) failures.push(`pnpm dev 在 ${TIMEOUT_MS / 1000} 秒内未结束`)
  if (code !== 0) failures.push(`pnpm dev 退出码 ${code}（signal=${signal ?? 'none'}）`)
  for (const row of portRows) if (row.listening) failures.push(`退出后端口 ${row.port} 仍在监听`)
  if (engineProcs.length > 0) failures.push(`退出后仍存在引擎进程：${engineProcs.join(' | ')}`)
  if (electronProcs.length > 0) failures.push(`退出后仍存在桌面进程：${electronProcs.join(' | ')}`)
  if (!smoke) {
    failures.push('未生成冒烟摘要 default.json')
  } else {
    if ((smoke.failures ?? []).length > 0) failures.push(`冒烟失败项：${smoke.failures.join('；')}`)
    if ((smoke.pages ?? []).length !== 14) failures.push(`截图页数 ${smoke.pages?.length ?? 0} ≠ 14`)
    if ((smoke.cspViolations ?? []).length > 0) failures.push('存在 CSP 违规')
  }

  const verdict = failures.length === 0 ? 'pass' : sandboxFailure ? 'env-blocked' : 'fail'
  const manifest = {
    label,
    startedAt,
    finishedAt: new Date().toISOString(),
    productRoot: root,
    command: 'pnpm dev',
    electronExtraArgs: null,
    electronArgsNote:
      '未设置 IPCHECK_ELECTRON_ARGS，也未传 --no-sandbox —— 即产品默认安全启动路径。',
    exitCode: code,
    signal,
    timedOut,
    sandboxInitializationFailed: sandboxFailure,
    sandboxBlockedHint:
      verdict === 'env-blocked'
        ? 'Chromium 无法在当前执行环境初始化自身沙盒（sandbox initialization failed: Operation not permitted）；这是外层执行环境的限制，不是产品关闭了沙盒。'
        : null,
    sourceHashes,
    smoke: smoke
      ? {
          pages: (smoke.pages ?? []).length,
          failures: smoke.failures ?? [],
          cspViolations: (smoke.cspViolations ?? []).length,
          consoleErrors: (smoke.consoleErrors ?? []).length,
          nav: smoke.nav ?? [],
          engineStatus: smoke.engineStatus ?? null,
        }
      : null,
    residue: { ports: portRows, engineProcesses: engineProcs, electronProcesses: electronProcs },
    devEngineMovedToBuild: devEngineMoved,
    failures,
    verdict,
  }
  writeFileSync(path.join(outDir, 'manifest.json'), `${JSON.stringify(manifest, null, 2)}\n`)

  process.stdout.write(`\n[startup] verdict=${verdict} exit=${code}\n`)
  if (failures.length > 0) process.stdout.write(`[startup] 失败项：\n- ${failures.join('\n- ')}\n`)
  if (verdict !== 'pass') process.exitCode = verdict === 'env-blocked' ? 3 : 1
})
