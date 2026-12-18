# IPCheck P3 修复后妙手复审（2026-12-16）

## 0. 范围与快照

本次为当前本地主检出未提交 WIP 的只读复审，不把 WIP 表述为已提交或冻结候选。未使用真实用户数据；未修改源码、Git、既有报告或构建产物。唯一由本次任务新增的文件是本报告。

| 项目 | 审前 | 审后 | 结论 |
| --- | --- | --- | --- |
| HEAD | `419b9e9e22853d1b95117324bdb0984d0b9610c9` | `419b9e9e22853d1b95117324bdb0984d0b9610c9` | 一致 |
| HEAD tree | `6cc2a92be798474097c3ed53350ee3d12b6619eb` | `6cc2a92be798474097c3ed53350ee3d12b6619eb` | 一致 |
| qa-source-v1 | `7fdc69a7e282c07110ea6d644c4109ca8b253b9c5b7f652c35beb29bec072e18` | 同左 | 一致，548 个源文件，missing=0 |
| `git diff --binary` SHA-256 | `28195c4ddac3de0feb3b571217794cc1b61c9eb53fa135f3d264c10e46713ad1` | 同左 | 一致 |

审前 `git status --short --untracked-files=all` 记录 12 项 tracked 修改/删除，以及未跟踪的 confirm-dialog 新测试、3 份既存报告和 1 个 `.pyc` 缓存。审后状态完全相同；没有审查期间源码/Git变化。未跟踪文件 SHA-256：`frontend/src/components/confirm-dialog.test.tsx` `f0190fb54b34a7a6d3d951280bd99fe39dadf3784911b75adb1e4d9399a665d0`；既存报告及缓存哈希分别记录于审前工具输出，未改动。

## 1. 结论摘要

- 上一轮 P3-01 至 P3-06 的生产修复方向与最小修复目标一致：失败落库不覆盖原错误语义、焦点回退、重复测试副本删除、重复注释清理、ACL 笔误、SSE 非负 offset 处理。未发现错误隐藏或生产行为回退的新证据。
- EVD-ENG-01 补了失败 stale 分支的 sentinel 断言；EVD-SSE-01 已补 A→B→A 与 retryPersist 成功/409/503 用例，但 retryPersist UI 断言仍较弱，列为 P3 证据风险。P3-01 新测试未真正验证所声称的组合失败路径，列为 P3 证据风险。
- 本次未发现新的 P0-P2 代码缺陷。**代码批次可进入候选验证**，仅指可进入下一阶段验证，不代表该 WIP 已冻结、已提交或正式发行可批准。
- **正式发行不批准**：签名公证、真实 Electron、Windows 实机、VoiceOver/NVDA、安装/升级/回退及全量质量门禁仍未完成。

## 2. 分类统计

| 分类 | P0 | P1 | P2 | P3 | 小计 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 已确认代码缺陷 | 0 | 0 | 0 | 0 | 0 |
| 待证据风险 | 0 | 0 | 0 | 2 | 2 |
| 已排除项 | 0 | 0 | 0 | 0 | 0（列 6 项） |
| 正式发行门禁 | 0 | 4 | 2 | 0 | 6 |

## 3. 逐项验证

### P3-01 失败落库语义

**实现结论：通过。** `subscriptions.go` 对下载、HTML、解析、零节点的失败状态写回均保留 stale 分支（`errors.Is` 后转 `REFRESH_STALE`）；非 stale 写失败仅由 `recordRefreshFailure` 记录日志，响应仍采用原始下载/HTML/解析/NO_NODES 语义，不把 `STORE_ERROR` 冒充成主要失败。该选择不算隐藏真正的主要错误，因为数据库写错误有日志，但此分支没有独立响应错误链。

