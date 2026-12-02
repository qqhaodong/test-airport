# IPCheck 0.1.0 业务工作流续审报告

**审查日期：** 2026-12-02  
**关联报告：** [首轮独立审查](opencode-review-2026-12-02.md)、[前端 UI 补充审查](opencode-ui-supplement-2026-12-02.md)  
**本轮裁决：** 仍不建议对外发布。本轮没有复核或关闭首轮的 P0 发布阻塞；另发现 2 项 P1、3 项 P2。

本轮聚焦订阅导入/更新、检查取消与中断恢复、检查历史可用性、调度和备份恢复。现有 UI 实机报告已覆盖七页导航、首检及错误态；本轮没有重跑 Electron 窗口，避免覆盖既有证据。所有新运行测试使用仓库已有测试和隔离临时数据库，不访问真实订阅、凭据或 mihomo，不执行构建、安装或发布。

## 1. 验证结果

| 工作流 | 本轮结果 | 边界 |
| --- | --- | --- |
| URL/粘贴订阅导入与幂等重试 | 指定 API 测试通过：重启后按请求 ID 重放、并发同键只生成一条订阅、请求配置随幂等响应保留。 | 前端编辑脱敏 URL 的交互缺少回归用例；见问题 01。 |
| 订阅刷新与失败恢复 | 指定 API 测试通过：旧节点下线后从新检查/导出候选中移除；上游失败保留节点与已完成历史；空快照拒绝且不清空旧数据。 | 未连接真实订阅源或 mihomo。 |
| 检查取消与进程收尾 | 指定 check/store 测试通过：取消保留已完成结果、不继续派发新节点、无在飞检查；受理窗口取消不复活；重启将 queued/running 对账为 interrupted。 | 未对运行中的真实内核做故障注入或强制终止。 |
| 定时任务和订阅更新 | 指定 scheduler/API 测试通过：队列忙时欠账可重启恢复；并发停用、编辑、删除不会被旧快照覆盖；误点启用不会补跑暂停期间任务。 | 未等待真实系统时区的定时触发或休眠唤醒。 |
| 备份恢复 | 指定 store/API 测试通过：中途写入失败整体回滚，设置、门槛与定时任务按事务恢复。 | 分发监听状态恢复问题已在首轮问题 07 登记，本轮不重复计项。 |
| 订阅管理 UI | `frontend/src/pages/settings-subscriptions.test.tsx` 的 14 个用例通过。 | 用例未覆盖带掩码令牌的地址编辑；没有本轮 UI 写操作实测。 |

执行的定向命令：

```text
go test ./internal/api -run 'TestSubscriptionResponsesAreSanitizedButRefreshKeepsToken|TestRefreshRejectsSnapshotWithNoUsableNodes|TestFailedRefreshLeavesNodesAndHistoryIntact|TestImportSavesRequestProfileAndRefreshReusesIt|TestSubscriptionRefreshTriggersAutoCheckOnlyWhenEnabledAndSuccessful'
go test ./internal/check ./internal/store -run 'TestCancelStopsRunningJob|TestNodeConcurrencyCancelLeavesNoInFlightCheck|TestShutdownCancelsAndWaitsActiveTask|TestParentContextCancellationStopsTask|TestQ2AcceptedWindowCancelDoesNotResurrect|TestQ2IdleAcceptWindowCancelDoesNotResurrect|TestReconcileInterruptedRuns|TestDeleteSubscriptionCascadesNodes|TestSubscriptionImportRollsBackSubscriptionAndNodesOnFailure'
go test ./internal/api -run 'TestImportRequestIDReplaysAcrossRestart|TestConcurrentImportSameRequestIDCreatesOneSubscription|TestIdempotentURLImportPreservesResponseAndRequestProfile|TestRefreshDropsVanishedNodesFromChecksAndExport|TestFailedRefreshLeavesNodesAndHistoryIntact'
go test ./internal/scheduler ./internal/api -run 'TestBusyQueueKeepsTriggerPending|TestPendingTriggerSurvivesRestartWhileQueueBusy|TestMisfireMergesMultipleOccurrencesIntoOneRun|TestConcurrentDisableIsNotResurrectedByTick|TestConcurrentEditIsNotOverwrittenByTick|TestConcurrentDeleteIsNotResurrectedByTick|TestEnablePausedScheduleDoesNotCatchUp|TestNextRunAfterSkipsDSTGapInConfiguredSystemZone|TestDeletedScheduleStaysDeleted'
go test ./internal/store -run 'TestApplyRestoreRollsBackEverythingOnFailure|TestApplyRestoreRollsBackMidWriteFailure|TestApplyRestoreReplacesSettingsThresholdsAndSchedules'
go test ./internal/api -run 'TestBackupEndpointHidesSecretsAndRestoresSchedules|TestReadonlyBlocksSchedulerRefresh'
pnpm test:ui frontend/src/pages/settings-subscriptions.test.tsx
```

