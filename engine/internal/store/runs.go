// 检查任务终态持久化（托盘退出专项 attempt3 / rework2）。
//
// 为什么落在 store 而不是 check 包：依赖方向是 check ← api/main ← store 互不反向，
// Runner 通过终态钩子（check.Runner.SetOnFinished）把快照交出来，由 main.go 负责
// 序列化与写库。这样 check 不依赖 store，store 也不需要理解 check.Job 的字段。
//
// 口径：只持久化**终态**（done / failed / canceled）任务。运行中的任务没有「结果」
// 可言，重启后也不该假装它能续跑；退出路径会先取消活动任务再退出，取消终态
// 因此也会落库。payload 是完整 Job JSON（含逐节点 results），重启后经
// api 层反序列化，返回结构与内存任务逐字一致。
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// RunStatusInterrupted 表示这条运行在上一次进程退出时被打断，已经不可能续跑。
// 它不是 Runner 的运行时状态：只出现在重启对账之后的落库记录里。
const RunStatusInterrupted = "interrupted"

// CheckRun 是一条已落库的检查任务记录。
// Payload 是完整的任务 JSON（含 results）；调用方（api 层）负责反序列化。
type CheckRun struct {
	ID              string
	ClientRequestID string
	Status          string
	CreatedAt       time.Time
	Payload         []byte
}

// SaveCheckRun 写入（或覆盖）一条终态任务记录，并把总量裁剪到上限内。
func (s *Store) SaveCheckRun(ctx context.Context, run CheckRun) error {
	if run.ID == "" {
		return errors.New("store: 检查任务 id 不能为空")
	}
	if len(run.Payload) == 0 {
		return errors.New("store: 检查任务载荷不能为空")
	}
	created := run.CreatedAt
	if created.IsZero() {
		created = time.Now()
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO check_runs
		(id, client_request_id, status, created_at, payload)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			client_request_id = excluded.client_request_id,
			status = excluded.status,
			payload = excluded.payload`,
		run.ID, run.ClientRequestID, run.Status, created.UTC().Format(time.RFC3339Nano), string(run.Payload)); err != nil {
		return fmt.Errorf("store: 写入检查任务失败: %w", err)
	}
	// Qoder v4（第4项）：不再静默删除历史——运行记录是「历史报告/导出候选/
	// 出口基线」的数据源，本地单人规模下全量保留；ListCheckRuns 支持分页取用。
	return nil
}

// FindCheckRunByClientRequestID 读取幂等键对应的任务。request id 在客户端首次提交前
// 生成，并随任务状态一起持久化，故超时重试跨引擎重启也能恢复原任务。
func (s *Store) FindCheckRunByClientRequestID(ctx context.Context, requestID string) (CheckRun, error) {
	var run CheckRun
	var payload, created string
	err := s.db.QueryRowContext(ctx, `SELECT id, client_request_id, status, created_at, payload
		FROM check_runs WHERE client_request_id = ? ORDER BY created_at DESC LIMIT 1`, requestID).
		Scan(&run.ID, &run.ClientRequestID, &run.Status, &created, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return CheckRun{}, ErrNotFound
	}
	if err != nil {
		return CheckRun{}, fmt.Errorf("store: 按请求键读取检查任务失败: %w", err)
	}
	run.CreatedAt = parseTime(created)
	run.Payload = []byte(payload)
	return run, nil
}

// ListCheckRuns 按创建时间倒序列出落库任务；limit<=0 表示全量（Qoder v4：
// 运行历史不再有静默删除上限），正数取前 N 条。
func (s *Store) ListCheckRuns(ctx context.Context, limit int) ([]CheckRun, error) {
	if limit < 0 {
		limit = 0
	}
	query := `SELECT id, status, created_at, payload FROM check_runs ORDER BY created_at DESC`
	args := []any{}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: 读取检查任务失败: %w", err)
	}
	defer rows.Close()
	out := make([]CheckRun, 0, 8)
	for rows.Next() {
		var run CheckRun
		var payload, created string
		if err := rows.Scan(&run.ID, &run.Status, &created, &payload); err != nil {
			return nil, err
		}
		run.CreatedAt = parseTime(created)
		run.Payload = []byte(payload)
		out = append(out, run)
	}
	return out, rows.Err()
}

// GetCheckRun 读取单条落库任务；不存在返回 ErrNotFound。
func (s *Store) GetCheckRun(ctx context.Context, id string) (CheckRun, error) {
	var run CheckRun
	var payload, created string
	err := s.db.QueryRowContext(ctx, `SELECT id, status, created_at, payload FROM check_runs WHERE id = ?`, id).
		Scan(&run.ID, &run.Status, &created, &payload)
	if errors.Is(err, sql.ErrNoRows) {
		return CheckRun{}, ErrNotFound
	}
	if err != nil {
		return CheckRun{}, fmt.Errorf("store: 读取检查任务失败: %w", err)
	}
	run.CreatedAt = parseTime(created)
	run.Payload = []byte(payload)
	return run, nil
}

// CountCheckRuns 统计落库任务数（meta counts 用）。
func (s *Store) CountCheckRuns(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM check_runs`).Scan(&count)
	return count, err
}

