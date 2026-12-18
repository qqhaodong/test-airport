//go:build windows

package store

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestOpen_UnsafeExistingDirectory_Rejected 验证首次建库时对已存在不安全目录的拒绝。
// 这是 RLS-003 和任务 D 的核心修复：预先用宽 ACL 创建目录会导致
// WAL/SHM 继承不安全权限，第二次开库会失败。修复后必须在首次建库前就拒绝。
func TestOpen_UnsafeExistingDirectory_Rejected(t *testing.T) {
	ctx := context.Background()

	// 在 t.TempDir() 下创建专属子目录并设置宽继承 ACL（模拟 Node.js mkdirSync 或 os.MkdirAll 的默认行为）
	parentDir := t.TempDir()
	unsafeDir := filepath.Join(parentDir, "unsafe-data-dir")

	// 创建目录但不设置安全 ACL（模拟旧代码路径）
	if err := os.MkdirAll(unsafeDir, 0755); err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}

	// 显式设置不安全的继承 ACL（Everyone 可读，且带继承标志）
	cmd := exec.Command("icacls", unsafeDir, "/grant", "Everyone:(OI)(CI)R")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("设置不安全目录 ACL 失败: %v\n输出: %s", err, output)
	}

	// 验证确实设置了不安全的继承 ACL
	cmd = exec.Command("icacls", unsafeDir)
	output, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("读取目录 ACL 失败: %v", err)
	}
	aclOutput := string(output)
	if !strings.Contains(aclOutput, "Everyone") {
		t.Fatalf("目录 ACL 未包含 Everyone（测试前置条件不满足）\n实际输出:\n%s", aclOutput)
	}
	t.Logf("不安全目录 ACL（测试前置条件）:\n%s", aclOutput)

	// 尝试在不安全目录中首次创建数据库，应该被明确拒绝
	dbPath := filepath.Join(unsafeDir, "ipcheck.db")
	_, err = Open(ctx, dbPath)

	if err == nil {
		t.Fatal("期望首次建库在不安全目录中被拒绝，但实际成功了")
	}

	// 验证错误消息包含关键信息
	errMsg := err.Error()
	expectedKeywords := []string{
		"不安全",
		"无法创建数据库",
		"恢复",
		"独立",
	}

	for _, keyword := range expectedKeywords {
		if !strings.Contains(errMsg, keyword) {
			t.Errorf("错误消息缺少关键词 %q\n实际错误: %v", keyword, err)
		}
	}

	t.Logf("✓ 首次建库正确拒绝了不安全目录，错误消息:\n%v", err)

	// 验证没有创建数据库文件（fail-closed：宁可拒绝也不创建不安全的数据库）
	if _, statErr := os.Stat(dbPath); statErr == nil {
		t.Error("数据库文件不应该被创建（应该在检查阶段就失败）")
	}
}

// TestOpen_SecureNewDirectory_Success 验证在不存在的路径上首次建库会创建安全目录。
func TestOpen_SecureNewDirectory_Success(t *testing.T) {
	ctx := context.Background()

	// 在 t.TempDir() 下使用不存在的专属子目录
	parentDir := t.TempDir()
	secureDir := filepath.Join(parentDir, "secure-new-data", "nested", "deep")
	dbPath := filepath.Join(secureDir, "ipcheck.db")

	// 首次打开应该创建所有父目录并设置安全 ACL
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("在新路径首次建库失败: %v", err)
	}
	defer store.Close()

	// 写入数据以触发 WAL/SHM 创建
	_, err = store.CreateSubscription(ctx, Subscription{
		Name:    "test-secure-sub",
		Kind:    "url",
		URL:     "https://example.com",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("写入数据失败: %v", err)
	}

	// 验证数据库目录的 ACL 是安全的且带继承标志
	cmd := exec.Command("icacls", secureDir)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("读取目录 ACL 失败: %v", err)
	}

	aclOutput := string(output)
	t.Logf("安全创建的目录 ACL:\n%s", aclOutput)

	// 验证不包含不安全的权限
	unsafeEntries := []string{"Everyone:", "Users:", "Authenticated Users:"}
	for _, entry := range unsafeEntries {
		if strings.Contains(aclOutput, entry) {
			t.Errorf("目录 ACL 包含不安全的权限项: %s\n实际输出:\n%s", entry, aclOutput)
		}
	}

	// 验证包含继承标志（OI/CI），这样 WAL/SHM 会继承安全 ACL
	if !strings.Contains(aclOutput, "(OI)") || !strings.Contains(aclOutput, "(CI)") {
		t.Errorf("目录 ACL 缺少继承标志 (OI)(CI)，WAL/SHM 可能无法继承安全权限\n实际输出:\n%s", aclOutput)
	}

	// 验证数据库文件本身的 ACL
	verifyOwnerOnlyFileACL(t, dbPath, "新创建的数据库文件")

	// 验证 WAL/SHM 文件的 ACL（如果存在）
	for _, suffix := range []string{"-wal", "-shm"} {
		sidecarPath := dbPath + suffix
		if _, statErr := os.Stat(sidecarPath); statErr == nil {
			verifyOwnerOnlyFileACL(t, sidecarPath, "继承安全 ACL 的 sidecar"+suffix)
		}
	}
}

// TestOpen_SecureExistingEmptyDirectory_Success 验证在已存在且安全的空目录中首次建库成功。
func TestOpen_SecureExistingEmptyDirectory_Success(t *testing.T) {
	ctx := context.Background()

	// 在 t.TempDir() 下使用专属子目录
	parentDir := t.TempDir()
	secureDir := filepath.Join(parentDir, "secure-empty-dir")

	// 使用 store 包的安全目录创建逻辑创建目录
	// 这模拟了用户手动创建了安全目录的场景
	if err := os.MkdirAll(secureDir, 0700); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}

	// 设置安全的继承 ACL（owner-only with OI/CI）
	// 这模拟 ensureSecureDBDir → createDirWithSecureDACL 的结果
	// 注意：这里需要获取当前用户名
	currentUser := os.Getenv("USERNAME")
	if currentUser == "" {
		t.Skip("无法获取当前用户名，跳过测试")
	}

	// 设置 owner-only 继承 ACL
	cmd := exec.Command("icacls", secureDir, "/inheritance:r")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("移除继承失败: %v\n输出: %s", err, output)
	}

	cmd = exec.Command("icacls", secureDir, "/grant:r", currentUser+":(OI)(CI)F")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("设置安全 ACL 失败: %v\n输出: %s", err, output)
	}

	// 验证目录 ACL 是安全的
	cmd = exec.Command("icacls", secureDir)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("读取目录 ACL 失败: %v", err)
	}
	t.Logf("预先创建的安全目录 ACL:\n%s", string(output))

	// 在安全目录中首次建库应该成功
	dbPath := filepath.Join(secureDir, "ipcheck.db")
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("在安全空目录中首次建库失败: %v", err)
	}
	defer store.Close()

	// 写入数据触发 WAL/SHM
	_, err = store.CreateSubscription(ctx, Subscription{
		Name:    "test-secure-empty-sub",
		Kind:    "url",
		URL:     "https://example.com",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("写入数据失败: %v", err)
	}

	// 验证数据库和 sidecar 文件的 ACL
	verifyOwnerOnlyFileACL(t, dbPath, "安全目录中的数据库文件")

	for _, suffix := range []string{"-wal", "-shm"} {
		sidecarPath := dbPath + suffix
		if _, statErr := os.Stat(sidecarPath); statErr == nil {
			verifyOwnerOnlyFileACL(t, sidecarPath, "安全目录中的 sidecar"+suffix)
		}
	}
}
