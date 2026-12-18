package check

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

/* ------------------------------------------------------------------ *
 * Word 表14：运行模式 / 检查范围 / 检查项 / 测速体积的默认值与校验
 * ------------------------------------------------------------------ */

func TestRunModeDefaultsMatchWord(t *testing.T) {
	mode, err := ParseRunMode("")
	if err != nil {
		t.Fatalf("空模式应按默认值处理: %v", err)
	}
	if mode != RunModeIncremental || mode.Label() != "增量" {
		t.Fatalf("默认运行模式应为增量，实际 %s（%s）", mode, mode.Label())
	}
	for _, raw := range []string{"incremental", "full-refresh", "offline-recalc"} {
		if _, err := ParseRunMode(raw); err != nil {
			t.Fatalf("合法模式 %s 不应报错: %v", raw, err)
		}
	}
	if _, err := ParseRunMode("turbo"); err == nil {
		t.Fatalf("不认识的运行模式必须报错，不能静默退回增量")
	}
	if RunModeOfflineRecalc.UsesNetwork() {
		t.Fatalf("离线重算不允许发起网络请求")
	}
	if RunModeFullRefresh.ReusesProfileCache() {
		t.Fatalf("全量刷新必须绕过画像缓存")
	}
	if !RunModeIncremental.ReusesProfileCache() {
		t.Fatalf("增量模式应复用画像缓存")
	}
}

func TestCheckItemsDefaultAndUnknownRejected(t *testing.T) {
	items, err := NormalizeCheckItems(nil)
	if err != nil {
		t.Fatalf("空检查项应按默认值处理: %v", err)
	}
	want := []string{ItemAI, ItemStreaming, ItemPurity}
	if len(items) != len(want) {
		t.Fatalf("默认检查项应为 %v，实际 %v", want, items)
	}
	for index, item := range want {
		if items[index] != item {
			t.Fatalf("默认检查项顺序应为 %v，实际 %v", want, items)
		}
	}
	if _, err := NormalizeCheckItems([]string{"purity2"}); err == nil {
		t.Fatalf("拼错的检查项必须报错，不能静默忽略")
	}
	if _, err := NormalizeCheckItems([]string{" "}); err == nil {
		t.Fatalf("全空白的检查项应报错")
	}
	options, err := OptionsFromItems([]string{ItemSpeed, ItemAI})
	if err != nil {
		t.Fatalf("解析检查项失败: %v", err)
	}
	if !options.SpeedTest || !options.AI || options.Streaming || options.Purity {
		t.Fatalf("检查项与开关翻译不对: %+v", options)
	}
	if got := options.Items(); len(got) != 2 || got[0] != ItemAI || got[1] != ItemSpeed {
		t.Fatalf("Options.Items 应按固定顺序回读，实际 %v", got)
	}
}

func TestSpeedVolumeDefaultsAndValidation(t *testing.T) {
	if mb, err := NormalizeSpeedVolumeMB(0); err != nil || mb != SpeedVolumeDefaultMB {
		t.Fatalf("未传测速体积应落 10 MB，实际 %d/%v", mb, err)
	}
	for _, mb := range []int{10, 25, 50} {
		if got, err := NormalizeSpeedVolumeMB(mb); err != nil || got != mb {
			t.Fatalf("%d MB 应合法，实际 %d/%v", mb, got, err)
		}
	}
	if _, err := NormalizeSpeedVolumeMB(20); err == nil {
		t.Fatalf("20 MB 不在 10/25/50 之内，必须拒绝")
	}
	if bytes := SpeedVolumeBytes(25); bytes != 25_000_000 {
		t.Fatalf("25 MB 应换算成 25000000 字节，实际 %d", bytes)
	}
}

