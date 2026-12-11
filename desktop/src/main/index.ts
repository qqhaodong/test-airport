import { Menu, app, BrowserWindow, nativeImage, protocol, screen, session, shell, dialog } from 'electron'
import type { MenuItemConstructorOptions, NativeImage } from 'electron'
import { mkdirSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import type { EngineState } from '@ipcheck/contracts'
import { EngineSupervisor } from './engine'
import type { ProxyResolvingSession } from './proxy-resolver'
import { registerIpc } from './ipc'
import { registerAppProtocol } from './protocol'
import { hardenSession } from './security'
import { runRecoveryEvidence } from './recovery-evidence'
import { createAppTray } from './tray'
import type { TrayController } from './tray'
import { NEW_CHECK_ROUTE, buildAppMenuItems } from './app-menu'
import { captureTrayEvidence, trayEvidencePath } from './tray-evidence'
import { collectRunningEvidence, collectCancelFinalEvidence, listNodeIds, seedNodes, startEvidenceRun } from './tray-run-evidence'
import type { RunEvidenceReport, CancelFinalReport } from './tray-run-evidence'
import { captureNativeQuitDialog } from './tray-native-evidence'
import { IPC, isSafeExternalUrl, isTrustedRendererUrl } from '../shared/ipc-contract'
import { engineBinaryPath } from './target'
import { engineBinaryName } from '../../../scripts/lib/target.mjs'
import { applyMacDockIcon, resolveAppIconPaths } from './app-icon'
import { buildContextMenuTemplate } from './context-menu'
import { MINIMUM_WINDOW_SIZE, resolveInitialWindowSize } from './window-size'
import { createBeforeQuitHandler, registerBeforeQuitListener } from './quit-flow'

const devServerUrl = process.env.VITE_DEV_SERVER_URL
const smokeMode = process.env.IPCHECK_SMOKE === '1'
const recoveryEvidence = process.env.IPCHECK_RECOVERY_EVIDENCE === '1'
const trayEvidence = process.env.IPCHECK_TRAY_EVIDENCE === '1'
/** 仅用于取证报告：记录本次 Electron 实际带了哪些启动参数（含宿主限制导致的 --no-sandbox）。 */
const electronArgs = process.argv.filter((arg) => arg.startsWith('--'))

/** 冒烟期间收集渲染进程控制台消息，用于确认 CSP 没有静默拦截资源。 */
const consoleMessages: Array<{ level: string; message: string }> = []

function recordConsoleMessage(args: unknown[]): void {
  const detail = args[0] as { level?: unknown; message?: unknown } | undefined
  if (detail && typeof detail === 'object' && typeof detail.message === 'string') {
    consoleMessages.push({ level: String(detail.level ?? ''), message: detail.message })
    return
  }
  // 旧签名：(event, level, message, line, sourceId)
  consoleMessages.push({ level: String(args[1] ?? ''), message: String(args[2] ?? '') })
}

if (process.env.IPCHECK_USER_DATA) {
  app.setPath('userData', path.resolve(process.env.IPCHECK_USER_DATA))
}

app.setName('IPCheck')

const appIconPaths = () =>
  resolveAppIconPaths({
    isPackaged: app.isPackaged,
    appPath: app.getAppPath(),
    resourcesPath: process.resourcesPath,
  })

protocol.registerSchemesAsPrivileged([
  {
    scheme: 'app',
    privileges: {
      standard: true,
      secure: true,
      supportFetchAPI: true,
      corsEnabled: true,
    },
  },
])

const userDataDir = () => app.getPath('userData')
const dataDir = () => path.join(userDataDir(), 'data')
const logsDir = () => path.join(userDataDir(), 'logs')

function frontendRoot(): string {
  return app.isPackaged
    ? path.join(process.resourcesPath, 'frontend')
    : path.join(app.getAppPath(), '..', 'frontend', 'dist')
}

function engineBinaryPathForApp(): string {
  if (process.env.IPCHECK_ENGINE_PATH) return path.resolve(process.env.IPCHECK_ENGINE_PATH)
  if (app.isPackaged) return path.join(process.resourcesPath, 'engine', engineBinaryName(process.platform))
  return engineBinaryPath(path.join(app.getAppPath(), '..'), process.platform, process.arch)
}

const externalEngine = process.env.IPCHECK_ENGINE_EXTERNAL === '1'

// 阶段 A：系统代理解析能力通道的专用内存 Session（惰性创建——
// session.fromPartition 必须在 app ready 之后调用，工厂在首次 spawn 时执行）。
// setProxy({mode:'system'}) 只作用于这个分区的代理解析，不写系统设置、
// 不改渲染页面 Session；resolveProxy 只读解析现有系统代理/PAC。
const createProxyBridgeSession = (): ProxyResolvingSession => {
  const memorySession = session.fromPartition('memory:proxy-bridge')
  void memorySession.setProxy({ mode: 'system' })
  return {
    resolveProxy: (url: string) => memorySession.resolveProxy(url),
  }
}

const supervisor = new EngineSupervisor({
  enginePath: engineBinaryPathForApp(),
  dataDir: dataDir(),
  logsDir: logsDir(),
  appVersion: app.getVersion(),
  proxyBridgeSessionFactory: externalEngine ? undefined : createProxyBridgeSession,
  ...(externalEngine
    ? {
        externalUrl: process.env.IPCHECK_ENGINE_URL,
        externalToken: process.env.IPCHECK_TOKEN,
      }
    : {}),
})

let mainWindow: BrowserWindow | null = null
let tray: TrayController | null = null
/** 托盘「退出并中止」/ 确认框已走完，下一次 before-quit 直接清理。 */
let quitConfirmed = false

function broadcastEngineState(state: EngineState): void {
  for (const window of BrowserWindow.getAllWindows()) {
    if (!window.isDestroyed()) {
      window.webContents.send(IPC.engineState, state)
    }
  }
}

supervisor.on('state', broadcastEngineState)

async function createWindow(): Promise<BrowserWindow> {
  const { workAreaSize } = screen.getPrimaryDisplay()
  // 默认 1280×800、原生最小 1024×680；工作区更小时逐轴收缩，见 window-size.ts。
  const { width, height } = resolveInitialWindowSize(workAreaSize)

  const window = new BrowserWindow({
    width,
    height,
    minWidth: MINIMUM_WINDOW_SIZE.width,
    minHeight: MINIMUM_WINDOW_SIZE.height,
    show: false,
    title: 'IPCheck 节点体检台',
    icon: appIconPaths().png,
    // macOS: 隐藏标题栏但保留红绿灯；Windows/Linux: 使用系统标题栏
    ...(process.platform === 'darwin'
      ? { titleBarStyle: 'hiddenInset' as const, trafficLightPosition: { x: 18, y: 19 } }
      : {}),
    backgroundColor: '#f5f5f7',
    webPreferences: {
      preload: path.join(__dirname, '../preload/index.cjs'),
      contextIsolation: true,
      sandbox: true,
      nodeIntegration: false,
      webSecurity: true,
      spellcheck: false,
      ...(smokeMode ? { backgroundThrottling: false } : {}),
    },
  })
  mainWindow = window

  window.once('ready-to-show', () => window.show())
  window.on('closed', () => {
    if (mainWindow === window) mainWindow = null
  })

  window.webContents.setWindowOpenHandler(({ url }) => {
    if (isSafeExternalUrl(url)) {
      void shell.openExternal(url)
    }
    return { action: 'deny' }
  })

  window.webContents.on('will-navigate', (event, url) => {
    if (!isTrustedRendererUrl(url, devServerUrl)) {
      event.preventDefault()
    }
  })

  window.webContents.on('will-attach-webview', (event) => {
    event.preventDefault()
  })

  window.webContents.on('context-menu', (_event, params) => {
    const template = buildContextMenuTemplate(params)
    if (template.length === 0) return
    Menu.buildFromTemplate(template).popup({ window })
  })

  if (smokeMode) {
    window.webContents.on('console-message', (...args: unknown[]) => {
      recordConsoleMessage(args)
    })
    window.webContents.once('did-finish-load', () => {
      void captureSmoke(window)
    })
  }

  if (recoveryEvidence) {
    window.webContents.once('did-finish-load', () => {
      void runRecoveryEvidence({
        window,
        supervisor,
        dataDir: dataDir(),
        outDir: path.resolve(
          process.env.IPCHECK_RECOVERY_OUT ??
            path.join(process.cwd(), 'docs/evidence/m0gate-recovery'),
        ),
        electronArgs,
      }).finally(() => app.quit())
    })
  }

  if (devServerUrl) {
    await window.loadURL(devServerUrl)
  } else {
    await window.loadURL('app://ipcheck/')
  }
  return window
}

/**
 * 把主窗口带到前台；窗口已被关掉就重建一个，再按需切页。
 *
 * 托盘菜单里所有「打开某处」都走这里：不这么做的话，窗口关掉之后点菜单
 * 只会亮一下图标，用户会觉得托盘是坏的。
 */
async function showMainWindow(route?: string): Promise<void> {
  let window = mainWindow && !mainWindow.isDestroyed() ? mainWindow : null
  if (!window) {
    window = await createWindow()
    window.webContents.once('did-finish-load', () => {
      if (route) window?.webContents.send(IPC.navigate, route)
      window?.show()
    })
    return
  }
  if (window.isMinimized()) window.restore()
  window.show()
  window.focus()
  if (!route) return
  if (window.webContents.isLoading()) {
    window.webContents.once('did-finish-load', () => window?.webContents.send(IPC.navigate, route))
  } else {
    window.webContents.send(IPC.navigate, route)
  }
}

/**
 * 托盘取证（`pnpm evidence:m5-tray`）：等引擎就绪、刷一次真实快照、落 JSON，然后退出。
 * 退出走的是产品自己的 before-quit 清理链路，顺带证明「确认退出后引擎被停掉」。
 *
 * 三种模式可叠加（v1 审查问题 6 要求「真跑任务 + 三枚按钮 + 内核清理」都有证据）：
 *   - 默认：静态口径（菜单项、快捷键、退出确认文案）；
 *   - `IPCHECK_TRAY_EVIDENCE_RUN=1`：真的导入节点、起一次检查、逐帧采样托盘进度；
 *   - `IPCHECK_TRAY_EVIDENCE_EXIT=0|1|2`：脚本化点第 N 枚退出按钮，记录动作与后果。
 */
async function runTrayEvidence(): Promise<void> {
  let exitMode = false
  let keptRunningMs = 0
  let runEvidenceReport: RunEvidenceReport | null = null
  let cancelFinalReport: CancelFinalReport | null = null
  let exitTrace: ReturnType<TrayController['exitTrace']> = null
  const exitChoice = process.env.IPCHECK_TRAY_EVIDENCE_EXIT
  const wantRun = process.env.IPCHECK_TRAY_EVIDENCE_RUN === '1'
  const wantNative = process.env.IPCHECK_TRAY_EVIDENCE_NATIVE === '1'
  const wantCancelFinal = process.env.IPCHECK_TRAY_EVIDENCE_CANCEL_FINAL === '1'
  try {
    await new Promise((resolve) => setTimeout(resolve, 3000))
    await tray?.refresh()
    const outPath = process.env.IPCHECK_TRAY_OUT ?? trayEvidencePath()
    mkdirSync(path.dirname(outPath), { recursive: true })
    if (wantNative && tray) {
      // 真弹窗取证：应用内只负责「真起任务 → 落输入标记 → 弹真窗」。
      // 真模态会冻结本进程的 JS 循环（这正是它是真模态的证据），所以截屏、
      // 存活探测与最终报告由外层取证脚本完成；正常情况下下面这行永不返回。
      app.focus({ steal: true })
      mainWindow?.show()
      await captureNativeQuitDialog({
        controller: tray,
        source: { baseUrl: supervisor.getConfig().apiBase, token: supervisor.getConfig().token },
        outDir: path.resolve(
          process.env.IPCHECK_TRAY_NATIVE_OUT ?? path.join(process.cwd(), 'docs/evidence/m5-tray/native'),
        ),
        appVersion: app.getVersion(),
        electronArgs,
      })
      // 只有准备阶段失败（marker 里带 error）才会走到这里：如实退出，外层据此判失败。
      return
    }
    if (wantRun && tray) {
      const controller = tray
      // 一次真检查：节点是本机生成的链接（paste 导入，不触网），
      // 内核缺失时每个节点都会如实失败——但进度是引擎真实推的，不是摆拍。
      // 节点数给足（本机实测每节点亚毫秒即失败）：任务太短的话采样窗口里
      // 只有一帧「正在检查」，证明不了进度真的前进过。
      runEvidenceReport = await collectRunningEvidence(
        { baseUrl: supervisor.getConfig().apiBase, token: supervisor.getConfig().token },
        () => controller.refresh(),
        { nodes: 8000 },
      )
      process.stdout.write(
        `[tray] run evidence: seeded=${runEvidenceReport.seeded} samples=${runEvidenceReport.samples.length} status=${runEvidenceReport.finalStatus}\n`,
      )
    }
    if (wantCancelFinal && tray) {
      // 取消终态取证（attempt2 / rework1）：真导入 → 真起任务 → 真取消（202）
      // → 轮询**同一个 runId**直到 canceled 终态，任务快照如实带回。
      // attempt1 只证明了「取消请求被接受」，审查指出缺终态与持久化证据。
      cancelFinalReport = await collectCancelFinalEvidence(
        { baseUrl: supervisor.getConfig().apiBase, token: supervisor.getConfig().token },
      )
      process.stdout.write(
        `[tray] cancel-final: runId=${cancelFinalReport.runId} cancel=${cancelFinalReport.cancelStatus} final=${cancelFinalReport.finalStatus || '(超时)'} error=${cancelFinalReport.error ?? ''}\n`,
      )
    }
    if (exitChoice !== undefined && exitChoice !== '' && tray) {
      const controller = tray
      // 脚本化点按钮：走的是和真实弹窗完全相同的 resolveExitAction 分支。
      exitMode = true
      // 关键取证（attempt3）：**先起一次真检查，再立刻退出**，故意不刷托盘缓存。
      // 这样缓存里一定是「空闲」，只有 requestQuit 自己现读才能看到这次任务——
      // 正是独立复现的那条路径。能不能取消掉，看 exitTrace.cancelled。
      if (process.env.IPCHECK_TRAY_EVIDENCE_LIVE_RUN === '1') {
        const liveSource = {
          baseUrl: supervisor.getConfig().apiBase,
          token: supervisor.getConfig().token,
        }
        const seeded = await seedNodes(
          liveSource,
          Number.parseInt(process.env.IPCHECK_TRAY_EVIDENCE_NODES ?? '3000', 10),
        )
        const ids = await listNodeIds(liveSource)
        const runId = await startEvidenceRun(liveSource, ids)
        process.stdout.write(`[tray] live run ${runId} seeded=${seeded.nodes}\n`)
      }
      // requestQuit 直接返回痕迹：点「退出并中止」之后 tray 会被 before-quit 销毁，
      // 那之后再调 tray.exitTrace() 只会拿到 null。
      // 取消终态取证（attempt3/rework2）：**不在应用内轮询**——confirmQuit 同步
      // 触发 before-quit，引擎监听器随即关闭，HTTP 轮询必然 ECONNREFUSED（实测）。
      // 改由外层取证脚本在应用退出后直接读引擎落库的 check_runs 表（见
      // capture-m5-tray.mjs）：退出路径取消的 runId 必须以 canceled 终态落库，
      // 与本轮实现的结果持久化（PRD「已完成的结果会保留」）互为证据。
      exitTrace = await controller.requestQuit()
      // 「取消 / 保留在托盘」不许把引擎停掉：这里读的就是壳层自己的引擎状态。
      const engineAfterDialog = supervisor.getState()
      const startedAt = Date.now()
      if (exitTrace?.action === 'quit') {
        // 走的是 confirmQuit → before-quit 清理链，JSON 要在这之前落盘。
        captureTrayEvidence({
          tray: controller,
          outPath,
          electronArgs,
          appVersion: app.getVersion(),
          extras: { runEvidence: runEvidenceReport, cancelFinal: cancelFinalReport, exitTrace, engineAfterDialog },
        })
        return
      }
      // 取消/保留在托盘：先如实记下「应用还在跑、引擎还活着」，再收尾退出。
      await new Promise((resolve) => setTimeout(resolve, 1200))
      keptRunningMs = Date.now() - startedAt
      captureTrayEvidence({
        tray: controller,
        outPath,
        electronArgs,
        appVersion: app.getVersion(),
        extras: { runEvidence: runEvidenceReport, cancelFinal: cancelFinalReport, exitTrace, engineAfterDialog, appKeptRunningMs: keptRunningMs },
      })
      process.stdout.write(`[tray] exit evidence: ${exitTrace?.action} kept=${keptRunningMs}ms\n`)
    } else if (tray) {
      captureTrayEvidence({
        tray,
        outPath,
        electronArgs,
        appVersion: app.getVersion(),
        extras: { runEvidence: runEvidenceReport, cancelFinal: cancelFinalReport },
      })
      process.stdout.write(`[tray] evidence: ${outPath}\n`)
    }
  } catch (error) {
    console.error('[tray] evidence failed', error)
    process.exitCode = 1
  } finally {
    // exitMode 下「取消/保留在托盘」本来不该退出，取证窗口结束由这里收尾。
    if (!exitMode || exitTrace?.action !== 'quit') {
      quitConfirmed = true
      app.quit()
    }
  }
}

interface SmokeSummary {
  title: string
  nav: string[]
  heading: string
  bodyText: string
  theme: string
}

interface SmokePage {
  route: string
  theme: string
  heading: string
  active: string
  textLength: number
  screenshot: string
}

/** 七个一级页面 × 明暗两套主题：任何一页空白或标题缺失都算冒烟失败。 */
const SMOKE_ROUTES = [
  '/overview',
  '/nodes',
  '/runs',
  '/trends',
  '/recommend',
  '/export',
  '/settings',
] as const

async function waitForSmokePaint(window: BrowserWindow): Promise<void> {
  window.webContents.invalidate()
  let timeout: NodeJS.Timeout | undefined
  try {
    await Promise.race([
      window.webContents.executeJavaScript(
        'new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(() => resolve(true))))',
      ),
      new Promise<never>((_resolve, reject) => {
        timeout = setTimeout(() => reject(new Error('smoke repaint timed out after 1000ms')), 1000)
      }),
    ])
  } finally {
    if (timeout) clearTimeout(timeout)
  }
}

async function captureSmoke(window: BrowserWindow): Promise<void> {
  try {
    await new Promise((resolve) => setTimeout(resolve, 1500))
    const primaryOut = path.resolve(
      process.env.IPCHECK_SMOKE_OUT ?? path.join(process.cwd(), 'docs/evidence/m0-overview.png'),
    )
    const evidenceDir = path.dirname(primaryOut)
    const baseName = path.basename(primaryOut, path.extname(primaryOut))
    mkdirSync(evidenceDir, { recursive: true })

    const shot = async (fileName: string): Promise<string> => {
      await waitForSmokePaint(window)
      const image = await window.webContents.capturePage()
      const target = path.join(evidenceDir, `${fileName}.png`)
      writeFileSync(target, image.toPNG())
      return target
    }

    // 关闭首检引导遮罩（如果存在）
    const guidePresent = await window.webContents.executeJavaScript(`
      !!document.querySelector('[data-testid="first-run-guide"]')
    `)
    if (guidePresent) {
      await window.webContents.executeJavaScript(`(() => {
        const buttons = Array.from(document.querySelectorAll('.app-guide__footer button'))
        const deferButton = buttons.find(btn => btn.textContent?.includes('暂缓'))
        if (deferButton) deferButton.click()
      })()`)
      for (let i = 0; i < 30; i++) {
        const stillOpen = await window.webContents.executeJavaScript(`
          !!document.querySelector('[data-testid="first-run-guide"]')
        `)
        if (!stillOpen) break
        await new Promise((resolve) => setTimeout(resolve, 100))
      }
      await new Promise((resolve) => setTimeout(resolve, 300))
    }

    const overviewShot = await shot(baseName)
    const summary = (await window.webContents.executeJavaScript(`(() => ({
      title: document.querySelector('.app-titlebar__title')?.textContent ?? '',
      nav: Array.from(document.querySelectorAll('.app-nav__item')).map((el) => el.textContent?.trim() ?? ''),
      heading: document.querySelector('h1')?.textContent ?? '',
      bodyText: document.body.innerText.slice(0, 600),
      theme: document.documentElement.dataset.theme ?? '',
    }))()`)) as SmokeSummary

    const pagesDir = path.join(evidenceDir, `${baseName}-pages`)
    mkdirSync(pagesDir, { recursive: true })
    const pages: SmokePage[] = []
    const screenshotPaths: string[] = []

    const NAV_LABELS: Record<string, string> = {
      '/overview': '概览',
      '/nodes': '节点',
      '/runs': '检查',
      '/trends': '趋势',
      '/recommend': '推荐',
      '/export': '导出',
      '/settings': '设置',
    }

    for (const theme of ['light', 'dark'] as const) {
      const themeLabel = theme === 'light' ? '浅色' : '深色'
      const themeClicked = await window.webContents.executeJavaScript(`(() => {
        const themeButtons = document.querySelectorAll('.app-titlebar__actions button')
        const targetButton = Array.from(themeButtons).find(btn => 
          btn.textContent?.includes(${JSON.stringify(themeLabel)})
        )
        if (targetButton) {
          targetButton.click()
          return true
        }
        return false
      })()`)
      
      if (!themeClicked) {
        throw new Error(`找不到主题按钮：${themeLabel}`)
      }
      
      // 等待主题切换完成
      let themeReady = false
      for (let attempt = 0; attempt < 15; attempt++) {
        const currentTheme = await window.webContents.executeJavaScript(`
          document.documentElement.dataset.theme
        `)
        if (currentTheme === theme) {
          themeReady = true
          break
        }
        await new Promise((resolve) => setTimeout(resolve, 100))
      }
      
      if (!themeReady) {
        throw new Error(`主题未切换到 ${theme}`)
      }
      
      await new Promise((resolve) => setTimeout(resolve, 400))

      for (const route of SMOKE_ROUTES) {
        const navLabel = NAV_LABELS[route]
        const navClicked = await window.webContents.executeJavaScript(`(() => {
          const navItems = Array.from(document.querySelectorAll('.app-nav__item'))
          const targetNav = navItems.find(item => item.textContent?.includes(${JSON.stringify(navLabel)}))
          if (targetNav) {
            targetNav.click()
            return true
          }
          return false
        })()`)
        
        if (!navClicked) {
          throw new Error(`找不到导航项：${navLabel}`)
        }

        // 等待路由、aria-current 和 h1 对应
        let ready = false
        for (let i = 0; i < 25; i++) {
          const status = await window.webContents.executeJavaScript(`(() => {
            const activeNav = document.querySelector('.app-nav__item.is-active')
            const h1 = document.querySelector('h1')
            const currentTheme = document.documentElement.dataset.theme
            const currentRoute = window.location.pathname
            const activeLabel = activeNav?.textContent?.trim() ?? ''
            const guideVisible = !!document.querySelector('[data-testid="first-run-guide"]')
            return {
              hasActive: !!activeNav,
              hasH1: !!h1 && h1.textContent?.trim().length > 0,
              theme: currentTheme,
              route: currentRoute,
              activeLabel: activeLabel,
              guideVisible: guideVisible
            }
          })()`)
          
          if (status.guideVisible) {
            throw new Error(`首检引导仍然可见于 ${route} (${theme})`)
          }
          
          // /settings 会重定向到 /settings/subscriptions，需要特殊处理
          const routeMatches = route === '/settings' 
            ? status.route.startsWith('/settings')
            : status.route === route
          
          if (status.hasActive && 
              status.hasH1 && 
              status.theme === theme && 
              routeMatches &&
              status.activeLabel.includes(navLabel)) {
            ready = true
            break
          }
          await new Promise((resolve) => setTimeout(resolve, 120))
        }
        
        if (!ready) {
          throw new Error(`导航到 ${route} (${theme}) 超时或状态不匹配`)
        }
        await new Promise((resolve) => setTimeout(resolve, 600))

        const fileName = `${route.replace(/^\//, '')}-${theme}`
        const screenshot = await shot(path.join(path.basename(pagesDir), fileName))
        screenshotPaths.push(screenshot)

        const info = (await window.webContents.executeJavaScript(`(() => ({
          heading: document.querySelector('h1')?.textContent ?? '',
          active: document.querySelector('.app-nav__item.is-active')?.textContent?.trim() ?? '',
          textLength: document.body.innerText.length,
          theme: document.documentElement.dataset.theme ?? '',
        }))()`)) as Omit<SmokePage, 'route' | 'theme' | 'screenshot'>
        pages.push({ route, theme, ...info, screenshot })
      }
    }

    // 验证截图哈希唯一性
    const { readFileSync } = await import('node:fs')
    const { createHash } = await import('node:crypto')
    const hashes = new Map<string, string>()
    for (const screenshot of screenshotPaths) {
      const hash = createHash('sha256').update(readFileSync(screenshot)).digest('hex')
      const duplicate = hashes.get(hash)
      if (duplicate) {
        throw new Error(`重复截图：${screenshot} 与 ${duplicate} 哈希相同`)
      }
      hashes.set(hash, screenshot)
    }

    const cspViolations = consoleMessages
      .filter((entry) => /content security policy/i.test(entry.message))
      .map((entry) => entry.message.slice(0, 300))
    const consoleErrors = consoleMessages
      .filter((entry) => /error/i.test(entry.level))
      .map((entry) => entry.message.slice(0, 300))

    const failures: string[] = []
    if (summary.nav.length !== 7) failures.push(`导航项数量 ${summary.nav.length} ≠ 7`)
    for (const page of pages) {
      if (!page.heading) failures.push(`${page.theme} ${page.route}：h1 标题为空`)
      if (page.textLength < 40) failures.push(`${page.theme} ${page.route}：正文过短 ${page.textLength}`)
      if (!page.active) failures.push(`${page.theme} ${page.route}：导航未高亮`)
    }
    if (cspViolations.length > 0) failures.push(`CSP 违规 ${cspViolations.length} 条`)

    const report = {
      ...summary,
      screenshot: overviewShot,
      screenshots: {
        overview: overviewShot,
        pages: pages.map((page) => page.screenshot),
      },
      pages,
      consoleErrors,
      cspViolations,
      failures,
      platform: process.platform,
      arch: process.arch,
      engineStatus: supervisor.getState(),
      capturedAt: new Date().toISOString(),
    }
    const jsonPath = process.env.IPCHECK_SMOKE_JSON ?? path.join(evidenceDir, `${baseName}.json`)
    writeFileSync(jsonPath, `${JSON.stringify(report, null, 2)}\n`)

    process.stdout.write(`[smoke] 截图 ${pages.length + 1} 张：${evidenceDir}\n`)
    process.stdout.write(`[smoke] nav items: ${summary.nav.length}\n`)
    process.stdout.write(`[smoke] heading: ${summary.heading}\n`)
    process.stdout.write(`[smoke] engine: ${JSON.stringify(report.engineStatus)}\n`)
    process.stdout.write(`[smoke] csp violations: ${cspViolations.length}\n`)
    if (failures.length > 0) {
      process.stdout.write(`[smoke] 失败项：\n- ${failures.join('\n- ')}\n`)
      process.exitCode = 1
    }
  } catch (error) {
    console.error('[smoke] capture failed', error)
    process.exitCode = 1
  } finally {
    app.quit()
  }
}

/**
 * 装配应用菜单（Task 7）：「新建检查 Cmd+N」「打开体检台 Cmd+O」在应用前台时
 * 全局可用。此前 Cmd+N 只在托盘菜单项上，托盘菜单不打开就收不到快捷键。
 *
 * setApplicationMenu 会替换 Electron 默认菜单，因此保留 editMenu 角色，
 * 避免输入框的剪切/复制/粘贴在 macOS 上失效。
 *
 * 无障碍（Task 16R）：模板此前只有「打开/新建检查 + 编辑」两项，替换掉默认菜单后
 * **Cmd+加号/减号在应用内没有任何作用**（Electron 的缩放快捷键来自菜单角色），
 * 低视力用户无法放大界面（WCAG 2.1 AA 1.4.4 调整文本大小），键盘用户也没有
 * Cmd+M / Cmd+H 这类系统标准出口（2.1.1 键盘）。这里补的是 macOS 标准菜单项
 * （关于/隐藏/显示缩放/窗口），不新增产品入口、字段、权限或步骤；缩放用显式
 * zoom 角色拼装，避免 viewMenu 顺带暴露开发者工具与重新加载。
 */
function installAppMenu(): void {
  const items = buildAppMenuItems({
    openApp: () => void showMainWindow(),
    newCheck: () => void showMainWindow(NEW_CHECK_ROUTE),
  })
  const template: MenuItemConstructorOptions[] = [
    {
      label: app.name,
      submenu: [
        { role: 'about', label: '关于 IPCheck' },
        { type: 'separator' },
        ...items.map((item) => ({
          label: item.label,
          ...(item.accelerator ? { accelerator: item.accelerator } : {}),
          click: () => item.click(),
        })),
        { type: 'separator' },
        { role: 'hide', label: '隐藏 IPCheck' },
        { role: 'hideOthers', label: '隐藏其他' },
        { role: 'unhide', label: '全部显示' },
        { type: 'separator' },
        { role: 'quit', label: '退出 IPCheck' },
      ],
    },
    { role: 'editMenu' },
    {
      label: '显示',
      submenu: [
        { role: 'resetZoom', label: '实际大小' },
        { role: 'zoomIn', label: '放大' },
        { role: 'zoomOut', label: '缩小' },
        { type: 'separator' },
        { role: 'togglefullscreen', label: '进入全屏幕' },
      ],
    },
    {
      label: '窗口',
      submenu: [
        { role: 'minimize', label: '最小化' },
        { role: 'zoom', label: '缩放' },
        { type: 'separator' },
        { role: 'front', label: '前置全部窗口' },
      ],
    },
  ]
  Menu.setApplicationMenu(Menu.buildFromTemplate(template))
}

async function bootstrap(): Promise<void> {
  await app.whenReady()
  const icon = nativeImage.createFromPath(appIconPaths().png)
  const macDock = app.dock
  const dock = macDock
    ? { setIcon: (image: NativeImage) => macDock.setIcon(image) }
    : undefined
  applyMacDockIcon(process.platform, dock, icon)
  hardenSession(session.defaultSession)
  registerAppProtocol(frontendRoot())
  installAppMenu()
  registerIpc({
    supervisor,
    devServerUrl,
    revealRoots: [logsDir(), dataDir()],
  })
  await supervisor.start()
  await createWindow()

  // 托盘在窗口之后建：菜单里的「打开体检台」需要 window，而窗口未建时的
  // 重建逻辑就在 showMainWindow 里，两边不会互相等。
  tray = createAppTray({
    supervisor,
    showWindow: (route) => void showMainWindow(route),
    stayInTray: () => {
      for (const window of BrowserWindow.getAllWindows()) {
        if (!window.isDestroyed()) window.hide()
      }
    },
    confirmQuit: () => {
      quitConfirmed = true
      app.quit()
    },
  })

  app.on('activate', () => {
    if (BrowserWindow.getAllWindows().length === 0) {
      void showMainWindow()
    }
  })

  if (trayEvidence) void runTrayEvidence()
}

const hasSingleInstanceLock = app.requestSingleInstanceLock()

if (!hasSingleInstanceLock) {
  app.quit()
} else {
  app.on('second-instance', () => {
    void showMainWindow()
  })

  app.on('window-all-closed', () => {
    if (process.platform !== 'darwin') app.quit()
  })

  /**
   * 退出清理（PRD 5.3.1（3）③）。
   *
   * 有检查在跑时先弹与托盘同一套三按钮确认框：取消/保留在托盘都不退出，
   * 「退出并中止」会先在 tray 里让引擎取消任务，再回到这里停 sidecar。
   * 清理顺序固定为：停引擎（发 /internal/shutdown、等退出、必要时杀进程组）→ 退出。
   *
   * 状态读不到时也走确认框：`run === null` 既可能是空闲也可能是没读到，
   * 只有 `runKnown === true` 且没有 run 才算「确实空闲」，否则按未知保守确认。
   */
  const attemptQuit = createBeforeQuitHandler({
    isQuitConfirmed: () => quitConfirmed,
    setQuitConfirmed: (confirmed) => {
      quitConfirmed = confirmed
    },
    hasTray: () => tray !== null,
    hasActiveOrUnknownRun: async () => {
      // 退出判定必须现读：托盘缓存最多 5 秒前，那段窗口里刚起的检查会被漏掉。
      const snapshot = await tray!.freshSnapshot().catch(() => tray?.snapshot())
      const running = snapshot?.run ?? null
      // snapshot 为 undefined（tray 已被销毁）时同样按未知处理。
      return Boolean(running) || (snapshot ? !snapshot.runKnown : true)
    },
    requestTrayQuit: async () => {
      await tray?.requestQuit()
    },
    stopEngine: () => supervisor.stop(),
    reportStopFailure: async (error) => {
      quitConfirmed = false
      console.error('[main] supervisor.stop() 失败，取消退出:', error)
      const response = await dialog.showMessageBox({
        type: 'error',
        message: '引擎停止失败',
        detail: error instanceof Error ? error.message : String(error),
        buttons: ['重试退出', '取消'],
        defaultId: 1,
        cancelId: 1,
      })
      return response.response === 0
    },
    onQuit: () => {
      tray?.destroy()
      tray = null
      app.exit(typeof process.exitCode === 'number' ? process.exitCode : 0)
    },
  })

  registerBeforeQuitListener(app, attemptQuit)

  void bootstrap().catch((error: unknown) => {
    console.error('bootstrap failed', error)
    app.exit(1)
  })
}
