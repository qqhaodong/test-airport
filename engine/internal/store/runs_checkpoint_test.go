package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

/* ------------------------------------------------------------------ *
 * IPCheck 逐节点进度持久化第一阶段：SQLite Store 检查点回归测试
 *
 * 背景：Runner 在检查每个节点后会调用 OnProgress 钩子，Desktop 通过
 * IPC 把进度快照发给 Engine，Engine 需要把它持久化到 SQLite。重启后
 * 任务虽然不能续跑，但历史记录必须保留已完成的部分——否则「检查了
 * 10 个节点，重启后只显示 0/10」是数据丢失。
 *
 * 本测试只覆盖 Store 层检查点更新逻辑，不涉及 Runner 或 UI。产品的
 * 进度丢失问题在本批不标记为已修复——需要 Runner 集成与端到端验证。
 * ------------------------------------------------------------------ */

// 场景 1：独立 SQLite 连接可读——检查点写入后，另开一个 Store 实例能读到最新进度。
func TestCheckpointReadableFromIndependentConnection(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")

	// 第一个连接：写入初始任务。
	st1, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开存储失败: %v", err)
	}
	payload1 := mustMarshal(t, map[string]any{
		"id":        "run-1",
		"status":    "running",
		"total":     3,
		"completed": 0,
		"results":   []any{},
	})
	if err := st1.SaveCheckRun(ctx, CheckRun{
		ID:        "run-1",
		Status:    "running",
		CreatedAt: time.Now(),
		Payload:   payload1,
	}); err != nil {
		t.Fatalf("写入初始任务失败: %v", err)
	}

	// 更新检查点：completed=1。
	payload2 := mustMarshal(t, map[string]any{
		"id":        "run-1",
		"status":    "running",
		"total":     3,
		"completed": 1,
		"results":   []any{map[string]any{"nodeId": "node-a", "status": "ok"}},
	})
	// rework5: 传入旧 payload 作为版本令牌。
	if err := st1.UpdateCheckRunProgress(ctx, "run-1", payload1, 1, payload2); err != nil {
		t.Fatalf("更新检查点失败: %v", err)
	}
	if err := st1.Close(); err != nil {
		t.Fatalf("关闭第一个连接失败: %v", err)
	}

	// 第二个连接：独立打开，验证能读到 completed=1。
	st2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开存储失败: %v", err)
	}
	defer func() { _ = st2.Close() }()

	run, err := st2.GetCheckRun(ctx, "run-1")
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	var decoded struct {
		Completed int `json:"completed"`
	}
	if err := json.Unmarshal(run.Payload, &decoded); err != nil {
		t.Fatalf("载荷解析失败: %v", err)
	}
	if decoded.Completed != 1 {
		t.Fatalf("重开后应读到 completed=1，实际 %d", decoded.Completed)
	}
}

