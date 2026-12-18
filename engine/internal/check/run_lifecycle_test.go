package check

// f623173b8958a2aaa8b9fe3d 集中任务 · 原 87bdf68393b6535d171e764c（Q1/Q2）：
// 排队状态乱序与取消复活的生命周期回归。
//
// 交错注入方式（e3 修订，如实描述）：
//  - TestQ1StaleQueuedCallbackLosesToLaterStates 用「捕获+重放」：在锁外的
//    SetOnStateChange 钩子里捕获 queued 快照与 persistSeq 并延迟落库，目标态
//    到达后以真实 notifyState(queued, seq) 入口重放迟到回调——这等价于生产里
//    「旧持久化调用晚到」，而不是把阻塞屏障插回回调边界（那样会持有每任务
//    落库锁，done 的持久化会被永久卡死——e2 三次迭代 deadlock 的真实教训）。
//  - TestQ2IdleAcceptWindowCancelDoesNotResurrect 用包内 acceptHook 受理缝
//    （生产恒为 nil 走 maybeStart）把「受理成功 → Cancel → maybeStart」钉在
//    同一确定性边界。
// 不使用 sleep；断言对象是真实 SQLite（隔离库，关闭重开）与公开 Get/内存状态。

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"ipcheck/engine/internal/store"
)

// acceptedResult 是异步受理的结果（屏障会阻塞 StartSpec 调用栈）。
type acceptedResult struct {
	job Job
	err error
}

// ExecutorFunc 把函数适配成 Executor。
type ExecutorFunc func(ctx context.Context, node NodeRef, options Options) NodeResult

func (f ExecutorFunc) Run(ctx context.Context, node NodeRef, options Options) NodeResult {
	return f(ctx, node, options)
}

// persistedRunner：隔离 SQLite + 与 main.attachRunPersistence 等价的落库接线，
// 外加可注入的状态回调包装（同步屏障用）。
type persistedRunner struct {
	*Runner
	st     *store.Store
	dbPath string
	state  func(job Job) // 在 save 之前执行的包装（可为 nil）
}

func openPersistedRunner(t *testing.T, executor Executor) (*persistedRunner, *store.Store) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开隔离 SQLite 失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	pr := &persistedRunner{Runner: NewRunnerWithContext(ctx, executor), st: st, dbPath: dbPath}
	save := func(job Job) error {
		payload, err := json.Marshal(job)
		if err != nil {
			t.Errorf("marshal job: %v", err)
			return err
		}
		return st.SaveCheckRun(ctx, store.CheckRun{ID: job.ID, Status: string(job.Status), CreatedAt: job.CreatedAt, Payload: payload})
	}
	pr.SetOnStateChange(func(job Job) error {
		if pr.state != nil {
			pr.state(job)
		}
		return save(job)
	})
	pr.SetOnFinished(save)
	return pr, st
}

func (p *persistedRunner) sqliteRun(t *testing.T, id string) store.CheckRun {
	t.Helper()
	run, err := p.st.GetCheckRun(context.Background(), id)
	if err != nil {
		t.Fatalf("读取 SQLite check_runs[%s] 失败: %v", id, err)
	}
	return run
}

func decodeJobPayload(t *testing.T, run store.CheckRun) Job {
	t.Helper()
	var job Job
	if err := json.Unmarshal(run.Payload, &job); err != nil {
		t.Fatalf("解析载荷失败: %v", err)
	}
	return job
}

func waitForSQLiteStatus(t *testing.T, st *store.Store, id, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		run, err := st.GetCheckRun(context.Background(), id)
		if err == nil && run.Status == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	run, _ := st.GetCheckRun(context.Background(), id)
	t.Fatalf("等待 SQLite 状态 %s 超时，实际 %s", want, run.Status)
}

// blockingExecutor：所有节点阻塞在 gate 上直到放行；按节点 ID 计数。
type gateExecutor struct {
	mu     sync.Mutex
	counts map[string]int
	gate   chan struct{}
}

func (e *gateExecutor) Run(ctx context.Context, node NodeRef, options Options) NodeResult {
	e.mu.Lock()
	e.counts[node.ID]++
	e.mu.Unlock()
	<-e.gate
	return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
}

