package subscription

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// 阶段 A：统一订阅下载器（设计 §5 / §6）。
// URL 导入、手动刷新、定时刷新三路径共用本下载器与已保存请求配置。
// 默认 15 秒总期限、4 MiB 上限、TLS 正常校验、最多 3 次重定向、逐跳目标校验；
// Fake-IP 绝不直接拨号，仅经受限 DoH 校验后使用公网结果。

const (
	// DefaultDownloadTimeout 是订阅下载总期限（代理发现/DNS/连接/重定向/读取共享）。
	DefaultDownloadTimeout = 15 * time.Second
	// DefaultMaxDownloadBytes 是压缩传输体与解压后内容的上限（4 MiB）。
	DefaultMaxDownloadBytes = 4 << 20
	// maxDownloadRedirects 是最多重定向跳数（最多 4 次源站请求）。
	maxDownloadRedirects = 3
)

// DownloadError 是下载失败的可判定错误：Code 供接口映射，Message 为人话。
// Message 永不包含订阅路径、token、节点密码、代理认证信息或原始配置正文。
type DownloadError struct {
	Code       string
	Message    string
	HTTPStatus int // 仅 SUB_FETCH_STATUS 时携带真实状态码
}

func (e *DownloadError) Error() string { return e.Message }

// 错误码（设计 §8）；调用方（api 层）据此映射 HTTP 响应。
const (
	CodeTargetBlocked      = "SUB_TARGET_BLOCKED"
	CodeDNSVerifyFailed    = "SUB_DNS_VERIFY_FAILED"
	CodeProxyUnavailable   = "SUB_PROXY_UNAVAILABLE"
	CodeProxyAuthRequired  = "SUB_PROXY_AUTH_REQUIRED"
	CodeProxyUnsupported   = "SUB_PROXY_UNSUPPORTED"
	CodeCapabilityMissing  = "SUB_NETWORK_CAPABILITY_UNAVAILABLE"
	CodeTLSFailed          = "SUB_TLS_FAILED"
	CodeFetchTimeout       = "SUB_FETCH_TIMEOUT"
	CodeFetchStatus        = "SUB_FETCH_STATUS"
	CodeContentUnsupported = "SUB_CONTENT_UNSUPPORTED"
	CodeFetchFailed        = "FETCH_FAILED"
	codeProxyConnectFailed = "proxy_connect_failed" // 内部信号：仅连接层失败可切换候选
)

// ProxyKind 是系统代理解析返回的候选类型。
type ProxyKind string

const (
	ProxyDirect ProxyKind = "DIRECT"
	ProxyHTTP   ProxyKind = "HTTP"
	ProxyHTTPS  ProxyKind = "HTTPS"
	ProxySOCKS5 ProxyKind = "SOCKS5"
)

// ProxyCandidate 是一个代理候选（PAC 顺序由解析方给出）。
// Host/Port 为代理端点；RequiresAuth 表示端点要求认证——本阶段不支持
// 交互认证，遇到即报 SUB_PROXY_AUTH_REQUIRED，不能误作匿名请求。
type ProxyCandidate struct {
	Kind         ProxyKind `json:"kind"`
	Host         string    `json:"host,omitempty"`
	Port         int       `json:"port,omitempty"`
	RequiresAuth bool      `json:"requiresAuth,omitempty"`
}

// ProxyResolver 是系统代理解析能力通道的调用接口（Electron 侧实现）。
// 只返回代理解析结果，不传输订阅正文，不提供通用网络转发。
type ProxyResolver func(ctx context.Context, target *url.URL) ([]ProxyCandidate, error)

// Diagnostics 是一次下载的脱敏诊断（设计 §8：只含连接方式/DNS 处理类型/
// 返回格式/状态码/耗时，不含完整 URL、原始正文或节点参数）。
type Diagnostics struct {
	NetworkMode   string `json:"networkMode"`
	Profile       string `json:"profile"`
	ProxyUsed     string `json:"proxyUsed,omitempty"` // 候选类型（direct/http/https/socks5），不含端点认证
	DNSResolution string `json:"dnsResolution"`       // direct | fake-ip-doh | system-proxy
	HTTPStatus    int    `json:"httpStatus,omitempty"`
	ContentType   string `json:"contentType,omitempty"` // 仅诊断参考，不单独否决正文
	ElapsedMS     int64  `json:"elapsedMs"`
}

