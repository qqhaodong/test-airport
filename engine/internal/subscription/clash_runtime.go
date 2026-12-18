package subscription

import (
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"ipcheck/engine/internal/nodeconfig"
)

// 本文件把 Clash/mihomo YAML 的 proxies 条目映射为 nodeconfig.RuntimeConfig。
// 只接受第一轮能解释的字段：未知字段一律按条目报告字段名与行号，不静默丢弃；
// 诊断文本不含字段值。

type clashEntry struct {
	node   *yaml.Node
	fields map[string]*yaml.Node
	keys   map[string]*yaml.Node
}

func newClashEntry(node *yaml.Node) clashEntry {
	entry := clashEntry{
		node:   node,
		fields: map[string]*yaml.Node{},
		keys:   map[string]*yaml.Node{},
	}
	if node == nil || node.Kind != yaml.MappingNode {
		return entry
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		key := node.Content[index]
		entry.fields[key.Value] = node.Content[index+1]
		entry.keys[key.Value] = key
	}
	return entry
}

func (e clashEntry) scalar(key string) string {
	return yamlScalar(e.fields[key])
}

func (e clashEntry) line(key string) int {
	if node, ok := e.keys[key]; ok && node.Line > 0 {
		return node.Line
	}
	if e.node != nil {
		return e.node.Line
	}
	return 0
}

func fieldSet(values ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		set[value] = struct{}{}
	}
	return set
}

func unsupportedFieldMessage(field string) string {
	switch field {
	case "grpc-opts":
		return "第一轮不支持 gRPC 传输"
	case "h2-opts":
		return "第一轮不支持 HTTP/2 传输"
	case "http-opts":
		return "第一轮不支持 HTTP 伪装"
	case "ech-opts":
		return "第一轮不支持 ECH"
	case "packet-encoding":
		return "第一轮不支持该报文编码"
	case "plugin", "plugin-opts":
		return "第一轮不支持 SS 插件"
	case "dialer-proxy":
		return "不支持依赖其他节点的 dialer-proxy"
	case "smux":
		return "第一轮不支持多路复用参数"
	default:
		return "不支持的字段，可能改变连接语义"
	}
}

func checkUnknownFields(entry clashEntry, allowed map[string]struct{}) []ConfigProblem {
	problems := make([]ConfigProblem, 0)
	for key, keyNode := range entry.keys {
		if _, ok := allowed[key]; ok {
			continue
		}
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{
				Field:   key,
				Code:    nodeconfig.CodeUnsupported,
				Message: unsupportedFieldMessage(key),
			},
			Line: keyNode.Line,
		})
	}
	sort.Slice(problems, func(i, j int) bool {
		if problems[i].Line == problems[j].Line {
			return problems[i].Field < problems[j].Field
		}
		return problems[i].Line < problems[j].Line
	})
	return problems
}

// clashConfig 把一条 proxies 映射转成规范配置。
func clashConfig(node *yaml.Node) (nodeconfig.RuntimeConfig, []ConfigProblem) {
	entry := newClashEntry(node)
	protocol := sanitizeProtocolName(entry.scalar("type"))
	switch protocol {
	case "":
		return nodeconfig.RuntimeConfig{}, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: "type", Code: nodeconfig.CodeMissing, Message: "节点缺少 type 字段"},
			Line:       entry.line("type"),
		}}
	case "ss":
		return clashShadowsocksConfig(entry)
	case "vmess":
		return clashVmessConfig(entry)
	case "trojan":
		return clashTrojanConfig(entry)
	case "hysteria2", "hy2":
		return clashHysteria2Config(entry)
	case "vless":
		return clashVLESSConfig(entry)
	case "socks5":
		return clashSocks5Config(entry)
	default:
		return nodeconfig.RuntimeConfig{}, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: "type", Code: nodeconfig.CodeUnsupported, Message: "协议不在锁定内核的支持范围内"},
			Line:       entry.line("type"),
		}}
	}
}

