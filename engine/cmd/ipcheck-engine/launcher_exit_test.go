//go:build !windows

package main

// 真实 launcher → engine → kernel 链路的父进程退出集成测试（审查 P1）。
//
// 与 internal/check 里的进程级测试不同，这里不用「测试二进制扮演引擎」：
//  1. 用 `go build` 现场构建 cmd/ipcheck-engine 的**真实二进制**并运行它；
//  2. 由独立的 launcher 进程（本测试二进制再入）按桌面端同样的方式拉起引擎
//     （-dev / -data-dir / IPCHECK_TOKEN / IPCHECK_MIHOMO_BINARY），导入订阅、
//     发起检查，等内核真的监听端口后写 ready.json——然后**不做任何清理**；
//  3. 外层测试用 SIGKILL 让 launcher 直接消失（模拟 Electron 崩溃/被强杀）；
//  4. 引擎靠自己生产代码里的 platform.WatchParent 发现父进程变化 → requestShutdown
//     → stopActiveRuns → executor defer 整组回收内核 → 进程退出。
//
// 断言全部是进程级的：内核 PID 在退出前存活、父进程是引擎；launcher 死后引擎在
// 有界时间内消失；内核 PID 随之消失；端口不再监听；握手文件与含凭据的任务目录被删。
//
// 环境缺口（如实记录）：Electron 本体无法在无显示环境里 headless 启动，launcher
// 由测试进程扮演；它复刻的是同一份启动契约（参数、环境变量、退出即不管子进程），
// 引擎与内核两段都是真实二进制/真实进程。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"ipcheck/engine/internal/handshake"
	"ipcheck/engine/internal/kernel"
)

const (
	launcherHelperEnv = "IPCHECK_LAUNCHER_HELPER"
	launcherRootEnv   = "IPCHECK_LAUNCHER_ROOT"
	launcherToken     = "launcher-test-token"
)

// 有界清理的上限：WatchParent 间隔 2s + 关闭协调 8s + HTTP 关闭 5s，留出进程调度余量。
const (
	engineExitBudget = 20 * time.Second
	kernelExitBudget = 8 * time.Second
)

// launcherReady 是 launcher 交给外层测试的事实：谁在跑、内核是谁的孩子、任务是否在跑。
type launcherReady struct {
	EnginePID   int    `json:"enginePid"`
	KernelPID   int    `json:"kernelPid"`
	KernelPPID  int    `json:"kernelPpid"`
	KernelPort  string `json:"kernelPort"`
	JobID       string `json:"jobId"`
	JobStatus   string `json:"jobStatus"`
	KernelChild bool   `json:"kernelChildOfEngine"`
}

// TestMain 让同一个测试二进制在 launcher 模式下扮演「桌面主进程」。
func TestMain(m *testing.M) {
	if os.Getenv(launcherHelperEnv) == "1" {
		os.Exit(runLauncherHelper())
	}
	os.Exit(m.Run())
}

