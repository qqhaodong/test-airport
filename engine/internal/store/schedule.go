package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// 检查项与检查范围的取值，与 PRD 5.1.7（2）① 弹窗字段一一对应。
const (
	ItemAI        = "ai"
	ItemStreaming = "streaming"
	ItemPurity    = "purity"
	ItemSpeed     = "speed"

	ScopeAllNodes    = "all"
	ScopeAIAvailable = "ai-available"
)

// Schedule 是定时检查任务的持久化表示（M5）。
//
// 与 PRD 一致的三件事必须落库：
//   - cron：五段式执行频率（「每天 09:00」这类预设最终都写成 Cron）；
//   - check_items：本次要跑哪些检查维度；
//   - scope：检查范围为全部节点还是仅 AI 可用节点。
//
// next_run_at 与 last_* 同样落库：重启后要能续跑，也要能说明上次结果。
type Schedule struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Enabled    bool      `json:"enabled"`
	Cron       string    `json:"cron"`
	CheckItems []string  `json:"checkItems"`
	Scope      string    `json:"scope"`
	NextRunAt  time.Time `json:"nextRunAt"`
	// PendingAt 非空表示「这条任务欠一次执行，还没交给检查队列」。
	//
	// 它与 NextRunAt 是两件事：NextRunAt 是下次该跑的时刻，PendingAt 是已经
	// 到期但尚未执行。队列忙时装的是它，所以进程重启也不会把这次触发弄丢。
	PendingAt     *time.Time `json:"pendingAt,omitempty"`
	LastRunAt     *time.Time `json:"lastRunAt,omitempty"`
	LastRunID     string     `json:"lastRunId,omitempty"`
	LastStatus    string     `json:"lastStatus,omitempty"`
	LastError     string     `json:"lastError,omitempty"`
	MisfireMerged int        `json:"misfireMerged"`
	// Coverage 是当前范围实际覆盖的节点数（表30 任务行「范围 + 覆盖数」）。
	// 由 API 在读取时按最新检查结果计算，不落库——它随节点与检查结果变化。
	Coverage int `json:"coverage"`
	// Version 是行级单调递增计数器（v10 迁移引入），每条写路径 +1。它是
	// PATCH 乐观锁的 CAS 凭据：任何并发提交必然改变 version，而 updated_at
	// 是业务时间戳，同一时钟粒度内的两次提交无法用它区分。
	Version   int64     `json:"version"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

const scheduleColumns = `id, name, enabled, cron, check_items, scope, next_run_at, pending_run_at,
	last_run_at, last_run_id, last_status, last_error, misfire_merged, created_at, updated_at, version`

func scanSchedule(scanner interface{ Scan(...any) error }) (Schedule, error) {
	var (
		item      Schedule
		enabled   int
		items     string
		nextRun   string
		pending   sql.NullString
		lastRun   sql.NullString
		lastID    sql.NullString
		lastState sql.NullString
		lastErr   sql.NullString
		created   string
		updated   string
		version   int64
	)
	if err := scanner.Scan(&item.ID, &item.Name, &enabled, &item.Cron, &items, &item.Scope,
		&nextRun, &pending, &lastRun, &lastID, &lastState, &lastErr, &item.MisfireMerged,
		&created, &updated, &version); err != nil {
		return Schedule{}, err
	}
	item.Enabled = enabled == 1
	item.Version = version
	item.NextRunAt = parseTime(nextRun)
	item.CreatedAt = parseTime(created)
	item.UpdatedAt = parseTime(updated)
	if pending.Valid {
		value := parseTime(pending.String)
		if !value.IsZero() {
			item.PendingAt = &value
		}
	}
	if lastRun.Valid {
		value := parseTime(lastRun.String)
		if !value.IsZero() {
			item.LastRunAt = &value
		}
	}
	item.LastRunID = lastID.String
	item.LastStatus = lastState.String
	item.LastError = lastErr.String
	item.CheckItems = []string{}
	if strings.TrimSpace(items) != "" {
		_ = json.Unmarshal([]byte(items), &item.CheckItems)
	}
	if item.CheckItems == nil {
		item.CheckItems = []string{}
	}
	return item, nil
}

// CreateSchedule 新建定时任务。NextRunAt 由调用方按 Cron + 系统时区算好：
// store 不解析 Cron，避免「持久化层偷偷改口径」。
func (s *Store) CreateSchedule(ctx context.Context, item Schedule) (Schedule, error) {
	if strings.TrimSpace(item.Name) == "" {
		return Schedule{}, errors.New("store: 任务名称不能为空")
	}
	if strings.TrimSpace(item.Cron) == "" {
		return Schedule{}, errors.New("store: Cron 表达式不能为空")
	}
	if item.NextRunAt.IsZero() {
		return Schedule{}, errors.New("store: 必须给出下次执行时间")
	}
	now := time.Now()
	if item.ID == "" {
		item.ID = NewID("sch")
	}
	if strings.TrimSpace(item.Scope) == "" {
		item.Scope = ScopeAllNodes
	}
	item.CreatedAt = now
	item.UpdatedAt = now
	encoded, err := json.Marshal(item.CheckItems)
	if err != nil {
		return Schedule{}, fmt.Errorf("store: 序列化检查项失败: %w", err)
	}
	item.Version = 0
	_, err = s.db.ExecContext(ctx,
		`INSERT INTO schedules (`+scheduleColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		item.ID, item.Name, boolInt(item.Enabled), item.Cron, string(encoded), item.Scope,
		item.NextRunAt.UTC().Format(time.RFC3339Nano), nil, nil, nil, nil, nil, 0,
		item.CreatedAt.UTC().Format(time.RFC3339Nano), item.UpdatedAt.UTC().Format(time.RFC3339Nano),
		item.Version)
	if err != nil {
		return Schedule{}, fmt.Errorf("store: 创建定时任务失败: %w", err)
	}
	return item, nil
}

// ListSchedules 按下次执行时间升序列出全部任务。
//
// 时间列存的是 RFC3339Nano 文本，小数位末尾的 0 会被去掉，所以文本的字典序
// 不等于时间先后：同一秒内 .100001Z 会排到更早的 .1Z 前面。SQLite 比较的是
// 文本，因此不在 SQL 里排序，读出并解析后按真实时间排。落库格式与 CAS 的
// 比较方式都不变，既有数据库里的行不需要迁移。
func (s *Store) ListSchedules(ctx context.Context) ([]Schedule, error) {
	return BackupReader{db: s.db}.ListSchedules(ctx)
}

func (s BackupReader) ListSchedules(ctx context.Context) ([]Schedule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+scheduleColumns+` FROM schedules`)
	if err != nil {
		return nil, fmt.Errorf("store: 读取定时任务失败: %w", err)
	}
	defer rows.Close()
	items := make([]Schedule, 0)
	for rows.Next() {
		item, err := scanSchedule(rows)
		if err != nil {
			return nil, fmt.Errorf("store: 解析定时任务失败: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 读取定时任务失败: %w", err)
	}
	slices.SortStableFunc(items, compareScheduleNextRun)
	return items, nil
}

// compareScheduleNextRun 是「下次执行时间升序」的真实时间序。
func compareScheduleNextRun(a, b Schedule) int {
	if order := a.NextRunAt.Compare(b.NextRunAt); order != 0 {
		return order
	}
	return compareSameInstant(a, b)
}

// compareSameInstant 给同一时刻的任务定序：先按创建时间，再按 ID。ID 唯一，
// 所以这是一个全序——两个时刻相同的任务不会随读取次数互换位置。
func compareSameInstant(a, b Schedule) int {
	if order := a.CreatedAt.Compare(b.CreatedAt); order != 0 {
		return order
	}
	return strings.Compare(a.ID, b.ID)
}

// compareSchedulePending 是「欠下时间先进先出」的真实时间序。欠下时间解析
// 不出来的行（PendingAt 为空）排在最后：它本来就无法通过 RecordScheduleTrigger
// 销账，不能挡在有效欠账前面。
func compareSchedulePending(a, b Schedule) int {
	switch {
	case a.PendingAt == nil && b.PendingAt == nil:
	case a.PendingAt == nil:
		return 1
	case b.PendingAt == nil:
		return -1
	default:
		if order := a.PendingAt.Compare(*b.PendingAt); order != 0 {
			return order
		}
	}
	return compareSameInstant(a, b)
}

// GetSchedule 读取单个任务。
func (s *Store) GetSchedule(ctx context.Context, id string) (Schedule, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+scheduleColumns+` FROM schedules WHERE id = ?`, id)
	item, err := scanSchedule(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Schedule{}, ErrNotFound
	}
	if err != nil {
		return Schedule{}, fmt.Errorf("store: 读取定时任务失败: %w", err)
	}
	return item, nil
}

// UpdateSchedule 覆盖可编辑字段与执行状态。
//
// 注意：这是**整行覆盖**的历史接口，只允许没有并发的调用方（单元测试、离线
// 数据迁移）使用。生产路径一律不用它：
//   - 调度器 advance / drain → AdvanceSchedule / RecordScheduleTrigger /
//     DisableBrokenSchedule（带 CAS 条件的字段级更新）；
//   - API PATCH / 立即执行 → ApplyScheduleEdit / RecordManualScheduleRun
//     （只写自己拥有的列）。
//
// 否则读快照与写回之间的并发停用、编辑、删除会被旧对象覆盖或复活。
func (s *Store) UpdateSchedule(ctx context.Context, item Schedule) (Schedule, error) {
	if strings.TrimSpace(item.Cron) == "" {
		return Schedule{}, errors.New("store: Cron 表达式不能为空")
	}
	if item.NextRunAt.IsZero() {
		return Schedule{}, errors.New("store: 必须给出下次执行时间")
	}
	encoded, err := json.Marshal(item.CheckItems)
	if err != nil {
		return Schedule{}, fmt.Errorf("store: 序列化检查项失败: %w", err)
	}
	var lastRun any
	if item.LastRunAt != nil {
		lastRun = item.LastRunAt.UTC().Format(time.RFC3339Nano)
	}
	var pending any
	if item.PendingAt != nil && !item.PendingAt.IsZero() {
		pending = item.PendingAt.UTC().Format(time.RFC3339Nano)
	}
	result, err := s.db.ExecContext(ctx,
		`UPDATE schedules SET version = version + 1, name = ?, enabled = ?, cron = ?, check_items = ?, scope = ?,
		 next_run_at = ?, pending_run_at = ?, last_run_at = ?, last_run_id = ?, last_status = ?, last_error = ?,
		 misfire_merged = ?, updated_at = ?
		 WHERE id = ?`,
		item.Name, boolInt(item.Enabled), item.Cron, string(encoded), item.Scope,
		item.NextRunAt.UTC().Format(time.RFC3339Nano), pending, lastRun, nullable(item.LastRunID),
		nullable(item.LastStatus), nullable(item.LastError), item.MisfireMerged, nowText(), item.ID)
	if err != nil {
		return Schedule{}, fmt.Errorf("store: 更新定时任务失败: %w", err)
	}
	affected, err := result.RowsAffected()
	if err == nil && affected == 0 {
		return Schedule{}, ErrNotFound
	}
	item.UpdatedAt = time.Now()
	return item, nil
}

// scheduleTimeText 与 CreateSchedule / UpdateSchedule 写入时间列时用的格式一致。
// 条件更新必须拿同一格式去比较，否则字符串不等会让 CAS 永远落空。
func scheduleTimeText(at time.Time) string { return at.UTC().Format(time.RFC3339Nano) }

func guardApplied(result sql.Result) (bool, error) {
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

// ScheduleGuard 是调度器读快照时看到的关键列，用作「条件更新」的 CAS 凭据。
//
// 缺陷背景：Tick 以前把整份旧对象交给 UpdateSchedule 全字段写回，于是并发
// 停用会被复活成 enabled=1、并发改名/改范围会被旧值覆盖、并发删除会变成
// 一次 not found 错误。现在调度器只允许在这些凭据仍成立时，写回**自己拥有**
// 的执行状态列；任何并发改动都会让条件落空，过期快照直接丢弃。
type ScheduleGuard struct {
	ID        string
	NextRunAt time.Time
	Cron      string
	PendingAt *time.Time
}

// AdvanceSchedule 只推进调度器拥有的 next_run_at / pending_run_at /
// misfire_merged / updated_at，绝不写 name、cron、check_items、scope、enabled。
//
// 条件是：任务仍存在、仍启用、cron 未变、next_run_at 仍是快照里的值。
// COALESCE 保留最早欠下的时间（队列先进先出），与旧语义一致。
func (s *Store) AdvanceSchedule(ctx context.Context, guard ScheduleGuard,
	nextRunAt, pendingAt time.Time, mergedAdd int) (bool, error) {
	result, err := s.db.ExecContext(ctx,
		`UPDATE schedules
		 SET version = version + 1,
		     next_run_at = ?, pending_run_at = COALESCE(pending_run_at, ?),
		     misfire_merged = misfire_merged + ?, updated_at = ?
		 WHERE id = ? AND enabled = 1 AND cron = ? AND next_run_at = ?`,
		scheduleTimeText(nextRunAt), scheduleTimeText(pendingAt), mergedAdd, nowText(),
		guard.ID, guard.Cron, scheduleTimeText(guard.NextRunAt))
	if err != nil {
		return false, fmt.Errorf("store: 推进定时任务失败: %w", err)
	}
	return guardApplied(result)
}

// DisableBrokenSchedule 停用 Cron 损坏或没有可执行时间的任务，只写状态列。
// 同样带 CAS：若并发已经把它改好、停用或删掉，就不再用过期快照覆盖。
func (s *Store) DisableBrokenSchedule(ctx context.Context, guard ScheduleGuard,
	lastStatus, lastError string) (bool, error) {
	result, err := s.db.ExecContext(ctx,
		`UPDATE schedules
		 SET version = version + 1, enabled = 0, pending_run_at = NULL,
		     last_status = ?, last_error = ?, updated_at = ?
		 WHERE id = ? AND enabled = 1 AND cron = ? AND next_run_at = ?`,
		nullable(lastStatus), nullable(lastError), nowText(),
		guard.ID, guard.Cron, scheduleTimeText(guard.NextRunAt))
	if err != nil {
		return false, fmt.Errorf("store: 停用损坏任务失败: %w", err)
	}
	return guardApplied(result)
}

// RecordScheduleTrigger 记录一次触发的结果，只写 last_* 与 pending_run_at。
// 条件是仍启用、且 pending_run_at 仍是快照里的欠账时间；并发停用/删除/
// 清欠账都会让条件落空，这次结果由并发操作决定，不由过期快照决定。
func (s *Store) RecordScheduleTrigger(ctx context.Context, guard ScheduleGuard,
	lastRunAt time.Time, lastRunID, lastStatus, lastError string) (bool, error) {
	if guard.PendingAt == nil || guard.PendingAt.IsZero() {
		return false, nil
	}
	result, err := s.db.ExecContext(ctx,
		`UPDATE schedules
		 SET version = version + 1, pending_run_at = NULL, last_run_at = ?, last_run_id = ?,
		     last_status = ?, last_error = ?, updated_at = ?
		 WHERE id = ? AND enabled = 1 AND pending_run_at = ?`,
		scheduleTimeText(lastRunAt), nullable(lastRunID), nullable(lastStatus),
		nullable(lastError), nowText(), guard.ID, scheduleTimeText(*guard.PendingAt))
	if err != nil {
		return false, fmt.Errorf("store: 回写触发结果失败: %w", err)
	}
	return guardApplied(result)
}

// ScheduleEdit 是 API 侧的用户编辑：只写用户可编辑列与必要的调度时间，
// 不碰 last_* / misfire_merged / 用户没改的 next_run_at。
//
// NextRunAt 为 nil 时完全不动 next_run_at（避免覆盖并发 Tick 刚推进的值）；
// ClearPending 用于停用、改频率、重新启用时清掉欠账。
type ScheduleEdit struct {
	Name         string
	Enabled      bool
	Cron         string
	CheckItems   []string
	Scope        string
	NextRunAt    *time.Time
	ClearPending bool
}

// ApplyScheduleEdit 执行字段级用户编辑并返回库里的新值。
func (s *Store) ApplyScheduleEdit(ctx context.Context, id string, edit ScheduleEdit) (Schedule, error) {
	applied, updated, err := s.applyScheduleEdit(ctx, id, edit, nil)
	if err != nil {
		return Schedule{}, err
	}
	if !applied {
		return Schedule{}, ErrNotFound
	}
	return updated, nil
}

// ApplyScheduleEditCAS 与 ApplyScheduleEdit 相同，但以行级 version 为乐观锁：
// 行内 version ≠ expectVersion 时条件落空（applied=false——可能是并发 PATCH
// 已提交，也可能整行已被删除，由调用方重读最新行分辨，不得以过期快照重放）。
// 这是 PATCH↔PATCH 并发的最终防线：handler 冲突后重读最新行，只重放请求明确
// 提交的字段。version 是纯递增计数器（v10 迁移引入），任何并发提交必然改变
// 它，没有 updated_at 那种同时钟粒度碰撞盲区。
func (s *Store) ApplyScheduleEditCAS(ctx context.Context, id string,
	expectVersion int64, edit ScheduleEdit) (bool, Schedule, error) {
	return s.applyScheduleEdit(ctx, id, edit, &expectVersion)
}

func (s *Store) applyScheduleEdit(ctx context.Context, id string, edit ScheduleEdit,
	expectVersion *int64) (bool, Schedule, error) {
	if strings.TrimSpace(edit.Name) == "" {
		return false, Schedule{}, errors.New("store: 任务名称不能为空")
	}
	if strings.TrimSpace(edit.Cron) == "" {
		return false, Schedule{}, errors.New("store: Cron 表达式不能为空")
	}
	encoded, err := json.Marshal(edit.CheckItems)
	if err != nil {
		return false, Schedule{}, fmt.Errorf("store: 序列化检查项失败: %w", err)
	}
	var next any
	if edit.NextRunAt != nil {
		next = scheduleTimeText(*edit.NextRunAt)
	}
	query := `UPDATE schedules
		 SET version = version + 1, name = ?, enabled = ?, cron = ?, check_items = ?, scope = ?,
		     next_run_at = COALESCE(?, next_run_at),
		     pending_run_at = CASE WHEN ? THEN NULL ELSE pending_run_at END,
		     updated_at = ?
		 WHERE id = ?`
	args := []any{edit.Name, boolInt(edit.Enabled), edit.Cron, string(encoded), edit.Scope,
		next, boolInt(edit.ClearPending), nowText(), id}
	if expectVersion != nil {
		query += ` AND version = ?`
		args = append(args, *expectVersion)
	}
	result, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return false, Schedule{}, fmt.Errorf("store: 更新定时任务失败: %w", err)
	}
	applied, err := guardApplied(result)
	if err != nil {
		return false, Schedule{}, err
	}
	if !applied {
		if expectVersion == nil {
			return false, Schedule{}, ErrNotFound
		}
		// CAS 落空：可能是并发 PATCH 已提交，也可能整行已被删除；
		// 两种情况都由调用方重读最新行分辨。
		return false, Schedule{}, nil
	}
	updated, err := s.GetSchedule(ctx, id)
	if err != nil {
		return false, Schedule{}, err
	}
	return true, updated, nil
}

// RecordManualScheduleRun 给「立即执行」用：只写 last_* 与 next_run_at，
// 不写 name / cron / check_items / scope / enabled / pending / misfire，
// 避免手动运行的旧对象覆盖并发编辑或调度器状态。
//
// nextGuardCron 是这次手动运行计算 nextRunAt 时所依据的 Cron（读取快照里的
// 旧值）。执行窗口内并发的 PATCH 改频会让行内 cron 变化：CASE 守卫使旧 Cron
// 算出的 next 不再落库，防止把并发编辑刚写入的新 next_run_at 覆盖回旧节奏；
// last_* 仍如实记录这次真实发生的手动运行。Cron 未变时照常写回。
func (s *Store) RecordManualScheduleRun(ctx context.Context, id string,
	lastRunAt time.Time, nextRunAt *time.Time, nextGuardCron string, lastRunID, lastStatus, lastError string) (Schedule, error) {
	var next any
	if nextRunAt != nil {
		next = scheduleTimeText(*nextRunAt)
	}
	result, err := s.db.ExecContext(ctx,
		`UPDATE schedules
		 SET version = version + 1, last_run_at = ?,
		     next_run_at = CASE WHEN cron = ? THEN COALESCE(?, next_run_at) ELSE next_run_at END,
		     last_run_id = ?, last_status = ?, last_error = ?, updated_at = ?
		 WHERE id = ?`,
		scheduleTimeText(lastRunAt), nextGuardCron, next, nullable(lastRunID), nullable(lastStatus),
		nullable(lastError), nowText(), id)
	if err != nil {
		return Schedule{}, fmt.Errorf("store: 回写手动触发结果失败: %w", err)
	}
	applied, err := guardApplied(result)
	if err != nil {
		return Schedule{}, err
	}
	if !applied {
		return Schedule{}, ErrNotFound
	}
	return s.GetSchedule(ctx, id)
}

// DeleteSchedule 删除任务；不存在时返回 ErrNotFound。
func (s *Store) DeleteSchedule(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, `DELETE FROM schedules WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("store: 删除定时任务失败: %w", err)
	}
	affected, err := result.RowsAffected()
	if err == nil && affected == 0 {
		return ErrNotFound
	}
	return nil
}

