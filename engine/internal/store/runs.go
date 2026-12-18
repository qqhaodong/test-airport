// 检查任务持久化。引擎装配层提交排队和终态快照，运行中结果经检查点推进。
// 启动时把上次进程留下的非终态记录对账为 interrupted，保留已提交的结果。
package store

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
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

// SaveCheckRun 写入由 Runner 状态变更和终态钩子提交的任务快照。
func (s *Store) SaveCheckRun(ctx context.Context, run CheckRun) error {
	return s.saveCheckRun(ctx, run, false)
}

// StartCheckRun 建立初始 running 行或把排队行推进到 running。
// 当原始开跑写入失败时，逐节点回调可以用完整 running 快照补写。
func (s *Store) StartCheckRun(ctx context.Context, run CheckRun) error {
	if run.Status != "running" {
		return errors.New("store: 开跑快照状态必须为 running")
	}
	return s.saveCheckRun(ctx, run, true)
}

func (s *Store) saveCheckRun(ctx context.Context, run CheckRun, onlyIfQueued bool) error {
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
	result, err := s.db.ExecContext(ctx, `INSERT INTO check_runs
		(id, client_request_id, status, created_at, payload)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			client_request_id = excluded.client_request_id,
			status = excluded.status,
			payload = excluded.payload
		WHERE NOT ? OR check_runs.status = 'queued'`,
		run.ID, run.ClientRequestID, run.Status, created.UTC().Format(time.RFC3339Nano), string(run.Payload), onlyIfQueued)
	if err != nil {
		return fmt.Errorf("store: 写入检查任务失败: %w", err)
	}
	if onlyIfQueued {
		changed, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("store: 检查开跑写入结果失败: %w", err)
		}
		if changed == 0 {
			return ErrCheckRunConflict
		}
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

// ErrCheckRunConflict 在逐节点检查点更新遇到状态冲突时返回：终态不可覆盖，
// 旧进度版本不可重复计数。调用方收到此错误后应放弃当前更新——任务可能已完成、
// 已取消，或正在被另一个旧版本写者竞争；继续覆盖会导致计数翻倍与终态丢失。
var ErrCheckRunConflict = errors.New("store: 检查任务状态冲突，拒绝覆盖终态或旧进度")

// ErrCheckRunAlreadyApplied 在检查点重试时返回：载荷与已落库值完全一致，说明
// 该更新已生效（幂等重试）。与 ErrCheckRunConflict 区分：后者表示实际冲突，
// 前者表示已成功应用过，调用方据此跳过重复写入。
var ErrCheckRunAlreadyApplied = errors.New("store: 检查点已生效，重复更新已跳过")

// UpdateCheckRunProgress 更新运行中任务的逐节点进度检查点。
//
// 设计原则（IPCheck release ledger rework5 完整旧载荷 CAS）：
//   - 调用方传入 oldPayload：它实际读到过的完整旧载荷，当作不透明版本令牌；
//   - 调用方传入 candidateCompleted 与 candidatePayload：本次尝试推进到的新版本；
//   - SQL WHERE 直接比较持久层 payload 与 oldPayload（同为 TEXT，逐字节匹配），只在
//     完全一致时才更新。同 completed 的不同快照因此也能区分，不再拿 completed 冒充版本；
//   - 受影响行数为 0 时，用事务内读到的当前载荷区分：
//   - 候选与当前载荷语义等价 → ErrCheckRunAlreadyApplied（幂等重试）
//   - 否则 → ErrCheckRunConflict（真实冲突：终态覆盖、版本已推进或不同候选）
//
// 载荷完整性校验（rework3 起保留，rework5 改为对照调用方的 oldPayload）：
//   - candidatePayload 的 id 字段必须与参数 id 一致；
//   - candidatePayload 的 completed 字段必须与 candidateCompleted 一致；
//   - candidatePayload 的 status 字段必须为 running（检查点只更新运行中载荷）；
//   - candidatePayload 的 results 数组长度必须等于 completed；
//   - completed 必须推进、total 不变，且 results 保留旧载荷的全部结果与相对顺序。
//
// 错误信息只含任务 id、状态与计数，不含任何节点标识。
//
// 本方法**不**负责状态迁移（queued → running / running → done）：终态由
// SaveCheckRun 写入，该方法无条件覆盖以保证终态幂等落库。本方法只负责运行中
// 检查点：记录已完成节点数、逐节点结果数组，失败时不写 status=failed——
// 调用方可在冲突后重新读取版本。终态由 Runner 通过 SaveCheckRun 收尾。
func (s *Store) UpdateCheckRunProgress(ctx context.Context, id string, oldPayload []byte, candidateCompleted int, candidatePayload []byte) error {
	if id == "" {
		return errors.New("store: 检查任务 id 不能为空")
	}
	if len(oldPayload) == 0 {
		return errors.New("store: 旧版本载荷不能为空")
	}
	if len(candidatePayload) == 0 {
		return errors.New("store: 检查点载荷不能为空")
	}
	if candidateCompleted < 0 {
		return errors.New("store: 已完成计数不能为负")
	}

	// 载荷校验：解析候选载荷，验证完整性。
	var candidate struct {
		ID        string            `json:"id"`
		Status    string            `json:"status"`
		Completed int               `json:"completed"`
		Total     int               `json:"total"`
		Results   []json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal(candidatePayload, &candidate); err != nil {
		return fmt.Errorf("store: 检查点载荷格式无效: %w", err)
	}
	if candidate.ID != id {
		return fmt.Errorf("store: 检查点载荷 id=%q 与参数 id=%q 不匹配", candidate.ID, id)
	}
	if candidate.Completed != candidateCompleted {
		return fmt.Errorf("store: 检查点载荷 completed=%d 与参数 candidateCompleted=%d 不匹配", candidate.Completed, candidateCompleted)
	}
	// rework3: 验证载荷状态必须为 running（防止对 running 行写入 done 正文）。
	if candidate.Status != "running" {
		return fmt.Errorf("store: 检查点载荷 status=%q 不是 running，检查点只更新运行中任务", candidate.Status)
	}
	// rework3: 验证结果数组长度与 completed 一致（防止 completed=2 但只含 1 个结果）。
	if len(candidate.Results) != candidate.Completed {
		return fmt.Errorf("store: 检查点载荷 results 长度 %d 与 completed=%d 不一致", len(candidate.Results), candidate.Completed)
	}
	// rework3: 验证 completed 不超过 total。
	if candidate.Completed > candidate.Total {
		return fmt.Errorf("store: 检查点载荷 completed=%d 超过 total=%d", candidate.Completed, candidate.Total)
	}

	// 对照调用方读到的旧载荷校验推进方向、total 与槽位保序。CAS 会要求持久层与
	// oldPayload 逐字节一致，所以这里对照的就是即将被替换的那一版。
	var old struct {
		Completed int               `json:"completed"`
		Total     int               `json:"total"`
		Results   []json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal(oldPayload, &old); err != nil {
		return fmt.Errorf("store: 旧版本载荷格式无效: %w", err)
	}
	if candidate.Completed <= old.Completed {
		return ErrCheckRunConflict
	}
	// rework4: total 在整个任务生命周期中不可变。
	if candidate.Total != old.Total {
		return fmt.Errorf("store: 检查点 total=%d 与已提交 total=%d 不一致，total 在任务生命周期中不可变", candidate.Total, old.Total)
	}
	// rework4: 槽位保序——新 results 必须是旧 results 的有序超集。
	// 允许：中间插入新槽位（[A,B] → [A,C,B]）。
	// 拒绝：改写已有槽位、重排、丢弃、语义不等价（含大整数被改动）。
	if !isOrderedSubsequence(old.Results, candidate.Results) {
		return errors.New("store: 新检查点违反槽位保序约束（已提交结果被改写、重排或丢弃）")
	}

	// 乐观并发控制 + 应用层重试：在并发写场景下，SQLite 可能返回 SQLITE_BUSY。
	// 重试最多 3 次，每次间隔递增。
	const maxRetries = 3
	var lastErr error
	for attempt := 0; attempt < maxRetries; attempt++ {
		if attempt > 0 {
			// 递增退避：10ms, 20ms, 40ms
			time.Sleep(time.Duration(10<<uint(attempt-1)) * time.Millisecond)
		}
		lastErr = s.checkpointOnce(ctx, id, oldPayload, candidatePayload)
		if lastErr == nil {
			return nil
		}
		if attempt < maxRetries-1 && isLockContention(lastErr) {
			continue // 重试
		}
		return lastErr
	}
	return lastErr
}

// isLockContention 判断错误是否为 SQLite 的锁争用，可以重试。本机驱动只在基础码
// SQLITE_BUSY(5) 后附 "SQLITE_BUSY"；读事务升级为写事务时快照已被别的写者推进的
// 扩展码 SQLITE_BUSY_SNAPSHOT(517) 只写作 "database is locked"。两种情况本次都没有
// 执行写入，提交阶段的锁错误也已先丢弃连接（事务回滚），所以重试是安全的：重试会
// 重新读取当前版本，再由 CAS 判定是冲突还是已生效。
func isLockContention(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "SQLITE_BUSY") || strings.Contains(msg, "database is locked")
}

// checkpointOnce 执行一次检查点事务：固定一条池连接，事务内读当前行、按完整旧载荷 CAS 更新。
func (s *Store) checkpointOnce(ctx context.Context, id string, oldPayload, candidatePayload []byte) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("store: 获取检查点连接失败: %w", err)
	}
	defer conn.Close()

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		// BeginTx 失败，可能是 SQLITE_BUSY
		return fmt.Errorf("store: 开启检查点事务失败: %w", err)
	}
	// 只对提交前的提前返回生效：那时事务仍然打开，Rollback 是真实回滚。
	// Commit 失败后 Rollback 只返回 ErrTxDone，不能依赖它，见 commitOrDiscard。
	defer tx.Rollback()

	// 读取当前持久层载荷：只用于区分「已生效」与「真实冲突」，不作为版本依据。
	var currentPayload []byte
	var currentStatus string
	if err := tx.QueryRowContext(ctx, `SELECT status, payload FROM check_runs WHERE id = ?`, id).Scan(&currentStatus, &currentPayload); errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return fmt.Errorf("store: 读取当前检查点失败: %w", err)
	}

	// rework4: 检查点只更新运行中行，不迁移 queued，也不覆盖终态。
	if currentStatus != "running" {
		return ErrCheckRunConflict
	}

	// rework5: 完整旧载荷 CAS。payload 列是 TEXT，旧载荷同样按 TEXT 绑定——按 []byte
	// 绑定会变成 BLOB，SQLite 里 BLOB 与 TEXT 永不相等，条件将永远不成立。
	res, err := tx.ExecContext(ctx, `UPDATE check_runs
		SET payload = ?
		WHERE id = ?
		  AND status = 'running'
		  AND payload = ?`,
		string(candidatePayload), id, string(oldPayload))
	if err != nil {
		return fmt.Errorf("store: 更新检查点失败: %w", err)
	}

	rows, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("store: 检查受影响行数失败: %w", err)
	}
	if rows == 0 {
		// 当前载荷与调用方读到的旧版本不一致：候选已落库说明是幂等重试，否则是真实冲突。
		if jsonEqual(candidatePayload, currentPayload) {
			return ErrCheckRunAlreadyApplied
		}
		return ErrCheckRunConflict
	}

	if err := commitOrDiscard(conn, tx); err != nil {
		return fmt.Errorf("store: 提交检查点事务失败: %w", err)
	}
	return nil
}

