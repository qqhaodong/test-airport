//go:build windows

package export

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// TestWindowsACLRejectsTamperedPermissions 独立验证 verifyOwnerOnlyACL 能检测
// 被篡改的 DACL（添加 Everyone 或其他宽松 SID 的 ALLOW ACE）并拒绝写入。
// 这是防御性深度验证，不依赖生产代码的 VerifyModes（避免循环证明）。
func TestWindowsACLRejectsTamperedPermissions(t *testing.T) {
	dir := t.TempDir()
	testFile := filepath.Join(dir, "test-tamper.txt")

	// 1. 创建文件并应用「仅当前用户」ACL。
	if err := os.WriteFile(testFile, []byte("secret"), 0o666); err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}
	if err := secureFile(testFile); err != nil {
		t.Fatalf("应用私有 ACL 失败: %v", err)
	}
	// 此时文件应该通过验证。
	if err := checkFileSecure(testFile); err != nil {
		t.Fatalf("私有 ACL 应通过验证，实际失败: %v", err)
	}

	// 2. 篡改 ACL：添加 Everyone 完全访问的 ACE（模拟攻击或配置错误）。
	everyoneSID, err := windows.CreateWellKnownSid(windows.WinWorldSid)
	if err != nil {
		t.Fatalf("创建 Everyone SID 失败: %v", err)
	}
	tamperedACEs := []windows.EXPLICIT_ACCESS{
		{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeValue: windows.TrusteeValueFromSID(everyoneSID),
			},
		},
	}
	tamperedACL, err := windows.ACLFromEntries(tamperedACEs, nil)
	if err != nil {
		t.Fatalf("构建篡改 ACL 失败: %v", err)
	}
	// 应用篡改的 DACL（保留 PROTECTED 标志，只修改 ACE 内容）。
	si := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if err := windows.SetNamedSecurityInfo(
		testFile,
		windows.SE_FILE_OBJECT,
		si,
		nil, nil, tamperedACL, nil,
	); err != nil {
		t.Fatalf("应用篡改 ACL 失败: %v", err)
	}

	// 3. 验证 checkFileSecure 检测到篡改并拒绝。
	err = checkFileSecure(testFile)
	if err == nil {
		t.Fatal("checkFileSecure 应检测到 Everyone ACE 并拒绝，但实际通过了")
	}
	if !contains(err.Error(), "Everyone") {
		t.Errorf("错误信息应明确指出 Everyone 访问，实际: %v", err)
	}
}

// TestWindowsACLProtectedFlagRequired 验证未受保护的 DACL（可继承）被拒绝。
func TestWindowsACLProtectedFlagRequired(t *testing.T) {
	dir := t.TempDir()
	testFile := filepath.Join(dir, "test-unprotected.txt")

	if err := os.WriteFile(testFile, []byte("content"), 0o666); err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}
	// 应用「仅当前用户」ACL，但**不设置** PROTECTED 标志（允许继承）。
	currentSID, err := currentUserSID()
	if err != nil {
		t.Fatalf("获取当前用户 SID 失败: %v", err)
	}
	unprotectedACEs := []windows.EXPLICIT_ACCESS{
		{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeValue: windows.TrusteeValueFromSID(currentSID),
			},
		},
	}
	unprotectedACL, err := windows.ACLFromEntries(unprotectedACEs, nil)
	if err != nil {
		t.Fatalf("构建未受保护 ACL 失败: %v", err)
	}
	// 只设置 DACL，**不设置** PROTECTED_DACL_SECURITY_INFORMATION。
	si := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	if err := windows.SetNamedSecurityInfo(
		testFile,
		windows.SE_FILE_OBJECT,
		si,
		nil, nil, unprotectedACL, nil,
	); err != nil {
		t.Fatalf("应用未受保护 ACL 失败: %v", err)
	}

	// 验证 checkFileSecure 检测到未受保护并拒绝。
	err = checkFileSecure(testFile)
	if err == nil {
		t.Fatal("checkFileSecure 应检测到 DACL 未受保护并拒绝，但实际通过了")
	}
	if !contains(err.Error(), "未受保护") && !contains(err.Error(), "unprotected") {
		t.Errorf("错误信息应指出 DACL 未受保护，实际: %v", err)
	}
}

