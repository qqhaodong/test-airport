# IPCheck QA Cycle 10 监督报告

日期：2026-12-18（+08:00）  
工作树：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`  
基线：HEAD `419b9e9e22853d1b95117324bdb0984d0b9610c9` 之上的未提交 WIP

## 结论

**内部 QA 可继续；UDP 与 Hysteria2 的产品链路已验证；不得标记正式上线通过。**

- P0：0。
- P1：0。未发现可归因于产品的 UDP/Hy2 兼容缺陷。
- P2：1。Andy163 当前 39 个节点全部延迟失败，属于订阅/节点侧，原因未定，不归因产品。
- P3：2。旧 `servername` 证据样本需标注；延迟测试脚本的多目标口径需固定。均为 QA 工具/证据问题，不是产品功能缺陷。

## UDP 与 Hysteria2

### UDP

- mihomo 官方语义：Hysteria2 的 `UDP is ignored, always enabled`。
- `clash_runtime.go` 只把 `udp` 列为已知字段，不写入 `Hysteria2Options`，不参与 `Identity()` 去重。
- `proxyentry.go` 不输出 `udp`；回归测试明确要求 Hysteria2 生成的配置不含 `udp`。
- `runtime_test.go` 的 HY2 fixture 已加入 `udp: true`，证明该常见字段被接受且不会产生 `unknown_field`。

### Hysteria2

- `servername` 已改为 mihomo 识别的 `sni`。
- `hop-interval` 已改为整数秒；非整秒显式失败，不静默降级。
- `ports`/`mport` 等价时合并、冲突时拒绝；生成配置只输出规范化后的 `ports`。
- 12 个源 Hy2 中 11 个进入产品，少掉的 1 个与另一条连接参数完全相同，按 identity 合法去重，不是字段丢失。

## 产品 engine 复验

使用当前 WIP 重新 `go build` 的 engine，隔离导入 A/B：

- A：sourceCount=49（Hy2=12、Vless=37），imported=45（Hy2=11、Vless=34），duplicated=4，skipped=0，accountingDegraded=false。
- B：sourceCount=19，imported=19，duplicated=0，skipped=0。

产品生成配置（占位凭据）：

- `/exports/preview`：`valid=true`、`credential=placeholder`、proxyCount=2。
- US01：`port=35000`、`ports=35000-39000`、`sniPresent=true`、`servernamePresent=false`、`udpPresent=false`。
- HK：`port=443`、无 `ports`、其余字段映射一致。
- 生成配置通过官方 mihomo `-t`。

真实网络（产品生成配置，临时 real-credential 文件 0600，原始文件已清理）：

- US01 → `https://www.gstatic.com/generate_204`：204，3.112 s。
- HK → `https://www.gstatic.com/generate_204`：204，2.231 s。

产品 run（`checkItems=purity`，显式 `IPCHECK_TEST_KERNEL=1` 本地夹具内核）：

- US01：exitIp=ok 1919 ms；Google 204=ok 2021 ms；purity=restricted（两个来源出口不一致）。
- HK：exitIp=ok 1235 ms；Google 204=ok 496 ms；purity=unknown（仅 1 个来源）。
- 两者均无 listener、内核、凭据或协议错误；restricted/unknown 仅来自纯净度数据边界。

## 内核打包与离线安装

- `scripts/qa_package.mjs` 现在调用 `stageClashKernel`，arm64/amd64 QA 包均包含对应锁定归档与 `manifest.json`。
- `scripts/stage_clash_kernel.mjs` 对归档做锁内长度/摘要校验；`qa-manifest.json` 的 keyFiles 已记录归档与归档 manifest 哈希。
- engine 支持 `IPCHECK_CLASH_KERNEL_ARCHIVE`，并从 packaged 布局 `Resources/engine/ipcheck-engine` 自动定位 `Resources/clash-kernel/<DefaultLock asset.Name>`；路径转绝对，归档读取有目录/大小上限，失败不降级网络。
- 实际打包验证：
  - arm64 app：`/tmp/ipcheck-qa-c11-final2/build/qa/IPCheck-qa-darwin-arm64.app`；归档 10,880,733 B，sha256 `5cfff7d4…`；engine 自动检测归档并安装 `mihomo` 29,693,234 B，日志无 GitHub 下载。
  - amd64 app：`/tmp/ipcheck-qa-c11-final2/build/qa/IPCheck-qa-darwin-amd64.app`；归档 11,848,193 B，sha256 `c92c230c…`，engine 为 x86_64。
