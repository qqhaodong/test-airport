// Package kernel 管理 mihomo 内核：版本锁与下载校验、回环端口池、子进程生命周期。
//
// 三条硬约束（对应 M2 验收）：
//  1. 只认锁文件里的版本与 sha256。校验不通过一律不装、不跑，绝不"先跑起来再说"。
//  2. 端口只从回环动态分配；不改系统代理、不碰现有客户端，只把节点暴露在本机 listener 上。
//  3. 退出走 SIGTERM → 宽限 → SIGKILL 进程组；父进程消失后不留孤儿。
package kernel

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"ipcheck/engine/internal/platform"
)

// Version 是当前锁定的 mihomo 版本。升级必须同时更新 Assets 里的官方 sha256。
const Version = "1.19.14"

// OfficialBase 是官方发布地址前缀（MetaCubeX/mihomo）。
const OfficialBase = "https://github.com/MetaCubeX/mihomo/releases/download"

// maxDownloadBytes 是内核压缩包上限，防止误指向大文件把磁盘写满。
const maxDownloadBytes = 64 << 20

var (
	// ErrAssetNotFound 表示当前平台没有锁定的资产。
	ErrAssetNotFound = errors.New("kernel: 当前平台没有锁定的 mihomo 资产")
	// ErrChecksumUnset 表示锁文件里没有官方 sha256：属于"未完成锁定"，必须拒绝下载。
	ErrChecksumUnset = errors.New("kernel: 锁文件缺少官方 sha256，拒绝安装未校验的内核")
	// ErrChecksumMismatch 表示下载内容的摘要与锁定值不一致。
	ErrChecksumMismatch = errors.New("kernel: 内核摘要校验失败")
	// ErrNonOfficialBaseURL 表示生产版本锁被指向非官方下载前缀。
	// 生产路径只允许官方发布地址；自定义前缀只是测试/取证的注入点。
	ErrNonOfficialBaseURL = errors.New("kernel: 生产版本锁不允许自定义下载地址")
	// ErrNoPort 表示端口池连续分配失败。
	ErrNoPort = errors.New("kernel: 无法分配到可用回环端口")
	// ErrNotGzip 表示资产声明为 .gz 但内容不是 gzip。
	ErrNotGzip = errors.New("kernel: 资产声明为 .gz，但下载内容不是 gzip")
)

// Asset 是一个平台的内核资产。
//
// SHA256 是压缩资产的官方平台摘要；BinarySHA256 是**解压后产物**的可复算摘要
// （由同一官方归档确定性解压得出，不冒充发布方单独发布的校验文件）。
// 两者都必须来自可信版本锁（编译进程序、不随安装目录被改写），留空表示尚未锁定。
// 留空时刻意让安装/校验失败——宁可报"未锁定"，也不接受一个只校验了 HTTP 状态码
// 就执行的内核，更不接受"下载后自算摘要填进锁里"这种对压缩包本身的自我背书。
type Asset struct {
	GOOS   string `json:"goos"`
	GOARCH string `json:"goarch"`
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	// BinarySHA256 是解压产物（真正落盘执行的文件）的可信摘要。
	// 校验已安装文件时只与它比对：可修改的安装清单从不作为真实性依据。
	BinarySHA256 string `json:"binarySha256"`
}

// Lock 是版本锁：一个版本 + 各平台资产。
type Lock struct {
	Version string  `json:"version"`
	Assets  []Asset `json:"assets"`
	// BaseURL 是下载前缀，默认官方地址；测试用本地桩时替换。
	BaseURL string `json:"baseUrl,omitempty"`
}

