#!/usr/bin/env node
/**
 * 一条命令启动三个进程：Go 引擎、Vite 开发服务器、Electron 壳。
 *
 * 启动前会先把桌面壳产物（desktop/dist/main、desktop/dist/preload）与 Go 引擎编译好，
 * 因此**干净安装后直接 pnpm dev 即可**，不需要先手工 pnpm build。
 * 退出（Ctrl+C / Electron 关闭 / 子进程失败）时统一清理进程组。
 */
import { execFileSync, spawn } from 'node:child_process'
import { existsSync, mkdirSync } from 'node:fs'
import path from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'

import {
  electronEnvFromPlan,
  engineEnvFromPlan,
  isInsideRunRoot,
  planStartupIsolation,
} from './lib/smoke-isolation.mjs'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const engineDir = path.join(root, 'engine')
const desktopMain = path.join(root, 'desktop', 'dist', 'main', 'index.cjs')
const desktopPreload = path.join(root, 'desktop', 'dist', 'preload', 'index.cjs')
const viteLauncher = path.join(root, 'scripts', 'dev-vite.mjs')
const electronCli = path.join(root, 'desktop', 'node_modules', 'electron', 'cli.js')
const port = Number(process.env.IPCHECK_DEV_PORT ?? 8787)
const token = process.env.IPCHECK_TOKEN ?? 'dev-token'
const devUrl = 'http://127.0.0.1:5173'

if (!Number.isInteger(port) || port <= 0 || port > 65535) {
  console.error(`[dev] IPCHECK_DEV_PORT 不合法：${process.env.IPCHECK_DEV_PORT}`)
  process.exit(1)
}

// Qoder v2（第11项）：运行态（引擎二进制缓存/数据库）一律放【项目外】，
// 避免在源码树生成运行数据库与 >8MiB 产物；默认在系统临时目录，
// 可用 IPCHECK_DEV_DATA_DIR 覆盖（显式传入时原样使用，不再拼接子目录）。
// task 18a9637ac9f0e82f8d67eb34：目录决策移入 scripts/lib/smoke-isolation.mjs。
// 普通 `pnpm dev` 路径与端口、启动、退出行为一律不变；只有 IPCHECK_SMOKE=1 且调用方
// 未显式给目录时，才为本次启动创建项目外唯一的引擎数据目录与 Electron userData，
// 避免默认启动链写入既有 IPCheck 用户目录或共享 ipcheck-dev-data。
// 放在参数校验之后：非法端口直接退出时不会先建出无人认领的临时目录。
const startup = planStartupIsolation(process.env, { root })
const engineBin = path.join(startup.engineBinDir, process.platform === 'win32' ? 'ipcheck-engine.exe' : 'ipcheck-engine')

if (startup.smoke) {
  console.log('[dev] 冒烟启动：数据目录隔离到本次运行专属位置，不写既有用户目录与共享开发数据')
  console.log(`[dev]   引擎数据目录：${startup.engineDataDir}`)
  console.log(`[dev]   Electron userData：${startup.userDataDir}`)
  if (startup.runRoot) {
    console.log(`[dev]   本次临时根目录：${startup.runRoot}（退出时清理，不触碰调用方目录）`)
  } else {
    console.log('[dev]   三处数据目录均由调用方显式提供，按既有契约使用且不清理')
  }
}

const children = []
let shuttingDown = false
let finalCode = 0

function terminate(child, signal) {
  if (child.exitCode !== null) return
  try {
    if (process.platform !== 'win32' && typeof child.pid === 'number') {
      process.kill(-child.pid, signal)
      return
    }
  } catch {
    // 进程组已消失时退回单进程
  }
  child.kill(signal)
}

function shutdown(code) {
  if (shuttingDown) return
  shuttingDown = true
  finalCode = code
  console.log('\n[dev] 正在停止引擎、前端与桌面壳…')
  for (const { child } of [...children].reverse()) terminate(child, 'SIGTERM')
  void (async () => {
    // 退出预算必须覆盖全部清理：主进程 Shutdown 8 秒 + 内核 Stop 宽限 3 秒 + 余量。
    // 2 秒 SIGKILL 会在引擎清理完成前杀掉它，遗留 mihomo 孤儿进程。
    const deadline = Date.now() + 12000
    while (Date.now() < deadline && children.some(({ child }) => child.exitCode === null)) {
      await delay(100)
    }
    for (const { child } of children) terminate(child, 'SIGKILL')
    // 只清理本次冒烟运行自己创建的临时根目录（带 tmp 根 + 前缀 + 项目外三重校验）；
    // 调用方显式提供的 IPCHECK_USER_DATA / IPCHECK_DEV_DATA_DIR / IPCHECK_DATA_DIR 永远不在名单内。
    const removed = startup.cleanup()
    if (removed.length > 0) {
      console.log(`[dev] 已清理本次冒烟临时目录：${removed.join('、')}`)
    }
    console.log(`[dev] 全部子进程已停止，dev 退出码=${finalCode}`)
    process.exit(finalCode)
  })()
}

