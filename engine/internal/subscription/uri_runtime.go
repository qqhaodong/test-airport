package subscription

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"ipcheck/engine/internal/nodeconfig"
)

// 本文件把分享链接（URI）映射为 nodeconfig.RuntimeConfig。
// 只接受第一轮能解释的参数：未知或未实现参数按字段报告，不静默降级。

func newConfig(protocol nodeconfig.Protocol, name string) nodeconfig.RuntimeConfig {
	return nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: protocol,
		Name:     name,
	}
}

func configURLPort(parsed *url.URL) (int, []ConfigProblem) {
	text := parsed.Port()
	if text == "" {
		return 0, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: "port", Code: nodeconfig.CodeMissing, Message: "缺少端口"},
		}}
	}
	port, err := strconv.Atoi(text)
	if err != nil || port < 1 || port > 65535 {
		return 0, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: "port", Code: nodeconfig.CodeInvalid, Message: "端口必须位于 1-65535"},
		}}
	}
	return port, nil
}

func queryStringList(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func queryTruthy(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// userinfoSecret 还原完整 userinfo。Trojan/Hysteria2 的凭据是一个整体字符串，
// 不能只取冒号前的用户名；密码里的冒号由 URL 编码承载，这里按原文拼回。
func userinfoSecret(parsed *url.URL) string {
	if parsed.User == nil {
		return ""
	}
	secret := parsed.User.Username()
	if password, ok := parsed.User.Password(); ok && password != "" {
		secret += ":" + password
	}
	return secret
}

// certificateFingerprint 按协议把 pinSHA256/fingerprint/fp 归一到证书摘要。
// Hysteria2 的 fp 表示证书摘要；与 VLESS 的 fp（uTLS ClientHello 指纹）语义不同。
func certificateFingerprint(query url.Values) (string, []ConfigProblem) {
	problems := make([]ConfigProblem, 0)
	value := ""
	source := ""
	for _, key := range []string{"pinSHA256", "fingerprint", "fp"} {
		candidate := strings.TrimSpace(query.Get(key))
		if candidate == "" {
			continue
		}
		if value == "" {
			value = candidate
			source = key
			continue
		}
		if candidate != value {
			problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{
				Field:   key,
				Code:    nodeconfig.CodeConflict,
				Message: "与 " + source + " 取值不一致",
			}})
		}
	}
	return value, problems
}

func unknownQueryProblems(query url.Values, allowed map[string]struct{}) []ConfigProblem {
	problems := make([]ConfigProblem, 0)
	for _, key := range sortedKeys(query) {
		if _, ok := allowed[key]; ok {
			continue
		}
		problems = append(problems, ConfigProblem{
			Diagnostic: nodeconfig.Diagnostic{
				Field:   key,
				Code:    nodeconfig.CodeUnsupported,
				Message: "不支持的查询参数，可能改变连接语义",
			},
		})
	}
	return problems
}

func parseURIQuery(parsed *url.URL) (url.Values, []ConfigProblem) {
	query, err := url.ParseQuery(parsed.RawQuery)
	if err == nil {
		return query, nil
	}
	return query, []ConfigProblem{{
		Diagnostic: nodeconfig.Diagnostic{Field: "query", Code: nodeconfig.CodeInvalid, Message: "查询参数编码不正确"},
	}}
}

func queryBoolValue(query url.Values, key string) (bool, []ConfigProblem) {
	values, present := query[key]
	if !present {
		return false, nil
	}
	if len(values) != 1 {
		return false, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: key, Code: nodeconfig.CodeInvalid, Message: "参数只能出现一次"},
		}}
	}
	switch strings.ToLower(strings.TrimSpace(values[0])) {
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	default:
		return false, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: key, Code: nodeconfig.CodeInvalid, Message: "应为布尔值"},
		}}
	}
}