// 场景 2：重开后结果有序保留——关闭再打开后，检查点记录的 results 数组完整可读。
func TestCheckpointResultsPreservedAcrossReopen(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")

	st1, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开存储失败: %v", err)
	}

	// 初始 running，completed=0。
	payload1 := mustMarshal(t, map[string]any{
		"id":        "run-2",
		"status":    "running",
		"total":     4,
		"completed": 0,
		"results":   []any{},
	})
	if err := st1.SaveCheckRun(ctx, CheckRun{
		ID:        "run-2",
		Status:    "running",
		CreatedAt: time.Now(),
		Payload:   payload1,
	}); err != nil {
		t.Fatalf("写入初始任务失败: %v", err)
	}

	// 检查点 1：node-a。
	payload2 := mustMarshal(t, map[string]any{
		"id":        "run-2",
		"status":    "running",
		"total":     4,
		"completed": 1,
		"results": []any{
			map[string]any{"nodeId": "node-a", "nodeName": "节点 A", "status": "ok"},
		},
	})
	// rework5: 传入旧 payload 作为版本令牌。
	if err := st1.UpdateCheckRunProgress(ctx, "run-2", payload1, 1, payload2); err != nil {
		t.Fatalf("更新检查点 1 失败: %v", err)
	}

	// 检查点 2：node-b。
	payload3 := mustMarshal(t, map[string]any{
		"id":        "run-2",
		"status":    "running",
		"total":     4,
		"completed": 2,
		"results": []any{
			map[string]any{"nodeId": "node-a", "nodeName": "节点 A", "status": "ok"},
			map[string]any{"nodeId": "node-b", "nodeName": "节点 B", "status": "timeout"},
		},
	})
	// rework5: 传入旧 payload 作为版本令牌。
	if err := st1.UpdateCheckRunProgress(ctx, "run-2", payload2, 2, payload3); err != nil {
		t.Fatalf("更新检查点 2 失败: %v", err)
	}
	if err := st1.Close(); err != nil {
		t.Fatalf("关闭失败: %v", err)
	}

	// 重开，验证 results 数组有序保留。
	st2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开存储失败: %v", err)
	}
	defer func() { _ = st2.Close() }()

	run, err := st2.GetCheckRun(ctx, "run-2")
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	var decoded struct {
		Completed int `json:"completed"`
		Results   []struct {
			NodeID   string `json:"nodeId"`
			NodeName string `json:"nodeName"`
			Status   string `json:"status"`
		} `json:"results"`
	}
	if err := json.Unmarshal(run.Payload, &decoded); err != nil {
		t.Fatalf("载荷解析失败: %v", err)
	}
	if decoded.Completed != 2 {
		t.Fatalf("应保留 completed=2，实际 %d", decoded.Completed)
	}
	if len(decoded.Results) != 2 {
		t.Fatalf("应保留 2 条结果，实际 %d", len(decoded.Results))
	}
	if decoded.Results[0].NodeID != "node-a" || decoded.Results[1].NodeID != "node-b" {
		t.Fatalf("results 顺序应为 node-a, node-b，实际 %v", decoded.Results)
	}
}

// 场景 3：重复重试不重复计数——单节点重试多次时，completed 单调递增，不会被旧值覆盖。
func TestCheckpointRejectsDuplicateRetry(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	payload1 := mustMarshal(t, map[string]any{
		"id":        "run-3",
		"status":    "running",
		"total":     3,
		"completed": 0,
		"results":   []any{},
	})
	if err := st.SaveCheckRun(ctx, CheckRun{
		ID:        "run-3",
		Status:    "running",
		CreatedAt: time.Now(),
		Payload:   payload1,
	}); err != nil {
		t.Fatalf("写入初始任务失败: %v", err)
	}

	// 第一次检查：completed=1。
	payload2 := mustMarshal(t, map[string]any{
		"id":        "run-3",
		"status":    "running",
		"total":     3,
		"completed": 1,
		"results":   []any{map[string]any{"nodeId": "node-a", "status": "ok"}},
	})
	// rework5: 传入旧 payload 作为版本令牌。
	if err := st.UpdateCheckRunProgress(ctx, "run-3", payload1, 1, payload2); err != nil {
		t.Fatalf("第一次检查点更新失败: %v", err)
	}

	// 模拟重试：再次尝试写 completed=1（单节点超时重试，回调再次触发）。
	payload3 := mustMarshal(t, map[string]any{
		"id":        "run-3",
		"status":    "running",
		"total":     3,
		"completed": 1,
		"results":   []any{map[string]any{"nodeId": "node-a", "status": "ok"}},
	})
	// rework5: 用首次读取的 payload1 重试相同候选；payload2 已是当前版本，识别为已应用。
	err := st.UpdateCheckRunProgress(ctx, "run-3", payload1, 1, payload3)
	if !errors.Is(err, ErrCheckRunAlreadyApplied) {
		t.Fatalf("重复写相同 completed 且载荷一致应返回 ErrCheckRunAlreadyApplied，实际 %v", err)
	}

	// 再尝试写更小的值 completed=0（逻辑错误或并发竞争）。
	payload4 := mustMarshal(t, map[string]any{
		"id":        "run-3",
		"status":    "running",
		"total":     3,
		"completed": 0,
		"results":   []any{},
	})
	// rework5: 用实际落库的 payload2 作为 prior；递减候选在推进校验阶段被拒绝。
	err = st.UpdateCheckRunProgress(ctx, "run-3", payload2, 0, payload4)
	if err != ErrCheckRunConflict {
		t.Fatalf("写入更小 completed 应返回 ErrCheckRunConflict，实际 %v", err)
	}

	// 验证落库值仍为 completed=1，未被覆盖。
	run, err := st.GetCheckRun(ctx, "run-3")
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	var decoded struct {
		Completed int `json:"completed"`
	}
	if err := json.Unmarshal(run.Payload, &decoded); err != nil {
		t.Fatalf("载荷解析失败: %v", err)
	}
	if decoded.Completed != 1 {
		t.Fatalf("重复写不应改变 completed，应保持 1，实际 %d", decoded.Completed)
	}
}

