//go:build windows

package kernel

import (
	"os"
	"syscall"
)

func sysProcAttr() *syscall.SysProcAttr { return nil }

// Windows 没有进程组信号语义；这里只杀主进程，并在 Stop 里返回明确说明。
func signalGroup(_ int, _ syscall.Signal) error { return nil }

func groupAlive(_ int) bool { return false }

func terminate(process *os.Process) {
	if process != nil {
		_ = process.Kill()
	}
}

func killGroup(process *os.Process) {
	if process != nil {
		_ = process.Kill()
	}
}