**测试结论：证据不足，P3。** `TestRefreshFailureWriteFailureKeepsDownloadError` 关闭 Store 后调用 `recordRefreshFailure`，再单独调用纯映射 `downloadRefreshFailure`。注释已经说明 Store 关闭导致 `GetSubscription` 先失败，因此测试没有走过“已成功读取订阅、下载失败、MarkRefreshFailed 非 stale 写失败”的 handler/业务路径。测试没有因为关闭 Store 而失效到误报通过，但其标题和组合语义暗示强于实际覆盖。最小动作：采用可控 Store seam/故障注入，在读成功后仅让失败状态 UPDATE 失败，驱动公开刷新入口并断言外部错误码仍为原下载错误、同时确认记录写错误日志；若暂不加 seam，应将测试名/注释收窄为两个独立单元性质，不能将其计作组合场景验收。

### P3-02 ConfirmDialog 回焦

**实现结论：通过。** `settle` 先清 `pendingRef`，再 `flushSync` 提交卸载，最后 resolve 并调用 `restoreFocusAfterClose`。helper 先保留仍可操作的当前焦点，再检查上层对话框/隔离状态，再尝试原触发器，最后回退到 `#main-content`。触发元素在打开期间卸载时，helper 会拒绝已断开的节点并回退；正常触发元素仍连接时可回焦。三个 hook 使用点为 ExportPage、SettingsPage、RunsPage，未发现接口或生产行为回退。

测试覆盖正常回焦与触发器卸载后回到主内容。无 `#main-content` 的测试只断言 activeElement 存在；在 jsdom 中 `document.body` 同样满足，不能证明 helper 注释中的“合法且不落已卸载节点”以外的回退保证。helper 对无安全落点返回 `nowhere`，焦点可能留在 body，这是既有共用策略而非此补丁回归。候选验证应补真实 Electron/浏览器检查，尤其模态层注册与 flushSync 后的焦点顺序。

### P3-03 / P3-04 / P3-05

- P3-03：`engine/frontend/src/components/subscription-edit-fix.test.tsx` 已从版本控制删除，符合移除不纳入 QA 路径的重复测试副本的最小范围。
- P3-04：`RunsPage.tsx` 重复注释已移除，没有行为差异。
- P3-05：Windows ACL 注释由错误的混合语句改为 `too-broad ACL`，仅文案变化。

### P3-06 SSE Last-Event-ID

**通过。** `nonNegativeAtoi` 基于 `atoiDefault`，负数回退到 fallback，非法值也回退。请求头先解析，非空查询参数再解析并覆盖：有效查询值覆盖请求头；无效查询值沿用已解析的请求头；无效/负请求头先回到 0。测试覆盖负/非法头、负查询、非法查询沿用头、头优先。该优先级与实现及注释一致。当前测试以短暂等待后取消 SSE 流来观察历史事件，存在时序脆弱性但定向 API 测试通过；可后续改为确定性屏障，不构成本轮代码缺陷。

### EVD-ENG-01 sentinel / errors.Is

**通过。** 新增失败路径 Profile 修改、停用、删除矩阵直接调用 `RefreshSubscription`，依次断言 `errors.Is(refreshErr, store.ErrSubscriptionStale)`、`errors.As(..., *refreshError)` 和 `REFRESH_STALE`。`refreshError.Unwrap()` 返回 cause；失败状态写回 stale 分支把 store sentinel 包入 cause，因此断言实际穿透 API 业务错误包装，而非仅测试 Store。成功写节点 stale 路径原有测试也增加 `errors.Is` 断言。

### EVD-SSE-01 retryPersist 测试强度

**已有行为证据，但仍有 P3 待证据风险。** 页面测试 200 例通过 `persistencePending` 告警出现/消失与按钮消失间接表明状态更新；但没有显式断言匹配的 POST 确实发出，也没有检查请求体/响应结果与 `state.runs` 刷新调用。测试未用延迟响应稳定观察 pending 区间，也未断言按钮 `disabled`；仅等待“保存中…”再等待消失不能证明禁用。409/503 仅寻找通用“操作未完成”并断言最近 `div` 有足够长文本，不能确认反馈包含服务端具体错误或 pending 仍保留。最小动作：计数/断言对应 POST 与请求参数；用 deferred 响应在请求未完成期间断言按钮 disabled/文案；成功后断言任务状态刷新且 pending 消失；409/503 断言具体错误文本、pending 与可重试状态。

### README 与实现

