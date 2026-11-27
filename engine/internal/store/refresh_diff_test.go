package store

import (
	"context"
	"testing"
)

/* ------------------------------------------------------------------ *
 * M2：刷新必须与订阅真实快照一致
 *
 * 改前 ReplaceNodes 只做 INSERT ... ON CONFLICT DO NOTHING：
 *   - 上游删掉的节点永远留在库里，继续进新检查、推荐与导出；
 *   - 同指纹节点改过的名称/端口不会更新（upsert 只做了一半）。
 * 这里钉住差集语义：新增写进去、同指纹更新且保留 id、快照里没有的删掉、
 * 计数按真实结果重算；中途失败整体回滚。
 * ------------------------------------------------------------------ */

// seedRefreshNodes 建好初始节点并返回 name → 节点 ID。
func seedRefreshNodes(t *testing.T, s *Store, subID string, records []NodeRecord) map[string]string {
	t.Helper()
	if _, _, err := s.ReplaceNodes(context.Background(), subID, records); err != nil {
		t.Fatalf("写入初始节点失败: %v", err)
	}
	ctx := context.Background()
	nodes, err := s.ListAllNodesForSubscription(ctx, subID)
	if err != nil {
		t.Fatalf("读取节点失败: %v", err)
	}
	ids := make(map[string]string, len(nodes))
	for _, node := range nodes {
		ids[node.Name] = node.ID
	}
	return ids
}

// nodesByHost 把节点按 host 建索引，便于用「订阅真实快照」的视角断言。
func nodesByHost(t *testing.T, s *Store, subID string) map[string]Node {
	t.Helper()
	nodes, err := s.ListAllNodesForSubscription(context.Background(), subID)
	if err != nil {
		t.Fatalf("读取节点失败: %v", err)
	}
	byHost := make(map[string]Node, len(nodes))
	for _, node := range nodes {
		byHost[node.Host] = node
	}
	return byHost
}

