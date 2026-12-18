package check

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// waitTerminal 等待 SSE channel 收到 finished 事件；用于替换轮询。
func waitTerminal(t *testing.T, ch <-chan Event, timeout time.Duration, label string) Event {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case event, ok := <-ch:
			if !ok {
				t.Fatalf("%s：finished 前事件流已关闭", label)
			}
			if event.Type == "finished" {
				return event
			}
		case <-deadline:
			t.Fatalf("%s：等待finished事件超时", label)
			return Event{}
		}
	}
}

// TestFinishStartsNextQueuedTask 验证任务完成后队列中的下一项会自动启动。
// 用 SSE finished channel 等待，不轮询。
func TestFinishStartsNextQueuedTask(t *testing.T) {
	var executionCount atomic.Int32
	firstStarted := make(chan struct{})
	releaseFirst := make(chan struct{})
	releaseFirstExecution := func() {
		select {
		case <-releaseFirst:
		default:
			close(releaseFirst)
		}
	}
	defer releaseFirstExecution()
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		executionCount.Add(1)
		if node.ID == "node-1" {
			close(firstStarted)
			<-releaseFirst
		}
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	runner := NewRunner(executor)

	job1, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
	if err != nil {
		t.Fatalf("启动任务1失败: %v", err)
	}
	select {
	case <-firstStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("任务1 executor 未在5秒内启动")
	}
	job2, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-2", Name: "节点2"}}})
	if err != nil {
		t.Fatalf("启动任务2失败: %v", err)
	}
	if job2.Status != StatusQueued {
		t.Errorf("任务2应为排队状态，实际: %s", job2.Status)
	}

	ch1, cancel1, err := runner.Subscribe(job1.ID, 0)
	if err != nil {
		t.Fatalf("订阅任务1失败: %v", err)
	}
	defer cancel1()
	ch2, cancel2, err := runner.Subscribe(job2.ID, 0)
	if err != nil {
		t.Fatalf("订阅任务2失败: %v", err)
	}
	defer cancel2()

	releaseFirstExecution()
	e1 := waitTerminal(t, ch1, 5*time.Second, "任务1")
	e2 := waitTerminal(t, ch2, 5*time.Second, "任务2")

	if e1.Job.Status != StatusDone {
		t.Errorf("任务1应为done，实际: %s", e1.Job.Status)
	}
	if e2.Job.Status != StatusDone {
		t.Errorf("任务2应为done，实际: %s", e2.Job.Status)
	}
	t.Logf("任务1状态: %s, 任务2状态: %s", e1.Job.Status, e2.Job.Status)
	if executionCount.Load() != 2 {
		t.Errorf("期望执行2个任务，实际: %d", executionCount.Load())
	}
}

// TestFinishAllowsShutdownToComplete 验证finish完成后Shutdown能正常结束。
// 用 SSE finished channel 等任务完成，不轮询。
func TestFinishAllowsShutdownToComplete(t *testing.T) {
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	runner := NewRunner(executor)

	job, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	ch, cancel, _ := runner.Subscribe(job.ID, 0)
	defer cancel()

	e := waitTerminal(t, ch, 3*time.Second, "任务")
	t.Logf("任务完成: %s", e.Job.Status)

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutdownCancel()

	shutdownDone := make(chan error, 1)
	go func() {
		shutdownDone <- runner.Shutdown(shutdownCtx)
	}()

	select {
	case err := <-shutdownDone:
		if err != nil {
			t.Errorf("Shutdown应返回nil，实际返回：%v", err)
		}
		t.Log("Shutdown成功完成")
	case <-time.After(3 * time.Second):
		t.Fatal("Shutdown超时，可能finish没有正确释放active或存在死锁")
	}
}

// TestFinishWithPersistenceFailureStartsNext 验证持久化失败后仍能启动下一项。
// 用 SSE finished channel，不轮询。
func TestFinishWithPersistenceFailureStartsNext(t *testing.T) {
	var executionCount atomic.Int32
	var persistFailCount atomic.Int32
	persistFailCount.Store(3) // 任务1的3次done重试全部失败，进入failed分支

	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		executionCount.Add(1)
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	runner := NewRunner(executor)

	runner.SetOnFinished(func(job Job) error {
		if job.Status == StatusDone || job.Status == StatusFailed || job.Status == StatusCanceled {
			remaining := persistFailCount.Add(-1)
			if remaining >= 0 {
				return context.DeadlineExceeded
			}
		}
		return nil
	})

	job1, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
	if err != nil {
		t.Fatalf("启动任务1失败: %v", err)
	}
	job2, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-2", Name: "节点2"}}})
	if err != nil {
		t.Fatalf("启动任务2失败: %v", err)
	}

	ch1, cancel1, _ := runner.Subscribe(job1.ID, 0)
	defer cancel1()
	ch2, cancel2, _ := runner.Subscribe(job2.ID, 0)
	defer cancel2()

	e1 := waitTerminal(t, ch1, 5*time.Second, "任务1")
	e2 := waitTerminal(t, ch2, 5*time.Second, "任务2")

	t.Logf("任务1状态: %s, 任务2状态: %s", e1.Job.Status, e2.Job.Status)

	if e1.Job.Status != StatusFailed {
		t.Errorf("任务1应为failed（持久化失败），实际: %s", e1.Job.Status)
	}
	if e2.Job.Status != StatusDone {
		t.Errorf("任务2应为done，实际: %s", e2.Job.Status)
	}
	if executionCount.Load() != 2 {
		t.Errorf("期望执行2个任务，实际: %d", executionCount.Load())
	}
}
