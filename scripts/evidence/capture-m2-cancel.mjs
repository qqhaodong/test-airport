#!/usr/bin/env node
/**
 * M2 专项取证：**真实引擎进程的「运行中取消」端到端**。
 *
 * 与 `capture-m2-run.mjs` 的区别：那条脚本验证「无内核时如实报错」，
 * 任务瞬间结束，因此做不了运行中取消。本脚本用一个**本地确定性 fake
 * mihomo 夹具**把检查任务真实卡在 running 状态，再走真实 HTTP API 取消。
 *
 * 真实性边界（逐条钉死）：
 *   1. 引擎是 `pnpm build:engine` 产出的**生产构建二进制**（不是 go run、不是 fake executor）；
 *   2. 节点来自脚本内置的合成订阅正文（paste），检查任务由 POST /api/v1/runs 真实创建；
 *   3. 取消是 POST /api/v1/runs/{真实运行中 id}/cancel，不是「取消不存在的任务」；
 *   4. 终态由 GET /api/v1/runs/{id} 与真实 SSE 的 finished 事件双向核实；
 *   5. fake kernel 只监听回环，**绝不出去连 CONNECT 的目标**，因此全程不访问
 *      外部节点、不访问任何真实探测目标、不改系统代理；
 *   6. 它不是 mihomo、不下载、不校验、不安装任何内核；版本锁仍保持
 *      fail-closed（SHA256 为空）。
 *
 * 输出：docs/evidence/m2/m2-cancel.json（含逐字原始响应）、
 *       m2-cancel-engine.log、m2-cancel-kernel.log、m2-cancel-sse.txt。
 *
 * 用法：pnpm evidence:m2-cancel
 */
import { spawn, execFileSync } from 'node:child_process'
import { createServer } from 'node:http'
import { createHash } from 'node:crypto'
import { createConnection } from 'node:net'
import { existsSync, readFileSync } from 'node:fs'
import { chmod, copyFile, mkdir, mkdtemp, readFile, readdir, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import path from 'node:path'
import process from 'node:process'
import { engineArtifactPath } from '../lib/target.mjs'

const ROOT = path.resolve(import.meta.dirname, '../..')
const EVIDENCE_DIR = path.join(ROOT, 'docs/evidence/m2')
const FIXTURE_SOURCE = path.join(ROOT, 'scripts/evidence/fixtures/fake-mihomo-cancel.py')
const TOKEN = `m2cancel-${Math.random().toString(36).slice(2, 10)}`
const SECRET = 'm2-cancel-fixture-secret-9b3'
const NODE_COUNT = 2
// 夹具清单仍绑定生产锁里的资产名/压缩摘要；只有 binarySha256 指向本脚本的
// 本地 fake kernel。这样 -dev + IPCHECK_TEST_KERNEL 的校验路径不会被绕过。
const KERNEL_ASSET = process.platform === 'darwin'
  ? (process.arch === 'arm64'
    ? 'mihomo-darwin-arm64-v1.19.14.gz'
    : 'mihomo-darwin-amd64-v1.19.14.gz')
  : 'mihomo-linux-amd64-v1.19.14.gz'
const KERNEL_ASSET_SHA256 = process.platform === 'darwin'
  ? (process.arch === 'arm64'
    ? '5cfff7d4a41edc9b7eabaf9a5e26976626bafef78e77c76034dbbca6489cfd34'
    : 'c92c230c4d7371058dac8fd4e756e9d151ae209bc7d8231e4713b535c9535fce')
  : '54219a6f20e9d4e47378be6e33a66ce52cb450f58ee572d02bde7dcfd9679944'

const cases = []
let failures = 0
const raw = {}

function check(name, pass, detail) {
  const ok = Boolean(pass)
  if (!ok) failures += 1
  cases.push({ name, pass: ok, detail })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? ` — ${detail}` : ''}`)
}

function b64(value) {
  return Buffer.from(value, 'utf8').toString('base64').replace(/=+$/, '')
}

const LINKS = [
  `ss://${b64(`aes-256-gcm:${SECRET}`)}@hk.example.com:8388#${encodeURIComponent('取消夹具-01')}`,
  `trojan://${SECRET}@jp.example.com:443?security=tls#${encodeURIComponent('取消夹具-02')}`,
]
const PAYLOAD = LINKS.join('\n')

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms))
}

