//go:build !windows

package check

// 规范运行配置注入 KernelListener 的行为测试：canonical 节点走统一生成器
// （配置文件保留全部执行参数、不再取摘要凭据），其余状态回退旧路径，
// 读取失败如实报错。全部使用合成值与 fake 内核夹具，不触网。

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/kernel"
	"ipcheck/engine/internal/nodeconfig"
)

// recordingSecrets 记录被查询过的节点 ID，用于断言「canonical 时不取摘要凭据」。
type recordingSecrets struct {
	value string
	gotID string
}

func (s *recordingSecrets) NodeSecret(_ context.Context, id string) (string, error) {
	s.gotID = id
	return s.value, nil
}

// stubRuntimes 是 RuntimeProvider 的测试桩。
type stubRuntimes struct {
	runtime NodeRuntime
	found   bool
	err     error
	gotID   string
}

func (s *stubRuntimes) NodeRuntime(_ context.Context, id string) (NodeRuntime, bool, error) {
	s.gotID = id
	return s.runtime, s.found, s.err
}

func canonicalVmessWS() *nodeconfig.RuntimeConfig {
	return &nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolVMess,
		Server:   nodeconfig.Endpoint{Host: "check.example.invalid", Port: 443},
		TLS:      nodeconfig.TLSOptions{Enabled: true, ServerName: "check-sni.example.invalid"},
		Transport: nodeconfig.TransportOptions{
			Type:      nodeconfig.TransportWebSocket,
			WebSocket: &nodeconfig.WebSocketOptions{Path: "/check-ws"},
		},
		VMess: &nodeconfig.VMessOptions{UUID: "synthetic-check-uuid"},
	}
}

// fakeKernelFixture 复制 fake 内核夹具并写显式测试清单，与既有装配测试同源。
func fakeKernelFixture(t *testing.T) (binary, workDir string) {
	t.Helper()
	if _, err := os.Stat("/usr/bin/env"); err != nil {
		t.Skip("缺少 /usr/bin/env，跳过需要 python3 的内核桩")
	}
	source, err := filepath.Abs(filepath.Join("..", "kernel", "testdata", "fake-mihomo.py"))
	if err != nil {
		t.Fatalf("解析路径失败: %v", err)
	}
	payload, err := os.ReadFile(source)
	if err != nil {
		t.Fatalf("读取夹具失败: %v", err)
	}
	base := t.TempDir()
	binary = filepath.Join(base, "bin", "fake-mihomo.py")
	if err := os.MkdirAll(filepath.Dir(binary), 0o700); err != nil {
		t.Fatalf("创建夹具目录失败: %v", err)
	}
	if err := os.WriteFile(binary, payload, 0o700); err != nil {
		t.Fatalf("写出夹具失败: %v", err)
	}
	if err := kernel.WriteFixtureManifest(binary, kernel.DefaultLock(), runtime.GOOS, runtime.GOARCH); err != nil {
		t.Fatalf("写夹具清单失败: %v", err)
	}
	return binary, filepath.Join(base, "runtime")
}

