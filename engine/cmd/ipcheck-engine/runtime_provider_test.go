//go:build !windows

package main

// 生产装配（storeRuntimeProvider）的合成测试：全部使用独立临时数据库、
// 合成凭据与 fake 内核夹具，不触网、不读真实订阅/凭据/用户数据库。
//
// 覆盖（任务验收口径）：
//   - canonical 记录经真实生产 provider → KernelListener → kernel.BuildConfig
//     → fake-mihomo 配置文件：WS/TLS、REALITY/Vision、Hysteria2 ports 全部保留；
//   - 损坏 canonical / 修订不一致 / 版本不一致 fail closed，不回退摘要凭据；
//   - legacy / incomplete / 缺失记录按既有兼容语义走旧路径，不伪造参数；
//   - store 读取错误如实报错；错误信息不泄漏私密配置。

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/kernel"
	"ipcheck/engine/internal/nodeconfig"
	"ipcheck/engine/internal/store"
)

// 合成值全部唯一，便于断言「字段真的进了内核配置」「凭据没有泄漏」。
const (
	syntheticVlessUUID  = "11112222-3333-4444-5555-666677778888"
	syntheticVMessUUID  = "99998888-7777-6666-5555-444433332222"
	syntheticRealityPK  = "synthetic-reality-public-key-0123456789abcdef"
	syntheticRealitySID = "0123abcd"
	syntheticHy2Pass    = "synthetic-hysteria2-password"
	syntheticLegacyPass = "aes-256-gcm:synthetic-legacy-credential"
)

func syntheticVlessRealityVision() nodeconfig.RuntimeConfig {
	config := nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolVLESS,
		Name:     "香港-Reality-01",
		Server:   nodeconfig.Endpoint{Host: "reality.example.invalid", Port: 443},
		TLS:      nodeconfig.TLSOptions{Enabled: true},
		Reality:  &nodeconfig.RealityOptions{PublicKey: syntheticRealityPK, ShortID: syntheticRealitySID},
		VLESS:    &nodeconfig.VLESSOptions{UUID: syntheticVlessUUID, Flow: "xtls-rprx-vision"},
	}
	config.Normalize()
	return config
}

func syntheticVmessWS() nodeconfig.RuntimeConfig {
	config := nodeconfig.RuntimeConfig{
		Version:  nodeconfig.SchemaVersion,
		Protocol: nodeconfig.ProtocolVMess,
		Name:     "香港-WS-02",
		Server:   nodeconfig.Endpoint{Host: "ws.example.invalid", Port: 443},
		TLS:      nodeconfig.TLSOptions{Enabled: true, ServerName: "ws-sni.example.invalid"},
		Transport: nodeconfig.TransportOptions{
			Type:      nodeconfig.TransportWebSocket,
			WebSocket: &nodeconfig.WebSocketOptions{Path: "/synthetic-ws-path", Headers: map[string]string{"Host": "ws-header.example.invalid"}},
		},
		VMess: &nodeconfig.VMessOptions{UUID: syntheticVMessUUID, Cipher: "auto"},
	}
	config.Normalize()
	return config
}

func syntheticHysteria2Ports() nodeconfig.RuntimeConfig {
	config := nodeconfig.RuntimeConfig{
		Version:   nodeconfig.SchemaVersion,
		Protocol:  nodeconfig.ProtocolHysteria2,
		Name:      "日本-Hy2-03",
		Server:    nodeconfig.Endpoint{Host: "hy2.example.invalid", Port: 443},
		TLS:       nodeconfig.TLSOptions{Enabled: true},
		Transport: nodeconfig.TransportOptions{Type: nodeconfig.TransportQUIC},
		Hysteria2: &nodeconfig.Hysteria2Options{
			Password: syntheticHy2Pass,
			// 端口跳跃集合：一个区间 + 一个单端口（入口 mport 的规范表示）。
			Ports: []nodeconfig.PortRange{{Start: 20000, End: 20100}, {Start: 30000, End: 30000}},
		},
	}
	config.Normalize()
	return config
}

// ---- 夹具 ----

func newProviderStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开独立临时数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// writeSyntheticNodes 把合成配置按 api.nodeRecordsFromParsed 的同口径写入
// 独立临时数据库（payload = Marshal(config)，revision = config.Identity()）。
// 每个配置一个订阅：ReplaceNodes 是订阅级替换，分订阅避免互删。
// 返回 节点名 → 节点 ID。
func writeSyntheticNodes(t *testing.T, st *store.Store, configs ...nodeconfig.RuntimeConfig) map[string]string {
	t.Helper()
	ctx := context.Background()
	ids := map[string]string{}
	for _, config := range configs {
		sub, err := st.CreateSubscription(ctx, store.Subscription{Name: "订阅-" + config.Name, Kind: "paste", Enabled: true})
		if err != nil {
			t.Fatalf("创建合成订阅失败: %v", err)
		}
		payload, err := json.Marshal(config)
		if err != nil {
			t.Fatalf("序列化合成配置失败: %v", err)
		}
		identity, err := config.Identity()
		if err != nil {
			t.Fatalf("计算合成配置身份失败: %v", err)
		}
		record := store.NodeRecord{
			Name: config.Name, Protocol: string(config.Protocol),
			Host: config.Server.Host, Port: config.Server.Port,
			Transport: string(config.Transport.Type), TLS: config.TLS.Enabled,
			Credential:    "legacy-credential-for-" + config.Name,
			Fingerprint:   "fp-" + config.Name,
			RuntimeConfig: payload, RuntimeConfigVersion: config.Version, ConfigRevision: identity,
		}
		if _, _, err := st.ReplaceNodes(ctx, sub.ID, []store.NodeRecord{record}); err != nil {
			t.Fatalf("写入合成节点失败: %v", err)
		}
		nodes, err := st.ListAllNodes(ctx)
		if err != nil {
			t.Fatalf("读取合成节点失败: %v", err)
		}
		for _, node := range nodes {
			if node.Name == config.Name {
				ids[config.Name] = node.ID
			}
		}
		if ids[config.Name] == "" {
			t.Fatalf("节点 %s 写入后未找到", config.Name)
		}
	}
	return ids
}

// incompleteNodeSeq 让每个 incomplete 节点名唯一：多个同名节点会让
// 「按名查 ID」拿到错误节点，破坏矩阵隔离。
var incompleteNodeSeq int

