import { useMemo, useState } from 'react'
import { useNavigate, useSearchParams } from 'react-router-dom'
import {
  Banner,
  Button,
  Card,
  EmptyState,
  IconRecommend,
  PageHeader,
  StatusBadge,
} from '@ipcheck/ui'
import type { RecommendationCandidate, RecommendationDimension } from '@ipcheck/contracts'
import { DEFAULT_THRESHOLDS } from '@ipcheck/contracts'
import { useEngine } from '../api/engine-context'
import { useRecommendations } from '../api/m4'
import { createRun } from '../api/runs'
import { errorMessage } from '../api/client'
import { PurityBreakdown } from '../components/purity-breakdown'
import { CHECKS_UNAVAILABLE_HINT } from '../components/checks-gate'
import { staleFor, staleMessage } from '../lib/config-stale'
import { normalizePurityScore, purityScoreText } from '../lib/purity'

/**
 * 节点推荐（Stitch 屏 22，PRD 5.1.5）。
 *
 * 三条展示纪律：
 *  1. 只渲染引擎算出来的真实结论；没跑过检查就给「还没跑过检查」空态；
 *  2. 每个分数都带拆解（四维分值 + 一句话解释），不做黑箱综合分；
 *  3. 未入选的节点也列出来，并给出未通过门槛的具体原因。
 */
