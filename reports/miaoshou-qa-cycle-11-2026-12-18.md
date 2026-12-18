# IPCheck QA Cycle 11：锁定内核打包与离线安装复审

**Verdict：PASS（Cycle 11 内核打包与离线安装范围；最终 P0-P3 均为 0。不是发布批准。）**

本轮为只读源码/Git、final2 产物与既有日志复核；更新同一份 Cycle 11 报告，不改源码，不执行 commit/push/reset/checkout/stash/clean；未使用或重跑真实订阅凭据脚本。Git HEAD 为 `419b9e9e22853d1b95117324bdb0984d0b9610c9`，目标修复位于当前 WIP/staged diff。结论绑定本地工作树、final2 app 与列出的日志，不代表干净提交快照或正式签名发布。

## 最终 P0-P3

| 级别 | 数量 | 结论 |
|---|---:|---|
| P0 | 0 | 无。 |
| P1 | 0 | 先前“packaged 缺归档仍可网络回退”的 fail-open 已关闭；无新增 P1。 |
| P2 | 0 | amd64 冷启动归档安装已验证；amd64 真实节点协议与 Windows 运行仍未验证，属于证据边界，不是已知代码缺陷。 |
| P3 | 0 | 无。 |

## 本轮关键结论

- **fail-open 已关闭**：[engine/cmd/ipcheck-engine/main.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/cmd/ipcheck-engine/main.go:289) 在 `Resources/engine` 布局下无条件设置 `Resources/clash-kernel/<lock asset.Name>`；归档不存在时由 [engine/internal/kernel/listener.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/kernel/listener.go:282) 的 `os.Stat` 返回“读取本地归档失败”，不会进入 `FetchAndInstall`。显式 `IPCHECK_CLASH_KERNEL_ARCHIVE` 路径转绝对路径失败立即报错；非空 `ArchivePath` 的 stat/read/hash/manifest 任一步失败都直接返回。只有 dev 布局才保持空路径并允许默认网络下载。
- **归档信任链正确**：压缩资产摘要与解压产物摘要均取自编译内置 `DefaultLock`；`InstallArchive` 有目录、大小、gzip/ZIP 与解压上限检查；成功安装后写 official manifest，后续 `VerifyInstalled` 以锁内产物摘要校验真实二进制。ZIP 仅接受单个 `.exe` 条目并有界读取。
- **双架构封装哈希正确**：final2 arm64/amd64 app 的全部 qa-manifest keyFiles 独立复算均一致；包内归档名/版本/压缩摘要/产物摘要与 `DefaultLock` 匹配。
- **ARM64 首次安装证据成立**：final2 日志检测到包内 arm64 归档，安装二进制为 `29,693,234` bytes，无 mihomo 下载；A/B 导入数为 45/19，Hy2 exit IP 与 Google 204 为 ok。该 A/B 结果是既有脱敏摘要，本轮未重跑订阅脚本。
- **AMD64 冷启动安装已验证，真实节点运行受 Rosetta 边界限制**：结构化证据 `build/qa-cycle-10/amd64-coldstart-summary.json` 记录 final2 amd64 engine 通过 `arch -x86_64` 启动，检测到包内归档、无下载，安装 `/data/bin/mihomo` 为 `32,445,152` bytes。随后用真实 A/B Hy2 复验时 mihomo 在就绪前退出，内核日志为 `This program can only be run on AMD64 processors with v3 microarchitecture support.`；这是当前 Apple Silicon/Rosetta 不提供 v3 的运行时边界，不是已观察到的产品配置错误，但也不能据此声明 Intel amd64 真实协议通过。证据：`build/qa-cycle-10/amd64-kernel-debug.log`。
- **测试失败项已修复**：最新全量 Go 20 包通过；前端 Vitest 84 文件/1156 测试通过，qa_package_lib 107 测试单独通过；qa:integration 16/16 通过。旧 `TestArchivePathMissingFailsClosed`、`TestDevLayoutAllowsNetworkDownload` 失败及 `qa_package_lib.test.mjs` 未复制 `stage_clash_kernel.mjs` 的夹具问题均已由新日志覆盖关闭。

## 证据核对

### Packaged 缺归档 fail-closed

`build/qa-cycle-10/failclosed-packaged.log` 第 1 行显示 `/private/tmp/ipcheck-failclosed/Resources/clash-kernel/mihomo-darwin-arm64-v1.19.14.gz` 被作为强制本地归档路径，说明 packaged 布局识别不再依赖文件存在；日志中没有 GitHub/mihomo 下载记录。该日志没有打印完整 run error，精确错误“读取本地归档失败 ... no such file or directory”采用本轮提供的实测结果，并由上述代码分支和单测交叉支持。`TestArchivePathMissingFailsClosed` 用 nil Client 区分“归档读取失败”与网络客户端错误，`TestInstallFromArchiveFailClosed` 用本地 HTTP server 计数确认归档缺失时不发起网络请求。

### AMD64 冷启动

