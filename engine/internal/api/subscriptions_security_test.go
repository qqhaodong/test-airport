package api

// Task 9（导出服务、访问令牌与深链安全）：
// 订阅 URL 导入与拉取必须用「明确白名单」挡住未授权的回环/私网目标（SSRF 门），
// 重定向要有明确策略：最多 3 跳，且重定向目标同样受白名单约束。
// 所有测试都使用合成地址（RFC 5737 / RFC 1918 保留段），不访问真实外网。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/distribute"
	"ipcheck/engine/internal/settings"
)

func importURLBody(url string) string {
	body, _ := json.Marshal(map[string]string{"kind": "url", "url": url})
	return string(body)
}

// 白名单为空时，回环/私网/链路本地/未指定地址一律在导入时拒绝，
// 拒绝原因必须写明「内网/回环」，让用户知道是安全策略而不是网络故障。
func TestImportURLRejectsPrivateTargetsWhenAllowlistEmpty(t *testing.T) {
	server := newStoreServer(t, func(opts *Options) {
		opts.SubscriptionPrivateAllowlist = nil
	})
	for _, raw := range []string{
		"http://127.0.0.1:9/ok",
		"http://[::1]:9/ok",
		"http://10.1.2.3/sub",
		"http://172.16.0.9/sub",
		"http://172.31.255.1/sub",
		"http://192.168.1.1/sub",
		"http://169.254.1.1/sub",
		"http://0.0.0.0/sub",
		"http://localhost/sub",
		"http://[fc00::1]/sub",
	} {
		recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, importURLBody(raw))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s 应被安全策略拒绝（400），实际 %d：%s", raw, recorder.Code, recorder.Body.String())
		}
		message := recorder.Body.String()
		if !strings.Contains(message, "内网") && !strings.Contains(message, "回环") {
			t.Fatalf("%s 的拒绝原因应写明内网/回环：%s", raw, message)
		}
	}
}

// 白名单显式放行的主机照常导入——保护既有回环夹具测试与本地网关类订阅。
func TestImportURLAllowsHostInAllowlist(t *testing.T) {
	fixture := newFixtureServer(t)
	server := newStoreServer(t, func(opts *Options) {
		opts.SubscriptionPrivateAllowlist = []string{"127.0.0.1"}
	})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, importURLBody(fixture.URL+"/ok"))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("白名单内的回环地址应正常导入（201），实际 %d：%s", recorder.Code, recorder.Body.String())
	}
}

// 私网目标即使通过主机名也不能绕过：域名解析出私网 IP 就拒（防 DNS rebinding）。
// 这里没有可控的公网 DNS，主机名路径由 dial 层守卫覆盖；IP 字面量路径在导入校验层覆盖。
func TestImportURLRejectsPrivateIPLiteralWithPortAndPath(t *testing.T) {
	server := newStoreServer(t, func(opts *Options) {
		opts.SubscriptionPrivateAllowlist = nil
	})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, importURLBody("https://192.168.0.2:8443/clash/config?token=abc"))
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("私网 HTTPS 地址应被拒绝（400），实际 %d：%s", recorder.Code, recorder.Body.String())
	}
}

