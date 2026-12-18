package check

import (
	"context"
	"errors"
)

// ErrExclusiveBusy 表示串行通道正被检查任务或另一个独占写操作占用。
// 它包装 ErrBusy，调用方既可以按「队列忙」统一处理，也可以单独识别。
var ErrExclusiveBusy = errors.Join(ErrBusy, errors.New("check: 串行通道正被占用，独占写操作未开始"))

// ExclusiveState 是当前独占写操作的可观测快照（空 Label 表示没有）。
type ExclusiveState struct {
	Label string `json:"label,omitempty"`
}

// AcquireExclusive 占用检查队列的串行通道，用于订阅刷新这类会整体替换节点快照
// 与运行配置的写操作。
//
// 为什么不并发：刷新会在检查读取节点、生成内核配置的同时删改节点行，检查结果
// 会落到已被替换的节点上，口径失真。所以与检查共用「同一时刻只有一个写入者」：
//   - 有检查在跑、有检查在排队，或已有独占操作时，立即返回 ErrExclusiveBusy，
//     不插队到排队检查前面；调用方（调度器）把这次刷新留到下一个 tick；
//   - 占用期间 StartSpec 照常受理，但只排队不开跑，release 后按 FIFO 开跑；
//   - 返回的 ctx 派生自 Runner 父上下文与调用方 ctx，Shutdown 会取消它并等待 release。
//
// release 必须且只能调用一次（重复调用是 no-op）。
func (r *Runner) AcquireExclusive(ctx context.Context, label string) (context.Context, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if label == "" {
		label = "exclusive"
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, nil, ErrRunnerClosed
	}
	if err := r.parent.Err(); err != nil {
		r.mu.Unlock()
		return nil, nil, ErrRunnerClosed
	}
	if r.active != "" || r.exclusive != "" || len(r.queue) > 0 {
		r.mu.Unlock()
		return nil, nil, ErrExclusiveBusy
	}
	opCtx, cancel := context.WithCancel(r.parent)
	stop := context.AfterFunc(ctx, cancel)
	done := make(chan struct{})
	r.exclusive = label
	r.exclusiveCancel = cancel
	r.exclusiveDone = done
	r.mu.Unlock()

	released := false
	release := func() {
		r.mu.Lock()
		if released {
			r.mu.Unlock()
			return
		}
		released = true
		stop()
		cancel()
		r.exclusive = ""
		r.exclusiveCancel = nil
		r.exclusiveDone = nil
		close(done)
		r.mu.Unlock()
		// 占用期间受理的检查都在排队，放行队首。
		r.startNext()
	}
	return opCtx, release, nil
}

// RunExclusive 是 AcquireExclusive 的便捷形式：占用通道执行 fn，结束后释放。
func (r *Runner) RunExclusive(ctx context.Context, label string, fn func(ctx context.Context) error) error {
	opCtx, release, err := r.AcquireExclusive(ctx, label)
	if err != nil {
		return err
	}
	defer release()
	return fn(opCtx)
}

// Exclusive 返回当前独占写操作的快照，供调度状态与诊断展示。
func (r *Runner) Exclusive() ExclusiveState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return ExclusiveState{Label: r.exclusive}
}
