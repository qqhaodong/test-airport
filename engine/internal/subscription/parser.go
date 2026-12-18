// Package subscription 解析代理节点摘要与版本化规范运行配置。
//
// 只做解析与规范化，不抓网络；抓取由 api 层用带超时的 HTTP 客户端完成。
// 节点的凭据保存在 Node.Credential 或 nodeconfig 参数块中，绝不写入错误信息或日志。
package subscription

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"ipcheck/engine/internal/nodeconfig"
)

// Node 是一条解析后的节点记录。
type Node struct {
	Name        string
	Protocol    string
	Host        string
	Port        int
	Transport   string
	TLS         bool
	Credential  string `json:"-"`
	Fingerprint string
	// Region 是从节点名推导出的地区代码（如 HK / JP / US）；推不出为空。
	// 它是「按地区」检查范围的唯一数据来源，不参与协议配置。
	Region string
	// Config 是同一条目解析出的版本化规范运行配置（含 SNI/REALITY/WS 头/
	// 端口跳跃等执行参数与凭据）。它只用于落库到私密列，绝不参与 JSON 输出；
	// nil 表示规范解析未成功——摘要字段仍然可用，落库时会显式标记
	// 「本次未生成完整参数」，不在这里补默认值。
	Config *nodeconfig.RuntimeConfig `json:"-"`
	// transportDigest 保存规范化的传输摘要（type/ws path/ws host/serviceName），
	// 用于 Config==nil 时的去重指纹。Config!=nil 时使用 Identity 口径。
	transportDigest string `json:"-"`
}

// ParseError 表示单条链接无法解析，Kind 用于给界面可读分类。
type ParseError struct {
	Kind    string
	Message string
}

func (e *ParseError) Error() string { return e.Message }

// Issue 是订阅内容中某一项的问题；Field 为字段级诊断的字段名（可空）。
type Issue struct {
	Line   int    `json:"line"`
	Field  string `json:"field,omitempty"`
	Reason string `json:"reason"`
	Kind   string `json:"kind"`
}

var supportedSchemes = []string{"ss", "vmess", "trojan", "vless", "hysteria2", "hy2", "socks5"}

// SupportedSchemes 返回支持的协议前缀。
func SupportedSchemes() []string { return append([]string(nil), supportedSchemes...) }

// ParseURI 解析一条分享链接。
func ParseURI(raw string) (Node, error) {
	line := strings.TrimSpace(raw)
	if line == "" {
		return Node{}, &ParseError{Kind: "empty", Message: "链接为空"}
	}
	scheme := strings.ToLower(line)
	if idx := strings.Index(scheme, "://"); idx > 0 {
		scheme = scheme[:idx]
	} else {
		return Node{}, &ParseError{Kind: "malformed", Message: "缺少协议前缀（应为 ss:// 等）"}
	}

	var (
		node Node
		err  error
	)
	switch scheme {
	case "ss":
		node, err = parseShadowsocks(line)
	case "vmess":
		node, err = parseVmess(line)
	case "trojan":
		node, err = parseTrojan(line)
	case "vless":
		node, err = parseVless(line)
	case "socks5":
		node, err = parseSocks5(line)
	case "hysteria2", "hy2":
		node, err = parseHysteria2(line)
	default:
		return Node{}, &ParseError{
			Kind:    "unsupported_scheme",
			Message: fmt.Sprintf("不支持的协议：%s", scheme),
		}
	}
	if err != nil {
		return Node{}, err
	}
	// 地区来自节点名里自带的旗帜 / 地区词（订阅只给名字，没有结构化字段）。
	// 推不出来就留空：空地区不会被任何「按地区」范围选中，也不冒充某个地区。
	node.Region = RegionFromName(node.Name)
	// 同一条链接再走一次规范解析，把执行参数（SNI/REALITY/WS/端口跳跃）带上：
	// 摘要结构装不下这些字段，落库时缺了它们就只能生成内核无法执行的配置。
	node = attachURIConfig(node, line)
	return node, nil
}

// utf8BOM 是 UTF-8 字节序标记：部分订阅源会在正文开头带上，解析前剥掉。
const utf8BOM = "\xef\xbb\xbf"

