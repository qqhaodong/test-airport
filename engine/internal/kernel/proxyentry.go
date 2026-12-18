package kernel

// 统一生成器（订阅兼容设计 §7.2）：同一份版本化规范 RuntimeConfig 渲染成
// mihomo proxies 段的一个条目，供三处共用——
//   - 单节点体检（BuildConfig，检查路径的内核配置）；
//   - YAML 导出（export 包 proxyLines 有规范配置时走这里）；
//   - 订阅分发（经 export.Build 同一入口）。
//
// 之前三条路各自拼接字符串，WS path/headers、SNI/ALPN、REALITY、端口跳跃
// 全都丢；现在只有这一处知道「RuntimeConfig → mihomo 字段」怎么映射，
// 参数语义在三处输出逐字段一致。
//
// 私密字段纪律：占位模式下 UUID、用户名、密码、混淆密码、WS 认证头值写占位符；
// SNI、ALPN、REALITY 公钥/short-id、证书指纹不是凭据，原样保留。
// 条目里绝不出现规范配置的 Name 字段——调用方传入最终名称
// （检查路径固定 ipcheck-node，外部配置的节点名不影响内部名称）。

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"

	"ipcheck/engine/internal/nodeconfig"
)

// 占位符是「默认不携带真实凭据」的唯一来源：kernel 定义、export 复用，
// 保证检查、导出与分发三处输出用同一套占位。
const (
	PlaceholderPassword     = "<YOUR_PASSWORD>"
	PlaceholderUUID         = "<YOUR_UUID>"
	PlaceholderObfsPassword = "<YOUR_OBFS_PASSWORD>"
	// PlaceholderWSHeaderValue 用于 WS 认证头等非 Host 头的值：
	// 头里可能带 token/cookie，占位模式下不外发；Host 头是路由元数据
	// （与 server 同域），保留它导入后才需要补的只有凭据本身。
	PlaceholderWSHeaderValue = "<YOUR_WS_HEADER>"
	// PlaceholderUsername 与 PlaceholderPassword 配套：占位导出时
	// socks5 的认证对整体替换，避免半真半假地址被误用。
	PlaceholderUsername = "<YOUR_USERNAME>"
)

// proxyEntryYAML 是 mihomo 单节点条目的完整字段集。
// 各协议只取自己认得的键；用 yaml 序列化而不是字符串拼接，
// 让转义、多行值、headers map 都交给解析器处理。
type proxyEntryYAML struct {
	Name proxyNameYAML `yaml:"name"`
	Type string        `yaml:"type"`

	Server string `yaml:"server"`
	Port   int    `yaml:"port"`

	// 协议参数（各协议按需取用，yaml omitempty 保证不输出无关键）。
	Cipher   string `yaml:"cipher,omitempty"`
	Password string `yaml:"password,omitempty"`
	Username string `yaml:"username,omitempty"`
	UUID     string `yaml:"uuid,omitempty"`
	AlterID  int    `yaml:"alterId,omitempty"`
	UDP      bool   `yaml:"udp,omitempty"`
	Flow     string `yaml:"flow,omitempty"`

	// TLS 层（hysteria2 协议本身强制 TLS，不输出 tls 键）。
	TLS               bool     `yaml:"tls,omitempty"`
	ServerName        string   `yaml:"servername,omitempty"`
	SNI               string   `yaml:"sni,omitempty"`
	ALPN              []string `yaml:"alpn,omitempty"`
	SkipCertVerify    bool     `yaml:"skip-cert-verify,omitempty"`
	Fingerprint       string   `yaml:"fingerprint,omitempty"`
	ClientFingerprint string   `yaml:"client-fingerprint,omitempty"`

	// 传输层（QUIC 是 hysteria2 的默认语义，不输出 network）。
	Network     string           `yaml:"network,omitempty"`
	WSOpts      *wsOptsYAML      `yaml:"ws-opts,omitempty"`
	RealityOpts *realityOptsYAML `yaml:"reality-opts,omitempty"`

	// Hysteria2 专有。
	Ports        string `yaml:"ports,omitempty"`
	HopInterval  int    `yaml:"hop-interval,omitempty"`
	Obfs         string `yaml:"obfs,omitempty"`
	ObfsPassword string `yaml:"obfs-password,omitempty"`
	Up           string `yaml:"up,omitempty"`
	Down         string `yaml:"down,omitempty"`
}