- packaged engine 无 `IPCHECK_TEST_KERNEL` 时仍完成 Hy2 检查：A/B 导入 45/19，US/HK 的 `exitIp=ok`、Google 204 `ok`；purity 分别受头回显不可用/单来源限制。
- 同一 arm64 包随后一次复跑时出口端点全部网络错误；保留成功摘要和失败复跑摘要分开归档，不把单次网络波动写成产品回归。
- 缺归档 fail-closed：复制 packaged engine 到带 `Resources/engine` 布局但没有 `Resources/clash-kernel` 的临时目录并运行，结果为 `kernel: 读取本地归档失败 ... no such file or directory`，日志只显示 detected packaged archive，未出现 GitHub 下载。
- amd64 冷启动：final2 x86_64 engine 经 Rosetta 启动并安装包内 amd64 归档（`mihomo` 32,445,152 B），无网络下载；合成 HY2 节点触发后内核退出码 1，仅确认真实包引擎的归档安装，不冒充 amd64 真实节点协议通过。

## 九个 Clash profile 延迟结果

数据来自 Clash Verge 最新记录；`returned` 是 Clash API 返回的延迟条目数，`tested` 按节点组尝试数计。

| profile | 节点数 | returned | ok | fail |
| --- | ---: | ---: | ---: | ---: |
| 赔钱机场 | 46 | 40 | 40 | 6 |
| 一元机场 | 19 | 16 | 16 | 3 |
| 八戒 | 12 | 12 | 12 | 0 |
| 魔戒.net | 19 | 16 | 16 | 3 |
| Andy163 | 39 | 1 | 0 | 39 |
| 无限订阅 | 4 | 6 | 4 | 0 |
| AnDy Gmail | 39 | 39 | 39 | 0 |
| CatNet | 49 | 48 | 48 | 1 |
| subscribe | 19 | 16 | 16 | 3 |

解释：

- 赔钱机场 Hy2 12 个中 11 个成功；其余失败项为具体节点/订阅侧波动。
- Andy163 全部失败，单独归为订阅侧，不归因产品。
- 无限订阅 `returned=6` 但真实节点 4 个且全部成功，是 API 返回额外条目的统计口径，非产品失败。

## 回归结果

- `cd engine && go test -count=1 ./...`：20 个包全部通过。
- `pnpm test:ui`：84 文件、1156 测试通过（QA 打包入口测试已补复制 `stage_clash_kernel.mjs` 的夹具依赖）。
- `pnpm typecheck`：4 个工作区通过。
- `pnpm lint`：通过。
- `node scripts/stage_clash_kernel.test.mjs`（vitest）：6/6 通过。
- `pnpm qa:integration`：16/16 通过；正式产物未被改写。
- `node scripts/qa_package.mjs --arch arm64 --skip-smoke` 与 `--arch amd64 --skip-smoke`：1/1 通过。
- `gofmt -l`：无输出。
- `git diff --check`：通过。

## 证据

- 订阅汇总：`build/qa-cycle-10/clash-verge-subscription-summary.json`
- Clash 原始记录：`build/clash-verge-subscription-results.jsonl`
- Clash profile 清单：`build/qa-cycle-10/clash-profile-inventory.json`
- Hy2 直连对照：`build/qa-cycle-10/clash-hy2-control.json`、`build/qa-cycle-10/clash-hy2-direct-gstatic.json`
- 产品导入/预览：`build/qa-cycle-10/engine-verify-summary.json`、`build/qa-cycle-10/engine-generated-hy2.yaml`、`build/qa-cycle-10/engine-generated-mihomo-test.log`
- 产品真实连通：`build/qa-cycle-10/engine-real-network-summary.json`、`engine-real-us.redacted.yaml`、`engine-real-hk.redacted.yaml`
- 产品 run：`build/qa-cycle-10/engine-check-hy2-summary.json`
- 内核打包/离线安装：`build/qa-cycle-10/packaged-archive-summary.json`、`packaged-archive-summary-arm64-retry-failed.json`、`packaged-archive-engine.log`、`packaged-amd64-engine.log`、`qa-package-arm64-final2.log`、`qa-package-amd64-final2.log`
- 内核测试：`build/qa-cycle-10/stage-clash-kernel-test.log`、`go-test-kernel-archive-final.log`、`go-test-full-failclosed-final.log`、`qa-integration-archive-final2.log`
- 缺归档 fail-closed：`build/qa-cycle-10/failclosed-packaged.log`（结果见同轮输出）
- Go 全量：`build/qa-cycle-10/go-test-full-failclosed-final.log`
- 前端：`build/qa-cycle-10/pnpm-test-ui-kernel-final2.log`、`pnpm-typecheck-kernel-final.log`、`pnpm-lint-kernel-final.log`

## 发行边界

- Andy163 失败原因未定，需订阅方或环境侧排查。
- US/HK 纯净度受限来自出口来源不一致或来源不足，不能据此判定协议不可用。
- DNS 细节、Windows 实机、签名/公证、真实读屏仍属发行门禁；Windows 归档名/`.zip` 路径逻辑已按 lock 处理，但没有 Windows 运行时实测。
- 当前 WIP 未提交、未 push。Cycle 10 使用的真实凭据配置与 import 响应已清理，仅保留脱敏证据。