// 场景 4：已持久化 completed=2 后，回退到 completed=1 被拒绝；基于同一完整旧载荷的
// completed=3 合法推进可提交。第五版另有同 completed 不同版本的精确 CAS 回归测试。
func TestCheckpointConcurrentWritersOnlyOneSucceeds(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	payload1 := mustMarshal(t, map[string]any{
		"id":        "run-4",
		"status":    "running",
		"total":     5,
		"completed": 2,
		"results": []any{
			map[string]any{"nodeId": "node-a", "status": "ok"},
			map[string]any{"nodeId": "node-b", "status": "ok"},
		},
	})
	if err := st.SaveCheckRun(ctx, CheckRun{
		ID:        "run-4",
		Status:    "running",
		CreatedAt: time.Now(),
		Payload:   payload1,
	}); err != nil {
		t.Fatalf("写入初始任务失败: %v", err)
	}

	// 回退候选：prior 是当前 payload1（completed=2），candidate 的 completed=1，必须拒绝。
	payloadOld := mustMarshal(t, map[string]any{
		"id":        "run-4",
		"status":    "running",
		"total":     5,
		"completed": 1,
		"results":   []any{map[string]any{"nodeId": "node-a", "status": "ok"}},
	})
	err := st.UpdateCheckRunProgress(ctx, "run-4", payload1, 1, payloadOld)
	if err != ErrCheckRunConflict {
		t.Fatalf("旧版本写者应被拒绝，期望 ErrCheckRunConflict，实际 %v", err)
	}

	// 新版本写者：写 completed=3（大于已落库 2）。
	payloadNew := mustMarshal(t, map[string]any{
		"id":        "run-4",
		"status":    "running",
		"total":     5,
		"completed": 3,
		"results": []any{
			map[string]any{"nodeId": "node-a", "status": "ok"},
			map[string]any{"nodeId": "node-b", "status": "ok"},
			map[string]any{"nodeId": "node-c", "status": "timeout"},
		},
	})
	// 基于当前完整旧载荷 payload1 的合法推进。
	if err := st.UpdateCheckRunProgress(ctx, "run-4", payload1, 3, payloadNew); err != nil {
		t.Fatalf("新版本写者应成功，实际失败: %v", err)
	}

	// 验证落库值为 3，未被旧值覆盖。
	run, err := st.GetCheckRun(ctx, "run-4")
	if err != nil {
		t.Fatalf("读取任务失败: %v", err)
	}
	var decoded struct {
		Completed int `json:"completed"`
	}
	if err := json.Unmarshal(run.Payload, &decoded); err != nil {
		t.Fatalf("载荷解析失败: %v", err)
	}
	if decoded.Completed != 3 {
		t.Fatalf("应保留新版本 completed=3，实际 %d", decoded.Completed)
	}
}