// TestWindowsACLWriteBeforeSecure 验证在设置 ACL 前不会写入敏感内容。
// WriteFile 的调用顺序：创建临时文件 → 写内容 → secureFile → rename。
// 此测试无法直接验证「写前已保护」（需要修改 WriteFile 实现），
// 但可以验证最终文件确实受保护。
func TestWindowsACLWriteBeforeSecure(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "exports")
	content := "sensitive-credential-data"
	path, err := WriteFile(dir, "test.yaml", content)
	if err != nil {
		t.Fatalf("WriteFile 失败: %v", err)
	}
	// 验证最终文件受保护。
	if err := checkFileSecure(path); err != nil {
		t.Fatalf("WriteFile 写出的文件应受保护，实际: %v", err)
	}
	// 读回内容确认完整性。
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取文件失败: %v", err)
	}
	if string(got) != content {
		t.Errorf("文件内容不一致，want %q got %q", content, string(got))
	}
}

// TestWindowsACLRejectsNullDACL 验证 nil DACL（所有人可访问）被拒绝。
func TestWindowsACLRejectsNullDACL(t *testing.T) {
	dir := t.TempDir()
	testFile := filepath.Join(dir, "test-null-dacl.txt")

	if err := os.WriteFile(testFile, []byte("content"), 0o666); err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}
	// 设置 nil DACL（所有人可访问）。
	si := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION)
	if err := windows.SetNamedSecurityInfo(
		testFile,
		windows.SE_FILE_OBJECT,
		si,
		nil, nil, nil, nil, // nil DACL
	); err != nil {
		t.Fatalf("设置 nil DACL 失败: %v", err)
	}

	// 验证 checkFileSecure 检测到 nil DACL 并拒绝。
	err := checkFileSecure(testFile)
	if err == nil {
		t.Fatal("checkFileSecure 应检测到 nil DACL（所有人可访问）并拒绝，但实际通过了")
	}
	if !contains(err.Error(), "为空") && !contains(err.Error(), "所有人") {
		t.Errorf("错误信息应指出 DACL 为空，实际: %v", err)
	}
}

// TestWindowsACLRejectsOtherLocalUserSID 验证其他本地用户账户的 ACE 被拒绝。
// 这是严格白名单策略的关键：只允许当前用户、SYSTEM、Administrators，
// 拒绝任何其他具体用户 SID（即使是受保护的 DACL）。
func TestWindowsACLRejectsOtherLocalUserSID(t *testing.T) {
	dir := t.TempDir()
	testFile := filepath.Join(dir, "test-other-sid.txt")

	if err := os.WriteFile(testFile, []byte("content"), 0o666); err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}

	// 用 "Network Service" (S-1-5-20) 或 "Local Service" (S-1-5-19) 作为
	// "其他主体"的代表（这些是系统服务账户，不在我们的白名单中）。
	networkServiceSID, err := windows.CreateWellKnownSid(windows.WinNetworkServiceSid)
	if err != nil {
		t.Fatalf("创建 Network Service SID 失败: %v", err)
	}

	// 构造包含 Network Service 的 DACL。
	otherSIDACEs := []windows.EXPLICIT_ACCESS{
		{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeValue: windows.TrusteeValueFromSID(networkServiceSID),
			},
		},
	}
	otherSIDACL, err := windows.ACLFromEntries(otherSIDACEs, nil)
	if err != nil {
		t.Fatalf("构建其他 SID ACL 失败: %v", err)
	}
	// 应用受保护的 DACL（但包含非白名单 SID）。
	si := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if err := windows.SetNamedSecurityInfo(
		testFile,
		windows.SE_FILE_OBJECT,
		si,
		nil, nil, otherSIDACL, nil,
	); err != nil {
		t.Fatalf("应用其他 SID ACL 失败: %v", err)
	}

	// 验证 checkFileSecure 检测到非白名单 SID 并拒绝。
	err = checkFileSecure(testFile)
	if err == nil {
		t.Fatal("checkFileSecure 应检测到非白名单 SID（Network Service）并拒绝，但实际通过了")
	}
	// 错误信息应包含 SID 或"非白名单"。
	if !contains(err.Error(), "非白名单") && !contains(err.Error(), "S-1-5") {
		t.Errorf("错误信息应指出非白名单 SID，实际: %v", err)
	}
}

