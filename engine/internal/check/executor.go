package check

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"ipcheck/engine/internal/kernel"
	"ipcheck/engine/internal/probe"
	"ipcheck/engine/internal/purity"
)

// ErrKernelUnavailable 表示本机没有可用内核：不伪造结果，直接把原因放到节点结果里。
var ErrKernelUnavailable = errors.New("check: 内核未安装或未就绪")

// ErrPortExhausted 表示测试端口池已用尽（PRD 5.4 port_exhausted）。
//
// 端口耗尽和「内核没装」不一样：它是**可操作**的失败——减少并发，或把
// 「设置 · 检查端口」的起点挪开被长期占用的段。所以错误文案里直接写下一步，
// 而不是只丢一句底层包错误。
var ErrPortExhausted = errors.New("测试端口已用尽，请减少并发或调整「设置 · 检查端口」后重试")

// describeListenerError 把监听层错误翻成用户能照做的说明。
// 其余错误原样透出：底层原因（内核版本锁、凭据、节点参数）本身就是可复核的证据。
func describeListenerError(err error) string {
	if errors.Is(err, kernel.ErrNoPort) {
		return fmt.Sprintf("%s（底层原因：%s）", ErrPortExhausted.Error(), err.Error())
	}
	return err.Error()
}

// Listener 为一个节点提供本地监听端点（由内核进程拉起）。
// cleanup 必须回收进程与端口；实现方负责 SIGTERM → SIGKILL 的兜底。
// cleanup 返回错误时表示资源清理失败（进程未停止、端口未释放等），调用方可记录并重试。
type Listener interface {
	Open(ctx context.Context, node NodeRef) (Endpoint, func() error, error)
}

// PortPreparer 是可选的 listener 能力：为**下一次任务**准备端口池。
//
// 端口起始与测试实例端口属于运行参数，PRD 5.1.7（3）写的是「修改运行参数会在
// 下一次任务开始时生效」，所以它们不能只在引擎启动时装配一次（v1 审查问题 5）。
type PortPreparer interface {
	PreparePorts()
}

// Endpoint 是内核暴露给本任务独占的本地代理端点。
type Endpoint struct {
	Kind string // http | socks5
	Addr string
}

// Dialer 按端点类型返回拨号器。
func (e Endpoint) Dialer(timeout time.Duration) (probe.Dialer, error) {
	switch e.Kind {
	case "http":
		return probe.HTTPProxyDialer{Addr: e.Addr, Timeout: timeout}, nil
	case "socks5":
		return probe.SOCKS5Dialer{Addr: e.Addr, Timeout: timeout}, nil
	default:
		return nil, fmt.Errorf("check: 未知端点类型 %q", e.Kind)
	}
}

// Marker 复用 probe 的规则类型，避免两套判定。
type Marker = probe.Marker

// Targets 是探测目标；全部可注入，测试用本地桩，生产用公开接口。
//
// AI / Streaming 直接用 `probe.Endpoint`：判定规则（含正向证据 `OKBody`）跟目标
// 绑在一起，避免「URL 在这里、证据规则在别处」这种容易漏配的写法。
type Targets struct {
	ExitIP          string
	ExitIPSecondary string
	// ExitIPTertiary 是第三个出口 IP 端点（可选）。按顺序尝试：ExitIP → ExitIPSecondary → ExitIPTertiary。
	// 全部失败时返回最后一次的失败 Evidence，detail 注明已尝试的端点数。
	ExitIPTertiary string
	HeaderEcho     string
	AI             map[string]probe.Endpoint
	Streaming      map[string]probe.Endpoint
	// Latency 是「Google 生成 204 页面」连通性/延迟探针：
	// 只证明这条路能通、有多快，不证明任何 AI 服务可用。
	Latency    probe.Endpoint
	Speed      string
	SpeedBytes int
	// Timeout 是单次 HTTP 请求超时；DialTimeout 是建立连接（含 TLS）超时。
	// 两者分开对应「设置 · 运行参数」里的请求超时与连接超时。
	Timeout     time.Duration
	DialTimeout time.Duration
}

// dialTimeout 返回拨号超时；未单独配置时退回请求超时。
func (t Targets) dialTimeout() time.Duration {
	if t.DialTimeout > 0 {
		return t.DialTimeout
	}
	return t.Timeout
}

