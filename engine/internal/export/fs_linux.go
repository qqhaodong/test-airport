//go:build linux

package export

import (
	"fmt"
	"os"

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

// createSecureTempFile 在 Linux 上使用 O_TMPFILE 创建匿名临时文件。
//
// O_TMPFILE 创建一个未链接到任何目录的 inode：
// - 没有路径名，无法被替换
// - 通过 fd 访问和操作
// - 关闭 fd 时，如果没有链接，inode 自动删除（无需手动清理）
// - 通过 linkat 可以将其链接到目标路径
//
// 优势：
// - 真正的匿名 inode，不存在按名字替换的风险
// - 自动清理，失败时关闭 fd 即可
// - 无 TOCTOU 窗口
//
// 前置条件：
// - Linux 3.11+ (2013)
// - 文件系统支持（ext4, xfs, btrfs, tmpfs）
func createSecureTempFile(dir string) (*os.File, error) {
	// O_TMPFILE: 创建匿名临时文件（未链接到目录）
	// O_RDWR: 读写访问
	// O_CLOEXEC: 执行时关闭（安全实践）
	fd, err := unix.Open(dir, unix.O_TMPFILE|unix.O_RDWR|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, fmt.Errorf("创建匿名临时文件失败（需要 Linux 3.11+ 和支持的文件系统）: %w", err)
	}

	// 转换为 *os.File
	// 传入空路径，因为这是匿名 inode
	return os.NewFile(uintptr(fd), ""), nil
}

// publishAndCloseFile 在 Linux 上通过 linkat 发布匿名临时文件。
//
// 流程：
// 1. 通过 fd 验证身份（fstat）
// 2. 通过 /proc/self/fd/<fd> 链接到目标路径（linkat）
// 3. 关闭 fd
//
// 清理语义：
// - linkat 成功：inode 有 1 个链接（finalPath），关闭 fd 不会删除
// - linkat 失败：inode 没有链接，关闭 fd 时自动删除（无需手动清理）
// - 无需按名字清理 tempPath（匿名 inode 没有路径名）
//
// 关于 close 失败：
// - 如果 linkat 成功但 close 失败，finalPath 已存在（发布成功）
// - 返回错误但明确说明文件已发布，调用方可辨识状态
//
// 参数 tempPath 未使用（匿名 inode 没有路径），保留以保持接口一致性。
func publishAndCloseFile(file *os.File, tempPath, finalPath string, expectedID FileIdentity) error {
	// 通过 fd 验证身份（真正的 fd 绑定）
	var stat unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &stat); err != nil {
		_ = file.Close()
		return fmt.Errorf("验证文件身份失败: %w", err)
	}
	currentID := fmt.Sprintf("%d:%d", stat.Dev, stat.Ino)
	if FileIdentity(currentID) != expectedID {
		_ = file.Close()
		return fmt.Errorf("文件身份不匹配（预期 %s，实际 %s）", expectedID, currentID)
	}

	// 通过 /proc/self/fd/<fd> 链接到目标路径
	// linkat 的 no-clobber：如果 finalPath 存在会原子返回 EEXIST
	fdPath := fmt.Sprintf("/proc/self/fd/%d", file.Fd())
	linkErr := unix.Linkat(unix.AT_FDCWD, fdPath, unix.AT_FDCWD, finalPath, unix.AT_SYMLINK_FOLLOW)

	// 测试钩子：在关闭前触发（用于故障注入测试，包括生产路径）
	if testBeforeCloseHook != nil {
		if hookErr := testBeforeCloseHook(); hookErr != nil {
			_ = file.Close()
			if linkErr == nil {
				// linkat成功但钩子失败，文件已发布
				return fmt.Errorf("文件已发布到 %s，但关闭文件失败: %w", finalPath, hookErr)
			}
			return fmt.Errorf("关闭文件失败: %w", hookErr)
		}
	}

	// 关闭文件
	// 对于匿名 inode：
	// - 如果 linkat 成功，inode 有 1 个链接，不会被删除
	// - 如果 linkat 失败，inode 没有链接，close 时自动删除
	closeErr := file.Close()

	// 处理链接错误
	if linkErr != nil {
		// linkat 失败，inode 会在 close 时自动删除（无链接）
		// 无需手动清理
		if linkErr == unix.EEXIST {
			return fmt.Errorf("目标文件已存在，拒绝覆盖: %s", finalPath)
		}
		return fmt.Errorf("链接文件失败: %w", linkErr)
	}

	// 处理关闭错误
	if closeErr != nil {
		// linkat 成功，finalPath 已存在（发布成功）
		// 但 close 失败，明确说明状态以便调用方辨识
		return fmt.Errorf("文件已发布到 %s，但关闭文件失败: %w", finalPath, closeErr)
	}

	// linkat 成功，close 成功，无需清理（匿名 inode 自动处理）
	return nil
}

// normalizeSystemAlias 在 Linux 上不执行路径规范化。
// Linux 没有类似 macOS 的系统根级别名，直接返回原路径。
func normalizeSystemAlias(path string) (string, error) {
	return path, nil
}

// denormalizeSystemAlias 在 Linux 上不执行反规范化。
func denormalizeSystemAlias(normalizedPath string, originalAbsPath string) string {
	return normalizedPath
}