// DefaultLock 返回内置的正式版本锁：版本固定 v1.19.14，三个平台资产的
// **压缩资产摘要**与**解压产物摘要**都已锁定，空摘要会在 Validate / 生产启动
// 闸门 / 构建闸门处失败。
//
// 信任根与可复核性：
//   - SHA256 来自官方 release 资产页（GitHub 在资产上传时计算的平台 digest），
//     并已用下载件复算逐字核对；归档证据见
//     docs/evidence/m2/mihomo-v1.19.14-official.json。
//   - BinarySHA256 是同一份官方归档经确定性 gzip 解压后的产物摘要，可由任何人
//     用同一归档复算；实测记录（大小、摘要、`mihomo -v` 输出）见
//     docs/evidence/m2/mihomo-v1.19.14-lock-verification.json。
//   - TestDefaultLockMatchesOfficialReleaseEvidence 把锁与上述两份证据逐项比对；
//     TestOfficialKernelAssetsMatchProductionLock 用真实归档走完整生产安装链路。
//
// 资产名里的 "v" 不能省：官方 release 的 tag 是 v1.19.14，资产名同样带 v
// （mihomo-darwin-arm64-v1.19.14.gz）。URL() 拼出的目录是 /v%s/，资产名也必须是
// 官方真实文件名，否则会指向一个 404 的地址。
func DefaultLock() Lock {
	return Lock{
		Version: Version,
		Assets: []Asset{
			{
				GOOS: "windows", GOARCH: "amd64",
				Name:         fmt.Sprintf("mihomo-windows-amd64-v%s.zip", Version),
				SHA256:       "f90193f8cd47c11ba23c3d4d09f79e287575a8df1c48bf380623c480b1d8c567",
				BinarySHA256: "a89a46f37d844e479bbb9f9ac332564b8bdd4a080e980b6f6b6660f83e6291b9",
			},
			{
				GOOS:   "darwin",
				GOARCH: "arm64",
				Name:   fmt.Sprintf("mihomo-darwin-arm64-v%s.gz", Version),
				// 10880733 字节；解压产物 29693234 字节（Mach-O arm64）。
				SHA256:       "5cfff7d4a41edc9b7eabaf9a5e26976626bafef78e77c76034dbbca6489cfd34",
				BinarySHA256: "90821fc0f2bd52afe6a99e080a5e84b2f9a39d9a55197dcee9de4f01e37ead8b",
			},
			{
				GOOS:   "darwin",
				GOARCH: "amd64",
				Name:   fmt.Sprintf("mihomo-darwin-amd64-v%s.gz", Version),
				// 11848193 字节；解压产物 32445152 字节（Mach-O x86_64）。
				SHA256:       "c92c230c4d7371058dac8fd4e756e9d151ae209bc7d8231e4713b535c9535fce",
				BinarySHA256: "5956dbbc334bb0f4f5a3bca090db82ba0cdc96a5f2cac5a8030efe2ef00c5f06",
			},
			{
				GOOS:   "linux",
				GOARCH: "amd64",
				Name:   fmt.Sprintf("mihomo-linux-amd64-v%s.gz", Version),
				// 12401011 字节；解压产物 33833108 字节（ELF x86-64）。
				SHA256:       "54219a6f20e9d4e47378be6e33a66ce52cb450f58ee572d02bde7dcfd9679944",
				BinarySHA256: "2cb9b28933e89113b376dbd83772ad78583be908f21c95d901ede306e0f70811",
			},
		},
	}
}

// Asset 取当前平台的资产。
func (l Lock) Asset(goos, goarch string) (Asset, error) {
	for _, asset := range l.Assets {
		if asset.GOOS == goos && asset.GOARCH == goarch {
			return asset, nil
		}
	}
	return Asset{}, fmt.Errorf("%w: %s/%s", ErrAssetNotFound, goos, goarch)
}

// URL 拼出官方下载地址。
func (l Lock) URL(asset Asset) string {
	base := strings.TrimRight(l.BaseURL, "/")
	if base == "" {
		base = OfficialBase
	}
	return fmt.Sprintf("%s/v%s/%s", base, l.Version, asset.Name)
}

