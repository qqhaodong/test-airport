package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/store"
)

const testHost = "127.0.0.1:8787"

func newStoreServer(t *testing.T, mutate func(*Options)) *Server {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	s, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return newTestServer(t, func(opts *Options) {
		opts.Store = s
		if mutate != nil {
			mutate(opts)
		}
	})
}

func doJSON(server *Server, method, path, token, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Host = testHost
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, request)
	return recorder
}

func fixtureSubscription() string {
	lines := []string{
		"ss://" + base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:sub-pass-1")) + "@hk.example.com:8388#HK",
		"trojan://sub-pass-2@jp.example.com:443?sni=jp.example.com#JP",
		"broken-line",
	}
	return strings.Join(lines, "\n")
}

func newFixtureServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, fixtureSubscription())
	})
	mux.HandleFunc("/base64", func(w http.ResponseWriter, _ *http.Request) {
		raw := "ss://" + base64.StdEncoding.EncodeToString([]byte("aes-128-gcm:b64-pass")) + "@b64.example.com:9000#B64"
		_, _ = io.WriteString(w, base64.StdEncoding.EncodeToString([]byte(raw)))
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(500 * time.Millisecond):
		case <-r.Context().Done():
		}
		_, _ = io.WriteString(w, "")
	})
	mux.HandleFunc("/error", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	mux.HandleFunc("/needs-token", func(w http.ResponseWriter, r *http.Request) {
		// 只有带正确令牌才返回订阅：用来证明 refresh 用的是落库原文而不是脱敏串
		if r.URL.RawQuery != "%70rivate-key=good%2Btoken" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, fixtureSubscription())
	})
	mux.HandleFunc("/clash", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "proxies:\n  - name: a\n    type: ss\n")
	})
	mux.HandleFunc("/vless", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, strings.Join([]string{
			"vless://11111111-2222-3333-4444-555555555555@ws.example.com:443?encryption=none&security=tls&type=ws&sni=cdn.example.com&path=%2Furl-entry&fp=chrome#WS-URL",
			"vless://22222222-3333-4444-5555-666666666666@reality.example.com:443?encryption=none&security=reality&type=tcp&sni=www.example.com&pbk=cHVibGljLWtleS1zeW50aGV0aWM&sid=0123abcd&flow=xtls-rprx-vision#REALITY-URL",
		}, "\n"))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func TestImportFromPasteStoresNodesAndReportsIssues(t *testing.T) {
	server := newStoreServer(t, nil)
	body, _ := json.Marshal(map[string]string{
		"kind": "paste", "name": "粘贴订阅", "content": fixtureSubscription(),
	})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("期望 201，实际 %d：%s", recorder.Code, recorder.Body.String())
	}

	var payload struct {
		Subscription store.Subscription `json:"subscription"`
		Imported     int                `json:"imported"`
		Duplicated   int                `json:"duplicated"`
		Issues       []struct {
			Kind string `json:"kind"`
		} `json:"issues"`
		Nodes []store.Node `json:"nodes"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if payload.Imported != 2 || payload.Duplicated != 0 {
		t.Fatalf("导入计数不正确: %+v", payload)
	}
	if len(payload.Issues) != 1 || payload.Issues[0].Kind != "malformed" {
		t.Fatalf("应报告 1 条畸形行: %+v", payload.Issues)
	}
	if payload.Subscription.NodeCount != 2 {
		t.Fatalf("订阅节点数应为 2，实际 %d", payload.Subscription.NodeCount)
	}
	if len(payload.Nodes) != 2 {
		t.Fatalf("应返回 2 个节点，实际 %d", len(payload.Nodes))
	}
}

func TestImportFromURLSuccess(t *testing.T) {
	fixture := newFixtureServer(t)
	server := newStoreServer(t, nil)
	body, _ := json.Marshal(map[string]string{"kind": "url", "url": fixture.URL + "/ok"})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("URL 导入失败：%d %s", recorder.Code, recorder.Body.String())
	}

	var payload struct {
		Imported int               `json:"imported"`
		Source   map[string]string `json:"source"`
	}
	_ = json.Unmarshal(recorder.Body.Bytes(), &payload)
	if payload.Imported != 2 {
		t.Fatalf("应导入 2 个节点，实际 %d", payload.Imported)
	}
	if payload.Source["kind"] != "url" {
		t.Fatalf("来源类型不正确: %+v", payload.Source)
	}
}

func TestImportFromURLTimeoutAndNon200(t *testing.T) {
	fixture := newFixtureServer(t)
	server := newStoreServer(t, func(opts *Options) {
		opts.SubscriptionTimeout = 80 * time.Millisecond
	})

	slowBody, _ := json.Marshal(map[string]string{"kind": "url", "url": fixture.URL + "/slow"})
	slow := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(slowBody))
	// 表11 三类错误：超时单列 504 + SUB_FETCH_TIMEOUT，界面据此给「重试/改用本地文件」。
	if slow.Code != http.StatusGatewayTimeout {
		t.Fatalf("超时应返回 504，实际 %d：%s", slow.Code, slow.Body.String())
	}
	if !strings.Contains(slow.Body.String(), "SUB_FETCH_TIMEOUT") || !strings.Contains(slow.Body.String(), "超时") {
		t.Fatalf("超时错误应可读并带分类码: %s", slow.Body.String())
	}

	errorBody, _ := json.Marshal(map[string]string{"kind": "url", "url": fixture.URL + "/error"})
	non200 := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(errorBody))
	if non200.Code != http.StatusBadGateway {
		t.Fatalf("非 200 应返回 502，实际 %d", non200.Code)
	}
	if !strings.Contains(non200.Body.String(), "SUB_FETCH_STATUS") || !strings.Contains(non200.Body.String(), "HTTP 500") {
		t.Fatalf("非 200 错误应带分类码与状态码: %s", non200.Body.String())
	}
}

// 回归（Task 10 attempt4，独立验收失败根因）：默认客户端的 http.Client.Timeout
// 与 reqCtx（SubscriptionTimeout）是两个独立计时器。完整门禁负载下
// client.Timeout 可能先触发，此时 reqCtx.Err() 还不是 DeadlineExceeded——
// 超时分类若只看 reqCtx，就会把 client 层超时误分类为 network（502
// FETCH_FAILED「网络不可达或地址无效」），而表11 口径要求超时单列 504。
// 用注入客户端把 client.Timeout（20ms）压到远小于订阅超时（5s），确定性
// 复现「client 层先超时」的时序，不依赖机器负载运气（-count=100 稳定）。
func TestImportTimeoutClassifiedWhenClientTimeoutFiresFirst(t *testing.T) {
	fixture := newFixtureServer(t)
	server := newStoreServer(t, func(opts *Options) {
		opts.SubscriptionTimeout = 5 * time.Second
		opts.SubscriptionClient = &http.Client{
			Timeout:   20 * time.Millisecond,
			Transport: &http.Transport{Proxy: nil},
		}
	})

	body, _ := json.Marshal(map[string]string{"kind": "url", "url": fixture.URL + "/slow"})
	rec := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("client.Timeout 先触发也应分类为超时 504，实际 %d：%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "SUB_FETCH_TIMEOUT") || !strings.Contains(rec.Body.String(), "超时") {
		t.Fatalf("client 层超时应带 SUB_FETCH_TIMEOUT 与可读文案: %s", rec.Body.String())
	}
}

func TestImportRejectsMalformedAndUnsupported(t *testing.T) {
	server := newStoreServer(t, nil)

	malformedBody, _ := json.Marshal(map[string]string{"kind": "paste", "content": "这不是任何链接"})
	malformed := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(malformedBody))
	if malformed.Code != http.StatusUnprocessableEntity {
		t.Fatalf("畸形内容应返回 422，实际 %d：%s", malformed.Code, malformed.Body.String())
	}

	// Clash YAML 自 Task 2 起是一等输入：字段不全的条目逐条报问题，不整份拒绝。
	clashBody, _ := json.Marshal(map[string]string{"kind": "paste", "content": "proxies:\n  - type: ss\n"})
	clash := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(clashBody))
	if clash.Code != http.StatusUnprocessableEntity {
		t.Fatalf("没有任何可用节点的 YAML 应返回 422，实际 %d：%s", clash.Code, clash.Body.String())
	}
	if !strings.Contains(clash.Body.String(), "issues") {
		t.Fatalf("应带回逐条问题（含行号）: %s", clash.Body.String())
	}

	emptyBody, _ := json.Marshal(map[string]string{"kind": "paste", "content": "   "})
	empty := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(emptyBody))
	if empty.Code != http.StatusBadRequest {
		t.Fatalf("空内容应返回 400，实际 %d", empty.Code)
	}

	badKind, _ := json.Marshal(map[string]string{"kind": "clipboard", "content": "x"})
	kind := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(badKind))
	if kind.Code != http.StatusBadRequest {
		t.Fatalf("未知导入方式应返回 400，实际 %d", kind.Code)
	}
}

// 合成 Clash YAML：1 个受支持 ss + 1 个暂不支持 vless，凭据为假值。
const apiClashFixture = `proxies:
  - name: "香港-01"
    type: ss
    server: hk.example.com
    port: 8388
    cipher: aes-256-gcm
    password: "api-ss-secret"
  - name: "美西-02"
    type: ssr
    server: us.example.com
    port: 443
    cipher: aes-256-cfb
    password: "api-ssr-secret"
`

func TestImportClashYAMLFromPasteAndFile(t *testing.T) {
	server := newStoreServer(t, nil)
	unsupportedLine := 0
	for index, line := range strings.Split(apiClashFixture, "\n") {
		if strings.Contains(line, "美西-02") {
			unsupportedLine = index + 1
		}
	}
	if unsupportedLine == 0 {
		t.Fatal("夹具缺少不支持项")
	}

	for _, kind := range []string{"paste", "file"} {
		body, _ := json.Marshal(map[string]string{"kind": kind, "name": "本地 YAML", "content": apiClashFixture})
		recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
		if recorder.Code != http.StatusCreated {
			t.Fatalf("%s 导入 Clash YAML 应返回 201，实际 %d：%s", kind, recorder.Code, recorder.Body.String())
		}
		var payload struct {
			Imported int `json:"imported"`
			Issues   []struct {
				Line   int    `json:"line"`
				Kind   string `json:"kind"`
				Reason string `json:"reason"`
			} `json:"issues"`
			Source map[string]string `json:"source"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
			t.Fatalf("解析响应失败: %v", err)
		}
		if payload.Imported != 1 {
			t.Fatalf("%s 应导入 1 个受支持节点，实际 %d", kind, payload.Imported)
		}
		if len(payload.Issues) != 1 {
			t.Fatalf("%s 应报告 1 条不支持项，实际 %+v", kind, payload.Issues)
		}
		if payload.Issues[0].Kind != "unsupported_protocol" || payload.Issues[0].Line != unsupportedLine {
			t.Fatalf("%s 不支持项应带行号 %d: %+v", kind, unsupportedLine, payload.Issues[0])
		}
		if payload.Source["kind"] != kind {
			t.Fatalf("来源类型应为 %s，实际 %+v", kind, payload.Source)
		}
		if strings.Contains(recorder.Body.String(), "api-ss-secret") {
			t.Fatalf("%s 响应泄漏了节点凭据: %s", kind, recorder.Body.String())
		}
	}
}

