package export

// 统一生成器接入后的导出测试：同一份规范 RuntimeConfig 渲染进 YAML 导出，
// 字段保全与占位纪律与 kernel.ProxyEntry 逐项一致（生成器只此一处）。

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/kernel"
	"ipcheck/engine/internal/nodeconfig"
)

func runtimeVmessWS() *nodeconfig.RuntimeConfig {
	return &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolVMess,
		Server:   nodeconfig.Endpoint{Host: "export.example.invalid", Port: 443},
		TLS: nodeconfig.TLSOptions{
			Enabled:    true,
			ServerName: "export-sni.example.invalid",
			ALPN:       []string{"h2"},
		},
		Transport: nodeconfig.TransportOptions{
			Type: nodeconfig.TransportWebSocket,
			WebSocket: &nodeconfig.WebSocketOptions{
				Path: "/export-ws",
				Headers: map[string]string{
					"Host":         "export-route.example.invalid",
					"X-Auth-Token": "synthetic-export-token",
				},
			},
		},
		VMess: &nodeconfig.VMessOptions{UUID: "synthetic-export-uuid", AlterID: 4},
	}
}

func runtimeNode() Node {
	return Node{
		ID: "n1", Name: "节点甲", Protocol: "vmess",
		Host: "export.example.invalid", Port: 443,
		Runtime: runtimeVmessWS(),
	}
}

// TestBuildRuntimeNodePlaceholderKeepsFields：默认占位导出保留全部连接参数，
// 只遮蔽 uuid 与 WS 认证头值；Host 头/SNI/path 原样保留。
func TestBuildRuntimeNodePlaceholderKeepsFields(t *testing.T) {
	content, err := Build([]Node{runtimeNode()}, Options{
		Template: TemplateMinimal, Placeholder: true, MixedPort: 7890,
		Now: testNow(),
	})
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	for _, want := range []string{
		`uuid: <YOUR_UUID>`,
		"alterId: 4",
		"servername: export-sni.example.invalid",
		"network: ws",
		"path: /export-ws",
		"Host: export-route.example.invalid",
		"X-Auth-Token: <YOUR_WS_HEADER>",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("占位导出缺少 %q:\n%s", want, content)
		}
	}
	if strings.Contains(content, "synthetic-export-uuid") || strings.Contains(content, "synthetic-export-token") {
		t.Fatalf("占位导出不应包含真实凭据:\n%s", content)
	}
	if err := Validate(content, TemplateMinimal); err != nil {
		t.Fatalf("占位导出应通过结构校验: %v", err)
	}
}

// TestBuildRuntimeNodeRealCredentials：显式要求真实凭据时 uuid 原样写出。
func TestBuildRuntimeNodeRealCredentials(t *testing.T) {
	content, err := Build([]Node{runtimeNode()}, Options{
		Template: TemplateMinimal, Placeholder: false, MixedPort: 7890,
		Now: testNow(),
	})
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	if !strings.Contains(content, "uuid: synthetic-export-uuid") {
		t.Fatalf("真实凭据导出应包含原 uuid:\n%s", content)
	}
	if strings.Contains(content, "<YOUR_WS_HEADER>") {
		t.Fatalf("真实凭据导出不应占位 WS 头:\n%s", content)
	}
}

// TestBuildLegacyNodeUnchanged：无规范配置的节点仍走旧摘要路径，输出不变。
func TestBuildLegacyNodeUnchanged(t *testing.T) {
	content, err := Build([]Node{{
		ID: "n2", Name: "节点乙", Protocol: "trojan",
		Host: "legacy.example.invalid", Port: 443, TLS: true,
		Credential: "synthetic-legacy-pw",
	}}, Options{Template: TemplateMinimal, Placeholder: true, MixedPort: 7890, Now: testNow()})
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	if !strings.Contains(content, `password: "<YOUR_PASSWORD>"`) {
		t.Fatalf("旧路径占位应保持原样:\n%s", content)
	}
	if strings.Contains(content, "ws-opts") || strings.Contains(content, "servername:") {
		t.Fatalf("旧路径不应伪造执行参数:\n%s", content)
	}
}

