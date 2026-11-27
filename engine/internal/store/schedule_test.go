package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestSchedulePersistsAcrossReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "ipcheck.db")

	first, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	next := time.Now().Add(45 * time.Minute).UTC().Truncate(time.Second)
	created, err := first.CreateSchedule(ctx, Schedule{
		Name: "每天 09:00", Enabled: true, Cron: "0 9 * * *",
		CheckItems: []string{ItemAI, ItemPurity}, Scope: ScopeAllNodes, NextRunAt: next,
	})
	if err != nil {
		t.Fatalf("创建定时任务失败: %v", err)
	}
	if created.ID == "" {
		t.Fatal("应生成任务 ID")
	}
	if err := first.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}

	second, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("重开数据库失败: %v", err)
	}
	defer func() { _ = second.Close() }()

	restored, err := second.GetSchedule(ctx, created.ID)
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	if restored.Name != "每天 09:00" || restored.Cron != "0 9 * * *" || !restored.Enabled {
		t.Fatalf("任务字段未持久化: %+v", restored)
	}
	if len(restored.CheckItems) != 2 || restored.CheckItems[0] != ItemAI || restored.CheckItems[1] != ItemPurity {
		t.Fatalf("检查项顺序未保留: %v", restored.CheckItems)
	}
	if restored.Scope != ScopeAllNodes {
		t.Fatalf("检查范围未持久化: %q", restored.Scope)
	}
	// 重启后「下次执行时间」必须是原来那个，不能变成「重开后重新计时」。
	if delta := restored.NextRunAt.Sub(next); delta > time.Second || delta < -time.Second {
		t.Fatalf("下次执行时间应保持 %s，实际 %s", next, restored.NextRunAt)
	}
}

func TestCreateScheduleValidatesInput(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	next := time.Now().Add(time.Hour)

	if _, err := s.CreateSchedule(ctx, Schedule{Name: "  ", Cron: "0 9 * * *", NextRunAt: next}); err == nil {
		t.Fatal("空名称必须被拒绝")
	}
	if _, err := s.CreateSchedule(ctx, Schedule{Name: "缺 Cron", NextRunAt: next}); err == nil {
		t.Fatal("空 Cron 必须被拒绝")
	}
	if _, err := s.CreateSchedule(ctx, Schedule{Name: "缺下次时间", Cron: "0 9 * * *"}); err == nil {
		t.Fatal("缺少下次执行时间必须被拒绝")
	}
}

func TestDueSchedulesOnlyReturnsEnabledAndDue(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	now := time.Now()

	due, err := s.CreateSchedule(ctx, Schedule{Name: "已到点", Enabled: true, Cron: "* * * * *", NextRunAt: now.Add(-time.Minute)})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if _, err := s.CreateSchedule(ctx, Schedule{Name: "还没到", Enabled: true, Cron: "* * * * *", NextRunAt: now.Add(time.Hour)}); err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if _, err := s.CreateSchedule(ctx, Schedule{Name: "已停用", Enabled: false, Cron: "* * * * *", NextRunAt: now.Add(-time.Minute)}); err != nil {
		t.Fatalf("创建失败: %v", err)
	}

	items, err := s.DueSchedules(ctx, now)
	if err != nil {
		t.Fatalf("读取到点任务失败: %v", err)
	}
	if len(items) != 1 || items[0].ID != due.ID {
		t.Fatalf("只应返回启用且到点的任务，实际 %d 条", len(items))
	}
}

func TestUpdateAndDeleteSchedule(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	created, err := s.CreateSchedule(ctx, Schedule{
		Name: "原名称", Enabled: true, Cron: "0 9 * * *",
		CheckItems: []string{ItemAI}, NextRunAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}

	created.Name = "改后名称"
	created.Cron = "0 10 * * 1"
	created.Enabled = false
	created.LastStatus = "started"
	created.LastRunID = "run_1"
	created.MisfireMerged = 3
	ranAt := time.Now().UTC().Truncate(time.Second)
	created.LastRunAt = &ranAt
	updated, err := s.UpdateSchedule(ctx, created)
	if err != nil {
		t.Fatalf("更新失败: %v", err)
	}
	if updated.Name != "改后名称" || updated.Cron != "0 10 * * 1" || updated.Enabled {
		t.Fatalf("更新未生效: %+v", updated)
	}
	reread, err := s.GetSchedule(ctx, created.ID)
	if err != nil {
		t.Fatalf("回读失败: %v", err)
	}
	if reread.LastStatus != "started" || reread.LastRunID != "run_1" || reread.LastRunAt == nil {
		t.Fatalf("上次执行结果未落库: %+v", reread)
	}
	if reread.MisfireMerged != 3 {
		t.Fatalf("合并次数应落库，实际 %d", reread.MisfireMerged)
	}

	if err := s.DeleteSchedule(ctx, created.ID); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	if _, err := s.GetSchedule(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("删除后应返回 ErrNotFound，实际 %v", err)
	}
	if err := s.DeleteSchedule(ctx, created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("重复删除应返回 ErrNotFound，实际 %v", err)
	}
}

func TestUpdateMissingScheduleReturnsNotFound(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	_, err := s.UpdateSchedule(ctx, Schedule{
		ID: "sch_missing", Name: "不存在", Cron: "0 9 * * *", NextRunAt: time.Now().Add(time.Hour),
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("更新不存在的任务应返回 ErrNotFound，实际 %v", err)
	}
}