// 场景 5：终态不被检查点覆盖——任务已 done/canceled/failed 后，检查点更新应被拒绝。
func TestCheckpointRejectsTerminalStateOverwrite(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	for _, status := range []string{"done", "canceled", "failed"} {
		id := "run-terminal-" + status
		payload := mustMarshal(t, map[string]any{
			"id":        id,
			"status":    status,
			"total":     3,
			"completed": 3,
			"results": []any{
				map[string]any{"nodeId": "node-a", "status": "ok"},
				map[string]any{"nodeId": "node-b", "status": "ok"},
				map[string]any{"nodeId": "node-c", "status": "timeout"},
			},
		})
		if err := st.SaveCheckRun(ctx, CheckRun{
			ID:        id,
			Status:    status,
			CreatedAt: time.Now(),
			Payload:   payload,
		}); err != nil {
			t.Fatalf("写入 %s 任务失败: %v", status, err)
		}

		// 模拟调用方在任务转终态前读到的 running 版本：candidate 从它合法推进，
		// 因而必须由持久层的终态保护拒绝，而不是被输入校验提前挡住。
		runningPrior := mustMarshal(t, map[string]any{
			"id":        id,
			"status":    "running",
			"total":     3,
			"completed": 1,
			"results":   []any{map[string]any{"nodeId": "node-a", "status": "ok"}},
		})
		// 尝试更新检查点：应被拒绝。
		payloadNew := mustMarshal(t, map[string]any{
			"id":        id,
			"status":    "running",
			"total":     3,
			"completed": 2,
			"results": []any{
				map[string]any{"nodeId": "node-a", "status": "ok"},
				map[string]any{"nodeId": "node-b", "status": "ok"},
			},
		})
		err := st.UpdateCheckRunProgress(ctx, id, runningPrior, 2, payloadNew)
		if err != ErrCheckRunConflict {
			t.Fatalf("%s 任务不应被检查点覆盖，期望 ErrCheckRunConflict，实际 %v", status, err)
		}

		// 验证落库状态仍为终态，completed 仍为 3。
		run, err := st.GetCheckRun(ctx, id)
		if err != nil {
			t.Fatalf("读取 %s 任务失败: %v", status, err)
		}
		if run.Status != status {
			t.Fatalf("%s 状态应保持不变，实际 %s", status, run.Status)
		}
		var decoded struct {
			Completed int `json:"completed"`
		}
		if err := json.Unmarshal(run.Payload, &decoded); err != nil {
			t.Fatalf("%s 载荷解析失败: %v", status, err)
		}
		if decoded.Completed != 3 {
			t.Fatalf("%s 任务 completed 应保持 3，实际 %d", status, decoded.Completed)
		}
	}
}

// 场景 6：失败时不报成功——UpdateCheckRunProgress 在遇到冲突、终态覆盖、
// 或不存在记录时，必须返回错误，不能静默成功。
func TestCheckpointFailsLoudlyOnConflict(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	// 子场景 6.1：记录不存在。调用方曾读到过的 running 版本本身不要求仍在库中。
	missingPrior := mustMarshal(t, map[string]any{
		"id":        "run-nonexist",
		"status":    "running",
		"total":     1,
		"completed": 0,
		"results":   []any{},
	})
	payloadNonExist := mustMarshal(t, map[string]any{
		"id":        "run-nonexist",
		"status":    "running",
		"total":     1,
		"completed": 1,
		"results":   []any{map[string]any{"nodeId": "node-x"}},
	})
	err := st.UpdateCheckRunProgress(ctx, "run-nonexist", missingPrior, 1, payloadNonExist)
	if err != ErrNotFound {
		t.Fatalf("记录不存在应返回 ErrNotFound，实际 %v", err)
	}

	// 子场景 6.2：已为终态 done，尝试检查点更新。
	payload := mustMarshal(t, map[string]any{
		"id":        "run-done",
		"status":    "done",
		"total":     2,
		"completed": 2,
		"results": []any{
			map[string]any{"nodeId": "node-a", "status": "ok"},
			map[string]any{"nodeId": "node-b", "status": "ok"},
		},
	})
	if err := st.SaveCheckRun(ctx, CheckRun{
		ID:        "run-done",
		Status:    "done",
		CreatedAt: time.Now(),
		Payload:   payload,
	}); err != nil {
		t.Fatalf("写入 done 任务失败: %v", err)
	}
	// 调用方在任务写成 done 之前读到的 running 版本；candidate 是它的合法推进。
	runningPrior := mustMarshal(t, map[string]any{
		"id":        "run-done",
		"status":    "running",
		"total":     2,
		"completed": 0,
		"results":   []any{},
	})
	payloadUpdate := mustMarshal(t, map[string]any{
		"id":        "run-done",
		"status":    "running",
		"total":     2,
		"completed": 1,
		"results":   []any{map[string]any{"nodeId": "node-a", "status": "ok"}},
	})
	err = st.UpdateCheckRunProgress(ctx, "run-done", runningPrior, 1, payloadUpdate)
	if err != ErrCheckRunConflict {
		t.Fatalf("终态任务检查点更新应返回 ErrCheckRunConflict，实际 %v", err)
	}

	// 子场景 6.3：completed 未单调递增。
	payload2 := mustMarshal(t, map[string]any{
		"id":        "run-monotonic",
		"status":    "running",
		"total":     3,
		"completed": 2,
		"results": []any{
			map[string]any{"nodeId": "node-a", "status": "ok"},
			map[string]any{"nodeId": "node-b", "status": "ok"},
		},
	})
	if err := st.SaveCheckRun(ctx, CheckRun{
		ID:        "run-monotonic",
		Status:    "running",
		CreatedAt: time.Now(),
		Payload:   payload2,
	}); err != nil {
		t.Fatalf("写入 running 任务失败: %v", err)
	}
	payloadOld := mustMarshal(t, map[string]any{
		"id":        "run-monotonic",
		"status":    "running",
		"total":     3,
		"completed": 1,
		"results":   []any{map[string]any{"nodeId": "node-a", "status": "ok"}},
	})
	// rework5: 传入 payload2 (completed=2) 作为旧版本，尝试写 payloadOld (completed=1) 会被拒绝。
	err = st.UpdateCheckRunProgress(ctx, "run-monotonic", payload2, 1, payloadOld)
	if err != ErrCheckRunConflict {
		t.Fatalf("旧 completed 应返回 ErrCheckRunConflict，实际 %v", err)
	}
}

