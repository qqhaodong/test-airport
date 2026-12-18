import { useEffect, useMemo, useRef, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  Banner,
  Button,
  Card,
  EmptyState,
  IconExport,
  InlineNote,
  PageHeader,
  SegmentedControl,
  StatusBadge,
} from '@ipcheck/ui'
import type {
  ExportDraft,
  ExportRecord,
  ExportTemplate,
  RecommendationCandidate,
} from '@ipcheck/contracts'
import { errorMessage } from '../api/client'
import { normalizePurityScore, purityScoreText } from '../lib/purity'
import { useEngine } from '../api/engine-context'
import { useAllNodes, useSubscriptions } from '../api/catalog'
import {
  DISTRIBUTION_KEY,
  EXPORTS_KEY,
  PULLS_KEY,
  authorizeDistribution,
  getExportRecord,
  previewExport,
  revokeDistribution,
  useCreateExport,
  useDistribution,
  useExportDraft,
  useExports,
  usePulls,
  useRecommendations,
  useSaveExportDraft,
  resetDistributionToken,
  saveExport,
  startDistribution,
  stopDistribution,
} from '../api/m4'
import { formatDateTime, formatNumber } from '../lib/format'
import { encodeQR } from '../lib/qrcode'
import { useConfirmDialog } from '../components/confirm-dialog'

const TABS = [
  { value: 'quick', label: '快速导出' },
  { value: 'service', label: '导出服务' },
  { value: 'history', label: '导出历史' },
]

const TEMPLATES: { value: ExportTemplate; label: string; hint: string }[] = [
  { value: 'minimal', label: '精简配置', hint: '推荐组 + AI 规则，日常直接用这一份' },
  { value: 'proxies', label: '仅代理节点', hint: '只输出 proxies 段，便于合并进现有配置' },
  { value: 'full', label: '完整配置', hint: '含故障转移组与 DNS，体积更大' },
]

/** 确认框里要点名模板，不能只给一个内部枚举值。 */
const templateLabel = (template: ExportTemplate): string =>
  TEMPLATES.find((item) => item.value === template)?.label ?? template

/**
 * 脱敏错误消息：移除凭据、密码、令牌等敏感信息，返回安全的用户友好提示。
 *
 * 敏感模式：
 * - password, pwd, passwd (后跟 :, =, 或空格)
 * - credential, token, api_key, secret
 * - URL 认证部分 (http://user:pass@host)
 *
 * 返回策略：
 * - 检测到敏感信息 → 返回通用安全提示
 * - 已知安全模式 → 原样返回
 * - 其他错误 → 截断至 200 字符
 */
function sanitizeExportError(error: unknown): string {
  const raw = errorMessage(error)

  // 已知安全的错误模式（可原样展示）
  const safePatterns = [
    /磁盘空间不足/,
    /文件路径无效/,
    /权限不足/,
    /网络连接失败/,
    /操作超时/,
    /节点数量/,
    /配置格式/,
  ]

  if (safePatterns.some((pattern) => pattern.test(raw))) {
    return raw
  }

  // 检测敏感信息模式
  const sensitivePatterns = [
    /password[:\s=]+[^\s,)}\]]+/i,
    /passwd[:\s=]+[^\s,)}\]]+/i,
    /pwd[:\s=]+[^\s,)}\]]+/i,
    /credential[:\s=]+[^\s,)}\]]+/i,
    /token[:\s=]+[^\s,)}\]]+/i,
    /api[_-]?key[:\s=]+[^\s,)}\]]+/i,
    /secret[:\s=]+[^\s,)}\]]+/i,
    /https?:\/\/[^@\s]+:[^@\s]+@/i, // URL with auth (http://user:pass@host)
  ]

  const hasSensitiveInfo = sensitivePatterns.some((pattern) => pattern.test(raw))

  if (hasSensitiveInfo) {
    // 根据操作类型返回通用安全提示
    if (/写入|保存|导出|创建/i.test(raw)) {
      return '导出失败：权限不足或配置错误，请检查后重试'
    }
    if (/连接|网络|请求/i.test(raw)) {
      return '网络请求失败：无法连接到服务，请检查网络后重试'
    }
    return '操作失败：请检查配置后重试'
  }

  // 其他错误：截断过长消息，避免泄露敏感路径等
  return raw.length > 200 ? raw.substring(0, 200) + '...' : raw
}

