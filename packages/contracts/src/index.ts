/**
 * IPCheck 桌面应用的跨进程契约。
 *
 * 唯一接口契约来源是 packages/contracts/openapi.yaml；本文件只声明
 * M0 已落地的 HTTP / IPC 数据结构，字段与 Go engine 的 JSON 一一对应。
 */

export { API_ROUTES, type ApiRoute } from './generated/routes'

export const API_VERSION = 'v1' as const
export const APP_NAME = 'IPCheck 节点体检台'
export const APP_ID = 'app.ipcheck.desktop'

export type ApiErrorCode =
  | 'BAD_REQUEST'
  | 'UNAUTHORIZED'
  | 'FORBIDDEN_HOST'
  | 'NOT_FOUND'
  | 'METHOD_NOT_ALLOWED'
  | 'TASK_RUNNING'
  | 'SUBSCRIPTION_FETCH_FAILED'
  | 'SUBSCRIPTION_PARSE_FAILED'
  | 'SUBSCRIPTION_EMPTY'
  | 'SUBSCRIPTION_TOO_LARGE'
  | 'MIHOMO_START_FAILED'
  | 'MIHOMO_VALIDATE_FAILED'
  | 'RATE_LIMITED'
  | 'DISK_FULL'
  | 'DB_MIGRATION_FAILED'
  // M2 检查队列：既有任务在跑、节点无效、队列未就绪、任务不在运行中
  | 'CHECKS_BUSY'
  | 'CHECKS_UNAVAILABLE'
  | 'NO_VALID_NODES'
  | 'EMPTY_NODES'
  | 'NOT_RUNNING'
  | 'CHECK_START_FAILED'
  | 'STORE_UNAVAILABLE'
  | 'STREAM_UNSUPPORTED'
  | 'INTERNAL'

/**
 * PRD 5.4「请求错误码与返回值对照」的 18 条码值（15 条业务码 + 3 条既有返回值）。
 *
 * 码值语义照录 PRD，不得改动：界面按它选择文案与四段结构，引擎负责把内部
 * 实现码（CHECKS_BUSY …）换算成这里的契约码再下发。
 */
export type PrdErrorCode =
  | 'invalid_request'
  | 'unsupported_protocol'
  | 'parse_failed'
  | 'subscription_unreachable'
  | 'subscription_limit'
  | 'run_not_found'
  | 'run_busy'
  | 'ratelimit'
  | 'port_exhausted'
  | 'invalid_cron'
  | 'export_limit'
  | 'weights_not_100'
  | 'invalid_token'
  | 'lan_forbidden'
  | 'unknown_endpoint'
  | 'kernel_invalid'
  | 'readonly_mode'
  | 'backend_error'

export interface ApiErrorDetail {
  code: ApiErrorCode
  message: string
  /** PRD 契约码值；引擎的边缘码（PRD 未定义，如 QUEUE_FULL）没有这一项。 */
  prdCode?: PrdErrorCode
  /** PRD 四段结构里的「下一步」：界面直接显示，不自己拼文案。 */
  advice?: string
  details?: Record<string, unknown>
}

export interface ApiErrorBody {
  error: ApiErrorDetail
}

export interface HealthzResponse {
  ok: boolean
  version: string
  uptimeMs: number
}

export interface EngineCapabilities {
  subscriptions: boolean
  checks: boolean
  trends: boolean
  recommendations: boolean
  exports: boolean
  scheduler: boolean
  distribution: boolean
}

export interface EngineCounts {
  subscriptions: number
  nodes: number
  runs: number
}

/** 推荐门槛默认值，口径见 PRD 5.1.5「门槛说明条」。 */
export interface RecommendationThresholds {
  aiMinAvailable: number
  aiTotal: number
  maxLatencyMs: number
  minPurity: number
  minSpeedMbps: number
}

export interface EngineRuntimeInfo {
  dataDir: string
  logLevel: string
  maxNodeConcurrency: number
}

/**
 * 本机联网状态（PRD 5.1.1（1）② / 5.1.3）。
 *
 * 只有一个用途：勾选「AI 服务」发起检查前，判断要不要先弹离线确认。
 * 它不是检查结果，也不代表节点好坏——界面不得用它拼任何检测结论。
 */
export type NetworkState = 'online' | 'offline' | 'unknown'

export interface NetworkStatusResponse {
  state: NetworkState
  /**
   * 结论来源：local-interface=只枚举了本机网络接口（未向外部发起任何请求）；
   * unavailable=无法判定。unknown 必须按「问不到」处理，不能当成离线。
   */
  basis: 'local-interface' | 'unavailable'
  checkedAt: string
  /** 给人看的判定依据，不含目标地址与凭据。 */
  detail?: string
}

export interface EngineMeta {
  version: string
  apiVersion: string
  platform: string
  arch: string
  goVersion: string
  dev: boolean
  startedAt: string
  uptimeMs: number
  state: 'ready' | 'degraded'
  capabilities: EngineCapabilities
  counts: EngineCounts
  thresholds: RecommendationThresholds
  runtime: EngineRuntimeInfo
  /**
   * 只读降级（PRD 5.3.2(2)④）：内核校验未通过时为 true，写入接口一律 403
   * readonly_mode。读取与退出照常。
   */
  readonly?: boolean
  readonlyCause?: string
  readonlyReason?: string
}

