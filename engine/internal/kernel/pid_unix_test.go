//go:build !windows

package kernel

import (
	"fmt"
	"syscall"
)

// checkGone 用信号 0 探测 pid 是否还存在：ESRCH 说明已被回收。
func checkGone(pid int) error {
	err := syscall.Kill(pid, 0)
	if err == nil {
		return fmt.Errorf("pid %d 仍然存活", pid)
	}
	if err == syscall.EPERM {
		return fmt.Errorf("pid %d 被其他进程占用（权限不足无法判定）", pid)
	}
	return nil
}
