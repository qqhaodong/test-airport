package store

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

/* ------------------------------------------------------------------ *
 * Store 第五版（rework5）回归。
 *
 * 覆盖 Codex 第四版独立复验判 REVISE 的四个新增边界，以及实现它们时依赖的契约：
 *  1. 版本令牌：调用方实际读到的完整旧载荷，按 TEXT 逐字节 CAS；同 completed 的
 *     不同快照互不覆盖。
 *  2. 精确 JSON 数值：语义等价比较不经过 float64，2^53 与 2^53+1 可区分。
 *  3. 提交失败：受影响的物理连接被销毁，而不是带着未结束的事务回到池里；之后的
 *     写入要么明确失败，要么已提交并能被独立连接读到。
 *  4. 错误信息不含任何节点标识。
 *
 * 全部使用 t.TempDir() 下的合成 SQLite 文件与多个独立连接，不对应真实用户数据。
 * 等待一律以可观察状态（连接池统计）为准，不用固定延迟猜时序。
 * ------------------------------------------------------------------ */

const (
	rework5Run     = "run"
	rework5Initial = `{"id":"run","clientRequestId":"client","status":"running","completed":0,"total":2,"results":[]}`
	rework5OneNode = `{"id":"run","clientRequestId":"client","status":"running","completed":1,"total":2,"results":[{"nodeId":"A"}]}`
	rework5TwoNode = `{"id":"run","clientRequestId":"client","status":"running","completed":2,"total":2,"results":[{"nodeId":"A"},{"nodeId":"B"}]}`
)

// rework5Store 在 path 上再打开一个 Store：每个 Store 独占一条池连接，彼此独立。
func rework5Store(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// rework5Setup 写入一条初始 running 行，返回写者、独立读者与数据库路径。
func rework5Setup(t *testing.T, payload string) (w, r *Store, path string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "rework5.sqlite")
	w = rework5Store(t, path)
	if err := w.SaveCheckRun(context.Background(), CheckRun{ID: rework5Run, ClientRequestID: "client", Status: "running", CreatedAt: time.Unix(42, 0), Payload: []byte(payload)}); err != nil {
		t.Fatal(err)
	}
	return w, rework5Store(t, path), path
}

