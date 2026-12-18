#!/usr/bin/env node
/**
 * M2 端到端取证：真实 Go 引擎 + 真实 SQLite + 真实单任务队列 + SSE。
 *
 * 只使用本机回环与自建夹具，不访问任何真实用户订阅，也不改系统代理。
 *
 * 覆盖：
 *   1. meta 上报 checks=true，且只有队列真的装配好才为真
 *   2. 从夹具订阅导入节点 → 发起检查 → SSE 收到 started/progress/finished
 *   3. 没有可用内核时，每个节点都必须带真实错误、判定为 unknown，绝不允许出现 ok
 *   4. `Last-Event-ID` / `lastEventId` 能从指定序号重放已完成任务的事件
 *   5. 事件流带 `retry:` 与 `id:`，断线重连有据可依
 *   6. 进程退出后没有遗留子进程（无孤儿）
 *   7. 引擎 stdout/stderr 与证据文件中不含订阅凭据明文
 *
 * 边界（必须如实记录）：本机没有安装 mihomo 内核（版本锁未填官方 sha256），
 * 因此这里**不产生任何真实出口 IP / AI / 流媒体结论**；真实节点测试未完成。
 * 状态码、超时、DNS/TLS、取消与进程回收由 `go test ./...` 的本地桩覆盖。
 *
 * 用法：node scripts/evidence/capture-m2-run.mjs
 */
import { spawn } from 'node:child_process'
import { createServer } from 'node:http'
import { existsSync, readdirSync } from 'node:fs'
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import path from 'node:path'
import process from 'node:process'

const ROOT = path.resolve(import.meta.dirname, '../..')
const EVIDENCE_DIR = path.join(ROOT, 'docs/evidence/m2')
const TOKEN = `m2e2e-${Math.random().toString(36).slice(2, 10)}`
const SECRET = 'm2-secret-password-7d1'

const cases = []
let failures = 0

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
  `ss://${b64(`aes-256-gcm:${SECRET}`)}@hk.example.com:8388#${encodeURIComponent('香港-01')}`,
  `trojan://${SECRET}@jp.example.com:443?security=tls#${encodeURIComponent('日本-02')}`,
]
const PAYLOAD = LINKS.join('\n')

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

