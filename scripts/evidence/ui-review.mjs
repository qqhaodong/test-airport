/**
 * Stitch 视觉审查证据脚本：真实 Electron 窗口截图 + 布局度量 + 原生尺寸矩阵。
 *
 * 设计约束（与任务要求一致）：
 *   - 截图来自真实 Electron 渲染进程（CDP Page.captureScreenshot），不是浏览器缩放或 emulation。
 *   - 窗口尺寸走主进程 Node inspector 的 `BrowserWindow.setBounds`（原生外框尺寸），
 *     并同时读取 `getBounds()/getContentBounds()` 与渲染层 `innerWidth/innerHeight` 复核。
 *   - 引擎是仓库内隔离假引擎（只监听回环、零真实外网），界面数据不代表真实节点结论。
 *   - 每次运行写入 `docs/evidence/ui-review/<run>/`，不覆盖任何既有证据目录。
 *
 * 用法：
 *   node scripts/evidence/ui-review.mjs --phase=baseline --run=20261108-before
 *   node scripts/evidence/ui-review.mjs --phase=matrix --run=20261108-matrix --sizes=1280x820,768x560
 *   node scripts/evidence/ui-review.mjs --phase=probe  --run=tmp-probe --sizes=760x540
 */
import { spawn } from 'node:child_process'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import os from 'node:os'

const ROOT = path.resolve(import.meta.dirname, '../..')
const ELECTRON = path.join(ROOT, 'node_modules/electron/dist/Electron.app/Contents/MacOS/Electron')
const APP = path.join(ROOT, 'desktop')
const FIXTURE = path.join(ROOT, 'scripts/evidence/fixtures/ui-review-engine.py')

const argv = process.argv.slice(2)
const arg = (name, fallback = '') => {
  const hit = argv.find((item) => item.startsWith(`--${name}=`))
  return hit ? hit.slice(name.length + 3) : fallback
}
const PHASE = arg('phase', 'baseline')
const RUN = arg('run', `${new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19)}-${PHASE}`)
const OUT = path.join(ROOT, 'docs/evidence/ui-review', RUN)
const THEMES = (arg('themes', 'light,dark')).split(',').filter(Boolean)
const SIZE_ARG = arg('sizes', '')
const PAGE_ARG = arg('pages', '')
const USER_DATA = process.env.UIR_USER_DATA ?? path.join(os.tmpdir(), `uir-${RUN.replace(/[^\w-]/g, '')}`)
const CDP_PORT = Number(process.env.UIR_CDP_PORT ?? 9450 + (process.pid % 300))
const INSPECT_PORT = CDP_PORT + 400

mkdirSync(OUT, { recursive: true })

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))
const logLines = []
const results = []
let failures = 0
let electronChild = null

/** 兜底：卡死时不要留下 Electron / 假引擎进程。 */
const watchdog = setTimeout(() => {
  console.error('[ui-review] 超时退出（10 分钟）')
  try {
    electronChild?.kill('SIGTERM')
  } catch { /* 忽略 */ }
  process.exit(2)
}, 10 * 60 * 1000)
watchdog.unref?.()

function stopChild() {
  try {
    electronChild?.kill('SIGTERM')
  } catch { /* 忽略 */ }
}
process.on('SIGINT', () => { stopChild(); process.exit(130) })
process.on('SIGTERM', () => { stopChild(); process.exit(143) })
process.on('exit', stopChild)
function log(line) {
  logLines.push(line)
  console.log(line)
}

/* ------------------------------------------------------------------ *
 * CDP 客户端
 * ------------------------------------------------------------------ */
