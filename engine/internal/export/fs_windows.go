//go:build windows

package export

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// currentUserSID 返回当前进程所属用户的 SID。
func currentUserSID() (*windows.SID, error) {
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("获取当前用户 SID 失败: %w", err)
	}
	return user.User.Sid, nil
}

// applyOwnerOnlyACL 对 path（文件或目录）设置仅当前用户可访问的私有 DACL。
// 使用 PROTECTED_DACL_SECURITY_INFORMATION 阻止 ACL 继承。
func applyOwnerOnlyACL(path string) error {
	sid, err := currentUserSID()
	if err != nil {
		return err
	}
	entry := windows.EXPLICIT_ACCESS{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.SET_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{entry}, nil)
	if err != nil {
		return fmt.Errorf("构建 ACL 失败: %w", err)
	}
	si := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if err := windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		si,
		nil, nil, acl, nil,
	); err != nil {
		return fmt.Errorf("应用私有 ACL 失败: %w", err)
	}
	return nil
}

// applyOwnerOnlyACLByHandle 使用文件句柄设置私有 DACL。
// 相比按路径设置，句柄操作确保从权限设置到后续写入操作的是同一对象。
func applyOwnerOnlyACLByHandle(f *os.File) error {
	sid, err := currentUserSID()
	if err != nil {
		return err
	}
	entry := windows.EXPLICIT_ACCESS{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.SET_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{entry}, nil)
	if err != nil {
		return fmt.Errorf("构建 ACL 失败: %w", err)
	}

	// 通过文件句柄获取 windows.Handle。
	handle := windows.Handle(f.Fd())
	si := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if err := windows.SetSecurityInfo(
		handle,
		windows.SE_FILE_OBJECT,
		si,
		nil, nil, acl, nil,
	); err != nil {
		return fmt.Errorf("通过句柄应用私有 ACL 失败: %w", err)
	}
	return nil
}

// verifyOwnerOnlyACL 读回 path 的 DACL，严格验证。
func verifyOwnerOnlyACL(path string) error {
	si := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	sd, err := windows.GetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		si,
	)
	if err != nil {
		return fmt.Errorf("读取安全描述符失败: %w", err)
	}
	return verifyACLFromSD(sd, path)
}

// verifyOwnerOnlyACLByHandle 通过文件句柄读回并验证 DACL。
func verifyOwnerOnlyACLByHandle(f *os.File) error {
	handle := windows.Handle(f.Fd())
	si := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	sd, err := windows.GetSecurityInfo(
		handle,
		windows.SE_FILE_OBJECT,
		si,
	)
	if err != nil {
		return fmt.Errorf("通过句柄读取安全描述符失败: %w", err)
	}
	return verifyACLFromSD(sd, f.Name())
}

