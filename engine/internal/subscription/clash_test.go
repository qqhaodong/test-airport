package subscription

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

// 合成夹具：字段与 Clash/mihomo 真实订阅同形，凭据均为假值。
const clashFixture = `port: 7890
mode: rule
proxies:
  - name: "香港-01"
    type: ss
    server: hk.example.com
    port: 8388
    cipher: aes-256-gcm
    password: "ss-pass-001"
  - name: "东京-02"
    type: vmess
    server: jp.example.com
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    alterId: 0
    cipher: auto
    network: ws
    tls: true
  - name: "洛杉矶-03"
    type: trojan
    server: la.example.com
    port: 443
    password: "trojan-pass-003"
    sni: la.example.com
  - name: "新加坡-04"
    type: hysteria2
    server: sg.example.com
    port: 8443
    password: "hy2-pass-004"
`

func lineOf(t *testing.T, body, needle string) int {
	t.Helper()
	for index, line := range strings.Split(body, "\n") {
		if strings.Contains(line, needle) {
			return index + 1
		}
	}
	t.Fatalf("夹具里找不到 %q", needle)
	return 0
}

func TestParseClashYAMLSupportsSpecProtocols(t *testing.T) {
	nodes, issues, err := ParsePayload([]byte(clashFixture))
	if err != nil {
		t.Fatalf("Clash YAML 应可解析，实际报错: %v", err)
	}
	if len(issues) != 0 {
		t.Fatalf("全部受支持时不应产生问题项: %+v", issues)
	}
	if len(nodes) != 4 {
		t.Fatalf("应解析 4 个节点，实际 %d", len(nodes))
	}

	byName := map[string]Node{}
	for _, node := range nodes {
		byName[node.Name] = node
	}

	ss, ok := byName["香港-01"]
	if !ok {
		t.Fatal("缺少 ss 节点")
	}
	if ss.Protocol != "ss" || ss.Host != "hk.example.com" || ss.Port != 8388 {
		t.Fatalf("ss 字段不正确: %+v", ss)
	}
	if ss.Credential != "aes-256-gcm:ss-pass-001" {
		t.Fatalf("ss 凭据应为 加密方式:密码，实际 %q", ss.Credential)
	}
	if ss.Fingerprint == "" {
		t.Fatal("ss 节点必须有指纹")
	}

	vmess, ok := byName["东京-02"]
	if !ok {
		t.Fatal("缺少 vmess 节点")
	}
	if vmess.Protocol != "vmess" || vmess.Port != 443 || vmess.Transport != "ws" || !vmess.TLS {
		t.Fatalf("vmess 字段不正确: %+v", vmess)
	}
	if vmess.Credential != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("vmess 凭据应为 uuid，实际 %q", vmess.Credential)
	}

	trojan, ok := byName["洛杉矶-03"]
	if !ok {
		t.Fatal("缺少 trojan 节点")
	}
	if trojan.Protocol != "trojan" || !trojan.TLS || trojan.Credential != "trojan-pass-003" {
		t.Fatalf("trojan 字段不正确: %+v", trojan)
	}

	hy2, ok := byName["新加坡-04"]
	if !ok {
		t.Fatal("缺少 hysteria2 节点")
	}
	if hy2.Protocol != "hysteria2" || hy2.Transport != "quic" || hy2.Credential != "hy2-pass-004" {
		t.Fatalf("hysteria2 字段不正确: %+v", hy2)
	}

	// 地区仍从节点名推导，供「按地区」范围使用。
	if byName["香港-01"].Region == "" {
		t.Fatal("香港-01 应能推导出地区")
	}
}

func TestParseClashYAMLKeepsSupportedWhenOthersUnsupported(t *testing.T) {
	body := clashFixture + `  - name: "美西-05"
    type: ssr
    server: us.example.com
    port: 443
    cipher: aes-256-cfb
    password: "ssr-pass-005"
  - name: "韩国-06"
    type: tuic
    server: kr.example.com
    port: 443
    uuid: 123e4567-e89b-12d3-a456-426614174000
    password: "tuic-pass-006"
`
	nodes, issues, err := ParsePayload([]byte(body))
	if err != nil {
		t.Fatalf("混合内容不应整份失败: %v", err)
	}
	if len(nodes) != 4 {
		t.Fatalf("受支持的 4 个节点必须保留，实际 %d", len(nodes))
	}
	if len(issues) != 2 {
		t.Fatalf("应有 2 条不支持项，实际 %d: %+v", len(issues), issues)
	}
	if issues[0].Kind != "unsupported_protocol" || issues[1].Kind != "unsupported_protocol" {
		t.Fatalf("问题类型应为 unsupported_protocol: %+v", issues)
	}
	if issues[0].Line != lineOf(t, body, "美西-05") {
		t.Fatalf("ssr 行号应为 %d，实际 %d", lineOf(t, body, "美西-05"), issues[0].Line)
	}
	if issues[1].Line != lineOf(t, body, "韩国-06") {
		t.Fatalf("tuic 行号应为 %d，实际 %d", lineOf(t, body, "韩国-06"), issues[1].Line)
	}
	if !strings.Contains(issues[0].Reason, "ssr") || !strings.Contains(issues[1].Reason, "tuic") {
		t.Fatalf("问题描述应指出具体协议: %+v", issues)
	}
	for _, issue := range issues {
		if strings.Contains(issue.Reason, "tuic-pass-006") ||
			strings.Contains(issue.Reason, "ssr-pass-005") ||
			strings.Contains(issue.Reason, "123e4567") {
			t.Fatalf("问题描述泄漏了凭据: %s", issue.Reason)
		}
	}
}

