import { useMemo, useState } from 'react'
import { Card, StatusBadge, cx } from '@ipcheck/ui'
import type { CheckStatus as BadgeStatus } from '@ipcheck/ui'
import type {
  CheckEvidence,
  CheckStatus,
  PurityScore,
  RunJob,
  RunNodeResult,
} from '@ipcheck/contracts'
import { formatDateTime, formatNumber } from '../lib/format'
import { regionFlag } from '../lib/node-result'

/**
 * 单次检查报告（Stitch 5.1.3 屏 24/25；Word 表15-17）。
 *
 * 报告只陈述证据：每个判定旁都有可复核的原始依据；`unknown` 显示为
 * 「无法判定」，绝不借用「正常」的绿色。表15 六项 KPI 与表16 七个内容块
 * 全部由本次任务的真实结果计算；任务没带的数据（纯净分、地区归属）如实
 * 显示「—」或注明，不用占位值冒充。
 */

const STATUS_BADGE: Record<CheckStatus, { badge: BadgeStatus; label: string }> = {
  ok: { badge: 'ok', label: '正常' },
  restricted: { badge: 'region_blocked', label: '受限' },
  blocked: { badge: 'risk_blocked', label: '拦截' },
  unknown: { badge: 'skipped', label: '无法判定' },
}

function statusLabel(status: CheckStatus): { badge: BadgeStatus; label: string } {
  return STATUS_BADGE[status] ?? { badge: 'skipped', label: status }
}

/** 运行模式的中文名（Word 表14）。 */
const RUN_MODE_TEXT: Record<string, string> = {
  incremental: '增量',
  'full-refresh': '全量刷新',
  'offline-recalc': '离线重算',
}

function evidenceSummary(evidence: CheckEvidence | undefined): string {
  if (!evidence) return '未测'
  const parts: string[] = []
  if (evidence.httpStatus) parts.push(`HTTP ${evidence.httpStatus}`)
  parts.push(`${formatNumber(evidence.latencyMs)}ms`)
  if (typeof evidence.mbps === 'number') parts.push(`${evidence.mbps.toFixed(1)} Mbps`)
  if (evidence.detail) parts.push(evidence.detail)
  return parts.join(' · ')
}

function ServiceList({ title, items }: { title: string; items: Record<string, CheckEvidence> }) {
  const entries = Object.entries(items)
  return (
    <section className="app-report-section">
      <h4>{title}</h4>
      <ul className="app-report-service-list">
        {entries.map(([name, evidence]) => {
          const label = statusLabel(evidence.status)
          return (
            <li key={name}>
              <StatusBadge status={label.badge} label={`${name} · ${label.label}`} />
              <span>{evidenceSummary(evidence)}</span>
            </li>
          )
        })}
      </ul>
    </section>
  )
}

export interface RunReportProps {
  job: RunJob
  /** 点击节点行展开/收起明细；不传则默认展开首行。 */
  defaultExpandedId?: string | null
  /** 推荐报告按 runId 取得的纯净分（表15/表16 纯净度口径）；缺省如实显示「—」。 */
  purityByNode?: Record<string, PurityScore>
  /** 节点地区归属（来自节点目录，结果本身不含地区）；缺省地区块显示「—」。 */
  nodeRegions?: Record<string, string>
  /** 更早一次同范围检查（表16「对比上次」）；缺省显示「没有可对比的历史记录」。 */
  previousRun?: RunJob
  /** 前次运行的纯净分（单独按其 runId 取得；对比只对两次都检查的维度计算）。 */
  previousPurityByNode?: Record<string, PurityScore>
}

/** 结论三态（表17）：通过 / 未通过 / 已跳过。 */
type Verdict = '通过' | '未通过' | '已跳过'

function verdictOf(result: RunNodeResult): Verdict {
  if (result.error) return '已跳过'
  return result.status === 'ok' ? '通过' : '未通过'
}

/** 失败/跳过原因（表17「原因」列）：跳过原因为节点级 error，失败取第一条未通过证据。 */
function reasonOf(result: RunNodeResult): string {
  if (result.error) return result.error
  const failing: string[] = []
  const collect = (name: string, evidence: CheckEvidence | undefined) => {
    if (evidence && evidence.status !== 'ok') {
      failing.push(`${name}${evidence.detail ? `：${evidence.detail}` : '未通过'}`)
    }
  }
  collect('出口', result.exitIp)
  collect('Google', result.google)
  for (const [name, evidence] of Object.entries(result.ai ?? {})) collect(name, evidence)
  for (const [name, evidence] of Object.entries(result.streaming ?? {})) collect(name, evidence)
  collect('纯净度', result.purity)
  return failing.length > 0 ? failing.join('；') : '—'
}

function mean(values: number[]): number | null {
  if (values.length === 0) return null
  return values.reduce((sum, value) => sum + value, 0) / values.length
}

