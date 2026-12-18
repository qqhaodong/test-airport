//go:build !windows

package kernel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/probe"
)

func TestBuildConfig(t *testing.T) {
	cases := []struct {
		name string
		node NodeSpec
		want []string
	}{
		{
			name: "ss",
			node: NodeSpec{ID: "n1", Protocol: "ss", Host: "hk.example.com", Port: 8388, Credential: "aes-256-gcm:pass:with:colon"},
			want: []string{
				"    type: ss",
				`    server: "hk.example.com"`,
				"    cipher: aes-256-gcm",
				`    password: "pass:with:colon"`,
			},
		},
		{
			name: "vmess",
			node: NodeSpec{ID: "n2", Protocol: "vmess", Host: "jp.example.com", Port: 443, Credential: "b831381d-6324-4d53-ad4f-8cda48b30811"},
			want: []string{
				"    type: vmess",
				`    uuid: "b831381d-6324-4d53-ad4f-8cda48b30811"`,
				"    alterId: 0",
			},
		},
		{
			name: "trojan",
			node: NodeSpec{ID: "n3", Protocol: "trojan", Host: "sg.example.com", Port: 443, Credential: "secret"},
			want: []string{"    type: trojan", `    password: "secret"`},
		},
		{
			name: "hysteria2",
			node: NodeSpec{ID: "n4", Protocol: "hysteria2", Host: "us.example.com", Port: 8443, Credential: "pwd"},
			want: []string{"    type: hysteria2", `    password: "pwd"`},
		},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			text, err := BuildConfig(item.node, 17890)
			if err != nil {
				t.Fatalf("生成配置失败: %v", err)
			}
			for _, want := range item.want {
				if !strings.Contains(text, want) {
					t.Fatalf("配置缺少 %q:\n%s", want, text)
				}
			}
			// 三条安全不变量：只监听回环、不开局域网、不暴露控制接口
			if !strings.Contains(text, "mixed-port: 17890") ||
				!strings.Contains(text, "allow-lan: false") ||
				!strings.Contains(text, "bind-address: 127.0.0.1") {
				t.Fatalf("配置未限制在回环: \n%s", text)
			}
			if strings.Contains(text, "external-controller") || strings.Contains(text, "tun:") {
				t.Fatal("不应暴露外部控制接口或开启 tun")
			}
			if !strings.Contains(text, "  - MATCH,ipcheck-node") {
				t.Fatal("规则必须把流量交给本节点")
			}
		})
	}
}

func TestBuildConfigRejectsBadSS(t *testing.T) {
	if _, err := BuildConfig(NodeSpec{Protocol: "ss", Host: "h", Port: 1, Credential: "no-cipher"}, 1234); err == nil {
		t.Fatal("ss 凭据格式不对时必须报错")
	}
	if _, err := BuildConfig(NodeSpec{Protocol: "wireguard", Host: "h", Port: 1, Credential: "x"}, 1234); err == nil {
		t.Fatal("未支持协议必须报错")
	}
}

// fakeKernel 把夹具复制到临时目录并写显式测试夹具清单。
// 不在仓库源码旁生成清单，也不改动 testdata 里的原始文件权限。
func fakeKernel(t *testing.T) string {
	t.Helper()
	source, err := filepath.Abs(filepath.Join("testdata", "fake-mihomo.py"))
	if err != nil {
		t.Fatalf("解析路径失败: %v", err)
	}
	payload, err := os.ReadFile(source)
	if err != nil {
		t.Fatalf("读取夹具失败: %v", err)
	}
	binary := filepath.Join(t.TempDir(), "fake-mihomo.py")
	if err := os.WriteFile(binary, payload, 0o700); err != nil {
		t.Fatalf("写出夹具失败: %v", err)
	}
	if err := WriteFixtureManifest(binary, DefaultLock(), runtime.GOOS, runtime.GOARCH); err != nil {
		t.Fatalf("写夹具清单失败: %v", err)
	}
	return binary
}