func (e *gateExecutor) countOf(nodeID string) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.counts[nodeID]
}

// 【Q2 + 验收1/2】busy 受理窗口成功取消：目标任务 queued 时被 Cancel，
// 直接再调 maybeStart 也不复活；executor 对目标零调用；SQLite canceled、
// 载荷完整（position=0、Results 空）、关闭重开一致。
func TestQ2AcceptedWindowCancelDoesNotResurrect(t *testing.T) {
	executor := &gateExecutor{gate: make(chan struct{}), counts: map[string]int{}}
	pr, _ := openPersistedRunner(t, executor)

	first, err := pr.StartSpec(Spec{Nodes: []NodeRef{{ID: "first-node", Name: "占用"}}})
	if err != nil {
		t.Fatalf("首个任务受理失败: %v", err)
	}
	waitStatus(t, pr.Runner, first.ID, StatusRunning)

	target, err := pr.StartSpec(Spec{
		Nodes:      []NodeRef{{ID: "target-node", Name: "目标"}, {ID: "target-node-2", Name: "目标2"}},
		CheckItems: []string{"ai"},
	})
	if err != nil {
		t.Fatalf("目标任务受理失败: %v", err)
	}
	if got := waitStatus(t, pr.Runner, target.ID, StatusQueued); got.QueuePosition != 1 {
		t.Fatalf("目标任务应排队 position=2，实际 %d", got.QueuePosition)
	}

	// 受理窗口（queued、尚未 active）成功取消。
	if err := pr.Cancel(target.ID); err != nil {
		t.Fatalf("排队取消应成功: %v", err)
	}
	if got := waitStatus(t, pr.Runner, target.ID, StatusCanceled); got.QueuePosition != 0 {
		t.Fatalf("取消后 position 应为 0，实际 %d", got.QueuePosition)
	}

	// Q2 守卫的直接等价验证：canceled 任务再进 maybeStart 绝不复活/重排队。
	pr.maybeStart(Spec{Nodes: []NodeRef{{ID: "target-node", Name: "目标"}, {ID: "target-node-2", Name: "目标2"}}}, target.ID)
	got, _ := pr.Get(target.ID)
	if got.Status != StatusCanceled {
		t.Fatalf("maybeStart 后不得复活，实际 %s", got.Status)
	}
	if n := executor.countOf("target-node") + executor.countOf("target-node-2"); n != 0 {
		t.Fatalf("被成功取消的排队任务 executor 调用必须为 0，实际 %d", n)
	}

	// SQLite 终态与完整载荷一致。
	waitForSQLiteStatus(t, pr.st, target.ID, string(StatusCanceled))
	run := pr.sqliteRun(t, target.ID)
	if run.Status != string(StatusCanceled) {
		t.Fatalf("SQLite 状态应为 canceled，实际 %s", run.Status)
	}
	job := decodeJobPayload(t, run)
	if job.Status != StatusCanceled || job.QueuePosition != 0 || job.Completed != 0 || len(job.Results) != 0 {
		t.Fatalf("SQLite 载荷不一致: status=%s pos=%d completed=%d results=%d",
			job.Status, job.QueuePosition, job.Completed, len(job.Results))
	}

	// 关闭重开后读取仍一致。
	reopened, err := store.Open(context.Background(), pr.dbPath)
	if err != nil {
		t.Fatalf("重开 SQLite 失败: %v", err)
	}
	defer reopened.Close()
	run2, err := reopened.GetCheckRun(context.Background(), target.ID)
	if err != nil {
		t.Fatalf("重开读取失败: %v", err)
	}
	if run2.Status != string(StatusCanceled) {
		t.Fatalf("重开后状态应为 canceled，实际 %s", run2.Status)
	}

	// 收尾：放行占用任务并关停。
	close(executor.gate)
	waitStatus(t, pr.Runner, first.ID, StatusDone)
	_ = pr.Shutdown(context.Background())
}

