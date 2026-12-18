//go:build !windows

package kernel

import (
	"fmt"
	"os"
)

// createSecureTaskDir 在 Unix 上创建具有 0700 权限的任务目录。
func createSecureTaskDir(parent, prefix string) (string, error) {
	dir, err := os.MkdirTemp(parent, prefix)
	if err != nil {
		return "", fmt.Errorf("创建临时目录失败: %w", err)
	}

	if err := os.Chmod(dir, 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("设置目录权限失败: %w", err)
	}

	return dir, nil
}

// verifyDirDACL 在 Unix 上验证目录权限为 0700（测试用）。
func verifyDirDACL(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("读取目录信息失败: %w", err)
	}

	perm := info.Mode().Perm()
	if perm != 0o700 {
		return fmt.Errorf("目录权限不正确：期望 0700，实际 %04o", perm)
	}

	return nil
}
