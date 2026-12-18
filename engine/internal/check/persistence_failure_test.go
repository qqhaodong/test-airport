package check

// F-01任务：终态持久化失败场景测试。
//
// 验收条件：
//  1. 用Go层注入真实存储失败
//  2. 断言SSE、API详情、持久化状态一致
//  3. 钩子调用次数恰好3次
//  4. 覆盖done、failed、canceled路径

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ipcheck/engine/internal/store"
)

// TestTerminalPersistenceFailureBlocksPublication 验证终态持久化失败时不对外宣称完成。
//
// 场景：done任务的持久化被注入失败 → 3次重试后仍失败 → SSE发finished=failed、
// 内存状态=failed、数据库无done记录。
func TestTerminalPersistenceFailureBlocksPublication(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	// 装配持久化Runner（Go层控制失败次数）
	var hookCalls atomic.Int32
	var terminalHookCalls atomic.Int32

	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	runner := NewRunnerWithContext(ctx, executor)

	save := func(job Job) error {
		hookCalls.Add(1)
		isTerminal := job.Status == StatusDone || job.Status == StatusFailed || job.Status == StatusCanceled
		if isTerminal {
			terminalHookCalls.Add(1)
			// 前3次终态持久化全部失败
			if terminalHookCalls.Load() <= 3 {
				return fmt.Errorf("injected failure for terminal status (attempt %d)", terminalHookCalls.Load())
			}
		}

		payload, _ := json.Marshal(job)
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
	job, err := runner.StartSpec(Spec{
		Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	// 订阅SSE事件
	ch, cancel, err := runner.Subscribe(job.ID, 0)
	if err != nil {
		t.Fatalf("订阅失败: %v", err)
	}
	defer cancel()

	// 等待finished事件（真正的完成信号）
	var finishedEvent *Event
	timeout := time.After(5 * time.Second)
	for finishedEvent == nil {
		select {
		case event := <-ch:
			if event.Type == "finished" {
				finishedEvent = &event
			}
		case <-timeout:
			t.Fatal("等待finished事件超时")
		}
	}

	// 验收1：finished事件状态=failed，错误包含"持久化失败"
	if finishedEvent.Job.Status != StatusFailed {
		t.Errorf("finished事件状态应为failed，实际：%s", finishedEvent.Job.Status)
	}
	if finishedEvent.Job.Error == "" || len(finishedEvent.Job.Error) < 10 {
		t.Errorf("finished事件应包含持久化失败错误，实际：%s", finishedEvent.Job.Error)
	}

	// 验收2：Runner.Get状态与SSE一致
	memJob, _ := runner.Get(job.ID)
	if memJob.Status != finishedEvent.Job.Status {
		t.Errorf("内存状态（%s）与SSE（%s）不一致", memJob.Status, finishedEvent.Job.Status)
	}

	// 验收3：钩子被调用4次（done重试3次失败 + failed首次成功）
	finalTerminalCalls := terminalHookCalls.Load()
	if finalTerminalCalls != 4 {
		t.Errorf("终态钩子应调用4次（done 3次+failed 1次），实际：%d", finalTerminalCalls)
	}

	// 验收4：数据库无done记录、failed已落库
	assertDBCount(t, st, ctx, job.ID, "done", 0, "数据库不应有done记录")
	assertDBCount(t, st, ctx, job.ID, "failed", 1, "failed快照应落库1条")
}

// TestCanceledTaskPersistenceFailure 验证取消任务的持久化失败处理。
//
// 妙手关单标准 B：不用固定 sleep——executor 用 started channel 确认任务确实
// running 后再 Cancel；终态 hook 第一次调用阻塞在 barrier 上，期间断言
// Cancel 竞争处理（finishingJob 窗口内拒绝取消）与 Get/DB/SSE 一致性。
func TestCanceledTaskPersistenceFailure(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	// executor 屏障：started channel 确认任务已 running；ctx 取消后返回。
	execStarted := make(chan struct{})
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		close(execStarted)
		<-ctx.Done()
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	// 终态 hook：第1次调用阻塞在 barrier（canceled 快照持久化中），
	// 前3次注入失败，第4次（failed 快照）真实落库成功。
	var terminalHookCalls atomic.Int32
	hookStarted := make(chan struct{})
	hookRelease := make(chan struct{})
	var hookStartOnce sync.Once

	save := func(job Job) error {
		isTerminal := job.Status == StatusDone || job.Status == StatusFailed || job.Status == StatusCanceled
		if isTerminal {
			n := terminalHookCalls.Add(1)
			if n == 1 {
				// 第一次终态持久化（canceled 快照）阻塞在此，供屏障断言。
				hookStartOnce.Do(func() { close(hookStarted) })
				<-hookRelease
			}
			if n <= 3 {
				return fmt.Errorf("injected failure for canceled task (attempt %d)", n)
			}
		}

		payload, _ := json.Marshal(job)
		return st.SaveCheckRun(ctx, store.CheckRun{
			ID:        job.ID,
			Status:    string(job.Status),
			CreatedAt: job.CreatedAt,
			Payload:   payload,
		})
	}
	runner.SetOnStateChange(save)
	runner.SetOnFinished(save)

	job, err := runner.StartSpec(Spec{
		Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	// 订阅SSE
	ch, cancel, err := runner.Subscribe(job.ID, 0)
	if err != nil {
		t.Fatalf("订阅失败: %v", err)
	}
	defer cancel()

	// 等任务确实 running 再取消（channel 确认，不是 sleep）。
	select {
	case <-execStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("等待任务开始超时")
	}
	if err := runner.Cancel(job.ID); err != nil {
		t.Fatalf("取消失败: %v", err)
	}

	// 等终态 hook 第一次调用进入（canceled 快照持久化中，阻塞在 barrier）。
	select {
	case <-hookStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("等待终态hook开始超时")
	}

	// 屏障期间：Cancel 必须被 finishingJob 拒绝（竞争窗口已闭合）。
	cancelErr := runner.Cancel(job.ID)
	if cancelErr == nil {
		t.Error("finishingJob窗口内再次Cancel应返回错误，实际返回nil")
	} else if !strings.Contains(cancelErr.Error(), "正在准备终态") {
		t.Errorf("Cancel应返回『正在准备终态』错误，实际：%v", cancelErr)
	}

	// 屏障期间：Get 仍是 running（终态未提交内存），DB 无 canceled/failed。
	memJob, _ := runner.Get(job.ID)
	if memJob.Status != StatusRunning {
		t.Errorf("hook阻塞时Get应返回running，实际：%s", memJob.Status)
	}
	assertDBCount(t, st, ctx, job.ID, "canceled", 0, "hook阻塞时DB不应有canceled记录")
	assertDBCount(t, st, ctx, job.ID, "failed", 0, "hook阻塞时DB不应有failed记录")
	assertNoFinishedSSE(t, ch, "hook阻塞时")

	// 释放 barrier：canceled 3 次失败 → failed 第4次成功 → 提交 failed。
	close(hookRelease)

	// 等待finished事件
	var finishedEvent *Event
	timeout := time.After(5 * time.Second)
	for finishedEvent == nil {
		select {
		case event := <-ch:
			if event.Type == "finished" {
				finishedEvent = &event
			}
		case <-timeout:
			t.Fatal("等待finished事件超时")
		}
	}

	// 验收：finished事件状态=failed（持久化失败）
	if finishedEvent.Job.Status != StatusFailed {
		t.Errorf("finished事件状态应为failed，实际：%s", finishedEvent.Job.Status)
	}
	if !strings.Contains(finishedEvent.Job.Error, "持久化失败") {
		t.Errorf("finished事件应包含持久化失败错误，实际：%s", finishedEvent.Job.Error)
	}

	// 验收：Get 与 SSE 一致为 failed
	memFinal, _ := runner.Get(job.ID)
	if memFinal.Status != StatusFailed {
		t.Errorf("最终Get应为failed，实际：%s", memFinal.Status)
	}
	if memFinal.Status != finishedEvent.Job.Status {
		t.Errorf("Get（%s）与SSE（%s）不一致", memFinal.Status, finishedEvent.Job.Status)
	}

	// 验收：钩子调用4次（canceled 3次 + failed 1次）
	if terminalHookCalls.Load() != 4 {
		t.Errorf("终态钩子应调用4次，实际：%d", terminalHookCalls.Load())
	}

	// 验收：DB 一致——failed 落库、canceled 从未写入
	assertDBCount(t, st, ctx, job.ID, "failed", 1, "failed快照应落库1条")
	assertDBCount(t, st, ctx, job.ID, "canceled", 0, "canceled不应落库")
}

// TestPersistenceRetrySucceeds 验证瞬态失败后重试成功。
//
// 场景：前2次失败，第3次成功 → SSE发finished=done、数据库有done记录。
func TestPersistenceRetrySucceeds(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	var terminalHookCalls atomic.Int32

	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	runner := NewRunnerWithContext(ctx, executor)

	save := func(job Job) error {
		isTerminal := job.Status == StatusDone || job.Status == StatusFailed || job.Status == StatusCanceled
		if isTerminal {
			terminalHookCalls.Add(1)
			// 前2次失败，第3次成功
			if terminalHookCalls.Load() < 3 {
				return fmt.Errorf("transient failure (attempt %d)", terminalHookCalls.Load())
			}
		}

		payload, _ := json.Marshal(job)
		return st.SaveCheckRun(ctx, store.CheckRun{
			ID:        job.ID,
			Status:    string(job.Status),
			CreatedAt: job.CreatedAt,
			Payload:   payload,
		})
	}
	runner.SetOnStateChange(save)
	runner.SetOnFinished(save)

	job, err := runner.StartSpec(Spec{
		Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	// 订阅SSE
	ch, cancel, err := runner.Subscribe(job.ID, 0)
	if err != nil {
		t.Fatalf("订阅失败: %v", err)
	}
	defer cancel()

	// 等待finished事件
	var finishedEvent *Event
	timeout := time.After(5 * time.Second)
	for finishedEvent == nil {
		select {
		case event := <-ch:
			if event.Type == "finished" {
				finishedEvent = &event
			}
		case <-timeout:
			t.Fatal("等待finished事件超时")
		}
	}

	// 验收1：finished事件状态=done（成功）
	if finishedEvent.Job.Status != StatusDone {
		t.Errorf("finished事件状态应为done，实际：%s", finishedEvent.Job.Status)
	}

	// 验收2：钩子调用恰好3次
	if terminalHookCalls.Load() != 3 {
		t.Errorf("终态钩子应调用3次，实际：%d", terminalHookCalls.Load())
	}

	// 验收3：数据库有done记录
	assertDBCount(t, st, ctx, job.ID, "done", 1, "数据库应有1条done记录")
}

// assertDBCount 断言 check_runs 中该任务、该状态的记录数。
func assertDBCount(t *testing.T, st *store.Store, ctx context.Context, jobID, status string, want int, msg string) {
	t.Helper()
	var count int
	row := st.QueryRowForTest(ctx, `SELECT COUNT(*) FROM check_runs WHERE id = ? AND status = ?`, jobID, status)
	if err := row.Scan(&count); err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if count != want {
		t.Errorf("%s：期望status=%s记录%d条，实际count=%d", msg, status, want, count)
	}
}

// assertNoFinishedSSE 在短暂有界窗口内断言收不到 finished 事件。
// 只用于「屏障期间/终态完成后」的缺失性验证；其余同步一律用 channel。
func assertNoFinishedSSE(t *testing.T, ch <-chan Event, phase string) {
	t.Helper()
	for {
		select {
		case event := <-ch:
			if event.Type == "finished" {
				t.Errorf("%s不应收到finished事件，实际收到：status=%s", phase, event.Job.Status)
				return
			}
		case <-time.After(150 * time.Millisecond):
			// 正常：没有 finished 事件
			return
		}
	}
}

// waitForFinishedEvent 从 SSE 通道等待 finished 事件。
func waitForFinishedEvent(t *testing.T, ch <-chan Event, timeout time.Duration) Event {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case event := <-ch:
			if event.Type == "finished" {
				return event
			}
		case <-deadline:
			t.Fatal("等待finished事件超时")
			return Event{}
		}
	}
}

// TestTerminalDoublePersistenceFailureKeepsRunning 修订语义（F-01修订）：
// 原始终态与 failed 终态全部持久化失败时，内存标记为 failed 并发布 finished
// 事件（让调用方/API 明确感知持久化彻底失败）；DB 中无任何终态记录。
// 重启后对账为 interrupted（未落库）。
// 明确断言：Get/SSE=failed、错误含「持久化彻底失败」、DB 无记录、Cancel 返错误。
func TestTerminalDoublePersistenceFailureKeepsRunning(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	release1 := make(chan struct{})
	release2 := make(chan struct{})
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		if node.ID == "node-1" {
			<-release1
		} else {
			<-release2
		}
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	var failJobID string
	var failJobSet atomic.Bool
	save := func(job Job) error {
		isTerminal := job.Status == StatusDone || job.Status == StatusFailed || job.Status == StatusCanceled
		if isTerminal && failJobSet.Load() && job.ID == failJobID {
			return fmt.Errorf("injected persistent failure for %s", job.ID)
		}
		payload, _ := json.Marshal(job)
		return st.SaveCheckRun(ctx, store.CheckRun{
			ID:        job.ID,
			Status:    string(job.Status),
			CreatedAt: job.CreatedAt,
			Payload:   payload,
		})
	}
	runner.SetOnStateChange(save)
	runner.SetOnFinished(save)

	job1, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
	if err != nil {
		t.Fatalf("启动任务1失败: %v", err)
	}
	failJobID = job1.ID
	failJobSet.Store(true)

	job2, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-2", Name: "节点2"}}})
	if err != nil {
		t.Fatalf("启动任务2失败: %v", err)
	}
	if job2.Status != StatusQueued {
		t.Fatalf("任务2应为排队状态，实际: %s", job2.Status)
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

	// 放行任务1 → done 3次失败 → failed 3次失败 → 发布 finished=failed。
	close(release1)

	// 等 job1 的 finished SSE（新语义：双重失败后发布 failed，不保持 running）。
	finished1 := waitForFinishedEvent(t, ch1, 10*time.Second)

	// 断言：SSE finished=failed，错误包含「持久化彻底失败」。
	if finished1.Job.Status != StatusFailed {
		t.Errorf("双重持久化失败后SSE finished应为failed，实际：%s", finished1.Job.Status)
	}
	if !strings.Contains(finished1.Job.Error, "持久化彻底失败") {
		t.Errorf("SSE error应包含「持久化彻底失败」，实际：%s", finished1.Job.Error)
	}

	// 断言：Get=failed。
	mem1, _ := runner.Get(job1.ID)
	if mem1.Status != StatusFailed {
		t.Errorf("双重持久化失败后Get应为failed，实际：%s", mem1.Status)
	}

	// 断言：DB 无任何终态记录（done/failed/canceled 都没有，未落库）。
	var terminalCount int
	row := st.QueryRowForTest(ctx, `SELECT COUNT(*) FROM check_runs WHERE id = ? AND status IN ('done','failed','canceled')`, job1.ID)
	if err := row.Scan(&terminalCount); err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if terminalCount != 0 {
		t.Errorf("双重持久化失败后DB不应有任何终态记录，实际count=%d", terminalCount)
	}

	// 断言：Cancel 对内存为 failed 的任务返回错误（不伪装受理成功）。
	cancelErr := runner.Cancel(job1.ID)
	if cancelErr == nil {
		t.Error("对failed任务Cancel应返回错误，实际返回nil")
	}

	// 收尾：任务2 正常完成，验证队列未被任务1 的失败卡死。
	close(release2)
	finished2 := waitForFinishedEvent(t, ch2, 5*time.Second)
	if finished2.Job.Status != StatusDone {
		t.Errorf("任务2应为done，实际：%s", finished2.Job.Status)
	}
	assertDBCount(t, st, ctx, job2.ID, "done", 1, "任务2应正常落库done")
}

// TestQueuedCancelDoubleFailureObservable 验证排队任务 Cancel 时，
// canceled 与 failed 均持久化失败的可观察性：
// 任务已移出队列，内存标记 failed 并发布 finished，不残留 queued 假象。
// 重启后对账为 interrupted（DB 无记录）。
func TestQueuedCancelDoubleFailureObservable(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	// active 任务阻塞，让第二个任务进入排队。
	execRelease := make(chan struct{})
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		if node.ID == "node-active" {
			<-execRelease
		}
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	// 所有终态持久化全部失败（模拟 DB 彻底不可用）。
	save := func(job Job) error {
		isTerminal := job.Status == StatusDone || job.Status == StatusFailed || job.Status == StatusCanceled
		if isTerminal {
			return fmt.Errorf("injected double failure: DB unavailable")
		}
		payload, _ := json.Marshal(job)
		return st.SaveCheckRun(ctx, store.CheckRun{
			ID:        job.ID,
			Status:    string(job.Status),
			CreatedAt: job.CreatedAt,
			Payload:   payload,
		})
	}
	runner.SetOnStateChange(save)
	runner.SetOnFinished(save)

	if _, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-active", Name: "主任务"}}}); err != nil {
		t.Fatalf("启动active任务失败: %v", err)
	}
	job2, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-queued", Name: "排队任务"}}})
	if err != nil {
		t.Fatalf("启动排队任务失败: %v", err)
	}
	if job2.Status != StatusQueued {
		t.Fatalf("job2应为queued，实际: %s", job2.Status)
	}

	ch2, cancelSub2, _ := runner.Subscribe(job2.ID, 0)
	defer cancelSub2()

	// Cancel 排队任务：双重失败后仍应发布 finished=failed。
	cancelErr := runner.Cancel(job2.ID)
	if cancelErr != nil {
		t.Fatalf("Cancel排队任务不应立即失败，实际：%v", cancelErr)
	}

	// 等待 finished 事件（新语义：双重失败后发布 failed）。
	finished := waitForFinishedEvent(t, ch2, 5*time.Second)
	if finished.Job.Status != StatusFailed {
		t.Errorf("排队Cancel双重失败后finished应为failed，实际：%s", finished.Job.Status)
	}
	if !strings.Contains(finished.Job.Error, "持久化彻底失败") {
		t.Errorf("error应包含「持久化彻底失败」，实际：%s", finished.Job.Error)
	}

	// Get 断言：failed（不残留 queued）。
	mem2, _ := runner.Get(job2.ID)
	if mem2.Status != StatusFailed {
		t.Errorf("Get应为failed，实际：%s", mem2.Status)
	}
	if mem2.Status == StatusQueued {
		t.Error("任务不应残留queued假象")
	}

	// List 断言
	for _, j := range runner.List() {
		if j.ID == job2.ID && j.Status == StatusQueued {
			t.Error("List中任务不应残留queued假象")
		}
	}

	// DB 断言：无任何终态记录（彻底未落库）。
	var count int
	row := st.QueryRowForTest(ctx,
		`SELECT COUNT(*) FROM check_runs WHERE id = ? AND status IN ('done','failed','canceled')`, job2.ID)
	if err := row.Scan(&count); err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if count != 0 {
		t.Errorf("排队Cancel双重失败后DB不应有任何终态记录，实际count=%d", count)
	}

	// 重启读取：DB 也无终态记录（重启=interrupted）。
	st2, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开数据库失败: %v", err)
	}
	defer st2.Close()
	assertDBCount(t, st2, ctx, job2.ID, "failed", 0, "重启后DB不应有failed记录（彻底未落库）")
	assertDBCount(t, st2, ctx, job2.ID, "canceled", 0, "重启后DB不应有canceled记录")

	// active 任务正常完成收尾（确保队列未卡死）。
	close(execRelease)
}

// TestPersistSkippedRefetchesFreshSnapshot 妙手关单标准 C：
// 版本不匹配（合法并发状态变化）触发 ErrPersistSkipped 时，
// persistTerminalWithRetry 必须重取当前任务与版本、重放终态覆盖后重试成功；
// 不允许 3 次 skip 就误判为存储故障进入 failed。
func TestPersistSkippedRefetchesFreshSnapshot(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	// 一个阻塞 active 任务 + 一个排队任务，直接对排队任务做终态持久化。
	execRelease := make(chan struct{})
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		<-execRelease
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	var hookCalls atomic.Int32
	save := func(job Job) error {
		if job.Status == StatusCanceled {
			hookCalls.Add(1) // 只计终态canceled hook（对应本测试的overlay）
		}
		payload, _ := json.Marshal(job)
		return st.SaveCheckRun(ctx, store.CheckRun{
			ID:        job.ID,
			Status:    string(job.Status),
			CreatedAt: job.CreatedAt,
			Payload:   payload,
		})
	}
	runner.SetOnStateChange(save)
	runner.SetOnFinished(save)

	if _, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}}); err != nil {
		t.Fatalf("启动任务1失败: %v", err)
	}
	job2, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-2", Name: "节点2"}}})
	if err != nil {
		t.Fatalf("启动任务2失败: %v", err)
	}

	// 构造一个过期快照：记下当前版本后人为推进版本（模拟并发合法状态变化），
	// 再用旧 seq 调 persistTerminalWithRetry。
	runner.mu.Lock()
	staleSeq := runner.jobVersions[job2.ID]
	runner.jobVersions[job2.ID]++
	queued, ok := runner.jobs[job2.ID]
	if !ok {
		runner.mu.Unlock()
		t.Fatal("任务2不在内存中")
	}
	cancelSnapshot := queued.clone()
	cancelSnapshot.Status = StatusCanceled
	cancelSnapshot.FinishedAt = time.Now()
	cancelSnapshot.QueuePosition = 0
	cancelSnapshot.Error = "过期快照测试"
	cancelSnapshot.persistSeq = staleSeq
	runner.mu.Unlock()

	// 旧实现：3 次 skip 全部按失败计 → 误入 failed。
	// 新实现：skip 不消耗失败次数，重取快照后 hook 真实成功。
	err = runner.persistTerminalWithRetry(job2.ID, cancelSnapshot, staleSeq, 3)
	if err != nil {
		t.Fatalf("过期快照应重取后持久化成功，实际错误：%v", err)
	}

	// 只有真实 hook 成功才算成功：hook 恰好被调用一次（重取后的那次）。
	if hookCalls.Load() != 1 {
		t.Errorf("hook应恰好调用1次（重取后），实际：%d", hookCalls.Load())
	}

	// DB 有 canceled 记录（重放终态覆盖后的新快照）。
	assertDBCount(t, st, ctx, job2.ID, "canceled", 1, "重取快照后canceled应落库")

	// 内存未被 persist-only 路径修改（提交内存是调用方的事）。
	mem2, _ := runner.Get(job2.ID)
	if mem2.Status != StatusQueued {
		t.Errorf("persist-only路径不应修改内存，实际：%s", mem2.Status)
	}
}

func TestPersistenceBacklogRejectsEleventhTask(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()

	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})

	runner := NewRunnerWithContext(parent, executor)
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		runner.Shutdown(shutdownCtx)
	}()

	failCount := 0
	save := func(job Job) error {
		failCount++
		return fmt.Errorf("模拟持久化失败 #%d", failCount)
	}
	runner.SetOnStateChange(save)
	runner.SetOnFinished(save)

	for i := 1; i <= 10; i++ {
		job, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: fmt.Sprintf("node-%d", i), Name: fmt.Sprintf("节点%d", i)}}})
		if err != nil {
			t.Fatalf("启动任务%d失败: %v", i, err)
		}
		for {
			mem, _ := runner.Get(job.ID)
			if mem.Status == StatusDone || mem.Status == StatusFailed {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	runner.mu.Lock()
	snapshotCount := len(runner.retrySnapshots)
	runner.mu.Unlock()

	if snapshotCount != 10 {
		t.Fatalf("应有10个待补写快照，实际: %d", snapshotCount)
	}

	_, err = runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-11", Name: "节点11"}}})
	if err == nil {
		t.Fatal("第11个任务应被拒绝")
	}
	if !strings.Contains(err.Error(), "待补写快照已达上限") {
		t.Errorf("应返回 ErrPersistenceBacklog，实际: %v", err)
	}

	firstJobID := ""
	runner.mu.Lock()
	for id := range runner.retrySnapshots {
		firstJobID = id
		break
	}
	runner.mu.Unlock()

	goodSave := func(job Job) error {
		payload, _ := json.Marshal(job)
		return st.SaveCheckRun(ctx, store.CheckRun{
			ID:        job.ID,
			Status:    string(job.Status),
			CreatedAt: job.CreatedAt,
			Payload:   payload,
		})
	}
	runner.SetOnStateChange(goodSave)
	runner.SetOnFinished(goodSave)

	_, err = runner.RetryPersist(firstJobID)
	if err != nil {
		t.Fatalf("重试第一个任务应成功: %v", err)
	}

	runner.mu.Lock()
	snapshotCountAfter := len(runner.retrySnapshots)
	runner.mu.Unlock()

	if snapshotCountAfter != 9 {
		t.Fatalf("重试后应剩9个快照，实际: %d", snapshotCountAfter)
	}

	_, err = runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-12", Name: "节点12"}}})
	if err != nil {
		t.Fatalf("释放一个快照后新任务应可受理: %v", err)
	}
}