func TestScopeNormalizeRejectsSilentWidening(t *testing.T) {
	scope, err := (Scope{}).Normalize()
	if err != nil || scope.Kind != ScopeAll {
		t.Fatalf("空范围应落「全部节点」，实际 %+v/%v", scope, err)
	}
	if _, err := (Scope{Kind: ScopeAll, SubscriptionID: "sub-1"}).Normalize(); err == nil {
		t.Fatalf("「全部节点」带订阅必须拒绝：否则界面显示全部、实际只跑一个订阅")
	}
	if _, err := (Scope{Kind: ScopeSubscription}).Normalize(); err == nil {
		t.Fatalf("按订阅但没给订阅必须拒绝")
	}
	if _, err := (Scope{Kind: ScopeRegion}).Normalize(); err == nil {
		t.Fatalf("按地区但没选地区必须拒绝")
	}
	manual, err := (Scope{Kind: ScopeManual, NodeIDs: []string{"a", "a", " b "}}).Normalize()
	if err != nil {
		t.Fatalf("手动范围应合法: %v", err)
	}
	if len(manual.NodeIDs) != 2 || manual.NodeIDs[1] != "b" {
		t.Fatalf("手动范围应去重去空白，实际 %v", manual.NodeIDs)
	}
}

func TestSpecNormalizeFillsWordDefaults(t *testing.T) {
	spec, err := Spec{Nodes: nodes(1)}.normalize()
	if err != nil {
		t.Fatalf("默认 spec 应合法: %v", err)
	}
	if spec.Options.RunMode != RunModeIncremental {
		t.Fatalf("默认运行模式应为增量，实际 %s", spec.Options.RunMode)
	}
	if spec.SpeedVolumeMB != SpeedVolumeDefaultMB || spec.Options.SpeedVolumeMB != SpeedVolumeDefaultMB {
		t.Fatalf("默认测速体积应为 10 MB，实际 %d/%d", spec.SpeedVolumeMB, spec.Options.SpeedVolumeMB)
	}
	if len(spec.CheckItems) != 3 {
		t.Fatalf("默认检查项应为三项，实际 %v", spec.CheckItems)
	}
	if spec.Scope.Kind != ScopeAll {
		t.Fatalf("默认范围应为全部节点，实际 %s", spec.Scope.Kind)
	}
	// 带检查项时以检查项为准：items 与开关不能各说一套。
	spec, err = Spec{Nodes: nodes(1), CheckItems: []string{ItemPurity}, Options: Options{AI: true}}.normalize()
	if err != nil {
		t.Fatalf("指定检查项应合法: %v", err)
	}
	if spec.Options.AI || !spec.Options.Purity || spec.Options.Streaming {
		t.Fatalf("检查项应覆盖旧开关，实际 %+v", spec.Options)
	}
}

/* ------------------------------------------------------------------ *
 * 全局串行 + 排队位置
 * ------------------------------------------------------------------ */

type countingExecutor struct {
	running int32
	maxRun  int32
	release chan struct{}
	started chan struct{}
	once    sync.Once
}

func (e *countingExecutor) Run(ctx context.Context, node NodeRef, _ Options) NodeResult {
	current := atomic.AddInt32(&e.running, 1)
	for {
		max := atomic.LoadInt32(&e.maxRun)
		if current <= max || atomic.CompareAndSwapInt32(&e.maxRun, max, current) {
			break
		}
	}
	e.once.Do(func() { close(e.started) })
	select {
	case <-e.release:
	case <-ctx.Done():
	}
	atomic.AddInt32(&e.running, -1)
	return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
}

func TestQueuedJobsKeepPositionsAndStaySerial(t *testing.T) {
	executor := &countingExecutor{started: make(chan struct{}), release: make(chan struct{})}
	runner := NewRunner(executor)

	first, err := runner.Start(nodes(1), Options{})
	if err != nil {
		t.Fatalf("第一个任务应成功: %v", err)
	}
	<-executor.started

	second, err := runner.Start(nodes(1), Options{})
	if err != nil {
		t.Fatalf("第二个任务应入队: %v", err)
	}
	third, err := runner.Start(nodes(1), Options{})
	if err != nil {
		t.Fatalf("第三个任务应入队: %v", err)
	}
	if second.QueuePosition != 1 || third.QueuePosition != 2 {
		t.Fatalf("排队位置应为 1/2，实际 %d/%d", second.QueuePosition, third.QueuePosition)
	}
	close(executor.release)
	waitStatus(t, runner, first.ID, StatusDone)
	// 队首开跑后，后面的位置必须往前挪（不能停在旧数字上）。
	waitStatus(t, runner, second.ID, StatusDone)
	waitStatus(t, runner, third.ID, StatusDone)
	if max := atomic.LoadInt32(&executor.maxRun); max != 1 {
		t.Fatalf("全局串行被破坏：并发达到 %d", max)
	}
	// 排队时间是「排过队」的持久证据：开跑后不清零，落库后才解释得清等待时长。
	secondDone, _ := runner.Get(second.ID)
	if secondDone.QueuedAt.IsZero() {
		t.Fatalf("排队过的任务应保留 queuedAt")
	}
	firstDone, _ := runner.Get(first.ID)
	if !firstDone.QueuedAt.IsZero() {
		t.Fatalf("没排队的任务不应有 queuedAt，实际 %v", firstDone.QueuedAt)
	}
}

