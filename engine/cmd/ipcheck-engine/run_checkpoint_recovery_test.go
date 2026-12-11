package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"syscall"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/handshake"
	"ipcheck/engine/internal/store"
)

func checkpointJob(id string, status check.Status, results ...check.NodeResult) check.Job {
	return check.Job{
		ID:        id,
		Status:    status,
		CreatedAt: time.Unix(1, 0).UTC(),
		StartedAt: time.Unix(2, 0).UTC(),
		Total:     3,
		Completed: len(results),
		Results:   append([]check.NodeResult{}, results...),
	}
}

func checkpointResult(id string) check.NodeResult {
	return check.NodeResult{NodeID: id, NodeName: id, Protocol: "test", Status: "ok", DurationMS: 1}
}

type checkpointOrderExecutor struct {
	secondStarted chan struct{}
	secondRelease chan struct{}
	thirdStarted  chan struct{}
	thirdRelease  chan struct{}
}

func (e *checkpointOrderExecutor) Run(ctx context.Context, node check.NodeRef, _ check.Options) check.NodeResult {
	switch node.ID {
	case "synthetic-1":
		close(e.secondStarted)
		select {
		case <-e.secondRelease:
		case <-ctx.Done():
		}
	case "synthetic-2":
		close(e.thirdStarted)
		select {
		case <-e.thirdRelease:
		case <-ctx.Done():
		}
	}
	return checkpointResult(node.ID)
}

func TestProgressCheckpointsSurviveConcurrentOutOfOrderCallbacks(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	p := newCheckRunPersistence(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	executor := &checkpointOrderExecutor{
		secondStarted: make(chan struct{}),
		secondRelease: make(chan struct{}),
		thirdStarted:  make(chan struct{}),
		thirdRelease:  make(chan struct{}),
	}
	runner := check.NewRunner(executor)
	runner.SetMaxNodeConcurrency(2)
	runner.SetOnStateChange(p.save)
	runner.SetOnFinished(p.save)
	firstCheckpointEntered := make(chan struct{})
	releaseFirstCheckpoint := make(chan struct{})
	firstCheckpointReturned := make(chan struct{})
	runner.SetOnProgress(func(job check.Job) error {
		if job.Completed != 1 {
			return p.progress(job)
		}
		close(firstCheckpointEntered)
		<-releaseFirstCheckpoint
		defer close(firstCheckpointReturned)
		return p.progress(job)
	})
	t.Cleanup(func() {
		for _, gate := range []chan struct{}{releaseFirstCheckpoint, executor.secondRelease, executor.thirdRelease} {
			select {
			case <-gate:
			default:
				close(gate)
			}
		}
		shutdownCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := runner.Shutdown(shutdownCtx); err != nil {
			t.Error(err)
		}
	})

	job, err := runner.Start([]check.NodeRef{
		{ID: "synthetic-0", Name: "synthetic-0", Protocol: "test"},
		{ID: "synthetic-1", Name: "synthetic-1", Protocol: "test"},
		{ID: "synthetic-2", Name: "synthetic-2", Protocol: "test"},
	}, check.Options{})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-firstCheckpointEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("first progress callback did not reach its gate")
	}
	select {
	case <-executor.secondStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("second executor did not start")
	}
	close(executor.secondRelease)
	select {
	case <-executor.thirdStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("third executor did not hold the run open")
	}

	latest := waitPersisted(t, st, job.ID, func(job check.Job) bool {
		return job.Status == check.StatusRunning && job.Completed == 2
	})
	if len(latest.Results) != 2 || latest.Results[0].NodeID != "synthetic-0" || latest.Results[1].NodeID != "synthetic-1" {
		t.Fatalf("newer running snapshot lost or reordered results: completed=%d results=%d", latest.Completed, len(latest.Results))
	}

	// The first callback was delayed before entering the persistence writer. Let the
	// newer callback finish first, then release the stale snapshot and verify it cannot
	// move the stored progress backwards.
	close(releaseFirstCheckpoint)
	select {
	case <-firstCheckpointReturned:
	case <-time.After(5 * time.Second):
		t.Fatal("stale progress callback did not return")
	}
	stale := readPersistedJob(t, st, job.ID)
	if stale.Status != check.StatusRunning || stale.Completed != 2 || len(stale.Results) != 2 {
		t.Fatalf("out-of-order callback regressed persisted progress: status=%s completed=%d results=%d", stale.Status, stale.Completed, len(stale.Results))
	}

	close(executor.thirdRelease)
	if done := waitPersisted(t, st, job.ID, func(job check.Job) bool { return job.Status == check.StatusDone }); done.Completed != 3 {
		t.Fatalf("terminal snapshot did not include the final result: completed=%d", done.Completed)
	}
}

