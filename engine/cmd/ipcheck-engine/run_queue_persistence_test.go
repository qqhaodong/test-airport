package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/store"
)

// gateExecutor 让第一个任务一直卡在 Run 里，制造「一个在跑 + 多个排队」的稳定现场。
type gateExecutor struct {
	once    sync.Once
	started chan struct{}
	release chan struct{}
}

func (e *gateExecutor) Run(ctx context.Context, node check.NodeRef, _ check.Options) check.NodeResult {
	e.once.Do(func() { close(e.started) })
	select {
	case <-e.release:
	case <-ctx.Done():
	}
	return check.NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
}

func readPersistedJob(t *testing.T, st *store.Store, id string) check.Job {
	t.Helper()
	record, err := st.GetCheckRun(context.Background(), id)
	if err != nil {
		t.Fatalf("读取落库任务 %s 失败: %v", id, err)
	}
	var job check.Job
	if err := json.Unmarshal(record.Payload, &job); err != nil {
		t.Fatalf("落库任务 %s 不是合法 Job JSON: %v", id, err)
	}
	return job
}

func waitPersisted(t *testing.T, st *store.Store, id string, predicate func(check.Job) bool) check.Job {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		job := readPersistedJob(t, st, id)
		if predicate(job) {
			return job
		}
		time.Sleep(10 * time.Millisecond)
	}
	job := readPersistedJob(t, st, id)
	t.Fatalf("等待落库任务 %s 达到期望状态超时（当前 %s/pos=%d）", id, job.Status, job.QueuePosition)
	return check.Job{}
}

// 排队状态与位置必须**及时**落库，并且闭库重开后还能读回（返工项 B5）。
//
// 只写终态的话，queuePosition 在开跑时就清零了——「排过第几」永远查不到。
// 本测试不要求重启后续跑：重开后读到的是一条历史快照，它证明当时的队列状态。
func TestQueueMetadataPersistsAndSurvivesReopen(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开存储失败: %v", err)
	}
	executor := &gateExecutor{started: make(chan struct{}), release: make(chan struct{})}
	runner := check.NewRunner(executor)
	attachRunPersistence(runner, st, slog.New(slog.NewTextHandler(io.Discard, nil)))

	ref := func(id string) []check.NodeRef {
		return []check.NodeRef{{ID: id, Name: id, Protocol: "ss"}}
	}

	first, err := runner.Start(ref("n1"), check.Options{})
	if err != nil {
		t.Fatalf("第一个任务应成功: %v", err)
	}
	<-executor.started
	// 开跑状态也要落库：重启后能解释「这条任务当时在跑」。
	waitPersisted(t, st, first.ID, func(job check.Job) bool {
		return job.Status == check.StatusRunning
	})

	second, err := runner.Start(ref("n2"), check.Options{})
	if err != nil {
		t.Fatalf("第二个任务应入队: %v", err)
	}
	third, err := runner.Start(ref("n3"), check.Options{})
	if err != nil {
		t.Fatalf("第三个任务应入队: %v", err)
	}

	// Start 返回时就必须已经写完：排队位置是中间态，等终态就没了。
	if job := readPersistedJob(t, st, second.ID); job.Status != check.StatusQueued || job.QueuePosition != 1 {
		t.Fatalf("第二个任务应落库为排队第 1 位，实际 %s/pos=%d", job.Status, job.QueuePosition)
	}
	if job := readPersistedJob(t, st, third.ID); job.Status != check.StatusQueued || job.QueuePosition != 2 {
		t.Fatalf("第三个任务应落库为排队第 2 位，实际 %s/pos=%d", job.Status, job.QueuePosition)
	}

	// 取消队首排队任务：它落 canceled，后面任务的位置前移，两件事都要落库。
	if err := runner.Cancel(second.ID); err != nil {
		t.Fatalf("取消排队任务失败: %v", err)
	}
	if job := readPersistedJob(t, st, second.ID); job.Status != check.StatusCanceled {
		t.Fatalf("排队任务取消后应落库为 canceled，实际 %s", job.Status)
	}
	if job := waitPersisted(t, st, third.ID, func(job check.Job) bool {
		return job.QueuePosition == 1
	}); job.Status != check.StatusQueued {
		t.Fatalf("前移后第三个任务仍应排队，实际 %s", job.Status)
	}

	// 闭库重开：仍排队任务与它的最后已知位置必须能读回。
	if err := st.Close(); err != nil {
		t.Fatalf("关闭存储失败: %v", err)
	}
	reopened, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开存储失败: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })

	queued := readPersistedJob(t, reopened, third.ID)
	if queued.Status != check.StatusQueued || queued.QueuePosition != 1 {
		t.Fatalf("重开后应读回排队第 1 位，实际 %s/pos=%d", queued.Status, queued.QueuePosition)
	}
	canceled := readPersistedJob(t, reopened, second.ID)
	if canceled.Status != check.StatusCanceled {
		t.Fatalf("重开后应读回取消状态，实际 %s", canceled.Status)
	}

	// 收尾：放行并关停队列（写入已指向旧句柄，失败会被记日志，不影响断言）。
	close(executor.release)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = runner.Shutdown(shutdownCtx)
}

