package settings

import (
	"strings"
	"testing"
)

func TestDefaultSettingsMatchPRD(t *testing.T) {
	defaults := Default()
	if err := defaults.Validate(); err != nil {
		t.Fatalf("PRD 默认设置必须自洽，实际报错: %v", err)
	}
	// 数值直接对齐 PRD 5.1.7（3）（5）（6）（7）的默认值。
	if defaults.Run.MihomoPath != "/opt/homebrew/bin/mihomo" {
		t.Fatalf("默认内核路径应为 /opt/homebrew/bin/mihomo，实际 %q", defaults.Run.MihomoPath)
	}
	if defaults.Run.TestPort != 17890 || defaults.Run.ListenPortStart != 20001 {
		t.Fatalf("默认端口应为 17890 / 20001，实际 %d / %d", defaults.Run.TestPort, defaults.Run.ListenPortStart)
	}
	if defaults.Run.NodeConcurrency != 12 {
		t.Fatalf("默认并发应为 12，实际 %d", defaults.Run.NodeConcurrency)
	}
	if defaults.Run.ConnectTimeout != 5 || defaults.Run.RequestTimeout != 8 {
		t.Fatalf("默认超时应为 5 / 8 秒，实际 %d / %d", defaults.Run.ConnectTimeout, defaults.Run.RequestTimeout)
	}
	if defaults.Scoring.Total() != 100 || defaults.Scoring.AIMax != 40 {
		t.Fatalf("默认权重应为 40/25/25/10，实际 %+v", defaults.Scoring)
	}
	if defaults.Data.IPCacheDays != 7 || defaults.Data.TorListHours != 24 {
		t.Fatalf("默认缓存配置应为 7 天 / 24 小时，实际 %+v", defaults.Data)
	}
	if defaults.Security.LANAccess {
		t.Fatal("局域网访问默认必须关闭")
	}
}

func TestValidateRejectsOutOfRangeValues(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Settings)
		want   string
	}{
		{"内核路径为空", func(s *Settings) { s.Run.MihomoPath = "  " }, "路径不能为空"},
		{"内核路径不是绝对路径", func(s *Settings) { s.Run.MihomoPath = "mihomo" }, "绝对路径"},
		{"测试端口为 0", func(s *Settings) { s.Run.TestPort = 0 }, "测试实例端口"},
		{"测试端口越界", func(s *Settings) { s.Run.TestPort = 70000 }, "测试实例端口"},
		{"监听端口起始越界", func(s *Settings) { s.Run.ListenPortStart = 65536 }, "监听端口起始"},
		{"端口池不够", func(s *Settings) { s.Run.ListenPortStart = 65200 }, "端口池"},
		// 隔离约束：7890 是用户现有客户端的 mixed-port，9090 是它的控制口。
		{"测试实例端口占用 7890", func(s *Settings) { s.Run.TestPort = 7890 }, "用户现有客户端"},
		{"测试实例端口占用 9090", func(s *Settings) { s.Run.TestPort = 9090 }, "用户现有客户端"},
		{"监听端口起始占用 7890", func(s *Settings) { s.Run.ListenPortStart = 7890 }, "用户现有客户端"},
		{"监听端口起始占用 9090", func(s *Settings) { s.Run.ListenPortStart = 9090 }, "用户现有客户端"},
		// 两个端口区间不能重叠：测试实例端口落在端口池里，第一次分配就会自己撞自己。
		{"测试实例端口落在端口池里", func(s *Settings) { s.Run.TestPort = 20010 }, "落在监听端口池"},
		{"并发为 0", func(s *Settings) { s.Run.NodeConcurrency = 0 }, "节点并发"},
		{"并发超过 32", func(s *Settings) { s.Run.NodeConcurrency = 33 }, "节点并发"},
		{"连接超时为 0", func(s *Settings) { s.Run.ConnectTimeout = 0 }, "连接超时"},
		{"连接超时过大", func(s *Settings) { s.Run.ConnectTimeout = 121 }, "连接超时"},
		{"请求超时为 0", func(s *Settings) { s.Run.RequestTimeout = 0 }, "请求超时"},
		{"请求超时过大", func(s *Settings) { s.Run.RequestTimeout = 601 }, "请求超时"},
		{"Google 端点不是 http", func(s *Settings) { s.Endpoints.Google = "ftp://example.com" }, "Google 端点"},
		{"ChatGPT 端点缺主机", func(s *Settings) { s.Endpoints.ChatGPT = "https:///" }, "ChatGPT 端点"},
		{"Claude 端点为空", func(s *Settings) { s.Endpoints.Claude = "" }, "Claude 端点"},
		{"Gemini 端点非法", func(s *Settings) { s.Endpoints.Gemini = "not a url" }, "Gemini 端点"},
		{"测速端点为空", func(s *Settings) { s.Endpoints.SpeedTest = "" }, "测速端点"},
		{"权重合计不是 100", func(s *Settings) { s.Scoring.SpeedMax = 9 }, "合计必须为 100"},
		{"AI 权重为 0", func(s *Settings) {
			s.Scoring.AIMax = 0
			s.Scoring.LatencyMax = 65
		}, "AI 可用性权重不能为 0"},
		{"权重单项为负", func(s *Settings) { s.Scoring.PurityMax = -1 }, "纯净度权重"},
		{"权重单项超过 100", func(s *Settings) { s.Scoring.LatencyMax = 101 }, "延迟权重"},
		{"缓存天数为 0", func(s *Settings) { s.Data.IPCacheDays = 0 }, "IP 画像缓存有效期"},
		{"缓存天数超过 365", func(s *Settings) { s.Data.IPCacheDays = 366 }, "IP 画像缓存有效期"},
		{"Tor 周期为 0", func(s *Settings) { s.Data.TorListHours = 0 }, "Tor 出口名单更新周期"},
		{"Tor 周期超过 168", func(s *Settings) { s.Data.TorListHours = 169 }, "Tor 出口名单更新周期"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			value := Default()
			testCase.mutate(&value)
			err := value.Validate()
			if err == nil {
				t.Fatal("应被拒绝，实际通过")
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("错误信息应提到 %q，实际: %v", testCase.want, err)
			}
		})
	}
}