// DueSchedules 返回已到执行时间且启用的任务。
func (s *Store) DueSchedules(ctx context.Context, now time.Time) ([]Schedule, error) {
	items, err := s.ListSchedules(ctx)
	if err != nil {
		return nil, err
	}
	due := make([]Schedule, 0)
	for _, item := range items {
		if item.Enabled && !item.NextRunAt.After(now) {
			due = append(due, item)
		}
	}
	return due, nil
}

// PendingSchedules 返回「欠一次执行但还没跑」的任务，按欠下时间先进先出。
//
// 队列必须是这份查询，而不是进程里的一个切片：内存队列在重启后消失，
// 而 next_run_at 那时已经推进过了，那次触发就再也不会被算作到期。
// 排序与 ListSchedules 同理：按解析出的欠下时间排，不在 SQL 里比文本。
func (s *Store) PendingSchedules(ctx context.Context) ([]Schedule, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+scheduleColumns+` FROM schedules
		 WHERE pending_run_at IS NOT NULL AND enabled = 1`)
	if err != nil {
		return nil, fmt.Errorf("store: 读取待执行任务失败: %w", err)
	}
	defer rows.Close()
	items := make([]Schedule, 0)
	for rows.Next() {
		item, err := scanSchedule(rows)
		if err != nil {
			return nil, fmt.Errorf("store: 解析待执行任务失败: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: 读取待执行任务失败: %w", err)
	}
	slices.SortStableFunc(items, compareSchedulePending)
	return items, nil
}

// CountPending 统计欠执行的触发数（界面「队列中 N 次」用）。
func (s *Store) CountPending(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM schedules WHERE pending_run_at IS NOT NULL AND enabled = 1`).Scan(&count)
	return count, err
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func nullable(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return value
}
