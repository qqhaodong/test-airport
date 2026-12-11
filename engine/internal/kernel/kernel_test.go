package kernel

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func gzipBytes(t *testing.T, payload []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := gzip.NewWriter(&buffer)
	if _, err := writer.Write(payload); err != nil {
		t.Fatalf("gzip 写入失败: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("gzip 关闭失败: %v", err)
	}
	return buffer.Bytes()
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取 %s 失败: %v", path, err)
	}
	return data
}

func sha(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// buildTestExecutable 创建一个简单的 Windows 可执行文件用于测试。
// 它编译一个输出指定消息的 Go 程序。
func buildTestExecutable(t *testing.T, message string) ([]byte, error) {
	t.Helper()
	tmpDir := t.TempDir()
	srcFile := filepath.Join(tmpDir, "main.go")
	outFile := filepath.Join(tmpDir, "test.exe")

	// 创建简单的 Go 程序
	src := fmt.Sprintf(`package main
import "fmt"
func main() {
	fmt.Println(%q)
}
`, message)

	if err := os.WriteFile(srcFile, []byte(src), 0600); err != nil {
		return nil, fmt.Errorf("写入源文件失败: %w", err)
	}

	// 编译程序
	cmd := exec.Command("go", "build", "-o", outFile, srcFile)
	if output, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("编译测试可执行文件失败: %w\n%s", err, output)
	}

	// 读取可执行文件
	data, err := os.ReadFile(outFile)
	if err != nil {
		return nil, fmt.Errorf("读取可执行文件失败: %w", err)
	}

	return data, nil
}

// 正式锁必须完整：版本固定、每个资产的压缩摘要与解压产物摘要都是 64 位十六进制。
// 这是 C1 的核心——默认安装路径不再"先空着 fail-closed"，而是真实可校验。
func TestDefaultLockIsFullyLocked(t *testing.T) {
	lock := DefaultLock()
	if Version != "1.19.14" {
		t.Fatalf("锁定版本应为 1.19.14，实际 %q", Version)
	}
	if lock.Version != Version {
		t.Fatalf("锁版本 %q 与常量 %q 不一致", lock.Version, Version)
	}
	for _, asset := range lock.Assets {
		if !validSHA256(asset.SHA256) {
			t.Errorf("资产 %s 的压缩摘要不是有效 sha256: %q", asset.Name, asset.SHA256)
		}
		if !validSHA256(asset.BinarySHA256) {
			t.Errorf("资产 %s 的解压产物摘要不是有效 sha256: %q", asset.Name, asset.BinarySHA256)
		}
	}
	if err := lock.Validate(); err != nil {
		t.Fatalf("完整的正式锁必须通过 Validate: %v", err)
	}
	if err := lock.ValidateProduction(); err != nil {
		t.Fatalf("完整的正式锁必须通过生产闸门: %v", err)
	}
	if _, err := lock.Asset("darwin", "arm64"); err != nil {
		t.Fatalf("darwin/arm64 应当有资产: %v", err)
	}
	if _, err := lock.Asset("plan9", "mips"); err == nil {
		t.Fatal("未登记平台必须返回错误")
	}
}

// TestDefaultLockIsProductionReady 是 `pnpm build:engine` 的构建闸门目标：
// 空摘要、缺平台、非官方下载前缀都会让构建直接失败。
func TestDefaultLockIsProductionReady(t *testing.T) {
	lock := DefaultLock()
	if err := lock.ValidateProduction(); err != nil {
		t.Fatalf("正式版本锁未通过构建闸门: %v", err)
	}
	if lock.BaseURL != "" {
		t.Fatalf("正式版本锁不得内置自定义下载前缀，实际 %q", lock.BaseURL)
	}
	for _, asset := range lock.Assets {
		if !validSHA256(asset.BinarySHA256) {
			t.Errorf("资产 %s 缺少可验证的产物摘要", asset.Name)
		}
	}
}

// 空摘要（整锁为空或只填一半）必须在生产闸门失败，不能进入正式安装路径。
func TestProductionLockRejectsEmptyChecksum(t *testing.T) {
	empty := DefaultLock()
	for i := range empty.Assets {
		empty.Assets[i].SHA256 = ""
		empty.Assets[i].BinarySHA256 = ""
	}
	if err := empty.ValidateProduction(); !errors.Is(err, ErrChecksumUnset) {
		t.Fatalf("空摘要必须返回 ErrChecksumUnset，实际 %v", err)
	}

	half := DefaultLock()
	for i := range half.Assets {
		half.Assets[i].BinarySHA256 = "" // 只锁压缩包、不锁产物
	}
	if err := half.ValidateProduction(); !errors.Is(err, ErrChecksumUnset) {
		t.Fatalf("产物摘要为空必须返回 ErrChecksumUnset，实际 %v", err)
	}
}