// verifyACLFromSD 验证安全描述符的 DACL 符合「仅当前用户」策略。
func verifyACLFromSD(sd *windows.SECURITY_DESCRIPTOR, pathForError string) error {
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("读取 DACL 失败: %w", err)
	}
	if dacl == nil {
		return fmt.Errorf("路径 %s 的 DACL 为空（所有人可访问）", pathForError)
	}
	ctrl, _, err := sd.Control()
	if err != nil {
		return fmt.Errorf("读取安全描述符控制位失败: %w", err)
	}
	if ctrl&windows.SE_DACL_PROTECTED == 0 {
		return fmt.Errorf("路径 %s 的 DACL 未受保护（可能被父目录继承放宽）", pathForError)
	}
	if dacl.AceCount == 0 {
		return fmt.Errorf("路径 %s 的 DACL 为空（0个ACE），拒绝所有访问", pathForError)
	}

	currentSID, err := currentUserSID()
	if err != nil {
		return err
	}
	systemSID, _ := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	adminsSID, _ := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	everyoneSID, _ := windows.CreateWellKnownSid(windows.WinWorldSid)
	usersSID, _ := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	authUsersSID, _ := windows.CreateWellKnownSid(windows.WinAuthenticatedUserSid)

	const (
		GENERIC_READ       = 0x80000000
		GENERIC_WRITE      = 0x40000000
		FILE_READ_DATA     = 0x0001
		FILE_WRITE_DATA    = 0x0002
		FILE_GENERIC_READ  = 0x00120089
		FILE_GENERIC_WRITE = 0x00120116
		INHERITED_ACE      = 0x10
	)

	foundCurrentUser := false
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			return fmt.Errorf("读取 ACE %d 失败: %w", i, err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return fmt.Errorf("路径 %s 的 ACE %d 类型为 %d（非 ALLOW）", pathForError, i, ace.Header.AceType)
		}
		if ace.Header.AceFlags&INHERITED_ACE != 0 {
			return fmt.Errorf("路径 %s 的 ACE %d 有继承标志（AceFlags=0x%x）", pathForError, i, ace.Header.AceFlags)
		}

		aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))

		if everyoneSID != nil && aceSID.Equals(everyoneSID) {
			return fmt.Errorf("路径 %s 的 DACL 允许 Everyone 访问", pathForError)
		}
		if usersSID != nil && aceSID.Equals(usersSID) {
			return fmt.Errorf("路径 %s 的 DACL 允许 BUILTIN\\Users 访问", pathForError)
		}
		if authUsersSID != nil && aceSID.Equals(authUsersSID) {
			return fmt.Errorf("路径 %s 的 DACL 允许 Authenticated Users 访问", pathForError)
		}

		if aceSID.Equals(currentSID) {
			foundCurrentUser = true
			mask := uint32(ace.Mask)
			hasRead := (mask&GENERIC_READ != 0) || (mask&FILE_GENERIC_READ == FILE_GENERIC_READ) || (mask&FILE_READ_DATA != 0)
			hasWrite := (mask&GENERIC_WRITE != 0) || (mask&FILE_GENERIC_WRITE == FILE_GENERIC_WRITE) || (mask&FILE_WRITE_DATA != 0)
			if !hasRead || !hasWrite {
				return fmt.Errorf("路径 %s 的当前用户 ACE 权限不足（mask=0x%x）", pathForError, mask)
			}
			continue
		}
		if systemSID != nil && aceSID.Equals(systemSID) {
			continue
		}
		if adminsSID != nil && aceSID.Equals(adminsSID) {
			continue
		}

		sidString := aceSID.String()
		return fmt.Errorf("路径 %s 的 DACL 包含非白名单 SID %s", pathForError, sidString)
	}

	if !foundCurrentUser {
		return fmt.Errorf("路径 %s 的 DACL 中未找到当前用户的 ACE", pathForError)
	}

	return nil
}

// isDirSecure 检查目录是否已是私有权限（无需重新设置）。
func isDirSecure(dir string) bool {
	return verifyOwnerOnlyACL(dir) == nil
}

func secureDir(dir string) error {
	return applyOwnerOnlyACL(dir)
}

// secureDirIfNeeded 仅在目录权限宽松时收紧。
//
// 安全策略：不批量修改既有文件的 ACL（可能跟随链接、失败后旧文件不可读）。
// 如果目录需要收紧且包含既有文件，检查既有文件的权限：
//   - 如果所有文件已经是 owner-only，说明是我们之前写的，安全（允许继续）
//   - 如果有文件不是 owner-only，说明是外来文件，报错（不信任文件名）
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
		if strings.HasPrefix(name, ".export-") {
			continue
		}

		// 检查既有文件是否已经是 owner-only 权限。
		filePath := dir + "\\" + name
		if err := checkFileSecure(filePath); err != nil {
			// 文件不是 owner-only，说明是外来文件或权限被篡改。
			return fmt.Errorf("目录 %s 包含权限不安全的文件 %s（%v），拒绝收紧目录权限；"+
				"请使用隔离的子目录或移除该文件后重试", dir, name, err)
		}
		// 文件已经是 owner-only，说明是我们之前写的，继续检查下一个。
	}

	// 所有既有文件都是 owner-only（或目录为空），安全收紧目录。
	return secureDir(dir)
}