func TestImportClashYAMLAllUnsupportedListsProtocols(t *testing.T) {
	server := newStoreServer(t, nil)
	content := `proxies:
  - name: "a"
    type: tuic
    server: t.example.com
    port: 443
    uuid: 22222222-2222-2222-2222-222222222222
    password: "api-tuic-secret"
  - name: "b"
    type: ssr
    server: s.example.com
    port: 443
    cipher: aes-256-cfb
    password: "api-ssr-secret"
`
	body, _ := json.Marshal(map[string]string{"kind": "paste", "content": content})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("全部协议不支持时应返回 422，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	bodyText := recorder.Body.String()
	if !strings.Contains(bodyText, "unsupported_protocol") {
		t.Fatalf("应给出 unsupported_protocol: %s", bodyText)
	}
	if !strings.Contains(bodyText, "tuic") || !strings.Contains(bodyText, "ssr") {
		t.Fatalf("应列出不支持的协议: %s", bodyText)
	}
	if strings.Contains(bodyText, "api-tuic-secret") || strings.Contains(bodyText, "api-ssr-secret") {
		t.Fatalf("响应泄漏了凭据: %s", bodyText)
	}
}

func TestImportClashYAMLDamagedIsLocatedAndSafe(t *testing.T) {
	server := newStoreServer(t, nil)
	content := "proxies:\n  - name: \"x\"\n    type: ss\n   server: nope.example.com\n    password: \"api-broken-secret\"\n"
	body, _ := json.Marshal(map[string]string{"kind": "paste", "content": content})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("损坏 YAML 应返回 422，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	bodyText := recorder.Body.String()
	if !strings.Contains(bodyText, "行") {
		t.Fatalf("错误应带行号提示: %s", bodyText)
	}
	if strings.Contains(bodyText, "api-broken-secret") {
		t.Fatalf("错误响应泄漏了凭据: %s", bodyText)
	}
}

func TestImportURLRejectsEmbeddedCredentials(t *testing.T) {
	server := newStoreServer(t, nil)
	body, _ := json.Marshal(map[string]string{"kind": "url", "url": "https://user:pass@example.com/sub"})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("内嵌凭据应被拒绝，实际 %d", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "内嵌凭据") {
		t.Fatalf("应说明拒绝原因: %s", recorder.Body.String())
	}

	for _, raw := range []string{"file:///etc/passwd", "ftp://example.com/x", "not-a-url"} {
		payload, _ := json.Marshal(map[string]string{"kind": "url", "url": raw})
		rec := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(payload))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s 应被拒绝，实际 %d", raw, rec.Code)
		}
	}
}

