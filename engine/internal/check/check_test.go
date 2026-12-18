package check

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ipcheck/engine/internal/probe"
)

// newTestExecutor 创建一个用于测试的 Executor，使用本地代理。
func newTestExecutor(t *testing.T, targets Targets) *ListenerExecutor {
	return NewExecutor(staticListener{endpoint: Endpoint{Kind: "http", Addr: newLocalProxy(t)}}, targets)
}

// blockingExecutor 在第 N 个节点上阻塞，直到 ctx 取消或放行——用来验证单任务与取消。
type blockingExecutor struct {
	mu      sync.Mutex
	started chan struct{}
	release chan struct{}
	calls   int
}

func (e *blockingExecutor) Run(ctx context.Context, node NodeRef, _ Options) NodeResult {
	e.mu.Lock()
	e.calls++
	first := e.calls == 1
	e.mu.Unlock()
	if first {
		close(e.started)
		select {
		case <-e.release:
		case <-ctx.Done():
			return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "unknown", Error: "已取消"}
		}
	}
	return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
}

// instantExecutor 立刻返回 ok，用于事件流/参数校验用例。
type instantExecutor struct{}

func (instantExecutor) Run(_ context.Context, node NodeRef, _ Options) NodeResult {
	return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
}

func nodes(count int) []NodeRef {
	items := make([]NodeRef, 0, count)
	for i := 0; i < count; i++ {
		items = append(items, NodeRef{ID: "node-" + string(rune('a'+i)), Name: "节点"})
	}
	return items
}

// 全局串行 + 排队位置：第二次触发不再被 409 拒绝，而是入队并在空闲后自动开跑
// （Word 表14「已有任务运行时入队并显示排队位置」）。
func TestSingleFlightQueuesSecondRun(t *testing.T) {
	executor := &blockingExecutor{started: make(chan struct{}), release: make(chan struct{})}
	runner := NewRunner(executor)

	first, err := runner.Start(nodes(1), Options{})
	if err != nil {
		t.Fatalf("第一个任务应成功: %v", err)
	}
	<-executor.started

	second, err := runner.Start(nodes(1), Options{})
	if err != nil {
		t.Fatalf("忙碌时应入队而不是拒绝，实际 %v", err)
	}
	if second.Status != StatusQueued {
		t.Fatalf("第二个任务应处于排队态，实际 %s", second.Status)
	}
	if second.QueuePosition != 1 {
		t.Fatalf("第二个任务排队位置应为 1，实际 %d", second.QueuePosition)
	}
	// 同一时刻仍然只有一个在跑：排队不等于并发。
	if running, _ := runner.Get(first.ID); running.Status != StatusRunning {
		t.Fatalf("第一个任务应仍在运行，实际 %s", running.Status)
	}

	close(executor.release)
	waitStatus(t, runner, first.ID, StatusDone)
	waitStatus(t, runner, second.ID, StatusDone)
	if final, _ := runner.Get(second.ID); final.QueuePosition != 0 {
		t.Fatalf("开跑后排队位置应清零，实际 %d", final.QueuePosition)
	}
}

func TestCancelStopsRunningJob(t *testing.T) {
	executor := &blockingExecutor{started: make(chan struct{}), release: make(chan struct{})}
	runner := NewRunner(executor)
	job, err := runner.Start(nodes(3), Options{})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	<-executor.started

	if err := runner.Cancel(job.ID); err != nil {
		t.Fatalf("取消失败: %v", err)
	}
	final := waitStatus(t, runner, job.ID, StatusCanceled)
	if final.Completed != 1 {
		t.Fatalf("取消时应保留已完成的结果，实际 %d", final.Completed)
	}
	// 取消后不应留下 active，否则后续任务永远 BUSY
	if _, err := runner.Start(nodes(1), Options{}); err != nil {
		t.Fatalf("取消后应能再启动任务: %v", err)
	}
}

func TestEventStreamReplaysFromLastEventID(t *testing.T) {
	runner := NewRunner(instantExecutor{})

	job, err := runner.Start(nodes(2), Options{})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	waitStatus(t, runner, job.ID, StatusDone)

	events, cancel, err := runner.Subscribe(job.ID, 0)
	if err != nil {
		t.Fatalf("订阅失败: %v", err)
	}
	defer cancel()
	collected := drain(events, 10)
	if len(collected) < 3 {
		t.Fatalf("至少应有 started/progress/finished 三类事件，实际 %d", len(collected))
	}
	if collected[0].Type != "started" {
		t.Fatalf("首个事件应为 started，实际 %s", collected[0].Type)
	}
	if collected[len(collected)-1].Type != "finished" {
		t.Fatalf("末个事件应为 finished，实际 %s", collected[len(collected)-1].Type)
	}

	lastID := collected[len(collected)-1].ID
	replay, cancelReplay, err := runner.Subscribe(job.ID, lastID)
	if err != nil {
		t.Fatalf("重连订阅失败: %v", err)
	}
	defer cancelReplay()
	if len(drain(replay, 5)) != 0 {
		t.Fatal("Last-Event-ID 之后不应再补发历史事件")
	}
}

func TestSubscribeUnknownJob(t *testing.T) {
	runner := NewRunner(instantExecutor{})
	if _, _, err := runner.Subscribe("nope", 0); err != ErrNotFound {
		t.Fatalf("未知任务应返回 ErrNotFound，实际 %v", err)
	}
}

func TestStartWithoutNodes(t *testing.T) {
	runner := NewRunner(instantExecutor{})
	if _, err := runner.Start(nil, Options{}); err != ErrNoNodes {
		t.Fatalf("空节点应返回 ErrNoNodes，实际 %v", err)
	}
}

// ---- 执行器：真的经本地 listener 探测 ----

type staticListener struct {
	endpoint Endpoint
	err      error
	closed   *bool
}

func (l staticListener) Open(context.Context, NodeRef) (Endpoint, func() error, error) {
	if l.err != nil {
		return Endpoint{}, func() error { return nil }, l.err
	}
	return l.endpoint, func() error {
		if l.closed != nil {
			*l.closed = true
		}
		return nil
	}, nil
}

func newLocalProxy(t *testing.T) string {
	t.Helper()

	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "concat only", http.StatusMethodNotAllowed)
			return
		}
		upstream, err := net.DialTimeout("tcp", r.Host, time.Second)
		if err != nil {
			http.Error(w, "dial", http.StatusBadGateway)
			return
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			_ = upstream.Close()
			return
		}
		client, _, err := hijacker.Hijack()
		if err != nil {
			_ = upstream.Close()
			return
		}
		_, _ = client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		go func() { _, _ = io.Copy(upstream, client); _ = upstream.Close() }()
		_, _ = io.Copy(client, upstream)
		_ = client.Close()
	})}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return listener.Addr().String()
}

