# IPCheck 2026-12-15 妙手首审总报告

## 一、结论

审查基线为 Git `HEAD 0a686489a9742eace5991c960db2d1b52ffdbac2`，qa-source-v1 为 `20f7d4fc6716dca532e0621830a419b0ef2140ec3138e013116ddd7b4390022e`。当前主树存在并行修复，本报告的源码定位均以 `git show HEAD:<相对路径>` 为准，不以工作树改动替代基线。

**Verdict：REVISE / NEEDS HUMAN，不能签署发行通过。** 基线实测已确认取消目标错位、RunsPage 确认框键盘行为缺失、设置跨页误保存/并发写放大、评分部分成功重试语义、恢复未确认即 POST 等问题。INT-07 的导出闭包线索已排除。ENG-01/02/03 仍只有静态缺口，须完成屏障实验后才能定性。Windows 仍为预览；真实 macOS 签名、公证、候选包及目标机证据缺失，代码检查不能等同发布证据。

## 二、覆盖矩阵

| 范围 | 已覆盖证据 | 当前边界 |
|---|---|---|
| 页面、主题、窗口尺寸 | `reports/miaoshou-initial-2026-12-15.md` 的原生窗口矩阵及现有自动化 | 非本轮重新生成；不替代真实发行包验收 |
| Runs 取消/离线对话框 | 真实 macOS arm64 workspace-build fixture，含焦点、Tab、Esc、跨任务序列 | 已确认行为缺陷；需修复后真实 Electron 回归 |
| 设置跨页保存/评分写入 | `before-settings-transition.json`，qa-source-v1 fixture | 已确认；需覆盖修复后的请求数、payload 和失败反馈 |
| 备份恢复 | 同一设置 fixture；HEAD 的 `m5.go` 恢复入口 | 已确认缺少二次确认/重复提交保护；运行时 LAN 应用仍待独立屏障验证 |
| SSE 任务切换 | 静态代码链路 | INT-02 仍待 A→B→A 延迟回调实测 |
| 订阅刷新、定时推进、恢复运行态 | Go 静态调用链 | ENG-01/02/03 待屏障测试，不得记为 PASS |
| Windows ACL、WAL/SHM/lock | HEAD 中 Windows ACL 代码审查 | Windows 为预览；无 Windows 实机/VM 证据 |
| 构建、签名、公证、安装升级回退 | 发布清单和代码 | 没有真实签名公证及目标机证据，发行缺口未关闭 |
| VoiceOver/NVDA | 未执行 | Chromium/DOM 证据不能替代读屏证据 |

## 三、统计口径

每个 ID 只计一次；“已确认”表示本轮 fixture 或代码与确定性证据已经证明实际行为，“待复现”表示静态风险仍需屏障/动态实验，“排除”不计入缺陷合计，“发行证据缺口”单独统计，不冒充代码缺陷。

| 分类 | P0 | P1 | P2 | P3 | 合计 |
|---|---:|---:|---:|---:|---:|
| 已确认 | 0 | 2 | 4 | 0 | 6 |
| 待复现/待屏障 | 0 | 4 | 1 | 0 | 5 |
| 排除 | 0 | 0 | 1 | 0 | 1 |
| 发行证据缺口 | 0 | 1 | 1 | 0 | 2 |

已确认 ID：`INT-01`、`INT-03`、`INT-05`、`INT-06`、`INT-07`、`INT-08`。待复现/待屏障 ID：`INT-02`、`ENG-01`、`ENG-02`、`ENG-03`、`ENG-04`（ENG-04 为退出压力覆盖项，不能据静态反证关闭）。排除 ID：`INT-07-export-closure`（仅作说明 ID，不与已确认的 RunsPage `INT-07` 混淆；原专项报告已明确导出闭包排除）。发行证据缺口：`RLS-001`、`RLS-003`。`RLS-002` 不再按 README:54 的“拒绝保存”表述计数，见下文。

## 四、已确认问题

### INT-01｜P1｜取消确认可误取消 B

