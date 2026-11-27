package subscription

import (
	"errors"
	"strings"
)

// 阶段 A：每订阅保存的请求配置（设计文档 §5.1 / §6）。
// 导入、手动刷新、定时刷新三路径共用同一份已保存配置；
// 配置落库由调用方负责（api 层走现有 KV settings，不改 store 表结构）。

// NetworkMode 是下载时如何到达订阅源的模式。
//   - system：先经系统代理解析通道取候选，再执行受控请求；
//     无桥接能力时调用方必须显式返回 SUB_NETWORK_CAPABILITY_UNAVAILABLE，不静默降级。
//   - direct：跳过应用层代理发现，走受控直连（已校验公网 IP 绑定）。
//     注意「直连」仅表示不显式使用 HTTP/SOCKS 代理；已有 TUN 仍可能接管操作系统流量。
type NetworkMode string

const (
	NetworkSystem NetworkMode = "system"
	NetworkDirect NetworkMode = "direct"
)

// ProfileKind 是请求 UA 口径（设计 §6）：
//   - clash：IPCheck/<version> clash.meta（表达 Clash 兼容能力）；
//   - generic：保留原有通用请求配置；
//   - custom：自定义 UA（≤512 字符，拒绝 CR/LF），不开放任意请求头编辑。
type ProfileKind string

const (
	ProfileClash   ProfileKind = "clash"
	ProfileGeneric ProfileKind = "generic"
	ProfileCustom  ProfileKind = "custom"
)

// maxCustomUALength 是自定义 UA 的长度上限（设计 §6）。
const maxCustomUALength = 512

// RequestProfile 是每订阅持久化的请求配置。
type RequestProfile struct {
	NetworkMode NetworkMode `json:"networkMode"`
	Profile     ProfileKind `json:"requestProfile"`
	CustomUA    string      `json:"customUA,omitempty"`
}

// DefaultRequestProfile 是缺省口径：跟随系统 + Clash 兼容 UA。
func DefaultRequestProfile() RequestProfile {
	return RequestProfile{NetworkMode: NetworkSystem, Profile: ProfileClash}
}

// Normalize 校验并规范化请求配置；空值回落到默认值。
func (p RequestProfile) Normalize() (RequestProfile, error) {
	if p.NetworkMode == "" {
		p.NetworkMode = NetworkSystem
	}
	if p.Profile == "" {
		p.Profile = ProfileClash
	}
	switch p.NetworkMode {
	case NetworkSystem, NetworkDirect:
	default:
		return RequestProfile{}, errors.New("网络模式只能是 system / direct")
	}
	switch p.Profile {
	case ProfileClash, ProfileGeneric:
		// 这两种模式不使用自定义 UA，落库时清掉，避免留下不被使用的脏字段。
		p.CustomUA = ""
	case ProfileCustom:
		ua := strings.TrimSpace(p.CustomUA)
		if ua == "" {
			return RequestProfile{}, errors.New("自定义请求配置需要填写 UA")
		}
		if len(ua) > maxCustomUALength {
			return RequestProfile{}, errors.New("自定义 UA 不能超过 512 字符")
		}
		if strings.ContainsAny(ua, "\r\n") {
			return RequestProfile{}, errors.New("自定义 UA 不能包含换行符")
		}
		p.CustomUA = ua
	default:
		return RequestProfile{}, errors.New("请求配置只能是 clash / generic / custom")
	}
	return p, nil
}

// UserAgent 计算该配置实际使用的 UA；version 为空时用 0.1。
func (p RequestProfile) UserAgent(version string) string {
	if strings.TrimSpace(version) == "" {
		version = "0.1"
	}
	switch p.Profile {
	case ProfileCustom:
		return p.CustomUA
	case ProfileGeneric:
		// 原通用请求配置（subscriptions.go 历史口径），保留既有格式兼容性。
		return "IPCheck/" + version + " (+macos)"
	default:
		return "IPCheck/" + version + " clash.meta"
	}
}
