// Package export – 平台无关的文件保护接口。
// 具体实现由 fs_windows.go 和 fs_posix.go 分别提供。
package export

import "path/filepath"

// SecureTag 是 VerifyModes 在当前平台回传的权限描述串。
// POSIX 平台返回八进制字符串（"0600"/"0700"），
// Windows 平台返回语义串（"owner-only"），两者都表示「仅当前用户可访问」。
type SecureTag = string

const (
	// SecureTagOwnerOnly 是 Windows 平台返回的语义标签。
	SecureTagOwnerOnly SecureTag = "owner-only"
	// SecureTagFile0600 是 POSIX 平台文件权限标签。
	SecureTagFile0600 SecureTag = "0600"
	// SecureTagDir0700 是 POSIX 平台目录权限标签。
	SecureTagDir0700 SecureTag = "0700"
)

// VerifyModes 落盘后重新核验文件与目录的访问控制；权限不符直接报错。
// 返回 (fileTag, dirTag, error)，两个 tag 是语义串，供 API 层回传前端。
// 实际核验委托给平台实现的 checkFileSecure / checkDirSecure。
func VerifyModes(path string) (string, string, error) {
	if err := checkFileSecure(path); err != nil {
		return "", "", err
	}
	if err := checkDirSecure(filepath.Dir(path)); err != nil {
		return "", "", err
	}
	return fileModeTag(), dirModeTag(), nil
}

// 以下函数由平台特定实现（fs_windows.go / fs_posix.go）提供：
//
// - secureDir(dir string) error
//     设置目录为仅当前用户可访问（POSIX chmod 0700 / Windows ACL）
//
// - secureDirIfNeeded(dir string) error
//     仅在目录权限宽松时收紧，避免影响既有文件（Windows 兼容性）
//
// - secureFile(path string) error
//     设置文件为仅当前用户可访问（POSIX chmod 0600 / Windows ACL）
//
// - secureFileByHandle(f *os.File) error
//     使用文件句柄设置权限，确保操作同一对象
//
// - checkDirSecure(dir string) error
//     核验目录权限符合「仅当前用户」策略
//
// - checkFileSecure(path string) error
//     核验文件权限符合「仅当前用户」策略
//
// - checkFileSecureByHandle(f *os.File) error
//     使用文件句柄核验权限，确保操作同一对象
//
// - fileModeTag() SecureTag
//     返回当前平台的文件权限标签（"0600" / "owner-only"）
//
// - dirModeTag() SecureTag
//     返回当前平台的目录权限标签（"0700" / "owner-only"）
//
// - getFileIdentity(path string) (FileIdentity, error)
//     获取文件身份标识（POSIX: dev+inode, Windows: 卷序列号+文件ID）
//
// - getFileIdentityByHandle(f *os.File) (FileIdentity, error)
//     通过句柄获取文件身份标识
//
// - atomicPublish(tempPath, finalPath string) error
//     原子发布文件到目标路径（no-clobber 契约）
//     若目标已存在则失败，不覆盖既有文件
//     POSIX: link() + unlink()，Windows: MoveFileEx 无 REPLACE 标志

// FileIdentity 文件身份标识（跨平台）。
// 用于 TOCTOU 缓解：验证文件在操作前后是否为同一个。
// Windows: 卷序列号 + 文件 ID（64位 high + 64位 low）
// POSIX: 设备号 + inode 号
type FileIdentity = string