// 这条用例回答 P0：不是「把 SHA256 填进去就完事」，而是配置生成 → 启动 →
// 就绪 → 回环代理真的能转发。fake mihomo 进程扮演内核，但链路是真的。
func TestManagerStartsKernelAndServesTraffic(t *testing.T) {
	if _, err := os.Stat("/usr/bin/env"); err != nil {
		t.Skip("缺少 /usr/bin/env，跳过需要 python3 的内核桩")
	}
	binary := fakeKernel(t)
	workDir := t.TempDir()

	manager := &Manager{
		BinaryPath:       binary,
		WorkDir:          workDir,
		Lock:             DefaultLock(),
		AllowTestFixture: true,
		ReadyTimeout:     8 * time.Second,
		StopGrace:        time.Second,
		LogPath:          filepath.Join(t.TempDir(), "kernel.log"),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	endpoint, cleanup, err := manager.OpenNode(ctx, NodeSpec{
		ID: "node-ss-1", Name: "香港-01", Protocol: "ss",
		Host: "hk.example.com", Port: 8388, Credential: "aes-256-gcm:test-pass",
	})
	if err != nil {
		t.Fatalf("拉起内核失败: %v", err)
	}
	if endpoint.Kind != "http" || !strings.HasPrefix(endpoint.Addr, "127.0.0.1:") {
		t.Fatalf("端点形态不对: %+v", endpoint)
	}

	// 配置文件必须 0600，且真的写进了凭据（否则内核跑不起来）
	runDirs, err := os.ReadDir(workDir)
	if err != nil || len(runDirs) != 1 {
		t.Fatalf("expected exactly one private run directory, entries=%d err=%v", len(runDirs), err)
	}
	runDir := filepath.Join(workDir, runDirs[0].Name())
	configPath := filepath.Join(runDir, "config.yaml")
	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatalf("配置文件不存在: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("配置权限应为 0600，实际 %o", info.Mode().Perm())
	}

	// 经这个端点真的取到一次 HTTP 响应：证明 CONNECT 转发通了
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("through-kernel"))
	}))
	defer target.Close()
	client := probe.HTTPClient(probe.HTTPProxyDialer{Addr: endpoint.Addr, Timeout: 3 * time.Second}, 5*time.Second)
	response, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("经内核端点请求失败: %v", err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("状态码异常: %d", response.StatusCode)
	}

	if err := cleanup(); err != nil {
		t.Fatalf("cleanup 失败: %v", err)
	}

	// 清理必须彻底：端口归还、配置（含凭据）删除、进程组退出
	if manager.PortPool().InUse() != 0 {
		t.Fatalf("端口未归还: %d", manager.PortPool().InUse())
	}
	if _, err := os.Stat(runDir); !os.IsNotExist(err) {
		t.Fatal("任务目录（含凭据配置）必须被删除")
	}
	// 端口不再可连
	if _, err := probe.HTTPClient(probe.HTTPProxyDialer{Addr: endpoint.Addr, Timeout: 200 * time.Millisecond}, time.Second).
		Get(target.URL); err == nil {
		t.Fatal("内核已停止，端点不应还能用")
	}
}