function makeClient(wsUrl) {
  const ws = new WebSocket(wsUrl)
  let nextId = 0
  const pending = new Map()
  ws.addEventListener('message', (event) => {
    const message = JSON.parse(event.data)
    if (message.id && pending.has(message.id)) {
      const { resolve, reject, timer } = pending.get(message.id)
      clearTimeout(timer)
      pending.delete(message.id)
      if (message.error) reject(new Error(`${message.error.message}`))
      else resolve(message.result)
    }
  })
  return {
    ws,
    open: () => new Promise((resolve, reject) => {
      ws.addEventListener('open', resolve, { once: true })
      ws.addEventListener('error', reject, { once: true })
    }),
    send(method, params = {}, timeoutMs = 20000) {
      const id = ++nextId
      return new Promise((resolve, reject) => {
        const timer = setTimeout(() => {
          pending.delete(id)
          reject(new Error(`CDP 超时: ${method}`))
        }, timeoutMs)
        pending.set(id, { resolve, reject, timer })
        ws.send(JSON.stringify({ id, method, params }))
      })
    },
    close: () => ws.close(),
  }
}

async function evaluate(client, expression) {
  const result = await client.send('Runtime.evaluate', {
    expression,
    returnByValue: true,
    awaitPromise: true,
    includeCommandLineAPI: true,
  })
  if (result.exceptionDetails) {
    throw new Error(`页面异常: ${result.exceptionDetails.exception?.description ?? result.exceptionDetails.text}`)
  }
  return result.result?.value
}

/* ------------------------------------------------------------------ *
 * 主进程（Node inspector）：原生窗口尺寸
 * ------------------------------------------------------------------ */
async function mainEval(main, expression) {
  const result = await main.send('Runtime.evaluate', {
    expression,
    returnByValue: true,
    includeCommandLineAPI: true,
  })
  if (result.exceptionDetails) throw new Error(`主进程异常: ${result.exceptionDetails.text}`)
  return result.result?.value
}

const windowStateExpr = `(() => {
  const { BrowserWindow, screen } = require('electron')
  const win = BrowserWindow.getAllWindows()[0]
  const display = screen.getPrimaryDisplay()
  return {
    bounds: win.getBounds(),
    contentBounds: win.getContentBounds(),
    minimumSize: win.getMinimumSize(),
    maximizable: win.isMaximizable(),
    display: { size: display.size, workAreaSize: display.workAreaSize, scaleFactor: display.scaleFactor },
  }
})()`

async function setWindowSize(main, width, height, { relaxMinimum = false } = {}) {
  const expr = `(() => {
    const { BrowserWindow } = require('electron')
    const win = BrowserWindow.getAllWindows()[0]
    ${relaxMinimum ? 'win.setMinimumSize(0, 0)' : ''}
    win.setBounds({ width: ${width}, height: ${height} })
    return { bounds: win.getBounds(), contentBounds: win.getContentBounds(), minimumSize: win.getMinimumSize() }
  })()`
  const applied = await mainEval(main, expr)
  await sleep(700)
  return applied
}

/* ------------------------------------------------------------------ *
 * 页面操作
 * ------------------------------------------------------------------ */
const PAGES = [
  { key: 'overview', path: '/overview', settle: '概览' },
  { key: 'nodes', path: '/nodes', settle: '节点管理' },
  { key: 'runs', path: '/runs', settle: '检查任务' },
  { key: 'trends', path: '/trends', settle: '趋势分析' },
  { key: 'recommend', path: '/recommend', settle: '节点推荐' },
  { key: 'export', path: '/export', settle: '配置导出' },
  { key: 'export-service', path: '/export', settle: '配置导出', prep: '导出服务' },
  { key: 'export-history', path: '/export', settle: '配置导出', prep: '导出历史' },
  { key: 'settings-subscriptions', path: '/settings/subscriptions', settle: '订阅管理' },
  { key: 'settings-schedule', path: '/settings/schedule', settle: '定时任务' },
  { key: 'settings-runtime', path: '/settings/runtime', settle: '运行参数' },
  { key: 'settings-endpoints', path: '/settings/endpoints', settle: '检查端点' },
  { key: 'settings-scoring', path: '/settings/scoring', settle: '评分与推荐' },
  { key: 'settings-cache', path: '/settings/cache', settle: '缓存与数据' },
  { key: 'settings-security', path: '/settings/security', settle: '安全' },
]

