import type { CheckStatus, RecommendationReport, RunJob, RunNodeResult } from '@ipcheck/contracts'

/**
 * 趋势聚合：从本地真实检查历史（RunJob[]）推导时间序列。
 *
 * 原则：
 *  - 只聚合真实跑过的结果，不补点、不插值、不造数；
 *  - 未测/unknown 的指标是**缺口**（undefined），不是 0；
 *  - 纯净分模型（0-100 评分）属于 M4 评分阶段，这里只保留纯净度**状态**历史，
 *    不在此处发明评分映射。
 */

export interface NodeTrendPoint {
  /** 本地日期（YYYY-MM-DD），按 run.createdAt 的本地时区日期。 */
  date: string
  runId: string
  /** 该节点本次的总体判定。 */
  status: CheckStatus
  /** Google generate_204 探针的延迟；未测为 undefined（不用 Gemini 延迟顶替）。 */
  googleLatencyMs?: number
  /** 出口 IP 探测延迟；未测为 undefined。 */
  exitLatencyMs?: number
  /** 下载速度；未测速为 undefined。 */
  speedMbps?: number
  /** 纯净度状态；未测为 undefined。仅状态，不折算分数。 */
  purityStatus?: CheckStatus
}

export interface NodeTrend {
  nodeId: string
  nodeName: string
  protocol: string
  /** 按时间升序；同一节点同一天多次检查会有多点。 */
  points: NodeTrendPoint[]
}

export function dateKey(iso: string): string {
  const value = new Date(iso)
  if (Number.isNaN(value.getTime())) return '未知日期'
  const year = value.getFullYear()
  const month = String(value.getMonth() + 1).padStart(2, '0')
  const day = String(value.getDate()).padStart(2, '0')
  return `${year}-${month}-${day}`
}

function latencyOf(evidence: { latencyMs?: number } | undefined): number | undefined {
  if (!evidence || typeof evidence.latencyMs !== 'number' || evidence.latencyMs < 0) {
    return undefined
  }
  return evidence.latencyMs
}

function pointOf(run: RunJob, result: RunNodeResult): NodeTrendPoint {
  return {
    date: dateKey(run.createdAt),
    runId: run.id,
    status: result.status,
    // Google 延迟只取 204 探针：Gemini 的延迟是另一项指标，缺 Google 证据时留空。
    googleLatencyMs: latencyOf(result.google),
    exitLatencyMs: latencyOf(result.exitIp),
    speedMbps:
      typeof result.speed?.mbps === 'number' && result.speed.mbps >= 0
        ? result.speed.mbps
        : undefined,
    purityStatus: result.purity?.status,
  }
}

/** 把检查历史按节点聚合为时间序列（时间升序）。 */
export function deriveTrends(runs: RunJob[]): NodeTrend[] {
  const ordered = [...runs].sort((a, b) => a.createdAt.localeCompare(b.createdAt))
  const byNode = new Map<string, NodeTrend>()
  for (const run of ordered) {
    for (const result of run.results ?? []) {
      let trend = byNode.get(result.nodeId)
      if (!trend) {
        trend = {
          nodeId: result.nodeId,
          nodeName: result.nodeName,
          protocol: result.protocol,
          points: [],
        }
        byNode.set(result.nodeId, trend)
      }
      trend.points.push(pointOf(run, result))
    }
  }
  return [...byNode.values()]
}

export interface LatencySeries {
  nodeId: string
  nodeName: string
  /** 有数据的日期点；缺失的日期不补点。 */
  points: Array<{ date: string; ms: number }>
}

/**
 * 从推荐报告提取各节点的实测纯净分（0-100）。
 *
 * 引擎语义（purity.Result）：Measured=false 时 Score=0 只是占位，必须排除；
 * Limited=true 时分数是「上限」（未测维度只扣分不加分），分数本身仍然真实。
 * 没有报告（hasRun:false / 未传）返回空 Map。
 */
export function purityScoresOfReport(
  report: RecommendationReport | undefined,
): Map<string, number> {
  const scores = new Map<string, number>()
  if (!report) return scores
  for (const candidate of [...report.candidates, ...report.nonCandidates]) {
    if (candidate.purity?.measured && typeof candidate.purity.score === 'number') {
      scores.set(candidate.nodeId, candidate.purity.score)
    }
  }
  return scores
}

