#!/usr/bin/env node
/**
 * M1 端到端取证：真实 Go 引擎 + 真实 SQLite + 本地夹具订阅服务器。
 *
 * 只使用本机回环与自建夹具，不访问任何真实用户的订阅地址。
 *
 * 覆盖：
 *   1. URL 导入（整份 base64 订阅）成功，计数、问题行号、URL 脱敏
 *   2. 节点列表/详情不含凭据明文
 *   3. 重复刷新按指纹去重（imported=0, duplicated=3）
 *   4. 非 200 / Clash YAML / 内嵌凭据 URL / 畸形粘贴 的真实错误码
 *   5. 订阅超时（10s）返回 FETCH_FAILED
 *   6. 进程重启后数据仍在（SQLite 持久化），db 文件权限 0600
 *
 * 用法：node scripts/evidence/capture-m1-e2e.mjs
 */
import { spawn } from 'node:child_process'
import { createServer } from 'node:http'
import { mkdir, mkdtemp, readFile, rm, stat, writeFile } from 'node:fs/promises'
import { existsSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import process from 'node:process'

const ROOT = path.resolve(import.meta.dirname, '../..')
const EVIDENCE_DIR = path.join(ROOT, 'docs/evidence/m1')
const TOKEN = `m1e2e-${Math.random().toString(36).slice(2, 10)}`
const SECRET = 'e2e-secret-password-9f2'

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
  `vmess://${b64(
    JSON.stringify({
      v: '2',
      ps: '新加坡-03',
      add: 'sg.example.com',
      port: '8443',
      id: SECRET,
      aid: '0',
      net: 'ws',
      tls: 'tls',
      host: 'sg.example.com',
      path: '/ws',
    }),
  )}`,
  'this-line-has-no-scheme',
]
const PAYLOAD = LINKS.join('\n')

