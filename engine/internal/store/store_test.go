package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ipcheck.db")
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestOpenMigratesIdempotently(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ipcheck.db")

	first, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("首次打开失败: %v", err)
	}
	if _, err := first.CreateSubscription(ctx, Subscription{Name: "a", Kind: "paste", Enabled: true}); err != nil {
		t.Fatalf("写入订阅失败: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("关闭失败: %v", err)
	}

	second, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("二次打开（迁移应幂等）失败: %v", err)
	}
	defer func() { _ = second.Close() }()

	items, err := second.ListSubscriptions(ctx)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("重开后应保留 1 条订阅，实际 %d", len(items))
	}
	var version int
	if err := second.db.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_migrations`).Scan(&version); err != nil {
		t.Fatalf("读取迁移版本失败: %v", err)
	}
	if version != 14 {
		t.Fatalf("迁移版本应为 14（…v13 订阅导入幂等键，v14 订阅刷新并发 CAS），实际 %d", version)
	}
}

func TestSubscriptionCRUD(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	created, err := s.CreateSubscription(ctx, Subscription{Name: "我的订阅", Kind: "url", URL: "https://example.com/sub", Enabled: true})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if created.ID == "" {
		t.Fatal("应生成 ID")
	}

	renamed := "改名后"
	disabled := false
	updated, err := s.UpdateSubscription(ctx, created.ID, &renamed, &disabled)
	if err != nil {
		t.Fatalf("更新失败: %v", err)
	}
	if updated.Name != renamed || updated.Enabled {
		t.Fatalf("更新未生效: %+v", updated)
	}

	if err := s.DeleteSubscription(ctx, created.ID); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	if err := s.DeleteSubscription(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("重复删除应返回 ErrNotFound，实际 %v", err)
	}
}

func TestReplaceNodesDedupesAndCounts(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, err := s.CreateSubscription(ctx, Subscription{Name: "s", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}

	records := []NodeRecord{
		{Name: "A", Protocol: "ss", Host: "a.example.com", Port: 8388, Fingerprint: "fp-a", Credential: "secret-a"},
		{Name: "A 重复", Protocol: "ss", Host: "a.example.com", Port: 8388, Fingerprint: "fp-a", Credential: "secret-a"},
		{Name: "B", Protocol: "trojan", Host: "b.example.com", Port: 443, TLS: true, Fingerprint: "fp-b", Credential: "secret-b"},
	}
	inserted, duplicated, err := s.ReplaceNodes(ctx, sub.ID, records)
	if err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}
	if inserted != 2 || duplicated != 1 {
		t.Fatalf("去重计数不正确: inserted=%d duplicated=%d", inserted, duplicated)
	}

	// 再次导入同一批：不应重复写入
	inserted, duplicated, err = s.ReplaceNodes(ctx, sub.ID, records)
	if err != nil {
		t.Fatalf("二次写入失败: %v", err)
	}
	if inserted != 0 || duplicated != 3 {
		t.Fatalf("二次导入应全部计为重复: inserted=%d duplicated=%d", inserted, duplicated)
	}

	refreshed, err := s.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}
	if refreshed.NodeCount != 2 {
		t.Fatalf("订阅节点数应为 2，实际 %d", refreshed.NodeCount)
	}
}

func TestNodesNeverExposeCredential(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, _ := s.CreateSubscription(ctx, Subscription{Name: "s", Kind: "paste", Enabled: true})
	if _, _, err := s.ReplaceNodes(ctx, sub.ID, []NodeRecord{
		{Name: "A", Protocol: "ss", Host: "a.example.com", Port: 1, Fingerprint: "fp-1", Credential: "TOP-SECRET"},
	}); err != nil {
		t.Fatalf("写入失败: %v", err)
	}

	nodes, err := s.ListNodes(ctx, NodeFilter{})
	if err != nil {
		t.Fatalf("列表失败: %v", err)
	}
	if len(nodes) != 1 || !nodes[0].HasCredential {
		t.Fatalf("应报告存在凭据: %+v", nodes)
	}
	payload, err := json.Marshal(nodes[0])
	if err != nil {
		t.Fatalf("序列化失败: %v", err)
	}
	if string(payload) == "" || containsSecret(string(payload)) {
		t.Fatalf("节点 JSON 不应包含凭据原文: %s", payload)
	}

	single, err := s.GetNode(ctx, nodes[0].ID)
	if err != nil {
		t.Fatalf("读取单节点失败: %v", err)
	}
	singlePayload, _ := json.Marshal(single)
	if containsSecret(string(singlePayload)) {
		t.Fatalf("单节点 JSON 不应包含凭据原文: %s", singlePayload)
	}
	if _, err := s.GetNode(ctx, "node_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("不存在的节点应返回 ErrNotFound，实际 %v", err)
	}
}

func containsSecret(payload string) bool {
	return len(payload) > 0 && (indexOf(payload, "TOP-SECRET") >= 0)
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}

func TestListNodesFilters(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	subA, _ := s.CreateSubscription(ctx, Subscription{Name: "A", Kind: "paste", Enabled: true})
	subB, _ := s.CreateSubscription(ctx, Subscription{Name: "B", Kind: "paste", Enabled: true})

	if _, _, err := s.ReplaceNodes(ctx, subA.ID, []NodeRecord{
		{Name: "香港 01", Protocol: "ss", Host: "hk.example.com", Port: 1, Fingerprint: "a1"},
		{Name: "日本 01", Protocol: "vmess", Host: "jp.example.com", Port: 2, Fingerprint: "a2"},
	}); err != nil {
		t.Fatalf("写入 A 失败: %v", err)
	}
	if _, _, err := s.ReplaceNodes(ctx, subB.ID, []NodeRecord{
		{Name: "美国 01", Protocol: "trojan", Host: "us.example.com", Port: 3, Fingerprint: "b1"},
	}); err != nil {
		t.Fatalf("写入 B 失败: %v", err)
	}

	all, _ := s.ListNodes(ctx, NodeFilter{})
	if len(all) != 3 {
		t.Fatalf("应列出 3 个节点，实际 %d", len(all))
	}
	byProtocol, _ := s.ListNodes(ctx, NodeFilter{Protocol: "vmess"})
	if len(byProtocol) != 1 || byProtocol[0].Name != "日本 01" {
		t.Fatalf("协议筛选不正确: %+v", byProtocol)
	}
	byQuery, _ := s.ListNodes(ctx, NodeFilter{Query: "香港"})
	if len(byQuery) != 1 {
		t.Fatalf("关键字筛选不正确: %+v", byQuery)
	}
	bySub, _ := s.ListNodes(ctx, NodeFilter{SubscriptionID: subB.ID})
	if len(bySub) != 1 || bySub[0].Name != "美国 01" {
		t.Fatalf("订阅筛选不正确: %+v", bySub)
	}
	if total, err := s.CountNodes(ctx); err != nil || total != 3 {
		t.Fatalf("节点总数不正确: %d %v", total, err)
	}
}

func TestDeleteSubscriptionCascadesNodes(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, _ := s.CreateSubscription(ctx, Subscription{Name: "s", Kind: "paste", Enabled: true})
	if _, _, err := s.ReplaceNodes(ctx, sub.ID, []NodeRecord{
		{Name: "A", Protocol: "ss", Host: "a.example.com", Port: 1, Fingerprint: "fp"},
	}); err != nil {
		t.Fatalf("写入失败: %v", err)
	}
	if err := s.DeleteSubscription(ctx, sub.ID); err != nil {
		t.Fatalf("删除订阅失败: %v", err)
	}
	if total, _ := s.CountNodes(ctx); total != 0 {
		t.Fatalf("级联删除后节点数应为 0，实际 %d", total)
	}
}

// 回归（M4 补充正确性门 rework1）：created_at 是 RFC3339Nano **文本**，
// 小数位会被裁掉尾零，于是「.1Z」与「.12Z」按文本比较时 .12Z 反而更小：
// 字典序 ≠ 时间序，列表顺序会随插入瞬间的尾零而抖动。独立验收在
// pnpm evidence:m4 观察到的节点顺序漂移（第 3 个节点被排到最后）正是这一类。
func TestListNodesOrdersByChronologicalTimeNotText(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, err := s.CreateSubscription(ctx, Subscription{Name: "s", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	if _, _, err := s.ReplaceNodes(ctx, sub.ID, []NodeRecord{
		{Name: "先插入", Protocol: "ss", Host: "a.example.com", Port: 1, Fingerprint: "fp-1"},
		{Name: "后插入", Protocol: "ss", Host: "b.example.com", Port: 2, Fingerprint: "fp-2"},
	}); err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}
	// 两行真实时间：0.1s 早于 0.12s；文本比较却是 "….12Z" < "….1Z"。
	if _, err := s.db.ExecContext(ctx,
		`UPDATE nodes SET created_at = ? WHERE port = 1`, "2026-11-05T00:00:00.1Z"); err != nil {
		t.Fatalf("改写时间戳失败: %v", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE nodes SET created_at = ? WHERE port = 2`, "2026-11-05T00:00:00.12Z"); err != nil {
		t.Fatalf("改写时间戳失败: %v", err)
	}

	nodes, err := s.ListNodes(ctx, NodeFilter{SubscriptionID: sub.ID})
	if err != nil {
		t.Fatalf("列表失败: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("节点数应为 2，实际 %d", len(nodes))
	}
	if nodes[0].Port != 1 || nodes[1].Port != 2 {
		t.Fatalf("列表必须按真实时间升序（0.1s 在 0.12s 之前），实际 %d,%d", nodes[0].Port, nodes[1].Port)
	}
}

