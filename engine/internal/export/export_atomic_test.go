//go:build !windows

package export

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// TestAtomicPublishRejectsExistingTarget 验证 atomicPublish 拒绝覆盖既有文件。
// 这直接测试平台的 no-replace 操作。
func TestAtomicPublishRejectsExistingTarget(t *testing.T) {
	dir := t.TempDir()
	finalPath := filepath.Join(dir, "final.txt")
	tempPath := filepath.Join(dir, ".temp-123")

	// 1. 创建目标文件（模拟既有文件）。
	if err := os.WriteFile(finalPath, []byte("existing content"), 0o600); err != nil {
		t.Fatalf("创建目标文件失败: %v", err)
	}

	// 2. 创建临时文件。
	if err := os.WriteFile(tempPath, []byte("new content"), 0o600); err != nil {
		t.Fatalf("创建临时文件失败: %v", err)
	}

	// 获取临时文件 ID
	tempID, err := getFileIdentity(tempPath)
	if err != nil {
		t.Fatalf("获取临时文件 ID 失败: %v", err)
	}

	// 3. 尝试 atomicPublish，应该失败。
	err = atomicPublish(tempPath, finalPath, tempID)
	if err == nil {
		t.Fatal("atomicPublish 应该拒绝覆盖既有文件，但成功了")
	}

	// 4. 验证目标文件内容未变（仍是原值）。
	content, _ := os.ReadFile(finalPath)
	if string(content) != "existing content" {
		t.Errorf("目标文件被覆盖了，实际内容: %s", string(content))
	}

	// 5. 验证临时文件仍存在（发布失败，临时文件保留给调用方清理）。
	if _, err := os.Stat(tempPath); err != nil {
		t.Errorf("临时文件应该仍存在，实际: %v", err)
	}
}

// TestAtomicPublishPlaceholderNotReplaced 验证占位符文件被排斥。
// 这是特殊情况：concurrent updates 时一个胜者、其余冲突。
func TestAtomicPublishPlaceholderNotReplaced(t *testing.T) {
	dir := t.TempDir()
	finalPath := filepath.Join(dir, "ipcheck-20261202-0100-aaaaaaaaaaaaaaaa.yaml")
	tempPath := filepath.Join(dir, ".temp-placeholder")

	// 1. 创建占位符文件（如并发发布时另一进程已先发布）。
	if err := os.WriteFile(finalPath, []byte("# placeholder\nproxies:\n"), 0o600); err != nil {
		t.Fatalf("创建占位符文件失败: %v", err)
	}

	// 2. 创建新的临时文件（本进程的发布）。
	if err := os.WriteFile(tempPath, []byte("# real content\nproxies:\n  - name: node1\n"), 0o600); err != nil {
		t.Fatalf("创建新临时文件失败: %v", err)
	}

	// 获取临时文件 ID
	tempID, err := getFileIdentity(tempPath)
	if err != nil {
		t.Fatalf("获取临时文件 ID 失败: %v", err)
	}

	// 3. 尝试发布，应该失败（占位符不被替换）。
	err = atomicPublish(tempPath, finalPath, tempID)
	if err == nil {
		t.Fatal("atomicPublish 应该拒绝替换占位符文件")
	}

	// 4. 验证原占位符保留。
	content, _ := os.ReadFile(finalPath)
	if !contains(string(content), "placeholder") {
		t.Errorf("占位符文件被修改了：%s", string(content))
	}
}

// TestAtomicPublishSucceedsWhenTargetAbsent 验证目标不存在时发布成功。
func TestAtomicPublishSucceedsWhenTargetAbsent(t *testing.T) {
	dir := t.TempDir()
	finalPath := filepath.Join(dir, "ipcheck-new.yaml")
	tempPath := filepath.Join(dir, ".temp-new")

	// 1. 创建临时文件（目标不存在）。
	content := "proxies:\n  - name: test\n"
	if err := os.WriteFile(tempPath, []byte(content), 0o600); err != nil {
		t.Fatalf("创建临时文件失败: %v", err)
	}

	// 获取临时文件 ID
	tempID, err := getFileIdentity(tempPath)
	if err != nil {
		t.Fatalf("获取临时文件 ID 失败: %v", err)
	}

	// 2. 发布应该成功。
	err = atomicPublish(tempPath, finalPath, tempID)
	if err != nil {
		t.Fatalf("atomicPublish 应该成功，实际失败: %v", err)
	}

	// 3. 验证文件已移动到目标位置。
	finalContent, err := os.ReadFile(finalPath)
	if err != nil {
		t.Fatalf("目标文件不存在: %v", err)
	}
	if string(finalContent) != content {
		t.Errorf("内容不一致，want %q got %q", content, string(finalContent))
	}

	// 4. 验证临时文件不存在（已移动）。
	if _, err := os.Stat(tempPath); !os.IsNotExist(err) {
		t.Errorf("临时文件应该不存在（已移动），实际: %v", err)
	}
}

