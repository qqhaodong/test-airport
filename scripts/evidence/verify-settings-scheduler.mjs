// 设置调度与备份核查（设置调度与备份专项，监督核实点）：
// 全部按真实行为验证，不做静态推断。真实引擎（生产二进制）+ 一次性数据目录：
//   1. PUT /api/v1/settings 写入自定义端点与超时 → GET 确认已保存；
//   2. paste 导入 201 个节点（越过 ListNodes 的 200 钳制线）；
//   3. 连续 101 次 POST /api/v1/exports 造 101 条导出记录（越过 100 钳制线）；
//   4. GET /api/v1/backup：断言 nodes=201、exports=101（备份不再截断），
//      并断言备份 JSON 不含节点凭据、导出记录不含配置正文（排除项仍成立）；
//   5. 创建 cron=`* * * * *` 的「全部节点」定时任务 → **等真实到期触发**
//      （脚本不调用 /run，不伪造 run-now）→ 轮询 lastRunId 出现 →
//      GET /api/v1/runs/{lastRunId} 断言 total=201（调度全量读取不再截断）；
//   6. SIGTERM 优雅停机 → 同一数据目录重启 → 设置与调度状态（含 lastRunId）仍在；
//      重启后再次做监听安全核查（此前只查重启前，官方审查指出证据不闭合）。
//
// 进程纪律（attempt3/rework2，官方审查 + 监督方复现）：
//   - 本脚本启动的每个引擎子进程都登记在 children 集合；**任何**退出路径
//     （正常结束、异常、健康检查超时、SIGINT/SIGTERM）都必须先回收子进程
//     再退出——此前故障注入显示引擎 500 后脚本退出而子进程残留（pid 69390）。
//   - lsof 不可用或没有 LISTEN 套接字时监听核查记为 **失败**（fail-closed），
//     不得把「没查到」当「没监听」。
//
// 边界（如实记录，不夸大覆盖）：
//   - 忙时排队（409/ErrBusy 债务保留）、错过触发的合并窗口（misfire，上限 512）、
//     重启后 pending 触发续跑：由 Go 调度器测试覆盖（scheduler 包
//     TestBusyQueueKeepsTriggerPending / TestPendingTriggerSurvivesRestartWhileQueueBusy /
//     TestMisfireMergesMultipleOccurrencesIntoOneRun / TestSchedulerResumesFromPersistedStateAfterRestart
//     / TestMisfireCapClampsNextRunIntoFuture）。真实引擎里节点无内核时亚秒级失败，
//     无法经 API 稳定构造「队列正忙」窗口，故本脚本不复现忙时路径；
//     上述测试的断言源码与完整 -v 输出存档于 docs/evidence/settings-scheduler/。
//   - 缓存有效期（ipCacheDays/torListHours）已接入运行时消费（internal/ippic）；
//     安全（LANAccess=true 保存被拒绝）在脚本里做运行时核查（保存 400 + 只听回环）。
//   - 退出判定：exitCode===0 才算干净退出；被信号终止或非零退出码如实记录为异常停机。
//
// 用法：node scripts/evidence/verify-settings-scheduler.mjs [输出路径]
// 故障注入：IPCHECK_ENGINE_BIN=<假引擎>（scripts/evidence/fault-inject-check.mjs 使用）
import { execFileSync, spawn } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { engineArtifactPath } from '../lib/target.mjs'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..')
const engineBinary = process.env.IPCHECK_ENGINE_BIN ?? engineArtifactPath(root, process.platform, process.arch)
if (!existsSync(engineBinary)) {
  console.error('[settings-sched] 缺少引擎构建产物，请先 pnpm build:engine')
  process.exit(1)
}

const outPath = process.argv[2] ?? path.join(root, 'docs', 'evidence', 'settings-scheduler', 'verify-settings-scheduler.json')
const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms))
const token = 'settings-sched-token'

// ---------- 子进程登记与回收（任何退出路径都必须走） ----------
const children = new Set()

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
  children.add(child)
  child.once('exit', () => children.delete(child))
  return child
}

async function killAllChildren() {
  for (const child of children) {
    try { child.kill('SIGTERM') } catch { /* 已退出 */ }
  }
  await wait(500)
  for (const child of children) {
    try { child.kill('SIGKILL') } catch { /* 已退出 */ }
  }
}

let exiting = false
async function cleanupAndExit(code, reason) {
  if (exiting) return
  exiting = true
  if (reason) console.error(`[settings-sched] ${reason}`)
  await killAllChildren()
  process.exit(code)
}

