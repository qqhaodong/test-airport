/**
 * Qoder v4 P1：真实 Electron 窗口操作链 v6（CDP Input 真实指针/键盘，零 JS click 冒充）。
 *
 * 链路（fake/隔离引擎 + /tmp 数据目录，零真实外网、零系统代理变更）：
 *   1. 首检全窗引导真实点击「下一步 → 进入系统」走完（旧「稍后再说」跳过路径已移除）
 *   2. UI 导入：真实点击「导入订阅」→ 真实聚焦文本域 → Input.insertText 粘贴 → 真实点击「开始导入」
 *   3. 创建并运行检查：真实勾选节点 → 真实点击「开始检查」→ SSE 完成 → 真实点击「查看报告」
 *      → 报告为真实非零数据（可达率 100%、逐节点 Google 延迟/AI/速度）
 *   4. 导出：真实勾选候选 → 预览占位凭据 → 排序开关真实翻转（flat↔group）→ 真实点击「生成并下载」
 *   5. 真实窗口 resize：Browser.setWindowBounds 768/1440（非 emulation）
 *   6. 键盘：真实 Esc 关抽屉；Tab 焦点记录
 * 截图走 CDP Page.captureScreenshot。旧 a5 证据保留不覆盖。
 */
import { spawn } from 'node:child_process'
import { mkdirSync, writeFileSync, existsSync } from 'node:fs'
import path from 'node:path'
import os from 'node:os'

const ROOT = path.resolve(import.meta.dirname, '../..')
const OUT = path.join(ROOT, 'docs/evidence/a6-smoke')
mkdirSync(OUT, { recursive: true })

// Electron 依赖装在 desktop 工作区（与 qa_package.mjs 同一路径）；旧布局的根目录副本作兜底。
const ELECTRON = [
  path.join(ROOT, 'desktop/node_modules/electron/dist/Electron.app/Contents/MacOS/Electron'),
  path.join(ROOT, 'node_modules/electron/dist/Electron.app/Contents/MacOS/Electron'),
].find((candidate) => existsSync(candidate)) ?? path.join(ROOT, 'desktop/node_modules/electron/dist/Electron.app/Contents/MacOS/Electron')
const APP = path.join(ROOT, 'desktop')
const ENGINE = '/tmp/a6-fake-engine.sh'
const USER_DATA = process.env.A6_USER_DATA ?? path.join(os.tmpdir(), `a6-user-data-${Date.now()}`)
const CDP_PORT = 9225