func rework5Payload(t *testing.T, s *Store, id string) []byte {
	t.Helper()
	row, err := s.GetCheckRun(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return row.Payload
}

func rework5Count(t *testing.T, s *Store, query string, args ...any) int {
	t.Helper()
	var n int
	if err := s.db.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// rework5WaitStats 等待连接池统计满足条件；超时即失败，不靠延迟猜测时序。
func rework5WaitStats(t *testing.T, db *sql.DB, want func(sql.DBStats) bool) sql.DBStats {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		stats := db.Stats()
		if want(stats) {
			return stats
		}
		if time.Now().After(deadline) {
			t.Fatalf("连接池未在期限内到达预期状态: %+v", stats)
		}
		time.Sleep(time.Millisecond)
	}
}

// rework5Gate 安装「写入能执行、提交才失败」的外键：检查点更新载荷时触发器写入
// gate_child，其外键指向 gate_parent 且延迟到提交时检查。gate_parent(1) 存在后提交才会成功。
func rework5Gate(t *testing.T, s *Store) {
	t.Helper()
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS gate_parent(id INTEGER PRIMARY KEY)`,
		`CREATE TABLE IF NOT EXISTS gate_child(id INTEGER REFERENCES gate_parent(id) DEFERRABLE INITIALLY DEFERRED)`,
		`CREATE TRIGGER IF NOT EXISTS gate_on_checkpoint AFTER UPDATE OF payload ON check_runs BEGIN INSERT INTO gate_child VALUES (1); END`,
	} {
		if _, err := s.db.ExecContext(context.Background(), stmt); err != nil {
			t.Fatal(err)
		}
	}
}

// rework5Receive 在期限内收取一个结果。
func rework5Receive(t *testing.T, results <-chan error) error {
	t.Helper()
	select {
	case err := <-results:
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("等待调用返回超时")
		return nil
	}
}

// 边界 1：调用方读到旧版本后，另一个连接以相同 completed 写入了不同快照。
// 旧版本令牌必须被拒绝，中间版本原样保留。
func TestRework5ObservedVersionSameCompleted(t *testing.T) {
	ctx := context.Background()
	const observed = `{"id":"run","clientRequestId":"client","status":"running","completed":1,"total":3,"results":[{"nodeId":"A","durationMs":1}],"options":{"profile":"old"}}`
	const intervening = `{"id":"run","clientRequestId":"client","status":"running","completed":1,"total":3,"results":[{"nodeId":"A","durationMs":1}],"options":{"profile":"new"}}`
	const staleCandidate = `{"id":"run","clientRequestId":"client","status":"running","completed":2,"total":3,"results":[{"nodeId":"A","durationMs":1},{"nodeId":"B","durationMs":2}],"options":{"profile":"old"}}`
	w, r, _ := rework5Setup(t, observed)

	seen := rework5Payload(t, r, rework5Run)
	if !bytes.Equal(seen, []byte(observed)) {
		t.Fatalf("读到的旧版本不符: %s", seen)
	}
	if err := w.SaveCheckRun(ctx, CheckRun{ID: rework5Run, ClientRequestID: "client", Status: "running", CreatedAt: time.Unix(42, 0), Payload: []byte(intervening)}); err != nil {
		t.Fatal(err)
	}
	if got := rework5Payload(t, r, rework5Run); !bytes.Equal(got, []byte(intervening)) {
		t.Fatalf("中间写入对独立连接不可见: %s", got)
	}

	err := r.UpdateCheckRunProgress(ctx, rework5Run, seen, 2, []byte(staleCandidate))
	t.Logf("stale token after a same-completed write: err=%v", err)
	if err == nil {
		t.Fatal("同 completed 的中间版本写入之后，旧版本令牌仍被接受")
	}
	if got := rework5Payload(t, w, rework5Run); !bytes.Equal(got, []byte(intervening)) {
		t.Fatalf("被拒绝的候选改写了中间版本: %s", got)
	}
}

// 边界 2：已提交结果里的整数被改写 1（2^53 → 2^53+1）。默认的 float64 解码分不出
// 这两个数，比较必须精确：候选被拒绝，数据库字节不变。
func TestRework5LargeIntegerSlotMutationRejected(t *testing.T) {
	ctx := context.Background()
	const stored = `{"id":"run","clientRequestId":"client","status":"running","completed":1,"total":2,"results":[{"nodeId":"A","durationMs":9007199254740992}]}`
	const mutated = `{"id":"run","clientRequestId":"client","status":"running","completed":2,"total":2,"results":[{"nodeId":"A","durationMs":9007199254740993},{"nodeId":"B","durationMs":1}]}`

	// 对照：float64 确实把两个数看成相同，所以这个差异不是 float64 能发现的。
	var floatValues []float64
	for _, doc := range []string{stored, mutated} {
		var decoded struct {
			Results []struct {
				DurationMs float64 `json:"durationMs"`
			} `json:"results"`
		}
		if err := json.Unmarshal([]byte(doc), &decoded); err != nil {
			t.Fatal(err)
		}
		floatValues = append(floatValues, decoded.Results[0].DurationMs)
	}
	if floatValues[0] != floatValues[1] {
		t.Fatalf("对照失效：float64 竟能区分 %v 与 %v", floatValues[0], floatValues[1])
	}

	w, r, _ := rework5Setup(t, stored)
	err := w.UpdateCheckRunProgress(ctx, rework5Run, rework5Payload(t, r, rework5Run), 2, []byte(mutated))
	t.Logf("candidate mutating a committed integer: err=%v", err)
	if err == nil {
		t.Fatal("改写已提交结果的候选被接受")
	}
	if got := rework5Payload(t, r, rework5Run); !bytes.Equal(got, []byte(stored)) {
		t.Fatalf("被拒绝的候选改动了数据库字节: %s", got)
	}
}

// JSON 语义等价规则：键顺序、空白、转义写法不影响；数字按精确十进制值比较；
// 类型、数组顺序、缺失键与 null、尾随内容都算差异。
func TestRework5JSONEqualityRules(t *testing.T) {
	cases := []struct {
		name, a, b string
		equal      bool
	}{
		{"键顺序与空白", `{"a":1,"b":[1,2]}`, `{ "b" : [ 1 , 2 ] , "a" : 1 }`, true},
		{"Unicode 转义", `{"n":"A"}`, `{"n":"\u0041"}`, true},
		{"整数与小数写法", `{"v":1}`, `{"v":1.0}`, true},
		{"指数写法", `{"v":1e0}`, `{"v":1.000}`, true},
		{"带符号指数", `{"v":1E+2}`, `{"v":100}`, true},
		{"负零", `{"v":-0}`, `{"v":0}`, true},
		{"嵌套等价", `{"a":[{"x":true,"y":null}]}`, `{"a":[{"y":null,"x":true}]}`, true},
		{"2 的 53 次方与加一", `{"v":9007199254740992}`, `{"v":9007199254740993}`, false},
		{"超出 int64 的相邻整数", `{"v":18446744073709551616}`, `{"v":18446744073709551617}`, false},
		{"float64 会碰撞的小数", `{"v":0.1}`, `{"v":0.10000000000000001}`, false},
		{"float64 会溢出的指数", `{"v":1e400}`, `{"v":1.0000000000000000000000000000001e400}`, false},
		{"数字与字符串", `{"v":1}`, `{"v":"1"}`, false},
		{"数字与布尔", `{"v":1}`, `{"v":true}`, false},
		{"数组顺序", `[1,2]`, `[2,1]`, false},
		{"数组长度", `[1]`, `[1,1]`, false},
		{"缺失键与 null", `{"a":null,"b":1}`, `{"b":1,"c":null}`, false},
		{"尾随内容", `{"a":1}`, `{"a":1} {}`, false},
		{"不完整文档", `{"a":1}`, `{"a":1`, false},
		{"空文档", ``, `null`, false},
		{"嵌套中的大整数", `{"a":[{"v":9007199254740992}]}`, `{"a":[{"v":9007199254740993}]}`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := jsonEqual(json.RawMessage(c.a), json.RawMessage(c.b)); got != c.equal {
				t.Fatalf("jsonEqual(%s, %s) = %t, want %t", c.a, c.b, got, c.equal)
			}
			if got := jsonEqual(json.RawMessage(c.b), json.RawMessage(c.a)); got != c.equal {
				t.Fatalf("jsonEqual 不对称: %s, %s", c.a, c.b)
			}
		})
	}
}

// 载荷以 TEXT 落库，版本令牌也必须按 TEXT 绑定：同一串字节按 BLOB 绑定时 SQLite
// 判定为不相等，CAS 会永远落空。这里把两种绑定方式的实际结果固定下来。
func TestRework5PayloadTokenIsBoundAsText(t *testing.T) {
	ctx := context.Background()
	w, r, _ := rework5Setup(t, rework5Initial)
	var storage string
	if err := r.db.QueryRowContext(ctx, `SELECT typeof(payload) FROM check_runs WHERE id = ?`, rework5Run).Scan(&storage); err != nil {
		t.Fatal(err)
	}
	if storage != "text" {
		t.Fatalf("payload 存储类型应为 text，实际 %s", storage)
	}
	seen := rework5Payload(t, r, rework5Run)
	for _, binding := range []struct {
		name  string
		value any
		want  int
	}{
		{"TEXT", string(seen), 1},
		{"BLOB", []byte(seen), 0},
	} {
		var matched int
		if err := r.db.QueryRowContext(ctx, `SELECT count(*) FROM check_runs WHERE id = ? AND payload = ?`, rework5Run, binding.value).Scan(&matched); err != nil {
			t.Fatal(err)
		}
		if matched != binding.want {
			t.Fatalf("按 %s 绑定时匹配行数 = %d, want %d", binding.name, matched, binding.want)
		}
	}

	// 独立连接读到的令牌可以直接用于 CAS。
	if err := w.UpdateCheckRunProgress(ctx, rework5Run, seen, 1, []byte(rework5OneNode)); err != nil {
		t.Fatalf("独立连接读到的版本令牌被拒绝: %v", err)
	}
	if got := rework5Payload(t, r, rework5Run); !bytes.Equal(got, []byte(rework5OneNode)) {
		t.Fatalf("更新未落库: %s", got)
	}
}

// 边界 3/4（池内没有排队写者）：提交失败后受影响的物理连接被销毁（池内打开的连接数
// 归零），事务已回滚；同一 Store 之后的写入落在新的 autocommit 连接上，立即对独立
// 连接可见；外键满足后用同一令牌重试成功，重放识别为已生效，关闭重开后数据仍在。
func TestRework5CommitFailureDiscardsConnectionAndRecovers(t *testing.T) {
	ctx := context.Background()
	w, r, path := rework5Setup(t, rework5Initial)
	rework5Gate(t, w)
	if got := w.db.Stats().OpenConnections; got != 1 {
		t.Fatalf("前提：写者池内应有一条连接，实际 %d", got)
	}

	err := w.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5Initial), 1, []byte(rework5OneNode))
	t.Logf("commit failure: err=%v", err)
	if err == nil {
		t.Fatal("外键延迟到提交才失败，检查点却报告成功")
	}
	if errors.Is(err, ErrCheckRunConflict) || errors.Is(err, ErrCheckRunAlreadyApplied) || errors.Is(err, driver.ErrBadConn) {
		t.Fatalf("提交失败被误报为 %v", err)
	}
	// 受影响的连接已销毁，而不是带着未结束的事务留在池里。
	if got := w.db.Stats().OpenConnections; got != 0 {
		t.Fatalf("提交失败后池内不应有残留连接，实际 %d", got)
	}
	if got := rework5Payload(t, r, rework5Run); !bytes.Equal(got, []byte(rework5Initial)) {
		t.Fatalf("失败的事务留下了写入: %s", got)
	}
	if got := rework5Count(t, r, `SELECT count(*) FROM gate_child`); got != 0 {
		t.Fatalf("失败的事务留下了触发器副作用: %d", got)
	}

	// 同一 Store 上的后续写入：必须已提交，并对独立连接立即可见。
	if _, err := w.db.ExecContext(ctx, `INSERT INTO gate_parent VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	if got := rework5Count(t, r, `SELECT count(*) FROM gate_parent`); got != 1 {
		t.Fatalf("后续写入返回成功却对独立连接不可见: %d", got)
	}
	if err := w.SaveCheckRun(ctx, CheckRun{ID: "run2", Status: "running", CreatedAt: time.Unix(42, 0), Payload: []byte(`{"id":"run2","status":"running","completed":0,"total":1,"results":[]}`)}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.GetCheckRun(ctx, "run2"); err != nil {
		t.Fatalf("后续 SaveCheckRun 返回成功却对独立连接不可见: %v", err)
	}

	// 外键满足后用同一版本令牌重试：写入恰好执行一次；重放识别为已生效。
	if err := w.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5Initial), 1, []byte(rework5OneNode)); err != nil {
		t.Fatalf("重试失败: %v", err)
	}
	if got := rework5Payload(t, r, rework5Run); !bytes.Equal(got, []byte(rework5OneNode)) {
		t.Fatalf("重试未落库: %s", got)
	}
	if got := rework5Count(t, r, `SELECT count(*) FROM gate_child`); got != 1 {
		t.Fatalf("写入应恰好执行一次，实际 %d", got)
	}
	if err := w.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5Initial), 1, []byte(rework5OneNode)); !errors.Is(err, ErrCheckRunAlreadyApplied) {
		t.Fatalf("重放应识别为已生效，实际 %v", err)
	}
	if got := rework5Count(t, r, `SELECT count(*) FROM gate_child`); got != 1 {
		t.Fatalf("重放重复执行了写入，实际 %d", got)
	}

	// 关闭全部连接后重开：数据与副作用都还在。
	_ = w.Close()
	_ = r.Close()
	reopened := rework5Store(t, path)
	if got := rework5Payload(t, reopened, rework5Run); !bytes.Equal(got, []byte(rework5OneNode)) {
		t.Fatalf("重开后检查点丢失: %s", got)
	}
	if _, err := reopened.GetCheckRun(ctx, "run2"); err != nil {
		t.Fatalf("重开后后续写入丢失: %v", err)
	}
	if got := rework5Count(t, reopened, `SELECT count(*) FROM gate_parent`); got != 1 {
		t.Fatalf("重开后 gate_parent 行数 = %d", got)
	}
	if got := rework5Count(t, reopened, `SELECT count(*) FROM gate_child`); got != 1 {
		t.Fatalf("重开后 gate_child 行数 = %d", got)
	}
}