- **文件/行号：** 基线 [frontend/src/pages/RunsPage.tsx](../frontend/src/pages/RunsPage.tsx):548-559、1303-1308。
- **复现：** A running 时打开取消确认；令 A 终态、B 接任 active；点击确认。`before-transition.json` 记录实际 `POST /api/v1/runs/run_B/cancel`。
- **影响：** 用户确认的是 A，实际可能取消 B，属于关键任务控制错误。
- **根因：** 确认框只保存布尔状态，确认时读取随列表/SSE 变化的 `activeRunId`，没有绑定打开时的 run ID。
- **修复：** 打开确认时冻结 A 的 ID，文案展示标识；确认时仅允许取消该 ID 且仍为 running，否则提示状态已变化。
- **验收：** A→B 交错下请求只能指向 A 或明确拒绝；B 永不收到取消请求；覆盖失焦、按钮和 Esc。
- **专项细节：** [interaction](miaoshou-interaction-2026-12-15.md#int-01--p1--取消确认可能指向确认时以外的活跃任务已确认代码竞态尚未动态复现)。

### INT-03｜P2｜RetryPersist 失败状态无前端闭环

- **文件/行号：** 基线 `engine/internal/check/runner.go:1908-1959`、`engine/internal/api/runs.go:652-668`；前端 `frontend/src/api/runs.ts:28-49`。
- **复现：** 注入终态写入失败，得到 `persistencePending=true`；打开运行记录。`before-settings-transition.json` 同时证明失败重试场景下 UI 仍进行后续写入，不能将一次操作概括为完整成功。
- **影响：** 结果可能只在内存，进程退出后丢失；用户无可见恢复入口。
- **根因：** 后端保留 retry snapshot，但 contracts/API 客户端和页面没有消费 pending 状态或 retry-persist 操作。
- **修复：** 将 pending 纳入契约和页面；显示未落库状态，提供受限重试及明确错误反馈。
- **验收：** 失败、成功重试、重复重试、引擎关闭、404 全部有确定状态；历史查询与数据库结果一致。
- **专项细节：** [interaction](miaoshou-interaction-2026-12-15.md#int-03--p2--retrypersist-后端可重试但前端缺少可见合同操作入口已确认)。

### INT-05｜P2｜跨页草稿被误保存或重置

- **文件/行号：** 基线 `frontend/src/pages/SettingsPage.tsx:93-190`。
- **复现：** 在一页保留草稿，切到另一页保存或重置；fixture 记录跨页保存后运行时写入/草稿计数为 12，而基线期望为 4，证明保存范围与并发写行为不符合预期。
- **影响：** 未编辑页的旧草稿可能被静默持久化或被重置丢失。
- **根因：** 单一 edits 跨 tab 保留，submit 合并全部五组 draft；dirty/reset 却按当前页或全量不一致处理。
- **修复：** 按设置分组提交 PATCH，或统一 dirty 并在跨页/重置前确认；避免重复/放大的并发写。
- **验收：** 逐页核对 dirty、payload、请求数和保存后值；并发变更不得覆盖未编辑字段。
- **专项细节：** [interaction](miaoshou-interaction-2026-12-15.md#int-05--p2--设置跨页改动被保存重置的目标范围与当前页不一致已确认)。

### INT-06｜P2｜评分双写部分成功语义不一致

- **文件/行号：** 基线 `frontend/src/pages/SettingsPage.tsx:170-190`、`frontend/src/components/settings-panels.tsx:339-345`。
- **复现：** 令门槛写入成功、权重写入失败；`before-settings-transition.json` 记录 `thresholdWrites: 2` 和 partial 权重失败。
- **影响：** 用户看到统一“保存失败”，但门槛已写入；再次提交可能重复写门槛或覆盖状态。
- **根因：** 两个独立请求顺序执行，没有事务或分阶段结果反馈；异常统一 catch。
- **修复：** 原子接口，或分别确认/反馈/重试，仅重试失败部分并 refetch 基线。
- **验收：** 成功/失败组合下请求计数、dirty、输入值和提示均准确；重试不得重复成功写。
- **专项细节：** [interaction](miaoshou-interaction-2026-12-15.md#int-06--p2--评分阈值先保存设置后保存部分成功可能造成表单与服务端不一致已确认顺序错误情形待动态复现)。

### INT-07｜P2｜RunsPage 自绘确认框缺少焦点/Esc 管理

- **文件/行号：** 基线 `frontend/src/pages/RunsPage.tsx:1239-1315`。
- **复现：** 打开离线或取消确认框，按 Tab/Shift+Tab、Esc；fixture 记录 `initialFocus:false`、全部 Tab 断言为 false、`escClosed:false`。
- **影响：** 键盘用户可离开模态范围，Esc 无法退出，关闭后焦点归还也未建立。
- **根因：** 自绘 dialog 没有 focus trap、初始焦点、Esc handler、关闭归焦或背景 inert。
- **修复：** 复用统一 dialog/focus 控制器，绑定目标控件和关闭语义。
- **验收：** 真实 Electron 记录初始焦点、正反向 Tab、Esc、关闭后焦点和背景不可操作。
- **专项细节：** [interaction](miaoshou-interaction-2026-12-15.md#int-07--p2--runs-page-离线取消弹窗缺少焦点管理与-esc-关闭已证实)。

### INT-08｜P1｜备份恢复未确认即发 POST，且缺少在途保护

- **文件/行号：** 基线 `frontend/src/pages/SettingsPage.tsx:193-209`、`frontend/src/components/settings-panels.tsx:476-509`。
- **复现：** 选择备份文件，尚未出现/完成覆盖确认即触发恢复；fixture 记录 `restoreBeforeConfirm:1`、`confirmVisible:false`，并确认流程未达到通过条件。
- **影响：** 整份设置、门槛、定时任务可能被覆盖；重复选择/双击还可能产生重复恢复请求。
- **根因：** file input change 直接调用 restore mutation，没有二次确认和 pending guard。
- **修复：** 先解析校验并展示影响范围，再由用户明确确认；确认前不发写请求，在途禁用并忽略重复提交。
- **验收：** 取消请求数为 0；确认后只发 1 个请求；成功、JSON/结构失败、服务端失败分别清理/保留 draft 并给出准确提示。
- **专项细节：** [interaction](miaoshou-interaction-2026-12-15.md#本轮修复验收恢复备份)。

## 五、待复现/待屏障

### INT-02｜P2｜SSE 迟到回调可能重标旧任务

- **文件/行号：** 基线 `frontend/src/api/runs.ts:452-489`、`frontend/src/pages/RunsPage.tsx:263-275,371-376`。
- **复现：** A 断线重连时切 B 再切回 A，注入迟到 reconnect/catch，记录 `forId/event.job.id/job.id`。
- **影响/根因：** 旧闭包写回可能把过期状态与当前订阅 ID 混合；尚无动态复现。
- **修复/验收：** 以 abort signal 和订阅代次校验后写回；完成 A→B→A 受控延迟测试。
- **专项细节：** [interaction](miaoshou-interaction-2026-12-15.md#int-02--p2--sse-切换时旧状态可能被重新标记为新任务待真实时序验收)。

### ENG-01｜P1｜慢刷新旧来源可能写回新订阅

- **文件/行号：** 基线 `engine/internal/api/subscriptions.go:362-440,494-601`、`engine/internal/store/store.go:1018-1053`。
- **复现：** loopback 慢响应屏障中修改 URL/Profile、停用或删除，再释放旧响应。
- **影响/根因：** 按 ID 写回而无来源/修订 CAS；最终节点、错误和联动检查结果待实测。
- **修复/验收：** 捕获来源/Profile/启用态/revision，条件写回，0 行即丢弃 stale；四种交错均通过。
- **专项细节：** [engine](miaoshou-engine-2026-12-15.md#eng-01慢刷新可能按旧来源快照写入订阅)。

### ENG-02｜P1｜旧 Cron 快照可能推进新调度时间

- **文件/行号：** 基线 `engine/internal/scheduler/scheduler.go:235-275`、`engine/internal/store/store.go:819-824`。
- **复现：** Tick 取得快照后屏障修改 Cron/停用，再释放刷新，检查 `next_update_at`。
- **影响/根因：** 按 ID 无条件更新，缺少 enabled/Cron/旧 next/revision guard；需屏障确认用户可见后果。
- **修复/验收：** 条件推进，过期快照静默丢弃；成功、失败、停用和无并发路径均验证。
- **专项细节：** [engine](miaoshou-engine-2026-12-15.md#eng-02过期订阅快照可能覆盖新-cron停用后的下次更新时间)。

### ENG-03｜P1｜备份恢复可能未应用运行中的 LAN 监听

- **文件/行号：** 基线 `engine/internal/api/m5.go:861-904`、常规设置应用链路 `m5.go:275-316`。
- **复现：** loopback 服务运行时恢复相反 LAN 偏好的备份，核对 Saved/Applied、GET、Status 和 listener。
- **影响/根因：** 恢复写持久化设置但未显式调用 `applyDistributionSecurity`；运行态是否实际不同步仍待测。
- **修复/验收：** 恢复成功后复用运行时应用链，失败显式返回；Saved/Applied 与真实 listener 一致。
- **专项细节：** [engine](miaoshou-engine-2026-12-15.md#eng-03备份恢复可能只更新-lan-保存偏好未切换运行监听)。

### ENG-04｜P1｜退出压力路径尚未完成动态覆盖

- **文件/行号：** 基线 scheduler Stop 与引擎退出顺序见 `engine/internal/scheduler/scheduler.go:158-185`、`engine/cmd/ipcheck-engine/main.go:538-598`。
- **复现：** 阻塞刷新、Store 操作和 serveErr 分支中发起退出。
- **影响/根因：** Stop 有 2 秒等待上限；现有 Runner Shutdown/Defer 顺序提供静态反证，但不能覆盖不响应 context 的错误分支。
- **修复/验收：** 屏障测试证明取消、收尾、Store.Close 顺序；无越过关闭边界的写库行为。
- **专项细节：** [engine](miaoshou-engine-2026-12-15.md#eng-04scheduler-stop-超时与引擎退出顺序)。

## 六、排除项

`INT-07` 导出闭包误报已排除：基线 `frontend/src/pages/ExportPage.tsx:182-204` 的 draft 为不可变 render 闭包，确认和提交使用同一 handler 快照，未发现一次点击前后提交两份不同快照的路径。不要与已确认的 RunsPage `INT-07` 混淆。该项不计入缺陷统计；详见 [interaction](miaoshou-interaction-2026-12-15.md#int-07-导出闭包不一致线索排除)。

## 七、发行证据缺口与 Windows 口径

### RLS-001｜P1｜正式发行链缺少候选证据

没有真实签名、公证、候选产物哈希、干净目标机安装/升级/回退记录。必须冻结候选并绑定源码/manifest，验证 `codesign`、公证、Gatekeeper、启动、sidecar、升级和回退；不能以 workspace-build 或代码审查替代。

### RLS-002｜不单独计缺陷：Windows 预览口径需按 HEAD 复核

以 HEAD 中 `engine/internal/export/export.go` 的 `WriteFile`、`engine/internal/export/fs_windows.go` 和 `engine/internal/export/m5.go` 为准，README:54 的“拒绝保存”说法已过时，不作为当前行为证据。Windows 仍只能标为预览，导出/备份、权限、进程生命周期和目标机能力没有完整 Windows 实测，不能由代码推导发行支持。

### RLS-003｜P2｜既有目录新库父目录 ACL 与二次打开行为需实测

- **文件/行号：** 基线 `engine/cmd/ipcheck-engine/main.go:185,624`、`desktop/src/main/engine.ts:168`、`engine/internal/store/store_acl_windows.go:60,293-345,569`。
- **复现：** 在已有宽 ACL 目录中分别经 Electron 托管和 Go 直启打开数据库，创建 WAL/SHM/lock，记录 owner、DACL、protected 状态与 ACE；再二次打开并覆盖强杀恢复。
- **影响/根因：** 创建入口的目录处理与既有目录的父目录检查/二次打开路径存在需要确认的一致性边界；不能用 macOS 结果外推 Windows。
- **修复：** 明确既有目录策略并 fail-closed；完成两种入口、多进程、持锁强杀和恢复验证。
- **验收：** 真实 Windows 独立进程逐项记录 ACL 与退出码，证明 sidecar 不继承不安全权限，或明确拒绝并可恢复。
- **专项细节：** [initial](miaoshou-initial-2026-12-15.md#rls-003p2既有宽-acl-数据目录下-walshm-继承需实机确认)。

## 八、证据链与最终验收

本轮新增实测证据仅为 `build/qa-review-20261215-UwwdQa7W/before-transition.json` 与 `before-settings-transition.json`，二者均绑定 qa-source-v1 哈希并由 macOS arm64 实包/回环 fixture 生成。它们足以确认上述交互/设置行为，但不证明修复后通过。尚缺：修复后真实 Electron 重跑、ENG-01/02/03 屏障实验、ENG-04 退出压力、Windows ACL 实机、VoiceOver/NVDA、真实签名公证、目标机安装升级回退及发行候选哈希绑定。

**最终判定：REVISE / NEEDS HUMAN；发行 NO-GO。** 通过代码、自动化或 macOS fixture 不能混同为正式发行批准；每个修复批次应在冻结快照上独立复验并重新统计。
