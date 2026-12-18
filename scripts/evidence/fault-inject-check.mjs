// 故障注入核查（设置调度与备份专项；任务 5ece30bedd8dff9888f563cb attempt3/rework2）：
// 验证 verify-settings-scheduler.mjs 在异常、超时与信号路径上都会回收自己
// 启动的子进程，且以非零退出码结束——此前复现：合成引擎 500 后脚本退出，
// 子进程残留（pid 69390）。
//
// 被测对象边界（明确区分，不夸大覆盖）：
//   - 本脚本【不构建、不启动真实引擎】，全部网络行为限定在本机回环。
//     被测「引擎」是临时生成的本地假引擎夹具（marker=fake-engine-faultinject）。
//   - 真实引擎（生产二进制）的行为核查由 verify-settings-scheduler.mjs
//     在无故障注入路径下承担，与本脚本互斥。不访问任何真实外部 IP 节点。
//
// 两个用例（都不碰真实引擎，也不碰系统代理）：
//   A. 假引擎显式 FAKE_ENGINE_MODE=hang（永不写握手文件）→ 主脚本
//      「握手超时」异常退出。假阳性排除：必须同时观察到 ①假引擎启动标记
//      （含 pid）②verify 产出 JSON 的 fault=「握手超时」且 stderr 同现
//      ③非零数字退出码——其他启动错误即使 code=1 也不算通过。
//   B. 假引擎显式 FAKE_ENGINE_MODE=handshake → 握手完成、健康检查挂起。
//      信号实际到达时健康请求仍挂起的【同步证明】：主脚本的 SIGINT 回收链
//      会 SIGTERM 假引擎，引擎的 SIGTERM 处理器写 teardown 标记（当时实时
//      inflight）。teardownInflight≥1 ⇒ 在 SIGINT 触发的收尾链启动那一刻
//      （即信号已到达并被处理之后）健康请求仍处于等待中——排除「读 inflight
//      与发信号之间请求超时/关闭」的竞态。前置门（发信号前 inflight≥1 且
//      主进程存活）+ kill 返回值 + 退出码 130（回收 handler 跑过）继续保留。
//
// 进程回收证明（attempt3/rework2 重写——覆盖脱组后代）：
//   - FixtureTracker 周期快照被测脚本的完整后代树（递归 pgrep -P，按 ppid
//     链追踪）——另建会话/进程组（detached）的后代同样会被登记；配合
//     pgrep -g 进程组与假引擎 pid 死亡核对。三者任一非空即泄漏。
//   - pgrep 只有退出码 1 视为「无匹配」；其余错误一律 fail-closed 判失败。
//   - 最终残留（树/进程组/marker）与任何查询失败都令最终结果失败。
//
// 收尾协议（attempt3/rework2——修 safeCleanup 异步未等就退出）：
//   - installSafeShutdown：单飞幂等清理；SIGINT/SIGTERM/未捕获异常路径都
//     等待 tracker.shutdown() 完成（SIGTERM 全树 → 等待 → 必要时 SIGKILL →
//     等待 → 确认死亡）并验证残留后才 process.exit；残留/查询失败退出码 1。
//   - 忽略 SIGTERM 的夹具（含脱组孙进程）由真实端到端测试覆盖
//     （fault-inject-selftest.mjs）。
//
// 入口（attempt3/rework2——修符号链接调用静默退出）：
//   - isEntryMain 用 realpathSync 解析 argv[1] 再与 import.meta.url 比较，
//     经符号链接调用时主流程照常执行（旧实现比对失败 → 主流程不跑、静默退 0）。
//
// 失败路径与假阳性的行为测试：scripts/evidence/fault-inject-selftest.mjs
import { execFileSync, spawn } from 'node:child_process'
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

export const MARKER = 'fake-engine-faultinject'

export const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

// 假引擎（本地夹具）：进程路径带 marker（补充查找用）。
//   mode=hang      ：什么都不做，永不写握手文件（用例 A：永不握手路径）。
//   mode=handshake ：listen 成功后写 engine.json + FAKE_ENGINE_HANDSHAKE_FILE，
//                    每请求记日志并维护 inflight 计数（+1/连接关闭 −1），
//                    永不响应（用例 B：握手完成、健康检查挂起路径）。
//   两模式启动都写 FAKE_ENGINE_STARTED_FILE（含 pid）。
//   SIGTERM 处理器写 FAKE_ENGINE_TEARDOWN_FILE（sigtermAt + 实时 inflight）
//   再退出——用例 B 的信号到达时刻同步证明用。内部不引用外部变量，避免模板插值。
const fakeEngineSource = `#!/usr/bin/env node
const fs = require('node:fs')
const path = require('node:path')
const http = require('node:http')
const mode = process.env.FAKE_ENGINE_MODE || 'hang'
const dataDir = process.env.IPCHECK_DATA_DIR
const startedFile = process.env.FAKE_ENGINE_STARTED_FILE
const teardownFile = process.env.FAKE_ENGINE_TEARDOWN_FILE
let inflight = 0
if (startedFile) {
  fs.writeFileSync(startedFile, JSON.stringify({ pid: process.pid, mode, at: new Date().toISOString() }))
}
process.on('SIGTERM', () => {
  // 同步协议：SIGTERM 来自主脚本 SIGINT 回收链 ⇒ 此刻 inflight 即
  // 「信号实际到达时健康请求是否仍挂起」的实测值。
  try {
    if (teardownFile) {
      fs.writeFileSync(teardownFile, JSON.stringify({ sigtermAt: new Date().toISOString(), inflight }))
    }
  } catch { /* 标记失败不影响退出 */ }
  process.exit(0)
})
if (mode === 'handshake') {
  const handshakeMarker = process.env.FAKE_ENGINE_HANDSHAKE_FILE
  const requestsLog = process.env.FAKE_ENGINE_REQUESTS_FILE
  const inflightFile = process.env.FAKE_ENGINE_INFLIGHT_FILE
  const writeInflight = () => {
    try { if (inflightFile) fs.writeFileSync(inflightFile, String(inflight)) } catch { /* 观察标记失败不影响夹具行为 */ }
  }
  const server = http.createServer((req) => {
    inflight += 1 // 请求开始：进入「等待响应」状态（本夹具永不响应）
    writeInflight()
    req.on('close', () => {
      inflight = Math.max(0, inflight - 1) // 客户端中止（如 fetch 超时）则不再算等待中
      writeInflight()
    })
    try {
      if (requestsLog) {
        fs.appendFileSync(requestsLog, JSON.stringify({ at: new Date().toISOString(), method: req.method, url: req.url, inflight }) + '\\n')
      }
    } catch { /* 日志失败不影响「永不响应」行为 */ }
    // 故意不调用 res.end：verify 的 fetch 挂起直至自身超时
  })
  server.listen(0, '127.0.0.1', () => {
    const info = JSON.stringify({
      pid: process.pid, port: server.address().port, token: 'settings-sched-token',
    })
    fs.writeFileSync(path.join(dataDir, 'engine.json'), info)
    if (handshakeMarker) fs.writeFileSync(handshakeMarker, info)
  })
}
setInterval(() => {}, 1000)
`