func TestProgressCheckpointRecoversWithoutPersistedRunningState(t *testing.T) {
	for _, priorStatus := range []string{"missing", "queued"} {
		t.Run(priorStatus, func(t *testing.T) {
			ctx := context.Background()
			st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			p := newCheckRunPersistence(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
			if priorStatus == "queued" {
				if err := p.save(checkpointJob("running-start", check.StatusQueued)); err != nil {
					t.Fatal(err)
				}
			}
			candidate := checkpointJob("running-start", check.StatusRunning, checkpointResult("synthetic-0"))
			if err := p.progress(candidate); err != nil {
				t.Fatal(err)
			}
			got := readPersistedJob(t, st, candidate.ID)
			if got.Status != check.StatusRunning || got.Completed != 1 || !reflect.DeepEqual(got.Results, candidate.Results) {
				t.Fatal("检查点未能补写缺失的运行状态及节点结果")
			}
		})
	}
}

func TestProgressCheckpointRetriesTemporaryWriteFailure(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	p := newCheckRunPersistence(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	initial := checkpointJob("temporary-failure", check.StatusRunning)
	if err := p.save(initial); err != nil {
		t.Fatal(err)
	}
	write := p.updateProgress
	calls := 0
	p.updateProgress = func(ctx context.Context, id string, oldPayload []byte, completed int, payload []byte) error {
		calls++
		if calls == 1 {
			return errors.New("temporary checkpoint write failure")
		}
		return write(ctx, id, oldPayload, completed, payload)
	}

	candidate := checkpointJob("temporary-failure", check.StatusRunning, checkpointResult("synthetic-0"))
	if err := p.progress(candidate); err != nil {
		t.Fatal(err)
	}
	persisted := readPersistedJob(t, st, candidate.ID)
	if calls != 2 || persisted.Completed != 1 || len(persisted.Results) != 1 {
		t.Fatalf("temporary failure was not retried: calls=%d completed=%d results=%d", calls, persisted.Completed, len(persisted.Results))
	}

	interruption := errors.New("checkpoint storage temporarily unavailable")
	p.updateProgress = func(context.Context, string, []byte, int, []byte) error { return interruption }
	second := checkpointJob(initial.ID, check.StatusRunning, checkpointResult("synthetic-0"), checkpointResult("synthetic-1"))
	if err := p.progress(second); !errors.Is(err, interruption) {
		t.Fatalf("持续失败未返回存储错误: %v", err)
	}
	if got := readPersistedJob(t, st, initial.ID); !reflect.DeepEqual(got.Results, persisted.Results) || got.Completed != 1 {
		t.Fatal("失败的检查点改写了已提交结果")
	}
	p.updateProgress = write
	third := checkpointJob(initial.ID, check.StatusRunning, second.Results[0], second.Results[1], checkpointResult("synthetic-2"))
	if err := p.progress(third); err != nil {
		t.Fatal(err)
	}
	if got := readPersistedJob(t, st, initial.ID); !reflect.DeepEqual(got.Results, third.Results) || got.Completed != 3 {
		t.Fatal("后续检查点未补写失败期间的节点结果")
	}
}

func TestProgressCheckpointReloadsStalePayloadToken(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	p := newCheckRunPersistence(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	first := checkpointResult("synthetic-0")
	second := checkpointResult("synthetic-1")
	initial := checkpointJob("stale-cas", check.StatusRunning)
	if err := p.save(initial); err != nil {
		t.Fatal(err)
	}
	intervening, err := checkRunRecord(checkpointJob(initial.ID, check.StatusRunning, second))
	if err != nil {
		t.Fatal(err)
	}
	write := p.updateProgress
	calls := 0
	p.updateProgress = func(ctx context.Context, id string, oldPayload []byte, completed int, payload []byte) error {
		calls++
		if calls == 1 {
			// A later input slot was the first to finish. Commit it after the writer
			// observed the empty row, so the now-stale first CAS must fail.
			if err := write(ctx, id, oldPayload, 1, intervening.Payload); err != nil {
				t.Fatal(err)
			}
			err := write(ctx, id, oldPayload, completed, payload)
			if !errors.Is(err, store.ErrCheckRunConflict) {
				t.Fatalf("过期载荷令牌未返回冲突: %v", err)
			}
			return err
		}
		if !bytes.Equal(oldPayload, intervening.Payload) {
			t.Fatal("重试未重新读到已提交的完整载荷")
		}
		return write(ctx, id, oldPayload, completed, payload)
	}
	candidate := checkpointJob(initial.ID, check.StatusRunning, first, second)
	if err := p.progress(candidate); err != nil {
		t.Fatal(err)
	}
	got := readPersistedJob(t, st, candidate.ID)
	if calls != 2 || got.Completed != 2 || !reflect.DeepEqual(got.Results, candidate.Results) {
		t.Fatal("重读令牌后未按输入顺序补齐已提交结果")
	}
}

func TestTerminalSaveWinsRaceWithProgressCheckpoint(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	p := newCheckRunPersistence(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	initial := checkpointJob("terminal-race", check.StatusRunning)
	if err := p.save(initial); err != nil {
		t.Fatal(err)
	}
	write := p.updateProgress
	checkpointEntered := make(chan struct{})
	releaseCheckpoint := make(chan struct{})
	p.updateProgress = func(ctx context.Context, id string, oldPayload []byte, completed int, payload []byte) error {
		close(checkpointEntered)
		<-releaseCheckpoint
		return write(ctx, id, oldPayload, completed, payload)
	}

	candidate := checkpointJob("terminal-race", check.StatusRunning, checkpointResult("synthetic-0"))
	progressDone := make(chan struct{})
	go func() {
		defer close(progressDone)
		_ = p.progress(candidate)
	}()
	select {
	case <-checkpointEntered:
	case <-time.After(5 * time.Second):
		t.Fatal("progress checkpoint did not enter the test gate")
	}

	terminal := candidate
	terminal.Status = check.StatusDone
	terminal.FinishedAt = time.Now().UTC()
	if err := p.save(terminal); err != nil {
		close(releaseCheckpoint)
		t.Fatal(err)
	}
	close(releaseCheckpoint)
	select {
	case <-progressDone:
	case <-time.After(5 * time.Second):
		t.Fatal("progress checkpoint did not finish")
	}

	before := readPersistedJob(t, st, candidate.ID)
	if before.Status != check.StatusDone || before.Completed != 1 || len(before.Results) != 1 {
		t.Fatalf("terminal save lost progress: status=%s completed=%d results=%d", before.Status, before.Completed, len(before.Results))
	}
	beforeRecord, err := st.GetCheckRun(ctx, candidate.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.progress(candidate); err != nil {
		t.Fatal(err)
	}
	afterRecord, err := st.GetCheckRun(ctx, candidate.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(beforeRecord.Payload, afterRecord.Payload) || afterRecord.Status != string(check.StatusDone) {
		t.Fatal("late running checkpoint changed a terminal record")
	}
}

const (
	checkpointProcessModeEnv = "IPCHECK_CHECKPOINT_PROCESS_MODE"
	checkpointProcessDirEnv  = "IPCHECK_CHECKPOINT_PROCESS_DIR"
	checkpointProcessToken   = "synthetic-checkpoint-recovery-token"
)

func TestCheckpointSIGKILLThenNewProcessRecoversSQLite(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGKILL is a Unix process signal")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	dir := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(dir, "ipcheck.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	writer := startCheckpointHelper(t, ctx, "write", dir)
	var before check.Job
	for before.ID == "" && ctx.Err() == nil {
		runs, err := st.ListCheckRuns(ctx, 0)
		if err == nil && len(runs) == 1 && runs[0].Status == string(check.StatusRunning) {
			var running check.Job
			if err := json.Unmarshal(runs[0].Payload, &running); err != nil {
				t.Fatal(err)
			}
			if running.Completed == 1 {
				before = running
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if before.Status != check.StatusRunning || before.Total != 2 || len(before.Results) != 1 || before.Results[0].NodeID != "synthetic-0" {
		t.Fatal("独立连接未读到子进程提交的逐节点结果")
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if err := writer.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	var exitErr *exec.ExitError
	if err := writer.Wait(); !errors.As(err, &exitErr) {
		t.Fatalf("检查子进程退出状态: %v", err)
	}
	status, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGKILL {
		t.Fatalf("检查子进程未因 SIGKILL 退出: %v", exitErr)
	}

	restarted := startCheckpointHelper(t, ctx, "restart", dir)
	client := &http.Client{Timeout: time.Second}
	var info handshake.Info
	var recovered check.Job
	for recovered.ID == "" && ctx.Err() == nil {
		info, err = handshake.Read(dir)
		if err == nil && info.PID == restarted.Process.Pid {
			response, err := checkpointEngineRequest(ctx, client, http.MethodGet, info.BaseURL+"/api/v1/runs/"+before.ID)
			if err == nil {
				decodeErr := json.NewDecoder(response.Body).Decode(&recovered)
				_ = response.Body.Close()
				if response.StatusCode != http.StatusOK || decodeErr != nil {
					t.Fatalf("已重启引擎读取中断记录失败: HTTP %d, %v", response.StatusCode, decodeErr)
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if recovered.ID != before.ID || recovered.Status != check.StatusInterrupted || recovered.FinishedAt.IsZero() ||
		recovered.Total != before.Total || recovered.Completed != before.Completed || !reflect.DeepEqual(recovered.Results, before.Results) {
		t.Fatalf("重启后未完整恢复已提交结果: status=%s completed=%d results=%d", recovered.Status, recovered.Completed, len(recovered.Results))
	}
	response, err := checkpointEngineRequest(ctx, client, http.MethodPost, info.BaseURL+"/internal/shutdown")
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		t.Fatalf("重启的引擎拒绝正常关闭: HTTP %d", response.StatusCode)
	}
	if err := restarted.Wait(); err != nil {
		t.Fatalf("重启的引擎关闭失败: %v", err)
	}
}

func checkpointEngineRequest(ctx context.Context, client *http.Client, method, url string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+checkpointProcessToken)
	return client.Do(request)
}

func startCheckpointHelper(t *testing.T, ctx context.Context, mode, dir string) *exec.Cmd {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestCheckpointProcessHelper$")
	cmd.Env = append(os.Environ(),
		checkpointProcessModeEnv+"="+mode,
		checkpointProcessDirEnv+"="+dir,
		"IPCHECK_TOKEN="+checkpointProcessToken,
		"IPCHECK_PORT=0",
		"IPCHECK_MIHOMO_BINARY="+filepath.Join(dir, "missing-mihomo"),
		"IPCHECK_TEST_KERNEL=0",
		"IPCHECK_PROXY_BRIDGE=0",
	)
	var logs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
		if t.Failed() {
			t.Logf("%s 子进程日志:\n%s", mode, logs.String())
		}
	})
	return cmd
}

func TestCheckpointProcessHelper(t *testing.T) {
	dir := os.Getenv(checkpointProcessDirEnv)
	switch os.Getenv(checkpointProcessModeEnv) {
	case "write":
		st, err := store.Open(context.Background(), filepath.Join(dir, "ipcheck.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		executor := &progressExecutor{secondStarted: make(chan struct{}), release: make(chan struct{})}
		runner := check.NewRunner(executor)
		attachRunPersistence(runner, st, slog.New(slog.NewTextHandler(os.Stderr, nil)))
		if _, err := runner.Start([]check.NodeRef{
			{ID: "synthetic-0", Name: "合成节点 0", Protocol: "ss"},
			{ID: "synthetic-1", Name: "合成节点 1", Protocol: "ss"},
		}, check.Options{}); err != nil {
			t.Fatal(err)
		}
		<-time.After(30 * time.Second)
		t.Fatal("写入子进程等候 SIGKILL 超时")
	case "restart":
		flag.CommandLine = flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
		os.Args = []string{os.Args[0], "-dev", "-data-dir", dir}
		if err := run(); err != nil {
			t.Fatal(err)
		}
	default:
		t.Skip("进程测试辅助入口")
	}
}
