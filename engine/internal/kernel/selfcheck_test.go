package kernel

import (
	"os"
	"path/filepath"
	"testing"
)

// TestSelfCheckTreatsMissingBinaryAsNotInstalled：还没装内核 ≠ 内核坏了。
//
// 首次安装发生在第一次检查时（按版本锁下载并校验）。如果启动自检把「文件不存在」
// 也判成校验失败，用户会在什么都没做的情况下被扔进只读模式。
func TestSelfCheckTreatsMissingBinaryAsNotInstalled(t *testing.T) {
	manager := &Manager{
		BinaryPath: filepath.Join(t.TempDir(), "mihomo"),
		Lock:       DefaultLock(),
	}
	if err := manager.SelfCheck(); err != nil {
		t.Fatalf("内核还没安装时自检不应失败，实际 %v", err)
	}
}

// TestSelfCheckRejectsTamperedBinary：装好了但对不上版本锁，必须判失败。
//
// 这正是只读降级的触发条件（安装体损坏或被安全软件改动）。
func TestSelfCheckRejectsTamperedBinary(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "mihomo")
	if err := os.WriteFile(binary, []byte("not-the-official-kernel"), 0o700); err != nil {
		t.Fatalf("写入假内核失败: %v", err)
	}
	manager := &Manager{BinaryPath: binary, Lock: DefaultLock()}
	if err := manager.SelfCheck(); err == nil {
		t.Fatal("与版本锁不符的内核必须自检失败（否则只读降级永远不会触发）")
	}
}

// TestSelfCheckRejectsDirectoryPath：路径指向目录同样是坏安装。
func TestSelfCheckRejectsDirectoryPath(t *testing.T) {
	manager := &Manager{BinaryPath: t.TempDir(), Lock: DefaultLock()}
	if err := manager.SelfCheck(); err == nil {
		t.Fatal("内核路径是目录时必须自检失败")
	}
}
