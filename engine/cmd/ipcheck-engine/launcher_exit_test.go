//go:build !windows

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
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
	launcherEngineEnv = "IPCHECK_LAUNCHER_ENGINE"
	launcherPipeEnv   = "IPCHECK_LAUNCHER_TEST_PIPE"
	launcherToken     = "launcher-test-token"
)

// 有界清理的上限：WatchParent 间隔 2s + 关闭协调 8s + HTTP 关闭 5s，留出进程调度余量。
const (
	engineExitBudget = 20 * time.Second
	kernelExitBudget = 8 * time.Second
)

// launcherReady 是 launcher 交给外层测试的事实：谁在跑、内核是谁的孩子、任务是否在跑。
type launcherReady struct {
	EnginePID  int    `json:"enginePid"`
	KernelPID  int    `json:"kernelPid"`
	KernelPPID int    `json:"kernelPpid"`
	KernelPort string `json:"kernelPort"`
	JobStatus  string `json:"jobStatus"`
}

// TestMain 让同一个测试二进制在 launcher 模式下扮演「桌面主进程」。
func TestMain(m *testing.M) {
	if os.Getenv(launcherHelperEnv) == "1" {
		os.Exit(runLauncherHelper())
	}
	os.Exit(m.Run())
}

// The launcher starts the real engine, runs a check with a listening synthetic
// kernel, and leaves cleanup to the production processes after SIGKILL.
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

	engineBin := filepath.Join(t.TempDir(), "ipcheck-engine")
	buildEngineBinary(t, engineBin)
	t.Run("parent_watch", func(t *testing.T) {
		testLauncherCrash(t, engineBin, false, false)
	})
	if runtime.GOOS == "darwin" {
		t.Run("managed_launcher_sigkill", func(t *testing.T) {
			testLauncherCrash(t, engineBin, true, false)
		})
		t.Run("managed_engine_sigkill", func(t *testing.T) {
			testLauncherCrash(t, engineBin, true, true)
		})
		t.Run("launcher_disconnected_before_handshake", func(t *testing.T) {
			testDisconnectedLauncher(t, engineBin)
		})
	}
}

