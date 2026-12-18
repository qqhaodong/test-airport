//go:build windows

package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestOpen_RealDACL_Verification 使用 icacls 验证数据库文件的实际 DACL。
func TestOpen_RealDACL_Verification(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "acl-test.db")

	// 打开数据库
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}

	// 写入数据以触发 WAL 文件创建
	_, err = store.CreateSubscription(ctx, Subscription{
		Name:    "test-sub",
		Kind:    "url",
		URL:     "https://example.com",
		Enabled: true,
	})
	if err != nil {
		store.Close()
		t.Fatalf("写入数据失败: %v", err)
	}

	store.Close()

	// 验证数据库文件的 DACL
	t.Run("DatabaseFile", func(t *testing.T) {
		verifyOwnerOnlyFileACL(t, dbPath, "数据库文件")
	})

	// 验证 WAL 文件的 DACL（如果存在）
	walPath := dbPath + "-wal"
	if _, err := os.Stat(walPath); err == nil {
		t.Run("WALFile", func(t *testing.T) {
			verifyOwnerOnlyFileACL(t, walPath, "WAL 文件")
		})
	} else {
		t.Logf("WAL 文件不存在（可能已被 checkpoint）: %v", err)
	}

	// 验证 SHM 文件的 DACL（如果存在）
	shmPath := dbPath + "-shm"
	if _, err := os.Stat(shmPath); err == nil {
		t.Run("SHMFile", func(t *testing.T) {
			verifyOwnerOnlyFileACL(t, shmPath, "SHM 文件")
		})
	} else {
		t.Logf("SHM 文件不存在（可能已被清理）: %v", err)
	}
}

// verifyOwnerOnlyFileACL 使用 icacls 验证文件只允许当前用户访问。
func verifyOwnerOnlyFileACL(t *testing.T, path, description string) {
	t.Helper()

	cmd := exec.Command("icacls", path)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("运行 icacls 失败: %v\n输出: %s", err, output)
	}

	aclOutput := string(output)
	t.Logf("%s ACL:\n%s", description, aclOutput)

	// 验证包含完全控制权限
	if !strings.Contains(aclOutput, "(F)") {
		t.Errorf("%s ACL 不包含完全控制权限\n实际输出:\n%s", description, aclOutput)
	}

	// 验证不包含不安全的权限
	suspiciousEntries := []string{"Everyone:", "Users:", "Authenticated Users:"}
	for _, entry := range suspiciousEntries {
		if strings.Contains(aclOutput, entry) {
			t.Errorf("%s ACL 包含不安全的权限项: %s\n这意味着其他本地用户可能读取数据库！\n实际输出:\n%s", description, entry, aclOutput)
		}
	}
}

