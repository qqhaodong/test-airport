import type { EngineState } from '@ipcheck/contracts'

/**
 * 菜单栏与托盘菜单（PRD 5.3.1（3）（4））。
 *
 * 这个文件**不依赖 electron**：菜单项文案、状态行、退出确认对话框的标题/正文/
 * 按钮顺序全部在这里算出来，行为测试才能覆盖到「18/49 个节点 → 37%」这种口径，
 * 而不是只测「Tray 被 new 了一次」。
 */

/** 托盘轮询拿到的真实状态快照。 */
export interface TraySnapshot {
  engine: EngineState
  /**
   * 「有没有任务在跑」这件事读到了没有。
   *
   * `run === null` 有两种完全不同的含义：确实空闲，或者根本没读到。
   * 把两者混成一个 null，界面就会在 `/runs` 超时的时候报「引擎空闲」——
   * v1 审查指出的正是这一点，而且退出确认会因此被跳过。
   */
  runKnown: boolean
  /** 正在跑的检查任务；没有就是 null（必须结合 runKnown 解释）。 */
  run: { id: string; total: number; completed: number } | null
  /** 分发服务状态；引擎没接分发能力时为 null。 */
  distribution: { running: boolean; port: number } | null
  /** 最近一次已结束的检查任务。 */
  lastRun: { id: string; finishedAt: string; status: string } | null
}

export const EMPTY_SNAPSHOT: TraySnapshot = {
  engine: { status: 'starting', restarts: 0 },
  // 还没问过引擎：默认「不知道」，不能默认「空闲」。
  runKnown: false,
  run: null,
  distribution: null,
  lastRun: null,
}

/** 进度百分比：与 PRD 样张一致，18/49 → 37。 */
export function progressPercent(completed: number, total: number): number {
  if (!Number.isFinite(completed) || !Number.isFinite(total) || total <= 0) return 0
  const ratio = Math.min(Math.max(completed / total, 0), 1)
  return Math.round(ratio * 100)
}

/** 托盘菜单首行 / 菜单栏右侧状态文案。 */
export function engineStatusLine(snapshot: TraySnapshot): string {
  const { engine, run } = snapshot
  if (engine.status !== 'ready') {
    switch (engine.status) {
      case 'starting':
        return '引擎启动中'
      case 'restarting':
        return `引擎重启中（第 ${Math.max(engine.restarts, 1)} 次）`
      case 'unavailable':
        if (engine.detail?.includes('目前无法确认它已停止')) return '引擎退出状态未确认'
        return '引擎不可用'
      case 'stopped':
        return '引擎已停止'
      default:
        return '引擎状态未知'
    }
  }
  if (!snapshot.runKnown) return '引擎状态未知'
  if (!run) return '引擎空闲'
  const percent = progressPercent(run.completed, run.total)
  if (run.total <= 0) return `正在检查 ${percent}%`
  return `正在检查 ${percent}% · 第 ${run.completed}/${run.total} 个节点`
}

/** 菜单栏图标右侧的短文案；空闲时不占位置（返回空串）。 */
export function menuBarTitle(snapshot: TraySnapshot): string {
  // 状态未知时不占菜单栏位置：宁可少显示，也不写一个自己没读到的事实。
  if (!snapshot.runKnown || !snapshot.run || snapshot.engine.status !== 'ready') return ''
  return `正在检查 ${progressPercent(snapshot.run.completed, snapshot.run.total)}%`
}

export type TrayItemId =
  | 'status'
  | 'open'
  | 'new-check'
  | 'distribution'
  | 'last-report'
  | 'preferences'
  | 'quit'
  | 'separator-1'
  | 'separator-2'
  | 'separator-3'

export interface TrayMenuItem {
  id: TrayItemId
  label: string
  enabled: boolean
  accelerator?: string
  type?: 'normal' | 'separator'
}

function separator(id: TrayItemId): TrayMenuItem {
  return { id, label: '', enabled: false, type: 'separator' }
}

function formatClock(iso: string): string {
  const value = new Date(iso)
  if (Number.isNaN(value.getTime())) return '时间未知'
  const pad = (input: number) => String(input).padStart(2, '0')
  return `${pad(value.getMonth() + 1)}-${pad(value.getDate())} ${pad(value.getHours())}:${pad(value.getMinutes())}`
}

export function distributionLine(snapshot: TraySnapshot): string {
  const distribution = snapshot.distribution
  if (!distribution) return '导出分发服务 · 不可用'
  if (!distribution.running) return '导出分发服务 · 已停止'
  return `导出分发服务 · 运行中 ${distribution.port}`
}

export function lastReportLine(snapshot: TraySnapshot): string {
  if (!snapshot.lastRun) return '最近一次报告 · 暂无'
  return `最近一次报告 · ${formatClock(snapshot.lastRun.finishedAt)}`
}

