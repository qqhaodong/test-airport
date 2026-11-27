import { describe, expect, it } from 'vitest'
import { render, screen } from '@testing-library/react'
import { AVAILABILITY_LEVEL_LABELS, BarChart, Heatmap, LineChart } from './charts'
import type { LatencySeries, SpeedBar } from '../lib/trends'

/**
 * 趋势图表测试：图表必须带 role=img + aria-label + figcaption 文本摘要
 * （无障碍替代），未测速/无记录不能画成 0 值或绿色。
 */

const SERIES: LatencySeries[] = [
  {
    nodeId: 'node-hk',
    nodeName: '香港-01',
    points: [
      { date: '2026-11-01', ms: 120 },
      { date: '2026-11-02', ms: 150 },
    ],
  },
  {
    nodeId: 'node-jp',
    nodeName: '日本-02',
    points: [{ date: '2026-11-02', ms: 200 }],
  },
]

describe('LineChart', () => {
  it('多线绘制并给出文本摘要与门槛参考线', () => {
    render(<LineChart series={SERIES} threshold={300} yUnit="ms" ariaLabel="Google 延迟趋势" />)

    const img = screen.getByRole('img', { name: /Google 延迟趋势。/ })
    expect(img.getAttribute('aria-label')).toContain('香港-01：2 个点，120–150ms')
    expect(img.getAttribute('aria-label')).toContain('日本-02：1 个点，200–200ms')
    // 门槛参考线必须以文字标注，而不是只有视觉虚线
    expect(screen.getByText(/门槛 300ms/)).toBeTruthy()
    expect(document.querySelector('.app-chart__summary')?.textContent).toContain('香港-01')
  })

  it('没有数据点时是诚实空态，不画坐标轴假曲线', () => {
    render(<LineChart series={[]} ariaLabel="Google 延迟趋势" />)
    expect(screen.getByRole('img', { name: /暂无数据/ })).toBeTruthy()
    expect(screen.getByText('暂无可绘制的数据点')).toBeTruthy()
    expect(document.querySelector('svg')).toBeNull()
  })
})

describe('BarChart', () => {
  const bars: SpeedBar[] = [
    { nodeId: 'node-hk', nodeName: '香港-01', avgMbps: 42.5, measured: true },
    { nodeId: 'node-jp', nodeName: '日本-02', measured: false },
  ]

  it('未测速节点单独标注，不画 0 值条', () => {
    render(<BarChart bars={bars} ariaLabel="下载速度对比" />)

    const img = screen.getByRole('img', { name: /下载速度对比。/ })
    expect(img.getAttribute('aria-label')).toContain('香港-01：42.5Mbps')
    expect(img.getAttribute('aria-label')).toContain('日本-02：未测速')
    expect(screen.getByText('未测速')).toBeTruthy()
    expect(screen.getByText(/1 个节点未测速，单独标注/)).toBeTruthy()
    // 未测速行不能出现宽度条
    const unmeasuredRow = screen.getByText('未测速').closest('li')
    expect(unmeasuredRow?.querySelector('.app-bar-chart__fill')).toBeNull()
  })

  it('空数据显示空态', () => {
    render(<BarChart bars={[]} ariaLabel="下载速度对比" />)
    expect(screen.getByText('暂无可绘制的数据')).toBeTruthy()
  })
})

describe('Heatmap', () => {
  it('四档图例齐备，无记录格子留白', () => {
    render(
      <Heatmap
        dates={['2026-11-01', '2026-11-02']}
        rows={[
          {
            nodeId: 'node-hk',
            nodeName: '香港-01',
            cells: ['ok', 'down'],
          },
          {
            nodeId: 'node-jp',
            nodeName: '日本-02',
            cells: [null, 'degraded'],
          },
        ]}
        ariaLabel="可用性热力图"
      />,
    )

    const img = screen.getByRole('img', { name: /可用性热力图。/ })
    expect(img.getAttribute('aria-label')).toContain('香港-01：正常 1')
    expect(img.getAttribute('aria-label')).toContain('不可用 1')
    expect(img.getAttribute('aria-label')).toContain('无记录 1')

    for (const label of Object.values(AVAILABILITY_LEVEL_LABELS)) {
      expect(screen.getAllByText(label).length).toBeGreaterThan(0)
    }
    expect(screen.getByText('无记录')).toBeTruthy()

    const blankCell = document.querySelector('.app-heatmap__cell[data-level="blank"]')
    expect(blankCell).toBeTruthy()
    // 无记录格子不带背景填充，避免画成误导性色块
    expect((blankCell as HTMLElement).style.background).toBe('')
  })

  it('空数据显示空态', () => {
    render(<Heatmap dates={[]} rows={[]} ariaLabel="可用性热力图" />)
    expect(screen.getByText('暂无可绘制的数据')).toBeTruthy()
  })
})