// TestOpen_ExistingUnsafeDatabase_Secured 验证对现有不安全数据库的处理：
// 数据保留，DACL 被收紧为 owner-only。
// 设计：主线程持有 db 连接并写入数据，确认 WAL/SHM 存在和不安全 ACL，
// 然后在连接仍打开时调用 Store.Open 验证数据和 ACL 修复。
func TestOpen_ExistingUnsafeDatabase_Secured(t *testing.T) {
	ctx := context.Background()
	tempDir := t.TempDir()
	dbPath := filepath.Join(tempDir, "unsafe.db")

	// 第一步：用 Store 创建数据库 schema
	{
		store, err := Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("创建初始数据库失败: %v", err)
		}
		store.Close()
	}

	// 第二步：主线程打开连接并写入数据（禁用 auto-checkpoint 确保 WAL 保留）
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)", dbPath)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("主线程打开数据库失败: %v", err)
	}
	defer db.Close()

	db.SetMaxOpenConns(1)

	// 生成符合项目规范的 ID
	genID := func(prefix string) string {
		buf := make([]byte, 8)
		if _, err := rand.Read(buf); err != nil {
			return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
		}
		return fmt.Sprintf("%s_%x", prefix, buf)
	}

	// 写入初始订阅
	initialSubID := genID("sub")
	_, err = db.ExecContext(ctx,
		"INSERT INTO subscriptions (id, name, kind, url, enabled, node_count, last_error, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		initialSubID, "initial-sub", "url", "https://initial.example.com", 1, 0, "", nowText(), nowText())
	if err != nil {
		t.Fatalf("写入初始订阅失败: %v", err)
	}

	// 写入大量订阅以触发 WAL 文件创建
	var legacySubID string
	for i := 0; i < 100; i++ {
		subID := genID("sub")
		_, err = db.ExecContext(ctx,
			"INSERT INTO subscriptions (id, name, kind, url, enabled, node_count, last_error, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
			subID, fmt.Sprintf("legacy-sub-%d", i), "url", "https://legacy.example.com", 1, 0, "", nowText(), nowText())
		if err != nil {
			t.Fatalf("写入订阅 %d 失败: %v", i, err)
		}
		if i == 0 {
			legacySubID = subID
		}
	}

	// 写入节点数据（包括凭据）
	nodeID := genID("node")
	_, err = db.ExecContext(ctx,
		"INSERT INTO nodes (id, subscription_id, name, protocol, host, port, transport, tls, credential, fingerprint, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		nodeID, legacySubID, "legacy-node", "vmess", "legacy.example.com", 443, "tcp", 1, "vmess://legacy-uuid-12345", "fp-legacy", nowText(), nowText())
	if err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}

	// 第三步：确认 WAL/SHM 文件存在（连接仍打开，WAL 未 checkpoint）
	walPath := dbPath + "-wal"
	shmPath := dbPath + "-shm"

	walInfo, err := os.Stat(walPath)
	if err != nil {
		t.Fatalf("WAL 文件不存在（连接仍打开）: %v", err)
	}
	if walInfo.Size() == 0 {
		t.Fatal("WAL 文件为空，无法测试 WAL 数据保全")
	}

	shmInfo, err := os.Stat(shmPath)
	if err != nil {
		t.Fatalf("SHM 文件不存在（连接仍打开）: %v", err)
	}

	t.Logf("✓ WAL 文件大小: %d 字节, SHM 文件大小: %d 字节（连接仍打开）", walInfo.Size(), shmInfo.Size())

	// 第四步：设置所有文件的不安全 ACL（模拟旧数据库）
	for _, path := range []string{dbPath, walPath, shmPath} {
		cmd := exec.Command("icacls", path, "/grant", "Everyone:R")
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("设置 %s 不安全权限失败: %v\n输出: %s", filepath.Base(path), err, output)
		}

		// 验证确实设置了不安全权限
		cmd = exec.Command("icacls", path)
		output, err = cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("验证 %s 不安全权限失败: %v", filepath.Base(path), err)
		}
		if !strings.Contains(string(output), "Everyone") {
			t.Fatalf("%s 未能成功设置不安全权限", filepath.Base(path))
		}
		t.Logf("%s ACL（不安全）:\n%s", filepath.Base(path), output)
	}

	// 第五步：在连接仍打开时，用 Store.Open 打开数据库（应自动修复 ACL）
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("在活动连接存在时 Store.Open 失败: %v", err)
	}
	defer store.Close()

	// 第六步：验证旧数据被保留（包括 WAL 中的数据）
	subs, err := store.ListSubscriptions(ctx)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}

	// 验证初始订阅（主数据库文件数据）
	foundInitial := false
	for _, sub := range subs {
		if sub.ID == initialSubID {
			foundInitial = true
			if sub.Name != "initial-sub" || sub.URL != "https://initial.example.com" {
				t.Errorf("初始订阅数据被修改: Name=%s, URL=%s", sub.Name, sub.URL)
			}
			break
		}
	}
	if !foundInitial {
		t.Fatal("初始订阅数据丢失（主数据库文件数据未保留）")
	}

	// 验证 WAL 订阅（WAL 文件数据）
	foundLegacy := false
	for _, sub := range subs {
		if sub.ID == legacySubID {
			foundLegacy = true
			if sub.Name != "legacy-sub-0" || sub.URL != "https://legacy.example.com" {
				t.Errorf("WAL 订阅数据被修改: Name=%s, URL=%s", sub.Name, sub.URL)
			}
			break
		}
	}
	if !foundLegacy {
		t.Fatal("WAL 订阅数据丢失（WAL 文件数据未保留）")
	}

	// 验证节点（WAL 文件数据）
	nodes, err := store.ListNodes(ctx, NodeFilter{SubscriptionID: legacySubID})
	if err != nil {
		t.Fatalf("读取节点失败: %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("WAL 节点数据丢失: 期望 1 个节点，实际 %d 个", len(nodes))
	}
	if nodes[0].ID != nodeID {
		t.Errorf("WAL 节点 ID 不匹配: 期望 %s，实际 %s", nodeID, nodes[0].ID)
	}
	if nodes[0].Name != "legacy-node" || nodes[0].Host != "legacy.example.com" {
		t.Errorf("WAL 节点数据被修改: Name=%s, Host=%s", nodes[0].Name, nodes[0].Host)
	}

	// 验证凭据（WAL 文件数据）
	credential, err := store.NodeSecret(ctx, nodeID)
	if err != nil {
		t.Fatalf("读取 WAL 凭据失败: %v", err)
	}
	if !strings.Contains(credential, "legacy-uuid") {
		t.Errorf("WAL 凭据被修改或丢失: %s", credential)
	}

	// 第七步：验证可以写入新数据
	newSub, err := store.CreateSubscription(ctx, Subscription{
		Name:    "new-subscription",
		Kind:    "url",
		URL:     "https://new.example.com",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("写入新数据失败: %v", err)
	}

	// 验证新数据确实写入成功
	subs, err = store.ListSubscriptions(ctx)
	if err != nil {
		t.Fatalf("重新读取订阅失败: %v", err)
	}
	foundNew := false
	for _, sub := range subs {
		if sub.ID == newSub.ID {
			foundNew = true
			break
		}
	}
	if !foundNew {
		t.Fatal("新订阅写入后无法读取")
	}

	// 第八步：验证所有文件的 DACL 都被收紧
	var missingFiles []string
	for _, path := range []string{dbPath, walPath, shmPath} {
		if _, err := os.Stat(path); err == nil {
			verifyOwnerOnlyFileACL(t, path, filepath.Base(path))
		} else {
			missingFiles = append(missingFiles, filepath.Base(path))
		}
	}

	if len(missingFiles) > 0 {
		t.Errorf("BLOCKER: 文件 %v 在 Store.Open 后消失，无法验证 ACL 修复。如果是 checkpoint 后重建，新文件可能继承父目录的宽松权限。", missingFiles)
	}

	// 第九步：关闭第一个连接
	db.Close()

	t.Log("✓ 未 checkpoint 的 WAL 数据（订阅、节点、凭据）被保留，新数据可写入，存在文件的 DACL 已验证")
	t.Log("⚠ 本测试未覆盖：(1) 多文件 ACL 修复的原子性与部分失败回滚；(2) 宽松父目录下新建 sidecar 的权限继承")
}

// TestOpen_DirectoryInheritance 验证数据库目录的可继承 DACL。
func TestOpen_DirectoryInheritance(t *testing.T) {
	ctx := context.Background()
	parentDir := t.TempDir()
	dbDir := filepath.Join(parentDir, "db-dir")
	dbPath := filepath.Join(dbDir, "inherit-test.db")

	// 打开数据库（会创建目录）
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}

	// 写入数据
	_, err = store.CreateSubscription(ctx, Subscription{
		Name:    "test-inherit",
		Kind:    "url",
		URL:     "https://example.com",
		Enabled: true,
	})
	if err != nil {
		store.Close()
		t.Fatalf("写入数据失败: %v", err)
	}

	store.Close()

	// 验证目录的 DACL 包含可继承标志（新创建的目录才有 owner-only 可继承 DACL）
	cmd := exec.Command("icacls", dbDir)
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("运行 icacls 失败: %v\n输出: %s", err, output)
	}

	aclOutput := string(output)
	t.Logf("数据库目录 ACL:\n%s", aclOutput)

	// 验证包含可继承标志 (OI)(CI)
	if !strings.Contains(aclOutput, "(OI)(CI)") {
		t.Errorf("新创建目录的 ACL 应包含可继承标志 (OI)(CI)\n实际输出:\n%s", aclOutput)
	}
}

