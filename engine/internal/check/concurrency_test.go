package check

import (
	"context"
	"sync"
	"testing"
	"time"
)

/* ------------------------------------------------------------------ *
 * M1：节点级有界并发
 *
 * 口径（PRD 5.1.7（2）/设置页「节点并发」，1–32，默认 12）：
 *   - 同时进行的节点检查数不得超过配置值；
 *   - 未装配并发上限时保持串行（旧行为），不因为改了这一块就悄悄变并发；
 *   - 结果按输入顺序归位（完成顺序不确定，界面与报告必须有稳定顺序）；
 *   - 单节点失败只落在该节点，不拖垮整任务；
 *   - 取消后不再派发新节点，且 finish 之前所有在跑的检查都已退出
 *     （否则 listener/内核进程会成为孤儿）。
 * ------------------------------------------------------------------ */

// poolExecutor 记录真正同时在跑的节点检查数峰值，并把调用方堵在 gate 上。
// 只统计「正在 Run 里」的调用数，不靠计时器猜并发。
type poolExecutor struct {
	mu      sync.Mutex
	running int
	peak    int
	calls   int
	gate    chan struct{}
	entered chan struct{}
	want    int
	once    sync.Once
}

func newPoolExecutor(want int) *poolExecutor {
	return &poolExecutor{gate: make(chan struct{}), entered: make(chan struct{}), want: want}
}

func (e *poolExecutor) Run(ctx context.Context, node NodeRef, _ Options) NodeResult {
	e.mu.Lock()
	e.running++
	e.calls++
	current := e.running
	if current > e.peak {
		e.peak = current
	}
	e.mu.Unlock()

	if current >= e.want {
		e.once.Do(func() { close(e.entered) })
	}

	select {
	case <-e.gate:
	case <-ctx.Done():
		e.leave()
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "unknown", Error: "已取消"}
	}
	e.leave()
	return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
}

func (e *poolExecutor) leave() {
	e.mu.Lock()
	e.running--
	e.mu.Unlock()
}

func (e *poolExecutor) peakRun() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.peak
}

func (e *poolExecutor) active() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.running
}

func (e *poolExecutor) totalCalls() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.calls
}

// waitEntered 等到执行器真的达到目标并发；超时直接失败，避免测试挂死。
func waitEntered(t *testing.T, executor *poolExecutor) {
	t.Helper()
	select {
	case <-executor.entered:
	case <-time.After(3 * time.Second):
		t.Fatalf("等待并发进入超时：峰值只有 %d", executor.peakRun())
	}
}

// TestNodeConcurrencyHonoursConfiguredLimit：设置 3 就最多 3 个同时跑，
// 9 个节点全部完成，且峰值不会因为后续节点超过上限。
func TestNodeConcurrencyHonoursConfiguredLimit(t *testing.T) {
	executor := newPoolExecutor(3)
	runner := NewRunner(executor)
	runner.SetMaxNodeConcurrency(3)

	job, err := runner.Start(nodes(9), Options{})
	if err != nil {
		t.Fatalf("任务应受理: %v", err)
	}
	waitEntered(t, executor)
	if peak := executor.peakRun(); peak != 3 {
		close(executor.gate)
		t.Fatalf("并发上限未生效：峰值 %d，设置值 3", peak)
	}
	// 再等一会儿：若上限没生效，其余 6 个会一起挤进来。
	time.Sleep(80 * time.Millisecond)
	if peak := executor.peakRun(); peak > 3 {
		close(executor.gate)
		t.Fatalf("并发数超过设置值：峰值 %d > 3", peak)
	}
	close(executor.gate)

	done := waitStatus(t, runner, job.ID, StatusDone)
	if done.Completed != 9 || len(done.Results) != 9 {
		t.Fatalf("9 个节点都应完成，实际 completed=%d results=%d", done.Completed, len(done.Results))
	}
}

// TestNodeConcurrencyDefaultsToSerial：没装配并发上限时仍是旧行为（串行）。
// 这条守住「改并发不能顺带把默认语义改掉」。
func TestNodeConcurrencyDefaultsToSerial(t *testing.T) {
	executor := newPoolExecutor(1)
	runner := NewRunner(executor)

	job, err := runner.Start(nodes(3), Options{})
	if err != nil {
		t.Fatalf("任务应受理: %v", err)
	}
	waitEntered(t, executor)
	time.Sleep(120 * time.Millisecond)
	if peak, calls := executor.peakRun(), executor.totalCalls(); peak != 1 || calls != 1 {
		close(executor.gate)
		t.Fatalf("默认应串行：峰值 %d 次调用 %d（期望 1/1）", peak, calls)
	}
	close(executor.gate)
	waitStatus(t, runner, job.ID, StatusDone)
}

