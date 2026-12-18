package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestDualUAProfileImport 双 UA 内容形态回归：同一 URL 按 User-Agent 返回不同形态，
// 两种形态都能成功导入，节点数与协议分布正确，Config 完整，无 unsupported。
func TestDualUAProfileImport(t *testing.T) {
	// 创建 fixture：根据 User-Agent 返回不同内容
	fixture := newDualUAFixture(t)
	server := newStoreServer(t, nil)

	// 测试 Clash YAML 形态
	t.Run("ClashYAML", func(t *testing.T) {
		body, _ := json.Marshal(map[string]string{
			"kind":           "url",
			"name":           "双UA测试-Clash",
			"url":            fixture.URL + "/dual",
			"requestProfile": "clash",
		})
		recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
		if recorder.Code != http.StatusCreated {
			t.Fatalf("Clash 形态导入失败：%d %s", recorder.Code, recorder.Body.String())
		}

		var payload importResponse
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
			t.Fatalf("解析响应失败: %v", err)
		}

		// 断言：sourceCount = 3 (1 vless + 1 trojan + 1 vless)
		if payload.SourceCount != 3 {
			t.Errorf("Clash 形态 sourceCount 应为 3，实际 %d", payload.SourceCount)
		}
		// 断言：imported = sourceCount (无重复)
		if payload.Imported != 3 {
			t.Errorf("Clash 形态 imported 应为 3，实际 %d", payload.Imported)
		}
		// 断言：duplicated = 0
		if payload.Duplicated != 0 {
			t.Errorf("Clash 形态 duplicated 应为 0，实际 %d", payload.Duplicated)
		}
		// 断言：无 unsupported issue
		for _, issue := range payload.Issues {
			if issue.Kind == "unsupported" {
				t.Errorf("Clash 形态不应有 unsupported issue: %+v", issue)
			}
		}
		// 断言：协议分布正确 (2 vless + 1 trojan)
		if payload.SourceKinds["vless"] != 2 {
			t.Errorf("Clash 形态 vless 应为 2，实际 %d", payload.SourceKinds["vless"])
		}
		if payload.SourceKinds["trojan"] != 1 {
			t.Errorf("Clash 形态 trojan 应为 1，实际 %d", payload.SourceKinds["trojan"])
		}
		// 断言：所有节点都有配置 (RuntimeConfigVersion > 0 且 ConfigState = canonical)
		canonicalCount := 0
		for _, node := range payload.Nodes {
			if node.RuntimeConfigVersion > 0 && node.ConfigState == "canonical" {
				canonicalCount++
			}
		}
		if canonicalCount != payload.SourceCount {
			t.Errorf("Clash 形态 canonical 配置应等于 sourceCount，实际 %d != %d", canonicalCount, payload.SourceCount)
		}
	})

	// 测试 Generic 形态
	t.Run("GenericURI", func(t *testing.T) {
		body, _ := json.Marshal(map[string]string{
			"kind":           "url",
			"name":           "双UA测试-Generic",
			"url":            fixture.URL + "/dual",
			"requestProfile": "generic",
		})
		recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
		if recorder.Code != http.StatusCreated {
			t.Fatalf("Generic 形态导入失败：%d %s", recorder.Code, recorder.Body.String())
		}

		var payload importResponse
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
			t.Fatalf("解析响应失败: %v", err)
		}

		// 断言：sourceCount = 3 (2 vless + 1 hysteria2)
		if payload.SourceCount != 3 {
			t.Errorf("Generic 形态 sourceCount 应为 3，实际 %d", payload.SourceCount)
		}
		// 断言：imported = sourceCount (无重复)
		if payload.Imported != 3 {
			t.Errorf("Generic 形态 imported 应为 3，实际 %d", payload.Imported)
		}
		// 断言：duplicated = 0
		if payload.Duplicated != 0 {
			t.Errorf("Generic 形态 duplicated 应为 0，实际 %d", payload.Duplicated)
		}
		// 断言：无 unsupported issue
		for _, issue := range payload.Issues {
			if issue.Kind == "unsupported" {
				t.Errorf("Generic 形态不应有 unsupported issue: %+v", issue)
			}
		}
		// 断言：协议分布正确 (2 vless + 1 hysteria2)
		if payload.SourceKinds["vless"] != 2 {
			t.Errorf("Generic 形态 vless 应为 2，实际 %d", payload.SourceKinds["vless"])
		}
		if payload.SourceKinds["hysteria2"] != 1 {
			t.Errorf("Generic 形态 hysteria2 应为 1，实际 %d", payload.SourceKinds["hysteria2"])
		}
		// 断言：所有节点都有配置 (RuntimeConfigVersion > 0 且 ConfigState = canonical)
		canonicalCount := 0
		for _, node := range payload.Nodes {
			if node.RuntimeConfigVersion > 0 && node.ConfigState == "canonical" {
				canonicalCount++
			}
		}
		if canonicalCount != payload.SourceCount {
			t.Errorf("Generic 形态 canonical 配置应等于 sourceCount，实际 %d != %d", canonicalCount, payload.SourceCount)
		}
		// 注：UDP 和 path 的详细验证需要访问 NodeRuntimeConfig 表，这里只验证配置完整性
	})

	// 刷新测试：验证账目封闭
	t.Run("RefreshAccounting", func(t *testing.T) {
		// 获取第一个订阅（Clash 形态）
		subs, err := server.store.ListSubscriptions(context.Background())
		if err != nil || len(subs) == 0 {
			t.Fatalf("获取订阅失败: %v", err)
		}
		subID := subs[0].ID

		// 刷新订阅
		recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions/"+subID+"/refresh", testToken, "")
		if recorder.Code != http.StatusOK {
			t.Fatalf("刷新订阅失败：%d %s", recorder.Code, recorder.Body.String())
		}

		var payload struct {
			Imported   int `json:"imported"`
			Duplicated int `json:"duplicated"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
			t.Fatalf("解析刷新响应失败: %v", err)
		}

		// 断言：刷新后 imported = 0, duplicated = 3 (账目封闭)
		if payload.Imported != 0 {
			t.Errorf("刷新后 imported 应为 0，实际 %d", payload.Imported)
		}
		if payload.Duplicated != 3 {
			t.Errorf("刷新后 duplicated 应为 3，实际 %d", payload.Duplicated)
		}
	})
}

// newDualUAFixture 创建根据 User-Agent 返回不同内容的 fixture server。
func newDualUAFixture(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/dual", func(w http.ResponseWriter, r *http.Request) {
		ua := r.Header.Get("User-Agent")
		// User-Agent 包含 "clash" 或 "Clash" → 返回 Clash YAML
		if strings.Contains(strings.ToLower(ua), "clash") {
			_, _ = io.WriteString(w, clashYAMLFixture())
		} else {
			// 其他 UA → 返回 base64 编码的 URI 列表
			_, _ = io.WriteString(w, base64.StdEncoding.EncodeToString([]byte(genericURIFixture())))
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

// clashYAMLFixture 返回 Clash YAML 格式的订阅内容。
// 包含：1 vless (ws, udp: true) + 1 trojan (udp: true) + 1 vless (REALITY, udp: true)
func clashYAMLFixture() string {
	return `proxies:
  - name: "VLESS-WS-01"
    type: vless
    server: ws.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    udp: true
    tls: true
    servername: cdn.example.com
    network: ws
    ws-opts:
      path: /ray-path-1
      headers:
        Host: ws.example.com
  - name: "Trojan-UDP-02"
    type: trojan
    server: trojan.example.com
    port: 443
    password: "trojan-pass-dual-ua"
    udp: true
    sni: trojan.example.com
  - name: "VLESS-REALITY-03"
    type: vless
    server: reality.example.com
    port: 443
    uuid: 22222222-3333-4444-5555-666666666666
    udp: true
    tls: true
    flow: xtls-rprx-vision
    servername: www.example.com
    network: tcp
    reality-opts:
      public-key: cHVibGljLWtleS1zeW50aGV0aWM
      short-id: "0123abcd"
`
}

// genericURIFixture 返回 Generic URI 格式的订阅内容。
// 包含：2 vless (不同 ws path, udp=1) + 1 hysteria2
func genericURIFixture() string {
	lines := []string{
		// VLESS URI 1: ws path=/ray-path-a, 包含兼容字段 headerType=none&quicSecurity=none&serviceName=&pcs=&udp=1
		"vless://33333333-4444-5555-6666-777777777777@generic.example.com:443?encryption=none&security=tls&type=ws&sni=cdn.example.com&path=%2Fray-path-a&host=generic.example.com&headerType=none&quicSecurity=none&serviceName=&pcs=&udp=1#VLESS-Generic-A",
		// VLESS URI 2: ws path=/ray-path-b, 相同 host:port 但不同 path
		"vless://33333333-4444-5555-6666-777777777777@generic.example.com:443?encryption=none&security=tls&type=ws&sni=cdn.example.com&path=%2Fray-path-b&host=generic.example.com&headerType=none&quicSecurity=none&serviceName=&pcs=&udp=1#VLESS-Generic-B",
		// Hysteria2 URI
		"hysteria2://hy2-pass-generic@hy2.example.com:8443?sni=hy2.example.com#HY2-Generic",
	}
	return strings.Join(lines, "\n")
}
