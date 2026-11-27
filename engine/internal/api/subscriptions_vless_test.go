package api

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"ipcheck/engine/internal/store"
)

// vless 生产导入 e2e 回归：粘贴/文件/URL 三入口共用 ParsePayload，这里用
// paste 入口验证完整链路（导入 → 落库 → 公开契约 → 重启持久化）。凭据全部
// 合成，绝不访问真实订阅或真实节点。

// vlessE2EContent 覆盖：VLESS WS+TLS、VLESS TCP+REALITY+Vision、
// 一条规范层不支持的 gRPC 组合（摘要可用、按字段+行号报告）。
const vlessE2EContent = `vless://11111111-2222-3333-4444-555555555555@ws.example.com:443` + `?encryption=none&security=tls&type=ws&sni=cdn.example.com&path=%2Fe2e-path&fp=chrome#WS-E2E
vless://22222222-3333-4444-5555-666666666666@reality.example.com:443?encryption=none&security=reality&type=tcp&sni=www.example.com&pbk=cHVibGljLWtleS1zeW50aGV0aWM&sid=0123abcd&flow=xtls-rprx-vision#REALITY-E2E
vless://33333333-4444-5555-6666-777777777777@grpc.example.com:443?encryption=none&security=tls&type=grpc&serviceName=SyntheticGrpcService#GRPC-E2E
`

const vlessWSFixture = "vless://11111111-2222-3333-4444-555555555555@ws.example.com:443" +
	"?encryption=none&security=tls&type=ws&sni=cdn.example.com&path=%2Fe2e-path&fp=chrome#WS-E2E"

const vlessRealityFixture = "vless://22222222-3333-4444-5555-666666666666@reality.example.com:443" +
	"?encryption=none&security=reality&type=tcp&sni=www.example.com&pbk=cHVibGljLWtleS1zeW50aGV0aWM&sid=0123abcd&flow=xtls-rprx-vision#REALITY-E2E"

const vlessYAMLContent = `proxies:
  - name: "WS-E2E"
    type: vless
    server: ws.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    tls: true
    servername: cdn.example.com
    network: ws
    ws-opts:
      path: /e2e-path
  - name: "REALITY-E2E"
    type: vless
    server: reality.example.com
    port: 443
    uuid: 22222222-3333-4444-5555-666666666666
    tls: true
    servername: www.example.com
    reality-opts:
      public-key: cHVibGljLWtleS1zeW50aGV0aWM
      short-id: "0123abcd"
    flow: xtls-rprx-vision
`