process.on('SIGINT', () => {
  if (shuttingDown) process.exit(130)
  shutdown(0)
})
process.on('SIGTERM', () => shutdown(0))

function start(name, command, args, options = {}) {
  const child = spawn(command, args, {
    stdio: 'inherit',
    detached: process.platform !== 'win32',
    ...options,
  })
  children.push({ name, child })
  child.on('error', (error) => {
    console.error(`[dev] ${name} 启动失败：${error.message}`)
    shutdown(1)
  })
  child.on('exit', (code, signal) => {
    if (shuttingDown) return
    console.error(`[dev] ${name} 已退出（code=${code ?? 'null'} signal=${signal ?? 'none'}）`)
    shutdown(code ?? 1)
  })
  return child
}

async function waitForHttp(url, timeoutMs, label) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if (shuttingDown) throw new Error(`${label} 已停止`)
    try {
      const response = await fetch(url, { signal: AbortSignal.timeout(1000) })
      if (response.ok) return
    } catch {
      // 还没起来，继续等
    }
    await delay(200)
  }
  throw new Error(`${label} 在 ${Math.round(timeoutMs / 1000)} 秒内未就绪：${url}`)
}

try {
  // 1) 先准备 Electron 主进程 / preload 产物：
  //    干净安装时 desktop/dist 不存在，直接 `electron .` 会因 main 指向缺失文件而启动失败。
  console.log('[dev] 构建桌面壳（main + preload）…')
  execFileSync(process.execPath, [path.join(root, 'scripts', 'build_desktop.mjs')], {
    cwd: root,
    stdio: 'inherit',
    env: { ...process.env, ELECTRON_RUN_AS_NODE: undefined },
  })
  for (const [label, file] of [
    ['main', desktopMain],
    ['preload', desktopPreload],
  ]) {
    if (!existsSync(file)) {
      throw new Error(`桌面壳 ${label} 产物缺失：${path.relative(root, file)}`)
    }
  }

  // 2) 再构建 Go 引擎
  mkdirSync(path.dirname(engineBin), { recursive: true })
  // 冒烟且目录由本次运行创建时才预建 userData；调用方显式目录一律不碰（交给 Electron 自行创建）。
  if (isInsideRunRoot(startup, startup.userDataDir)) {
    mkdirSync(startup.userDataDir, { recursive: true })
  }
  console.log('[dev] 构建 Go 引擎…')
  execFileSync('go', ['build', '-o', engineBin, './cmd/ipcheck-engine'], {
    cwd: engineDir,
    stdio: 'inherit',
    env: { ...process.env, CGO_ENABLED: '0' },
  })

  console.log(`[dev] 启动引擎 127.0.0.1:${port}`)
  start('engine', engineBin, ['--dev', '--port', String(port)], {
    cwd: engineDir,
    env: engineEnvFromPlan(startup, process.env, {
      IPCHECK_TOKEN: token,
      IPCHECK_LOG_LEVEL: process.env.IPCHECK_LOG_LEVEL ?? 'info',
    }),
  })
  await waitForHttp(`http://127.0.0.1:${port}/healthz`, 20000, '引擎')

  console.log('[dev] 启动 Vite 开发服务器')
  start('frontend', process.execPath, [viteLauncher], { cwd: root })
  await waitForHttp(devUrl, 60000, 'Vite')

  console.log('[dev] 启动 Electron')
  const electronEnv = electronEnvFromPlan(startup, process.env, {
    VITE_DEV_SERVER_URL: devUrl,
    IPCHECK_ENGINE_EXTERNAL: '1',
    IPCHECK_ENGINE_URL: `http://127.0.0.1:${port}`,
    IPCHECK_TOKEN: token,
  })
  delete electronEnv.ELECTRON_RUN_AS_NODE
  // 仅用于受限环境（容器/CI 不允许 Chromium 沙盒）的逃生口；
  // 产品 webPreferences.sandbox 始终为 true，这里不改变产品配置。
  const extraElectronArgs = (process.env.IPCHECK_ELECTRON_ARGS ?? '').trim()
  const electronArgs = extraElectronArgs ? extraElectronArgs.split(/\s+/) : []
  if (electronArgs.length > 0) {
    console.log(`[dev] 追加 Electron 参数（受限环境用）：${electronArgs.join(' ')}`)
  }
  start('desktop', process.execPath, [electronCli, ...electronArgs, '.'], {
    cwd: path.join(root, 'desktop'),
    env: electronEnv,
  })

  console.log(`[dev] 就绪：界面 ${devUrl} · 引擎 http://127.0.0.1:${port}`)
  console.log('[dev] 关闭窗口不会退出 macOS 应用；按 Ctrl+C 或 Cmd+Q 结束全部进程。')
} catch (error) {
  console.error(`[dev] ${error instanceof Error ? error.message : String(error)}`)
  console.error(`[dev] 若端口被占用：lsof -nP -iTCP:${port} -sTCP:LISTEN`)
  shutdown(1)
}
