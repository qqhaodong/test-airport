package kernel

// 统一生成器的离线测试：全部使用合成值，不触网、不启动内核。
// 断言口径——「字段保全」（连接相关字段一个不丢）与「占位纪律」
// （默认导出只遮蔽私密字段，路由/TLS 元数据原样保留）。

import (
	"errors"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"ipcheck/engine/internal/nodeconfig"
)

// mustProxyMap 把 ProxyEntry 输出的行还原成 map，便于逐字段断言。
func mustProxyMap(t *testing.T, lines []string) map[string]any {
	t.Helper()
	var doc []map[string]any
	if err := yaml.Unmarshal([]byte(strings.Join(lines, "\n")), &doc); err != nil {
		t.Fatalf("生成条目不是合法 YAML: %v\n%s", err, strings.Join(lines, "\n"))
	}
	if len(doc) != 1 {
		t.Fatalf("应恰好一个节点条目，实际 %d 个", len(doc))
	}
	return doc[0]
}

func mustEntry(t *testing.T, cfg *nodeconfig.RuntimeConfig, name string, placeholder bool) map[string]any {
	t.Helper()
	lines, err := ProxyEntry(cfg, name, placeholder)
	if err != nil {
		t.Fatalf("ProxyEntry 意外失败: %v", err)
	}
	return mustProxyMap(t, lines)
}

func wantField(t *testing.T, entry map[string]any, key string) any {
	t.Helper()
	value, ok := entry[key]
	if !ok {
		t.Fatalf("条目缺少字段 %q：\n%v", key, entry)
	}
	return value
}

// TestProxyEntryPreservesVMessWSFields：vmess + WS + TLS 的全部执行参数
// （uuid/alterId/cipher/tls/servername/alpn/network/path/headers）一个不丢。
func TestProxyEntryPreservesVMessWSFields(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolVMess,
		Server:   nodeconfig.Endpoint{Host: "vmess.example.invalid", Port: 443},
		TLS: nodeconfig.TLSOptions{
			Enabled:           true,
			ServerName:        "sni.example.invalid",
			ALPN:              []string{"h2", "http/1.1"},
			ClientFingerprint: "chrome",
		},
		Transport: nodeconfig.TransportOptions{
			Type: nodeconfig.TransportWebSocket,
			WebSocket: &nodeconfig.WebSocketOptions{
				Path: "/ws-path",
				Headers: map[string]string{
					"Host": "route.example.invalid",
				},
			},
		},
		VMess: &nodeconfig.VMessOptions{UUID: "synthetic-uuid", AlterID: 7, Cipher: "auto"},
	}
	entry := mustEntry(t, cfg, "ipcheck-node", false)

	if got := wantField(t, entry, "uuid"); got != "synthetic-uuid" {
		t.Fatalf("uuid 不符: %v", got)
	}
	if got := wantField(t, entry, "alterId"); got != int(7) {
		t.Fatalf("alterId 不符: %v", got)
	}
	if got := wantField(t, entry, "tls"); got != true {
		t.Fatalf("tls 不符: %v", got)
	}
	if got := wantField(t, entry, "servername"); got != "sni.example.invalid" {
		t.Fatalf("servername 不符: %v", got)
	}
	if got := wantField(t, entry, "network"); got != "ws" {
		t.Fatalf("network 不符: %v", got)
	}
	if got := wantField(t, entry, "client-fingerprint"); got != "chrome" {
		t.Fatalf("client-fingerprint 不符: %v", got)
	}
	wsOpts, ok := wantField(t, entry, "ws-opts").(map[string]any)
	if !ok {
		t.Fatalf("ws-opts 缺失或类型不符: %v", entry["ws-opts"])
	}
	if got := wantField(t, wsOpts, "path"); got != "/ws-path" {
		t.Fatalf("ws path 不符: %v", got)
	}
	headers, ok := wantField(t, wsOpts, "headers").(map[string]any)
	if !ok {
		t.Fatalf("ws headers 缺失或类型不符: %v", wsOpts["headers"])
	}
	if got := wantField(t, headers, "Host"); got != "route.example.invalid" {
		t.Fatalf("WS Host 头是路由元数据，应原样保留: %v", got)
	}
}

