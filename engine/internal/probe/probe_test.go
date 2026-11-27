package probe

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// newHTTPProxy 起一个真实的 HTTP CONNECT 代理（本地桩），用来验证"经 listener 出去"。
func newHTTPProxy(t *testing.T) (string, func()) {
	t.Helper()
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			http.Error(w, "only CONNECT", http.StatusMethodNotAllowed)
			return
		}
		upstream, err := net.DialTimeout("tcp", r.Host, time.Second)
		if err != nil {
			http.Error(w, "dial failed", http.StatusBadGateway)
			return
		}
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "no hijack", http.StatusInternalServerError)
			_ = upstream.Close()
			return
		}
		client, _, err := hijacker.Hijack()
		if err != nil {
			_ = upstream.Close()
			return
		}
		_, _ = client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
		go func() { _, _ = io.Copy(upstream, client); _ = upstream.Close() }()
		_, _ = io.Copy(client, upstream)
		_ = client.Close()
	})}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	go func() { _ = server.Serve(listener) }()
	return listener.Addr().String(), func() { _ = server.Close() }
}

// newSOCKS5Server 起一个无认证 SOCKS5 桩，验证 RFC 1928 握手实现。
func newSOCKS5Server(t *testing.T) (string, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				head := make([]byte, 3)
				if _, err := io.ReadFull(c, head); err != nil {
					return
				}
				_, _ = c.Write([]byte{0x05, 0x00})
				request := make([]byte, 4)
				if _, err := io.ReadFull(c, request); err != nil {
					return
				}
				var host string
				switch request[3] {
				case 0x01:
					raw := make([]byte, 4)
					if _, err := io.ReadFull(c, raw); err != nil {
						return
					}
					host = net.IP(raw).String()
				case 0x03:
					length := make([]byte, 1)
					if _, err := io.ReadFull(c, length); err != nil {
						return
					}
					raw := make([]byte, int(length[0]))
					if _, err := io.ReadFull(c, raw); err != nil {
						return
					}
					host = string(raw)
				default:
					return
				}
				portRaw := make([]byte, 2)
				if _, err := io.ReadFull(c, portRaw); err != nil {
					return
				}
				target := net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(portRaw))))
				upstream, err := net.DialTimeout("tcp", target, time.Second)
				if err != nil {
					_, _ = c.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
					return
				}
				defer func() { _ = upstream.Close() }()
				_, _ = c.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
				go func() { _, _ = io.Copy(upstream, c) }()
				_, _ = io.Copy(c, upstream)
			}(conn)
		}
	}()
	return listener.Addr().String(), func() { _ = listener.Close() }
}

