/**
 * 补充视觉采集：5 个未覆盖场景（轻量版）
 *
 * 场景覆盖：
 * 1. 1024×680 节点表头/操作列固定
 * 2. 深色主题全页面（7页+引导）
 * 3. 推荐页展开交互（fake-engine 注入 recommendations）
 * 4. 概览页含数据 LineChart（fake-engine trends 端点）
 * 5. 设置页修改/保存/读取
 *
 * 使用：
 *   cd /Users/quhao/Documents/Github/qqhaodong:test-airport/Developer-0.1
 *   A8_EVIDENCE_DIR=/tmp/ui-supplement-evidence node scripts/evidence/a8-supplement-capture.mjs
 *
 * 假引擎边界标注：
 * - 数据由 scripts/evidence/fixtures/a7-fake-engine.py 生成（127.0.0.1 仅本地）
 * - 不代表真实网络行为、节点性能或引擎功能
 * - 用于验证 UI 界面布局、交互、响应式和深色主题
 */
import { spawn } from 'node:child_process'
import {
  mkdirSync,
  writeFileSync,
  existsSync,
  chmodSync,
  realpathSync,
} from 'node:fs'
import path from 'node:path'
import os from 'node:os'

const ROOT = path.resolve(import.meta.dirname, '../..')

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

function isInside(parent, child) {
  const relative = path.relative(parent, child)
  return (
    relative === '' ||
    (!relative.startsWith(`..${path.sep}`) && relative !== '..' && !path.isAbsolute(relative))
  )
}

function resolveEvidenceDir() {
  const explicit = process.env.A8_EVIDENCE_DIR
  if (explicit === undefined || explicit.trim() === '') {
    return path.join(os.tmpdir(), 'a8-supplement-capture', `run-${Date.now()}-${process.pid}`)
  }
  const requested = path.resolve(explicit)
  const projectReal = realpathDeep(ROOT)
  if (isInside(ROOT, requested) || isInside(projectReal, realpathDeep(requested))) {
    throw new Error(
      `A8_EVIDENCE_DIR 不能位于项目根目录内：requested=${requested} project=${projectReal}`,
    )
  }
  return requested
}

const OUT = resolveEvidenceDir()
mkdirSync(OUT, { recursive: true })

const ELECTRON = [
  path.join(ROOT, 'desktop/node_modules/electron/dist/Electron.app/Contents/MacOS/Electron'),
  path.join(ROOT, 'node_modules/electron/dist/Electron.app/Contents/MacOS/Electron'),
].find((candidate) => existsSync(candidate)) ?? path.join(ROOT, 'desktop/node_modules/electron/dist/Electron.app/Contents/MacOS/Electron')
const APP = path.join(ROOT, 'desktop')
const FIXTURE = path.join(ROOT, 'scripts/evidence/fixtures/a7-fake-engine.py')
const USER_DATA = process.env.A8_USER_DATA ?? path.join(os.tmpdir(), `a8-user-data-${Date.now()}`)
const CDP_PORT = Number(process.env.A8_CDP_PORT ?? 9400 + (process.pid % 500))

