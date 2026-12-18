package scheduler

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"ipcheck/engine/internal/store"
)

// queueTwoDebts 让两条任务先后欠下执行，欠下时间只差 1 微秒（落库文本分别是
// .1Z 与 .100001Z）。欠账全部经由真实的 Tick 路径产生，不直接写库。
func queueTwoDebts(t *testing.T) (*store.Store, store.Schedule, store.Schedule) {
	t.Helper()
	ctx := context.Background()
	st := openSchedulerStore(t, filepath.Join(t.TempDir(), "ipcheck.db"))
	t.Cleanup(func() { _ = st.Close() })
	base := time.Date(2030, 1, 2, 12, 0, 0, 0, time.UTC)

	early, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "先欠下", Enabled: true, Cron: "0 9 * * *",
		CheckItems: []string{store.ItemAI}, Scope: store.ScopeAllNodes, NextRunAt: base,
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	late, err := st.CreateSchedule(ctx, store.Schedule{
		Name: "后欠下", Enabled: true, Cron: "0 9 * * *",
		CheckItems: []string{store.ItemAI}, Scope: store.ScopeAllNodes,
		// 落在下面两次扫描之间：第一次扫描时还没到点，第二次才到点。
		NextRunAt: base.Add(100*time.Millisecond + 500*time.Nanosecond),
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}

	busy := New(st, func(context.Context, Job) (string, error) { return "", ErrBusy })
	now := base.Add(100 * time.Millisecond)
	busy.SetClock(func() time.Time { return now }, 0, time.UTC)
	if _, err := busy.Tick(ctx); err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	now = now.Add(time.Microsecond)
	if _, err := busy.Tick(ctx); err != nil {
		t.Fatalf("扫描失败: %v", err)
	}

	earlyRow, err := st.GetSchedule(ctx, early.ID)
	if err != nil {
		t.Fatalf("回读任务失败: %v", err)
	}
	lateRow, err := st.GetSchedule(ctx, late.ID)
	if err != nil {
		t.Fatalf("回读任务失败: %v", err)
	}
	if earlyRow.PendingAt == nil || lateRow.PendingAt == nil {
		t.Fatalf("两条任务都应欠一次执行: %+v %+v", earlyRow, lateRow)
	}
	// 落库文本的字典序与欠下先后相反；断言它，防止用例悄悄退化成普通的时间先后。
	if got := earlyRow.PendingAt.Format(time.RFC3339Nano); got != "2030-01-02T12:00:00.1Z" {
		t.Fatalf("先欠下的时间文本应为 .1Z，实际 %s", got)
	}
	if got := lateRow.PendingAt.Format(time.RFC3339Nano); got != "2030-01-02T12:00:00.100001Z" {
		t.Fatalf("后欠下的时间文本应为 .100001Z，实际 %s", got)
	}
	return st, early, late
}

// 出队按欠下时间先进先出。欠账时间落库是 RFC3339Nano 文本，按文本排序会把
// .100001Z 排到更早的 .1Z 前面，先进先出就反了。
func TestDrainStartsPendingTriggersOldestFirst(t *testing.T) {
	st, early, late := queueTwoDebts(t)
	lateRow, err := st.GetSchedule(context.Background(), late.ID)
	if err != nil {
		t.Fatalf("回读任务失败: %v", err)
	}

	var started []string
	service := New(st, func(_ context.Context, job Job) (string, error) {
		started = append(started, job.ScheduleID)
		return "run_" + job.ScheduleID, nil
	})
	service.SetClock(func() time.Time { return *lateRow.PendingAt }, 0, time.UTC)

	results, err := service.Tick(context.Background())
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if len(results) != 2 || len(started) != 2 {
		t.Fatalf("两条欠账都应出队: results=%+v started=%v", results, started)
	}
	if started[0] != early.ID || started[1] != late.ID || results[0].ScheduleID != early.ID || results[1].ScheduleID != late.ID {
		t.Fatalf("欠账应按欠下时间先进先出：started=%v results=%+v", started, results)
	}
}

// 队列只有一个空位时，它必须给先欠下的那条；后欠下的继续留在队列里。
// 旧实现按落库文本排序时，后欠下的（.100001Z）会先抢到位置，先欠下的
// （.1Z）反而继续等待。
func TestDrainGivesFreeSlotToOldestPendingTrigger(t *testing.T) {
	st, early, late := queueTwoDebts(t)
	ctx := context.Background()
	lateRow, err := st.GetSchedule(ctx, late.ID)
	if err != nil {
		t.Fatalf("回读任务失败: %v", err)
	}

	// 队列只有一个空位：第一次启动成功，第二次报告忙，drain 到此停手。
	attempts := 0
	service := New(st, func(_ context.Context, job Job) (string, error) {
		attempts++
		if attempts > 1 {
			return "", ErrBusy
		}
		return "run_" + job.ScheduleID, nil
	})
	service.SetClock(func() time.Time { return *lateRow.PendingAt }, 0, time.UTC)

	results, err := service.Tick(ctx)
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if len(results) != 1 || results[0].ScheduleID != early.ID || results[0].Status != StatusStarted {
		t.Fatalf("空位应给先欠下的任务: %+v", results)
	}
	if attempts != 2 {
		t.Fatalf("应先尝试先欠下的任务、再对后欠下的报告一次忙，实际调用 %d 次", attempts)
	}
	startedEarly, err := st.GetSchedule(ctx, early.ID)
	if err != nil {
		t.Fatalf("回读任务失败: %v", err)
	}
	if startedEarly.PendingAt != nil || startedEarly.LastRunID != "run_"+early.ID {
		t.Fatalf("先欠下的任务应已执行并销账: %+v", startedEarly)
	}
	waitingLate, err := st.GetSchedule(ctx, late.ID)
	if err != nil {
		t.Fatalf("回读任务失败: %v", err)
	}
	if waitingLate.PendingAt == nil || waitingLate.LastRunID != "" {
		t.Fatalf("后欠下的任务应继续排队、不记执行: %+v", waitingLate)
	}
	if state := service.State(ctx); state.Queued != 1 {
		t.Fatalf("队列中应还剩 1 次欠执行，实际 %d", state.Queued)
	}

	// 队列空出来之后，剩下的那条在下一次扫描补跑。
	service.SetStart(func(_ context.Context, job Job) (string, error) { return "run_late", nil })
	results, err = service.Tick(ctx)
	if err != nil {
		t.Fatalf("扫描失败: %v", err)
	}
	if len(results) != 1 || results[0].ScheduleID != late.ID || results[0].Status != StatusStarted {
		t.Fatalf("队列空出后应补跑剩下的欠账: %+v", results)
	}
}