func baseClashConfig(entry clashEntry, protocol nodeconfig.Protocol) (nodeconfig.RuntimeConfig, []ConfigProblem) {
	cfg := nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: protocol,
		Name:     entry.scalar("name"),
	}
	problems := make([]ConfigProblem, 0)

	host := entry.scalar("server")
	if host == "" {
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{Field: "server", Code: nodeconfig.CodeMissing, Message: "节点缺少 server"},
			Line:       entry.line("server"),
		})
	}
	cfg.Server.Host = host

	portText := entry.scalar("port")
	if portText == "" {
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{Field: "port", Code: nodeconfig.CodeMissing, Message: "缺少端口"},
			Line:       entry.line("port"),
		})
	} else {
		port, err := strconv.Atoi(portText)
		if err != nil || port < 1 || port > 65535 {
			problems = append(problems, ConfigProblem{
				Diagnostic: nodeconfig.Diagnostic{Field: "port", Code: nodeconfig.CodeInvalid, Message: "端口必须位于 1-65535"},
				Line:       entry.line("port"),
			})
		} else {
			cfg.Server.Port = port
		}
	}
	return cfg, problems
}

// pickAlias 合并同义字段；两者同时出现且不一致时报冲突，不按顺序取值。
func pickAlias(entry clashEntry, primary, alias string) (string, []ConfigProblem) {
	primaryValue := entry.scalar(primary)
	aliasValue := entry.scalar(alias)
	if primaryValue != "" && aliasValue != "" && primaryValue != aliasValue {
		return primaryValue, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{
				Field:   alias,
				Code:    nodeconfig.CodeConflict,
				Message: "与 " + primary + " 冲突",
			},
			Line: entry.line(alias),
		}}
	}
	if primaryValue != "" {
		return primaryValue, nil
	}
	return aliasValue, nil
}

func configTLS(entry clashEntry, alwaysEnabled bool) (nodeconfig.TLSOptions, []ConfigProblem) {
	problems := make([]ConfigProblem, 0)
	if alwaysEnabled {
		if node, ok := entry.fields["tls"]; ok && !yamlTruthy(node) {
			problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{
				Field:   "tls",
				Code:    nodeconfig.CodeConflict,
				Message: "该协议固定使用 TLS",
			}, Line: entry.line("tls")})
		}
	}
	tls := nodeconfig.TLSOptions{
		Enabled:                alwaysEnabled || yamlTruthy(entry.fields["tls"]),
		SkipCertVerify:         yamlTruthy(entry.fields["skip-cert-verify"]),
		CertificateFingerprint: entry.scalar("fingerprint"),
		ClientFingerprint:      entry.scalar("client-fingerprint"),
	}
	alpn, alpnOK := yamlStringList(entry.fields["alpn"])
	if !alpnOK {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{
			Field:   "alpn",
			Code:    nodeconfig.CodeInvalid,
			Message: "ALPN 应为字符串或字符串列表",
		}, Line: entry.line("alpn")})
	}
	tls.ALPN = alpn
	serverName, aliasProblems := pickAlias(entry, "servername", "sni")
	problems = append(problems, aliasProblems...)
	if tls.Enabled {
		tls.ServerName = serverName
	}
	return tls, problems
}

// configTLSWithSNIInference 是 vmess / vless 专用的 TLS 解析：在 configTLS 之上
// 叠加与摘要层（clashVmess/clashVless）完全一致的 SNI 推导——mihomo 允许只写
// sni/servername 而省略 tls: true，这种写法就是 TLS。没有这层推导，摘要说
// TLS、规范配置却是明文 canonical（SNI 被 Normalize 静默清空），两份执行参数
// 不一致。边界：显式写 tls:false 却携带 SNI/servername 属于用户声明自相矛盾，
// 报 conflicting_field 且不产出配置（条目落库为 incomplete 待刷新），不猜。
// trojan/hysteria2（TLS 固定）与 ss（顶层无 SNI 字段口径）仍走 configTLS，不受影响。
func configTLSWithSNIInference(entry clashEntry) (nodeconfig.TLSOptions, []ConfigProblem) {
	tls, problems := configTLS(entry, false)
	serverName, aliasProblems := pickAlias(entry, "servername", "sni")
	problems = append(problems, aliasProblems...)
	if serverName == "" {
		return tls, problems
	}
	if node, explicit := entry.fields["tls"]; explicit {
		if !yamlTruthy(node) {
			problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{
				Field:   "tls",
				Code:    nodeconfig.CodeConflict,
				Message: "显式关闭 TLS 却携带 SNI/servername 参数",
			}, Line: entry.line("tls")})
		}
		return tls, problems
	}
	tls.Enabled = true
	tls.ServerName = serverName
	return tls, problems
}

