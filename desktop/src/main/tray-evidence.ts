import { writeFileSync } from 'node:fs'
import path from 'node:path'
import { exitDialog } from './tray-menu'
import type { EngineState } from '@ipcheck/contracts'
import type { RunEvidenceReport, CancelFinalReport } from './tray-run-evidence'
import type { TrayController, TrayExitTrace } from './tray'

/**
 * 托盘取证：在**真实 Electron 进程里**把托盘对象、菜单项、退出确认口径落成 JSON。
 *
 * 为什么需要它：菜单文案与状态行的纯函数有单元测试，但「Tray 真的建起来了、
 * nativeImage 接受了我们画的 PNG、Menu.buildFromTemplate 没把条目吞掉」只有启动
 * Electron 才能证明。这台宿主能起来 Electron（需要 --no-sandbox），所以做一次。
 *
 * 取证**不弹**任何对话框：退出确认用环境变量脚本化按钮索引（走同一条分支判断），
 * 真弹窗需要人工点按，属于桌面验收，不能由脚本假装点过。
 */
export interface TrayEvidenceExtras {
  /** 真实运行任务期间的采样（v1 审查问题 6）。 */
  runEvidence?: RunEvidenceReport | null
  /** 本次退出确认的真实结果（哪枚按钮 → 什么动作）。 */
  exitTrace?: TrayExitTrace | null
  /** 确认框答完之后引擎还活着吗（取消/保留在托盘时必须是活着的）。 */
  engineAfterDialog?: EngineState | null
  /** 回答之后应用继续存活了多久才被收尾（毫秒）。 */
  appKeptRunningMs?: number
  /** 取消终态取证（attempt2/rework1）：同一 runId 的 canceled 终态与任务快照。 */
  cancelFinal?: CancelFinalReport | null
}

export interface TrayEvidenceInput {
  tray: TrayController
  outPath: string
  electronArgs: string[]
  appVersion: string
  extras?: TrayEvidenceExtras
}

export function captureTrayEvidence(input: TrayEvidenceInput): string {
  const snapshot = input.tray.snapshot()
  const dialog = exitDialog(snapshot)
  const extras = input.extras ?? {}
  const report = {
    capturedAt: new Date().toISOString(),
    platform: process.platform,
    arch: process.arch,
    appVersion: input.appVersion,
    electronArgs: input.electronArgs,
    engine: snapshot.engine,
    runKnown: snapshot.runKnown,
    run: snapshot.run,
    distribution: snapshot.distribution,
    lastRun: snapshot.lastRun,
    // 真正交给 Electron 的菜单项（含类型、可用性、快捷键）
    menuEntries: input.tray.menuEntries(),
    exitDialog: {
      title: dialog.title,
      message: dialog.message,
      buttons: dialog.buttons,
      defaultId: dialog.defaultId,
      cancelId: dialog.cancelId,
      actions: dialog.actions,
    },
    runEvidence: extras.runEvidence ?? null,
    cancelFinal: extras.cancelFinal ?? null,
    exitTrace: extras.exitTrace ?? null,
    engineAfterDialog: extras.engineAfterDialog ?? null,
    appKeptRunningMs: extras.appKeptRunningMs ?? null,
  }
  writeFileSync(input.outPath, `${JSON.stringify(report, null, 2)}\n`)
  return input.outPath
}

/** 默认输出路径：docs/evidence/m5-tray/tray.json */
export function trayEvidencePath(cwd = process.cwd()): string {
  return path.join(cwd, 'docs/evidence/m5-tray/tray.json')
}