// mustMarshal 是测试辅助函数：序列化失败时直接 fatal。
func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal 失败: %v", err)
	}
	return b
}

// TestOutsideCheckpointContract 是外部契约验证测试集（从 release ledger independent.jsonl 转正）。
//
// 在独立 SQLite 连接下验证：
//   - 旧版本条件原子提交：两个基于相同读的写者只有一个生效；
//   - 区分已生效重试与冲突：相同载荷重试返回 ErrCheckRunAlreadyApplied，不同候选返回 ErrCheckRunConflict；
//   - 验证运行身份/状态/数量：载荷 id 与 completed 不匹配时拒绝写入；
//   - 事务错误后不写入：延迟约束失败时回滚；
//   - 终态不回退：done/canceled/failed/interrupted 拒绝检查点更新。
func TestOutsideCheckpointContract(t *testing.T) {
	ctx := context.Background()
	const id = "run"
	rView := func(t *testing.T, id, status string, ids ...string) []byte {
		t.Helper()
		a := []map[string]string{}
		for _, n := range ids {
			a = append(a, map[string]string{"nodeId": n})
		}
		b, e := json.Marshal(map[string]any{"id": id, "status": status, "completed": len(ids), "total": 4, "results": a, "clientRequestId": "client"})
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	init := rView(t, id, "running")
	a := rView(t, id, "running", "A")
	ab := rView(t, id, "running", "A", "B")
	bc := rView(t, id, "running", "B", "C")
	b := rView(t, id, "running", "B")
	setup := func(t *testing.T) (*Store, *Store, string) {
		t.Helper()
		db := filepath.Join(t.TempDir(), "fixture.sqlite")
		s, e := Open(ctx, db)
		if e != nil {
			t.Fatal(e)
		}
		q, e := Open(ctx, db)
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { _ = s.Close(); _ = q.Close() })
		if e := s.SaveCheckRun(ctx, CheckRun{ID: id, ClientRequestID: "client", Status: "running", CreatedAt: time.Unix(42, 0), Payload: init}); e != nil {
			t.Fatal(e)
		}
		return s, q, db
	}
	read := func(t *testing.T, q *Store, want []byte) {
		t.Helper()
		row, e := q.GetCheckRun(ctx, id)
		if e != nil {
			t.Fatal(e)
		}
		if !bytes.Equal(row.Payload, want) {
			t.Fatalf("want=%s got=%s", want, row.Payload)
		}
	}
	t.Run("VisibleWhileWriterOpenAndRetainedOnReconcile", func(t *testing.T) {
		s, q, db := setup(t)
		// rework5: 传入 init (completed=0) 作为旧版本。
		if e := s.UpdateCheckRunProgress(ctx, id, init, 2, ab); e != nil {
			t.Fatal(e)
		}
		read(t, q, ab)
		r, e := q.FindCheckRunByClientRequestID(ctx, "client")
		if e != nil || !r.CreatedAt.Equal(time.Unix(42, 0)) {
			t.Fatalf("identity/created: %v %v", r.CreatedAt, e)
		}
		_ = s.Close()
		_ = q.Close()
		v, e := Open(ctx, db)
		if e != nil {
			t.Fatal(e)
		}
		defer v.Close()
		if n, e := v.ReconcileInterruptedRuns(ctx); e != nil || n != 1 {
			t.Fatal(n, e)
		}
		r, e = v.GetCheckRun(ctx, id)
		if e != nil {
			t.Fatal(e)
		}
		var x struct {
			Status           string
			Completed, Total int
			Results          []struct{ NodeID string }
		}
		if e := json.Unmarshal(r.Payload, &x); e != nil || x.Status != "interrupted" || r.Status != "interrupted" || x.Completed != 2 || x.Total != 4 || len(x.Results) != 2 || x.Results[0].NodeID != "A" || x.Results[1].NodeID != "B" {
			t.Fatalf("incorrect recovery: %s %v", r.Payload, e)
		}
	})
	t.Run("SameReplayDistinguishableFromDifferentCandidate", func(t *testing.T) {
		s, q, _ := setup(t)
		// rework5: 传入 init 作为旧版本。
		if e := s.UpdateCheckRunProgress(ctx, id, init, 1, a); e != nil {
			t.Fatal(e)
		}
		// rework5: 重试使用相同 init→a，检测到已应用。
		same := s.UpdateCheckRunProgress(ctx, id, init, 1, a)
		// rework5: 不同候选 init→b，但当前已是 a，CAS 失败。
		different := s.UpdateCheckRunProgress(ctx, id, init, 1, b)
		read(t, q, a)
		if !errors.Is(same, ErrCheckRunAlreadyApplied) {
			t.Fatalf("same replay should return ErrCheckRunAlreadyApplied, got %v", same)
		}
		if !errors.Is(different, ErrCheckRunConflict) {
			t.Fatalf("different candidate should return ErrCheckRunConflict, got %v", different)
		}
	})
	t.Run("TwoCandidatesBasedOnSameReadOneMayAdvance", func(t *testing.T) {
		s, q, _ := setup(t)
		ready := make(chan error, 2)
		first := make(chan struct{})
		after := make(chan struct{})
		done := make(chan error, 1)
		go func() {
			r, e := s.GetCheckRun(ctx, id)
			if e == nil && !bytes.Equal(r.Payload, init) {
				e = errors.New("expected initial row")
			}
			ready <- e
			<-first
			// rework5: 传入读到的 init 作为旧版本。
			e = s.UpdateCheckRunProgress(ctx, id, init, 1, a)
			done <- e
			close(after)
		}()
		second := make(chan error, 1)
		go func() {
			r, e := q.GetCheckRun(ctx, id)
			if e == nil && !bytes.Equal(r.Payload, init) {
				e = errors.New("expected initial row")
			}
			ready <- e
			<-after
			// rework5: 传入读到的 init 作为旧版本，但 s 已更新为 a，CAS 失败。
			second <- q.UpdateCheckRunProgress(ctx, id, init, 2, bc)
		}()
		e1, e2 := <-ready, <-ready
		close(first)
		fst, snd := <-done, <-second
		if e1 != nil || e2 != nil || fst != nil {
			t.Fatal(e1, e2, fst)
		}
		if snd == nil {
			r, _ := q.GetCheckRun(ctx, id)
			t.Errorf("same initial read, both writers succeeded; A disappeared from payload: %s", r.Payload)
		}
		read(t, q, a)
	})
	t.Run("EqualCountConcurrency", func(t *testing.T) {
		s, q, _ := setup(t)
		start := make(chan struct{})
		res := make(chan error, 2)
		// rework5: 两个并发写者基于同一旧版本 init。
		go func() { <-start; res <- s.UpdateCheckRunProgress(ctx, id, init, 1, a) }()
		go func() { <-start; res <- q.UpdateCheckRunProgress(ctx, id, init, 1, b) }()
		close(start)
		e1, e2 := <-res, <-res
		if (e1 == nil) == (e2 == nil) {
			t.Fatalf("expected one winner: %v %v", e1, e2)
		}
		r, e := q.GetCheckRun(ctx, id)
		if e != nil || !bytes.Equal(r.Payload, a) && !bytes.Equal(r.Payload, b) {
			t.Fatalf("invalid persisted row %s %v", r.Payload, e)
		}
	})
	t.Run("IdentityAndCountMatchStoredPayload", func(t *testing.T) {
		s, q, _ := setup(t)
		bad := rView(t, "other", "running")
		// rework5: 传入 init 作为旧版本，但 bad payload 有不同的 id。
		e := s.UpdateCheckRunProgress(ctx, id, init, 1, bad)
		if e == nil {
			t.Errorf("saved payload for different id and completed count")
		}
		read(t, q, init)
	})
	t.Run("DeferredConstraintRollsBackAtCommit", func(t *testing.T) {
		s, q, _ := setup(t)
		for _, stmt := range []string{"CREATE TABLE review_parent(id INTEGER PRIMARY KEY)", "CREATE TABLE review_child(id INTEGER REFERENCES review_parent(id) DEFERRABLE INITIALLY DEFERRED)", "CREATE TRIGGER review_on_write AFTER UPDATE OF payload ON check_runs BEGIN INSERT INTO review_child VALUES (1); END"} {
			if _, e := s.db.ExecContext(ctx, stmt); e != nil {
				t.Fatal(e)
			}
		}
		// rework5: 传入 init 作为旧版本。
		e := s.UpdateCheckRunProgress(ctx, id, init, 1, a)
		if e == nil {
			t.Error("false success on commit failure")
		}
		t.Logf("update error: %v", e)
		read(t, q, init)
		var n int
		if e := q.db.QueryRowContext(ctx, "SELECT count(*) FROM review_child").Scan(&n); e != nil || n != 0 {
			t.Fatalf("rolled-back side effect count: %d, %v", n, e)
		}
	})
	t.Run("TerminalAndMissingNotUpdated", func(t *testing.T) {
		s, q, _ := setup(t)
		unknownPrior := rView(t, "unknown", "running")
		unknownPayload := rView(t, "unknown", "running", "A")
		if e := s.UpdateCheckRunProgress(ctx, "unknown", unknownPrior, 1, unknownPayload); !errors.Is(e, ErrNotFound) {
			t.Fatal(e)
		}
		for _, state := range []string{"done", "canceled", "failed", "interrupted"} {
			v := rView(t, id, state, "A")
			if e := s.SaveCheckRun(ctx, CheckRun{ID: id, Status: state, Payload: v}); e != nil {
				t.Fatal(e)
			}
			// 调用方在转终态前读到的 running 版本 a：候选 ab 是它的合法推进。
			if e := s.UpdateCheckRunProgress(ctx, id, a, 2, ab); e == nil {
				t.Error(state)
			}
			read(t, q, v)
		}
	})
}