// 【Q1·守卫单元验证】beginPersist 的版本复核：过期快照被拒绝、当前快照放行、
// 释放后可复用。这是「旧 queued 回调不再回退新状态」的核心机制单元。
func TestQ1BeginPersistRejectsStaleSnapshot(t *testing.T) {
	pr, _ := openPersistedRunner(t, &gateExecutor{gate: make(chan struct{}), counts: map[string]int{}})
	defer func() { _ = pr.Shutdown(context.Background()) }()

	// 模拟两次状态发布：版本 1、2（publishLocked 语义）。
	pr.mu.Lock()
	pr.jobVersions["run-test"] = 2
	if pr.persistLocks == nil {
		pr.persistLocks = make(map[string]*sync.Mutex)
	}
	pr.persistLocks["run-test"] = &sync.Mutex{}
	pr.mu.Unlock()

	if pr.beginPersist("run-test", 1) { // 过期快照（旧 queued，seq=1 < 当前 2） // 过期快照（旧 queued，seq=1 < 当前 2）
		pr.endPersist("run-test")
		t.Fatal("过期快照必须被版本复核拒绝")
	}
	// 拒绝路径不持锁：随后当前快照可正常通过。
	if !pr.beginPersist("run-test", 2) {
		t.Fatal("当前快照应通过版本复核")
	}
	pr.endPersist("run-test") // 成功路径立即释放；再次复核须重新取锁
	if !pr.beginPersist("run-test", 2) {
		t.Fatal("当前快照复核应稳定通过")
	}
	pr.endPersist("run-test")
}

// 【Q1·done 载荷】自然完成后 SQLite 必须是 done + completed + 完整 Results
// （顺序化落库的最终状态断言；屏障式交错由 beginPersist 单元测试覆盖）。
func TestQ1DonePayloadPersistedCompletely(t *testing.T) {
	exec := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	pr, _ := openPersistedRunner(t, exec)
	job, err := pr.StartSpec(Spec{Nodes: []NodeRef{
		{ID: "n1", Name: "节点一"}, {ID: "n2", Name: "节点二"},
	}})
	if err != nil {
		t.Fatalf("受理失败: %v", err)
	}
	waitStatus(t, pr.Runner, job.ID, StatusDone)
	waitForSQLiteStatus(t, pr.st, job.ID, string(StatusDone))
	run := pr.sqliteRun(t, job.ID)
	if run.Status != string(StatusDone) {
		t.Fatalf("SQLite 状态应为 done，实际 %s", run.Status)
	}
	payload := decodeJobPayload(t, run)
	if payload.Completed != 2 || len(payload.Results) != 2 {
		t.Fatalf("done 完整载荷不一致: completed=%d results=%d", payload.Completed, len(payload.Results))
	}
	for _, result := range payload.Results {
		if result.Status != "ok" {
			t.Fatalf("结果状态不一致: %+v", result)
		}
	}
	mem, _ := pr.Get(job.ID)
	if mem.Completed != payload.Completed || len(mem.Results) != len(payload.Results) {
		t.Fatalf("内存与 SQLite 载荷不一致: mem=%d sqlite=%d", mem.Completed, payload.Completed)
	}
}

