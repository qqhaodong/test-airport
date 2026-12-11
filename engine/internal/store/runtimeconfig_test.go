package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// syntheticRuntimeConfigJSON 是合成规范运行配置：字段名与 nodeconfig.RuntimeConfig
// 一致，但 store 只把它当不透明私密载荷处理，所以这里不引用 nodeconfig 包。
// 里面的密码是拼出来的假值，测试只用来验证「私密原文不出现在对外结构里」。
func syntheticRuntimeConfigJSON(password string) []byte {
	payload := map[string]any{
		"version":  1,
		"protocol": "hysteria2",
		"name":     "合成-HY",
		"server":   map[string]any{"host": "hy.example.com", "port": 443},
		"tls": map[string]any{
			"enabled":                true,
			"serverName":             "hy.example.com",
			"certificateFingerprint": "SHA256:AAAA",
		},
		"transport": map[string]any{"type": "quic"},
		"hysteria2": map[string]any{
			"password":     password,
			"obfs":         "salamander",
			"obfsPassword": password + "-obfs",
			"ports":        []map[string]int{{"start": 20000, "end": 20100}},
		},
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return encoded
}

// configRecord 造一条带规范配置的节点记录。指纹固定：改名仍然是同一个节点，
// 这样测试才验证得了「同修订重写不推进变更时刻」。
func configRecord(name, password, revision string) NodeRecord {
	return NodeRecord{
		Name:                 name,
		Protocol:             "hysteria2",
		Host:                 "hy.example.com",
		Port:                 443,
		Transport:            "quic",
		TLS:                  true,
		Credential:           password,
		Fingerprint:          "fp-synthetic",
		RuntimeConfig:        syntheticRuntimeConfigJSON(password),
		RuntimeConfigVersion: 1,
		ConfigRevision:       revision,
	}
}

// TestRuntimeConfigSurvivesReopen 覆盖验收第一条的「保存 / 重启重读」：
// 规范配置写进私密列后必须跨进程可读，而公共节点结构里只剩摘要。
func TestRuntimeConfigSurvivesReopen(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	// 多一级目录：Open 会自己创建它，这样才能验证 0700 的目录权限。
	path := filepath.Join(dir, "data", "ipcheck.db")

	first, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = first.Close() })
	sub, err := first.CreateSubscription(ctx, Subscription{Name: "合成订阅", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if _, err := first.ReplaceNodesDetailed(ctx, sub.ID, []NodeRecord{
		configRecord("合成-HY", "synthetic-pass-1", "v1-rev-a"),
	}); err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}
	nodes, err := first.ListNodes(ctx, NodeFilter{})
	if err != nil || len(nodes) != 1 {
		t.Fatalf("读取节点失败: %v (%d)", err, len(nodes))
	}
	node := nodes[0]
	if node.ConfigState != ConfigStateCanonical {
		t.Fatalf("新写入的节点应为 canonical，实际 %q", node.ConfigState)
	}
	if node.RuntimeConfigVersion != 1 {
		t.Fatalf("配置版本应为 1，实际 %d", node.RuntimeConfigVersion)
	}
	if node.NeedsRefresh {
		t.Fatalf("有完整规范配置的节点不应要求刷新: %+v", node)
	}
	if node.ConfigChangedAt == nil || node.ConfigChangedAt.IsZero() {
		t.Fatalf("首次写入应记录配置修订时刻: %+v", node)
	}
	// 公共结构序列化后不能出现私密原文。
	encoded, err := json.Marshal(node)
	if err != nil {
		t.Fatalf("序列化节点失败: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("反序列化节点失败: %v", err)
	}
	for _, key := range []string{"runtimeConfig", "runtimeConfigJson", "runtime_config_json", "credential"} {
		if _, ok := decoded[key]; ok {
			t.Fatalf("节点公共结构不应包含 %q: %s", key, encoded)
		}
	}
	for _, secret := range []string{"synthetic-pass-1", "obfsPassword", "certificateFingerprint"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("节点公共结构泄漏规范配置内容 %q: %s", secret, encoded)
		}
	}

	stored, err := first.NodeRuntimeConfig(ctx, node.ID)
	if err != nil {
		t.Fatalf("读取规范配置失败: %v", err)
	}
	if stored.Version != 1 || stored.Revision != "v1-rev-a" || stored.State != ConfigStateCanonical {
		t.Fatalf("规范配置元数据不正确: %+v", stored)
	}
	if !strings.Contains(string(stored.Payload), "synthetic-pass-1") {
		t.Fatalf("规范配置原文应包含完整执行参数: %s", stored.Payload)
	}

	// 数据库文件 0600 / 目录 0700 的既有约定不能因为新增私密列而放松。
	//
	// 权限事实：
	// - Unix: Open() 使用 0600 创建数据库文件，0700 创建目录，实际可验证
	// - Windows: 数据库文件由 store.Open 创建时原子应用 owner-only DACL；
	//   目录若已存在则不修改其 DACL（避免影响无关文件），新建目录才有 owner-only DACL
	//
	// 本测试核心：验证规范配置在重启后持久化且逐字一致
	// 权限验证：Unix 上验证 0600/0700；Windows 上仅验证文件是普通文件
	if info, statErr := os.Stat(path); statErr != nil {
		t.Fatalf("读取数据库文件属性失败: %v", statErr)
	} else if runtime.GOOS != "windows" {
		// Unix: 验证 0600 权限
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("数据库文件权限应为 0600，实际 %o", perm)
		}
	} else {
		// Windows: 验证是普通文件（DACL 保护由 store_acl_windows_test.go 验证）
		if !info.Mode().IsRegular() {
			t.Fatalf("数据库文件不是普通文件")
		}
	}

	if info, statErr := os.Stat(filepath.Dir(path)); statErr != nil {
		t.Fatalf("读取数据目录属性失败: %v", statErr)
	} else if runtime.GOOS != "windows" {
		// Unix: 验证 0700 权限
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Fatalf("数据目录权限应为 0700，实际 %o", perm)
		}
	}
	// Windows: 数据目录若已存在不修改 DACL；新建目录才有 owner-only DACL

	if err := first.Close(); err != nil {
		t.Fatalf("关闭失败: %v", err)
	}

	second, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("重启后打开失败: %v", err)
	}
	defer func() { _ = second.Close() }()
	reopened, err := second.ListNodes(ctx, NodeFilter{})
	if err != nil || len(reopened) != 1 {
		t.Fatalf("重启后读取节点失败: %v (%d)", err, len(reopened))
	}
	if reopened[0].ConfigState != ConfigStateCanonical || reopened[0].RuntimeConfigVersion != 1 {
		t.Fatalf("重启后配置摘要丢失: %+v", reopened[0])
	}
	restored, err := second.NodeRuntimeConfig(ctx, reopened[0].ID)
	if err != nil {
		t.Fatalf("重启后读取规范配置失败: %v", err)
	}
	if string(restored.Payload) != string(stored.Payload) {
		t.Fatalf("重启后规范配置应逐字一致:\n首次=%s\n重启=%s", stored.Payload, restored.Payload)
	}
	if restored.Revision != "v1-rev-a" {
		t.Fatalf("重启后修订标识丢失: %+v", restored)
	}
}

