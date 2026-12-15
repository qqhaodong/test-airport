package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/store"
)

// clock 是可拨动的测试时钟：不 sleep，也不依赖真实时间。
type clock struct{ at time.Time }

func (c *clock) now() time.Time          { return c.at }
func (c *clock) advance(d time.Duration) { c.at = c.at.Add(d) }

func openSchedulerStore(t *testing.T, path string) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), path)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	return st
}

func mustLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("加载时区 %s 失败: %v", name, err)
	}
	return loc
}

func TestTickQueuesAndStartsDueSchedule(t *testing.T) {
	st := openSchedulerStore(t, filepath.Join(t.TempDir(), "ipcheck.db"))
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	loc := mustLocation(t, "Asia/Shanghai")
	base := time.Date(2026, 11, 5, 9, 0, 0, 0, loc)
	testClock := &clock{at: base}

	created, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "每天九点", Enabled: true, Cron: "0 9 * * *",
		CheckItems: []string{store.ItemAI}, Scope: store.ScopeAllNodes,
		NextRunAt: base,
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}

	var gotJob Job
	service := New(st, func(_ context.Context, job Job) (string, error) {
		gotJob = job
		return "run_1", nil
	})
	service.SetClock(testClock.now, 0, loc)

	results, err := service.Tick(ctx)
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	// 同一 tick 内：先排队、再出队执行。
	if len(results) != 2 || results[0].Status != StatusQueued || results[1].Status != StatusStarted {
		t.Fatalf("应先排队再执行，实际 %+v", results)
	}
	if results[1].RunID != "run_1" {
		t.Fatalf("应回传真实任务 id，实际 %q", results[1].RunID)
	}
	if gotJob.ScheduleID != created.ID || len(gotJob.CheckItems) != 1 || gotJob.Scope != store.ScopeAllNodes {
		t.Fatalf("触发口径应与任务一致，实际 %+v", gotJob)
	}

	stored, err := st.GetSchedule(ctx, created.ID)
	if err != nil {
		t.Fatalf("回读任务失败: %v", err)
	}
	if stored.LastStatus != StatusStarted || stored.LastRunID != "run_1" {
		t.Fatalf("上次结果未落库: %+v", stored)
	}
	// 09:00 的日任务跑完之后，下一次必须是**次日** 09:00（系统时区）。
	want := time.Date(2026, 11, 6, 9, 0, 0, 0, loc)
	if !stored.NextRunAt.Equal(want) {
		t.Fatalf("下次执行时间应为 %s，实际 %s", want, stored.NextRunAt)
	}
	if stored.LastRunAt == nil || !stored.LastRunAt.Equal(base) {
		t.Fatalf("上次执行时间应为 %s，实际 %v", base, stored.LastRunAt)
	}

	// 同一个时钟再扫一次：不该重复触发。
	again, err := service.Tick(ctx)
	if err != nil {
		t.Fatalf("二次扫描失败: %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("未到点不应重复触发，实际 %d 条", len(again))
	}
}

