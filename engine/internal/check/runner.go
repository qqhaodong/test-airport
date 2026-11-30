// Package check 是单任务检查队列：同一时刻只跑一个任务，进度靠事件流推进。
//
// 为什么必须单任务：每个任务都要独占一份内核进程与 listener 端口，并发跑两个任务
// 会互相抢端口、抢 CPU，测速还会互相污染。这里用一把状态机硬性保证「只有一个 active」，
// 第二个请求直接 409，而不是排队偷偷并发。
package check

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"ipcheck/engine/internal/purity"
)

// Status 是任务状态。
type Status string

const (
	// StatusQueued 表示任务已受理、正在等前一个任务跑完（全局串行 + 排队位置）。
	StatusQueued Status = "queued"
	// StatusRunning 表示任务正在跑。
	StatusRunning Status = "running"
	// StatusDone 表示任务正常结束。
	StatusDone Status = "done"
	// StatusCanceled 表示被调用方取消。
	StatusCanceled Status = "canceled"
	// StatusFailed 表示任务级失败（例如内核不可用）。
	StatusFailed Status = "failed"
	// StatusInterrupted 只出现在**从数据库读回来的历史任务**上：上次进程退出时
	// 它还没结束，启动对账把它改成这个状态。Runner 永远不会产生它——
	// 值必须与 store.RunStatusInterrupted 一致（check 不依赖 store，故各留一份）。
	StatusInterrupted Status = "interrupted"
)

var (
	// ErrBusy 表示已有任务在跑且排队已满：单任务队列不接受并发。
	ErrBusy = errors.New("check: 已有检查任务在运行")
	// ErrQueueFull 表示排队任务已达上限：继续挤进来会让内存与「排队位置」失真。
	ErrQueueFull = errors.New("check: 检查任务排队已满")
	// ErrNotFound 表示任务不存在。
	ErrNotFound = errors.New("check: 任务不存在")
	// ErrNoNodes 表示没有可检查的节点。
	ErrNoNodes = errors.New("check: 没有可检查的节点")
	// ErrRunnerClosed 表示引擎已进入关闭流程，不再接受新任务。
	ErrRunnerClosed = errors.New("check: 引擎正在关闭，不再接受新的检查任务")
)

// maxRetainedJobs 是内存里保留的任务上限（含结果与事件）。
// 检查结果在 M3 才会落库，此之前必须给内存结构一个明确边界。
const maxRetainedJobs = 100

// maxQueuedJobs 是排队上限：全局串行下一次任务动辄几分钟，排队无限增长
// 只会让「排队位置」这个承诺变得没有意义。
const maxQueuedJobs = 20