export type EngineLifecycleStatus =
  | 'starting'
  | 'ready'
  | 'unavailable'
  | 'restarting'
  | 'stopped'

export interface EngineState {
  status: EngineLifecycleStatus
  restarts: number
  detail?: string
  /**
   * 是否还能手动重试（自动恢复次数耗尽或启动失败后为 true）。
   * 界面据此显示「重试」按钮，而不是让用户重启整个应用。
   */
  canRetry?: boolean
}

export type EngineMode = 'managed' | 'external'

/** preload 通过 `window.ipcheck.getConfig()` 返回；令牌只存在内存。 */
export interface AppConfig {
  apiBase: string
  token: string
  platform: string
  appVersion: string
  logsDir: string
  engineMode: EngineMode
}

export interface AppInfo {
  appVersion: string
  platform: string
  arch: string
  electronVersion: string
}

export interface WindowControlAction {
  action: 'minimize' | 'maximize' | 'close'
}

export const DEFAULT_THRESHOLDS: RecommendationThresholds = {
  aiMinAvailable: 2,
  aiTotal: 3,
  maxLatencyMs: 300,
  minPurity: 70,
  minSpeedMbps: 2,
}

/** M0 引擎不具备业务能力；UI 依据这些布尔值禁用入口，而不是假装可用。 */
export const M0_CAPABILITIES: EngineCapabilities = {
  subscriptions: false,
  checks: false,
  trends: false,
  recommendations: false,
  exports: false,
  scheduler: false,
  distribution: false,
}

/* ------------------------------------------------------------------ *
 * M1：订阅导入、节点与本地持久化
 *
 * 字段与 Go 侧 `store.Subscription` / `store.Node` / `subscription.Issue`
 * 的 JSON 标签一一对应，任何一侧改动都必须同步这里。
 * ------------------------------------------------------------------ */

export type SubscriptionKind = 'url' | 'paste' | 'file'

/**
 * 阶段 A：订阅下载的网络模式（设计 §5.1）。
 * system=跟随系统（经系统代理解析通道）；direct=受控直连（不显式用 HTTP/SOCKS
 * 代理，已有 TUN 仍可能接管流量，界面不得称为「绕过 VPN」）。
 */
export type SubscriptionNetworkMode = 'system' | 'direct'

/** 阶段 A：请求 UA 口径（设计 §6）。custom 需配合 customUA。 */
export type SubscriptionRequestProfile = 'clash' | 'generic' | 'custom'

/** 订阅的对外表示。`url` 是脱敏展示地址，以 `/***` 表示已隐藏的地址部分。 */
export interface Subscription {
  id: string
  name: string
  kind: SubscriptionKind
  url?: string
  enabled: boolean
  nodeCount: number
  lastError?: string
  createdAt: string
  updatedAt: string
  lastRefreshedAt?: string
  /** 自动更新频率（五段式 Cron）；空/缺省表示只手动更新（表29 更新频率）。 */
  updateCron?: string
  /** 下一次自动拉取时间（表29 下次更新 / 表30 订阅更新行）。 */
  nextUpdateAt?: string
  /** 更新后自动检查（表30 关联体检「是/否」）。 */
  autoCheck?: boolean
  /** 阶段 A：下载网络模式（缺省 system=跟随系统）。 */
  networkMode?: SubscriptionNetworkMode
  /** 阶段 A：请求 UA 口径（缺省 clash）。 */
  requestProfile?: SubscriptionRequestProfile
  /** 阶段 A：custom 口径下的自定义 UA（≤512 字符）。 */
  customUA?: string
}

/** Go 侧协议标识；界面文案见 PROTOCOL_LABELS。 */
export type NodeProtocol = 'ss' | 'vmess' | 'trojan' | 'vless' | 'hysteria2' | 'socks5'

export const PROTOCOL_LABELS: Record<NodeProtocol, string> = {
  ss: 'SS',
  vmess: 'VMess',
  trojan: 'Trojan',
  vless: 'VLESS',
  hysteria2: 'Hysteria2',
  socks5: 'SOCKS5',
}

/**
 * 节点的对外表示。
 *
 * 刻意命名为 `ProxyNode` 而不是 `Node`：后者是 DOM 的全局类型，同名会造成
 * 不易察觉的类型遮蔽。凭据只以 `hasCredential` 暴露，接口与界面都不返回明文。
 */