func TestResponsesNeverLeakNodeCredentials(t *testing.T) {
	fixture := newFixtureServer(t)
	server := newStoreServer(t, nil)
	body, _ := json.Marshal(map[string]string{"kind": "url", "url": fixture.URL + "/ok"})
	if rec := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body)); rec.Code != http.StatusCreated {
		t.Fatalf("导入失败: %d", rec.Code)
	}

	nodes := doJSON(server, http.MethodGet, "/api/v1/nodes", testToken, "")
	if nodes.Code != http.StatusOK {
		t.Fatalf("节点列表失败: %d", nodes.Code)
	}
	for _, secret := range []string{"sub-pass-1", "sub-pass-2", "aes-256-gcm:sub-pass-1"} {
		if strings.Contains(nodes.Body.String(), secret) {
			t.Fatalf("节点列表泄漏凭据 %q: %s", secret, nodes.Body.String())
		}
	}

	subscriptions := doJSON(server, http.MethodGet, "/api/v1/subscriptions", testToken, "")
	if strings.Contains(subscriptions.Body.String(), "sub-pass") {
		t.Fatalf("订阅列表泄漏凭据: %s", subscriptions.Body.String())
	}
}

func TestNodesFilterAndDetail(t *testing.T) {
	server := newStoreServer(t, nil)
	body, _ := json.Marshal(map[string]string{"kind": "paste", "content": fixtureSubscription()})
	if rec := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body)); rec.Code != http.StatusCreated {
		t.Fatalf("导入失败: %d", rec.Code)
	}

	all := doJSON(server, http.MethodGet, "/api/v1/nodes", testToken, "")
	var list struct {
		Items   []store.Node `json:"items"`
		Total   int          `json:"total"`
		Matched int          `json:"matched"`
	}
	if err := json.Unmarshal(all.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析节点列表失败: %v", err)
	}
	if list.Total != 2 || len(list.Items) != 2 {
		t.Fatalf("节点数量不正确: %+v", list)
	}
	if !list.Items[0].HasCredential {
		t.Fatalf("节点应标记存在凭据: %+v", list.Items[0])
	}

	filtered := doJSON(server, http.MethodGet, "/api/v1/nodes?protocol=trojan", testToken, "")
	var filteredList struct {
		Items []store.Node `json:"items"`
	}
	_ = json.Unmarshal(filtered.Body.Bytes(), &filteredList)
	if len(filteredList.Items) != 1 || filteredList.Items[0].Protocol != "trojan" {
		t.Fatalf("协议筛选不正确: %+v", filteredList.Items)
	}

	detail := doJSON(server, http.MethodGet, "/api/v1/nodes/"+list.Items[0].ID, testToken, "")
	if detail.Code != http.StatusOK {
		t.Fatalf("节点详情失败: %d", detail.Code)
	}
	missing := doJSON(server, http.MethodGet, "/api/v1/nodes/node_missing", testToken, "")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("不存在节点应 404，实际 %d", missing.Code)
	}
}

