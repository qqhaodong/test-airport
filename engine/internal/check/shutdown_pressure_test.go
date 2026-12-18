package check

import (
	"context"
	"testing"
	"time"
)

// TestShutdownCancelsExclusiveRefresh 验证 ENG-04：Runner.Shutdown 取消正在进行的独占刷新操作。
func TestShutdownCancelsExclusiveRefresh(t *testing.T) {
	executor := &gatedExecutor{gate: make(chan struct{}), started: make(chan struct{})}
	close(executor.gate)
	runner := NewRunner(executor)

	entered := make(chan struct{})
	block := make(chan struct{})

	opCtx, release, err := runner.AcquireExclusive(context.Background(), "test-refresh")
	if err != nil {
		t.Fatalf("获取独占通道失败: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer release()
		close(entered)
		select {
		case <-opCtx.Done():
			// 预期：Shutdown 取消了 opCtx
		case <-block:
			t.Error("操作不应在 Shutdown 前完成")
		}
		close(done)
	}()

	<-entered

	// 验证独占操作正在运行
	if label := runner.Exclusive().Label; label != "test-refresh" {
		t.Fatalf("独占标签应为 test-refresh，实际 %q", label)
	}

	// Shutdown 应取消独占操作的 context
	shutdownDone := make(chan struct{})
	go func() {
		runner.Shutdown(context.Background())
		close(shutdownDone)
	}()

	select {
	case <-done:
		// 预期：独占操作因 context 取消而退出
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown 应在 5 秒内取消独占操作")
	}

	select {
	case <-shutdownDone:
		// 预期：Shutdown 在独占操作释放后完成
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown 应在独占操作释放后完成")
	}

	// 验证 Shutdown 后不能再获取独占通道
	_, _, err = runner.AcquireExclusive(context.Background(), "after-shutdown")
	if err != ErrRunnerClosed {
		t.Fatalf("Shutdown 后应返回 ErrRunnerClosed，实际 %v", err)
	}
}

// TestShutdownWaitsForExclusiveRelease 验证 Shutdown 等待独占操作主动释放。
func TestShutdownWaitsForExclusiveRelease(t *testing.T) {
	executor := &gatedExecutor{gate: make(chan struct{}), started: make(chan struct{})}
	close(executor.gate)
	runner := NewRunner(executor)

	opCtx, release, err := runner.AcquireExclusive(context.Background(), "blocking-refresh")
	if err != nil {
		t.Fatalf("获取独占通道失败: %v", err)
	}

	released := make(chan struct{})
	go func() {
		// 模拟长时间操作，忽略 context 取消
		time.Sleep(500 * time.Millisecond)
		release()
		close(released)
	}()

	// context 应被取消，但 Shutdown 应等待 release()
	start := time.Now()
	runner.Shutdown(context.Background())
	elapsed := time.Since(start)

	if elapsed < 400*time.Millisecond {
		t.Fatalf("Shutdown 应等待独占操作释放，实际只等待了 %v", elapsed)
	}

	select {
	case <-released:
		// 预期：release() 已被调用
	case <-time.After(1 * time.Second):
		t.Fatal("独占操作应在 1 秒内释放")
	}

	// 验证 opCtx 已被取消
	if opCtx.Err() == nil {
		t.Fatal("Shutdown 应取消独占操作的 context")
	}
}

// TestShutdownBlocksNewExclusiveRequests 验证 Shutdown 后拒绝新的独占请求。
func TestShutdownBlocksNewExclusiveRequests(t *testing.T) {
	executor := &gatedExecutor{gate: make(chan struct{}), started: make(chan struct{})}
	close(executor.gate)
	runner := NewRunner(executor)

	runner.Shutdown(context.Background())

	_, _, err := runner.AcquireExclusive(context.Background(), "after-shutdown")
	if err != ErrRunnerClosed {
		t.Fatalf("Shutdown 后应返回 ErrRunnerClosed，实际 %v", err)
	}

	// 验证 RunExclusive 也返回 ErrRunnerClosed
	err = runner.RunExclusive(context.Background(), "run-after-shutdown", func(ctx context.Context) error {
		t.Error("不应执行已关闭 runner 的独占操作")
		return nil
	})
	if err != ErrRunnerClosed {
		t.Fatalf("Shutdown 后 RunExclusive 应返回 ErrRunnerClosed，实际 %v", err)
	}
}

// TestShutdownIdempotent 验证多次调用 Shutdown 是安全的。
func TestShutdownIdempotent(t *testing.T) {
	executor := &gatedExecutor{gate: make(chan struct{}), started: make(chan struct{})}
	close(executor.gate)
	runner := NewRunner(executor)

	runner.Shutdown(context.Background())
	runner.Shutdown(context.Background())
	runner.Shutdown(context.Background())

	// 验证状态正确
	_, _, err := runner.AcquireExclusive(context.Background(), "test")
	if err != ErrRunnerClosed {
		t.Fatalf("多次 Shutdown 后应返回 ErrRunnerClosed，实际 %v", err)
	}
}
