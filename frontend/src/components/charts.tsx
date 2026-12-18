import { useEffect, useRef, useState } from 'react'
import type { AvailabilityLevel, LatencySeries, SpeedBar } from '../lib/trends'

/**
 * 趋势图表（Stitch 5.1.4）：折线、横向条形、可用性热力图。
 *
 * 约束：
 *  - 只画真实数据；缺数据是留白/空态，不补点不画占位曲线；
 *  - 每张图 role="img" + aria-label，并提供等价的文本摘要（无障碍）；
 *  - 颜色走主题 token（var(--color-*)/var(--status-*)），明暗自动跟随。
 */

const SERIES_COLORS = [
  'var(--color-accent)',
  'var(--color-success)',
  'var(--color-warning)',
  'var(--color-danger)',
  'var(--status-tls-ink)',
  'var(--status-dns-ink)',
]

const LEVEL_FILL: Record<AvailabilityLevel, string> = {
  ok: 'var(--color-success)',
  degraded: 'var(--color-warning)',
  down: 'var(--color-danger)',
  unknown: 'var(--color-border-strong)',
}

export const AVAILABILITY_LEVEL_LABELS: Record<AvailabilityLevel, string> = {
  ok: '正常',
  degraded: '受限',
  down: '不可用',
  unknown: '无法判定',
}

function shortName(name: string): string {
  return name.length > 8 ? `${name.slice(0, 7)}…` : name
}

export interface LineChartProps {
  series: LatencySeries[]
  /** 参考线（例如门槛）；不传则不画。 */
  threshold?: number
  yUnit?: string
  ariaLabel: string
  height?: number
}