func vlessConfigFromURI(raw string) (nodeconfig.RuntimeConfig, []ConfigProblem) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return nodeconfig.RuntimeConfig{}, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: "", Code: nodeconfig.CodeInvalid, Message: "VLESS 链接无法解析"},
		}}
	}
	cfg := newConfig(nodeconfig.ProtocolVLESS, fragment(parsed))
	problems := make([]ConfigProblem, 0)

	cfg.Server.Host = parsed.Hostname()
	if cfg.Server.Host == "" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "server", Code: nodeconfig.CodeMissing, Message: "缺少服务器地址"}})
	}
	port, portProblems := configURLPort(parsed)
	problems = append(problems, portProblems...)
	cfg.Server.Port = port

	uuid := ""
	if parsed.User != nil {
		uuid = parsed.User.Username()
	}
	if uuid == "" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "uuid", Code: nodeconfig.CodeMissing, Message: "缺少 VLESS 用户 ID"}})
	}

	query, queryProblems := parseURIQuery(parsed)
	problems = append(problems, queryProblems...)
	security := strings.ToLower(strings.TrimSpace(query.Get("security")))
	reality := false
	tlsEnabled := false
	switch security {
	case "", "none":
	case "tls":
		tlsEnabled = true
	case "reality":
		tlsEnabled = true
		reality = true
	default:
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "security", Code: nodeconfig.CodeUnsupported, Message: "TLS 模式不在第一轮支持范围内"}})
	}

	transportType := strings.ToLower(strings.TrimSpace(query.Get("type")))
	if transportType == "" {
		transportType = "tcp"
	}
	switch transportType {
	case "tcp", "ws":
	default:
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "type", Code: nodeconfig.CodeUnsupported, Message: "传输方式不在第一轮支持范围内"}})
	}

	encryption := strings.ToLower(strings.TrimSpace(query.Get("encryption")))
	if encryption != "" && encryption != "none" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "encryption", Code: nodeconfig.CodeUnsupported, Message: "额外加密不在第一轮支持范围内"}})
	}

	cfg.TLS = nodeconfig.TLSOptions{
		Enabled:                tlsEnabled,
		ServerName:             query.Get("sni"),
		ALPN:                   queryStringList(query.Get("alpn")),
		SkipCertVerify:         queryTruthy(query.Get("allowInsecure")) || queryTruthy(query.Get("insecure")),
		ClientFingerprint:      query.Get("fp"),
		CertificateFingerprint: query.Get("pinnedPeerCertificateChainSha256"),
	}

	mlkem, mlkemProblems := queryBoolValue(query, "support-x25519mlkem768")
	problems = append(problems, mlkemProblems...)
	_, hasMLKEM := query["support-x25519mlkem768"]
	if reality || query.Get("pbk") != "" || query.Get("sid") != "" || hasMLKEM {
		if !reality {
			if query.Get("pbk") != "" {
				problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "pbk", Code: nodeconfig.CodeConflict, Message: "REALITY 公钥需要 security=reality"}})
			}
			if query.Get("sid") != "" {
				problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "sid", Code: nodeconfig.CodeConflict, Message: "REALITY short-id 需要 security=reality"}})
			}
			if hasMLKEM && len(mlkemProblems) == 0 {
				problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "support-x25519mlkem768", Code: nodeconfig.CodeConflict, Message: "REALITY ML-KEM 开关需要 security=reality"}})
			}
		}
		cfg.Reality = &nodeconfig.RealityOptions{
			PublicKey:             query.Get("pbk"),
			ShortID:               query.Get("sid"),
			SupportX25519MLKEM768: mlkem,
		}
	}

	cfg.Transport = nodeconfig.TransportOptions{Type: nodeconfig.TransportType(transportType)}
	if transportType == "ws" {
		ws := &nodeconfig.WebSocketOptions{Path: query.Get("path")}
		if host := query.Get("host"); host != "" {
			ws.Headers = map[string]string{"Host": host}
		}
		cfg.Transport.WebSocket = ws
	} else if query.Get("host") != "" || query.Get("path") != "" {
		// TCP 头部伪装参数不在第一轮模型内，必须报出来而不是静默丢弃。
		if query.Get("host") != "" {
			problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "host", Code: nodeconfig.CodeUnsupported, Message: "TCP 头部伪装参数不在第一轮支持范围内"}})
		}
		if query.Get("path") != "" {
			problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "path", Code: nodeconfig.CodeUnsupported, Message: "TCP 头部伪装参数不在第一轮支持范围内"}})
		}
	}

	cfg.VLESS = &nodeconfig.VLESSOptions{UUID: uuid, Flow: query.Get("flow")}

	// UDP 支持：允许 0/1/true/false。
	udp, udpProblems := queryBoolValue(query, "udp")
	problems = append(problems, udpProblems...)
	cfg.VLESS.UDP = udp

	// headerType/quicSecurity：允许空或 none，非默认值报 unsupported。
	headerType := strings.ToLower(strings.TrimSpace(query.Get("headerType")))
	if headerType != "" && headerType != "none" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "headerType", Code: nodeconfig.CodeUnsupported, Message: "headerType 不在第一轮支持范围内"}})
	}
	quicSecurity := strings.ToLower(strings.TrimSpace(query.Get("quicSecurity")))
	if quicSecurity != "" && quicSecurity != "none" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "quicSecurity", Code: nodeconfig.CodeUnsupported, Message: "quicSecurity 不在第一轮支持范围内"}})
	}

	// serviceName：允许空值（gRPC 服务名），非空仍按现有 gRPC 不支持逻辑报错。
	serviceName := strings.TrimSpace(query.Get("serviceName"))
	if serviceName != "" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "serviceName", Code: nodeconfig.CodeUnsupported, Message: "gRPC 服务名不在第一轮支持范围内"}})
	}

	// pcs：允许空值（TCP 分片），非空报 unsupported。
	pcs := strings.TrimSpace(query.Get("pcs"))
	if pcs != "" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "pcs", Code: nodeconfig.CodeUnsupported, Message: "pcs 不在第一轮支持范围内"}})
	}

	allowed := fieldSet(
		"encryption", "security", "sni", "fp", "alpn", "flow", "pbk", "sid",
		"support-x25519mlkem768",
		"type", "host", "path", "allowInsecure", "insecure",
		"pinnedPeerCertificateChainSha256",
		"udp", "headerType", "quicSecurity", "serviceName", "pcs",
	)
	problems = append(problems, unknownQueryProblems(query, allowed)...)
	return cfg, problems
}