// 局域网访问已接入分发服务（Task 9）：设置层不再拒绝 lanAccess，
// 监听范围与令牌门禁由分发层承担，这里只校验两态都能通过基础校验。
func TestValidateAcceptsLANAccessOnceWired(t *testing.T) {
	value := Default()
	value.Security.LANAccess = true
	if err := value.Validate(); err != nil {
		t.Fatalf("局域网访问已接入分发安全边界，应通过校验，实际: %v", err)
	}
	value.Security.LANAccess = false
	if err := value.Validate(); err != nil {
		t.Fatalf("默认本机监听仍应通过校验，实际: %v", err)
	}
}

func TestNormalizeFillsMissingButKeepsExplicitValues(t *testing.T) {
	partial := Settings{}
	normalized := partial.Normalize()
	if normalized.Run.NodeConcurrency != 12 || normalized.Run.TestPort != 17890 {
		t.Fatalf("缺失项应补 PRD 默认值，实际 %+v", normalized.Run)
	}
	if normalized.Endpoints.SpeedTest == "" || normalized.Endpoints.Google == "" {
		t.Fatalf("端点缺失项应补默认值，实际 %+v", normalized.Endpoints)
	}
	if normalized.Scoring.Total() != 100 {
		t.Fatalf("评分缺失时应整体回落到默认权重，实际 %d", normalized.Scoring.Total())
	}

	explicit := Default()
	explicit.Run.NodeConcurrency = 4
	kept := explicit.Normalize()
	if kept.Run.NodeConcurrency != 4 {
		t.Fatalf("显式值不能被改写，实际并发 %d", kept.Run.NodeConcurrency)
	}
}

func TestScoringTotal(t *testing.T) {
	if total := (Scoring{AIMax: 40, LatencyMax: 25, PurityMax: 25, SpeedMax: 10}).Total(); total != 100 {
		t.Fatalf("合计应为 100，实际 %d", total)
	}
	if total := (Scoring{AIMax: 1, LatencyMax: 2, PurityMax: 3, SpeedMax: 4}).Total(); total != 10 {
		t.Fatalf("合计应为 10，实际 %d", total)
	}
}
