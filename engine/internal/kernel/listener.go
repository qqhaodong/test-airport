package kernel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"ipcheck/engine/internal/nodeconfig"
)

// NodeSpec 是生成内核配置所需的节点信息（含凭据）。
//
// 凭据**只用于写 0600 的临时配置文件**，不进日志、不进接口、不进错误信息。
type NodeSpec struct {
	ID         string
	Name       string
	Protocol   string
	Host       string
	Port       int
	Credential string
	// Config 是版本化规范运行配置（兼容设计 §7.2）：非空时 BuildConfig 走
	// 统一生成器 ProxyEntry，WS/SNI/REALITY/端口跳跃等执行参数全部保留；
	// 为空时退回旧的摘要凭据路径（旧数据没有规范配置，不伪造参数）。
	// Config 与摘要字段的协议/接入点必须一致，不一致直接拒绝。
	Config *nodeconfig.RuntimeConfig
}

// Endpoint 是内核暴露给一个任务独占的回环端点。
type Endpoint struct {
	Kind string
	Addr string
}

// ErrUnsupportedProtocol 表示解析器接受、但本层还不会配置的协议。
var ErrUnsupportedProtocol = errors.New("kernel: 该协议暂不支持生成 mihomo 配置")

// ErrUnsupportedTransport 表示解析器接受、但本层还不会配置的传输类型。
var ErrUnsupportedTransport = errors.New("kernel: 该传输类型暂不支持生成 mihomo 配置")

// Manager 管理「按节点起一份内核」的全过程：
// 确保二进制 → 生成配置 → 启动 → 等就绪 → 交回端点 → 结束时整组回收。
//
// 每个任务独立进程、独立端口、独立配置目录：这是「不干扰现有客户端」的前提，
// 我们不能复用用户已经在跑的那份 mihomo，也不能去改它的配置。
type Manager struct {
	// BinaryPath 是内核可执行文件路径；不存在时按 Lock 下载安装。
	BinaryPath string
	// WorkDir 下每个节点一个子目录（0700），退出后删除。
	WorkDir string
	// Lock 是版本锁；供 EnsureBinary 校验下载内容。
	Lock Lock
	// Client 用于下载内核；为空时用默认客户端（受 ctx 约束）。
	Client *http.Client
	Pool   *PortPool
	// poolMu 保护 Pool：端口池会在每次任务开始时按当前设置重建。
	poolMu sync.Mutex
	// GOOS/GOARCH 默认为当前平台。
	GOOS   string
	GOARCH string
	// ReadyTimeout 是「进程起来到能接受连接」的上限。
	ReadyTimeout time.Duration
	// StopGrace 是 SIGTERM 后等多久再 SIGKILL。
	StopGrace time.Duration
	// LogPath 是内核 stdout/stderr 的落盘位置；为空则不落盘（丢弃）。
	LogPath string
	// ArchivePath 是可选的本地归档文件路径（官方 .gz/.zip mihomo 资产）。
	// 非空时 installMissing 读取该归档，验证摘要后解压安装，不联网下载。
	// 失败即 fail-closed，不降级到网络下载。仅供打包产物使用（QA/release），
	// 不影响 dev/test 现有行为（Download 夹具优先级更高）。
	ArchivePath string
	// Download 允许测试注入「安装内核」的实现，绕过真实网络；仅在 AllowTestFixture 时生效。
	Download func(ctx context.Context) (string, error)
	// AllowTestFixture 只允许在显式测试/取证模式（-dev + IPCHECK_TEST_KERNEL=1）开启。
	// 生产里即使 IPCHECK_MIHOMO_BINARY 指向任意文件，也必须过 VerifyInstalled。
	AllowTestFixture bool
}

