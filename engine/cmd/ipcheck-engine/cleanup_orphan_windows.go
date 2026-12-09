//go:build windows

package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

// cleanupOrphan 是 Windows 入口：身份判定与同一 handle 终止的编排位于平台无关的
// cleanupOrphanWithOps（cleanup_orphan.go），此文件只提供 Win32 syscall 适配。
func cleanupOrphan(pid int, expectedPath string, startedAt time.Time) error {
	return cleanupOrphanWithOps(win32OrphanOps{}, pid, expectedPath, startedAt)
}

// win32OrphanOps 将 orphanProcessOps 映射到 Win32 API。所有操作作用于 Open 返回的同一 handle。
type win32OrphanOps struct{}

const maxWinPath = 32768

func (win32OrphanOps) Open(pid uint32) (processHandle, error) {
	const access = windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.PROCESS_TERMINATE | windows.SYNCHRONIZE
	h, err := windows.OpenProcess(access, false, pid)
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
			return 0, fmt.Errorf("%w: PID %d", ErrOrphanProcessMissing, pid)
		}
		return 0, fmt.Errorf("OpenProcess: %w", err)
	}
	if h == 0 || h == windows.InvalidHandle {
		return 0, errors.New("OpenProcess returned invalid handle")
	}
	return processHandle(h), nil
}

func (win32OrphanOps) ImagePath(h processHandle) (string, error) {
	for n := uint32(windows.MAX_PATH); n <= maxWinPath; n *= 2 {
		buf := make([]uint16, n)
		size := n
		err := windows.QueryFullProcessImageName(windows.Handle(h), 0, &buf[0], &size)
		if err == nil {
			return windows.UTF16ToString(buf[:size]), nil
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
			return "", fmt.Errorf("QueryFullProcessImageNameW: %w", err)
		}
	}
	return "", errors.New("QueryFullProcessImageNameW: path exceeds maximum length")
}

func (win32OrphanOps) CreationTime(h processHandle) (time.Time, error) {
	var c, e, k, u windows.Filetime
	if err := windows.GetProcessTimes(windows.Handle(h), &c, &e, &k, &u); err != nil {
		return time.Time{}, fmt.Errorf("GetProcessTimes: %w", err)
	}
	if c.HighDateTime == 0 && c.LowDateTime == 0 {
		return time.Time{}, errors.New("GetProcessTimes: zero creation FILETIME")
	}
	return time.Unix(0, c.Nanoseconds()).UTC(), nil
}

// NormalizePath：绝对化 + Clean + GetLongPathNameW（展开 8.3 短名）；失败即 fail-closed。
func (win32OrphanOps) NormalizePath(p string) (string, error) {
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("process path must be absolute: %q", p)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	abs = filepath.Clean(abs)
	ptr, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return "", err
	}
	for n := uint32(windows.MAX_PATH); n <= maxWinPath; n *= 2 {
		buf := make([]uint16, n)
		got, err := windows.GetLongPathName(ptr, &buf[0], n)
		if err != nil {
			return "", fmt.Errorf("GetLongPathNameW: %w", err)
		}
		if got == 0 {
			return "", errors.New("GetLongPathNameW returned 0")
		}
		if got < n {
			return windows.UTF16ToString(buf[:got]), nil
		}
	}
	return "", errors.New("GetLongPathNameW: path exceeds maximum length")
}

func (win32OrphanOps) Terminate(h processHandle, code uint32) error {
	handle := windows.Handle(h)
	state, err := windows.WaitForSingleObject(handle, 0)
	if err != nil {
		return fmt.Errorf("WaitForSingleObject before terminate: %w", err)
	}
	if state == windows.WAIT_OBJECT_0 {
		return nil
	}
	if state != 0x00000102 { // WAIT_TIMEOUT
		return fmt.Errorf("WaitForSingleObject before terminate returned %d", state)
	}
	if err := windows.TerminateProcess(handle, code); err != nil {
		return fmt.Errorf("TerminateProcess: %w", err)
	}
	return nil
}

func (win32OrphanOps) Wait(h processHandle) error {
	result, err := windows.WaitForSingleObject(windows.Handle(h), 3000)
	if err != nil {
		return fmt.Errorf("WaitForSingleObject after terminate: %w", err)
	}
	if result == windows.WAIT_OBJECT_0 {
		return nil
	}
	return fmt.Errorf("terminated process did not exit within 3s (wait result %d)", result)
}

func (win32OrphanOps) Close(h processHandle) error {
	if err := windows.CloseHandle(windows.Handle(h)); err != nil {
		return fmt.Errorf("CloseHandle: %w", err)
	}
	return nil
}
