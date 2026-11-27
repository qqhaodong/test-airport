package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// 阶段 A：受限 DoH 校验（设计 §5.3）。
// 仅当域名本机解析为 fake-ip（198.18.0.0/15）等规定情形时触发；
// 只发送主机名与 A/AAAA 查询，不携带订阅路径、token、请求头或正文。
// 固定受信 HTTPS 端点（公网引导地址，避免再次依赖被接管的本地 DNS），
// 始终正常验证证书；DoH 失败即停止，绝不放行 fake-ip。

// dohEndpoint 是固定受信 DoH 端点（HTTPS + 固定公网引导地址）。
type dohEndpoint struct {
	// baseURL 形如 https://8.8.8.8/dns-query —— 主机为公网 IP 字面量，
	// TLS 正常校验（证书含 IP SAN），不再依赖本机 DNS 解析 DoH 自身地址。
	baseURL string
}

var (
	// dohPrimary 是主端点：Google JSON API 实测路径为 /resolve（
	// 8.8.8.8/dns-query 是 RFC8484 wire format 端点，JSON Accept 返回
	// HTML 400——Qoder 阻断项 2 实证复现后修正）。
	dohPrimary = dohEndpoint{baseURL: "https://8.8.8.8/resolve"}
	// dohSecondary 是备用端点：Cloudflare JSON API（Accept: application/dns-json）。
	dohSecondary = dohEndpoint{baseURL: "https://1.1.1.1/dns-query"}
)

const (
	// dohMaxResponseBytes 是单次 DoH 响应的体积上限（设计 §5.3：64 KiB）。
	dohMaxResponseBytes = 64 << 10
	// dohMaxCNAMEHops 是 CNAME 链的最大跳数（设计 §5.3：8 跳 + 循环检测）。
	dohMaxCNAMEHops = 8
	// dohCacheMaxTTL 是 DoH 结果缓存 TTL 上限（设计 §5.3：遵循 DNS TTL，封顶 60 秒）。
	dohCacheMaxTTL = 60 * time.Second
)

// ErrDoHVerifyFailed 表示独立 DoH 校验无法完成或结果不安全。
// 调用方映射为 SUB_DNS_VERIFY_FAILED；不把 fake-ip 当作可连接目标放行。
var ErrDoHVerifyFailed = errors.New("检测到代理虚拟 DNS，但无法完成公网目标校验")

// errDoHRedirectNotAllowed 表示 DoH 端点返回 3xx。它是「端点给了响应但不合规」，
// 与网络不可达必须区分：测试据此把重定向判为失败而不是 Skip。独立哨兵也让分类
// 不受 net/http 包装方式（*url.Error 满足 net.Error）影响。
var errDoHRedirectNotAllowed = errors.New("DoH 端点不允许重定向")

// dohResolverFunc 是 DoH 解析的注入点：生产为固定端点 HTTPS 实现，
// 测试注入合成夹具（不连接任何真实 DNS 服务）。
type dohResolverFunc func(ctx context.Context, host string) (dohAnswer, error)

// dohAnswer 是受限解析结果：最终公网 IP 集合与建议缓存 TTL。
type dohAnswer struct {
	ips []net.IP
	ttl time.Duration
}

// DoHVerifier 执行受限 DoH 校验并缓存结果。
type DoHVerifier struct {
	resolve dohResolverFunc

	mu    sync.Mutex
	cache map[string]dohCacheEntry
	now   func() time.Time
}

type dohCacheEntry struct {
	ips     []net.IP
	expires time.Time
}

// NewDoHVerifier 构造生产校验器（固定主/备端点，共享调用方总期限）。
func NewDoHVerifier() *DoHVerifier {
	return &DoHVerifier{resolve: resolveViaHTTPS, cache: map[string]dohCacheEntry{}, now: time.Now}
}

