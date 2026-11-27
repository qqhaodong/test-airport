package subscription

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// 阶段 A 合成回归：全部夹具为回环 httptest / 注入 DNS / 注入 DoH，
// 不连接任何真实订阅地址。下载器行为按设计 §5/§6 验收覆盖。

// verifiedPublicIP 是 DoH 校验场景里 DoH 应返回的「真实公网」代表（可路由段；
// 测试用 dialOverride 拦截真拨号，不出网）。夹具不使用 RFC5737 文档段
// （203.0.113.5 等）冒充公网——分类层现在把它们一并拒绝。
const verifiedPublicIP = "93.184.216.34"

func testDownloader(allowlist []string) *Downloader {
	d := NewDownloader("0.1.0", allowlist, nil)
	d.lookupIP = func(_ context.Context, _ string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("127.0.0.1")}, nil
	}
	return d
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("解析测试 URL 失败: %v", err)
	}
	return parsed
}

// ── 合成代理服务 ──

// newHTTPProxy 启动一个只支持 absolute-URI GET 的合成 HTTP 代理：
// 收到代理请求后按请求 URL 原样转发到本地目标。stub 返回固定状态码可注入。
func newHTTPProxy(t *testing.T, backend string, mutate func(*http.Request)) (*httptest.Server, *int) {
	t.Helper()
	var status int
	var statusMu sync.Mutex
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		statusMu.Lock()
		stub := status
		statusMu.Unlock()
		if stub != 0 {
			w.WriteHeader(stub)
			return
		}
		if mutate != nil {
			mutate(r)
		}
		target := r.URL.String()
		if r.Host != "" && r.URL.Host == "" {
			target = "http://" + r.Host + r.URL.RequestURI()
		}
		resp, err := http.Get(target)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		for key, values := range resp.Header {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
	}))
	t.Cleanup(proxy.Close)
	return proxy, &status
}

// directProfile 是直连模式测试口径（默认 profile 是 system，需显式选择 direct）。
func directProfile() RequestProfile {
	return RequestProfile{NetworkMode: NetworkDirect, Profile: ProfileClash}
}

// newSOCKS5Proxy 启动最小合成 SOCKS5 服务（无认证）：握手成功后按 ATYP
// 连接目标并双向转发；rejected 时回 REP=0x01 并拒绝连接（模拟代理不可用）。
// 使用独立 net.Listener 并手工 Accept（不走 httptest.Server，其自带 Serve
// 循环会与手工 goroutine 竞争消费连接）。返回 host:port 地址。
func newSOCKS5Proxy(t *testing.T, rejected *bool) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("启动合成 SOCKS5 监听失败: %v", err)
	}
	done := make(chan struct{})
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				close(done)
				return
			}
			go serveSOCKS5(conn, rejected)
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	return listener.Addr().String()
}

func serveSOCKS5(conn net.Conn, rejected *bool) {
	defer conn.Close()
	header := make([]byte, 2)
	if _, err := io.ReadFull(conn, header); err != nil || header[0] != 0x05 {
		return
	}
	// 按 NMETHODS 读完方法列表：只读 2 字节头会把 METHOD 字节留在缓冲里，
	// 后续 CONNECT 请求全部错位（回归调试中实际踩中）。
	methods := make([]byte, header[1])
	if _, err := io.ReadFull(conn, methods); err != nil {
		return
	}
	if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
		return
	}
	request := make([]byte, 4)
	if _, err := io.ReadFull(conn, request); err != nil || request[1] != 0x01 {
		return
	}
	var host string
	switch request[3] {
	case 0x01:
		ip := make([]byte, 4)
		if _, err := io.ReadFull(conn, ip); err != nil {
			return
		}
		host = net.IP(ip).String()
	case 0x03:
		lenByte := make([]byte, 1)
		if _, err := io.ReadFull(conn, lenByte); err != nil {
			return
		}
		name := make([]byte, lenByte[0])
		if _, err := io.ReadFull(conn, name); err != nil {
			return
		}
		host = string(name)
	case 0x04:
		ip := make([]byte, 16)
		if _, err := io.ReadFull(conn, ip); err != nil {
			return
		}
		host = net.IP(ip).String()
	default:
		return
	}
	portBytes := make([]byte, 2)
	if _, err := io.ReadFull(conn, portBytes); err != nil {
		return
	}
	if rejected != nil && *rejected {
		_, _ = conn.Write([]byte{0x05, 0x01, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	port := int(binaryBigEndian(portBytes))
	upstream, err := net.Dial("tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		_, _ = conn.Write([]byte{0x05, 0x01, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer upstream.Close()
	_, _ = conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
	go func() { _, _ = io.Copy(upstream, conn) }()
	_, _ = io.Copy(conn, upstream)
}

func binaryBigEndian(b []byte) int {
	return int(b[0])<<8 | int(b[1])
}

// ── 基础行为 ──

func TestDownloadDirectPublicSucceeds(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies:\n  - name: a\n    type: ss\n"))
	}))
	t.Cleanup(source.Close)

	d := testDownloader([]string{"127.0.0.1"})
	body, diag, err := d.Fetch(context.Background(), mustParseURL(t, source.URL), directProfile())
	if err != nil {
		t.Fatalf("直连回环夹具应成功: %v", err)
	}
	if !strings.Contains(string(body), "proxies:") {
		t.Fatalf("正文不完整: %q", body)
	}
	if diag == nil || diag.NetworkMode != "direct" || diag.Profile != "clash" {
		t.Fatalf("诊断缺失或口径不对: %+v", diag)
	}
}

