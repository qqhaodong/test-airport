# IPCheck QA Cycle 9 监督记录（Codex）

日期：2026-12-17（+08:00）
范围：LAN 关闭态端到端重启、原生剪贴板三态；使用 post-ZCode 的 `build/qa-cycle-8/app` 与合成 fixture。

## 结论

- **LAN 关闭态通过**：开启 LAN 后分发服务真实监听 `lan`，本机 LAN IPv4 GET 200；关闭 LAN 并完整重启同一数据目录后，分发服务回到 `loopback`，127.0.0.1 GET 200，LAN IPv4 连接被拒（curl exit 7）。后续又用真实 packaged app supervisor 复跑同一路径：两次 app 退出均成功，supervisor 托管 engine 的 LAN 开启/关闭行为一致。
- **原生剪贴板三态通过**：成功态真实写入系统剪贴板并可回读一致；`NotAllowedError` 与底层失败均显示“剪贴板不可用，请手动选择预览内容复制”，无成功文案泄漏。
- 本轮 P0/P1/P2/P3 均无未闭环功能项：LAN app supervisor 生命周期已补跑通过，剪贴板三态通过，fixture 的 `credential`/`fileName` 缺口已修复并复跑关闭。真实 Hysteria2 链路仍未闭环；发行门禁（Windows 实机、签名/公证、VoiceOver/NVDA 真实读屏、完整打包/安装链路）仍未完成。
- 本地可执行的发行检查已补齐：`pnpm test`、`pnpm build`、`pnpm typecheck`、`pnpm lint`、`budget:frontend`、`qa:integration`、`smoke`、`qa:package --arch both`、packaged 窗口矩阵与启动性能均通过；只剩 Windows 实机、签名/公证、真实读屏和真实 Hy2 网络等外部条件。
- 妙手 Cycle 9 最初因宿主生命周期/脚本入口限制未执行产品测试并判 NEEDS HUMAN；其后对 Codex 证据做只读复核，给出“内部 QA 限定通过”的独立结论。其报告中的 P2/P3 是复跑前快照，后续已由 supervisor 补跑与 fixture 修复关闭。

## LAN 关闭态

脚本：`build/qa-cycle-9/lan-close-state.sh`
证据：`build/qa-cycle-9/lan-close-state.json`

隔离数据目录：`build/qa-cycle-9/lan-data`；post-ZCode engine：`build/qa-cycle-8/app/Contents/Resources/engine/ipcheck-engine`。

| 阶段 | lanAccessSaved | listenScope | 端口 | 结果 |
|---|---:|---|---:|---|
| 开启 LAN、启动分发 | true | lan | 18080 | 本机 LAN IPv4 GET 200 |
| 关闭 LAN、完整重启、启动分发 | false | loopback | 18081 | 127.0.0.1 GET 200；LAN IPv4 GET 000，connect exit 7（拒绝） |

说明：

- `lanAccessApplied` 在分发服务未运行时为 false，符合“保存偏好”和“真实监听”分离的契约；启动分发后才变为真实 `lan`。
- 关闭后端口从 18080 顺延到 18081，属于端口占用顺延行为；测试使用响应中的实际端口。
- 本测试验证的是同一数据目录跨完整 engine 重启的持久化与监听范围；UI 文案证据沿用 Cycle 3 的正向 UI 验收，本轮不重复伪造 UI 快照。

## 原生剪贴板三态

脚本：`build/qa-cycle-9/clipboard-check.mjs`
证据：`build/qa-cycle-9/clipboard-evidence.json`

使用 packaged Electron + `scripts/evidence/fixtures/native-window-matrix-engine.py` 合成 fixture，无真实凭据；`Browser.grantPermissions` 授予 `clipboardReadWrite`/`clipboardSanitizedWrite`，真实指针点击导出页“复制”，主进程 `clipboard.readText()` 回读。

| 状态 | 结果 |
|---|---|
| 成功 | `document.hasFocus()=true`；反馈含“配置全文已复制到剪贴板”；剪贴板回读 SHA-256 与预览内容一致 |
| 拒绝 (`NotAllowedError`) | 反馈精确为“剪贴板不可用，请手动选择预览内容复制”；无成功文案 |
| 底层失败 (`Error`) | 同上；无成功文案、无未捕获异常 |

fixture 边界：

- fixture 的 `/api/v1/exports/preview` 原先没有返回 `credential`/`fileName`，导出页因此把合成占位预览标成“真实凭据”；已修复 `scripts/evidence/fixtures/a7-fake-engine.py` 并复跑，当前证据显示“占位凭据”和实际文件名。该 P3 是 fixture 数据缺口，不是产品结论；真实 engine 会返回 `credential`，页面测试已覆盖占位/真实两种文案。
- 成功态复制的是 fixture 的占位内容（含 `<YOUR_PASSWORD>`），不是真实订阅凭据。

复跑证据：`build/qa-cycle-9/clipboard-rerun.log` 与更新后的 `build/qa-cycle-9/clipboard-evidence.json`；脚本退出码 0，三态断言均通过。

## P2 关闭记录

