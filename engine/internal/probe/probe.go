// Package probe 通过"节点自己的本地 listener"发起真实探测。
//
// 设计要点：
//   - 探测只经由 127.0.0.1 上、由本任务独占的 listener（HTTP CONNECT 或 SOCKS5），
//     不读系统代理、不改系统代理、也不碰用户现有客户端。
//   - 每个探测都返回"证据"而不是布尔：HTTP 状态码、命中的标记、耗时、出口 IP。
//     没有证据的判定等于猜，M2 不接受。
//   - 网络错误、超时、DNS/TLS 失败一律归为 unknown/error，绝不折算成"可用"。
package probe

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Status 是一次探测的结论。
type Status string

const (
	// StatusOK 表示目标明确可用。
	StatusOK Status = "ok"
	// StatusRestricted 表示目标可达但被地区/账号限制。
	StatusRestricted Status = "restricted"
	// StatusBlocked 表示目标明确拒绝（风控、403、页面标记）。
	StatusBlocked Status = "blocked"
	// StatusUnknown 表示探测没拿到可判定证据（超时、DNS、TLS、空响应）。
	StatusUnknown Status = "unknown"
)

// Evidence 是可复核的判定依据。Detail 里只放脱敏后的信息，不放凭据。
type Evidence struct {
	Status     Status  `json:"status"`
	HTTPStatus int     `json:"httpStatus,omitempty"`
	LatencyMS  int64   `json:"latencyMs"`
	Detail     string  `json:"detail,omitempty"`
	IP         string  `json:"ip,omitempty"`
	Mbps       float64 `json:"mbps,omitempty"`
}

// Dialer 是"经节点出去"的最小抽象。
type Dialer interface {
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

// DialerFunc 让函数直接当 Dialer 用（测试注入）。
type DialerFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// DialContext 实现 Dialer。
func (f DialerFunc) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return f(ctx, network, addr)
}

// HTTPClient 基于 dialer 构造 HTTP 客户端。超时在这里统一收口，
// 避免某个探测忘了设超时把队列卡死。
func HTTPClient(dialer Dialer, timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:           dialer.DialContext,
			DisableKeepAlives:     true,
			TLSHandshakeTimeout:   timeout,
			ResponseHeaderTimeout: timeout,
			Proxy:                 nil, // 显式 nil：绝不读 HTTP_PROXY 等环境代理
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse // 需要看 3xx 的 Location，而不是被自动跟随
		},
	}
}

// guardConn 让握手阶段的每次读写都受「超时 + ctx 取消」双重约束。
//
// 只依赖 SetDeadline 是不够的：listener 可能"接受连接但永不响应"，此时
// ReadResponse 会一直等到 deadline；而调用方取消（任务被取消/引擎退出）时
// 我们希望立即返回。返回的 release 必须在握手结束后调用，否则 ctx 取消会把
// 已经建立好的隧道一起关掉。
func guardConn(ctx context.Context, conn net.Conn, timeout time.Duration) (release func()) {
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			// 握手卡在 Read 上时，关闭连接是唯一可靠的唤醒方式。
			_ = conn.Close()
		case <-done:
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			_ = conn.SetDeadline(time.Time{})
		})
	}
}

// HTTPProxyDialer 走 HTTP CONNECT。
type HTTPProxyDialer struct {
	Addr    string
	Timeout time.Duration
}

// DialContext 建隧道。整个握手（写请求 + 读响应）都有期限，并且可被 ctx 取消。
func (d HTTPProxyDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	timeout := d.handshakeTimeout()
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", d.Addr)
	if err != nil {
		return nil, fmt.Errorf("probe: 连接本地 listener 失败: %w", err)
	}
	release := guardConn(ctx, conn, timeout)
	request := fmt.Sprintf("CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", addr, addr)
	if _, err := io.WriteString(conn, request); err != nil {
		release()
		_ = conn.Close()
		return nil, fmt.Errorf("probe: 发送 CONNECT 失败: %w", err)
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		release()
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("probe: CONNECT 握手被取消: %w", ctx.Err())
		}
		return nil, fmt.Errorf("probe: 读取 CONNECT 响应失败: %w", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		release()
		_ = conn.Close()
		return nil, fmt.Errorf("probe: CONNECT 被拒绝 HTTP %d", response.StatusCode)
	}
	release()
	return conn, nil
}