// 生产闸门不接受自定义下载前缀：否则正式路径可以被指到本地测试桩。
func TestProductionLockRejectsNonOfficialBaseURL(t *testing.T) {
	lock := DefaultLock()
	lock.BaseURL = "http://127.0.0.1:18080"
	if err := lock.ValidateProduction(); !errors.Is(err, ErrNonOfficialBaseURL) {
		t.Fatalf("自定义下载前缀必须被生产闸门拒绝，实际 %v", err)
	}

	explicitOfficial := DefaultLock()
	explicitOfficial.BaseURL = OfficialBase
	if err := explicitOfficial.ValidateProduction(); err != nil {
		t.Fatalf("显式官方前缀应通过生产闸门: %v", err)
	}
}

// 生产闸门必须确认当前平台有锁定资产，避免出现"能构建、启动后却没有内核"的发布包。
func TestProductionLockRequiresCurrentPlatformAsset(t *testing.T) {
	if err := DefaultLock().ValidateProductionFor("windows", "arm64"); !errors.Is(err, ErrAssetNotFound) {
		t.Fatalf("未登记平台必须返回 ErrAssetNotFound，实际 %v", err)
	}
	if err := DefaultLock().ValidateProductionFor(runtime.GOOS, runtime.GOARCH); err != nil {
		t.Fatalf("当前平台应通过生产闸门: %v", err)
	}
}

// 用真实的锁定摘要验证"被篡改资产"：摘要不符时既不安装也不落盘。
func TestTamperedAssetAgainstProductionLockIsRejected(t *testing.T) {
	lock := DefaultLock()
	asset, err := lock.Asset("darwin", "arm64")
	if err != nil {
		t.Fatalf("取锁定资产失败: %v", err)
	}
	tampered := []byte("this is not the official mihomo archive")
	if err := Verify(tampered, asset.SHA256); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("篡改内容必须返回 ErrChecksumMismatch，实际 %v", err)
	}
	dest := filepath.Join(t.TempDir(), "mihomo")
	if err := InstallArchive(dest, tampered, asset.SHA256, asset.BinarySHA256); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("篡改资产安装必须返回 ErrChecksumMismatch，实际 %v", err)
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatal("篡改资产不得落盘")
	}
}

// 空期望摘要仍然拒绝：这是"未锁定"与"锁定后校验"之间的分界线，不因锁已填充而放宽。
func TestVerifyRejectsEmptyExpectedDigest(t *testing.T) {
	if err := Verify([]byte("any bytes"), ""); !errors.Is(err, ErrChecksumUnset) {
		t.Fatalf("空摘要必须拒绝校验，实际 %v", err)
	}
}

func TestInstallVerifiesBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "mihomo")
	payload := []byte("fake-kernel-binary")

	err := Install(dest, payload, sha("something-else"))
	if err == nil {
		t.Fatal("摘要不匹配必须报错")
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatal("校验失败时不允许留下目标文件")
	}

	if err := Install(dest, payload, sha(string(payload))); err != nil {
		t.Fatalf("摘要正确时应安装成功: %v", err)
	}
	info, err := os.Stat(dest)
	if err != nil {
		t.Fatalf("安装后文件应存在: %v", err)
	}
	// 权限检查：Unix 要求 0700，Windows 只验证文件存在且可读
	if runtime.GOOS != "windows" {
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("内核文件权限应为 0700，实际 %o", info.Mode().Perm())
		}
	} else {
		// Windows: 验证文件是常规文件且大小正确
		if !info.Mode().IsRegular() {
			t.Fatalf("内核文件应为常规文件，实际 %v", info.Mode())
		}
		if info.Size() != int64(len(payload)) {
			t.Fatalf("内核文件大小应为 %d，实际 %d", len(payload), info.Size())
		}
	}
}