function startFixture() {
  const sockets = new Set()
  const server = createServer((req, res) => {
    const url = new URL(req.url, 'http://127.0.0.1')
    if (url.pathname === '/ok') {
      // 只有带正确令牌才返回订阅：证明 refresh 用的是落库原文，而不是脱敏后的 ***
      if (url.searchParams.get('token') !== SECRET) {
        res.writeHead(401, { 'Content-Type': 'text/plain' })
        res.end('bad token')
        return
      }
      res.writeHead(200, { 'Content-Type': 'text/plain; charset=utf-8' })
      res.end(Buffer.from(PAYLOAD, 'utf8').toString('base64'))
      return
    }
    if (url.pathname === '/plain') {
      res.writeHead(200, { 'Content-Type': 'text/plain; charset=utf-8' })
      res.end(PAYLOAD)
      return
    }
    if (url.pathname === '/error') {
      res.writeHead(500, { 'Content-Type': 'text/plain' })
      res.end('upstream exploded')
      return
    }
    if (url.pathname === '/clash') {
      res.writeHead(200, { 'Content-Type': 'text/yaml' })
      res.end('proxies:\n  - name: hk\n    type: ss\n')
      return
    }
    if (url.pathname === '/slow') {
      // 永不响应：由引擎自己的有界超时收尾
      return
    }
    res.writeHead(404)
    res.end('not found')
  })
  server.on('connection', (socket) => {
    sockets.add(socket)
    socket.on('close', () => sockets.delete(socket))
  })
  return new Promise((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      resolve({
        server,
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
    env: { ...process.env, IPCHECK_TOKEN: TOKEN, IPCHECK_LOG_LEVEL: 'warn' },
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
    if (child.exitCode !== null) {
      throw new Error(`引擎提前退出（code=${child.exitCode}）`)
    }
    if (existsSync(handlePath)) {
      const info = JSON.parse(await readFile(handlePath, 'utf8'))
      if (info.startedAt && Date.parse(info.startedAt) >= startedAt - 1000) return info
    }
    await new Promise((resolve) => setTimeout(resolve, 100))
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
}

async function api(base, method, pathname, body) {
  const response = await fetch(`${base}${pathname}`, {
    method,
    headers: {
      Authorization: `Bearer ${TOKEN}`,
      ...(body === undefined ? {} : { 'Content-Type': 'application/json' }),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal: AbortSignal.timeout(20000),
  })
  const text = await response.text()
  let json = null
  try {
    json = text === '' ? null : JSON.parse(text)
  } catch {
    json = null
  }
  return { status: response.status, json, text }
}

async function main() {
  await mkdir(EVIDENCE_DIR, { recursive: true })
  const workDir = await mkdtemp(path.join(tmpdir(), 'ipcheck-m1e2e-'))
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
      'meta 上报 subscriptions=true 且初始计数为 0',
      meta.json?.capabilities?.subscriptions === true &&
        meta.json?.counts?.subscriptions === 0 &&
        meta.json?.counts?.nodes === 0,
      JSON.stringify(meta.json?.counts ?? null),
    )

    const importURL = `${fixture.base}/ok?token=${SECRET}`
    const imported = await api(base, 'POST', '/api/v1/subscriptions', {
      kind: 'url',
      name: '夹具订阅',
      url: importURL,
    })
    responses.push(imported.text)
    check(
      'URL 导入整份 base64 订阅：3 个节点入库、1 行解析失败',
      imported.status === 201 && imported.json?.imported === 3 && imported.json?.issues?.length === 1,
      `status=${imported.status} imported=${imported.json?.imported} issues=${imported.json?.issues?.length}`,
    )
    check(
      '订阅地址只保留来源和路径占位符',
      imported.json?.subscription?.url === `${fixture.base}/***` &&
        imported.json?.source?.url === `${fixture.base}/***` &&
        !imported.text.includes(SECRET),
      imported.json?.subscription?.url,
    )
    check(
      '导入响应不含任何凭据明文',
      !imported.text.includes(SECRET),
      `响应长度 ${imported.text.length}`,
    )

    const subscriptionId = imported.json?.subscription?.id
    const listAfterImport = await api(base, 'GET', '/api/v1/subscriptions')
    responses.push(listAfterImport.text)
    check(
      '订阅列表计数与数据库一致',
      listAfterImport.status === 200 &&
        listAfterImport.json?.total === 1 &&
        listAfterImport.json?.items?.[0]?.nodeCount === 3,
      `total=${listAfterImport.json?.total} nodeCount=${listAfterImport.json?.items?.[0]?.nodeCount}`,
    )

    const nodes = await api(base, 'GET', '/api/v1/nodes?limit=50')
    responses.push(nodes.text)
    check(
      '节点列表返回 3 条、按协议解析正确',
      nodes.status === 200 && nodes.json?.items?.length === 3,
      `status=${nodes.status} items=${nodes.json?.items?.length}`,
    )
    const protocols = (nodes.json?.items ?? []).map((item) => item.protocol).sort()
    check(
      'ss / trojan / vmess 三种协议都被识别',
      protocols.join(',') === 'ss,trojan,vmess',
      protocols.join(','),
    )
    check(
      '节点列表只暴露 hasCredential，不含凭据明文',
      (nodes.json?.items ?? []).every((item) => typeof item.hasCredential === 'boolean') &&
        !nodes.text.includes(SECRET) &&
        !nodes.text.includes('credential'),
      `hasCredential=${(nodes.json?.items ?? []).map((item) => item.hasCredential).join(',')}`,
    )

    const firstNode = nodes.json?.items?.[0]
    const detail = await api(base, 'GET', `/api/v1/nodes/${firstNode?.id}`)
    responses.push(detail.text)
    check(
      '节点详情可读且同样不含凭据',
      detail.status === 200 && detail.json?.id === firstNode?.id && !detail.text.includes(SECRET),
      `status=${detail.status}`,
    )

    const missing = await api(base, 'GET', '/api/v1/nodes/does-not-exist')
    check('不存在的节点返回 404', missing.status === 404, `status=${missing.status}`)

    const refreshed = await api(base, 'POST', `/api/v1/subscriptions/${subscriptionId}/refresh`)
    responses.push(refreshed.text)
    check(
      '刷新使用落库原文（带令牌仍可拉取）并按指纹去重：新增 0、跳过 3',
      refreshed.status === 200 && refreshed.json?.imported === 0 && refreshed.json?.duplicated === 3,
      `imported=${refreshed.json?.imported} duplicated=${refreshed.json?.duplicated}`,
    )

    const non200 = await api(base, 'POST', '/api/v1/subscriptions', {
      kind: 'url',
      url: `${fixture.base}/error`,
    })
    responses.push(non200.text)
    check(
      '上游非 200 返回 502 且带上游状态',
      non200.status === 502 && /HTTP 500/.test(non200.text),
      `status=${non200.status} ${non200.json?.error?.message ?? ''}`,
    )

    const clash = await api(base, 'POST', '/api/v1/subscriptions', {
      kind: 'url',
      url: `${fixture.base}/clash`,
    })
    responses.push(clash.text)
    check(
      'Clash YAML 明确返回 422 而不是空列表',
      clash.status === 422 && /不支持/.test(clash.json?.error?.message ?? ''),
      `status=${clash.status} ${clash.json?.error?.message ?? ''}`,
    )

    const embedded = await api(base, 'POST', '/api/v1/subscriptions', {
      kind: 'url',
      url: `${fixture.base.replace('http://', 'http://user:pass@')}/ok`,
    })
    check(
      '地址内嵌凭据被拒绝（400）',
      embedded.status === 400 && /内嵌凭据/.test(embedded.json?.error?.message ?? ''),
      `status=${embedded.status} ${embedded.json?.error?.message ?? ''}`,
    )

    const malformed = await api(base, 'POST', '/api/v1/subscriptions', {
      kind: 'paste',
      content: 'not base64 not a link',
    })
    responses.push(malformed.text)
    check(
      '畸形粘贴内容返回 422',
      malformed.status === 422 && malformed.json?.error?.code === 'PARSE_FAILED',
      `status=${malformed.status} code=${malformed.json?.error?.code}`,
    )

    const startedSlow = Date.now()
    const slow = await api(base, 'POST', '/api/v1/subscriptions', {
      kind: 'url',
      url: `${fixture.base}/slow`,
    })
    const slowMs = Date.now() - startedSlow
    responses.push(slow.text)
    check(
      '订阅拉取超时返回 502 FETCH_FAILED（约 10s）',
      slow.status === 502 && slow.json?.error?.code === 'FETCH_FAILED' && slowMs >= 9000,
      `status=${slow.status} 耗时 ${slowMs}ms`,
    )

    const dbStat = await stat(path.join(dataDir, 'ipcheck.db'))
    check(
      '数据库文件权限为 0600',
      (dbStat.mode & 0o777) === 0o600,
      `mode=${(dbStat.mode & 0o777).toString(8)} size=${dbStat.size}`,
    )

    // ---- 重启：同一 dataDir，数据必须还在 ----
    await stopEngine(base, engine.child)
    check('引擎可正常退出', engine.child.exitCode !== null, `code=${engine.child.exitCode}`)

    engine = startEngine(binary, dataDir)
    const restarted = await waitForHandle(dataDir, engine.child, Date.now())
    base = restarted.baseUrl
    const nodesAfterRestart = await api(base, 'GET', '/api/v1/nodes?limit=50')
    const subsAfterRestart = await api(base, 'GET', '/api/v1/subscriptions')
    const metaAfterRestart = await api(base, 'GET', '/api/v1/meta')
    check(
      '重启后订阅与节点仍在（SQLite 持久化）',
      nodesAfterRestart.json?.items?.length === 3 &&
        subsAfterRestart.json?.total === 1 &&
        metaAfterRestart.json?.counts?.nodes === 3,
      `nodes=${nodesAfterRestart.json?.items?.length} subs=${subsAfterRestart.json?.total}`,
    )
    check(
      '重启后仍未泄漏凭据',
      !nodesAfterRestart.text.includes(SECRET) && !subsAfterRestart.text.includes(SECRET),
      '扫描 nodes + subscriptions 响应',
    )

    const leak = responses.filter((text) => text.includes(SECRET))
    check('全部响应中都没有出现夹具密码', leak.length === 0, `扫描 ${responses.length} 份响应`)
  } finally {
    if (engine) await stopEngine(base, engine.child)
    await fixture.close()
    await rm(workDir, { recursive: true, force: true })
  }

  const summary = {
    task: 'M1 端到端取证（引擎 + SQLite + 本地夹具）',
    generatedAt: new Date().toISOString(),
    tokenRedacted: true,
    cases,
    passed: cases.filter((item) => item.pass).length,
    failed: failures,
  }
  await writeFile(path.join(EVIDENCE_DIR, 'e2e.json'), `${JSON.stringify(summary, null, 2)}\n`)

  const lines = [
    '# M1 端到端取证（引擎 + SQLite + 本地夹具）',
    '',
    `- 生成时间：${summary.generatedAt}`,
    `- 结果：${summary.passed}/${cases.length} 通过，失败 ${failures}`,
    '- 全部请求走 127.0.0.1 与自建夹具服务器，未访问任何真实订阅地址；令牌不落盘。',
    '',
    '| 用例 | 结果 | 证据 |',
    '| --- | --- | --- |',
    ...cases.map(
      (item) =>
        `| ${item.name} | ${item.pass ? 'PASS' : 'FAIL'} | ${String(item.detail ?? '').replaceAll('|', '\\|')} |`,
    ),
    '',
  ]
  await writeFile(path.join(EVIDENCE_DIR, 'e2e.md'), `${lines.join('\n')}\n`)

  console.log(`\n${summary.passed}/${cases.length} 通过，失败 ${failures}`)
  return failures === 0 ? 0 : 1
}

main()
  .then((code) => {
    process.exitCode = code
  })
  .catch((error) => {
    console.error('E2E 执行失败：', error)
    process.exitCode = 1
  })