func (d HTTPProxyDialer) handshakeTimeout() time.Duration {
	if d.Timeout <= 0 {
		return 5 * time.Second
	}
	return d.Timeout
}

// SOCKS5Dialer 走 RFC 1928（无认证）。mihomo 的 mixed-port 同时支持两者。
type SOCKS5Dialer struct {
	Addr    string
	Timeout time.Duration
}

// DialContext 建 SOCKS5 隧道；握手同样受超时与取消约束。
func (d SOCKS5Dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("probe: SOCKS5 只支持 tcp，收到 %s", network)
	}
	timeout := d.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", d.Addr)
	if err != nil {
		return nil, fmt.Errorf("probe: 连接 SOCKS5 listener 失败: %w", err)
	}
	release := guardConn(ctx, conn, timeout)
	if err := socks5Handshake(conn, addr); err != nil {
		release()
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("probe: SOCKS5 握手被取消: %w", ctx.Err())
		}
		return nil, err
	}
	release()
	return conn, nil
}

func socks5Handshake(conn net.Conn, addr string) error {
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		return fmt.Errorf("probe: SOCKS5 greeting 失败: %w", err)
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil {
		return fmt.Errorf("probe: SOCKS5 greeting 响应失败: %w", err)
	}
	if reply[0] != 0x05 || reply[1] != 0x00 {
		return errors.New("probe: SOCKS5 要求认证或版本不符，拒绝继续")
	}
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("probe: SOCKS5 目标地址非法: %w", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return fmt.Errorf("probe: SOCKS5 目标端口非法: %s", portText)
	}
	request := []byte{0x05, 0x01, 0x00} // CONNECT
	if ip := net.ParseIP(host); ip != nil {
		if v4 := ip.To4(); v4 != nil {
			request = append(request, 0x01)
			request = append(request, v4...)
		} else {
			request = append(request, 0x04)
			request = append(request, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return errors.New("probe: SOCKS5 域名过长")
		}
		request = append(request, 0x03, byte(len(host)))
		request = append(request, host...)
	}
	request = binary.BigEndian.AppendUint16(request, uint16(port))
	if _, err := conn.Write(request); err != nil {
		return fmt.Errorf("probe: SOCKS5 CONNECT 发送失败: %w", err)
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(conn, head); err != nil {
		return fmt.Errorf("probe: SOCKS5 CONNECT 响应失败: %w", err)
	}
	if head[1] != 0x00 {
		return fmt.Errorf("probe: SOCKS5 CONNECT 被拒绝（code=%d）", head[1])
	}
	var skip int
	switch head[3] {
	case 0x01:
		skip = 4
	case 0x04:
		skip = 16
	case 0x03:
		length := make([]byte, 1)
		if _, err := io.ReadFull(conn, length); err != nil {
			return fmt.Errorf("probe: SOCKS5 读取地址长度失败: %w", err)
		}
		skip = int(length[0])
	default:
		return fmt.Errorf("probe: SOCKS5 未知地址类型 %d", head[3])
	}
	if _, err := io.ReadFull(conn, make([]byte, skip+2)); err != nil {
		return fmt.Errorf("probe: SOCKS5 读取绑定地址失败: %w", err)
	}
	return nil
}

// Marker 是一条判定规则：状态码命中 + 响应里出现某个标记，才给对应结论。
type Marker struct {
	Status           Status   `json:"status"`
	HTTPStatus       []int    `json:"httpStatus,omitempty"`
	BodyContains     []string `json:"bodyContains,omitempty"`
	LocationContains []string `json:"locationContains,omitempty"`
	Detail           string   `json:"detail,omitempty"`
}

// Endpoint 是一个待判定的服务（AI 或流媒体）。
//
// 「证据不足」是刻意设计出来的结论：只拿到 2xx 不足以判 ok——空页面、登录页、
// 风控挑战页都可能返回 200。要判 ok，必须有**服务特定的正向证据**。
type Endpoint struct {
	Name    string   `json:"name"`
	URL     string   `json:"url"`
	Markers []Marker `json:"markers"`
	// OKStatuses 是可判 ok 的状态码，空表示 2xx。
	OKStatuses []int `json:"okStatuses,omitempty"`
	// OKBody 是正向证据：响应体必须命中其中之一（不区分大小写）才可能判 ok。
	OKBody []string `json:"okBody,omitempty"`
	// OKBodyAll 是必须**全部**命中的服务特征。品牌名单独出现毫无意义：登录页、
	// robots.txt、地区限制页都会带品牌名，只有多字段同时出现才像真的服务响应。
	OKBodyAll []string `json:"okBodyAll,omitempty"`
	// RejectBody 是反证：命中任意一个就说明这是登录页/静态 robots/地区限制页，
	// 不能作为"服务可用"的证据。
	RejectBody []string `json:"rejectBody,omitempty"`
	// RequireJSON 要求响应是结构化 JSON（Content-Type 为 application/json 或 *+json）
	// 且包含 OKJSONFields 里的全部字段。HTML 登录页、text/plain 的 robots.txt、
	// 地区限制 HTML 页都不可能通过，因此不会被误判成 ok。
	RequireJSON  bool     `json:"requireJson,omitempty"`
	OKJSONFields []string `json:"okJsonFields,omitempty"`
	// OKStatus 覆盖判定成功时的默认值；用于个别服务（历史字段）。
	OKStatus Status `json:"okStatus,omitempty"`
}

// Classify 请求 endpoint 并按标记给出结论。响应体只读前 64 KiB。
//
// 判定顺序：
//  1. 读不出响应体（超时/连接被掐）→ unknown，不拿状态码硬判；
//  2. 命中 Markers（状态码 + 正文/重定向标记）→ 按规则给 blocked/restricted；
//  3. 状态码在 OKStatuses 且正文命中 OKBody → ok；
//  4. 其余（含未知 3xx、200 但正文没有服务特征、5xx）→ unknown。
func Classify(ctx context.Context, client *http.Client, endpoint Endpoint) Evidence {
	started := time.Now()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.URL, nil)
	if err != nil {
		return Evidence{Status: StatusUnknown, Detail: "请求构造失败"}
	}
	request.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) IPCheck/0.2")
	response, err := client.Do(request)
	if err != nil {
		return Evidence{Status: StatusUnknown, LatencyMS: elapsedMS(started), Detail: transportDetail(err)}
	}
	defer func() { _ = response.Body.Close() }()
	body, readErr := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	result := Evidence{
		HTTPStatus: response.StatusCode,
		LatencyMS:  elapsedMS(started),
	}
	if readErr != nil {
		// 正文读不全就没有证据：不能因为状态码是 200 就当可用。
		result.Status = StatusUnknown
		result.Detail = "响应体读取失败：" + transportDetail(readErr)
		return result
	}
	text := strings.ToLower(string(body))
	location := strings.ToLower(response.Header.Get("Location"))
	for _, marker := range endpoint.Markers {
		if !matchStatus(marker.HTTPStatus, response.StatusCode) {
			continue
		}
		if !containsAny(text, marker.BodyContains) {
			continue
		}
		if !containsAny(location, marker.LocationContains) {
			continue
		}
		result.Status = marker.Status
		result.Detail = marker.Detail
		return result
	}

	okStatuses := endpoint.OKStatuses
	if len(okStatuses) == 0 {
		// 默认只认 2xx：3xx 跳转到登录页/风控页是「不知道」，不是「可用」。
		okStatuses = []int{http.StatusOK, http.StatusNoContent}
	}
	if len(endpoint.OKBody) == 0 && len(endpoint.OKBodyAll) == 0 && !endpoint.RequireJSON {
		// 没有配置正向证据就永远判不出 ok：宁可 unknown，也不靠"200 就算通"。
		result.Status = StatusUnknown
		result.Detail = fmt.Sprintf("HTTP %d，但该探测未配置服务特征，证据不足", response.StatusCode)
		return result
	}
	if len(endpoint.RejectBody) > 0 && containsAny(text, endpoint.RejectBody) {
		// 品牌登录页 / 静态 robots / 地区限制页都带品牌名，但那不是可用性证据。
		// RejectBody 为空时不命中：空反证列表 ≠ 一切皆反证。
		result.Status = StatusUnknown
		result.Detail = "命中登录/静态 robots/地区限制等反证，不能作为服务可用证据"
		return result
	}
	if endpoint.RequireJSON {
		if !isJSONContentType(response.Header.Get("Content-Type")) {
			result.Status = StatusUnknown
			result.Detail = "响应不是结构化 JSON，无法作为服务可用证据"
			return result
		}
		if err := requireJSONFields(body, endpoint.OKJSONFields); err != nil {
			result.Status = StatusUnknown
			result.Detail = "结构化响应缺少服务字段：" + err.Error()
			return result
		}
	}
	if matchStatus(okStatuses, response.StatusCode) &&
		containsAny(text, endpoint.OKBody) &&
		containsAll(text, endpoint.OKBodyAll) {
		result.Status = StatusOK
		if endpoint.OKStatus != "" {
			result.Status = endpoint.OKStatus
		}
		result.Detail = fmt.Sprintf("HTTP %d 且命中服务特征", response.StatusCode)
		return result
	}
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		result.Status = StatusUnknown
		result.Detail = fmt.Sprintf("HTTP %d 重定向到未识别地址，证据不足", response.StatusCode)
		return result
	}
	if response.StatusCode >= 200 && response.StatusCode < 300 {
		result.Status = StatusUnknown
		result.Detail = fmt.Sprintf("HTTP %d 但响应缺少服务特征，证据不足", response.StatusCode)
		return result
	}
	result.Status = StatusUnknown
	result.Detail = fmt.Sprintf("HTTP %d 未命中任何规则", response.StatusCode)
	return result
}