// attempt3：SSRF 拒绝表补齐非公网段——100.64.0.0/10（CGNAT/Tailscale）、
// 0.0.0.0/8 的非零地址（0.0.0.0 之外还有整段）、198.18.0.0/15（基准测试段）。
// 边界外侧的公网地址必须照常放行。
func TestIsForbiddenSubscriptionIPExtraCIDRBoundaries(t *testing.T) {
	forbidden := []string{
		"100.64.0.1", "100.100.1.1", "100.127.255.255", // CGNAT /10 首尾
		"0.1.2.3", "0.255.255.255", // 0.0.0.0/8 非零地址
		"198.18.0.1", "198.19.128.9", "198.19.255.255", // 基准测试 /15
		"127.0.0.1", "10.9.9.9", "192.168.0.9", // 原有范围保持
		"240.0.0.1", "255.255.255.254", // 240.0.0.0/4 保留段首尾
		"192.0.2.7", "198.51.100.9", "203.0.113.5", // RFC5737 三文档段
		"::ffff:203.0.113.9", // IPv4-mapped 文档段
		"2001:db8::1",        // IPv6 文档段 2001:db8::/32
		"2001:db8:ffff::9",   // 2001:db8::/32 内部
		"64:ff9b::1",         // NAT64 64:ff9b::/96
		"64:ff9b::c0a8:101",  // NAT64 内嵌私网同样整段拒绝
	}
	for _, s := range forbidden {
		if !isForbiddenSubscriptionIP(net.ParseIP(s)) {
			t.Fatalf("%s 属于非公网段，应被拒绝", s)
		}
	}
	allowed := []string{
		"100.63.255.255",                         // /10 下界之外
		"100.128.0.1",                            // /10 上界之外
		"198.17.255.255",                         // /15 之前
		"198.20.0.1",                             // /15 之后
		"2001:db7:ffff:ffff:ffff:ffff:ffff:ffff", // 2001:db8::/32 下界之外
		"2001:db9::1",                            // 2001:db8::/32 上界之外
		"64:ff9a:ffff:ffff:ffff:ffff:ffff:ffff",  // 64:ff9b::/96 下界之外
		"64:ff9b:0:1::1",                         // 64:ff9b::/96 上界之外
		"8.8.8.8", "1.1.1.1", "93.184.216.34",    // 真实公网 IPv4
		"2606:4700:4700::1111", // 真实公网 IPv6
	}
	for _, s := range allowed {
		if isForbiddenSubscriptionIP(net.ParseIP(s)) {
			t.Fatalf("%s 是公网地址，不应被拒绝", s)
		}
	}
}

// 导入门必须在解析阶段就拒绝文档段与 NAT64 字面量，不能先发起拨号再由
// 下载器兜底：TEST-NET / 2001:db8::/32 / 64:ff9b::/96 都不是可路由的公网目标。
// 红→绿证据：旧实现的 forbiddenSubscriptionCIDRs 缺这三类，203.0.113.9 被判为
// 公共地址并进入下载流程。
func TestImportURLRejectsDocAndNAT64Literals(t *testing.T) {
	server := newStoreServer(t, func(opts *Options) {
		opts.SubscriptionPrivateAllowlist = nil
		opts.SubscriptionTimeout = 2 * time.Second
	})
	for _, raw := range []string{
		"http://203.0.113.9/sub",
		"https://192.0.2.7:8443/sub?token=abc",
		"http://198.51.100.9/sub",
		"http://240.0.0.1/sub",
		"http://[2001:db8::1]/sub",
		"http://[64:ff9b::1]/sub",
		"http://[::ffff:203.0.113.9]/sub",
	} {
		recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, importURLBody(raw))
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("%s 应在导入校验阶段被拒绝（400），实际 %d：%s", raw, recorder.Code, recorder.Body.String())
		}
		message := recorder.Body.String()
		if !strings.Contains(message, "内网") && !strings.Contains(message, "回环") {
			t.Fatalf("%s 的拒绝原因应写明内网/回环：%s", raw, message)
		}
	}
}

