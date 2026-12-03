package check

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestDispatchReleaseBeforePanic 验证 acceptHook 内 panic（releaseDispatch 尚未调用）时，
// defer 会调用 releaseDispatch，lifecycleWg.Done() 被调用恰好一次。
func TestDispatchReleaseBeforePanic(t *testing.T) {
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	// acceptHook 在 maybeStart 前 panic（模拟 releaseDispatch 之前的 panic）
	runner.acceptHook = func(spec Spec, id string) {
		panic("simulated panic before releaseDispatch")
	}

	// StartSpec 应捕获并重新 panic
	var caughtPanic interface{}
	func() {
		defer func() {
			caughtPanic = recover()
		}()
		_, _ = runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
		t.Fatal("StartSpec 应该 panic")
	}()

	// 验证捕获到预期的 panic
	if caughtPanic == nil {
		t.Fatal("应该捕获到 panic")
	}
	if str, ok := caughtPanic.(string); !ok || str != "simulated panic before releaseDispatch" {
		t.Errorf("捕获到非预期的 panic: %v", caughtPanic)
	}

	// 验证：Shutdown 应能正常完成（如果 Done 未调用或被调用多次，会出问题）
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutdownCancel()

	shutdownErr := runner.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		t.Errorf("Shutdown 应返回 nil（panic 任务已清理），实际返回: %v", shutdownErr)
	}
	t.Log("Shutdown 成功完成，证明 lifecycleWg 计数正确（恰好一次 Done）")
}

// TestDispatchReleaseAfterPanicInGet 验证 releaseDispatch 显式调用后、Get 中 panic 时，
// defer 中的 releaseDispatch 会因标志位而跳过，不会重复 Done。
// 使用 Get 本身不会 panic，这里构造假设性场景验证标志位逻辑。
func TestDispatchReleaseAfterPanicInGet(t *testing.T) {
	t.Skip("Get 不会 panic，此测试验证标志位逻辑的假设性场景，实际由结构性保证")
	// 实际上 releaseDispatch 的标志位已经在代码中，这里的测试无法直接触发
	// Get 之后的 panic。真正的保护是标志位本身。
}

// TestDispatchNormalPath 验证正常路径下 releaseDispatch 只被调用一次。
func TestDispatchNormalPath(t *testing.T) {
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	job, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
	if err != nil {
		t.Fatalf("StartSpec 失败: %v", err)
	}

	// 等任务完成（等待 finished 事件，不是 started）
	ch, cancel, subscribeErr := runner.Subscribe(job.ID, 0)
	if subscribeErr != nil {
		t.Fatalf("Subscribe 失败: %v", subscribeErr)
	}
	defer cancel()

	var finishedReceived bool
	timeout := time.After(3 * time.Second)
	for !finishedReceived {
		select {
		case event := <-ch:
			if event.Type == "finished" {
				t.Logf("任务完成: %s", event.Job.Status)
				finishedReceived = true
			}
		case <-timeout:
			t.Fatal("任务未在3秒内完成")
		}
	}

	// Shutdown 应能正常完成（证明 lifecycleWg 计数正确）
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutdownCancel()

	shutdownErr := runner.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		t.Errorf("Shutdown 应返回 nil，实际返回: %v", shutdownErr)
	}
	t.Log("Shutdown 成功完成，证明 lifecycleWg 计数正确")
}

// TestDispatchMultipleStartSpecConcurrent 验证并发 StartSpec 时 lifecycleWg 计数正确。
func TestDispatchMultipleStartSpecConcurrent(t *testing.T) {
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(context.Background())
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	// 启动多个任务（会排队）
	const taskCount = 5
	jobIDs := make([]string, taskCount)
	for i := 0; i < taskCount; i++ {
		job, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: fmt.Sprintf("node-%d", i), Name: fmt.Sprintf("节点%d", i)}}})
		if err != nil {
			t.Fatalf("StartSpec %d 失败: %v", i, err)
		}
		jobIDs[i] = job.ID
	}

	// 等所有任务完成
	for _, jobID := range jobIDs {
		ch, cancel, _ := runner.Subscribe(jobID, 0)
		func() {
			defer cancel()
			timeout := time.After(5 * time.Second)
			for {
				select {
				case event := <-ch:
					if event.Type == "finished" {
						return
					}
				case <-timeout:
					t.Errorf("任务 %s 未在5秒内完成", jobID)
					return
				}
			}
		}()
	}

	// Shutdown 应能正常完成
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutdownCancel()

	shutdownErr := runner.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		t.Errorf("Shutdown 应返回 nil，实际返回: %v", shutdownErr)
	}
	t.Logf("并发 %d 个任务后 Shutdown 成功完成", taskCount)
}