// Downloader 是统一下载器。零值不可用：必须经 NewDownloader 构造。
type Downloader struct {
	Version          string
	Timeout          time.Duration
	MaxBytes         int64
	PrivateAllowlist []string
	ResolveProxy     ProxyResolver // nil = 无系统代理解析能力（外部引擎/测试模式）
	DoH              *DoHVerifier  // nil 时 fake-ip 无法校验 → 拒绝，不拨号

	// InjectedClient 仅供测试/取证夹具：非 nil 时直接用它发请求（跳过代理
	// 发现与 DNS 守卫，与历史 SubscriptionClient 注入语义一致）。生产恒为 nil。
	InjectedClient *http.Client

	// 测试注入点：本机解析（合成 DNS 夹具）与拨号观测。
	lookupIP func(ctx context.Context, host string) ([]net.IP, error)
	// dialObserved 仅供回归测试记录每次实际拨号地址（host:port），
	// 用于断言「fake-ip 从未被拨号、直连绑定的是校验后的公网 IP」。生产为 nil。
	dialObserved func(addr string)
	// dialOverride 仅供回归测试替换真实拨号（net.Pipe 假连接）：让「校验出的
	// 真实公网 IP」可以被断言而不真正出网。生产为 nil（真实拨号）。
	dialOverride func(ctx context.Context, network, addr string) (net.Conn, error)
	now          func() time.Time
}

// NewDownloader 构造生产下载器。
func NewDownloader(version string, allowlist []string, resolver ProxyResolver) *Downloader {
	return &Downloader{
		Version:          version,
		Timeout:          DefaultDownloadTimeout,
		MaxBytes:         DefaultMaxDownloadBytes,
		PrivateAllowlist: allowlist,
		ResolveProxy:     resolver,
		DoH:              NewDoHVerifier(),
		now:              time.Now,
	}
}

func (d *Downloader) timeout() time.Duration {
	if d.Timeout > 0 {
		return d.Timeout
	}
	return DefaultDownloadTimeout
}

func (d *Downloader) maxBytes() int64 {
	if d.MaxBytes > 0 {
		return d.MaxBytes
	}
	return DefaultMaxDownloadBytes
}

func (d *Downloader) lookup(ctx context.Context, host string) ([]net.IP, error) {
	if d.lookupIP != nil {
		return d.lookupIP(ctx, host)
	}
	addresses, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	ips := make([]net.IP, 0, len(addresses))
	for _, item := range addresses {
		ips = append(ips, item.IP)
	}
	return ips, nil
}

// Fetch 按已保存请求配置抓取订阅。三路径（导入/手动刷新/定时刷新）唯一入口。
func (d *Downloader) Fetch(ctx context.Context, target *url.URL, profile RequestProfile) ([]byte, *Diagnostics, error) {
	started := d.now()
	profile, err := profile.Normalize()
	if err != nil {
		return nil, nil, &DownloadError{Code: CodeFetchFailed, Message: err.Error()}
	}
	diag := &Diagnostics{NetworkMode: string(profile.NetworkMode), Profile: string(profile.Profile), DNSResolution: "direct"}

	ctx, cancel := context.WithTimeout(ctx, d.timeout())
	defer cancel()

	var body []byte
	// 测试/取证夹具：注入客户端完整替代传输（历史 SubscriptionClient 语义），
	// system/direct 都直接走夹具，不再要求代理解析能力。
	if d.InjectedClient != nil {
		body, err = d.fetchOnce(ctx, target, profile, ProxyCandidate{Kind: ProxyDirect}, diag)
	} else {
		switch profile.NetworkMode {
		case NetworkDirect:
			// direct：跳过应用层代理发现，走受控直连（公网 IP 绑定 + 原始 Host/SNI）。
			body, err = d.fetchWithCandidates(ctx, target, profile, []ProxyCandidate{{Kind: ProxyDirect}}, diag)
		case NetworkSystem:
			if d.ResolveProxy == nil {
				// 无桥接能力：显式不可用，绝不静默降级成直连来掩盖开发与产品差异。
				return nil, nil, &DownloadError{Code: CodeCapabilityMissing,
					Message: "系统代理解析服务不可用：当前引擎未接入系统代理解析通道；可在订阅设置中改为「直连」后重试"}
			}
			candidates, resolveErr := d.ResolveProxy(ctx, target)
			if resolveErr != nil {
				return nil, nil, &DownloadError{Code: CodeCapabilityMissing, Message: "系统代理解析失败，请稍后重试或改用「直连」模式"}
			}
			body, err = d.fetchWithCandidates(ctx, target, profile, candidates, diag)
		}
	}
	if diag != nil {
		diag.ElapsedMS = d.now().Sub(started).Milliseconds()
	}
	if err != nil {
		return nil, diag, err
	}
	return body, diag, nil
}