// commitOrDiscard 提交固定在 conn 上的事务。
//
// COMMIT 失败时 database/sql 不会调用驱动回滚，事务可能仍滞留在连接上；本 Store 只有
// 一条池连接，滞留的事务会让之后的每次写入都“返回成功却从未提交”。因此失败时不把
// Conn 先归池，而是在它仍被 checkpointOnce 独占期间让 Raw 返回 driver.ErrBadConn。
// database/sql 随即关闭并丢弃物理 SQLite 连接；SQLite 关闭连接会回滚未结束事务。
// 外层仍返回原始 Commit 错误，绝不把 ErrBadConn 暴露为业务写入结果或假定本次未提交。
// 调用方可在新连接上以同一 oldPayload/candidate 重试：若提交状态实际已生效会得到
// ErrCheckRunAlreadyApplied，否则可安全提交。
func commitOrDiscard(conn *sql.Conn, tx *sql.Tx) error {
	if err := tx.Commit(); err != nil {
		// 对本机 database/sql + modernc sqlite 组合，这会在 Raw 返回前把物理连接
		// 标为不可复用；Conn.Close 的 defer 随后只会收尾，不会把它重新放进池。
		cleanupErr := conn.Raw(func(any) error { return driver.ErrBadConn })
		if cleanupErr != nil && !errors.Is(cleanupErr, driver.ErrBadConn) && !errors.Is(cleanupErr, sql.ErrConnDone) {
			return fmt.Errorf("%w；隔离失败连接时出错: %v", err, cleanupErr)
		}
		return err
	}
	return nil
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

	conn, err := s.db.Conn(ctx)
	if err != nil {
		return 0, fmt.Errorf("store: 获取中断对账连接失败: %w", err)
	}
	defer conn.Close()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	interruptedAt, _ := json.Marshal(nowText())
	interruptedStatus, _ := json.Marshal(RunStatusInterrupted)
	changed := 0
	for _, item := range pending {
		payload := item.payload
		// 载荷是完整 Job JSON：状态改了正文却写 running，重启后界面又会被骗一次。
		// finishedAt 与 interruptedAt 写同一个时间：中断也要有**有限的**结束时间，
		// 否则报告副标题退回「进行中」、运行历史的耗时按当前时间一直走字。
		var decoded map[string]json.RawMessage
		if err := json.Unmarshal(payload, &decoded); err == nil && decoded != nil {
			decoded["status"] = interruptedStatus
			decoded["interruptedAt"] = interruptedAt
			decoded["finishedAt"] = interruptedAt
			if encoded, marshalErr := json.Marshal(decoded); marshalErr == nil {
				payload = encoded
			}
		}
		result, err := tx.ExecContext(ctx, `UPDATE check_runs SET status = ?, payload = ?
			WHERE id = ? AND status IN ('queued', 'running') AND payload = ?`,
			RunStatusInterrupted, string(payload), item.id, string(item.payload))
		if err != nil {
			return 0, fmt.Errorf("store: 对账运行 %s 失败: %w", item.id, err)
		}
		count, err := result.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("store: 检查对账行数失败: %w", err)
		}
		changed += int(count)
	}
	if err := commitOrDiscard(conn, tx); err != nil {
		return 0, fmt.Errorf("store: 提交中断对账失败: %w", err)
	}
	return changed, nil
}