// TestProxyEntryPreservesVLESSRealityFields：vless 的 flow、REALITY 公钥/short-id、
// ALPN 与证书指纹在非占位输出中全部保留。
func TestProxyEntryPreservesVLESSRealityFields(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolVLESS,
		Server:   nodeconfig.Endpoint{Host: "vless.example.invalid", Port: 8443},
		TLS: nodeconfig.TLSOptions{
			Enabled:                true,
			ServerName:             "reality.example.invalid",
			ALPN:                   []string{"h2"},
			CertificateFingerprint: "synthetic-fingerprint",
		},
		Reality: &nodeconfig.RealityOptions{PublicKey: "synthetic-public-key", ShortID: "0123abcd"},
		VLESS:   &nodeconfig.VLESSOptions{UUID: "synthetic-vless-uuid", Flow: "xtls-rprx-vision"},
	}
	entry := mustEntry(t, cfg, "ipcheck-node", false)

	if got := wantField(t, entry, "flow"); got != "xtls-rprx-vision" {
		t.Fatalf("flow 不符: %v", got)
	}
	reality, ok := wantField(t, entry, "reality-opts").(map[string]any)
	if !ok {
		t.Fatalf("reality-opts 缺失或类型不符: %v", entry["reality-opts"])
	}
	if got := wantField(t, reality, "public-key"); got != "synthetic-public-key" {
		t.Fatalf("REALITY 公钥不是凭据，应保留: %v", got)
	}
	if got := wantField(t, reality, "short-id"); got != "0123abcd" {
		t.Fatalf("short-id 应保留: %v", got)
	}
	if got := wantField(t, entry, "fingerprint"); got != "synthetic-fingerprint" {
		t.Fatalf("证书指纹应保留: %v", got)
	}
}

// TestProxyEntryHysteria2Fields：端口跳跃集合、hop-interval、obfs、up/down、
// SNI/ALPN 全部保留；且不输出 tls/network 键（QUIC+TLS 是协议默认语义）。
func TestProxyEntryHysteria2Fields(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolHysteria2,
		Server:   nodeconfig.Endpoint{Host: "hy2.example.invalid", Port: 443},
		TLS: nodeconfig.TLSOptions{
			ServerName: "hy2-sni.example.invalid",
			ALPN:       []string{"h3"},
		},
		Hysteria2: &nodeconfig.Hysteria2Options{
			Password:     "synthetic-hy2-password",
			Ports:        []nodeconfig.PortRange{{Start: 1000, End: 2500}, {Start: 3000, End: 3000}},
			HopInterval:  "30s",
			Obfs:         "salamander",
			ObfsPassword: "synthetic-obfs-password",
			Up:           "50 Mbps",
			Down:         "200 Mbps",
		},
	}
	entry := mustEntry(t, cfg, "ipcheck-node", false)

	if got := wantField(t, entry, "ports"); got != "1000-2500,3000" {
		t.Fatalf("ports 集合不符: %v", got)
	}
	if got := wantField(t, entry, "hop-interval"); got != int(30) {
		t.Fatalf("hop-interval 不符: %v", got)
	}
	if got := wantField(t, entry, "obfs"); got != "salamander" {
		t.Fatalf("obfs 不符: %v", got)
	}
	if got := wantField(t, entry, "up"); got != "50 Mbps" {
		t.Fatalf("up 不符: %v", got)
	}
	if got := wantField(t, entry, "down"); got != "200 Mbps" {
		t.Fatalf("down 不符: %v", got)
	}
	if got := wantField(t, entry, "sni"); got != "hy2-sni.example.invalid" {
		t.Fatalf("SNI 应保留: %v", got)
	}
	if _, ok := entry["servername"]; ok {
		t.Fatalf("hysteria2 不应输出 servername 键（应为 sni）: %v", entry)
	}
	if _, ok := entry["tls"]; ok {
		t.Fatalf("hysteria2 不应输出 tls 键: %v", entry)
	}
	if _, ok := entry["network"]; ok {
		t.Fatalf("hysteria2 不应输出 network 键: %v", entry)
	}
	if _, ok := entry["udp"]; ok {
		t.Fatalf("hysteria2 不应输出 udp 键（协议固定 always enabled）: %v", entry)
	}
}