/** 多线折线图：X=日期，Y=毫秒；末端标注节点短名，图例标注全名。 */
export function LineChart({ series, threshold, yUnit = 'ms', ariaLabel, height = 200 }: LineChartProps) {
  /**
   * 视口宽度按容器实测像素取值（1 用户单位 = 1 CSS px）：固定 560 视口再缩放到
   * 卡片宽度会把图内 15px 文字压到 ~10px，低于本批 11pt 文本基线，末端标注也会挤字。
   * 无 ResizeObserver（测试环境）时回落到 560，渲染结果与坐标口径不变。
   */
  const hostRef = useRef<HTMLElement>(null)
  const [width, setWidth] = useState(560)
  useEffect(() => {
    const host = hostRef.current
    if (!host || typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver((entries) => {
      const measured = entries[0]?.contentRect.width ?? 0
      if (measured > 0) setWidth(Math.max(320, Math.round(measured)))
    })
    observer.observe(host)
    return () => observer.disconnect()
  }, [])
  // 15px 图表文字需要更宽的左右留白：左侧放 Y 轴刻度，右侧放门槛标注与末端短名。
  const padding = { top: 16, right: 120, bottom: 36, left: 58 }
  const allPoints = series.flatMap((item) => item.points)
  const summaryParts = series.map((item) => {
    const values = item.points.map((point) => point.ms)
    if (values.length === 0) return `${item.nodeName}：无数据`
    const min = Math.min(...values)
    const max = Math.max(...values)
    return `${item.nodeName}：${values.length} 个点，${min}–${max}${yUnit}`
  })
  const aria = `${ariaLabel}。${summaryParts.join('；')}`

  if (allPoints.length === 0) {
    return (
      <div className="app-chart-empty" role="img" aria-label={`${ariaLabel}：暂无数据`}>
        暂无可绘制的数据点
      </div>
    )
  }

  const dates = [...new Set(allPoints.map((point) => point.date))].sort()
  const dataMax = Math.max(threshold ?? 0, ...allPoints.map((point) => point.ms))
  const maxValue = dataMax * 1.1
  const minValue = 0
  const innerWidth = width - padding.left - padding.right
  const innerHeight = height - padding.top - padding.bottom
  /**
   * Y 轴三道刻度（0 / 中 / 顶）：只做读图参照，数值来自真实数据上界，
   * 不参与任何判定或排序。
   */
  const yTicks = [0, dataMax / 2, dataMax]
  /**
   * X 轴日期标签收敛到 ≤7 个：15px 文字逐日平铺会互相压字，因此按步长抽稀显示
   * （数据点一个不少，末端标注与摘要仍逐节点可追溯）。
   */
  const tickStep = Math.max(1, Math.ceil(dates.length / 7))
  const xOf = (date: string) =>
    padding.left + (dates.length === 1 ? innerWidth / 2 : (dates.indexOf(date) / (dates.length - 1)) * innerWidth)
  const yOf = (ms: number) =>
    padding.top + innerHeight - ((ms - minValue) / Math.max(maxValue - minValue, 1)) * innerHeight
  /**
   * 末端标注防叠字：多条线的末值接近时（例如纯净分 96/91/86/81），直接按 yOf 落点
   * 会把节点短名叠在一起。这里按落点自上而下逐条下压，保证相邻标注至少 20px
   * （15px 文字行高约 18px），并夹在绘图区内。只改标注排版，不动任何数据点与折线。
   */
  const END_LABEL_GAP = 20
  const labelTop = padding.top + 8
  const labelBottom = padding.top + innerHeight
  const endLabelY = new Map<string, number>()
  const endCandidates = series
    .filter((item) => item.points.length > 0)
    .map((item) => {
      const last = item.points[item.points.length - 1]!
      return { nodeId: item.nodeId, y: yOf(last.ms) + 4 }
    })
    .sort((a, b) => a.y - b.y)
  let cursor = labelTop
  for (const candidate of endCandidates) {
    const y = Math.max(candidate.y, cursor)
    endLabelY.set(candidate.nodeId, y)
    cursor = y + END_LABEL_GAP
  }
  // 底部溢出时整组上移，避免最后一个标注压到 X 轴日期上。
  const overflow = cursor - END_LABEL_GAP - labelBottom
  if (overflow > 0) {
    for (const [nodeId, y] of endLabelY) endLabelY.set(nodeId, y - overflow)
  }

  return (
    <figure className="app-chart" ref={hostRef}>
      <svg
        viewBox={`0 0 ${width} ${height}`}
        width="100%"
        height={height}
        role="img"
        aria-label={aria}
        className="app-chart__svg"
      >
        {/* Y 轴刻度 + 水平网格线：只画 0 / 中 / 顶三道，避免网格比折线抢眼。 */}
        {yTicks.map((value) => (
          <g key={`y-${value}`}>
            <line
              x1={padding.left}
              x2={width - padding.right}
              y1={yOf(value)}
              y2={yOf(value)}
              stroke="var(--color-border-hairline)"
            />
            <text
              x={padding.left - 8}
              y={yOf(value) + 5}
              fill="var(--color-text-caption)"
              fontSize="13"
              textAnchor="end"
              className="app-chart__tick"
            >
              {Math.round(value)}
            </text>
          </g>
        ))}
        {threshold !== undefined && (
          <g>
            <line
              x1={padding.left}
              x2={width - padding.right}
              y1={yOf(threshold)}
              y2={yOf(threshold)}
              stroke="var(--color-border-strong)"
              strokeDasharray="6 4"
            />
            <text
              x={width - padding.right + 6}
              y={yOf(threshold) + 5}
              fill="var(--color-text-caption)"
              fontSize="13"
              className="app-chart__tick"
            >
              门槛 {threshold}
              {yUnit}
            </text>
          </g>
        )}
        {dates.map((date, index) =>
          index % tickStep === 0 ? (
            <text
              key={date}
              x={xOf(date)}
              y={height - 12}
              fill="var(--color-text-caption)"
              fontSize="13"
              textAnchor="middle"
              className="app-chart__tick"
            >
              {date.slice(5)}
            </text>
          ) : null,
        )}
        {series.map((item, index) => {
          const color = SERIES_COLORS[index % SERIES_COLORS.length]
          const points = item.points
          if (points.length === 0) return null
          const path = points
            .map((point, pointIndex) => `${pointIndex === 0 ? 'M' : 'L'}${xOf(point.date)},${yOf(point.ms)}`)
            .join(' ')
          // points.length > 0 已在上面保证，末点一定存在。
          const last = points[points.length - 1]!
          return (
            <g key={item.nodeId}>
              <path d={path} fill="none" stroke={color} strokeWidth="2" />
              {points.map((point) => (
                <circle key={`${item.nodeId}-${point.date}`} cx={xOf(point.date)} cy={yOf(point.ms)} r="3" fill={color} />
              ))}
              <text
                x={xOf(last.date) + 8}
                y={endLabelY.get(item.nodeId) ?? yOf(last.ms) + 4}
                fill={color}
                fontSize="13"
                className="app-chart__end-label"
              >
                {shortName(item.nodeName)}
              </text>
            </g>
          )
        })}
      </svg>
      {/* 图例：颜色 ↔ 节点全名。末端短名只是就近标注，图例负责把颜色讲清楚。 */}
      <ul className="app-chart-legend" aria-label={`${ariaLabel} 图例`}>
        {series.map((item, index) => (
          <li key={item.nodeId}>
            <span
              className="app-chart-legend__swatch"
              style={{ background: SERIES_COLORS[index % SERIES_COLORS.length] }}
              aria-hidden="true"
            />
            <span>{item.nodeName}</span>
          </li>
        ))}
      </ul>
      <figcaption className="app-chart__summary sr-only">{aria}</figcaption>
    </figure>
  )
}

export interface BarChartProps {
  bars: SpeedBar[]
  ariaLabel: string
  unit?: string
}

/** 横向条形图：未测速的节点单独标注，不画 0 值条。 */
export function BarChart({ bars, ariaLabel, unit = 'Mbps' }: BarChartProps) {
  const measured = bars.filter((bar) => bar.measured && bar.avgMbps !== undefined)
  const unmeasured = bars.filter((bar) => !bar.measured || bar.avgMbps === undefined)
  const max = Math.max(1, ...measured.map((bar) => bar.avgMbps ?? 0))
  const summary = bars
    .map((bar) =>
      bar.measured && bar.avgMbps !== undefined
        ? `${bar.nodeName}：${bar.avgMbps.toFixed(1)}${unit}`
        : `${bar.nodeName}：未测速`,
    )
    .join('；')
  const aria = `${ariaLabel}。${summary || '暂无数据'}`

  if (bars.length === 0) {
    return (
      <div className="app-chart-empty" role="img" aria-label={`${ariaLabel}：暂无数据`}>
        暂无可绘制的数据
      </div>
    )
  }

  return (
    <figure className="app-chart">
      <ul className="app-bar-chart" role="img" aria-label={aria}>
        {bars.map((bar) => (
          <li key={bar.nodeId} className="app-bar-chart__row">
            <span className="app-bar-chart__label">{shortName(bar.nodeName)}</span>
            {bar.measured && bar.avgMbps !== undefined ? (
              <>
                <span className="app-bar-chart__track">
                  <span
                    className="app-bar-chart__fill"
                    style={{ width: `${Math.max(2, ((bar.avgMbps ?? 0) / max) * 100)}%` }}
                  />
                </span>
                <span className="app-bar-chart__value">{(bar.avgMbps ?? 0).toFixed(1)} {unit}</span>
              </>
            ) : (
              <span className="app-bar-chart__unmeasured">未测速</span>
            )}
          </li>
        ))}
      </ul>
      <figcaption className="app-chart__summary sr-only">
        {aria}
        {unmeasured.length > 0 ? `（${unmeasured.length} 个节点未测速，单独标注）` : ''}
      </figcaption>
    </figure>
  )
}

export interface HeatmapProps {
  dates: string[]
  rows: Array<{ nodeId: string; nodeName: string; cells: Array<AvailabilityLevel | null> }>
  ariaLabel: string
}

/** 可用性热力图：节点 × 日期，四档图例；无记录格子留白。 */
export function Heatmap({ dates, rows, ariaLabel }: HeatmapProps) {
  const summary = rows
    .map((row) => {
      const counts: Record<AvailabilityLevel, number> = { ok: 0, degraded: 0, down: 0, unknown: 0 }
      let blank = 0
      for (const cell of row.cells) {
        if (cell === null) blank += 1
        else counts[cell] += 1
      }
      return `${row.nodeName}：正常 ${counts.ok}，受限 ${counts.degraded}，不可用 ${counts.down}，无法判定 ${counts.unknown}，无记录 ${blank}`
    })
    .join('；')
  const aria = `${ariaLabel}。${summary || '暂无数据'}`

  if (rows.length === 0 || dates.length === 0) {
    return (
      <div className="app-chart-empty" role="img" aria-label={`${ariaLabel}：暂无数据`}>
        暂无可绘制的数据
      </div>
    )
  }

  return (
    <figure className="app-chart">
      <div className="app-heatmap" role="img" aria-label={aria}>
        {/* 列头只放「日」：15px 文字在 24px 列宽里放不下 MM-DD，完整日期保留在
            每个格子的 title 上；跨月靠这行区间说明交代月份。 */}
        <p className="app-heatmap__range">
          {dates[0]?.slice(0, 7)} 起 · 共 {dates.length} 天（列头为当日）
        </p>
        <div className="app-heatmap__head">
          <span className="app-heatmap__corner" />
          {dates.map((date) => (
            <span key={date} className="app-heatmap__date" title={date}>
              {date.length >= 10 ? date.slice(8, 10) : date}
            </span>
          ))}
        </div>
        {rows.map((row) => (
          <div key={row.nodeId} className="app-heatmap__row">
            <span className="app-heatmap__label">{shortName(row.nodeName)}</span>
            {row.cells.map((cell, index) => (
              <span
                key={`${row.nodeId}-${dates[index]}`}
                className="app-heatmap__cell"
                data-level={cell ?? 'blank'}
                style={cell ? { background: LEVEL_FILL[cell] } : undefined}
                title={
                  cell
                    ? `${row.nodeName} ${dates[index]}：${AVAILABILITY_LEVEL_LABELS[cell]}`
                    : `${row.nodeName} ${dates[index]}：无记录`
                }
              />
            ))}
          </div>
        ))}
        <ul className="app-heatmap__legend">
          {(Object.keys(AVAILABILITY_LEVEL_LABELS) as AvailabilityLevel[]).map((level) => (
            <li key={level}>
              <span className="app-heatmap__cell" data-level={level} style={{ background: LEVEL_FILL[level] }} />
              {AVAILABILITY_LEVEL_LABELS[level]}
            </li>
          ))}
          <li>
            <span className="app-heatmap__cell" data-level="blank" />
            无记录
          </li>
        </ul>
      </div>
      <figcaption className="app-chart__summary sr-only">{aria}</figcaption>
    </figure>
  )
}
