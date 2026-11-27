// 故障注入核查的行为测试（任务 5ece30bedd8dff9888f563cb attempt3/rework2）：
// 针对失败路径、假阳性与竞态，用真实子进程 + 可注入假 pgrep 覆盖：
//   1. pgrep fail-closed：仅退出码 1 = 无匹配；exit≠0/1、二进制缺失判失败。
//   2. 用例 A 假阳性排除：其他启动错误 code=1 必须判失败。
//   3. 用例 B 假阳性 + 竞态排除：阶段未证明 / inflight=0 / kill 失败 /
//      退出码非 130 / teardownInflight=0（信号到达时请求已关）均判失败；
//      即使发信号前读数为 1（陈旧读数），teardown=0 也不能假通过。
//   4. SIGINT 发送返回值必须被验证（已死进程 kill 返回 false ⇒ 失败）。
//   5. 进程组整树回收（同组孙进程）。
//   6. 脱组后代反例：detached 孙进程不在被测进程组内（pgrep -g 看不见），
//      进程树追踪必须看得见并回收；夹具与孙进程都忽略 SIGTERM（练 SIGKILL 升级）。
//   7. 忽略 SIGTERM 的真实端到端收尾：harness 收 SIGINT/SIGTERM → 等待幂等
//      清理完成、确认夹具（含脱组孙进程）死亡后才退出（130/143）。
//   8. 竞态真实子进程时序：请求在信号到达前关闭 ⇒ teardownInflight=0 ⇒ 判失败。
//   9. waitHealthCheckStageProof：inflight=0 不判 proven。
//  10. cleanupWorkDir / readInflight 边界。
//  11. 符号链接入口：isEntryMain 经符号链接解析成立（修复静默退出）。
//  12. verifyNoResidue：残留/查询失败必须令结果失败。
//  13. installSafeShutdown：extraCleanup 抛异常/返回失败 ⇒ 退出码 1（清理失败
//      不许被吞成成功）；返回 ok ⇒ 正常退出码（负向 + 正向对照）。
//  14. 身份核验：无证 pid（等价 pid 复用/陈旧条目）绝不被误杀，身份失败留痕，
//      且该存活无证进程令最终结果失败（安全失败）。
//  15. 组成员查询失败 ⇒ 禁止组信号（fail-closed），查询失败计入最终结果。
//  16. 组内含未证明存活成员 ⇒ 禁止组信号（防组杀误伤），只逐 pid 回收。
//  17. 查询失败后恢复 ⇒ 结果仍失败（失败累计，不因恢复洗白）。
//  18. createCleanupOnce：首次清理失败后重试成功 ⇒ 仍失败且保留诊断。
//  19. 身份核验血统遍历失败 ⇒ 计入 queryFailures：即使后续无残留，最终结果
//      仍必须失败（补充复核①）。
//  20. killPromise 完成即复位：前一波清理后再 track 的新夹具，第二次 killAll
//      必须真实开新波回收（补充复核②——A 超时应急后 B 不漏回收）。
//  21. 命令行凭据按本轮唯一工作目录判定：跨轮同名夹具（不同工作目录）不得
//      被误认（补充复核③——防 pid 复用为另一轮同名实例）。
//  22. killAll 两波之后新登记的夹具，由 shutdown 有界重扫回收（补充复核——
//      信号与新夹具并发不漏回收）。
//  23. beginClose 后拒绝登记新夹具（spawn 闸门）。
//  24. 出生标记失配 ⇒ 全部替代路径排除、不发信号、安全失败。
//  25. 出生标记无法复核（ps 读取失败）⇒ 同上（fail-closed）。
//  26. 真实 main 信号竞态：SIGINT 落在用例 A ⇒ 130 退出、caseB 不启动、
//      无任何本核查残留进程。
//  27. 组覆盖记账 + 逐 pid 即时复验：组信号已覆盖的 pid 不再逐 pid 重复发
//      信号；两阶段之间身份变化（血统漂移）的 pid 被复验拒绝，不再发信号。
//
// 运行：node --test scripts/evidence/fault-inject-selftest.mjs
// 全部本地行为，不访问真实外部 IP；被测引擎夹具与真实引擎无关。
import test from 'node:test'
import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'
import {
  FixtureTracker,
  cleanupWorkDir,
  createCleanupOnce,
  isEntryMain,
  isLiveProcess,
  judgeCaseA,
  judgeCaseB,
  listGroupSurvivors,
  readInflight,
  runPgrep,
  sendSignal,
  wait,
  waitExit,
  waitHealthCheckStageProof,
} from './fault-inject-check.mjs'

const selftestMarker = 'faultinject-selftest-fixture'
const checkScriptPath = fileURLToPath(new URL('./fault-inject-check.mjs', import.meta.url))
const checkScriptUrl = pathToFileURL(checkScriptPath).href

function fakePgrepBin(dir, name, scriptBody) {
  const file = path.join(dir, name)
  writeFileSync(file, `#!/bin/sh\n${scriptBody}\n`)
  chmodSync(file, 0o755)
  return file
}

function truthyCaseB(extra = {}) {
  return {
    stageProven: true,
    inflightAtSignal: 1,
    sigintSent: true,
    teardownInflight: 1,
    outcome: { exited: true, code: 130, signal: null },
    engineDead: true,
    groupCheck: { ok: true, pids: [] },
    treeCheck: { ok: true, residue: [], queryFailures: [] },
    ...extra,
  }
}

// ---------- 1. pgrep fail-closed ----------
test('pgrep fail-closed：仅退出码 1 视为无匹配，其余错误判失败', () => {
  const dir = mkdtempSync(path.join(tmpdir(), 'fi-selftest-pgrep-'))
  const pg1 = fakePgrepBin(dir, 'pg-exit1', 'exit 1')
  assert.deepEqual(runPgrep(['-g', '123'], { pgrepBin: pg1 }), { ok: true, pids: [] })
  const pg2 = fakePgrepBin(dir, 'pg-exit2', 'echo "pgrep: unknown group" >&2\nexit 2')
  const r2 = runPgrep(['-g', '123'], { pgrepBin: pg2 })
  assert.equal(r2.ok, false, 'exit=2 必须判失败')
  assert.equal(r2.pids, null)
  const pg3 = fakePgrepBin(dir, 'pg-exit0', 'printf "111\\n222\\n"\nexit 0')
  const r3 = runPgrep(['-g', '123'], { pgrepBin: pg3 })
  assert.equal(r3.ok, true)
  assert.deepEqual(r3.pids, ['111', '222'])
  const r4 = runPgrep(['-g', '123'], { pgrepBin: path.join(dir, 'no-such-pgrep') })
  assert.equal(r4.ok, false, 'pgrep 不可用必须判失败（fail-closed）')
  cleanupWorkDir(dir)
})