function startFixture() {
  const sockets = new Set()
  const server = createServer((req, res) => {
    const url = new URL(req.url, 'http://127.0.0.1')
    if (url.pathname === '/sub') {
      res.writeHead(200, { 'Content-Type': 'text/plain; charset=utf-8' })
      res.end(Buffer.from(PAYLOAD, 'utf8').toString('base64'))
      return
    }
    res.writeHead(404, { 'Content-Type': 'text/plain' })
    res.end('not found')
  })
  server.on('connection', (socket) => {
    sockets.add(socket)
    socket.on('close', () => sockets.delete(socket))
  })
  return new Promise((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      resolve({
        base: `http://127.0.0.1:${server.address().port}`,
        close: () =>
          new Promise((done) => {
            for (const socket of sockets) socket.destroy()
            server.close(() => done())
          }),
      })
    })
  })
}

async function api(base, method, pathname, body, timeoutMs = 20000) {
  const response = await fetch(`${base}${pathname}`, {
    method,
    headers: {
      Authorization: `Bearer ${TOKEN}`,
      ...(body === undefined ? {} : { 'Content-Type': 'application/json' }),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal: AbortSignal.timeout(timeoutMs),
  })
  const text = await response.text()
  let payload = null
  try {
    payload = text === '' ? null : JSON.parse(text)
  } catch {
    payload = null
  }
  return { status: response.status, json: payload, text }
}

/** 打开真实 SSE，等 finished 帧到达后返回原始字节与解析出的事件。 */
function openFinishedStream(base, runId) {
  const controller = new AbortController()
  let rawText = ''
  const promise = (async () => {
    const response = await fetch(`${base}/api/v1/runs/${encodeURIComponent(runId)}/events`, {
      headers: { Authorization: `Bearer ${TOKEN}`, Accept: 'text/event-stream' },
      signal: controller.signal,
    })
    if (!response.ok) throw new Error(`SSE 返回 HTTP ${response.status}`)
    const reader = response.body.getReader()
    const decoder = new TextDecoder()
    let buffer = ''
    const events = []
    for (;;) {
      const chunk = await reader.read()
      if (chunk.done) break
      const text = decoder.decode(chunk.value, { stream: true })
      rawText += text
      buffer += text
      let split = buffer.indexOf('\n\n')
      while (split >= 0) {
        const block = buffer.slice(0, split)
        buffer = buffer.slice(split + 2)
        const data = block.split(/\r?\n/).filter((line) => line.startsWith('data:')).map((line) => line.slice(5).trim())
        if (data.length) {
          try {
            const event = JSON.parse(data.join('\n'))
            events.push(event)
            if (event.type === 'finished') {
              return { status: response.status, raw: rawText, events }
            }
          } catch {
            // 非 JSON 帧（retry / 心跳）保留在原始文本里
          }
        }
        split = buffer.indexOf('\n\n')
      }
    }
    return { status: response.status, raw: rawText, events }
  })()
  promise.catch(() => {})
  const timer = setTimeout(() => controller.abort(), 30000)
  promise.then(() => clearTimeout(timer), () => clearTimeout(timer))
  return { promise, cancel: () => controller.abort() }
}

async function waitForJob(base, runId, predicate, timeoutMs = 20000) {
  const deadline = Date.now() + timeoutMs
  let last = null
  while (Date.now() < deadline) {
    last = await api(base, 'GET', `/api/v1/runs/${encodeURIComponent(runId)}`)
    if (last.status === 200 && predicate(last.json)) return last
    await sleep(100)
  }
  throw new Error(`等待任务终态超时，最后一次：${last?.text?.slice(0, 300)}`)
}

async function waitForHandle(dataDir, child, startedAt) {
  const handlePath = path.join(dataDir, 'engine.json')
  for (let attempt = 0; attempt < 150; attempt += 1) {
    if (child.exitCode !== null) throw new Error(`引擎提前退出（code=${child.exitCode}）`)
    if (existsSync(handlePath)) {
      const info = JSON.parse(await readFile(handlePath, 'utf8'))
      if (info.startedAt && Date.parse(info.startedAt) >= startedAt - 1000) return info
    }
    await sleep(100)
  }
  throw new Error('等待引擎握手文件超时')
}

async function stopEngine(base, child) {
  try {
    await fetch(`${base}/internal/shutdown`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${TOKEN}` },
      signal: AbortSignal.timeout(3000),
    })
  } catch {
    // 引擎可能在响应前就开始退出
  }
  const exited = await new Promise((resolve) => {
    const timer = setTimeout(() => resolve(false), 8000)
    child.once('exit', () => {
      clearTimeout(timer)
      resolve(true)
    })
  })
  if (!exited) {
    child.kill('SIGKILL')
    await new Promise((resolve) => child.once('exit', resolve))
  }
  return exited
}

function pidAlive(pid) {
  try {
    process.kill(pid, 0)
    return true
  } catch {
    return false
  }
}

function tcpPortOpen(port) {
  return new Promise((resolve) => {
    const socket = createConnection({ host: '127.0.0.1', port })
    const timer = setTimeout(() => {
      socket.destroy()
      resolve(false)
    }, 500)
    socket.once('connect', () => {
      clearTimeout(timer)
      socket.destroy()
      resolve(true)
    })
    socket.once('error', () => {
      clearTimeout(timer)
      resolve(false)
    })
  })
}

/** 等待内核日志出现「已监听 + CONNECT 被挂住」，避免用固定 sleep 赌时序。 */
async function waitForKernelHold(logPath, timeoutMs = 8000) {
  const deadline = Date.now() + timeoutMs
  let text = ''
  while (Date.now() < deadline) {
    text = existsSync(logPath) ? readFileSync(logPath, 'utf8') : ''
    if (text.includes('listening 127.0.0.1:') && text.includes('mode=hang action=hold-without-upstream')) return text
    await sleep(100)
  }
  return text
}

async function main() {
  await mkdir(EVIDENCE_DIR, { recursive: true })
  const workDir = await mkdtemp(path.join(tmpdir(), 'ipcheck-m2-cancel-'))
  const dataDir = path.join(workDir, 'data')
  const modeFile = path.join(workDir, 'mode.txt')
  const kernelBinary = path.join(workDir, 'fake-mihomo-cancel.py')
  await writeFile(modeFile, 'hang', 'utf8')
  await copyFile(FIXTURE_SOURCE, kernelBinary)
  await chmod(kernelBinary, 0o700)
  const fixtureBytes = await readFile(kernelBinary)
  await writeFile(
    `${kernelBinary}.manifest.json`,
    `${JSON.stringify({
      version: '1.19.14',
      goos: process.platform,
      goarch: process.arch === 'arm64' ? 'arm64' : 'amd64',
      asset: KERNEL_ASSET,
      assetSha256: KERNEL_ASSET_SHA256,
      assetCompressedSha256: KERNEL_ASSET_SHA256,
      binarySha256: createHash('sha256').update(fixtureBytes).digest('hex'),
      source: 'test-fixture',
      installedAt: new Date().toISOString(),
    }, null, 2)}\n`,
    'utf8',
  )

  // 1) 生产构建（与桌面壳使用的产物完全同一个脚本 / 同一个路径）
  let buildLog = ''
  let buildOk = false
  try {
    buildLog = execFileSync('pnpm', ['build:engine'], { cwd: ROOT, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] })
    buildOk = true
  } catch (error) {
    buildLog = `${error.stdout ?? ''}${error.stderr ?? ''}${error.message}`
  }
  raw.build = { command: 'pnpm build:engine', ok: buildOk, output: buildLog.trim() }
  const engineBinary = engineArtifactPath(ROOT, process.platform, process.arch)
  check('生产构建 pnpm build:engine 成功', buildOk && existsSync(engineBinary), buildLog.trim().slice(0, 200))
  if (!buildOk || !existsSync(engineBinary)) throw new Error('生产引擎二进制不可用')

  const engineVersion = execFileSync(engineBinary, ['--version'], { encoding: 'utf8' }).trim()
  const engineBytes = await readFile(engineBinary)
  const engineSha256 = createHash('sha256').update(engineBytes).digest('hex')
  raw.engine = {
    binary: path.relative(ROOT, engineBinary),
    bytes: engineBytes.length,
    // 这是**本地构建产物**的指纹，只用来对齐本次取证，不是任何官方发布校验值。
    localBuildSha256: engineSha256,
    versionOutput: engineVersion,
  }
  check('引擎二进制带生产版本戳且可复核', engineVersion.length > 0 && engineBytes.length > 0, `version=${engineVersion} bytes=${engineBytes.length}`)

  // 2) 静态核对夹具绝不外连（去掉 docstring / 注释，只看真实代码）
  const fixtureSource = readFileSync(FIXTURE_SOURCE, 'utf8')
  const fixtureCode = fixtureSource
    .replace(/"""[\s\S]*?"""/g, '')
    .split('\n')
    .map((line) => line.replace(/#.*$/, ''))
    .join('\n')
  check(
    'fake kernel 源码不含任何上游拨号（绝不访问外部节点/探测目标）',
    !/create_connection\s*\(|socket\.connect\s*\(|urlopen\s*\(|requests\.|urllib|http\.client/.test(fixtureCode),
    `源码 ${fixtureSource.length} 字节／有效代码 ${fixtureCode.length} 字节`,
  )

  const fixture = await startFixture()
  let engine = null
  let base = ''
  let kernelLog = ''
  let engineLog = ''
  const portsSeen = new Set()
  const pidsSeen = new Set()

  try {
    const startedAt = Date.now()
    // fake kernel 只能通过 -dev + IPCHECK_TEST_KERNEL 显式进入测试夹具路径；
    // 生产默认仍会因缺少官方 manifest 进入只读模式（不绕过该安全门）。
    engine = spawn(engineBinary, ['-dev', '--data-dir', dataDir], {
      env: {
        ...process.env,
        IPCHECK_TOKEN: TOKEN,
        IPCHECK_LOG_LEVEL: 'info',
        IPCHECK_TEST_KERNEL: '1',
        IPCHECK_MIHOMO_BINARY: kernelBinary,
        IPCHECK_FAKE_MODE_FILE: modeFile,
      },
      stdio: ['ignore', 'pipe', 'pipe'],
    })
    engineLog = ''
    engine.stdout.on('data', (chunk) => { engineLog += chunk.toString() })
    engine.stderr.on('data', (chunk) => { engineLog += chunk.toString() })

    const info = await waitForHandle(dataDir, engine, startedAt)
    base = info.baseUrl
    raw.handshake = info
    check('生产引擎启动并写出握手文件', Boolean(info.port && info.pid), `${base} pid=${info.pid}`)

    // 生产 SSRF 门拒绝回环订阅 URL；这里用同一份合成正文走 paste 导入，
    // 仍由真实 API 解析/落库，不修改或绕过产品的订阅安全策略。
    const imported = await api(base, 'POST', '/api/v1/subscriptions', {
      kind: 'paste', name: '取消夹具订阅', content: PAYLOAD,
    })
    raw.import = { status: imported.status, body: imported.text }
    check(
      '夹具订阅导入 2 个节点',
      imported.status === 201 && imported.json?.imported === NODE_COUNT,
      `status=${imported.status} imported=${imported.json?.imported} body=${imported.text.slice(0, 300)}`,
    )

    const nodes = await api(base, 'GET', '/api/v1/nodes?limit=50')
    raw.nodes = { status: nodes.status, body: nodes.text }
    const nodeIds = (nodes.json?.items ?? []).map((node) => node.id)
    check('节点列表可用', nodes.status === 200 && nodeIds.length === NODE_COUNT, `count=${nodeIds.length}`)

    // 3) 真实创建「运行中」任务；同时挂上真实 SSE
    const created = await api(base, 'POST', '/api/v1/runs', { nodeIds, speedTest: false })
    raw.createRun1 = { status: created.status, body: created.text }
    check('POST /api/v1/runs 创建真实任务返回 202', created.status === 202 && typeof created.json?.id === 'string', `id=${created.json?.id}`)
    const runId = created.json?.id
    if (!runId) throw new Error('没有拿到真实任务号')

    const stream = openFinishedStream(base, runId)
    await sleep(400) // 让 SSE 订阅上来、让第一个 CONNECT 真实挂住

    const running = await api(base, 'GET', `/api/v1/runs/${encodeURIComponent(runId)}`)
    raw.getRunning = { status: running.status, body: running.text }
    check(
      '取消前 GET 确认任务确实 running（不是 fake executor / 页面 mock）',
      running.status === 200 && running.json?.status === 'running' && running.json?.completed === 0,
      `status=${running.json?.status} completed=${running.json?.completed}/${running.json?.total}`,
    )

    const busy = await api(base, 'POST', '/api/v1/runs', { nodeIds, speedTest: false })
    raw.busy = { status: busy.status, body: busy.text }
    check(
      '运行中第二个任务进入队列并返回排队位置 1',
      busy.status === 202 && busy.json?.status === 'queued' && busy.json?.queuePosition === 1,
      `status=${busy.status} job=${busy.json?.status} queue=${busy.json?.queuePosition}`,
    )
    const busyRunId = busy.json?.id
    if (!busyRunId) throw new Error('没有拿到排队任务号')
    const cancelQueued = await api(base, 'POST', `/api/v1/runs/${encodeURIComponent(busyRunId)}/cancel`)
    raw.cancelQueued = { status: cancelQueued.status, body: cancelQueued.text }
    check(
      '排队任务可直接取消并落 canceled，不能偷偷开跑',
      cancelQueued.status === 202 && cancelQueued.json?.status === 'canceled',
      `status=${cancelQueued.status} job=${cancelQueued.json?.status}`,
    )

    // 内核日志必须证明确有独立内核进程 + 挂住的 CONNECT，且没有外连动作
    const kernelLogPath = path.join(dataDir, 'logs', 'kernel.log')
    const kernelNow = await waitForKernelHold(kernelLogPath)
    const holdLines = kernelNow.split('\n').filter((line) => line.includes('mode=hang action=hold-without-upstream'))
    check(
      '真实内核进程日志证明 CONNECT 被挂住（任务真的在探测中）',
      kernelNow.includes('listening 127.0.0.1:') && holdLines.length > 0,
      `hold 行数=${holdLines.length}`,
    )
    check(
      '内核日志没有任何上游拨号动作',
      !/action=(upstream|connected|proxying)/.test(kernelNow),
      `日志 ${kernelNow.length} 字节`,
    )

    // 4) 对真实运行中任务调用 cancel
    const cancel = await api(base, 'POST', `/api/v1/runs/${encodeURIComponent(runId)}/cancel`)
    raw.cancel = { status: cancel.status, body: cancel.text }
    check('POST /api/v1/runs/{运行中 id}/cancel 返回 202', cancel.status === 202 && cancel.json?.id === runId, `status=${cancel.status} id=${cancel.json?.id}`)

    const streamResult = await stream.promise
    stream.cancel()
    raw.sseRawFile = 'm2-cancel-sse.txt'
    await writeFile(path.join(EVIDENCE_DIR, 'm2-cancel-sse.txt'), streamResult.raw, 'utf8')
    const lastEvent = streamResult.events.at(-1)
    check(
      '真实 SSE 收到 finished 帧且终态为 canceled',
      streamResult.status === 200 && /event: finished/.test(streamResult.raw) &&
        lastEvent?.type === 'finished' && lastEvent?.job?.status === 'canceled',
      `events=${streamResult.events.map((event) => event.type).join(' → ')} final=${lastEvent?.job?.status}`,
    )
    raw.sseEvents = streamResult.events

    const terminal = await waitForJob(base, runId, (job) => job?.status !== 'running')
    raw.getCanceled = { status: terminal.status, body: terminal.text }
    check('GET 终态为 canceled（不是 done / failed）', terminal.status === 200 && terminal.json?.status === 'canceled', `status=${terminal.json?.status}`)

    const cancelAgain = await api(base, 'POST', `/api/v1/runs/${encodeURIComponent(runId)}/cancel`)
    raw.cancelAgain = { status: cancelAgain.status, body: cancelAgain.text }
    check('再次取消已终态任务返回 409 NOT_RUNNING', cancelAgain.status === 409 && cancelAgain.json?.error?.code === 'NOT_RUNNING', `status=${cancelAgain.status}`)

    // 5) 队列可继续：切换夹具为快速拒绝，再创建第二个真实任务
    await writeFile(modeFile, 'reject', 'utf8')
    const created2 = await api(base, 'POST', '/api/v1/runs', { nodeIds, speedTest: false })
    raw.createRun2 = { status: created2.status, body: created2.text }
    check('取消后队列释放，新的检查任务返回 202 且任务号不同', created2.status === 202 && created2.json?.id && created2.json.id !== runId, `id=${created2.json?.id}`)

    const run2 = await waitForJob(base, created2.json.id, (job) => job?.status !== 'running')
    raw.getRun2 = { status: run2.status, body: run2.text }
    check('队列可继续推进到自然终态 done', run2.status === 200 && run2.json?.status === 'done' && run2.json?.completed === NODE_COUNT, `status=${run2.json?.status} completed=${run2.json?.completed}`)

    const allResults = [...(terminal.json?.results ?? []), ...(run2.json?.results ?? [])]
    const hasFabricatedOk = allResults.some((item) =>
      item.status === 'ok' || item.exitIp?.ip || item.speed?.mbps ||
      Object.values(item.ai ?? {}).some((e) => e?.status === 'ok') ||
      Object.values(item.streaming ?? {}).some((e) => e?.status === 'ok'))
    check('结果里没有编造任何真实 IP / AI / 流媒体 / 测速「正常」结论', !hasFabricatedOk, `结果数=${allResults.length}`)

    // 6) 无残留：内核进程、端口、含凭据配置
    kernelLog = existsSync(kernelLogPath) ? readFileSync(kernelLogPath, 'utf8') : ''
    for (const match of kernelLog.matchAll(/fake-kernel pid=(\d+) listening 127\.0\.0\.1:(\d+)/g)) {
      pidsSeen.add(Number(match[1]))
      portsSeen.add(Number(match[2]))
    }
    const alivePids = [...pidsSeen].filter(pidAlive)
    check('取消与后续任务结束后没有残留内核进程', pidsSeen.size > 0 && alivePids.length === 0, `记录 ${pidsSeen.size} 个 pid，存活 ${alivePids.join(',') || 0}`)

    const openPorts = []
    for (const port of portsSeen) {
      if (await tcpPortOpen(port)) openPorts.push(port)
    }
    check('内核 listener 端口全部释放', portsSeen.size > 0 && openPorts.length === 0, `记录 ${portsSeen.size} 个端口，仍可连 ${openPorts.join(',') || 0}`)

    const runtimeDir = path.join(dataDir, 'runtime')
    const runtimeEntries = existsSync(runtimeDir) ? await readdir(runtimeDir) : []
    check('runtime 目录无残留（含凭据的 config.yaml 已删除）', runtimeEntries.length === 0, JSON.stringify(runtimeEntries))

    // 7) 凭据不入日志 / 响应
    const allResponses = Object.values(raw).map((item) => (typeof item === 'object' && item !== null ? (item.body ?? '') : '')).join('\n')
    check('引擎 stdout/stderr 不含夹具凭据明文', !engineLog.includes(SECRET), `日志 ${engineLog.length} 字节`)
    check('内核日志不含夹具凭据明文', !kernelLog.includes(SECRET), `日志 ${kernelLog.length} 字节`)
    check('SSE 原始字节不含夹具凭据明文', !streamResult.raw.includes(SECRET), `SSE ${streamResult.raw.length} 字节`)
    check('所有 API 原始响应不含夹具凭据明文', !allResponses.includes(SECRET), `扫描 ${Object.keys(raw).length} 项`)

    raw.leftovers = { kernelPids: [...pidsSeen], kernelPorts: [...portsSeen], alivePids, openPorts, runtimeEntries }
  } finally {
    if (engine) {
      const enginePid = engine.pid
      await stopEngine(base, engine)
      check('引擎进程退出后没有残留主进程', !pidAlive(enginePid), `pid=${enginePid}`)
      raw.enginePid = enginePid
    }
    await fixture.close()
  }

  // 原始日志落盘（finally 之后，确保引擎已完全退出）
  await writeFile(path.join(EVIDENCE_DIR, 'm2-cancel-engine.log'), engineLog, 'utf8')
  const kernelLogPath = path.join(dataDir, 'logs', 'kernel.log')
  await writeFile(path.join(EVIDENCE_DIR, 'm2-cancel-kernel.log'), existsSync(kernelLogPath) ? await readFile(kernelLogPath, 'utf8') : '(未生成)', 'utf8')

  const summary = {
    milestone: 'M2',
    scenario: 'real-engine-running-cancel',
    capturedAt: new Date().toISOString(),
    platform: process.platform,
    nodeVersion: process.version,
    engine: raw.engine,
    boundary: {
      productionEngineBinary: true,
      realHttpApi: true,
      realRunningTask: true,
      realKernel: false,
      kernelNote: '只使用本地确定性 fake-mihomo 夹具（非 mihomo）；未下载、未校验、未安装任何真实内核，版本锁 SHA256 仍为空（fail-closed）',
      externalAccess: false,
      externalAccessNote: '夹具从不向 CONNECT 的目标建立上游连接；探测目标与真实节点均未被访问；未改系统代理',
      realNodeTest: '未完成（本机没有用户授权的真实订阅/节点）',
      credentials: '只使用本次自建夹具生成的假凭据，未读取任何既有用户凭据',
    },
    reproduce: [
      'pnpm build:engine（产出 build/engine/<goos>-<goarch>/ipcheck-engine，与桌面壳同一产物）',
      'cd 仓库根目录 && pnpm evidence:m2-cancel',
      '脚本在临时目录写入 mode.txt=hang、复制 scripts/evidence/fixtures/fake-mihomo-cancel.py 并 chmod 0700',
      '以 IPCHECK_TOKEN / IPCHECK_MIHOMO_BINARY / IPCHECK_FAKE_MODE_FILE 启动生产引擎二进制（--data-dir 指向临时目录）',
      'POST /api/v1/subscriptions 用 paste 导入脚本内置合成正文；GET /api/v1/nodes 取节点 id',
      'POST /api/v1/runs 创建真实任务；GET 确认 status=running、completed=0；同时挂真实 SSE',
      'POST /api/v1/runs（第二次）应入队并返回 queuePosition=1；再取消该排队任务应得到 canceled',
      'POST /api/v1/runs/{id}/cancel；SSE 应收到 finished 且 job.status=canceled；GET 终态应为 canceled',
      '把 mode.txt 改为 reject；POST /api/v1/runs 应得 202 且新任务跑到 done',
      '核对内核日志里的 pid/端口均不可再 signal/连接，runtime/ 为空，日志与响应零凭据明文',
      'POST /internal/shutdown 关闭引擎并核对 pid 不可 signal',
    ],
    artifacts: [
      'docs/evidence/m2/m2-cancel.json',
      'docs/evidence/m2/m2-cancel-engine.log',
      'docs/evidence/m2/m2-cancel-kernel.log',
      'docs/evidence/m2/m2-cancel-sse.txt',
    ],
    raw,
    total: cases.length,
    passed: cases.filter((item) => item.pass).length,
    failed: failures,
    cases,
  }
  await writeFile(path.join(EVIDENCE_DIR, 'm2-cancel.json'), `${JSON.stringify(summary, null, 2)}\n`, 'utf8')
  await rm(workDir, { recursive: true, force: true })

  console.log(`\n${summary.passed}/${summary.total} 通过，失败 ${summary.failed}`)
  console.log(`证据：${path.relative(ROOT, path.join(EVIDENCE_DIR, 'm2-cancel.json'))}`)
  if (failures > 0) process.exitCode = 1
}

main().catch((error) => {
  console.error(error)
  process.exitCode = 1
})