- 已用 `build/qa-cycle-9/lan-supervisor-check.mjs` 通过真实 packaged app 的 `window.ipcheck.getConfig()` 取得 supervisor 托管 engine 的地址/令牌，完成同一 profile 的 app 退出/重启：
  - 第一次 app：LAN 开启，`lanAccessSaved=true`、`listenScope=lan`、端口 18080、LAN GET 200；`quitApp()` 退出成功。
  - 第二次 app（同一 profile）：LAN 关闭持久化，`listenScope=loopback`、端口 18081、127.0.0.1 GET 200、LAN GET 0（`ECONNREFUSED`）；`quitApp()` 退出成功。
  - 证据：`build/qa-cycle-9/lan-supervisor-evidence.json`。
- 该 P2 已关闭。`lan-close-state.sh` 的直接 engine 测试保留为补充证据，不再是唯一 LAN 证据。

## 与前序结论的关系

- Cycle 8 的两项 Hysteria2 P1 修复仍有效，`go test ./...` 20 个包通过（日志 `build/qa-cycle-8/go-test-full.log`）。
- 前端回归：`pnpm test:ui` 84 个测试文件、1156 个测试全部通过；`pnpm typecheck` 四工作区通过；`pnpm lint` 通过；`git diff --check` 通过。
- 窗口矩阵 28/28 PASS 仍引用 `build/native-window-matrix/run-6Snx2n/results.json`；它覆盖 2 尺寸 × 2 主题 × 7 页面，不覆盖全部弹窗/真实读屏。
- 本轮的 LAN/剪贴板测试不改变“真实 Hy2 未验证”的边界。
- 补充真实链路抽样：A 当前全部 11 个 Hy2 节点（8 个 US、HK、2 个 SG）逐一用 mihomo `sni` 测试，11/11 在 5 秒内未建立链路（`000` / `SSL_ERROR_SYSCALL`）；不是只测 4 个地区。证据：`build/qa-cycle-9/codex-hy2-all.json`、`build/qa-cycle-9/codex-hy2-all.log`。

## 本地发行门禁结果

| 检查 | 结果 | 证据 |
|---|---|---|
| `pnpm test` | PASS：Vitest 84 文件/1156 测试；Go 20 包 | `build/qa-cycle-9/pnpm-test.log` |
| `pnpm build` | PASS：前端/desktop/engine 重新构建 | `build/qa-cycle-9/pnpm-build.log` |
| `pnpm typecheck` / `pnpm lint` / `git diff --check` | PASS | 终端输出；四工作区 typecheck |
| `budget:frontend` | PASS：首屏 raw/gzip 均在预算内 | `build/qa-cycle-9/pnpm-budget.log` |
| `qa:integration` | PASS：16/16，未改写正式产物 | `build/qa-cycle-9/pnpm-qa-integration.log` |
| `smoke` | PASS：15 张截图、14 张唯一、engine ready、CSP 0 | `build/qa-cycle-9/pnpm-smoke.log` |
| `qa:package --arch both` | PASS：14/14；arm64 启动冒烟；amd64 结构/限制记录 | `build/qa-cycle-9/pnpm-qa-package.log`、`build/qa/qa-manifest.json` |
| packaged 窗口矩阵 | PASS：28/28 页面 + 2/2 订阅弹窗 | `build/native-window-matrix/run-gwySLT/results.json` |
| 启动性能 | PASS：5 轮首启/冷/热，约 620–755 ms | `build/launch-performance/candidate-1797517109239/results.json` |
| Windows engine 交叉编译 | PASS：PE32+ x86-64；仅为编译检查 | `build/qa-cycle-9/windows-engine-build.log` |

QA 打包源码指纹：`4662c79c24d68f6100426211fac31efd8d4794502e042e5050270f5686807189`。arm64 QA 包已真实启动冒烟；amd64 仅结构/引擎架构校验，无 x64 运行时，未做真实启动（RUNTIME-NOTICE 已写明）。

最终候选记录：

- 快照：`build/qa-cycle-9/final-snapshot.txt`（HEAD `419b9e9`、status/diff SHA-256、QA 源码指纹、包内关键哈希）。
- arm64 QA 包：`build/qa/IPCheck-qa-darwin-arm64.app`；engine `c31f7914…`、main `965c507d…`、renderer `58d1ea36…`。
- QA manifest：`build/qa/IPCheck-qa-darwin-arm64.app/Contents/Resources/qa-manifest.json`；source tree `6cc2a92b…`。
- 当前 WIP 未提交；该指纹是打包时源码快照证据，不等于后续工作树未变化。

## 仍需要的决策/外部条件

1. 可正常建立 Hy2/UDP 的网络或可用节点，用于真实链路复验。
2. Windows 实机、代码签名/公证、VoiceOver/NVDA 真实读屏。
3. macOS 12 承诺与 Electron 45.2.2 最低 macOS 13 的冲突仍需产品负责人确认；当前 QA 包声明最低 13.0。

外部阻塞核实：

- 本机 `security find-identity -v -p codesigning` 返回 `0 valid identities found`；`notarytool` 可用但无可用签名身份，无法生成可分发的签名/公证产物。
- Windows engine 已交叉编译通过：`build/engine/windows-amd64/ipcheck-engine`，PE32+ x86-64，SHA-256 `416a82c8…`。但本机没有可用的 Windows 运行时；只有 Parallels Desktop（用户已明确“不适用”），CrossOver 不是 Windows 实机/VM 运行证明。交叉编译不能替代实机验收。
- VoiceOver/NVDA 真实读屏需要人工/辅助技术环境；窗口矩阵只做了 Chromium AX 验证。

当前只能标记为内部 QA，不可标记为正式上线通过。
