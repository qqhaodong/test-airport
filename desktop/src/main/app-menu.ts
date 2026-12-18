/**
 * 应用菜单（Task 7 · run-entry-guide）。
 *
 * Cmd+N 此前只挂在托盘菜单项上：macOS 的托盘菜单 accelerator 只在托盘菜单
 * 打开时生效，应用窗口在前台时 Cmd+N 根本收不到。真正的全局快捷键口径是
 * 主进程装配的**应用菜单**（Menu.setApplicationMenu）。
 *
 * 与托盘菜单一样，这个文件**不依赖 electron**：菜单结构与文案在这里算出来，
 * 行为测试才能覆盖「点击映射到正确动作」，而不是只测 setApplicationMenu 被调了一次。
 *
 * 「新建检查」与应用侧栏入口、托盘「新建检查」共用同一条流程：
 * 都是 showMainWindow(NEW_CHECK_ROUTE) → 渲染层导航到 /runs。
 */

/** 新建检查的目标路由：托盘、应用菜单与侧栏入口共用这一个常量。 */
export const NEW_CHECK_ROUTE = '/runs'

export interface AppMenuActions {
  /** 打开/聚焦主窗口（不导航）。 */
  openApp: () => void
  /** 打开主窗口并进入「检查任务」页发起新检查。 */
  newCheck: () => void
}

export interface AppMenuItem {
  label: string
  accelerator?: string
  click: () => void
}

/**
 * 应用菜单的核心两项。快捷键口径与托盘菜单完全一致
 * （打开 CmdOrCtrl+O / 新建检查 CmdOrCtrl+N），避免同一动作两套快捷键。
 */
export function buildAppMenuItems(actions: AppMenuActions): AppMenuItem[] {
  return [
    { label: '打开 IPCheck 体检台', accelerator: 'CmdOrCtrl+O', click: actions.openApp },
    { label: '新建检查', accelerator: 'CmdOrCtrl+N', click: actions.newCheck },
  ]
}
