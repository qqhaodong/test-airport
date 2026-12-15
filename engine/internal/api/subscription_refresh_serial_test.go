package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/scheduler"
	"ipcheck/engine/internal/store"
)

/* ------------------------------------------------------------------ *
 * P1-001：订阅刷新与检查共用同一个全局串行通道
 *
 * 全部使用合成 SQLite + 本机 httptest 订阅源 + 阻塞执行器，不访问外网。
 * ------------------------------------------------------------------ */

// createDueURLSubscription 建一条 URL 订阅并设成「已到点自动更新」。
func createDueURLSubscription(t *testing.T, server *Server, st *store.Store, url string, due time.Time) store.Subscription {
	t.Helper()
	created := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions", `{"name":"串行","kind":"url","url":"`+url+`"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("创建订阅应 201，实际 %d：%s", created.Code, created.Body.String())
	}
	var payload struct {
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析订阅失败: %v", err)
	}
	ctx := context.Background()
	cron := "0 9 * * *"
	if _, err := st.UpdateSubscriptionFull(ctx, payload.Subscription.ID, nil, nil, nil, &cron, nil); err != nil {
		t.Fatalf("设置更新频率失败: %v", err)
	}
	if err := st.SetSubscriptionNextUpdate(ctx, payload.Subscription.ID, due); err != nil {
		t.Fatalf("设为已到点失败: %v", err)
	}
	return payload.Subscription
}

func storedNextUpdate(t *testing.T, st *store.Store, id string) time.Time {
	t.Helper()
	sub, err := st.GetSubscription(context.Background(), id)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}
	if sub.NextUpdateAt == nil {
		t.Fatal("next_update_at 不应被清空")
	}
	return *sub.NextUpdateAt
}

// hostExecutor 记录每次探测的节点 host，用来断言检查看到的是哪一份快照。
// runs 非空时还记录探测发生时串行通道是否仍被独占写操作占用（重叠即缺陷）。
type hostExecutor struct {
	mu      sync.Mutex
	seen    []string
	runs    *check.Runner
	store   *store.Store
	readErr error
	overlap bool
}

func (e *hostExecutor) Run(ctx context.Context, node check.NodeRef, _ check.Options) check.NodeResult {
	e.mu.Lock()
	e.seen = append(e.seen, node.Host)
	if e.runs != nil && e.runs.Exclusive().Label != "" {
		e.overlap = true
	}
	if _, err := e.store.NodeSecret(ctx, node.ID); err != nil {
		e.readErr = err
	}
	e.mu.Unlock()
	return check.NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
}

func (e *hostExecutor) hosts() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.seen...)
}

// TestSchedulerRefreshBusyKeepsDueUntilCheckEnds：检查先跑 → 调度刷新被判为忙、
// 不推进 next_update_at、不改节点；检查结束后的下一个 tick 才真正刷新并推进。
func TestSchedulerRefreshBusyKeepsDueUntilCheckEnds(t *testing.T) {
	st := openSettingsStore(t)
	source := newRefreshSource(t, refreshDiffNodeOne)
	executor := &blockingExecutor{release: make(chan struct{})}
	server := refreshDiffServer(t, st, source.server.URL, executor)
	loc := time.UTC
	base := time.Date(2026, 11, 5, 9, 0, 0, 0, loc)
	due := base.Add(-time.Minute)
	sub := createDueURLSubscription(t, server, st, source.server.URL, due)

	// 先手动刷新一次写入节点，好让检查有东西可跑。
	if first := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions/"+sub.ID+"/refresh", `{}`); first.Code != http.StatusOK {
		t.Fatalf("首次刷新应 200，实际 %d：%s", first.Code, first.Body.String())
	}
	if err := st.SetSubscriptionNextUpdate(context.Background(), sub.ID, due); err != nil {
		t.Fatalf("重设到点失败: %v", err)
	}
	started := doRequestWithBody(server, http.MethodPost, "/api/v1/runs", `{"scope":{"kind":"all"}}`)
	if started.Code != http.StatusAccepted {
		t.Fatalf("发起检查应 202，实际 %d：%s", started.Code, started.Body.String())
	}
	var job check.Job
	if err := json.Unmarshal(started.Body.Bytes(), &job); err != nil {
		t.Fatalf("解析任务失败: %v", err)
	}
	waitRunStatus(t, server, job.ID, check.StatusRunning)

	// 上游换了内容：如果刷新偷跑，节点表会在检查期间被替换。
	source.set(refreshDiffNodeTwo)
	testClock := base
	service := scheduler.New(st, nil)
	service.SetClock(func() time.Time { return testClock }, time.Second, loc)
	service.SetRefresh(server.RefreshSubscription)

	// 直调入口的错误必须能被 errors.Is 认出是「队列忙」。
	if err := server.RefreshSubscription(context.Background(), sub.ID); !errors.Is(err, check.ErrBusy) {
		t.Fatalf("检查在跑时刷新应返回包装 check.ErrBusy 的错误，实际 %v", err)
	}
	if _, err := service.Tick(context.Background()); err != nil {
		t.Fatalf("Tick 失败: %v", err)
	}
	if next := storedNextUpdate(t, st, sub.ID); !next.Equal(due) {
		t.Fatalf("队列忙不得推进 next_update_at，期望 %v 实际 %v", due, next)
	}
	if hosts := listNodeHosts(t, server); len(hosts) != 1 || hosts[0] != "one.example.com" {
		t.Fatalf("检查期间节点不得被刷新替换，实际 %v", hosts)
	}
	if last := service.State(context.Background()).LastResult; !strings.Contains(last, "排队") {
		t.Fatalf("忙应记为排队，实际 %q", last)
	}

	close(executor.release)
	waitRunStatus(t, server, job.ID, check.StatusDone)

	testClock = base.Add(15 * time.Second)
	if _, err := service.Tick(context.Background()); err != nil {
		t.Fatalf("第二次 Tick 失败: %v", err)
	}
	if next := storedNextUpdate(t, st, sub.ID); !next.After(testClock) {
		t.Fatalf("检查结束后刷新成功才推进到未来，实际 %v", next)
	}
	if hosts := listNodeHosts(t, server); len(hosts) != 1 || hosts[0] != "two.example.com" {
		t.Fatalf("检查结束后刷新应写入新快照，实际 %v", hosts)
	}
}