// NodeRef 是一个待检查节点的最小信息（不含凭据）。
type NodeRef struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Protocol string `json:"protocol"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
}

// NodeResult 是单节点的检查结果。每个字段都带证据，没有证据就是 unknown。
type NodeResult struct {
	NodeID    string               `json:"nodeId"`
	NodeName  string               `json:"nodeName"`
	Protocol  string               `json:"protocol"`
	Status    string               `json:"status"`
	ExitIP    *Evidence            `json:"exitIp,omitempty"`
	AI        map[string]*Evidence `json:"ai,omitempty"`
	Streaming map[string]*Evidence `json:"streaming,omitempty"`
	Google    *Evidence            `json:"google,omitempty"`
	Purity    *Evidence            `json:"purity,omitempty"`
	Speed     *Evidence            `json:"speed,omitempty"`
	TorExit   *TorVerdict          `json:"torExit,omitempty"`
	// PurityFacts 是四个外部纯净度数据源（机房 ASN / DNSBL / 滥用投诉 / 注册国一致性）
	// 的一次测量事实。执行器只负责如实采集，六维扣分与评级全部由 purity 包一处计算。
	// nil 表示本次没有采集（所有外部维度都未测量）——评分层不得据此推断「未命中」。
	PurityFacts *purity.Facts `json:"purityFacts,omitempty"`
	// Drift 是本次出口与该节点上一次已完成检查的对比（Word 5.2.2④）。
	// nil 表示没有可比基线（首次检查）或本次没拿到出口——不编造「一致」。
	Drift *Drift `json:"drift,omitempty"`
	// Recalculated 表示这条结果来自离线重算的本地缓存，不是本次现场探测。
	// 界面必须据此说明「结论是复用的」，不能把旧结果当成本次实测。
	Recalculated bool `json:"recalculated,omitempty"`
	// CacheRunID 是离线重算所用缓存来自哪次检查（可追溯，不参与评分）。
	CacheRunID string `json:"cacheRunId,omitempty"`
	Error      string `json:"error,omitempty"`
	DurationMS int64  `json:"durationMs"`
}

// TorVerdict 是出口 IP 的 Tor 画像结论（attempt3/rework2：结构化承载，不再靠
// 纯度 detail 字符串拼接——那会把真实 Tor 命中误归因为「代理特征泄漏」）。
//
// 状态口径（供评分层与展示层使用）：
//   - hit：新鲜名单判定命中——可计 Tor 出口扣分；
//   - miss：新鲜名单判定未命中——Tor 维度已实测；
//   - unknown：画像不可用（名单超过刷新周期未成功刷新，或拉取失败）——
//     Tor 维度保持未测，评分层不得扣分，也不得写成实测依据（任务
//     tor-freshness：超期名单不做确定结论）。
//
// stale-hit / stale-miss 常量保留作协议兼容（透传层语义不变：不扣分、如实
// 说明），但当前装配层（main.ipProfileAdapter）不再产生它们——名单超期
// 未成功刷新一律映射 unknown。
// nil（字段缺省）同样表示未测：没有画像能力或本次没跑纯度检查。
// 基础「出口一致 + 无头泄漏」的纯度 ok 绝不等于 Tor 已验证。
type TorVerdict struct {
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// Tor 结论状态常量。
const (
	TorHit       = "hit"
	TorMiss      = "miss"
	TorStaleHit  = "stale-hit"
	TorStaleMiss = "stale-miss"
	TorUnknown   = "unknown"
)

// Evidence 是探测证据的通用载体（避免 check 反向依赖 probe 的具体类型）。
type Evidence struct {
	Status     string  `json:"status"`
	HTTPStatus int     `json:"httpStatus,omitempty"`
	LatencyMS  int64   `json:"latencyMs"`
	Detail     string  `json:"detail,omitempty"`
	IP         string  `json:"ip,omitempty"`
	Mbps       float64 `json:"mbps,omitempty"`
}

// Job 是一次检查任务。
type Job struct {
	ID              string       `json:"id"`
	ClientRequestID string       `json:"clientRequestId,omitempty"`
	Status          Status       `json:"status"`
	CreatedAt       time.Time    `json:"createdAt"`
	StartedAt       time.Time    `json:"startedAt"`
	FinishedAt      time.Time    `json:"finishedAt,omitempty"`
	Total           int          `json:"total"`
	Completed       int          `json:"completed"`
	Results         []NodeResult `json:"results"`
	Error           string       `json:"error,omitempty"`
	// SpeedTest 表示本任务是否包含测速（可选能力）。
	SpeedTest bool `json:"speedTest"`
	// Options 记录这次任务实际开了哪几类探针，供界面与测试核对
	// 「用户勾的检查项」与「真正跑的探针」是不是同一件事。
	Options Options `json:"options"`
	// RunMode / Scope / CheckItems / SpeedVolumeMB 是 Word 表14 的四项任务口径。
	// 落库后即便实现细节变了，也能解释「这次为什么这么跑、后果多大」。
	RunMode       RunMode  `json:"runMode"`
	Scope         Scope    `json:"scope"`
	CheckItems    []string `json:"checkItems"`
	SpeedVolumeMB int      `json:"speedVolumeMb"`
	// Trigger 是触发方式（Word 表13「触发方式」列）：manual=界面手动发起，
	// schedule=定时任务，subscription-auto-check=订阅拉取后的关联体检。
	// 取自 Spec.QueuedBy；空值表示旧任务（落库时还没有这个字段），界面显示「—」。
	Trigger string `json:"trigger,omitempty"`
	// QueuePosition 是排队位置（1 起）；0 表示不在排队（已在跑或已结束）。
	// 全局串行下「排第几」必须能查，否则用户只看到转圈。
	QueuePosition int       `json:"queuePosition,omitempty"`
	QueuedAt      time.Time `json:"queuedAt,omitempty"`
	// persistSeq：Runner.publishLocked 盖上的持久化版本号（不入 JSON 载荷）——
	// f623 Q1 用它在落库前判断快照是否仍是最新状态，防迟到旧回调回退新状态。
	persistSeq uint64 `json:"-"`
	// slots / slotsFilled 是并发执行的结果槽位（与 Spec.Nodes 同序，不入 JSON）：
	// 按索引归位而不是按完成顺序 append——并发下完成顺序不确定，界面、报告与
	// 评分都必须拿到稳定顺序。Results 始终只包含已归位的结果，长度即进度。
	slots       []NodeResult `json:"-"`
	slotsFilled []bool       `json:"-"`
}

// clone 必须保证 Results 永远是非 nil 的 slice。
//
// append([]NodeResult(nil), emptySlice...) 在 0 个元素时返回 nil，JSON 会序列化成
// `"results":null`；前端直接读 job.results.length 就会 TypeError。按长度 make 后，
// 运行中（0 个结果）也得到 []NodeResult{}，序列化成 `"results":[]`。
func (j Job) clone() Job {
	copied := j
	copied.Results = make([]NodeResult, len(j.Results))
	copy(copied.Results, j.Results)
	// 槽位是执行期的内部结构，快照只带已经归位的结果。
	copied.slots = nil
	copied.slotsFilled = nil
	return copied
}

// Executor 跑单个节点。实现方负责「起 listener → 探测 → 回收 listener」。
// 用接口而不是直接耦合内核，是为了让队列/取消/SSE 能被确定性测试。
type Executor interface {
	Run(ctx context.Context, node NodeRef, options Options) NodeResult
}

// JobPreparer 是可选的执行器能力：每次任务开始前重装运行配置。
//
// 有这一层的理由：PRD 5.1.7（3）说运行参数在「下一次任务开始时」生效，
// 所以端点、超时、端口池都得在 Start 里重装一次，而不是只在引擎启动时装配。
type JobPreparer interface {
	PrepareJob()
}

// Options 是任务级开关：决定这次检查跑哪几类探针。
//
// 这四个开关必须真实生效：PRD 5.1.7（2）的「检查项」是用户选的执行范围，
// 只把其中一个传下去、其余忽略，等于让界面上的勾选变成装饰。
// 未开启的维度**不探测**，节点状态按「没证据就不给 ok」如实落到 unknown。
type Options struct {
	AI        bool `json:"ai"`
	Streaming bool `json:"streaming"`
	Purity    bool `json:"purity"`
	SpeedTest bool `json:"speedTest"`
	// RunMode 决定缓存与网络边界（默认增量）。执行器据此决定是否复用画像、
	// 是否强制刷新名单；离线重算根本不会走到执行器。
	RunMode RunMode `json:"runMode,omitempty"`
	// SpeedVolumeMB 是单节点测速下载量（10 / 25 / 50，默认 10）。
	SpeedVolumeMB int `json:"speedVolumeMb,omitempty"`
}

// FullOptions 是「四类全跑」口径：手动检查没指定检查项时用它，
// 保持 M1 以来「一次完整体检」的默认行为。
func FullOptions() Options {
	return Options{AI: true, Streaming: true, Purity: true, SpeedTest: true}
}

// Spec 是一次检查的完整口径：节点、探针开关、运行模式、范围、检查项、测速体积。
//
// 为什么不让调用方自己拼 Job：默认值、校验与「口径四件套」的一致性必须由
// 队列一处保证，否则界面与定时任务会各自解释一遍 Word 表14。
type Spec struct {
	Nodes           []NodeRef
	Options         Options
	Scope           Scope
	CheckItems      []string
	SpeedVolumeMB   int
	ClientRequestID string
	// QueuedBy 记录这次任务从哪来（manual / schedule），只用于诊断与日志。
	QueuedBy string
}

// normalize 补齐默认值并校验四件套；返回的 Spec 可以直接建 Job。
func (s Spec) normalize() (Spec, error) {
	mode, err := ParseRunMode(string(s.Options.RunMode))
	if err != nil {
		return Spec{}, err
	}
	s.Options.RunMode = mode
	speedMB, err := NormalizeSpeedVolumeMB(s.SpeedVolumeMB)
	if err != nil {
		return Spec{}, err
	}
	s.SpeedVolumeMB = speedMB
	s.Options.SpeedVolumeMB = speedMB
	// 检查项与开关必须互相自洽：请求带 items 就以 items 为准，
	// 只带开关（老调用方）就按开关推导，两者都不给才落默认三项。
	if len(s.CheckItems) > 0 {
		items, err := NormalizeCheckItems(s.CheckItems)
		if err != nil {
			return Spec{}, err
		}
		options, err := OptionsFromItems(items)
		if err != nil {
			return Spec{}, err
		}
		s.CheckItems = items
		s.Options.AI, s.Options.Streaming, s.Options.Purity, s.Options.SpeedTest =
			options.AI, options.Streaming, options.Purity, options.SpeedTest
	} else {
		items := s.Options.Items()
		if len(items) == 0 {
			options, _ := OptionsFromItems(DefaultCheckItems())
			s.Options.AI, s.Options.Streaming, s.Options.Purity = options.AI, options.Streaming, options.Purity
			items = DefaultCheckItems()
		}
		s.CheckItems = items
	}
	scope, err := s.Scope.Normalize()
	if err != nil {
		return Spec{}, err
	}
	s.Scope = scope
	return s, nil
}

// Event 是 SSE 事件。
type Event struct {
	ID   int    `json:"id"`
	Type string `json:"type"`
	Job  Job    `json:"job"`
}

// Runner 是单任务队列 + 事件总线。
type Runner struct {
	mu          sync.Mutex
	executor    Executor
	jobs        map[string]*Job
	requestJobs map[string]string
	order       []string
	active      string
	cancel      context.CancelFunc
	events      map[string][]Event
	subs        map[string]map[*subscriber]struct{}
	seq         int
	// parent 来自生产入口的可取消上下文；任务 ctx 都从它派生。
	parent context.Context
	// activeDone 在活动任务真正退出时关闭，供 Shutdown 等待。
	activeDone chan struct{}
	closed     bool
	// jobVersions / persistLocks（f623 Q1）：每任务一个单调递增持久化版本 +
	// 每任务一把落库锁。publishLocked 锁内递增并盖到快照；notifyState /
	// notifyFinished 落库前复核版本并按任务串行——旧快照跳过、新快照按序落库。
	jobVersions  map[string]uint64
	persistLocks map[string]*sync.Mutex
	// onFinished 是任务终态钩子（结果持久化，托盘专项 attempt3/rework2）。
	// 为什么是钩子而不是直接依赖 store：check 保持不依赖 store（装配方向
	// store ← main ← api），由 main.go 在启动时把「写库」挂进来。
	// 调用约定：只在装配阶段设置（不并发安全）；钩子在 Runner 锁外调用，
	// 落库慢不会拖住查询/取消/新任务；钩子的错误由接线方自行记录。
	onFinished func(Job)
	// onStateChange 在**每一次**状态变化后回调：入队、排队位置前移、开跑、
	// 排队取消、终态。为什么必须有它：排队位置只在中间态有意义，等终态再落库
	// 时 position 已归零，「排第几」就永远查不到了。
	// 调用约定同 onFinished：只在装配阶段设置；回调在锁外执行。
	onStateChange func(Job)
	// queue 是等待中的任务（全局串行，先进先出）。
	queue []queuedSpec
	// acceptHook 是 StartSpec 解锁后、受理前的包内测试缝（生产恒为 nil）。
	acceptHook func(spec Spec, jobID string)
	// exitHistory 是出口漂移的基线来源；nil 表示没有历史能力——此时
	// 结果里不带 Drift，界面显示「无可比基线」，绝不写「与上次检查一致」。
	exitHistory ExitHistory
	// cache 是离线重算的唯一数据来源；nil 表示离线模式无法给出任何结论，
	// 此时每个节点都如实落 unknown（「没有本地缓存」）。
	cache OfflineCache
	// maxNodeConcurrency 是单任务内同时进行的节点检查上限（设置页「节点并发」）。
	//
	// 任务级仍然是串行（一个内核端口池、测速不能互相污染），但**节点级**必须
	// 按用户配置并发：默认 12 的设置在旧实现里只进了 meta 展示，Runner 从没读过，
	// 结果是一次检查严格一个节点一个节点地跑。
	//
	// 默认 1（串行）：只有装配层显式按设置调用 SetMaxNodeConcurrency 才并发，
	// 避免「改了这一块，所有未装配的调用方悄悄变成并发」。
	maxNodeConcurrency int
}

// queuedSpec 是排队中的任务口径（Job 里已有对外快照，这里只留执行所需）。
type queuedSpec struct {
	jobID string
	spec  Spec
}

// SetOnFinished 设置任务终态钩子。必须在第一次 Start 之前的装配阶段调用；
// job 是终态（done / failed / canceled）快照，含全部逐节点结果。
func (r *Runner) SetOnFinished(hook func(Job)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onFinished = hook
}

// SetOnStateChange 设置状态变化钩子（排队 / 位置前移 / 开跑 / 取消 / 终态）。
// 必须在第一次 Start 之前的装配阶段调用；回调在 Runner 锁外执行。
func (r *Runner) SetOnStateChange(hook func(Job)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onStateChange = hook
}

// notifyState 把一次状态快照交给持久化钩子。钩子只读装配阶段写入的字段，
// 调用时不能持有 Runner 锁（写库可能慢）。
//
// f623 Q1：快照可能在锁外迟到（回调被阻塞/调度延迟），期间该任务可能已经
// running/done/canceled。落库前做两件事：
//  1. 按任务取落库锁，把「同一任务」的状态写全串行化——新状态不会被旧快照
//     覆盖，顺序与状态发生顺序一致；
//  2. 版本复核：快照的 persistSeq 不等于当前版本 ⇒ 已被更新的状态取代，
//     直接跳过（SQLite 保持新状态与完整载荷）。锁外复核+锁外写库之间存在
//     理论窗口，由落库锁串行化补齐：复核与回调共用同一把锁的临界区。
//
// 回调不得反过来调用 Runner 的状态变更接口（生产接线是纯写库），否则死锁。
func (r *Runner) notifyState(snapshot Job, seq uint64) {
	if !r.beginPersist(snapshot.ID, seq) {
		return
	}
	if hook := r.onStateChange; hook != nil {
		hook(snapshot)
	}
	r.endPersist(snapshot.ID)
}

// notifyFinished 终态钩子（结果持久化）的守卫版本：与 notifyState 共用同一套
// 版本复核与每任务落库锁（f623 Q1：状态回调与终态回调共用防护）。
func (r *Runner) notifyFinished(snapshot Job, seq uint64) {
	if !r.beginPersist(snapshot.ID, seq) {
		return
	}
	if hook := r.onFinished; hook != nil {
		hook(snapshot)
	}
	r.endPersist(snapshot.ID)
}

// beginPersist 取任务落库锁并复核快照版本；返回 false 表示快照已过期
// （已被更新的状态取代或任务已淘汰），调用方直接跳过落库。版本复核在拿到
// 落库锁之后进行——复核与回调写库共用同一临界区，消除复核后写库前的窗口。
func (r *Runner) beginPersist(jobID string, seq uint64) bool {
	r.mu.Lock()
	if r.persistLocks == nil {
		r.persistLocks = make(map[string]*sync.Mutex)
	}
	lock := r.persistLocks[jobID]
	if lock == nil {
		lock = &sync.Mutex{}
		r.persistLocks[jobID] = lock
	}
	r.mu.Unlock()

	lock.Lock()
	r.mu.Lock()
	current := r.jobVersions[jobID]
	r.mu.Unlock()
	if current != seq {
		// f623 Q1：快照已过期——立即释放落库锁再返回 false，绝不带着锁
		// 返回（否则该任务后续所有落库都会被永久卡死）。
		lock.Unlock()
		return false
	}
	return true
}

// endPersist 释放任务落库锁。
func (r *Runner) endPersist(jobID string) {
	r.mu.Lock()
	lock := r.persistLocks[jobID]
	r.mu.Unlock()
	if lock != nil {
		lock.Unlock()
	}
}

// NewRunner 创建队列（供单测使用；生产入口必须用 NewRunnerWithContext）。
func NewRunner(executor Executor) *Runner {
	return NewRunnerWithContext(context.Background(), executor)
}

// NewRunnerWithContext 用生产入口传入的可取消父上下文创建队列。
//
// 引擎收到 shutdown / 父进程退出信号时取消父上下文，Runner.Shutdown 再显式取消
// 活动任务并等待它退出。两者共同保证「任务级 ctx → 探测请求 → listener cleanup →
// 内核进程组」这条链能被真正打断，而不是留下 Setpgid 独立成组的孤儿内核。
func NewRunnerWithContext(parent context.Context, executor Executor) *Runner {
	if parent == nil {
		parent = context.Background()
	}
	return &Runner{
		executor:     executor,
		parent:       parent,
		jobs:         make(map[string]*Job),
		requestJobs:  make(map[string]string),
		events:       make(map[string][]Event),
		subs:         make(map[string]map[*subscriber]struct{}),
		jobVersions:  make(map[string]uint64),
		persistLocks: make(map[string]*sync.Mutex),
		// 默认串行；生产装配层按设置调用 SetMaxNodeConcurrency。
		maxNodeConcurrency: 1,
	}
}

// maxNodeConcurrencyCeiling 与设置校验的上限一致（1–32）。
const maxNodeConcurrencyCeiling = 32

// SetMaxNodeConcurrency 装配单任务内的节点并发上限。装配阶段调用（第一次 Start 之前）。
//
// 越界值一律夹回 1–32，而不是"设了就信"：并发上限直接决定同时起多少个内核
// 进程，一个 0 或负值会让任务永远不动，一个 1000 会瞬间打爆端口池与内存。
func (r *Runner) SetMaxNodeConcurrency(limit int) {
	if limit < 1 {
		limit = 1
	}
	if limit > maxNodeConcurrencyCeiling {
		limit = maxNodeConcurrencyCeiling
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.maxNodeConcurrency = limit
}

// nodeConcurrency 返回当前生效的并发上限（恒 ≥ 1）。
func (r *Runner) nodeConcurrency() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.maxNodeConcurrency < 1 {
		return 1
	}
	return r.maxNodeConcurrency
}

// SetExitHistory 设置出口漂移的基线来源。装配阶段调用。
func (r *Runner) SetExitHistory(history ExitHistory) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.exitHistory = history
}

// SetOfflineCache 设置离线重算的缓存来源。装配阶段调用。
func (r *Runner) SetOfflineCache(cache OfflineCache) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache = cache
}

// Start 领取一个新任务（兼容旧调用方：不带范围/检查项时落 Word 默认值）。
func (r *Runner) Start(nodes []NodeRef, options Options) (Job, error) {
	return r.StartSpec(Spec{Nodes: nodes, Options: options})
}

// StartSpec 受理一次检查：空闲则立刻开跑，忙则排队并返回排队位置。
//
// 为什么不再返回 409：Word 表14 明确「已有任务运行时入队并显示排队位置」。
// 单任务串行是硬约束（一个内核端口池），但「忙」不等于「拒绝」——拒绝会让
// 用户的点击变成一次无意义的失败。
func (r *Runner) StartSpec(spec Spec) (Job, error) {
	if len(spec.Nodes) == 0 {
		return Job{}, ErrNoNodes
	}
	normalized, err := spec.normalize()
	if err != nil {
		return Job{}, err
	}
	spec = normalized

	r.mu.Lock()
	if spec.ClientRequestID != "" {
		if existingID, ok := r.requestJobs[spec.ClientRequestID]; ok {
			if existing, exists := r.jobs[existingID]; exists {
				snapshot := existing.clone()
				r.mu.Unlock()
				return snapshot, nil
			}
			delete(r.requestJobs, spec.ClientRequestID)
		}
	}
	if r.closed {
		r.mu.Unlock()
		return Job{}, ErrRunnerClosed
	}
	if err := r.parent.Err(); err != nil {
		r.mu.Unlock()
		return Job{}, fmt.Errorf("%w: %v", ErrRunnerClosed, err)
	}
	if r.active != "" && len(r.queue) >= maxQueuedJobs {
		r.mu.Unlock()
		return Job{}, ErrQueueFull
	}
	r.seq++
	job := &Job{
		ID:              fmt.Sprintf("run_%d_%d", time.Now().UnixNano(), r.seq),
		ClientRequestID: spec.ClientRequestID,
		Status:          StatusQueued,
		CreatedAt:       time.Now(),
		Total:           len(spec.Nodes),
		Results:         make([]NodeResult, 0, len(spec.Nodes)),
		slots:           make([]NodeResult, len(spec.Nodes)),
		slotsFilled:     make([]bool, len(spec.Nodes)),
		SpeedTest:       spec.Options.SpeedTest,
		Options:         spec.Options,
		RunMode:         spec.Options.RunMode,
		Scope:           spec.Scope,
		CheckItems:      spec.CheckItems,
		SpeedVolumeMB:   spec.SpeedVolumeMB,
		Trigger:         spec.QueuedBy,
	}
	r.jobs[job.ID] = job
	if spec.ClientRequestID != "" {
		r.requestJobs[spec.ClientRequestID] = job.ID
	}
	r.order = append([]string{job.ID}, r.order...)
	r.evictLocked()
	r.mu.Unlock()

	// acceptHook 是受理窗口的包内测试缝（f623 Q2 idle 直击用例）：生产恒为 nil，
	// 走 maybeStart；测试用它把「受理成功 → Cancel → maybeStart」钉在同一个
	// 确定性边界上（真实窗口是微秒级，无法无插装命中）。语义与生产完全一致：
	// hook 内部仍走同一个 maybeStart，由 Q2 守卫决定是否复活。
	if hook := r.acceptHook; hook != nil {
		hook(spec, job.ID)
	} else {
		r.maybeStart(spec, job.ID)
	}
	snapshot, err := r.Get(job.ID)
	if err != nil {
		return Job{}, err
	}
	return snapshot, nil
}

// maybeStart 空闲就立刻开跑，否则入队并广播排队位置。
func (r *Runner) maybeStart(spec Spec, jobID string) {
	r.mu.Lock()
	job, ok := r.jobs[jobID]
	if !ok {
		r.mu.Unlock()
		return
	}
	// f623 Q2：StartSpec 解锁后、maybeStart 拿锁前，任务可能已被成功取消
	//（受理窗口 Cancel 把 queued 改成 canceled 并落库）。此处必须复核状态：
	// 只有仍为 queued 的任务才能启动或排队，canceled/终态绝不复活、绝不调用
	// executor、绝不重新入队。
	if job.Status != StatusQueued {
		r.mu.Unlock()
		return
	}
	if r.closed || r.active != "" {
		if r.closed {
			// 关停竞态：已经受理但还没开跑，直接如实落取消，不留在队列里。
			job.Status = StatusCanceled
			job.FinishedAt = time.Now()
			job.Error = "引擎正在关闭，任务未开始"
			snapshot := job.clone()
			seq := r.publishLocked(jobID, "finished", snapshot)
			snapshot.persistSeq = seq
			r.mu.Unlock()
			r.notifyState(snapshot, seq)
			return
		}
		job.QueuePosition = len(r.queue) + 1
		job.QueuedAt = time.Now()
		r.queue = append(r.queue, queuedSpec{jobID: jobID, spec: spec})
		snapshot := job.clone()
		seq := r.publishLocked(jobID, "queued", snapshot)
		snapshot.persistSeq = seq
		r.mu.Unlock()
		// 入队即落库：队列位置是中间态，等终态再写就永远查不到了。
		r.notifyState(snapshot, seq)
		return
	}
	// 任务开始前重装运行配置：端口池、端点与超时都按「下一次任务开始时生效」处理。
	// 必须在确认没有活动任务之后做——否则会把正在跑的任务的端口池换掉。
	if preparer, ok := r.executor.(JobPreparer); ok {
		preparer.PrepareJob()
	}
	job.Status = StatusRunning
	job.StartedAt = time.Now()
	job.QueuePosition = 0
	// QueuedAt 保留：它是「这次任务排过队」的持久证据，落库后仍可解释等待时长。
	ctx, cancel := context.WithCancel(r.parent)
	r.active = jobID
	r.cancel = cancel
	r.activeDone = make(chan struct{})
	snapshot := job.clone()
	seq := r.publishLocked(jobID, "started", snapshot)
	snapshot.persistSeq = seq
	r.mu.Unlock()

	// 先落库再开跑：反过来的话，一个很快就跑完的任务会把「running」快照
	// 写到终态记录之后，历史表里留下一条永远在跑的假记录。
	r.notifyState(snapshot, seq)
	go r.run(ctx, jobID, spec)
}

// evictLocked 淘汰最老的已完成任务：不设界的话跑一整天就变成内存泄漏。
// 正在跑与排队中的任务永不淘汰——它们的排队位置和结果还有人等着看。
func (r *Runner) evictLocked() {
	if len(r.order) <= maxRetainedJobs {
		return
	}
	pending := make(map[string]bool, len(r.queue)+1)
	if r.active != "" {
		pending[r.active] = true
	}
	for _, item := range r.queue {
		pending[item.jobID] = true
	}
	remaining := maxRetainedJobs - len(pending)
	if remaining < 0 {
		remaining = 0
	}
	kept := make([]string, 0, maxRetainedJobs)
	count := 0
	for _, id := range r.order {
		if pending[id] || count < remaining {
			kept = append(kept, id)
			if !pending[id] {
				count++
			}
			continue
		}
		job := r.jobs[id]
		if job != nil && job.ClientRequestID != "" {
			delete(r.requestJobs, job.ClientRequestID)
		}
		delete(r.jobs, id)
		delete(r.events, id)
		// f623 Q1：淘汰任务的版本与落库锁一并清理；迟到的旧回调会因版本
		// 缺失被判过期而跳过落库。
		delete(r.jobVersions, id)
		delete(r.persistLocks, id)
	}
	r.order = kept
}

func (r *Runner) run(ctx context.Context, jobID string, spec Spec) {
	// 即使 finish 因任务被淘汰而提前返回，也必须释放 active 并唤醒 Shutdown。
	defer r.releaseActive(jobID)
	workers := r.nodeConcurrency()
	if workers > len(spec.Nodes) {
		workers = len(spec.Nodes)
	}
	if workers <= 1 {
		for index, node := range spec.Nodes {
			if ctx.Err() != nil {
				break
			}
			r.record(jobID, index, r.execute(ctx, node, spec))
		}
		r.finish(jobID, ctx)
		return
	}
	// 有界 worker pool：固定 workers 个 goroutine 抢同一个索引通道，
	// 同时进行的节点检查数因此恒定不超过设置值，也不会随节点数膨胀。
	//
	// 任务级仍然串行（一个端口池），这里只放开**节点级**并发；每个节点仍然
	// 独占一份 listener 与内核进程，互不共享探测状态。
	queue := make(chan int)
	var wg sync.WaitGroup
	wg.Add(workers)
	for worker := 0; worker < workers; worker++ {
		go func() {
			defer wg.Done()
			for index := range queue {
				// 已取消就不再发起新探测；在飞的检查靠自己的 ctx 退出并回收 listener。
				if ctx.Err() != nil {
					continue
				}
				r.record(jobID, index, r.execute(ctx, spec.Nodes[index], spec))
			}
		}()
	}
	for index := range spec.Nodes {
		if ctx.Err() != nil {
			break
		}
		queue <- index
	}
	close(queue)
	// 必须等所有在飞检查真正退出：finish 会释放 active 并让 Shutdown 结束等待，
	// 提前返回等于把还没回收的 listener / 内核进程留成孤儿。
	wg.Wait()
	r.finish(jobID, ctx)
}

// execute 按运行模式取结果：
//
//   - offline-recalc 绝不调用执行器（也就绝不发起网络请求），只读本地缓存；
//     没有缓存就如实 unknown，而不是偷偷跑一次在线探测；
//   - 其余模式走执行器，模式随 Options 传下去决定画像复用与名单刷新。
func (r *Runner) execute(ctx context.Context, node NodeRef, spec Spec) NodeResult {
	if spec.Options.RunMode == RunModeOfflineRecalc {
		return r.offlineResult(ctx, node, spec)
	}
	return r.executor.Run(ctx, node, spec.Options)
}

func (r *Runner) offlineResult(ctx context.Context, node NodeRef, spec Spec) NodeResult {
	started := time.Now()
	unknown := NodeResult{
		NodeID:   node.ID,
		NodeName: node.Name,
		Protocol: node.Protocol,
		Status:   "unknown",
		Error:    "离线重算：该节点没有可用的本地缓存结果",
	}
	r.mu.Lock()
	cache := r.cache
	r.mu.Unlock()
	if cache == nil {
		unknown.DurationMS = time.Since(started).Milliseconds()
		return unknown
	}
	cached, runID, ok := cache.CachedResult(ctx, node.ID)
	if !ok {
		unknown.DurationMS = time.Since(started).Milliseconds()
		return unknown
	}
	// f623 ②：按本次 CheckItems/Options 投影缓存——未选维度不冒充、所选缺失
	// 明确 unknown、汇总按投影重算（旧整包复用会把未选 AI 与旧 ok 一起带回来）。
	projected := projectOffline(cached, spec, runID)
	projected.DurationMS = time.Since(started).Milliseconds()
	return projected
}

// releaseActive 释放单任务队列并唤醒 Shutdown 的等待者；可重复调用。
func (r *Runner) releaseActive(jobID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.releaseActiveLocked(jobID)
}

func (r *Runner) releaseActiveLocked(jobID string) {
	if r.active != jobID {
		return
	}
	r.active = ""
	r.cancel = nil
	if r.activeDone != nil {
		close(r.activeDone)
		r.activeDone = nil
	}
}

// Shutdown 关闭队列：取消活动任务并等待它真正退出，再让引擎继续关闭 HTTP 服务。
//
// 这一步不能省：内核是 Setpgid 独立进程组，引擎进程退出不会带走它；只有等
// executor 从被取消的 ctx 里返回、defer 的 listener cleanup 跑完（整组 SIGTERM
// → SIGKILL、删含凭据配置、还端口），才没有孤儿内核。ctx 超时只表示"没等到"，
// 不表示清理成功，调用方必须如实记录。
func (r *Runner) Shutdown(ctx context.Context) error {
	r.mu.Lock()
	r.closed = true
	cancel := r.cancel
	done := r.activeDone
	// 排队中的任务不会自己开始，也不能在关停后“复活”：如实落取消并清空队列。
	canceled := make([]persistedSnapshot, 0, len(r.queue))
	for _, item := range r.queue {
		if job, ok := r.jobs[item.jobID]; ok && job.Status == StatusQueued {
			job.Status = StatusCanceled
			job.FinishedAt = time.Now()
			job.QueuePosition = 0
			job.Error = "引擎正在关闭，排队任务已取消"
			snapshot := job.clone()
			cSeq := r.publishLocked(job.ID, "finished", snapshot)
			snapshot.persistSeq = cSeq
			canceled = append(canceled, struct {
				job Job
				seq uint64
			}{snapshot, cSeq})
		}
	}
	r.queue = nil
	r.mu.Unlock()
	// 关停取消也要落库：否则重启后仍显示「排队中」，与事实不符。
	for _, item := range canceled {
		r.notifyState(item.job, item.seq)
	}
	if cancel != nil {
		cancel()
	}
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("check: 等待活动检查任务退出超时: %w", ctx.Err())
	}
}

// record 把一条节点结果按**输入索引**归位并推进进度。
//
// 为什么带索引：并发执行时完成顺序不确定，append 会让界面与报告的顺序随
// 网络快慢漂移。槽位按 Spec.Nodes 顺序重建 Results，Completed 就是已归位数。
func (r *Runner) record(jobID string, index int, result NodeResult) {
	// 漂移基线要读库：必须在锁外查，否则一次 SQLite 慢查询会卡住整条队列。
	r.mu.Lock()
	history := r.exitHistory
	r.mu.Unlock()
	attachDrift(history, &result)

	r.mu.Lock()
	defer r.mu.Unlock()
	job, ok := r.jobs[jobID]
	if !ok {
		return
	}
	if index < 0 || index >= len(job.slots) {
		// 理论上不可达（索引只来自 Spec.Nodes）。兜底不 panic：一个越界不该
		// 让整个任务连同其余节点一起丢掉。
		job.Results = append(job.Results, result)
		job.Completed = len(job.Results)
	} else {
		job.slots[index] = result
		job.slotsFilled[index] = true
		results := make([]NodeResult, 0, len(job.slots))
		for slotIndex := range job.slots {
			if job.slotsFilled[slotIndex] {
				results = append(results, job.slots[slotIndex])
			}
		}
		job.Results = results
		job.Completed = len(results)
	}
	progressSnapshot := job.clone()
	progressSeq := r.publishLocked(jobID, "progress", progressSnapshot)
	progressSnapshot.persistSeq = progressSeq
}

// attachDrift 用该节点上一次**已完成**检查的出口比对本次出口
// （Word 5.2.2④）。没有基线或本次没拿到出口时保持 nil：不写「一致」，
// 因为「没得比」和「比过且相同」是两件事。
func attachDrift(history ExitHistory, result *NodeResult) {
	if history == nil || result.ExitIP == nil || result.ExitIP.IP == "" {
		return
	}
	lookupCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	last, ok := history.LastExit(lookupCtx, result.NodeID)
	if !ok || last.ExitIP == "" {
		return
	}
	drift := &Drift{PreviousExitIP: last.ExitIP, Changed: last.ExitIP != result.ExitIP.IP}
	if drift.Changed {
		drift.Message = DriftMessageChanged
	} else {
		drift.Message = DriftMessageSame
	}
	result.Drift = drift
}

// recordExits 把「整任务已完成、且真实在线测得」的节点出口写进历史，
// 作为下次漂移判定的基线。
//
// 资格判定是一张明确的表，四条都必须在写之前判完：
//   - 任务终态必须是 done：canceled / failed 的任务会保留已收集的节点结果
//     （Word 表12「已完成的节点结果会保留」），但**不推进**出口历史。
//     「节点级完成」与「任务级完成」是两件事，本任务按监督方 a3 完成口径取
//     任务级——Word 原文只说「相邻两次检查记录」，并未逐字规定这一点；
//   - 离线重算复用的是缓存里的旧出口，不是新的在线观察，整体不写；
//   - 单条结果若标记了 Recalculated（缓存复用）同样不写；
//   - 没有出口证据（nil 或空串）是无数据，不是「完成」，跳过。
//
// 注意门禁只看 job.Status 与运行模式，**不看 ctx 是否已取消、也不看
// ExitIP 是否非空来推断完成**：写入用独立的有界上下文（见下），因为内存里的
// done 已经发布，并发 Shutdown 可能在此刻取消任务 ctx，不能因此丢掉一条
// 本该成立的基线，也不能反过来把 cancelled 当成完成信号。
func (r *Runner) recordExits(taskCtx context.Context, job Job) {
	r.mu.Lock()
	history := r.exitHistory
	r.mu.Unlock()
	if history == nil {
		return
	}
	if job.Status != StatusDone || job.RunMode == RunModeOfflineRecalc {
		return
	}
	// 独立的有界上下文：任务 ctx 可能已经/正在被取消，基线写入不该被它连坐。
	_ = taskCtx
	persistCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, result := range job.Results {
		if result.Recalculated || result.ExitIP == nil || result.ExitIP.IP == "" {
			continue
		}
		if err := history.RecordExit(persistCtx, ExitRecord{
			NodeID:    result.NodeID,
			RunID:     job.ID,
			ExitIP:    result.ExitIP.IP,
			CheckedAt: job.FinishedAt,
		}); err != nil {
			// 历史写失败不影响任务结论，但这一轮漂移会少一次基线。
			continue
		}
	}
}

func (r *Runner) finish(jobID string, ctx context.Context) {
	var finished Job
	r.mu.Lock()
	job, ok := r.jobs[jobID]
	if !ok {
		// 任务可能已被上限淘汰；defer 的 releaseActive 仍会释放队列。
		r.mu.Unlock()
		return
	}
	job.FinishedAt = time.Now()
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		job.Status = StatusCanceled
	case job.Completed == 0:
		job.Status = StatusFailed
		job.Error = "没有任何节点完成检查"
	default:
		job.Status = StatusDone
	}
	finishSnapshot := job.clone()
	finishSeq := r.publishLocked(jobID, "finished", finishSnapshot)
	finishSnapshot.persistSeq = finishSeq
	// 终态钩子（结果持久化）必须在锁外调用：写库可能慢（尤其大结果集），
	// 持锁调用会卡住 Get/List/Cancel/Start 整条队列。快照在锁内取好。
	finished = job.clone()
	r.mu.Unlock()
	// 出口历史只记已完成任务（漂移基线口径），落库失败不影响任务结论。
	r.recordExits(ctx, finished)
	// f623 Q1：终态落库走守卫（版本复核 + 每任务串行）。
	r.notifyFinished(finished, finishSeq)
	// 释放队列放在钩子之后：Shutdown 靠 activeDone 等待「活动任务真正退出」，
	// 若先释放再落库，引擎可能在钩子写库完成前就关掉 store（重启实验实测出
	// 「database is closed」竞态）。落后释放的代价是慢写库期间新任务多等几毫秒
	// 才能进来，换「关闭前一定落库完成」的确定性，值得。
	r.releaseActive(jobID)
	// 队列里还有任务就接着跑：全局串行不等于「一次只受理一个」。
	r.startNext()
}

// persistedSnapshot 是「待落库快照 + 其持久化版本」——落库必须带版本号
// （f623 Q1：publishLocked 返回的 seq 与快照一一对应，值语义不可拆散）。
type persistedSnapshot struct {
	job Job
	seq uint64
}

// startNext 取出队首任务开跑，并把剩余任务的排队位置往前挪。
func (r *Runner) startNext() {
	r.mu.Lock()
	if r.closed || r.active != "" || len(r.queue) == 0 {
		r.mu.Unlock()
		return
	}
	next := r.queue[0]
	r.queue = r.queue[1:]
	job, ok := r.jobs[next.jobID]
	if !ok {
		r.mu.Unlock()
		// 队首任务被淘汰（理论上不会发生：排队任务不参与淘汰），继续找下一个。
		r.startNext()
		return
	}
	if preparer, ok := r.executor.(JobPreparer); ok {
		preparer.PrepareJob()
	}
	job.Status = StatusRunning
	job.StartedAt = time.Now()
	job.QueuePosition = 0
	// QueuedAt 保留：它是「这次任务排过队」的持久证据，落库后仍可解释等待时长。
	ctx, cancel := context.WithCancel(r.parent)
	r.active = job.ID
	r.cancel = cancel
	r.activeDone = make(chan struct{})
	snapshot := job.clone()
	startSeq := r.publishLocked(job.ID, "started", snapshot)
	snapshot.persistSeq = startSeq
	// 剩余任务的排队位置整体前移一位，界面上的「排第几」不能停在旧数字上。
	advanced := make([]persistedSnapshot, 0, len(r.queue))
	for index, item := range r.queue {
		queued, exists := r.jobs[item.jobID]
		if !exists {
			continue
		}
		queued.QueuePosition = index + 1
		clone := queued.clone()
		aSeq := r.publishLocked(item.jobID, "queued", clone)
		clone.persistSeq = aSeq
		advanced = append(advanced, struct {
			job Job
			seq uint64
		}{clone, aSeq})
	}
	r.mu.Unlock()

	// 开跑与前移都在锁外落库（写库慢，不能拖住队列）；顺序上先写开跑，
	// 再写前移后的位置，避免「先写 position、后写 running」把记录写回去。
	r.notifyState(snapshot, startSeq)
	for _, item := range advanced {
		r.notifyState(item.job, item.seq)
	}
	go r.run(ctx, job.ID, next.spec)
}

// Cancel 取消任务：在跑的取消执行，排队中的直接出队并落终态。
func (r *Runner) Cancel(id string) error {
	r.mu.Lock()
	job, ok := r.jobs[id]
	if !ok {
		r.mu.Unlock()
		return ErrNotFound
	}
	switch job.Status {
	case StatusQueued:
		for index, item := range r.queue {
			if item.jobID != id {
				continue
			}
			r.queue = append(r.queue[:index], r.queue[index+1:]...)
			break
		}
		job.Status = StatusCanceled
		job.FinishedAt = time.Now()
		job.QueuePosition = 0
		job.Error = "排队中被取消"
		advanced := make([]persistedSnapshot, 0, len(r.queue))
		for index, item := range r.queue {
			if queued, exists := r.jobs[item.jobID]; exists {
				queued.QueuePosition = index + 1
				clone := queued.clone()
				aSeq := r.publishLocked(item.jobID, "queued", clone)
				clone.persistSeq = aSeq
				advanced = append(advanced, persistedSnapshot{job: clone, seq: aSeq})
			}
		}
		snapshot := job.clone()
		fSeq := r.publishLocked(id, "finished", snapshot)
		r.mu.Unlock()
		// 取消与后续位置前移都要落库：排队记录不能停在旧位置或旧状态上。
		r.notifyState(snapshot, fSeq)
		for _, item := range advanced {
			r.notifyState(item.job, item.seq)
		}
		// f623 Q1：终态落库走守卫（版本复核 + 每任务串行）。
		r.notifyFinished(snapshot, fSeq)
		return nil
	case StatusRunning:
		if r.cancel != nil && r.active == id {
			cancel := r.cancel
			r.mu.Unlock()
			cancel()
			return nil
		}
		r.mu.Unlock()
		return nil
	default:
		status := job.Status
		r.mu.Unlock()
		return fmt.Errorf("check: 任务 %s 已结束（%s）", id, status)
	}
}

// Get 返回任务快照。
func (r *Runner) Get(id string) (Job, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	job, ok := r.jobs[id]
	if !ok {
		return Job{}, ErrNotFound
	}
	return job.clone(), nil
}

// List 按创建时间倒序返回任务快照。
func (r *Runner) List() []Job {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := make([]Job, 0, len(r.order))
	for _, id := range r.order {
		if job, ok := r.jobs[id]; ok {
			items = append(items, job.clone())
		}
	}
	return items
}

// subscriber 是一条事件流的投递端。
//
// 为什么不用「带缓冲的 channel 直接塞」：发布方在持有全局锁时写 channel，
// 订阅方一慢（或事件数超过缓冲），整个 Runner 就会被卡住——查询、取消、
// 新任务全部排队。更糟的是原来的实现用 default 分支丢事件，连 finished 都
// 可能丢，客户端只收到心跳却永远等不到结束。
//
// 现在的模型：发布方只把事件追加到该订阅者自己的队列（O(1)、不阻塞），
// 由每条订阅自己的 goroutine 负责搬运到 channel。队列长度天然被
// 「一次任务的事件总数 = 节点数 + 2」约束，不会无界增长。
type subscriber struct {
	ch    chan Event
	wake  chan struct{}
	done  chan struct{}
	mu    sync.Mutex
	queue []Event
	once  sync.Once
}

func newSubscriber(buffer int) *subscriber {
	return &subscriber{
		ch:   make(chan Event, buffer),
		wake: make(chan struct{}, 1),
		done: make(chan struct{}),
	}
}

// offer 追加事件并唤醒搬运协程；调用方永远不会被订阅者阻塞。
func (s *subscriber) offer(event Event) {
	s.mu.Lock()
	s.queue = append(s.queue, event)
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
		// 已经有唤醒信号在排队，搬运协程会看到新追加的事件。
	}
}

// run 是唯一的 channel 写入方，因此 close(ch) 不会与写入竞争。
func (s *subscriber) run() {
	defer close(s.ch)
	for {
		s.mu.Lock()
		if len(s.queue) == 0 {
			s.mu.Unlock()
			select {
			case <-s.wake:
				continue
			case <-s.done:
				return
			}
		}
		event := s.queue[0]
		s.queue = s.queue[1:]
		s.mu.Unlock()

		select {
		case s.ch <- event:
		case <-s.done:
			return
		}
	}
}

func (s *subscriber) close() {
	s.once.Do(func() { close(s.done) })
}

// Completed 让 executor 在任务被取消时也能看到上下文状态。
var _ = context.Background

// Subscribe 订阅某任务的事件流；from 是「已经看到的最后一个事件 ID」，
// 用于 SSE 断线重连（Last-Event-ID）时补齐。返回的 cancel 必须调用。
//
// 这个函数不会因为历史事件多而阻塞：历史事件进的是订阅者自己的队列，
// 由它自己的协程按顺序搬运。1000 个节点的任务也能一次性补齐。
func (r *Runner) Subscribe(id string, from int) (<-chan Event, func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.jobs[id]; !ok {
		return nil, nil, ErrNotFound
	}
	sub := newSubscriber(64)
	for _, event := range r.events[id] {
		if event.ID > from {
			sub.offer(event)
		}
	}
	if r.subs[id] == nil {
		r.subs[id] = make(map[*subscriber]struct{})
	}
	r.subs[id][sub] = struct{}{}
	go sub.run()

	cancel := func() {
		r.mu.Lock()
		if subscribers, ok := r.subs[id]; ok {
			if _, exists := subscribers[sub]; exists {
				delete(subscribers, sub)
				// close 只关 done；channel 由 sub.run 负责关闭，避免重复关闭。
				sub.close()
			}
			if len(subscribers) == 0 {
				delete(r.subs, id)
			}
		}
		r.mu.Unlock()
	}
	return sub.ch, cancel, nil
}

func (r *Runner) publishLocked(id, eventType string, job Job) uint64 {
	// f623 Q1：每次状态发布都是一次持久化候选——锁内递增版本并盖到快照上，
	// 落库前用它判断「这份快照是否仍是该任务的最新状态」。注意 Go 值语义：
	// 必须把版本号【返回】给调用方（函数内盖章不会写回调用方的副本）。
	r.jobVersions[id]++
	job.persistSeq = r.jobVersions[id]
	r.seq++
	event := Event{ID: r.seq, Type: eventType, Job: job}
	r.events[id] = append(r.events[id], event)
	for sub := range r.subs[id] {
		// 只入队，不写 channel：订阅方再慢也不会拖住 Runner。
		sub.offer(event)
	}
	return job.persistSeq
}