// TestProxyEntryPlaceholderMasksOnlyPrivateFields：占位模式只遮蔽
// uuid/密码/混淆密码/WS 非 Host 头值；SNI、path、REALITY 公钥、Host 头原样保留。
func TestProxyEntryPlaceholderMasksOnlyPrivateFields(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolVLESS,
		Server:   nodeconfig.Endpoint{Host: "export.example.invalid", Port: 443},
		TLS: nodeconfig.TLSOptions{
			Enabled:    true,
			ServerName: "export-sni.example.invalid",
		},
		Transport: nodeconfig.TransportOptions{
			Type: nodeconfig.TransportWebSocket,
			WebSocket: &nodeconfig.WebSocketOptions{
				Path: "/export-path",
				Headers: map[string]string{
					"Host":         "export-route.example.invalid",
					"X-Auth-Token": "synthetic-ws-token",
				},
			},
		},
		Reality: &nodeconfig.RealityOptions{PublicKey: "synthetic-export-pk", ShortID: "abcd0123"},
		VLESS:   &nodeconfig.VLESSOptions{UUID: "synthetic-export-uuid"},
	}
	entry := mustEntry(t, cfg, "节点甲", true)

	if got := wantField(t, entry, "uuid"); got != PlaceholderUUID {
		t.Fatalf("占位模式 uuid 应为占位符: %v", got)
	}
	if got := wantField(t, entry, "servername"); got != "export-sni.example.invalid" {
		t.Fatalf("SNI 不是凭据，不应占位: %v", got)
	}
	if got := wantField(t, entry, "server"); got != "export.example.invalid" {
		t.Fatalf("接入域名不是凭据，不应占位: %v", got)
	}
	reality := wantField(t, entry, "reality-opts").(map[string]any)
	if got := wantField(t, reality, "public-key"); got != "synthetic-export-pk" {
		t.Fatalf("REALITY 公钥不是凭据，不应占位: %v", got)
	}
	wsOpts := wantField(t, entry, "ws-opts").(map[string]any)
	if got := wantField(t, wsOpts, "path"); got != "/export-path" {
		t.Fatalf("WS path 不是凭据，不应占位: %v", got)
	}
	headers := wantField(t, wsOpts, "headers").(map[string]any)
	if got := wantField(t, headers, "Host"); got != "export-route.example.invalid" {
		t.Fatalf("WS Host 头是路由元数据，不应占位: %v", got)
	}
	if got := wantField(t, headers, "X-Auth-Token"); got != PlaceholderWSHeaderValue {
		t.Fatalf("WS 认证头值占位模式必须遮蔽: %v", got)
	}
}

// TestProxyEntryHysteria2PlaceholderMasksObfsPassword：混淆密码是私密字段。
func TestProxyEntryHysteria2PlaceholderMasksObfsPassword(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolHysteria2,
		Server:   nodeconfig.Endpoint{Host: "hy2-p.example.invalid", Port: 443},
		Hysteria2: &nodeconfig.Hysteria2Options{
			Password:     "synthetic-pw",
			Obfs:         "salamander",
			ObfsPassword: "synthetic-obfs-pw",
		},
	}
	entry := mustEntry(t, cfg, "ipcheck-node", true)
	if got := wantField(t, entry, "password"); got != PlaceholderPassword {
		t.Fatalf("占位模式 password 应为占位符: %v", got)
	}
	if got := wantField(t, entry, "obfs-password"); got != PlaceholderObfsPassword {
		t.Fatalf("占位模式 obfs-password 应为占位符: %v", got)
	}
}

// TestProxyEntryEntryNameIsCallerControlled：条目名只取调用方传入值，
// 规范配置里的 Name 不进条目（外部节点名不影响内部命名）。
func TestProxyEntryEntryNameIsCallerControlled(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolTrojan,
		Name:     "外部节点名-甲",
		Server:   nodeconfig.Endpoint{Host: "trojan.example.invalid", Port: 443},
		TLS:      nodeconfig.TLSOptions{Enabled: true},
		Trojan:   &nodeconfig.TrojanOptions{Password: "synthetic-trojan-pw"},
	}
	entry := mustEntry(t, cfg, "ipcheck-node", false)
	if got := wantField(t, entry, "name"); got != "ipcheck-node" {
		t.Fatalf("条目名应由调用方决定: %v", got)
	}
	if got := wantField(t, entry, "password"); got != "synthetic-trojan-pw" {
		t.Fatalf("trojan 密码应保留: %v", got)
	}
}