/** 导出页（Stitch 屏 28–40，PRD 5.1.6）：快速导出 / 导出服务 / 导出历史。 */
export function ExportPage() {
  const { hasCapability } = useEngine()
  const exportReady = hasCapability('exports')
  const recommendReady = hasCapability('recommendations')
  const [tab, setTab] = useState('quick')
  const [searchParams] = useSearchParams()
  const preselected = useMemo(
    () => (searchParams.get('nodes') ?? '').split(',').filter(Boolean),
    [searchParams],
  )

  const draftQuery = useExportDraft(exportReady)
  const nodesQuery = useAllNodes({}, exportReady)
  const subscriptionsQuery = useSubscriptions(exportReady)
  const recommendations = useRecommendations(recommendReady)
  const saveDraft = useSaveExportDraft()
  const createExport = useCreateExport()
  const queryClient = useQueryClient()

  const report = recommendations.data?.report
  const candidates = useMemo(() => report?.candidates ?? [], [report])
  const candidateIds = useMemo(() => candidates.map((item) => item.nodeId), [candidates])

  // 不把服务端草稿同步进 state（避免 effect 里 setState）：用一个「本地覆盖层」，
  // 没改过就用默认草稿，改过就完全以本地为准（包括清空选择）。
  const [override, setOverride] = useState<Partial<ExportDraft> | null>(null)
  const baseDraft: ExportDraft = draftQuery.data ?? {
    template: 'minimal',
    placeholder: true,
    nodeIds: [],
    mixedPort: 7890,
    sortByScore: true,
  }
  // Task 9：推荐深链（?nodes=）优先于已保存草稿的旧选择——用户从推荐页点进来，
  // 明确表达「就要这几个」，不能被旧草稿悄悄盖掉；本地改动（override）仍然最高。
  // attempt3：深链 ID 按候选集过滤并去重——无效 ID 不进 preview 请求；
  // 生效选择用横幅明示（显示节点名，不只列 ID）。
  const candidateNameById = useMemo(
    () => new Map(candidates.map((item) => [item.nodeId, item.nodeName])),
    [candidates],
  )
  const deepLinkIds = useMemo(() => {
    const known = new Set(candidateIds)
    const seen = new Set<string>()
    const result: string[] = []
    for (const id of preselected) {
      if (!known.has(id) || seen.has(id)) continue
      seen.add(id)
      result.push(id)
    }
    return result
  }, [preselected, candidateIds])
  const deepLinkActive = override === null && deepLinkIds.length > 0
  const resolvedNodeIds =
    override?.nodeIds ??
    (deepLinkActive ? deepLinkIds : baseDraft.nodeIds.length > 0 ? baseDraft.nodeIds : candidateIds)
  const draft: ExportDraft = {
    template: override?.template ?? baseDraft.template,
    placeholder: override?.placeholder ?? baseDraft.placeholder ?? true,
    nodeIds: resolvedNodeIds,
    mixedPort: override?.mixedPort ?? baseDraft.mixedPort ?? 7890,
    sortByScore: override?.sortByScore ?? baseDraft.sortByScore ?? true,
  }

  const patch = (next: Partial<ExportDraft>) => setOverride({ ...draft, ...next })

  const preview = useQuery({
    queryKey: ['m4', 'preview', draft.template, draft.placeholder, draft.mixedPort, draft.sortByScore, draft.nodeIds],
    queryFn: ({ signal }) => previewExport(draft, signal),
    enabled: exportReady && draft.nodeIds.length > 0,
    retry: 0,
    staleTime: 5_000,
  })

  const nodesById = useMemo(() => {
    const map = new Map<string, { name: string; protocol: string; subscriptionId: string; region?: string }>()
    for (const node of nodesQuery.data?.items ?? []) {
      map.set(node.id, { name: node.name, protocol: node.protocol, subscriptionId: node.subscriptionId, region: node.region })
    }
    return map
  }, [nodesQuery.data])
  const subscriptionNames = useMemo(() => {
    const map = new Map<string, string>()
    for (const item of subscriptionsQuery.data?.items ?? []) {
      map.set(item.id, item.name)
    }
    return map
  }, [subscriptionsQuery.data])

  // 表23：候选分组维度 / 关键词 / 候选筛选
  const [groupBy, setGroupBy] = useState<'subscription' | 'region' | 'protocol'>('subscription')
  const [keyword, setKeyword] = useState('')
  const [pickFilter, setPickFilter] = useState<
    'all' | 'passed' | 'failed' | 'ai-ok' | 'picked' | 'unpicked'
  >('all')


  const toggleNode = (id: string) => {
    const current = draft.nodeIds
    patch({ nodeIds: current.includes(id) ? current.filter((item) => item !== id) : [...current, id] })
  }

  const applyPreset = (ids: string[]) => patch({ nodeIds: ids })

  // 表23：按当前维度分组候选（订阅 / 地区 / 协议），应用关键词与筛选；
  // 地区未知的节点不冒充分组，归入「未知地区」如实呈现。
  // draft 会被原地更新，React Compiler 禁止把它带进手写 memo 依赖；
  // 候选规模 ≤ 500，这里每次渲染直接计算，不做 memo。
  const evaluated = useMemo(
    () => [
      ...candidates.map((item) => ({ candidate: item, passed: true })),
      ...(recommendations.data?.report.nonCandidates ?? []).map((item) => ({ candidate: item, passed: false })),
    ],
    [candidates, recommendations.data],
  )
  const pickGroups = (() => {
    const keyOf = (nodeId: string): { key: string; label: string } => {
      const node = nodesById.get(nodeId)
      if (groupBy === 'protocol') {
        const protocol = node?.protocol ?? 'unknown'
        return { key: `p-${protocol}`, label: protocol.toUpperCase() }
      }
      if (groupBy === 'region') {
        const region = node?.region
        if (!region) return { key: 'r-unknown', label: '未知地区' }
        if (region === 'HK') return { key: `r-${region}`, label: '中国香港' }
        if (region === 'TW') return { key: `r-${region}`, label: '中国台湾' }
        return { key: `r-${region}`, label: region }
      }
      const subscriptionId = node?.subscriptionId
      const subName = subscriptionId ? subscriptionNames.get(subscriptionId) : undefined
      return { key: `s-${subscriptionId ?? 'none'}`, label: subName ?? `订阅 ${subscriptionId ?? '未知'}` }
    }
    const kw = keyword.trim().toLowerCase()
    // 表23：搜索占位为「名称 / IP / ASN」——ASN 当前没有采集来源，如实只匹配
    // 名称 / 出口 IP / 协议（不冒充 ASN 数据）。
    const filtered = evaluated.filter(({ candidate, passed }) => {
      if (pickFilter === 'passed' && !passed) return false
      if (pickFilter === 'failed' && passed) return false
      // 表6/表23 同口径：AI 全可用按三维独立判断（ai 维满分），与整体状态无关
      if (pickFilter === 'ai-ok' && !(candidate.ai.measured && candidate.ai.score >= candidate.ai.max)) {
        return false
      }
      if (pickFilter === 'picked' && !draft.nodeIds.includes(candidate.nodeId)) return false
      if (pickFilter === 'unpicked' && draft.nodeIds.includes(candidate.nodeId)) return false
      if (!kw) return true
      const node = nodesById.get(candidate.nodeId)
      const haystack = [
        candidate.nodeName,
        candidate.exitIp ?? '',
        node?.protocol ?? candidate.protocol,
      ]
        .join(' ')
        .toLowerCase()
      return haystack.includes(kw)
    })
    const groups = new Map<string, { key: string; label: string; items: Array<{ candidate: RecommendationCandidate; passed: boolean }> }>()
    for (const entry of filtered) {
      const { key, label } = keyOf(entry.candidate.nodeId)
      const bucket = groups.get(key) ?? { key, label, items: [] }
      bucket.items.push(entry)
      groups.set(key, bucket)
    }
    return Array.from(groups.values())
  })()

  // 表23（Qoder v4 第3项）：已选面板【固定按订阅分组】，数据来自 draft.nodeIds
  // 本身——候选搜索/筛选不隐藏已选项；排序开关只决定 proxies 导出顺序
  // （开=综合分降序，关=节点管理顺序），不改变面板形态。
  const pickedGroups = (() => {
    const groups = new Map<string, { key: string; label: string; ids: string[] }>()
    for (const id of draft.nodeIds) {
      const node = nodesById.get(id)
      const subscriptionId = node?.subscriptionId ?? ''
      const label = subscriptionNames.get(subscriptionId) ?? `订阅 ${subscriptionId || '未知'}`
      const key = `s-${subscriptionId || 'none'}`
      const bucket = groups.get(key) ?? { key, label, ids: [] }
      bucket.ids.push(id)
      groups.set(key, bucket)
    }
    return Array.from(groups.values())
  })()

  const presets = useMemo(
    () => [
      { label: '全部通过门槛', ids: candidateIds },
      {
        label: 'AI 全可用',
        ids: candidates.filter((item) => item.ai.score >= item.ai.max).map((item) => item.nodeId),
      },
      {
        label: '延迟 ≤150ms',
        ids: candidates.filter((item) => item.latencyMs <= 150).map((item) => item.nodeId),
      },
      {
        label: '纯净分 ≥75',
        // UI-04：只有六维全部实测（limited=false）的分数才是确定结论——
        // 有限口径的 score 是**上限**，≤N 达到 75 不代表真实下限达标，
        // 不得冒充已测量；未测量（六维全空）的纯净分同样排除。
        ids: candidates
          .filter((item) => {
            const purity = normalizePurityScore(item.purity)
            return purity.measured && !purity.limited && purity.score >= 75
          })
          .map((item) => item.nodeId),
      },
    ],
    [candidates, candidateIds],
  )

  const [feedback, setFeedback] = useState<string | null>(null)
  const [savedPath, setSavedPath] = useState<string | null>(null)
  const [savingPreview, setSavingPreview] = useState(false)
  const [exportError, setExportError] = useState<string | null>(null)
  const { confirm, dialog: confirmDialog } = useConfirmDialog()

  // 两个下载动作共用同一道确认：关闭占位就一定要用户明确点头。
  // 之前是同步 window.confirm，只有一个字符串，说不清凭据范围、失效影响与
  // 危险动作；现在走产品内受控对话框，取消直接结算为 false、不发任何写请求。
  // 文案必须与页面实际一致：关闭占位后实时预览与「复制」已经带出真实凭据，
  // 不能再承诺「凭据不出现在界面里」。
  const confirmIfRealCredentials = async (action: '生成并下载' | '仅下载预览') => {
    if (draft.placeholder !== false) return true
    const count = draft.nodeIds.length
    return confirm({
      title: '导出写入真实凭据',
      testId: 'confirm-real-credentials',
      description: (
        <>
          <p className="app-muted">
            本次「{action}」会把当前草稿（模板「{templateLabel(draft.template)}」 · {count}{' '}
            个节点）的真实密码 / UUID 写入导出文件。真实凭据不进入报告与日志，但并不只存在于该文件：占位已关闭，本页实时预览正在显示真实凭据，「复制」还会把含凭据的全文放进剪贴板。
          </p>
          <p className="app-muted">
            文件落在 exports 目录（文件 0600、目录 0700）。真实凭据本身不会自动失效：
            任何拿到该文件、看到预览或读出剪贴板的人都能直接使用这 {count}{' '}
            个节点，请勿外发，也不要同步到公开位置。
          </p>
          <p className="app-muted">
            <strong>确认后立即写入真实凭据。</strong>
          </p>
        </>
      ),
      confirmLabel: '确认写入真实凭据',
    })
  }

  const handleCreate = async () => {
    setExportError(null)
    setSavedPath(null)
    if (!(await confirmIfRealCredentials('生成并下载'))) return
    try {
      const result = await createExport.mutateAsync({
        draft,
        confirmRealCredentials: draft.placeholder === false,
      })
      setSavedPath(result.path)
      setExportError(null)
    } catch (error) {
      setExportError(sanitizeExportError(error))
    }
  }

  const handleCopy = async () => {
    if (!preview.data) return
    try {
      await navigator.clipboard.writeText(preview.data.content)
      // 占位关闭时预览就是真实凭据全文，复制结果要如实说明剪贴板里现在是什么。
      setFeedback(
        preview.data.credential === 'real'
          ? '配置全文已复制到剪贴板，其中含真实凭据，粘贴前请确认目标位置可信'
          : '配置全文已复制到剪贴板',
      )
    } catch {
      setFeedback('剪贴板不可用，请手动选择预览内容复制')
    }
  }

  // 「仅下载预览」也走桌面端可信落盘：引擎的 export.WriteFile 强制 0600/0700，
  // 真实凭据必须先确认；不写导出历史，保持「只是预览」的语义。
  const handleDownload = async () => {
    setExportError(null)
    setSavedPath(null)
    if (!(await confirmIfRealCredentials('仅下载预览'))) return
    setSavingPreview(true)
    try {
      const result = await saveExport(draft, draft.placeholder === false)
      setSavedPath(result.path)
      setExportError(null)
    } catch (error) {
      setExportError(sanitizeExportError(error))
    } finally {
      setSavingPreview(false)
    }
  }

  return (
    <div className="app-page app-page--t15-text">
      <PageHeader
        title="配置导出"
        actions={
          <StatusBadge
            status={draft.nodeIds.length > 0 ? 'ok' : 'skipped'}
            label={draft.nodeIds.length > 0 ? `已选 ${draft.nodeIds.length} 个节点` : '草稿为空'}
          />
        }
      />

      {!exportReady && (
        <Banner
          tone="warning"
          title="导出能力尚未就绪"
          description="引擎当前上报 exports=false（本地数据库未就绪）。预览、生成与分发入口保持禁用，不产生假配置文件。"
        />
      )}

      <SegmentedControl ariaLabel="导出分页" variant="tabs" options={TABS} value={tab} onChange={setTab} />

      {feedback && <Banner tone="info" title="操作结果" description={feedback} />}

      {deepLinkActive && (
        <Banner
          tone="info"
          title="已应用推荐深链"
          description={`生效选择 ${draft.nodeIds.length} 个节点（${deepLinkIds
            .map((id) => candidateNameById.get(id) ?? id)
            .join('、')}），覆盖已保存草稿的选择；手动调整后以手动为准。`}
        />
      )}

      {tab === 'quick' && (
        <div className="app-two-col app-two-col--stretch">
          <div className="app-stack">
            <Card title="模板与输出">
              <SegmentedControl
                ariaLabel="导出模板"
                size="sm"
                options={TEMPLATES.map((item) => ({ value: item.value, label: item.label }))}
                value={draft.template}
                onChange={(value) => patch({ template: value as ExportTemplate })}
              />
              <p className="app-muted app-note-inline">
                {TEMPLATES.find((item) => item.value === draft.template)?.hint}
              </p>
              <div className="app-form-grid">
                <span className="app-form-label">凭据占位</span>
                <label className="app-row">
                  <input
                    type="checkbox"
                    checked={draft.placeholder !== false}
                    onChange={(event) => patch({ placeholder: event.target.checked })}
                  />
                  <span>
                    {draft.placeholder !== false
                      ? '写入占位凭据（推荐；关闭后才会写真实密码）'
                      : '当前预览与导出文件都含真实密码，请勿外发或外传'}
                  </span>
                </label>
                <span className="app-form-label">监听端口</span>
                <input
                  className="app-input mono"
                  type="number"
                  min={1024}
                  max={65535}
                  value={draft.mixedPort ?? 7890}
                  onChange={(event) => patch({ mixedPort: Number(event.target.value) })}
                  aria-label="导出配置 mixed-port"
                />
                <span className="app-form-label">文件格式</span>
                <span className="app-form-value">YAML · mihomo v1.19+</span>
              </div>
              <InlineNote>
                真实凭据不进入报告与日志。默认写占位；关闭占位后，本页预览、「复制」与导出文件都会包含真实凭据，exports
                目录请勿同步到公共位置。
              </InlineNote>
            </Card>

            <Card
              title="节点选择"
              meta={`候选 ${candidates.length} · 已选 ${draft.nodeIds.length}`}
              actions={
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={draft.nodeIds.length === 0}
                  onClick={() => patch({ nodeIds: [] })}
                >
                  清空已选
                </Button>
              }
            >
              <div className="app-row">
                <SegmentedControl
                  ariaLabel="候选分组维度"
                  options={[
                    { value: 'subscription', label: '按订阅' },
                    { value: 'region', label: '按地区' },
                    { value: 'protocol', label: '按协议' },
                  ]}
                  value={groupBy}
                  onChange={(value) => setGroupBy(value as typeof groupBy)}
                />
                <input
                  type="search"
                  className="app-input"
                  placeholder="搜索名称 / IP / 协议"
                  aria-label="候选搜索"
                  value={keyword}
                  onChange={(event) => setKeyword(event.target.value)}
                />
                <select
                  className="app-select"
                  aria-label="候选筛选"
                  value={pickFilter}
                  onChange={(event) => setPickFilter(event.target.value as typeof pickFilter)}
                >
                  <option value="all">全部候选</option>
                  <option value="passed">通过门槛</option>
                  <option value="failed">未过门槛</option>
                  <option value="ai-ok">只看 AI 全可用</option>
                  <option value="picked">已选</option>
                  <option value="unpicked">未选</option>
                </select>
              </div>
              <div className="app-chip-row">
                {presets.map((preset) => (
                  <Button
                    key={preset.label}
                    size="sm"
                    variant="ghost"
                    disabled={preset.ids.length === 0}
                    onClick={() => applyPreset(preset.ids)}
                  >
                    {preset.label} · {preset.ids.length}
                  </Button>
                ))}
              </div>
              <label className="app-row">
                <input
                  type="checkbox"
                  checked={draft.sortByScore !== false}
                  onChange={(event) => patch({ sortByScore: event.target.checked })}
                />
                <span>按综合分降序排列 proxies</span>
              </label>
              {candidates.length === 0 ? (
                <EmptyState
                  compact
                  icon={<IconExport size={22} />}
                  title="还没有可导出的候选"
                  description="候选来自最近一次检查通过门槛的节点；跑完检查后这里才会出现可选列表。"
                />
              ) : (
                <ul className="app-pick-list">
                  {pickGroups.map((group) => {
                    const allPicked = group.items.every((item) => draft.nodeIds.includes(item.candidate.nodeId))
                    const somePicked = group.items.some((item) => draft.nodeIds.includes(item.candidate.nodeId))
                    return (
                      <li key={group.key}>
                        <div className="app-row">
                          <GroupCheckbox
                            ariaLabel={`全选分组 ${group.label}`}
                            checked={allPicked}
                            indeterminate={somePicked && !allPicked}
                            onToggle={() => {
                              // 组级勾选只作用于「通过门槛」的行——未过门槛的节点
                              // 不能被选进导出（导出的是可用配置）。
                              const ids = group.items
                                .filter((item) => item.passed)
                                .map((item) => item.candidate.nodeId)
                              const next = allPicked
                                ? draft.nodeIds.filter((id) => !ids.includes(id))
                                : Array.from(new Set([...draft.nodeIds, ...ids]))
                              patch({ nodeIds: next })
                            }}
                          />
                          <strong>{group.label}</strong>
                          <span className="app-muted">{group.items.length} 个</span>
                        </div>
                        <ul className="app-pick-list">
                          {group.items.map(({ candidate, passed }) => (
                            <li key={candidate.nodeId}>
                              <label className="app-row">
                                <input
                                  type="checkbox"
                                  checked={draft.nodeIds.includes(candidate.nodeId)}
                                  disabled={!passed}
                                  title={passed ? undefined : '未通过门槛，不能选入导出配置'}
                                  onChange={() => toggleNode(candidate.nodeId)}
                                />
                                <span>{candidate.nodeName}</span>
                                <span className={passed ? 'app-tag' : 'app-tag is-muted'}>
                                  {passed ? '门槛' : '未过门槛'}
                                </span>
                                <span className="app-muted">
                                  {candidate.protocol.toUpperCase()} · {candidate.latencyMs} ms · 纯净分{' '}
                                  {purityScoreText(normalizePurityScore(candidate.purity))} ·{' '}
                                  {passed ? `${candidate.total.toFixed(1)} 分` : '—'}
                                </span>
                              </label>
                            </li>
                          ))}
                        </ul>
                      </li>
                    )
                  })}
                </ul>
              )}
              {draft.nodeIds.length > 0 && (
                <div className="app-picked-list" aria-label="已选节点清单">
                  <h4 className="app-picked-list__title">
                    {/* 表23（Qoder v4 第3项）：已选面板【固定按订阅分组】，与候选的
                        「分组维度/搜索/筛选」完全解耦——搜索只过滤候选，不隐藏已选；
                        排序开关只决定导出 proxies 顺序（开=综合分降序，关=节点管理顺序），
                        不改变面板形态。 */}
                    已选节点（{formatNumber(draft.nodeIds.length)}）· 按订阅分组
                  </h4>
                  {pickedGroups.map((group) => (
                    <div key={group.key} className="app-picked-group" data-testid="picked-group">
                      <div className="app-row">
                        <span className="app-tag">{group.label}</span>
                        <span className="app-muted">{group.ids.length} 个</span>
                        <button
                          type="button"
                          className="app-context-menu__item"
                          title={`移除订阅分组「${group.label}」下的全部已选节点`}
                          onClick={() =>
                            patch({ nodeIds: draft.nodeIds.filter((id) => !group.ids.includes(id)) })
                          }
                        >
                          移除本组
                        </button>
                      </div>
                      <div className="app-row">
                        {group.ids.map((id) => (
                          <span key={id} className="app-tag">
                            {nodesById.get(id)?.name ?? id}
                            <button
                              type="button"
                              className="app-icon-button"
                              aria-label={`移除 ${nodesById.get(id)?.name ?? id}`}
                              onClick={() => toggleNode(id)}
                            >
                              ×
                            </button>
                          </span>
                        ))}
                      </div>
                    </div>
                  ))}
                </div>
              )}
              {draft.nodeIds.some((id) => !nodesById.has(id)) && (
                <p className="app-muted app-note-inline">
                  已选节点中有不在当前节点列表里的条目（可能已被删除），生成时会报错而不是静默跳过。
                </p>
              )}
            </Card>
          </div>

          <Card
            title="配置预览"
            actions={
              <span className="app-tag">{draft.nodeIds.length} 个节点</span>
            }
          >
            {draft.nodeIds.length === 0 && (
              <EmptyState
                compact
                title="请先选择要导出的节点"
                description="草稿为空时不会生成示例 YAML，避免被误当成可下载产物。"
              />
            )}
            {draft.nodeIds.length > 0 && preview.isLoading && (
              <p className="app-muted">正在按草稿生成预览…</p>
            )}
            {draft.nodeIds.length > 0 && preview.isError && (
              <Banner
                tone="danger"
                title="预览生成失败"
                description={errorMessage(preview.error)}
              />
            )}
            {draft.nodeIds.length > 0 && preview.data && (
              <>
                <div className="app-chip-row">
                  <StatusBadge
                    status={preview.data.valid ? 'ok' : 'risk_blocked'}
                    label={
                      preview.data.valid
                        ? `结构校验通过 · ${new Date(preview.dataUpdatedAt).toLocaleTimeString()}`
                        : `校验失败：${preview.data.validationError ?? '未知原因'}`
                    }
                  />
                  <span className="app-tag mono" title="下载时自动追加唯一后缀">
                    {preview.data.fileName}
                    <span className="app-muted" aria-label="下载时自动追加唯一后缀">
                      {' '}（下载时追加唯一后缀）
                    </span>
                  </span>
                  <span className="app-tag">
                    {preview.data.credential === 'placeholder' ? '占位凭据' : '真实凭据'}
                  </span>
                </div>
                <pre className="app-code-block" aria-label="配置预览内容">
                  {preview.data.content}
                </pre>
              </>
            )}
            <div className="app-row">
              <Button size="sm" onClick={() => void preview.refetch()} disabled={draft.nodeIds.length === 0}>
                重新校验
              </Button>
              <Button size="sm" onClick={() => void handleCopy()} disabled={!preview.data}>
                复制
              </Button>
              <Button
                size="sm"
                variant="primary"
                onClick={() => void handleCreate()}
                disabled={draft.nodeIds.length === 0 || createExport.isPending}
                loading={createExport.isPending}
              >
                生成并下载
              </Button>
              {preview.data && (
                <Button
                  size="sm"
                  variant="ghost"
                  onClick={() => void handleDownload()}
                  disabled={savingPreview}
                  loading={savingPreview}
                >
                  仅下载预览
                </Button>
              )}
            </div>
            {exportError && (
              <div aria-live="assertive" aria-atomic="true">
                <Banner
                  tone="danger"
                  title="导出失败"
                  description={exportError}
                />
              </div>
            )}
            {savedPath && (
              <div aria-live="polite" aria-atomic="true">
                <Banner
                  tone="success"
                  title="已保存"
                  description={`文件位置：${savedPath}`}
                />
              </div>
            )}
            <InlineNote>
              默认写入占位凭据；关闭占位后预览与「复制」即含真实凭据，下载前需要二次确认。两个下载动作都由桌面端统一落盘并核验
              0600 / 0700；仅下载预览不写入导出历史。
            </InlineNote>
          </Card>
        </div>
      )}

      {tab === 'service' && (
        <ServiceTab
          draft={draft}
          exportReady={exportReady}
          onSaveDraft={async () => {
            await saveDraft.mutateAsync(draft)
          }}
          onRefresh={() => {
            void queryClient.invalidateQueries({ queryKey: DISTRIBUTION_KEY })
            void queryClient.invalidateQueries({ queryKey: PULLS_KEY })
            void queryClient.invalidateQueries({ queryKey: EXPORTS_KEY })
          }}
        />
      )}

      {tab === 'history' && <HistoryTab exportReady={exportReady} />}

      {confirmDialog}
    </div>
  )
}