// OpenNode 为单个节点拉起内核并返回可用端点。
// 返回的 cleanup 必须调用：它负责停进程、删配置、还端口。
// cleanup 返回错误表示清理失败（进程未停止、日志未关闭、端口未释放等），调用方可记录并重试。
func (m *Manager) OpenNode(ctx context.Context, node NodeSpec) (Endpoint, func() error, error) {
	binary, err := m.EnsureBinary(ctx)
	if err != nil {
		return Endpoint{}, func() error { return nil }, err
	}
	if err := validateNode(node); err != nil {
		return Endpoint{}, func() error { return nil }, err
	}
	// 先把池抓在手里：本节点的 cleanup 必须还回**同一个**池，
	// 否则任务结束前换了池，归还的端口就丢在旧池里了。
	pool := m.PortPool()
	port, err := pool.Acquire()
	if err != nil {
		return Endpoint{}, func() error { return nil }, err
	}

	if err := os.MkdirAll(m.WorkDir, 0o700); err != nil {
		pool.Release(port)
		return Endpoint{}, func() error { return nil }, fmt.Errorf("kernel: 创建工作目录失败: %w", err)
	}
	// 创建具有 owner-only 可继承 DACL 的任务目录（Windows）或 0700 权限的目录（Unix）。
	// 这确保目录内的 config.yaml（含凭据）不会被其他本地用户读取。
	dir, err := createSecureTaskDir(m.WorkDir, sanitizeID(node.ID)+"-")
	if err != nil {
		pool.Release(port)
		return Endpoint{}, func() error { return nil }, fmt.Errorf("kernel: 创建安全任务目录失败: %w", err)
	}
	cleanup := newListenerCleanup(
		nil,
		nil,
		func() error { return os.RemoveAll(dir) },
		func() error { pool.Release(port); return nil },
	)
	configPath := filepath.Join(dir, "config.yaml")
	config, err := BuildConfig(node, port)
	if err != nil {
		return failedOpen(cleanup, err)
	}
	// 0600：配置里有节点凭据，不能被同机其他用户读到。
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		return failedOpen(cleanup, fmt.Errorf("kernel: 写入内核配置失败: %w", err))
	}

	logWriter, closeLog, err := m.openLog(node.ID)
	if err != nil {
		return failedOpen(cleanup, err)
	}
	cleanup.closeLog = closeLog

	process, err := startKernelProcess(binary, []string{"-d", dir, "-f", configPath}, nil, dir, logWriter, logWriter, true)
	if err != nil {
		// Check if error contains pending cleanup
		if cleanupHandle, hasPending := HasPendingCleanup(err); hasPending {
			// Process may still be alive or cleanup is ongoing
			// Wait for cleanup to complete with bounded timeout
			waitErr := cleanupHandle.Wait(10 * time.Second)
			if waitErr != nil {
				// Cleanup not complete - must retain resources (port, dir, log)
				// Set cleanup.stop to wait for cleanupHandle, then reuse cleanup.Run()
				// This provides locking, idempotence, and proper error handling
				cleanup.stop = func() error {
					return cleanupHandle.Wait(2 * time.Minute)
				}
				return Endpoint{}, cleanup.Run, fmt.Errorf("kernel: 启动失败且清理未完成 (PID %d): %w", cleanupHandle.PID(), err)
			}
			// Cleanup completed - safe to release resources
		}
		// Normal failure or cleanup completed - safe to release resources immediately
		return failedOpen(cleanup, err)
	}
	process.SetPort(port)
	cleanup.stop = func() error {
		stopCtx, cancel := context.WithTimeout(context.Background(), m.stopGrace()+5*time.Second)
		defer cancel()
		return process.Stop(stopCtx, m.stopGrace())
	}

	readyCtx, cancel := context.WithTimeout(ctx, m.readyTimeout())
	defer cancel()
	if err := process.WaitReady(readyCtx, m.readyTimeout()); err != nil {
		return failedOpen(cleanup, fmt.Errorf("kernel: 就绪探测失败: %w", err))
	}

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	return Endpoint{Kind: "http", Addr: addr}, cleanup.Run, nil
}

func failedOpen(cleanup *listenerCleanup, cause error) (Endpoint, func() error, error) {
	cleanupErr := cleanup.Run()
	return Endpoint{}, cleanup.Run, errors.Join(cause, cleanupErr)
}

// SelfCheck 在不联网、不下载、不启动内核的前提下校验**已安装**的内核。
//
// 存在的理由：PRD 5.3.2(2)④ 要求内核校验未通过时进入只读降级，而「校验未通过」
// 必须在启动时就能判定——等到第一次检查才发现，用户已经以为应用准备好了。
//
// 口径：
//   - 文件不存在 → nil：还没安装不是「损坏」，首次检查时按版本锁下载；
//   - 文件存在 → 走与 EnsureBinary 同一套 VerifyInstalled（版本、平台、资产名、
//     来源、SHA256）。任何一项不符都算校验未通过。
func (m *Manager) SelfCheck() error {
	if m.BinaryPath == "" {
		return nil
	}
	info, err := os.Stat(m.BinaryPath)
	switch {
	case os.IsNotExist(err):
		return nil
	case err != nil:
		return fmt.Errorf("kernel: 检查内核文件失败: %w", err)
	}
	if info.IsDir() {
		return errors.New("kernel: 内核路径是目录，不是可执行文件")
	}
	if err := VerifyInstalled(m.BinaryPath, m.Lock, m.platform(), m.arch(), m.AllowTestFixture); err != nil {
		return fmt.Errorf("kernel: 已安装内核未通过版本/完整性校验: %w", err)
	}
	return nil
}

