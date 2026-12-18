import { useEffect, useMemo, useRef, useState } from 'react'
import type { KeyboardEvent as ReactKeyboardEvent } from 'react'
import { createPortal } from 'react-dom'
import { useQuery } from '@tanstack/react-query'
import { Button, IconClose, SegmentedControl, cx } from '@ipcheck/ui'
import { PROTOCOL_LABELS } from '@ipcheck/contracts'
import type { ConfigStale, ProxyNode, PurityScore, RunNodeResult } from '@ipcheck/contracts'
import { formatDateTime } from '../lib/format'
import { getNodeExitHistory } from '../api/runs'
import { PurityBreakdown } from './purity-breakdown'
import { CHECKS_UNAVAILABLE_HINT, CHECKS_UNAVAILABLE_NOTICE } from './checks-gate'
import { ConfigStaleHint } from './config-stale-hint'
import { needsRefreshHint } from '../lib/config-stale'
import { latencyText, serviceState, speedText, streamingText } from '../lib/node-result'
import { useModalLayer } from '../app/modal-layers'

/**
 * 节点详情抽屉（Word 5.1.2（1）图15-18，表8/表9）。
 *
 * 四个 Tab：服务状态（表8）/ 纯净度（表9）/ 延迟趋势（图17）/ 原始节点（图18）。
 * 未知值一律显示「—」或「本次未检查」：没有证据就不写结论。
 * 抽屉是受控面板：Esc 关闭、Tab 键在页签间移动（左右方向键 + Home/End）。
 */

const TABS = [
  { key: 'services', label: '服务状态' },
  { key: 'purity', label: '纯净度' },
  { key: 'latency', label: '延迟趋势' },
  { key: 'raw', label: '原始节点' },
] as const

const LATENCY_RANGES = [
  { value: '7', label: '7 天' },
  { value: '14', label: '14 天' },
  { value: '30', label: '30 天' },
] as const

type TabKey = (typeof TABS)[number]['key']

export interface NodeDetailDrawerProps {
  node: ProxyNode
  latest: RunNodeResult | undefined
  /** 推荐报告里该节点的纯净分（含六维拆解）；没有就是未检测。 */
  purity: PurityScore | undefined
  /** 该节点历次检查的 Google 延迟（按时间正序），用于趋势 Tab。 */
  latencyHistory: Array<{ at: string; ms: number }>
  subscriptionName: string
  /** 引擎 checks 能力：false 时「重新检查」必须禁用并说明原因（只读内容不受影响）。 */
  checksReady: boolean
  /** 该节点最新结果的配置修订失效记录；缺省表示没有过期状态，不显示提示。 */
  configStale?: ConfigStale
  /** F2 重新检查错误：非空时在抽屉内显示，确保可见且 AX 可访问，不依赖 inert 背景。 */
  recheckError?: string
  /** F2 重新检查未知结果：true 时显示诚实提示，不声称失败或取消，禁止隐式重试。 */
  recheckUnknown?: boolean
  /** F2 重新检查忙碌：true 时按钮禁用并显示加载状态。 */
  recheckBusy?: boolean
  onNavigateToRuns?: () => void
  onClose: () => void
  onRecheck: () => void
}

interface FactRowProps {
  label: string
  value: string
  tone?: 'ok' | 'warn' | 'bad' | 'muted'
  mono?: boolean
}

function FactRow({ label, value, tone = 'muted', mono }: FactRowProps) {
  return (
    <div className="app-fact-row" data-testid={`fact-${label}`}>
      <span className="app-fact-row__label">{label}</span>
      <span className={cx('app-fact-row__value', mono && 'mono', `is-${tone}`)}>{value}</span>
    </div>
  )
}

function stateTone(state: string): 'ok' | 'warn' | 'bad' | 'muted' {
  if (state === '可用') return 'ok'
  if (state === '区域受限' || state === '风控') return 'warn'
  if (state === '本次未检查' || state === '已跳过') return 'muted'
  return 'bad'
}