// NewDoHVerifierForTest 注入合成解析器；now 可注入以验证 TTL 缓存。
func NewDoHVerifierForTest(resolve func(ctx context.Context, host string) ([]net.IP, time.Duration, error), now func() time.Time) *DoHVerifier {
	if now == nil {
		now = time.Now
	}
	return &DoHVerifier{
		resolve: func(ctx context.Context, host string) (dohAnswer, error) {
			ips, ttl, err := resolve(ctx, host)
			return dohAnswer{ips: ips, ttl: ttl}, err
		},
		cache: map[string]dohCacheEntry{},
		now:   now,
	}
}

// Verify 对主机名执行独立 DoH 校验，返回最终公网 IP 集合。
// 私网/回环/保留/混合答案、NXDOMAIN、CNAME 超跳或失败，一律拒绝。
func (v *DoHVerifier) Verify(ctx context.Context, host string) ([]net.IP, error) {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" {
		return nil, ErrDoHVerifyFailed
	}
	if ip := net.ParseIP(host); ip != nil {
		// DoH 只校验域名；IP 字面量不走 DoH（调用方按目标校验规则处理）。
		return nil, ErrDoHVerifyFailed
	}

	v.mu.Lock()
	entry, ok := v.cache[host]
	now := v.now()
	v.mu.Unlock()
	if ok && now.Before(entry.expires) {
		return append([]net.IP(nil), entry.ips...), nil
	}

	answer, err := v.resolve(ctx, host)
	if err != nil {
		return nil, ErrDoHVerifyFailed
	}
	// 整个答案集合重新过一遍安全校验：私网/保留/混合均不放行。
	class, public := classifyResolvedIPs(answer.ips)
	if class != resolutionPublic || len(public) == 0 {
		return nil, ErrDoHVerifyFailed
	}
	ttl := answer.ttl
	if ttl <= 0 || ttl > dohCacheMaxTTL {
		ttl = dohCacheMaxTTL
	}
	v.mu.Lock()
	v.cache[host] = dohCacheEntry{ips: append([]net.IP(nil), public...), expires: now.Add(ttl)}
	v.mu.Unlock()
	return public, nil
}

// resolveViaHTTPS 是生产 DoH 实现：主服务失败后至多尝试一个备用，
// 共享 ctx（下载总期限），不重置超时、不跟随重定向。
func resolveViaHTTPS(ctx context.Context, host string) (dohAnswer, error) {
	answer, err := queryDoHEndpoint(ctx, dohPrimary, host, "A")
	if err == nil {
		answer6, err6 := queryDoHEndpoint(ctx, dohPrimary, host, "AAAA")
		if err6 == nil {
			answer = mergeDoHAnswers(answer, answer6)
		}
		return answer, nil
	}
	// 主服务失败：至多一个备用（设计 §5.3），不重置总超时。
	answer, err = queryDoHEndpoint(ctx, dohSecondary, host, "A")
	if err != nil {
		return dohAnswer{}, ErrDoHVerifyFailed
	}
	answer6, err6 := queryDoHEndpoint(ctx, dohSecondary, host, "AAAA")
	if err6 == nil {
		answer = mergeDoHAnswers(answer, answer6)
	}
	return answer, nil
}

func mergeDoHAnswers(a, b dohAnswer) dohAnswer {
	merged := dohAnswer{ips: append(append([]net.IP(nil), a.ips...), b.ips...), ttl: a.ttl}
	if b.ttl > 0 && (merged.ttl <= 0 || b.ttl < merged.ttl) {
		merged.ttl = b.ttl
	}
	return merged
}

// dohJSONResponse 是 DoH JSON 接口（Google/Cloudflare 兼容）的响应结构。
type dohJSONResponse struct {
	Status int `json:"Status"`
	Answer []struct {
		Name string `json:"name"`
		Type int    `json:"type"`
		TTL  int    `json:"TTL"`
		Data string `json:"data"`
	} `json:"Answer"`
}