// ReconcileInterruptedRuns 把上一次进程退出后遗留的非终态运行对账为 interrupted。
//
// 强退（SIGKILL / 掉电 / 直接关窗口）不走退出清理，check_runs 里会留下
// status=queued 或 running 的「幽灵运行」：任务本身早已不存在，界面却会一直
// 显示「运行中」，用户既取消不了也拿不到结论。启动时对账一次：
//   - 已完成的部分（results / completed / total）原样保留，历史仍然可读；
//   - 状态改为 interrupted，明确它**不能续跑**，界面据此给出重新发起的路径；
//   - 只动非终态记录，done / canceled / failed 一个字都不改。
//
// 幂等：第二次调用没有可改的记录，返回 0。载荷损坏时只改列状态、载荷原样
// 保留——不能因为一条坏记录让引擎起不来。
func (s *Store) ReconcileInterruptedRuns(ctx context.Context) (int, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, payload FROM check_runs WHERE status IN ('queued', 'running')`)
	if err != nil {
		return 0, fmt.Errorf("store: 查询非终态运行失败: %w", err)
	}
	type pendingRun struct {
		id      string
		payload []byte
	}
	var pending []pendingRun
	for rows.Next() {
		var item pendingRun
		if err := rows.Scan(&item.id, &item.payload); err != nil {
			_ = rows.Close()
			return 0, fmt.Errorf("store: 读取非终态运行失败: %w", err)
		}
		pending = append(pending, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, fmt.Errorf("store: 遍历非终态运行失败: %w", err)
	}
	_ = rows.Close()
	if len(pending) == 0 {
		return 0, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	interruptedAt := nowText()
	changed := 0
	for _, item := range pending {
		payload := item.payload
		// 载荷是完整 Job JSON：状态改了正文却写 running，重启后界面又会被骗一次。
		// finishedAt 与 interruptedAt 写同一个时间：中断也要有**有限的**结束时间，
		// 否则报告副标题退回「进行中」、运行历史的耗时按当前时间一直走字。
		var decoded map[string]any
		if err := json.Unmarshal(payload, &decoded); err == nil && decoded != nil {
			decoded["status"] = RunStatusInterrupted
			decoded["interruptedAt"] = interruptedAt
			decoded["finishedAt"] = interruptedAt
			if encoded, marshalErr := json.Marshal(decoded); marshalErr == nil {
				payload = encoded
			}
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE check_runs SET status = ?, payload = ? WHERE id = ?`,
			RunStatusInterrupted, string(payload), item.id); err != nil {
			_ = tx.Rollback()
			return 0, fmt.Errorf("store: 对账运行 %s 失败: %w", item.id, err)
		}
		changed++
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return changed, nil
}