func TestParseClashYAMLReportsMissingFieldsWithLine(t *testing.T) {
	body := `proxies:
  - name: "缺端口"
    type: ss
    server: a.example.com
    cipher: aes-256-gcm
    password: "p1"
  - name: "缺密码"
    type: ss
    server: b.example.com
    port: 8388
    cipher: aes-256-gcm
  - name: "正常"
    type: ss
    server: c.example.com
    port: 8388
    cipher: aes-256-gcm
    password: "p3"
`
	nodes, issues, err := ParsePayload([]byte(body))
	if err != nil {
		t.Fatalf("缺字段不应让整份失败: %v", err)
	}
	if len(nodes) != 1 || nodes[0].Name != "正常" {
		t.Fatalf("只有完整节点应被导入: %+v", nodes)
	}
	if len(issues) != 2 {
		t.Fatalf("应有 2 条缺字段问题，实际 %d: %+v", len(issues), issues)
	}
	if issues[0].Kind != "missing_field" || issues[1].Kind != "missing_field" {
		t.Fatalf("问题类型应为 missing_field: %+v", issues)
	}
	if issues[0].Line != lineOf(t, body, "缺端口") || issues[1].Line != lineOf(t, body, "缺密码") {
		t.Fatalf("行号应指向各自条目: %+v", issues)
	}
	for _, issue := range issues {
		if strings.Contains(issue.Reason, "p1") || strings.Contains(issue.Reason, "p3") {
			t.Fatalf("问题描述泄漏了密码: %s", issue.Reason)
		}
	}
}

func TestParseClashYAMLBrokenDocumentIsSafeAndLocated(t *testing.T) {
	body := `proxies:
  - name: "坏行"
    type: ss
   server: bad-indent.example.com
    password: "super-secret-broken"
`
	_, _, err := ParsePayload([]byte(body))
	if err == nil {
		t.Fatal("损坏的 YAML 必须报错，不能当成空订阅")
	}
	message := err.Error()
	if !strings.Contains(message, "行") {
		t.Fatalf("错误应带可定位的行号提示: %s", message)
	}
	if strings.Contains(message, "super-secret-broken") {
		t.Fatalf("错误信息泄漏了密码: %s", message)
	}
	if strings.Contains(message, "bad-indent.example.com") {
		t.Fatalf("错误信息不应回显原文片段: %s", message)
	}
}

func TestParseClashYAMLWithoutProxiesIsTyped(t *testing.T) {
	_, _, err := ParsePayload([]byte("port: 7890\nrules:\n  - MATCH,DIRECT\n"))
	if err == nil {
		t.Fatal("没有 proxies 段的 YAML 应报错")
	}
	var pe *ParseError
	if !errors.As(err, &pe) {
		t.Fatalf("应为 *ParseError，实际 %T", err)
	}
	if pe.Kind != "no_proxies" {
		t.Fatalf("错误类型应为 no_proxies，实际 %s（%s）", pe.Kind, pe.Message)
	}
	if strings.Contains(pe.Message, "MATCH") {
		t.Fatalf("错误信息不应回显配置内容: %s", pe.Message)
	}
}

func TestParsePayloadAcceptsBase64WrappedClashYAML(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte(clashFixture))
	nodes, issues, err := ParsePayload([]byte(encoded))
	if err != nil {
		t.Fatalf("base64 包裹的 YAML 应可解析: %v", err)
	}
	if len(nodes) != 4 || len(issues) != 0 {
		t.Fatalf("应得到 4 个节点且无问题项: nodes=%d issues=%+v", len(nodes), issues)
	}
}

func TestParseClashYAMLToleratesRealWorldLayout(t *testing.T) {
	// 真实机场导出：注释、proxy-groups 在前、CRLF 行尾、带引号的键。
	body := strings.Join([]string{
		"# IPCheck 合成夹具（凭据均为假值）",
		"mixed-port: 7890",
		"proxy-groups:",
		"  - name: PROXY",
		"    type: select",
		"    proxies:",
		"      - \"香港-01\"",
		"\"proxies\":",
		"  - {name: \"香港-01\", type: ss, server: hk.example.com, port: 8388, cipher: aes-256-gcm, password: \"layout-pass\"}",
		"",
	}, "\r\n")
	nodes, issues, err := ParsePayload([]byte(body))
	if err != nil {
		t.Fatalf("带注释与前置段的 YAML 应可解析: %v", err)
	}
	if len(issues) != 0 || len(nodes) != 1 {
		t.Fatalf("应解析出 1 个节点且无问题项: nodes=%d issues=%+v", len(nodes), issues)
	}
	if nodes[0].Name != "香港-01" || nodes[0].Credential != "aes-256-gcm:layout-pass" {
		t.Fatalf("节点字段不正确: %+v", nodes[0])
	}
}

func TestParsePayloadPrefersYAMLOverLinkList(t *testing.T) {
	// 值里出现 "://" 不应让 YAML 被误判成链接列表。
	body := `proxies:
  - name: "带路径"
    type: vmess
    server: p.example.com
    port: 443
    uuid: 22222222-3333-4444-5555-666666666666
    network: ws
    ws-opts:
      path: "/ray?ed=2048&token=not-a-url"
      headers:
        Host: "cdn.example.com"
`
	nodes, issues, err := ParsePayload([]byte(body))
	if err != nil {
		t.Fatalf("YAML 应优先于链接列表解析: %v", err)
	}
	if len(nodes) != 1 || nodes[0].Host != "p.example.com" {
		t.Fatalf("应解析出 1 个 YAML 节点: %+v issues=%+v", nodes, issues)
	}
}
