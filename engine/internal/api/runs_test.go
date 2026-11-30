package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
)

type gatedExecutor struct {
	once    sync.Once
	started chan struct{}
	release chan struct{}
}

func (e *gatedExecutor) Run(ctx context.Context, node check.NodeRef, _ check.Options) check.NodeResult {
	e.once.Do(func() { close(e.started) })
	select {
	case <-e.release:
	case <-ctx.Done():
		return check.NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "unknown", Error: "已取消"}
	}
	return check.NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
}

func newRunsServer(t *testing.T) (*Server, *gatedExecutor) {
	t.Helper()
	executor := &gatedExecutor{started: make(chan struct{}), release: make(chan struct{})}
	runner := check.NewRunner(executor)
	server := newTestServer(t, func(options *Options) {
		options.Runs = runner
		options.NodeRefs = func(context.Context, []string) ([]check.NodeRef, error) {
			return []check.NodeRef{{ID: "n1", Name: "节点一", Protocol: "ss"}}, nil
		}
	})
	return server, executor
}

func postJSON(server *Server, path, body, token string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Host = "127.0.0.1:8787"
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, request)
	return recorder
}

func TestRunsUnavailableWithoutRunner(t *testing.T) {
	server := newTestServer(t, nil)
	recorder := doRequest(server, http.MethodGet, "/api/v1/runs", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("未接线时应 503，实际 %d", recorder.Code)
	}
	if envelope := decodeError(t, recorder); envelope.Error.Code != "CHECKS_UNAVAILABLE" {
		t.Fatalf("错误码应为 CHECKS_UNAVAILABLE，实际 %s", envelope.Error.Code)
	}
}

func TestCreateRunRequestIDReturnsExistingJob(t *testing.T) {
	server, executor := newRunsServer(t)
	body := `{"clientRequestId":"guide-first-run-1","nodeIds":["n1"]}`

	first := postJSON(server, "/api/v1/runs", body, testToken)
	if first.Code != http.StatusAccepted {
		t.Fatalf("首次创建任务应 202，实际 %d（%s）", first.Code, first.Body.String())
	}
	var firstJob check.Job
	if err := json.Unmarshal(first.Body.Bytes(), &firstJob); err != nil {
		t.Fatalf("首次响应不是任务 JSON: %v", err)
	}
	<-executor.started

	retry := postJSON(server, "/api/v1/runs", body, testToken)
	if retry.Code != http.StatusAccepted {
		t.Fatalf("相同 request id 重试应返回原任务，实际 %d（%s）", retry.Code, retry.Body.String())
	}
	var retryJob check.Job
	if err := json.Unmarshal(retry.Body.Bytes(), &retryJob); err != nil {
		t.Fatalf("重试响应不是任务 JSON: %v", err)
	}
	if retryJob.ID != firstJob.ID {
		t.Fatalf("相同 request id 应复用任务 %s，实际创建了 %s", firstJob.ID, retryJob.ID)
	}
	if jobs := server.runs.List(); len(jobs) != 1 {
		t.Fatalf("重试不能创建第二个任务，实际共有 %d 个", len(jobs))
	}

	close(executor.release)
}

