package scheduler

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

/* ------------------------------------------------------------------ *
 * ENG-02：订阅定时推进与编辑的并发竞态测试
 *
 * 使用受控回调屏障确保确定性交错，验证推进期间并发修改 Cron/启停时
 * 旧快照不能覆盖新规则。全部使用合成 SQLite + 固定时钟，不依赖真实时间。
 * ------------------------------------------------------------------ */

// barrierRefresh 是可阻塞的刷新回调：在 barrier 释放前阻塞返回。
type barrierRefresh struct {
	mu      sync.Mutex
	barrier chan struct{}
	entered chan struct{}
	err     error
	once    sync.Once
}

func newBarrierRefresh() *barrierRefresh {
	return &barrierRefresh{
		barrier: make(chan struct{}),
		entered: make(chan struct{}),
	}
}

func (b *barrierRefresh) refresh(ctx context.Context, id string) error {
	b.once.Do(func() { close(b.entered) })
	<-b.barrier
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.err
}

func (b *barrierRefresh) release() {
	close(b.barrier)
}

func (b *barrierRefresh) waitEntered() {
	<-b.entered
}

func (b *barrierRefresh) setError(err error) {
	b.mu.Lock()
	b.err = err
	b.mu.Unlock()
}

// TestScheduleRace_CronModified：推进前修改 Cron，旧快照不能覆盖新 Cron 的 next_update_at。
func TestScheduleRace_CronModified(t *testing.T) {
	loc := mustLocation(t, "Asia/Shanghai")
	base := time.Date(2026, 11, 5, 9, 0, 0, 0, loc)
	due := base.Add(-time.Minute)
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	st, sub := dueSubscriptionFixture(t, dbPath, due)
	defer func() { _ = st.Close() }()

	testClock := &clock{at: base}
	service := New(st, nil)
	service.SetClock(testClock.now, time.Second, loc)

	barrier := newBarrierRefresh()
	service.SetRefresh(barrier.refresh)

	// 启动 Tick，它会读取快照并进入刷新等待
	tickDone := make(chan error, 1)
	go func() {
		_, err := service.Tick(context.Background())
		tickDone <- err
	}()

	barrier.waitEntered()

	// 刷新已进入等待，现在修改 Cron 为另一个时间
	newCron := "30 10 * * *" // 从 9:00 改成 10:30
	ctx := context.Background()
	_, err := st.UpdateSubscriptionFull(ctx, sub.ID, nil, nil, nil, &newCron, nil)
	if err != nil {
		t.Fatalf("修改 Cron 失败: %v", err)
	}

	// 读取编辑后的 next_update_at（新 Cron 计算出的时间）
	edited, err := st.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取编辑后订阅失败: %v", err)
	}
	if edited.UpdateCron != newCron {
		t.Fatalf("Cron 应为新值 %s，实际 %s", newCron, edited.UpdateCron)
	}
	if edited.NextUpdateAt == nil {
		t.Fatal("编辑后 next_update_at 不应为空")
	}
	editedNext := *edited.NextUpdateAt

	// 释放刷新，让旧快照尝试推进
	barrier.release()
	select {
	case err := <-tickDone:
		if err != nil {
			t.Fatalf("Tick 失败: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("等待 Tick 完成超时")
	}

	// 验证：next_update_at 应保持为新 Cron 计算的值，不应被旧快照覆盖
	final, err := st.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取最终订阅失败: %v", err)
	}
	if final.UpdateCron != newCron {
		t.Fatalf("Cron 应保持为新值 %s，实际 %s", newCron, final.UpdateCron)
	}
	if final.NextUpdateAt == nil || !final.NextUpdateAt.Equal(editedNext) {
		t.Fatalf("next_update_at 应保持为编辑后的值 %v，实际 %v",
			editedNext, final.NextUpdateAt)
	}
}