// EnsureBinary 返回可执行的内核路径。
// 已存在的文件**不再直接放行**：先校验安装清单里的版本、平台、资产名、摘要与
// 来源，再重新计算文件 SHA256 与锁比对。校验失败一律拒绝，不悄悄覆盖、也不
// 降级成"先跑起来再说"。文件不存在时才按版本锁下载安装（锁缺任一摘要就由
// FetchAndInstall 拒绝，保持 fail-closed）。
//
// Task 161（kernel-first-use-hardening）：并发首次安装按「规范化二进制路径 +
// 资产身份」singleflight 串行化——只有第一个调用者下载/安装，等待者在安装
// 结束后**回到循环开头重新验证**（重新 stat + VerifyInstalled），绝不直接复用
// 安装者的返回值；失败/取消释放协调状态，允许后续安全重试（见 ensure.go）。
func (m *Manager) EnsureBinary(ctx context.Context) (string, error) {
	if m.BinaryPath == "" {
		return "", errors.New("kernel: 未配置内核安装路径")
	}
	// 正式安装路径在碰文件/网络之前先过版本锁闸门：未锁定、半锁定、非官方
	// 下载前缀、缺当前平台资产一律拒绝。启动闸门是第一道，这里是不依赖
	// 进程启动参数的边界校验（夹具模式除外）。
	if !m.AllowTestFixture {
		if err := m.Lock.ValidateProductionFor(m.platform(), m.arch()); err != nil {
			return "", fmt.Errorf("kernel: 生产安装路径拒绝使用未校验版本锁: %w", err)
		}
	}
	// 至多两轮：第一轮自己（或同键安装者）安装，第二轮确认产物。
	// 若两轮后文件仍不可用，说明环境异常（文件被外部反复替换），如实报错
	// 而不是无限循环。
	for attempt := 0; ; attempt++ {
		err := m.verifyExistingBinary()
		if err == nil {
			return m.BinaryPath, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			// 目录、校验失败等其他错误：原样拒绝，不进入安装路径。
			return "", err
		}
		if attempt >= 2 {
			return "", fmt.Errorf("kernel: 并发安装结束后仍未获得可用内核: %w", err)
		}
		key := installKey(m.BinaryPath, m.platform(), m.arch(), m.Lock)
		if err := coordinateInstall(ctx, key, m.installMissing); err != nil {
			return "", err
		}
		// 成功路径：回到循环开头重新验证已安装文件（等待者与安装者都走这里）。
	}
}

// verifyExistingBinary 校验已存在的内核文件：
//   - 文件不存在 → 返回包装 os.ErrNotExist 的错误（驱动安装路径）；
//   - 存在但不可用（目录/校验失败）→ 返回具体错误；
//   - 存在且通过完整性校验 → nil。
func (m *Manager) verifyExistingBinary() error {
	info, err := os.Stat(m.BinaryPath)
	switch {
	case err == nil:
		if info.IsDir() {
			return errors.New("kernel: 内核路径是目录，不是可执行文件")
		}
		if err := VerifyInstalled(m.BinaryPath, m.Lock, m.platform(), m.arch(), m.AllowTestFixture); err != nil {
			return fmt.Errorf("kernel: 已存在内核未通过版本/完整性校验: %w", err)
		}
		return nil
	case os.IsNotExist(err):
		return fmt.Errorf("kernel: 内核尚未安装: %w", err)
	default:
		return fmt.Errorf("kernel: 检查内核文件失败: %w", err)
	}
}

// installFromArchive 从本地归档文件安装内核（供打包产物使用）。
// 读取 ArchivePath 指定的归档，验证压缩摘要与产物摘要后解压安装，
// 写入官方清单。失败即 fail-closed，不降级到网络下载。
func (m *Manager) installFromArchive(ctx context.Context) error {
	asset, err := m.Lock.Asset(m.platform(), m.arch())
	if err != nil {
		return fmt.Errorf("kernel: 锁缺当前平台资产: %w", err)
	}

	// 检查归档文件类型和大小（防止目录/超大文件无界读取）
	stat, err := os.Stat(m.ArchivePath)
	if err != nil {
		return fmt.Errorf("kernel: 读取本地归档失败 (%s): %w", m.ArchivePath, err)
	}
	if stat.IsDir() {
		return fmt.Errorf("kernel: 归档路径是目录而非文件: %s", m.ArchivePath)
	}
	if stat.Size() > maxDownloadBytes {
		return fmt.Errorf("kernel: 归档超过 %d 字节上限 (实际 %d 字节): %s",
			maxDownloadBytes, stat.Size(), m.ArchivePath)
	}

	// 读取本地归档
	archive, err := os.ReadFile(m.ArchivePath)
	if err != nil {
		return fmt.Errorf("kernel: 读取本地归档失败 (%s): %w", m.ArchivePath, err)
	}

	// 验证并安装：InstallArchive 会校验 SHA256（压缩+产物）
	if err := InstallArchive(m.BinaryPath, archive, asset.SHA256, asset.BinarySHA256); err != nil {
		return fmt.Errorf("kernel: 本地归档安装失败: %w", err)
	}

	// 写入官方清单：以后 VerifyInstalled 遇到已存在文件时才有版本/来源/完整性可验。
	if err := WriteOfficialManifest(m.BinaryPath, m.Lock, asset, m.platform(), m.arch()); err != nil {
		return fmt.Errorf("kernel: 写清单失败: %w", err)
	}

	return nil
}

