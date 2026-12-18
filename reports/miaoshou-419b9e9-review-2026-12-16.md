# 妙手分级复审：IPCheck 冻结快照 419b9e9（2026-12-16）

## 0. 审前 / 审后指纹一致性

| 项目 | 审前 | 审后 | 结论 |
| --- | --- | --- | --- |
| HEAD | `419b9e9e22853d1b95117324bdb0984d0b9610c9` | `419b9e9e22853d1b95117324bdb0984d0b9610c9` | 一致 |
| Git tree | `6cc2a92be798474097c3ed53350ee3d12b6619eb` | `6cc2a92be798474097c3ed53350ee3d12b6619eb` | 一致 |
| qa-source-v1 | `c1ff8374b46a57ba710fdc9aa0e6599779e65c7e354a2284dbae9d6b4548a953` | `c1ff8374b46a57ba710fdc9aa0e6599779e65c7e354a2284dbae9d6b4548a953` | 一致 |
| 源文件数 | 547 | 547（missing=0） | 一致 |

- 工作区绝对路径：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`。
- qa-source-v1 使用仓库自带口径复算：`scripts/lib/qa_package_lib.mjs` 的 `captureQaSourceEvidence()`，审前、审后各一次，结果逐字节相同。
- 工作区在审前即存在 3 项未跟踪内容（非本任务产生，未修改、未删除）：`reports/opencode-comprehensive-review-35628cf-2026-12-12.md`、`reports/opencode-final-review-2026-12-12.md`、`scripts/evidence/fixtures/__pycache__/`。
- 审前确认没有由本任务启动的项目测试/构建进程；环境中有一条与本项目无关的长期 Playwright MCP 进程（PID 24249/24593），本任务未触碰。
- 全程只读：未修改源码、Git、既有报告或构建产物；唯一新增文件为本报告。

## 1. 结论摘要

- **BUG-ENG-STALE-01：CLOSED（关闭）**。成功刷新写回已使用 `errors.Is(err, store.ErrSubscriptionStale)` 并在 `refreshError` 上保留 `cause`；`RefreshSubscription` 直调入口可端到端传播该 sentinel；URL / Profile / 停用 / 删除并发矩阵与 scheduler「stale 不推进 `next_update_at`」均有生产代码 + 测试证据。
- **本轮未发现新的 P0 / P1 / P2 代码缺陷**。发现 6 项 P3 低风险问题（含 2 项文档/仓库卫生类）。
- **发行结论：不 APPROVE（不得上线）**。当前快照缺全量质量门禁、真实 Electron 端到端、Windows 实机 ACL 验收、签名公证与 VoiceOver/NVDA 证据，按门禁口径不能给出上线批准。
- **阶段结论：可有条件进入「发布候选验证阶段」**。该结论仅表示允许开始候选验证，不等于上线通过；P2 证据缺口必须纳入候选验收清单并闭环。

## 2. BUG-ENG-STALE-01 关闭论证

### 2.1 成功刷新写回 stale/CAS 使用 `errors.Is(store.ErrSubscriptionStale)` 且保留 cause —— 通过

- 生产代码：[subscriptions.go:632-641](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go#L632-L641)。`store.RefreshSubscriptionNodes` 返回错误后先 `errors.Is(err, store.ErrSubscriptionStale)`，再构造 `refreshError{status:409, code:"REFRESH_STALE", cause: err}`。
- CAS 实现：[store.go:1091-1101](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store.go#L1091-L1101)（事务内先校验 `id/url/enabled/revision`），[store.go:1108-1121](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store.go#L1108-L1121)（同事务内最终 UPDATE 再次 CAS，rows==0 同样返回 `ErrSubscriptionStale`）。
- cause 链：[subscriptions.go:473-485](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go#L473-L485)，`refreshError.Unwrap()` 返回 `cause`，`errors.Is` 因此可穿透包装。
- 失败路径的 stale 也走同一口径：[subscriptions.go:522-533](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go#L522-L533) 的 `recordRefreshFailure` 直接返回 `store.ErrSubscriptionStale`；[subscriptions.go:562-569](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go#L562-L569) 等在下载/HTML/解析/零节点分支均以 `errors.Is` 判定并转 `REFRESH_STALE`。

### 2.2 `RefreshSubscription` 端到端 `errors.Is` 可传播 —— 通过

- [subscriptions.go:770-782](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go#L770-L782) 是 scheduler 直调入口，原样返回 `refreshSubscription` 的错误，不经 HTTP 中间件，无二次包装丢失。
- 测试证据：`TestRefreshRace_URLModified`（[subscription_refresh_race_test.go:96-174](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscription_refresh_race_test.go#L96-L174)）对 `server.RefreshSubscription` 的返回错误断言 `errors.Is(refreshErr, store.ErrSubscriptionStale)`；`TestRefreshRaceHTTP409`（[subscription_refresh_race_test.go:375-487](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscription_refresh_race_test.go#L375-L487)）覆盖 URL/Profile/停用/删除四个 HTTP 分支，均断言 409 + `REFRESH_STALE`。

### 2.3 URL / Profile / 停用 / 删除并发矩阵、scheduler stale 不推进 `next_update_at` —— 通过

- 矩阵用例：URL 修改、停用、删除、失败路径编辑见 [subscription_refresh_race_test.go:96-373](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscription_refresh_race_test.go#L96-L373)；Profile/停用/删除/URL 的 HTTP 409 矩阵见同文件 375-487。
- scheduler 侧：[scheduler.go:253-262](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/scheduler/scheduler.go#L253-L262) 对 busy 保留到期、对 stale `continue` 不推进；[scheduler.go:268-293](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/scheduler/scheduler.go#L268-L293) 仅在非 stale 时重新读取快照并 CAS 推进。
- 端到端测试：`TestSchedulerRefreshStaleKeepsDue`（[subscription_refresh_serial_test.go:245-363](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscription_refresh_serial_test.go#L245-L363)）用真实 scheduler→API 接线，验证 stale 后 `next_update_at` 保持到期、旧响应不污染节点，第二次 Tick 重试成功才推进。
- 本轮实测：上述用例全部 PASS（见第 6 节命令与耗时）。

### 2.4 是否存在「只在测试里满足而生产路径未覆盖」—— 未发现

- guard 快照在真实 handler 中捕获（[subscriptions.go:544-545](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go#L544-L545)），测试通过公开 HTTP / `RefreshSubscription` 入口驱动，不依赖测试专用钩子。
- 事务与 CAS 位于 `store` 生产方法内，不是测试替身；`RefreshSubscriptionNodes` 同时覆盖前置 SELECT 与最终 UPDATE 两道 CAS。
- 残余不足（非「测试专用」问题，而是分支断言强度问题）：停用/删除/失败路径用例主要断言状态与文案，未逐一断言 `errors.Is(..., ErrSubscriptionStale)`。详见 4.1 EVD-ENG-01。

## 3. 分类统计

| 分类 | P0 | P1 | P2 | P3 | 小计 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 已确认代码缺陷 | 0 | 0 | 0 | 6 | 6 |
| 待证据风险 | 0 | 0 | 6 | 1 | 7 |
| 已排除项 | 0 | 0 | 0 | 0 | 0（另列 6 项排除说明） |
| 正式发行门禁（证据缺口） | 0 | 4 | 2 | 0 | 6 |

> 「已排除项」不是缺陷计数，故不计入 P 级数；其下 6 条为复核后明确排除的怀疑项。

## 4. 已确认代码缺陷

### P3-01 失败落库的非 stale 写错误被丢弃，注释与实现不符

- 位置：[subscriptions.go:562-570](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go#L562-L570)。
- 证据：注释写「存储写失败，但仍返回原下载错误（cause 保留 recordErr）」，但实际 `return ..., downloadRefreshFailure(err)`，`recordErr` 未进入任何返回错误的 `cause`。HTML/解析/零节点分支同样只记日志后落入普通错误响应。
- 影响：不影响刷新成败语义与 stale 判定；仅在「记录 last_error 的写库失败」这一罕见路径丢失结构化诊断细节（日志仍有 error）。
- 最小修复/验收：要么把 `downloadRefreshFailure` 增加 `cause` 字段并传入 `recordErr`，要么修正注释为「记录日志后返回原错误」。验收：补一条 store 写失败注入测试，断言返回错误链含底层写错误或至少断言日志字段。

### P3-02 确认框关闭归焦在触发元素已卸载时无回退目标

- 位置：[confirm-dialog.tsx:47-57](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/components/confirm-dialog.tsx#L47-L57)。
- 证据：`node?.isConnected` 为假时直接跳过 `.focus()`，焦点落到 body；备份恢复、路由切换或输入框被重渲染移除时会出现。
- 影响：低风险可用性问题；屏幕阅读器/键盘用户可能短暂失去上下文。
- 最小修复/验收：无触发元素时回退到对话框宿主容器或页面主区域（带 `tabindex="-1"`）；验收：jsdom 中断言关闭后 `document.activeElement` 不为 `body`。

### P3-03 受版本控制的重复测试副本

- 位置：`engine/frontend/src/components/subscription-edit-fix.test.tsx`（130 行，SHA-256 `6295d9a0…db22`）与 `frontend/src/components/subscription-edit-fix.test.tsx`（54 行，SHA-256 `e41c277c…2780`）。
- 证据：`git ls-files` 显示前者被跟踪；`engine/frontend/` 不在 `QA_SOURCE_PATHS` 内，故不参与 qa-source-v1 指纹。
- 影响：测试漂移风险（两份同名不同内容用例，其中一份不会被常规 vitest 运行）；不影响构建产物。
- 最小修复/验收：确认无用后删除该副本（需另行授权修改 Git/源码，本任务未执行）；验收：`git ls-files | rg '^engine/frontend/'` 为空。

### P3-04 `RunsPage` 重复注释块

- 位置：[RunsPage.tsx:439-442](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/RunsPage.tsx#L439-L442)。
- 证据：同一段「引擎侧已保证运行中 results 是 []……」注释连续出现两次。
- 影响：纯可读性，无行为影响。
- 最小修复/验收：删除重复一行注释。

### P3-05 Windows ACL 注释笔误

- 位置：[store_acl_windows.go:54](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store_acl_windows.go#L54)。
- 证据：注释中出现「宽 ACL」混合中英文。
- 影响：纯文档。
- 最小修复/验收：改为「过宽的 ACL」等中文表述。

### P3-06 SSE `Last-Event-ID` 接受负数

- 位置：[runs.go:681-687](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/runs.go#L681-L687) 经 `atoiDefault` 解析。
- 证据：`fmt.Sprintf("%d")` 语义允许 `-1`，会重放全部历史事件；查询参数与请求头同时存在时后者覆盖前者。
- 影响：低风险输入校验与重放逐窗口；无安全后果（仅本地 SSE）。
- 最小修复/验收：拒绝 `<0`，或统一以请求头优先并忽略非法值；验收：新增 `-1`/`abc` 用例断言按 0 处理且不 panic。

## 5. 待证据风险

### P2 EVD-ENG-01 stale 分支断言强度与真实进程端到端证据不足

- 位置：[subscription_refresh_race_test.go:176-301](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscription_refresh_race_test.go#L176-L301)（停用/删除用例未断言 sentinel）、[subscription_refresh_race_test.go:303-373](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscription_refresh_race_test.go#L303-L373)（失败路径仅断言文案包含）。
- 影响：生产代码已覆盖，但自动化无法阻止未来回归时把 sentinel 降级成普通错误；也没有真实独立 engine 进程 + 阻塞订阅源 + 强杀的端到端复验。
- 最小修复/验收：为四个分支补 `errors.Is(..., store.ErrSubscriptionStale)`；在候选阶段用独立 engine 进程复现 URL/停用/删除交错并记录 SHA 绑定证据。

### P2 EVD-RUN-01 取消确认断流与终态交错只有单元级防护

- 位置：[RunsPage.tsx:384-431](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/RunsPage.tsx#L384-L431)。
- 证据：确认期间用最新 `stream.job` 校验终态，无法确认时交由服务端 409（[runs.go:642-653](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/runs.go#L642-L653)）。未打开对话框时任务恰好终态、或确认期间发生 A→B 切换的场景无真实浏览器轨迹。
- 影响：可能出现「确认了一个已不在当前视图的任务」或提示滞后；不会造成数据损坏（服务端仍会校验）。
- 最小修复/验收：真实 Electron + 断流脚本，记录打开确认→任务完成→确认 的焦点、提示与服务端响应；必要时在 A→B 切换时结算/关闭旧确认框。

### P2 EVD-SSE-01 Last-Event-ID / A→B→A / 补写持久化证据缺口

- 位置：[frontend/src/api/runs.ts:231-283](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/api/runs.ts#L231-L283)、[runs.test.ts:275-324](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/api/runs.test.ts#L275-L324)、[runner.go:2056-2092](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/check/runner.go#L2056-L2092)。
- 证据：现有用例覆盖 A→B、断线 `Last-Event-ID` 续传、空闲超时；**没有 A→B→A 用例**，也没有前端 `retryPersist` 的用例（全仓搜索仅 `RunsPage.tsx` 调用与 API 定义）。后端 `RetryPersist`/持久化失败有测试（[persistence_failure_test.go:275](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/check/persistence_failure_test.go#L275) 起）。
- 影响：切页回退时旧事件理论上被 `forId`/abort 双重拦截（[runs.ts:472-505](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/api/runs.ts#L472-L505)），但缺少回归钉；补写成功后的 UI 合并路径（[RunsPage.tsx:620-642](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/RunsPage.tsx#L620-L642)）无测试。
- 最小修复/验收：补 A→B→A 与 `retryPersist` 成功/409/503 用例；候选阶段用真实 Electron 断网重连验证事件不重复、不串任务。

### P2 EVD-SET-01 设置跨页 / 评分部分成功 / 恢复焦点 / LAN 失败仅有 jsdom 证据

- 位置：[SettingsPage.tsx:187-248](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/SettingsPage.tsx#L187-L248)、[settings-engine.test.tsx:352-474](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/settings-engine.test.tsx#L352-L474)、[m5.go:904-919](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/m5.go#L904-L919)。
- 证据：跨页保存、撤销、阈值成功后权重失败重试不重复写均有单测且本轮通过；LAN 失败可见性在 [restore_lan_sync_test.go:183-254](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/restore_lan_sync_test.go#L183-L254) 与 [subscriptions_security_test.go:347-362](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions_security_test.go#L347-L362) 覆盖，但恢复场景的「端口冲突」并未确定性地制造失败（该用例只断言 applied/error 自洽）。
- 影响：行为逻辑可信度高，但缺真实 Electron 页面矩阵、键盘轨迹与确定性 LAN 失败注入。
- 最小修复/验收：用分发服务的故障注入接口（如不可用端口）稳定触发 `lanApplyError`；候选阶段执行真实 Electron 设置页矩阵并录制焦点轨迹。

### P2 EVD-WIN-01 Windows 首次建库 ACL 未经实机验证

- 位置：[store_acl_windows.go:42-84](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store_acl_windows.go#L42-L84)、[store_acl_first_open_test.go:17-142](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store_acl_first_open_test.go#L17-L142)、[store_acl_windows_test.go:19-429](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store_acl_windows_test.go#L19-L429)。
- 证据：windows build-tag 测试覆盖 DB/WAL/SHM 的 DACL、目录继承、凭据安全与重复开关；本轮仅做 `GOOS=windows GOARCH=amd64 go vet ./internal/store ./internal/kernel` 静态检查（通过），macOS 无法执行 windows 测试。
- 影响：owner/DACL/ACE/protected 是否真机成立未知；Electron 托管与 Go 直启两种默认 data 目录入口未分别实测；并发首开与强杀持锁恢复未实测。
- 最小修复/验收：在 Windows 实机以两个入口分别建库，导出 `icacls`/SDDL 与 protected 位；多进程并发首开；强杀持锁进程后复开。SHA 绑定候选包。

### P2 EVD-ENG-04 退出顺序与强杀恢复仅有 macOS 证据

- 位置：[shutdown_pressure_test.go:10-136](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/check/shutdown_pressure_test.go#L10-L136)。
- 证据：ENG-04（Shutdown 取消独占刷新、等待释放、阻止新独占、幂等）用例本轮随 `go test ./internal/check` 通过，但仅 macOS；真实独立 engine 进程的退出顺序、Windows 进程树清理与强杀恢复未验证。
- 影响：退出/崩溃路径的锁与 WAL 恢复行为可能平台相关。
- 最小修复/验收：候选阶段在 Windows/macOS 各跑一次独立进程强杀实验并比对。

### P3 EVD-DOC-01 README 未描述并发与重连语义

- 位置：[README.md:13](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/README.md#L13)、[README.md:21](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/README.md#L21)。
- 证据：功能描述正确但未提「刷新期间编辑会丢弃旧结果」「SSE 断线按 Last-Event-ID 续传、补写可重试」。行为与实现一致，无冲突，仅为可发现性缺口。
- 影响：低。
- 最小修复/验收：候选文档更新时补充两句语义说明；或维持现状并接受。

## 6. 已排除项（复核后不成立 / 已被覆盖）

1. **CAS 只看 revision 是否会漏判**：不会。`RefreshSubscriptionNodes` 前置与最终 UPDATE 均校验 `id + url + enabled + revision`（[store.go:1091-1121](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store.go#L1091-L1121)）；名称/Profile/Cron 的修改都会递增 revision，故一样触发 stale。
2. **stale 被误判为普通失败并推进 `next_update_at`**：不成立。scheduler 先判 busy 再判 stale，二者都 `continue`（[scheduler.go:253-262](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/scheduler/scheduler.go#L253-L262)），且有端到端测试。
3. **删除订阅后旧刷新复活数据**：不成立。删除在同一事务移除订阅与 profile（[store.go:685-719](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store.go#L685-L719)），CAS 前置 SELECT 无行即 stale；测试 `TestRefreshRace_Deleted` 通过。
4. **失败状态写回污染新配置**：不成立。`MarkRefreshFailed` 以 `url/enabled/revision` 为 guard（[store.go:1062-1078](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store.go#L1062-L1078)），失败用例 `TestRefreshRace_FailureAfterEdit` 验证 `last_error` 不写。
5. **问题 04（订阅本体与请求配置事务）回归**：不成立。`UpdateSubscriptionWithSettings` 单事务实现（[store.go:1438-1479](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store.go#L1438-L1479) 起），正常路径与 trigger 注入回滚用例均通过。
6. **README/文档与行为冲突**：未发现。README 对 Windows 适配限制、ACL 文件（`engine/internal/export/fs_windows.go`、`engine/internal/store/store_acl_windows.go`）的描述与实际文件及测试一致。

## 7. 正式发行门禁

以下为本轮证据边界，**任一未闭环即维持「不 APPROVE」**：

| 级别 | 门禁项 | 当前状态 |
| --- | --- | --- |
| P1 | 全量质量门禁（typecheck/build/全量 Vitest/全量 Go test/预算） | 本轮仅定向测试，未运行全量；不构成通过证据 |
| P1 | 真实 Electron 端到端（取消交错、SSE 重连、设置矩阵） | 缺失，仅 jsdom/Go 单测 |
| P1 | Windows 实机验收（ACL owner/DACL/ACE/protected、并发首开、强杀恢复、Electron/Go 两入口） | 缺失，仅交叉静态检查 |
| P1 | 签名与公证（notarization） | 无任何证据 |
| P2 | VoiceOver / NVDA 读屏证据（accessible name、焦点、checked、错误播报） | 缺失 |
| P2 | 安装 / 升级 / 回退与目标机验证 | 缺失 |

> 结论边界：本报告只对冻结快照 `419b9e9` / tree `6cc2a92` / qa-source-v1 `c1ff8374…` 负责；不代表任何后续提交或上线批准。

## 8. 本轮执行的验证命令与结果

| 命令 | 耗时 | 结果 |
| --- | --- | --- |
| `node --input-type=module -e "…captureQaSourceEvidence(process.cwd())…"`（审前/审后） | <1s | head/tree/qa-source-v1 三项一致，547 文件，missing=0 |
| `cd engine && go test -count=1 ./internal/api` | 9.2s | ok（7.2s 包耗时），0 失败，0 重试 |
| `cd engine && go test -count=1 ./internal/scheduler ./internal/store ./internal/check` | 30.8s | ok，0 失败，0 重试 |
| `GOOS=windows GOARCH=amd64 go vet ./internal/store ./internal/kernel` | 约数秒 | 通过（含 _test.go 类型检查），未执行 windows 测试 |
| `go test -count=1 -v ./internal/api -run 'RefreshRace\|SchedulerRefreshStale\|Issue04'` | 3.5s | 9 个顶层用例 + 4 个 HTTP 子用例全部 PASS |
| `node_modules/.bin/vitest run frontend/src/api/runs.test.ts frontend/src/pages/settings-engine.test.tsx` | 4.2s | 42 tests passed，0 失败 |
| `node_modules/.bin/vitest run frontend/src/pages/runs-page.test.tsx` | 4.4s | 37 tests passed，0 失败 |

- 无失败重试；未运行全量构建、未打包、未安装。
- 测试产生的缓存写入既有忽略目录，工作区 `git status` 审后仅保留审前既存的 3 项未跟踪内容。

## 9. 下一步建议（最小批次）

1. **候选验证前置（必须）**：在冻结候选 + 停写回执 + SHA 清单下，补 P1 门禁：全量质量门禁、真实 Electron、Windows 实机、签名公证。
2. **小补丁批次（可并行）**：修 P3-01/P3-02/P3-06，补 P2 测试钉（stale 分支 sentinel、A→B→A、`retryPersist`、确定性 LAN 失败注入），清理 P3-03 重复测试副本与 P3-04/P3-05 文档笔误。每批单独提交、单独复验，不外推全量通过。
3. **候选阶段证据**：按 EVD-RUN-01 / EVD-SSE-01 / EVD-SET-01 / EVD-WIN-01 / EVD-ENG-04 逐项留存可复核证据（命令、日志、SHA、截图/轨迹），并明确「合成 Chromium 不能替代真实 Electron」。
4. **放行判断**：仅当第 1 项全部闭环且无新增 P0/P1/P2 缺陷时，方可讨论上线；本报告不授予该结论。
