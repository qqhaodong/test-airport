import { beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { EnginePill, StatusBadge } from '@ipcheck/ui'
import type { CheckStatus, EnginePillStatus } from '@ipcheck/ui'
import { installBridge, m2Meta, makeNode, renderRoute, resetHarness } from '../test/harness'
import { json, mockApi } from '../test/api-mock'
import type { MockApiHandle, MockRoute } from '../test/api-mock'

/**
 * Task 16R：状态编码与首检无障碍的回归网（行为级，非截图）。
 *
 * 两件事：
 *  1. **七态三重编码**（几何符号 + 中文标签 + 颜色）与引擎五态必须一一对应真实业务状态，
 *     不得虚构、合并或删改——这是验收条款「状态不只依赖颜色，且不改变业务语义」的机器化版本。
 *  2. **首检全窗引导的键盘契约**：打开即聚焦步骤标题、背景 inert、Tab/Shift+Tab 在引导内
 *     双向回环、Esc 不提供跳过、步骤条当前步用 aria-current 标记、切换步骤后焦点移到新标题。
 */

const CHECK_STATUSES: CheckStatus[] = [
  'ok',
  'region_blocked',
  'risk_blocked',
  'timeout',
  'tls_failed',
  'dns_failed',
  'skipped',
]

const ENGINE_STATUSES: EnginePillStatus[] = ['ready', 'starting', 'unavailable', 'restarting', 'stopped']

describe('Task 16R：七态三重编码（符号 + 中文标签 + 颜色）', () => {
  it('七个检查状态各自有几何符号、中文标签与独立色类，符号对读屏隐藏', () => {
    const labels = new Set<string>()
    const glyphs = new Set<string>()
    const classes = new Set<string>()

    for (const status of CHECK_STATUSES) {
      const { container, unmount } = render(<StatusBadge status={status} />)
      const glyph = container.querySelector('.ui-status__glyph')
      const label = container.querySelector('.ui-status__label')

      // 三重编码：符号（aria-hidden，不重复念）、标签（真实中文文案）、颜色（状态类）。
      expect(glyph?.getAttribute('aria-hidden')).toBe('true')
      expect((glyph?.textContent ?? '').trim().length).toBeGreaterThan(0)
      expect((label?.textContent ?? '').trim().length).toBeGreaterThan(0)
      expect(container.querySelector(`.ui-status--${status}`)).toBeTruthy()

      // 七态互不合并：符号唯一、标签唯一、色类唯一（颜色永远不是唯一线索）。
      glyphs.add((glyph?.textContent ?? '').trim())
      labels.add((label?.textContent ?? '').trim())
      classes.add(status)
      unmount()
    }

    expect(glyphs.size).toBe(CHECK_STATUSES.length)
    expect(labels.size).toBe(CHECK_STATUSES.length)
    expect(classes.size).toBe(CHECK_STATUSES.length)
  })

  it('引擎五态各有中文标签，并以 role=status + aria-live 播报状态变化', () => {
    const labels = new Set<string>()
    for (const status of ENGINE_STATUSES) {
      const { container, unmount } = render(<EnginePill status={status} />)
      const pill = container.querySelector('.ui-engine-pill')
      expect(pill?.getAttribute('role')).toBe('status')
      expect(pill?.getAttribute('aria-live')).toBe('polite')
      // 圆点是纯装饰，语义由中文标签承担。
      expect(container.querySelector('.ui-engine-pill__dot')?.getAttribute('aria-hidden')).toBe('true')
      const label = (container.querySelector('.ui-engine-pill__label')?.textContent ?? '').trim()
      expect(label.length).toBeGreaterThan(0)
      labels.add(label)
      unmount()
    }
    expect(labels.size).toBe(ENGINE_STATUSES.length)
  })
})

describe('首检引导（全窗）的键盘与读屏契约', () => {
  beforeEach(() => {
    resetHarness()
    // 预置「已跳过」（历史状态）：不自动弹出，概览页保留可点击的入口条。
    window.localStorage.setItem('ipcheck.guide.state', 'skipped')
    installBridge()
    // 计数来自引擎 meta（/api/v1/meta），入口条只在 runs === 0 时出现。
    api = mockApi(guideRoutes(), m2Meta({ counts: { subscriptions: 1, nodes: 1, runs: 0 } }))
  })

  /** 测试手里握着的事件流：推 finished 之前检查一直处于进行中。 */
  let finishRun: (() => void) | null = null

  /** 合成引擎的请求记录：用来核对「开始体检」只提交一次检查。 */
  let api: MockApiHandle

  /** 合成引擎：已有 1 个节点，检查在测试推送 finished 后 done（example.com 夹具）。 */
  function guideRoutes(): MockRoute[] {
    const job = {
      id: 'run_a11y_1',
      status: 'running',
      createdAt: '2026-11-30T07:00:00+08:00',
      startedAt: '2026-11-30T07:00:00+08:00',
      total: 1,
      completed: 0,
      results: [],
      speedTest: false,
    }
    const done = { ...job, status: 'done', completed: 1, finishedAt: '2026-11-30T07:00:02+08:00' }
    const node = makeNode({ id: 'node-a11y', name: '香港-01', host: 'hk.example.com' })
    return [
      { method: 'GET', path: '/api/v1/nodes', respond: () => json({ items: [node], total: 1, matched: 1 }) },
      { method: 'GET', path: '/api/v1/runs', respond: () => json({ items: [], total: 0 }) },
      { method: 'POST', path: '/api/v1/runs', respond: () => json(job, 202) },
      {
        method: 'GET',
        path: /^\/api\/v1\/runs\/[^/]+\/events$/,
        respond: () => {
          const body = new ReadableStream<Uint8Array>({
            start(controller) {
              finishRun = () =>
                controller.enqueue(
                  new TextEncoder().encode(
                    `id: 1\nevent: finished\ndata: ${JSON.stringify({ id: 1, type: 'finished', job: done })}\n\n`,
                  ),
                )
            },
          })
          return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } })
        },
      },
    ]
  }

  async function openGuideFromEntryBar(): Promise<HTMLElement> {
    renderRoute('/overview')
    const entry = await screen.findByTestId('first-run-entry-bar')
    // 入口条是带名称的 region：标题与说明各自有 id，读屏可跳读。
    const labelledBy = entry.getAttribute('aria-labelledby')
    const describedBy = entry.getAttribute('aria-describedby')
    expect(labelledBy).toBeTruthy()
    expect(describedBy).toBeTruthy()
    expect(document.getElementById(labelledBy ?? '')?.textContent).toContain('开始第一次节点体检')
    expect(document.getElementById(describedBy ?? '')?.textContent).toContain('数据留在本机')

    const start = within(entry).getByRole('button', { name: '开始首检' })
    start.focus()
    fireEvent.click(start)
    return screen.findByTestId('first-run-guide')
  }

  it('打开后焦点落在步骤标题，背景 inert，步骤条当前步带 aria-current', async () => {
    await openGuideFromEntryBar()

    const dialog = await screen.findByRole('dialog', { name: '开始前导入节点' })
    expect(dialog.getAttribute('aria-modal')).toBe('true')
    const heading = within(dialog).getByRole('heading', { name: '开始前导入节点' })
    expect(heading.getAttribute('tabindex')).toBe('-1')
    await waitFor(() => expect(document.activeElement).toBe(heading))
    // 背景（含入口条所在的主面板）键盘与读屏都进不去
    expect(document.querySelector('.app-body')?.hasAttribute('inert')).toBe(true)
    expect(document.querySelector('.app-titlebar')?.getAttribute('aria-hidden')).toBe('true')

    const steps = within(dialog).getByRole('group', { name: '首检步骤' })
    const items = steps.querySelectorAll('.ant-steps-item')
    expect(items).toHaveLength(3)
    expect(items[0]?.getAttribute('aria-current')).toBe('step')
    expect(items[1]?.getAttribute('aria-current')).toBeNull()
    // 序号/勾选图标是装饰：读屏读标题，不读英文图标名
    expect(steps.querySelector('.ant-steps-item-icon')?.getAttribute('aria-hidden')).toBe('true')
  })

  it('Tab 在引导内回环：末尾 Tab 回到首个可聚焦元素，标题上 Shift+Tab 到末尾', async () => {
    await openGuideFromEntryBar()
    const dialog = await screen.findByRole('dialog', { name: '开始前导入节点' })

    const focusables = Array.from(
      dialog.querySelectorAll<HTMLElement>(
        'a[href], button:not([disabled]), input:not([disabled]), textarea:not([disabled]), select:not([disabled]), [tabindex]:not([tabindex="-1"])',
      ),
    ).filter((node) => node.tabIndex >= 0 && !node.closest('[aria-hidden="true"], [hidden]'))
    expect(focusables.length).toBeGreaterThan(2)

    const first = focusables[0]
    const last = focusables[focusables.length - 1]
    if (!first || !last) throw new Error('引导内可聚焦元素不足')

    last.focus()
    fireEvent.keyDown(window, { key: 'Tab' })
    expect(document.activeElement).toBe(first)

    within(dialog).getByRole('heading', { name: '开始前导入节点' }).focus()
    fireEvent.keyDown(window, { key: 'Tab', shiftKey: true })
    expect(document.activeElement).toBe(last)
  })

  it('Esc 不关闭引导（不提供跳过），状态保持原样', async () => {
    await openGuideFromEntryBar()
    fireEvent.keyDown(window, { key: 'Escape' })
    expect(screen.getByTestId('first-run-guide')).toBeTruthy()
    expect(window.localStorage.getItem('ipcheck.guide.state')).toBe('skipped')
  })

  it('切换步骤后焦点移到新步骤的标题（导入 → 检查 → 系统）', async () => {
    await openGuideFromEntryBar()
    const dialog = await screen.findByRole('dialog', { name: '开始前导入节点' })
    await within(dialog).findByTestId('guide-existing-nodes')


    // F1 修复：「下一步」进入范围确认屏，而不是直接开始检查
    fireEvent.click(within(dialog).getByRole('button', { name: /下一步/ }))


    // 等待范围确认屏出现
    await screen.findByTestId('guide-scope-confirm')
    const scopeDialog = await screen.findByRole('dialog', { name: '开始前导入节点' })


    // 等待「开始体检」按钮可操作（importing=false 且 starting=false）。按精确名称查询：
    // 空闲状态的可访问名就是按钮文字，不能带着「下一步」批次遗留的 loading 图标。
    // 项目没有装 jest-dom，直接断言原生 disabled 属性。
    const startButton = within(scopeDialog).getByRole('button', { name: '开始体检' }) as HTMLButtonElement
    await waitFor(() => {
      expect(startButton.disabled).toBe(false)
    })
    expect(startButton.hasAttribute('aria-busy')).toBe(false)
    expect(api.count('/api/v1/runs', 'POST')).toBe(0)

    // 点击「开始体检」才真正发起检查并进入检查页
    fireEvent.click(startButton)

    const checking = await screen.findByRole('heading', { name: '正在检查节点' })
    await waitFor(() => expect(document.activeElement).toBe(checking))
    // 提交检查只一次；此时事件流还没回报，不拿创建快照冒充进度。
    expect(api.count('/api/v1/runs', 'POST')).toBe(1)

    await waitFor(() => expect(finishRun).toBeTruthy())
    finishRun?.()
    const done = await screen.findByRole('heading', { name: '检查已完成' })
    await waitFor(() => expect(document.activeElement).toBe(done))

    fireEvent.click(screen.getByRole('button', { name: '进入系统' }))
    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())
  })
})