export interface ProxyNode {
  id: string
  subscriptionId: string
  name: string
  protocol: NodeProtocol
  host: string
  port: number
  transport?: string
  tls: boolean
  hasCredential: boolean
  /**
   * 地区代码（HK / JP / US…），由引擎从节点名里的旗帜/地区词推导。
   * 缺省或空串表示未知——未知地区不参与「按地区」检查范围，也不冒充某个地区。
   */
  region?: string
  createdAt: string
  updatedAt: string
  /**
   * 规范运行配置的结构版本；0 表示没有规范配置（旧数据，或本次未生成）。
   * 引擎始终返回该字段；历史快照缺省时按 0 处理（不当作参数完整）。
   * 规范配置原文（含密码、UUID、SNI、REALITY、WS 头）永远不出现在接口里。
   */
  runtimeConfigVersion?: number
  /**
   * 规范配置完整度：`canonical` 有完整执行参数；`incomplete` 本次未生成；
   * `legacy` 旧版本数据。只有 `canonical` 可以当作参数完整；缺省同样不作数。
   */
  configState?: 'canonical' | 'incomplete' | 'legacy'
  /** 配置修订最近一次真正变化的时间；缺省表示没有可比较的修订（旧数据）。 */
  configChangedAt?: string
  /** 是否必须刷新订阅或重新导入才能拿到完整执行参数；缺省视为 false。 */
  needsRefresh?: boolean
  /** needsRefresh 的原因说明：只说缺什么、该做什么，不含任何参数值。 */
  refreshReason?: string
}

/**
 * 「这条结果跑在旧参数上」的显式说明。
 *
 * 参数修订变化后，旧结果与推荐不会被改写（历史不可伪造），但必须带上这段说明，
 * 界面据此提示「需重新体检」，不能把旧结论当成现状。
 */
export interface ConfigStale {
  /** 配置修订发生变化的时刻（UTC RFC3339Nano）。 */
  changedAt: string
  /** 固定文案：「节点参数已更新，需重新体检」。 */
  message: string
}

/** 订阅里某一行的解析问题（行号从 1 开始）。 */
export interface ParseIssue {
  line: number
  /**
   * 字段级诊断的字段名（如 `reality.publicKey`、`mport`）。
   * 仅规范配置解析会产生；旧解析器的问题没有字段名。
   */
  field?: string
  reason: string
  kind: string
}

export interface ImportSubscriptionRequest {
  kind: SubscriptionKind
  /** 导入请求幂等编号；相同请求重试时沿用，内容变化后更换。 */
  clientRequestId?: string
  name?: string
  url?: string
  content?: string
  /** 阶段 A：下载网络模式（url 导入时可选，缺省 system）。 */
  networkMode?: SubscriptionNetworkMode
  /** 阶段 A：请求 UA 口径（缺省 clash）。 */
  requestProfile?: SubscriptionRequestProfile
  /** 阶段 A：custom 口径下的自定义 UA。 */
  customUA?: string
}

/** 阶段 A：下载诊断（已脱敏：不含完整 URL、正文、代理认证）。 */
export interface SubscriptionFetchDiagnostics {
  networkMode: SubscriptionNetworkMode
  requestProfile: SubscriptionRequestProfile
  proxyUsed?: string
  dnsResolution: string
  httpStatus?: number
  contentType?: string
  elapsedMs: number
}

/**
 * 源条目账目（设计 §6）：sourceCount = imported + duplicated + skipped。
 *
 * 每个实际协议条目只进入一个分类（空行/注释不算协议条目）：
 * - imported：完整解析且库中不存在同配置的新增条目；
 * - duplicated = parsedDuplicates（解析重复）+ storedDuplicates（库中已有
 *   同配置被更新——存储侧重复），两类分列统计；
 * - skipped：解析失败（畸形/不支持协议/缺字段）与字段级问题条目——它们的
 *   占位摘要可能落库待刷新，但不算已导入。
 * parsedKinds 保持既有含义（只统计解析成功节点的协议分布）；
 * sourceKinds 是源协议统计（含重复与不支持条目；失败条目按源 scheme/type
 * 的安全规范化 key 计数，别名统一为规范协议名，如 hy2 → hysteria2）。
 * accountingDegraded 为 true 表示「库中已有配置」对比失败：完整条目全部按
 * 新增计，imported 与存储侧重复无法区分，界面必须显式提示。
 */
export interface ImportSourceAccounting {
  sourceCount: number
  imported: number
  duplicated: number
  parsedDuplicates: number
  storedDuplicates: number
  skipped: number
  sourceKinds: Record<string, number>
  accountingDegraded: boolean
}

export interface ImportSubscriptionResponse extends ImportSourceAccounting {
  subscription: Subscription
  imported: number
  duplicated: number
  issues: ParseIssue[]
  nodes: ProxyNode[]
  parsedKinds: Record<string, number>
  source: { kind: string; url?: string }
  diagnostics?: SubscriptionFetchDiagnostics
}

/** 刷新订阅时「联动检查」的发起结果：失败必须可见，不能被静默吞掉。 */
export interface AutoCheckOutcome {
  started: boolean
  runId?: string
  code?: string
  message?: string
  advice?: string
}

export interface RefreshSubscriptionResponse extends ImportSourceAccounting {
  subscription: Subscription
  imported: number
  duplicated: number
  /** 本次快照替换中下线的节点数：上游删掉的节点必须如实可见。 */
  removed: number
  /** 解析成功条目的协议分布（与导入响应同口径）。 */
  parsedKinds: Record<string, number>
  issues: ParseIssue[]
  autoCheck?: AutoCheckOutcome
  diagnostics?: SubscriptionFetchDiagnostics
}

export interface SubscriptionListResponse {
  items: Subscription[]
  total: number
}