// stepExecutor 让前 N 次 Run 分别卡在各自的闸门上，用来精确制造
// 「A 在跑 → 放行 A → B 开跑卡住 → C 的位置前移」的现场。
type stepExecutor struct {
	mu    sync.Mutex
	calls int
	gates []chan struct{}
}

func (e *stepExecutor) Run(ctx context.Context, node check.NodeRef, _ check.Options) check.NodeResult {
	e.mu.Lock()
	index := e.calls
	e.calls++
	e.mu.Unlock()
	if index < len(e.gates) {
		select {
		case <-e.gates[index]:
		case <-ctx.Done():
		}
	}
	return check.NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
}

// 队首开跑导致的位置前移也必须立刻落库（返工项 B5 的正向路径）：
// 只测「排队时写入」不够，位置是会变的。
func TestQueuePositionAdvancePersistsWhenHeadStarts(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开存储失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	gates := []chan struct{}{make(chan struct{}), make(chan struct{})}
	executor := &stepExecutor{gates: gates}
	runner := check.NewRunner(executor)
	attachRunPersistence(runner, st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ref := func(id string) []check.NodeRef {
		return []check.NodeRef{{ID: id, Name: id, Protocol: "ss"}}
	}

	first, err := runner.Start(ref("n1"), check.Options{})
	if err != nil {
		t.Fatalf("第一个任务应成功: %v", err)
	}
	second, err := runner.Start(ref("n2"), check.Options{})
	if err != nil {
		t.Fatalf("第二个任务应入队: %v", err)
	}
	third, err := runner.Start(ref("n3"), check.Options{})
	if err != nil {
		t.Fatalf("第三个任务应入队: %v", err)
	}
	if job := readPersistedJob(t, st, third.ID); job.QueuePosition != 2 {
		t.Fatalf("第三个任务初始应排第 2，实际 %d", job.QueuePosition)
	}

	// 放行第一个：第二个开跑（卡在第二道闸门），第三个应前移到第 1。
	close(gates[0])
	waitPersisted(t, st, second.ID, func(job check.Job) bool {
		return job.Status == check.StatusRunning
	})
	advanced := waitPersisted(t, st, third.ID, func(job check.Job) bool {
		return job.QueuePosition == 1
	})
	if advanced.Status != check.StatusQueued {
		t.Fatalf("前移后第三个任务仍应排队，实际 %s", advanced.Status)
	}

	// 放行第二个：第三个开跑并跑完。
	close(gates[1])
	waitPersisted(t, st, first.ID, func(job check.Job) bool { return job.Status == check.StatusDone })
	waitPersisted(t, st, third.ID, func(job check.Job) bool { return job.Status == check.StatusDone })
}

// progressExecutor 前两个节点里，第一个立即返回，第二个卡住直到放行；
// 用来在任务仍 running 时观察「已完成节点结果已落库」。
type progressExecutor struct {
	mu            sync.Mutex
	calls         int
	secondStarted chan struct{}
	release       chan struct{}
}

func (e *progressExecutor) Run(ctx context.Context, node check.NodeRef, _ check.Options) check.NodeResult {
	e.mu.Lock()
	e.calls++
	call := e.calls
	e.mu.Unlock()
	if call == 2 {
		close(e.secondStarted)
	}
	if call >= 2 {
		select {
		case <-e.release:
		case <-ctx.Done():
		}
	}
	return check.NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok", DurationMS: 1}
}

// running 任务的逐节点结果必须通过 UpdateCheckRunProgress 落库：进程在第二个节点
// 卡住时，库里应已能读到 completed=1 与第一条节点结果，而不是只剩 running 空壳。
func TestRunningProgressPersistsPerNode(t *testing.T) {
	nodes := []check.NodeRef{
		{ID: "n0", Name: "节点0", Protocol: "ss"},
		{ID: "n1", Name: "节点1", Protocol: "ss"},
		{ID: "n2", Name: "节点2", Protocol: "ss"},
	}
	t.Run("固定节点", func(t *testing.T) {
		testRunningProgressPersistsPerNode(t, check.Spec{Nodes: nodes}, nodes)
	})
	t.Run("刷新后节点数变化", func(t *testing.T) {
		testRunningProgressPersistsPerNode(t, check.Spec{
			Nodes: nodes[:1],
			ResolveAtStart: func(context.Context, check.Spec) ([]check.NodeRef, error) {
				return nodes, nil
			},
		}, nodes)
	})
}

func testRunningProgressPersistsPerNode(t *testing.T, spec check.Spec, nodes []check.NodeRef) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开存储失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	executor := &progressExecutor{secondStarted: make(chan struct{}), release: make(chan struct{})}
	runner := check.NewRunner(executor)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	attachRunPersistence(runner, st, logger)
	t.Cleanup(func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := runner.Shutdown(shutdownCtx); err != nil {
			t.Errorf("关闭队列失败: %v", err)
		}
	})

	var release func()
	if spec.ResolveAtStart != nil {
		_, release, err = runner.AcquireExclusive(ctx, "subscription-refresh")
		if err != nil {
			t.Fatalf("占用串行通道失败: %v", err)
		}
		t.Cleanup(release)
	}
	job, err := runner.StartSpec(spec)
	if err != nil {
		t.Fatalf("任务应成功受理: %v", err)
	}
	if release != nil {
		if job.Status != check.StatusQueued || job.Total != len(spec.Nodes) {
			t.Fatalf("应先按受理清单排队，实际 status=%s total=%d", job.Status, job.Total)
		}
		release()
	}

	select {
	case <-executor.secondStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("等待第二个节点开始超时")
	}

	// 第二个节点已开始 ⇒ 第一个节点的 record（含进度检查点）已同步完成。
	midRecord, err := st.GetCheckRun(ctx, job.ID)
	if err != nil {
		t.Fatalf("读取运行中任务失败: %v", err)
	}
	if midRecord.Status != string(check.StatusRunning) {
		t.Fatalf("中途记录状态应为 running，实际 %s", midRecord.Status)
	}
	mid := readPersistedJob(t, st, job.ID)
	if mid.Status != check.StatusRunning || mid.Total != len(nodes) ||
		mid.Completed != 1 || len(mid.Results) != 1 || mid.Results[0].NodeID != nodes[0].ID {
		t.Fatalf("中途应已持久化实际节点数 %d 和第一条结果，实际 %+v", len(nodes), mid)
	}

	// 放行后验证最终快照完整落库。强杀和重启对账由独立进程测试覆盖。
	close(executor.release)
	done := waitPersisted(t, st, job.ID, func(job check.Job) bool { return job.Status == check.StatusDone })
	if done.Completed != len(nodes) || len(done.Results) != len(nodes) {
		t.Fatalf("终态应保留全部结果，实际 completed=%d results=%d", done.Completed, len(done.Results))
	}
}
