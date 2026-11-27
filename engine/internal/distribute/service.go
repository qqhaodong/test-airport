// Package distribute 提供「带令牌的本地订阅地址」：把当前导出草稿暴露成本机
// 可拉取的 HTTP 服务，供 Clash Verge / Stash 等客户端直接订阅。
//
// 安全边界（按 PRD 5.1.6（2）与 AGENTS.md）：
//   - 默认只监听 127.0.0.1；局域网访问（0.0.0.0）是设置 · 安全里的显式开关，
//     且令牌始终是唯一门禁——令牌写在 URL 路径里，重置后旧地址立即 401；
//   - 令牌比较使用常量时间（crypto/subtle），不泄露前缀匹配长度等时序信息；
//   - 每次拉取（成功与失败）都记一条记录，30 天自动淘汰（由 store 负责）。
package distribute

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Pull 是一次拉取记录（与 store.PullRecord 字段一致）。
type Pull struct {
	At       time.Time
	Client   string
	IP       string
	Template string
	Status   int
	Note     string
}

// ContentFunc 在每次拉取时生成配置正文（保证拿到最新草稿）。
// note 是本次拉取的口径说明，写进拉取记录；**不得包含配置正文或任何凭据**。
// 服务端可据此区分「已授权的真实凭据分发」与「未授权回落占位」。
type ContentFunc func() (body string, template string, note string, err error)

// RecordFunc 落一条拉取记录；为空时只记在内存（测试/未接库）。
type RecordFunc func(Pull)

// 监听范围：loopback = 仅本机（默认），lan = 局域网可达（0.0.0.0，显式开启）。
const (
	ListenScopeLoopback = "loopback"
	ListenScopeLAN      = "lan"
)

// Status 是对外的服务状态。
type Status struct {
	Running       bool      `json:"running"`
	Port          int       `json:"port,omitempty"`
	Address       string    `json:"address,omitempty"`
	URL           string    `json:"url,omitempty"`
	Token         string    `json:"token"`
	PortShifted   bool      `json:"portShifted"`
	StartedAt     time.Time `json:"startedAt,omitempty"`
	RequestedPort int       `json:"requestedPort,omitempty"`
	// ListenScope 说明当前监听范围（loopback/lan），界面据此如实展示 LAN 状态。
	ListenScope string `json:"listenScope,omitempty"`
	// LANAddressUnavailable：LAN 模式但本机没有可用的局域网 IPv4。
	// 此时 Address/URL 留空（绝不伪造 0.0.0.0），界面如实提示「未检测到局域网地址」。
	LANAddressUnavailable bool `json:"lanAddressUnavailable,omitempty"`
}

// DefaultPort 是分发服务默认端口（PRD 5.1.6（2））。
const DefaultPort = 18080

// MaxPortShift 是端口被占用时最多顺延多少个（PRD：顺延并提示地址已变更）。
const MaxPortShift = 10

// Service 是分发服务本体；零值不可用，必须用 New 构造。
type Service struct {
	mu        sync.Mutex
	token     string
	server    *http.Server
	listener  net.Listener
	port      int
	shifted   bool
	requested int
	startedAt time.Time
	content   ContentFunc
	record    RecordFunc
	maxShift  int
	lanAccess bool
}

// New 用给定令牌构造服务；令牌为空时自动生成。
// 令牌生成失败时得到一个空令牌服务：Start 会拒绝启动（fail-closed），
// 不会用可预测令牌顶替。
func New(token string) *Service {
	if token == "" {
		generated, err := NewToken()
		if err != nil {
			return &Service{maxShift: MaxPortShift}
		}
		token = generated
	}
	return &Service{token: token, maxShift: MaxPortShift}
}

// NewToken 生成 32 位十六进制令牌（不依赖外部 uuid）。
// crypto/rand 失败时直接报错——绝不降级到 UnixNano 等可预测来源：
// 令牌是订阅地址的唯一门禁，可预测等于没有门禁。
func NewToken() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成分发令牌失败（crypto/rand 不可用）: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// secureTokenEqual 是令牌比较的唯一入口：常量时间比较，
// 避免用字符串比较引入的时序侧信道（Task 9）。
func secureTokenEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// SecureTokenEqual 供其他包（如 api 的分发授权判定）复用同一常量时间语义：
// 所有令牌比较都必须经过这里，不得直接用 == / !=。
func SecureTokenEqual(a, b string) bool {
	return secureTokenEqual(a, b)
}

// Token 返回当前令牌。
func (s *Service) Token() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.token
}

// ResetToken 生成新令牌：旧地址立即失效（PRD 5.1.6（2）令牌重置）。
func (s *Service) ResetToken() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	token, err := NewToken()
	if err != nil {
		return "", err
	}
	s.token = token
	return token, nil
}

// SetRecord 注入拉取记录落库函数。
func (s *Service) SetRecord(record RecordFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.record = record
}