// Validate 检查锁本身是否可用于安装：版本非空、平台标识不重复、资产名非空、
// 压缩资产与解压产物的 sha256 都是 64 位十六进制。任一摘要为空都拒绝
// （fail-closed）。
func (l Lock) Validate() error {
	if strings.TrimSpace(l.Version) == "" {
		return errors.New("kernel: 锁缺少版本号")
	}
	if len(l.Assets) == 0 {
		return errors.New("kernel: 锁没有任何平台资产")
	}
	seen := make(map[string]struct{}, len(l.Assets))
	for _, asset := range l.Assets {
		if strings.TrimSpace(asset.GOOS) == "" || strings.TrimSpace(asset.GOARCH) == "" {
			return errors.New("kernel: 锁里存在缺少平台标识的资产")
		}
		key := asset.GOOS + "/" + asset.GOARCH
		if _, duplicate := seen[key]; duplicate {
			return fmt.Errorf("kernel: 锁里重复登记了平台 %s", key)
		}
		seen[key] = struct{}{}
		if strings.TrimSpace(asset.Name) == "" {
			return fmt.Errorf("kernel: %s/%s 缺少资产名", asset.GOOS, asset.GOARCH)
		}
		if !validSHA256(asset.SHA256) {
			return fmt.Errorf("%w: %s/%s", ErrChecksumUnset, asset.GOOS, asset.GOARCH)
		}
		if !validSHA256(asset.BinarySHA256) {
			return fmt.Errorf("%w: %s/%s 解压产物摘要", ErrChecksumUnset, asset.GOOS, asset.GOARCH)
		}
	}
	return nil
}

// ValidateProduction 是正式安装路径的闸门：锁必须完整（版本 + 资产名 + 双摘要），
// 且不得把下载前缀指向官方地址之外。生产启动与构建都必须先过这道闸门。
func (l Lock) ValidateProduction() error {
	if err := l.Validate(); err != nil {
		return err
	}
	if base := strings.TrimRight(strings.TrimSpace(l.BaseURL), "/"); base != "" && base != OfficialBase {
		return fmt.Errorf("%w: %s", ErrNonOfficialBaseURL, l.BaseURL)
	}
	return nil
}

// ValidateProductionFor 在 ValidateProduction 之上确认**当前平台**有锁定资产：
// 避免出现"能构建、启动后却没有内核"的发布包。未登记平台一律拒绝启动。
func (l Lock) ValidateProductionFor(goos, goarch string) error {
	if err := l.ValidateProduction(); err != nil {
		return err
	}
	if _, err := l.Asset(goos, goarch); err != nil {
		return err
	}
	return nil
}

func validSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

// Digest 计算内容摘要。
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Verify 比较内容摘要与期望值（大小写不敏感）。
func Verify(data []byte, want string) error {
	if !validSHA256(want) {
		return ErrChecksumUnset
	}
	if !strings.EqualFold(Digest(data), want) {
		return fmt.Errorf("%w: 实际 %s，期望 %s", ErrChecksumMismatch, Digest(data), strings.ToLower(want))
	}
	return nil
}

// maxInstalledBytes 是解压后可执行文件的上限。压缩包再小，解压后也可能撑爆磁盘
// （zip bomb），所以解压必须有界，而不是「解完再说」。
const maxInstalledBytes = 128 << 20

// Install 先校验再落盘：校验失败时不产生目标文件，避免"半装"状态被人误用。
func Install(dest string, data []byte, want string) error {
	if err := Verify(data, want); err != nil {
		return err
	}
	return writeExecutable(dest, data)
}