/** GET /api/v1/subscriptions/{id}/source-url：仅显式复制时返回库里的原始地址。 */
export interface SubscriptionSourceUrlResponse {
  url: string
}

export interface ProxyNodeListResponse {
  items: ProxyNode[]
  total: number
  matched: number
}

export interface UpdateSubscriptionRequest {
  name?: string
  /** 订阅地址（仅订阅链接类型可改）。 */
  url?: string
  enabled?: boolean
  /** 更新频率；空串表示只手动更新。 */
  updateCron?: string
  autoCheck?: boolean
  /** 阶段 A：下载网络模式（可选，仅更新提供的字段）。 */
  networkMode?: SubscriptionNetworkMode
  /** 阶段 A：请求 UA 口径。 */
  requestProfile?: SubscriptionRequestProfile
  /** 阶段 A：custom 口径下的自定义 UA。 */
  customUA?: string
}

/** 单次导入/粘贴内容的上限，与引擎的 4 MiB 限制保持一致。 */
export const MAX_SUBSCRIPTION_BYTES = 4 * 1024 * 1024

/** M1 引擎能力：只有订阅库与解析器真实可用，检查/趋势等仍未接入。 */
export const M1_CAPABILITIES: EngineCapabilities = {
  ...M0_CAPABILITIES,
  subscriptions: true,
}

/* ------------------------------------------------------------------ *
 * M2：检查任务队列、进度事件流与证据化结果
 *
 * 字段与 Go 侧 `check.Job` / `check.NodeResult` / `check.Evidence` 的
 * JSON 标签一一对应。任何一侧改动都必须同步这里。
 * ------------------------------------------------------------------ */

/**
 * 单次探测的判定结果。
 *
 * `unknown` 是**一等结果**，不是错误占位：超时、DNS 失败、TLS 校验失败、
 * 没有内核都会落在这里。界面必须如实显示「无法判定」，不允许改写成 ok。
 */
export type CheckStatus = 'ok' | 'restricted' | 'blocked' | 'unknown'

export type RunStatus = 'queued' | 'running' | 'done' | 'canceled' | 'failed' | 'interrupted'

/**
 * 运行模式（Word 表14）：增量复用 IP 画像缓存，全量刷新绕过缓存并刷新名单，
 * 离线重算只消费本地缓存（缓存缺失即 unknown，不发网络请求）。
 */
export type RunMode = 'incremental' | 'full-refresh' | 'offline-recalc'

/** 检查范围口径（Word 表14）。region 当前引擎无法解析，会明确返回 422。 */
export type RunScopeKind = 'all' | 'subscription' | 'region' | 'manual'

export interface RunScope {
  kind: RunScopeKind
  subscriptionId?: string
  regions?: string[]
  nodeIds?: string[]
}

/** 出口漂移结论（Word 5.2.2④）。只有存在上一次已完成检查时才有值。 */
export interface RunDrift {
  previousExitIp?: string
  changed: boolean
  /** 变化时为「本次检查检测到 IP 变化，纯净度已重新计算」，否则「与上次检查一致」。 */
  message: string
}

/** 一条「某次已完成检查的出口」记录（漂移基线）。 */
export interface NodeExitRecord {
  nodeId: string
  runId: string
  exitIp: string
  checkedAt: string
}

/** GET /api/v1/nodes/{id}/exit-history 的响应：最近两次已完成检查的对比。 */
export interface NodeExitHistoryResponse {
  nodeId: string
  current?: NodeExitRecord
  previous?: NodeExitRecord
  changed: boolean
  /** 没有可比基线时为空字符串（不编造「一致」）。 */
  message: string
  items: NodeExitRecord[]
}

/**
 * GET /api/v1/nodes/latest-results 的响应：按节点聚合的最近一次有结果检查
 * （Word 表7 八类信息列的数据源）。引擎只统计终态任务并保留 canceled/failed
 * 已有结果；没有任何检查历史时 results 是空对象——界面显示「未检测」，
 * 不得编造数据。
 */
export interface NodesLatestResultsResponse {
  generatedAt: string
  results: Record<string, RunNodeResult>
  /**
   * 键是节点 id：这些节点的配置修订在该条结果产生之后变化过，结果需重新体检。
   * 接口始终返回该字段（没有过期结果时是空对象）——界面不能把「缺省」当成
   * 「全部有效」。
   */
  configStale: Record<string, ConfigStale>
}

/** 一条探测证据：判定 + 可复核的原始依据（状态码、耗时、详情）。 */
export interface CheckEvidence {
  status: CheckStatus
  httpStatus?: number
  latencyMs: number
  detail?: string
  ip?: string
  mbps?: number
}

/**
 * 单个纯净度维度的测量事实（与 Go 侧 purity.Measurement 的 JSON 一一对应）。
 *
 * `status` 是协议值：hit / miss / unknown / stale-hit / stale-miss。
 * 只有 hit/miss 是「已测量」；unknown 与 stale-* 都表示未测量——
 * 未知不等于未命中，任何展示层都不得把它当成清白证明。
 */
export interface PurityMeasurement {
  status: string
  /** 逐条计数维度（DNSBL / 滥用投诉）命中时的条数；其余维度为 1。 */
  count?: number
  detail?: string
}