// nonServicePages 是登录页 / 静态 robots.txt / 地区限制页的通用特征。
// 这些页面都会带品牌名，但**不是服务可用的证据**，命中即判 unknown。
var nonServicePages = []string{
	"user-agent:", "disallow:", "sitemap:",
	"sign in", "log in", "create account", "auth/login",
	"not available in your country", "not available in your region",
	"unsupported_country", "unavailable in your region", "geo-restricted",
}

// serviceEndpoint 定义「能支撑实际结论」的服务证据：必须是结构化 JSON、
// 必须含服务特有字段、必须同时命中全部服务特征，且不能是登录/robots/地区页。
//
// 没有会话/账号凭据时这些接口只会返回 unknown，而不是 ok——这是刻意设计：
// 品牌登录页、静态 robots.txt、地区限制页都不该被当成"服务可用"。
func serviceEndpoint(name, url string, fields, tokens []string, markers ...probe.Marker) probe.Endpoint {
	all := append([]probe.Marker{
		{Status: probe.StatusBlocked, HTTPStatus: []int{403, 429, 503}, Detail: "服务风控拒绝"},
	}, markers...)
	return probe.Endpoint{
		Name:         name,
		URL:          url,
		Markers:      all,
		RequireJSON:  true,
		OKJSONFields: fields,
		OKBodyAll:    tokens,
		RejectBody:   nonServicePages,
	}
}

// DefaultTargets 是生产默认目标。
//
// 旧的写法用 `robots.txt` / 品牌页里出现品牌名就判 ok：登录页、静态 robots、
// 地区限制页都带品牌名，会把"打不开服务"误报成"正常"。AI/流媒体现在全部要求
// **能支撑实际结论的服务证据**：结构化接口要 JSON Content-Type + 服务特有字段 +
// 全部服务特征 token + 不命中任何反证；YouTube Premium 要 Premium 页自身的
// 可用性声明（元数据不证明可播放/Premium/地区可用，见 youtube 目标注释）。
// 拿不到就一律 unknown。
//
// 这些证据规则**从未被真实网络验证过**（本机没有内核、没有用户授权真实节点，
// 见 docs 第 7 节）；要让它们真正给出 ok，还需要注入带有效会话的服务端点与真实
// 节点，属于后续阶段。本轮不编造任何真实 AI/流媒体结论。
//
// 出口 IP 端点：primary 用 api.ipify.org，secondary 用 api.myip.com（不同厂商），
// tertiary 用 ifconfig.me（纯文本）。三个端点使用不同的服务商，避免单点故障。
func DefaultTargets() Targets {
	return Targets{
		ExitIP:          "https://api.ipify.org?format=json",
		ExitIPSecondary: "https://api.myip.com",
		ExitIPTertiary:  "https://ifconfig.me/ip",
		HeaderEcho:      "https://httpbin.org/headers",
		AI: map[string]probe.Endpoint{
			"chatgpt": serviceEndpoint("chatgpt", "https://chatgpt.com/backend-api/models",
				[]string{"models"}, []string{`"slug"`, "gpt"},
				probe.Marker{Status: probe.StatusRestricted, BodyContains: []string{"unsupported_country"}, Detail: "地区不支持"}),
			"claude": serviceEndpoint("claude", "https://claude.ai/api/organizations",
				[]string{"uuid", "name"}, []string{`"uuid"`, `"name"`},
				probe.Marker{Status: probe.StatusRestricted, BodyContains: []string{"unavailable in your region"}, Detail: "地区不支持"}),
			"gemini": serviceEndpoint("gemini", "https://generativelanguage.googleapis.com/v1beta/models",
				[]string{"models"}, []string{`"name"`, "gemini"},
				probe.Marker{Status: probe.StatusRestricted, LocationContains: []string{"sorry"}, Detail: "地区重定向"}),
		},
		Streaming: map[string]probe.Endpoint{
			"netflix": serviceEndpoint("netflix", "https://www.netflix.com/title/81215567",
				[]string{"video", "title"}, []string{`"title"`, "netflix"},
				probe.Marker{Status: probe.StatusRestricted, HTTPStatus: []int{404}, Detail: "该地区无此内容"}),
			// 「YouTube Premium」的结论必须由能支撑它的证据来判。
			//
			// 弃用 oEmbed 元数据（审查 P1）：provider_name/title 只证明元数据可取，
			// 不证明视频可播放、Premium 或地区可用；携带这些字段和 video unavailable
			// 错误的 JSON 也能通过旧规则，属于误报。现在正向证据只认 Premium 页
			// 自身的可用性声明（"Premium is available in your country"），命中
			// video unavailable / unplayable 等反证一律不判 ok，证据不足一律 unknown。
			"youtube": {
				Name: "youtube",
				URL:  "https://www.youtube.com/premium",
				Markers: []probe.Marker{
					{Status: probe.StatusBlocked, HTTPStatus: []int{403, 429, 503}, Detail: "服务风控拒绝"},
					{Status: probe.StatusRestricted,
						BodyContains: []string{"premium is not available", "not available in your country", "not available in your region"},
						Detail:       "YouTube Premium 在该地区不可用"},
				},
				OKBodyAll: []string{"youtube premium", "premium is available in your country"},
				RejectBody: append(append([]string{},
					nonServicePages...),
					"video unavailable", "unplayable"),
			},
		},
		Latency: probe.Endpoint{
			Name:       "google",
			URL:        "https://www.gstatic.com/generate_204",
			OKStatuses: []int{204, 200},
			Markers: []probe.Marker{
				{Status: probe.StatusBlocked, HTTPStatus: []int{403, 429, 503}, Detail: "连通性探测被拒绝"},
			},
		},
		Speed:      "https://speed.cloudflare.com/__down?bytes=5000000",
		SpeedBytes: 5_000_000,
		Timeout:    8 * time.Second,
	}
}