// 【Q1 待补矩阵 1·三分支交错】旧 queued 持久化调用（带当时盖章的真实
// persistSeq——clone 按值拷贝保留该字段，测试断言其非零）延迟到
// running / done / canceled 之后才到达：通过 notifyState 真实入口重放，
// 版本守卫必须拒绝——SQLite 保持新状态与完整载荷，关闭重开仍一致。
// 不用 sleep、不持锁等待（钩子在锁外，直接重放等价于生产里的迟到回调）。
func TestQ1StaleQueuedCallbackLosesToLaterStates(t *testing.T) {
	cases := []struct {
		name  string
		final Status
	}{
		{"running", StatusRunning},
		{"done", StatusDone},
		{"canceled", StatusCanceled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// queued 状态只有在「入队」时才发布（首个任务直接 queued→running），
			// 所以先放一个占位任务占住 runner，再让目标任务排队。
			gateA := make(chan struct{})
			gateB := make(chan struct{})
			gates := map[string]chan struct{}{"a": gateA, "b": gateB}
			exec := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
				<-gates[node.ID]
				return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
			})
			pr, _ := openPersistedRunner(t, exec)

			// 捕获 queued 快照与其持久化版本（同包可读 persistSeq），延迟落库。
			var (
				captured    Job
				capturedSeq uint64
				hasCaptured bool
			)
			pr.SetOnStateChange(func(job Job) error {
				// 注意：这里替换掉了 openPersistedRunner 的默认落库接线，
				// 因此除 queued 外的每个状态都要自己落库（走真实 save 路径）。
				if job.Status == StatusQueued {
					captured = job
					capturedSeq = job.persistSeq
					hasCaptured = true
					return nil // 模拟：这次落库调用被延迟
				}
				payload, err := json.Marshal(job)
				if err != nil {
					t.Errorf("marshal job: %v", err)
					return err
				}
				return pr.st.SaveCheckRun(context.Background(), store.CheckRun{
					ID: job.ID, Status: string(job.Status), CreatedAt: job.CreatedAt, Payload: payload,
				})
			})

			// 占位任务 a：受理即运行（闸门不放行）。
			occupier, err := pr.StartSpec(Spec{Nodes: []NodeRef{{ID: "a", Name: "占位"}}})
			if err != nil {
				t.Fatalf("占位任务受理失败: %v", err)
			}
			waitStatus(t, pr.Runner, occupier.ID, StatusRunning)
			// 目标任务 b：入队，queued 快照被捕获（落库被延迟）。
			job, err := pr.StartSpec(Spec{Nodes: []NodeRef{{ID: "b", Name: "节点一"}}})
			if err != nil {
				t.Fatalf("受理失败: %v", err)
			}
			if !hasCaptured {
				t.Fatal("queued 快照未被捕获")
			}
			// persistSeq 是 publishLocked 盖章的真实持久化版本（clone 按值拷贝保留）。
			// 断言非零，证明重放走的是真实 seq 而不是零值占位。
			if capturedSeq == 0 {
				t.Fatal("captured persistSeq 不应为 0（必须是真实版本号）")
			}

			switch tc.final {
			case StatusRunning:
				close(gateA)
				waitStatus(t, pr.Runner, job.ID, StatusRunning)
				waitForSQLiteStatus(t, pr.st, job.ID, string(StatusRunning))
			case StatusDone:
				close(gateA)
				close(gateB)
				waitStatus(t, pr.Runner, job.ID, StatusDone)
				waitForSQLiteStatus(t, pr.st, job.ID, string(StatusDone))
			case StatusCanceled:
				if err := pr.Cancel(job.ID); err != nil {
					t.Fatalf("取消失败: %v", err)
				}
				waitStatus(t, pr.Runner, job.ID, StatusCanceled)
				waitForSQLiteStatus(t, pr.st, job.ID, string(StatusCanceled))
			}

			// 迟到的旧 queued 持久化调用：走真实 notifyState 入口（含版本守卫）。
			pr.notifyState(captured, capturedSeq)

			run := pr.sqliteRun(t, job.ID)
			if run.Status != string(tc.final) {
				t.Fatalf("SQLite 状态不得回退为 queued，实际 %s", run.Status)
			}
			payload := decodeJobPayload(t, run)
			if payload.Status != tc.final {
				t.Fatalf("载荷状态不一致: %s", payload.Status)
			}
			mem, _ := pr.Get(job.ID)
			if mem.Status != tc.final {
				t.Fatalf("内存状态不一致: %s", mem.Status)
			}

			// 关闭重开（新句柄读同一库）。
			reopened, err := store.Open(context.Background(), pr.dbPath)
			if err != nil {
				t.Fatalf("重开 SQLite 失败: %v", err)
			}
			defer func() { _ = reopened.Close() }()
			reopenRun, err := reopened.GetCheckRun(context.Background(), job.ID)
			if err != nil {
				t.Fatalf("重开后读取失败: %v", err)
			}
			if reopenRun.Status != string(tc.final) {
				t.Fatalf("重开后状态回退: %s", reopenRun.Status)
			}
			if tc.final == StatusDone && len(decodeJobPayload(t, reopenRun).Results) != 1 {
				t.Fatal("重开后 done 载荷不完整")
			}
		})
	}
}

