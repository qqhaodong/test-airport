package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func openRestoreStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

// 恢复必须是单事务：中途失败连已经写好的设置一起回滚（v1 审查问题 3）。
//
// 用「两条任务同一个 id」制造真实的约束冲突（第二句 INSERT 撞主键），
// 而不是 mock 一个假错误——失败点是数据库自己抛出来的。
func TestApplyRestoreRollsBackEverythingOnFailure(t *testing.T) {
	ctx := context.Background()
	st := openRestoreStore(t)

	// 先存一份「原样」的设置与一条旧任务。
	if err := st.SetSetting(ctx, "settings.app", `{"version":1,"settings":{"run":{"nodeConcurrency":3}}}`); err != nil {
		t.Fatalf("写入原设置失败: %v", err)
	}
	if _, err := st.CreateSchedule(ctx, Schedule{
		Name: "旧任务", Enabled: true, Cron: "0 9 * * *",
		CheckItems: []string{ItemAI}, NextRunAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("写入旧任务失败: %v", err)
	}

	nextAt := time.Now().Add(2 * time.Hour)
	_, err := st.ApplyRestore(ctx, RestorePlan{
		SettingsKey: "settings.app",
		SettingsDoc: `{"version":1,"settings":{"run":{"nodeConcurrency":9}}}`,
		Thresholds:  &Thresholds{AITotal: 2, AIMinAvailable: 2, MaxLatencyMS: 300, MinPurity: 70, MinSpeedMbps: 2},
		Schedules: []Schedule{
			{ID: "dup", Name: "任务一", Enabled: true, Cron: "0 9 * * *", CheckItems: []string{ItemAI}, NextRunAt: nextAt},
			{ID: "dup", Name: "任务二", Enabled: true, Cron: "0 10 * * *", CheckItems: []string{ItemAI}, NextRunAt: nextAt},
		},
	})
	if err == nil {
		t.Fatal("同一 id 的两条任务应触发主键冲突，恢复必须失败")
	}
	if !strings.Contains(err.Error(), "恢复定时任务失败") {
		t.Fatalf("错误应说明失败在任务写入阶段，实际 %v", err)
	}

	// 设置没被改：新文档里的 nodeConcurrency=9 不应该留下来。
	raw, err := st.GetSetting(ctx, "settings.app")
	if err != nil {
		t.Fatalf("读取设置失败: %v", err)
	}
	if strings.Contains(raw, `"nodeConcurrency":9`) {
		t.Fatalf("失败后设置被写了一半（回滚失效）: %s", raw)
	}
	if !strings.Contains(raw, `"nodeConcurrency":3`) {
		t.Fatalf("原设置应原样保留，实际 %s", raw)
	}

	// 门槛也不该被写入（原先根本没有）。
	if _, err := st.GetThresholds(ctx); err != ErrSettingNotFound {
		t.Fatalf("失败后不应留下门槛记录，实际 %v", err)
	}

	// 旧任务还在，且没有出现「任务一」。
	items, err := st.ListSchedules(ctx)
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if len(items) != 1 || items[0].Name != "旧任务" {
		t.Fatalf("失败后任务应保持原样，实际 %+v", items)
	}
}

// 成功路径：设置、门槛、任务在同一个事务里替换。
func TestApplyRestoreReplacesSettingsThresholdsAndSchedules(t *testing.T) {
	ctx := context.Background()
	st := openRestoreStore(t)
	if _, err := st.CreateSchedule(ctx, Schedule{
		Name: "旧任务", Enabled: true, Cron: "0 9 * * *",
		CheckItems: []string{ItemAI}, NextRunAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("写入旧任务失败: %v", err)
	}

	nextAt := time.Now().Add(3 * time.Hour)
	replaced, err := st.ApplyRestore(ctx, RestorePlan{
		SettingsKey: "settings.app",
		SettingsDoc: `{"version":1,"settings":{"run":{"nodeConcurrency":6}}}`,
		Thresholds:  &Thresholds{AITotal: 3, AIMinAvailable: 2, MaxLatencyMS: 250, MinPurity: 80, MinSpeedMbps: 5},
		Schedules: []Schedule{
			{Name: "任务一", Enabled: true, Cron: "0 9 * * *", CheckItems: []string{ItemAI}, NextRunAt: nextAt},
			{Name: "任务二", Enabled: false, Cron: "0 10 * * 1", CheckItems: []string{ItemStreaming}, Scope: ScopeAIAvailable, NextRunAt: nextAt},
		},
	})
	if err != nil {
		t.Fatalf("恢复失败: %v", err)
	}
	if replaced != 1 {
		t.Fatalf("应报告替换了 1 条旧任务，实际 %d", replaced)
	}
	if raw, _ := st.GetSetting(ctx, "settings.app"); !strings.Contains(raw, `"nodeConcurrency":6`) {
		t.Fatalf("设置应更新，实际 %s", raw)
	}
	thresholds, err := st.GetThresholds(ctx)
	if err != nil {
		t.Fatalf("门槛应写入，实际 %v", err)
	}
	if thresholds.MinPurity != 80 || thresholds.AITotal != 3 {
		t.Fatalf("门槛内容不符: %+v", thresholds)
	}
	items, err := st.ListSchedules(ctx)
	if err != nil || len(items) != 2 {
		t.Fatalf("应恢复 2 条任务，实际 %d（%v）", len(items), err)
	}
	for _, item := range items {
		if item.Name == "旧任务" {
			t.Fatal("恢复必须替换旧任务")
		}
		if item.PendingAt != nil {
			t.Fatalf("恢复出来的任务不应带欠执行状态: %+v", item)
		}
	}
}