// TestProxyEntryRejectsUnsupportedCombinations：会丢参数的组合显式报错。
func TestProxyEntryRejectsUnsupportedCombinations(t *testing.T) {
	cases := []struct {
		name string
		cfg  *nodeconfig.RuntimeConfig
		want error
	}{
		{
			name: "ss 携带 TLS",
			cfg: &nodeconfig.RuntimeConfig{
				Version:     nodeconfig.SchemaVersion,
				Protocol:    nodeconfig.ProtocolShadowsocks,
				Server:      nodeconfig.Endpoint{Host: "ss.example.invalid", Port: 8388},
				TLS:         nodeconfig.TLSOptions{Enabled: true},
				Shadowsocks: &nodeconfig.ShadowsocksOptions{Method: "aes-256-gcm", Password: "synthetic-ss-pw"},
			},
			want: errors.New("ss 的 TLS"),
		},
		{
			name: "vmess 走 grpc 传输",
			cfg: &nodeconfig.RuntimeConfig{
				Version:   nodeconfig.SchemaVersion,
				Protocol:  nodeconfig.ProtocolVMess,
				Server:    nodeconfig.Endpoint{Host: "vmess2.example.invalid", Port: 443},
				Transport: nodeconfig.TransportOptions{Type: nodeconfig.TransportType("grpc")},
				VMess:     &nodeconfig.VMessOptions{UUID: "synthetic-uuid-2"},
			},
			want: ErrUnsupportedTransport,
		},
		{
			name: "未知协议",
			cfg: &nodeconfig.RuntimeConfig{
				Version:  nodeconfig.SchemaVersion,
				Protocol: nodeconfig.Protocol("snell"),
				Server:   nodeconfig.Endpoint{Host: "x.example.invalid", Port: 443},
			},
			want: ErrUnsupportedProtocol,
		},
		{
			name: "接入点不完整",
			cfg: &nodeconfig.RuntimeConfig{
				Version:  nodeconfig.SchemaVersion,
				Protocol: nodeconfig.ProtocolTrojan,
				Server:   nodeconfig.Endpoint{Port: 443},
				Trojan:   &nodeconfig.TrojanOptions{Password: "synthetic-pw-3"},
			},
			want: errors.New("接入点"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ProxyEntry(tc.cfg, "ipcheck-node", false)
			if err == nil {
				t.Fatalf("应报错却成功了")
			}
			if tc.want == ErrUnsupportedTransport || tc.want == ErrUnsupportedProtocol {
				if !errors.Is(err, tc.want) {
					t.Fatalf("错误应为 %v，实际 %v", tc.want, err)
				}
				return
			}
			if !strings.Contains(err.Error(), tc.want.Error()) {
				t.Fatalf("错误应包含 %q，实际 %v", tc.want, err)
			}
		})
	}
}

// TestBuildConfigCanonicalPathKeepsTransportFields：规范配置路径的内核配置
// 保留 WS/REALITY 等全部参数，且通过离线语法自检。
func TestBuildConfigCanonicalPathKeepsTransportFields(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolVLESS,
		Server:   nodeconfig.Endpoint{Host: "check.example.invalid", Port: 443},
		TLS: nodeconfig.TLSOptions{
			Enabled:    true,
			ServerName: "check-sni.example.invalid",
		},
		Transport: nodeconfig.TransportOptions{
			Type:      nodeconfig.TransportWebSocket,
			WebSocket: &nodeconfig.WebSocketOptions{Path: "/check-path"},
		},
		Reality: &nodeconfig.RealityOptions{PublicKey: "synthetic-check-pk"},
		VLESS:   &nodeconfig.VLESSOptions{UUID: "synthetic-check-uuid", Flow: "xtls-rprx-vision"},
	}
	node := NodeSpec{
		ID: "node-1", Name: "甲", Protocol: "vless",
		Host: "check.example.invalid", Port: 443,
		Config: cfg,
	}
	config, err := BuildConfig(node, 18081)
	if err != nil {
		t.Fatalf("BuildConfig 失败: %v", err)
	}
	if !strings.Contains(config, "ws-opts") || !strings.Contains(config, "/check-path") {
		t.Fatalf("规范路径应保留 WS 参数:\n%s", config)
	}
	if !strings.Contains(config, "reality-opts") {
		t.Fatalf("规范路径应保留 REALITY 参数:\n%s", config)
	}
	if !strings.Contains(config, "mixed-port: 18081") {
		t.Fatalf("端口不符:\n%s", config)
	}
	// 离线语法自检（与在线连通无关）。
	if err := CheckConfigSyntax(config); err != nil {
		t.Fatalf("生成的配置应通过离线语法检查: %v", err)
	}
}