// 官方资产是 .gz：安装后必须得到可执行文件，而且能真的跑起来。
func TestFetchAndInstallDecompressesAndRuns(t *testing.T) {
	// 创建平台特定的可执行测试内核
	var script []byte
	var err error
	if runtime.GOOS == "windows" {
		// Windows: 编译一个简单的可执行文件
		script, err = buildTestExecutable(t, "mihomo-ready")
		if err != nil {
			t.Fatalf("创建 Windows 测试可执行文件失败: %v", err)
		}
	} else {
		// Unix: 使用 shell 脚本
		script = []byte("#!/bin/sh\necho mihomo-ready\n")
	}

	archive := gzipBytes(t, script)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.19.14/good.gz":
			_, _ = w.Write(archive)
		case "/v1.19.14/bad.gz":
			_, _ = w.Write([]byte("tampered"))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	// 使用平台特定的 GOOS/GOARCH
	lock := Lock{Version: "1.19.14", BaseURL: server.URL, Assets: []Asset{{
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Name: "good.gz",
		SHA256:       sha(string(archive)),
		BinarySHA256: sha(string(script)),
	}}}
	// Windows 上可执行文件需要 .exe 扩展名
	destName := "mihomo"
	if runtime.GOOS == "windows" {
		destName = "mihomo.exe"
	}
	dest := filepath.Join(t.TempDir(), destName)

	t.Run("摘要正确则解压安装并可执行", func(t *testing.T) {
		asset, err := FetchAndInstall(context.Background(), server.Client(), lock, runtime.GOOS, runtime.GOARCH, dest)
		if err != nil {
			t.Fatalf("应当成功: %v", err)
		}
		if asset.SHA256 != sha(string(archive)) {
			t.Fatal("返回资产应带上压缩包的锁定摘要")
		}
		if IsGzip(mustRead(t, dest)) {
			t.Fatal("落盘的必须是解压后的可执行文件，不是压缩包本身")
		}
		out, err := exec.Command(dest).Output()
		if err != nil {
			t.Fatalf("安装产物应当可以启动: %v", err)
		}
		if string(out) != "mihomo-ready\n" {
			t.Fatalf("安装产物输出异常: %q", string(out))
		}
	})

	t.Run("内容被替换则拒绝且不落盘", func(t *testing.T) {
		tampered := lock
		tampered.Assets = []Asset{{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Name: "bad.gz",
			SHA256: sha("expected"), BinarySHA256: sha("expected-product")}}
		other := filepath.Join(t.TempDir(), "mihomo")
		if _, err := FetchAndInstall(context.Background(), server.Client(), tampered, runtime.GOOS, runtime.GOARCH, other); err == nil {
			t.Fatal("摘要不一致必须失败")
		}
		if _, err := os.Stat(other); !os.IsNotExist(err) {
			t.Fatal("失败时不应产生文件")
		}
	})

	t.Run("解压产物与锁内产物摘要不一致则拒绝且不落盘", func(t *testing.T) {
		// 压缩资产摘要正确，但锁里的产物摘要指向别的内容：
		// 可信压缩包内容绑定必须在落盘前拦下，不装"推导链断裂"的产物。
		mismatched := Lock{Version: "1.19.14", BaseURL: server.URL, Assets: []Asset{{
			GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Name: "good.gz",
			SHA256:       sha(string(archive)),
			BinarySHA256: sha("some-other-product"),
		}}}
		other := filepath.Join(t.TempDir(), "mihomo")
		if _, err := FetchAndInstall(context.Background(), server.Client(), mismatched, runtime.GOOS, runtime.GOARCH, other); err == nil {
			t.Fatal("解压产物与锁内产物摘要不一致必须失败")
		}
		if _, err := os.Stat(other); !os.IsNotExist(err) {
			t.Fatal("失败时不应产生文件")
		}
	})

	t.Run("未锁定摘要直接拒绝下载", func(t *testing.T) {
		unset := Lock{Version: "1.19.14", BaseURL: server.URL, Assets: []Asset{{GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Name: "good.gz"}}}
		if _, err := FetchAndInstall(context.Background(), server.Client(), unset, runtime.GOOS, runtime.GOARCH, dest); err == nil {
			t.Fatal("没有 sha256 时不允许下载")
		}
		// 只锁压缩摘要、不锁产物摘要同样拒绝（fail-closed）。
		halfSet := Lock{Version: "1.19.14", BaseURL: server.URL, Assets: []Asset{{
			GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, Name: "good.gz", SHA256: sha(string(archive)),
		}}}
		if _, err := FetchAndInstall(context.Background(), server.Client(), halfSet, runtime.GOOS, runtime.GOARCH, dest); err == nil {
			t.Fatal("产物摘要未锁定时不允许下载")
		}
	})
}

