package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/store"
)

/* ------------------------------------------------------------------ *
 * M2：刷新差集对下游的一致性
 *
 * 订阅刷新后，被上游下线的节点必须同时从「节点列表 / 新检查 / 导出」里消失，
 * 而**历史报告**仍然可读——历史上真的检查过它，不能因为节点被删就把报告也弄丢。
 * 刷新失败则整体回滚，节点表保持刷新前的样子。
 * ------------------------------------------------------------------ */

const refreshDiffNodeOne = "ss://YWVzLTI1Ni1nY206cGFzcw==@one.example.com:8388#%E8%8A%82%E7%82%B9%E4%B8%80"
const refreshDiffNodeTwo = "ss://YWVzLTI1Ni1nY206cGFzcw==@two.example.com:8388#%E8%8A%82%E7%82%B9%E4%BA%8C"

// refreshSource 是一个可切换内容的本地订阅源（不访问外网）。
type refreshSource struct {
	server  *httptest.Server
	payload string
	status  int
}

func newRefreshSource(t *testing.T, payload string) *refreshSource {
	t.Helper()
	source := &refreshSource{payload: payload, status: http.StatusOK}
	source.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if source.status != http.StatusOK {
			http.Error(w, "boom", source.status)
			return
		}
		_, _ = w.Write([]byte(source.payload))
	}))
	t.Cleanup(source.server.Close)
	return source
}

func (s *refreshSource) set(payload string) { s.payload = payload }

func (s *refreshSource) fail(status int) { s.status = status }

func refreshDiffServer(t *testing.T, st *store.Store, source string, executor check.Executor) *Server {
	t.Helper()
	return newTestServer(t, func(options *Options) {
		options.Store = st
		options.Runs = check.NewRunner(executor)
		options.NodeRefs = func(ctx context.Context, ids []string) ([]check.NodeRef, error) {
			refs, err := st.NodeRefs(ctx, ids)
			if err != nil {
				return nil, err
			}
			out := make([]check.NodeRef, 0, len(refs))
			for _, ref := range refs {
				out = append(out, check.NodeRef{ID: ref.ID, Name: ref.Name, Protocol: ref.Protocol, Host: ref.Host, Port: ref.Port})
			}
			return out, nil
		}
		_ = source
	})
}

func listNodeHosts(t *testing.T, server *Server) []string {
	t.Helper()
	recorder := doRequestWithBody(server, http.MethodGet, "/api/v1/nodes", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("读取节点列表应 200，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Items []struct {
			Host string `json:"host"`
			ID   string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析节点列表失败: %v", err)
	}
	hosts := make([]string, 0, len(payload.Items))
	for _, item := range payload.Items {
		hosts = append(hosts, item.Host)
	}
	return hosts
}

// TestRefreshDropsVanishedNodesFromChecksAndExport：上游删掉节点后，刷新要把它们
// 从节点列表与新检查里去掉，导出也不再包含；响应如实给出 removed。
func TestRefreshDropsVanishedNodesFromChecksAndExport(t *testing.T) {
	ctx := context.Background()
	st := openSettingsStore(t)
	source := newRefreshSource(t, refreshDiffNodeOne+"\n"+refreshDiffNodeTwo)
	executor := &recordingExecutor{}
	server := refreshDiffServer(t, st, source.server.URL, executor)

	created := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions", `{"name":"差集","kind":"url","url":"`+source.server.URL+`"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("创建订阅应 201，实际 %d：%s", created.Code, created.Body.String())
	}
	var sub struct {
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &sub); err != nil {
		t.Fatalf("解析订阅失败: %v", err)
	}

	first := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions/"+sub.Subscription.ID+"/refresh", `{}`)
	if first.Code != http.StatusOK {
		t.Fatalf("首次刷新应 200，实际 %d：%s", first.Code, first.Body.String())
	}
	if hosts := listNodeHosts(t, server); len(hosts) != 2 {
		t.Fatalf("首次刷新后应有 2 个节点，实际 %v", hosts)
	}
	before, err := st.ListAllNodesForSubscription(ctx, sub.Subscription.ID)
	if err != nil {
		t.Fatalf("读取节点失败: %v", err)
	}
	draftIDs := make([]string, 0, len(before))
	for _, node := range before {
		draftIDs = append(draftIDs, node.ID)
	}

	// 上游只留下 one：two 必须消失。
	source.set(refreshDiffNodeOne)
	second := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions/"+sub.Subscription.ID+"/refresh", `{}`)
	if second.Code != http.StatusOK {
		t.Fatalf("二次刷新应 200，实际 %d：%s", second.Code, second.Body.String())
	}
	var refreshed struct {
		Removed      int                `json:"removed"`
		Subscription store.Subscription `json:"subscription"`
		Imported     int                `json:"imported"`
	}
	if err := json.Unmarshal(second.Body.Bytes(), &refreshed); err != nil {
		t.Fatalf("解析刷新响应失败: %v", err)
	}
	if refreshed.Removed != 1 {
		t.Fatalf("应如实报告移除了 1 个节点，实际 %d（响应 %s）", refreshed.Removed, second.Body.String())
	}
	if refreshed.Subscription.NodeCount != 1 {
		t.Fatalf("订阅节点数应变成 1，实际 %d", refreshed.Subscription.NodeCount)
	}
	hosts := listNodeHosts(t, server)
	if len(hosts) != 1 || hosts[0] != "one.example.com" {
		t.Fatalf("节点列表应只剩 one，实际 %v", hosts)
	}

	// 新检查只看得到 1 个节点（范围=全部）。
	run := doRequestWithBody(server, http.MethodPost, "/api/v1/runs", `{}`)
	if run.Code != http.StatusCreated && run.Code != http.StatusAccepted && run.Code != http.StatusOK {
		t.Fatalf("新建检查应成功，实际 %d：%s", run.Code, run.Body.String())
	}
	var job check.Job
	if err := json.Unmarshal(run.Body.Bytes(), &job); err != nil {
		t.Fatalf("解析检查任务失败: %v", err)
	}
	if job.Total != 1 {
		t.Fatalf("新检查应只包含 1 个节点（被移除的不再进入），实际 %d", job.Total)
	}

	// 导出：用刷新前的草稿（含已移除节点）再预览，内容里不应再出现 it。
	body, err := json.Marshal(map[string]any{
		"draft": map[string]any{
			"template": "minimal", "placeholder": true, "nodeIds": draftIDs,
		},
	})
	if err != nil {
		t.Fatalf("构造预览请求失败: %v", err)
	}
	preview := doRequestWithBody(server, http.MethodPost, "/api/v1/exports/preview", string(body))
	if preview.Code != http.StatusOK {
		t.Fatalf("预览应 200，实际 %d：%s", preview.Code, preview.Body.String())
	}
	if strings.Contains(preview.Body.String(), "two.example.com") {
		t.Fatalf("导出不应包含已被移除的节点：%s", preview.Body.String())
	}
	_ = time.Now
}