// TestBuildConfigLegacyPathUnchanged：无规范配置时回退旧摘要路径，
// 输出与旧实现等价（cipher/password），不伪造执行参数。
func TestBuildConfigLegacyPathUnchanged(t *testing.T) {
	node := NodeSpec{
		ID: "node-2", Name: "乙", Protocol: "ss",
		Host: "legacy.example.invalid", Port: 8388,
		Credential: "aes-256-gcm:synthetic-legacy-pw",
	}
	config, err := BuildConfig(node, 18082)
	if err != nil {
		t.Fatalf("BuildConfig 失败: %v", err)
	}
	if !strings.Contains(config, "cipher: aes-256-gcm") || !strings.Contains(config, `password: "synthetic-legacy-pw"`) {
		t.Fatalf("旧路径输出应保持原样:\n%s", config)
	}
	if strings.Contains(config, "ws-opts") {
		t.Fatalf("旧路径不应伪造 WS 参数:\n%s", config)
	}
}

// TestBuildConfigRejectsSummaryConfigMismatch：摘要字段与规范配置描述的
// 不是同一个节点时直接拒绝，不猜测哪边正确。
func TestBuildConfigRejectsSummaryConfigMismatch(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolVMess,
		Server:   nodeconfig.Endpoint{Host: "real.example.invalid", Port: 443},
		VMess:    &nodeconfig.VMessOptions{UUID: "synthetic-mismatch-uuid"},
	}
	cases := []struct {
		name string
		spec NodeSpec
	}{
		{
			name: "协议不一致",
			spec: NodeSpec{ID: "n", Protocol: "trojan", Host: "real.example.invalid", Port: 443, Config: cfg},
		},
		{
			name: "域名不一致",
			spec: NodeSpec{ID: "n", Protocol: "vmess", Host: "other.example.invalid", Port: 443, Config: cfg},
		},
		{
			name: "端口不一致",
			spec: NodeSpec{ID: "n", Protocol: "vmess", Host: "real.example.invalid", Port: 8443, Config: cfg},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := BuildConfig(tc.spec, 18083); err == nil {
				t.Fatalf("摘要与规范配置不一致应报错")
			}
		})
	}
}

// TestBuildConfigAcceptsHostCaseDifference：域名大小写差异是同一接入点，
// 守卫用大小写不敏感比较，不误伤。
func TestBuildConfigAcceptsHostCaseDifference(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolVMess,
		Server:   nodeconfig.Endpoint{Host: "Real.Example.invalid", Port: 443},
		VMess:    &nodeconfig.VMessOptions{UUID: "synthetic-case-uuid"},
	}
	node := NodeSpec{ID: "n", Protocol: "vmess", Host: "real.example.invalid", Port: 443, Config: cfg}
	if _, err := BuildConfig(node, 18084); err != nil {
		t.Fatalf("域名仅大小写不同不应报错: %v", err)
	}
}

