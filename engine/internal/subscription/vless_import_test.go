package subscription

import (
	"encoding/base64"
	"strings"
	"testing"
)

// vless 摘要导入回归：URI 三入口（粘贴/文件/URL 共用 ParsePayload）应把
// VLESS WS+TLS 与 TCP+REALITY+Vision 完整导入——摘要字段可用、规范配置
// 配对成功；不支持组合按字段名+行号报告，不静默降级；去重按连接语义身份。

const vlessWSFixture = "vless://11111111-2222-3333-4444-555555555555@ws.example.com:443" +
	"?encryption=none&security=tls&type=ws&sni=cdn.example.com&host=ws.example.com" +
	"&path=%2Fsynthetic-path&fp=chrome#WS-合成"

const vlessRealityFixture = "vless://22222222-3333-4444-5555-666666666666@reality.example.com:443" +
	"?encryption=none&security=reality&type=tcp&sni=www.example.com&fp=firefox" +
	"&pbk=cHVibGljLWtleS1zeW50aGV0aWM&sid=0123abcd&flow=xtls-rprx-vision#REALITY-合成"

func TestParsePayloadVLESSWebSocketTLSEntry(t *testing.T) {
	nodes, issues, err := ParsePayload([]byte(vlessWSFixture))
	if err != nil {
		t.Fatalf("粘贴入口导入 VLESS WS+TLS 不应失败: %v", err)
	}
	if len(nodes) != 1 || len(issues) != 0 {
		t.Fatalf("应恰好导入 1 个节点且无问题，实际 %d 节点 / issues %+v", len(nodes), issues)
	}
	node := nodes[0]
	if node.Protocol != "vless" || node.Host != "ws.example.com" || node.Port != 443 {
		t.Fatalf("摘要接入点不正确: %+v", node)
	}
	if node.Transport != "ws" || !node.TLS {
		t.Fatalf("摘要 transport/TLS 不正确: %+v", node)
	}
	if node.Credential != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("摘要凭据应为 uuid: %q", node.Credential)
	}
	if node.Config == nil {
		t.Fatal("规范配置应配对成功，不能静默降级")
	}
	if node.Config.Transport.WebSocket == nil || node.Config.Transport.WebSocket.Path != "/synthetic-path" {
		t.Fatalf("WS path 应进入规范配置: %+v", node.Config.Transport)
	}
	if node.Config.TLS.ServerName != "cdn.example.com" || !node.Config.TLS.Enabled {
		t.Fatalf("SNI/TLS 应进入规范配置: %+v", node.Config.TLS)
	}
}

func TestParsePayloadVLESSRealityVisionEntry(t *testing.T) {
	nodes, issues, err := ParsePayload([]byte(vlessRealityFixture))
	if err != nil {
		t.Fatalf("粘贴入口导入 VLESS TCP+REALITY+Vision 不应失败: %v", err)
	}
	if len(nodes) != 1 || len(issues) != 0 {
		t.Fatalf("应恰好导入 1 个节点且无问题，实际 %d 节点 / issues %+v", len(nodes), issues)
	}
	node := nodes[0]
	if node.Protocol != "vless" || node.Transport != "tcp" || !node.TLS {
		t.Fatalf("摘要 transport/TLS 不正确: %+v", node)
	}
	if node.Config == nil {
		t.Fatal("规范配置应配对成功，不能静默降级")
	}
	if node.Config.Reality == nil || node.Config.Reality.PublicKey != "cHVibGljLWtleS1zeW50aGV0aWM" || node.Config.Reality.ShortID != "0123abcd" {
		t.Fatalf("REALITY 应进入规范配置: %+v", node.Config.Reality)
	}
	if node.Config.VLESS == nil || node.Config.VLESS.Flow != "xtls-rprx-vision" {
		t.Fatalf("Vision flow 应进入规范配置: %+v", node.Config.VLESS)
	}
}

// base64 整份订阅与多行内容同样要能导入 vless（与 ss/vmess 同口径）。
func TestParsePayloadVLESSInsideBase64AndMultiline(t *testing.T) {
	multiline := strings.Join([]string{
		"# 注释",
		vlessWSFixture,
		vlessRealityFixture,
		"",
	}, "\n")
	encoded := base64.StdEncoding.EncodeToString([]byte(multiline))
	for name, body := range map[string]string{"plain": multiline, "base64": encoded} {
		nodes, issues, err := ParsePayload([]byte(body))
		if err != nil {
			t.Fatalf("%s 入口解析失败: %v", name, err)
		}
		if len(nodes) != 2 || len(issues) != 0 {
			t.Fatalf("%s 应导入 2 个 vless 节点，实际 %d / issues %+v", name, len(nodes), issues)
		}
		if nodes[0].Protocol != "vless" || nodes[1].Protocol != "vless" {
			t.Fatalf("%s 协议应为 vless: %+v %+v", name, nodes[0], nodes[1])
		}
	}
}