func TestSubscriptionLifecycleEndpoints(t *testing.T) {
	server := newStoreServer(t, nil)
	body, _ := json.Marshal(map[string]string{"kind": "paste", "name": "原名", "content": fixtureSubscription()})
	created := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
	var payload struct {
		Subscription store.Subscription `json:"subscription"`
	}
	_ = json.Unmarshal(created.Body.Bytes(), &payload)
	id := payload.Subscription.ID

	renamed := doJSON(server, http.MethodPatch, "/api/v1/subscriptions/"+id, testToken, `{"name":"新名字"}`)
	if renamed.Code != http.StatusOK || !strings.Contains(renamed.Body.String(), "新名字") {
		t.Fatalf("改名失败: %d %s", renamed.Code, renamed.Body.String())
	}

	emptyName := doJSON(server, http.MethodPatch, "/api/v1/subscriptions/"+id, testToken, `{"name":"  "}`)
	if emptyName.Code != http.StatusBadRequest {
		t.Fatalf("空名称应 400，实际 %d", emptyName.Code)
	}

	refresh := doJSON(server, http.MethodPost, "/api/v1/subscriptions/"+id+"/refresh", testToken, "")
	if refresh.Code != http.StatusConflict {
		t.Fatalf("粘贴来源刷新应返回 409，实际 %d", refresh.Code)
	}

	deleted := doJSON(server, http.MethodDelete, "/api/v1/subscriptions/"+id, testToken, "")
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("删除应 204，实际 %d", deleted.Code)
	}
	after := doJSON(server, http.MethodGet, "/api/v1/subscriptions/"+id, testToken, "")
	if after.Code != http.StatusNotFound {
		t.Fatalf("删除后应 404，实际 %d", after.Code)
	}
}

