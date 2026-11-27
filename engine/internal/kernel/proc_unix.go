//go:build !windows

package kernel

import (
	"errors"
	"os"
	"syscall"
)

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
func groupAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(-pid, 0)
	if err == nil {
		return true
	}
	return errors.Is(err, syscall.EPERM)
}

// terminate 是「先礼」：整组 SIGTERM，让内核有机会关监听、写完日志。
func terminate(process *os.Process) {
	if process == nil {
		return
	}
	if err := signalGroup(process.Pid, syscall.SIGTERM); err != nil {
		_ = process.Signal(syscall.SIGTERM)
	}
}

// killGroup 是「后兵」：整组 SIGKILL，并补一刀给主进程（组信号可能因竞态漏掉它）。
func killGroup(process *os.Process) {
	if process == nil {
		return
	}
	_ = signalGroup(process.Pid, syscall.SIGKILL)
	_ = process.Kill()
}