// InstallArchive 安装**下载到的原始资产**：官方发布的是 .gz 压缩包，
// 摘要对的是压缩包本身，落盘的必须是解压后的可执行文件。
//
// 顺序不能变，且两段都以可信版本锁为根，缺一不可：
//  1. 先按锁里的压缩资产摘要（wantArchive）校验下载内容；
//  2. 再有界解压，用锁里的解压产物摘要（wantProduct）校验解压字节；
//  3. 都通过才落盘。
//
// 第 2 步就是「与可信压缩包内容绑定」：落盘文件被证明是锁已验证压缩资产的
// 确定性解压产物，且与锁内产物摘要一致。任何一个摘要留空都 fail-closed——
// 不猜测、不下载后自算填充。
func InstallArchive(dest string, archive []byte, wantArchive, wantProduct string) error {
	if !validSHA256(wantArchive) || !validSHA256(wantProduct) {
		return ErrChecksumUnset
	}
	if err := Verify(archive, wantArchive); err != nil {
		return err
	}
	payload := archive
	if IsGzip(archive) {
		expanded, err := DecompressGzip(archive, maxInstalledBytes)
		if err != nil {
			return err
		}
		payload = expanded
	} else if len(archive) >= 4 && bytes.Equal(archive[:4], []byte{'P', 'K', 3, 4}) {
		expanded, err := decompressZipExecutable(archive, maxInstalledBytes)
		if err != nil {
			return err
		}
		payload = expanded
	} else if strings.HasSuffix(dest, ".gz") {
		// 资产名声明了 .gz 但内容不是 gzip：宁可失败，也不把压缩包当可执行文件装上去。
		return ErrNotGzip
	}
	if len(payload) == 0 {
		return errors.New("kernel: 内核内容为空")
	}
	// 信任链第二段：解压产物必须与锁内产物摘要一致。
	if err := Verify(payload, wantProduct); err != nil {
		return fmt.Errorf("kernel: 解压产物与可信锁的产物摘要不一致: %w", err)
	}
	return writeExecutable(dest, payload)
}

// Read only a single executable into memory; no archive path is ever extracted.
func decompressZipExecutable(data []byte, limit int64) ([]byte, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("kernel: ZIP 无法解压: %w", err)
	}
	if len(archive.File) != 1 || archive.File[0].FileInfo().IsDir() || !strings.HasSuffix(strings.ToLower(archive.File[0].Name), ".exe") {
		return nil, errors.New("kernel: ZIP 必须只包含一个可执行文件")
	}
	reader, err := archive.File[0].Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	payload, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(payload)) > limit {
		return nil, fmt.Errorf("kernel: 解压后超过 %d 字节上限", limit)
	}
	return payload, nil
}

func writeExecutable(dest string, payload []byte) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return fmt.Errorf("kernel: 创建安装目录失败: %w", err)
	}
	// Task 161：临时文件用唯一名（而不是固定 dest+".tmp"）。协调层已把同一
	// 路径/资产的安装串行化，但不同进程或不同资产写同目录时仍可能互相踩踏
	// 固定名；唯一名 + rename 让每次安装的中间态互不可见，失败时只清理自己。
	tmp, err := os.CreateTemp(filepath.Dir(dest), filepath.Base(dest)+".tmp-*")
	if err != nil {
		return fmt.Errorf("kernel: 创建内核临时文件失败: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName) // rename 成功后此调用空操作；失败/panic 时清理残留
	}()
	if err := tmp.Chmod(0o700); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("kernel: 设置内核权限失败: %w", err)
	}
	if _, err := tmp.Write(payload); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("kernel: 写入内核失败: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("kernel: 关闭内核临时文件失败: %w", err)
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return fmt.Errorf("kernel: 落盘内核失败: %w", err)
	}
	// 新二进制已就位：丢弃旧的校验结论，下一次 EnsureBinary 必定重新读文件。
	// 不依赖 mtime 是否恰好变化——换内核是明确事件，不该赌时间戳。
	InvalidateVerificationCache()
	return nil
}

// IsGzip 判断内容是否为 gzip（官方资产就是 .gz）。
func IsGzip(data []byte) bool {
	return len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b
}

// DecompressGzip 有界解压：超过 limit 立即失败，不会无限写内存。
func DecompressGzip(data []byte, limit int64) ([]byte, error) {
	reader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("kernel: 内核压缩包无法解压: %w", err)
	}
	defer func() { _ = reader.Close() }()
	// 多读 1 字节用于判断是否超限
	out, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, fmt.Errorf("kernel: 解压内核失败: %w", err)
	}
	if int64(len(out)) > limit {
		return nil, fmt.Errorf("kernel: 解压后超过 %d 字节上限", limit)
	}
	return out, nil
}

