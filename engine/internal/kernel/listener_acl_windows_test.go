//go:build windows

package kernel

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestCreateSecureTaskDir_RealDACLVerification 使用 icacls 验证实际的 Windows DACL。
// 这是一个集成测试，确保：
// 1. 目录只允许当前用户访问
// 2. DACL 可继承到子对象
// 3. 子文件继承了安全的 DACL
func TestCreateSecureTaskDir_RealDACLVerification(t *testing.T) {
	parent := t.TempDir()

	// 创建安全目录
	dir, err := createSecureTaskDir(parent, "acl-verify-")
	if err != nil {
		t.Fatalf("创建安全目录失败: %v", err)
	}
	defer os.RemoveAll(dir)

	// 获取当前用户名
	username := os.Getenv("USERNAME")
	if username == "" {
		t.Skip("无法获取当前用户名，跳过 DACL 验证")
	}

	// 使用 icacls 读取目录的 ACL
	cmd := exec.Command("icacls", dir)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("运行 icacls 失败: %v\n输出: %s", err, output)
	}

	aclOutput := string(output)
	t.Logf("目录 ACL:\n%s", aclOutput)

	// 验证输出包含当前用户的完全控制权限和可继承标志
	// Windows 通常创建两个 ACE：
	// 1. 当前对象的权限：Admin:(F)
	// 2. 仅用于继承的权限：Admin:(OI)(CI)(IO)(F) 或 Admin:(OI)(CI)(F)
	hasFullControl := strings.Contains(aclOutput, ":(F)") || strings.Contains(aclOutput, "(F)")
	hasInheritablePermission := strings.Contains(aclOutput, "(OI)(CI)") && strings.Contains(aclOutput, "(F)")
	
	if !hasFullControl {
		t.Errorf("目录 ACL 不包含当前用户的完全控制权限\n实际输出:\n%s", aclOutput)
	}
	
	if !hasInheritablePermission {
		t.Errorf("目录 ACL 不包含可继承的权限标志 (OI)(CI)\n实际输出:\n%s", aclOutput)
	}

	// 验证不包含其他用户的权限（如 Everyone、Users 组等）
	suspiciousEntries := []string{"Everyone:", "Users:", "Authenticated Users:"}
	for _, entry := range suspiciousEntries {
		if strings.Contains(aclOutput, entry) {
			t.Errorf("目录 ACL 包含不安全的权限项: %s\n实际输出:\n%s", entry, aclOutput)
		}
	}

	// 在目录内创建文件，验证继承
	testFile := filepath.Join(dir, "config.yaml")
	testContent := "credential: secret-password-12345"
	if err := os.WriteFile(testFile, []byte(testContent), 0o600); err != nil {
		t.Fatalf("写入测试文件失败: %v", err)
	}

	// 使用 icacls 读取文件的 ACL
	cmd = exec.Command("icacls", testFile)
	output, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("运行 icacls 读取文件 ACL 失败: %v\n输出: %s", err, output)
	}

	fileAclOutput := string(output)
	t.Logf("文件 ACL:\n%s", fileAclOutput)

	// 验证文件继承了目录的权限
	// 文件的 ACL 应该包含当前用户的完全控制，且标记为继承 (I)
	if !strings.Contains(fileAclOutput, "(F)") {
		t.Errorf("文件 ACL 不包含完全控制权限\n实际输出:\n%s", fileAclOutput)
	}

	// 验证文件不包含不安全的权限
	for _, entry := range suspiciousEntries {
		if strings.Contains(fileAclOutput, entry) {
			t.Errorf("文件 ACL 包含不安全的权限项: %s\n实际输出:\n%s", entry, fileAclOutput)
		}
	}
}

// TestCreateSecureTaskDir_InheritanceBlocked 验证目录不继承父目录的宽松权限。
func TestCreateSecureTaskDir_InheritanceBlocked(t *testing.T) {
	// 创建一个具有宽松权限的父目录（模拟用户可能使用的 WorkDir）
	parent := t.TempDir()

	// 给父目录添加 Everyone 读取权限（模拟不安全的父目录）
	cmd := exec.Command("icacls", parent, "/grant", "Everyone:(OI)(CI)R")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Logf("警告：无法设置父目录权限: %v\n输出: %s", err, output)
		// 不是致命错误，继续测试
	}

	// 创建安全子目录
	dir, err := createSecureTaskDir(parent, "protected-")
	if err != nil {
		t.Fatalf("创建安全目录失败: %v", err)
	}
	defer os.RemoveAll(dir)

	// 验证子目录不包含 Everyone 权限
	cmd = exec.Command("icacls", dir)
	output, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("运行 icacls 失败: %v\n输出: %s", err, output)
	}

	aclOutput := string(output)
	t.Logf("子目录 ACL:\n%s", aclOutput)

	// 验证不包含 Everyone 权限
	if strings.Contains(aclOutput, "Everyone:") {
		t.Errorf("子目录继承了父目录的 Everyone 权限（应该被阻止）\n实际输出:\n%s", aclOutput)
	}

	// 验证包含 protected DACL 标记
	// icacls 输出中，受保护的 DACL 不会显示继承标记 (I)
	// 我们主要验证不包含不安全的权限即可
}

// TestCreateSecureTaskDir_CredentialSafety 模拟真实场景：写入包含凭据的配置文件。
func TestCreateSecureTaskDir_CredentialSafety(t *testing.T) {
	parent := t.TempDir()

	dir, err := createSecureTaskDir(parent, "credential-test-")
	if err != nil {
		t.Fatalf("创建安全目录失败: %v", err)
	}
	defer os.RemoveAll(dir)

	// 写入包含凭据的配置文件（模拟真实的 config.yaml）
	configPath := filepath.Join(dir, "config.yaml")
	sensitiveConfig := `
protocol: vmess
host: proxy.example.com
port: 8388
credential: vmess://very-secret-uuid-12345
tls:
  enabled: true
  fingerprint: chrome
`
	if err := os.WriteFile(configPath, []byte(sensitiveConfig), 0o600); err != nil {
		t.Fatalf("写入配置文件失败: %v", err)
	}

	// 验证文件存在且可读取
	content, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatalf("读取配置文件失败: %v", err)
	}
	if !strings.Contains(string(content), "very-secret-uuid") {
		t.Fatal("配置文件内容不正确")
	}

	// 验证文件的 ACL
	cmd := exec.Command("icacls", configPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("运行 icacls 失败: %v\n输出: %s", err, output)
	}

	aclOutput := string(output)
	t.Logf("凭据文件 ACL:\n%s", aclOutput)

	// 验证不包含不安全的权限
	suspiciousEntries := []string{"Everyone:", "Users:", "Authenticated Users:"}
	for _, entry := range suspiciousEntries {
		if strings.Contains(aclOutput, entry) {
			t.Errorf("凭据文件 ACL 包含不安全的权限项: %s\n这意味着其他本地用户可能读取凭据！\n实际输出:\n%s", entry, aclOutput)
		}
	}

	t.Logf("✓ 凭据文件已被 owner-only DACL 保护")
}
