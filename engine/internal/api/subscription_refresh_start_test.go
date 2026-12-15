package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/scheduler"
	"ipcheck/engine/internal/store"
)

/* ------------------------------------------------------------------ *
 * P1-001 剩余：受理与开跑之间隔着一次订阅刷新
 *
 * 刷新持有串行通道时受理的检查只排队，受理时已经按当时的节点快照解析好了清单；
 * 刷新成功后整份节点表被替换，受理时的节点 ID 已被删除。任务必须在真正持有串行
 * 通道、探测任何节点之前，按受理时的范围重新解析一次（check.Spec.ResolveAtStart），
 * 否则会对已删除的节点发起探测、读取凭据并写下 secret_missing。
 *
 * 全部使用合成 SQLite + 本机 httptest 订阅源（刷新的请求真正阻塞在源上），不访问外网。
 * ------------------------------------------------------------------ */

// queuedBehindRefreshExecutor 记录执行器实际探测到的节点 ID，以及这次探测是否带
// 纯净度检查项（刷新联动检查带 AI + Purity，受理的检查只带 AI）。
type queuedBehindRefreshExecutor struct {
	mu     sync.Mutex
	probed []refreshProbe
}

type refreshProbe struct {
	nodeID string
	purity bool
}

func newQueuedBehindRefreshExecutor() *queuedBehindRefreshExecutor {
	return &queuedBehindRefreshExecutor{}
}

func (e *queuedBehindRefreshExecutor) Run(_ context.Context, node check.NodeRef, options check.Options) check.NodeResult {
	e.mu.Lock()
	e.probed = append(e.probed, refreshProbe{nodeID: node.ID, purity: options.Purity})
	e.mu.Unlock()
	return check.NodeResult{
		NodeID: node.ID, NodeName: node.Name, Status: "ok",
		AI: map[string]*check.Evidence{
			"openai":  {Status: "ok"},
			"claude":  {Status: "ok"},
			"gemini":  {Status: "ok"},
			"chatgpt": {Status: "ok"},
		},
	}
}

func (e *queuedBehindRefreshExecutor) probes() []refreshProbe {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]refreshProbe(nil), e.probed...)
}

func (e *queuedBehindRefreshExecutor) resetProbed() {
	e.mu.Lock()
	e.probed = nil
	e.mu.Unlock()
}

const refreshStartNodeThree = "ss://YWVzLTI1Ni1nY206cGFzcw==@three.example.com:8388#%E8%8A%82%E7%82%B9%E4%B8%89"

// blockedRefreshSource 是会真正卡住刷新的本机订阅源：导入那次请求直接返回；
// 之后的请求先通知 entered，再等测试经 release 交代目标内容或状态才写响应。
type blockedRefreshSource struct {
	server      *httptest.Server
	initial     string
	requests    atomic.Int32
	entered     chan struct{}
	enteredOnce sync.Once
	release     chan refreshReply
	releaseOnce sync.Once
}

type refreshReply struct {
	payload string
	status  int
}

func newBlockedRefreshSource(t *testing.T, initial string) *blockedRefreshSource {
	t.Helper()
	source := &blockedRefreshSource{
		initial: initial,
		entered: make(chan struct{}),
		release: make(chan refreshReply, 1),
	}
	source.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if source.requests.Add(1) == 1 {
			_, _ = w.Write([]byte(source.initial))
			return
		}
		source.enteredOnce.Do(func() { close(source.entered) })
		var reply refreshReply
		select {
		case reply = <-source.release:
		case <-r.Context().Done():
			return
		}
		if reply.status != 0 {
			http.Error(w, "boom", reply.status)
			return
		}
		_, _ = w.Write([]byte(reply.payload))
	}))
	t.Cleanup(func() {
		source.fail(http.StatusBadGateway)
		source.server.Close()
	})
	return source
}