// ParsePayload 解析整份订阅内容（不带源条目账目）。
//
// 三类入口（订阅链接、粘贴内容、本地文件）共用同一契约，均支持：
// 明文链接列表、整份 base64 编码后的链接列表、Clash/mihomo YAML（含 base64 包裹的 YAML）。
// 单条节点解析失败只记一条带行号的 Issue，不影响其余节点；整份无法解析才返回错误。
func ParsePayload(body []byte) ([]Node, []Issue, error) {
	nodes, issues, _, err := ParsePayloadWithStats(body)
	return nodes, issues, err
}

// ParsePayloadWithStats 解析整份订阅内容并返回源条目账目（设计 §6）。
// 账目按条目统计：每个实际协议条目只进入一个分类（完整/不完整/解析重复/
// 解析失败），空行与注释不计；详见 stats.go 的口径说明。
func ParsePayloadWithStats(body []byte) ([]Node, []Issue, PayloadStats, error) {
	text, isYAML, err := preparePayload(body)
	if err != nil {
		return nil, nil, newPayloadStats(), err
	}
	stats := newPayloadStats()
	// YAML 先判定：proxies 段里的值可能自带 "://"，不能靠链接前缀分流。
	if isYAML {
		nodes, issues, err := parseClashYAMLWithStats(text, &stats)
		return nodes, issues, stats, err
	}

	lines := strings.Split(text, "\n")
	nodes := make([]Node, 0, len(lines))
	issues := make([]Issue, 0)
	seen := map[string]bool{}
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
			continue
		}
		// 从这里开始是实际协议条目：无论解析成败都计入总数。
		stats.SourceCount++
		node, err := ParseURI(trimmed)
		if err != nil {
			stats.Failed++
			stats.countKind(uriSchemeOf(trimmed))
			kind := "malformed"
			var pe *ParseError
			if ok := asParseError(err, &pe); ok {
				kind = pe.Kind
			}
			issues = append(issues, Issue{Line: index + 1, Reason: err.Error(), Kind: kind})
			continue
		}
		// 摘要成功但规范配置没配上：这条目带着第一轮不支持的参数组合。
		// 必须按字段与行号如实报告，不能静默降级成「看起来正常的 TCP 节点」。
		if node.Config == nil {
			issues = append(issues, uriConfigIssues(trimmed, index+1)...)
		}
		// 条目级互斥分类：重复优先于字段级问题——重复条目只算 duplicated，
		// 不再同时算 skipped（即便它也带字段级问题）。
		if seen[node.Fingerprint] {
			stats.ParsedDuplicates++
			stats.countKind(node.Protocol)
			issues = append(issues, Issue{Line: index + 1, Reason: "与前面的节点重复，已跳过", Kind: "duplicate"})
			continue
		}
		seen[node.Fingerprint] = true
		stats.countKind(node.Protocol)
		if node.Config == nil {
			stats.Incomplete++
		} else {
			stats.Complete++
		}
		nodes = append(nodes, node)
	}
	return nodes, issues, stats, nil
}

func asParseError(err error, target **ParseError) bool {
	if pe, ok := err.(*ParseError); ok {
		*target = pe
		return true
	}
	return false
}