// TestCheckConfigSyntax：离线检查只回答「能否解析」，不回答「节点可用」。
func TestCheckConfigSyntax(t *testing.T) {
	valid := "mixed-port: 1\nproxies:\n  - name: a\n    type: ss\n    server: s.example.invalid\n    port: 8388\n"
	if err := CheckConfigSyntax(valid); err != nil {
		t.Fatalf("合法配置应通过: %v", err)
	}

	if err := CheckConfigSyntax(""); err == nil {
		t.Fatalf("空配置应报错")
	}
	if err := CheckConfigSyntax("proxies: [ { name: [ } ]"); err == nil {
		t.Fatalf("非法 YAML 应报错")
	}
	if err := CheckConfigSyntax("mixed-port: 1\n"); err == nil {
		t.Fatalf("缺 proxies 段应报错")
	}
	missing := "proxies:\n  - name: a\n    type: ss\n    port: 8388\n"
	if err := CheckConfigSyntax(missing); err == nil || !strings.Contains(err.Error(), "server") {
		t.Fatalf("缺 server 字段应报错，实际 %v", err)
	}
	badPort := "proxies:\n  - name: a\n    type: ss\n    server: s.example.invalid\n    port: 70000\n"
	if err := CheckConfigSyntax(badPort); err == nil || !strings.Contains(err.Error(), "1-65535") {
		t.Fatalf("端口越界应报错，实际 %v", err)
	}
}

// TestCheckConfigSyntaxHysteria2RejectsStringHopInterval：回归测试——
// hop-interval: "30s" 会被 mihomo 拒绝，离线检查应提前发现。
func TestCheckConfigSyntaxHysteria2RejectsStringHopInterval(t *testing.T) {
	config := `mixed-port: 1
proxies:
  - name: test
    type: hysteria2
    server: hy2.example.invalid
    port: 443
    password: test-pass
    hop-interval: "30s"
`
	err := CheckConfigSyntax(config)
	if err == nil {
		t.Fatalf("hysteria2 的字符串 hop-interval 应被拒绝")
	}
	if !strings.Contains(err.Error(), "hop-interval") || !strings.Contains(err.Error(), "整数") {
		t.Fatalf("错误应明确指出 hop-interval 必须是整数，实际 %v", err)
	}
}

// TestCheckConfigSyntaxHysteria2RejectsServerName：回归测试——
// servername 字段会被 mihomo Hysteria2 忽略，离线检查应拒绝。
func TestCheckConfigSyntaxHysteria2RejectsServerName(t *testing.T) {
	config := `mixed-port: 1
proxies:
  - name: test
    type: hysteria2
    server: hy2.example.invalid
    port: 443
    password: test-pass
    servername: sni.example.invalid
`
	err := CheckConfigSyntax(config)
	if err == nil {
		t.Fatalf("hysteria2 的 servername 字段应被拒绝")
	}
	if !strings.Contains(err.Error(), "servername") || !strings.Contains(err.Error(), "sni") {
		t.Fatalf("错误应明确指出应使用 sni 而非 servername，实际 %v", err)
	}
}

// TestCheckConfigSyntaxHysteria2AcceptsCorrectFormat：回归测试——
// 正确的 Hysteria2 配置（sni + 整数 hop-interval）应通过离线检查。
func TestCheckConfigSyntaxHysteria2AcceptsCorrectFormat(t *testing.T) {
	config := `mixed-port: 1
proxies:
  - name: test
    type: hysteria2
    server: hy2.example.invalid
    port: 443
    password: test-pass
    sni: sni.example.invalid
    hop-interval: 30
    ports: 10000-20000
`
	if err := CheckConfigSyntax(config); err != nil {
		t.Fatalf("正确的 hysteria2 配置应通过检查: %v", err)
	}
}

// TestCheckConfigSyntaxHysteria2SNIMustBeString：sni 字段类型错误应报错。
func TestCheckConfigSyntaxHysteria2SNIMustBeString(t *testing.T) {
	config := `mixed-port: 1
proxies:
  - name: test
    type: hysteria2
    server: hy2.example.invalid
    port: 443
    password: test-pass
    sni: 12345
`
	err := CheckConfigSyntax(config)
	if err == nil {
		t.Fatalf("hysteria2 的非字符串 sni 应被拒绝")
	}
	if !strings.Contains(err.Error(), "sni") || !strings.Contains(err.Error(), "字符串") {
		t.Fatalf("错误应明确指出 sni 应为字符串，实际 %v", err)
	}
}

