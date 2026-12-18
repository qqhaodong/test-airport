package kernel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Task 161（kernel-first-use-hardening）：首次使用且内核二进制缺失时，
// 并发 EnsureBinary 必须按规范化二进制路径/资产身份串行化安装（singleflight）：
//   - 只发起一次下载/安装，禁止并发写同一个固定 .tmp；
//   - 等待者在安装结束后重新验证，再使用已安装内核；
//   - 失败/取消释放协调状态，允许后续安全重试，不留损坏目标文件。
//
// 全部用本地确定性夹具（AllowTestFixture + Download 注入），不访问外网。

// synthLock 构造覆盖当前平台的合成版本锁：夹具路径只消费资产名/平台记录，
// 信任根是测试模式开关 + 清单自洽（见 integrity.go）。
func synthLock() Lock {
	return Lock{
		Version: "test-161",
		Assets: []Asset{{
			GOOS:   runtime.GOOS,
			GOARCH: runtime.GOARCH,
			Name:   "mihomo-test-vtest-161.gz",
			SHA256: strings.Repeat("a", 64),
			// BinarySHA256 用一个合法的 64 位十六进制占位：夹具校验走
			// test-fixture 分支（清单自洽），不与该值比对。
			BinarySHA256: strings.Repeat("b", 64),
		}},
	}
}

// fixtureInstaller 返回一个确定性 Download 夹具：写入可执行文件 + 夹具清单，
// 记录调用次数，可注入首失败与安装窗口延迟。
func fixtureInstaller(t *testing.T, dest string, lock Lock, calls *atomic.Int64, failFirst int64, installWindow time.Duration) func(context.Context) (string, error) {
	t.Helper()
	return func(context.Context) (string, error) {
		n := calls.Add(1)
		if failFirst > 0 && n <= failFirst {
			return "", errors.New("kernel: 夹具注入的首次安装失败")
		}
		if installWindow > 0 {
			time.Sleep(installWindow)
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(dest, []byte("fixture-kernel-payload"), 0o700); err != nil {
			return "", err
		}
		if err := WriteFixtureManifest(dest, lock, runtime.GOOS, runtime.GOARCH); err != nil {
			return "", err
		}
		return dest, nil
	}
}

// 并发首次安装只发起一次下载/安装：等待者不得并发写同一个 .tmp，
// 也不得重复下载；所有调用者在安装结束后重新验证并拿到同一个可用内核。
func TestEnsureBinaryConcurrentFirstInstallRunsOnce(t *testing.T) {
	var calls atomic.Int64
	binaryPath := filepath.Join(t.TempDir(), "mihomo")
	lock := synthLock()
	manager := &Manager{
		BinaryPath:       binaryPath,
		WorkDir:          t.TempDir(),
		Lock:             lock,
		AllowTestFixture: true,
	}
	manager.Download = fixtureInstaller(t, binaryPath, lock, &calls, 0, 30*time.Millisecond)

	const workers = 16
	var wg sync.WaitGroup
	results := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := manager.EnsureBinary(context.Background())
			results <- err
		}()
	}
	wg.Wait()
	close(results)

	for err := range results {
		if err != nil {
			t.Fatalf("并发 EnsureBinary 不应失败，实际 %v", err)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("首次安装必须只发起一次下载/安装，实际 %d 次", got)
	}
	// 安装产物真实可用：重新走一遍已安装校验（等待者重新验证的同一套逻辑）。
	if err := VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, true); err != nil {
		t.Fatalf("并发安装结束后内核应通过完整性校验: %v", err)
	}
	// 不留临时文件。
	entries, err := os.ReadDir(filepath.Dir(binaryPath))
	if err != nil {
		t.Fatalf("读取安装目录失败: %v", err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".tmp") {
			t.Fatalf("安装完成后不应残留临时文件，实际 %s", entry.Name())
		}
	}
}