func hysteria2ConfigFromURI(raw string) (nodeconfig.RuntimeConfig, []ConfigProblem) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return nodeconfig.RuntimeConfig{}, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: "", Code: nodeconfig.CodeInvalid, Message: "Hysteria2 链接无法解析"},
		}}
	}
	cfg := newConfig(nodeconfig.ProtocolHysteria2, fragment(parsed))
	problems := make([]ConfigProblem, 0)

	cfg.Server.Host = parsed.Hostname()
	if cfg.Server.Host == "" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "server", Code: nodeconfig.CodeMissing, Message: "缺少服务器地址"}})
	}
	port, portProblems := configURLPort(parsed)
	problems = append(problems, portProblems...)
	cfg.Server.Port = port

	auth := userinfoSecret(parsed)
	if auth == "" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "password", Code: nodeconfig.CodeMissing, Message: "缺少 Hysteria2 认证信息"}})
	}

	query := parsed.Query()
	certFingerprint, fingerprintProblems := certificateFingerprint(query)
	problems = append(problems, fingerprintProblems...)

	cfg.TLS = nodeconfig.TLSOptions{
		Enabled:                true,
		ServerName:             query.Get("sni"),
		ALPN:                   queryStringList(query.Get("alpn")),
		SkipCertVerify:         queryTruthy(query.Get("insecure")) || queryTruthy(query.Get("allowInsecure")),
		CertificateFingerprint: certFingerprint,
	}
	cfg.Transport = nodeconfig.TransportOptions{Type: nodeconfig.TransportQUIC}

	ports, portProblems := hysteria2QueryPorts(query)
	problems = append(problems, portProblems...)
	cfg.Hysteria2 = &nodeconfig.Hysteria2Options{
		Password:     auth,
		Ports:        ports,
		HopInterval:  query.Get("hop-interval"),
		Obfs:         query.Get("obfs"),
		ObfsPassword: query.Get("obfs-password"),
		Up:           query.Get("up"),
		Down:         query.Get("down"),
	}

	allowed := fieldSet(
		"sni", "insecure", "allowInsecure", "pinSHA256", "fingerprint", "fp",
		"mport", "ports", "alpn", "obfs", "obfs-password", "hop-interval",
		"up", "down",
	)
	problems = append(problems, unknownQueryProblems(query, allowed)...)
	return cfg, problems
}