// TestOpen_CredentialSafety 验证包含凭据的数据库的安全性。
func TestOpen_CredentialSafety(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "credential-test.db")

	// 打开数据库
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	defer store.Close()

	// 写入包含凭据的节点
	sub, err := store.CreateSubscription(ctx, Subscription{
		Name:    "test-sub",
		Kind:    "url",
		URL:     "https://example.com",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}

	_, _, err = store.ReplaceNodes(ctx, sub.ID, []NodeRecord{
		{
			Name:        "test-node",
			Protocol:    "vmess",
			Host:        "proxy.example.com",
			Port:        443,
			Transport:   "tcp",
			TLS:         true,
			Credential:  "vmess://very-secret-uuid-12345",
			Fingerprint: "chrome",
		},
	})
	if err != nil {
		t.Fatalf("写入节点失败: %v", err)
	}

	// 读取节点以确认已保存
	nodes, err := store.ListNodes(ctx, NodeFilter{SubscriptionID: sub.ID})
	if err != nil {
		t.Fatalf("读取节点失败: %v", err)
	}

	if len(nodes) != 1 || !nodes[0].HasCredential {
		t.Fatal("节点未正确保存")
	}

	// 读取凭据以验证
	credential, err := store.NodeSecret(ctx, nodes[0].ID)
	if err != nil {
		t.Fatalf("读取凭据失败: %v", err)
	}

	if !strings.Contains(credential, "very-secret-uuid") {
		t.Fatalf("凭据内容不正确: %s", credential)
	}

	// 验证数据库文件的 DACL
	verifyOwnerOnlyFileACL(t, dbPath, "凭据数据库")

	t.Log("✓ 包含凭据的数据库已被 owner-only DACL 保护")
}

