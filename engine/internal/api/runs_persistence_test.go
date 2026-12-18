package api

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/store"
)

// immediateExecutor 每个节点立即返回一条 ok 结果（不需要闸门）。
type immediateExecutor struct{}

func (e *immediateExecutor) Run(_ context.Context, node check.NodeRef, _ check.Options) check.NodeResult {
	return check.NodeResult{NodeID: node.ID, NodeName: node.Name, Protocol: node.Protocol, Status: "ok"}
}

// wirePersistence 复刻 main.go 的生产接线：终态钩子把任务快照落库。
func wirePersistence(t *testing.T, runner *check.Runner, st *store.Store) {
	t.Helper()
	runner.SetOnFinished(func(job check.Job) error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		payload, err := json.Marshal(job)
		if err != nil {
			t.Logf("marshal failed: %v", err)
			return err
		}
		if err := st.SaveCheckRun(ctx, store.CheckRun{
			ID:              job.ID,
			ClientRequestID: job.ClientRequestID,
			Status:          string(job.Status),
			CreatedAt:       job.CreatedAt,
			Payload:         payload,
		}); err != nil {
			t.Logf("persist failed: %v", err)
			return err
		}
		return nil
	})
}

// waitTerminal 轮询任务直到终态（或超时失败）。
func waitTerminal(t *testing.T, server *Server, runID string) check.Job {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		recorder := doRequest(server, http.MethodGet, "/api/v1/runs/"+runID, "127.0.0.1:8787", testToken)
		var job check.Job
		if err := json.Unmarshal(recorder.Body.Bytes(), &job); err == nil {
			switch job.Status {
			case check.StatusDone, check.StatusFailed, check.StatusCanceled:
				return job
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("任务 3 秒内没有进入终态")
	return check.Job{}
}

func TestCreateRunDoesNotStartWhenRequestIDLookupFails(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	runner := check.NewRunner(&immediateExecutor{})
	server := newTestServer(t, func(options *Options) {
		options.Store = st
		options.Runs = runner
		options.NodeRefs = func(context.Context, []string) ([]check.NodeRef, error) {
			return []check.NodeRef{{ID: "n1", Name: "节点一"}}, nil
		}
	})
	response := postJSON(server, "/api/v1/runs", `{"clientRequestId":"retry-key","nodeIds":["n1"]}`, testToken)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("查询幂等键失败应返回 500，实际 %d（%s）", response.Code, response.Body.String())
	}
	if code := decodeError(t, response).Error.Code; code != "STORE_ERROR" {
		t.Fatalf("错误码应为 STORE_ERROR，实际 %s", code)
	}
	if jobs := runner.List(); len(jobs) != 0 {
		t.Fatalf("无法确认已有任务时不能创建新任务，实际 %d 条", len(jobs))
	}
}

func TestCreateRunDoesNotStartWhenRequestIDRecordIsCorrupt(t *testing.T) {
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.SaveCheckRun(context.Background(), store.CheckRun{
		ID: "old-run", ClientRequestID: "retry-key", Status: "done", Payload: []byte(`{`),
	}); err != nil {
		t.Fatal(err)
	}
	runner := check.NewRunner(&immediateExecutor{})
	server := newTestServer(t, func(options *Options) {
		options.Store = st
		options.Runs = runner
		options.NodeRefs = func(context.Context, []string) ([]check.NodeRef, error) {
			return []check.NodeRef{{ID: "n1", Name: "节点一"}}, nil
		}
	})
	response := postJSON(server, "/api/v1/runs", `{"clientRequestId":"retry-key","nodeIds":["n1"]}`, testToken)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("历史任务载荷损坏应返回 500，实际 %d（%s）", response.Code, response.Body.String())
	}
	if jobs := runner.List(); len(jobs) != 0 {
		t.Fatalf("无法恢复历史任务时不能创建新任务，实际 %d 条", len(jobs))
	}
}

