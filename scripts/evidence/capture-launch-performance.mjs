#!/usr/bin/env node
/**
 * 本机 Electron 启动样本。使用当前构建、真实 app:// 页面和仓库回环引擎夹具。
 * node scripts/evidence/capture-launch-performance.mjs --label baseline --baseline
 * node scripts/evidence/capture-launch-performance.mjs --label split --require-route-chunks
 * node scripts/evidence/capture-launch-performance.mjs --label attach-probe --samples 1 --diagnostic-unpaused
 */
import { execFileSync, spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { mkdirSync, mkdtempSync, readFileSync, readdirSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { createServer } from 'node:http'
import os from 'node:os'
import path from 'node:path'
import { setTimeout as sleep } from 'node:timers/promises'
import { parseArgs } from 'node:util'
import { gzipSync } from 'node:zlib'
import { waitForProcessExit } from '../lib/process-management.mjs'

const root = path.resolve(import.meta.dirname, '../..')
const desktop = path.join(root, 'desktop')
const dist = path.join(root, 'frontend/dist')
const runtime = path.join(desktop, 'node_modules/electron')
const executable = path.join(runtime, 'dist/Electron.app/Contents/MacOS/Electron')
const fixture = path.join(root, 'scripts/evidence/fixtures/a7-fake-engine.py')
const firstRunTitle = '开始前导入节点'
const launchScenes = ['first-run', 'completed-cold', 'completed-warm']
const routes = [
  ['/nodes', '/nodes', '节点管理'],
  ['/runs', '/runs', '检查任务'],
  ['/trends', '/trends', '趋势分析'],
  ['/recommend', '/recommend', '节点推荐'],
  ['/export', '/export', '配置导出'],
  ['/settings', '/settings/subscriptions', '设置'],
]
const baselineFiles = {
  'index.html': '7763a7b13544daa2ef859a208a7eba4e74dd9efa3efa7d28a31eacede7a1be14',
  'assets/index-BuaEEd6R.js': '8e7df16dc9c570e874536d70b4c1b7d8ed2f9236ac9751120aef16ccd6f5d552',
  'assets/index-HGaTXNMA.css': 'd2361294273b9133028ffc45c76b6065face8a1120c8044a03095e6f3852fc05',
}
const { values } = parseArgs({ options: {
  samples: { type: 'string', default: '5' },
  label: { type: 'string', default: 'local' },
  baseline: { type: 'boolean' },
  'require-route-chunks': { type: 'boolean' },
  'diagnostic-unpaused': { type: 'boolean' },
} })
const count = Number(values.samples)
const probeUnpaused = values['diagnostic-unpaused'] === true
if (!Number.isSafeInteger(count) || count < 1 || count > 30 || !/^[a-z0-9-]+$/.test(values.label)) {
  throw new Error('--samples 必须是 1–30 的整数，--label 只允许小写字母、数字和连字符')
}
if (process.platform !== 'darwin') throw new Error('当前验收实现仅支持安装了仓库 Electron 的 macOS')
if (probeUnpaused && (values.baseline || values['require-route-chunks'])) {
  throw new Error('无暂停诊断仅采集首检，不能与基线或路由分块验收合用')
}

function inspectFile(file, compress = false) {
  const data = readFileSync(file)
  return {
    sha256: createHash('sha256').update(data).digest('hex'), bytes: data.length,
    ...(compress ? { gzipBytes: gzipSync(data).length } : {}),
  }
}

function inspectBuild() {
  const files = Object.create(null)
  for (const file of readdirSync(dist, { recursive: true, withFileTypes: true })) {
    if (!file.isFile()) continue
    const absolute = path.join(file.parentPath, file.name)
    files[path.relative(dist, absolute)] = inspectFile(absolute, /\.(m?js|css)$/.test(file.name))
  }
  const identity = {
    frontend: Object.fromEntries(Object.entries(files).sort(([left], [right]) => left.localeCompare(right, 'en'))),
    main: inspectFile(path.join(desktop, 'dist/main/index.cjs')),
    preload: inspectFile(path.join(desktop, 'dist/preload/index.cjs')),
  }
  return { ...identity, sha256: createHash('sha256').update(JSON.stringify(identity)).digest('hex') }
}

// Chromium 调试消息通过本轮子进程专属的继承管道，以 NUL 分隔。
function openCdp(child, signal, onEvent) {
  const [, , , input, output] = child.stdio
  let id = 0
  let buffered = ''
  let closed = false
  const pending = new Map()
  const close = () => {
    if (closed) return
    closed = true
    signal.removeEventListener('abort', close)
    input.destroy()
    output.destroy()
    for (const request of pending.values()) {
      clearTimeout(request.timer)
      request.reject(signal.reason ?? new Error('Electron CDP 管道已关闭'))
    }
    pending.clear()
  }
  signal.addEventListener('abort', close, { once: true })
  output.setEncoding('utf8').on('data', (data) => {
    buffered += data
    let boundary
    while ((boundary = buffered.indexOf('\0')) >= 0) {
      const raw = buffered.slice(0, boundary)
      buffered = buffered.slice(boundary + 1)
      if (!raw) continue
      const message = JSON.parse(raw)
      if (message.id == null) {
        if (message.method) onEvent(message)
        continue
      }
      const request = pending.get(message.id)
      if (!request) continue
      pending.delete(message.id)
      clearTimeout(request.timer)
      if (message.error) request.reject(new Error(`CDP ${request.method}: ${message.error.message}`))
      else request.resolve(message.result)
    }
  })
  output.on('close', close).on('error', close)
  input.on('error', close)
  if (signal.aborted) close()
  const send = async (method, params = {}, sessionId) => {
    signal.throwIfAborted()
    if (closed) throw new Error('Electron CDP 管道已关闭')
    return new Promise((resolve, reject) => {
      const commandId = ++id
      const timer = setTimeout(() => {
        pending.delete(commandId)
        reject(new Error(`CDP ${method} 超时`))
      }, 4_000)
      pending.set(commandId, { resolve, reject, timer, method })
      input.write(`${JSON.stringify({ id: commandId, method, params, sessionId })}\0`)
    })
  }
  return { send, close }
}

// 在同一 renderer 时钟记录首次状态变化。文档可见性是窗口显示的 renderer 代理指标。
function observePage(scene, expectedTitle, allowLateObserver) {
  const { document, location, localStorage, MutationObserver } = globalThis
  if (location.protocol !== 'app:' || location.host !== 'ipcheck' || globalThis.__ipcheckLaunchPerformance) return
  const beforeApp = document.readyState === 'loading' && !document.getElementById('main-content')
  const guideStateBefore = localStorage.getItem('ipcheck.guide.state')
  if (scene === 'completed-cold' && beforeApp) localStorage.setItem('ipcheck.guide.state', 'completed')
  const marks = {}
  const observation = {
    marks, beforeApp, guideStateBefore, guideStateAtStart: localStorage.getItem('ipcheck.guide.state'),
  }
  globalThis.__ipcheckLaunchPerformance = observation
  if (!beforeApp && !allowLateObserver) return observation
  const round = n => Math.round(n * 100) / 100
  const mark = (name) => { marks[name] ??= round(performance.now()) }
  function observe() {
    const main = document.querySelector('#main-content')
    const overview = location.pathname === '/overview' && main?.querySelector('h1')?.textContent?.trim() === '概览'
    const guide = document.querySelector('[data-testid="first-run-guide"]')
    const fixtureReady = document.querySelector('.app-engine-card[data-status="ready"], [data-testid="first-run-guide"][data-engine-status="ready"]') != null
    if (main) mark('shellMs')
    if (fixtureReady) mark('fixtureReadyMs')
    if (document.visibilityState === 'visible') mark('visibleMs')
    if (overview) mark('overviewHeadingMs')
    if (overview && !main.closest('[inert]') && fixtureReady) mark('overviewAvailableMs')
    if (guide?.querySelector('[data-testid="guide-import"]') && guide.textContent.includes(expectedTitle)) {
      mark('firstRunShownMs')
      if (fixtureReady && guide.querySelector('[data-testid="guide-existing-nodes"]')) mark('firstRunAvailableMs')
    }
  }
  new MutationObserver(observe).observe(document, { subtree: true, childList: true, attributes: true, characterData: true })
  document.addEventListener('visibilitychange', observe)
  observe()
  return observation
}

function writeStartupObserver(directory) {
  const mainHook = path.join(directory, 'startup-observer-main.cjs')
  writeFileSync(mainHook, `process.nextTick(() => {
    const { app } = require('electron')
    app.once('browser-window-created', (_event, window) => {
      window.webContents.session.registerPreloadScript({
        type: 'frame',
        matches: ['app://ipcheck/*'],
        filePath: process.env.IPCHECK_PERF_PRELOAD,
      })
    })
  })\n`, { mode: 0o600 })
  const preloads = {}
  for (const scene of launchScenes) {
    const preload = path.join(directory, `startup-observer-${scene}.cjs`)
    writeFileSync(preload, `if (process.isMainFrame) {
      const observation = (${observePage.toString()})(${JSON.stringify(scene)}, ${JSON.stringify(firstRunTitle)}, false)
      if (observation) {
        const { contextBridge } = require('electron')
        contextBridge.exposeInMainWorld('__ipcheckLaunchObservation', () => ({
          ...observation,
          sandboxed: process.sandboxed === true,
        }))
      }
    }\n`, { mode: 0o600 })
    preloads[scene] = preload
  }
  return { mainHook, preloads }
}

const rendererSnapshot = `(() => {
  const nav = performance.getEntriesByType('navigation')[0];
  const assets = performance.getEntriesByType('resource').filter(({name}) => /\\.(m?js|css)(?:[?#]|$)/i.test(name));
  const observation = typeof window.__ipcheckLaunchObservation === 'function'
    ? window.__ipcheckLaunchObservation() : window.__ipcheckLaunchPerformance;
  return { observation, isAppDocument: location.protocol === 'app:' && location.host === 'ipcheck',
    timeOrigin: performance.timeOrigin,
    domContentLoadedMs: nav?.domContentLoadedEventEnd ?? null,
    loadEventMs: nav?.loadEventEnd ?? null,
    firstContentfulPaintMs: performance.getEntriesByName('first-contentful-paint')[0]?.startTime ?? null,
    assets: assets.map(({ name, initiatorType, startTime, responseEnd }) => ({ name, initiatorType, startTime, responseEnd })),
    viewport: [innerWidth, innerHeight, devicePixelRatio] };
})()`

function processTree(rootPid) {
  const rows = execFileSync('/bin/ps', ['-axo', 'pid=,ppid=,rss='], { encoding: 'utf8', timeout: 2_000 })
    .trim().split('\n').map(row => row.trim().split(/\s+/).map(Number))
  const pids = new Set([rootPid])
  let previous
  do {
    previous = pids.size
    for (const [pid, parent] of rows) if (pids.has(parent)) pids.add(pid)
  } while (previous !== pids.size)
  const ownRows = rows.filter(([pid]) => pids.has(pid))
  return { rssKiB: ownRows.reduce((sum, [, , rss]) => sum + rss, 0), processCount: ownRows.length }
}

function groupMembers(groupIds) {
  const rows = execFileSync('/bin/ps', ['-axo', 'pid=,pgid=,stat='], { encoding: 'utf8', timeout: 2_000 })
    .trim().split('\n').map(row => row.trim().split(/\s+/))
  return rows.filter(([, pgid, status]) => groupIds.includes(Number(pgid)) && !status.startsWith('Z'))
    .map(([pid]) => Number(pid))
}

function sendSignal(pid, signal) {
  try {
    process.kill(pid, signal)
  } catch (error) {
    if (error.code !== 'ESRCH') throw error
  }
}

function fixturePid(file, wrapper) {
  try {
    const pid = Number(readFileSync(file, 'utf8'))
    if (!Number.isSafeInteger(pid) || pid <= 1) return null
    const command = execFileSync('/bin/ps', ['-ww', '-p', String(pid), '-o', 'command='], { encoding: 'utf8', timeout: 1_000, stdio: ['ignore', 'pipe', 'ignore'] })
    return command.includes(fixture) || command.includes(wrapper) ? pid : null
  } catch { return null }
}

async function requestApplicationQuit(endpoint) {
  if (!endpoint) return false
  const socket = new WebSocket(endpoint)
  try {
    return await new Promise((resolve) => {
      const timer = setTimeout(() => resolve(false), 2_000)
      const finish = (acknowledged) => {
        clearTimeout(timer)
        resolve(acknowledged)
      }
      socket.addEventListener('open', () => socket.send(JSON.stringify({
        id: 1,
        method: 'Runtime.evaluate',
        params: {
          expression: "(() => { const { app } = require('electron'); setImmediate(() => app.quit()); return true })()",
          includeCommandLineAPI: true,
          returnByValue: true,
        },
      })), { once: true })
      socket.addEventListener('message', ({ data }) => {
        const reply = JSON.parse(data)
        if (reply.id === 1) finish(reply.result?.result?.value === true)
      })
      socket.addEventListener('error', () => finish(false), { once: true })
      socket.addEventListener('close', () => finish(false), { once: true })
    })
  } finally {
    socket.close()
  }
}

async function stopElectron(child, cdp, marker, wrapper, inspectorEndpoint) {
  if (child.pid == null) {
    cdp.close()
    return { normalExit: false, clean: true, code: child.exitCode, signal: child.signalCode }
  }
  let ownFixture = fixturePid(marker, wrapper)
  const survivors = () => {
    // 采样中断时，托管夹具可能还在启动，退出等待期间需继续检查登记文件。
    ownFixture ??= fixturePid(marker, wrapper)
    return groupMembers(ownFixture == null ? [child.pid] : [child.pid, ownFixture])
  }
  async function waitForGroups(timeout) {
    const deadline = performance.now() + timeout
    while (survivors().length && performance.now() < deadline) await sleep(50)
  }
  let appQuitAcknowledged = false
  if (child.exitCode == null && child.signalCode == null) {
    appQuitAcknowledged = await requestApplicationQuit(inspectorEndpoint).catch(() => false)
    if (!appQuitAcknowledged) await cdp.send('Browser.close').catch(() => {})
  }
  cdp.close()
  await waitForProcessExit(child, 3_000)
  await waitForGroups(2_000)
  const beforeForcedCleanup = survivors()
  const forced = beforeForcedCleanup.length > 0
  if (forced) {
    for (const pid of survivors()) sendSignal(pid, 'SIGTERM')
    await waitForGroups(750)
  }
  if (survivors().length) {
    for (const pid of survivors()) sendSignal(pid, 'SIGKILL')
    await waitForGroups(1_500)
  }
  await waitForProcessExit(child, 500)
  return { normalExit: appQuitAcknowledged && !forced && child.exitCode === 0, clean: survivors().length === 0,
    code: child.exitCode, signal: child.signalCode, appQuitAcknowledged, survivorsBeforeForcedCleanup: beforeForcedCleanup.length,
    fixtureRequiredForcedCleanup: ownFixture != null && beforeForcedCleanup.includes(ownFixture) }
}

const round = n => Math.round(n * 100) / 100
const stopped = new AbortController()
process.on('SIGINT', () => stopped.abort(new Error('收到 SIGINT')))
process.on('SIGTERM', () => stopped.abort(new Error('收到 SIGTERM')))

async function captureSample({ profile, scene, number, wrapper, proxyPort, build, inspectRoutes, startupObserver }) {
  const unfinished = scene === 'first-run'
  mkdirSync(profile, { recursive: true, mode: 0o700 })
  const marker = path.join(profile, 'fixture.pid')
  rmSync(marker, { force: true })
  const sample = { scene, number, routes: [] }
  let childOutput = ''
  let inspectorEndpoint
  let spawnFailure
  let errorDuringSetup
  let session
  let setup
  const requests = new Map()
  const finishedAssets = new Map()
  const assetErrors = new Set()
  const start = performance.now()
  const spawnWall = Date.now()
  const child = spawn(executable, [desktop, '--remote-debugging-pipe', '--inspect=127.0.0.1:0', '--disable-background-networking',
    '--disable-component-update', `--proxy-server=http://127.0.0.1:${proxyPort}`,
    '--proxy-bypass-list=127.0.0.1;localhost', '--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE localhost, EXCLUDE 127.0.0.1',
    `--user-data-dir=${profile}`], {
    // Allowlist 环境变量，避免继承开发服务地址、用户目录、代理或 Electron 配置。
    env: {
      PATH: '/usr/bin:/bin:/usr/sbin:/sbin', LANG: 'en_US.UTF-8', HOME: process.env.HOME, TMPDIR: process.env.TMPDIR,
      IPCHECK_USER_DATA: profile, IPCHECK_ENGINE_PATH: wrapper, IPCHECK_FAKE_PORT: '0',
      IPCHECK_PERF_FIXTURE_PID: marker,
      ...(startupObserver ? {
        NODE_OPTIONS: `--require=${JSON.stringify(startupObserver.mainHook)}`,
        IPCHECK_PERF_PRELOAD: startupObserver.preloads[scene],
      } : {}),
    },
    detached: true,
    stdio: ['ignore', 'ignore', 'pipe', 'pipe', 'pipe'],
  })
  child.once('error', error => { spawnFailure = error })
  child.stderr.setEncoding('utf8').on('data', data => {
    childOutput = (childOutput + data).slice(-4_000)
    inspectorEndpoint ??= childOutput.match(/Debugger listening on (ws:\/\/127\.0\.0\.1:[0-9]+\/[a-f0-9-]+)\r?\n/i)?.[1]
  })
  const cdp = openCdp(child, stopped.signal, ({ method, params, sessionId }) => {
    if (method === 'Target.attachedToTarget' && params.targetInfo.type === 'page' && !session) {
      session = params.sessionId
      setup = (async () => {
        if (probeUnpaused) {
          await cdp.send('Page.addScriptToEvaluateOnNewDocument', {
            source: `(${observePage.toString()})(${JSON.stringify(scene)}, ${JSON.stringify(firstRunTitle)}, true)`,
            runImmediately: true,
          }, session)
        }
        await Promise.all([cdp.send('Network.enable', {}, session), cdp.send('Log.enable', {}, session)])
      })().catch(error => { errorDuringSetup = error })
      return
    }
    if (sessionId !== session) return
    if (method === 'Network.requestWillBeSent') {
      requests.set(params.requestId, { name: params.request.url, initiatorType: params.initiator.type })
    }
    const request = requests.get(params?.requestId)
    const url = request?.name
    if (url?.startsWith('app://ipcheck/') && /\.(m?js|css)(?:[?#]|$)/i.test(url)) {
      if (method === 'Network.loadingFinished') finishedAssets.set(url, request)
      if (method === 'Network.loadingFailed' && !params.canceled) assetErrors.add(`资源加载失败 ${new URL(url).pathname}`)
      if (method === 'Network.responseReceived' && params.response.status >= 400) {
        assetErrors.add(`HTTP ${params.response.status} ${new URL(url).pathname}`)
      }
    }
    if (method === 'Log.entryAdded' && /content security policy|failed to fetch dynamically imported module/i.test(params.entry.text)) {
      assetErrors.add('检测到 CSP 或动态模块加载错误')
    }
  })
  const evaluate = async (expression) => {
    const result = await cdp.send('Runtime.evaluate', { expression, returnByValue: true }, session)
    if (result.exceptionDetails) return null
    return result.result?.value
  }
  const waitUntil = async (probe, label, timeout = 12_000) => {
    const deadline = performance.now() + timeout
    while (performance.now() < deadline) {
      stopped.signal.throwIfAborted()
      if (spawnFailure) throw spawnFailure
      if (errorDuringSetup) throw errorDuringSetup
      if (child.exitCode != null || child.signalCode != null) throw new Error(`Electron 在 ${label} 前退出`)
      const result = await probe()
      if (result) return result
      await sleep(25, undefined, { signal: stopped.signal })
    }
    throw new Error(`等待 ${label} 超时`)
  }
  const resources = (snapshot) => {
    const assets = new Map()
    for (const entry of [...finishedAssets.values(), ...snapshot.assets]) {
      const url = new URL(entry.name)
      if (url.protocol !== 'app:' || url.hostname !== 'ipcheck') throw new Error('检测到非 app://ipcheck 的 JS/CSS')
      const file = decodeURIComponent(url.pathname.slice(1))
      if (!build.frontend[file]) throw new Error(`页面资源不属于本次构建 ${file}`)
      assets.set(file, { ...build.frontend[file], initiatedBy: entry.initiatorType })
    }
    return Object.fromEntries(assets)
  }
  const maxRss = { value: 0 }
  function sampleMemory() {
    try { maxRss.value = Math.max(maxRss.value, processTree(child.pid).rssKiB) } catch { /* 子进程可能正在退出 */ }
  }
  const memoryTimer = setInterval(sampleMemory, 125)
  try {
    await cdp.send('Target.setAutoAttach', {
      autoAttach: true, waitForDebuggerOnStart: false, flatten: true,
      filter: [{ type: 'page' }, { exclude: true }],
    })
    sample.browser = (await cdp.send('Browser.getVersion')).product
    await waitUntil(() => session, '本次 Electron 的第一个页面')
    await setup
    if (errorDuringSetup) throw errorDuringSetup
    const readyMark = unfinished ? 'firstRunAvailableMs' : 'overviewAvailableMs'
    const loaded = await waitUntil(async () => {
      try {
        const current = await evaluate(rendererSnapshot)
        if (!current?.isAppDocument || !(current.loadEventMs > 0)) return null
        const observation = current.observation
        if (!probeUnpaused) {
          if (!observation?.beforeApp || observation.sandboxed !== true) {
            throw new Error('应用已加载，但未收到默认沙盒中运行的文档起始观察器')
          }
          const stateBefore = scene === 'completed-warm' ? 'completed' : null
          const stateAtStart = unfinished ? null : 'completed'
          if (observation.guideStateBefore !== stateBefore || observation.guideStateAtStart !== stateAtStart) {
            throw new Error('所用 Chromium 用户目录的首检状态与采样场景不符')
          }
        }
        return observation?.marks[readyMark] != null && observation.marks.visibleMs != null && current
      } catch (error) {
        if (/execution context|navigat/i.test(error.message)) return null
        throw error
      }
    }, unfinished ? '首检对话框可用' : '概览可用')
    const toSpawnMs = t => t == null ? null : round(loaded.timeOrigin - spawnWall + t)
    const { marks, beforeApp, sandboxed, guideStateBefore, guideStateAtStart } = loaded.observation
    sample.msAfterSpawn = Object.fromEntries(Object.entries({
      documentNavigation: 0, domContentLoaded: loaded.domContentLoadedMs, loadEvent: loaded.loadEventMs,
      firstContentfulPaint: loaded.firstContentfulPaintMs,
      ...marks,
    }).map(([name, t]) => [name.replace(/Ms$/, ''), toSpawnMs(t)]))
    sample.usableAfterSpawnMs = toSpawnMs(marks[readyMark])
    sample.observerBeforeApp = beforeApp
    sample.observerSandboxed = sandboxed ?? null
    sample.guideState = { before: guideStateBefore, atStart: guideStateAtStart }
    sample.observedAfterSpawnMs = round(performance.now() - start)
    sample.viewport = loaded.viewport
    sample.initialAssets = resources(loaded)
    sampleMemory()
    sample.rssThroughUsableKiB = maxRss.value
    const processInfo = await cdp.send('SystemInfo.getProcessInfo')
    sample.chromiumCpuSeconds = processInfo.processInfo.map(({ type, cpuTime }) => ({ type, cpuTime }))
    sample.chromiumCpuTotalSeconds = round(sample.chromiumCpuSeconds.reduce((sum, process) => sum + process.cpuTime, 0))
    const seen = new Set(Object.keys(sample.initialAssets))
    if (inspectRoutes) {
      for (const [link, url, heading] of [...routes, routes[0]]) {
        const timing = await evaluate(`(() => {
          const link = document.querySelector('.app-nav a[href=' + CSS.escape(${JSON.stringify(link)}) + ']');
          if (!link) return null;
          const box = link.getBoundingClientRect();
          return { x: box.x + box.width / 2, y: box.y + box.height / 2, start: performance.now() };
        })()`)
        if (!timing) throw new Error(`缺少导航 ${link}`)
        const { x, y } = timing
        await cdp.send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', clickCount: 1 }, session)
        await cdp.send('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', clickCount: 1 }, session)
        const painted = await waitUntil(() => evaluate(`(() => {
          const main = document.querySelector('#main-content');
          return location.pathname === ${JSON.stringify(url)} &&
            document.querySelector('.app-nav a[aria-current="page"]')?.getAttribute('href') === ${JSON.stringify(link)} &&
            main?.querySelector('h1')?.textContent?.trim() === ${JSON.stringify(heading)} && !main.closest('[inert]');
        })()`), url, 6_000)
        const after = await evaluate(rendererSnapshot)
        const next = resources(after)
        const newAssets = Object.fromEntries(Object.entries(next).filter(([file]) => !seen.has(file)))
        const revisit = sample.routes.some(item => item.route === url)
        const javascript = Object.keys(newAssets).filter(file => /\.m?js$/i.test(file))
        sample.routes.push({ route: url, heading, painted, revisit, observedMs: round(await evaluate('performance.now()') - timing.start), newAssets })
        for (const file of Object.keys(next)) seen.add(file)
        if (values['require-route-chunks'] && (revisit ? javascript.length !== 0 : javascript.length === 0)) {
          throw new Error(`路由 ${url} 的 ${revisit ? '重新进入' : '首次进入'} JS 加载不符合预算契约`)
        }
      }
    }
    if (assetErrors.size) throw new Error([...assetErrors].join('，'))
  } catch (error) {
    const sandboxError = childOutput.match(/\b(?:sandbox initialization failed[^\r\n]*|sandbox.*not permitted[^\r\n]*)/i)
    sample.error = (stopped.signal.reason ?? error).message
    if (sandboxError) sample.sandboxDiagnostic = sandboxError[0]
  } finally {
    clearInterval(memoryTimer)
    sample.peakSampledProcessTreeRssKiB = maxRss.value
    try {
      sample.exit = await stopElectron(child, cdp, marker, wrapper, inspectorEndpoint)
      if (!sample.exit.normalExit || !sample.exit.clean) sample.error ??= 'Electron 或夹具未正常退出'
    } catch (error) {
      sample.cleanupError = error.message
      sample.error ??= '不能确认 Electron 或夹具退出'
    }
  }
  return sample
}

function summarize(rows, key) {
  const sorted = rows.map(row => row[key]).filter(Number.isFinite).sort((a, b) => a - b)
  if (!sorted.length) return null
  const rank = fraction => sorted[Math.ceil(sorted.length * fraction) - 1]
  const middle = Math.floor(sorted.length / 2)
  return { n: sorted.length, min: sorted[0], p50: sorted.length % 2 ? sorted[middle] : round((sorted[middle - 1] + sorted[middle]) / 2), p95: rank(0.95), max: sorted.at(-1) }
}

async function main() {
  const out = path.join(root, 'build/launch-performance', `${values.label}-${Date.now()}`)
  mkdirSync(out, { recursive: true, mode: 0o700 })
  const output = path.join(out, 'results.json')
  const report = {
    label: values.label,
    probeUnpaused,
    startedAt: new Date().toISOString(),
    host: { platform: process.platform, osRelease: os.release(), arch: process.arch, cpu: os.cpus()[0]?.model,
      logicalCpus: os.cpus().length, totalMemoryBytes: os.totalmem(), node: process.version },
    runtime: { electron: JSON.parse(readFileSync(path.join(runtime, 'package.json'), 'utf8')).version,
      executable: inspectFile(executable), fixture: inspectFile(fixture).sha256 },
    requestedSamplesPerScene: count,
    limits: [
      '实测生产 app:// 资源和 Electron 主进程，使用桌面 workspace 加载已构建资源与合成回环夹具。',
      '冷启动为新 Chromium 用户目录，操作系统文件缓存未清除。暖启动在进程完整退出后复用已完成用户目录。',
      '已完成用户的冷样本在新文档开始前设置一次本地状态。暖样本读取实际保留的 profile。',
      probeUnpaused
        ? '诊断模式仅观察首检，观察器可能在文档启动后安装。首次命中的 DOM 状态是观测上界，不能用于启动预算验收。'
        : '临时采样 preload 在默认沙盒内、应用渲染前记录首屏事件。私有 CDP 管道读取数据时不暂停 renderer。renderer 可见性是原生显示的代理信号。',
      '首个可用信号绑定首检实际表单或概览标题、背景状态与引擎状态，页面数据彻底加载另有开销。',
      'CDP CPU 为采样时 Chromium 进程累计 CPU 秒。RSS 每 125ms 采样，包含共享页重复计数。',
      '主进程的临时 inspector 仅绑定回环地址，用于触发产品正常退出并立即断开。',
      'JS/CSS 来自 Chromium 网络事件与 renderer Resource Timing。启动阶段若在网络监听开始前请求了资源，资源清单可能不完整。gzip 按构建产物逐文件计算。路由首次访问与重访在一个冷概览样本复测。',
      '此结果适用于本机、当前宿主负载与离线合成夹具。P95 使用最近秩，小样本时可能等于最大值。',
    ],
    samples: [],
  }
  let temporary
  let outboundAttempts = 0
  // 位于本进程内的拒绝代理不建立任何上游连接，Chromium 仍可请求回环夹具。
  const proxy = createServer((_request, response) => {
    outboundAttempts++
    response.writeHead(403).end()
  }).on('connect', (_request, socket) => { outboundAttempts++; socket.destroy() })
  try {
    report.build = inspectBuild()
    const baselineMatches = Object.entries(baselineFiles)
      .every(([file, hash]) => report.build.frontend[file]?.sha256 === hash)
    const frontendJsNames = Object.keys(report.build.frontend).filter(file => /\.m?js$/i.test(file))
    report.matchesOriginalFrontend = baselineMatches && frontendJsNames.length === 1
    if (values.baseline && !report.matchesOriginalFrontend) {
      throw new Error('现有入口与资源哈希已偏离旧构建，无法复测拆包前运行基线')
    }
    await new Promise((resolve, reject) => proxy.once('error', reject).listen(0, '127.0.0.1', resolve))
    temporary = mkdtempSync(path.join(realpathSync(os.tmpdir()), 'ipcheck-launch-'))
    const wrapper = path.join(temporary, 'fixture.sh')
    const quotedFixture = `'${fixture.replaceAll("'", "'\\''")}'`
    writeFileSync(wrapper, `#!/bin/sh\nprintf '%s\\n' "$$" > "$IPCHECK_PERF_FIXTURE_PID"\nexec /usr/bin/python3 ${quotedFixture} "$@"\n`, { mode: 0o700 })
    const startupObserver = probeUnpaused ? null : writeStartupObserver(temporary)
    for (let number = 1; number <= count; number++) {
      for (const scene of probeUnpaused ? ['first-run'] : launchScenes) {
        stopped.signal.throwIfAborted()
        if (inspectBuild().sha256 !== report.build.sha256) throw new Error('采样期间构建已被改写，停止采集')
        const profile = path.join(temporary, `${number}-${scene === 'first-run' ? 'fresh' : 'completed'}`)
        const sample = await captureSample({ scene, number, profile, wrapper, proxyPort: proxy.address().port,
          build: report.build, inspectRoutes: scene === 'completed-cold' && number === 1, startupObserver })
        report.samples.push(sample)
        console.log(`[launch-performance] ${scene} ${number}/${count}: ${sample.error ?? `${sample.usableAfterSpawnMs} ms`}`)
        if (sample.error) throw new Error(`${scene} ${number}: ${sample.error}`)
      }
    }
    if (inspectBuild().sha256 !== report.build.sha256) throw new Error('采样期间构建已被改写，停止采集')
    stopped.signal.throwIfAborted()
    if (outboundAttempts) throw new Error(`拒绝代理拦截到 ${outboundAttempts} 个非回环请求`)
    report.status = 'complete'
  } catch (error) {
    report.status = 'failed'
    report.error = error.message
    process.exitCode = 1
  } finally {
    proxy.closeAllConnections()
    proxy.close()
    if (temporary) rmSync(temporary, { recursive: true, force: true })
    report.finishedAt = new Date().toISOString()
    report.blockedOutboundRequests = outboundAttempts
    report.statistics = Object.fromEntries(launchScenes.map(scene => {
      const rows = report.samples.filter(sample => sample.scene === scene && !sample.error)
      return [scene, Object.fromEntries(['usableAfterSpawnMs', 'rssThroughUsableKiB', 'chromiumCpuTotalSeconds'].map(key => [key, summarize(rows, key)]))]
    }))
    writeFileSync(output, `${JSON.stringify(report, null, 2)}\n`, { mode: 0o600 })
    console.log(`[launch-performance] ${report.status}: ${output}`)
    if (report.error) console.error(report.error)
  }
}

await main()