/** 客户端接入指引（PRD 5.1.6 / 设计屏 37）：分段客户端 + 编号步骤 + 联动配置示例。 */
type ClientKind = 'Clash Verge' | 'Stash' | 'Shadowrocket'

interface ClientGuide {
  kind: ClientKind
  steps: string[]
  /** example 返回配置示例文本；订阅地址实时联动。 */
  example: (url: string) => string
}

const CLIENT_GUIDES: ClientGuide[] = [
  {
    kind: 'Clash Verge',
    steps: [
      '复制订阅地址，或用手机扫描左侧二维码读取地址。',
      '打开「订阅」页 → 新建 → 粘贴订阅地址并保存。',
      '点击「更新」即可拉取当前草稿的配置；草稿变化后再次更新即生效。',
      '端口顺延、令牌重置或服务停止都会让地址失效，需在客户端重新导入。',
    ],
    example: (url) =>
      [
        '# Clash Verge 也可直接用订阅链接导入；等价的手写 proxy-providers 写法：',
        'proxy-providers:',
        '  ipcheck:',
        '    type: http',
        `    url: "${url}"`,
        '    interval: 3600',
        '    path: ./providers/ipcheck.yaml',
        '    health-check:',
        '      enable: true',
        '      url: https://www.gstatic.com/generate_204',
        '      interval: 600',
      ].join('\n'),
  },
  {
    kind: 'Stash',
    steps: [
      '复制订阅地址，或用手机扫描左侧二维码读取地址。',
      '打开「配置」页 → 「+」→ 下载远程配置 → 粘贴订阅地址。',
      '下拉刷新配置即可拉取当前草稿；草稿变化后再次刷新即生效。',
      '端口顺延、令牌重置或服务停止都会让地址失效，需在客户端重新导入。',
    ],
    example: (url) =>
      [
        '# Stash 兼容 Clash 配置；远程配置等价的手写 proxy-providers 写法：',
        'proxy-providers:',
        '  ipcheck:',
        '    type: http',
        `    url: "${url}"`,
        '    interval: 3600',
        '    path: ./providers/ipcheck.yaml',
      ].join('\n'),
  },
  {
    kind: 'Shadowrocket',
    steps: [
      '复制订阅地址，或用另一台设备扫描二维码读取地址。',
      '在 Shadowrocket 中：首页 → 右上角「+」→ 类型选「Subscribe」→ 粘贴订阅地址。',
      '在服务器列表下拉更新即可拉取当前草稿；草稿变化后再次更新即生效。',
      '端口顺延、令牌重置或服务停止都会让地址失效，需在客户端重新导入。',
    ],
    example: (url) =>
      [
        '# Shadowrocket 直接使用订阅 URL（Subscribe 类型），无需手写 YAML：',
        `订阅地址：${url}`,
        '# 更新间隔由客户端内配置控制；令牌重置后需重新粘贴新地址。',
      ].join('\n'),
  },
]