func TestSubscriptionsRequireAuthAndStore(t *testing.T) {
	server := newStoreServer(t, nil)
	if rec := doJSON(server, http.MethodGet, "/api/v1/subscriptions", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("无令牌应 401，实际 %d", rec.Code)
	}
	if rec := doJSON(server, http.MethodGet, "/api/v1/nodes", "wrong-token", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("错误令牌应 401，实际 %d", rec.Code)
	}

	withoutStore := newTestServer(t, nil)
	rec := doJSON(withoutStore, http.MethodGet, "/api/v1/subscriptions", testToken, "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("无数据库应 503，实际 %d", rec.Code)
	}
}

func TestMetaCountsReflectStoredData(t *testing.T) {
	server := newStoreServer(t, nil)
	body, _ := json.Marshal(map[string]string{"kind": "paste", "content": fixtureSubscription()})
	if rec := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body)); rec.Code != http.StatusCreated {
		t.Fatalf("导入失败: %d", rec.Code)
	}
	meta := doJSON(server, http.MethodGet, "/api/v1/meta", testToken, "")
	if meta.Code != http.StatusOK {
		t.Fatalf("meta 失败: %d", meta.Code)
	}
	var payload struct {
		Capabilities struct {
			Subscriptions bool `json:"subscriptions"`
			Checks        bool `json:"checks"`
		} `json:"capabilities"`
		Counts struct {
			Subscriptions int `json:"subscriptions"`
			Nodes         int `json:"nodes"`
		} `json:"counts"`
	}
	if err := json.Unmarshal(meta.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析 meta 失败: %v", err)
	}
	if !payload.Capabilities.Subscriptions || payload.Capabilities.Checks {
		t.Fatalf("能力标记不正确: %+v", payload.Capabilities)
	}
	if payload.Counts.Subscriptions != 1 || payload.Counts.Nodes != 2 {
		t.Fatalf("计数应为 1 订阅 / 2 节点，实际 %+v", payload.Counts)
	}
}

