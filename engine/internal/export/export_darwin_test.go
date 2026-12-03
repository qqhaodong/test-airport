//go:build darwin

package export

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestWriteFileSystemAliasVar 验证 macOS 系统 /var 别名路径可以正常写入。
// 这是 P1 回归测试：默认 t.TempDir() 返回 /var/folders/... 路径，
// /var 是指向 /private/var 的系统符号链接，应被信任而非拒绝。
func TestWriteFileSystemAliasVar(t *testing.T) {
	// 使用默认临时目录，它通常位于 /var/folders/...
	tempBase := t.TempDir()

	// 验证确实在 /var 路径下（如果不是，测试无效但不失败）
	if !strings.HasPrefix(tempBase, "/var/") {
		t.Skipf("临时目录 %s 不在 /var 下，跳过系统别名测试", tempBase)
	}

	dir := filepath.Join(tempBase, "exports")
	content := "proxies:\n  - name: test-node\n"

	// 应该成功写入，不再因 /var 符号链接被拒绝
	path, err := WriteFile(dir, FileName(fixedOptions().Now), content)
	if err != nil {
		t.Fatalf("通过 /var 系统别名写入失败: %v", err)
	}

	// 验证文件内容正确
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取写入文件失败: %v", err)
	}
	if string(written) != content {
		t.Errorf("文件内容不匹配\n期望: %s\n实际: %s", content, string(written))
	}

	// 验证权限正确
	if err := checkFileSecure(path); err != nil {
		t.Errorf("文件权限验证失败: %v", err)
	}
	if err := checkDirSecure(dir); err != nil {
		t.Errorf("目录权限验证失败: %v", err)
	}
}

// TestWriteFileSystemAliasVarExplicit 验证显式使用 /var/... 路径可以写入。
func TestWriteFileSystemAliasVarExplicit(t *testing.T) {
	// 在 /private/var 下创建测试目录（/var 是指向 /private/var 的别名）
	physicalBase := filepath.Join("/private/var/tmp", "ipcheck-test-var-explicit-"+randomSuffix(t))
	if err := os.MkdirAll(physicalBase, 0o700); err != nil {
		t.Fatalf("创建物理测试目录失败: %v", err)
	}
	defer os.RemoveAll(physicalBase)

	// 使用 /var 别名路径访问
	aliasBase := strings.Replace(physicalBase, "/private/var", "/var", 1)
	dir := filepath.Join(aliasBase, "exports")

	content := "proxies:\n  - name: var-alias\n"
	path, err := WriteFile(dir, FileName(fixedOptions().Now), content)
	if err != nil {
		t.Fatalf("通过显式 /var 路径写入失败: %v", err)
	}

	// 验证内容
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if string(written) != content {
		t.Errorf("内容不匹配")
	}
}

