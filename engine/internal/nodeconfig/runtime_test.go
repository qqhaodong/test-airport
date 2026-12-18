package nodeconfig

import (
	"strings"
	"testing"
)

const testUUID = "11111111-2222-3333-4444-555555555555"

func wsConfig() RuntimeConfig {
	return RuntimeConfig{
		Protocol: ProtocolVLESS,
		Name:     "香港-WS",
		Server:   Endpoint{Host: "ws.example.com", Port: 443},
		TLS: TLSOptions{
			Enabled:           true,
			ServerName:        "cdn.example.com",
			ALPN:              []string{"h2", "http/1.1", "h2"},
			ClientFingerprint: "chrome",
		},
		Transport: TransportOptions{
			Type:      TransportWebSocket,
			WebSocket: &WebSocketOptions{Path: "/ray", Headers: map[string]string{"Host": "ws.example.com"}},
		},
		VLESS: &VLESSOptions{UUID: testUUID, UDP: true},
	}
}

func fieldsOf(diags []Diagnostic) []string {
	out := make([]string, 0, len(diags))
	for _, diag := range diags {
		out = append(out, diag.Field)
	}
	return out
}

func TestNormalizeFillsVersionServerNameAndWebSocketDefaults(t *testing.T) {
	cfg := wsConfig()
	cfg.TLS.ServerName = ""
	cfg.Transport.WebSocket.Path = ""
	diags := cfg.Normalize()
	if len(diags) != 0 {
		t.Fatalf("完整配置不应产生诊断: %+v", diags)
	}
	if cfg.Version != SchemaVersion {
		t.Fatalf("版本应补为 %d，实际 %d", SchemaVersion, cfg.Version)
	}
	if cfg.TLS.ServerName != "ws.example.com" {
		t.Fatalf("SNI 缺省应回落到接入域名，实际 %q", cfg.TLS.ServerName)
	}
	if cfg.Transport.WebSocket.Path != "/" {
		t.Fatalf("WS path 缺省应为 /，实际 %q", cfg.Transport.WebSocket.Path)
	}
	if len(cfg.TLS.ALPN) != 2 || cfg.TLS.ALPN[0] != "h2" || cfg.TLS.ALPN[1] != "http/1.1" {
		t.Fatalf("ALPN 应去重且保序，实际 %+v", cfg.TLS.ALPN)
	}
}

func TestNormalizeRejectsUnknownVersion(t *testing.T) {
	cfg := wsConfig()
	cfg.Version = SchemaVersion + 1
	diags := cfg.Normalize()
	if len(diags) != 1 || diags[0].Field != "version" || diags[0].Code != CodeUnsupported {
		t.Fatalf("未知版本应产生 version 诊断: %+v", diags)
	}
}

func TestNormalizeVisionRequiresTCPAndTLS(t *testing.T) {
	cfg := wsConfig()
	cfg.VLESS.Flow = "xtls-rprx-vision"
	diags := cfg.Normalize()
	if len(diags) != 1 || diags[0].Field != "vless.flow" || diags[0].Code != CodeConflict {
		t.Fatalf("Vision over WS 应报 vless.flow 冲突: %+v", diags)
	}

	tcp := wsConfig()
	tcp.Transport = TransportOptions{Type: TransportTCP}
	tcp.VLESS.Flow = "xtls-rprx-vision"
	tcp.TLS.Enabled = false
	tcp.TLS.ClientFingerprint = ""
	diags = tcp.Normalize()
	if len(diags) != 1 || diags[0].Field != "vless.flow" || diags[0].Code != CodeConflict {
		t.Fatalf("Vision 缺 TLS 应报 vless.flow 冲突: %+v", diags)
	}
}