func TestQueueFullIsRejected(t *testing.T) {
	executor := &countingExecutor{started: make(chan struct{}), release: make(chan struct{})}
	defer close(executor.release)
	runner := NewRunner(executor)
	if _, err := runner.Start(nodes(1), Options{}); err != nil {
		t.Fatalf("第一个任务应成功: %v", err)
	}
	<-executor.started
	for i := 0; i < maxQueuedJobs; i++ {
		if _, err := runner.Start(nodes(1), Options{}); err != nil {
			t.Fatalf("第 %d 个排队任务应被接受: %v", i+1, err)
		}
	}
	if _, err := runner.Start(nodes(1), Options{}); err != ErrQueueFull {
		t.Fatalf("排队满后应返回 ErrQueueFull，实际 %v", err)
	}
}

/* ------------------------------------------------------------------ *
 * 离线重算：只读本地缓存，绝不发起网络探测
 * ------------------------------------------------------------------ */

type fakeOfflineCache struct {
	result NodeResult
	runID  string
	ok     bool
	calls  int
}

func (c *fakeOfflineCache) CachedResult(_ context.Context, _ string) (NodeResult, string, bool) {
	c.calls++
	return c.result, c.runID, c.ok
}

type exitExecutor struct {
	mu     sync.Mutex
	ip     string
	calls  int
	block  chan struct{}
	failed bool
}

func (e *exitExecutor) Run(ctx context.Context, node NodeRef, _ Options) NodeResult {
	e.mu.Lock()
	e.calls++
	e.mu.Unlock()
	if e.block != nil {
		select {
		case <-e.block:
		case <-ctx.Done():
			return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "unknown", Error: "已取消"}
		}
	}
	if e.failed {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "unknown", Error: "内核查不到"}
	}
	e.mu.Lock()
	ip := e.ip
	e.mu.Unlock()
	return NodeResult{
		NodeID: node.ID, NodeName: node.Name, Status: "ok",
		ExitIP: &Evidence{Status: "ok", IP: ip},
	}
}

func TestOfflineRecalcOnlyConsumesCache(t *testing.T) {
	executor := &exitExecutor{ip: "203.0.113.9"}
	cache := &fakeOfflineCache{
		result: NodeResult{NodeID: "n", NodeName: "n", Status: "ok", ExitIP: &Evidence{Status: "ok", IP: "198.51.100.7"}},
		runID:  "run_prev",
		ok:     true,
	}
	runner := NewRunner(executor)
	runner.SetOfflineCache(cache)

	job, err := runner.StartSpec(Spec{
		Nodes:   []NodeRef{{ID: "n1", Name: "节点一", Protocol: "ss"}},
		Options: Options{RunMode: RunModeOfflineRecalc},
	})
	if err != nil {
		t.Fatalf("离线重算应受理: %v", err)
	}
	final := waitStatus(t, runner, job.ID, StatusDone)
	if executor.calls != 0 {
		t.Fatalf("离线重算不得调用执行器（那会发起网络探测），实际 %d 次", executor.calls)
	}
	if cache.calls != 1 {
		t.Fatalf("离线重算应读一次本地缓存，实际 %d 次", cache.calls)
	}
	if len(final.Results) != 1 {
		t.Fatalf("应有 1 条结果，实际 %d", len(final.Results))
	}
	result := final.Results[0]
	if !result.Recalculated || result.CacheRunID != "run_prev" {
		t.Fatalf("结果应标注来自缓存且给出来源任务，实际 %+v", result)
	}
	if result.ExitIP == nil || result.ExitIP.IP != "198.51.100.7" {
		t.Fatalf("离线重算应复用缓存出口，实际 %+v", result.ExitIP)
	}
}

