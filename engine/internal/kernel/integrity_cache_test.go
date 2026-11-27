package kernel

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

/* ------------------------------------------------------------------ *
 * M16：内核摘要按资产身份缓存
 *
 * 现状：每个节点起 listener 都会走 OpenNode → EnsureBinary → VerifyInstalled，
 * 而 VerifyInstalled 每次都 os.ReadFile 整个内核二进制再算 SHA256（还有一处
 * 重复计算）。一次 12 并发 × N 节点的检查就是 N 次全量哈希。
 *
 * 口径：同一份资产 + 同一份文件只校验一次；文件或清单变了必须重新校验；
 * 锁身份不同（换版本/换资产）不得命中别人的结论。
 * ------------------------------------------------------------------ */

// installVerifiedFixture 造一份「能通过校验」的安装：二进制摘要等于锁内产物
// 摘要、清单如实反映锁。返回二进制路径与被绑定的锁。
func installVerifiedFixture(t *testing.T) (string, Lock) {
	t.Helper()
	dir := t.TempDir()
	content := "#!/bin/sh\necho verified-kernel\n"
	lock := lockedTestLockFor(content)
	asset, err := lock.Asset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skipf("当前平台无锁定资产: %v", err)
	}
	binaryPath, contentHash := writeTestBinary(t, dir, "mihomo", content)
	if contentHash != asset.BinarySHA256 {
		t.Fatal("测试前提：文件摘要应等于锁内产物摘要")
	}
	manifest := InstallManifest{
		Version:               lock.Version,
		GOOS:                  runtime.GOOS,
		GOARCH:                runtime.GOARCH,
		Asset:                 asset.Name,
		AssetSHA256:           asset.SHA256,
		AssetCompressedSHA256: asset.SHA256,
		BinarySHA256:          asset.BinarySHA256,
		Source:                ManifestSourceOfficial,
		OfficialURL:           lock.URL(asset),
		InstalledAt:           "2026-01-01T00:00:00Z",
	}
	if err := WriteManifest(binaryPath, manifest); err != nil {
		t.Fatalf("写入清单失败: %v", err)
	}
	InvalidateVerificationCache()
	return binaryPath, lock
}

// TestVerifyInstalledHashesBinaryOncePerAsset：同一资产连续校验多次只读/哈希一次。
// 这条是 M16 的主回归——按节点起 listener 时不再重复全量哈希。
func TestVerifyInstalledHashesBinaryOncePerAsset(t *testing.T) {
	binaryPath, lock := installVerifiedFixture(t)
	verifyHashCalls.Store(0)

	for i := 0; i < 5; i++ {
		if err := VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, false); err != nil {
			t.Fatalf("第 %d 次校验应通过: %v", i+1, err)
		}
	}
	if got := verifyHashCalls.Load(); got != 1 {
		t.Fatalf("同一资产被重复读取/哈希：%d 次，期望 1 次", got)
	}
}

// TestVerifyInstalledRevalidatesAfterBinaryChange：文件被改写后缓存必须失效，
// 重新哈希并按锁拒绝。
func TestVerifyInstalledRevalidatesAfterBinaryChange(t *testing.T) {
	binaryPath, lock := installVerifiedFixture(t)
	if err := VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, false); err != nil {
		t.Fatalf("初始校验应通过: %v", err)
	}
	verifyHashCalls.Store(0)

	if err := os.WriteFile(binaryPath, []byte("#!/bin/sh\necho tampered\n"), 0o755); err != nil {
		t.Fatalf("改写二进制失败: %v", err)
	}
	// 真实替换会刷新 mtime；这里显式推后，避免测试机时间粒度造成假命中。
	if err := os.Chtimes(binaryPath, time.Now().Add(2*time.Second), time.Now().Add(2*time.Second)); err != nil {
		t.Fatalf("更新时间戳失败: %v", err)
	}

	err := VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, false)
	if err == nil {
		t.Fatal("资产变更后必须重新校验并拒绝，实际通过了")
	}
	if !errors.Is(err, ErrBinaryNotLocked) {
		t.Fatalf("拒绝原因应是摘要与锁不一致，实际: %v", err)
	}
	if got := verifyHashCalls.Load(); got == 0 {
		t.Fatal("资产变更后仍然命中旧缓存，没有重新哈希")
	}
}

// TestVerifyInstalledRevalidatesAfterManifestChange：清单变了也要重新判定
// （版本/资产/来源都在清单里，缓存不能只看二进制）。
func TestVerifyInstalledRevalidatesAfterManifestChange(t *testing.T) {
	binaryPath, lock := installVerifiedFixture(t)
	if err := VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, false); err != nil {
		t.Fatalf("初始校验应通过: %v", err)
	}

	asset, err := lock.Asset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skipf("当前平台无锁定资产: %v", err)
	}
	stale := InstallManifest{
		Version:               lock.Version + "-stale",
		GOOS:                  runtime.GOOS,
		GOARCH:                runtime.GOARCH,
		Asset:                 asset.Name,
		AssetSHA256:           asset.SHA256,
		AssetCompressedSHA256: asset.SHA256,
		BinarySHA256:          asset.BinarySHA256,
		Source:                ManifestSourceOfficial,
		OfficialURL:           lock.URL(asset),
		InstalledAt:           "2026-01-01T00:00:00Z",
	}
	if err := WriteManifest(binaryPath, stale); err != nil {
		t.Fatalf("改写清单失败: %v", err)
	}
	if err := os.Chtimes(ManifestPath(binaryPath), time.Now().Add(2*time.Second), time.Now().Add(2*time.Second)); err != nil {
		t.Fatalf("更新时间戳失败: %v", err)
	}

	err = VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, false)
	if err == nil {
		t.Fatal("清单变更后仍返回通过，缓存没有按清单失效")
	}
	if !errors.Is(err, ErrInstalledVersionMismatch) {
		t.Fatalf("应判为清单与锁不一致，实际: %v", err)
	}
}

// TestVerifyInstalledCacheIsKeyedByAssetIdentity：换了锁（版本/资产/产物摘要）
// 不得复用旧结论——缓存键必须包含资产身份，不能只看路径。
func TestVerifyInstalledCacheIsKeyedByAssetIdentity(t *testing.T) {
	binaryPath, lock := installVerifiedFixture(t)
	if err := VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, false); err != nil {
		t.Fatalf("初始校验应通过: %v", err)
	}

	other := lock
	for i := range other.Assets {
		other.Assets[i].BinarySHA256 = strings.Repeat("ef", 32)
	}
	err := VerifyInstalled(binaryPath, other, runtime.GOOS, runtime.GOARCH, false)
	if err == nil {
		t.Fatal("换锁后不得复用旧缓存结论，必须重新校验并拒绝")
	}
	if !errors.Is(err, ErrBinaryNotLocked) {
		t.Fatalf("应判为摘要与锁不一致，实际: %v", err)
	}
}
