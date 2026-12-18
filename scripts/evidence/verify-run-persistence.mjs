// 运行结果持久化核查（托盘退出专项 attempt2 / rework1，监督核实点）：
// PRD 声称「已完成结果退出重启后保留」。按真实行为验证，不做静态推断：
//   1. 真实引擎（生产二进制）+ 一次性数据目录；
//   2. paste 导入本机节点 → 真起一次检查 → 等 done；
//   3. GET /api/v1/runs 记录任务与结果（快照 A）；
//   4. SIGTERM 优雅停机 → 同一数据目录重启引擎；
//   5. GET /api/v1/runs 再记一次（快照 B）；
//   6. persisted = B 里是否还有 A 的 runId。结果如实写 JSON，不修饰。
//
// 用法：node scripts/evidence/verify-run-persistence.mjs [输出路径]
import { spawn } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { engineArtifactPath } from '../lib/target.mjs'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..')
const engineBinary = engineArtifactPath(root, process.platform, process.arch)
if (!existsSync(engineBinary)) {
  console.error('[persist] 缺少引擎构建产物，请先 pnpm build:engine')
  process.exit(1)
}

const outPath = process.argv[2] ?? path.join(root, 'docs', 'evidence', 'tray-exit', 'run-persistence.json')
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms))
const token = 'persist-check-token'

function spawnEngine(dataDir) {
  const child = spawn(engineBinary, [], {
    env: {
      ...process.env,
      IPCHECK_DATA_DIR: dataDir,
      IPCHECK_TOKEN: token,
      IPCHECK_LOG_LEVEL: 'warn',
    },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  child.stderr.on('data', () => {})
  child.stdout.on('data', () => {})
  return child
}

async function waitForHandshake(dataDir, child, timeoutMs = 15_000) {
  const handshakePath = path.join(dataDir, 'engine.json')
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if (child.exitCode !== null) throw new Error(`引擎提前退出 code=${child.exitCode}`)
    try {
      const info = JSON.parse(readFileSync(handshakePath, 'utf8'))
      if (info.pid === child.pid && typeof info.port === 'number') {
        return { baseUrl: `http://127.0.0.1:${info.port}`, pid: info.pid }
      }
    } catch {
      // 还没写出，继续
    }
    await wait(100)
  }
  throw new Error('握手超时')
}

async function api(baseUrl, method, urlPath, body) {
  const response = await fetch(`${baseUrl}${urlPath}`, {
    method,
    headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal: AbortSignal.timeout(8000),
  })
  const text = await response.text()
  let payload = null
  try {
    payload = JSON.parse(text)
  } catch {
    payload = text.slice(0, 200)
  }
  return { status: response.status, ok: response.ok, payload }
}

function nodeLink(index) {
  const credential = Buffer.from(`aes-256-gcm:persist-${index}`, 'utf8').toString('base64')
  return `ss://${credential}@127.0.0.1:${21000 + index}#persist-${index}`
}

async function collectPhase(dataDir, label) {
  const child = spawnEngine(dataDir)
  const { baseUrl } = await waitForHandshake(dataDir, child)
  // 等健康
  const healthDeadline = Date.now() + 8000
  while (Date.now() < healthDeadline) {
    const health = await api(baseUrl, 'GET', '/healthz')
    if (health.ok) break
    await wait(150)
  }

  let runIdsBefore = []
  let seededNodes = 0
  let startedRun = ''
  if (label === 'before') {
    const content = Array.from({ length: 3 }, (_, index) => nodeLink(index)).join('\n')
    const imported = await api(baseUrl, 'POST', '/api/v1/subscriptions', {
      kind: 'paste',
      name: 'persist-check',
      content,
    })
    seededNodes = imported.payload?.imported ?? 0
    const nodesPage = await api(baseUrl, 'GET', '/api/v1/nodes?limit=200&offset=0')
    const ids = (nodesPage.payload?.items ?? []).map((item) => item.id).filter(Boolean)
    if (ids.length === 0) throw new Error('没有节点可检查')
    const run = await api(baseUrl, 'POST', '/api/v1/runs', { nodeIds: ids, speedTest: false })
    if (!run.ok) throw new Error(`起检查失败 HTTP ${run.status}`)
    startedRun = run.payload?.id ?? ''
    // 等 done（本机无内核，任务亚秒级；上限 15 秒兜底）
    const doneDeadline = Date.now() + 15_000
    while (Date.now() < doneDeadline) {
      const job = await api(baseUrl, 'GET', `/api/v1/runs/${startedRun}`)
      if (job.payload?.status && job.payload.status !== 'running') break
      await wait(120)
    }
  }

  // 终态等待（重启前后两阶段都等任务离开 running，保证可比）
  const settleDeadline = Date.now() + 10_000
  while (Date.now() < settleDeadline) {
    const runs = await api(baseUrl, 'GET', '/api/v1/runs')
    const items = runs.payload?.items ?? []
    if (!items.some((item) => item.status === 'running')) break
    await wait(150)
  }

  const runs = await api(baseUrl, 'GET', '/api/v1/runs')
  runIdsBefore = (runs.payload?.items ?? []).map((item) => item.id)
  const detail = startedRun ? await api(baseUrl, 'GET', `/api/v1/runs/${startedRun}`) : null

  // SIGTERM 优雅停机（生产信号路径）
  child.kill('SIGTERM')
  const exitDeadline = Date.now() + 12_000
  while (child.exitCode === null && child.signalCode === null && Date.now() < exitDeadline) {
    await wait(100)
  }
  const exited = child.exitCode !== null || child.signalCode !== null

  return {
    label,
    seededNodes,
    startedRun,
    runIds: runIdsBefore,
    runCount: runIdsBefore.length,
    detailStatus: detail?.payload?.status ?? null,
    detailCompleted: detail?.payload?.completed ?? null,
    exitedCleanly: exited,
    baseUrl,
  }
}

const result = {
  generatedAt: new Date().toISOString(),
  engine: engineBinary,
  claim: 'PRD：已完成结果退出重启后保留',
  method: '真实引擎两起两停：起→导入→检查→done→记录→SIGTERM→重启→再记录→对比',
}

const dataDir = mkdtempSync(path.join(tmpdir(), 'ipcheck-persist-'))
try {
  const before = await collectPhase(dataDir, 'before')
  const after = await collectPhase(dataDir, 'after')
  const persistedRunIds = before.runIds.filter((id) => after.runIds.includes(id))
  result.before = before
  result.after = { ...after, baseUrl: '(重启后)' }
  result.persistedRunIds = persistedRunIds
  result.persisted = persistedRunIds.length > 0
  result.conclusion = result.persisted
    ? '重启后任务与结果仍在：PRD 声称成立'
    : '重启后 /api/v1/runs 为空：检查任务与结果只在内存（Runner maxRetainedJobs），退出即丢——PRD 声称当前不成立，如实记录为缺口'
} finally {
  try {
    rmSync(dataDir, { recursive: true, force: true })
  } catch {
    // 清理失败不影响结论
  }
}

mkdirSync(path.dirname(outPath), { recursive: true })
writeFileSync(outPath, `${JSON.stringify(result, null, 2)}\n`)
console.log(`[persist] persisted=${result.persisted} before=${result.before?.runCount} after=${result.after?.runCount}`)
console.log(`[persist] ${result.conclusion}`)
console.log(`[persist] 报告：${outPath}`)
process.exit(0)