function p95(values: number[]): number | null {
  if (values.length === 0) return null
  const sorted = [...values].sort((a, b) => a - b)
  const index = Math.max(0, Math.ceil(sorted.length * 0.95) - 1)
  return sorted[index] ?? null
}

interface KpiCardProps {
  label: string
  value: string
  tone?: 'ok' | 'warn' | 'bad' | 'muted'
  footnote: string
  testId: string
}

function KpiCard({ label, value, tone = 'muted', footnote, testId }: KpiCardProps) {
  return (
    <div className={cx('app-kpi', `is-${tone}`)} data-testid={testId}>
      <span className="app-kpi__label">{label}</span>
      <span className="app-kpi__value">{value}</span>
      <span className="app-kpi__footnote">{footnote}</span>
    </div>
  )
}

/** 表15 六项 KPI：全部由本次结果实时计算；分母口径按 Word（已跳过不计）。 */
function KpiGrid({
  job,
  results,
  purityByNode,
}: {
  job: RunJob
  results: RunNodeResult[]
  purityByNode: Record<string, PurityScore>
}) {
  const checkable = results.filter((result) => !result.error)
  const passed = checkable.filter((result) => result.status === 'ok')
  const skipped = results.filter((result) => result.error)

  const reach = checkable.length > 0 ? passed.length / checkable.length : null
  const reachTone = reach === null ? 'muted' : reach >= 0.8 ? 'ok' : reach >= 0.5 ? 'warn' : 'bad'
  // 中止口径：canceled 是用户主动取消，interrupted 是应用退出后对账出来的。
  // 两者都必须说清「计划多少、实际完成多少」，不能让读数看起来像跑完了。
  const reachFootnote =
    job.status === 'canceled'
      ? `计划 ${formatNumber(job.total)} · 实际完成 ${formatNumber(checkable.length)}（已中止）`
      : job.status === 'interrupted'
        ? `计划 ${formatNumber(job.total)} · 实际完成 ${formatNumber(checkable.length)}（已中断，保留已完成部分）`
        : `分母 ${formatNumber(checkable.length)} 个可检查节点`

  const googleLatencies = passed
    .map((result) => result.google)
    .filter((evidence): evidence is CheckEvidence => evidence?.status === 'ok')
    .map((evidence) => evidence.latencyMs)
  const avgLatency = mean(googleLatencies)
  const latencyTone =
    avgLatency === null ? 'muted' : avgLatency < 150 ? 'ok' : avgLatency < 300 ? 'warn' : 'bad'

  const purities = passed
    .map((result) => purityByNode[result.nodeId])
    .filter((purity): purity is PurityScore => purity?.measured === true)
  const avgPurity = mean(purities.map((purity) => purity.score))
  const cleanRate =
    purities.length > 0
      ? purities.filter((purity) => purity.score >= 70).length / purities.length
      : null

  const speeds = passed
    .map((result) => result.speed)
    .filter((evidence): evidence is CheckEvidence => typeof evidence?.mbps === 'number')
    .map((evidence) => evidence.mbps as number)
  const avgSpeed = mean(speeds)
  const speedRate = speeds.length > 0 ? speeds.filter((mbps) => mbps >= 10).length / speeds.length : null

  const aiAllOk = passed.filter((result) =>
    ['chatgpt', 'claude', 'gemini'].every((key) => result.ai?.[key]?.status === 'ok'),
  ).length

  return (
    <div className="app-kpi-grid" role="group" aria-label="检查指标">
      <KpiCard
        testId="kpi-reach"
        label="可达率"
        value={reach === null ? '—' : `${Math.round(reach * 100)}%`}
        tone={reachTone}
        footnote={reachFootnote}
      />
      <KpiCard
        testId="kpi-failed"
        label="未通过"
        value={`${formatNumber(checkable.length - passed.length)}`}
        footnote={skipped.length > 0 ? `另有 ${formatNumber(skipped.length)} 个已跳过` : '无已跳过节点'}
      />
      <KpiCard
        testId="kpi-ai-all"
        label="AI 三项全可用"
        value={formatNumber(aiAllOk)}
        footnote={`通过 ${formatNumber(passed.length)} 个中`}
      />
      <KpiCard
        testId="kpi-latency"
        label="平均 Google 延迟"
        value={avgLatency === null ? '—' : `${formatNumber(Math.round(avgLatency))} ms`}
        tone={latencyTone}
        footnote={
          p95(googleLatencies) === null
            ? '本次没有可用延迟样本'
            : `P95 ${formatNumber(Math.round(p95(googleLatencies) as number))} ms`
        }
      />
      <KpiCard
        testId="kpi-purity"
        label="平均纯净分"
        value={avgPurity === null ? '—' : `${formatNumber(Math.round(avgPurity))}`}
        footnote={
          cleanRate === null
            ? purities.length === 0 && passed.length > 0
              ? '本任务未含纯净分（仅最新任务可在推荐报告取得）'
              : '—'
            : `干净率 ${Math.round(cleanRate * 100)}% · 未采到 ${formatNumber(passed.length - purities.length)} 个不计入`
        }
      />
      <KpiCard
        testId="kpi-speed"
        label="平均下行速度"
        value={avgSpeed === null ? '—' : `${avgSpeed.toFixed(1)} Mbps`}
        footnote={
          speedRate === null
            ? job.speedTest
              ? '本次没有测速样本'
              : '本次未测速'
            : `达标率 ${Math.round(speedRate * 100)}%（≥10 Mbps）`
        }
      />
    </div>
  )
}

