package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/subscription"
)

const testToken = "test-token-0123456789abcdef"

func testOptions(t *testing.T) Options {
	t.Helper()
	return Options{
		Token:              testToken,
		Version:            "0.1.0",
		Dev:                true,
		StartedAt:          time.Now().Add(-2 * time.Second),
		Addr:               "127.0.0.1:8787",
		DataDir:            t.TempDir(),
		LogLevel:           "debug",
		MaxNodeConcurrency: 4,
		Shutdown:           func(context.Context) {},
		Logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
		// Task 9：SSRF 门默认对空白名单生效；回环夹具走显式白名单。
		SubscriptionPrivateAllowlist: []string{"127.0.0.1"},
		// 阶段 A：测试环境模拟「系统代理解析返回显式 DIRECT」——回环夹具照常
		// 直连。生产装配（main.go）按能力通道真实注入；无桥接时 system 显式
		// 返回 SUB_NETWORK_CAPABILITY_UNAVAILABLE，对应测试单独覆盖。
		ProxyResolver: func(_ context.Context, _ *url.URL) ([]subscription.ProxyCandidate, error) {
			return []subscription.ProxyCandidate{{Kind: subscription.ProxyDirect}}, nil
		},
	}
}

func newTestServer(t *testing.T, mutate func(*Options)) *Server {
	t.Helper()
	opts := testOptions(t)
	if mutate != nil {
		mutate(&opts)
	}
	server, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return server
}

func doRequest(server *Server, method, path, host, token string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, nil)
	request.Host = host
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, request)
	return recorder
}

func decodeError(t *testing.T, recorder *httptest.ResponseRecorder) errorEnvelope {
	t.Helper()
	var envelope errorEnvelope
	if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode error envelope: %v (body=%s)", err, recorder.Body.String())
	}
	return envelope
}

