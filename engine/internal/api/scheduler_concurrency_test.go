package api

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"ipcheck/engine/internal/scheduler"
	"ipcheck/engine/internal/store"
)

// 同步屏障：让 Tick 停在执行器里（此时 advance 已经把到点任务写成欠账），
// 再由 API 对同一条任务做停用 / 编辑 / 删除，最后放行 Tick 的旧对象回写。
// 断言库里的最终状态只能由 API 的并发操作决定，过期快照不得覆盖或复活。
type tickBarrier struct {
	entered chan struct{}
	release chan struct{}
}

func newTickBarrier() *tickBarrier {
	return &tickBarrier{entered: make(chan struct{}), release: make(chan struct{})}
}

func (b *tickBarrier) start(_ context.Context, _ scheduler.Job) (string, error) {
	close(b.entered)
	<-b.release
	return "fake-run", nil
}

func newDueSchedule(t *testing.T, f *m4Fixture, name string) store.Schedule {
	t.Helper()
	item, err := f.store.CreateSchedule(context.Background(), store.Schedule{
		Name: name, Enabled: true, Cron: "* * * * *",
		CheckItems: []string{store.ItemAI}, Scope: store.ScopeAllNodes,
		NextRunAt: time.Now().Add(-time.Minute),
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	return item
}

func runInterleavedTick(t *testing.T, f *m4Fixture, interleave func(id string)) error {
	t.Helper()
	item := newDueSchedule(t, f, "并发原值")
	barrier := newTickBarrier()
	service := scheduler.New(f.store, barrier.start)
	f.server.sched = service

	done := make(chan error, 1)
	go func() {
		_, err := service.Tick(context.Background())
		done <- err
	}()
	<-barrier.entered
	interleave(item.ID)
	close(barrier.release)
	return <-done
}

// 缺陷①-A：并发停用不能被 Tick 的旧对象回写复活。
func TestConcurrentDisableIsNotResurrectedByTick(t *testing.T) {
	f := newM4Fixture(t)
	ctx := context.Background()

	tickErr := runInterleavedTick(t, f, func(id string) {
		response := jsonRequest(f.server, http.MethodPatch, schedulePath+"/"+id, `{"enabled":false}`)
		if response.Code != http.StatusOK {
			t.Fatalf("停用应 200，实际 %d（%s）", response.Code, response.Body.String())
		}
		disabled := decodeBody[store.Schedule](t, response)
		if disabled.Enabled {
			t.Fatalf("PATCH 响应应已是停用态，实际 %+v", disabled)
		}
	})
	if tickErr != nil {
		t.Fatalf("并发停用后 Tick 不应报错，实际 %v", tickErr)
	}

	items, err := f.store.ListSchedules(ctx)
	if err != nil || len(items) != 1 {
		t.Fatalf("读取任务失败: %v (%d 条)", err, len(items))
	}
	if items[0].Enabled {
		t.Fatalf("Tick 旧对象回写把已停用任务复活：%s", items[0].Name)
	}
	if items[0].PendingAt != nil {
		t.Fatalf("停用应清掉欠账，实际 pending=%v", items[0].PendingAt)
	}
}

// 缺陷①-B：并发编辑（名称/范围）不能被 Tick 的旧对象覆盖回旧值。
func TestConcurrentEditIsNotOverwrittenByTick(t *testing.T) {
	f := newM4Fixture(t)
	ctx := context.Background()

	tickErr := runInterleavedTick(t, f, func(id string) {
		response := jsonRequest(f.server, http.MethodPatch, schedulePath+"/"+id,
			`{"name":"改过的名字","scope":"ai-available"}`)
		if response.Code != http.StatusOK {
			t.Fatalf("编辑应 200，实际 %d（%s）", response.Code, response.Body.String())
		}
		edited := decodeBody[store.Schedule](t, response)
		if edited.Name != "改过的名字" || edited.Scope != store.ScopeAIAvailable {
			t.Fatalf("PATCH 响应应带回编辑值，实际 %+v", edited)
		}
	})
	if tickErr != nil {
		t.Fatalf("并发编辑后 Tick 不应报错，实际 %v", tickErr)
	}

	final, err := f.store.GetSchedule(ctx, f.mustOnlyScheduleID(t))
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if final.Name != "改过的名字" {
		t.Fatalf("Tick 旧对象覆盖了并发改名，实际 name=%q", final.Name)
	}
	if final.Scope != store.ScopeAIAvailable {
		t.Fatalf("Tick 旧对象覆盖了并发范围编辑，实际 scope=%q", final.Scope)
	}
}

// 缺陷①-C：并发删除不能被过期对象复活，Tick 也不该因此报错。
func TestConcurrentDeleteIsNotResurrectedByTick(t *testing.T) {
	f := newM4Fixture(t)
	ctx := context.Background()

	tickErr := runInterleavedTick(t, f, func(id string) {
		response := jsonRequest(f.server, http.MethodDelete, schedulePath+"/"+id, "")
		if response.Code != http.StatusOK {
			t.Fatalf("删除应 200，实际 %d（%s）", response.Code, response.Body.String())
		}
	})
	if tickErr != nil {
		t.Fatalf("并发删除后 Tick 不应报错（过期快照应被跳过），实际 %v", tickErr)
	}

	items, err := f.store.ListSchedules(ctx)
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("删除后不应复活任务，实际仍有 %d 条：%+v", len(items), items)
	}
}

func (f *m4Fixture) mustOnlyScheduleID(t *testing.T) string {
	t.Helper()
	items, err := f.store.ListSchedules(context.Background())
	if err != nil || len(items) != 1 {
		t.Fatalf("应恰好有一条任务: %v (%d 条)", err, len(items))
	}
	return items[0].ID
}

// 缺陷②：停用跨过多个周期后重新启用，必须从当前时间算下一个有效周期，
// 不立即补跑；重启同一数据库后行为一致。
func TestEnablePausedScheduleDoesNotCatchUp(t *testing.T) {
	f := newM4Fixture(t)
	ctx := context.Background()
	before := time.Now()
	item, err := f.store.CreateSchedule(ctx, store.Schedule{
		Name: "跨周期暂停", Enabled: false, Cron: "0 9 * * *",
		CheckItems: []string{store.ItemAI}, Scope: store.ScopeAllNodes,
		NextRunAt: before.Add(-72 * time.Hour), // 停在 3 个周期以前
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}

	var started int
	service := scheduler.New(f.store, func(_ context.Context, _ scheduler.Job) (string, error) {
		started++
		return "fake", nil
	})
	f.server.sched = service

	response := jsonRequest(f.server, http.MethodPatch, schedulePath+"/"+item.ID, `{"enabled":true}`)
	if response.Code != http.StatusOK {
		t.Fatalf("启用应 200，实际 %d（%s）", response.Code, response.Body.String())
	}
	enabled := decodeBody[store.Schedule](t, response)
	if !enabled.Enabled {
		t.Fatalf("启用响应应为 enabled=true，实际 %+v", enabled)
	}
	if !enabled.NextRunAt.After(before) {
		t.Fatalf("启用后下次时间必须在未来（不补跑旧周期），实际 %s（now=%s）",
			enabled.NextRunAt.Format(time.RFC3339), before.Format(time.RFC3339))
	}
	local := enabled.NextRunAt.In(f.server.schedulerLocation())
	if local.Hour() != 9 || local.Minute() != 0 {
		t.Fatalf("下次时间必须匹配 0 9 * * *，实际当地 %02d:%02d", local.Hour(), local.Minute())
	}
	if !enabled.NextRunAt.Before(before.Add(25 * time.Hour)) {
		t.Fatalf("应取下一个日周期，而不是远期时间：%s", enabled.NextRunAt)
	}
	if enabled.PendingAt != nil {
		t.Fatalf("启用不应保留过期欠账，实际 pending=%v", enabled.PendingAt)
	}
	if enabled.MisfireMerged != 0 {
		t.Fatalf("停用期间错过周期不参与休眠合并，实际合并数 %d", enabled.MisfireMerged)
	}

	if _, err := service.Tick(ctx); err != nil {
		t.Fatalf("启用后首次 Tick 失败: %v", err)
	}
	if started != 0 {
		t.Fatalf("启用不应立即补跑，实际启动 %d 次", started)
	}

	// 重启：用全新的 Service 指向同一个库，行为必须一致。
	restarted := scheduler.New(f.store, func(_ context.Context, _ scheduler.Job) (string, error) {
		started++
		return "fake", nil
	})
	f.server.sched = restarted
	if _, err := restarted.Tick(ctx); err != nil {
		t.Fatalf("重启后 Tick 失败: %v", err)
	}
	if started != 0 {
		t.Fatalf("重启后也不应补跑，实际启动 %d 次", started)
	}
	final, err := f.store.GetSchedule(ctx, item.ID)
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if !final.NextRunAt.Equal(enabled.NextRunAt) {
		t.Fatalf("重启不得改动落库的下次时间，启用时 %s / 重启后 %s",
			enabled.NextRunAt, final.NextRunAt)
	}
	if final.PendingAt != nil {
		t.Fatalf("重启后不应产生欠账，实际 %v", final.PendingAt)
	}
}

// 缺陷②补强：分钟级任务停用跨过大量周期，启用后也只取下一分钟。
func TestEnablePausedMinuteScheduleDoesNotCatchUp(t *testing.T) {
	f := newM4Fixture(t)
	ctx := context.Background()
	before := time.Now()
	item, err := f.store.CreateSchedule(ctx, store.Schedule{
		Name: "分钟任务暂停", Enabled: false, Cron: "* * * * *",
		CheckItems: []string{store.ItemAI}, Scope: store.ScopeAllNodes,
		NextRunAt: before.Add(-72 * time.Hour),
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	service := scheduler.New(f.store, func(_ context.Context, _ scheduler.Job) (string, error) {
		return "fake", nil
	})
	f.server.sched = service

	response := jsonRequest(f.server, http.MethodPatch, schedulePath+"/"+item.ID, `{"enabled":true}`)
	enabled := decodeBody[store.Schedule](t, response)
	if !enabled.NextRunAt.After(before) || !enabled.NextRunAt.Before(before.Add(2*time.Minute)) {
		t.Fatalf("分钟任务启用后应指向下一分钟，实际 %s（now=%s）",
			enabled.NextRunAt.Format(time.RFC3339), before.Format(time.RFC3339))
	}
	if enabled.MisfireMerged != 0 || enabled.PendingAt != nil {
		t.Fatalf("启用不应补跑或合并旧周期，merged=%d pending=%v",
			enabled.MisfireMerged, enabled.PendingAt)
	}
}

// 缺陷③补强：API 自己的「下次执行时间」计算也要在所配置的系统时区里
// 跳过不存在的本地时刻，返回时间必须匹配表达式。
func TestNextRunAfterSkipsDSTGapInConfiguredSystemZone(t *testing.T) {
	f := newM4Fixture(t)
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatalf("加载时区失败: %v", err)
	}
	service := scheduler.New(f.store, nil)
	service.SetClock(time.Now, 0, loc)
	f.server.sched = service

	after := time.Date(2026, 3, 8, 0, 0, 0, 0, loc) // 跳时当天
	next, err := f.server.nextRunAfter("30 2 * * *", after)
	if err != nil {
		t.Fatalf("计算下次执行失败: %v", err)
	}
	local := next.In(loc)
	if local.Year() != 2026 || local.Month() != time.March || local.Day() != 9 ||
		local.Hour() != 2 || local.Minute() != 30 {
		t.Fatalf("应跳过 3/8 不存在的 02:30 并返回 3/9 02:30，实际 %s",
			local.Format(time.RFC3339))
	}
	want := time.Date(2026, 3, 9, 2, 30, 0, 0, loc)
	if !next.Equal(want) {
		t.Fatalf("应为 %s，实际 %s", want, next)
	}
}

// 保证「任务真的被删掉」这一断言不会因为查询报错而被误判。
func TestDeletedScheduleStaysDeleted(t *testing.T) {
	f := newM4Fixture(t)
	item := newDueSchedule(t, f, "待删除")
	if err := f.store.DeleteSchedule(context.Background(), item.ID); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	if _, err := f.store.GetSchedule(context.Background(), item.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("删除后应返回 ErrNotFound，实际 %v", err)
	}
}
