package scheduler

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/store"
)

// dueSubscriptionFixture 建一条已到点的自动更新订阅（合成 SQLite，不联网）。
func dueSubscriptionFixture(t *testing.T, path string, due time.Time) (*store.Store, store.Subscription) {
	t.Helper()
	st := openSchedulerStore(t, path)
	ctx := context.Background()
	sub, err := st.CreateSubscription(ctx, store.Subscription{
		Name: "机场", Kind: "url", URL: "https://example.invalid/sub", Enabled: true,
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
	if err := st.SetSubscriptionNextUpdate(ctx, sub.ID, due, snapshot); err != nil {
		t.Fatalf("设为已到点失败: %v", err)
	}
	return st, sub
}

func nextUpdateAt(t *testing.T, st *store.Store, id string) time.Time {
	t.Helper()
	sub, err := st.GetSubscription(context.Background(), id)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}
	if sub.NextUpdateAt == nil {
		t.Fatal("next_update_at 不应被清空")
	}
	return *sub.NextUpdateAt
}

// busyRefreshError 模拟 api.refreshError：自身是业务错误，经 Unwrap 暴露 check.ErrBusy。
type busyRefreshError struct{ cause error }

func (e *busyRefreshError) Error() string { return "检查任务正在运行或排队" }
func (e *busyRefreshError) Unwrap() error { return e.cause }

// TestSubscriptionRefreshSuccessAdvancesNextUpdate：成功才推进 next_update_at。
func TestSubscriptionRefreshSuccessAdvancesNextUpdate(t *testing.T) {
	loc := mustLocation(t, "Asia/Shanghai")
	base := time.Date(2026, 11, 5, 9, 0, 0, 0, loc)
	due := base.Add(-time.Minute)
	st, sub := dueSubscriptionFixture(t, filepath.Join(t.TempDir(), "ipcheck.db"), due)
	defer func() { _ = st.Close() }()

	service := New(st, nil)
	service.SetClock((&clock{at: base}).now, time.Second, loc)
	calls := 0
	service.SetRefresh(func(context.Context, string) error {
		calls++
		return nil
	})
	if _, err := service.Tick(context.Background()); err != nil {
		t.Fatalf("Tick 失败: %v", err)
	}
	if calls != 1 {
		t.Fatalf("到点订阅应拉取一次，实际 %d", calls)
	}
	if next := nextUpdateAt(t, st, sub.ID); !next.After(base) {
		t.Fatalf("刷新成功后应推进到未来，实际 %v", next)
	}
	if !strings.Contains(service.State(context.Background()).LastResult, "已自动更新订阅") {
		t.Fatalf("成功应留痕，实际 %q", service.State(context.Background()).LastResult)
	}
}

// TestSubscriptionRefreshFailureAdvancesToNextCron：普通失败沿用原先的 Cron 行为——
// 照常推进到下一个 Cron 时刻，失败必须留痕；不在每个 tick（15 秒）对失败的订阅源
// 无限重试。只有「队列忙」才保留到期（见 TestSubscriptionRefreshBusyKeepsNextUpdate）。
func TestSubscriptionRefreshFailureAdvancesToNextCron(t *testing.T) {
	loc := mustLocation(t, "Asia/Shanghai")
	base := time.Date(2026, 11, 5, 9, 0, 0, 0, loc)
	due := base.Add(-time.Minute)
	st, sub := dueSubscriptionFixture(t, filepath.Join(t.TempDir(), "ipcheck.db"), due)
	defer func() { _ = st.Close() }()

	testClock := &clock{at: base}
	service := New(st, nil)
	service.SetClock(testClock.now, time.Second, loc)
	calls := 0
	service.SetRefresh(func(context.Context, string) error {
		calls++
		return errors.New("订阅服务器返回 502")
	})
	ctx := context.Background()
	if _, err := service.Tick(ctx); err != nil {
		t.Fatalf("Tick 失败: %v", err)
	}
	if next := nextUpdateAt(t, st, sub.ID); !next.After(base) {
		t.Fatalf("刷新失败后应按原 Cron 行为推进到未来，实际 %v", next)
	}
	if last := service.State(ctx).LastResult; !strings.Contains(last, "订阅更新失败") {
		t.Fatalf("失败必须留痕，实际 %q", last)
	}

	// 下一个 tick（15 秒后）不再到期：不会对失败的订阅源每 15 秒重试一次。
	testClock.advance(15 * time.Second)
	if _, err := service.Tick(ctx); err != nil {
		t.Fatalf("第二次 Tick 失败: %v", err)
	}
	if calls != 1 {
		t.Fatalf("刷新失败后不应在下一个 tick 重试，实际调用 %d 次", calls)
	}
}

// TestSubscriptionRefreshBusyKeepsNextUpdate：检查占用串行通道时（check.ErrBusy /
// check.ErrExclusiveBusy，含业务错误包装）不推进 next_update_at；重启后仍会重试。
func TestSubscriptionRefreshBusyKeepsNextUpdate(t *testing.T) {
	cases := map[string]error{
		"exclusive_busy":       check.ErrExclusiveBusy,
		"wrapped_check_busy":   &busyRefreshError{cause: check.ErrExclusiveBusy},
		"fmt_wrapped_busy":     fmt.Errorf("刷新未执行: %w", check.ErrBusy),
		"scheduler_queue_busy": ErrBusy,
	}
	for name, busyErr := range cases {
		t.Run(name, func(t *testing.T) {
			loc := mustLocation(t, "Asia/Shanghai")
			base := time.Date(2026, 11, 5, 9, 0, 0, 0, loc)
			due := base.Add(-time.Minute)
			dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
			st, sub := dueSubscriptionFixture(t, dbPath, due)

			testClock := &clock{at: base}
			service := New(st, nil)
			service.SetClock(testClock.now, time.Second, loc)
			calls := 0
			service.SetRefresh(func(context.Context, string) error {
				calls++
				return busyErr
			})
			ctx := context.Background()
			if _, err := service.Tick(ctx); err != nil {
				t.Fatalf("Tick 失败: %v", err)
			}
			if next := nextUpdateAt(t, st, sub.ID); !next.Equal(due) {
				t.Fatalf("队列忙不得推进 next_update_at，期望 %v 实际 %v", due, next)
			}
			if last := service.State(ctx).LastResult; !strings.Contains(last, "排队") {
				t.Fatalf("忙应记为排队而非失败，实际 %q", last)
			}

			// 下一个 tick 仍到期，必须再试一次。
			testClock.advance(15 * time.Second)
			if _, err := service.Tick(ctx); err != nil {
				t.Fatalf("第二次 Tick 失败: %v", err)
			}
			if calls != 2 {
				t.Fatalf("忙时下一个 tick 必须重试，实际调用 %d 次", calls)
			}
			if next := nextUpdateAt(t, st, sub.ID); !next.Equal(due) {
				t.Fatalf("持续忙仍不得推进，实际 %v", next)
			}

			// 重启：欠账在数据库里，新进程第一个 tick 就补拉，成功后才推进。
			if err := st.Close(); err != nil {
				t.Fatalf("关闭数据库失败: %v", err)
			}
			reopened := openSchedulerStore(t, dbPath)
			defer func() { _ = reopened.Close() }()
			restarted := New(reopened, nil)
			restarted.SetClock(testClock.now, time.Second, loc)
			refreshedAfterRestart := 0
			restarted.SetRefresh(func(_ context.Context, id string) error {
				if id == sub.ID {
					refreshedAfterRestart++
				}
				return nil
			})
			if _, err := restarted.Tick(ctx); err != nil {
				t.Fatalf("重启后 Tick 失败: %v", err)
			}
			if refreshedAfterRestart != 1 {
				t.Fatalf("重启后应补拉一次，实际 %d", refreshedAfterRestart)
			}
			if next := nextUpdateAt(t, reopened, sub.ID); !next.After(testClock.now()) {
				t.Fatalf("补拉成功后才推进到未来，实际 %v", next)
			}
		})
	}
}
