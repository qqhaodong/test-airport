package subscription

import (
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Clash / mihomo 订阅的 proxies 段是 YAML 列表。这里把它逐条映射成 Node：
// 规格内的 ss / vmess / trojan / vless / hysteria2 / socks5 完整解析；其余协议、缺字段、重复项
// 只记为一条带行号的 Issue，不让整份订阅失败（一条坏节点不该毁掉整份订阅）。
// 错误信息只描述「第几行、什么原因」，不回显原始行内容，避免泄漏密码 / UUID。

// 顶层 proxies 键：用于在不误判链接列表的前提下优先按 YAML 解析。
// 只匹配行内缩进，避免 \s 跨行把嵌套同名键当成顶层段。
var clashProxiesKey = regexp.MustCompile(`(?m)^[ \t]*proxies[ \t]*:`)

// yaml.v3 的语法错误形如 "yaml: line 4: did not find expected key"。
var yamlLineNumber = regexp.MustCompile(`line (\d+)`)

// looksLikeClashYAML 判断内容是否应按 YAML 解析。
//
// 写了顶层 proxies 段的一律按 YAML——不能靠 "://" 分流，因为节点参数里的路径、
// 密码可能自带 "://"。其余内容只有在完全没有链接前缀、且能解析成顶层映射时才
// 当作 YAML，用来把「有 YAML 但没有 proxies 段」报成可读错误而不是笼统的畸形内容。
func looksLikeClashYAML(text string) bool {
	if clashProxiesKey.MatchString(text) {
		return true
	}
	if strings.Contains(text, "://") {
		return false
	}
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return false
	}
	return yamlRootMapping(&doc) != nil
}

// clashProxySequence 定位并校验顶层 proxies 段；摘要解析与规范配置解析共用。
func clashProxySequence(text string) (*yaml.Node, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, clashSyntaxError(err)
	}
	root := yamlRootMapping(&doc)
	if root == nil {
		return nil, &ParseError{
			Kind:    "malformed",
			Message: "YAML 顶层不是键值结构，无法定位 proxies 段",
		}
	}
	proxies := yamlField(root, "proxies")
	if proxies == nil {
		return nil, &ParseError{
			Kind:    "no_proxies",
			Message: "YAML 里没有 proxies 段，无法导入节点",
		}
	}
	if proxies.Kind != yaml.SequenceNode {
		return nil, &ParseError{
			Kind:    "malformed",
			Message: "proxies 段应为节点列表",
		}
	}
	return proxies, nil
}

// parseClashYAML 解析整份 Clash / mihomo 配置（不带源条目账目）。
func parseClashYAML(text string) ([]Node, []Issue, error) {
	nodes, issues, err := parseClashYAMLWithStats(text, nil)
	return nodes, issues, err
}

// parseClashYAMLWithStats 解析整份 Clash / mihomo 配置并按条目累计源账目。
// stats 为 nil 时不统计（保持原行为）；非 nil 时每个实际协议条目只进入
// 一个分类：解析重复优先于字段级问题，二者互斥。
func parseClashYAMLWithStats(text string, stats *PayloadStats) ([]Node, []Issue, error) {
	proxies, err := clashProxySequence(text)
	if err != nil {
		return nil, nil, err
	}

	nodes := make([]Node, 0, len(proxies.Content))
	issues := make([]Issue, 0)
	seen := map[string]bool{}
	for _, entry := range proxies.Content {
		if entry.Kind != yaml.MappingNode {
			if stats != nil {
				stats.SourceCount++
				stats.Failed++
			}
			issues = append(issues, Issue{
				Line:   entry.Line,
				Reason: "节点条目应为键值结构",
				Kind:   "malformed",
			})
			continue
		}
		if stats != nil {
			stats.SourceCount++
		}
		node, err := clashProxyNode(entry)
		if err != nil {
			if stats != nil {
				stats.Failed++
				stats.countKind(yamlScalar(yamlFields(entry)["type"]))
			}
			kind := "malformed"
			var pe *ParseError
			if asParseError(err, &pe) {
				kind = pe.Kind
			}
			issues = append(issues, Issue{Line: entry.Line, Reason: err.Error(), Kind: kind})
			continue
		}
		// 同一条 proxies 条目再走一次规范解析：摘要结构装不下 WS path/REALITY/
		// 端口跳跃，落库时缺了它们就只能生成内核无法执行的配置。规范解析失败
		// 不静默降级——把字段级问题（字段名 + 行号）并入 Issue 列表。先规范
		// 解析再去重：配对成功后指纹并入规范 Identity，同 host:port 只差一个
		// WS path 的两条 VLESS 不会被误合并。
		var configIssues []Issue
		node, configIssues = attachClashConfig(node, entry)
		issues = append(issues, configIssues...)
		// 条目级互斥分类：重复优先于字段级问题——重复条目只算 duplicated，
		// 不再同时算 skipped（即便它也带字段级问题）。
		if seen[node.Fingerprint] {
			if stats != nil {
				stats.ParsedDuplicates++
				stats.countKind(node.Protocol)
			}
			issues = append(issues, Issue{
				Line:   entry.Line,
				Reason: "与前面的节点重复，已跳过",
				Kind:   "duplicate",
			})
			continue
		}
		seen[node.Fingerprint] = true
		if stats != nil {
			stats.SourceKinds[node.Protocol]++
			if node.Config == nil {
				stats.Incomplete++
			} else {
				stats.Complete++
			}
		}
		nodes = append(nodes, node)
	}
	return nodes, issues, nil
}