func TestManagerUsesUniqueWorkDirForConcurrentRunsOfSameNode(t *testing.T) {
	if _, err := os.Stat("/usr/bin/env"); err != nil {
		t.Skip("missing /usr/bin/env for the test kernel")
	}
	binary := fakeKernel(t)
	workDir := t.TempDir()
	manager := &Manager{
		BinaryPath:       binary,
		WorkDir:          workDir,
		Lock:             DefaultLock(),
		AllowTestFixture: true,
		ReadyTimeout:     8 * time.Second,
		StopGrace:        time.Second,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	node := NodeSpec{ID: "same-node", Protocol: "ss", Host: "127.0.0.1", Port: 8388, Credential: "aes-256-gcm:test"}

	_, firstCleanup, err := manager.OpenNode(ctx, node)
	if err != nil {
		t.Fatalf("open first node run: %v", err)
	}
	_, secondCleanup, err := manager.OpenNode(ctx, node)
	if err != nil {
		_ = firstCleanup()
		t.Fatalf("open second node run: %v", err)
	}

	entries, err := os.ReadDir(workDir)
	if err != nil {
		t.Fatalf("read work directory: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("same-node concurrent runs have %d directories, want 2", len(entries))
	}
	for _, entry := range entries {
		configPath := filepath.Join(workDir, entry.Name(), "config.yaml")
		info, err := os.Stat(configPath)
		if err != nil {
			t.Fatalf("run config %s was not preserved: %v", configPath, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("run config permissions = %o, want 600", info.Mode().Perm())
		}
	}

	if err := firstCleanup(); err != nil {
		t.Fatalf("cleanup first run: %v", err)
	}
	remaining, err := os.ReadDir(workDir)
	if err != nil {
		t.Fatalf("read work directory after first cleanup: %v", err)
	}
	if len(remaining) != 1 {
		t.Fatalf("first cleanup removed a concurrent run directory: remaining=%d, want 1", len(remaining))
	}
	if _, err := os.Stat(filepath.Join(workDir, remaining[0].Name(), "config.yaml")); err != nil {
		t.Fatalf("first cleanup removed the second run config: %v", err)
	}
	if err := secondCleanup(); err != nil {
		t.Fatalf("cleanup second run: %v", err)
	}
}

// 内核真的不存在时：错误必须明确，而不是返回一个能用的端点。
// 这里显式清空摘要，验证「未锁定的锁」仍然 fail-closed；完整的正式锁
// 会在缺内核时走真实下载，测试不得触网。
func TestManagerReportsMissingKernel(t *testing.T) {
	unlocked := DefaultLock()
	for i := range unlocked.Assets {
		unlocked.Assets[i].SHA256 = ""
		unlocked.Assets[i].BinarySHA256 = ""
	}
	manager := &Manager{
		BinaryPath: filepath.Join(t.TempDir(), "mihomo"),
		WorkDir:    t.TempDir(),
		Lock:       unlocked,
		Client:     &http.Client{Timeout: time.Second},
	}
	_, _, err := manager.OpenNode(context.Background(), NodeSpec{
		ID: "n1", Protocol: "ss", Host: "h", Port: 1, Credential: "aes-256-gcm:x",
	})
	if err == nil {
		t.Fatal("没有内核时必须失败")
	}
	if !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("错误应说明缺少官方摘要，实际 %v", err)
	}
}

// 生产安装边界：即使绕过启动闸门，EnsureBinary 也必须拒绝未锁定/半锁定/非官方
// 前缀的版本锁，不能靠"启动时检查过了"这一条路径。
func TestManagerRejectsUnlockedLockInProduction(t *testing.T) {
	unlocked := DefaultLock()
	for i := range unlocked.Assets {
		unlocked.Assets[i].SHA256 = ""
		unlocked.Assets[i].BinarySHA256 = ""
	}
	manager := &Manager{
		BinaryPath: filepath.Join(t.TempDir(), "mihomo"),
		WorkDir:    t.TempDir(),
		Lock:       unlocked,
	}
	if _, err := manager.EnsureBinary(context.Background()); !errors.Is(err, ErrChecksumUnset) {
		t.Fatalf("生产安装路径必须拒绝未锁定锁，实际 %v", err)
	}
}

func TestManagerRejectsNonOfficialBaseURLInProduction(t *testing.T) {
	lock := DefaultLock()
	lock.BaseURL = "http://127.0.0.1:18080"
	manager := &Manager{
		BinaryPath: filepath.Join(t.TempDir(), "mihomo"),
		WorkDir:    t.TempDir(),
		Lock:       lock,
	}
	if _, err := manager.EnsureBinary(context.Background()); !errors.Is(err, ErrNonOfficialBaseURL) {
		t.Fatalf("生产安装路径必须拒绝非官方下载前缀，实际 %v", err)
	}
}

// 生产配置（AllowTestFixture=false）不得走测试注入的下载实现：
// 即使有人把注入塞进生产装配，也必须立刻拒绝，不能把夹具当真实内核。
func TestManagerRejectsFixtureDownloadInProduction(t *testing.T) {
	manager := &Manager{
		BinaryPath:       filepath.Join(t.TempDir(), "mihomo"),
		WorkDir:          t.TempDir(),
		Lock:             DefaultLock(),
		AllowTestFixture: false,
		Download: func(context.Context) (string, error) {
			t.Fatal("生产路径不应调用测试下载实现")
			return "", nil
		},
	}
	_, err := manager.EnsureBinary(context.Background())
	if !errors.Is(err, ErrFixtureNotAllowed) {
		t.Fatalf("生产路径必须返回 ErrFixtureNotAllowed，实际 %v", err)
	}
}

// TestInstallFromArchiveSuccess 验证从本地归档成功安装内核。
func TestInstallFromArchiveSuccess(t *testing.T) {
	// 使用仓库中真实的 mihomo 归档（已验证摘要）
	archivePath := filepath.Join("..", "..", "..", "clash-kernel", "archives",
		"mihomo-"+runtime.GOOS+"-"+runtime.GOARCH+"-v1.19.14.gz")
	if _, err := os.Stat(archivePath); err != nil {
		t.Skipf("归档不存在，跳过测试: %s", archivePath)
	}

	binaryPath := filepath.Join(t.TempDir(), "mihomo")
	manager := &Manager{
		BinaryPath:  binaryPath,
		WorkDir:     t.TempDir(),
		Lock:        DefaultLock(),
		ArchivePath: archivePath,
	}

	binary, err := manager.EnsureBinary(context.Background())
	if err != nil {
		t.Fatalf("从本地归档安装失败: %v", err)
	}
	if binary != binaryPath {
		t.Fatalf("返回路径不符: got %s, want %s", binary, binaryPath)
	}

	// 验证二进制已安装且可执行
	stat, err := os.Stat(binaryPath)
	if err != nil {
		t.Fatalf("安装后文件不存在: %v", err)
	}
	if stat.Mode()&0o111 == 0 {
		t.Fatalf("二进制没有可执行权限: %o", stat.Mode())
	}

	// 验证清单已写入
	manifestPath := ManifestPath(binaryPath)
	if _, err := os.Stat(manifestPath); err != nil {
		t.Fatalf("清单文件不存在: %v", err)
	}
}

// TestInstallFromArchiveMissingFile 验证归档文件不存在时 fail-closed。
func TestInstallFromArchiveMissingFile(t *testing.T) {
	manager := &Manager{
		BinaryPath:  filepath.Join(t.TempDir(), "mihomo"),
		WorkDir:     t.TempDir(),
		Lock:        DefaultLock(),
		ArchivePath: "/nonexistent/path/to/archive.gz",
	}

	_, err := manager.EnsureBinary(context.Background())
	if err == nil {
		t.Fatal("归档不存在时应报错")
	}
	if !strings.Contains(err.Error(), "读取本地归档失败") {
		t.Fatalf("错误消息应提示归档读取失败，实际: %v", err)
	}
}

// TestInstallFromArchiveInvalidChecksum 验证归档摘要不匹配时 fail-closed。
func TestInstallFromArchiveInvalidChecksum(t *testing.T) {
	// 创建一个内容不匹配的归档
	tmpDir := t.TempDir()
	fakeArchive := filepath.Join(tmpDir, "fake.gz")
	if err := os.WriteFile(fakeArchive, []byte("fake content"), 0o600); err != nil {
		t.Fatalf("创建假归档失败: %v", err)
	}

	manager := &Manager{
		BinaryPath:  filepath.Join(tmpDir, "mihomo"),
		WorkDir:     tmpDir,
		Lock:        DefaultLock(),
		ArchivePath: fakeArchive,
	}

	_, err := manager.EnsureBinary(context.Background())
	if err == nil {
		t.Fatal("归档摘要不匹配时应报错")
	}
	if !strings.Contains(err.Error(), "本地归档安装失败") {
		t.Fatalf("错误消息应提示安装失败，实际: %v", err)
	}
}

// TestInstallMissingPriorityArchivePath 验证安装优先级：ArchivePath > Download > 网络。
func TestInstallMissingPriorityArchivePath(t *testing.T) {
	archivePath := filepath.Join("..", "..", "..", "clash-kernel", "archives",
		"mihomo-"+runtime.GOOS+"-"+runtime.GOARCH+"-v1.19.14.gz")
	if _, err := os.Stat(archivePath); err != nil {
		t.Skipf("归档不存在，跳过测试: %s", archivePath)
	}

	downloadCalled := false
	manager := &Manager{
		BinaryPath:       filepath.Join(t.TempDir(), "mihomo"),
		WorkDir:          t.TempDir(),
		Lock:             DefaultLock(),
		ArchivePath:      archivePath,
		AllowTestFixture: true,
		Download: func(context.Context) (string, error) {
			downloadCalled = true
			t.Fatal("ArchivePath 存在时不应调用 Download")
			return "", nil
		},
	}

	_, err := manager.EnsureBinary(context.Background())
	if err != nil {
		t.Fatalf("安装失败: %v", err)
	}
	if downloadCalled {
		t.Fatal("ArchivePath 优先级应高于 Download")
	}
}

// TestInstallFromArchiveFailClosed 验证归档安装失败不降级到网络下载。
func TestInstallFromArchiveFailClosed(t *testing.T) {
	networkCalled := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		networkCalled = true
		t.Fatal("归档安装失败时不应尝试网络下载")
	}))
	defer server.Close()

	lock := DefaultLock()
	lock.BaseURL = server.URL

	manager := &Manager{
		BinaryPath:  filepath.Join(t.TempDir(), "mihomo"),
		WorkDir:     t.TempDir(),
		Lock:        lock,
		Client:      &http.Client{Timeout: time.Second},
		ArchivePath: "/nonexistent/archive.gz",
	}

	_, err := manager.EnsureBinary(context.Background())
	if err == nil {
		t.Fatal("归档不存在时应报错")
	}
	if networkCalled {
		t.Fatal("归档安装失败不应降级到网络下载（fail-closed）")
	}
}