/** 订阅地址二维码：本地编码（lib/qrcode），不把地址发往任何远端。 */
function SubscriptionQr({ value }: { value: string }) {
  const qr = useMemo(() => {
    try {
      return encodeQR(value)
    } catch {
      return null
    }
  }, [value])
  if (!qr) {
    // attempt3：编码失败（地址超出版本 6 容量 106 字节）必须给出可操作出路，
    // 不能静默消失让用户以为二维码坏了。
    return (
      <InlineNote>
        地址过长，无法生成二维码（上限 106 字节）。请直接复制订阅地址到客户端，或缩短本机主机名后再试。
      </InlineNote>
    )
  }
  const moduleSize = 4
  const quiet = 4
  const total = (qr.size + quiet * 2) * moduleSize
  return (
    <svg
      role="img"
      aria-label="订阅地址二维码"
      width={total}
      height={total}
      viewBox={`0 0 ${total} ${total}`}
      shapeRendering="crispEdges"
    >
      <rect width={total} height={total} fill="#ffffff" />
      {qr.matrix.flatMap((row, y) =>
        row.map((dark, x) =>
          dark ? (
            <rect
              key={`${x}-${y}`}
              x={(x + quiet) * moduleSize}
              y={(y + quiet) * moduleSize}
              width={moduleSize}
              height={moduleSize}
              fill="#111111"
            />
          ) : null,
        ),
      )}
    </svg>
  )
}

