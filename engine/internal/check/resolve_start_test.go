package check

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

/* ------------------------------------------------------------------ *
 * 开跑前重新解析节点（Spec.ResolveAtStart）
 *
 * 受理与开跑之间可能隔着一次订阅刷新：刷新整体替换节点快照，受理时解析的节点 ID
 * 到开跑时已被删除。这里用合成清单钉住队列侧的契约。
 * ------------------------------------------------------------------ */

// probingExecutor 记录实际探测的节点 ID，立即返回 ok。
type probingExecutor struct {
	mu   sync.Mutex
	seen []string
}

func (e *probingExecutor) Run(_ context.Context, node NodeRef, _ Options) NodeResult {
	e.mu.Lock()
	e.seen = append(e.seen, node.ID)
	e.mu.Unlock()
	return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
}

func (e *probingExecutor) probed() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.seen...)
}

func refsOf(ids ...string) []NodeRef {
	items := make([]NodeRef, 0, len(ids))
	for _, id := range ids {
		items = append(items, NodeRef{ID: id, Name: id, Protocol: "ss", Host: "127.0.0.1", Port: 1})
	}
	return items
}

// resolvableSpec 是一份「手动选择」口径的检查：受理时的清单与开跑前的解析函数都由用例给定。
func resolvableSpec(resolve func(context.Context, Spec) ([]NodeRef, error), ids ...string) Spec {
	return Spec{Nodes: refsOf(ids...), Scope: Scope{Kind: ScopeManual, NodeIDs: ids}, ResolveAtStart: resolve}
}

func startOrFail(t *testing.T, runner *Runner, spec Spec) Job {
	t.Helper()
	job, err := runner.StartSpec(spec)
	if err != nil {
		t.Fatalf("受理检查失败: %v", err)
	}
	return job
}

// TestQueuedCheckResolvesNodesAtStartAfterExclusive：刷新先占通道，期间受理的检查只排队；
// 释放后开跑前把清单换成当前快照——执行的是开跑时库里的节点，不是受理时的旧 ID。
func TestQueuedCheckResolvesNodesAtStartAfterExclusive(t *testing.T) {
	executor := &probingExecutor{}
	runner := NewRunner(executor)
	_, release, err := runner.AcquireExclusive(context.Background(), "subscription-refresh")
	if err != nil {
		t.Fatalf("占用失败: %v", err)
	}

	resolved := 0
	exclusiveAtResolve := "unset"
	job := startOrFail(t, runner, resolvableSpec(func(_ context.Context, _ Spec) ([]NodeRef, error) {
		resolved++
		exclusiveAtResolve = runner.Exclusive().Label
		return refsOf("new"), nil
	}, "old"))
	if job.Status != StatusQueued {
		t.Fatalf("独占期间检查应排队，实际 %s", job.Status)
	}
	// StartSpec 同步返回：独占期间既不开跑，也不去解析节点。
	if resolved != 0 || len(executor.probed()) != 0 {
		t.Fatalf("独占期间不得解析或探测节点，解析 %d 次，探测 %v", resolved, executor.probed())
	}

	release()
	done := waitStatus(t, runner, job.ID, StatusDone)

	if exclusiveAtResolve != "" {
		t.Fatalf("开跑前解析必须在独占写操作释放之后，当时独占=%q", exclusiveAtResolve)
	}
	if probed := executor.probed(); len(probed) != 1 || probed[0] != "new" {
		t.Fatalf("排队的检查应执行开跑时的快照，实际 %v", probed)
	}
	if done.Total != 1 || len(done.Results) != 1 || done.Results[0].NodeID != "new" {
		t.Fatalf("任务口径应随新快照修正，实际 total=%d results=%+v", done.Total, done.Results)
	}
}

// TestResolveAtStartUpdatesTotalBeforeStartedSnapshot：清单变化后，以最终 Total
// 发布首个 running 快照，保证客户端与逐节点 SQLite 检查点从一开始使用同一分母。
func TestResolveAtStartUpdatesTotalBeforeStartedSnapshot(t *testing.T) {
	executor := &probingExecutor{}
	runner := NewRunner(executor)
	job := startOrFail(t, runner, resolvableSpec(func(context.Context, Spec) ([]NodeRef, error) {
		return refsOf("a", "b", "c"), nil
	}, "a", "b"))

	done := waitStatus(t, runner, job.ID, StatusDone)
	if done.Total != 3 || len(done.Results) != 3 {
		t.Fatalf("应按新清单跑 3 个节点，实际 total=%d results=%+v", done.Total, done.Results)
	}
	for index, want := range []string{"a", "b", "c"} {
		if done.Results[index].NodeID != want {
			t.Fatalf("结果顺序应与开跑清单一致，第 %d 个实际 %s", index, done.Results[index].NodeID)
		}
	}

	events, cancel, err := runner.Subscribe(job.ID, 0)
	if err != nil {
		t.Fatalf("订阅失败: %v", err)
	}
	defer cancel()
	collected := drain(events, 16)
	startedWithFinalTotal := 0
	for _, event := range collected {
		if event.Type == "started" && event.Job.Completed == 0 && event.Job.Total == 3 {
			startedWithFinalTotal++
		}
	}
	if startedWithFinalTotal != 1 {
		t.Fatalf("清单变化后首个 running 快照应为 0 / 3，实际 %d 次（共 %d 个事件）", startedWithFinalTotal, len(collected))
	}
}