func parseShadowsocks(raw string) (Node, error) {
	rest := strings.TrimPrefix(raw, "ss://")
	name := ""
	if idx := strings.Index(rest, "#"); idx >= 0 {
		name = decodeFragment(rest[idx+1:])
		rest = rest[:idx]
	}
	if idx := strings.Index(rest, "?"); idx >= 0 {
		rest = rest[:idx]
	}

	var method, password, hostport string
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		// 形式一：ss://base64(method:password)@host:port
		head := rest[:at]
		decoded, err := decodeBase64Loose(head)
		if err != nil {
			return Node{}, &ParseError{Kind: "malformed", Message: "ss 凭据段不是合法 base64"}
		}
		method, password, err = splitMethodPassword(decoded)
		if err != nil {
			return Node{}, err
		}
		hostport = rest[at+1:]
	} else {
		// 形式二：ss://base64(method:password@host:port)
		decoded, err := decodeBase64Loose(rest)
		if err != nil {
			return Node{}, &ParseError{Kind: "malformed", Message: "ss 链接不是合法 base64"}
		}
		at := strings.LastIndex(decoded, "@")
		if at < 0 {
			return Node{}, &ParseError{Kind: "malformed", Message: "ss 链接缺少主机信息"}
		}
		method, password, err = splitMethodPassword(decoded[:at])
		if err != nil {
			return Node{}, err
		}
		hostport = decoded[at+1:]
	}

	host, port, err := splitHostPort(hostport)
	if err != nil {
		return Node{}, err
	}
	if strings.TrimSpace(method) == "" || password == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "ss 链接缺少加密方式或密码"}
	}
	node := Node{
		Name:       defaultName(name, host, port),
		Protocol:   "ss",
		Host:       host,
		Port:       port,
		Credential: method + ":" + password,
	}
	node.Fingerprint = fingerprint(node)
	return node, nil
}

func splitMethodPassword(segment string) (string, string, error) {
	idx := strings.Index(segment, ":")
	if idx <= 0 {
		return "", "", &ParseError{Kind: "malformed", Message: "ss 凭据应为 加密方式:密码"}
	}
	return segment[:idx], segment[idx+1:], nil
}

func parseVmess(raw string) (Node, error) {
	encoded := strings.TrimPrefix(raw, "vmess://")
	if idx := strings.Index(encoded, "#"); idx >= 0 {
		encoded = encoded[:idx]
	}
	decoded, err := decodeBase64Loose(strings.TrimSpace(encoded))
	if err != nil {
		return Node{}, &ParseError{Kind: "malformed", Message: "vmess 内容不是合法 base64"}
	}
	var payload struct {
		PS   string `json:"ps"`
		Add  string `json:"add"`
		Port any    `json:"port"`
		ID   string `json:"id"`
		Net  string `json:"net"`
		Host string `json:"host"`
		Path string `json:"path"`
		TLS  string `json:"tls"`
		SNI  string `json:"sni"`
	}
	if err := json.Unmarshal([]byte(decoded), &payload); err != nil {
		return Node{}, &ParseError{Kind: "malformed", Message: "vmess 内容不是合法 JSON"}
	}
	host := strings.TrimSpace(payload.Add)
	if host == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "vmess 缺少服务器地址（add）"}
	}
	port, err := toPort(payload.Port)
	if err != nil {
		return Node{}, err
	}
	if strings.TrimSpace(payload.ID) == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "vmess 缺少用户 ID（id）"}
	}
	transport := strings.TrimSpace(payload.Net)
	if transport == "" {
		transport = "tcp"
	}
	node := Node{
		Name:       defaultName(payload.PS, host, port),
		Protocol:   "vmess",
		Host:       host,
		Port:       port,
		Transport:  transport,
		TLS:        strings.EqualFold(payload.TLS, "tls"),
		Credential: payload.ID,
	}
	node.Fingerprint = fingerprint(node)
	return node, nil
}

func parseTrojan(raw string) (Node, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return Node{}, &ParseError{Kind: "malformed", Message: "trojan 链接无法解析"}
	}
	password := ""
	if parsed.User != nil {
		password = parsed.User.Username()
	}
	if password == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "trojan 缺少密码"}
	}
	host := parsed.Hostname()
	port, err := toPort(parsed.Port())
	if err != nil {
		return Node{}, err
	}
	if host == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "trojan 缺少服务器地址"}
	}
	query := parsed.Query()
	node := Node{
		Name:       defaultName(fragment(parsed), host, port),
		Protocol:   "trojan",
		Host:       host,
		Port:       port,
		Transport:  defaultTransport(query.Get("type")),
		TLS:        true,
		Credential: password,
	}
	node.Fingerprint = fingerprint(node)
	return node, nil
}