/**
 * 托盘菜单项，顺序按 PRD 样张的三组：
 * （打开体检台 / 新建检查）（导出分发服务 / 最近一次报告）（偏好设置 / 退出）。
 *
 * 样张里还有一条「检查更新 · v1.0.1 可用」——本阶段没有发布渠道与更新源
 * （M0 已明确证书、签名与发布渠道不在范围内），放一条永远点不动的假入口
 * 比缺一条更糟，因此不实现，见 docs/implementation-progress.md「M5 范围说明」。
 */
export function buildTrayMenu(snapshot: TraySnapshot): TrayMenuItem[] {
  const ready = snapshot.engine.status === 'ready'
  return [
    { id: 'status', label: engineStatusLine(snapshot), enabled: false },
    separator('separator-1'),
    { id: 'open', label: '打开 IPCheck 体检台', enabled: true, accelerator: 'CmdOrCtrl+O' },
    { id: 'new-check', label: '新建检查', enabled: ready, accelerator: 'CmdOrCtrl+N' },
    separator('separator-2'),
    {
      id: 'distribution',
      label: distributionLine(snapshot),
      enabled: ready && snapshot.distribution !== null,
    },
    {
      id: 'last-report',
      label: lastReportLine(snapshot),
      enabled: snapshot.lastRun !== null,
    },
    separator('separator-3'),
    { id: 'preferences', label: '偏好设置…', enabled: true, accelerator: 'CmdOrCtrl+,' },
    { id: 'quit', label: '退出 IPCheck', enabled: true, accelerator: 'CmdOrCtrl+Q' },
  ]
}

/**
 * 托盘菜单内容的签名：覆盖所有会影响菜单/标题渲染的字段
 * （引擎状态与重启数、任务可知性、任务进度、分发服务、最近报告）。
 *
 * 托盘每 5 秒轮询一次；没有变化时就不应重建菜单（Task 7：托盘菜单
 * 仅在状态变化时更新）。签名相同 ⇒ 菜单一定相同。
 */
export function trayMenuSignature(snapshot: TraySnapshot): string {
  const run = snapshot.run
  const distribution = snapshot.distribution
  const lastRun = snapshot.lastRun
  return [
    snapshot.engine.status,
    snapshot.engine.restarts,
    snapshot.runKnown,
    run ? `${run.id}:${run.total}:${run.completed}` : 'null',
    distribution ? `${distribution.running}:${distribution.port}` : 'null',
    lastRun ? `${lastRun.id}:${lastRun.status}:${lastRun.finishedAt}` : 'null',
  ].join('|')
}

export interface ExitDialog {
  type: 'warning'
  title: string
  message: string
  buttons: [string, string, string]
  defaultId: number
  cancelId: number
  /** 每枚按钮对应的动作，供调用方按 `response` 查表。 */
  actions: ['cancel', 'stay-in-tray', 'quit']
}

/**
 * 退出确认（PRD 5.3.1（3）③ /（4））。
 *
 * 三枚按钮固定为「取消 / 保留在托盘 / 退出并中止」，取消是初始焦点（defaultId 0）
 * 且 Esc 等价取消（cancelId 0）。有任务在跑时正文必须点出第几个节点。
 *
 * 状态读不到时按**保守**处理：不谎称「没有正在运行的任务」，而是明说无法确认，
 * 用户仍然可以选择退出（不能因为一次网络抖动就把退出卡死）。
 */
export function exitDialog(snapshot: TraySnapshot): ExitDialog {
  const base = '退出 IPCheck 体检台？'
  const tail = '退出会中止任务并释放测试端口，已完成的结果会保留。'
  // 「有没有任务在跑」只看 runKnown：run 是引擎 `/api/v1/runs` 的真实返回，
  // 只要读到了就以它为准，不再拿壳层的引擎状态二次否决——否则壳层状态稍慢一拍
  // 就会出现「明明在跑却说没有」的相反错误。
  const running = snapshot.runKnown ? snapshot.run : null
  let message: string
  if (running) {
    message = `当前有 1 个检查任务正在运行（第 ${running.completed}/${running.total} 个节点）。${tail}`
  } else if (!snapshot.runKnown) {
    message = `无法确认是否还有检查任务在运行（读取任务状态失败）。如仍在运行，${tail.slice(3)}`
  } else {
    message = `当前没有正在运行的检查任务。${tail.replace('退出会中止任务并释放测试端口', '退出会停止引擎并释放测试端口')}`
  }
  return {
    type: 'warning',
    title: base,
    message,
    buttons: ['取消', '保留在托盘', '退出并中止'],
    defaultId: 0,
    cancelId: 0,
    actions: ['cancel', 'stay-in-tray', 'quit'],
  }
}

/** 把 `dialog.showMessageBox` 的 response 索引翻成动作；越界按取消处理。 */
export function resolveExitAction(dialog: ExitDialog, response: number): ExitDialog['actions'][number] {
  return dialog.actions[response] ?? 'cancel'
}