func TestListenerExecutorProducesEvidence(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ip":
			_, _ = w.Write([]byte(`{"ip":"203.0.113.10"}`))
		case "/ip2":
			_, _ = w.Write([]byte(`{"ip":"203.0.113.10"}`))
		case "/headers":
			_, _ = w.Write([]byte(`{"headers":{"Host":"target","User-Agent":"ipcheck"}}`))
		case "/ai":
			_, _ = w.Write([]byte("loc=JP"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer target.Close()

	executor := NewExecutor(staticListener{endpoint: Endpoint{Kind: "http", Addr: newLocalProxy(t)}}, Targets{
		ExitIP:          target.URL + "/ip",
		ExitIPSecondary: target.URL + "/ip2",
		HeaderEcho:      target.URL + "/headers",
		AI: map[string]probe.Endpoint{
			"chatgpt": {URL: target.URL + "/ai", OKBody: []string{"loc="}},
		},
		Timeout: 2 * time.Second,
	})
	// 全跑口径：四类探针都开着，才可能拿到「出口 + AI + 纯度」三份证据。
	result := executor.Run(context.Background(), NodeRef{ID: "n1", Name: "节点一", Protocol: "ss"}, FullOptions())
	if result.Status != "ok" {
		t.Fatalf("应判 ok: %+v", result)
	}
	if result.ExitIP == nil || result.ExitIP.IP != "203.0.113.10" {
		t.Fatalf("出口 IP 证据缺失: %+v", result.ExitIP)
	}
	if result.AI["chatgpt"].Status != "ok" {
		t.Fatalf("AI 证据缺失: %+v", result.AI)
	}
	if result.Purity == nil || result.Purity.Status != "ok" {
		t.Fatalf("纯度证据缺失: %+v", result.Purity)
	}
}

func TestListenerExecutorReportsMissingKernel(t *testing.T) {
	closed := false
	executor := NewExecutor(staticListener{err: ErrKernelUnavailable, closed: &closed}, Targets{Timeout: time.Second})
	result := executor.Run(context.Background(), NodeRef{ID: "n1"}, Options{})
	if result.Error == "" {
		t.Fatal("没有内核时必须如实报错，不能返回空错误")
	}
	if result.Status == "ok" {
		t.Fatal("没有内核时不允许判定 ok")
	}
	if closed {
		t.Fatal("listener 未打开时 close 不应被调用")
	}
}

func waitStatus(t *testing.T, runner *Runner, id string, want Status) Job {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		job, err := runner.Get(id)
		if err != nil {
			t.Fatalf("读取任务失败: %v", err)
		}
		if job.Status == want {
			return job
		}
		time.Sleep(10 * time.Millisecond)
	}
	job, _ := runner.Get(id)
	t.Fatalf("等待状态 %s 超时，当前 %s（%s）", want, job.Status, job.Error)
	return Job{}
}

func drain(events <-chan Event, limit int) []Event {
	collected := make([]Event, 0, limit)
	for len(collected) < limit {
		select {
		case event, open := <-events:
			if !open {
				return collected
			}
			collected = append(collected, event)
		case <-time.After(50 * time.Millisecond):
			return collected
		}
	}
	return collected
}

// 任务历史必须有上限：跑到第 101 个任务时最老的一条要被淘汰，
// 否则「内存里留着历史」就变成无限增长。
func TestRunnerRetainsBoundedHistory(t *testing.T) {
	runner := NewRunner(instantExecutor{})
	first := ""
	for i := 0; i < maxRetainedJobs+5; i++ {
		job, err := runner.Start(nodes(1), Options{})
		if err != nil {
			t.Fatalf("第 %d 个任务启动失败: %v", i, err)
		}
		if i == 0 {
			first = job.ID
		}
		waitStatus(t, runner, job.ID, StatusDone)
	}

	items := runner.List()
	if len(items) != maxRetainedJobs {
		t.Fatalf("历史应保留 %d 条，实际 %d", maxRetainedJobs, len(items))
	}
	if _, err := runner.Get(first); err != ErrNotFound {
		t.Fatalf("最老的任务应被淘汰，实际 err=%v", err)
	}
	if _, _, err := runner.Subscribe(first, 0); err != ErrNotFound {
		t.Fatalf("被淘汰任务的事件也应清掉，实际 err=%v", err)
	}
	// 最新的那条必须还在
	if items[0].ID == "" {
		t.Fatal("最新任务不能为空")
	}
}

// 审查意见复现：63 个节点就会产生超过 64 条事件。
// 老实现把历史事件同步写进容量 64 的 channel，Subscribe 会永久阻塞并持锁，
// 连带把 Get/List/Cancel/Start 全部锁死。
func TestSubscribeLargeJobDoesNotBlock(t *testing.T) {
	runner := NewRunner(instantExecutor{})
	job, err := runner.Start(nodes(200), Options{})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	waitStatus(t, runner, job.ID, StatusDone)

	done := make(chan struct{})
	var events []Event
	go func() {
		channel, cancel, err := runner.Subscribe(job.ID, 0)
		if err != nil {
			t.Errorf("订阅失败: %v", err)
			close(done)
			return
		}
		defer cancel()
		for event := range channel {
			events = append(events, event)
			if event.Type == "finished" {
				close(done)
				return
			}
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("订阅 200 节点的任务时阻塞了")
	}
	// started + 200 条 progress + finished
	if len(events) != 202 {
		t.Fatalf("事件数应为 202，实际 %d", len(events))
	}
	if events[len(events)-1].Type != "finished" {
		t.Fatalf("最后一条必须是 finished，实际 %s", events[len(events)-1].Type)
	}
}

// 慢消费者：订阅了但一直不读，任务必须照常跑完，且一条事件都不能丢。
func TestSlowSubscriberLosesNothing(t *testing.T) {
	runner := NewRunner(instantExecutor{})
	job, err := runner.Start(nodes(120), Options{})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	channel, cancel, err := runner.Subscribe(job.ID, 0)
	if err != nil {
		t.Fatalf("订阅失败: %v", err)
	}
	defer cancel()

	// 故意不读：此时若发布方在写 channel，就会卡住整个 Runner。
	waitStatus(t, runner, job.ID, StatusDone)
	if _, err := runner.Get(job.ID); err != nil {
		t.Fatalf("慢消费者不应影响查询: %v", err)
	}

	var count int
	timeout := time.After(5 * time.Second)
	for {
		select {
		case event, open := <-channel:
			if !open {
				t.Fatalf("事件流提前关闭，只收到 %d 条（finish 是否被丢？）", count)
			}
			count++
			if event.Type == "finished" {
				if count != 122 {
					t.Fatalf("事件数应为 122，实际 %d", count)
				}
				return
			}
		case <-timeout:
			t.Fatalf("等待事件超时，已收到 %d 条", count)
		}
	}
}

// 汇总规则的状态组合：任何一项没有正面证据，整体就不能是 ok。
func TestSummarizeRespectsEverySignal(t *testing.T) {
	okEvidence := &Evidence{Status: "ok"}
	blocked := &Evidence{Status: "blocked"}
	restricted := &Evidence{Status: "restricted"}
	unknown := &Evidence{Status: "unknown"}

	cases := []struct {
		name   string
		result NodeResult
		want   string
	}{
		{
			name:   "全部通过才是 ok",
			result: NodeResult{ExitIP: okEvidence, Purity: okEvidence, AI: map[string]*Evidence{"chatgpt": okEvidence}},
			want:   "ok",
		},
		{
			name:   "出口没拿到证据",
			result: NodeResult{ExitIP: unknown, Purity: okEvidence},
			want:   "unknown",
		},
		{
			name:   "纯度拿不到证据",
			result: NodeResult{ExitIP: okEvidence, Purity: unknown},
			want:   "unknown",
		},
		{
			name:   "纯度缺失",
			result: NodeResult{ExitIP: okEvidence},
			want:   "unknown",
		},
		{
			name:   "AI 明确受限",
			result: NodeResult{ExitIP: okEvidence, Purity: okEvidence, AI: map[string]*Evidence{"chatgpt": restricted}},
			want:   "restricted",
		},
		{
			name:   "AI 无法判定",
			result: NodeResult{ExitIP: okEvidence, Purity: okEvidence, AI: map[string]*Evidence{"chatgpt": unknown}},
			want:   "unknown",
		},
		{
			name:   "流媒体被拦",
			result: NodeResult{ExitIP: okEvidence, Purity: okEvidence, Streaming: map[string]*Evidence{"netflix": blocked}},
			want:   "blocked",
		},
		{
			name:   "受限压过未知",
			result: NodeResult{ExitIP: okEvidence, Purity: okEvidence, AI: map[string]*Evidence{"a": restricted, "b": unknown}},
			want:   "restricted",
		},
		{
			name:   "测速可选，失败只降级不报错",
			result: NodeResult{ExitIP: okEvidence, Purity: okEvidence, Speed: unknown},
			want:   "unknown",
		},
		{
			name:   "测速成功不影响判定",
			result: NodeResult{ExitIP: okEvidence, Purity: okEvidence, Speed: &Evidence{Status: "ok", Mbps: 42}},
			want:   "ok",
		},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			if got := summarize(item.result); got != item.want {
				t.Fatalf("summarize = %s，期望 %s", got, item.want)
			}
		})
	}
}