// installMissing 执行一次真实的下载/安装（只在 coordinateInstall 的独占段内
// 被调用）。失败时 FetchAndInstall/夹具实现保证不留损坏目标文件。
func (m *Manager) installMissing(ctx context.Context) error {
	// 优先级 1：本地归档（打包产物）
	if m.ArchivePath != "" {
		return m.installFromArchive(ctx)
	}

	// 优先级 2：测试夹具（dev/test）
	if m.Download != nil {
		if !m.AllowTestFixture {
			return ErrFixtureNotAllowed
		}
		_, err := m.Download(ctx)
		return err
	}

	// 优先级 3：网络下载（默认）
	if m.Client == nil {
		return errors.New("kernel: 未配置下载客户端")
	}
	_, err := FetchAndInstall(ctx, m.Client, m.Lock, m.platform(), m.arch(), m.BinaryPath)
	return err
}

func (m *Manager) openLog(nodeID string) (io.Writer, func() error, error) {
	if m.LogPath == "" {
		return io.Discard, func() error { return nil }, nil
	}
	if err := os.MkdirAll(filepath.Dir(m.LogPath), 0o700); err != nil {
		return nil, nil, fmt.Errorf("kernel: 创建日志目录失败: %w", err)
	}
	// 追加写：多任务共用一份内核日志，便于事后核对启动失败原因。
	file, err := os.OpenFile(m.LogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, nil, fmt.Errorf("kernel: 打开内核日志失败: %w", err)
	}
	_, _ = fmt.Fprintf(file, "=== %s node=%s ===\n", time.Now().Format(time.RFC3339), nodeID)
	return file, file.Close, nil
}

func (m *Manager) PortPool() *PortPool {
	m.poolMu.Lock()
	defer m.poolMu.Unlock()
	if m.Pool == nil {
		m.Pool = NewPortPool()
	}
	return m.Pool
}

// SetPortPool 在每次任务开始时换上一个新的端口池。
//
// 为什么换池而不是改池的参数：上一轮任务的 cleanup 可能还在归还端口，
// 换一个新池能让「这一轮从哪个端口开始」和「上一轮还欠哪些端口」互不干扰。
func (m *Manager) SetPortPool(pool *PortPool) {
	if pool == nil {
		return
	}
	m.poolMu.Lock()
	defer m.poolMu.Unlock()
	m.Pool = pool
}

func (m *Manager) readyTimeout() time.Duration {
	if m.ReadyTimeout <= 0 {
		return 15 * time.Second
	}
	return m.ReadyTimeout
}

func (m *Manager) stopGrace() time.Duration {
	if m.StopGrace <= 0 {
		return 3 * time.Second
	}
	return m.StopGrace
}

func (m *Manager) platform() string {
	if m.GOOS != "" {
		return m.GOOS
	}
	return runtime.GOOS
}

func (m *Manager) arch() string {
	if m.GOARCH != "" {
		return m.GOARCH
	}
	return runtime.GOARCH
}