func newTarget(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/ip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ip":"203.0.113.9"}`))
	})
	mux.HandleFunc("/ip2", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("203.0.113.9"))
	})
	mux.HandleFunc("/ip-other", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("198.51.100.4"))
	})
	mux.HandleFunc("/headers", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"headers":{"Host":"target","User-Agent":"ipcheck"}}`))
	})
	mux.HandleFunc("/headers-leak", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"headers":{"Host":"target","X-Forwarded-For":"1.2.3.4"}}`))
	})
	// 反例：头回显接口自己就挂了，不能因为"没看到泄漏"就判 ok
	mux.HandleFunc("/headers-500", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	mux.HandleFunc("/headers-empty", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/headers-html", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html><body>login</body></html>"))
	})
	mux.HandleFunc("/ai-ok", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("fl=1\nloc=JP\n"))
	})
	mux.HandleFunc("/ai-blocked", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "blocked", http.StatusMethodNotAllowed)
	})
	mux.HandleFunc("/ai-feature", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("User-agent: *\n# chatgpt robots\n"))
	})
	mux.HandleFunc("/ai-empty", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/ai-redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/login", http.StatusFound)
	})
	// 先写半个响应体再挂住：客户端读正文会超时
	mux.HandleFunc("/slow-body", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1024")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("chatgpt"))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		time.Sleep(500 * time.Millisecond)
	})
	mux.HandleFunc("/speed", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(make([]byte, 200_000))
	})
	// 测速反例：接口出错、空响应、正文被截断
	mux.HandleFunc("/speed-500", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	mux.HandleFunc("/speed-empty", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/speed-truncated", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1024")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(make([]byte, 16))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		// 提前返回，让客户端读到 unexpected EOF
	})
	// 出口 IP 反例：出错、非 IP、非 JSON
	mux.HandleFunc("/ip-500", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	mux.HandleFunc("/ip-html", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<html><body>not an ip</body></html>"))
	})
	mux.HandleFunc("/ip-empty", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	// 正文只来一半就断：里面恰好有可解析的 IP，但读取错误绝不能被忽略。
	mux.HandleFunc("/ip-broken-body", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1024")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ip":"203.0.113.9"}`))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	})
	// 响应超过 8 KiB 上限：被截断的响应不是完整证据。
	mux.HandleFunc("/ip-oversize", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 9000)))
	})
	// 干净 EOF 但样本明显不足（分块传输、没有 Content-Length）：旧实现会当成成功。
	mux.HandleFunc("/speed-short-chunked", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		_, _ = w.Write(make([]byte, 16))
	})
	// 多送 1 个字节：同样不是期望样本。
	mux.HandleFunc("/speed-oversize", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(make([]byte, 200_001))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server
}

func TestExitIPThroughHTTPConnect(t *testing.T) {
	target := newTarget(t)
	proxyAddr, closeProxy := newHTTPProxy(t)
	defer closeProxy()

	client := HTTPClient(HTTPProxyDialer{Addr: proxyAddr, Timeout: 2 * time.Second}, 2*time.Second)
	evidence := ExitIP(context.Background(), client, target.URL+"/ip")
	if evidence.Status != StatusOK {
		t.Fatalf("应判定 ok，实际 %s（%s）", evidence.Status, evidence.Detail)
	}
	if evidence.IP != "203.0.113.9" {
		t.Fatalf("出口 IP 解析错误: %q", evidence.IP)
	}
}

func TestExitIPThroughSOCKS5(t *testing.T) {
	target := newTarget(t)
	proxyAddr, closeProxy := newSOCKS5Server(t)
	defer closeProxy()

	client := HTTPClient(SOCKS5Dialer{Addr: proxyAddr, Timeout: 2 * time.Second}, 2*time.Second)
	evidence := ExitIP(context.Background(), client, target.URL+"/ip2")
	if evidence.Status != StatusOK || evidence.IP != "203.0.113.9" {
		t.Fatalf("SOCKS5 路径应拿到同一出口: %+v", evidence)
	}
}

func TestClassifyMarkers(t *testing.T) {
	target := newTarget(t)
	proxyAddr, closeProxy := newHTTPProxy(t)
	defer closeProxy()
	client := HTTPClient(HTTPProxyDialer{Addr: proxyAddr, Timeout: 2 * time.Second}, 2*time.Second)
	ctx := context.Background()

	ok := Classify(ctx, client, Endpoint{Name: "ai", URL: target.URL + "/ai-ok", OKBody: []string{"loc="}})
	if ok.Status != StatusOK {
		t.Fatalf("200 且命中服务特征应判 ok: %+v", ok)
	}

	restricted := Classify(ctx, client, Endpoint{
		Name:   "ai",
		URL:    target.URL + "/ai-ok",
		OKBody: []string{"loc="},
		Markers: []Marker{{
			Status:       StatusRestricted,
			BodyContains: []string{"unsupported_country"},
		}},
	})
	if restricted.Status != StatusOK {
		t.Fatalf("标记不命中时不应误判: %+v", restricted)
	}

	blocked := Classify(ctx, client, Endpoint{
		Name: "ai",
		URL:  target.URL + "/ai-blocked",
		Markers: []Marker{{
			Status:     StatusBlocked,
			HTTPStatus: []int{405},
			Detail:     "被拒绝",
		}},
	})
	if blocked.Status != StatusBlocked || blocked.HTTPStatus != http.StatusMethodNotAllowed {
		t.Fatalf("按状态码判 blocked 失败: %+v", blocked)
	}
}

func TestClassifyTimeoutAndDNSErrorAreUnknown(t *testing.T) {
	proxyAddr, closeProxy := newHTTPProxy(t)
	defer closeProxy()
	client := HTTPClient(HTTPProxyDialer{Addr: proxyAddr, Timeout: 2 * time.Second}, 60*time.Millisecond)

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		_, _ = w.Write([]byte("late"))
	}))
	defer slow.Close()

	timeout := Classify(context.Background(), client, Endpoint{URL: slow.URL})
	if timeout.Status != StatusUnknown {
		t.Fatalf("超时必须判 unknown，不能当成可用: %+v", timeout)
	}
	if !strings.Contains(timeout.Detail, "超时") {
		t.Fatalf("错误原因应可读: %q", timeout.Detail)
	}

	dnsClient := HTTPClient(DialerFunc(func(context.Context, string, string) (net.Conn, error) {
		return nil, fmt.Errorf("dial tcp: lookup nope.invalid: no such host")
	}), time.Second)
	dns := Classify(context.Background(), dnsClient, Endpoint{URL: "http://nope.invalid/"})
	if dns.Status != StatusUnknown || !strings.Contains(dns.Detail, "DNS") {
		t.Fatalf("DNS 失败应如实标注: %+v", dns)
	}
}

func TestPurityDetectsMismatchAndHeaderLeak(t *testing.T) {
	target := newTarget(t)
	proxyAddr, closeProxy := newHTTPProxy(t)
	defer closeProxy()
	client := HTTPClient(HTTPProxyDialer{Addr: proxyAddr, Timeout: 2 * time.Second}, 2*time.Second)
	ctx := context.Background()

	consistent := Purity(ctx, client, target.URL+"/ip", target.URL+"/ip2", target.URL+"/headers")
	if consistent.Status != StatusOK {
		t.Fatalf("出口一致且无泄漏应判 ok: %+v", consistent)
	}

	mismatch := Purity(ctx, client, target.URL+"/ip", target.URL+"/ip-other", "")
	if mismatch.Status != StatusRestricted {
		t.Fatalf("两个接口出口不同必须判 restricted: %+v", mismatch)
	}

	leak := Purity(ctx, client, target.URL+"/ip", target.URL+"/ip2", target.URL+"/headers-leak")
	if leak.Status != StatusRestricted || !strings.Contains(leak.Detail, "x-forwarded-for") {
		t.Fatalf("代理头泄漏应被识别: %+v", leak)
	}
}

func TestSpeedReportsThroughput(t *testing.T) {
	target := newTarget(t)
	proxyAddr, closeProxy := newHTTPProxy(t)
	defer closeProxy()
	client := HTTPClient(HTTPProxyDialer{Addr: proxyAddr, Timeout: 2 * time.Second}, 5*time.Second)

	evidence := Speed(context.Background(), client, target.URL+"/speed", 200_000)
	if evidence.Status != StatusOK || evidence.Mbps <= 0 {
		t.Fatalf("测速应给出正数带宽: %+v", evidence)
	}
}

// 审查意见的反例集：2xx 不等于可用，3xx 不等于可用，读不到正文也不等于可用。
func TestClassifyRequiresPositiveEvidence(t *testing.T) {
	target := newTarget(t)
	proxyAddr, closeProxy := newHTTPProxy(t)
	defer closeProxy()
	client := HTTPClient(HTTPProxyDialer{Addr: proxyAddr, Timeout: 2 * time.Second}, 2*time.Second)
	ctx := context.Background()

	cases := []struct {
		name     string
		endpoint Endpoint
		detail   string
	}{
		{
			name:     "200 空页面",
			endpoint: Endpoint{Name: "ai", URL: target.URL + "/ai-empty", OKBody: []string{"chatgpt"}},
			detail:   "缺少服务特征",
		},
		{
			name:     "200 命中服务特征",
			endpoint: Endpoint{Name: "ai", URL: target.URL + "/ai-feature", OKBody: []string{"chatgpt"}},
			detail:   "命中服务特征",
		},
		{
			name:     "302 跳登录页",
			endpoint: Endpoint{Name: "ai", URL: target.URL + "/ai-redirect", OKBody: []string{"chatgpt"}},
			detail:   "重定向",
		},
		{
			name:     "未配置服务特征",
			endpoint: Endpoint{Name: "ai", URL: target.URL + "/ai-feature"},
			detail:   "未配置服务特征",
		},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			evidence := Classify(ctx, client, item.endpoint)
			wantOK := item.detail == "命中服务特征"
			if wantOK && evidence.Status != StatusOK {
				t.Fatalf("应判 ok: %+v", evidence)
			}
			if !wantOK {
				if evidence.Status != StatusUnknown {
					t.Fatalf("证据不足必须判 unknown，实际 %s（%s）", evidence.Status, evidence.Detail)
				}
				if !strings.Contains(evidence.Detail, item.detail) {
					t.Fatalf("详情应说明原因 %q，实际 %q", item.detail, evidence.Detail)
				}
			}
		})
	}
}

// 正文读到一半被掐：状态码已经是 200，但没有完整证据。
func TestClassifyBodyReadErrorIsUnknown(t *testing.T) {
	target := newTarget(t)
	proxyAddr, closeProxy := newHTTPProxy(t)
	defer closeProxy()
	client := HTTPClient(HTTPProxyDialer{Addr: proxyAddr, Timeout: 2 * time.Second}, 60*time.Millisecond)

	evidence := Classify(context.Background(), client, Endpoint{
		Name:   "ai",
		URL:    target.URL + "/slow-body",
		OKBody: []string{"chatgpt"},
	})
	if evidence.Status != StatusUnknown {
		t.Fatalf("正文读取失败必须 unknown: %+v", evidence)
	}
	if !strings.Contains(evidence.Detail, "读取失败") && !strings.Contains(evidence.Detail, "超时") {
		t.Fatalf("应说明读取失败/超时: %q", evidence.Detail)
	}
}

// 头回显接口自己失败时，不能因为"没看到泄漏"就判 ok。
func TestPurityRefusesWhenHeaderEchoUnusable(t *testing.T) {
	target := newTarget(t)
	proxyAddr, closeProxy := newHTTPProxy(t)
	defer closeProxy()
	client := HTTPClient(HTTPProxyDialer{Addr: proxyAddr, Timeout: 2 * time.Second}, 2*time.Second)
	ctx := context.Background()

	for _, path := range []string{"/headers-500", "/headers-empty", "/headers-html"} {
		evidence := Purity(ctx, client, target.URL+"/ip", target.URL+"/ip2", target.URL+path)
		if evidence.Status != StatusUnknown {
			t.Fatalf("%s 无法验证泄漏时必须 unknown，实际 %s（%s）", path, evidence.Status, evidence.Detail)
		}
	}
}

// CONNECT 桩"接受连接但永不响应"：握手必须受超时约束，不能永久阻塞。
func TestHTTPConnectHandshakeTimesOut(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	defer func() { _ = listener.Close() }()
	accepted := make(chan net.Conn, 4)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			accepted <- conn // 收下连接，一个字节都不回
		}
	}()

	dialer := HTTPProxyDialer{Addr: listener.Addr().String(), Timeout: 150 * time.Millisecond}
	started := time.Now()
	_, err = dialer.DialContext(context.Background(), "tcp", "example.com:443")
	elapsed := time.Since(started)
	if err == nil {
		t.Fatal("对端不响应时握手必须失败")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("握手没有受超时约束，耗时 %s", elapsed)
	}
	// 客户端连接必须被关掉：一直读到 EOF；如果只是超时，说明连接还挂着。
	select {
	case conn := <-accepted:
		defer func() { _ = conn.Close() }()
		_ = conn.SetReadDeadline(time.Now().Add(700 * time.Millisecond))
		buffer := make([]byte, 4096)
		var lastErr error
		for {
			_, readErr := conn.Read(buffer)
			if readErr != nil {
				lastErr = readErr
				break
			}
		}
		if netErr, ok := lastErr.(net.Error); ok && netErr.Timeout() {
			t.Fatal("客户端连接没有被关闭（仍在等对端数据）")
		}
	case <-time.After(time.Second):
		t.Fatal("桩没有收到连接")
	}
}

// ctx 取消必须立刻打断握手（模拟任务被取消 / 引擎退出）。
func TestHTTPConnectHandshakeHonoursCancel(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	defer func() { _ = listener.Close() }()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn // 保持打开、不响应
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	dialer := HTTPProxyDialer{Addr: listener.Addr().String(), Timeout: 30 * time.Second}
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	started := time.Now()
	if _, err := dialer.DialContext(ctx, "tcp", "example.com:443"); err == nil {
		t.Fatal("取消后握手必须失败")
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("取消没有打断握手，耗时 %s", elapsed)
	}
}

// 出口 IP：拿不到可解析地址就不能判 ok。
func TestExitIPRejectsUnusableResponses(t *testing.T) {
	target := newTarget(t)
	proxyAddr, closeProxy := newHTTPProxy(t)
	defer closeProxy()
	client := HTTPClient(HTTPProxyDialer{Addr: proxyAddr, Timeout: 2 * time.Second}, 2*time.Second)
	ctx := context.Background()

	for _, item := range []struct {
		name   string
		url    string
		detail string
	}{
		{"接口返回 500", target.URL + "/ip-500", "HTTP 500"},
		{"200 但不是 IP", target.URL + "/ip-html", "没有返回可解析的地址"},
		{"200 空响应", target.URL + "/ip-empty", "没有返回可解析的地址"},
	} {
		t.Run(item.name, func(t *testing.T) {
			evidence := ExitIP(ctx, client, item.url)
			if evidence.Status != StatusUnknown {
				t.Fatalf("证据不足必须 unknown，实际 %+v", evidence)
			}
			if !strings.Contains(evidence.Detail, item.detail) {
				t.Fatalf("详情应说明 %q，实际 %q", item.detail, evidence.Detail)
			}
		})
	}
}

// 测速：没读到数据、正文被截断、接口出错都不能给带宽数字。
func TestSpeedRejectsUnusableResponses(t *testing.T) {
	target := newTarget(t)
	proxyAddr, closeProxy := newHTTPProxy(t)
	defer closeProxy()
	client := HTTPClient(HTTPProxyDialer{Addr: proxyAddr, Timeout: 2 * time.Second}, 2*time.Second)
	ctx := context.Background()

	for _, item := range []struct {
		name   string
		url    string
		detail string
	}{
		{"接口返回 500", target.URL + "/speed-500", "HTTP 500"},
		{"空响应", target.URL + "/speed-empty", "没有读到数据"},
		{"正文被截断", target.URL + "/speed-truncated", ""},
	} {
		t.Run(item.name, func(t *testing.T) {
			evidence := Speed(ctx, client, item.url, 200_000)
			if evidence.Status != StatusUnknown {
				t.Fatalf("证据不足必须 unknown，实际 %+v", evidence)
			}
			if evidence.Mbps != 0 {
				t.Fatalf("不该给出带宽数字: %+v", evidence)
			}
			if item.detail != "" && !strings.Contains(evidence.Detail, item.detail) {
				t.Fatalf("详情应说明 %q，实际 %q", item.detail, evidence.Detail)
			}
		})
	}
}

// 响应体读取错误 / 被截断时，即使正文里有可解析的 IP 也不能判 ok。
func TestExitIPRejectsIncompleteBodies(t *testing.T) {
	target := newTarget(t)
	proxyAddr, closeProxy := newHTTPProxy(t)
	defer closeProxy()
	client := HTTPClient(HTTPProxyDialer{Addr: proxyAddr, Timeout: 2 * time.Second}, 2*time.Second)

	for _, item := range []struct {
		name   string
		url    string
		detail string
	}{
		{"正文读到一半连接被掐", target.URL + "/ip-broken-body", "响应体"},
		{"响应超过读取上限", target.URL + "/ip-oversize", "响应体"},
	} {
		t.Run(item.name, func(t *testing.T) {
			evidence := ExitIP(context.Background(), client, item.url)
			if evidence.Status != StatusUnknown {
				t.Fatalf("响应不完整必须 unknown，实际 %+v", evidence)
			}
			if evidence.IP != "" {
				t.Fatalf("响应不完整不该给出 IP: %+v", evidence)
			}
			if !strings.Contains(evidence.Detail, item.detail) {
				t.Fatalf("详情应说明响应体问题，实际 %q", evidence.Detail)
			}
		})
	}
}

// 样本不完整 / 超出期望长度 / 未配置 expectedBytes 都不能折算成带宽。
func TestSpeedRequiresCompleteExpectedSample(t *testing.T) {
	target := newTarget(t)
	proxyAddr, closeProxy := newHTTPProxy(t)
	defer closeProxy()
	client := HTTPClient(HTTPProxyDialer{Addr: proxyAddr, Timeout: 2 * time.Second}, 2*time.Second)

	for _, item := range []struct {
		name  string
		url   string
		bytes int
	}{
		{"干净 EOF 但只发 16 字节", target.URL + "/speed-short-chunked", 200_000},
		{"多送 1 字节", target.URL + "/speed-oversize", 200_000},
		{"期望样本与服务端声明不符", target.URL + "/speed", 100_000},
		{"未配置 expectedBytes", target.URL + "/speed", 0},
	} {
		t.Run(item.name, func(t *testing.T) {
			evidence := Speed(context.Background(), client, item.url, item.bytes)
			if evidence.Status != StatusUnknown {
				t.Fatalf("样本不完整必须 unknown，实际 %+v", evidence)
			}
			if evidence.Mbps != 0 {
				t.Fatalf("不该给出带宽数字: %+v", evidence)
			}
		})
	}
}

// 测速超时同样只能是 unknown，不能折算成"慢但可用"。
func TestSpeedTimeoutIsUnknown(t *testing.T) {
	proxyAddr, closeProxy := newHTTPProxy(t)
	defer closeProxy()
	client := HTTPClient(HTTPProxyDialer{Addr: proxyAddr, Timeout: 2 * time.Second}, 60*time.Millisecond)

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		time.Sleep(400 * time.Millisecond)
		_, _ = w.Write(make([]byte, 4096))
	}))
	defer slow.Close()

	evidence := Speed(context.Background(), client, slow.URL, 4096)
	if evidence.Status != StatusUnknown {
		t.Fatalf("测速超时必须 unknown: %+v", evidence)
	}
	if evidence.Mbps != 0 {
		t.Fatalf("超时不该给出带宽: %+v", evidence)
	}
}
