//go:build darwin

package export

import (
	"fmt"
	"os"
	"strings"
	"syscall"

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

// normalizeSystemAlias 解析 macOS 系统根级符号链接到其物理路径。
// 仅信任 /var -> /private/var、/tmp -> /private/tmp、/etc -> /private/etc 这些系统别名。
// 返回规范化后的路径，如果不适用规范化则返回原路径。
// 这允许在 macOS 系统临时目录中安全写入，同时仍拒绝其他任意符号链接。
// 输入路径应该已经是经过 filepath.Abs 处理的绝对路径，且不包含 .. 组件。
func normalizeSystemAlias(path string) (string, error) {
	// 受信系统别名到其预期物理目标的映射。
	// 键是绝对别名路径，值是绝对物理路径。
	systemAliases := map[string]string{
		"/var": "/private/var",
		"/tmp": "/private/tmp",
		"/etc": "/private/etc",
	}

	for alias, physical := range systemAliases {
		// 检查路径是否以此别名开头
		if path == alias || strings.HasPrefix(path, alias+"/") {
			// 验证别名确实是指向预期目标的符号链接
			target, err := os.Readlink(alias)
			if err != nil {
				// 如果不是符号链接，路径可能已经是物理路径或别名不存在
				if os.IsNotExist(err) {
					// 别名不存在，原样使用路径
					return path, nil
				}
				// 检查是否为 EINVAL（不是符号链接）
				if pathErr, ok := err.(*os.PathError); ok && pathErr.Err == syscall.EINVAL {
					// 不是符号链接，可能已经是物理目录
					return path, nil
				}
				return "", fmt.Errorf("无法读取系统路径 %s: %w", alias, err)
			}

			// 验证它指向预期的相对目标
			// os.Readlink 返回 "private/var"，不是 "/private/var"
			expectedRelativeTarget := strings.TrimPrefix(physical, "/")
			if target != expectedRelativeTarget {
				return "", fmt.Errorf("系统路径 %s 指向意外目标 %s (期望 %s)", alias, target, expectedRelativeTarget)
			}

			// 验证物理目标确实存在且是目录
			physicalInfo, err := os.Stat(physical)
			if err != nil {
				return "", fmt.Errorf("系统路径 %s 的物理目标 %s 不可访问: %w", alias, physical, err)
			}
			if !physicalInfo.IsDir() {
				return "", fmt.Errorf("系统路径 %s 的物理目标 %s 不是目录", alias, physical)
			}

			// 用物理前缀替换别名前缀
			normalized := strings.Replace(path, alias, physical, 1)
			return normalized, nil
		}
	}

	// 未找到系统别名，返回原路径
	return path, nil
}

// denormalizeSystemAlias 将规范化的物理路径转换回系统别名形式（如果适用）。
// 用于 API 响应，确保返回路径与用户输入的别名形式一致，兼容桌面 revealPath。
// originalAbsPath 是用户输入经 filepath.Abs 处理的路径，normalizedPath 是内部使用的物理路径。
func denormalizeSystemAlias(normalizedPath string, originalAbsPath string) string {
	// 如果两者相同，无需转换
	if normalizedPath == originalAbsPath {
		return normalizedPath
	}

	// 物理路径到别名的反向映射
	reverseAliases := map[string]string{
		"/private/var": "/var",
		"/private/tmp": "/tmp",
		"/private/etc": "/etc",
	}

	for physical, alias := range reverseAliases {
		// 如果规范化路径以物理路径开头
		if normalizedPath == physical || strings.HasPrefix(normalizedPath, physical+"/") {
			// 且原始路径以对应别名开头
			if originalAbsPath == alias || strings.HasPrefix(originalAbsPath, alias+"/") {
				// 替换物理路径为别名
				return strings.Replace(normalizedPath, physical, alias, 1)
			}
		}
	}

	return normalizedPath
}