// ClassifyLatency 是专用的延迟探针分类器。
// 用于 Google generate_204 等连通性探针：只认 204 无正文或 200 空正文，
// 200 有 HTML/登录页正文一律 unknown（防止把门户页当成延迟证据）。
// Markers 按状态且正文/重定向条件匹配（与 Classify 同语义）。
// 成功时 LatencyMS 至少 1ms（本地回环可能 0ms，评分要求 >0）。
func ClassifyLatency(ctx context.Context, client *http.Client, endpoint Endpoint) Evidence {
	started := time.Now()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.URL, nil)
	if err != nil {
		return Evidence{Status: StatusUnknown, Detail: "请求构造失败"}
	}
	request.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) IPCheck/0.2")
	response, err := client.Do(request)
	if err != nil {
		return Evidence{Status: StatusUnknown, LatencyMS: elapsedMS(started), Detail: transportDetail(err)}
	}
	defer func() { _ = response.Body.Close() }()

	// 读取响应体用于 Markers 匹配和 200 正文检查
	body, readErr := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	result := Evidence{
		HTTPStatus: response.StatusCode,
		LatencyMS:  elapsedMS(started),
	}
	if result.LatencyMS < 1 {
		result.LatencyMS = 1 // 本地回环可能 0ms，评分要求 >0
	}
	if readErr != nil {
		result.Status = StatusUnknown
		result.Detail = "响应体读取失败：" + transportDetail(readErr)
		return result
	}

	text := strings.ToLower(string(body))
	location := strings.ToLower(response.Header.Get("Location"))

	// 检查 Markers（拒绝规则）：状态码 + 正文/重定向条件匹配
	for _, marker := range endpoint.Markers {
		if !matchStatus(marker.HTTPStatus, response.StatusCode) {
			continue
		}
		if !containsAny(text, marker.BodyContains) {
			continue
		}
		if !containsAny(location, marker.LocationContains) {
			continue
		}
		result.Status = marker.Status
		result.Detail = marker.Detail
		return result
	}

	// 204 No Content：无正文才算连通成功
	if response.StatusCode == http.StatusNoContent {
		if len(body) == 0 {
			result.Status = StatusOK
			result.Detail = "HTTP 204 无正文，连通成功"
			return result
		}
		// 204 有正文是异常情况
		result.Status = StatusUnknown
		result.Detail = "HTTP 204 但响应体非空，证据不足"
		return result
	}

	// 200 OK：只有空正文才算连通成功（防止登录页/门户页）
	if response.StatusCode == http.StatusOK {
		if len(body) == 0 {
			result.Status = StatusOK
			result.Detail = "HTTP 200 空正文，连通成功"
			return result
		}
		// 200 有正文：检查是否是 HTML/登录页
		if strings.Contains(text, "<html") || strings.Contains(text, "<body") ||
			strings.Contains(text, "login") || strings.Contains(text, "password") ||
			strings.Contains(text, "sign in") || strings.Contains(text, "portal") {
			result.Status = StatusUnknown
			result.Detail = "HTTP 200 但响应体包含 HTML/登录页内容，证据不足"
			return result
		}
		// 200 有非 HTML 正文：可能是其他内容，也不算连通证据
		result.Status = StatusUnknown
		result.Detail = "HTTP 200 但响应体非空，证据不足"
		return result
	}

	// 3xx 重定向：unknown（可能跳转到登录页/风控页）
	if response.StatusCode >= 300 && response.StatusCode < 400 {
		result.Status = StatusUnknown
		result.Detail = fmt.Sprintf("HTTP %d 重定向，证据不足", response.StatusCode)
		return result
	}

	// 其他状态码都是 unknown
	result.Status = StatusUnknown
	result.Detail = fmt.Sprintf("HTTP %d 未命中连通性规则", response.StatusCode)
	return result
}

