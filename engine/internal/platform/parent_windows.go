//go:build windows

package platform

import (
	"context"
	"fmt"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// getProcessCreationTime 获取进程的创建时间。
func getProcessCreationTime(handle windows.Handle) (time.Time, error) {
	var creation, exit, kernel, user windows.Filetime
	err := windows.GetProcessTimes(handle, &creation, &exit, &kernel, &user)
	if err != nil {
		return time.Time{}, fmt.Errorf("获取进程时间失败: %w", err)
	}
	return time.Unix(0, creation.Nanoseconds()), nil
}

// openParentWithValidation 打开父进程句柄并验证其身份（通过创建时间）。
// 返回父进程句柄（调用方负责关闭）或错误。
func openParentWithValidation() (windows.Handle, error) {
	// 1. 获取父进程 PID
	parentPID := os.Getppid()

	// 检查 PID 有效性：Go syscall Windows Getppid 在条目不可见时可能返回 -1
	if parentPID <= 0 {
		return 0, fmt.Errorf("父进程 PID 无效: %d（进程可能已退出或不可见）", parentPID)
	}

	// 防止 -1 转换为 UINT_MAX 静默变成"禁用监护"
	if parentPID == -1 {
		return 0, fmt.Errorf("父进程 PID 为 -1（创建条目不可见）")
	}

	// 2. 打开父进程句柄（SYNCHRONIZE 用于等待，QUERY_INFORMATION 用于获取时间）
	parentHandle, err := windows.OpenProcess(
		windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION,
		false,
		uint32(parentPID),
	)
	if err != nil {
		return 0, fmt.Errorf("打开父进程句柄失败（PID %d）: %w", parentPID, err)
	}

	// 3. 获取父进程创建时间
	parentCreation, err := getProcessCreationTime(parentHandle)
	if err != nil {
		return 0, joinParentCloseError(
			fmt.Errorf("获取父进程创建时间失败: %w", err),
			windows.CloseHandle(parentHandle),
		)
	}

	// 4. 获取当前进程句柄和创建时间
	currentHandle, err := windows.GetCurrentProcess()
	if err != nil {
		return 0, joinParentCloseError(
			fmt.Errorf("获取当前进程句柄失败: %w", err),
			windows.CloseHandle(parentHandle),
		)
	}

	currentCreation, err := getProcessCreationTime(currentHandle)
	if err != nil {
		return 0, joinParentCloseError(
			fmt.Errorf("获取当前进程创建时间失败: %w", err),
			windows.CloseHandle(parentHandle),
		)
	}

	// 5. 验证父进程确实是创建当前进程的先行实例（父进程应该更早创建）
	if !parentCreation.Before(currentCreation) {
		return 0, joinParentCloseError(
			fmt.Errorf(
				"父进程身份验证失败：父进程创建时间 %v 不早于当前进程 %v（可能 PID 被复用）",
				parentCreation, currentCreation,
			),
			windows.CloseHandle(parentHandle),
		)
	}

	// 验证通过，返回父进程句柄
	return parentHandle, nil
}

// WatchParent 每 interval 检查一次父进程是否退出（Windows 专用实现）。
// 使用进程句柄而非 PID，避免 PID 复用导致的误判。
// 父进程消失时调用 onParentExit 并返回；ctx 取消时直接返回。
//
// Fail-closed 策略：句柄获取/验证失败立即触发 shutdown，不得关闭监护后继续服务。
func WatchParent(ctx context.Context, interval time.Duration, onParentExit func(error)) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	watchParentWithObserver(ctx, interval, func() (parentObserver, error) {
		handle, err := openParentWithValidation()
		if err != nil {
			return nil, err
		}
		return windowsParentObserver{handle: handle}, nil
	}, onParentExit)
}

type windowsParentObserver struct{ handle windows.Handle }

func (o windowsParentObserver) Exited() (bool, error) {
	event, err := windows.WaitForSingleObject(o.handle, 0)
	if err != nil {
		return false, fmt.Errorf("WaitForSingleObject(parent): %w", err)
	}
	switch event {
	case windows.WAIT_OBJECT_0:
		return true, nil
	case 0x00000102: // WAIT_TIMEOUT
		return false, nil
	default:
		return false, fmt.Errorf("WaitForSingleObject(parent) returned %d", event)
	}
}

func (o windowsParentObserver) Close() error {
	if err := windows.CloseHandle(o.handle); err != nil {
		return fmt.Errorf("CloseHandle(parent): %w", err)
	}
	return nil
}

// ParentChanged 在 Windows 专用实现中未使用（由 WatchParent 内部处理）。
// 保留函数以满足跨平台接口一致性。
func ParentChanged(initial, current int) bool {
	if initial <= 1 {
		return false
	}
	return current != initial || current <= 1
}