// FetchAndInstall 从官方地址下载并安装；任何一步不满足都返回错误，不降级。
func FetchAndInstall(
	ctx context.Context,
	client *http.Client,
	lock Lock,
	goos, goarch, dest string,
) (Asset, error) {
	asset, err := lock.Asset(goos, goarch)
	if err != nil {
		return Asset{}, err
	}
	// 压缩资产摘要与解压产物摘要都必须已锁定，缺任一都拒绝下载（fail-closed）。
	if !validSHA256(asset.SHA256) || !validSHA256(asset.BinarySHA256) {
		return Asset{}, fmt.Errorf("%w: %s/%s", ErrChecksumUnset, goos, goarch)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, lock.URL(asset), nil)
	if err != nil {
		return Asset{}, fmt.Errorf("kernel: 构造下载请求失败: %w", err)
	}
	response, err := client.Do(request)
	if err != nil {
		return Asset{}, fmt.Errorf("kernel: 下载内核失败: %w", err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return Asset{}, fmt.Errorf("kernel: 官方下载返回 HTTP %d", response.StatusCode)
	}
	// 多读 1 字节用于判断是否超限
	payload, err := io.ReadAll(io.LimitReader(response.Body, maxDownloadBytes+1))
	if err != nil {
		return Asset{}, fmt.Errorf("kernel: 读取内核失败: %w", err)
	}
	if len(payload) > maxDownloadBytes {
		return Asset{}, fmt.Errorf("kernel: 内核超过 %d 字节上限", maxDownloadBytes)
	}
	// 官方资产是 .gz：先按锁校验压缩包摘要，再校验解压产物与锁内产物摘要一致，
	// 都通过才落盘——不能把压缩数据当可执行文件，也不能装上未经锁验证的产物。
	if err := InstallArchive(dest, payload, asset.SHA256, asset.BinarySHA256); err != nil {
		return Asset{}, err
	}
	// 装完立刻写清单：以后 EnsureBinary 遇到已存在文件时才有版本/来源/完整性可验。
	if err := WriteOfficialManifest(dest, lock, asset, goos, goarch); err != nil {
		return Asset{}, err
	}
	return asset, nil
}

// PortPool 只分配回环端口：绑 :0 拿到内核实际要用的端口再释放，交给内核去监听。
//
// 这不是"端口锁定"——持有一个已关闭的端口号仍有极小概率被抢占，所以调用方必须在
// 内核启动失败（bind 冲突）时换端口重试。这里只保证我们不会自己重复发同一个端口。
//
// 设置里的两个端口在这里被真正消费（v1 审查问题 5 指出此前只存不用）：
// 「测试实例端口」是第一枚端口的首选，「监听端口起始」之后按顺序顺延；
// 端口池在**每次任务开始时**重建，对应 PRD「修改运行参数会在下一次任务开始时生效」。
type PortPool struct {
	mu   sync.Mutex
	used map[int]struct{}
	// base 是端口池起点（设置 · 监听端口起始）；0 表示随机端口。
	base int
	// preferred 是「测试实例端口」：第一枚端口优先用它，之后从 base 顺延。
	preferred int
	// preferredTried 保证首选端口只试一次，占用后不再反复撞它。
	preferredTried bool
}

// portPoolSpan 是一个池从起点最多顺延多少个端口：
// 并发上限 32，留一倍余量给已经被别的进程占住的端口。
const portPoolSpan = 64

// NewPortPool 创建一个随机端口池（旧行为，供测试与小工具使用）。
func NewPortPool() *PortPool {
	return &PortPool{used: make(map[int]struct{})}
}

// NewPortPoolAt 按设置里的两个端口建池。
//
// 非法值（0、负数、越界）一律退回随机端口，而不是让整个检查起不来：
// 设置已经过校验，这里只做兜底，不让一个坏值把任务卡死。
func NewPortPoolAt(base, preferred int) *PortPool {
	pool := NewPortPool()
	if base >= 1024 && base <= 65535 {
		pool.base = base
	}
	if preferred >= 1024 && preferred <= 65535 {
		pool.preferred = preferred
	}
	return pool
}

// Base 返回端口池起点（0 表示随机），供日志与测试核对设置是否真的被消费。
func (p *PortPool) Base() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.base
}