func validateNode(node NodeSpec) error {
	if strings.TrimSpace(node.Host) == "" || node.Port <= 0 || node.Port > 65535 {
		return fmt.Errorf("kernel: 节点 %s 的接入点不完整", node.ID)
	}
	if node.Config != nil {
		// 规范路径守卫：摘要字段与规范配置描述的必须是同一个节点，
		// 否则说明数据不一致（半截写入/脏数据），拒绝而不是猜测哪边正确。
		if node.Config.Protocol != nodeconfig.Protocol(node.Protocol) {
			return fmt.Errorf("kernel: 节点 %s 的摘要协议 %s 与规范配置协议 %s 不一致",
				node.ID, node.Protocol, node.Config.Protocol)
		}
		if !strings.EqualFold(node.Config.Server.Host, node.Host) {
			return fmt.Errorf("kernel: 节点 %s 的摘要接入点与规范配置不一致", node.ID)
		}
		if node.Config.Server.Port != node.Port {
			return fmt.Errorf("kernel: 节点 %s 的摘要端口 %d 与规范配置端口 %d 不一致",
				node.ID, node.Port, node.Config.Server.Port)
		}
		return nil
	}
	if strings.TrimSpace(node.Credential) == "" {
		return fmt.Errorf("kernel: 节点 %s 没有可用凭据，无法生成配置", node.ID)
	}
	switch node.Protocol {
	case "ss", "vmess", "trojan", "hysteria2":
		return nil
	default:
		return fmt.Errorf("%w: %s", ErrUnsupportedProtocol, node.Protocol)
	}
}

// sanitizeID 只保留安全字符，避免节点 ID 变成路径穿越。
func sanitizeID(id string) string {
	var builder strings.Builder
	for _, char := range id {
		switch {
		case char >= 'a' && char <= 'z', char >= 'A' && char <= 'Z', char >= '0' && char <= '9', char == '-', char == '_':
			builder.WriteRune(char)
		default:
			builder.WriteRune('_')
		}
	}
	if builder.Len() == 0 {
		return "node"
	}
	return builder.String()
}

// BuildConfig 生成最小可用的 mihomo 配置：
// 只监听回环、只承载这一个节点、规则是 MATCH 直连该节点。
//
// 刻意不写 `external-controller`、不开 `allow-lan`、不写 `tun`：
// 任何一项都会扩大影响面，而 M2 只需要"这个节点的出口"。
func BuildConfig(node NodeSpec, port int) (string, error) {
	// 接入点/协议/一致性守卫与 OpenNode 共用一套：BuildConfig 也可能被
	// 测试或导出路径直接调用，不能依赖调用方先跑过校验。
	if err := validateNode(node); err != nil {
		return "", err
	}
	var proxy []string
	var err error
	if node.Config != nil {
		// 规范路径：统一生成器保留全部执行参数（WS/SNI/REALITY/端口跳跃）。
		// 凭据已在规范配置里，占位关闭——检查就是用真实凭据连的。
		proxy, err = ProxyEntry(node.Config, "ipcheck-node", false)
	} else {
		// 旧摘要路径：只有 cipher/password/uuid，旧数据没有规范配置，不伪造。
		proxy, err = proxyEntry(node)
	}
	if err != nil {
		return "", err
	}
	lines := []string{
		"# 由 IPCheck 生成，仅用于单节点检查；任务结束即删除",
		fmt.Sprintf("mixed-port: %d", port),
		"allow-lan: false",
		"bind-address: 127.0.0.1",
		"mode: rule",
		"log-level: warning",
		"ipv6: false",
		"proxies:",
	}
	lines = append(lines, proxy...)
	lines = append(lines,
		"rules:",
		"  - MATCH,ipcheck-node",
	)
	config := strings.Join(lines, "\n") + "\n"
	// 出厂自检：连自己生成的配置都解析不过，宁可报错也不把坏配置交给内核。
	if err := CheckConfigSyntax(config); err != nil {
		return "", err
	}
	return config, nil
}

func proxyEntry(node NodeSpec) ([]string, error) {
	head := []string{
		"  - name: ipcheck-node",
		fmt.Sprintf("    type: %s", node.Protocol),
		fmt.Sprintf("    server: %s", strconv.Quote(node.Host)),
		fmt.Sprintf("    port: %d", node.Port),
	}
	switch node.Protocol {
	case "ss":
		// 解析器把 ss 凭据存成 "cipher:password"。
		cipher, password, ok := strings.Cut(node.Credential, ":")
		if !ok || cipher == "" || password == "" {
			return nil, errors.New("kernel: 该 ss 节点凭据格式不是 cipher:password")
		}
		return append(head,
			fmt.Sprintf("    cipher: %s", cipher),
			fmt.Sprintf("    password: %s", strconv.Quote(password)),
		), nil
	case "trojan":
		return append(head,
			fmt.Sprintf("    password: %s", strconv.Quote(node.Credential)),
		), nil
	case "vmess":
		return append(head,
			fmt.Sprintf("    uuid: %s", strconv.Quote(node.Credential)),
			"    alterId: 0",
			"    cipher: auto",
		), nil
	case "hysteria2":
		return append(head,
			fmt.Sprintf("    password: %s", strconv.Quote(node.Credential)),
		), nil
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedProtocol, node.Protocol)
	}
}