// ---------- pgrep 封装（fail-closed：仅退出码 1 = 无匹配） ----------
export function runPgrep(args, { pgrepBin = 'pgrep' } = {}) {
  try {
    const stdout = execFileSync(pgrepBin, args, { encoding: 'utf8', timeout: 8000 })
    const pids = String(stdout).split('\n').map((line) => line.trim()).filter(Boolean)
    return { ok: true, pids }
  } catch (error) {
    if (error && error.status === 1) return { ok: true, pids: [] }
    return {
      ok: false,
      pids: null,
      error: `pgrep 异常（exit=${error?.status ?? 'n/a'}）: ${error?.message ?? error}`,
    }
  }
}

export function listGroupSurvivors(pgid, options = {}) {
  return runPgrep(['-g', String(pgid)], options)
}

export function listMarkerSurvivors(marker, options = {}) {
  return runPgrep(['-f', marker], options)
}

export function listChildPids(pid, options = {}) {
  return runPgrep(['-P', String(pid)], options)
}

// 存活判定：ESRCH=死；僵尸（ps state Z）视为已回收；其余 fail-closed 视为存活。
export function isLiveProcess(pid) {
  try {
    process.kill(pid, 0)
  } catch (error) {
    if (error && error.code === 'ESRCH') return false
    return true
  }
  try {
    const state = execFileSync('ps', ['-o', 'state=', '-p', String(pid)], { encoding: 'utf8', timeout: 5000 }).trim()
    return !state.startsWith('Z')
  } catch {
    try {
      process.kill(pid, 0)
      return true
    } catch (error) {
      return !(error && error.code === 'ESRCH')
    }
  }
}

// 出生标记（f57 补充复核：启动身份辅助凭据）：登记时记录进程 lstart，发信号
// 前复核。机制限制（如实声明）：lstart 为秒级粒度，同秒内的复用可能产生相同
// 标记，本标记不是绝对判据；主凭据是所有权（Node 收割前内核不复用 pid）。
// ps 读不到时返回 null（调用方 fail-closed 处理，见 verifyIdentity）。
function readBirthmark(pid) {
  try {
    return execFileSync('ps', ['-o', 'lstart=', '-p', String(pid)], { encoding: 'utf8', timeout: 5000 }).trim()
  } catch {
    return null
  }
}

// ---------- 标记文件读取 ----------
export function readJsonMarker(file) {
  try {
    return JSON.parse(readFileSync(file, 'utf8'))
  } catch {
    return null
  }
}

export function readInflight(file) {
  try {
    const value = parseInt(readFileSync(file, 'utf8').trim(), 10)
    return Number.isFinite(value) ? value : null
  } catch {
    return null
  }
}

export function readFaultFromReport(file) {
  try {
    const report = JSON.parse(readFileSync(file, 'utf8'))
    return typeof report?.fault === 'string' ? report.fault : null
  } catch {
    return null
  }
}

// ---------- 信号发送（验证发送成功） ----------
export function sendSignal(child, sig = 'SIGINT') {
  let sent = false
  try {
    sent = child.kill(sig)
  } catch {
    sent = false
  }
  return { sent }
}

// ---------- 等待 ----------
export async function waitExit(child, timeoutMs) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if (child.exitCode !== null || child.signalCode !== null) {
      return { exited: true, code: child.exitCode, signal: child.signalCode }
    }
    await wait(100)
  }
  return { exited: false, code: null, signal: null }
}

export async function waitMarker(file, child, timeoutMs, parse = readJsonMarker) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if (child && (child.exitCode !== null || child.signalCode !== null)) {
      return { seen: false, value: null, reason: '被测脚本提前退出' }
    }
    const value = parse(file)
    if (value) return { seen: true, value, reason: '' }
    await wait(50)
  }
  return { seen: false, value: null, reason: '标记超时' }
}

// 阶段证明：轮询「握手标记 + /healthz 等待中请求（inflight≥1）」两级可观察标记。
export async function waitHealthCheckStageProof({ child, handshakeFile, requestsFile, inflightFile, timeoutMs }) {
  const deadline = Date.now() + timeoutMs
  let handshakeSeen = null
  while (Date.now() < deadline) {
    if (child.exitCode !== null || child.signalCode !== null) {
      return { proven: false, reason: '主脚本在阶段证明完成前自行退出' }
    }
    if (!handshakeSeen) handshakeSeen = readJsonMarker(handshakeFile)
    if (handshakeSeen && existsSync(requestsFile)) {
      const requests = readFileSync(requestsFile, 'utf8')
      const inflight = readInflight(inflightFile)
      if (requests.includes('/healthz') && inflight !== null && inflight >= 1) {
        return {
          proven: true,
          enginePid: handshakeSeen.pid,
          enginePort: handshakeSeen.port,
          inflight,
          reason: '',
        }
      }
    }
    await wait(50)
  }
  return { proven: false, reason: '阶段证明超时（握手标记或 /healthz 等待中请求未出现）' }
}

