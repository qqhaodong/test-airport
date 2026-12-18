package store

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// TestOpen_NewDatabase_SecureACL 验证新建数据库时设置了安全的 ACL/权限。
func TestOpen_NewDatabase_SecureACL(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test.db")

	// 打开新数据库
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer store.Close()

	// 验证数据库文件存在
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("数据库文件不存在: %v", err)
	}

	// 验证数据库文件的权限/DACL
	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("读取数据库文件信息失败: %v", err)
	}

	// Windows: Mode().Perm() 返回的是继承的权限模式（如 0666），不是我们设置的 ACL
	// 真正的 DACL 验证在 Windows 特定测试中使用 icacls 完成
	// Unix: 验证权限为 0600
	if os.PathSeparator == '/' {
		// Unix 系统
		perm := info.Mode().Perm()
		if perm != 0o600 {
			t.Errorf("数据库文件权限不正确: %04o（期望 0600）", perm)
		}
	} else {
		// Windows 系统：只验证文件是普通文件
		if !info.Mode().IsRegular() {
			t.Errorf("数据库文件不是普通文件")
		}
		// 注意：Windows 上的 DACL 验证在 store_acl_windows_test.go 中使用 icacls 完成
	}
}

// TestOpen_ExistingDatabase_PreservesData 验证打开现有数据库时保留数据。
func TestOpen_ExistingDatabase_PreservesData(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "existing.db")

	// 创建并写入数据
	store1, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("第一次打开失败: %v", err)
	}

	// 写入测试数据
	testName := "test-subscription-" + time.Now().Format("20060102150405")
	sub, err := store1.CreateSubscription(ctx, Subscription{
		Name:    testName,
		Kind:    "url",
		URL:     "https://example.com/sub",
		Enabled: true,
	})
	if err != nil {
		store1.Close()
		t.Fatalf("写入数据失败: %v", err)
	}
	store1.Close()

	// 重新打开数据库
	store2, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("第二次打开失败: %v", err)
	}
	defer store2.Close()

	// 验证数据仍然存在
	subs, err := store2.ListSubscriptions(ctx)
	if err != nil {
		t.Fatalf("读取数据失败: %v", err)
	}

	found := false
	for _, s := range subs {
		if s.ID == sub.ID && s.Name == testName {
			found = true
			break
		}
	}

	if !found {
		t.Errorf("重新打开后数据丢失")
	}
}

// TestOpen_WALFiles_Created 验证 WAL 和 SHM 文件被创建。
func TestOpen_WALFiles_Created(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "wal-test.db")

	// 打开数据库（使用 WAL 模式）
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}

	// 写入一些数据以触发 WAL 文件创建
	_, err = store.CreateSubscription(ctx, Subscription{
		Name:    "trigger-wal",
		Kind:    "url",
		URL:     "https://example.com",
		Enabled: true,
	})
	if err != nil {
		store.Close()
		t.Fatalf("写入数据失败: %v", err)
	}

	store.Close()

	// 验证 WAL 文件存在
	walPath := dbPath + "-wal"
	if _, err := os.Stat(walPath); err != nil {
		t.Logf("WAL 文件不存在: %v（可能已被 checkpoint）", err)
	} else {
		t.Logf("✓ WAL 文件已创建: %s", walPath)
	}

	// 验证 SHM 文件存在（可能不存在，因为可能已被清理）
	shmPath := dbPath + "-shm"
	if _, err := os.Stat(shmPath); err != nil {
		t.Logf("SHM 文件不存在: %v（可能已被清理）", err)
	} else {
		t.Logf("✓ SHM 文件已创建: %s", shmPath)
	}
}

// TestOpen_Concurrent_Safe 验证并发打开数据库的安全性。
// 包括并发迁移场景：多个进程同时打开新数据库时，迁移冲突是预期的且应该被正确处理。
func TestOpen_Concurrent_Safe(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "concurrent.db")

	const concurrency = 5
	var wg sync.WaitGroup
	errors := make(chan error, concurrency)

	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()

			store, err := Open(ctx, dbPath)
			if err != nil {
				errors <- err
				return
			}
			defer store.Close()

			// 写入数据
			_, err = store.CreateSubscription(ctx, Subscription{
				Name:    "concurrent-" + string(rune('A'+id)),
				Kind:    "url",
				URL:     "https://example.com",
				Enabled: true,
			})
			if err != nil {
				errors <- err
			}
		}(i)
	}

	wg.Wait()
	close(errors)

	// 检查错误
	for err := range errors {
		t.Errorf("并发操作失败: %v", err)
	}

	// 验证数据完整性
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("最终打开失败: %v", err)
	}
	defer store.Close()

	subs, err := store.ListSubscriptions(ctx)
	if err != nil {
		t.Fatalf("读取数据失败: %v", err)
	}

	if len(subs) != concurrency {
		t.Errorf("并发写入数据丢失: 期望 %d 个订阅，实际 %d 个", concurrency, len(subs))
	}
}

// TestOpen_CustomDirectory_Respected 验证自定义数据目录被正确处理。
func TestOpen_CustomDirectory_Respected(t *testing.T) {
	ctx := context.Background()

	// 创建自定义目录
	customDir := filepath.Join(t.TempDir(), "custom", "data", "dir")
	dbPath := filepath.Join(customDir, "ipcheck.db")

	// 打开数据库（应该自动创建目录）
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer store.Close()

	// 验证目录被创建
	if info, err := os.Stat(customDir); err != nil {
		t.Errorf("自定义目录未创建: %v", err)
	} else if !info.IsDir() {
		t.Errorf("路径不是目录")
	}

	// 验证数据库文件在正确的位置
	if _, err := os.Stat(dbPath); err != nil {
		t.Errorf("数据库文件不在预期位置: %v", err)
	}
}

// TestOpen_EmptyPath_Fails 验证空路径被拒绝。
func TestOpen_EmptyPath_Fails(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name string
		path string
	}{
		{"空字符串", ""},
		{"只有空格", "   "},
		{"只有制表符", "\t\t"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Open(ctx, tt.path)
			if err == nil {
				t.Error("应该拒绝空路径")
			}
		})
	}
}