// 反向：资产名是 .gz 但内容是明文，不能把压缩包（或明文）当内核装上。
func TestInstallArchiveRejectsNonGzip(t *testing.T) {
	dir := t.TempDir()
	dest := filepath.Join(dir, "mihomo.gz")
	plain := []byte("#!/bin/sh\necho hi\n")
	err := InstallArchive(dest, plain, sha(string(plain)), sha(string(plain)))
	if !errors.Is(err, ErrNotGzip) {
		t.Fatalf("应返回 ErrNotGzip，实际 %v", err)
	}
	if _, statErr := os.Stat(dest); !os.IsNotExist(statErr) {
		t.Fatal("拒绝时必须不落盘")
	}
}

// 反向：解压有界，压缩炸弹不能把内存写满。
func TestDecompressGzipIsBounded(t *testing.T) {
	archive := gzipBytes(t, bytes.Repeat([]byte("a"), 4096))
	if _, err := DecompressGzip(archive, 1024); err == nil {
		t.Fatal("超过上限必须失败")
	}
	out, err := DecompressGzip(archive, 8192)
	if err != nil {
		t.Fatalf("上限内应成功: %v", err)
	}
	if len(out) != 4096 {
		t.Fatalf("解压长度异常: %d", len(out))
	}
}

func TestPortPoolHandsOutUniqueLoopbackPorts(t *testing.T) {
	pool := NewPortPool()
	seen := map[int]bool{}
	for i := 0; i < 20; i++ {
		port, err := pool.Acquire()
		if err != nil {
			t.Fatalf("第 %d 次分配失败: %v", i, err)
		}
		if port <= 0 || port > 65535 {
			t.Fatalf("端口越界: %d", port)
		}
		if seen[port] {
			t.Fatalf("端口 %d 被重复分配", port)
		}
		seen[port] = true
	}
	if pool.InUse() != 20 {
		t.Fatalf("在用端口应为 20，实际 %d", pool.InUse())
	}
	for port := range seen {
		pool.Release(port)
	}
	if pool.InUse() != 0 {
		t.Fatal("归还后应为 0")
	}
}

// freePort 借一个当前可用的回环端口号（立刻释放），用来当端口池起点。
func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("取空闲端口失败: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return port
}

// 设置里的「测试实例端口 / 监听端口起始」必须真的被分配到，
// 否则用户在设置页改端口只是改了一个没人看的数字（v1 审查问题 5）。
func TestPortPoolHonoursConfiguredPorts(t *testing.T) {
	base := freePort(t)
	preferred := freePort(t)
	pool := NewPortPoolAt(base, preferred)
	if pool.Base() != base {
		t.Fatalf("端口池起点应为 %d，实际 %d", base, pool.Base())
	}
	first, err := pool.Acquire()
	if err != nil {
		t.Fatalf("第一次分配失败: %v", err)
	}
	if first != preferred {
		t.Fatalf("第一枚端口应优先用测试实例端口 %d，实际 %d", preferred, first)
	}
	second, err := pool.Acquire()
	if err != nil {
		t.Fatalf("第二次分配失败: %v", err)
	}
	if second != base {
		t.Fatalf("第二枚端口应从监听端口起始 %d 顺延，实际 %d", base, second)
	}
	third, err := pool.Acquire()
	if err != nil {
		t.Fatalf("第三次分配失败: %v", err)
	}
	if third <= base || third >= base+portPoolSpan {
		t.Fatalf("第三枚端口应落在端口池区间 %d–%d 内，实际 %d", base+1, base+portPoolSpan-1, third)
	}
	if third == second || third == first {
		t.Fatalf("三次分配必须互不相同，实际 %d / %d / %d", first, second, third)
	}
	if pool.InUse() != 3 {
		t.Fatalf("在用端口应为 3，实际 %d", pool.InUse())
	}
}

// 起点被占、首选项被占时不能卡死：要么顺延，要么退回随机端口。
func TestPortPoolFallsBackWhenConfiguredPortsBusy(t *testing.T) {
	base := freePort(t)
	preferred := freePort(t)
	blocked, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(preferred)))
	if err != nil {
		t.Fatalf("占住首选端口失败: %v", err)
	}
	defer func() { _ = blocked.Close() }()
	pool := NewPortPoolAt(base, preferred)
	first, err := pool.Acquire()
	if err != nil {
		t.Fatalf("分配失败: %v", err)
	}
	if first == preferred {
		t.Fatalf("首选端口被占时不应再分配 %d", preferred)
	}
	if first != base {
		t.Fatalf("首选端口不可用时应顺延到起点 %d，实际 %d", base, first)
	}
}

