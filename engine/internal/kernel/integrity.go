package kernel

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// 已安装内核的校验清单。
//
// 为什么需要它：`os.Stat(binary)` 成功只能证明"有个文件"，既不能证明它就是
// 版本锁里那个内核，也不能证明它没被替换/截断。生产里 IPCHECK_MIHOMO_BINARY
// 指向任意可执行文件都会被当成内核直接启动，是真实的安全缺口。
//
// **清单只是安装记录，不是真实性依据。** 清单与二进制同处可写目录，可以被一起
// 伪造：攻击者可以复制锁里所有公开字段（版本/平台/资产名/摘要/URL/来源），再把
// 清单里的二进制摘要填成伪造文件的真实摘要。因此官方来源校验的期望值只来自
// **可信版本锁**（Asset.BinarySHA256，编译进程序、不随安装目录被改写）：
//   - 安装时：InstallArchive 用锁的压缩资产摘要验证下载内容，再用锁的产物摘要
//     验证解压字节——落盘文件被证明是「锁已验证压缩资产」的确定性解压产物；
//   - 校验时：VerifyInstalled 直接比对文件 SHA256 与锁内产物摘要，从不读清单
//     里的自述摘要做信任决策。
//
// 清单保留的价值是防呆：记录必须如实反映锁（URL/压缩摘要/产物摘要字段与锁
// 一致），否则视为陈旧/错配安装一并拒绝。任何一步不过就拒绝使用，不降级、
// 不"先跑起来再说"。
const manifestSuffix = ".manifest.json"

const (
	// ManifestSourceOfficial 表示由 FetchAndInstall 从官方资产下载校验后安装。
	ManifestSourceOfficial = "official-release"
	// ManifestSourceFixture 表示本地确定性夹具；只有显式测试模式才允许。
	ManifestSourceFixture = "test-fixture"
)

var (
	// ErrManifestMissing 表示已安装内核没有附带来源/完整性清单。
	ErrManifestMissing = errors.New("kernel: 已安装内核缺少安装清单，无法验证版本与完整性")
	// ErrInstalledBinaryCorrupt 表示已安装文件的摘要与可信根（夹具记录）不符。
	ErrInstalledBinaryCorrupt = errors.New("kernel: 已安装内核的文件摘要与清单不符")
	// ErrBinaryNotLocked 表示已安装文件的摘要与**可信版本锁内产物摘要**不一致。
	// 这是官方来源校验的最终裁决：期望值只来自锁，可修改的 manifest 从不作为
	// 二进制真实性根——清单里写什么摘要都不能让伪造文件通过。
	ErrBinaryNotLocked = errors.New("kernel: 已安装内核摘要与可信版本锁不一致，拒绝使用")
	// ErrInstalledVersionMismatch 表示清单与当前版本锁不一致。
	ErrInstalledVersionMismatch = errors.New("kernel: 已安装内核与当前版本锁不一致")
	// ErrFixtureNotAllowed 表示非显式测试模式使用了夹具/测试注入。
	ErrFixtureNotAllowed = errors.New("kernel: 测试夹具内核仅在显式测试模式允许使用")
)

// InstallManifest 记录一次安装的来源与完整性，落盘权限 0600。
//
// **所有字段都只是安装记录，不是真实性依据**（见文件头注释）：官方来源的
// 二进制真实性由锁内 Asset.BinarySHA256 裁决；AssetCompressedSHA256 /
// BinarySHA256 在清单里只做"记录如实反映锁"的一致性防呆，不能让伪造文件通过。
type InstallManifest struct {
	Version               string `json:"version"`
	GOOS                  string `json:"goos"`
	GOARCH                string `json:"goarch"`
	Asset                 string `json:"asset"`
	AssetSHA256           string `json:"assetSha256"`
	AssetCompressedSHA256 string `json:"assetCompressedSha256"`
	BinarySHA256          string `json:"binarySha256"`
	Source                string `json:"source"`
	OfficialURL           string `json:"officialUrl,omitempty"`
	InstalledAt           string `json:"installedAt"`
}

