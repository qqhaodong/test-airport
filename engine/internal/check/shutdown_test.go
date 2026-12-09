//go:build !windows

package check

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"ipcheck/engine/internal/kernel"
)

// 运行中的任务还没有任何结果，SSE/GET 里的 results 必须序列化成 []，不能是 null。
func TestRunningJobResultsAlwaysJSONArray(t *testing.T) {
	executor := &blockingExecutor{started: make(chan struct{}), release: make(chan struct{})}
	// 延迟放行，保证断言发生在 running 阶段
	runner := NewRunner(executor)
	job, err := runner.Start(nodes(2), Options{})
	if err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}
	defer func() {
		_ = runner.Shutdown(context.Background())
	}()
	<-executor.started

	if job.Results == nil {
		t.Fatal("Start 返回的快照 results 不能是 nil")
	}
	payload, err := json.Marshal(job)
	if err != nil {
		t.Fatalf("序列化任务失败: %v", err)
	}
	if strings.Contains(string(payload), `"results":null`) {
		t.Fatalf("运行中任务把 results 序列化成 null: %s", payload)
	}
	if !strings.Contains(string(payload), `"results":[]`) {
		t.Fatalf("运行中任务的 results 应是空数组: %s", payload)
	}

	// SSE 的 started 帧与 GET 快照也必须一致：这是页面直接读 job.results.length 的来源。
	events, cancel, err := runner.Subscribe(job.ID, 0)
	if err != nil {
		t.Fatalf("订阅失败: %v", err)
	}
	defer cancel()
	select {
	case event := <-events:
		encoded, err := json.Marshal(event.Job)
		if err != nil {
			t.Fatalf("序列化事件失败: %v", err)
		}
		if strings.Contains(string(encoded), `"results":null`) {
			t.Fatalf("SSE 事件里 results 变成 null: %s", encoded)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("没收到 started 事件")
	}
	current, err := runner.Get(job.ID)
	if err != nil {
		t.Fatalf("读取运行中任务失败: %v", err)
	}
	if current.Results == nil {
		t.Fatal("GET 快照 results 不能是 nil")
	}
}

// 关闭协调：取消活动任务 → 等它真正退出 → 之后不再接受新任务。
func TestShutdownCancelsAndWaitsActiveTask(t *testing.T) {
	executor := &blockingExecutor{started: make(chan struct{}), release: make(chan struct{})}
	runner := NewRunner(executor)
	job, err := runner.Start(nodes(2), Options{})
	if err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}
	<-executor.started

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := runner.Shutdown(ctx); err != nil {
		t.Fatalf("关闭协调应等到活动任务退出: %v", err)
	}
	finished, err := runner.Get(job.ID)
	if err != nil {
		t.Fatalf("读取终态失败: %v", err)
	}
	if finished.Status != StatusCanceled {
		t.Fatalf("关闭时活动任务应记为 canceled，实际 %s", finished.Status)
	}
	executor.mu.Lock()
	calls := executor.calls
	executor.mu.Unlock()
	if calls != 1 {
		t.Fatalf("取消后不应继续跑后续节点，实际调用 %d 次", calls)
	}
	if _, err := runner.Start(nodes(1), Options{}); !errors.Is(err, ErrRunnerClosed) {
		t.Fatalf("关闭后必须拒绝新任务，实际 %v", err)
	}
}

// 父进程退出/引擎信号取消父上下文时，活动任务同样必须停下。
func TestParentContextCancellationStopsTask(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	executor := &blockingExecutor{started: make(chan struct{}), release: make(chan struct{})}
	runner := NewRunnerWithContext(parent, executor)
	job, err := runner.Start(nodes(2), Options{})
	if err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}
	<-executor.started
	cancelParent()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := runner.Shutdown(ctx); err != nil {
		t.Fatalf("父上下文取消后关闭协调失败: %v", err)
	}
	finished, err := runner.Get(job.ID)
	if err != nil {
		t.Fatalf("读取终态失败: %v", err)
	}
	if finished.Status != StatusCanceled {
		t.Fatalf("父上下文取消应让任务终态为 canceled，实际 %s", finished.Status)
	}
}