// 非法设置值不能把检查卡死：退回随机端口。
func TestPortPoolIgnoresInvalidSettings(t *testing.T) {
	pool := NewPortPoolAt(0, 70000)
	if pool.Base() != 0 {
		t.Fatalf("非法起点应退回随机端口，实际 %d", pool.Base())
	}
	port, err := pool.Acquire()
	if err != nil {
		t.Fatalf("分配失败: %v", err)
	}
	if port < 1024 {
		t.Fatalf("应拿到常规回环端口，实际 %d", port)
	}
}

func TestProcessStopsWithoutOrphan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("使用 Unix shell 和进程组")
	}
	pool := NewPortPool()
	port, err := pool.Acquire()
	if err != nil {
		t.Fatalf("分配端口失败: %v", err)
	}
	// 用 shell 起一个真实子进程，它自己不再监听端口：就绪探测会失败，
	// 这里只验证「停止后进程被回收」这条安全属性。
	process, err := Start("/bin/sh", []string{"-c", "sleep 30"}, nil, t.TempDir(), &syncWriter{}, &syncWriter{})
	if err != nil {
		t.Fatalf("启动子进程失败: %v", err)
	}
	pid := process.PID()
	if pid <= 0 {
		t.Fatal("应拿到真实 pid")
	}
	process.SetPort(port)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if err := process.WaitReady(ctx, 300*time.Millisecond); err == nil {
		t.Fatal("没有监听端口时 WaitReady 必须失败")
	}
	stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer stopCancel()
	if err := process.Stop(stopCtx, 200*time.Millisecond); err != nil {
		t.Fatalf("停止失败: %v", err)
	}
	if process.Alive() {
		t.Fatal("Stop 返回后进程不应还活着")
	}
	// kill(pid, 0) 失败 => 进程确实不存在（没有孤儿）
	if err := checkGone(pid); err != nil {
		t.Fatalf("父进程回收后仍留下孤儿: %v", err)
	}
}

type syncWriter struct{ mu sync.Mutex }

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(p), nil
}