/** 表16 服务可用性：四项服务的通过率（分母=可检查节点，已跳过不计）。 */
function ServiceAvailability({ results }: { results: RunNodeResult[] }) {
  const checkable = results.filter((result) => !result.error)
  const services: Array<{ key: string; label: string; pick: (result: RunNodeResult) => CheckEvidence | undefined }> = [
    { key: 'google', label: 'Google', pick: (result) => result.google },
    { key: 'chatgpt', label: 'ChatGPT', pick: (result) => result.ai?.chatgpt },
    { key: 'claude', label: 'Claude', pick: (result) => result.ai?.claude },
    { key: 'gemini', label: 'Gemini', pick: (result) => result.ai?.gemini },
  ]
  return (
    <section className="app-report-section" aria-label="服务可用性">
      <h4>服务可用性</h4>
      {services.map((service) => {
        const evidences = checkable.map((result) => service.pick(result))
        const measured = evidences.filter((evidence): evidence is CheckEvidence => Boolean(evidence))
        const ok = measured.filter((evidence) => evidence.status === 'ok').length
        const restricted = measured.filter((evidence) => evidence.status === 'restricted').length
        const timeout = measured.length - ok - restricted
        const pct = measured.length > 0 ? Math.round((ok / measured.length) * 100) : null
        return (
          <div key={service.key} className="app-avail-row" data-testid={`avail-${service.key}`}>
            <span className="app-avail-row__name">{service.label}</span>
            <span className="app-avail-row__bar" aria-hidden="true">
              <span style={{ width: `${pct ?? 0}%` }} />
            </span>
            <span className="app-avail-row__pct">{pct === null ? '—' : `${pct}%`}</span>
            <span className="app-kpi__footnote">
              {formatNumber(ok)} 可用 · {formatNumber(restricted)} 受限 · {formatNumber(timeout)} 超时
            </span>
          </div>
        )
      })}
    </section>
  )
}

/** 表16 流媒体解锁（分母=通过节点数；未勾流媒体时如实说明）。 */
function StreamingUnlock({ job, results }: { job: RunJob; results: RunNodeResult[] }) {
  if (!(job.checkItems ?? []).includes('streaming')) {
    return (
      <section className="app-report-section" aria-label="流媒体解锁">
        <h4>流媒体解锁</h4>
        <p className="app-dev-note">本次检查未勾选流媒体，可在节点详情或下次检查中补充。</p>
      </section>
    )
  }
  const passed = results.filter((result) => !result.error && result.status === 'ok')
  const services: Array<{ key: string; label: string }> = [
    { key: 'netflix', label: 'Netflix' },
    { key: 'disney', label: 'Disney+' },
    { key: 'youtube', label: 'YouTube Premium' },
  ]
  return (
    <section className="app-report-section" aria-label="流媒体解锁">
      <h4>流媒体解锁</h4>
      {services.map((service) => {
        const evidences = passed.map((result) => result.streaming?.[service.key])
        const measured = evidences.filter((evidence): evidence is CheckEvidence => Boolean(evidence))
        const ok = measured.filter((evidence) => evidence.status === 'ok').length
        const restricted = measured.filter((evidence) => evidence.status === 'restricted').length
        const pct = measured.length > 0 ? Math.round((ok / measured.length) * 100) : null
        const footnote =
          service.key === 'netflix'
            ? `${formatNumber(ok)} 个地区级全开放 · ${formatNumber(restricted)} 仅自制`
            : `${formatNumber(ok)} 支持 · ${formatNumber(measured.length - ok - restricted)} 不支持`
        return (
          <div key={service.key} className="app-avail-row" data-testid={`stream-${service.key}`}>
            <span className="app-avail-row__name">{service.label}</span>
            <span className="app-avail-row__bar" aria-hidden="true">
              <span style={{ width: `${pct ?? 0}%` }} />
            </span>
            <span className="app-avail-row__pct">{pct === null ? '—' : `${pct}%`}</span>
            <span className="app-kpi__footnote">{footnote}</span>
          </div>
        )
      })}
    </section>
  )
}