func configTransport(entry clashEntry) (nodeconfig.TransportOptions, []ConfigProblem) {
	problems := make([]ConfigProblem, 0)
	network := strings.ToLower(entry.scalar("network"))
	if network == "" {
		network = "tcp"
	}
	transport := nodeconfig.TransportOptions{Type: nodeconfig.TransportType(network)}
	switch network {
	case "tcp":
	case "ws":
		ws, wsProblems := configWebSocket(entry)
		problems = append(problems, wsProblems...)
		transport.WebSocket = ws
	default:
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{
				Field:   "network",
				Code:    nodeconfig.CodeUnsupported,
				Message: "传输方式不在第一轮支持范围内",
			},
			Line: entry.line("network"),
		})
	}
	if network != "ws" && entry.fields["ws-opts"] != nil {
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{
				Field:   "ws-opts",
				Code:    nodeconfig.CodeConflict,
				Message: "非 WebSocket 传输不应带 WS 参数",
			},
			Line: entry.line("ws-opts"),
		})
	}
	return transport, problems
}

func configWebSocket(entry clashEntry) (*nodeconfig.WebSocketOptions, []ConfigProblem) {
	node := entry.fields["ws-opts"]
	if node == nil {
		return &nodeconfig.WebSocketOptions{}, nil
	}
	problems := make([]ConfigProblem, 0)
	if node.Kind != yaml.MappingNode {
		return nil, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: "ws-opts", Code: nodeconfig.CodeInvalid, Message: "ws-opts 应为键值结构"},
			Line:       entry.line("ws-opts"),
		}}
	}
	inner := newClashEntry(node)
	ws := &nodeconfig.WebSocketOptions{Path: inner.scalar("path")}
	if headersNode := inner.fields["headers"]; headersNode != nil {
		if headersNode.Kind != yaml.MappingNode {
			problems = append(problems, ConfigProblem{
				Diagnostic: nodeconfig.Diagnostic{Field: "ws-opts.headers", Code: nodeconfig.CodeInvalid, Message: "headers 应为键值结构"},
				Line:       headersNode.Line,
			})
		} else {
			headers := map[string]string{}
			for index := 0; index+1 < len(headersNode.Content); index += 2 {
				headers[headersNode.Content[index].Value] = yamlScalar(headersNode.Content[index+1])
			}
			ws.Headers = headers
		}
	}
	allowed := fieldSet("path", "headers")
	for key, keyNode := range inner.keys {
		if _, ok := allowed[key]; ok {
			continue
		}
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{
				Field:   "ws-opts." + key,
				Code:    nodeconfig.CodeUnsupported,
				Message: "第一轮不支持该 WS 参数",
			},
			Line: keyNode.Line,
		})
	}
	return ws, problems
}

func configReality(entry clashEntry) (*nodeconfig.RealityOptions, []ConfigProblem) {
	node := entry.fields["reality-opts"]
	if node == nil {
		return nil, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: "reality-opts", Code: nodeconfig.CodeInvalid, Message: "reality-opts 应为键值结构"},
			Line:       entry.line("reality-opts"),
		}}
	}
	inner := newClashEntry(node)
	supportMLKEM, problems := yamlBoolField(inner, "support-x25519mlkem768")
	for i := range problems {
		problems[i].Field = "reality-opts." + problems[i].Field
	}
	reality := &nodeconfig.RealityOptions{
		PublicKey:             inner.scalar("public-key"),
		ShortID:               inner.scalar("short-id"),
		SupportX25519MLKEM768: supportMLKEM,
	}
	allowed := fieldSet("public-key", "short-id", "support-x25519mlkem768")
	for key, keyNode := range inner.keys {
		if _, ok := allowed[key]; ok {
			continue
		}
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{
				Field:   "reality-opts." + key,
				Code:    nodeconfig.CodeUnsupported,
				Message: "第一轮不支持该 REALITY 参数",
			},
			Line: keyNode.Line,
		})
	}
	return reality, problems
}

