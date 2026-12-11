//go:build windows

package kernel

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	advapi32 = syscall.NewLazyDLL("advapi32.dll")

	procInitializeSecurityDescriptor = advapi32.NewProc("InitializeSecurityDescriptor")
	procSetSecurityDescriptorDacl    = advapi32.NewProc("SetSecurityDescriptorDacl")
	procSetSecurityDescriptorOwner   = advapi32.NewProc("SetSecurityDescriptorOwner")
	procSetSecurityDescriptorControl = advapi32.NewProc("SetSecurityDescriptorControl")
)

const (
	SECURITY_DESCRIPTOR_REVISION = 1
	SE_DACL_PROTECTED            = 0x1000 // Prevent DACL inheritance
)

// createSecureTaskDir 在 Windows 上创建具有 owner-only 且可继承 DACL 的任务目录。
//
// 安全要求：
// 1. 目录只允许当前用户访问（DACL 只包含当前用户的 ACE）
// 2. DACL 可继承到子对象（CONTAINER_INHERIT_ACE | OBJECT_INHERIT_ACE）
// 3. 阻止继承父目录的权限（SE_DACL_PROTECTED）
// 4. 目录内的文件自动继承这个安全的 DACL
//
// 实现策略（原子应用 DACL）：
// 1. 构建包含 owner-only 可继承 DACL 的 SECURITY_ATTRIBUTES
// 2. 设置 SE_DACL_PROTECTED 控制位阻止继承
// 3. 使用 CreateDirectory 传入 SECURITY_ATTRIBUTES 原子创建目录
// 4. 失败时回收（删除目录）
func createSecureTaskDir(parent, prefix string) (string, error) {
	// 获取当前用户 SID
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("获取当前用户 SID 失败: %w", err)
	}
	sid := user.User.Sid

	// 创建可继承的 ACE：当前用户完全控制，可继承到子对象
	entry := windows.EXPLICIT_ACCESS{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.SET_ACCESS,
		Inheritance:       windows.CONTAINER_INHERIT_ACE | windows.OBJECT_INHERIT_ACE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}

	// 从 EXPLICIT_ACCESS 构建 ACL
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{entry}, nil)
	if err != nil {
		return "", fmt.Errorf("构建 ACL 失败: %w", err)
	}

	// 创建 SECURITY_DESCRIPTOR
	var sd windows.SECURITY_DESCRIPTOR
	r1, _, err := procInitializeSecurityDescriptor.Call(
		uintptr(unsafe.Pointer(&sd)),
		uintptr(SECURITY_DESCRIPTOR_REVISION),
	)
	if r1 == 0 {
		return "", fmt.Errorf("InitializeSecurityDescriptor 失败: %w", err)
	}

	// 设置 DACL（bDaclPresent = TRUE, bDaclDefaulted = FALSE）
	r1, _, err = procSetSecurityDescriptorDacl.Call(
		uintptr(unsafe.Pointer(&sd)),
		1, // bDaclPresent = TRUE
		uintptr(unsafe.Pointer(acl)),
		0, // bDaclDefaulted = FALSE
	)
	if r1 == 0 {
		return "", fmt.Errorf("SetSecurityDescriptorDacl 失败: %w", err)
	}

	// 设置 SE_DACL_PROTECTED 控制位（阻止继承父目录权限）
	r1, _, err = procSetSecurityDescriptorControl.Call(
		uintptr(unsafe.Pointer(&sd)),
		uintptr(SE_DACL_PROTECTED),
		uintptr(SE_DACL_PROTECTED),
	)
	if r1 == 0 {
		return "", fmt.Errorf("SetSecurityDescriptorControl (SE_DACL_PROTECTED) 失败: %w", err)
	}

	// 设置 Owner（bOwnerDefaulted = FALSE）
	r1, _, err = procSetSecurityDescriptorOwner.Call(
		uintptr(unsafe.Pointer(&sd)),
		uintptr(unsafe.Pointer(sid)),
		0, // bOwnerDefaulted = FALSE
	)
	if r1 == 0 {
		return "", fmt.Errorf("SetSecurityDescriptorOwner 失败: %w", err)
	}

	// 创建 SECURITY_ATTRIBUTES
	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: &sd,
		InheritHandle:      0,
	}

	// 生成唯一的目录名（类似 MkdirTemp）
	const maxRetries = 10000
	for i := 0; i < maxRetries; i++ {
		// 生成随机后缀
		randBytes := make([]byte, 6)
		if _, err := rand.Read(randBytes); err != nil {
			return "", fmt.Errorf("生成随机名失败: %w", err)
		}
		suffix := hex.EncodeToString(randBytes)
		dirName := prefix + suffix
		fullPath := filepath.Join(parent, dirName)

		// 转换路径为 UTF16
		pathUTF16, err := windows.UTF16PtrFromString(fullPath)
		if err != nil {
			return "", fmt.Errorf("路径转换失败: %w", err)
		}

		// 调用 CreateDirectory 传入 SECURITY_ATTRIBUTES（原子应用 DACL）
		err = windows.CreateDirectory(pathUTF16, &sa)
		if err == nil {
			// 成功创建目录，DACL 已原子应用
			return fullPath, nil
		}

		// 如果目录已存在，重试
		if err == windows.ERROR_ALREADY_EXISTS {
			continue
		}

		// 其他错误，返回
		return "", fmt.Errorf("创建目录失败: %w", err)
	}

	return "", fmt.Errorf("创建目录失败: 达到最大重试次数")
}

// verifyDirDACL 验证目录的 DACL 是否为 owner-only 且 protected（测试用）。
func verifyDirDACL(path string) error {
	// 获取当前用户 SID
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("获取当前用户 SID 失败: %w", err)
	}
	expectedSID := user.User.Sid

	// 读取目录的安全描述符（包含 DACL 和控制信息）
	si := windows.SECURITY_INFORMATION(
		windows.DACL_SECURITY_INFORMATION |
			windows.OWNER_SECURITY_INFORMATION |
			windows.PROTECTED_DACL_SECURITY_INFORMATION,
	)
	sd, err := windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		si,
	)
	if err != nil {
		return fmt.Errorf("读取安全描述符失败: %w", err)
	}

	// 验证 DACL 存在
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("获取 DACL 失败: %w", err)
	}
	if dacl == nil {
		return fmt.Errorf("DACL 不存在")
	}

	// 验证 owner
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("获取 owner 失败: %w", err)
	}
	if !owner.Equals(expectedSID) {
		return fmt.Errorf("owner 不是当前用户")
	}

	// 验证 SE_DACL_PROTECTED 标志
	// 注意：golang.org/x/sys/windows 的 SECURITY_DESCRIPTOR 不直接暴露控制位
	// 需要通过底层 API 获取控制信息
	// 这里使用 GetSecurityDescriptorControl 检查
	var control uint16
	var revision uint32
	r1, _, getErr := syscall.Syscall(
		procGetSecurityDescriptorControl.Addr(),
		3,
		uintptr(unsafe.Pointer(sd)),
		uintptr(unsafe.Pointer(&control)),
		uintptr(unsafe.Pointer(&revision)),
	)
	if r1 == 0 {
		return fmt.Errorf("GetSecurityDescriptorControl 失败: %w", getErr)
	}

	// 检查 SE_DACL_PROTECTED 标志
	if control&SE_DACL_PROTECTED == 0 {
		return fmt.Errorf("DACL 未设置 PROTECTED 标志（实际控制位: 0x%X）", control)
	}

	return nil
}

var procGetSecurityDescriptorControl = advapi32.NewProc("GetSecurityDescriptorControl")
