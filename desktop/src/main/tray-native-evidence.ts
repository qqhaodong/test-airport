import { mkdirSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import type { TrayController } from './tray'
import type { TraySnapshot } from './tray-menu'
import { listNodeIds, seedNodes, startEvidenceRun } from './tray-run-evidence'
import type { RunEvidenceSource } from './tray-run-evidence'
/**
 * 「退出确认框是真的弹出来了」的取证（attempt3 独立审查意见）。
 *
 * attempt2 的退出证据全部用 `IPCHECK_TRAY_DIALOG_RESPONSE` 注入按钮索引，
 * 断言里明写着 `scripted: true`。它能证明「按索引 2 会退出」，但证不了
 * **真的有一枚系统对话框在屏幕上**、按钮是不是那三枚、初始焦点是不是取消。
 *
 * 关键约束（本机实测得出的结论，见 docs/evidence/m5-tray/native/）：
 *   Electron 的 `dialog.showMessageBox` 是**模态**对话框——它一旦弹出，
 *   主进程的 Node 事件循环（定时器、微任务、fetch）整体冻结，直到有人点按钮。
 *   因此截屏、存活探测与最终报告**不能**在本进程里做（v1 曾因此在截图前挂死，
 *   native-quit-dialog.json 永远写不出来）。分工是：
 *     - 本模块（应用内）：真起一次检查 → 落「弹框前状态」输入标记 → 真弹窗并挂起；
 *     - 外层取证脚本（独立进程）：截屏 → 探测应用仍被模态挂住 → 写最终报告 → 收尾。
 *
 * 能力的边界必须写清楚（本机实测，见 docs/evidence/m5-tray/native/*.json）：
 *   - 能：弹真窗、截屏、观察进程被模态阻塞；
 *   - 不能：合成点击/按键。宿主的辅助功能授权 `AXIsProcessTrusted() == false`，
 *     CGEvent 会被系统丢弃，`System Events` 自动化也被拒（-10004）。
 *     所以「点了第几枚按钮」仍然只能靠 response 注入，本模块不假装点过。
 */

/** 应用内在弹窗**之前**写下的输入标记（外层报告的客观输入）。 */
export interface NativeDialogMarker {
  capturedAt: string
  /** 写标记的 Electron 主进程 pid：外层报告据此绑定证据链归属。 */
  appPid: number
  platform: string
  arch: string
  appVersion: string
  electronArgs: string[]
  /** 弹框前的真实任务状态：必须真的有一次检查在跑，否则不能证明「运行中」文案。 */
  runBeforeDialog: TraySnapshot['run']
  runKnownBeforeDialog: boolean
  seeded: number
  runId: string
  error?: string
}

/** 弹窗真的被点掉（监督方真机点击）时写下的 settled 痕迹。 */
export interface NativeDialogSettled {
  settledAt: string
  response: number | null
  action: string | null
  scripted: boolean
  cancelled: Array<{ runId: string; ok: boolean; status: number }>
  error: string
}

/**
 * 「真对话框弹出后一直挂着」的判定（attempt2 / rework1 审查点：旧判据可假阳性）。
 *
 * 旧判据只看「应用进程没退出」——但按钮被真点返回后应用也可能活着走优雅退出链，
 * 被信号终止的进程也可能被误判。真挂起的充要证据是**两条同时成立**：
 *   1. 应用还没退出（exitCode 与 signalCode 都为空——被信号杀死的进程
 *      exitCode 恒为 null，必须看 signalCode）；
 *   2. settled 痕迹**不存在**（requestQuit 一旦返回就会写下它，无论点了哪枚按钮）。
 * 任何一条不满足都不得声称「弹窗仍挂着」。外层取证脚本镜像此逻辑（.mjs 无法
 * 直接 import TS），改动必须两处同步并跑这里的反向回归。
 */
export function evaluateNativeStillPending(input: {
  appGone: boolean
  settledExists: boolean
}): boolean {
  return !input.appGone && !input.settledExists
}

export interface NativeDialogInput {
  controller: TrayController
  source: RunEvidenceSource
  outDir: string
  appVersion: string
  electronArgs: string[]
  nodes?: number
  /** 托盘等待看到运行中任务的上限（毫秒）。 */
  runWaitMs?: number
  wait?: (ms: number) => Promise<void>
}

/** 取证进度写 stderr：无人在场的取证卡住时，日志是唯一能定位挂点的线索。 */
function step(message: string): void {
  process.stderr.write(`[tray-native] ${new Date().toISOString()} ${message}\n`)
}

const defaultWait = (ms: number): Promise<void> => new Promise((resolve) => setTimeout(resolve, ms))

/**
 * 起一次真检查 → 落输入标记 → 真弹窗并**挂起**。
 *
 * 正常情况下这个函数永不返回：真模态会冻结主进程，外层脚本取证完成后强制收尾。
 * 若弹窗真的被点掉（监督方真机点击），requestQuit 会落地 settled 痕迹——
 * 「退出并中止」会走 confirmQuit 的优雅清理链，应用自己退出。
 */
export async function captureNativeQuitDialog(
  input: NativeDialogInput,
): Promise<void> {
  const wait = input.wait ?? defaultWait
  // 12000 个本机节点：无内核时每节点亚毫秒即失败，节点太少任务会先于弹窗结束，
  // 「运行中」状态就无从取证（本机实测 3000 节点约 0.3s，12000 约 1-2s）。
  const nodes = input.nodes ?? 12_000
  const runWaitMs = input.runWaitMs ?? 10_000

  mkdirSync(input.outDir, { recursive: true })
  const markerPath = path.join(input.outDir, 'native-quit-dialog-input.json')
  const settledPath = path.join(input.outDir, 'native-quit-dialog-settled.json')
  const marker: NativeDialogMarker = {
    capturedAt: new Date().toISOString(),
    appPid: process.pid,
    platform: process.platform,
    arch: process.arch,
    appVersion: input.appVersion,
    electronArgs: input.electronArgs,
    runBeforeDialog: null,
    runKnownBeforeDialog: false,
    seeded: 0,
    runId: '',
  }

  try {
    // 1. 先把一次真检查跑起来：没有运行中的任务，「运行中」那段文案就无从证明。
    step('seed 节点开始')
    const seeded = await seedNodes(input.source, nodes)
    marker.seeded = seeded.nodes
    if (seeded.nodes === 0) throw new Error('导入后没有解析出任何节点')
    step(`seed 完成 nodes=${seeded.nodes}`)
    const ids = await listNodeIds(input.source)
    step(`节点 id 读取完成 count=${ids.length}`)
    marker.runId = await startEvidenceRun(input.source, ids)
    if (marker.runId === '') throw new Error('启动检查后没有拿到任务 id')
    step(`检查已启动 runId=${marker.runId}`)

    // 2. 等到托盘真的看到这次任务（最多 10 秒）。
    const deadline = Date.now() + runWaitMs
    let snapshot = await input.controller.freshSnapshot()
    while (!snapshot.run && Date.now() < deadline) {
      await wait(120)
      snapshot = await input.controller.freshSnapshot()
    }
    marker.runBeforeDialog = snapshot.run
    marker.runKnownBeforeDialog = snapshot.runKnown
    if (!snapshot.run) throw new Error('10 秒内没看到运行中的任务，无法取证运行态退出确认')
    step(`托盘看到运行中任务 completed=${snapshot.run.completed}/${snapshot.run.total}`)
  } catch (error) {
    marker.error = error instanceof Error ? error.message : String(error)
    step(`取证异常：${marker.error}`)
    writeFileSync(markerPath, `${JSON.stringify(marker, null, 2)}\n`)
    return
  }

  writeFileSync(markerPath, `${JSON.stringify(marker, null, 2)}\n`)
  step('输入标记已落盘；即将发出真弹窗（主进程将被模态冻结）')

  // 3. 真弹窗（不设 IPCHECK_TRAY_DIALOG_RESPONSE，走 dialog.showMessageBox）。
  //    如果它真的被点掉（监督方真机核验），把完整痕迹写给外层；无人点就永远挂着。
  void input.controller
    .requestQuit()
    .then((trace) => {
      writeFileSync(
        settledPath,
        `${JSON.stringify(
          {
            settledAt: new Date().toISOString(),
            response: trace.response,
            action: trace.action,
            scripted: trace.scripted,
            cancelled: trace.cancelled,
            error: '',
          } satisfies NativeDialogSettled,
          null,
          2,
        )}\n`,
      )
      step(`弹窗被点掉 action=${trace.action}`)
    })
    .catch((error: unknown) => {
      writeFileSync(
        settledPath,
        `${JSON.stringify(
          {
            settledAt: new Date().toISOString(),
            response: null,
            action: null,
            scripted: false,
            cancelled: [],
            error: error instanceof Error ? error.message : String(error),
          } satisfies NativeDialogSettled,
          null,
          2,
        )}\n`,
      )
      step(`弹窗异常返回：${String(error)}`)
    })

  // 4. 挂起：本进程的 JS 循环已被模态冻结，这里永不 resolve；
  //    无人点按钮时由外层取证脚本强制收尾（并如实记录是强制收尾）。
  await new Promise<void>(() => {})
}