// ---------- 2. 用例 A 假阳性排除 ----------
test('caseA 判定：真实握手超时路径通过；其他启动错误 code=1 是假阳性', () => {
  const truthy = {
    engineStarted: { seen: true, value: { pid: 4242, mode: 'hang' } },
    outcome: { exited: true, code: 1, signal: null },
    jsonFault: '握手超时',
    stderr: '[settings-sched] 失败: 握手超时',
    engineDead: true,
    groupCheck: { ok: true, pids: [] },
    treeCheck: { ok: true, residue: [], queryFailures: [] },
  }
  assert.equal(judgeCaseA(truthy).ok, true, '完整握手超时证据应通过')

  const startupError = {
    ...truthy,
    jsonFault: null,
    stderr: '[settings-sched] 缺少引擎构建产物，请先 pnpm build:engine',
    outcome: { exited: true, code: 1, signal: null },
  }
  const v1 = judgeCaseA(startupError)
  assert.equal(v1.ok, false, '其他启动错误 code=1 不能算数')
  assert.ok(v1.reasons.some((r) => r.includes('握手超时')))

  assert.equal(judgeCaseA({ ...truthy, engineStarted: { seen: false, value: null } }).ok, false)
  const leak = judgeCaseA({ ...truthy, groupCheck: { ok: true, pids: ['9999'] } })
  assert.equal(leak.ok, false)
  assert.ok(leak.reasons.some((r) => r.includes('进程组残留')))
  // 脱组后代残留同样判失败
  const treeLeak = judgeCaseA({ ...truthy, treeCheck: { ok: true, residue: ['8888'], queryFailures: [] } })
  assert.equal(treeLeak.ok, false)
  assert.ok(treeLeak.reasons.some((r) => r.includes('进程树残留')))
  assert.equal(judgeCaseA({ ...truthy, groupCheck: { ok: false, pids: null, error: 'pgrep 异常' } }).ok, false)
  assert.equal(judgeCaseA({ ...truthy, treeCheck: { ok: false, residue: null, queryFailures: ['x'] } }).ok, false)
  assert.equal(judgeCaseA({ ...truthy, outcome: { exited: true, code: 0, signal: null } }).ok, false)
  assert.equal(judgeCaseA({ ...truthy, outcome: { exited: true, code: null, signal: 'SIGKILL' } }).ok, false)
})

// ---------- 3. 用例 B 假阳性 + 竞态排除 ----------
test('caseB 判定：teardown 同步证明是必要条件（竞态排除）', () => {
  assert.equal(judgeCaseB(truthyCaseB()).ok, true)

  assert.equal(judgeCaseB(truthyCaseB({ stageProven: false })).ok, false)
  const notWaiting = judgeCaseB(truthyCaseB({ inflightAtSignal: 0 }))
  assert.equal(notWaiting.ok, false)
  assert.ok(notWaiting.reasons.some((r) => r.includes('仍在等待')))
  assert.equal(judgeCaseB(truthyCaseB({ sigintSent: false })).ok, false)
  // 竞态核心：发信号前读数为 1（陈旧），但信号到达时请求已关（teardown=0）⇒ 必须失败
  const race = judgeCaseB(truthyCaseB({ inflightAtSignal: 1, teardownInflight: 0 }))
  assert.equal(race.ok, false, 'teardownInflight=0 必须判失败（信号到达时请求已不再等待）')
  assert.ok(race.reasons.some((r) => r.includes('teardownInflight')), '失败原因应点名 teardown 同步证据')
  assert.equal(judgeCaseB(truthyCaseB({ teardownInflight: null })).ok, false)
  assert.equal(judgeCaseB(truthyCaseB({ outcome: { exited: true, code: 0, signal: null } })).ok, false)
  const noHandler = judgeCaseB(truthyCaseB({ outcome: { exited: true, code: null, signal: 'SIGINT' } }))
  assert.equal(noHandler.ok, false)
  assert.ok(noHandler.reasons.some((r) => r.includes('130')))
  assert.equal(judgeCaseB(truthyCaseB({ engineDead: false })).ok, false)
  assert.equal(judgeCaseB(truthyCaseB({ groupCheck: { ok: false, pids: null, error: 'x' } })).ok, false)
  assert.equal(judgeCaseB(truthyCaseB({ groupCheck: { ok: true, pids: ['777'] } })).ok, false)
  assert.equal(judgeCaseB(truthyCaseB({ treeCheck: { ok: true, residue: ['666'], queryFailures: [] } })).ok, false)
})

// ---------- 4. SIGINT 发送返回值 ----------
test('sendSignal：已死进程 kill 返回 false，判定层视为失败', async () => {
  const child = spawn(process.execPath, ['-e', 'setTimeout(() => {}, 60000)'], { stdio: 'ignore' })
  await wait(300)
  assert.equal(sendSignal(child, 'SIGINT').sent, true)
  await waitExit(child, 5000)
  assert.equal(sendSignal(child, 'SIGINT').sent, false)
  const verdict = judgeCaseB(truthyCaseB({ sigintSent: false }))
  assert.equal(verdict.ok, false)
})

// ---------- 5. 进程组整树回收（同组孙进程） ----------
test('FixtureTracker.killAll：同组孙进程一并回收', async () => {
  const tracker = new FixtureTracker()
  const parent = spawn(process.execPath, ['-e', `
    const { spawn } = require('node:child_process')
    spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { stdio: 'ignore' })
    setInterval(() => {}, 1000)
  `], { stdio: 'ignore', detached: true })
  tracker.track(parent)
  let before = { ok: true, pids: [] }
  const deadline = Date.now() + 8000
  while (Date.now() < deadline) {
    tracker.snapshotTree()
    before = listGroupSurvivors(parent.pid)
    if (before.ok && before.pids.length >= 2) break
    await wait(100)
  }
  assert.equal(before.ok, true)
  assert.ok(before.pids.length >= 2, `进程组应含父+孙，实际 ${JSON.stringify(before.pids)}`)
  await tracker.killAll()
  const after = listGroupSurvivors(parent.pid)
  assert.equal(after.ok, true)
  assert.deepEqual(after.pids, [])
  assert.equal(isLiveProcess(parent.pid), false)
})

// ---------- 6. 脱组后代反例 ----------
test('脱组后代：pgrep -g 看不见，进程树追踪看得见且被回收（忽略 SIGTERM ⇒ SIGKILL 升级）', async () => {
  const tracker = new FixtureTracker()
  const workDir = mkdtempSync(path.join(tmpdir(), 'fi-selftest-leak-'))
  const readyFile = path.join(workDir, 'leak-ready.json')
  // 父夹具忽略 SIGTERM，并 spawn 一个【脱离进程组】且忽略 SIGTERM 的孙进程
  const parent = spawn(process.execPath, ['-e', `
    process.on('SIGTERM', () => {})
    const { spawn } = require('node:child_process')
    const child = spawn(process.execPath, ['-e', 'process.on("SIGTERM", () => {}); setInterval(() => {}, 1000)'], { stdio: 'ignore', detached: true })
    require('node:fs').writeFileSync(process.env.LEAK_READY, JSON.stringify({ pid: process.pid, childPid: child.pid }))
    setInterval(() => {}, 1000)
  `], {
    stdio: 'ignore',
    detached: true,
    env: { ...process.env, LEAK_READY: readyFile },
  })
  tracker.track(parent)
  let info = null
  const deadline = Date.now() + 8000
  while (Date.now() < deadline && !info) {
    try { info = JSON.parse(readFileSync(readyFile, 'utf8')) } catch { await wait(50) }
  }
  assert.ok(info, '夹具就绪标记应出现')
  // 等树追踪登记脱组孙进程
  let captured = false
  const deadline2 = Date.now() + 5000
  while (Date.now() < deadline2 && !captured) {
    tracker.snapshotTree()
    captured = tracker.treePids.has(info.childPid)
    if (!captured) await wait(50)
  }
  // 反例：孙进程在【另一个进程组】里，pgrep -g 父组看不见它
  const groupView = listGroupSurvivors(parent.pid)
  assert.equal(groupView.ok, true)
  assert.ok(!groupView.pids.includes(String(info.childPid)), '反例前提：脱组孙进程不在被测进程组内')
  assert.equal(captured, true, '进程树追踪必须看得见脱组孙进程')
  assert.ok(tracker.treePids.has(info.pid), '进程树追踪含父夹具')
  // 忽略 SIGTERM ⇒ 必须由 SIGKILL 升级回收
  await tracker.killAll()
  const residue = tracker.verifyNoResidue()
  assert.equal(residue.ok, true, `回收后不得残留: ${JSON.stringify(residue)}`)
  assert.equal(isLiveProcess(info.pid), false, '父夹具必须已回收')
  assert.equal(isLiveProcess(info.childPid), false, '脱组孙进程必须已回收')
  cleanupWorkDir(workDir)
})