func TestParsePayloadVLESSUnsupportedParamsReportedByFieldAndLine(t *testing.T) {
	cases := []struct {
		name  string
		raw   string
		field string
		kind  string
		leak  string
	}{
		{
			name:  "gRPC 传输",
			raw:   "vless://11111111-2222-3333-4444-555555555555@us.example.com:443?encryption=none&security=tls&type=grpc&serviceName=SyntheticServiceName#X",
			field: "type",
			kind:  "unsupported_field",
			leak:  "SyntheticServiceName",
		},
		{
			name:  "额外加密",
			raw:   "vless://11111111-2222-3333-4444-555555555555@us.example.com:443?encryption=aes-128-gcm&security=tls&type=ws#X",
			field: "encryption",
			kind:  "unsupported_field",
			leak:  "aes-128-gcm",
		},
		{
			name:  "TCP 头部伪装",
			raw:   "vless://11111111-2222-3333-4444-555555555555@us.example.com:80?encryption=none&type=tcp&host=disguise.example.com#X",
			field: "host",
			kind:  "unsupported_field",
			leak:  "disguise.example.com",
		},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			nodes, issues, err := ParsePayload([]byte(item.raw))
			if err != nil {
				t.Fatalf("整份不应失败: %v", err)
			}
			if len(nodes) != 1 {
				t.Fatalf("摘要节点仍应保留（不静默降级也不丢节点），实际 %d", len(nodes))
			}
			if nodes[0].Config != nil {
				t.Fatal("不支持组合不能配对出规范配置")
			}
			if len(issues) == 0 {
				t.Fatal("必须按字段报告问题，不能静默丢弃")
			}
			found := false
			for _, issue := range issues {
				if issue.Field == item.field {
					found = true
					if issue.Kind != item.kind {
						t.Fatalf("问题类型应为 %s，实际 %s", item.kind, issue.Kind)
					}
					if issue.Line != 1 {
						t.Fatalf("行号应为 1，实际 %d", issue.Line)
					}
				}
				if strings.Contains(issue.Reason, item.leak) {
					t.Fatalf("问题描述泄漏了参数值: %s", issue.Reason)
				}
			}
			if !found {
				t.Fatalf("应报告字段 %s 的问题: %+v", item.field, issues)
			}
		})
	}
}

// 去重按连接语义身份：同 host:port 只差一个 WS path 是两个节点；参数完全
// 相同才是重复。
func TestParsePayloadVLESSDedupByConnectionSemantics(t *testing.T) {
	sameEverything := strings.Join([]string{vlessWSFixture, vlessWSFixture}, "\n")
	nodes, issues, err := ParsePayload([]byte(sameEverything))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("参数完全相同应去重为 1 个节点，实际 %d", len(nodes))
	}
	if len(issues) != 1 || issues[0].Kind != "duplicate" || issues[0].Line != 2 {
		t.Fatalf("重复项应报告 duplicate 且行号为 2: %+v", issues)
	}

	differentPath := strings.Join([]string{
		vlessWSFixture,
		strings.Replace(vlessWSFixture, "%2Fsynthetic-path", "%2Fother-path", 1),
	}, "\n")
	nodes, issues, err = ParsePayload([]byte(differentPath))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(nodes) != 2 || len(issues) != 0 {
		t.Fatalf("只差 WS path 的两条 VLESS 都应保留，实际 %d 节点 / issues %+v", len(nodes), issues)
	}
	if nodes[0].Fingerprint == nodes[1].Fingerprint {
		t.Fatal("不同 WS path 的指纹不应相同")
	}
}