func TestImportVLESSFromPasteEndToEnd(t *testing.T) {
	server := newStoreServer(t, nil)
	body, _ := json.Marshal(map[string]string{"kind": "paste", "name": "VLESS 粘贴", "content": vlessE2EContent})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("导入应返回 201，实际 %d：%s", recorder.Code, recorder.Body.String())
	}

	var payload struct {
		Imported    int `json:"imported"`
		Skipped     int `json:"skipped"`
		SourceCount int `json:"sourceCount"`
		Issues      []struct {
			Line   int    `json:"line"`
			Field  string `json:"field"`
			Kind   string `json:"kind"`
			Reason string `json:"reason"`
		} `json:"issues"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	// 源条目账目（设计 §6）：gRPC 条目带字段级问题 → skipped，不算 imported。
	if payload.Imported != 2 || payload.Skipped != 1 || payload.SourceCount != 3 {
		t.Fatalf("账目应为 源3=导入2+跳过1，实际 imported=%d skipped=%d sourceCount=%d",
			payload.Imported, payload.Skipped, payload.SourceCount)
	}
	var grpcIssue *struct {
		Line   int    `json:"line"`
		Field  string `json:"field"`
		Kind   string `json:"kind"`
		Reason string `json:"reason"`
	}
	for index := range payload.Issues {
		if payload.Issues[index].Field == "type" {
			grpcIssue = &payload.Issues[index]
		}
	}
	if grpcIssue == nil {
		t.Fatalf("gRPC 组合应按字段 type 报告: %+v", payload.Issues)
	}
	if grpcIssue.Kind != "unsupported_field" || grpcIssue.Line != 3 {
		t.Fatalf("gRPC 问题应带类型与行号: %+v", *grpcIssue)
	}
	if strings.Contains(recorder.Body.String(), "SyntheticGrpcService") ||
		strings.Contains(recorder.Body.String(), "11111111-2222") {
		t.Fatalf("响应泄漏了参数值或凭据: %s", recorder.Body.String())
	}

	// 公开契约：vless 协议名 + canonical 状态，凭据只以 hasCredential 暴露。
	nodes := listNodesForTest(t, server)
	if len(nodes) != 3 {
		t.Fatalf("节点列表应有 3 条，实际 %d", len(nodes))
	}
	byName := map[string]store.Node{}
	for _, node := range nodes {
		byName[node.Name] = node
		if node.Protocol != "vless" {
			t.Fatalf("协议应为 vless: %+v", node)
		}
	}
	ws, ok := byName["WS-E2E"]
	if !ok {
		t.Fatal("缺少 WS 节点")
	}
	if ws.Transport != "ws" || !ws.TLS || !ws.HasCredential {
		t.Fatalf("WS 摘要不正确: %+v", ws)
	}
	if ws.ConfigState != store.ConfigStateCanonical || ws.RuntimeConfigVersion != 1 || ws.NeedsRefresh {
		t.Fatalf("WS 节点应为 canonical 且不要求刷新: %+v", ws)
	}
	grpcNode, ok := byName["GRPC-E2E"]
	if !ok {
		t.Fatal("缺少 gRPC 摘要节点")
	}
	if grpcNode.ConfigState != store.ConfigStateIncomplete || !grpcNode.NeedsRefresh {
		t.Fatalf("gRPC 节点应为 incomplete 且要求刷新: %+v", grpcNode)
	}
}

// URL 入口：订阅源返回 VLESS 内容（合成 http 服务），导入结果与粘贴一致。
func TestImportVLESSFromURL(t *testing.T) {
	fixture := newFixtureServer(t)
	server := newStoreServer(t, nil)
	body, _ := json.Marshal(map[string]string{"kind": "url", "name": "VLESS 订阅源", "url": fixture.URL + "/vless"})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("URL 导入应返回 201，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	nodes := listNodesForTest(t, server)
	if len(nodes) != 2 {
		t.Fatalf("URL 入口应导入 2 个 vless 节点，实际 %d", len(nodes))
	}
	for _, node := range nodes {
		if node.Protocol != "vless" || node.ConfigState != store.ConfigStateCanonical {
			t.Fatalf("URL 导入的 vless 节点应为 canonical: %+v", node)
		}
	}
}

// file 入口：本地 .txt 文本与 .yaml 内容都走同一解析契约（每个形态独立库）。
func TestImportVLESSFromFile(t *testing.T) {
	for name, content := range map[string]string{
		"txt":  vlessWSFixture + "\n" + vlessRealityFixture + "\n",
		"yaml": vlessYAMLContent,
	} {
		server := newStoreServer(t, nil)
		body, _ := json.Marshal(map[string]string{"kind": "file", "name": "VLESS " + name, "content": content})
		recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
		if recorder.Code != http.StatusCreated {
			t.Fatalf("file(%s) 导入应返回 201，实际 %d：%s", name, recorder.Code, recorder.Body.String())
		}
		nodes := listNodesForTest(t, server)
		if len(nodes) != 2 {
			t.Fatalf("file(%s) 应导入 2 个 vless 节点，实际 %d", name, len(nodes))
		}
		for _, node := range nodes {
			if node.Protocol != "vless" {
				t.Fatalf("file(%s) 协议应为 vless: %+v", name, node)
			}
		}
	}
}

// 导入 → 关库 → 重开：VLESS 规范配置（WS path/REALITY/Vision）随库持久化。
func TestImportVLESSPersistsAcrossRestart(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "vless-restart.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	server := newTestServer(t, func(opts *Options) { opts.Store = st })

	body, _ := json.Marshal(map[string]string{"kind": "paste", "content": vlessE2EContent})
	if rec := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body)); rec.Code != http.StatusCreated {
		t.Fatalf("导入失败: %d %s", rec.Code, rec.Body.String())
	}
	nodes := listNodesForTest(t, server)
	if len(nodes) != 3 {
		t.Fatalf("导入后应有 3 个节点，实际 %d", len(nodes))
	}
	ids := map[string]string{}
	for _, node := range nodes {
		ids[node.Name] = node.ID
	}
	// 重启 = 关闭旧库、按同一路径重新打开（与 main.go 接线一致）。
	if err := st.Close(); err != nil {
		t.Fatalf("关闭旧库失败: %v", err)
	}
	reopened, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })

	wsStored, err := reopened.NodeRuntimeConfig(ctx, ids["WS-E2E"])
	if err != nil {
		t.Fatalf("重启后读取 WS 节点规范配置失败: %v", err)
	}
	if wsStored.State != store.ConfigStateCanonical || wsStored.Version != 1 {
		t.Fatalf("重启后 WS 节点配置状态不正确: %+v", wsStored)
	}
	for _, expected := range []string{"/e2e-path", "cdn.example.com", "11111111-2222-3333-4444-555555555555"} {
		if !strings.Contains(string(wsStored.Payload), expected) {
			t.Fatalf("重启后规范配置缺少执行参数 %q: %s", expected, wsStored.Payload)
		}
	}
	realityStored, err := reopened.NodeRuntimeConfig(ctx, ids["REALITY-E2E"])
	if err != nil {
		t.Fatalf("重启后读取 REALITY 节点规范配置失败: %v", err)
	}
	if realityStored.State != store.ConfigStateCanonical {
		t.Fatalf("重启后 REALITY 节点配置状态不正确: %+v", realityStored)
	}
	for _, expected := range []string{"cHVibGljLWtleS1zeW50aGV0aWM", "0123abcd", "xtls-rprx-vision"} {
		if !strings.Contains(string(realityStored.Payload), expected) {
			t.Fatalf("重启后规范配置缺少 REALITY/Vision 参数 %q: %s", expected, realityStored.Payload)
		}
	}
	// 重启后公开节点列表仍在且状态一致。
	restarted := newTestServer(t, func(opts *Options) { opts.Store = reopened })
	afterRestart := listNodesForTest(t, restarted)
	if len(afterRestart) != 3 {
		t.Fatalf("重启后节点列表应有 3 条，实际 %d", len(afterRestart))
	}
	for _, node := range afterRestart {
		if node.Protocol != "vless" {
			t.Fatalf("重启后协议应为 vless: %+v", node)
		}
	}
}

// attempt 2 回归（e2e）：YAML 混合行为——servername-only（无 tls:true）应推导
// TLS 产出合法 canonical 并在重启后保留；显式 tls:false + servername 冲突应
// 落库 incomplete 要求刷新且按字段+行号报告，两层不出现明文/加密分叉。
func TestImportVLESSYAMLSNIInferenceMixedBehavior(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "vless-sni-inference.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	server := newTestServer(t, func(opts *Options) { opts.Store = st })

	content := `proxies:
  - name: "SNI-ONLY-CANONICAL"
    type: vless
    server: ws.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    network: ws
    ws-opts:
      path: /synthetic-path
    servername: cdn.example.com
  - name: "TLS-FALSE-CONFLICT"
    type: vless
    server: v.example.com
    port: 443
    uuid: 22222222-3333-4444-5555-666666666666
    tls: false
    servername: other.example.com
`
	body, _ := json.Marshal(map[string]string{"kind": "paste", "name": "SNI 推导", "content": content})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("导入应返回 201，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Imported    int `json:"imported"`
		Skipped     int `json:"skipped"`
		SourceCount int `json:"sourceCount"`
		Issues      []struct {
			Line  int    `json:"line"`
			Field string `json:"field"`
			Kind  string `json:"kind"`
		} `json:"issues"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	// 源条目账目：servername-only 完整导入；tls:false 冲突条目 skipped。
	if payload.Imported != 1 || payload.Skipped != 1 || payload.SourceCount != 2 {
		t.Fatalf("账目应为 源2=导入1+跳过1，实际 imported=%d skipped=%d sourceCount=%d",
			payload.Imported, payload.Skipped, payload.SourceCount)
	}
	conflictLine := 0
	for index, line := range strings.Split(content, "\n") {
		if strings.Contains(line, "tls: false") {
			conflictLine = index + 1
		}
	}
	var tlsIssue *struct {
		Line  int    `json:"line"`
		Field string `json:"field"`
		Kind  string `json:"kind"`
	}
	for index := range payload.Issues {
		if payload.Issues[index].Field == "tls" {
			tlsIssue = &payload.Issues[index]
		}
	}
	if tlsIssue == nil || tlsIssue.Kind != "conflicting_field" || tlsIssue.Line != conflictLine {
		t.Fatalf("tls:false + servername 应报 conflicting_field 且行号为 %d: %+v", conflictLine, payload.Issues)
	}
	if strings.Contains(recorder.Body.String(), "other.example.com") || strings.Contains(recorder.Body.String(), "cdn.example.com") {
		t.Fatalf("响应泄漏了 SNI 参数值: %s", recorder.Body.String())
	}

	nodes := listNodesForTest(t, server)
	if len(nodes) != 2 {
		t.Fatalf("应有 2 个节点，实际 %d", len(nodes))
	}
	byName := map[string]store.Node{}
	for _, node := range nodes {
		byName[node.Name] = node
	}
	canonical, ok := byName["SNI-ONLY-CANONICAL"]
	if !ok {
		t.Fatal("缺少 servername-only 节点")
	}
	if canonical.ConfigState != store.ConfigStateCanonical || canonical.RuntimeConfigVersion != 1 || canonical.NeedsRefresh {
		t.Fatalf("servername-only 节点应为 canonical: %+v", canonical)
	}
	conflict, ok := byName["TLS-FALSE-CONFLICT"]
	if !ok {
		t.Fatal("缺少 tls:false 冲突节点")
	}
	if conflict.ConfigState != store.ConfigStateIncomplete || !conflict.NeedsRefresh {
		t.Fatalf("声明矛盾节点应为 incomplete 且要求刷新: %+v", conflict)
	}
	if conflict.TLS {
		t.Fatal("声明矛盾节点的公开摘要应忠实显示 TLS=false")
	}

	// 重启持久化：servername-only 的 canonical TLS 推导结果（含 SNI）保留。
	if err := st.Close(); err != nil {
		t.Fatalf("关闭旧库失败: %v", err)
	}
	reopened, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	stored, err := reopened.NodeRuntimeConfig(ctx, canonical.ID)
	if err != nil {
		t.Fatalf("重启后读取规范配置失败: %v", err)
	}
	if stored.State != store.ConfigStateCanonical {
		t.Fatalf("重启后状态应为 canonical: %+v", stored)
	}
	payloadText := string(stored.Payload)
	for _, expected := range []string{"cdn.example.com", "/synthetic-path"} {
		if !strings.Contains(payloadText, expected) {
			t.Fatalf("重启后规范配置缺少 TLS/WS 参数 %q: %s", expected, payloadText)
		}
	}
}