/** 出口 IP 的 Tor 画像结论（Go 侧 check.TorVerdict）。 */
export interface TorVerdict {
  /** hit / miss / unknown / stale-hit / stale-miss */
  status: string
  detail?: string
}

/**
 * 四个外部纯净度数据源的一次测量事实（Go 侧 purity.Facts）。
 *
 * 执行器只采集事实，评分（六维扣分、评级、IP 类型）由服务端统一计算：
 * 这样「一套口径」不会在执行器与推荐层之间漂移。
 * 历史任务没有这四个字段，所以整体是可选的。
 */
export interface PurityFacts {
  datacenterAsn: PurityMeasurement
  dnsbl: PurityMeasurement
  abuse: PurityMeasurement
  regCountry: PurityMeasurement
}

/** 单个节点的检查结果。每个 `CheckEvidence` 都自带证据，没有证据就没有 ok。 */
export interface RunNodeResult {
  nodeId: string
  nodeName: string
  protocol: string
  status: CheckStatus
  exitIp?: CheckEvidence
  ai?: Record<string, CheckEvidence>
  streaming?: Record<string, CheckEvidence>
  /** Google 204 连通性探针（Go 侧 NodeResult.Google 一并落库；表7「Google」列）。 */
  google?: CheckEvidence
  purity?: CheckEvidence
  speed?: CheckEvidence
  /** Tor 画像结论；缺省表示本次没跑画像（未测量，不是「未命中」）。 */
  torExit?: TorVerdict
  /** 四个外部纯净度维度的实测事实；缺省表示未采集（历史任务没有该字段）。 */
  purityFacts?: PurityFacts
  /** 出口漂移标记；缺省表示没有可比基线（首次检查）或本次没拿到出口。 */
  drift?: RunDrift
  /** 离线重算：结论来自哪次检查的本地缓存（不是本次现场探测）。 */
  recalculated?: boolean
  cacheRunId?: string
  /** 节点级失败原因（例如内核未安装）。有值时不代表探测成功。 */
  error?: string
  durationMs: number
}

export interface RunJob {
  id: string
  status: RunStatus
  createdAt: string
  startedAt: string
  finishedAt?: string
  total: number
  completed: number
  results: RunNodeResult[]
  error?: string
  speedTest: boolean
  /** 任务口径（Word 表14）；历史任务由引擎补默认值。 */
  runMode?: RunMode
  scope?: RunScope
  checkItems?: string[]
  speedVolumeMb?: number
  /** 排队位置（1 起）；缺省表示不在排队。 */
  queuePosition?: number
  /**
   * 触发方式（Word 表13）：manual=界面手动发起，schedule=定时任务，
   * subscription-auto-check=订阅拉取后的关联体检；缺省为旧任务（引擎当时未记录）。
   */
  trigger?: string
  /**
   * INT-03: 终态和失败记录均未落库，可在当前进程中补写。
   * 展示时需明确告知结果尚未持久化，提供重试入口。
   */
  persistencePending?: boolean
}

export interface RunListResponse {
  items: RunJob[]
  total: number
}

export interface CreateRunRequest {
  /** 客户端生成的幂等键：超时后重试时复用同一键，避免重复创建检查。 */
  clientRequestId?: string
  /** 手动选择的节点；与 scope 同时存在时两者必须一致（引擎会校验）。 */
  nodeIds?: string[]
  /** 可选能力：关掉时不下发测速请求，结果里也没有 speed。 */
  speedTest?: boolean
  /** 检查范围缺省时按 nodeIds 推成手动选择，都没有则「全部节点」。 */
  scope?: RunScope
  /** 检查项：ai / streaming / purity / speed；缺省为前三项（Word 默认）。 */
  checkItems?: string[]
  /** 单节点测速下载量（10 / 25 / 50 MB），缺省 10 MB。 */
  speedVolumeMB?: number
  /** 运行模式，缺省 incremental。 */
  runMode?: RunMode
}

/** SSE 事件类型：首个事件可能是 queued（排队中），`finished` 之后流会关闭。 */
export type RunEventType = 'queued' | 'started' | 'progress' | 'finished'

export interface RunEvent {
  /** 单调递增的事件序号，用于 `Last-Event-ID` 断线重连补齐。 */
  id: number
  type: RunEventType
  job: RunJob
}

/** M2 引擎能力：检查队列与事件流真实可用，趋势/推荐等仍未接入。 */
export const M2_CAPABILITIES: EngineCapabilities = {
  ...M1_CAPABILITIES,
  checks: true,
}

/* ------------------------------------------------------------------ *
 * M4：推荐、导出与本地分发
 *
 * 字段与 Go 侧 recommend / export / distribute 的 JSON 标签一一对应。
 * 推荐结论永远带拆解：分数没有解释就不展示。
 * ------------------------------------------------------------------ */

/** 一维评分拆解：分值、满分、是否参与（未测速时速度维 Measured=false）。 */
export interface RecommendationDimension {
  key: string
  label: string
  score: number
  max: number
  measured: boolean
  detail: string
}