async function navigate(page, client) {
  await evaluate(client, `(() => {
    window.history.pushState({}, '', ${JSON.stringify(page.path)})
    window.dispatchEvent(new PopStateEvent('popstate'))
    const main = document.querySelector('.app-main')
    if (main) main.scrollTop = 0
    return 'ok'
  })()`)
  await waitSettled(client)
  if (page.prep) {
    // 仅用于取证截图：按可见文本切换 Tab（交互可达性另有真实指针/键盘检查）。
    const clicked = await evaluate(client, `(() => {
      const label = ${JSON.stringify(page.prep)}
      const el = [...document.querySelectorAll('button, [role="tab"]')].find((node) => node.textContent.trim() === label)
      if (!el) return false
      el.click()
      return true
    })()`)
    if (!clicked) log(`  [warn] 未找到 Tab「${page.prep}」`)
    await sleep(500)
    await waitSettled(client)
  }
}

async function waitSettled(client, timeoutMs = 15000) {
  const deadline = Date.now() + timeoutMs
  let lastLength = -1
  let stable = 0
  while (Date.now() < deadline) {
    const state = await evaluate(client, `(() => ({
      ready: document.readyState,
      skeletons: document.querySelectorAll('.ui-skeleton, [data-skeleton="1"]').length,
      length: document.body.textContent.length,
      path: location.pathname,
    }))()`)
    if (state && state.ready === 'complete' && state.skeletons === 0 && state.length === lastLength) {
      stable += 1
      if (stable >= 2) return true
    } else {
      stable = 0
    }
    lastLength = state?.length ?? -1
    await sleep(220)
  }
  return false
}

async function setPreferences(client, { theme, guide }) {
  const patch = {}
  if (theme) patch.theme = theme
  if (guide) patch.guide = guide
  log(`  [prefs] theme=${theme ?? '-'} guide=${guide ?? '-'}`)
  await evaluate(client, `(() => {
    ${patch.theme ? `localStorage.setItem('ipcheck.theme', ${JSON.stringify(patch.theme)})` : ''}
    ${patch.guide ? `localStorage.setItem('ipcheck.guide.state', ${JSON.stringify(patch.guide)})` : ''}
    return 'ok'
  })()`)
  await client.send('Page.reload', { ignoreCache: false })
  log('  [prefs] 已重载页面')
  await sleep(900)
  const settled = await waitSettled(client, 20000)
  log(`  [prefs] 重载后 settled=${settled}`)
}

async function screenshot(client, name) {
  const shot = await client.send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false })
  writeFileSync(path.join(OUT, name), Buffer.from(shot.data, 'base64'))
  return name
}

/* ------------------------------------------------------------------ *
 * 度量：溢出 / 裁切 / 重叠 / 可达性
 * ------------------------------------------------------------------ */