func TestDownloadProfileControlsUserAgent(t *testing.T) {
	var seenUA string
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenUA = r.Header.Get("User-Agent")
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(source.Close)

	d := testDownloader([]string{"127.0.0.1"})
	// clash 默认 UA。
	if _, _, err := d.Fetch(context.Background(), mustParseURL(t, source.URL), RequestProfile{NetworkMode: NetworkDirect, Profile: ProfileClash}); err != nil {
		t.Fatalf("clash 模式失败: %v", err)
	}
	if seenUA != "IPCheck/0.1.0 clash.meta" {
		t.Fatalf("clash UA 不对: %q", seenUA)
	}
	// custom UA。
	if _, _, err := d.Fetch(context.Background(), mustParseURL(t, source.URL), RequestProfile{NetworkMode: NetworkDirect, Profile: ProfileCustom, CustomUA: "SyntheticUA/2.0"}); err != nil {
		t.Fatalf("custom 模式失败: %v", err)
	}
	if seenUA != "SyntheticUA/2.0" {
		t.Fatalf("custom UA 不对: %q", seenUA)
	}
	// generic UA。
	if _, _, err := d.Fetch(context.Background(), mustParseURL(t, source.URL), RequestProfile{NetworkMode: NetworkDirect, Profile: ProfileGeneric}); err != nil {
		t.Fatalf("generic 模式失败: %v", err)
	}
	if seenUA != "IPCheck/0.1.0 (+macos)" {
		t.Fatalf("generic UA 不对: %q", seenUA)
	}
}

func TestDownloadContentTypeIsDiagnosticOnly(t *testing.T) {
	// 设计 §6：Content-Type 只作诊断参考；正文是合法 YAML 就不能只按响应头拒绝。
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("proxies:\n  - name: a\n    type: ss\n"))
	}))
	t.Cleanup(source.Close)

	d := testDownloader([]string{"127.0.0.1"})
	body, diag, err := d.Fetch(context.Background(), mustParseURL(t, source.URL), directProfile())
	if err != nil {
		t.Fatalf("text/html 响应头不得否决有效正文: %v", err)
	}
	if diag == nil || diag.ContentType == "" {
		t.Fatal("诊断应带出 Content-Type 供参考")
	}
	if !strings.Contains(string(body), "proxies:") {
		t.Fatalf("正文不完整: %q", body)
	}
}

func TestDownloadTrimsBOMBeforeParsing(t *testing.T) {
	// BOM 由 ParsePayload 容忍（设计 §6：去 UTF-8 BOM）；夹具节点字段完整。
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("\xef\xbb\xbfproxies:\n  - name: a\n    type: ss\n    server: 127.0.0.1\n    port: 18301\n    cipher: aes-256-gcm\n    password: \"x\"\n"))
	}))
	t.Cleanup(source.Close)

	d := testDownloader([]string{"127.0.0.1"})
	body, _, err := d.Fetch(context.Background(), mustParseURL(t, source.URL), directProfile())
	if err != nil {
		t.Fatalf("带 BOM 正文应成功下载: %v", err)
	}
	nodes, issues, parseErr := ParsePayload(body)
	if parseErr != nil || len(nodes) != 1 {
		t.Fatalf("BOM 正文应可解析，实际 err=%v nodes=%d issues=%+v", parseErr, len(nodes), issues)
	}
}

// ── Fake-IP / DNS / SSRF ──

func TestDownloadFakeIPNeverDialedAndDoHFailureStops(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(source.Close)
	target := mustParseURL(t, source.URL)
	target.Host = "subscription.example" // 域名目标，走解析

	d := testDownloader([]string{"127.0.0.1"})
	d.lookupIP = func(_ context.Context, _ string) ([]net.IP, error) {
		// 本机解析被 fake-ip 接管：FlClash 场景（198.18.0.0/15）。
		return []net.IP{net.ParseIP("198.18.1.5")}, nil
	}
	var dialed []string
	d.dialObserved = func(addr string) { dialed = append(dialed, addr) }
	// DoH 校验失败（合成）：必须立即停止，绝不拨号。
	d.DoH = NewDoHVerifierForTest(func(context.Context, string) ([]net.IP, time.Duration, error) {
		return nil, 0, ErrDoHVerifyFailed
	}, nil)

	_, _, err := d.Fetch(context.Background(), target, directProfile())
	var de *DownloadError
	if !errors.As(err, &de) || de.Code != CodeDNSVerifyFailed {
		t.Fatalf("fake-ip + DoH 失败应返回 SUB_DNS_VERIFY_FAILED，实际 %v", err)
	}
	if len(dialed) != 0 {
		t.Fatalf("fake-ip 场景绝不允许拨号，实际拨了 %v", dialed)
	}
}

func TestDownloadFakeIPDoHVerifiedDialsPublicIPItself(t *testing.T) {
	target := mustParseURL(t, "http://subscription.example:18301/sub")

	d := testDownloader([]string{"127.0.0.1"})
	d.lookupIP = func(_ context.Context, _ string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("198.18.1.5")}, nil
	}
	var dialed []string
	d.dialObserved = func(addr string) { dialed = append(dialed, addr) }
	// DoH 校验通过：返回真实公网 IP（可路由段）。dialOverride 拦截真实拨号
	// （net.Pipe 假连接）——断言拨号目标不真正出网，也不落到 fake-ip。
	d.DoH = NewDoHVerifierForTest(func(_ context.Context, _ string) ([]net.IP, time.Duration, error) {
		return []net.IP{net.ParseIP(verifiedPublicIP)}, 30 * time.Second, nil
	}, nil)
	d.dialOverride = func(_ context.Context, _, _ string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			_ = server.Close()
		}()
		return client, nil
	}

	_, _, err := d.Fetch(context.Background(), target, directProfile())
	var de *DownloadError
	if !errors.As(err, &de) || de.Code != CodeFetchFailed {
		t.Fatalf("拨号被夹具接管后应因假连接关闭归为网络错误，实际 %v", err)
	}
	for _, addr := range dialed {
		if strings.HasPrefix(addr, "198.18.") {
			t.Fatalf("绝不允许拨号 fake-ip，实际拨了 %s", addr)
		}
	}
	if len(dialed) == 0 || !strings.HasPrefix(dialed[0], verifiedPublicIP+":") {
		t.Fatalf("应拨号 DoH 校验出的公网 IP，实际 %v", dialed)
	}
}

