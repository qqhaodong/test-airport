package export

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestWriteFailureTriggersCleanup 验证写入失败时触发清理并正确处理错误。
// 使用测试钩子真实注入写入失败，验证错误传播和临时文件清理。
func TestWriteFailureTriggersCleanup(t *testing.T) {
	testBeforeWriteHook = func() error {
		return fmt.Errorf("synthetic write failure")
	}
	defer func() { testBeforeWriteHook = nil }()

	dir := t.TempDir()
	_, err := WriteFile(dir, "test.yaml", "sensitive-content")

	// 应该返回写入失败错误
	if err == nil {
		t.Fatal("应该返回写入失败错误")
	}
	if !strings.Contains(err.Error(), "写入导出文件失败") {
		t.Errorf("错误应提及写入失败: %v", err)
	}

	// 验证临时文件被清理
	files, _ := os.ReadDir(dir)
	if len(files) > 0 {
		t.Errorf("写入失败后不应残留临时文件，实际: %d 个文件", len(files))
	}
}

// TestSyncFailureTriggersCleanup 验证同步失败时触发清理。
func TestSyncFailureTriggersCleanup(t *testing.T) {
	testBeforeSyncHook = func() error {
		return fmt.Errorf("synthetic sync failure")
	}
	defer func() { testBeforeSyncHook = nil }()

	dir := t.TempDir()
	_, err := WriteFile(dir, "test.yaml", "content")

	if err == nil {
		t.Fatal("应该返回同步失败错误")
	}
	if !strings.Contains(err.Error(), "同步导出文件失败") {
		t.Errorf("错误应提及同步失败: %v", err)
	}

	// 验证临时文件被清理
	files, _ := os.ReadDir(dir)
	if len(files) > 0 {
		t.Errorf("同步失败后不应残留临时文件，实际: %d 个文件", len(files))
	}
}

// TestCloseFailureReported 验证关闭失败时正确报告错误。
func TestCloseFailureReported(t *testing.T) {
	testBeforeCloseHook = func() error {
		return fmt.Errorf("synthetic close failure")
	}
	defer func() { testBeforeCloseHook = nil }()

	dir := t.TempDir()
	// 使用自定义publisher触发测试路径（testBeforeCloseHook在测试路径中）
	publisher := func(tempPath, finalPath string, expectedID FileIdentity) error {
		return atomicPublish(tempPath, finalPath, expectedID)
	}

	_, err := writeFileWithPublisher(dir, "test.yaml", "content", publisher)

	if err == nil {
		t.Fatal("应该返回关闭失败错误")
	}
	if !strings.Contains(err.Error(), "关闭导出文件失败") {
		t.Errorf("错误应提及关闭失败: %v", err)
	}
}

// TestRemoveFailureReported 验证清理时删除失败被正确报告。
func TestRemoveFailureReported(t *testing.T) {
	syntheticRemoveErr := fmt.Errorf("synthetic remove failure")
	testRemoveHook = func(path string) error {
		return syntheticRemoveErr
	}
	defer func() { testRemoveHook = nil }()

	dir := t.TempDir()
	// 使用会触发清理的失败publisher
	publisher := func(tempPath, finalPath string, expectedID FileIdentity) error {
		return fmt.Errorf("synthetic publish failure to trigger cleanup")
	}

	_, err := writeFileWithPublisher(dir, "test.yaml", "content", publisher)

	if err == nil {
		t.Fatal("应该返回错误")
	}
	// 错误应包含清理失败的信息
	if !strings.Contains(err.Error(), "清理临时文件失败") {
		t.Errorf("错误应提及清理失败: %v", err)
	}
}