// parseSocks5 提取 socks5:// 链接的摘要字段。凭据是 userinfo（username[:password]），
// 完整执行参数由 socks5ConfigFromURI 产出规范配置。
func parseSocks5(raw string) (Node, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return Node{}, &ParseError{Kind: "malformed", Message: "socks5 链接无法解析"}
	}
	host := parsed.Hostname()
	port, err := toPort(parsed.Port())
	if err != nil {
		return Node{}, err
	}
	if host == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "socks5 缺少服务器地址"}
	}
	query := parsed.Query()
	node := Node{
		Name:       defaultName(fragment(parsed), host, port),
		Protocol:   "socks5",
		Host:       host,
		Port:       port,
		Transport:  "tcp",
		TLS:        queryTruthy(query.Get("tls")),
		Credential: userinfoSecret(parsed),
	}
	node.Fingerprint = fingerprint(node)
	return node, nil
}

func parseHysteria2(raw string) (Node, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return Node{}, &ParseError{Kind: "malformed", Message: "hysteria2 链接无法解析"}
	}
	auth := ""
	if parsed.User != nil {
		auth = parsed.User.Username()
	}
	if auth == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "hysteria2 缺少认证信息"}
	}
	host := parsed.Hostname()
	port, err := toPort(parsed.Port())
	if err != nil {
		return Node{}, err
	}
	if host == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "hysteria2 缺少服务器地址"}
	}
	node := Node{
		Name:       defaultName(fragment(parsed), host, port),
		Protocol:   "hysteria2",
		Host:       host,
		Port:       port,
		Transport:  "quic",
		TLS:        true,
		Credential: auth,
	}
	node.Fingerprint = fingerprint(node)
	return node, nil
}

// parseVless 提取 VLESS 链接的摘要字段。
//
// 摘要只回答「这是哪台服务器、什么协议、走不走 TLS」；WS path、REALITY、
// Vision flow 等执行参数由规范解析器（ParseURIConfig）负责并配对到
// Node.Config。摘要与规范各自独立成功才算配对成功：不支持的第一轮组合
// （gRPC/H2/额外加密等）摘要仍可成功，规范解析会按字段报出 skipped，
// 落库时该节点被标成「本次未生成完整参数」而不是静默降级为 TCP。
func parseVless(raw string) (Node, error) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return Node{}, &ParseError{Kind: "malformed", Message: "vless 链接无法解析"}
	}
	host := parsed.Hostname()
	if host == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "vless 节点缺少服务器地址"}
	}
	port, err := toPort(parsed.Port())
	if err != nil {
		return Node{}, err
	}
	uuid := ""
	if parsed.User != nil {
		uuid = parsed.User.Username()
	}
	if uuid == "" {
		return Node{}, &ParseError{Kind: "missing_field", Message: "vless 节点缺少用户 ID"}
	}
	query := parsed.Query()
	transport := strings.ToLower(strings.TrimSpace(query.Get("type")))
	if transport == "" {
		transport = "tcp"
	}
	tlsEnabled := false
	switch strings.ToLower(strings.TrimSpace(query.Get("security"))) {
	case "tls", "reality":
		tlsEnabled = true
	}
	node := Node{
		Name:       defaultName(fragment(parsed), host, port),
		Protocol:   "vless",
		Host:       host,
		Port:       port,
		Transport:  transport,
		TLS:        tlsEnabled,
		Credential: uuid,
	}
	// Config==nil 时的传输摘要：从原始 URI 提取规范化字段参与指纹。
	// 至少包含 type、ws path、ws host、serviceName。
	if transport == "ws" {
		wsPath := query.Get("path")
		wsHost := query.Get("host")
		serviceName := query.Get("serviceName")
		node.transportDigest = fmt.Sprintf("%s|%s|%s|%s", transport, wsPath, wsHost, serviceName)
	} else {
		node.transportDigest = transport
	}
	node.Fingerprint = fingerprint(node)
	return node, nil
}

func splitHostPort(value string) (string, int, error) {
	host, portText, err := net.SplitHostPort(strings.TrimSpace(value))
	if err != nil {
		return "", 0, &ParseError{Kind: "malformed", Message: "主机端口格式应为 host:port"}
	}
	port, portErr := toPort(portText)
	if portErr != nil {
		return "", 0, portErr
	}
	if strings.TrimSpace(host) == "" {
		return "", 0, &ParseError{Kind: "missing_field", Message: "缺少服务器地址"}
	}
	return host, port, nil
}

