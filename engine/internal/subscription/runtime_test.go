package subscription

import (
	"errors"
	"strings"
	"testing"

	"ipcheck/engine/internal/nodeconfig"
)

// 合成夹具：字段与 mihomo/Clash 订阅同形，UUID、密码、公钥均为假值，
// 不含任何真实订阅地址、节点凭据或用户配置。
const runtimeFixture = `proxies:
  - name: "WS-01"
    type: vless
    server: ws.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    udp: true
    tls: true
    servername: cdn.example.com
    alpn: [h2, http/1.1]
    skip-cert-verify: true
    client-fingerprint: chrome
    network: ws
    ws-opts:
      path: /ray
      headers:
        Host: ws.example.com
  - name: "REALITY-02"
    type: vless
    server: reality.example.com
    port: 443
    uuid: 22222222-3333-4444-5555-666666666666
    tls: true
    flow: xtls-rprx-vision
    servername: www.example.com
    network: tcp
    client-fingerprint: firefox
    reality-opts:
      public-key: cHVibGljLWtleS1zeW50aGV0aWM
      short-id: "0123abcd"
  - name: "HY2-03"
    type: hysteria2
    server: hy.example.com
    port: 443
    password: "hy2-pass-003"
    udp: true
    sni: hy.example.com
    fingerprint: "aa11bb22cc33"
    ports: "20000-30000"
    mport: "20000-25000,25001-30000"
    hop-interval: 30
    obfs: salamander
    obfs-password: "obfs-pass-003"
    alpn: [h3]
  - name: "HY2-CONFLICT"
    type: hysteria2
    server: hy2.example.com
    port: 443
    password: "hy2-pass-004"
    ports: "20000-30000"
    mport: "40000-41000"
  - name: "SS-05"
    type: ss
    server: ss.example.com
    port: 8388
    cipher: aes-256-gcm
    password: "ss-pass-005"
  - name: "VM-06"
    type: vmess
    server: vm.example.com
    port: 443
    uuid: 33333333-4444-5555-6666-777777777777
    alterId: 0
    cipher: auto
    network: ws
    tls: true
    servername: vm.example.com
    ws-opts:
      path: /vm
  - name: "TJ-07"
    type: trojan
    server: tj.example.com
    port: 443
    password: "tj-pass-007"
    sni: tj.example.com
`

func findConfig(t *testing.T, configs []nodeconfig.RuntimeConfig, name string) nodeconfig.RuntimeConfig {
	t.Helper()
	for _, cfg := range configs {
		if cfg.Name == name {
			return cfg
		}
	}
	t.Fatalf("找不到节点 %q（共 %d 条）", name, len(configs))
	return nodeconfig.RuntimeConfig{}
}

