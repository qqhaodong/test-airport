package subscription

import (
	"fmt"
	"net"
)

// 阶段 A 网络守卫（设计 §5.3）：Fake-IP 识别与订阅目标地址校验。
// 198.18.0.0/15 是 RFC 2544 基准测试段，现实里被 FlClash/mihomo 等用作
// fake-ip 虚拟 DNS 池——它不是「内网」，但也绝不能直接拨号。
// 本文件只提供判定，不放行任何地址；白名单与拨号策略在调用方。

var fakeIPCIDR = mustCIDR("198.18.0.0/15")

// forbiddenTargetCIDRs 是显式的非公网拒绝段：
//   - 100.64.0.0/10：CGNAT（运营商级 NAT，Tailscale 等 VPN 也常用），可能通向本机 VPN 侧服务；
//   - 0.0.0.0/8：本网络段（0.0.0.0 之外的 0.x.x.x 同样不可路由到公网）；
//   - 198.18.0.0/15：RFC 2544 基准测试段（fake-ip 池），不能直接拨号；
//   - 240.0.0.0/4：保留段（含受限广播前缀，不可路由到公网）；
//   - 192.0.2.0/24、198.51.100.0/24、203.0.113.0/24：RFC 5737 文档段——
//     测试夹具不把它们标成公共公网，运行时同样拒绝连接；
//   - 2001:db8::/32：RFC 3849 IPv6 文档段——与 IPv4 TEST-NET 同口径拒绝，
//     否则「文档地址不是公网」的判定在 IPv6 上会留下缺口；
//   - 64:ff9b::/96：RFC 6052 NAT64 知名前缀——即使内嵌的是公网 IPv4，
//     实际拨号目标由本机/NAT64 网关决定，不能当作可直接连接的订阅目标。
var forbiddenTargetCIDRs = []*net.IPNet{
	mustCIDR("100.64.0.0/10"),
	mustCIDR("0.0.0.0/8"),
	fakeIPCIDR,
	mustCIDR("240.0.0.0/4"),
	mustCIDR("192.0.2.0/24"),
	mustCIDR("198.51.100.0/24"),
	mustCIDR("203.0.113.0/24"),
	mustCIDR("2001:db8::/32"),
	mustCIDR("64:ff9b::/96"),
}

func mustCIDR(spec string) *net.IPNet {
	_, cidr, err := net.ParseCIDR(spec)
	if err != nil {
		panic(fmt.Sprintf("内置 SSRF 拒绝段 %q 解析失败: %v", spec, err))
	}
	return cidr
}

// IsFakeIP 判断 IP 是否落在 fake-ip 虚拟 DNS 池（198.18.0.0/15）。
// 命中只意味着「可能的代理虚拟 DNS，需要独立 DoH 校验」，永远不能直接拨号。
func IsFakeIP(ip net.IP) bool {
	return ip != nil && fakeIPCIDR.Contains(ip)
}

// IsForbiddenTargetIP 判断 IP 是否属于禁止直连的范围：
// 回环、私网（RFC1918/ULA）、链路本地、未指定地址、组播、广播，
// 以及上面显式列出的非公网段（CGNAT / 0.0.0.0/8 / fake-ip 池 / 240/4 / RFC5737 文档段）。
// IPv4-mapped IPv6 先还原成 IPv4 再判（::ffff:192.168.1.1 是私网，不是公网）。
// fake-ip 地址在这里也返回 true——它不能作为连接目标，只能走 DoH 校验路径。
func IsForbiddenTargetIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	// IPv4-mapped IPv6（::ffff:a.b.c.d）：net.IP.IsLoopback/IsPrivate 对
	// 16 字节映射地址按 IPv6 规则判定会漏——先还原到 4 字节。
	if mapped := ip.To4(); mapped != nil && isIPv4Mapped(ip) {
		ip = mapped
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.Equal(net.IPv4bcast) {
		return true
	}
	for _, cidr := range forbiddenTargetCIDRs {
		if cidr.Contains(ip) {
			return true
		}
	}
	return false
}

// isIPv4Mapped 判断 16 字节 IP 是否是 IPv4-mapped 形式（::ffff:0:0/96）。
func isIPv4Mapped(ip net.IP) bool {
	return len(ip) == 16 && ip.To4() != nil
}

// classifyResolvedIPs 把一次本机解析结果分类：
//   - 混合「公网 + 真实私网/回环」→ mixed（拒绝，不用公共 DNS 覆盖用户的本地私网解析）；
//   - 全部 fake-ip → fakeIP（转独立 DoH 校验，不拨号）；
//   - 含真实私网/回环/保留地址 → private（拒绝）；
//   - 其余为可用公网集合。
type resolutionClass string

const (
	resolutionPublic  resolutionClass = "public"
	resolutionFakeIP  resolutionClass = "fake-ip"
	resolutionPrivate resolutionClass = "private"
	resolutionMixed   resolutionClass = "mixed"
)

func classifyResolvedIPs(ips []net.IP) (resolutionClass, []net.IP) {
	public := make([]net.IP, 0, len(ips))
	fakeCount := 0
	forbiddenCount := 0
	for _, ip := range ips {
		switch {
		case IsFakeIP(ip):
			fakeCount++
		case IsForbiddenTargetIP(ip):
			forbiddenCount++
		default:
			public = append(public, ip)
		}
	}
	// 混合判定：有可用公网的同时出现 fake-ip 或真实私网，一律拒绝——
	// 不能挑公网那条继续连，等于悄悄覆盖了本地解析。
	if len(public) > 0 && (fakeCount > 0 || forbiddenCount > 0) {
		return resolutionMixed, nil
	}
	switch {
	case len(public) > 0:
		return resolutionPublic, public
	case fakeCount > 0 && forbiddenCount == 0:
		return resolutionFakeIP, nil
	default:
		return resolutionPrivate, nil
	}
}
