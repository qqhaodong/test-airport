package subscription

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// 阶段 A 返工（Qoder 阻断项 2）：
// 1. 生产主端点真实解析公开 example.com 的 A/AAAA（唯一允许的外网查询，
//    无凭据、无订阅数据）；
// 2. 主端点返回非 JSON（如 8.8.8.8/dns-query + JSON Accept 的 HTML 400）
//    时必须切到至多一个备用并成功；
// 3. 不依赖外网的确定性合成测试照旧保留。

// TestDoHProductionEndpointResolvesExampleCom 是真实网络测试（唯一允许的外网查询：
// 公开 example.com、无凭据、不含任何订阅数据）：
//   - 生产主端点必须真的按 JSON 路径解析 A 与 AAAA；
//   - 端到端 Verify 只经主端点也要成功。
//
// 跳过只针对「传输层不可达」（DNS/连接/TLS 握手/超时）；端点给出了响应但内容
// 不合规（例如 Qoder 阻断项 2 复现的 HTML 400）判失败——不能把不兼容说成跳过，
// 也不能因为一次瞬时连接失败就把门禁变红。
func TestDoHProductionEndpointResolvesExampleCom(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	answerA, err := queryDoHEndpoint(ctx, dohPrimary, "example.com", "A")
	if err != nil {
		if isTransientDoHTransportError(err) {
			t.Skipf("外网不可达，跳过生产端点连通性测试: %v", err)
		}
		t.Fatalf("生产 DoH 主端点 A 查询失败（路径/格式不兼容）: %v", err)
	}
	if len(answerA.ips) == 0 {
		t.Fatal("A 查询应返回至少一个地址")
	}
	for _, ip := range answerA.ips {
		if IsForbiddenTargetIP(ip) {
			t.Fatalf("DoH 结果必须全部为公网地址，实际 %s", ip)
		}
	}

	// AAAA 与 A 走同一条 JSON 路径：连接层偶发失败只重试一次；端点给出合规响应
	// 却没有 AAAA、或连续两次都失败，仍然判失败（不把不兼容降级成跳过）。
	answer6, err6 := queryDoHEndpoint(ctx, dohPrimary, "example.com", "AAAA")
	if err6 != nil && isTransientDoHTransportError(err6) {
		answer6, err6 = queryDoHEndpoint(ctx, dohPrimary, "example.com", "AAAA")
	}
	if err6 != nil {
		if isTransientDoHTransportError(err6) {
			t.Skipf("外网不可达，跳过生产端点 AAAA 连通性测试: %v", err6)
		}
		t.Fatalf("生产 DoH 主端点 AAAA 查询失败（路径/格式不兼容）: %v", err6)
	}
	if !hasIPv6(answer6.ips) {
		t.Fatalf("AAAA 查询应返回 IPv6 地址，实际 %v", answer6.ips)
	}

	// 端到端：新建校验器经主端点取到可用公网答案。这里**不**再判 Skip：
	// Verify 对外只返回哨兵 ErrDoHVerifyFailed（已收敛掉传输层原因），且上面
	// A/AAAA 直查刚刚证明端点可达——此时端到端仍失败即是真实缺陷，必须暴露。
	verifier := NewDoHVerifier()
	ips, err := verifier.Verify(ctx, "example.com")
	if err != nil {
		t.Fatalf("生产 DoH 主端点应对公开 example.com 解析成功: %v", err)
	}
	if len(ips) == 0 {
		t.Fatal("应返回至少一个公网地址")
	}
	for _, ip := range ips {
		if IsForbiddenTargetIP(ip) {
			t.Fatalf("DoH 结果必须全部为公网地址，实际 %s", ip)
		}
	}
}

// hasIPv6 判断结果集里是否含 IPv6 地址。
func hasIPv6(ips []net.IP) bool {
	for _, ip := range ips {
		if ip.To4() == nil {
			return true
		}
	}
	return false
}