// TestBuildRuntimeSummaryMismatchRejected：摘要与规范配置不一致是接线 bug，拒绝导出。
func TestBuildRuntimeSummaryMismatchRejected(t *testing.T) {
	node := runtimeNode()
	node.Port = 8443 // 与规范配置的 443 不一致
	if _, err := Build([]Node{node}, Options{Template: TemplateMinimal, Placeholder: true, Now: testNow()}); err == nil {
		t.Fatalf("摘要与规范配置不一致应报错")
	}
}

// TestBuildRuntimeHysteria2PortsAndObfs：hysteria2 的端口跳跃与混淆参数进导出，
// 占位模式下混淆密码遮蔽。
func TestBuildRuntimeHysteria2PortsAndObfs(t *testing.T) {
	node := Node{
		ID: "n3", Name: "节点丙", Protocol: "hysteria2",
		Host: "hy2-export.example.invalid", Port: 443,
		Runtime: &nodeconfig.RuntimeConfig{
			Version:  nodeconfig.SchemaVersion,
			Protocol: nodeconfig.ProtocolHysteria2,
			Server:   nodeconfig.Endpoint{Host: "hy2-export.example.invalid", Port: 443},
			TLS:      nodeconfig.TLSOptions{ServerName: "hy2-sni.example.invalid"},
			Hysteria2: &nodeconfig.Hysteria2Options{
				Password:     "synthetic-hy2-pw",
				Ports:        []nodeconfig.PortRange{{Start: 20000, End: 30000}},
				HopInterval:  "25s",
				Obfs:         "salamander",
				ObfsPassword: "synthetic-hy2-obfs-pw",
			},
		},
	}
	content, err := Build([]Node{node}, Options{Template: TemplateMinimal, Placeholder: true, MixedPort: 7890, Now: testNow()})
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	for _, want := range []string{
		"ports: 20000-30000",
		"hop-interval: 25",
		"obfs: salamander",
		"obfs-password: <YOUR_OBFS_PASSWORD>",
		"sni: hy2-sni.example.invalid",
		"password: <YOUR_PASSWORD>",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("hysteria2 导出缺少 %q:\n%s", want, content)
		}
	}
	if strings.Contains(content, "servername:") {
		t.Fatalf("hysteria2 导出不应包含 servername（应为 sni）:\n%s", content)
	}
	if strings.Contains(content, "synthetic-hy2") {
		t.Fatalf("占位导出不应包含真实凭据:\n%s", content)
	}
	if err := Validate(content, TemplateMinimal); err != nil {
		t.Fatalf("hysteria2 导出应通过结构校验: %v", err)
	}
}

// testNow 是测试用的固定时间，与既有导出测试的口径一致。
func testNow() time.Time { return time.Date(2026, 11, 10, 12, 0, 0, 0, time.Local) }

// verifierNames 复刻注册验收脚本 capture-m4-smoke.mjs 的 proxyNames 口径：
// 逐行取 proxies 段 `- name:` 首行，只剥**双引号**（JSON.parse），
// 单引号原样保留——这是 attempt 1 唯一失败的比较口径。
func verifierNames(content string) []string {
	var names []string
	inProxies := false
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case line == "proxies:":
			inProxies = true
		case line == "proxy-groups:" || line == "rules:":
			inProxies = false
		case inProxies && strings.HasPrefix(trimmed, "- name:"):
			raw := strings.TrimSpace(strings.TrimPrefix(trimmed, "- name:"))
			if strings.HasPrefix(raw, `"`) && strings.HasSuffix(raw, `"`) && len(raw) >= 2 {
				if unquoted, err := strconv.Unquote(raw); err == nil {
					raw = unquoted
				}
			}
			names = append(names, raw)
		}
	}
	return names
}

