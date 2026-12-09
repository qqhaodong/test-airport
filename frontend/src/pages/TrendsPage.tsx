import { useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useQueries, useQuery } from '@tanstack/react-query'
import {
  Banner,
  Button,
  Card,
  EmptyState,
  IconTrends,
  PageHeader,
  SegmentedControl,
  cx,
} from '@ipcheck/ui'
import { useEngine } from '../api/engine-context'
import { RECOMMENDATIONS_KEY, getRecommendations } from '../api/m4'
import { RUNS_KEY, listRuns } from '../api/runs'
import { errorMessage } from '../api/client'
import {
  availabilityMatrix,
  deriveTrends,
  latencySeries,
  purityScoresOfReport,
  puritySeries,
  speedBars,
} from '../lib/trends'
import type { NodeTrend } from '../lib/trends'
import { BarChart, Heatmap, LineChart } from '../components/charts'

/**
 * 趋势分析（Stitch 屏 26/27）。
 *
 * 数据源是本机真实检查历史（RunJob[]），由 `lib/trends` 聚合，不补点、不造数。
 * 「纯净分趋势」来自按 runId 取得的引擎评分报告（RecommendationReport.purity）：
 * 每个点都可追溯到某次落库检查；缺样本时明确显示「样本不足」，不伪造分数。
 */

const RANGE_OPTIONS = [
  { value: '7', label: '7 天' },
  { value: '14', label: '14 天' },
  { value: '30', label: '30 天' },
]

const MAX_COMPARE = 4