// TestLauncherExitStopsEngineAndKernel 是主体：真实 launcher 退出（被强杀）后，
// 引擎必须靠生产 WatchParent 自行退出，并带走运行中的内核。
func TestLauncherExitStopsEngineAndKernel(t *testing.T) {
	if os.Getenv(launcherHelperEnv) == "1" {
		t.Skip("launcher 助手模式由 TestMain 直接执行")
	}
	if _, err := os.Stat("/usr/bin/env"); err != nil {
		t.Skip("缺少 /usr/bin/env，跳过需要 python3 的内核桩")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("缺少 go 工具链，无法构建真实引擎二进制")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("缺少 python3，无法运行内核桩")
	}

	root := t.TempDir()
	engineBin := filepath.Join(root, "ipcheck-engine")
	buildEngineBinary(t, engineBin)
	writeHangingKernel(t, root)
	if err := os.MkdirAll(filepath.Join(root, "data"), 0o700); err != nil {
		t.Fatalf("创建数据目录失败: %v", err)
	}

	var output strings.Builder
	launcher := exec.Command(os.Args[0], "-test.run=^$")
	launcher.Env = append(os.Environ(),
		launcherHelperEnv+"=1",
		launcherRootEnv+"="+root,
	)
	launcher.Stdout = &output
	launcher.Stderr = &output
	if err := launcher.Start(); err != nil {
		t.Fatalf("启动 launcher 失败: %v", err)
	}
	launcherAlive := true
	t.Cleanup(func() {
		if launcherAlive && launcher.Process != nil {
			_ = launcher.Process.Kill()
			_, _ = launcher.Process.Wait()
		}
	})

	ready := waitReady(t, filepath.Join(root, "ready.json"), &output)
	enginePID, kernelPID := ready.EnginePID, ready.KernelPID

	// 兜底：测试中途失败也不能把引擎/内核留在机器上。
	t.Cleanup(func() {
		if enginePID > 0 && pidAlive(enginePID) {
			_ = syscall.Kill(enginePID, syscall.SIGKILL)
		}
		if kernelPID > 0 && kernelPID != enginePID && pidAlive(kernelPID) {
			_ = syscall.Kill(kernelPID, syscall.SIGKILL)
		}
	})

	// 前置事实：引擎在跑、内核在跑、内核是引擎的直接子进程、任务真的在运行中。
	if !pidAlive(enginePID) {
		t.Fatalf("引擎进程 %d 未存活（launcher 未真正拉起引擎）\n%s", enginePID, output.String())
	}
	if !pidAlive(kernelPID) {
		t.Fatalf("内核进程 %d 未存活\n%s", kernelPID, output.String())
	}
	if ready.KernelPPID != enginePID {
		t.Fatalf("内核的父进程是 %d，不是引擎 %d——链路不是 launcher→engine→kernel\n%s",
			ready.KernelPPID, enginePID, output.String())
	}
	if ready.JobStatus != "running" {
		t.Fatalf("检查任务状态是 %q，期望 running（内核必须处于运行中才能验证回收）\n%s",
			ready.JobStatus, output.String())
	}

	// 真实父进程消失：SIGKILL 不给 launcher 任何清理机会，等价于 Electron 崩溃/被强杀。
	if err := launcher.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatalf("强杀 launcher 失败: %v", err)
	}
	waitCh := make(chan error, 1)
	go func() { waitCh <- launcher.Wait() }()
	select {
	case <-waitCh:
		launcherAlive = false
	case <-time.After(5 * time.Second):
		t.Fatalf("launcher 未在限时内退出\n%s", output.String())
	}
	if pidAlive(launcher.Process.Pid) {
		t.Fatal("launcher 被强杀后仍然存活")
	}

	// 生产 WatchParent 必须在有界时间内发现父进程消失并让引擎退出。
	started := time.Now()
	waitPIDGone(t, enginePID, engineExitBudget)
	engineExit := time.Since(started)

	// 引擎退出即代表关闭协调走完：内核必须已经被整组回收。
	kernelStarted := time.Now()
	waitPIDGone(t, kernelPID, kernelExitBudget)
	kernelExit := time.Since(kernelStarted)

	t.Logf("父进程被强杀后：引擎 %d 在 %s 内退出，内核 %d 在 %s 内被回收", enginePID, engineExit, kernelPID, kernelExit)

	// 引擎日志必须留下生产 WatchParent 的关闭记录：这是"由父进程退出驱动"的直接证据，
	// 而不是被测试额外发了 SIGTERM 或走了 /internal/shutdown。
	logData, err := os.ReadFile(filepath.Join(root, "engine.log"))
	if err != nil {
		t.Fatalf("读取引擎日志失败: %v", err)
	}
	if !strings.Contains(string(logData), "parent process exited") {
		t.Fatalf("引擎日志里没有父进程退出记录，说明退出不是 WatchParent 驱动的:\n%s", string(logData))
	}

	// 不能再监听：端口、握手文件、含凭据的任务目录都必须清理干净。
	if ready.KernelPort != "" {
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", ready.KernelPort), 300*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			t.Fatalf("父进程退出后内核仍在监听 %s（孤儿内核）", ready.KernelPort)
		}
	}
	if _, err := os.Stat(handshake.FilePath(filepath.Join(root, "data"))); !os.IsNotExist(err) {
		t.Fatal("引擎退出后握手文件必须被删除")
	}
	runtimeDir := filepath.Join(root, "data", "runtime")
	entries, err := os.ReadDir(runtimeDir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("读取运行时目录失败: %v", err)
	}
	for _, entry := range entries {
		t.Fatalf("退出后仍残留任务目录 %s（含凭据配置）", entry.Name())
	}
}

// buildEngineBinary 现场构建真实引擎二进制，避免「测试二进制扮演引擎」。
func buildEngineBinary(t *testing.T, out string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "build", "-o", out, ".")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("构建引擎二进制失败: %v\n%s", err, stderr.String())
	}
	if info, err := os.Stat(out); err != nil || info.Size() == 0 {
		t.Fatalf("引擎二进制没有产出: %v", err)
	}
}