// fetchWithCandidates 按 PAC 候选顺序尝试；仅连接层失败可切换下一个候选。
// HTTP 401/403/429、证书失败、策略拒绝、解析失败不触发切换线路。
// 只有列表明确含 DIRECT 才允许直连——DIRECT 候选本身就是显式声明。
func (d *Downloader) fetchWithCandidates(ctx context.Context, target *url.URL, profile RequestProfile, candidates []ProxyCandidate, diag *Diagnostics) ([]byte, error) {
	if len(candidates) == 0 {
		return nil, &DownloadError{Code: CodeProxyUnavailable, Message: "系统代理未返回可用候选"}
	}
	var lastErr error
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			break
		}
		body, err := d.fetchOnce(ctx, target, profile, candidate, diag)
		if err == nil {
			return body, nil
		}
		lastErr = err
		// 仅连接层失败（代理连不上/被重置）才允许尝试下一个候选；
		// 业务/策略/证书/超时错误立即终止，不切换线路。
		var de *DownloadError
		if !errors.As(err, &de) || de.Code != codeProxyConnectFailed {
			return nil, err
		}
	}
	if lastErr == nil {
		lastErr = &DownloadError{Code: CodeProxyUnavailable, Message: "系统代理无法连接"}
	}
	// 所有候选都在连接层失败：映射为 SUB_PROXY_UNAVAILABLE。
	var de *DownloadError
	if errors.As(lastErr, &de) && de.Code == codeProxyConnectFailed {
		return nil, &DownloadError{Code: CodeProxyUnavailable, Message: "系统代理无法连接"}
	}
	return nil, lastErr
}