// ---------- 7. 忽略 SIGTERM 的真实端到端收尾 ----------
test('端到端收尾：SIGINT/SIGTERM 后等待清理完成并确认夹具死亡才退出', async (t) => {
  const dir = mkdtempSync(path.join(tmpdir(), 'fi-selftest-shutdown-'))
  // 夹具：忽略 SIGTERM + 脱组且忽略 SIGTERM 的孙进程
  writeFileSync(path.join(dir, 'fixture.mjs'), `
    import { spawn } from 'node:child_process'
    import { writeFileSync } from 'node:fs'
    process.on('SIGTERM', () => {}) // 忽略 SIGTERM
    const child = spawn(process.execPath, ['-e', 'process.on("SIGTERM", () => {}); setInterval(() => {}, 1000)'], { stdio: 'ignore', detached: true })
    writeFileSync(process.env.FIXTURE_READY, JSON.stringify({ pid: process.pid, childPid: child.pid }))
    setInterval(() => {}, 1000)
  `)
  // harness：真实安装收尾协议（与主脚本同一条代码路径）
  writeFileSync(path.join(dir, 'harness.mjs'), `
    import { spawn } from 'node:child_process'
    import { existsSync, writeFileSync } from 'node:fs'
    import { FixtureTracker, installSafeShutdown, wait } from ${JSON.stringify(checkScriptUrl)}
    const tracker = new FixtureTracker()
    installSafeShutdown(tracker)
    const fixture = spawn(process.execPath, [process.env.FIXTURE_SCRIPT], {
      stdio: 'ignore', detached: true,
      env: { ...process.env, FIXTURE_READY: process.env.FIXTURE_READY },
    })
    tracker.track(fixture)
    while (!existsSync(process.env.FIXTURE_READY)) await wait(50)
    await wait(600) // 让树追踪快照到脱组孙进程
    writeFileSync(process.env.HARNESS_READY, 'ready')
    setInterval(() => {}, 1000)
  `)

  for (const [sig, expectedCode] of [['SIGINT', 130], ['SIGTERM', 143]]) {
    const fixtureReady = path.join(dir, `fixture-ready-${sig}.json`)
    const harnessReady = path.join(dir, `harness-ready-${sig}`)
    const harness = spawn(process.execPath, [path.join(dir, 'harness.mjs')], {
      stdio: 'ignore',
      env: {
        ...process.env,
        FIXTURE_SCRIPT: path.join(dir, 'fixture.mjs'),
        FIXTURE_READY: fixtureReady,
        HARNESS_READY: harnessReady,
      },
    })
    const readyDeadline = Date.now() + 10_000
    while (Date.now() + 100 < readyDeadline && !existsSync(harnessReady)) await wait(50)
    assert.ok(existsSync(harnessReady), `${sig}: harness 应就绪`)
    const info = JSON.parse(readFileSync(fixtureReady, 'utf8'))
    assert.equal(isLiveProcess(info.pid), true, `${sig}: 夹具应存活`)
    assert.equal(isLiveProcess(info.childPid), true, `${sig}: 脱组孙进程应存活`)
    sendSignal(harness, sig)
    const outcome = await waitExit(harness, 15_000)
    assert.equal(outcome.exited, true, `${sig}: harness 应退出`)
    // 关键断言：harness 退出时夹具必须已死——若旧实现「异步清理后立刻退出」，
    // 忽略 SIGTERM 的夹具此刻仍存活，此断言会失败。
    assert.equal(isLiveProcess(info.pid), false, `${sig}: harness 退出时父夹具必须已回收（等待清理完成）`)
    assert.equal(isLiveProcess(info.childPid), false, `${sig}: harness 退出时脱组孙进程必须已回收`)
    assert.equal(outcome.code, expectedCode, `${sig}: 清理验证通过应以 ${expectedCode} 退出（实际 ${outcome.code}）`)
  }
  t.diagnostic('SIGINT/SIGTERM 端到端收尾均等待清理完成并确认死亡')
  cleanupWorkDir(dir)
})

