package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// RestorePlan 是一次「全有或全无」的恢复计划：设置文档、推荐门槛、定时任务
// 必须在同一个事务里换掉。
//
// v1 审查指出的缺陷：恢复是先存设置、再逐条删任务、再逐条建任务，任何一步失败
// 都会留下一半新一半旧的数据；而备份本身又漏了独立存储的评分门槛。
type RestorePlan struct {
	// SettingsKey / SettingsDoc 是设置文档（settings 表的一行）；Doc 为空表示不动设置。
	SettingsKey string
	SettingsDoc string
	// Thresholds 为 nil 表示这份备份没有门槛，保持原值。
	Thresholds *Thresholds
	// Schedules 会整体替换现有定时任务。
	Schedules []Schedule
}

// applyRestoreScheduleHook 是**测试专用**钩子：在第 index 条任务插入前触发，
// 返回错误则模拟该次写入失败并整体回滚。生产代码永远为 nil，零开销。
var applyRestoreScheduleHook func(index int) error

// ApplyRestore 在单个事务里执行整份恢复；任何一步失败都整体回滚。
func (s *Store) ApplyRestore(ctx context.Context, plan RestorePlan) (int, error) {
	if len(plan.Schedules) > 0 && plan.SettingsDoc == "" {
		return 0, errors.New("store: 恢复计划缺少设置文档")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: 开启恢复事务失败: %w", err)
	}
	rollback := func(cause error) (int, error) {
		_ = tx.Rollback()
		return 0, cause
	}

	if plan.SettingsDoc != "" {
		if plan.SettingsKey == "" {
			return rollback(errors.New("store: 恢复计划缺少设置键名"))
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			plan.SettingsKey, plan.SettingsDoc, nowText()); err != nil {
			return rollback(fmt.Errorf("store: 写入设置失败: %w", err))
		}
	}

	if plan.Thresholds != nil {
		if err := plan.Thresholds.Validate(); err != nil {
			return rollback(fmt.Errorf("store: 备份里的推荐门槛不合法: %w", err))
		}
		payload, err := json.Marshal(*plan.Thresholds)
		if err != nil {
			return rollback(fmt.Errorf("store: 序列化推荐门槛失败: %w", err))
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			thresholdsKey, string(payload), nowText()); err != nil {
			return rollback(fmt.Errorf("store: 写入推荐门槛失败: %w", err))
		}
	}

	existing, err := tx.QueryContext(ctx, `SELECT COUNT(*) FROM schedules`)
	if err != nil {
		return rollback(fmt.Errorf("store: 统计待替换任务失败: %w", err))
	}
	replaced := 0
	if existing.Next() {
		if err := existing.Scan(&replaced); err != nil {
			_ = existing.Close()
			return rollback(fmt.Errorf("store: 统计待替换任务失败: %w", err))
		}
	}
	_ = existing.Close()
	if _, err := tx.ExecContext(ctx, `DELETE FROM schedules`); err != nil {
		return rollback(fmt.Errorf("store: 清空定时任务失败: %w", err))
	}

	now := time.Now()
	for index, item := range plan.Schedules {
		if applyRestoreScheduleHook != nil {
			if err := applyRestoreScheduleHook(index); err != nil {
				return rollback(fmt.Errorf("store: 恢复定时任务失败: %w", err))
			}
		}
		encoded, err := json.Marshal(item.CheckItems)
		if err != nil {
			return rollback(fmt.Errorf("store: 序列化检查项失败: %w", err))
		}
		if item.ID == "" {
			item.ID = NewID("sch")
		}
		scope := item.Scope
		if scope == "" {
			scope = ScopeAllNodes
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schedules (id, name, enabled, cron, check_items, scope, next_run_at,
				pending_run_at, last_run_at, last_run_id, last_status, last_error,
				misfire_merged, created_at, updated_at)
			 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			item.ID, item.Name, boolInt(item.Enabled), item.Cron, string(encoded), scope,
			item.NextRunAt.UTC().Format(time.RFC3339Nano), nil, nil, nil, nil, nil, 0,
			now.UTC().Format(time.RFC3339Nano), now.UTC().Format(time.RFC3339Nano)); err != nil {
			return rollback(fmt.Errorf("store: 恢复定时任务失败: %w", err))
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: 提交恢复事务失败: %w", err)
	}
	return replaced, nil
}