// ManifestPath 返回某个内核二进制对应的清单路径。
func ManifestPath(binaryPath string) string { return binaryPath + manifestSuffix }

// WriteManifest 以 0600 原子写入安装清单。临时文件用唯一名：安装协调
// （ensure.go）已把同路径安装串行化，但清单落盘与任何并发读者/其他写者
// 之间不再共享固定中间名，避免互踩导致 rename 失败（Task 161 红测实锤过）。
func WriteManifest(binaryPath string, manifest InstallManifest) error {
	payload, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("kernel: 序列化安装清单失败: %w", err)
	}
	target := ManifestPath(binaryPath)
	tmp, err := os.CreateTemp(filepath.Dir(target), filepath.Base(target)+".tmp-*")
	if err != nil {
		return fmt.Errorf("kernel: 创建安装清单临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName) // rename 成功后空操作；失败/panic 时清理残留
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("kernel: 设置安装清单权限失败: %w", err)
	}
	if _, err := tmp.Write(append(payload, '\n')); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("kernel: 写入安装清单失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("kernel: 关闭安装清单临时文件失败: %w", err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("kernel: 落盘安装清单失败: %w", err)
	}
	return nil
}

// WriteOfficialManifest 在 FetchAndInstall 成功后记录官方来源与安装产物摘要。
// 两个摘要字段都如实抄录**锁值**（安装时 InstallArchive 已验证文件与锁一致），
// 它们是记录而非信任根。
func WriteOfficialManifest(dest string, lock Lock, asset Asset, goos, goarch string) error {
	return WriteManifest(dest, InstallManifest{
		Version:               lock.Version,
		GOOS:                  goos,
		GOARCH:                goarch,
		Asset:                 asset.Name,
		AssetSHA256:           asset.SHA256,
		AssetCompressedSHA256: asset.SHA256,       // 记录：压缩资产摘要来自锁
		BinarySHA256:          asset.BinarySHA256, // 记录：产物摘要来自锁，非自算
		Source:                ManifestSourceOfficial,
		OfficialURL:           lock.URL(asset),
		InstalledAt:           time.Now().UTC().Format(time.RFC3339),
	})
}

// WriteFixtureManifest 给本地确定性夹具写清单，供显式测试模式使用。
//
// 夹具同样要校验文件摘要，只是不要求官方 sha256（它本来就没有）。
// 生产入口的 AllowTestFixture 为 false 时，这类清单会被直接拒绝。
func WriteFixtureManifest(binaryPath string, lock Lock, goos, goarch string) error {
	asset, err := lock.Asset(goos, goarch)
	if err != nil {
		return err
	}
	installed, err := os.ReadFile(binaryPath)
	if err != nil {
		return fmt.Errorf("kernel: 读取夹具内核失败: %w", err)
	}
	return WriteManifest(binaryPath, InstallManifest{
		Version:               lock.Version,
		GOOS:                  goos,
		GOARCH:                goarch,
		Asset:                 asset.Name,
		AssetSHA256:           asset.SHA256,
		AssetCompressedSHA256: asset.SHA256,
		BinarySHA256:          Digest(installed),
		Source:                ManifestSourceFixture,
		InstalledAt:           time.Now().UTC().Format(time.RFC3339),
	})
}

// verificationKey 是「这次校验面对的到底是什么」的指纹。
//
// 缓存只能整份复用结论：文件、清单、锁身份任何一项变了都必须重新校验。
// 只按路径缓存是错的——同一个路径可能被换成别的版本、别的资产。
type verificationKey struct {
	path           string
	size           int64
	modTimeNano    int64
	manifestSize   int64
	manifestMTime  int64
	lockVersion    string
	lockURL        string
	goos           string
	goarch         string
	assetName      string
	assetSHA256    string
	assetBinarySHA string
	allowFixture   bool
}