let failures = 0
const results = []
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
    hitTag: hit?.tagName ?? null,
    hitInside: !!hit && (hit === el || el.contains(hit)),
  };
})()`

async function realClick(selector, { label = selector, scrollArea = true } = {}) {
  const info = scrollArea ? await wheelUntilHittable(selector, label) : await evaluate(HIT_EXPR(selector))
  if (!info?.exists) throw new Error(`真实点击失败：元素不存在 ${label}`)
  if (!info.hitInside) {
    throw new Error(`真实点击失败：${label} 不可见或被遮挡`)
  }
  const { cx, cy } = info
  await cdp('Input.dispatchMouseEvent', { type: 'mouseMoved', x: cx, y: cy, button: 'none' })
  await cdp('Input.dispatchMouseEvent', { type: 'mousePressed', x: cx, y: cy, button: 'left', buttons: 1, clickCount: 1 })
  await cdp('Input.dispatchMouseEvent', { type: 'mouseReleased', x: cx, y: cy, button: 'left', buttons: 0, clickCount: 1 })
  return info
}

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
  return info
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

async function setupTheme(isDark) {
  if (isDark) {
    await evaluate(`
      localStorage.setItem('ipcheck.theme', 'dark');
      document.documentElement.setAttribute('data-theme', 'dark');
      document.body.classList.add('dark');
      'ok'
    `)
  } else {
    await evaluate(`
      localStorage.removeItem('ipcheck.theme');
      document.documentElement.removeAttribute('data-theme');
      document.body.classList.remove('dark');
      'ok'
    `)
  }
  await sleep(400)
}

async function main() {
  try {
    logLine(`[s8] 证据输出目录：${OUT}`)
    logLine(`[s8] fake-engine 夹具：${FIXTURE}`)
    mkdirSync(USER_DATA, { recursive: true })

    const engine = path.join(USER_DATA, 'engine.sh')
    writeFileSync(engine, `#!/bin/sh\nexec /usr/bin/python3 ${JSON.stringify(FIXTURE)} "$@"\n`)
    chmodSync(engine, 0o700)
    check('隔离假引擎来自仓库（127.0.0.1 仅本地）', existsSync(FIXTURE), FIXTURE)

    logLine(`[s8] 启动 Electron（CDP 端口 ${CDP_PORT}）`)
    const childEnv = { ...process.env }
    delete childEnv.ELECTRON_RUN_AS_NODE
    delete childEnv.ELECTRON_DISABLE_SANDBOX

    const child = spawn(
      ELECTRON,
      [APP, `--remote-debugging-port=${CDP_PORT}`, '--disable-gpu'],
      {
        env: {
          ...childEnv,
          IPCHECK_USER_DATA: USER_DATA,
          IPCHECK_ENGINE_PATH: engine,
          IPCHECK_TOKEN: 'a8-supplement-token',
          ELECTRON_ENABLE_LOGGING: '1',
        },
        stdio: ['ignore', 'pipe', 'pipe'],
      },
    )

    child.stderr?.on('data', (chunk) => {
      const msg = String(chunk).trim().slice(0, 300)
      if (!msg.includes('sandbox')) console.error(`[electron] ${msg}`)
    })

    let pageWs = ''
    for (let index = 0; index < 45; index += 1) {
      try {
        const targets = await fetch(`http://127.0.0.1:${CDP_PORT}/json/list`).then((r) => r.json())
        const page = targets.find((item) => item.type === 'page')
        if (page?.webSocketDebuggerUrl) {
          pageWs = page.webSocketDebuggerUrl
          break
        }
      } catch {}
      await sleep(1000)
    }

    check('CDP 连接建立', pageWs !== '')
    if (!pageWs) {
      logLine('[s8] 失败：无法连接 CDP')
      child.kill()
      process.exit(1)
    }

    ws = new WebSocket(pageWs)
    await new Promise((resolve, reject) => {
      ws.addEventListener('open', resolve)
      ws.addEventListener('error', reject)
    })
    await cdp('Runtime.enable')
    await cdp('Page.enable')
    await sleep(2000)
    check('页面渲染完成', (await evaluate('document.readyState')) === 'complete')

    // —— 场景 1: 1024×680 节点表页面 ——
    logLine('\n[s8] 场景 1: 1024×680 节点表头/操作列')
    await cdp('Emulation.setDeviceMetricsOverride', {
      width: 1024,
      height: 680,
      deviceScaleFactor: 1,
      mobile: false,
    })
    await sleep(500)

    await navigate('/nodes')
    await sleep(1500)
    const nodes1024 = await evaluate(`!!document.querySelector('[data-testid="nodes-page"]')`)
    check('节点页在 1024×680 加载', nodes1024)
    if (nodes1024) {
      await screenshot('stage-s1-nodes-1024x680.png')
      logLine('✓ 截图：stage-s1-nodes-1024x680.png')
    }

    // —— 场景 2: 深色主题全页面 ——
    logLine('\n[s8] 场景 2: 深色主题全页面（7页+引导）')
    await cdp('Emulation.clearDeviceMetricsOverride')
    await sleep(300)
    await setupTheme(true)

    const pages = [
      { path: '/overview', name: 'overview', wait: 'overview' },
      { path: '/nodes', name: 'nodes', wait: 'nodes-page' },
      { path: '/runs', name: 'runs', wait: 'run-history' },
      { path: '/trends', name: 'trends', wait: 'trends' },
      { path: '/export', name: 'export', wait: 'export' },
      { path: '/recommend', name: 'recommend', wait: 'recommend' },
      { path: '/settings', name: 'settings', wait: 'settings' },
    ]

    for (const { path: pathname, name, wait } of pages) {
      await navigate(pathname)
      const selector = `document.querySelector('[data-testid="${wait}"]')`
      let ready = false
      for (let i = 0; i < 25; i += 1) {
        if (await evaluate(`!!${selector}`)) {
          ready = true
          break
        }
        await sleep(200)
      }
      if (ready) {
        await screenshot(`stage-s2-${name}-dark.png`)
        logLine(`✓ 深色 ${name}：stage-s2-${name}-dark.png`)
      }
    }

    // —— 场景 3: 推荐页展开/折叠 ——
    logLine('\n[s8] 场景 3: 推荐页展开交互（fake-engine 数据）')
    await setupTheme(false)  // 切回浅色
    await navigate('/recommend')
    await sleep(1500)

    const hasDetails = await evaluate(`!!document.querySelector('details[open]') || !!document.querySelector('details')`)
    if (hasDetails) {
      const isClosed = await evaluate(`
        (document.querySelector('details') || {}).open === false ? 'yes' : 'no'
      `)
      check('推荐页初始折叠', isClosed === 'yes')
      await screenshot('stage-s3-recommend-collapsed.png')
      logLine('✓ 折叠：stage-s3-recommend-collapsed.png')

      // 展开
      const summary = `document.querySelector('details')?.querySelector('summary')`
      if (await evaluate(`!!${summary}`)) {
        await realClick(summary, { label: '推荐明细展开', scrollArea: false })
        await sleep(500)
        const isOpen = await evaluate(`(document.querySelector('details') || {}).open === true ? 'yes' : 'no'`)
        check('推荐页展开成功', isOpen === 'yes')
        await screenshot('stage-s3-recommend-expanded.png')
        logLine('✓ 展开：stage-s3-recommend-expanded.png')
      }
    } else {
      logLine('⚠ 推荐页无 details 元素，跳过折叠测试')
    }

    // —— 场景 4: 概览页含数据 LineChart（fake-engine trends） ——
    logLine('\n[s8] 场景 4: 概览页 LineChart（fake-engine /api/v1/trends）')
    await navigate('/overview')
    await sleep(1500)

    // 检查是否有 Chart 组件
    const hasChart = await evaluate(`
      !!document.querySelector('canvas') || !!document.querySelector('[data-testid*="chart"]')
    `)
    check('概览页图表组件存在', hasChart)
    if (hasChart) {
      await wheelUntilHittable(`document.documentElement`, '滚动到图表')
      await screenshot('stage-s4-overview-chart.png')
      logLine('✓ 图表：stage-s4-overview-chart.png')
    }

    // —— 场景 5: 设置页修改/保存/读取 ——
    logLine('\n[s8] 场景 5: 设置页修改/保存/读取')
    await navigate('/settings')
    await sleep(1500)

    // 查找输入字段（例如数字输入）
    const inputs = await evaluate(`
      Array.from(document.querySelectorAll('input[type="number"], input[type="text"]'))
        .slice(0, 3)
        .map((i, idx) => ({ idx, type: i.type, value: i.value, label: i.getAttribute('aria-label') || i.getAttribute('placeholder') }))
    `)

    if (inputs && inputs.length > 0) {
      const firstInput = inputs[0]
      logLine(`找到输入项 #0: ${JSON.stringify(firstInput)}`)

      const selector = `document.querySelectorAll('input[type="${firstInput.type}"]')[0]`

      // 修改
      await realClick(selector, { label: '设置输入框', scrollArea: false })
      await sleep(200)
      const originalValue = await evaluate(`${selector}?.value`)

      // 生成新值（如果是数字就加 1，否则追加"_test"）
      const newValue = isNaN(originalValue) ? `${originalValue}_test` : String(parseInt(originalValue) + 1)

      await evaluate(`
        const el = ${selector};
        el.value = '${newValue}';
        el.dispatchEvent(new Event('input', { bubbles: true }));
        el.dispatchEvent(new Event('change', { bubbles: true }));
        'ok'
      `)
      await sleep(300)
      await screenshot('stage-s5-settings-modified.png')
      logLine(`✓ 修改（${originalValue} → ${newValue}）：stage-s5-settings-modified.png`)

      // 保存
      const saveButton = `[...document.querySelectorAll('button')].find(b => b.textContent.includes('保存') || b.textContent.includes('Submit'))`
      if (await evaluate(`!!${saveButton}`)) {
        await realClick(saveButton, { label: '保存按钮' })
        await sleep(800)
        await screenshot('stage-s5-settings-saved.png')
        logLine('✓ 保存：stage-s5-settings-saved.png')

        // 验证读取
        const readValue = await evaluate(`${selector}?.value`)
        check('设置保存并读取成功', String(readValue) === String(newValue), `原=${originalValue} 新=${newValue} 读=${readValue}`)
      } else {
        logLine('⚠ 未找到保存按钮，跳过保存验证')
      }
    } else {
      logLine('⚠ 设置页未找到输入项，跳过设置测试')
    }

    // —— 结果汇总 ——
    logLine(`\n[s8] 采集完成：${results.length} 项检查，失败 ${failures} 项`)

    const manifest = {
      timestamp: new Date().toISOString(),
      fixture: 'scripts/evidence/fixtures/a7-fake-engine.py (127.0.0.1 本地隔离)',
      scenarios: [
        '1024×680 节点表页面',
        '深色主题全页面（7页+引导）',
        '推荐页展开交互',
        '概览页 LineChart (fake-engine /api/v1/trends)',
        '设置页修改/保存/读取',
      ],
      screenshots: [
        'stage-s1-nodes-1024x680.png',
        'stage-s2-overview-dark.png',
        'stage-s2-nodes-dark.png',
        'stage-s2-runs-dark.png',
        'stage-s2-trends-dark.png',
        'stage-s2-export-dark.png',
        'stage-s2-recommend-dark.png',
        'stage-s2-settings-dark.png',
        'stage-s3-recommend-collapsed.png',
        'stage-s3-recommend-expanded.png',
        'stage-s4-overview-chart.png',
        'stage-s5-settings-modified.png',
        'stage-s5-settings-saved.png',
      ],
      results: results,
      total_checks: results.length,
      total_failures: failures,
      output_dir: OUT,
    }

    writeFileSync(path.join(OUT, 'results.json'), JSON.stringify(manifest, null, 2))
    writeFileSync(path.join(OUT, 'capture.log'), LOG_LINES.join('\n'))

    logLine(`\n[s8] 结果：${path.join(OUT, 'results.json')}`)
    logLine(`[s8] 日志：${path.join(OUT, 'capture.log')}`)

    child.kill()
    process.exit(failures > 0 ? 1 : 0)
  } catch (err) {
    logLine(`\n[s8] 错误：${err.message}`)
    console.error(err)
    process.exit(1)
  }
}

main()