// isTransientDoHTransportError 只认「根本没拿到 HTTP 响应」的传输层失败：
// DNS 解析失败、拨号被拒/重置/不可达、TLS 握手失败、超时与取消。
// 端点返回了 3xx 重定向、HTTP 错误码或不合规 JSON 属于真实不兼容，必须判失败。
//
// 关键点：net/http 把所有失败（含 CheckRedirect 拒绝重定向）都包成 *url.Error，
// 而 *url.Error 实现了 Timeout()/Temporary() 因而满足 net.Error。所以**不能**用
// 笼统的 errors.As(err, *net.Error) 分类——那会把「端点改成重定向」误判成
// 「外网不可达」而 Skip（返工前正是这个缺陷）。这里先按重定向哨兵排除，再逐层
// 剥开 *url.Error，只对具体传输层类型判 true。
func isTransientDoHTransportError(err error) bool {
	if err == nil {
		return false
	}
	// 重定向被拒＝端点给了响应但不合规：与 Go 版本如何包装无关，恒判失败。
	if errors.Is(err, errDoHRedirectNotAllowed) {
		return false
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Err == nil {
			return false
		}
		// 剥到内层再分类：内层才是 *net.DNSError / *net.OpError / TLS 错误。
		return isTransientDoHTransportError(urlErr.Err)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	// 对端在 TLS/HTTP 读取中直接关闭连接（EOF）属于传输层不可达；
	// 端点返回的响应内容问题会走解析分支，不会落地成 EOF。
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return true
	}
	// 拨号阶段失败：connection refused / reset / network unreachable / i/o timeout。
	// *net.OpError 同样实现 net.Error，必须按 Op 收窄，不能笼统匹配。
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return true
	}
	// TLS 握手与证书校验失败：crypto/tls、crypto/x509 的错误类型分散且部分不导出，
	// 这里只按稳定措辞识别（不匹配任何端点地址、查询名或响应内容）。
	message := strings.ToLower(err.Error())
	for _, marker := range []string{"tls handshake", "tls:", "x509:", "certificate"} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

// TestDoHRedirectFailsNotSkipped 确定性回归（返工阻断项 1）：端点返回 3xx 时
// 必须判失败，且不能被分类成「外网不可达」而 Skip。net/http 会用 *url.Error
// （满足 net.Error）包装 CheckRedirect 的拒绝，返工前该包装让三处 Skip 在生产
// 端点迁移为重定向时静默放行。
func TestDoHRedirectFailsNotSkipped(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Status":0,"Answer":[{"name":"example.com.","type":1,"TTL":300,"data":"93.184.216.34"}]}`))
	}))
	t.Cleanup(target.Close)
	redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.RequestURI(), http.StatusFound)
	}))
	t.Cleanup(redirecting.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 单端点：3xx 必须失败，且不得进入可 Skip 集合。
	_, err := queryDoHEndpoint(ctx, dohEndpoint{baseURL: redirecting.URL + "/resolve"}, "example.com", "A")
	if !errors.Is(err, ErrDoHVerifyFailed) {
		t.Fatalf("端点返回 302 必须失败（ErrDoHVerifyFailed），实际 %v", err)
	}
	if isTransientDoHTransportError(err) {
		t.Fatalf("3xx 属于真实不兼容，不能被当作外网不可达而 Skip: %v", err)
	}
	// 分类器必须看到 *url.Error 且不因它满足 net.Error 就返回 true（反向对照）。
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		t.Fatalf("net/http 应把重定向拒绝包成 *url.Error，实际 %T: %v", err, err)
	}

	// 端到端：主备都是重定向端点 → 校验失败（不是跳过，也不跟随到目标）。
	originalPrimary, originalSecondary := dohPrimary, dohSecondary
	dohPrimary = dohEndpoint{baseURL: redirecting.URL + "/resolve"}
	dohSecondary = dohEndpoint{baseURL: redirecting.URL + "/dns-query"}
	t.Cleanup(func() {
		dohPrimary = originalPrimary
		dohSecondary = originalSecondary
	})
	if _, verifyErr := NewDoHVerifier().Verify(ctx, "example.com"); !errors.Is(verifyErr, ErrDoHVerifyFailed) {
		t.Fatalf("端点持续重定向时校验必须失败，实际 %v", verifyErr)
	}
}