// fetchOnce 用单个候选执行一次完整请求（含重定向链）。
func (d *Downloader) fetchOnce(ctx context.Context, target *url.URL, profile RequestProfile, candidate ProxyCandidate, diag *Diagnostics) ([]byte, error) {
	// 测试夹具客户端：完整替代传输构造（保留历史注入语义与时序回归能力）。
	if d.InjectedClient != nil {
		return d.fetchWithInjectedClient(ctx, target, profile, diag)
	}
	if candidate.Kind != ProxyDirect {
		if candidate.RequiresAuth {
			return nil, &DownloadError{Code: CodeProxyAuthRequired, Message: "系统代理需要认证，当前版本不支持交互式代理认证"}
		}
		switch candidate.Kind {
		case ProxyHTTP, ProxyHTTPS, ProxySOCKS5:
		default:
			// SOCKS4 与其他类型：明确不支持，不能误作 SOCKS5。
			return nil, &DownloadError{Code: CodeProxyUnsupported, Message: "当前代理类型尚不支持（仅支持 DIRECT / HTTP / HTTPS / SOCKS5）"}
		}
		if strings.TrimSpace(candidate.Host) == "" || candidate.Port <= 0 || candidate.Port > 65535 {
			return nil, &DownloadError{Code: CodeProxyUnsupported, Message: "系统代理端点无效"}
		}
	}

	transport, err := d.buildTransport(candidate, diag)
	if err != nil {
		return nil, err
	}
	// 阶段 A 返工（Qoder 阻断项 1）：代理路径的逐跳 DNS/fake-IP 预检——
	// 每一跳（首跳 + 重定向）解析目标域名并按**解析答案**分类拒绝
	// 私网/回环/保留/混合/fake-IP；fake-ip 只经 DoH 校验公网后放行，
	// 且代理路径继续把原始主机名交给代理（不绑定 IP，保留其域名规则）。
	proxyHops := candidate.Kind != ProxyDirect
	if proxyHops {
		if err := d.preflightTarget(ctx, target, true); err != nil {
			return nil, err
		}
	}
	client := &http.Client{
		Timeout:   d.timeout(),
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			// via 含初始请求：长度 = 已发生的跳数。len(via) > 3 时即将发生
			// 第 4 次跳转——「最多跟随 3 次重定向 = 最多 4 次源站请求」。
			// 超跳沿用 FETCH_FAILED：前端已把它当确定性失败处理，新增可区分
			// 错误码需要同步契约与界面文案，不在本次返工范围内（故也不保留
			// 无人使用的 redirect_exceeded 常量）。
			if len(via) > maxDownloadRedirects {
				return &DownloadError{Code: CodeFetchFailed, Message: "订阅地址重定向超过 3 跳，已中止"}
			}
			// HTTPS 降级到 HTTP 默认拒绝（设计 §5.4）。
			previous := via[len(via)-1].URL
			if err := redirectDowngradeError(previous, req.URL); err != nil {
				return err
			}
			// 跨主机不转发 Authorization / Cookie / 代理认证（设计 §5.4）。
			stripSensitiveHeadersOnHostChange(previous, req)
			// 每一跳重新校验 URL 与目标（userinfo / 私网字面量 / localhost）。
			if err := d.validateHopTarget(req.URL); err != nil {
				return err
			}
			// 重定向跳同样做代理路径 DNS/fake-IP 预检（按解析答案拒绝）。
			if proxyHops {
				if err := d.preflightTarget(ctx, req.URL, true); err != nil {
					return err
				}
			}
			return nil
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, &DownloadError{Code: CodeFetchFailed, Message: "订阅地址无法构造请求"}
	}
	req.Header.Set("User-Agent", profile.UserAgent(d.Version))
	req.Header.Set("Accept", "text/plain, */*")
	// 手动处理压缩（有界解码）：禁用 transport 自动解压，压缩体与解压后都受限。
	req.Header.Set("Accept-Encoding", "gzip")

	resp, err := client.Do(req)
	if err != nil {
		return nil, d.classifyTransportError(ctx, err)
	}
	defer resp.Body.Close()
	if diag != nil {
		diag.HTTPStatus = resp.StatusCode
		if contentType := resp.Header.Get("Content-Type"); contentType != "" {
			diag.ContentType = contentType
		}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &DownloadError{Code: CodeFetchStatus, HTTPStatus: resp.StatusCode,
			Message: fmt.Sprintf("订阅服务器返回 HTTP %d", resp.StatusCode)}
	}
	return d.readBoundedBody(resp)
}

// fetchWithInjectedClient 用注入的测试客户端发请求：UA 仍按已保存配置计算，
// 超时/TLS/重定向错误分类与生产路径一致；重定向跳数与逐跳校验沿用夹具 client 自身配置。
func (d *Downloader) fetchWithInjectedClient(ctx context.Context, target *url.URL, profile RequestProfile, diag *Diagnostics) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, &DownloadError{Code: CodeFetchFailed, Message: "订阅地址无法构造请求"}
	}
	req.Header.Set("User-Agent", profile.UserAgent(d.Version))
	req.Header.Set("Accept", "text/plain, */*")
	resp, err := d.InjectedClient.Do(req)
	if err != nil {
		return nil, d.classifyTransportError(ctx, err)
	}
	defer resp.Body.Close()
	if diag != nil {
		diag.HTTPStatus = resp.StatusCode
		if contentType := resp.Header.Get("Content-Type"); contentType != "" {
			diag.ContentType = contentType
		}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &DownloadError{Code: CodeFetchStatus, HTTPStatus: resp.StatusCode,
			Message: fmt.Sprintf("订阅服务器返回 HTTP %d", resp.StatusCode)}
	}
	return d.readBoundedBody(resp)
}

// redirectDowngradeError 在重定向从 HTTPS 降到 HTTP 时返回拒绝错误。
func redirectDowngradeError(previous, next *url.URL) error {
	if previous != nil && previous.Scheme == "https" && next != nil && next.Scheme == "http" {
		return &DownloadError{Code: CodeFetchFailed, Message: "订阅重定向从 HTTPS 降级到 HTTP，已按安全策略拒绝"}
	}
	return nil
}

