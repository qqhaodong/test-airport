// M5 托盘取证：在**真实 Electron 进程**里建 Tray、建菜单、然后把口径落成 JSON。
//
// 这台宿主要 `--no-sandbox` 才能起 Electron（见 docs/implementation-progress.md 第 8 节），
// 脚本显式传该参数并把它记进产物，避免日后被误读成「产品默认关沙盒」。
//
// v1 审查问题 6 之后，这里跑四次真实 Electron：
//   1. 运行中任务：导入本机节点 → 真起一次检查 → 逐帧采样托盘进度；
//   2. 退出按钮 0（取消）/ 1（保留在托盘）：应用必须继续活着、引擎不许被停；
//   3. 退出按钮 2（退出并中止）：真的退出，且 sidecar 与内核工作目录都要收干净；
//   4. attempt3 新增：真任务在跑时点「退出并中止」（验证取消真发生）、
//      以及**不注入按钮索引**的原生弹窗（真截屏，证明对话框真的存在）。
//
// 仍然做不到的事写进 summary.limitations：本机 AXIsProcessTrusted=false，
// 无法合成点击/按键，「点了哪一枚」只能靠 response 注入；截图证明对话框存在
// 与按钮/焦点，但点下去的那一步是注入的，不冒充。
// 原生弹窗的截屏/探测/报告由本脚本（独立进程）完成：真模态会冻结应用主进程
// 的 JS 循环（本机实测，弹窗期间定时器与微任务全部停摆），应用内做不了这些。
//
// 用法：pnpm evidence:m5-tray（前置：pnpm build）
import { spawn, execFileSync } from 'node:child_process'
import { createWriteStream, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { engineArtifactPath } from '../lib/target.mjs'
// attempt3/rework2：归属化清理（只删本次创建且核实归属的目录）与共享存活判定
// （持续核验实际 appPid，行为回归 verify-tray-stillpending.mjs 测同一段代码）。
import { cleanupTrayTempDirs, markTrayTempDir } from '../lib/tray-temp-cleanup.mjs'
import { createAppGoneChecker, stillPendingAfterProbe } from '../lib/tray-probe.mjs'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..')
const engineBinary = engineArtifactPath(root, process.platform, process.arch)
const frontendIndex = path.join(root, 'frontend', 'dist', 'index.html')
const desktopMain = path.join(root, 'desktop', 'dist', 'main', 'index.cjs')

for (const required of [engineBinary, frontendIndex, desktopMain]) {
  if (!existsSync(required)) {
    console.error(`[tray] 缺少构建产物：${required}`)
    console.error('[tray] 请先运行 pnpm build')
    process.exit(1)
  }
}

const outDir = path.join(root, 'docs', 'evidence', 'm5-tray')
mkdirSync(outDir, { recursive: true })
const electronArgsFlag = ['--no-sandbox', '--disable-gpu']

const results = []
let failures = 0

// 本次运行创建的全部临时数据目录（attempt3/rework2 归属化清理的清单依据）。
// 旧版收尾按 `ipcheck-tray-` 前缀全量删除，会把其他运行的数据一并删掉；
// 现在只清理本清单内、且 owner 标记（pid）可核实的目录，宁可泄漏不误删。
const createdTempDirs = []

function check(name, ok, detail = '') {
  results.push({ name, ok, detail })
  if (!ok) failures += 1
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name}${detail ? ' · ' + detail : ''}`)
}

function pidAlive(pid) {
  try {
    process.kill(pid, 0)
    return true
  } catch (error) {
    // EPERM 说明进程还在（只是没权限发信号），ESRCH 才是真没了
    return error.code === 'EPERM'
  }
}

/**
 * 起一次真实 Electron，等它自己退出，回收：退出码、取证 JSON、sidecar pid 是否消失、
 * 握手文件是否删除、内核工作目录是否清空。
 */
function launch({ name, extraEnv, outPath, timeoutMs = 120_000 }) {
  // 新鲜度强制（attempt3/rework2）：上一轮的旧 JSON 必须先删——本轮实测发生过
  // 「应用没写出 JSON、检查全部读到了上一轮的陈旧数据」的跨轮污染。删掉之后
  // 只有本轮应用真实写出的文件才会被读到，读不到就如实失败。
  try {
    rmSync(outPath, { force: true })
  } catch {
    // 删不掉就让它留着：finish 时 reportFresh 会如实报 false
  }
  const userData = mkdtempSync(path.join(tmpdir(), `ipcheck-tray-${name}-`))
  createdTempDirs.push(userData)
  markTrayTempDir(userData)
  const handshakePath = path.join(userData, 'data', 'engine.json')
  const runtimeDir = path.join(userData, 'data', 'runtime')
  const env = {
    ...process.env,
    IPCHECK_ENGINE_PATH: engineBinary,
    IPCHECK_USER_DATA: userData,
    IPCHECK_TRAY_EVIDENCE: '1',
    IPCHECK_TRAY_OUT: outPath,
    IPCHECK_LOG_LEVEL: 'warn',
    ...extraEnv,
  }
  delete env.ELECTRON_RUN_AS_NODE

  const child = spawn('pnpm', ['--dir', 'desktop', 'exec', 'electron', '.', ...electronArgsFlag], {
    cwd: root,
    stdio: 'inherit',
    detached: process.platform !== 'win32',
    env,
  })

  // 退出清理要能"看见"引擎才叫验证过：在 Electron 活着的时候把 sidecar 的 pid 记下来。
  let enginePid = null
  const handshakePoll = setInterval(() => {
    try {
      const info = JSON.parse(readFileSync(handshakePath, 'utf8'))
      if (typeof info.pid === 'number') enginePid = info.pid
    } catch {
      // 握手还没写出来或已删除，下一轮再看
    }
  }, 150)

  return new Promise((resolve) => {
    let settled = false
    const finish = (code, timedOut) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      clearInterval(handshakePoll)
      let report = null
      try {
        report = existsSync(outPath) ? JSON.parse(readFileSync(outPath, 'utf8')) : null
      } catch (error) {
        report = { parseError: String(error) }
      }
      const reportFresh = existsSync(outPath)
      const runtimeLeft = existsSync(runtimeDir) ? readdirSync(runtimeDir) : []
      resolve({
        code,
        timedOut,
        report,
        reportFresh,
        enginePid,
        engineAliveAfter: typeof enginePid === 'number' ? pidAlive(enginePid) : null,
        handshakeRemoved: !existsSync(handshakePath),
        runtimeLeft,
        userData,
      })
    }

    const timer = setTimeout(() => {
      if (child.exitCode !== null) return
      console.error(`[tray] ${name} 超时，强制结束 Electron`)
      if (process.platform !== 'win32' && typeof child.pid === 'number') {
        try {
          process.kill(-child.pid, 'SIGKILL')
        } catch {
          child.kill('SIGKILL')
        }
      } else {
        child.kill('SIGKILL')
      }
      finish(null, true)
    }, timeoutMs)

    child.on('exit', (code) => finish(code, false))
  })
}

function commonChecks(label, run) {
  const report = run.report ?? {}
  const entries = Array.isArray(report.menuEntries) ? report.menuEntries : []
  const labels = entries.filter((entry) => entry.type !== 'separator').map((entry) => entry.label)
  const separators = entries.filter((entry) => entry.type === 'separator')

  check(`[${label}] Electron 真实启动并退出（code 0）`, run.code === 0, `exit=${run.code} timeout=${run.timedOut}`)
  check(
    `[${label}] 取证 JSON 是本轮真实写出的（无陈旧文件混入）`,
    run.reportFresh === true && run.report !== null && run.report.parseError === undefined,
    `fresh=${run.reportFresh} parseError=${run.report?.parseError ?? '无'}`,
  )
  check(`[${label}] 托盘在 macOS 上运行`, report.platform === 'darwin', String(report.platform))
  check(`[${label}] 引擎在取样时已就绪`, report.engine?.status === 'ready', JSON.stringify(report.engine))
  check(
    `[${label}] 菜单项数量与样张一致（7 条 + 3 条分隔线）`,
    labels.length === 7 && separators.length === 3,
    `labels=${labels.length} separators=${separators.length}`,
  )
  check(
    `[${label}] 三组菜单项齐全且顺序正确`,
    labels[1] === '打开 IPCheck 体检台' &&
      labels[2] === '新建检查' &&
      String(labels[3]).startsWith('导出分发服务 ·') &&
      String(labels[4]).startsWith('最近一次报告 ·') &&
      labels[5] === '偏好设置…' &&
      labels[6] === '退出 IPCheck',
    labels.slice(1).join(' | '),
  )
  check(
    `[${label}] 快捷键位与样张一致（⌘O / ⌘N / ⌘, / ⌘Q）`,
    entries.some((entry) => entry.label === '打开 IPCheck 体检台' && entry.accelerator === 'CmdOrCtrl+O') &&
      entries.some((entry) => entry.label === '新建检查' && entry.accelerator === 'CmdOrCtrl+N') &&
      entries.some((entry) => entry.label === '偏好设置…' && entry.accelerator === 'CmdOrCtrl+,') &&
      entries.some((entry) => entry.label === '退出 IPCheck' && entry.accelerator === 'CmdOrCtrl+Q'),
  )
  check(
    `[${label}] 退出确认三枚按钮：取消（初始焦点）/ 保留在托盘 / 退出并中止`,
    Array.isArray(report.exitDialog?.buttons) &&
      report.exitDialog.buttons.join('/') === '取消/保留在托盘/退出并中止' &&
      report.exitDialog.defaultId === 0 &&
      report.exitDialog.cancelId === 0,
    JSON.stringify(report.exitDialog?.buttons ?? null),
  )
  check(
    `[${label}] 启动参数被如实记录（含宿主限制导致的 --no-sandbox）`,
    Array.isArray(report.electronArgs) && report.electronArgs.includes('--no-sandbox'),
    (report.electronArgs ?? []).join(' '),
  )
  check(`[${label}] 退出前读到引擎握手（拿到 sidecar pid）`, typeof run.enginePid === 'number', `pid=${run.enginePid}`)
  check(
    `[${label}] 退出后 sidecar 引擎进程已消失（无残留）`,
    run.engineAliveAfter === false,
    `pid=${run.enginePid} alive=${run.engineAliveAfter}`,
  )
  check(
    `[${label}] 优雅退出后握手文件已删除`,
    run.handshakeRemoved,
    path.join(run.userData, 'data', 'engine.json'),
  )
  // 内核工作目录：每个节点的 mihomo 配置与进程都在这里，退出后不该留东西。
  check(
    `[${label}] 退出后没有残留的内核工作目录`,
    run.runtimeLeft.length === 0,
    run.runtimeLeft.join(',') || '(empty)',
  )
  return report
}

const summary = { generatedAt: new Date().toISOString(), host: process.platform, launches: [] }

// ---------- 1. 运行中任务：托盘进度是真的 ─----------
const runProgressPath = path.join(outDir, 'tray.json')
const progress = await launch({
  name: 'run',
  extraEnv: { IPCHECK_TRAY_EVIDENCE_RUN: '1' },
  outPath: runProgressPath,
})
summary.launches.push({ name: 'run', exit: progress.code })
const progressReport = commonChecks('运行中', progress)
const runEvidence = progressReport.runEvidence ?? {}
check(
  '[运行中] 真的导入并起了一次检查（节点数 > 0、有任务 id）',
  Number(runEvidence.seeded) > 0 && String(runEvidence.runId ?? '') !== '',
  `seeded=${runEvidence.seeded} runId=${runEvidence.runId} error=${runEvidence.error ?? ''}`,
)
check(
  '[运行中] 采样到「正在检查」帧（不是空闲）',
  runEvidence.sawRunning === true,
  (runEvidence.samples ?? []).map((item) => item.label).slice(0, 3).join(' / '),
)
check(
  '[运行中] 进度真的前进过（completed 出现多个不同值）',
  runEvidence.sawProgress === true,
  (runEvidence.samples ?? []).map((item) => `${item.completed}/${item.total}`).join(' → '),
)
check(
  '[运行中] 任务走到终态（done / failed / canceled），采样窗口没漏掉收尾',
  ['done', 'failed', 'canceled'].includes(String(runEvidence.finalStatus)),
  String(runEvidence.finalStatus),
)
check(
  '[运行中] 状态行文案来自真实进度（形如「正在检查 N% · 第 i/j 个节点」）',
  (runEvidence.samples ?? []).some((item) => /正在检查 \d+% · 第 \d+\/\d+ 个节点/.test(item.label)),
)

// ---------- 2. 三枚退出按钮各自的真实后果 ----------
const exitCases = [
  { index: 0, action: 'cancel', expectQuit: false },
  { index: 1, action: 'stay-in-tray', expectQuit: false },
  { index: 2, action: 'quit', expectQuit: true },
]
for (const item of exitCases) {
  const label = `按钮${item.index}`
  const outPath = path.join(outDir, `tray-exit-${item.index}.json`)
  const result = await launch({
    name: `exit${item.index}`,
    extraEnv: { IPCHECK_TRAY_EVIDENCE_EXIT: String(item.index), IPCHECK_TRAY_DIALOG_RESPONSE: String(item.index) },
    outPath,
  })
  summary.launches.push({ name: `exit${item.index}`, exit: result.code })
  const report = commonChecks(label, result)
  const trace = report.exitTrace ?? {}
  check(
    `[${label}] 确认框真的走了脚本化分支（response=${item.index} → ${item.action}）`,
    trace.response === item.index && trace.action === item.action && trace.scripted === true,
    JSON.stringify({ response: trace.response, action: trace.action, scripted: trace.scripted }),
  )
  if (item.expectQuit) {
    check(
      `[${label}] 确认退回后应用真的退出（不是假装）`,
      result.code === 0 && result.timedOut === false,
      `exit=${result.code}`,
    )
  } else {
    check(
      `[${label}] 取消/保留在托盘后应用没有被退出，也没有停引擎`,
      report.engineAfterDialog?.status === 'ready' && Number(report.appKeptRunningMs) > 0,
      `engine=${JSON.stringify(report.engineAfterDialog)} kept=${report.appKeptRunningMs}ms`,
    )
  }
}

// ---------- 2.5 真任务在跑时点「退出并中止」 ----------
// attempt2 的三个按钮用例都是在**空闲**状态下点的，所以「取消在跑的任务」这条
// 分支在 Electron 层从没被真正走过。这里先起一次真检查（导入 3000 个本机节点），
// 起完**立刻**退出、故意不刷托盘缓存——缓存里必然是「空闲」，
// 只有 requestQuit 自己现读才能看到这次任务。这正是独立复现的那条路径。
const livePath = path.join(outDir, 'tray-exit-live.json')
const live = await launch({
  name: 'exit-live',
  extraEnv: {
    IPCHECK_TRAY_EVIDENCE_EXIT: '2',
    IPCHECK_TRAY_DIALOG_RESPONSE: '2',
    IPCHECK_TRAY_EVIDENCE_LIVE_RUN: '1',
    IPCHECK_TRAY_EVIDENCE_NODES: '3000',
  },
  outPath: livePath,
  timeoutMs: 240_000,
})
summary.launches.push({ name: 'exit-live', exit: live.code })
const liveReport = commonChecks('运行中退出', live)
const liveTrace = liveReport.exitTrace ?? {}
check(
  '[运行中退出] 退出判定现读到了真实任务（不是缓存里的空闲）',
  typeof liveTrace.runAtDialog?.id === 'string' && liveTrace.runAtDialog.id !== '',
  JSON.stringify(liveTrace.runAtDialog ?? null),
)
check(
  '[运行中退出] 确认框正文是「正在运行」，不是「当前没有正在运行」',
  /当前有 1 个检查任务正在运行/.test(String(liveTrace.dialog?.message ?? '')),
  String(liveTrace.dialog?.message ?? ''),
)
check(
  '[运行中退出] 真的向引擎发了取消，且引擎接受（202）',
  Array.isArray(liveTrace.cancelled) &&
    liveTrace.cancelled.length === 1 &&
    liveTrace.cancelled[0].ok === true &&
    liveTrace.cancelled[0].status === 202,
  JSON.stringify(liveTrace.cancelled ?? null),
)
check(
  '[运行中退出] 取消的就是刚才那个任务 id',
  liveTrace.cancelled?.[0]?.runId === liveTrace.runAtDialog?.id,
  `${liveTrace.cancelled?.[0]?.runId} vs ${liveTrace.runAtDialog?.id}`,
)

// attempt3/rework2（审查[证据缺口]）：退出路径取消的**同一个 runId** 必须有终态，
// 独立调用取消 API 的另一任务不能替代。应用内不轮询（confirmQuit 同步触发
// before-quit，引擎监听器随即关闭，HTTP 轮询必然 ECONNREFUSED——实测）；
// 改为应用退出后**直接读引擎落库的 check_runs 表**：退出路径取消的 runId
// 必须以 canceled 终态落库且带完整结果载荷——这同时是本轮「结果持久化」
// （PRD「已完成的结果会保留」）在退出路径真实 runId 上的实证。
const exitCancelledRunId = String(liveTrace.cancelled?.[0]?.runId ?? '').replace(/'/g, '')
const liveDbPath = path.join(live.userData, 'data', 'ipcheck.db')
let persistedRow = null
let persistReadError = ''
if (exitCancelledRunId !== '' && existsSync(liveDbPath)) {
  try {
    const raw = execFileSync(
      '/usr/bin/sqlite3',
      ['-json', liveDbPath, `SELECT id, status, payload FROM check_runs WHERE id = '${exitCancelledRunId}'`],
      { timeout: 10_000 },
    )
    persistedRow = JSON.parse(raw.toString('utf8'))[0] ?? null
  } catch (error) {
    persistReadError = String(error).slice(0, 200)
  }
} else {
  persistReadError = `runId 空或库文件不存在：${liveDbPath}`
}
let persistedPayload = null
try {
  persistedPayload = persistedRow?.payload ? JSON.parse(persistedRow.payload) : null
} catch {
  persistedPayload = null
}
check(
  '[运行中退出] 退出路径取消的 runId 已持久化为 canceled（check_runs 表）',
  persistedRow?.id === exitCancelledRunId && persistedRow?.status === 'canceled',
  `runId=${exitCancelledRunId} status=${persistedRow?.status ?? '(无行)'} error=${persistReadError}`,
)
check(
  '[运行中退出] 持久化行带完整结果载荷（results 与 completed 一致且非空）',
  Array.isArray(persistedPayload?.results) &&
    persistedPayload.results.length > 0 &&
    persistedPayload.results.length === persistedPayload.completed,
  `results=${persistedPayload?.results?.length ?? '无'} completed=${persistedPayload?.completed ?? '无'}`,
)

// ---------- 2.6 取消之后的终态与任务快照（attempt2/rework1） ----------
// 审查指出：2.5 只证明「取消请求被引擎接受（202）」，缺**同一个 runId** 之后的
// canceled 终态证据（tray.json 里的 done 属于另一任务，不能替代）。这里单独起
// 一轮：应用内真导入 → 真起任务 → 真取消 → 应用内轮询**同一个 runId** 直到
// 终态，把终态与完整任务快照原样带回；取消前任务已终态、或超时没等到终态，
// 都会如实失败/记录，不冒充。
const cancelFinalPath = path.join(outDir, 'tray-cancel-final.json')
const cancelFinalRun = await launch({
  name: 'cancel-final',
  extraEnv: { IPCHECK_TRAY_EVIDENCE_CANCEL_FINAL: '1' },
  outPath: cancelFinalPath,
  timeoutMs: 180_000,
})
summary.launches.push({ name: 'cancel-final', exit: cancelFinalRun.code })
const cancelFinalCommon = commonChecks('取消终态', cancelFinalRun)
const cancelFinalReport = cancelFinalCommon.cancelFinal ?? {}
check(
  '[取消终态] 真的导入并起了一次检查',
  Number(cancelFinalReport.seeded) > 0 && String(cancelFinalReport.runId ?? '') !== '',
  JSON.stringify({ seeded: cancelFinalReport.seeded, runId: cancelFinalReport.runId, error: cancelFinalReport.error ?? null }),
)
check(
  '[取消终态] 取消请求被引擎接受（202，不是 409 自然完成）',
  cancelFinalReport.cancelOk === true && cancelFinalReport.cancelStatus === 202,
  `cancelStatus=${cancelFinalReport.cancelStatus} cancelOk=${cancelFinalReport.cancelOk}`,
)
check(
  '[取消终态] 同一 runId 轮询到 canceled 终态',
  cancelFinalReport.finalStatus === 'canceled',
  `finalStatus=${cancelFinalReport.finalStatus || '(超时未等到)'} attempts=${cancelFinalReport.pollAttempts} waitMs=${cancelFinalReport.waitMs} error=${cancelFinalReport.error ?? ''}`,
)
check(
  '[取消终态] 终态任务快照与 runId 一致且状态为 canceled',
  cancelFinalReport.finalJob?.id === cancelFinalReport.runId && cancelFinalReport.finalJob?.status === 'canceled',
  JSON.stringify({ id: cancelFinalReport.finalJob?.id ?? null, status: cancelFinalReport.finalJob?.status ?? null }),
)

// ---------- 3. 原生确认框：真的弹出来了 ----------
// 真模态会**冻结**应用主进程的 JS 循环（这正是「真模态」的铁证，本机实测：
// 弹窗期间定时器/微任务全部停摆，应用内永远走不到截屏那一步）。所以截屏、
// 存活探测与报告落盘全部由本脚本（独立进程）完成：
//   1. 等 Electron 应用写下「弹框前状态」输入标记（真任务在跑、runId 等）；
//   2. 截屏（对话框必须出现在屏幕上）；
//   3. 探测应用仍被模态挂住（无人点按钮 → 应用不退出）；
//   4. 写最终报告，再强制收尾（并如实记录 sidecar 是被取证脚本回收的）。
// attempt2/rework1（审查 [P2] 跨轮污染）：原生取证输出按**每次启动**隔离到独立
// 子目录。此前复用 native/ 固定目录，上一轮残留的 marker / 截图会混进本轮证据链
// （审查实测：提交的 marker 是 18:44:32 / run_…518000_1，报告却是 18:41:45 /
// run_…106157000_1）。现在 marker、settled、截图、报告全部落在本轮目录内，
// 报告再绑定 appPid / runId 交叉核对，旧文件不可能被误读成本轮产物。
const nativeRunDir = path.join(outDir, 'native', `run-${new Date().toISOString().replace(/[:.]/g, '-')}`)
mkdirSync(nativeRunDir, { recursive: true })
const nativeDebug = path.join(nativeRunDir, 'debug')
mkdirSync(nativeDebug, { recursive: true })
const nativeUserData = mkdtempSync(path.join(tmpdir(), 'ipcheck-tray-native-'))
createdTempDirs.push(nativeUserData)
markTrayTempDir(nativeUserData)
const nativeHandshake = path.join(nativeUserData, 'data', 'engine.json')
const nativeMarkerPath = path.join(nativeRunDir, 'native-quit-dialog-input.json')
const nativeSettledPath = path.join(nativeRunDir, 'native-quit-dialog-settled.json')
const nativeReportPath = path.join(nativeRunDir, 'native-quit-dialog.json')
const nativeShotPath = path.join(nativeRunDir, 'quit-dialog.png')
const nativeShotPreviewPath = path.join(nativeRunDir, 'quit-dialog-preview.jpg')

const nativeEnv = {
  ...process.env,
  IPCHECK_ENGINE_PATH: engineBinary,
  IPCHECK_USER_DATA: nativeUserData,
  IPCHECK_TRAY_EVIDENCE: '1',
  IPCHECK_TRAY_EVIDENCE_NATIVE: '1',
  IPCHECK_TRAY_NATIVE_OUT: nativeRunDir,
  IPCHECK_LOG_LEVEL: 'warn',
}
delete nativeEnv.ELECTRON_RUN_AS_NODE
const nativeChild = spawn('pnpm', ['--dir', 'desktop', 'exec', 'electron', '.', ...electronArgsFlag], {
  cwd: root,
  stdio: ['ignore', 'pipe', 'pipe'],
  detached: process.platform !== 'win32',
  env: nativeEnv,
})
const nativeLog = createWriteStream(path.join(nativeDebug, 'app.log'))
nativeChild.stdout?.pipe(nativeLog)
nativeChild.stderr?.pipe(nativeLog)
// 引擎握手：用于回收 sidecar 与核对清理。
let nativeEnginePid = null
const nativeHandshakePoll = setInterval(() => {
  try {
    const info = JSON.parse(readFileSync(nativeHandshake, 'utf8'))
    if (typeof info.pid === 'number') nativeEnginePid = info.pid
  } catch {
    // 握手还没写出来或已删除，下一轮再看
  }
}, 150)
const nativeWait = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

// attempt3/rework2（审查 [P2]）：存活判定抽到共享库 scripts/lib/tray-probe.mjs，
// 与行为回归脚本 verify-tray-stillpending.mjs 测**同一段代码**。审查指出的假阳性
// 窗口——nativeAppGone 只看 pnpm 包装进程、appPid 只在探测前查一次——由
// createAppGoneChecker 修复：包装进程退出（exitCode/signalCode）或**实际应用
// 进程 appPid 已死**（每次 isGone() 都重新 kill(pid,0)，持续核验）都算真。
const nativeProbe = createAppGoneChecker({ child: nativeChild, pidAlive })

function killNativeGroup() {
  if (process.platform !== 'win32' && typeof nativeChild.pid === 'number') {
    try {
      process.kill(-nativeChild.pid, 'SIGKILL')
      return true
    } catch {
      // 进程组可能已经不在了
    }
  }
  try {
    nativeChild.kill('SIGKILL')
    return true
  } catch {
    return false
  }
}

// 3.1 等输入标记（应用内把「弹框前状态」写下来，最长 90 秒）。
let nativeMarker = null
{
  const markerDeadline = Date.now() + 90_000
  while (Date.now() < markerDeadline) {
    if (nativeChild.exitCode !== null) break
    if (existsSync(nativeMarkerPath)) {
      try {
        nativeMarker = JSON.parse(readFileSync(nativeMarkerPath, 'utf8'))
        break
      } catch {
        // writeFileSync 非原子，半截文件下一轮再读
      }
    }
    await nativeWait(300)
  }
}
summary.launches.push({ name: 'native', markerFound: Boolean(nativeMarker), markerError: nativeMarker?.error ?? null })

// 3.2 截屏 + 存活探测（只有准备成功才做）。
let nativeStillPending = false
let nativeShotBytes = 0
let nativeSettled = null
let nativeAppPid = null
let nativeAppPidAliveDuringProbe = null
let nativeAppPidDiedDuringProbe = null
if (nativeMarker && !nativeMarker.error) {
  // 等对话框完成弹出动画（应用主进程此刻已被模态冻结）。本机实测 2.5s 可能
  // 赶在 NSAlert 真正渲染之前——证据要的是「对话框在屏幕上」，宁等勿缺。
  await nativeWait(6000)
  const shot = spawn('screencapture', ['-x', nativeShotPath], { stdio: 'ignore' })
  await new Promise((resolve) => {
    const timer = setTimeout(resolve, 20_000)
    shot.on('error', () => { clearTimeout(timer); resolve() })
    shot.on('exit', () => { clearTimeout(timer); resolve() })
  })
  try {
    nativeShotBytes = statSync(nativeShotPath).size
  } catch {
    nativeShotBytes = 0
  }
  // 直接可审阅的图像内容（审查指出「只有路径+字节数」不够）：sips 转一份 jpeg
  // 预览，与 png 同目录，审查侧无需额外工具即可查看对话框内容。
  if (nativeShotBytes > 0) {
    await new Promise((resolve) => {
      const sips = spawn('sips', ['-s', 'format', 'jpeg', nativeShotPath, '--out', nativeShotPreviewPath], { stdio: 'ignore' })
      const timer = setTimeout(resolve, 20_000)
      sips.on('error', () => { clearTimeout(timer); resolve() })
      sips.on('exit', () => { clearTimeout(timer); resolve() })
    })
  }
  summary.launches.push({
    name: 'native-shot',
    runDir: nativeRunDir,
    path: nativeShotPath,
    bytes: nativeShotBytes,
    preview: existsSync(nativeShotPreviewPath) ? nativeShotPreviewPath : null,
  })

  // 3.3 探测：5 秒内应用必须仍被模态挂住（未退出 = 没人点按钮）。
  // 判断走共享库口径：包装进程退出（exitCode/signalCode）**或实际应用进程
  // appPid 已死**（每次迭代都重新 kill(pid,0)，持续核验——审查 [P2] 指出的
  // 「Electron 真身在探测期间退出、包装进程尚存」假阳性窗口由此关闭），
  // 或 settled 已存在，都算「不再挂起」。
  nativeAppPid = typeof nativeMarker?.appPid === 'number' ? nativeMarker.appPid : null
  nativeProbe.setAppPid(nativeAppPid)
  nativeAppPidAliveDuringProbe = typeof nativeAppPid === 'number' ? pidAlive(nativeAppPid) : null
  const probeDeadline = Date.now() + 5_000
  while (Date.now() < probeDeadline) {
    if (nativeProbe.isGone()) break
    await nativeWait(250)
  }
  // 记录「appPid 在探测期间死亡且包装进程还活着」是否发生过——这是旧口径
  // 漏掉的场景，发生过则旧口径必然误判，如实写进报告。
  nativeAppPidDiedDuringProbe =
    typeof nativeAppPid === 'number' && !pidAlive(nativeAppPid) && !nativeProbe.wrapperGone()
  const settledExistsAtProbeEnd = existsSync(nativeSettledPath)
  nativeStillPending = stillPendingAfterProbe(nativeProbe, nativeSettledPath)
  if (settledExistsAtProbeEnd) {
    try {
      nativeSettled = JSON.parse(readFileSync(nativeSettledPath, 'utf8'))
    } catch {
      nativeSettled = null
    }
  }
}

// 3.4 写最终报告（合并输入标记与外层观察），再强制收尾。
// （「已退出」的判定走 nativeProbe.isGone()：包装进程 exitCode/signalCode 与
// 实际应用进程 appPid 持续核验，见 3.3 与 scripts/lib/tray-probe.mjs。）
let nativeForceQuit = false
let nativeEngineAfter = null
if (!nativeProbe.isGone()) {
  nativeForceQuit = killNativeGroup()
  const exitDeadline = Date.now() + 10_000
  while (!nativeProbe.isGone() && Date.now() < exitDeadline) {
    await nativeWait(200)
  }
}
clearInterval(nativeHandshakePoll)
nativeLog.end()
// sidecar 是 detached 独立进程组：强杀 Electron 组不会带走它，按握手 pid 回收，
// 并在回收后**实证** pid 已消失（kill(pid,0) → ESRCH），不接受“应该没了”。
let nativeEngineGone = false
if (typeof nativeEnginePid === 'number') {
  const alive = (() => {
    try {
      process.kill(nativeEnginePid, 0)
      return true
    } catch (error) {
      return error.code === 'EPERM'
    }
  })()
  if (alive) {
    try {
      process.kill(nativeEnginePid, 'SIGKILL')
    } catch {
      // 已经没了
    }
    nativeEngineAfter = 'killed-by-evidence-script'
  } else {
    nativeEngineAfter = 'exited'
  }
  // 回收后再验一次：EPERM（还活着只是没权限）也算没清干净。
  const goneDeadline = Date.now() + 10_000
  while (Date.now() < goneDeadline) {
    try {
      process.kill(nativeEnginePid, 0)
    } catch (error) {
      if (error.code !== 'EPERM') {
        nativeEngineGone = true
        break
      }
    }
    await nativeWait(200)
  }
} else {
  // 没拿到握手 pid 就无法实证回收；这条会在检查里如实失败。
  nativeEngineGone = false
}
const nativeReport = {
  ...(nativeMarker ?? { error: nativeMarker ? nativeMarker.error : '90 秒内没有等到输入标记（应用未就绪或取证准备失败）' }),
  runDir: nativeRunDir,
  screenshot: nativeShotPath,
  screenshotBytes: nativeShotBytes,
  screenshotPreview: existsSync(nativeShotPreviewPath) ? nativeShotPreviewPath : null,
  shotAfterMs: 6000,
  stillPendingAfterMs: 5000,
  stillPending: nativeStillPending,
  stillPendingRule: 'stillPending = !appGone && !settledExists；appGone = 包装进程退出(exitCode/signalCode) || 实际应用进程 appPid 已死（持续核验），见 scripts/lib/tray-probe.mjs',
  appPidDiedDuringProbe: nativeAppPidDiedDuringProbe,
  settled: nativeSettled,
  canDriveNativeControls: false,
  appPidObserved: nativeAppPid,
  appPidAliveDuringProbe: nativeAppPidAliveDuringProbe,
  appExitCode: nativeChild.exitCode,
  appExitSignal: nativeChild.signalCode,
  appForceQuitByEvidence: nativeForceQuit,
  enginePid: nativeEnginePid,
  engineCleanupAfterForceQuit: nativeEngineAfter,
  engineVerifiedGoneAfterCleanup: nativeEngineGone,
  limitation:
    '本机 AXIsProcessTrusted=false、System Events 自动化被拒（-10004），无法合成点击或按键；' +
    '「点第几枚按钮」只能由 response 注入，不能声称点过。' +
    '截屏、存活探测与报告由外层取证脚本完成（真模态冻结应用主进程的 JS 循环）；' +
    (nativeForceQuit ? '无人点按钮，应用由取证脚本 SIGKILL 强制收尾，sidecar 按握手 pid 显式回收——这是取证强制清理，不是优雅退出（优雅退出见按钮2/运行中退出两轮证据）。' : ''),
}
summary.nativeDialog = nativeReport
writeFileSync(nativeReportPath, `${JSON.stringify(nativeReport, null, 2)}\n`)

check(
  '[原生弹窗] 取证跑通（有真实任务、无异常）',
  Boolean(nativeMarker) && !nativeMarker.error && typeof nativeMarker.runId === 'string' && nativeMarker.runId !== '',
  String(nativeMarker?.error ?? nativeMarker?.runId ?? '90 秒内没有等到输入标记'),
)
check(
  '[原生弹窗] 弹框时确实有一次检查在跑',
  typeof nativeMarker?.runBeforeDialog?.id === 'string' && nativeMarker.runBeforeDialog.id !== '',
  JSON.stringify(nativeMarker?.runBeforeDialog ?? null),
)
check(
  '[原生弹窗] 真对话框弹出后一直挂着（不是脚本化瞬时返回）',
  nativeStillPending === true,
  `stillPending=${nativeStillPending} appExit=${nativeChild.exitCode} appSignal=${nativeChild.signalCode} settled=${JSON.stringify(nativeSettled?.action ?? null)}`,
)
check(
  '[原生弹窗] 输入标记绑定本轮应用进程（appPid 在弹窗期间存活，非上轮残留）',
  typeof nativeAppPid === 'number' && nativeAppPidAliveDuringProbe === true,
  `appPid=${nativeAppPid} aliveDuringProbe=${nativeAppPidAliveDuringProbe}`,
)
check(
  '[原生弹窗] 屏幕截图已落盘且带可直接查看的 jpeg 预览',
  nativeShotBytes > 10_000 && typeof nativeReport.screenshotPreview === 'string' && existsSync(nativeReport.screenshotPreview),
  `${nativeShotPath} bytes=${nativeShotBytes} preview=${nativeReport.screenshotPreview ?? '(none)'}`,
)
check(
  '[原生弹窗] 报告如实注明无法合成点击，没有把注入当成点过',
  nativeReport.canDriveNativeControls === false && String(nativeReport.limitation ?? '').includes('AXIsProcessTrusted'),
  String(nativeReport.limitation ?? '').slice(0, 60),
)
check(
  '[原生弹窗] 强制收尾后无残留（应用已退出、sidecar 已实证回收）',
  nativeProbe.isGone() && nativeEngineGone === true,
  `appExit=${nativeChild.exitCode ?? nativeChild.signalCode} enginePid=${nativeEnginePid} engineAfter=${nativeEngineAfter} verifiedGone=${nativeEngineGone}`,
)

// 临时数据目录清掉（attempt3/rework2 归属化清理，监督方点名缺陷）：
// 旧版按 `ipcheck-tray-` 前缀**全量递归删除** tmpdir 里的同名目录，会把其他
// 运行的数据一并误删；现在只清理 createdTempDirs 清单内、owner 标记（pid）
// 可核实的目录。同前缀的外来目录原样保留并清点，作为「没有误删」的实证。
const foreignBefore = readdirSync(tmpdir()).filter(
  (entry) => entry.startsWith('ipcheck-tray-') && !createdTempDirs.includes(path.join(tmpdir(), entry)),
)
const tempCleanup = cleanupTrayTempDirs(createdTempDirs)
const foreignAfter = readdirSync(tmpdir()).filter(
  (entry) => entry.startsWith('ipcheck-tray-') && !createdTempDirs.includes(path.join(tmpdir(), entry)),
)
check(
  '[临时目录] 只清理本次创建且核实归属的目录（owned 已删）',
  tempCleanup.removed.length === createdTempDirs.length && tempCleanup.preserved.length === 0,
  `created=${createdTempDirs.length} removed=${tempCleanup.removed.length} preserved=${tempCleanup.preserved.length}`,
)
check(
  '[临时目录] 同前缀外来目录一个都没动（无误删）',
  foreignBefore.length === foreignAfter.length,
  `foreignBefore=${foreignBefore.length} foreignAfter=${foreignAfter.length}${foreignBefore.length > 0 ? ' names=' + foreignBefore.join(',') : ''}`,
)

const payload = {
  ...summary,
  limitations: [
    '本机 AXIsProcessTrusted=false、System Events 自动化被拒（-10004）：无法合成点击/按键，',
    '「点了第几枚按钮」仍由 IPCHECK_TRAY_DIALOG_RESPONSE 注入，与真弹窗共用同一分支；',
    '原生弹窗的**存在、按钮集合、初始焦点**由本轮 native/run-<时间戳>/quit-dialog.png',
    '及其 jpeg 预览人工可核（输出按启动隔离，报告绑定 appPid/runId，无跨轮残留）；',
    '真模态会冻结应用主进程的 JS 循环，因此截屏/探测/报告由外层取证脚本完成，',
    '无人点按钮时应用由取证脚本强制收尾（sidecar 按握手 pid 显式回收，如实记录）；',
    '真实 mihomo 内核在本机不可用，内核级清理未验证（fail-closed，如实标注）；',
    '运行态节点是本机自造的 ss 链接（不发网络请求）；内核缺失时每个节点如实失败，',
    '因此这里的「运行中」是真实任务进度，不是真实节点体检结果。',
  ],
  total: results.length,
  passed: results.length - failures,
  failed: failures,
  results,
}
writeFileSync(path.join(outDir, 'summary.json'), `${JSON.stringify(payload, null, 2)}\n`)

console.log(`\n汇总：${results.length - failures}/${results.length} 通过`)
// 显式退出：取证脚本不能因为残留句柄（定时器/子进程 fd）挂住 CI。
process.exit(failures > 0 ? 1 : 0)
