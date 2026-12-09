//go:build windows

package platform

import (
	"fmt"
	"time"

	"golang.org/x/sys/windows"
)

// CurrentProcessCreationTime 返回当前进程的创建时间（Windows 实现）。
func CurrentProcessCreationTime() (time.Time, error) {
	handle, err := windows.GetCurrentProcess()
	if err != nil {
		return time.Time{}, fmt.Errorf("GetCurrentProcess: %w", err)
	}
	return getProcessCreationTime(handle)
}
