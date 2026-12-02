//go:build linux

package export

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// atomicPublishPlatform 在 Linux 上使用 renameat2(RENAME_NOREPLACE) 实现原子 no-replace 操作。
// 若目标已存在，失败并返回 EEXIST；没有竞态窗口。
func atomicPublishPlatform(tempPath, finalPath string) error {
	// RENAME_NOREPLACE: 若目标存在则失败（返回 EEXIST）。
	// 这是原子操作，没有竞态窗口。
	if err := unix.Renameat2(unix.AT_FDCWD, tempPath, unix.AT_FDCWD, finalPath, unix.RENAME_NOREPLACE); err != nil {
		if err == unix.EEXIST {
			return fmt.Errorf("目标文件已存在，拒绝覆盖: %s", finalPath)
		}
		return fmt.Errorf("原子发布失败: %w", err)
	}
	return nil
}
