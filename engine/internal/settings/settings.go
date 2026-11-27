// Package settings 定义 M5 的五组用户设置，与 PRD 5.1.7 的五个 Tab 一一对应。
//
// 设计取舍：
//   - 纯函数式（不依赖 store），默认值/校验/归一化都能单独测；
//   - 取值一律显式校验并给出中文原因，不做静默 clamp——
//     「看起来保存成功但实际被改」比报错更难排查；
//   - 默认值取 PRD 写的数（并发 12、连接/请求超时 5/8、缓存 7 天、Tor 24 小时、权重 40/25/25/10）；
//   - 安全组里「局域网访问」当前构建未接入：保存 true 会被明确拒绝，
//     而不是存下来假装生效（引擎只监听回环）。
package settings

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
)

// Settings 是一次性读写的完整设置。
type Settings struct {
	Run       Run       `json:"run"`
	Endpoints Endpoints `json:"endpoints"`
	Scoring   Scoring   `json:"scoring"`
	Data      Data      `json:"data"`
	Security  Security  `json:"security"`
}

// Run 是「运行参数」Tab（PRD 5.1.7（3））的六项。
type Run struct {
	MihomoPath      string `json:"mihomoPath"`
	TestPort        int    `json:"testPort"`
	ListenPortStart int    `json:"listenPortStart"`
	NodeConcurrency int    `json:"nodeConcurrency"`
	ConnectTimeout  int    `json:"connectTimeout"`
	RequestTimeout  int    `json:"requestTimeout"`
}

// Endpoints 是「检查端点」Tab（PRD 5.1.7（4））的五个可编辑目标；
// 「判定」列是只读说明，不进设置。
type Endpoints struct {
	Google    string `json:"google"`
	ChatGPT   string `json:"chatgpt"`
	Claude    string `json:"claude"`
	Gemini    string `json:"gemini"`
	SpeedTest string `json:"speedTest"`
}

// Scoring 是综合分的四维权重，合计必须为 100（门槛在 M4 的 thresholds 里，独立维护）。
type Scoring struct {
	AIMax      int `json:"aiMax"`
	LatencyMax int `json:"latencyMax"`
	PurityMax  int `json:"purityMax"`
	SpeedMax   int `json:"speedMax"`
}

// Data 是「缓存与数据」Tab（PRD 5.1.7（6））的两项数值配置。
type Data struct {
	IPCacheDays  int `json:"ipCacheDays"`
	TorListHours int `json:"torListHours"`
}

// Security 是「安全」Tab（PRD 5.1.7（7））。
//
// LANAccess 控制分发服务的监听范围：false = 仅 127.0.0.1（默认），
// true = 0.0.0.0（局域网可达，令牌仍是唯一门禁）。
//
// 访问令牌不在这里：它由引擎每次启动随机生成、只存内存、不落库、不进备份。
// 要换令牌就重启应用（见 docs 的边界说明），避免把凭据写进可导出的设置文档。
type Security struct {
	LANAccess bool `json:"lanAccess"`
}

// Default 与 PRD 5.1.7 各 Tab 的默认值一致。
func Default() Settings {
	return Settings{
		Run: Run{
			MihomoPath:      "/opt/homebrew/bin/mihomo",
			TestPort:        17890,
			ListenPortStart: 20001,
			NodeConcurrency: 12,
			ConnectTimeout:  5,
			RequestTimeout:  8,
		},
		Endpoints: Endpoints{
			Google:    "https://www.gstatic.com/generate_204",
			ChatGPT:   "https://chatgpt.com/backend-api/models",
			Claude:    "https://claude.ai/api/organizations",
			Gemini:    "https://generativelanguage.googleapis.com/v1beta/models",
			SpeedTest: "https://speed.cloudflare.com/__down?bytes=5000000",
		},
		Scoring:  Scoring{AIMax: 40, LatencyMax: 25, PurityMax: 25, SpeedMax: 10},
		Data:     Data{IPCacheDays: 7, TorListHours: 24},
		Security: Security{LANAccess: false},
	}
}

