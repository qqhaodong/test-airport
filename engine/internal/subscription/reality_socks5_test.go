package subscription

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"testing"
)

const realityMLKEMFixture = `proxies:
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
      support-x25519mlkem768: true
`

const realityMLKEMURI = "vless://11111111-2222-3333-4444-555555555555@reality.example.invalid:443" +
	"?security=reality&sni=sni.example.invalid&fp=chrome&flow=xtls-rprx-vision" +
	"&pbk=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAE&sid=0123abcd"

func TestRealityMLKEMSettings(t *testing.T) {
	nodes, issues, stats, err := ParsePayloadWithStats([]byte(realityMLKEMFixture))
	if err != nil || len(issues) != 0 || stats.Complete != 1 || len(nodes) != 1 {
		t.Fatalf("REALITY YAML 应导入为完整节点: stats=%+v, issues=%+v, err=%v", stats, issues, err)
	}
	if nodes[0].Config == nil || nodes[0].Config.Reality == nil || !nodes[0].Config.Reality.SupportX25519MLKEM768 {
		t.Fatal("YAML 的 ML-KEM 开关应进入规范配置")
	}
	on, err := ParseURI(realityMLKEMURI + "&support-x25519mlkem768=%74rue")
	if err != nil || on.Config == nil || on.Config.Reality == nil || !on.Config.Reality.SupportX25519MLKEM768 {
		t.Fatalf("URI 的 ML-KEM 开关应进入规范配置: %v", err)
	}
	if nodes[0].Fingerprint != on.Fingerprint {
		t.Fatal("同一 REALITY 配置的 YAML 与 URI 应有相同指纹")
	}
	off, err := ParseURI(realityMLKEMURI + "&support-x25519mlkem768=false")
	if err != nil || off.Config == nil || off.Config.Reality == nil || off.Config.Reality.SupportX25519MLKEM768 {
		t.Fatalf("显式关闭 ML-KEM 应得到合法配置: %v", err)
	}
	defaults, err := ParseURI(realityMLKEMURI)
	if err != nil || defaults.Config == nil || defaults.Fingerprint != off.Fingerprint {
		t.Fatalf("缺省开关应沿用 false 的身份: %v", err)
	}
	if on.Fingerprint == off.Fingerprint {
		t.Fatal("启用 ML-KEM 应生成不同指纹")
	}
}

func TestRealityMLKEMReportsInvalidValues(t *testing.T) {
	for _, value := range []string{"null", `"true"`, "maybe", "[true]"} {
		body := strings.Replace(realityMLKEMFixture, "support-x25519mlkem768: true", "support-x25519mlkem768: "+value, 1)
		nodes, issues, stats, err := ParsePayloadWithStats([]byte(body))
		if err != nil || len(nodes) != 1 || nodes[0].Config != nil || stats.Incomplete != 1 ||
			len(issues) != 1 || issues[0].Kind != "invalid_field" || issues[0].Field != "reality-opts.support-x25519mlkem768" ||
			issues[0].Line != lineOf(t, body, "support-x25519mlkem768:") {
			t.Fatalf("应报告 YAML 布尔值错误及行号: value=%s, stats=%+v, issues=%+v, err=%v", value, stats, issues, err)
		}
	}
	for _, suffix := range []string{
		"&support-x25519mlkem768=",
		"&support-x25519mlkem768=maybe",
		"&support-x25519mlkem768=true&support-x25519mlkem768=false",
		"&support-x25519mlkem768=%zz",
	} {
		_, err := ParseURIConfig(realityMLKEMURI + suffix)
		var configErr *ConfigError
		if !errors.As(err, &configErr) || len(configErr.Problems) != 1 || configErr.Problems[0].Code != "invalid" {
			t.Fatalf("应报告 URI 参数无效: suffix=%s, err=%v", suffix, err)
		}
	}
	_, err := ParseURIConfig("vless://11111111-2222-3333-4444-555555555555@reality.example.invalid:443?security=tls&support-x25519mlkem768=true")
	var configErr *ConfigError
	if !errors.As(err, &configErr) || len(configErr.Problems) != 1 || configErr.Problems[0].Code != "conflict" {
		t.Fatalf("非 REALITY 条目应报告参数冲突: %v", err)
	}
}

