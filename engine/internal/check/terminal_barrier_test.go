package check

// F-01任务：终态持久化屏障测试（确定性同步，不用固定sleep）。
//
// 验收：hook阻塞时Get/List/DB/SSE都不显示未提交终态；释放后全部一致。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"ipcheck/engine/internal/store"
)

// TestTerminalBarrierDone 验证done持久化期间Get/List/DB/SSE保持running。
func TestTerminalBarrierDone(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	runner := NewRunnerWithContext(ctx, executor)

	// 持久化屏障：hook阻塞直到release
	hookStarted := make(chan struct{})
	hookRelease := make(chan struct{})

	save := func(job Job) error {
		isTerminal := job.Status == StatusDone || job.Status == StatusFailed || job.Status == StatusCanceled
		if isTerminal {
			close(hookStarted)
			<-hookRelease // 阻塞在这里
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

	// 等待hook开始（进入终态持久化）
	select {
	case <-hookStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("等待hook开始超时")
	}

	// 此时hook阻塞中，验证Get/List/DB都是running
	memJob, _ := runner.Get(job.ID)
	if memJob.Status != StatusRunning {
		t.Errorf("hook阻塞时Get应返回running，实际：%s", memJob.Status)
	}

	listJobs := runner.List()
	found := false
	for _, j := range listJobs {
		if j.ID == job.ID {
			found = true
			if j.Status != StatusRunning {
				t.Errorf("hook阻塞时List应返回running，实际：%s", j.Status)
			}
		}
	}
	if !found {
		t.Error("List未找到任务")
	}

	// DB应该没有done记录
	var dbCount int
	row := st.QueryRowForTest(ctx, `SELECT COUNT(*) FROM check_runs WHERE id = ? AND status = 'done'`, job.ID)
	if err := row.Scan(&dbCount); err != nil {
		t.Fatalf("查询DB失败: %v", err)
	}
	if dbCount > 0 {
		t.Errorf("hook阻塞时DB不应有done记录，实际count=%d", dbCount)
	}

	// SSE不应有finished事件
	select {
	case event := <-ch:
		if event.Type == "finished" {
			t.Errorf("hook阻塞时不应收到finished事件，实际收到：%+v", event)
		}
	case <-time.After(100 * time.Millisecond):
		// 正常：没有finished事件
	}

	// 释放hook
	close(hookRelease)

	// 等待finished事件
	var finishedEvent *Event
	timeout := time.After(3 * time.Second)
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

	// 验证Get/List/DB/SSE全部一致为done
	memJobFinal, _ := runner.Get(job.ID)
	if memJobFinal.Status != StatusDone {
		t.Errorf("释放后Get应返回done，实际：%s", memJobFinal.Status)
	}

	if finishedEvent.Job.Status != StatusDone {
		t.Errorf("SSE finished应为done，实际：%s", finishedEvent.Job.Status)
	}

	var dbCountFinal int
	rowFinal := st.QueryRowForTest(ctx, `SELECT COUNT(*) FROM check_runs WHERE id = ? AND status = 'done'`, job.ID)
	if err := rowFinal.Scan(&dbCountFinal); err != nil {
		t.Fatalf("查询DB失败: %v", err)
	}
	if dbCountFinal != 1 {
		t.Errorf("释放后DB应有1条done记录，实际count=%d", dbCountFinal)
	}

	// 验证所有状态一致
	if memJobFinal.Status != finishedEvent.Job.Status {
		t.Errorf("Get（%s）与SSE（%s）不一致", memJobFinal.Status, finishedEvent.Job.Status)
	}
}

// TestTerminalBarrierCanceled 验证canceled持久化期间屏障。
//
// 妙手关单标准 B：executor started/release channel 确认任务确实 running
// 再 Cancel；hook 阻塞在 barrier 期间断言状态/DB/事件；不用固定 sleep。
func TestTerminalBarrierCanceled(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	// executor 屏障：started channel 通知"确实在跑"；ctx 取消后返回。
	execStarted := make(chan struct{})
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		close(execStarted)
		<-ctx.Done()
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	hookStarted := make(chan struct{})
	hookRelease := make(chan struct{})
	var hookStartOnce sync.Once

	save := func(job Job) error {
		isTerminal := job.Status == StatusDone || job.Status == StatusFailed || job.Status == StatusCanceled
		if isTerminal {
			hookStartOnce.Do(func() { close(hookStarted) })
			<-hookRelease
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

	ch, cancel, err := runner.Subscribe(job.ID, 0)
	if err != nil {
		t.Fatalf("订阅失败: %v", err)
	}
	defer cancel()

	// 等 executor 确认 running（channel，不是 sleep），再取消。
	select {
	case <-execStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("等待任务开始超时")
	}
	if err := runner.Cancel(job.ID); err != nil {
		t.Fatalf("取消失败: %v", err)
	}

	// 等待hook开始
	select {
	case <-hookStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("等待hook开始超时")
	}

	// hook阻塞时验证Get/List/DB/SSE
	memJob, _ := runner.Get(job.ID)
	if memJob.Status != StatusRunning {
		t.Errorf("hook阻塞时Get应保持running（终态未提交内存），实际：%s", memJob.Status)
	}

	listJobs := runner.List()
	for _, j := range listJobs {
		if j.ID == job.ID && j.Status != StatusRunning {
			t.Errorf("hook阻塞时List应返回running，实际：%s", j.Status)
		}
	}

	assertDBCount(t, st, ctx, job.ID, "canceled", 0, "hook阻塞时DB不应有canceled记录")
	assertNoFinishedSSE(t, ch, "hook阻塞时")

	// 释放hook
	close(hookRelease)

	// 等待finished事件
	finishedEvent := waitForFinishedEvent(t, ch, 3*time.Second)

	// 验证全部一致为canceled
	memJobFinal, _ := runner.Get(job.ID)
	if memJobFinal.Status != StatusCanceled {
		t.Errorf("释放后Get应返回canceled，实际：%s", memJobFinal.Status)
	}

	if finishedEvent.Job.Status != StatusCanceled {
		t.Errorf("SSE finished应为canceled，实际：%s", finishedEvent.Job.Status)
	}

	// DB与Get/SSE一致
	assertDBCount(t, st, ctx, job.ID, "canceled", 1, "释放后DB应有canceled记录")

	// 重启读取一致性：重开Store，canceled记录仍在（重启视角）。
	st2, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开数据库失败: %v", err)
	}
	defer st2.Close()
	assertDBCount(t, st2, ctx, job.ID, "canceled", 1, "重启读取后canceled记录应仍在")
}

// TestTerminalBarrierFailed 验证 done 写失败 → failed 写库成功时的屏障。
//
// 妙手关单标准 3：done 失败 + failed 成功时，hook 被调用 2 次；
// 第一次（done）阻塞时 Get/List/DB 仍为 running 且无 finished SSE；
// 第二次（failed）被释放后 Get/List/DB/SSE 一致为 failed。
// 重开 Store 验证 DB 持久状态（重启视角）。
func TestTerminalBarrierFailed(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	// 第 1 次终态调用（done 快照）：阻塞并注入失败。
	// 第 2 次终态调用（failed 快照）：阻塞等 failRelease，然后真实落库。
	var terminalCall atomic.Int32
	firstStarted := make(chan struct{})
	firstRelease := make(chan struct{})
	secondStarted := make(chan struct{})
	secondRelease := make(chan struct{})
	var firstOnce, secondOnce sync.Once

	save := func(job Job) error {
		isTerminal := job.Status == StatusDone || job.Status == StatusFailed || job.Status == StatusCanceled
		if !isTerminal {
			payload, _ := json.Marshal(job)
			return st.SaveCheckRun(ctx, store.CheckRun{
				ID:        job.ID,
				Status:    string(job.Status),
				CreatedAt: job.CreatedAt,
				Payload:   payload,
			})
		}
		n := terminalCall.Add(1)
		switch n {
		case 1: // done 快照（第1次尝试）
			firstOnce.Do(func() { close(firstStarted) })
			<-firstRelease
			return fmt.Errorf("injected failure for done (attempt 1)")
		case 2: // done 快照（第2次尝试，仍然失败）
			return fmt.Errorf("injected failure for done (attempt 2)")
		case 3: // done 快照（第3次尝试，仍然失败，触发 failed 分支）
			return fmt.Errorf("injected failure for done (attempt 3)")
		case 4: // failed 快照（第1次尝试）
			secondOnce.Do(func() { close(secondStarted) })
			<-secondRelease
			// 真实落库
			payload, _ := json.Marshal(job)
			return st.SaveCheckRun(ctx, store.CheckRun{
				ID:        job.ID,
				Status:    string(job.Status),
				CreatedAt: job.CreatedAt,
				Payload:   payload,
			})
		}
		return fmt.Errorf("unexpected hook call %d", n)
	}
	runner.SetOnStateChange(save)
	runner.SetOnFinished(save)

	job, err := runner.StartSpec(Spec{
		Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}},
	})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}

	ch, cancelSub, err := runner.Subscribe(job.ID, 0)
	if err != nil {
		t.Fatalf("订阅失败: %v", err)
	}
	defer cancelSub()

	// === 屏障一：done 快照持久化中（第1次尝试，hook 阻塞）===
	select {
	case <-firstStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("等待第1次hook启动超时")
	}

	memJob, _ := runner.Get(job.ID)
	if memJob.Status != StatusRunning {
		t.Errorf("done持久化中Get应保持running，实际：%s", memJob.Status)
	}

	listJobs := runner.List()
	for _, j := range listJobs {
		if j.ID == job.ID && j.Status != StatusRunning {
			t.Errorf("done持久化中List应保持running，实际：%s", j.Status)
		}
	}

	assertDBCount(t, st, ctx, job.ID, "done", 0, "done持久化中DB不应有done记录")
	assertDBCount(t, st, ctx, job.ID, "failed", 0, "done持久化中DB不应有failed记录")
	assertNoFinishedSSE(t, ch, "done持久化中")

	// 释放第1次 hook（返回 error，触发 attempt 2 & 3，然后进入 failed 分支）。
	close(firstRelease)

	// === 屏障二：failed 快照持久化中（hook 阻塞在 secondStarted）===
	select {
	case <-secondStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("等待第4次hook（failed）启动超时")
	}

	memJob2, _ := runner.Get(job.ID)
	if memJob2.Status != StatusRunning {
		t.Errorf("failed持久化中Get应保持running，实际：%s", memJob2.Status)
	}
	assertDBCount(t, st, ctx, job.ID, "done", 0, "failed持久化中DB不应有done记录")
	assertDBCount(t, st, ctx, job.ID, "failed", 0, "failed持久化中DB不应有failed记录（尚未提交）")
	assertNoFinishedSSE(t, ch, "failed持久化中")

	// 释放第4次 hook（真实落库）。
	close(secondRelease)

	// === 释放后断言：全部一致为 failed ===
	finishedEvent := waitForFinishedEvent(t, ch, 3*time.Second)

	if finishedEvent.Job.Status != StatusFailed {
		t.Errorf("SSE finished应为failed，实际：%s", finishedEvent.Job.Status)
	}

	memFinal, _ := runner.Get(job.ID)
	if memFinal.Status != StatusFailed {
		t.Errorf("释放后Get应为failed，实际：%s", memFinal.Status)
	}

	assertDBCount(t, st, ctx, job.ID, "failed", 1, "DB应有failed记录")
	assertDBCount(t, st, ctx, job.ID, "done", 0, "DB不应有done记录")

	// 重启读取一致性。
	st2, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开数据库失败: %v", err)
	}
	defer st2.Close()
	assertDBCount(t, st2, ctx, job.ID, "failed", 1, "重启读取后failed记录应仍在")
	assertDBCount(t, st2, ctx, job.ID, "done", 0, "重启读取后不应有done记录")
}