func TestOfflineRecalcWithoutCacheStaysUnknown(t *testing.T) {
	executor := &exitExecutor{ip: "203.0.113.9"}
	runner := NewRunner(executor)
	runner.SetOfflineCache(&fakeOfflineCache{ok: false})

	job, err := runner.StartSpec(Spec{
		Nodes:   []NodeRef{{ID: "n1", Name: "节点一"}},
		Options: Options{RunMode: RunModeOfflineRecalc},
	})
	if err != nil {
		t.Fatalf("离线重算应受理: %v", err)
	}
	final := waitStatus(t, runner, job.ID, StatusDone)
	if executor.calls != 0 {
		t.Fatalf("没有缓存也不得回退到在线探测，实际调用 %d 次", executor.calls)
	}
	if len(final.Results) != 1 || final.Results[0].Status != "unknown" {
		t.Fatalf("无缓存应如实落 unknown，实际 %+v", final.Results)
	}
	if !strings.Contains(final.Results[0].Error, "没有可用的本地缓存") {
		t.Fatalf("无缓存的理由应说明清楚，实际 %q", final.Results[0].Error)
	}
	if final.Results[0].Recalculated {
		t.Fatalf("没有缓存时不得标成「已重算」")
	}
}

/* ------------------------------------------------------------------ *
 * 出口漂移（Word 5.2.2④ / 表7）
 * ------------------------------------------------------------------ */

type fakeExitHistory struct {
	mu      sync.Mutex
	records map[string]ExitRecord
}

func newFakeExitHistory() *fakeExitHistory {
	return &fakeExitHistory{records: map[string]ExitRecord{}}
}

func (h *fakeExitHistory) LastExit(_ context.Context, nodeID string) (ExitRecord, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	record, ok := h.records[nodeID]
	return record, ok
}

func (h *fakeExitHistory) RecordExit(_ context.Context, record ExitRecord) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records[record.NodeID] = record
	return nil
}

func TestDriftMarksChangeAndSame(t *testing.T) {
	executor := &exitExecutor{ip: "203.0.113.10"}
	history := newFakeExitHistory()
	runner := NewRunner(executor)
	runner.SetExitHistory(history)
	ref := []NodeRef{{ID: "n1", Name: "节点一"}}

	// 第一次：没有基线，不得编造「与上次检查一致」。
	first, err := runner.Start(ref, Options{})
	if err != nil {
		t.Fatalf("第一次检查应成功: %v", err)
	}
	firstDone := waitStatus(t, runner, first.ID, StatusDone)
	if firstDone.Results[0].Drift != nil {
		t.Fatalf("首次检查没有基线，Drift 应为空，实际 %+v", firstDone.Results[0].Drift)
	}

	// 第二次：出口没变 → 与上次检查一致。
	second, err := runner.Start(ref, Options{})
	if err != nil {
		t.Fatalf("第二次检查应成功: %v", err)
	}
	secondDone := waitStatus(t, runner, second.ID, StatusDone)
	drift := secondDone.Results[0].Drift
	if drift == nil || drift.Changed {
		t.Fatalf("出口相同应标记未漂移，实际 %+v", drift)
	}
	if drift.Message != DriftMessageSame || drift.PreviousExitIP != "203.0.113.10" {
		t.Fatalf("相同出口应显示「与上次检查一致」并给出上次 IP，实际 %+v", drift)
	}

	// 第三次：出口变了 → 标记漂移并说明纯净度已重算。
	executor.mu.Lock()
	executor.ip = "198.51.100.20"
	executor.mu.Unlock()
	third, err := runner.Start(ref, Options{})
	if err != nil {
		t.Fatalf("第三次检查应成功: %v", err)
	}
	thirdDone := waitStatus(t, runner, third.ID, StatusDone)
	drift = thirdDone.Results[0].Drift
	if drift == nil || !drift.Changed {
		t.Fatalf("出口变化应标记漂移，实际 %+v", drift)
	}
	if drift.Message != DriftMessageChanged || drift.PreviousExitIP != "203.0.113.10" {
		t.Fatalf("漂移说明应与 Word 5.2.2④ 一致，实际 %+v", drift)
	}
}