// 不响应 ctx 的 executor 会让等待超时；这时必须如实报错，不能声称清理完成。
type stubbornExecutor struct {
	started chan struct{}
	release chan struct{}
}

func (e *stubbornExecutor) Run(_ context.Context, node NodeRef, _ Options) NodeResult {
	close(e.started)
	<-e.release
	return NodeResult{NodeID: node.ID, Status: "ok"}
}

func TestShutdownTimeoutIsReportedHonestly(t *testing.T) {
	executor := &stubbornExecutor{started: make(chan struct{}), release: make(chan struct{})}
	runner := NewRunner(executor)
	if _, err := runner.Start(nodes(1), Options{}); err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}
	<-executor.started
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if err := runner.Shutdown(ctx); err == nil {
		t.Fatal("活动任务没有退出时必须报告超时，不能假装清理完成")
	}
	close(executor.release)
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer waitCancel()
	if err := runner.Shutdown(waitCtx); err != nil {
		t.Fatalf("任务结束后再次关闭应成功: %v", err)
	}
}

// 进程级集成：真实 fake 内核（Setpgid 独立进程组）在「运行中 shutdown」后
// 不能留下监听端口、含凭据配置或未归还的端口。
//
// 链路是产品自己的：Runner → ListenerExecutor → KernelListener → Manager.OpenNode
// → 独立进程组。Shutdown 取消任务 ctx → HTTP 探测被打断 → Run 的 defer cleanup
// → 整组 SIGTERM/SIGKILL + 删 config.yaml + 还端口。
type staticSecrets struct{ value string }

func (s staticSecrets) NodeSecret(context.Context, string) (string, error) { return s.value, nil }

// writeRecordingKernel 生成一个「记录自身 PID 后 exec 真夹具」的内核包装脚本。
// exec 不换 PID：文件里记下的 $$ 就是内核进程本身，供测试做 PID 级存活/回收检查
// （审查点：不能只等配置文件出现就认为内核已启动）。
func writeRecordingKernel(t *testing.T, root string) (binaryPath, pidFile string) {
	t.Helper()
	source, err := filepath.Abs(filepath.Join("..", "kernel", "testdata", "fake-mihomo.py"))
	if err != nil {
		t.Fatalf("解析夹具路径失败: %v", err)
	}
	payload, err := os.ReadFile(source)
	if err != nil {
		t.Fatalf("读取夹具失败: %v", err)
	}
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatalf("创建夹具目录失败: %v", err)
	}
	fixture := filepath.Join(binDir, "fake-mihomo.py")
	if err := os.WriteFile(fixture, payload, 0o700); err != nil {
		t.Fatalf("写出夹具失败: %v", err)
	}
	pidFile = filepath.Join(root, "kernel.pid")
	binaryPath = filepath.Join(binDir, "mihomo")
	script := "#!/bin/sh\nprintf '%s\\n' $$ > '" + pidFile + "'\nexec /usr/bin/env python3 '" + fixture + "' \"$@\"\n"
	if err := os.WriteFile(binaryPath, []byte(script), 0o700); err != nil {
		t.Fatalf("写出内核包装脚本失败: %v", err)
	}
	if err := kernel.WriteFixtureManifest(binaryPath, kernel.DefaultLock(), runtime.GOOS, runtime.GOARCH); err != nil {
		t.Fatalf("写夹具清单失败: %v", err)
	}
	return binaryPath, pidFile
}

