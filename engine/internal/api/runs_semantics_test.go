package api

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/store"
)

// Word 表14 的四种范围与三种运行模式的请求口径必须被真正校验：
// 不认识的值不能静默落默认，否则「全量刷新」可能被当成「增量」跑。
func TestCreateRunRejectsUnknownSemantics(t *testing.T) {
	server, executor := newRunsServer(t)
	defer close(executor.release)

	cases := []struct {
		name string
		body string
		code string
	}{
		{"运行模式不认识", `{"nodeIds":["n1"],"runMode":"turbo"}`, "INVALID_RUN_MODE"},
		{"检查项不认识", `{"nodeIds":["n1"],"checkItems":["purity2"]}`, "INVALID_CHECK_ITEMS"},
		{"测速体积越界", `{"nodeIds":["n1"],"speedVolumeMB":20}`, "INVALID_SPEED_VOLUME"},
		{"手动范围两处不一致", `{"nodeIds":["n1"],"scope":{"kind":"manual","nodeIds":["n2"]}}`, "INVALID_SCOPE"},
		{"全部节点却带订阅", `{"scope":{"kind":"all","subscriptionId":"sub-1"}}`, "INVALID_SCOPE"},
	}
	for _, testCase := range cases {
		recorder := postJSON(server, "/api/v1/runs", testCase.body, testToken)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s：应 400，实际 %d（%s）", testCase.name, recorder.Code, recorder.Body.String())
		}
		if envelope := decodeError(t, recorder); envelope.Error.Code != testCase.code {
			t.Fatalf("%s：错误码应为 %s，实际 %s", testCase.name, testCase.code, envelope.Error.Code)
		}
	}
}

// recordingExecutor 记录每次执行拿到的开关，用来证明请求口径真的传到了执行器。
type recordingExecutor struct {
	mu      sync.Mutex
	options []check.Options
}

func (e *recordingExecutor) Run(_ context.Context, node check.NodeRef, options check.Options) check.NodeResult {
	e.mu.Lock()
	e.options = append(e.options, options)
	e.mu.Unlock()
	return check.NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
}

// newSemanticServer 用真实 SQLite + 真实节点名搭一套检查服务器：
// 地区来自节点名（订阅只给名字），所以这里直接用「🇭🇰 香港-01」这种真实形态。
func newSemanticServer(t *testing.T) (*Server, *store.Store) {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开存储失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sub, err := st.CreateSubscription(ctx, store.Subscription{
		Name: "测试订阅", Kind: "url", URL: "https://example.com/sub", Enabled: true,
	})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if _, _, err := st.ReplaceNodes(ctx, sub.ID, []store.NodeRecord{
		{Name: "🇭🇰 香港-01", Protocol: "ss", Host: "hk.example.com", Port: 8388, Fingerprint: "fp-hk"},
		{Name: "🇯🇵 东京-01", Protocol: "ss", Host: "jp.example.com", Port: 8388, Fingerprint: "fp-jp"},
		{Name: "未知地区-01", Protocol: "ss", Host: "xx.example.com", Port: 8388, Fingerprint: "fp-xx"},
	}); err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}
	runner := check.NewRunner(&recordingExecutor{})
	server := newTestServer(t, func(options *Options) {
		options.Store = st
		options.Runs = runner
		options.NodeRefs = func(ctx context.Context, ids []string) ([]check.NodeRef, error) {
			refs, err := st.NodeRefs(ctx, ids)
			if err != nil {
				return nil, err
			}
			out := make([]check.NodeRef, 0, len(refs))
			for _, ref := range refs {
				out = append(out, check.NodeRef{
					ID: ref.ID, Name: ref.Name, Protocol: ref.Protocol, Host: ref.Host, Port: ref.Port,
				})
			}
			return out, nil
		}
	})
	return server, st
}