// TestInstallFromArchiveRejectsDirectory 验证归档路径是目录时 fail-closed。
func TestInstallFromArchiveRejectsDirectory(t *testing.T) {
	tmpDir := t.TempDir()
	archiveDir := filepath.Join(tmpDir, "fake-archive")
	if err := os.Mkdir(archiveDir, 0o700); err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}

	manager := &Manager{
		BinaryPath:  filepath.Join(tmpDir, "mihomo"),
		WorkDir:     tmpDir,
		Lock:        DefaultLock(),
		ArchivePath: archiveDir,
	}

	_, err := manager.EnsureBinary(context.Background())
	if err == nil {
		t.Fatal("归档路径是目录时应报错")
	}
	if !strings.Contains(err.Error(), "归档路径是目录") {
		t.Fatalf("错误消息应提示路径是目录，实际: %v", err)
	}
}

// TestInstallFromArchiveRejectsOversizedFile 验证超大归档被拒绝（防止无界读取）。
func TestInstallFromArchiveRejectsOversizedFile(t *testing.T) {
	tmpDir := t.TempDir()
	// 创建一个超过 maxDownloadBytes (64MB) 的假归档
	oversizedFile := filepath.Join(tmpDir, "oversized.gz")
	file, err := os.Create(oversizedFile)
	if err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}
	// 写入 65MB 的数据（超过 64MB 上限）
	const oversizeLimit = 65 << 20
	if err := file.Truncate(oversizeLimit); err != nil {
		_ = file.Close()
		t.Fatalf("扩展文件失败: %v", err)
	}
	_ = file.Close()

	manager := &Manager{
		BinaryPath:  filepath.Join(tmpDir, "mihomo"),
		WorkDir:     tmpDir,
		Lock:        DefaultLock(),
		ArchivePath: oversizedFile,
	}

	_, err = manager.EnsureBinary(context.Background())
	if err == nil {
		t.Fatal("超大归档应被拒绝")
	}
	if !strings.Contains(err.Error(), "归档超过") && !strings.Contains(err.Error(), "字节上限") {
		t.Fatalf("错误消息应提示超过大小上限，实际: %v", err)
	}
}

