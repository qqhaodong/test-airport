package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/kernel"
	"ipcheck/engine/internal/nodeconfig"
	"ipcheck/engine/internal/probe"
	"ipcheck/engine/internal/store"
)

// TestLockedMihomoSubscriptionCompatibility 只使用本机回环与合成凭据。
// 从 engine 目录运行：
//
//	IPCHECK_MIHOMO_ARCHIVE_DIR="$PWD/../clash-kernel/archives" \
//	  go test -count=1 -v ./internal/api -run '^TestLockedMihomoSubscriptionCompatibility$'
func TestLockedMihomoSubscriptionCompatibility(t *testing.T) {
	archiveDir := os.Getenv("IPCHECK_MIHOMO_ARCHIVE_DIR")
	if archiveDir == "" {
		t.Skip("设置 IPCHECK_MIHOMO_ARCHIVE_DIR 以运行锁定内核的回环验证")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	locked := installCompatibilityKernel(t, ctx, archiveDir)

	const username = "synthetic-socks-account"
	const password = "synthetic-socks-password"
	const exitIP = "192.0.2.42"
	upstreamPort := startAuthenticatedSOCKSFixture(t, ctx, locked.BinaryPath, username, password)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"ip":%q}`, exitIP)
	}))
	t.Cleanup(origin.Close)

	fixture := setupE2E(t)
	importSyntheticNodes(t, fixture.first, fmt.Sprintf(`proxies:
  - name: synthetic-reality
    type: vless
    server: 127.0.0.1
    port: 443
    uuid: 11111111-2222-3333-4444-555555555555
    tls: true
    servername: example.invalid
    client-fingerprint: chrome
    flow: xtls-rprx-vision
    reality-opts:
      public-key: hSDwCYkwp1R0i33ctD73Wg2_Og0mOBr066SpjqqbTmo
      short-id: "0123abcd"
      support-x25519mlkem768: true
  - name: synthetic-socks
    type: socks5
    server: 127.0.0.1
    port: %d
    username: %s
    password: %s
    udp: true
`, upstreamPort, username, password))
	fixture.restartE2E(t)
	nodes := listNodesForTest(t, fixture.second)
	if len(nodes) != 2 {
		t.Fatalf("重启后应读取两个节点，实际 %d", len(nodes))
	}

	runtimes := make(compatibilityRuntimes, len(nodes))
	ids := make([]string, 0, len(nodes))
	var socks check.NodeRef
	for _, node := range nodes {
		stored, err := fixture.second.store.NodeRuntimeConfig(ctx, node.ID)
		if err != nil || stored.State != store.ConfigStateCanonical {
			t.Fatalf("%s 的规范配置缺失: %v (%s)", node.Protocol, err, stored.State)
		}
		var cfg nodeconfig.RuntimeConfig
		if err := json.Unmarshal(stored.Payload, &cfg); err != nil {
			t.Fatalf("%s 的规范配置无法解码", node.Protocol)
		}
		ids = append(ids, node.ID)
		runtimes[node.ID] = check.NodeRuntime{Config: &cfg, State: stored.State}
		spec := kernel.NodeSpec{ID: node.ID, Protocol: node.Protocol, Host: node.Host, Port: node.Port, Config: &cfg}
		config, err := kernel.BuildConfig(spec, 17890)
		if err != nil {
			t.Fatalf("生成 %s 检查配置失败: %v", node.Protocol, err)
		}
		switch node.Protocol {
		case "vless":
			if !strings.Contains(config, "support-x25519mlkem768: true") {
				t.Fatal("VLESS 检查配置丢失 ML-KEM 开关")
			}
		case "socks5":
			if cfg.Socks5 == nil || cfg.Socks5.Username != username || cfg.Socks5.Password != password || !cfg.Socks5.UDP {
				t.Fatal("SOCKS5 规范配置丢失认证或 UDP 参数")
			}
			socks = check.NodeRef{ID: node.ID, Protocol: node.Protocol, Host: node.Host, Port: node.Port}
		}
		validateWithLockedKernel(t, ctx, locked.BinaryPath, node.Protocol+" check", config)
	}

	draft := exportDraft{NodeIDs: ids}
	redacted, _, err := fixture.second.buildExport(ctx, draft)
	if err != nil {
		t.Fatalf("生成占位导出失败: %v", err)
	}
	for _, private := range []string{username, password, "11111111-2222-3333-4444-555555555555"} {
		if strings.Contains(redacted, private) {
			t.Fatal("占位导出包含合成凭据原值")
		}
	}
	for _, field := range []string{kernel.PlaceholderUsername, kernel.PlaceholderPassword, kernel.PlaceholderUUID, "support-x25519mlkem768: true"} {
		if !strings.Contains(redacted, field) {
			t.Fatalf("占位导出缺少字段 %s", field)
		}
	}
	draft.Placeholder = boolPtr(false)
	exportConfig, _, err := fixture.second.buildExport(ctx, draft)
	if err != nil {
		t.Fatalf("生成带合成凭据的导出失败: %v", err)
	}
	for _, field := range []string{"support-x25519mlkem768: true", "username: " + username, "password: " + password, "udp: true"} {
		if !strings.Contains(exportConfig, field) {
			t.Fatal("导出丢失 VLESS 或 SOCKS5 参数")
		}
	}
	validateWithLockedKernel(t, ctx, locked.BinaryPath, "export", exportConfig)

	if socks.ID == "" {
		t.Fatal("缺少 SOCKS5 节点")
	}
	executor := check.NewExecutor(check.KernelListener{Manager: locked, Runtimes: runtimes}, check.Targets{
		ExitIP: origin.URL, Timeout: 3 * time.Second,
	})
	result := executor.Run(ctx, socks, check.Options{})
	if result.Error != "" || result.ExitIP == nil || result.ExitIP.Status != string(probe.StatusOK) || result.ExitIP.IP != exitIP {
		t.Fatalf("经锁定内核的 SOCKS5 出口检查失败: error=%q evidence=%+v", result.Error, result.ExitIP)
	}
	t.Log("正确的 SOCKS5 凭据通过真实内核转发到回环 HTTP 目标")

	// 错误认证必须到不了同一回环目标，否则正例可能绕过了 SOCKS5 认证。
	runtimes[socks.ID].Config.Socks5.Password = "synthetic-wrong-password"
	result = executor.Run(ctx, socks, check.Options{})
	if result.ExitIP == nil || result.ExitIP.Status != string(probe.StatusUnknown) || result.ExitIP.IP != "" || result.Error != "" {
		t.Fatalf("错误的 SOCKS5 凭据未得到预期的连接失败: error=%q evidence=%+v", result.Error, result.ExitIP)
	}
	t.Log("错误的 SOCKS5 密码无法到达 HTTP 目标")
}

type compatibilityRuntimes map[string]check.NodeRuntime

func (r compatibilityRuntimes) NodeRuntime(_ context.Context, id string) (check.NodeRuntime, bool, error) {
	item, ok := r[id]
	return item, ok, nil
}

func installCompatibilityKernel(t *testing.T, ctx context.Context, archiveDir string) *kernel.Manager {
	t.Helper()
	lock := kernel.DefaultLock()
	asset, err := lock.Asset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skipf("当前平台没有锁定的内核归档: %v", err)
	}
	archive, err := os.ReadFile(filepath.Join(archiveDir, asset.Name))
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "mihomo")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if err := kernel.InstallArchive(bin, archive, asset.SHA256, asset.BinarySHA256); err != nil {
		t.Fatalf("安装锁定内核失败: %v", err)
	}
	if err := kernel.WriteOfficialManifest(bin, lock, asset, runtime.GOOS, runtime.GOARCH); err != nil {
		t.Fatalf("写入官方安装清单失败: %v", err)
	}
	manager := &kernel.Manager{BinaryPath: bin, WorkDir: t.TempDir(), Lock: lock, Pool: kernel.NewPortPool()}
	if err := manager.SelfCheck(); err != nil {
		t.Fatalf("安装产物未通过生产校验: %v", err)
	}
	out, err := exec.CommandContext(ctx, bin, "-v").CombinedOutput()
	if err != nil || !strings.Contains(string(out), "v"+lock.Version) {
		t.Fatalf("锁定内核版本校验失败: %v (%s)", err, out)
	}
	t.Logf("锁定内核: %s，归档 SHA-256 %s，产物 SHA-256 %s", strings.TrimSpace(string(out)), asset.SHA256, asset.BinarySHA256)
	return manager
}

func validateWithLockedKernel(t *testing.T, ctx context.Context, binary, name, config string) {
	t.Helper()
	dir, path := writeCompatibilityKernelConfig(t, config)
	out, err := exec.CommandContext(ctx, binary, "-t", "-d", dir, "-f", path).CombinedOutput()
	if err != nil {
		t.Fatalf("mihomo -t 拒绝 %s: %v (%s)", name, err, out)
	}
	t.Logf("mihomo -t 通过 %s", name)
}

func writeCompatibilityKernelConfig(t *testing.T, config string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, path
}

func startAuthenticatedSOCKSFixture(t *testing.T, ctx context.Context, binary, username, password string) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	dir, path := writeCompatibilityKernelConfig(t, fmt.Sprintf(`socks-port: %d
allow-lan: false
bind-address: 127.0.0.1
mode: rule
log-level: warning
authentication:
  - %s:%s
rules:
  - MATCH,DIRECT
`, port, username, password))
	process, err := kernel.Start(binary, []string{"-d", dir, "-f", path}, nil, dir, nil, nil)
	if err != nil {
		t.Fatalf("启动回环 SOCKS5 认证夹具失败: %v", err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := process.Stop(stopCtx, time.Second); err != nil {
			t.Errorf("回收回环 SOCKS5 夹具失败: %v", err)
		}
	})
	process.SetPort(port)
	if err := process.WaitReady(ctx, 5*time.Second); err != nil {
		t.Fatalf("回环 SOCKS5 认证夹具未就绪: %v", err)
	}
	return port
}