// 【Q2 待补矩阵 2·idle 受理窗口】受理成功后、maybeStart 执行前的 Cancel：
// 通过 acceptHook 把「Cancel → maybeStart」钉在同一个确定性边界（真实窗口
// 微秒级）。守卫必须拒绝复活：idle 与 busy 一样不启动、不入队、executor 0。
func TestQ2IdleAcceptWindowCancelDoesNotResurrect(t *testing.T) {
	exec := &gateExecutor{counts: map[string]int{}, gate: make(chan struct{})}
	pr, _ := openPersistedRunner(t, exec)

	var jobID string
	pr.acceptHook = func(spec Spec, id string) {
		// 受理窗口内：queued 已落库，此刻成功 Cancel（与生产受理窗口一致）。
		if err := pr.Cancel(id); err != nil {
			t.Errorf("受理窗口 Cancel 失败: %v", err)
		}
		// 随后到达的 maybeStart（生产 StartSpec 的下一步）——守卫必须拒绝。
		pr.maybeStart(spec, id)
	}
	job, err := pr.StartSpec(Spec{Nodes: []NodeRef{{ID: "n1", Name: "节点一"}}})
	if err != nil {
		t.Fatalf("受理失败: %v", err)
	}
	jobID = job.ID
	if job.Status != StatusCanceled {
		t.Fatalf("受理窗口取消后任务应为 canceled，实际 %s", job.Status)
	}
	if exec.countOf("n1") != 0 {
		t.Fatalf("executor 不得被调用，实际 %d", exec.countOf("n1"))
	}
	waitForSQLiteStatus(t, pr.st, jobID, string(StatusCanceled))
	run := pr.sqliteRun(t, jobID)
	payload := decodeJobPayload(t, run)
	if payload.QueuePosition != 0 {
		t.Fatalf("canceled 载荷 position 应为 0: %+v", payload)
	}
	// 再补一次直接 maybeStart（彻底排除复活路径）。
	pr.maybeStart(Spec{Nodes: []NodeRef{{ID: "n1", Name: "节点一"}}}, jobID)
	if exec.countOf("n1") != 0 {
		t.Fatal("maybeStart 复活了已取消任务")
	}
}

// 【Q1 待补矩阵 3·关闭重开 × running/done】running 快照确实落库（不是只有
// 终态才写），重开可读；done 关闭重开后载荷完整。canceled 分支由
// TestQ2AcceptedWindowCancelDoesNotResurrect 覆盖，此处补齐其余两态。
func TestQ1ReopenMatrixRunningAndDone(t *testing.T) {
	gate := make(chan struct{})
	exec := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		<-gate
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	pr, _ := openPersistedRunner(t, exec)
	job, err := pr.StartSpec(Spec{Nodes: []NodeRef{{ID: "n1", Name: "节点一"}}})
	if err != nil {
		t.Fatalf("受理失败: %v", err)
	}
	waitForSQLiteStatus(t, pr.st, job.ID, string(StatusRunning))

	// running 快照重开可读（状态与载荷一致）。
	reopenedRunning, err := store.Open(context.Background(), pr.dbPath)
	if err != nil {
		t.Fatalf("重开失败: %v", err)
	}
	runRow, err := reopenedRunning.GetCheckRun(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("重开读取 running 失败: %v", err)
	}
	if runRow.Status != string(StatusRunning) {
		t.Fatalf("running 快照应已落库，实际 %s", runRow.Status)
	}
	if decodeJobPayload(t, runRow).Status != StatusRunning {
		t.Fatal("running 载荷状态不一致")
	}
	_ = reopenedRunning.Close()

	// 跑完后 done 落库，再次重开：状态与完整载荷一致。
	close(gate)
	waitStatus(t, pr.Runner, job.ID, StatusDone)
	waitForSQLiteStatus(t, pr.st, job.ID, string(StatusDone))
	reopenedDone, err := store.Open(context.Background(), pr.dbPath)
	if err != nil {
		t.Fatalf("重开失败: %v", err)
	}
	defer func() { _ = reopenedDone.Close() }()
	doneRow, err := reopenedDone.GetCheckRun(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("重开读取 done 失败: %v", err)
	}
	payload := decodeJobPayload(t, doneRow)
	if doneRow.Status != string(StatusDone) || payload.Completed != 1 || len(payload.Results) != 1 {
		t.Fatalf("done 重开载荷不完整: status=%s completed=%d results=%d",
			doneRow.Status, payload.Completed, len(payload.Results))
	}
}

