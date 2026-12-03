//go:build !windows && !linux

package export

import (
	"fmt"
	"os"
)

// createSecureTempFile 在 POSIX 上创建临时文件。
// os.CreateTemp 返回的句柄可以直接通过 fchmod 设置权限，不需要额外权限请求。
func createSecureTempFile(dir string) (*os.File, error) {
	return os.CreateTemp(dir, ".export-*")
}

// publishAndCloseFile 发布文件到目标路径并关闭句柄（非Linux POSIX平台通用实现）。
//
// 实现方式：关闭句柄后使用路径 rename（带 Lstat 验证）。
//
// 残余风险（TOCTOU 窗口）：
// - 验证（getFileIdentity with Lstat）和 rename 之间有时间窗口
// - 窗口大小：预估数微秒（未测量）
// - 威胁模型：同 UID 本地进程，能在微秒级窗口替换文件
// - 平台限制：macOS 和其他 POSIX 平台不支持通过 fd rename
//
// 安全措施：
// - 使用 Lstat 拒绝符号链接
// - 验证紧邻 rename
// - 明确文档说明残余风险
//
// 注意：
// - 这不是真正的 fd 绑定（路径操作）
// - 不能称为"原子保证"或"完全消除竞态"
// - Linux 有更安全的实现（linkat /proc/self/fd，见 fs_linux.go）
// - Windows 有更安全的实现（SetFileInformationByHandle，见 fs_windows.go）
//
// 发布阻断：
// - macOS 用户：存在微秒级 TOCTOU 窗口，无法完全消除（平台限制）
// - 建议使用 Linux 或 Windows 以获得真正的 fd 绑定
func publishAndCloseFile(file *os.File, tempPath, finalPath string, expectedID FileIdentity) error {
	// 测试钩子：在关闭前触发（用于故障注入测试，包括生产路径）
	if testBeforeCloseHook != nil {
		if err := testBeforeCloseHook(); err != nil {
			_ = file.Close()
			return fmt.Errorf("关闭文件失败: %w", err)
		}
	}

	if err := file.Close(); err != nil {
		return fmt.Errorf("关闭文件失败: %w", err)
	}
	return atomicPublish(tempPath, finalPath, expectedID)
}