type wsOptsYAML struct {
	Path    string            `yaml:"path,omitempty"`
	Headers map[string]string `yaml:"headers,omitempty"`
}

type realityOptsYAML struct {
	PublicKey string `yaml:"public-key"`
	ShortID   string `yaml:"short-id,omitempty"`
	// SupportX25519MLKEM768 与 mihomo v1.19.14 reality-opts 同名透传；
	// 它不是凭据，真实值与占位模式都原样保留。
	SupportX25519MLKEM768 bool `yaml:"support-x25519mlkem768,omitempty"`
}

// proxyNameYAML 控制节点名称标量的序列化风格：保守白名单内 plain 裸写，
// 白名单之外一律 YAML 双引号——与导出旧路径 export.yamlScalar 同一口径。
//
// 为什么不用 yaml.Marshal 的默认风格：yaml.v3 对含空格或 ` #` 的值输出**单引号**
// （如 `'香港 #2'`），而注册验收脚本的名称提取只剥双引号，单引号形式会被当成
// 名称的一部分导致断言失败。双引号风格由 yaml.v3 负责转义，解析回来逐字等于
// 原名称；防御性判定逻辑（首字符白名单、布尔/null 词汇排除）与旧路径一致，不放松。
type proxyNameYAML string

func (n proxyNameYAML) MarshalYAML() (any, error) {
	value := string(n)
	if yamlPlainScalarSafe(value) {
		return value, nil
	}
	return &yaml.Node{Kind: yaml.ScalarNode, Value: value, Style: yaml.DoubleQuotedStyle}, nil
}

// yamlPlainScalarSafe 判断名称能否不加引号直接写在 YAML 里。
// 判定与 export.plainScalarSafe 保持同一白名单（首字符必须是字母或 `_` `/`，
// 其余只能字母/数字/空格/`_ - . /`，排除布尔/null 词汇）；两侧一致由
// export 包的一致性回归测试守住。
func yamlPlainScalarSafe(value string) bool {
	if value == "" {
		return false
	}
	if strings.TrimSpace(value) != value {
		return false
	}
	runes := []rune(value)
	switch first := runes[0]; {
	case unicode.IsLetter(first), first == '_', first == '/':
	default:
		return false
	}
	for _, r := range runes {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r):
		case r == ' ', r == '_', r == '-', r == '.', r == '/':
		default:
			return false
		}
	}
	switch strings.ToLower(value) {
	case "true", "false", "yes", "no", "on", "off", "y", "n",
		"null", "nan", "inf":
		return false
	}
	return true
}

// ProxyEntry 把规范运行配置渲染成 proxies 段的一个条目。
// 返回的行自带两空格起始的 "- name:" 前导与四空格缩进，与配置文件其余部分对齐。
func ProxyEntry(cfg *nodeconfig.RuntimeConfig, name string, placeholder bool) ([]string, error) {
	if cfg == nil {
		return nil, errors.New("kernel: 缺少规范运行配置，无法生成节点条目")
	}
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("kernel: 节点条目缺少名称")
	}
	entry, err := proxyFieldsFrom(cfg, placeholder)
	if err != nil {
		return nil, err
	}
	entry.Name = proxyNameYAML(name)
	payload, err := yaml.Marshal(entry)
	if err != nil {
		return nil, fmt.Errorf("kernel: 序列化节点条目失败: %w", err)
	}
	return indentProxyEntry(string(payload)), nil
}