// TestCheckRunPersistsAcrossRestart 兑现「已完成的结果会保留」：
// 任务终态落库后，重启（同库新 Store + 新 Runner 内存为空）仍能列出并读到
// 完整结果，meta counts.runs 不再归零。
func TestCheckRunPersistsAcrossRestart(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")

	// —— 第一次「运行」：真实队列跑完一次检查，终态落库 ——
	st, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	executor := &immediateExecutor{}
	runner := check.NewRunner(executor)
	server := newTestServer(t, func(options *Options) {
		options.Store = st
		options.Runs = runner
		options.NodeRefs = func(context.Context, []string) ([]check.NodeRef, error) {
			return []check.NodeRef{{ID: "n1", Name: "节点一", Protocol: "ss"}}, nil
		}
	})
	wirePersistence(t, runner, st)
	requestBody := `{"clientRequestId":"guide-first-run-persisted","nodeIds":["n1"]}`
	created := postJSON(server, "/api/v1/runs", requestBody, testToken)
	if created.Code != http.StatusAccepted {
		t.Fatalf("创建任务应 202，实际 %d（%s）", created.Code, created.Body.String())
	}
	var started check.Job
	if err := json.Unmarshal(created.Body.Bytes(), &started); err != nil {
		t.Fatalf("响应不是任务 JSON: %v", err)
	}
	finished := waitTerminal(t, server, started.ID)
	if finished.Status != check.StatusDone || len(finished.Results) != 1 {
		t.Fatalf("任务应 done 且有 1 条结果，实际 status=%s results=%d", finished.Status, len(finished.Results))
	}
	// 终态钩子在锁外异步落库：等记录真正出现在库里再关库，避免与 Close 竞态。
	persistDeadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := st.GetCheckRun(context.Background(), started.ID); err == nil {
			break
		}
		if time.Now().After(persistDeadline) {
			t.Fatalf("3 秒内没有等到任务 %s 落库", started.ID)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}

	// —— 重启：同一数据库文件、全新 Runner（内存为空）——
	reopened, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("重新打开数据库失败: %v", err)
	}
	defer reopened.Close()
	restartRunner := check.NewRunner(executor)
	restartServer := newTestServer(t, func(options *Options) {
		options.Store = reopened
		options.Runs = restartRunner
		options.NodeRefs = func(context.Context, []string) ([]check.NodeRef, error) {
			return []check.NodeRef{{ID: "n1", Name: "节点一"}}, nil
		}
	})

	list := doRequest(restartServer, http.MethodGet, "/api/v1/runs", "127.0.0.1:8787", testToken)
	if list.Code != http.StatusOK {
		t.Fatalf("重启后列出任务应 200，实际 %d（%s）", list.Code, list.Body.String())
	}
	var payload struct {
		Items []check.Job `json:"items"`
		Total int         `json:"total"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &payload); err != nil {
		t.Fatalf("列表不是合法 JSON: %v", err)
	}
	if payload.Total != 1 || len(payload.Items) != 1 {
		t.Fatalf("重启后应能看到 1 条历史任务，实际 total=%d items=%d", payload.Total, len(payload.Items))
	}
	persisted := payload.Items[0]
	if persisted.ID != started.ID || persisted.Status != check.StatusDone {
		t.Fatalf("历史任务不匹配: got id=%s status=%s, want id=%s status=done", persisted.ID, persisted.Status, started.ID)
	}
	if len(persisted.Results) != 1 || persisted.Results[0].NodeID != "n1" || persisted.Results[0].Status != "ok" {
		t.Fatalf("历史任务应保留完整逐节点结果: %+v", persisted.Results)
	}

	replayed := postJSON(restartServer, "/api/v1/runs", requestBody, testToken)
	if replayed.Code != http.StatusAccepted {
		t.Fatalf("重启后用相同 request id 重试应返回已有任务，实际 %d（%s）", replayed.Code, replayed.Body.String())
	}
	var replayedJob check.Job
	if err := json.Unmarshal(replayed.Body.Bytes(), &replayedJob); err != nil {
		t.Fatalf("重试响应不是任务 JSON: %v", err)
	}
	if replayedJob.ID != started.ID || len(restartRunner.List()) != 0 {
		t.Fatalf("重启后的重试应复用历史任务，原 id=%s，实际 id=%s，内存新任务数=%d",
			started.ID, replayedJob.ID, len(restartRunner.List()))
	}

	detail := doRequest(restartServer, http.MethodGet, "/api/v1/runs/"+started.ID, "127.0.0.1:8787", testToken)
	if detail.Code != http.StatusOK {
		t.Fatalf("重启后按 id 读取任务应 200，实际 %d（%s）", detail.Code, detail.Body.String())
	}
	var detailJob check.Job
	if err := json.Unmarshal(detail.Body.Bytes(), &detailJob); err != nil {
		t.Fatalf("任务详情不是合法 JSON: %v", err)
	}
	if detailJob.ID != started.ID || len(detailJob.Results) != 1 {
		t.Fatalf("任务详情应与内存任务同构: %+v", detailJob)
	}

	meta := doRequest(restartServer, http.MethodGet, "/api/v1/meta", "127.0.0.1:8787", testToken)
	var metaPayload struct {
		Counts struct {
			Runs int `json:"runs"`
		} `json:"counts"`
	}
	if err := json.Unmarshal(meta.Body.Bytes(), &metaPayload); err != nil {
		t.Fatalf("meta 不是合法 JSON: %v", err)
	}
	if metaPayload.Counts.Runs != 1 {
		t.Fatalf("重启后 meta counts.runs 应为 1（不再是 0），实际 %d", metaPayload.Counts.Runs)
	}
}

// TestNodesLatestResultsAggregatesPerNode 支撑 Word 表7 八类信息列：
// 按节点取「最近一次有结果」的检查；终态才计入（canceled/failed 保留已有结果，
// 与出口基线口径一致），queued/running 不参与；同一节点新任务覆盖旧任务。
// 没有历史的节点不出现在响应里——界面显示「未检测」，不编造数据。
func TestNodesLatestResultsAggregatesPerNode(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	mustSave := func(t *testing.T, job check.Job) {
		t.Helper()
		payload, err := json.Marshal(job)
		if err != nil {
			t.Fatalf("marshal job: %v", err)
		}
		if err := st.SaveCheckRun(ctx, store.CheckRun{ID: job.ID, Status: string(job.Status), CreatedAt: job.CreatedAt, Payload: payload}); err != nil {
			t.Fatalf("落库失败: %v", err)
		}
	}

	base := time.Now().Add(-time.Hour)
	// 旧任务（done）：n1 与 n2 都有结果
	mustSave(t, check.Job{ID: "run-old", Status: check.StatusDone, CreatedAt: base, Results: []check.NodeResult{
		{NodeID: "n1", Status: "ok"},
		{NodeID: "n2", Status: "restricted"},
	}})
	// 新任务（canceled，只跑了 n1）：按运行语义保留已有结果，且应覆盖 n1 的旧结论
	mustSave(t, check.Job{ID: "run-new", Status: check.StatusCanceled, CreatedAt: base.Add(time.Minute), Results: []check.NodeResult{
		{NodeID: "n1", Status: "ok", ExitIP: &check.Evidence{Status: "ok", IP: "203.0.113.9"}},
	}})

	server := newTestServer(t, func(options *Options) {
		options.Store = st
	})
	recorder := doRequest(server, http.MethodGet, "/api/v1/nodes/latest-results", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("latest-results 应返回 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	var response struct {
		GeneratedAt string                      `json:"generatedAt"`
		Results     map[string]check.NodeResult `json:"results"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	n1, ok := response.Results["n1"]
	if !ok {
		t.Fatalf("n1 应有最新结果: %s", recorder.Body.String())
	}
	if n1.ExitIP == nil || n1.ExitIP.IP != "203.0.113.9" {
		t.Fatalf("n1 应取自较新的 canceled 任务（出口 203.0.113.9），实际 %+v", n1.ExitIP)
	}
	n2, ok := response.Results["n2"]
	if !ok || n2.Status != "restricted" {
		t.Fatalf("n2 应保留旧任务结论 restricted，实际 %+v", n2)
	}

	// queued 任务不参与聚合：再落一条更长的 queued（带 n1 结果），结论不变
	mustSave(t, check.Job{ID: "run-queued", Status: check.StatusQueued, CreatedAt: base.Add(2 * time.Minute), Results: []check.NodeResult{
		{NodeID: "n1", Status: "blocked"},
	}})
	recorder = doRequest(server, http.MethodGet, "/api/v1/nodes/latest-results", "127.0.0.1:8787", testToken)
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if got := response.Results["n1"]; got.ExitIP == nil || got.ExitIP.IP != "203.0.113.9" {
		t.Fatalf("queued 任务不得覆盖最新结论，实际 %+v", got)
	}
}