/** 表16 延迟分布：<80 优 / 80–150 良 / 150–250 一般 / 250–400 差 / ≥400 很差 / 超时。 */
function LatencyDistribution({ results }: { results: RunNodeResult[] }) {
  const checkable = results.filter((result) => !result.error)
  const timeoutBucket = { label: '超时', min: null, max: null, count: 0 }
  const buckets = [
    { label: '<80 优', min: 0, max: 80, count: 0 },
    { label: '80–150 良', min: 80, max: 150, count: 0 },
    { label: '150–250 一般', min: 150, max: 250, count: 0 },
    { label: '250–400 差', min: 250, max: 400, count: 0 },
    { label: '≥400 很差', min: 400, max: Number.POSITIVE_INFINITY, count: 0 },
    timeoutBucket,
  ]
  for (const result of checkable) {
    const google = result.google
    if (!google || google.status !== 'ok') {
      timeoutBucket.count += 1
      continue
    }
    const bucket = buckets.find(
      (item) => item.min !== null && google.latencyMs >= item.min && google.latencyMs < (item.max as number),
    )
    if (bucket) bucket.count += 1
  }
  const reachable = checkable.filter((result) => result.google?.status === 'ok').length
  const timeout = checkable.length - reachable
  const max = Math.max(1, ...buckets.map((bucket) => bucket.count))
  return (
    <section className="app-report-section" aria-label="延迟分布">
      <h4>
        延迟分布 · 可达 {formatNumber(reachable)} · 超时 {formatNumber(timeout)}
      </h4>
      <div className="app-dist">
        {buckets.map((bucket) => (
          <div key={bucket.label} className="app-dist__row" title={`${bucket.label}：${bucket.count} 个节点`}>
            <span className="app-dist__label">{bucket.label}</span>
            <span className="app-dist__bar" aria-hidden="true">
              <span style={{ width: `${(bucket.count / max) * 100}%` }} />
            </span>
            <span className="app-dist__count">{formatNumber(bucket.count)}</span>
          </div>
        ))}
      </div>
    </section>
  )
}

/** 表16 纯净度分布：≥90 极净 / 70–89 干净 / 40–69 一般 / <40 高风控。 */
function PurityDistribution({ purityByNode }: { purityByNode: Record<string, PurityScore> }) {
  const purities = Object.values(purityByNode).filter((purity) => purity.measured)
  const avg = mean(purities.map((purity) => purity.score))
  if (purities.length === 0) {
    return (
      <section className="app-report-section" aria-label="纯净度分布">
        <h4>纯净度分布</h4>
        <p className="app-dev-note">本次任务未含纯净分数据（仅最新任务可在推荐报告取得）。</p>
      </section>
    )
  }
  const buckets = [
    { label: '≥90 极净', match: (score: number) => score >= 90, count: 0 },
    { label: '70–89 干净', match: (score: number) => score >= 70 && score < 90, count: 0 },
    { label: '40–69 一般', match: (score: number) => score >= 40 && score < 70, count: 0 },
    { label: '<40 高风控', match: (score: number) => score < 40, count: 0 },
  ]
  for (const purity of purities) {
    const bucket = buckets.find((item) => item.match(purity.score))
    if (bucket) bucket.count += 1
  }
  const max = Math.max(1, ...buckets.map((bucket) => bucket.count))
  return (
    <section className="app-report-section" aria-label="纯净度分布">
      <h4>纯净度分布 · 平均分 {avg === null ? '—' : formatNumber(Math.round(avg))}</h4>
      <div className="app-dist">
        {buckets.map((bucket) => (
          <div key={bucket.label} className="app-dist__row" title={`${bucket.label}：${bucket.count} 个节点`}>
            <span className="app-dist__label">{bucket.label}</span>
            <span className="app-dist__bar" aria-hidden="true">
              <span style={{ width: `${(bucket.count / max) * 100}%` }} />
            </span>
            <span className="app-dist__count">{formatNumber(bucket.count)}</span>
          </div>
        ))}
      </div>
    </section>
  )
}

/** 表16 地区可用率：按地区分组的通过率（结果不带地区的节点不参与，不冒充）。 */
function RegionAvailability({
  results,
  nodeRegions,
}: {
  results: RunNodeResult[]
  nodeRegions: Record<string, string>
}) {
  const groups = new Map<string, { pass: number; total: number }>()
  for (const result of results) {
    if (result.error) continue
    const region = nodeRegions[result.nodeId]
    if (!region) continue
    const bucket = groups.get(region) ?? { pass: 0, total: 0 }
    bucket.total += 1
    if (result.status === 'ok') bucket.pass += 1
    groups.set(region, bucket)
  }
  const rows = Array.from(groups.entries()).sort(([a], [b]) => a.localeCompare(b))
  return (
    <section className="app-report-section" aria-label="地区可用率">
      <h4>地区可用率</h4>
      {rows.length === 0 ? (
        <p className="app-dev-note">「—」本次结果没有可归属的地区信息。</p>
      ) : (
        rows.map(([region, bucket]) => (
          <div key={region} className="app-avail-row" data-testid={`region-${region}`}>
            <span className="app-avail-row__name">{region}</span>
            <span className="app-avail-row__bar" aria-hidden="true">
              <span style={{ width: `${(bucket.pass / bucket.total) * 100}%` }} />
            </span>
            <span className="app-avail-row__pct">
              {formatNumber(bucket.pass)}/{formatNumber(bucket.total)}
            </span>
          </div>
        ))
      )}
    </section>
  )
}

