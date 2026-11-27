import { Menu, Tray, dialog, nativeImage } from 'electron'
import type { MenuItemConstructorOptions } from 'electron'
import type { EngineSupervisor } from './engine'
import { trayIconPng } from './tray-icon'
import { EMPTY_SNAPSHOT, buildTrayMenu, exitDialog, menuBarTitle, resolveExitAction, trayMenuSignature } from './tray-menu'
import type { ExitDialog, TrayItemId, TraySnapshot } from './tray-menu'
import { NEW_CHECK_ROUTE } from './app-menu'
import { cancelRunningCheck, fetchTraySnapshot } from './tray-status'

/**
 * macOS 菜单栏托盘（PRD 5.3.1（3）（4））。
 *
 * 三件事必须是真的：
 * 1. 状态行来自引擎真实进度（`/api/v1/runs`），不是写死的样张文案；
 * 2. 「退出 IPCheck」先弹三枚按钮的确认框，取消是初始焦点、Esc 等价取消；
 * 3. 确认退出会先中止在跑的检查、再让壳层停 sidecar，端口与进程都要收干净。
 */
export interface TrayDeps {
  supervisor: EngineSupervisor
  /** 把主窗口带到某个页面（页面级白名单在主进程里判过）。 */
  showWindow: (route?: string) => void
  /** 「保留在托盘」：不退出，把窗口收起来。 */
  stayInTray: () => void
  /** 已确认退出：由调用方走既有 before-quit 清理链路。 */
  confirmQuit: () => void
  pollIntervalMs?: number
}

export interface TrayMenuEntry {
  label: string
  enabled: boolean
  accelerator?: string
  type: string
}

export interface TrayExitTrace {
  /** 本次弹出的确认框口径（标题/正文/按钮/初始焦点）。 */
  dialog: ExitDialog
  /** 实际得到的按钮索引与解析出的动作；脚本化时 response 来自环境变量。 */
  response: number
  action: ExitDialog['actions'][number]
  /** 是否真的弹了系统对话框（取证时区分「脚本化点按钮」与「无人值守」）。 */
  scripted: boolean
  /**
   * 弹框那一刻读到的任务状态（**当次现读**，不是 5 秒轮询的缓存）。
   *
   * 独立复现（attempt3）指出的正是这一点：拿旧快照决定文案，采样之后才开跑
   * 的任务会被说成「当前没有正在运行」，退出时也不会被取消。
   */
  runAtDialog: TraySnapshot['run']
  runKnownAtDialog: boolean
  /** 点下按钮那一刻再读一次：模态对话可能停留很久，期间任务可能开跑或结束。 */
  runAtQuit: TraySnapshot['run']
  runKnownAtQuit: boolean | null
  /** 真正发过取消的任务与引擎答复；`ok=false` 表示没取消成（已结束或网络断）。 */
  cancelled: Array<{ runId: string; ok: boolean; status: number }>
  /** 从弹框到点按钮之间隔了多久（毫秒）。 */
  dialogOpenMs: number
}

export interface TrayController {
  /** 轮询用的刷新：与进行中的那次共用同一个请求，避免堆积。 */
  refresh: () => Promise<TraySnapshot>
  /**
   * 强制现读一次：不复用轮询缓存、也不复用进行中的那次。
   * 退出判定必须用它——「有没有任务在跑」不能拿最多 5 秒前的旧快照回答。
   */
  freshSnapshot: () => Promise<TraySnapshot>
  snapshot: () => TraySnapshot
  /** 真正交给 Electron 的菜单项（取证用：证明模板被接受、条目没被丢掉）。 */
  menuEntries: () => TrayMenuEntry[]
  /** 最近一次退出确认的痕迹（取证用）。 */
  exitTrace: () => TrayExitTrace | null
  /** 供测试与退出流程直接请求「退出」确认框；返回本次确认的痕迹。 */
  requestQuit: () => Promise<TrayExitTrace>
  destroy: () => void
}