// TestDefaultLockMatchesOfficialReleaseEvidence 核验「官方发布资产 ↔ 锁文件」。
//
// 证据文件由 scripts/evidence/verify-mihomo-checksum-source.mjs 从 GitHub 官方
// release 页抓取归档。这里做四项真正的核验：
//  1. 锁里的每个资产名都确实存在于 v1.19.14 官方资产列表（不是臆造的下载地址）；
//  2. 压缩资产 SHA256 与官方资产页展示的平台 digest 逐字相等（可验证的官方资产摘要）；
//  3. 解压产物摘要与 docs/evidence/m2/mihomo-v1.19.14-lock-verification.json 里
//     的实测值一致（该文件由 TestOfficialKernelAssetsMatchProductionLock 用真实
//     官方归档生成，记录大小与摘要）；
//  4. 锁本身通过 Validate()，URL() 拼出的确实是官方 v1.19.14 下载地址。
func TestDefaultLockMatchesOfficialReleaseEvidence(t *testing.T) {
	lock := DefaultLock()
	if Version != "1.19.14" {
		t.Fatalf("锁定版本应为 1.19.14，实际 %q", Version)
	}
	if lock.Version != Version {
		t.Fatalf("锁文件版本 %q 与常量 %q 不一致", lock.Version, Version)
	}

	evidencePath := filepath.Join("..", "..", "..", "docs", "evidence", "m2", "mihomo-v1.19.14-official.json")
	_, evidence, err := readAndValidateOfficialEvidence(evidencePath, lock)
	if err != nil {
		t.Fatalf("读取官方来源证据失败（先跑 pnpm evidence:mihomo-source）: %v", err)
	}
	// Fail-closed: 版本必须精确匹配
	if evidence.Version == "" {
		t.Fatal("证据版本为空，必须明确记录")
	}
	if evidence.Version != lock.Version {
		t.Fatalf("证据版本 %q 与锁版本 %q 不一致", evidence.Version, lock.Version)
	}
	// Fail-closed: 官方资产数必须 >= 锁资产数（官方有更多平台资产，但我们只锁定需要的）
	if len(evidence.OfficialAssets) < len(lock.Assets) {
		t.Fatalf("官方资产数 %d 少于锁资产数 %d，证据不完整", len(evidence.OfficialAssets), len(lock.Assets))
	}
	// Fail-closed: 证据中记录的锁资产名数量必须与锁资产数相等
	if len(evidence.Lock.AssetNames) != len(lock.Assets) {
		t.Fatalf("证据列表资产数 %d 与锁资产数 %d 不一致", len(evidence.Lock.AssetNames), len(lock.Assets))
	}
	// Fail-closed: 检查重复名称
	seen := make(map[string]bool)
	for _, name := range evidence.Lock.AssetNames {
		if seen[name] {
			t.Fatalf("证据列表中资产名重复: %s", name)
		}
		seen[name] = true
	}

	verified := readLockVerificationEvidence(t)

	for index, asset := range lock.Assets {
		officialDigest, ok := evidence.OfficialAssets[asset.Name]
		if !ok {
			t.Errorf("资产 %s 不在官方 v1.19.14 资产列表里，下载地址可能是臆造的", asset.Name)
			continue
		}
		// Fail-closed: digest 必须非空且格式有效
		if officialDigest == "" {
			t.Errorf("资产 %s 的官方 digest 为空", asset.Name)
			continue
		}
		if !validSHA256(officialDigest) {
			t.Errorf("资产 %s 的官方 digest %q 格式无效", asset.Name, officialDigest)
			continue
		}
		if !strings.EqualFold(officialDigest, asset.SHA256) {
			t.Errorf("资产 %s 的压缩摘要 %q 与官方平台 digest %q 不一致",
				asset.Name, asset.SHA256, officialDigest)
		}
		if want := fmt.Sprintf("%s/v%s/%s", OfficialBase, lock.Version, asset.Name); lock.URL(asset) != want {
			t.Errorf("资产 %d 下载地址不是官方地址: %s", index, lock.URL(asset))
		}
		measured, ok := verified[asset.Name]
		if !ok {
			t.Errorf("资产 %s 缺少真实归档实测证据（lock-verification.json）", asset.Name)
			continue
		}
		// Fail-closed: 实测证据的关键字段必须非空
		if measured.ArchiveSHA256 == "" {
			t.Errorf("资产 %s 的实测压缩摘要为空", asset.Name)
		} else if !strings.EqualFold(measured.ArchiveSHA256, asset.SHA256) {
			t.Errorf("资产 %s 的压缩摘要与实测值不一致: 锁 %q / 实测 %q",
				asset.Name, asset.SHA256, measured.ArchiveSHA256)
		}
		if measured.ProductSHA256 == "" {
			t.Errorf("资产 %s 的实测产物摘要为空", asset.Name)
		} else if !strings.EqualFold(measured.ProductSHA256, asset.BinarySHA256) {
			t.Errorf("资产 %s 的产物摘要与实测值不一致: 锁 %q / 实测 %q",
				asset.Name, asset.BinarySHA256, measured.ProductSHA256)
		}
		if measured.OfficialPageDigest == "" {
			t.Errorf("资产 %s 的实测记录缺少官方页面 digest", asset.Name)
		} else if !strings.EqualFold(measured.OfficialPageDigest, asset.SHA256) {
			t.Errorf("资产 %s 的实测记录引用了另一份官方 digest: %q", asset.Name, measured.OfficialPageDigest)
		}
		if measured.BinaryVersion != "" && !strings.Contains(measured.BinaryVersion, "v"+lock.Version) {
			t.Errorf("资产 %s 的实测版本输出不含 v%s: %q", asset.Name, lock.Version, measured.BinaryVersion)
		}
	}
	for _, name := range evidence.Lock.AssetNames {
		if _, err := findAsset(lock, name); err != nil {
			t.Errorf("证据里的资产 %s 未出现在锁中: %v", name, err)
		}
	}
	if err := lock.Validate(); err != nil {
		t.Fatalf("正式锁必须完整可校验: %v", err)
	}
}

type officialEvidenceFile struct {
	Version        string            `json:"version"`
	OfficialAssets map[string]string `json:"officialAssets"`
	Lock           struct {
		AssetNames []string `json:"assetNames"`
	} `json:"lock"`
}

func readAndValidateOfficialEvidence(path string, lock Lock) ([]byte, officialEvidenceFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, officialEvidenceFile{}, err
	}
	var evidence officialEvidenceFile
	if err := json.Unmarshal(data, &evidence); err != nil {
		return nil, officialEvidenceFile{}, err
	}
	if _, err := validateOfficialEvidence(data, lock); err != nil {
		return nil, officialEvidenceFile{}, err
	}
	return data, evidence, nil
}