// 初始地址在白名单内、但 302 跳向私网目标：必须被守卫挡住。
//
// P1（订阅错误分类）：SUB_TARGET_BLOCKED 的对外文案改为跳数中性——下载器在
// 返回前已剥离 url.Error 包装，接口层无法可信区分「首跳被拒」与「跳转目标被拒」，
// 而把用户输入的地址误报成重定向会引导用户去改一个本身合法的地址。因此这里
// 断言的是「稳定码 + 明确拒绝 + 指明内网/保留地址」，不再要求出现「重定向」字样。
func TestFetchRedirectToPrivateTargetBlocked(t *testing.T) {
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://10.255.255.7/sub.yaml", http.StatusFound)
	})

	server := newStoreServer(t, func(opts *Options) {
		opts.SubscriptionPrivateAllowlist = []string{"127.0.0.1"}
		opts.SubscriptionTimeout = 3 * time.Second
	})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, importURLBody(srv.URL+"/redirect"))
	if recorder.Code < 400 {
		t.Fatalf("重定向到私网目标必须失败，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	envelope := decodeError(t, recorder)
	if envelope.Error.Code != "SUB_TARGET_BLOCKED" {
		t.Fatalf("跳转到私网必须返回 SUB_TARGET_BLOCKED，实际 %q：%s", envelope.Error.Code, recorder.Body.String())
	}
	message := recorder.Body.String()
	if !strings.Contains(message, "拒绝") || !strings.Contains(message, "内网") {
		t.Fatalf("失败原因应写明按安全策略拒绝内网目标：%s", message)
	}
}

// 初始地址用 localhost（在白名单）、302 跳向 127.0.0.1（不在白名单）：
// 即使两者都解析到回环，白名单也要按主机名精确匹配，跳转目标不得搭便车。
func TestFetchRedirectToLoopbackNotInAllowlistBlocked(t *testing.T) {
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://127.0.0.1:"+fmt.Sprintf("%d", srvListenerPort(srv))+"/ok", http.StatusFound)
	})
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("proxies: []\n"))
	})

	server := newStoreServer(t, func(opts *Options) {
		opts.SubscriptionPrivateAllowlist = []string{"localhost"}
		opts.SubscriptionTimeout = 3 * time.Second
	})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, importURLBody("http://localhost:"+fmt.Sprintf("%d", srvListenerPort(srv))+"/redirect"))
	if recorder.Code < 400 {
		t.Fatalf("重定向到白名单外的回环地址必须失败，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
}

// 白名单内的重定向照常跟随——证明守卫不误伤正常订阅源。
func TestFetchRedirectWithinAllowlistFollows(t *testing.T) {
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	port := srvListenerPort(srv)
	mux.HandleFunc("/redirect", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://localhost:"+fmt.Sprintf("%d", port)+"/ok", http.StatusFound)
	})
	mux.HandleFunc("/ok", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(fixtureSubscription()))
	})

	server := newStoreServer(t, func(opts *Options) {
		opts.SubscriptionPrivateAllowlist = []string{"localhost", "127.0.0.1"}
		opts.SubscriptionTimeout = 3 * time.Second
	})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, importURLBody("http://localhost:"+fmt.Sprintf("%d", port)+"/redirect"))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("白名单内的重定向应正常导入（201），实际 %d：%s", recorder.Code, recorder.Body.String())
	}
}

// 重定向最多 3 跳：自引用死循环必须在第 3 跳后中止，而不是一直跟。
func TestFetchRedirectLimitIsEnforced(t *testing.T) {
	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	addr := "http://localhost:" + fmt.Sprintf("%d", srvListenerPort(srv)) + "/loop"
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, addr, http.StatusFound)
	})

	server := newStoreServer(t, func(opts *Options) {
		opts.SubscriptionPrivateAllowlist = []string{"localhost"}
		opts.SubscriptionTimeout = 3 * time.Second
	})
	recorder := doJSON(server, http.MethodPost, "/api/v1/subscriptions", testToken, importURLBody(addr))
	if recorder.Code < 400 {
		t.Fatalf("重定向超过上限必须失败，实际 %d：%s", recorder.Code, recorder.Body.String())
	}
	message := recorder.Body.String()
	if !strings.Contains(message, "重定向") {
		t.Fatalf("失败原因应写明重定向次数超限：%s", message)
	}
}

// srvListenerPort 取 httptest.Server 实际监听端口（构造白名单用的主机名:端口）。
func srvListenerPort(srv *httptest.Server) int {
	port, err := strconv.Atoi(srv.URL[strings.LastIndex(srv.URL, ":")+1:])
	if err != nil {
		return 0
	}
	return port
}

// ---- Task 9：局域网访问设置真实生效 ----