// TestSymlinkToOriginalInodeRejected 验证符号链接（即使指向原 inode）被拒绝。
// 这是妙手报告反例 1 的核心场景：移走原文件，创建 symlink 指向它。
// Lstat 应该检测到符号链接并拒绝，而不是跟随链接。
func TestSymlinkToOriginalInodeRejected(t *testing.T) {
	root := t.TempDir()
	exportDir := filepath.Join(root, "exports")

	// 自定义 publisher：在 atomicPublish 前，替换为指向原文件的 symlink
	customPublisher := func(tempPath, finalPath string, expectedID FileIdentity) error {
		// 移走原文件
		displaced := tempPath + "-displaced"
		if err := os.Rename(tempPath, displaced); err != nil {
			return fmt.Errorf("move temp: %w", err)
		}

		// 创建符号链接指向原文件（相同 inode）
		if err := os.Symlink(displaced, tempPath); err != nil {
			return fmt.Errorf("create symlink: %w", err)
		}

		// 调用真实的 atomicPublish（应该检测到 symlink 并拒绝）
		return atomicPublish(tempPath, finalPath, expectedID)
	}

	_, err := writeFileWithPublisher(exportDir, "test.yaml", "content", customPublisher)

	// 应该返回错误，提及符号链接
	if err == nil {
		t.Fatal("应该拒绝符号链接")
	}
	if !strings.Contains(err.Error(), "符号链接") && !strings.Contains(err.Error(), "symlink") {
		t.Errorf("错误应提及符号链接: %v", err)
	}
}

// TestCodexPublishDoesNotCommitReplacedTemp 验证在publisher内部替换文件后被检测并拒绝发布。
// 注意：这个测试使用测试注入（自定义publisher），在publisher被调用时替换tempPath。
// 对于使用匿名inode的平台（Linux O_TMPFILE），tempPath为空，测试行为会不同。

// 这是用户提供的反例测试：在 publisher 被调用时先替换 tempPath 再执行 atomicPublish。
// 相当于身份检查之后、实际 rename 之前的确定性交错。
func TestCodexPublishDoesNotCommitReplacedTemp(t *testing.T) {
	root := t.TempDir()
	exportDir := filepath.Join(root, "exports")
	var displaced string
	var publishedPath string
	called := 0
	const replacement = "SYNTHETIC-REPLACEMENT"

	publisher := func(tempPath, finalPath string, expectedID FileIdentity) error {
		called++
		publishedPath = finalPath
		displaced = tempPath + "-displaced"
		if err := os.Rename(tempPath, displaced); err != nil {
			t.Fatalf("move original temporary file: %v", err)
		}
		if err := os.WriteFile(tempPath, []byte(replacement), 0o600); err != nil {
			t.Fatalf("create replacement: %v", err)
		}
		return atomicPublish(tempPath, finalPath, expectedID)
	}

	path, err := writeFileWithPublisher(exportDir, "probe.yaml", "synthetic-export", publisher)
	if called != 1 {
		t.Fatalf("replacement interleaving was not exercised: publisher calls=%d", called)
	}
	if err == nil {
		content, readErr := os.ReadFile(path)
		t.Fatalf("published a substituted object: returned=%q planned=%q bytes=%q readErr=%v", path, publishedPath, content, readErr)
	}
	if !strings.Contains(err.Error(), "被替换") && !strings.Contains(err.Error(), "替换") {
		t.Errorf("错误应提及文件被替换: %v", err)
	}
	if _, statErr := os.Stat(publishedPath); !os.IsNotExist(statErr) {
		t.Fatalf("unexpected final path after failed publication: %v", statErr)
	}
	if content, readErr := os.ReadFile(displaced); readErr != nil || string(content) != "synthetic-export" {
		t.Fatalf("displaced original changed: content=%q err=%v", content, readErr)
	}
}