func TestParseClashYAMLConfigsNormalizeVLESSAndHysteria2(t *testing.T) {
	configs, issues, err := ParsePayloadConfigs([]byte(runtimeFixture))
	if err != nil {
		t.Fatalf("合成 YAML 应可解析: %v", err)
	}
	if len(configs) != 6 {
		t.Fatalf("6 条受支持条目应产出 6 份配置，实际 %d；问题项 %+v", len(configs), issues)
	}
	if len(issues) != 1 {
		t.Fatalf("应只有 1 条冲突问题，实际 %d: %+v", len(issues), issues)
	}
	conflict := issues[0]
	if conflict.Kind != "conflicting_field" || conflict.Field != "mport" {
		t.Fatalf("冲突问题应定位 mport 字段: %+v", conflict)
	}
	if conflict.Line != lineOf(t, runtimeFixture, `mport: "40000-41000"`) {
		t.Fatalf("冲突问题行号不正确: %d", conflict.Line)
	}
	if strings.Contains(conflict.Reason, "40000") || strings.Contains(conflict.Reason, "hy2-pass-004") {
		t.Fatalf("诊断不得回显参数值: %s", conflict.Reason)
	}

	ws := findConfig(t, configs, "WS-01")
	if ws.Protocol != "vless" || ws.Version != 1 {
		t.Fatalf("VLESS 配置协议/版本不正确: %+v", ws)
	}
	if !ws.TLS.Enabled || ws.TLS.ServerName != "cdn.example.com" || !ws.TLS.SkipCertVerify {
		t.Fatalf("VLESS TLS 参数未保留: %+v", ws.TLS)
	}
	if ws.TLS.ClientFingerprint != "chrome" || ws.TLS.CertificateFingerprint != "" {
		t.Fatalf("client-fingerprint 与证书摘要必须区分: %+v", ws.TLS)
	}
	if len(ws.TLS.ALPN) != 2 || ws.TLS.ALPN[0] != "h2" || ws.TLS.ALPN[1] != "http/1.1" {
		t.Fatalf("ALPN 未保留: %+v", ws.TLS.ALPN)
	}
	if ws.Transport.Type != "ws" || ws.Transport.WebSocket == nil || ws.Transport.WebSocket.Path != "/ray" {
		t.Fatalf("WS 传输参数未保留: %+v", ws.Transport)
	}
	if ws.Transport.WebSocket.Headers["Host"] != "ws.example.com" {
		t.Fatalf("WS Host 头未保留: %+v", ws.Transport.WebSocket.Headers)
	}
	if ws.VLESS == nil || !ws.VLESS.UDP {
		t.Fatalf("VLESS UDP 未保留: %+v", ws.VLESS)
	}

	reality := findConfig(t, configs, "REALITY-02")
	if reality.Reality == nil || reality.Reality.PublicKey != "cHVibGljLWtleS1zeW50aGV0aWM" || reality.Reality.ShortID != "0123abcd" {
		t.Fatalf("REALITY 参数未保留: %+v", reality.Reality)
	}
	if reality.VLESS == nil || reality.VLESS.Flow != "xtls-rprx-vision" {
		t.Fatalf("Vision flow 未保留: %+v", reality.VLESS)
	}
	if reality.Transport.Type != "tcp" || reality.TLS.ClientFingerprint != "firefox" {
		t.Fatalf("REALITY 传输/client 指纹未保留: %+v", reality)
	}

	hy2 := findConfig(t, configs, "HY2-03")
	if hy2.Hysteria2 == nil || hy2.Hysteria2.Password != "hy2-pass-003" {
		t.Fatalf("Hysteria2 密码未保留: %+v", hy2.Hysteria2)
	}
	if hy2.TLS.ServerName != "hy.example.com" || hy2.TLS.CertificateFingerprint != "aa11bb22cc33" {
		t.Fatalf("Hysteria2 sni/证书摘要未保留: %+v", hy2.TLS)
	}
	if len(hy2.Hysteria2.Ports) != 1 || hy2.Hysteria2.Ports[0].Start != 20000 || hy2.Hysteria2.Ports[0].End != 30000 {
		t.Fatalf("ports 与等价 mport 应合并为同一集合: %+v", hy2.Hysteria2.Ports)
	}
	if hy2.Hysteria2.HopInterval != "30s" {
		t.Fatalf("hop-interval 未规范化: %q", hy2.Hysteria2.HopInterval)
	}
	if hy2.Hysteria2.Obfs != "salamander" || hy2.Hysteria2.ObfsPassword != "obfs-pass-003" {
		t.Fatalf("obfs 参数未保留: %+v", hy2.Hysteria2)
	}
	if len(hy2.TLS.ALPN) != 1 || hy2.TLS.ALPN[0] != "h3" {
		t.Fatalf("Hysteria2 ALPN 未保留: %+v", hy2.TLS.ALPN)
	}

	ss := findConfig(t, configs, "SS-05")
	if ss.Protocol != "ss" || ss.Shadowsocks == nil || ss.Shadowsocks.Method != "aes-256-gcm" || ss.Shadowsocks.Password != "ss-pass-005" {
		t.Fatalf("SS 旧协议行为未保留: %+v", ss)
	}

	vm := findConfig(t, configs, "VM-06")
	if vm.Protocol != "vmess" || vm.VMess == nil || vm.VMess.UUID == "" || vm.VMess.AlterID != 0 {
		t.Fatalf("VMess 参数未保留: %+v", vm)
	}
	if vm.Transport.Type != "ws" || vm.Transport.WebSocket == nil || vm.Transport.WebSocket.Path != "/vm" || vm.TLS.ServerName != "vm.example.com" {
		t.Fatalf("VMess WS/TLS 参数未保留: %+v", vm)
	}

	tj := findConfig(t, configs, "TJ-07")
	if tj.Protocol != "trojan" || tj.Trojan == nil || tj.Trojan.Password != "tj-pass-007" || !tj.TLS.Enabled || tj.TLS.ServerName != "tj.example.com" {
		t.Fatalf("Trojan 参数未保留: %+v", tj)
	}
}

