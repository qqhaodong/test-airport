package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"ipcheck/engine/internal/store"
)

// 阶段 A 行为回归（api 层）：请求配置三路径一致、system 无桥接显式不可用、
// 响应视图与诊断脱敏。全部使用回环合成夹具，不连接任何真实订阅地址。

// profileSource 是记录 UA 的合成订阅源（回环）。
type profileSource struct {
	server *httptest.Server
	mu     sync.Mutex
	ua     string
}

func newProfileSource(t *testing.T) *profileSource {
	t.Helper()
	source := &profileSource{}
	source.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		source.mu.Lock()
		source.ua = r.Header.Get("User-Agent")
		source.mu.Unlock()
		w.Header().Set("Content-Type", "text/html") // 设计 §6：Content-Type 不否决有效正文
		_, _ = w.Write([]byte("proxies:\n  - name: 香港-01\n    type: ss\n    server: 127.0.0.1\n    port: 18301\n    cipher: aes-256-gcm\n    password: \"synthetic-pass\"\n"))
	}))
	t.Cleanup(source.server.Close)
	return source
}

func (s *profileSource) lastUA() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ua
}

func importWithURL(t *testing.T, server *Server, url, networkMode string) map[string]any {
	t.Helper()
	body := `{"kind":"url","name":"兼容订阅","url":"` + url + `"`
	if networkMode != "" {
		body += `,"networkMode":"` + networkMode + `"`
	}
	body += `}`
	recorder := postJSON(server, "/api/v1/subscriptions", body, testToken)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("URL 导入应 201，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析导入响应失败: %v", err)
	}
	return payload
}

func subscriptionIDFrom(t *testing.T, payload map[string]any) string {
	t.Helper()
	subscription, ok := payload["subscription"].(map[string]any)
	if !ok {
		t.Fatal("导入响应缺少 subscription")
	}
	id, _ := subscription["id"].(string)
	if id == "" {
		t.Fatal("subscription.id 为空")
	}
	return id
}

func TestImportSavesRequestProfileAndRefreshReusesIt(t *testing.T) {
	source := newProfileSource(t)
	server := newStoreServer(t, nil)

	// 导入时显式 custom UA：源站应看到该 UA；配置随订阅落库。
	payload := importWithURL(t, server, source.server.URL, "")
	_ = payload
	if source.lastUA() != "IPCheck/0.1.0 clash.meta" {
		t.Fatalf("默认 clash UA 应生效，实际 %q", source.lastUA())
	}

	// PATCH 改为 custom UA（需同时把请求配置切到 custom：clash/generic 模式
	// 不使用自定义 UA，Normalize 会清掉它——这是设计语义而非缺陷）。
	id := subscriptionIDFrom(t, payload)
	patchRecorder := doJSON(server, "PATCH", "/api/v1/subscriptions/"+id, testToken,
		`{"requestProfile":"custom","customUA":"SyntheticUA/9.9"}`)
	if patchRecorder.Code != http.StatusOK {
		t.Fatalf("PATCH 请求配置应 200，实际 %d：%s", patchRecorder.Code, patchRecorder.Body.String())
	}
	var updated map[string]any
	_ = json.Unmarshal(patchRecorder.Body.Bytes(), &updated)
	if updated["customUA"] != "SyntheticUA/9.9" {
		t.Fatalf("编辑响应应回带 customUA: %+v", updated)
	}

	// 手动刷新：源站看到的 UA 必须是刚保存的 custom UA（三路径一致）。
	refreshRecorder := postJSON(server, "/api/v1/subscriptions/"+id+"/refresh", `{}`, testToken)
	if refreshRecorder.Code != http.StatusOK {
		t.Fatalf("刷新应 200，实际 %d：%s", refreshRecorder.Code, refreshRecorder.Body.String())
	}
	if source.lastUA() != "SyntheticUA/9.9" {
		t.Fatalf("手动刷新应使用已保存的 custom UA，实际 %q", source.lastUA())
	}
}

func TestImportDirectModeAndRefreshKeepsSameMode(t *testing.T) {
	source := newProfileSource(t)
	server := newStoreServer(t, nil)

	payload := importWithURL(t, server, source.server.URL, "direct")
	_ = payload
	id := subscriptionIDFrom(t, payload)

	// 刷新沿用保存的 direct 模式（诊断应如实记录 networkMode）。
	refreshRecorder := postJSON(server, "/api/v1/subscriptions/"+id+"/refresh", `{}`, testToken)
	if refreshRecorder.Code != http.StatusOK {
		t.Fatalf("刷新应 200，实际 %d：%s", refreshRecorder.Code, refreshRecorder.Body.String())
	}
	var refreshPayload map[string]any
	if err := json.Unmarshal(refreshRecorder.Body.Bytes(), &refreshPayload); err != nil {
		t.Fatalf("解析刷新响应失败: %v", err)
	}
	diag, ok := refreshPayload["diagnostics"].(map[string]any)
	if !ok || diag["networkMode"] != "direct" {
		t.Fatalf("刷新诊断应记录 direct 模式: %+v", refreshPayload["diagnostics"])
	}
}

