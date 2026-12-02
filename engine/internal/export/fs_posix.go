//go:build !windows

package export

import (
	"fmt"
	"os"
	"syscall"
)

// isDirSecure 检查目录是否已是 0700 权限。
func isDirSecure(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil {
		return false
	}
	return info.Mode().Perm() == 0o700
}

func secureDir(dir string) error {
	return os.Chmod(dir, 0o700)
}

// secureDirIfNeeded 仅在目录权限宽松时收紧。
//
// 安全策略：不批量修改既有文件的权限（可能跟随链接、失败后旧文件不可读）。
// 如果目录需要收紧且包含既有文件，检查既有文件的权限：
//  - 如果所有文件已经是 0600，说明是我们之前写的，安全（允许继续）
//  - 如果有文件不是 0600，说明是外来文件，报错（不信任文件名）
func secureDirIfNeeded(dir string) error {
	if isDirSecure(dir) {
		return nil
	}

	// 检查目录是否包含既有文件（非临时文件）。
	entries, err := os.ReadDir(dir)
	if err != nil {
		// 目录不存在或无法读取，继续（即将创建或首次使用）。
		if os.IsNotExist(err) || os.IsPermission(err) {
			return secureDir(dir)
		}
		return fmt.Errorf("遍历目录失败: %w", err)
	}

	// 检查既有文件的权限状态（不依赖文件名）。
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		// 忽略临时文件（由我们创建，权限已正确）。
		if name != "" && name[0] == '.' && len(name) > 8 && name[:8] == ".export-" {
			continue
		}

		// 检查既有文件是否已经是 0600 权限。
		filePath := dir + "/" + name
		if err := checkFileSecure(filePath); err != nil {
			// 文件不是 0600，说明是外来文件或权限被篡改。
			return fmt.Errorf("目录 %s 包含权限不安全的文件 %s（%v），拒绝收紧目录权限；"+
				"请使用隔离的子目录或移除该文件后重试", dir, name, err)
		}
		// 文件已经是 0600，说明是我们之前写的，继续检查下一个。
	}

	// 所有既有文件都是 0600（或目录为空），安全收紧目录。
	return secureDir(dir)
}

func secureFile(path string) error {
	return os.Chmod(path, 0o600)
}

func secureFileByHandle(f *os.File) error {
	// 在 POSIX 上，使用 fchmod 通过文件描述符设置权限。
	fd := int(f.Fd())
	if err := syscall.Fchmod(fd, 0o600); err != nil {
		return fmt.Errorf("通过句柄设置文件权限失败: %w", err)
	}
	return nil
}

func checkDirSecure(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("核验导出目录失败: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("导出路径不是目录: %s", dir)
	}
	if info.Mode().Perm() != 0o700 {
		return fmt.Errorf("导出目录权限应为 0700，实际为 %04o", info.Mode().Perm())
	}
	return nil
}

func checkFileSecure(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("核验导出文件失败: %w", err)
	}
	if info.Mode().Perm() != 0o600 {
		return fmt.Errorf("导出文件权限应为 0600，实际为 %04o", info.Mode().Perm())
	}
	return nil
}

func checkFileSecureByHandle(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("通过句柄核验文件失败: %w", err)
	}
	if info.Mode().Perm() != 0o600 {
		return fmt.Errorf("文件权限应为 0600，实际为 %04o", info.Mode().Perm())
	}
	return nil
}

func fileModeTag() SecureTag { return SecureTagFile0600 }
func dirModeTag() SecureTag  { return SecureTagDir0700 }

// getFileIdentity 获取文件身份标识（通过路径）。
// POSIX 使用设备号 + inode 号。
func getFileIdentity(path string) (FileIdentity, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("获取文件信息失败: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", fmt.Errorf("无法获取文件系统信息")
	}
	identity := fmt.Sprintf("%d:%d", stat.Dev, stat.Ino)
	return FileIdentity(identity), nil
}

// getFileIdentityByHandle 通过文件句柄获取文件身份标识。
func getFileIdentityByHandle(f *os.File) (FileIdentity, error) {
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("获取文件信息失败: %w", err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return "", fmt.Errorf("无法获取文件系统信息")
	}
	identity := fmt.Sprintf("%d:%d", stat.Dev, stat.Ino)
	return FileIdentity(identity), nil
}

// atomicPublish 原子发布文件到目标路径（no-clobber 契约）。
// 委托给平台特定实现：
//   - Linux: renameat2(RENAME_NOREPLACE)
//   - Darwin: renamex_np(RENAME_EXCL)
//   - 其他: fail closed（拒绝写入）
// 若目标已存在则原子失败，不覆盖既有文件；没有竞态窗口。
func atomicPublish(tempPath, finalPath string) error {
	return atomicPublishPlatform(tempPath, finalPath)
}