// 队列忙不是失败：任务留在队列里，下一次扫描再试（PRD「运行中的触发自动排队」）。
func TestBusyQueueKeepsTriggerPending(t *testing.T) {
	st := openSchedulerStore(t, filepath.Join(t.TempDir(), "ipcheck.db"))
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	base := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)
	testClock := &clock{at: base}

	created, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "排队任务", Enabled: true, Cron: "0 9 * * *",
		CheckItems: []string{store.ItemAI}, NextRunAt: base,
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}

	busy := true
	started := 0
	service := New(st, func(context.Context, Job) (string, error) {
		if busy {
			return "", ErrBusy
		}
		started++
		return "run_after_wait", nil
	})
	service.SetClock(testClock.now, 0, time.UTC)

	if _, err := service.Tick(ctx); err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if started != 0 {
		t.Fatalf("队列忙时不应启动检查，实际启动 %d 次", started)
	}
	if state := service.State(ctx); state.Queued != 1 {
		t.Fatalf("任务应留在队列里，实际排队 %d", state.Queued)
	}

	stored, err := st.GetSchedule(ctx, created.ID)
	if err != nil {
		t.Fatalf("回读任务失败: %v", err)
	}
	// 排队不算失败：不能把 LastStatus 写成 error，也不能丢掉 LastRunAt。
	if stored.LastStatus == StatusError {
		t.Fatalf("排队不应记为失败，实际 %+v", stored)
	}

	busy = false
	if _, err := service.Tick(ctx); err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if started != 1 {
		t.Fatalf("队列空闲后应启动 1 次，实际 %d 次", started)
	}
	if state := service.State(ctx); state.Queued != 0 {
		t.Fatalf("出队后队列应为空，实际 %d", state.Queued)
	}
	stored, _ = st.GetSchedule(ctx, created.ID)
	if stored.LastStatus != StatusStarted || stored.LastRunID != "run_after_wait" {
		t.Fatalf("出队后应回写真实结果: %+v", stored)
	}
}

// 休眠错过的多次触发只追一次，跳过次数如实累计（MisfireGraceTime 口径）。
func TestMisfireMergesMultipleOccurrencesIntoOneRun(t *testing.T) {
	st := openSchedulerStore(t, filepath.Join(t.TempDir(), "ipcheck.db"))
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	base := time.Date(2026, 11, 5, 14, 0, 0, 0, time.UTC)
	testClock := &clock{at: base}

	// 每小时一次，但下次执行时间停在 5 小时前（模拟笔记本休眠）。
	created, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "每小时", Enabled: true, Cron: "0 * * * *",
		CheckItems: []string{store.ItemAI}, NextRunAt: base.Add(-5 * time.Hour),
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}

	started := 0
	service := New(st, func(context.Context, Job) (string, error) {
		started++
		return "run_merged", nil
	})
	service.SetClock(testClock.now, 0, time.UTC)

	results, err := service.Tick(ctx)
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if started != 1 {
		t.Fatalf("错过多次也只能执行一次，实际 %d 次", started)
	}
	if len(results) != 2 || results[0].Merged != 5 {
		t.Fatalf("应记录合并 5 次错过的触发，实际 %+v", results)
	}
	stored, err := st.GetSchedule(ctx, created.ID)
	if err != nil {
		t.Fatalf("回读任务失败: %v", err)
	}
	if stored.MisfireMerged != 5 {
		t.Fatalf("合并次数应落库为 5，实际 %d", stored.MisfireMerged)
	}
	if want := base.Add(time.Hour); !stored.NextRunAt.Equal(want) {
		t.Fatalf("唤醒后下次执行应为 %s，实际 %s", want, stored.NextRunAt)
	}
}

func TestTickRecordsStartFailure(t *testing.T) {
	st := openSchedulerStore(t, filepath.Join(t.TempDir(), "ipcheck.db"))
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	base := time.Date(2026, 11, 5, 4, 0, 0, 0, time.UTC)
	testClock := &clock{at: base}

	created, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "没有节点", Enabled: true, Cron: "0 4 * * *",
		CheckItems: []string{store.ItemAI}, NextRunAt: base,
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}

	service := New(st, func(context.Context, Job) (string, error) {
		return "", errors.New("没有可检查的节点")
	})
	service.SetClock(testClock.now, 0, time.UTC)

	results, err := service.Tick(ctx)
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if len(results) != 2 || results[1].Status != StatusError {
		t.Fatalf("启动失败应如实记录，实际 %+v", results)
	}
	if !strings.Contains(results[1].Error, "没有可检查的节点") {
		t.Fatalf("失败原因应保留原文，实际 %q", results[1].Error)
	}
	stored, _ := st.GetSchedule(ctx, created.ID)
	if stored.LastStatus != StatusError || !strings.Contains(stored.LastError, "没有可检查的节点") {
		t.Fatalf("失败状态应落库: %+v", stored)
	}
	// 失败也要推进到下一个周期，否则每个 tick 都会重试把日志刷爆。
	if want := base.Add(24 * time.Hour); !stored.NextRunAt.Equal(want) {
		t.Fatalf("失败后也应推进到 %s，实际 %s", want, stored.NextRunAt)
	}
}