func testLauncherCrash(t *testing.T, engineBin string, withPipe, killEngine bool) {
	t.Helper()
	root := t.TempDir()
	writeHangingKernel(t, root)
	if err := os.MkdirAll(filepath.Join(root, "data"), 0o700); err != nil {
		t.Fatalf("创建数据目录失败: %v", err)
	}

	output, err := os.Create(filepath.Join(root, "launcher.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	launcher := exec.Command(os.Args[0], "-test.run=^$")
	launcher.Env = append(os.Environ(),
		launcherHelperEnv+"=1",
		launcherRootEnv+"="+root,
		launcherEngineEnv+"="+engineBin,
		launcherPipeEnv+"="+strconv.FormatBool(withPipe),
	)
	launcher.Stdout = output
	launcher.Stderr = output
	if err := launcher.Start(); err != nil {
		t.Fatalf("启动 launcher 失败: %v", err)
	}
	launcherDone := make(chan error, 1)
	go func() { launcherDone <- launcher.Wait(); close(launcherDone) }()
	t.Cleanup(func() {
		_ = launcher.Process.Kill()
		<-launcherDone
	})

	ready := waitReady(t, filepath.Join(root, "ready.json"), output.Name())
	enginePID, kernelPID := ready.EnginePID, ready.KernelPID
	guardianPID := 0

	requireProcessRelation(t, enginePID, launcher.Process.Pid, 0)
	requireProcessRelation(t, kernelPID, ready.KernelPPID, kernelPID)
	if runtime.GOOS == "darwin" {
		guardianPID = ready.KernelPPID
		command := requireProcessRelation(t, guardianPID, enginePID, guardianPID)
		if !strings.Contains(command, "/ipcheck-engine --kernel-guardian ") {
			t.Fatalf("内核父进程不是本次启动的守卫")
		}
	} else if ready.KernelPPID != enginePID {
		t.Fatalf("内核的父进程是 %d，期望 %d", ready.KernelPPID, enginePID)
	}
	if ready.JobStatus != "running" {
		t.Fatalf("检查任务状态是 %q，期望 running", ready.JobStatus)
	}

	// Do not use a PID alone for a signal after the observation window.
	identities := make(map[int]string)
	for _, pid := range []int{kernelPID, guardianPID, enginePID} {
		if pid > 0 {
			identity, err := queryTestProcessIdentity(pid)
			if err != nil {
				t.Fatalf("读取测试进程 %d 的身份失败: %v", pid, err)
			}
			identities[pid] = identity
		}
	}
	t.Cleanup(func() {
		if !t.Failed() {
			return
		}
		for pid, identity := range identities {
			if observed, err := queryTestProcessIdentity(pid); err == nil && observed == identity {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})

	started := time.Now()
	if killEngine {
		if observed, err := queryTestProcessIdentity(enginePID); err != nil || observed != identities[enginePID] {
			t.Fatalf("强杀前无法确认本次启动的引擎 %d", enginePID)
		}
		if err := syscall.Kill(enginePID, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := launcher.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-launcherDone:
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
				t.Fatalf("launcher 未因 SIGKILL 退出: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("launcher 未在限时内退出")
		}
	}
	waitPIDGone(t, enginePID, engineExitBudget)
	waitPIDGone(t, kernelPID, kernelExitBudget)
	if guardianPID > 0 {
		waitPIDGone(t, guardianPID, kernelExitBudget)
	}
	t.Logf("SIGKILL 后引擎和内核在 %s 内退出", time.Since(started))

	if portDialable(ready.KernelPort) {
		t.Fatalf("退出后内核仍在监听 %s", ready.KernelPort)
	}
	runtimeDir := filepath.Join(root, "data", "runtime")
	entries, err := os.ReadDir(runtimeDir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("读取运行时目录失败: %v", err)
	}
	if len(entries) > 0 {
		t.Fatalf("退出后仍残留任务目录，共 %d 个", len(entries))
	}
	if killEngine {
		if !pidAlive(launcher.Process.Pid) {
			t.Fatal("只强杀了引擎时，launcher 应继续运行")
		}
		return
	}

	if !withPipe {
		logData, err := os.ReadFile(filepath.Join(root, "engine.log"))
		if err != nil {
			t.Fatalf("读取引擎日志失败: %v", err)
		}
		if !strings.Contains(string(logData), "parent process exited") {
			t.Fatalf("引擎日志缺少 launcher 退出记录:\n%s", string(logData))
		}
	}

	if _, err := os.Stat(handshake.FilePath(filepath.Join(root, "data"))); !os.IsNotExist(err) {
		t.Fatal("引擎退出后握手文件必须被删除")
	}
}

func queryTestProcessIdentity(pid int) (string, error) {
	output, err := exec.Command("ps", "-ww", "-p", strconv.Itoa(pid), "-o", "lstart=,command=").Output()
	return strings.TrimSpace(string(output)), err
}

func requireProcessRelation(t *testing.T, pid, parent, group int) string {
	t.Helper()
	output, err := exec.Command("ps", "-ww", "-p", strconv.Itoa(pid), "-o", "ppid=,pgid=,command=").Output()
	if err != nil {
		t.Fatalf("确认测试进程 %d 归属: %v", pid, err)
	}
	fields := strings.Fields(string(output))
	if len(fields) < 3 || fields[0] != strconv.Itoa(parent) || group > 0 && fields[1] != strconv.Itoa(group) {
		t.Fatalf("PID %d 的父进程或组不匹配: %s", pid, output)
	}
	return strings.Join(fields[2:], " ")
}

func testDisconnectedLauncher(t *testing.T, engineBin string) {
	t.Helper()
	dataDir := filepath.Join(t.TempDir(), "data")
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	engine := exec.CommandContext(ctx, engineBin, "-dev", "-data-dir", dataDir)
	engine.Env = append(os.Environ(), "IPCHECK_LAUNCHER_LIFETIME=1")
	engine.ExtraFiles = []*os.File{nil, nil, reader}
	output, err := engine.CombinedOutput()
	if err == nil || !strings.Contains(string(output), "launcher lifetime channel closed") {
		t.Fatalf("引擎应拒绝已断开的启动通道: %v\n%s", err, output)
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatalf("断开启动通道后引擎仍创建了数据目录: %v", err)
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
// exec 不换 PID，所以 pid 文件里的 $$ 就是内核进程本身，$PPID 是拉起它的进程；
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
func waitReady(t *testing.T, path, logPath string) launcherReady {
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
	output, _ := os.ReadFile(logPath)
	t.Fatalf("launcher 未在限时内就绪\n%s", output)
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

	engine := exec.Command(os.Getenv(launcherEngineEnv), "-dev", "-port", "0", "-data-dir", dataDir)
	engine.Env = append(os.Environ(),
		"IPCHECK_TOKEN="+launcherToken,
		"IPCHECK_TEST_KERNEL=1",
		"IPCHECK_MIHOMO_BINARY="+filepath.Join(root, "bin", "mihomo"),
		"IPCHECK_LOG_LEVEL=debug",
		"IPCHECK_LAUNCHER_LIFETIME=0",
	)
	engine.Stdout = logFile
	engine.Stderr = logFile
	var logWriter *os.File
	if os.Getenv(launcherPipeEnv) == "true" {
		reader, writer, err := os.Pipe()
		if err != nil {
			fmt.Fprintf(os.Stderr, "launcher: 建立生命周期管道失败: %v\n", err)
			return 1
		}
		defer reader.Close()
		defer writer.Close()
		engine.ExtraFiles = []*os.File{nil, nil, reader}
		engine.Env = append(engine.Env, "IPCHECK_LAUNCHER_LIFETIME=1")

		// Electron owns the log reader. It closes along with the lifetime pipe
		// if Electron is killed, before the engine can finish logging its exit.
		var logReader *os.File
		logReader, logWriter, err = os.Pipe()
		if err != nil {
			fmt.Fprintf(os.Stderr, "launcher: 建立日志管道失败: %v\n", err)
			return 1
		}
		defer logReader.Close()
		defer logWriter.Close()
		engine.Stdout = logWriter
		engine.Stderr = logWriter
		go io.Copy(logFile, logReader)
	}
	if err := engine.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "launcher: 启动引擎失败: %v\n", err)
		return 1
	}
	if logWriter != nil {
		_ = logWriter.Close()
	}
	// Reap a dead engine while the launcher is still alive. The launcher never
	// stops the engine or the kernel.
	go engine.Wait()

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
		EnginePID:  info.PID,
		KernelPID:  kernelPID,
		KernelPPID: kernelPPID,
		KernelPort: port,
		JobStatus:  status,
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
