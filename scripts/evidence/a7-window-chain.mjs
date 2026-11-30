/**
 * Qoder v4 第1项：真实 Electron 窗口用户操作链 v7（真实指针 / 真实滚轮 / 真实键盘）。
 *
 * 与 a6 的差别（本轮要关闭的三个未完成项 + 一条新的可达性门）：
 *   1. **不再把窗口临时加高到 1200 来「让按钮自己露出来」**——窗口保持应用默认尺寸，
 *      用 `Input.dispatchMouseEvent(mouseWheel)` 做真实滚轮滚动，滚动后再校验
 *      `elementFromPoint` 命中的确实是「查看报告」按钮本身，然后才发真实点击。
 *   2. 报告打开后同样用真实滚轮把报告卡滚进视口，截图里必须同时出现 KPI 与节点明细。
 *   3. 导出后除界面反馈外，还核对隔离假引擎**真的写出文件**（存在、0600、含 proxies）。
 *   4. 768 宽度双段式（对齐产品基线，不降 minWidth）：
 *      a) 真实原生 `resizeTo(768,900)` → 断言 innerWidth 被 minWidth 夹取且 ≥1024
 *         （证明基线没有为通过证据而被降低）；
 *      b) CDP `Emulation.setDeviceMetricsOverride` 模拟渲染层视口 768×900
 *         （与 a5-window-chain 同款已验证方式）→ 在该模拟视口下保留全部原有断言
 *         （滚轮滚动可达 / elementFromPoint 命中 / 真实点开报告 / 关闭报告）；
 *      c) 清除模拟回到原生窗口，再验 1440 与全部键盘流程。异常退出也会清理模拟。
 *
 * 环境边界（如实记录，不冒充）：
 *   - 辅助 Electron 实例始终保留 Chromium 默认 sandbox：启动参数、环境变量与调用链
 *     都不加 `--no-sandbox`，也不用 shim 或其他方式绕过。宿主若因权限无法初始化
 *     沙盒，本脚本如实失败退出，不退化成关闭沙盒取证。
 *   - 窗口级尺寸用 `window.resizeTo`（renderer 触发 BrowserWindow 原生 resize），
 *     以 `innerWidth` 复核实际生效；产品 minWidth=1024 会把更小的原生请求夹取。
 *   - **768 宽度是 CDP `Emulation.setDeviceMetricsOverride` 模拟的渲染层视口**
 *     （与 a5-window-chain 同款已验证方式），不是原生窗口——原生窗口在该宽度
 *     会被 minWidth 夹取到 1024。两条路径在结果与元数据中明确区分。
 *   - 引擎是仓库内的隔离假引擎 `scripts/evidence/fixtures/a7-fake-engine.py`，
 *     只监听回环、零真实外网；它是「界面链路」证据，不是真实节点结论。
 *
 * 用法：node scripts/evidence/a7-window-chain.mjs [--keep]
 */
import { spawn } from 'node:child_process'
import {
  mkdirSync,
  writeFileSync,
  existsSync,
  statSync,
  readFileSync,
  readdirSync,
  chmodSync,
  realpathSync,
} from 'node:fs'
import path from 'node:path'
import os from 'node:os'

const ROOT = path.resolve(import.meta.dirname, '../..')

/** 逐级回退到最近一个已存在的祖先做 realpath，避免末端不存在时无法规范化。 */
function realpathDeep(target) {
  const missing = []
  let current = path.resolve(target)
  for (;;) {
    try {
      return path.join(realpathSync(current), ...missing.reverse())
    } catch {
      const parent = path.dirname(current)
      if (parent === current) return path.resolve(target)
      missing.push(path.basename(current))
      current = parent
    }
  }
}

/** child 是否等于 parent 或位于其内部（入参均为绝对路径）。 */
function isInside(parent, child) {
  const relative = path.relative(parent, child)
  return (
    relative === '' ||
    (!relative.startsWith(`..${path.sep}`) && relative !== '..' && !path.isAbsolute(relative))
  )
}

/**
 * 证据输出目录：截图、results.json 与日志全部写同一个 OUT。
 * 缺省写到项目根目录之外的专用临时/evidence 目录（不再写仓库内 docs/evidence/a7-smoke），
 * 使取证运行不会覆盖已入库的原件；显式 A7_EVIDENCE_DIR 先规范化（含符号链接）再拒绝项目内路径。
 */
function resolveEvidenceDir() {
  const explicit = process.env.A7_EVIDENCE_DIR
  if (explicit === undefined || explicit.trim() === '') {
    return path.join(os.tmpdir(), 'a7-window-chain-evidence', `run-${Date.now()}-${process.pid}`)
  }
  const requested = path.resolve(explicit)
  const projectReal = realpathDeep(ROOT)
  if (isInside(ROOT, requested) || isInside(projectReal, realpathDeep(requested))) {
    throw new Error(
      `A7_EVIDENCE_DIR 不能位于项目根目录内（会覆盖已入库原件）：requested=${requested} project=${projectReal}`,
    )
  }
  return requested
}

const OUT = resolveEvidenceDir()
mkdirSync(OUT, { recursive: true })