/** 表16 对比上次：与更早一次同范围检查比四格差值与节点变化。 */
function ComparePrevious({
  results,
  previousRun,
  purityByNode,
  previousPurityByNode,
}: {
  results: RunNodeResult[]
  previousRun: RunJob | undefined
  purityByNode: Record<string, PurityScore>
  previousPurityByNode: Record<string, PurityScore>
}) {
  if (!previousRun) {
    return (
      <section className="app-report-section" aria-label="对比上次">
        <h4>对比上次</h4>
        <p className="app-dev-note">没有可对比的历史记录。</p>
      </section>
    )
  }
  const prevResults = (previousRun.results ?? []).filter((result) => !result.error)
  // 表16：对比口径=「两次都检查的维度」；前次纯净分来自其自身 runId 的拆解
  const prevPurity = previousPurityByNode
  const currResults = results.filter((result) => !result.error)
  const cell = (label: string, current: number | null, prev: number | null, unit = '') => {
    const text = (value: number | null) => (value === null ? '未检查，无法对比' : formatNumber(Math.round(value * 10) / 10) + unit)
    const delta = current !== null && prev !== null ? current - prev : null
    // 表16（Qoder v4 第5项）：本次有值、前次缺失时不能显示「—」——那会被读成
    // 「没有变化」。差值位明确写「未检查，无法对比」，与本次缺值同一口径。
    const deltaText =
      delta !== null
        ? `${delta > 0 ? '+' : ''}${formatNumber(Math.round(delta * 10) / 10)}${unit}`
        : current !== null && prev === null
          ? '未检查，无法对比'
          : '—'
    return (
      <div key={label} className="app-compare__cell">
        <span className="app-kpi__label">{label}</span>
        <span>{text(current)}</span>
        <span className={cx('app-compare__delta', delta !== null && delta < 0 && 'is-down')}>
          {deltaText}
        </span>
      </div>
    )
  }
  const stats = (list: RunNodeResult[], purityMap: Record<string, PurityScore>) => {
    const passed = list.filter((result) => result.status === 'ok')
    const latencies = passed
      .map((result) => result.google)
      .filter((evidence): evidence is CheckEvidence => evidence?.status === 'ok')
      .map((evidence) => evidence.latencyMs)
    const purities = passed
      .map((result) => purityMap[result.nodeId])
      .filter((purity): purity is PurityScore => purity?.measured === true)
      .map((purity) => purity.score)
    const aiAll = passed.filter((result) =>
      ['chatgpt', 'claude', 'gemini'].every((key) => result.ai?.[key]?.status === 'ok'),
    ).length
    return {
      reach: passed.length,
      latency: mean(latencies),
      purity: mean(purities),
      aiAll,
    }
  }
  const curr = stats(currResults, purityByNode)
  // 前次统计用前次自己的纯净分映射；纯净分维度仅当两次都采到时对比
  const prev = stats(prevResults, prevPurity)
  const currPurityMeasured = currResults.some((result) => purityByNode[result.nodeId]?.measured === true)
  const prevPurityMeasured = prevResults.some((result) => prevPurity[result.nodeId]?.measured === true)
  const prevIds = new Set(prevResults.map((result) => result.nodeId))
  const currOk = new Set(currResults.filter((result) => result.status === 'ok').map((result) => result.nodeId))
  const newlyDown = currResults.filter((result) => result.status !== 'ok' && prevIds.has(result.nodeId) && prevResults.find((item) => item.nodeId === result.nodeId)?.status === 'ok')
  const recovered = prevResults.filter((result) => result.status !== 'ok' && currOk.has(result.nodeId))
  const tags = (list: RunNodeResult[], testId: string) => (
    <span className="app-compare__tags" data-testid={testId}>
      {list.slice(0, 4).map((result) => (
        <span key={result.nodeId} className="app-tag">
          {result.nodeName}
        </span>
      ))}
      {list.length > 4 && <span className="app-muted">等 {formatNumber(list.length)} 个</span>}
    </span>
  )
  return (
    <section className="app-report-section" aria-label="对比上次">
      <h4>对比上次（{previousRun.id}）</h4>
      <div className="app-compare">
        {cell('可达节点', curr.reach, prev.reach)}
        {cell('平均延迟', curr.latency, prev.latency, ' ms')}
        {cell(
          '平均纯净分',
          currPurityMeasured && curr.purity !== null ? curr.purity : null,
          prevPurityMeasured && prev.purity !== null ? prev.purity : null,
        )}
        {cell('AI 全可用', curr.aiAll, prev.aiAll)}
      </div>
      <p>
        新增不可用（{formatNumber(newlyDown.length)}）：{tags(newlyDown, 'compare-newly-down')}
      </p>
      <p>
        恢复可用（{formatNumber(recovered.length)}）：{tags(recovered, 'compare-recovered')}
      </p>
      <p className="app-dev-note">差值只对两次都检查的维度计算；未检查的维度如实显示「未检查，无法对比」。</p>
    </section>
  )
}

