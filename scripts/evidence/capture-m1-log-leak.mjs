#!/usr/bin/env node
/**
 * M1 日志泄漏取证：引擎 stdout / stderr / 日志文件里绝不能出现凭据。
 *
 * 为什么单独做这一条：`/api/v1/nodes` 与订阅接口的响应已经扫过（capture-m1-e2e.mjs），
 * 但「凭据不进入日志」是另一条出海口——slog 写 stderr、Electron 再把 stdout+stderr
 * 一起 pipe 到 `logs/engine.log`。响应干净不代表日志干净。
 *
 * 采集方式刻意与产品一致（desktop/src/main/engine.ts）：
 *   spawn(binary, [], { stdio: ['ignore','pipe','pipe'], env: {IPCHECK_TOKEN, IPCHECK_DATA_DIR} })
 *   child.stdout.pipe(logStream); child.stderr.pipe(logStream)
 * 因此扫描的 `engine.log` 就是用户在 `~/Library/Application Support/IPCheck/logs/` 里
 * 真正能看到的那个文件；另外单独留 stdout.raw / stderr.raw 两份原始流。
 *
 * 绿：真实源码构建的引擎，debug 级别（比产品默认 info 更啰嗦，info 是其子集），
 *     跑完三入口导入 + CRUD + 刷新 + 401/404/400/422/502/超时，扫描必须零命中。
 * 红：把 engine/ 复制到临时目录后注入两处「看起来很像调试代码」的日志
 *     （打印订阅原文、打印节点凭据），重建再跑同一套，扫描必须命中——
 *     用来证明扫描器有牙齿，而不是「什么都没记所以干净」。
 *     产品源码全程只读，脚本前后校验哈希。
 *
 * 用法：node scripts/evidence/capture-m1-log-leak.mjs
 */
import { spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { createServer } from 'node:http'
import { createWriteStream } from 'node:fs'
import {
  cp,
  mkdir,
  mkdtemp,
  readFile,
  readdir,
  rm,
  writeFile,
} from 'node:fs/promises'
import { existsSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import process from 'node:process'

const ROOT = path.resolve(import.meta.dirname, '../..')
const ENGINE_DIR = path.join(ROOT, 'engine')
const EVIDENCE_DIR = path.join(ROOT, 'docs/evidence/m1/log-leak')
const API_SOURCE = path.join(ENGINE_DIR, 'internal/api/subscriptions.go')

const rand = (prefix) => `${prefix}-${Math.random().toString(36).slice(2, 10)}`
// 每条夹具凭据都独立且高熵：只有知道值才能证明「日志里有没有」。
const SECRETS = {
  bearerToken: rand('m1log-bearer'),
  subscriptionToken: rand('m1log-subtoken'),
  ssPassword: rand('m1log-sspass'),
  trojanPassword: rand('m1log-trojanpass'),
  vmessUUID: rand('m1log-vmessuuid'),
}

const checks = []
let failures = 0

function check(name, pass, detail) {
  const ok = Boolean(pass)
  if (!ok) failures += 1
  checks.push({ name, pass: ok, detail })
  console.log(`${ok ? 'PASS' : 'FAIL'}  ${name}${detail ? ` — ${detail}` : ''}`)
}

function b64(value) {
  return Buffer.from(value, 'utf8').toString('base64').replace(/=+$/, '')
}

function sha256(value) {
  return createHash('sha256').update(value).digest('hex')
}

const LINKS = [
  `ss://${b64(`aes-256-gcm:${SECRETS.ssPassword}`)}@hk.example.com:8388#${encodeURIComponent('香港-01')}`,
  `trojan://${SECRETS.trojanPassword}@jp.example.com:443?security=tls#${encodeURIComponent('日本-02')}`,
  `vmess://${b64(
    JSON.stringify({
      v: '2',
      ps: '新加坡-03',
      add: 'sg.example.com',
      port: '8443',
      id: SECRETS.vmessUUID,
      aid: '0',
      net: 'ws',
      tls: 'tls',
      host: 'sg.example.com',
      path: '/ws',
    }),
  )}`,
]
const PAYLOAD = LINKS.join('\n')

/** 本地夹具订阅服务器：只有带对令牌才返回内容，便于证明 refresh 用的是落库原文。 */
function startFixture() {
  const sockets = new Set()
  // 计数用来证明「令牌真的被发出去过」——否则「日志里没有令牌」可能只是因为令牌从没进场。
  const stat = { withToken: 0, withoutToken: 0 }
  const server = createServer((req, res) => {
    const url = new URL(req.url, 'http://127.0.0.1')
    if (url.pathname === '/ok') {
      if (url.searchParams.get('token') !== SECRETS.subscriptionToken) {
        stat.withoutToken += 1
        res.writeHead(401, { 'Content-Type': 'text/plain' })
        res.end('bad token')
        return
      }
      stat.withToken += 1
      res.writeHead(200, { 'Content-Type': 'text/plain; charset=utf-8' })
      res.end(Buffer.from(PAYLOAD, 'utf8').toString('base64'))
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
      // 永不响应：交给引擎自己的 10s 有界超时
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
        base: `http://127.0.0.1:${server.address().port}`,
        stat,
        close: () =>
          new Promise((done) => {
            for (const socket of sockets) socket.destroy()
            server.close(() => done())
          }),
      })
    })
  })
}