/**
 * 纯净度评分拆解的一行（Word 表9「评分拆解」）。
 *
 * `measured=false` 表示这一维**未测量**：既不产生扣分，也不代表「未命中」。
 * `deducted` 恒在 [0,100]：条数极大时按扣满 100 计（与下限 0 等价），
 * 因此 `count × unitDeduct` 与 `deducted` 只在未扣满时严格相等。
 */
export interface PurityBreakdownItem {
  /** datacenter-asn | proxy-vpn | dnsbl | tor-exit | abuse | reg-country */
  key: string
  label: string
  /** hit | miss | unknown | stale-hit | stale-miss（协议值原样上送） */
  status: string
  measured: boolean
  count: number
  unitDeduct: number
  deducted: number
  detail: string
}

/**
 * 纯净分（Word 5.2.2① / 表9）：六维扣分、100 起扣、下限 0，并给出评级与 IP 类型。
 *
 * 三种语义必须靠字段区分，不能只看 `score`：
 * - `measured=false` → 六维全部未测量，`score` 只是占位，界面显示「—」；
 * - `measured=true` 且 `limited=true` → 仍有维度未测量。未测量只可能扣分、
 *   不可能加分，所以 `score`/`rating` 是**上限**而不是确定结论：
 *   界面必须显示成「≤N」并把未测量维度并列展示，不得直接写「100 · 极净」；
 * - `limited=false` → 六维全部实测，`score`/`rating` 才是确定结论。
 *
 * `available=false` 表示基础纯度（出口一致 + 无代理头泄漏）没有实测通过，
 * 纯净度这一维不参与综合分。
 *
 * `finalScore` 与 `score` 恒等（表9「最终得分」行：与顶部纯净分一致）。
 */
export interface PurityScore {
  score: number
  finalScore: number
  measured: boolean
  available: boolean
  /** true 表示 score/rating 是上限（还有维度未测量），不是确定结论。 */
  limited: boolean
  /** 中文评级：极净 / 干净 / 一般 / 高风控 / — */
  rating: string
  /** extreme-clean | clean | fair | high-risk | unknown */
  ratingKey: string
  /** datacenter | residential | local | unknown */
  ipType: string
  ipTypeLabel: string
  basis: string[]
  deductions: string[]
  unmeasured: string[]
  breakdown: PurityBreakdownItem[]
}

export interface RecommendationCandidate {
  nodeId: string
  nodeName: string
  protocol: string
  exitIp?: string
  rank: number
  total: number
  ai: RecommendationDimension
  latency: RecommendationDimension
  purityDimension: RecommendationDimension
  speed: RecommendationDimension
  purity: PurityScore
  latencyMs: number
  mbps?: number
  eligible: boolean
  /** 未通过门槛的人话原因（可多条）；空数组表示入选。 */
  reasons?: string[]
}

export interface RecommendationReport {
  generatedAt: string
  runId?: string
  runFinishedAt?: string
  thresholds: RecommendationThresholds
  evaluated: number
  eligible: number
  candidates: RecommendationCandidate[]
  nonCandidates: RecommendationCandidate[]
  explain: string[]
}

export interface RecommendationsResponse {
  /** false = 还没有跑过检查；此时 report 是空报告，不是假数据。 */
  hasRun: boolean
  runId?: string
  report: RecommendationReport
  /**
   * 配置修订失效段（B2 已由后端返回）：key 是节点 ID。
   * 出现在这里的节点的推荐基于旧参数，前端应提示重新体检；
   * 空对象表示没有过期结果。引擎始终返回该字段；类型上保持可选是
   * 历史 mock/夹具的兼容口径（与 ProxyNode 摘要字段同款处理），
   * 消费方必须用可选链读取、缺省视为空。
   */
  configStale?: Record<string, ConfigStale>
}

export type ExportTemplate = 'minimal' | 'proxies' | 'full'

/** 导出草稿：模板 + 凭据占位 + 已选节点 + 排序，三个 Tab 共享。 */
export interface ExportDraft {
  template: ExportTemplate
  /** true/缺省 = 写占位凭据；false = 写真实凭据（生成时必须显式确认）。 */
  placeholder?: boolean
  nodeIds: string[]
  mixedPort?: number
  sortByScore?: boolean
}

export interface ExportPreviewResponse {
  content: string
  fileName: string
  credential: 'placeholder' | 'real'
  /** 结构校验结果（proxies 必需字段、mixed-port、rules）；不是 mihomo 内核校验。 */
  valid: boolean
  validationError?: string
}

export interface ExportRecord {
  id: string
  createdAt: string
  template: ExportTemplate
  nodeCount: number
  credentialMode: 'placeholder' | 'real'
  fileName: string
  validatedAt: string
  /** 用户当时选择的节点顺序。 */
  nodeIds: string[]
  /** 生成时使用的监听端口；缺省 = v3 之前的历史记录，按 7890 回落。 */
  mixedPort?: number
  /** 生成时是否按综合分排序；缺省 = 老记录，按「按综合分排序」回落。 */
  sortByScore?: boolean
  /** 实际写入 proxies 的节点顺序（排序后的结果），历史重建以它为准。 */
  resolvedNodeIds?: string[]
}

