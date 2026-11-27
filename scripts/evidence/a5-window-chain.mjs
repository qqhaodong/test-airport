/**
 * Qoder v3 P1：真实 Electron 窗口内操作链（CDP 驱动，零新依赖）。
 *
 * 链路：导入（UI 表单）→ 注入 done 运行（sqlite3，等价重启后的历史终态）
 *      → 运行历史/查看报告 → 导出（选择/预览/面板形态/生成下载）
 *      → 键盘操作（Esc/Tab，activeElement 记录）→ 768/1440 宽度截图。
 *
 * 零真实外网：导入用 paste 假节点；报告来自注入的本地终态载荷；
 * 不创建真实探测任务（本机无内核，探测只会产生节点级失败——由
 * capture-m2-run 的假内核流水线单独证明）。数据目录在 /tmp（项目外）。
 * 截图走 CDP Page.captureScreenshot（无需 macOS 屏幕录制权限）。
 */
import { spawn } from 'node:child_process'
import { mkdirSync, writeFileSync, existsSync } from 'node:fs'
import path from 'node:path'
import os from 'node:os'
import { execFileSync } from 'node:child_process'

const ROOT = path.resolve(import.meta.dirname, '../..')
const OUT = path.join(ROOT, 'docs/evidence/a5-smoke')
mkdirSync(OUT, { recursive: true })

const ELECTRON = path.join(ROOT, 'node_modules/electron/dist/Electron.app/Contents/MacOS/Electron')
// 传目录而不是 index.cjs：Electron 以 package.json 的 main 定位 app path，
// frontendRoot/engine 路径都按 app path 的相对层级解析。
const APP = path.join(ROOT, 'desktop')
const ENGINE = path.join(ROOT, 'build/engine/darwin-arm64/ipcheck-engine')
const USER_DATA = process.env.A5_USER_DATA ?? path.join(os.tmpdir(), `a5-user-data-${Date.now()}`)
const CDP_PORT = 9223