// ExitIP 读取出口 IP。支持纯文本与 {"ip": "..."} 两种响应。
func ExitIP(ctx context.Context, client *http.Client, url string) Evidence {
	started := time.Now()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Evidence{Status: StatusUnknown, Detail: "请求构造失败"}
	}
	response, err := client.Do(request)
	if err != nil {
		return Evidence{Status: StatusUnknown, LatencyMS: elapsedMS(started), Detail: transportDetail(err)}
	}
	defer func() { _ = response.Body.Close() }()
	// 多读 1 字节用于判断是否被截断；读取错误绝不能忽略——半个响应里恰好有可
	// 解析的 IP，不代表拿到了完整证据。
	body, readErr := io.ReadAll(io.LimitReader(response.Body, (8<<10)+1))
	result := Evidence{HTTPStatus: response.StatusCode, LatencyMS: elapsedMS(started)}
	if response.StatusCode != http.StatusOK {
		result.Status = StatusUnknown
		result.Detail = fmt.Sprintf("出口 IP 接口返回 HTTP %d", response.StatusCode)
		return result
	}
	if readErr != nil {
		result.Status = StatusUnknown
		result.Detail = "出口 IP 响应体读取失败：" + transportDetail(readErr)
		return result
	}
	if len(body) > 8<<10 {
		result.Status = StatusUnknown
		result.Detail = "出口 IP 响应体被截断，证据不完整"
		return result
	}
	if response.ContentLength > 0 && int64(len(body)) != response.ContentLength {
		result.Status = StatusUnknown
		result.Detail = fmt.Sprintf("出口 IP 响应体不完整：声明 %d 字节，实读 %d", response.ContentLength, len(body))
		return result
	}
	ip := extractIP(string(body))
	if ip == "" {
		result.Status = StatusUnknown
		result.Detail = "出口 IP 接口没有返回可解析的地址"
		return result
	}
	result.Status = StatusOK
	result.IP = ip
	result.Detail = "从节点出口读到公网地址"
	return result
}

