//go:build !windows

package kernel

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
)

type platformJobOperations struct{}

func (platformJobOperations) GroupAlive(handle uintptr) (bool, error) {
	return groupAlive(handle)
}

func (platformJobOperations) KillGroup(handle uintptr, process childProcess) error {
	return killGroup(handle, process)
}

func (platformJobOperations) WaitExit(handle uintptr, timeout time.Duration) error {
	return waitJobExit(handle, timeout)
}

func (platformJobOperations) Close(handle uintptr) error {
	return cleanupJobHandle(handle)
}

// sysProcAttr 让内核进程独占一个进程组：退出时整组回收，避免 mihomo 派生的
// 子进程（例如 DNS 监听）在父进程被杀后继续活着变成孤儿。
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// signalGroup 向整个进程组发信号。pid 是组长 pid，负号表示组。
//
// 组长已经被回收（Wait 返回）时，只要组内还有成员，`kill(-pid, sig)` 依然有效，
// 这正是「主进程先退出、子进程还在」场景下必须做的事。
func signalGroup(pid int, sig syscall.Signal) error {
	if pid <= 0 {
		return nil
	}
	err := syscall.Kill(-pid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

// groupAlive 判断进程组里是否还有活着的成员。
// 返回 EPERM 说明有成员但没权限动它——同样算「还活着」。
// Unix 上 jobHandle 参数传入 PID。
func groupAlive(pidOrHandle uintptr) (bool, error) {
	pid := int(pidOrHandle)
	if pid <= 0 {
		return false, fmt.Errorf("无效的进程组 PID: %d", pid)
	}
	err := syscall.Kill(-pid, 0)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.EPERM) {
		return true, nil
	}
	if errors.Is(err, syscall.ESRCH) {
		return false, nil
	}
	return false, fmt.Errorf("检查进程组失败: %w", err)
}

// terminate 是「先礼」：整组 SIGTERM，让内核有机会关监听、写完日志。
func terminate(process childProcess) error {
	if process == nil {
		return fmt.Errorf("无效的进程对象（nil）")
	}
	if err := signalGroup(process.PID(), syscall.SIGTERM); err != nil {
		if killErr := process.Kill(); killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
			return errors.Join(err, killErr)
		}
	}
	return nil
}

// killGroup 是「后兵」：整组 SIGKILL，并补一刀给主进程（组信号可能因竞态漏掉它）。
// Unix 上 jobHandle 参数未使用。
func killGroup(pidOrHandle uintptr, process childProcess) error {
	if process == nil {
		return fmt.Errorf("无效的进程对象（nil）")
	}
	// A root process can already have been reaped while descendants remain in
	// its process group. In that case the direct Kill may return ESRCH/EPERM;
	// groupAlive below is the authoritative cleanup check.
	_ = signalGroup(process.PID(), syscall.SIGKILL)
	_ = process.Kill()
	return nil
}

// postSpawnSetup 在 Unix 上是空操作；进程组由 Setpgid 自动设置。
// 返回 PID 作为 "句柄"（用于 groupAlive 判断）。
// jobHandle 参数在 Unix 上未使用（保持跨平台接口一致）。
func postSpawnSetup(process *os.Process, jobHandle uintptr) (uintptr, error) {
	if process == nil {
		return 0, nil
	}
	return uintptr(process.Pid), nil
}

// waitJobExit 在 Unix 上是空操作（进程组清理由 groupAlive 循环处理）。
func waitJobExit(pidHandle uintptr, timeout time.Duration) error {
	return nil
}

// cleanupJobHandle 在 Unix 上是空操作（PID 不需要释放）。
func cleanupJobHandle(pidHandle uintptr) error {
	return nil
}
