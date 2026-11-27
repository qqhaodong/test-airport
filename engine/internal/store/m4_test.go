package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestThresholdsRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	if _, err := s.GetThresholds(ctx); !errors.Is(err, ErrSettingNotFound) {
		t.Fatalf("未写入时应返回 ErrSettingNotFound，实际 %v", err)
	}
	want := Thresholds{AIMinAvailable: 3, AITotal: 3, MaxLatencyMS: 150, MinPurity: 80, MinSpeedMbps: 5}
	if err := s.SetThresholds(ctx, want); err != nil {
		t.Fatalf("写入门槛失败: %v", err)
	}
	got, err := s.GetThresholds(ctx)
	if err != nil {
		t.Fatalf("读取门槛失败: %v", err)
	}
	if got != want {
		t.Fatalf("门槛往返不一致: got %+v want %+v", got, want)
	}
	// 全局唯一一份：再写一次是覆盖，不是追加。
	want.MinPurity = 60
	if err := s.SetThresholds(ctx, want); err != nil {
		t.Fatalf("覆盖门槛失败: %v", err)
	}
	if got, _ := s.GetThresholds(ctx); got.MinPurity != 60 {
		t.Fatalf("门槛应被覆盖，实际 %+v", got)
	}
}

func TestThresholdsRejectOutOfRange(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	cases := []Thresholds{
		{AIMinAvailable: 4, AITotal: 3, MaxLatencyMS: 300, MinPurity: 70, MinSpeedMbps: 2},
		{AIMinAvailable: 2, AITotal: 0, MaxLatencyMS: 300, MinPurity: 70, MinSpeedMbps: 2},
		{AIMinAvailable: 2, AITotal: 3, MaxLatencyMS: 0, MinPurity: 70, MinSpeedMbps: 2},
		{AIMinAvailable: 2, AITotal: 3, MaxLatencyMS: 300, MinPurity: 101, MinSpeedMbps: 2},
		{AIMinAvailable: 2, AITotal: 3, MaxLatencyMS: 300, MinPurity: 70, MinSpeedMbps: -1},
	}
	for index, thresholds := range cases {
		if err := s.SetThresholds(ctx, thresholds); err == nil {
			t.Fatalf("第 %d 组越界门槛必须被拒绝: %+v", index, thresholds)
		}
	}
}

func TestExportRecords(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	created, err := s.CreateExportRecord(ctx, ExportRecord{
		Template: "minimal", NodeCount: 2, CredentialMode: "placeholder",
		FileName: "ipcheck-20261105-1620.yaml", NodeIDs: []string{"n1", "n2"},
	})
	if err != nil {
		t.Fatalf("写入导出记录失败: %v", err)
	}
	if created.ID == "" {
		t.Fatal("导出记录必须有 ID")
	}
	list, err := s.ListExportRecords(ctx, 10)
	if err != nil {
		t.Fatalf("读取导出历史失败: %v", err)
	}
	if len(list) != 1 || list[0].FileName != created.FileName || len(list[0].NodeIDs) != 2 {
		t.Fatalf("导出历史内容不对: %+v", list)
	}
	got, err := s.GetExportRecord(ctx, created.ID)
	if err != nil {
		t.Fatalf("读取单条记录失败: %v", err)
	}
	if got.CredentialMode != "placeholder" || got.NodeCount != 2 {
		t.Fatalf("记录字段丢失: %+v", got)
	}
	if _, err := s.GetExportRecord(ctx, "exp_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在的记录应返回 ErrNotFound，实际 %v", err)
	}
}

