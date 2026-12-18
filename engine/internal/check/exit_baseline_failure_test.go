package check

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"ipcheck/engine/internal/store"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// exitHistoryAdapter 将 store.Store 适配到 check.ExitHistory 接口。
// 仅用于测试，避免 store 包反向依赖 check。
type exitHistoryAdapter struct {
	st       *store.Store
	onRecord func(ExitRecord)
}

func (a *exitHistoryAdapter) LastExit(ctx context.Context, nodeID string) (ExitRecord, bool) {
	if a.st == nil {
		return ExitRecord{}, false
	}
	last, err := a.st.LastNodeExit(ctx, nodeID)
	if err != nil {
		return ExitRecord{}, false
	}
	return ExitRecord{
		NodeID:    last.NodeID,
		RunID:     last.RunID,
		ExitIP:    last.ExitIP,
		CheckedAt: last.CheckedAt,
	}, true
}

func (a *exitHistoryAdapter) RecordExit(ctx context.Context, record ExitRecord) error {
	if a.st == nil {
		return nil
	}
	err := a.st.RecordNodeExit(ctx, store.NodeExit{
		NodeID:    record.NodeID,
		RunID:     record.RunID,
		ExitIP:    record.ExitIP,
		CheckedAt: record.CheckedAt,
	})
	if err == nil && a.onRecord != nil {
		a.onRecord(record)
	}
	return err
}