process.on('uncaughtException', (error) => {
  void cleanupAndExit(1, `未捕获异常，回收子进程后退出: ${error?.stack ?? error}`)
})
process.on('unhandledRejection', (reason) => {
  void cleanupAndExit(1, `未处理的 Promise 拒绝，回收子进程后退出: ${reason?.stack ?? reason}`)
})
process.on('SIGINT', () => { void cleanupAndExit(130, 'SIGINT：回收子进程后退出') })
process.on('SIGTERM', () => { void cleanupAndExit(143, 'SIGTERM：回收子进程后退出') })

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
    signal: AbortSignal.timeout(15_000),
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
  const credential = Buffer.from(`aes-256-gcm:sched-${index}`, 'utf8').toString('base64')
  return `ss://${credential}@127.0.0.1:${21000 + index}#sched-${index}`
}

async function waitForExit(child, timeoutMs = 12_000) {
  child.kill('SIGTERM')
  const deadline = Date.now() + timeoutMs
  while (child.exitCode === null && child.signalCode === null && Date.now() < deadline) {
    await wait(100)
  }
  // 退出判定（attempt2/rework1）：只有 **exitCode === 0** 才算干净退出。
  // 被信号杀死（signalCode 非空）或非零退出码都是异常停机，不能把「进程没了」
  // 一律当干净退出——那会把 SIGKILL 误报成优雅停机。
  const exitCode = child.exitCode
  const signalCode = child.signalCode
  return { clean: exitCode === 0, exitCode, signalCode }
}

// 安全运行时核查（fail-closed，attempt3/rework2）：引擎 LISTEN 的每个套接字
// 都必须只绑 127.0.0.1。lsof 不可用或没有 LISTEN 套接字一律记为**失败**——
// 「没查到」不等于「没监听」，把检查不到当通过会让安全核查形同虚设。
function assertLoopbackOnly(pid) {
  let output = ''
  try {
    output = execFileSync('lsof', ['-nP', '-iTCP', '-sTCP:LISTEN', '-a', '-p', String(pid)], {
      encoding: 'utf8', timeout: 8000,
    })
  } catch (error) {
    return { checked: false, ok: false, reason: `lsof 不可用: ${error.message}` }
  }
  const lines = output.split('\n').filter((line) => line.includes('LISTEN'))
  if (lines.length === 0) {
    return { checked: false, ok: false, reason: '未找到 LISTEN 套接字（进程未监听或 lsof 过滤无结果）' }
  }
  const nonLoopback = lines.filter((line) => !line.includes('127.0.0.1'))
  return {
    checked: true,
    ok: nonLoopback.length === 0,
    listeners: lines.length,
    loopbackOnly: nonLoopback.length === 0,
    nonLoopback,
  }
}

async function waitHealthy(baseUrl, timeoutMs = 8000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    try {
      const health = await api(baseUrl, 'GET', '/healthz')
      if (health.ok) return
    } catch {
      // 还没起来，继续
    }
    await wait(150)
  }
  throw new Error('健康检查超时：引擎未在时限内就绪')
}

const result = {
  generatedAt: new Date().toISOString(),
  engine: engineBinary,
  claim: '备份与全节点调度不得被 UI 分页钳制截断；设置持久化重启后实际生效',
  method: '真实引擎：201 节点 + 101 导出记录 → GET /backup 计数；cron=* * * * * 真实到期触发 → run total=201；SIGTERM 重启 → 设置与调度状态仍在 + 重启后监听复查',
}