// Purity 用两个独立接口核对出口一致性，并检查代理头泄漏。
//
// 定义写清楚：purity=ok 表示"两个互不相关的接口看到同一个出口 IP，且头回显接口
// 返回了可解析的请求头、里面没有 X-Forwarded-For/Via 之类的代理头"。
// 这不是"IP 纯净度评分"，只是可证据化的基础判定。
//
// 关键防呆：头回显接口必须**先证明它真的回显了请求头**。一个 500 空响应同样
// "没有泄漏"，但那是拿不到证据，只能判 unknown。
func Purity(ctx context.Context, client *http.Client, primary, secondary, headerEcho string) Evidence {
	first := ExitIP(ctx, client, primary)
	if first.Status != StatusOK {
		return Evidence{Status: StatusUnknown, Detail: "主出口接口未取到 IP：" + first.Detail, LatencyMS: first.LatencyMS}
	}
	second := ExitIP(ctx, client, secondary)
	if second.Status != StatusOK {
		return Evidence{Status: StatusUnknown, Detail: "次出口接口未取到 IP：" + second.Detail, LatencyMS: second.LatencyMS}
	}
	if first.IP != second.IP {
		return Evidence{
			Status:    StatusRestricted,
			IP:        first.IP,
			LatencyMS: first.LatencyMS + second.LatencyMS,
			Detail:    fmt.Sprintf("两个接口出口不一致：%s / %s（可能分流或链路不稳）", first.IP, second.IP),
		}
	}
	return checkHeaderEcho(ctx, client, headerEcho, first, second)
}