// TestDoHIncompatibleResponseFailsNotSkipped 确定性回归：端点回了 200 但内容
// 不合规（NXDOMAIN、字段类型错、非 JSON、地址非法）一律失败，且都不可 Skip。
func TestDoHIncompatibleResponseFailsNotSkipped(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"NXDOMAIN", `{"Status":3,"Answer":[]}`},
		{"SERVFAIL 带答案", `{"Status":2,"Answer":[{"name":"example.com.","type":1,"TTL":300,"data":"93.184.216.34"}]}`},
		{"字段类型不符", `{"Status":"ok","Answer":[]}`},
		{"完全不是 JSON", "<!DOCTYPE html><html><title>Error 400</title></html>"},
		{"地址不可解析", `{"Status":0,"Answer":[{"name":"example.com.","type":1,"TTL":300,"data":"not-an-ip"}]}`},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/dns-json")
				_, _ = w.Write([]byte(testCase.body))
			}))
			t.Cleanup(server.Close)

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := queryDoHEndpoint(ctx, dohEndpoint{baseURL: server.URL + "/resolve"}, "example.com", "A")
			if !errors.Is(err, ErrDoHVerifyFailed) {
				t.Fatalf("%s 必须失败，实际 %v", testCase.name, err)
			}
			if isTransientDoHTransportError(err) {
				t.Fatalf("%s 是端点给出的不合规响应，不能 Skip: %v", testCase.name, err)
			}
		})
	}
}