/** 表16 未通过明细：按原因归组，跳过组置底。 */
function FailureGroups({ results }: { results: RunNodeResult[] }) {
  const groups = new Map<string, RunNodeResult[]>()
  for (const result of results) {
    if (verdictOf(result) === '通过') continue
    const reason = reasonOf(result)
    const bucket = groups.get(reason) ?? []
    bucket.push(result)
    groups.set(reason, bucket)
  }
  const rows = Array.from(groups.entries()).sort(([, listA], [, listB]) => {
    const skippedA = listA[0]?.error ? 1 : 0
    const skippedB = listB[0]?.error ? 1 : 0
    return skippedA - skippedB
  })
  return (
    <section className="app-report-section" aria-label="未通过明细">
      <h4>未通过明细</h4>
      {rows.length === 0 ? (
        <p className="app-dev-note">本次没有未通过或跳过的节点。</p>
      ) : (
        rows.map(([reason, list]) => (
          <div key={reason} className="app-failure-group">
            <span className="app-failure-group__reason">{reason}</span>
            <span className="app-failure-group__nodes">
              {list.slice(0, 6).map((result) => (
                <span key={result.nodeId} className="app-tag">
                  {result.nodeName}
                </span>
              ))}
              {list.length > 6 && <span className="app-muted">等 {formatNumber(list.length)} 个</span>}
            </span>
            <span className="app-tag">{formatNumber(list.length)}</span>
          </div>
        ))
      )}
    </section>
  )
}

const PAGE_SIZE = 10
type DetailFilter = '全部' | '通过' | '未通过' | '已跳过'

