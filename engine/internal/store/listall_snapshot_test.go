package store

import (
	"context"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// 设置调度与备份专项 attempt2/rework1（监督方独立复现 P1）：
// ListAllNodes 的 offset 分页若各查各的，两页之间发生删除/插入会让 offset 整体
// 错位——结果包含幽灵行、遗漏快照时刻已存在的节点。备份与全节点调度都消费这条
// 路径。修复后整个翻页跑在单个读事务（WAL 一致性快照）里：页间并发写不影响
// 本次结果集——快照时刻存在的节点一个不漏、一条不重，页间新增的节点不出现。
//
// 测试钩子 listAllNodesPageGap 只在两页之间触发一次；钩子里用**第二个 Store
// 连接**写库（WAL 下读快照不阻塞写），模拟的是真实并发修改而不是测试特判。
func TestListAllNodesSnapshotConsistentUnderMidPaginationWrites(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	// 301 个 a-前缀（排在前面）+ 300 个 z-前缀（排在后面）= 601 个节点，
	// 跨越 500 的页边界：第一页 500 条，第二页 101 条。
	seed := func(subID, prefix string, count, portBase int) {
		t.Helper()
		if _, err := st.CreateSubscription(ctx, Subscription{Name: prefix, Kind: "paste", Enabled: true}); err != nil {
			t.Fatalf("创建订阅失败: %v", err)
		}
		records := make([]NodeRecord, 0, count)
		for i := 0; i < count; i++ {
			records = append(records, NodeRecord{
				Name:        fmt.Sprintf("%s-%03d", prefix, i),
				Protocol:    "ss",
				Host:        "127.0.0.1",
				Port:        portBase + i,
				Credential:  "aes-256-gcm:snap-pass",
				Fingerprint: fmt.Sprintf("fp-%s-%03d", prefix, i),
			})
		}
		if _, _, err := st.ReplaceNodes(ctx, subID, records); err != nil {
			t.Fatalf("写入节点失败: %v", err)
		}
	}
	subs, err := st.ListSubscriptions(ctx)
	if err != nil || len(subs) != 0 {
		t.Fatalf("初始库应无订阅: %v (%d)", err, len(subs))
	}
	early, err := st.CreateSubscription(ctx, Subscription{Name: "a-订阅", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	late, err := st.CreateSubscription(ctx, Subscription{Name: "z-订阅", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	seed(early.ID, "a-节点", 301, 21000)
	seed(late.ID, "z-节点", 300, 22000)

	before, err := st.ListAllNodes(ctx)
	if err != nil {
		t.Fatalf("全量读取失败: %v", err)
	}
	if len(before) != 601 {
		t.Fatalf("修改前应读到 601 个节点，实际 %d", len(before))
	}

	// 第二个 Store 连接：页间真实并发写——删掉整个 z-订阅（级联删 300 个 z 节点，
	// 它们在快照里都存在），再插入 2 个会参与排序的 aa-新增节点。
	writer, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开并发写连接失败: %v", err)
	}
	t.Cleanup(func() { _ = writer.Close() })

	var fired atomic.Bool
	defer func() { listAllNodesPageGap = nil }()
	listAllNodesPageGap = func() {
		if !fired.CompareAndSwap(false, true) {
			return
		}
		if err := writer.DeleteSubscription(ctx, late.ID); err != nil {
			t.Errorf("页间删除订阅失败: %v", err)
			return
		}
		if _, _, err := writer.ReplaceNodes(ctx, early.ID, []NodeRecord{
			{Name: "aa-新增-1", Protocol: "ss", Host: "127.0.0.1", Port: 23001, Credential: "aes-256-gcm:new", Fingerprint: "fp-aa-1"},
			{Name: "aa-新增-2", Protocol: "ss", Host: "127.0.0.1", Port: 23002, Credential: "aes-256-gcm:new", Fingerprint: "fp-aa-2"},
		}); err != nil {
			t.Errorf("页间插入节点失败: %v", err)
		}
	}

	after, err := st.ListAllNodes(ctx)
	if err != nil {
		t.Fatalf("并发修改下的全量读取失败: %v", err)
	}

	// 快照一致性断言：恰好 601 条快照时刻的节点，一条不重、一条不漏；
	// 页间新增的节点不出现（它们在快照之后才存在）。
	seen := make(map[string]int, len(after))
	for _, node := range after {
		seen[node.Name]++
	}
	if len(after) != 601 {
		t.Fatalf("快照应恰好返回 601 个节点（页间并发写不得增减），实际 %d", len(after))
	}
	for i := 0; i < 301; i++ {
		name := fmt.Sprintf("a-节点-%03d", i)
		if seen[name] != 1 {
			t.Fatalf("快照时刻存在的 %q 应恰好出现 1 次，实际 %d", name, seen[name])
		}
	}
	for i := 0; i < 300; i++ {
		name := fmt.Sprintf("z-节点-%03d", i)
		// z 节点在快照之后才被删除：一致性快照必须原样包含它们（一条不漏）。
		if seen[name] != 1 {
			t.Fatalf("快照时刻存在的 %q 应恰好出现 1 次（页间删除不得造成遗漏/重复），实际 %d", name, seen[name])
		}
	}
	for _, name := range []string{"aa-新增-1", "aa-新增-2"} {
		if seen[name] != 0 {
			t.Fatalf("页间新增的 %q 不得出现在快照结果里", name)
		}
	}
	// 页间钩子必须真的触发过（至少翻过一次页），否则本测试没有覆盖到目标路径。
	if !fired.Load() {
		t.Fatal("分页钩子未触发：测试数据未跨页，回归失效")
	}
}

func TestBackupSnapshotConsistentDuringRestore(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	writer, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开并发写连接失败: %v", err)
	}
	t.Cleanup(func() { _ = writer.Close() })

	oldPlan := RestorePlan{
		SettingsKey: "snapshot-test",
		SettingsDoc: "old",
		Schedules: []Schedule{{
			Name:       "old",
			Cron:       "0 9 * * *",
			CheckItems: []string{ItemAI},
			NextRunAt:  time.Now().Add(time.Hour),
		}},
	}
	if _, err := writer.ApplyRestore(ctx, oldPlan); err != nil {
		t.Fatalf("初始 ApplyRestore 失败: %v", err)
	}

	reader, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开备份快照连接失败: %v", err)
	}
	t.Cleanup(func() { _ = reader.Close() })

	err = reader.WithBackupSnapshot(ctx, func(view BackupReader) error {
		doc, err := view.GetSetting(ctx, "snapshot-test")
		if err != nil {
			return fmt.Errorf("快照内 GetSetting 失败: %w", err)
		}
		if doc != "old" {
			return fmt.Errorf("快照应读到 old，实际 %q", doc)
		}

		newPlan := RestorePlan{
			SettingsKey: "snapshot-test",
			SettingsDoc: "new",
			Schedules:   []Schedule{{Name: "new", Cron: "0 10 * * *", CheckItems: []string{ItemAI}}},
		}
		if _, err := writer.ApplyRestore(ctx, newPlan); err != nil {
			return fmt.Errorf("快照期间 ApplyRestore 失败: %w", err)
		}

		doc2, err := view.GetSetting(ctx, "snapshot-test")
		if err != nil {
			return fmt.Errorf("快照内复读 GetSetting 失败: %w", err)
		}
		if doc2 != "old" {
			return fmt.Errorf("并发恢复后快照仍应读到 old，实际 %q", doc2)
		}
		schedules, err := view.ListSchedules(ctx)
		if err != nil {
			return fmt.Errorf("快照内 ListSchedules 失败: %w", err)
		}
		if len(schedules) != 1 || schedules[0].Name != "old" {
			return fmt.Errorf("并发恢复后快照应只见 old 计划，实际 %+v", schedules)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WithBackupSnapshot 回调失败: %v", err)
	}

	doc, err := reader.GetSetting(ctx, "snapshot-test")
	if err != nil {
		t.Fatalf("恢复后 GetSetting 失败: %v", err)
	}
	if doc != "new" {
		t.Fatalf("回调结束后应读到 new，实际 %q", doc)
	}
	schedules, err := reader.ListSchedules(ctx)
	if err != nil {
		t.Fatalf("恢复后 ListSchedules 失败: %v", err)
	}
	if len(schedules) != 1 || schedules[0].Name != "new" {
		t.Fatalf("回调结束后应只见 new 计划，实际 %+v", schedules)
	}
}