// SetLANAccess 设置局域网监听偏好；对未启动的服务只记偏好，Start 时生效。
func (s *Service) SetLANAccess(enabled bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lanAccess = enabled
}

// LANAccessEnabled 报告当前生效的监听范围偏好（设置 · 安全的 lanAccessApplied 来源）。
func (s *Service) LANAccessEnabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lanAccess
}

// ApplyLANAccess 运行中切换监听范围：停掉现有监听、按新范围原样重启，
// 令牌与端口偏好不变。未启动时只记偏好。局域网监听绑定的是 0.0.0.0，
// 需要操作系统的防火墙按用户意愿放行。
// attempt4：running 且目标范围与当前一致时直接返回（no-op）——保存任何设置
// 都会走到这里，无条件重启会让与 LAN 无关的保存操作短暂中断订阅。
func (s *Service) ApplyLANAccess(enabled bool) error {
	s.mu.Lock()
	running := s.server != nil
	unchanged := s.lanAccess == enabled
	requested := s.requested
	content := s.content
	s.mu.Unlock()

	if !running || unchanged {
		s.SetLANAccess(enabled)
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		return fmt.Errorf("切换局域网监听时停止旧服务失败: %w", err)
	}
	s.SetLANAccess(enabled)
	if content == nil {
		return nil
	}
	_, err := s.Start(requested, content)
	return err
}

// Start 启动服务。端口被占用时按 PRD 顺延（最多 MaxPortShift 个），
// 并在状态里标记 PortShifted=true，界面据此提示「订阅地址已变更」。
// 监听地址由 LAN 开关决定：默认 127.0.0.1，显式开启后 0.0.0.0。
func (s *Service) Start(requestedPort int, content ContentFunc) (Status, error) {
	if content == nil {
		return Status{}, errors.New("分发服务缺少配置生成函数")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server != nil {
		return s.statusLocked(), nil
	}
	if requestedPort == 0 {
		requestedPort = DefaultPort
	}
	if requestedPort < 0 || requestedPort > 65535 {
		return Status{}, fmt.Errorf("端口 %d 超出范围", requestedPort)
	}
	if s.token == "" {
		// 令牌生成失败的空令牌服务不允许启动：令牌是唯一门禁，宁可不服务。
		return Status{}, errors.New("分发令牌不可用（生成失败），拒绝启动分发服务")
	}

	host := "127.0.0.1"
	if s.lanAccess {
		host = "0.0.0.0"
	}
	var (
		listener net.Listener
		err      error
		port     int
		shifted  bool
	)
	for offset := 0; offset <= s.maxShift; offset++ {
		port = requestedPort + offset
		if port > 65535 {
			break
		}
		listener, err = net.Listen("tcp", fmt.Sprintf("%s:%d", host, port))
		if err == nil {
			shifted = offset > 0
			break
		}
	}
	if listener == nil {
		return Status{}, fmt.Errorf("分发端口 %d 起连续 %d 个都被占用: %w", requestedPort, s.maxShift+1, err)
	}

	s.content = content
	s.port = port
	s.shifted = shifted
	s.requested = requestedPort
	s.startedAt = time.Now()
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handle)
	s.server = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	s.listener = listener
	go func(server *http.Server, listener net.Listener) {
		// 服务端退出只可能是 Stop 或监听失败；失败时状态里 Running 会回到 false，
		// 由界面提示重新启动，不在这里吞掉错误。
		_ = server.Serve(listener)
	}(s.server, listener)
	return s.statusLocked(), nil
}

// Stop 停止服务；未启动时直接返回。
func (s *Service) Stop(ctx context.Context) error {
	s.mu.Lock()
	server := s.server
	s.server = nil
	s.listener = nil
	s.content = nil
	s.mu.Unlock()
	if server == nil {
		return nil
	}
	if err := server.Shutdown(ctx); err != nil {
		_ = server.Close()
		return err
	}
	return nil
}

// Status 返回当前状态（含订阅地址）。
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked()
}

func (s *Service) statusLocked() Status {
	scope := ListenScopeLoopback
	if s.lanAccess {
		scope = ListenScopeLAN
	}
	status := Status{
		Running:       s.server != nil,
		Token:         s.token,
		PortShifted:   s.shifted,
		StartedAt:     s.startedAt,
		RequestedPort: s.requested,
		ListenScope:   scope,
	}
	if s.server != nil && s.token != "" {
		host := "127.0.0.1"
		if s.lanAccess {
			// LAN 模式对外地址必须是真实本机局域网 IPv4：0.0.0.0 只是监听
			// 通配符，其他设备无法访问，绝不能出现在订阅地址里（Task 9 attempt3）。
			host = resolveLANIPv4()
			if host == "" {
				status.LANAddressUnavailable = true
				return status
			}
		}
		status.Port = s.port
		status.Address = fmt.Sprintf("%s:%d", host, s.port)
		status.URL = fmt.Sprintf("http://%s/sub/%s.yaml", status.Address, s.token)
	}
	return status
}