// TestScheduleRace_Disabled：推进前停用订阅，旧快照不能推进已停用订阅的 next_update_at。
func TestScheduleRace_Disabled(t *testing.T) {
	loc := mustLocation(t, "Asia/Shanghai")
	base := time.Date(2026, 11, 5, 9, 0, 0, 0, loc)
	due := base.Add(-time.Minute)
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	st, sub := dueSubscriptionFixture(t, dbPath, due)
	defer func() { _ = st.Close() }()

	testClock := &clock{at: base}
	service := New(st, nil)
	service.SetClock(testClock.now, time.Second, loc)

	barrier := newBarrierRefresh()
	service.SetRefresh(barrier.refresh)

	tickDone := make(chan error, 1)
	go func() {
		_, err := service.Tick(context.Background())
		tickDone <- err
	}()

	barrier.waitEntered()

	// 刷新等待期间停用订阅
	ctx := context.Background()
	disabled := false
	_, err := st.UpdateSubscriptionFull(ctx, sub.ID, nil, nil, &disabled, nil, nil)
	if err != nil {
		t.Fatalf("停用订阅失败: %v", err)
	}

	// 读取停用后的 next_update_at
	edited, err := st.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取编辑后订阅失败: %v", err)
	}
	if edited.Enabled {
		t.Fatal("订阅应为停用状态")
	}
	if edited.NextUpdateAt == nil {
		t.Fatal("停用后 next_update_at 不应为空（保留原值）")
	}
	editedNext := *edited.NextUpdateAt

	// 释放刷新
	barrier.release()
	select {
	case err := <-tickDone:
		if err != nil {
			t.Fatalf("Tick 失败: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("等待 Tick 完成超时")
	}

	// 验证：订阅应保持停用，next_update_at 不应被旧快照推进
	final, err := st.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取最终订阅失败: %v", err)
	}
	if final.Enabled {
		t.Fatal("订阅应保持停用状态")
	}
	if final.NextUpdateAt == nil || !final.NextUpdateAt.Equal(editedNext) {
		t.Fatalf("next_update_at 应保持为停用时的值 %v，实际 %v",
			editedNext, final.NextUpdateAt)
	}
}

// TestScheduleRace_FailurePathPreservesNext：刷新失败时照常推进，但成功与失败都不能覆盖并发修改后的值。
func TestScheduleRace_FailurePathPreservesNext(t *testing.T) {
	loc := mustLocation(t, "Asia/Shanghai")
	base := time.Date(2026, 11, 5, 9, 0, 0, 0, loc)
	due := base.Add(-time.Minute)
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	st, sub := dueSubscriptionFixture(t, dbPath, due)
	defer func() { _ = st.Close() }()

	testClock := &clock{at: base}
	service := New(st, nil)
	service.SetClock(testClock.now, time.Second, loc)

	barrier := newBarrierRefresh()
	barrier.setError(errors.New("订阅源返回 502"))
	service.SetRefresh(barrier.refresh)

	tickDone := make(chan error, 1)
	go func() {
		_, err := service.Tick(context.Background())
		tickDone <- err
	}()

	barrier.waitEntered()

	// 刷新等待期间修改 Cron
	ctx := context.Background()
	newCron := "15 14 * * *"
	_, err := st.UpdateSubscriptionFull(ctx, sub.ID, nil, nil, nil, &newCron, nil)
	if err != nil {
		t.Fatalf("修改 Cron 失败: %v", err)
	}

	edited, err := st.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取编辑后订阅失败: %v", err)
	}
	if edited.NextUpdateAt == nil {
		t.Fatal("编辑后 next_update_at 不应为空")
	}
	editedNext := *edited.NextUpdateAt

	// 释放刷新（失败路径）
	barrier.release()
	select {
	case err := <-tickDone:
		if err != nil {
			t.Fatalf("Tick 失败: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("等待 Tick 完成超时")
	}

	// 验证：失败路径同样不能覆盖新 Cron 的 next_update_at
	final, err := st.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取最终订阅失败: %v", err)
	}
	if final.UpdateCron != newCron {
		t.Fatalf("Cron 应保持为新值 %s，实际 %s", newCron, final.UpdateCron)
	}
	if final.NextUpdateAt == nil || !final.NextUpdateAt.Equal(editedNext) {
		t.Fatalf("next_update_at 应保持为编辑后的值 %v，实际 %v",
			editedNext, final.NextUpdateAt)
	}
}

// TestScheduleRace_NormalPathWithoutEdit：无并发修改时，推进应正常工作。
func TestScheduleRace_NormalPathWithoutEdit(t *testing.T) {
	loc := mustLocation(t, "Asia/Shanghai")
	base := time.Date(2026, 11, 5, 9, 0, 0, 0, loc)
	due := base.Add(-time.Minute)
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	st, sub := dueSubscriptionFixture(t, dbPath, due)
	defer func() { _ = st.Close() }()

	testClock := &clock{at: base}
	service := New(st, nil)
	service.SetClock(testClock.now, time.Second, loc)

	refreshed := false
	service.SetRefresh(func(context.Context, string) error {
		refreshed = true
		return nil
	})

	_, err := service.Tick(context.Background())
	if err != nil {
		t.Fatalf("Tick 失败: %v", err)
	}
	if !refreshed {
		t.Fatal("应执行刷新")
	}

	// 验证：无并发修改时，next_update_at 应正常推进到未来
	final, err := st.GetSubscription(context.Background(), sub.ID)
	if err != nil {
		t.Fatalf("读取最终订阅失败: %v", err)
	}
	if final.NextUpdateAt == nil || !final.NextUpdateAt.After(base) {
		t.Fatalf("next_update_at 应推进到未来，实际 %v", final.NextUpdateAt)
	}
}