func hysteria2QueryPorts(query url.Values) ([]nodeconfig.PortRange, []ConfigProblem) {
	problems := make([]ConfigProblem, 0)
	parse := func(field string) ([]nodeconfig.PortRange, bool) {
		value := strings.TrimSpace(query.Get(field))
		if value == "" {
			return nil, false
		}
		ranges, err := nodeconfig.ParsePortSet(value)
		if err != nil {
			problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: field, Code: nodeconfig.CodeInvalid, Message: "端口集合格式不正确"}})
			return nil, false
		}
		return ranges, true
	}
	ports, hasPorts := parse("ports")
	alias, hasAlias := parse("mport")
	switch {
	case hasPorts && hasAlias:
		if !nodeconfig.EqualPortRanges(ports, alias) {
			problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "mport", Code: nodeconfig.CodeConflict, Message: "与 ports 取值不一致，未选择其中任意一个"}})
			return nil, problems
		}
		merged, err := nodeconfig.NormalizePortRanges(append(append([]nodeconfig.PortRange(nil), ports...), alias...))
		if err != nil {
			problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "ports", Code: nodeconfig.CodeInvalid, Message: "端口集合格式不正确"}})
			return nil, problems
		}
		return merged, problems
	case hasAlias:
		return alias, problems
	default:
		return ports, problems
	}
}

func shadowsocksConfigFromURI(raw string) (nodeconfig.RuntimeConfig, []ConfigProblem) {
	node, err := parseShadowsocks(raw)
	if err != nil {
		return nodeconfig.RuntimeConfig{}, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: "", Code: nodeconfig.CodeInvalid, Message: err.Error()},
		}}
	}
	cfg := newConfig(nodeconfig.ProtocolShadowsocks, node.Name)
	cfg.Server = nodeconfig.Endpoint{Host: node.Host, Port: node.Port}
	cfg.Transport = nodeconfig.TransportOptions{Type: nodeconfig.TransportTCP}

	problems := make([]ConfigProblem, 0)
	method, password, splitErr := splitMethodPassword(node.Credential)
	if splitErr != nil {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "password", Code: nodeconfig.CodeInvalid, Message: "SS 凭据应为 加密方式:密码"}})
	}
	cfg.Shadowsocks = &nodeconfig.ShadowsocksOptions{Method: method, Password: password}

	// SS 的 query（plugin/uot 等）会改变传输语义；第一轮不实现，逐项报告。
	body := raw
	if fragmentIndex := strings.Index(body, "#"); fragmentIndex >= 0 {
		body = body[:fragmentIndex]
	}
	if index := strings.Index(body, "?"); index >= 0 {
		if values, parseErr := url.ParseQuery(body[index+1:]); parseErr == nil {
			problems = append(problems, unknownQueryProblems(values, fieldSet())...)
		}
	}
	return cfg, problems
}