func clashShadowsocksConfig(entry clashEntry) (nodeconfig.RuntimeConfig, []ConfigProblem) {
	cfg, problems := baseClashConfig(entry, nodeconfig.ProtocolShadowsocks)
	cipher := entry.scalar("cipher")
	password := entry.scalar("password")
	if cipher == "" {
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{Field: "cipher", Code: nodeconfig.CodeMissing, Message: "SS 节点缺少 cipher"},
			Line:       entry.line("cipher"),
		})
	}
	if password == "" {
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{Field: "password", Code: nodeconfig.CodeMissing, Message: "SS 节点缺少 password"},
			Line:       entry.line("password"),
		})
	}
	cfg.Transport = nodeconfig.TransportOptions{Type: nodeconfig.TransportTCP}
	cfg.Shadowsocks = &nodeconfig.ShadowsocksOptions{
		Method:   cipher,
		Password: password,
		UDP:      yamlTruthy(entry.fields["udp"]),
	}
	problems = append(problems, checkUnknownFields(entry, fieldSet(
		"name", "type", "server", "port", "udp", "cipher", "password",
	))...)
	return cfg, problems
}

func clashVmessConfig(entry clashEntry) (nodeconfig.RuntimeConfig, []ConfigProblem) {
	cfg, problems := baseClashConfig(entry, nodeconfig.ProtocolVMess)
	uuid := entry.scalar("uuid")
	if uuid == "" {
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{Field: "uuid", Code: nodeconfig.CodeMissing, Message: "VMess 节点缺少 uuid"},
			Line:       entry.line("uuid"),
		})
	}
	alterID := 0
	if text := entry.scalar("alterId"); text != "" {
		parsed, err := strconv.Atoi(text)
		if err != nil || parsed < 0 {
			problems = append(problems, ConfigProblem{
				Diagnostic: nodeconfig.Diagnostic{Field: "alterId", Code: nodeconfig.CodeInvalid, Message: "alterId 应为非负整数"},
				Line:       entry.line("alterId"),
			})
		} else {
			alterID = parsed
		}
	}
	tls, tlsProblems := configTLSWithSNIInference(entry)
	problems = append(problems, tlsProblems...)
	transport, transportProblems := configTransport(entry)
	problems = append(problems, transportProblems...)

	cfg.TLS = tls
	cfg.Transport = transport
	cfg.VMess = &nodeconfig.VMessOptions{
		UUID:    uuid,
		AlterID: alterID,
		Cipher:  entry.scalar("cipher"),
		UDP:     yamlTruthy(entry.fields["udp"]),
	}
	problems = append(problems, checkUnknownFields(entry, fieldSet(
		"name", "type", "server", "port", "udp", "uuid", "alterId", "cipher",
		"network", "tls", "servername", "sni", "alpn", "skip-cert-verify",
		"fingerprint", "client-fingerprint", "ws-opts",
	))...)
	return cfg, problems
}

func clashTrojanConfig(entry clashEntry) (nodeconfig.RuntimeConfig, []ConfigProblem) {
	cfg, problems := baseClashConfig(entry, nodeconfig.ProtocolTrojan)
	password := entry.scalar("password")
	if password == "" {
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{Field: "password", Code: nodeconfig.CodeMissing, Message: "Trojan 节点缺少 password"},
			Line:       entry.line("password"),
		})
	}
	tls, tlsProblems := configTLS(entry, true)
	problems = append(problems, tlsProblems...)
	transport, transportProblems := configTransport(entry)
	problems = append(problems, transportProblems...)

	cfg.TLS = tls
	cfg.Transport = transport
	cfg.Trojan = &nodeconfig.TrojanOptions{
		Password: password,
		UDP:      yamlTruthy(entry.fields["udp"]),
	}
	problems = append(problems, checkUnknownFields(entry, fieldSet(
		"name", "type", "server", "port", "udp", "password", "network", "tls",
		"sni", "servername", "alpn", "skip-cert-verify", "fingerprint",
		"client-fingerprint", "ws-opts",
	))...)
	return cfg, problems
}

