package check

import (
	"context"
	"encoding/json"
	"fmt"
	"ipcheck/engine/internal/store"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// TestCancelQueuedFailureConsistency 验证 Cancel queued 任务时，canceled 持久化失败3次，
// failed 持久化成功后，DB/Get/List/SSE/重启后的状态、Error、FinishedAt、QueuePosition 完全一致。
// 使用 channel barrier 确保 active 任务确实进入执行。
func TestCancelQueuedFailureConsistency(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	// active executor 阻塞（让后续任务入队）
	activeStarted := make(chan struct{})
	activeRelease := make(chan struct{})
	defer func() {
		select {
		case <-activeRelease:
		default:
			close(activeRelease)
		}
	}()
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		if node.ID == "active" {
			close(activeStarted)
			select {
			case <-activeRelease:
			case <-ctx.Done():
			}
		}
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	var failCount atomic.Int32
	failCount.Store(3) // 前3次 canceled/failed 失败，第4次成功
	save := func(job Job) error {
		if job.Status == StatusCanceled || job.Status == StatusFailed {
			remaining := failCount.Add(-1)
			if remaining >= 0 {
				return fmt.Errorf("注入失败 %d", remaining)
			}
		}
		payload, marshalErr := json.Marshal(job)
		if marshalErr != nil {
			return fmt.Errorf("marshal job 失败: %w", marshalErr)
		}
		return st.SaveCheckRun(ctx, store.CheckRun{
			ID:        job.ID,
			Status:    string(job.Status),
			CreatedAt: job.CreatedAt,
			Payload:   payload,
		})
	}
	runner.SetOnStateChange(save)
	runner.SetOnFinished(save)

	// 启动 active 任务
	activeJob, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "active", Name: "活动任务"}}})
	if err != nil {
		t.Fatalf("StartSpec active 失败: %v", err)
	}

	// 等待 active 确实进入执行
	select {
	case <-activeStarted:
		t.Log("active 任务已进入执行")
	case <-time.After(5 * time.Second):
		t.Fatal("active 任务未在5秒内开始")
	}

	// 启动 queued 任务
	queuedJob, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "queued", Name: "排队任务"}}})
	if err != nil {
		t.Fatalf("StartSpec queued 失败: %v", err)
	}
	if queuedJob.Status != StatusQueued {
		t.Fatalf("queued 任务应为 queued 状态，实际: %s", queuedJob.Status)
	}
	queuedID := queuedJob.ID
	t.Logf("queued 任务 %s 已入队", queuedID)

	// 订阅 SSE
	ch, cancelSub, subscribeErr := runner.Subscribe(queuedID, 0)
	if subscribeErr != nil {
		t.Fatalf("Subscribe 失败: %v", subscribeErr)
	}
	defer cancelSub()

	// Cancel queued 任务（会触发3次 canceled 失败，然后1次 failed 成功）
	cancelErr := runner.Cancel(queuedID)
	if cancelErr != nil {
		t.Fatalf("queued 任务终态回退为 failed 后，Cancel 应返回 nil，实际: %v", cancelErr)
	}

	// 等待 finished 事件
	var sseJob Job
	timeout := time.After(10 * time.Second)
	for sseJob.Status == "" {
		select {
		case event := <-ch:
			if event.Type == "finished" {
				sseJob = event.Job
			}
		case <-timeout:
			t.Fatal("未在10秒内收到 finished 事件")
		}
	}

	// 1. SSE 应为 failed，QueuePosition=0
	if sseJob.Status != StatusFailed {
		t.Errorf("SSE status 应为 failed，实际: %s", sseJob.Status)
	}
	if sseJob.QueuePosition != 0 {
		t.Errorf("SSE QueuePosition 应为 0，实际: %d", sseJob.QueuePosition)
	}
	if sseJob.Error == "" {
		t.Error("SSE Error 应非空")
	}
	if sseJob.FinishedAt.IsZero() {
		t.Error("SSE FinishedAt 应非零")
	}
	t.Logf("SSE: status=%s position=%d error=%s finishedAt=%v",
		sseJob.Status, sseJob.QueuePosition, sseJob.Error, sseJob.FinishedAt)

	// 2. Get 应与 SSE 一致
	memJob, getErr := runner.Get(queuedID)
	if getErr != nil {
		t.Fatalf("Get 失败: %v", getErr)
	}
	if memJob.Status != StatusFailed {
		t.Errorf("Get status 应为 failed，实际: %s", memJob.Status)
	}
	if memJob.QueuePosition != 0 {
		t.Errorf("Get QueuePosition 应为 0，实际: %d", memJob.QueuePosition)
	}
	if memJob.Error != sseJob.Error {
		t.Errorf("Get Error 应与 SSE 一致，Get=%s, SSE=%s", memJob.Error, sseJob.Error)
	}
	if !memJob.FinishedAt.Equal(sseJob.FinishedAt) {
		t.Errorf("Get FinishedAt 应与 SSE 一致，Get=%v, SSE=%v", memJob.FinishedAt, sseJob.FinishedAt)
	}

	// 3. List 应与 Get 一致
	listJobs := runner.List()
	var listJob *Job
	for i := range listJobs {
		if listJobs[i].ID == queuedID {
			listJob = &listJobs[i]
			break
		}
	}
	if listJob == nil {
		t.Fatal("List 中未找到任务")
	}
	if listJob.Status != memJob.Status {
		t.Errorf("List status 应与 Get 一致，List=%s, Get=%s", listJob.Status, memJob.Status)
	}
	if listJob.QueuePosition != memJob.QueuePosition {
		t.Errorf("List QueuePosition 应与 Get 一致，List=%d, Get=%d", listJob.QueuePosition, memJob.QueuePosition)
	}
	if listJob.Error != memJob.Error {
		t.Errorf("List Error 应与 Get 一致，List=%s, Get=%s", listJob.Error, memJob.Error)
	}
	if !listJob.FinishedAt.Equal(memJob.FinishedAt) {
		t.Errorf("List FinishedAt 应与 Get 一致，List=%v, Get=%v", listJob.FinishedAt, memJob.FinishedAt)
	}

	// 4. DB 应与内存一致
	var dbRun store.CheckRun
	row := st.QueryRowForTest(ctx, `SELECT id, status, payload FROM check_runs WHERE id = ?`, queuedID)
	if err := row.Scan(&dbRun.ID, &dbRun.Status, &dbRun.Payload); err != nil {
		t.Fatalf("查询 DB 失败: %v", err)
	}
	if dbRun.Status != string(StatusFailed) {
		t.Errorf("DB status 应为 failed，实际: %s", dbRun.Status)
	}
	var dbJob Job
	if err := json.Unmarshal(dbRun.Payload, &dbJob); err != nil {
		t.Fatalf("解析 DB payload 失败: %v", err)
	}
	if dbJob.QueuePosition != 0 {
		t.Errorf("DB QueuePosition 应为 0，实际: %d", dbJob.QueuePosition)
	}
	if dbJob.Error != memJob.Error {
		t.Errorf("DB Error 应与内存一致，DB=%s, Mem=%s", dbJob.Error, memJob.Error)
	}
	if !dbJob.FinishedAt.Equal(memJob.FinishedAt) {
		t.Errorf("DB FinishedAt 应与内存一致，DB=%v, Mem=%v", dbJob.FinishedAt, memJob.FinishedAt)
	}

	// 5. 先排空活动任务，再关闭 Store，避免后台状态回调与关库并发。
	close(activeRelease)
	activeCh, activeUnsub, activeSubscribeErr := runner.Subscribe(activeJob.ID, 0)
	if activeSubscribeErr != nil {
		t.Fatalf("订阅 active 任务失败: %v", activeSubscribeErr)
	}
	activeFinished := false
	activeTimeout := time.NewTimer(5 * time.Second)
	defer activeTimeout.Stop()
	for !activeFinished {
		select {
		case event, ok := <-activeCh:
			if !ok {
				activeUnsub()
				t.Fatal("active 事件流在 finished 前关闭")
			}
			if event.Type == "finished" {
				if event.Job.Status != StatusDone {
					activeUnsub()
					t.Fatalf("active 任务应正常完成，实际状态 %s", event.Job.Status)
				}
				activeFinished = true
			}
		case <-activeTimeout.C:
			activeUnsub()
			t.Fatal("active 任务未在5秒内完成")
		}
	}
	activeUnsub()
	parentCancel()

	// 6. 关闭并重新打开 Store，验证持久化一致性
	if err := st.Close(); err != nil {
		t.Fatalf("关闭 Store 失败: %v", err)
	}
	st, err = store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重新打开数据库失败: %v", err)
	}
	defer st.Close()

	row = st.QueryRowForTest(ctx, `SELECT id, status, payload FROM check_runs WHERE id = ?`, queuedID)
	var dbRun2 store.CheckRun
	if err := row.Scan(&dbRun2.ID, &dbRun2.Status, &dbRun2.Payload); err != nil {
		t.Fatalf("重开后查询 DB 失败: %v", err)
	}
	if dbRun2.Status != string(StatusFailed) {
		t.Errorf("重开后 DB status 应为 failed，实际: %s", dbRun2.Status)
	}
	var dbJob2 Job
	if err := json.Unmarshal(dbRun2.Payload, &dbJob2); err != nil {
		t.Fatalf("重开后解析 DB payload 失败: %v", err)
	}
	if dbJob2.QueuePosition != 0 {
		t.Errorf("重开后 DB QueuePosition 应为 0，实际: %d", dbJob2.QueuePosition)
	}
	if dbJob2.Error != memJob.Error {
		t.Errorf("重开后 DB Error 应与内存一致，DB=%s, Mem=%s", dbJob2.Error, memJob.Error)
	}
	if !dbJob2.FinishedAt.Equal(memJob.FinishedAt) {
		t.Errorf("重开后 DB FinishedAt 应与内存一致，DB=%v, Mem=%v", dbJob2.FinishedAt, memJob.FinishedAt)
	}

	t.Log("所有一致性检查通过")
}