// 取消的任务不能成为漂移基线：半截结果不是「上一次检查」。
func TestCancelledRunDoesNotBecomeBaseline(t *testing.T) {
	gate := make(chan struct{})
	executor := &exitExecutor{ip: "203.0.113.11", block: gate}
	history := newFakeExitHistory()
	runner := NewRunner(executor)
	runner.SetExitHistory(history)
	ref := []NodeRef{{ID: "n1", Name: "节点一"}}

	job, err := runner.Start(ref, Options{})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	// 等执行器真正进入 Run，再取消。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		executor.mu.Lock()
		calls := executor.calls
		executor.mu.Unlock()
		if calls > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := runner.Cancel(job.ID); err != nil {
		t.Fatalf("取消失败: %v", err)
	}
	waitStatus(t, runner, job.ID, StatusCanceled)
	if _, ok := history.LastExit(context.Background(), "n1"); ok {
		t.Fatalf("取消的任务不得写入出口基线")
	}
}

// 全量刷新必须把 force=true 传到画像层；增量则是 false。
func TestFullRefreshForcesProfileRefresh(t *testing.T) {
	stub := &profileRefresherStub{}
	executor := &ListenerExecutor{IPProfile: stub}
	executor.profileVerdict(context.Background(), "203.0.113.1", RunModeIncremental)
	if stub.forced {
		t.Fatalf("增量模式不应强制刷新画像")
	}
	executor.profileVerdict(context.Background(), "203.0.113.1", RunModeFullRefresh)
	if !stub.forced {
		t.Fatalf("全量刷新必须强制刷新名单并绕过画像缓存")
	}
}

type profileRefresherStub struct {
	forced bool
}

func (s *profileRefresherStub) ProfileFor(context.Context, string) TorVerdict {
	return TorVerdict{Status: TorMiss}
}

func (s *profileRefresherStub) ProfileForMode(_ context.Context, _ string, force bool) TorVerdict {
	s.forced = force
	return TorVerdict{Status: TorMiss}
}

// 离线重算复用的是缓存里的旧出口，它不是新的在线观察（返工项 B3）：
// 写进出口历史会把真实的 A→B 变化改写成 B→B「一致」。
func TestOfflineRecalcDoesNotCreateExitBaseline(t *testing.T) {
	executor := &exitExecutor{ip: "203.0.113.40"}
	history := newFakeExitHistory()
	runner := NewRunner(executor)
	runner.SetExitHistory(history)
	runner.SetOfflineCache(&fakeOfflineCache{
		result: NodeResult{NodeID: "n1", NodeName: "节点一", Status: "ok", ExitIP: &Evidence{Status: "ok", IP: "198.51.100.7"}},
		runID:  "run_prev",
		ok:     true,
	})
	ref := []NodeRef{{ID: "n1", Name: "节点一"}}

	offline, err := runner.StartSpec(Spec{Nodes: ref, Options: Options{RunMode: RunModeOfflineRecalc}})
	if err != nil {
		t.Fatalf("离线重算应受理: %v", err)
	}
	offlineDone := waitStatus(t, runner, offline.ID, StatusDone)
	if !offlineDone.Results[0].Recalculated {
		t.Fatalf("离线结果应标记为缓存复用")
	}
	if _, ok := history.LastExit(context.Background(), "n1"); ok {
		t.Fatalf("离线重算的缓存出口不得写成新的在线基线")
	}

	// 随后在线跑一次：没有基线，就不能凭空说「与上次检查一致」。
	online, err := runner.Start(ref, Options{})
	if err != nil {
		t.Fatalf("在线检查应成功: %v", err)
	}
	onlineDone := waitStatus(t, runner, online.ID, StatusDone)
	if onlineDone.Results[0].Drift != nil {
		t.Fatalf("离线重算没建基线，首次在线检查不应有漂移结论，实际 %+v", onlineDone.Results[0].Drift)
	}
}

// stagedExecutor 让第一个节点直接完成、第二个节点卡住，用于制造「完成一半再取消」。
type stagedExecutor struct {
	mu    sync.Mutex
	calls int
	gate  chan struct{}
}

func (e *stagedExecutor) Run(ctx context.Context, node NodeRef, _ Options) NodeResult {
	e.mu.Lock()
	e.calls++
	call := e.calls
	e.mu.Unlock()
	if call == 1 {
		return NodeResult{
			NodeID: node.ID, NodeName: node.Name, Status: "ok",
			ExitIP: &Evidence{Status: "ok", IP: "198.51.100.21"},
		}
	}
	select {
	case <-e.gate:
	case <-ctx.Done():
	}
	return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "unknown", Error: "已取消"}
}