// 审查线索验证（execution 2）：SQLite 的 julianday 只有毫秒精度，
// `.100000001Z` 与 `.100400000Z` 可能折叠成同一个值；此时若用 rowid 兜底，
// 而两行又是**反向插入**（晚时间先写、早时间后写），rowid 恰好与真实时间相反。
// 按要求用项目实际 modernc SQLite 驱动验证这一场景。
func TestListNodesOrdersSubMillisecondTimes(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, err := s.CreateSubscription(ctx, Subscription{Name: "s", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	// 反向插入：晚 0.4ms 的先写（rowid 小），早 0.4ms 的后写（rowid 大）。
	if _, _, err := s.ReplaceNodes(ctx, sub.ID, []NodeRecord{
		{Name: "late", Protocol: "ss", Host: "b.example.com", Port: 2, Fingerprint: "fp-late"},
		{Name: "early", Protocol: "ss", Host: "a.example.com", Port: 1, Fingerprint: "fp-early"},
	}); err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE nodes SET created_at = ? WHERE port = 2`, "2026-11-05T00:00:00.100400000Z"); err != nil {
		t.Fatalf("改写时间戳失败: %v", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE nodes SET created_at = ? WHERE port = 1`, "2026-11-05T00:00:00.100000001Z"); err != nil {
		t.Fatalf("改写时间戳失败: %v", err)
	}

	nodes, err := s.ListNodes(ctx, NodeFilter{SubscriptionID: sub.ID})
	if err != nil {
		t.Fatalf("列表失败: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("节点数应为 2，实际 %d", len(nodes))
	}
	// 真实时间序：.100000001Z 早于 .100400000Z，port 1 必须在前。
	if nodes[0].Port != 1 || nodes[1].Port != 2 {
		t.Fatalf("亚毫秒差必须按真实时间排序（1 在 2 前），实际 %d,%d", nodes[0].Port, nodes[1].Port)
	}
}

// 同一时间戳的既有契约：按名称升序（与旧 `ORDER BY created_at, name` 一致），
// 修正排序实现时不得改变这一行为。
func TestListNodesSameTimestampOrdersByName(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, err := s.CreateSubscription(ctx, Subscription{Name: "s", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	// 反向插入：b 先写、a 后写；同刻时应按名称 a < b 输出。
	if _, _, err := s.ReplaceNodes(ctx, sub.ID, []NodeRecord{
		{Name: "b-node", Protocol: "ss", Host: "b.example.com", Port: 2, Fingerprint: "fp-b"},
		{Name: "a-node", Protocol: "ss", Host: "a.example.com", Port: 1, Fingerprint: "fp-a"},
	}); err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE nodes SET created_at = ? WHERE subscription_id = ?`, "2026-11-05T00:00:00.5Z", sub.ID); err != nil {
		t.Fatalf("改写时间戳失败: %v", err)
	}

	nodes, err := s.ListNodes(ctx, NodeFilter{SubscriptionID: sub.ID})
	if err != nil {
		t.Fatalf("列表失败: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("节点数应为 2，实际 %d", len(nodes))
	}
	if nodes[0].Name != "a-node" || nodes[1].Name != "b-node" {
		t.Fatalf("同一时间戳必须按名称升序，实际 %s,%s", nodes[0].Name, nodes[1].Name)
	}
}

// P2 返工（attempt3）：精确排序必须发生在分页切片**之前**——「先 LIMIT(limit+offset)
// 再排序」的窗口会把边界行截掉，Go 排序无法恢复。按审查反例补 Limit=1、Offset=0/1 回归。
func TestListNodesPaginatesAfterGlobalSort(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, err := s.CreateSubscription(ctx, Subscription{Name: "s", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}

	t.Run("同刻名称序跨页", func(t *testing.T) {
		// 反向插入：b 先（rowid 小）、a 后（rowid 大）；同刻时间序 = 名称序 a,b。
		if _, _, err := s.ReplaceNodes(ctx, sub.ID, []NodeRecord{
			{Name: "b-node", Protocol: "ss", Host: "b.example.com", Port: 2, Fingerprint: "fp-b"},
			{Name: "a-node", Protocol: "ss", Host: "a.example.com", Port: 1, Fingerprint: "fp-a"},
		}); err != nil {
			t.Fatalf("写入节点失败: %v", err)
		}
		if _, err := s.db.ExecContext(ctx,
			`UPDATE nodes SET created_at = ? WHERE subscription_id = ?`, "2026-11-05T00:00:00.5Z", sub.ID); err != nil {
			t.Fatalf("改写时间戳失败: %v", err)
		}
		first, err := s.ListNodes(ctx, NodeFilter{SubscriptionID: sub.ID, Limit: 1, Offset: 0})
		if err != nil {
			t.Fatalf("第一页失败: %v", err)
		}
		if len(first) != 1 || first[0].Name != "a-node" {
			t.Fatalf("Offset=0 应返回全局序第一行 a-node，实际 %+v", first)
		}
		second, err := s.ListNodes(ctx, NodeFilter{SubscriptionID: sub.ID, Limit: 1, Offset: 1})
		if err != nil {
			t.Fatalf("第二页失败: %v", err)
		}
		if len(second) != 1 || second[0].Name != "b-node" {
			t.Fatalf("Offset=1 应返回 b-node（不得重复 a-node），实际 %+v", second)
		}
	})

	t.Run("同毫秒时间与rowid反向跨页", func(t *testing.T) {
		if _, _, err := s.ReplaceNodes(ctx, sub.ID, []NodeRecord{
			{Name: "late", Protocol: "ss", Host: "late.example.com", Port: 4, Fingerprint: "fp-late"},
			{Name: "early", Protocol: "ss", Host: "early.example.com", Port: 3, Fingerprint: "fp-early"},
		}); err != nil {
			t.Fatalf("写入节点失败: %v", err)
		}
		if _, err := s.db.ExecContext(ctx,
			`UPDATE nodes SET created_at = ? WHERE port = 4`, "2026-11-05T00:00:00.100400000Z"); err != nil {
			t.Fatalf("改写时间戳失败: %v", err)
		}
		if _, err := s.db.ExecContext(ctx,
			`UPDATE nodes SET created_at = ? WHERE port = 3`, "2026-11-05T00:00:00.100000001Z"); err != nil {
			t.Fatalf("改写时间戳失败: %v", err)
		}
		first, err := s.ListNodes(ctx, NodeFilter{SubscriptionID: sub.ID, Limit: 1, Offset: 0})
		if err != nil {
			t.Fatalf("第一页失败: %v", err)
		}
		// 全局时间序（.1 < .1004 < .5）：early → late → a-node → b-node。
		// 关键断言：反向插入的 early/late 必须按真实时间分属两页，
		// 既不重复也不遗漏（旧窗口化实现会在 Offset=0/1 都返回 late）。
		if len(first) != 1 || first[0].Port != 3 {
			t.Fatalf("Offset=0 应返回 early（port 3），实际 %+v", first)
		}
		second, err := s.ListNodes(ctx, NodeFilter{SubscriptionID: sub.ID, Limit: 1, Offset: 1})
		if err != nil {
			t.Fatalf("第二页失败: %v", err)
		}
		if len(second) != 1 || second[0].Port != 4 {
			t.Fatalf("Offset=1 应返回 late（port 4），实际 %+v", second)
		}
	})
}

// Qoder v4（第4项）：运行历史不得静默删除——超过 200 条全部保留，
// ListCheckRuns(0) 取全量、正数取前 N 条；既有数据（升级前已被裁剪的除外）不动。
func TestSaveCheckRunKeepsBeyond200(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	base := time.Now().Add(-24 * time.Hour)
	for i := 0; i < 220; i += 1 {
		job := map[string]any{"id": fmt.Sprintf("run-%03d", i), "status": "done", "createdAt": base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339Nano)}
		payload, _ := json.Marshal(job)
		created := base.Add(time.Duration(i) * time.Minute)
		if err := st.SaveCheckRun(ctx, CheckRun{ID: fmt.Sprintf("run-%03d", i), Status: "done", CreatedAt: created, Payload: payload}); err != nil {
			t.Fatalf("落库 %d 失败: %v", i, err)
		}
	}
	count, err := st.CountCheckRuns(ctx)
	if err != nil {
		t.Fatalf("计数失败: %v", err)
	}
	if count != 220 {
		t.Fatalf("220 条应全部保留，实际 %d", count)
	}
	all, err := st.ListCheckRuns(ctx, 0)
	if err != nil {
		t.Fatalf("取全量失败: %v", err)
	}
	if len(all) != 220 {
		t.Fatalf("ListCheckRuns(0) 应返回 220 条，实际 %d", len(all))
	}
	// 最老的一条（run-000）必须还在：不静默删除。
	found := false
	for _, run := range all {
		if run.ID == "run-000" {
			found = true
		}
	}
	if !found {
		t.Fatal("最老记录 run-000 被静默删除")
	}
	head, err := st.ListCheckRuns(ctx, 5)
	if err != nil {
		t.Fatalf("取前 5 条失败: %v", err)
	}
	if len(head) != 5 {
		t.Fatalf("ListCheckRuns(5) 应返回 5 条，实际 %d", len(head))
	}
}