// Acquire 分配一个未用过的回环端口。
func (p *PortPool) Acquire() (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.preferred > 0 && !p.preferredTried {
		p.preferredTried = true
		if _, taken := p.used[p.preferred]; !taken && bindable(p.preferred) {
			p.used[p.preferred] = struct{}{}
			return p.preferred, nil
		}
	}
	if p.base > 0 {
		for offset := 0; offset < portPoolSpan; offset++ {
			candidate := p.base + offset
			if candidate > 65535 {
				break
			}
			if _, taken := p.used[candidate]; taken {
				continue
			}
			if bindable(candidate) {
				p.used[candidate] = struct{}{}
				return candidate, nil
			}
		}
	}
	// 兜底：随机端口。池内端口全被占住时宁可换随机端口，也不让任务起不来。
	for attempt := 0; attempt < 8; attempt++ {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			continue
		}
		port := listener.Addr().(*net.TCPAddr).Port
		_ = listener.Close()
		if _, exists := p.used[port]; exists {
			continue
		}
		p.used[port] = struct{}{}
		return port, nil
	}
	return 0, ErrNoPort
}

// bindable 试绑一个具体端口：绑得上就立刻放掉，交给内核算「这一枚现在可用」。
func bindable(port int) bool {
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	_ = listener.Close()
	return true
}

// Release 归还端口。
func (p *PortPool) Release(port int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.used, port)
}

// InUse 返回当前已分配的端口数（测试与诊断用）。
func (p *PortPool) InUse() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.used)
}

// Process 是一份受管内核进程。
type Process struct {
	pid               int
	process           childProcess
	port              int
	done              chan struct{}
	err               error
	jobHandle         uintptr // Windows: 该进程的独立 Job Object 句柄；Unix: PID（用于 groupAlive）
	jobMu             sync.RWMutex
	jobOps            jobOperations
	parentWatchCancel context.CancelFunc

	// stdioCleanup boundedly drains and closes stdio pipes (Windows only)
	stdioCleanup func() error

	// 并发安全和幂等性：Stop 可能被多次/并发调用
	stopMu     sync.Mutex
	stopResult error // terminal result，首次 Stop 的结果
	stopped    bool  // 是否已停止（幂等标记）
}

// Start 启动内核进程；stdout/stderr 交给调用方接管（通常写日志文件）。
func Start(binary string, args, env []string, dir string, stdout, stderr io.Writer) (*Process, error) {
	return startKernelProcess(binary, args, env, dir, stdout, stderr, false)
}