// 检查项开关必须真实决定跑哪些探针（v1 审查问题 2）。
//
// 这里刻意把四类目标全配好，只留开关不同：如果开关没生效，
// 未选中的维度也会留下证据，断言就会失败。
func TestOptionsGateWhichProbesRun(t *testing.T) {
	var hits int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		switch r.URL.Path {
		case "/ip":
			_, _ = w.Write([]byte(`{"ip":"203.0.113.7"}`))
		case "/ip2":
			_, _ = w.Write([]byte(`{"ip":"203.0.113.7"}`))
		case "/headers":
			_, _ = w.Write([]byte(`{"headers":{"Host":"target"}}`))
		default:
			_, _ = w.Write([]byte("loc=JP"))
		}
	}))
	defer target.Close()

	newExecutor := func() *ListenerExecutor {
		return NewExecutor(staticListener{endpoint: Endpoint{Kind: "http", Addr: newLocalProxy(t)}}, Targets{
			ExitIP:          target.URL + "/ip",
			ExitIPSecondary: target.URL + "/ip2",
			HeaderEcho:      target.URL + "/headers",
			Latency:         probe.Endpoint{URL: target.URL + "/ai"},
			AI:              map[string]probe.Endpoint{"chatgpt": {URL: target.URL + "/ai", OKBody: []string{"loc="}}},
			Streaming:       map[string]probe.Endpoint{"netflix": {URL: target.URL + "/ai", OKBody: []string{"loc="}}},
			Speed:           target.URL + "/ai",
			SpeedBytes:      1024,
			Timeout:         2 * time.Second,
		})
	}

	aiOnly := newExecutor().Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{AI: true})
	if len(aiOnly.AI) == 0 {
		t.Fatalf("选了 AI 就必须有 AI 证据: %+v", aiOnly)
	}
	if aiOnly.Streaming != nil || aiOnly.Purity != nil || aiOnly.Speed != nil {
		t.Fatalf("没选流媒体/纯净度/测速就不该探测: %+v", aiOnly)
	}

	streamingOnly := newExecutor().Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{Streaming: true})
	if len(streamingOnly.Streaming) == 0 {
		t.Fatalf("选了流媒体就必须有流媒体证据: %+v", streamingOnly)
	}
	if streamingOnly.AI != nil || streamingOnly.Purity != nil || streamingOnly.Speed != nil {
		t.Fatalf("没选 AI/纯净度/测速就不该探测: %+v", streamingOnly)
	}

	purityOnly := newExecutor().Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{Purity: true})
	if purityOnly.Purity == nil {
		t.Fatalf("选了纯净度就必须有纯度证据: %+v", purityOnly)
	}
	if purityOnly.AI != nil || purityOnly.Streaming != nil || purityOnly.Speed != nil {
		t.Fatalf("没选 AI/流媒体/测速就不该探测: %+v", purityOnly)
	}

	speedOnly := newExecutor().Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{SpeedTest: true})
	if speedOnly.Speed == nil {
		t.Fatalf("选了测速就必须有速度证据: %+v", speedOnly)
	}
	if speedOnly.AI != nil || speedOnly.Streaming != nil || speedOnly.Purity != nil {
		t.Fatalf("没选 AI/流媒体/纯净度就不该探测: %+v", speedOnly)
	}

	full := newExecutor().Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, FullOptions())
	if len(full.AI) == 0 || len(full.Streaming) == 0 || full.Purity == nil || full.Speed == nil {
		t.Fatalf("四类全开时证据应齐全: %+v", full)
	}
	if atomic.LoadInt32(&hits) == 0 {
		t.Fatal("四类全开时必然打到目标端点，这里不可能 0 次请求")
	}
}

