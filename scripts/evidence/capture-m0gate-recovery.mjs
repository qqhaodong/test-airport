#!/usr/bin/env node
/**
 * 真实跨层引擎恢复取证（可重复执行）。
 *
 * 与 `capture-m0b.mjs` 的区别：这里跑的是**完整产品链路**——
 * Electron 托管模式由 `EngineSupervisor` 自己 spawn 真实 Go 引擎，状态经 IPC
 * 推给 preload/React，断言读的是渲染进程真实 DOM；而不是另起两个 Go HTTP 进程。
 *
 * 流程（由主进程 `desktop/src/main/recovery-evidence.ts` 执行）：
 *   初始 ready → 读握手文件拿 pid → SIGKILL → UI 必须脱离 ready 且 meta 清空
 *   → supervisor 自动重启到新端口 → UI 恢复 ready 且版本号回来。
 *
 * 本脚本负责：建临时 userData、拉起 Electron、收集 stdout/stderr、校验退出后
 * 无残留进程/端口/握手文件，并把结果写成 `docs/evidence/m0gate-recovery/`。
 *
 * 运行：node scripts/evidence/capture-m0gate-recovery.mjs
 * 前置：pnpm build（含 engine 与 frontend/dist、desktop/dist）
 */
import { spawn, spawnSync } from 'node:child_process'
import { cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { engineArtifactPath } from '../lib/target.mjs'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')
// 架构名只允许来自 scripts/lib/target.mjs 的映射：
// Intel macOS 必须解析成 build/engine/darwin-amd64/，不能是 darwin-x64/。
const engineBinary = engineArtifactPath(root, process.platform, process.arch)
const outDir = path.join(root, 'docs', 'evidence', 'm0gate-recovery')

for (const required of [
  engineBinary,
  path.join(root, 'frontend', 'dist', 'index.html'),
  path.join(root, 'desktop', 'dist', 'main', 'index.cjs'),
]) {
  if (!existsSync(required)) {
    console.error(`[recovery] 缺少构建产物：${path.relative(root, required)}（先跑 pnpm build）`)
    process.exit(1)
  }
}

mkdirSync(outDir, { recursive: true })
const userData = mkdtempSync(path.join(os.tmpdir(), 'ipcheck-recovery-'))
const runLog = path.join(outDir, 'run.log')

const electronEnv = {
  ...process.env,
  IPCHECK_ENGINE_PATH: engineBinary,
  IPCHECK_USER_DATA: userData,
  IPCHECK_RECOVERY_EVIDENCE: '1',
  IPCHECK_RECOVERY_OUT: outDir,
  IPCHECK_LOG_LEVEL: 'info',
}
delete electronEnv.ELECTRON_RUN_AS_NODE
delete electronEnv.IPCHECK_ENGINE_EXTERNAL
delete electronEnv.IPCHECK_ENGINE_URL
delete electronEnv.IPCHECK_TOKEN

const args = ['--dir', 'desktop', 'exec', 'electron', '.', '--no-sandbox', '--disable-gpu']
const startedAt = new Date().toISOString()
const child = spawn('pnpm', args, { cwd: root, env: electronEnv, stdio: ['ignore', 'pipe', 'pipe'] })

let output = ''
child.stdout.on('data', (chunk) => {
  output += chunk.toString()
  process.stdout.write(chunk)
})
child.stderr.on('data', (chunk) => {
  output += chunk.toString()
  process.stderr.write(chunk)
})

const TIMEOUT_MS = 180_000
let timedOut = false
const timer = setTimeout(() => {
  timedOut = true
  child.kill('SIGKILL')
}, TIMEOUT_MS)

child.on('exit', (code, signal) => {
  clearTimeout(timer)
  writeFileSync(runLog, output)

  const recoveryPath = path.join(outDir, 'recovery.json')
  const report = existsSync(recoveryPath)
    ? JSON.parse(readFileSync(recoveryPath, 'utf8'))
    : { verdict: 'missing-report', failures: ['未生成 recovery.json'] }

  const handshake = path.join(userData, 'data', 'engine.json')
  const engineLog = path.join(userData, 'logs', 'engine.log')
  if (existsSync(engineLog)) cpSync(engineLog, path.join(outDir, 'engine.log'))

  const ports = [report?.crash?.initialPort, report?.crash?.newPort].filter(
    (port) => typeof port === 'number',
  )
  const listenRows = ports.map((port) => {
    const probe = spawnSync('lsof', ['-nP', `-iTCP:${port}`, '-sTCP:LISTEN'], { encoding: 'utf8' })
    return { port, listening: probe.status === 0 && probe.stdout.trim().length > 0 }
  })

  const pgrep = spawnSync('pgrep', ['-fl', 'ipcheck-engine'], { encoding: 'utf8' })
  const engineProcesses = pgrep.stdout
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean)

  const residue = {
    checkedAt: new Date().toISOString(),
    handshakeExists: existsSync(handshake),
    listening: listenRows,
    engineProcesses,
    userDataCleaned: false,
  }

  const failures = [...(report.failures ?? [])]
  if (timedOut) failures.push(`Electron 在 ${TIMEOUT_MS / 1000} 秒内未结束`)
  if (code !== 0) failures.push(`Electron 退出码 ${code}（signal=${signal ?? 'none'}）`)
  if (report.verdict !== 'pass') failures.push(`recovery.json verdict=${report.verdict}`)
  if (residue.handshakeExists) failures.push('退出后仍残留握手文件')
  for (const row of listenRows) {
    if (row.listening) failures.push(`退出后端口 ${row.port} 仍在监听`)
  }
  if (engineProcesses.length > 0) failures.push(`退出后仍存在引擎进程：${engineProcesses.join(' | ')}`)

  // 临时 userData 只含本次运行的日志与数据，取证完成后清理，避免留下可重建垃圾。
  try {
    rmSync(userData, { recursive: true, force: true })
    residue.userDataCleaned = !existsSync(userData)
  } catch {
    residue.userDataCleaned = false
  }

  const summary = {
    startedAt,
    finishedAt: new Date().toISOString(),
    command: `pnpm ${args.join(' ')}`,
    electronArgs: ['--no-sandbox', '--disable-gpu'],
    hostSandboxNote:
      '当前宿主禁止 Chromium 建沙盒，本取证显式使用 --no-sandbox；产品 webPreferences.sandbox 未改动，默认安全启动由宿主独立复测证据（docs/evidence/m0gate-host）覆盖。',
    exitCode: code,
    signal,
    timedOut,
    recovery: report,
    residue,
    failures,
    verdict: failures.length === 0 ? 'pass' : 'fail',
  }
  writeFileSync(path.join(outDir, 'summary.json'), `${JSON.stringify(summary, null, 2)}\n`)

  process.stdout.write(`\n[recovery] verdict=${summary.verdict}\n`)
  process.stdout.write(
    `[recovery] 端口 ${JSON.stringify(report?.crash?.initialPort ?? null)} → ${JSON.stringify(report?.crash?.newPort ?? null)}\n`,
  )
  process.stdout.write(`[recovery] 残留：握手文件=${residue.handshakeExists} 引擎进程=${engineProcesses.length}\n`)
  if (failures.length > 0) {
    process.stdout.write(`[recovery] 失败项：\n- ${failures.join('\n- ')}\n`)
    process.exitCode = 1
  }
})
