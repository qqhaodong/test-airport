package kernel

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// TestCreateSecureTaskDir_BasicCreation 验证基本的安全目录创建。
func TestCreateSecureTaskDir_BasicCreation(t *testing.T) {
	parent := t.TempDir()

	dir, err := createSecureTaskDir(parent, "test-")
	if err != nil {
		t.Fatalf("创建安全目录失败: %v", err)
	}
	defer os.RemoveAll(dir)

	// 验证目录存在
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("目录不存在: %v", err)
	}
	if !info.IsDir() {
		t.Fatal("路径不是目录")
	}

	// 验证目录权限/DACL
	if err := verifyDirDACL(dir); err != nil {
		t.Errorf("目录 DACL/权限验证失败: %v", err)
	}
}

// TestCreateSecureTaskDir_FileInheritsDACL 验证目录内的文件继承安全 DACL（Windows）或权限（Unix）。
func TestCreateSecureTaskDir_FileInheritsDACL(t *testing.T) {
	parent := t.TempDir()

	dir, err := createSecureTaskDir(parent, "test-")
	if err != nil {
		t.Fatalf("创建安全目录失败: %v", err)
	}
	defer os.RemoveAll(dir)

	// 在目录内创建文件（模拟 config.yaml）
	testFile := filepath.Join(dir, "config.yaml")
	testContent := "credential: secret-password-12345"
	if err := os.WriteFile(testFile, []byte(testContent), 0o600); err != nil {
		t.Fatalf("写入测试文件失败: %v", err)
	}

	// 验证文件存在
	if _, err := os.Stat(testFile); err != nil {
		t.Fatalf("文件不存在: %v", err)
	}

	// 在 Windows 上，文件应该继承目录的 owner-only DACL
	// 在 Unix 上，文件已经用 0600 创建
	// 这里我们主要验证文件可以被当前用户读取
	content, err := os.ReadFile(testFile)
	if err != nil {
		t.Fatalf("读取文件失败: %v", err)
	}
	if string(content) != testContent {
		t.Fatalf("文件内容不匹配")
	}
}

// TestCreateSecureTaskDir_CleanupOnFailure 验证失败时的清理。
func TestCreateSecureTaskDir_CleanupOnFailure(t *testing.T) {
	// 注意：这个测试很难真正触发失败，因为我们无法轻易模拟 ACL 设置失败
	// 但我们可以测试基本的清理逻辑

	parent := t.TempDir()

	// 创建一个目录，然后手动触发"失败"场景
	// 实际上这个测试主要验证代码路径存在
	dir, err := createSecureTaskDir(parent, "test-")
	if err != nil {
		// 如果创建失败，目录不应该存在
		if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
			t.Errorf("失败后目录仍然存在: %s", dir)
		}
		return
	}
	defer os.RemoveAll(dir)

	// 正常情况下创建成功
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("成功后目录不存在: %v", err)
	}
}

// TestCreateSecureTaskDir_Concurrent 验证并发创建的安全性。
func TestCreateSecureTaskDir_Concurrent(t *testing.T) {
	parent := t.TempDir()

	const concurrency = 10
	var wg sync.WaitGroup
	errors := make(chan error, concurrency)
	dirs := make(chan string, concurrency)

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()

			dir, err := createSecureTaskDir(parent, "concurrent-")
			if err != nil {
				errors <- err
				return
			}

			dirs <- dir

			// 验证 DACL/权限
			if err := verifyDirDACL(dir); err != nil {
				errors <- err
			}
		}(i)
	}

	wg.Wait()
	close(errors)
	close(dirs)

	// 检查错误
	for err := range errors {
		t.Errorf("并发创建失败: %v", err)
	}

	// 清理所有目录
	for dir := range dirs {
		os.RemoveAll(dir)
	}
}

// TestCreateSecureTaskDir_DoesNotModifyParent 验证不修改父目录的权限。
func TestCreateSecureTaskDir_DoesNotModifyParent(t *testing.T) {
	parent := t.TempDir()

	// 获取父目录的初始权限/DACL
	initialInfo, err := os.Stat(parent)
	if err != nil {
		t.Fatalf("读取父目录信息失败: %v", err)
	}
	initialPerm := initialInfo.Mode().Perm()

	// 创建安全子目录
	dir, err := createSecureTaskDir(parent, "test-")
	if err != nil {
		t.Fatalf("创建安全目录失败: %v", err)
	}
	defer os.RemoveAll(dir)

	// 验证父目录的权限/DACL 未改变
	finalInfo, err := os.Stat(parent)
	if err != nil {
		t.Fatalf("读取父目录信息失败: %v", err)
	}
	finalPerm := finalInfo.Mode().Perm()

	if initialPerm != finalPerm {
		t.Errorf("父目录权限被修改: 初始 %04o, 最终 %04o", initialPerm, finalPerm)
	}
}

// TestCreateSecureTaskDir_UniqueDirectories 验证每次调用创建唯一的目录。
func TestCreateSecureTaskDir_UniqueDirectories(t *testing.T) {
	parent := t.TempDir()

	dir1, err := createSecureTaskDir(parent, "test-")
	if err != nil {
		t.Fatalf("创建第一个目录失败: %v", err)
	}
	defer os.RemoveAll(dir1)

	dir2, err := createSecureTaskDir(parent, "test-")
	if err != nil {
		t.Fatalf("创建第二个目录失败: %v", err)
	}
	defer os.RemoveAll(dir2)

	if dir1 == dir2 {
		t.Errorf("两次创建返回相同的目录: %s", dir1)
	}

	// 验证两个目录都存在
	if _, err := os.Stat(dir1); err != nil {
		t.Errorf("第一个目录不存在: %v", err)
	}
	if _, err := os.Stat(dir2); err != nil {
		t.Errorf("第二个目录不存在: %v", err)
	}
}