/**
 * 纯净分序列：把每次检查（runId）评分报告里的纯净分接到该节点的趋势点上。
 * scoresByRun = runId → (nodeId → score)。缺报告或缺分的点跳过，不补点、不折算。
 */
export function puritySeries(
  trends: NodeTrend[],
  scoresByRun: Map<string, Map<string, number>>,
): LatencySeries[] {
  return trends.map((trend) => {
    const points: Array<{ date: string; ms: number }> = []
    for (const point of trend.points) {
      const score = scoresByRun.get(point.runId)?.get(trend.nodeId)
      if (score === undefined) continue
      points.push({ date: point.date, ms: score })
    }
    return { nodeId: trend.nodeId, nodeName: trend.nodeName, points }
  })
}

/** 延迟折线序列：只取有延迟数据的点，同一日期多次取平均。 */
export function latencySeries(
  trends: NodeTrend[],
  field: 'googleLatencyMs' | 'exitLatencyMs',
): LatencySeries[] {
  return trends.map((trend) => {
    const byDate = new Map<string, number[]>()
    for (const point of trend.points) {
      const ms = point[field]
      if (ms === undefined) continue
      const bucket = byDate.get(point.date) ?? []
      bucket.push(ms)
      byDate.set(point.date, bucket)
    }
    const points = [...byDate.entries()]
      .map(([date, values]) => ({
        date,
        ms: Math.round(values.reduce((sum, value) => sum + value, 0) / values.length),
      }))
      .sort((a, b) => a.date.localeCompare(b.date))
    return { nodeId: trend.nodeId, nodeName: trend.nodeName, points }
  })
}

export interface SpeedBar {
  nodeId: string
  nodeName: string
  /** 有测速记录时为平均值；未测速为 undefined（图上单独标注「未测速」）。 */
  avgMbps?: number
  measured: boolean
}

export function speedBars(trends: NodeTrend[]): SpeedBar[] {
  return trends.map((trend) => {
    const values = trend.points
      .map((point) => point.speedMbps)
      .filter((value): value is number => value !== undefined)
    if (values.length === 0) {
      return { nodeId: trend.nodeId, nodeName: trend.nodeName, measured: false }
    }
    return {
      nodeId: trend.nodeId,
      nodeName: trend.nodeName,
      avgMbps: values.reduce((sum, value) => sum + value, 0) / values.length,
      measured: true,
    }
  })
}

export type AvailabilityLevel = 'ok' | 'degraded' | 'down' | 'unknown'

/**
 * 可用性档位（热力图四档图例）：
 *  ok=总体判定正常；degraded=restricted；down=blocked；unknown=无法判定/未测。
 */
export function availabilityLevel(status: CheckStatus): AvailabilityLevel {
  switch (status) {
    case 'ok':
      return 'ok'
    case 'restricted':
      return 'degraded'
    case 'blocked':
      return 'down'
    default:
      return 'unknown'
  }
}

export interface HeatmapRow {
  nodeId: string
  nodeName: string
  /** 与 dates 对齐；某天没有任何记录时为 null（留白，不画误导性色块）。 */
  cells: Array<AvailabilityLevel | null>
}

export interface AvailabilityMatrix {
  dates: string[]
  rows: HeatmapRow[]
}

/** 可用性热力图矩阵：节点 × 日期；无记录的格子保持 null。 */
export function availabilityMatrix(trends: NodeTrend[]): AvailabilityMatrix {
  const dates = [
    ...new Set(trends.flatMap((trend) => trend.points.map((point) => point.date))),
  ].sort()
  const rows: HeatmapRow[] = trends.map((trend) => {
    const byDate = new Map<string, AvailabilityLevel>()
    for (const point of trend.points) {
      // 同一天多次检查取最差档位：比"取最后一次"更保守，不会把故障涂绿。
      const level = availabilityLevel(point.status)
      const previous = byDate.get(point.date)
      byDate.set(point.date, worstLevel(previous, level))
    }
    return {
      nodeId: trend.nodeId,
      nodeName: trend.nodeName,
      cells: dates.map((date) => byDate.get(date) ?? null),
    }
  })
  return { dates, rows }
}

const LEVEL_RANK: Record<AvailabilityLevel, number> = {
  ok: 0,
  unknown: 1,
  degraded: 2,
  down: 3,
}

function worstLevel(a: AvailabilityLevel | undefined, b: AvailabilityLevel): AvailabilityLevel {
  if (!a) return b
  return LEVEL_RANK[a] >= LEVEL_RANK[b] ? a : b
}