// writeHangingKernel 生成「记录自身 PID 与父 PID → exec 挂起模式的假内核」包装脚本。
//
// exec 不换 PID，所以 pid 文件里的 $$ 就是内核进程本身，$PPID 是拉起它的引擎进程；
// 这两个值让测试能按进程树断言，而不是只看配置文件出现。
func writeHangingKernel(t *testing.T, root string) (binaryPath, pidFile string) {
	t.Helper()
	source, err := filepath.Abs(filepath.Join("..", "..", "internal", "kernel", "testdata", "fake-mihomo.py"))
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
	script := "#!/bin/sh\n" +
		"printf '%s %s\\n' $$ $PPID > '" + pidFile + "'\n" +
		"export FAKE_MIHOMO_HANG=1\n" +
		"exec /usr/bin/env python3 '" + fixture + "' \"$@\"\n"
	if err := os.WriteFile(binaryPath, []byte(script), 0o700); err != nil {
		t.Fatalf("写出内核包装脚本失败: %v", err)
	}
	if err := kernel.WriteFixtureManifest(binaryPath, kernel.DefaultLock(), runtime.GOOS, runtime.GOARCH); err != nil {
		t.Fatalf("写夹具清单失败: %v", err)
	}
	return binaryPath, pidFile
}

// waitReady 等 launcher 给出就绪事实；超时把所有输出抛出来便于定位。
func waitReady(t *testing.T, path string, output *strings.Builder) launcherReady {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			var ready launcherReady
			if json.Unmarshal(data, &ready) == nil && ready.KernelPID > 0 {
				return ready
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("launcher 未在限时内就绪\n%s", output.String())
	return launcherReady{}
}

func pidAlive(pid int) bool {
	return syscall.Kill(pid, 0) == nil
}

func waitPIDGone(t *testing.T, pid int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !pidAlive(pid) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("进程 %d 在 %s 内没有退出（有界清理失败）", pid, timeout)
}

// ---- launcher 助手：扮演桌面主进程 ----

// runLauncherHelper 拉起真实引擎、导入订阅、发起检查、等内核就绪，然后阻塞。
// 它**不清理**任何子进程：外层用 SIGKILL 结束它，模拟父进程消失。
func runLauncherHelper() int {
	root := os.Getenv(launcherRootEnv)
	if root == "" {
		fmt.Fprintln(os.Stderr, "launcher: 缺少 IPCHECK_LAUNCHER_ROOT")
		return 2
	}
	dataDir := filepath.Join(root, "data")
	logFile, err := os.OpenFile(filepath.Join(root, "engine.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		fmt.Fprintf(os.Stderr, "launcher: 打开引擎日志失败: %v\n", err)
		return 1
	}
	defer func() { _ = logFile.Close() }()

	engine := exec.Command(filepath.Join(root, "ipcheck-engine"), "-dev", "-port", "0", "-data-dir", dataDir)
	engine.Env = append(os.Environ(),
		"IPCHECK_TOKEN="+launcherToken,
		"IPCHECK_TEST_KERNEL=1",
		"IPCHECK_MIHOMO_BINARY="+filepath.Join(root, "bin", "mihomo"),
		"IPCHECK_LOG_LEVEL=debug",
	)
	engine.Stdout = logFile
	engine.Stderr = logFile
	if err := engine.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "launcher: 启动引擎失败: %v\n", err)
		return 1
	}
	// 故意不 Wait、不 Kill：父进程死得干净利落，才能验证引擎自己的看护逻辑。

	info, err := waitHandshake(dataDir, 30*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "launcher: 等引擎握手失败: %v\n", err)
		return 1
	}
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", info.Port)

	nodeID, err := importSubscription(baseURL)
	if err != nil {
		fmt.Fprintf(os.Stderr, "launcher: 导入订阅失败: %v\n", err)
		return 1
	}
	jobID, err := startRun(baseURL, nodeID)
	if err != nil {
		fmt.Fprintf(os.Stderr, "launcher: 发起检查失败: %v\n", err)
		return 1
	}

	kernelPID, kernelPPID, port, err := waitKernelRunning(filepath.Join(root, "kernel.pid"), dataDir, 30*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "launcher: 等内核就绪失败: %v\n", err)
		return 1
	}

	status, err := waitRunRunning(baseURL, jobID, 10*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "launcher: 检查任务未进入运行中: %v\n", err)
		return 1
	}

	ready := launcherReady{
		EnginePID:   info.PID,
		KernelPID:   kernelPID,
		KernelPPID:  kernelPPID,
		KernelPort:  port,
		JobID:       jobID,
		JobStatus:   status,
		KernelChild: kernelPPID == info.PID,
	}
	payload, err := json.Marshal(ready)
	if err != nil {
		fmt.Fprintf(os.Stderr, "launcher: 序列化 ready 失败: %v\n", err)
		return 1
	}
	if err := os.WriteFile(filepath.Join(root, "ready.json"), payload, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "launcher: 写 ready.json 失败: %v\n", err)
		return 1
	}

	// 阻塞等待被强杀：不注册信号处理，也就不可能替引擎做清理。
	for {
		time.Sleep(time.Hour)
	}
}