// attempt3 语义：lanAccessSaved=已保存偏好；lanAccessApplied=分发服务当前真实
// 监听 LAN（running 且 listenScope=lan）。服务未启动（应用重启后的常态）时
// applied 必须是 false，绝不把「偏好已保存」冒充「已生效」。
func TestPutSettingsAppliesLANAccess(t *testing.T) {
	st := openSettingsStore(t)
	dist := distribute.New("token-dist")
	server := newTestServer(t, func(options *Options) {
		options.Store = st
		options.Distribution = dist
	})

	recorder := doRequest(server, http.MethodGet, "/api/v1/settings", "127.0.0.1:8787", testToken)
	if recorder.Code != http.StatusOK {
		t.Fatalf("读取设置应 200，实际 %d", recorder.Code)
	}
	view := decodeBody[settingsView](t, recorder)
	if view.Settings.Security.LANAccess {
		t.Fatal("局域网访问默认应关闭")
	}
	if view.Security.LANAccessSaved || view.Security.LANAccessApplied || view.Security.DistributionRunning {
		t.Fatalf("默认态三项都应 false，实际 %+v", view.Security)
	}

	// 服务未启动时保存开启：偏好保存成功，但绝不能谎报「已生效」。
	recorder = jsonRequest(server, http.MethodPut, "/api/v1/settings", settingsBody(t, func(value *settings.Settings) {
		value.Security.LANAccess = true
	}))
	if recorder.Code != http.StatusOK {
		t.Fatalf("开启局域网访问应保存成功（200），实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	view = decodeBody[settingsView](t, recorder)
	if !view.Settings.Security.LANAccess {
		t.Fatal("保存后应回读 lanAccess=true")
	}
	if !view.Security.LANAccessSaved {
		t.Fatalf("偏好应如实标记为已保存，实际 %+v", view.Security)
	}
	if view.Security.DistributionRunning || view.Security.LANAccessApplied {
		t.Fatalf("分发服务未启动时不得谎报已生效（running/applied 应为 false），实际 %+v", view.Security)
	}
	if !dist.LANAccessEnabled() {
		t.Fatal("分发服务偏好应已记录为 LAN")
	}

	// 分发服务真正启动后：applied 反映真实监听，且对外地址不能是 0.0.0.0。
	if _, err := dist.Start(0, func() (string, string, string, error) {
		return "proxies: []\n", "minimal", "占位凭据", nil
	}); err != nil {
		t.Fatalf("启动分发服务失败: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = dist.Stop(ctx)
	}()
	recorder = doRequest(server, http.MethodGet, "/api/v1/settings", "127.0.0.1:8787", testToken)
	view = decodeBody[settingsView](t, recorder)
	if !view.Security.DistributionRunning || !view.Security.LANAccessApplied {
		t.Fatalf("服务运行中应如实上报 running/applied=true，实际 %+v", view.Security)
	}
	status := dist.Status()
	if strings.Contains(status.URL, "0.0.0.0") {
		t.Fatalf("LAN 订阅地址不得使用 0.0.0.0: %s", status.URL)
	}

	// 再关掉：偏好与真实监听同时回到 loopback。
	recorder = jsonRequest(server, http.MethodPut, "/api/v1/settings", settingsBody(t, nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("恢复默认设置应 200，实际 %d（%s）", recorder.Code, recorder.Body.String())
	}
	view = decodeBody[settingsView](t, recorder)
	if view.Security.LANAccessSaved || view.Security.LANAccessApplied {
		t.Fatalf("关闭后 saved/applied 都应为 false，实际 %+v", view.Security)
	}
	if dist.LANAccessEnabled() {
		t.Fatal("关闭后分发服务应回到 loopback 监听")
	}
}

// 切换失败必须可见：applyDistributionSecurity 失败后，后续设置视图要携带
// lanApplyError，成功应用后清除——不能静默回到 200 假装一切正常。
func TestSecurityViewSurfacesLANApplyError(t *testing.T) {
	server := newTestServer(t, func(options *Options) {
		options.Distribution = distribute.New("token-dist")
	})
	server.recordLANApplyError(errors.New("切换局域网监听失败：端口被占用"))
	view := server.buildSettingsView(context.Background())
	if view.Security.LANApplyError == "" {
		t.Fatalf("切换失败必须出现在设置视图里，实际 %+v", view.Security)
	}
	// 下一次成功应用后清除（未运行的服务只记偏好，视为应用成功）。
	server.applyDistributionSecurity(false)
	view = server.buildSettingsView(context.Background())
	if view.Security.LANApplyError != "" {
		t.Fatalf("成功应用后 lanApplyError 应清除，实际 %q", view.Security.LANApplyError)
	}
}