async function buildEngine(cwd, out) {
  const child = spawn('go', ['build', '-o', out, './cmd/ipcheck-engine'], {
    cwd,
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  const log = []
  child.stdout.on('data', (chunk) => log.push(chunk.toString()))
  child.stderr.on('data', (chunk) => log.push(chunk.toString()))
  const code = await new Promise((resolve) => child.once('exit', resolve))
  return { code, log: log.join('').trim() }
}

/**
 * 在临时副本里注入两处泄漏。产品源码不参与写入。
 * 两处都刻意写成「调试时会随手加的那一行」：
 *   1. 打印订阅原文（令牌在 query 里）——键名 url 不在 slog 的脱敏名单里；
 *   2. 打印节点凭据——键名 credential 同样不在脱敏名单里。
 */
async function prepareLeakySource(workDir) {
  const target = path.join(workDir, 'engine-leaky')
  await cp(ENGINE_DIR, target, { recursive: true })
  const file = path.join(target, 'internal/api/subscriptions.go')
  const original = await readFile(file, 'utf8')

  const defects = [
    {
      id: 'LOGLEAK-01',
      note: 'URL 导入时把订阅原文写进日志（令牌在 query 里）',
      find: '\t\tbody = fetched\n',
      replace:
        '\t\ts.logger.Info("debug subscription url", "url", displayURL) // LEAK-EVIDENCE\n\t\tbody = fetched\n',
    },
    {
      id: 'LOGLEAK-02',
      note: '解析完成后把节点凭据写进日志',
      find: '\tname := strings.TrimSpace(req.Name)\n',
      replace:
        '\tfor _, node := range nodes {\n\t\ts.logger.Debug("debug node", "credential", node.Credential) // LEAK-EVIDENCE\n\t}\n\tname := strings.TrimSpace(req.Name)\n',
    },
  ]

  let patched = original
  for (const defect of defects) {
    const first = patched.indexOf(defect.find)
    if (first === -1) throw new Error(`注入锚点未命中：${defect.id}`)
    if (patched.indexOf(defect.find, first + 1) !== -1) {
      throw new Error(`注入锚点不唯一：${defect.id}`)
    }
    patched = patched.replace(defect.find, defect.replace)
  }
  await writeFile(file, patched)
  return { dir: target, file: path.relative(ROOT, file), defects, originalSha: sha256(original) }
}

async function waitForHandshake(dataDir, child, startedAt) {
  const handlePath = path.join(dataDir, 'engine.json')
  for (let attempt = 0; attempt < 120; attempt += 1) {
    if (child.exitCode !== null) throw new Error(`引擎提前退出（code=${child.exitCode}）`)
    if (existsSync(handlePath)) {
      const info = JSON.parse(await readFile(handlePath, 'utf8'))
      if (info.startedAt && Date.parse(info.startedAt) >= startedAt - 1000) return info
    }
    await new Promise((resolve) => setTimeout(resolve, 100))
  }
  throw new Error('等待引擎握手文件超时')
}

async function request(base, method, pathname, options = {}) {
  const { body, token = SECRETS.bearerToken } = options
  const response = await fetch(`${base}${pathname}`, {
    method,
    headers: {
      Authorization: `Bearer ${token}`,
      ...(body === undefined ? {} : { 'Content-Type': 'application/json' }),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal: AbortSignal.timeout(30000),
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

function readStream(stream) {
  // pipe 会在源结束时自动 end 目标流，此时 finish 已经发过，再等会挂住。
  if (stream.writableFinished) return Promise.resolve()
  return new Promise((resolve) => {
    stream.once('finish', () => resolve())
    stream.end()
  })
}

/**
 * 跑一遍完整业务链，采三份原始产物。
 * 与产品接线一致：stdout 与 stderr 同时 pipe 进同一个 engine.log。
 */
async function runScenario({ label, binary, workDir, fixture, logLevel }) {
  const dataDir = path.join(workDir, 'data')
  const logsDir = path.join(workDir, 'logs')
  await mkdir(logsDir, { recursive: true })
  const paths = {
    stdout: path.join(workDir, 'stdout.raw'),
    stderr: path.join(workDir, 'stderr.raw'),
    log: path.join(logsDir, 'engine.log'),
  }
  const streams = {
    stdout: createWriteStream(paths.stdout),
    stderr: createWriteStream(paths.stderr),
    log: createWriteStream(paths.log),
  }

  const startedAt = Date.now()
  const child = spawn(binary, [], {
    env: {
      ...process.env,
      IPCHECK_TOKEN: SECRETS.bearerToken,
      IPCHECK_DATA_DIR: dataDir,
      IPCHECK_LOG_LEVEL: logLevel,
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  child.stdout.pipe(streams.stdout)
  child.stderr.pipe(streams.stderr)
  // EngineSupervisor 就是这么接的：两个流都进同一个日志文件
  child.stdout.on('data', (chunk) => streams.log.write(chunk))
  child.stderr.on('data', (chunk) => streams.log.write(chunk))

  const responses = []
  const record = (name, result) => {
    responses.push({ name, status: result.status, json: result.json, text: result.text })
    return result
  }

  try {
    const info = await waitForHandshake(dataDir, child, startedAt)
    const base = info.baseUrl

    record('healthz', await request(base, 'GET', '/healthz'))
    record('meta', await request(base, 'GET', '/api/v1/meta'))
    record(
      'meta-401',
      await request(base, 'GET', '/api/v1/meta', { token: `${SECRETS.bearerToken}-wrong` }),
    )

    const byUrl = record(
      'import-url',
      await request(base, 'POST', '/api/v1/subscriptions', {
        body: {
          kind: 'url',
          name: '夹具订阅',
          url: `${fixture.base}/ok?token=${SECRETS.subscriptionToken}`,
        },
      }),
    )
    record(
      'import-paste',
      await request(base, 'POST', '/api/v1/subscriptions', {
        body: { kind: 'paste', name: '粘贴订阅', content: PAYLOAD },
      }),
    )
    record(
      'import-file',
      await request(base, 'POST', '/api/v1/subscriptions', {
        body: { kind: 'file', name: '本地文件', content: PAYLOAD },
      }),
    )

    const subscriptionId = byUrl.json?.subscription?.id
    record('subscriptions', await request(base, 'GET', '/api/v1/subscriptions'))
    const nodes = record('nodes', await request(base, 'GET', '/api/v1/nodes?limit=50'))
    const firstNodeId = nodes.json?.items?.[0]?.id
    record('node-detail', await request(base, 'GET', `/api/v1/nodes/${firstNodeId}`))
    record('node-missing', await request(base, 'GET', '/api/v1/nodes/does-not-exist'))
    record('node-search', await request(base, 'GET', '/api/v1/nodes?query=hk&protocol=ss'))
    record('refresh', await request(base, 'POST', `/api/v1/subscriptions/${subscriptionId}/refresh`))
    record('rename', await request(base, 'PATCH', `/api/v1/subscriptions/${subscriptionId}`, {
      body: { name: '改名后的订阅' },
    }))
    record('upstream-500', await request(base, 'POST', '/api/v1/subscriptions', {
      body: { kind: 'url', url: `${fixture.base}/error` },
    }))
    record('clash', await request(base, 'POST', '/api/v1/subscriptions', {
      body: { kind: 'url', url: `${fixture.base}/clash` },
    }))
    record('embedded-credential', await request(base, 'POST', '/api/v1/subscriptions', {
      body: { kind: 'url', url: `${fixture.base.replace('http://', 'http://user:pass@')}/ok` },
    }))
    record('malformed', await request(base, 'POST', '/api/v1/subscriptions', {
      body: { kind: 'paste', content: 'not base64 not a link' },
    }))
    record('slow-timeout', await request(base, 'POST', '/api/v1/subscriptions', {
      body: { kind: 'url', url: `${fixture.base}/slow` },
    }))
    record('delete', await request(base, 'DELETE', `/api/v1/subscriptions/${subscriptionId}`))

    try {
      await request(base, 'POST', '/internal/shutdown')
    } catch {
      // 引擎可能在响应前就开始退出
    }
  } finally {
    const exited = await new Promise((resolve) => {
      const timer = setTimeout(() => resolve(false), 10000)
      child.once('close', () => {
        clearTimeout(timer)
        resolve(true)
      })
    })
    if (!exited) {
      child.kill('SIGKILL')
      await new Promise((resolve) => child.once('close', resolve))
    }
    await Promise.all([readStream(streams.stdout), readStream(streams.stderr), readStream(streams.log)])
  }

  const extraLogFiles = (await readdir(logsDir)).filter((name) => name !== 'engine.log')
  const targets = [
    { name: 'stdout.raw', text: await readFile(paths.stdout, 'utf8') },
    { name: 'stderr.raw', text: await readFile(paths.stderr, 'utf8') },
    { name: 'engine.log', text: await readFile(paths.log, 'utf8') },
  ]
  for (const name of extraLogFiles) {
    targets.push({ name: `logs/${name}`, text: await readFile(path.join(logsDir, name), 'utf8') })
  }

  return { label, logLevel, paths, extraLogFiles, targets, responses, exitCode: child.exitCode }
}

/** 逐条凭据做子串扫描；命中就说明日志里真的出现了那个值。 */
function scanSecrets(targets) {
  const hits = []
  for (const target of targets) {
    for (const [name, secret] of Object.entries(SECRETS)) {
      const index = target.text.indexOf(secret)
      if (index !== -1) {
        hits.push({
          target: target.name,
          secret: name,
          offset: index,
          excerpt: target.text.slice(Math.max(0, index - 60), index + secret.length + 20),
        })
      }
    }
  }
  return hits
}

/**
 * 结构性检查：即使换了别的凭据，这些形态出现在日志里也说明有泄漏。
 * 与具体夹具值无关，可复用于回归。
 */
const STRUCTURAL_PATTERNS = [
  { id: 'ss-uri', pattern: /ss:\/\/[A-Za-z0-9+/=_-]{4,}/ },
  { id: 'trojan-uri', pattern: /trojan:\/\/[^\s"']{4,}/ },
  { id: 'vmess-uri', pattern: /vmess:\/\/[A-Za-z0-9+/=_-]{4,}/ },
  { id: 'url-token', pattern: /[?&]token=(?!\*\*\*)[A-Za-z0-9._-]{4,}/ },
  { id: 'bearer-header', pattern: /Bearer\s+(?!<REDACTED>|\*\*\*)[A-Za-z0-9._-]{8,}/ },
  { id: 'credential-value', pattern: /"(credential|password|secret)"\s*:\s*"(?!<REDACTED>|\*\*\*)[^"]{4,}"/ },
]

function scanStructure(targets) {
  const hits = []
  for (const target of targets) {
    for (const rule of STRUCTURAL_PATTERNS) {
      const match = rule.pattern.exec(target.text)
      if (match) {
        hits.push({
          target: target.name,
          rule: rule.id,
          excerpt: target.text.slice(Math.max(0, match.index - 60), match.index + match[0].length + 20),
        })
      }
    }
  }
  return hits
}

function collectStats(targets, responses) {
  const log = targets.find((item) => item.name === 'engine.log')?.text ?? ''
  const lines = log.split('\n').filter((line) => line.trim() !== '')
  const requestLines = lines.filter((line) => line.includes('"msg":"http request"'))
  const statuses = new Set()
  for (const line of requestLines) {
    const match = /"status":(\d+)/.exec(line)
    if (match) statuses.add(Number(match[1]))
  }
  return {
    lineCount: lines.length,
    requestLines: requestLines.length,
    statuses: [...statuses].sort((a, b) => a - b),
    pathsLogged: [...new Set(
      requestLines
        .map((line) => /"path":"([^"]+)"/.exec(line)?.[1])
        .filter((value) => typeof value === 'string'),
    )].sort(),
    hasListening: lines.some((line) => line.includes('"msg":"engine listening"')),
    hasShutdown: lines.some((line) => line.includes('"msg":"shutting down"') || line.includes('"msg":"signal received"')),
    responseStatuses: responses.map((item) => item.status),
  }
}

async function archiveRun(prefix, run) {
  const dir = path.join(EVIDENCE_DIR, prefix)
  await mkdir(dir, { recursive: true })
  for (const target of run.targets) {
    const name = target.name.startsWith('logs/') ? target.name.replace('logs/', 'logs-') : target.name
    await writeFile(path.join(dir, name), target.text)
  }
  const handshake = path.join(path.dirname(run.paths.log), '..', 'data', 'engine.json')
  if (existsSync(handshake)) {
    await writeFile(path.join(dir, 'engine.json'), await readFile(handshake))
  }
  return dir
}

async function main() {
  await mkdir(EVIDENCE_DIR, { recursive: true })
  const sourceBefore = sha256(await readFile(API_SOURCE))
  const workDir = await mkdtemp(path.join(tmpdir(), 'ipcheck-m1log-'))

  const binary = path.join(workDir, 'ipcheck-engine')
  const built = await buildEngine(ENGINE_DIR, binary)
  check('从产品源码构建引擎（绿样本）', built.code === 0, built.log.slice(0, 300) || binary)

  const leaky = await prepareLeakySource(workDir)
  const leakyBinary = path.join(workDir, 'ipcheck-engine-leaky')
  const builtLeaky = await buildEngine(leaky.dir, leakyBinary)
  check('从临时副本构建注入版引擎（红样本）', builtLeaky.code === 0, builtLeaky.log.slice(0, 300) || leakyBinary)

  const fixture = await startFixture()
  let green = null
  let red = null
  let greenFixtureCalls = { withToken: 0, withoutToken: 0 }
  try {
    green = await runScenario({
      label: 'green',
      binary,
      workDir: path.join(workDir, 'green'),
      fixture,
      logLevel: 'debug',
    })
    greenFixtureCalls = { ...fixture.stat }
    red = await runScenario({
      label: 'red',
      binary: leakyBinary,
      workDir: path.join(workDir, 'red'),
      fixture,
      logLevel: 'debug',
    })
  } finally {
    await fixture.close()
  }

  for (const run of [green, red]) {
    if (!run) throw new Error('采集未完成：缺少一份样本')
  }

  const greenSecrets = scanSecrets(green.targets)
  const greenStructure = scanStructure(green.targets)
  const redSecrets = scanSecrets(red.targets)
  const redStructure = scanStructure(red.targets)
  const greenStats = collectStats(green.targets, green.responses)
  const redStats = collectStats(red.targets, red.responses)

  const greenArchived = await archiveRun('green', green)
  const redArchived = await archiveRun('red', red)

  // ---- 绿：必须干净 ----
  check(
    '绿样本：引擎 stdout/stderr/日志文件中没有任何夹具凭据',
    greenSecrets.length === 0,
    greenSecrets.length === 0
      ? `扫描 ${green.targets.length} 份产物 × ${Object.keys(SECRETS).length} 条凭据`
      : JSON.stringify(greenSecrets.map((hit) => `${hit.target}:${hit.secret}`)),
  )
  check(
    '绿样本：日志中没有任何 URI / token= / Bearer / credential 形态',
    greenStructure.length === 0,
    greenStructure.length === 0
      ? `${STRUCTURAL_PATTERNS.length} 条结构规则全过`
      : JSON.stringify(greenStructure.map((hit) => `${hit.target}:${hit.rule}`)),
  )
  check(
    '绿样本：日志非空且覆盖真实请求（不是「没记东西」）',
    greenStats.lineCount >= 10 && greenStats.requestLines >= 15,
    `${greenStats.lineCount} 行，其中 http request ${greenStats.requestLines} 条`,
  )
  check(
    '绿样本：日志覆盖 M1 全部关键路径',
    ['/api/v1/subscriptions', '/api/v1/nodes', '/internal/shutdown'].every((item) =>
      greenStats.pathsLogged.some((logged) => logged.startsWith(item)),
    ),
    greenStats.pathsLogged.join(' '),
  )
  check(
    '绿样本：错误路径也进了日志（401/400/404/422/502 均有）',
    [401, 400, 404, 422, 502].every((code) => greenStats.statuses.includes(code)),
    `status=${greenStats.statuses.join(',')}`,
  )
  check(
    '绿样本：引擎启动与退出都有记录',
    greenStats.hasListening && greenStats.hasShutdown,
    `listening=${greenStats.hasListening} shutdown=${greenStats.hasShutdown}`,
  )
  check(
    '绿样本：进程正常退出',
    green.exitCode === 0,
    `exit=${green.exitCode}`,
  )
  check(
    '绿样本：logs 目录下只有 engine.log（没有旁路日志文件）',
    green.extraLogFiles.length === 0,
    green.extraLogFiles.join(',') || 'engine.log',
  )
  // 非空洞性的关键一步：同一次运行里，秘密确实被发出去过、也确实出现在响应里（脱敏后），
  // 只有这样才能说「日志干净」是扫到了东西之后的结论。
  check(
    '绿样本：夹具真的收到了带令牌的请求（导入 + 刷新各一次）',
    greenFixtureCalls.withToken >= 2,
    `带令牌=${greenFixtureCalls.withToken} 无令牌=${greenFixtureCalls.withoutToken}`,
  )
  const urlImport = green.responses.find((item) => item.name === 'import-url')
  check(
    '绿样本：导入响应只保留来源和路径占位符',
    urlImport?.json?.subscription?.url === `${fixture.base}/***` &&
      urlImport?.json?.source?.url === `${fixture.base}/***` &&
      !urlImport.text.includes(SECRETS.subscriptionToken),
    `status=${urlImport?.status} url=${urlImport?.json?.subscription?.url ?? ''}`,
  )

  // ---- 红：扫描器必须抓到 ----
  const redSecretKinds = new Set(redSecrets.map((hit) => hit.secret))
  check(
    '红样本：注入泄漏后扫描命中（证明扫描器有效，不是假绿）',
    redSecrets.length >= 2,
    redSecrets.map((hit) => `${hit.target}:${hit.secret}`).join(' ') || '零命中',
  )
  check(
    '红样本：两类注入都被抓到（订阅原文 + 节点凭据）',
    redSecretKinds.has('subscriptionToken') &&
      (redSecretKinds.has('ssPassword') ||
        redSecretKinds.has('trojanPassword') ||
        redSecretKinds.has('vmessUUID')),
    [...redSecretKinds].join(','),
  )
  check(
    '红样本：结构规则同样命中（与具体凭据值无关）',
    redStructure.length >= 1,
    redStructure.map((hit) => `${hit.target}:${hit.rule}`).join(' ') || '零命中',
  )
  check(
    '红样本：泄漏只出现在注入版引擎，产品源码全程未被写入',
    sha256(await readFile(API_SOURCE)) === sourceBefore,
    `sha256=${sourceBefore.slice(0, 12)}…`,
  )

  const summary = {
    task: 'M1 日志泄漏取证（引擎 stdout/stderr + 日志文件）',
    generatedAt: new Date().toISOString(),
    productSourceSha256: sourceBefore,
    productSourceUntouched: sha256(await readFile(API_SOURCE)) === sourceBefore,
    injection: {
      target: leaky.file,
      defects: leaky.defects.map((defect) => ({
        id: defect.id,
        note: defect.note,
        find: defect.find,
        replace: defect.replace,
      })),
      note: '只写临时副本；产品 engine/ 目录只读',
    },
    secrets: Object.keys(SECRETS),
    runs: {
      green: { ...greenStats, fixtureCalls: greenFixtureCalls, secrets: greenSecrets.length, structure: greenStructure.length, archived: path.relative(ROOT, greenArchived) },
      red: { ...redStats, secrets: redSecrets.length, structure: redStructure.length, archived: path.relative(ROOT, redArchived) },
    },
    checks,
    passed: checks.filter((item) => item.pass).length,
    failed: failures,
  }
  await writeFile(path.join(EVIDENCE_DIR, 'summary.json'), `${JSON.stringify(summary, null, 2)}\n`)

  const lines = [
    '# M1 日志泄漏取证（引擎 stdout / stderr / 日志文件）',
    '',
    `- 生成时间：${summary.generatedAt}`,
    `- 结果：${summary.passed}/${checks.length} 通过，失败 ${failures}`,
    `- 扫描对象：stdout.raw、stderr.raw、engine.log（与 EngineSupervisor 同一条 pipe 路径）`,
    `- 扫描凭据：${Object.keys(SECRETS).join('、')}（每轮随机生成，不落盘明文）`,
    `- 绿样本日志级别 debug（产品默认 info 是其子集）；红样本在临时副本注入 ${leaky.defects.length} 处泄漏后重建`,
    `- 产品源码：${sourceBefore.slice(0, 16)}…（脚本前后一致，未被写入）`,
    '',
    '| 用例 | 结果 | 证据 |',
    '| --- | --- | --- |',
    ...checks.map(
      (item) =>
        `| ${item.name} | ${item.pass ? 'PASS' : 'FAIL'} | ${String(item.detail ?? '').replaceAll('|', '\\|')} |`,
    ),
    '',
    `原始产物：\`${path.relative(ROOT, greenArchived)}/\`、\`${path.relative(ROOT, redArchived)}/\``,
    '',
  ]
  await writeFile(path.join(EVIDENCE_DIR, 'summary.md'), `${lines.join('\n')}\n`)

  await rm(workDir, { recursive: true, force: true })

  console.log(`\n${summary.passed}/${checks.length} 通过，失败 ${failures}`)
  return failures === 0 ? 0 : 1
}

main()
  .then((code) => {
    process.exitCode = code
  })
  .catch((error) => {
    console.error('日志泄漏取证执行失败：', error)
    process.exitCode = 1
  })
