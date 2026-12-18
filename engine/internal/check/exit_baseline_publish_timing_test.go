package check

import (
	"context"
	"encoding/json"
	"ipcheck/engine/internal/store"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// exitHistoryInterceptor 拦截 RecordExit 调用用于测试。
type exitHistoryInterceptor struct {
	st                *store.Store
	onRecordEntered   func(nodeID string)
	onRecordCompleted func(nodeID string)
}

func (i *exitHistoryInterceptor) LastExit(ctx context.Context, nodeID string) (ExitRecord, bool) {
	last, err := i.st.LastNodeExit(ctx, nodeID)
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

func (i *exitHistoryInterceptor) RecordExit(ctx context.Context, record ExitRecord) error {
	if i.onRecordEntered != nil {
		i.onRecordEntered(record.NodeID)
	}
	err := i.st.RecordNodeExit(ctx, store.NodeExit{
		NodeID:    record.NodeID,
		RunID:     record.RunID,
		ExitIP:    record.ExitIP,
		CheckedAt: record.CheckedAt,
	})
	if i.onRecordCompleted != nil {
		i.onRecordCompleted(record.NodeID)
	}
	return err
}

// TestExitBaselinePublishTiming 验证 finished 发布后、recordExits 写入期间的时序窗口。
//
// 场景：
// 1. 任务执行完成，done 持久化成功
// 2. finished 事件已发布，Get/SSE 返回 done
// 3. recordExits 开始写入但阻塞（模拟慢写入）
// 4. 验证此时基线仍是旧值（未提前更新）
// 5. 释放写入，验证基线更新完成
func TestExitBaselinePublishTiming(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	// 拦截器：recordExits 第一次调用时阻塞在写入前，写入后通知完成
	writeStarted := make(chan struct{})
	writeRelease := make(chan struct{})
	writeCompleted := make(chan struct{})
	releaseWrite := func() {
		select {
		case <-writeRelease:
		default:
			close(writeRelease)
		}
	}
	var callCount atomic.Int32
	defer releaseWrite()
	interceptor := &exitHistoryInterceptor{
		st: st,
		onRecordEntered: func(nodeID string) {
			count := callCount.Add(1)
			if count == 1 {
				close(writeStarted)
				<-writeRelease
			}
		},
		onRecordCompleted: func(nodeID string) {
			if callCount.Load() == 1 {
				close(writeCompleted)
			}
		},
	}

	// 先建立旧基线
	if err := st.RecordNodeExit(ctx, store.NodeExit{
		NodeID:    "n1",
		RunID:     "old-run",
		ExitIP:    "203.0.113.10",
		CheckedAt: time.Now().Add(-1 * time.Hour),
	}); err != nil {
		t.Fatalf("建立旧基线失败: %v", err)
	}

	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{
			NodeID:   node.ID,
			NodeName: node.Name,
			Status:   "ok",
			ExitIP:   &Evidence{Status: "ok", IP: "198.51.100.20"}, // 新 IP
		}
	})

	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)
	runner.SetExitHistory(interceptor)
	runnerStopped := false
	stopRunner := func() {
		if runnerStopped {
			return
		}
		shutdownCtx, shutdownCancel := context.WithTimeout(ctx, 2*time.Second)
		defer shutdownCancel()
		if shutdownErr := runner.Shutdown(shutdownCtx); shutdownErr != nil {
			t.Errorf("Shutdown 应返回 nil，实际: %v", shutdownErr)
		}
		runnerStopped = true
	}
	defer func() {
		releaseWrite()
		stopRunner()
	}()

	save := func(job Job) error {
		payload, marshalErr := json.Marshal(job)
		if marshalErr != nil {
			return marshalErr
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

	// 启动任务
	job, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "n1", Name: "节点1"}}})
	if err != nil {
		t.Fatalf("StartSpec 失败: %v", err)
	}

	// 订阅 SSE
	ch, cancelSub, subscribeErr := runner.Subscribe(job.ID, 0)
	if subscribeErr != nil {
		t.Fatalf("Subscribe 失败: %v", subscribeErr)
	}
	defer cancelSub()

	// 等待 finished 事件
	var finishedReceived bool
	timeout := time.After(5 * time.Second)
	for !finishedReceived {
		select {
		case event, ok := <-ch:
			if !ok {
				t.Fatal("SSE 在 finished 前关闭")
			}
			if event.Type == "finished" {
				finishedReceived = true
				if event.Job.Status != StatusDone {
					t.Errorf("SSE finished status 应为 done，实际: %s", event.Job.Status)
				}
				t.Logf("SSE finished 已发布: status=%s", event.Job.Status)
			}
		case <-timeout:
			t.Fatal("未在5秒内收到 finished 事件")
		}
	}

	// 等待 recordExits 进入阻塞
	select {
	case <-writeStarted:
		t.Log("recordExits 已进入（阻塞中）")
	case <-time.After(2 * time.Second):
		t.Fatal("recordExits 未在2秒内进入")
	}

	// === 关键验证：finished 已发布，但 recordExits 阻塞中 ===

	// 1. Get 应返回 done
	memJob, getErr := runner.Get(job.ID)
	if getErr != nil {
		t.Fatalf("Get 失败: %v", getErr)
	}
	if memJob.Status != StatusDone {
		t.Errorf("Get status 应为 done，实际: %s", memJob.Status)
	}
	t.Logf("Get 返回: status=%s", memJob.Status)

	// 2. 基线应仍是旧值（recordExits 阻塞中，未写入新基线）
	baseline, ok := interceptor.LastExit(ctx, "n1")
	if !ok {
		t.Fatal("旧基线应存在")
	}
	if baseline.RunID != "old-run" || baseline.ExitIP != "203.0.113.10" {
		t.Errorf("基线应仍为旧值 (old-run, 203.0.113.10)，实际: RunID=%s IP=%s", baseline.RunID, baseline.ExitIP)
	}
	t.Logf("基线仍为旧值（预期）: RunID=%s IP=%s", baseline.RunID, baseline.ExitIP)

	// 3. DB 应有 done 记录
	dbRun, err := st.GetCheckRun(ctx, job.ID)
	if err != nil {
		t.Fatalf("查询 DB 失败: %v", err)
	}
	if dbRun.Status != string(StatusDone) {
		t.Errorf("DB status 应为 done，实际: %s", dbRun.Status)
	}

	// === 释放 recordExits，验证基线更新 ===
	releaseWrite()

	// 等待 recordExits 完成（确定性等待，不用 time.Sleep）
	select {
	case <-writeCompleted:
		t.Log("recordExits 已完成")
	case <-time.After(2 * time.Second):
		t.Fatal("recordExits 未在2秒内完成")
	}

	newBaseline, ok := interceptor.LastExit(ctx, "n1")
	if !ok {
		t.Fatal("新基线应存在")
	}
	if newBaseline.RunID != job.ID || newBaseline.ExitIP != "198.51.100.20" {
		t.Errorf("基线应更新为新值 (%s, 198.51.100.20)，实际: RunID=%s IP=%s", job.ID, newBaseline.RunID, newBaseline.ExitIP)
	}
	t.Logf("基线已更新为新值: RunID=%s IP=%s", newBaseline.RunID, newBaseline.ExitIP)

	stopRunner()

	t.Log("finished 发布与 recordExits 时序验证通过")
}
