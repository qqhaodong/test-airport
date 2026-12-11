package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"sync"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/store"
)

// attachRunPersistence 保存排队、运行和终态快照，以及运行中的逐节点检查点。
// 重启对账保留已提交的结果，执行中的任务不会重新启动。
func attachRunPersistence(runner *check.Runner, st *store.Store, logger *slog.Logger) {
	if runner == nil || st == nil {
		return
	}
	p := newCheckRunPersistence(st, logger)
	runner.SetOnStateChange(p.save)
	runner.SetOnFinished(p.save)
	runner.SetOnProgress(p.progress)
}

type checkRunPersistence struct {
	st             *store.Store
	logger         *slog.Logger
	updateProgress func(context.Context, string, []byte, int, []byte) error
	progressMu     sync.Mutex
}

func newCheckRunPersistence(st *store.Store, logger *slog.Logger) *checkRunPersistence {
	if logger == nil {
		logger = slog.Default()
	}
	return &checkRunPersistence{st: st, logger: logger, updateProgress: st.UpdateCheckRunProgress}
}

func (p *checkRunPersistence) save(job check.Job) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	record, err := checkRunRecord(job)
	if err == nil {
		if job.Status == check.StatusRunning {
			err = p.st.StartCheckRun(ctx, record)
		} else {
			err = p.st.SaveCheckRun(ctx, record)
		}
	}
	if err != nil {
		p.logger.Error("persist check run failed", "run_id", job.ID, "status", job.Status, "error", err)
		return fmt.Errorf("持久化检查任务失败: %w", err)
	}
	return nil
}

func checkRunRecord(job check.Job) (store.CheckRun, error) {
	payload, err := json.Marshal(job)
	if err != nil {
		return store.CheckRun{}, fmt.Errorf("序列化检查任务失败: %w", err)
	}
	return store.CheckRun{
		ID:              job.ID,
		ClientRequestID: job.ClientRequestID,
		Status:          string(job.Status),
		CreatedAt:       job.CreatedAt,
		Payload:         payload,
	}, nil
}

// progress 以数据库中实际观察到的完整载荷为 CAS 令牌。逐节点回调可以乱序到达，
// Runner 同时只处理一个任务。序列化进程内的读写，避免节点并发时反复争抢同一令牌。
// 重试共享截止时间，后续快照仍可补写先前失败的结果。
func (p *checkRunPersistence) progress(job check.Job) error {
	if job.Status != check.StatusRunning || job.Completed <= 0 {
		return nil
	}
	candidate, err := checkRunRecord(job)
	if err != nil {
		p.logger.Warn("marshal check run progress failed", "run_id", job.ID, "error", err)
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
retry:
	for _, delay := range []time.Duration{0, 20 * time.Millisecond, 40 * time.Millisecond} {
		if delay > 0 {
			select {
			case <-ctx.Done():
				err = ctx.Err()
				break retry
			case <-time.After(delay):
			}
		}
		err = p.checkpoint(ctx, job, candidate)
		if err == nil || errors.Is(err, store.ErrCheckRunAlreadyApplied) {
			return nil
		}
	}
	p.logger.Warn("persist check run progress failed", "run_id", job.ID, "completed", job.Completed, "error", err)
	return err
}

func (p *checkRunPersistence) checkpoint(ctx context.Context, job check.Job, candidate store.CheckRun) error {
	p.progressMu.Lock()
	defer p.progressMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := p.st.GetCheckRun(ctx, job.ID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && current.Status == string(check.StatusQueued)) {
		// 初始 running 写入失败时，第一份进度快照也能建立 running 行。
		// SQL 限制只允许插入空行或更新 queued，不能覆盖并发完成的检查点或终态。
		return p.st.StartCheckRun(ctx, candidate)
	}
	if err != nil {
		return err
	}
	if current.Status != string(check.StatusRunning) {
		return nil
	}
	var prior struct {
		Completed int `json:"completed"`
	}
	if err := json.Unmarshal(current.Payload, &prior); err != nil {
		return fmt.Errorf("解析检查点旧载荷失败: %w", err)
	}
	if prior.Completed >= job.Completed {
		return nil
	}
	// 两份快照必须描述同一次运行。后续回调可补写结果，不能把运行选项、
	// 队列信息等字段替换成旧值。Store 再按完整令牌原子校验结果保序并落库。
	if !sameCheckRun(current.Payload, candidate.Payload) {
		return store.ErrCheckRunConflict
	}
	return p.updateProgress(ctx, job.ID, current.Payload, job.Completed, candidate.Payload)
}

func sameCheckRun(a, b []byte) bool {
	var current, candidate map[string]json.RawMessage
	if json.Unmarshal(a, &current) != nil || json.Unmarshal(b, &candidate) != nil || current == nil || candidate == nil {
		return false
	}
	for _, key := range []string{"completed", "results"} {
		delete(current, key)
		delete(candidate, key)
	}
	return reflect.DeepEqual(current, candidate)
}