// waitEntered 等刷新的请求真正到达订阅源（最多 5 秒）。
func (s *blockedRefreshSource) waitEntered(t *testing.T) {
	t.Helper()
	select {
	case <-s.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("刷新没有到达订阅源")
	}
}

// serve 放行被卡住的刷新，让它读到指定的订阅内容。
func (s *blockedRefreshSource) serve(payload string) {
	s.releaseOnce.Do(func() { s.release <- refreshReply{payload: payload} })
}

// fail 放行被卡住的刷新，让订阅源返回指定的状态码。
func (s *blockedRefreshSource) fail(status int) {
	s.releaseOnce.Do(func() { s.release <- refreshReply{status: status} })
}

// importURLSubscription 用 URL 导入建一条订阅：导入即拉取并写入节点（受理时的快照）。
func importURLSubscription(t *testing.T, server *Server, name, rawURL string) store.Subscription {
	t.Helper()
	body := fmt.Sprintf(`{"name":%q,"kind":"url","url":%q}`, name, rawURL)
	recorder := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions", body)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("导入订阅应 201，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("解析导入响应失败: %v", err)
	}
	return response.Subscription
}

// nodeIDsOf 从节点列表响应里取全部节点 ID（按 host 排序便于断言）。
func nodeIDsOf(t *testing.T, server *Server) []string {
	t.Helper()
	recorder := doRequestWithBody(server, http.MethodGet, "/api/v1/nodes", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("读取节点列表应 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Items []struct {
			ID   string `json:"id"`
			Host string `json:"host"`
		} `json:"items"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析节点列表失败: %v", err)
	}
	ids := make([]string, 0, len(payload.Items))
	for _, item := range payload.Items {
		ids = append(ids, item.ID)
	}
	return ids
}

// startManualRun 发起一次手动检查并返回任务 ID。
func startManualRun(t *testing.T, server *Server, nodeIDs []string) string {
	t.Helper()
	quoted := make([]string, 0, len(nodeIDs))
	for _, id := range nodeIDs {
		quoted = append(quoted, `"`+id+`"`)
	}
	list := strings.Join(quoted, ",")
	body := fmt.Sprintf(`{"nodeIds":[%s],"scope":{"kind":"manual","nodeIds":[%s]},"checkItems":["ai"]}`, list, list)
	recorder := doRequestWithBody(server, http.MethodPost, "/api/v1/runs", body)
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("发起手动检查应 202，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	var job check.Job
	if err := json.Unmarshal(recorder.Body.Bytes(), &job); err != nil {
		t.Fatalf("解析任务失败: %v", err)
	}
	return job.ID
}

// runJobUntilDone 轮询任务直到终态（最多 5 秒）。
func runJobUntilDone(t *testing.T, server *Server, id string) check.Job {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		job, err := server.runs.Get(id)
		if err != nil {
			t.Fatalf("读取任务失败: %v", err)
		}
		switch job.Status {
		case check.StatusDone, check.StatusFailed, check.StatusCanceled:
			return job
		}
		time.Sleep(10 * time.Millisecond)
	}
	job, _ := server.runs.Get(id)
	t.Fatalf("等待任务终态超时，当前 %s（%s）", job.Status, job.Error)
	return check.Job{}
}

func seedAIHistory(t *testing.T, server *Server, executor *queuedBehindRefreshExecutor, nodeIDs []string) {
	t.Helper()
	nodes, err := server.nodeRefs(context.Background(), nodeIDs)
	if err != nil {
		t.Fatalf("读取合成节点失败: %v", err)
	}
	job, err := server.runs.StartSpec(check.Spec{
		Nodes:         nodes,
		Options:       check.Options{AI: true},
		CheckItems:    []string{check.ItemAI},
		SpeedVolumeMB: check.SpeedVolumeDefaultMB,
		QueuedBy:      "test-seed-ai-history",
	})
	if err != nil {
		t.Fatalf("启动 AI 样本任务失败: %v", err)
	}
	if done := runJobUntilDone(t, server, job.ID); done.Status != check.StatusDone {
		t.Fatalf("准备 AI 样本任务失败: %s", done.Error)
	}
	if err := server.store.SetThresholds(context.Background(), store.Thresholds{
		AIMinAvailable: 1, AITotal: 3, MaxLatencyMS: 300, MinPurity: 70, MinSpeedMbps: 2,
	}); err != nil {
		t.Fatalf("设置合成 AI 门槛失败: %v", err)
	}
	executor.resetProbed()
}

// enableAutoCheck 经 PATCH 打开订阅的「更新后自动检查」，返回后刷新成功才会联动发起
// AI+Purity 检查——这是「刷新期间受理的检查」之外的另一条真实入口。
func enableAutoCheck(t *testing.T, server *Server, sub store.Subscription) {
	t.Helper()
	enabled := true
	body := fmt.Sprintf(`{"autoCheck":%t}`, enabled)
	recorder := doRequestWithBody(server, http.MethodPatch, "/api/v1/subscriptions/"+sub.ID, body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("打开自动检查应 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
}

// waitExclusiveHeld 等串行通道被独占写操作（此处是卡住的刷新）占用。
func waitExclusiveHeld(t *testing.T, server *Server) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for server.runs.Exclusive().Label == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if server.runs.Exclusive().Label == "" {
		t.Fatal("刷新没有持有串行通道")
	}
}

// runQueuedBehindRefresh 搭好「刷新卡住 → 受理检查排队 → 放行刷新 → 检查跑完」的共用流程，
// 返回服务端、执行器、受理时的节点 ID 与跑完的任务。
func runQueuedBehindRefresh(t *testing.T, name string, aiHistory bool, start func(*Server, []string) string, reply func(*blockedRefreshSource), wantRefreshErr bool) (*Server, *queuedBehindRefreshExecutor, []string, check.Job) {
	t.Helper()
	st := openSettingsStore(t)
	source := newBlockedRefreshSource(t, refreshDiffNodeOne+"\n"+refreshDiffNodeTwo)
	seed := refreshDiffServer(t, st, source.server.URL, &recordingExecutor{})
	sub := importURLSubscription(t, seed, name, source.server.URL)
	executor := newQueuedBehindRefreshExecutor()
	server := refreshDiffServer(t, st, source.server.URL, executor)
	enableAutoCheck(t, server, sub)
	ids := nodeIDsOf(t, server)
	if len(ids) != 2 {
		t.Fatalf("受理前应有 2 个节点，实际 %d", len(ids))
	}
	if aiHistory {
		seedAIHistory(t, server, executor, ids[:1])
	}

	refreshDone := make(chan error, 1)
	go func() {
		refreshDone <- server.RefreshSubscription(context.Background(), sub.ID)
	}()
	source.waitEntered(t)
	waitExclusiveHeld(t, server)

	runID := start(server, ids)
	job, err := server.runs.Get(runID)
	if err != nil || job.Status != check.StatusQueued {
		t.Fatalf("刷新期间受理的检查应排队，实际 %+v / %v", job, err)
	}
	if probes := executor.probes(); len(probes) != 0 {
		t.Fatalf("排队期间不应有探测，实际 %v", probes)
	}

	reply(source)
	refreshErr := <-refreshDone
	if wantRefreshErr {
		if refreshErr == nil {
			t.Fatal("刷新本应失败")
		}
	} else if refreshErr != nil {
		t.Fatalf("刷新失败: %v", refreshErr)
	}

	done := runJobUntilDone(t, server, runID)
	if done.Status != check.StatusDone {
		t.Fatalf("检查应跑完，实际 %s（%s）", done.Status, done.Error)
	}
	return server, executor, ids, done
}

func idSet(ids []string) map[string]bool {
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set
}

func resultIDSet(done check.Job) map[string]bool {
	set := make(map[string]bool, len(done.Results))
	for _, result := range done.Results {
		set[result.NodeID] = true
	}
	return set
}

func assertSameIDs(t *testing.T, got, want map[string]bool, label string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s集合不符，实际 %v，期望 %v", label, got, want)
	}
	for id := range want {
		if !got[id] {
			t.Fatalf("%s集合不符，实际 %v，期望 %v", label, got, want)
		}
	}
}

// assertLeadingPurityProbes 断言最前面 count 个探测是刷新联动的 purity 检查，
// 覆盖的节点集合为 want（同批内不按并发顺序断言）。
func assertLeadingPurityProbes(t *testing.T, probes []refreshProbe, count int, want map[string]bool) {
	t.Helper()
	if len(probes) < count {
		t.Fatalf("探测数量不足，实际 %v", probes)
	}
	got := make(map[string]bool, count)
	for i := 0; i < count; i++ {
		if !probes[i].purity {
			t.Fatalf("第 %d 次探测应是 purity 联动检查，实际 %v", i, probes)
		}
		got[probes[i].nodeID] = true
	}
	assertSameIDs(t, got, want, "刷新联动检查探测")
}

func nonPurityIDSet(probes []refreshProbe) map[string]bool {
	set := make(map[string]bool, len(probes))
	for _, probe := range probes {
		if !probe.purity {
			set[probe.nodeID] = true
		}
	}
	return set
}

// TestManualCheckQueuedBehindRefreshRunsCurrentSnapshot：手动入口的竞态——
// 刷新持有串行通道时受理的手动检查只排队，受理时解析的是刷新前的节点；
// 刷新成功把节点换成新快照后，任务开跑前必须重新解析，只跑仍存在的节点。
func TestManualCheckQueuedBehindRefreshRunsCurrentSnapshot(t *testing.T) {
	server, executor, ids, done := runQueuedBehindRefresh(t, "手动入口", false,
		func(s *Server, ids []string) string { return startManualRun(t, s, ids) },
		func(source *blockedRefreshSource) {
			source.serve(refreshDiffNodeOne + "\n" + refreshStartNodeThree)
		},
		false)

	current := idSet(nodeIDsOf(t, server))
	if _, ok := current[ids[1]]; ok {
		t.Fatalf("刷新后受理时的第二个节点不应仍存在，当前 %v", current)
	}

	probes := executor.probes()
	if len(probes) != 3 {
		t.Fatalf("应为刷新联动 2 次 + 手动 1 次探测，实际 %v", probes)
	}
	assertLeadingPurityProbes(t, probes, 2, current)
	if probes[2].purity || probes[2].nodeID != ids[0] {
		t.Fatalf("手动检查应只探测受理时仍存在的节点 %s，实际 %v", ids[0], probes[2])
	}

	if done.Total != 1 || len(done.Results) != 1 {
		t.Fatalf("手动检查应只跑 1 个仍存在的节点，实际 total=%d results=%d", done.Total, len(done.Results))
	}
	if done.Results[0].NodeID != ids[0] {
		t.Fatalf("手动检查结果应为 %s，实际 %s", ids[0], done.Results[0].NodeID)
	}
}

// TestScheduledCheckQueuedBehindRefreshKeepsManualScope：订阅更新调度入口的竞态。
// 「全部节点」在刷新后跑新快照；「仅 AI 可用」收窄成手动清单时，只认受理时那批
// 节点里仍存在的，绝不扩大到刷新后新出现的节点。
func TestScheduledCheckQueuedBehindRefreshKeepsManualScope(t *testing.T) {
	serveNewSnapshot := func(source *blockedRefreshSource) {
		source.serve(refreshDiffNodeOne + "\n" + refreshStartNodeThree)
	}
	startAll := func(s *Server, _ []string) string {
		id, err := s.StartScheduledCheck(context.Background(), scheduler.Job{
			Name: "定时体检", CheckItems: []string{check.ItemAI}, Scope: store.ScopeAllNodes,
		})
		if err != nil {
			t.Fatalf("受理失败: %v", err)
		}
		return id
	}
	startAI := func(s *Server, _ []string) string {
		id, err := s.StartScheduledCheck(context.Background(), scheduler.Job{
			Name: "定时体检", CheckItems: []string{check.ItemAI}, Scope: store.ScopeAIAvailable,
		})
		if err != nil {
			t.Fatalf("受理失败: %v", err)
		}
		return id
	}

	t.Run("全部节点跑刷新后的新快照", func(t *testing.T) {
		server, executor, _, done := runQueuedBehindRefresh(t, "调度全部", false, startAll, serveNewSnapshot, false)

		current := idSet(nodeIDsOf(t, server))
		probes := executor.probes()
		if len(probes) != 4 {
			t.Fatalf("应为刷新联动 2 次 + 调度 2 次探测，实际 %v", probes)
		}
		assertLeadingPurityProbes(t, probes, 2, current)
		assertSameIDs(t, nonPurityIDSet(probes), current, "定时全量检查探测")

		if done.Total != 2 || len(done.Results) != 2 {
			t.Fatalf("全部节点应跑当前快照的 2 个节点，实际 total=%d results=%d", done.Total, len(done.Results))
		}
		assertSameIDs(t, resultIDSet(done), current, "定时检查结果")
	})

	t.Run("仅AI可用不扩大到刷新后新出现的节点", func(t *testing.T) {
		server, executor, ids, done := runQueuedBehindRefresh(t, "调度收窄", true, startAI, serveNewSnapshot, false)

		current := idSet(nodeIDsOf(t, server))
		probes := executor.probes()
		if len(probes) != 3 {
			t.Fatalf("应为刷新联动 2 次 + 调度 1 次探测，实际 %v", probes)
		}
		assertLeadingPurityProbes(t, probes, 2, current)
		assertSameIDs(t, nonPurityIDSet(probes), map[string]bool{ids[0]: true}, "仅AI可用调度探测")

		if done.Total != 1 || len(done.Results) != 1 {
			t.Fatalf("仅 AI 可用应只跑受理时仍存在的 1 个节点，实际 total=%d results=%d", done.Total, len(done.Results))
		}
		if done.Results[0].NodeID != ids[0] {
			t.Fatalf("仅 AI 可用的调度任务不应改跑其他节点，实际结果 %s，期望 %s", done.Results[0].NodeID, ids[0])
		}
	})
}

// TestRefreshFailureLeavesQueuedCheckOnAcceptedSnapshot：刷新失败时节点表没有被改动，
// 排队的检查开跑前重新解析得到的仍是受理时的那批节点，任务照常跑完。
func TestRefreshFailureLeavesQueuedCheckOnAcceptedSnapshot(t *testing.T) {
	server, executor, ids, done := runQueuedBehindRefresh(t, "失败保持", false,
		func(s *Server, ids []string) string { return startManualRun(t, s, ids) },
		func(source *blockedRefreshSource) { source.fail(http.StatusBadGateway) },
		true)

	assertSameIDs(t, idSet(nodeIDsOf(t, server)), idSet(ids), "刷新失败后节点")

	probes := executor.probes()
	if len(probes) != 2 {
		t.Fatalf("刷新失败时应只有手动检查的 2 次非 purity 探测，实际 %v", probes)
	}
	assertSameIDs(t, nonPurityIDSet(probes), idSet(ids), "刷新失败后手动检查探测")

	if done.Total != 2 || len(done.Results) != 2 {
		t.Fatalf("刷新失败时应仍跑受理时的 2 个节点，实际 total=%d results=%d", done.Total, len(done.Results))
	}
	assertSameIDs(t, resultIDSet(done), idSet(ids), "刷新失败后检查结果")
}

// TestResolveAtStartSeesAcceptedScopeNotLiveQuery：开跑前解析拿到的是「受理时的范围」，
// 不是重新读一次数据库：手动范围的受理清单在刷新后被换掉时，解析函数收到的仍是
// 受理时那份 Spec（节点 ID 是受理时的），由它决定怎么收窄。
//
// 这条用例不依赖真实 SQLite 时序，而是直接在 Server 上调用 resolveSpecNodesAtStart，
// 验证它按 Spec.Scope 分派、且手动范围只返回受理清单里仍存在的节点。
func TestResolveAtStartSeesAcceptedScopeNotLiveQuery(t *testing.T) {
	ctx := context.Background()
	st := openSettingsStore(t)
	source := newRefreshSource(t, refreshDiffNodeOne+"\n"+refreshDiffNodeTwo)
	server := refreshDiffServer(t, st, source.server.URL, &recordingExecutor{})
	sub := importURLSubscription(t, server, "范围口径", source.server.URL)

	// 受理时快照：两个节点。
	accepted := nodeIDsOf(t, server)
	if len(accepted) != 2 {
		t.Fatalf("受理前应有 2 个节点，实际 %d", len(accepted))
	}
	refs := make([]check.NodeRef, 0, len(accepted))
	for _, id := range accepted {
		refs = append(refs, check.NodeRef{ID: id, Name: id, Protocol: "ss", Host: "127.0.0.1", Port: 1})
	}

	// 手动范围：解析结果只含受理清单里仍存在的节点，不包含刷新后新出现的。
	manualSpec := check.Spec{
		Nodes: refs,
		Scope: check.Scope{Kind: check.ScopeManual, NodeIDs: accepted},
	}
	resolved, err := server.resolveSpecNodesAtStart(ctx, manualSpec)
	if err != nil {
		t.Fatalf("手动范围解析失败: %v", err)
	}
	if len(resolved) != 2 {
		t.Fatalf("手动范围应返回受理时的 2 个节点，实际 %d", len(resolved))
	}

	// 按订阅范围：解析结果跟当前快照走（新节点也在内）。
	subSpec := check.Spec{
		Nodes: refs,
		Scope: check.Scope{Kind: check.ScopeSubscription, SubscriptionID: sub.ID},
	}
	resolvedSub, err := server.resolveSpecNodesAtStart(ctx, subSpec)
	if err != nil {
		t.Fatalf("按订阅范围解析失败: %v", err)
	}
	if len(resolvedSub) != 2 {
		t.Fatalf("按订阅范围应返回当前快照的 2 个节点，实际 %d", len(resolvedSub))
	}

	// 手动范围 + 受理清单里有节点已被删：只返回仍存在的，不扩大。
	stale := append([]check.NodeRef(nil), refs...)
	stale = append(stale, check.NodeRef{ID: "node_deleted", Name: "已删除", Protocol: "ss", Host: "127.0.0.1", Port: 1})
	shrunk := check.Spec{
		Nodes: stale,
		Scope: check.Scope{Kind: check.ScopeManual, NodeIDs: append(accepted, "node_deleted")},
	}
	resolvedShrunk, err := server.resolveSpecNodesAtStart(ctx, shrunk)
	if err != nil {
		t.Fatalf("收窄解析失败: %v", err)
	}
	if len(resolvedShrunk) != 2 {
		t.Fatalf("手动范围不应包含已删除节点，实际 %d 个", len(resolvedShrunk))
	}
	for _, node := range resolvedShrunk {
		if node.ID == "node_deleted" {
			t.Fatal("手动范围不应返回已删除的节点")
		}
	}

	// 全部选中节点都被删：如实报「没有可检查的节点」，不静默跑空。
	emptySpec := check.Spec{
		Nodes: []check.NodeRef{{ID: "node_gone", Name: "gone", Protocol: "ss", Host: "127.0.0.1", Port: 1}},
		Scope: check.Scope{Kind: check.ScopeManual, NodeIDs: []string{"node_gone"}},
	}
	if _, err := server.resolveSpecNodesAtStart(ctx, emptySpec); err == nil || !errors.Is(err, check.ErrNoNodes) {
		t.Fatalf("全部选中节点被删应返回 ErrNoNodes，实际 %v", err)
	}
}