/** 导出服务：启动/停止、订阅地址、令牌重置与拉取记录。 */
function ServiceTab({
  draft,
  exportReady,
  onSaveDraft,
  onRefresh,
}: {
  draft: ExportDraft
  exportReady: boolean
  onSaveDraft: () => Promise<void>
  onRefresh: () => void
}) {
  const status = useDistribution(exportReady)
  const pulls = usePulls(exportReady)
  const [port, setPort] = useState(18080)
  const [error, setError] = useState<string | null>(null)
  // attempt3：客户端分段指引（PRD 5.1.6 / 设计屏 37）——三客户端 + 编号步骤 + 配置示例。
  const [clientKind, setClientKind] = useState<ClientKind>('Clash Verge')
  const { confirm, dialog: confirmDialog } = useConfirmDialog()

  const start = useMutation({
    mutationFn: async () => {
      await onSaveDraft()
      return startDistribution(port)
    },
    onSuccess: () => onRefresh(),
    onError: (mutationError) => setError(errorMessage(mutationError)),
  })
  const stop = useMutation({
    mutationFn: stopDistribution,
    onSuccess: () => onRefresh(),
    onError: (mutationError) => setError(errorMessage(mutationError)),
  })
  const reset = useMutation({
    mutationFn: resetDistributionToken,
    onSuccess: () => onRefresh(),
    onError: (mutationError) => setError(errorMessage(mutationError)),
  })
  const authorize = useMutation({
    mutationFn: () => authorizeDistribution(draft, true),
    onSuccess: () => {
      setError(null)
      onRefresh()
    },
    onError: (mutationError) => setError(errorMessage(mutationError)),
  })
  const revokeMutation = useMutation({
    mutationFn: revokeDistribution,
    onSuccess: () => {
      setError(null)
      onRefresh()
    },
    onError: (mutationError) => setError(errorMessage(mutationError)),
  })

  const running = status.data?.running ?? false
  const lanAddressUnavailable = status.data?.lanAddressUnavailable ?? false
  const listenScope = status.data?.listenScope ?? 'loopback'
  const authorization = status.data?.authorization
  const authorized = authorization?.realCredentialsAuthorized ?? false
  const needsRealCredentials = draft.placeholder === false

  /**
   * 授权确认写明「授权的是哪一份内容」和「什么时候会失效」，不是泛泛的确认。
   * 走受控对话框：取消结算为 false，授权 mutation 不会被调用。
   */
  const confirmAuthorization = () => {
    const scope = `模板「${templateLabel(draft.template)}」 · ${draft.nodeIds.length} 个节点 · 混合端口 ${
      draft.mixedPort ?? 7890
    } · ${draft.sortByScore === false ? '按节点管理顺序' : '按综合分排序'}`
    return confirm({
      title: '授权订阅地址分发真实凭据',
      testId: 'confirm-authorization',
      description: (
        <>
          <p className="app-muted">
            授权范围仅限当前这份导出内容：{scope}。授权后，任何持有本机订阅地址（含令牌）的人
            都能拉取到上述真实密码 / UUID；订阅地址请勿外发。
          </p>
          <p className="app-muted">
            草稿或节点变化、令牌重置、服务停止或重启、引擎重启，以及 10 分钟到期，都会立即失效
            并回落占位凭据。
          </p>
          <p className="app-muted">
            <strong>确认后，本机订阅地址会立即按真实凭据输出。</strong>
          </p>
        </>
      ),
      confirmLabel: '确认授权',
    })
  }

  const handleAuthorize = async () => {
    if (!(await confirmAuthorization())) return
    authorize.mutate()
  }

  /** 令牌重置是不可逆动作：旧地址立即失效，必须先把后果说清。 */
  const handleResetToken = async () => {
    const confirmed = await confirm({
      title: '重置分发令牌？',
      testId: 'confirm-reset-token',
      description: (
        <>
          <p className="app-muted">
            重置后旧订阅地址立即失效：已配置该地址的客户端会拉取失败，需要重新填入新地址。
            正在进行的拉取同样会失败并记入拉取记录。
          </p>
          <p className="app-muted">
            范围仅限本机分发令牌：不改动节点、导出草稿、监听端口，也不修改系统代理设置。
            旧令牌无法恢复。
          </p>
          <p className="app-muted">
            <strong>确认后立即生成新令牌并作废旧地址。</strong>
          </p>
        </>
      ),
      confirmLabel: '确认重置',
    })
    if (!confirmed) return
    reset.mutate()
  }

  const copyURL = async () => {
    if (!status.data?.url) return
    try {
      await navigator.clipboard.writeText(status.data.url)
      setError(null)
    } catch {
      setError('剪贴板不可用，请手动复制订阅地址')
    }
  }

  return (
    <div className="app-stack">
      <Card
        title="分发服务"
        meta={listenScope === 'lan' ? '局域网监听' : '仅监听 127.0.0.1'}
        actions={
          <StatusBadge
            status={running ? 'ok' : 'skipped'}
            label={
              running
                ? lanAddressUnavailable
                  ? '运行中 · 未检测到本机局域网地址'
                  : `运行中 · ${status.data?.address}`
                : '服务已停止'
            }
          />
        }
      >
        {error && <Banner tone="danger" title="操作失败" description={error} />}
        {status.data?.portShifted && running && (
          <Banner
            tone="warning"
            title="订阅地址已变更"
            description={`请求端口 ${status.data.requestedPort} 被占用，已顺延到 ${status.data.port}。请把新地址重新发给客户端。`}
          />
        )}
        <div className="app-form-grid">
          <span className="app-form-label">订阅地址</span>
          <span className="app-code">
            {running && lanAddressUnavailable
              ? '订阅地址不可用：未检测到本机局域网 IPv4'
              : (status.data?.url ?? '服务未启动')}
          </span>
          <span className="app-form-label">分发令牌</span>
          <span className="app-code mono">{status.data?.token ?? '—'}</span>
          <span className="app-form-label">监听端口</span>
          <span>
            {running ? (
              <span className="mono">{status.data?.port}</span>
            ) : (
              <input
                className="app-input mono"
                type="number"
                min={1024}
                max={65535}
                value={port}
                aria-label="分发服务端口"
                onChange={(event) => setPort(Number(event.target.value))}
              />
            )}
          </span>
          <span className="app-form-label">局域网访问</span>
          <span>
            {status.data?.listenScope === 'lan'
              ? status.data?.lanAddressUnavailable
                ? '局域网监听中 · 未检测到本机局域网地址'
                : `局域网 · ${status.data?.address ?? '地址待解析'}`
              : '仅本机 127.0.0.1'}
          </span>
          <span className="app-form-label">草稿节点数</span>
          <span className="mono">{draft.nodeIds.length} 个</span>
        </div>
        <div className="app-row">
          {running ? (
            <Button variant="danger" size="sm" onClick={() => stop.mutate()} loading={stop.isPending}>
              停止服务
            </Button>
          ) : (
            <Button
              variant="primary"
              size="sm"
              onClick={() => start.mutate()}
              loading={start.isPending}
              disabled={!exportReady}
            >
              启动服务
            </Button>
          )}
          <Button
            size="sm"
            variant="ghost"
            onClick={() => void copyURL()}
            disabled={!running || !status.data?.url}
          >
            复制地址
          </Button>
          <Button
            size="sm"
            variant="ghost"
            onClick={() => void handleResetToken()}
          >
            重置令牌
          </Button>
        </div>
        <InlineNote>
          默认只分发占位凭据；关闭「凭据占位」不会自动放开真实凭据。令牌写在 URL 路径里，令牌即唯一门禁，请勿截图外发；客户端只需订阅地址，不需要面板登录态。
        </InlineNote>
      </Card>

      <Card
        title="客户端接入"
      >
        {running && status.data?.url ? (
          <div className="app-two-col">
            <div className="app-stack">
              <SubscriptionQr value={status.data.url} />
            </div>
            <div className="app-stack">
              <div className="app-row" role="group" aria-label="客户端选择">
                {CLIENT_GUIDES.map((guide) => (
                  <Button
                    key={guide.kind}
                    size="sm"
                    variant={clientKind === guide.kind ? 'primary' : 'secondary'}
                    aria-pressed={clientKind === guide.kind}
                    onClick={() => setClientKind(guide.kind)}
                  >
                    {guide.kind}
                  </Button>
                ))}
              </div>
              <ol className="app-stack">
                {CLIENT_GUIDES.find((guide) => guide.kind === clientKind)?.steps.map((step, index) => (
                  <li key={index}>{`${index + 1}. ${step}`}</li>
                ))}
              </ol>
              <InlineNote>配置示例（订阅地址自动联动当前地址）：</InlineNote>
              <pre className="mono" aria-label="客户端配置示例">
                {CLIENT_GUIDES.find((guide) => guide.kind === clientKind)?.example(
                  status.data.url,
                )}
              </pre>
            </div>
          </div>
        ) : running && lanAddressUnavailable ? (
          <EmptyState
            compact
            title="暂无可分享的订阅地址"
            description="分发服务正在运行，但未检测到本机局域网 IPv4，无法生成局域网订阅地址与二维码。检测到本机局域网地址后，这里会出现订阅地址、二维码与客户端接入步骤；可检查网络连接后点击「停止服务」再「启动服务」重新解析。"
          />
        ) : (
          <EmptyState
            compact
            title="服务启动后出现二维码"
            description="启动分发服务后，这里会展示订阅地址二维码与客户端接入步骤。"
          />
        )}
        <InlineNote>
          局域网访问开关在设置 · 安全；开启后订阅地址主机为本机局域网 IP，同一地址可被局域网内设备拉取，令牌即唯一门禁，请确保只在可信网络开启。
        </InlineNote>
      </Card>

      <Card
        title="真实凭据分发授权"
        subtitle="关闭「凭据占位」只是草稿口径，不等于允许本机订阅地址输出真实凭据"
        actions={
          <StatusBadge status={authorized ? 'ok' : 'skipped'} label={authorized ? '已授权' : '未授权'} />
        }
      >
        {!authorized ? (
          <Banner
            tone="warning"
            title="未授权时始终只分发占位凭据"
            description={`${authorization?.reason ?? '未授权真实凭据分发'}。客户端拉取到的配置不会包含真实密码或 UUID；只有对当前草稿单独确认后才会改变。`}
          />
        ) : (
          <div className="app-stack">
            <p className="app-muted">
              已对当前草稿与内容授权（{authorization?.reason ?? '已授权'}）。到期时间：
              <span className="mono">
                {' '}
                {authorization?.expiresAt ? formatDateTime(authorization.expiresAt) : '—'}
              </span>
            </p>
            <p className="app-muted mono app-note-inline">
              授权标识（摘要，不含凭据）：{authorization?.draftFingerprint?.slice(0, 12) ?? '—'} /{' '}
              {authorization?.contentDigest?.slice(0, 12) ?? '—'}
            </p>
          </div>
        )}
        <div className="app-row">
          <Button
            variant="primary"
            size="sm"
            disabled={!exportReady || !running || !needsRealCredentials || authorize.isPending}
            loading={authorize.isPending}
            onClick={() => void handleAuthorize()}
          >
            授权真实凭据分发
          </Button>
          <Button
            size="sm"
            variant="ghost"
            disabled={!authorized || revokeMutation.isPending}
            loading={revokeMutation.isPending}
            onClick={() => revokeMutation.mutate()}
          >
            撤销授权
          </Button>
        </div>
        {!needsRealCredentials && (
          <InlineNote>
            当前草稿仍是占位凭据，无需授权；只有关闭「凭据占位」并在此明确授权后才会分发真实凭据。
          </InlineNote>
        )}
        <InlineNote>
          授权只绑定当前草稿与实际渲染内容：草稿或节点变化、令牌重置、服务停止或重启、引擎重启、以及 10 分钟到期都会立即失效并回落占位凭据。本服务页不展示真实凭据（快速导出页在关闭占位后会显示），订阅地址请勿外发。
        </InlineNote>
      </Card>

      <Card
        title="拉取记录"
        meta="最近 30 天"
        actions={<span className="app-tag">{pulls.data?.total ?? 0} 条</span>}
      >
        {!pulls.data || pulls.data.items.length === 0 ? (
          <EmptyState compact title="还没有客户端拉取" description="服务启动后，客户端每次拉取（含令牌失效）都会记在这里。" />
        ) : (
          <div className="app-table app-table--pulls" role="table" aria-label="拉取记录">
            <div className="app-table__head" role="row">
              <span role="columnheader">时间</span>
              <span role="columnheader">客户端</span>
              <span role="columnheader">来源 IP</span>
              <span role="columnheader">模板</span>
              <span role="columnheader">结果</span>
            </div>
            {pulls.data.items.map((pull) => (
              <div className="app-table__row" role="row" key={pull.id}>
                <span role="cell">{formatDateTime(pull.at)}</span>
                <span role="cell">{pull.client}</span>
                <span role="cell" className="mono">
                  {pull.ip}
                </span>
                <span role="cell">{pull.template || '—'}</span>
                <span role="cell">
                  <StatusBadge
                    size="sm"
                    status={pull.status === 200 ? 'ok' : 'risk_blocked'}
                    label={`${pull.status} · ${pull.note}`}
                  />
                </span>
              </div>
            ))}
          </div>
        )}
      </Card>

      {confirmDialog}
    </div>
  )
}

