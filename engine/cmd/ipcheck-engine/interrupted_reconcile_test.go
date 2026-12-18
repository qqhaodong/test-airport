package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"ipcheck/engine/internal/store"
)

/* ------------------------------------------------------------------ *
 * Task 6（M4）：启动对账必须真的被调用
 *
 * store 层的对账逻辑有自己的用例；这里钉的是「引擎启动时确实调了它」，
 * 并且重开数据库再启动一次是幂等的（不重复改、不清历史、不动计数）。
 * ------------------------------------------------------------------ */

func saveGhostRun(t *testing.T, st *store.Store, id, status string) {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"id":        id,
		"status":    status,
		"total":     3,
		"completed": 2,
		"results": []map[string]any{
			{"nodeId": "node-a", "nodeName": "节点 A", "status": "ok"},
			{"nodeId": "node-b", "nodeName": "节点 B", "status": "ok"},
		},
	})
	if err != nil {
		t.Fatalf("构造载荷失败: %v", err)
	}
	if err := st.SaveCheckRun(context.Background(), store.CheckRun{
		ID: id, Status: status, CreatedAt: time.Now().Add(-time.Minute), Payload: payload,
	}); err != nil {
		t.Fatalf("落库失败: %v", err)
	}
}

func TestStartupReconcileMarksGhostRuns(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开存储失败: %v", err)
	}

	// 模拟「上次被强杀」：一条 running + 一条 queued + 一条真终态。
	saveGhostRun(t, st, "run-ghost-running", "running")
	saveGhostRun(t, st, "run-ghost-queued", "queued")
	saveGhostRun(t, st, "run-finished", "done")

	beforeCount, err := st.CountCheckRuns(ctx)
	if err != nil {
		t.Fatalf("统计失败: %v", err)
	}

	reconcileInterruptedRuns(ctx, st, logger)

	for _, id := range []string{"run-ghost-running", "run-ghost-queued"} {
		record, err := st.GetCheckRun(ctx, id)
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", id, err)
		}
		if record.Status != store.RunStatusInterrupted {
			t.Fatalf("%s 应被对账为 interrupted，实际 %s", id, record.Status)
		}
		var payload struct {
			Status    string `json:"status"`
			Completed int    `json:"completed"`
			Results   []struct {
				NodeID string `json:"nodeId"`
			} `json:"results"`
		}
		if err := json.Unmarshal(record.Payload, &payload); err != nil {
			t.Fatalf("%s 载荷非法: %v", id, err)
		}
		if payload.Status != store.RunStatusInterrupted {
			t.Fatalf("%s 载荷状态应同步为 interrupted，实际 %s", id, payload.Status)
		}
		// 中断不是清零：已经跑完的节点结果必须还在。
		if payload.Completed != 2 || len(payload.Results) != 2 {
			t.Fatalf("%s 的已完成进度被抹掉了：%+v", id, payload)
		}
	}

	finished, err := st.GetCheckRun(ctx, "run-finished")
	if err != nil {
		t.Fatalf("读取 run-finished 失败: %v", err)
	}
	if finished.Status != "done" {
		t.Fatalf("终态记录不应被对账修改，实际 %s", finished.Status)
	}

	afterCount, err := st.CountCheckRuns(ctx)
	if err != nil {
		t.Fatalf("统计失败: %v", err)
	}
	if afterCount != beforeCount {
		t.Fatalf("对账不能删记录：before=%d after=%d", beforeCount, afterCount)
	}
	_ = st.Close()

	// 重启后再次对账必须幂等：模拟第二次启动。
	reopened, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开存储失败: %v", err)
	}
	defer func() { _ = reopened.Close() }()
	reconcileInterruptedRuns(ctx, reopened, logger)
	record, err := reopened.GetCheckRun(ctx, "run-ghost-running")
	if err != nil {
		t.Fatalf("重启后读取失败: %v", err)
	}
	if record.Status != store.RunStatusInterrupted {
		t.Fatalf("重启后状态应稳定为 interrupted，实际 %s", record.Status)
	}
}
