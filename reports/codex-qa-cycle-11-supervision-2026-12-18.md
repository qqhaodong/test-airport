# IPCheck QA Cycle 11 监督报告

日期：2026-12-18（+08:00）  
工作树：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`  
基线：HEAD `419b9e9e22853d1b95117324bdb0984d0b9610c9` 之上的未提交 WIP

## 结论

**Cycle 11 内核打包/离线安装范围：P0-P3=0，内部 QA 可继续。**

- ZCode 已实现并加固本地锁定归档安装。
- 妙手独立复审结论为 `PASS`（限定 Cycle 11 范围，不是发布批准）。
- 之前发现的 packaged 缺归档网络 fail-open 已关闭。
- 当前 WIP 未提交、未 push。

## 修复内容

- `engine/internal/kernel/listener.go`
  - `Manager.ArchivePath` 支持从本地锁定归档安装。
  - `installFromArchive` 先检查文件类型与大小，再按 `DefaultLock` 校验压缩摘要和解压产物摘要，写 official manifest。
  - 归档不存在、目录、超限、摘要错误或 manifest 写入失败均 fail-closed，不回退网络。
- `engine/cmd/ipcheck-engine/main.go`
  - 支持 `IPCHECK_CLASH_KERNEL_ARCHIVE`；相对路径转绝对，失败直接报错。
  - 自动识别 packaged 布局 `Resources/engine/ipcheck-engine`，无条件把预期 `Resources/clash-kernel/<lock asset.Name>` 设为归档路径；即使文件缺失也不走网络。
  - dev 布局才保留原有网络下载行为。
- `scripts/qa_package.mjs`
  - arm64/amd64 调用 `stageClashKernel`，QA 包包含归档和归档 manifest。
  - `qa-manifest.json` keyFiles 记录归档与 manifest 哈希。
- `scripts/lib/qa_package_lib.test.mjs`
  - 测试临时布局补复制 `stage_clash_kernel.mjs`，修复入口测试的 ESM 依赖缺失。

## 产物与真实运行

最终 QA 产物：

- `/tmp/ipcheck-qa-c11-final2/build/qa/IPCheck-qa-darwin-arm64.app`
- `/tmp/ipcheck-qa-c11-final2/build/qa/IPCheck-qa-darwin-amd64.app`
- `/tmp/ipcheck-qa-c11-smoke/build/qa/IPCheck-qa-darwin-arm64.app`（最终 `qa:package` 冒烟包）

包内内核：

- arm64：`mihomo-darwin-arm64-v1.19.14.gz`，10,880,733 B，sha256 `5cfff7d4…`。
- amd64：`mihomo-darwin-amd64-v1.19.14.gz`，11,848,193 B，sha256 `c92c230c…`。
- 两个 app 的 `qa-manifest` keyFiles 哈希独立复算一致。
- 最终冒烟包 source 指纹 `586ace24…`；`qa-manifest` 含归档与归档 manifest，`qa:package --arch both` 14/14 通过。

arm64 packaged engine（无 `IPCHECK_TEST_KERNEL`）：

- 自动检测 `Resources/clash-kernel` 并安装 `mihomo` 29,693,234 B。
- 日志显示“检测到 packaged 布局，强制使用本地归档”，无 GitHub 下载。
- A/B 导入 45/19；Hy2 run 的 `exitIp=ok`、Google 204 `ok`，purity 受来源边界限制。
- 最终冒烟包真实 Electron 启动退出码 0，截图与 JSON 存在，CSP 违规 0、失败项 0，退出后无残留进程。
- 当前最终冒烟包的 packaged 窗口矩阵：28/28 页面 + 2/2 弹窗通过（`run-hYmtIP`）。此前 25/28、26/28、27/28 的失败均为 CDP 超时，暂停持续占 CPU 的 CleanMyMac 健康监控后清零；不是产品断言失败。

缺归档 fail-closed：

- 带 `Resources/engine`、无 `Resources/clash-kernel` 的临时 packaged 布局运行结果：
  `kernel: 读取本地归档失败 ... no such file or directory`
- 日志无 GitHub 下载。

amd64 冷启动：

- x86_64 engine 经 Rosetta 启动，自动检测并安装包内 amd64 归档，`mihomo` 32,445,152 B，无下载。
- 真实 A/B Hy2 复验时内核日志为 `This program can only be run on AMD64 processors with v3 microarchitecture support.`。这是当前 Apple Silicon/Rosetta 不提供 AMD64 v3 的运行边界，不冒充 Intel amd64 真实协议通过。

Windows 静态门禁：

- `IPCHECK_TARGET=windows-amd64 pnpm build:engine` 通过，产物为 PE32+ x86-64，sha256 `eee0b882…`。
- `node scripts/stage_clash_kernel.mjs win32-x64 <tmp>` 通过，生成 `mihomo-windows-amd64-v1.19.14.zip` 与 manifest；归档 sha256 `f90193f8…`、产物 sha256 `a89a46f3…` 与 `DefaultLock` 一致。
- 以上只证明交叉编译和打包输入，不替代 Windows 实机运行。

## 回归

- `cd engine && go test -count=1 ./...`：20 个包全部通过。
- `pnpm build`：前端、桌面、engine 构建通过；engine 版本锁闸门 PASS。
- `pnpm test`：前端 84/1156 与 Go 20 包一起通过。
- `pnpm test:ui`：84 文件、1156 测试通过。
- `pnpm typecheck`：通过。
- `pnpm lint`：通过。
- `node scripts/stage_clash_kernel.test.mjs`：6/6 通过。
- `qa_package_lib.test.mjs`：107/107 通过。
- `pnpm budget:frontend`：首屏/向导/工作台与全部产物预算通过。
- `pnpm smoke`：15 张截图、14 张唯一、引擎 ready、CSP 0、所有页面状态通过。
- `pnpm qa:integration`：16/16 通过；正式产物未被改写。
- `qa_package --arch both`：14/14 通过；arm64 真实启动冒烟退出码 0、CSP 0、失败项 0。
- packaged 窗口矩阵：28/28 页面 + 2/2 弹窗通过。
- `gofmt -l`：无输出。
- `git diff --check`：通过。

## 证据

- 失败关闭运行：`build/qa-cycle-10/failclosed-packaged.log`
- arm64 packaged 安装：`build/qa-cycle-10/packaged-archive-summary.json`、`packaged-archive-engine.log`
- amd64 冷启动：`build/qa-cycle-10/amd64-coldstart-summary.json`、`packaged-amd64-engine.log`、`amd64-kernel-debug.log`
- 打包：`build/qa-cycle-10/qa-package-arm64-final2.log`、`qa-package-amd64-final2.log`、`qa-package-both-smoke-final.log`
- 测试：`build/qa-cycle-10/go-test-full-failclosed-final.log`、`pnpm-test-ui-kernel-final2.log`、`qa-integration-failclosed-final.log`
- 完整门禁：`build/qa-cycle-10/pnpm-build-final-cycle11.log`、`pnpm-test-both-final.log`、`pnpm-budget-final-cycle11.log`、`pnpm-smoke-final-cycle11.log`
- 窗口矩阵：`build/native-window-matrix/run-hYmtIP/results.json`
- Windows 静态门禁：`build/qa-cycle-10/build-engine-windows-cycle11.log`、`stage-clash-kernel-win32-cycle11.log`
- 妙手复审：[miaoshou-qa-cycle-11-2026-12-18.md](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/reports/miaoshou-qa-cycle-11-2026-12-18.md:1)

## 发行边界

- amd64 真实 Hy2 协议链路尚未用真实节点验证；当前 Rosetta 因官方 x86_64 mihomo 的 v3 微架构要求无法执行，需 Intel v3 实机或等价环境。
- Windows `.zip` 的 staging、自动检测、冷启动安装与 `VerifyInstalled` 仍需 Windows runner/实机。
- 签名/公证、真实 VoiceOver/NVDA、DNS 细节与 macOS 12 兼容决策仍未闭环。
- 当前 WIP 未提交；本报告和 Cycle 11 产物仅代表本地内部 QA。