// ---------- 8. 竞态真实子进程时序 ----------
test('竞态：请求在信号到达前关闭 ⇒ teardownInflight=0，陈旧前置读数不能假通过', async () => {
  const dir = mkdtempSync(path.join(tmpdir(), 'fi-selftest-race-'))
  // 每个场景各自生成 teardown/port/ready 路径（见 runScenario），这里不再预留固定路径。
  // 引擎：/healthz 永不响应；inflight +1/close −1；SIGTERM 写 teardown（实时 inflight）
  writeFileSync(path.join(dir, 'engine.mjs'), `
    import { createServer } from 'node:http'
    import { writeFileSync } from 'node:fs'
    let inflight = 0
    const closeAfterMs = Number(process.env.CLOSE_AFTER_MS || '0')
    process.on('SIGTERM', () => {
      try { writeFileSync(process.env.TEARDOWN_FILE, JSON.stringify({ inflight })) } catch {}
      process.exit(0)
    })
    const server = createServer((req) => {
      inflight += 1
      req.on('close', () => { inflight = Math.max(0, inflight - 1) })
      if (closeAfterMs > 0) setTimeout(() => { try { req.socket.destroy() } catch {} }, closeAfterMs)
    })
    server.listen(0, '127.0.0.1', () => {
      writeFileSync(process.env.PORT_FILE, String(server.address().port))
    })
    setInterval(() => {}, 1000)
  `)
  // mini-main：SIGINT → SIGTERM 引擎（引擎写 teardown）→ 130 退出（模拟主脚本回收链）
  writeFileSync(path.join(dir, 'mini-main.mjs'), `
    import { spawn } from 'node:child_process'
    import { existsSync, writeFileSync } from 'node:fs'
    const engine = spawn(process.execPath, [process.env.ENGINE_SCRIPT], {
      stdio: 'ignore',
      env: { ...process.env },
    })
    process.on('SIGINT', () => {
      engine.kill('SIGTERM')
      setTimeout(() => process.exit(130), 300)
    })
    const timer = setInterval(() => {
      if (existsSync(process.env.PORT_FILE)) {
        clearInterval(timer)
        writeFileSync(process.env.READY_FILE, 'ready')
      }
    }, 50)
    setInterval(() => {}, 1000)
  `)

  const runScenario = async (closeAfterMs) => {
    const suffix = String(closeAfterMs)
    const teardown = path.join(dir, `teardown-${suffix}.json`)
    const port = path.join(dir, `port-${suffix}.txt`)
    const ready = path.join(dir, `ready-${suffix}.txt`)
    const main = spawn(process.execPath, [path.join(dir, 'mini-main.mjs')], {
      stdio: 'ignore',
      env: {
        ...process.env,
        ENGINE_SCRIPT: path.join(dir, 'engine.mjs'),
        TEARDOWN_FILE: teardown,
        PORT_FILE: port,
        READY_FILE: ready,
        CLOSE_AFTER_MS: String(closeAfterMs),
      },
    })
    const deadline = Date.now() + 10_000
    while (Date.now() < deadline && !existsSync(ready)) await wait(50)
    assert.ok(existsSync(ready), `closeAfter=${closeAfterMs}: mini-main 应就绪`)
    const portNo = Number(readFileSync(port, 'utf8').trim())
    // 挂起中的健康请求（永不读响应）
    const pending = fetch(`http://127.0.0.1:${portNo}/healthz`, {
      signal: AbortSignal.timeout(30_000),
    }).catch(() => {})
    // 等 inflight 生效
    await wait(closeAfterMs > 0 ? 500 : 200)
    if (closeAfterMs > 0) await wait(300) // 等请求被销毁（inflight 回 0）
    const sendResult = sendSignal(main, 'SIGINT')
    assert.equal(sendResult.sent, true)
    const outcome = await waitExit(main, 10_000)
    assert.equal(outcome.exited, true)
    const td = JSON.parse(readFileSync(teardown, 'utf8'))
    pending.catch(() => {})
    return td.inflight
  }

  // 场景 HOLD：请求一直挂起 ⇒ teardown inflight=1 ⇒ 判定通过
  const holdInflight = await runScenario(0)
  assert.equal(holdInflight, 1, '请求挂起时 teardown inflight 应为 1')
  assert.equal(judgeCaseB(truthyCaseB({ teardownInflight: holdInflight })).ok, true)

  // 场景 RACE：请求在信号到达前关闭 ⇒ teardown inflight=0 ⇒ 即便陈旧读数为 1 也判失败
  const raceInflight = await runScenario(150)
  assert.equal(raceInflight, 0, '请求已关时 teardown inflight 应为 0')
  const raceVerdict = judgeCaseB(truthyCaseB({ inflightAtSignal: 1, teardownInflight: raceInflight }))
  assert.equal(raceVerdict.ok, false, '竞态场景必须判失败')

  cleanupWorkDir(dir)
})

// ---------- 9. 阶段证明假阳性 ----------
test('waitHealthCheckStageProof：/healthz 曾到达但 inflight=0 时不判 proven', async () => {
  const dir = mkdtempSync(path.join(tmpdir(), 'fi-selftest-stage-'))
  const handshakeFile = path.join(dir, 'handshake.json')
  const requestsFile = path.join(dir, 'requests.log')
  const inflightFile = path.join(dir, 'inflight.txt')
  writeFileSync(handshakeFile, JSON.stringify({ pid: process.pid, port: 12345 }))
  writeFileSync(requestsFile, '{"method":"GET","url":"/healthz","inflight":1}\n')
  writeFileSync(inflightFile, '0')
  const stub = spawn(process.execPath, ['-e', 'setTimeout(() => {}, 60000)'], { stdio: 'ignore' })
  const stage = await waitHealthCheckStageProof({
    child: stub, handshakeFile, requestsFile, inflightFile, timeoutMs: 600,
  })
  assert.equal(stage.proven, false)
  sendSignal(stub, 'SIGKILL')
  await waitExit(stub, 5000)
  writeFileSync(inflightFile, '1')
  const stub2 = spawn(process.execPath, ['-e', 'setTimeout(() => {}, 60000)'], { stdio: 'ignore' })
  const stage2 = await waitHealthCheckStageProof({
    child: stub2, handshakeFile, requestsFile, inflightFile, timeoutMs: 3000,
  })
  assert.equal(stage2.proven, true)
  sendSignal(stub2, 'SIGKILL')
  await waitExit(stub2, 5000)
  cleanupWorkDir(dir)
})

// ---------- 10. 清理与读数边界 ----------
test('cleanupWorkDir 与 readInflight 边界', () => {
  const dir = mkdtempSync(path.join(tmpdir(), 'fi-selftest-clean-'))
  writeFileSync(path.join(dir, selftestMarker), 'fixture')
  assert.equal(cleanupWorkDir(dir).removed, true)
  assert.equal(existsSync(dir), false)

  const dir2 = mkdtempSync(path.join(tmpdir(), 'fi-selftest-inflight-'))
  const file = path.join(dir2, 'inflight.txt')
  writeFileSync(file, 'not-a-number')
  assert.equal(readInflight(file), null)
  writeFileSync(file, '2')
  assert.equal(readInflight(file), 2)
  cleanupWorkDir(dir2)
})

// ---------- 11. 符号链接入口（修复静默退出） ----------
test('isEntryMain：经符号链接调用也成立（旧实现静默不跑主流程）', async () => {
  const dir = mkdtempSync(path.join(tmpdir(), 'fi-selftest-entry-'))
  const link = path.join(dir, 'link-to-check.mjs')
  symlinkSync(checkScriptPath, link)
  // 直接与经符号链接都成立
  assert.equal(isEntryMain(checkScriptPath), true)
  assert.equal(isEntryMain(link), true, '符号链接入口必须解析为本文件')
  assert.equal(isEntryMain(path.join(dir, 'other.mjs')), false)
  // 子进程端到端：probe 经符号链接运行，argv[1] 是链接
  const probe = path.join(dir, 'probe.mjs')
  writeFileSync(probe, `
    import { isEntryMain } from ${JSON.stringify(checkScriptUrl)}
    import { writeFileSync } from 'node:fs'
    // probe 自身经符号链接运行：argv[1]=符号链接，import.meta.url=probe 真实路径
    writeFileSync(process.env.PROBE_OUT, String(isEntryMain(process.argv[1], import.meta.url)))
  `)
  const probeLink = path.join(dir, 'probe-link.mjs')
  symlinkSync(probe, probeLink)
  const probeOut = path.join(dir, 'probe-out.txt')
  const child = spawn(process.execPath, [probeLink], {
    stdio: 'ignore',
    env: { ...process.env, PROBE_OUT: probeOut },
  })
  await waitExit(child, 10_000)
  assert.equal(readFileSync(probeOut, 'utf8'), 'true', '经符号链接运行时 isEntryMain 必须成立')
  cleanupWorkDir(dir)
})