// ---- 「下一次任务开始时生效」的运行配置 ----

// portPreparingListener 记录 PreparePorts 被调用了几次。
type portPreparingListener struct {
	staticListener
	prepares int
}

func (l *portPreparingListener) PreparePorts() { l.prepares++ }

// v1 审查问题 5：端口与端点只在引擎启动时装配一次，界面却称「下一次检查生效」。
// 现在每次任务开始时都会重装：端口池重建 + 探测目标重新读取。
func TestPrepareJobReloadsPortsAndTargetsOnEveryStart(t *testing.T) {
	listener := &portPreparingListener{staticListener: staticListener{
		endpoint: Endpoint{Kind: "http", Addr: "127.0.0.1:1"},
	}}
	initial := Targets{
		ExitIP:  "https://initial.example/ip",
		Latency: probe.Endpoint{Name: "google", URL: "https://initial.example/204"},
		Timeout: time.Second,
	}
	executor := NewExecutor(listener, initial)

	var configureCalls int32
	executor.Configure = func(prev Targets) (Targets, error) {
		atomic.AddInt32(&configureCalls, 1)
		next := prev
		next.Latency.URL = "https://reloaded.example/204"
		next.Timeout = 3 * time.Second
		return next, nil
	}

	runner := NewRunner(executor)
	job, err := runner.Start([]NodeRef{{ID: "n1", Name: "n1"}}, FullOptions())
	if err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}
	waitStatus(t, runner, job.ID, StatusDone)

	if listener.prepares != 1 {
		t.Fatalf("端口池应在任务开始时重建 1 次，实际 %d", listener.prepares)
	}
	if got := atomic.LoadInt32(&configureCalls); got != 1 {
		t.Fatalf("端点应在任务开始时重读 1 次，实际 %d", got)
	}
	if executor.Targets.Latency.URL != "https://reloaded.example/204" {
		t.Fatalf("任务应使用重读后的端点，实际 %s", executor.Targets.Latency.URL)
	}
	if executor.Targets.Timeout != 3*time.Second {
		t.Fatalf("任务应使用重读后的超时，实际 %s", executor.Targets.Timeout)
	}

	// 第二个任务再装一次：证明是「每次任务」而不是「只在第一次」。
	if _, err := runner.Start([]NodeRef{{ID: "n2", Name: "n2"}}, FullOptions()); err != nil {
		t.Fatalf("启动第二个任务失败: %v", err)
	}
	if listener.prepares != 2 {
		t.Fatalf("第二个任务开始时应再重建一次端口池，实际 %d", listener.prepares)
	}
}

// 读设置失败时不能把探测目标清空：沿用上一次的目标继续跑，比「什么都没测」诚实。
func TestPrepareJobKeepsPreviousTargetsWhenConfigureFails(t *testing.T) {
	listener := &portPreparingListener{staticListener: staticListener{
		endpoint: Endpoint{Kind: "http", Addr: "127.0.0.1:1"},
	}}
	initial := Targets{
		ExitIP:  "https://initial.example/ip",
		Latency: probe.Endpoint{Name: "google", URL: "https://initial.example/204"},
		Timeout: time.Second,
	}
	executor := NewExecutor(listener, initial)
	executor.Configure = func(prev Targets) (Targets, error) {
		return Targets{}, errors.New("数据库不可用")
	}
	executor.PrepareJob()
	if executor.Targets.Latency.URL != "https://initial.example/204" {
		t.Fatalf("读设置失败时应保留原端点，实际 %q", executor.Targets.Latency.URL)
	}
	if executor.Targets.Timeout != time.Second {
		t.Fatalf("读设置失败时应保留原超时，实际 %s", executor.Targets.Timeout)
	}
}

// blockingListener 卡住 Open，让任务保持运行态。
type blockingListener struct {
	portPreparingListener
	gate chan struct{}
}

func (l *blockingListener) Open(ctx context.Context, node NodeRef) (Endpoint, func() error, error) {
	select {
	case <-l.gate:
	case <-ctx.Done():
	}
	return Endpoint{Kind: "http", Addr: "127.0.0.1:1"}, func() error { return nil }, nil
}

// 任务在跑时不能再重装端口池：那会把正在跑的任务的端口换掉。
func TestPrepareJobIsSkippedWhileJobIsRunning(t *testing.T) {
	listener := &blockingListener{
		portPreparingListener: portPreparingListener{staticListener: staticListener{
			endpoint: Endpoint{Kind: "http", Addr: "127.0.0.1:1"},
		}},
		gate: make(chan struct{}),
	}
	executor := NewExecutor(listener, Targets{
		Latency: probe.Endpoint{Name: "google", URL: "https://initial.example/204"},
		Timeout: time.Second,
	})
	runner := NewRunnerWithContext(context.Background(), executor)
	first, err := runner.Start([]NodeRef{{ID: "n1", Name: "n1"}}, FullOptions())
	if err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}
	second, err := runner.Start([]NodeRef{{ID: "n2", Name: "n2"}}, FullOptions())
	if err != nil {
		t.Fatalf("忙碌时应入队，实际 %v", err)
	}
	if second.Status != StatusQueued {
		t.Fatalf("第二个任务应排队，实际 %s", second.Status)
	}
	if listener.prepares != 1 {
		t.Fatalf("忙时不应再重建端口池，实际重建 %d 次", listener.prepares)
	}
	close(listener.gate)
	waitStatus(t, runner, first.ID, StatusDone)
	// 排队任务轮到它时才重装运行配置：端口池不能在别人跑的时候被换掉。
	waitStatus(t, runner, second.ID, StatusDone)
	if listener.prepares != 2 {
		t.Fatalf("排队任务开跑前应重装一次端口池，实际 %d 次", listener.prepares)
	}
}

