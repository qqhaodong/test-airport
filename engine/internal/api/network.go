package api

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

// 本机联网状态（PRD 5.1.1（1）② / 5.1.3）。
//
// 这个能力只回答一个问题：**本机现在有没有可用的网络连接**，用于在「勾了 AI
// 服务」时决定是否先弹离线确认。它不参与任何检查判定，也不是检测结果。
//
// 边界（必须保持）：
//   - 只读枚举本机网络接口，不修改系统代理 / DNS / 路由，不写入任何设置；
//   - 不向任何外部地址发起请求（不拨号、不发 UDP/DNS 查询），因此也不会带出
//     订阅地址或节点凭据；
//   - 读不到接口信息时返回 unknown，而不是猜成 online/offline——界面必须能
//     区分「确认在线」「确认离线」和「问不到」。
//
// 它无法证明「上游是否可达」（例如连上了没有外网出口的路由器）：那种情形由
// 检查本身如实报超时。这里绝不把接口状态包装成检测结论。
const (
	// NetworkStateOnline 本机有已连接的物理网络接口。
	NetworkStateOnline = "online"
	// NetworkStateOffline 本机没有任何已连接的物理网络接口。
	NetworkStateOffline = "offline"
	// NetworkStateUnknown 无法判定（接口枚举失败/被取消）。
	NetworkStateUnknown = "unknown"

	// NetworkBasisLocalInterface 判定来自本机接口枚举。
	NetworkBasisLocalInterface = "local-interface"
	// NetworkBasisUnavailable 判定不可用：unknown 的真实原因。
	NetworkBasisUnavailable = "unavailable"
)

// NetworkStatus 是 GET /api/v1/network/status 的响应。
type NetworkStatus struct {
	State string `json:"state"`
	// Basis 说明结论从哪来：local-interface=本机接口枚举；unavailable=无法判定。
	Basis     string `json:"basis"`
	CheckedAt string `json:"checkedAt"`
	// Detail 是给人看的一句话依据，不含任何目标地址或凭据。
	Detail string `json:"detail,omitempty"`
}

// NetworkProbe 是联网状态探针。测试注入固定结果，生产走 LocalNetworkProbe。
type NetworkProbe func(ctx context.Context) NetworkStatus

// LocalNetworkProbe 枚举本机接口判断「是否有可用网络连接」。
//
// 只统计启用、非回环、非虚拟隧道、且持有一个可路由单播地址的接口：
// 虚拟接口（utun/tun/tap 等）在物理链路断开时仍可能是 Up，把它当成「在线」
// 会让离线确认永远不出现。
func LocalNetworkProbe(ctx context.Context) NetworkStatus {
	status := NetworkStatus{
		State:     NetworkStateUnknown,
		Basis:     NetworkBasisUnavailable,
		CheckedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	if err := ctx.Err(); err != nil {
		status.Detail = "本机网络状态检测已取消"
		return status
	}

	ifaces, err := net.Interfaces()
	if err != nil {
		status.Detail = "无法读取本机网络接口"
		return status
	}

	active := 0
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if isVirtualNetworkInterface(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		if hasRoutableAddress(addrs) {
			active++
		}
	}

	status.Basis = NetworkBasisLocalInterface
	if active == 0 {
		status.State = NetworkStateOffline
		status.Detail = "本机没有已连接的物理网络接口"
		return status
	}
	status.State = NetworkStateOnline
	status.Detail = fmt.Sprintf("本机有 %d 个已连接的物理网络接口", active)
	return status
}

// hasRoutableAddress 判断接口是否持有一个可用于对外通信的单播地址。
// 链路本地地址（169.254/16、fe80::/10）只在本地链路上有效，不算联网依据。
func hasRoutableAddress(addrs []net.Addr) bool {
	for _, addr := range addrs {
		var ip net.IP
		switch value := addr.(type) {
		case *net.IPNet:
			ip = value.IP
		case *net.IPAddr:
			ip = value.IP
		default:
			continue
		}
		if ip == nil || ip.IsUnspecified() || ip.IsLoopback() ||
			ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
			continue
		}
		if ip.To4() != nil || ip.To16() != nil {
			return true
		}
	}
	return false
}

// isVirtualNetworkInterface 判断网卡名是否为隧道/虚拟接口。
// 与分发服务的局域网地址判定同口径：这类接口不能代表真实链路。
func isVirtualNetworkInterface(name string) bool {
	lower := strings.ToLower(name)
	for _, prefix := range []string{
		"utun", "tun", "tap", "ipsec", "ppp", "awdl", "llw", "anpi",
		"gif", "stf", "vmenet", "vmnet", "docker", "veth", "br-",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return false
}

// normalizeNetworkStatus 补齐缺失字段并拒绝不认识的状态值：
// 探针实现有误时降级成 unknown，绝不把脏值透给界面当成「离线」。
func normalizeNetworkStatus(status NetworkStatus) NetworkStatus {
	switch status.State {
	case NetworkStateOnline, NetworkStateOffline, NetworkStateUnknown:
	default:
		status.State = NetworkStateUnknown
	}
	if status.Basis != NetworkBasisLocalInterface && status.Basis != NetworkBasisUnavailable {
		status.Basis = NetworkBasisUnavailable
	}
	if status.CheckedAt == "" {
		status.CheckedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	return status
}

// handleNetworkStatus 只读返回本机联网状态；不触发任何检查、不落库。
func (s *Server) handleNetworkStatus(w http.ResponseWriter, r *http.Request) {
	probe := s.opts.NetworkProbe
	if probe == nil {
		probe = LocalNetworkProbe
	}
	s.writeJSON(w, http.StatusOK, normalizeNetworkStatus(probe(r.Context())))
}