func vmessConfigFromURI(raw string) (nodeconfig.RuntimeConfig, []ConfigProblem) {
	encoded := strings.TrimPrefix(raw, "vmess://")
	if index := strings.Index(encoded, "#"); index >= 0 {
		encoded = encoded[:index]
	}
	decoded, err := decodeBase64Loose(strings.TrimSpace(encoded))
	if err != nil {
		return nodeconfig.RuntimeConfig{}, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: "", Code: nodeconfig.CodeInvalid, Message: "vmess 内容不是合法 base64"},
		}}
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(decoded), &payload); err != nil {
		return nodeconfig.RuntimeConfig{}, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: "", Code: nodeconfig.CodeInvalid, Message: "vmess 内容不是合法 JSON"},
		}}
	}

	cfg := newConfig(nodeconfig.ProtocolVMess, stringValue(payload["ps"]))
	problems := make([]ConfigProblem, 0)
	cfg.Server.Host = strings.TrimSpace(stringValue(payload["add"]))
	if cfg.Server.Host == "" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "add", Code: nodeconfig.CodeMissing, Message: "缺少服务器地址"}})
	}
	port, portErr := toPort(payload["port"])
	if portErr != nil {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "port", Code: nodeconfig.CodeInvalid, Message: "端口必须位于 1-65535"}})
	} else {
		cfg.Server.Port = port
	}
	uuid := strings.TrimSpace(stringValue(payload["id"]))
	if uuid == "" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "id", Code: nodeconfig.CodeMissing, Message: "缺少用户 ID"}})
	}

	network := strings.ToLower(strings.TrimSpace(stringValue(payload["net"])))
	if network == "" {
		network = "tcp"
	}
	switch network {
	case "tcp", "ws":
	default:
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "net", Code: nodeconfig.CodeUnsupported, Message: "传输方式不在第一轮支持范围内"}})
	}
	headerType := strings.ToLower(strings.TrimSpace(stringValue(payload["type"])))
	if headerType != "" && headerType != "none" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "type", Code: nodeconfig.CodeUnsupported, Message: "TCP 头部伪装参数不在第一轮支持范围内"}})
	}

	tlsMode := strings.ToLower(strings.TrimSpace(stringValue(payload["tls"])))
	tlsEnabled := false
	switch tlsMode {
	case "", "none":
	case "tls":
		tlsEnabled = true
	default:
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "tls", Code: nodeconfig.CodeUnsupported, Message: "TLS 模式不在第一轮支持范围内"}})
	}
	cfg.TLS = nodeconfig.TLSOptions{
		Enabled:           tlsEnabled,
		ServerName:        stringValue(payload["sni"]),
		ALPN:              anyStringList(payload["alpn"]),
		SkipCertVerify:    queryTruthy(stringValue(payload["allowInsecure"])) || queryTruthy(stringValue(payload["insecure"])),
		ClientFingerprint: stringValue(payload["fp"]),
	}
	cfg.Transport = nodeconfig.TransportOptions{Type: nodeconfig.TransportType(network)}
	if network == "ws" {
		ws := &nodeconfig.WebSocketOptions{Path: stringValue(payload["path"])}
		if host := strings.TrimSpace(stringValue(payload["host"])); host != "" {
			ws.Headers = map[string]string{"Host": host}
		}
		cfg.Transport.WebSocket = ws
	}
	alterID := 0
	if text := stringValue(payload["aid"]); text != "" {
		parsed, parseErr := strconv.Atoi(strings.TrimSpace(text))
		if parseErr == nil && parsed >= 0 {
			alterID = parsed
		}
	}
	cfg.VMess = &nodeconfig.VMessOptions{
		UUID:    uuid,
		AlterID: alterID,
		Cipher:  stringValue(payload["scy"]),
	}

	// UDP 支持：允许 0/1/true/false。
	udpText := stringValue(payload["udp"])
	if udpText != "" {
		udp, err := strconv.ParseBool(strings.ToLower(strings.TrimSpace(udpText)))
		if err == nil {
			cfg.VMess.UDP = udp
		} else {
			problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "udp", Code: nodeconfig.CodeInvalid, Message: "应为布尔值"}})
		}
	}

	allowed := fieldSet(
		"v", "ps", "add", "port", "id", "aid", "scy", "net", "type", "host",
		"path", "tls", "sni", "alpn", "fp", "allowInsecure", "insecure", "udp",
	)
	for _, key := range sortedKeys(payload) {
		if _, ok := allowed[key]; ok {
			continue
		}
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: key, Code: nodeconfig.CodeUnsupported, Message: "不支持的字段，可能改变连接语义"}})
	}
	return cfg, problems
}

func trojanConfigFromURI(raw string) (nodeconfig.RuntimeConfig, []ConfigProblem) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return nodeconfig.RuntimeConfig{}, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: "", Code: nodeconfig.CodeInvalid, Message: "trojan 链接无法解析"},
		}}
	}
	cfg := newConfig(nodeconfig.ProtocolTrojan, fragment(parsed))
	problems := make([]ConfigProblem, 0)
	cfg.Server.Host = parsed.Hostname()
	if cfg.Server.Host == "" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "server", Code: nodeconfig.CodeMissing, Message: "缺少服务器地址"}})
	}
	port, portProblems := configURLPort(parsed)
	problems = append(problems, portProblems...)
	cfg.Server.Port = port

	password := userinfoSecret(parsed)
	if password == "" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "password", Code: nodeconfig.CodeMissing, Message: "缺少 Trojan 密码"}})
	}

	query := parsed.Query()
	serverName, aliasProblems := pickQueryAlias(query, "sni", "peer")
	problems = append(problems, aliasProblems...)
	cfg.TLS = nodeconfig.TLSOptions{
		Enabled:           true,
		ServerName:        serverName,
		ALPN:              queryStringList(query.Get("alpn")),
		SkipCertVerify:    queryTruthy(query.Get("allowInsecure")) || queryTruthy(query.Get("insecure")),
		ClientFingerprint: query.Get("fp"),
	}

	transportType := strings.ToLower(strings.TrimSpace(query.Get("type")))
	if transportType == "" {
		transportType = strings.ToLower(strings.TrimSpace(query.Get("network")))
	}
	if transportType == "" {
		transportType = "tcp"
	}
	switch transportType {
	case "tcp", "ws":
	default:
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "type", Code: nodeconfig.CodeUnsupported, Message: "传输方式不在第一轮支持范围内"}})
	}
	if security := strings.ToLower(strings.TrimSpace(query.Get("security"))); security != "" && security != "tls" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "security", Code: nodeconfig.CodeConflict, Message: "Trojan 固定使用 TLS"}})
	}
	cfg.Transport = nodeconfig.TransportOptions{Type: nodeconfig.TransportType(transportType)}
	if transportType == "ws" {
		ws := &nodeconfig.WebSocketOptions{Path: query.Get("path")}
		if host := query.Get("host"); host != "" {
			ws.Headers = map[string]string{"Host": host}
		}
		cfg.Transport.WebSocket = ws
	}
	cfg.Trojan = &nodeconfig.TrojanOptions{Password: password}

	allowed := fieldSet(
		"sni", "peer", "alpn", "allowInsecure", "insecure", "fp", "type",
		"network", "path", "host", "security",
	)
	problems = append(problems, unknownQueryProblems(query, allowed)...)
	return cfg, problems
}