// TestWriteFileSystemAliasPhysicalPathEquivalence 验证 /var 和 /private/var 路径等价。
// WriteFile 现在返回与输入一致的路径形式（别名输入→别名输出，物理输入→物理输出），
// 但两者应该指向同一个物理文件。
func TestWriteFileSystemAliasPhysicalPathEquivalence(t *testing.T) {
	physicalBase := filepath.Join("/private/var/tmp", "ipcheck-test-equivalence-"+randomSuffix(t))
	if err := os.MkdirAll(physicalBase, 0o700); err != nil {
		t.Fatalf("创建物理测试目录失败: %v", err)
	}
	defer os.RemoveAll(physicalBase)

	aliasBase := strings.Replace(physicalBase, "/private/var", "/var", 1)

	// 通过别名路径写入
	aliasDir := filepath.Join(aliasBase, "exports")
	content := "proxies:\n  - name: equivalence-test\n"
	aliasPath, err := WriteFile(aliasDir, FileName(fixedOptions().Now), content)
	if err != nil {
		t.Fatalf("通过别名路径写入失败: %v", err)
	}

	// 返回路径应保持别名形式（兼容 API 和桌面 IPC）
	if !strings.HasPrefix(aliasPath, "/var") {
		t.Errorf("通过别名写入应返回别名路径，实际: %s", aliasPath)
	}

	// 通过物理路径写入
	physicalDir := filepath.Join(physicalBase, "exports")
	content2 := "proxies:\n  - name: physical-test\n"
	physicalPath, err := WriteFile(physicalDir, FileName(fixedOptions().Now), content2)
	if err != nil {
		t.Fatalf("通过物理路径写入失败: %v", err)
	}

	// 返回路径应保持物理路径形式
	if !strings.HasPrefix(physicalPath, "/private/var") {
		t.Errorf("通过物理路径写入应返回物理路径，实际: %s", physicalPath)
	}

	// 验证两个文件内容正确
	aliasBytes, err := os.ReadFile(aliasPath)
	if err != nil {
		t.Fatalf("读取别名写入的文件失败: %v", err)
	}
	if string(aliasBytes) != content {
		t.Errorf("别名写入内容不匹配")
	}

	physicalBytes, err := os.ReadFile(physicalPath)
	if err != nil {
		t.Fatalf("读取物理路径写入的文件失败: %v", err)
	}
	if string(physicalBytes) != content2 {
		t.Errorf("物理路径写入内容不匹配")
	}

	// 验证两个文件名不同（no-clobber）
	if filepath.Base(aliasPath) == filepath.Base(physicalPath) {
		t.Fatal("两次写入应产生不同的文件名")
	}

	// 验证是同一物理目录（通过 Stat 比较 inode）
	aliasInfo, err := os.Stat(filepath.Dir(aliasPath))
	if err != nil {
		t.Fatalf("Stat 别名目录失败: %v", err)
	}
	physicalInfo, err := os.Stat(filepath.Dir(physicalPath))
	if err != nil {
		t.Fatalf("Stat 物理目录失败: %v", err)
	}

	if !os.SameFile(aliasInfo, physicalInfo) {
		t.Errorf("别名路径和物理路径应指向同一物理目录（同 inode）")
	}
}

// TestWriteFileSystemAliasTmp 验证 /tmp 系统别名也被正确处理。
func TestWriteFileSystemAliasTmp(t *testing.T) {
	physicalBase := filepath.Join("/private/tmp", "ipcheck-test-tmp-alias-"+randomSuffix(t))
	if err := os.MkdirAll(physicalBase, 0o700); err != nil {
		t.Fatalf("创建物理测试目录失败: %v", err)
	}
	defer os.RemoveAll(physicalBase)

	// 使用 /tmp 别名路径
	aliasBase := strings.Replace(physicalBase, "/private/tmp", "/tmp", 1)
	dir := filepath.Join(aliasBase, "exports")

	content := "proxies:\n  - name: tmp-alias\n"
	path, err := WriteFile(dir, FileName(fixedOptions().Now), content)
	if err != nil {
		t.Fatalf("通过 /tmp 别名写入失败: %v", err)
	}

	// 验证内容和权限
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取失败: %v", err)
	}
	if string(written) != content {
		t.Errorf("内容不匹配")
	}
	if err := checkFileSecure(path); err != nil {
		t.Errorf("文件权限验证失败: %v", err)
	}
}

// TestWriteFileMaliciousAncestorSymlink 验证恶意祖先符号链接仍然被拒绝。
// 即使在系统别名下，用户创建的符号链接也不能被信任。
func TestWriteFileMaliciousAncestorSymlink(t *testing.T) {
	physicalBase := filepath.Join("/private/var/tmp", "ipcheck-test-malicious-"+randomSuffix(t))
	if err := os.MkdirAll(physicalBase, 0o700); err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}
	defer os.RemoveAll(physicalBase)

	// 创建一个真实目录和一个指向它的符号链接
	realDir := filepath.Join(physicalBase, "real-target")
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatalf("创建真实目录失败: %v", err)
	}

	symlinkPath := filepath.Join(physicalBase, "malicious-link")
	if err := os.Symlink(realDir, symlinkPath); err != nil {
		t.Fatalf("创建符号链接失败: %v", err)
	}

	// 尝试通过符号链接路径写入，应该被拒绝
	dir := filepath.Join(symlinkPath, "exports")
	_, err := WriteFile(dir, FileName(fixedOptions().Now), "proxies: []\n")
	if err == nil {
		t.Fatal("应该拒绝恶意祖先符号链接，但成功了")
	}
	if !strings.Contains(err.Error(), "符号链接") {
		t.Errorf("错误消息应提及符号链接，实际: %v", err)
	}
}