func TestParseClashYAMLEntryVLESSSummaryAndConfig(t *testing.T) {
	yamlBody := `proxies:
  - name: "VLESS-WS"
    type: vless
    server: ws.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    tls: true
    servername: cdn.example.com
    network: ws
    ws-opts:
      path: /synthetic-yaml-path
      headers:
        Host: ws.example.com
  - name: "VLESS-REALITY"
    type: vless
    server: reality.example.com
    port: 443
    uuid: 22222222-3333-4444-5555-666666666666
    tls: true
    servername: www.example.com
    client-fingerprint: firefox
    reality-opts:
      public-key: cHVibGljLWtleS1zeW50aGV0aWM
      short-id: "0123abcd"
    flow: xtls-rprx-vision
`
	nodes, issues, err := ParsePayload([]byte(yamlBody))
	if err != nil {
		t.Fatalf("YAML 入口导入 vless 不应失败: %v", err)
	}
	if len(nodes) != 2 || len(issues) != 0 {
		t.Fatalf("应导入 2 个节点且无问题，实际 %d / issues %+v", len(nodes), issues)
	}
	ws, reality := nodes[0], nodes[1]
	if ws.Protocol != "vless" || ws.Transport != "ws" || !ws.TLS {
		t.Fatalf("WS 摘要不正确: %+v", ws)
	}
	if ws.Config == nil || ws.Config.Transport.WebSocket == nil || ws.Config.Transport.WebSocket.Path != "/synthetic-yaml-path" {
		t.Fatalf("YAML ws-opts 应进入规范配置: %+v", ws.Config)
	}
	if reality.Config == nil || reality.Config.Reality == nil || reality.Config.Reality.PublicKey != "cHVibGljLWtleS1zeW50aGV0aWM" {
		t.Fatalf("YAML reality-opts 应进入规范配置: %+v", reality.Config)
	}
	if reality.Config.VLESS == nil || reality.Config.VLESS.Flow != "xtls-rprx-vision" {
		t.Fatalf("YAML flow 应进入规范配置: %+v", reality.Config)
	}
	if reality.Transport != "tcp" {
		t.Fatalf("YAML 未写 network 时 transport 应缺省 tcp，实际 %q", reality.Transport)
	}
}

func TestParseClashYAMLEntryVLESSDedupAndUnsupportedByLine(t *testing.T) {
	yamlBody := `proxies:
  - name: "A"
    type: vless
    server: v.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    tls: true
    network: ws
    ws-opts:
      path: /path-one
  - name: "B"
    type: vless
    server: v.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    tls: true
    network: ws
    ws-opts:
      path: /path-two
  - name: "C"
    type: vless
    server: v.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    tls: true
    network: grpc
    grpc-opts:
      grpc-service-name: SyntheticGrpcService
`
	nodes, issues, err := ParsePayload([]byte(yamlBody))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(nodes) != 3 {
		t.Fatalf("摘要可用的条目都应保留（gRPC 条目带问题入库待刷新），实际 %d: %+v", len(nodes), issues)
	}
	var grpcIssue *Issue
	for index, issue := range issues {
		if issue.Field == "network" {
			grpcIssue = &issues[index]
		}
	}
	if grpcIssue == nil {
		t.Fatalf("gRPC 组合应按字段报告: %+v", issues)
	}
	if grpcIssue.Kind != "unsupported_field" {
		t.Fatalf("问题类型应为 unsupported_field，实际 %s", grpcIssue.Kind)
	}
	// 字段级诊断定位到 network: grpc 所在行，而不是条目起始行。
	if grpcIssue.Line != lineOf(t, yamlBody, "network: grpc") {
		t.Fatalf("gRPC 字段行号应为 %d，实际 %d", lineOf(t, yamlBody, "network: grpc"), grpcIssue.Line)
	}
	if strings.Contains(grpcIssue.Reason, "SyntheticGrpcService") {
		t.Fatalf("问题描述泄漏了参数值: %s", grpcIssue.Reason)
	}
}

// attempt 2 回归：Clash YAML 只写 servername/sni 而未显式 tls:true 时，摘要与
// 规范层必须同判为 TLS——此前摘要推导 TLS=true、规范层产出明文 canonical
// （SNI 被 Normalize 静默清空），两层执行参数不一致。
func TestParseClashYAMLEntryVLESSServerNameOnlyImpliesTLS(t *testing.T) {
	cases := []struct {
		name    string
		sniLine string
	}{
		{name: "servername-only", sniLine: "    servername: cdn.example.com"},
		{name: "sni-only", sniLine: "    sni: cdn.example.com"},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			yamlBody := `proxies:
  - name: "SNI-ONLY-E2E"
    type: vless
    server: ws.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    network: ws
    ws-opts:
      path: /synthetic-path
` + item.sniLine + "\n"
			nodes, issues, err := ParsePayload([]byte(yamlBody))
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			if len(nodes) != 1 || len(issues) != 0 {
				t.Fatalf("应导入 1 个节点且无问题，实际 %d / issues %+v", len(nodes), issues)
			}
			node := nodes[0]
			if !node.TLS {
				t.Fatalf("摘要应推导 TLS=true: %+v", node)
			}
			if node.Config == nil {
				t.Fatal("规范配置应配对成功，不能静默降级")
			}
			if !node.Config.TLS.Enabled {
				t.Fatalf("规范配置应推导 TLS=true（不得产出明文 canonical）: %+v", node.Config.TLS)
			}
			if node.Config.TLS.ServerName != "cdn.example.com" {
				t.Fatalf("SNI 应保留在规范配置中，实际 %q", node.Config.TLS.ServerName)
			}
		})
	}
}