**通过。** “刷新进行中编辑会丢弃本次旧结果”对应刷新快照 CAS 与 stale 返回；“SSE 断线按 Last-Event-ID 断点续传”与事件订阅 offset 实现一致；“终态结果未落库时可标记持久化待确认并重试补写”对应 `persistencePending` 与 retry API。README 没有声称重试必然成功或覆盖未实现行为。

### 类型、lint、格式

- `git diff --check`：通过，无尾随空格/补丁空白问题。
- `gofmt -d`（改动 Go 文件）：无输出，通过。
- ESLint（改动前端文件）：通过，无诊断。
- `tsc -p frontend/tsconfig.json --noEmit`：通过，无诊断。

## 4. 已排除项

1. confirm-dialog 关闭焦点先于 React 卸载恢复：`flushSync` 明确保证同步提交后才恢复，不成立。
2. 触发器在确认框打开期间被卸载仍强行聚焦：`isFocusTarget` 会检查 `isConnected`，不成立。
3. confirm-dialog 移除局部 cleanup 会造成正常调用点不回焦：正常仍可操作的触发器由统一 helper 回焦，测试通过。
4. SSE 请求头/查询参数优先级无意改变：代码和测试均维持非空查询参数覆盖请求头、非法查询保留头值的旧优先级。
5. `errors.Is` 只断言底层 Store 而没有 API 包装：`refreshError.Unwrap` 传递 cause，集成矩阵断言通过。
6. README 超出实现承诺：未发现不一致。

## 5. 正式发行门禁（未关闭）

| 级别 | 门禁 | 状态 |
| --- | --- | --- |
| P1 | 全量 typecheck/build/Vitest/Go test 与预算 | 未运行，本轮定向测试不替代全量门禁 |
| P1 | 真实 Electron 端到端与窗口/焦点/SSE 轨迹 | 未完成 |
| P1 | Windows 实机 ACL、并发首开、强杀恢复及两种启动入口 | 未完成 |
| P1 | 签名与公证 | 未完成 |
| P2 | VoiceOver / NVDA 实机读屏与播报证据 | 未完成 |
| P2 | 安装、升级、回退及目标机验证 | 未完成 |

## 6. 本轮命令与结果

| 命令 | 结果 |
| --- | --- |
| `git status --short --untracked-files=all`、HEAD/tree 与补丁 SHA 复核 | 审前后状态一致；HEAD/tree/patch SHA 一致 |
| `node --input-type=module -e "import {captureQaSourceEvidence} from './scripts/lib/qa_package_lib.mjs'; ..."` | qa-source-v1 `7fdc69a7…072e18`，548 文件，missing=0；审前审后相同 |
| 在 `engine` 模块目录执行 `go test -count=1 ./internal/api` | PASS（8.421s），0 失败、0 重试 |
| `./node_modules/.bin/vitest run frontend/src/components/confirm-dialog.test.tsx frontend/src/api/runs.test.ts frontend/src/pages/runs-page.test.tsx` | PASS，3 files / 56 tests，0 失败 |
| `eslint` 对 5 个相关前端文件 | PASS，0 诊断 |
| `tsc -p frontend/tsconfig.json --noEmit` | PASS，0 诊断 |
| `gofmt -d` 对 6 个 Go 改动文件 | PASS，无差异 |
| `git diff --check` | PASS，无输出 |

首次 Go 测试与 gofmt 尝试从仓库根运行，因模块文件位于 `engine/go.mod` 而失败（`go: cannot find main module` / 相对路径不存在）；随后在 `engine` 模块目录重跑成功。无测试失败重试。未运行全量测试、构建或真实桌面验收。

## 7. 最小后续动作

1. 将 retryPersist 测试改为确定性 deferred 请求，并显式断言 POST、请求参数、pending/disabled、成功刷新及 409/503 具体反馈。
2. 对 P3-01 用可控写失败注入覆盖完整刷新路径；若无 seam，明确收窄测试命名和结论，避免把两个独立单元断言记为集成覆盖。
3. 进入候选验证前，先取得冻结候选、停写回执及 SHA 清单，再逐项关闭第 5 节发行门禁；该报告不授予上线批准。