func secureFile(path string) error {
	return applyOwnerOnlyACL(path)
}

func secureFileByHandle(f *os.File) error {
	return applyOwnerOnlyACLByHandle(f)
}

func checkDirSecure(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("核验导出目录失败: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("导出路径不是目录: %s", dir)
	}
	return verifyOwnerOnlyACL(dir)
}

func checkFileSecure(path string) error {
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("核验导出文件失败: %w", err)
	}
	return verifyOwnerOnlyACL(path)
}

func checkFileSecureByHandle(f *os.File) error {
	return verifyOwnerOnlyACLByHandle(f)
}

func fileModeTag() SecureTag { return SecureTagOwnerOnly }
func dirModeTag() SecureTag  { return SecureTagOwnerOnly }

// getFileIdentity 获取文件身份标识（通过路径）。
// Windows 使用卷序列号 + 文件 ID（由 nFileIndexHigh 和 nFileIndexLow 组成）。
// 使用 FILE_FLAG_OPEN_REPARSE_POINT 不跟随符号链接/reparse point，并拒绝它们以防止绕过身份验证。
func getFileIdentity(path string) (FileIdentity, error) {
	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", fmt.Errorf("路径转换失败: %w", err)
	}
	handle, err := windows.CreateFile(
		pathPtr,
		0, // 只读取元数据，不需要访问权限
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_OPEN_REPARSE_POINT, // 不跟随 reparse point
		0,
	)
	if err != nil {
		return "", fmt.Errorf("打开文件获取身份失败: %w", err)
	}
	defer windows.CloseHandle(handle)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return "", fmt.Errorf("获取文件信息失败: %w", err)
	}

	// 拒绝 reparse point（包括符号链接、junction 等）
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return "", fmt.Errorf("路径是 reparse point 或符号链接，拒绝操作")
	}

	// 文件身份：卷序列号 + 文件索引（high:low）
	identity := fmt.Sprintf("%d:%d:%d", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
	return FileIdentity(identity), nil
}

// getFileIdentityByHandle 通过文件句柄获取文件身份标识。
func getFileIdentityByHandle(f *os.File) (FileIdentity, error) {
	handle := windows.Handle(f.Fd())
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return "", fmt.Errorf("获取文件信息失败: %w", err)
	}

	identity := fmt.Sprintf("%d:%d:%d", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
	return FileIdentity(identity), nil
}

// atomicPublish 发布文件到目标路径（no-clobber 契约）。
//
// no-clobber 保证：若目标已存在，MoveFileEx 原子失败，不覆盖既有文件。
// Windows 使用 MoveFileEx 不带 MOVEFILE_REPLACE_EXISTING 标志。
//
// 身份验证：在 MoveFileEx 前验证临时文件身份（使用 FILE_FLAG_OPEN_REPARSE_POINT 拒绝 reparse point），
// 防止发布替换对象。
//
// 残余风险（TOCTOU 窗口）：
// - 身份验证（getFileIdentity）和 MoveFileEx 之间有时间窗口（非原子操作）
// - 窗口大小：预估数微秒（取决于系统负载和代码路径）
// - 威胁模型：同用户本地进程，能监控文件操作并在微秒级窗口替换文件
// - 平台限制：当前使用路径操作（MoveFileEx），无法完全消除窗口
// - 可能改进：研究 SetFileInformationByHandle with FileRenameInfo（句柄 rename，待验证）
// - 缓解措施：使用 FILE_FLAG_OPEN_REPARSE_POINT 拒绝 reparse point，验证紧邻 MoveFileEx，最小化窗口
// - 不能称为：原子绑定或完全消除竞态
func atomicPublish(tempPath, finalPath string, expectedID FileIdentity) error {
	// 发布前验证：确保发布的是我们创建的文件（使用 FILE_FLAG_OPEN_REPARSE_POINT 拒绝 reparse point）
	currentID, err := getFileIdentity(tempPath)
	if err != nil {
		return fmt.Errorf("发布前验证文件身份失败: %w", err)
	}
	if currentID != expectedID {
		return fmt.Errorf("发布前验证失败：临时文件已被替换，拒绝发布")
	}

	// 立即执行 MoveFileEx（最小化验证与移动之间的窗口）
	tempPathPtr, err := windows.UTF16PtrFromString(tempPath)
	if err != nil {
		return fmt.Errorf("临时路径转换失败: %w", err)
	}
	finalPathPtr, err := windows.UTF16PtrFromString(finalPath)
	if err != nil {
		return fmt.Errorf("目标路径转换失败: %w", err)
	}

	// MoveFileEx 不带 MOVEFILE_REPLACE_EXISTING 标志：目标存在时失败。
	err = windows.MoveFileEx(tempPathPtr, finalPathPtr, 0)
	if err != nil {
		if err == windows.ERROR_ALREADY_EXISTS || err == windows.ERROR_FILE_EXISTS {
			return fmt.Errorf("目标文件已存在，拒绝覆盖: %s", finalPath)
		}
		return fmt.Errorf("原子发布失败: %w", err)
	}

	return nil
}