func TestNormalizeRealityRequiresTLSAndPublicKey(t *testing.T) {
	cfg := wsConfig()
	cfg.Transport = TransportOptions{Type: TransportTCP}
	cfg.Reality = &RealityOptions{ShortID: "0123abcd"}
	diags := cfg.Normalize()
	if len(diags) != 1 || diags[0].Field != "reality.publicKey" || diags[0].Code != CodeMissing {
		t.Fatalf("REALITY 缺公钥应报 missing: %+v", diags)
	}

	cfg.Reality.PublicKey = "cHVibGljLWtleQ"
	cfg.TLS.Enabled = false
	cfg.TLS.ClientFingerprint = ""
	diags = cfg.Normalize()
	if len(diags) != 1 || diags[0].Field != "tls.enabled" || diags[0].Code != CodeConflict {
		t.Fatalf("REALITY 缺 TLS 应报 tls.enabled 冲突: %+v", diags)
	}
}

func TestNormalizeKeepsCertificateAndClientFingerprintDistinct(t *testing.T) {
	certOnly := wsConfig()
	certOnly.TLS.ClientFingerprint = ""
	certOnly.TLS.CertificateFingerprint = "aa11bb22"
	if diags := certOnly.Normalize(); len(diags) != 0 {
		t.Fatalf("证书指纹不应产生诊断: %+v", diags)
	}

	clientOnly := wsConfig()
	if diags := clientOnly.Normalize(); len(diags) != 0 {
		t.Fatalf("client 指纹不应产生诊断: %+v", diags)
	}

	certID, err := certOnly.Identity()
	if err != nil {
		t.Fatalf("证书指纹配置身份失败: %v", err)
	}
	clientID, err := clientOnly.Identity()
	if err != nil {
		t.Fatalf("client 指纹配置身份失败: %v", err)
	}
	if certID == clientID {
		t.Fatal("证书摘要与 client-fingerprint 语义不同，不能生成同一身份")
	}

	plain := wsConfig()
	plain.TLS.Enabled = false
	plain.TLS.ClientFingerprint = ""
	plain.TLS.CertificateFingerprint = "aa11bb22"
	diags := plain.Normalize()
	if len(diags) != 1 || diags[0].Field != "tls.certificateFingerprint" || diags[0].Code != CodeConflict {
		t.Fatalf("未启用 TLS 却固定证书摘要应报冲突: %+v", diags)
	}
}

func TestIdentityExcludesNameButKeepsConnectionParameters(t *testing.T) {
	base := wsConfig()
	baseID, err := base.Identity()
	if err != nil {
		t.Fatalf("基础配置身份失败: %v", err)
	}

	renamed := wsConfig()
	renamed.Name = "换个名字"
	renamedID, err := renamed.Identity()
	if err != nil {
		t.Fatalf("改名配置身份失败: %v", err)
	}
	if renamedID != baseID {
		t.Fatal("显示名称不应参与配置身份")
	}

	otherPath := wsConfig()
	otherPath.Transport.WebSocket.Path = "/other"
	pathID, _ := otherPath.Identity()
	if pathID == baseID {
		t.Fatal("WS path 不同必须产生不同身份")
	}

	otherSNI := wsConfig()
	otherSNI.TLS.ServerName = "other.example.com"
	sniID, _ := otherSNI.Identity()
	if sniID == baseID {
		t.Fatal("SNI 不同必须产生不同身份")
	}

	realityA := wsConfig()
	realityA.Transport = TransportOptions{Type: TransportTCP}
	realityA.Reality = &RealityOptions{PublicKey: "cHVibGljLWtleQ", ShortID: "0123abcd"}
	realityB := realityA
	realityB.Reality = &RealityOptions{PublicKey: "cHVibGljLWtleQ", ShortID: "deadbeef"}
	idA, err := realityA.Identity()
	if err != nil {
		t.Fatalf("REALITY 身份失败: %v", err)
	}
	idB, err := realityB.Identity()
	if err != nil {
		t.Fatalf("REALITY 身份失败: %v", err)
	}
	if idA == idB {
		t.Fatal("REALITY short-id 不同必须产生不同身份")
	}
}

