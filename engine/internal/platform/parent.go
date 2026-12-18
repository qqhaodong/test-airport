//go:build !windows

// Package platform 收敛平台差异；其他包不得出现 runtime.GOOS 分支。
package platform

import (
	"context"
	"os"
	"time"
)

// WatchParent 每 interval 检查一次父进程是否变化（Unix 专用实现）。
// 父进程消失时调用 onParentExit 并返回；ctx 取消时直接返回。
// Electron 崩溃或被强杀时，引擎依靠这条看护自行退出并清理 mihomo。
func WatchParent(ctx context.Context, interval time.Duration, onParentExit func(error)) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	initial := os.Getppid()
	if initial <= 1 {
		return
	}
	watchParentWithObserver(ctx, interval, func() (parentObserver, error) {
		return &unixParentObserver{initial: initial}, nil
	}, onParentExit)
}

type unixParentObserver struct{ initial int }

func (o *unixParentObserver) Exited() (bool, error) {
	return ParentChanged(o.initial, os.Getppid()), nil
}

func (*unixParentObserver) Close() error { return nil }

// ParentChanged 判断父进程是否已经消失。
// 初始父进程为 1 或无效值时不在启动瞬间误判。
func ParentChanged(initial, current int) bool {
	if initial <= 1 {
		return false
	}
	return current != initial || current <= 1
}