// 同口径适用于 vmess：servername-only 也是 TLS，两层一致。
func TestParseClashYAMLEntryVMESSServerNameOnlyImpliesTLS(t *testing.T) {
	yamlBody := `proxies:
  - name: "VMESS-SNI-ONLY"
    type: vmess
    server: vm.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    alterId: 0
    cipher: auto
    servername: cdn.example.com
`
	nodes, issues, err := ParsePayload([]byte(yamlBody))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(nodes) != 1 || len(issues) != 0 {
		t.Fatalf("应导入 1 个节点且无问题，实际 %d / issues %+v", len(nodes), issues)
	}
	node := nodes[0]
	if !node.TLS {
		t.Fatalf("vmess 摘要应推导 TLS=true: %+v", node)
	}
	if node.Config == nil || !node.Config.TLS.Enabled || node.Config.TLS.ServerName != "cdn.example.com" {
		t.Fatalf("vmess 规范配置应推导 TLS 并保留 SNI: %+v", node.Config)
	}
}

// 冲突边界：显式 tls:false 却携带 servername 属于声明自相矛盾——摘要忠实
// 保持 TLS=false，规范层报 conflicting_field(tls) 不产出配置，条目落库为
// incomplete 待刷新，两层不出现明文/加密 canonical 分叉。
func TestParseClashYAMLEntryVLESSExplicitTLSFalseWithSNIIsConflict(t *testing.T) {
	yamlBody := `proxies:
  - name: "TLS-FALSE-SNI"
    type: vless
    server: v.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    tls: false
    servername: cdn.example.com
`
	nodes, issues, err := ParsePayload([]byte(yamlBody))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("摘要可用条目应保留，实际 %d", len(nodes))
	}
	if nodes[0].TLS {
		t.Fatal("显式 tls:false 时摘要不得推导为 TLS=true")
	}
	if nodes[0].Config != nil {
		t.Fatal("声明矛盾不得产出 canonical 配置")
	}
	found := false
	for _, issue := range issues {
		if issue.Field == "tls" {
			found = true
			if issue.Kind != "conflicting_field" {
				t.Fatalf("问题类型应为 conflicting_field，实际 %s", issue.Kind)
			}
			if issue.Line != lineOf(t, yamlBody, "tls: false") {
				t.Fatalf("冲突应定位 tls 字段行 %d，实际 %d", lineOf(t, yamlBody, "tls: false"), issue.Line)
			}
		}
		if strings.Contains(issue.Reason, "cdn.example.com") {
			t.Fatalf("问题描述泄漏了参数值: %s", issue.Reason)
		}
	}
	if !found {
		t.Fatalf("应报告 tls 字段冲突: %+v", issues)
	}
}

// REALITY + servername（未显式 tls:true）也应推导为 TLS 并与 REALITY 一起
// 产出合法 canonical；REALITY/Vision 既有口径（reality-opts 必须配 TLS）不变。
func TestParseClashYAMLEntryVLESSRealityWithServerNameOnlyImpliesTLS(t *testing.T) {
	yamlBody := `proxies:
  - name: "REALITY-SNI-ONLY"
    type: vless
    server: reality.example.com
    port: 443
    uuid: 22222222-3333-4444-5555-666666666666
    servername: www.example.com
    client-fingerprint: firefox
    reality-opts:
      public-key: cHVibGljLWtleS1zeW50aGV0aWM
      short-id: "0123abcd"
    flow: xtls-rprx-vision
`
	nodes, issues, err := ParsePayload([]byte(yamlBody))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(nodes) != 1 || len(issues) != 0 {
		t.Fatalf("应导入 1 个节点且无问题，实际 %d / issues %+v", len(nodes), issues)
	}
	node := nodes[0]
	if !node.TLS || node.Config == nil {
		t.Fatalf("REALITY + servername-only 应推导 TLS 并配对成功: %+v", node)
	}
	if node.Config.Reality == nil || node.Config.Reality.PublicKey != "cHVibGljLWtleS1zeW50aGV0aWM" {
		t.Fatalf("REALITY 参数应保留: %+v", node.Config.Reality)
	}
	if !node.Config.TLS.Enabled || node.Config.TLS.ServerName != "www.example.com" {
		t.Fatalf("TLS 推导与 SNI 保留不正确: %+v", node.Config.TLS)
	}
}