func waitHandshake(dataDir string, timeout time.Duration) (handshake.Info, error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if info, err := handshake.Read(dataDir); err == nil && info.PID > 0 && info.Port > 0 {
			return info, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return handshake.Info{}, fmt.Errorf("引擎 %s 内未写出握手文件", timeout)
}

// importSubscription 用真实 HTTP 接口导入一个本机 ss 节点，返回节点 ID。
func importSubscription(baseURL string) (string, error) {
	credential := base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:test-pass"))
	content := "ss://" + credential + "@127.0.0.1:8388#launcher-exit"
	body := map[string]string{"kind": "paste", "content": content, "name": "launcher-exit"}
	if _, err := doJSON(http.MethodPost, baseURL+"/api/v1/subscriptions", body, nil); err != nil {
		return "", err
	}
	var nodes struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if _, err := doJSON(http.MethodGet, baseURL+"/api/v1/nodes", nil, &nodes); err != nil {
		return "", err
	}
	if len(nodes.Items) == 0 {
		return "", fmt.Errorf("导入后没有任何节点")
	}
	return nodes.Items[0].ID, nil
}

func startRun(baseURL, nodeID string) (string, error) {
	var job struct {
		ID string `json:"id"`
	}
	body := map[string]any{"nodeIds": []string{nodeID}, "speedTest": false}
	if _, err := doJSON(http.MethodPost, baseURL+"/api/v1/runs", body, &job); err != nil {
		return "", err
	}
	if job.ID == "" {
		return "", fmt.Errorf("创建检查任务没有返回 id")
	}
	return job.ID, nil
}

// waitRunRunning 用真实接口确认任务确实在运行中（不是靠 launcher 自说自话）。
func waitRunRunning(baseURL, jobID string, timeout time.Duration) (string, error) {
	deadline := time.Now().Add(timeout)
	status := ""
	for time.Now().Before(deadline) {
		var job struct {
			Status string `json:"status"`
		}
		if _, err := doJSON(http.MethodGet, baseURL+"/api/v1/runs/"+jobID, nil, &job); err == nil {
			status = job.Status
			if status == "running" {
				return status, nil
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	return status, fmt.Errorf("任务状态一直是 %q", status)
}

func doJSON(method, url string, payload any, out any) (int, error) {
	var reader io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return 0, err
		}
		reader = strings.NewReader(string(encoded))
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+launcherToken)
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return resp.StatusCode, fmt.Errorf("%s %s → %d: %s", method, url, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return resp.StatusCode, fmt.Errorf("解析响应失败: %w (%s)", err, string(body))
		}
	}
	return resp.StatusCode, nil
}

// waitKernelRunning 等内核进程出现、监听端口，并从 pid 文件读出父子关系。
func waitKernelRunning(pidFile, dataDir string, timeout time.Duration) (kernelPID, kernelPPID int, port string, err error) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if kernelPID == 0 {
			if data, readErr := os.ReadFile(pidFile); readErr == nil {
				fields := strings.Fields(string(data))
				if len(fields) >= 2 {
					pid, errA := strconv.Atoi(fields[0])
					ppid, errB := strconv.Atoi(fields[1])
					if errA == nil && errB == nil && pid > 0 && pidAlive(pid) {
						kernelPID, kernelPPID = pid, ppid
					}
				}
			}
		}
		if kernelPID > 0 && port == "" {
			port = findMixedPort(filepath.Join(dataDir, "runtime"))
			if port != "" && !portDialable(port) {
				port = ""
			}
		}
		if kernelPID > 0 && port != "" {
			return kernelPID, kernelPPID, port, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return 0, 0, "", fmt.Errorf("内核未在 %s 内进入运行中（pid=%d port=%q）", timeout, kernelPID, port)
}

// findMixedPort 从任务配置里读内核实际监听的端口。
func findMixedPort(runtimeDir string) string {
	entries, err := os.ReadDir(runtimeDir)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(runtimeDir, entry.Name(), "config.yaml"))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "mixed-port: ") {
				return strings.TrimSpace(strings.TrimPrefix(line, "mixed-port: "))
			}
		}
	}
	return ""
}

func portDialable(port string) bool {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