以上命令均通过。它们是定向回归，不替代首轮中未通过的全套 `pnpm test:ui` / `go test ./...`，也不关闭全量质量门禁问题。

## 2. 新发现

### 01 · P1 · 编辑脱敏订阅地址会把掩码值保存成实际令牌

- **证据与影响**　引擎按契约在订阅响应中返回 `token=***`，而数据库保留原始地址供刷新使用。两个编辑入口都把响应 URL 直接初始化进可编辑输入框；仅当字段与掩码字符串完全相同时才不发送 `url`。用户改路径、域名或其他查询参数时，PATCH 会携带整条仍含 `token=***` 的地址，引擎校验后将其原样保存。下一次刷新便使用字面 `***` 请求上游，原令牌无法从界面恢复。后端既有测试已通过，证明正常契约是“响应脱敏、刷新使用数据库原文”；缺口在编辑回写路径。代码依据 [subscription-edit-dialog.tsx](../frontend/src/components/subscription-edit-dialog.tsx#L64)、[import-subscription-dialog.tsx](../frontend/src/components/import-subscription-dialog.tsx#L182)、[subscriptions.go](../engine/internal/api/subscriptions.go#L969)、[subscriptions_test.go](../engine/internal/api/subscriptions_test.go#L551)。
- **复现步骤**　导入使用合成 `?token=sentinel` 的 URL，确认列表/API 显示 `token=***`。打开任一编辑入口，只改 URL 的非令牌部分后保存；检查 PATCH body 和数据库值，再触发刷新。后端持久化 `url` 的位置为 [store.go](../engine/internal/store/store.go#L638)，刷新从该字段重新下载见 [subscriptions.go](../engine/internal/api/subscriptions.go#L459)。本轮通过代码数据流确认，未在 Electron UI 中执行该写操作。
- **建议与验收**　已脱敏地址不应作为可往返编辑值。将“替换订阅地址”设计成单独输入：未提供完整新地址时不发送 `url`；或由后端接收明确的字段级修改并在服务端保留未展示的查询值。用合成哨兵验证改名/频率/请求配置不会改变原 URL，显式替换后才更新地址，响应、日志和错误仍不泄漏原令牌。

### 02 · P1 · 检查结果落库失败只记日志，任务仍显示成功

- **证据与影响**　任务终态回调的签名不返回持久化错误；`attachRunPersistence` 遇到 `SaveCheckRun` 失败只写日志并返回。Runner 已先发布 `finished` 状态，API 仍从内存返回成功结果。若终态快照写入失败，数据库仍保留先前的 `running` 中间态；重启对账会把它标成 `interrupted`，但该快照不含最终结果。用户在关闭前看到完成，重启后却只能读到中断记录，丢失完整终态和结果。依据 [main.go](../engine/cmd/ipcheck-engine/main.go#L802)、[runner.go](../engine/internal/check/runner.go#L968)、[runs.go](../engine/internal/store/runs.go#L36)。
- **复现步骤**　在隔离环境让检查开始后使终态 `SaveCheckRun` 失败（数据库写入故障注入），观察 SSE/任务详情仍为 `done`，关闭并重开数据库后按运行 ID 查询：数据库中的旧 `running` 行会被对账为 `interrupted`，检查结果应与内存最终快照不一致。现有回归覆盖了正常终态持久化和重启读取，但没有覆盖回调失败；本轮未注入磁盘/SQLite 故障。
- **建议与验收**　持久化失败应进入可观察的任务状态/警示，并提供可重试的终态快照写入或等价恢复机制。不能把只在进程内存中的结果当作已完成并可恢复的历史。以合成故障验证 UI 明确告知“结果未保存”，恢复写入后记录可重试落库，且重启后完整报告存在。

### 03 · P2 · 历史读取错误被转换为空列表或“记录不存在”

- **证据与影响**　`persistedJobs` 在 `ListCheckRuns` 报错时返回 `nil`，`handleListRuns` 随后仍返回 HTTP 200 和当前可见的内存任务；重启后内存为空时，数据库读取失败看起来就是零条历史。详情接口也将 `GetCheckRun` 的数据库错误与真正的 `ErrNotFound` 合并为 `RUN_NOT_FOUND`。趋势/概览可能据此显示无历史或报告已清理，而不是可重试的存储错误。代码依据 [runs.go](../engine/internal/api/runs.go#L466)、[runs.go](../engine/internal/api/runs.go#L487)、[runs.go](../engine/internal/api/runs.go#L508)。
- **与既有审查的关系**　这是首轮问题 15 / UI 补充 UI-S05 的后端补充：既有项覆盖前端收到读取失败后的空态；本项指出生产 API 的数据库读失败可能根本不形成 HTTP 失败，因此界面无法展示重试状态。
- **建议与验收**　区分真正不存在、载荷损坏和数据库读取错误。列表有部分内存数据时也应附带历史不可用状态，不能把部分列表伪装成完整历史。使用关闭连接或查询故障夹具验证列表、详情、推荐/趋势能够给出可判定错误并在恢复后读回原历史。

### 04 · P2 · 订阅编辑的本体字段与请求配置分两次提交

- **证据与影响**　PATCH 先通过 `UpdateSubscriptionFull` 提交名称、URL、启停、频率和自动检查，随后才单独写 `subscription_profile:<id>`。若第二步失败，接口返回 500，但第一步已经提交；编辑弹窗保留用户输入并显示保存失败，用户无法据反馈判断哪些字段已经生效。两次写入分别位于 [subscriptions.go](../engine/internal/api/subscriptions.go#L414) 和 [subscriptions.go](../engine/internal/api/subscriptions.go#L423)，配置写入由 [m4.go](../engine/internal/store/m4.go#L429) 独立执行。
- **复现步骤**　故障注入令 `SetSetting` 在第二次写入失败，同时 PATCH 名称/频率和网络模式/请求配置。随后分别重新读取订阅与 profile：预期可观察到本体字段已变、请求配置仍旧，但响应为 500。本轮没有存储故障注入用例。
- **建议与验收**　把订阅字段与请求配置放入同一个 Store 事务，或明确采用可恢复的两阶段状态；至少不能在失败响应后留下未说明的部分成功。故障注入应验证“全部提交”或“全部不变”，重试也不得产生不一致。

### 05 · P2 · 删除订阅不会清理其私有请求配置

- **证据与影响**　URL 订阅的请求配置存为 `settings` 表中的 `subscription_profile:<id>`，其中可包含用户自定义 UA。删除接口只删除 `subscriptions` 行；其外键级联只覆盖节点，profile 键没有外键且未执行删除。删除后该设置继续留在本机 SQLite 中，且当前没有按订阅 ID 清理的入口。依据 [subscriptions.go](../engine/internal/api/subscriptions.go#L433)、[store.go](../engine/internal/store/store.go#L583)、[subscriptions.go](../engine/internal/api/subscriptions.go#L861)。
- **复现步骤**　创建 URL 订阅并保存自定义 UA，记录 `subscription_profile:<id>`，删除订阅，再读取该设置键。现有删除测试只断言节点级联，本轮未增加文件或数据库探针。
- **建议与验收**　用单个事务删除订阅及其 profile 键；删除成功后订阅、节点与请求配置均不存在，失败时三者均保留。不要把已删除的自定义请求头继续保存在无主设置中。

## 3. 范围与结论

- 本轮只运行指定 Go 回归和一个前端测试文件，没有修改产品代码，没有重跑构建、全套测试、安装包或 Electron UI 主链。
- 用户要求的隔离边界得到遵守：测试使用现成合成 fixtures、`t.TempDir()` 和前端 API mock；没有真实订阅地址/凭据、系统代理、真实 mihomo 或外部服务请求。
- 订阅导入幂等、刷新差集/失败保持、队列取消、运行中断对账、调度并发保护、备份恢复事务有通过的定向回归。首轮全套质量门禁和发布阻塞仍有效。
- 新增问题 01、02 影响订阅刷新和检查历史主链；03–05 是读取/更新/删除失败边界。建议先修复 01，并为 02、04 增加可注入的存储故障回归，再按首轮放行条件重跑完整工作流。