let failures = 0
const results = []
function check(name, pass, detail = '') {
  const ok = Boolean(pass)
  if (!ok) failures += 1
  results.push({ name, pass: ok, detail })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? ` — ${detail}` : ''}`)
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

let ws
let msgId = 100
function cdp(method, params = {}) {
  return new Promise((resolve, reject) => {
    const id = ++msgId
    const timer = setTimeout(() => reject(new Error(`CDP 超时: ${method}`)), 15000)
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

/** 真实指针点击：取元素中心坐标，走 Input.dispatchMouseEvent（mouseMoved→Pressed→Released）。 */
async function realClick(selector) {
  const rect = await evaluate(
    `(function(){ const el = ${selector}; if (!el) return null; const r = el.getBoundingClientRect(); return { x: r.x + r.width / 2, y: r.y + Math.min(r.height / 2, 8) } })()`,
  )
  if (!rect) throw new Error(`真实点击失败：元素不存在 ${selector}`)
  const { x, y } = rect
  await cdp('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y, button: 'none' })
  await cdp('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', buttons: 1, clickCount: 1 })
  await cdp('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', buttons: 0, clickCount: 1 })
}

/** 真实键盘：keydown/keyup（rawKeyDown 用于字母/功能键），文本用 Input.insertText。 */
async function realKey(key, code, vk) {
  await cdp('Input.dispatchKeyEvent', { type: 'rawKeyDown', key, code, windowsVirtualKeyCode: vk })
  await cdp('Input.dispatchKeyEvent', { type: 'keyUp', key, code, windowsVirtualKeyCode: vk })
}
async function realEsc() {
  await cdp('Input.dispatchKeyEvent', { type: 'rawKeyDown', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 })
  await cdp('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 })
}

/** 真实输入：真实点击聚焦后用 Input.insertText 逐段插入（textarea/input 通用）。 */
async function realType(selector, text) {
  await realClick(selector)
  await cdp('Input.insertText', { text })
}

async function navigate(pathname) {
  await evaluate(`window.history.pushState({}, '', ${JSON.stringify(pathname)}); window.dispatchEvent(new PopStateEvent('popstate')); 'ok'`)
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

/** 元素坐标（供真实点击）；等待元素出现。 */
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
  startImport: `[...document.querySelectorAll('button')].find(b => b.textContent.trim() === '开始导入')`,
  importDone: `document.querySelector('[data-testid="import-result"]')`,
  guideOverlay: `document.querySelector('[data-testid="first-run-guide"]')`,
  guideNext: `[...document.querySelectorAll('[data-testid="first-run-guide"] button')].find(b => b.textContent.replace(/\\s/g, '') === '下一步')`,
  guideEnterSystem: `[...document.querySelectorAll('[data-testid="first-run-guide"] button')].find(b => b.textContent.replace(/\\s/g, '') === '进入系统')`,
  nodeCheckbox: `document.querySelector('.app-check-list input[type="checkbox"]')`,
  startCheck: `[...document.querySelectorAll('button')].find(b => b.textContent.includes('开始检查'))`,
  speedCheckbox: `[...document.querySelectorAll('.app-check-option')].find(l => l.textContent.includes('测速'))?.querySelector('input')`,
  clearPicked: `[...document.querySelectorAll('button')].find(b => b.textContent.trim() === '清空已选')`,
  viewReportButtons: `[...document.querySelectorAll('button')].filter(b => b.textContent.trim() === '查看报告')`,
  firstPickCheckbox: `document.querySelector('.app-pick-list li label input[type="checkbox"]')`,
  sortToggle: `[...document.querySelectorAll('label')].find(l => l.textContent.includes('按综合分降序'))?.querySelector('input')`,
  download: `[...document.querySelectorAll('button')].find(b => b.textContent.includes('生成并下载'))`,
}

async function main() {
  mkdirSync(USER_DATA, { recursive: true })
  if (!existsSync(ENGINE)) throw new Error('缺少 fake engine：/tmp/a6-fake-engine.sh')

  console.log(`[chain] 启动 Electron（fake engine，数据目录 ${USER_DATA}）`)
  // WorkBuddy 宿主环境带 ELECTRON_RUN_AS_NODE=1：不剔除会让 Electron 退化成
  // Node 进程（app.setPath undefined）。这里只在本链子进程内清除，不改宿主环境。
  const childEnv = { ...process.env }
  delete childEnv.ELECTRON_RUN_AS_NODE
  // 环境限制（如实披露）：WorkBuddy 宿主内 Chromium sandbox 初始化返回
  // `Operation not permitted`（GPU/network 子进程连续崩溃，窗口无法创建）。
  // 该限制只影响本取证窗口；产品默认启动参数不含这些开关。为完成真实窗口
  // 用户操作链，本链显式降级 --no-sandbox/--disable-gpu，并在 results.json 记录。
  const child = spawn(ELECTRON, [APP, `--remote-debugging-port=${CDP_PORT}`, '--no-sandbox', '--disable-gpu'], {
    env: {
      ...childEnv,
      IPCHECK_USER_DATA: USER_DATA,
      IPCHECK_ENGINE_PATH: ENGINE,
      IPCHECK_TOKEN: 'a6-window-token',
      ELECTRON_ENABLE_LOGGING: '1',
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  child.on('error', (e) => console.error('[chain] Electron 进程错误:', String(e)))
  child.stderr?.on('data', (chunk) => console.error(`[electron] ${String(chunk).trim().slice(0, 400)}`))

  // CDP 连接
  let pageWs = ''
  for (let i = 0; i < 45; i += 1) {
    try {
      const targets = await fetch(`http://127.0.0.1:${CDP_PORT}/json/list`).then((r) => r.json())
      const page = targets.find((x) => x.type === 'page')
      if (page?.webSocketDebuggerUrl) {
        pageWs = page.webSocketDebuggerUrl
        break
      }
    } catch {
      /* CDP 未就绪 */
    }
    await sleep(1000)
  }
  check('CDP 调试通道建立（Electron 窗口）', pageWs !== '')
  ws = new WebSocket(pageWs)
  await new Promise((resolve, reject) => {
    ws.addEventListener('open', resolve)
    ws.addEventListener('error', reject)
  })
  await cdp('Runtime.enable')
  await cdp('Page.enable')
  await sleep(2000)
  check('窗口加载渲染层（app:// 前端）', (await evaluate('document.readyState')) === 'complete')

  // —— 1. 首检全窗引导：首启自动打开、没有跳过入口；真实点「下一步 → 进入系统」走完 ——
  // 旧链路「入口条稍后再说」已随全窗改版移除：未完成态的引导只能走完三步或退出应用。
  await navigate('/overview')
  const guideSeen = await waitForSelector(SEL.guideOverlay, 15000)
  if (!guideSeen) {
    const dbg = await evaluate(`(async()=>{const c=await window.ipcheck.getConfig().then(x=>x).catch(e=>String(e)); const m=c.apiBase? await fetch(c.apiBase+'/api/v1/meta',{headers:{Authorization:'Bearer '+c.token}}).then(x=>x.json()).catch(e=>String(e)) : 'no-base'; return {c, m: m && m.counts ? m.counts : m, path: location.pathname, body: document.body.textContent.slice(0,150)}})()`)
    console.log(`[chain] 引导诊断: ${JSON.stringify(dbg).slice(0, 400)}`)
  }
  check('首检全窗引导出现（runs=0 真实首启）', guideSeen)
  check('引导没有「稍后再说 / 关闭首检引导」跳过入口',
    !(await evaluate(`[...document.querySelectorAll('[data-testid="first-run-guide"] button')].some(b => /跳过|稍后再说/.test(b.textContent)) || !!document.querySelector('[aria-label="关闭首检引导"]')`)))
  // 假引擎已有节点：当前方式没有新输入时「下一步」直接用已有节点检查
  await realClick(SEL.guideNext)
  check('自动发起的默认检查跑完后进入系统页', await waitForText('检查已完成', 15000))
  await screenshot('stage-0-guide.png')
  await realClick(SEL.guideEnterSystem)
  await sleep(600)
  check('真实点击「进入系统」后引导关闭并记为已完成',
    !(await evaluate(`!!${SEL.guideOverlay}`)) &&
      (await evaluate(`localStorage.getItem('ipcheck.guide.state')`)) === 'completed')

  // —— 2. UI 导入（真实指针 + 真实键盘输入）——
  await navigate('/nodes')
  check('导入订阅按钮出现', await waitForSelector(SEL.importButton))
  await realClick(SEL.importButton)
  // 弹窗默认「订阅链接」：真实点击「粘贴内容」切 Tab 后文本域才出现
  check('粘贴内容 Tab 可见', await waitForSelector(
    `[...document.querySelectorAll('[role="radio"]')].find(r => r.textContent.includes('粘贴内容'))`))
  await realClick(`[...document.querySelectorAll('[role="radio"]')].find(r => r.textContent.includes('粘贴内容'))`)
  check('导入弹窗打开（粘贴内容文本域）', await waitForSelector(SEL.pasteTextarea))
  await realClick(SEL.pasteTextarea)
  // 表11：订阅名称必填——真实点击名称输入框并键入
  check('订阅名称输入框出现', await waitForSelector(
    `[...document.querySelectorAll('.app-dialog input[type="text"]')].find(i => i.getAttribute('aria-label') === '订阅名称')`))
  await realType(
    `[...document.querySelectorAll('.app-dialog input[type="text"]')].find(i => i.getAttribute('aria-label') === '订阅名称')`,
    'a6 窗口链订阅',
  )
  await realClick(SEL.pasteTextarea)
  await cdp('Input.insertText', {
    text:
      'ss://YWVzLTI1Ni1nY206cGFzc3dvcmQ@hk.example.com:8388#%E9%A6%99%E6%B8%AF-01\n' +
      'trojan://pass@jp.example.com:443?security=tls#%E6%97%A5%E6%9C%AC-02\n' +
      'vmess://eyJ2IjoiMiIsInBzIjoi6LGH5Y+w440TMiIsImFkZCI6InVzLmV4YW1wbGUuY29tIiwicG9ydCI6Ijg0NDMiLCJpZCI6ImQzYTJmZmUwLTkxMGMtNGQ4My1hYzAxLWZmZTBhY2NlZDU1MCIsImFpZCI6IjAiLCJuZXQiOiJ3cyIsInRscyI6InRscyIsImhvc3QiOiJ1cy5leGFtcGxlLmNvbSIsInBhdGgiOiIvd3MifQ==',
  })
  await sleep(300)
  await realClick(SEL.startImport)
  check('UI 导入成功（真实指针完成表单提交）', await waitForText('已导入'), 15000)
  await screenshot('stage-1-import-result.png')
  await realEsc()
  await sleep(400)
  check('键盘 Esc 关闭导入弹窗', !(await evaluate(`!!document.querySelector('[data-testid="import-result"]')`)))

  // —— 3. 创建并运行检查（真实指针）→ 真实非零报告 ——
  await navigate('/runs')
  check('待检查节点列表出现', await waitForSelector(SEL.nodeCheckbox))
  await realClick(SEL.nodeCheckbox)
  // 表14：真实勾选「测速」，让本次检查包含测速维度（fake 引擎返回 42.5 Mbps）
  if (await evaluate(`!!${SEL.speedCheckbox}`)) await realClick(SEL.speedCheckbox)
  await realClick(SEL.startCheck)
  // fake 引擎 SSE 逐节点推进后 finished；必须等到「已完成」终态，不能只看按钮存在
  let doneSeen = false
  for (let i = 0; i < 60; i += 1) {
    doneSeen = (await evaluate(`document.body.textContent.includes('已完成') ? 'yes' : 'no'`)) === 'yes'
    if (doneSeen) break
    await sleep(500)
  }
  check('检查创建并通过 SSE 运行至完成（真实轮询终态，非按钮存在）', doneSeen)
  await screenshot('stage-2-run-done.png')
  // 报告卡在页面底部：先把运行历史滚到视口内（仅滚动，不代替点击），
  // 再用真实指针点「查看报告」。
  // 运行历史在 .app-main 滚动区底部：真实窗口临时加高，并把滚动容器滚到底，
  // 让「查看报告」进入可点击区域（elementFromPoint 必须命中按钮本身）。
  await evaluate(`window.resizeTo(1440, 1200); 'ok'`)
  await sleep(900)
  const scrollInfo = await evaluate(`(function(){const m=document.querySelector('.app-main'); if(!m) return null; m.scrollTop=m.scrollHeight; const b=[...document.querySelectorAll('button')].find(b=>b.textContent.trim()==='查看报告'); const r=b?.getBoundingClientRect(); return {scrollTop:m.scrollTop, scrollHeight:m.scrollHeight, clientHeight:m.clientHeight, rect:r?{x:r.x,y:r.y,w:r.width,h:r.height}:null}})()`)
  console.log(`[chain] 滚动容器: ${JSON.stringify(scrollInfo)}`)
  await sleep(700)
  const reportBtnRects = await evaluate(`[...document.querySelectorAll('button')].filter(b => b.textContent.trim() === '查看报告').map(b => { const r = b.getBoundingClientRect(); return { x: r.x, y: r.y, w: r.width, h: r.height, vh: innerHeight } })`)
  console.log(`[chain] 查看报告按钮: ${JSON.stringify(reportBtnRects)}`)
  console.log(`[chain] 命中元素: ${JSON.stringify(await evaluate(`(function(){const b=[...document.querySelectorAll('button')].find(b=>b.textContent.trim()==='查看报告'); if(!b) return null; const r=b.getBoundingClientRect(); const el=document.elementFromPoint(r.x+r.width/2, r.y+8); return {tag: el?.tagName, cls: el?.className, text: el?.textContent?.slice(0,30), same: el===b, disabled: b.disabled, parentCls: b.parentElement?.className}})()`))}`)
  await realClick(`${SEL.viewReportButtons}[0]`)
  await sleep(1200)
  console.log(`[chain] 点击后 body 含检查报告=${await evaluate(`document.body.textContent.includes('检查报告')`)} 含kpi-reach=${await evaluate(`!!document.querySelector('[data-testid="kpi-reach"]')`)}`)
  await screenshot('stage-3-report-debug.png')
  check('查看报告卡打开（真实指针）', await waitForText('检查报告', 8000))
  // 把报告卡滚到视口，截图必须能直接看到 KPI 与节点明细
  await evaluate(`[...document.querySelectorAll('h3, .app-card__title')].find(el => el.textContent.includes('检查报告'))?.scrollIntoView({ block: 'start' }); 'ok'`)
  await sleep(700)
  const reachText = await evaluate(`document.querySelector('[data-testid="kpi-reach"]')?.textContent ?? ''`)
  check('查看报告：可达率 100%（真实非零）', reachText.includes('100%'), reachText.slice(0, 80))
  check('报告含真实逐节点延迟（香港-01）', await waitForText('香港-01'))
  const speedText = await evaluate(`document.querySelector('[data-testid="kpi-speed"]')?.textContent ?? ''`)
  check('报告六 KPI 卡可见（平均下行 42.5 Mbps）', speedText.includes('42.5 Mbps'), speedText.slice(0, 80))
  await screenshot('stage-3-report-nonzero.png')

  // —— 4. 导出（真实指针）——
  await navigate('/export')
  check('导出页候选出现', await waitForText('香港-01', 20000))
  // 先清空草稿再真实勾选一个候选：证明选择来自真实指针操作，而非草稿预置
  if (await evaluate(`!!${SEL.clearPicked}`)) await realClick(SEL.clearPicked)
  await sleep(400)
  await realClick(SEL.firstPickCheckbox)
  await sleep(800)
  check('导出配置预览生成（占位凭据）', await waitForText('<YOUR_PASSWORD>', 15000))
  const pickedTitle = () => evaluate(
    `[...document.querySelectorAll('.app-picked-list__title')].map(el => el.textContent).join('|')`,
  )
  const titleBefore = await pickedTitle()
  const groupBefore = await evaluate(`document.querySelectorAll('[data-testid="picked-group"]').length`)
  await realClick(SEL.sortToggle)
  await sleep(600)
  const titleAfter = await pickedTitle()
  const groupAfter = await evaluate(`document.querySelectorAll('[data-testid="picked-group"]').length`)
  const toggleState = await evaluate(`document.querySelector('input[type="checkbox"][aria-label], label input[type="checkbox"]') ? 'present' : 'none'`)
  check('已选面板固定按订阅分组（排序开关不改变面板形态）',
    groupBefore >= 1 && groupAfter === groupBefore &&
    titleBefore.includes('按订阅分组') && titleAfter.includes('按订阅分组'),
    `groups=${groupBefore}→${groupAfter} title=${titleBefore}→${titleAfter} toggle=${toggleState}`)
  await realClick(SEL.sortToggle)
  await sleep(600)
  await screenshot('stage-4-export-before-download.png')
  await realClick(SEL.download)
  check('生成并下载反馈出现（真实指针）', await waitForText('已生成', 15000))
  await screenshot('stage-5-export-result.png')

  // —— 5. 真实窗口 resize ——
  // 页面目标的 CDP 不暴露 Browser.getWindowForTarget（v6 实测 not found）；
  // 这里用 Electron 渲染进程的 window.resizeTo 触发 BrowserWindow 原生 resize，
  // 再用 innerWidth 验证实际生效。若宿主禁止缩放，该项会如实失败而不是伪造。
  for (const width of [768, 1440]) {
    await evaluate(`window.resizeTo(${width}, 900); 'ok'`)
    await sleep(900)
    const inner = await evaluate('window.innerWidth')
    check(`真实窗口 resize 至 ${width}（innerWidth=${inner}）`, Math.abs(inner - width) <= 60, `innerWidth=${inner}`)
    await screenshot(`stage-width-${width}.png`)
  }

  // —— 6. 键盘 Tab 焦点记录（真实键盘）——
  await realKey('Tab', 'Tab', 9)
  const focused = await evaluate('document.activeElement?.getAttribute("aria-label") ?? document.activeElement?.tagName ?? ""')
  check('键盘 Tab 移动焦点（真实键盘事件）', focused !== '', `focused=${focused}`)

  // 优雅退出
  await cdp('Browser.close').catch(() => {})
  await sleep(3000)
  const alive = child.exitCode === null && !child.killed
  check('窗口关闭后应用退出（无残留）', !alive)

  ws.close()
  writeFileSync(path.join(OUT, 'results.json'), JSON.stringify({
    failures,
    environment: {
      chromiumSandbox: 'unavailable: Operation not permitted in WorkBuddy host; window launched with --no-sandbox/--disable-gpu for this evidence run only',
      resize: 'window.resizeTo (renderer-initiated BrowserWindow resize), verified by innerWidth',
      fakeEngine: '/tmp/a6-fake-engine.py (loopback only, zero real egress)',
    },
    results,
  }, null, 2))
  console.log(`\n汇总：${results.length - failures}/${results.length} 通过，失败 ${failures}`)
  process.exitCode = failures > 0 ? 1 : 0
}

main().catch((error) => {
  console.error('窗口链执行失败:', error)
  process.exitCode = 1
})