// TestCodexSlotPreservationContract 是 Codex 独立复验的 11 项槽位契约夹具（rework4）。
//
// 验证：
//   - 同 ID 结果的完整内容（latency/nodeName）和相对顺序不可改写；
//   - 允许合法插槽（[A,B] → [A,C,B]）；
//   - total 在任务生命周期中稳定；
//   - completed 不可超出 total；
//   - 语义等价的 JSON（转义、键顺序）视为相同。
func TestCodexSlotPreservationContract(t *testing.T) {
	const id = "run"
	const one = `{"nodeId":"same","nodeName":"A","latency":{"latencyMs":13}}`
	const two = `{"nodeId":"same","nodeName":"B","latency":{"latencyMs":21}}`
	const third = `{"nodeId":"three","nodeName":"C"}`
	const fourth = `{"nodeId":"four","nodeName":"D"}`
	const altered = `{"nodeId":"same","nodeName":"A","latency":{"latencyMs":14}}`
	const equivalent = `{ "latency": { "latencyMs":13 }, "nodeName":"\u0041", "nodeId":"same" }`
	makeView := func(total int, slots []string) []byte {
		return []byte(fmt.Sprintf(`{"id":"run","clientRequestId":"client","status":"running","completed":%d,"total":%d,"results":[%s]}`, len(slots), total, strings.Join(slots, ",")))
	}
	type scenario struct {
		name               string
		oldTotal, newTotal int
		old, new           []string
		accept             bool
	}
	rows := []scenario{
		{"PermitInterleavedSameIDSlots", 4, 4, []string{one, two}, []string{one, third, two}, true},
		{"RejectMutationOfEarlierSlot", 4, 4, []string{one, two}, []string{altered, two, third}, false},
		{"RejectReorderOfPriorSameIDSlots", 4, 4, []string{one, two}, []string{two, one, third}, false},
		{"RejectDroppingOneOfTwoSameIDSlots", 4, 4, []string{one, two}, []string{one, third, fourth}, false},
		{"RejectDroppingIdenticalOccurrence", 4, 4, []string{one, one}, []string{one, third, fourth}, false},
		{"AllowPreservingBothIdenticalOccurrences", 4, 4, []string{one, one}, []string{one, third, one}, true},
		{"AllowEarlierInputSlotToArriveLater", 4, 4, []string{two}, []string{one, two}, true},
		{"AllowEquivalentEscapedReorderedObject", 4, 4, []string{one}, []string{equivalent, third}, true},
		{"RefuseLargerTotal", 3, 4, []string{one}, []string{one, two}, false},
		{"RefuseSmallerTotal", 4, 3, []string{one}, []string{one, two}, false},
		{"RefuseCompletedBeyondUnchangedTotal", 2, 2, []string{one}, []string{one, two, third}, false},
	}
	ctx := context.Background()
	semantic := func(t *testing.T, b []byte) any {
		t.Helper()
		var x any
		if err := json.Unmarshal(b, &x); err != nil {
			t.Fatal(err)
		}
		return x
	}
	for _, s := range rows {
		t.Run(s.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "slots.sqlite")
			wr, e := Open(ctx, path)
			if e != nil {
				t.Fatal(e)
			}
			defer wr.Close()
			rd, e := Open(ctx, path)
			if e != nil {
				t.Fatal(e)
			}
			defer rd.Close()
			old, newValue := makeView(s.oldTotal, s.old), makeView(s.newTotal, s.new)
			if e := wr.SaveCheckRun(ctx, CheckRun{ID: id, ClientRequestID: "client", Status: "running", CreatedAt: time.Unix(42, 0), Payload: old}); e != nil {
				t.Fatal(e)
			}
			pre, e := rd.GetCheckRun(ctx, id)
			if e != nil {
				t.Fatal(e)
			}
			if !bytes.Equal(pre.Payload, old) {
				t.Fatal("before mismatch")
			}
			// 版本令牌是独立连接实际读到的旧载荷。
			err := wr.UpdateCheckRunProgress(ctx, id, pre.Payload, len(s.new), newValue)
			if s.accept && err != nil {
				t.Errorf("legal extension rejected: %v", err)
			}
			if !s.accept && (err == nil || errors.Is(err, ErrCheckRunAlreadyApplied)) {
				t.Errorf("invalid extension reported saved: %v", err)
			}
			actual, e := rd.GetCheckRun(ctx, id)
			if e != nil {
				t.Fatal(e)
			}
			want := old
			if s.accept {
				want = newValue
			}
			if !reflect.DeepEqual(semantic(t, actual.Payload), semantic(t, want)) {
				t.Errorf("persisted mismatch: got=%s want=%s", actual.Payload, want)
			}
		})
	}
}

