package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// orderBase 是排序用例的固定基准时刻：用例不取当前时间，结果不随运行时刻变化。
var orderBase = time.Date(2030, 1, 2, 12, 0, 0, 0, time.UTC)

// orderFixedZone 让「同一时刻、不同时区写法」也进入用例：写入统一转 UTC，
// 读取后按解析出的时刻比较，与文本形态无关。
var orderFixedZone = time.FixedZone("UTC+8", 8*60*60)

func scheduleIDs(items []Schedule) []string {
	ids := make([]string, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ID)
	}
	return ids
}

// next_run_at 落库是 RFC3339Nano 文本，小数位末尾的 0 会被去掉。时间先后与
// 文本字典序不一致（.100001Z 排在更早的 .1Z 前面，整秒的 12:00:00Z 排在
// 12:00:00.2Z 后面），所以列表必须按解析出的真实时间排。
func TestListSchedulesOrdersByActualTime(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ipcheck.db")
	first, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}

	// 期望顺序即切片顺序。小数位数各不相同，写入统一转 UTC。
	steps := []struct {
		id   string
		next time.Time
	}{
		{"sch-whole", orderBase},
		{"sch-nano", orderBase.Add(time.Nanosecond)},
		{"sch-ms", orderBase.Add(time.Millisecond)},
		{"sch-ms-1us", orderBase.Add(time.Millisecond + time.Microsecond)},
		{"sch-tenth", orderBase.Add(100 * time.Millisecond)},
		{"sch-tenth-1us", orderBase.Add(100*time.Millisecond + time.Microsecond)},
		{"sch-tenth-100us", orderBase.Add(100*time.Millisecond + 100*time.Microsecond)},
		{"sch-hundred-ten", orderBase.Add(110 * time.Millisecond)},
		{"sch-two-tenths", orderBase.Add(200 * time.Millisecond)},
		{"sch-next-second", orderBase.Add(time.Second)},
		{"sch-next-second-nano", orderBase.Add(time.Second + time.Nanosecond)},
	}
	// 创建顺序刻意既不是时间序也不是 ID 序，结果只能来自排序本身。
	for _, index := range []int{3, 9, 1, 7, 0, 10, 4, 2, 8, 6, 5} {
		step := steps[index]
		if _, err := first.CreateSchedule(ctx, Schedule{
			ID: step.id, Name: step.id, Enabled: true, Cron: "0 9 * * *",
			CheckItems: []string{ItemAI}, Scope: ScopeAllNodes, NextRunAt: step.next.In(orderFixedZone),
		}); err != nil {
			t.Fatalf("创建任务 %s 失败: %v", step.id, err)
		}
	}

	assertOrder := func(st *Store, label string) {
		t.Helper()
		for read := 0; read < 3; read++ {
			listed, err := st.ListSchedules(ctx)
			if err != nil || len(listed) != len(steps) {
				t.Fatalf("%s：应读到 %d 条任务，实际 %d（%v）", label, len(steps), len(listed), err)
			}
			for index, item := range listed {
				if item.ID != steps[index].id {
					t.Fatalf("%s：第 %d 个应为 %s，实际 %s", label, index, steps[index].id, item.ID)
				}
			}
		}
	}
	assertOrder(first, "写入后")

	if err := first.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}
	// 关库重开：排序只依赖落库的行，与进程内状态无关，既有数据库同理。
	second, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("重开数据库失败: %v", err)
	}
	defer func() { _ = second.Close() }()
	assertOrder(second, "重开后")

	due, err := second.DueSchedules(ctx, orderBase.Add(time.Hour))
	if err != nil {
		t.Fatalf("读取到点任务失败: %v", err)
	}
	if got := scheduleIDs(due); len(got) != len(steps) {
		t.Fatalf("全部到点时应返回 %d 条，实际 %v", len(steps), got)
	}
	for index, id := range scheduleIDs(due) {
		if id != steps[index].id {
			t.Fatalf("到点任务应保持真实时间序：第 %d 个应为 %s，实际 %v", index, steps[index].id, scheduleIDs(due))
		}
	}
}

