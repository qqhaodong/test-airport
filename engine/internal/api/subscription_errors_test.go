package api

// P1：订阅错误分类与首检导入出路。
//
// 本文件把「真实下载失败 → 稳定结构化错误」的契约钉在 HTTP 边界上：
//   - 每个错误码对应固定的 HTTP 状态、中文原因与下一步建议；
//   - 首跳目标被拒与重定向目标被拒用不同文案，不能把首跳说成重定向；
//   - Fake-IP / DoH 校验失败不能被称为「内网」；
//   - 错误响应不含订阅 URL 路径、token、代理认证信息或节点凭据。
//
// 全部使用 loopback 夹具与合成 DownloadError；不发任何外部网络请求，
// 不读取、不记录任何真实订阅地址或凭据。

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/store"
	"ipcheck/engine/internal/subscription"
)

// TestSubscriptionFetchProblemTaxonomy 是错误码契约的唯一真源：
// 合成 DownloadError（含 url.Error 包装）必须映射到稳定状态、码与中文原因。
func TestSubscriptionFetchProblemTaxonomy(t *testing.T) {
	blocked := &subscription.DownloadError{Code: subscription.CodeTargetBlocked, Message: "旧文案不应到达界面"}
	// 首跳：真实链路里拨号错误会先被传输层包成 *net.OpError，再进 url.Error。
	initialWrapped := &url.Error{Op: "Get", URL: "https://sub.example/feed", Err: &net.OpError{Op: "dial", Err: blocked}}
	// 重定向：CheckRedirect 的错误由 client.do 直接包进 url.Error。
	redirectWrapped := &url.Error{Op: "Get", URL: "https://sub.example/feed", Err: blocked}

	cases := []struct {
		name        string
		err         error
		wantStatus  int
		wantCode    string
		wantContain []string
		wantAbsent  []string
		wantDetails map[string]any
	}{
		{
			// 首跳被拒不得说成重定向：用户输入的地址本身就是内网目标时，
			// 「重定向被拒」会把人引去改一个没问题的地址。
			name:        "首跳目标被拒不冒充重定向",
			err:         initialWrapped,
			wantStatus:  http.StatusForbidden,
			wantCode:    subscription.CodeTargetBlocked,
			wantContain: []string{"拒绝", "内网"},
			wantAbsent:  []string{"重定向", "跳转"},
		},
		{
			// 同一码值覆盖首跳与跳转目标，文案保持跳数中性，不声称发生过跳转。
			name:        "重定向目标被拒同样不谎称跳数",
			err:         redirectWrapped,
			wantStatus:  http.StatusForbidden,
			wantCode:    subscription.CodeTargetBlocked,
			wantContain: []string{"拒绝", "内网"},
			wantAbsent:  []string{"重定向", "登录页"},
		},
		{
			name: "Fake-IP 校验失败与私网拒绝分开描述",
			err: &subscription.DownloadError{
				Code:    subscription.CodeDNSVerifyFailed,
				Message: "检测到代理虚拟 DNS，但无法完成公网目标校验",
			},
			wantStatus:  http.StatusBadGateway,
			wantCode:    subscription.CodeDNSVerifyFailed,
			wantContain: []string{"代理虚拟 DNS", "公网"},
			wantAbsent:  []string{"内网", "私网", "重定向"},
		},
		{
			name:        "代理连不上",
			err:         &subscription.DownloadError{Code: subscription.CodeProxyUnavailable, Message: "系统代理无法连接"},
			wantStatus:  http.StatusBadGateway,
			wantCode:    subscription.CodeProxyUnavailable,
			wantContain: []string{"代理", "无法连接"},
		},
		{
			name: "代理要求认证",
			err: &subscription.DownloadError{
				Code:    subscription.CodeProxyAuthRequired,
				Message: "系统代理需要认证，当前版本不支持交互式代理认证",
			},
			wantStatus:  http.StatusBadGateway,
			wantCode:    subscription.CodeProxyAuthRequired,
			wantContain: []string{"认证"},
		},
		{
			name:        "代理类型不支持",
			err:         &subscription.DownloadError{Code: subscription.CodeProxyUnsupported, Message: "当前代理类型尚不支持"},
			wantStatus:  http.StatusBadGateway,
			wantCode:    subscription.CodeProxyUnsupported,
			wantContain: []string{"代理", "支持"},
		},
		{
			name: "代理解析能力不可用",
			err: &subscription.DownloadError{
				Code:    subscription.CodeCapabilityMissing,
				Message: "系统代理解析服务不可用",
			},
			wantStatus:  http.StatusServiceUnavailable,
			wantCode:    subscription.CodeCapabilityMissing,
			wantContain: []string{"可用"},
		},
		{
			name:        "证书校验失败",
			err:         &subscription.DownloadError{Code: subscription.CodeTLSFailed, Message: "订阅服务器证书校验失败"},
			wantStatus:  http.StatusBadGateway,
			wantCode:    subscription.CodeTLSFailed,
			wantContain: []string{"证书"},
			wantAbsent:  []string{"重试即可"},
		},
		{
			name:        "超时保留既有 504 与文案",
			err:         &subscription.DownloadError{Code: subscription.CodeFetchTimeout, Message: "等待 15s 后超时，订阅源没有响应"},
			wantStatus:  http.StatusGatewayTimeout,
			wantCode:    subscription.CodeFetchTimeout,
			wantContain: []string{"超时"},
		},
		{
			name: "HTTP 状态携带真实状态码",
			err: &subscription.DownloadError{
				Code: subscription.CodeFetchStatus, HTTPStatus: http.StatusForbidden,
				Message: "订阅服务器返回 HTTP 403",
			},
			wantStatus:  http.StatusBadGateway,
			wantCode:    subscription.CodeFetchStatus,
			wantContain: []string{"HTTP 403"},
			wantDetails: map[string]any{"httpStatus": http.StatusForbidden},
		},
		{
			name: "内容不是订阅",
			err: &subscription.DownloadError{
				Code:    subscription.CodeContentUnsupported,
				Message: "订阅源返回了登录页或 HTML 页面，不是可解析的订阅内容",
			},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    subscription.CodeContentUnsupported,
			wantContain: []string{"登录页"},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			problem := describeSubscriptionFetchFailure(testCase.err)
			if problem.Status != testCase.wantStatus {
				t.Fatalf("status = %d, want %d", problem.Status, testCase.wantStatus)
			}
			if problem.Code != testCase.wantCode {
				t.Fatalf("code = %q, want %q", problem.Code, testCase.wantCode)
			}
			for _, want := range testCase.wantContain {
				if !strings.Contains(problem.Message, want) {
					t.Fatalf("message %q 应包含 %q", problem.Message, want)
				}
			}
			for _, absent := range testCase.wantAbsent {
				if strings.Contains(problem.Message, absent) {
					t.Fatalf("message %q 不应包含 %q", problem.Message, absent)
				}
			}
			for key, want := range testCase.wantDetails {
				if problem.Details[key] != want {
					t.Fatalf("details[%q] = %v, want %v", key, problem.Details[key], want)
				}
			}
			// 每个稳定码都必须有非空的下一条建议（PRD 四段结构）。
			if _, advice := prdMappingFor(problem.Code); strings.TrimSpace(advice) == "" {
				t.Fatalf("code %q 缺少下一步建议", problem.Code)
			}
		})
	}
}