// stripSensitiveHeadersOnHostChange 在重定向跨主机时剥离 Authorization /
// Cookie / Proxy-Authorization：原 token 不自动拼到新目标（设计 §5.4）。
func stripSensitiveHeadersOnHostChange(previous *url.URL, next *http.Request) {
	if previous == nil || next == nil {
		return
	}
	if strings.EqualFold(previous.Hostname(), next.URL.Hostname()) {
		return
	}
	next.Header.Del("Authorization")
	next.Header.Del("Cookie")
	next.Header.Del("Proxy-Authorization")
}

// preflightTarget 是代理路径的逐跳 DNS/fake-IP 预检（Qoder 阻断项 1）：
// 目标为域名时按**本机解析答案**分类——私网/混合拒绝、fake-ip 只经 DoH 校验
// 公网后放行、本机 DNS 失败且已有代理候选时改走 DoH 再决定（设计 §5.3 表）。
// 预检通过后**保留原始主机名**给代理（不绑定 IP——代理路径信任边界）。
func (d *Downloader) preflightTarget(ctx context.Context, target *url.URL, hasProxyCandidate bool) error {
	host := target.Hostname()
	if d.hostAllowed(host) {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil {
		// IP 字面量已在 validateHopTarget 校验；fake-ip 字面量在此拒绝。
		if IsForbiddenTargetIP(ip) {
			return &DownloadError{Code: CodeTargetBlocked, Message: "订阅地址（或其重定向目标）指向禁止访问的地址，已按安全策略拒绝"}
		}
		return nil
	}
	ips, lookupErr := d.lookup(ctx, host)
	if lookupErr != nil {
		// 本机 DNS 失败且已有代理候选：独立 DoH 校验后再决定（设计 §5.3）。
		if hasProxyCandidate && d.DoH != nil {
			if _, verifyErr := d.DoH.Verify(ctx, host); verifyErr != nil {
				return &DownloadError{Code: CodeDNSVerifyFailed, Message: "本机域名解析失败，且无法完成公网目标校验"}
			}
			return nil
		}
		return &DownloadError{Code: CodeFetchFailed, Message: "订阅地址主机解析失败"}
	}
	class, _ := classifyResolvedIPs(ips)
	switch class {
	case resolutionPrivate, resolutionMixed:
		return &DownloadError{Code: CodeTargetBlocked, Message: "订阅地址解析到私网/回环/保留地址或混合答案，已按安全策略拒绝"}
	case resolutionFakeIP:
		// fake-ip 只经受限 DoH 校验公网后放行（代理收到的是原始主机名）。
		if d.DoH == nil {
			return &DownloadError{Code: CodeDNSVerifyFailed, Message: "检测到代理虚拟 DNS，但无法完成公网目标校验"}
		}
		if _, verifyErr := d.DoH.Verify(ctx, host); verifyErr != nil {
			return &DownloadError{Code: CodeDNSVerifyFailed, Message: "检测到代理虚拟 DNS，但无法完成公网目标校验"}
		}
	}
	return nil
}

// buildTransport 按候选构建传输；代理路径保留原始域名交给代理（设计信任边界），
// direct 路径走「解析校验 + 公网 IP 绑定 + 原始 Host/SNI」。
func (d *Downloader) buildTransport(candidate ProxyCandidate, diag *Diagnostics) (*http.Transport, error) {
	base := &http.Transport{
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 10 * time.Second,
		DisableCompression:  true, // 手动有界解码
	}
	if candidate.Kind == ProxyDirect {
		base.Proxy = nil // 直连不走系统/环境代理
		base.DialContext = d.guardedDial
		if diag != nil {
			diag.ProxyUsed = "direct"
		}
		return base, nil
	}

	// 代理端点本身允许回环/私网（仅限系统明确配置的代理连接，不复用成订阅目标白名单）。
	proxyDial := func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(candidate.Host, strconv.Itoa(candidate.Port)))
	}
	if diag != nil {
		diag.ProxyUsed = strings.ToLower(string(candidate.Kind))
		diag.DNSResolution = "system-proxy"
	}
	switch candidate.Kind {
	case ProxyHTTP, ProxyHTTPS:
		scheme := "http"
		if candidate.Kind == ProxyHTTPS {
			scheme = "https"
		}
		proxyURL := &url.URL{Scheme: scheme, Host: net.JoinHostPort(candidate.Host, strconv.Itoa(candidate.Port))}
		base.Proxy = http.ProxyURL(proxyURL)
		base.DialContext = proxyDial
		return base, nil
	case ProxySOCKS5:
		base.Proxy = nil
		base.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			return d.dialSOCKS5(ctx, candidate, addr)
		}
		return base, nil
	}
	return nil, &DownloadError{Code: CodeProxyUnsupported, Message: "当前代理类型尚不支持"}
}