// IPProfiler 是可选的出口 IP 画像能力（IP 画像缓存 + Tor 出口名单的运行时消费点）。
// 实现在 main 装配层：读当前设置里的 ipCacheDays / torListHours 决定复用与刷新。
// 画像不可用/名单陈旧都必须如实体现在结论里（unknown / stale-*），不得降级成
// 「未命中」——那会把没证据冒充成已验证。
type IPProfiler interface {
	// ProfileFor 返回出口 IP 的 Tor 画像结论；永远返回结论（unknown 表示不可用），
	// 不返回 error——调用方不需要再猜错误语义。
	ProfileFor(ctx context.Context, exitIP string) TorVerdict
}

// IPProfileRefresher 是「全量刷新」需要的额外能力：强制重新拉名单、绕过画像缓存。
//
// 为什么单独一个接口而不是改 ProfileFor 的签名：增量模式的老实现（含测试桩）
// 不该为了一个可选模式全部改签名；能力探测比强制实现更符合「可选能力」的既有约定。
type IPProfileRefresher interface {
	ProfileForMode(ctx context.Context, exitIP string, forceRefresh bool) TorVerdict
}

// ListenerExecutor 通过节点 listener 做真实探测；没有 listener 就直接报错。
type ListenerExecutor struct {
	Listeners Listener
	Targets   Targets
	// Configure 在每次任务开始时重新装配探测目标（端点 / 超时）。
	// 返回错误时沿用上一次的目标：读不到设置就退回上一次的基线，
	// 而不是拿空目标去跑一遍"什么都没测"的检查。
	Configure func(prev Targets) (Targets, error)
	// IPProfile 在纯度检查拿到出口 IP 后做画像判定（nil 表示不启用）。
	IPProfile IPProfiler
	// PuritySources 是机房 ASN / DNSBL / 滥用投诉 / 注册国四个外部纯净度数据源。
	// 未配置（或查询失败）的维度一律给出 unknown 事实——执行器绝不把「查不到」
	// 写成 miss，这个闸门在 purity.Sources 里统一实现（fail-closed）。
	PuritySources purity.Sources
}

// NewExecutor 装配执行器。
func NewExecutor(listeners Listener, targets Targets) *ListenerExecutor {
	if targets.Timeout <= 0 {
		targets.Timeout = 8 * time.Second
	}
	return &ListenerExecutor{Listeners: listeners, Targets: targets}
}

