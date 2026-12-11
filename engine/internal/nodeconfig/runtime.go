// Package nodeconfig 定义有版本、强类型的节点运行配置与规范化规则。
//
// 它只描述「连接一个节点所需的事实」：接入点、TLS、传输层与各协议参数。
// 本包不下载、不落库、不启动内核，也不做任何网络请求；解析器把订阅条目
// 映射成 RuntimeConfig，后续阶段再决定如何持久化与生成内核配置。
//
// 所有诊断只指出字段名，不回显字段值——值里可能含密码、UUID 或公钥。
package nodeconfig

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// SchemaVersion 是当前运行配置的结构版本。任何会改变字段语义的调整都必须提升它。
const SchemaVersion = 1

// Protocol 是锁定内核可执行的协议标识。
type Protocol string

const (
	ProtocolShadowsocks Protocol = "ss"
	ProtocolVMess       Protocol = "vmess"
	ProtocolTrojan      Protocol = "trojan"
	ProtocolVLESS       Protocol = "vless"
	ProtocolHysteria2   Protocol = "hysteria2"
	ProtocolSocks5      Protocol = "socks5"
)

// TransportType 是接入传输层类型；Hysteria2 固定为 QUIC。
type TransportType string

const (
	TransportTCP       TransportType = "tcp"
	TransportWebSocket TransportType = "ws"
	TransportQUIC      TransportType = "quic"
)

// 诊断代码；与订阅解析层的 Issue.Kind 一一对应。
const (
	CodeMissing     = "missing"
	CodeInvalid     = "invalid"
	CodeUnsupported = "unsupported"
	CodeConflict    = "conflict"
)

// Diagnostic 是一条字段级问题。Field 使用点号路径（如 reality.publicKey），
// Message 只描述规则，不含原始值。
type Diagnostic struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Endpoint 是节点接入点。
type Endpoint struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

// TLSOptions 描述 TLS 层。CertificateFingerprint 是固定的对端证书摘要，
// ClientFingerprint 是 uTLS ClientHello 指纹；两者语义不同，不能互相替代。
type TLSOptions struct {
	Enabled                bool     `json:"enabled"`
	ServerName             string   `json:"serverName,omitempty"`
	ALPN                   []string `json:"alpn,omitempty"`
	SkipCertVerify         bool     `json:"skipCertVerify,omitempty"`
	CertificateFingerprint string   `json:"certificateFingerprint,omitempty"`
	ClientFingerprint      string   `json:"clientFingerprint,omitempty"`
}