// TestFailedRefreshLeavesNodesAndHistoryIntact：刷新失败（上游 500）必须整体回滚，
// 节点表保持原样；此前落库的历史报告仍然可以读，包含已被删节点的结论也不丢。
func TestFailedRefreshLeavesNodesAndHistoryIntact(t *testing.T) {
	ctx := context.Background()
	st := openSettingsStore(t)
	source := newRefreshSource(t, refreshDiffNodeOne+"\n"+refreshDiffNodeTwo)
	server := refreshDiffServer(t, st, source.server.URL, &recordingExecutor{})

	created := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions", `{"name":"回滚","kind":"url","url":"`+source.server.URL+`"}`)
	if created.Code != http.StatusCreated {
		t.Fatalf("创建订阅应 201，实际 %d：%s", created.Code, created.Body.String())
	}
	var sub struct {
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &sub); err != nil {
		t.Fatalf("解析订阅失败: %v", err)
	}
	if got := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions/"+sub.Subscription.ID+"/refresh", `{}`); got.Code != http.StatusOK {
		t.Fatalf("首次刷新应 200，实际 %d：%s", got.Code, got.Body.String())
	}
	nodes, err := st.ListAllNodesForSubscription(ctx, sub.Subscription.ID)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("应有 2 个节点，实际 %d（err=%v）", len(nodes), err)
	}

	// 先落一条真实的历史报告（载荷自带结果，不依赖节点表）。
	payload, err := json.Marshal(check.Job{
		ID: "run-history", Status: check.StatusDone,
		CreatedAt: time.Now(), Total: 2, Completed: 2,
		Results: []check.NodeResult{
			{NodeID: nodes[0].ID, NodeName: nodes[0].Name, Status: "ok"},
			{NodeID: nodes[1].ID, NodeName: nodes[1].Name, Status: "ok"},
		},
	})
	if err != nil {
		t.Fatalf("构造历史报告失败: %v", err)
	}
	if err := st.SaveCheckRun(ctx, store.CheckRun{
		ID: "run-history", Status: string(check.StatusDone), CreatedAt: time.Now(), Payload: payload,
	}); err != nil {
		t.Fatalf("落库历史报告失败: %v", err)
	}

	// 上游故障：刷新必须失败且不改动节点表。
	source.fail(http.StatusInternalServerError)
	failed := doRequestWithBody(server, http.MethodPost, "/api/v1/subscriptions/"+sub.Subscription.ID+"/refresh", `{}`)
	if failed.Code == http.StatusOK {
		t.Fatalf("上游故障时刷新不能报成功：%s", failed.Body.String())
	}
	if hosts := listNodeHosts(t, server); len(hosts) != 2 {
		t.Fatalf("刷新失败后节点表必须保持 2 条，实际 %v", hosts)
	}

	// 历史报告仍可访问。
	report := doRequestWithBody(server, http.MethodGet, "/api/v1/runs/run-history", "")
	if report.Code != http.StatusOK {
		t.Fatalf("历史报告应仍可读，实际 %d：%s", report.Code, report.Body.String())
	}
}