func TestParseURIConfigVLESSWebSocketTLS(t *testing.T) {
	raw := "vless://11111111-2222-3333-4444-555555555555@ws.example.com:443" +
		"?encryption=none&security=tls&type=ws&sni=cdn.example.com&host=ws.example.com" +
		"&path=%2Fray&alpn=h2%2Chttp%2F1.1&fp=chrome&allowInsecure=1#WS-01"
	cfg, err := ParseURIConfig(raw)
	if err != nil {
		t.Fatalf("VLESS WS+TLS 链接应可解析: %v", err)
	}
	if cfg.Protocol != "vless" || cfg.Server.Host != "ws.example.com" || cfg.Server.Port != 443 {
		t.Fatalf("接入点不正确: %+v", cfg.Server)
	}
	if !cfg.TLS.Enabled || cfg.TLS.ServerName != "cdn.example.com" || !cfg.TLS.SkipCertVerify {
		t.Fatalf("TLS 参数不正确: %+v", cfg.TLS)
	}
	if cfg.TLS.ClientFingerprint != "chrome" || cfg.TLS.CertificateFingerprint != "" {
		t.Fatalf("URI 的 fp 应映射为 client-fingerprint: %+v", cfg.TLS)
	}
	if cfg.Transport.Type != "ws" || cfg.Transport.WebSocket == nil || cfg.Transport.WebSocket.Path != "/ray" {
		t.Fatalf("WS 参数不正确: %+v", cfg.Transport)
	}
	if cfg.Transport.WebSocket.Headers["Host"] != "ws.example.com" {
		t.Fatalf("WS Host 应来自 host 参数: %+v", cfg.Transport.WebSocket.Headers)
	}
	if cfg.VLESS == nil || cfg.VLESS.UUID == "" || cfg.VLESS.Flow != "" {
		t.Fatalf("VLESS 参数不正确: %+v", cfg.VLESS)
	}
}

func TestParseURIConfigVLESSRealityVision(t *testing.T) {
	raw := "vless://22222222-3333-4444-5555-666666666666@reality.example.com:443" +
		"?encryption=none&security=reality&type=tcp&sni=www.example.com&fp=firefox" +
		"&pbk=cHVibGljLWtleS1zeW50aGV0aWM&sid=0123abcd&flow=xtls-rprx-vision#REALITY-02"
	cfg, err := ParseURIConfig(raw)
	if err != nil {
		t.Fatalf("VLESS REALITY 链接应可解析: %v", err)
	}
	if cfg.Reality == nil || cfg.Reality.PublicKey != "cHVibGljLWtleS1zeW50aGV0aWM" || cfg.Reality.ShortID != "0123abcd" {
		t.Fatalf("REALITY 参数不正确: %+v", cfg.Reality)
	}
	if cfg.VLESS == nil || cfg.VLESS.Flow != "xtls-rprx-vision" {
		t.Fatalf("Vision flow 不正确: %+v", cfg.VLESS)
	}
	if cfg.Transport.Type != "tcp" || !cfg.TLS.Enabled || cfg.TLS.ClientFingerprint != "firefox" {
		t.Fatalf("REALITY 传输/TLS 不正确: %+v", cfg)
	}
}

func TestParseURIConfigVLESSPlainTCPIsNotADowngrade(t *testing.T) {
	cfg, err := ParseURIConfig("vless://11111111-2222-3333-4444-555555555555@plain.example.com:80?encryption=none&type=tcp#PLAIN")
	if err != nil {
		t.Fatalf("显式无 TLS 的 VLESS TCP 应可解析: %v", err)
	}
	if cfg.TLS.Enabled || cfg.Transport.Type != "tcp" {
		t.Fatalf("显式 TCP 明文配置被改写: %+v", cfg)
	}
}

