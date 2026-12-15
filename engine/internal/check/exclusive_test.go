package check

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// gatedExecutor 让节点探测停在 gate 上，并记录是否与独占写操作重叠。
type gatedExecutor struct {
	gate    chan struct{}
	started chan struct{}
	once    sync.Once
	mu      sync.Mutex
	overlap bool
	writing *bool
	seen    []string
}

func (e *gatedExecutor) Run(ctx context.Context, node NodeRef, _ Options) NodeResult {
	e.once.Do(func() { close(e.started) })
	e.mu.Lock()
	e.seen = append(e.seen, node.ID)
	if e.writing != nil && *e.writing {
		e.overlap = true
	}
	e.mu.Unlock()
	select {
	case <-e.gate:
	case <-ctx.Done():
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "failed"}
	}
	return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
}

func exclusiveSpec(id string) Spec {
	return Spec{Nodes: []NodeRef{{ID: id, Name: id, Protocol: "ss", Host: "127.0.0.1", Port: 1}}}
}

// TestExclusiveFirstQueuesChecks：刷新先占通道，期间发起的检查只排队不开跑，
// 释放后按 FIFO 开跑——刷新先发生、检查后发生，两者不重叠。
func TestExclusiveFirstQueuesChecks(t *testing.T) {
	writing := false
	executor := &gatedExecutor{gate: make(chan struct{}), started: make(chan struct{}), writing: &writing}
	close(executor.gate)
	runner := NewRunner(executor)

	_, release, err := runner.AcquireExclusive(context.Background(), "subscription-refresh")
	if err != nil {
		t.Fatalf("空闲时占用应成功: %v", err)
	}
	executor.mu.Lock()
	writing = true
	executor.mu.Unlock()
	if got := runner.Exclusive().Label; got != "subscription-refresh" {
		t.Fatalf("独占状态应可观测，实际 %q", got)
	}

	first, err := runner.StartSpec(exclusiveSpec("a"))
	if err != nil {
		t.Fatalf("占用期间检查应被受理排队: %v", err)
	}
	second, err := runner.StartSpec(exclusiveSpec("b"))
	if err != nil {
		t.Fatalf("第二个检查应被受理排队: %v", err)
	}
	if first.Status != StatusQueued || first.QueuePosition != 1 || second.QueuePosition != 2 {
		t.Fatalf("占用期间检查应按序排队，实际 %+v / %+v", first, second)
	}
	select {
	case <-executor.started:
		t.Fatal("独占写操作期间检查不得开跑")
	case <-time.After(50 * time.Millisecond):
	}

	executor.mu.Lock()
	writing = false
	executor.mu.Unlock()
	release()
	release() // 幂等

	waitStatus(t, runner, first.ID, StatusDone)
	waitStatus(t, runner, second.ID, StatusDone)
	executor.mu.Lock()
	defer executor.mu.Unlock()
	if executor.overlap {
		t.Fatal("检查与独占写操作发生了重叠")
	}
	if got := runner.Exclusive().Label; got != "" {
		t.Fatalf("释放后不应再显示独占，实际 %q", got)
	}
}

func TestExclusivePriorityPromotesAssociatedCheck(t *testing.T) {
	executor := &gatedExecutor{gate: make(chan struct{}), started: make(chan struct{})}
	close(executor.gate)
	runner := NewRunner(executor)
	_, release, err := runner.AcquireExclusive(context.Background(), "subscription-refresh")
	if err != nil {
		t.Fatalf("占用失败: %v", err)
	}
	manual, err := runner.StartSpec(exclusiveSpec("manual"))
	if err != nil {
		t.Fatalf("手动检查排队失败: %v", err)
	}
	auto, err := runner.StartSpecPriority(exclusiveSpec("auto"))
	if err != nil {
		t.Fatalf("关联检查优先入队失败: %v", err)
	}
	if manual.QueuePosition != 1 || auto.QueuePosition != 1 {
		t.Fatalf("优先入队后位置应为 auto=1/manual=2，实际 auto=%d manual=%d", auto.QueuePosition, manual.QueuePosition)
	}
	release()
	waitStatus(t, runner, auto.ID, StatusDone)
	waitStatus(t, runner, manual.ID, StatusDone)
	executor.mu.Lock()
	seen := append([]string(nil), executor.seen...)
	executor.mu.Unlock()
	if len(seen) != 2 || seen[0] != "auto" || seen[1] != "manual" {
		t.Fatalf("关联检查应先于手动检查执行，实际 %v", seen)
	}
}