// writeIncompleteNode 写一个没有任何规范配置的节点（incomplete 状态，
// 公开 API 的既有兼容口径），返回节点 ID。
func writeIncompleteNode(t *testing.T, st *store.Store) string {
	t.Helper()
	incompleteNodeSeq++
	name := fmt.Sprintf("香港-旧-%02d", incompleteNodeSeq)
	ctx := context.Background()
	sub, err := st.CreateSubscription(ctx, store.Subscription{Name: "旧订阅-" + name, Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建旧订阅失败: %v", err)
	}
	record := store.NodeRecord{
		Name: name, Protocol: "ss", Host: "legacy.example.invalid", Port: 8388,
		Credential: syntheticLegacyPass, Fingerprint: "fp-" + name,
	}
	if _, _, err := st.ReplaceNodes(ctx, sub.ID, []store.NodeRecord{record}); err != nil {
		t.Fatalf("写入旧节点失败: %v", err)
	}
	nodes, err := st.ListAllNodes(ctx)
	if err != nil {
		t.Fatalf("读取节点失败: %v", err)
	}
	for _, node := range nodes {
		if node.Name == name {
			return node.ID
		}
	}
	t.Fatalf("旧节点 %s 写入后未找到", name)
	return ""
}

// rawExec 用独立连接直接改库：模拟「数据库里的 canonical 记录被外部损坏」。
// store 公开 API 写不出非法状态（写入口径会拒绝），只有存储层损坏才会出现。
func rawExec(t *testing.T, st *store.Store, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+st.Path()+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatalf("打开原始数据库连接失败: %v", err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatalf("执行原始 SQL 失败: %v", err)
	}
}

// recordingSecrets 记录被查询过的节点 ID 与次数，断言「canonical/fail closed
// 时不取摘要凭据」。
type recordingSecrets struct {
	value string
	gotID string
	calls int
}

func (s *recordingSecrets) NodeSecret(_ context.Context, id string) (string, error) {
	s.calls++
	s.gotID = id
	return s.value, nil
}

// fakeKernelFixture 复制 check 包同款 fake 内核夹具（合成、零外网）。
func fakeKernelFixture(t *testing.T) (binary, workDir string) {
	t.Helper()
	if _, err := os.Stat("/usr/bin/env"); err != nil {
		t.Skip("缺少 /usr/bin/env，跳过需要 python3 的内核桩")
	}
	source, err := filepath.Abs(filepath.Join("..", "..", "internal", "kernel", "testdata", "fake-mihomo.py"))
	if err != nil {
		t.Fatalf("解析夹具路径失败: %v", err)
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

func readKernelConfig(t *testing.T, workDir, nodeID string) string {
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

// ---- 测试 ----

// TestProductionWiringSendsCanonicalFieldsToKernel：真实生产装配链
// store → storeRuntimeProvider → KernelListener → kernel.BuildConfig →
// fake-mihomo 配置文件，WS/TLS、REALITY/Vision、Hysteria2 ports 全部保留；
// legacy 节点走旧摘要路径；canonical 配置不泄漏摘要凭据。
func TestProductionWiringSendsCanonicalFieldsToKernel(t *testing.T) {
	st := newProviderStore(t)
	ids := writeSyntheticNodes(t, st, syntheticVlessRealityVision(), syntheticVmessWS(), syntheticHysteria2Ports())
	legacyID := writeIncompleteNode(t, st)
	rawExec(t, st, `UPDATE nodes SET runtime_config_state='legacy' WHERE id=?`, legacyID)

	binary, workDir := fakeKernelFixture(t)
	manager := &kernel.Manager{
		BinaryPath:       binary,
		WorkDir:          workDir,
		Lock:             kernel.DefaultLock(),
		AllowTestFixture: true,
		ReadyTimeout:     8 * time.Second,
		StopGrace:        time.Second,
	}
	secrets := &recordingSecrets{value: syntheticLegacyPass}
	listener := check.KernelListener{Manager: manager, Secrets: secrets, Runtimes: storeRuntimeProvider{store: st}}

	type nodeCase struct {
		id      string
		nodeRef check.NodeRef
		want    []string
		notWant []string
	}
	cases := []nodeCase{
		{
			id: ids["香港-Reality-01"],
			nodeRef: check.NodeRef{ID: ids["香港-Reality-01"], Name: "香港-Reality-01",
				Protocol: "vless", Host: "reality.example.invalid", Port: 443},
			want:    []string{syntheticVlessUUID, "xtls-rprx-vision", syntheticRealityPK, syntheticRealitySID, "reality.example.invalid"},
			notWant: []string{"legacy-credential-for-香港-Reality-01"},
		},
		{
			id: ids["香港-WS-02"],
			nodeRef: check.NodeRef{ID: ids["香港-WS-02"], Name: "香港-WS-02",
				Protocol: "vmess", Host: "ws.example.invalid", Port: 443},
			want:    []string{syntheticVMessUUID, "/synthetic-ws-path", "ws-header.example.invalid", "ws-sni.example.invalid"},
			notWant: []string{"legacy-credential-for-香港-WS-02"},
		},
		{
			id: ids["日本-Hy2-03"],
			nodeRef: check.NodeRef{ID: ids["日本-Hy2-03"], Name: "日本-Hy2-03",
				Protocol: "hysteria2", Host: "hy2.example.invalid", Port: 443},
			// ports 字段 = FormatPortSet 输出："20000-20100,30000"。
			want:    []string{syntheticHy2Pass, "ports: 20000-20100,30000"},
			notWant: []string{"legacy-credential-for-日本-Hy2-03"},
		},
	}
	for _, tc := range cases {
		endpoint, cleanup, err := listener.Open(context.Background(), tc.nodeRef)
		if err != nil {
			t.Fatalf("节点 %s 拉起内核失败: %v", tc.nodeRef.Name, err)
		}
		config := readKernelConfig(t, workDir, tc.nodeRef.ID)
		if err := cleanup(); err != nil {
			t.Errorf("节点 %s cleanup 失败: %v", tc.nodeRef.Name, err)
		}
		if endpoint.Kind != "http" {
			t.Fatalf("节点 %s 端点形态不对: %+v", tc.nodeRef.Name, endpoint)
		}
		for _, want := range tc.want {
			if !strings.Contains(config, want) {
				t.Fatalf("节点 %s 内核配置缺少 %q:\n%s", tc.nodeRef.Name, want, config)
			}
		}
		for _, notWant := range tc.notWant {
			if strings.Contains(config, notWant) {
				t.Fatalf("节点 %s 内核配置不应包含 %q:\n%s", tc.nodeRef.Name, notWant, config)
			}
		}
	}

	// legacy 节点：走旧摘要路径（配置来自摘要凭据），不伪造执行参数。
	if _, cleanup, err := listener.Open(context.Background(), check.NodeRef{
		ID: legacyID, Name: "香港-旧-04", Protocol: "ss", Host: "legacy.example.invalid", Port: 8388,
	}); err != nil {
		t.Fatalf("legacy 节点拉起内核失败: %v", err)
	} else {
		config := readKernelConfig(t, workDir, legacyID)
		if err := cleanup(); err != nil {
			t.Errorf("legacy 节点 cleanup 失败: %v", err)
		}
		// 摘要凭据 "aes-256-gcm:密码" 在内核配置里拆成 cipher 行与纯密码。
		if !strings.Contains(config, "synthetic-legacy-credential") {
			t.Fatalf("legacy 节点应使用摘要凭据:\n%s", config)
		}
		if strings.Contains(config, "reality.example.invalid") || strings.Contains(config, syntheticRealityPK) {
			t.Fatalf("legacy 节点不应伪造 canonical 参数:\n%s", config)
		}
	}
	if secrets.gotID != legacyID {
		t.Fatalf("canonical 节点不应读取摘要凭据，凭据查询应只发生在 legacy 节点，实际 %q", secrets.gotID)
	}
}

// TestStoreRuntimeProviderCanonicalValidation：canonical 校验矩阵——
// 基线通过；损坏 JSON / 修订不一致 / 版本不一致 fail closed；
// incomplete / legacy / 不存在按既有兼容语义 found=false；
// 所有错误信息不泄漏私密配置。
func TestStoreRuntimeProviderCanonicalValidation(t *testing.T) {
	st := newProviderStore(t)
	ids := writeSyntheticNodes(t, st, syntheticVmessWS())
	id := ids["香港-WS-02"]
	provider := storeRuntimeProvider{store: st}
	ctx := context.Background()

	// 基线：合法 canonical 记录反序列化+规范化+身份校验全部通过。
	runtime, found, err := provider.NodeRuntime(ctx, id)
	if err != nil || !found {
		t.Fatalf("合法 canonical 记录应通过校验: found=%v err=%v", found, err)
	}
	if runtime.State != check.RuntimeStateCanonical || runtime.Config == nil {
		t.Fatalf("返回的 NodeRuntime 形态不对: %+v", runtime)
	}
	if runtime.Config.VMess == nil || runtime.Config.VMess.UUID != syntheticVMessUUID {
		t.Fatalf("规范化结果不应丢参数: %+v", runtime.Config)
	}

	// 损坏 payload：fail closed。
	rawExec(t, st, `UPDATE nodes SET runtime_config_json='{broken' WHERE id=?`, id)
	_, found, err = provider.NodeRuntime(ctx, id)
	if err == nil || found {
		t.Fatalf("损坏的 canonical 记录必须 fail closed: found=%v err=%v", found, err)
	}
	if !strings.Contains(err.Error(), "校验失败") || strings.Contains(err.Error(), syntheticVMessUUID) {
		t.Fatalf("错误应说明校验失败且不泄漏配置: %v", err)
	}

	// 修订不一致：payload 合法但 config_revision 对不上 → fail closed。
	rawExec(t, st, `UPDATE nodes SET runtime_config_json=? WHERE id=?`, mustMarshalConfig(t, syntheticVmessWS()), id)
	rawExec(t, st, `UPDATE nodes SET config_revision='v1-0000000000000000000000000000000000000000000000000000000000000000' WHERE id=?`, id)
	_, found, err = provider.NodeRuntime(ctx, id)
	if err == nil || found {
		t.Fatalf("修订不一致必须 fail closed: found=%v err=%v", found, err)
	}
	if !strings.Contains(err.Error(), "修订标识不一致") {
		t.Fatalf("错误应说明修订不一致: %v", err)
	}

	// 版本不一致：JSON 内版本与存储列不一致 → fail closed。
	rawExec(t, st, `UPDATE nodes SET config_revision=? WHERE id=?`, mustIdentity(t, syntheticVmessWS()), id)
	rawExec(t, st, `UPDATE nodes SET runtime_config_version=2 WHERE id=?`, id)
	_, found, err = provider.NodeRuntime(ctx, id)
	if err == nil || found {
		t.Fatalf("版本不一致必须 fail closed: found=%v err=%v", found, err)
	}
	if !strings.Contains(err.Error(), "版本") {
		t.Fatalf("错误应说明版本不一致: %v", err)
	}

	// incomplete / legacy / 不存在：既有兼容语义，found=false 且无错误。
	incompleteID := writeIncompleteNode(t, st)
	if _, found, err := provider.NodeRuntime(ctx, incompleteID); err != nil || found {
		t.Fatalf("incomplete 记录应按兼容语义跳过: found=%v err=%v", found, err)
	}
	legacyID := writeIncompleteNode(t, st)
	rawExec(t, st, `UPDATE nodes SET runtime_config_state='legacy' WHERE id=?`, legacyID)
	if _, found, err := provider.NodeRuntime(ctx, legacyID); err != nil || found {
		t.Fatalf("legacy 记录应按兼容语义跳过: found=%v err=%v", found, err)
	}
	if _, found, err := provider.NodeRuntime(ctx, "node-not-exists"); err != nil || found {
		t.Fatalf("缺失记录应按兼容语义跳过: found=%v err=%v", found, err)
	}
}

func mustMarshalConfig(t *testing.T, config nodeconfig.RuntimeConfig) []byte {
	t.Helper()
	payload, err := json.Marshal(config)
	if err != nil {
		t.Fatalf("序列化合成配置失败: %v", err)
	}
	return payload
}

func mustIdentity(t *testing.T, config nodeconfig.RuntimeConfig) string {
	t.Helper()
	identity, err := config.Identity()
	if err != nil {
		t.Fatalf("计算合成配置身份失败: %v", err)
	}
	return identity
}

// TestProductionWiringFailClosedNoCredentialFallback：损坏记录与读取错误经
// 真实 KernelListener 传播——报 ErrKernelUnavailable、不启动内核、不回退摘要凭据。
func TestProductionWiringFailClosedNoCredentialFallback(t *testing.T) {
	st := newProviderStore(t)
	ids := writeSyntheticNodes(t, st, syntheticVmessWS())
	id := ids["香港-WS-02"]
	binary, workDir := fakeKernelFixture(t)
	manager := &kernel.Manager{
		BinaryPath:       binary,
		WorkDir:          workDir,
		Lock:             kernel.DefaultLock(),
		AllowTestFixture: true,
		ReadyTimeout:     8 * time.Second,
		StopGrace:        time.Second,
		Download: func(context.Context) (string, error) {
			t.Fatal("运行配置读不到，不该尝试下载/启动内核")
			return "", nil
		},
	}
	secrets := &recordingSecrets{value: syntheticLegacyPass}
	listener := check.KernelListener{Manager: manager, Secrets: secrets, Runtimes: storeRuntimeProvider{store: st}}
	nodeRef := check.NodeRef{ID: id, Name: "香港-WS-02", Protocol: "vmess", Host: "ws.example.invalid", Port: 443}

	// 损坏 canonical：fail closed，不回退。
	rawExec(t, st, `UPDATE nodes SET runtime_config_json='{broken' WHERE id=?`, id)
	_, cleanup, err := listener.Open(context.Background(), nodeRef)
	if err := cleanup(); err != nil {
		t.Errorf("cleanup 失败: %v", err)
	}
	if err == nil {
		t.Fatal("损坏的 canonical 记录必须让检查失败")
	}
	if !errors.Is(err, check.ErrKernelUnavailable) {
		t.Fatalf("错误应可判为 ErrKernelUnavailable: %v", err)
	}
	if strings.Contains(err.Error(), syntheticVMessUUID) || strings.Contains(err.Error(), syntheticLegacyPass) {
		t.Fatalf("错误信息不得泄漏私密配置: %v", err)
	}
	if secrets.gotID != "" {
		t.Fatalf("fail closed 时不得回退摘要凭据，实际查询了 %q", secrets.gotID)
	}

	// store 读取错误（数据库已关闭）：同样 fail closed。
	if err := st.Close(); err != nil {
		t.Fatalf("关闭临时数据库失败: %v", err)
	}
	_, cleanup, err = listener.Open(context.Background(), nodeRef)
	if err := cleanup(); err != nil {
		t.Errorf("cleanup 失败: %v", err)
	}
	if err == nil || !errors.Is(err, check.ErrKernelUnavailable) {
		t.Fatalf("读取错误应包装为 ErrKernelUnavailable: %v", err)
	}
	if secrets.gotID != "" {
		t.Fatalf("读取错误时不得回退摘要凭据，实际查询了 %q", secrets.gotID)
	}
}

// TestStoreRuntimeProviderRejectsContradictoryRecords：状态/字段矛盾回归矩阵
// （Codex attempt 1 验收发现的缺口）。除「显式且干净的 legacy/incomplete」与
// 「缺失节点」外，一切组合都必须 fail closed——经真实 KernelListener.Open
// 返回 ErrKernelUnavailable，且全程不读取摘要凭据、错误不泄漏配置值。
//
// 矩阵覆盖：
//   - canonical 缺配置原文 / 缺结构版本（version 0，Normalize 不得补救）/
//     缺修订标识；
//   - 未知状态（含任意词汇）；
//   - legacy / incomplete 携带配置原文、结构版本或修订标识的矛盾组合。
//
// 这些组合只能由存储层外部损坏或篡改产生（store 写入口径会拒绝它们），
// 因此全部用独立 SQL 直接构造。
func TestStoreRuntimeProviderRejectsContradictoryRecords(t *testing.T) {
	st := newProviderStore(t)
	provider := storeRuntimeProvider{store: st}
	ctx := context.Background()

	validPayload := mustMarshalConfig(t, syntheticVmessWS())
	zeroVersionConfig := syntheticVmessWS()
	zeroVersionConfig.Version = 0
	zeroVersionPayload := mustMarshalConfig(t, zeroVersionConfig)
	validIdentity := mustIdentity(t, syntheticVmessWS())

	type combo struct {
		name    string
		setup   func(t *testing.T, st *store.Store, id string)
		wantErr string
	}
	combos := []combo{
		{
			name: "canonical 缺配置原文",
			setup: func(t *testing.T, st *store.Store, id string) {
				rawExec(t, st, `UPDATE nodes SET runtime_config_state='canonical', runtime_config_json='', runtime_config_version=0, config_revision='' WHERE id=?`, id)
			},
			wantErr: "缺少配置原文",
		},
		{
			name: "canonical 缺结构版本（version 0 不得被 Normalize 补救）",
			setup: func(t *testing.T, st *store.Store, id string) {
				rawExec(t, st, `UPDATE nodes SET runtime_config_state='canonical', runtime_config_json=?, runtime_config_version=0, config_revision=? WHERE id=?`, zeroVersionPayload, validIdentity, id)
			},
			wantErr: "缺少结构版本",
		},
		{
			name: "canonical 缺修订标识",
			setup: func(t *testing.T, st *store.Store, id string) {
				rawExec(t, st, `UPDATE nodes SET runtime_config_state='canonical', runtime_config_json=?, runtime_config_version=1, config_revision='' WHERE id=?`, validPayload, id)
			},
			wantErr: "缺少修订标识",
		},
		{
			name: "未知状态",
			setup: func(t *testing.T, st *store.Store, id string) {
				rawExec(t, st, `UPDATE nodes SET runtime_config_state='weird' WHERE id=?`, id)
			},
			wantErr: "未知的规范配置状态",
		},
		{
			name: "legacy 携带配置原文",
			setup: func(t *testing.T, st *store.Store, id string) {
				rawExec(t, st, `UPDATE nodes SET runtime_config_state='legacy', runtime_config_json=?, runtime_config_version=0, config_revision='' WHERE id=?`, validPayload, id)
			},
			wantErr: "legacy 记录携带配置原文",
		},
		{
			name: "legacy 携带结构版本",
			setup: func(t *testing.T, st *store.Store, id string) {
				rawExec(t, st, `UPDATE nodes SET runtime_config_state='legacy', runtime_config_json='', runtime_config_version=3, config_revision='' WHERE id=?`, id)
			},
			wantErr: "legacy 记录携带结构版本",
		},
		{
			name: "legacy 携带修订标识",
			setup: func(t *testing.T, st *store.Store, id string) {
				rawExec(t, st, `UPDATE nodes SET runtime_config_state='legacy', runtime_config_json='', runtime_config_version=0, config_revision='v1-abc' WHERE id=?`, id)
			},
			wantErr: "legacy 记录携带修订标识",
		},
		{
			name: "incomplete 携带配置原文",
			setup: func(t *testing.T, st *store.Store, id string) {
				rawExec(t, st, `UPDATE nodes SET runtime_config_state='incomplete', runtime_config_json=?, runtime_config_version=0, config_revision='' WHERE id=?`, validPayload, id)
			},
			wantErr: "incomplete 记录携带配置原文",
		},
		{
			name: "incomplete 携带修订标识",
			setup: func(t *testing.T, st *store.Store, id string) {
				rawExec(t, st, `UPDATE nodes SET runtime_config_state='incomplete', runtime_config_json='', runtime_config_version=0, config_revision='v1-abc' WHERE id=?`, id)
			},
			wantErr: "incomplete 记录携带修订标识",
		},
	}

	// 无效组合经真实 KernelListener.Open 验证：错误 + 不读凭据。
	binary, workDir := fakeKernelFixture(t)
	manager := &kernel.Manager{
		BinaryPath:       binary,
		WorkDir:          workDir,
		Lock:             kernel.DefaultLock(),
		AllowTestFixture: true,
		ReadyTimeout:     8 * time.Second,
		StopGrace:        time.Second,
		Download: func(context.Context) (string, error) {
			t.Fatal("矛盾记录必须 fail closed，不该尝试下载/启动内核")
			return "", nil
		},
	}
	secrets := &recordingSecrets{value: syntheticLegacyPass}
	listener := check.KernelListener{Manager: manager, Secrets: secrets, Runtimes: provider}

	for _, tc := range combos {
		id := writeIncompleteNode(t, st)
		tc.setup(t, st, id)
		// provider 层：found=false 且报错，错误含指定说明。
		_, found, err := provider.NodeRuntime(ctx, id)
		if err == nil || found {
			t.Fatalf("[%s] 矛盾记录必须 fail closed: found=%v err=%v", tc.name, found, err)
		}
		if !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("[%s] 错误应说明 %q，实际 %v", tc.name, tc.wantErr, err)
		}
		// KernelListener 层：ErrKernelUnavailable + 全程不读摘要凭据。
		before := secrets.calls
		_, cleanup, openErr := listener.Open(ctx, check.NodeRef{ID: id, Name: "矩阵节点", Protocol: "vmess", Host: "ws.example.invalid", Port: 443})
		if err := cleanup(); err != nil {
			t.Errorf("[%s] cleanup 失败: %v", tc.name, err)
		}
		if openErr == nil || !errors.Is(openErr, check.ErrKernelUnavailable) {
			t.Fatalf("[%s] KernelListener.Open 应返回 ErrKernelUnavailable: %v", tc.name, openErr)
		}
		if !strings.Contains(openErr.Error(), tc.wantErr) {
			t.Fatalf("[%s] Open 错误应说明 %q，实际 %v", tc.name, tc.wantErr, openErr)
		}
		if secrets.calls != before {
			t.Fatalf("[%s] fail closed 时不得读取摘要凭据，实际新增 %d 次查询", tc.name, secrets.calls-before)
		}
		// 错误不泄漏私密配置值。
		for _, secret := range []string{syntheticVMessUUID, syntheticLegacyPass, "/synthetic-ws-path"} {
			if strings.Contains(openErr.Error(), secret) {
				t.Fatalf("[%s] 错误信息不得包含 %q: %v", tc.name, secret, openErr)
			}
		}
	}

	// 合法兼容组合仍按既有语义 found=false：缺失节点、干净 incomplete、干净 legacy。
	if _, found, err := provider.NodeRuntime(ctx, "node-not-exists"); err != nil || found {
		t.Fatalf("缺失记录应按兼容语义跳过: found=%v err=%v", found, err)
	}
	cleanIncomplete := writeIncompleteNode(t, st)
	if _, found, err := provider.NodeRuntime(ctx, cleanIncomplete); err != nil || found {
		t.Fatalf("干净 incomplete 应按兼容语义跳过: found=%v err=%v", found, err)
	}
	cleanLegacy := writeIncompleteNode(t, st)
	rawExec(t, st, `UPDATE nodes SET runtime_config_state='legacy' WHERE id=?`, cleanLegacy)
	if _, found, err := provider.NodeRuntime(ctx, cleanLegacy); err != nil || found {
		t.Fatalf("干净 legacy 应按兼容语义跳过: found=%v err=%v", found, err)
	}
}