// validateOfficialEvidence is the production-shaped parser used by the gate and
// by its negative tests. It rejects missing/empty version, duplicate locked names,
// missing locked assets, and malformed or mismatched platform digests.
func validateOfficialEvidence(data []byte, lock Lock) (map[string]string, error) {
	var evidence struct {
		Version        string            `json:"version"`
		OfficialAssets map[string]string `json:"officialAssets"`
		Lock           struct {
			AssetNames []string `json:"assetNames"`
		} `json:"lock"`
	}
	if err := json.Unmarshal(data, &evidence); err != nil {
		return nil, fmt.Errorf("解析官方来源证据失败: %w", err)
	}
	if evidence.Version != lock.Version {
		return nil, fmt.Errorf("证据版本 %q 与锁版本 %q 不一致", evidence.Version, lock.Version)
	}
	if len(evidence.OfficialAssets) < len(lock.Assets) {
		return nil, fmt.Errorf("官方资产数 %d 少于锁资产数 %d", len(evidence.OfficialAssets), len(lock.Assets))
	}
	if len(evidence.Lock.AssetNames) != len(lock.Assets) {
		return nil, fmt.Errorf("证据锁资产列表数 %d 与锁资产数 %d 不一致", len(evidence.Lock.AssetNames), len(lock.Assets))
	}
	seen := make(map[string]struct{}, len(evidence.Lock.AssetNames))
	for _, name := range evidence.Lock.AssetNames {
		if _, ok := seen[name]; ok {
			return nil, fmt.Errorf("证据锁资产列表重复: %s", name)
		}
		seen[name] = struct{}{}
		if _, err := findAsset(lock, name); err != nil {
			return nil, err
		}
	}
	for _, asset := range lock.Assets {
		digest, ok := evidence.OfficialAssets[asset.Name]
		if !ok || !validSHA256(digest) || !strings.EqualFold(digest, asset.SHA256) {
			return nil, fmt.Errorf("官方资产 %s 缺失或 digest 无效/不匹配", asset.Name)
		}
	}
	return evidence.OfficialAssets, nil
}

type measuredAsset struct {
	Name               string `json:"name"`
	ArchiveBytes       int64  `json:"archiveBytes"`
	ArchiveSHA256      string `json:"archiveSha256"`
	ProductBytes       int64  `json:"productBytes"`
	ProductSHA256      string `json:"productSha256"`
	OfficialPageDigest string `json:"officialPageDigest"`
	BinaryVersion      string `json:"binaryVersion,omitempty"`
}

// readLockVerificationEvidence 读取真实官方归档的实测记录（按资产名索引）。
func readLockVerificationEvidence(t *testing.T) map[string]measuredAsset {
	t.Helper()
	path := filepath.Join("..", "..", "..", "docs", "evidence", "m2", "mihomo-v1.19.14-lock-verification.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取内核锁实测证据失败（先运行 IPCHECK_MIHOMO_ARCHIVE_DIR=... go test -run TestOfficialKernelAssetsMatchProductionLock）: %v", err)
	}
	var evidence struct {
		Version string          `json:"version"`
		Assets  []measuredAsset `json:"assets"`
	}
	if err := json.Unmarshal(data, &evidence); err != nil {
		t.Fatalf("解析内核锁实测证据失败: %v", err)
	}
	if evidence.Version != Version {
		t.Fatalf("实测证据版本 %q 与锁版本 %q 不一致", evidence.Version, Version)
	}
	if len(evidence.Assets) != len(DefaultLock().Assets) {
		t.Fatalf("实测证据资产数 %d 与锁资产数 %d 不一致", len(evidence.Assets), len(DefaultLock().Assets))
	}
	out := make(map[string]measuredAsset, len(evidence.Assets))
	for _, asset := range evidence.Assets {
		if asset.ArchiveBytes <= 0 || asset.ProductBytes <= 0 {
			t.Errorf("资产 %s 的实测大小必须为正", asset.Name)
		}
		out[asset.Name] = asset
	}
	return out
}

func findAsset(lock Lock, name string) (Asset, error) {
	for _, asset := range lock.Assets {
		if asset.Name == name {
			return asset, nil
		}
	}
	return Asset{}, fmt.Errorf("锁里没有资产 %s", name)
}