// installedVerification 保存最近一次校验的结论（成功与失败都记）。
//
// 为什么是一条而不是 map：一个引擎进程只用一个内核路径（设置页的内核路径在
// 启动时装配），单条缓存天然有界，不会因为历史路径堆积而泄漏内存。
var installedVerification struct {
	mu    sync.Mutex
	valid bool
	key   verificationKey
	err   error
}

// verifyHashCalls 记录真正读取并哈希内核文件的次数（缓存命中不增加）。
// 生产只作为诊断计数，测试用它证明「不再按节点重复读取/哈希」。
var verifyHashCalls atomic.Int64

// InvalidateVerificationCache 丢弃已缓存的校验结论。安装/替换内核后调用，
// 让下一次校验必定重新读文件，不依赖 mtime 是否恰好变化。
func InvalidateVerificationCache() {
	installedVerification.mu.Lock()
	defer installedVerification.mu.Unlock()
	installedVerification.valid = false
	installedVerification.key = verificationKey{}
	installedVerification.err = nil
}

// verificationKeyFor 计算校验指纹。拿不到文件/资产信息时返回 ok=false，
// 交给未缓存路径报出准确错误（例如「内核文件不存在」），不让缓存吞掉原因。
func verificationKeyFor(binaryPath string, lock Lock, goos, goarch string, allowFixture bool) (verificationKey, bool) {
	info, err := os.Stat(binaryPath)
	if err != nil {
		return verificationKey{}, false
	}
	asset, err := lock.Asset(goos, goarch)
	if err != nil {
		return verificationKey{}, false
	}
	key := verificationKey{
		path:           binaryPath,
		size:           info.Size(),
		modTimeNano:    info.ModTime().UnixNano(),
		lockVersion:    lock.Version,
		lockURL:        lock.URL(asset),
		goos:           goos,
		goarch:         goarch,
		assetName:      asset.Name,
		assetSHA256:    asset.SHA256,
		assetBinarySHA: asset.BinarySHA256,
		allowFixture:   allowFixture,
	}
	if manifest, err := os.Stat(ManifestPath(binaryPath)); err == nil {
		key.manifestSize = manifest.Size()
		key.manifestMTime = manifest.ModTime().UnixNano()
	}
	return key, true
}

// VerifyInstalled 校验一个已存在的内核文件能否被安全地当作本版本锁定的内核使用。
//
// 每个节点起 listener 都会问一次（OpenNode → EnsureBinary → 这里），而校验要
// 读整个二进制再算 SHA256。结论按资产身份缓存后，一次任务里 N 个节点只读一次；
// 文件、清单或锁身份任何一项变化都会让缓存失效并重新校验。
//
// 可信根按来源分流：
//   - official-release：**只认锁**。文件 SHA256 必须等于锁内 Asset.BinarySHA256；
//     清单里的自述摘要从不参与信任决策（清单与二进制可被一起伪造）。锁缺压缩
//     资产摘要或产物摘要时 fail-closed（ErrChecksumUnset），不猜测、不放行。
//   - test-fixture：仅显式测试模式（allowFixture）允许；信任根是测试模式开关
//     加清单记录自洽，生产入口一律拒绝。
//
// 清单本身仍必须存在且公开字段与锁一致：这是防呆（陈旧/错配安装直接拒绝），
// 不是真实性证明。
func VerifyInstalled(binaryPath string, lock Lock, goos, goarch string, allowFixture bool) error {
	key, cacheable := verificationKeyFor(binaryPath, lock, goos, goarch, allowFixture)
	// 整段校验串行化：同一份资产的并发首校验只读一次文件，其余直接命中缓存。
	// 命中判断与写回共用同一临界区，避免两把锁之间留下「重复哈希」的窗口。
	installedVerification.mu.Lock()
	defer installedVerification.mu.Unlock()
	if cacheable && installedVerification.valid && installedVerification.key == key {
		return installedVerification.err
	}
	err := verifyInstalledUncached(binaryPath, lock, goos, goarch, allowFixture)
	if cacheable {
		installedVerification.valid = true
		installedVerification.key = key
		installedVerification.err = err
	}
	return err
}