// 边界 3/4（池内有排队写者）：Store 只有一条池连接。checkpointOnce 在 BeginTx 之前
// 独占它，提交失败时在它仍被独占的情况下丢弃它。这里按同样的顺序直接驱动这段路径：
// 独占连接开事务并写入，确认已有四个写者在池里等连接，再触发提交失败。它们必须
// 拿到新的 autocommit 连接——每个写都成功、对独立连接可见、关闭重开后仍在，
// 没有一个被滞留的事务吞掉。
func TestRework5CommitFailureWithQueuedWritersNeverFakeSucceed(t *testing.T) {
	ctx := context.Background()
	w, r, path := rework5Setup(t, rework5Initial)
	rework5Gate(t, w)

	// 与 checkpointOnce 相同的顺序：先独占连接，再开事务。
	conn, err := w.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(); _ = conn.Close() }()
	// 更新载荷会触发 gate_child 写入，外键延迟到提交时才检查。
	if _, err := tx.ExecContext(ctx, `UPDATE check_runs SET payload = ? WHERE id = ?`, rework5OneNode, rework5Run); err != nil {
		t.Fatal(err)
	}

	const queued = 4
	queuedID := func(i int) string { return fmt.Sprintf("queued-%d", i) }
	results := make(chan error, queued)
	start := make(chan struct{})
	for i := 0; i < queued; i++ {
		i := i
		go func() {
			<-start
			payload := []byte(fmt.Sprintf(`{"id":%q,"status":"running","completed":0,"total":1,"results":[]}`, queuedID(i)))
			results <- w.SaveCheckRun(ctx, CheckRun{ID: queuedID(i), Status: "running", CreatedAt: time.Unix(42, 0), Payload: payload})
		}()
	}
	baseWait := w.db.Stats().WaitCount
	close(start)
	// 以池统计确认它们确实在等这条被独占的连接，而不是靠延迟猜测。
	rework5WaitStats(t, w.db, func(s sql.DBStats) bool { return s.WaitCount >= baseWait+queued })
	if got := w.db.Stats().OpenConnections; got != 1 {
		t.Fatalf("前提：被独占的应是池内唯一连接，实际 %d", got)
	}

	if err := commitOrDiscard(conn, tx); err == nil {
		t.Fatal("外键延迟到提交才失败，提交却报告成功")
	} else {
		t.Logf("commit failure with %d queued writers: err=%v", queued, err)
	}
	// checkpointOnce 的 defer 所做的收尾：连接此时已被销毁，这里只是释放句柄。
	_ = conn.Close()

	for i := 0; i < queued; i++ {
		if err := rework5Receive(t, results); err != nil {
			t.Fatalf("排队写者 %d 失败: %v", i, err)
		}
	}
	t.Logf("pool stats after queued writers finished: %+v", w.db.Stats())
	if got := rework5Payload(t, r, rework5Run); !bytes.Equal(got, []byte(rework5Initial)) {
		t.Fatalf("失败的事务留下了写入: %s", got)
	}
	if got := rework5Count(t, r, `SELECT count(*) FROM gate_child`); got != 0 {
		t.Fatalf("失败的事务留下了副作用: %d", got)
	}
	for i := 0; i < queued; i++ {
		if got := rework5Count(t, r, `SELECT count(*) FROM check_runs WHERE id = ?`, queuedID(i)); got != 1 {
			t.Fatalf("排队写者 %d 返回成功却对独立连接不可见", i)
		}
	}

	_ = w.Close()
	_ = r.Close()
	reopened := rework5Store(t, path)
	for i := 0; i < queued; i++ {
		if got := rework5Count(t, reopened, `SELECT count(*) FROM check_runs WHERE id = ?`, queuedID(i)); got != 1 {
			t.Fatalf("重开后排队写者 %d 的写入丢失", i)
		}
	}
	if got := rework5Payload(t, reopened, rework5Run); !bytes.Equal(got, []byte(rework5Initial)) {
		t.Fatalf("重开后检查点行被改动: %s", got)
	}
}