export function RecommendPage() {
  const navigate = useNavigate()
  const [searchParams] = useSearchParams()
  const { meta, hasCapability } = useEngine()
  const recommendReady = hasCapability('recommendations')
  const checksReady = hasCapability('checks')
  const { data, isLoading, isError, error, refetch } = useRecommendations(recommendReady)

  const thresholds = data?.report.thresholds ?? meta?.thresholds ?? DEFAULT_THRESHOLDS
  const report = data?.report
  const candidates = useMemo(() => report?.candidates ?? [], [report])
  const nonCandidates = useMemo(() => report?.nonCandidates ?? [], [report])
  const top3 = useMemo(() => candidates.slice(0, 3), [candidates])

  // 配置修订失效段（契约可选：历史 mock/夹具缺省视为空）：出现在这里的节点，
  // 其推荐基于旧参数——推荐本身照旧展示（历史不可改写），但必须标注「需重新体检」，
  // 不把旧推荐伪装成当前参数下的有效结论，也不把过期当节点故障。
  const staleById = useMemo(() => data?.configStale ?? {}, [data])
  const staleAffected = useMemo(
    () => [...candidates, ...nonCandidates].filter((item) => staleFor(staleById, item.nodeId)),
    [candidates, nonCandidates, staleById],
  )

  // 过期推荐的直接出口：对受影响节点逐个发起 AI + 纯净度检查；完成后
  // configStale 随新结果清空，标注与横幅由同一份数据驱动自动消失。
  const [staleBusyId, setStaleBusyId] = useState<string | null>(null)
  const [staleError, setStaleError] = useState<string | null>(null)
  const recheckCandidate = async (candidate: RecommendationCandidate) => {
    if (!checksReady || staleBusyId) return
    setStaleBusyId(candidate.nodeId)
    setStaleError(null)
    try {
      await createRun({
        nodeIds: [candidate.nodeId],
        scope: { kind: 'manual', nodeIds: [candidate.nodeId] },
        checkItems: ['ai', 'purity'],
      })
      navigate('/runs')
    } catch (requestError) {
      setStaleError(errorMessage(requestError))
    } finally {
      setStaleBusyId(null)
    }
  }

  const focusNode = searchParams.get('node')
  const highlighted = useMemo(
    () => (focusNode ? candidates.find((item) => item.nodeId === focusNode) : undefined),
    [focusNode, candidates],
  )

  const exportNode = (candidate: RecommendationCandidate) => {
    navigate(`/export?nodes=${encodeURIComponent(candidate.nodeId)}`)
  }

  return (
    <div className="app-page app-page--t14-text">
      <PageHeader
        title="节点推荐"
        actions={
          <Button size="sm" onClick={() => navigate('/settings/scoring')}>
            调整门槛
          </Button>
        }
      />

      <p
        className="app-threshold-bar"
        title="修改门槛或检查项后，推荐结果会在下次检查完成时自动刷新；速度未测时该维度权重按比例回填（没测 ≠ 不合格）。"
      >
        <span className="app-threshold-bar__label">当前门槛</span>
        <span>
          AI 可用 ≥ {thresholds.aiMinAvailable}/{thresholds.aiTotal}
        </span>
        <span>Google 延迟 ≤ {thresholds.maxLatencyMs} ms</span>
        <span>纯净分 ≥ {thresholds.minPurity}</span>
        <span>速度 ≥ {thresholds.minSpeedMbps} Mbps</span>
      </p>

      {staleError && <Banner tone="danger" title="重新体检发起失败" description={staleError} />}

      {/* 配置修订失效提示（推荐视图）：横幅只统计本页出现的受影响节点；
          无受影响节点时不渲染，不产生空占位。 */}
      {!isLoading && !isError && data?.hasRun && staleAffected.length > 0 && (
        <div data-testid="recommend-stale-banner">
          <Banner
            tone="warning"
            title={`${staleAffected.length} 个节点的推荐基于旧参数`}
            description="这些节点的参数在这次检查之后发生了变化：推荐结论只反映当时的历史快照，不会被改写，也不代表节点故障；重新体检完成后，推荐会按当前参数重新评估。"
          />
        </div>
      )}

      {!recommendReady && (
        <Banner
          tone="warning"
          title="推荐能力尚未就绪"
          description="引擎当前上报 recommendations=false（检查队列或本地数据库未就绪）。本页只显示真实空态。"
        />
      )}

      {isLoading && (
        <Card title="正在读取最近一次检查">
          <p className="app-muted">加载中…</p>
        </Card>
      )}

      {isError && (
        <Banner
          tone="danger"
          title="推荐结论读取失败"
          description={error instanceof Error ? error.message : '请稍后重试'}
          actions={
            <Button size="sm" onClick={() => void refetch()}>
              重试
            </Button>
          }
        />
      )}

      {!isLoading && !isError && data && !data.hasRun && (
        <Card title="推荐 Top 3">
          <EmptyState
            icon={<IconRecommend size={22} />}
            title="还没跑过检查"
            description="完成一次检查后，这里会按当前门槛筛出可推荐节点，并给出 AI、延迟、纯净度、速度四维评分拆解。"
            actions={
              <Button variant="primary" onClick={() => navigate('/runs')}>
                去发起第一次检查
              </Button>
            }
          />
        </Card>
      )}

      {!isLoading && !isError && data?.hasRun && candidates.length === 0 && (
        <Card title="推荐 Top 3">
          <EmptyState
            title="当前门槛下没有可用节点"
            description="没有节点同时满足今天的门槛。可以放宽门槛，也可以先看全部节点的原始判定。"
            actions={
              <>
                <Button variant="primary" onClick={() => navigate('/settings/scoring')}>
                  放宽门槛
                </Button>
                <Button variant="ghost" onClick={() => navigate('/nodes')}>
                  查看全部节点
                </Button>
              </>
            }
          />
        </Card>
      )}

      {!isLoading && !isError && data?.hasRun && candidates.length > 0 && (
        <>
          <div className="app-recommend-grid app-card-grid">
            {top3.map((candidate) => (
              <Card
                key={candidate.nodeId}
                className={highlighted?.nodeId === candidate.nodeId ? 'is-highlighted' : undefined}
                title={`#${candidate.rank} ${candidate.nodeName}`}
                subtitle={`${candidate.exitIp ?? '出口 IP 未采到'} · ${candidate.protocol.toUpperCase()}`}
                actions={
                  <span className="app-score">
                    {candidate.total.toFixed(1)}
                    <small>分</small>
                  </span>
                }
              >
                <DimensionBars candidate={candidate} />
                <div className="app-chip-row">
                  <StatusBadge status="ok" label={`AI ${candidate.ai.detail.replace('AI 全通 ', '')}`} />
                  <span className="app-tag">延迟 {candidate.latencyMs} ms</span>
                  <span className="app-tag">
                    纯净分 {purityScoreText(normalizePurityScore(candidate.purity))}
                  </span>
                  <span className="app-tag">
                    {candidate.speed.measured && candidate.mbps !== undefined
                      ? `${candidate.mbps} Mbps`
                      : '未测速'}
                  </span>
                </div>
                {normalizePurityScore(candidate.purity).limited && (
                  <p className="app-muted app-note-inline">
                    纯净分为有限口径：未测量维度只可能扣分、不会加分，分数与评级都是上限。
                  </p>
                )}
                <details className="app-fold">
                  <summary>纯净度评分明细</summary>
                  <PurityBreakdown
                    purity={candidate.purity}
                    label={`${candidate.nodeName} 纯净度评分`}
                  />
                </details>
                {staleFor(staleById, candidate.nodeId) && (
                  <p
                    className="app-note-inline app-note-inline--warn"
                    role="status"
                    data-testid={`recommend-stale-note-${candidate.nodeId}`}
                  >
                    {staleMessage(staleFor(staleById, candidate.nodeId))}（推荐基于历史快照，不会被改写）
                  </p>
                )}
                <div className="app-row app-recommend-actions">
                  <Button size="sm" variant="primary" onClick={() => exportNode(candidate)}>
                    导出此节点配置
                  </Button>
                  {staleFor(staleById, candidate.nodeId) && (
                    <Button
                      size="sm"
                      disabled={!checksReady || staleBusyId !== null}
                      title={checksReady ? '按当前参数重新检查该节点' : CHECKS_UNAVAILABLE_HINT}
                      onClick={() => void recheckCandidate(candidate)}
                    >
                      {staleBusyId === candidate.nodeId ? '正在发起…' : '重新体检'}
                    </Button>
                  )}
                </div>
              </Card>
            ))}
          </div>

          <Card
            title="全部候选"
            meta={`${candidates.length} 个节点通过门槛 · 评估 ${data.report.evaluated} 个`}
          >
            <div className="app-table app-table--recommend" role="table" aria-label="全部候选">
              <div className="app-table__head" role="row">
                <span role="columnheader">排名</span>
                <span role="columnheader">节点</span>
                <span role="columnheader">AI</span>
                <span role="columnheader">延迟</span>
                <span role="columnheader">纯净分</span>
                <span role="columnheader">速度</span>
                <span role="columnheader">综合分</span>
                <span role="columnheader">操作</span>
              </div>
              {candidates.map((candidate) => (
                <div className="app-table__row" role="row" key={candidate.nodeId}>
                  <span role="cell" className="mono">
                    #{candidate.rank}
                  </span>
                  <span role="cell">
                    {candidate.nodeName}
                    {staleFor(staleById, candidate.nodeId) && (
                      <span
                        className="app-tag is-warn"
                        title={staleMessage(staleFor(staleById, candidate.nodeId)) ?? undefined}
                        data-testid={`recommend-stale-${candidate.nodeId}`}
                      >
                        需重新体检
                      </span>
                    )}
                    <span className="app-muted"> · {candidate.exitIp ?? '—'}</span>
                  </span>
                  <span role="cell">{candidate.ai.detail.replace('AI 全通 ', '')}</span>
                  <span role="cell" className="mono">
                    {candidate.latencyMs} ms
                  </span>
                  <span role="cell" className="mono">
                    {purityScoreText(normalizePurityScore(candidate.purity))}
                  </span>
                  <span role="cell" className="mono">
                    {candidate.speed.measured && candidate.mbps !== undefined
                      ? `${candidate.mbps} Mbps`
                      : '未测'}
                  </span>
                  <span role="cell" className="mono">
                    {candidate.total.toFixed(1)}
                  </span>
                  <span role="cell">
                    <Button size="sm" variant="ghost" onClick={() => exportNode(candidate)}>
                      导出
                    </Button>
                  </span>
                </div>
              ))}
            </div>
          </Card>
        </>
      )}

      {/* 未入选原因与候选数量无关：零候选时恰恰最需要看到「为什么全被淘汰」。 */}
      {!isLoading && !isError && data?.hasRun && nonCandidates.length > 0 && (
        <Card title="未入选节点">
          <ul className="app-reason-list">
            {nonCandidates.map((candidate) => (
              <li key={candidate.nodeId}>
                <strong>{candidate.nodeName}</strong>
                {staleFor(staleById, candidate.nodeId) && (
                  <span
                    className="app-tag is-warn"
                    title={staleMessage(staleFor(staleById, candidate.nodeId)) ?? undefined}
                    data-testid={`recommend-stale-${candidate.nodeId}`}
                  >
                    需重新体检
                  </span>
                )}
                <span className="app-muted">（综合分 {candidate.total.toFixed(1)}）</span>
                <ul>
                  {(candidate.reasons ?? []).map((reason) => (
                    <li key={reason}>{reason}</li>
                  ))}
                </ul>
              </li>
            ))}
          </ul>
        </Card>
      )}
    </div>
  )
}

/** 四维评分拆解：分条 + 一句话解释（屏幕阅读器也能读到）。 */
function DimensionBars({ candidate }: { candidate: RecommendationCandidate }) {
  const dimensions: RecommendationDimension[] = [
    candidate.ai,
    candidate.latency,
    candidate.purityDimension,
    candidate.speed,
  ]
  return (
    <div className="app-dimension-list" role="list" aria-label={`${candidate.nodeName} 评分拆解`}>
      {dimensions.map((dimension) => {
        const ratio = dimension.max > 0 ? Math.min(1, dimension.score / dimension.max) : 0
        return (
          <div className="app-dimension" role="listitem" key={dimension.key}>
            <span className="app-dimension__label">{dimension.label}</span>
            <span className="app-dimension__track" aria-hidden="true">
              <span
                className="app-dimension__fill"
                data-health={ratio >= 0.8 ? 'good' : ratio >= 0.5 ? 'fair' : 'poor'}
                style={{ width: `${Math.round(ratio * 100)}%` }}
              />
            </span>
            <span className="app-dimension__score mono">
              {dimension.score.toFixed(1)}/{dimension.max}
            </span>
            <span className="app-dimension__detail">{dimension.detail}</span>
          </div>
        )
      })}
    </div>
  )
}
