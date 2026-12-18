//go:build windows

package kernel

import (
	"fmt"
	"golang.org/x/sys/windows"
)

func checkGone(pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err == windows.ERROR_INVALID_PARAMETER {
		return nil
	}
	if err != nil {
		return err
	}
	windows.CloseHandle(h)
	return fmt.Errorf("pid %d 仍然存在", pid)
}