// TestExitBaselineNotAdvancedByFailedTerminal 验证 done 持久化失败回退为 failed 时，
// 不会推进出口历史基线。使用真实 SQLite Store。
//
// 场景：
// 1. 成功运行 A，出口 IP=203.0.113.10，作为基线
// 2. 运行 B，测得出口 IP=198.51.100.20，done 持久化失败3次，回退为 failed
// 3. 验证基线仍为 A（203.0.113.10），B 未写入历史
// 4. 再次成功运行 C（同样测得 198.51.100.20），应相对 A 报告 changed=true
// 5. C 成功后，基线应更新为 C
// 6. 重开 Store，验证基线持久化一致性
func TestExitBaselineNotAdvancedByFailedTerminal(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	// Wait for RecordNodeExit to return successfully before asserting the baseline.
	exitHistoryWritten := make(chan string, 8)
	history := &exitHistoryAdapter{
		st: st,
		onRecord: func(record ExitRecord) {
			exitHistoryWritten <- record.RunID
		},
	}

	// 使用合成 executor 返回固定 IP
	var currentIP atomic.Value
	currentIP.Store("203.0.113.10") // 初始 A

	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		ip := currentIP.Load().(string)
		return NodeResult{
			NodeID:   node.ID,
			NodeName: node.Name,
			Status:   "ok",
			ExitIP:   &Evidence{Status: "ok", IP: ip},
		}
	})

	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)
	runner.SetExitHistory(history)

	var failDoneCount atomic.Int32
	save := func(job Job) error {
		// 注入：done 持久化失败3次
		if job.Status == StatusDone {
			remaining := failDoneCount.Add(-1)
			if remaining >= 0 {
				return errors.New("注入 done 持久化失败")
			}
		}
		payload, err := json.Marshal(job)
		if err != nil {
			return fmt.Errorf("marshal job 失败: %w", err)
		}
		return st.SaveCheckRun(ctx, store.CheckRun{
			ID:        job.ID,
			Status:    string(job.Status),
			CreatedAt: job.CreatedAt,
			Payload:   payload,
		})
	}
	runner.SetOnStateChange(save)
	runner.SetOnFinished(save)

	waitForExitHistory := func(runID string) {
		t.Helper()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		for {
			select {
			case persistedRunID := <-exitHistoryWritten:
				if persistedRunID == runID {
					return
				}
			case <-timer.C:
				t.Fatalf("运行 %s 的出口历史未在5秒内成功落库", runID)
			}
		}
	}

	startAndWait := func() Job {
		t.Helper()
		job, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "n1", Name: "节点1"}}})
		if err != nil {
			t.Fatal(err)
		}
		events, unsubscribe, err := runner.Subscribe(job.ID, 0)
		if err != nil {
			t.Fatalf("Subscribe 失败: %v", err)
		}
		defer unsubscribe()
		timer := time.NewTimer(10 * time.Second)
		defer timer.Stop()
		for {
			select {
			case event, ok := <-events:
				if !ok {
					t.Fatal("事件流在 finished 前关闭")
				}
				if event.Type == "finished" {
					return event.Job
				}
			case <-timer.C:
				t.Fatal("等待 finished 事件超时")
			}
		}
	}

	// Step 1: 成功运行 A，出口 203.0.113.10
	runA := startAndWait()
	if runA.Status != StatusDone {
		t.Fatalf("运行 A 应为 done，实际: %s", runA.Status)
	}
	if len(runA.Results) != 1 || runA.Results[0].ExitIP == nil || runA.Results[0].ExitIP.IP != "203.0.113.10" {
		t.Fatalf("运行 A 出口 IP 应为 203.0.113.10，实际: %+v", runA.Results)
	}
	waitForExitHistory(runA.ID)
	t.Logf("运行 A (%s) 成功: 出口 %s", runA.ID, runA.Results[0].ExitIP.IP)

	// Step 2: 运行 B，测得 198.51.100.20，done 持久化失败，回退 failed
	currentIP.Store("198.51.100.20")
	failDoneCount.Store(3) // 3次失败

	runB := startAndWait()
	if runB.Status != StatusFailed {
		t.Fatalf("运行 B 应为 failed，实际: %s", runB.Status)
	}
	t.Logf("运行 B (%s) failed: %s", runB.ID, runB.Error)

	// Step 3: 验证基线仍为 A
	baseline, ok := history.LastExit(ctx, "n1")
	if !ok {
		t.Fatal("基线应存在（来自运行 A）")
	}
	if baseline.RunID != runA.ID || baseline.ExitIP != "203.0.113.10" {
		t.Errorf("基线应为运行 A (203.0.113.10)，实际: RunID=%s IP=%s", baseline.RunID, baseline.ExitIP)
	}
	t.Logf("基线未被 failed 任务污染: RunID=%s IP=%s", baseline.RunID, baseline.ExitIP)

	// Step 4: 成功运行 C（同样测得 198.51.100.20），应相对 A 报告 changed=true
	failDoneCount.Store(-10) // 不再失败
	runC := startAndWait()
	if runC.Status != StatusDone {
		t.Fatalf("运行 C 应为 done，实际: %s", runC.Status)
	}
	if len(runC.Results) != 1 || runC.Results[0].Drift == nil {
		t.Fatalf("运行 C 应有 Drift 信息: %+v", runC.Results)
	}

	drift := runC.Results[0].Drift
	if !drift.Changed || drift.PreviousExitIP != "203.0.113.10" {
		t.Errorf("运行 C 应相对 A (203.0.113.10) 报告 changed=true，实际: changed=%v previous=%s",
			drift.Changed, drift.PreviousExitIP)
	}
	waitForExitHistory(runC.ID)
	t.Logf("运行 C (%s) drift: changed=%v previous=%s", runC.ID, drift.Changed, drift.PreviousExitIP)

	// Step 5: 验证 C 成功后基线更新为 C
	newBaseline, ok := history.LastExit(ctx, "n1")
	if !ok {
		t.Fatal("C 成功后基线应存在")
	}
	if newBaseline.RunID != runC.ID || newBaseline.ExitIP != "198.51.100.20" {
		t.Errorf("基线应更新为运行 C (198.51.100.20)，实际: RunID=%s IP=%s", newBaseline.RunID, newBaseline.ExitIP)
	}
	t.Logf("基线已更新为运行 C: RunID=%s IP=%s", newBaseline.RunID, newBaseline.ExitIP)

	// Wait for the active lifecycle to finish before closing SQLite.
	shutdownCtx, shutdownCancel := context.WithTimeout(ctx, 3*time.Second)
	defer shutdownCancel()
	if err := runner.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown 应返回 nil，实际: %v", err)
	}

	// Step 6: 重开 Store，验证持久化一致性
	if err := st.Close(); err != nil {
		t.Fatalf("关闭 Store 失败: %v", err)
	}
	st, err = store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开数据库失败: %v", err)
	}
	defer st.Close()

	// 重新创建适配器
	history = &exitHistoryAdapter{st: st}

	reopenedBaseline, ok := history.LastExit(ctx, "n1")
	if !ok {
		t.Fatal("重开后基线应存在")
	}
	if reopenedBaseline.RunID != runC.ID || reopenedBaseline.ExitIP != "198.51.100.20" {
		t.Errorf("重开后基线应为运行 C，实际: RunID=%s IP=%s", reopenedBaseline.RunID, reopenedBaseline.ExitIP)
	}

	// 验证 B 确实是 failed
	runBFromDB, err := st.GetCheckRun(ctx, runB.ID)
	if err != nil {
		t.Fatalf("查询运行 B 失败: %v", err)
	}
	if runBFromDB.Status != string(StatusFailed) {
		t.Errorf("DB 中运行 B 应为 failed，实际: %s", runBFromDB.Status)
	}

	t.Log("所有基线一致性检查通过")
}
