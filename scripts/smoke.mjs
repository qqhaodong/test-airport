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
 *
 * Windows 修复（WIN-PROC-01）：
 * - 每轮使用唯一 userData 目录（时间戳+随机数）隔离运行
 * - 每轮使用唯一证据子目录，报告文件来自本轮，不回退旧文件
 * - Windows 下直接启动 electron.exe 而非 cli.js
 * - 超时时正确清理进程树（Windows 用 taskkill /T）
 * - 明确处理 spawn 失败
 * - 验证截图哈希、页面状态、路由对应关系
 */
import { spawn } from 'node:child_process'
import { existsSync, mkdirSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { engineArtifactPath } from './lib/target.mjs'
import { resolveSmokePaths } from './lib/smoke_paths.mjs'
import { verifySmokeResults } from './lib/smoke_verify.mjs'
import { stopChild, waitForProcessExit, isProcessRunning } from './lib/process-management.mjs'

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

// 生成本轮唯一标识符（时间戳 + 随机数）
const runId = `${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
const paths = resolveSmokePaths(process.env, root)

// 本轮使用带 runId 的独立目录
const evidenceDir = path.join(paths.evidenceDir, runId)
const userData = path.join(paths.userData, runId)
const screenshot = path.join(evidenceDir, 'm0-overview.png')
const reportPath = path.join(evidenceDir, 'm0-overview.json')

// 原子创建独占目录：先确保父目录存在，然后创建 runId 子目录
// 不使用 recursive: true，这样如果目录已存在会抛出错误，避免误用旧证据
try {
  mkdirSync(paths.evidenceDir, { recursive: true })
  mkdirSync(evidenceDir) // 不使用 recursive，确保是新目录
} catch (error) {
  if (error.code === 'EEXIST') {
    console.error(`[smoke] 证据目录已存在，可能存在目录泄漏或时钟问题：${evidenceDir}`)
    process.exit(1)
  }
  throw error
}

try {
  mkdirSync(paths.userData, { recursive: true })
  mkdirSync(userData) // 不使用 recursive，确保是新目录
} catch (error) {
  if (error.code === 'EEXIST') {
    console.error(`[smoke] userData 目录已存在，可能存在目录泄漏或时钟问题：${userData}`)
    process.exit(1)
  }
  throw error
}

console.log(`[smoke] 本轮证据目录：${evidenceDir}`)
console.log(`[smoke] 本轮 userData：${userData}`)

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

// 冒烟需要稳定合成帧：窗口被遮挡/失焦时禁用 Chromium 后台节流，
// 否则 DOM 已切页而 capturePage 可能仍返回上一帧。
const smokeChromiumArgs = [
  '--no-sandbox',
  '--disable-gpu',
  '--disable-backgrounding-occluded-windows',
  '--disable-renderer-backgrounding',
  '--disable-background-timer-throttling',
]

// 确定 Electron 可执行文件路径
let electronBinary
let electronArgs
if (process.platform === 'win32') {
  // Windows: 直接启动 electron.exe
  electronBinary = path.join(root, 'desktop', 'node_modules', 'electron', 'dist', 'electron.exe')
  electronArgs = ['.', ...smokeChromiumArgs]
} else {
  // macOS/Linux: 通过 cli.js
  electronBinary = process.execPath
  electronArgs = [
    path.join(root, 'desktop', 'node_modules', 'electron', 'cli.js'),
    '.',
    ...smokeChromiumArgs,
  ]
}

if (!existsSync(electronBinary)) {
  console.error(`[smoke] Electron 可执行文件不存在：${electronBinary}`)
  process.exit(1)
}

let child
try {
  child = spawn(electronBinary, electronArgs, {
    cwd: path.join(root, 'desktop'),
    stdio: 'inherit',
    detached: process.platform !== 'win32',
    env: electronEnv,
  })
} catch (error) {
  console.error('[smoke] 启动 Electron 失败：', error)
  process.exit(1)
}

let finished = false

// stopChild 和 waitForProcessExit 现在从 ./lib/process-management.mjs 导入

const timeout = setTimeout(async () => {
  if (finished) return
  finished = true
  clearTimeout(timeout)
  
  console.error('[smoke] 90 秒内未完成，强制结束 Electron')
  
  // 执行 kill 操作（使用共享模块）
  stopChild(child, 'SIGKILL')
  
  // 有界等待确认进程退出（使用共享模块）
  const exited = await waitForProcessExit(child, 2000)
  
  if (!exited) {
    console.error('[smoke] 警告：进程在 2 秒内未退出，可能存在僵尸进程')
    if (child.pid) {
      console.error(`[smoke] 进程 PID: ${child.pid}`)
      
      // Windows 上尝试查询进程是否还存在（使用共享模块）
      if (isProcessRunning(child.pid)) {
        console.error(`[smoke] 进程 ${child.pid} 仍在运行`)
      }
    }
  }
  
  console.error('[smoke] 超时失败：测试未在 90 秒内完成')
  process.exit(1)
}, 90000)

child.on('exit', (code) => {
  if (finished) return
  finished = true
  clearTimeout(timeout)

  // 使用统一的验证逻辑
  const result = verifySmokeResults({
    exitCode: code,
    screenshot,
    reportPath,
  })

  if (!result.success) {
    console.error(`[smoke] ${result.error}`)
    process.exit(1)
  }

  const report = result.report
  console.log(`[smoke] 截图：${screenshot}`)
  console.log(`[smoke] 报告：${reportPath}`)
  console.log(
    `[smoke] 导航项 ${report.nav.length} 个 · 标题「${report.heading}」 · 引擎 ${report.engineStatus.status}`,
  )
  console.log(`[smoke] 验证通过：${report.screenshots.pages.length} 张页面截图哈希全部唯一`)
  console.log(`[smoke] ✓ 所有页面状态验证通过`)

  process.exit(0)
})

child.on('error', (error) => {
  if (finished) return
  finished = true
  clearTimeout(timeout)
  console.error('[smoke] Electron 进程错误：', error)
  process.exit(1)
})