func TestSystemModeWithoutBridgeIsExplicitAtAPI(t *testing.T) {
	source := newProfileSource(t)
	server := newStoreServer(t, func(options *Options) {
		options.ProxyResolver = nil // 外部引擎/无桥接模式
	})

	// system（默认）：显式 503 SUB_NETWORK_CAPABILITY_UNAVAILABLE，不静默降级。
	recorder := postJSON(server, "/api/v1/subscriptions",
		`{"kind":"url","name":"s","url":"`+source.server.URL+`"}`, testToken)
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("无桥接 system 导入应 503，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "SUB_NETWORK_CAPABILITY_UNAVAILABLE") {
		t.Fatalf("应返回显式错误码: %s", recorder.Body.String())
	}

	// 显式 direct 仍可工作。
	payload := importWithURL(t, server, source.server.URL, "direct")
	if subscriptionIDFrom(t, payload) == "" {
		t.Fatal("direct 导入应成功")
	}
}

func TestSubscriptionViewExposesProfile(t *testing.T) {
	source := newProfileSource(t)
	server := newStoreServer(t, nil)
	payload := importWithURL(t, server, source.server.URL, "")
	id := subscriptionIDFrom(t, payload)

	recorder := doRequest(server, http.MethodGet, "/api/v1/subscriptions/"+id, "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("订阅详情应 200，实际 %d", recorder.Code)
	}
	var detail map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &detail); err != nil {
		t.Fatalf("解析详情失败: %v", err)
	}
	if detail["networkMode"] != "system" || detail["requestProfile"] != "clash" {
		t.Fatalf("详情应回带已保存请求配置: %+v", detail)
	}

	listRecorder := doRequest(server, http.MethodGet, "/api/v1/subscriptions", "127.0.0.1:8787", testToken)
	var list struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	if err := json.Unmarshal(listRecorder.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析列表失败: %v", err)
	}
	if list.Total != 1 || list.Items[0]["networkMode"] != "system" {
		t.Fatalf("列表应回带请求配置: %+v", list.Items)
	}
}

func TestImportDiagnosticsAreSanitized(t *testing.T) {
	source := newProfileSource(t)
	server := newStoreServer(t, nil)
	payload := importWithURL(t, server, source.server.URL, "direct")

	diag, ok := payload["diagnostics"].(map[string]any)
	if !ok {
		t.Fatal("导入响应应带诊断")
	}
	serialized, _ := json.Marshal(diag)
	if strings.Contains(string(serialized), "synthetic-pass") {
		t.Fatalf("诊断不得包含节点凭据: %s", serialized)
	}
	if strings.Contains(string(serialized), source.server.URL) {
		t.Fatalf("诊断不得包含完整订阅地址: %s", serialized)
	}
}

// TestPatchMissingSubscriptionDoesNotWriteProfile 回归（Qoder 建议项）：
// 不存在的订阅 id 不能先落一条孤立 subscription_profile:<id> 再返回 404；
// 写入顺序必须是「确认订阅存在 → 校验归一 → 保存请求配置」。
func TestPatchMissingSubscriptionDoesNotWriteProfile(t *testing.T) {
	server := newStoreServer(t, nil)
	const missingID = "sub_does_not_exist_profile"

	recorder := doJSON(server, "PATCH", "/api/v1/subscriptions/"+missingID, testToken,
		`{"requestProfile":"custom","customUA":"SyntheticUA/9.9"}`)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("不存在的订阅应 404，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	if _, err := server.store.GetSetting(context.Background(), subscriptionProfileKey(missingID)); !errors.Is(err, store.ErrSettingNotFound) {
		t.Fatalf("404 不得留下孤立请求配置（subscription_profile:%s），实际 err=%v", missingID, err)
	}
}