const AUDIT_EXPR = `(() => {
  const vw = window.innerWidth
  const vh = window.innerHeight
  const doc = document.documentElement
  const round = (n) => Math.round(n * 10) / 10
  const rect = (el) => { const r = el.getBoundingClientRect(); return { x: round(r.x), y: round(r.y), w: round(r.width), h: round(r.height), right: round(r.right), bottom: round(r.bottom) } }
  const describe = (el) => ({ tag: el.tagName.toLowerCase(), cls: String(el.className || '').slice(0, 90), text: (el.textContent || '').replace(/\\s+/g, ' ').trim().slice(0, 48), ...rect(el) })
  const style = (el) => getComputedStyle(el)

  const scrollableX = (el) => { const s = style(el); return /(auto|scroll)/.test(s.overflowX) }
  const insideHScroll = (el) => {
    let p = el.parentElement
    while (p && p !== document.body) { if (scrollableX(p)) return true; p = p.parentElement }
    return false
  }

  // 1) 非预期横向溢出：右边缘越过视口（排除位于横向滚动容器内的元素）
  const overflow = []
  for (const el of document.querySelectorAll('body *')) {
    if (['SCRIPT', 'STYLE', 'PATH', 'svg', 'SVG'].includes(el.tagName)) continue
    const s = style(el)
    if (s.display === 'none' || s.visibility === 'hidden') continue
    const r = el.getBoundingClientRect()
    if (r.width < 1 || r.height < 1) continue
    if (insideHScroll(el)) continue
    if (r.right > vw + 1 || r.left < -1) {
      overflow.push(describe(el))
      if (overflow.length >= 25) break
    }
  }

  // 2) 文本被纵向裁切（overflow hidden 且内容更高）
  const clipped = []
  for (const el of document.querySelectorAll('body *')) {
    if (el.children.length > 0) continue
    const text = (el.textContent || '').trim()
    if (!text) continue
    const s = style(el)
    if (s.display === 'none' || s.visibility === 'hidden') continue
    if (!/hidden|clip/.test(s.overflowY)) continue
    if (el.scrollHeight > el.clientHeight + 2) {
      clipped.push({ ...describe(el), scrollHeight: el.scrollHeight, clientHeight: el.clientHeight })
      if (clipped.length >= 15) break
    }
  }

  // 3) 关键容器内的重叠（同一行的文字/操作互相压住）
  const overlapIn = (containerSelector) => {
    const out = []
    for (const container of document.querySelectorAll(containerSelector)) {
      const kids = [...container.children].filter((el) => {
        const s = style(el)
        const r = el.getBoundingClientRect()
        return s.display !== 'none' && s.visibility !== 'hidden' && r.width > 0 && r.height > 0
      })
      for (let i = 0; i < kids.length; i += 1) {
        for (let j = i + 1; j < kids.length; j += 1) {
          const a = kids[i].getBoundingClientRect()
          const b = kids[j].getBoundingClientRect()
          const ox = Math.min(a.right, b.right) - Math.max(a.left, b.left)
          const oy = Math.min(a.bottom, b.bottom) - Math.max(a.top, b.top)
          if (ox > 2 && oy > 2) out.push({ container: containerSelector, a: describe(kids[i]), b: describe(kids[j]), overlapX: round(ox), overlapY: round(oy) })
        }
      }
    }
    return out
  }
  const overlaps = [
    ...overlapIn('.app-titlebar__drag'),
    ...overlapIn('.app-titlebar'),
    ...overlapIn('.ui-page-header'),
    ...overlapIn('.ui-card__header'),
    ...overlapIn('.app-nav__item'),
    ...overlapIn('.app-batchbar'),
    ...overlapIn('.app-filterbar'),
  ].slice(0, 20)

  // 4) 关键区域是否完整落在视口宽度内
  const regions = {}
  for (const sel of ['.app-titlebar', '.app-sidebar', '.app-main', '.app-canvas', '.ui-page-header']) {
    const el = document.querySelector(sel)
    regions[sel] = el ? describe(el) : null
  }

  // 5) 可交互控件：横向是否被裁 / 是否有元素压住它的中心点
  const controls = []
  const nodes = [...document.querySelectorAll('button, [role="tab"], a.app-nav__item, input, select, textarea')]
  for (const el of nodes) {
    const s = style(el)
    if (s.display === 'none' || s.visibility === 'hidden') continue
    const r = el.getBoundingClientRect()
    if (r.width < 2 || r.height < 2) continue
    if (r.bottom < 0 || r.top > vh) continue
    if (r.right > vw + 1 || r.left < -1) {
      controls.push({ ...describe(el), issue: 'horizontal-clip' })
      continue
    }
    // 只测视口内元素；中心点被别的元素覆盖说明被遮挡
    const cx = r.left + r.width / 2
    const cy = r.top + Math.min(r.height / 2, 10)
    if (cy < 0 || cy > vh) continue
    const hit = document.elementFromPoint(cx, cy)
    if (hit && hit !== el && !el.contains(hit) && !hit.contains(el)) {
      const hs = style(hit)
      if (hs.pointerEvents !== 'none') controls.push({ ...describe(el), issue: 'covered', by: describe(hit) })
    }
  }

  return {
    viewport: { width: vw, height: vh, dpr: window.devicePixelRatio },
    outer: { width: window.outerWidth, height: window.outerHeight },
    screen: { width: screen.width, height: screen.height, availWidth: screen.availWidth, availHeight: screen.availHeight },
    document: { scrollWidth: doc.scrollWidth, clientWidth: doc.clientWidth, scrollHeight: doc.scrollHeight, clientHeight: doc.clientHeight },
    bodyText: document.body.textContent.replace(/\\s+/g, ' ').trim().length,
    overflow,
    clipped,
    overlaps,
    regions,
    controls: controls.slice(0, 20),
    controlCount: nodes.length,
  }
})()`