// PrepareJob 在每次任务开始时重装「下一次任务开始时生效」的运行配置。
//
// 端口与探测目标是两处独立装配：前者属于内核 listener，后者属于执行器本身；
// Runner 只需要看到一个入口，所以两件事都在这里触发。
func (e *ListenerExecutor) PrepareJob() {
	if preparer, ok := e.Listeners.(PortPreparer); ok {
		preparer.PreparePorts()
	}
	if e.Configure == nil {
		return
	}
	next, err := e.Configure(e.Targets)
	if err != nil || next.Timeout <= 0 || next.Latency.URL == "" {
		return
	}
	e.Targets = next
}

// Run 检查单个节点：起 listener → 出口 IP / AI / 流媒体 / 纯度 / 可选测速 → 回收。
func (e *ListenerExecutor) Run(ctx context.Context, node NodeRef, options Options) (result NodeResult) {
	started := time.Now()
	result = NodeResult{
		NodeID:   node.ID,
		NodeName: node.Name,
		Protocol: node.Protocol,
		Status:   "unknown",
	}
	// 离线重算由 Runner 直接从本地缓存取结果，正常情况下不会走到执行器。
	// 这里再兜一道：真被调用也绝不发起网络探测——「离线」不能只是界面文案。
	if options.RunMode == RunModeOfflineRecalc {
		result.Error = "离线重算不发起网络探测"
		result.DurationMS = time.Since(started).Milliseconds()
		return result
	}
	if e.Listeners == nil {
		result.Error = ErrKernelUnavailable.Error()
		result.DurationMS = time.Since(started).Milliseconds()
		return result
	}
	endpoint, closeListener, err := e.Listeners.Open(ctx, node)
	if err != nil {
		// 没有内核/节点不可用/端口耗尽：如实写原因，绝不填一个"看起来正常"的结果。
		result.Error = describeListenerError(err)
		if cleanupErr := retryListenerCleanup(closeListener); cleanupErr != nil {
			result.Error = fmt.Sprintf("%s; listener cleanup failed: %v", result.Error, cleanupErr)
		}
		result.DurationMS = time.Since(started).Milliseconds()
		return result
	}
	defer func() {
		if cleanupErr := retryListenerCleanup(closeListener); cleanupErr != nil {
			if result.Error == "" {
				result.Error = fmt.Sprintf("listener cleanup failed: %v", cleanupErr)
			} else {
				result.Error = fmt.Sprintf("%s; listener cleanup failed: %v", result.Error, cleanupErr)
			}
			result.Status = "error"
		}
	}()

	dialer, err := endpoint.Dialer(e.Targets.dialTimeout())
	if err != nil {
		result.Error = err.Error()
		result.DurationMS = time.Since(started).Milliseconds()
		return result
	}
	client := probe.HTTPClient(dialer, e.Targets.Timeout)

	// 出口 IP 查询：按顺序尝试所有端点，收集成功结果用于 ExitIP 和 Purity。
	// 取消即停：ctx 取消时立即停止后续请求。
	// ExitIP 需要 1 个成功结果；Purity 需要 2 个成功结果。
	var successfulExits []probe.Evidence
	var lastError probe.Evidence
	attempts := 0

	// 计算需要的成功结果数量
	neededSuccesses := 1
	if options.Purity {
		neededSuccesses = 2
	}

	// 去重端点：相同 URL 只查询一次，避免重复请求和错误计数
	seen := make(map[string]bool)
	var uniqueEndpoints []string
	for _, endpoint := range []string{e.Targets.ExitIP, e.Targets.ExitIPSecondary, e.Targets.ExitIPTertiary} {
		if endpoint != "" && !seen[endpoint] {
			seen[endpoint] = true
			uniqueEndpoints = append(uniqueEndpoints, endpoint)
		}
	}

	// 尝试所有端点，直到达到所需成功数量或全部尝试完
	for _, endpoint := range uniqueEndpoints {
		if ctx.Err() != nil {
			break
		}
		if len(successfulExits) >= neededSuccesses {
			break
		}
		attempts++
		exit := probe.ExitIP(ctx, client, endpoint)
		if exit.Status == probe.StatusOK {
			successfulExits = append(successfulExits, exit)
			if result.ExitIP == nil {
				result.ExitIP = toEvidence(exit)
			}
		} else {
			lastError = exit
		}
	}

	// 如果没有任何成功结果，返回最后一个失败的 Evidence
	if result.ExitIP == nil && attempts > 0 {
		result.ExitIP = toEvidence(lastError)
		if attempts > 1 {
			result.ExitIP.Detail = fmt.Sprintf("%s（已尝试 %d 个出口 IP 端点）", result.ExitIP.Detail, attempts)
		}
	}

	// Purity 检查：使用已查询的成功结果，避免重复请求
	if options.Purity {
		purity := probe.PurityFromExits(ctx, client, successfulExits, e.Targets.HeaderEcho)
		result.Purity = toEvidence(purity)
		// IP 画像消费点（attempt3/rework2）：Tor 结论**结构化**挂在 result.TorExit，
		// 由评分层按「Tor 出口记录」口径计分；纯度状态保持 probe.Purity 的本义
		//（出口一致 + 无头泄漏），不把 Tor 命中混进「代理特征泄漏」。
		// 基础出口一致的 ok 不等于 Tor 已验证：没有画像能力（nil）时 Tor 保持未测。
		if result.Purity != nil && result.Purity.IP != "" && e.IPProfile != nil {
			verdict := e.profileVerdict(ctx, result.Purity.IP, options.RunMode)
			result.TorExit = &verdict
		}
		// 六维评分的四个外部维度（Word 表9）：机房 ASN、DNSBL、滥用投诉、
		// 注册国一致性。只采集事实、不算分——扣分口径只在 purity 包一处实现，
		// 避免「执行器一套、推荐层一套」的漂移。数据源未配置/查询失败在
		// purity.Sources 里一律落成 unknown，绝不冒充「未命中」。
		if result.Purity != nil && result.Purity.IP != "" {
			facts := e.PuritySources.FactsFor(ctx, result.Purity.IP)
			result.PurityFacts = &facts
		}
	}

	if e.Targets.Latency.URL != "" {
		latency := e.Targets.Latency
		latency.Name = "google"
		// 延迟探针使用专用分类器：只认 204 无正文或 200 空正文，防止把登录页/门户页当成延迟证据
		result.Google = toEvidence(probe.ClassifyLatency(ctx, client, latency))
	}

	if options.AI && len(e.Targets.AI) > 0 {
		result.AI = map[string]*Evidence{}
		for name, endpoint := range e.Targets.AI {
			endpoint.Name = name
			result.AI[name] = toEvidence(probe.Classify(ctx, client, endpoint))
		}
	}
	if options.Streaming && len(e.Targets.Streaming) > 0 {
		result.Streaming = map[string]*Evidence{}
		for name, endpoint := range e.Targets.Streaming {
			endpoint.Name = name
			result.Streaming[name] = toEvidence(probe.Classify(ctx, client, endpoint))
		}
	}
	if options.SpeedTest && e.Targets.Speed != "" {
		speedURL, speedBytes := e.speedSample(options)
		speed := probe.Speed(ctx, client, speedURL, speedBytes)
		result.Speed = toEvidence(speed)
	}

	result.Status = summarize(result)
	result.DurationMS = time.Since(started).Milliseconds()
	return result
}

