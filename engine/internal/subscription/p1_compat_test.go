package subscription

import (
	"encoding/base64"
	"strings"
	"testing"
)

// P1 回归测试：VLESS/VMess 解析兼容修复。
//
// 本文件验证 headerType/quicSecurity/serviceName/pcs/udp 字段支持，
// 以及 Config==nil 时的传输摘要去重逻辑。

// 测试 1: vless ws + 默认字段解析成功（Config!=nil、无 unsupported、UDP=true）
func TestVLESSWSWithDefaultFieldsParsesSuccessfully(t *testing.T) {
	// 构造包含所有默认字段的 VLESS WS 链接。
	uri := "vless://11111111-2222-3333-4444-555555555555@example.com:443" +
		"?encryption=none&security=tls&type=ws&sni=cdn.example.com&host=example.com" +
		"&path=%2Fsynthetic-path&fp=chrome&udp=1" +
		"&headerType=none&quicSecurity=none&serviceName=&pcs=#测试节点"

	nodes, issues, err := ParsePayload([]byte(uri))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("应恰好导入 1 个节点，实际 %d", len(nodes))
	}
	if len(issues) != 0 {
		t.Fatalf("不应有任何 issue，实际 %+v", issues)
	}

	node := nodes[0]
	if node.Config == nil {
		t.Fatal("Config 应不为 nil")
	}
	if node.Config.VLESS == nil {
		t.Fatal("VLESS options 应不为 nil")
	}
	if !node.Config.VLESS.UDP {
		t.Fatal("UDP 应为 true")
	}
}

// 测试 2: headerType=http 或 quicSecurity=kcp 报 unsupported
func TestVLESSWSWithNonDefaultFieldsReportsUnsupported(t *testing.T) {
	// headerType=http 应报 unsupported。
	uri1 := "vless://11111111-2222-3333-4444-555555555555@example.com:443" +
		"?encryption=none&security=tls&type=ws&sni=cdn.example.com&host=example.com" +
		"&path=%2Fsynthetic-path&fp=chrome&headerType=http#测试节点"

	_, issues, err := ParsePayload([]byte(uri1))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	foundHeaderType := false
	for _, issue := range issues {
		if issue.Kind == "unsupported_field" && strings.Contains(issue.Reason, "headerType") {
			foundHeaderType = true
			break
		}
	}
	if !foundHeaderType {
		t.Fatal("headerType=http 应报 unsupported_field")
	}

	// quicSecurity=kcp 应报 unsupported。
	uri2 := "vless://11111111-2222-3333-4444-555555555555@example.com:443" +
		"?encryption=none&security=tls&type=ws&sni=cdn.example.com&host=example.com" +
		"&path=%2Fsynthetic-path&fp=chrome&quicSecurity=kcp#测试节点"

	_, issues, err = ParsePayload([]byte(uri2))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	foundQuicSecurity := false
	for _, issue := range issues {
		if issue.Kind == "unsupported_field" && strings.Contains(issue.Reason, "quicSecurity") {
			foundQuicSecurity = true
			break
		}
	}
	if !foundQuicSecurity {
		t.Fatal("quicSecurity=kcp 应报 unsupported_field")
	}
}

// 测试 3: 同 host:port+uuid 不同 ws path 不被去重
func TestVLESSDedupByWSPathWhenConfigNil(t *testing.T) {
	// 构造两条同 host:port+uuid 但不同 WS path 的 VLESS。
	// 由于包含 unsupported 字段，Config 会为 nil。
	uri1 := "vless://11111111-2222-3333-4444-555555555555@example.com:443" +
		"?encryption=none&security=tls&type=ws&sni=cdn.example.com&host=example.com" +
		"&path=%2Fpq%2Fsg2&fp=chrome#节点1"

	uri2 := "vless://11111111-2222-3333-4444-555555555555@example.com:443" +
		"?encryption=none&security=tls&type=ws&sni=cdn.example.com&host=example.com" +
		"&path=%2Fpq%2Fsg8&fp=chrome#节点2"

	payload := strings.Join([]string{uri1, uri2}, "\n")
	nodes, issues, err := ParsePayload([]byte(payload))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("不同 WS path 应保留 2 个节点，实际 %d", len(nodes))
	}
	if len(issues) != 0 {
		t.Fatalf("不应有 duplicate issue，实际 %+v", issues)
	}
	// 验证两个节点的指纹不同。
	if nodes[0].Fingerprint == nodes[1].Fingerprint {
		t.Fatal("不同 WS path 的指纹不应相同")
	}
}

// 测试 4: 完全相同 path 的重复仍去重
func TestVLESSDedupBySameWSPathWhenConfigNil(t *testing.T) {
	// 构造两条完全相同的 VLESS（不同名称）。
	uri1 := "vless://11111111-2222-3333-4444-555555555555@example.com:443" +
		"?encryption=none&security=tls&type=ws&sni=cdn.example.com&host=example.com" +
		"&path=%2Fpq%2Fsg2&fp=chrome#节点1"

	uri2 := "vless://11111111-2222-3333-4444-555555555555@example.com:443" +
		"?encryption=none&security=tls&type=ws&sni=cdn.example.com&host=example.com" +
		"&path=%2Fpq%2Fsg2&fp=chrome#节点2"

	payload := strings.Join([]string{uri1, uri2}, "\n")
	nodes, issues, err := ParsePayload([]byte(payload))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("完全相同的配置应去重为 1 个节点，实际 %d", len(nodes))
	}
	if len(issues) != 1 || issues[0].Kind != "duplicate" {
		t.Fatalf("应报 duplicate issue，实际 %+v", issues)
	}
}

// 测试 5: VMess udp 字段支持
func TestVMessUDPFieldParsesSuccessfully(t *testing.T) {
	// 构造包含 udp=true 的 VMess JSON。
	// VMess 是 base64 编码的 JSON。
	vmessJSON := `{
		"v": "2",
		"ps": "测试节点",
		"add": "example.com",
		"port": "443",
		"id": "11111111-2222-3333-4444-555555555555",
		"aid": "0",
		"scy": "auto",
		"net": "ws",
		"type": "none",
		"host": "example.com",
		"path": "/synthetic-path",
		"tls": "tls",
		"sni": "cdn.example.com",
		"alpn": "h2,http/1.1",
		"fp": "chrome",
		"udp": "1"
	}`

	// base64 编码。
	encoded := base64.StdEncoding.EncodeToString([]byte(vmessJSON))
	uri := "vmess://" + encoded

	nodes, _, err := ParsePayload([]byte(uri))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("应恰好导入 1 个节点，实际 %d", len(nodes))
	}
}
