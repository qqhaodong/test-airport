package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 阶段 A 返工（Qoder 阻断项 5）：acceptance 5 要求的覆盖缺口补齐——
// IPv6 目标、PAC 显式 DIRECT 次序、HTTPS 代理候选、重定向到私网（包级）、
// 引擎重启（桥 EOF → 新解析器恢复）。

// TestDownloadIPv6TargetLiteralRejected：IPv6 私网/回环字面量目标按分类拒绝。
func TestDownloadIPv6TargetLiteralRejected(t *testing.T) {
	cases := []string{
		"http://[::1]:8080/sub",        // 回环
		"http://[fe80::1]:8080/sub",    // 链路本地
		"http://[fd00::1]:8080/sub",    // ULA
		"http://[::ffff:10.0.0.1]/sub", // IPv4-mapped 私网
		"http://[2001:db8::1]/sub",     // IPv6 文档段（与 IPv4 TEST-NET 同口径）
		"http://[64:ff9b::1]/sub",      // NAT64 知名前缀
	}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			d := testDownloader(nil)
			_, _, err := d.Fetch(context.Background(), mustParseURL(t, raw), directProfile())
			var de *DownloadError
			if !errors.As(err, &de) || de.Code != CodeTargetBlocked {
				t.Fatalf("IPv6 非公网字面量目标应拒绝，实际 %v", err)
			}
		})
	}
}

// TestDownloadPACExplicitDirectOrderIsHonored：PAC 候选里显式 DIRECT 不可被
// 跳过——HTTP 代理连接层失败后落到 DIRECT 候选应成功直连。
func TestDownloadPACExplicitDirectOrderIsHonored(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(source.Close)

	d := testDownloader([]string{"127.0.0.1"})
	d.ResolveProxy = func(_ context.Context, _ *url.URL) ([]ProxyCandidate, error) {
		return []ProxyCandidate{
			{Kind: ProxyHTTP, Host: "127.0.0.1", Port: 1}, // 连接层失败
			{Kind: ProxyDirect},                           // PAC 显式 DIRECT
		}, nil
	}
	body, diag, err := d.Fetch(context.Background(), mustParseURL(t, source.URL), DefaultRequestProfile())
	if err != nil {
		t.Fatalf("PAC DIRECT 次序应被遵守: %v", err)
	}
	if !strings.Contains(string(body), "proxies:") {
		t.Fatalf("直连正文不完整: %q", body)
	}
	if diag == nil || diag.ProxyUsed != "direct" {
		t.Fatalf("诊断应记录 direct: %+v", diag)
	}
}

// TestDownloadPACWithoutExplicitDirectNeverDials：候选列表没有显式 DIRECT
// 时绝不直连——全部候选连接层失败 → SUB_PROXY_UNAVAILABLE。
func TestDownloadPACWithoutExplicitDirectNeverDials(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(source.Close)

	d := testDownloader([]string{"127.0.0.1"})
	d.ResolveProxy = func(_ context.Context, _ *url.URL) ([]ProxyCandidate, error) {
		return []ProxyCandidate{
			{Kind: ProxyHTTP, Host: "127.0.0.1", Port: 1},
			{Kind: ProxySOCKS5, Host: "127.0.0.1", Port: 2},
		}, nil
	}
	_, _, err := d.Fetch(context.Background(), mustParseURL(t, source.URL), DefaultRequestProfile())
	var de *DownloadError
	if !errors.As(err, &de) || de.Code != CodeProxyUnavailable {
		t.Fatalf("无显式 DIRECT 不得直连，应 SUB_PROXY_UNAVAILABLE，实际 %v", err)
	}
}