// TestConfigRevisionMovesChangedAtOnlyOnRealChange 覆盖验收第一条的「参数修订」：
// 只有规范配置身份真的变了才推进变更时刻，改个显示名不能把已有检查结果判成过期。
func TestConfigRevisionMovesChangedAtOnlyOnRealChange(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, err := s.CreateSubscription(ctx, Subscription{Name: "s", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	write := func(record NodeRecord) Node {
		t.Helper()
		if _, err := s.ReplaceNodesDetailed(ctx, sub.ID, []NodeRecord{record}); err != nil {
			t.Fatalf("写入节点失败: %v", err)
		}
		nodes, err := s.ListNodes(ctx, NodeFilter{})
		if err != nil || len(nodes) != 1 {
			t.Fatalf("读取节点失败: %v (%d)", err, len(nodes))
		}
		return nodes[0]
	}

	firstWrite := write(configRecord("合成-HY", "synthetic-pass-1", "v1-rev-a"))
	if firstWrite.ConfigChangedAt == nil {
		t.Fatal("首次写入应记录配置修订时刻")
	}
	initial := *firstWrite.ConfigChangedAt

	// 同一份配置、只改显示名：修订时刻必须原样保留。
	time.Sleep(2 * time.Millisecond)
	renamed := write(configRecord("合成-HY-改名", "synthetic-pass-1", "v1-rev-a"))
	if renamed.ConfigChangedAt == nil || !renamed.ConfigChangedAt.Equal(initial) {
		t.Fatalf("同修订重写不应推进变更时刻: 初始=%v 现在=%v", initial, renamed.ConfigChangedAt)
	}
	if renamed.Name != "合成-HY-改名" {
		t.Fatalf("显示名应更新: %+v", renamed)
	}

	// 参数真的变了：修订时刻必须推进，界面据此判「需重新体检」。
	time.Sleep(2 * time.Millisecond)
	changed := write(configRecord("合成-HY", "synthetic-pass-2", "v1-rev-b"))
	if changed.ConfigChangedAt == nil || !changed.ConfigChangedAt.After(initial) {
		t.Fatalf("修订变化应推进变更时刻: 初始=%v 现在=%v", initial, changed.ConfigChangedAt)
	}
	revisions, err := s.NodeConfigRevisions(ctx, []string{changed.ID, "node_missing"})
	if err != nil {
		t.Fatalf("读取配置修订失败: %v", err)
	}
	if len(revisions) != 1 {
		t.Fatalf("只应返回存在的节点修订，实际 %d 条", len(revisions))
	}
	if got := revisions[changed.ID]; got.Revision != "v1-rev-b" || got.State != ConfigStateCanonical {
		t.Fatalf("修订摘要不正确: %+v", got)
	}
}

// TestLegacyV10DatabaseStaysReadable 覆盖验收第三条与「迁移前后兼容」：
// v10 结构的库打开后升级到当前 schema，旧节点、旧订阅与历史任务都还能读，
// 缺失的 SNI/REALITY/WS 参数如实标为「需刷新」，绝不从 host/port 推导补齐。
func TestLegacyV10DatabaseStaysReadable(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "legacy.db")
	seedLegacyV10Database(t, path)

	s, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("打开旧库（应自动升级到 v13）失败: %v", err)
	}
	defer func() { _ = s.Close() }()

	var version int
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil {
		t.Fatalf("读取迁移版本失败: %v", err)
	}
	if version != 13 {
		t.Fatalf("旧库应升级到 v13，实际 %d", version)
	}

	node, err := s.GetNode(ctx, "node_legacy")
	if err != nil {
		t.Fatalf("旧节点应保持可读: %v", err)
	}
	if node.Protocol != "vless" || node.Host != "legacy.example.com" || node.Port != 443 {
		t.Fatalf("旧节点摘要字段被改动: %+v", node)
	}
	if node.ConfigState != ConfigStateLegacy {
		t.Fatalf("旧节点应标记 legacy，实际 %q", node.ConfigState)
	}
	if node.RuntimeConfigVersion != 0 {
		t.Fatalf("旧节点不应有规范配置版本，实际 %d", node.RuntimeConfigVersion)
	}
	if !node.NeedsRefresh {
		t.Fatalf("旧节点应显式要求刷新/重新导入: %+v", node)
	}
	if !strings.Contains(node.RefreshReason, "刷新") || !strings.Contains(node.RefreshReason, "重新导入") {
		t.Fatalf("旧节点应给出可执行的说明，实际 %q", node.RefreshReason)
	}
	if node.ConfigChangedAt != nil {
		t.Fatalf("旧节点没有可比较的修订，不应编造变更时刻: %v", node.ConfigChangedAt)
	}
	stored, err := s.NodeRuntimeConfig(ctx, "node_legacy")
	if err != nil {
		t.Fatalf("读取旧节点规范配置失败: %v", err)
	}
	if len(stored.Payload) != 0 || stored.Version != 0 || stored.Revision != "" {
		t.Fatalf("旧节点不得被推导出规范配置: %+v", stored)
	}

	// 订阅与历史任务同样保持可读。
	sub, err := s.GetSubscription(ctx, "sub_legacy")
	if err != nil {
		t.Fatalf("旧订阅应保持可读: %v", err)
	}
	if sub.NodeCount != 1 {
		t.Fatalf("旧订阅节点数被改动: %+v", sub)
	}
	runs, err := s.ListCheckRuns(ctx, 0)
	if err != nil || len(runs) != 1 {
		t.Fatalf("历史任务应保持可读: %v (%d)", err, len(runs))
	}
	if runs[0].ID != "run_legacy" || !strings.Contains(string(runs[0].Payload), "node_legacy") {
		t.Fatalf("历史任务载荷被改动: %+v", runs[0])
	}

	// 公共结构里不能冒出旧数据的占位配置。
	encoded, _ := json.Marshal(node)
	if strings.Contains(string(encoded), "serverName") || strings.Contains(string(encoded), "reality") {
		t.Fatalf("旧节点不应出现被推导出来的参数: %s", encoded)
	}
}