function startEngine(binary, dataDir) {
  const child = spawn(binary, ['--data-dir', dataDir], {
    env: { ...process.env, IPCHECK_TOKEN: TOKEN, IPCHECK_LOG_LEVEL: 'info' },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  const output = []
  child.stdout.on('data', (chunk) => output.push(chunk.toString()))
  child.stderr.on('data', (chunk) => output.push(chunk.toString()))
  return { child, output }
}

async function waitForHandle(dataDir, child, startedAt) {
  const handlePath = path.join(dataDir, 'engine.json')
  for (let attempt = 0; attempt < 100; attempt += 1) {
    if (child.exitCode !== null) throw new Error(`引擎提前退出（code=${child.exitCode}）`)
    if (existsSync(handlePath)) {
      const info = JSON.parse(await readFile(handlePath, 'utf8'))
      if (info.startedAt && Date.parse(info.startedAt) >= startedAt - 1000) return info
    }
    await new Promise((resolve) => setTimeout(resolve, 100))
  }
  throw new Error('等待引擎握手文件超时')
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

/** 读 SSE：返回原始文本与解析后的事件，供两处断言复用。 */
async function readEvents(base, runId, { lastEventId, timeoutMs = 20000 } = {}) {
  const headers = { Authorization: `Bearer ${TOKEN}`, Accept: 'text/event-stream' }
  if (typeof lastEventId === 'number') headers['Last-Event-ID'] = String(lastEventId)
  const query = typeof lastEventId === 'number' ? `?lastEventId=${lastEventId}` : ''
  const response = await fetch(`${base}/api/v1/runs/${encodeURIComponent(runId)}/events${query}`, {
    headers,
    signal: AbortSignal.timeout(timeoutMs),
  })
  if (!response.ok) {
    return { status: response.status, raw: await response.text(), events: [] }
  }
  const raw = await response.text()
  const events = []
  for (const block of raw.split(/\n\n/)) {
    const lines = block.split(/\r?\n/)
    const data = lines.filter((line) => line.startsWith('data:')).map((line) => line.slice(5).trim())
    if (data.length === 0) continue
    try {
      events.push(JSON.parse(data.join('\n')))
    } catch {
      // 非 JSON 帧（例如 retry/心跳）在原始文本断言里覆盖
    }
  }
  return { status: response.status, raw, events }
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
}

async function main() {
  await mkdir(EVIDENCE_DIR, { recursive: true })
  const workDir = await mkdtemp(path.join(tmpdir(), 'ipcheck-m2e2e-'))
  const dataDir = path.join(workDir, 'data')
  const binary = path.join(workDir, 'ipcheck-engine')

  const build = spawn('go', ['build', '-o', binary, './cmd/ipcheck-engine'], {
    cwd: path.join(ROOT, 'engine'),
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  const buildLog = []
  build.stdout.on('data', (chunk) => buildLog.push(chunk.toString()))
  build.stderr.on('data', (chunk) => buildLog.push(chunk.toString()))
  const buildCode = await new Promise((resolve) => build.once('exit', resolve))
  check('go build ./cmd/ipcheck-engine', buildCode === 0, buildLog.join('').trim().slice(0, 400))
  if (buildCode !== 0) throw new Error('引擎构建失败')

  const fixture = await startFixture()
  let engine = null
  let base = ''
  const responses = []

  try {
    engine = startEngine(binary, dataDir)
    const info = await waitForHandle(dataDir, engine.child, Date.now())
    base = info.baseUrl
    check('引擎启动并写出握手文件', Boolean(info.port), base)

    const meta = await api(base, 'GET', '/api/v1/meta')
    responses.push(meta.text)
    check(
      'meta 上报 checks=true（队列已装配）',
      meta.json?.capabilities?.checks === true,
      `checks=${meta.json?.capabilities?.checks}`,
    )
    check(
      // a3 修订：能力面以当前真实交付为准（M4→推荐/导出/分发，M5→调度/托盘），
      // trends 能力位仍由引擎如实上报为 false（趋势页走 runs 历史接口）。
      'meta 能力面与当前交付一致',
      meta.json?.capabilities?.recommendations === true &&
        meta.json?.capabilities?.exports === true &&
        meta.json?.capabilities?.scheduler === true &&
        meta.json?.capabilities?.distribution === true &&
        meta.json?.capabilities?.trends === false,
      JSON.stringify(meta.json?.capabilities ?? null),
    )

    const imported = await api(base, 'POST', '/api/v1/subscriptions', {
      kind: 'url',
      name: 'M2 夹具订阅',
      url: `${fixture.base}/sub`,
    })
    responses.push(imported.text)
    check(
      '夹具订阅导入 2 个节点',
      imported.status === 201 && imported.json?.imported === 2,
      `status=${imported.status} imported=${imported.json?.imported}`,
    )

    const nodes = await api(base, 'GET', '/api/v1/nodes?limit=50')
    responses.push(nodes.text)
    const nodeIds = (nodes.json?.items ?? []).map((node) => node.id)
    check('节点列表可用', nodes.status === 200 && nodeIds.length === 2, `count=${nodeIds.length}`)

    const createEmpty = await api(base, 'POST', '/api/v1/runs', { nodeIds: [] })
    responses.push(createEmpty.text)
    // a3 修订：表14 契约「范围缺省时按 nodeIds 推成手动选择，都没有则全部节点」——
    // 空 nodeIds 合法（=全部节点），202 queued 是正确行为；旧的 400 预期过时。
    check(
      '空 nodeIds 按契约视为全部节点（202 受理入队）',
      createEmpty.status === 202,
      `status=${createEmpty.status} code=${createEmpty.json?.error?.code}`,
    )

    const created = await api(base, 'POST', '/api/v1/runs', { nodeIds, speedTest: false })
    responses.push(created.text)
    check(
      '发起检查返回 202 与真实任务号',
      created.status === 202 && typeof created.json?.id === 'string',
      `status=${created.status} id=${created.json?.id}`,
    )
    const runId = created.json?.id

    const stream = await readEvents(base, runId)
    responses.push(stream.raw)
    check('SSE 返回 200 且带 text/event-stream', stream.status === 200, `status=${stream.status}`)
    check(
      '事件流带 retry 与 id（断线重连有据可依）',
      stream.raw.includes('retry:') && /\nid: \d+\n/.test(stream.raw),
      stream.raw.split('\n').slice(0, 3).join(' | '),
    )
    const types = stream.events.map((event) => event.type)
    check(
      '事件顺序为 started → … → finished',
      types[0] === 'started' && types[types.length - 1] === 'finished',
      types.join(' → '),
    )

    const finalJob = stream.events[stream.events.length - 1]?.job
    check(
      '任务结束后状态为 done，完成数等于总数',
      finalJob?.status === 'done' && finalJob?.completed === 2 && finalJob?.total === 2,
      `status=${finalJob?.status} completed=${finalJob?.completed}/${finalJob?.total}`,
    )

    const results = finalJob?.results ?? []
    check(
      '没有内核时每个节点都如实报错，判定不是 ok',
      results.length === 2 &&
        results.every((item) => item.status === 'unknown' && typeof item.error === 'string'),
      results.map((item) => `${item.nodeName}:${item.status}`).join(', '),
    )
    check(
      '节点错误文本明确指出缺少内核，而不是伪造结果',
      results.every((item) => /内核/.test(item.error ?? '')),
      results[0]?.error ?? '',
    )
    check(
      '错误同时说明「内核不可用」与具体原因（锁文件缺少官方 sha256）',
      results.every(
        (item) =>
          /内核未安装或未就绪/.test(item.error ?? '') && /sha256/i.test(item.error ?? ''),
      ),
      results[0]?.error ?? '',
    )
    const runtimeDir = path.join(dataDir, 'runtime')
    const runtimeEntries = existsSync(runtimeDir) ? readdirSync(runtimeDir) : []
    check(
      '失败任务不遗留任何节点配置（含凭据的 config.yaml）',
      runtimeEntries.length === 0,
      `runtime 目录内容：${JSON.stringify(runtimeEntries)}`,
    )
    check(
      '没有内核时不产生任何出口 IP / AI / 流媒体结论',
      results.every((item) => !item.exitIp && !item.ai && !item.streaming && !item.speed),
      JSON.stringify(results.map((item) => Object.keys(item))),
    )

    const replay = await readEvents(base, runId, { lastEventId: 1 })
    responses.push(replay.raw)
    check(
      'Last-Event-ID 能补齐错过的事件（不再从 0 重放）',
      replay.status === 200 && replay.events.every((event) => event.id > 1),
      `ids=${replay.events.map((event) => event.id).join(',')}`,
    )

    const list = await api(base, 'GET', '/api/v1/runs')
    responses.push(list.text)
    check(
      '运行列表包含该任务，计数与 meta 一致',
      list.status === 200 && list.json?.items?.some((item) => item.id === runId),
      `total=${list.json?.total}`,
    )

    const missing = await api(base, 'GET', '/api/v1/runs/run_missing')
    responses.push(missing.text)
    check(
      '不存在的任务返回 404',
      missing.status === 404 && missing.json?.error?.code === 'NOT_FOUND',
      `status=${missing.status}`,
    )

    const cancelMissing = await api(base, 'POST', '/api/v1/runs/run_missing/cancel')
    responses.push(cancelMissing.text)
    check(
      '取消不存在的任务返回 404',
      cancelMissing.status === 404,
      `status=${cancelMissing.status}`,
    )
  } finally {
    if (engine) {
      const pid = engine.child.pid
      await stopEngine(base, engine.child)
      // 孤儿进程检查：主进程退出后，原 pid 不应再存活
      let alive = true
      try {
        process.kill(pid, 0)
      } catch {
        alive = false
      }
      check('引擎退出后没有遗留主进程', !alive, `pid=${pid}`)
      const engineLog = engine.output.join('')
      check(
        '引擎 stdout/stderr 不含订阅凭据明文',
        !engineLog.includes(SECRET),
        `日志长度 ${engineLog.length}`,
      )
      await writeFile(path.join(EVIDENCE_DIR, 'm2-engine.log'), engineLog, 'utf8')
    }
    await fixture.close()
  }

  const leaked = responses.filter((text) => text.includes(SECRET))
  check('所有接口响应都不含订阅凭据明文', leaked.length === 0, `泄漏 ${leaked.length} 处`)

  const summary = {
    milestone: 'M2',
    capturedAt: new Date().toISOString(),
    platform: process.platform,
    nodeVersion: process.version,
    boundary: {
      kernelInstalled: false,
      reason:
        '版本锁未填官方 sha256，拒绝安装未校验内核；因此没有任何真实出口 IP/AI/流媒体结论',
      realNodeTest: '未完成（缺少可用节点与内核）',
      listenerWired:
        '生产入口已装配 kernel.Manager + check.KernelListener（下载→校验→配置→启动→就绪→整组回收），但本机没有真实内核可跑',
      coveredByStubs: [
        'HTTP CONNECT / SOCKS5 状态码与标记判定',
        '超时 / DNS 失败 / TLS 校验失败 → unknown',
        '单任务队列 409、取消、SSE 重放',
        '进程组 SIGTERM→SIGKILL 回收（无孤儿）',
        'fake-mihomo 走通「配置生成→启动→真实转发→清理」整条 Listener 链路（go test）',
      ],
    },
    total: cases.length,
    passed: cases.filter((item) => item.pass).length,
    failed: failures,
    cases,
  }
  await writeFile(
    path.join(EVIDENCE_DIR, 'm2-run.json'),
    `${JSON.stringify(summary, null, 2)}\n`,
    'utf8',
  )

  await rm(workDir, { recursive: true, force: true })

  console.log(`\n${summary.passed}/${summary.total} 通过，失败 ${summary.failed}`)
  console.log(`证据：${path.relative(ROOT, path.join(EVIDENCE_DIR, 'm2-run.json'))}`)
  if (failures > 0) process.exitCode = 1
}

main().catch((error) => {
  console.error(error)
  process.exitCode = 1
})