/** 表17 节点明细：分段筛选 + 搜索 + 分页（每页 10 条）。 */
function NodeDetailTable({
  job,
  results,
  purityByNode,
  nodeRegions,
  expandedId,
  onToggle,
}: {
  job: RunJob
  results: RunNodeResult[]
  purityByNode: Record<string, PurityScore>
  nodeRegions: Record<string, string>
  expandedId: string | null
  onToggle: (nodeId: string) => void
}) {
  const [filter, setFilter] = useState<DetailFilter>('全部')
  const [search, setSearch] = useState('')
  const [page, setPage] = useState(1)

  const verdictCounts = useMemo(() => {
    const counts: Record<Verdict, number> = { 通过: 0, 未通过: 0, 已跳过: 0 }
    for (const result of results) counts[verdictOf(result)] += 1
    return counts
  }, [results])

  const filtered = useMemo(() => {
    const keyword = search.trim().toLowerCase()
    return results.filter((result) => {
      if (filter !== '全部' && verdictOf(result) !== filter) return false
      if (!keyword) return true
      const region = nodeRegions[result.nodeId] ?? ''
      // 表17：搜索=节点名 / 出口 IP / 城市 / 地区代码——城市与运营方暂无采集
      // 来源，地区代码与规范名参与匹配（不冒充城市数据）。
      return (
        result.nodeName.toLowerCase().includes(keyword) ||
        (result.exitIp?.ip ?? '').toLowerCase().includes(keyword) ||
        region.toLowerCase().includes(keyword) ||
        (region === 'HK' && '中国香港'.includes(keyword)) ||
        (region === 'TW' && '中国台湾'.includes(keyword))
      )
    })
  }, [results, filter, search, nodeRegions])

  const totalPages = Math.max(1, Math.ceil(filtered.length / PAGE_SIZE))
  const safePage = Math.min(page, totalPages)
  const pageItems = filtered.slice((safePage - 1) * PAGE_SIZE, safePage * PAGE_SIZE)

  return (
    <section className="app-report-section" aria-label="节点明细">
      <h4>节点明细</h4>
      <div className="app-detail-controls">
        <div className="app-report-summary" role="group" aria-label="结果筛选">
          {(['全部', '通过', '未通过', '已跳过'] as DetailFilter[]).map((item) => (
            <button
              key={item}
              type="button"
              className={cx('app-report-chip', 'app-report-chip--button', filter === item && 'is-active')}
              aria-pressed={filter === item}
              data-testid={`detail-filter-${item}`}
              onClick={() => {
                setFilter(item)
                setPage(1)
              }}
            >
              {item}{' '}
              <span className="app-report-chip__count">
                {item === '全部' ? results.length : verdictCounts[item]}
              </span>
            </button>
          ))}
        </div>
        <input
          type="search"
          className="app-input"
          placeholder="搜索名称 / 出口 IP / 地区"
          aria-label="搜索名称 / 出口 IP / 地区"
          value={search}
          onChange={(event) => {
            setSearch(event.target.value)
            setPage(1)
          }}
        />
      </div>
      <div role="table" aria-label="节点检查结果">
        <div className="app-table__head" role="row">
          <span role="columnheader">节点</span>
          <span role="columnheader">出口 IP</span>
          <span role="columnheader">Google</span>
          <span role="columnheader">AI 可用</span>
          <span role="columnheader">纯净分</span>
          <span role="columnheader">下行</span>
          <span role="columnheader">原因</span>
          <span role="columnheader">结论</span>
          <span role="columnheader">明细</span>
        </div>
        {pageItems.length === 0 ? (
          <p className="app-dev-note">当前筛选条件下没有节点。</p>
        ) : (
          pageItems.map((result) => {
            const verdict = verdictOf(result)
            const purity = purityByNode[result.nodeId]
            const expanded = expandedId === result.nodeId
            return (
              <div key={result.nodeId} className="app-report-node">
                <button
                  type="button"
                  className={cx('app-table__row', 'app-table__row--clickable', expanded && 'is-open')}
                  aria-expanded={expanded}
                  onClick={() => onToggle(result.nodeId)}
                >
                  <span role="cell" className="app-cell-ellipsis" title={result.nodeName}>
                    {/* 表17：旗帜 + 名称 + 城市·运营方——城市/运营方当前无采集来源，
                        以「—（无数据来源）」诚实占位，不冒充数据。 */}
                    {regionFlag(nodeRegions[result.nodeId])} {result.nodeName}
                    <span className="app-muted"> · 城市/运营方 —（无数据来源）</span>
                  </span>
                  <span role="cell" className="mono">
                    {result.exitIp?.ip ?? '—'}
                    {result.drift && (
                      <span
                        className={cx('app-tag', result.drift.changed && 'app-tag--drift')}
                        title={result.drift.message}
                        data-testid={`report-drift-${result.nodeId}`}
                      >
                        {result.drift.changed ? '漂移' : '一致'}
                      </span>
                    )}
                  </span>
                  <span role="cell" className="mono">
                    {result.google
                      ? `${result.google.status === 'ok' ? `${result.google.latencyMs}ms` : statusLabel(result.google.status).label}`
                      : '本次未检查'}
                  </span>
                  <span role="cell" className="mono app-cell-ellipsis">
                    {result.ai
                      ? Object.entries(result.ai)
                          .map(([name, evidence]) => `${name}:${statusLabel(evidence.status).label}`)
                          .join(' ')
                      : '本次未检查'}
                  </span>
                  <span role="cell" className="mono">
                    {!purity
                      ? (job.checkItems ?? []).includes('purity')
                        ? '—'
                        : '本次未检查'
                      : purity.measured
                        ? purity.limited
                          ? `≤${purity.score} ${purity.rating}`
                          : `${purity.score} ${purity.rating}`
                        : '—'}
                  </span>
                  <span role="cell" className="mono">
                    {result.speed
                      ? `${result.speed.mbps?.toFixed(1) ?? '—'} Mbps`
                      : (job.checkItems ?? []).includes('speed')
                        ? '—'
                        : '本次未检查'}
                  </span>
                  <span role="cell" className="app-cell-ellipsis" title={reasonOf(result)}>
                    {verdict === '通过' ? '—' : reasonOf(result)}
                  </span>
                  <span role="cell">
                    <StatusBadge
                      status={verdict === '通过' ? 'ok' : verdict === '已跳过' ? 'skipped' : 'risk_blocked'}
                      label={verdict}
                      size="sm"
                    />
                  </span>
                  <span role="cell">
                    <span className="app-muted">{expanded ? '收起' : '展开'}</span>
                  </span>
                </button>
                {expanded && <NodeResultDetail result={result} />}
              </div>
            )
          })
        )}
      </div>
      <div className="app-detail-pagination" data-testid="detail-pagination">
        <span className="app-muted">
          共 {formatNumber(filtered.length)} 条 · 第 {formatNumber(safePage)} / {formatNumber(totalPages)} 页
        </span>
        <div className="app-row">
          <button
            type="button"
            className="app-icon-button"
            aria-label="上一页"
            disabled={safePage <= 1}
            onClick={() => setPage(safePage - 1)}
          >
            ‹
          </button>
          <button
            type="button"
            className="app-icon-button"
            aria-label="下一页"
            disabled={safePage >= totalPages}
            onClick={() => setPage(safePage + 1)}
          >
            ›
          </button>
        </div>
      </div>
    </section>
  )
}

