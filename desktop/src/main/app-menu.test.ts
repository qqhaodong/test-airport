import { describe, expect, it } from 'vitest'
import { NEW_CHECK_ROUTE, buildAppMenuItems } from './app-menu'

/**
 * 应用菜单（Task 7 · run-entry-guide）。
 *
 * Cmd+N 此前只挂在托盘菜单项上：托盘不在焦点时（应用窗口在前台）快捷键
 * 根本收不到。这里验证的是主进程装配的应用菜单——纯函数无 electron 依赖，
 * 行为测试只看菜单结构与动作映射。
 */

function recordingActions() {
  const calls: string[] = []
  return {
    calls,
    actions: {
      openApp: () => calls.push('openApp'),
      newCheck: () => calls.push('newCheck'),
    },
  }
}

describe('应用菜单', () => {
  it('新建检查路由与托盘入口共用 /runs，两条入口是同一条流程', () => {
    expect(NEW_CHECK_ROUTE).toBe('/runs')
  })

  it('提供「打开体检台 / 新建检查」，快捷键与托盘一致且动作可达', () => {
    const { calls, actions } = recordingActions()
    const items = buildAppMenuItems(actions)

    const byLabel = new Map(items.map((item) => [item.label, item]))
    const open = byLabel.get('打开 IPCheck 体检台')
    const newCheck = byLabel.get('新建检查')

    // 入口必须存在且快捷键口径与托盘菜单完全一致
    expect(open, '应用菜单缺少「打开 IPCheck 体检台」').toBeTruthy()
    expect(newCheck, '应用菜单缺少「新建检查」').toBeTruthy()
    expect(open?.accelerator).toBe('CmdOrCtrl+O')
    expect(newCheck?.accelerator).toBe('CmdOrCtrl+N')

    // 点击映射到正确动作，不是装饰品
    newCheck?.click()
    open?.click()
    expect(calls).toEqual(['newCheck', 'openApp'])
  })
})