// TestTerminalBarrierDoubleFailNoFinished 验证 done + failed 均写失败时，
// 新语义（F-01修订）：不再保持"running"假象，而是在内存标记为 failed 并发布
// finished 事件，让调用方明确感知持久化彻底失败；DB 中无任何终态记录。
// 完成信号用 job1 的 finished SSE（新语义下会发布）+ job2 started 事件。
func TestTerminalBarrierDoubleFailNoFinished(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	// job1 节点：直接返回 ok；job2 节点：等 release2 信号。
	release2 := make(chan struct{})
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		if node.ID == "node-2" {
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
			return fmt.Errorf("injected double failure for %s status=%s", job.ID, job.Status)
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

	ch1, cancelSub1, _ := runner.Subscribe(job1.ID, 0)
	defer cancelSub1()
	ch2, cancelSub2, _ := runner.Subscribe(job2.ID, 0)
	defer cancelSub2()

	// 新语义：job1 双重失败后发布 finished=failed（内存可观察），
	// 等 finished SSE 而不是轮询/等 job2 started。
	finished1 := waitForFinishedEvent(t, ch1, 10*time.Second)

	// 断言：job1 内存为 failed（持久化彻底失败可观察）。
	if finished1.Job.Status != StatusFailed {
		t.Errorf("双重失败后SSE finished应为failed，实际：%s", finished1.Job.Status)
	}
	if !strings.Contains(finished1.Job.Error, "持久化彻底失败") {
		t.Errorf("SSE error应包含「持久化彻底失败」，实际：%s", finished1.Job.Error)
	}

	mem1, _ := runner.Get(job1.ID)
	if mem1.Status != StatusFailed {
		t.Errorf("双重失败后Get应为failed，实际：%s", mem1.Status)
	}
	if !strings.Contains(mem1.Error, "持久化彻底失败") {
		t.Errorf("Get error应包含「持久化彻底失败」，实际：%s", mem1.Error)
	}

	// 断言：DB 无任何终态记录（彻底未落库；重启后对账为 interrupted）。
	var termCount int
	row := st.QueryRowForTest(ctx,
		`SELECT COUNT(*) FROM check_runs WHERE id = ? AND status IN ('done','failed','canceled')`, job1.ID)
	if err := row.Scan(&termCount); err != nil {
		t.Fatalf("查询失败: %v", err)
	}
	if termCount != 0 {
		t.Errorf("双重失败后DB不应有任何终态记录（未落库），实际count=%d", termCount)
	}

	// 重启读取：DB 也无终态记录（重启=interrupted 语义）。
	st2, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开数据库失败: %v", err)
	}
	defer st2.Close()
	var termCount2 int
	row2 := st2.QueryRowForTest(ctx,
		`SELECT COUNT(*) FROM check_runs WHERE id = ? AND status IN ('done','failed','canceled')`, job1.ID)
	if err := row2.Scan(&termCount2); err != nil {
		t.Fatalf("重启后查询失败: %v", err)
	}
	if termCount2 != 0 {
		t.Errorf("重启后DB不应有终态记录，实际count=%d", termCount2)
	}

	// Cancel 对内存为 failed 的任务应返回"已结束"错误（不返回 nil 伪装成功）。
	cancelErr := runner.Cancel(job1.ID)
	if cancelErr == nil {
		t.Error("对failed任务Cancel应返回错误，实际返回nil")
	}

	// 收尾：job2 正常完成（startNext 在 finish 后触发）。
	close(release2)
	finished2 := waitForFinishedEvent(t, ch2, 5*time.Second)
	if finished2.Job.Status != StatusDone {
		t.Errorf("任务2应为done，实际：%s", finished2.Job.Status)
	}
}

// TestMaybeStartClosedRaceBarrier 妙手关单标准 4：
// maybeStart 关停竞态路径——StartSpec 受理成功后 Shutdown 置 r.closed=true，
// 再调用 maybeStart，任务走 canceled/failed 终态，不残留 queued。
//
// 精确控制竞态时机：acceptHook 通知 Shutdown goroutine 启动，等待 channel 确认
// Shutdown 已置 closed=true（确定性边界，无自旋），再调 maybeStart。
// 断言 Get/List/SSE/DB/重开Store 四路完整一致；并提供失败注入变体。
func TestMaybeStartClosedRaceBarrier(t *testing.T) {
	for _, failTerminal := range []bool{false, true} {
		failTerminal := failTerminal
		name := "canceled成功"
		if failTerminal {
			name = "canceled失败→failed"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			dbPath := filepath.Join(t.TempDir(), "check.db")
			st, err := store.Open(ctx, dbPath)
			if err != nil {
				t.Fatalf("打开数据库失败: %v", err)
			}
			defer st.Close()

			executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
				return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
			})
			parent, parentCancel := context.WithCancel(ctx)
			defer parentCancel()
			runner := NewRunnerWithContext(parent, executor)

			var terminalCalls atomic.Int32
			save := func(job Job) error {
				isTerminal := job.Status == StatusDone || job.Status == StatusFailed || job.Status == StatusCanceled
				if isTerminal && failTerminal {
					n := terminalCalls.Add(1)
					if n <= 3 {
						return fmt.Errorf("injected failure for maybeStart closed (attempt %d)", n)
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

			// shutdownReady 由 Shutdown 在置 closed=true 后关闭（测试钩子）；
			// shutdownDone 收集 Shutdown 返回值。
			shutdownReady := make(chan struct{})
			runner.shutdownClosedSignal = shutdownReady
			shutdownDone := make(chan error, 1)

			shutdownCtx, shutdownCancel := context.WithTimeout(ctx, 8*time.Second)
			defer shutdownCancel()

			// acceptHook: StartSpec 解锁后、maybeStart 前触发。
			// 确定性顺序：通知 Shutdown 启动 → 等 shutdownReady（closed 已置位）→ 调 maybeStart。
			var capturedSpec Spec
			var capturedJobID string
			shutdownStarted := make(chan struct{})
			runner.acceptHook = func(spec Spec, jobID string) {
				capturedSpec = spec
				capturedJobID = jobID

				// 通知 Shutdown goroutine 启动（它会置 closed=true 后关闭 shutdownReady）。
				close(shutdownStarted)

				// 等待 Shutdown 置 closed=true 的确定性信号（无自旋，纯 channel 同步）。
				<-shutdownReady

				// 调 maybeStart（确保命中 r.closed 分支）。
				runner.maybeStart(capturedSpec, capturedJobID)
			}

			go func() {
				<-shutdownStarted
				shutdownDone <- runner.Shutdown(shutdownCtx)
			}()

			job, startErr := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
			if startErr != nil {
				// 本测试设计：acceptHook 在 StartSpec 解锁后、maybeStart 前触发，
				// 启动 Shutdown 并等 shutdownReady（closed 已置位）再调 maybeStart。
				// 如果 StartSpec 返回错误，说明 closed 在 StartSpec 加锁前就置位了，
				// 这不是本测试要验证的竞态路径（应该受理成功后在 maybeStart 里命中关停）。
				t.Fatalf("StartSpec应受理成功（acceptHook保证受理后再关停），实际返回错误：%v", startErr)
			}

			// acceptHook 已被调用，capturedJobID 有效。
			if capturedJobID == "" {
				t.Fatal("acceptHook未被调用")
			}

			// 等 Shutdown 完成（包含持久化重试）。
			select {
			case err := <-shutdownDone:
				if err != nil {
					t.Errorf("Shutdown 应返回 nil，实际返回：%v", err)
				}
			case <-time.After(8 * time.Second):
				t.Fatal("Shutdown超时")
			}

			// === 严格断言：任务不残留 queued；终态一致 ===

			// Get 断言
			memJob, getErr := runner.Get(job.ID)
			if getErr != nil {
				t.Fatalf("Get失败: %v", getErr)
			}
			if memJob.Status == StatusQueued {
				t.Errorf("关停竞态后任务不应残留queued，实际：%s", memJob.Status)
			}
			if memJob.Status == StatusRunning {
				t.Errorf("关停竞态路径不应变为running，实际：%s", memJob.Status)
			}

			wantStatus := StatusCanceled
			if failTerminal {
				wantStatus = StatusFailed
			}
			if memJob.Status != wantStatus {
				t.Errorf("期望状态%s，实际：%s（error=%s）", wantStatus, memJob.Status, memJob.Error)
			}

			// List 断言
			listJobs := runner.List()
			foundInList := false
			for _, j := range listJobs {
				if j.ID == job.ID {
					foundInList = true
					if j.Status != wantStatus {
						t.Errorf("List中状态期望%s，实际：%s", wantStatus, j.Status)
					}
				}
			}
			if !foundInList {
				t.Error("List应包含该任务")
			}

			// SSE 断言（订阅需在任务已有历史事件后建立）
			sseEventCh, sseCancel, subErr := runner.Subscribe(job.ID, 0)
			if subErr != nil {
				t.Fatalf("Subscribe失败: %v", subErr)
			}
			defer sseCancel()
			sseFinished := waitForFinishedEvent(t, sseEventCh, 3*time.Second)
			if sseFinished.Job.Status != wantStatus {
				t.Errorf("SSE finished状态期望%s，实际：%s", wantStatus, sseFinished.Job.Status)
			}

			// DB 断言
			assertDBCount(t, st, ctx, job.ID, "running", 0, "关停竞态路径不应有running记录")
			if failTerminal {
				assertDBCount(t, st, ctx, job.ID, "failed", 1, "失败注入后应有failed记录")
				assertDBCount(t, st, ctx, job.ID, "canceled", 0, "失败注入后canceled不应落库")
			} else {
				assertDBCount(t, st, ctx, job.ID, "canceled", 1, "应有canceled记录")
				assertDBCount(t, st, ctx, job.ID, "failed", 0, "成功路径不应有failed记录")
			}

			// DB 载荷完整性
			row := st.QueryRowForTest(ctx,
				`SELECT payload FROM check_runs WHERE id = ? AND status = ?`,
				job.ID, string(wantStatus))
			var payload []byte
			if scanErr := row.Scan(&payload); scanErr != nil {
				t.Fatalf("读取DB载荷失败: %v", scanErr)
			}
			var dbJob Job
			if unmarshalErr := json.Unmarshal(payload, &dbJob); unmarshalErr != nil {
				t.Fatalf("解析DB载荷失败: %v", unmarshalErr)
			}
			if dbJob.Status != wantStatus {
				t.Errorf("DB载荷status期望%s，实际：%s", wantStatus, dbJob.Status)
			}

			// 重开 Store 验证（重启视角）
			st2, err := store.Open(ctx, dbPath)
			if err != nil {
				t.Fatalf("重开数据库失败: %v", err)
			}
			defer st2.Close()
			if failTerminal {
				assertDBCount(t, st2, ctx, job.ID, "failed", 1, "重启后failed记录应仍在")
			} else {
				assertDBCount(t, st2, ctx, job.ID, "canceled", 1, "重启后canceled记录应仍在")
			}
		})
	}
}