// TestOpen_RepeatedOpenClose_Stable 验证反复打开关闭的稳定性。
func TestOpen_RepeatedOpenClose_Stable(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "repeated.db")

	const iterations = 10

	for i := 0; i < iterations; i++ {
		store, err := Open(ctx, dbPath)
		if err != nil {
			t.Fatalf("第 %d 次打开失败: %v", i+1, err)
		}

		// 写入数据
		_, err = store.CreateSubscription(ctx, Subscription{
			Name:    "sub-" + time.Now().Format("20060102150405.000"),
			Kind:    "url",
			URL:     "https://example.com",
			Enabled: true,
		})
		if err != nil {
			store.Close()
			t.Fatalf("第 %d 次写入失败: %v", i+1, err)
		}

		store.Close()
	}

	// 最终验证数据完整性
	store, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("最终打开失败: %v", err)
	}
	defer store.Close()

	subs, err := store.ListSubscriptions(ctx)
	if err != nil {
		t.Fatalf("读取数据失败: %v", err)
	}

	if len(subs) != iterations {
		t.Errorf("反复打开后数据丢失: 期望 %d 个订阅，实际 %d 个", iterations, len(subs))
	}

	// 验证数据库文件的 DACL 仍然安全
	verifyOwnerOnlyFileACL(t, dbPath, "反复使用后的数据库文件")

	// 验证 WAL/SHM sidecar 文件如果存在也被保护
	for _, suffix := range []string{"-wal", "-shm"} {
		sidecarPath := dbPath + suffix
		if _, err := os.Stat(sidecarPath); err == nil {
			verifyOwnerOnlyFileACL(t, sidecarPath, "sidecar 文件 "+suffix)
		}
	}
}
