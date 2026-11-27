package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func openGuardStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func newGuardSchedule(t *testing.T, st *Store, cron string, next time.Time) Schedule {
	t.Helper()
	item, err := st.CreateSchedule(context.Background(), Schedule{
		Name: "原值", Enabled: true, Cron: cron,
		CheckItems: []string{ItemAI}, Scope: ScopeAllNodes, NextRunAt: next,
	})
	if err != nil {
		t.Fatalf("创建任务失败: %v", err)
	}
	return item
}

// 过期快照的 CAS 凭据：并发停用后条件必须落空，且一行都不能被改动。
func TestAdvanceScheduleGuardRejectsConcurrentDisable(t *testing.T) {
	ctx := context.Background()
	st := openGuardStore(t)
	next := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	item := newGuardSchedule(t, st, "* * * * *", next)
	guard := ScheduleGuard{ID: item.ID, NextRunAt: next, Cron: item.Cron}

	// 模拟并发停用（API 的字段级编辑：清欠账、不动 next_run_at）。
	disabled, err := st.ApplyScheduleEdit(ctx, item.ID, ScheduleEdit{
		Name: item.Name, Enabled: false, Cron: item.Cron,
		CheckItems: item.CheckItems, Scope: item.Scope, ClearPending: true,
	})
	if err != nil {
		t.Fatalf("并发停用失败: %v", err)
	}
	if disabled.Enabled {
		t.Fatal("停用未生效")
	}

	applied, err := st.AdvanceSchedule(ctx, guard, next.Add(time.Minute), next, 3)
	if err != nil {
		t.Fatalf("条件更新不应报错: %v", err)
	}
	if applied {
		t.Fatal("并发停用后过期快照必须被拒绝")
	}
	final, err := st.GetSchedule(ctx, item.ID)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if final.Enabled {
		t.Fatal("过期快照把任务复活成启用")
	}
	if !final.NextRunAt.Equal(next) {
		t.Fatalf("过期快照改了 next_run_at，实际 %s", final.NextRunAt)
	}
	if final.MisfireMerged != 0 {
		t.Fatalf("过期快照改了合并计数，实际 %d", final.MisfireMerged)
	}
}

// 并发改 Cron / 重排 next_run_at 后，旧 guard 也必须落空。
func TestAdvanceScheduleGuardRejectsConcurrentCronEdit(t *testing.T) {
	ctx := context.Background()
	st := openGuardStore(t)
	next := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	item := newGuardSchedule(t, st, "0 9 * * *", next)
	guard := ScheduleGuard{ID: item.ID, NextRunAt: next, Cron: item.Cron}

	rearmed := next.Add(24 * time.Hour)
	if _, err := st.ApplyScheduleEdit(ctx, item.ID, ScheduleEdit{
		Name: "改过频率", Enabled: true, Cron: "0 10 * * *",
		CheckItems: item.CheckItems, Scope: item.Scope, NextRunAt: &rearmed, ClearPending: true,
	}); err != nil {
		t.Fatalf("并发改频率失败: %v", err)
	}
	applied, err := st.AdvanceSchedule(ctx, guard, next.Add(time.Hour), next, 1)
	if err != nil || applied {
		t.Fatalf("并发改频率后旧快照应被拒绝，applied=%v err=%v", applied, err)
	}
	final, _ := st.GetSchedule(ctx, item.ID)
	if final.Cron != "0 10 * * *" || !final.NextRunAt.Equal(rearmed) {
		t.Fatalf("旧快照覆盖了并发编辑，实际 cron=%q next=%s", final.Cron, final.NextRunAt)
	}
}