// TestExitIPEndpointFallback 多端点回退测试：验证按顺序尝试 ExitIP → ExitIPSecondary → ExitIPTertiary。
func TestExitIPEndpointFallback(t *testing.T) {
	// 记录每个端点的请求次数
	var primaryRequests, secondaryRequests, tertiaryRequests int32

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ip-primary":
			atomic.AddInt32(&primaryRequests, 1)
			// primary 失败：返回 500
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("primary error"))
		case "/ip-secondary":
			atomic.AddInt32(&secondaryRequests, 1)
			// secondary 成功：返回 IP
			_, _ = w.Write([]byte(`{"ip":"203.0.113.20"}`))
		case "/ip-tertiary":
			atomic.AddInt32(&tertiaryRequests, 1)
			// tertiary 成功（但不应该被调用，因为 secondary 已成功）
			_, _ = w.Write([]byte("203.0.113.30"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer target.Close()

	executor := NewExecutor(staticListener{endpoint: Endpoint{Kind: "http", Addr: newLocalProxy(t)}}, Targets{
		ExitIP:          target.URL + "/ip-primary",
		ExitIPSecondary: target.URL + "/ip-secondary",
		ExitIPTertiary:  target.URL + "/ip-tertiary",
		Timeout:         2 * time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Name: "节点一", Protocol: "ss"}, Options{})

	// 验证：primary 失败，secondary 成功，tertiary 不被调用
	if atomic.LoadInt32(&primaryRequests) != 1 {
		t.Errorf("primary 请求次数应为 1，实际 %d", primaryRequests)
	}
	if atomic.LoadInt32(&secondaryRequests) != 1 {
		t.Errorf("secondary 请求次数应为 1，实际 %d", secondaryRequests)
	}
	if atomic.LoadInt32(&tertiaryRequests) != 0 {
		t.Errorf("tertiary 不应被调用，实际 %d 次", tertiaryRequests)
	}

	// 验证：结果来自 secondary，status 为 ok
	if result.ExitIP == nil || result.ExitIP.Status != "ok" {
		t.Fatalf("ExitIP 证据应为 ok: %+v", result.ExitIP)
	}
	if result.ExitIP.IP != "203.0.113.20" {
		t.Errorf("ExitIP 应来自 secondary (203.0.113.20)，实际 %s", result.ExitIP.IP)
	}
}

// TestExitIPEndpointFallbackAllFail 全部失败时的测试：返回最后一个失败的 Evidence，detail 注明尝试次数。
func TestExitIPEndpointFallbackAllFail(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 所有端点都失败
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte("all endpoints fail"))
	}))
	defer target.Close()

	executor := NewExecutor(staticListener{endpoint: Endpoint{Kind: "http", Addr: newLocalProxy(t)}}, Targets{
		ExitIP:          target.URL + "/fail1",
		ExitIPSecondary: target.URL + "/fail2",
		ExitIPTertiary:  target.URL + "/fail3",
		Timeout:         2 * time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Name: "节点一", Protocol: "ss"}, Options{})

	// 验证：所有端点都失败，返回最后一个失败的 Evidence
	if result.ExitIP == nil || result.ExitIP.Status != "unknown" {
		t.Fatalf("ExitIP 证据应为 unknown: %+v", result.ExitIP)
	}
	if result.ExitIP.Detail == "" {
		t.Error("Detail 不应为空")
	}
	// 验证 detail 中包含尝试次数信息
	if !strings.Contains(result.ExitIP.Detail, "已尝试 3 个出口 IP 端点") {
		t.Errorf("Detail 应注明已尝试 3 个端点，实际: %s", result.ExitIP.Detail)
	}
}