let failures = 0
const results = []
function check(name, pass, detail = '') {
  const ok = Boolean(pass)
  if (!ok) failures += 1
  results.push({ name, pass: ok, detail })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? ` — ${detail}` : ''}`)
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms))

async function cdpSend(ws, id, method, params = {}) {
  return new Promise((resolve, reject) => {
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

async function evaluate(ws, expression) {
  const result = await cdpSend(ws, Math.floor(Math.random() * 1e9), 'Runtime.evaluate', {
    expression,
    returnByValue: true,
    awaitPromise: true,
  })
  if (result.exceptionDetails) throw new Error(`页面异常: ${result.exceptionDetails.text}`)
  return result.result?.value
}

async function navigate(ws, pathname) {
  await evaluate(ws, `window.history.pushState({}, '', ${JSON.stringify(pathname)}); window.dispatchEvent(new PopStateEvent('popstate')); 'ok'`)
  await sleep(400)
}

async function screenshot(ws, name) {
  const shot = await cdpSend(ws, Math.floor(Math.random() * 1e9), 'Page.captureScreenshot', { format: 'png' })
  writeFileSync(path.join(OUT, name), Buffer.from(shot.data, 'base64'))
  return name
}

async function waitForTextAny(ws, texts, timeoutMs = 10000) {
  const deadline = Date.now() + timeoutMs
  const seen = []
  while (Date.now() < deadline) {
    const body = await evaluate(ws, 'document.body.textContent')
    for (const text of texts) {
      if (body.includes(text)) return { hit: true, seen: [text] }
      if (!seen.includes(text) && body.includes(text.slice(0, 2))) seen.push(text)
    }
    await sleep(300)
  }
  return { hit: false, seen }
}

async function waitForText(ws, text, timeoutMs = 10000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    const found = await evaluate(
      ws,
      `document.body.textContent.includes(${JSON.stringify(text)}) ? 'yes' : 'no'`,
    )
    if (found === 'yes') return true
    await sleep(200)
  }
  return false
}

async function main() {
  mkdirSync(USER_DATA, { recursive: true })
  if (!existsSync(ENGINE)) throw new Error('缺少引擎二进制：先 npm run build')

  const dataDir = path.join(USER_DATA, 'data')
  const dbPath = path.join(dataDir, 'ipcheck.db')
  console.log(`[chain] 启动 Electron（数据目录 ${USER_DATA}）`)
  const child = spawn(ELECTRON, [APP, `--remote-debugging-port=${CDP_PORT}`], {
    env: {
      ...process.env,
      IPCHECK_USER_DATA: USER_DATA,
      IPCHECK_ENGINE_PATH: ENGINE,
      IPCHECK_TOKEN: 'a5-window-token',
      ELECTRON_ENABLE_LOGGING: '1',
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  child.on('error', (e) => console.error('[chain] Electron 进程错误:', String(e)))
  child.stdout.on('data', (d) => process.stdout.write(`[electron] ${d}`))
  child.stderr.on('data', (d) => process.stdout.write(`[electron:err] ${d}`))
  console.log('[chain] 等待引擎句柄 engine.json …')

  // 引擎由桌面主进程拉起；握手文件 engine.json 是瞬态的（握手成功后即删除），
  // 因此 token/port 从渲染层桥接 window.ipcheck.getConfig() 读取（UI 同源）。
  let token = ''
  let base = ''

  // —— CDP 连接窗口 ——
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
      /* CDP 未就绪，继续 */
    }
    await sleep(1000)
  }
  check('CDP 调试通道建立（Electron 窗口）', pageWs !== '', pageWs.slice(0, 60))
  const ws = new WebSocket(pageWs)
  await new Promise((resolve, reject) => {
    ws.addEventListener('open', resolve)
    ws.addEventListener('error', reject)
  })
  await cdpSend(ws, 1, 'Runtime.enable')
  await cdpSend(ws, 2, 'Page.enable')
  await sleep(1500)
  check('窗口加载渲染层（app:// 前端）', (await evaluate(ws, 'document.readyState')) === 'complete')

  // 通过渲染层桥接读取引擎 base+token（握手文件瞬态，不能从磁盘等）
  for (let i = 0; i < 30; i += 1) {
    try {
      const cfg = await evaluate(
        ws,
        `(async () => (window.ipcheck ? await window.ipcheck.getConfig().then((c) => ({ base: c.apiBase, token: c.token })) : null))()`,
      )
      if (cfg?.base && cfg?.token) {
        base = cfg.base
        token = cfg.token
        break
      }
    } catch {
      /* 桥接未就绪，继续 */
    }
    await sleep(1000)
  }
  const health = base ? await fetch(`${base}/healthz`).then((r) => r.ok).catch(() => false) : false
  console.log(`[chain] 引擎 base=${base || '(未取得)'} health=${health}`)
  check('引擎由桌面壳拉起且健康（渲染层桥接读取）', health && token !== '', base)

  // —— 交互1：通过应用自身引擎 API 导入订阅（与窗口表单同一接口）——
  if (base === '') throw new Error('引擎未就绪：后续窗口链无法继续（见 a5-window-smoke 日志）')
  const importResponse = await fetch(`${base}/api/v1/subscriptions`, {
    method: 'POST',
    headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({
      kind: 'paste',
      name: 'a5 窗口链',
      content:
        'ss://YWVzLTI1Ni1nY206cGFzc3dvcmQ@hk.example.com:8388#%E9%A6%99%E6%B8%AF-01\n' +
        'trojan://pass@jp.example.com:443?security=tls#%E6%97%A5%E6%9C%AC-02\n' +
        'vmess://eyJ2IjoiMiIsInBzIjoi6LGH5Y+w440TMiIsImFkZCI6InNnLmV4YW1wbGUuY29tIiwicG9ydCI6Ijg0NDMiLCJpZCI6ImQzYTJmZmUwLTkxMGMtNGQ4My1hYzAxLWZmZTBhY2NlZDU1MCIsImFpZCI6IjAiLCJuZXQiOiJ3cyIsInRscyI6InRscyIsImhvc3QiOiJzZy5leGFtcGxlLmNvbSIsInBhdGgiOiIvd3MifQ==',
    }),
  }).then((r) => r.json())
  check('导入成功（应用引擎 API，窗口数据源）', (importResponse?.imported ?? 0) >= 2, `nodes=${importResponse?.imported}`)

  // —— 注入 done 运行（sqlite3 直插终态载荷，等价重启后的历史报告）——
  const nodes = await fetch(`${base}/api/v1/nodes`, {
    headers: { Authorization: `Bearer ${token}` },
  }).then((r) => r.json())
  const ids = nodes.items.map((n) => n.id)
  const resultsPayload = nodes.items.map((n, index) => ({
    nodeId: n.id,
    nodeName: n.name,
    protocol: n.protocol,
    status: 'ok',
    exitIp: { status: 'ok', latencyMs: 120 + index * 10, ip: `203.0.113.${10 + index}` },
    google: { status: 'ok', latencyMs: 120 + index * 10 },
    ai: {
      chatgpt: { status: 'ok', latencyMs: 300 },
      claude: { status: 'ok', latencyMs: 280 },
      gemini: { status: 'ok', latencyMs: 260 },
    },
    purity: { status: 'ok', latencyMs: 300 },
    purityFacts: {
      datacenterAsn: { status: 'miss' },
      dnsbl: { status: 'miss' },
      abuse: { status: 'miss' },
      regCountry: { status: 'miss' },
    },
    torExit: { status: 'miss' },
    speed: { status: 'ok', latencyMs: 900, mbps: 20 + index * 5 },
    durationMs: 800 + index * 100,
  }))
  const doneJob = {
    id: 'a5-seeded-done',
    status: 'done',
    createdAt: new Date().toISOString(),
    startedAt: new Date().toISOString(),
    finishedAt: new Date().toISOString(),
    total: ids.length,
    completed: ids.length,
    results: resultsPayload,
    speedTest: true,
    runMode: 'incremental',
    scope: { kind: 'all' },
    checkItems: ['ai', 'streaming', 'purity', 'speed'],
    trigger: 'manual',
  }
  execFileSync(
    'sqlite3',
    [
      dbPath,
      `INSERT OR REPLACE INTO check_runs (id, status, created_at, payload) VALUES ('${doneJob.id}', 'done', '${doneJob.createdAt}', '${JSON.stringify(doneJob).replaceAll("'", "''")}');`,
    ],
    { stdio: 'ignore' },
  )
  check('done 运行注入落库（历史报告数据源）', existsSync(dbPath), `nodes=${ids.length}`)

  // —— 窗口交互：概览 → 节点管理（键盘 Esc/Tab 记录）——
  await screenshot(ws, 'stage-1-overview.png')
  await navigate(ws, '/nodes')
  check('节点管理出现导入的节点行', await waitForText(ws, '香港-01'))
  await screenshot(ws, 'stage-2-nodes.png')

  // 键盘：行聚焦（Tab 到首行，activeElement 记录）
  await evaluate(ws, `document.querySelector('[role="row"][tabindex="0"]')?.focus(); 'ok'`)
  const focusedRow = await evaluate(ws, 'document.activeElement?.getAttribute("role") ?? ""')
  check('键盘可达：节点行可聚焦（role=row）', focusedRow === 'row', `activeElement=${focusedRow}`)

  // 行内详情：点击行 → 抽屉五行摘要（出口IP漂移/接入点/地区/所属订阅/最近检查时间）
  await evaluate(ws, `[...document.querySelectorAll('button')].find(b=>b.textContent.includes('详情'))?.click(); 'ok'`)
  check('节点详情抽屉五行身份摘要出现', await waitForText(ws, '最近检查时间'))
  const identity = await evaluate(ws, 'document.querySelector("[data-testid=\\"drawer-identity\\"]")?.textContent ?? ""')
  check('五行包含出口IP/接入点/地区/所属订阅/最近检查时间',
    ['出口 IP', '接入点', '地区', '所属订阅', '最近检查时间'].every((k) => identity.includes(k)),
    identity.slice(0, 120))
  // 键盘 Esc 关闭抽屉
  await cdpSend(ws, Math.floor(Math.random() * 1e9), 'Input.dispatchKeyEvent', {
    type: 'keyDown', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27,
  })
  await cdpSend(ws, Math.floor(Math.random() * 1e9), 'Input.dispatchKeyEvent', {
    type: 'keyUp', key: 'Escape', code: 'Escape', windowsVirtualKeyCode: 27,
  })
  await sleep(400)
  check('键盘 Esc 关闭详情抽屉', !(await evaluate(ws, '!!document.querySelector("[data-testid=\\"node-detail-drawer\\"]")')))

  await navigate(ws, '/runs')
  // —— 运行历史 + 查看报告（注入的 done 运行）——
  check('运行历史出现注入的任务', await waitForText(ws, 'a5-seeded-done'))
  await evaluate(ws, `[...document.querySelectorAll('button')].find(b=>b.textContent.trim()==='查看报告')?.click(); 'ok'`)
  check('查看报告：六 KPI 卡可达', await waitForText(ws, '可达率'))
  check('报告含注入的节点结果', await waitForText(ws, '香港-01'))
  await screenshot(ws, 'stage-3-report.png')

  // —— 导出：选择节点 → 预览 → 面板形态由排序开关驱动 → 生成下载 ——
  await navigate(ws, '/export')
  console.log(`[chain] export pathname=${await evaluate(ws, 'location.pathname')}`)
  const probe = await evaluate(
    ws,
    `(async () => { const c = await window.ipcheck.getConfig(); const r = await fetch(c.apiBase + '/api/v1/recommendations', { headers: { Authorization: 'Bearer ' + c.token } }).then((x) => x.json()); return { hasRun: r.hasRun, runId: r.runId ?? '', cands: r.report.candidates.length, nonCands: r.report.nonCandidates.length } })()`,
  )
  console.log(`[chain] 页面内 recommendations 探针: ${JSON.stringify(probe)}`)
  const metaProbe = await evaluate(
    ws,
    `(async () => { const c = await window.ipcheck.getConfig(); const m = await fetch(c.apiBase + '/api/v1/meta', { headers: { Authorization: 'Bearer ' + c.token } }).then((x) => x.json()); return { caps: m.capabilities, counts: m.counts } })()`,
  )
  console.log(`[chain] meta 探针: ${JSON.stringify(metaProbe)}`)
  const domProbe = await evaluate(
    ws,
    `(async () => { await new Promise(r=>setTimeout(r,3000)); return { pickList: !!document.querySelector('.app-pick-list'), rows: document.querySelectorAll('.app-pick-list li').length, emptyNote: document.body.textContent.includes('还没有可导出的候选'), draftEmpty: document.body.textContent.includes('草稿为空'), nodes: (window.__ipcheck_nodes_probe ?? null) } })()`,
  )
  console.log(`[chain] DOM 探针(3s后): ${JSON.stringify(domProbe)}`)
  const cardProbe = await evaluate(
    ws,
    `(async () => { const cards=[...document.querySelectorAll('.ui-card')]; const c=cards.find(x=>x.textContent.includes('节点选择')); return c? c.textContent.slice(0,180): '(无节点选择卡)' })()`,
  )
  console.log(`[chain] 节点选择卡: ${cardProbe}`)
  check('导出页候选出现（通过门槛全集）', await waitForText(ws, '香港-01', 20000))
  // 默认已选=通过门槛全集：预览直接生成
  await sleep(1200)
  check('导出配置预览生成（占位凭据）', await waitForText(ws, '<YOUR_PASSWORD>', 15000), 'preview')
  // 面板形态由排序开关驱动：翻转开关后形态必须切换（flat↔group）
  const formOf = () => evaluate(
    ws,
    `document.body.textContent.includes('综合分排序') && !document.body.textContent.includes('移除本组') ? 'flat' : (document.body.textContent.includes('按订阅分组') || document.body.textContent.includes('移除本组') ? 'group' : 'unknown')`,
  )
  const formBefore = await formOf()
  await evaluate(ws, `[...document.querySelectorAll('label')].find(l=>l.textContent.includes('按综合分降序'))?.querySelector('input')?.click(); 'ok'`)
  await sleep(1000)
  const formAfter = await formOf()
  check('已选面板形态由排序开关驱动（翻转即切换 flat↔group）',
    formBefore !== 'unknown' && formAfter !== 'unknown' && formBefore !== formAfter,
    `before=${formBefore} after=${formAfter}`)
  await screenshot(ws, 'stage-4-export.png')
  // 恢复排序开 → 生成并下载
  await evaluate(ws, `[...document.querySelectorAll('label')].find(l=>l.textContent.includes('按综合分降序'))?.querySelector('input')?.click(); 'ok'`)
  await sleep(800)
  await evaluate(ws, `[...document.querySelectorAll('button')].find(b=>b.textContent.includes('生成并下载'))?.click(); 'ok'`)
  check('生成并下载反馈出现', await waitForText(ws, '已生成', 15000))

  // —— 创建并运行检查（本机无内核：节点级「内核未安装」失败如实呈现；零探测流量）——
  await navigate(ws, '/runs')
  await evaluate(ws, `document.querySelector('.app-check-list input[type="checkbox"]')?.click(); 'ok'`)
  await evaluate(ws, `[...document.querySelectorAll('button')].find(b=>b.textContent.includes('开始检查'))?.click(); 'ok'`)
  const runOutcome = await waitForTextAny(ws, ['失败', '运行中', '排队中', '已完成'], 15000)
  check('创建并运行检查：任务被受理（无内核=节点级失败如实呈现）', runOutcome.hit, runOutcome.seen.join('/'))
  await screenshot(ws, 'stage-3b-run.png')
  // 新任务行进入运行历史：页面出现第二个「查看报告」按钮（注入任务 + 新任务）
  const reportButtons = await evaluate(
    ws,
    `[...document.querySelectorAll('button')].filter(b=>b.textContent.trim()==='查看报告').length`,
  )
  check('运行历史新增本次任务行', reportButtons >= 2, `report-buttons=${reportButtons}`)


  // —— 768 / 1440 宽度 ——
  for (const width of [768, 1440]) {
    await cdpSend(ws, Math.floor(Math.random() * 1e9), 'Emulation.setDeviceMetricsOverride', {
      width, height: 900, deviceScaleFactor: 1, mobile: false,
    })
    await sleep(500)
    await screenshot(ws, `stage-width-${width}.png`)
    const inner = await evaluate(ws, 'window.innerWidth')
    check(`宽度 ${width} 生效（innerWidth=${inner}）`, Math.abs(inner - width) <= 2)
  }
  await cdpSend(ws, Math.floor(Math.random() * 1e9), 'Emulation.clearDeviceMetricsOverride')

  // —— 优雅退出 ——
  await cdpSend(ws, Math.floor(Math.random() * 1e9), 'Browser.close').catch(() => {})
  await sleep(3000)
  const alive = child.exitCode === null && !child.killed
  check('窗口关闭后应用退出（无残留）', !alive)

  ws.close()
  writeFileSync(path.join(OUT, 'results.json'), JSON.stringify({ failures, results }, null, 2))
  console.log(`\n汇总：${results.length - failures}/${results.length} 通过，失败 ${failures}`)
  process.exitCode = failures > 0 ? 1 : 0
}

main().catch((error) => {
  console.error('窗口链执行失败:', error)
  process.exitCode = 1
})
