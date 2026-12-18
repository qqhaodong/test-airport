# Clash 内核（mihomo）

`archives/` 存放由项目版本锁指定的官方压缩归档。本目录是打包输入，不是开发运行目录；不改动现有安装、缓存、环境变量及测试夹具。大文件不进入 Git。

| 打包目标 | 归档 |
| --- | --- |
| `darwin-arm64` | `mihomo-darwin-arm64-v1.19.14.gz` |
| `darwin-amd64` | `mihomo-darwin-amd64-v1.19.14.gz` |
| `windows-amd64` | `mihomo-windows-amd64-v1.19.14.zip` |
| `linux-amd64` | `mihomo-linux-amd64-v1.19.14.gz` |

制作安装包时调用 `node scripts/stage_clash_kernel.mjs <目标> <包的资源目录>`。例如使用 `darwin-arm64`、`darwin-amd64`、`win32-x64` 或 `linux-amd64` 作为目标。脚本校验并仅写入对应的压缩归档，同时生成 `manifest.json`；资源目标已存在时会停止，不覆盖。本地 QA 打包已由 `scripts/qa_package.mjs` 接入；正式发行安装器仍须显式接入这一步。

排入 `Contents/Resources/clash-kernel/` 后，引擎会按 `DefaultLock` 的当前平台资产名自动发现归档并在首次检查时离线安装；也可用 `IPCHECK_CLASH_KERNEL_ARCHIVE` 显式覆盖路径。归档缺失或校验失败一律 fail-closed，不回退到网络下载。

校验依据是 [`mihomo 锁定证据`](../docs/evidence/m2/mihomo-v1.19.14-lock-verification.json)，Go 测试会把证据与实际版本锁交叉核对。随包收录原始归档不等于应用已支持离线使用它；正式发行前须验证内核安装与载入、目标平台，以及重新分发所需的许可证材料。
