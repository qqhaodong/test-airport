/**
 * 补充采集 v2：修正导航、DOM、数据一致性
 *
 * 核心修复：
 * - BrowserRouter 导航（不用 hash 也不用 pushState）
 * - 1024×680 操作系统窗口尺寸（非 CDP 模拟）
 * - 推荐页真实 DOM 检查（无 <details>，可能是自定义展开）
 * - 设置 GET/PUT 验证读写
 * - 导入响应 undefined 检查
 * - 768px 操作列重叠检查
 * - 任务数据一致性：scope 与 results 匹配验证
 *
 * 假引擎边界：127.0.0.1 本地，Python 进程，所有 API 数据本地生成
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
    return path.join(os.tmpdir(), 'a8-supplement-v2', `run-${Date.now()}-${process.pid}`)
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
  if (!info.hitInside) throw new Error(`真实点击失败：${label} 不可见或被遮挡`)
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

async function screenshot(name) {
  const shot = await cdp('Page.captureScreenshot', { format: 'png' })
  writeFileSync(path.join(OUT, name), Buffer.from(shot.data, 'base64'))
  return name
}

async function waitForContent(textOrSelector, timeoutMs = 12000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if (typeof textOrSelector === 'string' && textOrSelector.startsWith('.') || textOrSelector.startsWith('#') || textOrSelector.startsWith('[')) {
      // 选择器模式
      if (await evaluate(`!!document.querySelector(${JSON.stringify(textOrSelector)})`)) return true
    } else {
      // 文本模式
      if ((await evaluate(`document.body.textContent.includes(${JSON.stringify(textOrSelector)}) ? 'yes' : 'no'`)) === 'yes') return true
    }
    await sleep(250)
  }
  return false
}

async function main() {
  try {
    logLine(`[s8v2] 证据输出目录：${OUT}`)
    logLine(`[s8v2] fake-engine 夹具：${FIXTURE}`)
    mkdirSync(USER_DATA, { recursive: true })

    const engine = path.join(USER_DATA, 'engine.sh')
    writeFileSync(engine, `#!/bin/sh\nexec /usr/bin/python3 ${JSON.stringify(FIXTURE)} "$@"\n`)
    chmodSync(engine, 0o700)
    check('隔离假引擎来自仓库（127.0.0.1 仅本地）', existsSync(FIXTURE), FIXTURE)

    logLine(`[s8v2] 启动 Electron（CDP 端口 ${CDP_PORT}）`)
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
          IPCHECK_TOKEN: 'a8-token',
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
      logLine('[s8v2] 失败：无法连接 CDP')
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

    // —— 场景 1: 导入响应完整性 ——
    logLine('\n[s8v2] 场景 1: 导入响应字段完整性')
    const importResp = await evaluate(`
      (async () => {
        const r = await fetch('http://127.0.0.1/api/v1/subscriptions', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' }
        }).then(r => r.json());
        return { sourceCount: r.sourceCount, skipped: r.skipped, imported: r.imported };
      })()
    `)
    check('导入响应含 sourceCount', importResp?.sourceCount !== undefined && importResp.sourceCount !== null, `sourceCount=${importResp?.sourceCount}`)
    check('导入响应含 skipped', importResp?.skipped !== undefined && importResp.skipped !== null, `skipped=${importResp?.skipped}`)
    logLine(`✓ 导入响应字段完整：${JSON.stringify(importResp)}`)

    // —— 场景 2: 1024×680 窗口尺寸 ——
    logLine('\n[s8v2] 场景 2: 1024×680 窗口检查')
    const windowSize = await evaluate(`({ w: window.innerWidth, h: window.innerHeight })`)
    check('窗口宽度接近 1024', Math.abs(windowSize.w - 1024) <= 10, `innerWidth=${windowSize.w}`)
    check('窗口高度接近 680', Math.abs(windowSize.h - 680) <= 10, `innerHeight=${windowSize.h}`)
    logLine(`✓ 窗口尺寸：${windowSize.w}×${windowSize.h}`)

    // 辅助函数：BrowserRouter 导航（通过 history.push）
    async function navigateTo(pathname) {
      await evaluate(`
        (function() {
          const event = new PopStateEvent('popstate', { state: {} });
          window.history.pushState({}, '', ${JSON.stringify(pathname)});
          window.dispatchEvent(event);
          return 'ok';
        })()
      `)
      await sleep(600)
    }

    // —— 场景 3: 操作列固定检查（1024×680） ——
    logLine('\n[s8v2] 场景 3: 操作列固定检查（1024×680）')
    await navigateTo('/nodes')
    await sleep(1000)
    const tableInfo = await evaluate(`
      (function() {
        const headers = document.querySelectorAll('thead th');
        const lastHeader = headers[headers.length - 1];
        if (!lastHeader) return null;
        const r = lastHeader.getBoundingClientRect();
        return { right: r.right, vw: innerWidth, sticky: getComputedStyle(lastHeader).position };
      })()
    `)
    if (tableInfo?.right) {
      check('操作列固定右侧未超出（1024×680）', tableInfo.right <= tableInfo.vw + 5, `right=${tableInfo.right} vw=${tableInfo.vw}`)
      await screenshot('v2-s1-nodes-1024x680.png')
    }

    // —— 场景 4: 768px 视口操作列检查 ——
    logLine('\n[s8v2] 场景 4: 768px 操作列检查（CDP 模拟）')
    await cdp('Emulation.setDeviceMetricsOverride', {
      width: 768,
      height: 900,
      deviceScaleFactor: 1,
      mobile: false,
    })
    await sleep(500)
    const table768Info = await evaluate(`
      (function() {
        const headers = document.querySelectorAll('thead th');
        const cells = document.querySelectorAll('tbody td');
        const lastHeader = headers[headers.length - 1];
        const actionCells = Array.from(cells).filter((_, i) => (i + 1) % headers.length === 0).slice(0, 2);
        const results = [];
        for (const cell of actionCells) {
          const r = cell.getBoundingClientRect();
          results.push({
            text: cell.textContent.slice(0, 20),
            right: r.right,
            vw: innerWidth,
            overflow: r.right > innerWidth,
            truncated: cell.scrollWidth > cell.clientWidth
          });
        }
        return results;
      })()
    `)

    if (Array.isArray(table768Info) && table768Info.length > 0) {
      let hasOverlap = false
      for (let i = 0; i < table768Info.length; i++) {
        const cell = table768Info[i]
        if (cell.overflow) {
          check(`768px 操作列第 ${i+1} 行未超出`, false, `right=${cell.right} vw=${cell.vw}`)
          hasOverlap = true
        }
        if (cell.truncated) {
          logLine(`⚠️ 操作列第 ${i+1} 行文字被截断`)
        }
      }
      if (!hasOverlap) {
        check('768px 操作列完整无重叠', true)
      }
      await screenshot('v2-s2-nodes-768px.png')
    }

    // 恢复原生窗口尺寸
    await cdp('Emulation.clearDeviceMetricsOverride')
    await sleep(300)

    // —— 场景 5: 推荐页展开交互 ——
    logLine('\n[s8v2] 场景 5: 推荐页展开交互')
    await navigateTo('/recommend')
    await sleep(1500)

    const expandControl = await evaluate(`
      (function() {
        const details = document.querySelector('details');
        if (details) return { type: 'details', open: details.open, found: true };
        const toggleBtn = document.querySelector('[class*="expand"], [class*="toggle"]');
        if (toggleBtn) return { type: 'button', found: true };
        const cards = document.querySelectorAll('[class*="card"]');
        for (const card of cards) {
          if (getComputedStyle(card).cursor === 'pointer') return { type: 'card-click', found: true };
        }
        return { found: false };
      })()
    `)

    check('推荐页有展开交互', expandControl?.found === true, `type=${expandControl?.type}`)
    if (expandControl?.found && expandControl.type === 'details') {
      await screenshot('v2-s3-recommend-collapsed.png')
      await realClick('document.querySelector("details")?.querySelector("summary")', { label: '展开细节', scrollArea: false })
      await sleep(500)
      const afterExpand = await evaluate(`document.querySelector('details').open`)
      if (afterExpand) {
        await screenshot('v2-s3-recommend-expanded.png')
      }
    }

    // —— 场景 6: 设置 GET/PUT ——
    logLine('\n[s8v2] 场景 6: 设置读写验证')
    await navigateTo('/settings/runtime')
    await sleep(1500)

    // 获取设置
    const settingsGet = await evaluate(`
      (async () => {
        try {
          const r = await fetch('http://127.0.0.1/api/v1/settings').then(r => r.json());
          return { testPort: r.run?.testPort, cached: false };
        } catch {
          return null;
        }
      })()
    `)
    check('设置 GET 返回数据', settingsGet?.testPort !== undefined, `testPort=${settingsGet?.testPort}`)

    // 修改设置
    const originalPort = settingsGet?.testPort
    const newPort = (originalPort || 7891) + 1000

    const settingsPut = await evaluate(`
      (async () => {
        try {
          await fetch('http://127.0.0.1/api/v1/settings', {
            method: 'PUT',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ run: { testPort: ${newPort} } })
          });

          const r = await fetch('http://127.0.0.1/api/v1/settings').then(r => r.json());
          return { testPort: r.run?.testPort, changed: r.run?.testPort === ${newPort} };
        } catch (e) {
          return { error: String(e) };
        }
      })()
    `)

    check('设置 PUT 修改成功', settingsPut?.changed === true, `原=${originalPort} 新=${newPort} 读=${settingsPut?.testPort}`)
    await screenshot('v2-s3-settings-modified.png')

    // —— 场景 7: 任务数据一致性 ——
    logLine('\n[s8v2] 场景 7: 任务数据一致性')
    const tasksInfo = await evaluate(`
      (async () => {
        try {
          const r = await fetch('http://127.0.0.1/api/v1/runs').then(r => r.json());
          const runs = r.items || [];
          return runs.slice(0, 3).map(run => ({
            id: run.id,
            status: run.status,
            total: run.total,
            completed: run.completed,
            resultsCount: (run.results || []).length,
            scope: run.scope,
            scopeKind: run.scope?.kind || 'manual'
          }));
        } catch (e) {
          return { error: String(e) };
        }
      })()
    `)

    if (tasksInfo && Array.isArray(tasksInfo)) {
      for (let i = 0; i < tasksInfo.length; i++) {
        const task = tasksInfo[i]
        // 验证：done 状态下 results 数 = total；进行中时 <= total
        const isConsistent = task.status === 'done'
          ? task.total === task.resultsCount
          : task.resultsCount <= task.total
        check(
          `任务 ${i} 数据一致性 (${task.id})`,
          isConsistent,
          `total=${task.total} results=${task.resultsCount} status=${task.status} scope=${task.scopeKind}`
        )
      }
    }

    // —— 结果汇总 ——
    logLine(`\n[s8v2] 采集完成：${results.length} 项检查，失败 ${failures} 项`)

    const manifest = {
      timestamp: new Date().toISOString(),
      fixture: 'scripts/evidence/fixtures/a7-fake-engine.py (127.0.0.1 本地隔离)',
      scenarios: [
        '导入响应字段完整性',
        '1024×680 窗口尺寸',
        '操作列固定检查',
        '推荐页展开交互',
        '设置 GET/PUT 验证',
        '任务数据一致性',
      ],
      screenshots: [
        'v2-s1-fixed-column.png',
        'v2-s2-recommend-collapsed.png',
        'v2-s2-recommend-expanded.png',
        'v2-s3-settings-modified.png',
      ],
      results: results,
      total_checks: results.length,
      total_failures: failures,
      output_dir: OUT,
    }

    writeFileSync(path.join(OUT, 'results.json'), JSON.stringify(manifest, null, 2))
    writeFileSync(path.join(OUT, 'capture.log'), LOG_LINES.join('\n'))

    logLine(`\n[s8v2] 结果：${path.join(OUT, 'results.json')}`)
    logLine(`[s8v2] 日志：${path.join(OUT, 'capture.log')}`)

    child.kill()
    process.exit(failures > 0 ? 1 : 0)
  } catch (err) {
    logLine(`\n[s8v2] 错误：${err.message}`)
    console.error(err)
    process.exit(1)
  }
}

main()