// Electron 依赖装在 desktop 工作区（与 qa_package.mjs 同一路径）；旧布局的根目录副本作兜底。
const ELECTRON = [
  path.join(ROOT, 'desktop/node_modules/electron/dist/Electron.app/Contents/MacOS/Electron'),
  path.join(ROOT, 'node_modules/electron/dist/Electron.app/Contents/MacOS/Electron'),
].find((candidate) => existsSync(candidate)) ?? path.join(ROOT, 'desktop/node_modules/electron/dist/Electron.app/Contents/MacOS/Electron')
const APP = path.join(ROOT, 'desktop')
const FIXTURE = path.join(ROOT, 'scripts/evidence/fixtures/a7-fake-engine.py')
const USER_DATA = process.env.A7_USER_DATA ?? path.join(os.tmpdir(), `a7-user-data-${Date.now()}`)
// 端口从环境变量取，缺省用进程号派生，避免与残留实例抢同一个调试端口。
const CDP_PORT = Number(process.env.A7_CDP_PORT ?? 9300 + (process.pid % 500))
// 引擎数据目录 = <userData>/data（desktop/main 通过 IPCHECK_DATA_DIR 传入），
// 假引擎把导出文件写在其中的 exports/ 下。
const EXPORT_DIR = path.join(USER_DATA, 'data', 'exports')