// 刷新路径与导入路径必须共用同一份映射：同一错误在两条路径上不得给出两种说法。
func TestRefreshFailureUsesSharedTaxonomy(t *testing.T) {
	wrapped := &url.Error{Op: "Get", URL: "https://sub.example/feed", Err: &subscription.DownloadError{
		Code: subscription.CodeTargetBlocked, Message: "旧文案",
	}}
	problem := describeSubscriptionFetchFailure(wrapped)
	failure := downloadRefreshFailure(wrapped)
	if failure.status != problem.Status || failure.code != problem.Code || failure.message != problem.Message {
		t.Fatalf("刷新与导入分类不一致: refresh=%+v problem=%+v", failure, problem)
	}
}

// 自签名证书必须被识别为 SUB_TLS_FAILED，而不是「代理连不上」或泛化网络错误。
func TestImportHTTPSelfSignedCertificateIsTLSFailed(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(fixtureSubscription()))
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)

	server := newStoreServer(t, func(opts *Options) {
		opts.SubscriptionPrivateAllowlist = []string{"127.0.0.1"}
		opts.SubscriptionTimeout = 3 * time.Second
	})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, importURLBody(srv.URL+"/ok"))
	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("证书失败应 502，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	envelope := decodeError(t, recorder)
	if envelope.Error.Code != subscription.CodeTLSFailed {
		t.Fatalf("code = %q, want %q", envelope.Error.Code, subscription.CodeTLSFailed)
	}
	if !strings.Contains(envelope.Error.Message, "证书") {
		t.Fatalf("原因应写明证书校验失败：%s", envelope.Error.Message)
	}
	if strings.TrimSpace(envelope.Error.Advice) == "" {
		t.Fatal("证书失败必须带下一步建议")
	}
}

