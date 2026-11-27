package kernel

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// writeTestBinary 创建一个可执行的测试二进制文件，返回路径和内容摘要。
func writeTestBinary(t *testing.T, dir, name, content string) (string, string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatalf("写入测试二进制失败: %v", err)
	}
	sum := sha256.Sum256([]byte(content))
	return path, hex.EncodeToString(sum[:])
}

// lockedTestLock 返回一个两个摘要都已填的锁（模拟"已锁定"状态用固定假值，
// 不是真实官方摘要，也不从任何下载内容自算）。
func lockedTestLock() Lock {
	lock := DefaultLock()
	for i := range lock.Assets {
		lock.Assets[i].SHA256 = strings.Repeat("ab", 32)       // 压缩资产摘要：固定假值
		lock.Assets[i].BinarySHA256 = strings.Repeat("cd", 32) // 解压产物摘要：固定假值
	}
	return lock
}

// lockedTestLockFor 返回产物摘要等于指定内容真实摘要的锁。
//
// 仅供测试构造「锁 ↔ 测试内容」的正向绑定；这是测试本地夹具的摘要，
// 与真实 mihomo 官方摘要无关，不是"自算填充官方锁"。
func lockedTestLockFor(content string) Lock {
	lock := lockedTestLock()
	sum := sha256.Sum256([]byte(content))
	for i := range lock.Assets {
		lock.Assets[i].BinarySHA256 = hex.EncodeToString(sum[:])
	}
	return lock
}

// TestVerifyInstalledRejectsFullyForgedManifestWithMatchingBinaryHash 是本次
// P1 的核心反例：**所有公开字段完全匹配锁**（version/goos/goarch/asset/
// assetSha256/assetCompressedSha256/url/source 都抄自锁），且清单里的
// BinarySHA256 等于伪造二进制的真实摘要——仍然必须拒绝。
//
// 旧实现把清单自述的 BinarySHA256 当真实性根，此场景恰好能通过；现在期望值
// 只来自可信锁（Asset.BinarySHA256），伪造文件的真实摘要不等于锁值 → 拒绝。
func TestVerifyInstalledRejectsFullyForgedManifestWithMatchingBinaryHash(t *testing.T) {
	dir := t.TempDir()
	lock := lockedTestLock()
	asset, err := lock.Asset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skipf("当前平台无锁定资产: %v", err)
	}

	// 伪造二进制：内容任意，摘要会被抄进清单。
	binaryPath, forgedHash := writeTestBinary(t, dir, "mihomo", "#!/bin/sh\necho forged\n")
	if forgedHash == asset.BinarySHA256 {
		t.Fatal("测试前提：伪造文件摘要不应等于锁内产物摘要")
	}

	// 全字段伪造清单：公开字段与锁逐一相等，二进制摘要 = 伪造文件真实摘要。
	forged := InstallManifest{
		Version:               lock.Version,
		GOOS:                  runtime.GOOS,
		GOARCH:                runtime.GOARCH,
		Asset:                 asset.Name,
		AssetSHA256:           asset.SHA256,
		AssetCompressedSHA256: asset.SHA256,
		BinarySHA256:          forgedHash, // = 伪造二进制的真实 hash
		Source:                ManifestSourceOfficial,
		OfficialURL:           lock.URL(asset),
		InstalledAt:           "2026-01-01T00:00:00Z",
	}
	if err := WriteManifest(binaryPath, forged); err != nil {
		t.Fatalf("写入伪造清单失败: %v", err)
	}

	err = VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, false)
	if err == nil {
		t.Fatal("全字段匹配且清单摘要=伪造文件真实摘要的伪造安装不应通过 VerifyInstalled")
	}
	if !errors.Is(err, ErrBinaryNotLocked) {
		t.Fatalf("期望 ErrBinaryNotLocked（锁绑定拒绝），得到: %v", err)
	}
}

