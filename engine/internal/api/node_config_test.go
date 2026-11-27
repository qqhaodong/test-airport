package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/store"
)

// syntheticHysteria2URI 是合成分享链接：sni / 证书摘要 / 端口跳跃 / obfs 全带，
// 用来验证「执行参数确实落库」，而密码是假值，只用于检查它不出现在响应里。
const syntheticHysteria2URI = "hysteria2://synthetic-pass-1@hy.example.com:443" +
	"?sni=hy.example.com&pinSHA256=ab12cd34&mport=20000-20100&obfs=salamander&obfs-password=synthetic-obfs-1#合成-HY"

func importSyntheticNodes(t *testing.T, server *Server, content string) {
	t.Helper()
	body, err := json.Marshal(map[string]string{"kind": "paste", "content": content})
	if err != nil {
		t.Fatalf("序列化导入请求失败: %v", err)
	}
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("导入失败: %d %s", recorder.Code, recorder.Body.String())
	}
}

func listNodesForTest(t *testing.T, server *Server) []store.Node {
	t.Helper()
	recorder := doJSON(server, http.MethodGet, "/api/v1/nodes", testToken, "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("节点列表失败: %d", recorder.Code)
	}
	var payload struct {
		Items []store.Node `json:"items"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析节点列表失败: %v", err)
	}
	return payload.Items
}

// TestImportPersistsRuntimeConfigWithoutExposingIt 覆盖验收第一、二条：
// 规范配置（含 SNI/证书摘要/端口跳跃/obfs）确实落库，但公共接口只给摘要，
// 密码与混淆密码不出现在响应里。
func TestImportPersistsRuntimeConfigWithoutExposingIt(t *testing.T) {
	server := newStoreServer(t, nil)
	importSyntheticNodes(t, server, syntheticHysteria2URI)

	nodes := listNodesForTest(t, server)
	if len(nodes) != 1 {
		t.Fatalf("应导入 1 个节点，实际 %d", len(nodes))
	}
	node := nodes[0]
	if node.Protocol != "hysteria2" {
		t.Fatalf("协议不正确: %+v", node)
	}
	if node.ConfigState != store.ConfigStateCanonical {
		t.Fatalf("导入的节点应带规范配置，实际状态 %q", node.ConfigState)
	}
	if node.RuntimeConfigVersion != 1 {
		t.Fatalf("规范配置版本应为 1，实际 %d", node.RuntimeConfigVersion)
	}
	if node.NeedsRefresh {
		t.Fatalf("有完整规范配置的节点不应要求刷新: %+v", node)
	}
	if node.ConfigChangedAt == nil {
		t.Fatal("首次导入应记录配置修订时刻")
	}

	// 响应里不能出现密码、混淆密码，也不能出现配置原文的字段名。
	raw := doJSON(server, http.MethodGet, "/api/v1/nodes", testToken, "")
	for _, secret := range []string{"synthetic-pass-1", "synthetic-obfs-1", "salamander"} {
		if strings.Contains(raw.Body.String(), secret) {
			t.Fatalf("节点列表泄漏规范配置内容 %q: %s", secret, raw.Body.String())
		}
	}
	detail := doJSON(server, http.MethodGet, "/api/v1/nodes/"+node.ID, testToken, "")
	if strings.Contains(detail.Body.String(), "synthetic-pass-1") {
		t.Fatalf("节点详情泄漏凭据: %s", detail.Body.String())
	}

	// 落库的原文必须是完整执行参数：SNI、证书摘要、端口跳跃都在。
	stored, err := server.store.NodeRuntimeConfig(context.Background(), node.ID)
	if err != nil {
		t.Fatalf("读取规范配置失败: %v", err)
	}
	payload := string(stored.Payload)
	for _, expected := range []string{"hy.example.com", "ab12cd34", "20000", "20100", "salamander", "synthetic-obfs-1"} {
		if !strings.Contains(payload, expected) {
			t.Fatalf("规范配置缺少执行参数 %q: %s", expected, payload)
		}
	}
}

// TestNodeWithoutCanonicalConfigIsMarkedForRefresh 覆盖验收第三条：
// 没有规范配置的节点必须显式说明「需刷新/重新导入」，不能冒充参数完整。
func TestNodeWithoutCanonicalConfigIsMarkedForRefresh(t *testing.T) {
	server := newStoreServer(t, nil)
	ctx := context.Background()
	sub, err := server.store.CreateSubscription(ctx, store.Subscription{Name: "旧订阅", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	// 模拟旧链路写入的节点：只有摘要字段，没有任何规范配置。
	if _, _, err := server.store.ReplaceNodes(ctx, sub.ID, []store.NodeRecord{
		{Name: "旧-VLESS", Protocol: "vless", Host: "legacy.example.com", Port: 443,
			Transport: "tcp", TLS: true, Credential: "synthetic-uuid", Fingerprint: "fp-legacy"},
	}); err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}

	nodes := listNodesForTest(t, server)
	if len(nodes) != 1 {
		t.Fatalf("应读到 1 个节点，实际 %d", len(nodes))
	}
	node := nodes[0]
	if node.ConfigState == store.ConfigStateCanonical {
		t.Fatalf("没有规范配置的节点不能标成参数完整: %+v", node)
	}
	if !node.NeedsRefresh {
		t.Fatalf("应显式要求刷新或重新导入: %+v", node)
	}
	if node.RefreshReason == "" {
		t.Fatal("应给出需刷新的原因说明")
	}
	if node.RuntimeConfigVersion != 0 {
		t.Fatalf("没有规范配置时版本必须为 0，实际 %d", node.RuntimeConfigVersion)
	}
	if node.ConfigChangedAt != nil {
		t.Fatalf("没有修订就不该有变更时刻: %v", node.ConfigChangedAt)
	}
}

// TestConfigRevisionChangeInvalidatesResultsAndRecommendations 覆盖验收第一条的
// 「参数修订缓存失效」：参数真的变了以后，跑在旧参数上的结果与推荐必须被显式
// 标成过期；新跑的一次检查则不应被标。
func TestConfigRevisionChangeInvalidatesResultsAndRecommendations(t *testing.T) {
	runner := check.NewRunner(okExecutor{latencyMS: 120})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = runner.Shutdown(ctx)
	})
	server := newStoreServer(t, func(options *Options) { options.Runs = runner })
	ctx := context.Background()
	sub, err := server.store.CreateSubscription(ctx, store.Subscription{Name: "s", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	configJSON := func(password string) []byte {
		return []byte(fmt.Sprintf(`{"version":1,"protocol":"hysteria2","server":{"host":"hy.example.com","port":443},`+
			`"tls":{"enabled":true,"serverName":"hy.example.com"},"transport":{"type":"quic"},`+
			`"hysteria2":{"password":%q}}`, password))
	}
	write := func(password, revision string) store.Node {
		t.Helper()
		if _, err := server.store.ReplaceNodesDetailed(ctx, sub.ID, []store.NodeRecord{{
			Name: "合成-HY", Protocol: "hysteria2", Host: "hy.example.com", Port: 443,
			Transport: "quic", TLS: true, Credential: password, Fingerprint: "fp-synthetic",
			RuntimeConfig: configJSON(password), RuntimeConfigVersion: 1, ConfigRevision: revision,
		}}); err != nil {
			t.Fatalf("写入节点失败: %v", err)
		}
		nodes := listNodesForTest(t, server)
		if len(nodes) != 1 {
			t.Fatalf("应读到 1 个节点，实际 %d", len(nodes))
		}
		return nodes[0]
	}

	node := write("synthetic-pass-1", "v1-rev-a")
	if node.ConfigState != store.ConfigStateCanonical {
		t.Fatalf("节点应带规范配置: %+v", node)
	}

	// 第一次检查：在现有参数下跑的，不应过期。
	firstRun := time.Now().UTC()
	if err := server.store.SaveCheckRun(ctx, store.CheckRun{
		ID: "run_first", Status: "done", CreatedAt: firstRun,
		Payload: []byte(fmt.Sprintf(`{"id":"run_first","status":"done","createdAt":%q,"startedAt":%q,`+
			`"finishedAt":%q,"total":1,"completed":1,`+
			`"results":[{"nodeId":%q,"nodeName":"合成-HY","protocol":"hysteria2","status":"unknown","durationMs":12}]}`,
			firstRun.Format(time.RFC3339Nano), firstRun.Format(time.RFC3339Nano), firstRun.Format(time.RFC3339Nano), node.ID)),
	}); err != nil {
		t.Fatalf("写入检查任务失败: %v", err)
	}
	if stale := latestResultsStale(t, server); len(stale) != 0 {
		t.Fatalf("参数没变时不应标记过期: %+v", stale)
	}

	// 参数真的变了：旧结果必须被标记，推荐也要显式失效。
	time.Sleep(2 * time.Millisecond)
	write("synthetic-pass-2", "v1-rev-b")
	stale := latestResultsStale(t, server)
	entry, ok := stale[node.ID]
	if !ok {
		t.Fatalf("修订变化后应标记该节点的结果过期: %+v", stale)
	}
	if entry["message"] != configStaleMessage {
		t.Fatalf("过期说明不正确: %+v", entry)
	}
	if entry["changedAt"] == "" {
		t.Fatalf("过期说明应带上变更时刻: %+v", entry)
	}

	recommendations := doJSON(server, http.MethodGet, "/api/v1/recommendations", testToken, "")
	if recommendations.Code != http.StatusOK {
		t.Fatalf("推荐接口失败: %d %s", recommendations.Code, recommendations.Body.String())
	}
	var recommendationPayload struct {
		HasRun      bool                   `json:"hasRun"`
		ConfigStale map[string]configStale `json:"configStale"`
	}
	if err := json.Unmarshal(recommendations.Body.Bytes(), &recommendationPayload); err != nil {
		t.Fatalf("解析推荐响应失败: %v", err)
	}
	if _, ok := recommendationPayload.ConfigStale[node.ID]; !ok {
		t.Fatalf("推荐缓存应显式失效: %+v", recommendationPayload.ConfigStale)
	}

	// 参数变化之后重新体检：新结果不应再被标记过期。
	secondRun := time.Now().UTC().Add(time.Second)
	if err := server.store.SaveCheckRun(ctx, store.CheckRun{
		ID: "run_second", Status: "done", CreatedAt: secondRun,
		Payload: []byte(fmt.Sprintf(`{"id":"run_second","status":"done","createdAt":%q,"startedAt":%q,`+
			`"finishedAt":%q,"total":1,"completed":1,`+
			`"results":[{"nodeId":%q,"nodeName":"合成-HY","protocol":"hysteria2","status":"unknown","durationMs":12}]}`,
			secondRun.Format(time.RFC3339Nano), secondRun.Format(time.RFC3339Nano), secondRun.Format(time.RFC3339Nano), node.ID)),
	}); err != nil {
		t.Fatalf("写入第二次检查失败: %v", err)
	}
	if stale := latestResultsStale(t, server); len(stale) != 0 {
		t.Fatalf("新参数下跑出来的结果不应标记过期: %+v", stale)
	}
}

// latestResultsStale 读取 /nodes/latest-results 并返回 configStale 段。
func latestResultsStale(t *testing.T, server *Server) map[string]map[string]string {
	t.Helper()
	recorder := doRequest(server, http.MethodGet, "/api/v1/nodes/latest-results", testHost, testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("latest-results 失败: %d %s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Results     map[string]json.RawMessage   `json:"results"`
		ConfigStale map[string]map[string]string `json:"configStale"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析 latest-results 失败: %v", err)
	}
	if payload.ConfigStale == nil {
		t.Fatal("响应必须带 configStale 段（空对象表示没有过期结果）")
	}
	return payload.ConfigStale
}