func TestSchedulerResumesFromPersistedStateAfterRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ipcheck.db")
	ctx := context.Background()
	base := time.Date(2026, 11, 5, 5, 0, 0, 0, time.UTC)

	first := openSchedulerStore(t, path)
	created, err := first.CreateSchedule(ctx, store.Schedule{
		Name: "重启后继续", Enabled: true, Cron: "0 6 * * *",
		CheckItems: []string{store.ItemAI}, NextRunAt: base.Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("关闭失败: %v", err)
	}

	second := openSchedulerStore(t, path)
	defer func() { _ = second.Close() }()
	testClock := &clock{at: base}
	triggered := 0
	service := New(second, func(context.Context, Job) (string, error) {
		triggered++
		return "run_after_restart", nil
	})
	service.SetClock(testClock.now, 0, time.UTC)

	if _, err := service.Tick(ctx); err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if triggered != 0 {
		t.Fatalf("重启后仍应按落库的下次执行时间等待，实际提前触发 %d 次", triggered)
	}

	testClock.advance(time.Hour)
	results, err := service.Tick(ctx)
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if triggered != 1 || len(results) != 2 || results[0].ScheduleID != created.ID {
		t.Fatalf("到点后应触发 1 次，实际 %d 次 / %+v", triggered, results)
	}
}

// 坏 Cron（例如手改过库）不能每个 tick 反复报错：记失败并停用。
func TestBrokenCronDisablesSchedule(t *testing.T) {
	st := openSchedulerStore(t, filepath.Join(t.TempDir(), "ipcheck.db"))
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	base := time.Date(2026, 11, 5, 6, 0, 0, 0, time.UTC)
	testClock := &clock{at: base}

	created, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "坏表达式", Enabled: true, Cron: "每 6 小时",
		CheckItems: []string{store.ItemAI}, NextRunAt: base.Add(-time.Minute),
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	service := New(st, func(context.Context, Job) (string, error) { return "run_x", nil })
	service.SetClock(testClock.now, 0, time.UTC)

	results, err := service.Tick(ctx)
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if len(results) != 1 || results[0].Status != StatusError {
		t.Fatalf("坏 Cron 应记失败，实际 %+v", results)
	}
	stored, _ := st.GetSchedule(ctx, created.ID)
	if stored.Enabled {
		t.Fatal("坏 Cron 的任务应被停用，避免反复报错")
	}
	if !strings.Contains(stored.LastError, "Cron") {
		t.Fatalf("失败原因应说明 Cron 问题，实际 %q", stored.LastError)
	}
}