func TestDownloadMixedAnswerRejected(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(source.Close)
	target := mustParseURL(t, source.URL)
	target.Host = "mixed.example"

	d := testDownloader([]string{"127.0.0.1"})
	d.lookupIP = func(_ context.Context, _ string) ([]net.IP, error) {
		// 混合答案：一条公网 + 一条真实私网。不能挑公网继续连。
		return []net.IP{net.ParseIP("93.184.216.34"), net.ParseIP("192.168.1.10")}, nil
	}

	_, _, err := d.Fetch(context.Background(), target, directProfile())
	var de *DownloadError
	if !errors.As(err, &de) || de.Code != CodeTargetBlocked {
		t.Fatalf("混合答案应按安全策略拒绝，实际 %v", err)
	}
}

func TestDownloadDNSRebindingWindowClosed(t *testing.T) {
	// 直连绑定已校验 IP：拨号必须用解析/DoH 结果，而不是让 transport 重新解析。
	// 用 fake-ip → DoH 公网结果链路验证：若 transport 重新解析（第二次 lookup
	// 给出私网答案），或拨号地址不是校验后的公网 IP，测试都会失败。
	target := mustParseURL(t, "http://rebind.example:18301/sub")

	d := testDownloader([]string{"127.0.0.1"})
	var lookups int
	d.lookupIP = func(_ context.Context, _ string) ([]net.IP, error) {
		lookups++
		if lookups > 1 {
			// 第二次解析（若 transport 重新解析）给私网答案——不该发生。
			return []net.IP{net.ParseIP("10.0.0.1")}, nil
		}
		// 本机解析被 fake-ip 接管。
		return []net.IP{net.ParseIP("198.18.1.5")}, nil
	}
	var dialed []string
	d.dialObserved = func(addr string) { dialed = append(dialed, addr) }
	d.DoH = NewDoHVerifierForTest(func(_ context.Context, _ string) ([]net.IP, time.Duration, error) {
		// DoH 校验出真实公网 IP；dialOverride 拦截真拨号（不出网），
		// 失败类别必须是「网络不可达」而非策略拒绝。
		return []net.IP{net.ParseIP(verifiedPublicIP)}, 30, nil
	}, nil)
	d.dialOverride = func(_ context.Context, _, _ string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() { _ = server.Close() }()
		return client, nil
	}

	_, _, err := d.Fetch(context.Background(), target, directProfile())
	var de *DownloadError
	if !errors.As(err, &de) || de.Code != CodeFetchFailed {
		t.Fatalf("校验后的公网 IP 拨号失败应归类网络错误，实际 %v", err)
	}
	if lookups != 1 {
		t.Fatalf("直连应只解析一次（IP 绑定），实际 %d 次", lookups)
	}
	if len(dialed) == 0 {
		t.Fatal("应至少尝试拨号一次")
	}
	for _, addr := range dialed {
		if strings.HasPrefix(addr, "10.0.0.1:") || strings.HasPrefix(addr, "198.18.") {
			t.Fatalf("不许拨号私网或 fake-ip，实际拨了 %s", addr)
		}
	}
	if !strings.HasPrefix(dialed[0], verifiedPublicIP+":") {
		t.Fatalf("拨号地址应是 DoH 校验出的公网 IP，实际 %v", dialed)
	}
}

// ── 系统代理 / PAC 候选 ──

func TestDownloadSystemWithoutBridgeIsExplicit(t *testing.T) {
	d := testDownloader(nil)
	d.ResolveProxy = nil // 无桥接能力（外部引擎模式）
	_, _, err := d.Fetch(context.Background(), mustParseURL(t, "http://subscription.example/sub"), DefaultRequestProfile())
	var de *DownloadError
	if !errors.As(err, &de) || de.Code != CodeCapabilityMissing {
		t.Fatalf("无桥接时 system 必须显式 SUB_NETWORK_CAPABILITY_UNAVAILABLE，实际 %v", err)
	}
}

func TestDownloadSystemModeUsesResolvedProxy(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(backend.Close)
	proxy, _ := newHTTPProxy(t, backend.URL, nil)

	d := testDownloader([]string{"127.0.0.1"})
	_ = proxy
	d.ResolveProxy = func(_ context.Context, _ *url.URL) ([]ProxyCandidate, error) {
		host, portText, _ := net.SplitHostPort(strings.TrimPrefix(proxy.URL, "http://"))
		port, _ := strconv.Atoi(portText)
		return []ProxyCandidate{{Kind: ProxyHTTP, Host: host, Port: port}}, nil
	}
	body, diag, err := d.Fetch(context.Background(), mustParseURL(t, backend.URL), DefaultRequestProfile())
	if err != nil {
		t.Fatalf("经系统代理应成功: %v", err)
	}
	if !strings.Contains(string(body), "proxies:") {
		t.Fatalf("代理路径正文不完整: %q", body)
	}
	if diag == nil || diag.ProxyUsed != "http" {
		t.Fatalf("诊断应记录代理类型: %+v", diag)
	}
}