// ---------- 12. 残留/查询失败必须令结果失败 ----------
test('verifyNoResidue：残留存活与查询失败都必须判失败', async () => {
  // 残留：未回收的存活子进程
  const tracker = new FixtureTracker()
  const leak = spawn(process.execPath, ['-e', 'setTimeout(() => {}, 60000)'], { stdio: 'ignore', detached: true })
  tracker.track(leak)
  await wait(300)
  tracker.snapshotTree()
  const withLeak = tracker.verifyNoResidue()
  assert.equal(withLeak.ok, false, '存活残留必须判失败')
  assert.ok(withLeak.residue.includes(String(leak.pid)))
  await tracker.killAll()
  const cleaned = tracker.verifyNoResidue()
  assert.equal(cleaned.ok, true)

  // 查询失败：pgrep 不可用 ⇒ fail-closed 判失败
  const dir = mkdtempSync(path.join(tmpdir(), 'fi-selftest-residue-'))
  const badPgrep = fakePgrepBin(dir, 'pg-broken', 'exit 3')
  const tracker2 = new FixtureTracker({ pgrepBin: badPgrep })
  const ghost = spawn(process.execPath, ['-e', 'setTimeout(() => {}, 60000)'], { stdio: 'ignore', detached: true })
  tracker2.track(ghost)
  await wait(300)
  const queryFail = tracker2.verifyNoResidue()
  assert.equal(queryFail.ok, false, '查询失败必须令结果失败')
  assert.ok(queryFail.queryFailures.length > 0)
  // 真实 kill 仍能回收（killAll 用 process.kill，不依赖 pgrep）
  await tracker2.killAll()
  assert.equal(isLiveProcess(ghost.pid), false)
  cleanupWorkDir(dir)
})

// ---------- 13. 附加清理失败必须进入最终失败（负向 + 正向对照） ----------
test('installSafeShutdown：extraCleanup 抛异常/返回失败 ⇒ 退出码 1；ok ⇒ 正常退出码', async () => {
  const dir = mkdtempSync(path.join(tmpdir(), 'fi-selftest-extra-'))
  // harness 与主脚本同一条收尾代码路径：installSafeShutdown + 真实子夹具
  const writeHarness = (extraBody) => {
    const file = path.join(dir, `harness-${extraBody.name}.mjs`)
    writeFileSync(file, `
      import { spawn } from 'node:child_process'
      import { writeFileSync } from 'node:fs'
      import { FixtureTracker, installSafeShutdown } from ${JSON.stringify(checkScriptUrl)}
      const tracker = new FixtureTracker()
      const fixture = spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { stdio: 'ignore' })
      tracker.track(fixture)
      installSafeShutdown(tracker, { extraCleanup: ${extraBody.src} })
      writeFileSync(process.env.HARNESS_READY, String(fixture.pid))
      setInterval(() => {}, 1000)
    `)
    return file
  }
  const cases = [
    { name: 'throw', src: `() => { throw new Error('清理炸弹') }`, expectCode: 1 },
    { name: 'failobj', src: `() => ({ ok: false, error: '模拟清理失败' })`, expectCode: 1 },
    { name: 'ok', src: `() => ({ ok: true })`, expectCode: 130 },
  ]
  for (const item of cases) {
    const harnessScript = writeHarness(item)
    const ready = path.join(dir, `ready-${item.name}`)
    const harness = spawn(process.execPath, [harnessScript], {
      stdio: 'ignore',
      env: { ...process.env, HARNESS_READY: ready },
    })
    const deadline = Date.now() + 10_000
    while (Date.now() < deadline && !existsSync(ready)) await wait(50)
    assert.ok(existsSync(ready), `${item.name}: harness 应就绪`)
    const fixturePid = Number(readFileSync(ready, 'utf8'))
    assert.equal(isLiveProcess(fixturePid), true, `${item.name}: 夹具应存活`)
    sendSignal(harness, 'SIGINT')
    const outcome = await waitExit(harness, 15_000)
    assert.equal(outcome.exited, true, `${item.name}: harness 应退出`)
    assert.equal(outcome.code, item.expectCode,
      `${item.name}: 退出码应为 ${item.expectCode}（实际 ${outcome.code}）`)
    assert.equal(isLiveProcess(fixturePid), false, `${item.name}: 夹具必须已回收（清理失败也不许泄漏）`)
  }
  cleanupWorkDir(dir)
})

// ---------- 14. 身份核验：无证 pid 不误杀，安全失败进入残留 ----------
test('身份核验：无法证明身份的存活 pid 不被信号（防 pid 复用误杀），身份失败留痕并令结果失败', async () => {
  const tracker = new FixtureTracker()
  // 根 A：本 tracker 登记的夹具，所有权可证明
  const root = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore', detached: true })
  tracker.track(root)
  // 无关进程 B：不被登记为根，但其 pid 被注入 treePids——等价于「pid 复用/
  // 陈旧条目」风险状态。核验必须拒绝发信号：B 不被误杀、失败留痕、
  // 且该存活无证进程令最终结果失败（安全失败优于盲杀）。
  const unrelated = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore' })
  await wait(300)
  tracker.treePids.add(unrelated.pid)
  try {
    await tracker.killAll()
    assert.equal(isLiveProcess(root.pid), false, '可证明的根夹具应被回收')
    assert.equal(isLiveProcess(unrelated.pid), true, '无证 pid 绝不能被误杀')
    assert.ok(tracker.identityFailures.some((f) => f.pid === unrelated.pid), '身份失败必须留痕')
    const verdict = tracker.verifyNoResidue()
    assert.equal(verdict.ok, false, '无证存活进程必须令最终结果失败（安全失败）')
    assert.ok(verdict.residue.includes(String(unrelated.pid)), '无证存活 pid 计入残留')
  } finally {
    unrelated.kill('SIGKILL')
    await waitExit(unrelated, 5000)
    tracker.treePids.delete(unrelated.pid)
    assert.equal((await tracker.shutdown()).ok, true, '清理无证条目后应可全绿')
  }
})

// ---------- 15. 组成员查询失败 ⇒ 禁止组信号 ----------
test('身份核验：组成员查询失败时禁止 -pgid 组信号，查询失败计入最终结果', async () => {
  const dir = mkdtempSync(path.join(tmpdir(), 'fi-selftest-nogroup-'))
  // 仅 -g 失败、-P 正常的选择性假 pgrep：隔离探针等价场景。
  const pg = fakePgrepBin(dir, 'pg-nogroup', 'if [ "$1" = "-g" ]; then exit 3; fi\nexec /usr/bin/pgrep "$@"')
  const tracker = new FixtureTracker({ pgrepBin: pg })
  const root = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore', detached: true })
  tracker.track(root)
  await wait(300)
  const calls = []
  const originalKill = process.kill
  process.kill = (pid, sig) => {
    if (sig !== 0) calls.push({ pid: String(pid), sig })
    return originalKill(pid, sig)
  }
  try {
    await tracker.killAll()
  } finally {
    process.kill = originalKill
  }
  assert.ok(calls.some((c) => c.pid === String(root.pid) && c.sig === 'SIGTERM'),
    '可证明的根必须走逐 pid 回收')
  assert.ok(!calls.some((c) => c.pid === `-${root.pid}`),
    '组成员查询失败时绝不能发 -pgid 组信号')
  assert.ok(tracker.queryFailures.some((q) => q.includes('pgrep -g')), '查询失败必须入账')
  const verdict = tracker.verifyNoResidue()
  assert.equal(verdict.ok, false, '查询失败必须计入最终结果（fail-closed）')
  if (isLiveProcess(root.pid)) process.kill(root.pid, 'SIGKILL')
  cleanupWorkDir(dir)
})