let failures = 0
const results = []
// 自包含日志：不管从终端还是从 pnpm evidence:m4（官方 verify）调用，
// 断言明细都会落到 OUT（默认项目根目录之外）的 window-chain.log。
const LOG_LINES = []
function logLine(line) {
  LOG_LINES.push(line)
  console.log(line)
}
function check(name, pass, detail = '') {
  const ok = Boolean(pass)
  if (!ok) failures += 1
  results.push({ name, pass: ok, detail })
  logLine(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? ` — ${detail}` : ''}`)
}
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

let ws
let msgId = 100
function cdp(method, params = {}) {
  return new Promise((resolve, reject) => {
    const id = ++msgId
    const timer = setTimeout(() => reject(new Error(`CDP 超时: ${method}`)), 20000)
    const onMessage = (event) => {
      const msg = JSON.parse(event.data)
      if (msg.id === id) {
        clearTimeout(timer)
        ws.removeEventListener('message', onMessage)
        if (msg.error) reject(new Error(`${method}: ${msg.error.message}`))
        else resolve(msg.result)
      }
    }
    ws.addEventListener('message', onMessage)
    ws.send(JSON.stringify({ id, method, params }))
  })
}

async function evaluate(expression) {
  const result = await cdp('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true })
  if (result.exceptionDetails) throw new Error(`页面异常: ${result.exceptionDetails.text}`)
  return result.result?.value
}

/** 元素在视口内的可点击性：rect 命中、未被裁切、elementFromPoint 命中自身或其后代。 */
const HIT_EXPR = (selector) => `(function(){
  const el = ${selector};
  if (!el) return { exists: false };
  const r = el.getBoundingClientRect();
  const cx = r.x + r.width / 2, cy = r.y + Math.min(r.height / 2, 8);
  const hit = document.elementFromPoint(cx, cy);
  const inside = r.width > 0 && r.height > 0 && r.top >= 0 && r.left >= 0 &&
    r.bottom <= innerHeight && r.right <= innerWidth;
  return {
    exists: true, x: r.x, y: r.y, w: r.width, h: r.height, cx, cy, inside,
    viewport: { w: innerWidth, h: innerHeight },
    hitTag: hit?.tagName ?? null, hitText: hit?.textContent?.slice(0, 24) ?? null,
    hitInside: !!hit && (hit === el || el.contains(hit)),
    stack: document.elementsFromPoint(cx, cy).slice(0, 6).map(e => e.tagName + '.' + String(e.className || '').slice(0, 60)),
  };
})()`

/** 真实指针点击：先用真实滚轮把元素滚进视口，再发 mouseMoved→Pressed→Released。 */
async function realClick(selector, { label = selector, scrollArea = true } = {}) {
  const info = scrollArea ? await wheelUntilHittable(selector, label) : await evaluate(HIT_EXPR(selector))
  if (!info?.exists) throw new Error(`真实点击失败：元素不存在 ${label}`)
  if (!info.hitInside) {
    throw new Error(
      `真实点击失败：${label} 被遮挡或不可见（hit=${info.hitTag}:${info.hitText}, inside=${info.inside}, stack=${JSON.stringify(info.stack)}）`,
    )
  }
  const { cx, cy } = info
  await cdp('Input.dispatchMouseEvent', { type: 'mouseMoved', x: cx, y: cy, button: 'none' })
  await cdp('Input.dispatchMouseEvent', { type: 'mousePressed', x: cx, y: cy, button: 'left', buttons: 1, clickCount: 1 })
  await cdp('Input.dispatchMouseEvent', { type: 'mouseReleased', x: cx, y: cy, button: 'left', buttons: 0, clickCount: 1 })
  return info
}

/** 用真实滚轮向下滚动，直到元素进入视口且 elementFromPoint 命中它。 */
async function wheelUntilHittable(selector, label, maxSteps = 30) {
  let info = await evaluate(HIT_EXPR(selector))
  for (let step = 0; step < maxSteps; step += 1) {
    if (!info?.exists) return info
    if (info.inside && info.hitInside) return info
    const x = Math.round(Math.min(Math.max(info.viewport.w / 2, 40), info.viewport.w - 40))
    const y = Math.round(Math.min(Math.max(info.viewport.h / 2, 40), info.viewport.h - 40))
    await cdp('Input.dispatchMouseEvent', {
      type: 'mouseWheel',
      x,
      y,
      deltaX: 0,
      deltaY: info.cy > info.viewport.h ? 260 : -260,
    })
    await sleep(140)
    info = await evaluate(HIT_EXPR(selector))
  }
  if (!info?.hitInside) {
    console.log(`[chain] ${label} 滚动后仍不可达: ${JSON.stringify(info)}`)
  }
  return info
}

/** 真实键盘：rawKeyDown + keyUp；modifiers=8 表示 Shift。 */
async function realKey(key, code, vk, modifiers = 0) {
  await cdp('Input.dispatchKeyEvent', { type: 'rawKeyDown', key, code, windowsVirtualKeyCode: vk, modifiers })
  await cdp('Input.dispatchKeyEvent', { type: 'keyUp', key, code, windowsVirtualKeyCode: vk, modifiers })
}
async function realEsc() {
  await realKey('Escape', 'Escape', 27)
}
/**
 * Space：先 rawKeyDown 再单独发 char，最后 keyUp——这是 Chromium 里
 * 空格触发按钮/复选框默认动作的真实事件序列（只发 keyDown+text 时按钮不会激活）。
 */
async function realSpace() {
  await cdp('Input.dispatchKeyEvent', { type: 'rawKeyDown', key: ' ', code: 'Space', windowsVirtualKeyCode: 32 })
  await cdp('Input.dispatchKeyEvent', {
    type: 'char',
    key: ' ',
    code: 'Space',
    windowsVirtualKeyCode: 32,
    text: ' ',
    unmodifiedText: ' ',
  })
  await cdp('Input.dispatchKeyEvent', { type: 'keyUp', key: ' ', code: 'Space', windowsVirtualKeyCode: 32 })
}
/** Enter：按钮的默认动作由 char('\r') 触发（只发 rawKeyDown 不会激活按钮）。 */
async function realEnter() {
  await cdp('Input.dispatchKeyEvent', { type: 'rawKeyDown', key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13 })
  await cdp('Input.dispatchKeyEvent', {
    type: 'char',
    key: 'Enter',
    code: 'Enter',
    windowsVirtualKeyCode: 13,
    text: '\r',
    unmodifiedText: '\r',
  })
  await cdp('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13 })
}
/**
 * 用真实 Tab / Shift+Tab 把焦点移到满足条件的元素上。
 * predicate 是页面内表达式（读 document.activeElement），不主动 focus()——焦点必须由按键产生。
 */
async function focusByTab(predicate, { max = 120, shift = false, stepMs = 60 } = {}) {
  for (let index = 0; index < max; index += 1) {
    if (shift) await realKey('Tab', 'Tab', 9, 8)
    else await realKey('Tab', 'Tab', 9, 0)
    await sleep(stepMs)
    if (await evaluate(`(() => { try { return !!(${predicate}) } catch { return false } })()`)) return true
  }
  return false
}

async function navigate(pathname) {
  await evaluate(
    `window.history.pushState({}, '', ${JSON.stringify(pathname)}); window.dispatchEvent(new PopStateEvent('popstate')); 'ok'`,
  )
  await sleep(400)
}

async function screenshot(name) {
  const shot = await cdp('Page.captureScreenshot', { format: 'png' })
  writeFileSync(path.join(OUT, name), Buffer.from(shot.data, 'base64'))
  return name
}

async function waitForText(text, timeoutMs = 12000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if ((await evaluate(`document.body.textContent.includes(${JSON.stringify(text)}) ? 'yes' : 'no'`)) === 'yes') return true
    await sleep(250)
  }
  return false
}

async function waitForSelector(selector, timeoutMs = 12000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if ((await evaluate(`!!${selector}`)) === true) return true
    await sleep(250)
  }
  return false
}

const SEL = {
  importButton: `[...document.querySelectorAll('button')].find(b => b.textContent.trim() === '导入订阅')`,
  pasteTextarea: `document.querySelector('.app-dialog textarea')`,
  nameInput: `[...document.querySelectorAll('.app-dialog input[type="text"]')].find(i => i.getAttribute('aria-label') === '订阅名称')`,
  startImport: `[...document.querySelectorAll('button')].find(b => b.textContent.trim() === '开始导入')`,
  importDone: `document.querySelector('[data-testid="import-result"]')`,
  // 首检全窗引导（导入 → 检查 → 系统）：按钮文案去空白比较（antd 不给四字/三字按钮插空格，保险起见）。
  guideNext: `[...document.querySelectorAll('[data-testid="first-run-guide"] button')].find(b => b.textContent.replace(/\\s/g, '') === '下一步')`,
  guideEnterSystem: `[...document.querySelectorAll('[data-testid="first-run-guide"] button')].find(b => b.textContent.replace(/\\s/g, '') === '进入系统')`,
  nodeCheckbox: `document.querySelector('.app-check-list input[type="checkbox"]')`,
  speedCheckbox: `[...document.querySelectorAll('.app-check-option')].find(l => l.textContent.includes('测速'))?.querySelector('input')`,
  startCheck: `[...document.querySelectorAll('button')].find(b => b.textContent.includes('开始检查'))`,
  viewReport: `document.querySelector('[data-testid="run-history"] .app-cell-actions')?.querySelectorAll('button')[1]`,
  closeReport: `[...document.querySelectorAll('button')].find(b => b.textContent.trim() === '关闭报告')`,
  historyTable: `document.querySelector('[data-testid="run-history"]')`,
  historyActions: `document.querySelector('[data-testid="run-history"] .app-cell-actions')`,
  clearPicked: `[...document.querySelectorAll('button')].find(b => b.textContent.trim() === '清空已选')`,
  firstPickCheckbox: `document.querySelector('.app-pick-list li label input[type="checkbox"]')`,
  sortToggle: `[...document.querySelectorAll('label')].find(l => l.textContent.includes('按综合分降序'))?.querySelector('input')`,
  download: `[...document.querySelectorAll('button')].find(b => b.textContent.includes('生成并下载'))`,
}

/** 构建产物必须比源码新，否则窗口里跑的是旧前端——证据无效。 */
function assertFreshBuild() {
  const distIndex = path.join(ROOT, 'frontend/dist/index.html')
  if (!existsSync(distIndex)) return 'frontend/dist 不存在'
  const distTime = statSync(distIndex).mtimeMs
  const sources = [
    'frontend/src/pages/RunsPage.tsx',
    'frontend/src/styles/global.css',
    'frontend/src/components/import-subscription-dialog.tsx',
    'frontend/src/components/first-run-guide.tsx',
  ]
  for (const relative of sources) {
    const file = path.join(ROOT, relative)
    if (existsSync(file) && statSync(file).mtimeMs > distTime) {
      return `${relative} 比 frontend/dist 新（需要先 pnpm build）`
    }
  }
  return null
}

async function runChain() {
  logLine(`[chain] 证据输出目录（项目根目录之外）：${OUT}`)
  mkdirSync(USER_DATA, { recursive: true })
  mkdirSync(EXPORT_DIR, { recursive: true })

  const stale = assertFreshBuild()
  check('窗口链跑的是最新前端构建（dist 不旧于源码）', stale === null, stale ?? 'dist mtime ok')

  // 引擎包装脚本：把仓库内夹具暴露成 Electron 期望的可执行文件路径。
  const engine = path.join(USER_DATA, 'engine.sh')
  writeFileSync(engine, `#!/bin/sh\nexec /usr/bin/python3 ${JSON.stringify(FIXTURE)} "$@"\n`)
  chmodSync(engine, 0o700)
  check('隔离假引擎夹具来自仓库（不依赖 /tmp 外部文件）', existsSync(FIXTURE), FIXTURE)

  console.log(`[chain] 启动 Electron（保留默认 Chromium sandbox，数据目录 ${USER_DATA}）`)
  const childEnv = { ...process.env }
  delete childEnv.ELECTRON_RUN_AS_NODE
  // 继承来的关闭沙盒开关一律剔除：既不加参数，也不让环境变量成为旁路。
  delete childEnv.ELECTRON_DISABLE_SANDBOX
  const child = spawn(
    ELECTRON,
    [APP, `--remote-debugging-port=${CDP_PORT}`, '--disable-gpu'],
    {
      env: {
        ...childEnv,
        IPCHECK_USER_DATA: USER_DATA,
        IPCHECK_ENGINE_PATH: engine,
        IPCHECK_TOKEN: 'a7-window-token',
        ELECTRON_ENABLE_LOGGING: '1',
      },
      stdio: ['ignore', 'pipe', 'pipe'],
    },
  )
  child.on('error', (error) => console.error('[chain] Electron 进程错误:', String(error)))
  child.stderr?.on('data', (chunk) => console.error(`[electron] ${String(chunk).trim().slice(0, 300)}`))

  let pageWs = ''
  for (let index = 0; index < 45; index += 1) {
    try {
      const targets = await fetch(`http://127.0.0.1:${CDP_PORT}/json/list`).then((response) => response.json())
      const page = targets.find((item) => item.type === 'page')
      if (page?.webSocketDebuggerUrl) {
        pageWs = page.webSocketDebuggerUrl
        break
      }
    } catch {
      /* CDP 未就绪 */
    }
    await sleep(1000)
  }
  check('CDP 调试通道建立（真实 Electron 窗口）', pageWs !== '')
  ws = new WebSocket(pageWs)
  await new Promise((resolve, reject) => {
    ws.addEventListener('open', resolve)
    ws.addEventListener('error', reject)
  })
  await cdp('Runtime.enable')
  await cdp('Page.enable')
  await sleep(2000)
  check('窗口加载渲染层（app:// 前端）', (await evaluate('document.readyState')) === 'complete')

  const initialViewport = await evaluate('({w: innerWidth, h: innerHeight})')
  console.log(`[chain] 初始窗口内容区: ${JSON.stringify(initialViewport)}`)
  check('窗口使用应用默认尺寸（未为取证临时加高）', initialViewport.h <= 900, JSON.stringify(initialViewport))

  // —— 1. 首检全窗引导：首启自动打开、没有跳过入口；真实点「下一步 → 进入系统」走完 ——
  // 旧链路「关闭首检引导 → 入口条稍后再说」已随全窗改版移除：引导只能走完三步或退出应用。
  await navigate('/overview')
  const guideOverlay = `document.querySelector('[data-testid="first-run-guide"]')`
  check('首检全窗引导出现（runs=0 真实首启）', await waitForSelector(guideOverlay, 15000))
  check(
    '引导没有关闭 / 跳过入口（遮罩、Esc、右上角都不提供跳过）',
    !(await evaluate(
      `!!document.querySelector('[aria-label="关闭首检引导"]') || [...document.querySelectorAll('[data-testid="first-run-guide"] button')].some(b => /跳过|稍后再说/.test(b.textContent))`,
    )),
  )
  check(
    '背景标题区 / 侧栏与主面板 / 状态条全部 inert',
    await evaluate(
      `['.app-titlebar', '.app-body', '.app-statusbar'].every(s => document.querySelector(s)?.hasAttribute('inert'))`,
    ),
  )
  await realEsc()
  await sleep(300)
  check('真实 Esc 不关闭引导', await evaluate(`!!${guideOverlay}`))
  // 隔离假引擎自带 3 个节点：当前方式没有新输入时，「下一步」直接用已有节点检查。
  check(
    '导入页提示本机已有节点',
    await waitForSelector(`document.querySelector('[data-testid="guide-existing-nodes"]')`, 8000),
  )
  await realClick(SEL.guideNext, { label: '引导「下一步」', scrollArea: false })
  check('自动发起的默认检查跑完后进入系统页（只认真实 done）', await waitForText('检查已完成', 15000))
  await screenshot('stage-0-guide.png')
  await realClick(SEL.guideEnterSystem, { label: '引导「进入系统」', scrollArea: false })
  await sleep(500)
  check('真实点击「进入系统」后引导关闭', !(await evaluate(`!!${guideOverlay}`)))
  check(
    '引导记为已完成（下次启动不再自动打开）',
    (await evaluate(`localStorage.getItem('ipcheck.guide.state')`)) === 'completed',
  )

  // —— 2. UI 导入订阅（真实指针 + insertText）——
  await navigate('/nodes')
  check('导入订阅按钮出现', await waitForSelector(SEL.importButton))
  await realClick(SEL.importButton, { label: '导入订阅' })
  const pasteTab = `[...document.querySelectorAll('[role="radio"]')].find(r => r.textContent.includes('粘贴内容'))`
  check('粘贴内容 Tab 可见', await waitForSelector(pasteTab))
  await realClick(pasteTab, { label: '粘贴内容 Tab', scrollArea: false })
  check('导入弹窗打开（粘贴内容文本域）', await waitForSelector(SEL.pasteTextarea))
  await realClick(SEL.nameInput, { label: '订阅名称输入框', scrollArea: false })
  await cdp('Input.insertText', { text: 'a7 窗口链订阅' })
  await realClick(SEL.pasteTextarea, { label: '订阅内容文本域', scrollArea: false })
  await cdp('Input.insertText', {
    text:
      'ss://YWVzLTI1Ni1nY206cGFzc3dvcmQ@hk.example.com:8388#%E9%A6%99%E6%B8%AF-01\n' +
      'trojan://pass@jp.example.com:443?security=tls#%E6%97%A5%E6%9C%AC-02\n' +
      'vmess://eyJ2IjoiMiIsInBzIjoi6LGH5Y+w440TMiIsImFkZCI6InVzLmV4YW1wbGUuY29tIiwicG9ydCI6Ijg0NDMiLCJpZCI6ImQzYTJmZmUwLTkxMGMtNGQ4My1hYzAxLWZmZTBhY2NlZDU1MCIsImFpZCI6IjAiLCJuZXQiOiJ3cyIsInRscyI6InRscyIsImhvc3QiOiJ1cy5leGFtcGxlLmNvbSIsInBhdGgiOiIvd3MifQ==',
  })
  await sleep(200)
  await realClick(SEL.startImport, { label: '开始导入', scrollArea: false })
  check('UI 导入成功（真实指针完成表单提交）', await waitForText('已导入'), 15000)
  await screenshot('stage-1-import-result.png')
  await realEsc()
  await sleep(400)
  check('键盘 Esc 关闭导入弹窗', !(await evaluate(`!!${SEL.importDone}`)))

  // —— 3. 创建并运行检查 → 真实非零报告（默认窗口尺寸 + 真实滚轮）——
  await navigate('/runs')
  check('待检查节点列表出现', await waitForSelector(SEL.nodeCheckbox))
  await realClick(SEL.nodeCheckbox, { label: '第一个节点复选框' })
  if (await evaluate(`!!${SEL.speedCheckbox}`)) {
    await realClick(SEL.speedCheckbox, { label: '测速复选框' })
  }
  await realClick(SEL.startCheck, { label: '开始检查' })
  let doneSeen = false
  for (let index = 0; index < 60; index += 1) {
    doneSeen = (await evaluate(`document.body.textContent.includes('已完成') ? 'yes' : 'no'`)) === 'yes'
    if (doneSeen) break
    await sleep(500)
  }
  check('检查创建并通过 SSE 运行至完成', doneSeen)
  check('运行历史表出现', await waitForSelector(SEL.historyTable))
  // 完成瞬间运行历史就要显示终态：只靠 refetch 会出现「SSE 已完成、历史仍运行中」。
  let historyTerminal = false
  for (let index = 0; index < 20; index += 1) {
    historyTerminal = await evaluate(
      `[...document.querySelectorAll('[data-testid="run-history"] .app-table__row')].some(r => r.textContent.includes('已完成'))`,
    )
    if (historyTerminal) break
    await sleep(200)
  }
  check('运行历史在完成瞬间已是终态（不显示「运行中」）', historyTerminal)
  await screenshot('stage-2-run-done.png')

  const beforeScroll = await evaluate(HIT_EXPR(SEL.viewReport))
  console.log(`[chain] 滚动前「查看报告」: ${JSON.stringify(beforeScroll)}`)
  const reportHit = await wheelUntilHittable(SEL.viewReport, '查看报告')
  check(
    '默认窗口尺寸下真实滚轮滚动后「查看报告」可达（elementFromPoint 命中按钮）',
    Boolean(reportHit?.hitInside && reportHit?.inside),
    JSON.stringify({ y: Math.round(reportHit?.y ?? -1), inside: reportHit?.inside, hit: reportHit?.hitText }),
  )
  check(
    '操作列随表格右缘固定（未落到横向滚动区之外）',
    Boolean(reportHit?.exists && reportHit.x + reportHit.w <= reportHit.viewport.w),
    `right=${Math.round((reportHit?.x ?? 0) + (reportHit?.w ?? 0))} vw=${reportHit?.viewport?.w}`,
  )
  await screenshot('stage-3a-history-actions.png')
  await realClick(SEL.viewReport, { label: '查看报告' })
  check('「查看报告」真实点击后报告卡打开', await waitForText('单次检查报告', 8000))
  check('报告卡含可达率 KPI', await waitForSelector(`document.querySelector('[data-testid="kpi-reach"]')`))
  const reachText = await evaluate(`document.querySelector('[data-testid="kpi-reach"]')?.textContent ?? ''`)
  check('可达率 100%（真实非零）', reachText.includes('100%'), reachText.slice(0, 80))
  const speedText = await evaluate(`document.querySelector('[data-testid="kpi-speed"]')?.textContent ?? ''`)
  check('平均下行 42.5 Mbps', speedText.includes('42.5 Mbps'), speedText.slice(0, 80))
  const reportHitAfter = await wheelUntilHittable(`document.querySelector('[data-testid="kpi-reach"]')`, '报告 KPI')
  check('报告 KPI 滚进视口后可见', Boolean(reportHitAfter?.hitInside), JSON.stringify({ y: Math.round(reportHitAfter?.y ?? -1) }))
  // 必须断言「报告卡内」有节点明细：页面上的待检查节点列表同样含「香港-01」，
  // 只查 body 会把左侧节点列表当成报告内容（假阳性）。
  const reportCardText = await evaluate(`(function(){
    const card = [...document.querySelectorAll('.ui-card')].find(c => c.textContent.includes('单次检查报告'));
    return card ? card.textContent : '';
  })()`)
  check('报告卡内出现逐节点明细（香港-01）', reportCardText.includes('香港-01'))
  check('报告卡内含表15 KPI 与表17 明细', reportCardText.includes('可达率') && reportCardText.includes('节点明细'))
  await screenshot('stage-3b-report-nonzero.png')

  // —— 4. 导出：真实勾选 → 预览 → 排序开关 → 生成并下载 → 核对落盘文件 ——
  await navigate('/export')
  check('导出页候选出现', await waitForText('香港-01', 20000))
  if (await evaluate(`!!${SEL.clearPicked}`)) await realClick(SEL.clearPicked, { label: '清空已选' })
  await sleep(300)
  await realClick(SEL.firstPickCheckbox, { label: '第一个候选复选框' })
  await sleep(600)
  check('导出配置预览生成（占位凭据）', await waitForText('<YOUR_PASSWORD>', 15000))
  const pickedTitle = () =>
    evaluate(`[...document.querySelectorAll('.app-picked-list__title')].map(el => el.textContent).join('|')`)
  const groupBefore = await evaluate(`document.querySelectorAll('[data-testid="picked-group"]').length`)
  const titleBefore = await pickedTitle()
  if (await evaluate(`!!${SEL.sortToggle}`)) {
    await realClick(SEL.sortToggle, { label: '按综合分降序开关' })
    await sleep(500)
  }
  const groupAfter = await evaluate(`document.querySelectorAll('[data-testid="picked-group"]').length`)
  const titleAfter = await pickedTitle()
  check(
    '已选面板固定按订阅分组（排序开关不改变形态）',
    groupBefore >= 1 && groupAfter === groupBefore &&
      titleBefore.includes('按订阅分组') && titleAfter.includes('按订阅分组'),
    `groups=${groupBefore}→${groupAfter} title=${titleBefore}→${titleAfter}`,
  )
  await realClick(SEL.download, { label: '生成并下载' })
  check('生成并下载反馈出现', await waitForText('已生成', 15000))
  await screenshot('stage-4-export-result.png')

  const exported = (() => {
    if (!existsSync(EXPORT_DIR)) return null
    const files = readdirSync(EXPORT_DIR).filter((name) => name.endsWith('.yaml') || name.endsWith('.yml'))
    if (files.length === 0) return null
    const target = path.join(EXPORT_DIR, files[0])
    const content = readFileSync(target, 'utf8')
    return { target, mode: (statSync(target).mode & 0o777).toString(8), hasProxies: content.includes('proxies:') }
  })()
  check(
    '导出文件真实落盘：存在、0600、含 proxies',
    Boolean(exported && exported.mode === '600' && exported.hasProxies),
    exported ? `${exported.target} mode=${exported.mode}` : '未找到导出文件',
  )

  // —— 5. 768 宽度双段式：原生夹取证明 → CDP 模拟视口验证 → 清除模拟回原生 ——
  // 5a. 真实原生 resizeTo(768,900)：产品 minWidth=1024 必须把请求夹住，
  //     innerWidth 不得低于 1024。这里不能复用 realEvaluateResize（它断言
  //     |inner-768|≤60，与 minWidth 基线天然冲突——正是本轮要对齐的点）。
  await evaluate(`window.resizeTo(768, 900); 'ok'`)
  await sleep(900)
  const nativeNarrow = await evaluate('window.innerWidth')
  check(
    '原生窗口请求 768 宽被 minWidth 夹取（innerWidth≥1024，基线未降低）',
    nativeNarrow >= 1024,
    `请求 768，原生 innerWidth=${nativeNarrow}（minWidth=1024）`,
  )

  // 5b. CDP Emulation.setDeviceMetricsOverride 模拟渲染层视口 768×900
  //     （与 a5-window-chain 同款已验证方式）；OS 窗口本身不动。
  await cdp('Emulation.setDeviceMetricsOverride', {
    width: 768,
    height: 900,
    deviceScaleFactor: 1,
    mobile: false,
  })
  emulationActive = true
  await sleep(500)
  const emulatedViewport = await evaluate('({w: window.innerWidth, h: window.innerHeight})')
  check(
    'CDP 模拟视口 768×900 生效（模拟 innerWidth=768，容差≤2）',
    Math.abs((emulatedViewport?.w ?? -1) - 768) <= 2,
    JSON.stringify(emulatedViewport),
  )

  await navigate('/runs')
  await waitForSelector(SEL.historyTable, 8000)
  const narrowHit = await wheelUntilHittable(SEL.viewReport, '模拟视口 768 下的查看报告')
  check(
    '模拟视口 768 宽度下「查看报告」仍在视口内且可命中（sticky 操作列生效）',
    Boolean(narrowHit?.hitInside && narrowHit?.inside && narrowHit.x + narrowHit.w <= narrowHit.viewport.w),
    JSON.stringify({
      x: Math.round(narrowHit?.x ?? -1),
      right: Math.round((narrowHit?.x ?? 0) + (narrowHit?.w ?? 0)),
      vw: narrowHit?.viewport?.w,
      hit: narrowHit?.hitText,
    }),
  )
  await screenshot('stage-5-width-768.png')
  await realClick(SEL.viewReport, { label: '模拟视口 768 下的查看报告' })
  check('模拟视口 768 宽度下真实点开报告', await waitForText('单次检查报告', 8000))
  // 关掉这份报告：否则后面的键盘用例会被「上一份报告还开着」污染成假阳性。
  if (await evaluate(`!!${SEL.closeReport}`)) {
    await realClick(SEL.closeReport, { label: '关闭报告（768 之后清理）' })
    await sleep(400)
  }
  check('模拟视口 768 宽度下的报告已关闭（后续键盘用例从干净状态开始）', !(await evaluate(`!!${SEL.closeReport}`)))

  // 5c. 清除模拟，回到真实原生窗口视口（5a 已把窗口夹到 1024 宽）。
  await clearEmulation()
  await sleep(500)
  const restoredViewport = await evaluate('({w: window.innerWidth, h: window.innerHeight})')
  check(
    '清除模拟后回到原生窗口视口（innerWidth≥1024，无模拟残留）',
    (restoredViewport?.w ?? -1) >= 1024,
    `原生 innerWidth=${restoredViewport?.w}（模拟已清除）`,
  )

  // —— 6. 1440 宽度 + 键盘焦点 ——
  await realEvaluateResize(1440, 900)
  await screenshot('stage-6-width-1440.png')

  // —— 7. 真实键盘激活：Space / Enter 驱动核心控件（Input.dispatchKeyEvent）——
  // 焦点只能由真实 Tab / Shift+Tab 或真实指针点击产生，不用 element.focus()。
  await navigate('/runs')
  await waitForSelector(SEL.nodeCheckbox, 8000)
  const focusCheckbox = await focusByTab(
    `document.activeElement?.matches('.app-check-list input[type="checkbox"]')`,
  )
  check('键盘 Tab 可聚焦「待检查节点」复选框（真实 Tab 事件）', focusCheckbox)
  await realSpace()
  await sleep(300)
  check(
    'Space 勾选节点（真实键盘激活复选框）',
    await evaluate(`document.querySelector('.app-check-list input[type="checkbox"]').checked === true`),
  )
  await screenshot('stage-7-keyboard-space-checkbox.png')

  const focusStart = await focusByTab(
    `document.activeElement?.tagName === 'BUTTON' && document.activeElement.textContent.includes('开始检查')`,
    { shift: true, max: 160 },
  )
  check('Shift+Tab 可回到「开始检查」按钮（真实键盘）', focusStart)
  const beforeRuns = await evaluate(
    `Number((document.querySelector('[data-testid="runs-count"]')?.textContent ?? '0').replace(/\\D/g, ''))`,
  )
  const firstRunIdBefore = await evaluate(
    `document.querySelector('[data-testid="run-history"] .app-table__row [role="cell"]')?.textContent ?? ''`,
  )
  await realEnter()
  let runStarted = false
  for (let index = 0; index < 80; index += 1) {
    const count = await evaluate(
      `Number((document.querySelector('[data-testid="runs-count"]')?.textContent ?? '0').replace(/\\D/g, ''))`,
    )
    if (count > beforeRuns) {
      runStarted = true
      break
    }
    await sleep(250)
  }
  check('Enter 触发「开始检查」（真实键盘激活，运行列表新增一条）', runStarted, `before=${beforeRuns}`)
  // 等这次键盘发起的任务进入终态：必须是**新 runId** 的行，且状态已完成。
  // 同一秒内的任务 createdAt 相同，列表不保证新任务排在第一行——按 id 找行。
  let keyboardRunDone = false
  let keyboardRunId = ''
  let keyboardRowIndex = -1
  for (let index = 0; index < 120; index += 1) {
    const found = await evaluate(`(function(){
      const rows = [...document.querySelectorAll('[data-testid="run-history"] .app-table__row')];
      const at = rows.findIndex((row) => {
        const id = row.querySelector('[role="cell"]')?.textContent ?? '';
        return id && id !== ${JSON.stringify(firstRunIdBefore)} && row.textContent.includes('已完成');
      });
      return { at, id: at >= 0 ? (rows[at].querySelector('[role="cell"]')?.textContent ?? '') : '' };
    })()`)
    if (found && found.at >= 0) {
      keyboardRunDone = true
      keyboardRunId = found.id
      keyboardRowIndex = found.at
      break
    }
    await sleep(250)
  }
  check(
    '键盘发起的新检查跑到终态（runId 变化 + 已完成）',
    keyboardRunDone,
    `before=${firstRunIdBefore} after=${keyboardRunId}`,
  )

  // 用真实指针把焦点放到这次键盘任务的运行历史行上，再用两次真实 Tab
  // 走到该行的「查看报告」，Space 激活。
  const firstRow = `document.querySelectorAll('[data-testid="run-history"] .app-table__row')[${keyboardRowIndex}]`
  check('键盘发起的任务在运行历史里可定位（行索引有效）', keyboardRowIndex >= 0, `row=${keyboardRowIndex}`)
  await realClick(firstRow, { label: '键盘任务的运行历史行（为了把焦点放到行上）' })
  const focusViewReport = await focusByTab(
    `document.activeElement?.tagName === 'BUTTON' && document.activeElement.textContent.trim() === '查看报告'`,
    { max: 8, stepMs: 80 },
  )
  check('Tab 可从运行历史行走到「查看报告」按钮（真实键盘）', focusViewReport)
  const focusedRowId = await evaluate(
    `document.activeElement?.closest('[role="row"]')?.querySelector('[role="cell"]')?.textContent ?? ''`,
  )
  check(
    'Space 前焦点在键盘任务那一行（不是相邻行）',
    focusedRowId === keyboardRunId,
    `focusedRow=${focusedRowId} target=${keyboardRunId}`,
  )
  await realSpace()
  check(
    'Space 打开本次任务的单次检查报告（真实键盘激活）',
    await waitForText(`任务 ${keyboardRunId}`, 8000),
    `runId=${keyboardRunId}`,
  )
  await screenshot('stage-7-keyboard-space-report.png')

  const focusCloseReport = await focusByTab(
    `document.activeElement?.tagName === 'BUTTON' && document.activeElement.textContent.trim() === '关闭报告'`,
    { max: 80, stepMs: 60 },
  )
  check('Tab 可聚焦「关闭报告」（真实键盘）', focusCloseReport)
  await realEnter()
  await sleep(500)
  check(
    'Enter 关闭单次检查报告（真实键盘激活）',
    !(await evaluate(`document.body.textContent.includes('单次检查报告')`)),
  )
  await screenshot('stage-7-keyboard-enter-close.png')

  check('键盘 Tab / Enter / Space 执行后窗口仍保有焦点', await evaluate('document.hasFocus()'))

  // —— 8. 优雅退出 ——
  await cdp('Browser.close').catch(() => {})
  await sleep(3000)
  const alive = child.exitCode === null && !child.killed
  check('窗口关闭后应用退出（无残留）', !alive)

  ws.close()
  logLine('')
  logLine(`汇总：${results.length - failures}/${results.length} 通过，失败 ${failures}`)
  writeFileSync(path.join(OUT, 'window-chain.log'), `${LOG_LINES.join('\n')}\n`)
  writeFileSync(
    path.join(OUT, 'results.json'),
    JSON.stringify(
      {
        failures,
        environment: {
          chromiumSandbox:
            'default: Chromium sandbox retained (no --no-sandbox argument, no shim, no environment bypass)',
          resize:
            'window.resizeTo → BrowserWindow native resize, verified by innerWidth; native 768px request is asserted to be clamped by minWidth=1024 (baseline NOT lowered)',
          viewport768:
            'the 768×900 renderer viewport is CDP Emulation.setDeviceMetricsOverride (same verified method as a5-window-chain), NOT a native window size; all original 768 assertions run under this emulated viewport; cleared via Emulation.clearDeviceMetricsOverride afterwards and in a finally block on abnormal exit',
          engine: 'scripts/evidence/fixtures/a7-fake-engine.py (loopback only, zero real egress)',
          defaultWindow: 'application default (≤900px content height); no evidence-only enlargement',
          scroll: 'Input.dispatchMouseEvent mouseWheel (real wheel), elementFromPoint verified before click',
          keyboard: 'Input.dispatchKeyEvent keyDown/char/keyUp (Tab, Shift+Tab, Space, Enter); no element.focus()',
        },
        initialViewport,
        exported,
        results,
      },
      null,
      2,
    ),
  )
  process.exitCode = failures > 0 ? 1 : 0
}