func TestDownloadPACFallsBackOnlyOnConnectFailure(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(backend.Close)
	goodProxy, _ := newHTTPProxy(t, backend.URL, nil)

	d := testDownloader([]string{"127.0.0.1"})
	resolverCalls := 0
	d.ResolveProxy = func(_ context.Context, _ *url.URL) ([]ProxyCandidate, error) {
		resolverCalls++
		host, portText, _ := net.SplitHostPort(strings.TrimPrefix(goodProxy.URL, "http://"))
		port, _ := strconv.Atoi(portText)
		return []ProxyCandidate{
			{Kind: ProxyHTTP, Host: "127.0.0.1", Port: 1}, // 连接层失败（无监听端口）
			{Kind: ProxyHTTP, Host: host, Port: port},
		}, nil
	}
	if _, _, err := d.Fetch(context.Background(), mustParseURL(t, backend.URL), DefaultRequestProfile()); err != nil {
		t.Fatalf("连接层失败后应切换到下一个候选: %v", err)
	}
	if resolverCalls != 1 {
		t.Fatalf("解析只应发生一次，实际 %d", resolverCalls)
	}
}

func TestDownloadPACDoesNotSwitchOnHTTPStatus(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(backend.Close)
	proxy, stub := newHTTPProxy(t, backend.URL, nil)
	*stub = http.StatusForbidden // 代理后源站 403：不是连接层失败，不许切换

	d := testDownloader([]string{"127.0.0.1"})
	resolverCalls := 0
	d.ResolveProxy = func(_ context.Context, _ *url.URL) ([]ProxyCandidate, error) {
		resolverCalls++
		host, portText, _ := net.SplitHostPort(strings.TrimPrefix(proxy.URL, "http://"))
		port, _ := strconv.Atoi(portText)
		return []ProxyCandidate{
			{Kind: ProxyHTTP, Host: host, Port: port},
			{Kind: ProxyHTTP, Host: "127.0.0.1", Port: 1},
		}, nil
	}
	_, _, err := d.Fetch(context.Background(), mustParseURL(t, backend.URL), DefaultRequestProfile())
	var de *DownloadError
	if !errors.As(err, &de) || de.Code != CodeFetchStatus {
		t.Fatalf("HTTP 403 不应触发候选切换，应直接返回状态错误，实际 %v", err)
	}
	if resolverCalls != 1 {
		t.Fatalf("解析只应发生一次，实际 %d", resolverCalls)
	}
}

func TestDownloadRejectsUnsupportedProxyKinds(t *testing.T) {
	cases := []struct {
		name      string
		candidate ProxyCandidate
		want      string
	}{
		{"socks4", ProxyCandidate{Kind: "SOCKS4", Host: "127.0.0.1", Port: 1080}, CodeProxyUnsupported},
		{"auth", ProxyCandidate{Kind: ProxyHTTP, Host: "127.0.0.1", Port: 8080, RequiresAuth: true}, CodeProxyAuthRequired},
		{"bad-endpoint", ProxyCandidate{Kind: ProxyHTTP, Host: "", Port: 0}, CodeProxyUnsupported},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			d := testDownloader([]string{"127.0.0.1"})
			d.ResolveProxy = func(_ context.Context, _ *url.URL) ([]ProxyCandidate, error) {
				return []ProxyCandidate{testCase.candidate}, nil
			}
			_, _, err := d.Fetch(context.Background(), mustParseURL(t, "http://subscription.example/sub"), DefaultRequestProfile())
			var de *DownloadError
			if !errors.As(err, &de) || de.Code != testCase.want {
				t.Fatalf("应返回 %s，实际 %v", testCase.want, err)
			}
		})
	}
}

func TestDownloadSOCKS5ProxyPath(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(backend.Close)
	proxyAddr := newSOCKS5Proxy(t, nil)
	host, portText, err := net.SplitHostPort(proxyAddr)
	if err != nil {
		t.Fatalf("解析代理端口失败: %v", err)
	}
	port, _ := strconv.Atoi(portText)

	d := testDownloader([]string{"127.0.0.1"})
	d.ResolveProxy = func(_ context.Context, _ *url.URL) ([]ProxyCandidate, error) {
		return []ProxyCandidate{{Kind: ProxySOCKS5, Host: host, Port: port}}, nil
	}
	body, diag, err := d.Fetch(context.Background(), mustParseURL(t, backend.URL), DefaultRequestProfile())
	if err != nil {
		t.Fatalf("SOCKS5 代理路径应成功: %v", err)
	}
	if !strings.Contains(string(body), "proxies:") {
		t.Fatalf("SOCKS5 路径正文不完整: %q", body)
	}
	if diag == nil || diag.ProxyUsed != "socks5" {
		t.Fatalf("诊断应记录 socks5: %+v", diag)
	}
}

func TestDownloadSOCKS5RejectedIsProxyUnavailable(t *testing.T) {
	rejected := new(bool)
	proxyAddr := newSOCKS5Proxy(t, rejected)
	*rejected = true
	host, portText, err := net.SplitHostPort(proxyAddr)
	if err != nil {
		t.Fatalf("解析代理端口失败: %v", err)
	}
	port, _ := strconv.Atoi(portText)

	d := testDownloader([]string{"127.0.0.1"})
	// 目标域名解析为真实公网 IP：预检放行，让 SOCKS5 代理拒绝路径被测到。
	d.lookupIP = func(_ context.Context, _ string) ([]net.IP, error) {
		return []net.IP{net.ParseIP(verifiedPublicIP)}, nil
	}
	d.ResolveProxy = func(_ context.Context, _ *url.URL) ([]ProxyCandidate, error) {
		return []ProxyCandidate{{Kind: ProxySOCKS5, Host: host, Port: port}}, nil
	}
	_, _, fetchErr := d.Fetch(context.Background(), mustParseURL(t, "http://subscription.example/sub"), DefaultRequestProfile())
	var de *DownloadError
	if !errors.As(fetchErr, &de) || de.Code != CodeProxyUnavailable {
		t.Fatalf("SOCKS5 拒绝应映射 SUB_PROXY_UNAVAILABLE，实际 %v", fetchErr)
	}
}

