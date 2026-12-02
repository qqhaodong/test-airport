#!/usr/bin/env node
/**
 * 真实启动 Electron（托管 Go 引擎 + app:// 加载构建产物），截图并输出运行摘要。
 * 前置：pnpm build
 *
 * Task 10 attempt2（Qoder revise P3）：输出路径经 scripts/lib/smoke_paths.mjs
 * 决策——默认证据写 build/smoke-evidence/、userData 写 build/smoke-user-data/，
 * **不再写 docs/evidence 与 .dev-data**（历史文件保留不删、不被覆盖）；
 * SMOKE_EVIDENCE_DIR / SMOKE_USER_DATA 可重定向到项目外。smoke 断言与
 * 主进程 IPCHECK_SMOKE 链路的产品行为不变。
 */
import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { engineArtifactPath } from './lib/target.mjs'
import { resolveSmokePaths } from './lib/smoke_paths.mjs'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const engineBinary = engineArtifactPath(root, process.platform, process.arch)
const frontendIndex = path.join(root, 'frontend', 'dist', 'index.html')
const desktopMain = path.join(root, 'desktop', 'dist', 'main', 'index.cjs')

for (const required of [engineBinary, frontendIndex, desktopMain]) {
  if (!existsSync(required)) {
    console.error(`[smoke] 缺少构建产物：${required}`)
    console.error('[smoke] 请先运行 pnpm build')
    process.exit(1)
  }
}

const paths = resolveSmokePaths(process.env, root)
const { evidenceDir, screenshot, report: reportPath, userData } = paths
mkdirSync(evidenceDir, { recursive: true })
mkdirSync(userData, { recursive: true })
console.log(`[smoke] 证据目录：${evidenceDir}（SMOKE_EVIDENCE_DIR 可重定向；默认在 build/ 内，不写 docs/evidence）`)

const electronEnv = {
  ...process.env,
  IPCHECK_ENGINE_PATH: engineBinary,
  IPCHECK_USER_DATA: userData,
  IPCHECK_SMOKE: '1',
  IPCHECK_SMOKE_OUT: screenshot,
  IPCHECK_SMOKE_JSON: reportPath,
  IPCHECK_LOG_LEVEL: 'info',
}
delete electronEnv.ELECTRON_RUN_AS_NODE

const child = spawn(
  process.execPath,
  [path.join(root, 'desktop', 'node_modules', 'electron', 'cli.js'), '.', '--no-sandbox', '--disable-gpu'],
  {
    cwd: path.join(root, 'desktop'),
    stdio: 'inherit',
    detached: process.platform !== 'win32',
    env: electronEnv,
  },
)

let finished = false

function stopChild(signal) {
  if (child.exitCode !== null) return
  try {
    if (process.platform !== 'win32' && typeof child.pid === 'number') {
      process.kill(-child.pid, signal)
      return
    }
  } catch {
    // 退回单进程
  }
  child.kill(signal)
}

const timeout = setTimeout(() => {
  console.error('[smoke] 90 秒内未完成，强制结束 Electron')
  stopChild('SIGKILL')
  process.exit(1)
}, 90000)

child.on('exit', (code, signal) => {
  if (finished) return
  finished = true
  clearTimeout(timeout)

  if (code !== 0) {
    console.error(`[smoke] Electron 退出码 ${code ?? 'null'}（signal=${signal ?? 'none'}）`)
    process.exit(code ?? 1)
  }
  if (!existsSync(screenshot) || !existsSync(reportPath)) {
    console.error('[smoke] 未生成截图或报告')
    process.exit(1)
  }

  const report = JSON.parse(readFileSync(reportPath, 'utf8'))
  console.log(`[smoke] 截图：${screenshot}`)
  console.log(`[smoke] 报告：${reportPath}`)
  console.log(
    `[smoke] 导航项 ${report.nav.length} 个 · 标题「${report.heading}」 · 引擎 ${report.engineStatus.status}`,
  )

  if (report.nav.length !== 7) {
    console.error(`[smoke] 期望 7 个一级导航，实际 ${report.nav.length}`)
    process.exit(1)
  }
  if (report.engineStatus.status !== 'ready') {
    console.error(`[smoke] 引擎未就绪：${JSON.stringify(report.engineStatus)}`)
    process.exit(1)
  }
  process.exit(0)
})