func TestParseURIConfigHysteria2PortsAndAliases(t *testing.T) {
	raw := "hysteria2://hy2-pass-003@hy.example.com:443" +
		"?sni=hy.example.com&pinSHA256=aa11bb22cc33&mport=20000-30000" +
		"&obfs=salamander&obfs-password=obfs-pass-003&alpn=h3#HY2-03"
	cfg, err := ParseURIConfig(raw)
	if err != nil {
		t.Fatalf("Hysteria2 链接应可解析: %v", err)
	}
	if cfg.Hysteria2 == nil || cfg.Hysteria2.Password != "hy2-pass-003" {
		t.Fatalf("Hysteria2 密码不正确: %+v", cfg.Hysteria2)
	}
	if cfg.TLS.ServerName != "hy.example.com" || cfg.TLS.CertificateFingerprint != "aa11bb22cc33" {
		t.Fatalf("Hysteria2 sni/pinSHA256 不正确: %+v", cfg.TLS)
	}
	if len(cfg.Hysteria2.Ports) != 1 || cfg.Hysteria2.Ports[0].Start != 20000 || cfg.Hysteria2.Ports[0].End != 30000 {
		t.Fatalf("mport 应规范化为 ports: %+v", cfg.Hysteria2.Ports)
	}
	if cfg.Hysteria2.Obfs != "salamander" || cfg.Hysteria2.ObfsPassword != "obfs-pass-003" {
		t.Fatalf("obfs 参数不正确: %+v", cfg.Hysteria2)
	}
}

func TestUnsupportedCombinationsAreReportedByFieldWithoutValues(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		field string
		code  string
		leak  string
	}{
		{
			name:  "gRPC 传输",
			raw:   "vless://11111111-2222-3333-4444-555555555555@ws.example.com:443?encryption=none&security=tls&type=grpc&serviceName=SyntheticService#X",
			field: "type",
			code:  "unsupported",
			leak:  "SyntheticService",
		},
		{
			name:  "ECH",
			raw:   "vless://11111111-2222-3333-4444-555555555555@ws.example.com:443?encryption=none&security=tls&type=ws&ech=cloudflare-ech#X",
			field: "ech",
			code:  "unsupported",
			leak:  "cloudflare-ech",
		},
		{
			name:  "额外加密",
			raw:   "vless://11111111-2222-3333-4444-555555555555@ws.example.com:443?encryption=aes-128-gcm&security=tls&type=ws#X",
			field: "encryption",
			code:  "unsupported",
			leak:  "aes-128-gcm",
		},
		{
			name:  "REALITY 缺公钥",
			raw:   "vless://11111111-2222-3333-4444-555555555555@reality.example.com:443?encryption=none&security=reality&type=tcp&flow=xtls-rprx-vision#X",
			field: "reality.publicKey",
			code:  "missing",
			leak:  "xtls-rprx-vision",
		},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			_, err := ParseURIConfig(item.raw)
			if err == nil {
				t.Fatalf("%s 应被拒绝", item.name)
			}
			var cfgErr *ConfigError
			if !errors.As(err, &cfgErr) {
				t.Fatalf("错误应为 *ConfigError，实际 %T: %v", err, err)
			}
			found := false
			for _, problem := range cfgErr.Problems {
				if problem.Field == item.field && problem.Code == item.code {
					found = true
				}
			}
			if !found {
				t.Fatalf("缺少字段级诊断 %s/%s: %+v", item.field, item.code, cfgErr.Problems)
			}
			if strings.Contains(err.Error(), item.leak) {
				t.Fatalf("诊断回显了参数值 %q: %s", item.leak, err.Error())
			}
		})
	}
}