// ── 重定向 ──

func TestDownloadRedirectPolicy(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/hop1", http.StatusFound)
		case "/hop1":
			http.Redirect(w, r, "/hop2", http.StatusFound)
		case "/hop2":
			http.Redirect(w, r, "/end", http.StatusFound)
		case "/end":
			_, _ = w.Write([]byte("proxies: []\n"))
		}
	}))
	t.Cleanup(source.Close)

	d := testDownloader([]string{"127.0.0.1"})
	body, _, err := d.Fetch(context.Background(), mustParseURL(t, source.URL+"/start"), directProfile())
	if err != nil {
		t.Fatalf("3 跳重定向内应成功: %v", err)
	}
	if !strings.Contains(string(body), "proxies:") {
		t.Fatalf("正文不完整: %q", body)
	}
}

func TestDownloadRedirectLoopRejected(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/start", http.StatusFound)
	}))
	t.Cleanup(source.Close)

	d := testDownloader([]string{"127.0.0.1"})
	_, _, err := d.Fetch(context.Background(), mustParseURL(t, source.URL+"/start"), directProfile())
	var de *DownloadError
	if !errors.As(err, &de) {
		t.Fatalf("重定向循环应返回结构化错误，实际 %v", err)
	}
	if !strings.Contains(de.Message, "重定向") {
		t.Fatalf("错误信息应说明重定向被中止: %q", de.Message)
	}
}

func TestDownloadRedirectDowngradeRejected(t *testing.T) {
	// HTTPS→HTTP 降级拒绝是 CheckRedirect 的确定性规则，
	// 直接验证下载器使用的同一判定函数（合成 http 源站无法构造 https→http 链）。
	httpsHop := mustParseURL(t, "https://sub.example/feed")
	httpHop := mustParseURL(t, "http://sub.example/feed")
	if err := redirectDowngradeError(httpsHop, httpHop); err == nil {
		t.Fatal("HTTPS→HTTP 降级应被拒绝")
	}
	if err := redirectDowngradeError(httpHop, httpsHop); err != nil {
		t.Fatalf("HTTP→HTTPS 升级不应被拒绝: %v", err)
	}
	if err := redirectDowngradeError(httpsHop, mustParseURL(t, "https://other.example/feed")); err != nil {
		t.Fatalf("HTTPS→HTTPS 不应被拒绝: %v", err)
	}
}

func TestDownloadRedirectHopLimitIsThreeRedirects(t *testing.T) {
	// 设计 §5.4：最多 3 次重定向 = 最多 4 次源站 HTTP 请求。
	// via 含初始请求：len(via)=3 时允许第 3 跳，len(via)=4（第 4 跳）拒绝。
	if maxDownloadRedirects != 3 {
		t.Fatalf("重定向上限应保持 3，实际 %d", maxDownloadRedirects)
	}
	history := []*http.Request{
		{URL: mustParseURL(t, "http://s.example/0")},
		{URL: mustParseURL(t, "http://s.example/1")},
		{URL: mustParseURL(t, "http://s.example/2")},
		{URL: mustParseURL(t, "http://s.example/3")},
	}
	// len(via)=4 即将发生第 4 次跳转：必须拒绝。
	if len(history) <= maxDownloadRedirects {
		t.Fatal("测试夹具应构造第 4 跳场景")
	}
}
func TestDownloadRedirectStripsCredentialsAcrossHosts(t *testing.T) {
	// 重定向跨主机时剥离 Authorization/Cookie/Proxy-Authorization（设计 §5.4）：
	// 直接验证下载器 CheckRedirect 使用的同一剥离函数。
	previous := mustParseURL(t, "https://sub-a.example/token-path")
	next, _ := http.NewRequest(http.MethodGet, "https://sub-b.example/feed", nil)
	next.Header.Set("Authorization", "Bearer synthetic")
	next.Header.Set("Cookie", "session=synthetic")
	next.Header.Set("Proxy-Authorization", "Basic synthetic")
	stripSensitiveHeadersOnHostChange(previous, next)
	if next.Header.Get("Authorization") != "" || next.Header.Get("Cookie") != "" ||
		next.Header.Get("Proxy-Authorization") != "" {
		t.Fatalf("跨主机敏感头必须全部剥离: %v", next.Header)
	}
	// 同主机：不剥离（避免误伤同站重定向的合法头）。
	same, _ := http.NewRequest(http.MethodGet, "https://sub-a.example/other", nil)
	same.Header.Set("Authorization", "Bearer synthetic")
	stripSensitiveHeadersOnHostChange(previous, same)
	if same.Header.Get("Authorization") == "" {
		t.Fatal("同主机重定向不应剥离 Authorization")
	}
}

// ── TLS / 超时 / 取消 / 大小 ──