func runtimeNodeNamed(name string) Node {
	return Node{
		ID: "n-" + name, Name: name, Protocol: "vmess",
		Host: "export.example.invalid", Port: 443,
		Runtime: runtimeVmessWS(),
	}
}

// TestBuildRuntimeCollisionNamesVerifierCompatible：attempt 2 返工回归——
// 同名/原名含编号的规范配置节点经统一生成器导出后，名称提取（只剥双引号）
// 必须得到 香港|香港 #2|香港 #3；含空格或 # 的名称用双引号，不出现单引号形式。
func TestBuildRuntimeCollisionNamesVerifierCompatible(t *testing.T) {
	nodes := []Node{
		runtimeNodeNamed("香港"),
		runtimeNodeNamed("香港"),
		runtimeNodeNamed("香港 #2"),
	}
	content, err := Build(nodes, Options{Template: TemplateProxies, Placeholder: true, MixedPort: 7890, Now: testNow()})
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	names := verifierNames(content)
	if got := strings.Join(names, "|"); got != "香港|香港 #2|香港 #3" {
		t.Fatalf("名称提取结果不符（verifier 口径）: %q", got)
	}
	if strings.Contains(content, "'") {
		t.Fatalf("名称不应以单引号形式输出:\n%s", content)
	}
	if err := Validate(content, TemplateProxies); err != nil {
		t.Fatalf("导出应通过结构校验: %v", err)
	}
}

// TestBuildRuntimeSpecialNamesVerifierCompatible：特殊字符名称经统一生成器
// 输出双引号标量，提取后逐字等于原名称，且真实 YAML 校验通过。
func TestBuildRuntimeSpecialNamesVerifierCompatible(t *testing.T) {
	specialNames := []string{"@香港", `"香港"`, "true", "1.5"}
	nodes := make([]Node, 0, len(specialNames))
	for _, name := range specialNames {
		nodes = append(nodes, runtimeNodeNamed(name))
	}
	content, err := Build(nodes, Options{Template: TemplateProxies, Placeholder: true, MixedPort: 7890, Now: testNow()})
	if err != nil {
		t.Fatalf("Build 失败: %v", err)
	}
	names := verifierNames(content)
	for index, want := range specialNames {
		if names[index] != want {
			t.Fatalf("特殊名称提取后应逐字相等: index=%d got %q want %q", index, names[index], want)
		}
	}
	if err := Validate(content, TemplateProxies); err != nil {
		t.Fatalf("导出应通过结构校验: %v", err)
	}
}

// TestKernelAndExportNameScalarsAgree：kernel 统一生成器与 export.yamlScalar
// 两条序列化路径对同一批名称的输出在「剥双引号」后逐字一致——防止未来任一侧
// 改动风格造成验收口径回归。
func TestKernelAndExportNameScalarsAgree(t *testing.T) {
	cfg := &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolVMess,
		Server:   nodeconfig.Endpoint{Host: "export.example.invalid", Port: 443},
		VMess:    &nodeconfig.VMessOptions{UUID: "11112222-3333-4444-5555-666677778888"},
	}
	for _, name := range []string{"香港", "香港 #2", "@香港", `"香港"`, "true", "节点 甲/01"} {
		lines, err := kernel.ProxyEntry(cfg, name, true)
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		kernelRaw := strings.TrimSpace(strings.TrimPrefix(lines[0], "  - "))
		kernelValue := strings.TrimSpace(strings.TrimPrefix(kernelRaw, "name:"))
		exportRaw := "name: " + yamlScalar(name)
		exportValue := strings.TrimSpace(strings.TrimPrefix(exportRaw, "name:"))
		if kernelValue != exportValue {
			t.Fatalf("两侧名称标量不一致（%q）: kernel=%q export=%q", name, kernelValue, exportValue)
		}
	}
}