// TestCleanupDetectsReplacedTemporaryFile 验证失败清理时能检测到临时文件被替换。
func TestCleanupDetectsReplacedTemporaryFile(t *testing.T) {
	root := t.TempDir()
	exportDir := filepath.Join(root, "exports")
	victim := filepath.Join(root, "victim-must-not-be-deleted.txt")

	victimContent := "VICTIM-MUST-SURVIVE-CLEANUP"
	if err := os.WriteFile(victim, []byte(victimContent), 0o600); err != nil {
		t.Fatal(err)
	}

	var capturedTempPath string
	var replacementExecuted bool

	customPublisher := func(tempPath, finalPath string, expectedID FileIdentity) error {
		capturedTempPath = tempPath
		if err := os.Remove(tempPath); err != nil {
			return fmt.Errorf("注入前移除临时文件失败: %w", err)
		}
		if err := os.Rename(victim, tempPath); err != nil {
			return fmt.Errorf("注入替换失败: %w", err)
		}
		replacementExecuted = true
		return fmt.Errorf("synthetic publish failure to trigger cleanup")
	}

	_, err := writeFileWithPublisher(exportDir, "test.yaml", "export-content", customPublisher)
	if err == nil {
		t.Fatal("应该返回发布失败错误")
	}
	if !replacementExecuted {
		t.Fatal("替换注入应该被执行")
	}
	if !strings.Contains(err.Error(), "被替换") {
		t.Errorf("错误应提及检测到文件被替换: %v", err)
	}
	if !strings.Contains(err.Error(), "拒绝清理") && !strings.Contains(err.Error(), "保护其他对象") {
		t.Errorf("错误应提及拒绝清理以保护其他对象: %v", err)
	}
	if capturedTempPath == "" {
		t.Fatal("临时文件路径未被捕获")
	}
	victimNow, err := os.ReadFile(capturedTempPath)
	if err != nil {
		t.Errorf("受害者文件应该保留（未被清理删除）: %v", err)
	} else if string(victimNow) != victimContent {
		t.Errorf("受害者文件内容被修改: 期望 %q, 实际 %q", victimContent, victimNow)
	}
}

// TestNormalExportStillWorks 验证正常导出路径。
func TestNormalExportStillWorks(t *testing.T) {
	dir := t.TempDir()
	content := "proxies:\n  - name: test-node\n"
	path, err := WriteFile(dir, "normal-test.yaml", content)
	if err != nil {
		t.Fatalf("正常导出失败: %v", err)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取导出文件失败: %v", err)
	}
	if string(written) != content {
		t.Errorf("导出内容不匹配")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	// 验证文件权限/ACL 安全性
	if runtime.GOOS != "windows" {
		// Unix: 验证 0600 权限
		perm := info.Mode().Perm()
		if perm != 0o600 {
			t.Errorf("文件权限不正确: 期望 0600, 实际 %04o", perm)
		}
	}
	// 所有平台：验证 owner-only ACL/权限
	if err := checkFileSecure(path); err != nil {
		t.Errorf("文件 ACL/权限验证失败: %v", err)
	}
}

// TestExportDirectoryPermissions 验证导出目录权限。
func TestExportDirectoryPermissions(t *testing.T) {
	dir := t.TempDir()
	subdir := filepath.Join(dir, "exports")
	_, err := WriteFile(subdir, "perm.yaml", "proxies:\n  - name: perm-test\n")
	if err != nil {
		t.Fatalf("导出失败: %v", err)
	}
	info, err := os.Stat(subdir)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() {
		t.Fatal("应该是目录")
	}
	// 验证目录权限/ACL 安全性
	if runtime.GOOS != "windows" {
		// Unix: 验证 0700 权限
		perm := info.Mode().Perm()
		if perm != 0o700 {
			t.Errorf("目录权限不正确: 期望 0700, 实际 %04o", perm)
		}
	}
	// 所有平台：验证 owner-only ACL/权限
	if err := checkDirSecure(subdir); err != nil {
		t.Errorf("目录 ACL/权限验证失败: %v", err)
	}
}

// TestMultipleExportsInSameDirectory 验证同一目录多次导出产生不同文件。
func TestMultipleExportsInSameDirectory(t *testing.T) {
	dir := t.TempDir()
	paths := make([]string, 3)
	for i := 0; i < 3; i++ {
		path, err := WriteFile(dir, "multi.yaml", fmt.Sprintf("proxies:\n  - name: multi-%d\n", i))
		if err != nil {
			t.Fatalf("第 %d 次导出失败: %v", i+1, err)
		}
		paths[i] = path
	}
	if paths[0] == paths[1] || paths[1] == paths[2] || paths[0] == paths[2] {
		t.Errorf("多次导出应产生不同文件: %v", paths)
	}
	for i, path := range paths {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("第 %d 个导出文件不存在: %v", i+1, err)
		}
	}
}