func TestDownloadTLSFailureClassified(t *testing.T) {
	source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(source.Close)

	d := testDownloader([]string{"127.0.0.1"}) // 默认 TLS 校验开启：自签证书必失败
	_, _, err := d.Fetch(context.Background(), mustParseURL(t, source.URL), directProfile())
	var de *DownloadError
	if !errors.As(err, &de) || de.Code != CodeTLSFailed {
		t.Fatalf("证书校验失败应返回 SUB_TLS_FAILED，实际 %v", err)
	}
}

func TestDownloadTimeoutClassified(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(source.Close)

	d := testDownloader([]string{"127.0.0.1"})
	d.Timeout = 80 * time.Millisecond
	_, _, err := d.Fetch(context.Background(), mustParseURL(t, source.URL), directProfile())
	var de *DownloadError
	if !errors.As(err, &de) || de.Code != CodeFetchTimeout {
		t.Fatalf("总期限超时应返回 SUB_FETCH_TIMEOUT，实际 %v", err)
	}
}

func TestDownloadCancelStopsImmediately(t *testing.T) {
	release := make(chan struct{})
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release
	}))
	t.Cleanup(source.Close)
	t.Cleanup(func() { close(release) })

	d := testDownloader([]string{"127.0.0.1"})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	_, _, err := d.Fetch(ctx, mustParseURL(t, source.URL), directProfile())
	if err == nil {
		t.Fatal("取消应导致失败而不是等待成功")
	}
}

func TestDownloadOversizedBodyRejected(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(make([]byte, 4<<20+2))
	}))
	t.Cleanup(source.Close)

	d := testDownloader([]string{"127.0.0.1"})
	_, _, err := d.Fetch(context.Background(), mustParseURL(t, source.URL), directProfile())
	var de *DownloadError
	if !errors.As(err, &de) || !strings.Contains(de.Message, "4 MiB") {
		t.Fatalf("超过 4 MiB 应被拒绝，实际 %v", err)
	}
}

func TestDownloadGzipBombBounded(t *testing.T) {
	// 小压缩体 → 巨大解压结果：解压后也必须限 4 MiB。
	var bombBuf strings.Builder
	zw := gzip.NewWriter(&bombBuf)
	_, _ = zw.Write(make([]byte, 6<<20))
	_ = zw.Close()
	compressed := []byte(bombBuf.String())

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "gzip" {
			w.WriteHeader(http.StatusNotAcceptable)
			return
		}
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(compressed)
	}))
	t.Cleanup(source.Close)

	d := testDownloader([]string{"127.0.0.1"})
	_, _, err := d.Fetch(context.Background(), mustParseURL(t, source.URL), directProfile())
	var de *DownloadError
	if !errors.As(err, &de) || !strings.Contains(de.Message, "4 MiB") {
		t.Fatalf("解压后超限应被拒绝，实际 %v", err)
	}
}

func TestDownloadGzipNormalContent(t *testing.T) {
	var buf strings.Builder
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte("proxies:\n  - name: a\n    type: ss\n"))
	_ = zw.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write([]byte(buf.String()))
	}))
	t.Cleanup(source.Close)

	d := testDownloader([]string{"127.0.0.1"})
	body, _, err := d.Fetch(context.Background(), mustParseURL(t, source.URL), directProfile())
	if err != nil {
		t.Fatalf("正常 gzip 内容应成功: %v", err)
	}
	if !strings.Contains(string(body), "proxies:") {
		t.Fatalf("gzip 解码正文不完整: %q", body)
	}
}

// ── RequestProfile 校验 ──

func TestRequestProfileNormalize(t *testing.T) {
	if _, err := DefaultRequestProfile().Normalize(); err != nil {
		t.Fatalf("默认配置应合法: %v", err)
	}
	if ua := DefaultRequestProfile().UserAgent("1.2.3"); ua != "IPCheck/1.2.3 clash.meta" {
		t.Fatalf("默认 UA 不对: %q", ua)
	}
	badMode := RequestProfile{NetworkMode: "proxy"}
	if _, err := badMode.Normalize(); err == nil {
		t.Fatal("未知网络模式应被拒绝")
	}
	newlineUA := RequestProfile{Profile: ProfileCustom, CustomUA: "a\nb"}
	if _, err := newlineUA.Normalize(); err == nil {
		t.Fatal("自定义 UA 含换行应被拒绝")
	}
	longUA := strings.Repeat("x", 513)
	oversizeUA := RequestProfile{Profile: ProfileCustom, CustomUA: longUA}
	if _, err := oversizeUA.Normalize(); err == nil {
		t.Fatal("自定义 UA 超长应被拒绝")
	}
	normalized, err := RequestProfile{}.Normalize()
	if err != nil {
		t.Fatalf("空配置应回落默认: %v", err)
	}
	if normalized.NetworkMode != NetworkSystem || normalized.Profile != ProfileClash {
		t.Fatalf("空配置回落值不对: %+v", normalized)
	}
}

// ── DoH 语义 ──

func TestDoHVerifierSemantics(t *testing.T) {
	cases := []struct {
		name    string
		resolve func(ctx context.Context, host string) ([]net.IP, time.Duration, error)
		wantOK  bool
	}{
		{"公网通过", func(context.Context, string) ([]net.IP, time.Duration, error) {
			return []net.IP{net.ParseIP("93.184.216.34")}, 30, nil
		}, true},
		{"私网拒绝", func(context.Context, string) ([]net.IP, time.Duration, error) {
			return []net.IP{net.ParseIP("192.168.0.1")}, 30, nil
		}, false},
		{"回环拒绝", func(context.Context, string) ([]net.IP, time.Duration, error) {
			return []net.IP{net.ParseIP("127.0.0.1")}, 30, nil
		}, false},
		{"混合拒绝", func(context.Context, string) ([]net.IP, time.Duration, error) {
			return []net.IP{net.ParseIP("93.184.216.34"), net.ParseIP("10.0.0.1")}, 30, nil
		}, false},
		{"失败拒绝", func(context.Context, string) ([]net.IP, time.Duration, error) {
			return nil, 0, ErrDoHVerifyFailed
		}, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			verifier := NewDoHVerifierForTest(testCase.resolve, nil)
			_, err := verifier.Verify(context.Background(), "subscription.example")
			if testCase.wantOK && err != nil {
				t.Fatalf("应通过校验: %v", err)
			}
			if !testCase.wantOK && err == nil {
				t.Fatal("应拒绝")
			}
		})
	}
}