// 同一时刻的任务要有确定的顺序：先按创建时间，再按 ID。ID 唯一，所以重复读取
// 不会互换位置；创建时间优先于 ID。
func TestListSchedulesSameInstantOrderIsDeterministic(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	next := orderBase.Add(100 * time.Millisecond)
	created := orderBase.Add(-time.Hour)

	// 插入顺序刻意与期望顺序无关；ID 最大/最小的行分别放在最早/最晚创建。
	rows := []struct {
		id      string
		created time.Time
	}{
		{"sch-c", created},
		{"sch-0-late", created.Add(30 * time.Minute)},
		{"sch-a", created},
		{"sch-z-early", created.Add(-time.Hour)},
		{"sch-b", created},
	}
	for _, row := range rows {
		if _, err := st.ExecForTest(ctx,
			`INSERT INTO schedules (`+scheduleColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			row.id, row.id, 1, "0 9 * * *", `["ai"]`, ScopeAllNodes, scheduleTimeText(next), nil,
			nil, nil, nil, nil, 0, scheduleTimeText(row.created), scheduleTimeText(row.created), 0); err != nil {
			t.Fatalf("插入任务 %s 失败: %v", row.id, err)
		}
	}

	want := []string{"sch-z-early", "sch-a", "sch-b", "sch-c", "sch-0-late"}
	for read := 0; read < 3; read++ {
		listed, err := st.ListSchedules(ctx)
		if err != nil {
			t.Fatalf("读取任务失败: %v", err)
		}
		if got := scheduleIDs(listed); len(got) != len(want) {
			t.Fatalf("应读到 %d 条任务，实际 %v", len(want), got)
		}
		for index, id := range scheduleIDs(listed) {
			if id != want[index] {
				t.Fatalf("同一时刻应按创建时间、ID 定序：期望 %v，实际 %v", want, scheduleIDs(listed))
			}
		}
	}
}

// 欠账出队是先进先出，欠下时间同样按真实时刻比较；停用的任务不出队。
func TestPendingSchedulesFIFOByActualTime(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	future := orderBase.Add(time.Hour)
	tenth := orderBase.Add(100 * time.Millisecond)

	rows := []struct {
		name    string
		enabled bool
		pending time.Time
	}{
		{"后欠下", true, tenth.Add(time.Microsecond)},
		{"整秒欠下", true, orderBase},
		{"先欠下", true, tenth},
		{"已停用", false, orderBase.Add(-time.Microsecond)},
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		item, err := st.CreateSchedule(ctx, Schedule{
			Name: row.name, Enabled: row.enabled, Cron: "0 9 * * *",
			CheckItems: []string{ItemAI}, Scope: ScopeAllNodes, NextRunAt: future,
		})
		if err != nil {
			t.Fatalf("创建任务失败: %v", err)
		}
		if row.enabled {
			// 启用的任务走调度器路径：AdvanceSchedule 带启用与 CAS 条件。
			guard := ScheduleGuard{ID: item.ID, NextRunAt: item.NextRunAt, Cron: item.Cron}
			applied, err := st.AdvanceSchedule(ctx, guard, item.NextRunAt, row.pending, 0)
			if err != nil || !applied {
				t.Fatalf("写入欠账失败: applied=%v err=%v", applied, err)
			}
		} else {
			// 停用的任务推进不了（AdvanceSchedule 要求启用），欠账直接落库模拟：
			// 它的欠下时间最早，如果出队没过滤停用就会插到最前面。
			if _, err := st.ExecForTest(ctx, `UPDATE schedules SET pending_run_at = ? WHERE id = ?`,
				scheduleTimeText(row.pending), item.ID); err != nil {
				t.Fatalf("写入欠账失败: %v", err)
			}
		}
		ids = append(ids, item.ID)
	}

	pending, err := st.PendingSchedules(ctx)
	if err != nil {
		t.Fatalf("读取欠账失败: %v", err)
	}
	want := []string{ids[1], ids[2], ids[0]}
	if got := scheduleIDs(pending); len(got) != len(want) {
		t.Fatalf("应只有 3 条启用的欠账，实际 %v", got)
	}
	for index, id := range scheduleIDs(pending) {
		if id != want[index] {
			t.Fatalf("欠账应按欠下时间先进先出：期望 %v，实际 %v", want, scheduleIDs(pending))
		}
	}
}