// waitKernelPID 等内核真的启动（PID 文件出现且进程存活），返回内核 PID。
func waitKernelPID(t *testing.T, pidFile string) int {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(pidFile)
		if err == nil {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
			if parseErr == nil && pid > 0 && pidAlive(pid) {
				return pid
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("内核进程没有在限时内启动（PID 文件缺失或进程未存活）")
	return 0
}

func findKernelConfigPath(t *testing.T, workDir, nodeID string) string {
	t.Helper()
	entries, err := os.ReadDir(workDir)
	if err != nil {
		t.Fatalf("读取内核任务目录失败: %v", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		configPath := filepath.Join(workDir, entry.Name(), "config.yaml")
		if _, err := os.Stat(configPath); err == nil {
			return configPath
		}
	}
	t.Fatalf("未找到节点 %s 的内核配置", nodeID)
	return ""
}

// pidAlive 用 kill(pid, 0) 做 PID 级存活检查。
func pidAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

// waitPIDGone 轮询等待进程消失；用于断言"没有孤儿内核"。
func waitPIDGone(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !pidAlive(pid) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("内核进程 %d 仍然存活（孤儿内核）", pid)
}

// newHangingTarget 建一个只接受连接、永远不回响应头的本地目标：让探测真实卡在运行中。
func newHangingTarget(t *testing.T) (addr string) {
	t.Helper()
	hanging, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("建立挂起目标失败: %v", err)
	}
	t.Cleanup(func() { _ = hanging.Close() })
	go func() {
		for {
			conn, err := hanging.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				buffer := make([]byte, 1024)
				_, _ = c.Read(buffer) // 收到请求后什么都不回
				<-time.After(2 * time.Second)
			}(conn)
		}
	}()
	return hanging.Addr().String()
}

func TestShutdownLeavesNoOrphanKernel(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("进程组回收测试仅在本项目支持的 unix 平台执行")
	}
	if _, err := os.Stat("/usr/bin/env"); err != nil {
		t.Skip("缺少 /usr/bin/env，跳过需要 python3 的内核桩")
	}

	hangingAddr := newHangingTarget(t)

	root := t.TempDir()
	binary, pidFile := writeRecordingKernel(t, root)

	workDir := filepath.Join(root, "runtime")
	manager := &kernel.Manager{
		BinaryPath:       binary,
		WorkDir:          workDir,
		Lock:             kernel.DefaultLock(),
		AllowTestFixture: true,
		ReadyTimeout:     8 * time.Second,
		StopGrace:        time.Second,
		LogPath:          filepath.Join(root, "logs", "kernel.log"),
	}
	targets := Targets{
		ExitIP:  fmt.Sprintf("http://%s/ip", hangingAddr),
		Timeout: 30 * time.Second, // 不靠超时结束，必须由 shutdown 取消
	}
	listener := KernelListener{Manager: manager, Secrets: staticSecrets{value: "aes-256-gcm:test-pass"}}
	runner := NewRunnerWithContext(context.Background(), NewExecutor(listener, targets))
	node := NodeRef{ID: "node-shutdown-1", Name: "关闭协调-01", Protocol: "ss", Host: "127.0.0.1", Port: 8388}
	if _, err := runner.Start([]NodeRef{node}, Options{}); err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}

	// 等内核**进程**真的起来（PID 存活检查，不只是配置文件出现），
	// 再触发关闭，确保测试覆盖「运行中」（审查点）。
	kernelPid := waitKernelPID(t, pidFile)
	configPath := findKernelConfigPath(t, workDir, node.ID)
	var port string
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		data, readErr := os.ReadFile(configPath)
		if readErr == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(line, "mixed-port: ") {
					port = strings.TrimSpace(strings.TrimPrefix(line, "mixed-port: "))
				}
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if port == "" {
		_ = runner.Shutdown(context.Background())
		t.Fatal("内核没有写出含 mixed-port 的配置，未能进入运行中状态")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := runner.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("运行中 shutdown 必须等到任务退出: %v", err)
	}

	// PID 级回收检查：关闭协调后内核进程必须消失。
	waitPIDGone(t, kernelPid, 3*time.Second)
	if manager.PortPool().InUse() != 0 {
		t.Fatalf("关闭后端口未归还: %d", manager.PortPool().InUse())
	}
	if _, err := os.Stat(filepath.Join(workDir, "node-shutdown-1")); !os.IsNotExist(err) {
		t.Fatal("关闭后含凭据的任务目录必须被删除")
	}
	conn, dialErr := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), 300*time.Millisecond)
	if dialErr == nil {
		_ = conn.Close()
		t.Fatalf("关闭后内核仍在监听 %s（孤儿内核）", port)
	}
	if _, err := os.ReadFile(configPath); !os.IsNotExist(err) {
		t.Fatal("关闭后不应残留 config.yaml")
	}
}