func retryListenerCleanup(cleanup func() error) error {
	return retryListenerCleanupWithSleep(cleanup, time.Sleep)
}

func retryListenerCleanupWithSleep(cleanup func() error, sleep func(time.Duration)) error {
	if cleanup == nil {
		return nil
	}
	if sleep == nil {
		sleep = time.Sleep
	}
	firstErr := cleanup()
	if firstErr != nil {
		// Run reports the first failure immediately. The background owner
		// retains cleanup ownership and continues retrying with exponential backoff
		// until success, ensuring resources are eventually released.
		go func(lastErr error) {
			delay := 250 * time.Millisecond
			const maxDelay = 5 * time.Minute
			attempt := 1
			for {
				sleep(delay)
				if err := cleanup(); err == nil {
					// Cleanup succeeded - ownership transferred, goroutine exits
					return
				} else {
					lastErr = err
				}
				// Exponential backoff with cap
				delay *= 2
				if delay > maxDelay {
					delay = maxDelay
				}
				// Log persistent failures periodically (every 10 attempts at max delay)
				if attempt%10 == 0 && delay == maxDelay {
					_, _ = fmt.Fprintf(
						os.Stderr,
						"check: listener cleanup still retrying after %d attempts (will continue): %v\n",
						attempt,
						lastErr,
					)
				}
				attempt++
			}
		}(firstErr)
	}
	return firstErr
}