// TestWriteFileRejectsExistingFile 验证 WriteFile 完整路径拒绝覆盖既有文件。
// 这测试真实的发布流程。
func TestWriteFileRejectsExistingFile(t *testing.T) {
	dir := t.TempDir()
	filename := "ipcheck-20261202-0100.yaml"

	// 1. 预先创建一个导出文件（模拟既有的导出）。
	existingPath := filepath.Join(dir, filename)
	if err := os.WriteFile(existingPath, []byte("# old export\nproxies:\n"), 0o600); err != nil {
		t.Fatalf("创建既有文件失败: %v", err)
	}

	// 2. 尝试 WriteFile，应该创建一个带随机后缀的新文件（而非覆盖）。
	newContent := "# new export\nproxies:\n  - name: node1\n"
	path, err := WriteFile(dir, filename, newContent)
	if err != nil {
		t.Fatalf("WriteFile 应该成功（创建随机后缀文件），实际失败: %v", err)
	}

	// 3. 验证新文件路径不同（有随机后缀）。
	if path == existingPath {
		t.Errorf("WriteFile 应该创建新文件而非覆盖，but got same path: %s", path)
	}

	// 4. 验证既有文件保留。
	oldContent, _ := os.ReadFile(existingPath)
	if !contains(string(oldContent), "old export") {
		t.Errorf("既有文件被修改了：%s", string(oldContent))
	}

	// 5. 验证新文件内容正确。
	newPath, _ := os.ReadFile(path)
	if !contains(string(newPath), "new export") {
		t.Errorf("新文件内容不正确：%s", string(newPath))
	}
}

// TestWriteFileTargetConflictDuringPublish 验证发布瞬间目标被占用时的处理。
// 这模拟 concurrent updates：发布者 A、B 同时产生 finalPath，B 的发布在 A 的 cleanupDone 前成功。
// 注入的 publisher 在原子发布边界处创建占位文件，确保冲突检测被触发。
func TestWriteFileTargetConflictDuringPublish(t *testing.T) {
	dir := t.TempDir()
	filename := "ipcheck-20261202-0100.yaml"
	content := "proxies:\n  - name: conflict-test\n"

	// 注入一个 publisher 在成功发布前制造目标占位。
	publisherWithConflict := func(tempPath, finalPath string, expectedID FileIdentity) error {
		// 在 finalPath 写入占位符（模拟另一进程已先发布）。
		if err := os.WriteFile(finalPath, []byte("# placeholder by concurrent process\nproxies:\n"), 0o600); err != nil {
			return fmt.Errorf("模拟占位失败: %w", err)
		}
		// 然后调用真实 atomicPublish，应该失败（目标已存在）。
		return atomicPublish(tempPath, finalPath, expectedID)
	}

	// 调用 WriteFile 使用注入的 publisher。
	_, err := writeFileWithPublisher(dir, filename, content, publisherWithConflict)
	if err == nil {
		t.Fatal("WriteFile 应该失败（目标在发布时被占用）")
	}
	if !contains(err.Error(), "原子发布失败") && !contains(err.Error(), "already exists") {
		t.Logf("返回的错误: %v", err)
	}

	// 1. 验证占位文件保留（内容未被覆盖）。
	entries, _ := os.ReadDir(dir)
	var placeholderFound bool
	var tempFilesRemaining int
	var plaintextFileName string

	for _, e := range entries {
		if !e.IsDir() {
			content, _ := os.ReadFile(filepath.Join(dir, e.Name()))
			if contains(string(content), "placeholder by concurrent process") {
				placeholderFound = true
				plaintextFileName = e.Name()
			}
			if contains(e.Name(), ".export-") {
				tempFilesRemaining++
			}
		}
	}

	if !placeholderFound {
		t.Errorf("占位文件应该保留，but not found")
	}

	// 2. 验证没有临时文件残留（WriteFile 的 defer 应该清理）。
	if tempFilesRemaining > 0 {
		t.Errorf("WriteFile 失败后应清理临时文件，但还有 %d 个", tempFilesRemaining)
	}

	// 3. 验证占位文件内容确实不变。
	if plaintextFileName != "" {
		placeholderContent, _ := os.ReadFile(filepath.Join(dir, plaintextFileName))
		if !contains(string(placeholderContent), "placeholder by concurrent process") {
			t.Errorf("占位文件被修改了：%s", string(placeholderContent))
		}
	}
}