func TestStateSummarisesEnabledSchedules(t *testing.T) {
	st := openSchedulerStore(t, filepath.Join(t.TempDir(), "ipcheck.db"))
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	base := time.Date(2026, 11, 5, 7, 0, 0, 0, time.UTC)
	loc := mustLocation(t, "Asia/Shanghai")

	if _, err := st.CreateSchedule(ctx, store.Schedule{Name: "启用 A", Enabled: true, Cron: "0 9 * * *", NextRunAt: base.Add(30 * time.Minute)}); err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if _, err := st.CreateSchedule(ctx, store.Schedule{Name: "启用 B", Enabled: true, Cron: "0 9 * * *", NextRunAt: base.Add(10 * time.Minute)}); err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if _, err := st.CreateSchedule(ctx, store.Schedule{Name: "停用", Enabled: false, Cron: "0 9 * * *", NextRunAt: base.Add(time.Minute)}); err != nil {
		t.Fatalf("创建失败: %v", err)
	}

	service := New(st, nil)
	service.SetClock(time.Now, 0, loc)
	state := service.State(ctx)
	if state.Total != 3 || state.Enabled != 2 {
		t.Fatalf("统计应为 3 个任务 / 2 个启用，实际 %+v", state)
	}
	if state.NextRunAt == nil || !state.NextRunAt.Equal(base.Add(10*time.Minute)) {
		t.Fatalf("NextRunAt 应取启用任务里最近的一个，实际 %v", state.NextRunAt)
	}
	if state.Running {
		t.Fatal("未启动循环时 Running 必须为 false")
	}
	// 界面「当前按系统时区执行: {时区}」与合并策略状态行都从这里取。
	if state.Timezone != "Asia/Shanghai" {
		t.Fatalf("时区应为注入的系统时区，实际 %q", state.Timezone)
	}
	if state.MisfireGraceSecs != 3600 {
		t.Fatalf("MisfireGraceTime 应为 3600s，实际 %d", state.MisfireGraceSecs)
	}
}

func TestStartStopIsIdempotent(t *testing.T) {
	st := openSchedulerStore(t, filepath.Join(t.TempDir(), "ipcheck.db"))
	defer func() { _ = st.Close() }()
	service := New(st, nil)
	service.SetClock(time.Now, 5*time.Millisecond, nil)
	service.Start()
	service.Start()
	service.Stop()
	service.Stop()
	if service.State(context.Background()).Running {
		t.Fatal("Stop 之后 Running 必须为 false")
	}
}