func startKernelProcess(binary string, args, env []string, dir string, stdout, stderr io.Writer, ownsWorkDir bool) (*Process, error) {
	process, jobHandle, stdioCleanup, err := startPlatform(binary, args, env, dir, stdout, stderr, ownsWorkDir)
	if err != nil {
		return nil, fmt.Errorf("kernel: %w", err)
	}

	p := &Process{
		pid:          process.PID(),
		process:      process,
		jobHandle:    jobHandle,
		jobOps:       platformJobOperations{},
		done:         make(chan struct{}),
		stdioCleanup: stdioCleanup,
	}
	watchCtx, stopWatch := context.WithCancel(context.Background())
	p.parentWatchCancel = stopWatch
	_, guarded := process.(guardedChildProcess)

	// On Darwin the guardian's Wait includes termination of the whole group.
	go func() {
		p.err = process.Wait()
		close(p.done)
		if guarded {
			stopWatch()
		}
	}()

	// Keep parent monitoring until the entire Job/process group is empty. The root
	// Wait may finish while descendants remain alive.
	if !guarded {
		go func() {
			stopParentWatchAfterJobExit(watchCtx, p.done, func() (bool, error) {
				alive, err := p.groupAlive()
				return !alive, err
			}, stopWatch)
		}()
	}
	go platform.WatchParent(watchCtx, 2*time.Second, func(parentErr error) {
		if parentErr != nil {
			_, _ = fmt.Fprintf(os.Stderr, "kernel: parent monitor failed; stopping kernel tree: %v\n", parentErr)
		}
		for {
			if err := p.Stop(context.Background(), 500*time.Millisecond); err == nil {
				return
			} else {
				_, _ = fmt.Fprintf(os.Stderr, "kernel: Stop after parent monitor event (%v) failed; retrying: %v\n", parentErr, err)
			}
			time.Sleep(500 * time.Millisecond)
		}
	})

	return p, nil
}

func (p *Process) groupAlive() (bool, error) {
	p.jobMu.RLock()
	defer p.jobMu.RUnlock()
	return p.jobOps.GroupAlive(p.jobHandle)
}

func (p *Process) killGroup() error {
	p.jobMu.RLock()
	defer p.jobMu.RUnlock()
	return p.jobOps.KillGroup(p.jobHandle, p.process)
}

func (p *Process) waitJobExit(timeout time.Duration) error {
	p.jobMu.RLock()
	defer p.jobMu.RUnlock()
	return p.jobOps.WaitExit(p.jobHandle, timeout)
}

func (p *Process) closeJobHandle() error {
	p.jobMu.Lock()
	defer p.jobMu.Unlock()
	if p.jobHandle == 0 {
		return nil
	}
	if err := p.jobOps.Close(p.jobHandle); err != nil {
		return err
	}
	p.jobHandle = 0
	return nil
}

// PID 返回内核进程号。
func (p *Process) PID() int {
	return p.pid
}

// Alive 表示进程还没退出。
func (p *Process) Alive() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

// SetPort 记录内核实际监听的端口（就绪探测用）。
func (p *Process) SetPort(port int) { p.port = port }

