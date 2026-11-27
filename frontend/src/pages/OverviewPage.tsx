import { useCallback, useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import {
  Banner,
  Button,
  Card,
  EmptyState,
  IconGlobe,
  IconRecommend,
  MetricCard,
  PageHeader,
  StatusBadge,
} from '@ipcheck/ui'
import { useEngine } from '../api/engine-context'
import { listAllNodes } from '../api/catalog'
import type { RunJob } from '@ipcheck/contracts'
import type { ProxyNode } from '@ipcheck/contracts'
import { FirstRunEntryBar } from '../components/first-run-guide'
import { onGuideChange, readGuideState, requestGuideOpen, skipGuide } from '../lib/guide'

const ENGINE_TEXT = {
  ready: '已就绪',
  starting: '启动中',
  unavailable: '不可用',
  restarting: '重启中',
  stopped: '已停止',
} as const

import { useNodesLatestResults } from '../api/latest'
import { useRecommendations } from '../api/m4'
import { RUNS_KEY, listRuns } from '../api/runs'
import { errorMessage } from '../api/client'
import { formatDateTime, formatDuration, formatNumber, formatUptime } from '../lib/format'
import { staleCount } from '../lib/config-stale'
import { passRateOf } from '../lib/run-stats'


export function OverviewPage() {
  const navigate = useNavigate()
  const { config, meta, status, error, refresh, isLoading, hasCapability } = useEngine()
  const [guideState, setGuideState] = useState(() => readGuideState())
  const counts = meta?.counts
  const dataReady = hasCapability('subscriptions') && hasCapability('checks')

  // 表1/表2 的口径全部来自真实持久化结果：最新检查按节点聚合 + 推荐报告 + 运行历史。
  const latestQuery = useNodesLatestResults(dataReady)
  // Qoder v2：全量节点分页获取（不静默截断 200）
  const allNodesQuery = useQuery<{ items: ProxyNode[]; total: number }>({
    queryKey: ['catalog', 'nodes-all', 'overview'],
    queryFn: ({ signal }) => listAllNodes({}, signal),
    enabled: dataReady,
    retry: 0,
    refetchOnWindowFocus: false,
  })
  const latestResults = latestQuery.data?.results
  const recommendQuery = useRecommendations(hasCapability('recommendations'))
  const runsQuery = useQuery({
    queryKey: RUNS_KEY,
    queryFn: ({ signal }) => listRuns(signal),
    enabled: dataReady,
    retry: 0,
    refetchOnWindowFocus: false,
  })

  /**
   * Overview 的「刷新」必须显式重取本页的四个数据源。
   *
   * `useEngine().refresh()` 只做两件事：清运行时配置缓存 + `configEpoch` 加一。
   * 而 `configEpoch` 只出现在 `config` / `meta` 两个 query 的 key 里——节点目录、
   * latest-results、推荐、运行历史的 key 都没有代际。因此「只调 refresh()」时这四
   * 个查询一次都不会重新请求，用户点刷新只会看到 meta 变了、表格数字一动不动。
   *
   * 这里在**不改 `refresh()` 本身语义**的前提下（设置页、顶栏、引擎状态卡的「刷新
   * 状态」、首检引导都仍只重取配置与 meta），额外发一次显式 refetch。
   * refetch 不受 `enabled` 限制，代际换代导致的短暂 `enabled=false` 也不会把它挡掉。
   */
  const refreshOverviewData = useCallback(() => {
    refresh()
    void Promise.all([
      allNodesQuery.refetch(),
      latestQuery.refetch(),
      recommendQuery.refetch(),
      runsQuery.refetch(),
    ])
  }, [refresh, allNodesQuery, latestQuery, recommendQuery, runsQuery])

  // 查询状态统一分档：meta 未就绪（冷启动） / 能力关闭 / 查询在途 / 查询失败 / 已就绪。
  // 任何一条未就绪或失败的查询都不能掉进「空数据」或「0」 conclusions。
  const canRecommend = hasCapability('recommendations')
  const latestPending = !meta || (dataReady && latestQuery.isPending)
  const latestError = Boolean(meta && dataReady && latestQuery.isError && !latestQuery.data)
  const runsPending = !meta || (dataReady && runsQuery.isPending)
  const runsError = Boolean(meta && dataReady && runsQuery.isError && !runsQuery.data)
  // meta 就绪但引擎未开启评分能力时，推荐查询被禁用——此时显示空态是诚实的
  // （本会话不会有推荐结论）；meta 未就绪则保持加载态。
  const recommendPending = (canRecommend || !meta) && recommendQuery.isPending

  const disabledCapabilityText =
    !hasCapability('subscriptions') && !hasCapability('checks')
      ? '订阅与检查能力'
      : !hasCapability('subscriptions')
        ? '订阅能力'
        : '检查能力'
  const directoryState: 'loading' | 'ready' | 'pending' | 'error' | 'disabled' = !meta
    ? 'loading'
    : !dataReady
      ? 'disabled'
      : allNodesQuery.isError && !allNodesQuery.data
        ? 'error'
        : allNodesQuery.isPending
          ? 'pending'
          : 'ready'
  /** 目录不可用时的统一说明；ready / loading 时为 null。 */
  const directoryNote =
    directoryState === 'disabled'
      ? `${disabledCapabilityText}不可用，无法统计`
      : directoryState === 'error'
        ? '节点目录读取失败，暂无法统计'
        : directoryState === 'pending'
          ? '节点目录尚未就绪'
          : null

  /** latest-results 链路自身不可用（能力关闭 / 失败 / 在途）时的统一说明。 */
  const latestStateNote = !meta
    ? null
    : !dataReady
      ? `${disabledCapabilityText}不可用，无法统计`
      : latestError
        ? `检查结果读取失败，暂无法统计`
        : latestQuery.isPending
          ? '检查结果尚未就绪'
          : null

  /** 聚合统计（依赖节点目录 + latest-results）的前置查询说明；两者皆就绪时为 null。 */
  const latestWithDirectoryNote = directoryNote ?? latestStateNote
  const latestDataReady = directoryState === 'ready' && !latestQuery.isPending && !latestError

  const stats = useMemo(() => {
    // 表1 脚注口径：覆盖全部「当前」节点；已删除节点的历史结果不计入。
    const currentNodeIds = new Set((allNodesQuery.data?.items ?? []).map((node) => node.id))
    const results = Object.entries(latestResults ?? {})
      .filter(([nodeId]) => currentNodeIds.has(nodeId))
      .map(([, result]) => result)
    const checkable = results.filter((result) => !result.error)
    const passed = checkable.filter((result) => result.status === 'ok')
    // AI 维度「已测」≠「结果非 error」。两条真实路径都会让一条成功结果没有任何
    // AI 判定：
    //   1) 本次检查没勾 AI 服务（Runs 的 checkItems 可只选流媒体/纯净度）
    //      → engine/internal/check/executor.go 根本不初始化 result.AI，
    //      加上 runner.go 的 `json:"ai,omitempty"`，整条结果连 ai 键都没有；
    //   2) 勾了 AI 但三项证据都是 unknown（CheckStatus 的 unknown = 没取得证据）。
    // 两者都不能进 AI 分母，否则「没测 AI」会被渲染成「测过且零个可用」。
    const aiKeys = ['chatgpt', 'claude', 'gemini'] as const
    const hasAiVerdict = (result: (typeof results)[number]) =>
      aiKeys.some((key) => {
        const status = result.ai?.[key]?.status
        return status !== undefined && status !== 'unknown'
      })
    const aiMeasured = checkable.filter(hasAiVerdict)
    // 「节点层面已测」≠「AI 三个维度证据齐全」：单节点只回了 chatgpt、另两项
    // unknown 或缺键时，它在节点层面仍算测过 AI，但 AI 服务维度并没有被完整覆盖。
    // 只有三维度都有可判定证据的节点才能进「完整覆盖」分母，否则占比会把「缺证」
    // 说成「测过且全部不可用」。
    const hasFullAiEvidence = (result: (typeof results)[number]) =>
      aiKeys.every((key) => {
        const status = result.ai?.[key]?.status
        return status !== undefined && status !== 'unknown'
      })
    const aiFullEvidence = checkable.filter(hasFullAiEvidence)
    const aiDimLabels: Record<(typeof aiKeys)[number], string> = {
      chatgpt: 'ChatGPT',
      claude: 'Claude',
      gemini: 'Gemini',
    }
    // 已测节点里哪些维度存在缺证（unknown 或缺键）；按维度聚合一次，供脚注披露。
    const aiMissingDims = aiKeys
      .filter((key) =>
        aiMeasured.some((result) => {
          const status = result.ai?.[key]?.status
          return status === undefined || status === 'unknown'
        }),
      )
      .map((key) => aiDimLabels[key])
    // AI 全可用按三项 AI 维度独立判断：不要求节点整体 status=ok——
    // 流媒体受限、纯净度未测的节点同样可以 AI 三项全通。
    const aiAllOk = aiMeasured.filter((result) =>
      aiKeys.every((key) => result.ai?.[key]?.status === 'ok'),
    )
    const latencies = passed
      .map((result) => result.google)
      .filter((evidence): evidence is NonNullable<typeof evidence> => evidence?.status === 'ok')
      .map((evidence) => evidence.latencyMs)
    const avgLatency = latencies.length
      ? Math.round(latencies.reduce((sum, value) => sum + value, 0) / latencies.length)
      : null
    const sorted = [...latencies].sort((a, b) => a - b)
    const p95 = sorted.length ? sorted[Math.ceil(sorted.length * 0.95) - 1] : null
    const skipped = results.filter((result) => result.error).length
    const abnormal = checkable.length - passed.length
    const undetected = Math.max(
      0,
      (allNodesQuery.data?.items.length ?? 0) - results.length,
    )
    return {
      total: allNodesQuery.data?.items.length ?? results.length,
      ok: passed.length,
      abnormal,
      skipped,
      undetected,
      aiAllOk: aiAllOk.length,
      aiMeasured: aiMeasured.length,
      aiNotMeasured: checkable.length - aiMeasured.length,
      aiFullEvidence: aiFullEvidence.length,
      aiMissingDims,
      avgLatency,
      p95,
      checkableCount: checkable.length,
      // 当前节点在 latest-results 里的结果条数。用来区分「一条结果都没有（从未
      // 检查）」与「有结果但每条都带 error（跑过、只是没拿到可用结果）」——
      // 两者都会让 checkableCount 变成 0，但口径完全不同。
      resultCount: results.length,
    }
  }, [latestResults, allNodesQuery.data])

  // 表2 地区可用节点分布：latest 结果 × 节点地区归属（复用同一份全量节点目录，仅计当前节点）
  const regionDataReady = directoryState === 'ready' && !latestQuery.isPending && !latestError
  // 地区率的分母必须与分子同源。分子（reachable）只数「当前目录快照 ∩ latest 结果」，
  // 分母若取 `meta.counts.nodes`，就是拿两次独立请求的结果做除法：目录与 meta 短暂
  // 不一致时会算出 >100%（目录 2 个、meta 说 1 个）或被凭空稀释（目录 2 个、meta 说
  // 5 个 → 2/5=40%）。这里固定用同一份目录快照的节点数，两边永远是同一时刻的同一批
  // 节点。节点总数卡仍读 meta（那是它自己的数据源，不在本口径内）。
  const totalNodes = allNodesQuery.data?.items.length ?? 0
  const regionRows = useMemo(() => {
    if (!regionDataReady) return { rows: [], rate: null, reachable: 0 }
    const nodeRegions: Record<string, string> = {}
    const currentNodeIds = new Set<string>()
    for (const node of allNodesQuery.data?.items ?? []) {
      currentNodeIds.add(node.id)
      if (node.region) nodeRegions[node.id] = node.region
    }
    const results = Object.entries(latestResults ?? {})
      .filter(([nodeId]) => currentNodeIds.has(nodeId))
      .map(([, result]) => result)
    const groups = new Map<string, { ok: number; total: number }>()
    for (const result of results) {
      if (result.error) continue
      const region = nodeRegions[result.nodeId]
      if (!region) continue
      const bucket = groups.get(region) ?? { ok: 0, total: 0 }
      bucket.total += 1
      if (result.status === 'ok') bucket.ok += 1
      groups.set(region, bucket)
    }
    const rows = Array.from(groups.entries())
      .map(([code, bucket]) => ({ code, label: regionLabel(code), ok: bucket.ok, total: bucket.total }))
      .sort((a, b) => b.ok - a.ok)
      .slice(0, 6)
    const reachable = results.filter((result) => !result.error && result.status === 'ok').length
    const rate = totalNodes ? Math.round((reachable / totalNodes) * 100) : null
    return { rows, rate, reachable }
  }, [regionDataReady, latestResults, allNodesQuery.data, totalNodes])

  // 表2 近7天平均延迟趋势：按天聚合运行历史里的 Google 延迟；无样本的天如实留空
  const trendDays = useMemo(() => {
    const today = new Date()
    const days: Array<{ key: string; label: string; values: number[] }> = []
    for (let offset = 6; offset >= 0; offset -= 1) {
      const day = new Date(today)
      day.setDate(day.getDate() - offset)
      days.push({
        key: `${day.getFullYear()}-${day.getMonth()}-${day.getDate()}`,
        label: offset === 0 ? '今日' : `${String(day.getMonth() + 1).padStart(2, '0')}-${String(day.getDate()).padStart(2, '0')}`,
        values: [],
      })
    }
    for (const run of runsQuery.data?.items ?? []) {
      const time = Date.parse(run.finishedAt ?? run.createdAt)
      if (!Number.isFinite(time)) continue
      const day = new Date(time)
      const bucket = days.find(
        (item) =>
          item.key === `${day.getFullYear()}-${day.getMonth()}-${day.getDate()}`,
      )
      if (!bucket) continue
      for (const result of run.results ?? []) {
        if (result.google?.status === 'ok') bucket.values.push(result.google.latencyMs)
      }
    }
    const rows = days.map((day) => ({
      label: day.label,
      avg: day.values.length
        ? Math.round(day.values.reduce((sum, value) => sum + value, 0) / day.values.length)
        : null,
      samples: day.values.length,
    }))
    const current = [...rows].reverse().find((row) => row.avg !== null)
    return { rows, current }
  }, [runsQuery.data])

  // 表1 均延涨跌基准（Qoder v4 第6项）：必须与卡片的「当前值」同口径。
  // 卡片当前值 = 当前节点的最新逐节点结果（可能来自多次运行），因此：
  //   1) 先定位每个延迟样本来自哪一次终态运行（与引擎 latest-results 的
  //      「最新优先、同节点首见」聚合规则一致）；
  //   2) 只有全部样本都来自**同一次 done 运行**时，才用更早的同范围 done 运行
  //      在同一批节点上算基准——否则跨运行/中止运行比较会得出错误涨跌；
  //   3) 中止/失败运行保留结果但不作为基准（分母不完整）。
  //   4) /runs 仍在途或读取失败时，明确区分状态，不冒充「没有更早记录」。
  const latencyBaseline = useMemo(() => {
    if (!meta || !dataReady || directoryState !== 'ready' || latestPending || latestError) {
      return { prevAvg: null, reason: 'unavailable' as const }
    }
    const items = runsQuery.data?.items ?? []
    const currentNodeIds = new Set((allNodesQuery.data?.items ?? []).map((node) => node.id))
    const sampleIds = Object.entries(latestResults ?? {})
      .filter(([nodeId, result]) => {
        if (!currentNodeIds.has(nodeId)) return false
        return !result.error && result.status === 'ok' && result.google?.status === 'ok'
      })
      .map(([nodeId]) => nodeId)
    if (sampleIds.length === 0) return { prevAvg: null, reason: 'no-samples' as const }
    if (runsQuery.isPending) return { prevAvg: null, reason: 'runs-pending' as const }
    if (runsQuery.isError && !runsQuery.data) return { prevAvg: null, reason: 'runs-error' as const }
    const terminal = items.filter(
      (run) => run.status === 'done' || run.status === 'canceled' || run.status === 'failed',
    )
    const sourceOf = new Map<string, RunJob>()
    for (const nodeId of sampleIds) {
      const source = terminal.find((run) => (run.results ?? []).some((result) => result.nodeId === nodeId))
      if (source) sourceOf.set(nodeId, source)
    }
    if (sourceOf.size !== sampleIds.length) return { prevAvg: null, reason: 'multi-run' as const }
    const sourceRuns = new Set(Array.from(sourceOf.values()).map((run) => run.id))
    if (sourceRuns.size !== 1) return { prevAvg: null, reason: 'multi-run' as const }
    const source = Array.from(sourceOf.values())[0]
    if (!source) return { prevAvg: null, reason: 'no-baseline' as const }
    if (source.status !== 'done') {
      return { prevAvg: null, reason: 'partial' as const, sourceId: source.id }
    }
    const sameScope = (a: RunJob, b: RunJob) =>
      (a.scope?.kind ?? 'manual') === (b.scope?.kind ?? 'manual') &&
      (a.scope?.subscriptionId ?? '') === (b.scope?.subscriptionId ?? '') &&
      JSON.stringify([...(a.scope?.nodeIds ?? [])].sort()) ===
        JSON.stringify([...(b.scope?.nodeIds ?? [])].sort()) &&
      JSON.stringify([...(a.scope?.regions ?? [])].sort()) ===
        JSON.stringify([...(b.scope?.regions ?? [])].sort())
    const index = items.findIndex((run) => run.id === source.id)
    const prev = items.slice(index + 1).find((run) => {
      if (run.status !== 'done' || !sameScope(run, source)) return false
      return sampleIds.every((nodeId) =>
        (run.results ?? []).some((result) => result.nodeId === nodeId && result.google?.status === 'ok'),
      )
    })
    if (!prev) return { prevAvg: null, reason: 'no-baseline' as const }
    const latencies = sampleIds.map((nodeId) => {
      const result = (prev.results ?? []).find((item) => item.nodeId === nodeId)
      return result?.google?.latencyMs ?? 0
    })
    return {
      prevAvg: Math.round(latencies.reduce((sum, value) => sum + value, 0) / latencies.length),
      reason: 'ok' as const,
      sourceId: source.id,
      prevRunId: prev.id,
      prevAt: prev.finishedAt ?? prev.createdAt,
      samples: sampleIds.length,
    }
  }, [meta, dataReady, directoryState, latestPending, latestError, runsQuery.data, runsQuery.isPending, runsQuery.isError, latestResults, allNodesQuery.data])

  const latencyDelta = useMemo(() => {
    const prevAvg = latencyBaseline.prevAvg
    const current = stats.avgLatency
    if (current === null || prevAvg === null) return null
    const delta = current - prevAvg
    const compared =
      latencyBaseline.reason === 'ok'
        ? `较 ${formatDateTime(latencyBaseline.prevAt)} 同范围 ${formatNumber(latencyBaseline.samples)} 个节点`
        : ''
    if (delta === 0) return `与上次持平 · ${compared}`
    return `${delta < 0 ? `↓ ${formatNumber(Math.abs(delta))} ms` : `↑ ${formatNumber(delta)} ms`} · ${compared}`
  }, [latencyBaseline, stats.avgLatency])

  // 没有可比值时如实说明原因，不用「—」冒充「持平」。
  const latencyBaselineNote = (() => {
    if (!latestDataReady || stats.avgLatency === null) return null
    switch (latencyBaseline.reason) {
      case 'ok':
        return null
      case 'runs-pending':
        return '运行历史尚未就绪，暂不比较'
      case 'runs-error':
        return '运行历史读取失败，暂无法比较'
      case 'partial':
        return '最近一次检查已中止，均值口径不完整，暂不比较'
      case 'multi-run':
        return '当前均值来自多次运行，暂不比较'
      case 'no-baseline':
        return '没有同范围的更早完成记录，暂不比较'
      default:
        return null
    }
  })()

  // 「有没有推荐结论」不能只看 hasRun：没跑过检查时引擎照样返回一份空报告
  // （evaluated 0 / eligible 0），那里的 0 是缺省占位而不是「跑完了、零个达标」。
  // 用 report 存在性或查询已完成来判断，会把「从未检查」渲染成真实的 0。
  //
  // 但 hasRun 本身也只说明「有过终态运行且 results 非空」（engine/internal/api/m4.go
  // 的 latestFinishedJob 允许 canceled，且只要求 len(Results)>0）：节点全量跳过时
  // recommend.Evaluate 仍把每条结果计入 evaluated、得出 eligible=0——那个 0 同样是
  // 占位。因此推荐卡必须回到「产生报告的那次运行」上核对：那次运行到底有没有
  // 测到过当前节点（见下方 recommendCoverage / hasValidRecommendation）。
  const report = recommendQuery.data?.hasRun ? recommendQuery.data.report : null
  const top3 = useMemo(() => {
    const ids = new Set((allNodesQuery.data?.items ?? []).map((node) => node.id))
    return (report?.candidates ?? [])
      .filter((candidate) => (directoryState === 'ready' ? ids.has(candidate.nodeId) : true))
      .slice(0, 3)
  }, [report, allNodesQuery.data, directoryState])
  const recentRuns = useMemo(() => (runsQuery.data?.items ?? []).slice(0, 3), [runsQuery.data])
  // 「有有效检查结果」≠「latest-results 里有个对象」：节点全部未检测时 results 是
  // 空对象，旧代码只判 latestResults 的真值就把它当成了「结果已落定」并渲染 0。
  //
  // 两张 KPI 卡各自有独立的数据源和「已测」判据，强度不同是故意的：
  //   · AI 全可用卡 → latest-results（跨运行聚合），判据 = 该节点有没有 AI 判定；
  //   · 优质推荐卡 → 报告所属的那一次运行，判据 = 该运行有没有测到当前节点。
  // 共同约束只有两条：拿不到证据不许出数（宁可「—」也不把未测说成 0）；
  // 出数时必须同时披露覆盖范围，不能把部分结果或历史结果当成完整结论。
  // 所以两卡不会「共享同一套口径」，而是各自守同一条纪律。

  // 查询状态必须先于数据口径判断：否则「能力被关掉」「目录读失败」「目录还在路上」
  // 三种情形都会退化成「没有可判定结果」——那是数据结论，不是查询状态。
  // allNodesQuery 的 enabled 依赖 dataReady，能力关闭时 isPending 恒为真，因此不能
  // 只看 isPending，必须先分辨能力，再分辨查询在途/失败。
  //
  // loading 单独留一档：meta 还没到是**引擎门禁的冷启动加载态**（订阅/检查能力都还
  // 未知，谈不上「目录查询在途」），此时不套目录文案，保持三卡统一的加载口径。

  // AI 卡分母只认 AI 证据：没勾 AI 服务的成功结果、三项全 unknown 的结果都不算
  // 已测（判据是上面 stats useMemo 里的 hasAiVerdict），避免「未测 AI」被渲染成
  // 「0 个 · 0% 占比」。
  const aiMeasured = stats.aiMeasured
  const hasValidAiResults = latestDataReady && aiMeasured > 0
  // 「完整覆盖」要两件事同时成立：每个当前节点都测到了 AI，且三个维度都有判定。
  // 单节点只回 chatgpt（claude/gemini unknown 或缺键）时节点覆盖面够了、维度没齐，
  // 此时不能报占比——否则「缺证」会被读成「测过且全部不可用」。
  const aiCoverageComplete =
    stats.total > 0 &&
    aiMeasured === stats.total &&
    stats.aiFullEvidence === stats.total &&
    stats.aiMissingDims.length === 0
  const aiCoverageParts = [`已测 AI ${formatNumber(aiMeasured)}/${formatNumber(stats.total)}`]
  if (stats.skipped) aiCoverageParts.push(`跳过 ${formatNumber(stats.skipped)}`)
  if (stats.undetected) aiCoverageParts.push(`未检测 ${formatNumber(stats.undetected)}`)
  if (stats.aiNotMeasured) aiCoverageParts.push(`未测 AI ${formatNumber(stats.aiNotMeasured)}`)
  if (stats.aiMissingDims.length) {
    aiCoverageParts.push(`缺证 ${stats.aiMissingDims.join('、')}`)
  }
  const aiCoverageNote = aiCoverageParts.join(' · ')
  // 四档：前置查询不可用（目录或 latest-results） → 说查询状态；
  // 已运行但无可用结果 → 说清是跳过/失败，不能退回初始态；
  // 有可用结果却没有任何 AI 判定 → 占位「—」并说明未含 AI 判定；
  // 完整覆盖（节点齐 + 三维度齐）→ 真实占比；其余 → 真实值 + 已测口径与缺口
  // （跳过 / 未检测 / 未测 AI / 哪个维度缺证）。
  //
  // 主语一律说「最近结果」，不说「本次检查」：latest-results 是引擎按节点取
  // 最近一次的**跨运行聚合**，一份快照里可能混着多次运行的结果，聚合里并不存在
  // 「本次检查」这个单次运行的主语；用它会让读者把聚合口径当成单次结论。
  //
  // checkableCount === 0 有两种成因，必须拆开：
  //   a) resultCount === 0 → 当前节点一条结果都没有 → 真的还没检查过 → 初始态；
  //   b) resultCount > 0  → 每条结果都带 error（节点级跳过 / 探测失败）→ 已经跑过，
  //      只是没拿到可用结果。把 b 说成 a，等于把「跑过但无有效结果」冒称「从未检查」。
  const aiFootnote =
    latestWithDirectoryNote ??
    (!hasValidAiResults
      ? stats.checkableCount > 0
        ? '最近结果未含 AI 判定'
        : stats.resultCount > 0
          ? '最近结果均为跳过或失败，无可用判定'
          : '完成检查后统计'
      : aiCoverageComplete
        ? `${Math.round((stats.aiAllOk / aiMeasured) * 100)}% 占比`
        : aiCoverageNote)

  // 推荐卡用同一判据：回到报告所属运行，只数「当前节点里非节点级跳过」的结果。
  const recommendSource = useMemo(() => {
    const runId = recommendQuery.data?.runId ?? report?.runId ?? ''
    if (!runId) return null
    return (runsQuery.data?.items ?? []).find((item) => item.id === runId) ?? null
  }, [recommendQuery.data, report, runsQuery.data])

  // 推荐卡自己的覆盖统计只认「报告所属运行」对当前节点的覆盖。
  //
  // 不能复用上面 stats.skipped/undetected：那是 latest-results 的跨运行聚合
  // （引擎按节点取最近一次结果，可能来自多次运行），而 eligible 来自单次运行。
  // 用聚合覆盖去给单次运行的结论背书，会在「最新推荐运行只测了部分节点、其余
  // 节点由旧运行的结果填满 latest-results」时错误地说「覆盖全部节点 / 通过门槛」。
  // 找不到来源运行（/runs 未返回、失败、被分页截断、该次运行已淘汰）时返回
  // null——无法独立证明就按未知处理，绝不拿占位 0 冒充真实 0。
  const recommendCoverage = useMemo(() => {
    if (!recommendSource) return null
    const currentNodeIds = new Set((allNodesQuery.data?.items ?? []).map((node) => node.id))
    const total = allNodesQuery.data?.items.length ?? 0
    let measured = 0
    let skipped = 0
    for (const result of recommendSource.results ?? []) {
      if (!currentNodeIds.has(result.nodeId)) continue
      if (result.error) skipped += 1
      else measured += 1
    }
    const undetected = Math.max(0, total - measured - skipped)
    return {
      total,
      measured,
      skipped,
      undetected,
      complete: total > 0 && skipped === 0 && undetected === 0,
      note: `已测 ${formatNumber(measured)}/${formatNumber(total)} · 跳过 ${formatNumber(skipped)} · 未检测 ${formatNumber(undetected)}`,
    }
  }, [recommendSource, allNodesQuery.data])

  // 只有能从来源运行独立证明「至少测到过一个当前节点」时，eligible 才是结论；
  // 全量跳过（report 里的 0 是占位）与「无法核对」在展示上完全同口径。
  const hasValidRecommendation =
    directoryState === 'ready' &&
    Boolean(meta && canRecommend) &&
    !recommendQuery.isPending &&
    !(recommendQuery.isError && !recommendQuery.data) &&
    !runsPending &&
    !runsError &&
    recommendCoverage !== null &&
    recommendCoverage.measured > 0

  // 达标数只能数「当前节点」：report.eligible 是**那次运行**的口径。
  // engine/internal/api/m4.go 的 handleRecommendations 把完整来源 job 交给
  // recommend.Evaluate，所以 report.eligible（= len(candidates)）包含该次运行里
  // 之后被删除的节点。上面 recommendCoverage 只看当前节点，若再直接展示
  // report.eligible，就会「历史总 eligible + 当前覆盖」拼出一个当前并不存在的计数
  // （例：运行含当前节点 A「有效但不达标」+ 已删除节点 B「达标」，目录只剩 A，
  // 却显示 1 个达标并声称覆盖完整）。因此按当前目录过滤 report.candidates 计数，
  // 被排除的那部分单独披露，不混进主数值。
  const eligibleByScope = useMemo(() => {
    const ids = new Set((allNodesQuery.data?.items ?? []).map((node) => node.id))
    const candidates = report?.candidates ?? []
    const current = candidates.filter((candidate) => ids.has(candidate.nodeId)).length
    return { current, removed: candidates.length - current }
  }, [report, allNodesQuery.data])

  // 「没有数」的原因必须逐档分开，不能都推给「完成检查后统计」。下面的判定顺序就是
  // 优先级：**查询状态一律先于数据结论**（hasRun=false 只是结论，不是查询状态）。
  //   ① 推荐能力被关掉 → 能力不可用，不是「没检查过」；
  //   ② 订阅/检查能力缺失、节点目录失败或在途 → 连覆盖都算不出来；
  //   ③ meta 未就绪 → 引擎门禁冷启动加载态，沿用三卡统一口径；
  //   ④ /recommendations 在途或失败 → 推荐结论本身没拿到；
  //   ⑤ /runs 在途或失败 → 核对来源运行的依据不可用；
  //   ⑥ 两条链路都成功落定、且 hasRun=false → 才允许说「完成检查后统计」；
  //   ⑦ /runs 正常但列表里没有该 runId（历史被裁剪/淘汰，或引擎没回 runId）
  //      → 定位失败，是「拿不到证据」，同样不等于「没检查过」；
  //   ⑧ 来源运行存在、可它对当前节点一条可判定结果都没有 → 该次检查没测到节点。
  const recommendDirectoryNote =
    directoryState === 'disabled'
      ? `${disabledCapabilityText}不可用，无法核对运行历史`
      : directoryNote
  // 查询状态必须优先于 hasRun：data 还没回来（pending）或查询失败时 `!hasRun` 同样
  // 成立，先判 hasRun 就会把「未决 / 失败」冒称成「从未检查过」（operator 预检指出）。
  // 只有推荐与运行历史两条链路都成功落定、且确实没有历史，才允许说「完成检查后统计」。
  // 用 `isError && !data` 而不是只判 isError：带着旧数据重取失败时结论仍然可读，
  // 不该把已有报告一起说成「读取失败」。
  const recommendUnknownNote =
    meta && !canRecommend
      ? '当前引擎未启用推荐能力'
      : (recommendDirectoryNote ??
        (!meta
          ? // meta 未就绪 = 引擎门禁冷启动，查询还没被启用，谈不上「未决」，
            // 沿用三卡统一的加载口径。
            '完成检查后统计'
          : recommendQuery.isPending
            ? '推荐结论尚未就绪'
            : recommendQuery.isError && !recommendQuery.data
              ? '推荐结论读取失败，无法核对'
              : runsQuery.isPending
                ? '运行历史尚未就绪'
                : runsQuery.isError && !runsQuery.data
                  ? '运行历史读取失败，无法核对来源运行'
                  : !recommendQuery.data?.hasRun
                    ? '完成检查后统计'
                    : recommendSource === null
                      ? '未能匹配到本次推荐对应的运行记录'
                      : '该次检查没有可判定节点'))
  // 脚注四态：未知 → 上面那句原因；覆盖完整、无历史残留且有达标节点 →
  // 「通过当前推荐门槛」；其余一律「覆盖口径 · 结论口径」两段披露。
  // 0 个达标绝不能写成「有节点通过门槛」（此前 0 个也输出「通过当前推荐门槛」）。
  const recommendFootnote = (() => {
    if (!hasValidRecommendation || !recommendCoverage) return recommendUnknownNote
    if (
      recommendCoverage.complete &&
      eligibleByScope.removed === 0 &&
      eligibleByScope.current > 0
    ) {
      return '通过当前推荐门槛'
    }
    const coverage = recommendCoverage.complete ? '已覆盖全部当前节点' : recommendCoverage.note
    const verdictParts: string[] = []
    if (eligibleByScope.current === 0) verdictParts.push('无节点通过门槛')
    if (eligibleByScope.removed > 0) {
      verdictParts.push(`另有 ${formatNumber(eligibleByScope.removed)} 个已删除节点曾达标`)
    }
    if (verdictParts.length === 0) verdictParts.push('按已测节点评估')
    return `${coverage} · ${verdictParts.join(' · ')}`
  })()

  // 服务可用矩阵口径：
  // 1) 只按当前节点过滤（已删除节点不混入）；
  // 2) unknown 与缺键不进入分母、不进入均值、不算失败（仅统计 ok / restricted / blocked）；
  // 3) 分母为 0 显示「—」；
  // 4) 明确披露缺证数量（未探测/跳过或该项 unknown/缺键）。
  const serviceMatrix = useMemo(() => {
    const currentNodeIds = new Set((allNodesQuery.data?.items ?? []).map((node) => node.id))
    const currentTotal = currentNodeIds.size
    const currentResults = Object.entries(latestResults ?? {})
      .filter(([nodeId]) => currentNodeIds.has(nodeId))
      .map(([, result]) => result)
    const checkable = currentResults.filter((result) => !result.error)
    const defs = [
      { key: 'google', label: 'Google 全球', pick: (r: (typeof currentResults)[number]) => r.google },
      { key: 'chatgpt', label: 'ChatGPT / Web', pick: (r: (typeof currentResults)[number]) => r.ai?.chatgpt },
      { key: 'claude', label: 'Anthropic Claude', pick: (r: (typeof currentResults)[number]) => r.ai?.claude },
      { key: 'gemini', label: 'Google Gemini', pick: (r: (typeof currentResults)[number]) => r.ai?.gemini },
    ]
    return defs.map((def) => {
      const measured = checkable
        .map((result) => def.pick(result))
        .filter(
          (evidence): evidence is NonNullable<ReturnType<typeof def.pick>> =>
            evidence !== undefined && evidence.status !== 'unknown',
        )
      const ok = measured.filter((evidence) => evidence.status === 'ok').length
      const restricted = measured.filter((evidence) => evidence.status === 'restricted').length
      const blocked = measured.filter((evidence) => evidence.status === 'blocked').length
      const missing = Math.max(0, currentTotal - measured.length)
      const pct = measured.length ? Math.round((ok / measured.length) * 100) : null
      const avgMs = measured.length
        ? Math.round(measured.reduce((sum, e) => sum + e.latencyMs, 0) / measured.length)
        : null
      return { ...def, ok, restricted, blocked, missing, pct, avgMs, measured: measured.length, currentTotal }
    })
  }, [latestResults, allNodesQuery.data])

  // 引导状态变化（完成/跳过/不再提示/恢复自动提示）时入口条立刻跟着变。
  useEffect(() => onGuideChange(setGuideState), [])

  // 「稍后再说」是跳过（skipped），入口条继续保留；
  // 「不再提示」(dismissed) 属于设置页的四态开关，两种语义不再混写。
  const skipGuideFromEntryBar = () => {
    skipGuide()
    setGuideState(readGuideState())
  }

  return (
    <div className="app-page app-page--t13-text">
      <PageHeader
        title="概览"
        description="打开应用先看全局：节点规模、AI 可用性、延迟与推荐结论。所有数字都来自本机真实数据。"
        actions={
          <Button size="sm" onClick={refreshOverviewData} loading={isLoading}>
            刷新数据
          </Button>
        }
      />

      {/* 屏 02：首检引导入口条（未完成入口态）——本机没有任何检查记录且未被手动关闭时出现。 */}
      {counts?.runs === 0 && (guideState === 'unfinished' || guideState === 'skipped') && (
        <FirstRunEntryBar onStart={requestGuideOpen} onSkip={skipGuideFromEntryBar} />
      )}

      {/* 最新体检结果的失效段：部分结论跑在旧参数上。数字卡照常展示（历史不可改写），
          这里只补充一句如实的失效说明与出口；无失效时不渲染，不产生空占位。 */}
      {dataReady && staleCount(latestQuery.data?.configStale) > 0 && (
        <div data-testid="overview-stale-banner">
          <Banner
            tone="warning"
            title={`${formatNumber(staleCount(latestQuery.data?.configStale))} 个节点的检查结果基于旧参数`}
            description="这些节点的参数在最近一次检查之后发生了变化：下方数字仍来自历史快照，不会被改写，也不代表节点故障；到节点管理重新体检后会按当前参数重新评估。"
            actions={
              <Button size="sm" onClick={() => navigate('/nodes')}>
                去节点管理重新体检
              </Button>
            }
          />
        </div>
      )}

      <div className="app-kpi-grid">
        <MetricCard
          label="节点总数"
          value={counts ? formatNumber(counts.nodes) : null}
          unit="个节点"
          footnote={
            latestWithDirectoryNote ??
            // 有结果就出明细：即使可用数为 0，只要跑过（跳过数 > 0）也要把
            // 「跳过 N」如实说出来，不能退回「N 个订阅」把失败现场盖掉。
            (stats.checkableCount || stats.undetected || stats.skipped
              ? `可用 ${formatNumber(stats.ok)} · 异常 ${formatNumber(stats.abnormal)} · 跳过 ${formatNumber(stats.skipped)} · 未检测 ${formatNumber(stats.undetected)}`
              : (counts ? `${formatNumber(counts.subscriptions)} 个订阅` : '尚未读取本机订阅'))
          }
          // 表1：节点总数卡 → 节点管理（清空筛选的预设——全新进入即无筛选）
          onClick={() => navigate('/nodes?ai=')}
          ariaLabel="查看节点管理（清空筛选）"
          data-testid="metric-nodes"
        />
        <MetricCard
          label="AI 全可用节点"
          value={hasValidAiResults ? formatNumber(stats.aiAllOk) : null}
          unit="个"
          footnote={aiFootnote}
          // 表1：AI 全可用卡 → 节点管理并自动带上「AI 全可用」筛选
          onClick={() => navigate('/nodes?ai=AI%20%E5%85%A8%E5%8F%AF%E7%94%A8')}
          ariaLabel="查看节点管理中的 AI 全可用筛选"
          data-testid="metric-ai-all"
        />
        <MetricCard
          label="平均 Google 延迟"
          value={latestDataReady && stats.avgLatency !== null ? formatNumber(stats.avgLatency) : null}
          unit="ms"
          footnote={
            !latestDataReady || stats.p95 === null
              ? // 目录或 latest-results 不可用时延迟也算不出来（样本要按当前节点过滤），
                // 此时同样不能写「完成检查后统计」，那是把查询状态说成数据结论。
                (latestWithDirectoryNote ?? '完成检查后统计')
              : latencyDelta
                ? `${latencyDelta} · P95: ${formatNumber(stats.p95)} ms`
                : `P95: ${formatNumber(stats.p95)} ms${latencyBaselineNote ? ` · ${latencyBaselineNote}` : ''}`
          }
          onClick={() => navigate('/trends')}
          ariaLabel="查看趋势分析"
          data-testid="metric-latency"
        />
        <MetricCard
          label="优质推荐节点"
          value={hasValidRecommendation ? formatNumber(eligibleByScope.current) : null}
          unit="个达标"
          footnote={recommendFootnote}
          onClick={() => navigate('/recommend')}
          ariaLabel="查看节点推荐"
          tone="accent"
          data-testid="metric-eligible"
        />
      </div>

      <div className="app-two-col">
        <Card
          title="近 7 天平均延迟趋势"
          subtitle="按天的全量节点平均延迟（RTT ms）"
        >
          {runsPending ? (
            <p className="app-muted" data-testid="trend-loading" role="status">
              正在加载运行历史…
            </p>
          ) : runsError ? (
            <p className="app-muted" data-testid="trend-error" role="alert">
              运行历史加载失败：{errorMessage(runsQuery.error)}。可用右上角「刷新数据」重试。
            </p>
          ) : !dataReady ? (
            <p className="app-muted" data-testid="trend-disabled">
              {disabledCapabilityText}不可用，暂无法统计近 7 天趋势。
            </p>
          ) : (
            <>
              {trendDays.current ? (
                <p className="app-dev-note">
                  当前 {formatNumber(trendDays.current.avg as number)} ms
                </p>
              ) : null}
              <div className="app-dist" aria-label="近7天平均延迟">
                {trendDays.rows.map((row) => (
                  <div key={row.label} className="app-dist__row" title={`${row.label}：${row.avg === null ? '当日无检查样本' : `${row.avg} ms（${row.samples} 个样本）`}`}>
                    <span className="app-dist__label">{row.label}</span>
                    <span className="app-dist__bar" aria-hidden="true">
                      <span style={{ width: row.avg === null ? '0%' : `${Math.min(100, (row.avg / 600) * 100)}%` }} />
                    </span>
                    <span className="app-dist__count">{row.avg === null ? '—' : `${formatNumber(row.avg)} ms`}</span>
                  </div>
                ))}
              </div>
            </>
          )}
        </Card>
        <Card
          title="地区可用节点分布"
          subtitle="可用节点数前 6 的地区"
        >
          {directoryState === 'loading' || directoryState === 'pending' || (dataReady && latestQuery.isPending) ? (
            <p className="app-muted" data-testid="region-loading" role="status">
              正在加载节点地区与检查结果…
            </p>
          ) : directoryState === 'error' ? (
            <p className="app-muted" data-testid="region-error" role="alert">
              节点目录读取失败：{errorMessage(allNodesQuery.error)}。可用右上角「刷新数据」重试。
            </p>
          ) : latestError ? (
            <p className="app-muted" data-testid="region-error" role="alert">
              检查结果加载失败：{errorMessage(latestQuery.error)}。可用右上角「刷新数据」重试。
            </p>
          ) : directoryState === 'disabled' ? (
            <p className="app-muted" data-testid="region-disabled">
              {disabledCapabilityText}不可用，暂无法统计地区分布。
            </p>
          ) : (
            <>
              {regionRows.rows.length === 0 ? (
                <p className="app-dev-note">「—」还没有可归属地区的检查结果。</p>
              ) : (
                <div className="app-dist" aria-label="地区可用节点分布">
                  {regionRows.rows.map((row) => {
                    const max = Math.max(...regionRows.rows.map((item) => item.ok), 1)
                    return (
                      <div key={row.code} className="app-dist__row" title={`${row.label}：${row.ok}/${row.total} 可用`}>
                        <span className="app-dist__label">{row.label}</span>
                        <span className="app-dist__bar" aria-hidden="true">
                          <span style={{ width: `${(row.ok / max) * 100}%` }} />
                        </span>
                        <span className="app-dist__count">
                          {formatNumber(row.ok)}/{formatNumber(row.total)}
                        </span>
                      </div>
                    )
                  })}
                </div>
              )}
              <p className="app-dev-note">
                {regionRows.rate === null
                  ? '离岸骨干链路接入率需先完成检查'
                  : `离岸骨干链路接入率 ${regionRows.rate}%（可用 ${formatNumber(regionRows.reachable)} ÷ 节点总数 ${formatNumber(totalNodes)}）`}
              </p>
            </>
          )}
        </Card>
      </div>

      <div className="app-two-col">
        <Card
          title="Google 与 AI 服务可用矩阵"
          subtitle="Google / ChatGPT / Claude / Gemini"
          actions={
            <Button size="sm" variant="ghost" onClick={refreshOverviewData}>
              刷新
            </Button>
          }
        >
          {latestPending || directoryState === 'pending' ? (
            <p className="app-muted" data-testid="matrix-loading" role="status">
              正在加载检查结果…
            </p>
          ) : latestError ? (
            <p className="app-muted" data-testid="matrix-error" role="alert">
              检查结果加载失败：{errorMessage(latestQuery.error)}。可用右上角「刷新数据」重试。
            </p>
          ) : directoryState === 'error' ? (
            <p className="app-muted" data-testid="matrix-error" role="alert">
              节点目录读取失败：{errorMessage(allNodesQuery.error)}。可用右上角「刷新数据」重试。
            </p>
          ) : directoryState === 'disabled' ? (
            <p className="app-muted" data-testid="matrix-disabled">
              {disabledCapabilityText}不可用，暂无法统计服务矩阵。
            </p>
          ) : stats.total === 0 ? (
            <EmptyState
              compact
              icon={<IconGlobe size={22} />}
              title="还没有检查结果"
              description="完成一次检查后，这里会显示四项服务的可用率、均值延迟与受限/缺证情况。"
              actions={
                <Button size="sm" onClick={() => navigate('/runs')}>
                  查看检查任务
                </Button>
              }
            />
          ) : (
            <div className="app-matrix">
              {serviceMatrix.map((service) => (
                <div key={service.key} className="app-avail-row" data-testid={`matrix-${service.key}`}>
                  <span className="app-avail-row__name">{service.label}</span>
                  <span className="app-avail-row__bar" aria-hidden="true">
                    <span style={{ width: `${service.pct ?? 0}%` }} />
                  </span>
                  <span className="app-avail-row__pct">
                    {service.pct === null ? '—' : `${service.pct}%`}
                  </span>
                  <span className="app-kpi__footnote">
                    {service.measured === 0
                      ? '未测（缺证）'
                      : service.pct !== null && service.pct >= 90 && service.missing === 0
                        ? '稳定'
                        : `受限 ${formatNumber(service.restricted)}`}
                    {service.measured > 0 && service.missing > 0
                      ? ` · 缺证 ${formatNumber(service.missing)}`
                      : ''}
                    {service.avgMs !== null ? ` · 均 ${formatNumber(service.avgMs)} ms` : ''}
                  </span>
                </div>
              ))}
            </div>
          )}
        </Card>

        <Card
          title="本地引擎"
          subtitle="Go sidecar · 仅监听 127.0.0.1"
          actions={
            <Button size="sm" variant="ghost" onClick={refresh}>
              刷新状态
            </Button>
          }
        >
          <dl className="app-facts">
            <dt>状态</dt>
            <dd>{ENGINE_TEXT[status]}</dd>
            <dt>引擎版本</dt>
            <dd className="mono">{meta?.version ?? '—'}</dd>
            <dt>平台</dt>
            <dd className="mono">
              {meta ? `${meta.platform}/${meta.arch}` : (config?.platform ?? '—')}
            </dd>
            <dt>运行时长</dt>
            <dd className="mono">{formatUptime(meta?.uptimeMs)}</dd>
            <dt>启动时间</dt>
            <dd className="mono">{formatDateTime(meta?.startedAt)}</dd>
            <dt>数据目录</dt>
            <dd className="mono">{meta?.runtime.dataDir ?? '—'}</dd>
            <dt>节点并发</dt>
            <dd className="mono">{meta?.runtime.maxNodeConcurrency ?? '—'}</dd>
          </dl>
          {error && <p className="app-muted">{error}</p>}
          <hr className="app-divider" />
          <p className="app-dev-note">
            当前能力边界：订阅导入与节点管理、检查执行与单次报告、真实历史趋势、评分推荐与配置导出均已接入；ASN / 运营方 / NAT 等画像维度暂无采集来源，界面如实显示「—」。
          </p>
        </Card>
      </div>

      <div className="app-two-col app-two-col--even">
        <Card
          title="推荐节点 Top 3"
          subtitle="按当前门槛筛出的综合分前三"
          actions={
            <Button size="sm" variant="ghost" onClick={() => navigate('/recommend')}>
              查看完整列表
            </Button>
          }
        >
          {recommendPending ? (
            <p className="app-muted" data-testid="top3-loading" role="status">
              正在加载推荐结果…
            </p>
          ) : recommendQuery.isError && !recommendQuery.data ? (
            <p className="app-muted" data-testid="top3-error" role="alert">
              推荐结果加载失败：{errorMessage(recommendQuery.error)}。可点右上角「刷新数据」重试。
            </p>
          ) : meta && !canRecommend ? (
            <p className="app-muted" data-testid="top3-disabled">
              当前引擎未启用推荐能力，暂无 Top 3 推荐。
            </p>
          ) : top3.length === 0 ? (
            <EmptyState
              compact
              icon={<IconRecommend size={22} />}
              title="还没有推荐结果"
              description="完成一次检查并通过门槛后，这里会显示 Top 3 与四维评分拆解。"
              actions={
                <Button size="sm" onClick={() => navigate('/recommend')}>
                  打开节点推荐
                </Button>
              }
            />
          ) : (
            <ol className="app-top3" aria-label="推荐节点前三">
              {top3.map((candidate, index) => (
                <li key={candidate.nodeId}>
                  <span className="app-tag">{index + 1}</span>
                  <span>{candidate.nodeName}</span>
                  <span className="mono app-muted">
                    {candidate.exitIp ?? '—'} ·{' '}
                    {candidate.protocol.toUpperCase()}
                  </span>
                  <span className="mono">
                    综合 {formatNumber(Math.round(candidate.ai.score + candidate.latency.score + candidate.purityDimension.score + candidate.speed.score))}
                    {' · '}
                    {formatNumber(candidate.latencyMs)} ms
                  </span>
                </li>
              ))}
            </ol>
          )}
        </Card>

        <Card
          title="最近检查运行记录"
          subtitle="最近三次检查的通过率与耗时"
          actions={
            <Button size="sm" variant="ghost" onClick={() => navigate('/runs')}>
              全部任务
            </Button>
          }
        >
          {runsPending ? (
            <p className="app-muted" data-testid="recent-runs-loading" role="status">
              正在加载运行记录…
            </p>
          ) : runsError ? (
            <p className="app-muted" data-testid="recent-runs-error" role="alert">
              运行记录加载失败：{errorMessage(runsQuery.error)}。可点右上角「刷新数据」重试。
            </p>
          ) : !dataReady ? (
            <p className="app-muted" data-testid="recent-runs-disabled">
              {disabledCapabilityText}不可用，暂无法获取运行记录。
            </p>
          ) : recentRuns.length === 0 ? (
            <EmptyState
              compact
              title="还没有检查记录"
              description="检查任务完成后，这里会列出最近三次的运行摘要。"
              actions={<StatusBadge status="skipped" label="等待首次检查" />}
            />
          ) : (
            <div className="app-table" role="table" aria-label="最近检查运行记录">
              {recentRuns.map((run) => (
                <div
                  key={run.id}
                  role="row"
                  tabIndex={0}
                  className="app-table__row app-table__row--clickable"
                  onClick={() => navigate('/runs')}
                  onKeyDown={(event) => {
                    if (event.key === 'Enter') navigate('/runs')
                  }}
                >
                  <span role="cell" className="mono app-cell-ellipsis">
                    {run.id}
                  </span>
                  <span role="cell">{triggerText(run.trigger)}</span>
                  <span role="cell">
                    通过率 {passRateOf(run).label}
                  </span>
                  <span role="cell">{formatDuration(durationMsOf(run))}</span>
                  <span role="cell">详情</span>
                </div>
              ))}
            </div>
          )}
        </Card>
      </div>
    </div>
  )
}


/** 表2：触发方式转译（旧任务如实「—」）。 */
function triggerText(trigger: string | undefined): string {
  switch (trigger) {
    case 'manual':
      return '手动发起'
    case 'schedule':
      return '定时任务'
    case 'subscription-auto-check':
      return '订阅关联体检'
  }
  return '—'
}

function durationMsOf(run: { startedAt: string; finishedAt?: string }): number | undefined {
  const start = Date.parse(run.startedAt)
  if (!Number.isFinite(start)) return undefined
  const end = run.finishedAt ? Date.parse(run.finishedAt) : Date.now()
  return Math.max(0, end - start)
}


/** 表2 地区规范名称：中国香港 / 中国台湾按规范展示，其余原样。 */
function regionLabel(code: string): string {
  if (code === 'HK') return '中国香港'
  if (code === 'TW') return '中国台湾'
  return code
}