// a3 完成口径（监督方解释）：整任务 done 才推进基线。取消的任务保留已收集的
// 节点结果（Word 表12「已完成的节点结果会保留」），但**不推进**出口历史——
// 前一轮按「节点级完成」推进的解释已被撤回，这里用负向断言把它钉住。
func TestCanceledTaskPreservesResultsButDoesNotAdvanceHistory(t *testing.T) {
	executor := &stagedExecutor{gate: make(chan struct{})}
	history := newFakeExitHistory()
	runner := NewRunner(executor)
	runner.SetExitHistory(history)
	ref := []NodeRef{{ID: "n1", Name: "节点一"}, {ID: "n2", Name: "节点二"}}

	job, err := runner.Start(ref, Options{})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	// 等第一个节点结果写入，再取消（第二个节点此时卡在 Run 里）。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		current, err := runner.Get(job.ID)
		if err != nil {
			t.Fatalf("读取任务失败: %v", err)
		}
		if current.Completed == 1 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := runner.Cancel(job.ID); err != nil {
		t.Fatalf("取消失败: %v", err)
	}
	final := waitStatus(t, runner, job.ID, StatusCanceled)
	// 结果必须保留：取消不清空已收集的证据（第一个节点还带着真实出口）。
	withExit := 0
	for _, result := range final.Results {
		if result.ExitIP != nil && result.ExitIP.IP != "" {
			withExit++
		}
	}
	if withExit != 1 {
		t.Fatalf("取消的任务应保留 1 条带出口的结果快照，实际 %d（结果数 %d）", withExit, len(final.Results))
	}
	if _, ok := history.LastExit(context.Background(), "n1"); ok {
		t.Fatalf("取消的任务不得推进出口基线（整任务 done 才推进）")
	}
	if _, ok := history.LastExit(context.Background(), "n2"); ok {
		t.Fatalf("取消的任务里未完成节点更不得写基线")
	}
}

// acceptingHistory 是一个「一定接受写入」的 history sink：它记录写入次数，
// 并记录调用时传入 ctx 的取消状态。用它可以把「门禁在状态位」与
// 「写入失败被吞掉」区分开——如果门禁写错，这里会明确多出一次调用。
type acceptingHistory struct {
	mu          sync.Mutex
	records     []ExitRecord
	ctxCanceled []bool
}

func (h *acceptingHistory) LastExit(_ context.Context, _ string) (ExitRecord, bool) {
	return ExitRecord{}, false
}

func (h *acceptingHistory) RecordExit(ctx context.Context, record ExitRecord) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, record)
	h.ctxCanceled = append(h.ctxCanceled, ctx.Err() != nil)
	return nil
}

func (h *acceptingHistory) snapshot() ([]ExitRecord, []bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]ExitRecord(nil), h.records...), append([]bool(nil), h.ctxCanceled...)
}

