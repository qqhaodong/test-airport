package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// 总控 2026-12-12 的复现用例，逻辑原样保留：两条任务的下次执行时间只差 1 微秒，
// 落库文本分别是 .1Z 与 .100001Z，列表必须按真实时间先后返回。
// 复跑命令与取证一致：go test ./internal/store -run '^TestAcceptanceScheduleChronologicalOrder$' -count=3
func TestAcceptanceScheduleChronologicalOrder(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	early := time.Date(2030, 1, 2, 12, 0, 0, 100000000, time.UTC)
	late := early.Add(time.Microsecond)
	for _, item := range []Schedule{
		{ID: "schedule-early", Name: "early", Enabled: true, Cron: "0 9 * * *", CheckItems: []string{"ai"}, Scope: ScopeAllNodes, NextRunAt: early},
		{ID: "schedule-late", Name: "late", Enabled: true, Cron: "0 9 * * *", CheckItems: []string{"ai"}, Scope: ScopeAllNodes, NextRunAt: late},
	} {
		if _, err := st.CreateSchedule(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	listed, err := st.ListSchedules(ctx)
	if err != nil || len(listed) != 2 {
		t.Fatalf("expected exactly 2 schedules, got %d, error %v", len(listed), err)
	}
	if listed[0].ID != "schedule-early" {
		t.Fatalf("ListSchedules returned %s (%s) ahead of %s (%s)", listed[0].ID, listed[0].NextRunAt.Format(time.RFC3339Nano), listed[1].ID, listed[1].NextRunAt.Format(time.RFC3339Nano))
	}
}
