package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/distribute"
	"ipcheck/engine/internal/store"
)

// 真实数据闭环集成回归（b108c0e6「清除生产假数据并打通真实订阅核心流程」）。
// 全程零外网：订阅源、检查目标全部落在回环/确定性 executor 上。
// 链路：空库起步 → 本地合成订阅导入（真实导入 API）→ 列表/详情
// → 订阅改名 → 重启（关库重开）可读 → 真实 API 检查任务
// → 详情报告同源 → eligible 只来自真实检查原因
// → 导出 YAML / 本地订阅服务只渲染真实选中集合；空选择不造假成功。

// lifecycleSubscriptionYAML 是合成订阅夹具：3 个 ss 节点，地址全部回环，
// 凭据为假值（只用于导入持久化与导出渲染，绝不拨号）。
const lifecycleSubscriptionYAML = `proxies:
  - name: "香港-01"
    type: ss
    server: 127.0.0.1
    port: 18301
    cipher: aes-256-gcm
    password: "lifecycle-pass-1"
  - name: "日本-01"
    type: ss
    server: 127.0.0.1
    port: 18302
    cipher: aes-256-gcm
    password: "lifecycle-pass-2"
  - name: "美西-01"
    type: ss
    server: 127.0.0.1
    port: 18303
    cipher: aes-256-gcm
    password: "lifecycle-pass-3"
`

// lifecycleExecutor：指定节点返回真实失败状态（连接失败、无证据）——
// 推荐按真实检查原因把节点挡在候选外；其余节点全量证据正常入选。
// 不是 mock 数据：走真实 Runner / 推荐 / 导出渲染管线。
type lifecycleExecutor struct{ failName string }

func (e lifecycleExecutor) Run(_ context.Context, node check.NodeRef, _ check.Options) check.NodeResult {
	if node.Name == e.failName {
		return check.NodeResult{
			NodeID:   node.ID,
			NodeName: node.Name,
			Protocol: node.Protocol,
			Status:   "error",
			Error:    "连接失败",
		}
	}
	return okExecutor{latencyMS: 120}.Run(context.Background(), node, check.Options{})
}

// lifecycleServer 是一次装配（store + runner + API server）。
// 重启 = 关闭旧 store、重新装配，与 main.go 的接线保持一致。
type lifecycleServer struct {
	server     *Server
	store      *store.Store
	runner     *check.Runner
	exportsDir string
}

func assembleLifecycleServer(t *testing.T, dbPath, failName string) *lifecycleServer {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	runner := check.NewRunner(lifecycleExecutor{failName: failName})
	// 与 main.go attachRunPersistence 相同的落库接线：中间态与终态都写，
	// 重启后 runs 历史才能读回来。
	save := func(job check.Job) error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		payload, marshalErr := json.Marshal(job)
		if marshalErr != nil {
			t.Logf("marshal check run failed: run_id=%s error=%v", job.ID, marshalErr)
			return marshalErr
		}
		if saveErr := st.SaveCheckRun(ctx, store.CheckRun{
			ID:        job.ID,
			Status:    string(job.Status),
			CreatedAt: job.CreatedAt,
			Payload:   payload,
		}); saveErr != nil {
			t.Logf("persist check run failed: run_id=%s error=%v", job.ID, saveErr)
			return saveErr
		}
		return nil
	}
	runner.SetOnStateChange(save)
	runner.SetOnFinished(save)

	exportsDir := filepath.Join(filepath.Dir(dbPath), "exports")
	server := newTestServer(t, func(options *Options) {
		options.Store = st
		options.Runs = runner
		options.ExportsDir = exportsDir
		options.Distribution = distribute.New("test-token")
		options.NodeRefs = func(ctx context.Context, ids []string) ([]check.NodeRef, error) {
			refs, err := st.NodeRefs(ctx, ids)
			if err != nil {
				return nil, err
			}
			items := make([]check.NodeRef, 0, len(refs))
			for _, ref := range refs {
				items = append(items, check.NodeRef{ID: ref.ID, Name: ref.Name, Protocol: ref.Protocol, Host: ref.Host, Port: ref.Port})
			}
			return items, nil
		}
	})
	server.distribution.SetRecord(func(pull distribute.Pull) {
		_ = st.AddPullRecord(context.Background(), store.PullRecord{
			At: pull.At, Client: pull.Client, IP: pull.IP,
			Template: pull.Template, Status: pull.Status, Note: pull.Note,
		})
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = server.distribution.Stop(ctx)
		_ = runner.Shutdown(ctx)
		_ = st.Close()
	})
	return &lifecycleServer{server: server, store: st, runner: runner, exportsDir: exportsDir}
}