export interface ExportListResponse {
  items: ExportRecord[]
  total: number
}

export interface ExportCreateResponse {
  record: ExportRecord
  content: string
  fileName: string
  path: string
}

/**
 * 「仅下载预览」的落盘结果：与「生成并下载」共用 export.WriteFile 的可信路径，
 * 但不写入导出历史。fileMode / dirMode 是落盘后重新 Stat 核验过的实际权限。
 */
export interface ExportSaveResponse {
  path: string
  fileName: string
  content: string
  credential: 'placeholder' | 'real'
  fileMode: '0600'
  dirMode: '0700'
}

/**
 * 本地分发对「真实凭据」的授权视图。服务端用与每次拉取完全相同的判定生成，
 * 因此界面不会比实际行为更乐观；未授权或失效时服务端一律回落占位凭据。
 */
export interface DistributionAuthorization {
  realCredentialsAuthorized: boolean
  /** 已授权 / 未授权真实凭据分发 / 授权已过期 / 草稿已变化 / 分发内容已变化 … */
  reason: string
  scope: string
  /** 绑定当前草稿的稳定指纹（摘要，不含凭据）。 */
  draftFingerprint?: string
  /** 绑定实际渲染内容的稳定摘要（不含凭据）。 */
  contentDigest?: string
  expiresAt?: string
}

export interface DistributionStatus {
  running: boolean
  port?: number
  address?: string
  url?: string
  token: string
  /** true = 端口被占用后顺延，界面必须提示「订阅地址已变更」。 */
  portShifted: boolean
  startedAt?: string
  requestedPort?: number
  /** 当前监听范围：loopback = 仅本机 127.0.0.1（默认），lan = 局域网（主机为本机真实局域网 IPv4）。 */
  listenScope?: 'loopback' | 'lan'
  /**
   * LAN 模式但本机没有可用局域网 IPv4：此时 address/url 为空（绝不返回 0.0.0.0），
   * 界面据此如实提示「未检测到局域网地址」。
   */
  lanAddressUnavailable?: boolean
  authorization?: DistributionAuthorization
}

/** 只允许这一种授权范围，避免其它确认标志被误当成真实凭据分发授权。 */
export const DISTRIBUTION_REAL_CREDENTIALS_SCOPE = 'distribution.real-credentials' as const

export interface DistributionAuthorizeResponse {
  authorized: boolean
  scope: string
  credential: 'real'
  draftFingerprint: string
  contentDigest: string
  expiresAt: string
}

export interface DistributionRevokeResponse {
  authorized: false
  revoked: true
}

export interface PullRecord {
  id: string
  at: string
  client: string
  ip: string
  template: string
  status: number
  note: string
}

export interface PullRecordListResponse {
  items: PullRecord[]
  total: number
  retentionDays: number
}

/** M4 引擎能力：推荐、导出、分发真实可用（定时任务仍属 M5）。 */
export const M4_CAPABILITIES: EngineCapabilities = {
  ...M2_CAPABILITIES,
  recommendations: true,
  exports: true,
  distribution: true,
}

/* ------------------------------------------------------------------ *
 * M5：设置五组、定时任务（五段式 Cron）、备份恢复
 * ------------------------------------------------------------------ */

/** 检查项，与 PRD 5.1.7（2）① 弹窗的复选组一一对应。 */
export type CheckItem = 'ai' | 'streaming' | 'purity' | 'speed'

/** 检查范围：全部节点 / 仅 AI 可用节点。 */
export type ScheduleScope = 'all' | 'ai-available'

/** 一条定时检查任务；`cron` 是五段式（分 时 日 月 周），按系统时区执行。 */
export interface ScheduleEntry {
  id: string
  name: string
  enabled: boolean
  cron: string
  checkItems: CheckItem[]
  scope: ScheduleScope
  nextRunAt: string
  lastRunAt?: string
  lastRunId?: string
  lastStatus?: string
  lastError?: string
  /** 休眠唤醒时被合并掉（没有重复执行）的触发次数。 */
  misfireMerged: number
  /** 当前范围实际覆盖的节点数（表30「范围 + 覆盖数」；仅 AI 可用节点也给出真实值）。 */
  coverage?: number
  createdAt: string
  updatedAt: string
}

/** 调度器状态，界面与托盘共用同一份口径。 */
export interface SchedulerState {
  total: number
  enabled: number
  queued: number
  running: boolean
  nextRunAt?: string
  timezone: string
  misfireGraceSeconds: number
  lastResult?: string
  /** 订阅更新队列（表30 双队列定位）。 */
  subscriptionTotal: number
  subscriptionEnabled: number
  subscriptionNextRunAt?: string
}

/** POST /api/v1/settings/cache/clear-profiles 的响应。 */
export interface ClearProfilesResponse {
  deleted: number
}

export interface ScheduleListResponse {
  items: ScheduleEntry[]
  total: number
  scheduler: SchedulerState
}

export interface ScheduleCreateRequest {
  name: string
  cron: string
  checkItems: CheckItem[]
  scope: ScheduleScope
  enabled?: boolean
}

export interface ScheduleRunResponse {
  runId: string
  schedule: ScheduleEntry
}