export function NodeDetailDrawer({
  node,
  latest,
  purity,
  latencyHistory,
  subscriptionName,
  checksReady,
  configStale,
  recheckError,
  recheckUnknown,
  recheckBusy,
  onNavigateToRuns,
  onClose,
  onRecheck,
}: NodeDetailDrawerProps) {
  const [tab, setTab] = useState<TabKey>('services')
  /** 延迟趋势 Tab 的时间窗口（天）；默认 7 天，与趋势页口径一致。 */
  const [latencyRange, setLatencyRange] = useState('7')
  const closeRef = useRef<HTMLButtonElement>(null)
  const tablistRef = useRef<HTMLDivElement>(null)
  const panelRef = useRef<HTMLElement>(null)
  const backdropRef = useRef<HTMLDivElement>(null)

  // F2 modal accessibility: 抽屉是模态层登记表里的一层。背景的 inert / aria-hidden 由壳层
  // 统一持有（只要还有任一层打开就保持），抽屉自己不往壳层的背景区域写 inert。
  // 抽屉只负责自己这一层：打开时聚焦关闭按钮，并保证回焦的兜底目标可聚焦。
  const layer = useModalLayer(true)

  useEffect(() => {
    const mainContent = document.getElementById('main-content')
    // 触发按钮消失时的回焦兜底：「跳到主要内容」的落点，让它可以被程序聚焦。
    if (mainContent && mainContent.getAttribute('tabindex') === null) {
      mainContent.setAttribute('tabindex', '-1')
    }
    closeRef.current?.focus()
  }, [])

  // 被更高的模态层压住后回到栈顶：焦点原在刚关闭的那一层里，接回本层的关闭按钮。
  const wasCovered = useRef(false)
  useEffect(() => {
    if (layer.covered) {
      wasCovered.current = true
    } else if (wasCovered.current) {
      wasCovered.current = false
      closeRef.current?.focus()
    }
  }, [layer.covered])

  // F2 Tab trap: 循环焦点于抽屉内所有可聚焦元素。
  useEffect(() => {
    const panel = panelRef.current
    if (!panel) return

    const onKeyDown = (event: KeyboardEvent) => {
      // 只有栈顶的模态层处理键盘：被压住时不响应 Esc，也不把 Tab 拉回自己。
      if (!layer.isTop) return
      if (event.key === 'Escape') {
        event.stopPropagation()
        onClose()
        return
      }

      if (event.key !== 'Tab') return

      // 获取所有实际可 Tab 的元素：排除 disabled 和 tabindex="-1"
      const candidates = Array.from<HTMLElement>(
        panel.querySelectorAll(
          'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]',
        ),
      )
      // 过滤掉 tabindex="-1" 的元素（包括 ARIA tabs roving tabindex）
      const focusable = candidates.filter((el) => {
        const tabIndex = el.getAttribute('tabindex')
        return tabIndex !== '-1'
      })
      if (focusable.length === 0) return

      const first = focusable[0]
      const last = focusable[focusable.length - 1]
      const active = document.activeElement

      if (event.shiftKey) {
        // Shift+Tab: 第一个元素跳到最后一个
        if (active === first || !focusable.includes(active as HTMLElement)) {
          event.preventDefault()
          last?.focus()
        }
      } else {
        // Tab: 最后一个元素跳回第一个
        if (active === last || !focusable.includes(active as HTMLElement)) {
          event.preventDefault()
          first?.focus()
        }
      }
    }

    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [layer.isTop, onClose])

  const skipped = Boolean(latest?.error)
  const streaming = latest?.streaming
  // 表6 五行之「最近检查时间」：出口历史的 current.checkedAt（真实落库时间）
  const exitHistoryQuery = useQuery({
    queryKey: ['catalog', 'node-exit-history', node.id],
    queryFn: ({ signal }) => getNodeExitHistory(node.id, signal),
    enabled: Boolean(node.id),
    retry: 0,
    refetchOnWindowFocus: false,
  })
  const lastCheckedAt = exitHistoryQuery.data?.current?.checkedAt

  // 延迟趋势窗口过滤：与趋势页同口径（今天 0 点往前推 N 天），不补点。
  const rangedLatencyHistory = useMemo(() => {
    const cutoff = new Date()
    cutoff.setDate(cutoff.getDate() - Number(latencyRange))
    cutoff.setHours(0, 0, 0, 0)
    return latencyHistory.filter((point) => new Date(point.at) >= cutoff)
  }, [latencyHistory, latencyRange])

  const maxLatency = useMemo(
    () => Math.max(1, ...rangedLatencyHistory.map((point) => point.ms)),
    [rangedLatencyHistory],
  )

  // 延迟抖动：窗口内历次 Google 探针的最大最小差（真实测量口径，不是估算）。
  const jitter = useMemo(() => {
    if (rangedLatencyHistory.length < 2) return null
    const values = rangedLatencyHistory.map((point) => point.ms)
    const min = Math.min(...values)
    const max = Math.max(...values)
    return { min, max, span: max - min }
  }, [rangedLatencyHistory])

  const onTablistKeyDown = (event: ReactKeyboardEvent) => {
    const index = TABS.findIndex((item) => item.key === tab)
    let next = -1
    if (event.key === 'ArrowRight') next = (index + 1) % TABS.length
    else if (event.key === 'ArrowLeft') next = (index - 1 + TABS.length) % TABS.length
    else if (event.key === 'Home') next = 0
    else if (event.key === 'End') next = TABS.length - 1
    if (next >= 0) {
      event.preventDefault()
      const target = TABS[next]
      if (!target) return
      setTab(target.key)
      const buttons = tablistRef.current?.querySelectorAll<HTMLButtonElement>('[role="tab"]')
      buttons?.[next]?.focus()
    }
  }

  return createPortal(
    // 被更高的模态层压住时整层 inert 并对辅助技术隐藏（连同遮罩），回到栈顶时恢复。
    <div
      className="app-drawer"
      role="presentation"
      {...(layer.covered ? { inert: true, 'aria-hidden': true } : {})}
    >
      <div ref={backdropRef} className="app-drawer__backdrop" onClick={onClose} />
      <aside
        ref={panelRef}
        className="app-drawer__panel"
        role="dialog"
        aria-modal="true"
        aria-label={`节点详情：${node.name}`}
        data-testid="node-detail-drawer"
      >
        <header className="app-drawer__head">
          <div>
            <h2 className="app-drawer__title">
              {node.region ? `${flagOf(node.region)} ` : ''}
              {node.name}
            </h2>
            <p className="app-drawer__subtitle">
              {PROTOCOL_LABELS[node.protocol] ?? node.protocol} · {node.host}:{node.port}
              {latest?.recalculated ? ' · 本次结论来自离线重算缓存' : ''}
            </p>
            {/* Qoder v2：标题下五行——出口IP（漂移标注）/接入点/地区/所属订阅/最近检查时间；
                缺失信息明确显示「—」。 */}
            <dl className="app-facts app-drawer__identity" data-testid="drawer-identity">
              <dt>出口 IP</dt>
              <dd className="mono">
                {latest?.exitIp?.ip ?? '—'}
                {latest?.drift && (
                  <span className={latest.drift.changed ? 'app-tag app-tag--drift' : 'app-tag'}>
                    {latest.drift.changed ? '漂移' : '一致'}
                  </span>
                )}
              </dd>
              <dt>接入点</dt>
              <dd className="mono">
                {node.host}:{node.port}
              </dd>
              <dt>地区</dt>
              <dd>{node.region || '—'}</dd>
              <dt>所属订阅</dt>
              <dd>{subscriptionName || '—'}</dd>
              <dt>最近检查时间</dt>
              <dd>{lastCheckedAt ? formatDateTime(lastCheckedAt) : '—'}</dd>
            </dl>
          </div>
          {recheckBusy && (
            <div
              role="status"
              aria-live="polite"
              className="node-detail-recheck-status"
            >
              正在提交检查请求…
            </div>
          )}
          {recheckUnknown && (
            <>
              <div
                role="alert"
                className="node-detail-recheck-unknown"
              >
                未能确认任务是否创建，请先查看检查记录；再次提交可能产生重复任务。
              </div>
              {onNavigateToRuns && (
                <button type="button" className="app-link-button node-detail-recheck-action" onClick={onNavigateToRuns}>
                  查看检查记录
                </button>
              )}
            </>
          )}
          {recheckError && (
            <div role="alert" className="node-detail-recheck-error">
              {recheckError}
            </div>
          )}
          <div className="app-row">
            <Button
              size="sm"
              onClick={onRecheck}
              disabled={!checksReady || recheckBusy || recheckUnknown}
              aria-busy={recheckBusy}
              title={
                recheckUnknown
                  ? '无法确认结果，请先查看检查记录'
                  : checksReady
                    ? '对该节点发起一次检查'
                    : CHECKS_UNAVAILABLE_HINT
              }
            >
              {recheckBusy ? '检查中...' : '重新检查'}
            </Button>
            <button
              ref={closeRef}
              type="button"
              className="app-icon-button"
              aria-label="关闭节点详情"
              onClick={onClose}
            >
              <IconClose size={14} />
            </button>
          </div>
        </header>

        <div
          ref={tablistRef}
          className="app-drawer__tabs"
          role="tablist"
          aria-label="节点详情页签"
          onKeyDown={onTablistKeyDown}
        >
          {TABS.map((item) => (
            <button
              key={item.key}
              type="button"
              role="tab"
              id={`node-drawer-tab-${item.key}`}
              aria-selected={tab === item.key}
              aria-controls={`node-drawer-panel-${item.key}`}
              tabIndex={tab === item.key ? 0 : -1}
              className={cx('app-drawer__tab', tab === item.key && 'is-active')}
              onClick={() => setTab(item.key)}
            >
              {item.label}
            </button>
          ))}
        </div>

        <div className="app-drawer__body">
          {/* 禁用的控件在部分平台不弹 title：原因必须在抽屉里可见。 */}
          {!checksReady && (
            <p className="app-inline-note" data-testid="drawer-checks-gate" role="status">
              {CHECKS_UNAVAILABLE_NOTICE}
            </p>
          )}

          {/* 配置修订失效（详情视图）：现有结论来自历史快照，不作废也不算节点故障，
              出路是头部已有的「重新检查」或这里的「重新体检」按钮。 */}
          {configStale && (
            <ConfigStaleHint
              stale={configStale}
              testId="drawer-config-stale"
              onRecheck={onRecheck}
              checksReady={checksReady}
              recheckDisabledReason={CHECKS_UNAVAILABLE_HINT}
            />
          )}

          {/* 参数不完整（节点自身缺完整执行参数）：出路是重新拉取订阅/重新导入，
              不是重新体检——体检测不出缺参数。没有该状态就不渲染。 */}
          {needsRefreshHint(node) && (
            <p className="app-inline-note" data-testid="drawer-needs-refresh" role="status">
              {needsRefreshHint(node)}
            </p>
          )}

          {tab === 'services' && (
            <section
              id={`node-drawer-panel-${'services'}`}
              role="tabpanel"
              aria-labelledby={`node-drawer-tab-${'services'}`}
              aria-label="服务状态"
              data-testid="drawer-tab-services"
            >
              <h3 className="app-drawer__group">AI 与基础服务</h3>
              <FactRow
                label="Google"
                value={
                  latest?.google
                    ? `${serviceState(latest.google, skipped)} · ${latencyText(latest.google)}`
                    : '—'
                }
                tone={latest?.google ? stateTone(serviceState(latest.google, skipped)) : 'muted'}
              />
              {(['chatgpt', 'claude', 'gemini'] as const).map((key) => {
                const label = key === 'chatgpt' ? 'ChatGPT' : key === 'claude' ? 'Claude' : 'Gemini'
                const evidence = latest?.ai?.[key]
                const state = serviceState(evidence, skipped)
                return (
                  <FactRow
                    key={key}
                    label={label}
                    value={
                      evidence
                        ? `${state} · ${evidence.latencyMs > 0 ? `${evidence.latencyMs} ms` : '—'}`
                        : state === '已跳过'
                          ? '已跳过'
                          : '—'
                    }
                    tone={stateTone(state)}
                  />
                )
              })}
              <h3 className="app-drawer__group">流媒体（地区级）</h3>
              <FactRow
                label="Netflix"
                value={streaming?.netflix ? streamingText('netflix', streaming.netflix) : '—'}
                tone={streaming?.netflix ? stateTone(streamingText('netflix', streaming.netflix) === '地区级全开放' ? '可用' : streamingText('netflix', streaming.netflix) === '仅自制内容' ? '区域受限' : '风控') : 'muted'}
              />
              <FactRow
                label="Disney+"
                value={streaming?.disney ? streamingText('disney', streaming.disney) : '—'}
                tone={streaming?.disney ? 'ok' : 'muted'}
              />
              <FactRow
                label="YouTube Premium"
                value={streaming?.youtube ? streamingText('youtube', streaming.youtube) : '—'}
                tone={streaming?.youtube ? stateTone(streamingText('youtube', streaming.youtube) === '支持' ? '可用' : '区域受限') : 'muted'}
              />
              <h3 className="app-drawer__group">网络</h3>
              <FactRow
                label="下载速度"
                value={latest?.speed ? speedText(latest.speed) : '—'}
                tone={latest?.speed ? 'ok' : 'muted'}
                mono
              />
              <FactRow
                label="协议 / 端口"
                value={`${PROTOCOL_LABELS[node.protocol] ?? node.protocol} · ${node.port}`}
                tone="ok"
                mono
              />
            </section>
          )}

          {tab === 'purity' && (
            <section
              id={`node-drawer-panel-${'purity'}`}
              role="tabpanel"
              aria-labelledby={`node-drawer-tab-${'purity'}`}
              aria-label="纯净度"
              data-testid="drawer-tab-purity"
            >
              {purity ? (
                <PurityBreakdown purity={purity} label="节点纯净度评分" />
              ) : (
                <p className="app-muted">「—」该节点最近一次检查没有纯净度结论（未检测）。</p>
              )}
              <h3 className="app-drawer__group">画像信息</h3>
              <FactRow label="ASN" value={latest?.purityFacts?.datacenterAsn?.detail || '—'} mono />
              <FactRow label="运营方" value="—" />
              <FactRow label="NAT 类型" value="—" />
              <FactRow label="DNSBL" value={dnsblText(latest)} />
              <p className="app-inline-note">
                「运营方 / NAT 类型」当前引擎没有采集来源，如实显示「—」，不代表没有数据问题。
              </p>
            </section>
          )}

          {tab === 'latency' && (
            <section
              id={`node-drawer-panel-${'latency'}`}
              role="tabpanel"
              aria-labelledby={`node-drawer-tab-${'latency'}`}
              aria-label="延迟趋势"
              data-testid="drawer-tab-latency"
            >
              <SegmentedControl
                ariaLabel="延迟趋势范围"
                options={LATENCY_RANGES}
                value={latencyRange}
                onChange={setLatencyRange}
                size="sm"
              />
              {rangedLatencyHistory.length === 0 ? (
                <p className="app-muted">
                  「—」最近 {latencyRange} 天还没有 Google 延迟记录；检查跑完这里就会出现真实曲线。
                </p>
              ) : rangedLatencyHistory.length < 2 ? (
                <p className="app-muted">
                  历史数据还不够画出趋势：这个节点在最近 {latencyRange} 天只有{' '}
                  {rangedLatencyHistory.length} 次带延迟的检查记录。
                </p>
              ) : (
                <div className="app-latency-trend" data-testid="latency-trend">
                  <svg viewBox={`0 0 100 ${100 * 0.4}`} preserveAspectRatio="none" aria-hidden="true">
                    <polyline
                      points={rangedLatencyHistory
                        .map(
                          (point, index) =>
                            `${(index / (rangedLatencyHistory.length - 1)) * 100},${
                              40 - (point.ms / maxLatency) * 36 - 2
                            }`,
                        )
                        .join(' ')}
                      fill="none"
                      strokeWidth="1.5"
                      stroke="currentColor"
                    />
                  </svg>
                  <ol className="app-latency-trend__list" aria-label="历次 Google 延迟">
                    {rangedLatencyHistory.map((point) => (
                      <li key={point.at}>
                        {formatDateTime(point.at)} · {point.ms} ms
                      </li>
                    ))}
                  </ol>
                </div>
              )}
              {jitter && (
                <p className="app-inline-note" data-testid="latency-jitter">
                  延迟抖动 {jitter.span} ms（最低 {jitter.min} · 最高 {jitter.max} ms）——
                  窗口内历次 Google 探针的波动口径，来自真实测量。
                </p>
              )}
              {/* 出口 IP 漂移说明：口径来自 exit-history 的真实对比，没有可比基线就如实说。 */}
              {exitHistoryQuery.data?.current && exitHistoryQuery.data?.previous ? (
                exitHistoryQuery.data.changed ? (
                  <p className="app-inline-note" data-testid="exit-drift-note">
                    出口 IP 漂移：最近两次检查从 {exitHistoryQuery.data.previous.exitIp} 变为{' '}
                    {exitHistoryQuery.data.current.exitIp}；出口变化后纯净度会重新计算。
                  </p>
                ) : (
                  <p className="app-inline-note" data-testid="exit-drift-note">
                    出口 IP 一致：最近两次检查都是 {exitHistoryQuery.data.current.exitIp}。
                  </p>
                )
              ) : (
                <p className="app-muted" data-testid="exit-drift-note">
                  还没有可比的两次检查，暂无法评估出口 IP 漂移。
                </p>
              )}
            </section>
          )}

          {tab === 'raw' && (
            <section
              id={`node-drawer-panel-${'raw'}`}
              role="tabpanel"
              aria-labelledby={`node-drawer-tab-${'raw'}`}
              aria-label="原始节点"
              data-testid="drawer-tab-raw"
            >
              <div className="app-form-grid">
                <span className="app-form-label">名称</span>
                <span className="app-form-value">{node.name}</span>
                <span className="app-form-label">协议</span>
                <span className="app-form-value">
                  {PROTOCOL_LABELS[node.protocol] ?? node.protocol}
                  {node.tls ? ' · TLS' : ''}
                </span>
                <span className="app-form-label">接入点</span>
                <span className="app-form-value mono">
                  {node.host}:{node.port}
                </span>
                <span className="app-form-label">传输</span>
                <span className="app-form-value">{node.transport || '—'}</span>
                <span className="app-form-label">所属订阅</span>
                <span className="app-form-value">{subscriptionName || '—'}</span>
                <span className="app-form-label">更新时间</span>
                <span className="app-form-value">{formatDateTime(node.updatedAt)}</span>
                <span className="app-form-label">节点 ID</span>
                <span className="app-form-value">
                  <span className="app-code">{node.id}</span>
                </span>
              </div>
              <p className="app-inline-note">
                分享链接与凭据不在界面展示（凭据只表示「已保存」）；需要原始链接请到订阅管理复制订阅地址。
              </p>
            </section>
          )}
        </div>
      </aside>
    </div>,
    document.body,
  )
}

function dnsblText(latest: RunNodeResult | undefined): string {
  const dnsbl = latest?.purityFacts?.dnsbl
  if (!dnsbl) return '—'
  if (dnsbl.status === 'hit') return `命中 ${dnsbl.count ?? 1} 条`
  if (dnsbl.status === 'miss') return '无命中'
  return '未测量'
}

function flagOf(region: string): string {
  if (!/^[A-Z]{2}$/.test(region)) return ''
  return String.fromCodePoint(
    ...region.split('').map((char) => 0x1f1e6 + (char.charCodeAt(0) - 65)),
  )
}