// ---------- 16. 组内含未证明存活成员 ⇒ 禁止组信号 ----------
test('身份核验：组内未证明存活成员时禁止 -pgid 组信号，只逐 pid 回收可证明者', async () => {
  const dir = mkdtempSync(path.join(tmpdir(), 'fi-selftest-foreign-'))
  // 无关进程：不在 tracker 登记为根，但被假 -g 报告为组成员（未证明成员）。
  const unrelated = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore' })
  await wait(300)
  process.env.FAKE_GROUP_MEMBER = String(unrelated.pid)
  const pg = fakePgrepBin(dir, 'pg-foreign',
    'if [ "$1" = "-g" ]; then printf "%s\\n" "$FAKE_GROUP_MEMBER"; exit 0; fi\nexec /usr/bin/pgrep "$@"')
  const tracker = new FixtureTracker({ pgrepBin: pg })
  const root = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore', detached: true })
  tracker.track(root)
  await wait(300)
  const calls = []
  const originalKill = process.kill
  process.kill = (pid, sig) => {
    if (sig !== 0) calls.push({ pid: String(pid), sig })
    return originalKill(pid, sig)
  }
  try {
    await tracker.killAll()
  } finally {
    process.kill = originalKill
    delete process.env.FAKE_GROUP_MEMBER
  }
  assert.ok(!calls.some((c) => c.pid === `-${root.pid}`),
    '组内含未证明存活成员时绝不能发 -pgid 组信号')
  assert.ok(tracker.identityFailures.some((f) => String(f.pid) === String(root.pid)
    && f.reason.includes('未证明')), '拒绝原因必须留痕')
  assert.equal(isLiveProcess(root.pid), false, '可证明的根走逐 pid 回收')
  assert.equal(isLiveProcess(unrelated.pid), true, '未证明成员绝不能被组杀误伤')
  unrelated.kill('SIGKILL')
  await waitExit(unrelated, 5000)
  cleanupWorkDir(dir)
})

// ---------- 17. 查询失败后恢复 ⇒ 结果仍失败 ----------
test('失败累计：查询失败后即使恢复成功，最终结果仍必须失败', async () => {
  const dir = mkdtempSync(path.join(tmpdir(), 'fi-selftest-recover-'))
  // 有状态假 pgrep：第一次调用失败，之后恢复为真实 pgrep。
  const counter = path.join(dir, 'pgrep-count')
  const pg = fakePgrepBin(dir, 'pg-once-broken', `
    cnt=$(cat "$PGREP_COUNTER" 2>/dev/null || echo 0)
    cnt=$((cnt+1))
    echo "$cnt" > "$PGREP_COUNTER"
    if [ "$cnt" = "1" ]; then exit 3; fi
    exec /usr/bin/pgrep "$@"
  `)
  process.env.PGREP_COUNTER = counter
  const tracker = new FixtureTracker({ pgrepBin: pg })
  const child = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore', detached: true })
  tracker.track(child)
  await wait(300)
  tracker.snapshotTree() // 第一次：pgrep 失败
  assert.ok(tracker.queryFailures.length > 0, '首次查询失败应入账')
  tracker.pgrepBin = 'pgrep' // 查询恢复
  tracker.snapshotTree() // 恢复后成功
  let verdict = tracker.verifyNoResidue()
  assert.equal(verdict.ok, false, '查询失败累计：恢复后结果仍必须失败')
  await tracker.shutdown() // 真实回收夹具
  delete process.env.PGREP_COUNTER
  assert.equal(isLiveProcess(child.pid), false)
  // 查询恢复且无残留：失败记录仍在（累计），最终结果保持失败
  verdict = tracker.verifyNoResidue()
  assert.equal(verdict.residue.length, 0, '夹具已回收：无残留')
  assert.ok(verdict.queryFailures.length > 0, '查询失败记录保留')
  assert.equal(verdict.ok, false, '查询恢复且无残留后，最终结果仍保持失败')
})

// ---------- 18. 首次清理失败后重试成功 ⇒ 仍失败且保留诊断 ----------
test('createCleanupOnce：首次清理失败后重试成功，failures 仍非空（最终结果失败）', () => {
  const outer = mkdtempSync(path.join(tmpdir(), 'fi-selftest-cleanup-'))
  const workDir = path.join(outer, 'work')
  mkdirSync(workDir)
  writeFileSync(path.join(workDir, 'x'), 'data')
  const failures = []
  const once = createCleanupOnce(workDir, failures)
  // 首次：父目录只读 ⇒ rm 必败
  chmodSync(outer, 0o500)
  const first = once()
  assert.equal(first.ok, false, '首次清理应失败')
  assert.equal(failures.length, 1, '失败诊断应保留')
  assert.ok(failures[0].includes(workDir), '诊断必须含残留路径')
  // 重试：恢复权限 ⇒ 清理成功
  chmodSync(outer, 0o700)
  const second = once()
  assert.equal(second.ok, true, '重试应成功')
  assert.equal(failures.length, 1, '重试成功不得洗白首次失败（诊断保留）')
  // 最终判定语义：failures 非空 ⇒ 最终结果失败
  assert.equal(failures.length === 0, false, 'cleanupFailures 非空必须令最终结果失败')
  cleanupWorkDir(outer)
})

// ---------- 19. 血统查询失败计入 queryFailures（补充复核①） ----------
test('身份核验血统遍历失败 ⇒ 计入 queryFailures，无残留时最终结果仍失败', async () => {
  const dir = mkdtempSync(path.join(tmpdir(), 'fi-selftest-lineage-'))
  const pg = fakePgrepBin(dir, 'pg-noP', 'if [ "$1" = "-P" ]; then exit 3; fi\nexec /usr/bin/pgrep "$@"')
  const tracker = new FixtureTracker({ pgrepBin: pg })
  const root = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore', detached: true })
  tracker.track(root)
  // 注入一个未证明 pid：迫使血统遍历真实执行（单根全所有权证明时会短路）
  const foreign = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore' })
  await wait(300)
  tracker.treePids.add(foreign.pid)
  try {
    await tracker.killAll()
    // 血统遍历（为核验 foreign）在 pgrep -P 失败 ⇒ 必须计入 queryFailures
    assert.ok(tracker.queryFailures.some((q) => q.includes('血统遍历失败')),
      '血统遍历失败必须计入 queryFailures')
    assert.equal(isLiveProcess(root.pid), false, '所有权可证明的根应被回收')
    assert.equal(isLiveProcess(foreign.pid), true, '血统不可证明的外来 pid 不得被盲杀')
    const verdictDuring = tracker.verifyNoResidue()
    assert.equal(verdictDuring.ok, false,
      '身份核验期间的查询失败必须令最终结果失败（外来 pid 计入残留）')
    // 结束外来进程（测试自有的清理，非 tracker 盲杀），再验证「查询恢复 +
    // 无残留」的最终判定：失败记录累计仍在，结果保持失败。
    foreign.kill('SIGKILL')
    await waitExit(foreign, 5000)
    tracker.pgrepBin = 'pgrep'
    tracker.snapshotTree()
    const verdictAfter = tracker.verifyNoResidue()
    assert.equal(verdictAfter.residue.length, 0, '两个进程均已回收：无残留')
    assert.ok(verdictAfter.queryFailures.length > 0, '血统遍历失败记录保留')
    assert.equal(verdictAfter.ok, false, '查询恢复且无残留后，最终结果仍保持失败')
  } finally {
    if (isLiveProcess(foreign.pid)) process.kill(foreign.pid, 'SIGKILL')
    if (isLiveProcess(root.pid)) process.kill(root.pid, 'SIGKILL')
  }
  cleanupWorkDir(dir)
})