export function TrendsPage() {
  const navigate = useNavigate()
  const { meta, hasCapability } = useEngine()
  const [range, setRange] = useState('7')
  const checksReady = hasCapability('checks')
  /** null = 用户没选过：渲染期派生默认（前 4 个）；[] = 用户主动清空 → 屏 27 空态。 */
  const [selectedIds, setSelectedIds] = useState<string[] | null>(null)

  const runsQuery = useQuery({
    queryKey: RUNS_KEY,
    queryFn: ({ signal }) => listRuns(signal),
    enabled: checksReady,
    retry: 0,
    refetchOnWindowFocus: false,
  })

  const runsInRange = useMemo(() => {
    const runs = runsQuery.data?.items ?? []
    const cutoff = new Date()
    cutoff.setDate(cutoff.getDate() - Number(range))
    cutoff.setHours(0, 0, 0, 0)
    return runs.filter((run) => new Date(run.createdAt) >= cutoff)
  }, [runsQuery.data, range])

  const trends = useMemo(() => deriveTrends(runsInRange), [runsInRange])

  // 未主动选择时默认前 4 个节点；用户点过之后以用户选择为准（可清空 → 屏 27）。
  // 切换范围时，只保留当前窗口仍有记录的节点；空出的名额可直接选近期节点。
  const effectiveIds = useMemo(() => {
    const availableIds = new Set(trends.map((trend) => trend.nodeId))
    if (selectedIds === null) {
      // 首次默认：前 4 个
      return trends.slice(0, MAX_COMPARE).map((trend) => trend.nodeId)
    }
    // 用户已选择：只保留当前窗口仍可见的节点，永不超过 MAX_COMPARE
    const filtered = selectedIds.filter((id) => availableIds.has(id))
    return filtered.slice(0, MAX_COMPARE)
  }, [selectedIds, trends])

  const selectedTrends = useMemo(
    () => trends.filter((trend) => effectiveIds.includes(trend.nodeId)),
    [effectiveIds, trends],
  )

  const toggleNode = (id: string) => {
    const current = effectiveIds
    if (current.includes(id)) {
      setSelectedIds(current.filter((item) => item !== id))
    } else if (current.length < MAX_COMPARE) {
      setSelectedIds([...current, id])
    }
  }

  const googleSeries = useMemo(
    () => latencySeries(selectedTrends, 'googleLatencyMs'),
    [selectedTrends],
  )
  const bars = useMemo(() => speedBars(selectedTrends), [selectedTrends])
  const matrix = useMemo(() => availabilityMatrix(selectedTrends), [selectedTrends])
  const maxLatency = meta?.thresholds.maxLatencyMs

  // 纯净分趋势：对选中节点的每次检查（runId）取引擎评分报告（内存未命中回退落库），
  // 分数全部来自真实落库结果的评分模型，可按 runId 追溯。
  const canRecommend = hasCapability('recommendations')
  const purityRunIds = useMemo(
    () => [...new Set(selectedTrends.flatMap((trend) => trend.points.map((point) => point.runId)))],
    [selectedTrends],
  )
  const reportQueries = useQueries({
    queries: purityRunIds.map((runId) => ({
      queryKey: [...RECOMMENDATIONS_KEY, runId],
      queryFn: ({ signal }: { signal: AbortSignal }) => getRecommendations(runId, signal),
      enabled: canRecommend,
      retry: 0,
      refetchOnWindowFocus: false,
      staleTime: 15_000,
    })),
  })
  const scoresByRun = useMemo(() => {
    const map = new Map<string, Map<string, number>>()
    if (!canRecommend) return map
    for (const query of reportQueries) {
      const data = query.data
      if (!data?.hasRun) continue
      const runId = data.runId ?? data.report.runId
      if (!runId) continue
      map.set(runId, purityScoresOfReport(data.report))
    }
    return map
    // reportQueries 的数组引用每渲染都变，但 data 引用稳定；重算幂等且开销小。
  }, [reportQueries, canRecommend])
  const puritySeriesData = useMemo(
    () => puritySeries(selectedTrends, scoresByRun),
    [selectedTrends, scoresByRun],
  )
  const purityHasSamples = puritySeriesData.some((item) => item.points.length > 0)
  // Task 8 r1：评分报告「加载中 / 获取失败 / 确实无样本」三态分离——
  // 请求还没回来或失败时不得误报「样本不足」。
  const purityPending = canRecommend && reportQueries.some((query) => query.fetchStatus === 'fetching')
  const purityErrored = reportQueries.some((query) => query.isError)

  return (
    <div className="app-page app-page--t14-text">
      <PageHeader
        title="趋势分析"
        actions={
          <SegmentedControl
            ariaLabel="时间范围"
            options={RANGE_OPTIONS}
            value={range}
            onChange={setRange}
          />
        }
      />

      {!checksReady && (
        <Banner
          tone="warning"
          title="检查能力尚未接入"
          description="引擎当前上报 checks=false，没有真实检查历史可供聚合。图表区保持真实空态，不绘制占位曲线。"
        />
      )}

      <Card
        title="对比节点"
        meta={`最近 ${range} 天 · 最多对比 ${MAX_COMPARE} 个`}
        actions={
          <Button size="sm" variant="ghost" onClick={() => navigate('/nodes')}>
            去节点管理
          </Button>
        }
      >
        {trends.length === 0 ? (
          <EmptyState
            compact
            icon={<IconTrends size={22} />}
            title="还没有可对比的节点"
            description="导入节点并完成至少一次检查后，才能在这里选择对比对象。"
            actions={
              <Button size="sm" onClick={() => navigate('/nodes')}>
                查看节点
              </Button>
            }
          />
        ) : (
          <>
            <ul className="app-check-list" aria-label="选择对比节点">
              {trends.map((trend: NodeTrend) => {
                const isSelected = effectiveIds.includes(trend.nodeId)
                const isDisabled = !isSelected && effectiveIds.length >= MAX_COMPARE
                return (
                  <li key={trend.nodeId}>
                    <label
                      className={cx(
                        'app-check-item',
                        isSelected && 'is-selected',
                        isDisabled && 'is-disabled',
                      )}
                    >
                      <input
                        type="checkbox"
                        checked={isSelected}
                        disabled={isDisabled}
                        onChange={() => toggleNode(trend.nodeId)}
                        aria-describedby={isDisabled ? 'compare-limit-hint' : undefined}
                      />
                      <span className="app-check-item__name">{trend.nodeName}</span>
                      <span className="app-muted">{trend.points.length} 条记录</span>
                    </label>
                  </li>
                )
              })}
            </ul>
            <p className="app-muted">
              已选 {effectiveIds.length} / {MAX_COMPARE}
              {effectiveIds.length >= MAX_COMPARE && (
                <>
                  {' '}
                  <span id="compare-limit-hint">
                    · 已达对比上限，取消勾选任一节点后可选择其他节点
                  </span>
                </>
              )}
              {effectiveIds.length === 0 && ' · 清空选择后图表回到空态'}
            </p>
          </>
        )}
      </Card>

      {/*
       * 一个可对比节点都没有时，图表区整体不渲染。
       *
       * 否则四张卡会各自再喊一遍一模一样的「未选节点」，一屏凑出「1 份主空态 +
       * 4 份雷同图表空态」——读者看不出哪一句才是该照做的下一步。没有节点这件事，
       * 上方「对比节点」卡的主空态已经说清了（为什么没图 + 去看节点）。保留四张
       * 空壳卡不增加任何信息量。
       *
       * 注意区别：有节点、但用户把选择清空了（selectedTrends 为空）时，图表区照旧
       * 渲染，四张卡各自提示「回上方勾选」——那是可恢复的操作指引，不是重复空态。
       */}
      {trends.length > 0 && (
        <div className="app-chart-grid app-card-grid">
          <Card title="Google 延迟趋势">
            {selectedTrends.length === 0 ? (
              <EmptyState
                compact
                title="未选节点"
                description="在上方「对比节点」勾选至少一个节点后，这里会按天绘制 Google 延迟。"
              />
            ) : (
              <LineChart
                series={googleSeries}
                threshold={maxLatency}
                yUnit="ms"
                ariaLabel="Google 延迟趋势折线图"
              />
            )}
          </Card>

          <Card title="纯净分趋势" meta="含当前门槛参考线">
            {selectedTrends.length === 0 ? (
              <EmptyState
                compact
                title="未选节点"
                description="勾选对比节点后，这里会按次绘制引擎评分的纯净分（0-100）。"
              />
            ) : !canRecommend ? (
              <EmptyState
                compact
                title="纯净分评分能力未开启"
                description="当前引擎未上报 recommendations 能力，没有可用的评分数据；这里不折算、不伪造分数。"
              />
            ) : purityPending ? (
              <p className="app-muted" data-testid="purity-loading" role="status">
                正在加载纯净分评分…
              </p>
            ) : !purityHasSamples && purityErrored ? (
              <p className="app-muted" data-testid="purity-error" role="alert">
                纯净分评分获取失败：{errorMessage(reportQueries.find((query) => query.error)?.error)}。
                评分报告来自引擎；可稍后重试，不在这里伪造分数。
              </p>
            ) : !purityHasSamples ? (
              <EmptyState
                compact
                title="纯净分样本不足"
                description="所选节点在当前范围内还没有带实测纯净分的检查记录；完成包含纯净度探测的检查后，这里会出现真实曲线。"
              />
            ) : (
              <>
                <LineChart
                  series={puritySeriesData}
                  threshold={meta?.thresholds.minPurity}
                  yUnit="分"
                  ariaLabel="纯净分趋势折线图"
                />
                <p className="app-dev-note">limited 记录的分数是上限（未测维度只扣分不加分）。</p>
              </>
            )}
          </Card>

          <Card title="下载速度对比">
            {selectedTrends.length === 0 ? (
              <EmptyState
                compact
                title="未选节点"
                description="勾选对比节点后，这里会出现速度对比；未测速的节点单独标注，不画 0 值条。"
              />
            ) : (
              <BarChart bars={bars} ariaLabel="下载速度对比条形图" />
            )}
          </Card>

          <Card title="可用性热力图">
            {selectedTrends.length === 0 ? (
              <EmptyState
                compact
                title="未选节点"
                description="勾选对比节点后，这里按天聚合可用性；无记录的格子留白，不画误导性色块。"
              />
            ) : (
              <Heatmap
                dates={matrix.dates}
                rows={matrix.rows}
                ariaLabel="可用性热力图"
              />
            )}
          </Card>
        </div>
      )}

    </div>
  )
}