// 队列忙时重启：欠下的那次触发必须还在（v1 审查问题 1）。
//
// 旧实现把待执行状态放在内存队列，却已经把 next_run_at 推进落库了，
// 队列忙的时候重启进程，这次触发既不在队列里、也不会再被算作到期。
func TestPendingTriggerSurvivesRestartWhileQueueBusy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ipcheck.db")
	ctx := context.Background()
	base := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)

	first := openSchedulerStore(t, path)
	created, err := first.CreateSchedule(ctx, store.Schedule{
		Name: "忙时排队", Enabled: true, Cron: "0 9 * * *",
		CheckItems: []string{store.ItemAI}, NextRunAt: base,
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	busyService := New(first, func(context.Context, Job) (string, error) { return "", ErrBusy })
	busyService.SetClock(func() time.Time { return base }, 0, time.UTC)
	if _, err := busyService.Tick(ctx); err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if state := busyService.State(ctx); state.Queued != 1 {
		t.Fatalf("忙时应有 1 次欠执行，实际 %d", state.Queued)
	}
	// 关键：next_run_at 已经推进到明天，靠它再也找不回这次触发。
	stored, err := first.GetSchedule(ctx, created.ID)
	if err != nil {
		t.Fatalf("回读任务失败: %v", err)
	}
	if !stored.NextRunAt.After(base) {
		t.Fatalf("next_run_at 应已推进到未来，实际 %s", stored.NextRunAt)
	}
	if stored.PendingAt == nil {
		t.Fatal("欠执行状态必须落库（pending_run_at）")
	}
	if err := first.Close(); err != nil {
		t.Fatalf("关闭失败: %v", err)
	}

	// 模拟重启：新进程、新 Service，只剩数据库。
	second := openSchedulerStore(t, path)
	defer func() { _ = second.Close() }()
	triggered := 0
	service := New(second, func(context.Context, Job) (string, error) {
		triggered++
		return "run_after_restart", nil
	})
	service.SetClock(func() time.Time { return base }, 0, time.UTC)

	results, err := service.Tick(ctx)
	if err != nil {
		t.Fatalf("重启后扫描失败: %v", err)
	}
	if triggered != 1 {
		t.Fatalf("重启后应补跑 1 次，实际 %d 次", triggered)
	}
	if len(results) != 1 || results[0].Status != StatusStarted {
		t.Fatalf("重启后补跑应直接执行（不再重复排队），实际 %+v", results)
	}
	if state := service.State(ctx); state.Queued != 0 {
		t.Fatalf("补跑后不应再有欠执行，实际 %d", state.Queued)
	}
	after, _ := second.GetSchedule(ctx, created.ID)
	if after.PendingAt != nil {
		t.Fatalf("补跑后 pending_run_at 必须清空，实际 %v", after.PendingAt)
	}
	if after.LastRunID != "run_after_restart" {
		t.Fatalf("补跑结果应落库，实际 %+v", after)
	}
}

// 错过的次数超过合并上限时，下次执行时间必须夹到 now 之后（v1 审查问题 1 后半）。
//
// 旧实现在上限处返回一个仍在过去的 cursor，于是每个 tick 都"又到点了"，
// 反复补跑，正好破坏它自己要实现的「合并为一次」。
func TestMisfireCapClampsNextRunIntoFuture(t *testing.T) {
	st := openSchedulerStore(t, filepath.Join(t.TempDir(), "ipcheck.db"))
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	base := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)

	// 每分钟一次、停在 10 小时前：600 次错过 > 512 次上限。
	created, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "每分钟", Enabled: true, Cron: "* * * * *",
		CheckItems: []string{store.ItemAI}, NextRunAt: base.Add(-10 * time.Hour),
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	started := 0
	service := New(st, func(context.Context, Job) (string, error) {
		started++
		return "run_cap", nil
	})
	service.SetClock(func() time.Time { return base }, 0, time.UTC)

	results, err := service.Tick(ctx)
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if started != 1 {
		t.Fatalf("超限也只能补跑一次，实际 %d 次", started)
	}
	if results[0].Merged != maxMergedOccurrences {
		t.Fatalf("合并次数应记满 %d，实际 %d", maxMergedOccurrences, results[0].Merged)
	}
	stored, _ := st.GetSchedule(ctx, created.ID)
	if !stored.NextRunAt.After(base) {
		t.Fatalf("下次执行时间必须严格晚于 now=%s，实际 %s（会导致反复补跑）", base, stored.NextRunAt)
	}

	// 同一个时钟再扫：不能再触发。
	again, err := service.Tick(ctx)
	if err != nil {
		t.Fatalf("二次扫描失败: %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("夹紧后不应再补跑，实际 %d 条", len(again))
	}
	if started != 1 {
		t.Fatalf("总触发次数应为 1，实际 %d", started)
	}
}

// 表30 订阅更新队列：到点自动拉取一次，并把下次时间推进；紧接着再 Tick 不会重复拉取。
func TestTickRefreshesDueSubscriptionsOnce(t *testing.T) {
	st := openSchedulerStore(t, filepath.Join(t.TempDir(), "ipcheck.db"))
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	loc := mustLocation(t, "Asia/Shanghai")
	base := time.Date(2026, 11, 5, 9, 0, 0, 0, loc)
	testClock := &clock{at: base}

	sub, err := st.CreateSubscription(ctx, store.Subscription{
		Name: "机场", Kind: "url", URL: "https://example.com/sub", Enabled: true,
	})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	cron := "0 9 * * *"
	if _, err := st.UpdateSubscriptionFull(ctx, sub.ID, nil, nil, nil, &cron, nil); err != nil {
		t.Fatalf("设置更新频率失败: %v", err)
	}
	snapshot, err := st.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取订阅快照失败: %v", err)
	}
	if err := st.SetSubscriptionNextUpdate(ctx, sub.ID, base.Add(-time.Minute), snapshot); err != nil {
		t.Fatalf("设为已到点失败: %v", err)
	}

	service := New(st, nil)
	service.SetClock(testClock.now, time.Second, loc)
	refreshed := make([]string, 0, 2)
	service.SetRefresh(func(_ context.Context, id string) error {
		refreshed = append(refreshed, id)
		return nil
	})

	if _, err := service.Tick(ctx); err != nil {
		t.Fatalf("Tick 失败: %v", err)
	}
	if len(refreshed) != 1 || refreshed[0] != sub.ID {
		t.Fatalf("到点订阅应拉取一次，实际 %v", refreshed)
	}
	after, err := st.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}
	if after.NextUpdateAt == nil || !after.NextUpdateAt.After(base) {
		t.Fatalf("拉取后应把下次时间推进到未来，实际 %v", after.NextUpdateAt)
	}

	// 同一时刻再 Tick：下次时间已在前方，不得重复拉取（合并语义）。
	if _, err := service.Tick(ctx); err != nil {
		t.Fatalf("第二次 Tick 失败: %v", err)
	}
	if len(refreshed) != 1 {
		t.Fatalf("同一时刻不得重复拉取，实际 %d 次", len(refreshed))
	}

	state := service.State(ctx)
	if state.SubscriptionTotal != 1 || state.SubscriptionEnabled != 1 || state.SubscriptionNextRunAt == nil {
		t.Fatalf("调度状态应包含订阅队列，实际 %+v", state)
	}
}