// 并发删除后，过期快照既不复活也不报错。
func TestAdvanceScheduleGuardRejectsDeletedRow(t *testing.T) {
	ctx := context.Background()
	st := openGuardStore(t)
	next := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	item := newGuardSchedule(t, st, "* * * * *", next)
	guard := ScheduleGuard{ID: item.ID, NextRunAt: next, Cron: item.Cron}

	if err := st.DeleteSchedule(ctx, item.ID); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	applied, err := st.AdvanceSchedule(ctx, guard, next.Add(time.Minute), next, 1)
	if err != nil {
		t.Fatalf("删除后条件更新不应报错，实际 %v", err)
	}
	if applied {
		t.Fatal("已删除的行不应被过期快照写回")
	}
	if _, err := st.GetSchedule(ctx, item.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("删除后应仍是 not found，实际 %v", err)
	}
}

// 欠账被并发清掉时，触发结果不得用旧快照回写。
func TestRecordScheduleTriggerGuardRejectsClearedPending(t *testing.T) {
	ctx := context.Background()
	st := openGuardStore(t)
	next := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	item := newGuardSchedule(t, st, "* * * * *", next)
	guard := ScheduleGuard{ID: item.ID, NextRunAt: next, Cron: item.Cron}
	pendingAt := next.Add(10 * time.Second)

	applied, err := st.AdvanceSchedule(ctx, guard, next.Add(time.Minute), pendingAt, 2)
	if err != nil || !applied {
		t.Fatalf("推进应成功，applied=%v err=%v", applied, err)
	}
	withPending, err := st.GetSchedule(ctx, item.ID)
	if err != nil || withPending.PendingAt == nil {
		t.Fatalf("欠账应落库: %v %+v", err, withPending)
	}
	staleGuard := ScheduleGuard{
		ID: item.ID, NextRunAt: withPending.NextRunAt, Cron: item.Cron,
		PendingAt: withPending.PendingAt,
	}

	// 并发停用把欠账清掉。
	if _, err := st.ApplyScheduleEdit(ctx, item.ID, ScheduleEdit{
		Name: item.Name, Enabled: false, Cron: item.Cron,
		CheckItems: item.CheckItems, Scope: item.Scope, ClearPending: true,
	}); err != nil {
		t.Fatalf("并发停用失败: %v", err)
	}
	applied, err = st.RecordScheduleTrigger(ctx, staleGuard, time.Now(), "run", "started", "")
	if err != nil {
		t.Fatalf("条件回写不应报错: %v", err)
	}
	if applied {
		t.Fatal("欠账已被并发清掉，旧触发结果必须被拒绝")
	}
	final, _ := st.GetSchedule(ctx, item.ID)
	if final.Enabled || final.LastRunID != "" || final.LastRunAt != nil {
		t.Fatalf("旧触发结果覆盖了并发停用，实际 %+v", final)
	}
	if final.MisfireMerged != 2 {
		t.Fatalf("合并计数应保留，实际 %d", final.MisfireMerged)
	}
}

// 只改名字的 API 编辑不能碰调度器刚推进的 next_run_at / 欠账 / 合并计数。
func TestApplyScheduleEditPreservesSchedulerOwnedColumns(t *testing.T) {
	ctx := context.Background()
	st := openGuardStore(t)
	next := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	item := newGuardSchedule(t, st, "* * * * *", next)
	guard := ScheduleGuard{ID: item.ID, NextRunAt: next, Cron: item.Cron}
	advanced := next.Add(time.Minute)
	pendingAt := next.Add(5 * time.Second)
	if applied, err := st.AdvanceSchedule(ctx, guard, advanced, pendingAt, 4); err != nil || !applied {
		t.Fatalf("推进应成功，applied=%v err=%v", applied, err)
	}

	edited, err := st.ApplyScheduleEdit(ctx, item.ID, ScheduleEdit{
		Name: "只是改名", Enabled: true, Cron: item.Cron,
		CheckItems: item.CheckItems, Scope: ScopeAIAvailable,
		NextRunAt: nil, ClearPending: false,
	})
	if err != nil {
		t.Fatalf("改名失败: %v", err)
	}
	if edited.Name != "只是改名" || edited.Scope != ScopeAIAvailable {
		t.Fatalf("用户编辑未生效: %+v", edited)
	}
	if !edited.NextRunAt.Equal(advanced) {
		t.Fatalf("改名不得覆盖 next_run_at，实际 %s（应 %s）", edited.NextRunAt, advanced)
	}
	if edited.PendingAt == nil || !edited.PendingAt.Equal(pendingAt) {
		t.Fatalf("改名不得清掉欠账，实际 %v", edited.PendingAt)
	}
	if edited.MisfireMerged != 4 {
		t.Fatalf("改名不得清掉合并计数，实际 %d", edited.MisfireMerged)
	}
}