// verifyInstalledUncached 是真正的校验实现：不读也不写缓存。
func verifyInstalledUncached(binaryPath string, lock Lock, goos, goarch string, allowFixture bool) error {
	info, err := os.Stat(binaryPath)
	if err != nil {
		return fmt.Errorf("kernel: 读取已安装内核信息失败: %w", err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("kernel: 已安装内核不是非空普通文件")
	}
	// Windows 不使用 Unix 执行位；启动权限由系统 ACL 检查。
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		return errors.New("kernel: 已安装内核没有可执行权限")
	}

	asset, err := lock.Asset(goos, goarch)
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(ManifestPath(binaryPath))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrManifestMissing, err)
	}
	var manifest InstallManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return fmt.Errorf("kernel: 安装清单无法解析: %w", err)
	}
	if manifest.Version != lock.Version || manifest.GOOS != goos || manifest.GOARCH != goarch ||
		manifest.Asset != asset.Name || manifest.AssetSHA256 != asset.SHA256 {
		return fmt.Errorf("%w: 清单 %s/%s/%s 与锁 %s/%s/%s 不一致",
			ErrInstalledVersionMismatch, manifest.Version, manifest.GOOS, manifest.Asset,
			lock.Version, goos, asset.Name)
	}

	verifyHashCalls.Add(1)
	installed, err := os.ReadFile(binaryPath)
	if err != nil {
		return fmt.Errorf("kernel: 读取已安装内核失败: %w", err)
	}
	// 一次算完：两个分支与错误信息都用同一个摘要值，不重复哈希几十 MB 的文件。
	actualDigest := Digest(installed)

	var expectedBinarySHA256 string
	switch manifest.Source {
	case ManifestSourceOfficial:
		// 锁里缺任一可信摘要就 fail-closed：官方来源也不可信。
		if !validSHA256(asset.SHA256) || !validSHA256(asset.BinarySHA256) {
			return ErrChecksumUnset
		}
		// ① 信任根：文件摘要必须等于锁内产物摘要。整个判断只读锁，
		// 不读清单里的 BinarySHA256/AssetCompressedSHA256 自述值——
		// 攻击者把伪造文件的真实摘要写进清单、公开字段全抄锁，也过不了这里。
		expectedBinarySHA256 = asset.BinarySHA256
		if !strings.EqualFold(actualDigest, expectedBinarySHA256) {
			return fmt.Errorf("%w: 文件摘要 %s 与锁内产物摘要 %s 不一致",
				ErrBinaryNotLocked, actualDigest, strings.ToLower(expectedBinarySHA256))
		}
		// ② 记录防呆（不是信任根）：清单必须如实反映锁，否则视为陈旧/错配安装。
		if manifest.OfficialURL != lock.URL(asset) {
			return fmt.Errorf("%w: 清单记录的下载地址不是当前锁定的官方地址", ErrInstalledVersionMismatch)
		}
		if !strings.EqualFold(manifest.AssetCompressedSHA256, asset.SHA256) {
			return fmt.Errorf("%w: 清单的压缩资产摘要记录与锁不一致", ErrInstalledVersionMismatch)
		}
		if !strings.EqualFold(manifest.BinarySHA256, asset.BinarySHA256) {
			return fmt.Errorf("%w: 清单的产物摘要记录与锁不一致", ErrInstalledVersionMismatch)
		}
	case ManifestSourceFixture:
		if !allowFixture {
			return ErrFixtureNotAllowed
		}
		// 夹具没有官方产物摘要可绑；信任根是显式测试模式 + 记录自洽。
		if !validSHA256(manifest.BinarySHA256) {
			return fmt.Errorf("%w: 清单里的文件摘要不是 64 位十六进制", ErrManifestMissing)
		}
		expectedBinarySHA256 = manifest.BinarySHA256
		if !strings.EqualFold(actualDigest, expectedBinarySHA256) {
			return ErrInstalledBinaryCorrupt
		}
	default:
		return fmt.Errorf("%w: 未知安装来源 %q", ErrManifestMissing, manifest.Source)
	}
	return nil
}