async function audit(client) {
  return evaluate(client, AUDIT_EXPR)
}

function auditVerdict(metrics) {
  const problems = []
  if (metrics.document.scrollWidth > metrics.document.clientWidth + 1) {
    problems.push(`文档横向溢出 ${metrics.document.scrollWidth}>${metrics.document.clientWidth}`)
  }
  if (metrics.overflow.length > 0) problems.push(`${metrics.overflow.length} 个元素越过视口右/左边缘`)
  if (metrics.overlaps.length > 0) problems.push(`${metrics.overlaps.length} 处容器内元素重叠`)
  if (metrics.clipped.length > 0) problems.push(`${metrics.clipped.length} 处文本被纵向裁切`)
  if (metrics.controls.length > 0) problems.push(`${metrics.controls.length} 个控件被裁切/遮挡`)
  return problems
}

/* ------------------------------------------------------------------ *
 * 启动
 * ------------------------------------------------------------------ */
async function launch() {
  mkdirSync(USER_DATA, { recursive: true })
  const engine = path.join(USER_DATA, 'engine.sh')
  writeFileSync(engine, `#!/bin/sh\nexec /usr/bin/python3 ${JSON.stringify(FIXTURE)} "$@"\n`, { mode: 0o700 })

  const env = { ...process.env }
  delete env.ELECTRON_RUN_AS_NODE
  // 宿主内 Chromium sandbox 不可用（Operation not permitted），仅本取证窗口降级；
  // 产品默认启动参数不含 --no-sandbox/--disable-gpu。
  const child = spawn(
    ELECTRON,
    [APP, `--remote-debugging-port=${CDP_PORT}`, `--inspect=${INSPECT_PORT}`, '--no-sandbox', '--disable-gpu'],
    {
      env: { ...env, IPCHECK_USER_DATA: USER_DATA, IPCHECK_ENGINE_PATH: engine, IPCHECK_TOKEN: 'ui-review-token' },
      stdio: ['ignore', 'pipe', 'pipe'],
    },
  )
  const stderr = []
  electronChild = child
  child.stderr?.on('data', (chunk) => stderr.push(String(chunk)))
  child.on('error', (error) => log(`[electron] 进程错误: ${error}`))

  let pageWs = ''
  let mainWs = ''
  for (let i = 0; i < 40; i += 1) {
    if (!pageWs) {
      try {
        const targets = await fetch(`http://127.0.0.1:${CDP_PORT}/json/list`).then((r) => r.json())
        pageWs = targets.find((x) => x.type === 'page')?.webSocketDebuggerUrl ?? ''
      } catch { /* 未就绪 */ }
    }
    if (!mainWs) {
      try {
        const targets = await fetch(`http://127.0.0.1:${INSPECT_PORT}/json/list`).then((r) => r.json())
        mainWs = targets[0]?.webSocketDebuggerUrl ?? ''
      } catch { /* 未就绪 */ }
    }
    if (pageWs && mainWs) break
    await sleep(700)
  }
  if (!pageWs) throw new Error(`渲染进程 CDP 未就绪：${stderr.join('').slice(-400)}`)
  if (!mainWs) throw new Error('主进程 inspector 未就绪')

  const page = makeClient(pageWs)
  await page.open()
  await page.send('Page.enable')
  await page.send('Runtime.enable')
  const main = makeClient(mainWs)
  await main.open()
  await main.send('Runtime.enable')
  await sleep(1800)
  await waitSettled(page, 25000)
  return { child, page, main }
}

/* ------------------------------------------------------------------ *
 * 数据准备：先按「未完成」抓引导，再跳过引导，最后造一次已完成检查供推荐/导出使用
 * ------------------------------------------------------------------ */