// ---------- 20. killPromise 完成即复位（补充复核②） ----------
test('killAll 完成后复位：A 应急清理后再 track 的 B，第二次 killAll 必须真实开新波', async () => {
  const tracker = new FixtureTracker()
  const a = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore', detached: true })
  tracker.track(a)
  await wait(300)
  await tracker.killAll() // 第一波（如 case A 超时应急清理）
  assert.equal(isLiveProcess(a.pid), false, 'A 应被第一波回收')
  // 主流程随后启动 B（同 tracker）：B 的应急/finally 清理不得复用旧 promise
  const b = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore', detached: true })
  tracker.track(b)
  await wait(300)
  await tracker.killAll() // 必须开新波
  assert.equal(isLiveProcess(b.pid), false, 'B 必须被第二波真实回收（不得因旧 promise 漏回收）')
  const verdict = tracker.verifyNoResidue()
  assert.equal(verdict.ok, true)
})

// ---------- 21. 命令行凭据区分本轮实例（补充复核③） ----------
test('身份核验：跨轮同名夹具（不同工作目录）不得凭固定 marker 被误认', async () => {
  const dirA = mkdtempSync(path.join(tmpdir(), 'fi-selftest-runA-'))
  const dirB = mkdtempSync(path.join(tmpdir(), 'fi-selftest-runB-'))
  const sleeper = 'setInterval(() => {}, 60000)'
  // 本轮实例（argv 含 dirA）与另一轮同名夹具（argv 含 dirB + 相同 marker 文件名）
  const own = spawn(process.execPath, ['-e', sleeper, path.join(dirA, 'fake-engine-faultinject')], { stdio: 'ignore' })
  const foreign = spawn(process.execPath, ['-e', sleeper, path.join(dirB, 'fake-engine-faultinject')], { stdio: 'ignore' })
  await wait(300)
  const tracker = new FixtureTracker({ identityPatterns: [dirA] }) // 本轮唯一凭据
  // 两个 pid 均以陈旧条目注入（等价 pid 复用场景）：只允许回收本轮实例
  tracker.treePids.add(own.pid)
  tracker.treePids.add(foreign.pid)
  try {
    await tracker.killAll()
    assert.equal(isLiveProcess(own.pid), false, '本轮实例（命令行含本轮工作目录）应被回收')
    assert.equal(isLiveProcess(foreign.pid), true, '跨轮同名实例绝不能凭共用 marker 被误认误杀')
    assert.ok(tracker.identityFailures.some((f) => f.pid === foreign.pid), '跨轮实例的拒绝必须留痕')
  } finally {
    foreign.kill('SIGKILL')
    await waitExit(foreign, 5000)
    tracker.treePids.delete(foreign.pid)
  }
  const verdict = tracker.verifyNoResidue()
  assert.equal(verdict.ok, true, '移除跨轮条目后应全绿')
  cleanupWorkDir(dirA)
  cleanupWorkDir(dirB)
})

// ---------- 22. 两波之后新登记的夹具由重扫回收（补充复核） ----------
test('shutdown 有界重扫：killAll 波后新登记的夹具在退出前被回收', async () => {
  const tracker = new FixtureTracker()
  const a = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore', detached: true })
  tracker.track(a)
  await wait(300)
  const firstWave = tracker.killAll() // 两波进行中（不等待）
  await wait(1000) // 越过两波窗口（≈0.8s）：此后登记的夹具落在波后
  await firstWave
  const b = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore', detached: true })
  tracker.track(b)
  await wait(300)
  assert.equal(isLiveProcess(b.pid), true, 'B 登记时仍存活（波后场景成立）')
  const verdict = await tracker.shutdown() // 有界重扫：新波回收 B
  assert.equal(isLiveProcess(b.pid), false, '波后登记的 B 必须在退出前被回收')
  assert.equal(verdict.ok, true, '重扫后应全绿')
})

// ---------- 23. beginClose 后拒绝登记新夹具 ----------
test('spawn 闸门：beginClose 后 track 被拒绝且留痕', async () => {
  const tracker = new FixtureTracker()
  tracker.beginClose()
  const late = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore' })
  try {
    assert.equal(tracker.canTrack(), false, '关闭后不可再登记')
    const result = tracker.track(late)
    assert.equal(result, false, 'track 必须拒绝')
    assert.ok(tracker.identityFailures.some((f) => f.pid === late.pid && f.reason.includes('拒绝登记')),
      '拒绝必须留痕')
    assert.equal(tracker.roots.has(late.pid), false, '被拒夹具不得进入登记表')
  } finally {
    late.kill('SIGKILL')
    await waitExit(late, 5000)
  }
})

// ---------- 24. 出生标记失配 ⇒ 全路径排除 ----------
test('身份核验：出生标记失配的 pid 在血统/命令行路径中同样被排除，绝不发信号', async () => {
  const tracker = new FixtureTracker({ identityPatterns: [] })
  const root = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore', detached: true })
  tracker.track(root)
  await wait(300)
  // 模拟复用：登记的出生标记与当前进程实际 lstart 不一致
  tracker.birthmarks.set(root.pid, '模拟失配的出生标记')
  const calls = []
  const originalKill = process.kill
  process.kill = (pid, sig) => {
    if (sig !== 0) calls.push({ pid: String(pid), sig })
    return originalKill(pid, sig)
  }
  try {
    await tracker.killAll()
    assert.ok(!calls.some((c) => c.pid === String(root.pid)),
      '出生标记失配的 pid 绝不能收到任何信号')
    assert.ok(tracker.identityFailures.some((f) => f.pid === root.pid && f.reason.includes('疑似被复用')),
      '失配必须留痕')
    assert.ok(tracker.queryFailures.some((q) => q.includes('出生标记变化')),
      '失配必须计入 queryFailures（最终结果失败）')
    assert.equal(isLiveProcess(root.pid), true, '失配 pid 安全失败：保持存活不盲杀')
    const verdict = tracker.verifyNoResidue()
    assert.equal(verdict.ok, false, '失配未回收 ⇒ 最终结果失败')
  } finally {
    process.kill = originalKill
    root.kill('SIGKILL')
    await waitExit(root, 5000)
  }
})