// clashProxyNode 把 proxies 里的一条映射转成 Node。
func clashProxyNode(entry *yaml.Node) (Node, error) {
	fields := yamlFields(entry)
	protocol := sanitizeProtocolName(yamlScalar(fields["type"]))
	if protocol == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "节点缺少 type 字段"}
	}
	switch protocol {
	case "ss":
		return clashShadowsocks(fields)
	case "vmess":
		return clashVmess(fields)
	case "trojan":
		return clashTrojan(fields)
	case "vless":
		return clashVless(fields)
	case "hysteria2", "hy2":
		return clashHysteria2(fields)
	case "socks5":
		return clashSocks5(fields)
	default:
		return Node{}, &ParseError{
			Kind:    "unsupported_protocol",
			Message: fmt.Sprintf("不支持的协议：%s", protocol),
		}
	}
}

func clashShadowsocks(fields map[string]*yaml.Node) (Node, error) {
	host := yamlScalar(fields["server"])
	if host == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "ss 节点缺少 server"}
	}
	port, err := clashPort(fields["port"])
	if err != nil {
		return Node{}, err
	}
	cipher := yamlScalar(fields["cipher"])
	password := yamlScalar(fields["password"])
	if cipher == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "ss 节点缺少 cipher"}
	}
	if password == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "ss 节点缺少 password"}
	}
	return finishClashNode(Node{
		Name:       yamlScalar(fields["name"]),
		Protocol:   "ss",
		Host:       host,
		Port:       port,
		Transport:  "tcp",
		TLS:        yamlTruthy(fields["tls"]),
		Credential: cipher + ":" + password,
	}), nil
}

func clashVmess(fields map[string]*yaml.Node) (Node, error) {
	host := yamlScalar(fields["server"])
	if host == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "vmess 节点缺少 server"}
	}
	port, err := clashPort(fields["port"])
	if err != nil {
		return Node{}, err
	}
	uuid := yamlScalar(fields["uuid"])
	if uuid == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "vmess 节点缺少 uuid"}
	}
	tls := yamlTruthy(fields["tls"])
	// 与规范层（configTLSWithSNIInference）同口径：未写 tls 键时，只写
	// sni/servername 也是 TLS（mihomo 语义）。显式 tls:false 却带 SNI 参数
	// 由规范层报 conflicting_field，摘要忠实保持 false——该条目不会产出
	// canonical 配置，两层不会出现明文/加密分叉。
	if _, explicit := fields["tls"]; !explicit &&
		(yamlScalar(fields["sni"]) != "" || yamlScalar(fields["servername"]) != "") {
		tls = true
	}
	return finishClashNode(Node{
		Name:       yamlScalar(fields["name"]),
		Protocol:   "vmess",
		Host:       host,
		Port:       port,
		Transport:  defaultTransport(yamlScalar(fields["network"])),
		TLS:        tls,
		Credential: uuid,
	}), nil
}

// clashVless 提取 Clash/mihomo YAML 里 VLESS 条目的摘要字段。
// 摘要只回答「哪台服务器、什么协议、走不走 TLS」；WS path、REALITY、
// Vision flow 等执行参数由规范解析器（clashConfig/attachClashConfig）
// 配对到 Node.Config。第一轮不支持的组合由规范层按字段报出，落库标为
// 「本次未生成完整参数」，不静默降级。
func clashVless(fields map[string]*yaml.Node) (Node, error) {
	host := yamlScalar(fields["server"])
	if host == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "vless 节点缺少 server"}
	}
	port, err := clashPort(fields["port"])
	if err != nil {
		return Node{}, err
	}
	uuid := yamlScalar(fields["uuid"])
	if uuid == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "vless 节点缺少 uuid"}
	}
	tls := yamlTruthy(fields["tls"])
	// 与规范层（configTLSWithSNIInference）同口径：未写 tls 键时，只写
	// sni/servername 也是 TLS。REALITY 条目按 mihomo 语义应显式写 tls: true；
	// 只带 servername + reality-opts 的写法同样会被这里推导为 TLS。
	// 显式 tls:false 却带 SNI 参数由规范层报 conflicting_field，摘要保持 false。
	if _, explicit := fields["tls"]; !explicit &&
		(yamlScalar(fields["sni"]) != "" || yamlScalar(fields["servername"]) != "") {
		tls = true
	}
	return finishClashNode(Node{
		Name:       yamlScalar(fields["name"]),
		Protocol:   "vless",
		Host:       host,
		Port:       port,
		Transport:  defaultTransport(yamlScalar(fields["network"])),
		TLS:        tls,
		Credential: uuid,
	}), nil
}