// 取消发生在写入之后、提交之前：database/sql 的 Commit 返回错误并另行回滚，这条
// 连接同样在仍被独占时被丢弃。事务没有留下写入，之后的写入正常提交。
func TestRework5CancelBeforeCommitDiscardsConnection(t *testing.T) {
	ctx := context.Background()
	w, r, _ := rework5Setup(t, rework5Initial)

	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	conn, err := w.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := conn.BeginTx(cancelled, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE check_runs SET payload = ? WHERE id = ?`, rework5OneNode, rework5Run); err != nil {
		t.Fatal(err)
	}
	cancel()

	err = commitOrDiscard(conn, tx)
	t.Logf("commit after cancel: err=%v", err)
	if !errors.Is(err, context.Canceled) && !errors.Is(err, sql.ErrTxDone) {
		t.Fatalf("取消后的提交应返回取消或事务已结束，实际 %v", err)
	}
	_ = conn.Close()
	if got := w.db.Stats().OpenConnections; got != 0 {
		t.Fatalf("受影响的连接应已销毁，实际池内 %d 条", got)
	}
	if got := rework5Payload(t, r, rework5Run); !bytes.Equal(got, []byte(rework5Initial)) {
		t.Fatalf("被取消的事务留下了写入: %s", got)
	}
	if err := w.SaveCheckRun(ctx, CheckRun{ID: "run2", Status: "running", CreatedAt: time.Unix(42, 0), Payload: []byte(`{"id":"run2","status":"running","completed":0,"total":1,"results":[]}`)}); err != nil {
		t.Fatalf("取消之后的写入失败: %v", err)
	}
	if _, err := r.GetCheckRun(ctx, "run2"); err != nil {
		t.Fatalf("取消之后的写入返回成功却对独立连接不可见: %v", err)
	}
	if err := w.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5Initial), 1, []byte(rework5OneNode)); err != nil {
		t.Fatalf("取消之后的检查点失败: %v", err)
	}
	if got := rework5Payload(t, r, rework5Run); !bytes.Equal(got, []byte(rework5OneNode)) {
		t.Fatalf("取消之后的检查点未落库: %s", got)
	}
}

// 请求在检查点等待 Store 唯一连接时被取消（公开 API 层的取消路径，时序确定）：
// 返回明确错误、不写入任何内容；连接归还后同一 Store 仍可正常读写。写入之后、
// 提交之前被取消的路径由上一个用例覆盖。
func TestRework5CancelledCheckpointReportsErrorAndWritesNothing(t *testing.T) {
	ctx := context.Background()
	w, r, _ := rework5Setup(t, rework5Initial)

	// 测试自己占住唯一的池连接，让检查点停在等待连接上。
	held, err := w.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	baseWait := w.db.Stats().WaitCount
	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan error, 1)
	go func() {
		results <- w.UpdateCheckRunProgress(cancelled, rework5Run, []byte(rework5Initial), 1, []byte(rework5OneNode))
	}()
	rework5WaitStats(t, w.db, func(s sql.DBStats) bool { return s.WaitCount >= baseWait+1 })
	cancel()

	err = rework5Receive(t, results)
	t.Logf("cancelled while waiting for the connection: err=%v", err)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("被取消的检查点应返回取消错误，实际 %v", err)
	}
	// 这条连接没有开过事务，归还后保留在池里。
	_ = held.Close()
	if got := w.db.Stats().OpenConnections; got != 1 {
		t.Fatalf("未使用过的连接应保留在池里，实际 %d", got)
	}
	if got := rework5Payload(t, r, rework5Run); !bytes.Equal(got, []byte(rework5Initial)) {
		t.Fatalf("被取消的检查点留下了写入: %s", got)
	}
	if err := w.SaveCheckRun(ctx, CheckRun{ID: "run2", Status: "running", CreatedAt: time.Unix(42, 0), Payload: []byte(`{"id":"run2","status":"running","completed":0,"total":1,"results":[]}`)}); err != nil {
		t.Fatalf("取消之后的写入失败: %v", err)
	}
	if _, err := r.GetCheckRun(ctx, "run2"); err != nil {
		t.Fatalf("取消之后的写入返回成功却对独立连接不可见: %v", err)
	}
	if err := w.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5Initial), 1, []byte(rework5OneNode)); err != nil {
		t.Fatalf("取消之后的检查点失败: %v", err)
	}
	if got := rework5Payload(t, r, rework5Run); !bytes.Equal(got, []byte(rework5OneNode)) {
		t.Fatalf("取消之后的检查点未落库: %s", got)
	}
}

// 同一令牌、同一候选的两次并发重放：写入只执行一次，另一次识别为已生效。
func TestRework5ConcurrentIdenticalReplayAppliesOnce(t *testing.T) {
	ctx := context.Background()
	w, r, path := rework5Setup(t, rework5Initial)
	observer := rework5Store(t, path)
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS apply_log(id INTEGER PRIMARY KEY)`,
		`CREATE TRIGGER IF NOT EXISTS log_on_checkpoint AFTER UPDATE OF payload ON check_runs BEGIN INSERT INTO apply_log(id) VALUES (NULL); END`,
	} {
		if _, err := w.db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	start := make(chan struct{})
	results := make(chan error, 2)
	go func() {
		<-start
		results <- w.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5Initial), 1, []byte(rework5OneNode))
	}()
	go func() {
		<-start
		results <- r.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5Initial), 1, []byte(rework5OneNode))
	}()
	close(start)

	succeeded := 0
	var replay error
	for i := 0; i < 2; i++ {
		if err := rework5Receive(t, results); err == nil {
			succeeded++
		} else {
			replay = err
		}
	}
	if succeeded != 1 {
		t.Fatalf("应恰好一次写入成功，实际成功 %d 次，另一次 %v", succeeded, replay)
	}
	if !errors.Is(replay, ErrCheckRunAlreadyApplied) {
		t.Fatalf("重放应识别为已生效，实际 %v", replay)
	}
	if got := rework5Payload(t, observer, rework5Run); !bytes.Equal(got, []byte(rework5OneNode)) {
		t.Fatalf("落库内容不符: %s", got)
	}
	if got := rework5Count(t, observer, `SELECT count(*) FROM apply_log`); got != 1 {
		t.Fatalf("写入应恰好执行一次，实际 %d", got)
	}
}