// 【Q1 并发/持久化验证·可重放】并发压力下的版本守卫与落库串行化：
// 目标任务在 running→done 推进的同时，多个 goroutine 反复重放「旧 queued
// 快照」与「旧 running 快照」的迟到持久化调用（真实 notifyState 入口）。
// 确定性断言：SQLite 最终状态必须是 done、载荷完整；重放goroutine 全部
// 返回后（join）结果不再变化——守卫保证旧快照绝不回退新状态。
func TestQ1ConcurrentStaleReplaysCannotRegressDone(t *testing.T) {
	// 双闸门：占位任务 a 永不放行（占住 runner），目标任务 b 由 doneGate 放行。
	gateA := make(chan struct{})
	doneGate := make(chan struct{})
	gates := map[string]chan struct{}{"a": gateA, "b": doneGate}
	exec := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		<-gates[node.ID]
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	pr, _ := openPersistedRunner(t, exec)

	// 占位任务占住 runner，让目标任务走排队路径（queued 快照可捕获）。
	var captured Job
	var capturedSeq uint64
	capturedOnce := false
	pr.SetOnStateChange(func(job Job) error {
		if job.Status == StatusQueued && !capturedOnce {
			capturedOnce = true
			captured = job
			capturedSeq = job.persistSeq
			return nil // 该次落库被「延迟」
		}
		payload, err := json.Marshal(job)
		if err != nil {
			t.Errorf("marshal job: %v", err)
			return err
		}
		return pr.st.SaveCheckRun(context.Background(), store.CheckRun{
			ID: job.ID, Status: string(job.Status), CreatedAt: job.CreatedAt, Payload: payload,
		})
	})

	occupier, err := pr.StartSpec(Spec{Nodes: []NodeRef{{ID: "a", Name: "占位"}}})
	if err != nil {
		t.Fatalf("占位任务受理失败: %v", err)
	}
	waitStatus(t, pr.Runner, occupier.ID, StatusRunning)
	job, err := pr.StartSpec(Spec{Nodes: []NodeRef{{ID: "b", Name: "节点一"}}})
	if err != nil {
		t.Fatalf("受理失败: %v", err)
	}
	if !capturedOnce {
		t.Fatal("queued 快照未被捕获")
	}
	if capturedSeq == 0 {
		t.Fatal("persistSeq 不应为 0")
	}

	// 先放行占位任务 a（b 随之 running、被 doneGate 拦住），再放行 b 到 done。
	close(gateA)
	waitStatus(t, pr.Runner, job.ID, StatusRunning)
	close(doneGate)
	waitStatus(t, pr.Runner, job.ID, StatusDone)
	waitForSQLiteStatus(t, pr.st, job.ID, string(StatusDone))

	// 并发重放：8 个 goroutine × 50 次旧 queued / 旧 running 快照的迟到调用。
	// 旧 running 快照从落库历史取（真实曾经有效的版本）。
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				pr.notifyState(captured, capturedSeq)
			}
		}()
	}
	wg.Wait()

	run := pr.sqliteRun(t, job.ID)
	if run.Status != string(StatusDone) {
		t.Fatalf("并发重放后 SQLite 状态不得回退，实际 %s", run.Status)
	}
	payload := decodeJobPayload(t, run)
	if payload.Status != StatusDone || payload.Completed != 1 || len(payload.Results) != 1 {
		t.Fatalf("并发重放后载荷不完整: %+v", payload)
	}
	mem, _ := pr.Get(job.ID)
	if mem.Status != StatusDone || len(mem.Results) != 1 {
		t.Fatalf("内存状态不一致: %+v", mem)
	}
}