func TestParsePortSetNormalizesAndRejectsInvalidValues(t *testing.T) {
	set, err := ParsePortSet("3000, 1000-2000,1500-2500")
	if err != nil {
		t.Fatalf("端口集合应可解析: %v", err)
	}
	if len(set) != 2 || set[0] != (PortRange{Start: 1000, End: 2500}) || set[1] != (PortRange{Start: 3000, End: 3000}) {
		t.Fatalf("端口集合未规范化: %+v", set)
	}
	if got := FormatPortSet(set); got != "1000-2500,3000" {
		t.Fatalf("端口集合格式化不正确: %q", got)
	}

	for _, raw := range []string{"", "abc", "0", "65536", "2000-1000", "443,", "1-2-3"} {
		if _, err := ParsePortSet(raw); err == nil {
			t.Fatalf("%q 应被拒绝", raw)
		}
	}
	_, err = ParsePortSet("0")
	if err == nil {
		t.Fatal("端口 0 应被拒绝")
	}
	if strings.Contains(err.Error(), "0") {
		t.Fatalf("端口错误不应回显原值: %v", err)
	}
}

func TestEqualPortRangesComparesNormalizedSets(t *testing.T) {
	left, _ := ParsePortSet("20000-30000")
	right, _ := ParsePortSet("20000-25000,25001-30000")
	if !EqualPortRanges(left, right) {
		t.Fatal("相邻区间合并后应等价")
	}
	other, _ := ParsePortSet("40000-41000")
	if EqualPortRanges(left, other) {
		t.Fatal("不同端口集合不应等价")
	}
}

func TestHysteria2NormalizeChecksObfsAndTransport(t *testing.T) {
	cfg := RuntimeConfig{
		Protocol:  ProtocolHysteria2,
		Server:    Endpoint{Host: "hy.example.com", Port: 443},
		TLS:       TLSOptions{Enabled: true},
		Transport: TransportOptions{Type: TransportQUIC},
		Hysteria2: &Hysteria2Options{Password: "synthetic-pass", Obfs: "salamander"},
	}
	diags := cfg.Normalize()
	if len(diags) != 1 || diags[0].Field != "hysteria2.obfsPassword" || diags[0].Code != CodeMissing {
		t.Fatalf("obfs 缺密码应报 missing: %+v", diags)
	}

	cfg.Hysteria2.ObfsPassword = "synthetic-obfs"
	cfg.Hysteria2.Obfs = "unknown-obfs"
	diags = cfg.Normalize()
	if len(diags) != 1 || diags[0].Field != "hysteria2.obfs" || diags[0].Code != CodeUnsupported {
		t.Fatalf("未知 obfs 应报 unsupported: %+v", diags)
	}

	cfg.Hysteria2.Obfs = ""
	cfg.Transport.Type = TransportTCP
	diags = cfg.Normalize()
	if len(diags) != 1 || diags[0].Field != "transport.type" || diags[0].Code != CodeConflict {
		t.Fatalf("Hysteria2 非 QUIC 传输应报冲突: %+v", diags)
	}
}

func TestNormalizeValidatesUUIDShape(t *testing.T) {
	cfg := wsConfig()
	cfg.VLESS.UUID = "not-a-uuid"
	diags := cfg.Normalize()
	if len(diags) != 1 || diags[0].Field != "vless.uuid" || diags[0].Code != CodeInvalid {
		t.Fatalf("非法 UUID 应报 invalid: %+v", diags)
	}

	cfg.VLESS.UUID = "11111111222233334444555555555555"
	if diags := cfg.Normalize(); len(diags) != 0 {
		t.Fatalf("32 位十六进制 UUID 应被接受: %+v", diags)
	}
}

func TestNormalizeRequiresProtocolSpecificBlocks(t *testing.T) {
	cfg := RuntimeConfig{
		Protocol:  ProtocolVLESS,
		Server:    Endpoint{Host: "ws.example.com", Port: 443},
		Transport: TransportOptions{Type: TransportTCP},
	}
	diags := cfg.Normalize()
	if len(diags) != 1 || diags[0].Field != "vless" || diags[0].Code != CodeMissing {
		t.Fatalf("缺少 vless 参数块应报 missing: %+v", diags)
	}
	if got := fieldsOf(diags); len(got) != 1 {
		t.Fatalf("诊断字段数量不正确: %+v", got)
	}
}