// TestArchivePathMissingFailsClosed 验证 packaged 布局归档缺失时 fail-closed（不回退网络）。
func TestArchivePathMissingFailsClosed(t *testing.T) {
	// 模拟 packaged 布局：ArchivePath 已设置但文件不存在
	// 不设置 Client，因为如果回退到网络会因为 Client == nil 失败（不同的错误）
	manager := &Manager{
		BinaryPath:  filepath.Join(t.TempDir(), "mihomo"),
		WorkDir:     t.TempDir(),
		Lock:        DefaultLock(),
		Client:      nil, // Client 为 nil：如果回退网络会得到 "未配置下载客户端" 错误
		ArchivePath: "/packaged/Resources/clash-kernel/mihomo-darwin-arm64-v1.19.14.gz",
	}

	_, err := manager.EnsureBinary(context.Background())
	if err == nil {
		t.Fatal("归档不存在时应报错")
	}
	// 验证错误是归档读取失败（os.Stat 失败），而非网络下载相关错误
	if !strings.Contains(err.Error(), "读取本地归档失败") {
		t.Errorf("错误消息应提示归档读取失败，实际: %v", err)
	}
	// 如果回退到网络，会得到 "未配置下载客户端" 错误；
	// 现在得到 "读取本地归档失败"，证明没有回退（fail-closed）。
	if strings.Contains(err.Error(), "未配置下载客户端") {
		t.Fatal("不应回退到网络下载路径（期望归档读取失败，而非下载客户端错误）")
	}
}