// TestNodeConcurrencyCancelLeavesNoInFlightCheck：取消后不再派发新节点，
// 且任务进入终态时没有任何检查还在跑——等价于「没有孤儿 listener/内核进程」。
func TestNodeConcurrencyCancelLeavesNoInFlightCheck(t *testing.T) {
	executor := newPoolExecutor(2)
	runner := NewRunner(executor)
	runner.SetMaxNodeConcurrency(2)

	job, err := runner.Start(nodes(8), Options{})
	if err != nil {
		t.Fatalf("任务应受理: %v", err)
	}
	waitEntered(t, executor)

	if err := runner.Cancel(job.ID); err != nil {
		t.Fatalf("取消应成功: %v", err)
	}
	final := waitStatus(t, runner, job.ID, StatusCanceled)
	if final.Completed >= 8 {
		t.Fatalf("取消后不应把所有节点跑完，实际 completed=%d", final.Completed)
	}
	if active := executor.active(); active != 0 {
		t.Fatalf("任务已进入终态却仍有 %d 个检查在跑（listener 会变孤儿）", active)
	}
	if calls := executor.totalCalls(); calls > 2 {
		t.Fatalf("取消后仍在派发新节点：共调用 %d 次（上限 2）", calls)
	}
}

// gatePerNodeExecutor 让测试自己决定每个节点的完成顺序。
type gatePerNodeExecutor struct {
	mu      sync.Mutex
	gates   map[string]chan struct{}
	entered chan string
}

func newGatePerNodeExecutor(ids []string) *gatePerNodeExecutor {
	gates := make(map[string]chan struct{}, len(ids))
	for _, id := range ids {
		gates[id] = make(chan struct{})
	}
	return &gatePerNodeExecutor{gates: gates, entered: make(chan string, len(ids))}
}

func (e *gatePerNodeExecutor) Run(_ context.Context, node NodeRef, _ Options) NodeResult {
	e.mu.Lock()
	gate := e.gates[node.ID]
	e.mu.Unlock()
	e.entered <- node.ID
	<-gate
	return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
}

func (e *gatePerNodeExecutor) done(id string) {
	e.mu.Lock()
	gate := e.gates[id]
	e.mu.Unlock()
	if gate != nil {
		close(gate)
	}
}

// TestNodeConcurrencyKeepsResultsInInputOrder：完成顺序与输入顺序相反时，
// 结果仍必须按输入顺序归位（界面/报告/评分都按这个顺序读）。
func TestNodeConcurrencyKeepsResultsInInputOrder(t *testing.T) {
	refs := nodes(4)
	executor := newGatePerNodeExecutor([]string{refs[0].ID, refs[1].ID, refs[2].ID, refs[3].ID})
	runner := NewRunner(executor)
	runner.SetMaxNodeConcurrency(4)

	job, err := runner.Start(refs, Options{})
	if err != nil {
		t.Fatalf("任务应受理: %v", err)
	}
	seen := make(map[string]bool, 4)
	for i := 0; i < 4; i++ {
		select {
		case id := <-executor.entered:
			seen[id] = true
		case <-time.After(3 * time.Second):
			t.Fatalf("只有 %d 个节点进入检查，并发没起来", i)
		}
	}
	// 逆序放行：完成顺序 = node-d / node-c / node-b / node-a。
	for i := len(refs) - 1; i >= 0; i-- {
		executor.done(refs[i].ID)
	}

	done := waitStatus(t, runner, job.ID, StatusDone)
	if len(done.Results) != len(refs) {
		t.Fatalf("结果数量不对：%d", len(done.Results))
	}
	for index, ref := range refs {
		if done.Results[index].NodeID != ref.ID {
			t.Fatalf("结果没有按输入顺序归位：第 %d 条是 %s，期望 %s",
				index, done.Results[index].NodeID, ref.ID)
		}
	}
	if done.Completed != len(refs) {
		t.Fatalf("进度应为 %d，实际 %d", len(refs), done.Completed)
	}
}

// failingExecutor 让指定节点失败，其余照常成功。
type failingExecutor struct {
	failID  string
	entered chan struct{}
	once    sync.Once
}

func (e *failingExecutor) Run(_ context.Context, node NodeRef, _ Options) NodeResult {
	e.once.Do(func() { close(e.entered) })
	if node.ID == e.failID {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "unknown", Error: "拒绝连接"}
	}
	return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
}

// TestNodeConcurrencyIsolatesNodeFailure：单节点失败只落在该节点，
// 其余节点照常完成，任务仍是 done（不是 failed），失败原因留在那条结果里。
func TestNodeConcurrencyIsolatesNodeFailure(t *testing.T) {
	refs := nodes(4)
	executor := &failingExecutor{failID: refs[1].ID, entered: make(chan struct{})}
	runner := NewRunner(executor)
	runner.SetMaxNodeConcurrency(3)

	job, err := runner.Start(refs, Options{})
	if err != nil {
		t.Fatalf("任务应受理: %v", err)
	}
	done := waitStatus(t, runner, job.ID, StatusDone)
	if done.Completed != 4 || len(done.Results) != 4 {
		t.Fatalf("失败隔离不成立：completed=%d results=%d", done.Completed, len(done.Results))
	}
	failed := 0
	for _, result := range done.Results {
		if result.Error != "" {
			failed++
			if result.NodeID != refs[1].ID {
				t.Fatalf("错误落到了别的节点：%s", result.NodeID)
			}
		}
	}
	if failed != 1 {
		t.Fatalf("应恰好 1 个节点失败，实际 %d", failed)
	}
}
