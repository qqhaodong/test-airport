package distribute

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type recorder struct {
	mu    sync.Mutex
	pulls []Pull
}

func (r *recorder) add(pull Pull) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pulls = append(r.pulls, pull)
}

func (r *recorder) all() []Pull {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Pull{}, r.pulls...)
}

func staticContent(body, template string) ContentFunc {
	return func() (string, string, string, error) { return body, template, "占位凭据", nil }
}

func startService(t *testing.T, token string) (*Service, *recorder) {
	t.Helper()
	service := New(token)
	records := &recorder{}
	service.SetRecord(records.add)
	if _, err := service.Start(0, staticContent("proxies: []\n", "minimal")); err != nil {
		t.Fatalf("启动分发服务失败: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = service.Stop(ctx)
	})
	return service, records
}

func fetch(t *testing.T, url string) (int, string) {
	t.Helper()
	client := &http.Client{Timeout: 3 * time.Second}
	response, err := client.Get(url)
	if err != nil {
		t.Fatalf("拉取失败: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return response.StatusCode, string(body)
}

func TestPullWithValidToken(t *testing.T) {
	service, records := startService(t, "token-abc")
	status := service.Status()
	if !status.Running || status.Port == 0 {
		t.Fatalf("服务未进入运行状态: %+v", status)
	}
	if !strings.HasPrefix(status.URL, "http://127.0.0.1:") || !strings.Contains(status.URL, "token-abc") {
		t.Fatalf("订阅地址不对: %s", status.URL)
	}

	code, body := fetch(t, status.URL)
	if code != http.StatusOK {
		t.Fatalf("合法令牌应 200，实际 %d", code)
	}
	if !strings.Contains(body, "proxies:") {
		t.Fatalf("返回内容不像配置: %q", body)
	}
	pulls := records.all()
	if len(pulls) != 1 || pulls[0].Status != http.StatusOK || pulls[0].Template != "minimal" {
		t.Fatalf("成功拉取必须记一条记录: %+v", pulls)
	}
	if pulls[0].IP == "" || pulls[0].Client == "" {
		t.Fatalf("记录缺少来源信息: %+v", pulls[0])
	}
}

func TestPullWithWrongTokenIsRejectedAndLogged(t *testing.T) {
	service, records := startService(t, "token-abc")
	status := service.Status()
	code, _ := fetch(t, strings.Replace(status.URL, "token-abc", "token-other", 1))
	if code != http.StatusUnauthorized {
		t.Fatalf("错误令牌应 401，实际 %d", code)
	}
	pulls := records.all()
	if len(pulls) != 1 || pulls[0].Status != http.StatusUnauthorized {
		t.Fatalf("失败拉取也要记录: %+v", pulls)
	}
}

func TestResetTokenInvalidatesOldAddress(t *testing.T) {
	service, _ := startService(t, "token-abc")
	oldURL := service.Status().URL
	newToken, err := service.ResetToken()
	if err != nil {
		t.Fatalf("重置令牌不应失败: %v", err)
	}
	if newToken == "token-abc" || len(newToken) != 32 {
		t.Fatalf("新令牌应重新生成（32 位十六进制），实际 %q", newToken)
	}
	if code, _ := fetch(t, oldURL); code != http.StatusUnauthorized {
		t.Fatalf("重置后旧地址必须立即失效，实际 %d", code)
	}
	if code, _ := fetch(t, service.Status().URL); code != http.StatusOK {
		t.Fatalf("新地址应可用，实际 %d", code)
	}
}

func TestStopStopsServing(t *testing.T) {
	service, _ := startService(t, "token-abc")
	status := service.Status()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := service.Stop(ctx); err != nil {
		t.Fatalf("停止失败: %v", err)
	}
	if service.Status().Running {
		t.Fatal("停止后状态必须是未运行")
	}
	if _, err := net.DialTimeout("tcp", status.Address, 300*time.Millisecond); err == nil {
		t.Fatalf("停止后 %s 不应再接受连接", status.Address)
	}
}

// 端口被占用时按 PRD 顺延，并在状态里标记 PortShifted。
func TestPortConflictShifts(t *testing.T) {
	occupied, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("占位监听失败: %v", err)
	}
	defer func() { _ = occupied.Close() }()
	port := occupied.Addr().(*net.TCPAddr).Port

	service := New("token-abc")
	service.maxShift = 3
	status, err := service.Start(port, staticContent("proxies: []\n", "minimal"))
	if err != nil {
		t.Fatalf("端口冲突应顺延而不是失败: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = service.Stop(ctx)
	}()
	if !status.Running || status.Port == port {
		t.Fatalf("应顺延到其他端口: %+v", status)
	}
	if !status.PortShifted {
		t.Fatal("顺延必须标记 PortShifted，界面据此提示地址已变更")
	}
	if status.RequestedPort != port {
		t.Fatalf("请求端口应保留为 %d，实际 %d", port, status.RequestedPort)
	}
}

// 安全门：拉取记录要能区分「已授权」与「回落占位」；生成错误原文可能夹带
// 节点字段或凭据，绝不回显给客户端，也不写进拉取记录。
func TestPullRecordsDowngradeNote(t *testing.T) {
	service := New("token-abc")
	records := &recorder{}
	service.SetRecord(records.add)
	if _, err := service.Start(0, func() (string, string, string, error) {
		return "proxies: []\n", "minimal", "未授权，已回落占位凭据（草稿已变化）", nil
	}); err != nil {
		t.Fatalf("启动分发服务失败: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = service.Stop(ctx)
	}()
	if code, _ := fetch(t, service.Status().URL); code != http.StatusOK {
		t.Fatalf("合法拉取应 200，实际 %d", code)
	}
	pulls := records.all()
	if len(pulls) != 1 || !strings.Contains(pulls[0].Note, "回落占位凭据") {
		t.Fatalf("拉取记录必须写明本次口径: %+v", pulls)
	}
}

func TestRenderErrorIsNeverEchoed(t *testing.T) {
	service := New("token-abc")
	records := &recorder{}
	service.SetRecord(records.add)
	if _, err := service.Start(0, func() (string, string, string, error) {
		return "", "minimal", "", errors.New("credential=super-secret")
	}); err != nil {
		t.Fatalf("启动分发服务失败: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = service.Stop(ctx)
	}()
	code, body := fetch(t, service.Status().URL)
	if code != http.StatusInternalServerError {
		t.Fatalf("生成失败应 500，实际 %d", code)
	}
	if strings.Contains(body, "super-secret") {
		t.Fatal("生成错误原文不得回显到客户端")
	}
	pulls := records.all()
	if len(pulls) != 1 || pulls[0].Note != "生成配置失败" {
		t.Fatalf("失败拉取应记一条不含凭据的口径: %+v", pulls)
	}
}

// ---- Task 9：令牌比较采用常量时间（防时序侧信道） ----

// secureTokenEqual 是令牌比较的唯一入口；这里锁定它的行为语义：
// 相等为 true，任何差异（含长度不同、空串）都稳定返回 false。
func TestSecureTokenEqual(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"token-abc", "token-abc", true},
		{"token-abc", "token-other", false},
		{"token-abc", "token-ab", false},
		{"", "", true},
		{"token-abc", "", false},
		{"", "token-abc", false},
	}
	for _, tc := range cases {
		if got := secureTokenEqual(tc.a, tc.b); got != tc.want {
			t.Fatalf("secureTokenEqual(%q, %q) = %v, 期望 %v", tc.a, tc.b, got, tc.want)
		}
	}
}

// 行为回归：错误令牌一律 401（既有用例已覆盖 401 与记录，这里补
// 「路径前缀对但令牌段错」的形态，确保常量时间比较替换字符串比较后语义不变）。
func TestWrongTokenSegmentIsRejected(t *testing.T) {
	service, _ := startService(t, "token-abc")
	status := service.Status()
	wrong := strings.Replace(status.URL, "token-abc", "0123456789abcdef0123456789abcdef", 1)
	if code, _ := fetch(t, wrong); code != http.StatusUnauthorized {
		t.Fatalf("错误令牌段应 401，实际 %d", code)
	}
	// 少一段 / 多一段路径也不是合法地址
	base := strings.TrimSuffix(status.URL, ".yaml")
	if code, _ := fetch(t, base); code != http.StatusUnauthorized {
		t.Fatalf("缺 .yaml 后缀应 401，实际 %d", code)
	}
	if code, _ := fetch(t, base+".yaml.extra"); code != http.StatusUnauthorized {
		t.Fatalf("多余路径段应 401，实际 %d", code)
	}
}

// ---- Task 9：监听范围可控（默认 loopback，可开 LAN，即时生效） ----

func TestListenScopeDefaultsToLoopback(t *testing.T) {
	service, _ := startService(t, "token-abc")
	status := service.Status()
	if status.ListenScope != ListenScopeLoopback {
		t.Fatalf("默认监听范围必须是 loopback，实际 %q", status.ListenScope)
	}
	if !strings.HasPrefix(status.URL, "http://127.0.0.1:") {
		t.Fatalf("loopback 范围下订阅地址必须指向 127.0.0.1: %s", status.URL)
	}
}

// firstLANIPv4 复用生产 resolveLANIPv4()（attempt4：测试必须与生产走同一条
// 地址选择路径，含虚拟网卡过滤），没有可用地址就跳过（CI 容器可能只有 lo）。
func firstLANIPv4(t *testing.T) string {
	t.Helper()
	if ip := resolveLANIPv4(); ip != "" {
		return ip
	}
	t.Skip("本机没有局域网 IPv4 地址，跳过 LAN 拉取验证")
	return ""
}

func TestLANAccessListensOnAllInterfaces(t *testing.T) {
	lanIP := firstLANIPv4(t)
	service := New("token-lan")
	service.SetLANAccess(true)
	status, err := service.Start(0, staticContent("proxies: []\n", "minimal"))
	if err != nil {
		t.Fatalf("启动分发服务失败: %v", err)
	}
	// Task 9 attempt3：LAN 模式的对外地址必须是真实本机局域网 IPv4，
	// 绝不能把 0.0.0.0 当主机暴露（0.0.0.0 不可被其他设备访问）。
	if status.LANAddressUnavailable {
		t.Fatalf("本机有局域网地址（%s）时不应报不可用: %+v", lanIP, status)
	}
	if status.Address == "" || strings.HasPrefix(status.Address, "0.0.0.0:") {
		t.Fatalf("LAN 模式 Address 必须是真实局域网地址，不能是 0.0.0.0: %+v", status)
	}
	if got := strings.Split(status.Address, ":")[0]; got != lanIP {
		t.Fatalf("LAN 模式 Address 应使用解析到的局域网 IPv4 %s，实际 %s", lanIP, got)
	}
	if !strings.HasPrefix(status.URL, fmt.Sprintf("http://%s:", lanIP)) {
		t.Fatalf("LAN 模式 URL 主机应为 %s，实际 %s", lanIP, status.URL)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = service.Stop(ctx)
	}()
	if status.ListenScope != ListenScopeLAN {
		t.Fatalf("开启 LAN 后监听范围应是 lan，实际 %q", status.ListenScope)
	}
	// 从局域网 IP 也能拉到配置（0.0.0.0 监听生效）
	code, body := fetch(t, fmt.Sprintf("http://%s:%d/sub/token-lan.yaml", lanIP, status.Port))
	if code != http.StatusOK {
		t.Fatalf("经局域网地址 %s 拉取应 200，实际 %d", lanIP, code)
	}
	if !strings.Contains(body, "proxies:") {
		t.Fatalf("经局域网地址返回的内容不像配置: %q", body)
	}
}

func TestApplyLANAccessTogglesWithoutLosingToken(t *testing.T) {
	service, _ := startService(t, "token-abc")
	if err := service.ApplyLANAccess(true); err != nil {
		t.Fatalf("运行中开启 LAN 应即时生效: %v", err)
	}
	status := service.Status()
	if !status.Running || status.ListenScope != ListenScopeLAN {
		t.Fatalf("开启后应保持运行且进入 lan 范围: %+v", status)
	}
	// Task 9 attempt3：任何模式下对外暴露的地址都不能是 0.0.0.0。
	if strings.Contains(status.URL, "0.0.0.0") || strings.HasPrefix(status.Address, "0.0.0.0:") {
		t.Fatalf("LAN 模式订阅地址不得使用 0.0.0.0: address=%q url=%q", status.Address, status.URL)
	}
	if code, _ := fetch(t, status.URL); code != http.StatusOK {
		t.Fatalf("开启后新地址应可用，实际 %d", code)
	}
	if err := service.ApplyLANAccess(false); err != nil {
		t.Fatalf("运行中关闭 LAN 应即时生效: %v", err)
	}
	status = service.Status()
	if !status.Running || status.ListenScope != ListenScopeLoopback {
		t.Fatalf("关闭后应保持运行且回到 loopback: %+v", status)
	}
	if code, _ := fetch(t, status.URL); code != http.StatusOK {
		t.Fatalf("关闭后 loopback 地址应可用，实际 %d", code)
	}
	if service.Status().Token != "token-abc" {
		t.Fatal("切换监听范围不得轮换令牌")
	}
}

// Task 9 attempt3：LAN 模式的对外地址必须解析为本机真实局域网 IPv4，
// 并经该地址真实可达；无局域网地址时如实报告不可用，而不是伪造 0.0.0.0。
func TestLANStatusURLUsesRealLANIPv4AndIsReachable(t *testing.T) {
	lanIP := firstLANIPv4(t)
	service := New("token-reach")
	service.SetLANAccess(true)
	status, err := service.Start(0, staticContent("proxies: []\n", "minimal"))
	if err != nil {
		t.Fatalf("启动分发服务失败: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = service.Stop(ctx)
	}()
	if strings.Contains(status.URL, "0.0.0.0") {
		t.Fatalf("订阅 URL 不得包含 0.0.0.0: %s", status.URL)
	}
	// 局域网地址真实可达：直接用 status.URL 拉取（它必须已经是 LAN IP 形态）。
	code, body := fetch(t, status.URL)
	if code != http.StatusOK {
		t.Fatalf("status.URL 应可直接拉取（局域网可达），实际 %d", code)
	}
	if !strings.Contains(body, "proxies:") {
		t.Fatalf("status.URL 返回内容不像配置: %q", body)
	}
	if !strings.HasPrefix(status.URL, fmt.Sprintf("http://%s:", lanIP)) {
		t.Fatalf("URL 主机应为本机局域网 IPv4 %s，实际 %s", lanIP, status.URL)
	}
}

// pickLANIPv4 的纯函数断言：跳过回环/链路本地/未指定，私网（RFC1918）优先，
// 没有私网时退回第一个非回环 IPv4；一个可用地址都没有时返回空串。
func TestPickLANIPv4SelectionRules(t *testing.T) {
	private := net.ParseIP("192.168.1.7")
	private2 := net.ParseIP("10.0.0.2")
	public := net.ParseIP("203.0.113.9") // RFC 5737 测试段，合成地址
	loopback := net.ParseIP("127.0.0.1")
	linkLocal := net.ParseIP("169.254.3.4")
	unspecified := net.ParseIP("0.0.0.0")
	cgnat := net.ParseIP("100.64.0.5")

	if got := pickLANIPv4([]net.IP{loopback, linkLocal, unspecified}); got != "" {
		t.Fatalf("只有不可用地址时应返回空串，实际 %q", got)
	}
	if got := pickLANIPv4([]net.IP{loopback, public, private}); got != "192.168.1.7" {
		t.Fatalf("私网应优先于公网地址，实际 %q", got)
	}
	if got := pickLANIPv4([]net.IP{private2, private}); got != "10.0.0.2" {
		t.Fatalf("多个私网地址取第一个，实际 %q", got)
	}
	if got := pickLANIPv4([]net.IP{loopback, cgnat, public}); got != "100.64.0.5" {
		t.Fatalf("无私网时退回第一个非回环地址，实际 %q", got)
	}
	if got := pickLANIPv4(nil); got != "" {
		t.Fatalf("空列表应返回空串，实际 %q", got)
	}
}

// NewToken 必须拒绝降级：crypto/rand 失败时直接报错，
// 绝不回退到 UnixNano 这类可预测来源（令牌是唯一门禁）。
func TestNewTokenIsHex32WithoutFallback(t *testing.T) {
	token, err := NewToken()
	if err != nil {
		t.Fatalf("正常环境下 NewToken 不应报错: %v", err)
	}
	if len(token) != 32 {
		t.Fatalf("令牌应为 32 位十六进制，实际 %d 位: %q", len(token), token)
	}
	for _, r := range token {
		if !strings.ContainsRune("0123456789abcdef", r) {
			t.Fatalf("令牌只能是十六进制字符，实际 %q", token)
		}
	}
}

// Task 9 attempt4：运行中ApplyLANAccess 传入与当前一致的范围时必须 no-op——
// 保存任何设置都会调用它，无条件 Stop→Start 会让与 LAN 无关的保存操作
// 短暂中断订阅服务（端口被抢占时地址还会顺延失效）。
func TestApplyLANAccessNoopWhenAlreadyInScope(t *testing.T) {
	service, _ := startService(t, "token-noop")
	before := service.Status()
	if err := service.ApplyLANAccess(false); err != nil {
		t.Fatalf("同值应用不应报错: %v", err)
	}
	after := service.Status()
	if !after.StartedAt.Equal(before.StartedAt) {
		t.Fatal("同值应用不应重启分发服务（startedAt 不应变化）")
	}
	if !after.Running {
		t.Fatal("同值应用后服务应保持运行")
	}
	if code, _ := fetch(t, after.URL); code != http.StatusOK {
		t.Fatalf("同值应用后订阅地址应继续可用，实际 %d", code)
	}
	// 反向：不同值仍要真实切换
	if err := service.ApplyLANAccess(true); err != nil {
		t.Fatalf("切换到 LAN 应成功: %v", err)
	}
	if service.Status().StartedAt.Equal(before.StartedAt) {
		t.Fatal("切换监听范围应真实重启（startedAt 变化）")
	}
}

// isVirtualInterfaceName 的纯函数断言：VPN/虚拟网卡不能当「局域网地址」来源，
// 否则 utun 上的 10.x/192.168.x 会被展示成局域网地址而其他设备不可达。
func TestIsExcludedInterfaceName(t *testing.T) {
	for _, name := range []string{"utun0", "utun3", "tun0", "tap1", "ppp0", "ipsec0", "bridge100", "vmnet1", "docker0", "vethabc123", "awdl0", "llw0", "gif0", "stf0"} {
		if !isVirtualInterfaceName(name) {
			t.Fatalf("%s 是虚拟/隧道接口，应被排除", name)
		}
	}
	for _, name := range []string{"en0", "en1", "eth0", "ens5", "Ethernet 2", "WLAN"} {
		if isVirtualInterfaceName(name) {
			t.Fatalf("%s 是物理网卡，不应被排除", name)
		}
	}
}