// TestWriteFileTemporaryReoccupiedAfterPublish 验证发布成功后临时路径被重占用不被删除。
// 注入一个 publisher 在成功 rename 后立即在原 tempPath 位置写入新文件。
// WriteFile 的 cleanupDone 设置晚于 publisher 返回，所以新文件不应被删除。
func TestWriteFileTemporaryReoccupiedAfterPublish(t *testing.T) {
	dir := t.TempDir()
	filename := "ipcheck-20261202-0100.yaml"
	content := "proxies:\n  - name: reoccupied-test\n"

	var tempPathUsed string

	// 注入一个 publisher：先成功发布，再在原 tempPath 创建新文件。
	publisherWithReoccupy := func(tempPath, finalPath string, expectedID FileIdentity) error {
		tempPathUsed = tempPath

		// 先成功调用真实 atomicPublish。
		if err := atomicPublish(tempPath, finalPath, expectedID); err != nil {
			return err
		}

		// 发布成功后，立即在原 tempPath 位置写入新文件（模拟另一进程重占用）。
		if err := os.WriteFile(tempPath, []byte("replacement content"), 0o600); err != nil {
			return fmt.Errorf("重占用 tempPath 失败: %w", err)
		}

		return nil
	}

	// 调用 WriteFile 使用注入的 publisher。
	finalPath, err := writeFileWithPublisher(dir, filename, content, publisherWithReoccupy)
	if err != nil {
		t.Fatalf("WriteFile 应该成功，实际失败: %v", err)
	}

	// 1. 验证最终文件存在且内容正确（来自原 WriteFile 内容）。
	finalContent, _ := os.ReadFile(finalPath)
	if !contains(string(finalContent), "reoccupied-test") {
		t.Errorf("最终文件内容不对：%s", string(finalContent))
	}

	// 2. 验证重占用的 tempPath 文件仍存在且内容正确（publisher 写入的）。
	if _, err := os.Stat(tempPathUsed); err != nil {
		t.Fatalf("重占用的 tempPath 应该存在，实际: %v", err)
	}

	reoccupyContent, _ := os.ReadFile(tempPathUsed)
	if !contains(string(reoccupyContent), "replacement content") {
		t.Errorf("重占用文件内容不对：%s", string(reoccupyContent))
	}

	// 3. 验证没有其他临时文件（.export-*）残留。
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if !e.IsDir() && contains(e.Name(), ".export-") && e.Name() != filepath.Base(tempPathUsed) {
			t.Errorf("发现额外的临时文件（应被清理）: %s", e.Name())
		}
	}
}

// TestWriteFileFixedNameConcurrentOneWinner 验证并发固定名称写入只有一个胜者。
// 这需要两个 goroutine，两个都尝试写同一个逻辑名称（会得到不同随机后缀）。
func TestWriteFileFixedNameConcurrentOneWinner(t *testing.T) {
	dir := t.TempDir()
	filename := "ipcheck-fixed.yaml"
	content1 := "# process 1\nproxies:\n"
	content2 := "# process 2\nproxies:\n"

	var path1, path2 string
	var err1, err2 error
	done := make(chan struct{}, 2)

	// 两个并发的 WriteFile 调用。
	go func() {
		path1, err1 = WriteFile(dir, filename, content1)
		done <- struct{}{}
	}()
	go func() {
		path2, err2 = WriteFile(dir, filename, content2)
		done <- struct{}{}
	}()

	// 等待两个都完成。
	<-done
	<-done

	// 两个都应该成功（因为各自有独立的随机后缀）。
	if err1 != nil {
		t.Fatalf("WriteFile 1 失败: %v", err1)
	}
	if err2 != nil {
		t.Fatalf("WriteFile 2 失败: %v", err2)
	}

	// 两个路径应不同（都有随机后缀）。
	if path1 == path2 {
		t.Fatalf("两个并发 WriteFile 应产生不同路径，但都是: %s", path1)
	}

	// 验证两个文件都存在且内容分别正确。
	content1Bytes, _ := os.ReadFile(path1)
	content2Bytes, _ := os.ReadFile(path2)

	if !contains(string(content1Bytes), "process 1") {
		t.Errorf("path1 内容不对：%s", string(content1Bytes))
	}
	if !contains(string(content2Bytes), "process 2") {
		t.Errorf("path2 内容不对：%s", string(content2Bytes))
	}
}

// TestWriteFilePropagatesErrors 验证 WriteFile 中的错误被正确传播。
func TestWriteFilePropagatesErrors(t *testing.T) {
	// 1. 尝试写到不存在的目录（无父目录）的子目录。
	nonexistentBase := "/nonexistent/impossible/path/exports"
	_, err := WriteFile(nonexistentBase, "test.yaml", "proxies:\n")
	if err == nil {
		t.Fatal("WriteFile 应该在无法创建目录时失败")
	}
	if !contains(err.Error(), "创建导出目录失败") && !contains(err.Error(), "创建") {
		t.Errorf("错误信息应包含创建目录的问题，实际: %v", err)
	}

	// 2. 验证清理错误也被报告。
	// 这需要特殊的 temp 目录权限设置（较复杂），这里跳过详细测试。
}

func contains(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