// ---------- 判定（纯函数，供行为测试覆盖假阳性与竞态） ----------
export function judgeCaseA(obs) {
  const reasons = []
  if (!obs.engineStarted?.seen) {
    reasons.push('假引擎启动标记未出现——无法证明假引擎确实启动')
  } else if (typeof obs.engineStarted.value?.pid !== 'number') {
    reasons.push('启动标记缺引擎 pid——无法追踪该进程是否回收')
  }
  if (!obs.outcome?.exited) {
    reasons.push('主脚本未退出')
  } else if (typeof obs.outcome.code !== 'number' || obs.outcome.code === 0) {
    reasons.push(`主脚本应以非零数字退出码走完握手超时路径（实际 code=${obs.outcome.code} signal=${obs.outcome.signal ?? '-'}）`)
  }
  const faultText = `${obs.jsonFault ?? ''}\n${obs.stderr ?? ''}`
  if (!faultText.includes('握手超时')) {
    reasons.push('未观察到「握手超时」证据（fault/输出），其他启动错误（code=1）不能算数')
  }
  if (obs.engineDead !== true) {
    reasons.push('假引擎进程未确认退出')
  }
  if (!obs.groupCheck?.ok) {
    reasons.push(`进程组存活检查失败（fail-closed）：${obs.groupCheck?.error ?? '未知'}`)
  } else if (obs.groupCheck.pids.length > 0) {
    reasons.push(`进程组残留：${obs.groupCheck.pids.join(',')}`)
  }
  if (!obs.treeCheck?.ok) {
    reasons.push(`进程树存活检查失败（fail-closed）：${obs.treeCheck?.error ?? '未知'}`)
  } else if (obs.treeCheck.residue?.length > 0) {
    reasons.push(`进程树残留（含脱组后代）：${obs.treeCheck.residue.join(',')}`)
  }
  return { ok: reasons.length === 0, reasons }
}

export function judgeCaseB(obs) {
  const reasons = []
  if (!obs.stageProven) {
    reasons.push('阶段证明未通过（不得盲发 SIGINT）')
  }
  if (!(typeof obs.inflightAtSignal === 'number' && obs.inflightAtSignal >= 1)) {
    reasons.push(`发信号前未确认 /healthz 请求仍在等待（inflight=${obs.inflightAtSignal}）`)
  }
  if (obs.sigintSent !== true) {
    reasons.push('SIGINT 未成功发送（kill 返回 false 或抛错）')
  }
  // 竞态排除（同步证明）：teardown 由 SIGINT 回收链 SIGTERM 引擎时写入，
  // 其 inflight 是信号实际到达并被处理时的实时值。仅凭发信号前的读数
  // 无法排除「读数后、信号到达前请求超时/关闭」的竞态。
  if (!(typeof obs.teardownInflight === 'number' && obs.teardownInflight >= 1)) {
    reasons.push(`信号实际到达时健康请求不处于等待中（teardownInflight=${obs.teardownInflight}）——竞态排除失败`)
  }
  if (!obs.outcome?.exited) {
    reasons.push('SIGINT 后主脚本未退出')
  } else if (obs.outcome.code !== 130) {
    reasons.push(`SIGINT 回收处理应以 130 退出（实际 code=${obs.outcome.code} signal=${obs.outcome.signal ?? '-'}，code=130 才能证明回收 handler 跑过）`)
  }
  if (obs.engineDead !== true) {
    reasons.push('假引擎进程未确认退出')
  }
  if (!obs.groupCheck?.ok) {
    reasons.push(`进程组存活检查失败（fail-closed）：${obs.groupCheck?.error ?? '未知'}`)
  } else if (obs.groupCheck.pids.length > 0) {
    reasons.push(`进程组残留：${obs.groupCheck.pids.join(',')}`)
  }
  if (!obs.treeCheck?.ok) {
    reasons.push(`进程树存活检查失败（fail-closed）：${obs.treeCheck?.error ?? '未知'}`)
  } else if (obs.treeCheck.residue?.length > 0) {
    reasons.push(`进程树残留（含脱组后代）：${obs.treeCheck.residue.join(',')}`)
  }
  return { ok: reasons.length === 0, reasons }
}

// ---------- 夹具登记、进程树追踪与幂等安全回收 ----------
export class FixtureTracker {
  // identityPatterns：命令行证明材料（如临时工作目录路径 / 引擎 marker）。
  // 命令行包含任一模式的 pid 视为「可证明属于本夹具」；不配置则只依赖
  // 所有权与新鲜血统两种证明。
  constructor({ pollMs = 120, pgrepBin = 'pgrep', identityPatterns = [] } = {}) {
    this.roots = new Map() // pid -> child
    this.pgroups = new Set() // detached 启动 ⇒ pgid = child.pid
    this.treePids = new Set() // 实际观测到的全部后代（含脱组 detached 后代）
    this.queryFailures = []
    this.identityFailures = [] // 发信号前无法证明身份而拒绝发信号的 pid（安全失败）
    this.identityPatterns = identityPatterns
    this.closing = false // shutdown 开始后置位：拒绝登记新夹具（防漏回收竞态）
    this.birthmarks = new Map() // pid -> lstart（启动身份凭据）
    this.pollMs = pollMs
    this.pgrepBin = pgrepBin
    this.pollTimer = null
    this.killPromise = null
  }

  canTrack() {
    return !this.closing
  }

  beginClose() {
    this.closing = true
  }

  track(child) {
    if (this.closing) {
      // f57 补充复核：shutdown 进行中登记的新夹具可能落在两波之后被漏回收——
      // 直接拒绝登记，交由调用方跳过启动。
      this.identityFailures.push({ pid: child.pid, reason: 'shutdown 已开始，拒绝登记新夹具' })
      return false
    }
    this.roots.set(child.pid, child)
    this.pgroups.add(child.pid)
    this.treePids.add(child.pid)
    const birthmark = readBirthmark(child.pid)
    if (birthmark) this.birthmarks.set(child.pid, birthmark)
    child.once('exit', () => this.roots.delete(child.pid))
    this.startPolling()
    return child
  }

  startPolling() {
    if (this.pollTimer) return
    this.pollTimer = setInterval(() => this.snapshotTree(), this.pollMs)
    if (typeof this.pollTimer.unref === 'function') this.pollTimer.unref()
  }

  stopPolling() {
    if (this.pollTimer) {
      clearInterval(this.pollTimer)
      this.pollTimer = null
    }
  }