// TestReplaceNodesDropsNodesMissingFromSnapshot：快照里没有的节点必须被移除，
// 同指纹节点被更新但保留原 ID，订阅计数按真实结果重算。
func TestReplaceNodesDropsNodesMissingFromSnapshot(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, err := s.CreateSubscription(ctx, Subscription{Name: "差集", Kind: "url", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	ids := seedRefreshNodes(t, s, sub.ID, []NodeRecord{
		{Name: "A", Protocol: "ss", Host: "a.example.com", Port: 8388, Fingerprint: "fp-a", Credential: "secret-a"},
		{Name: "B", Protocol: "ss", Host: "b.example.com", Port: 8388, Fingerprint: "fp-b", Credential: "secret-b"},
		{Name: "C", Protocol: "ss", Host: "c.example.com", Port: 8388, Fingerprint: "fp-c", Credential: "secret-c"},
	})

	result, err := s.ReplaceNodesDetailed(ctx, sub.ID, []NodeRecord{
		// A 在上游被改名 / 改端口：同指纹，应更新而不是新增。
		{Name: "A 改名", Protocol: "ss", Host: "a.example.com", Port: 9001, Fingerprint: "fp-a", Credential: "secret-a"},
		// B 原样。
		{Name: "B", Protocol: "ss", Host: "b.example.com", Port: 8388, Fingerprint: "fp-b", Credential: "secret-b"},
		// D 是新节点。
		{Name: "D", Protocol: "trojan", Host: "d.example.com", Port: 443, TLS: true, Fingerprint: "fp-d", Credential: "secret-d"},
	})
	if err != nil {
		t.Fatalf("刷新写入失败: %v", err)
	}
	if result.Inserted != 1 || result.Removed != 1 || result.Duplicated != 2 {
		t.Fatalf("差集计数不对: inserted=%d duplicated=%d removed=%d",
			result.Inserted, result.Duplicated, result.Removed)
	}

	byHost := nodesByHost(t, s, sub.ID)
	if len(byHost) != 3 {
		t.Fatalf("刷新后应剩 3 个节点（A/B/D），实际 %d", len(byHost))
	}
	if _, ok := byHost["c.example.com"]; ok {
		t.Fatal("快照里没有的 c.example.com 必须被移除，仍留在库里")
	}
	updated, ok := byHost["a.example.com"]
	if !ok {
		t.Fatal("a.example.com 应保留")
	}
	if updated.ID != ids["A"] {
		t.Fatalf("同指纹节点必须复用原 ID（界面选择/历史引用都指向它），实际 %s != %s",
			updated.ID, ids["A"])
	}
	if updated.Name != "A 改名" || updated.Port != 9001 {
		t.Fatalf("同指纹节点应被更新为最新快照，实际 %+v", updated)
	}

	refreshed, err := s.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}
	if refreshed.NodeCount != 3 {
		t.Fatalf("订阅节点数应按真实的 3 条重算，实际 %d", refreshed.NodeCount)
	}
}

// TestReplaceNodesKeepsFirstOfDuplicateFingerprints：同一次快照里的重复指纹
// 只保留第一条，后面的计为重复且不覆盖已写入的字段。
func TestReplaceNodesKeepsFirstOfDuplicateFingerprints(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, err := s.CreateSubscription(ctx, Subscription{Name: "重复", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	result, err := s.ReplaceNodesDetailed(ctx, sub.ID, []NodeRecord{
		{Name: "先到", Protocol: "ss", Host: "dup.example.com", Port: 8388, Fingerprint: "fp-dup", Credential: "s1"},
		{Name: "后到", Protocol: "ss", Host: "dup.example.com", Port: 8388, Fingerprint: "fp-dup", Credential: "s1"},
	})
	if err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if result.Inserted != 1 || result.Duplicated != 1 || result.Removed != 0 {
		t.Fatalf("重复计数不对: %+v", result)
	}
	nodes, err := s.ListAllNodesForSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取节点失败: %v", err)
	}
	if len(nodes) != 1 || nodes[0].Name != "先到" {
		t.Fatalf("重复指纹应保留第一条，实际 %+v", nodes)
	}
}

// TestReplaceNodesRollsBackEverythingOnWriteFailure：中途失败必须整体回滚——
// 不能留下「新节点进去了、旧节点没删掉、名字改了一半」的部分更新。
func TestReplaceNodesRollsBackEverythingOnWriteFailure(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, err := s.CreateSubscription(ctx, Subscription{Name: "回滚", Kind: "url", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	seedRefreshNodes(t, s, sub.ID, []NodeRecord{
		{Name: "A", Protocol: "ss", Host: "a.example.com", Port: 8388, Fingerprint: "fp-a", Credential: "secret-a"},
		{Name: "B", Protocol: "ss", Host: "b.example.com", Port: 8388, Fingerprint: "fp-b", Credential: "secret-b"},
	})
	// 真实失败注入：协议为 boom 的写入在 SQLite 层直接 ABORT（不是测试桩）。
	if _, err := s.db.ExecContext(ctx, `CREATE TRIGGER fail_boom BEFORE INSERT ON nodes
		WHEN NEW.protocol = 'boom' BEGIN SELECT RAISE(ABORT, 'boom'); END`); err != nil {
		t.Fatalf("注入失败触发器失败: %v", err)
	}

	if _, _, err := s.ReplaceNodes(ctx, sub.ID, []NodeRecord{
		{Name: "A 改名", Protocol: "ss", Host: "a.example.com", Port: 9001, Fingerprint: "fp-a", Credential: "secret-a"},
		{Name: "坏节点", Protocol: "boom", Host: "x.example.com", Port: 1, Fingerprint: "fp-boom", Credential: "x"},
	}); err == nil {
		t.Fatal("写入失败必须返回错误")
	}

	byHost := nodesByHost(t, s, sub.ID)
	if len(byHost) != 2 {
		t.Fatalf("回滚后应仍是原来的 2 个节点，实际 %d", len(byHost))
	}
	if node := byHost["a.example.com"]; node.Name != "A" || node.Port != 8388 {
		t.Fatalf("回滚后不应留下改名/改端口，实际 %+v", node)
	}
	if _, ok := byHost["x.example.com"]; ok {
		t.Fatal("回滚后不应留下新节点")
	}
	unchanged, err := s.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}
	if unchanged.NodeCount != 2 {
		t.Fatalf("回滚后节点计数应保持 2，实际 %d", unchanged.NodeCount)
	}
}