// FILE_RENAME_INFO 结构定义（Windows API）
// 用于 SetFileInformationByHandle with FileRenameInfo
type FILE_RENAME_INFO struct {
	ReplaceIfExists uint32    // BOOLEAN，使用 uint32 对齐
	RootDirectory   uintptr   // HANDLE
	FileNameLength  uint32    // DWORD，文件名字节数（不含终止符）
	FileName        [1]uint16 // WCHAR[1]，变长数组
}

// renameByHandle 通过文件句柄重命名文件（真正的 fd 绑定，无 TOCTOU 窗口）。
// 使用 SetFileInformationByHandle with FileRenameInfo，实现句柄与目标路径的原子绑定。
//
// 优势：
// - 真正的 fd 绑定：rename 的确实是持有句柄对应的文件
// - 无 TOCTOU 窗口：验证和 rename 操作同一句柄
// - no-clobber：ReplaceIfExists=FALSE 确保目标不存在
//
// expectedID: 期望的文件身份，通过句柄验证后再 rename。
func renameByHandle(file *os.File, newPath string, expectedID FileIdentity) error {
	handle := windows.Handle(file.Fd())

	// 通过句柄验证文件身份（fstat 操作句柄，不经过路径）
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return fmt.Errorf("验证句柄身份失败: %w", err)
	}
	currentID := fmt.Sprintf("%d:%d:%d", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow)
	if FileIdentity(currentID) != expectedID {
		return fmt.Errorf("句柄对应的文件身份不匹配（预期 %s，实际 %s）", expectedID, currentID)
	}

	// 转换路径为 UTF-16
	// windows.UTF16FromString 返回包含终止符的切片
	newPathUTF16, err := windows.UTF16FromString(newPath)
	if err != nil {
		return fmt.Errorf("路径转换失败: %w", err)
	}

	// 计算缓冲区大小
	// FileNameLength 应该是字节数，不含终止符
	// newPathUTF16 包含终止符，所以长度是实际字符数+1
	filenameChars := len(newPathUTF16) - 1     // 不含终止符的字符数
	filenameBytes := uint32(filenameChars * 2) // 字节数（UTF-16）
	headerSize := unsafe.Offsetof(FILE_RENAME_INFO{}.FileName)
	bufSize := headerSize + uintptr(filenameBytes)

	// 分配缓冲区
	buf := make([]byte, bufSize)

	// 填充 FILE_RENAME_INFO 结构
	renameInfo := (*FILE_RENAME_INFO)(unsafe.Pointer(&buf[0]))
	renameInfo.ReplaceIfExists = 0            // FALSE（no-clobber）
	renameInfo.RootDirectory = 0              // NULL（使用绝对路径）
	renameInfo.FileNameLength = filenameBytes // 字节数，不含终止符

	// 复制文件名（不含终止符）
	fileNameDest := (*[1 << 16]uint16)(unsafe.Pointer(&renameInfo.FileName[0]))
	copy(fileNameDest[:filenameChars], newPathUTF16[:filenameChars])

	// 调用 SetFileInformationByHandle（通过句柄 rename）
	err = windows.SetFileInformationByHandle(
		handle,
		windows.FileRenameInfo,
		(*byte)(unsafe.Pointer(&buf[0])),
		uint32(bufSize),
	)

	if err != nil {
		if err == windows.ERROR_ALREADY_EXISTS || err == windows.ERROR_FILE_EXISTS {
			return fmt.Errorf("目标文件已存在，拒绝覆盖: %s", newPath)
		}
		return fmt.Errorf("通过句柄重命名失败: %w", err)
	}

	return nil
}