let exitCode = 1
const dataDir = mkdtempSync(path.join(tmpdir(), 'ipcheck-settings-sched-'))
try {
  // ---------- 阶段 1：造数据 + 备份计数 + 真实到期触发 ----------
  const child1 = spawnEngine(dataDir)
  const { baseUrl, pid } = await waitForHandshake(dataDir, child1)
  await waitHealthy(baseUrl)

  // 1) 写入并读回自定义设置
  const savedSettings = {
    run: {
      mihomoPath: '/opt/homebrew/bin/mihomo',
      testPort: 17890,
      listenPortStart: 20001,
      nodeConcurrency: 12,
      connectTimeout: 9,
      requestTimeout: 45,
    },
    endpoints: {
      google: 'https://restart-a.example/generate_204',
      chatgpt: 'https://restart-b.example/models',
      claude: 'https://restart-c.example/organizations',
      gemini: 'https://restart-d.example/v1beta/models',
      speedTest: 'https://restart-e.example/down',
    },
    scoring: { aiMax: 40, latencyMax: 25, purityMax: 25, speedMax: 10 },
    data: { ipCacheDays: 7, torListHours: 24 },
    security: { lanAccess: false },
  }
  const put = await api(baseUrl, 'PUT', '/api/v1/settings', savedSettings)
  if (!put.ok) throw new Error(`写设置失败 HTTP ${put.status}: ${JSON.stringify(put.payload).slice(0, 200)}`)
  const got = await api(baseUrl, 'GET', '/api/v1/settings')
  const savedEndpoints = got.payload?.settings?.endpoints ?? {}
  result.settingsSaved = savedEndpoints.chatgpt === savedSettings.endpoints.chatgpt
    && savedEndpoints.google === savedSettings.endpoints.google
    && got.payload?.settings?.run?.requestTimeout === 45

  // 2) 201 节点（一个订阅整包导入）
  const content = Array.from({ length: 201 }, (_, index) => nodeLink(index)).join('\n')
  const imported = await api(baseUrl, 'POST', '/api/v1/subscriptions', { kind: 'paste', name: 'settings-sched', content })
  result.nodesSeeded = imported.payload?.imported ?? 0

  const nodesPage = await api(baseUrl, 'GET', '/api/v1/nodes?limit=500&offset=0')
  const nodeIds = (nodesPage.payload?.items ?? []).map((item) => item.id).filter(Boolean)
  if (nodeIds.length === 0) throw new Error('没有节点可导出')

  // 3) 101 条导出记录（占位凭据，1 节点/条，真实 API 路径）
  let exportCreated = 0
  for (let i = 0; i < 101; i++) {
    const one = await api(baseUrl, 'POST', '/api/v1/exports', {
      draft: { template: 'minimal', placeholder: true, nodeIds: [nodeIds[i % nodeIds.length]] },
    })
    if (one.ok) exportCreated++
  }
  result.exportRecordsCreated = exportCreated

  // 4) 备份计数 + 排除项核查
  const backup = await api(baseUrl, 'GET', '/api/v1/backup')
  const backupNodes = backup.payload?.nodes?.length ?? 0
  const backupExports = backup.payload?.exports?.length ?? 0
  result.backupNodes = backupNodes
  result.backupExports = backupExports
  const backupText = JSON.stringify(backup.payload)
  const credentialSample = Buffer.from('aes-256-gcm:sched-0', 'utf8').toString('base64')
  result.backupExcludesCredentials = !backupText.includes(credentialSample) && !backupText.includes('aes-256-gcm:')
  result.backupExcludesExportBodies = !backupText.includes('proxies:') && !(backup.payload?.exports ?? []).some((item) => typeof item.content === 'string')
  result.backupNodesComplete = backupNodes === 201
  result.backupExportsComplete = backupExports === 101

  // 5) 真实到期触发：只创建任务，绝不调用 /run。
  const schedule = await api(baseUrl, 'POST', '/api/v1/schedules', {
    name: '全量定时核查',
    cron: '* * * * *',
    checkItems: ['ai'],
    scope: 'all',
  })
  if (schedule.status !== 201) throw new Error(`创建任务失败 HTTP ${schedule.status}: ${JSON.stringify(schedule.payload).slice(0, 200)}`)
  const scheduleId = schedule.payload?.id ?? ''
  result.scheduleNextRunAt = schedule.payload?.nextRunAt ?? null

  const triggerDeadline = Date.now() + 100_000 // 调度器生产 tick=15s + 分钟边界 + 余量
  let lastRunId = ''
  let lastStatus = ''
  let triggered = false
  while (Date.now() < triggerDeadline) {
    const list = await api(baseUrl, 'GET', '/api/v1/schedules')
    const item = (list.payload?.items ?? []).find((entry) => entry.id === scheduleId)
    if (item && item.lastRunId) {
      triggered = true
      lastRunId = item.lastRunId
      lastStatus = item.lastStatus ?? ''
      break
    }
    await wait(500)
  }
  result.scheduleTriggeredByRealCron = triggered
  result.scheduleLastStatus = lastStatus
  let scheduledRunTotal = null
  if (triggered) {
    const run = await api(baseUrl, 'GET', `/api/v1/runs/${lastRunId}`)
    scheduledRunTotal = run.payload?.total ?? null
  }
  result.scheduledRunTotal = scheduledRunTotal
  result.scheduledRunComplete = scheduledRunTotal === 201

  // 6) 安全运行时核查（重启前）：只听回环 + LANAccess=true 保存被拒绝。
  result.loopbackOnly = assertLoopbackOnly(pid)
  const lanAttempt = await api(baseUrl, 'PUT', '/api/v1/settings', { ...savedSettings, security: { lanAccess: true } })
  result.lanAccessRejected = lanAttempt.status === 400

  // 7) SIGTERM 优雅停机（exitCode===0 才算干净）
  const firstExit = await waitForExit(child1)
  result.firstExit = firstExit
  result.firstExitClean = firstExit.clean

  // ---------- 阶段 2：重启后设置与调度状态仍在 + 监听安全复查 ----------
  const child2 = spawnEngine(dataDir)
  const { baseUrl: baseUrl2, pid: pid2 } = await waitForHandshake(dataDir, child2)
  await waitHealthy(baseUrl2)
  const got2 = await api(baseUrl2, 'GET', '/api/v1/settings')
  const endpoints2 = got2.payload?.settings?.endpoints ?? {}
  result.settingsPersistedAfterRestart = endpoints2.chatgpt === savedSettings.endpoints.chatgpt
    && endpoints2.google === savedSettings.endpoints.google
    && got2.payload?.settings?.run?.requestTimeout === 45

  const list2 = await api(baseUrl2, 'GET', '/api/v1/schedules')
  const item2 = (list2.payload?.items ?? []).find((entry) => entry.id === scheduleId)
  result.schedulePersistedAfterRestart = Boolean(item2)
  result.scheduleLastRunIdPersisted = Boolean(item2?.lastRunId) && item2.lastRunId === lastRunId
  result.loopbackOnlyAfterRestart = assertLoopbackOnly(pid2)
  const secondExit = await waitForExit(child2)
  result.secondExit = secondExit
  result.secondExitClean = secondExit.clean

  result.conclusion = [
    `backup nodes=${backupNodes}/201 ${result.backupNodesComplete ? 'OK' : 'FAIL'}`,
    `backup exports=${backupExports}/101 ${result.backupExportsComplete ? 'OK' : 'FAIL'}`,
    `real-cron triggered=${result.scheduleTriggeredByRealCron}`,
    `scheduled run total=${scheduledRunTotal ?? '?'}/201 ${result.scheduledRunComplete ? 'OK' : 'FAIL'}`,
    `settings persisted=${result.settingsPersistedAfterRestart}`,
    `schedule state persisted=${result.schedulePersistedAfterRestart}`,
  ].join(' | ')
  exitCode = 0
} catch (error) {
  result.fault = String(error?.message ?? error)
  result.conclusion = `FAIL: ${result.fault}`
  console.error(`[settings-sched] 失败: ${result.fault}`)
  exitCode = 1
} finally {
  // 无论成功、异常、超时，都先回收本脚本启动的全部子进程再清理数据目录。
  await killAllChildren()
  try {
    rmSync(dataDir, { recursive: true, force: true })
  } catch {
    // 清理失败不影响结论
  }
}