// a3 完成口径的资格表：只有「终态 done + 在线 + 非缓存复用 + 有出口」才写基线。
// 这里用未取消的 context 和一定接受写入的 sink，因此 cancel/failed 的零写入
// 只能来自显式状态门禁，而不是被取消的 ctx 或写库失败掩盖。
func TestExitHistoryEligibilityIsExplicitStatusGate(t *testing.T) {
	exit := &Evidence{Status: "ok", IP: "198.51.100.51"}
	base := Job{ID: "run_x", RunMode: RunModeIncremental, FinishedAt: time.Now()}
	cases := []struct {
		name string
		job  Job
		want int
	}{
		{
			name: "done 在线且有出口",
			job: Job{ID: base.ID, Status: StatusDone, RunMode: RunModeIncremental, FinishedAt: base.FinishedAt,
				Results: []NodeResult{{NodeID: "n1", Status: "ok", ExitIP: exit}}},
			want: 1,
		},
		{
			name: "canceled 即使有真实出口也不推进",
			job: Job{ID: base.ID, Status: StatusCanceled, RunMode: RunModeIncremental, FinishedAt: base.FinishedAt,
				Results: []NodeResult{{NodeID: "n1", Status: "ok", ExitIP: exit}}},
			want: 0,
		},
		{
			name: "failed 即使有真实出口也不推进",
			job: Job{ID: base.ID, Status: StatusFailed, RunMode: RunModeIncremental, FinishedAt: base.FinishedAt,
				Results: []NodeResult{{NodeID: "n1", Status: "ok", ExitIP: exit}}},
			want: 0,
		},
		{
			name: "done 但离线重算不推进",
			job: Job{ID: base.ID, Status: StatusDone, RunMode: RunModeOfflineRecalc, FinishedAt: base.FinishedAt,
				Results: []NodeResult{{NodeID: "n1", Status: "ok", ExitIP: exit}}},
			want: 0,
		},
		{
			name: "done 但该结果来自缓存复用不推进",
			job: Job{ID: base.ID, Status: StatusDone, RunMode: RunModeIncremental, FinishedAt: base.FinishedAt,
				Results: []NodeResult{{NodeID: "n1", Status: "ok", ExitIP: exit, Recalculated: true}}},
			want: 0,
		},
		{
			name: "done 但没有出口证据（无数据不是完成）",
			job: Job{ID: base.ID, Status: StatusDone, RunMode: RunModeIncremental, FinishedAt: base.FinishedAt,
				Results: []NodeResult{{NodeID: "n1", Status: "unknown"}}},
			want: 0,
		},
	}
	for _, testCase := range cases {
		history := &acceptingHistory{}
		runner := NewRunner(&exitExecutor{ip: "203.0.113.1"})
		runner.SetExitHistory(history)
		runner.recordExits(context.Background(), testCase.job)
		records, canceled := history.snapshot()
		if len(records) != testCase.want {
			t.Fatalf("%s：应写入 %d 次，实际 %d", testCase.name, testCase.want, len(records))
		}
		for _, flag := range canceled {
			if flag {
				t.Fatalf("%s：写入基线不该拿到已取消的 ctx", testCase.name)
			}
		}
	}
}

// gatedHistory 在 RecordExit 里停住，用于证明「done 已判定后，任务 ctx 被
// 并发取消不会连坐基线写入」——写入用的是独立的有界上下文。
type gatedHistory struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	mu      sync.Mutex
	ctxErr  error
	writes  int
}

func newGatedHistory() *gatedHistory {
	return &gatedHistory{entered: make(chan struct{}), release: make(chan struct{})}
}

func (h *gatedHistory) LastExit(_ context.Context, _ string) (ExitRecord, bool) {
	return ExitRecord{}, false
}

func (h *gatedHistory) RecordExit(ctx context.Context, _ ExitRecord) error {
	h.mu.Lock()
	h.ctxErr = ctx.Err()
	h.writes++
	h.mu.Unlock()
	h.once.Do(func() { close(h.entered) })
	<-h.release
	return nil
}

func TestDoneHistoryWriteSurvivesConcurrentShutdown(t *testing.T) {
	history := newGatedHistory()
	executor := &exitExecutor{ip: "198.51.100.61"}
	runner := NewRunner(executor)
	runner.SetExitHistory(history)

	if _, err := runner.Start([]NodeRef{{ID: "n1", Name: "节点一"}}, Options{}); err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	// 等基线写入真正开始（此时任务状态已经判定为 done）。
	select {
	case <-history.entered:
	case <-time.After(2 * time.Second):
		t.Fatalf("等待基线写入开始超时")
	}

	shutdownDone := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		shutdownDone <- runner.Shutdown(ctx)
	}()
	// Shutdown 会取消任务 ctx，但必须等活动任务真正收尾——基线还没写完，不能返回。
	select {
	case <-shutdownDone:
		t.Fatalf("基线写入未完成时 Shutdown 不应返回")
	case <-time.After(100 * time.Millisecond):
	}
	close(history.release)
	select {
	case err := <-shutdownDone:
		if err != nil {
			t.Fatalf("Shutdown 失败: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("等待 Shutdown 返回超时")
	}

	history.mu.Lock()
	defer history.mu.Unlock()
	if history.writes != 1 {
		t.Fatalf("done 任务应写入一次基线，实际 %d", history.writes)
	}
	if history.ctxErr != nil {
		t.Fatalf("基线写入应使用独立上下文，却被任务 ctx 取消：%v", history.ctxErr)
	}
}