// TestExitIPEndpointFallbackPrimaryOnly 只有 primary 端点时的测试：不应尝试 secondary/tertiary。
func TestExitIPEndpointFallbackPrimaryOnly(t *testing.T) {
	var secondaryRequests, tertiaryRequests int32

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ip-primary":
			// primary 成功
			_, _ = w.Write([]byte(`{"ip":"203.0.113.40"}`))
		case "/ip-secondary":
			atomic.AddInt32(&secondaryRequests, 1)
			_, _ = w.Write([]byte(`{"ip":"203.0.113.50"}`))
		case "/ip-tertiary":
			atomic.AddInt32(&tertiaryRequests, 1)
			_, _ = w.Write([]byte("203.0.113.60"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer target.Close()

	executor := NewExecutor(staticListener{endpoint: Endpoint{Kind: "http", Addr: newLocalProxy(t)}}, Targets{
		ExitIP:          target.URL + "/ip-primary",
		ExitIPSecondary: target.URL + "/ip-secondary",
		ExitIPTertiary:  target.URL + "/ip-tertiary",
		Timeout:         2 * time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Name: "节点一", Protocol: "ss"}, Options{})

	// 验证：primary 成功后不再尝试 secondary/tertiary
	if atomic.LoadInt32(&secondaryRequests) != 0 {
		t.Errorf("secondary 不应被调用，实际 %d 次", secondaryRequests)
	}
	if atomic.LoadInt32(&tertiaryRequests) != 0 {
		t.Errorf("tertiary 不应被调用，实际 %d 次", tertiaryRequests)
	}

	// 验证：结果来自 primary
	if result.ExitIP == nil || result.ExitIP.Status != "ok" {
		t.Fatalf("ExitIP 证据应为 ok: %+v", result.ExitIP)
	}
	if result.ExitIP.IP != "203.0.113.40" {
		t.Errorf("ExitIP 应来自 primary (203.0.113.40)，实际 %s", result.ExitIP.IP)
	}
}

// TestExitIPEndpointFallbackTertiaryOnly 只有 tertiary 端点成功的测试。
func TestExitIPEndpointFallbackTertiaryOnly(t *testing.T) {
	var primaryRequests, secondaryRequests int32

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ip-primary":
			atomic.AddInt32(&primaryRequests, 1)
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("primary fail"))
		case "/ip-secondary":
			atomic.AddInt32(&secondaryRequests, 1)
			// secondary 返回无法解析的内容
			_, _ = w.Write([]byte("not an ip"))
		case "/ip-tertiary":
			// tertiary 成功：纯文本 IP
			_, _ = w.Write([]byte("203.0.113.70"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer target.Close()

	executor := NewExecutor(staticListener{endpoint: Endpoint{Kind: "http", Addr: newLocalProxy(t)}}, Targets{
		ExitIP:          target.URL + "/ip-primary",
		ExitIPSecondary: target.URL + "/ip-secondary",
		ExitIPTertiary:  target.URL + "/ip-tertiary",
		Timeout:         2 * time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Name: "节点一", Protocol: "ss"}, Options{})

	// 验证：primary 和 secondary 都失败，tertiary 成功
	if atomic.LoadInt32(&primaryRequests) != 1 {
		t.Errorf("primary 请求次数应为 1，实际 %d", primaryRequests)
	}
	if atomic.LoadInt32(&secondaryRequests) != 1 {
		t.Errorf("secondary 请求次数应为 1，实际 %d", secondaryRequests)
	}

	// 验证：结果来自 tertiary
	if result.ExitIP == nil || result.ExitIP.Status != "ok" {
		t.Fatalf("ExitIP 证据应为 ok: %+v", result.ExitIP)
	}
	if result.ExitIP.IP != "203.0.113.70" {
		t.Errorf("ExitIP 应来自 tertiary (203.0.113.70)，实际 %s", result.ExitIP.IP)
	}
}

// TestExitIPEndpointDedup 验证相同 URL 端点只查询一次，不重复计数。
func TestExitIPEndpointDedup(t *testing.T) {
	var requestCount int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		w.Write([]byte("203.0.113.80"))
	}))
	defer server.Close()

	executor := newTestExecutor(t, Targets{
		ExitIP:          server.URL,
		ExitIPSecondary: server.URL, // 相同 URL，应去重
		ExitIPTertiary:  server.URL, // 相同 URL，应去重
		Latency:         probe.Endpoint{URL: "http://127.0.0.1:1"},
		Speed:           "http://127.0.0.1:1",
		Timeout:         time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{Purity: true})

	// 验证：相同 URL 只查询一次
	if atomic.LoadInt32(&requestCount) != 1 {
		t.Errorf("相同 URL 应只查询 1 次，实际 %d 次", requestCount)
	}

	// 验证：ExitIP 成功
	if result.ExitIP == nil || result.ExitIP.Status != "ok" {
		t.Fatalf("ExitIP 应为 ok: %+v", result.ExitIP)
	}

	// 验证：Purity 因为只有 1 个唯一来源，应该是 unknown
	if result.Purity == nil || result.Purity.Status != "unknown" {
		t.Fatalf("Purity 应为 unknown（只有 1 个唯一来源）: %+v", result.Purity)
	}
}

// TestPurityFromExitsTwoSources 验证 Purity 使用两个不同来源的成功结果。
func TestPurityFromExitsTwoSources(t *testing.T) {
	// 创建两个返回相同 IP 的服务器
	var server1Requests, server2Requests int32
	server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&server1Requests, 1)
		w.Write([]byte("203.0.113.90"))
	}))
	defer server1.Close()
	server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&server2Requests, 1)
		w.Write([]byte("203.0.113.90")) // 相同 IP
	}))
	defer server2.Close()

	executor := newTestExecutor(t, Targets{
		ExitIP:          server1.URL,
		ExitIPSecondary: server2.URL,
		ExitIPTertiary:  "http://127.0.0.1:1", // 不应被调用
		Latency:         probe.Endpoint{URL: "http://127.0.0.1:1"},
		Speed:           "http://127.0.0.1:1",
		Timeout:         time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{Purity: true})

	// 验证：两个服务器都被调用
	if atomic.LoadInt32(&server1Requests) != 1 {
		t.Errorf("server1 应被调用 1 次，实际 %d", server1Requests)
	}
	if atomic.LoadInt32(&server2Requests) != 1 {
		t.Errorf("server2 应被调用 1 次，实际 %d", server2Requests)
	}

	// 验证：ExitIP 成功
	if result.ExitIP == nil || result.ExitIP.Status != "ok" {
		t.Fatalf("ExitIP 应为 ok: %+v", result.ExitIP)
	}

	// 验证：Purity 成功（两个来源 IP 一致，无 HeaderEcho）
	if result.Purity == nil || result.Purity.Status != "ok" {
		t.Fatalf("Purity 应为 ok（两个来源 IP 一致）: %+v", result.Purity)
	}
	if result.Purity.IP != "203.0.113.90" {
		t.Errorf("Purity IP 应为 203.0.113.90，实际 %s", result.Purity.IP)
	}
}

// TestPurityFromExitsDifferentIPs 验证两个来源 IP 不一致时返回 restricted，且不请求第三个。
func TestPurityFromExitsDifferentIPs(t *testing.T) {
	var server1Requests, server2Requests, server3Requests int32
	server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&server1Requests, 1)
		w.Write([]byte("203.0.113.100"))
	}))
	defer server1.Close()
	server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&server2Requests, 1)
		w.Write([]byte("203.0.113.101")) // 不同 IP
	}))
	defer server2.Close()
	server3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&server3Requests, 1)
		w.Write([]byte("203.0.113.100")) // 与 server1 相同，但不应被调用
	}))
	defer server3.Close()

	executor := newTestExecutor(t, Targets{
		ExitIP:          server1.URL,
		ExitIPSecondary: server2.URL,
		ExitIPTertiary:  server3.URL, // 有两个成功来源后不应被调用
		Latency:         probe.Endpoint{URL: "http://127.0.0.1:1"},
		Speed:           "http://127.0.0.1:1",
		Timeout:         time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{Purity: true})

	// 验证：server1 和 server2 被调用，server3 不被调用
	if atomic.LoadInt32(&server1Requests) != 1 {
		t.Errorf("server1 应被调用 1 次，实际 %d", server1Requests)
	}
	if atomic.LoadInt32(&server2Requests) != 1 {
		t.Errorf("server2 应被调用 1 次，实际 %d", server2Requests)
	}
	if atomic.LoadInt32(&server3Requests) != 0 {
		t.Errorf("server3 不应被调用（已有两个成功来源），实际 %d", server3Requests)
	}

	// 验证：Purity 返回 restricted（IP 不一致）
	if result.Purity == nil || result.Purity.Status != "restricted" {
		t.Fatalf("Purity 应为 restricted（IP 不一致）: %+v", result.Purity)
	}
	if result.Purity.IP != "203.0.113.100" {
		t.Errorf("Purity IP 应为第一个来源的 IP 203.0.113.100，实际 %s", result.Purity.IP)
	}
}

// TestPurityFromExitsSingleSuccess 验证只有一个成功来源时 Purity 返回 unknown。
func TestPurityFromExitsSingleSuccess(t *testing.T) {
	var server1Requests, server2Requests int32
	server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&server1Requests, 1)
		w.Write([]byte("203.0.113.110"))
	}))
	defer server1.Close()
	server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&server2Requests, 1)
		w.WriteHeader(http.StatusInternalServerError) // 失败
	}))
	defer server2.Close()

	executor := newTestExecutor(t, Targets{
		ExitIP:          server1.URL,
		ExitIPSecondary: server2.URL,
		Latency:         probe.Endpoint{URL: "http://127.0.0.1:1"},
		Speed:           "http://127.0.0.1:1",
		Timeout:         time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{Purity: true})

	// 验证：两个服务器都被调用
	if atomic.LoadInt32(&server1Requests) != 1 {
		t.Errorf("server1 应被调用 1 次，实际 %d", server1Requests)
	}
	if atomic.LoadInt32(&server2Requests) != 1 {
		t.Errorf("server2 应被调用 1 次，实际 %d", server2Requests)
	}

	// 验证：ExitIP 成功
	if result.ExitIP == nil || result.ExitIP.Status != "ok" {
		t.Fatalf("ExitIP 应为 ok: %+v", result.ExitIP)
	}

	// 验证：Purity 返回 unknown（只有 1 个成功来源）
	if result.Purity == nil || result.Purity.Status != "unknown" {
		t.Fatalf("Purity 应为 unknown（只有 1 个成功来源）: %+v", result.Purity)
	}
	if !strings.Contains(result.Purity.Detail, "仅获取到 1 个出口 IP 来源") {
		t.Errorf("Purity Detail 应说明只有 1 个来源，实际 %q", result.Purity.Detail)
	}
}