// readNodeConfig 在 cleanup 前读出内核配置文件内容（cleanup 会删除它）。
func readNodeConfig(t *testing.T, workDir, nodeID string) string {
	t.Helper()
	entries, err := os.ReadDir(workDir)
	if err != nil {
		t.Fatalf("读取内核任务目录失败: %v", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		payload, readErr := os.ReadFile(filepath.Join(workDir, entry.Name(), "config.yaml"))
		if readErr == nil {
			return string(payload)
		}
	}
	t.Fatalf("未找到节点 %s 的内核配置", nodeID)
	return ""
}

// TestKernelListenerCanonicalConfigReachesKernel：canonical 节点的规范配置
// 经统一生成器写进内核配置（WS 参数齐全），且不再走摘要凭据路径。
func TestKernelListenerCanonicalConfigReachesKernel(t *testing.T) {
	binary, workDir := fakeKernelFixture(t)
	manager := &kernel.Manager{
		BinaryPath:       binary,
		WorkDir:          workDir,
		Lock:             kernel.DefaultLock(),
		AllowTestFixture: true,
		ReadyTimeout:     8 * time.Second,
		StopGrace:        time.Second,
	}
	secrets := &recordingSecrets{value: "aes-256-gcm:should-not-be-used"}
	runtimes := &stubRuntimes{
		found:   true,
		runtime: NodeRuntime{Config: canonicalVmessWS(), State: RuntimeStateCanonical},
	}
	listener := KernelListener{Manager: manager, Secrets: secrets, Runtimes: runtimes}

	const nodeID = "node-vmess-9"
	node := NodeRef{ID: nodeID, Name: "香港-09", Protocol: "vmess", Host: "check.example.invalid", Port: 443}
	endpoint, cleanup, err := listener.Open(context.Background(), node)
	if err != nil {
		t.Fatalf("canonical 节点拉起内核失败: %v", err)
	}
	defer func() {
		if err := cleanup(); err != nil {
			t.Errorf("cleanup 失败: %v", err)
		}
	}()

	if secrets.gotID != "" {
		t.Fatalf("canonical 节点不应读取摘要凭据，实际查询了 %q", secrets.gotID)
	}
	config := readNodeConfig(t, workDir, nodeID)
	for _, want := range []string{"network: ws", "path: /check-ws", "servername: check-sni.example.invalid", "uuid: synthetic-check-uuid"} {
		if !strings.Contains(config, want) {
			t.Fatalf("内核配置缺少 %q:\n%s", want, config)
		}
	}
	if strings.Contains(config, "should-not-be-used") {
		t.Fatalf("摘要凭据不应出现在 canonical 配置里:\n%s", config)
	}
	if endpoint.Kind != "http" {
		t.Fatalf("端点形态不对: %+v", endpoint)
	}
}

// TestKernelListenerLegacyNodeFallsBackToSecrets：没有规范配置的节点回退旧
// 摘要路径，输出与旧实现一致，不伪造执行参数。
func TestKernelListenerLegacyNodeFallsBackToSecrets(t *testing.T) {
	binary, workDir := fakeKernelFixture(t)
	manager := &kernel.Manager{
		BinaryPath:       binary,
		WorkDir:          workDir,
		Lock:             kernel.DefaultLock(),
		AllowTestFixture: true,
		ReadyTimeout:     8 * time.Second,
		StopGrace:        time.Second,
	}
	secrets := &recordingSecrets{value: "aes-256-gcm:synthetic-legacy-pass"}
	runtimes := &stubRuntimes{found: false}
	listener := KernelListener{Manager: manager, Secrets: secrets, Runtimes: runtimes}

	const nodeID = "node-ss-3"
	node := NodeRef{ID: nodeID, Name: "香港-03", Protocol: "ss", Host: "hk.example.com", Port: 8388}
	_, cleanup, err := listener.Open(context.Background(), node)
	if err != nil {
		t.Fatalf("旧数据节点拉起内核失败: %v", err)
	}
	defer func() {
		if err := cleanup(); err != nil {
			t.Errorf("cleanup 失败: %v", err)
		}
	}()

	if secrets.gotID != nodeID {
		t.Fatalf("旧数据节点应按 ID 读取摘要凭据，实际 %q", secrets.gotID)
	}
	config := readNodeConfig(t, workDir, nodeID)
	if !strings.Contains(config, "cipher: aes-256-gcm") || !strings.Contains(config, `"synthetic-legacy-pass"`) {
		t.Fatalf("旧路径输出应保持原样:\n%s", config)
	}
	if strings.Contains(config, "ws-opts") {
		t.Fatalf("旧路径不应伪造 WS 参数:\n%s", config)
	}
}

// TestKernelListenerNonCanonicalStateNeverInjected：非 canonical 状态即使带
// 配置也不注入——半截/不完整数据宁可走旧路径，不伪造执行参数。
func TestKernelListenerNonCanonicalStateNeverInjected(t *testing.T) {
	binary, workDir := fakeKernelFixture(t)
	manager := &kernel.Manager{
		BinaryPath:       binary,
		WorkDir:          workDir,
		Lock:             kernel.DefaultLock(),
		AllowTestFixture: true,
		ReadyTimeout:     8 * time.Second,
		StopGrace:        time.Second,
	}
	secrets := &recordingSecrets{value: "aes-256-gcm:synthetic-incomplete-pass"}
	runtimes := &stubRuntimes{
		found:   true,
		runtime: NodeRuntime{Config: canonicalVmessWS(), State: "incomplete"},
	}
	listener := KernelListener{Manager: manager, Secrets: secrets, Runtimes: runtimes}

	const nodeID = "node-ss-4"
	node := NodeRef{ID: nodeID, Name: "香港-04", Protocol: "ss", Host: "hk.example.com", Port: 8388}
	_, cleanup, err := listener.Open(context.Background(), node)
	if err != nil {
		t.Fatalf("非 canonical 节点应能走旧路径: %v", err)
	}
	defer func() {
		if err := cleanup(); err != nil {
			t.Errorf("cleanup 失败: %v", err)
		}
	}()

	config := readNodeConfig(t, workDir, nodeID)
	if strings.Contains(config, "ws-opts") || strings.Contains(config, "check.example.invalid") {
		t.Fatalf("非 canonical 配置不应注入内核:\n%s", config)
	}
	if !strings.Contains(config, `"synthetic-incomplete-pass"`) {
		t.Fatalf("应使用摘要凭据路径:\n%s", config)
	}
}

// TestKernelListenerRuntimeReadErrorSurfaces：运行配置读取失败如实报错，
// 不静默降级、不启动内核。
func TestKernelListenerRuntimeReadErrorSurfaces(t *testing.T) {
	manager := &kernel.Manager{
		BinaryPath: filepath.Join(t.TempDir(), "mihomo"),
		WorkDir:    t.TempDir(),
		Lock:       kernel.DefaultLock(),
		Download: func(context.Context) (string, error) {
			t.Fatal("运行配置读不到，不该尝试下载/启动内核")
			return "", nil
		},
	}
	runtimes := &stubRuntimes{err: errors.New("store: 数据库被锁")}
	listener := KernelListener{Manager: manager, Secrets: &recordingSecrets{}, Runtimes: runtimes}
	_, cleanup, err := listener.Open(context.Background(), NodeRef{ID: "n1", Protocol: "ss", Host: "h", Port: 1})
	if err == nil {
		t.Fatal("运行配置读取失败必须报错")
	}
	if !errors.Is(err, ErrKernelUnavailable) || !strings.Contains(err.Error(), "读取节点运行配置失败") {
		t.Fatalf("错误应说明读取运行配置失败，实际 %v", err)
	}
	if err := cleanup(); err != nil {
		t.Errorf("cleanup 失败: %v", err)
	}
}
