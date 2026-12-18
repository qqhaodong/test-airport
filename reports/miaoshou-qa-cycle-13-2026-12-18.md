# IPCheck QA Cycle 13：最新 WIP 独立回归审计

**日期：** 2026-12-18  
**Verdict：REVISE（已确认 P2 设置路径闭环缺陷；真实 Electron packaged、VoiceOver 与部分集成场景仍未验收）  
**模式：** 只读源码/Git；唯一报告写入本文件，验证日志仅写入 `build/qa-cycle-13/`。未改源码、未暂存/提交/推送/reset/checkout/stash/clean；未使用真实订阅凭据或真实密码，未外传数据。

## 快照绑定

- 工作区：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`
- HEAD：`419b9e9e22853d1b95117324bdb0984d0b9610c9`
- `build/qa-cycle-13/snapshot.json` 声明的 `diffSha256` 为 `a12199b811f5868eef111e9ad4c4b1245ce26efe809b17bef9a6428fd639918a`；本轮执行 `git diff --binary HEAD | shasum -a 256` 得到完全相同值。
- 结论针对该 HEAD 上由此指纹绑定的 WIP 快照，不代表干净提交、发布包或后续变更。审计期间未修改源码；目标报告原先不存在。允许目录之外无写入。

## 发现

### P2：存在但无效的自定义 mihomo 路径阻断 bundled 内核，设置页无清除/回退操作

**复现：** 在设置 `run.mihomoPath` 填入一个存在且不是目录、但不是锁定 mihomo 二进制/没有有效安装清单的文件；不设置 `IPCHECK_MIHOMO_BINARY`。`main.go` 将其选作 `kernelBinary`，并把独立的 packaged archive 配置给 `kernel.Manager.ArchivePath`。任务启动时 `EnsureBinary` 对已存在目标执行 `VerifyInstalled`；校验错误属于非 `os.ErrNotExist`，立即返回，不进入 `installMissing`，因此不会从 bundled archive 安装。设置页 `RunPanel` 只显示普通文本输入框，没有校验结果或清除自定义路径恢复 bundled 的控件。相对地，空路径、文件不存在或指向目录会被启动装配忽略并采用数据目录默认二进制路径。

**预期：** 用户能从设置页识别并修正无效外部内核路径；产品对已存在但无效路径应明确报错并提供回到 bundled 的恢复动作，或在经安全定义的情况下安全回退，不应让 packaged archive 存在却被无效覆盖路径持续挡住。

**实际：** 外部路径优先级与严格拒绝校验共同造成检查失败；bundled archive 不会兜底，设置页也无明显修复入口。路径不是静默执行，因此没有发现绕过内核完整性校验；问题是恢复性和用户可诊断性。

**影响：** 用户保存过期/误填的存在文件路径后，packaged 应用中的检查可持续失败，即使包内有受锁校验归档。用户可能无法从 UI 找到回到默认内核的路径。

**文件：** `engine/cmd/ipcheck-engine/main.go:265-280`、`engine/cmd/ipcheck-engine/main.go:289-326`、`engine/internal/kernel/listener.go:237-254`、`frontend/src/components/settings-panels.tsx:93-100`。

**最小修复：** 在设置页显示自定义路径状态/校验错误，并提供清除路径的明确动作；明确区分“不存在时忽略”与“存在但完整性失败”的语义。若实现 bundled 回退，必须只在自定义路径校验失败后切换到已绑定 packaged archive，并仍由同一版本锁验证，不能降低校验或回退网络。

**验收：** packaged arm64 Electron 下覆盖空路径、不存在路径、目录、存在但 manifest 缺失/无效、有效外部锁定内核、缺失 archive；断言 UI 错误/恢复操作、实际选中路径、归档校验与不联网 fail-closed。当前只读控制流确认上述阻断，不以源码推断代替该运行矩阵。

## Cycle 12 P1 复核

Cycle 12 的真实凭据历史查看确认在当前 WIP 中闭环于前端路径：真实记录必须先确认，取消不调用详情 GET，确认后才执行请求；占位记录保留直接查看。专项 Vitest 包含这三类行为，本轮 51/51 通过。**判定：Cycle 12 P1 前端确认逻辑关闭，限 renderer/mock 证据；不代表 Electron 真实凭据端到端或后端授权边界通过。** 本轮没有使用真实密码。

## 本轮验证

| 验证 | 结果 |
|---|---|
| Go 核心定向：`./internal/kernel ./internal/api ./internal/check ./internal/export ./cmd/ipcheck-engine -count=1`（cwd=`engine`） | PASS，5 包通过；日志 `build/qa-cycle-13/go-targeted-retry.log` |
| 订阅 API 定向：`./internal/api -run 'Test.*(Refresh\|Subscription\|Import\|Duplicate\|Empty\|Parse)' -count=1`（cwd=`engine`） | PASS；日志 `build/qa-cycle-13/subscription-targeted-retry.log` |
| Vitest：export、runs、confirm-dialog、settings-subscriptions | PASS，4 文件 109/109；输出在本轮命令结果中 |
| 前端 typecheck | PASS，退出码 0；日志 `build/qa-cycle-13/frontend-typecheck.log` |
| `capture-m2-cancel.mjs` | 未执行：脚本硬编码写 `docs/evidence/m2/`、构建默认 `build/engine/...`，并在系统临时目录创建及递归清理夹具，违反本轮限定写入位置。未改脚本绕过该边界。 |

两次 Go 初始命令因 cwd 位于仓库根目录，未进入 `engine` 模块而退出 1；失败日志保留在 `go-targeted.log` 与 `subscription-targeted.log`。随后按用户要求自动重试一次，仍因同一 cwd 问题失败；该次失败日志被正确模块运行的最终日志覆盖。最终正确复跑通过，过程如实记录，不计作产品测试失败。前端 Vitest 使用合成 fixture/mock。

## 其他范围与证据边界

- **运行取消/失败：** 本轮 Go `check` 与 API 定向测试通过，renderer runs 测试在 41 项范围内通过；但没有 Electron 壳 + 托管引擎 +真实 SSE/GET +取消清理联合运行证据。未验证真实 Electron 运行态确认、失败呈现、PID/端口/runtime 清理，因此这些项目为 NEEDS HUMAN，不得记 PASS。
- **内核归档：** 源码显示 packaged 布局由可执行文件解析到 `Resources/engine/ipcheck-engine` 后定位 `Resources/clash-kernel/<asset>`；archive 非空时安装失败不会转网络下载。Go kernel 定向测试通过。未运行当前 arm64 packaged app，未证明本机 Electron 最终布局和 Go 的 `os.Executable` 路径解析实际吻合；无效自定义 BinaryPath 阻断 archive 的问题见 P2。
- **订阅：** API 定向测试通过，覆盖刷新/导入/重复/空结果相关匹配用例；当前 WIP 另有非 Hy2 URI 解析测试。由于本轮测试过滤器按测试名匹配且未列出逐子测试清单，不据此声称每种协议都已运行。没有真实 Electron UI 刷新失败后的 React Query 缓存/旧结果失效端到端证据，也未连接真实订阅。源码/测试覆盖了失败保留旧数据等单元/API边界，仍以合成 fixture 为限。
- **确认框/键盘/遮罩：** 当前实现提供 `alertdialog`、`aria-modal`、名称/描述关联、取消初焦、Escape 取消、Tab/Shift+Tab 圈定及触发焦点恢复；本轮组件用例通过。真实 macOS VoiceOver 未听读，遮罩/焦点在真实 Electron 的表现未验收；不能将未听读记为 PASS。机器为 arm64 macOS 27.2.1。
- **导出/占位与真实记录：** UI/API专项测试通过，未访问真实凭据。未运行真实 Electron 剪贴板、文件权限与确认焦点联合流程，不扩展为系统级安全验收。

## 最终判定

本轮快照指纹复核通过；定向 Go、Vitest、前端 typecheck 均通过。发现一个尚未闭环的 P2 用户恢复性问题：存在但无效的自定义 mihomo 路径会挡住 bundled archive，设置页没有明确修复入口。Cycle 12 P1 前端确认逻辑已闭环。真实 Electron packaged、macOS VoiceOver 与运行取消/失败端到端证据仍缺失；在这些证据补齐前，本轮总体维持 **REVISE**，不代表发布或上线通过。