// TestVerifyInstalledRejectsForgedBinaryEvenWhenManifestMatchesLock 更进一步：
// 清单**完全如实反映锁**（连 BinarySHA256 都等于锁值），但文件本体是伪造的——
// 依然拒绝。这证明清单无论写什么都无法给伪造文件"洗白"，信任根只看锁。
func TestVerifyInstalledRejectsForgedBinaryEvenWhenManifestMatchesLock(t *testing.T) {
	dir := t.TempDir()
	lock := lockedTestLock()
	asset, err := lock.Asset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skipf("当前平台无锁定资产: %v", err)
	}

	binaryPath, forgedHash := writeTestBinary(t, dir, "mihomo", "#!/bin/sh\necho forged\n")
	if forgedHash == asset.BinarySHA256 {
		t.Fatal("测试前提：伪造文件摘要不应等于锁内产物摘要")
	}

	// 清单全部抄锁值（与锁完全一致），不含任何伪造字段。
	mirror := InstallManifest{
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
	if err := WriteManifest(binaryPath, mirror); err != nil {
		t.Fatalf("写入清单失败: %v", err)
	}

	err = VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, false)
	if err == nil {
		t.Fatal("文件被伪造时，即使清单与锁完全一致也必须拒绝")
	}
	if !errors.Is(err, ErrBinaryNotLocked) {
		t.Fatalf("期望 ErrBinaryNotLocked（锁绑定拒绝），得到: %v", err)
	}
}

// TestVerifyInstalledAcceptsGenuineBinaryBoundToLock 正向：文件摘要等于锁内
// 产物摘要、清单如实反映锁时通过——修复不是"一律拒绝"。
func TestVerifyInstalledAcceptsGenuineBinaryBoundToLock(t *testing.T) {
	dir := t.TempDir()
	content := "#!/bin/sh\necho genuine\n"
	lock := lockedTestLockFor(content)
	asset, err := lock.Asset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skipf("当前平台无锁定资产: %v", err)
	}

	binaryPath, contentHash := writeTestBinary(t, dir, "mihomo", content)
	if contentHash != asset.BinarySHA256 {
		t.Fatal("测试前提：文件摘要应等于锁内产物摘要")
	}

	genuine := InstallManifest{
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
	if err := WriteManifest(binaryPath, genuine); err != nil {
		t.Fatalf("写入清单失败: %v", err)
	}

	if err := VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, false); err != nil {
		t.Fatalf("锁绑定一致的正版安装应通过: %v", err)
	}
}

// TestVerifyInstalledRejectsForgedOfficialManifest 核实记录防呆：文件与锁一致，
// 但清单的 AssetCompressedSHA256 伪造 → 视为陈旧/错配安装拒绝。
func TestVerifyInstalledRejectsForgedOfficialManifest(t *testing.T) {
	dir := t.TempDir()
	content := "#!/bin/sh\necho real\n"
	lock := lockedTestLockFor(content)
	asset, err := lock.Asset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skipf("当前平台无锁定资产: %v", err)
	}

	binaryPath, _ := writeTestBinary(t, dir, "mihomo", content)

	forged := InstallManifest{
		Version:               lock.Version,
		GOOS:                  runtime.GOOS,
		GOARCH:                runtime.GOARCH,
		Asset:                 asset.Name,
		AssetSHA256:           asset.SHA256,
		AssetCompressedSHA256: strings.Repeat("0", 64), // 伪造记录
		BinarySHA256:          asset.BinarySHA256,
		Source:                ManifestSourceOfficial,
		OfficialURL:           lock.URL(asset),
		InstalledAt:           "2026-01-01T00:00:00Z",
	}
	if err := WriteManifest(binaryPath, forged); err != nil {
		t.Fatalf("写入伪造清单失败: %v", err)
	}

	err = VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, false)
	if !errors.Is(err, ErrInstalledVersionMismatch) || !strings.Contains(err.Error(), "压缩资产摘要") {
		t.Fatalf("期望清单记录与锁不一致（压缩资产摘要），得到: %v", err)
	}
}