// profileVerdict 按运行模式决定画像判定的缓存策略：
// 全量刷新强制刷新名单并绕过画像缓存；增量沿用窗口内缓存。
func (e *ListenerExecutor) profileVerdict(ctx context.Context, exitIP string, mode RunMode) TorVerdict {
	if refresher, ok := e.IPProfile.(IPProfileRefresher); ok {
		return refresher.ProfileForMode(ctx, exitIP, mode == RunModeFullRefresh)
	}
	return e.IPProfile.ProfileFor(ctx, exitIP)
}

// speedSample 把「单节点下载量」真正落到请求上。
//
// probe.Speed 会校验服务端声明长度与期望字节数一致，所以只改 expectedBytes
// 而不改 URL 会得到「样本长度不符」的 unknown——两处必须一起改。
func (e *ListenerExecutor) speedSample(options Options) (string, int) {
	if options.SpeedVolumeMB <= 0 {
		return e.Targets.Speed, e.Targets.SpeedBytes
	}
	bytes := SpeedVolumeBytes(options.SpeedVolumeMB)
	parsed, err := url.Parse(e.Targets.Speed)
	if err != nil {
		return e.Targets.Speed, bytes
	}
	query := parsed.Query()
	query.Set("bytes", strconv.Itoa(bytes))
	parsed.RawQuery = query.Encode()
	return parsed.String(), bytes
}

func toEvidence(value probe.Evidence) *Evidence {
	return &Evidence{
		Status:     string(value.Status),
		HTTPStatus: value.HTTPStatus,
		LatencyMS:  value.LatencyMS,
		Detail:     value.Detail,
		IP:         value.IP,
		Mbps:       value.Mbps,
	}
}

// summarize 只根据证据汇总节点状态。
//
// 严重度顺序：blocked > restricted > unknown > ok。
// 之前只要出口 IP 通就敢给 ok，把「AI 明确受限」「纯度拿不到证据」都吞掉了；
// 现在的规则是：任何一项探测没有拿到正面证据，整体就不能叫 ok。
func summarize(result NodeResult) string {
	if result.ExitIP == nil || result.ExitIP.Status != string(probe.StatusOK) {
		return "unknown"
	}
	worst := 0 // 0 ok, 1 unknown, 2 restricted, 3 blocked
	for _, group := range []map[string]*Evidence{result.AI, result.Streaming} {
		for _, item := range group {
			switch item.Status {
			case string(probe.StatusBlocked):
				if worst < 3 {
					worst = 3
				}
			case string(probe.StatusRestricted):
				if worst < 2 {
					worst = 2
				}
			case string(probe.StatusUnknown):
				if worst < 1 {
					worst = 1
				}
			}
		}
	}
	// 纯度是"有没有旁路泄漏"的关键证据：没测到就只能是 unknown。
	if result.Purity == nil {
		if worst < 1 {
			worst = 1
		}
	} else {
		switch result.Purity.Status {
		case string(probe.StatusBlocked):
			worst = 3
		case string(probe.StatusRestricted):
			if worst < 2 {
				worst = 2
			}
		case string(probe.StatusUnknown):
			if worst < 1 {
				worst = 1
			}
		}
	}
	// 测速是可选项：只有明确失败（unknown）才降级，未测不算失败。
	if result.Speed != nil && result.Speed.Status == string(probe.StatusUnknown) {
		if worst < 1 {
			worst = 1
		}
	}
	switch worst {
	case 3:
		return "blocked"
	case 2:
		return "restricted"
	case 1:
		return "unknown"
	}
	return "ok"
}

// HTTPClientFor 是给测试用的便捷入口：用端点直接造一个客户端。
func HTTPClientFor(endpoint Endpoint, timeout time.Duration) (*http.Client, error) {
	dialer, err := endpoint.Dialer(timeout)
	if err != nil {
		return nil, err
	}
	return probe.HTTPClient(dialer, timeout), nil
}