// TestDownloadHTTPSProxyCandidateBuildsTransport：HTTPS 代理候选构建
// https:// 代理端点（诊断记录 https）；证书失败归连接层允许切换候选。
func TestDownloadHTTPSProxyCandidateBuildsTransport(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	}))
	t.Cleanup(backend.Close)
	plainProxy, _ := newHTTPProxy(t, backend.URL, nil)
	plainHost, plainPortText, err := net.SplitHostPort(strings.TrimPrefix(plainProxy.URL, "http://"))
	if err != nil {
		t.Fatalf("解析代理端口失败: %v", err)
	}
	plainPort, _ := strconv.Atoi(plainPortText)

	d := testDownloader([]string{"127.0.0.1"})
	d.ResolveProxy = func(_ context.Context, _ *url.URL) ([]ProxyCandidate, error) {
		return []ProxyCandidate{
			// HTTPS 代理端点实际是纯 HTTP 服务：TLS 握手失败 → 连接层失败切换。
			{Kind: ProxyHTTPS, Host: plainHost, Port: plainPort},
			{Kind: ProxyHTTP, Host: plainHost, Port: plainPort},
		}, nil
	}
	body, diag, err := d.Fetch(context.Background(), mustParseURL(t, backend.URL), DefaultRequestProfile())
	if err != nil {
		t.Fatalf("HTTPS 候选失败后应切到 HTTP 候选成功: %v", err)
	}
	if !strings.Contains(string(body), "proxies:") {
		t.Fatalf("正文不完整: %q", body)
	}
	if diag == nil || diag.ProxyUsed != "http" {
		t.Fatalf("最终诊断应记录实际使用的 http 候选: %+v", diag)
	}
}

// TestDownloadRedirectToPrivateRejected：包级回归——重定向到私网字面量
// 按安全策略拒绝（与 api 层 TestFetchRedirectToPrivateTargetBlocked 同口径）。
func TestDownloadRedirectToPrivateRejected(t *testing.T) {
	// 源站是回环 httptest，302 到私网字面量。
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://10.0.0.5/sub", http.StatusFound)
	}))
	t.Cleanup(source.Close)

	d := testDownloader([]string{"127.0.0.1"})
	_, _, err := d.Fetch(context.Background(), mustParseURL(t, source.URL), directProfile())
	var de *DownloadError
	if !errors.As(err, &de) || de.Code != CodeTargetBlocked {
		t.Fatalf("重定向到私网应 SUB_TARGET_BLOCKED，实际 %v", err)
	}
}

// TestProxyBridgeEngineRestartEndsOldResolver：引擎重启 = 旧桥 EOF、新桥重建——
// 旧解析器在 EOF 后立即失败（不挂起），新解析器独立工作。
func TestProxyBridgeEngineRestartEndsOldResolver(t *testing.T) {
	oldRequests := newMemPipe()
	oldResponses := &blockingThenClosePipe{release: make(chan struct{})}
	oldResolver := NewPipeProxyResolver(oldResponses, oldRequests)
	oldResolver.Start()

	done := make(chan error, 1)
	go func() {
		_, err := oldResolver.ResolveProxy(context.Background(), mustBridgeURL(t, "https://sub.example/feed"))
		done <- err
	}()
	frame, err := oldRequests.ReadFrame()
	if err != nil {
		t.Fatalf("旧解析器未发出请求帧: %v", err)
	}
	var request proxyResolveRequest
	if json.Unmarshal(frame, &request) != nil || request.ID == "" {
		t.Fatalf("旧解析器的请求帧无效: %q", frame)
	}
	close(oldResponses.release)
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "已关闭") || strings.Contains(err.Error(), "超时") {
			t.Fatalf("引擎重启（EOF）后旧解析器在途请求应因通道关闭立即失败，实际 %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("旧解析器未随 EOF 结束")
	}

	// 新一代解析器独立工作（EOF 不传染）。
	newRequests := newMemPipe()
	newResponses := newMemPipe()
	newResolver := NewPipeProxyResolver(newResponses, newRequests)
	newResolver.Start()
	go func() {
		frame, err := newRequests.ReadFrame()
		if err != nil {
			return
		}
		var request proxyResolveRequest
		if json.Unmarshal(frame, &request) != nil || request.ID == "" {
			return
		}
		response, _ := json.Marshal(proxyResolveResponse{V: ProxyBridgeVersion, ID: request.ID, Candidates: []ProxyCandidate{{Kind: ProxyDirect}}})
		_ = newResponses.WriteFrame(response)
	}()
	if _, err := newResolver.ResolveProxy(context.Background(), mustBridgeURL(t, "https://sub.example/feed")); err != nil {
		t.Fatalf("重启后新解析器应正常工作: %v", err)
	}
}

// blockingThenClosePipe 阻塞到 release 关闭后返回 EOF（模拟所属进程退出）。
type blockingThenClosePipe struct {
	release chan struct{}
}

func (p *blockingThenClosePipe) ReadFrame() ([]byte, error) {
	<-p.release
	return nil, errors.New("EOF")
}