// TestOfficialEvidenceFailsClosed 验证证据文件的 fail-closed 行为：
// 缺失字段、空摘要、格式错误、重复名称、错误版本等必须导致测试失败。
func TestOfficialEvidenceFailsClosed(t *testing.T) {
	lock := DefaultLock()
	t.Run("缺失官方证据文件应失败", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "nonexistent.json")
		if _, _, err := readAndValidateOfficialEvidence(path, lock); err == nil {
			t.Fatal("生产证据读取入口必须拒绝缺失文件")
		}
	})

	t.Run("空版本应失败", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "official.json")
		data := []byte(`{"version":"","officialAssets":{},"lock":{"assetNames":[]}}`)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := readAndValidateOfficialEvidence(path, lock); err == nil {
			t.Fatal("空版本必须被生产证据校验拒绝")
		}
	})

	t.Run("版本不匹配应失败", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "official.json")
		data := []byte(`{"version":"1.0.0","officialAssets":{},"lock":{"assetNames":[]}}`)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := readAndValidateOfficialEvidence(path, lock); err == nil {
			t.Fatal("错误版本必须被生产证据校验拒绝")
		}
	})

	t.Run("重复资产名应失败", func(t *testing.T) {
		// 构造四项有效官方资产与完整摘要（来自 mihomo-v1.19.14-official.json）
		officialAssets := map[string]string{
			"mihomo-windows-amd64-v1.19.14.zip": "f90193f8cd47c11ba23c3d4d09f79e287575a8df1c48bf380623c480b1d8c567",
			"mihomo-darwin-arm64-v1.19.14.gz":   "5cfff7d4a41edc9b7eabaf9a5e26976626bafef78e77c76034dbbca6489cfd34",
			"mihomo-darwin-amd64-v1.19.14.gz":   "c92c230c4d7371058dac8fd4e756e9d151ae209bc7d8231e4713b535c9535fce",
			"mihomo-linux-amd64-v1.19.14.gz":    "54219a6f20e9d4e47378be6e33a66ce52cb450f58ee572d02bde7dcfd9679944",
		}
		assetsJSON, _ := json.Marshal(officialAssets)

		// 先验证四个合法名的正例通过
		validNames := []string{
			"mihomo-windows-amd64-v1.19.14.zip",
			"mihomo-darwin-arm64-v1.19.14.gz",
			"mihomo-darwin-amd64-v1.19.14.gz",
			"mihomo-linux-amd64-v1.19.14.gz",
		}
		validNamesJSON, _ := json.Marshal(validNames)
		validPayload := fmt.Sprintf(`{"version":%q,"officialAssets":%s,"lock":{"assetNames":%s}}`,
			Version, string(assetsJSON), string(validNamesJSON))
		validPath := filepath.Join(t.TempDir(), "valid-official.json")
		if err := os.WriteFile(validPath, []byte(validPayload), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := readAndValidateOfficialEvidence(validPath, lock); err != nil {
			t.Fatalf("四项合法名的正例应通过，实际错误: %v", err)
		}

		// 将第四项替换为第一项的重复名，断言能明确区分重复错误
		duplicateNames := []string{
			"mihomo-windows-amd64-v1.19.14.zip",
			"mihomo-darwin-arm64-v1.19.14.gz",
			"mihomo-darwin-amd64-v1.19.14.gz",
			"mihomo-windows-amd64-v1.19.14.zip", // 重复第一项
		}
		duplicateNamesJSON, _ := json.Marshal(duplicateNames)
		duplicatePayload := fmt.Sprintf(`{"version":%q,"officialAssets":%s,"lock":{"assetNames":%s}}`,
			Version, string(assetsJSON), string(duplicateNamesJSON))
		duplicatePath := filepath.Join(t.TempDir(), "duplicate-official.json")
		if err := os.WriteFile(duplicatePath, []byte(duplicatePayload), 0o600); err != nil {
			t.Fatal(err)
		}
		_, _, err := readAndValidateOfficialEvidence(duplicatePath, lock)
		if err == nil {
			t.Fatal("重复资产名必须被生产证据校验拒绝")
		}
		if !strings.Contains(err.Error(), "重复") {
			t.Errorf("错误消息应明确提到重复，实际错误: %v", err)
		}
	})

	t.Run("无效SHA256格式应失败", func(t *testing.T) {
		invalid := []string{
			"",
			"abc",
			"g" + strings.Repeat("0", 63), // 非十六进制
			strings.Repeat("0", 63),       // 长度不足
			strings.Repeat("0", 65),       // 长度过长
		}
		for _, s := range invalid {
			if validSHA256(s) {
				t.Errorf("SHA256 %q 应被视为无效", s)
			}
		}
	})

	t.Run("有效SHA256格式应通过", func(t *testing.T) {
		valid := []string{
			strings.Repeat("0", 64),
			"f90193f8cd47c11ba23c3d4d09f79e287575a8df1c48bf380623c480b1d8c567",
			"F90193F8CD47C11BA23C3D4D09F79E287575A8DF1C48BF380623C480B1D8C567", // 大写也有效
		}
		for _, s := range valid {
			if !validSHA256(s) {
				t.Errorf("SHA256 %q 应被视为有效", s)
			}
		}
	})
}