// 既有数据库里的行：文本逐字取自写入路径的落库格式（UTC + RFC3339Nano，小数位
// 去尾零），物理顺序打乱。排序按真实时间；调度器拿列表快照当 CAS 凭据去推进、
// 销账、停用，文本相等的条件更新对它们仍然成立，过期快照仍然被拒绝。
func TestLegacyScheduleRowsKeepTimeOrderAndCAS(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	legacy := []struct{ id, next, pending string }{
		{"sch-late", "2030-01-02T12:00:00.100001Z", "2030-01-02T12:00:00.100001Z"},
		{"sch-whole", "2030-01-02T12:00:00Z", "2030-01-02T12:00:00Z"},
		{"sch-early", "2030-01-02T12:00:00.1Z", "2030-01-02T12:00:00.1Z"},
	}
	for index, row := range legacy {
		created := orderBase.Add(-time.Duration(len(legacy)-index) * time.Minute)
		if _, err := st.ExecForTest(ctx,
			`INSERT INTO schedules (`+scheduleColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			row.id, row.id, 1, "0 9 * * *", `["ai"]`, ScopeAllNodes, row.next, row.pending,
			nil, nil, nil, nil, 0, scheduleTimeText(created), scheduleTimeText(created), 0); err != nil {
			t.Fatalf("插入历史行 %s 失败: %v", row.id, err)
		}
	}

	want := []string{"sch-whole", "sch-early", "sch-late"}
	listed, err := st.ListSchedules(ctx)
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if got := scheduleIDs(listed); len(got) != len(want) {
		t.Fatalf("历史行应按真实时间排序：期望 %v，实际 %v", want, got)
	}
	for index, id := range scheduleIDs(listed) {
		if id != want[index] {
			t.Fatalf("历史行应按真实时间排序：期望 %v，实际 %v", want, scheduleIDs(listed))
		}
	}
	pending, err := st.PendingSchedules(ctx)
	if err != nil {
		t.Fatalf("读取欠账失败: %v", err)
	}
	for index, id := range scheduleIDs(pending) {
		if id != want[index] {
			t.Fatalf("历史欠账应按真实时间先进先出：期望 %v，实际 %v", want, scheduleIDs(pending))
		}
	}

	// 推进：.1Z 这种去过尾零的行，凭据文本必须仍能与库里的文本相等。
	early, err := st.GetSchedule(ctx, "sch-early")
	if err != nil {
		t.Fatalf("读取历史行失败: %v", err)
	}
	guard := ScheduleGuard{ID: early.ID, NextRunAt: early.NextRunAt, Cron: early.Cron}
	next := early.NextRunAt.Add(24 * time.Hour)
	if applied, err := st.AdvanceSchedule(ctx, guard, next, *early.PendingAt, 1); err != nil || !applied {
		t.Fatalf("历史行应能按列表快照推进: applied=%v err=%v", applied, err)
	}
	var storedNext string
	if err := st.QueryRowForTest(ctx, `SELECT next_run_at FROM schedules WHERE id = ?`, early.ID).Scan(&storedNext); err != nil {
		t.Fatalf("读取落库文本失败: %v", err)
	}
	if storedNext != scheduleTimeText(next) {
		t.Fatalf("推进后落库文本应保持原格式: %s", storedNext)
	}
	// 旧快照随后必须落空：CAS 仍然是严格的文本相等，没有被排序改动放宽。
	if applied, err := st.AdvanceSchedule(ctx, guard, next.Add(time.Hour), *early.PendingAt, 1); err != nil || applied {
		t.Fatalf("过期快照应被拒绝: applied=%v err=%v", applied, err)
	}

	// 销账：凭据取自 PendingSchedules 的快照。
	pending, err = st.PendingSchedules(ctx)
	if err != nil {
		t.Fatalf("读取欠账失败: %v", err)
	}
	var drainGuard ScheduleGuard
	for _, item := range pending {
		if item.ID == early.ID {
			drainGuard = ScheduleGuard{ID: item.ID, NextRunAt: item.NextRunAt, Cron: item.Cron, PendingAt: item.PendingAt}
		}
	}
	if applied, err := st.RecordScheduleTrigger(ctx, drainGuard, orderBase.Add(time.Minute), "run-legacy", "started", ""); err != nil || !applied {
		t.Fatalf("历史欠账应能按列表快照销账: applied=%v err=%v", applied, err)
	}
	if cleared, err := st.GetSchedule(ctx, early.ID); err != nil || cleared.PendingAt != nil || cleared.LastRunID != "run-legacy" {
		t.Fatalf("销账结果不符: %+v（%v）", cleared, err)
	}

	// 停用：整秒文本（没有小数位）的行同样成立。
	whole, err := st.GetSchedule(ctx, "sch-whole")
	if err != nil {
		t.Fatalf("读取历史行失败: %v", err)
	}
	if applied, err := st.DisableBrokenSchedule(ctx, ScheduleGuard{
		ID: whole.ID, NextRunAt: whole.NextRunAt, Cron: whole.Cron,
	}, "error", "Cron 无法解析"); err != nil || !applied {
		t.Fatalf("历史行应能按列表快照停用: applied=%v err=%v", applied, err)
	}
}