// queryDoHEndpoint 发出单次 A/AAAA 查询：只带主机名与类型，
// 不携带任何订阅相关数据；正常 TLS 校验、不跟随重定向、响应 ≤64 KiB。
func queryDoHEndpoint(ctx context.Context, endpoint dohEndpoint, host, qtype string) (dohAnswer, error) {
	u, err := url.Parse(endpoint.baseURL)
	if err != nil {
		return dohAnswer{}, ErrDoHVerifyFailed
	}
	query := u.Query()
	query.Set("name", host)
	query.Set("type", qtype)
	u.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return dohAnswer{}, ErrDoHVerifyFailed
	}
	req.Header.Set("Accept", "application/dns-json")
	client := &http.Client{
		// 固定公网 IP 端点：不需要代理与环境变量，TLS 保持默认完整校验。
		Transport: &http.Transport{Proxy: nil, TLSHandshakeTimeout: 5 * time.Second},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			// 设计 §5.3：不接受 DoH 服务端重定向（3xx 视为端点不兼容，直接失败）。
			return errDoHRedirectNotAllowed
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		// 只把传输层原因附在哨兵错误后（%w 两次），调用方仍用 errors.Is 判定
		// ErrDoHVerifyFailed；Verify 对外仍收敛为该哨兵，不向界面/日志透出端点细节。
		// 目的是让「网络不可达/超时」与「端点返回了不合规响应」在测试与排障时可区分。
		return dohAnswer{}, fmt.Errorf("%w: %w", ErrDoHVerifyFailed, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return dohAnswer{}, ErrDoHVerifyFailed
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, dohMaxResponseBytes+1))
	if err != nil || len(body) > dohMaxResponseBytes {
		return dohAnswer{}, ErrDoHVerifyFailed
	}
	var payload dohJSONResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return dohAnswer{}, ErrDoHVerifyFailed
	}
	// Status=0 才是 NOERROR；NXDOMAIN(3) 等一律失败。
	if payload.Status != 0 {
		return dohAnswer{}, ErrDoHVerifyFailed
	}
	return parseDoHAnswer(payload, host, qtype)
}

// normalizeDoHName 把 DNS 名归一为小写、去掉末尾根点，用于 CNAME 链比对。
func normalizeDoHName(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
}

// parseDoHAnswer 校验 CNAME 链与最终 A/AAAA：CNAME ≤8 跳并检测循环；
// 最终地址由调用方（Verify）做安全分类，这里只做结构解析。
//
// host 是本次查询名，必须先播种进 cnameSeen：否则 a→b→a 这类回到链头的
// 循环（以及 example.com→example.com 自环）在触到 8 跳上限前不会被识别，
// 只能靠跳数兜底。种子同时保证「CNAME 指向自己」不会绕过循环检测。
func parseDoHAnswer(payload dohJSONResponse, host, qtype string) (dohAnswer, error) {
	wantType := 1 // A
	if qtype == "AAAA" {
		wantType = 28
	}
	ips := make([]net.IP, 0, len(payload.Answer))
	minTTL := 0
	cnameHops := 0
	cnameSeen := map[string]bool{}
	if queryName := normalizeDoHName(host); queryName != "" {
		// 链头入集合：任何 CNAME 再指回查询名即为循环。
		cnameSeen[queryName] = true
	}
	for _, answer := range payload.Answer {
		if answer.TTL > 0 && (minTTL == 0 || answer.TTL < minTTL) {
			minTTL = answer.TTL
		}
		switch answer.Type {
		case 5: // CNAME
			cnameHops++
			if cnameHops > dohMaxCNAMEHops {
				return dohAnswer{}, ErrDoHVerifyFailed
			}
			target := normalizeDoHName(answer.Data)
			if cnameSeen[target] {
				// CNAME 循环（含指回链头/自环）：检测即失败。
				return dohAnswer{}, ErrDoHVerifyFailed
			}
			cnameSeen[target] = true
		case wantType:
			ip := net.ParseIP(strings.TrimSpace(answer.Data))
			if ip == nil {
				return dohAnswer{}, ErrDoHVerifyFailed
			}
			ips = append(ips, ip)
		}
	}
	return dohAnswer{ips: ips, ttl: time.Duration(minTTL) * time.Second}, nil
}