// TestDoHUnreachableEndpointIsTransient 确定性回归：真实拨号失败（端口无监听）
// 才是可 Skip 的传输层不可达——反向对照，防止把分类器改成「永不 Skip」后
// 真实断网也判失败。
func TestDoHUnreachableEndpointIsTransient(t *testing.T) {
	// 先占端口再释放：保证该地址没有监听者，拨号必然被拒（不依赖外网）。
	listener, listenErr := net.Listen("tcp", "127.0.0.1:0")
	if listenErr != nil {
		t.Fatalf("分配回环端口失败: %v", listenErr)
	}
	addr := listener.Addr().String()
	if closeErr := listener.Close(); closeErr != nil {
		t.Fatalf("释放回环端口失败: %v", closeErr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := queryDoHEndpoint(ctx, dohEndpoint{baseURL: "http://" + addr + "/resolve"}, "example.com", "A")
	if !errors.Is(err, ErrDoHVerifyFailed) {
		t.Fatalf("不可达端点必须返回 ErrDoHVerifyFailed，实际 %v", err)
	}
	if !isTransientDoHTransportError(err) {
		t.Fatalf("真实拨号失败应可判定为传输层不可达（允许 Skip），实际 %v", err)
	}
}

// TestDoHProductionJSONPathParsesAAAA 是不依赖外网的确定性回归：
// 生产 JSON 路径必须按 type=1 / type=28 分别解析 A 与 AAAA 并合并结果；
// 主端点成功时不得再请求备用端点（备用只用于失败兜底）。
func TestDoHProductionJSONPathParsesAAAA(t *testing.T) {
	secondaryCalled := false
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/dns-json" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		switch r.URL.Query().Get("type") {
		case "A":
			_, _ = w.Write([]byte(`{"Status":0,"Answer":[{"name":"example.com.","type":1,"TTL":300,"data":"93.184.216.34"}]}`))
		case "AAAA":
			_, _ = w.Write([]byte(`{"Status":0,"Answer":[{"name":"example.com.","type":28,"TTL":120,"data":"2606:2800:220:1:248:1893:25c8:1946"}]}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(primary.Close)
	secondary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		secondaryCalled = true
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(secondary.Close)

	originalPrimary, originalSecondary := dohPrimary, dohSecondary
	dohPrimary = dohEndpoint{baseURL: primary.URL + "/resolve"}
	dohSecondary = dohEndpoint{baseURL: secondary.URL + "/dns-query"}
	t.Cleanup(func() {
		dohPrimary = originalPrimary
		dohSecondary = originalSecondary
	})

	verifier := NewDoHVerifier()
	ips, err := verifier.Verify(context.Background(), "example.com")
	if err != nil {
		t.Fatalf("主端点 A/AAAA 都应解析成功: %v", err)
	}
	if secondaryCalled {
		t.Fatal("主端点成功时不应请求备用端点（最多一个备用只用于失败兜底）")
	}
	var v4, v6 int
	for _, ip := range ips {
		if ip.To4() != nil {
			v4++
		} else {
			v6++
		}
	}
	if v4 != 1 || v6 != 1 {
		t.Fatalf("应合并 1 个 A + 1 个 AAAA，实际 %v", ips)
	}
}

// TestDoHFallbackWhenPrimaryReturnsHTML 确定性回归：主端点返回 HTML 400
// （8.8.8.8/dns-query + JSON Accept 的实际行为）时，必须切换到备用并成功。
func TestDoHFallbackWhenPrimaryReturnsHTML(t *testing.T) {
	primaryCalled := false
	secondaryCalled := false
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		primaryCalled = true
		// 模拟坏端点：返回 HTML 错误页（JSON 解析必然失败）。
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte("<!DOCTYPE html><html><title>Error 400</title></html>"))
	}))
	t.Cleanup(primary.Close)
	secondary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secondaryCalled = true
		if r.Header.Get("Accept") != "application/dns-json" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		_, _ = w.Write([]byte(`{"Status":0,"Answer":[{"name":"example.com.","type":1,"TTL":300,"data":"93.184.216.34"}]}`))
	}))
	t.Cleanup(secondary.Close)

	// 注入合成端点（httptest 回环）复用生产 resolveViaHTTPS 逻辑。
	originalPrimary, originalSecondary := dohPrimary, dohSecondary
	dohPrimary = dohEndpoint{baseURL: primary.URL + "/dns-query"}
	dohSecondary = dohEndpoint{baseURL: secondary.URL + "/dns-query"}
	t.Cleanup(func() {
		dohPrimary = originalPrimary
		dohSecondary = originalSecondary
	})

	verifier := NewDoHVerifier()
	ips, err := verifier.Verify(context.Background(), "example.com")
	if err != nil {
		t.Fatalf("主端点 HTML 400 后备用应成功: %v", err)
	}
	if !primaryCalled || !secondaryCalled {
		t.Fatalf("应先打主端点再打备用: primary=%v secondary=%v", primaryCalled, secondaryCalled)
	}
	if len(ips) != 1 || ips[0].String() != "93.184.216.34" {
		t.Fatalf("备用解析结果不对: %v", ips)
	}
}

// TestDoHBothEndpointsDownIsFailure 确定性回归：主备全失败 → ErrDoHVerifyFailed
// （最多尝试一个备用，不无限重试，不重置总期限）。
func TestDoHBothEndpointsDownIsFailure(t *testing.T) {
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(primary.Close)
	secondary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(secondary.Close)

	originalPrimary, originalSecondary := dohPrimary, dohSecondary
	dohPrimary = dohEndpoint{baseURL: primary.URL + "/dns-query"}
	dohSecondary = dohEndpoint{baseURL: secondary.URL + "/dns-query"}
	t.Cleanup(func() {
		dohPrimary = originalPrimary
		dohSecondary = originalSecondary
	})

	verifier := NewDoHVerifier()
	started := time.Now()
	_, err := verifier.Verify(context.Background(), "example.com")
	if !errors.Is(err, ErrDoHVerifyFailed) {
		t.Fatalf("主备全失败应返回 ErrDoHVerifyFailed，实际 %v", err)
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("失败应在有界时间内返回（不无限重试），实际 %v", elapsed)
	}
}

// TestDoHRejectsNonPublicAnswers 确定性回归：DoH 答案含私网/文档段必须拒绝
// （文档段在分类层也是 forbidden——夹具不把文档地址标成公网）。
func TestDoHRejectsNonPublicAnswers(t *testing.T) {
	cases := []struct {
		name string
		data string
	}{
		{"RFC5737 文档段", "203.0.113.5"},
		{"240/4 保留段", "240.0.0.1"},
		{"IPv6 ULA", "fd00::1"},
		{"IPv6 链路本地", "fe80::1"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"Status":0,"Answer":[{"name":"example.com.","type":1,"TTL":300,"data":"` + testCase.data + `"}]}`))
			}))
			t.Cleanup(server.Close)
			originalPrimary, originalSecondary := dohPrimary, dohSecondary
			dohPrimary = dohEndpoint{baseURL: server.URL + "/dns-query"}
			dohSecondary = dohEndpoint{baseURL: server.URL + "/dns-query"}
			t.Cleanup(func() {
				dohPrimary = originalPrimary
				dohSecondary = originalSecondary
			})
			verifier := NewDoHVerifier()
			if _, err := verifier.Verify(context.Background(), "example.com"); !errors.Is(err, ErrDoHVerifyFailed) {
				t.Fatalf("DoH 答案 %s 必须被拒绝，实际 %v", testCase.data, err)
			}
		})
	}
}