// TestWriteFileNestedSymlinkInSystemAlias 验证系统别名路径下的用户符号链接被拒绝。
// /var 本身是受信系统别名，但 /var/tmp/user-created-symlink 应该被拒绝。
func TestWriteFileNestedSymlinkInSystemAlias(t *testing.T) {
	physicalBase := filepath.Join("/private/var/tmp", "ipcheck-test-nested-"+randomSuffix(t))
	if err := os.MkdirAll(physicalBase, 0o700); err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}
	defer os.RemoveAll(physicalBase)

	// 在物理路径下创建真实目标
	realTarget := filepath.Join(physicalBase, "real-target")
	if err := os.MkdirAll(realTarget, 0o700); err != nil {
		t.Fatalf("创建真实目标失败: %v", err)
	}

	// 在物理路径下创建符号链接
	userSymlink := filepath.Join(physicalBase, "user-symlink")
	if err := os.Symlink(realTarget, userSymlink); err != nil {
		t.Fatalf("创建用户符号链接失败: %v", err)
	}

	// 使用 /var 别名访问，但路径包含用户创建的符号链接
	aliasBase := strings.Replace(physicalBase, "/private/var", "/var", 1)
	symlinkViaAlias := filepath.Join(aliasBase, "user-symlink")
	dir := filepath.Join(symlinkViaAlias, "exports")

	// 应该被拒绝
	_, err := WriteFile(dir, FileName(fixedOptions().Now), "proxies: []\n")
	if err == nil {
		t.Fatal("应该拒绝系统别名路径下的用户符号链接，但成功了")
	}
	if !strings.Contains(err.Error(), "符号链接") {
		t.Errorf("错误消息应提及符号链接，实际: %v", err)
	}
}

// TestWriteFileExistingTargetStillProtected 验证在系统别名路径下，
// 既有文件保护仍然有效（no-clobber）。
func TestWriteFileExistingTargetStillProtected(t *testing.T) {
	physicalBase := filepath.Join("/private/var/tmp", "ipcheck-test-noclobber-"+randomSuffix(t))
	if err := os.MkdirAll(physicalBase, 0o700); err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}
	defer os.RemoveAll(physicalBase)

	aliasBase := strings.Replace(physicalBase, "/private/var", "/var", 1)
	dir := filepath.Join(aliasBase, "exports")

	// 第一次写入
	content1 := "proxies:\n  - name: first\n"
	path1, err := WriteFile(dir, FileName(fixedOptions().Now), content1)
	if err != nil {
		t.Fatalf("第一次写入失败: %v", err)
	}

	// 读取原始内容
	original, err := os.ReadFile(path1)
	if err != nil {
		t.Fatalf("读取原始文件失败: %v", err)
	}

	// 第二次写入应该创建新文件（因为有随机后缀），不会覆盖
	content2 := "proxies:\n  - name: second\n"
	path2, err := WriteFile(dir, FileName(fixedOptions().Now), content2)
	if err != nil {
		t.Fatalf("第二次写入失败: %v", err)
	}

	// 两个路径应该不同
	if path1 == path2 {
		t.Errorf("两次写入应该产生不同文件名")
	}

	// 原始文件内容应该未变
	stillOriginal, err := os.ReadFile(path1)
	if err != nil {
		t.Fatalf("读取原始文件失败: %v", err)
	}
	if string(stillOriginal) != string(original) {
		t.Errorf("原始文件被修改了")
	}
}

// randomSuffix 生成随机后缀用于测试目录名（避免冲突）。
func randomSuffix(t *testing.T) string {
	t.Helper()
	name, err := makeUniqueFileName("test.txt")
	if err != nil {
		t.Fatalf("生成随机后缀失败: %v", err)
	}
	parts := strings.Split(strings.TrimSuffix(name, ".txt"), "-")
	return parts[len(parts)-1]
}