func TestRealSubscriptionDataLifecycle(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")

	// 本地合成订阅源：回环 httptest，零外网（SSRF 白名单已在 testOptions 放行 127.0.0.1）。
	subSource := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, lifecycleSubscriptionYAML)
	}))
	t.Cleanup(subSource.Close)

	// ── 阶段 A：空库起步，没有任何伪造初始数据 ──
	first := assembleLifecycleServer(t, dbPath, "美西-01")
	if count, err := first.store.CountNodes(ctx); err != nil || count != 0 {
		t.Fatalf("空库必须 0 节点，实际 %d (%v)", count, err)
	}
	recorder := doRequest(first.server, http.MethodGet, "/api/v1/subscriptions", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("订阅列表应 200，实际 %d", recorder.Code)
	}
	subs := decodeBody[struct {
		Items []json.RawMessage `json:"items"`
		Total int               `json:"total"`
	}](t, recorder)
	if subs.Total != 0 {
		t.Fatalf("空库不得自带订阅，实际 %d", subs.Total)
	}
	recorder = doRequest(first.server, http.MethodGet, "/api/v1/recommendations", "127.0.0.1:8787", testToken)
	if before := decodeBody[struct {
		HasRun bool `json:"hasRun"`
	}](t, recorder); before.HasRun {
		t.Fatal("没跑过检查时 hasRun 必须是 false，不能编造结果")
	}

	// ── 阶段 B：真实导入 API，从回环订阅源导入 3 个合成节点 ──
	importBody := `{"kind":"url","name":"合成订阅","url":"` + subSource.URL + `"}`
	recorder = jsonRequest(first.server, http.MethodPost, "/api/v1/subscriptions", importBody)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("URL 导入应 201，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	imported := decodeBody[struct {
		Subscription struct {
			ID string `json:"id"`
		} `json:"subscription"`
		Imported int `json:"imported"`
	}](t, recorder)
	if imported.Imported != 3 || imported.Subscription.ID == "" {
		t.Fatalf("导入计数不对: imported=%d id=%q", imported.Imported, imported.Subscription.ID)
	}
	subscriptionID := imported.Subscription.ID
	nodes := lifecycleListNodes(t, first.server, 3)
	names := map[string]string{}
	for _, node := range nodes {
		names[node.Name] = node.ID
	}
	for _, want := range []string{"香港-01", "日本-01", "美西-01"} {
		if names[want] == "" {
			t.Fatalf("导入后缺少节点 %s：%v", want, nodes)
		}
	}
	// 详情与列表同源。
	recorder = doRequest(first.server, http.MethodGet, "/api/v1/nodes/"+names["香港-01"], "127.0.0.1:8787", testToken)
	if detail := decodeBody[struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}](t, recorder); detail.ID != names["香港-01"] || detail.Name != "香港-01" {
		t.Fatalf("节点详情与列表不同源: %+v", detail)
	}

	// ── 阶段 C：编辑订阅名（真实编辑路径）──
	recorder = jsonRequest(first.server, http.MethodPatch, "/api/v1/subscriptions/"+subscriptionID,
		`{"name":"真实数据闭环订阅"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("订阅改名应 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}

	// ── 阶段 D：重启（关库重开）——节点与改名都必须可读 ──
	if err := first.store.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}
	second := assembleLifecycleServer(t, dbPath, "美西-01")
	lifecycleListNodes(t, second.server, 3)
	recorder = doRequest(second.server, http.MethodGet, "/api/v1/subscriptions/"+subscriptionID, "127.0.0.1:8787", testToken)
	if renamed := decodeBody[struct {
		Name string `json:"name"`
	}](t, recorder); renamed.Name != "真实数据闭环订阅" {
		t.Fatalf("重启后订阅名应保持编辑结果，实际 %q", renamed.Name)
	}

	// ── 阶段 E：真实 API 检查任务（创建→运行→终态，全走 API）──
	allIDs := make([]string, 0, len(nodes))
	for _, node := range nodes {
		allIDs = append(allIDs, node.ID)
	}
	createBody, _ := json.Marshal(map[string]any{"nodeIds": allIDs})
	recorder = jsonRequest(second.server, http.MethodPost, "/api/v1/runs", string(createBody))
	if recorder.Code != http.StatusAccepted {
		t.Fatalf("创建任务应 202，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	job := decodeBody[check.Job](t, recorder)
	secondWaitDone(t, second.server, job.ID)

	// ── 阶段 F：详情报告同源 + eligible 只来自真实检查原因 ──
	recorder = doRequest(second.server, http.MethodGet, "/api/v1/runs/"+job.ID, "127.0.0.1:8787", testToken)
	detail := decodeBody[check.Job](t, recorder)
	if detail.Status != check.StatusDone || len(detail.Results) != 3 {
		t.Fatalf("任务终态应 done 且 3 条结果: %s/%d", detail.Status, len(detail.Results))
	}
	recorder = doRequest(second.server, http.MethodGet, "/api/v1/recommendations", "127.0.0.1:8787", testToken)
	report := decodeBody[struct {
		HasRun bool `json:"hasRun"`
		Report struct {
			RunID         string `json:"runId"`
			Eligible      int    `json:"eligible"`
			Candidates    []recommendCandidateView
			NonCandidates []recommendCandidateView
		} `json:"report"`
	}](t, recorder)
	if !report.HasRun || report.Report.RunID != job.ID {
		t.Fatalf("推荐应来自刚完成的那次任务: hasRun=%v runId=%q", report.HasRun, report.Report.RunID)
	}
	if report.Report.Eligible != 2 {
		t.Fatalf("失败节点必须被真实原因挡在候选外，eligible 应 2，实际 %d", report.Report.Eligible)
	}
	// 详情与报告同源：报告覆盖的任务与节点集合 = 任务详情里的 Results。
	if len(report.Report.Candidates)+len(report.Report.NonCandidates) != len(detail.Results) {
		t.Fatalf("推荐覆盖节点数应与任务结果一致：%d+%d vs %d",
			len(report.Report.Candidates), len(report.Report.NonCandidates), len(detail.Results))
	}
	eligibleIDs := map[string]bool{}
	for _, candidate := range report.Report.Candidates {
		eligibleIDs[candidate.NodeID] = true
		if candidate.NodeName == "美西-01" {
			t.Fatal("失败节点不允许入选候选")
		}
	}
	for _, non := range report.Report.NonCandidates {
		if non.NodeName != "美西-01" {
			t.Fatalf("不应有额外落选节点: %+v", non)
		}
		if len(non.Reasons) == 0 {
			t.Fatal("落选必须带真实原因，不允许空原因静默")
		}
	}
	if len(eligibleIDs) != 2 {
		t.Fatalf("候选节点应 2 个，实际 %v", eligibleIDs)
	}

	// ── 阶段 G：导出 YAML 只用当前真实选中集合 ──
	eligibleIDList := make([]string, 0, 2)
	for _, node := range nodes {
		if eligibleIDs[node.ID] {
			eligibleIDList = append(eligibleIDList, node.ID)
		}
	}
	draftBody, _ := json.Marshal(map[string]any{
		"draft": map[string]any{
			"template":  "minimal",
			"nodeIds":   eligibleIDList,
			"mixedPort": 7890,
		},
	})
	recorder = jsonRequest(second.server, http.MethodPost, "/api/v1/exports/preview", string(draftBody))
	if recorder.Code != http.StatusOK {
		t.Fatalf("预览应 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	preview := decodeBody[struct {
		Content string `json:"content"`
	}](t, recorder)
	if strings.Contains(preview.Content, "美西-01") {
		t.Fatalf("YAML 不得包含未选中节点:\n%s", preview.Content)
	}
	if !strings.Contains(preview.Content, "香港-01") || !strings.Contains(preview.Content, "日本-01") {
		t.Fatalf("YAML 必须包含选中的真实节点:\n%s", preview.Content)
	}
	if strings.Contains(preview.Content, "lifecycle-pass") {
		t.Fatalf("默认导出必须写占位凭据，不得泄漏夹具密码:\n%s", preview.Content)
	}
	if !strings.Contains(preview.Content, "<YOUR_PASSWORD>") {
		t.Fatalf("默认导出应写占位凭据:\n%s", preview.Content)
	}
	recorder = jsonRequest(second.server, http.MethodPost, "/api/v1/exports", string(draftBody))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("生成配置应 201，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	created := decodeBody[struct {
		Record struct {
			ID        string `json:"id"`
			NodeCount int    `json:"nodeCount"`
		} `json:"record"`
	}](t, recorder)
	if created.Record.NodeCount != 2 {
		t.Fatalf("导出记录节点数应 2，实际 %+v", created.Record)
	}
	exportID := created.Record.ID

	// ── 阶段 H：空选择不造假成功 ──
	emptyBody := `{"draft":{"template":"minimal","nodeIds":[],"mixedPort":7890}}`
	recorder = jsonRequest(second.server, http.MethodPost, "/api/v1/exports/preview", emptyBody)
	if recorder.Code < 400 || recorder.Code >= 500 {
		t.Fatalf("空选择预览必须报错，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "proxies:") {
		t.Fatal("空选择不得生成示例 YAML")
	}
	recorder = jsonRequest(second.server, http.MethodPost, "/api/v1/exports", emptyBody)
	if recorder.Code < 400 || recorder.Code >= 500 {
		t.Fatalf("空选择导出必须报错，实际 %d：%s", recorder.Code, recorder.Body.String())
	}

	// ── 阶段 I：本地订阅服务只分发当前真实选中集合 ──
	// PUT /api/v1/exports/draft 的请求体是裸草稿对象（与 preview 的 {"draft":...} 包装不同）。
	draftDirect, _ := json.Marshal(map[string]any{
		"template":  "minimal",
		"nodeIds":   eligibleIDList,
		"mixedPort": 7890,
	})
	recorder = jsonRequest(second.server, http.MethodPut, "/api/v1/exports/draft", string(draftDirect))
	if recorder.Code != http.StatusOK {
		t.Fatalf("保存草稿应 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	recorder = jsonRequest(second.server, http.MethodPost, "/api/v1/distribution/start", `{"port":0}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("分发服务应启动，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	distStatus := decodeBody[struct {
		Running bool `json:"running"`
		Port    int  `json:"port"`
	}](t, recorder)
	if !distStatus.Running || distStatus.Port == 0 {
		t.Fatalf("分发服务状态不对: %+v", distStatus)
	}
	pullURL := "http://127.0.0.1:" + strconv.Itoa(distStatus.Port) + "/sub/test-token.yaml"
	pull, err := http.Get(pullURL)
	if err != nil {
		t.Fatalf("拉取订阅失败: %v", err)
	}
	defer pull.Body.Close()
	pullBody, _ := io.ReadAll(pull.Body)
	if pull.StatusCode != http.StatusOK {
		t.Fatalf("拉取应 200，实际 %d：%s", pull.StatusCode, pullBody)
	}
	if strings.Contains(string(pullBody), "美西-01") {
		t.Fatalf("订阅服务不得分发未选中节点:\n%s", pullBody)
	}
	if !strings.Contains(string(pullBody), "香港-01") || !strings.Contains(string(pullBody), "日本-01") {
		t.Fatalf("订阅服务必须分发选中的真实节点:\n%s", pullBody)
	}
	recorder = jsonRequest(second.server, http.MethodPost, "/api/v1/distribution/stop", `{}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("停止分发应 200，实际 %d", recorder.Code)
	}

	// ── 阶段 J：再次重启——runs 历史、导出历史、推荐回退全部读真实落库 ──
	if err := second.store.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}
	third := assembleLifecycleServer(t, dbPath, "美西-01")
	recorder = doRequest(third.server, http.MethodGet, "/api/v1/runs/"+job.ID, "127.0.0.1:8787", testToken)
	if restored := decodeBody[check.Job](t, recorder); restored.Status != check.StatusDone || len(restored.Results) != 3 {
		t.Fatalf("重启后任务历史应可读: %s/%d", restored.Status, len(restored.Results))
	}
	recorder = doRequest(third.server, http.MethodGet, "/api/v1/recommendations", "127.0.0.1:8787", testToken)
	afterRestart := decodeBody[struct {
		HasRun bool `json:"hasRun"`
		Report struct {
			RunID    string `json:"runId"`
			Eligible int    `json:"eligible"`
		} `json:"report"`
	}](t, recorder)
	if !afterRestart.HasRun || afterRestart.Report.RunID != job.ID || afterRestart.Report.Eligible != 2 {
		t.Fatalf("重启后推荐应回退到落库的真实任务: %+v", afterRestart)
	}
	recorder = doRequest(third.server, http.MethodGet, "/api/v1/exports/"+exportID, "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("重启后导出历史应可读，实际 %d", recorder.Code)
	}
	rebuilt := decodeBody[struct {
		Record struct {
			ResolvedNodeIDs []string `json:"resolvedNodeIds"`
		} `json:"record"`
	}](t, recorder)
	if len(rebuilt.Record.ResolvedNodeIDs) != 2 {
		t.Fatalf("重启后历史记录节点数应保持 2，实际 %v", rebuilt.Record.ResolvedNodeIDs)
	}
}

// recommendCandidateView 是推荐报告里候选的最小视图。
type recommendCandidateView struct {
	NodeID   string   `json:"nodeId"`
	NodeName string   `json:"nodeName"`
	Reasons  []string `json:"reasons"`
}

// lifecycleListNodes 拉取节点列表并断言总数。
func lifecycleListNodes(t *testing.T, server *Server, want int) []store.Node {
	t.Helper()
	recorder := doRequest(server, http.MethodGet, "/api/v1/nodes?limit=50", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("节点列表应 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	payload := decodeBody[struct {
		Items []store.Node `json:"items"`
		Total int          `json:"total"`
	}](t, recorder)
	if payload.Total != want || len(payload.Items) != want {
		t.Fatalf("节点数应 %d，实际 total=%d items=%d", want, payload.Total, len(payload.Items))
	}
	return payload.Items
}

// secondWaitDone 轮询任务直到终态 done。
func secondWaitDone(t *testing.T, server *Server, jobID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		recorder := doRequest(server, http.MethodGet, "/api/v1/runs/"+jobID, "127.0.0.1:8787", testToken)
		current := decodeBody[check.Job](t, recorder)
		switch current.Status {
		case check.StatusDone:
			return
		case check.StatusFailed, check.StatusCanceled:
			t.Fatalf("任务意外终止: %s (%s)", current.Status, current.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("检查任务没有在限时内完成")
}