// ---------- 25. 出生标记无法复核 ⇒ fail-closed ----------
test('身份核验：出生标记无法复核（ps 读取失败）时不发信号，安全失败', async () => {
  const tracker = new FixtureTracker({ pgrepBin: '/usr/bin/pgrep' }) // 绝对路径：PATH 破坏后 pgrep 仍可用
  const root = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore', detached: true })
  tracker.track(root)
  await wait(300)
  const savedPath = process.env.PATH
  process.env.PATH = mkdtempSync(path.join(tmpdir(), 'fi-selftest-nops-')) // 空目录：ps 不可达
  const calls = []
  const originalKill = process.kill
  process.kill = (pid, sig) => {
    if (sig !== 0) calls.push({ pid: String(pid), sig })
    return originalKill(pid, sig)
  }
  try {
    await tracker.killAll()
    assert.ok(!calls.some((c) => c.pid === String(root.pid)),
      '出生标记无法复核的 pid 绝不能收到任何信号')
    assert.ok(tracker.identityFailures.some((f) => f.pid === root.pid && f.reason.includes('无法复核')),
      '无法复核必须留痕')
    assert.equal(isLiveProcess(root.pid), true, '无法复核 pid 安全失败：保持存活不盲杀')
    const verdict = tracker.verifyNoResidue()
    assert.equal(verdict.ok, false, '无法复核且未回收 ⇒ 最终结果失败')
  } finally {
    process.kill = originalKill
    process.env.PATH = savedPath
    root.kill('SIGKILL')
    await waitExit(root, 5000)
  }
})

// ---------- 26. 真实 main 信号竞态（不用 track 拒绝替身） ----------
test('main 信号竞态：SIGINT 落在用例 A ⇒ 130 退出、caseB 不再启动、无残留进程', async () => {
  let stderr = ''
  const main = spawn(process.execPath, [checkScriptPath], { stdio: ['ignore', 'ignore', 'pipe'] })
  main.stderr.on('data', (chunk) => { stderr += chunk })
  // 确定性锚定：等用例 A 的假引擎进程真实出现（⇒ main 已进入 caseA 的
  // waitMarker/waitExit），再等 200ms 发信号——信号必然落在 case A 窗口
  // （脚本自然退出在 ~15s 后）；不依赖固定时长。
  const engineDeadline = Date.now() + 20_000
  let engineSeen = false
  while (Date.now() < engineDeadline && !engineSeen) {
    const probe = runPgrep(['-f', 'fake-engine-faultinject'])
    if (probe.ok && probe.pids.length > 0) engineSeen = true
    else await wait(50)
  }
  assert.ok(engineSeen, '用例 A 的假引擎应已启动')
  await wait(200)
  sendSignal(main, 'SIGINT')
  const outcome = await waitExit(main, 40_000)
  assert.equal(outcome.exited, true, 'main 应在信号路径退出')
  assert.equal(outcome.code, 130, `信号路径应以 130 退出（实际 ${outcome.code}）`)
  // caseB 未再启动的可观察证据：闸门跳过写 stderr（信号路径不写报告，
  // 报告断言不可用——被中断的 main 不会走到 report 落盘）
  assert.ok(stderr.includes('caseB: shutdown 已开始（收到信号），跳过本用例启动'),
    'caseB 必须被 canTrack 闸门在 spawn 前阻断（stderr 诊断缺失）')
  // 无任何本核查残留进程（引擎/夹具随 main 退出全部回收）
  await wait(500)
  const leftover = runPgrep(['-f', 'ipcheck-faultinject-'])
  assert.ok(leftover.ok && leftover.pids.length === 0,
    `不得残留本核查进程: ${JSON.stringify(leftover.pids)}`)
})

// ---------- 27. 组覆盖记账 + 逐 pid 即时复验（attempt2 返工项） ----------
test('killAll：组信号覆盖的 pid 不重复逐 pid 发信号；两阶段间身份变化的 pid 被复验拒绝', async () => {
  const dir = mkdtempSync(path.join(tmpdir(), 'fi-selftest-recheck-'))
  const root = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore', detached: true })
  // 外来 pid F：注入 treePids（陈旧条目等价物），由计数型假 pgrep 控制其在
  // 「身份验证阶段」被报告为根的后代（血统证明成立），而在「逐 pid 复验阶段」
  // 恢复真实回答（F 不是任何根的后代 ⇒ 血统漂移 ⇒ 复验拒绝）。
  const foreign = spawn(process.execPath, ['-e', 'setInterval(() => {}, 60000)'], { stdio: 'ignore' })
  await wait(300)
  process.env.RECHECK_ROOT = String(root.pid)
  process.env.RECHECK_FOREIGN = String(foreign.pid)
  const counter = path.join(dir, 'recheck-count')
  process.env.RECHECK_COUNTER = counter
  const pg = fakePgrepBin(dir, 'pg-recheck', `
    if [ "$1" = "-g" ]; then printf "%s\\n" "$RECHECK_ROOT"; exit 0; fi
    if [ "$1" = "-P" ] && [ "$2" = "$RECHECK_ROOT" ]; then
      n=$(cat "$RECHECK_COUNTER" 2>/dev/null || echo 0)
      n=$((n+1))
      echo "$n" > "$RECHECK_COUNTER"
      if [ "$n" -le 2 ]; then printf "%s\\n" "$RECHECK_FOREIGN"; exit 0; fi
    fi
    exec /usr/bin/pgrep "$@"
  `)
  const tracker = new FixtureTracker({ pgrepBin: pg, identityPatterns: [dir] })
  tracker.track(root)
  tracker.treePids.add(foreign.pid)
  const calls = []
  const originalKill = process.kill
  process.kill = (pid, sig) => {
    if (sig !== 0) calls.push({ pid: String(pid), sig })
    return originalKill(pid, sig)
  }
  try {
    await tracker.killAll()
    const groupCalls = calls.filter((c) => c.pid === `-${root.pid}`)
    const rootPerPidCalls = calls.filter((c) => c.pid === String(root.pid))
    const foreignCalls = calls.filter((c) => c.pid === String(foreign.pid))
    assert.equal(groupCalls.length, 1, '组信号应恰好发一次（SIGTERM 波；组长存活）')
    assert.equal(rootPerPidCalls.length, 0,
      '组信号已覆盖的 pid 不得再被逐 pid 重复发信号')
    assert.equal(foreignCalls.length, 0,
      '逐 pid 复验未通过的 pid（血统漂移）绝不能发信号')
    assert.ok(tracker.identityFailures.some((f) => f.pid === foreign.pid
      && f.reason.includes('复验未通过')), '复验拒绝必须留痕')
    assert.equal(isLiveProcess(foreign.pid), true, '复验拒绝 ⇒ 安全失败不盲杀')
    const verdict = tracker.verifyNoResidue()
    assert.equal(verdict.ok, false, '未回收的注入 pid 计入残留（最终结果失败）')
  } finally {
    process.kill = originalKill
    delete process.env.RECHECK_ROOT
    delete process.env.RECHECK_FOREIGN
    delete process.env.RECHECK_COUNTER
    foreign.kill('SIGKILL')
    await waitExit(foreign, 5000)
    if (isLiveProcess(root.pid)) process.kill(root.pid, 'SIGKILL')
  }
  cleanupWorkDir(dir)
})
