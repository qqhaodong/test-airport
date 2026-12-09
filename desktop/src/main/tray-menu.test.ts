import { describe, expect, it } from 'vitest'
import {
  EMPTY_SNAPSHOT,
  buildTrayMenu,
  distributionLine,
  engineStatusLine,
  exitDialog,
  lastReportLine,
  menuBarTitle,
  progressPercent,
  resolveExitAction,
  trayMenuSignature,
} from './tray-menu'
import type { TraySnapshot } from './tray-menu'

/**
 * 托盘菜单的文案与退出确认（PRD 5.3.1（3）（4））。
 *
 * 样张里的数字是 18/49 个节点、37%，这里就按这组数断言：
 * 如果哪天进度算法被改成 floor 或者忘乘 100，这条测试会直接挂。
 */

// 「读到过状态」和「状态是 ready」是两件事：前者由 runKnown 表达。
const READY: TraySnapshot = {
  ...EMPTY_SNAPSHOT,
  engine: { status: 'ready', restarts: 0 },
  runKnown: true,
}

const RUNNING: TraySnapshot = {
  ...READY,
  run: { id: 'run-1', total: 49, completed: 18 },
  distribution: { running: true, port: 18080 },
}

/** 引擎进程活着，但 `/api/v1/runs` 这次没读到——不能说成「空闲」。 */
const UNKNOWN_RUN: TraySnapshot = { ...READY, runKnown: false, run: null }

describe('托盘状态行', () => {
  it('空闲时只报「引擎空闲」，菜单栏不占位置', () => {
    expect(engineStatusLine(READY)).toBe('引擎空闲')
    expect(menuBarTitle(READY)).toBe('')
  })

  it('运行中按真实节点数与百分比显示', () => {
    expect(progressPercent(18, 49)).toBe(37)
    expect(engineStatusLine(RUNNING)).toBe('正在检查 37% · 第 18/49 个节点')
    expect(menuBarTitle(RUNNING)).toBe('正在检查 37%')
  })

  it('引擎没就绪时不谎报空闲，也不显示假进度', () => {
    const starting: TraySnapshot = { ...EMPTY_SNAPSHOT, engine: { status: 'starting', restarts: 0 } }
    expect(engineStatusLine(starting)).toBe('引擎启动中')
    expect(menuBarTitle({ ...starting, run: RUNNING.run })).toBe('')
    expect(
      engineStatusLine({ ...EMPTY_SNAPSHOT, engine: { status: 'restarting', restarts: 2 } }),
    ).toBe('引擎重启中（第 2 次）')
    expect(
      engineStatusLine({ ...EMPTY_SNAPSHOT, engine: { status: 'unavailable', restarts: 3 } }),
    ).toBe('引擎不可用')
    expect(engineStatusLine({ ...EMPTY_SNAPSHOT, engine: { status: 'stopped', restarts: 0 } })).toBe(
      '引擎已停止',
    )
  })

  it('节点总数未知时只报百分比，不编造分母', () => {
    const snapshot: TraySnapshot = { ...READY, run: { id: 'r', total: 0, completed: 0 } }
    expect(engineStatusLine(snapshot)).toBe('正在检查 0%')
  })

  it('任务状态读不到时既不报空闲也不报进度，只说未知', () => {
    // v1 审查问题 4：`run === null` 曾被一律当成空闲，`/runs` 超时就会在菜单栏
    // 写「引擎空闲」，而用户可能正在跑一次全量体检。
    expect(engineStatusLine(UNKNOWN_RUN)).toBe('引擎状态未知')
    expect(menuBarTitle(UNKNOWN_RUN)).toBe('')
    // 三态要能区分开：未知 / 空闲 / 运行中。
    expect(engineStatusLine(READY)).toBe('引擎空闲')
    expect(engineStatusLine(RUNNING)).toBe('正在检查 37% · 第 18/49 个节点')
    // 未知时状态行不可点，「新建检查」仍可点（引擎确实是 ready 的）。
    const byId = new Map(buildTrayMenu(UNKNOWN_RUN).map((item) => [item.id, item]))
    expect(byId.get('status')?.label).toBe('引擎状态未知')
    expect(byId.get('new-check')?.enabled).toBe(true)
  })

  it('退出状态未确认时显示专用状态文案且禁用新检查', () => {
    const snapshot: TraySnapshot = {
      ...READY,
      engine: {
        status: 'unavailable',
        restarts: 0,
        canRetry: true,
        detail: '本地引擎退出超时，目前无法确认它已停止（PID 1234）',
      },
    }
    expect(engineStatusLine(snapshot)).toBe('引擎退出状态未确认')
    expect(buildTrayMenu(snapshot).find((item) => item.id === 'new-check')?.enabled).toBe(false)
  })

  it('托盘明确提示引擎退出状态未确认', () => {
    const snapshot: TraySnapshot = {
      ...EMPTY_SNAPSHOT,
      engine: {
        status: 'unavailable',
        restarts: 0,
        canRetry: false,
        detail: '本地引擎退出超时，目前无法确认它已停止（PID 1234）',
      },
    }
    expect(engineStatusLine(snapshot)).toBe('引擎退出状态未确认')
    expect(buildTrayMenu(snapshot).find((item) => item.id === 'new-check')?.enabled).toBe(false)
  })

  it('分发服务与最近报告按真实值给出', () => {
    expect(distributionLine(RUNNING)).toBe('导出分发服务 · 运行中 18080')
    expect(distributionLine({ ...READY, distribution: { running: false, port: 0 } })).toBe(
      '导出分发服务 · 已停止',
    )
    expect(distributionLine({ ...READY, distribution: null })).toBe('导出分发服务 · 不可用')
    expect(lastReportLine(READY)).toBe('最近一次报告 · 暂无')
    expect(
      lastReportLine({ ...READY, lastRun: { id: 'r1', status: 'done', finishedAt: '2026-11-05T01:12:00Z' } }),
    ).toMatch(/^最近一次报告 · \d{2}-\d{2} \d{2}:\d{2}$/)
  })
})

