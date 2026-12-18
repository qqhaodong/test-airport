package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"ipcheck/engine/internal/kernel"
	"ipcheck/engine/internal/nodeconfig"
	"ipcheck/engine/internal/store"
)

const legacyRealitySubscription = `proxies:
  - name: synthetic-stable
    type: ss
    server: stable.example.invalid
    port: 8388
    cipher: aes-256-gcm
    password: synthetic-stable-password
  - name: synthetic-reality
    type: vless
    server: reality.example.invalid
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    tls: true
    servername: sni.example.invalid
    client-fingerprint: chrome
    flow: xtls-rprx-vision
    reality-opts:
      public-key: AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAE
      short-id: "0123abcd"
      unsupported-before-upgrade: true
`

const socks5RefreshEntry = `  - name: synthetic-socks
    type: socks5
    server: socks.example.invalid
    port: 1080
    network: tcp
    username: " synthetic-user "
    password: " synthetic:password "
    udp: true
`

func TestRefreshRealityAndSOCKS5MakesOldSubscriptionExecutable(t *testing.T) {
	ctx := context.Background()
	fixture := setupE2E(t)
	// 模拟旧版能读出 REALITY 摘要却留下不完整配置的持久化状态。
	source := newRefreshSource(t, legacyRealitySubscription)
	body, err := json.Marshal(importRequest{
		Kind: "url", Name: "synthetic", URL: source.server.URL, NetworkMode: "direct",
	})
	if err != nil {
		t.Fatal(err)
	}
	created := doJSON(fixture.first, http.MethodPost, "/api/v1/subscriptions", testToken, string(body))
	if created.Code != http.StatusCreated {
		t.Fatalf("准备旧版数据失败: HTTP %d", created.Code)
	}
	initial := decodeBody[importResponse](t, created)
	if initial.Imported != 1 || initial.SourceCount != 2 || initial.Skipped != 1 || len(initial.Nodes) != 2 {
		t.Fatalf("旧版夹具账目不正确: %d/%d/%d", initial.Imported, initial.SourceCount, initial.Skipped)
	}
	var stableID, incompleteID string
	for _, node := range initial.Nodes {
		switch {
		case node.Protocol == "ss" && node.ConfigState == store.ConfigStateCanonical:
			stableID = node.ID
		case node.Protocol == "vless" && node.ConfigState == store.ConfigStateIncomplete && node.NeedsRefresh:
			incompleteID = node.ID
		}
	}
	if stableID == "" || incompleteID == "" {
		t.Fatal("初始数据应包含完整 SS 与不完整 REALITY")
	}

	fixture.restartE2E(t)
	source.set(strings.Replace(legacyRealitySubscription, "unsupported-before-upgrade", "support-x25519mlkem768", 1) + socks5RefreshEntry)
	path := "/api/v1/subscriptions/" + initial.Subscription.ID + "/refresh"
	type refreshOutcome struct {
		Imported     int                `json:"imported"`
		Duplicated   int                `json:"duplicated"`
		SourceCount  int                `json:"sourceCount"`
		Skipped      int                `json:"skipped"`
		Removed      int                `json:"removed"`
		Subscription store.Subscription `json:"subscription"`
		Issues       []json.RawMessage  `json:"issues"`
	}
	for _, want := range []refreshOutcome{
		{Imported: 2, Duplicated: 1, Removed: 1},
		{Imported: 0, Duplicated: 3, Removed: 0},
	} {
		response := doJSON(fixture.second, http.MethodPost, path, testToken, `{}`)
		if response.Code != http.StatusOK {
			t.Fatalf("刷新失败: HTTP %d", response.Code)
		}
		out := decodeBody[refreshOutcome](t, response)
		if out.Imported != want.Imported || out.Duplicated != want.Duplicated || out.Removed != want.Removed ||
			out.SourceCount != 3 || out.Subscription.NodeCount != 3 || out.Skipped != 0 || len(out.Issues) != 0 {
			t.Fatalf("刷新后的条目账目不正确: %+v", out)
		}
	}

	list := doJSON(fixture.second, http.MethodGet, "/api/v1/nodes", testToken, "")
	if list.Code != http.StatusOK || exposesSyntheticCredentials(list.Body.String()) {
		t.Fatalf("节点摘要不应泄露凭据: HTTP %d", list.Code)
	}
	nodes := listNodesForTest(t, fixture.second)
	if len(nodes) != 3 {
		t.Fatalf("刷新后应有 3 个节点，实际 %d", len(nodes))
	}
	var exportIDs []string
	for _, node := range nodes {
		if node.ConfigState != store.ConfigStateCanonical || node.NeedsRefresh || node.ID == incompleteID {
			t.Fatalf("刷新后所有条目应使用完整配置: protocol=%s, state=%s", node.Protocol, node.ConfigState)
		}
		if node.Protocol == "ss" {
			if node.ID != stableID {
				t.Fatal("同一完整配置的节点 ID 应保持稳定")
			}
			continue
		}
		exportIDs = append(exportIDs, node.ID)
		record, err := fixture.second.store.NodeRuntimeConfig(ctx, node.ID)
		if err != nil {
			t.Fatalf("读取持久化配置失败: %v", err)
		}
		var cfg nodeconfig.RuntimeConfig
		if err := json.Unmarshal(record.Payload, &cfg); err != nil {
			t.Fatalf("规范配置读取失败: %v", err)
		}
		if revision, err := cfg.Identity(); err != nil || revision != record.Revision {
			t.Fatalf("持久化配置修订不匹配: %v", err)
		}
		config, err := kernel.BuildConfig(kernel.NodeSpec{
			ID: node.ID, Name: node.Name, Protocol: node.Protocol, Host: node.Host, Port: node.Port, Config: &cfg,
		}, 18093)
		if err != nil {
			t.Fatalf("无法生成 %s 检查配置: %v", node.Protocol, err)
		}
		assertCompatibilityProxyEntries(t, config, false)
	}
	draft := exportDraft{Template: "proxies", NodeIDs: exportIDs}
	request, err := json.Marshal(previewRequest{Draft: draft})
	if err != nil {
		t.Fatal(err)
	}
	preview := doJSON(fixture.second, http.MethodPost, "/api/v1/exports/preview", testToken, string(request))
	placeholder := decodeBody[struct {
		Content string `json:"content"`
		Valid   bool   `json:"valid"`
	}](t, preview)
	if preview.Code != http.StatusOK || !placeholder.Valid || exposesSyntheticCredentials(placeholder.Content) {
		t.Fatalf("默认预览必须有效且不含认证原文: HTTP %d", preview.Code)
	}
	assertCompatibilityProxyEntries(t, placeholder.Content, true)

	draft.Placeholder = boolPtr(false)
	for _, confirm := range []bool{false, true} {
		request, err = json.Marshal(previewRequest{Draft: draft, ConfirmRealCredentials: confirm})
		if err != nil {
			t.Fatal(err)
		}
		exported := doJSON(fixture.second, http.MethodPost, "/api/v1/exports", testToken, string(request))
		if !confirm {
			if exported.Code != http.StatusBadRequest || decodeError(t, exported).Error.Code != "CONFIRM_REQUIRED" {
				t.Fatalf("真实凭据导出应要求确认: HTTP %d", exported.Code)
			}
			continue
		}
		if exported.Code != http.StatusCreated {
			t.Fatalf("确认后导出失败: HTTP %d", exported.Code)
		}
		content := decodeBody[struct {
			Content string `json:"content"`
		}](t, exported).Content
		assertCompatibilityProxyEntries(t, content, false)
	}
}

