package kernel

// 真实官方归档的可复核验证（默认跳过，不联网、不依赖用户环境）。
//
// 用法：
//
//	cd engine && IPCHECK_MIHOMO_ARCHIVE_DIR=/path/to/official-assets \
//	IPCHECK_KERNEL_EVIDENCE_OUT=docs/evidence/m2/mihomo-v1.19.14-lock-verification.json \
//	go test -count=1 -run TestOfficialKernelAssetsMatchProductionLock ./internal/kernel
//
// 目录里放三个与锁同名的官方 .gz 资产。测试用**生产代码**做完整链路：
// 压缩摘要 → 有界解压 → 产物摘要 → 落盘 → 安装清单 → VerifyInstalled，
// 并在当前平台额外执行 `mihomo -v` 确认版本。证据只记录摘要/大小/版本输出，
// 不含任何凭据、订阅或外部探测 URL。

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const archiveDirEnv = "IPCHECK_MIHOMO_ARCHIVE_DIR"

const evidenceOutEnv = "IPCHECK_KERNEL_EVIDENCE_OUT"

type lockVerificationFile struct {
	Milestone   string          `json:"milestone"`
	Purpose     string          `json:"purpose"`
	VerifiedAt  string          `json:"verifiedAt"`
	Version     string          `json:"version"`
	TrustRoot   string          `json:"trustRoot"`
	ProductNote string          `json:"productNote"`
	Assets      []measuredAsset `json:"assets"`
	Commands    []string        `json:"commands"`
}

func TestOfficialKernelAssetsMatchProductionLock(t *testing.T) {
	dir := strings.TrimSpace(os.Getenv(archiveDirEnv))
	if dir == "" {
		t.Skipf("设置 %s 为官方资产目录后才运行（默认不联网）", archiveDirEnv)
	}
	lock := DefaultLock()
	if err := lock.ValidateProduction(); err != nil {
		t.Fatalf("生产锁未通过闸门: %v", err)
	}

	official := readOfficialDigests(t)
	records := make([]measuredAsset, 0, len(lock.Assets))
	for _, asset := range lock.Assets {
		asset := asset
		t.Run(asset.GOOS+"-"+asset.GOARCH, func(t *testing.T) {
			archivePath := filepath.Join(dir, asset.Name)
			archive, err := os.ReadFile(archivePath)
			if err != nil {
				t.Fatalf("读取官方归档失败: %v", err)
			}
			if err := Verify(archive, asset.SHA256); err != nil {
				t.Fatalf("官方归档与锁内压缩摘要不一致: %v", err)
			}
			product, err := DecompressGzip(archive, maxInstalledBytes)
			if err != nil {
				t.Fatalf("解压官方归档失败: %v", err)
			}
			if err := Verify(product, asset.BinarySHA256); err != nil {
				t.Fatalf("解压产物与锁内产物摘要不一致: %v", err)
			}

			dest := filepath.Join(t.TempDir(), "mihomo")
			if err := InstallArchive(dest, archive, asset.SHA256, asset.BinarySHA256); err != nil {
				t.Fatalf("按生产路径安装官方归档失败: %v", err)
			}
			if err := WriteOfficialManifest(dest, lock, asset, asset.GOOS, asset.GOARCH); err != nil {
				t.Fatalf("写入官方安装清单失败: %v", err)
			}
			if err := VerifyInstalled(dest, lock, asset.GOOS, asset.GOARCH, false); err != nil {
				t.Fatalf("已安装官方内核未通过生产校验: %v", err)
			}

			binaryVersion := ""
			if asset.GOOS == runtime.GOOS && asset.GOARCH == runtime.GOARCH {
				out, err := exec.Command(dest, "-v").CombinedOutput()
				if err != nil {
					t.Fatalf("执行官方内核 -v 失败: %v (%s)", err, out)
				}
				if !strings.Contains(string(out), "v"+lock.Version) {
					t.Fatalf("官方内核版本输出不含 v%s: %s", lock.Version, out)
				}
				binaryVersion = strings.TrimSpace(string(out))
			}

			records = append(records, measuredAsset{
				Name:               asset.Name,
				ArchiveBytes:       int64(len(archive)),
				ArchiveSHA256:      asset.SHA256,
				ProductBytes:       int64(len(product)),
				ProductSHA256:      asset.BinarySHA256,
				OfficialPageDigest: official[asset.Name],
				BinaryVersion:      binaryVersion,
			})
		})
	}

	out := strings.TrimSpace(os.Getenv(evidenceOutEnv))
	if out == "" {
		return
	}
	// 相对路径按仓库根解析（go test 的 cwd 是包目录），避免写到 engine/internal/kernel/docs。
	if !filepath.IsAbs(out) {
		out = filepath.Join("..", "..", "..", out)
	}
	payload := lockVerificationFile{
		Milestone:   "M2",
		Purpose:     "Task 1 生产内核版本锁：用官方归档实测压缩资产摘要与解压产物摘要，并走完整生产安装/校验链路",
		VerifiedAt:  time.Now().UTC().Format(time.RFC3339),
		Version:     lock.Version,
		TrustRoot:   "GitHub release 资产页展示的 sha256 平台 digest（GitHub 在资产上传时计算）；压缩摘要已由下载件复算逐字核对",
		ProductNote: "BinarySHA256 是官方压缩资产经确定性 gzip 解压后的产物摘要，任何人都可用同一归档复算；它不是发布方单独发布的校验文件",
		Assets:      records,
		Commands: []string{
			"IPCHECK_MIHOMO_ARCHIVE_DIR=<official-assets> IPCHECK_KERNEL_EVIDENCE_OUT=docs/evidence/m2/mihomo-v1.19.14-lock-verification.json go test -count=1 -run TestOfficialKernelAssetsMatchProductionLock ./internal/kernel",
			"shasum -a 256 <asset>.gz && gzip -dc <asset>.gz | shasum -a 256",
			"<installed-mihomo> -v",
		},
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		t.Fatalf("序列化实测证据失败: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatalf("创建证据目录失败: %v", err)
	}
	if err := os.WriteFile(out, append(raw, '\n'), 0o644); err != nil {
		t.Fatalf("写入实测证据失败: %v", err)
	}
	t.Logf("已写入实测证据: %s", out)
}

func readOfficialDigests(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	path := filepath.Join("..", "..", "..", "docs", "evidence", "m2", "mihomo-v1.19.14-official.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		return out
	}
	var evidence struct {
		OfficialAssets map[string]string `json:"officialAssets"`
	}
	if err := json.Unmarshal(raw, &evidence); err != nil {
		return out
	}
	for name, digest := range evidence.OfficialAssets {
		out[name] = digest
	}
	return out
}