func TestHealthzIsPublic(t *testing.T) {
	server := newTestServer(t, nil)
	recorder := doRequest(server, http.MethodGet, "/healthz", "127.0.0.1:8787", "")

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", recorder.Code, recorder.Body.String())
	}
	if contentType := recorder.Header().Get("Content-Type"); !strings.HasPrefix(contentType, "application/json") {
		t.Fatalf("content type = %q, want application/json", contentType)
	}
	if recorder.Header().Get("X-Request-Id") == "" {
		t.Fatal("missing X-Request-Id header")
	}
	if recorder.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("missing nosniff header")
	}

	var payload struct {
		OK       bool   `json:"ok"`
		Version  string `json:"version"`
		UptimeMS int64  `json:"uptimeMs"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode healthz: %v", err)
	}
	if !payload.OK || payload.Version != "0.1.0" || payload.UptimeMS < 0 {
		t.Fatalf("unexpected healthz payload: %+v", payload)
	}
}

func TestMetaRequiresValidToken(t *testing.T) {
	server := newTestServer(t, nil)

	for _, token := range []string{"", "wrong-token"} {
		recorder := doRequest(server, http.MethodGet, "/api/v1/meta", "127.0.0.1:8787", token)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("token %q: status = %d, want 401", token, recorder.Code)
		}
		envelope := decodeError(t, recorder)
		if envelope.Error.Code != "UNAUTHORIZED" {
			t.Fatalf("token %q: code = %q, want UNAUTHORIZED", token, envelope.Error.Code)
		}
		if strings.Contains(recorder.Body.String(), testToken) {
			t.Fatal("error response leaked the expected token")
		}
	}

	recorder := doRequest(server, http.MethodGet, "/api/v1/meta", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("valid token: status = %d, want 200 (body=%s)", recorder.Code, recorder.Body.String())
	}

	var meta metaResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &meta); err != nil {
		t.Fatalf("decode meta: %v", err)
	}
	if meta.Version != "0.1.0" || meta.APIVersion != "v1" {
		t.Fatalf("unexpected meta identity: %+v", meta)
	}
	if meta.Platform == "" || meta.Arch == "" || meta.GoVersion == "" {
		t.Fatalf("meta missing platform info: %+v", meta)
	}
	if meta.State != "ready" || meta.StartedAt.IsZero() {
		t.Fatalf("unexpected meta state: %+v", meta)
	}
	if meta.Capabilities.Checks || meta.Capabilities.Subscriptions || meta.Capabilities.Exports {
		t.Fatal("M0 must not advertise unimplemented capabilities")
	}
	if meta.Counts.Nodes != 0 || meta.Counts.Subscriptions != 0 || meta.Counts.Runs != 0 {
		t.Fatalf("M0 counts must be zero, got %+v", meta.Counts)
	}
	if meta.Thresholds.AITotal != 3 || meta.Thresholds.AIMinAvailable != 2 ||
		meta.Thresholds.MaxLatencyMS != 300 || meta.Thresholds.MinPurity != 70 ||
		meta.Thresholds.MinSpeedMbps != 2 {
		t.Fatalf("unexpected default thresholds: %+v", meta.Thresholds)
	}
	if meta.Runtime.DataDir == "" || meta.Runtime.MaxNodeConcurrency != 4 {
		t.Fatalf("unexpected runtime info: %+v", meta.Runtime)
	}
	if strings.Contains(recorder.Body.String(), testToken) {
		t.Fatal("meta response leaked the token")
	}
}

func TestAuthRejectsMalformedHeaders(t *testing.T) {
	server := newTestServer(t, nil)
	cases := []string{"Basic abc", "Bearer", "Bearer ", "Token " + testToken}
	for _, header := range cases {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/meta", nil)
		request.Host = "127.0.0.1:8787"
		request.Header.Set("Authorization", header)
		recorder := httptest.NewRecorder()
		server.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("header %q: status = %d, want 401", header, recorder.Code)
		}
	}
}

func TestHostGuardRejectsNonLoopback(t *testing.T) {
	server := newTestServer(t, nil)
	cases := []string{"evil.example:8787", "127.0.0.1:9999", "192.168.1.10:8787", "127.0.0.1", ""}
	for _, host := range cases {
		recorder := doRequest(server, http.MethodGet, "/healthz", host, "")
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("host %q: status = %d, want 403", host, recorder.Code)
		}
		envelope := decodeError(t, recorder)
		if envelope.Error.Code != "FORBIDDEN_HOST" {
			t.Fatalf("host %q: code = %q, want FORBIDDEN_HOST", host, envelope.Error.Code)
		}
	}

	for _, host := range []string{"127.0.0.1:8787", "localhost:8787", "[::1]:8787"} {
		recorder := doRequest(server, http.MethodGet, "/healthz", host, "")
		if recorder.Code != http.StatusOK {
			t.Fatalf("host %q: status = %d, want 200", host, recorder.Code)
		}
	}
}

func TestCORSAllowlist(t *testing.T) {
	server := newTestServer(t, nil)

	preflight := func(origin string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodOptions, "/api/v1/meta", nil)
		request.Host = "127.0.0.1:8787"
		request.Header.Set("Origin", origin)
		request.Header.Set("Access-Control-Request-Method", "GET")
		recorder := httptest.NewRecorder()
		server.ServeHTTP(recorder, request)
		return recorder
	}

	allowed := preflight("http://localhost:5173")
	if allowed.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d, want 204", allowed.Code)
	}
	if allowed.Header().Get("Access-Control-Allow-Origin") != "http://localhost:5173" {
		t.Fatalf("missing CORS origin header: %v", allowed.Header())
	}
	if allowed.Header().Get("Access-Control-Allow-Headers") == "" {
		t.Fatal("missing CORS allow headers")
	}

	appOrigin := preflight("app://ipcheck")
	if appOrigin.Header().Get("Access-Control-Allow-Origin") != "app://ipcheck" {
		t.Fatal("app://ipcheck origin must always be allowed")
	}

	denied := preflight("https://evil.example")
	if denied.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("unexpected CORS allow for foreign origin")
	}
}

// TestCORSAllowsLastEventID 验证 SSE 断线重连所需的 Last-Event-ID 请求头在 CORS 白名单中。
// app://ipcheck 是桌面应用的真实 origin，必须允许该头才能完成跨域 fetch 重连。
func TestCORSAllowsLastEventID(t *testing.T) {
	server := newTestServer(t, nil)

	preflight := func(origin string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodOptions, "/api/v1/runs/run_1/events", nil)
		request.Host = "127.0.0.1:8787"
		request.Header.Set("Origin", origin)
		request.Header.Set("Access-Control-Request-Method", "GET")
		request.Header.Set("Access-Control-Request-Headers", "Last-Event-ID")
		recorder := httptest.NewRecorder()
		server.ServeHTTP(recorder, request)
		return recorder
	}

	// app://ipcheck 必须允许 Last-Event-ID
	appOrigin := preflight("app://ipcheck")
	if appOrigin.Code != http.StatusNoContent {
		t.Fatalf("app://ipcheck preflight status = %d, want 204", appOrigin.Code)
	}
	allowedHeaders := appOrigin.Header().Get("Access-Control-Allow-Headers")
	if !strings.Contains(allowedHeaders, "Last-Event-ID") {
		t.Fatalf("Access-Control-Allow-Headers missing Last-Event-ID: %q", allowedHeaders)
	}

	// localhost 开发 origin 也必须允许
	devOrigin := preflight("http://localhost:5173")
	if devOrigin.Code != http.StatusNoContent {
		t.Fatalf("localhost preflight status = %d, want 204", devOrigin.Code)
	}
	devHeaders := devOrigin.Header().Get("Access-Control-Allow-Headers")
	if !strings.Contains(devHeaders, "Last-Event-ID") {
		t.Fatalf("dev origin Access-Control-Allow-Headers missing Last-Event-ID: %q", devHeaders)
	}

	// 外域仍然拒绝
	denied := preflight("https://evil.example")
	if denied.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("unexpected CORS allow for foreign origin")
	}
}

func TestCORSDevOriginDisabledOutsideDev(t *testing.T) {
	server := newTestServer(t, func(options *Options) { options.Dev = false })
	request := httptest.NewRequest(http.MethodOptions, "/api/v1/meta", nil)
	request.Host = "127.0.0.1:8787"
	request.Header.Set("Origin", "http://localhost:5173")
	request.Header.Set("Access-Control-Request-Method", "GET")
	recorder := httptest.NewRecorder()
	server.ServeHTTP(recorder, request)
	if recorder.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("dev origin must not be allowed when Dev=false")
	}
}

func TestShutdownSignalsOnlyWithToken(t *testing.T) {
	signalled := make(chan struct{}, 1)
	server := newTestServer(t, func(options *Options) {
		options.Shutdown = func(context.Context) { signalled <- struct{}{} }
	})

	unauthorized := doRequest(server, http.MethodPost, "/internal/shutdown", "127.0.0.1:8787", "")
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized shutdown status = %d, want 401", unauthorized.Code)
	}
	select {
	case <-signalled:
		t.Fatal("shutdown fired without a token")
	case <-time.After(50 * time.Millisecond):
	}

	authorized := doRequest(server, http.MethodPost, "/internal/shutdown", "127.0.0.1:8787", testToken)
	if authorized.Code != http.StatusAccepted {
		t.Fatalf("authorized shutdown status = %d, want 202", authorized.Code)
	}
	select {
	case <-signalled:
	case <-time.After(time.Second):
		t.Fatal("shutdown callback was not invoked")
	}
}

func TestNotFoundAndMethodNotAllowedEnvelopes(t *testing.T) {
	server := newTestServer(t, nil)

	notFound := doRequest(server, http.MethodGet, "/api/v1/nope", "127.0.0.1:8787", testToken)
	if notFound.Code != http.StatusNotFound {
		t.Fatalf("not found status = %d, want 404", notFound.Code)
	}
	if code := decodeError(t, notFound).Error.Code; code != "NOT_FOUND" {
		t.Fatalf("not found code = %q", code)
	}

	notAllowed := doRequest(server, http.MethodPut, "/healthz", "127.0.0.1:8787", "")
	if notAllowed.Code != http.StatusMethodNotAllowed {
		t.Fatalf("method not allowed status = %d, want 405", notAllowed.Code)
	}
	if code := decodeError(t, notAllowed).Error.Code; code != "METHOD_NOT_ALLOWED" {
		t.Fatalf("method not allowed code = %q", code)
	}
}

func TestNewRejectsUnsafeOptions(t *testing.T) {
	if _, err := New(Options{Token: testToken, Addr: "0.0.0.0:8787"}); err == nil {
		t.Fatal("New accepted non-loopback address")
	}
	if _, err := New(Options{Token: "", Addr: "127.0.0.1:8787"}); err == nil {
		t.Fatal("New accepted empty token")
	}
}

func TestTokenEqual(t *testing.T) {
	if !tokenEqual(testToken, testToken) {
		t.Fatal("identical tokens must match")
	}
	if tokenEqual(testToken, testToken+"x") {
		t.Fatal("different length tokens must not match")
	}
	if tokenEqual("", testToken) {
		t.Fatal("empty token must not match")
	}
}