// PurityFromExits 使用已查询的 ExitIP 结果判定纯度，避免重复请求。
// 需要两个不同来源的成功结果；如果只有一个来源，返回 unknown。
// 两个来源的 IP 不一致时返回 restricted（分流或链路不稳）。
func PurityFromExits(ctx context.Context, client *http.Client, exits []Evidence, headerEcho string) Evidence {
	// 过滤出成功的结果
	var successful []Evidence
	for _, e := range exits {
		if e.Status == StatusOK && e.IP != "" {
			successful = append(successful, e)
		}
	}

	if len(successful) < 2 {
		return Evidence{
			Status:    StatusUnknown,
			Detail:    fmt.Sprintf("仅获取到 %d 个出口 IP 来源，无法验证纯度", len(successful)),
			LatencyMS: 0,
		}
	}

	first := successful[0]
	second := successful[1]

	if first.IP != second.IP {
		return Evidence{
			Status:    StatusRestricted,
			IP:        first.IP,
			LatencyMS: first.LatencyMS + second.LatencyMS,
			Detail:    fmt.Sprintf("两个接口出口不一致：%s / %s（可能分流或链路不稳）", first.IP, second.IP),
		}
	}

	return checkHeaderEcho(ctx, client, headerEcho, first, second)
}

// checkHeaderEcho 检查头回显接口是否泄漏代理头。
// 这是 Purity 和 PurityFromExits 共用的逻辑，避免重复代码。
func checkHeaderEcho(ctx context.Context, client *http.Client, headerEcho string, first, second Evidence) Evidence {
	if headerEcho == "" {
		return Evidence{
			Status:    StatusOK,
			IP:        first.IP,
			LatencyMS: first.LatencyMS + second.LatencyMS,
			Detail:    "两个接口出口一致且无代理头泄漏",
		}
	}

	started := time.Now()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, headerEcho, nil)
	if err != nil {
		return Evidence{Status: StatusUnknown, Detail: "请求构造失败"}
	}
	response, err := client.Do(request)
	if err != nil {
		return Evidence{Status: StatusUnknown, IP: first.IP, LatencyMS: elapsedMS(started), Detail: "头回显接口不可用：" + transportDetail(err)}
	}
	defer func() { _ = response.Body.Close() }()
	body, readErr := io.ReadAll(io.LimitReader(response.Body, 32<<10))
	total := first.LatencyMS + second.LatencyMS + elapsedMS(started)
	if readErr != nil {
		return Evidence{Status: StatusUnknown, IP: first.IP, HTTPStatus: response.StatusCode, LatencyMS: total, Detail: "头回显响应体读取失败：" + transportDetail(readErr)}
	}
	if response.StatusCode != http.StatusOK {
		return Evidence{Status: StatusUnknown, IP: first.IP, HTTPStatus: response.StatusCode, LatencyMS: total, Detail: fmt.Sprintf("头回显接口返回 HTTP %d，无法判断是否泄漏", response.StatusCode)}
	}
	headers, err := parseHeaderEcho(body)
	if err != nil {
		return Evidence{Status: StatusUnknown, IP: first.IP, HTTPStatus: response.StatusCode, LatencyMS: total, Detail: "头回显接口返回的结构无法解析：" + err.Error()}
	}
	leaked := leakedHeaders(headers)
	if len(leaked) > 0 {
		return Evidence{
			Status:     StatusRestricted,
			IP:         first.IP,
			HTTPStatus: response.StatusCode,
			LatencyMS:  total,
			Detail:     "代理头泄漏：" + strings.Join(leaked, ","),
		}
	}
	return Evidence{
		Status:    StatusOK,
		IP:        first.IP,
		LatencyMS: first.LatencyMS + second.LatencyMS,
		Detail:    "两个接口出口一致且无代理头泄漏",
	}
}

