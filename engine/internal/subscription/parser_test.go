package subscription

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestParseShadowsocksBothForms(t *testing.T) {
	credential := base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:pass123"))
	sip002 := "ss://" + credential + "@example.com:8388#%E9%A6%99%E6%B8%AF%E4%B8%80"
	node, err := ParseURI(sip002)
	if err != nil {
		t.Fatalf("SIP002 形式解析失败: %v", err)
	}
	if node.Protocol != "ss" || node.Host != "example.com" || node.Port != 8388 {
		t.Fatalf("字段不正确: %+v", node)
	}
	if node.Name != "香港一" {
		t.Fatalf("fragment 未解码: %q", node.Name)
	}
	if node.Credential != "aes-256-gcm:pass123" {
		t.Fatalf("凭据解析错误: %q", node.Credential)
	}

	legacyBody := base64.StdEncoding.EncodeToString([]byte("aes-128-gcm:pw@1.2.3.4:9000"))
	legacy, err := ParseURI("ss://" + legacyBody)
	if err != nil {
		t.Fatalf("旧式整体 base64 解析失败: %v", err)
	}
	if legacy.Host != "1.2.3.4" || legacy.Port != 9000 || legacy.Credential != "aes-128-gcm:pw" {
		t.Fatalf("旧式字段不正确: %+v", legacy)
	}
	if legacy.Name != "1.2.3.4:9000" {
		t.Fatalf("缺省名称应回退为 host:port，实际 %q", legacy.Name)
	}
}

func TestParseVmess(t *testing.T) {
	payload := map[string]any{
		"v": "2", "ps": "东京节点", "add": "jp.example.com", "port": "443",
		"id": "11111111-2222-3333-4444-555555555555", "net": "ws", "tls": "tls",
	}
	raw, _ := json.Marshal(payload)
	link := "vmess://" + base64.StdEncoding.EncodeToString(raw)

	node, err := ParseURI(link)
	if err != nil {
		t.Fatalf("vmess 解析失败: %v", err)
	}
	if node.Protocol != "vmess" || node.Host != "jp.example.com" || node.Port != 443 {
		t.Fatalf("字段不正确: %+v", node)
	}
	if !node.TLS || node.Transport != "ws" {
		t.Fatalf("TLS/传输层不正确: %+v", node)
	}
	if node.Name != "东京节点" {
		t.Fatalf("名称不正确: %q", node.Name)
	}
}

func TestParseTrojanAndHysteria2(t *testing.T) {
	trojan, err := ParseURI("trojan://secret@trojan.example.com:443?sni=t.example.com#%E6%B4%9B%E6%9D%89%E7%9F%B6")
	if err != nil {
		t.Fatalf("trojan 解析失败: %v", err)
	}
	if trojan.Protocol != "trojan" || trojan.Port != 443 || !trojan.TLS || trojan.Credential != "secret" {
		t.Fatalf("trojan 字段不正确: %+v", trojan)
	}
	if trojan.Name != "洛杉矶" {
		t.Fatalf("trojan 名称未解码: %q", trojan.Name)
	}

	hy2, err := ParseURI("hysteria2://auth-token@hy.example.com:8443?sni=hy.example.com#HY2")
	if err != nil {
		t.Fatalf("hysteria2 解析失败: %v", err)
	}
	if hy2.Protocol != "hysteria2" || hy2.Port != 8443 || hy2.Transport != "quic" {
		t.Fatalf("hysteria2 字段不正确: %+v", hy2)
	}

	alias, err := ParseURI("hy2://a@b.example.com:443")
	if err != nil || alias.Protocol != "hysteria2" {
		t.Fatalf("hy2 别名应等价于 hysteria2: %v %+v", err, alias)
	}
}