/** 「运行参数」Tab：六项，修改后下次启动引擎生效。 */
export interface SettingsRun {
  mihomoPath: string
  testPort: number
  listenPortStart: number
  nodeConcurrency: number
  connectTimeout: number
  requestTimeout: number
}

/** 「检查端点」Tab：五个可编辑目标。 */
export interface SettingsEndpoints {
  google: string
  chatgpt: string
  claude: string
  gemini: string
  speedTest: string
}

/** 综合分四维权重，合计必须为 100。 */
export interface SettingsScoring {
  aiMax: number
  latencyMax: number
  purityMax: number
  speedMax: number
}

/** 「缓存与数据」Tab 的两项数值配置。 */
export interface SettingsData {
  ipCacheDays: number
  torListHours: number
}

/** 「安全」Tab 可写偏好（局域网访问：保存后引擎即时切换分发服务监听范围）。 */
export interface SettingsSecurity {
  lanAccess: boolean
}

export interface SettingsSecurityView {
  listenAddr: string
  tokenMasked: string
  /**
   * 分发服务当前**真实**监听 LAN（running 且 listenScope=lan）。
   * 服务未启动或切换失败时为 false——不把「偏好已保存」冒充「已生效」。
   */
  lanAccessApplied: boolean
  /** 设置里已保存的局域网访问偏好（与真实监听分开上报）。 */
  lanAccessSaved?: boolean
  /** 分发服务当前是否在运行；false + 已保存偏好 = 「已保存，下次启动生效」。 */
  distributionRunning?: boolean
  /** 最近一次局域网监听切换的失败原因；成功应用后清除。 */
  lanApplyError?: string
  tokenNote: string
}

export interface AppSettings {
  run: SettingsRun
  endpoints: SettingsEndpoints
  scoring: SettingsScoring
  data: SettingsData
  security: SettingsSecurity
}

export interface SettingsStats {
  nodes: number
  subscriptions: number
  runs: number
  schedules: number
  dbBytes: number
  /** IP 画像缓存条数（表35 四卡之一）。 */
  ipProfiles: number
}

export interface SettingsResponse {
  settings: AppSettings
  defaults: AppSettings
  updatedAt?: string
  /** 已保存但需要重启引擎才生效的字段。 */
  pendingRestart: string[]
  /** 当前构建只记录、尚未有消费方的字段。 */
  recordedOnly: string[]
  scheduler: SchedulerState
  security: SettingsSecurityView
  stats: SettingsStats
}

export interface BackupRestoreResponse {
  result: {
    settingsApplied: boolean
    /** 备份里带了门槛才为 true；旧备份没有门槛时保持库里原值。 */
    thresholdsApplied: boolean
    schedulesRestored: number
    schedulesReplaced: number
  }
  settings: SettingsResponse
}

/**
 * 备份落盘结果。文件由引擎写进数据目录下的 `backups/`（目录 0700、文件 0600），
 * 渲染层只拿到路径，自己不做任何文件写入。
 */
export interface BackupSaveResponse {
  path: string
  fileName: string
  dir: string
  bytes: number
  createdAt: string
}

/** PRD 给的三个预设频率，界面下拉直接用；自定义时校验五段式。 */
export const CRON_PRESETS = [
  { label: '每天 09:00', cron: '0 9 * * *' },
  { label: '每 6 小时', cron: '0 */6 * * *' },
  { label: '每周一 10:00', cron: '0 10 * * 1' },
] as const

/** 检查项的中文标签，列表与弹窗共用，避免两处各写一份。 */
export const CHECK_ITEM_LABELS: Record<CheckItem, string> = {
  ai: 'AI 服务',
  streaming: '流媒体',
  purity: '纯净度',
  speed: '测速',
}

/** 五段式 Cron 的前端校验：字段数与每段取值都和引擎同一口径。 */
export function validateCron(expr: string): string | null {
  const fields = expr.trim().split(/\s+/)
  if (fields.length !== 5) {
    return 'Cron 需要是 5 个字段（分 时 日 月 周），例如 0 9 * * *'
  }
  const ranges: Array<[number, number, string]> = [
    [0, 59, '分钟'],
    [0, 23, '小时'],
    [1, 31, '日期'],
    [1, 12, '月份'],
    [0, 7, '星期'],
  ]
  for (const [index, field] of fields.entries()) {
    const entry = ranges[index]
    if (!entry) return 'Cron 需要是 5 个字段（分 时 日 月 周），例如 0 9 * * *'
    const [min, max, label] = entry
    for (const part of field.split(',')) {
      const range = part.split('/')[0] ?? ''
      if (range === '*' || range === '') continue
      const bounds = range.split('-')
      if (bounds.length > 2) return `${label}字段不合法：${field}`
      for (const bound of bounds) {
        const value = Number(bound)
        if (!Number.isInteger(value) || value < min || value > max) {
          return `${label}字段必须是 ${min}–${max} 的整数，当前「${bound}」`
        }
      }
    }
  }
  return null
}

/** M5 引擎能力：定时任务可用（设置与备份随之可用）。 */
export const M5_CAPABILITIES: EngineCapabilities = {
  ...M4_CAPABILITIES,
  scheduler: true,
}