mkdirSync(path.dirname(outPath), { recursive: true })
writeFileSync(outPath, `${JSON.stringify(result, null, 2)}\n`)
if (exitCode === 0) {
  console.log(`[settings-sched] ${result.conclusion}`)
  console.log(`[settings-sched] loopbackOnly=${JSON.stringify(result.loopbackOnly)} loopbackOnlyAfterRestart=${JSON.stringify(result.loopbackOnlyAfterRestart)} lanAccessRejected=${result.lanAccessRejected} exits=${result.firstExit?.exitCode}/${result.secondExit?.exitCode}`)
  console.log(`[settings-sched] 报告：${outPath}`)
}
const allOk = exitCode === 0
  && result.settingsSaved && result.backupNodesComplete && result.backupExportsComplete
  && result.backupExcludesCredentials && result.backupExcludesExportBodies
  && result.scheduleTriggeredByRealCron && result.scheduledRunComplete
  && result.firstExitClean && result.secondExitClean
  && result.settingsPersistedAfterRestart
  && result.schedulePersistedAfterRestart && result.scheduleLastRunIdPersisted
  && result.lanAccessRejected
  // fail-closed：lsof 不可用/无结果不算通过，只有 ok===true 才算通过。
  && result.loopbackOnly?.ok === true
  && result.loopbackOnlyAfterRestart?.ok === true
process.exit(allOk ? 0 : 1)
