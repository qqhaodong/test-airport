package subscription

import (
	"net"
	"testing"
)

// 阶段 A 返工分类回归（Qoder 阻断项 4）：240/4 保留段、RFC5737 文档段、
// IPv6 特殊地址。测试夹具不把文档地址标成公共公网。
func TestTargetClassificationBlocksReservedAndDocRanges(t *testing.T) {
	cases := []struct {
		name string
		ip   string
		want bool // want=true 表示必须被拒绝
	}{
		{"240/4 保留段首", "240.0.0.1", true},
		{"240/4 保留段尾", "255.255.255.254", true},
		{"RFC5737 TEST-NET-1", "192.0.2.7", true},
		{"RFC5737 TEST-NET-2", "198.51.100.9", true},
		{"RFC5737 TEST-NET-3", "203.0.113.5", true},
		{"IPv6 回环", "::1", true},
		{"IPv6 未指定", "::", true},
		{"IPv6 链路本地", "fe80::1", true},
		{"IPv6 ULA", "fd00::1", true},
		{"IPv6 ULA 低半段", "fc00::abcd", true},
		{"IPv6 组播", "ff02::1", true},
		{"IPv4 组播", "224.0.0.1", true},
		{"IPv4-mapped IPv6 私网", "::ffff:192.168.1.1", true},
		{"IPv4-mapped IPv6 回环", "::ffff:127.0.0.1", true},
		{"IPv4-mapped IPv6 文档段", "::ffff:203.0.113.9", true},
		{"IPv6 文档段 2001:db8::/32 首", "2001:db8::1", true},
		{"IPv6 文档段 2001:db8::/32 中段", "2001:db8:dead:beef::9", true},
		{"IPv6 文档段 2001:db8::/32 尾", "2001:db8:ffff:ffff:ffff:ffff:ffff:ffff", true},
		{"NAT64 64:ff9b::/96 首", "64:ff9b::1", true},
		{"NAT64 64:ff9b::/96 内嵌私网", "64:ff9b::c0a8:101", true},
		{"NAT64 64:ff9b::/96 尾", "64:ff9b::ffff:ffff", true},
		{"2001:db8::/32 下界之外", "2001:db7:ffff:ffff:ffff:ffff:ffff:ffff", false},
		{"2001:db8::/32 上界之外", "2001:db9::1", false},
		{"64:ff9b::/96 下界之外", "64:ff9a:ffff:ffff:ffff:ffff:ffff:ffff", false},
		{"64:ff9b::/96 上界之外", "64:ff9b:0:1::1", false},
		{"真实公网 IPv4", "93.184.216.34", false},
		{"真实公网 IPv6", "2606:4700:4700::1111", false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			ip := net.ParseIP(testCase.ip)
			if ip == nil {
				t.Fatalf("夹具 IP 无法解析: %s", testCase.ip)
			}
			if got := IsForbiddenTargetIP(ip); got != testCase.want {
				t.Fatalf("%s 应 forbidden=%v，实际 %v", testCase.ip, testCase.want, got)
			}
		})
	}
}

func TestIsFakeIPRange(t *testing.T) {
	if !IsFakeIP(net.ParseIP("198.18.1.5")) {
		t.Fatal("198.18.1.5 应判为 fake-ip")
	}
	if !IsFakeIP(net.ParseIP("198.19.255.255")) {
		t.Fatal("198.19.255.255 应判为 fake-ip（/15 覆盖）")
	}
	if IsFakeIP(net.ParseIP("198.17.255.255")) {
		t.Fatal("198.17.x 不在 198.18/15")
	}
	if IsFakeIP(net.ParseIP("198.20.0.1")) {
		t.Fatal("198.20.x 不在 198.18/15")
	}
}

func TestMixedAnswerStillRejectedWithDocRanges(t *testing.T) {
	// 文档段在分类里是 forbidden：公网 + 文档段混合 → 拒绝。
	class, public := classifyResolvedIPs([]net.IP{
		net.ParseIP("93.184.216.34"),
		net.ParseIP("203.0.113.5"),
	})
	if class != resolutionMixed || public != nil {
		t.Fatalf("公网+文档段混合应拒绝，实际 class=%s public=%v", class, public)
	}
}