func clashTrojan(fields map[string]*yaml.Node) (Node, error) {
	host := yamlScalar(fields["server"])
	if host == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "trojan 节点缺少 server"}
	}
	port, err := clashPort(fields["port"])
	if err != nil {
		return Node{}, err
	}
	password := yamlScalar(fields["password"])
	if password == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "trojan 节点缺少 password"}
	}
	// trojan 协议本身强制 TLS，与链接解析保持同一口径。
	return finishClashNode(Node{
		Name:       yamlScalar(fields["name"]),
		Protocol:   "trojan",
		Host:       host,
		Port:       port,
		Transport:  defaultTransport(yamlScalar(fields["network"])),
		TLS:        true,
		Credential: password,
	}), nil
}

func clashHysteria2(fields map[string]*yaml.Node) (Node, error) {
	host := yamlScalar(fields["server"])
	if host == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "hysteria2 节点缺少 server"}
	}
	port, err := clashPort(fields["port"])
	if err != nil {
		return Node{}, err
	}
	auth := yamlScalar(fields["password"])
	if auth == "" {
		auth = yamlScalar(fields["auth"])
	}
	if auth == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "hysteria2 节点缺少 password"}
	}
	return finishClashNode(Node{
		Name:       yamlScalar(fields["name"]),
		Protocol:   "hysteria2",
		Host:       host,
		Port:       port,
		Transport:  "quic",
		TLS:        true,
		Credential: auth,
	}), nil
}

// clashSocks5 提取 Clash/mihomo YAML 里 socks5 条目的摘要字段。
// 摘要只保留接入点/协议/TLS 与 userinfo 凭据；username/password/udp 等执行
// 参数由规范解析器（clashSocks5Config）配对到 Node.Config。
func clashSocks5(fields map[string]*yaml.Node) (Node, error) {
	host := yamlScalar(fields["server"])
	if host == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "socks5 节点缺少 server"}
	}
	port, err := clashPort(fields["port"])
	if err != nil {
		return Node{}, err
	}
	username := yamlRawScalar(fields["username"])
	password := yamlRawScalar(fields["password"])
	credential := username
	if password != "" {
		credential = username + ":" + password
	}
	return finishClashNode(Node{
		Name:       yamlScalar(fields["name"]),
		Protocol:   "socks5",
		Host:       host,
		Port:       port,
		Transport:  "tcp",
		TLS:        yamlTruthy(fields["tls"]),
		Credential: credential,
	}), nil
}

// finishClashNode 补齐节点名、地区与指纹，与链接解析出口保持一致。
func finishClashNode(node Node) Node {
	node.Name = defaultName(node.Name, node.Host, node.Port)
	node.Region = RegionFromName(node.Name)
	node.Fingerprint = fingerprint(node)
	return node
}

func clashPort(node *yaml.Node) (int, error) {
	value := yamlScalar(node)
	if value == "" {
		return 0, &ParseError{Kind: "missing_field", Message: "缺少端口"}
	}
	return toPort(value)
}

// clashSyntaxError 只保留行号，不回显 YAML 原文片段（片段里可能有密码）。
func clashSyntaxError(err error) error {
	if match := yamlLineNumber.FindStringSubmatch(err.Error()); len(match) == 2 {
		return &ParseError{
			Kind:    "malformed",
			Message: fmt.Sprintf("YAML 第 %s 行语法有误，无法解析", match[1]),
		}
	}
	return &ParseError{Kind: "malformed", Message: "YAML 语法有误且无法定位行号，已停止解析"}
}

// sanitizeProtocolName 只保留协议名合法字符并截断，防止 type 里的异常内容被回显。
func sanitizeProtocolName(value string) string {
	trimmed := strings.ToLower(strings.TrimSpace(value))
	if trimmed == "" {
		return ""
	}
	var builder strings.Builder
	for _, char := range trimmed {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '-' || char == '_' {
			builder.WriteRune(char)
		}
		if builder.Len() >= 24 {
			break
		}
	}
	return builder.String()
}

func yamlRootMapping(doc *yaml.Node) *yaml.Node {
	if doc == nil {
		return nil
	}
	root := doc
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) == 0 {
			return nil
		}
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return nil
	}
	return root
}

func yamlField(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			return node.Content[index+1]
		}
	}
	return nil
}

func yamlFields(node *yaml.Node) map[string]*yaml.Node {
	fields := map[string]*yaml.Node{}
	if node == nil || node.Kind != yaml.MappingNode {
		return fields
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		fields[node.Content[index].Value] = node.Content[index+1]
	}
	return fields
}

func yamlScalar(node *yaml.Node) string {
	if node == nil || node.Kind != yaml.ScalarNode {
		return ""
	}
	return strings.TrimSpace(node.Value)
}

// yamlRawScalar 返回解码后的标量原值。认证字段首尾空格也属于凭据。
func yamlRawScalar(node *yaml.Node) string {
	if node == nil || node.Kind != yaml.ScalarNode {
		return ""
	}
	if node.ShortTag() == "!!null" {
		return ""
	}
	return node.Value
}

func yamlTruthy(node *yaml.Node) bool {
	switch strings.ToLower(yamlScalar(node)) {
	case "true", "yes", "on", "1", "tls":
		return true
	}
	return false
}