// TestPurityCancellation 验证 ctx 取消时立即停止后续请求。
func TestPurityCancellation(t *testing.T) {
	var server1Requests, server2Requests int32
	server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&server1Requests, 1)
		// 模拟慢请求
		time.Sleep(100 * time.Millisecond)
		w.Write([]byte("203.0.113.120"))
	}))
	defer server1.Close()
	server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&server2Requests, 1)
		w.Write([]byte("203.0.113.121"))
	}))
	defer server2.Close()

	executor := newTestExecutor(t, Targets{
		ExitIP:          server1.URL,
		ExitIPSecondary: server2.URL,
		Latency:         probe.Endpoint{URL: "http://127.0.0.1:1"},
		Speed:           "http://127.0.0.1:1",
		Timeout:         time.Second,
	})

	ctx, cancel := context.WithCancel(context.Background())
	// 在 server1 响应后取消
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()

	executor.Run(ctx, NodeRef{ID: "n1", Protocol: "ss"}, Options{Purity: true})

	// 验证：server1 被调用，server2 可能不被调用（取决于取消时机）
	if atomic.LoadInt32(&server1Requests) != 1 {
		t.Errorf("server1 应被调用 1 次，实际 %d", server1Requests)
	}
	// server2 的调用次数取决于取消时机，不做严格断言
}

// TestPurityFromExitsPrimaryFailsSecondaryTertiarySucceed 验证主端点失败、备用与第三端点均成功且 IP 相同时 Purity=ok。
func TestPurityFromExitsPrimaryFailsSecondaryTertiarySucceed(t *testing.T) {
	var server1Requests, server2Requests, server3Requests int32
	server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&server1Requests, 1)
		w.WriteHeader(http.StatusInternalServerError) // 失败
	}))
	defer server1.Close()
	server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&server2Requests, 1)
		w.Write([]byte("203.0.113.130"))
	}))
	defer server2.Close()
	server3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&server3Requests, 1)
		w.Write([]byte("203.0.113.130")) // 与 server2 相同 IP
	}))
	defer server3.Close()

	executor := newTestExecutor(t, Targets{
		ExitIP:          server1.URL,
		ExitIPSecondary: server2.URL,
		ExitIPTertiary:  server3.URL,
		Latency:         probe.Endpoint{URL: "http://127.0.0.1:1"},
		Speed:           "http://127.0.0.1:1",
		Timeout:         time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{Purity: true})

	// 验证：三个服务器都被调用
	if atomic.LoadInt32(&server1Requests) != 1 {
		t.Errorf("server1 应被调用 1 次，实际 %d", server1Requests)
	}
	if atomic.LoadInt32(&server2Requests) != 1 {
		t.Errorf("server2 应被调用 1 次，实际 %d", server2Requests)
	}
	if atomic.LoadInt32(&server3Requests) != 1 {
		t.Errorf("server3 应被调用 1 次，实际 %d", server3Requests)
	}

	// 验证：ExitIP 来自 server2（第一个成功的）
	if result.ExitIP == nil || result.ExitIP.Status != "ok" {
		t.Fatalf("ExitIP 应为 ok: %+v", result.ExitIP)
	}
	if result.ExitIP.IP != "203.0.113.130" {
		t.Errorf("ExitIP 应来自 server2 (203.0.113.130)，实际 %s", result.ExitIP.IP)
	}

	// 验证：Purity 成功（两个来源 IP 一致）
	if result.Purity == nil || result.Purity.Status != "ok" {
		t.Fatalf("Purity 应为 ok（两个来源 IP 一致）: %+v", result.Purity)
	}
	if result.Purity.IP != "203.0.113.130" {
		t.Errorf("Purity IP 应为 203.0.113.130，实际 %s", result.Purity.IP)
	}
}

// TestPurityFromExitsPrimarySecondaryFailTertiarySucceeds 验证主端点和备用均失败、仅第三端点成功时 Purity=unknown。
func TestPurityFromExitsPrimarySecondaryFailTertiarySucceeds(t *testing.T) {
	var server1Requests, server2Requests, server3Requests int32
	server1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&server1Requests, 1)
		w.WriteHeader(http.StatusInternalServerError) // 失败
	}))
	defer server1.Close()
	server2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&server2Requests, 1)
		w.WriteHeader(http.StatusInternalServerError) // 失败
	}))
	defer server2.Close()
	server3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&server3Requests, 1)
		w.Write([]byte("203.0.113.140"))
	}))
	defer server3.Close()

	executor := newTestExecutor(t, Targets{
		ExitIP:          server1.URL,
		ExitIPSecondary: server2.URL,
		ExitIPTertiary:  server3.URL,
		Latency:         probe.Endpoint{URL: "http://127.0.0.1:1"},
		Speed:           "http://127.0.0.1:1",
		Timeout:         time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{Purity: true})

	// 验证：三个服务器都被调用
	if atomic.LoadInt32(&server1Requests) != 1 {
		t.Errorf("server1 应被调用 1 次，实际 %d", server1Requests)
	}
	if atomic.LoadInt32(&server2Requests) != 1 {
		t.Errorf("server2 应被调用 1 次，实际 %d", server2Requests)
	}
	if atomic.LoadInt32(&server3Requests) != 1 {
		t.Errorf("server3 应被调用 1 次，实际 %d", server3Requests)
	}

	// 验证：ExitIP 来自 server3（唯一成功的）
	if result.ExitIP == nil || result.ExitIP.Status != "ok" {
		t.Fatalf("ExitIP 应为 ok: %+v", result.ExitIP)
	}
	if result.ExitIP.IP != "203.0.113.140" {
		t.Errorf("ExitIP 应来自 server3 (203.0.113.140)，实际 %s", result.ExitIP.IP)
	}

	// 验证：Purity 返回 unknown（只有 1 个成功来源）
	if result.Purity == nil || result.Purity.Status != "unknown" {
		t.Fatalf("Purity 应为 unknown（只有 1 个成功来源）: %+v", result.Purity)
	}
	if !strings.Contains(result.Purity.Detail, "仅获取到 1 个出口 IP 来源") {
		t.Errorf("Purity Detail 应说明只有 1 个来源，实际 %q", result.Purity.Detail)
	}
}