func clashHysteria2Config(entry clashEntry) (nodeconfig.RuntimeConfig, []ConfigProblem) {
	cfg, problems := baseClashConfig(entry, nodeconfig.ProtocolHysteria2)
	password, aliasProblems := pickAlias(entry, "password", "auth")
	problems = append(problems, aliasProblems...)
	if password == "" {
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{Field: "password", Code: nodeconfig.CodeMissing, Message: "Hysteria2 节点缺少 password"},
			Line:       entry.line("password"),
		})
	}
	tls, tlsProblems := configTLS(entry, true)
	problems = append(problems, tlsProblems...)
	ports, portProblems := configHysteria2Ports(entry)
	problems = append(problems, portProblems...)

	cfg.TLS = tls
	cfg.Transport = nodeconfig.TransportOptions{Type: nodeconfig.TransportQUIC}
	cfg.Hysteria2 = &nodeconfig.Hysteria2Options{
		Password:     password,
		Ports:        ports,
		HopInterval:  entry.scalar("hop-interval"),
		Obfs:         entry.scalar("obfs"),
		ObfsPassword: entry.scalar("obfs-password"),
		Up:           entry.scalar("up"),
		Down:         entry.scalar("down"),
	}
	// udp 字段：mihomo Hysteria2 文档明确 "UDP is ignored, always enabled"，
	// 因此 udp 不进入运行时配置，不参与 Identity，避免制造伪语义与误判重复。
	problems = append(problems, checkUnknownFields(entry, fieldSet(
		"name", "type", "server", "port", "tls", "password", "auth", "sni",
		"fingerprint", "skip-cert-verify", "alpn", "ports", "mport",
		"hop-interval", "obfs", "obfs-password", "up", "down", "udp",
	))...)
	return cfg, problems
}

// clashSocks5Config 保留用户名、密码、UDP 及本应用支持的 SOCKS5 TLS 参数。
// 内核 SNI 使用 server。客户端证书等未建模的字段由 allowlist 诊断。
func clashSocks5Config(entry clashEntry) (nodeconfig.RuntimeConfig, []ConfigProblem) {
	cfg, problems := baseClashConfig(entry, nodeconfig.ProtocolSocks5)

	tlsEnabled, tlsProblems := yamlBoolField(entry, "tls")
	problems = append(problems, tlsProblems...)
	skipCertVerify, skipCertVerifyProblems := yamlBoolField(entry, "skip-cert-verify")
	problems = append(problems, skipCertVerifyProblems...)
	udp, udpProblems := yamlBoolField(entry, "udp")
	problems = append(problems, udpProblems...)
	tls := nodeconfig.TLSOptions{
		Enabled:                tlsEnabled,
		SkipCertVerify:         skipCertVerify,
		CertificateFingerprint: entry.scalar("fingerprint"),
	}
	cfg.TLS = tls
	cfg.Transport = nodeconfig.TransportOptions{Type: nodeconfig.TransportTCP}
	cfg.Socks5 = &nodeconfig.Socks5Options{
		Username: yamlRawScalar(entry.fields["username"]),
		Password: yamlRawScalar(entry.fields["password"]),
		UDP:      udp,
	}
	for _, key := range []string{"username", "password", "fingerprint"} {
		if node := entry.fields[key]; node != nil && node.Kind != yaml.ScalarNode {
			problems = append(problems, ConfigProblem{
				Diagnostic: nodeconfig.Diagnostic{Field: key, Code: nodeconfig.CodeInvalid, Message: "应为单个标量值"},
				Line:       entry.line(key),
			})
		}
	}

	// socks5 是纯 TCP 出站：出现 network/ws-opts 等传输参数按冲突报告，
	// 其余未知字段由 checkUnknownFields 统一按字段名+行号报出。
	if node := entry.fields["network"]; node != nil && !strings.EqualFold(entry.scalar("network"), "tcp") {
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{
				Field:   "network",
				Code:    nodeconfig.CodeConflict,
				Message: "SOCKS5 只支持 TCP 传输",
			},
			Line: node.Line,
		})
	}
	if entry.fields["ws-opts"] != nil {
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{
				Field:   "ws-opts",
				Code:    nodeconfig.CodeConflict,
				Message: "SOCKS5 不支持 WebSocket 传输",
			},
			Line: entry.line("ws-opts"),
		})
	}

	problems = append(problems, checkUnknownFields(entry, fieldSet(
		"name", "type", "server", "port", "username", "password", "tls", "udp",
		"skip-cert-verify", "fingerprint", "network", "ws-opts",
	))...)
	return cfg, problems
}

func yamlBoolField(entry clashEntry, key string) (bool, []ConfigProblem) {
	node := entry.fields[key]
	if node == nil {
		return false, nil
	}
	value, ok := yamlBoolValue(node)
	if ok {
		return value, nil
	}
	return false, []ConfigProblem{{
		Diagnostic: nodeconfig.Diagnostic{
			Field:   key,
			Code:    nodeconfig.CodeInvalid,
			Message: "应为布尔值",
		},
		Line: entry.line(key),
	}}
}