/** resize 并复核 innerWidth（真实原生 resize，不是 emulation）。 */
async function realEvaluateResize(width, height) {
  await evaluate(`window.resizeTo(${width}, ${height}); 'ok'`)
  await sleep(900)
  const inner = await evaluate('window.innerWidth')
  check(`窗口 resize 至 ${width}（innerWidth=${inner}）`, Math.abs(inner - width) <= 60, `innerWidth=${inner}`)
}

/** 是否仍处于 CDP 视口模拟中（供 finally 幂等清理）。 */
let emulationActive = false

/** 幂等清除 CDP 视口模拟：正常流程 5c 清一次，异常退出由 finally 兜底再清一次。 */
async function clearEmulation() {
  if (!emulationActive) return
  emulationActive = false
  try {
    await cdp('Emulation.clearDeviceMetricsOverride')
    console.log('[chain] 已清除 CDP 视口模拟，恢复原生窗口视口')
  } catch (error) {
    // 连接已断开等场景：清理意图已表达，吞掉错误，不掩盖主流程异常。
    console.error('[chain] 清除视口模拟失败（连接可能已断开）:', String(error))
  }
}

async function main() {
  try {
    await runChain()
  } finally {
    await clearEmulation()
  }
}

main().catch((error) => {
  console.error('窗口链执行失败:', error)
  process.exitCode = 1
})
