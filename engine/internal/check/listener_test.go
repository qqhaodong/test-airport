//go:build !windows

package check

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

	"ipcheck/engine/internal/kernel"
)

type stubSecrets struct {
	value string
	err   error
	gotID string
}

func (s *stubSecrets) NodeSecret(_ context.Context, id string) (string, error) {
	s.gotID = id
	return s.value, s.err
}

// 没有内核时必须是"明确的内核不可用"，而不是一个看着像结果的空端点。
func TestKernelListenerWithoutManagerReportsUnavailable(t *testing.T) {
	listener := KernelListener{}
	endpoint, cleanup, err := listener.Open(context.Background(), NodeRef{ID: "n1"})
	if err == nil {
		t.Fatal("缺内核时必须报错")
	}
	if !errors.Is(err, ErrKernelUnavailable) {
		t.Fatalf("错误应可识别为内核不可用，实际 %v", err)
	}
	if cleanup == nil {
		t.Fatal("即使失败也必须给出可调用的 cleanup")
	}
	if err := cleanup(); err != nil {
		t.Errorf("cleanup 失败: %v", err)
	}
	if endpoint.Addr != "" || endpoint.Kind != "" {
		t.Fatalf("失败时不应返回端点，实际 %+v", endpoint)
	}
}

// 凭据读取失败必须原样上报，且不回显凭据、不启动内核。
func TestKernelListenerSecretFailureDoesNotStartKernel(t *testing.T) {
	secrets := &stubSecrets{err: errors.New("store: 数据库被锁")}
	manager := &kernel.Manager{
		BinaryPath: filepath.Join(t.TempDir(), "mihomo"),
		WorkDir:    t.TempDir(),
		Lock:       kernel.DefaultLock(),
		Download: func(context.Context) (string, error) {
			t.Fatal("凭据都读不到，不该尝试下载/启动内核")
			return "", nil
		},
	}
	listener := KernelListener{Manager: manager, Secrets: secrets}
	_, cleanup, err := listener.Open(context.Background(), NodeRef{ID: "node-ss-7"})
	if err == nil {
		t.Fatal("凭据读取失败时必须报错")
	}
	if !strings.Contains(err.Error(), "读取节点凭据失败") || !strings.Contains(err.Error(), "数据库被锁") {
		t.Fatalf("错误应说明读取凭据失败的原因，实际 %v", err)
	}
	if secrets.gotID != "node-ss-7" {
		t.Fatalf("应按节点 ID 读取凭据，实际 %q", secrets.gotID)
	}
	if err := cleanup(); err != nil {
		t.Errorf("cleanup 失败: %v", err)
	}
}

// 内核侧失败要包成 ErrKernelUnavailable，同时保留底层原因（errors.Is 双向可判）。
func TestKernelListenerWrapsKernelError(t *testing.T) {
	listener := KernelListener{
		Manager: &kernel.Manager{
			BinaryPath:       filepath.Join(t.TempDir(), "mihomo"),
			WorkDir:          t.TempDir(),
			Lock:             kernel.DefaultLock(),
			AllowTestFixture: true, // 测试注入的 Download 也必须在显式测试模式下才生效
			Download: func(context.Context) (string, error) {
				return "", kernel.ErrChecksumUnset
			},
		},
		Secrets: &stubSecrets{value: "aes-256-gcm:secret-should-not-leak"},
	}
	_, cleanup, err := listener.Open(context.Background(), NodeRef{ID: "n1", Protocol: "ss", Host: "h", Port: 1})
	if err == nil {
		t.Fatal("内核装不上时必须失败")
	}
	if !errors.Is(err, ErrKernelUnavailable) {
		t.Fatalf("应可识别为内核不可用，实际 %v", err)
	}
	if !errors.Is(err, kernel.ErrChecksumUnset) {
		t.Fatalf("应保留底层 kernel 错误，实际 %v", err)
	}
	if strings.Contains(err.Error(), "secret-should-not-leak") {
		t.Fatal("错误信息不得回显节点凭据")
	}
	if err := cleanup(); err != nil {
		t.Errorf("cleanup 失败: %v", err)
	}
}

// P0 装配的端到端证明：KernelListener 拉起 fake 内核并经端点真实转发。
func TestKernelListenerOpensRealKernelAndServesTraffic(t *testing.T) {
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
	workDir := t.TempDir()
	binary := filepath.Join(workDir, "bin", "fake-mihomo.py")
	if err := os.MkdirAll(filepath.Dir(binary), 0o700); err != nil {
		t.Fatalf("创建夹具目录失败: %v", err)
	}
	if err := os.WriteFile(binary, payload, 0o700); err != nil {
		t.Fatalf("写出夹具失败: %v", err)
	}
	if err := kernel.WriteFixtureManifest(binary, kernel.DefaultLock(), runtime.GOOS, runtime.GOARCH); err != nil {
		t.Fatalf("写夹具清单失败: %v", err)
	}

	manager := &kernel.Manager{
		BinaryPath:       binary,
		WorkDir:          filepath.Join(workDir, "runtime"),
		Lock:             kernel.DefaultLock(),
		AllowTestFixture: true,
		ReadyTimeout:     8 * time.Second,
		StopGrace:        time.Second,
	}
	listener := KernelListener{Manager: manager, Secrets: &stubSecrets{value: "aes-256-gcm:test-pass"}}

	node := NodeRef{ID: "node-ss-2", Name: "香港-02", Protocol: "ss", Host: "hk.example.com", Port: 8388}
	endpoint, cleanup, err := listener.Open(context.Background(), node)
	if err != nil {
		t.Fatalf("经 KernelListener 拉起内核失败: %v", err)
	}
	if endpoint.Kind != "http" || !strings.HasPrefix(endpoint.Addr, "127.0.0.1:") {
		t.Fatalf("端点形态不对: %+v", endpoint)
	}

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("through-kernel-listener"))
	}))
	defer target.Close()

	client, err := HTTPClientFor(endpoint, 5*time.Second)
	if err != nil {
		t.Fatalf("造客户端失败: %v", err)
	}
	response, err := client.Get(target.URL)
	if err != nil {
		t.Fatalf("经端点请求失败: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("状态码异常: %d", response.StatusCode)
	}

	if err := cleanup(); err != nil {
		t.Fatalf("cleanup 失败: %v", err)
	}
	if manager.PortPool().InUse() != 0 {
		t.Fatalf("cleanup 后端口未归还: %d", manager.PortPool().InUse())
	}
	if _, err := os.Stat(filepath.Join(manager.WorkDir, "node-ss-2")); !os.IsNotExist(err) {
		t.Fatal("cleanup 后应删除任务目录（含凭据配置）")
	}
}

// 端点类型必须被识别；未知类型给明确错误，不静默回落到直连。
func TestEndpointDialerRejectsUnknownKind(t *testing.T) {
	if _, err := (Endpoint{Kind: "direct", Addr: "127.0.0.1:1"}).Dialer(time.Second); err == nil {
		t.Fatal("未知端点类型必须报错")
	}
	if _, err := (Endpoint{Kind: "socks5", Addr: "127.0.0.1:1"}).Dialer(time.Second); err != nil {
		t.Fatalf("socks5 应可用: %v", err)
	}
}
