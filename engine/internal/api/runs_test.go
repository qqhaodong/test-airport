package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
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

// P3-06：Last-Event-ID 的负数与非法值一律按 0 处理（重放全部历史），
// 不 panic、不 4xx/5xx；请求头与查询参数同时存在时仍是请求头优先。
func TestRunEventsLastEventIDRejectsNegativeAndGarbage(t *testing.T) {
	executor := &gatedExecutor{started: make(chan struct{}), release: make(chan struct{})}
	close(executor.release)
	runner := check.NewRunner(executor)
	server := newTestServer(t, func(options *Options) {
		options.Runs = runner
		options.NodeRefs = func(context.Context, []string) ([]check.NodeRef, error) {
			return []check.NodeRef{{ID: "n1", Name: "节点一"}}, nil
		}
	})

	created := postJSON(server, "/api/v1/runs", `{"nodeIds":["n1"]}`, testToken)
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

	cases := []struct {
		name    string
		header  string
		query   string
		wantAll bool // true=从 0 重放全部历史；false=从较大值之后不重放
	}{
		{"负数请求头按 0 重放", "-1", "", true},
		{"非法请求头按 0 重放", "abc", "", true},
		{"空请求头忽略", "", "", true},
		{"负数查询参数按 0 重放", "", "lastEventId=-1", true},
		{"非法查询参数不影响合法请求头", "5", "lastEventId=abc", false},
		{"请求头 0 优先于查询 9999", "0", "lastEventId=9999", true},
		{"请求头 9999 优先于查询 0", "9999", "lastEventId=0", false},
		{"请求头非法时回退到查询 0", "abc", "lastEventId=0", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			path := "/api/v1/runs/" + job.ID + "/events"
			if tc.query != "" {
				path += "?" + tc.query
			}
			request := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
			request.Host = "127.0.0.1:8787"
			request.Header.Set("Authorization", "Bearer "+testToken)
			if tc.header != "" {
				request.Header.Set("Last-Event-ID", tc.header)
			}
			recorder := httptest.NewRecorder()
			done := make(chan struct{})
			go func() {
				defer close(done)
				server.ServeHTTP(recorder, request)
			}()
			// 等到第一批历史事件被重放完（SSE 长连接不主动结束，用取消断流）。
			time.Sleep(100 * time.Millisecond)
			cancel()
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("取消后 SSE 处理器未退出")
			}
			body := recorder.Body.String()
			if recorder.Code != http.StatusOK {
				t.Fatalf("SSE 应 200，实际 %d", recorder.Code)
			}
			if tc.wantAll {
				if !strings.Contains(body, "event: finished") {
					t.Fatalf("从 0 重放应包含 finished：%s", body)
				}
			} else if strings.Contains(body, "event: finished") {
				t.Fatalf("不应重放 finished：%s", body)
			}
		})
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

func TestRetryRunNotFound(t *testing.T) {
	server, _ := newRunsServer(t)
	recorder := postJSON(server, "/api/v1/runs/nope/retry", "{}", testToken)
	if recorder.Code != http.StatusNotFound || decodeError(t, recorder).Error.Code != "RUN_NOT_FOUND" {
		t.Fatalf("不存在的任务应返回 404 RUN_NOT_FOUND，实际 %d %s", recorder.Code, recorder.Body)
	}
}

func TestRetryRunNotFailed(t *testing.T) {
	server, executor := newRunsServer(t)
	close(executor.release)
	id := startManualRun(t, server, []string{"n1"})
	waitRunStatus(t, server, id, check.StatusDone)
	recorder := postJSON(server, "/api/v1/runs/"+id+"/retry", "{}", testToken)
	if recorder.Code != http.StatusConflict || decodeError(t, recorder).Error.Code != "NOT_RETRYABLE" {
		t.Fatalf("已完成的任务应拒绝补写，实际 %d %s", recorder.Code, recorder.Body)
	}
}

func TestRetryRunSuccess(t *testing.T) {
	server, executor := newRunsServer(t)
	close(executor.release)
	var recovered atomic.Bool
	writing := make(chan check.Job, 1)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	server.runs.SetOnFinished(func(job check.Job) error {
		if !recovered.Load() {
			return errors.New("存储不可用")
		}
		writing <- job
		<-release
		return nil
	})

	id := startManualRun(t, server, []string{"n1"})
	path := "/api/v1/runs/" + id
	pending := waitRunStatus(t, server, id, check.StatusFailed)
	if !pending.PersistencePending || pending.Completed != 1 || len(pending.Results) != 1 {
		t.Fatalf("双重写入失败后应保留结果并标记为待补写，实际 %+v", pending)
	}
	failed := postJSON(server, path+"/retry", "{}", testToken)
	if failed.Code != http.StatusInternalServerError || decodeError(t, failed).Error.Code != "PERSISTENCE_UNCONFIRMED" {
		t.Fatalf("存储未恢复时补写应失败，实际 %d %s", failed.Code, failed.Body)
	}
	if current := waitRunStatus(t, server, id, check.StatusFailed); !current.PersistencePending || current.Error != pending.Error {
		t.Fatalf("补写失败后原任务被修改，实际 %+v", current)
	}

	recovered.Store(true)
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() { response <- postJSON(server, path+"/retry", "{}", testToken) }()
	var saved check.Job
	select {
	case saved = <-writing:
	case <-time.After(3 * time.Second):
		t.Fatal("补写没有进入持久化钩子")
	}
	if saved.PersistencePending || saved.Status != check.StatusFailed || saved.ID != id ||
		!reflect.DeepEqual(saved.Results, pending.Results) || !saved.FinishedAt.Equal(pending.FinishedAt) {
		t.Fatalf("补写应沿用原任务、结果与结束时间，实际 %+v", saved)
	}
	duplicate := postJSON(server, path+"/retry", "{}", testToken)
	if duplicate.Code != http.StatusConflict || decodeError(t, duplicate).Error.Code != "RETRY_IN_PROGRESS" {
		t.Fatalf("并发补写应返回冲突，实际 %d %s", duplicate.Code, duplicate.Body)
	}
	unblock()
	result := <-response
	var confirmed check.Job
	if result.Code != http.StatusOK || json.Unmarshal(result.Body.Bytes(), &confirmed) != nil ||
		confirmed.ID != id || confirmed.PersistencePending || confirmed.Error != saved.Error {
		t.Fatalf("补写成功后应返回已保存的任务，实际 %d %s", result.Code, result.Body)
	}
	if current := waitRunStatus(t, server, id, check.StatusFailed); !reflect.DeepEqual(current, confirmed) {
		t.Fatalf("查询结果与补写响应不一致，实际 %+v", current)
	}
	events := doRequest(server, http.MethodGet, path+"/events", "127.0.0.1:8787", testToken)
	if !strings.Contains(events.Body.String(), "event: finished") || strings.Contains(events.Body.String(), `"persistencePending":true`) {
		t.Fatalf("重连应返回补写后的终态，实际 %s", events.Body)
	}
	again := postJSON(server, path+"/retry", "{}", testToken)
	if again.Code != http.StatusConflict || decodeError(t, again).Error.Code != "NOT_RETRYABLE" {
		t.Fatalf("已补写的任务应拒绝重复提交，实际 %d %s", again.Code, again.Body)
	}
}