// TestResolveAtStartUnchangedKeepsAcceptedSnapshot：同一批节点、同一顺序时不产生任何额外事件，
// Total 与结果顺序都不动——没有刷新介入的普通检查对外表现不变。
func TestResolveAtStartUnchangedKeepsAcceptedSnapshot(t *testing.T) {
	executor := &probingExecutor{}
	runner := NewRunner(executor)
	resolved := 0
	job := startOrFail(t, runner, resolvableSpec(func(context.Context, Spec) ([]NodeRef, error) {
		resolved++
		fresh := refsOf("a", "b")
		fresh[1].Name = "改名后的 b"
		return fresh, nil
	}, "a", "b"))

	done := waitStatus(t, runner, job.ID, StatusDone)
	if resolved != 1 {
		t.Fatalf("开跑前应解析一次，实际 %d 次", resolved)
	}
	if done.Total != 2 || len(done.Results) != 2 || done.Results[1].NodeName != "改名后的 b" {
		t.Fatalf("清单未变时应照常跑完并使用当前节点信息，实际 total=%d results=%+v", done.Total, done.Results)
	}

	events, cancel, err := runner.Subscribe(job.ID, 0)
	if err != nil {
		t.Fatalf("订阅失败: %v", err)
	}
	defer cancel()
	for _, event := range drain(events, 16) {
		if event.Type == "progress" && event.Job.Completed == 0 {
			t.Fatalf("清单未变时不应发布额外的进度快照，实际收到 %+v", event.Job)
		}
	}
}

// TestResolveAtStartFailureFailsJobAndKeepsQueue：开跑前解析失败或得到空清单，任务如实落
// failed 并带上原因，不调用执行器；排在它后面的检查照常开跑（失败不丢下一项）。
func TestResolveAtStartFailureFailsJobAndKeepsQueue(t *testing.T) {
	cases := map[string]struct {
		resolve func(context.Context, Spec) ([]NodeRef, error)
		wantErr string
	}{
		"读取失败": {
			resolve: func(context.Context, Spec) ([]NodeRef, error) {
				return nil, errors.New("读取节点失败")
			},
			wantErr: "读取节点失败",
		},
		"空清单": {
			resolve: func(context.Context, Spec) ([]NodeRef, error) { return nil, nil },
			wantErr: ErrNoNodes.Error(),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			executor := &probingExecutor{}
			runner := NewRunner(executor)
			_, release, err := runner.AcquireExclusive(context.Background(), "subscription-refresh")
			if err != nil {
				t.Fatalf("占用失败: %v", err)
			}
			failing := startOrFail(t, runner, resolvableSpec(tc.resolve, "removed"))
			following := startOrFail(t, runner, resolvableSpec(nil, "next"))
			release()

			failed := waitStatus(t, runner, failing.ID, StatusFailed)
			if failed.Error != tc.wantErr {
				t.Fatalf("失败原因应如实带上解析错误，实际 %q", failed.Error)
			}
			if len(failed.Results) != 0 {
				t.Fatalf("解析失败的任务不应有节点结果，实际 %+v", failed.Results)
			}
			waitStatus(t, runner, following.ID, StatusDone)
			if probed := executor.probed(); len(probed) != 1 || probed[0] != "next" {
				t.Fatalf("只应执行后面那个检查，实际 %v", probed)
			}
		})
	}
}

// TestResolveAtStartRunsOutsideRunnerLock：解析在 Runner 锁外执行——生产实现在这里读
// SQLite，持锁访问会卡住取消、查询与新任务。在解析里查一次队列：持锁的话它回不来。
func TestResolveAtStartRunsOutsideRunnerLock(t *testing.T) {
	executor := &probingExecutor{}
	runner := NewRunner(executor)
	locked := make(chan bool, 1)
	job := startOrFail(t, runner, resolvableSpec(func(context.Context, Spec) ([]NodeRef, error) {
		answered := make(chan struct{})
		go func() {
			_ = runner.List()
			_ = runner.Exclusive()
			close(answered)
		}()
		select {
		case <-answered:
			locked <- false
		case <-time.After(2 * time.Second):
			locked <- true
		}
		return refsOf("a"), nil
	}, "a"))

	waitStatus(t, runner, job.ID, StatusDone)
	if <-locked {
		t.Fatal("开跑前解析节点时不得持有 Runner 锁")
	}
}

// TestResolveAtStartCanceledWhileResolvingStaysCanceled：解析期间被取消，任务落 canceled
// （不是 failed），执行器一次都不被调用。
func TestResolveAtStartCanceledWhileResolvingStaysCanceled(t *testing.T) {
	executor := &probingExecutor{}
	runner := NewRunner(executor)
	entered := make(chan struct{})
	job := startOrFail(t, runner, resolvableSpec(func(ctx context.Context, _ Spec) ([]NodeRef, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}, "a"))
	<-entered

	if err := runner.Cancel(job.ID); err != nil {
		t.Fatalf("取消失败: %v", err)
	}
	canceled := waitStatus(t, runner, job.ID, StatusCanceled)
	if canceled.Error != "" {
		t.Fatalf("取消的任务不应带失败原因，实际 %q", canceled.Error)
	}
	if probed := executor.probed(); len(probed) != 0 {
		t.Fatalf("取消后不得探测节点，实际 %v", probed)
	}
}