// TestShutdownQueuedFailureConsistency 验证 Shutdown queued 任务时，
// canceled 持久化失败后回退为 failed 的一致性。
// 由于 Shutdown 并发处理多个 queued 任务，这里只测试单个任务的失败路径。
func TestShutdownQueuedFailureConsistency(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "check.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer st.Close()

	activeStarted := make(chan struct{})
	activeRelease := make(chan struct{})
	defer func() {
		select {
		case <-activeRelease:
		default:
			close(activeRelease)
		}
	}()
	executor := ExecutorFunc(func(ctx context.Context, node NodeRef, options Options) NodeResult {
		if node.ID == "active" {
			close(activeStarted)
			select {
			case <-activeRelease:
			case <-ctx.Done():
			}
		}
		return NodeResult{NodeID: node.ID, NodeName: node.Name, Status: "ok"}
	})
	parent, parentCancel := context.WithCancel(ctx)
	defer parentCancel()
	runner := NewRunnerWithContext(parent, executor)

	var failCount atomic.Int32
	failCount.Store(3)
	var targetJobID atomic.Value
	save := func(job Job) error {
		// 只针对目标 queued 任务注入失败
		if job.ID == targetJobID.Load() && (job.Status == StatusCanceled || job.Status == StatusFailed) {
			remaining := failCount.Add(-1)
			if remaining >= 0 {
				return fmt.Errorf("注入失败 %d", remaining)
			}
		}
		payload, marshalErr := json.Marshal(job)
		if marshalErr != nil {
			return fmt.Errorf("marshal job 失败: %w", marshalErr)
		}
		return st.SaveCheckRun(ctx, store.CheckRun{
			ID:        job.ID,
			Status:    string(job.Status),
			CreatedAt: job.CreatedAt,
			Payload:   payload,
		})
	}
	runner.SetOnStateChange(save)
	runner.SetOnFinished(save)

	_, err = runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "active", Name: "活动任务"}}})
	if err != nil {
		t.Fatalf("StartSpec active 失败: %v", err)
	}

	// 等待 active 确实进入执行
	select {
	case <-activeStarted:
		t.Log("active 任务已进入执行")
	case <-time.After(5 * time.Second):
		t.Fatal("active 任务未在5秒内开始")
	}

	queuedJob, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "queued", Name: "排队任务"}}})
	if err != nil {
		t.Fatalf("StartSpec queued 失败: %v", err)
	}
	queuedID := queuedJob.ID
	targetJobID.Store(queuedID) // 设置目标任务

	ch, cancelSub, subscribeErr := runner.Subscribe(queuedID, 0)
	if subscribeErr != nil {
		t.Fatalf("Subscribe 失败: %v", subscribeErr)
	}
	defer cancelSub()

	// Shutdown 会取消 queued（触发失败注入）
	shutdownDone := make(chan error, 1)
	go func() {
		shutdownDone <- runner.Shutdown(context.Background())
	}()

	// 等待 finished 事件
	var sseJob Job
	timeout := time.After(10 * time.Second)
	for sseJob.Status == "" {
		select {
		case event := <-ch:
			if event.Type == "finished" {
				sseJob = event.Job
			}
		case <-timeout:
			t.Fatal("未在10秒内收到 finished 事件")
		}
	}
	select {
	case shutdownErr := <-shutdownDone:
		if shutdownErr != nil {
			t.Fatalf("queued 终态持久化结束后，Shutdown 应返回 nil，实际: %v", shutdownErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown 未在5秒内完成")
	}

	// 验证 SSE
	if sseJob.Status != StatusFailed {
		t.Errorf("SSE status 应为 failed，实际: %s", sseJob.Status)
	}
	if sseJob.QueuePosition != 0 {
		t.Errorf("SSE QueuePosition 应为 0，实际: %d", sseJob.QueuePosition)
	}
	if sseJob.Error == "" {
		t.Error("SSE Error 应非空")
	}
	if sseJob.FinishedAt.IsZero() {
		t.Error("SSE FinishedAt 应非零")
	}

	// 验证 Get
	memJob, getErr := runner.Get(queuedID)
	if getErr != nil {
		t.Fatalf("Get 失败: %v", getErr)
	}
	if memJob.Status != StatusFailed || memJob.QueuePosition != 0 {
		t.Errorf("Get status=%s position=%d，应为 failed/0", memJob.Status, memJob.QueuePosition)
	}
	if memJob.Error != sseJob.Error || !memJob.FinishedAt.Equal(sseJob.FinishedAt) {
		t.Errorf("Get 应与 SSE 一致")
	}

	// 验证 List
	listJobs := runner.List()
	var listJob *Job
	for i := range listJobs {
		if listJobs[i].ID == queuedID {
			listJob = &listJobs[i]
			break
		}
	}
	if listJob == nil {
		t.Fatal("List 中未找到任务")
	}
	if listJob.Status != memJob.Status || listJob.QueuePosition != memJob.QueuePosition {
		t.Errorf("List 应与 Get 一致")
	}

	// 验证 DB
	var dbRun store.CheckRun
	row := st.QueryRowForTest(ctx, `SELECT id, status, payload FROM check_runs WHERE id = ?`, queuedID)
	if err := row.Scan(&dbRun.ID, &dbRun.Status, &dbRun.Payload); err != nil {
		t.Fatalf("查询 DB 失败: %v", err)
	}
	var dbJob Job
	if err := json.Unmarshal(dbRun.Payload, &dbJob); err != nil {
		t.Fatalf("解析 DB payload 失败: %v", err)
	}
	if dbJob.Status != StatusFailed || dbJob.QueuePosition != 0 {
		t.Errorf("DB status=%s position=%d，应为 failed/0", dbJob.Status, dbJob.QueuePosition)
	}
	if dbJob.Error != memJob.Error || !dbJob.FinishedAt.Equal(memJob.FinishedAt) {
		t.Errorf("DB 应与内存一致")
	}

	// 重开 Store 验证
	if err := st.Close(); err != nil {
		t.Fatalf("关闭 Store 失败: %v", err)
	}
	st, err = store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开数据库失败: %v", err)
	}
	defer st.Close()

	var dbRun2 store.CheckRun
	row = st.QueryRowForTest(ctx, `SELECT id, status, payload FROM check_runs WHERE id = ?`, queuedID)
	if err := row.Scan(&dbRun2.ID, &dbRun2.Status, &dbRun2.Payload); err != nil {
		t.Fatalf("重开后查询 DB 失败: %v", err)
	}
	var dbJob2 Job
	if err := json.Unmarshal(dbRun2.Payload, &dbJob2); err != nil {
		t.Fatalf("重开后解析 payload 失败: %v", err)
	}
	if dbJob2.Status != StatusFailed || dbJob2.QueuePosition != 0 {
		t.Errorf("重开后 DB 应为 failed/0")
	}

	t.Log("Shutdown queued 一致性检查通过")
}