`build/qa-cycle-10/amd64-coldstart-summary.json` 记录 engine 经 `arch -x86_64` 启动、包内归档检测为 true、downloadAttempt 为 false、安装文件 `/data/bin/mihomo` 为 `32,445,152` bytes。真实 A/B Hy2 复验的内核日志 `build/qa-cycle-10/amd64-kernel-debug.log` 显示官方 x86_64 内核要求 AMD64 v3 微架构；当前 Rosetta 不提供该特性，故无法在本机建立真实协议链路。对应 `packaged-amd64-engine.log` 第 1 行指向 final2 amd64 app 的 `Contents/Resources/clash-kernel/mihomo-darwin-amd64-v1.19.14.gz`。独立解压该归档得到 SHA256 `5956dbbc334bb0f4f5a3bca090db82ba0cdc96a5f2cac5a8030efe2ef00c5f06`、大小 `32,445,152` bytes，与 `DefaultLock` 的 amd64 产物摘要/注释及摘要中的安装尺寸一致。此证据验证冷启动归档安装，不验证 true Intel 运行链路。

### ARM64 首次安装

`build/qa-cycle-10/packaged-archive-summary.json` 绑定 final2 arm64 app，记录安装二进制存在、`29,693,234` bytes、日志检测到归档、无下载尝试。独立解压包内 arm64 归档得到 SHA256 `90821fc0f2bd52afe6a99e080a5e84b2f9a39d9a55197dcee9de4f01e37ead8b`、大小 `29,693,234` bytes，与锁一致。A/B 导入数 45/19 来自既有脱敏 summary；Hy2 exit IP 与 Google 204 ok 是该次既有运行结果，本轮未重跑含订阅地址的脚本。

## 产物哈希

产物根：`/tmp/ipcheck-qa-c11-final2/build/qa/`。独立复算两个 app 的所有 `qa-manifest.json` keyFiles：arm64 9 项、amd64 10 项均无 mismatch。两 app 均绑定源码指纹 `a6404a18a804ba87e9154f9c9317cbf08b4c816d5d653b43fee96b7efcc9571e`；打包日志与 qa-manifest 一致。

| 架构 | 归档 | 压缩 SHA256 | 解压产物 SHA256 / 大小 | manifest SHA256 |
|---|---|---|---|---|
| Darwin arm64 | `mihomo-darwin-arm64-v1.19.14.gz` | `5cfff7d4a41edc9b7eabaf9a5e26976626bafef78e77c76034dbbca6489cfd34` | `90821fc0f2bd52afe6a99e080a5e84b2f9a39d9a55197dcee9de4f01e37ead8b` / 29,693,234 B | `8ed28a2b6d726e585e1f09fe6eaab3b61f05662c7e02e0983d2ad1bfe9cd9eb0` |
| Darwin amd64 | `mihomo-darwin-amd64-v1.19.14.gz` | `c92c230c4d7371058dac8fd4e756e9d151ae209bc7d8231e4713b535c9535fce` | `5956dbbc334bb0f4f5a3bca090db82ba0cdc96a5f2cac5a8030efe2ef00c5f06` / 32,445,152 B | `951bddc8d4f60701ef796a912df963ebc8d441756d6817fca05cc735c07b2767` |

## 日志口径

- `go-test-full-failclosed-final.log`：20 个 Go package 全部通过，含 `internal/kernel` 与 `cmd/ipcheck-engine`。
- `pnpm-test-ui-kernel-final2.log`：84 个测试文件、1156 个测试全部通过；`qa-package-lib-test-final.log` 另显示 107 个测试通过。旧的 `ERR_MODULE_NOT_FOUND: stage_clash_kernel.mjs` 4 项失败未出现在最新日志。
- `qa-integration-archive-final2.log`：16/16 通过，失败 0。
- `build/native-window-matrix/run-hYmtIP/results.json`：当前最终冒烟包窗口矩阵 28/28 页面 + 2/2 弹窗通过；此前 25-27/28 的失败均为 CDP 超时，暂停持续占 CPU 的 CleanMyMac 健康监控后清零，不是产品断言失败。
- `packaged-amd64-engine.log` 的合成节点退出码 1 是预期测试输入导致，只用于证明冷启动归档安装；不得作为真实节点协议成功率证据。

## 剩余验证边界（非 P0-P3 代码发现）

**amd64 真实节点协议与 Windows 运行仍未验证。** amd64 已验证冷启动归档安装；真实 Hy2 在当前 Rosetta 主机因官方 x86_64 mihomo 的 v3 微架构要求无法启动，需 Intel v3 实机或等价环境验证。Windows ZIP 已通过当前源码交叉编译（PE32+ x86-64，sha256 `eee0b882…`）和官方 zip staging/hash 核对；实际自动检测、冷启动安装与 `VerifyInstalled` 仍需 Windows runner/实机证据。另未覆盖真实 Electron UI、屏幕阅读器、正式签名/公证或发布批准。

**内部 QA 决策：本批 Cycle 11 内核打包/离线安装范围通过，P0-P3 均为 0；amd64 真实节点协议与 Windows 运行仍未验证，不得外推为这两项已通过。**