// 登录页/HTML 页面是内容问题（422），不能当成网络故障。
func TestImportHTMLPageIsContentUnsupported(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/login", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte("<!doctype html><html><body>登录后继续</body></html>"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	server := newStoreServer(t, func(opts *Options) {
		opts.SubscriptionPrivateAllowlist = []string{"127.0.0.1"}
		opts.SubscriptionTimeout = 3 * time.Second
	})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, importURLBody(srv.URL+"/login"))
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("HTML 页面应 422，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	envelope := decodeError(t, recorder)
	if envelope.Error.Code != subscription.CodeContentUnsupported {
		t.Fatalf("code = %q, want %q", envelope.Error.Code, subscription.CodeContentUnsupported)
	}
}

// 系统代理要求认证 / 代理类型不支持 / 代理连不上：三种可区分状态，不能合并成泛化失败。
func TestImportProxyFailuresHaveStableCodes(t *testing.T) {
	closedPort := closedLoopbackPort(t)
	cases := []struct {
		name      string
		target    string
		candidate subscription.ProxyCandidate
		wantCode  string
	}{
		{
			name:      "需要认证",
			target:    "https://synthetic.example/feed?token=synthetic-token",
			candidate: subscription.ProxyCandidate{Kind: subscription.ProxyHTTP, Host: "127.0.0.1", Port: 9, RequiresAuth: true},
			wantCode:  subscription.CodeProxyAuthRequired,
		},
		{
			name:      "类型不支持",
			target:    "https://synthetic.example/feed?token=synthetic-token",
			candidate: subscription.ProxyCandidate{Kind: subscription.ProxyKind("SOCKS4"), Host: "127.0.0.1", Port: 9},
			wantCode:  subscription.CodeProxyUnsupported,
		},
		{
			// 目标用公网 IP 字面量：代理路径的 DNS 预检不会先行失败，
			// 而真正拨号的是回环上已关闭的代理端口——连接立即被拒绝，
			// 不会向目标地址发出任何请求。
			name:      "连不上",
			target:    "https://93.184.216.34/feed",
			candidate: subscription.ProxyCandidate{Kind: subscription.ProxyHTTP, Host: "127.0.0.1", Port: closedPort},
			wantCode:  subscription.CodeProxyUnavailable,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			candidate := testCase.candidate
			target := testCase.target
			server := newStoreServer(t, func(opts *Options) {
				opts.SubscriptionTimeout = 2 * time.Second
				opts.ProxyResolver = func(_ context.Context, _ *url.URL) ([]subscription.ProxyCandidate, error) {
					return []subscription.ProxyCandidate{candidate}, nil
				}
			})
			recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken,
				importURLBody(target))
			envelope := decodeError(t, recorder)
			if envelope.Error.Code != testCase.wantCode {
				t.Fatalf("code = %q, want %q（body=%s）", envelope.Error.Code, testCase.wantCode, recorder.Body.String())
			}
			if strings.TrimSpace(envelope.Error.Advice) == "" {
				t.Fatalf("%s 缺少下一步建议", testCase.wantCode)
			}
		})
	}
}

func closedLoopbackPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("申请回环端口失败: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("关闭回环端口失败: %v", err)
	}
	return port
}

// HTTP 状态错误必须把真实状态码作为结构化细节下发（界面据此显示「多为 403/404」）。
func TestImportFetchStatusCarriesStatusCodeDetail(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/expired", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	server := newStoreServer(t, func(opts *Options) {
		opts.SubscriptionPrivateAllowlist = []string{"127.0.0.1"}
		opts.SubscriptionTimeout = 3 * time.Second
	})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, importURLBody(srv.URL+"/expired"))
	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("非 200 应 502，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Error struct {
			Code    string         `json:"code"`
			Details map[string]any `json:"details"`
		} `json:"error"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("解析错误响应失败: %v（body=%s）", err, recorder.Body.String())
	}
	if payload.Error.Code != subscription.CodeFetchStatus {
		t.Fatalf("code = %q, want %q", payload.Error.Code, subscription.CodeFetchStatus)
	}
	if payload.Error.Details["httpStatus"] != float64(http.StatusForbidden) {
		t.Fatalf("details.httpStatus = %v, want 403", payload.Error.Details["httpStatus"])
	}
}

// 错误响应是会被截图与贴进报告的地方：订阅路径与 token 一个都不能出现。
func TestSubscriptionFetchErrorDoesNotLeakURLOrToken(t *testing.T) {
	const syntheticToken = "synthetic-token-do-not-leak-7f3a"
	mux := http.NewServeMux()
	mux.HandleFunc("/private/path/segment", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	server := newStoreServer(t, func(opts *Options) {
		opts.SubscriptionPrivateAllowlist = []string{"127.0.0.1"}
		opts.SubscriptionTimeout = 3 * time.Second
	})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken,
		importURLBody(srv.URL+"/private/path/segment?token="+syntheticToken))
	body := recorder.Body.String()
	for _, secret := range []string{syntheticToken, "/private/path/segment"} {
		if strings.Contains(body, secret) {
			t.Fatalf("错误响应泄漏了敏感信息 %q：%s", secret, body)
		}
	}
	// 状态码本身仍要如实下发，否则用户无法判断是过期还是临时故障。
	if !strings.Contains(body, "HTTP 500") {
		t.Fatalf("错误响应应保留真实状态码：%s", body)
	}
}

// 兜底：未知错误不得被伪造成某个已知安全码。
func TestSubscriptionFetchProblemUnknownErrorFallsBack(t *testing.T) {
	problem := describeSubscriptionFetchFailure(errors.New("合成未知错误"))
	if problem.Code != "FETCH_FAILED" {
		t.Fatalf("code = %q, want FETCH_FAILED", problem.Code)
	}
	if problem.Status != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", problem.Status)
	}
}

// P3-01 钉：刷新下载失败时，「记录 last_error 的落库也失败」不能改变返回给用户的
// 错误语义——返回的仍是原始下载错误（SUB_*/FETCH_FAILED 系），不是 STORE_ERROR。
// P3-01 单元测试 1/2：recordRefreshFailure 在非 stale 写失败时返回 STORE_ERROR。
//
// 本用例通过先关闭 store 的底层连接制造「非 stale 的写失败」：
// MarkRefreshFailed 的 CAS 不命中才返回 ErrSubscriptionStale，DB 已关闭时
// ExecContext 直接报错，正好走非 stale 分支。recordRefreshFailure 应对此
// 返回「STORE_ERROR: <底层错误>」包装，该错误只用于调用方判定 stale 与写日志，
// 不直接作为对外响应。
//
// 注意：本测试不覆盖完整的 refreshSubscriptionLocked handler 路径。
// 由于 store 是 *store.Store 具体类型、无接口 seam，无法在不改生产签名的前提下
// 注入「GetSubscription 成功但 MarkRefreshFailed 写失败」的交错场景。
// 此测试只验证 recordRefreshFailure 单元的错误返回语义。
func TestRecordRefreshFailureReturnsStoreErrorWhenDBClosed(t *testing.T) {
	st := openSettingsStore(t)
	server := newTestServer(t, func(opts *Options) { opts.Store = st })

	// 创建订阅：用 paste 形式（不触发网络拉取）。
	pasteBody, _ := json.Marshal(map[string]string{
		"kind": "paste", "name": "P3-01-unit1", "content": "ss://YWVzLTI1Ni1nY206cGFzcw==@one.example.com:8388#节点一",
	})
	created := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, string(pasteBody))
	if created.Code != http.StatusCreated {
		t.Fatalf("创建订阅应 201，实际 %d：%s", created.Code, created.Body.String())
	}
	var sub struct {
		Subscription store.Subscription `json:"subscription"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &sub); err != nil {
		t.Fatalf("解析订阅失败: %v", err)
	}
	subID := sub.Subscription.ID

	// 关闭底层 DB：后续 MarkRefreshFailed 会得到非 stale 的写错误。
	if err := st.Close(); err != nil {
		t.Fatalf("关闭 store 失败: %v", err)
	}

	// 单元测试：recordRefreshFailure 对非 stale 写失败的处理。
	err := server.recordRefreshFailure(context.Background(), subID, "合成失败", store.Subscription{})
	if err == nil {
		t.Fatal("DB 关闭后 recordRefreshFailure 应返回错误")
	}
	if errors.Is(err, store.ErrSubscriptionStale) {
		t.Fatalf("DB 写失败不应是 ErrSubscriptionStale，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "STORE_ERROR") {
		t.Fatalf("recordRefreshFailure 应返回 STORE_ERROR 前缀，实际 %v", err)
	}
}