// isOrderedSubsequence 检查 old 是否为 new 的有序子序列（槽位保序约束）。
// 允许：中间插入新槽位（[A,B] → [A,C,B]），语义等价的 JSON。
// 拒绝：改写、重排、丢弃已有槽位。
func isOrderedSubsequence(old, new []json.RawMessage) bool {
	if len(old) > len(new) {
		return false
	}
	if len(old) == 0 {
		return true
	}
	// 双指针：oldIdx 指向待匹配的旧槽位，newIdx 扫描新槽位。
	oldIdx := 0
	for newIdx := 0; newIdx < len(new) && oldIdx < len(old); newIdx++ {
		if jsonEqual(old[oldIdx], new[newIdx]) {
			oldIdx++
		}
	}
	return oldIdx == len(old)
}

// jsonEqual 检查两个 JSON 文档是否语义等价。
//
// 等价的含义（rework5）：
//   - 对象键顺序、空白、Unicode 转义写法（"\u0041" 与 "A"）不同不算差异；
//   - 数字按精确十进制值比较（big.Rat，不经 float64）：1、1.0、1e0、1.000 相等，
//     -0 与 0 相等；数值不同的两个字面量一律不等，哪怕 float64 无法区分
//     （2^53 与 2^53+1、0.1 与 0.10000000000000001）；
//   - 数组按位置逐项比较；类型不同（1 与 "1"）不等；
//   - 任一侧不是单个完整 JSON 文档（解析失败或后面还有内容）即不等。
func jsonEqual(a, b json.RawMessage) bool {
	va, ok := decodeJSONDocument(a)
	if !ok {
		return false
	}
	vb, ok := decodeJSONDocument(b)
	if !ok {
		return false
	}
	return jsonDeepEqual(va, vb)
}