// 安装失败时：等待者共享同一个失败结论（不再各自重试下载），
// 协调状态被释放——随后的重试是全新安装，并真实成功。
//
// 编排是确定性的：第一个调用者（安装者）阻塞在 gate 上（已注册协调键），
// 其余 7 个并发调用在 gate 放行前发起——此时它们只能进入等待态；
// 放行后安装者失败，8 个调用全部收到同一个失败结论。
func TestEnsureBinaryConcurrentInstallFailureIsSharedAndRetryable(t *testing.T) {
	var calls atomic.Int64
	binaryPath := filepath.Join(t.TempDir(), "mihomo")
	lock := synthLock()
	manager := &Manager{
		BinaryPath:       binaryPath,
		WorkDir:          t.TempDir(),
		Lock:             lock,
		AllowTestFixture: true,
	}
	gate := make(chan struct{})
	installerEntered := make(chan struct{}, 1)
	manager.Download = func(context.Context) (string, error) {
		if calls.Add(1) == 1 {
			// 安装者：注册协调键后阻塞，等所有等待者就位再失败。
			installerEntered <- struct{}{}
			<-gate
			return "", errors.New("kernel: 夹具注入的首次安装失败")
		}
		if err := os.MkdirAll(filepath.Dir(binaryPath), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(binaryPath, []byte("fixture-kernel-payload"), 0o700); err != nil {
			return "", err
		}
		if err := WriteFixtureManifest(binaryPath, lock, runtime.GOOS, runtime.GOARCH); err != nil {
			return "", err
		}
		return binaryPath, nil
	}

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	run := func() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := manager.EnsureBinary(context.Background())
			errs <- err
		}()
	}
	run()
	<-installerEntered // 安装者已进入 Download：协调键已注册
	for i := 1; i < workers; i++ {
		run()
	}
	// 给等待者留出进入协调的时间（一次 stat + 锁表查询，纯内存操作）。
	time.Sleep(200 * time.Millisecond)
	close(gate)
	wg.Wait()
	close(errs)

	failures := 0
	for err := range errs {
		if err == nil {
			t.Fatal("首次安装失败时并发调用都应收到错误")
		}
		failures++
	}
	if failures != workers {
		t.Fatalf("所有 %d 个调用都应得到失败结论，实际 %d 个", workers, failures)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("失败窗口内只应发起一次安装尝试（等待者共享失败，不各自重试），实际 %d 次", got)
	}
	if _, err := os.Stat(binaryPath); !os.IsNotExist(err) {
		t.Fatalf("失败安装不应留下目标文件，stat 错误 %v", err)
	}

	// 协调状态已释放：下一次调用是安全重试，真实安装成功。
	manager.Download = fixtureInstaller(t, binaryPath, lock, &calls, 0, 0)
	path, err := manager.EnsureBinary(context.Background())
	if err != nil {
		t.Fatalf("失败后的重试应成功: %v", err)
	}
	if path != binaryPath {
		t.Fatalf("重试应返回已安装内核路径 %s，实际 %s", binaryPath, path)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("重试应恰好再发起一次安装，累计实际 %d 次", got)
	}
	if err := VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, true); err != nil {
		t.Fatalf("重试安装的产物应通过完整性校验: %v", err)
	}
}

// 等待者在安装结束后必须重新验证（重新 stat + 完整性校验），而不是直接复用
// 安装者的返回值：安装者返回后文件被换掉时，等待者不得使用未经校验的文件。
// 本测试通过「安装者写完后被替换为损坏文件」验证等待者会重新校验并如实报错。
func TestEnsureBinaryWaiterRevalidatesAfterInstall(t *testing.T) {
	var calls atomic.Int64
	binaryPath := filepath.Join(t.TempDir(), "mihomo")
	lock := synthLock()
	manager := &Manager{
		BinaryPath:       binaryPath,
		WorkDir:          t.TempDir(),
		Lock:             lock,
		AllowTestFixture: true,
	}
	start := make(chan struct{})
	manager.Download = func(ctx context.Context) (string, error) {
		<-start
		if _, err := fixtureInstaller(t, binaryPath, lock, &calls, 0, 0)(ctx); err != nil {
			return "", err
		}
		// 安装完成后、等待者重新验证前，把文件替换成损坏内容。
		if err := os.WriteFile(binaryPath, []byte("corrupted"), 0o700); err != nil {
			return "", err
		}
		return binaryPath, nil
	}

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := manager.EnsureBinary(context.Background())
			errs <- err
		}()
	}
	// 保证两个 goroutine 都已进入安装协调（文件此时必然不存在），
	// 再放行安装者。
	time.Sleep(50 * time.Millisecond)
	close(start)
	wg.Wait()
	close(errs)

	revalidated := 0
	for err := range errs {
		if err != nil && strings.Contains(err.Error(), "完整性") {
			revalidated++
		}
	}
	if revalidated == 0 {
		t.Fatal("安装者返回后文件被损坏：至少等待者应通过重新验证发现并报错，而不是直接使用")
	}
}