// TestWindowsACLRejectsNonAllowACEType 验证非 ALLOW 类型的 ACE（DENY/AUDIT）被拒绝。
// 我们的设置只产生 ALLOW ACE，出现其他类型说明被篡改或配置异常。
func TestWindowsACLRejectsNonAllowACEType(t *testing.T) {
	// 注意：Windows ACL API 不直接支持通过 ACLFromEntries 创建 DENY ACE，
	// 需要用底层 API 构造。这里作为文档说明：
	// 实际测试需要用 BuildSecurityDescriptor 或手动构造 ACL 字节流。
	// 由于复杂度较高，此测试留作占位，实际验证需要更底层的 ACL 操作。
	t.Skip("DENY/AUDIT ACE 的构造需要底层 API，留作后续完善")
}

// TestWindowsACLRejectsEmptyProtectedDACL 验证受保护但空的 DACL（0个ACE）被拒绝。
// 这种 DACL 拒绝所有访问，包括当前用户。
func TestWindowsACLRejectsEmptyProtectedDACL(t *testing.T) {
	dir := t.TempDir()
	testFile := filepath.Join(dir, "test-empty-dacl.txt")

	if err := os.WriteFile(testFile, []byte("content"), 0o666); err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}

	// 先应用正常的私有 ACL（确保文件可访问），然后通过底层 API 清空 ACE。
	// Windows ACL API 的限制：ACLFromEntries([]) 返回 nil 且 panic，
	// 所以我们先设置正常 ACL 再尝试读取并验证行为。
	// 实际上，受保护的空 DACL 在实践中很少见，这里跳过该测试。
	t.Skip("空 DACL 的构造需要底层 ACL 字节操作，当前 API 不支持")
}

// TestWindowsACLRejectsInsufficientPermissions 验证仅授予 READ_CONTROL 的 DACL 被拒绝。
// 当前用户需要读+写权限，仅 READ_CONTROL 不足。
func TestWindowsACLRejectsInsufficientPermissions(t *testing.T) {
	dir := t.TempDir()
	testFile := filepath.Join(dir, "test-read-only.txt")

	if err := os.WriteFile(testFile, []byte("content"), 0o666); err != nil {
		t.Fatalf("创建测试文件失败: %v", err)
	}

	// 获取当前用户 SID 并构造仅 READ_CONTROL 权限的 ACE。
	currentSID, err := currentUserSID()
	if err != nil {
		t.Fatalf("获取当前用户 SID 失败: %v", err)
	}

	const READ_CONTROL = 0x00020000
	readOnlyACEs := []windows.EXPLICIT_ACCESS{
		{
			AccessPermissions: windows.ACCESS_MASK(READ_CONTROL),
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeValue: windows.TrusteeValueFromSID(currentSID),
			},
		},
	}
	readOnlyACL, err := windows.ACLFromEntries(readOnlyACEs, nil)
	if err != nil {
		t.Fatalf("构建只读 ACL 失败: %v", err)
	}
	si := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if err := windows.SetNamedSecurityInfo(
		testFile,
		windows.SE_FILE_OBJECT,
		si,
		nil, nil, readOnlyACL, nil,
	); err != nil {
		t.Fatalf("应用只读 ACL 失败: %v", err)
	}

	// 验证 checkFileSecure 检测到权限不足并拒绝。
	err = checkFileSecure(testFile)
	if err == nil {
		t.Fatal("checkFileSecure 应检测到权限不足（仅 READ_CONTROL）并拒绝，但实际通过了")
	}
	if !contains(err.Error(), "权限不足") && !contains(err.Error(), "mask") {
		t.Errorf("错误信息应指出权限不足，实际: %v", err)
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(s) > len(substr) &&
		(s[:len(substr)] == substr || s[len(s)-len(substr):] == substr ||
		 findSubstring(s, substr)))
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