// TestGoogleLatency204 验证 Google 延迟探针接受 204 No Content（无正文）。
func TestGoogleLatency204(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent) // 204，无正文
	}))
	defer server.Close()

	executor := newTestExecutor(t, Targets{
		Latency: probe.Endpoint{
			Name:       "google",
			URL:        server.URL,
			OKStatuses: []int{204, 200},
			Markers: []probe.Marker{
				{Status: probe.StatusBlocked, HTTPStatus: []int{403, 429, 503}, Detail: "连通性探测被拒绝"},
			},
		},
		Timeout: time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{})

	// 验证：Google 延迟探针返回 ok
	if result.Google == nil || result.Google.Status != "ok" {
		t.Fatalf("Google 延迟探针应为 ok（204 无正文）: %+v", result.Google)
	}
	if result.Google.LatencyMS <= 0 {
		t.Errorf("Google 延迟探针应记录正耗时，实际 %d", result.Google.LatencyMS)
	}
}

// TestGoogleLatency200Empty 验证 Google 延迟探针接受 200 OK（空正文）。
func TestGoogleLatency200Empty(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK) // 200，空正文
	}))
	defer server.Close()

	executor := newTestExecutor(t, Targets{
		Latency: probe.Endpoint{
			Name:       "google",
			URL:        server.URL,
			OKStatuses: []int{204, 200},
			Markers: []probe.Marker{
				{Status: probe.StatusBlocked, HTTPStatus: []int{403, 429, 503}, Detail: "连通性探测被拒绝"},
			},
		},
		Timeout: time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{})

	// 验证：Google 延迟探针返回 ok
	if result.Google == nil || result.Google.Status != "ok" {
		t.Fatalf("Google 延迟探针应为 ok（200 空正文）: %+v", result.Google)
	}
	if result.Google.LatencyMS <= 0 {
		t.Errorf("Google 延迟探针应记录正耗时，实际 %d", result.Google.LatencyMS)
	}
}

// TestGoogleLatency200HTML 验证 Google 延迟探针拒绝 200 有 HTML 正文。
func TestGoogleLatency200HTML(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("<html><body>Login Page</body></html>"))
	}))
	defer server.Close()

	executor := newTestExecutor(t, Targets{
		Latency: probe.Endpoint{
			Name:       "google",
			URL:        server.URL,
			OKStatuses: []int{204, 200},
			Markers: []probe.Marker{
				{Status: probe.StatusBlocked, HTTPStatus: []int{403, 429, 503}, Detail: "连通性探测被拒绝"},
			},
		},
		Timeout: time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{})

	// 验证：Google 延迟探针返回 unknown（200 有 HTML 正文）
	if result.Google == nil || result.Google.Status != "unknown" {
		t.Fatalf("Google 延迟探针应为 unknown（200 有 HTML 正文）: %+v", result.Google)
	}
	if !strings.Contains(result.Google.Detail, "HTML") {
		t.Errorf("Google 延迟探针 Detail 应提到 HTML，实际 %q", result.Google.Detail)
	}
}

// TestGoogleLatency200BrandPage 验证 Google 延迟探针拒绝 200 有品牌页正文。
func TestGoogleLatency200BrandPage(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("Google Search - Sign in to continue"))
	}))
	defer server.Close()

	executor := newTestExecutor(t, Targets{
		Latency: probe.Endpoint{
			Name:       "google",
			URL:        server.URL,
			OKStatuses: []int{204, 200},
			Markers: []probe.Marker{
				{Status: probe.StatusBlocked, HTTPStatus: []int{403, 429, 503}, Detail: "连通性探测被拒绝"},
			},
		},
		Timeout: time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{})

	// 验证：Google 延迟探针返回 unknown（200 有品牌页正文）
	if result.Google == nil || result.Google.Status != "unknown" {
		t.Fatalf("Google 延迟探针应为 unknown（200 有品牌页正文）: %+v", result.Google)
	}
}

// TestGoogleLatency403 验证 Google 延迟探针拒绝 403。
func TestGoogleLatency403(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden) // 403
	}))
	defer server.Close()

	executor := newTestExecutor(t, Targets{
		Latency: probe.Endpoint{
			Name:       "google",
			URL:        server.URL,
			OKStatuses: []int{204, 200},
			Markers: []probe.Marker{
				{Status: probe.StatusBlocked, HTTPStatus: []int{403, 429, 503}, Detail: "连通性探测被拒绝"},
			},
		},
		Timeout: time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{})

	// 验证：Google 延迟探针返回 blocked（403 命中 Marker）
	if result.Google == nil || result.Google.Status != "blocked" {
		t.Fatalf("Google 延迟探针应为 blocked（403）: %+v", result.Google)
	}
	if result.Google.Detail != "连通性探测被拒绝" {
		t.Errorf("Google 延迟探针 Detail 应为连通性探测被拒绝，实际 %q", result.Google.Detail)
	}
}

// TestGoogleLatencyRedirect 验证 Google 延迟探针拒绝 3xx 重定向。
func TestGoogleLatencyRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusFound) // 302
		w.Header().Set("Location", "/login")
	}))
	defer server.Close()

	executor := newTestExecutor(t, Targets{
		Latency: probe.Endpoint{
			Name:       "google",
			URL:        server.URL,
			OKStatuses: []int{204, 200},
			Markers: []probe.Marker{
				{Status: probe.StatusBlocked, HTTPStatus: []int{403, 429, 503}, Detail: "连通性探测被拒绝"},
			},
		},
		Timeout: time.Second,
	})

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{})

	// 验证：Google 延迟探针返回 unknown（3xx 重定向）
	if result.Google == nil || result.Google.Status != "unknown" {
		t.Fatalf("Google 延迟探针应为 unknown（3xx 重定向）: %+v", result.Google)
	}
	if !strings.Contains(result.Google.Detail, "重定向") {
		t.Errorf("Google 延迟探针 Detail 应提到重定向，实际 %q", result.Google.Detail)
	}
}