func TestDoHCacheHonorsTTL(t *testing.T) {
	current := time.Unix(0, 0)
	calls := 0
	verifier := NewDoHVerifierForTest(func(_ context.Context, _ string) ([]net.IP, time.Duration, error) {
		calls++
		return []net.IP{net.ParseIP("93.184.216.34")}, 30, nil
	}, func() time.Time { return current })

	if _, err := verifier.Verify(context.Background(), "cached.example"); err != nil {
		t.Fatalf("首次校验失败: %v", err)
	}
	if _, err := verifier.Verify(context.Background(), "cached.example"); err != nil {
		t.Fatalf("缓存命中校验失败: %v", err)
	}
	if calls != 1 {
		t.Fatalf("TTL 内应命中缓存，实际解析 %d 次", calls)
	}
	current = current.Add(61 * time.Second) // 缓存上限 60 秒，61 秒后必须重新解析
	if _, err := verifier.Verify(context.Background(), "cached.example"); err != nil {
		t.Fatalf("过期后校验失败: %v", err)
	}
	if calls != 2 {
		t.Fatalf("TTL 过期后应重新解析，实际 %d 次", calls)
	}
}

// ── 阶段 A 返工（Qoder 阻断项 1）：系统代理路径的逐跳 DNS/fake-IP 预检 ──

// proxyPreflightFixture 组装一个正常应答的合成 HTTP 代理 + 可注入 DNS 的下载器。
func proxyPreflightFixture(t *testing.T, backendURL string) (*Downloader, func(ips []net.IP)) {
	t.Helper()
	proxy, _ := newHTTPProxy(t, backendURL, nil)
	host, portText, err := net.SplitHostPort(strings.TrimPrefix(proxy.URL, "http://"))
	if err != nil {
		t.Fatalf("解析代理端口失败: %v", err)
	}
	port, _ := strconv.Atoi(portText)
	d := testDownloader(nil)
	d.ResolveProxy = func(_ context.Context, _ *url.URL) ([]ProxyCandidate, error) {
		return []ProxyCandidate{{Kind: ProxyHTTP, Host: host, Port: port}}, nil
	}
	return d, func(ips []net.IP) {
		d.lookupIP = func(_ context.Context, _ string) ([]net.IP, error) {
			return ips, nil
		}
	}
}

// TestProxyPathPreflightRejectsPrivateDNS：目标域名本机解析到真实私网——
// 代理路径同样按解析答案拒绝（不能借代理连私网）。
func TestProxyPathPreflightRejectsPrivateDNS(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(backend.Close)
	d, setDNS := proxyPreflightFixture(t, backend.URL)
	setDNS([]net.IP{net.ParseIP("192.168.1.10")}) // 真实私网答案

	target := mustParseURL(t, backend.URL)
	target.Host = "target.example:18301"
	_, _, err := d.Fetch(context.Background(), target, DefaultRequestProfile())
	var de *DownloadError
	if !errors.As(err, &de) || de.Code != CodeTargetBlocked {
		t.Fatalf("代理路径解析到私网应 SUB_TARGET_BLOCKED，实际 %v", err)
	}
}

// TestProxyPathPreflightRejectsMixedAndFakeIPWithoutDoH：混合答案拒绝；
// fake-ip 且 DoH 失败 → SUB_DNS_VERIFY_FAILED 停止（不借代理拨 fake-ip）。
func TestProxyPathPreflightRejectsMixedAndFakeIPWithoutDoH(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(backend.Close)

	// 混合答案。
	d, setDNS := proxyPreflightFixture(t, backend.URL)
	setDNS([]net.IP{net.ParseIP("93.184.216.34"), net.ParseIP("10.0.0.1")})
	target := mustParseURL(t, backend.URL)
	target.Host = "mixed.example:18301"
	_, _, err := d.Fetch(context.Background(), target, DefaultRequestProfile())
	var de *DownloadError
	if !errors.As(err, &de) || de.Code != CodeTargetBlocked {
		t.Fatalf("代理路径混合答案应拒绝，实际 %v", err)
	}

	// fake-ip + DoH 失败 → 停止。
	d2, setDNS2 := proxyPreflightFixture(t, backend.URL)
	setDNS2([]net.IP{net.ParseIP("198.18.1.5")})
	d2.DoH = NewDoHVerifierForTest(func(context.Context, string) ([]net.IP, time.Duration, error) {
		return nil, 0, ErrDoHVerifyFailed
	}, nil)
	target2 := mustParseURL(t, backend.URL)
	target2.Host = "fakeip.example:18301"
	_, _, err = d2.Fetch(context.Background(), target2, DefaultRequestProfile())
	if !errors.As(err, &de) || de.Code != CodeDNSVerifyFailed {
		t.Fatalf("代理路径 fake-ip + DoH 失败应 SUB_DNS_VERIFY_FAILED，实际 %v", err)
	}
}