const socks5Fixture = `proxies:
  - name: synthetic-socks
    type: socks5
    server: socks.example.invalid
    port: 1080
    network: tcp
    username: " test:user "
    password: " test%pass "
    tls: true
    udp: true
    skip-cert-verify: true
    fingerprint: "aabbcc"
`

func TestSOCKS5ClashAndURIKeepAuthenticationAndTransport(t *testing.T) {
	uri := "socks5://%20test%3Auser%20:%20test%25pass%20@socks.example.invalid:1080" +
		"?tls=true&udp=1&skip-cert-verify=true&fingerprint=aabbcc#synthetic-socks"
	var fingerprint string
	for _, input := range []struct{ name, payload string }{{"YAML", socks5Fixture}, {"URI", uri}} {
		t.Run(input.name, func(t *testing.T) {
			nodes, issues, stats, err := ParsePayloadWithStats([]byte(input.payload))
			if err != nil || len(nodes) != 1 || len(issues) != 0 || stats.Complete != 1 || stats.SourceKinds["socks5"] != 1 {
				t.Fatalf("应完整导入 SOCKS5: stats=%+v, issues=%+v, err=%v", stats, issues, err)
			}
			node := nodes[0]
			cfg := node.Config
			if node.Protocol != "socks5" || !node.TLS || node.Transport != "tcp" || cfg == nil || cfg.Socks5 == nil {
				t.Fatal("SOCKS5 摘要与规范配置不完整")
			}
			if cfg.Socks5.Username != " test:user " || cfg.Socks5.Password != " test%pass " || !cfg.Socks5.UDP {
				t.Fatal("SOCKS5 认证原值或 UDP 开关未保留")
			}
			if !cfg.TLS.Enabled || !cfg.TLS.SkipCertVerify || cfg.TLS.CertificateFingerprint != "aabbcc" {
				t.Fatal("SOCKS5 TLS 参数未保留")
			}
			if fingerprint != "" && node.Fingerprint != fingerprint {
				t.Fatal("同一 SOCKS5 配置的 URI 与 YAML 应有相同指纹")
			}
			fingerprint = node.Fingerprint
			summary, err := json.Marshal(node)
			if err != nil || strings.Contains(string(summary), "test:user") || strings.Contains(string(summary), "test%pass") {
				t.Fatalf("序列化摘要应排除 SOCKS5 认证: %v", err)
			}
		})
	}

	noAuth, err := ParseURIConfig("socks5://[2001:db8::1]:1080")
	if err != nil || noAuth.Socks5 == nil || noAuth.Socks5.Username != "" || noAuth.Socks5.Password != "" {
		t.Fatalf("无认证的 SOCKS5 节点应可解析: %v", err)
	}
}

func TestSOCKS5InvalidParametersPreventRuntimeConfig(t *testing.T) {
	for _, item := range []struct {
		link  string
		field string
	}{
		{"socks5://:test-password@socks.example.invalid:1080", "socks5.username"},
		{"socks5://%ff:test-password@socks.example.invalid:1080", "socks5.username"},
		{"socks5://" + url.UserPassword("test", strings.Repeat("界", 86)).String() + "@socks.example.invalid:1080", "socks5.password"},
		{"socks5://socks.example.invalid:1080?udp=maybe", "udp"},
		{"socks5://socks.example.invalid:1080?tls=true&tls=false", "tls"},
		{"socks5://socks.example.invalid:1080?tls=true&sni=unmapped.example.invalid", "sni"},
		{"socks5://socks.example.invalid:1080/ws", "path"},
	} {
		_, err := ParseURIConfig(item.link)
		var configErr *ConfigError
		if !errors.As(err, &configErr) || len(configErr.Problems) != 1 || configErr.Problems[0].Field != item.field ||
			strings.Contains(err.Error(), "test-password") {
			t.Fatalf("应报告 %s 的安全诊断: %v", item.field, err)
		}
	}
	body := strings.Replace(socks5Fixture, "network: tcp", "network: ws", 1)
	nodes, issues, stats, err := ParsePayloadWithStats([]byte(body))
	if err != nil || len(nodes) != 1 || nodes[0].Config != nil || stats.Incomplete != 1 ||
		len(issues) != 1 || issues[0].Field != "network" || issues[0].Kind != "conflicting_field" {
		t.Fatalf("不支持的 SOCKS5 传输应保留摘要和单条诊断: stats=%+v, issues=%+v, err=%v", stats, issues, err)
	}
}