// 反例：旧的 clone() 在空结果时返回 nil，序列化成 results:null。
// 这条断言直接钉住 P1-1 的红→绿，避免以后又用 append(nil, empty...) 退化回去。
func TestCloneNeverReturnsNilResults(t *testing.T) {
	for _, source := range [][]NodeResult{nil, {}, {{NodeID: "n1", Status: "ok"}}} {
		encoded, err := json.Marshal(Job{ID: "run", Results: source}.clone())
		if err != nil {
			t.Fatalf("序列化失败: %v", err)
		}
		if strings.Contains(string(encoded), `"results":null`) {
			t.Fatalf("clone() 又返回了 nil results: %s", encoded)
		}
	}
}

// ---- 父进程退出时内核回收（runner 层，非生产入口）----
//
// 说明范围：本测试把测试二进制再入一次扮演"引擎"，自己处理 SIGTERM 后调用
// Runner.Shutdown。它证明的是 **Runner/executor 层的清理能力**，不覆盖生产
// main.go 的 platform.WatchParent。真正的 launcher→engine→kernel 生产链路
// （构建真实引擎二进制、父进程被强杀、由 WatchParent 驱动退出）见
// cmd/ipcheck-engine/launcher_exit_test.go 的 TestLauncherExitStopsEngineAndKernel。

const (
	parentHelperEnv    = "IPCHECK_PARENT_HELPER"
	parentHelperDirEnv = "IPCHECK_PARENT_HELPER_DIR"
)

type parentReady struct {
	ParentPID int    `json:"parentPid"`
	KernelPID int    `json:"kernelPid"`
	Port      string `json:"port"`
}