// 手动「立即执行」只写 last_* / next_run_at，不覆盖用户可编辑列与欠账。
func TestRecordManualScheduleRunPreservesEditableColumns(t *testing.T) {
	ctx := context.Background()
	st := openGuardStore(t)
	next := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	item := newGuardSchedule(t, st, "0 9 * * *", next)
	guard := ScheduleGuard{ID: item.ID, NextRunAt: next, Cron: item.Cron}
	if applied, err := st.AdvanceSchedule(ctx, guard, next, next, 0); err != nil || !applied {
		t.Fatalf("推进应成功，applied=%v err=%v", applied, err)
	}
	if _, err := st.ApplyScheduleEdit(ctx, item.ID, ScheduleEdit{
		Name: "并发改名", Enabled: true, Cron: item.Cron,
		CheckItems: item.CheckItems, Scope: ScopeAIAvailable,
	}); err != nil {
		t.Fatalf("并发改名失败: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	manualNext := now.Add(2 * time.Hour)
	updated, err := st.RecordManualScheduleRun(ctx, item.ID, now, &manualNext, item.Cron, "run-manual", "started", "")
	if err != nil {
		t.Fatalf("手动触发回写失败: %v", err)
	}
	if updated.Name != "并发改名" || updated.Scope != ScopeAIAvailable || !updated.Enabled {
		t.Fatalf("手动触发覆盖了并发编辑，实际 %+v", updated)
	}
	if updated.LastRunID != "run-manual" || !updated.NextRunAt.Equal(manualNext) {
		t.Fatalf("手动触发状态未落库，实际 %+v", updated)
	}
}

// 手动运行的执行窗口内并发改频：旧 Cron 算出的 next_run_at 不得覆盖
// PATCH 刚写入的新值（官方 review 返工项）。last_* 仍要如实落库。
func TestRecordManualScheduleRunKeepsConcurrentCronEdit(t *testing.T) {
	ctx := context.Background()
	st := openGuardStore(t)
	oldNext := time.Now().UTC().Truncate(time.Second).Add(time.Hour)
	item := newGuardSchedule(t, st, "0 9 * * *", oldNext)
	oldCron := item.Cron

	// 立即执行已在运行：它按读取时的旧 Cron 预计算了 next。
	manualReadAt := time.Now().UTC().Truncate(time.Second)
	staleNext := manualReadAt.Add(23 * time.Hour) // 旧 Cron「0 9」算出的次日 09:00

	// 并发 PATCH：改频并写入新 next（与 API handleUpdateSchedule 同一入口）。
	editAt := manualReadAt.Add(time.Minute)
	newNext := editAt.Add(2 * time.Hour)
	edited, err := st.ApplyScheduleEdit(ctx, item.ID, ScheduleEdit{
		Name: item.Name, Enabled: true, Cron: "0 10 * * *",
		CheckItems: item.CheckItems, Scope: item.Scope, NextRunAt: &newNext,
	})
	if err != nil {
		t.Fatalf("并发改频失败: %v", err)
	}
	if edited.Cron != "0 10 * * *" || !edited.NextRunAt.Equal(newNext) {
		t.Fatalf("并发改频未生效：cron=%s next=%s", edited.Cron, edited.NextRunAt)
	}

	// 手动运行结束：以旧 Cron 凭据回写，next 必须保持并发编辑的新值。
	updated, err := st.RecordManualScheduleRun(ctx, item.ID, editAt, &staleNext,
		oldCron, "run-manual-stale", "started", "")
	if err != nil {
		t.Fatalf("手动触发回写失败: %v", err)
	}
	if updated.Cron != "0 10 * * *" {
		t.Fatalf("并发改频被覆盖，cron=%s", updated.Cron)
	}
	if !updated.NextRunAt.Equal(newNext) {
		t.Fatalf("旧 Cron 的 next 覆盖了新 next_run_at：got=%s want=%s", updated.NextRunAt, newNext)
	}
	if updated.LastRunID != "run-manual-stale" || !updated.LastRunAt.Equal(editAt) {
		t.Fatalf("手动运行结果未如实落库，实际 %+v", updated)
	}

	// 对照：Cron 未变（凭据吻合）时 next 照常写回，正常节奏不受守卫影响。
	sameNext := editAt.Add(3 * time.Hour)
	again, err := st.RecordManualScheduleRun(ctx, item.ID, editAt, &sameNext,
		"0 10 * * *", "run-manual-fresh", "started", "")
	if err != nil {
		t.Fatalf("同 Cron 回写失败: %v", err)
	}
	if !again.NextRunAt.Equal(sameNext) {
		t.Fatalf("同 Cron 的 next 应正常写回：got=%s want=%s", again.NextRunAt, sameNext)
	}
}

// ApplyScheduleEditCAS 的 version 乐观锁语义：过期凭据落空且不改动行内
// 任何列；凭据吻合时正常写回；整行消失时 applied=false 由调用方重读分辨。
func TestApplyScheduleEditCASRejectsStaleVersion(t *testing.T) {
	ctx := context.Background()
	st := openGuardStore(t)
	item := newGuardSchedule(t, st, "0 9 * * *", time.Now().Add(time.Hour))
	stale := item.Version

	// 先提交一次合法编辑，推进 version。
	first, err := st.ApplyScheduleEdit(ctx, item.ID, ScheduleEdit{
		Name: "第一次改名", Enabled: true, Cron: item.Cron,
		CheckItems: item.CheckItems, Scope: item.Scope,
	})
	if err != nil {
		t.Fatalf("第一次编辑失败: %v", err)
	}

	// 用过期凭据（创建时的 version）重放：必须落空，且行内容保持第一次的值。
	applied, _, err := st.ApplyScheduleEditCAS(ctx, item.ID, stale, ScheduleEdit{
		Name: "过期重放", Enabled: false, Cron: item.Cron,
		CheckItems: item.CheckItems, Scope: item.Scope,
	})
	if err != nil {
		t.Fatalf("CAS 落空不应报错: %v", err)
	}
	if applied {
		t.Fatal("过期凭据不该写回")
	}
	current, err := st.GetSchedule(ctx, item.ID)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if current.Name != "第一次改名" || !current.Enabled {
		t.Fatalf("过期重放污染了行内容: %+v", current)
	}

	// 凭据吻合（第一次编辑后的 version）时正常写回。
	applied, updated, err := st.ApplyScheduleEditCAS(ctx, item.ID, first.Version, ScheduleEdit{
		Name: "凭据吻合改名", Enabled: true, Cron: item.Cron,
		CheckItems: item.CheckItems, Scope: item.Scope,
	})
	if err != nil || !applied {
		t.Fatalf("凭据吻合应写回: applied=%v err=%v", applied, err)
	}
	if updated.Name != "凭据吻合改名" {
		t.Fatalf("CAS 写回未生效: %+v", updated)
	}

	// 整行删除后凭据必然落空，调用方重读会得到 ErrNotFound。
	if err := st.DeleteSchedule(ctx, item.ID); err != nil {
		t.Fatalf("删除失败: %v", err)
	}
	applied, _, err = st.ApplyScheduleEditCAS(ctx, item.ID, updated.Version, ScheduleEdit{
		Name: "复活尝试", Enabled: true, Cron: item.Cron,
		CheckItems: item.CheckItems, Scope: item.Scope,
	})
	if err != nil || applied {
		t.Fatalf("已删除行的 CAS 应落空: applied=%v err=%v", applied, err)
	}
}

// 同 updated_at 碰撞（官方 v3 review 返工项）：updated_at 是业务时间戳，两次
// 提交落在同一时钟粒度时凭据不变，v3 的 updated_at CAS 会漏判并发提交。
// version 是纯递增计数器，碰撞场景下必然变化。这里用直接 SQL 构造确定性
// 碰撞——并发提交保持 updated_at 原文不变、只递增 version——证明 version
// 凭据能拦住 updated_at 凭据拦不住的提交。
func TestApplyScheduleEditCASRejectsSameUpdatedAtCollision(t *testing.T) {
	ctx := context.Background()
	st := openGuardStore(t)
	item := newGuardSchedule(t, st, "0 9 * * *", time.Now().Add(time.Hour))

	first, err := st.ApplyScheduleEdit(ctx, item.ID, ScheduleEdit{
		Name: "第一次改名", Enabled: true, Cron: item.Cron,
		CheckItems: item.CheckItems, Scope: item.Scope,
	})
	if err != nil {
		t.Fatalf("第一次编辑失败: %v", err)
	}

	// 构造碰撞提交：并发写 enabled=0 并递增 version，updated_at 保持原文。
	if _, err := st.db.ExecContext(ctx,
		`UPDATE schedules SET enabled = 0, version = version + 1 WHERE id = ?`, item.ID); err != nil {
		t.Fatalf("构造碰撞提交失败: %v", err)
	}
	collided, err := st.GetSchedule(ctx, item.ID)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if collided.UpdatedAt.Equal(first.UpdatedAt) == false {
		t.Fatalf("前置条件失败：碰撞提交必须保持 updated_at 不变，实际 %s -> %s",
			first.UpdatedAt, collided.UpdatedAt)
	}
	if collided.Enabled {
		t.Fatal("前置条件失败：碰撞提交应已停用")
	}

	// v3 语义下 updated_at 凭据在这里会误判通过；version 凭据必须落空。
	applied, _, err := st.ApplyScheduleEditCAS(ctx, item.ID, first.Version, ScheduleEdit{
		Name: "碰撞重放", Enabled: true, Cron: item.Cron,
		CheckItems: item.CheckItems, Scope: item.Scope,
	})
	if err != nil {
		t.Fatalf("CAS 落空不应报错: %v", err)
	}
	if applied {
		t.Fatal("同 updated_at 碰撞下的过期 version 凭据不该写回")
	}
	afterMiss, err := st.GetSchedule(ctx, item.ID)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if afterMiss.Enabled {
		t.Fatalf("碰撞提交被过期重放复活: %+v", afterMiss)
	}

	// 凭据吻合（碰撞提交后的 version）时正常写回，版本单调递增。
	applied, updated, err := st.ApplyScheduleEditCAS(ctx, item.ID, collided.Version, ScheduleEdit{
		Name: "凭据吻合改名", Enabled: false, Cron: item.Cron,
		CheckItems: item.CheckItems, Scope: item.Scope,
	})
	if err != nil || !applied {
		t.Fatalf("凭据吻合应写回: applied=%v err=%v", applied, err)
	}
	if updated.Version <= collided.Version {
		t.Fatalf("version 未单调递增: %d -> %d", collided.Version, updated.Version)
	}
}

// 碰撞形态一：改名 PATCH vs 并发停用，且并发提交与 A 读到的 updated_at 相同。
// 复现 handler 的重读-重放序列：旧 version 凭据落空 → 重读最新行 → 只重放
// 明确提交的改名 → 最终仍停用，任务不被过期快照复活。
func TestConcurrentDisableWithSameUpdatedAtSurvivesRenameReplay(t *testing.T) {
	ctx := context.Background()
	st := openGuardStore(t)
	item := newGuardSchedule(t, st, "0 9 * * *", time.Now().Add(time.Hour))
	readVersion := item.Version

	// 并发停用与 A 的读取同时钟粒度：updated_at 保持原文，version 递增。
	if _, err := st.db.ExecContext(ctx,
		`UPDATE schedules SET enabled = 0, version = version + 1 WHERE id = ?`, item.ID); err != nil {
		t.Fatalf("构造碰撞停用失败: %v", err)
	}

	// A 以读取时的 version 凭据写回：必须落空（updated_at 凭据会漏判）。
	applied, _, err := st.ApplyScheduleEditCAS(ctx, item.ID, readVersion, ScheduleEdit{
		Name: "改名后", Enabled: true, Cron: item.Cron,
		CheckItems: item.CheckItems, Scope: item.Scope,
	})
	if err != nil || applied {
		t.Fatalf("过期 version 凭据应落空: applied=%v err=%v", applied, err)
	}

	// handler 重读最新行：enabled=false，重放只提交的 name，enabled 取最新值。
	fresh, err := st.GetSchedule(ctx, item.ID)
	if err != nil {
		t.Fatalf("重读失败: %v", err)
	}
	applied, updated, err := st.ApplyScheduleEditCAS(ctx, item.ID, fresh.Version, ScheduleEdit{
		Name: "改名后", Enabled: fresh.Enabled, Cron: fresh.Cron,
		CheckItems: fresh.CheckItems, Scope: fresh.Scope,
	})
	if err != nil || !applied {
		t.Fatalf("重放应成功: applied=%v err=%v", applied, err)
	}
	if updated.Enabled {
		t.Fatalf("重放复活了并发停用: %+v", updated)
	}
	if updated.Name != "改名后" {
		t.Fatalf("改名未落库: %s", updated.Name)
	}
}

// 碰撞形态二：改名 PATCH vs 并发改频，并发提交与 A 读到的 updated_at 相同。
// A 重放后必须保留并发提交的新 Cron 与 next_run_at。
func TestConcurrentCronChangeWithSameUpdatedAtSurvivesRenameReplay(t *testing.T) {
	ctx := context.Background()
	st := openGuardStore(t)
	item := newGuardSchedule(t, st, "0 9 * * *", time.Now().Add(time.Hour))
	readVersion := item.Version

	// 并发改频与 A 的读取同时钟粒度：cron/next 更新、version 递增、updated_at 原文。
	bNext := time.Now().UTC().Truncate(time.Second).Add(2 * time.Hour)
	if _, err := st.db.ExecContext(ctx,
		`UPDATE schedules SET cron = '0 10 * * *', next_run_at = ?, version = version + 1 WHERE id = ?`,
		scheduleTimeText(bNext), item.ID); err != nil {
		t.Fatalf("构造碰撞改频失败: %v", err)
	}

	applied, _, err := st.ApplyScheduleEditCAS(ctx, item.ID, readVersion, ScheduleEdit{
		Name: "改名后", Enabled: true, Cron: item.Cron,
		CheckItems: item.CheckItems, Scope: item.Scope,
	})
	if err != nil || applied {
		t.Fatalf("过期 version 凭据应落空: applied=%v err=%v", applied, err)
	}

	// handler 重读：merged.Cron 取最新行（A 未提交 Cron），NextRunAt 不动。
	fresh, err := st.GetSchedule(ctx, item.ID)
	if err != nil {
		t.Fatalf("重读失败: %v", err)
	}
	applied, updated, err := st.ApplyScheduleEditCAS(ctx, item.ID, fresh.Version, ScheduleEdit{
		Name: "改名后", Enabled: fresh.Enabled, Cron: fresh.Cron,
		CheckItems: fresh.CheckItems, Scope: fresh.Scope,
	})
	if err != nil || !applied {
		t.Fatalf("重放应成功: applied=%v err=%v", applied, err)
	}
	if updated.Cron != "0 10 * * *" {
		t.Fatalf("重放覆盖了并发改频: %s", updated.Cron)
	}
	if !updated.NextRunAt.Equal(bNext) {
		t.Fatalf("next_run_at 被重放覆盖: got=%s want=%s", updated.NextRunAt, bNext)
	}
	if updated.Name != "改名后" {
		t.Fatalf("改名未落库: %s", updated.Name)
	}
}