// Normalize 只补齐「明显缺失」的部分，不改动用户显式给的值。
func (s Settings) Normalize() Settings {
	d := Default()
	if strings.TrimSpace(s.Run.MihomoPath) == "" {
		s.Run.MihomoPath = d.Run.MihomoPath
	}
	if s.Run.TestPort == 0 {
		s.Run.TestPort = d.Run.TestPort
	}
	if s.Run.ListenPortStart == 0 {
		s.Run.ListenPortStart = d.Run.ListenPortStart
	}
	if s.Run.NodeConcurrency == 0 {
		s.Run.NodeConcurrency = d.Run.NodeConcurrency
	}
	if s.Run.ConnectTimeout == 0 {
		s.Run.ConnectTimeout = d.Run.ConnectTimeout
	}
	if s.Run.RequestTimeout == 0 {
		s.Run.RequestTimeout = d.Run.RequestTimeout
	}
	if strings.TrimSpace(s.Endpoints.Google) == "" {
		s.Endpoints.Google = d.Endpoints.Google
	}
	if strings.TrimSpace(s.Endpoints.ChatGPT) == "" {
		s.Endpoints.ChatGPT = d.Endpoints.ChatGPT
	}
	if strings.TrimSpace(s.Endpoints.Claude) == "" {
		s.Endpoints.Claude = d.Endpoints.Claude
	}
	if strings.TrimSpace(s.Endpoints.Gemini) == "" {
		s.Endpoints.Gemini = d.Endpoints.Gemini
	}
	if strings.TrimSpace(s.Endpoints.SpeedTest) == "" {
		s.Endpoints.SpeedTest = d.Endpoints.SpeedTest
	}
	if s.Scoring == (Scoring{}) {
		s.Scoring = d.Scoring
	}
	if s.Data.IPCacheDays == 0 {
		s.Data.IPCacheDays = d.Data.IPCacheDays
	}
	if s.Data.TorListHours == 0 {
		s.Data.TorListHours = d.Data.TorListHours
	}
	return s
}