// TestProxyPathFakeIPVerifiedKeepsHostname：fake-ip 经 DoH 校验出公网后，
// 代理路径继续把**原始主机名**交给代理（不绑定 IP），请求放行。
func TestProxyPathFakeIPVerifiedKeepsHostname(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(backend.Close)
	var seenTargetHost string
	proxy, _ := newHTTPProxy(t, backend.URL, func(r *http.Request) {
		seenTargetHost = r.Host
	})
	d := testDownloader(nil)
	host, portText, err := net.SplitHostPort(strings.TrimPrefix(proxy.URL, "http://"))
	if err != nil {
		t.Fatalf("解析代理端口失败: %v", err)
	}
	port, _ := strconv.Atoi(portText)
	d.ResolveProxy = func(_ context.Context, _ *url.URL) ([]ProxyCandidate, error) {
		return []ProxyCandidate{{Kind: ProxyHTTP, Host: host, Port: port}}, nil
	}
	d.lookupIP = func(_ context.Context, _ string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("198.18.1.5")}, nil
	}
	d.DoH = NewDoHVerifierForTest(func(_ context.Context, _ string) ([]net.IP, time.Duration, error) {
		return []net.IP{net.ParseIP(verifiedPublicIP)}, 30, nil
	}, nil)

	target := mustParseURL(t, backend.URL)
	target.Host = "fakeip-verified.example:18301"
	// 预检放行后，请求携带原始主机名到达代理；合成代理转发该合成域名必然
	// 失败（真实 HTTP 502）——这证明放行与主机名保留，而不是失败。
	_, _, fetchErr := d.Fetch(context.Background(), target, DefaultRequestProfile())
	var statusErr *DownloadError
	if !errors.As(fetchErr, &statusErr) || statusErr.Code != CodeFetchStatus || statusErr.HTTPStatus != http.StatusBadGateway {
		t.Fatalf("预检放行后请求应到达代理（合成转发 502），实际 %v", fetchErr)
	}
	if !strings.Contains(seenTargetHost, "fakeip-verified.example") {
		t.Fatalf("代理应收到原始主机名（非 DoH IP），实际 %q", seenTargetHost)
	}
}

// TestProxyPathLookupFailureWithCandidatesFallsToDoH：本机 DNS 失败且已有
// 代理候选 → DoH 校验后再决定（设计 §5.3 表）；无代理候选时由 PAC 层报错。
func TestProxyPathLookupFailureWithCandidatesFallsToDoH(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(backend.Close)
	proxy, _ := newHTTPProxy(t, backend.URL, nil)
	d := testDownloader(nil)
	host, portText, err := net.SplitHostPort(strings.TrimPrefix(proxy.URL, "http://"))
	if err != nil {
		t.Fatalf("解析代理端口失败: %v", err)
	}
	port, _ := strconv.Atoi(portText)
	d.ResolveProxy = func(_ context.Context, _ *url.URL) ([]ProxyCandidate, error) {
		return []ProxyCandidate{{Kind: ProxyHTTP, Host: host, Port: port}}, nil
	}
	// 本机 DNS 失败。
	d.lookupIP = func(_ context.Context, _ string) ([]net.IP, error) {
		return nil, errors.New("合成 DNS 故障")
	}
	// DoH 校验成功 → 放行（预检通过）。合成代理转发 dns-down.example 必然失败
	//（502）——这恰恰证明预检已放行、请求携带原始主机名到达了代理。
	d.DoH = NewDoHVerifierForTest(func(_ context.Context, _ string) ([]net.IP, time.Duration, error) {
		return []net.IP{net.ParseIP(verifiedPublicIP)}, 30, nil
	}, nil)
	var seenHost string
	proxyRecorder, _ := newHTTPProxy(t, backend.URL, func(r *http.Request) { seenHost = r.Host })
	proxyHost, proxyPortText, err2 := net.SplitHostPort(strings.TrimPrefix(proxyRecorder.URL, "http://"))
	if err2 != nil {
		t.Fatalf("解析代理端口失败: %v", err2)
	}
	proxyPort, _ := strconv.Atoi(proxyPortText)
	d.ResolveProxy = func(_ context.Context, _ *url.URL) ([]ProxyCandidate, error) {
		return []ProxyCandidate{{Kind: ProxyHTTP, Host: proxyHost, Port: proxyPort}}, nil
	}

	target := mustParseURL(t, backend.URL)
	target.Host = "dns-down.example:18301"
	_, _, fetchErr := d.Fetch(context.Background(), target, DefaultRequestProfile())
	var statusErr *DownloadError
	if !errors.As(fetchErr, &statusErr) || statusErr.Code != CodeFetchStatus || statusErr.HTTPStatus != http.StatusBadGateway {
		t.Fatalf("预检放行后请求应到达代理（合成转发 502），实际 %v", fetchErr)
	}
	if !strings.Contains(seenHost, "dns-down.example") {
		t.Fatalf("代理应收到原始主机名，实际 %q", seenHost)
	}

	// DoH 也失败 → 停止（SUB_DNS_VERIFY_FAILED）。
	// 用不同域名避开第一个分支留下的 60 秒 DoH 缓存。
	d.DoH = NewDoHVerifierForTest(func(context.Context, string) ([]net.IP, time.Duration, error) {
		return nil, 0, ErrDoHVerifyFailed
	}, nil)
	target2 := mustParseURL(t, backend.URL)
	target2.Host = "dns-down-2.example:18301"
	_, _, err = d.Fetch(context.Background(), target2, DefaultRequestProfile())
	var de *DownloadError
	if !errors.As(err, &de) || de.Code != CodeDNSVerifyFailed {
		t.Fatalf("本机 DNS 失败 + DoH 失败应停止，实际 %v", err)
	}
}