// parseDurationSeconds 把时长字符串解析成整数秒，mihomo Hysteria2 的 hop-interval 专用。
// 输入是 nodeconfig.Normalize 规范化后的字符串（"30s"/"1m" 等）；非整秒返回错误。
func parseDurationSeconds(value string) (int, error) {
	if value == "" {
		return 0, nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("无法解析时长: %w", err)
	}
	if duration < 0 {
		return 0, errors.New("时长不能为负数")
	}
	seconds := duration.Seconds()
	intSeconds := int(seconds)
	if float64(intSeconds) != seconds {
		return 0, fmt.Errorf("hop-interval 必须是整数秒，当前值 %s 对应 %.3f 秒", value, seconds)
	}
	return intSeconds, nil
}

func indentProxyEntry(text string) []string {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	out := make([]string, 0, len(lines))
	for index, line := range lines {
		if index == 0 {
			out = append(out, "  - "+line)
			continue
		}
		out = append(out, "    "+line)
	}
	return out
}

// proxyFieldsFrom 把规范配置映射成 mihomo 字段。
// 任何「会丢参数」的组合都显式报错，绝不静默降级。
func proxyFieldsFrom(cfg *nodeconfig.RuntimeConfig, placeholder bool) (proxyEntryYAML, error) {
	var entry proxyEntryYAML
	entry.Type = string(cfg.Protocol)
	entry.Server = cfg.Server.Host
	entry.Port = cfg.Server.Port
	if entry.Server == "" || entry.Port < 1 || entry.Port > 65535 {
		return entry, errors.New("kernel: 规范配置缺少完整接入点")
	}

	transportError := func() error {
		switch cfg.Transport.Type {
		case nodeconfig.TransportTCP, nodeconfig.TransportWebSocket, "":
			// tcp 是默认语义；ws 由 applyTLS 完整输出，两者都支持。
			return nil
		default:
			return fmt.Errorf("%w: 传输类型 %s", ErrUnsupportedTransport, cfg.Transport.Type)
		}
	}

	switch cfg.Protocol {
	case nodeconfig.ProtocolShadowsocks:
		if cfg.Shadowsocks == nil {
			return entry, errors.New("kernel: ss 节点缺少参数块")
		}
		if cfg.TLS.Enabled {
			// ss 的 TLS 走插件（如 v2ray-plugin），第一轮解析不支持该组合；
			// 在这里报错而不是丢掉 TLS 字段照常输出。
			return entry, errors.New("kernel: ss 的 TLS 需要 plugin 支持，暂不生成配置")
		}
		if err := transportError(); err != nil {
			return entry, err
		}
		entry.Cipher = cfg.Shadowsocks.Method
		entry.Password = cfg.Shadowsocks.Password
		entry.UDP = cfg.Shadowsocks.UDP
		if placeholder {
			entry.Password = PlaceholderPassword
		}

	case nodeconfig.ProtocolVMess:
		if cfg.VMess == nil {
			return entry, errors.New("kernel: vmess 节点缺少参数块")
		}
		if err := transportError(); err != nil {
			return entry, err
		}
		entry.UUID = cfg.VMess.UUID
		entry.AlterID = cfg.VMess.AlterID
		entry.Cipher = cfg.VMess.Cipher
		if entry.Cipher == "" {
			entry.Cipher = "auto"
		}
		entry.UDP = cfg.VMess.UDP
		if placeholder {
			entry.UUID = PlaceholderUUID
		}
		applyTLS(&entry, cfg, placeholder)

	case nodeconfig.ProtocolTrojan:
		if cfg.Trojan == nil {
			return entry, errors.New("kernel: trojan 节点缺少参数块")
		}
		if err := transportError(); err != nil {
			return entry, err
		}
		entry.Password = cfg.Trojan.Password
		entry.UDP = cfg.Trojan.UDP
		if placeholder {
			entry.Password = PlaceholderPassword
		}
		applyTLS(&entry, cfg, placeholder)

	case nodeconfig.ProtocolVLESS:
		if cfg.VLESS == nil {
			return entry, errors.New("kernel: vless 节点缺少参数块")
		}
		if err := transportError(); err != nil {
			return entry, err
		}
		entry.UUID = cfg.VLESS.UUID
		entry.Flow = cfg.VLESS.Flow
		entry.UDP = cfg.VLESS.UDP
		if placeholder {
			entry.UUID = PlaceholderUUID
		}
		applyTLS(&entry, cfg, placeholder)
		if cfg.Reality != nil {
			entry.RealityOpts = &realityOptsYAML{
				PublicKey:             cfg.Reality.PublicKey,
				ShortID:               cfg.Reality.ShortID,
				SupportX25519MLKEM768: cfg.Reality.SupportX25519MLKEM768,
			}
		}

	case nodeconfig.ProtocolSocks5:
		if cfg.Socks5 == nil {
			return entry, errors.New("kernel: socks5 节点缺少参数块")
		}
		// mihomo socks5 是纯 TCP 出站；规范层已保证 transport=tcp，
		// 这里再挡一次手工构造的 ws/quic 配置，绝不静默丢传输参数。
		if cfg.Transport.Type != "" && cfg.Transport.Type != nodeconfig.TransportTCP {
			return entry, fmt.Errorf("%w: socks5 不支持传输类型 %s", ErrUnsupportedTransport, cfg.Transport.Type)
		}
		entry.Username = cfg.Socks5.Username
		entry.Password = cfg.Socks5.Password
		entry.UDP = cfg.Socks5.UDP
		if placeholder {
			if entry.Username != "" {
				entry.Username = PlaceholderUsername
			}
			if entry.Password != "" {
				entry.Password = PlaceholderPassword
			}
		}
		// 本应用支持 SOCKS5 的 tls/skip-cert-verify/fingerprint，
		// SNI 固定为 server；规范层已拒绝 alpn/client-fingerprint/自定义 SNI。
		entry.TLS = cfg.TLS.Enabled
		entry.SkipCertVerify = cfg.TLS.SkipCertVerify
		entry.Fingerprint = cfg.TLS.CertificateFingerprint

	case nodeconfig.ProtocolHysteria2:
		if cfg.Hysteria2 == nil {
			return entry, errors.New("kernel: hysteria2 节点缺少参数块")
		}
		// hysteria2 固定 QUIC + TLS：不输出 network/tls 键，其余参数全部保留。
		// udp 不输出：mihomo 文档明确 "UDP is ignored, always enabled"。
		entry.Password = cfg.Hysteria2.Password
		if placeholder {
			entry.Password = PlaceholderPassword
		}
		// mihomo Hysteria2 只认 sni 字段，不认 servername。
		entry.SNI = cfg.TLS.ServerName
		entry.ALPN = cfg.TLS.ALPN
		entry.SkipCertVerify = cfg.TLS.SkipCertVerify
		entry.Fingerprint = cfg.TLS.CertificateFingerprint
		if ports := nodeconfig.FormatPortSet(cfg.Hysteria2.Ports); ports != "" {
			entry.Ports = ports
		}
		// mihomo Hysteria2 的 hop-interval 只认整数秒，不认字符串 "30s"。
		if cfg.Hysteria2.HopInterval != "" {
			hopSeconds, err := parseDurationSeconds(cfg.Hysteria2.HopInterval)
			if err != nil {
				return entry, fmt.Errorf("kernel: hysteria2 hop-interval 解析失败: %w", err)
			}
			entry.HopInterval = hopSeconds
		}
		entry.Obfs = cfg.Hysteria2.Obfs
		entry.ObfsPassword = cfg.Hysteria2.ObfsPassword
		if placeholder && entry.ObfsPassword != "" {
			entry.ObfsPassword = PlaceholderObfsPassword
		}
		entry.Up = cfg.Hysteria2.Up
		entry.Down = cfg.Hysteria2.Down

	default:
		return entry, fmt.Errorf("%w: %s", ErrUnsupportedProtocol, cfg.Protocol)
	}

	return entry, nil
}