// Validate 逐项校验并返回第一个问题；错误信息直接给界面用。
func (s Settings) Validate() error {
	if err := validateMihomoPath(s.Run.MihomoPath); err != nil {
		return err
	}
	if err := validatePort("测试实例端口", s.Run.TestPort); err != nil {
		return err
	}
	if err := validatePort("监听端口起始", s.Run.ListenPortStart); err != nil {
		return err
	}
	// 隔离约束（AGENTS.md）：不碰用户现有客户端的 7890（mixed-port）与 9090（控制口）。
	// 这两个口被本工具占用，就等于打断了用户正在用的代理客户端。
	for _, reserved := range []struct {
		label string
		value int
	}{
		{"测试实例端口", s.Run.TestPort},
		{"监听端口起始", s.Run.ListenPortStart},
	} {
		if isReservedPort(reserved.value) {
			return fmt.Errorf("%s不能用 %d：该端口属于用户现有客户端，本项目只使用独立端口池", reserved.label, reserved.value)
		}
	}
	if s.Run.ListenPortStart > 65000 {
		return fmt.Errorf("监听端口起始过大：%d 起步后没有足够的端口池（上限 65535）", s.Run.ListenPortStart)
	}
	// 两块端口不能重叠：测试实例端口落在端口池区间里，第一次分配就可能自己撞自己。
	if span := s.Run.ListenPortStart + portPoolSpan; s.Run.TestPort >= s.Run.ListenPortStart && s.Run.TestPort < span {
		return fmt.Errorf("测试实例端口 %d 落在监听端口池（%d–%d）里，请换一个不与端口池重叠的值",
			s.Run.TestPort, s.Run.ListenPortStart, span-1)
	}
	if s.Run.NodeConcurrency < 1 || s.Run.NodeConcurrency > 32 {
		return fmt.Errorf("节点并发必须在 1–32 之间，当前 %d", s.Run.NodeConcurrency)
	}
	if s.Run.ConnectTimeout < 1 || s.Run.ConnectTimeout > 120 {
		return fmt.Errorf("连接超时必须在 1–120 秒之间，当前 %d", s.Run.ConnectTimeout)
	}
	if s.Run.RequestTimeout < 1 || s.Run.RequestTimeout > 600 {
		return fmt.Errorf("请求超时必须在 1–600 秒之间，当前 %d", s.Run.RequestTimeout)
	}
	for _, target := range []struct {
		label string
		value string
	}{
		{"Google 端点", s.Endpoints.Google},
		{"ChatGPT 端点", s.Endpoints.ChatGPT},
		{"Claude 端点", s.Endpoints.Claude},
		{"Gemini 端点", s.Endpoints.Gemini},
		{"测速端点", s.Endpoints.SpeedTest},
	} {
		if err := validateURL(target.value); err != nil {
			return fmt.Errorf("%s不合法: %w", target.label, err)
		}
	}
	for _, weight := range []struct {
		label string
		value int
	}{
		{"AI 可用性权重", s.Scoring.AIMax},
		{"延迟权重", s.Scoring.LatencyMax},
		{"纯净度权重", s.Scoring.PurityMax},
		{"速度权重", s.Scoring.SpeedMax},
	} {
		if weight.value < 0 || weight.value > 100 {
			return fmt.Errorf("%s必须在 0–100 之间，当前 %d", weight.label, weight.value)
		}
	}
	if total := s.Scoring.Total(); total != 100 {
		return fmt.Errorf("四项权重合计必须为 100，当前 %d", total)
	}
	if s.Scoring.AIMax < 1 {
		return errors.New("AI 可用性权重不能为 0：推荐口径以 AI 可用性为主")
	}
	if s.Data.IPCacheDays < 1 || s.Data.IPCacheDays > 365 {
		return fmt.Errorf("IP 画像缓存有效期必须在 1–365 天之间，当前 %d", s.Data.IPCacheDays)
	}
	if s.Data.TorListHours < 1 || s.Data.TorListHours > 168 {
		return fmt.Errorf("Tor 出口名单更新周期必须在 1–168 小时之间，当前 %d", s.Data.TorListHours)
	}
	// Task 9：lanAccess 已接入运行时消费——保存后引擎即时切换分发服务监听
	// 范围（127.0.0.1 ↔ 0.0.0.0），lanAccessApplied 如实上报生效状态。
	return nil
}

// Total 返回四维权重合计。
func (s Scoring) Total() int { return s.AIMax + s.LatencyMax + s.PurityMax + s.SpeedMax }

// portPoolSpan 与 kernel 的端口池跨度保持一致（一个池从起点最多顺延 64 个端口），
// 用来判断「测试实例端口」是否落进了端口池区间。
const portPoolSpan = 64

// reservedPorts 是用户现有客户端占用的端口：7890（mixed-port）、9090（控制口）。
// 本工具任何一项设置都不允许指向它们（AGENTS.md 的隔离约束）。
func isReservedPort(port int) bool { return port == 7890 || port == 9090 }

func validateMihomoPath(raw string) error {
	path := strings.TrimSpace(raw)
	if path == "" {
		return errors.New("mihomo 路径不能为空")
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("mihomo 路径必须是绝对路径，当前 %q", path)
	}
	if strings.ContainsAny(path, "\x00\n\r") {
		return errors.New("mihomo 路径包含非法字符")
	}
	return nil
}

func validatePort(label string, port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("%s必须在 1–65535 之间，当前 %s", label, strconv.Itoa(port))
	}
	return nil
}

func validateURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("不能为空")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return errors.New("不是合法 URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("只支持 http/https")
	}
	if parsed.Host == "" {
		return errors.New("缺少主机名")
	}
	return nil
}