// P3-01 单元测试 2/2：downloadRefreshFailure 保留原下载错误码，不产生 STORE_ERROR。
//
// 本用例验证 downloadRefreshFailure 对下载器错误的转换语义：
// 合成一个下载器错误（subscription.DownloadError），断言其 code 属于
// SUB_*/FETCH_FAILED 系，不会被误报为 STORE_ERROR。
//
// 注意：本测试不覆盖完整的 refreshSubscriptionLocked handler 路径。
// 此测试只验证 downloadRefreshFailure 单元对错误码的映射逻辑，
// 不涉及「下载失败后 last_error 落库也失败」的完整交互场景。
func TestDownloadRefreshFailurePreservesOriginalErrorCode(t *testing.T) {
	// 合成一个下载器错误，验证其 code 属于 SUB_*/FETCH_FAILED 系。
	downloadErr := &subscription.DownloadError{
		Code:       subscription.CodeFetchStatus,
		Message:    "HTTP 500",
		HTTPStatus: 500,
	}
	failure := downloadRefreshFailure(downloadErr)

	// 关键断言：下载失败不应被误报为 STORE_ERROR。
	if failure.code == "STORE_ERROR" {
		t.Fatal("下载失败不应被误报为 STORE_ERROR")
	}
	if failure.code != subscription.CodeFetchStatus {
		t.Fatalf("下载失败应保留原错误码 %q，实际 %q", subscription.CodeFetchStatus, failure.code)
	}
}