// publishAndCloseFile 发布文件到目标路径并关闭句柄（平台特定实现）。
// Windows: 使用 SetFileInformationByHandle 通过句柄 rename，实现真正的 fd 绑定。
func publishAndCloseFile(file *os.File, tempPath, finalPath string, expectedID FileIdentity) error {
	// 使用句柄 rename（无 TOCTOU 窗口）
	if err := renameByHandle(file, finalPath, expectedID); err != nil {
		_ = file.Close()
		return err
	}

	// 测试钩子：在关闭前触发（用于故障注入测试，包括生产路径）
	if testBeforeCloseHook != nil {
		if err := testBeforeCloseHook(); err != nil {
			_ = file.Close()
			// rename已成功，文件已发布
			return fmt.Errorf("文件已发布到 %s，但关闭文件失败: %w", finalPath, err)
		}
	}

	// rename 成功后关闭句柄
	return file.Close()
}

// normalizeSystemAlias 在 Windows 上不执行路径规范化。
// Windows 没有类似 macOS 的系统根级别名，直接返回原路径。
func normalizeSystemAlias(path string) (string, error) {
	return path, nil
}

// denormalizeSystemAlias 在 Windows 上不执行反规范化。
func denormalizeSystemAlias(normalizedPath string, originalAbsPath string) string {
	return normalizedPath
}

// createSecureTempFile 在 Windows 上创建临时文件，显式请求必要权限。
// 返回的文件句柄可以通过 SetSecurityInfo 设置 ACL 和 SetFileInformationByHandle rename。
// 使用 CREATE_NEW 确保原子创建，不会覆盖既有文件。
func createSecureTempFile(dir string) (*os.File, error) {
	// 生成唯一临时文件名
	var randomBytes [8]byte
	if _, err := rand.Read(randomBytes[:]); err != nil {
		return nil, fmt.Errorf("生成随机文件名失败: %w", err)
	}
	suffix := hex.EncodeToString(randomBytes[:])
	tempName := fmt.Sprintf(".export-%d-%s", time.Now().UnixNano(), suffix)
	tempPath := filepath.Join(dir, tempName)

	pathPtr, err := windows.UTF16PtrFromString(tempPath)
	if err != nil {
		return nil, fmt.Errorf("路径转换失败: %w", err)
	}

	// 请求必要的权限：
	// - GENERIC_READ/GENERIC_WRITE: 读写文件内容
	// - WRITE_DAC: 修改 DACL（设置访问控制）
	// - READ_CONTROL: 读取安全描述符（验证 ACL）
	// - DELETE: 重命名文件（SetFileInformationByHandle with FileRenameInfo 需要）
	const (
		GENERIC_READ  = 0x80000000
		GENERIC_WRITE = 0x40000000
		WRITE_DAC     = 0x00040000
		READ_CONTROL  = 0x00020000
		DELETE        = 0x00010000
	)

	handle, err := windows.CreateFile(
		pathPtr,
		GENERIC_READ|GENERIC_WRITE|WRITE_DAC|READ_CONTROL|DELETE,
		0,                  // dwShareMode: 0 = 独占访问
		nil,                // lpSecurityAttributes: nil（默认安全性，稍后通过句柄设置）
		windows.CREATE_NEW, // 只创建新文件，存在则失败（原子创建）
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, fmt.Errorf("创建临时文件失败: %w", err)
	}

	return os.NewFile(uintptr(handle), tempPath), nil
}