/** 导出历史：记录表 + 按记录重建的内容预览。 */
function HistoryTab({ exportReady }: { exportReady: boolean }) {
  const exportsQuery = useExports(exportReady)
  const [opened, setOpened] = useState<{ record: ExportRecord; content: string } | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [regenNote, setRegenNote] = useState<string | null>(null)
  const queryClient = useQueryClient()
  const regenerate = useCreateExport()
  const { confirm, dialog: confirmDialog } = useConfirmDialog()
  const regenerateRecord = (record: ExportRecord) => {
    regenerate.mutate(
      {
        draft: {
          template: record.template,
          placeholder: record.credentialMode === 'placeholder',
          nodeIds: record.nodeIds,
          mixedPort: record.mixedPort ?? 7890,
          sortByScore: record.sortByScore ?? true,
        },
        confirmRealCredentials: record.credentialMode === 'real',
      },
      {
        onSuccess: (data) => {
          setRegenNote(
            `已按记录 ${record.id} 重新生成：${data.record.fileName}（${data.record.nodeCount} 个节点）`,
          )
          void queryClient.invalidateQueries({ queryKey: EXPORTS_KEY })
        },
        onError: (mutationError) => setError(errorMessage(mutationError)),
      },
    )
  }

  const open = useMutation({
    mutationFn: (id: string) => getExportRecord(id),
    onSuccess: (data) => setOpened({ record: data.record, content: data.content }),
    onError: (mutationError) => setError(errorMessage(mutationError)),
  })

  /**
   * 真实凭据记录的查看会按历史记录重建并显示真实密码 / UUID，必须先明确确认；
   * 占位记录直接查看，不额外加噪。取消时不发 GET 请求。
   */
  const handleOpen = async (record: ExportRecord) => {
    if (record.credentialMode === 'real') {
      const confirmed = await confirm({
        title: '查看真实凭据记录',
        testId: 'confirm-view-real',
        description: (
          <>
            <p className="app-muted">
              记录 {record.id} 当时使用真实凭据：查看操作会按历史记录重建配置文件，
              并在浏览器中显示真实密码 / UUID。
            </p>
            <p className="app-muted">
              <strong>确认后将显示真实凭据内容。</strong>
            </p>
          </>
        ),
        confirmLabel: '查看真实凭据内容',
      })
      if (!confirmed) return
    }
    open.mutate(record.id)
  }

  /**
   * 真实凭据记录的重新生成会再次把真实密码 / UUID 写进新文件，必须先明确确认；
   * 占位记录沿用原口径直接重发，不额外加噪。取消结算为 false，不发写请求。
   */
  const handleRegenerate = async (record: ExportRecord) => {
    if (record.credentialMode === 'real') {
      const confirmed = await confirm({
        title: '按真实凭据记录重新生成',
        testId: 'confirm-regenerate-real',
        description: (
          <>
            <p className="app-muted">
              记录 {record.id} 当时使用真实凭据：重新生成会按当时的模板「
              {templateLabel(record.template)}」与 {record.nodeIds.length} 个节点，再次把真实密码 /
              UUID 写入新的导出文件（0600），并新增一条导出记录。
            </p>
            <p className="app-muted">
              旧文件不会被删除或改写，仍然带有当时的真实凭据；请自行确认新文件的存放位置，
              不要外发或同步到公开位置。
            </p>
            <p className="app-muted">
              <strong>确认后立即写入真实凭据。</strong>
            </p>
          </>
        ),
        confirmLabel: '重新生成真实凭据文件',
      })
      if (!confirmed) return
    }
    regenerateRecord(record)
  }

  const records = exportsQuery.data?.items ?? []

  return (
    <div className="app-stack">
      <Card
        title="导出历史"
        actions={<span className="app-tag">{records.length} 条</span>}
      >
        {error && <Banner tone="danger" title="读取失败" description={error} />}
        {regenNote && (
          <span data-testid="regen-note">
            <Banner tone="success" title="重新生成完成" description={regenNote} />
          </span>
        )}
        {!exportReady ? (
          <EmptyState compact title="导出能力未就绪" description="引擎未上报 exports 能力。" />
        ) : records.length === 0 ? (
          <EmptyState
            compact
            title="还没有导出记录"
            description="每次「生成并下载」都会留下记录：模板、节点数、凭据口径与文件名。"
          />
        ) : (
          <div className="app-table app-table--exports" role="table" aria-label="导出历史">
            <div className="app-table__head" role="row">
              <span role="columnheader">编号</span>
              <span role="columnheader">时间</span>
              <span role="columnheader">模板</span>
              <span role="columnheader">节点数</span>
              <span role="columnheader">凭据</span>
              <span role="columnheader">校验</span>
              <span role="columnheader">操作</span>
            </div>
            {records.map((record) => (
              <div className="app-table__row" role="row" key={record.id}>
                <span role="cell" className="mono app-cell-ellipsis" title={record.id}>
                  {record.id}
                </span>
                <span role="cell">{formatDateTime(record.createdAt)}</span>
                <span role="cell">{record.template}</span>
                <span role="cell" className="mono">
                  {record.nodeCount}
                </span>
                <span role="cell">
                  {record.credentialMode === 'placeholder' ? '占位符' : '真实凭据'}
                </span>
                <span role="cell">
                  <StatusBadge size="sm" status="ok" label={formatDateTime(record.validatedAt)} />
                </span>
                <span role="cell">
                  <Button size="sm" variant="ghost" onClick={() => void handleOpen(record)}>
                    查看
                  </Button>
                  <Button
                    size="sm"
                    variant="ghost"
                    disabled={regenerate.isPending}
                    onClick={() => void handleRegenerate(record)}
                  >
                    重新生成
                  </Button>
                </span>
              </div>
            ))}
          </div>
        )}
      </Card>

      {opened && (
        <Card
          title={`导出记录 ${opened.record.id}`}
          subtitle={`${opened.record.fileName} · ${opened.record.nodeCount} 个节点 · ${
            opened.record.credentialMode === 'placeholder' ? '占位符' : '真实凭据'
          } · 端口 ${opened.record.mixedPort ?? 7890} · ${
            (opened.record.sortByScore ?? true) ? '按综合分排序' : '按节点管理顺序'
          }`}
          actions={
            <Button size="sm" variant="ghost" onClick={() => setOpened(null)}>
              关闭
            </Button>
          }
        >
          <pre className="app-code-block" aria-label="导出记录内容">
            {opened.content}
          </pre>
          <InlineNote>
            按记录重建沿用当时的模板、端口、节点顺序与凭据口径；不会再次落盘，也不会随后续检查结果变化。
          </InlineNote>
        </Card>
      )}

      {confirmDialog}
    </div>
  )
}


/** 表23 组级勾选：支持半选态（部分选中时 indeterminate）。 */
function GroupCheckbox({
  ariaLabel,
  checked,
  indeterminate,
  onToggle,
}: {
  ariaLabel: string
  checked: boolean
  indeterminate: boolean
  onToggle: () => void
}) {
  const ref = useRef<HTMLInputElement | null>(null)
  useEffect(() => {
    if (ref.current) ref.current.indeterminate = indeterminate
  }, [indeterminate])
  return (
    <input
      ref={ref}
      type="checkbox"
      aria-label={ariaLabel}
      checked={checked}
      onChange={onToggle}
    />
  )
}