// guardedDial 是直连路径的逐跳守卫（含重定向）：
// 白名单照常；IP 字面量校验；域名本机解析后分类——fake-ip 转受限 DoH 校验，
// 私网/混合拒绝；最终直连已校验公网 IP（消除解析与拨号之间的 rebinding 窗口），
// TLS 仍验证原始主机名（transport 自动以请求域名为 ServerName）。
func (d *Downloader) guardedDial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, &DownloadError{Code: CodeTargetBlocked, Message: "订阅地址目标无效"}
	}
	if d.hostAllowed(host) {
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	if ip := net.ParseIP(host); ip != nil {
		if IsForbiddenTargetIP(ip) {
			return nil, &DownloadError{Code: CodeTargetBlocked, Message: "订阅地址（或其重定向目标）指向禁止访问的地址，已按安全策略拒绝"}
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	ips, err := d.lookup(ctx, host)
	if err != nil {
		return nil, &DownloadError{Code: CodeFetchFailed, Message: "订阅地址主机解析失败"}
	}
	class, public := classifyResolvedIPs(ips)
	switch class {
	case resolutionMixed, resolutionPrivate:
		return nil, &DownloadError{Code: CodeTargetBlocked, Message: "订阅地址解析到私网/回环/保留地址或混合答案，已按安全策略拒绝"}
	case resolutionFakeIP:
		// Fake-IP：绝不直接拨号；仅经受限 DoH 校验后使用公网结果。
		if d.DoH == nil {
			return nil, &DownloadError{Code: CodeDNSVerifyFailed, Message: "检测到代理虚拟 DNS，但无法完成公网目标校验"}
		}
		verified, verifyErr := d.DoH.Verify(ctx, host)
		if verifyErr != nil {
			return nil, &DownloadError{Code: CodeDNSVerifyFailed, Message: "检测到代理虚拟 DNS，但无法完成公网目标校验"}
		}
		public = verified
	}
	if len(public) == 0 {
		return nil, &DownloadError{Code: CodeFetchFailed, Message: "订阅地址主机没有可用公网地址"}
	}
	for _, ip := range public {
		target := net.JoinHostPort(ip.String(), port)
		if d.dialObserved != nil {
			d.dialObserved(target)
		}
		var conn net.Conn
		var dialErr error
		if d.dialOverride != nil {
			conn, dialErr = d.dialOverride(ctx, network, target)
		} else {
			conn, dialErr = (&net.Dialer{}).DialContext(ctx, network, target)
		}
		if dialErr == nil {
			return conn, nil
		}
	}
	return nil, &DownloadError{Code: CodeFetchFailed, Message: "拉取订阅失败：网络不可达或地址无效"}
}

// validateHopTarget 是每一跳的 URL 级预检（代理路径也执行）：
// scheme 仅 http/https、拒绝内嵌 userinfo、拒绝私网/回环/保留 IP 字面量与 localhost。
func (d *Downloader) validateHopTarget(target *url.URL) error {
	if target.Scheme != "http" && target.Scheme != "https" {
		return &DownloadError{Code: CodeTargetBlocked, Message: "订阅地址只支持 http/https"}
	}
	if target.User != nil {
		return &DownloadError{Code: CodeTargetBlocked, Message: "订阅地址不能包含内嵌凭据"}
	}
	host := target.Hostname()
	if d.hostAllowed(host) {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil {
		if IsForbiddenTargetIP(ip) {
			return &DownloadError{Code: CodeTargetBlocked, Message: "订阅地址（或其重定向目标）指向禁止访问的地址，已按安全策略拒绝"}
		}
		return nil
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return &DownloadError{Code: CodeTargetBlocked, Message: "订阅地址（或其重定向目标）指向内网/回环地址，已按安全策略拒绝"}
	}
	return nil
}

// hostAllowed 精确匹配白名单主机名（大小写不敏感、去尾部点、不带端口）。
// 白名单仅用于测试/取证夹具；生产默认为空，fake-ip 段永远不在白名单内。
func (d *Downloader) hostAllowed(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, allowed := range d.PrivateAllowlist {
		if strings.ToLower(strings.TrimSpace(allowed)) == host {
			return true
		}
	}
	return false
}

// readBoundedBody 有界读取：压缩传输体与解压后内容均限 4 MiB；
// gzip/zlib 最多处理一个内容编码层，取消立即关闭连接及读取。
func (d *Downloader) readBoundedBody(resp *http.Response) ([]byte, error) {
	limit := d.maxBytes()
	encoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	switch encoding {
	case "", "identity":
		body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil {
			return nil, &DownloadError{Code: CodeFetchFailed, Message: "读取订阅内容失败"}
		}
		if int64(len(body)) > limit {
			return nil, &DownloadError{Code: CodeFetchFailed, Message: "订阅内容超过 4 MiB 上限"}
		}
		return body, nil
	case "gzip", "x-gzip", "deflate":
		// 先读压缩体（≤4 MiB），再有界解压（≤4 MiB）；不级联解码第二层。
		compressed, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil {
			return nil, &DownloadError{Code: CodeFetchFailed, Message: "读取订阅内容失败"}
		}
		if int64(len(compressed)) > limit {
			return nil, &DownloadError{Code: CodeFetchFailed, Message: "订阅内容超过 4 MiB 上限"}
		}
		var reader io.ReadCloser
		if encoding == "deflate" {
			reader, err = zlib.NewReader(bytes.NewReader(compressed))
		} else {
			reader, err = gzip.NewReader(bytes.NewReader(compressed))
		}
		if err != nil {
			return nil, &DownloadError{Code: CodeContentUnsupported, Message: "订阅压缩内容无法解码"}
		}
		defer reader.Close()
		body, err := io.ReadAll(io.LimitReader(reader, limit+1))
		if err != nil {
			return nil, &DownloadError{Code: CodeFetchFailed, Message: "读取订阅内容失败"}
		}
		if int64(len(body)) > limit {
			return nil, &DownloadError{Code: CodeFetchFailed, Message: "订阅内容解压后超过 4 MiB 上限"}
		}
		return body, nil
	default:
		// 其他编码（br 等）本阶段不支持：如实报告，不当作可解析正文。
		return nil, &DownloadError{Code: CodeContentUnsupported, Message: "订阅响应使用了不支持的内容编码"}
	}
}

// classifyTransportError 把请求/传输错误映射为可判定错误码。
func (d *Downloader) classifyTransportError(ctx context.Context, err error) error {
	var de *DownloadError
	if errors.As(err, &de) {
		return de
	}
	// 代理连接失败（dial 代理端点失败/被重置）才允许 PAC 切换候选。
	if isProxyConnectFailure(err) {
		return &DownloadError{Code: codeProxyConnectFailed, Message: "系统代理无法连接"}
	}
	// TLS 证书失败单独分类（设计 §8：SUB_TLS_FAILED）。
	var hostnameErr x509.HostnameError
	var unknownAuthority x509.UnknownAuthorityError
	var certInvalid x509.CertificateInvalidError
	var verifyErr *tls.CertificateVerificationError
	if errors.As(err, &hostnameErr) || errors.As(err, &unknownAuthority) ||
		errors.As(err, &certInvalid) || errors.As(err, &verifyErr) ||
		strings.Contains(err.Error(), "certificate") {
		return &DownloadError{Code: CodeTLSFailed, Message: "订阅服务器证书校验失败"}
	}
	// 超时：reqCtx 到期或 transport 层超时信号（独立计时器，两类都认）。
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || isTimeoutError(err) {
		return &DownloadError{Code: CodeFetchTimeout,
			Message: fmt.Sprintf("等待 %s 后超时，订阅源没有响应", d.timeout())}
	}
	return &DownloadError{Code: CodeFetchFailed, Message: "拉取订阅失败：网络不可达或地址无效"}
}

// isProxyConnectFailure 识别连接层失败（连接拒绝/重置/EOF）；
// TLS/证书/策略/HTTP 状态类错误不在此列，不触发候选切换。
func isProxyConnectFailure(err error) bool {
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return true
	}
	message := err.Error()
	return strings.Contains(message, "connection refused") ||
		strings.Contains(message, "connection reset") ||
		strings.Contains(message, "proxyconnect")
}

// isTimeoutError 判断错误链是否携带超时信号（与 api 层口径一致）。
func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// dialSOCKS5 执行最小 SOCKS5 CONNECT（仅无认证；需要认证的端点在 fetchOnce 已拒绝）。
// 保留原始域名（ATYP=DOMAIN），交给代理远端解析——系统代理信任边界（设计 §5.3）。
func (d *Downloader) dialSOCKS5(ctx context.Context, candidate ProxyCandidate, addr string) (net.Conn, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(candidate.Host, strconv.Itoa(candidate.Port)))
	if err != nil {
		return nil, &DownloadError{Code: codeProxyConnectFailed, Message: "系统代理无法连接"}
	}
	// 握手与读写都受下载总期限约束。
	_ = conn.SetDeadline(time.Now().Add(d.timeout()))
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	// greeting：VER=5, NMETHODS=1, METHODS=[0x00 无认证]
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		_ = conn.Close()
		return nil, &DownloadError{Code: codeProxyConnectFailed, Message: "系统代理无法连接"}
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil || reply[0] != 0x05 {
		_ = conn.Close()
		return nil, &DownloadError{Code: codeProxyConnectFailed, Message: "系统代理无法连接"}
	}
	if reply[1] != 0x00 {
		_ = conn.Close()
		return nil, &DownloadError{Code: CodeProxyAuthRequired, Message: "系统代理需要认证，当前版本不支持交互式代理认证"}
	}
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		_ = conn.Close()
		return nil, &DownloadError{Code: CodeFetchFailed, Message: "订阅地址目标无效"}
	}
	port, _ := strconv.Atoi(portText)
	request := []byte{0x05, 0x01, 0x00} // CONNECT, RSV
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			request = append(request, 0x01)
			request = append(request, ip4...)
		} else {
			request = append(request, 0x04)
			request = append(request, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			_ = conn.Close()
			return nil, &DownloadError{Code: CodeFetchFailed, Message: "订阅地址目标无效"}
		}
		request = append(request, 0x03, byte(len(host)))
		request = append(request, host...)
	}
	request = binary.BigEndian.AppendUint16(request, uint16(port))
	if _, err := conn.Write(request); err != nil {
		_ = conn.Close()
		return nil, &DownloadError{Code: codeProxyConnectFailed, Message: "系统代理无法连接"}
	}
	// 响应头：VER REP RSV ATYP（先读 4 字节再按 ATYP 读余量）
	header := make([]byte, 4)
	if _, err := io.ReadFull(conn, header); err != nil || header[0] != 0x05 {
		_ = conn.Close()
		return nil, &DownloadError{Code: codeProxyConnectFailed, Message: "系统代理无法连接"}
	}
	if header[1] != 0x00 {
		_ = conn.Close()
		return nil, &DownloadError{Code: codeProxyConnectFailed, Message: "系统代理无法连接"}
	}
	remaining := 0
	switch header[3] {
	case 0x01:
		remaining = 4 + 2
	case 0x04:
		remaining = 16 + 2
	case 0x03:
		lenByte := make([]byte, 1)
		if _, err := io.ReadFull(conn, lenByte); err != nil {
			_ = conn.Close()
			return nil, &DownloadError{Code: codeProxyConnectFailed, Message: "系统代理无法连接"}
		}
		remaining = int(lenByte[0]) + 2
	default:
		_ = conn.Close()
		return nil, &DownloadError{Code: codeProxyConnectFailed, Message: "系统代理无法连接"}
	}
	if _, err := io.ReadFull(conn, make([]byte, remaining)); err != nil {
		_ = conn.Close()
		return nil, &DownloadError{Code: codeProxyConnectFailed, Message: "系统代理无法连接"}
	}
	_ = conn.SetDeadline(time.Time{}) // 拨号完成后交给 http.Transport 管理
	return conn, nil
}
