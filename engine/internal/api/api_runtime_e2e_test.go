package api

// B3/C 合成端到端验收（验收②/④，兼容设计 §7.2/§7.3）：
// URI/YAML 导入 → 持久化重启 → 单节点内核配置 → 默认占位导出 → 本地订阅分发，
// 全程只使用合成无凭据样本与独立临时数据库；唯一的网络是 127.0.0.1 的本地
// 分发拉取，没有任何真实公网请求。内核配置「可加载」只做离线语法检查，
// 不把它当成节点可用。

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/distribute"
	"ipcheck/engine/internal/kernel"
	"ipcheck/engine/internal/nodeconfig"
	"ipcheck/engine/internal/store"
)

// TestRuntimeStateVocabularyMatchesStore：check 不反向依赖 store，两者共用
// 的 canonical 状态词汇由装配层（api）守住字面量一致。
func TestRuntimeStateVocabularyMatchesStore(t *testing.T) {
	if check.RuntimeStateCanonical != store.ConfigStateCanonical {
		t.Fatalf("check 与 store 的 canonical 状态词汇不一致: %q != %q",
			check.RuntimeStateCanonical, store.ConfigStateCanonical)
	}
}

// e2eClashYAML 是合成 clash 样本：vmess + WS + 自定义 Host 头，
// 覆盖「YAML 导入 → 规范配置 → 统一生成器」链路的传输层字段。
const e2eClashYAML = `proxies:
  - name: "E2E-VM"
    type: vmess
    server: vm-e2e.example.com
    port: 443
    uuid: 11112222-3333-4444-5555-666677778888
    alterId: 3
    cipher: auto
    tls: true
    servername: vm-sni-e2e.example.com
    network: ws
    ws-opts:
      path: /e2e-ws
      headers:
        Host: vm-route-e2e.example.com
`

// e2eFixture 是端到端场景的两台服务器（重启前后）与其共享的数据库路径。
type e2eFixture struct {
	first  *Server
	second *Server
	dbPath string
}

func openE2EStore(t *testing.T, dbPath string) *store.Store {
	t.Helper()
	instance, err := store.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("打开独立临时数据库失败: %v", err)
	}
	return instance
}

func newE2EServer(t *testing.T, instance *store.Store) *Server {
	t.Helper()
	return newTestServer(t, func(options *Options) {
		options.Store = instance
		options.ExportsDir = filepath.Join(t.TempDir(), "exports")
		options.Distribution = distribute.New("e2e-distribution-token")
	})
}

func setupE2E(t *testing.T) e2eFixture {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "data", "ipcheck.db")
	first := openE2EStore(t, dbPath)
	fixture := e2eFixture{dbPath: dbPath}
	// 第一台服务器在导入结束后手动关闭其 store（模拟进程退出），
	// 不注册 cleanup，避免与重启后的第二台重复关闭。
	t.Cleanup(func() { _ = first.Close() })
	fixture.first = newE2EServer(t, first)
	return fixture
}

// restartE2E 关掉第一个 store 并在同一数据库路径重新打开，模拟应用重启。
func (f *e2eFixture) restartE2E(t *testing.T) {
	t.Helper()
	if err := f.first.store.Close(); err != nil {
		t.Fatalf("关闭第一个实例失败: %v", err)
	}
	second := openE2EStore(t, f.dbPath)
	t.Cleanup(func() { _ = second.Close() })
	f.second = newE2EServer(t, second)
}