// TestParentProcessExitLeavesNoOrphanKernel 是父进程实际退出的集成测试主体。
// 无 IPCHECK_PARENT_HELPER 时是外层测试：拉起助手进程、发 SIGTERM、查 PID。
func TestParentProcessExitLeavesNoOrphanKernel(t *testing.T) {
	if os.Getenv(parentHelperEnv) == "1" {
		runParentHelper(t)
		return
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("进程组回收测试仅在本项目支持的 unix 平台执行")
	}
	if _, err := os.Stat("/usr/bin/env"); err != nil {
		t.Skip("缺少 /usr/bin/env，跳过需要 python3 的内核桩")
	}

	root := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestParentProcessExitLeavesNoOrphanKernel$", "-test.timeout=90s")
	cmd.Env = append(os.Environ(),
		parentHelperEnv+"=1",
		parentHelperDirEnv+"="+root,
	)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动父进程助手失败: %v", err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
		}
	})

	// 等助手就绪：ready.json 里带父进程 PID、内核 PID 与监听端口。
	readyPath := filepath.Join(root, "ready.json")
	var ready parentReady
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(readyPath)
		if err == nil {
			if json.Unmarshal(data, &ready) == nil && ready.KernelPID > 0 {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if ready.KernelPID <= 0 {
		_ = cmd.Process.Kill()
		t.Fatalf("助手未在限时内就绪\n%s", output.String())
	}
	if ready.ParentPID != cmd.Process.Pid {
		_ = cmd.Process.Kill()
		t.Fatalf("ready.json 的父进程 PID %d 与实际 %d 不一致", ready.ParentPID, cmd.Process.Pid)
	}
	// 内核必须处于运行中（PID 级确认，不是只看配置文件）。
	if !pidAlive(ready.KernelPID) {
		t.Fatalf("内核进程 %d 在触发父进程退出前未存活", ready.KernelPID)
	}

	// 真实父进程退出：SIGTERM 是生产入口（main.go）处理的信号，
	// 助手按同款路径优雅关闭后退出——这是"父进程实际退出"，不是内存 ctx 取消。
	if err := syscall.Kill(ready.ParentPID, syscall.SIGTERM); err != nil {
		t.Fatalf("向父进程发 SIGTERM 失败: %v", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()
	select {
	case err := <-waitCh:
		if err != nil {
			t.Fatalf("父进程助手退出异常: %v\n%s", err, output.String())
		}
	case <-time.After(20 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("父进程没有在 SIGTERM 后退出\n%s", output.String())
	}

	// 父进程已退出：内核 PID 必须消失，不能留下孤儿。
	waitPIDGone(t, ready.KernelPID, 5*time.Second)
	if ready.Port != "" {
		conn, dialErr := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", ready.Port), 300*time.Millisecond)
		if dialErr == nil {
			_ = conn.Close()
			t.Fatalf("父进程退出后内核仍在监听 %s（孤儿内核）", ready.Port)
		}
	}
}

// runParentHelper 在助手进程里扮演「运行中的引擎」：拉起内核 → 卡住探测 →
// 阻塞等 SIGTERM → 按生产同款顺序关闭（cancel 父 ctx + Runner.Shutdown）→ 退出。
func runParentHelper(t *testing.T) {
	root := os.Getenv(parentHelperDirEnv)
	if root == "" {
		t.Fatal("助手模式缺少 IPCHECK_PARENT_HELPER_DIR")
	}
	hangingAddr := newHangingTarget(t)
	binary, pidFile := writeRecordingKernel(t, root)

	workDir := filepath.Join(root, "runtime")
	manager := &kernel.Manager{
		BinaryPath:       binary,
		WorkDir:          workDir,
		Lock:             kernel.DefaultLock(),
		AllowTestFixture: true,
		ReadyTimeout:     8 * time.Second,
		StopGrace:        time.Second,
		LogPath:          filepath.Join(root, "logs", "kernel.log"),
	}
	targets := Targets{
		ExitIP:  fmt.Sprintf("http://%s/ip", hangingAddr),
		Timeout: 60 * time.Second, // 不靠超时结束，必须由父进程退出时的关闭协调取消
	}
	listener := KernelListener{Manager: manager, Secrets: staticSecrets{value: "aes-256-gcm:test-pass"}}
	parentCtx, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	runner := NewRunnerWithContext(parentCtx, NewExecutor(listener, targets))
	node := NodeRef{ID: "node-parent-exit-1", Name: "父进程退出-01", Protocol: "ss", Host: "127.0.0.1", Port: 8388}
	if _, err := runner.Start([]NodeRef{node}, Options{}); err != nil {
		t.Fatalf("启动任务失败: %v", err)
	}

	kernelPid := waitKernelPID(t, pidFile)
	configPath := findKernelConfigPath(t, workDir, node.ID)
	var port string
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		data, readErr := os.ReadFile(configPath)
		if readErr == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(line, "mixed-port: ") {
					port = strings.TrimSpace(strings.TrimPrefix(line, "mixed-port: "))
				}
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if port == "" {
		t.Fatal("内核没有写出含 mixed-port 的配置，未能进入运行中状态")
	}

	ready := parentReady{ParentPID: os.Getpid(), KernelPID: kernelPid, Port: port}
	payload, err := json.Marshal(ready)
	if err != nil {
		t.Fatalf("序列化 ready 失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "ready.json"), payload, 0o600); err != nil {
		t.Fatalf("写 ready.json 失败: %v", err)
	}

	// 阻塞等待真实信号：收到 SIGTERM 才走生产同款关闭路径。
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, os.Interrupt)
	defer signal.Stop(sigs)
	<-sigs

	// 与 main.go 的 requestShutdown → stopActiveRuns 同序：先取消父 ctx，再等清理。
	cancelParent()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if err := runner.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("父进程退出前的关闭协调失败: %v", err)
	}
	waitPIDGone(t, kernelPid, 3*time.Second)
}