// TestNodeConfigWritesRejectInconsistentRecords 保证「有配置 ⇔ 有修订」：
// 半截写入（有配置没修订、有修订没配置、非法 JSON）一律拒绝，且不留下任何行。
func TestNodeConfigWritesRejectInconsistentRecords(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, err := s.CreateSubscription(ctx, Subscription{Name: "s", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	cases := []struct {
		name   string
		record NodeRecord
		want   string
	}{
		{
			name: "有配置但缺修订标识",
			record: NodeRecord{Name: "A", Protocol: "hysteria2", Host: "a.example.com", Port: 443,
				Fingerprint: "fp-a", RuntimeConfig: syntheticRuntimeConfigJSON("synthetic-pass-1"),
				RuntimeConfigVersion: 1},
			want: "修订",
		},
		{
			name: "有修订标识但缺配置",
			record: NodeRecord{Name: "B", Protocol: "hysteria2", Host: "b.example.com", Port: 443,
				Fingerprint: "fp-b", ConfigRevision: "v1-rev-a"},
			want: "配置",
		},
		{
			name: "配置不是合法 JSON",
			record: NodeRecord{Name: "C", Protocol: "hysteria2", Host: "c.example.com", Port: 443,
				Fingerprint: "fp-c", RuntimeConfig: []byte("{not-json"),
				RuntimeConfigVersion: 1, ConfigRevision: "v1-rev-a"},
			want: "JSON",
		},
		{
			name: "缺少配置版本",
			record: NodeRecord{Name: "D", Protocol: "hysteria2", Host: "d.example.com", Port: 443,
				Fingerprint: "fp-d", RuntimeConfig: syntheticRuntimeConfigJSON("synthetic-pass-1"),
				ConfigRevision: "v1-rev-a"},
			want: "版本",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := s.ReplaceNodesDetailed(ctx, sub.ID, []NodeRecord{testCase.record})
			if err == nil {
				t.Fatalf("应拒绝不一致的写入")
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("错误应说明缺失项 %q，实际 %v", testCase.want, err)
			}
			// 错误里不能回显任何参数值。
			if strings.Contains(err.Error(), "synthetic-pass") || strings.Contains(err.Error(), "not-json") {
				t.Fatalf("错误信息不应回显配置内容: %v", err)
			}
			nodes, listErr := s.ListNodes(ctx, NodeFilter{})
			if listErr != nil {
				t.Fatalf("读取节点失败: %v", listErr)
			}
			if len(nodes) != 0 {
				t.Fatalf("被拒绝的写入不能留下节点: %+v", nodes)
			}
		})
	}
}

// seedLegacyV10Database 造一个 v10 结构的库：只有 v10 之前的列，
// schema_migrations 记到 10，并带一条旧节点、一条旧订阅与一条历史任务。
func seedLegacyV10Database(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatalf("创建旧库失败: %v", err)
	}
	defer func() { _ = db.Close() }()
	stmts := []string{
		`CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, applied_at TEXT NOT NULL)`,
		`CREATE TABLE subscriptions (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			kind TEXT NOT NULL,
			url TEXT NOT NULL DEFAULT '',
			enabled INTEGER NOT NULL DEFAULT 1,
			node_count INTEGER NOT NULL DEFAULT 0,
			last_error TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			last_refreshed_at TEXT,
			update_cron TEXT NOT NULL DEFAULT '',
			next_update_at TEXT,
			auto_check INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE nodes (
			id TEXT PRIMARY KEY,
			subscription_id TEXT NOT NULL REFERENCES subscriptions(id) ON DELETE CASCADE,
			name TEXT NOT NULL,
			protocol TEXT NOT NULL,
			host TEXT NOT NULL,
			port INTEGER NOT NULL,
			transport TEXT NOT NULL DEFAULT '',
			tls INTEGER NOT NULL DEFAULT 0,
			credential TEXT NOT NULL DEFAULT '',
			fingerprint TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE (subscription_id, fingerprint)
		)`,
		`CREATE TABLE check_runs (
			id TEXT PRIMARY KEY,
			status TEXT NOT NULL,
			created_at TEXT NOT NULL,
			payload TEXT NOT NULL
		)`,
		`INSERT INTO schema_migrations (version, applied_at) VALUES
			(1, '2026-01-01T00:00:00Z'), (2, '2026-01-01T00:00:00Z'), (3, '2026-01-01T00:00:00Z'),
			(4, '2026-01-01T00:00:00Z'), (5, '2026-01-01T00:00:00Z'), (6, '2026-01-01T00:00:00Z'),
			(7, '2026-01-01T00:00:00Z'), (8, '2026-01-01T00:00:00Z'), (9, '2026-01-01T00:00:00Z'),
			(10, '2026-01-01T00:00:00Z')`,
		`INSERT INTO subscriptions (id, name, kind, url, enabled, node_count, last_error, created_at, updated_at)
			VALUES ('sub_legacy', '旧订阅', 'paste', '', 1, 1, '', '2026-01-02T00:00:00Z', '2026-01-02T00:00:00Z')`,
		`INSERT INTO nodes (id, subscription_id, name, protocol, host, port, transport, tls, credential, fingerprint, created_at, updated_at)
			VALUES ('node_legacy', 'sub_legacy', '旧-VLESS', 'vless', 'legacy.example.com', 443, 'tcp', 1,
				'synthetic-uuid-legacy', 'fp-legacy', '2026-01-02T00:00:00Z', '2026-01-02T00:00:00Z')`,
		`INSERT INTO check_runs (id, status, created_at, payload)
			VALUES ('run_legacy', 'done', '2026-01-02T01:00:00Z',
				'{"id":"run_legacy","status":"done","createdAt":"2026-01-02T01:00:00Z","total":1,"completed":1,"results":[{"nodeId":"node_legacy","nodeName":"旧-VLESS","protocol":"vless","status":"unknown","durationMs":12}]}')`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("初始化旧库失败: %v\n%s", err, stmt)
		}
	}
}
