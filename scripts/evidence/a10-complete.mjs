#!/usr/bin/env node
/**
 * A10 完整验收审计
 *
 * 场景覆盖：
 * 1. 首检引导（真实UI流程，复用A7）
 * 2. 节点表（1024×680，无遮挡）
 * 3. 运行中任务768px（操作文字相交检测）
 * 4. 深色主题
 * 5. 推荐评分展开
 * 6. 概览折线图
 * 7. 设置持久化
 */

import { spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { chmodSync, existsSync, mkdirSync, readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __filename = fileURLToPath(import.meta.url)
const __dirname = path.dirname(__filename)
const ROOT = path.resolve(__dirname, '../..')

const OUT = process.env.A10_EVIDENCE_DIR || `/tmp/a10-complete-${Date.now()}`
const CDP_PORT = parseInt(process.env.A10_CDP_PORT || '9500', 10)
const USE_PAUSABLE_ENGINE = process.env.A10_USE_PAUSABLE === 'true'

mkdirSync(OUT, { recursive: true })

const FIXTURE = USE_PAUSABLE_ENGINE
  ? path.join(ROOT, 'scripts/evidence/fixtures/a10-fake-engine-pausable.py')
  : path.join(ROOT, 'scripts/evidence/fixtures/a7-fake-engine.py')
const APP = path.join(ROOT, 'desktop')
const ELECTRON = [
  path.join(ROOT, 'desktop/node_modules/electron/dist/Electron.app/Contents/MacOS/Electron'),
  path.join(ROOT, 'node_modules/electron/dist/Electron.app/Contents/MacOS/Electron'),
].find((c) => existsSync(c)) ?? path.join(ROOT, 'desktop/node_modules/electron/dist/Electron.app/Contents/MacOS/Electron')

const USER_DATA = `/tmp/a10-user-data-${Date.now()}`

console.log(`[a10] 证据输出：${OUT}`)
console.log(`[a10] ROOT：${ROOT}`)
console.log(`[a10] FIXTURE：${USE_PAUSABLE_ENGINE ? 'pausable' : 'standard'}`)

const results = []
const screenshots = []
const screenshotMetadata = []
let failures = 0
let ws = null

function check(name, pass, detail = '') {
  const ok = Boolean(pass)
  if (!ok) failures++
  results.push({ name, pass: ok, detail })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? ` — ${detail}` : ''}`)
}

function fatal(msg) {
  console.error(`\n[a10] 致命错误: ${msg}`)
  throw new Error(`FATAL: ${msg}`)
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

let msgId = 100
function cdp(method, params = {}) {
  return new Promise((resolve, reject) => {
    if (!ws || ws.readyState !== WebSocket.OPEN) {
      return reject(new Error('CDP 未连接'))
    }
    const id = ++msgId
    const timer = setTimeout(() => reject(new Error(`CDP 超时: ${method}`)), 20000)

    const onMessage = (event) => {
      try {
        const msg = JSON.parse(event.data)
        if (msg.id === id) {
          clearTimeout(timer)
          ws.removeEventListener('message', onMessage)
          if (msg.error) reject(new Error(`${method}: ${msg.error.message}`))
          else resolve(msg.result || {})
        }
      } catch (err) {
        clearTimeout(timer)
        ws.removeEventListener('message', onMessage)
        reject(err)
      }
    }

    ws.addEventListener('message', onMessage)
    ws.send(JSON.stringify({ id, method, params }))
  })
}

async function evaluate(expression, timeoutMs = 15000) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('evaluate 超时')), timeoutMs)
    cdp('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true })
      .then((result) => {
        clearTimeout(timer)
        if (result.exceptionDetails) {
          reject(new Error(`页面异常: ${result.exceptionDetails.text}`))
        } else {
          resolve(result.result?.value)
        }
      })
      .catch((err) => {
        clearTimeout(timer)
        reject(err)
      })
  })
}

async function screenshot(name, metadata = {}) {
  // 截图前硬检查：区分引导截图和普通页面截图
  const isGuideScreenshot = metadata.isGuideScreenshot === true

  const guideOpen = await evaluate(`!!document.querySelector('[data-testid="first-run-guide"]')`)

  if (isGuideScreenshot) {
    // 引导截图模式：断言引导必须可见
    if (!guideOpen) {
      fatal(`截图前检查失败：引导截图要求引导可见，但引导已关闭（${name}）`)
    }
    // 引导打开时背景就是 inert，不检查
  } else {
    // 普通页面截图模式：断言引导必须关闭，背景必须无 inert
    if (guideOpen) {
      fatal(`截图前检查失败：普通页面截图要求引导关闭，但引导仍然打开（${name}）`)
    }

    const hasInert = await evaluate(`['.app-titlebar', '.app-body'].some(s => document.querySelector(s)?.hasAttribute('inert'))`)
    if (hasInert) {
      fatal(`截图前检查失败：背景仍然 inert（${name}）`)
    }
  }

  // 检查路由匹配（如果指定）
  if (metadata.route) {
    const currentPath = await evaluate(`window.location.pathname`)
    if (currentPath !== metadata.route) {
      fatal(`截图前检查失败：路由不匹配（${name}）期望=${metadata.route} 实际=${currentPath}`)
    }
  }

  // 执行截图
  const shot = await cdp('Page.captureScreenshot', { format: 'png' })
  const filePath = path.join(OUT, name)
  const buffer = Buffer.from(shot.data, 'base64')
  writeFileSync(filePath, buffer)

  screenshots.push(name)

  // 获取实际视口尺寸
  const actualViewport = await evaluate(`({ w: window.innerWidth, h: window.innerHeight })`)

  screenshotMetadata.push({
    filename: name,
    absolutePath: filePath,
    sizeBytes: buffer.length,
    viewport: `${actualViewport.w}×${actualViewport.h}`,
    ...metadata
  })

  console.log(`📸 ${name} (${buffer.length} bytes, ${actualViewport.w}×${actualViewport.h})`)
  return name
}

async function navigate(pathname) {
  await evaluate(
    `window.history.pushState({}, '', ${JSON.stringify(pathname)}); window.dispatchEvent(new PopStateEvent('popstate')); 'ok'`
  )
  await sleep(400)
}

async function waitForText(text, timeoutMs = 12000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if ((await evaluate(`document.body.textContent.includes(${JSON.stringify(text)}) ? 'yes' : 'no'`)) === 'yes') {
      return true
    }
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

async function realClick(selector, { label = '按钮' } = {}) {
  const rect = await evaluate(`
    (function() {
      const el = ${selector};
      if (!el) return null;
      const r = el.getBoundingClientRect();
      return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
    })()
  `)

  if (!rect) {
    throw new Error(`${label}: 元素未找到`)
  }

  await cdp('Input.dispatchMouseEvent', {
    type: 'mousePressed',
    x: rect.x,
    y: rect.y,
    button: 'left',
    clickCount: 1,
  })

  await sleep(50)

  await cdp('Input.dispatchMouseEvent', {
    type: 'mouseReleased',
    x: rect.x,
    y: rect.y,
    button: 'left',
    clickCount: 1,
  })

  console.log(`✓ 真实点击: ${label}`)
  await sleep(200)
}

async function realEsc() {
  await cdp('Input.dispatchKeyEvent', { type: 'rawKeyDown', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 })
  await cdp('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 })
}

const SEL = {
  guideNext: `[...document.querySelectorAll('[data-testid="first-run-guide"] button')].find(b => b.textContent.replace(/\\s/g, '') === '下一步')`,
  guideEnterSystem: `[...document.querySelectorAll('[data-testid="first-run-guide"] button')].find(b => b.textContent.replace(/\\s/g, '') === '进入系统')`,
}

function computeHash(dir) {
  const hash = createHash('sha256')
  const files = []

  function walk(d) {
    for (const name of readdirSync(d)) {
      const full = path.join(d, name)
      const stat = statSync(full)
      if (stat.isDirectory()) {
        if (!name.startsWith('.') && name !== 'node_modules') walk(full)
      } else {
        files.push(full)
      }
    }
  }

  walk(dir)
  files.sort()

  for (const file of files) {
    hash.update(readFileSync(file))
  }

  return hash.digest('hex')
}


async function main() {
  console.log('\n[a10] 读取 Git 信息...')

  // 动态读取真实的 Git branch 和 HEAD
  const gitInfo = await new Promise((resolve) => {
    const branchProc = spawn('git', ['branch', '--show-current'], { cwd: ROOT })
    let branchName = ''
    branchProc.stdout.on('data', (d) => { branchName += d.toString() })
    branchProc.on('close', () => {
      const headProc = spawn('git', ['rev-parse', '--short', 'HEAD'], { cwd: ROOT })
      let headSha = ''
      headProc.stdout.on('data', (d) => { headSha += d.toString() })
      headProc.on('close', () => {
        resolve({
          branch: branchName.trim(),
          head: headSha.trim()
        })
      })
    })
  })

  console.log(`Git: branch=${gitInfo.branch} HEAD=${gitInfo.head}`)

  console.log('\n[a10] 计算源码哈希...')
  const fixtureHash = computeHash(path.dirname(FIXTURE))
  const frontendDistHash = computeHash(path.join(ROOT, 'frontend/dist'))
  const globalCssHash = createHash('sha256').update(readFileSync(path.join(ROOT, 'frontend/src/styles/global.css'))).digest('hex')

  console.log(`fixture 目录哈希: ${fixtureHash}`)
  console.log(`frontend/dist 哈希: ${frontendDistHash}`)
  console.log(`global.css 哈希: ${globalCssHash}`)

  check('隔离假引擎来自仓库', existsSync(FIXTURE), FIXTURE)

  mkdirSync(USER_DATA, { recursive: true })
  const engine = path.join(USER_DATA, 'engine.sh')
  writeFileSync(engine, `#!/bin/sh\nexec /usr/bin/python3 ${JSON.stringify(FIXTURE)} "$@"\n`)
  chmodSync(engine, 0o700)

  const token = 'a10-complete-token'

  console.log(`\n[a10] 启动 Electron（CDP 端口 ${CDP_PORT}）`)

  const childEnv = { ...process.env }
  delete childEnv.ELECTRON_RUN_AS_NODE
  delete childEnv.ELECTRON_DISABLE_SANDBOX

  // 如果使用 pausable engine，设置环境变量
  if (USE_PAUSABLE_ENGINE) {
    childEnv.IPCHECK_FAKE_PAUSE_RUNNING = 'true'
    console.log('✓ 启用 pausable engine（running状态暂停60秒）')
  }

  const child = spawn(ELECTRON, [APP, `--remote-debugging-port=${CDP_PORT}`, '--disable-gpu'], {
    env: {
      ...childEnv,
      IPCHECK_USER_DATA: USER_DATA,
      IPCHECK_ENGINE_PATH: engine,
      IPCHECK_TOKEN: token,
      ELECTRON_ENABLE_LOGGING: '1',
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  })

  child.stdout?.on('data', (chunk) => {
    const msg = String(chunk).trim()
    if (msg && !msg.includes('[INFO]')) console.log(`[electron] ${msg.slice(0, 200)}`)
  })

  try {
    console.log('\n[a10] 等待 CDP 连接...')
    let pageWs = ''
    for (let i = 0; i < 90; i++) {
      try {
        const targets = await fetch(`http://127.0.0.1:${CDP_PORT}/json/list`).then((r) => r.json())
        const page = targets.find((item) => item.type === 'page')
        if (page?.webSocketDebuggerUrl) {
          pageWs = page.webSocketDebuggerUrl
          break
        }
      } catch {
        // Electron may not have opened its debugging endpoint yet.
      }
      await sleep(500)
    }

    check('CDP 连接建立', pageWs !== '')
    if (!pageWs) fatal('CDP 连接失败')

    ws = new WebSocket(pageWs)
    await new Promise((resolve, reject) => {
      ws.addEventListener('open', resolve, { once: true })
      ws.addEventListener('error', reject, { once: true })
    })

    await cdp('Runtime.enable')
    await cdp('Page.enable')
    await cdp('Network.enable')
    await sleep(2500)

    console.log('\n[a10] 等待 engine.json...')
    const engineJsonPath = path.join(USER_DATA, 'data', 'engine.json')
    let baseUrl = ''
    for (let i = 0; i < 90; i++) {
      if (existsSync(engineJsonPath)) {
        const engineInfo = JSON.parse(readFileSync(engineJsonPath, 'utf-8'))
        baseUrl = engineInfo.baseUrl || `http://127.0.0.1:${engineInfo.port}`
        console.log(`✓ engine.json: ${baseUrl}`)
        break
      }
      await sleep(500)
    }

    check('engine.json 生成', baseUrl !== '', `baseUrl=${baseUrl}`)
    if (!baseUrl) fatal('engine.json 未生成')

    const metaAPI = await evaluate(`
      (async () => {
        try {
          const r = await fetch('${baseUrl}/api/v1/meta');
          const d = await r.json();
          return { ok: r.ok, version: d.version };
        } catch (e) {
          return { error: e.message };
        }
      })()
    `)

    check('前端连接到引擎', metaAPI?.ok === true, `version=${metaAPI?.version}`)

    await evaluate(`window.resizeTo(1024, 680)`)
    await sleep(800)
    const windowSize = await evaluate(`({ w: window.outerWidth, h: window.outerHeight })`)
    check('窗口尺寸 1024×680', Math.abs(windowSize.w - 1024) <= 20 && Math.abs(windowSize.h - 680) <= 50,
      `${windowSize.w}×${windowSize.h}`)

    console.log('\n[a10] ========== 场景 1: 首检引导（真实UI流程）==========')

    await navigate('/overview')
    const guideOverlay = `document.querySelector('[data-testid="first-run-guide"]')`

    check('首检全窗引导出现', await waitForSelector(guideOverlay, 15000))

    check(
      '引导没有关闭/跳过入口',
      !(await evaluate(
        `!!document.querySelector('[aria-label="关闭首检引导"]') || [...document.querySelectorAll('[data-testid="first-run-guide"] button')].some(b => /跳过|稍后再说/.test(b.textContent))`
      ))
    )

    check(
      '背景全部 inert',
      await evaluate(
        `['.app-titlebar', '.app-body'].every(s => document.querySelector(s)?.hasAttribute('inert'))`
      )
    )

    await realEsc()
    await sleep(300)
    check('真实 Esc 不关闭引导', await evaluate(`!!${guideOverlay}`))

    check(
      '导入页提示本机已有节点',
      await waitForSelector(`document.querySelector('[data-testid="guide-existing-nodes"]')`, 8000)
    )

    await realClick(SEL.guideNext, { label: '引导「下一步」' })

    check('自动检查完成', await waitForText('检查已完成', 90000))

    const viewport1 = await evaluate(`({ w: innerWidth, h: innerHeight })`)
    await screenshot('a10-s1-guide-check-done.png', {
      scene: '首检引导完成',
      theme: 'light',
      route: '/overview',
      viewport: `${viewport1.w}×${viewport1.h}`,
      fixtureState: 'initial',
      isGuideScreenshot: true
    })

    await realClick(SEL.guideEnterSystem, { label: '引导「进入系统」' })
    await sleep(500)

    const guideClosed = !(await evaluate(`!!${guideOverlay}`))
    check('引导关闭', guideClosed)

    if (!guideClosed) {
      fatal('引导未关闭，无法继续')
    }

    check(
      '引导记为已完成',
      (await evaluate(`localStorage.getItem('ipcheck.guide.state')`)) === 'completed'
    )

    const inertCleared = !(await evaluate(
      `['.app-titlebar', '.app-body'].some(s => document.querySelector(s)?.hasAttribute('inert'))`
    ))

    check('背景 inert 已解除', inertCleared)

    if (!inertCleared) {
      fatal('背景 inert 未解除')
    }

    console.log('✓ 首检引导完成\n')

    console.log('\n[a10] ========== 场景 2: 节点表（1024×680）==========')

    await navigate('/nodes')
    await sleep(2000)

    let nodesTable = null
    for (let attempt = 0; attempt < 15; attempt++) {
      await sleep(1000)

      nodesTable = await evaluate(`
        (function() {
          const table = document.querySelector('[role="table"][aria-label*="节点"]');
          if (!table) return { found: false };
          const nodeRows = table.querySelectorAll('[role="row"][tabindex="0"]');
          return {
            found: true,
            rowCount: nodeRows.length
          };
        })()
      `)

      if (nodesTable?.found && nodesTable?.rowCount > 0) {
        console.log(`✓ 节点表加载：${nodesTable.rowCount} 行`)
        break
      }
    }

    if (!nodesTable?.found || nodesTable?.rowCount === 0) {
      fatal('节点表未加载')
    }

    check('节点表存在', nodesTable?.found === true, `${nodesTable?.rowCount}行`)
    check('节点数据已加载', nodesTable?.rowCount > 0)

    const viewport2 = await evaluate(`({ w: innerWidth, h: innerHeight })`)
    await screenshot('a10-s2-nodes-1024x680.png', {
      scene: '节点表',
      theme: 'light',
      route: '/nodes',
      viewport: `${viewport2.w}×${viewport2.h}`,
      fixtureState: 'with-nodes'
    })

    console.log('\n[a10] ========== 场景 3: 深色主题 ==========')

    // 通过标题栏的"深色"按钮切换主题
    const darkThemeButton = `[...document.querySelectorAll('.app-titlebar button')].find(b => b.textContent.includes('深色') || b.textContent.includes('Dark'))`

    const hasDarkButton = await waitForSelector(darkThemeButton, 3000)

    if (!hasDarkButton) {
      fatal('未找到标题栏深色主题按钮')
    }

    // 确保按钮在视口内
    await evaluate(`(${darkThemeButton}).scrollIntoView({ block: 'center' })`)
    await sleep(300)

    const darkButtonRect = await evaluate(`
      (function() {
        const btn = ${darkThemeButton};
        const rect = btn.getBoundingClientRect();
        return {
          inViewport: rect.top >= 0 && rect.bottom <= window.innerHeight &&
                     rect.left >= 0 && rect.right <= window.innerWidth
        };
      })()
    `)

    if (!darkButtonRect.inViewport) {
      fatal('深色主题按钮不在视口内')
    }

    await realClick(darkThemeButton, { label: '深色主题按钮' })
    await sleep(500)

    const theme = await evaluate(`document.documentElement.getAttribute('data-theme')`)
    check('切换到深色主题', theme === 'dark')

    if (theme !== 'dark') {
      fatal('深色主题切换失败')
    }

    const viewport3 = await evaluate(`({ w: innerWidth, h: innerHeight })`)
    await screenshot('a10-s3-dark-theme-nodes.png', {
      scene: '深色主题-节点表',
      theme: 'dark',
      route: '/nodes',
      viewport: `${viewport3.w}×${viewport3.h}`,
      fixtureState: 'with-nodes'
    })

    // 切回浅色主题（通过点击"浅色"按钮）
    const lightThemeButton = `[...document.querySelectorAll('.app-titlebar button')].find(b => b.textContent.includes('浅色') || b.textContent.includes('Light'))`

    const hasLightButton = await waitForSelector(lightThemeButton, 3000)

    if (!hasLightButton) {
      fatal('未找到标题栏浅色主题按钮')
    }

    await evaluate(`(${lightThemeButton}).scrollIntoView({ block: 'center' })`)
    await sleep(300)

    await realClick(lightThemeButton, { label: '浅色主题按钮' })
    await sleep(500)

    const lightTheme = await evaluate(`document.documentElement.getAttribute('data-theme')`)
    check('切换回浅色主题', lightTheme === 'light')

    if (lightTheme !== 'light') {
      fatal('浅色主题切换失败')
    }

    console.log('\n[a10] ========== 场景 4: 运行中任务768px（操作文字相交检测）==========')

    // 场景4仅在 pausable 模式下执行（标准模式任务完成太快，无法捕获运行中状态）
    if (!USE_PAUSABLE_ENGINE) {
        console.log('[场景4跳过] 标准模式下无法保证运行中状态，仅在 pausable 模式下验证')
        results.push({ name: '场景4-运行中行检测', pass: 'skipped', detail: 'reason=standard-mode，需要 pausable engine' })
        results.push({ name: '运行中行存在', pass: 'skipped', detail: 'reason=standard-mode' })
        results.push({ name: '运行中行有操作按钮', pass: 'skipped', detail: 'reason=standard-mode' })
        results.push({ name: '按钮文本不覆盖', pass: 'skipped', detail: 'reason=standard-mode' })
        results.push({ name: 'sticky 背景不透明', pass: 'skipped', detail: 'reason=standard-mode' })
        results.push({ name: 'interrupted 行三按钮检查', pass: 'skipped', detail: 'reason=standard-mode' })
        console.log('✓ 场景4已跳过（需要 pausable engine），继续场景5\n')
    } else {

    // 通过真实 UI 创建新任务：进入 /runs → 全选 → 开始检查
    console.log('通过真实 UI 创建检查任务...')

    // 先获取创建前的 run ID 集合
    const runIdsBefore = await evaluate(`
      (async () => {
        try {
          const r = await fetch('${baseUrl}/api/v1/runs');
          const d = await r.json();
          return d.items ? d.items.map(item => item.id) : [];
        } catch (e) {
          return [];
        }
      })()
    `)

    console.log(`创建前的 run IDs: ${runIdsBefore.length} 个`)

    await navigate('/runs')
    await sleep(2000)

    // 点击"全选"
    const selectAllButton = `document.querySelector('button[aria-label*="全选"], button[title*="全选"]') || [...document.querySelectorAll('button')].find(b => b.textContent.includes('全选'))`
    const hasSelectAll = await waitForSelector(selectAllButton, 5000)

    if (!hasSelectAll) {
      fatal('未找到"全选"按钮')
    }

    // 滚动到可见并点击
    await evaluate(`(${selectAllButton}).scrollIntoView({ block: 'center' })`)
    await sleep(300)

    const selectAllRect = await evaluate(`
      (function() {
        const btn = ${selectAllButton};
        const rect = btn.getBoundingClientRect();
        const inViewport = rect.top >= 0 && rect.bottom <= window.innerHeight &&
                          rect.left >= 0 && rect.right <= window.innerWidth;
        return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2, inViewport };
      })()
    `)

    if (!selectAllRect.inViewport) {
      fatal('"全选"按钮不在视口内')
    }

    const hitEl = await evaluate(`document.elementFromPoint(${selectAllRect.x}, ${selectAllRect.y})?.tagName`)
    console.log(`"全选"按钮命中元素: ${hitEl}`)

    await realClick(selectAllButton, { label: '全选' })
    console.log('✓ 已点击全选')
    await sleep(500)

    // 点击"开始检查(3)"
    const startCheckButton = `[...document.querySelectorAll('button')].find(b => b.textContent.includes('开始检查') || b.textContent.includes('Start Check'))`
    const hasStartCheck = await waitForSelector(startCheckButton, 3000)

    if (!hasStartCheck) {
      fatal('未找到"开始检查"按钮')
    }

    await evaluate(`(${startCheckButton}).scrollIntoView({ block: 'center' })`)
    await sleep(300)

    await realClick(startCheckButton, { label: '开始检查' })
    console.log('✓ 已点击开始检查')

    // 等待新任务创建
    await sleep(3000)

    // 获取创建后的 run ID 集合，找出新 ID
    const runIdsAfter = await evaluate(`
      (async () => {
        try {
          const r = await fetch('${baseUrl}/api/v1/runs');
          const d = await r.json();
          return d.items ? d.items.map(item => item.id) : [];
        } catch (e) {
          return [];
        }
      })()
    `)

    const newRunIds = runIdsAfter.filter(id => !runIdsBefore.includes(id))

    if (newRunIds.length === 0) {
      fatal('未检测到新创建的 run')
    }

    const latestRunId = newRunIds[0]
    console.log(`最新 run id: ${latestRunId}`)
    check('获取最新 run id', latestRunId !== null, `id=${latestRunId}`)

    // 切换到 768px 视口
    await cdp('Emulation.setDeviceMetricsOverride', {
      width: 768,
      height: 900,
      deviceScaleFactor: 1,
      mobile: false,
    })
    await sleep(800)

    await navigate('/runs')
    await sleep(2000)

    // 查找运行中行（严格匹配 run id 和运行中状态）
    const runningRowCheck = await evaluate(`
      (function() {
        const table = document.querySelector('[data-testid="run-history"]');
        if (!table) return { found: false, reason: 'no-table' };

        const rows = Array.from(table.querySelectorAll('[role="row"]'));
        let runningRow = null;

        for (const row of rows) {
          const cells = row.querySelectorAll('[role="cell"]');
          let hasRunId = false;
          let hasRunningStatus = false;

          for (const cell of cells) {
            const text = cell.textContent || '';
            const title = cell.getAttribute('title') || '';

            // 检查 run id
            if (text.includes('${latestRunId}') || title.includes('${latestRunId}')) {
              hasRunId = true;
            }

            // 检查运行中状态
            if (text.includes('运行中') || text.includes('Running') || text.includes('进行中')) {
              hasRunningStatus = true;
            }
          }

          // 必须同时匹配
          if (hasRunId && hasRunningStatus) {
            runningRow = row;
            break;
          }
        }

        if (!runningRow) {
          return {
            found: false,
            hasRunningRow: false,
            reason: 'no-match',
            searchedRunId: '${latestRunId}'
          };
        }

        // 滚动运行中行到可见区域
        runningRow.scrollIntoView({ block: 'center', behavior: 'smooth' });

        return { found: true, hasRunningRow: true, runId: '${latestRunId}' };
      })()
    `)

    await sleep(500)

    if (!runningRowCheck.hasRunningRow) {
      fatal('未找到运行中行（run id: ' + latestRunId + '，状态：运行中）')
    }

    check('运行中行存在', runningRowCheck.hasRunningRow, `run id=${latestRunId}`)

    // 检查运行中行的操作列（运行中行只有"查看""查看报告"）
    const runningRowButtonCheck = await evaluate(`
      (function() {
        const table = document.querySelector('[data-testid="run-history"]');
        if (!table) return { found: false };

        const rows = Array.from(table.querySelectorAll('[role="row"]'));
        let runningRow = null;

        // 重新查找运行中行
        for (const row of rows) {
          const cells = row.querySelectorAll('[role="cell"]');
          let hasRunId = false;
          let hasRunningStatus = false;

          for (const cell of cells) {
            const text = cell.textContent || '';
            const title = cell.getAttribute('title') || '';

            if (text.includes('${latestRunId}') || title.includes('${latestRunId}')) {
              hasRunId = true;
            }

            if (text.includes('运行中') || text.includes('Running') || text.includes('进行中')) {
              hasRunningStatus = true;
            }
          }

          if (hasRunId && hasRunningStatus) {
            runningRow = row;
            break;
          }
        }

        if (!runningRow) return { found: false, reason: 'row-disappeared' };

        // 获取操作列
        const actionsCell = runningRow.querySelector('.app-cell-actions');
        if (!actionsCell) return { found: true, hasActions: false };

        // 检查 sticky 列的 computed 背景
        const actionsCellStyle = window.getComputedStyle(actionsCell);
        const bgColor = actionsCellStyle.backgroundColor;
        const bgOpacity = actionsCellStyle.opacity;

        // 获取按钮信息
        const buttons = Array.from(actionsCell.querySelectorAll('button'));
        const buttonData = buttons.map(btn => {
          const rect = btn.getBoundingClientRect();
          const isVisible = rect.top >= 0 && rect.bottom <= window.innerHeight &&
                           rect.left >= 0 && rect.right <= window.innerWidth;

          // 检查 elementFromPoint
          const centerX = rect.left + rect.width / 2;
          const centerY = rect.top + rect.height / 2;
          const hitEl = document.elementFromPoint(centerX, centerY);
          const isHit = hitEl === btn || btn.contains(hitEl);

          // 检查按钮文本是否被裁切
          const btnStyle = window.getComputedStyle(btn);
          const textOverflow = btnStyle.textOverflow;
          const overflow = btnStyle.overflow;

          return {
            text: btn.textContent?.trim(),
            rect: {
              left: Math.round(rect.left),
              right: Math.round(rect.right),
              top: Math.round(rect.top),
              bottom: Math.round(rect.bottom),
              width: Math.round(rect.width),
              height: Math.round(rect.height)
            },
            isVisible,
            isHit,
            isKeyboardAccessible: btn.tabIndex >= 0 && !btn.disabled,
            textOverflow,
            overflow
          };
        });

        // 检查按钮间是否有文本覆盖（不是几何相交，而是视觉覆盖）
        let hasButtonTextOverlap = false;
        for (let i = 0; i < buttonData.length; i++) {
          for (let j = i + 1; j < buttonData.length; j++) {
            const a = buttonData[i].rect;
            const b = buttonData[j].rect;
            // 只检查明显的文本区域覆盖（有间隙gap不算）
            const overlaps = a.right > b.left + 5 && a.left < b.right - 5 &&
                            a.bottom > b.top + 5 && a.top < b.bottom - 5;
            if (overlaps) hasButtonTextOverlap = true;
          }
        }

        // 检查后方列的文本是否透出（检查触发方式列等）
        const triggerCell = Array.from(runningRow.querySelectorAll('[role="cell"]')).find(c => {
          const text = c.textContent || '';
          return text.includes('手动发起') || text.includes('定时') || text.includes('Manual') || text.includes('Scheduled');
        });

        let textShowThrough = false;
        if (triggerCell) {
          const triggerRect = triggerCell.getBoundingClientRect();
          const actionsCellRect = actionsCell.getBoundingClientRect();

          // 检查是否有几何重叠（这是正常的 sticky 行为）
          const overlaps = !(triggerRect.right < actionsCellRect.left ||
                            triggerRect.left > actionsCellRect.right);

          if (overlaps) {
            // 重叠是正常的，但检查文字是否透出
            // 解析最终不透明度：element opacity * background alpha
            let bgAlpha = 1.0;
            const rgbaMatch = bgColor.match(/rgba?\\s*\\(\\s*[\\d.]+\\s*,\\s*[\\d.]+\\s*,\\s*[\\d.]+\\s*(?:,\\s*([\\d.]+))?\\s*\\)/);
            if (rgbaMatch && rgbaMatch[1] !== undefined) {
              bgAlpha = parseFloat(rgbaMatch[1]);
            }

            const finalOpacity = parseFloat(bgOpacity) * bgAlpha;
            const hasOpaqueBackground = finalOpacity >= 0.9;

            textShowThrough = !hasOpaqueBackground;
          }
        }

        return {
          found: true,
          hasActions: true,
          buttonCount: buttons.length,
          buttons: buttonData,
          hasButtonTextOverlap,
          actionsCellBackground: bgColor,
          actionsCellOpacity: bgOpacity,
          textShowThrough
        };
      })()
    `)

    check('运行中行有操作按钮', runningRowButtonCheck.hasActions && runningRowButtonCheck.buttonCount > 0,
      `count=${runningRowButtonCheck.buttonCount}`)

    if (!runningRowButtonCheck.hasActions || runningRowButtonCheck.buttonCount === 0) {
      fatal(`运行中行操作按钮${!runningRowButtonCheck.hasActions ? '不存在' : '数量为0'}`)
    }

    check('按钮文本不覆盖', !runningRowButtonCheck.hasButtonTextOverlap)
    check('sticky 背景不透明', !runningRowButtonCheck.textShowThrough,
      `bg=${runningRowButtonCheck.actionsCellBackground} opacity=${runningRowButtonCheck.actionsCellOpacity}`)

    // 验证每个按钮可达
    for (const btn of runningRowButtonCheck.buttons) {
      check(`按钮"${btn.text}"可见`, btn.isVisible, `rect=${JSON.stringify(btn.rect)}`)
      check(`按钮"${btn.text}"可命中`, btn.isHit)
      check(`按钮"${btn.text}"键盘可达`, btn.isKeyboardAccessible)
    }

    // 额外检查：查找 interrupted 行（如果存在）
    const interruptedRowCheck = await evaluate(`
      (function() {
        const table = document.querySelector('[data-testid="run-history"]');
        if (!table) return { found: false };

        const rows = Array.from(table.querySelectorAll('[role="row"]'));

        for (const row of rows) {
          const cells = row.querySelectorAll('[role="cell"]');

          for (const cell of cells) {
            const text = cell.textContent || '';
            if (text.includes('interrupted') || text.includes('中断') || text.includes('Interrupted')) {
              // 找到 interrupted 行，检查三按钮
              const actionsCell = row.querySelector('.app-cell-actions');
              if (actionsCell) {
                const buttons = Array.from(actionsCell.querySelectorAll('button'));
                const buttonTexts = buttons.map(b => b.textContent?.trim());

                return {
                  found: true,
                  hasInterruptedRow: true,
                  buttonCount: buttons.length,
                  buttonTexts
                };
              }
            }
          }
        }

        return { found: true, hasInterruptedRow: false };
      })()
    `)

    if (interruptedRowCheck.hasInterruptedRow) {
      check('interrupted 行有三按钮', interruptedRowCheck.buttonCount === 3,
        `实际=${interruptedRowCheck.buttonCount} 按钮=${interruptedRowCheck.buttonTexts.join(',')}`)
    } else {
      console.log('⊘ 未找到 interrupted 行，跳过三按钮检查')
      results.push({ name: 'interrupted 行三按钮检查', pass: 'skipped', detail: '无 interrupted 行' })
    }

    const viewport4 = await evaluate(`({ w: innerWidth, h: innerHeight })`)
    await screenshot('a10-s4-runs-768px-running.png', {
      scene: '运行历史768px-运行中',
      theme: 'light',
      route: '/runs',
      viewport: `${viewport4.w}×${viewport4.h}`,
      fixtureState: 'with-running-task',
      runId: latestRunId
    })

    await cdp('Emulation.clearDeviceMetricsOverride')
    await sleep(300)

    }

    console.log('\n[a10] ========== 场景 5: 推荐评分展开 ==========')

    await navigate('/recommend')
    await sleep(2000)

    // 查找实际的评分详情（.app-recommend-grid > details.app-fold > summary）
    const recommendCheck = await evaluate(`
      (function() {
        const grid = document.querySelector('.app-recommend-grid');
        if (!grid) return { found: false, reason: 'no-grid' };

        const details = grid.querySelector('details.app-fold');
        if (!details) return { found: false, reason: 'no-details' };

        const summary = details.querySelector('summary');
        const summaryText = summary?.textContent || '';

        if (!summaryText.includes('纯净度评分明细')) {
          return { found: false, reason: 'wrong-summary', text: summaryText };
        }

        return {
          found: true,
          hasDetails: true,
          summaryText,
          isOpen: details.hasAttribute('open')
        };
      })()
    `)

    check('推荐评分详情存在', recommendCheck.found === true)

    if (!recommendCheck.found) {
      fatal('推荐评分详情未找到：' + recommendCheck.reason)
    }

    // 点击展开
    const summarySelector = `.app-recommend-grid details.app-fold > summary`
    await realClick(summarySelector, { label: '纯净度评分明细' })
    await sleep(500)

    // 验证展开后的 .app-purity 结构
    const expandedCheck = await evaluate(`
      (function() {
        const details = document.querySelector('.app-recommend-grid details.app-fold');
        if (!details || !details.hasAttribute('open')) {
          return { isOpen: false };
        }

        const puritySection = details.querySelector('.app-purity');
        if (!puritySection) {
          return { isOpen: true, hasPurity: false };
        }

        const visibleText = puritySection.textContent || '';
        const rect = puritySection.getBoundingClientRect();
        const isVisible = rect.height > 0 && rect.width > 0;

        return {
          isOpen: true,
          hasPurity: true,
          isVisible,
          visibleText: visibleText.substring(0, 100)
        };
      })()
    `)

    check('评分详情已展开', expandedCheck.isOpen)
    check('.app-purity 存在', expandedCheck.hasPurity)
    check('评分明细可见', expandedCheck.isVisible, `text=${expandedCheck.visibleText}`)

    if (!expandedCheck.isOpen || !expandedCheck.hasPurity || !expandedCheck.isVisible) {
      fatal('评分详情展开失败')
    }

    const viewport5 = await evaluate(`({ w: innerWidth, h: innerHeight })`)
    await screenshot('a10-s5-recommend-scores-expanded.png', {
      scene: '推荐评分展开',
      theme: 'light',
      route: '/recommend',
      viewport: `${viewport5.w}×${viewport5.h}`,
      fixtureState: 'with-score-details'
    })

    console.log('\n[a10] ========== 场景 6: 概览折线图 ==========')

    await navigate('/overview')
    await sleep(2000)

    // 查找实际的折线图：svg.app-chart__svg[role=img] with aria-label="近 7 天平均延迟趋势"
    const chartCheck = await evaluate(`
      (function() {
        const svg = document.querySelector('svg.app-chart__svg[role="img"]');
        if (!svg) return { found: false, reason: 'no-svg' };

        const ariaLabel = svg.getAttribute('aria-label') || '';
        if (!ariaLabel.startsWith('近 7 天平均延迟趋势')) {
          return { found: false, reason: 'wrong-label', label: ariaLabel };
        }

        // 获取数据点（circles）
        const circles = svg.querySelectorAll('circle');

        // 获取路径（paths）
        const paths = svg.querySelectorAll('path');

        const rect = svg.getBoundingClientRect();

        return {
          found: true,
          circleCount: circles.length,
          pathCount: paths.length,
          ariaLabel,
          rect: {
            left: Math.round(rect.left),
            right: Math.round(rect.right),
            top: Math.round(rect.top),
            bottom: Math.round(rect.bottom),
            width: Math.round(rect.width),
            height: Math.round(rect.height)
          },
          inViewport: rect.top >= 0 && rect.bottom <= window.innerHeight &&
                      rect.left >= 0 && rect.right <= window.innerWidth
        };
      })()
    `)

    check('概览折线图存在', chartCheck.found === true)

    if (!chartCheck.found) {
      fatal('概览折线图未找到：' + chartCheck.reason)
    }

    check('折线图有路径', chartCheck.pathCount > 0, `paths=${chartCheck.pathCount}`)
    check('折线图有数据点', chartCheck.circleCount >= 2, `circles=${chartCheck.circleCount}`)

    if (chartCheck.pathCount === 0) {
      fatal('折线图没有路径（path）')
    }

    if (chartCheck.circleCount < 2) {
      fatal('折线图数据点不足（需要至少2个点）')
    }

    // 如果不在视口内，滚动
    if (!chartCheck.inViewport) {
      console.log('折线图不在视口内，滚动...')
      await evaluate(`document.querySelector('svg.app-chart__svg[role="img"]').scrollIntoView({ block: 'center' })`)
      await sleep(500)

      // 重新读取矩形
      const newRect = await evaluate(`
        (function() {
          const svg = document.querySelector('svg.app-chart__svg[role="img"]');
          const rect = svg.getBoundingClientRect();
          return {
            left: Math.round(rect.left),
            right: Math.round(rect.right),
            top: Math.round(rect.top),
            bottom: Math.round(rect.bottom),
            inViewport: rect.top >= 0 && rect.bottom <= window.innerHeight &&
                       rect.left >= 0 && rect.right <= window.innerWidth
          };
        })()
      `)

      check('折线图滚动后在视口内', newRect.inViewport, `rect=${JSON.stringify(newRect)}`)

      if (!newRect.inViewport) {
        fatal('折线图滚动后仍不在视口内')
      }
    }

    const viewport6 = await evaluate(`({ w: innerWidth, h: innerHeight })`)
    await screenshot('a10-s6-overview-linechart.png', {
      scene: '概览折线图',
      theme: 'light',
      route: '/overview',
      viewport: `${viewport6.w}×${viewport6.h}`,
      fixtureState: 'with-history-data',
      chartPoints: chartCheck.circleCount,
      chartPaths: chartCheck.pathCount
    })

    console.log('\n[a10] ========== 场景 7: 设置持久化 ==========')

    // 导航到运行时设置页
    await navigate('/settings/runtime')
    await sleep(2000)

    // 读取原始测试端口值
    const originalPort = await evaluate(`
      (async () => {
        try {
          const r = await fetch('${baseUrl}/api/v1/settings');
          const d = await r.json();
          return d.settings?.run?.testPort ?? 7891;
        } catch (e) {
          return null;
        }
      })()
    `)

    if (originalPort === null) {
      fatal('无法读取原始测试端口值')
    }

    console.log(`原始测试端口: ${originalPort}`)

    // 计算目标新值（+1，确保在有效范围内）
    const newTargetPort = originalPort === 7891 ? 7892 : 7891
    console.log(`目标新端口: ${newTargetPort}`)

    // 查找测试实例端口输入框
    const portInputSelector = `document.querySelector('input[aria-label*="测试实例端口"], input[name*="testPort"]')`

    const hasPortInput = await waitForSelector(portInputSelector, 5000)

    if (!hasPortInput) {
      fatal('未找到测试实例端口输入框')
    }

    // 滚动到可见
    await evaluate(`(${portInputSelector}).scrollIntoView({ block: 'center' })`)
    await sleep(300)

    // 检查输入框在视口内
    const inputRect = await evaluate(`
      (function() {
        const input = ${portInputSelector};
        const rect = input.getBoundingClientRect();
        return {
          inViewport: rect.top >= 0 && rect.bottom <= window.innerHeight &&
                     rect.left >= 0 && rect.right <= window.innerWidth
        };
      })()
    `)

    if (!inputRect.inViewport) {
      fatal('测试端口输入框不在视口内')
    }

    // 通过真实用户交互修改端口值（focus + selectAll + insertText）
    await evaluate(`(${portInputSelector}).focus()`)
    await sleep(200)

    await evaluate(`(${portInputSelector}).select()`)
    await sleep(200)

    await cdp('Input.insertText', { text: String(newTargetPort) })
    await sleep(500)

    console.log(`✓ 已输入新端口值: ${newTargetPort}`)

    // 验证输入框的值
    const inputValue = await evaluate(`(${portInputSelector}).value`)
    check('输入框值已更新', inputValue === String(newTargetPort), `期望=${newTargetPort} 实际=${inputValue}`)

    if (inputValue !== String(newTargetPort)) {
      fatal('输入框值未正确更新')
    }

    // 查找并点击保存按钮
    const saveButton = `[...document.querySelectorAll('button')].find(b => b.textContent.includes('保存') || b.textContent.includes('Save'))`
    const hasSaveButton = await waitForSelector(saveButton, 3000)

    if (!hasSaveButton) {
      fatal('未找到保存按钮')
    }

    await evaluate(`(${saveButton}).scrollIntoView({ block: 'center' })`)
    await sleep(300)

    await realClick(saveButton, { label: '保存设置' })
    console.log('✓ 已点击保存')
    await sleep(1000)

    // 验证保存后的 UI 值
    const uiValueAfterSave = await evaluate(`(${portInputSelector}).value`)
    console.log(`保存后 UI 值: ${uiValueAfterSave}`)

    // 验证保存后的引擎值
    const engineValueAfterSave = await evaluate(`
      (async () => {
        try {
          const r = await fetch('${baseUrl}/api/v1/settings');
          const d = await r.json();
          return d.settings?.run?.testPort;
        } catch (e) {
          return null;
        }
      })()
    `)

    console.log(`保存后引擎值: ${engineValueAfterSave}`)

    check('保存后 UI 值正确', uiValueAfterSave === String(newTargetPort),
      `期望=${newTargetPort} 实际=${uiValueAfterSave}`)
    check('保存后引擎值正确', engineValueAfterSave === newTargetPort,
      `期望=${newTargetPort} 实际=${engineValueAfterSave}`)

    if (uiValueAfterSave !== String(newTargetPort) || engineValueAfterSave !== newTargetPort) {
      fatal('设置保存失败')
    }

    // 刷新页面验证持久化
    console.log('刷新页面验证持久化...')
    await evaluate(`window.location.reload()`)
    await sleep(3000)

    // 重新导航到设置页
    await navigate('/settings/runtime')
    await sleep(2000)

    // 验证刷新后的 UI 值
    const uiValueAfterRefresh = await evaluate(`
      (function() {
        const input = document.querySelector('input[aria-label*="测试实例端口"], input[name*="testPort"]');
        return input ? input.value : null;
      })()
    `)

    console.log(`刷新后 UI 值: ${uiValueAfterRefresh}`)

    // 验证刷新后的引擎值
    const engineValueAfterRefresh = await evaluate(`
      (async () => {
        try {
          const r = await fetch('${baseUrl}/api/v1/settings');
          const d = await r.json();
          return d.settings?.run?.testPort;
        } catch (e) {
          return null;
        }
      })()
    `)

    console.log(`刷新后引擎值: ${engineValueAfterRefresh}`)

    // 硬断言：刷新后必须保持新值
    check('刷新后 UI 值持久化', uiValueAfterRefresh === String(newTargetPort),
      `期望=${newTargetPort} 实际=${uiValueAfterRefresh}`)
    check('刷新后引擎值持久化', engineValueAfterRefresh === newTargetPort,
      `期望=${newTargetPort} 实际=${engineValueAfterRefresh}`)

    if (uiValueAfterRefresh !== String(newTargetPort) || engineValueAfterRefresh !== newTargetPort) {
      fatal('设置未持久化')
    }

    const viewport7 = await evaluate(`({ w: innerWidth, h: innerHeight })`)
    await screenshot('a10-s7-settings-persist.png', {
      scene: '设置持久化验证',
      theme: 'light',
      route: '/settings/runtime',
      viewport: `${viewport7.w}×${viewport7.h}`,
      fixtureState: 'after-refresh',
      limitation: '仅验证页面刷新后的前端状态持久化，不代表引擎进程重启后的磁盘持久化'
    })

    // 保存结果
    writeFileSync(
      path.join(OUT, 'results.json'),
      JSON.stringify({
        timestamp: new Date().toISOString(),
        root: ROOT,
        branch: gitInfo.branch,
        head: gitInfo.head,
        output_dir: OUT,
        fixture_hash: fixtureHash,
        frontend_dist_hash: frontendDistHash,
        global_css_hash: globalCssHash,
        hash_verification_warning: "源码 hash 与 dist hash 分离记录，不能证明构建对应关系。实际验收需在隔离环境从稳定快照构建并记录完整源码清单与产物 hash。若源码在证据采集期间变化，此证据作废。",
        settings_persistence_warning: "场景7仅验证页面刷新后前端状态持久化（localStorage/sessionStorage），未验证引擎进程重启后的磁盘持久化。真实引擎重启验证需要杀死引擎进程并重新启动。",
        engine_base_url: baseUrl,
        use_pausable_engine: USE_PAUSABLE_ENGINE,
        total_checks: results.length,
        total_failures: failures,
        results,
        actual_screenshots: screenshots,
        screenshot_metadata: screenshotMetadata,
      }, null, 2)
    )

    console.log(`\n[a10] 采集完成：${results.length} 项检查，失败 ${failures} 项`)
    console.log(`[a10] 截图：${screenshots.length} 张`)
    console.log(`\n[a10] 结果：${path.join(OUT, 'results.json')}`)

    if (failures > 0) {
      console.log(`\n⚠️  ${failures} 项检查失败`)
      process.exitCode = 1
    }

  } finally {
    // 只清理本次启动的子进程
    if (child) {
      console.log('清理本次启动的 Electron 进程...')

      // 先检查进程是否已退出
      if (child.exitCode !== null || child.signalCode !== null) {
        console.log(`✓ Electron 进程已退出（exitCode=${child.exitCode}, signal=${child.signalCode}）`)
      } else {
        // 进程还在运行，尝试优雅退出
        await new Promise((resolve) => {
          let resolved = false
          let sigtermTimer = null
          let sigkillTimer = null

          const cleanup = (code, signal) => {
            if (!resolved) {
              resolved = true
              if (sigtermTimer) clearTimeout(sigtermTimer)
              if (sigkillTimer) clearTimeout(sigkillTimer)
              console.log(`✓ Electron 进程已退出（code=${code ?? child.exitCode}, signal=${signal ?? child.signalCode}）`)
              resolve()
            }
          }

          // 先注册退出监听（必须在发送信号前注册，避免错过事件）
          child.once('exit', cleanup)
          child.once('close', cleanup)

          // 再发送 SIGTERM
          if (!child.killed) {
            try {
              child.kill('SIGTERM')
            } catch (e) {
              console.log('发送 SIGTERM 失败（进程可能已退出）:', e.message)
              cleanup(null, null)
              return
            }
          }

          // 3秒后升级到 SIGKILL
          sigtermTimer = setTimeout(() => {
            if (!resolved) {
              console.log('SIGTERM 超时，升级到 SIGKILL')
              try {
                child.kill('SIGKILL')
              } catch (e) {
                console.log('发送 SIGKILL 失败（进程可能已退出）:', e.message)
                cleanup(null, null)
                return
              }

              // SIGKILL 后再等3秒兜底（有界超时，避免无限等待）
              sigkillTimer = setTimeout(() => {
                if (!resolved) {
                  console.log('⚠️  SIGKILL 超时，强制结束清理（进程可能成为僵尸）')
                  cleanup(null, null)
                }
              }, 3000)
            }
          }, 3000)
        })
      }

      console.log('✓ Electron 进程清理完成')
    }

    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.close()
    }
  }
}

main().catch((err) => {
  console.error('\n[a10] 错误:', err)
  process.exit(1)
})