func TestCreateRunSingleFlightAndStream(t *testing.T) {
	server, executor := newRunsServer(t)

	first := postJSON(server, "/api/v1/runs", `{"nodeIds":["n1"]}`, testToken)
	if first.Code != http.StatusAccepted {
		t.Fatalf("创建任务应 202，实际 %d（%s）", first.Code, first.Body.String())
	}
	var job check.Job
	if err := json.Unmarshal(first.Body.Bytes(), &job); err != nil {
		t.Fatalf("响应不是任务 JSON: %v", err)
	}
	if job.ID == "" || job.Status != check.StatusRunning {
		t.Fatalf("任务初始状态不对: %+v", job)
	}
	// 默认值必须逐字对齐 Word 表14：增量、默认三项检查（测速不勾）、10 MB。
	if job.RunMode != check.RunModeIncremental {
		t.Fatalf("默认运行模式应为增量，实际 %s", job.RunMode)
	}
	if job.Scope.Kind != check.ScopeManual {
		t.Fatalf("只给 nodeIds 时范围应为手动选择，实际 %s", job.Scope.Kind)
	}
	if len(job.CheckItems) != 3 || job.CheckItems[0] != check.ItemAI ||
		job.CheckItems[1] != check.ItemStreaming || job.CheckItems[2] != check.ItemPurity {
		t.Fatalf("默认检查项应为 AI/流媒体/纯净度，实际 %v", job.CheckItems)
	}
	if job.SpeedVolumeMB != check.SpeedVolumeDefaultMB {
		t.Fatalf("默认测速体积应为 10 MB，实际 %d", job.SpeedVolumeMB)
	}
	<-executor.started

	// 已有任务在跑：第二次触发入队并给出排队位置（Word 表14），不再 409。
	second := postJSON(server, "/api/v1/runs", `{"nodeIds":["n1"]}`, testToken)
	if second.Code != http.StatusAccepted {
		t.Fatalf("忙碌时应入队（202），实际 %d（%s）", second.Code, second.Body.String())
	}
	var queued check.Job
	if err := json.Unmarshal(second.Body.Bytes(), &queued); err != nil {
		t.Fatalf("响应不是任务 JSON: %v", err)
	}
	if queued.Status != check.StatusQueued || queued.QueuePosition != 1 {
		t.Fatalf("第二个任务应排队且位置为 1，实际 %s/%d", queued.Status, queued.QueuePosition)
	}
	// 排队中的任务可以直接取消：出队落终态，不能偷偷开跑。
	cancelQueued := postJSON(server, "/api/v1/runs/"+queued.ID+"/cancel", `{}`, testToken)
	if cancelQueued.Code != http.StatusAccepted {
		t.Fatalf("取消排队任务应 202，实际 %d（%s）", cancelQueued.Code, cancelQueued.Body.String())
	}
	var queuedFinal check.Job
	if err := json.Unmarshal(cancelQueued.Body.Bytes(), &queuedFinal); err != nil {
		t.Fatalf("取消响应不是任务 JSON: %v", err)
	}
	if queuedFinal.Status != check.StatusCanceled {
		t.Fatalf("排队任务取消后应为 canceled，实际 %s", queuedFinal.Status)
	}

	// 取消：运行中的任务应 202，且最终状态为 canceled
	cancelled := postJSON(server, "/api/v1/runs/"+job.ID+"/cancel", `{}`, testToken)
	if cancelled.Code != http.StatusAccepted {
		t.Fatalf("取消应 202，实际 %d（%s）", cancelled.Code, cancelled.Body.String())
	}
	close(executor.release)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		recorder := doRequest(server, http.MethodGet, "/api/v1/runs/"+job.ID, "127.0.0.1:8787", testToken)
		var current check.Job
		if err := json.Unmarshal(recorder.Body.Bytes(), &current); err != nil {
			t.Fatalf("读取任务失败: %v", err)
		}
		if current.Status == check.StatusCanceled || current.Status == check.StatusDone {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRunEventsStreamReplaysFinished(t *testing.T) {
	executor := &gatedExecutor{started: make(chan struct{}), release: make(chan struct{})}
	close(executor.release)
	runner := check.NewRunner(executor)
	server := newTestServer(t, func(options *Options) {
		options.Runs = runner
		options.NodeRefs = func(context.Context, []string) ([]check.NodeRef, error) {
			return []check.NodeRef{{ID: "n1", Name: "节点一"}}, nil
		}
	})

	created := postJSON(server, "/api/v1/runs", `{"nodeIds":["n1"],"speedTest":true}`, testToken)
	if created.Code != http.StatusAccepted {
		t.Fatalf("创建任务应 202，实际 %d", created.Code)
	}
	var job check.Job
	_ = json.Unmarshal(created.Body.Bytes(), &job)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		current, _ := runner.Get(job.ID)
		if current.Status == check.StatusDone {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	// 任务已结束后再连事件流：靠重放补齐，不能空流退出。
	recorder := doRequest(server, http.MethodGet, "/api/v1/runs/"+job.ID+"/events", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("事件流应 200，实际 %d", recorder.Code)
	}
	if contentType := recorder.Header().Get("Content-Type"); !strings.HasPrefix(contentType, "text/event-stream") {
		t.Fatalf("Content-Type 应为 text/event-stream，实际 %q", contentType)
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "event: started") || !strings.Contains(body, "event: finished") {
		t.Fatalf("事件流应含 started 与 finished：%s", body)
	}
	if !strings.Contains(body, "id: ") {
		t.Fatal("事件必须带 id，否则 Last-Event-ID 无法重连")
	}

	// Last-Event-ID = 最后一条之后再来：不应再重放历史。SSE 是长连接，
	// 这里用可取消的 context 主动断流，而不是等它自己结束。
	ctx, cancel := context.WithCancel(context.Background())
	request := httptest.NewRequest(http.MethodGet, "/api/v1/runs/"+job.ID+"/events", nil).WithContext(ctx)
	request.Host = "127.0.0.1:8787"
	request.Header.Set("Authorization", "Bearer "+testToken)
	request.Header.Set("Last-Event-ID", "9999")
	tail := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.ServeHTTP(tail, request)
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("取消后 SSE 处理器未退出")
	}
	if strings.Contains(tail.Body.String(), "event: finished") {
		t.Fatal("Last-Event-ID 之后不应再补发历史事件")
	}
	if !strings.Contains(tail.Body.String(), "retry:") {
		t.Fatal("SSE 开头应带 retry 提示")
	}
}

func TestGetUnknownRun(t *testing.T) {
	server, _ := newRunsServer(t)
	recorder := doRequest(server, http.MethodGet, "/api/v1/runs/nope", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("未知任务应 404，实际 %d", recorder.Code)
	}
}

// 能力位必须跟着装配走：有队列才报 checks=true，没有队列绝不能提前开放入口。
func TestMetaAdvertisesChecksOnlyWithRunner(t *testing.T) {
	bare := newTestServer(t, nil)
	recorder := doRequest(bare, http.MethodGet, "/api/v1/meta", "127.0.0.1:8787", testToken)
	var bareMeta metaResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &bareMeta); err != nil {
		t.Fatalf("decode meta: %v", err)
	}
	if bareMeta.Capabilities.Checks {
		t.Fatal("没有检查队列时不能上报 checks=true")
	}

	server, executor := newRunsServer(t)
	created := postJSON(server, "/api/v1/runs", `{"nodeIds":["n1"]}`, testToken)
	if created.Code != http.StatusAccepted {
		t.Fatalf("创建任务应 202，实际 %d（body=%s）", created.Code, created.Body.String())
	}
	<-executor.started

	recorder = doRequest(server, http.MethodGet, "/api/v1/meta", "127.0.0.1:8787", testToken)
	var live metaResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &live); err != nil {
		t.Fatalf("decode meta: %v", err)
	}
	if !live.Capabilities.Checks {
		t.Fatal("队列已装配时 checks 必须为 true")
	}
	if live.Counts.Runs != 1 {
		t.Fatalf("运行计数应为 1，实际 %d", live.Counts.Runs)
	}
	close(executor.release)
}