const MENU_ROUTES: Partial<Record<TrayItemId, string>> = {
  open: '/overview',
  // 与应用菜单、侧栏入口共用同一个路由常量：三条入口是同一条「新建检查」流程。
  'new-check': NEW_CHECK_ROUTE,
  distribution: '/export',
  'last-report': '/runs',
  preferences: '/settings/subscriptions',
}

export function createAppTray(deps: TrayDeps): TrayController {
  const image = nativeImage.createFromBuffer(trayIconPng(22))
  // 模板图：由系统按明暗主题着色，不自己画深色/浅色两套。
  image.setTemplateImage(true)

  const tray = new Tray(image)
  tray.setToolTip('IPCheck 体检台')

  let current: TraySnapshot = { ...EMPTY_SNAPSHOT, engine: deps.supervisor.getState() }
  let trace: TrayExitTrace | null = null
  let currentMenu: Menu | null = null
  /**
   * 上一次渲染的菜单签名。轮询每 5 秒一次，状态没变就不重建菜单：
   * 重建本身会让打开中的菜单闪没，也是无谓的 IPC 抖动（Task 7）。
   */
  let lastSignature: string | null = null
  let polling: Promise<TraySnapshot> | null = null
  let timer: NodeJS.Timeout | null = null
  let destroyed = false
  /**
   * 最近一次真的看到过的运行中任务。
   *
   * 退出那一刻如果 `/runs` 正好读不到，至少还能拿它兜底去取消一次——
   * 取消一个已经结束的任务只会回 409，没有副作用；漏取消则是任务被硬杀。
   */
  let lastSeenRunId: string | null = null

  const source = () => {
    const config = deps.supervisor.getConfig()
    return { baseUrl: config.apiBase, token: config.token }
  }

  const render = () => {
    if (destroyed) return
    // 状态没变化就不重建：签名覆盖所有影响菜单内容的字段（见 trayMenuSignature）。
    const signature = trayMenuSignature(current)
    if (signature === lastSignature) return
    lastSignature = signature
    const template: MenuItemConstructorOptions[] = buildTrayMenu(current).map((item) => {
      if (item.type === 'separator') return { type: 'separator' }
      return {
        id: item.id,
        label: item.label,
        enabled: item.enabled,
        ...(item.accelerator ? { accelerator: item.accelerator } : {}),
        click: () => {
          void handle(item.id)
        },
      }
    })
    currentMenu = Menu.buildFromTemplate(template)
    tray.setContextMenu(currentMenu)
    if (process.platform === 'darwin') {
      tray.setTitle(menuBarTitle(current))
    }
  }

  const handle = async (id: TrayItemId): Promise<void> => {
    if (id === 'quit') {
      await requestQuit()
      return
    }
    const route = MENU_ROUTES[id]
    if (route) deps.showWindow(route)
  }

  const requestQuit = async (): Promise<TrayExitTrace> => {
    // 第一件事是**现读**，不是读缓存。
    //
    // 独立复现（attempt3）：上一次采样是 5 秒前，用户在这之后起了检查，
    // 托盘缓存里 run 还是 null，于是确认框说「当前没有正在运行的检查任务」，
    // 点「退出并中止」也不会去取消——引擎被直接停掉，任务等于被硬杀。
    const atDialog = await readFresh()
    const openedAt = Date.now()
    const spec = exitDialog(atDialog)
    // 取证模式：宿主是无人值守的，弹不出也点不了系统对话框。用环境变量指定
    // 「点了第几枚按钮」，走的是**同一条**分支判断，只是跳过 modal 本身。
    const scripted = process.env.IPCHECK_TRAY_DIALOG_RESPONSE
    let response: number
    const isScripted = scripted !== undefined && scripted !== ''
    if (isScripted) {
      response = Number.parseInt(scripted, 10)
      if (!Number.isFinite(response)) response = 0
    } else {
      const shown = await dialog.showMessageBox({
        type: spec.type,
        message: spec.title,
        detail: spec.message,
        buttons: [...spec.buttons],
        defaultId: spec.defaultId,
        cancelId: spec.cancelId,
        noLink: true,
      })
      response = shown.response
    }
    const dialogOpenMs = Date.now() - openedAt
    const action = resolveExitAction(spec, response)
    trace = {
      dialog: spec,
      response,
      action,
      scripted: isScripted,
      runAtDialog: atDialog.run,
      runKnownAtDialog: atDialog.runKnown,
      runAtQuit: null,
      runKnownAtQuit: null,
      cancelled: [],
      dialogOpenMs,
    }
    if (action === 'cancel') return trace
    if (action === 'stay-in-tray') {
      deps.stayInTray()
      return trace
    }

    // 「退出并中止」：对话框是模态的，可能停留很久。这期间任务可能刚开跑、
    // 也可能已经跑完，所以按**点下按钮这一刻**的状态重新判定一次，两次看到的
    // 任务都要取消（取消已结束的任务只会 409）。
    const atQuit = await readFresh()
    trace.runAtQuit = atQuit.run
    trace.runKnownAtQuit = atQuit.runKnown
    const candidates = new Set<string>()
    if (atDialog.run) candidates.add(atDialog.run.id)
    if (atQuit.run) candidates.add(atQuit.run.id)
    // 这一轮没读到：用最近一次真的见过的任务兜底，不做「读不到就当没有」。
    if (!atQuit.runKnown && lastSeenRunId) candidates.add(lastSeenRunId)
    for (const runId of candidates) {
      const outcome = await cancelRunningCheck(source(), runId)
      trace.cancelled.push({ runId, ok: Boolean(outcome?.ok), status: outcome?.status ?? 0 })
    }
    // 先返回痕迹再确认退出：confirmQuit 会触发 before-quit，那里会把 tray 销毁，
    // 调用方之后再问 exitTrace() 就晚了（v1 审查问题 6 现场踩到过一次）。
    const result = trace
    deps.confirmQuit()
    return result
  }

  /** 发一次真实请求并更新缓存；与轮询共用 `polling` 做串行化。 */
  const startPoll = (): Promise<TraySnapshot> => {
    const task = (async () => {
      try {
        const next = await fetchTraySnapshot(source(), deps.supervisor.getState())
        if (destroyed) return current
        current = next
        if (next.run) lastSeenRunId = next.run.id
        render()
      } finally {
        polling = null
      }
      return current
    })()
    polling = task
    return task
  }

  const refresh = async (): Promise<TraySnapshot> => {
    if (destroyed) return current
    // 串行化：上一次轮询没回来就复用同一个 Promise，避免堆积请求。
    if (polling) return polling
    return startPoll()
  }

  /**
   * 强制现读：先等掉进行中的那次（保证 `current` 的写入顺序），再发一次新的。
   * 读失败时 `fetchTraySnapshot` 自己会返回 `runKnown=false`，不会抛。
   */
  const readFresh = async (): Promise<TraySnapshot> => {
    if (destroyed) return current
    if (polling) await polling.catch(() => undefined)
    if (destroyed) return current
    return startPoll()
  }

  tray.on('click', () => deps.showWindow())
  tray.on('double-click', () => deps.showWindow())
  render()
  void refresh()

  const interval = deps.pollIntervalMs ?? 5_000
  timer = setInterval(() => {
    void refresh()
  }, interval)
  timer.unref?.()

  return {
    refresh,
    freshSnapshot: readFresh,
    snapshot: () => current,
    menuEntries: () =>
      (currentMenu?.items ?? []).map((item) => ({
        label: item.label,
        enabled: item.enabled,
        accelerator: item.accelerator ?? undefined,
        type: item.type,
      })),
    exitTrace: () => trace,
    requestQuit,
    destroy: () => {
      destroyed = true
      if (timer) clearInterval(timer)
      timer = null
      tray.destroy()
    },
  }
}
