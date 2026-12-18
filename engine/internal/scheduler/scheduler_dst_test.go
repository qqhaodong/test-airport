package scheduler

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"ipcheck/engine/internal/store"
)

// 调度器按「系统时区」（SetClock 注入 Location）推进下次执行时间。
// 2026-03-08 纽约 02:00→03:00，02:30 不存在：这一天的触发整次跳过，
// 落库的 next_run_at 必须是次日 02:30，且不能把它算成一次「错过的触发」。
func TestAdvanceSkipsDSTGapInSystemTimezone(t *testing.T) {
	st := openSchedulerStore(t, filepath.Join(t.TempDir(), "ipcheck.db"))
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	loc := mustLocation(t, "America/New_York")
	scheduled := time.Date(2026, 3, 7, 2, 30, 0, 0, loc)
	now := time.Date(2026, 3, 8, 0, 30, 0, 0, loc)
	testClock := &clock{at: now}

	item, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "跳时任务", Enabled: true, Cron: "30 2 * * *",
		CheckItems: []string{store.ItemAI}, Scope: store.ScopeAllNodes,
		NextRunAt: scheduled,
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	started := 0
	service := New(st, func(_ context.Context, _ Job) (string, error) {
		started++
		return "run_dst", nil
	})
	service.SetClock(testClock.now, 0, loc)

	if _, err := service.Tick(ctx); err != nil {
		t.Fatalf("Tick 失败: %v", err)
	}
	stored, err := st.GetSchedule(ctx, item.ID)
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	want := time.Date(2026, 3, 9, 2, 30, 0, 0, loc)
	if !stored.NextRunAt.Equal(want) {
		t.Fatalf("跳时后下次执行应为 %s，实际 %s", want, stored.NextRunAt)
	}
	local := stored.NextRunAt.In(loc)
	if local.Hour() != 2 || local.Minute() != 30 {
		t.Fatalf("返回时间必须匹配表达式 02:30，实际 %02d:%02d", local.Hour(), local.Minute())
	}
	if started != 1 {
		t.Fatalf("只有 3/7 那次到期触发一次，实际启动 %d 次", started)
	}
	if stored.MisfireMerged != 0 {
		t.Fatalf("不存在的时刻不算错过触发，实际合并数 %d", stored.MisfireMerged)
	}
}

// 2026-11-01 纽约 01:30 出现两次：调度器固定取第一次（EDT），
// 且回拨之后的下一次是次日，不会把同一个墙上时间再跑一遍。
func TestAdvanceUsesFirstOccurrenceInRepeatedHour(t *testing.T) {
	st := openSchedulerStore(t, filepath.Join(t.TempDir(), "ipcheck.db"))
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	loc := mustLocation(t, "America/New_York")
	scheduled := time.Date(2026, 10, 31, 1, 30, 0, 0, loc)
	testClock := &clock{at: time.Date(2026, 11, 1, 0, 30, 0, 0, loc)}

	item, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "重复小时任务", Enabled: true, Cron: "30 1 * * *",
		CheckItems: []string{store.ItemAI}, Scope: store.ScopeAllNodes,
		NextRunAt: scheduled,
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	started := 0
	service := New(st, func(_ context.Context, _ Job) (string, error) {
		started++
		return "run_dst", nil
	})
	service.SetClock(testClock.now, 0, loc)

	if _, err := service.Tick(ctx); err != nil {
		t.Fatalf("首次 Tick 失败: %v", err)
	}
	stored, err := st.GetSchedule(ctx, item.ID)
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	local := stored.NextRunAt.In(loc)
	if local.Year() != 2026 || local.Month() != time.November || local.Day() != 1 ||
		local.Hour() != 1 || local.Minute() != 30 {
		t.Fatalf("重复小时应落在 11-01 01:30，实际 %s", local.Format(time.RFC3339))
	}
	// 落库的是 UTC RFC3339 文本，读回来默认 UTC；偏移必须在系统时区内读。
	_, offset := local.Zone()
	if offset != -4*3600 {
		t.Fatalf("重复小时应固定取第一次（EDT, UTC-04:00），实际 offset=%d（%s）",
			offset, local.Format(time.RFC3339))
	}
	if started != 1 {
		t.Fatalf("重复小时第一次只应触发一次，实际 %d 次", started)
	}

	// 时钟走到回拨完成之后（第二次 01:30 已过去），下一次必须是次日 01:30。
	testClock.at = time.Date(2026, 11, 1, 2, 0, 0, 0, loc)
	if _, err := service.Tick(ctx); err != nil {
		t.Fatalf("回拨后 Tick 失败: %v", err)
	}
	after, err := st.GetSchedule(ctx, item.ID)
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	want := time.Date(2026, 11, 2, 1, 30, 0, 0, loc)
	if !after.NextRunAt.Equal(want) {
		t.Fatalf("回拨后应为 %s，实际 %s", want, after.NextRunAt)
	}
	if started != 2 {
		t.Fatalf("重复小时不应额外触发第三次，实际启动 %d 次", started)
	}
}