// socks5ConfigFromURI 保留 URI 的用户认证、UDP 及本应用支持的 SOCKS5 TLS 参数。
func socks5ConfigFromURI(raw string) (nodeconfig.RuntimeConfig, []ConfigProblem) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return nodeconfig.RuntimeConfig{}, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: "", Code: nodeconfig.CodeInvalid, Message: "socks5 链接无法解析"},
		}}
	}
	cfg := newConfig(nodeconfig.ProtocolSocks5, fragment(parsed))
	problems := make([]ConfigProblem, 0)

	cfg.Server.Host = parsed.Hostname()
	if cfg.Server.Host == "" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{Field: "server", Code: nodeconfig.CodeMissing, Message: "缺少服务器地址"}})
	}
	port, portProblems := configURLPort(parsed)
	problems = append(problems, portProblems...)
	cfg.Server.Port = port

	if parsed.Path != "" && parsed.Path != "/" {
		problems = append(problems, ConfigProblem{Diagnostic: nodeconfig.Diagnostic{
			Field: "path", Code: nodeconfig.CodeUnsupported, Message: "SOCKS5 链接不支持路径参数",
		}})
	}
	query, queryProblems := parseURIQuery(parsed)
	problems = append(problems, queryProblems...)
	tlsEnabled, tlsProblems := queryBoolValue(query, "tls")
	problems = append(problems, tlsProblems...)
	udp, udpProblems := queryBoolValue(query, "udp")
	problems = append(problems, udpProblems...)
	skipCertVerify := false
	for _, key := range []string{"skip-cert-verify", "allowInsecure", "insecure"} {
		value, boolProblems := queryBoolValue(query, key)
		problems = append(problems, boolProblems...)
		skipCertVerify = skipCertVerify || value
	}
	cfg.TLS = nodeconfig.TLSOptions{
		Enabled:                tlsEnabled,
		SkipCertVerify:         skipCertVerify,
		CertificateFingerprint: query.Get("fingerprint"),
	}
	cfg.Transport = nodeconfig.TransportOptions{Type: nodeconfig.TransportTCP}

	username := ""
	password := ""
	if parsed.User != nil {
		username = parsed.User.Username()
		password, _ = parsed.User.Password()
	}
	cfg.Socks5 = &nodeconfig.Socks5Options{
		Username: username,
		Password: password,
		UDP:      udp,
	}

	allowed := fieldSet(
		"tls", "udp", "skip-cert-verify", "allowInsecure", "insecure", "fingerprint",
	)
	problems = append(problems, unknownQueryProblems(query, allowed)...)
	return cfg, problems
}

func pickQueryAlias(query url.Values, primary, alias string) (string, []ConfigProblem) {
	primaryValue := strings.TrimSpace(query.Get(primary))
	aliasValue := strings.TrimSpace(query.Get(alias))
	if primaryValue != "" && aliasValue != "" && primaryValue != aliasValue {
		return primaryValue, []ConfigProblem{{
			Diagnostic: nodeconfig.Diagnostic{Field: alias, Code: nodeconfig.CodeConflict, Message: "与 " + primary + " 冲突"},
		}}
	}
	if primaryValue != "" {
		return primaryValue, nil
	}
	return aliasValue, nil
}

func stringValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case int:
		return strconv.Itoa(typed)
	case bool:
		if typed {
			return "true"
		}
		return "false"
	default:
		return ""
	}
}

func anyStringList(value any) []string {
	switch typed := value.(type) {
	case string:
		return queryStringList(typed)
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			text := strings.TrimSpace(stringValue(item))
			if text != "" {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}