describe('托盘菜单', () => {
  it('按样张三组顺序给出菜单项，并带对应快捷键', () => {
    const menu = buildTrayMenu(RUNNING)
    expect(menu.map((item) => (item.type === 'separator' ? '---' : item.label))).toEqual([
      '正在检查 37% · 第 18/49 个节点',
      '---',
      '打开 IPCheck 体检台',
      '新建检查',
      '---',
      '导出分发服务 · 运行中 18080',
      expect.stringMatching(/^最近一次报告 · /),
      '---',
      '偏好设置…',
      '退出 IPCheck',
    ])
    const byId = new Map(menu.map((item) => [item.id, item]))
    expect(byId.get('open')?.accelerator).toBe('CmdOrCtrl+O')
    expect(byId.get('new-check')?.accelerator).toBe('CmdOrCtrl+N')
    expect(byId.get('preferences')?.accelerator).toBe('CmdOrCtrl+,')
    expect(byId.get('quit')?.accelerator).toBe('CmdOrCtrl+Q')
  })

  it('引擎没就绪时「新建检查 / 分发服务」不可点，状态行也不可点', () => {
    const menu = buildTrayMenu(EMPTY_SNAPSHOT)
    const byId = new Map(menu.map((item) => [item.id, item]))
    expect(byId.get('status')?.enabled).toBe(false)
    expect(byId.get('new-check')?.enabled).toBe(false)
    expect(byId.get('distribution')?.enabled).toBe(false)
    expect(byId.get('last-report')?.enabled).toBe(false)
    // 退出与打开体检台任何时候都要能点。
    expect(byId.get('quit')?.enabled).toBe(true)
    expect(byId.get('open')?.enabled).toBe(true)
  })

  it('没有更新源时不放「检查更新」这类空入口', () => {
    const labels = buildTrayMenu(READY).map((item) => item.label).join('|')
    expect(labels).not.toContain('检查更新')
  })
})

describe('托盘菜单更新去重（Task 7）', () => {
  it('相同快照给出相同签名；任一会影响菜单的状态变化都改变签名', () => {
    const base = trayMenuSignature(RUNNING)
    // 引擎状态没变时，每 5 秒的轮询结果签名必须一致，托盘不应反复重建
    expect(trayMenuSignature({ ...RUNNING })).toBe(base)

    // 签名必须覆盖所有影响菜单内容的字段：进度、引擎态、任务未知、分发、最近报告
    const variants: TraySnapshot[] = [
      { ...RUNNING, run: { id: 'run-1', total: 49, completed: 19 } },
      { ...RUNNING, engine: { status: 'unavailable', restarts: 1 } },
      { ...RUNNING, runKnown: false, run: null },
      { ...RUNNING, distribution: { running: false, port: 0 } },
      { ...RUNNING, lastRun: { id: 'r9', status: 'done', finishedAt: '2026-11-06T00:00:00Z' } },
    ]
    for (const variant of variants) {
      expect(trayMenuSignature(variant), JSON.stringify(variant)).not.toBe(base)
    }
  })
})

describe('退出确认对话框', () => {
  it('有任务在跑时三枚按钮、取消为初始焦点、正文点出第几个节点', () => {
    const spec = exitDialog(RUNNING)
    expect(spec.type).toBe('warning')
    expect(spec.title).toBe('退出 IPCheck 体检台？')
    expect(spec.buttons).toEqual(['取消', '保留在托盘', '退出并中止'])
    expect(spec.defaultId).toBe(0)
    expect(spec.cancelId).toBe(0)
    expect(spec.message).toContain('当前有 1 个检查任务正在运行（第 18/49 个节点）')
    expect(spec.message).toContain('已完成的结果会保留')
  })

  it('空闲时同一套按钮，正文改成停止引擎而不是中止任务', () => {
    const spec = exitDialog(READY)
    expect(spec.buttons).toEqual(['取消', '保留在托盘', '退出并中止'])
    expect(spec.message).toContain('没有正在运行的检查任务')
    expect(spec.message).toContain('停止引擎')
    expect(spec.message).not.toContain('中止任务')
  })

  it('状态读不到时不谎称没有任务，正文点明无法确认且仍可退出', () => {
    const spec = exitDialog(UNKNOWN_RUN)
    expect(spec.title).toBe('退出 IPCheck 体检台？')
    expect(spec.buttons).toEqual(['取消', '保留在托盘', '退出并中止'])
    expect(spec.defaultId).toBe(0)
    expect(spec.message).toContain('无法确认是否还有检查任务在运行')
    expect(spec.message).toContain('读取任务状态失败')
    // 不能写成「当前没有正在运行的检查任务」——那是没读到而不是没在跑。
    expect(spec.message).not.toContain('当前没有正在运行的检查任务')
    // 保守确认不等于卡死退出：第三枚按钮仍然是 quit。
    expect(resolveExitAction(spec, 2)).toBe('quit')
  })

  it('按钮索引映射固定；越界一律按取消处理，不会误退出', () => {
    const spec = exitDialog(RUNNING)
    expect(resolveExitAction(spec, 0)).toBe('cancel')
    expect(resolveExitAction(spec, 1)).toBe('stay-in-tray')
    expect(resolveExitAction(spec, 2)).toBe('quit')
    expect(resolveExitAction(spec, 7)).toBe('cancel')
  })
})