func TestSanitizeURLRedactsWithLiteralStars(t *testing.T) {
	parsed, err := url.Parse("https://example.com/sub?token=abc123&key=k2&region=hk#frag")
	if err != nil {
		t.Fatalf("解析 URL 失败: %v", err)
	}
	got := sanitizeURL(parsed)
	if strings.Contains(got, "abc123") || strings.Contains(got, "k2") {
		t.Fatalf("敏感字段未被脱敏: %s", got)
	}
	// url.Values.Encode 会把 * 转义成 %2A，展示与落盘必须是字面 ***
	if strings.Contains(got, "%2A") {
		t.Fatalf("占位符被二次转义: %s", got)
	}
	if strings.Contains(got, "?") {
		t.Fatalf("展示地址不应保留查询串: %s", got)
	}
	for _, secret := range []string{"token", "key", "region", "abc123", "k2", "hk"} {
		if strings.Contains(got, secret) {
			t.Fatalf("脱敏 URL 泄露了查询内容 %q: %s", secret, got)
		}
	}
	if !strings.Contains(got, "/***") || strings.Contains(got, "/sub") {
		t.Fatalf("路径应整体替换为 /***: %s", got)
	}
	if strings.Contains(got, "#") {
		t.Fatalf("片段应被丢弃: %s", got)
	}
}

func TestSanitizeURLHidesEncodedQueryNamesAndMalformedParts(t *testing.T) {
	cases := map[string]string{
		"https://example.com?credential-name=private-value&%61ccess_token=encoded-secret": "https://example.com/***",
		"https://example.com/?%ZZ=malformed-secret":                                       "https://example.com/***",
		"https://example.com?key-only":                                                    "https://example.com/***",
		"https://example.com#private-fragment":                                            "https://example.com/***",
		"https://example.com/":                                                            "https://example.com/",
		"https://example.com/%2F":                                                         "https://example.com/***",
		"https://example.com/%ZZ?credential-name=private-value":                           "",
		"opaque:private-path?credential-name=private-value":                               "",
	}
	for raw, want := range cases {
		if got := sanitizeDisplayURL(raw); got != want {
			t.Errorf("合成 URL %q 脱敏为 %q，期望 %q", raw, got, want)
		}
	}
}