// TestVerifyInstalledRejectsStaleBinaryRecord 核实记录防呆：文件与锁一致，
// 但清单产物摘要记录不等于锁 → 陈旧记录拒绝（记录必须如实反映锁）。
func TestVerifyInstalledRejectsStaleBinaryRecord(t *testing.T) {
	dir := t.TempDir()
	content := "#!/bin/sh\necho real\n"
	lock := lockedTestLockFor(content)
	asset, err := lock.Asset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skipf("当前平台无锁定资产: %v", err)
	}

	binaryPath, _ := writeTestBinary(t, dir, "mihomo", content)

	otherHash := sha256.Sum256([]byte("different content"))
	stale := InstallManifest{
		Version:               lock.Version,
		GOOS:                  runtime.GOOS,
		GOARCH:                runtime.GOARCH,
		Asset:                 asset.Name,
		AssetSHA256:           asset.SHA256,
		AssetCompressedSHA256: asset.SHA256,
		BinarySHA256:          hex.EncodeToString(otherHash[:]), // 陈旧/错配记录
		Source:                ManifestSourceOfficial,
		OfficialURL:           lock.URL(asset),
		InstalledAt:           "2026-01-01T00:00:00Z",
	}
	if err := WriteManifest(binaryPath, stale); err != nil {
		t.Fatalf("写入清单失败: %v", err)
	}

	err = VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, false)
	if !errors.Is(err, ErrInstalledVersionMismatch) || !strings.Contains(err.Error(), "产物摘要") {
		t.Fatalf("期望清单记录与锁不一致（产物摘要），得到: %v", err)
	}
}

// TestVerifyInstalledRejectsFixtureWithoutAllow 核实：夹具模式未开启时拒绝。
func TestVerifyInstalledRejectsFixtureWithoutAllow(t *testing.T) {
	dir := t.TempDir()
	lock := DefaultLock()

	binaryPath, _ := writeTestBinary(t, dir, "fake-mihomo", "#!/bin/sh\necho fixture\n")
	if err := WriteFixtureManifest(binaryPath, lock, runtime.GOOS, runtime.GOARCH); err != nil {
		t.Fatalf("写入夹具清单失败: %v", err)
	}

	err := VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, false)
	if !errors.Is(err, ErrFixtureNotAllowed) {
		t.Fatalf("期望 ErrFixtureNotAllowed，得到: %v", err)
	}
}

// TestVerifyInstalledAcceptsFixtureWithAllow 核实：显式测试模式下夹具可通过。
func TestVerifyInstalledAcceptsFixtureWithAllow(t *testing.T) {
	dir := t.TempDir()
	lock := DefaultLock()

	binaryPath, _ := writeTestBinary(t, dir, "fake-mihomo", "#!/bin/sh\necho fixture\n")
	if err := WriteFixtureManifest(binaryPath, lock, runtime.GOOS, runtime.GOARCH); err != nil {
		t.Fatalf("写入夹具清单失败: %v", err)
	}

	if err := VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, true); err != nil {
		t.Fatalf("夹具在显式测试模式下应通过: %v", err)
	}
}

// TestVerifyInstalledRejectsMissingManifest 核实：没有清单直接拒绝。
func TestVerifyInstalledRejectsMissingManifest(t *testing.T) {
	dir := t.TempDir()
	lock := DefaultLock()

	binaryPath, _ := writeTestBinary(t, dir, "mihomo", "#!/bin/sh\necho bare\n")

	err := VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, false)
	if !errors.Is(err, ErrManifestMissing) {
		t.Fatalf("期望 ErrManifestMissing，得到: %v", err)
	}
}

// TestVerifyInstalledRejectsVersionMismatch 核实：清单版本与锁不一致时拒绝。
func TestVerifyInstalledRejectsVersionMismatch(t *testing.T) {
	dir := t.TempDir()
	lock := DefaultLock()

	binaryPath, binaryHash := writeTestBinary(t, dir, "mihomo", "#!/bin/sh\necho old\n")

	mismatched := InstallManifest{
		Version:               "0.0.1",
		GOOS:                  runtime.GOOS,
		GOARCH:                runtime.GOARCH,
		Asset:                 "wrong-asset.gz",
		AssetSHA256:           strings.Repeat("a", 64),
		AssetCompressedSHA256: strings.Repeat("a", 64),
		BinarySHA256:          binaryHash,
		Source:                ManifestSourceOfficial,
		InstalledAt:           "2026-01-01T00:00:00Z",
	}
	if err := WriteManifest(binaryPath, mismatched); err != nil {
		t.Fatalf("写入清单失败: %v", err)
	}

	err := VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, false)
	if !errors.Is(err, ErrInstalledVersionMismatch) {
		t.Fatalf("期望 ErrInstalledVersionMismatch，得到: %v", err)
	}
}

