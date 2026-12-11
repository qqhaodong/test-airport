//go:build !windows

package store

import (
	"fmt"
	"os"
	"path/filepath"
)

// ensureSecureDBDir 确保数据库目录存在且具有 0700 权限（Unix）。
func ensureSecureDBDir(dbPath string) error {
	dir := filepath.Dir(dbPath)

	// 检查目录是否已存在
	info, err := os.Stat(dir)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("路径存在但不是目录: %s", dir)
		}
		// 目录已存在，不修改其权限
		return nil
	}

	if !os.IsNotExist(err) {
		return fmt.Errorf("检查目录失败: %w", err)
	}

	// 目录不存在，创建
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("创建目录失败: %w", err)
	}

	return nil
}

// ensureSecureDBFile 确保数据库文件具有 0600 权限（Unix）。
//
// 对于现有文件，如果权限不正确，尝试修复为 0600。
func ensureSecureDBFile(dbPath string) (fileExisted bool, err error) {
	// 检查文件是否已存在
	info, err := os.Stat(dbPath)
	if err == nil {
		if info.IsDir() {
			return false, fmt.Errorf("路径存在但是目录: %s", dbPath)
		}

		// 检查现有文件的权限
		perm := info.Mode().Perm()
		if perm != 0o600 {
			// 尝试修复权限为 0600（包括 0644 等常见旧权限）
			if chmodErr := os.Chmod(dbPath, 0o600); chmodErr != nil {
				return true, fmt.Errorf("现有数据库文件权限不安全: %04o (期望 0600)，修复失败: %w", perm, chmodErr)
			}
			// 成功修复权限
			return true, nil
		}

		return true, nil
	}

	if !os.IsNotExist(err) {
		return false, fmt.Errorf("检查文件失败: %w", err)
	}

	// 文件不存在，创建空文件
	f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return ensureSecureDBFile(dbPath)
		}
		return false, fmt.Errorf("创建数据库文件失败: %w", err)
	}
	f.Close()

	return false, nil
}