  // 递归 pgrep -P：按 ppid 链追踪完整后代树。另建会话/进程组的后代
  // （detached）只要父进程还活着就会被登记——随后即使脱组/被收养也能查到。
  snapshotTree() {
    const queue = [...this.roots.keys()]
    const seen = new Set()
    while (queue.length > 0) {
      const pid = queue.pop()
      if (seen.has(pid)) continue
      seen.add(pid)
      const result = listChildPids(pid, { pgrepBin: this.pgrepBin })
      if (!result.ok) {
        this.queryFailures.push(`pgrep -P ${pid}: ${result.error}`)
        continue
      }
      for (const raw of result.pids) {
        const childPid = Number(raw)
        if (!Number.isInteger(childPid) || childPid <= 0) {
          this.queryFailures.push(`pgrep -P ${pid} 返回非法 pid: ${raw}`)
          continue
        }
        this.treePids.add(childPid)
        queue.push(childPid)
      }
    }
  }

  // 发送信号前核验 PID 身份，防止 pid/pgid 被系统复用后误杀无关进程。
  // 证明途径（任一即可）：
  //   1. 所有权：pid 是本 tracker 登记的根子进程，且 ChildProcess 仍存活
  //      （exitCode/signalCode 均为 null——进程被收割前内核不会复用其 pid）。
  //   2. 新鲜血统：pid 出现在「从仍存活的根出发」的 pgrep -P 后代遍历里。
  //      被复用的 pid 不会是我们活着的根的后代，天然被排除。
  //   3. 命令行：ps command= 包含 identityPatterns 之一（工作目录 / marker）。
  // 三者都无法证明 ⇒ 拒绝发信号（安全失败）：记入 identityFailures；
  // 若该 pid 仍存活，verifyNoResidue 会把它算作残留令最终结果失败。
  verifyIdentity(pids) {
    // f57 审查②（控制流）：失配或出生标记无法复核的 pid 进入 blocked 集合，
    // 在【全部替代路径】（血统/命令行）中排除——绝不因后续路径而重新获准。
    // 机制限制（如实声明）：ps lstart 为秒级粒度，同秒内的复用无法据此区分；
    // 出生标记只是辅助复核，主凭据是所有权（Node 收割前内核不复用 pid）。
    // 「检查到发信号之间」存在无 pidfd 平台不可根除的微小 TOCTOU；策略是
    // 宁可拒绝发信号导致最终失败，绝不盲杀。
    const proven = new Set()
    const blocked = new Set()
    for (const pid of pids) {
      const child = this.roots.get(pid)
      if (child && child.exitCode === null && child.signalCode === null) {
        const birthmark = this.birthmarks.get(pid)
        if (birthmark) {
          const current = readBirthmark(pid)
          if (!current) {
            // 出生标记无法复核（ps 失败）：fail-closed，全部路径排除。
            blocked.add(pid)
            this.identityFailures.push({ pid, reason: '出生标记无法复核（ps 读取失败），拒绝发信号' })
            this.queryFailures.push(`pid ${pid} 出生标记无法复核`)
            continue
          }
          if (current !== birthmark) {
            // lstart 变化 ⇒ pid 疑似被复用（秒级粒度内同值不能证明未复用，
            // 变化则基本确定复用）：fail-closed，全部路径排除。
            blocked.add(pid)
            this.identityFailures.push({ pid, reason: '出生标记(lstart)变化，pid 疑似被复用，拒绝发信号' })
            this.queryFailures.push(`pid ${pid} 出生标记变化（疑似复用）`)
            continue
          }
        }
        proven.add(pid)
      }
    }
    const pending = [...pids].filter((pid) => !proven.has(pid) && !blocked.has(pid))
    if (pending.length === 0) return proven
    // 新鲜血统遍历：只从仍存活的根出发（快照里的旧链不算证据）；
    // blocked 根不入队——其「后代」可能属于复用后的新进程。
    const lineage = new Set()
    const queue = [...this.roots.keys()].filter((pid) => {
      if (blocked.has(pid)) return false
      const child = this.roots.get(pid)
      return child && child.exitCode === null && child.signalCode === null
    })
    const seen = new Set()
    while (queue.length > 0) {
      const pid = queue.pop()
      if (seen.has(pid)) continue
      seen.add(pid)
      lineage.add(pid)
      const result = listChildPids(pid, { pgrepBin: this.pgrepBin })
      if (!result.ok) {
        // f57 补充复核①：身份核验期间的查询失败同样计入 queryFailures
        // （累计通道）——即使后续查询恢复且表面无残留，最终结果仍必须失败。
        this.queryFailures.push(`身份核验血统遍历失败（pgrep -P ${pid}）: ${result.error}`)
        this.identityFailures.push({ pid, reason: `身份核验血统遍历失败（pgrep -P ${pid}）: ${result.error}` })
        continue
      }
      for (const raw of result.pids) {
        const childPid = Number(raw)
        if (Number.isInteger(childPid) && childPid > 0) queue.push(childPid)
      }
    }
    for (const pid of pending) {
      if (blocked.has(pid)) continue // 双保险：blocked 不得经血统/命令行翻案
      if (lineage.has(pid)) { proven.add(pid); continue }
      let provenByCommand = false
      if (this.identityPatterns.length > 0) {
        try {
          const command = execFileSync('ps', ['-o', 'command=', '-p', String(pid)], { encoding: 'utf8', timeout: 5000 })
          if (this.identityPatterns.some((pattern) => command.includes(pattern))) provenByCommand = true
        } catch { /* 读不到命令行 ⇒ 无法证明 */ }
      }
      if (provenByCommand) {
        proven.add(pid)
      } else {
        this.identityFailures.push({ pid, reason: '无法证明属于本夹具（所有权/新鲜血统/命令行均未命中），拒绝发信号' })
      }
    }
    return proven
  }