// TestPasteFileSubscriptionViewOmitsRequestProfile 验证 paste/file 类型的订阅视图
// 省略 requestProfile/networkMode/customUA 字段（omitempty），因为它们没有网络请求。
func TestPasteFileSubscriptionViewOmitsRequestProfile(t *testing.T) {
	server := newStoreServer(t, nil)

	// 导入 paste 类型订阅
	pasteBodyBytes, _ := json.Marshal(map[string]string{
		"kind":    "paste",
		"name":    "粘贴订阅",
		"content": fixtureSubscription(),
	})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(pasteBodyBytes))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("paste 导入应 201，实际 %d：%s", recorder.Code, recorder.Body.String())
	}

	// 验证导入响应中 subscription 不含 requestProfile/networkMode/customUA
	var importPayload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &importPayload); err != nil {
		t.Fatalf("解析导入响应失败: %v", err)
	}
	subscription := importPayload["subscription"].(map[string]any)
	if _, ok := subscription["requestProfile"]; ok {
		t.Fatalf("paste 导入响应不应包含 requestProfile: %+v", subscription)
	}
	if _, ok := subscription["networkMode"]; ok {
		t.Fatalf("paste 导入响应不应包含 networkMode: %+v", subscription)
	}
	if _, ok := subscription["customUA"]; ok {
		t.Fatalf("paste 导入响应不应包含 customUA: %+v", subscription)
	}

	// 导入 file 类型订阅
	fileBodyBytes, _ := json.Marshal(map[string]string{
		"kind":    "file",
		"name":    "文件订阅",
		"content": fixtureSubscription(),
	})
	recorder = doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(fileBodyBytes))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("file 导入应 201，实际 %d：%s", recorder.Code, recorder.Body.String())
	}

	var filePayload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &filePayload); err != nil {
		t.Fatalf("解析 file 导入响应失败: %v", err)
	}
	fileSubscription := filePayload["subscription"].(map[string]any)
	if _, ok := fileSubscription["requestProfile"]; ok {
		t.Fatalf("file 导入响应不应包含 requestProfile: %+v", fileSubscription)
	}
	if _, ok := fileSubscription["networkMode"]; ok {
		t.Fatalf("file 导入响应不应包含 networkMode: %+v", fileSubscription)
	}
	if _, ok := fileSubscription["customUA"]; ok {
		t.Fatalf("file 导入响应不应包含 customUA: %+v", fileSubscription)
	}

	// 验证列表接口：paste/file 订阅不含请求配置字段，url 订阅包含
	listRecorder := doRequest(server, http.MethodGet, "/api/v1/subscriptions", "127.0.0.1:8787", testToken)
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(listRecorder.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析列表失败: %v", err)
	}

	for _, item := range list.Items {
		kind := item["kind"].(string)
		if kind == "paste" || kind == "file" {
			if _, ok := item["requestProfile"]; ok {
				t.Fatalf("%s 订阅列表项不应包含 requestProfile: %+v", kind, item)
			}
			if _, ok := item["networkMode"]; ok {
				t.Fatalf("%s 订阅列表项不应包含 networkMode: %+v", kind, item)
			}
			if _, ok := item["customUA"]; ok {
				t.Fatalf("%s 订阅列表项不应包含 customUA: %+v", kind, item)
			}
		}
	}

	// 导入一个 URL 订阅验证它包含请求配置字段
	source := newProfileSource(t)
	urlPayload := importWithURL(t, server, source.server.URL, "")
	urlSubscription := urlPayload["subscription"].(map[string]any)
	if _, ok := urlSubscription["requestProfile"]; !ok {
		t.Fatalf("url 导入响应应包含 requestProfile: %+v", urlSubscription)
	}
	if _, ok := urlSubscription["networkMode"]; !ok {
		t.Fatalf("url 导入响应应包含 networkMode: %+v", urlSubscription)
	}
}

// TestPasteFileSubscriptionPatchOmitsRequestProfile 验证 PATCH 更新 paste/file 订阅时
// 响应中不包含 requestProfile/networkMode/customUA。
func TestPasteFileSubscriptionPatchOmitsRequestProfile(t *testing.T) {
	server := newStoreServer(t, nil)

	// 导入 paste 类型订阅
	pasteBodyBytes, _ := json.Marshal(map[string]string{
		"kind":    "paste",
		"name":    "粘贴订阅",
		"content": fixtureSubscription(),
	})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(pasteBodyBytes))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("paste 导入应 201，实际 %d", recorder.Code)
	}
	var importPayload map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &importPayload); err != nil {
		t.Fatalf("解析导入响应失败: %v", err)
	}
	subscription := importPayload["subscription"].(map[string]any)
	id := subscription["id"].(string)

	// PATCH 更新名称
	patchRecorder := doJSON(server, http.MethodPatch, "/api/v1/subscriptions/"+id, testToken,
		`{"name":"更新后的粘贴订阅"}`)
	if patchRecorder.Code != http.StatusOK {
		t.Fatalf("PATCH 应 200，实际 %d：%s", patchRecorder.Code, patchRecorder.Body.String())
	}

	var patchPayload map[string]any
	if err := json.Unmarshal(patchRecorder.Body.Bytes(), &patchPayload); err != nil {
		t.Fatalf("解析 PATCH 响应失败: %v", err)
	}
	if _, ok := patchPayload["requestProfile"]; ok {
		t.Fatalf("paste PATCH 响应不应包含 requestProfile: %+v", patchPayload)
	}
	if _, ok := patchPayload["networkMode"]; ok {
		t.Fatalf("paste PATCH 响应不应包含 networkMode: %+v", patchPayload)
	}
	if _, ok := patchPayload["customUA"]; ok {
		t.Fatalf("paste PATCH 响应不应包含 customUA: %+v", patchPayload)
	}
}