// applyTLS 输出 vmess/vless/trojan 的 TLS 与传输层字段。
// placeholder 决定 WS 非 Host 头的值是否占位。
func applyTLS(entry *proxyEntryYAML, cfg *nodeconfig.RuntimeConfig, placeholder bool) {
	if cfg.TLS.Enabled {
		entry.TLS = true
	}
	entry.ServerName = cfg.TLS.ServerName
	entry.ALPN = cfg.TLS.ALPN
	entry.SkipCertVerify = cfg.TLS.SkipCertVerify
	if cfg.TLS.CertificateFingerprint != "" {
		entry.Fingerprint = cfg.TLS.CertificateFingerprint
	}
	entry.ClientFingerprint = cfg.TLS.ClientFingerprint
	if cfg.Transport.Type == nodeconfig.TransportWebSocket {
		entry.Network = "ws"
		ws := &wsOptsYAML{}
		if cfg.Transport.WebSocket != nil {
			ws.Path = cfg.Transport.WebSocket.Path
			if len(cfg.Transport.WebSocket.Headers) > 0 {
				headers := make(map[string]string, len(cfg.Transport.WebSocket.Headers))
				for key, value := range cfg.Transport.WebSocket.Headers {
					// Host 头是路由元数据不是凭据，占位模式也保留；
					// 其余头（认证/令牌类）一律占位，不外发原文。
					if placeholder && !strings.EqualFold(key, "Host") {
						headers[key] = PlaceholderWSHeaderValue
						continue
					}
					headers[key] = value
				}
				ws.Headers = headers
			}
		}
		entry.WSOpts = ws
	}
}