func TestPullRecordsPruneOlderThan30Days(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	old := time.Now().Add(-40 * 24 * time.Hour)
	if err := s.AddPullRecord(ctx, PullRecord{At: old, Client: "old", IP: "127.0.0.1", Template: "minimal", Status: 200}); err != nil {
		t.Fatalf("写入旧记录失败: %v", err)
	}
	if err := s.AddPullRecord(ctx, PullRecord{At: time.Now(), Client: "new", IP: "127.0.0.1", Template: "minimal", Status: 401, Note: "令牌失效"}); err != nil {
		t.Fatalf("写入新记录失败: %v", err)
	}
	list, err := s.ListPullRecords(ctx, 10)
	if err != nil {
		t.Fatalf("读取拉取记录失败: %v", err)
	}
	if len(list) != 1 || list[0].Client != "new" {
		t.Fatalf("30 天前的记录必须被淘汰: %+v", list)
	}
	if list[0].Status != 401 || list[0].Note != "令牌失效" {
		t.Fatalf("失败拉取记录也要保留状态与备注: %+v", list[0])
	}
}

func TestNodesForExportKeepsOrderAndCredential(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, err := s.CreateSubscription(ctx, Subscription{Name: "测试", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if _, _, err := s.ReplaceNodes(ctx, sub.ID, []NodeRecord{
		{Name: "A", Protocol: "ss", Host: "a.example.com", Port: 1, Credential: "aes-256-gcm:pass-a", Fingerprint: "fp-a"},
		{Name: "B", Protocol: "trojan", Host: "b.example.com", Port: 2, TLS: true, Credential: "pass-b", Fingerprint: "fp-b"},
	}); err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}
	stored, err := s.ListNodes(ctx, NodeFilter{Limit: 10})
	if err != nil || len(stored) != 2 {
		t.Fatalf("读取节点失败: %v (%d)", err, len(stored))
	}
	first, second := stored[0], stored[1]
	nodes, err := s.NodesForExport(ctx, []string{second.ID, first.ID})
	if err != nil {
		t.Fatalf("读取导出节点失败: %v", err)
	}
	if len(nodes) != 2 || nodes[0].ID != second.ID || nodes[1].ID != first.ID {
		t.Fatalf("必须保持调用方给的顺序: %+v", nodes)
	}
	firstSecret, _ := s.NodeSecret(ctx, first.ID)
	secondSecret, _ := s.NodeSecret(ctx, second.ID)
	if nodes[0].Credential != secondSecret || nodes[1].Credential != firstSecret || secondSecret != "pass-b" {
		t.Fatalf("导出必须能拿到凭据（只用于生成配置）: %+v", nodes)
	}
	if _, err := s.NodesForExport(ctx, []string{first.ID, "node_missing"}); err == nil {
		t.Fatal("节点缺失必须报错，不能静默少导出")
	}
}

// 表23（Qoder v4 第3项）：关闭「按综合分排序」时，导出顺序必须等于
// 节点管理列表顺序，而不是调用方传入的勾选顺序——否则用户看到的列表
// 与导出文件里的 proxies 顺序对不上。
func TestNodesForExportCatalogOrderMatchesNodeList(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, err := s.CreateSubscription(ctx, Subscription{Name: "顺序", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if _, _, err := s.ReplaceNodes(ctx, sub.ID, []NodeRecord{
		{Name: "A-先入库", Protocol: "ss", Host: "a.example.com", Port: 1, Credential: "aes-256-gcm:pass-a", Fingerprint: "fp-a"},
		{Name: "B-后入库", Protocol: "trojan", Host: "b.example.com", Port: 2, TLS: true, Credential: "pass-b", Fingerprint: "fp-b"},
		{Name: "C-最后", Protocol: "vmess", Host: "c.example.com", Port: 3, Credential: "uuid-c", Fingerprint: "fp-c"},
	}); err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}
	listed, err := s.ListNodes(ctx, NodeFilter{Limit: 10})
	if err != nil || len(listed) != 3 {
		t.Fatalf("读取节点失败: %v (%d)", err, len(listed))
	}
	want := []string{listed[0].ID, listed[1].ID, listed[2].ID}
	// 传入顺序完全反过来：如果实现仍按输入顺序，结果会与列表顺序相反。
	reversed := []string{listed[2].ID, listed[0].ID, listed[1].ID}
	got, err := s.NodesForExportCatalogOrder(ctx, reversed)
	if err != nil {
		t.Fatalf("按节点管理顺序取导出节点失败: %v", err)
	}
	gotIDs := make([]string, 0, len(got))
	for _, node := range got {
		gotIDs = append(gotIDs, node.ID)
	}
	if len(gotIDs) != len(want) {
		t.Fatalf("节点数量不一致: got %v want %v", gotIDs, want)
	}
	for index := range want {
		if gotIDs[index] != want[index] {
			t.Fatalf("导出顺序必须与节点管理列表一致: got %v want %v", gotIDs, want)
		}
	}
	// 对照：不排序的接口仍然尊重调用顺序（历史重建靠它逐字回放）。
	keep, err := s.NodesForExport(ctx, reversed)
	if err != nil {
		t.Fatalf("按传入顺序取导出节点失败: %v", err)
	}
	for index, id := range reversed {
		if keep[index].ID != id {
			t.Fatalf("NodesForExport 必须保持传入顺序: got %v want %v", keep, reversed)
		}
	}
	if got[0].Credential == "" {
		t.Fatal("导出节点必须带凭据（仅用于生成本地配置）")
	}
}

// v3：自定义端口 / 排序标志 / 实际输出顺序必须落库，并且重开数据库后仍在。
// 没有这一层，「重启后历史内容一致」就无从谈起。
func TestExportRecordPersistsCustomParametersAcrossReopen(t *testing.T) {	ctx := context.Background()
	first := openTestStore(t)
	dbPath := first.Path()
	created, err := first.CreateExportRecord(ctx, ExportRecord{
		Template: "full", NodeCount: 2, CredentialMode: "placeholder",
		FileName:        "ipcheck-20261105-1731.yaml",
		NodeIDs:         []string{"n1", "n2"},
		MixedPort:       17890,
		SortByScore:     false,
		ResolvedNodeIDs: []string{"n2", "n1"},
	})
	if err != nil {
		t.Fatalf("写入导出记录失败: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}

	second, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开数据库失败: %v", err)
	}
	defer func() { _ = second.Close() }()
	got, err := second.GetExportRecord(ctx, created.ID)
	if err != nil {
		t.Fatalf("重开后读取导出记录失败: %v", err)
	}
	if got.MixedPort != 17890 || got.SortByScore {
		t.Fatalf("自定义端口/排序标志没有持久化: %+v", got)
	}
	if len(got.ResolvedNodeIDs) != 2 || got.ResolvedNodeIDs[0] != "n2" || got.ResolvedNodeIDs[1] != "n1" {
		t.Fatalf("实际输出顺序没有持久化: %+v", got.ResolvedNodeIDs)
	}
	if len(got.NodeIDs) != 2 || got.NodeIDs[0] != "n1" {
		t.Fatalf("用户选择顺序不应被覆盖: %+v", got.NodeIDs)
	}
	list, err := second.ListExportRecords(ctx, 10)
	if err != nil || len(list) != 1 || list[0].MixedPort != 17890 || len(list[0].ResolvedNodeIDs) != 2 {
		t.Fatalf("导出历史列表也要带出当时口径: %+v (%v)", list, err)
	}
}

// v2 老记录没有新列，迁移后的默认值必须回落成文档写明的老口径，
// 不能凭空捏造一个「当时用过的」端口或顺序。
func TestLegacyExportRecordFallsBackToDocumentedDefaults(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO export_records (id, created_at, template, node_count, credential_mode, file_name, validated_at, node_ids)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		"exp_legacy", time.Now().UTC().Format(time.RFC3339Nano), "minimal", 1,
		"placeholder", "ipcheck-20261105-1600.yaml", time.Now().UTC().Format(time.RFC3339Nano), `["n1"]`)
	if err != nil {
		t.Fatalf("模拟 v2 老记录失败: %v", err)
	}
	got, err := s.GetExportRecord(ctx, "exp_legacy")
	if err != nil {
		t.Fatalf("读取老记录失败: %v", err)
	}
	if got.MixedPort != 7890 || !got.SortByScore || len(got.ResolvedNodeIDs) != 0 {
		t.Fatalf("老记录应回落到 7890 / 按综合分 / 无固化顺序，实际 %+v", got)
	}
}