  // 幂等单飞：重复调用返回同一个 promise。SIGTERM 全树/全组 → 等待 →
  // 必要时 SIGKILL → 等待 → 再快照。忽略 SIGTERM 的夹具由 SIGKILL 兜底。
  // 每一轮信号前都重新核验身份；组信号仅在「组长是本 tracker 登记且仍存活
  // 的根子进程」时使用——组长退出后其 pgid 可能被复用，-pgid 会误杀无关进程组。
  killAll() {
    if (!this.killPromise) {
      this.killPromise = (async () => {
        try {
          const wave = async (signal) => {
            this.snapshotTree()
            const targets = new Set(this.treePids)
            // f57 审查①：组成员查询失败 ⇒ 成员集合未知，本轮【禁止组信号】
            //（查询失败计入 queryFailures，最终结果必然失败——安全失败优先）。
            let membersKnown = true
            const groupMembers = new Map() // pgid -> 成员清单（仅记录查询成功的组）
            for (const pgid of this.pgroups) {
              const survivors = listGroupSurvivors(pgid, { pgrepBin: this.pgrepBin })
              if (survivors.ok) {
                const memberPids = []
                for (const raw of survivors.pids) {
                  const pid = Number(raw)
                  if (Number.isInteger(pid) && pid > 0) { targets.add(pid); memberPids.push(pid) }
                }
                groupMembers.set(pgid, memberPids)
              } else {
                membersKnown = false
                this.queryFailures.push(`pgrep -g ${pgid}: ${survivors.error}`)
              }
            }
            const proven = this.verifyIdentity(targets)
            // f57 审查①：存在未证明的存活成员 ⇒ 无法证明进程组独属于本夹具，
            // 同样禁止组信号（宁可逐 pid 慢，不可组杀误杀）。
            const unprovenAlive = [...targets].some((pid) => !proven.has(pid) && isLiveProcess(pid))
            // f57 attempt2：组决策先行（只记录将发信号的组），逐 pid 复验与发送
            // 居中，组信号最后发——复验最贴近各发送时刻，且组长被组信号杀死后
            // 不影响已完成的逐 pid 复验；组信号被拒的组，其成员不进覆盖集。
            const groupSignals = []
            for (const pgid of this.pgroups) {
              const leader = this.roots.get(pgid)
              const leaderOwned = leader && leader.exitCode === null && leader.signalCode === null && proven.has(pgid)
              if (leaderOwned && membersKnown && !unprovenAlive) {
                groupSignals.push(pgid)
              } else if (leaderOwned) {
                this.identityFailures.push({ pid: pgid, reason: `组成员未知或含未证明存活成员，拒绝 ${signal} 组信号（安全失败），改用逐 pid` })
              } else if (this.pgroups.has(pgid)) {
                this.identityFailures.push({ pid: pgid, reason: `组长不在册或已退出，跳过 ${signal} 组信号（防 pgid 复用误杀），改用逐 pid` })
              }
            }
            const groupCovered = new Set()
            for (const pgid of groupSignals) {
              for (const pid of groupMembers.get(pgid) ?? []) groupCovered.add(pid)
            }
            // 逐 pid：跳过组信号已覆盖者；发送前【立即重新核验身份】——快照可能
            // 过期（退出/复用/血统漂移），只对「此刻仍可证明」的 pid 发信号；
            // 复验拒绝即安全失败（留痕，宁失败不盲杀）。
            for (const pid of proven) {
              if (groupCovered.has(pid)) continue
              const recheck = this.verifyIdentity([pid])
              if (!recheck.has(pid)) {
                this.identityFailures.push({ pid, reason: `逐 pid 发送前身份复验未通过，放弃 ${signal}（安全失败）` })
                continue
              }
              try { process.kill(pid, signal) } catch { /* 已退出 */ }
            }
            for (const pgid of groupSignals) {
              try { process.kill(-pgid, signal) } catch { /* 组已空 */ }
            }
          }
          await wave('SIGTERM')
          await wait(400)
          await wave('SIGKILL')
          await wait(300)
          this.snapshotTree()
        } finally {
          this.stopPolling()
          // f57 补充复核②：完成即复位——单飞只覆盖「并发期间」；之后的新调用
          // （如 case B 的应急/finally 清理）必须开新波，不得复用已完成的旧 promise。
          this.killPromise = null
        }
      })()
    }
    return this.killPromise
  }

  // 残留与查询失败必须可判失败：树/组任一存活 pid 即残留；任何查询失败入账。
  verifyNoResidue() {
    const residue = new Set()
    for (const pid of this.treePids) {
      if (isLiveProcess(pid)) residue.add(String(pid))
    }
    for (const pgid of this.pgroups) {
      const result = listGroupSurvivors(pgid, { pgrepBin: this.pgrepBin })
      if (!result.ok) {
        this.queryFailures.push(`pgrep -g ${pgid}: ${result.error}`)
      } else {
        for (const pid of result.pids) residue.add(String(pid))
      }
    }
    return {
      ok: residue.size === 0 && this.queryFailures.length === 0,
      residue: [...residue],
      queryFailures: this.queryFailures,
      identityFailures: this.identityFailures,
    }
  }

  // f57 补充复核：killAll 两波与 verify 之间登记的新夹具可能逃过回收——
  // 借「killPromise 完成即复位」做有界重扫：每轮全新 killAll + 残留核验，
  // 最多 3 轮；仍未干净则如实返回失败（退出码 1），绝不带泄漏退出。
  async shutdown() {
    let verdict = null
    for (let round = 0; round < 3; round++) {
      await this.killAll()
      verdict = this.verifyNoResidue()
      if (verdict.ok) return verdict
    }
    return verdict
  }
}

export function cleanupWorkDir(workDir) {
  try {
    rmSync(workDir, { recursive: true, force: true })
    return { removed: true }
  } catch (error) {
    return { removed: false, error: String(error?.message ?? error) }
  }
}

// f57 审查③：可复用的幂等清理包装。失败必须被消费——记入 failures（跨重试
// 累计、保留诊断）：首次失败后即使重试成功，failures 非空仍会令最终结果失败。
// 返回 { ok, error } 供 installSafeShutdown 的 extraCleanup 协议直接消费。
export function createCleanupOnce(workDir, failures) {
  let cleaned = false
  return () => {
    if (cleaned) return { ok: true, error: null }
    const result = cleanupWorkDir(workDir)
    cleaned = result.removed === true
    if (!result.removed) {
      const message = `工作目录清理失败（残留 ${workDir}）: ${result.error ?? '未知'}`
      failures.push(message)
      console.error(`[fault-inject] ${message}`)
    }
    return { ok: result.removed === true, error: result.error ?? null }
  }
}