// TestProxyEntryNameScalarsAreVerifierCompatible：名称标量的序列化风格回归
// （attempt 2 返工根因）。统一生成器接入后，含空格或 ` #` 的名称曾以 YAML
// 单引号输出（`'香港 #2'`），而注册验收脚本对名称只剥双引号——断言因此失败。
// 现在白名单内 plain、白名单外一律双引号，与导出旧路径同一口径；
// 名称本身逐字不变（真实 YAML 解析回读相等）。
func TestProxyEntryNameScalarsAreVerifierCompatible(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolVMess,
		Server:   nodeconfig.Endpoint{Host: "vm.example.invalid", Port: 443},
		VMess:    &nodeconfig.VMessOptions{UUID: "11112222-3333-4444-5555-666677778888"},
	}
	cases := []struct {
		name     string
		wantLine string // 首行 `- name:` 之后期望的原文（含引号风格）
	}{
		{name: "香港", wantLine: "name: 香港"},
		{name: "香港 #2", wantLine: `name: "香港 #2"`},
		{name: "香港 #3", wantLine: `name: "香港 #3"`},
		{name: "@香港", wantLine: `name: "@香港"`},
		{name: `"香港"`, wantLine: `name: "\"香港\""`},
		{name: "true", wantLine: `name: "true"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lines, err := ProxyEntry(cfg, tc.name, true)
			if err != nil {
				t.Fatalf("ProxyEntry 失败: %v", err)
			}
			first := strings.TrimPrefix(lines[0], "  - ")
			if first != tc.wantLine {
				t.Fatalf("名称标量风格不符：got %q want %q", first, tc.wantLine)
			}
			// 名称逐字不变：条目作为 YAML 解析回读，name 必须等于原值。
			entry := mustProxyMap(t, lines)
			if got := wantField(t, entry, "name"); got != tc.name {
				t.Fatalf("YAML 解析回读名称逐字不等：got %q want %q", got, tc.name)
			}
		})
	}
}

// TestBuildConfigNameScalarsAreVerifierCompatible：检查路径内核配置同名口径。
func TestBuildConfigNameScalarsAreVerifierCompatible(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolVMess,
		Server:   nodeconfig.Endpoint{Host: "vm2.example.invalid", Port: 443},
		VMess:    &nodeconfig.VMessOptions{UUID: "11112222-3333-4444-5555-666677778888"},
	}
	config, err := BuildConfig(NodeSpec{ID: "n", Protocol: "vmess", Host: "vm2.example.invalid", Port: 443, Config: cfg}, 18092)
	if err != nil {
		t.Fatalf("BuildConfig 失败: %v", err)
	}
	if !strings.Contains(config, "- name: ipcheck-node\n") {
		t.Fatalf("检查配置的固定名称应为 plain 标量:\n%s", config)
	}
}

// TestProxyEntryHysteria2UsesSNINotServerName：回归测试——mihomo v1.19.14 的
// Hysteria2Option 只认 sni 字段，servername 会被静默忽略。
func TestProxyEntryHysteria2UsesSNINotServerName(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolHysteria2,
		Server:   nodeconfig.Endpoint{Host: "hy2.example.invalid", Port: 443},
		TLS:      nodeconfig.TLSOptions{ServerName: "hy2-sni.example.invalid"},
		Hysteria2: &nodeconfig.Hysteria2Options{
			Password:    "synthetic-password",
			HopInterval: "30s",
		},
	}
	lines, err := ProxyEntry(cfg, "ipcheck-node", false)
	if err != nil {
		t.Fatalf("ProxyEntry 失败: %v", err)
	}
	content := strings.Join(lines, "\n")
	if !strings.Contains(content, "sni: hy2-sni.example.invalid") {
		t.Fatalf("hysteria2 必须输出 sni 字段:\n%s", content)
	}
	if strings.Contains(content, "servername:") {
		t.Fatalf("hysteria2 不应输出 servername 字段（mihomo 会忽略它）:\n%s", content)
	}
}

// TestProxyEntryHysteria2HopIntervalIsInteger：回归测试——mihomo v1.19.14 的
// Hysteria2Option.HopInterval 是 int 类型，输出 "30s" 会导致解析失败。
func TestProxyEntryHysteria2HopIntervalIsInteger(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolHysteria2,
		Server:   nodeconfig.Endpoint{Host: "hy2.example.invalid", Port: 443},
		Hysteria2: &nodeconfig.Hysteria2Options{
			Password:    "synthetic-password",
			HopInterval: "30s",
		},
	}
	entry := mustEntry(t, cfg, "ipcheck-node", false)
	hopInterval := wantField(t, entry, "hop-interval")
	if intValue, ok := hopInterval.(int); !ok || intValue != 30 {
		t.Fatalf("hop-interval 应为整数 30，实际 %v（类型 %T）", hopInterval, hopInterval)
	}
}

// TestProxyEntryHysteria2RejectsNonWholeSecondHopInterval：非整秒的 hop-interval
// 无法输出为 mihomo 能解析的整数，应显式拒绝而不是静默降级。
func TestProxyEntryHysteria2RejectsNonWholeSecondHopInterval(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolHysteria2,
		Server:   nodeconfig.Endpoint{Host: "hy2.example.invalid", Port: 443},
		Hysteria2: &nodeconfig.Hysteria2Options{
			Password:    "synthetic-password",
			HopInterval: "500ms",
		},
	}
	_, err := ProxyEntry(cfg, "ipcheck-node", false)
	if err == nil {
		t.Fatalf("非整秒的 hop-interval 应报错")
	}
	if !strings.Contains(err.Error(), "整数秒") {
		t.Fatalf("错误应明确说明「整数秒」要求，实际 %v", err)
	}
}

// TestProxyEntryHysteria2ParsesMinuteInterval：常见的 "1m"、"2m" 应正确转换为 60、120 秒。
func TestProxyEntryHysteria2ParsesMinuteInterval(t *testing.T) {
	cases := []struct {
		input string
		want  int
	}{
		{"1m", 60},
		{"2m", 120},
		{"90s", 90},
		{"1m30s", 90},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			cfg := &nodeconfig.RuntimeConfig{
				Version:  nodeconfig.SchemaVersion,
				Protocol: nodeconfig.ProtocolHysteria2,
				Server:   nodeconfig.Endpoint{Host: "hy2.example.invalid", Port: 443},
				Hysteria2: &nodeconfig.Hysteria2Options{
					Password:    "synthetic-password",
					HopInterval: tc.input,
				},
			}
			entry := mustEntry(t, cfg, "ipcheck-node", false)
			got := wantField(t, entry, "hop-interval")
			if got != tc.want {
				t.Fatalf("hop-interval %q 应解析为 %d 秒，实际 %v", tc.input, tc.want, got)
			}
		})
	}
}

// TestBuildConfigHysteria2UsesUnifiedGenerator：回归测试——检查路径（BuildConfig）
// 与导出路径（export.Build）共用统一生成器，Hysteria2 输出 sni + 整数 hop-interval。
func TestBuildConfigHysteria2UsesUnifiedGenerator(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolHysteria2,
		Server:   nodeconfig.Endpoint{Host: "hy2-check.example.invalid", Port: 443},
		TLS:      nodeconfig.TLSOptions{ServerName: "hy2-check-sni.example.invalid"},
		Hysteria2: &nodeconfig.Hysteria2Options{
			Password:    "synthetic-check-password",
			HopInterval: "45s",
			Ports:       []nodeconfig.PortRange{{Start: 10000, End: 20000}},
		},
	}
	node := NodeSpec{
		ID: "check-node", Name: "检查节点", Protocol: "hysteria2",
		Host: "hy2-check.example.invalid", Port: 443,
		Config: cfg,
	}
	config, err := BuildConfig(node, 18099)
	if err != nil {
		t.Fatalf("BuildConfig 失败: %v", err)
	}
	// 统一生成器路径：Hysteria2 必须输出 sni，不输出 servername。
	if !strings.Contains(config, "sni: hy2-check-sni.example.invalid") {
		t.Fatalf("BuildConfig 应输出 sni 字段:\n%s", config)
	}
	if strings.Contains(config, "servername:") {
		t.Fatalf("BuildConfig 不应输出 servername 字段:\n%s", config)
	}
	// hop-interval 应为整数 45，不是字符串 "45s"。
	if !strings.Contains(config, "hop-interval: 45\n") {
		t.Fatalf("BuildConfig 应输出整数 hop-interval:\n%s", config)
	}
	if strings.Contains(config, "hop-interval: 45s") {
		t.Fatalf("BuildConfig 不应输出字符串 hop-interval:\n%s", config)
	}
	// 离线语法自检应通过。
	if err := CheckConfigSyntax(config); err != nil {
		t.Fatalf("生成的配置应通过离线语法检查: %v", err)
	}
}