// TestRefreshHoldsSerialChannelChecksQueueBehind：刷新先发生 → 拉取期间发起的检查
// 只排队；刷新写完释放后检查才开跑，探测期间通道不再被刷新占用（不重叠）。
//
// 注意：检查在受理时就解析好节点清单（Spec.Nodes），所以刷新期间受理的检查
// 跑的是受理时的快照；这里只钉「不并发写」，不改变受理即定范围的既有口径。
func TestRefreshHoldsSerialChannelChecksQueueBehind(t *testing.T) {
	st := openSettingsStore(t)
	entered := make(chan struct{})
	unblock := make(chan struct{})
	var once sync.Once
	var mu sync.Mutex
	payload := refreshDiffNodeOne
	blocking := false
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		body, wait := payload, blocking
		mu.Unlock()
		if wait {
			once.Do(func() { close(entered) })
			<-unblock
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(source.Close)

	executor := &hostExecutor{store: st}
	server := refreshDiffServer(t, st, source.URL, executor)
	executor.runs = server.runs
	sub := createDueURLSubscription(t, server, st, source.URL, time.Now().Add(time.Hour))
	if first := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions/"+sub.ID+"/refresh", `{}`); first.Code != http.StatusOK {
		t.Fatalf("首次刷新应 200，实际 %d：%s", first.Code, first.Body.String())
	}

	mu.Lock()
	payload, blocking = refreshDiffNodeTwo, true
	mu.Unlock()
	refreshDone := make(chan error, 1)
	go func() { refreshDone <- server.RefreshSubscription(context.Background(), sub.ID) }()
	<-entered

	if got := server.runs.Exclusive().Label; got != "subscription-refresh" {
		t.Fatalf("刷新期间串行通道应被占用，实际 %q", got)
	}
	started := doRequestWithBody(server, http.MethodPost, "/api/v1/runs", `{"scope":{"kind":"all"}}`)
	if started.Code != http.StatusAccepted {
		t.Fatalf("刷新期间发起检查应被受理排队，实际 %d：%s", started.Code, started.Body.String())
	}
	var job check.Job
	if err := json.Unmarshal(started.Body.Bytes(), &job); err != nil {
		t.Fatalf("解析任务失败: %v", err)
	}
	if job.Status != check.StatusQueued || job.QueuePosition != 1 {
		t.Fatalf("刷新期间检查应排队第 1 位，实际 %s / %d", job.Status, job.QueuePosition)
	}

	close(unblock)
	if err := <-refreshDone; err != nil {
		t.Fatalf("刷新应成功: %v", err)
	}
	waitRunStatus(t, server, job.ID, check.StatusDone)
	if len(executor.hosts()) == 0 {
		t.Fatal("排队的检查应在刷新释放后真正开跑")
	}
	executor.mu.Lock()
	overlap := executor.overlap
	readErr := executor.readErr
	executor.mu.Unlock()
	if overlap {
		t.Fatal("检查探测与订阅刷新发生了重叠")
	}
	if readErr != nil {
		t.Fatalf("排队任务启动时应能读取实际节点的凭据记录: %v", readErr)
	}
	if hosts := listNodeHosts(t, server); len(hosts) != 1 || hosts[0] != "two.example.com" {
		t.Fatalf("刷新应写入新快照，实际 %v", hosts)
	}
}