// CheckConfigSyntax 对一份配置做**离线**语法与结构检查：真实 YAML 解析 +
// 单节点必需字段（name/type/server/port）+ 端口范围。
//
// 它只回答「mihomo 能否解析这份文本」这个前置条件，**绝不回答「节点可用」**——
// 真实连通只有真实内核加真实探测才能给出；本函数不启动进程、不发起任何连接。
func CheckConfigSyntax(config string) error {
	if strings.TrimSpace(config) == "" {
		return errors.New("kernel: 配置内容为空")
	}
	var doc struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal([]byte(config), &doc); err != nil {
		return fmt.Errorf("kernel: 配置不是合法 YAML: %w", err)
	}
	if len(doc.Proxies) == 0 {
		return errors.New("kernel: 配置没有 proxies 段或没有任何节点")
	}
	for index, proxy := range doc.Proxies {
		number := index + 1
		for _, key := range []string{"name", "type", "server", "port"} {
			if _, ok := proxy[key]; !ok {
				return fmt.Errorf("kernel: 第 %d 个节点缺少 %s 字段", number, key)
			}
		}
		port, ok := proxy["port"].(int)
		if !ok {
			return fmt.Errorf("kernel: 第 %d 个节点的 port 不是整数", number)
		}
		if port < 1 || port > 65535 {
			return fmt.Errorf("kernel: 第 %d 个节点的 port 超出 1-65535", number)
		}

		// Hysteria2 协议结构检查：mihomo v1.19.14 的 Hysteria2Option 只认
		// sni（不认 servername）和整数 hop-interval（不认字符串）。
		if proxyType, ok := proxy["type"].(string); ok && proxyType == "hysteria2" {
			if _, hasServerName := proxy["servername"]; hasServerName {
				return fmt.Errorf("kernel: 第 %d 个节点是 hysteria2，不应包含 servername 字段（mihomo 会忽略它，应使用 sni）", number)
			}
			if sni, hasSNI := proxy["sni"]; hasSNI {
				if _, ok := sni.(string); !ok {
					return fmt.Errorf("kernel: 第 %d 个节点的 sni 应为字符串", number)
				}
			}
			if hopInterval, hasHopInterval := proxy["hop-interval"]; hasHopInterval {
				if _, ok := hopInterval.(int); !ok {
					return fmt.Errorf("kernel: 第 %d 个节点是 hysteria2，hop-interval 必须是整数（mihomo 无法解析字符串 \"30s\"）", number)
				}
			}
		}
	}
	return nil
}
