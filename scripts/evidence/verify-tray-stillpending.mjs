// 原生弹窗存活判定的**真实子进程**行为回归（托盘专项 attempt3 / rework2，审查 [P2]）。
//
// 审查指出：attempt2 的 4 条反向回归是纯布尔测试（直接喂 appGone/settledExists），
// 没有覆盖「脚本实际使用的进程退出、信号终止和 settled 路径」到布尔输入的**映射**；
// 且旧口径的 appGone 只看 pnpm 包装进程、appPid 只查一次——Electron 真身在 5 秒
// 探测期间退出、包装进程尚存时仍会误判。这里用真实子进程把映射钉死：
//   场景 1：子进程正常退出（exitCode 路径）→ appGone=true → stillPending=false；
//   场景 2：子进程被 SIGKILL（signalCode 路径，exitCode 恒 null）→ appGone=true；
//   场景 3：子进程活着、settled 文件出现（真被点击）→ stillPending=false；
//   场景 4：子进程活着、无 settled → stillPending=true（弹窗真挂着）；
//   场景 5：**包装进程活着、实际应用进程死了**（旧口径漏掉的场景）
//           → createAppGoneChecker 持续核验 appPid → appGone=true；
//   场景 6：场景 5 的旧口径复现：只看包装进程 → 误判 stillPending=true（钉住缺陷）。
// 全部走 scripts/lib/tray-probe.mjs 的同一份实现（取证脚本也用它）。
//
// 用法：node scripts/evidence/verify-tray-stillpending.mjs
import { spawn } from 'node:child_process'
import { mkdtempSync, rmSync, writeFileSync, existsSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { createAppGoneChecker, evaluateNativeStillPending, stillPendingAfterProbe } from '../lib/tray-probe.mjs'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..')
const sandbox = mkdtempSync(path.join(tmpdir(), 'ipcheck-tray-probe-'))
const results = []
let failures = 0

function check(name, ok, detail = '') {
  results.push({ name, ok, detail })
  if (!ok) failures += 1
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name}${detail ? ' · ' + detail : ''}`)
}

const wait = (ms) => new Promise((resolve) => setTimeout(resolve, ms))
const pidAlive = (pid) => {
  try {
    process.kill(pid, 0)
    return true
  } catch (error) {
    return error.code === 'EPERM'
  }
}

// 长驻子进程：定时器保活，退出码/信号由外层观察。
function spawnSleeper() {
  return spawn(process.execPath, ['-e', 'setInterval(() => {}, 1000)'], { stdio: 'ignore' })
}

async function waitGone(child, timeoutMs = 5000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if (child.exitCode !== null || child.signalCode !== null) return
    await wait(50)
  }
}

async function main() {
  // 场景 1：正常退出。
  const normal = spawnSleeper()
  const normalChecker = createAppGoneChecker({ child: normal, pidAlive })
  check(
    '[存活] 正常退出前：包装进程活着 → appGone=false',
    normalChecker.isGone() === false,
    `pid=${normal.pid}`,
  )
  normal.kill('SIGTERM')
  await waitGone(normal)
  check(
    '[存活] 正常退出（exitCode 路径）→ appGone=true，stillPending=false',
    normalChecker.isGone() === true &&
      evaluateNativeStillPending({ appGone: normalChecker.isGone(), settledExists: false }) === false,
    `exit=${normal.exitCode} signal=${normal.signalCode}`,
  )

  // 场景 2：SIGKILL（exitCode 恒 null，信号在 signalCode——旧「只看 exitCode」的坑）。
  const killed = spawnSleeper()
  const killedChecker = createAppGoneChecker({ child: killed, pidAlive })
  killed.kill('SIGKILL')
  await waitGone(killed)
  check(
    '[存活] 信号终止（signalCode 路径）→ appGone=true，stillPending=false',
    killed.exitCode === null && killed.signalCode === 'SIGKILL' &&
      killedChecker.isGone() === true &&
      evaluateNativeStillPending({ appGone: killedChecker.isGone(), settledExists: false }) === false,
    `exit=${killed.exitCode} signal=${killed.signalCode}`,
  )

  // 场景 3：活着 + settled 出现（真被点击）。
  const clicked = spawnSleeper()
  const clickedChecker = createAppGoneChecker({ child: clicked, pidAlive })
  const settledPath = path.join(sandbox, 'settled-3.json')
  writeFileSync(settledPath, '{"action":"quit"}\n')
  check(
    '[存活] 活着但 settled 已出现 → stillPending=false',
    evaluateNativeStillPending({ appGone: clickedChecker.isGone(), settledExists: existsSync(settledPath) }) === false,
    settledPath,
  )
  clicked.kill('SIGKILL')
  await waitGone(clicked)

  // 场景 4：活着、无 settled → 弹窗真挂着。
  const pending = spawnSleeper()
  const pendingChecker = createAppGoneChecker({ child: pending, pidAlive })
  check(
    '[存活] 活着且无 settled → stillPending=true（弹窗真挂着）',
    stillPendingAfterProbe(pendingChecker, path.join(sandbox, 'no-such-settled.json')) === true,
    `pid=${pending.pid}`,
  )
  pending.kill('SIGKILL')
  await waitGone(pending)

  // 场景 5（审查指出的核心场景）：包装进程活着、实际应用进程已死。
  // 真实复刻：一个常驻包装进程 + 一个已被 SIGKILL 的「Electron 真身」。
  const wrapper = spawnSleeper()
  const appDead = spawnSleeper()
  const deadPid = appDead.pid
  appDead.kill('SIGKILL')
  await waitGone(appDead)
  const scenarioChecker = createAppGoneChecker({ child: wrapper, pidAlive })
  check(
    '[存活] appPid 未知时旧窗口存在：只看包装进程 → appGone=false（对照组）',
    scenarioChecker.isGone() === false,
    `wrapperAlive=${pidAlive(wrapper.pid)}`,
  )
  scenarioChecker.setAppPid(deadPid)
  check(
    '[存活] 包装进程活着但实际 appPid 已死 → 持续核验判 appGone=true，stillPending=false',
    wrapper.exitCode === null && wrapper.signalCode === null &&
      scenarioChecker.appGone() === true && scenarioChecker.isGone() === true &&
      evaluateNativeStillPending({ appGone: scenarioChecker.isGone(), settledExists: false }) === false,
    `wrapperAlive=${pidAlive(wrapper.pid)} appPid=${deadPid} alive=${pidAlive(deadPid)}`,
  )
  wrapper.kill('SIGKILL')
  await waitGone(wrapper)

  // 场景 6：钉住旧口径缺陷——「只看包装进程、appPid 只查一次」的实现在场景 5
  // 的前提下必然误判。用**另一个仍存活的包装进程**做对照：它的 exitCode/signalCode
  // 都为空，旧口径据此判「弹窗挂着」，而真实情况是 appPid 已死。
  const legacyWrapper = spawnSleeper()
  const legacyAppGone = () => legacyWrapper.exitCode !== null || legacyWrapper.signalCode !== null
  check(
    '[存活] 旧口径（只看包装进程）在本场景会误判 stillPending=true（缺陷已由共享库修复）',
    evaluateNativeStillPending({ appGone: legacyAppGone(), settledExists: false }) === true,
    '旧口径对照：包装进程存活 → 误判挂起',
  )
  legacyWrapper.kill('SIGKILL')
  await waitGone(legacyWrapper)

  const report = {
    generatedAt: new Date().toISOString(),
    scenarios: results,
    total: results.length,
    passed: results.length - failures,
    failed: failures,
    conclusion:
      '存活判定映射已用真实子进程钉死：正常退出/信号终止/真被点击（settled）都判「不再挂起」；' +
      '包装进程活着但实际 appPid 已死（探测期间 Electron 退出）由 createAppGoneChecker 持续核验关闭假阳性窗口。',
  }
  const outPath = process.argv[2] ?? path.join(root, 'docs', 'evidence', 'tray-exit', 'tray-stillpending.json')
  writeFileSync(outPath, `${JSON.stringify(report, null, 2)}\n`)
  console.log(`\n汇总：${results.length - failures}/${results.length} 通过`)
  console.log(`[probe] 报告：${outPath}`)
}

try {
  await main()
} finally {
  rmSync(sandbox, { recursive: true, force: true })
}
process.exit(failures > 0 ? 1 : 0)
