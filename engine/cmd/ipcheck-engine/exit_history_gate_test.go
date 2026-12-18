package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/probe"
	"ipcheck/engine/internal/store"
)

// fixedListener 让每个节点都复用同一个本地 fake 代理端点（不碰真实网络）。
type fixedListener struct {
	endpoint check.Endpoint
}

func (l fixedListener) Open(context.Context, check.NodeRef) (check.Endpoint, func() error, error) {
	return l.endpoint, func() error { return nil }, nil
}

// fakeProxy 是一个最小的本地 CONNECT 代理：隧道内按路径返回夹具响应，
// 并按调用次数让第 2 次 /ai 阻塞（用于真实 ListenerExecutor 的部分取消）。
type fakeProxy struct {
	mu          sync.Mutex
	exitCalls   int
	aiCalls     int
	blocked     chan struct{}
	blockedOnce sync.Once
	release     chan struct{}
}

func newFakeProxy() *fakeProxy {
	return &fakeProxy{blocked: make(chan struct{}), release: make(chan struct{})}
}

func (p *fakeProxy) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		http.Error(w, "CONNECT only", http.StatusMethodNotAllowed)
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	conn, _, err := hijacker.Hijack()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	reader := bufio.NewReader(conn)
	for {
		request, err := http.ReadRequest(reader)
		if err != nil {
			return
		}
		p.handle(conn, request)
	}
}

func (p *fakeProxy) handle(conn net.Conn, request *http.Request) {
	switch request.URL.Path {
	case "/ip":
		p.mu.Lock()
		p.exitCalls++
		ip := "198.51.100.11"
		if p.exitCalls > 1 {
			ip = "198.51.100.22"
		}
		p.mu.Unlock()
		writeHTTP(conn, http.StatusOK, "application/json", `{"ip":"`+ip+`"}`)
	case "/ai":
		p.mu.Lock()
		p.aiCalls++
		hits := p.aiCalls
		p.mu.Unlock()
		if hits == 3 {
			// 第三次 AI 请求（取消组第二个节点）挂住：等测试取消后再放行。
			// 前两次分别来自完成对照组与取消组第一个节点。
			p.blockedOnce.Do(func() { close(p.blocked) })
			<-p.release
		}
		writeHTTP(conn, http.StatusOK, "text/plain; charset=utf-8", "ok")
	case "/204":
		writeHTTP(conn, http.StatusNoContent, "", "")
	default:
		writeHTTP(conn, http.StatusNotFound, "text/plain", "not found")
	}
}

func writeHTTP(conn net.Conn, status int, contentType, body string) {
	reason := http.StatusText(status)
	if reason == "" {
		reason = "OK"
	}
	header := fmt.Sprintf("HTTP/1.1 %d %s\r\nContent-Length: %d\r\nConnection: keep-alive\r\n",
		status, reason, len(body))
	if contentType != "" {
		header += "Content-Type: " + contentType + "\r\n"
	}
	_, _ = io.WriteString(conn, header+"\r\n"+body)
}

// localExecutor 装配一个真实的 ListenerExecutor，目标全部指向本地 fake 代理。
func localExecutor(proxyURL string, proxyAddr string) *check.ListenerExecutor {
	targets := check.Targets{
		ExitIP: proxyURL + "/ip",
		AI: map[string]probe.Endpoint{
			"chatgpt": {Name: "chatgpt", URL: proxyURL + "/ai", OKStatuses: []int{http.StatusOK}},
		},
		Latency:     probe.Endpoint{Name: "google", URL: proxyURL + "/204", OKStatuses: []int{http.StatusNoContent}},
		Timeout:     5 * time.Second,
		DialTimeout: 5 * time.Second,
	}
	return check.NewExecutor(fixedListener{endpoint: check.Endpoint{Kind: "http", Addr: proxyAddr}}, targets)
}

func waitRun(t *testing.T, runner *check.Runner, id string, want check.Status) check.Job {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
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
	t.Fatalf("等待任务 %s 到 %s 超时（当前 %s）", id, want, job.Status)
	return check.Job{}
}

func readStoredJob(t *testing.T, st *store.Store, id string) check.Job {
	t.Helper()
	record, err := st.GetCheckRun(context.Background(), id)
	if err != nil {
		t.Fatalf("读取落库任务失败: %v", err)
	}
	var job check.Job
	if err := json.Unmarshal(record.Payload, &job); err != nil {
		t.Fatalf("落库任务不是合法 JSON: %v", err)
	}
	return job
}