// 收尾协议（attempt3/rework2；f57 修复：附加清理失败必须进入最终失败）：
// 单飞幂等；等待清理完成并验证残留后才退出。残留或查询失败 ⇒ 退出码 1
// （最终结果失败），绝不「发起异步清理后立刻退出」。
// extraCleanup 可返回 { ok, error }（或抛异常/返回 undefined）：
//   ok=false 或抛异常 ⇒ 诊断写入 stderr 并以退出码 1 结束——清理失败
//   不允许被吞成「成功」；旧实现的 catch 静默吞异常已删除。
export function installSafeShutdown(tracker, { extraCleanup } = {}) {
  let shutdownPromise = null
  const shutdown = (code) => {
    if (!shutdownPromise) {
      tracker.beginClose() // 信号收尾开始：拒绝登记新夹具（防两波之间的漏回收竞态）
      shutdownPromise = (async () => {
        const result = await tracker.shutdown()
        let extra = { ok: true, error: null }
        if (extraCleanup) {
          try {
            const returned = extraCleanup()
            if (returned && typeof returned === 'object' && 'ok' in returned) {
              extra = { ok: returned.ok === true, error: returned.error ?? null }
            }
          } catch (error) {
            extra = { ok: false, error: `extraCleanup 异常: ${error?.stack ?? error}` }
          }
        }
        if (!extra.ok) {
          console.error(`[fault-inject] 附加清理失败（最终结果失败）: ${extra.error ?? '未知'}`)
        }
        process.exit(result.ok && extra.ok ? code : 1)
      })()
      shutdown.promise = shutdownPromise // 供主流程在 closing 时让位等待
    }
    return shutdownPromise
  }
  process.on('SIGINT', () => { void shutdown(130) })
  process.on('SIGTERM', () => { void shutdown(143) })
  process.on('uncaughtException', () => { void shutdown(1) })
  process.on('unhandledRejection', () => { void shutdown(1) })
  return shutdown
}

// 入口判定（attempt3/rework2）：argv[1] 经符号链接指向本文件时也必须成立。
// 旧实现直接比对 import.meta.url 与 argv[1] 的 href，符号链接调用会静默不跑主流程。
export function isEntryMain(argv1, metaUrl = import.meta.url) {
  if (!argv1) return false
  try {
    return metaUrl === pathToFileURL(realpathSync(argv1)).href
  } catch {
    try {
      return metaUrl === pathToFileURL(path.resolve(argv1)).href
    } catch {
      return false
    }
  }
}

// ---------- 主流程（仅直接运行时执行；selftest import 时不触发） ----------
function spawnVerify({ verifyScript, fakeEngine, outPath, mode, extraEnv, tracker }) {
  // f57 审查②（控制流）：shutdown 开始后禁止启动任何新子进程——即使调用方
  // 漏检，这里也是最后一道闸（抛错交由 main 的 try/finally 收尾路径处理）。
  if (tracker && !tracker.canTrack()) {
    throw new Error('shutdown 已开始：拒绝启动新子进程（防未登记泄漏）')
  }
  const child = spawn(process.execPath, [verifyScript, outPath], {
    env: {
      ...process.env,
      IPCHECK_ENGINE_BIN: fakeEngine, // 只注入本地假引擎夹具，真实引擎不参与本核查
      FAKE_ENGINE_MODE: mode, // 用例 A 显式 hang / 用例 B 显式 handshake
      ...extraEnv,
    },
    stdio: ['ignore', 'pipe', 'pipe'],
    detached: true, // 独立进程组：进程组检查辅助整树回收（不作为唯一依据）
  })
  const output = { stdout: '', stderr: '' }
  child.stdout.on('data', (chunk) => { output.stdout += chunk })
  child.stderr.on('data', (chunk) => { output.stderr += chunk })
  tracker.track(child)
  return { child, output, pgid: child.pid }
}