async function createCompletedRun() {
  log('  [data] 通过隔离引擎创建一次检查…')
  const infoPath = path.join(USER_DATA, 'data', 'engine.json')
  const info = JSON.parse(readFileSync(infoPath, 'utf8'))
  log(`  [data] 引擎 ${info.baseUrl}`)
  const headers = { Authorization: 'Bearer ui-review-token', 'Content-Type': 'application/json' }
  // 走 Node 侧请求：SSE 是长连接，放在渲染进程里会让 CDP 的 awaitPromise 长时间挂起。
  const created = await fetch(`${info.baseUrl}/api/v1/runs`, {
    method: 'POST',
    headers,
    body: JSON.stringify({
      scope: { kind: 'all' },
      runMode: 'incremental',
      checkItems: ['ai', 'streaming', 'purity', 'speed'],
      speedTest: true,
    }),
    signal: AbortSignal.timeout(8000),
  }).then((response) => response.json())
  log(`  [data] 已创建 ${created.id}`)
  // 夹具的 SSE 声明了 keep-alive 且没有 Content-Length，读到 finished 事件就主动断开，
  // 不能等连接关闭（会一直挂住）。
  const controller = new AbortController()
  const response = await fetch(`${info.baseUrl}/api/v1/runs/${created.id}/events`, {
    headers,
    signal: controller.signal,
  })
  const reader = response.body.getReader()
  const decoder = new TextDecoder()
  let events = ''
  const deadline = Date.now() + 20000
  while (Date.now() < deadline) {
    const { value, done } = await reader.read()
    if (done) break
    events += decoder.decode(value, { stream: true })
    if (events.includes('event: finished')) break
  }
  controller.abort()
  log(`  [data] 检查 ${created.id} 完成事件 ${events.includes('finished') ? 'finished' : 'missing'}`)
  await sleep(400)
  return created.id
}

async function capturePageSet({ page, main, label, sizes, themes, pages }) {
  const report = []
  for (const size of sizes) {
    const applied = await setWindowSize(main, size.width, size.height, { relaxMinimum: true })
    const winState = await mainEval(main, windowStateExpr)
    for (const theme of themes) {
      await setPreferences(page, { theme, guide: 'skipped' })
      for (const item of pages) {
        await navigate(item, page)
        const metrics = await audit(page)
        const problems = auditVerdict(metrics)
        const name = `${label}-${theme}-${item.key}-${size.width}x${size.height}.png`
        await screenshot(page, name)
        report.push({
          label,
          theme,
          page: item.key,
          path: item.path,
          requested: size,
          window: { outer: winState.bounds, content: winState.contentBounds, minimum: winState.minimumSize },
          appliedBounds: applied.bounds,
          metrics,
          problems,
        })
        log(`  ${name} — viewport ${metrics.viewport.width}x${metrics.viewport.height} · 溢出 ${metrics.overflow.length} · 重叠 ${metrics.overlaps.length} · 控件问题 ${metrics.controls.length}${problems.length ? ` · ${problems.join('；')}` : ''}`)
      }
    }
  }
  return report
}