// WaitReady 轮询回环端口直到可连通；进程提前退出或超时都返回错误。
func (p *Process) WaitReady(ctx context.Context, timeout time.Duration) error {
	if p.port <= 0 {
		return errors.New("kernel: 未设置监听端口")
	}
	deadline := time.Now().Add(timeout)
	dialer := net.Dialer{Timeout: 300 * time.Millisecond}
	for {
		if !p.Alive() {
			return fmt.Errorf("kernel: 内核在就绪前退出: %v", p.err)
		}
		conn, err := dialer.DialContext(ctx, "tcp", fmt.Sprintf("127.0.0.1:%d", p.port))
		if err == nil {
			_ = conn.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("kernel: 内核 %s 内未监听 127.0.0.1:%d", timeout, p.port)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// Stop 先礼后兵：SIGTERM → 宽限 → SIGKILL，作用对象是**整个进程组**。
//
// 三个容易漏掉的场景都在这里处理：
//   - 主进程已经退出但派生子进程还在：不能一进来就 `return nil`；
//   - 子进程忽略 SIGTERM：宽限期一到必须整组 SIGKILL；
//   - 主进程退出得比 Wait 早：仍然要向 `-pid` 发信号，因为组还在。
//
// Windows 上使用 Job Object 管理进程树；Unix 上使用进程组。
// 并发安全且幂等：多次/并发调用返回首次结果，不会重复操作或接触已关闭的句柄。
func (p *Process) Stop(ctx context.Context, grace time.Duration) error {
	p.stopMu.Lock()
	defer p.stopMu.Unlock()

	// 幂等：已成功停止过，返回首次结果
	if p.stopped {
		return p.stopResult
	}

	// 执行停止逻辑
	err := p.doStop(ctx, grace)

	// 只有成功停止才设置 stopped=true，失败时保留句柄和资源，允许后续重试
	if err == nil {
		p.stopped = true
		p.stopResult = nil
		if p.parentWatchCancel != nil {
			p.parentWatchCancel()
			p.parentWatchCancel = nil
		}
	}

	return err
}

// doStop 实际停止逻辑（已持有 stopMu）。
func (p *Process) doStop(ctx context.Context, grace time.Duration) error {
	if process, ok := p.process.(guardedChildProcess); ok {
		if err := process.stop(ctx, grace); err != nil {
			return err
		}
		// The guardian has finished. Wait for the outer waiter to publish p.err
		// and close p.done so Alive observes the exit when Stop returns.
		<-p.done
		return nil
	}
	pid := p.PID()
	if pid <= 0 {
		return nil
	}
	select {
	case <-p.done:
	default:
		if err := terminate(p.process); err != nil {
			return fmt.Errorf("kernel: terminate root process: %w", err)
		}
	}

	// 宽限期内轮询进程组是否还活着
	deadline := time.Now().Add(grace)
	for {
		alive, err := p.groupAlive()
		if err != nil {
			// 查询失败：不能假定进程已清理，返回错误
			return fmt.Errorf("kernel: 查询进程组状态失败: %w", err)
		}
		if !alive {
			break
		}
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			// 调用方不再等待，或宽限期已到：硬杀整组
			if err := p.killGroup(); err != nil {
				return fmt.Errorf("kernel: 终止进程组失败: %w", err)
			}
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Millisecond):
		}
	}

	// SIGKILL 之后进程组可能还需要一点时间被内核回收
	killDeadline := time.Now().Add(2 * time.Second)
	for {
		alive, err := p.groupAlive()
		if err != nil {
			return fmt.Errorf("kernel: SIGKILL 后查询进程组失败: %w", err)
		}
		if !alive {
			break
		}
		if !time.Now().Before(killDeadline) {
			// 超时仍有活动进程：不清理句柄，保留资源所有权
			return fmt.Errorf("kernel: 进程组 %d 在 SIGKILL 后仍有存活成员", pid)
		}
		if err := p.killGroup(); err != nil {
			return fmt.Errorf("kernel: 重复终止进程组失败: %w", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Windows: 等待 Job 中所有进程退出（轮询 ActiveProcesses）
	if err := p.waitJobExit(2 * time.Second); err != nil {
		// Job 未能在期限内清理：不清理句柄，保留资源所有权
		return fmt.Errorf("kernel: 等待 Job 清理失败: %w", err)
	}

	// 主进程的 Wait 必须收掉，否则留下僵尸
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
		// 主进程未回收：不清理句柄，保留资源所有权
		return errors.New("kernel: 内核主进程未能在 SIGKILL 后回收")
	}

	// 确认 Job 已清空且主进程已回收，安全释放内核句柄。
	var cleanupErr error

	// Windows: Bounded drain of stdio pipes after Job termination.
	// All process write ends are now closed, so copy goroutines should finish.
	// Stdio cleanup timeout is non-critical - Job and process are terminated,
	// pipes will drain eventually or be closed when parent exits.
	if p.stdioCleanup != nil {
		drainErr := p.stdioCleanup()
		if drainErr != nil {
			// Report non-critical error but don't fail Stop
			// Job/process handles will be released regardless
			_, _ = fmt.Fprintf(os.Stderr, "kernel: stdio cleanup failed (non-critical): %v\n", drainErr)
		}
		p.stdioCleanup = nil
	}

	// 关闭 Job 句柄
	if p.jobHandle != 0 {
		if err := p.closeJobHandle(); err != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("kernel: 关闭 Job 句柄失败: %w", err))
		}
	}

	// 关闭 Windows 创建时进程句柄。
	if p.jobHandle == 0 && p.process != nil {
		if err := p.process.Close(); err != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("kernel: 关闭进程句柄失败: %w", err))
		}
	}

	return cleanupErr
}