// resolveLANIPv4 枚举本机网卡，返回一个可用于对外展示的局域网 IPv4。
// attempt4：按**网卡身份**过滤——排除未 Up/回环/虚拟隧道接口（VPN 的 utun 上的
// 10.x/192.168.x 不能被当作局域网地址展示，其他设备无法访问它）；
// 地址规则见 pickLANIPv4。没有可用地址时返回空串（由调用方如实上报不可用）。
func resolveLANIPv4() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	ips := make([]net.IP, 0, 8)
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if isVirtualInterfaceName(iface.Name) {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			if ipnet, ok := addr.(*net.IPNet); ok {
				ips = append(ips, ipnet.IP)
			}
		}
	}
	return pickLANIPv4(ips)
}

// isVirtualInterfaceName 判断网卡名是否为隧道/虚拟接口：这类接口上的私网地址
// （VPN 分配的 10.x / 192.168.x 等）对局域网内其他设备不可达，不能作为
// 「本机局域网地址」对外展示。
func isVirtualInterfaceName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	for _, prefix := range []string{
		"utun", "tun", "tap", "ppp", "ipsec", // VPN / 隧道（review 点名）
		"gif", "stf",             // macOS 隧道
		"awdl", "llw",            // Apple P2P（AirDrop/旁路）
		"bridge", "vmnet",        // 虚拟网桥 / 虚拟机
		"docker", "veth", "vmenet", // 容器虚拟网卡
	} {
		if strings.HasPrefix(n, prefix) {
			return true
		}
	}
	return false
}

// pickLANIPv4 从候选 IP 里挑对外展示的局域网地址：
// 跳过回环/链路本地/未指定/组播；RFC1918 私网优先（家用与办公网的常态），
// 没有私网时退回第一个非回环 IPv4（如 CGNAT 100.64/10）；一个都没有返回空串。
func pickLANIPv4(ips []net.IP) string {
	var fallback string
	for _, ip := range ips {
		ip4 := ip.To4()
		if ip4 == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() ||
			ip.IsUnspecified() || ip.IsMulticast() {
			continue
		}
		if isRFC1918(ip4) {
			return ip4.String()
		}
		if fallback == "" {
			fallback = ip4.String()
		}
	}
	return fallback
}

func isRFC1918(ip net.IP) bool {
	return ip.IsPrivate()
}

func (s *Service) handle(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	token := s.token
	content := s.content
	record := s.record
	s.mu.Unlock()

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "只支持 GET"})
		s.logPull(r, record, "", http.StatusMethodNotAllowed, "方法不允许")
		return
	}
	if content == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "分发服务未启动"})
		return
	}
	// 令牌是唯一门禁：路径必须精确形如 /sub/<token>.yaml。
	// 比较用常量时间（secureTokenEqual），防止时序侧信道泄露令牌前缀。
	const tokenPrefix = "/sub/"
	const tokenSuffix = ".yaml"
	if !strings.HasPrefix(r.URL.Path, tokenPrefix) || !strings.HasSuffix(r.URL.Path, tokenSuffix) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{
			"error": "令牌失效", "detail": "订阅地址里的令牌与当前分发令牌不一致，请在 IPCheck 里复制新地址",
		})
		s.logPull(r, record, "", http.StatusUnauthorized, "令牌失效")
		return
	}
	provided := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, tokenPrefix), tokenSuffix)
	if provided == "" || !secureTokenEqual(provided, token) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{
			"error": "令牌失效", "detail": "订阅地址里的令牌与当前分发令牌不一致，请在 IPCheck 里复制新地址",
		})
		s.logPull(r, record, "", http.StatusUnauthorized, "令牌失效")
		return
	}
	body, template, note, err := content()
	if err != nil {
		// 不把生成错误原文回给客户端：错误里可能夹带节点字段或凭据。
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": "生成配置失败", "detail": "请检查本地节点数据与导出草稿",
		})
		s.logPull(r, record, template, http.StatusInternalServerError, "生成配置失败")
		return
	}
	w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", `inline; filename="ipcheck.yaml"`)
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		headNote := "HEAD 探测"
		if note != "" {
			headNote += " · " + note
		}
		s.logPull(r, record, template, http.StatusOK, headNote)
		return
	}
	_, _ = w.Write([]byte(body))
	if note == "" {
		note = "拉取成功"
	}
	s.logPull(r, record, template, http.StatusOK, note)
}

func (s *Service) logPull(r *http.Request, record RecordFunc, template string, status int, note string) {
	if record == nil {
		return
	}
	client := strings.TrimSpace(r.UserAgent())
	if client == "" {
		client = "未知客户端"
	}
	ip := r.RemoteAddr
	if host, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		ip = host
	}
	record(Pull{At: time.Now(), Client: client, IP: ip, Template: template, Status: status, Note: note})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