// ── Task 14R：图表图例与刻度收敛（视觉层，不改数据）──

describe('Task 14R 趋势图视觉层', () => {
  it('折线图图例把颜色映射到节点全名，日期刻度抽稀但数据点一个不少', () => {
    const many: LatencySeries[] = [
      {
        nodeId: 'node-hk',
        nodeName: '香港-01',
        points: Array.from({ length: 20 }, (_, index) => ({
          date: `2026-11-${String(index + 1).padStart(2, '0')}`,
          ms: 100 + index,
        })),
      },
    ]
    render(<LineChart series={many} ariaLabel="Google 延迟趋势" />)

    // 图例：颜色 ↔ 节点全名（末端短名之外的第二种可读锚点）
    const legend = document.querySelector('.app-chart-legend')
    expect(legend?.textContent).toContain('香港-01')
    expect(legend?.querySelectorAll('.app-chart-legend__swatch').length).toBe(1)

    // 20 天按步长收敛到 ≤7 个日期刻度，避免 15px 文字互相压字
    const dateTicks = [...document.querySelectorAll('.app-chart__tick')]
      .map((node) => node.textContent ?? '')
      .filter((text) => /^\d{2}-\d{2}$/.test(text))
    expect(dateTicks.length).toBeLessThanOrEqual(7)
    expect(dateTicks.length).toBeGreaterThan(1)

    // 刻度抽稀只影响标签，数据点仍然逐日绘制
    expect(document.querySelectorAll('circle').length).toBe(20)
    // Y 轴三道刻度来自真实数据上界，不参与判定
    const yTicks = [...document.querySelectorAll('.app-chart__tick')]
      .map((node) => node.textContent ?? '')
      .filter((text) => /^\d+$/.test(text))
    expect(yTicks.length).toBe(3)
  })

  it('热力图列头只放当日，区间行交代月份（完整日期仍在格子 title 上）', () => {
    render(
      <Heatmap
        dates={['2026-11-01', '2026-11-02']}
        rows={[{ nodeId: 'node-hk', nodeName: '香港-01', cells: ['ok', null] }]}
        ariaLabel="可用性热力图"
      />,
    )

    const heads = [...document.querySelectorAll('.app-heatmap__date')].map((node) => node.textContent)
    expect(heads).toEqual(['01', '02'])
    expect(document.querySelector('.app-heatmap__date')?.getAttribute('title')).toBe('2026-11-01')
    expect(document.querySelector('.app-heatmap__range')?.textContent).toContain('2026-11')
    expect(document.querySelector('.app-heatmap__range')?.textContent).toContain('2 天')
  })

  it('末值接近的多条线末端标注逐个下压，标注之间不叠字', () => {
    // 四条线末值只差几分：不处理就会把四个节点短名画在同一行上
    const converged: LatencySeries[] = [
      { nodeId: 'a', nodeName: '香港 IEPL 01', points: [{ date: '2026-11-10', ms: 96 }] },
      { nodeId: 'b', nodeName: '日本 东京 02', points: [{ date: '2026-11-10', ms: 91 }] },
      { nodeId: 'c', nodeName: '新加坡 03', points: [{ date: '2026-11-10', ms: 86 }] },
      { nodeId: 'd', nodeName: '美国 洛杉矶 04', points: [{ date: '2026-11-10', ms: 81 }] },
    ]
    render(<LineChart series={converged} threshold={70} ariaLabel="纯净分趋势" />)

    const ys = [...document.querySelectorAll('.app-chart__end-label')]
      .map((node) => Number(node.getAttribute('y')))
      .sort((a, b) => a - b)
    expect(ys.length).toBe(4)
    for (let i = 1; i < ys.length; i += 1) {
      // 15px 文字行高约 18px：相邻标注至少 20px 才算不叠字
      expect(ys[i]! - ys[i - 1]!).toBeGreaterThanOrEqual(20)
    }
  })

  it('视口宽度按容器实测（无 ResizeObserver 时回落到 560）', () => {
    render(<LineChart series={SERIES} ariaLabel="Google 延迟趋势" />)
    // jsdom 没有 ResizeObserver：保持设计期坐标口径，避免测试环境尺寸抖动
    expect(document.querySelector('.app-chart__svg')?.getAttribute('viewBox')).toBe('0 0 560 200')
  })
})