// Word 表14「按地区」必须是真的正向筛选：只选中地区命中的节点，地区未知的
// 节点不参与；一个地区都没命中就如实 422，绝不退回全部节点。
func TestCreateRunRegionScopeSelectsOnlyMatchingNodes(t *testing.T) {
	server, st := newSemanticServer(t)
	nodes, err := st.ListAllNodes(context.Background())
	if err != nil {
		t.Fatalf("读取节点失败: %v", err)
	}
	regionByID := map[string]string{}
	for _, node := range nodes {
		regionByID[node.ID] = node.Region
	}

	// 单个地区（小写也认，返回的大写归一）。
	single := postJSON(server, "/api/v1/runs",
		`{"scope":{"kind":"region","regions":["hk"]},"checkItems":["ai"]}`, testToken)
	if single.Code != http.StatusAccepted {
		t.Fatalf("按地区应 202，实际 %d（%s）", single.Code, single.Body.String())
	}
	var job check.Job
	if err := json.Unmarshal(single.Body.Bytes(), &job); err != nil {
		t.Fatalf("响应不是任务 JSON: %v", err)
	}
	if job.Total != 1 {
		t.Fatalf("按 HK 应只选中 1 个节点，实际 %d", job.Total)
	}
	if len(job.Scope.Regions) != 1 || job.Scope.Regions[0] != "HK" {
		t.Fatalf("地区代码应归一成大写，实际 %v", job.Scope.Regions)
	}
	if job.Scope.Kind != check.ScopeRegion {
		t.Fatalf("范围口径应为 region，实际 %s", job.Scope.Kind)
	}

	// 多选地区是并集。
	union := postJSON(server, "/api/v1/runs",
		`{"scope":{"kind":"region","regions":["HK","JP"]},"checkItems":["ai"]}`, testToken)
	if union.Code != http.StatusAccepted {
		t.Fatalf("多地区应 202，实际 %d（%s）", union.Code, union.Body.String())
	}
	var unionJob check.Job
	if err := json.Unmarshal(union.Body.Bytes(), &unionJob); err != nil {
		t.Fatalf("响应不是任务 JSON: %v", err)
	}
	if unionJob.Total != 2 {
		t.Fatalf("HK+JP 应选中 2 个节点，实际 %d", unionJob.Total)
	}

	// 没有节点的地区：明确 422，且不产生「跑全部」的任务。
	missing := postJSON(server, "/api/v1/runs",
		`{"scope":{"kind":"region","regions":["US"]},"checkItems":["ai"]}`, testToken)
	if missing.Code != http.StatusUnprocessableEntity {
		t.Fatalf("无匹配地区应 422，实际 %d（%s）", missing.Code, missing.Body.String())
	}
	if envelope := decodeError(t, missing); envelope.Error.Code != "SCOPE_REGION_EMPTY" {
		t.Fatalf("错误码应为 SCOPE_REGION_EMPTY，实际 %s", envelope.Error.Code)
	}

	// 地区未知的节点（名字里没有地区信息）不得被任何地区选中。
	for _, node := range nodes {
		if regionByID[node.ID] != "" {
			continue
		}
		for _, result := range unionJob.Results {
			if result.NodeID == node.ID {
				t.Fatalf("地区未知的节点不应参与按地区检查：%s", node.Name)
			}
		}
	}
}