// TestCodexQueuedRunningBoundary 是 Codex queued 边界探针（rework4）。
//
// 验证：checkpoint 只更新 running 行，queued 行拒绝更新。
func TestCodexQueuedRunningBoundary(t *testing.T) {
	for _, state := range []string{"queued", "running"} {
		t.Run(state, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "boundary.sqlite")
			wr, err := Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			defer wr.Close()
			rd, err := Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			defer rd.Close()
			prior := []byte(`{"id":"run","status":"` + state + `","completed":0,"total":2,"results":[]}`)
			candidate := []byte(`{"id":"run","status":"running","completed":1,"total":2,"results":[{"nodeId":"A"}]}`)
			if err := wr.SaveCheckRun(ctx, CheckRun{ID: "run", Status: state, CreatedAt: time.Unix(42, 0), Payload: prior}); err != nil {
				t.Fatal(err)
			}
			err = wr.UpdateCheckRunProgress(ctx, "run", prior, 1, candidate)
			row, readErr := rd.GetCheckRun(ctx, "run")
			if readErr != nil {
				t.Fatal(readErr)
			}
			var body struct{ Status string }
			if e := json.Unmarshal(row.Payload, &body); e != nil {
				t.Fatal(e)
			}
			t.Logf("initial_row=%s update_error=%v final_row=%s final_payload_status=%s payload=%s", state, err, row.Status, body.Status, row.Payload)
			// rework4: checkpoint 只更新 running 行。
			if state == "queued" {
				if err == nil {
					t.Fatalf("queued 行不应被 checkpoint 更新")
				}
				if !bytes.Equal(row.Payload, prior) {
					t.Fatalf("queued 行正文不应变化")
				}
			} else {
				if err != nil {
					t.Fatalf("running 行应被 checkpoint 更新: %v", err)
				}
				if !bytes.Equal(row.Payload, candidate) {
					t.Fatalf("running 行应更新为新正文")
				}
			}
		})
	}
}