// TestExclusiveBusyWhileCheckRunningOrQueued：检查在跑或在排队时占用返回
// ErrExclusiveBusy（errors.Is 同时认 ErrBusy），不插队；检查结束后可再占用。
func TestExclusiveBusyWhileCheckRunningOrQueued(t *testing.T) {
	executor := &gatedExecutor{gate: make(chan struct{}), started: make(chan struct{})}
	runner := NewRunner(executor)

	running, err := runner.StartSpec(exclusiveSpec("a"))
	if err != nil {
		t.Fatalf("启动检查失败: %v", err)
	}
	<-executor.started
	_, _, err = runner.AcquireExclusive(context.Background(), "subscription-refresh")
	if !errors.Is(err, ErrExclusiveBusy) || !errors.Is(err, ErrBusy) {
		t.Fatalf("检查在跑时占用应返回 ErrExclusiveBusy/ErrBusy，实际 %v", err)
	}

	queued, err := runner.StartSpec(exclusiveSpec("b"))
	if err != nil {
		t.Fatalf("排队检查失败: %v", err)
	}
	close(executor.gate)
	waitStatus(t, runner, running.ID, StatusDone)
	waitStatus(t, runner, queued.ID, StatusDone)

	ran := false
	if err := runner.RunExclusive(context.Background(), "subscription-refresh", func(context.Context) error {
		ran = true
		return nil
	}); err != nil || !ran {
		t.Fatalf("检查结束后应能占用通道: ran=%v err=%v", ran, err)
	}
}

// TestExclusiveFailureDoesNotDropQueuedCheck：独占写操作失败也必须释放通道，
// 排在它后面的检查照常开跑，不被丢弃。
func TestExclusiveFailureDoesNotDropQueuedCheck(t *testing.T) {
	executor := &gatedExecutor{gate: make(chan struct{}), started: make(chan struct{})}
	close(executor.gate)
	runner := NewRunner(executor)

	var queued Job
	refreshErr := errors.New("订阅服务器返回 502")
	err := runner.RunExclusive(context.Background(), "subscription-refresh", func(context.Context) error {
		job, startErr := runner.StartSpec(exclusiveSpec("a"))
		if startErr != nil {
			t.Errorf("占用期间检查应被受理: %v", startErr)
		}
		queued = job
		return refreshErr
	})
	if !errors.Is(err, refreshErr) {
		t.Fatalf("应透传写操作的失败，实际 %v", err)
	}
	waitStatus(t, runner, queued.ID, StatusDone)
}

// TestExclusiveCanceledQueuedCheckDoesNotBlockNext：占用期间排队的检查被取消，
// 释放后下一项照常开跑。
func TestExclusiveCanceledQueuedCheckDoesNotBlockNext(t *testing.T) {
	executor := &gatedExecutor{gate: make(chan struct{}), started: make(chan struct{})}
	close(executor.gate)
	runner := NewRunner(executor)

	_, release, err := runner.AcquireExclusive(context.Background(), "subscription-refresh")
	if err != nil {
		t.Fatalf("占用失败: %v", err)
	}
	canceled, _ := runner.StartSpec(exclusiveSpec("a"))
	next, _ := runner.StartSpec(exclusiveSpec("b"))
	if err := runner.Cancel(canceled.ID); err != nil {
		t.Fatalf("取消排队检查失败: %v", err)
	}
	release()
	waitStatus(t, runner, canceled.ID, StatusCanceled)
	waitStatus(t, runner, next.ID, StatusDone)
}

// TestShutdownCancelsExclusiveAndWaits：关停会取消独占写操作的 ctx 并等它释放；
// 关停后不能再占用。
func TestShutdownCancelsExclusiveAndWaits(t *testing.T) {
	runner := NewRunner(&gatedExecutor{gate: make(chan struct{}), started: make(chan struct{})})
	opCtx, release, err := runner.AcquireExclusive(context.Background(), "subscription-refresh")
	if err != nil {
		t.Fatalf("占用失败: %v", err)
	}
	// 写操作收到取消后先做完收尾（这里用 sleep 模拟一段写库），再 release。
	// Shutdown 必须等到 release 才返回，因此返回时收尾标记一定已置位。
	var mu sync.Mutex
	cleanedUp := false
	go func() {
		<-opCtx.Done()
		time.Sleep(30 * time.Millisecond)
		mu.Lock()
		cleanedUp = true
		mu.Unlock()
		release()
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := runner.Shutdown(ctx); err != nil {
		t.Fatalf("关停应等到独占写操作释放: %v", err)
	}
	mu.Lock()
	done := cleanedUp
	mu.Unlock()
	if !done {
		t.Fatal("Shutdown 返回前独占写操作应已收尾并释放")
	}
	if _, _, err := runner.AcquireExclusive(context.Background(), "x"); !errors.Is(err, ErrRunnerClosed) {
		t.Fatalf("关停后占用应返回 ErrRunnerClosed，实际 %v", err)
	}
}