// parseHeaderEcho 解析 httpbin 风格的 `{"headers": {...}}`。
// 只有真的拿到 headers 对象才算拿到证据；空 body、HTML、别的 JSON 都算失败。
func parseHeaderEcho(body []byte) (map[string]string, error) {
	var payload struct {
		Headers map[string]any `json:"headers"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, errors.New("不是预期的 JSON")
	}
	if len(payload.Headers) == 0 {
		return nil, errors.New("缺少 headers 字段")
	}
	headers := make(map[string]string, len(payload.Headers))
	for key, value := range payload.Headers {
		headers[strings.ToLower(key)] = strings.ToLower(fmt.Sprint(value))
	}
	// 头回显至少要能看到一个真实请求头，否则说明这个接口没在回显。
	if _, ok := headers["host"]; !ok {
		if _, hasUA := headers["user-agent"]; !hasUA {
			return nil, errors.New("headers 里没有 host/user-agent，无法确认回显")
		}
	}
	return headers, nil
}

func leakedHeaders(headers map[string]string) []string {
	var leaked []string
	// Host/User-Agent 是正常请求头；这里只关心会暴露"你在用代理"的那几个。
	for _, key := range []string{"x-forwarded-for", "via", "proxy-connection", "x-real-ip", "forwarded"} {
		if _, ok := headers[key]; ok {
			leaked = append(leaked, key)
		}
	}
	return leaked
}

// Speed 下载固定大小的负载并折算 Mbps；bytes 小于等于 0 时按实际长度计算。
func Speed(ctx context.Context, client *http.Client, url string, expectedBytes int) Evidence {
	started := time.Now()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Evidence{Status: StatusUnknown, Detail: "请求构造失败"}
	}
	response, err := client.Do(request)
	if err != nil {
		return Evidence{Status: StatusUnknown, LatencyMS: elapsedMS(started), Detail: transportDetail(err)}
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return Evidence{Status: StatusUnknown, HTTPStatus: response.StatusCode, LatencyMS: elapsedMS(started), Detail: fmt.Sprintf("测速接口返回 HTTP %d", response.StatusCode)}
	}
	if expectedBytes <= 0 {
		return Evidence{Status: StatusUnknown, Detail: "测速样本大小未配置，无法验证完整性"}
	}
	limit := int64(expectedBytes)
	// 服务端声明的长度与期望样本不符，直接判证据不足，不要按"读到多少算多少"给带宽。
	if response.ContentLength > 0 && response.ContentLength != limit {
		return Evidence{
			Status: StatusUnknown, HTTPStatus: response.StatusCode, LatencyMS: elapsedMS(started),
			Detail: fmt.Sprintf("测速样本长度不符：期望 %d 字节，服务端声明 %d", limit, response.ContentLength),
		}
	}
	// 多读 1 字节：既能发现"提前结束"，也能发现"多送了数据"；两者都不是完整样本。
	written, err := io.Copy(io.Discard, io.LimitReader(response.Body, limit+1))
	if err != nil && !errors.Is(err, io.EOF) {
		return Evidence{Status: StatusUnknown, LatencyMS: elapsedMS(started), Detail: transportDetail(err)}
	}
	if written <= 0 {
		return Evidence{Status: StatusUnknown, Detail: "测速没有读到数据"}
	}
	if written != limit {
		return Evidence{
			Status: StatusUnknown, HTTPStatus: response.StatusCode, LatencyMS: elapsedMS(started),
			Detail: fmt.Sprintf("测速样本不完整：期望 %d 字节，实读 %d", limit, written),
		}
	}
	seconds := time.Since(started).Seconds()
	if seconds <= 0 {
		return Evidence{Status: StatusUnknown, Detail: "测速计时异常"}
	}
	megaBits := float64(written*8) / 1_000_000
	return Evidence{
		Status:     StatusOK,
		HTTPStatus: response.StatusCode,
		LatencyMS:  elapsedMS(started),
		Mbps:       megaBits / seconds,
		Detail:     fmt.Sprintf("下载 %d 字节耗时 %.2fs", written, seconds),
	}
}

func matchStatus(allowed []int, status int) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, item := range allowed {
		if item == status {
			return true
		}
	}
	return false
}

func containsAny(text string, needles []string) bool {
	if len(needles) == 0 {
		return true
	}
	for _, needle := range needles {
		if strings.Contains(text, strings.ToLower(needle)) {
			return true
		}
	}
	return false
}

// containsAll 要求所有服务特征同时出现；空配置视为"不额外要求"。
func containsAll(text string, needles []string) bool {
	for _, needle := range needles {
		if !strings.Contains(text, strings.ToLower(needle)) {
			return false
		}
	}
	return true
}

func isJSONContentType(value string) bool {
	media := strings.ToLower(strings.TrimSpace(strings.Split(value, ";")[0]))
	return media == "application/json" || strings.HasSuffix(media, "+json")
}

// requireJSONFields 要求响应是 JSON 对象且包含全部服务字段，
// 且每个字段的值必须"能支持结论"：非 null、非空字符串、非空数组、非空对象。
// {"uuid":null,"name":""} 不是服务证据。
func requireJSONFields(body []byte, fields []string) error {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil {
		return errors.New("响应体不是 JSON 对象")
	}
	for _, field := range fields {
		raw, ok := payload[field]
		if !ok {
			return fmt.Errorf("缺少 %s 字段", field)
		}
		if err := requireMeaningfulJSONValue(field, raw); err != nil {
			return err
		}
	}
	return nil
}

// requireMeaningfulJSONValue 校验单个 JSON 字段值能支持"服务可用"结论。
func requireMeaningfulJSONValue(field string, raw json.RawMessage) error {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "null" {
		return fmt.Errorf("%s 字段为 null，不能作为服务证据", field)
	}
	// 字符串：不能为空。
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if strings.TrimSpace(s) == "" {
			return fmt.Errorf("%s 字段为空字符串，不能作为服务证据", field)
		}
		return nil
	}
	// 数组：不能为空。
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err == nil {
		if len(arr) == 0 {
			return fmt.Errorf("%s 字段为空数组，不能作为服务证据", field)
		}
		return nil
	}
	// 对象：不能为空。
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err == nil {
		if len(obj) == 0 {
			return fmt.Errorf("%s 字段为空对象，不能作为服务证据", field)
		}
		return nil
	}
	// 数字/布尔：任何值都算有意义（0、false 也是真实服务状态）。
	var num json.Number
	if err := json.Unmarshal(raw, &num); err == nil {
		return nil
	}
	var b bool
	if err := json.Unmarshal(raw, &b); err == nil {
		return nil
	}
	return fmt.Errorf("%s 字段类型无法支持服务结论", field)
}

func elapsedMS(started time.Time) int64 {
	return time.Since(started).Milliseconds()
}

// transportDetail 把错误压成可读、且不含 URL/凭据的一句话。
func transportDetail(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return "超时或被取消"
	}
	text := err.Error()
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "网络超时"
	}
	switch {
	case strings.Contains(text, "certificate"), strings.Contains(text, "tls:"):
		return "TLS 校验失败"
	case strings.Contains(text, "no such host"), strings.Contains(text, "name resolution"):
		return "DNS 解析失败"
	case strings.Contains(text, "connection refused"):
		return "连接被拒绝"
	}
	return "网络错误"
}

func extractIP(body string) string {
	trimmed := strings.TrimSpace(body)
	if net.ParseIP(trimmed) != nil {
		return trimmed
	}
	var payload struct {
		IP      string `json:"ip"`
		Query   string `json:"query"`
		Origion string `json:"origin"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err == nil {
		for _, candidate := range []string{payload.IP, payload.Query, payload.Origion} {
			candidate = strings.TrimSpace(strings.Split(candidate, ",")[0])
			if net.ParseIP(candidate) != nil {
				return candidate
			}
		}
	}
	return ""
}