// TestRuntimeConfigEndToEndSynthetic 覆盖验收②：导入→重启→单节点配置→
// 默认占位导出→订阅分发；并覆盖验收④的备份/导出脱敏断言。
func TestRuntimeConfigEndToEndSynthetic(t *testing.T) {
	fixture := setupE2E(t)

	// 1) 两种格式导入：URI（hysteria2，带端口跳跃/混淆）与 clash YAML（vmess+WS）。
	importSyntheticNodes(t, fixture.first, syntheticHysteria2URI)
	importSyntheticNodes(t, fixture.first, e2eClashYAML)
	nodes := listNodesForTest(t, fixture.first)
	if len(nodes) != 2 {
		t.Fatalf("应导入 2 个节点，实际 %d", len(nodes))
	}
	byProtocol := map[string]store.Node{}
	for _, node := range nodes {
		if node.ConfigState != store.ConfigStateCanonical {
			t.Fatalf("节点 %s 应带规范配置，实际 %q", node.ID, node.ConfigState)
		}
		byProtocol[node.Protocol] = node
	}
	hyNode, ok := byProtocol["hysteria2"]
	if !ok {
		t.Fatalf("缺少 hysteria2 节点: %+v", nodes)
	}
	vmNode, ok := byProtocol["vmess"]
	if !ok {
		t.Fatalf("缺少 vmess 节点: %+v", nodes)
	}

	// 2) 持久化重启：同一路径重新打开，摘要与规范配置原文都还在。
	fixture.restartE2E(t)
	nodesAfter := listNodesForTest(t, fixture.second)
	if len(nodesAfter) != 2 {
		t.Fatalf("重启后应读到 2 个节点，实际 %d", len(nodesAfter))
	}
	configs := map[string]*nodeconfig.RuntimeConfig{}
	for _, node := range nodesAfter {
		record, err := fixture.second.store.NodeRuntimeConfig(context.Background(), node.ID)
		if err != nil {
			t.Fatalf("重启后读取规范配置失败: %v", err)
		}
		if record.State != store.ConfigStateCanonical || len(record.Payload) == 0 {
			t.Fatalf("重启后节点 %s 的规范配置应完整: state=%q", node.ID, record.State)
		}
		var cfg nodeconfig.RuntimeConfig
		if err := json.Unmarshal(record.Payload, &cfg); err != nil {
			t.Fatalf("重启后规范配置应可反序列化: %v", err)
		}
		configs[node.ID] = &cfg
	}

	// 3) 单节点配置：同一份持久化的规范配置接入 kernel 统一生成器，
	//    执行参数齐全且通过离线语法检查（可加载 ≠ 节点可用）。
	hySpec := kernel.NodeSpec{
		ID: hyNode.ID, Name: hyNode.Name, Protocol: hyNode.Protocol,
		Host: hyNode.Host, Port: hyNode.Port, Config: configs[hyNode.ID],
	}
	hyConfig, err := kernel.BuildConfig(hySpec, 18090)
	if err != nil {
		t.Fatalf("hysteria2 内核配置生成失败: %v", err)
	}
	if err := kernel.CheckConfigSyntax(hyConfig); err != nil {
		t.Fatalf("hysteria2 内核配置应通过离线语法检查: %v", err)
	}
	for _, want := range []string{"ports: 20000-20100", "obfs: salamander", "servername: hy.example.com"} {
		if !strings.Contains(hyConfig, want) {
			t.Fatalf("hysteria2 内核配置缺少 %q:\n%s", want, hyConfig)
		}
	}
	vmSpec := kernel.NodeSpec{
		ID: vmNode.ID, Name: vmNode.Name, Protocol: vmNode.Protocol,
		Host: vmNode.Host, Port: vmNode.Port, Config: configs[vmNode.ID],
	}
	vmConfig, err := kernel.BuildConfig(vmSpec, 18091)
	if err != nil {
		t.Fatalf("vmess 内核配置生成失败: %v", err)
	}
	for _, want := range []string{"network: ws", "path: /e2e-ws", "Host: vm-route-e2e.example.com", "servername: vm-sni-e2e.example.com"} {
		if !strings.Contains(vmConfig, want) {
			t.Fatalf("vmess 内核配置缺少 %q:\n%s", want, vmConfig)
		}
	}

	// 4) 默认占位导出：同一份数据经 renderExport → export.Build → kernel.ProxyEntry。
	draft := exportDraft{
		Template: "minimal", Placeholder: boolPtr(true),
		NodeIDs: []string{hyNode.ID, vmNode.ID},
	}.normalized()
	draftJSON, err := json.Marshal(previewRequest{Draft: draft})
	if err != nil {
		t.Fatalf("序列化预览请求失败: %v", err)
	}
	preview := doJSON(fixture.second, http.MethodPost, "/api/v1/exports/preview", testToken, string(draftJSON))
	if preview.Code != http.StatusOK {
		t.Fatalf("占位导出预览失败: %d %s", preview.Code, preview.Body.String())
	}
	var previewPayload struct {
		Content string `json:"content"`
		Valid   bool   `json:"valid"`
	}
	if err := json.Unmarshal(preview.Body.Bytes(), &previewPayload); err != nil {
		t.Fatalf("解析预览响应失败: %v", err)
	}
	if !previewPayload.Valid {
		t.Fatalf("占位导出应通过结构校验: %s", preview.Body.String())
	}
	for _, want := range []string{
		"<YOUR_PASSWORD>", "<YOUR_UUID>", "<YOUR_OBFS_PASSWORD>",
		"ports: 20000-20100", "obfs: salamander",
		"network: ws", "path: /e2e-ws", "Host: vm-route-e2e.example.com",
	} {
		if !strings.Contains(previewPayload.Content, want) {
			t.Fatalf("占位导出缺少 %q:\n%s", want, previewPayload.Content)
		}
	}
	for _, secret := range []string{"synthetic-pass-1", "synthetic-obfs-1", "11112222-3333-4444-5555-666677778888"} {
		if strings.Contains(previewPayload.Content, secret) {
			t.Fatalf("占位导出泄漏真实凭据 %q", secret)
		}
	}

	// 5) 订阅分发：默认占位口径，经真实本机回环拉取验证同源输出。
	draftBody, err := json.Marshal(draft)
	if err != nil {
		t.Fatalf("序列化草稿失败: %v", err)
	}
	if recorder := doJSON(fixture.second, http.MethodPut, "/api/v1/exports/draft", testToken, string(draftBody)); recorder.Code != http.StatusOK {
		t.Fatalf("保存草稿失败: %d %s", recorder.Code, recorder.Body.String())
	}
	start := doJSON(fixture.second, http.MethodPost, "/api/v1/distribution/start", testToken, `{"port":0}`)
	if start.Code != http.StatusOK {
		t.Fatalf("启动分发失败: %d %s", start.Code, start.Body.String())
	}
	var status struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(start.Body.Bytes(), &status); err != nil || status.URL == "" {
		t.Fatalf("分发订阅地址为空: %s (%v)", start.Body.String(), err)
	}
	pullBody := pullE2E(t, status.URL)
	for _, want := range []string{"<YOUR_PASSWORD>", "<YOUR_UUID>", "ports: 20000-20100", "path: /e2e-ws"} {
		if !strings.Contains(pullBody, want) {
			t.Fatalf("分发拉取缺少 %q:\n%s", want, pullBody)
		}
	}
	for _, secret := range []string{"synthetic-pass-1", "11112222-3333-4444-5555-666677778888"} {
		if strings.Contains(pullBody, secret) {
			t.Fatalf("分发拉取泄漏真实凭据 %q", secret)
		}
	}

	// 6) 备份脱敏（验收④）：备份结构里没有 NodeMeta 之外的字段，
	//    凭据与规范配置原文都不允许出现在备份响应里。
	backup := doJSON(fixture.second, http.MethodGet, "/api/v1/backup", testToken, "")
	if backup.Code != http.StatusOK {
		t.Fatalf("读取备份失败: %d %s", backup.Code, backup.Body.String())
	}
	for _, secret := range []string{"synthetic-pass-1", "synthetic-obfs-1", "11112222-3333-4444-5555-666677778888", "salamander"} {
		if strings.Contains(backup.Body.String(), secret) {
			t.Fatalf("备份泄漏凭据或配置内容 %q", secret)
		}
	}
	if strings.Contains(backup.Body.String(), "runtimeConfig") {
		t.Fatal("备份不应包含规范运行配置字段")
	}
}

// pullE2E 经本机回环拉取分发订阅（唯一的网络动作，仅 127.0.0.1）。
func pullE2E(t *testing.T, url string) string {
	t.Helper()
	return pullDistribution(t, url)
}