async function main() {
  log(`[ui-review] phase=${PHASE} run=${RUN}`)
  log(`[ui-review] 输出目录：${path.relative(ROOT, OUT)}（用户数据 ${USER_DATA}）`)
  const { child, page, main: mainProc } = await launch()
  const initial = await mainEval(mainProc, windowStateExpr)
  log(`[ui-review] 初始窗口 ${JSON.stringify(initial.bounds)} 内容 ${JSON.stringify(initial.contentBounds)} 最小 ${JSON.stringify(initial.minimumSize)}`)
  log(`[ui-review] 屏幕 ${JSON.stringify(initial.display)}`)

  const meta = { phase: PHASE, run: RUN, startedAt: new Date().toISOString(), initialWindow: initial, pages: [], results: [] }

  try {
    if (PHASE === 'baseline') {
      // 1) 首检引导（未完成态自动弹出）：浅色/深色各一张
      await setWindowSize(mainProc, 1280, 820, { relaxMinimum: true })
      const guideShots = []
      for (const theme of THEMES) {
        await setPreferences(page, { theme, guide: 'unfinished' })
        await sleep(1200)
        const metrics = await audit(page)
        const name = `before-${theme}-guide-step1-1280x820.png`
        await screenshot(page, name)
        guideShots.push({ theme, name, metrics, problems: auditVerdict(metrics) })
        log(`  ${name} — viewport ${metrics.viewport.width}x${metrics.viewport.height}，引导遮罩 ${metrics.overlaps.length} 处重叠`)
      }
      meta.guide = guideShots

      // 2) 概览（已跳过引导，保留入口条）
      await setPreferences(page, { theme: 'light', guide: 'skipped' })
      await navigate(PAGES[0], page)
      await sleep(500)
      const overviewMetrics = await audit(page)
      await screenshot(page, 'before-light-overview-entrybar-1280x820.png')
      meta.overviewEntrybar = { metrics: overviewMetrics, problems: auditVerdict(overviewMetrics) }

      // 3) 造一次已完成检查，让推荐/导出/报告有真实数据面
      const runId = await createCompletedRun()
      log(`[ui-review] 已通过隔离引擎完成一次检查：${runId}`)

      // 4) 主页面集合（浅色 + 深色）
      meta.pages = await capturePageSet({
        page,
        main: mainProc,
        label: 'before',
        sizes: [{ width: 1280, height: 820 }],
        themes: THEMES,
        pages: PAGES,
      })
    } else {
      const sizes = SIZE_ARG
        ? SIZE_ARG.split(',').map((pair) => {
            const [w, h] = pair.split('x').map(Number)
            return { width: w, height: h }
          })
        : [{ width: 1280, height: 820 }]
      const pages = PAGE_ARG
        ? PAGES.filter((item) => PAGE_ARG.split(',').includes(item.key))
        : PAGES
      // 尺寸矩阵需要数据面：先造一次检查，再关掉引导
      await setPreferences(page, { theme: 'light', guide: 'skipped' })
      await createCompletedRun()
      for (const size of sizes) {
        const applied = await setWindowSize(mainProc, size.width, size.height, { relaxMinimum: true })
        const winState = await mainEval(mainProc, windowStateExpr)
        log(`[matrix] 请求 ${size.width}x${size.height} → 外框 ${applied.bounds.width}x${applied.bounds.height}，内容 ${applied.contentBounds.width}x${applied.contentBounds.height}`)
        for (const item of pages) {
          await navigate(item, page)
          const metrics = await audit(page)
          const problems = auditVerdict(metrics)
          const name = `matrix-${size.width}x${size.height}-${item.key}.png`
          await screenshot(page, name)
          meta.pages.push({
            theme: 'light',
            page: item.key,
            path: item.path,
            requested: size,
            window: { outer: winState.bounds, content: winState.contentBounds },
            metrics,
            problems,
          })
          log(`  ${name} — viewport ${metrics.viewport.width}x${metrics.viewport.height} · ${problems.length ? problems.join('；') : '无问题'}`)
        }
      }
    }
  } finally {
    meta.finishedAt = new Date().toISOString()
    meta.results = results
    meta.failures = failures
    writeFileSync(path.join(OUT, 'metrics.json'), JSON.stringify(meta, null, 2))
    writeFileSync(path.join(OUT, 'run.log'), `${logLines.join('\n')}\n`)
    await mainEval(mainProc, `(() => { const { BrowserWindow } = require('electron'); BrowserWindow.getAllWindows()[0]?.close(); return 'closing' })()`).catch(() => {})
    await sleep(1500)
    if (child.exitCode === null) child.kill('SIGTERM')
    page.close()
    mainProc.close()
  }
  log(`[ui-review] 完成，失败项 ${failures}；证据目录 ${path.relative(ROOT, OUT)}`)
  process.exitCode = failures > 0 ? 1 : 0
}

main().catch((error) => {
  console.error('[ui-review] 执行失败:', error)
  process.exitCode = 1
})