// 旧口径 {nodeIds, speedTest:true} 必须真的开测速（返工项 B2）：
// 它没有 checkItems，但不能被「默认三项」静默吃掉。
func TestCreateRunLegacySpeedTestKeepsSpeedOn(t *testing.T) {
	server, st := newSemanticServer(t)
	nodes, err := st.ListAllNodes(context.Background())
	if err != nil || len(nodes) == 0 {
		t.Fatalf("读取节点失败: %v", err)
	}
	body := `{"nodeIds":["` + nodes[0].ID + `"],"speedTest":true}`
	recorder := postJSON(server, "/api/v1/runs", body, testToken)
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("旧口径请求应 202，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	var job check.Job
	if err := json.Unmarshal(recorder.Body.Bytes(), &job); err != nil {
		t.Fatalf("响应不是任务 JSON: %v", err)
	}
	if !job.Options.SpeedTest || !job.SpeedTest {
		t.Fatalf("speedTest:true 必须真的开测速，实际 options=%+v speedTest=%v", job.Options, job.SpeedTest)
	}
	hasSpeed := false
	for _, item := range job.CheckItems {
		if item == check.ItemSpeed {
			hasSpeed = true
		}
	}
	if !hasSpeed {
		t.Fatalf("检查项里应含 speed，实际 %v", job.CheckItems)
	}
	if job.SpeedVolumeMB != check.SpeedVolumeDefaultMB {
		t.Fatalf("旧口径的测速体积应落默认 10 MB，实际 %d", job.SpeedVolumeMB)
	}

	// 新旧口径互相矛盾时明确报错，不替用户猜一个。
	conflict := postJSON(server, "/api/v1/runs",
		`{"nodeIds":["`+nodes[0].ID+`"],"checkItems":["ai"],"speedTest":true}`, testToken)
	if conflict.Code != http.StatusBadRequest {
		t.Fatalf("checkItems 与 speedTest 矛盾应 400，实际 %d（%s）", conflict.Code, conflict.Body.String())
	}
	if envelope := decodeError(t, conflict); envelope.Error.Code != "INVALID_CHECK_ITEMS" {
		t.Fatalf("错误码应为 INVALID_CHECK_ITEMS，实际 %s", envelope.Error.Code)
	}
}

// 显式指定运行模式 / 检查项 / 测速体积时，任务口径必须原样落到 Job 上（并可落库）。
func TestCreateRunKeepsExplicitSemantics(t *testing.T) {
	server, executor := newRunsServer(t)

	recorder := postJSON(server, "/api/v1/runs",
		`{"nodeIds":["n1"],"runMode":"full-refresh","checkItems":["ai","purity","speed"],"speedVolumeMB":25}`,
		testToken)
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("应 202，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	var job check.Job
	if err := json.Unmarshal(recorder.Body.Bytes(), &job); err != nil {
		t.Fatalf("响应不是任务 JSON: %v", err)
	}
	if job.RunMode != check.RunModeFullRefresh {
		t.Fatalf("运行模式应为 full-refresh，实际 %s", job.RunMode)
	}
	if job.SpeedVolumeMB != 25 {
		t.Fatalf("测速体积应为 25 MB，实际 %d", job.SpeedVolumeMB)
	}
	if len(job.CheckItems) != 3 || job.CheckItems[0] != check.ItemAI ||
		job.CheckItems[1] != check.ItemPurity || job.CheckItems[2] != check.ItemSpeed {
		t.Fatalf("检查项应按固定顺序落任务，实际 %v", job.CheckItems)
	}
	if !job.Options.SpeedTest || job.Options.Streaming {
		t.Fatalf("执行开关应与检查项一致，实际 %+v", job.Options)
	}
	if !job.SpeedTest {
		t.Fatalf("勾了测速时 speedTest 也应为真")
	}

	close(executor.release)
	waitRunStatus(t, server, job.ID, check.StatusDone)
}

// 出口漂移必须可查询（Word 表7 / 5.2.2④）：最近两次已完成检查的出口对比。
func TestNodeExitHistoryEndpoint(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(context.Background(), filepath.Join(dir, "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开存储失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	at := time.Now().UTC()
	record := func(runID, ip string, offset time.Duration) {
		t.Helper()
		if err := st.RecordNodeExit(context.Background(), store.NodeExit{
			NodeID: "n1", RunID: runID, ExitIP: ip, CheckedAt: at.Add(offset),
		}); err != nil {
			t.Fatalf("写入出口记录失败: %v", err)
		}
	}
	record("run_1", "203.0.113.1", -2*time.Minute)

	server := newTestServer(t, func(options *Options) { options.Store = st })
	single := doRequest(server, http.MethodGet, "/api/v1/nodes/n1/exit-history", "127.0.0.1:8787", testToken)
	if single.Code != http.StatusOK {
		t.Fatalf("只有一条记录时应 200，实际 %d", single.Code)
	}
	var singleBody map[string]any
	if err := json.Unmarshal(single.Body.Bytes(), &singleBody); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	if _, ok := singleBody["previous"]; ok {
		t.Fatalf("只有一条记录时不该有 previous，实际 %+v", singleBody)
	}
	if singleBody["message"] != "" {
		t.Fatalf("没有可比基线时不应给出结论，实际 %q", singleBody["message"])
	}

	record("run_2", "203.0.113.2", -time.Minute)
	changed := doRequest(server, http.MethodGet, "/api/v1/nodes/n1/exit-history", "127.0.0.1:8787", testToken)
	var changedBody map[string]any
	if err := json.Unmarshal(changed.Body.Bytes(), &changedBody); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	if changedBody["changed"] != true {
		t.Fatalf("出口变化应标记 changed=true，实际 %+v", changedBody)
	}
	if changedBody["message"] != check.DriftMessageChanged {
		t.Fatalf("漂移说明应为 %q，实际 %q", check.DriftMessageChanged, changedBody["message"])
	}

	record("run_3", "203.0.113.2", 0)
	same := doRequest(server, http.MethodGet, "/api/v1/nodes/n1/exit-history", "127.0.0.1:8787", testToken)
	var sameBody map[string]any
	if err := json.Unmarshal(same.Body.Bytes(), &sameBody); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	if sameBody["changed"] != false || sameBody["message"] != check.DriftMessageSame {
		t.Fatalf("出口一致时应显示「与上次检查一致」，实际 %+v", sameBody)
	}
}

// v6 之前落库的任务没有运行口径字段：读出来必须补默认值，而不是给界面空字符串。
func TestJobPayloadFillsLegacySemanticsDefaults(t *testing.T) {
	legacy := `{"id":"run_old","status":"done","createdAt":"2026-01-01T00:00:01Z",
		"startedAt":"2026-01-01T00:00:01Z","total":1,"completed":1,"results":[],
		"speedTest":false,"options":{"ai":true,"streaming":true,"purity":true,"speedTest":false}}`
	job, ok := jobFromPayload([]byte(legacy))
	if !ok {
		t.Fatalf("旧任务载荷应可解析")
	}
	if job.RunMode != check.RunModeIncremental {
		t.Fatalf("旧任务应补成增量模式，实际 %s", job.RunMode)
	}
	if job.Scope.Kind != check.ScopeAll {
		t.Fatalf("旧任务应补成全部节点，实际 %s", job.Scope.Kind)
	}
	if len(job.CheckItems) != 3 {
		t.Fatalf("旧任务应按开关补出三项检查项，实际 %v", job.CheckItems)
	}
	if job.SpeedVolumeMB != check.SpeedVolumeDefaultMB {
		t.Fatalf("旧任务应补成 10 MB，实际 %d", job.SpeedVolumeMB)
	}
}

func waitRunStatus(t *testing.T, server *Server, id string, want check.Status) check.Job {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		recorder := doRequest(server, http.MethodGet, "/api/v1/runs/"+id, "127.0.0.1:8787", testToken)
		var job check.Job
		if err := json.Unmarshal(recorder.Body.Bytes(), &job); err != nil {
			t.Fatalf("读取任务失败: %v", err)
		}
		if job.Status == want {
			return job
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待任务 %s 到达 %s 超时", id, want)
	return check.Job{}
}