func exposesSyntheticCredentials(content string) bool {
	return strings.Contains(content, "synthetic-user") || strings.Contains(content, "synthetic:password") ||
		strings.Contains(content, "11111111-2222-3333-4444-555555555555")
}

func assertCompatibilityProxyEntries(t *testing.T, content string, placeholder bool) {
	t.Helper()
	var document struct {
		Proxies []struct {
			Type     string `yaml:"type"`
			UUID     string `yaml:"uuid"`
			Username string `yaml:"username"`
			Password string `yaml:"password"`
			UDP      bool   `yaml:"udp"`
			Reality  struct {
				MLKEM bool `yaml:"support-x25519mlkem768"`
			} `yaml:"reality-opts"`
		} `yaml:"proxies"`
	}
	if err := yaml.Unmarshal([]byte(content), &document); err != nil || len(document.Proxies) == 0 {
		t.Fatalf("应生成带代理条目的合法 YAML: %v", err)
	}
	wantUser, wantPassword := " synthetic-user ", " synthetic:password "
	wantUUID := "11111111-2222-3333-4444-555555555555"
	if placeholder {
		wantUser, wantPassword = kernel.PlaceholderUsername, kernel.PlaceholderPassword
		wantUUID = kernel.PlaceholderUUID
	}
	for _, proxy := range document.Proxies {
		switch proxy.Type {
		case "vless":
			if !proxy.Reality.MLKEM || proxy.UUID != wantUUID {
				t.Fatal("VLESS 配置未保留 ML-KEM 或凭据模式不正确")
			}
		case "socks5":
			if proxy.Username != wantUser || proxy.Password != wantPassword || !proxy.UDP {
				t.Fatal("SOCKS5 配置未保留认证对或 UDP 参数")
			}
		default:
			t.Fatalf("配置包含意外协议 %s", proxy.Type)
		}
	}
}