// WebSocketOptions 描述 WS 传输。Headers 保留源配置的 Host 等头，
// 不把 WS Host 强行改写成接入域名。
type WebSocketOptions struct {
	Path    string            `json:"path,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// TransportOptions 是传输层组合。
type TransportOptions struct {
	Type      TransportType     `json:"type"`
	WebSocket *WebSocketOptions `json:"webSocket,omitempty"`
}

// RealityOptions 是 REALITY 参数；REALITY 属于 TLS 层，Enabled 的 TLS 必须为真。
type RealityOptions struct {
	PublicKey string `json:"publicKey"`
	ShortID   string `json:"shortId,omitempty"`
	// SupportX25519MLKEM768 对应 mihomo reality-opts.support-x25519mlkem768，
	// 锁定内核 v1.19.14 会把它透传给 REALITY/TLS 配置；默认 false 与旧数据一致。
	SupportX25519MLKEM768 bool `json:"supportX25519MLKEM768,omitempty"`
}

// VLESSOptions 是 VLESS 协议参数。
type VLESSOptions struct {
	UUID string `json:"uuid"`
	UDP  bool   `json:"udp,omitempty"`
	Flow string `json:"flow,omitempty"`
}

// VMessOptions 是 VMess 协议参数。
type VMessOptions struct {
	UUID    string `json:"uuid"`
	AlterID int    `json:"alterId,omitempty"`
	Cipher  string `json:"cipher,omitempty"`
	UDP     bool   `json:"udp,omitempty"`
}

// TrojanOptions 是 Trojan 协议参数。
type TrojanOptions struct {
	Password string `json:"password"`
	UDP      bool   `json:"udp,omitempty"`
}

// ShadowsocksOptions 是 SS 协议参数。
type ShadowsocksOptions struct {
	Method   string `json:"method"`
	Password string `json:"password"`
	UDP      bool   `json:"udp,omitempty"`
}

// Hysteria2Options 是 Hysteria2 协议参数。
//
// Ports 是锁定内核认可的端口跳跃集合；入口处的 mport 只是它的别名。
// Up/Down 是带宽提示，不改变连接目标，保留以避免生成配置时丢失。
type Hysteria2Options struct {
	Password     string      `json:"password"`
	Ports        []PortRange `json:"ports,omitempty"`
	HopInterval  string      `json:"hopInterval,omitempty"`
	Obfs         string      `json:"obfs,omitempty"`
	ObfsPassword string      `json:"obfsPassword,omitempty"`
	Up           string      `json:"up,omitempty"`
	Down         string      `json:"down,omitempty"`
}

// Socks5Options 是 SOCKS5 认证和 UDP 参数。TLS 由 TLSOptions 保存，SNI 使用 server。
type Socks5Options struct {
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	UDP      bool   `json:"udp,omitempty"`
}

// RuntimeConfig 是版本化的规范节点配置：公共接入点 + TLS + 传输 + 协议参数。
// 它不参与公开 JSON 序列化；前端只看到摘要字段。
type RuntimeConfig struct {
	Version     int                 `json:"version"`
	Protocol    Protocol            `json:"protocol"`
	Name        string              `json:"name,omitempty"`
	Server      Endpoint            `json:"server"`
	TLS         TLSOptions          `json:"tls"`
	Transport   TransportOptions    `json:"transport"`
	Reality     *RealityOptions     `json:"reality,omitempty"`
	VLESS       *VLESSOptions       `json:"vless,omitempty"`
	VMess       *VMessOptions       `json:"vmess,omitempty"`
	Trojan      *TrojanOptions      `json:"trojan,omitempty"`
	Shadowsocks *ShadowsocksOptions `json:"shadowsocks,omitempty"`
	Hysteria2   *Hysteria2Options   `json:"hysteria2,omitempty"`
	Socks5      *Socks5Options      `json:"socks5,omitempty"`
}

// Normalize 把配置整理成唯一表示，并返回字段级诊断。
//
// 它只做确定性的规范化：补版本、统一大小写、去重 ALPN、补默认 SNI/path、
// 合并端口区间。任何「无法在不改变语义的前提下修正」的输入都只报告诊断，
// 由调用方决定丢弃该条目，绝不静默降级。
func (c *RuntimeConfig) Normalize() []Diagnostic {
	diags := make([]Diagnostic, 0)

	if c.Version == 0 {
		c.Version = SchemaVersion
	}
	if c.Version != SchemaVersion {
		diags = append(diags, Diagnostic{
			Field:   "version",
			Code:    CodeUnsupported,
			Message: "运行配置版本不受支持",
		})
	}

	c.Protocol = Protocol(strings.ToLower(strings.TrimSpace(string(c.Protocol))))
	switch c.Protocol {
	case ProtocolShadowsocks, ProtocolVMess, ProtocolTrojan, ProtocolVLESS, ProtocolHysteria2, ProtocolSocks5:
	default:
		diags = append(diags, Diagnostic{
			Field:   "protocol",
			Code:    CodeUnsupported,
			Message: "协议不在锁定内核的支持范围内",
		})
	}

	c.Server.Host = strings.ToLower(strings.TrimSpace(c.Server.Host))
	if c.Server.Host == "" {
		diags = append(diags, Diagnostic{Field: "server.host", Code: CodeMissing, Message: "缺少接入域名或地址"})
	}
	if c.Server.Port < 1 || c.Server.Port > 65535 {
		diags = append(diags, Diagnostic{Field: "server.port", Code: CodeInvalid, Message: "接入端口必须位于 1-65535"})
	}

	diags = append(diags, c.normalizeTransport()...)
	diags = append(diags, c.normalizeTLS()...)

	switch c.Protocol {
	case ProtocolVLESS:
		diags = append(diags, c.normalizeVLESS()...)
	case ProtocolSocks5:
		diags = append(diags, c.normalizeSocks5()...)
	case ProtocolHysteria2:
		diags = append(diags, c.normalizeHysteria2()...)
	case ProtocolTrojan:
		diags = append(diags, c.normalizeTrojan()...)
	case ProtocolVMess:
		diags = append(diags, c.normalizeVMess()...)
	case ProtocolShadowsocks:
		diags = append(diags, c.normalizeShadowsocks()...)
	}

	return diags
}

func (c *RuntimeConfig) normalizeTransport() []Diagnostic {
	diags := make([]Diagnostic, 0)
	transport := TransportType(strings.ToLower(strings.TrimSpace(string(c.Transport.Type))))
	if transport == "" {
		if c.Protocol == ProtocolHysteria2 {
			transport = TransportQUIC
		} else {
			transport = TransportTCP
		}
	}
	c.Transport.Type = transport

	switch transport {
	case TransportTCP:
	case TransportWebSocket:
		if c.Transport.WebSocket == nil {
			c.Transport.WebSocket = &WebSocketOptions{}
		}
		ws := c.Transport.WebSocket
		ws.Path = strings.TrimSpace(ws.Path)
		if ws.Path == "" {
			ws.Path = "/"
		}
		if len(ws.Headers) > 0 {
			headers := make(map[string]string, len(ws.Headers))
			for key, value := range ws.Headers {
				trimmedKey := strings.TrimSpace(key)
				if trimmedKey == "" {
					continue
				}
				headers[trimmedKey] = strings.TrimSpace(value)
			}
			ws.Headers = headers
		}
	case TransportQUIC:
		if c.Protocol != ProtocolHysteria2 {
			diags = append(diags, Diagnostic{
				Field:   "transport.type",
				Code:    CodeUnsupported,
				Message: "QUIC 传输只用于 Hysteria2",
			})
		}
	default:
		diags = append(diags, Diagnostic{
			Field:   "transport.type",
			Code:    CodeUnsupported,
			Message: "传输类型不在第一轮支持范围内",
		})
	}

	if transport != TransportWebSocket && c.Transport.WebSocket != nil {
		ws := c.Transport.WebSocket
		if strings.TrimSpace(ws.Path) != "" || len(ws.Headers) > 0 {
			diags = append(diags, Diagnostic{
				Field:   "transport.webSocket",
				Code:    CodeConflict,
				Message: "非 WebSocket 传输不应带 WS 参数",
			})
		}
		c.Transport.WebSocket = nil
	}

	return diags
}

func (c *RuntimeConfig) normalizeTLS() []Diagnostic {
	diags := make([]Diagnostic, 0)
	c.TLS.ServerName = strings.TrimSpace(c.TLS.ServerName)
	c.TLS.CertificateFingerprint = strings.TrimSpace(c.TLS.CertificateFingerprint)
	c.TLS.ClientFingerprint = strings.TrimSpace(c.TLS.ClientFingerprint)
	c.TLS.ALPN = dedupeStrings(c.TLS.ALPN)

	if c.TLS.Enabled {
		if c.TLS.ServerName == "" {
			c.TLS.ServerName = c.Server.Host
		}
		return diags
	}

	if c.TLS.CertificateFingerprint != "" {
		diags = append(diags, Diagnostic{
			Field:   "tls.certificateFingerprint",
			Code:    CodeConflict,
			Message: "未启用 TLS 却固定了证书摘要",
		})
	}
	if c.TLS.ClientFingerprint != "" {
		diags = append(diags, Diagnostic{
			Field:   "tls.clientFingerprint",
			Code:    CodeConflict,
			Message: "未启用 TLS 却指定了 client-fingerprint",
		})
	}
	// 无 TLS 时 SNI/ALPN 不参与连接语义，规范化为空，避免进入配置身份。
	c.TLS.ServerName = ""
	c.TLS.ALPN = nil
	return diags
}

func (c *RuntimeConfig) normalizeVLESS() []Diagnostic {
	diags := make([]Diagnostic, 0)
	if c.VLESS == nil {
		return append(diags, Diagnostic{Field: "vless", Code: CodeMissing, Message: "缺少 VLESS 参数块"})
	}

	c.VLESS.UUID = strings.TrimSpace(c.VLESS.UUID)
	if c.VLESS.UUID == "" {
		diags = append(diags, Diagnostic{Field: "vless.uuid", Code: CodeMissing, Message: "缺少 VLESS 用户 ID"})
	} else if !validUUID(c.VLESS.UUID) {
		diags = append(diags, Diagnostic{Field: "vless.uuid", Code: CodeInvalid, Message: "用户 ID 应为 8-4-4-4-12 或 32 位十六进制"})
	}

	c.VLESS.Flow = strings.ToLower(strings.TrimSpace(c.VLESS.Flow))
	switch c.VLESS.Flow {
	case "":
	case "xtls-rprx-vision":
		if c.Transport.Type != TransportTCP || !c.TLS.Enabled {
			diags = append(diags, Diagnostic{
				Field:   "vless.flow",
				Code:    CodeConflict,
				Message: "Vision flow 需要 TCP 传输并启用 TLS",
			})
		}
	default:
		diags = append(diags, Diagnostic{
			Field:   "vless.flow",
			Code:    CodeUnsupported,
			Message: "flow 不在第一轮支持范围内",
		})
	}

	if c.Reality != nil {
		c.Reality.PublicKey = strings.TrimSpace(c.Reality.PublicKey)
		c.Reality.ShortID = strings.TrimSpace(c.Reality.ShortID)
		if c.Reality.PublicKey == "" {
			diags = append(diags, Diagnostic{Field: "reality.publicKey", Code: CodeMissing, Message: "REALITY 缺少公钥"})
		}
		if !c.TLS.Enabled {
			diags = append(diags, Diagnostic{Field: "tls.enabled", Code: CodeConflict, Message: "REALITY 必须启用 TLS"})
		}
	}

	return diags
}

func (c *RuntimeConfig) normalizeSocks5() []Diagnostic {
	diags := make([]Diagnostic, 0)
	if c.Socks5 == nil {
		return append(diags, Diagnostic{Field: "socks5", Code: CodeMissing, Message: "缺少 SOCKS5 参数块"})
	}

	// SOCKS5 凭据是认证字节串，首尾空格也是凭据的一部分。mihomo 只在
	// username 非空时发送认证，因此孤立的 password 不能作为有效配置。
	if c.Socks5.Username == "" && c.Socks5.Password != "" {
		diags = append(diags, Diagnostic{
			Field:   "socks5.username",
			Code:    CodeMissing,
			Message: "SOCKS5 密码认证需要用户名",
		})
	}
	if len(c.Socks5.Username) > 255 || !utf8.ValidString(c.Socks5.Username) {
		diags = append(diags, Diagnostic{Field: "socks5.username", Code: CodeInvalid, Message: "用户名须为不超过 255 字节的 UTF-8 文本"})
	}
	if len(c.Socks5.Password) > 255 || !utf8.ValidString(c.Socks5.Password) {
		diags = append(diags, Diagnostic{Field: "socks5.password", Code: CodeInvalid, Message: "密码须为不超过 255 字节的 UTF-8 文本"})
	}

	if c.Transport.Type != TransportTCP {
		diags = append(diags, Diagnostic{
			Field:   "transport.type",
			Code:    CodeConflict,
			Message: "SOCKS5 只支持 TCP 传输",
		})
	}

	if c.TLS.Enabled {
		// mihomo socks5 的 TLS 只认 tls/skip-cert-verify/fingerprint，SNI 固定为
		// server；alpn、client-fingerprint 与自定义 SNI 没有对应字段，不能静默丢弃。
		if len(c.TLS.ALPN) > 0 {
			diags = append(diags, Diagnostic{Field: "tls.alpn", Code: CodeConflict, Message: "SOCKS5 TLS 不支持 ALPN"})
		}
		if c.TLS.ClientFingerprint != "" {
			diags = append(diags, Diagnostic{Field: "tls.clientFingerprint", Code: CodeConflict, Message: "SOCKS5 TLS 不支持 client-fingerprint"})
		}
		if c.TLS.ServerName != "" && !strings.EqualFold(c.TLS.ServerName, c.Server.Host) {
			diags = append(diags, Diagnostic{Field: "tls.serverName", Code: CodeConflict, Message: "SOCKS5 TLS 的 SNI 固定为 server，不支持自定义 SNI"})
		}
		// 规范化掉不可配置字段：Enabled 时 normalizeTLS 会把空 SNI 补成 host，
		// 保留它会让身份携带一个 mihomo 实际不会使用的值。
		c.TLS.ServerName = ""
		c.TLS.ALPN = nil
		c.TLS.ClientFingerprint = ""
	}
	return diags
}

func (c *RuntimeConfig) normalizeHysteria2() []Diagnostic {
	diags := make([]Diagnostic, 0)
	if c.Hysteria2 == nil {
		return append(diags, Diagnostic{Field: "hysteria2", Code: CodeMissing, Message: "缺少 Hysteria2 参数块"})
	}

	c.Hysteria2.Password = strings.TrimSpace(c.Hysteria2.Password)
	if c.Hysteria2.Password == "" {
		diags = append(diags, Diagnostic{Field: "hysteria2.password", Code: CodeMissing, Message: "缺少 Hysteria2 认证信息"})
	}
	if !c.TLS.Enabled {
		diags = append(diags, Diagnostic{Field: "tls.enabled", Code: CodeConflict, Message: "Hysteria2 必须启用 TLS"})
	}
	if c.Transport.Type != TransportQUIC {
		diags = append(diags, Diagnostic{Field: "transport.type", Code: CodeConflict, Message: "Hysteria2 只能使用 QUIC 传输"})
	}

	if len(c.Hysteria2.Ports) > 0 {
		normalized, err := NormalizePortRanges(c.Hysteria2.Ports)
		if err != nil {
			diags = append(diags, Diagnostic{Field: "hysteria2.ports", Code: CodeInvalid, Message: "端口集合包含非法区间"})
			c.Hysteria2.Ports = nil
		} else {
			c.Hysteria2.Ports = normalized
		}
	}

	if c.Hysteria2.HopInterval != "" {
		normalized, ok := normalizeDuration(c.Hysteria2.HopInterval)
		if !ok {
			diags = append(diags, Diagnostic{Field: "hysteria2.hopInterval", Code: CodeInvalid, Message: "hop-interval 应为秒数或时长字符串"})
		} else {
			c.Hysteria2.HopInterval = normalized
		}
	}

	c.Hysteria2.Obfs = strings.ToLower(strings.TrimSpace(c.Hysteria2.Obfs))
	c.Hysteria2.ObfsPassword = strings.TrimSpace(c.Hysteria2.ObfsPassword)
	switch c.Hysteria2.Obfs {
	case "":
		// 没有混淆时密码不参与连接语义，清掉以免进入配置身份。
		c.Hysteria2.ObfsPassword = ""
	case "salamander":
		if c.Hysteria2.ObfsPassword == "" {
			diags = append(diags, Diagnostic{Field: "hysteria2.obfsPassword", Code: CodeMissing, Message: "obfs 混淆缺少密码"})
		}
	default:
		diags = append(diags, Diagnostic{Field: "hysteria2.obfs", Code: CodeUnsupported, Message: "混淆方式不在第一轮支持范围内"})
	}

	c.Hysteria2.Up = strings.TrimSpace(c.Hysteria2.Up)
	c.Hysteria2.Down = strings.TrimSpace(c.Hysteria2.Down)
	return diags
}

func (c *RuntimeConfig) normalizeTrojan() []Diagnostic {
	diags := make([]Diagnostic, 0)
	if c.Trojan == nil {
		return append(diags, Diagnostic{Field: "trojan", Code: CodeMissing, Message: "缺少 Trojan 参数块"})
	}
	c.Trojan.Password = strings.TrimSpace(c.Trojan.Password)
	if c.Trojan.Password == "" {
		diags = append(diags, Diagnostic{Field: "trojan.password", Code: CodeMissing, Message: "缺少 Trojan 密码"})
	}
	if !c.TLS.Enabled {
		diags = append(diags, Diagnostic{Field: "tls.enabled", Code: CodeConflict, Message: "Trojan 必须启用 TLS"})
	}
	return diags
}

func (c *RuntimeConfig) normalizeVMess() []Diagnostic {
	diags := make([]Diagnostic, 0)
	if c.VMess == nil {
		return append(diags, Diagnostic{Field: "vmess", Code: CodeMissing, Message: "缺少 VMess 参数块"})
	}
	c.VMess.UUID = strings.TrimSpace(c.VMess.UUID)
	if c.VMess.UUID == "" {
		diags = append(diags, Diagnostic{Field: "vmess.uuid", Code: CodeMissing, Message: "缺少 VMess 用户 ID"})
	} else if !validUUID(c.VMess.UUID) {
		diags = append(diags, Diagnostic{Field: "vmess.uuid", Code: CodeInvalid, Message: "用户 ID 应为 8-4-4-4-12 或 32 位十六进制"})
	}
	if c.VMess.AlterID < 0 {
		diags = append(diags, Diagnostic{Field: "vmess.alterId", Code: CodeInvalid, Message: "alterId 不能为负数"})
	}
	c.VMess.Cipher = strings.TrimSpace(c.VMess.Cipher)
	return diags
}

func (c *RuntimeConfig) normalizeShadowsocks() []Diagnostic {
	diags := make([]Diagnostic, 0)
	if c.Shadowsocks == nil {
		return append(diags, Diagnostic{Field: "shadowsocks", Code: CodeMissing, Message: "缺少 SS 参数块"})
	}
	c.Shadowsocks.Method = strings.TrimSpace(c.Shadowsocks.Method)
	c.Shadowsocks.Password = strings.TrimSpace(c.Shadowsocks.Password)
	if c.Shadowsocks.Method == "" {
		diags = append(diags, Diagnostic{Field: "shadowsocks.method", Code: CodeMissing, Message: "缺少 SS 加密方式"})
	}
	if c.Shadowsocks.Password == "" {
		diags = append(diags, Diagnostic{Field: "shadowsocks.password", Code: CodeMissing, Message: "缺少 SS 密码"})
	}
	return diags
}

// Clone 返回深拷贝，供规范化与身份计算使用，避免修改调用方持有的配置。
func (c RuntimeConfig) Clone() RuntimeConfig {
	clone := c
	clone.TLS.ALPN = append([]string(nil), c.TLS.ALPN...)
	if c.Transport.WebSocket != nil {
		ws := *c.Transport.WebSocket
		if c.Transport.WebSocket.Headers != nil {
			ws.Headers = make(map[string]string, len(c.Transport.WebSocket.Headers))
			for key, value := range c.Transport.WebSocket.Headers {
				ws.Headers[key] = value
			}
		}
		clone.Transport.WebSocket = &ws
	}
	if c.Reality != nil {
		reality := *c.Reality
		clone.Reality = &reality
	}
	if c.VLESS != nil {
		vless := *c.VLESS
		clone.VLESS = &vless
	}
	if c.VMess != nil {
		vmess := *c.VMess
		clone.VMess = &vmess
	}
	if c.Trojan != nil {
		trojan := *c.Trojan
		clone.Trojan = &trojan
	}
	if c.Shadowsocks != nil {
		ss := *c.Shadowsocks
		clone.Shadowsocks = &ss
	}
	if c.Socks5 != nil {
		socks5 := *c.Socks5
		clone.Socks5 = &socks5
	}
	if c.Hysteria2 != nil {
		hy2 := *c.Hysteria2
		hy2.Ports = append([]PortRange(nil), c.Hysteria2.Ports...)
		clone.Hysteria2 = &hy2
	}
	return clone
}

// Identity 返回带版本的规范配置哈希，用于判重。
//
// 只包含连接相关参数：显示名称不参与；WS path、REALITY short-id、SNI 等
// 会改变连接语义的字段必须参与，避免不同节点被误去重。
func (c RuntimeConfig) Identity() (string, error) {
	normalized := c.Clone()
	normalized.Name = ""
	diags := normalized.Normalize()
	if len(diags) > 0 {
		fields := make([]string, 0, len(diags))
		for _, diag := range diags {
			fields = append(fields, diag.Field)
		}
		return "", fmt.Errorf("运行配置未通过校验：%s", strings.Join(fields, "、"))
	}
	payload, err := json.Marshal(normalized)
	if err != nil {
		return "", fmt.Errorf("运行配置无法序列化")
	}
	sum := sha256.Sum256(payload)
	return fmt.Sprintf("v%d-%x", normalized.Version, sum[:]), nil
}

func dedupeStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeDuration(value string) (string, bool) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", true
	}
	if seconds, err := parsePositiveInt(trimmed); err == nil {
		return strconv.Itoa(seconds) + "s", true
	}
	duration, err := time.ParseDuration(trimmed)
	if err != nil || duration < 0 {
		return "", false
	}
	return trimmed, true
}
