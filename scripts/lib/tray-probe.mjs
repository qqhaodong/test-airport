// 原生弹窗存活判定的**共享口径**（托盘专项 attempt3 / rework2，审查 [P2]）。
//
// 为什么独立成库：存活判定此前在取证脚本里内联，而审查指出「探测期间只查一次
// appPid、appGone 只看 pnpm 包装进程」有假阳性窗口——Electron 真身若在 5 秒探测
// 期间退出、包装进程尚存，仍会被判为「弹窗挂着」。抽成共享函数后，取证脚本与
// 行为回归脚本（verify-tray-stillpending.mjs）测的是**同一段代码**，不再各写一份。
//
// 口径：stillPending = !appGone && !settledExists，其中 appGone 任一满足即为真：
//   a. 包装进程退出（exitCode 或 signalCode 非空——被信号杀死的子进程
//      exitCode 恒为 null，信号记录在 signalCode 里）；
//   b. **实际应用进程（appPid）已死**（kill(pid,0) 返回 ESRCH）——这条持续核验，
//      不再只查一次；包装进程还活着也救不回已经退出的 Electron 真身。
//   c. settled 文件存在（真被点击过）。
// 与 desktop/src/main/tray-native-evidence.ts 的同名函数保持语义一致；
// 该 TS 侧的 4 条纯布尔反向回归见 tray-native-evidence.test.ts。
import { existsSync } from 'node:fs'

export function evaluateNativeStillPending({ appGone, settledExists }) {
  return !appGone && !settledExists
}

/**
 * 构造一个综合存活检查器：包装进程（child）+ 实际应用进程（appPid）都看。
 * appPid 可为 null（marker 还没读到时），此时只看包装进程；一旦拿到 appPid，
 * 每次 isGone() 都重新 kill(pid,0)——持续核验，不是一次性快照。
 */
export function createAppGoneChecker({ child, appPid = null, pidAlive }) {
  const wrapperGone = () => child.exitCode !== null || child.signalCode !== null
  const appGone = () => (typeof appPid === 'number' ? !pidAlive(appPid) : false)
  return {
    /** 更新当前已知的实际应用进程 pid（读到 marker 后调用）。 */
    setAppPid(pid) {
      appPid = typeof pid === 'number' ? pid : null
    },
    get appPid() {
      return appPid
    },
    isGone() {
      return wrapperGone() || appGone()
    },
    wrapperGone,
    appGone,
  }
}

/** 判定一轮探测后弹窗是否仍挂着（appGone 由 checker 综合判定）。 */
export function stillPendingAfterProbe(checker, settledPath) {
  return evaluateNativeStillPending({ appGone: checker.isGone(), settledExists: existsSync(settledPath) })
}
