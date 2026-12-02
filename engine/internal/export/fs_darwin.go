//go:build darwin

package export

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// atomicPublishPlatform 在 Darwin (macOS) 上使用 renamex_np(RENAME_EXCL) 实现原子 no-replace 操作。
// 若目标已存在，失败并返回 EEXIST；没有竞态窗口。
func atomicPublishPlatform(tempPath, finalPath string) error {
	// RENAME_EXCL: 若目标存在则失败（返回 EEXIST）。
	// 这是原子操作，没有竞态窗口。
	if err := unix.RenamexNp(tempPath, finalPath, unix.RENAME_EXCL); err != nil {
		if err == unix.EEXIST {
			return fmt.Errorf("目标文件已存在，拒绝覆盖: %s", finalPath)
		}
		return fmt.Errorf("原子发布失败: %w", err)
	}
	return nil
}
