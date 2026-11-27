import { beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { EnginePill, StatusBadge } from '@ipcheck/ui'
import type { CheckStatus, EnginePillStatus } from '@ipcheck/ui'
import { installBridge, m2Meta, renderRoute, resetHarness } from '../test/harness'
import { mockApi } from '../test/api-mock'

/**
 * Task 16R：状态编码与首检无障碍的回归网（行为级，非截图）。
 *
 * 两件事：
 *  1. **七态三重编码**（几何符号 + 中文标签 + 颜色）与引擎五态必须一一对应真实业务状态，
 *     不得虚构、合并或删改——这是验收条款「状态不只依赖颜色，且不改变业务语义」的机器化版本。
 *  2. **首检 modal 的键盘契约**：打开即聚焦、Tab/Shift+Tab 在卡内双向回环、Esc 关闭后
 *     焦点归还给触发元素、步骤序号用 aria-current 标记、步骤切换用 aria-live 播报。
 *     这些在真实窗口里已实测（见 docs/implementation-progress.md 5.54），这里锁住不让它回退。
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

describe('Task 16R：首检引导的键盘与读屏契约', () => {
  beforeEach(() => {
    resetHarness()
    // 预置「已跳过」：不自动弹出遮罩，但概览页保留可点击的入口条（与真实流程一致）。
    window.localStorage.setItem('ipcheck.guide.state', 'skipped')
    installBridge()
    // 计数来自引擎 meta（/api/v1/meta），入口条只在 runs === 0 时出现。
    mockApi([], m2Meta({ counts: { subscriptions: 0, nodes: 0, runs: 0 } }))
  })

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

  it('打开后焦点进入遮罩，步骤序号带 aria-current，步骤文案是 live region', async () => {
    await openGuideFromEntryBar()

    const dialog = await screen.findByRole('dialog', { name: '第一次检查，三步搞定' })
    expect(dialog.getAttribute('aria-modal')).toBe('true')
    expect(dialog.getAttribute('tabindex')).toBe('-1')
    await waitFor(() => expect(dialog.contains(document.activeElement)).toBe(true))

    const steps = within(dialog).getByLabelText('首检步骤')
    const items = steps.querySelectorAll('li')
    expect(items).toHaveLength(3)
    expect(items[0]?.getAttribute('aria-current')).toBe('step')
    expect(items[1]?.getAttribute('aria-current')).toBeNull()

    // 第 N 步文案变化要被播报（同页内容替换，读屏不会自己重新探索）。
    const subtitle = dialog.querySelector('.app-dialog__subtitle')
    expect(subtitle?.getAttribute('aria-live')).toBe('polite')
  })

  it('Tab 在卡内回环：末尾 Tab 回到首个可聚焦元素，首个 Shift+Tab 到末尾', async () => {
    await openGuideFromEntryBar()
    const dialog = await screen.findByRole('dialog', { name: '第一次检查，三步搞定' })

    const focusables = Array.from(
      dialog.querySelectorAll<HTMLElement>(
        'a[href], button:not([disabled]), input:not([disabled]), textarea:not([disabled]), select:not([disabled]), [tabindex]:not([tabindex="-1"])',
      ),
    ).filter((node) => !node.hasAttribute('hidden'))
    expect(focusables.length).toBeGreaterThan(2)

    const first = focusables[0]
    const last = focusables[focusables.length - 1]
    if (!first || !last) throw new Error('首检卡内可聚焦元素不足')

    last.focus()
    fireEvent.keyDown(window, { key: 'Tab' })
    expect(document.activeElement).toBe(first)

    first.focus()
    fireEvent.keyDown(window, { key: 'Tab', shiftKey: true })
    expect(document.activeElement).toBe(last)
  })

  it('Esc 关闭后焦点归还给入口条的「开始首检」按钮', async () => {
    const guide = await openGuideFromEntryBar()
    const dialog = within(guide).getByRole('dialog')
    expect(dialog.contains(document.activeElement)).toBe(true)

    fireEvent.keyDown(window, { key: 'Escape' })

    await waitFor(() => expect(screen.queryByTestId('first-run-guide')).toBeNull())
    await waitFor(() => {
      const active = document.activeElement as HTMLElement | null
      expect(active?.closest('[data-testid="first-run-entry-bar"]')).toBeTruthy()
    })
  })
})