// TestDevLayoutAllowsNetworkDownload 验证 dev 布局（ArchivePath 为空）允许网络下载。
func TestDevLayoutAllowsNetworkDownload(t *testing.T) {
	// 准备真实归档数据（使用仓库中的归档）
	archivePath := filepath.Join("..", "..", "..", "clash-kernel", "archives",
		"mihomo-"+runtime.GOOS+"-"+runtime.GOARCH+"-v1.19.14.gz")
	archiveBytes, err := os.ReadFile(archivePath)
	if err != nil {
		t.Skipf("归档不存在，跳过测试: %v", err)
	}

	networkCalled := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		networkCalled = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(archiveBytes)
	}))
	defer server.Close()

	lock := DefaultLock()
	lock.BaseURL = server.URL

	binaryPath := filepath.Join(t.TempDir(), "mihomo")
	// dev 布局：ArchivePath 为空，应允许网络下载
	// 使用 AllowTestFixture 绕过生产锁验证（允许自定义 BaseURL）
	manager := &Manager{
		BinaryPath:       binaryPath,
		WorkDir:          t.TempDir(),
		Lock:             lock,
		Client:           &http.Client{Timeout: 5 * time.Second},
		ArchivePath:      "", // 空路径 = dev 布局
		AllowTestFixture: true,
	}

	binary, err := manager.EnsureBinary(context.Background())
	if err != nil {
		t.Fatalf("dev 布局应允许网络下载，但失败: %v", err)
	}
	if binary != binaryPath {
		t.Errorf("返回路径不符: got %s, want %s", binary, binaryPath)
	}
	if !networkCalled {
		t.Fatal("dev 布局（ArchivePath 为空）应调用网络下载")
	}

	// 验证二进制已安装
	if _, err := os.Stat(binaryPath); err != nil {
		t.Errorf("二进制应已安装: %v", err)
	}
}
