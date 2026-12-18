import { render, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { MetricCard } from './MetricCard'

/**
 * MetricCard 的可访问名称。
 *
 * 这些卡片在概览页是「指标名 + 大数字 + 单位 + 脚注说明」三行可见文本，整卡可点击。
 * 读屏用户拿到的只有可访问名称，所以名称里必须能听到：指标是什么、数值与单位、
 * 说明（脚注）到底说了什么、以及点下去会发生什么（动作）。
 *
 * 历史缺陷：组件用 `aria-label={ariaLabel}` 直接把整张卡的名字覆盖成一句动作说明
 * （例如「查看节点管理（清空筛选）」），读屏用户听不到 0 / 2 / 100% 这些真实数值，
 * 也听不到脚注里的口径说明——可见信息与可访问名称彻底脱节。
 */
describe('MetricCard 可访问名称', () => {
  it('可点击卡片：名称含指标、数值/单位、脚注说明与动作语义', () => {
    render(
      <MetricCard
        label="节点总数"
        value="3"
        unit="个节点"
        footnote="可用 2 · 异常 1 · 跳过 0 · 未检测 0"
        onClick={() => {}}
        ariaLabel="查看节点管理（清空筛选）"
        data-testid="metric-nodes"
      />,
    )

    // 动作说明不能独自充当名称——这正是旧实现的问题
    expect(screen.queryByRole('button', { name: '查看节点管理（清空筛选）' })).toBeNull()

    const button = screen.getByRole('button', {
      name: /节点总数[\s\S]*3[\s\S]*个节点[\s\S]*可用 2 · 异常 1 · 跳过 0 · 未检测 0[\s\S]*查看节点管理（清空筛选）/,
    })
    expect(button).toBeTruthy()
    // 动作说明只是名称的一部分，排在说明之后
    expect(button.textContent).toContain('查看节点管理（清空筛选）')
  })

  it('空值：名称里是占位「—」，不把空值读成 0 或 undefined', () => {
    render(
      <MetricCard
        label="AI 全可用节点"
        value={null}
        unit="个"
        footnote="完成检查后统计"
        onClick={() => {}}
        ariaLabel="查看节点管理中的 AI 全可用筛选"
        data-testid="metric-ai-all"
      />,
    )

    const button = screen.getByRole('button', {
      name: /AI 全可用节点[\s\S]*—[\s\S]*完成检查后统计[\s\S]*查看节点管理中的 AI 全可用筛选/,
    })
    expect(button).toBeTruthy()
    // 空值时不把单位硬贴上去，也不出现 JS 的空值字面量
    expect(button.textContent).not.toContain('undefined')
    expect(button.textContent).not.toContain('null')
    expect(button.textContent).not.toContain('个')
  })

  it('真实 0：名称读得到 0，不被当成空值', () => {
    render(
      <MetricCard
        label="优质推荐节点"
        value={0}
        unit="个达标"
        footnote="无节点通过门槛"
        onClick={() => {}}
        ariaLabel="查看节点推荐"
        data-testid="metric-eligible"
      />,
    )

    expect(
      screen.getByRole('button', {
        name: /优质推荐节点[\s\S]*0[\s\S]*个达标[\s\S]*无节点通过门槛[\s\S]*查看节点推荐/,
      }),
    ).toBeTruthy()
  })

  it('无脚注：名称仍含指标、数值与动作，不留悬空的说明段', () => {
    render(
      <MetricCard
        label="平均 Google 延迟"
        value="128"
        unit="ms"
        onClick={() => {}}
        ariaLabel="查看趋势分析"
        data-testid="metric-latency"
      />,
    )

    const button = screen.getByRole('button', {
      name: /平均 Google 延迟[\s\S]*128[\s\S]*ms[\s\S]*查看趋势分析/,
    })
    expect(button).toBeTruthy()
    expect(button.textContent).not.toContain('undefined')
    expect(button.textContent?.trim()).not.toMatch(/[·，,]\s*$/)
  })

  it('不可点击卡片：不伪装成按钮，可见文本照常渲染', () => {
    render(
      <MetricCard
        label="运行耗时"
        value="12"
        unit="秒"
        footnote="最近一次检查"
        data-testid="metric-static"
      />,
    )

    expect(screen.queryByRole('button')).toBeNull()
    const card = screen.getByTestId('metric-static')
    expect(card.tagName).toBe('DIV')
    expect(card.textContent).toContain('运行耗时')
    expect(card.textContent).toContain('12')
    expect(card.textContent).toContain('最近一次检查')
  })

  it('未提供动作说明时不编造动作文本，名称只由可见内容组成', () => {
    const onClick = vi.fn()
    render(
      <MetricCard
        label="失败次数"
        value="2"
        unit="次"
        onClick={onClick}
        data-testid="metric-no-action"
      />,
    )

    const button = screen.getByRole('button')
    expect(button.textContent).toBe('失败次数2次')
    expect(screen.queryByRole('button', { name: /查看|打开|前往/ })).toBeNull()
  })
})