async function main() {
  const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..')
  const verifyScript = path.join(root, 'scripts', 'evidence', 'verify-settings-scheduler.mjs')
  const workDir = mkdtempSync(path.join(tmpdir(), 'ipcheck-faultinject-'))
  const fakeEngine = path.join(workDir, MARKER)
  writeFileSync(fakeEngine, fakeEngineSource)
  chmodSync(fakeEngine, 0o755)
  const reportDir = path.join(root, 'docs', 'evidence', 'settings-scheduler')
  mkdirSync(reportDir, { recursive: true })

  // f57 审查③ + 补充复核③：命令行凭据只用本轮唯一的 mkdtemp 工作目录路径。
  // 裸 MARKER（fake-engine-faultinject）跨运行共用——若作为凭据，pid 复用为
  // 另一轮同名夹具时会被误认；workDir 路径每轮唯一，可区分本轮实例。
  const tracker = new FixtureTracker({ identityPatterns: [workDir] })
  const cleanupFailures = []
  const cleanupWorkDirOnce = createCleanupOnce(workDir, cleanupFailures)
  // 本核查脚本自身的中断/异常路径：等待幂等清理完成并验证后才退出
  const shutdownHook = installSafeShutdown(tracker, { extraCleanup: cleanupWorkDirOnce })

  const findings = []
  const caseRecords = []
  let ok = true

  try {
    // ---------- 用例 A：显式 hang（永不握手）→ 握手超时路径 ----------
    {
      if (!tracker.canTrack()) {
        // f57 审查②（控制流）：必须真正跳过——不得继续 spawnVerify。
        ok = false
        findings.push('caseA: shutdown 已开始（收到信号），跳过本用例启动')
        console.error('[fault-inject] caseA: shutdown 已开始（收到信号），跳过本用例启动')
      } else {
      const baseline = {
        sampledAt: new Date().toISOString(),
        markerPidsBefore: listMarkerSurvivors(MARKER),
      }
      const outA = path.join(workDir, 'case-a.json')
      const startedFile = path.join(workDir, 'case-a-started.json')
      const teardownFile = path.join(workDir, 'case-a-teardown.json')
      const { child: script, output, pgid } = spawnVerify({
        verifyScript, fakeEngine, outPath: outA, mode: 'hang',
        extraEnv: { FAKE_ENGINE_STARTED_FILE: startedFile, FAKE_ENGINE_TEARDOWN_FILE: teardownFile },
        tracker,
      })
      const started = await waitMarker(startedFile, script, 15_000)
      let outcome = await waitExit(script, 45_000) // 握手 15s 超时 + 余量
      if (!outcome.exited) {
        // f57 审查②：应急回收必须走身份守卫路径（killAll 内核验所有权/血统/
        // 命令行并守卫组信号），不得绕过验证直接 -pgid 组杀。
        await tracker.killAll()
        outcome = await waitExit(script, 10_000)
        ok = false
        findings.push('caseA: 主脚本未在时限内退出（握手超时后应异常退出），已按身份核验路径回收')
      }
      const jsonFault = readFaultFromReport(outA)
      const enginePid = typeof started.value?.pid === 'number' ? started.value.pid : null
      const engineDead = enginePid !== null ? !isLiveProcess(enginePid) : false
      const groupCheck = listGroupSurvivors(pgid)
      tracker.snapshotTree()
      const treeCheck = tracker.verifyNoResidue()
      const verdict = judgeCaseA({
        engineStarted: started,
        outcome,
        jsonFault,
        stderr: output.stderr,
        engineDead,
        groupCheck,
        treeCheck,
      })
      if (!verdict.ok) {
        ok = false
        for (const reason of verdict.reasons) findings.push(`caseA: ${reason}`)
      } else {
        findings.push(`caseA: 假引擎启动（pid=${enginePid}）→ 真实经历握手超时（fault/输出含「握手超时」）→ 非零退出 code=${outcome.code}`)
        findings.push('caseA: 假引擎 pid 已死亡，进程组与进程树（含脱组后代）均无残留')
      }
      caseRecords.push({
        id: 'A', mode: 'hang', path: '永不握手 → 握手超时',
        baseline,
        pgid,
        engineStarted: started,
        enginePid, engineDead,
        exit: outcome,
        faultEvidence: { jsonFault, stderr: output.stderr.slice(-500) },
        groupCheck,
        treeCheck,
        verdict,
      })
      }
    }

    // ---------- 用例 B：显式 handshake（握手完成、健康检查挂起）→ SIGINT 信号路径 ----------
    {
      if (!tracker.canTrack()) {
        // f57 审查②（控制流）：必须真正跳过——不得继续 spawnVerify。
        ok = false
        findings.push('caseB: shutdown 已开始（收到信号），跳过本用例启动')
        console.error('[fault-inject] caseB: shutdown 已开始（收到信号），跳过本用例启动')
      } else {
      const baseline = {
        sampledAt: new Date().toISOString(),
        markerPidsBefore: listMarkerSurvivors(MARKER),
      }
      const outB = path.join(workDir, 'case-b.json')
      const startedFile = path.join(workDir, 'case-b-started.json')
      const handshakeFile = path.join(workDir, 'case-b-handshake.json')
      const requestsFile = path.join(workDir, 'case-b-requests.log')
      const inflightFile = path.join(workDir, 'case-b-inflight.txt')
      const teardownFile = path.join(workDir, 'case-b-teardown.json')
      const { child: script, output, pgid } = spawnVerify({
        verifyScript, fakeEngine, outPath: outB, mode: 'handshake',
        extraEnv: {
          FAKE_ENGINE_STARTED_FILE: startedFile,
          FAKE_ENGINE_HANDSHAKE_FILE: handshakeFile,
          FAKE_ENGINE_REQUESTS_FILE: requestsFile,
          FAKE_ENGINE_INFLIGHT_FILE: inflightFile,
          FAKE_ENGINE_TEARDOWN_FILE: teardownFile,
        },
        tracker,
      })
      const started = await waitMarker(startedFile, script, 15_000)
      const stage = await waitHealthCheckStageProof({
        child: script, handshakeFile, requestsFile, inflightFile, timeoutMs: 30_000,
      })
      const inflightAtSignal = stage.proven ? readInflight(inflightFile) : null
      const aliveAtSignal = script.exitCode === null && script.signalCode === null
      let sigintSent = false
      let sigintSendDetail = '未发送（前置条件不满足）'
      let inflightAfterSend = null
      let outcome = { exited: true, code: null, signal: null }
      if (!stage.proven || !(typeof inflightAtSignal === 'number' && inflightAtSignal >= 1) || !aliveAtSignal) {
        // f57 审查②：同上，应急回收走身份守卫路径，不直接组杀。
        await tracker.killAll()
        outcome = await waitExit(script, 10_000)
        ok = false
        findings.push(`caseB: 发信号前置条件不满足，未发送 SIGINT（stage=${stage.reason || (stage.proven ? 'proven' : 'unproven')} inflight=${inflightAtSignal} alive=${aliveAtSignal}）`)
      } else {
        const sendResult = sendSignal(script, 'SIGINT')
        sigintSent = sendResult.sent
        sigintSendDetail = sendResult.sent ? 'kill(SIGINT) 返回 true（发送成功）' : 'kill(SIGINT) 返回 false（发送失败）'
        inflightAfterSend = readInflight(inflightFile) // 括号证据（辅助）
        outcome = await waitExit(script, 15_000)
        if (!outcome.exited) {
          // f57 审查②：同上，应急回收走身份守卫路径，不直接组杀。
          await tracker.killAll()
          await waitExit(script, 10_000)
        }
      }
      // 同步证明：teardown 由 SIGINT 回收链 SIGTERM 引擎时写入，
      // inflight 是信号实际到达并被处理时的实测值。
      const teardown = readJsonMarker(teardownFile)
      const teardownInflight = typeof teardown?.inflight === 'number' ? teardown.inflight : null
      const enginePid = typeof stage.enginePid === 'number' ? stage.enginePid
        : (typeof started.value?.pid === 'number' ? started.value.pid : null)
      const engineDead = enginePid !== null ? !isLiveProcess(enginePid) : false
      const groupCheck = listGroupSurvivors(pgid)
      tracker.snapshotTree()
      const treeCheck = tracker.verifyNoResidue()
      const verdict = judgeCaseB({
        stageProven: stage.proven,
        inflightAtSignal,
        sigintSent,
        teardownInflight,
        outcome,
        engineDead,
        groupCheck,
        treeCheck,
      })
      if (!verdict.ok) {
        ok = false
        for (const reason of verdict.reasons) findings.push(`caseB: ${reason}`)
      } else {
        findings.push(`caseB: 阶段证明通过（假引擎 pid=${enginePid} port=${stage.enginePort} 已握手；/healthz 等待中 inflight=${stage.inflight}）`)
        findings.push(`caseB: ${sigintSendDetail}；SIGINT 后主脚本退出 code=${outcome.code}（130=回收处理跑过）`)
        findings.push(`caseB: 竞态排除——SIGINT 到达时刻引擎 teardown inflight=${teardownInflight}（健康请求仍挂起）`)
        findings.push('caseB: 假引擎 pid 已死亡，进程组与进程树（含脱组后代）均无残留')
      }
      caseRecords.push({
        id: 'B', mode: 'handshake', path: '握手完成 → 健康检查挂起 → SIGINT',
        baseline,
        pgid,
        engineStarted: started,
        stageProof: stage,
        inflightAtSignal,
        aliveAtSignal,
        sigintSent,
        sigintSendDetail,
        inflightAfterSend,
        teardown, // { sigtermAt, inflight }：信号到达时刻的同步证据
        teardownInflight,
        exit: outcome,
        enginePid, engineDead,
        groupCheck,
        treeCheck,
        outputExcerpt: output.stderr.slice(-500),
        verdict,
      })
      }
    }
  } finally {
    // 成功/失败/异常任何路径：等待幂等清理完成（SIGTERM→SIGKILL→确认）后继续
    await tracker.killAll()
    cleanupWorkDirOnce()
    if (tracker.closing && shutdownHook.promise) {
      // f57 审查②（控制流）：信号收尾已开始——退出码归收尾路径（130/143/1），
      // 主流程不得用自身 ok 状态抢先 exit（否则信号路径被 main 的退出码覆盖）。
      await shutdownHook.promise
    }
  }

  // 信号收尾开始 ⇒ 让位给收尾路径退出（130/143/1），不写报告不抢退出码
  if (tracker.closing && shutdownHook.promise) {
    await shutdownHook.promise
  }

  // 最终残留、查询失败与清理失败必须令最终结果失败
  const finalCleanup = cleanupWorkDirOnce()
  const finalTree = tracker.verifyNoResidue()
  const finalMarker = listMarkerSurvivors(MARKER)
  const finalResidueCheck = {
    tree: finalTree,
    marker: finalMarker,
    workDirCleanup: finalCleanup,
    cleanupFailures,
    ok: finalTree.ok && finalMarker.ok && finalMarker.pids.length === 0
      && finalCleanup.ok && cleanupFailures.length === 0 && tracker.queryFailures.length === 0,
  }
  if (!finalResidueCheck.ok) {
    ok = false
    findings.push(`最终残留/查询/清理检查失败（tree=${JSON.stringify(finalTree)} marker=${JSON.stringify(finalMarker)} workDirCleanup=${JSON.stringify(finalCleanup)}）`)
  } else {
    findings.push('最终检查：进程树/进程组/marker 均无残留、无查询失败、工作目录已清理')
  }

  const report = {
    generatedAt: new Date().toISOString(),
    marker: MARKER,
    engineUnderTest: `本地假引擎夹具（临时 node 脚本，marker=${MARKER}，仅监听 127.0.0.1）`,
    realEngineScope: '真实引擎（生产二进制）不在本核查范围；真实引擎核查由 verify-settings-scheduler.mjs（无故障注入路径）承担。本脚本不访问真实外部 IP。',
    caseBStageProofMechanism: '假引擎写 FAKE_ENGINE_HANDSHAKE_FILE（握手完成）+ inflight 等待计数与逐请求日志（观察到 /healthz 且 inflight≥1 ⇒ 主脚本挂起于健康检查轮询）；发 SIGINT 前重读 inflight≥1 并校验 kill 返回值，全程轮询可观察标记、无固定 sleep。',
    caseBSyncProof: 'SIGINT 经主脚本回收链 SIGTERM 假引擎，引擎 SIGTERM 处理器写 teardown 标记（实时 inflight）；teardownInflight≥1 证明信号实际到达并被处理时健康请求仍挂起，排除「读 inflight 与发信号之间请求超时/关闭」竞态（fault-inject-selftest.mjs 有该竞态反例测试）。',
    reclamationModel: '启动被测脚本前采基线；FixtureTracker 周期快照递归 pgrep -P 完整后代树（含另建会话/进程组的脱组后代）+ pgrep -g 进程组 + 假引擎 pid 死亡核对；killAll 幂等单飞 SIGTERM→等待→SIGKILL→等待→确认；pgrep 仅 exit=1 视为无匹配，其余 fail-closed。',
    shutdownProtocol: 'installSafeShutdown：SIGINT/SIGTERM/未捕获异常 → 等待 tracker.shutdown 完成并验证残留后才 process.exit；残留/查询失败退出码 1。忽略 SIGTERM 的夹具由 SIGKILL 兜底，端到端测试覆盖。',
    entryPoint: 'isEntryMain 用 realpathSync 解析 argv[1]：经符号链接调用时主流程照常执行（修复旧版静默不跑）。',
    selftest: 'scripts/evidence/fault-inject-selftest.mjs（node --test；失败路径、假阳性与竞态的行为测试）',
    cases: findings,
    caseRecords,
    finalResidueCheck,
    ok,
  }
  const reportPath = path.join(reportDir, 'fault-inject-check.json')
  writeFileSync(reportPath, `${JSON.stringify(report, null, 2)}\n`)
  for (const line of findings) console.log(`[fault-inject] ${line}`)
  console.log(`[fault-inject] 报告：${reportPath}`)
  process.exit(ok ? 0 : 1)
}

if (isEntryMain(process.argv[1])) {
  main().catch((error) => {
    console.error(`[fault-inject] 未处理异常: ${error?.stack ?? error}`)
    process.exit(1)
  })
}