// 真实执行器 + 本地 CONNECT 代理 + SQLite 的端到端对照：
//   - 正常 done 才推进基线，并驱动 A→B 漂移与「与上次检查一致」；
//   - 取消任务保留逐节点结果（部分节点已有真实出口、AI 未知），但不推进基线；
//   - 闭库重开后基线仍是上一次 done 的出口。
//
// 完成口径归属监督方 a3 解释（整任务 done），不是 Word 逐字定义。
func TestExitHistoryAdvancesOnlyOnDoneRunEndToEnd(t *testing.T) {
	ctx := context.Background()
	proxyState := newFakeProxy()
	server := httptest.NewServer(http.HandlerFunc(proxyState.serve))
	defer func() {
		close(proxyState.release)
		server.Close()
	}()
	proxyAddr := server.Listener.Addr().String()

	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开存储失败: %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	runner := check.NewRunner(localExecutor(server.URL, proxyAddr))
	attachRunPersistence(runner, st, logger)
	runner.SetExitHistory(exitHistoryStore{st: st})

	// 1) 正常完成的任务推进基线：第一次在线观察 198.51.100.11。
	first, err := runner.Start([]check.NodeRef{{ID: "n1", Name: "节点一", Protocol: "ss"}}, check.Options{})
	if err != nil {
		t.Fatalf("启动完成对照组失败: %v", err)
	}
	firstDone := waitRun(t, runner, first.ID, check.StatusDone)
	if firstDone.Results[0].ExitIP == nil || firstDone.Results[0].ExitIP.IP != "198.51.100.11" {
		t.Fatalf("对照组应拿到出口 A，实际 %+v", firstDone.Results[0].ExitIP)
	}
	baseline, err := st.LastNodeExit(ctx, "n1")
	if err != nil || baseline.ExitIP != "198.51.100.11" {
		t.Fatalf("done 任务应推进基线到 A，实际 %+v/%v", baseline, err)
	}

	// 2) 两节点任务：第一个节点完整完成，第二个节点拿到出口后卡在 AI 上；
	//    此时取消。结果保留，但基线必须仍是 A。
	second, err := runner.Start([]check.NodeRef{
		{ID: "n1", Name: "节点一", Protocol: "ss"},
		{ID: "n2", Name: "节点二", Protocol: "ss"},
	}, check.Options{AI: true})
	if err != nil {
		t.Fatalf("启动取消组失败: %v", err)
	}
	select {
	case <-proxyState.blocked:
	case <-time.After(5 * time.Second):
		t.Fatalf("等待第二个节点阻塞在 AI 请求超时")
	}
	if err := runner.Cancel(second.ID); err != nil {
		t.Fatalf("取消失败: %v", err)
	}
	canceled := waitRun(t, runner, second.ID, check.StatusCanceled)
	if len(canceled.Results) != 2 {
		t.Fatalf("取消任务应保留两个节点结果快照，实际 %d", len(canceled.Results))
	}
	for index, result := range canceled.Results {
		if result.ExitIP == nil || result.ExitIP.IP != "198.51.100.22" {
			t.Fatalf("第 %d 个结果应保留真实出口 B，实际 %+v", index+1, result.ExitIP)
		}
	}
	// 第二个节点在 AI 被叫停：服务状态必须是 unknown，不能被写成可用。
	if ai := canceled.Results[1].AI["chatgpt"]; ai == nil || ai.Status != string(probe.StatusUnknown) {
		t.Fatalf("被叫停的 AI 维度应保留 unknown，实际 %+v", canceled.Results[1].AI)
	}
	if last, err := st.LastNodeExit(ctx, "n1"); err != nil || last.ExitIP != "198.51.100.11" {
		t.Fatalf("取消任务不得推进基线（应仍是 A），实际 %+v/%v", last, err)
	}

	// 3) 闭库重开：取消任务的结果快照与「未推进」的基线都要能读回。
	if err := st.Close(); err != nil {
		t.Fatalf("关闭存储失败: %v", err)
	}
	reopened, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开存储失败: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if last, err := reopened.LastNodeExit(ctx, "n1"); err != nil || last.ExitIP != "198.51.100.11" {
		t.Fatalf("重开后基线应仍是 A，实际 %+v/%v", last, err)
	}
	stored := readStoredJob(t, reopened, second.ID)
	if stored.Status != check.StatusCanceled || len(stored.Results) != 2 {
		t.Fatalf("重开后应读回取消任务与两条结果，实际 %s/%d", stored.Status, len(stored.Results))
	}

	// 4) 重新接上重开后的库：下一次 done 任务推进到 B，并产生 A→B 漂移说明；
	//    再跑一次相同出口 B，显示「与上次检查一致」。
	attachRunPersistence(runner, reopened, logger)
	runner.SetExitHistory(exitHistoryStore{st: reopened})
	third, err := runner.Start([]check.NodeRef{{ID: "n1", Name: "节点一", Protocol: "ss"}}, check.Options{})
	if err != nil {
		t.Fatalf("启动 A→B 对照失败: %v", err)
	}
	thirdDone := waitRun(t, runner, third.ID, check.StatusDone)
	drift := thirdDone.Results[0].Drift
	if drift == nil || !drift.Changed || drift.PreviousExitIP != "198.51.100.11" {
		t.Fatalf("A→B 应标记漂移并给出上次 A，实际 %+v", drift)
	}
	if drift.Message != check.DriftMessageChanged {
		t.Fatalf("漂移说明应为固定文案，实际 %q", drift.Message)
	}
	if last, err := reopened.LastNodeExit(ctx, "n1"); err != nil || last.ExitIP != "198.51.100.22" {
		t.Fatalf("done 任务应把基线推进到 B，实际 %+v/%v", last, err)
	}

	fourth, err := runner.Start([]check.NodeRef{{ID: "n1", Name: "节点一", Protocol: "ss"}}, check.Options{})
	if err != nil {
		t.Fatalf("启动一致性对照失败: %v", err)
	}
	fourthDone := waitRun(t, runner, fourth.ID, check.StatusDone)
	if fourthDone.Results[0].Drift == nil || fourthDone.Results[0].Drift.Changed ||
		fourthDone.Results[0].Drift.Message != check.DriftMessageSame {
		t.Fatalf("相同出口应显示「与上次检查一致」，实际 %+v", fourthDone.Results[0].Drift)
	}

}
