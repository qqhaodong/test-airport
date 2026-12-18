package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// 设置调度与备份专项 attempt2/rework1：恢复失败保护——中途写入失败必须
// 原数据完整回滚。注入点 applyRestoreScheduleHook 是**测试专用**钩子：
// 在第 index 条任务插入前触发，返回错误即模拟该次写入失败。
// 恢复范围（用户文案与备份 Excluded 同口径）：只覆盖设置、推荐门槛与定时任务；
// 节点与导出记录不在恢复范围内，本测试同时断言它们原样保留。
func TestApplyRestoreRollsBackMidWriteFailure(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	// 原始数据：设置 + 门槛 + 2 个任务 + 5 节点 + 2 导出记录。
	// 设置文档是 settings 表的一行 JSON（store 不反向依赖 settings 包，用字面文档）。
	origDoc := `{"version":1,"updatedAt":"2026-01-01T00:00:00Z","settings":{"run":{"mihomoPath":"/opt/homebrew/bin/mihomo","testPort":17890,"listenPortStart":20001,"nodeConcurrency":12,"connectTimeout":5,"requestTimeout":8},"endpoints":{"google":"https://www.gstatic.com/generate_204"},"scoring":{"aiMax":50,"latencyMax":20,"purityMax":20,"speedMax":10},"data":{"ipCacheDays":7,"torListHours":24},"security":{"lanAccess":false}}}`
	origThresholds := Thresholds{AIMinAvailable: 2, AITotal: 3, MaxLatencyMS: 150, MinPurity: 80, MinSpeedMbps: 5}

	if _, err := st.ApplyRestore(ctx, RestorePlan{SettingsKey: "settings.app", SettingsDoc: origDoc}); err != nil {
		t.Fatalf("写入原始设置失败: %v", err)
	}
	if err := st.SetThresholds(ctx, origThresholds); err != nil {
		t.Fatalf("保存原始门槛失败: %v", err)
	}
	sub, err := st.CreateSubscription(ctx, Subscription{Name: "原始订阅", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	records := make([]NodeRecord, 0, 5)
	for i := 0; i < 5; i++ {
		records = append(records, NodeRecord{
			Name: fmt.Sprintf("原始节点-%d", i), Protocol: "ss", Host: "127.0.0.1",
			Port: 24000 + i, Credential: "aes-256-gcm:orig", Fingerprint: fmt.Sprintf("fp-orig-%d", i),
		})
	}
	if _, _, err := st.ReplaceNodes(ctx, sub.ID, records); err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := st.CreateExportRecord(ctx, ExportRecord{
			ID: fmt.Sprintf("exp-orig-%d", i), CreatedAt: time.Now().Add(time.Duration(i) * time.Millisecond),
			Template: "minimal", NodeCount: 1, CredentialMode: "placeholder",
			FileName: fmt.Sprintf("orig-%d.yaml", i), ValidatedAt: time.Now(),
		}); err != nil {
			t.Fatalf("写入导出记录失败: %v", err)
		}
	}
	// 固定时间，且刻意用「小数位长短不一」的一对：.1Z 比 .100001Z 早 1 微秒。
	// 以前两条都取 time.Now()，落库文本的字典序与时间先后偶尔相反，按列表
	// 下标断言名字会让这个回滚用例偶发失败，而回滚本身并没有丢数据。
	originalNext := []time.Time{
		time.Date(2030, 1, 2, 12, 0, 0, 100000000, time.UTC),
		time.Date(2030, 1, 2, 12, 0, 0, 100001000, time.UTC),
	}
	for i := range originalNext {
		if _, err := st.CreateSchedule(ctx, Schedule{
			Name: fmt.Sprintf("原始任务-%d", i), Enabled: true, Cron: "0 9 * * *",
			CheckItems: []string{"ai"}, Scope: ScopeAllNodes,
			NextRunAt: originalNext[i],
		}); err != nil {
			t.Fatalf("创建原始任务失败: %v", err)
		}
	}
	// 恢复前的完整快照：解析后的任务，以及不经解析的落库文本。
	before, err := st.ListSchedules(ctx)
	if err != nil || len(before) != len(originalNext) {
		t.Fatalf("读取原始任务失败: %v (%d)", err, len(before))
	}
	beforeRows := scheduleRowsForTest(t, st)

	// 恢复计划：完全不同的设置/门槛/4 个任务，写第 3 条（index=2）时注入失败。
	incomingDoc := `{"version":1,"updatedAt":"2026-01-01T00:00:00Z","settings":{"run":{"mihomoPath":"/opt/homebrew/bin/mihomo","testPort":17890,"listenPortStart":20001,"nodeConcurrency":12,"connectTimeout":5,"requestTimeout":8},"endpoints":{"google":"https://www.gstatic.com/generate_204"},"scoring":{"aiMax":60,"latencyMax":10,"purityMax":20,"speedMax":10},"data":{"ipCacheDays":7,"torListHours":24},"security":{"lanAccess":false}}}`
	planned := make([]Schedule, 0, 4)
	for i := 0; i < 4; i++ {
		planned = append(planned, Schedule{
			Name: fmt.Sprintf("备份任务-%d", i), Enabled: true, Cron: "0 10 * * *",
			CheckItems: []string{"ai", "purity"}, Scope: ScopeAllNodes,
			NextRunAt: time.Now().Add(2 * time.Hour),
		})
	}

	defer func() { applyRestoreScheduleHook = nil }()
	applyRestoreScheduleHook = func(index int) error {
		if index == 2 {
			return errors.New("注入的中途写失败")
		}
		return nil
	}
	if _, err := st.ApplyRestore(ctx, RestorePlan{
		SettingsKey: "settings.app", SettingsDoc: incomingDoc,
		Thresholds: &Thresholds{AIMinAvailable: 5, AITotal: 5, MaxLatencyMS: 100, MinPurity: 90, MinSpeedMbps: 10},
		Schedules:  planned,
	}); err == nil {
		t.Fatal("注入的中途写失败必须让恢复报错")
	}

	// 原数据完整回滚：设置、门槛、任务原样；恢复范围外的节点/导出记录也原样。
	raw, err := st.GetSetting(ctx, "settings.app")
	if err != nil || raw != origDoc {
		t.Fatalf("回滚后设置文档应保持原值: %v", err)
	}
	gotThresholds, err := st.GetThresholds(ctx)
	if err != nil || gotThresholds != origThresholds {
		t.Fatalf("回滚后门槛应保持原值: %v %+v", err, gotThresholds)
	}
	schedules, err := st.ListSchedules(ctx)
	if err != nil {
		t.Fatalf("回滚后读取任务失败: %v", err)
	}
	// 逐条身份与全部字段都要与恢复前一致：解析后的任务（含 version、创建/
	// 更新时间、欠账与上次结果）和落库文本各比一遍。比对按 ID 对齐，不依赖
	// 任何一方的列表顺序。
	assertSchedulesUnchanged(t, before, schedules)
	if afterRows := scheduleRowsForTest(t, st); !reflect.DeepEqual(afterRows, beforeRows) {
		t.Fatalf("回滚后落库文本应逐列保持原值:\n恢复前 %v\n恢复后 %v", beforeRows, afterRows)
	}
	// 时间是固定的，列表同时必须是真实时间升序。
	for i, item := range schedules {
		if item.Name != fmt.Sprintf("原始任务-%d", i) {
			t.Fatalf("回滚后任务应按真实时间升序，第 %d 个是 %q", i, item.Name)
		}
	}
	nodes, err := st.ListAllNodes(ctx)
	if err != nil || len(nodes) != 5 {
		t.Fatalf("恢复范围外的节点必须原样保留: %v (%d)", err, len(nodes))
	}
	exports, err := st.ListAllExportRecords(ctx)
	if err != nil || len(exports) != 2 {
		t.Fatalf("恢复范围外的导出记录必须原样保留: %v (%d)", err, len(exports))
	}
}

// assertSchedulesUnchanged 按 ID 把两组任务逐条对齐，比较全部字段。数量相等、
// 每一条都能在恢复前找到，就说明没有任务被增删；字段相等说明没有被改动。
func assertSchedulesUnchanged(t *testing.T, before, after []Schedule) {
	t.Helper()
	if len(after) != len(before) {
		t.Fatalf("任务数量应保持 %d，实际 %d", len(before), len(after))
	}
	index := make(map[string]Schedule, len(before))
	for _, item := range before {
		index[item.ID] = item
	}
	for _, item := range after {
		original, ok := index[item.ID]
		if !ok {
			t.Fatalf("回滚后出现恢复前没有的任务 %q", item.ID)
		}
		if !reflect.DeepEqual(item, original) {
			t.Fatalf("任务 %s 回滚后字段发生变化:\n恢复前 %+v\n恢复后 %+v", item.ID, original, item)
		}
	}
}

// scheduleRowsForTest 逐列取出落库文本，按 ID 归档；NULL 记作 "<NULL>"，与
// 空串区分。它不经解析，时间列的小数位写法也原样保留。
func scheduleRowsForTest(t *testing.T, st *Store) map[string][]string {
	t.Helper()
	rows, err := st.db.QueryContext(context.Background(), `SELECT `+scheduleColumns+` FROM schedules`)
	if err != nil {
		t.Fatalf("读取任务行失败: %v", err)
	}
	defer rows.Close()
	result := make(map[string][]string)
	for rows.Next() {
		cells := make([]sql.NullString, strings.Count(scheduleColumns, ",")+1)
		pointers := make([]any, len(cells))
		for i := range cells {
			pointers[i] = &cells[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			t.Fatalf("读取任务行失败: %v", err)
		}
		texts := make([]string, len(cells))
		for i, cell := range cells {
			if cell.Valid {
				texts[i] = cell.String
			} else {
				texts[i] = "<NULL>"
			}
		}
		if _, exists := result[cells[0].String]; exists {
			t.Fatalf("任务 ID 重复: %q", cells[0].String)
		}
		result[cells[0].String] = texts
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("读取任务行失败: %v", err)
	}
	return result
}