// TestVerifyInstalledRejectsEmptyLock 核实：锁缺可信摘要时 fail-closed
// （压缩资产摘要与解压产物摘要任一为空都拒绝）。
func TestVerifyInstalledRejectsEmptyLock(t *testing.T) {
	dir := t.TempDir()
	lock := DefaultLock()

	binaryPath, binaryHash := writeTestBinary(t, dir, "mihomo", "#!/bin/sh\necho test\n")

	// 构造一个两个摘要都为空的锁（正式锁已填摘要，这里显式清空以覆盖"未锁定"状态）。
	emptyLock := Lock{Version: lock.Version, Assets: lock.Assets}
	for i := range emptyLock.Assets {
		emptyLock.Assets[i].SHA256 = ""
		emptyLock.Assets[i].BinarySHA256 = ""
	}

	asset, _ := emptyLock.Asset(runtime.GOOS, runtime.GOARCH)
	manifest := InstallManifest{
		Version:               emptyLock.Version,
		GOOS:                  runtime.GOOS,
		GOARCH:                runtime.GOARCH,
		Asset:                 asset.Name,
		AssetSHA256:           asset.SHA256, // 空
		AssetCompressedSHA256: asset.SHA256,
		BinarySHA256:          binaryHash,
		Source:                ManifestSourceOfficial,
		InstalledAt:           "2026-01-01T00:00:00Z",
	}
	if err := WriteManifest(binaryPath, manifest); err != nil {
		t.Fatalf("写入清单失败: %v", err)
	}

	err := VerifyInstalled(binaryPath, emptyLock, runtime.GOOS, runtime.GOARCH, false)
	if !errors.Is(err, ErrChecksumUnset) {
		t.Fatalf("期望 ErrChecksumUnset（fail-closed），得到: %v", err)
	}
}

// TestVerifyInstalledRejectsProductHashUnsetLock 核实：压缩摘要已填但产物摘要
// 为空时官方来源仍然 fail-closed——不接受"只锁压缩包不锁产物"的半锁定状态。
func TestVerifyInstalledRejectsProductHashUnsetLock(t *testing.T) {
	dir := t.TempDir()
	lock := lockedTestLock()
	for i := range lock.Assets {
		lock.Assets[i].BinarySHA256 = "" // 只留压缩资产摘要
	}
	asset, err := lock.Asset(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		t.Skipf("当前平台无锁定资产: %v", err)
	}

	binaryPath, binaryHash := writeTestBinary(t, dir, "mihomo", "#!/bin/sh\necho test\n")

	manifest := InstallManifest{
		Version:               lock.Version,
		GOOS:                  runtime.GOOS,
		GOARCH:                runtime.GOARCH,
		Asset:                 asset.Name,
		AssetSHA256:           asset.SHA256,
		AssetCompressedSHA256: asset.SHA256,
		BinarySHA256:          binaryHash,
		Source:                ManifestSourceOfficial,
		OfficialURL:           lock.URL(asset),
		InstalledAt:           "2026-01-01T00:00:00Z",
	}
	if err := WriteManifest(binaryPath, manifest); err != nil {
		t.Fatalf("写入清单失败: %v", err)
	}

	err = VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, false)
	if !errors.Is(err, ErrChecksumUnset) {
		t.Fatalf("产物摘要未锁定时必须 fail-closed，得到: %v", err)
	}
}

// TestWriteAndVerifyFixtureRoundtrip 核实：夹具写入后能通过校验（往返一致）。
func TestWriteAndVerifyFixtureRoundtrip(t *testing.T) {
	dir := t.TempDir()
	lock := DefaultLock()

	binaryPath, _ := writeTestBinary(t, dir, "fake-mihomo", "#!/bin/sh\necho roundtrip\n")
	if err := WriteFixtureManifest(binaryPath, lock, runtime.GOOS, runtime.GOARCH); err != nil {
		t.Fatalf("写入夹具清单失败: %v", err)
	}

	// 校验清单内容。
	raw, err := os.ReadFile(ManifestPath(binaryPath))
	if err != nil {
		t.Fatalf("读取清单失败: %v", err)
	}
	var manifest InstallManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("解析清单失败: %v", err)
	}
	if manifest.Source != ManifestSourceFixture {
		t.Fatalf("期望 source=test-fixture，得到 %q", manifest.Source)
	}
	// 夹具清单的压缩摘要如实抄录锁；这里只断言 source 与产物摘要的往返一致性。

	if err := VerifyInstalled(binaryPath, lock, runtime.GOOS, runtime.GOARCH, true); err != nil {
		t.Fatalf("夹具往返校验应通过: %v", err)
	}
}