func TestSubscriptionResponsesAreSanitizedButRefreshKeepsOriginalQuery(t *testing.T) {
	fixture := newFixtureServer(t)
	server := newStoreServer(t, nil)

	body, _ := json.Marshal(map[string]string{
		"kind": "url",
		"url":  fixture.URL + "/needs-token?%70rivate-key=good%2Btoken",
	})
	created := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
	if created.Code != http.StatusCreated {
		t.Fatalf("导入应成功，实际 %d：%s", created.Code, created.Body.String())
	}
	if strings.Contains(created.Body.String(), "good+token") || strings.Contains(created.Body.String(), "private-key") {
		t.Fatalf("导入响应泄漏了令牌：%s", created.Body.String())
	}
	var payload struct {
		Subscription struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		} `json:"subscription"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析导入响应失败: %v", err)
	}
	if strings.Contains(payload.Subscription.URL, "?") || strings.Contains(payload.Subscription.URL, "private-key") {
		t.Fatalf("响应里的查询名和值都应脱敏：%s", payload.Subscription.URL)
	}

	list := doJSON(server, http.MethodGet, "/api/v1/subscriptions", testToken, "")
	if list.Code != http.StatusOK || strings.Contains(list.Body.String(), "good+token") || strings.Contains(list.Body.String(), "private-key") {
		t.Fatalf("订阅列表泄漏了令牌：%s", list.Body.String())
	}
	if !strings.Contains(list.Body.String(), fixture.URL+"/***") || strings.Contains(list.Body.String(), "?") {
		t.Fatalf("订阅列表应展示脱敏地址：%s", list.Body.String())
	}

	// 落库保留原始地址：刷新必须仍能带令牌成功，否则带 token 的订阅永远刷不动
	refreshed := doJSON(server, http.MethodPost, "/api/v1/subscriptions/"+payload.Subscription.ID+"/refresh", testToken, "")
	if refreshed.Code != http.StatusOK {
		t.Fatalf("刷新应成功，实际 %d：%s", refreshed.Code, refreshed.Body.String())
	}
	if strings.Contains(refreshed.Body.String(), "good+token") || strings.Contains(refreshed.Body.String(), "private-key") {
		t.Fatalf("刷新响应泄漏了查询参数名或令牌：%s", refreshed.Body.String())
	}
	if strings.Contains(refreshed.Body.String(), "?") {
		t.Fatalf("刷新响应不应回显查询串：%s", refreshed.Body.String())
	}
	var refreshPayload struct {
		Imported   int `json:"imported"`
		Duplicated int `json:"duplicated"`
	}
	if err := json.Unmarshal(refreshed.Body.Bytes(), &refreshPayload); err != nil {
		t.Fatalf("解析刷新响应失败: %v", err)
	}
	if refreshPayload.Imported != 0 || refreshPayload.Duplicated != 2 {
		t.Fatalf("刷新应去重为 0/2，实际 %+v", refreshPayload)
	}
}

func TestSubscriptionSourceURLAndSanitizedResponses(t *testing.T) {
	fixture := newFixtureServer(t)
	server := newStoreServer(t, nil)

	rawURL := fixture.URL + "/ok?session-name=private-session&%74oken=private-token&region=hk#frag"
	createBody, _ := json.Marshal(map[string]string{"kind": "url", "name": "敏感订阅", "url": rawURL})
	created := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(createBody))
	if created.Code != http.StatusCreated {
		t.Fatalf("导入应成功，实际 %d：%s", created.Code, created.Body.String())
	}
	var createdPayload struct {
		Subscription struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		} `json:"subscription"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &createdPayload); err != nil {
		t.Fatalf("解析导入响应失败: %v", err)
	}
	id := createdPayload.Subscription.ID
	if id == "" {
		t.Fatal("导入响应缺少订阅 id")
	}

	sensitive := []string{"session-name", "private-session", "%74oken", "token", "private-token", "region=", "frag"}
	assertSanitized := func(recorder *httptest.ResponseRecorder, label string) {
		t.Helper()
		for _, secret := range sensitive {
			if strings.Contains(recorder.Body.String(), secret) {
				t.Fatalf("%s 泄漏敏感片段 %q：%s", label, secret, recorder.Body.String())
			}
		}
		if !strings.Contains(recorder.Body.String(), "/***") {
			t.Fatalf("%s 应把路径脱敏为 /***：%s", label, recorder.Body.String())
		}
		if strings.Contains(recorder.Body.String(), "?") {
			t.Fatalf("%s 不应回显查询串：%s", label, recorder.Body.String())
		}
	}

	assertSanitized(created, "导入响应")
	list := doJSON(server, http.MethodGet, "/api/v1/subscriptions", testToken, "")
	assertSanitized(list, "订阅列表")
	detail := doJSON(server, http.MethodGet, "/api/v1/subscriptions/"+id, testToken, "")
	assertSanitized(detail, "订阅详情")

	patchBody, _ := json.Marshal(map[string]string{"name": "改名后"})
	edited := doJSON(server, http.MethodPatch, "/api/v1/subscriptions/"+id, testToken, string(patchBody))
	if edited.Code != http.StatusOK {
		t.Fatalf("编辑订阅应成功，实际 %d：%s", edited.Code, edited.Body.String())
	}
	assertSanitized(edited, "编辑响应")

	// 显式复制是唯一明文出口：返回库里的原始地址，供「复制订阅地址」使用。
	sourcePath := "/api/v1/subscriptions/" + id + "/source-url"
	unauthorized := doJSON(server, http.MethodGet, sourcePath, "", "")
	if unauthorized.Code != http.StatusUnauthorized || strings.Contains(unauthorized.Body.String(), "private-token") {
		t.Fatal("未认证的复制请求不能读取订阅原地址")
	}
	source := doJSON(server, http.MethodGet, sourcePath, testToken, "")
	if source.Code != http.StatusOK {
		t.Fatalf("source-url 应成功，实际 %d：%s", source.Code, source.Body.String())
	}
	var sourcePayload struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(source.Body.Bytes(), &sourcePayload); err != nil {
		t.Fatalf("解析 source-url 响应失败: %v", err)
	}
	if sourcePayload.URL != rawURL {
		t.Fatalf("source-url 应返回原始地址，实际 %q 期望 %q", sourcePayload.URL, rawURL)
	}
	if source.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("复制响应必须禁止缓存")
	}

	// 粘贴/文件导入没有可复制的订阅地址。
	pasteBody, _ := json.Marshal(map[string]string{"kind": "paste", "name": "粘贴订阅", "content": fixtureSubscription()})
	pasteCreated := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(pasteBody))
	if pasteCreated.Code != http.StatusCreated {
		t.Fatalf("粘贴导入应成功，实际 %d：%s", pasteCreated.Code, pasteCreated.Body.String())
	}
	var pastePayload struct {
		Subscription struct {
			ID string `json:"id"`
		} `json:"subscription"`
	}
	if err := json.Unmarshal(pasteCreated.Body.Bytes(), &pastePayload); err != nil {
		t.Fatalf("解析粘贴导入响应失败: %v", err)
	}
	pasteSource := doJSON(server, http.MethodGet, "/api/v1/subscriptions/"+pastePayload.Subscription.ID+"/source-url", testToken, "")
	if pasteSource.Code != http.StatusBadRequest || !strings.Contains(pasteSource.Body.String(), "NO_SOURCE_URL") {
		t.Fatalf("粘贴订阅的 source-url 应 400/NO_SOURCE_URL，实际 %d：%s", pasteSource.Code, pasteSource.Body.String())
	}

	// 旧脏数据可能带 userinfo；常规响应仍必须脱敏，source-url 才能取回原文。
	dirty, err := server.store.CreateSubscription(context.Background(), store.Subscription{
		Kind:    "url",
		URL:     "https://dirty-user:dirty-pass@example.com/dirty-path?token=dirty-token&x=dirty-query#dirty-frag",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("写入脏订阅失败: %v", err)
	}
	dirtySecrets := []string{"dirty-user", "dirty-pass", "dirty-path", "token", "dirty-token", "x=", "dirty-query", "dirty-frag"}
	assertNoDirty := func(recorder *httptest.ResponseRecorder, label string) {
		t.Helper()
		for _, secret := range dirtySecrets {
			if strings.Contains(recorder.Body.String(), secret) {
				t.Fatalf("%s 泄漏脏数据 %q：%s", label, secret, recorder.Body.String())
			}
		}
	}
	dirtyList := doJSON(server, http.MethodGet, "/api/v1/subscriptions", testToken, "")
	assertNoDirty(dirtyList, "含脏数据的订阅列表")
	dirtyDetail := doJSON(server, http.MethodGet, "/api/v1/subscriptions/"+dirty.ID, testToken, "")
	assertNoDirty(dirtyDetail, "含脏数据的订阅详情")
	dirtySource := doJSON(server, http.MethodGet, "/api/v1/subscriptions/"+dirty.ID+"/source-url", testToken, "")
	if dirtySource.Code != http.StatusOK {
		t.Fatalf("脏订阅 source-url 应成功，实际 %d：%s", dirtySource.Code, dirtySource.Body.String())
	}
	var dirtySourcePayload struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(dirtySource.Body.Bytes(), &dirtySourcePayload); err != nil {
		t.Fatalf("解析脏订阅 source-url 失败: %v", err)
	}
	if dirtySourcePayload.URL != "https://dirty-user:dirty-pass@example.com/dirty-path?token=dirty-token&x=dirty-query#dirty-frag" {
		t.Fatalf("脏订阅 source-url 应返回库中原文，实际 %q", dirtySourcePayload.URL)
	}

	// 只读降级不挡读取：复制入口仍可用。
	server.SetReadonly("kernel_invalid", "内核校验未通过")
	readonlySource := doJSON(server, http.MethodGet, "/api/v1/subscriptions/"+id+"/source-url", testToken, "")
	if readonlySource.Code != http.StatusOK {
		t.Fatalf("只读态 source-url 仍应可读，实际 %d：%s", readonlySource.Code, readonlySource.Body.String())
	}
}