// TestWriteFileRealVarAliasReturnForm 验证真实 /var 系统别名输入返回别名形式。
func TestWriteFileRealVarAliasReturnForm(t *testing.T) {
	physicalDir := filepath.Join("/private/var/tmp", "ipcheck-test-real-var-"+randomSuffix(t))
	if err := os.MkdirAll(physicalDir, 0o700); err != nil {
		t.Fatalf("创建物理测试目录失败: %v", err)
	}
	defer os.RemoveAll(physicalDir)

	aliasDir := strings.Replace(physicalDir, "/private/var", "/var", 1)
	content := "proxies:\n  - name: real-var-test\n"
	returnedPath, err := WriteFile(aliasDir, FileName(fixedOptions().Now), content)
	if err != nil {
		t.Fatalf("通过真实 /var 别名写入失败: %v", err)
	}

	if !strings.HasPrefix(returnedPath, "/var/") {
		t.Errorf("通过 /var 别名输入应返回 /var 别名形式，实际: %s", returnedPath)
	}

	physicalReturnedPath := strings.Replace(returnedPath, "/var", "/private/var", 1)
	aliasInfo, err := os.Stat(returnedPath)
	if err != nil {
		t.Fatalf("通过别名路径访问文件失败: %v", err)
	}
	physicalInfo, err := os.Stat(physicalReturnedPath)
	if err != nil {
		t.Fatalf("通过物理路径访问文件失败: %v", err)
	}
	if !os.SameFile(aliasInfo, physicalInfo) {
		t.Errorf("别名路径和物理路径应指向同一文件（同 inode）")
	}

	written, err := os.ReadFile(returnedPath)
	if err != nil {
		t.Fatalf("读取文件失败: %v", err)
	}
	if string(written) != content {
		t.Errorf("文件内容不匹配")
	}
}

// TestWriteFileRealTmpAliasReturnForm 验证真实 /tmp 系统别名输入返回别名形式。
func TestWriteFileRealTmpAliasReturnForm(t *testing.T) {
	physicalDir := filepath.Join("/private/tmp", "ipcheck-test-real-tmp-"+randomSuffix(t))
	if err := os.MkdirAll(physicalDir, 0o700); err != nil {
		t.Fatalf("创建物理测试目录失败: %v", err)
	}
	defer os.RemoveAll(physicalDir)

	aliasDir := strings.Replace(physicalDir, "/private/tmp", "/tmp", 1)
	content := "proxies:\n  - name: real-tmp-test\n"
	returnedPath, err := WriteFile(aliasDir, FileName(fixedOptions().Now), content)
	if err != nil {
		t.Fatalf("通过真实 /tmp 别名写入失败: %v", err)
	}

	if !strings.HasPrefix(returnedPath, "/tmp/") {
		t.Errorf("通过 /tmp 别名输入应返回 /tmp 别名形式，实际: %s", returnedPath)
	}

	physicalReturnedPath := strings.Replace(returnedPath, "/tmp", "/private/tmp", 1)
	aliasInfo, err := os.Stat(returnedPath)
	if err != nil {
		t.Fatalf("通过别名路径访问文件失败: %v", err)
	}
	physicalInfo, err := os.Stat(physicalReturnedPath)
	if err != nil {
		t.Fatalf("通过物理路径访问文件失败: %v", err)
	}
	if !os.SameFile(aliasInfo, physicalInfo) {
		t.Errorf("别名路径和物理路径应指向同一文件（同 inode）")
	}

	written, err := os.ReadFile(returnedPath)
	if err != nil {
		t.Fatalf("读取文件失败: %v", err)
	}
	if string(written) != content {
		t.Errorf("文件内容不匹配")
	}
}

// TestWriteFileRejectsNestedSymlinkNoDirectoryCreated 验证嵌套用户符号链接被拒且不创建目录。
func TestWriteFileRejectsNestedSymlinkNoDirectoryCreated(t *testing.T) {
	root := filepath.Join("/private/var/tmp", "ipcheck-test-nested-reject-"+randomSuffix(t))
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)

	realTarget := filepath.Join(root, "real-target")
	if err := os.MkdirAll(realTarget, 0o700); err != nil {
		t.Fatal(err)
	}

	userLink := filepath.Join(root, "user-link")
	if err := os.Symlink(realTarget, userLink); err != nil {
		t.Fatal(err)
	}

	unsafeDir := filepath.Join(userLink, "must-not-exist-nested")
	_, err := WriteFile(unsafeDir, "probe.yaml", "SHOULD-NOT-EXIST")
	if err == nil {
		t.Fatal("应拒绝嵌套用户符号链接")
	}
	if !strings.Contains(err.Error(), "符号链接") {
		t.Errorf("错误消息应提及符号链接，实际: %v", err)
	}

	if _, statErr := os.Stat(filepath.Join(realTarget, "must-not-exist-nested")); !os.IsNotExist(statErr) {
		t.Errorf("拒绝时不应在符号链接目标内创建目录，Stat 错误: %v", statErr)
	}
}