func TestParseErrorsAreTypedAndDoNotLeakCredentials(t *testing.T) {
	cases := []struct {
		raw  string
		kind string
	}{
		{"", "empty"},
		{"not-a-link", "malformed"},
		{"wireguard://key@example.com:51820", "unsupported_scheme"},
		{"vless://@example.com:443", "missing_field"},
		{"vless://uuid@example.com:99999", "malformed"},
		{"trojan://@example.com:443", "missing_field"},
		{"ss://" + base64.StdEncoding.EncodeToString([]byte("onlyonepart")) + "@example.com:1", "malformed"},
		{"vmess://not-base64!!", "malformed"},
		{"hysteria2://auth@example.com:99999", "malformed"},
	}
	for _, item := range cases {
		_, err := ParseURI(item.raw)
		if err == nil {
			t.Fatalf("%q 应解析失败", item.raw)
		}
		var pe *ParseError
		if !errors.As(err, &pe) {
			t.Fatalf("%q 的错误应为 *ParseError，实际 %T", item.raw, err)
		}
		if pe.Kind != item.kind {
			t.Fatalf("%q 错误类型应为 %s，实际 %s（%s）", item.raw, item.kind, pe.Kind, pe.Message)
		}
		if strings.Contains(pe.Message, "secret") || strings.Contains(pe.Message, "pass123") {
			t.Fatalf("错误信息泄漏了凭据: %s", pe.Message)
		}
	}
}

func TestParsePayloadPlainAndBase64(t *testing.T) {
	plain := strings.Join([]string{
		"# 注释行会被跳过",
		"ss://" + base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:p1")) + "@a.example.com:8388#A",
		"trojan://p2@b.example.com:443#B",
		"not-a-uri",
		"",
		"ss://" + base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:p1")) + "@a.example.com:8388#A",
	}, "\n")

	nodes, issues, err := ParsePayload([]byte(plain))
	if err != nil {
		t.Fatalf("明文解析失败: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("应解析出 2 个节点，实际 %d", len(nodes))
	}
	if len(issues) != 2 {
		t.Fatalf("应有 2 条问题（畸形 + 重复），实际 %d: %+v", len(issues), issues)
	}
	if issues[0].Kind != "malformed" || issues[1].Kind != "duplicate" {
		t.Fatalf("问题类型不正确: %+v", issues)
	}

	encoded := base64.StdEncoding.EncodeToString([]byte("trojan://pw@c.example.com:443#C"))
	decodedNodes, _, err := ParsePayload([]byte("\n  " + encoded + "  \n"))
	if err != nil {
		t.Fatalf("base64 订阅解析失败: %v", err)
	}
	if len(decodedNodes) != 1 || decodedNodes[0].Host != "c.example.com" {
		t.Fatalf("base64 订阅节点不正确: %+v", decodedNodes)
	}
}

func TestParsePayloadRejectsEmptyAndKeepsUnknownContentTyped(t *testing.T) {
	// Clash YAML 不再是「暂不支持格式」，其解析见 clash_test.go。
	if _, _, err := ParsePayload([]byte("   ")); err == nil {
		t.Fatal("空内容应报错")
	}
	if _, _, err := ParsePayload([]byte("这不是任何链接")); err == nil {
		t.Fatal("既不是链接列表也不是 base64 的内容应报错")
	} else {
		var pe *ParseError
		if !errors.As(err, &pe) {
			t.Fatalf("应为 *ParseError，实际 %T", err)
		}
		if pe.Kind != "malformed" {
			t.Fatalf("错误类型应为 malformed，实际 %s", pe.Kind)
		}
	}
}

func TestFingerprintIsStableAndCredentialSensitive(t *testing.T) {
	base := Node{Protocol: "ss", Host: "A.example.com", Port: 8388, Transport: "tcp", TLS: false, Credential: "k1"}
	first := fingerprint(base)
	base.Host = "a.example.com"
	if fingerprint(base) != first {
		t.Fatal("主机名大小写不应改变指纹")
	}
	base.Credential = "k2"
	if fingerprint(base) == first {
		t.Fatal("凭据不同应产生不同指纹")
	}
}

func TestMaskCredential(t *testing.T) {
	if got := MaskCredential("abcdef"); got != "ab***ef" {
		t.Fatalf("掩码不正确: %s", got)
	}
	if got := MaskCredential("abc"); got != "***" {
		t.Fatalf("短凭据应整体掩码: %s", got)
	}
	if got := MaskCredential(""); got != "" {
		t.Fatalf("空凭据应返回空串: %s", got)
	}
}
