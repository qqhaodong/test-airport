package store

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"
)

/* ------------------------------------------------------------------ *
 * Task 6（M4）：强退后的「幽灵运行」对账
 *
 * 应用被强杀时，check_runs 里会留下 status=queued / running 的记录。
 * 引擎重启后这些任务已经不存在了——若不对账，界面会永远显示「运行中」，
 * 用户既不能取消也看不到结论。正确做法：启动时把非终态记录改成
 * interrupted，保留已有结果（已完成的部分仍然可读），并明确它不能续跑。
 * ------------------------------------------------------------------ */

func seedRun(t *testing.T, st *Store, id, status string) []byte {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"id":        id,
		"status":    status,
		"total":     4,
		"completed": 1,
		"results": []map[string]any{
			{"nodeId": "node-a", "nodeName": "节点 A", "status": "ok"},
		},
	})
	if err != nil {
		t.Fatalf("构造 %s 载荷失败: %v", id, err)
	}
	if err := st.SaveCheckRun(context.Background(), CheckRun{
		ID:        id,
		Status:    status,
		CreatedAt: time.Now().Add(-time.Minute),
		Payload:   payload,
	}); err != nil {
		t.Fatalf("落库 %s 失败: %v", id, err)
	}
	return payload
}

func TestReconcileInterruptedRunsMarksOnlyNonTerminal(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开存储失败: %v", err)
	}
	defer func() { _ = st.Close() }()

	seedRun(t, st, "run-queued", "queued")
	seedRun(t, st, "run-running", "running")
	seedRun(t, st, "run-done", "done")
	seedRun(t, st, "run-canceled", "canceled")

	before, err := st.CountCheckRuns(ctx)
	if err != nil {
		t.Fatalf("统计失败: %v", err)
	}

	changed, err := st.ReconcileInterruptedRuns(ctx)
	if err != nil {
		t.Fatalf("对账失败: %v", err)
	}
	if changed != 2 {
		t.Fatalf("应只对账 2 条非终态运行，实际 %d", changed)
	}

	// 记录一条都不能少：对账是改状态，不是删历史。
	after, err := st.CountCheckRuns(ctx)
	if err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if after != before {
		t.Fatalf("对账不能改变记录数：before=%d after=%d", before, after)
	}

	for id, want := range map[string]string{
		"run-queued":   "interrupted",
		"run-running":  "interrupted",
		"run-done":     "done",
		"run-canceled": "canceled",
	} {
		record, err := st.GetCheckRun(ctx, id)
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", id, err)
		}
		if record.Status != want {
			t.Fatalf("%s 的列状态应为 %s，实际 %s", id, want, record.Status)
		}
		var payload struct {
			Status        string `json:"status"`
			InterruptedAt string `json:"interruptedAt"`
			Total         int    `json:"total"`
			Completed     int    `json:"completed"`
			Results       []struct {
				NodeID string `json:"nodeId"`
				Status string `json:"status"`
			} `json:"results"`
		}
		if err := json.Unmarshal(record.Payload, &payload); err != nil {
			t.Fatalf("%s 载荷不是合法 JSON: %v", id, err)
		}
		if payload.Status != want {
			t.Fatalf("%s 载荷里的 status 应为 %s，实际 %s", id, want, payload.Status)
		}
		if want == "interrupted" {
			if payload.InterruptedAt == "" {
				t.Fatalf("%s 应记录 interruptedAt，便于界面说明「何时中断」", id)
			}
			// 已完成的部分必须保留：中断不等于清零。
			if payload.Total != 4 || payload.Completed != 1 || len(payload.Results) != 1 {
				t.Fatalf("%s 对账不能抹掉已完成进度：%+v", id, payload)
			}
		} else if payload.InterruptedAt != "" {
			t.Fatalf("%s 是终态，不应被标记 interruptedAt", id)
		}
	}

	// 幂等：再对账一次不应再改任何记录。
	again, err := st.ReconcileInterruptedRuns(ctx)
	if err != nil {
		t.Fatalf("二次对账失败: %v", err)
	}
	if again != 0 {
		t.Fatalf("二次对账应无事可做，实际改了 %d 条", again)
	}
}

// 载荷损坏时不能让启动流程崩掉：列状态照样改成 interrupted，载荷原样保留。
func TestReconcileInterruptedRunsSurvivesCorruptPayload(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开存储失败: %v", err)
	}
	defer func() { _ = st.Close() }()

	if err := st.SaveCheckRun(ctx, CheckRun{
		ID:        "run-broken",
		Status:    "running",
		CreatedAt: time.Now(),
		Payload:   []byte("{not json"),
	}); err != nil {
		t.Fatalf("落库失败: %v", err)
	}

	changed, err := st.ReconcileInterruptedRuns(ctx)
	if err != nil {
		t.Fatalf("载荷损坏不应让对账整体失败: %v", err)
	}
	if changed != 1 {
		t.Fatalf("应把损坏载荷的记录也对账 1 条，实际 %d", changed)
	}
	record, err := st.GetCheckRun(ctx, "run-broken")
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if record.Status != "interrupted" {
		t.Fatalf("列状态应改为 interrupted，实际 %s", record.Status)
	}
	if string(record.Payload) != "{not json" {
		t.Fatalf("无法解析的载荷应原样保留，实际 %q", string(record.Payload))
	}
}

// Task 6 rework：中断也要有**有限的**结束时间。
//
// 只写 interruptedAt 不写 finishedAt 时，报告页副标题拿不到终止时间——
// 会退回「完成 进行中」，运行历史里的耗时按当前时间一直走字。对账时
// 两个字段必须写同一个时间：状态、起始、终止三者自洽。
func TestReconcileInterruptedRunsSetsFinishedAt(t *testing.T) {
	ctx := context.Background()
	st, err := Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开存储失败: %v", err)
	}
	defer func() { _ = st.Close() }()

	seedRun(t, st, "run-queued", "queued")
	seedRun(t, st, "run-running", "running")

	changed, err := st.ReconcileInterruptedRuns(ctx)
	if err != nil {
		t.Fatalf("对账失败: %v", err)
	}
	if changed != 2 {
		t.Fatalf("应对账 2 条，实际 %d", changed)
	}

	for _, id := range []string{"run-queued", "run-running"} {
		record, err := st.GetCheckRun(ctx, id)
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", id, err)
		}
		var payload struct {
			Status        string `json:"status"`
			InterruptedAt string `json:"interruptedAt"`
			FinishedAt    string `json:"finishedAt"`
		}
		if err := json.Unmarshal(record.Payload, &payload); err != nil {
			t.Fatalf("%s 载荷解析失败: %v", id, err)
		}
		if payload.FinishedAt == "" {
			t.Fatalf("%s 缺 finishedAt：界面拿不到有限终止时间，耗时将一直增长", id)
		}
		if payload.FinishedAt != payload.InterruptedAt {
			t.Fatalf("%s 的 finishedAt 与 interruptedAt 必须一致：%q vs %q",
				id, payload.FinishedAt, payload.InterruptedAt)
		}
	}

	// 幂等：二次对账无事可做，时间不被改写。
	again, err := st.ReconcileInterruptedRuns(ctx)
	if err != nil {
		t.Fatalf("二次对账失败: %v", err)
	}
	if again != 0 {
		t.Fatalf("二次对账应无事可做，实际改了 %d 条", again)
	}
}