// TestSubscriptionRefreshStaleDoesNotAdvanceNext：刷新返回 ErrSubscriptionStale 时，
// scheduler 应跳过推进 next_update_at（订阅在刷新期间被编辑/停用，旧刷新结果已丢弃）。
func TestSubscriptionRefreshStaleDoesNotAdvanceNext(t *testing.T) {
	st := openSchedulerStore(t, filepath.Join(t.TempDir(), "ipcheck.db"))
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	loc := mustLocation(t, "Asia/Shanghai")
	base := time.Date(2026, 11, 5, 9, 0, 0, 0, loc)
	testClock := &clock{at: base}

	// 创建一个到期的订阅
	sub, err := st.CreateSubscription(ctx, store.Subscription{
		Name: "stale测试", Kind: "url", URL: "http://example.com/sub", Enabled: true,
	})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	cron := "0 9 * * *"
	if _, err := st.UpdateSubscriptionFull(ctx, sub.ID, nil, nil, nil, &cron, nil); err != nil {
		t.Fatalf("设置更新频率失败: %v", err)
	}
	snapshot, err := st.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取订阅快照失败: %v", err)
	}
	expectedNext := base.Add(-time.Minute)
	if err := st.SetSubscriptionNextUpdate(ctx, sub.ID, expectedNext, snapshot); err != nil {
		t.Fatalf("设为已到点失败: %v", err)
	}

	// refresh 回调返回 ErrSubscriptionStale（模拟刷新期间订阅被编辑）
	refreshCalls := 0
	service := New(st, func(ctx context.Context, job Job) (string, error) {
		return "", nil
	})
	service.SetRefresh(func(ctx context.Context, id string) error {
		refreshCalls++
		return store.ErrSubscriptionStale
	})
	service.SetClock(testClock.now, 0, loc)

	if _, err := service.Tick(ctx); err != nil {
		t.Fatalf("Tick 失败: %v", err)
	}

	// 验证：refresh 被调用，但 next_update_at 应保持不变（不推进）
	if refreshCalls != 1 {
		t.Fatalf("refresh 应被调用 1 次，实际 %d 次", refreshCalls)
	}
	after, err := st.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}
	if after.NextUpdateAt == nil || !after.NextUpdateAt.Equal(expectedNext) {
		t.Fatalf("stale 刷新不应推进 next_update_at，期望 %v，实际 %v", expectedNext, after.NextUpdateAt)
	}

	// 再次 Tick：next 未推进，应再次尝试刷新（下次可能成功）
	refreshCalls = 0
	if _, err := service.Tick(ctx); err != nil {
		t.Fatalf("第二次 Tick 失败: %v", err)
	}
	if refreshCalls != 1 {
		t.Fatalf("next 未推进时第二次 Tick 应再次调用 refresh，实际 %d 次", refreshCalls)
	}
}