// 过期读快照的锁错误（SQL 层的固定行为）：连接在一个读事务里读到旧版本之后，另一个
// 连接提交了新版本；此时它再做条件更新会立即得到 SQLITE_BUSY_SNAPSHOT(517)——不等待、
// 没有执行写入，错误文本里也没有 "SQLITE_BUSY" 字样。检查点的重试必须认出它。
func TestRework5StaleReadSnapshotIsRecognizedAsLockContention(t *testing.T) {
	ctx := context.Background()
	w, r, _ := rework5Setup(t, rework5Initial)
	if err := w.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5Initial), 1, []byte(rework5OneNode)); err != nil {
		t.Fatal(err)
	}

	conn, err := r.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN`); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = conn.ExecContext(context.Background(), `ROLLBACK`) }()
	var status string
	if err := conn.QueryRowContext(ctx, `SELECT status FROM check_runs WHERE id = ?`, rework5Run).Scan(&status); err != nil {
		t.Fatal(err)
	}
	// 读事务期间经另一条连接读取当前版本：它应仍是 oneNode。
	if seen := rework5Payload(t, w, rework5Run); !bytes.Equal(seen, []byte(rework5OneNode)) {
		t.Fatalf("读事务期间另一连接上的版本应为 oneNode: %s", seen)
	}
	// 读快照停在 oneNode；写者随后推进到 twoNode。
	if err := w.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5OneNode), 2, []byte(rework5TwoNode)); err != nil {
		t.Fatal(err)
	}

	_, err = conn.ExecContext(ctx, `UPDATE check_runs SET payload = ? WHERE id = ? AND status = 'running' AND payload = ?`,
		"stale write must not land", rework5Run, rework5OneNode)
	t.Logf("conditional update on a stale read snapshot: err=%v", err)
	if err == nil {
		t.Fatal("过期读快照上的写入被接受")
	}
	if !isLockContention(err) {
		t.Fatalf("过期快照的锁错误应被识别为锁争用: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `ROLLBACK`); err != nil {
		t.Fatal(err)
	}
	// 归还独占的连接：后面还要通过 r 自己的池发起调用。
	_ = conn.Close()
	if got := rework5Payload(t, w, rework5Run); !bytes.Equal(got, []byte(rework5TwoNode)) {
		t.Fatalf("被拒绝的写入改动了数据库: %s", got)
	}

	// 在新的读事务里用同一个过期令牌重试：被明确判定为冲突。
	const candidateC = `{"id":"run","clientRequestId":"client","status":"running","completed":2,"total":2,"results":[{"nodeId":"A"},{"nodeId":"C"}]}`
	if err := r.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5OneNode), 2, []byte(candidateC)); !errors.Is(err, ErrCheckRunConflict) {
		t.Fatalf("过期令牌应被判定为状态冲突，实际 %v", err)
	}
	if got := rework5Payload(t, w, rework5Run); !bytes.Equal(got, []byte(rework5TwoNode)) {
		t.Fatalf("被拒绝的重试改写了已提交的版本: %s", got)
	}
}

// 两个基于同一读的检查点并发提交不同的候选。无论两者的读快照与写锁如何交错，
// 都必须恰好一个提交；另一个被明确判定为状态冲突，再用同一令牌重试也仍是冲突。
func TestRework5SameReadWritersCommitExactlyOne(t *testing.T) {
	ctx := context.Background()
	w, r, path := rework5Setup(t, rework5Initial)
	observer := rework5Store(t, path)
	const candidateB = `{"id":"run","clientRequestId":"client","status":"running","completed":1,"total":2,"results":[{"nodeId":"B"}]}`

	// 结果按完成顺序送达，必须带上写者标识，不能假定先到的是 A。
	type outcome struct {
		writer string
		err    error
	}
	results := make(chan outcome, 2)
	start := make(chan struct{})
	go func() {
		<-start
		results <- outcome{"A", w.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5Initial), 1, []byte(rework5OneNode))}
	}()
	go func() {
		<-start
		results <- outcome{"B", r.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5Initial), 1, []byte(candidateB))}
	}()
	close(start)

	errs := map[string]error{}
	for i := 0; i < 2; i++ {
		select {
		case out := <-results:
			errs[out.writer] = out.err
		case <-time.After(30 * time.Second):
			t.Fatalf("等待写者返回超时，已收到 %d 个结果: %v", i, errs)
		}
	}
	errA, errB := errs["A"], errs["B"]
	t.Logf("writer A err=%v; writer B err=%v", errA, errB)
	if (errA == nil) == (errB == nil) {
		t.Fatalf("应恰好一个写者成功: A=%v B=%v", errA, errB)
	}
	winner, loserErr, loserCandidate, loserStore := "A", errB, candidateB, r
	if errA != nil {
		winner, loserErr, loserCandidate, loserStore = "B", errA, rework5OneNode, w
	}
	if !errors.Is(loserErr, ErrCheckRunConflict) {
		t.Fatalf("输家应被判定为状态冲突，实际 %v", loserErr)
	}
	want := rework5OneNode
	if winner == "B" {
		want = candidateB
	}
	if got := rework5Payload(t, observer, rework5Run); !bytes.Equal(got, []byte(want)) {
		t.Fatalf("落库内容应是赢家 %s 的候选，实际 %s", winner, got)
	}
	// 输家用同一令牌再试：仍是冲突，不会覆盖赢家。
	if err := loserStore.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5Initial), 1, []byte(loserCandidate)); !errors.Is(err, ErrCheckRunConflict) {
		t.Fatalf("输家重试应判定为冲突，实际 %v", err)
	}
	if got := rework5Payload(t, observer, rework5Run); !bytes.Equal(got, []byte(want)) {
		t.Fatalf("输家重试改写了赢家: %s", got)
	}
}

// 错误信息不含节点标识：校验失败与提交失败两条路径都检查，数据库字节不变。
func TestRework5ErrorsDoNotLeakNodeID(t *testing.T) {
	ctx := context.Background()
	const secret = "SYNTHETIC-PRIVATE-NODE-KEY-7qK"
	stored := fmt.Sprintf(`{"id":"run","clientRequestId":"client","status":"running","completed":1,"total":2,"results":[{"nodeId":%q}]}`, secret)
	dropping := `{"id":"run","clientRequestId":"client","status":"running","completed":2,"total":2,"results":[{"nodeId":"B"},{"nodeId":"C"}]}`
	preserving := fmt.Sprintf(`{"id":"run","clientRequestId":"client","status":"running","completed":2,"total":2,"results":[{"nodeId":%q},{"nodeId":"C"}]}`, secret)
	w, r, _ := rework5Setup(t, stored)

	err := w.UpdateCheckRunProgress(ctx, rework5Run, []byte(stored), 2, []byte(dropping))
	t.Logf("validation error: %v", err)
	if err == nil {
		t.Fatal("丢弃已提交结果的候选被接受")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("校验错误泄露节点标识: %v", err)
	}
	if got := rework5Payload(t, r, rework5Run); !bytes.Equal(got, []byte(stored)) {
		t.Fatalf("被拒绝的候选改动了数据库字节: %s", got)
	}

	rework5Gate(t, w)
	err = w.UpdateCheckRunProgress(ctx, rework5Run, []byte(stored), 2, []byte(preserving))
	t.Logf("commit error: %v", err)
	if err == nil {
		t.Fatal("外键延迟到提交才失败，检查点却报告成功")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("提交错误泄露节点标识: %v", err)
	}
	if got := rework5Payload(t, r, rework5Run); !bytes.Equal(got, []byte(stored)) {
		t.Fatalf("失败的提交改动了数据库字节: %s", got)
	}
}

// 已生效的重放按语义识别：候选的字节写法不同（键顺序、空白）也算已生效，且不会改写
// 落库字节。版本令牌则必须与持久层字节完全一致：语义相同而字节不同的令牌是过期版本。
func TestRework5ReplayIsSemanticButTokenIsByteExact(t *testing.T) {
	ctx := context.Background()
	w, r, _ := rework5Setup(t, rework5Initial)
	if err := w.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5Initial), 1, []byte(rework5OneNode)); err != nil {
		t.Fatal(err)
	}
	variant := []byte(`{ "results" : [ { "nodeId" : "A" } ] , "total" : 2 , "completed" : 1 , "status" : "running" , "clientRequestId" : "client" , "id" : "run" }`)
	if bytes.Equal(variant, []byte(rework5OneNode)) || !jsonEqual(variant, []byte(rework5OneNode)) {
		t.Fatal("测试前提：变体应与已落库载荷语义相同而字节不同")
	}

	if err := w.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5Initial), 1, variant); !errors.Is(err, ErrCheckRunAlreadyApplied) {
		t.Fatalf("语义等价的重放应识别为已生效，实际 %v", err)
	}
	if got := rework5Payload(t, r, rework5Run); !bytes.Equal(got, []byte(rework5OneNode)) {
		t.Fatalf("重放改写了落库字节: %s", got)
	}

	if err := w.UpdateCheckRunProgress(ctx, rework5Run, variant, 2, []byte(rework5TwoNode)); !errors.Is(err, ErrCheckRunConflict) {
		t.Fatalf("字节不同的版本令牌应被当作过期版本，实际 %v", err)
	}
	if got := rework5Payload(t, r, rework5Run); !bytes.Equal(got, []byte(rework5OneNode)) {
		t.Fatalf("过期令牌的候选改写了落库内容: %s", got)
	}

	if err := w.UpdateCheckRunProgress(ctx, rework5Run, []byte(rework5OneNode), 2, []byte(rework5TwoNode)); err != nil {
		t.Fatalf("字节一致的版本令牌被拒绝: %v", err)
	}
	if got := rework5Payload(t, r, rework5Run); !bytes.Equal(got, []byte(rework5TwoNode)) {
		t.Fatalf("更新未落库: %s", got)
	}
}