// decodeJSONDocument 解出单个 JSON 文档；UseNumber 让数字保持原始字面量。
func decodeJSONDocument(doc []byte) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, false
	}
	// 文档之后不允许再有内容（例如 `{} x`），否则不是同一个合法文档。
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return value, true
}

// jsonDeepEqual 递归比较两个由 decodeJSONDocument 解出的值。
func jsonDeepEqual(a, b any) bool {
	switch va := a.(type) {
	case nil:
		return b == nil
	case bool:
		vb, ok := b.(bool)
		return ok && va == vb
	case string:
		vb, ok := b.(string)
		return ok && va == vb
	case json.Number:
		vb, ok := b.(json.Number)
		return ok && numberEqual(va, vb)
	case []any:
		vb, ok := b.([]any)
		if !ok || len(va) != len(vb) {
			return false
		}
		for i := range va {
			if !jsonDeepEqual(va[i], vb[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		vb, ok := b.(map[string]any)
		if !ok || len(va) != len(vb) {
			return false
		}
		for key, value := range va {
			other, present := vb[key]
			// 键必须存在：缺失的键与值为 null 不是一回事。
			if !present || !jsonDeepEqual(value, other) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

// numberEqual 按精确十进制值比较两个 JSON 数字：1 == 1.0 == 1e0，2^53 != 2^53+1。
func numberEqual(a, b json.Number) bool {
	if a == b {
		return true
	}
	ra, aok := new(big.Rat).SetString(a.String())
	rb, bok := new(big.Rat).SetString(b.String())
	return aok && bok && ra.Cmp(rb) == 0
}