func toPort(value any) (int, error) {
	switch typed := value.(type) {
	case nil:
		return 0, &ParseError{Kind: "missing_field", Message: "缺少端口"}
	case string:
		port, err := strconv.Atoi(strings.TrimSpace(typed))
		if err != nil {
			return 0, &ParseError{Kind: "malformed", Message: "端口不是数字"}
		}
		return checkPort(port)
	case float64:
		return checkPort(int(typed))
	case int:
		return checkPort(typed)
	default:
		return 0, &ParseError{Kind: "malformed", Message: "端口类型无法识别"}
	}
}

func checkPort(port int) (int, error) {
	if port <= 0 || port > 65535 {
		return 0, &ParseError{Kind: "malformed", Message: "端口超出 1-65535"}
	}
	return port, nil
}

func defaultTransport(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "tcp"
	}
	return trimmed
}

func defaultName(name, host string, port int) string {
	trimmed := strings.TrimSpace(name)
	if trimmed != "" {
		return trimmed
	}
	return fmt.Sprintf("%s:%d", host, port)
}

func fragment(parsed *url.URL) string {
	return decodeFragment(parsed.Fragment)
}

func decodeFragment(value string) string {
	if value == "" {
		return ""
	}
	if decoded, err := url.QueryUnescape(value); err == nil {
		return decoded
	}
	return value
}

// decodeBase64Loose 兼容标准/URL 安全、有无 padding 的 base64。
func decodeBase64Loose(value string) (string, error) {
	cleaned := strings.TrimSpace(value)
	cleaned = strings.ReplaceAll(cleaned, "\n", "")
	cleaned = strings.ReplaceAll(cleaned, "\r", "")
	if decoded, err := base64.StdEncoding.DecodeString(cleaned); err == nil {
		return string(decoded), nil
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(cleaned); err == nil {
		return string(decoded), nil
	}
	if decoded, err := base64.URLEncoding.DecodeString(cleaned); err == nil {
		return string(decoded), nil
	}
	if decoded, err := base64.RawURLEncoding.DecodeString(cleaned); err == nil {
		return string(decoded), nil
	}
	return "", fmt.Errorf("invalid base64")
}

// fingerprint 用于去重：同一协议/地址/端口/传输/凭据视为同一节点。
//
// 规范配置成功配对时，再把它的连接语义身份（Identity——包含 WS path、
// SNI、REALITY short-id、端口集合等关键参数）并入：同一 host:port 上
// 「只差一个 WS path」的两条 VLESS 不是同一个节点，不得误合并。配置未
// 配对（旧数据/规范解析失败）时保持原口径，行为与历史版本一致。
//
// Config==nil 时，使用 transportDigest 参与指纹（至少包含 type、ws path、
// ws host、serviceName），避免「同 host:port+uuid、不同 WS path」的节点被误判重复。
func fingerprint(node Node) string {
	parts := []string{
		node.Protocol,
		strings.ToLower(node.Host),
		strconv.Itoa(node.Port),
		node.Transport,
		strconv.FormatBool(node.TLS),
		node.Credential,
	}
	if node.Config != nil {
		// Config 只在规范解析+Normalize 全部成功后才会被配上，
		// Identity 正常不会失败；真失败就退回原口径，不去猜。
		if identity, err := node.Config.Identity(); err == nil {
			parts = append(parts, identity)
		}
	} else if node.transportDigest != "" {
		// Config==nil 时使用传输摘要（VLESS 已填充），避免 WS path 差异导致误判重复。
		parts = append(parts, node.transportDigest)
	}
	raw := strings.Join(parts, "|")
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

// MaskCredential 只用于诊断输出：保留首尾各 2 个字符。
// 正常响应里不应出现凭据本身，也不需要掩码值。
func MaskCredential(value string) string {
	if value == "" {
		return ""
	}
	if len(value) <= 4 {
		return "***"
	}
	return value[:2] + "***" + value[len(value)-2:]
}
