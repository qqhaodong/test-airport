#!/usr/bin/env node
/**
 * A10 诚实验收审计
 *
 * 硬约束：
 * 1. 不通过 localStorage 作弊绕过首检引导
 * 2. 完整复用 A7 的真实 UI 流程（lines 400-434）
 * 3. 硬断言：guide closed、背景 inert 解除后才截图
 * 4. 失败就退出非零
 */

import { spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { chmodSync, existsSync, mkdirSync, readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const __filename = fileURLToPath(import.meta.url)
const __dirname = path.dirname(__filename)
const ROOT = path.resolve(__dirname, '../..')

const OUT = process.env.A10_EVIDENCE_DIR || `/tmp/a10-honest-${Date.now()}`
const CDP_PORT = parseInt(process.env.A10_CDP_PORT || '9500', 10)

mkdirSync(OUT, { recursive: true })

const FIXTURE = path.join(ROOT, 'scripts/evidence/fixtures/a7-fake-engine.py')
const APP = path.join(ROOT, 'desktop')
const ELECTRON = [
  path.join(ROOT, 'desktop/node_modules/electron/dist/Electron.app/Contents/MacOS/Electron'),
  path.join(ROOT, 'node_modules/electron/dist/Electron.app/Contents/MacOS/Electron'),
].find((c) => existsSync(c)) ?? path.join(ROOT, 'desktop/node_modules/electron/dist/Electron.app/Contents/MacOS/Electron')

const USER_DATA = `/tmp/a10-user-data-${Date.now()}`

console.log(`[a10] 证据输出：${OUT}`)
console.log(`[a10] ROOT：${ROOT}`)

const results = []
const screenshots = []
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
  console.error('[a10] 退出非零')
  process.exit(1)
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

async function screenshot(name) {
  const shot = await cdp('Page.captureScreenshot', { format: 'png' })
  const filePath = path.join(OUT, name)
  writeFileSync(filePath, Buffer.from(shot.data, 'base64'))
  screenshots.push(name)
  console.log(`📸 ${name}`)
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

// 复用 A7 的真实点击（CDP Input.dispatchMouseEvent）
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

// 复用 A7 的真实 Esc 键
async function realEsc() {
  await cdp('Input.dispatchKeyEvent', { type: 'rawKeyDown', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 })
  await cdp('Input.dispatchKeyEvent', { type: 'keyUp', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27 })
}

// 选择器（复用 A7）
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
  console.log('\n[a10] 计算源码哈希...')
  const fixtureHash = computeHash(path.join(ROOT, 'scripts/evidence/fixtures'))
  const frontendDistHash = computeHash(path.join(ROOT, 'frontend/dist'))

  console.log(`fixture 哈希: ${fixtureHash}`)
  console.log(`frontend/dist 哈希: ${frontendDistHash}`)

  check('隔离假引擎来自仓库', existsSync(FIXTURE), FIXTURE)

  mkdirSync(USER_DATA, { recursive: true })
  const engine = path.join(USER_DATA, 'engine.sh')
  writeFileSync(engine, `#!/bin/sh\nexec /usr/bin/python3 ${JSON.stringify(FIXTURE)} "$@"\n`)
  chmodSync(engine, 0o700)

  const token = 'a10-honest-token'

  console.log(`\n[a10] 启动 Electron（CDP 端口 ${CDP_PORT}）`)

  const childEnv = { ...process.env }
  delete childEnv.ELECTRON_RUN_AS_NODE
  delete childEnv.ELECTRON_DISABLE_SANDBOX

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

    console.log('\n[a10] ========== 场景 1: 首检全窗引导（真实 UI 流程）==========')

    // 完整复用 A7 lines 400-434
    await navigate('/overview')
    const guideOverlay = `document.querySelector('[data-testid="first-run-guide"]')`

    check('首检全窗引导出现（runs=0 真实首启）', await waitForSelector(guideOverlay, 15000))

    check(
      '引导没有关闭/跳过入口',
      !(await evaluate(
        `!!document.querySelector('[aria-label="关闭首检引导"]') || [...document.querySelectorAll('[data-testid="first-run-guide"] button')].some(b => /跳过|稍后再说/.test(b.textContent))`
      ))
    )

    check(
      '背景标题区/侧栏与主面板全部 inert',
      await evaluate(
        `['.app-titlebar', '.app-body'].every(s => document.querySelector(s)?.hasAttribute('inert'))`
      )
    )

    await realEsc()
    await sleep(300)
    check('真实 Esc 不关闭引导', await evaluate(`!!${guideOverlay}`))

    // fake-engine 自带 3 个节点
    check(
      '导入页提示本机已有节点',
      await waitForSelector(`document.querySelector('[data-testid="guide-existing-nodes"]')`, 8000)
    )

    await realClick(SEL.guideNext, { label: '引导「下一步」' })

    check('自动检查完成', await waitForText('检查已完成', 90000))

    await screenshot('a10-s1-guide-check-done.png')

    await realClick(SEL.guideEnterSystem, { label: '引导「进入系统」' })
    await sleep(500)

    // 硬断言：引导必须关闭
    const guideClosed = !(await evaluate(`!!${guideOverlay}`))
    check('真实点击「进入系统」后引导关闭', guideClosed)

    if (!guideClosed) {
      fatal('引导未关闭，无法继续（后续截图会被遮挡）')
    }

    check(
      '引导记为已完成',
      (await evaluate(`localStorage.getItem('ipcheck.guide.state')`)) === 'completed'
    )

    // 硬断言：背景 inert 必须解除
    const inertCleared = !(await evaluate(
      `['.app-titlebar', '.app-body'].some(s => document.querySelector(s)?.hasAttribute('inert'))`
    ))

    check('背景 inert 已解除', inertCleared)

    if (!inertCleared) {
      fatal('背景 inert 未解除，无法继续')
    }

    console.log('✓ 首检引导完整流程完成\n')

    console.log('\n[a10] ========== 场景 2: 节点表（1024×680，无遮挡）==========')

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
            rowCount: nodeRows.length,
            nodeNames: Array.from(nodeRows).slice(0, 3).map(r => r.textContent?.substring(0, 40))
          };
        })()
      `)

      if (nodesTable?.found && nodesTable?.rowCount > 0) {
        console.log(`✓ 节点表加载成功：${nodesTable.rowCount} 行`)
        break
      }
    }

    if (!nodesTable?.found || nodesTable?.rowCount === 0) {
      fatal('节点表未加载，无法截图')
    }

    check('节点表存在', nodesTable?.found === true, `${nodesTable?.rowCount}行`)
    check('节点数据已加载', nodesTable?.rowCount > 0, `${nodesTable?.rowCount}行`)

    await screenshot('a10-nodes-1024x680.png')

    console.log('\n[a10] ========== 场景 3: 768px 运行历史操作列 ==========')

    await cdp('Emulation.setDeviceMetricsOverride', {
      width: 768,
      height: 900,
      deviceScaleFactor: 1,
      mobile: false,
    })
    await sleep(800)

    await navigate('/runs')
    await sleep(2000)

    const runsCheck = await evaluate(`
      (function() {
        const vw = Math.round(innerWidth);
        const table = document.querySelector('[data-testid="run-history"]');
        if (!table) return { found: false, vw };

        const headerCells = Array.from(table.querySelectorAll('[role="columnheader"]'));
        let actionHeaderRect = null;
        for (const cell of headerCells) {
          const text = cell.textContent || '';
          if (text.includes('操作') || text.includes('Action')) {
            actionHeaderRect = cell.getBoundingClientRect();
            break;
          }
        }

        const rows = table.querySelectorAll('[role="row"]');
        let actionButtonRect = null;
        let actionButtonText = '';
        for (const row of rows) {
          const buttons = row.querySelectorAll('.app-cell-actions button');
          if (buttons.length > 0) {
            const btn = buttons[buttons.length - 1];
            actionButtonRect = btn.getBoundingClientRect();
            actionButtonText = btn.textContent?.trim() || '';
            break;
          }
        }

        let hasOverlap = false;
        if (actionHeaderRect && actionButtonRect) {
          hasOverlap = !(
            actionHeaderRect.right < actionButtonRect.left ||
            actionHeaderRect.left > actionButtonRect.right ||
            actionHeaderRect.bottom < actionButtonRect.top ||
            actionHeaderRect.top > actionButtonRect.bottom
          );
        }

        return {
          found: true,
          vw,
          hasActionHeader: !!actionHeaderRect,
          hasActionButton: !!actionButtonRect,
          actionButtonText,
          headerRect: actionHeaderRect ? {
            left: Math.round(actionHeaderRect.left),
            right: Math.round(actionHeaderRect.right),
            top: Math.round(actionHeaderRect.top),
            bottom: Math.round(actionHeaderRect.bottom)
          } : null,
          buttonRect: actionButtonRect ? {
            left: Math.round(actionButtonRect.left),
            right: Math.round(actionButtonRect.right),
            top: Math.round(actionButtonRect.top),
            bottom: Math.round(actionButtonRect.bottom)
          } : null,
          hasOverlap,
          headerOverflow: actionHeaderRect ? actionHeaderRect.right > vw : false,
          buttonOverflow: actionButtonRect ? actionButtonRect.right > vw : false
        };
      })()
    `)

    console.log(`768px 运行历史: vw=${runsCheck?.vw}`)
    console.log(`操作表头: ${JSON.stringify(runsCheck?.headerRect)}`)
    console.log(`操作按钮: ${JSON.stringify(runsCheck?.buttonRect)} 文字="${runsCheck?.actionButtonText}"`)
    console.log(`矩形相交: ${runsCheck?.hasOverlap}`)

    check('768px 运行历史表格存在', runsCheck?.found === true)

    if (runsCheck?.hasActionHeader && runsCheck?.hasActionButton) {
      check('768px 操作表头/按钮无相交', runsCheck.hasOverlap === false,
        `header=${JSON.stringify(runsCheck.headerRect)} button=${JSON.stringify(runsCheck.buttonRect)}`)
      check('768px 操作表头未超出', runsCheck.headerOverflow === false,
        `right=${runsCheck.headerRect?.right} vw=${runsCheck.vw}`)
      check('768px 操作按钮未超出', runsCheck.buttonOverflow === false,
        `right=${runsCheck.buttonRect?.right} vw=${runsCheck.vw}`)

      await screenshot('a10-runs-768px.png')

      if (runsCheck.hasOverlap) {
        console.log(`⚠️ 检测到 768px 相交，需要目检确认`)
      }
    }

    await cdp('Emulation.clearDeviceMetricsOverride')
    await sleep(300)

    writeFileSync(
      path.join(OUT, 'results.json'),
      JSON.stringify({
        timestamp: new Date().toISOString(),
        root: ROOT,
        output_dir: OUT,
        fixture_hash: fixtureHash,
        frontend_dist_hash: frontendDistHash,
        engine_base_url: baseUrl,
        total_checks: results.length,
        total_failures: failures,
        results,
        actual_screenshots: screenshots,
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
    child?.kill()
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.close()
    }
  }
}

main().catch((err) => {
  console.error('\n[a10] 错误:', err)
  process.exit(1)
})
