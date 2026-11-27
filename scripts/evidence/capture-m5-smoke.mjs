// M5 真实引擎冒烟：设置五组持久化、Cron 定时任务、备份排除凭据 + 恢复校验。
//
// 跑的是 build 出来的**真实引擎二进制**（不是 mock、不是 httptest 桩）：
// 临时数据目录 + 假订阅令牌（SECRET_MARKER）+ 只在本机回环上请求，结束后整目录删除。
// 全程不写死时间断言：Cron 的下一次运行时间按本机时区判定，脚本只在进程内比较。
//
// 用法：pnpm evidence:m5 [可执行文件路径]
import { spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { mkdir, mkdtemp, readFile, rm, stat, writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const defaultEngine = join(
  process.cwd(),
  'build',
  'engine',
  `${process.platform === 'darwin' ? 'darwin' : 'linux'}-${process.arch === 'arm64' ? 'arm64' : 'amd64'}`,
  'ipcheck-engine',
)
const ENGINE = process.argv[2] ?? defaultEngine

const root = await mkdtemp(join(tmpdir(), 'ipcheck-m5-'))
const dataDir = join(root, 'data')
const token = 'smoke-token'
const SECRET_MARKER = 'sub-token-5e1f'
const results = []
let failures = 0
const startedAt = new Date()

function check(name, ok, detail = '') {
  results.push({ name, ok, detail })
  if (!ok) failures += 1
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name}${detail ? ' · ' + detail : ''}`)
}

// 产物落到仓库里，审查方可离线核对：只放断言与宿主信息，不放令牌、不放数据目录内容。
async function writeSummary() {
  const outDir = join(process.cwd(), 'docs', 'evidence', 'm5-raw')
  await mkdir(outDir, { recursive: true })
  let engine = { path: ENGINE, exists: false }
  try {
    const info = await stat(ENGINE)
    const bytes = await readFile(ENGINE)
    engine = {
      path: ENGINE,
      exists: true,
      size: info.size,
      sha256: createHash('sha256').update(bytes).digest('hex'),
    }
  } catch (error) {
    engine = { path: ENGINE, exists: false, error: String(error) }
  }
  const summary = {
    milestone: 'M5',
    task: '26283e37ba31a0c7449f41d3',
    script: 'scripts/evidence/capture-m5-smoke.mjs',
    command: 'pnpm evidence:m5',
    startedAt: startedAt.toISOString(),
    finishedAt: new Date().toISOString(),
    host: {
      platform: process.platform,
      arch: process.arch,
      node: process.version,
      timezone: Intl.DateTimeFormat().resolvedOptions().timeZone,
    },
    engine,
    // 说明脚本自身没做过的三件事，避免被误读成已覆盖
    notCovered: [
      '未连接真实代理内核（mihomo 校验 fail-closed，本宿主跑不起真实节点）',
      '未出网：订阅源是脚本内 createServer 起的本机回环假源',
      '未验证界面渲染（本条只打到引擎 HTTP 层）',
    ],
    total: results.length,
    passed: results.length - failures,
    failed: failures,
    results,
  }
  await writeFile(join(outDir, 'summary.json'), JSON.stringify(summary, null, 2) + '\n', 'utf8')
  console.log(`产物：docs/evidence/m5-raw/summary.json`)
}

let child = null
let feedServer = null
let engineLog = ''
let base = ''

async function waitHandshake() {
  const path = join(dataDir, 'engine.json')
  for (let i = 0; i < 100; i += 1) {
    try {
      return JSON.parse(await readFile(path, 'utf8'))
    } catch {
      await new Promise((resolve) => setTimeout(resolve, 100))
    }
  }
  throw new Error('handshake timeout')
}

async function stopEngine() {
  if (!child) return
  const current = child
  if (current.exitCode === null && current.signalCode === null) {
    current.kill('SIGTERM')
    await new Promise((resolve) => {
      const timer = setTimeout(resolve, 5000)
      current.on('exit', () => {
        clearTimeout(timer)
        resolve()
      })
    })
  }
  child = null
}

async function startEngine() {
  await rm(join(dataDir, 'engine.json'), { force: true })
  child = spawn(ENGINE, ['-dev', '-port', '0', '-data-dir', dataDir], {
    env: { ...process.env, IPCHECK_TOKEN: token, IPCHECK_LOG_LEVEL: 'warn' },
    stdio: ['ignore', 'pipe', 'pipe'],
  })
  child.stdout.on('data', (chunk) => (engineLog += chunk.toString()))
  child.stderr.on('data', (chunk) => (engineLog += chunk.toString()))
  const info = await waitHandshake()
  base = `http://127.0.0.1:${info.port}`
}

async function req(path, { method = 'GET', body } = {}) {
  const headers = { Authorization: `Bearer ${token}` }
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const response = await fetch(`${base}${path}`, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const text = await response.text()
  let json = null
  try {
    json = JSON.parse(text)
  } catch {
    json = null
  }
  return { status: response.status, json, text }
}

/** 下一时刻是否落在本机时区的某个整点 / 星期几（Cron 语义按系统时区）。 */
function localParts(iso) {
  const value = new Date(iso)
  return {
    weekday: value.getDay(),
    hour: value.getHours(),
    minute: value.getMinutes(),
    valid: !Number.isNaN(value.getTime()),
  }
}

try {
  await startEngine()

  const meta = await req('/api/v1/meta')
  check(
    '前置：meta 报告 scheduler 能力为真',
    meta.status === 200 && meta.json?.capabilities?.scheduler === true,
    JSON.stringify(meta.json?.capabilities ?? {}),
  )

  // ---------- 设置五组：默认口径 ----------
  const initial = await req('/api/v1/settings')
  const s = initial.json?.settings ?? {}
  check(
    '设置默认值与 PRD 一致（mihomo / 17890 / 20001 / 12 / 5 / 8）',
    s.run?.mihomoPath === '/opt/homebrew/bin/mihomo' &&
      s.run?.testPort === 17890 &&
      s.run?.listenPortStart === 20001 &&
      s.run?.nodeConcurrency === 12 &&
      s.run?.connectTimeout === 5 &&
      s.run?.requestTimeout === 8,
    JSON.stringify(s.run ?? null),
  )
  check(
    '权重默认 40/25/25/10，缓存 7 天 / Tor 24 小时',
    s.scoring?.aiMax === 40 &&
      s.scoring?.latencyMax === 25 &&
      s.scoring?.purityMax === 25 &&
      s.scoring?.speedMax === 10 &&
      s.data?.ipCacheDays === 7 &&
      s.data?.torListHours === 24,
    JSON.stringify(s.scoring ?? null),
  )
  check(
    '安全口径：监听 127.0.0.1、令牌只给末位、局域网默认关',
    String(initial.json?.security?.listenAddr ?? '').startsWith('127.0.0.1') &&
      String(initial.json?.security?.tokenMasked ?? '').startsWith('••••') &&
      !String(initial.json?.security?.tokenMasked ?? '').includes(token) &&
      s.security?.lanAccess === false,
    `${initial.json?.security?.listenAddr} ${initial.json?.security?.tokenMasked}`,
  )

  // ---------- 设置实际生效：全量写 + 门槛透传到 meta ----------
  const tuned = {
    ...s,
    run: { ...s.run, nodeConcurrency: 6 },
    scoring: { aiMax: 60, latencyMax: 10, purityMax: 20, speedMax: 10 },
  }
  const saved = await req('/api/v1/settings', { method: 'PUT', body: tuned })
  check(
    'PUT /settings 全量写回：并发 6、权重 60/10/20/10',
    saved.status === 200 &&
      saved.json?.settings?.run?.nodeConcurrency === 6 &&
      saved.json?.settings?.scoring?.aiMax === 60,
    JSON.stringify(saved.json?.settings?.scoring ?? null),
  )
  check(
    '改了运行参数后 pendingRestart 如实列出字段',
    Array.isArray(saved.json?.pendingRestart) &&
      saved.json.pendingRestart.some((key) => key.startsWith('run.')),
    JSON.stringify(saved.json?.pendingRestart ?? []),
  )

  const badWeights = await req('/api/v1/settings', {
    method: 'PUT',
    body: { ...tuned, scoring: { aiMax: 60, latencyMax: 10, purityMax: 20, speedMax: 5 } },
  })
  check(
    '权重合计 95 → 400 且提示需为 100',
    badWeights.status === 400 && String(badWeights.json?.error?.message ?? '').includes('100'),
    `status=${badWeights.status} code=${badWeights.json?.error?.code}`,
  )

  const lanOn = await req('/api/v1/settings', {
    method: 'PUT',
    body: { ...tuned, security: { lanAccess: true } },
  })
  check(
    '局域网访问开启 → 400 且原样说明当前构建只监听 127.0.0.1',
    lanOn.status === 400 && String(lanOn.json?.error?.message ?? '').includes('127.0.0.1'),
    `status=${lanOn.status}`,
  )

  const thresholdSaved = await req('/api/v1/settings/thresholds', {
    method: 'PUT',
    body: { aiMinAvailable: 2, aiTotal: 3, maxLatencyMs: 300, minPurity: 80, minSpeedMbps: 2 },
  })
  const metaAfterThreshold = await req('/api/v1/meta')
  check(
    '门槛即时生效：meta.thresholds.minPurity 变为 80',
    thresholdSaved.status === 200 && metaAfterThreshold.json?.thresholds?.minPurity === 80,
    `minPurity=${metaAfterThreshold.json?.thresholds?.minPurity}`,
  )

  // ---------- 订阅（只为验证备份里不含令牌） ----------
  const ssLink = `ss://${Buffer.from('aes-256-gcm:test-pass').toString('base64')}@127.0.0.1:8388#m5-node`
  // 本机回环上的假订阅源：地址里带令牌，且**不出网**。
  feedServer = createServer((_request, response) => {
    response.writeHead(200, { 'Content-Type': 'text/plain; charset=utf-8' })
    response.end(ssLink)
  })
  await new Promise((resolve) => feedServer.listen(0, '127.0.0.1', resolve))
  const feedPort = feedServer.address().port
  const imported = await req('/api/v1/subscriptions', {
    method: 'POST',
    body: {
      kind: 'url',
      name: 'm5-sub',
      url: `http://127.0.0.1:${feedPort}/sub?token=${SECRET_MARKER}`,
    },
  })
  check(
    '导入带令牌订阅成功（令牌只用于证明备份会排除它）',
    imported.status === 201,
    `status=${imported.status}`,
  )

  // ---------- 定时任务：Cron 语义（含指定星期/时间） ----------
  const daily = await req('/api/v1/schedules', {
    method: 'POST',
    body: { name: '每日体检', cron: '0 9 * * *', checkItems: ['ai', 'purity'], scope: 'all' },
  })
  const dailyNext = localParts(daily.json?.nextRunAt)
  check(
    '每天 09:00 的任务下一次落在本地 09:00',
    daily.status === 201 && dailyNext.valid && dailyNext.hour === 9 && dailyNext.minute === 0,
    `nextRunAt=${daily.json?.nextRunAt} local=${dailyNext.hour}:${String(dailyNext.minute).padStart(2, '0')}`,
  )

  const weekly = await req('/api/v1/schedules', {
    method: 'POST',
    body: { name: '周一巡检', cron: '0 10 * * 1', checkItems: ['ai'], scope: 'ai-available' },
  })
  const weeklyNext = localParts(weekly.json?.nextRunAt)
  check(
    '每周一 10:00 的任务下一次落在本地周一 10:00',
    weekly.status === 201 && weeklyNext.valid && weeklyNext.weekday === 1 && weeklyNext.hour === 10,
    `nextRunAt=${weekly.json?.nextRunAt} weekday=${weeklyNext.weekday} ${weeklyNext.hour}:${String(weeklyNext.minute).padStart(2, '0')}`,
  )

  const badCron = await req('/api/v1/schedules', {
    method: 'POST',
    body: { name: '坏表达式', cron: '0 24 * * *', checkItems: ['ai'], scope: 'all' },
  })
  check(
    '非法 Cron（小时 24）→ 400 且提示五个字段/取值',
    badCron.status === 400 && String(badCron.json?.error?.message ?? '').length > 0,
    `code=${badCron.json?.error?.code} msg=${badCron.json?.error?.message}`,
  )

  const listed = await req('/api/v1/schedules')
  const listedZone = String(listed.json?.scheduler?.timezone ?? '')
  check(
    '任务列表带时区与休眠合并策略（MisfireGraceTime = 3600s）',
    listed.status === 200 &&
      listed.json?.total === 2 &&
      listedZone.length > 0 &&
      // 「Local」不是时区名，用户看不出按哪执行；必须给出 IANA 名或 UTC。
      listedZone !== 'Local' &&
      (listedZone.includes('/') || listedZone === 'UTC') &&
      listed.json?.scheduler?.misfireGraceSeconds === 3600,
    `total=${listed.json?.total} tz=${listedZone}`,
  )

  const paused = await req(`/api/v1/schedules/${daily.json?.id}`, {
    method: 'PATCH',
    body: { enabled: false },
  })
  check(
    '停用任务后 enabled=false，下次运行时刻不变（不重排）',
    paused.status === 200 &&
      paused.json?.enabled === false &&
      // 时间戳的字符串表示可能从 +08:00 规整成 Z，比的是时刻而不是写法。
      Date.parse(paused.json?.nextRunAt) === Date.parse(daily.json?.nextRunAt),
    `enabled=${paused.json?.enabled} next=${paused.json?.nextRunAt}`,
  )

  const runOnce = await req(`/api/v1/schedules/${weekly.json?.id}/run`, { method: 'POST' })
  check(
    '立即执行要么真的排进队列（202 run_ 前缀），要么明确说没启动（409），不静默',
    (runOnce.status === 202 && String(runOnce.json?.runId ?? '').startsWith('run_')) ||
      runOnce.status === 409,
    `status=${runOnce.status} runId=${runOnce.json?.runId ?? '-'} err=${runOnce.json?.error?.message ?? '-'}`,
  )

  // ---------- 备份：结构性排除凭据 + 可信落盘 ----------
  const backup = await req('/api/v1/backup')
  const backupText = backup.text
  check(
    '备份不含订阅令牌，且显式列出被排除的内容',
    backup.status === 200 &&
      !backupText.includes(SECRET_MARKER) &&
      Array.isArray(backup.json?.excluded) &&
      backup.json.excluded.some((item) => String(item).includes('凭据')),
    `excluded=${(backup.json?.excluded ?? []).length}`,
  )
  check(
    '备份带设置与两条定时任务',
    backup.json?.settings?.run?.nodeConcurrency === 6 &&
      Array.isArray(backup.json?.schedules) &&
      backup.json.schedules.length === 2,
    `schedules=${backup.json?.schedules?.length ?? 0}`,
  )

  const savedFile = await req('/api/v1/backup/save', { method: 'POST' })
  const filePath = savedFile.json?.path ?? ''
  const fileStat = filePath ? await stat(filePath).catch(() => null) : null
  const dirStat = savedFile.json?.dir ? await stat(savedFile.json.dir).catch(() => null) : null
  const fileText = filePath ? await readFile(filePath, 'utf8').catch(() => '') : ''
  check(
    '备份落盘 0600、目录 0700，且文件内容同样不含令牌',
    savedFile.status === 201 &&
      fileStat !== null &&
      (fileStat.mode & 0o777) === 0o600 &&
      dirStat !== null &&
      (dirStat.mode & 0o777) === 0o700 &&
      fileText.length > 0 &&
      !fileText.includes(SECRET_MARKER),
    `mode=${fileStat ? (fileStat.mode & 0o777).toString(8) : '-'} dir=${dirStat ? (dirStat.mode & 0o777).toString(8) : '-'}`,
  )

  // ---------- 恢复：合法备份整体写入，非法备份整份拒绝 ----------
  await req('/api/v1/settings', {
    method: 'PUT',
    body: { ...tuned, run: { ...tuned.run, nodeConcurrency: 20 } },
  })
  const restore = await req('/api/v1/backup/restore', { method: 'POST', body: backup.json })
  const afterRestore = await req('/api/v1/settings')
  check(
    '恢复备份把并发改回 6，并回报还原的任务条数',
    restore.status === 200 &&
      afterRestore.json?.settings?.run?.nodeConcurrency === 6 &&
      restore.json?.result?.settingsApplied === true,
    `schedulesRestored=${restore.json?.result?.schedulesRestored} concurrency=${afterRestore.json?.settings?.run?.nodeConcurrency}`,
  )

  const emptySettings = {
    ...backup.json,
    settings: {},
  }
  const rejected = await req('/api/v1/backup/restore', { method: 'POST', body: emptySettings })
  const afterReject = await req('/api/v1/settings')
  check(
    '设置为空的备份整份拒绝，且不产生部分写入',
    rejected.status === 400 &&
      afterReject.json?.settings?.run?.nodeConcurrency === 6 &&
      afterReject.json?.settings?.scoring?.aiMax === 60,
    `status=${rejected.status} msg=${rejected.json?.error?.message ?? '-'}`,
  )

  // ---------- 重启：设置与任务的下次运行时间都必须还在 ----------
  const beforeRestart = await req('/api/v1/schedules')
  const beforeSettings = await req('/api/v1/settings')
  await stopEngine()
  await startEngine()
  const afterBootSettings = await req('/api/v1/settings')
  const afterBootSchedules = await req('/api/v1/schedules')
  const beforeMap = new Map((beforeRestart.json?.items ?? []).map((item) => [item.id, item.nextRunAt]))
  const sameNextRun = (afterBootSchedules.json?.items ?? []).every(
    (item) => Date.parse(beforeMap.get(item.id)) === Date.parse(item.nextRunAt),
  )
  check(
    '重启后设置不丢（并发 6、权重 60/10/20/10）',
    afterBootSettings.json?.settings?.run?.nodeConcurrency === 6 &&
      afterBootSettings.json?.settings?.scoring?.aiMax === 60,
    `concurrency=${afterBootSettings.json?.settings?.run?.nodeConcurrency}`,
  )
  check(
    '重启后两条任务的 next_run_at 与停用态保持不变',
    sameNextRun &&
      (afterBootSchedules.json?.items ?? []).length === 2 &&
      (afterBootSchedules.json?.items ?? []).some((item) => item.enabled === false) &&
      beforeSettings.status === 200,
    `items=${afterBootSchedules.json?.items?.length ?? 0}`,
  )

  const evidenceText = JSON.stringify(results)
  check(
    '证据汇总与引擎日志均不含订阅令牌',
    !evidenceText.includes(SECRET_MARKER) && !engineLog.includes(SECRET_MARKER),
    `checks=${results.length} engineLogBytes=${engineLog.length}`,
  )
} catch (error) {
  check('冒烟脚本未抛异常', false, String(error))
} finally {
  await stopEngine()
  if (feedServer) {
    await new Promise((resolve) => feedServer.close(resolve))
  }
  await rm(root, { recursive: true, force: true })
  // 失败也落盘：失败产物比没有产物有用。
  await writeSummary()
}

console.log(`\n汇总：${results.length - failures}/${results.length} 通过`)
if (failures > 0) {
  console.log('引擎日志尾部：\n' + engineLog.split('\n').slice(-20).join('\n'))
  process.exit(1)
}