// TestMaybeStartClosedFailureConsistency 验证 maybeStart-closed 路径的一致性。
func TestMaybeStartClosedFailureConsistency(t *testing.T) {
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

	var failCount atomic.Int32
	failCount.Store(3)
	save := func(job Job) error {
		if job.Status == StatusCanceled || job.Status == StatusFailed {
			remaining := failCount.Add(-1)
			if remaining >= 0 {
				return fmt.Errorf("注入失败 %d", remaining)
			}
		}
		payload, marshalErr := json.Marshal(job)
		if marshalErr != nil {
			return fmt.Errorf("marshal job 失败: %w", marshalErr)
		}
		return st.SaveCheckRun(ctx, store.CheckRun{
			ID:        job.ID,
			Status:    string(job.Status),
			CreatedAt: job.CreatedAt,
			Payload:   payload,
		})
	}
	runner.SetOnStateChange(save)
	runner.SetOnFinished(save)

	// 使用 acceptHook 控制时序：Shutdown 置 closed 后再 maybeStart
	shutdownSignal := make(chan struct{})
	acceptHookEntered := make(chan struct{})
	runner.shutdownClosedSignal = shutdownSignal
	var targetJobID string
	runner.acceptHook = func(spec Spec, id string) {
		targetJobID = id
		close(acceptHookEntered)
		<-shutdownSignal // 等 Shutdown 置 closed
		runner.maybeStart(spec, id)
	}

	// StartSpec 会阻塞在 acceptHook
	startDone := make(chan Job, 1)
	startErr := make(chan error, 1)
	go func() {
		job, err := runner.StartSpec(Spec{Nodes: []NodeRef{{ID: "node-1", Name: "节点1"}}})
		if err != nil {
			startErr <- err
		} else {
			startDone <- job
		}
	}()

	// 等待 acceptHook 确实进入
	select {
	case <-acceptHookEntered:
		t.Log("acceptHook 已进入，准备 Shutdown")
	case <-time.After(5 * time.Second):
		t.Fatal("acceptHook 未在5秒内进入")
	}

	// Shutdown（会 close shutdownSignal，让 maybeStart 继续）
	shutdownErr := runner.Shutdown(context.Background())
	if shutdownErr != nil {
		t.Errorf("Shutdown 应返回 nil，实际: %v", shutdownErr)
	}

	// 等 StartSpec 完成
	var returnedJob Job
	select {
	case returnedJob = <-startDone:
	case err := <-startErr:
		t.Fatalf("StartSpec 失败: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("StartSpec 未在10秒内完成")
	}

	// 验证返回的 Job
	if returnedJob.Status != StatusFailed || returnedJob.QueuePosition != 0 {
		t.Errorf("返回 Job status=%s position=%d，应为 failed/0", returnedJob.Status, returnedJob.QueuePosition)
	}

	// 验证 Get
	memJob, getErr := runner.Get(targetJobID)
	if getErr != nil {
		t.Fatalf("Get 失败: %v", getErr)
	}
	if memJob.Status != StatusFailed || memJob.QueuePosition != 0 {
		t.Errorf("Get status=%s position=%d，应为 failed/0", memJob.Status, memJob.QueuePosition)
	}

	// 验证 List
	listJobs := runner.List()
	var listJob *Job
	for i := range listJobs {
		if listJobs[i].ID == targetJobID {
			listJob = &listJobs[i]
			break
		}
	}
	if listJob == nil {
		t.Fatal("List 中未找到任务")
	}
	if listJob.Status != StatusFailed || listJob.QueuePosition != 0 {
		t.Errorf("List 应为 failed/0")
	}

	// 验证 SSE（订阅可能在任务完成后，获取历史事件）
	ch, unsub, subscribeErr := runner.Subscribe(targetJobID, 0)
	if subscribeErr != nil {
		t.Fatalf("Subscribe 失败: %v", subscribeErr)
	}
	defer unsub()
	var sseJob Job
	sseTimeout := time.NewTimer(5 * time.Second)
	defer sseTimeout.Stop()
	for sseJob.Status == "" {
		select {
		case event, ok := <-ch:
			if !ok {
				t.Fatal("maybeStart-closed 事件流在 finished 前关闭")
			}
			if event.Type == "finished" {
				sseJob = event.Job
			}
		case <-sseTimeout.C:
			t.Fatal("maybeStart-closed SSE 未在5秒内收到 finished")
		}
	}
	if sseJob.Status != StatusFailed || sseJob.QueuePosition != 0 ||
		sseJob.Error != memJob.Error || !sseJob.FinishedAt.Equal(memJob.FinishedAt) {
		t.Fatalf("SSE 与内存终态不一致: sse=%+v memory=%+v", sseJob, memJob)
	}

	// 验证 DB
	var dbRun store.CheckRun
	row := st.QueryRowForTest(ctx, `SELECT status, payload FROM check_runs WHERE id = ?`, targetJobID)
	if err := row.Scan(&dbRun.Status, &dbRun.Payload); err != nil {
		t.Fatalf("查询 DB 失败: %v", err)
	}
	var dbJob Job
	if err := json.Unmarshal(dbRun.Payload, &dbJob); err != nil {
		t.Fatalf("解析 DB payload 失败: %v", err)
	}
	if dbJob.Status != StatusFailed || dbJob.QueuePosition != 0 {
		t.Errorf("DB status=%s position=%d，应为 failed/0", dbJob.Status, dbJob.QueuePosition)
	}
	if dbJob.Error != memJob.Error {
		t.Errorf("DB Error 应与内存一致，DB=%s, Mem=%s", dbJob.Error, memJob.Error)
	}
	if !dbJob.FinishedAt.Equal(memJob.FinishedAt) {
		t.Errorf("DB FinishedAt 应与内存一致")
	}

	// 重开 Store 验证
	if err := st.Close(); err != nil {
		t.Fatalf("关闭 Store 失败: %v", err)
	}
	st, err = store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重开数据库失败: %v", err)
	}
	defer st.Close()

	var dbRun2 store.CheckRun
	row = st.QueryRowForTest(ctx, `SELECT status, payload FROM check_runs WHERE id = ?`, targetJobID)
	if err := row.Scan(&dbRun2.Status, &dbRun2.Payload); err != nil {
		t.Fatalf("重开后查询 DB 失败: %v", err)
	}
	var dbJob2 Job
	if err := json.Unmarshal(dbRun2.Payload, &dbJob2); err != nil {
		t.Fatalf("重开后解析 payload 失败: %v", err)
	}
	if dbJob2.Status != StatusFailed || dbJob2.QueuePosition != 0 {
		t.Errorf("重开后 DB 应为 failed/0")
	}
	if dbJob2.Error != memJob.Error || !dbJob2.FinishedAt.Equal(memJob.FinishedAt) {
		t.Errorf("重开后 DB 终态字段应与内存一致")
	}

	t.Log("maybeStart-closed 一致性检查通过")
}