func TestParsePayloadConfigsReportsUnsupportedYAMLFieldsWithLine(t *testing.T) {
	body := `proxies:
  - name: "GRPC-01"
    type: vless
    server: grpc.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    tls: true
    network: grpc
    grpc-opts:
      grpc-service-name: SyntheticService
  - name: "OK-02"
    type: ss
    server: ss.example.com
    port: 8388
    cipher: aes-256-gcm
    password: "ss-pass"
`
	configs, issues, err := ParsePayloadConfigs([]byte(body))
	if err != nil {
		t.Fatalf("整份内容不应失败: %v", err)
	}
	if len(configs) != 1 || configs[0].Name != "OK-02" {
		t.Fatalf("不支持条目不应影响其余条目: %+v", configs)
	}
	if len(issues) != 2 {
		t.Fatalf("network 与 grpc-opts 应各报一条，实际 %d: %+v", len(issues), issues)
	}
	if issues[0].Field != "network" || issues[0].Kind != "unsupported_field" {
		t.Fatalf("第一条应定位 network: %+v", issues[0])
	}
	if issues[0].Line != lineOf(t, body, "network: grpc") {
		t.Fatalf("network 行号不正确: %d", issues[0].Line)
	}
	if issues[1].Field != "grpc-opts" || issues[1].Line != lineOf(t, body, "grpc-opts:") {
		t.Fatalf("第二条应定位 grpc-opts: %+v", issues[1])
	}
	for _, issue := range issues {
		if strings.Contains(issue.Reason, "SyntheticService") || strings.Contains(issue.Reason, "grpc.example.com") {
			t.Fatalf("诊断不得回显参数值: %+v", issue)
		}
	}
}

func TestParsePayloadConfigsDeduplicatesByCanonicalIdentity(t *testing.T) {
	uri := "vless://11111111-2222-3333-4444-555555555555@ws.example.com:443?encryption=none&security=tls&type=ws&sni=cdn.example.com&path=%2Fa#A"
	body := strings.Join([]string{uri, uri}, "\n")
	configs, issues, err := ParsePayloadConfigs([]byte(body))
	if err != nil {
		t.Fatalf("URI 列表应可解析: %v", err)
	}
	if len(configs) != 1 {
		t.Fatalf("同一规范配置应去重，实际 %d", len(configs))
	}
	if len(issues) != 1 || issues[0].Kind != "duplicate" || issues[0].Line != 2 {
		t.Fatalf("重复项问题不正确: %+v", issues)
	}

	renamed := strings.Replace(uri, "#A", "#B", 1)
	merged := strings.Join([]string{uri, renamed}, "\n")
	configs, _, err = ParsePayloadConfigs([]byte(merged))
	if err != nil {
		t.Fatalf("改名后的 URI 应可解析: %v", err)
	}
	if len(configs) != 1 {
		t.Fatalf("显示名称不应改变规范身份，实际 %d 条", len(configs))
	}
}

func TestParseURIConfigHysteria2FingerprintAlias(t *testing.T) {
	cfg, err := ParseURIConfig("hysteria2://synthetic-pass@hy.example.com:443?fp=deadbeef&sni=hy.example.com#H")
	if err != nil {
		t.Fatalf("Hysteria2 fp 应可解析: %v", err)
	}
	if cfg.TLS.CertificateFingerprint != "deadbeef" || cfg.TLS.ClientFingerprint != "" {
		t.Fatalf("Hysteria2 的 fp 应按证书摘要归一: %+v", cfg.TLS)
	}

	_, err = ParseURIConfig("hysteria2://synthetic-pass@hy.example.com:443?pinSHA256=aa11&fp=bb22#H")
	var cfgErr *ConfigError
	if !errors.As(err, &cfgErr) {
		t.Fatalf("冲突的证书摘要应被拒绝: %v", err)
	}
	found := false
	for _, problem := range cfgErr.Problems {
		if problem.Field == "fp" && problem.Code == "conflict" {
			found = true
		}
	}
	if !found {
		t.Fatalf("应报告 fp 字段冲突: %+v", cfgErr.Problems)
	}
}

func TestParseURIConfigTrojanKeepsFullUserinfo(t *testing.T) {
	cfg, err := ParseURIConfig("trojan://user:pass@tj.example.com:443?sni=tj.example.com#T")
	if err != nil {
		t.Fatalf("Trojan 链接应可解析: %v", err)
	}
	if cfg.Trojan == nil || cfg.Trojan.Password != "user:pass" {
		t.Fatalf("Trojan 凭据应保留完整 userinfo: %+v", cfg.Trojan)
	}
}