func clashVLESSConfig(entry clashEntry) (nodeconfig.RuntimeConfig, []ConfigProblem) {
	cfg, problems := baseClashConfig(entry, nodeconfig.ProtocolVLESS)
	uuid := entry.scalar("uuid")
	if uuid == "" {
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{Field: "uuid", Code: nodeconfig.CodeMissing, Message: "VLESS 节点缺少 uuid"},
			Line:       entry.line("uuid"),
		})
	}
	tls, tlsProblems := configTLSWithSNIInference(entry)
	problems = append(problems, tlsProblems...)
	transport, transportProblems := configTransport(entry)
	problems = append(problems, transportProblems...)
	reality, realityProblems := configReality(entry)
	problems = append(problems, realityProblems...)

	cfg.TLS = tls
	cfg.Transport = transport
	cfg.Reality = reality
	cfg.VLESS = &nodeconfig.VLESSOptions{
		UUID: uuid,
		UDP:  yamlTruthy(entry.fields["udp"]),
		Flow: entry.scalar("flow"),
	}
	problems = append(problems, checkUnknownFields(entry, fieldSet(
		"name", "type", "server", "port", "udp", "uuid", "flow", "tls",
		"network", "servername", "sni", "alpn", "skip-cert-verify",
		"fingerprint", "client-fingerprint", "reality-opts", "ws-opts",
	))...)
	return cfg, problems
}

// configHysteria2Ports 处理 ports 与 mport：等价则合并，冲突则整条失败。
func configHysteria2Ports(entry clashEntry) ([]nodeconfig.PortRange, []ConfigProblem) {
	problems := make([]ConfigProblem, 0)
	parse := func(field string) ([]nodeconfig.PortRange, bool) {
		node := entry.fields[field]
		if node == nil {
			return nil, false
		}
		ranges, err := nodeconfig.ParsePortSet(yamlScalar(node))
		if err != nil {
			problems = append(problems, ConfigProblem{
				Diagnostic: nodeconfig.Diagnostic{Field: field, Code: nodeconfig.CodeInvalid, Message: "端口集合格式不正确"},
				Line:       entry.line(field),
			})
			return nil, false
		}
		return ranges, true
	}

	ports, hasPorts := parse("ports")
	alias, hasAlias := parse("mport")
	switch {
	case hasPorts && hasAlias:
		merged, err := nodeconfig.NormalizePortRanges(append(append([]nodeconfig.PortRange(nil), ports...), alias...))
		if err != nil || !nodeconfig.EqualPortRanges(ports, alias) {
			problems = append(problems, ConfigProblem{
				Diagnostic: nodeconfig.Diagnostic{
					Field:   "mport",
					Code:    nodeconfig.CodeConflict,
					Message: "与 ports 取值不一致，未选择其中任意一个",
				},
				Line: entry.line("mport"),
			})
			return nil, problems
		}
		return merged, problems
	case hasAlias:
		return alias, problems
	default:
		return ports, problems
	}
}

// yamlBoolValue 严格解析 YAML 布尔标量（support-x25519mlkem768 这类开关用）。
// 与 yamlTruthy 的宽松口径不同：非布尔值必须报错，不能把 "maybe" 静默当 false。
func yamlBoolValue(node *yaml.Node) (bool, bool) {
	if node == nil || node.Kind != yaml.ScalarNode || node.ShortTag() != "!!bool" {
		return false, false
	}
	var value bool
	if err := node.Decode(&value); err != nil {
		return false, false
	}
	return value, true
}

func yamlStringList(node *yaml.Node) ([]string, bool) {
	if node == nil {
		return nil, true
	}
	switch node.Kind {
	case yaml.ScalarNode:
		value := strings.TrimSpace(node.Value)
		if value == "" {
			return nil, true
		}
		parts := strings.Split(value, ",")
		out := make([]string, 0, len(parts))
		for _, part := range parts {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out, true
	case yaml.SequenceNode:
		out := make([]string, 0, len(node.Content))
		for _, item := range node.Content {
			if item.Kind != yaml.ScalarNode {
				return nil, false
			}
			if trimmed := strings.TrimSpace(item.Value); trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return out, true
	default:
		return nil, false
	}
}