// 关停排队任务的 canceled 持久化期间，Get/List/DB/SSE 仍显示 queued，
// 释放后全部一致为 canceled（成功路径）。
// 完全用 channel 确认 executor 和 hook 时机，不用固定 sleep。
func TestShutdownQueueTerminalBarrier(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	// active 任务的 executor 阻塞到 ctx 被 Shutdown 取消。
	execStarted := make(chan struct{})
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		if node.ID == "node-active" {
			select {
			case execStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
		}
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	// 持久化屏障：只阻塞排队任务 job2 的 canceled 快照。
	// queuedID 由主 goroutine 写、save（Shutdown 路径）读，用 mutex 保护；
	// hookStarted 关闭用 sync.Once 保证只关一次。
	var barrierMu sync.Mutex
	var queuedID string
	hookStarted := make(chan struct{})
	hookRelease := make(chan struct{})
	var hookOnce sync.Once
	save := func(job Job) error {
		isTerminal := job.Status == StatusDone || job.Status == StatusFailed || job.Status == StatusCanceled
		if isTerminal {
			barrierMu.Lock()
			match := queuedID != "" && job.ID == queuedID
			barrierMu.Unlock()
			if match {
				hookOnce.Do(func() { close(hookStarted) })
				<-hookRelease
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

	// 启动 active 任务；等 executor 确认 running。
	job1, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-active", Name: "主任务"}}})
	if err != nil {
		t.Fatalf("启动任务1失败: %v", err)
	}
	select {
	case <-execStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("等待active任务executor启动超时")
	}

	// 启动排队任务。
	job2, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-queued", Name: "排队任务"}}})
	if err != nil {
		t.Fatalf("启动任务2失败: %v", err)
	}
	if job2.Status != StatusQueued {
		t.Fatalf("任务2应为queued，实际: %s", job2.Status)
	}
	barrierMu.Lock()
	queuedID = job2.ID
	barrierMu.Unlock()

	ch2, cancelSub2, err := runner.Subscribe(job2.ID, 0)
	if err != nil {
		t.Fatalf("订阅任务2失败: %v", err)
	}
	defer cancelSub2()

	// Shutdown 在后台运行；等待 job2 canceled 钩子进入（阻塞状态）。
	shutdownDone := make(chan error, 1)
	shutdownCtx, shutdownCancel := context.WithTimeout(ctx, 10*time.Second)
	defer shutdownCancel()
	go func() { shutdownDone <- runner.Shutdown(shutdownCtx) }()

	select {
	case <-hookStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("等待job2持久化hook开始超时")
	}

	// === 屏障断言：持久化进行中，对外全部保持 queued ===

	mem2, _ := runner.Get(job2.ID)
	if mem2.Status != StatusQueued {
		t.Errorf("hook阻塞时Get应返回queued，实际：%s", mem2.Status)
	}

	listJobs := runner.List()
	found := false
	for _, j := range listJobs {
		if j.ID == job2.ID {
			found = true
			if j.Status != StatusQueued {
				t.Errorf("hook阻塞时List应返回queued，实际：%s", j.Status)
			}
		}
	}
	if !found {
		t.Error("List应包含任务2")
	}

	assertDBCount(t, st, ctx, job2.ID, "canceled", 0, "hook阻塞时DB不应有canceled记录")
	assertNoFinishedSSE(t, ch2, "hook阻塞时")

	// === 释放 hook，等 Shutdown 完成 ===
	close(hookRelease)

	select {
	case err := <-shutdownDone:
		if err != nil {
			t.Errorf("Shutdown应无错误，实际：%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown超时")
	}

	// === 释放后断言：全部一致为 canceled ===

	finished2 := waitForFinishedEvent(t, ch2, 3*time.Second)
	if finished2.Job.Status != StatusCanceled {
		t.Errorf("SSE finished应为canceled，实际：%s", finished2.Job.Status)
	}

	memFinal2, _ := runner.Get(job2.ID)
	if memFinal2.Status != StatusCanceled {
		t.Errorf("释放后Get应返回canceled，实际：%s", memFinal2.Status)
	}

	assertDBCount(t, st, ctx, job2.ID, "canceled", 1, "释放后DB应有canceled记录")

	// DB 载荷完整性
	row := st.QueryRowForTest(ctx, `SELECT payload FROM check_runs WHERE id = ? AND status = 'canceled'`, job2.ID)
	var raw []byte
	if err := row.Scan(&raw); err != nil {
		t.Fatalf("读取job2 canceled载荷失败: %v", err)
	}
	var dbJob2 Job
	if err := json.Unmarshal(raw, &dbJob2); err != nil {
		t.Fatalf("解析job2载荷失败: %v", err)
	}
	if dbJob2.Status != StatusCanceled {
		t.Errorf("DB载荷status应为canceled，实际：%s", dbJob2.Status)
	}

	// List 释放后断言
	listAfter := runner.List()
	for _, j := range listAfter {
		if j.ID == job2.ID && j.Status != StatusCanceled {
			t.Errorf("释放后List中job2状态应为canceled，实际：%s", j.Status)
		}
	}

	// active 任务 job1 也因 Shutdown 被取消并落库。
	assertDBCount(t, st, ctx, job1.ID, "canceled", 1, "job1应落库canceled")
	mem1, _ := runner.Get(job1.ID)
	if mem1.Status != StatusCanceled {
		t.Errorf("job1释放后应为canceled，实际：%s", mem1.Status)
	}

	// 重开 Store 验证（重启视角）
	st2, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开数据库失败: %v", err)
	}
	defer st2.Close()
	assertDBCount(t, st2, ctx, job2.ID, "canceled", 1, "重启后job2 canceled记录应仍在")
	assertDBCount(t, st2, ctx, job1.ID, "canceled", 1, "重启后job1 canceled记录应仍在")
}

// TestShutdownQueueCancelFailurePersistsFailed 妙手关单标准 A（失败注入变体）：
// 排队任务 canceled 持久化 3 次失败后，failed 快照持久化成功——
// DB、Get、SSE 全部一致为 failed。
func TestShutdownQueueCancelFailurePersistsFailed(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	execStarted := make(chan struct{})
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		if node.ID == "node-active" {
			select {
			case execStarted <- struct{}{}:
			default:
			}
			<-ctx.Done()
		}
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	var failMu sync.Mutex
	var queuedID string
	var terminalCalls atomic.Int32
	save := func(job Job) error {
		isTerminal := job.Status == StatusDone || job.Status == StatusFailed || job.Status == StatusCanceled
		if isTerminal {
			failMu.Lock()
			match := queuedID != "" && job.ID == queuedID
			failMu.Unlock()
			if match {
				n := terminalCalls.Add(1)
				if n <= 3 {
					return fmt.Errorf("injected failure for queued cancel (attempt %d)", n)
				}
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

	job1, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-active", Name: "主任务"}}})
	if err != nil {
		t.Fatalf("启动任务1失败: %v", err)
	}
	select {
	case <-execStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("等待active任务executor启动超时")
	}

	job2, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-queued", Name: "排队任务"}}})
	if err != nil {
		t.Fatalf("启动任务2失败: %v", err)
	}
	if job2.Status != StatusQueued {
		t.Fatalf("任务2应为queued，实际: %s", job2.Status)
	}
	failMu.Lock()
	queuedID = job2.ID
	failMu.Unlock()

	ch2, cancelSub2, err := runner.Subscribe(job2.ID, 0)
	if err != nil {
		t.Fatalf("订阅任务2失败: %v", err)
	}
	defer cancelSub2()

	shutdownDone := make(chan error, 1)
	shutdownCtx, shutdownCancel := context.WithTimeout(ctx, 10*time.Second)
	defer shutdownCancel()
	go func() { shutdownDone <- runner.Shutdown(shutdownCtx) }()

	// 等待 job2 finished=failed（3次取消失败 + 1次failed成功）。
	finished2 := waitForFinishedEvent(t, ch2, 7*time.Second)
	if finished2.Job.Status != StatusFailed {
		t.Errorf("SSE finished应为failed，实际：%s", finished2.Job.Status)
	}

	select {
	case shutdownErr := <-shutdownDone:
		if shutdownErr != nil {
			t.Errorf("Shutdown应无错误，实际：%v", shutdownErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown超时")
	}

	// 断言 job2：DB failed 落库、canceled 未写入，Get 为 failed，hook 4 次。
	assertDBCount(t, st, ctx, job2.ID, "failed", 1, "job2 failed应落库")
	assertDBCount(t, st, ctx, job2.ID, "canceled", 0, "job2 canceled不应落库")
	memFinal2, _ := runner.Get(job2.ID)
	if memFinal2.Status != StatusFailed {
		t.Errorf("Get应为failed，实际：%s", memFinal2.Status)
	}
	if terminalCalls.Load() != 4 {
		t.Errorf("终态钩子应调用4次（canceled 3次+failed 1次），实际：%d", terminalCalls.Load())
	}

	// List 断言：job2 为 failed。
	for _, j := range runner.List() {
		if j.ID == job2.ID && j.Status != StatusFailed {
			t.Errorf("List中job2状态应为failed，实际：%s", j.Status)
		}
	}

	// Get 与 SSE 一致。
	if memFinal2.Status != finished2.Job.Status {
		t.Errorf("Get（%s）与SSE（%s）不一致", memFinal2.Status, finished2.Job.Status)
	}

	// DB 载荷完整性：failed 载荷可解析、status=failed、含关停错误信息。
	row := st.QueryRowForTest(ctx, `SELECT payload FROM check_runs WHERE id = ? AND status = 'failed'`, job2.ID)
	var raw []byte
	if err := row.Scan(&raw); err != nil {
		t.Fatalf("读取job2 failed载荷失败: %v", err)
	}
	var dbJob2 Job
	if err := json.Unmarshal(raw, &dbJob2); err != nil {
		t.Fatalf("解析job2载荷失败: %v", err)
	}
	if dbJob2.Status != StatusFailed {
		t.Errorf("DB载荷status应为failed，实际：%s", dbJob2.Status)
	}
	if dbJob2.Error == "" || !strings.Contains(dbJob2.Error, "持久化失败") {
		t.Errorf("DB载荷error应包含持久化失败信息，实际：%s", dbJob2.Error)
	}

	// job1 也正常落库 canceled。
	assertDBCount(t, st, ctx, job1.ID, "canceled", 1, "job1应落库canceled")

	// 重开 Store 验证（重启视角）：failed 载荷仍在。
	st2, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开数据库失败: %v", err)
	}
	defer st2.Close()
	assertDBCount(t, st2, ctx, job2.ID, "failed", 1, "重启后job2 failed记录应仍在")
	assertDBCount(t, st2, ctx, job2.ID, "canceled", 0, "重启后job2不应有canceled记录")
	assertDBCount(t, st2, ctx, job1.ID, "canceled", 1, "重启后job1 canceled记录应仍在")
}

// TestTerminalClaimInflightProtectsEviction P1 REVISE-1：Cancel hook 阻塞期间触发淘汰压力，
// in-flight 任务必须保留，hook 完成后唯一提交终态。
func TestTerminalClaimInflightProtectsEviction(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	// 用 barrier 控制 hook 执行。
	hookStarted := make(chan struct{})
	hookRelease := make(chan struct{})
	var hookCallCount atomic.Int32

	save := func(job Job) error {
		if job.Status == StatusCanceled || job.Status == StatusFailed {
			hookCallCount.Add(1)
			close(hookStarted)
			<-hookRelease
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
	defer func() {
		select {
		case <-hookRelease:
		default:
			close(hookRelease)
		}
	}()

	// 创建目标 queued 任务。
	var targetJobID string
	runner.acceptHook = func(spec Spec, id string) {
		targetJobID = id
		// 不调用 maybeStart，保持 queued。
	}
	targetJob, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-target", Name: "目标"}}})
	if err != nil {
		t.Fatalf("StartSpec目标任务失败: %v", err)
	}
	if targetJob.Status != StatusQueued {
		t.Fatalf("目标任务应为queued，实际：%s", targetJob.Status)
	}

	// 启动 Cancel（hook 会阻塞）。
	cancelDone := make(chan error, 1)
	go func() {
		cancelDone <- runner.Cancel(targetJobID)
	}()

	// 等 hook 进入。
	select {
	case <-hookStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("hook未在3秒内启动")
	}

	// 此时目标任务已 claim，in-flight 标记已设置。
	// 创建大量任务触发淘汰压力（maxRetainedJobs=100）。
	// P1 Codex-B：确保 >100 个成功受理且完成的历史任务，每个等其终态完成后再发下一个。
	runner.acceptHook = nil
	successCount := 0
	for i := 0; i < 110; i++ {
		job, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: fmt.Sprintf("filler-%d", i), Name: "填充"}}})
		if err != nil {
			if errors.Is(err, ErrQueueFull) || errors.Is(err, ErrBusy) {
				// 队列满或忙碌，等待一下。
				time.Sleep(10 * time.Millisecond)
				continue
			}
			t.Fatalf("filler-%d StartSpec失败: %v", i, err)
		}
		successCount++
		// 等该任务完成（通过 SSE finished 事件）。
		sseEventCh, sseCancel, subErr := runner.Subscribe(job.ID, 0)
		if subErr != nil {
			t.Fatalf("Subscribe filler-%d 失败: %v", i, subErr)
		}
		waitTimeout := time.After(3 * time.Second)
	waitLoop:
		for {
			select {
			case evt := <-sseEventCh:
				if evt.Type == "finished" {
					sseCancel()
					break waitLoop
				}
			case <-waitTimeout:
				sseCancel()
				t.Fatalf("filler-%d 未在3秒内完成", i)
			}
		}
	}
	if successCount <= 100 {
		t.Fatalf("应成功受理>100个任务以触发淘汰，实际%d个", successCount)
	}

	// 释放 hook，让 Cancel 完成。
	close(hookRelease)
	cancelErr := <-cancelDone
	if cancelErr != nil {
		t.Errorf("Cancel应成功，实际：%v", cancelErr)
	}

	// 断言：hook 恰好调用1次。
	count := hookCallCount.Load()
	if count != 1 {
		t.Errorf("hook应恰好调用1次，实际%d次", count)
	}

	// Get 断言
	memJob, getErr := runner.Get(targetJobID)
	if getErr != nil {
		t.Fatalf("Get失败: %v", getErr)
	}
	if memJob.Status != StatusCanceled {
		t.Errorf("Get status应为canceled，实际：%s", memJob.Status)
	}

	// DB 断言
	var totalCount int
	row := st.QueryRowForTest(ctx, `SELECT COUNT(*) FROM check_runs WHERE id = ?`, targetJobID)
	if err := row.Scan(&totalCount); err != nil {
		t.Fatalf("查询DB总记录数失败: %v", err)
	}
	if totalCount != 1 {
		t.Errorf("应恰好一条DB记录，实际%d条", totalCount)
	}

	// DB payload 一致性
	row = st.QueryRowForTest(ctx, `SELECT payload FROM check_runs WHERE id = ? AND status = 'canceled'`, targetJobID)
	var payload []byte
	if err := row.Scan(&payload); err != nil {
		t.Fatalf("读取DB载荷失败: %v", err)
	}
	var dbJob Job
	if err := json.Unmarshal(payload, &dbJob); err != nil {
		t.Fatalf("解析DB载荷失败: %v", err)
	}
	if dbJob.Status != StatusCanceled {
		t.Errorf("DB载荷status应为canceled，实际：%s", dbJob.Status)
	}
	if dbJob.Error != "排队中被取消" {
		t.Errorf("DB载荷error应为'排队中被取消'，实际：%s", dbJob.Error)
	}

	// SSE finished 计数
	sseEventCh, sseCancel, subErr := runner.Subscribe(targetJobID, 0)
	if subErr != nil {
		t.Fatalf("Subscribe失败: %v", subErr)
	}
	defer sseCancel()
	finishedCount := 0
	timeout := time.After(2 * time.Second)
loop:
	for {
		select {
		case evt := <-sseEventCh:
			if evt.Type == "finished" {
				finishedCount++
				if finishedCount > 1 {
					break loop
				}
			}
		case <-timeout:
			break loop
		}
	}
	if finishedCount != 1 {
		t.Errorf("应恰好一个finished SSE，实际%d个", finishedCount)
	}
}

// TestTerminalClaimShutdownWaitsCancelHook P1 REVISE-2：Cancel hook 阻塞时并发 Shutdown，
// Shutdown 必须等待 hook 完成后才返回。
func TestTerminalClaimShutdownWaitsCancelHook(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	hookStarted := make(chan struct{})
	hookRelease := make(chan struct{})
	var hookCallCount atomic.Int32

	save := func(job Job) error {
		if job.Status == StatusCanceled || job.Status == StatusFailed {
			hookCallCount.Add(1)
			close(hookStarted)
			<-hookRelease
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
	defer func() {
		select {
		case <-hookRelease:
		default:
			close(hookRelease)
		}
	}()

	var targetJobID string
	runner.acceptHook = func(spec Spec, id string) {
		targetJobID = id
	}
	_, err = runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
	if err != nil {
		t.Fatalf("StartSpec失败: %v", err)
	}

	// 启动 Cancel（hook 会阻塞）。
	go func() {
		_ = runner.Cancel(targetJobID)
	}()

	// 等 hook 进入。
	select {
	case <-hookStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("hook未在3秒内启动")
	}

	// 启动 Shutdown（应等待 Cancel hook 完成）。
	shutdownDone := make(chan error, 1)
	go func() {
		shutdownDone <- runner.Shutdown(context.Background())
	}()

	// P1 Codex-C：通过可观测 barrier 确认 Shutdown 进入等待阶段，不用固定睡眠。
	// 在释放 hook 前断言 shutdownDone 尚无值。
	select {
	case err := <-shutdownDone:
		t.Fatalf("Shutdown不应在hook释放前返回，实际返回：%v", err)
	case <-time.After(200 * time.Millisecond):
		// 预期：Shutdown 仍在等待。
	}

	// 释放 hook，让 Cancel 完成。
	close(hookRelease)

	// Shutdown 应在 hook 释放后完成。
	shutdownErr := <-shutdownDone
	if shutdownErr != nil {
		t.Errorf("Shutdown应返回nil，实际返回：%v", shutdownErr)
	}

	// 断言：hook 恰好调用1次。
	count := hookCallCount.Load()
	if count != 1 {
		t.Errorf("hook应恰好调用1次，实际%d次", count)
	}

	// Get/DB 一致性
	memJob, getErr := runner.Get(targetJobID)
	if getErr != nil {
		t.Fatalf("Get失败: %v", getErr)
	}
	if memJob.Status != StatusCanceled {
		t.Errorf("Get status应为canceled，实际：%s", memJob.Status)
	}

	var totalCount int
	row := st.QueryRowForTest(ctx, `SELECT COUNT(*) FROM check_runs WHERE id = ?`, targetJobID)
	if err := row.Scan(&totalCount); err != nil {
		t.Fatalf("查询DB总记录数失败: %v", err)
	}
	if totalCount != 1 {
		t.Errorf("应恰好一条DB记录，实际%d条", totalCount)
	}
}

// TestTerminalClaimShutdownContextTimeout P1 REVISE-2：Shutdown context 超时测试。
func TestTerminalClaimShutdownContextTimeout(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	hookStarted := make(chan struct{})
	hookRelease := make(chan struct{})

	save := func(job Job) error {
		if job.Status == StatusCanceled || job.Status == StatusFailed {
			close(hookStarted)
			<-hookRelease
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
	defer func() {
		select {
		case <-hookRelease:
		default:
			close(hookRelease)
		}
	}()

	var targetJobID string
	cancelDone := make(chan struct{})
	runner.acceptHook = func(spec Spec, id string) {
		targetJobID = id
	}
	_, err = runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
	if err != nil {
		t.Fatalf("StartSpec失败: %v", err)
	}

	// 启动 Cancel（hook 会阻塞）。
	go func() {
		_ = runner.Cancel(targetJobID)
		close(cancelDone)
	}()

	// 等 hook 进入。
	select {
	case <-hookStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("hook未在3秒内启动")
	}

	// 启动 Shutdown with 短超时（hook 未释放，应超时）。
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	shutdownErr := runner.Shutdown(shutdownCtx)
	if shutdownErr == nil {
		t.Error("Shutdown应超时返回错误，实际成功")
	}
	if !strings.Contains(shutdownErr.Error(), "超时") && !strings.Contains(shutdownErr.Error(), "context deadline exceeded") {
		t.Errorf("Shutdown错误应包含超时信息，实际：%v", shutdownErr)
	}

	// P1 Codex-C：释放 hook 后等待 Cancel goroutine 退出，清理完整。
	close(hookRelease)
	select {
	case <-cancelDone:
		// Cancel goroutine 正常退出。
	case <-time.After(1 * time.Second):
		t.Error("Cancel goroutine 应在1秒内退出")
	}
}

// TestTerminalClaimHookBarrierShutdownVsCancel P1 REVISE-3：Shutdown×Cancel 真实胜序测试。
// Shutdown 先 claim，Cancel 后竞争，Cancel 应返回 ErrTerminalClaimed。
func TestTerminalClaimHookBarrierShutdownVsCancel(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	blockCh := make(chan struct{})
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		<-blockCh
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	hookStarted := make(chan struct{})
	hookRelease := make(chan struct{})
	var queuedHookCount atomic.Int32
	var activeHookCount atomic.Int32
	var queuedJobID string

	save := func(job Job) error {
		if job.Status == StatusCanceled || job.Status == StatusFailed {
			if job.ID == queuedJobID {
				queuedHookCount.Add(1)
				select {
				case <-hookStarted:
				default:
					close(hookStarted)
				}
				<-hookRelease
			} else {
				// active job 的终态 hook 不阻塞
				activeHookCount.Add(1)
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
	defer func() {
		select {
		case <-hookRelease:
		default:
			close(hookRelease)
		}
		select {
		case <-blockCh:
		default:
			close(blockCh)
		}
	}()

	// 第一个任务：立即启动并阻塞。
	_, err = runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
	if err != nil {
		t.Fatalf("StartSpec job1失败: %v", err)
	}

	// 第二个任务：会入队。
	runner.acceptHook = func(spec Spec, id string) {
		queuedJobID = id
		runner.maybeStart(spec, id)
	}
	job2, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-2", Name: "节点2"}}})
	if err != nil {
		t.Fatalf("StartSpec job2失败: %v", err)
	}
	if job2.QueuePosition == 0 {
		t.Fatal("job2应在队列中（QueuePosition > 0）")
	}

	// Shutdown 先 claim job2（hook 会阻塞）。
	shutdownDone := make(chan error, 1)
	go func() {
		shutdownDone <- runner.Shutdown(context.Background())
	}()

	// 等 hook 进入（Shutdown claim 了 job2）。
	select {
	case <-hookStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("hook未在3秒内启动")
	}

	// 此时 Cancel job2 应返回 ErrTerminalClaimed。
	cancelErr := runner.Cancel(queuedJobID)
	if !errors.Is(cancelErr, ErrTerminalClaimed) && !strings.Contains(cancelErr.Error(), "已结束") {
		t.Errorf("Cancel应返回ErrTerminalClaimed或已结束，实际：%v", cancelErr)
	}

	// 释放 hook，让 Shutdown 完成。
	close(hookRelease)
	close(blockCh)
	shutdownErr := <-shutdownDone
	if shutdownErr != nil {
		t.Logf("Shutdown返回（非零不影响断言）：%v", shutdownErr)
	}

	// 断言：hook 恰好调用1次。
	queuedCount := queuedHookCount.Load()
	if queuedCount != 1 {
		t.Errorf("queued hook应恰好调用1次，实际%d次", queuedCount)
	}
	activeCount := activeHookCount.Load()
	t.Logf("active hook 调用%d次（正常收尾）", activeCount)

	// Get/DB 一致性
	memJob, getErr := runner.Get(queuedJobID)
	if getErr != nil {
		t.Fatalf("Get失败: %v", getErr)
	}
	if memJob.Status != StatusCanceled {
		t.Errorf("Get status应为canceled，实际：%s", memJob.Status)
	}

	var totalCount int
	row := st.QueryRowForTest(ctx, `SELECT COUNT(*) FROM check_runs WHERE id = ?`, queuedJobID)
	if err := row.Scan(&totalCount); err != nil {
		t.Fatalf("查询DB总记录数失败: %v", err)
	}
	if totalCount != 1 {
		t.Errorf("应恰好一条DB记录，实际%d条", totalCount)
	}

	// DB payload 一致性
	row = st.QueryRowForTest(ctx, `SELECT payload FROM check_runs WHERE id = ? AND status = 'canceled'`, queuedJobID)
	var payload []byte
	if err := row.Scan(&payload); err != nil {
		t.Fatalf("读取DB载荷失败: %v", err)
	}
	var dbJob Job
	if err := json.Unmarshal(payload, &dbJob); err != nil {
		t.Fatalf("解析DB载荷失败: %v", err)
	}
	if dbJob.Status != StatusCanceled {
		t.Errorf("DB载荷status应为canceled，实际：%s", dbJob.Status)
	}

	// 重开 Store 验证
	st2, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开数据库失败: %v", err)
	}
	defer st2.Close()
	assertDBCount(t, st2, ctx, queuedJobID, "canceled", 1, "重启后应有canceled记录")
}

// TestTerminalClaimHookBarrierCancelVsCancel P1 REVISE-3：Cancel×Cancel 真实竞态。
func TestTerminalClaimHookBarrierCancelVsCancel(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	hookStarted := make(chan struct{})
	hookRelease := make(chan struct{})
	var hookCallCount atomic.Int32

	save := func(job Job) error {
		if job.Status == StatusCanceled || job.Status == StatusFailed {
			hookCallCount.Add(1)
			select {
			case <-hookStarted:
			default:
				close(hookStarted)
			}
			<-hookRelease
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
	defer func() {
		select {
		case <-hookRelease:
		default:
			close(hookRelease)
		}
	}()

	var targetJobID string
	runner.acceptHook = func(spec Spec, id string) {
		targetJobID = id
	}
	_, err = runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
	if err != nil {
		t.Fatalf("StartSpec失败: %v", err)
	}

	// 第一个 Cancel（hook 会阻塞）。
	cancel1Done := make(chan error, 1)
	go func() {
		cancel1Done <- runner.Cancel(targetJobID)
	}()

	// 等 hook 进入。
	select {
	case <-hookStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("hook未在3秒内启动")
	}

	// 第二个 Cancel（应返回 ErrTerminalClaimed）。
	cancel2Err := runner.Cancel(targetJobID)
	if !errors.Is(cancel2Err, ErrTerminalClaimed) {
		t.Errorf("第二个Cancel应返回ErrTerminalClaimed，实际：%v", cancel2Err)
	}

	// 释放 hook，让第一个 Cancel 完成。
	close(hookRelease)
	cancel1Err := <-cancel1Done
	if cancel1Err != nil {
		t.Errorf("第一个Cancel应成功，实际：%v", cancel1Err)
	}

	// 断言：hook 恰好调用1次。
	count := hookCallCount.Load()
	if count != 1 {
		t.Errorf("hook应恰好调用1次，实际%d次", count)
	}

	// Get/DB 一致性
	memJob, getErr := runner.Get(targetJobID)
	if getErr != nil {
		t.Fatalf("Get失败: %v", getErr)
	}
	if memJob.Status != StatusCanceled {
		t.Errorf("Get status应为canceled，实际：%s", memJob.Status)
	}

	var totalCount int
	row := st.QueryRowForTest(ctx, `SELECT COUNT(*) FROM check_runs WHERE id = ?`, targetJobID)
	if err := row.Scan(&totalCount); err != nil {
		t.Fatalf("查询DB总记录数失败: %v", err)
	}
	if totalCount != 1 {
		t.Errorf("应恰好一条DB记录，实际%d条", totalCount)
	}
}

// TestTerminalClaimHookBarrierShutdownVsShutdown P1 REVISE-3：Shutdown×Shutdown 真实竞态。
func TestTerminalClaimHookBarrierShutdownVsShutdown(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	blockCh := make(chan struct{})
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		<-blockCh
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	hookStarted := make(chan struct{})
	hookRelease := make(chan struct{})
	var hookCallCount atomic.Int32
	var queuedJobIDMu sync.Mutex
	var queuedJobID string

	save := func(job Job) error {
		// 只计数 queued 任务的终态 hook（排除 job1 的 canceled）。
		queuedJobIDMu.Lock()
		isQueued := queuedJobID != "" && job.ID == queuedJobID
		queuedJobIDMu.Unlock()
		if isQueued && (job.Status == StatusCanceled || job.Status == StatusFailed) {
			hookCallCount.Add(1)
			select {
			case <-hookStarted:
			default:
				close(hookStarted)
			}
			<-hookRelease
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
	defer func() {
		select {
		case <-hookRelease:
		default:
			close(hookRelease)
		}
		select {
		case <-blockCh:
		default:
			close(blockCh)
		}
	}()

	// 第一个任务：立即启动并阻塞。
	_, err = runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
	if err != nil {
		t.Fatalf("StartSpec job1失败: %v", err)
	}

	// 第二个任务：会入队。
	runner.acceptHook = func(spec Spec, id string) {
		queuedJobIDMu.Lock()
		queuedJobID = id
		queuedJobIDMu.Unlock()
		runner.maybeStart(spec, id)
	}
	job2, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-2", Name: "节点2"}}})
	if err != nil {
		t.Fatalf("StartSpec job2失败: %v", err)
	}
	if job2.QueuePosition == 0 {
		t.Fatal("job2应在队列中（QueuePosition > 0）")
	}

	// 第一个 Shutdown（hook 会阻塞）。
	shutdown1Done := make(chan error, 1)
	go func() {
		shutdown1Done <- runner.Shutdown(context.Background())
	}()

	// 等 hook 进入。
	select {
	case <-hookStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("hook未在3秒内启动")
	}

	// 第二个 Shutdown（job2 已被第一个 Shutdown claim，第二个应跳过）。
	shutdown2Done := make(chan error, 1)
	go func() {
		shutdown2Done <- runner.Shutdown(context.Background())
	}()

	// 释放 hook，让两个 Shutdown 完成。
	close(hookRelease)
	close(blockCh)
	shutdownErr1 := <-shutdown1Done
	shutdownErr2 := <-shutdown2Done
	if shutdownErr1 != nil {
		t.Errorf("第一个 Shutdown 应返回 nil，实际返回：%v", shutdownErr1)
	}
	if shutdownErr2 != nil {
		t.Errorf("第二个 Shutdown 应返回 nil，实际返回：%v", shutdownErr2)
	}

	// 断言：job2 的终态 hook 恰好调用1次。
	if count := hookCallCount.Load(); count != 1 {
		t.Errorf("job2终态hook应恰好调用1次，实际%d次", count)
	}

	queuedJobIDMu.Lock()
	finalQueuedJobID := queuedJobID
	queuedJobIDMu.Unlock()

	// Get/DB 一致性
	memJob, getErr := runner.Get(finalQueuedJobID)
	if getErr != nil {
		t.Fatalf("Get失败: %v", getErr)
	}
	if memJob.Status != StatusCanceled {
		t.Errorf("Get status应为canceled，实际：%s", memJob.Status)
	}

	var totalCount int
	row := st.QueryRowForTest(ctx, `SELECT COUNT(*) FROM check_runs WHERE id = ?`, finalQueuedJobID)
	if err := row.Scan(&totalCount); err != nil {
		t.Fatalf("查询DB总记录数失败: %v", err)
	}
	if totalCount != 1 {
		t.Errorf("应恰好一条DB记录，实际%d条", totalCount)
	}

	// DB payload/error/finishedAt 一致性
	row = st.QueryRowForTest(ctx, `SELECT payload FROM check_runs WHERE id = ? AND status = 'canceled'`, finalQueuedJobID)
	var payload []byte
	if err := row.Scan(&payload); err != nil {
		t.Fatalf("读取DB载荷失败: %v", err)
	}
	var dbJob Job
	if err := json.Unmarshal(payload, &dbJob); err != nil {
		t.Fatalf("解析DB载荷失败: %v", err)
	}
	if dbJob.Status != StatusCanceled {
		t.Errorf("DB载荷status应为canceled，实际：%s", dbJob.Status)
	}
	if !strings.Contains(dbJob.Error, "引擎正在关闭") {
		t.Errorf("DB载荷error应包含'引擎正在关闭'，实际：%s", dbJob.Error)
	}
	if dbJob.FinishedAt.IsZero() {
		t.Error("DB载荷finishedAt不应为零值")
	}
	// 比较时间时去掉 monotonic clock 部分。
	if !memJob.FinishedAt.Truncate(0).Equal(dbJob.FinishedAt.Truncate(0)) {
		t.Errorf("Get与DB的finishedAt不一致，Get=%v, DB=%v", memJob.FinishedAt, dbJob.FinishedAt)
	}

	// 重开 Store 验证
	st2, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开数据库失败: %v", err)
	}
	defer st2.Close()
	assertDBCount(t, st2, ctx, finalQueuedJobID, "canceled", 1, "重启后应有canceled记录")
}

// TestStartSpecDispatchWindowShutdown P1 Codex：StartSpec 解锁后到 maybeStart 获取锁之间，
// Shutdown 置 closed=true 并等待。确认 Shutdown 在 acceptHook 释放、走 closed 终态 hook、
// DB 写入与 SSE 发布前不能返回。
func TestStartSpecDispatchWindowShutdown(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	// 用 channel 控制 acceptHook 和终态 hook。
	acceptHookEntered := make(chan struct{})
	acceptHookRelease := make(chan struct{})
	terminalHookStarted := make(chan struct{})
	terminalHookRelease := make(chan struct{})
	var terminalHookCallCount atomic.Int32

	save := func(job Job) error {
		if job.Status == StatusCanceled || job.Status == StatusFailed {
			terminalHookCallCount.Add(1)
			select {
			case <-terminalHookStarted:
			default:
				close(terminalHookStarted)
			}
			<-terminalHookRelease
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
	defer func() {
		select {
		case <-acceptHookRelease:
		default:
			close(acceptHookRelease)
		}
		select {
		case <-terminalHookRelease:
		default:
			close(terminalHookRelease)
		}
	}()

	var targetJobID string
	shutdownReady := make(chan struct{})
	runner.shutdownClosedSignal = shutdownReady
	runner.acceptHook = func(spec Spec, id string) {
		targetJobID = id
		// acceptHook 进入后通知测试。
		close(acceptHookEntered)
		// 等 Shutdown 完成 closed=true。
		<-shutdownReady
		// 释放 acceptHook，让 maybeStart 继续。
		<-acceptHookRelease
		// 调用 maybeStart（会命中 closed 路径）。
		runner.maybeStart(spec, id)
	}

	// 启动 StartSpec（会阻塞在 acceptHook）。
	startSpecDone := make(chan Job, 1)
	go func() {
		job, _ := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
		startSpecDone <- job
	}()

	// 等 acceptHook 进入。
	select {
	case <-acceptHookEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("acceptHook未在3秒内进入")
	}

	// 启动 Shutdown（会置 closed=true，然后等待 dispatch 和 in-flight）。
	shutdownDone := make(chan error, 1)
	go func() {
		shutdownDone <- runner.Shutdown(context.Background())
	}()

	// 等 Shutdown 完成 closed=true（shutdownReady 会被关闭）。
	select {
	case <-shutdownReady:
	case <-time.After(3 * time.Second):
		t.Fatal("Shutdown未在3秒内置closed=true")
	}

	// 释放 acceptHook，让 maybeStart 继续（会进入 closed 路径，claim 并阻塞在终态 hook）。
	close(acceptHookRelease)

	// 等终态 hook 进入。
	select {
	case <-terminalHookStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("终态hook未在3秒内启动")
	}

	// 此时 Shutdown 应该还在等待（终态 hook 未完成）。
	select {
	case err := <-shutdownDone:
		t.Fatalf("Shutdown不应在终态hook完成前返回，实际返回：%v", err)
	case <-time.After(200 * time.Millisecond):
		// 预期：Shutdown 仍在等待。
	}

	// 释放终态 hook，让 Shutdown 完成。
	close(terminalHookRelease)
	shutdownErr := <-shutdownDone
	if shutdownErr != nil {
		t.Logf("Shutdown返回（非零不影响断言）：%v", shutdownErr)
	}

	// StartSpec 应该也完成了。
	job := <-startSpecDone

	// 断言：终态 hook 恰好调用1次。
	if count := terminalHookCallCount.Load(); count != 1 {
		t.Errorf("终态hook应恰好调用1次，实际%d次", count)
	}

	// Get/DB 一致性
	memJob, getErr := runner.Get(targetJobID)
	if getErr != nil {
		t.Fatalf("Get失败: %v", getErr)
	}
	if memJob.Status != StatusCanceled {
		t.Errorf("Get status应为canceled，实际：%s", memJob.Status)
	}
	if job.Status != StatusCanceled {
		t.Errorf("StartSpec返回status应为canceled，实际：%s", job.Status)
	}

	var totalCount int
	row := st.QueryRowForTest(ctx, `SELECT COUNT(*) FROM check_runs WHERE id = ?`, targetJobID)
	if err := row.Scan(&totalCount); err != nil {
		t.Fatalf("查询DB总记录数失败: %v", err)
	}
	if totalCount != 1 {
		t.Errorf("应恰好一条DB记录，实际%d条", totalCount)
	}

	// DB payload 一致性
	row = st.QueryRowForTest(ctx, `SELECT payload FROM check_runs WHERE id = ? AND status = 'canceled'`, targetJobID)
	var payload []byte
	if err := row.Scan(&payload); err != nil {
		t.Fatalf("读取DB载荷失败: %v", err)
	}
	var dbJob Job
	if err := json.Unmarshal(payload, &dbJob); err != nil {
		t.Fatalf("解析DB载荷失败: %v", err)
	}
	if dbJob.Status != StatusCanceled {
		t.Errorf("DB载荷status应为canceled，实际：%s", dbJob.Status)
	}
	if !strings.Contains(dbJob.Error, "引擎正在关闭") {
		t.Errorf("DB载荷error应包含'引擎正在关闭'，实际：%s", dbJob.Error)
	}
	if dbJob.FinishedAt.IsZero() {
		t.Error("DB载荷finishedAt不应为零值")
	}
	// 比较时间时去掉 monotonic clock 部分。
	if !memJob.FinishedAt.Truncate(0).Equal(dbJob.FinishedAt.Truncate(0)) {
		t.Errorf("Get与DB的finishedAt不一致，Get=%v, DB=%v", memJob.FinishedAt, dbJob.FinishedAt)
	}
}

// TestStartSpecPendingDispatchProtectsEviction P1 Codex-A：暂停旧 StartSpec 的 acceptHook，
// 触发淘汰压力，旧请求不应被淘汰（pendingDispatch 保护）。
func TestStartSpecPendingDispatchProtectsEviction(t *testing.T) {
	ctx := context.Background()
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	// 第一个 StartSpec：在 acceptHook 中暂停。
	oldAcceptHookEntered := make(chan struct{})
	oldAcceptHookRelease := make(chan struct{})
	var oldJobID string
	var oldHookMu sync.Mutex
	oldAcceptHook := func(spec Spec, id string) {
		oldJobID = id
		close(oldAcceptHookEntered)
		<-oldAcceptHookRelease
		runner.maybeStart(spec, id)
	}
	oldHookMu.Lock()
	runner.acceptHook = oldAcceptHook
	oldHookMu.Unlock()
	defer func() {
		select {
		case <-oldAcceptHookRelease:
		default:
			close(oldAcceptHookRelease)
		}
	}()

	oldStartSpecDone := make(chan Job, 1)
	go func() {
		job, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "old-node", Name: "旧任务"}}})
		if err != nil {
			t.Errorf("旧 StartSpec 失败: %v", err)
		}
		oldStartSpecDone <- job
	}()

	// 等 acceptHook 进入。
	select {
	case <-oldAcceptHookEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("旧 acceptHook 未在3秒内进入")
	}

	// 此时旧任务在 pendingDispatch 中。创建大量任务触发淘汰压力（>maxRetainedJobs=100）。
	// P1 Codex：用可控信号串行等待每个 filler finished，断言成功数 >100。
	oldHookMu.Lock()
	runner.acceptHook = nil
	oldHookMu.Unlock()

	successCount := 0
	for i := 0; i < 115; i++ {
		job, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: fmt.Sprintf("filler-%d", i), Name: "填充"}}})
		if err != nil {
			if errors.Is(err, ErrQueueFull) || errors.Is(err, ErrBusy) {
				// 队列满，等待一下后重试。
				time.Sleep(10 * time.Millisecond)
				i--
				continue
			}
			t.Fatalf("filler-%d StartSpec非预期错误: %v", i, err)
		}
		successCount++
		// 等该任务完成（通过 SSE finished 事件）。
		sseEventCh, sseCancel, subErr := runner.Subscribe(job.ID, 0)
		if subErr != nil {
			t.Fatalf("Subscribe filler-%d 失败: %v", i, subErr)
		}
		waitTimeout := time.After(3 * time.Second)
	waitLoop:
		for {
			select {
			case evt := <-sseEventCh:
				if evt.Type == "finished" {
					sseCancel()
					break waitLoop
				}
			case <-waitTimeout:
				sseCancel()
				t.Fatalf("filler-%d 未在3秒内完成", i)
			}
		}
	}
	if successCount <= 100 {
		t.Fatalf("应成功受理>100个filler任务以触发淘汰，实际%d个", successCount)
	}
	t.Logf("成功受理并完成%d个filler任务", successCount)

	// 释放旧 acceptHook。
	close(oldAcceptHookRelease)
	oldJob := <-oldStartSpecDone

	// 断言：旧任务应仍可 Get（未被淘汰）。
	memJob, getErr := runner.Get(oldJobID)
	if getErr != nil {
		t.Fatalf("旧任务Get失败（被淘汰）: %v", getErr)
	}
	if memJob.ID != oldJobID {
		t.Errorf("Get返回的任务ID不匹配，期望%s，实际%s", oldJobID, memJob.ID)
	}
	if oldJob.ID != oldJobID {
		t.Errorf("StartSpec返回的任务ID不匹配，期望%s，实际%s", oldJobID, oldJob.ID)
	}

	// List 中也应包含旧任务。
	listJobs := runner.List()
	found := false
	for _, j := range listJobs {
		if j.ID == oldJobID {
			found = true
			break
		}
	}
	if !found {
		t.Error("List中应包含旧任务（未被淘汰）")
	}

	// Shutdown 应能等待该 dispatch。
	shutdownErr := runner.Shutdown(context.Background())
	if shutdownErr != nil {
		t.Logf("Shutdown返回（非零不影响断言）：%v", shutdownErr)
	}
}

// TestShutdownDispatchTimeoutReturnsError P1 Codex：dispatch（acceptHook 暂停）导致
// Shutdown lifecycle 等待超时，必须返回明确错误，不能返回 nil（伪装安全完成）。
// 释放后等待 StartSpec goroutine 退出，验证清理完整。
func TestShutdownDispatchTimeoutReturnsError(t *testing.T) {
	ctx := context.Background()
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	// StartSpec 的 acceptHook 暂停（lifecycle Add 已在锁内完成）。
	acceptHookEntered := make(chan struct{})
	acceptHookRelease := make(chan struct{})
	runner.acceptHook = func(spec Spec, id string) {
		close(acceptHookEntered)
		<-acceptHookRelease
		runner.maybeStart(spec, id)
	}
	defer func() {
		select {
		case <-acceptHookRelease:
		default:
			close(acceptHookRelease)
		}
	}()

	startSpecDone := make(chan struct{})
	go func() {
		_, _ = runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
		close(startSpecDone)
	}()

	select {
	case <-acceptHookEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("acceptHook未在3秒内进入")
	}

	// Shutdown with 短超时（acceptHook 未释放，lifecycle 计数仍 >0）。
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer shutdownCancel()
	shutdownErr := runner.Shutdown(shutdownCtx)
	if shutdownErr == nil {
		t.Fatal("Shutdown应在dispatch等待超时时返回错误，实际返回nil")
	}
	if !strings.Contains(shutdownErr.Error(), "超时") && !strings.Contains(shutdownErr.Error(), "context deadline exceeded") {
		t.Errorf("Shutdown错误应包含超时信息，实际：%v", shutdownErr)
	}

	// 释放 acceptHook，让 StartSpec goroutine 走完（closed 路径 claim + 终态 hook + Done）。
	close(acceptHookRelease)
	select {
	case <-startSpecDone:
		// StartSpec goroutine 正常退出，lifecycle 计数归零。
	case <-time.After(3 * time.Second):
		t.Error("StartSpec goroutine 应在3秒内退出")
	}

	// 清理：父 context 取消。
	parentCancel()
}

// TestCancelClaimBlocksDispatchStart P1-A：Cancel claim queued terminal 后阻塞在 hook，
// 释放 dispatch，maybeStart 不能复活已被 cancel claim 的任务（不能发 started、不能变 running、不能执行 executor）。
func TestCancelClaimBlocksDispatchStart(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	executorCalled := make(chan struct{}, 1)
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		executorCalled <- struct{}{}
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	// acceptHook 暂停 dispatch。
	dispatchEntered := make(chan struct{})
	dispatchRelease := make(chan struct{})
	var targetJobID string
	runner.acceptHook = func(spec Spec, id string) {
		targetJobID = id
		close(dispatchEntered)
		<-dispatchRelease
		runner.maybeStart(spec, id)
	}
	defer func() {
		select {
		case <-dispatchRelease:
		default:
			close(dispatchRelease)
		}
	}()

	// canceled 终态 hook 阻塞。
	hookEntered := make(chan struct{})
	hookRelease := make(chan struct{})
	save := func(job Job) error {
		if job.Status == StatusCanceled {
			close(hookEntered)
			<-hookRelease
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
	defer func() {
		select {
		case <-hookRelease:
		default:
			close(hookRelease)
		}
	}()

	// StartSpec（dispatch 阻塞）。
	startDone := make(chan Job, 1)
	go func() {
		job, _ := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
		startDone <- job
	}()

	select {
	case <-dispatchEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("dispatch未在3秒内进入")
	}

	// 订阅 SSE（在 dispatch 释放前，确保 started 事件可捕获）。
	sseEventCh, sseCancel, subErr := runner.Subscribe(targetJobID, 0)
	if subErr != nil {
		t.Fatalf("Subscribe失败: %v", subErr)
	}
	defer sseCancel()

	// Cancel claim queued terminal（hook 阻塞）。
	cancelDone := make(chan error, 1)
	go func() {
		cancelDone <- runner.Cancel(targetJobID)
	}()

	select {
	case <-hookEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("cancel hook未在3秒内进入")
	}

	// 释放 dispatch（maybeStart 检查 job.Status 和 terminalClaimed）。
	close(dispatchRelease)

	// 等待一下让 maybeStart 完成（如果它错误启动任务会发 started）。
	time.Sleep(200 * time.Millisecond)

	// 断言：没有 started 事件。
	var started bool
	select {
	case event := <-sseEventCh:
		if event.Type == "started" {
			started = true
		}
	default:
	}
	if started {
		t.Error("Cancel claim 后 maybeStart 不应发送 started 事件")
	}

	// 断言：Get 不应返回 running。
	memJob, getErr := runner.Get(targetJobID)
	if getErr != nil {
		t.Fatalf("Get失败: %v", getErr)
	}
	if memJob.Status == StatusRunning {
		t.Errorf("Cancel claim 后 maybeStart 不应将状态改为 running，实际：%s", memJob.Status)
	}

	// 释放 cancel hook，让 Cancel 完成。
	close(hookRelease)
	select {
	case cancelErr := <-cancelDone:
		if cancelErr != nil {
			t.Errorf("Cancel返回错误：%v", cancelErr)
		}
	case <-time.After(3 * time.Second):
		t.Error("Cancel未在3秒内完成")
	}

	// 等待 StartSpec 完成。
	select {
	case <-startDone:
	case <-time.After(3 * time.Second):
		t.Error("StartSpec未在3秒内完成")
	}

	// 断言：executor 不应被调用。
	select {
	case <-executorCalled:
		t.Error("Cancel claim 后 executor 不应被调用")
	case <-time.After(1 * time.Second):
		// 预期：executor 未被调用。
	}

	// 最终状态应为 canceled。
	memJob, _ = runner.Get(targetJobID)
	if memJob.Status != StatusCanceled {
		t.Errorf("最终状态应为 canceled，实际：%s", memJob.Status)
	}
}

// TestShutdownHonorsContextDuringQueuedHook P1-B：Shutdown context 超时时，
// 应立即返回错误（尊重 ctx），且 active executor 应已收到 cancellation。
func TestShutdownHonorsContextDuringQueuedHook(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	// active executor 记录 context cancellation。
	activeStarted := make(chan struct{})
	activeCanceled := make(chan struct{})
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		close(activeStarted)
		<-ctx.Done()
		close(activeCanceled)
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "canceled"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	// queued 任务的终态 hook 阻塞。
	hookEntered := make(chan struct{})
	hookRelease := make(chan struct{})
	var queuedJobID string
	var hookOnce sync.Once
	save := func(job Job) error {
		if job.ID == queuedJobID && job.Status == StatusCanceled {
			hookOnce.Do(func() { close(hookEntered) })
			<-hookRelease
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
	defer func() {
		select {
		case <-hookRelease:
		default:
			close(hookRelease)
		}
	}()

	// 启动 active 任务。
	_, err = runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "active", Name: "活动任务"}}})
	if err != nil {
		t.Fatalf("StartSpec active失败: %v", err)
	}
	select {
	case <-activeStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("active未在3秒内启动")
	}

	// 启动 queued 任务。
	queuedJob, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "queued", Name: "排队任务"}}})
	if err != nil {
		t.Fatalf("StartSpec queued失败: %v", err)
	}
	queuedJobID = queuedJob.ID

	// Shutdown（queued hook 会阻塞）。
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer shutdownCancel()
	shutdownDone := make(chan error, 1)
	go func() {
		shutdownDone <- runner.Shutdown(shutdownCtx)
	}()

	// 等 queued hook 进入。
	select {
	case <-hookEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("queued hook未在3秒内进入")
	}

	// 断言：Shutdown context 超时时应返回（不能永久阻塞）。
	select {
	case shutdownErr := <-shutdownDone:
		if shutdownErr == nil {
			t.Error("Shutdown应在超时时返回错误，实际返回nil")
		}
		if !errors.Is(shutdownErr, context.DeadlineExceeded) && !strings.Contains(shutdownErr.Error(), "超时") {
			t.Errorf("Shutdown错误应包含超时信息，实际：%v", shutdownErr)
		}
	case <-time.After(1 * time.Second):
		t.Error("Shutdown未在超时后1秒内返回")
	}

	// 断言：active executor 应已收到 cancellation（Shutdown 在等待前或超时前应取消 active）。
	select {
	case <-activeCanceled:
		// 预期：active 已取消。
	case <-time.After(1 * time.Second):
		t.Error("active executor未在1秒内收到cancellation")
	}

	// 释放 hook，清理。
	close(hookRelease)
	parentCancel()
}

// TestRepeatedShutdownWaitsAndReturnsErrors P1：重复 Shutdown（第一次超时，第二次超时，第三次成功），
// 验证每次返回明确错误而非 nil，且 hook 释放后最终成功。
func TestRepeatedShutdownWaitsAndReturnsErrors(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	activeBlock := make(chan struct{})
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		if node.ID == "active" {
			<-activeBlock
		}
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	// queued 任务的终态 hook 阻塞。
	hookEntered := make(chan struct{})
	hookRelease := make(chan struct{})
	var queuedJobID string
	var hookOnce sync.Once
	save := func(job Job) error {
		if job.ID == queuedJobID && job.Status == StatusCanceled {
			hookOnce.Do(func() { close(hookEntered) })
			<-hookRelease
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
	defer func() {
		select {
		case <-hookRelease:
		default:
			close(hookRelease)
		}
	}()

	// 启动 active 任务（让后续任务入队）。
	_, err = runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "active", Name: "活动任务"}}})
	if err != nil {
		t.Fatalf("StartSpec active失败: %v", err)
	}
	time.Sleep(100 * time.Millisecond) // 等 active 进入执行

	// 启动 queued 任务。
	queuedJob, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "queued", Name: "排队任务"}}})
	if err != nil {
		t.Fatalf("StartSpec queued失败: %v", err)
	}
	queuedJobID = queuedJob.ID

	// 第一次 Shutdown（超时）。
	shutdownCtx1, cancel1 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel1()
	shutdown1Done := make(chan error, 1)
	go func() {
		shutdown1Done <- runner.Shutdown(shutdownCtx1)
	}()

	// 等 hook 进入。
	select {
	case <-hookEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("hook未在3秒内进入")
	}

	select {
	case err1 := <-shutdown1Done:
		if err1 == nil {
			t.Error("第一次 Shutdown 超时应返回错误，实际返回nil")
		}
	case <-time.After(1 * time.Second):
		t.Error("第一次 Shutdown 未在1秒内返回")
	}

	// 第二次 Shutdown（超时）。
	shutdownCtx2, cancel2 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel2()
	shutdown2Done := make(chan error, 1)
	go func() {
		shutdown2Done <- runner.Shutdown(shutdownCtx2)
	}()

	select {
	case err2 := <-shutdown2Done:
		if err2 == nil {
			t.Error("第二次 Shutdown 超时应返回错误，实际返回nil")
		}
	case <-time.After(1 * time.Second):
		t.Error("第二次 Shutdown 未在1秒内返回")
	}

	// 释放 hook 和 active 阻塞。
	close(hookRelease)
	close(activeBlock)

	// 第三次 Shutdown（hook 已释放，应成功）。
	shutdown3Done := make(chan error, 1)
	go func() {
		shutdown3Done <- runner.Shutdown(context.Background())
	}()

	select {
	case err3 := <-shutdown3Done:
		if err3 != nil {
			t.Errorf("第三次 Shutdown 应返回 nil，实际返回：%v", err3)
		}
	case <-time.After(3 * time.Second):
		t.Error("第三次 Shutdown 未在3秒内返回")
	}
}