/** 单次检查报告：表15 KPI + 表16 内容块 + 表17 节点明细。 */
export function RunReport({
  job,
  defaultExpandedId,
  purityByNode = {},
  nodeRegions = {},
  previousRun,
  previousPurityByNode = {},
}: RunReportProps) {
  const [expandedId, setExpandedId] = useState<string | null>(defaultExpandedId ?? null)
  const results = useMemo(() => job.results ?? [], [job.results])

  return (
    <Card
      title={`检查报告 · ${job.id}`}
      subtitle={`开始 ${formatDateTime(job.startedAt)} · ${
        // Task 6 rework：结束时间按状态说话。interrupted 必须展示「中断于 +
        // 有限终止时间」——只有真的还在跑才允许出现「进行中」，否则中断运行
        // 会被读成一直在跑、耗时一直增长。
        job.status === 'interrupted'
          ? `中断于 ${job.finishedAt ? formatDateTime(job.finishedAt) : '—'}`
          : `完成 ${job.finishedAt ? formatDateTime(job.finishedAt) : '进行中'}`
      } · 节点 ${formatNumber(job.completed)}/${formatNumber(job.total)}${job.runMode ? ` · ${RUN_MODE_TEXT[job.runMode] ?? job.runMode}` : ''}`}
    >
      {/* Task 6：强退后启动对账把非终态运行改成 interrupted。报告必须写明
          「不能续跑 + 已完成部分保留 + 重新发起」，不能让它看起来像正常结束。 */}
      {job.status === 'interrupted' && (
        <p className="app-report-notice" data-testid="report-interrupted" role="note">
          这次运行在上次退出应用时被中断，不能续跑：已完成的 {formatNumber(job.completed)} 个节点结果保留在下方明细里，
          剩余 {formatNumber(Math.max(0, job.total - job.completed))} 个节点没有结果、也不会被补算。
          需要完整结论，请在「检查任务」页按同范围重新发起检查。
        </p>
      )}
      <KpiGrid job={job} results={results} purityByNode={purityByNode} />

      <div className="app-report-blocks">
        <ServiceAvailability results={results} />
        <StreamingUnlock job={job} results={results} />
        <LatencyDistribution results={results} />
        <PurityDistribution purityByNode={purityByNode} />
        <RegionAvailability results={results} nodeRegions={nodeRegions} />
        <ComparePrevious
          results={results}
          previousRun={previousRun}
          purityByNode={purityByNode}
          previousPurityByNode={previousPurityByNode}
        />
        <FailureGroups results={results} />
      </div>

      <NodeDetailTable
        job={job}
        results={results}
        purityByNode={purityByNode}
        nodeRegions={nodeRegions}
        expandedId={expandedId}
        onToggle={(nodeId) => setExpandedId(expandedId === nodeId ? null : nodeId)}
      />
    </Card>
  )
}

/** 节点明细展开分区：服务状态 / 纯净度 / 延迟 / 原始节点。 */
export function NodeResultDetail({ result }: { result: RunNodeResult }) {
  return (
    <div className="app-report-node-detail">
      <div>
        {result.error && (
          <section className="app-report-section">
            <h4>节点级错误</h4>
            <p className="app-report-raw">{result.error}</p>
          </section>
        )}
        {result.recalculated && (
          <section className="app-report-section">
            <h4>离线重算</h4>
            <p>
              本条结论来自本地缓存
              {result.cacheRunId ? `（${result.cacheRunId}）` : ''}
              ，不是本次现场探测。
            </p>
          </section>
        )}
        {result.drift && (
          <section className="app-report-section">
            <h4>出口漂移</h4>
            <p>
              上次 {result.drift.previousExitIp ?? '—'} → 本次 {result.exitIp?.ip ?? '—'}
            </p>
            <p className="app-dev-note">{result.drift.message}</p>
          </section>
        )}
        {result.ai && Object.keys(result.ai).length > 0 && <ServiceList title="AI 服务" items={result.ai} />}
        {result.streaming && Object.keys(result.streaming).length > 0 && (
          <ServiceList title="流媒体" items={result.streaming} />
        )}
      </div>
      <div>
        <section className="app-report-section">
          <h4>纯净度</h4>
          <p>{evidenceSummary(result.purity)}</p>
        </section>
        <section className="app-report-section">
          <h4>延迟</h4>
          <ul className="app-report-service-list">
            <li>
              <span>出口 IP</span>
              <span className="mono">{evidenceSummary(result.exitIp)}</span>
            </li>
            <li>
              <span>Google</span>
              <span className="mono">
                {result.google ? evidenceSummary(result.google) : '本次未检查'}
              </span>
            </li>
            {result.speed && (
              <li>
                <span>下载速度</span>
                <span className="mono">{evidenceSummary(result.speed)}</span>
              </li>
            )}
          </ul>
        </section>
      </div>
      <div>
        <section className="app-report-section">
          <h4>原始节点</h4>
          <p className="app-report-raw">
            {result.protocol} · {result.nodeName}
            <br />
            凭据：已脱敏（报告不展示真实凭据）
          </p>
        </section>
      </div>
    </div>
  )
}
