# IPCheck 首审交互专项复核（2026-12-15）

## 范围与结论

- 复核对象：`HEAD 0a686489a9742eace5991c960db2d1b52ffdbac2`；本轮唯一新增文件为本报告。未修改源码、未提交、未另建工作树，未使用真实用户数据，未重跑全量测试。
- 视觉证据：`build/native-window-matrix/run-UR962P/results.json`，记录 28 个页面矩阵项（7 页×2 主题×2 尺寸）、2 个弹窗场景、Electron 45.2.2 macOS arm64 workspace-build；报告中窗口最小值 1024×680，隔离 fixture，构建哈希 `c95f569d…`。矩阵 passed 不代表并发交互/读屏全通过。
- Verdict：**REVISE；不建议据本轮证据批准上线**。已证实缺陷统计：P0 0 / P1 1 / P2 7 / P3 0（共 8 项：INT-01、INT-02a、INT-03、INT-04、INT-05、INT-06、INT-07 与恢复备份保护）；INT-01 的竞态代码已证实、实际时序待复现。待验线索 1 项：INT-02 的 SSE 旧回调重标风险；排除线索 2 项：INT-02 常规旧首帧/服务端跨任务串流、INT-08 导出闭包快照不一致。稳定 ID 顺序见下文，恢复备份列为 INT-08，导出误报保留原 INT-07 作为“已排除”注记，不计缺陷。所有截图假数据只用于布局/流程，不据其节点、IP、订阅数量推断生产数据问题。所有截图假数据只用于布局/流程，不据其节点、IP、订阅数量推断生产数据问题。

## 发现

### INT-01 · P1 · 取消确认可能指向确认时以外的活跃任务（已确认代码竞态，尚未动态复现）

- 证据：[RunsPage.tsx](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/RunsPage.tsx:548) 只保存 `confirmCancelOpen` 布尔值；确认按钮点击时调用 `cancelActive()`，该回调以当前 render 的 `activeRunId` 请求取消（551–559、1303–1308）。确认框文案是“取消当前检查任务”。
- 触发步骤：任务 A 运行时打开“取消任务”确认框；在确认框仍开着期间，让 A 终态并使队列中的 B 成为 active；点“确认取消”。
- 实际/预期：代码将向确认点击时的 `activeRunId` 发取消请求，存在取消 B 的可能；预期应取消打开确认框时明确展示的 A，若 A 已终态则拒绝取消并提示状态已变化。
- 影响/根因：用户确认的目标和异步执行的目标未绑定；SSE/列表更新可在确认期间改变派生 `activeRunId`。这是可能导致误取消不同任务的 P1。
- 修复建议：打开确认时固定目标 `runId` 并在文案显示任务标识；确认时仍校验该 ID 为 running，禁止改指向新 active 任务。
- 可执行回归：用两个独立任务 A running、B queued；打开 A 确认后结束 A，确认 B 已接管，再点确认；断言对 A 发请求或明确提示 A 已结束，对 B 永不发 cancel。另测确认期间页面失焦、取消按钮和 Esc。

### INT-02 · P2 · SSE 切换时旧状态可能被重新标记为新任务（待真实时序验收）

- 旧事件边界：`activeRunId` 与 `focusedRunId` 可不同，后者优先使用 `selectedRunId`（`RunsPage.tsx:263–275`）；传给 `useRunStream` 的 `initial` 是 `focusedRun`（371–376）。因此不能仅凭 `state.forId === id` 推断 `current?.job ?? initial` 一定对应流 ID：`initial.id` 未在 hook 中校验。若 initial 是另一个选中的历史任务，首帧 `job` 可暂时是历史快照，但这是“焦点任务”与“活跃流任务”语义并存，不等于旧 SSE 帧串流。
- 旧回调竞态：effect 捕获旧 `forId` 并在 cleanup abort（`frontend/src/api/runs.ts:452–489`），但 `onReconnect` 与 `catch` 都执行 `{ ...prev, forId }`（471–483），未先检查 `controller.signal.aborted` 或当前 ID。若旧流 cleanup 后迟到回调，旧 `job/event` 会保留而 `forId` 被改成旧闭包的 ID；当该 ID 已不再是当前 id，通常被 `current` 检查遮蔽。若该捕获 ID 与当前输入重新相同（快速 A→B→A）或状态更新排序交错，则有重新暴露旧 job 的可能。按静态代码这是待证竞态，不声称已观察到错误画面。普通 `onEvent` 写入仍使用事件 job，服务端 SSE 订阅按 URL 中的任务 ID（`engine/internal/api/runs.go:673–689`），故“服务端把 B 的事件发给 A”不成立。
- 触发步骤：真实 Electron/受控 harness 让 A 流进入断线重连，快速切换 B 再切回 A；同时记录 state.forId、event.job.id、job.id、activeRunId。
- 实际/预期：静态可见回调可能把旧 state 以旧闭包 ID 更新；尚无动态复现。预期所有展示的 event/job ID 与当前流 ID 一致，迟到回调被忽略。
- 修复建议：在 `onReconnect`/`catch` 写状态前校验 abort signal 和当前订阅代次；对 `initial` 明确约定是 focused snapshot 还是必须与流 ID 一致。
- 可执行回归：A→B→A 的受控延迟回调测试，断言旧回调不改变 reconnect/error/job。
- 分类：SSE 迟到回调为待验 P2；“服务器将别的任务事件发送到当前任务流”排除。

### INT-07 · P2 · RunsPage 离线/取消弹窗缺少焦点管理与 Esc 关闭（已证实）

- 证据：两个自绘 dialog 位于 `RunsPage.tsx:1239–1315`，未见 Tab trap、Esc handler、初始焦点设置、关闭后焦点归还或背景 inert；取消框只在确认/继续/遮罩关闭。截图矩阵的键盘轨迹只覆盖订阅导入/编辑弹窗，不覆盖这两处。
- 触发步骤：离线且勾选 AI 后键盘打开离线确认；在框内按 Tab/Shift+Tab 观察焦点是否离框，再按 Esc；对运行中的取消确认重复。
- 实际/预期：代码没有实现焦点圈定、Esc 关闭、关闭后归焦；预期焦点留在模态层，Esc 取消并回到触发控件。
- 影响/根因：键盘用户可能聚焦到背景且无法用 Esc 退出。建议复用 `dialog-shell`/`use-dialog-focus` 或确认弹窗控制器。
- 可执行回归：真实 Electron 记录打开前焦点、初始焦点、正反向 Tab 全序列、Esc 后焦点与 background inert；分别验离线和取消弹窗。

### INT-03 · P2 · RetryPersist 后端可重试但前端缺少可见合同/操作入口（已确认）

- 证据：引擎 `runner.go:1923–1959` 仅对保留的失败快照补写；缺记录返回 not found、无快照返回 not retryable、在途返回 retry-in-progress、关闭返回 runner-closed；失败记录 `persistencePending`（`runner.go:1908–1920`）。API 路由处理 `engine/internal/api/runs.go:652–668`，成功 200，错误码分别映射。前端 `frontend/src/api/runs.ts:28–49` 只导出列表/详情/创建/取消，未见 retry-persist 客户端；RunsPage 未见 `persistencePending` 或 retry 操作入口。契约结果类型也未见消费该标记。
- 触发步骤：终态保存 hook 连续失败，任务返回 `persistencePending=true`；打开运行记录。
- 实际/预期：引擎保留可补写快照并提供 API，但 UI 不展示待持久化/未确认状态，也无手动重试入口；预期如实告知结果尚未落库、提供受限重试及在途/已淘汰反馈，不能把完成呈现为持久化成功。
- 影响/根因：结果可能仅在内存，进程退出后丢失；用户没有恢复操作。建议把字段纳入 contracts 与 UI 状态，展示明确告警和重试动作，错误码以可行动文案呈现。
- 可执行回归：注入终态写入失败→核对列表、详情、SSE 均显示 pending；操作重试成功→pending 消失且历史可查询；再测重复并发重试、引擎关闭、非待补写与 404，并验证页面错误反馈。

### INT-04 · P2 · 100 条保留边界会清除内存补写快照（边界行为已由代码确认，需核验与持久层一致性）

- 证据：`engine/internal/check/runner.go:61–63` 上限 100；超限时 `evictLocked` 淘汰最老已完成任务（959–1007），同时 `delete(r.retrySnapshots, id)`（1005）。正在运行、排队、in-flight 任务受保护（963–977），但普通 pending-persist 终态任务不是保护条件。
- 触发步骤：任务 A 终态持久化失败并待补写；随后创建任务直到 A 被 100 条保留策略淘汰；再调用 A 的 retry API。
- 实际/预期：内存 retry snapshot 被删，重试返回 404；若失败行/结果未写入持久层，内存唯一补写机会丢失。预期应在明确保证失败记录可由持久层恢复前保护待补写任务，或提供可恢复的持久化队列；超限策略需有用户可见告警。
- 影响/根因：高任务量下待补写终态可能失去恢复路径。持久层事务/双写失败后的真实数据可恢复性本轮未验证，不能断言一定丢失。
- 可执行回归：注入终态与失败记录均写失败；追加超过 100 个完成任务；检查 A 是否仍可重试、API 状态及数据库内容；再验证运行/排队/in-flight 保留和最老普通完成项淘汰。

### INT-05 · P2 · 设置跨页改动被保存/重置的目标范围与当前页不一致（已确认）

- 证据：`SettingsPage.tsx:93–94` 单一 `edits`/`thresholdEdit` 状态跨 tab 保留；draft 合并全部五组 edits（119–128）；`dirty` 只检查当前 formTab（148–156）；`resetDraft` 清空全部 edits 与阈值（164–168）；`submit` 用完整 draft 保存（170–190），并在成功后清空全部 edits（183–187）。评分页另有分步阈值保存。
- 触发步骤：在运行参数页改一字段但不保存，切到端点页改字段并保存；或者在一页保留草稿后点击另一页“重置”。
- 实际/预期：另一页保存提交全量 draft，可能连带保存运行参数草稿；重置则丢弃所有跨页 edits，但当前页界面只按当前组显示 dirty。预期保存/重置目标需与提示/dirty 状态一致，或导航时明确提示未保存改动。
- 影响/根因：用户可能意外持久化或静默丢弃另一页设置。建议按分组构造 PATCH，仅提交当前组；或者所有设置统一 dirty 汇总并在跨页/重置前确认。
- 可执行回归：逐一跨运行参数、端点、评分、缓存、安全页编辑并切换；核对 dirty 提示、保存请求 payload、保存后其他页值及重置范围；用服务端中途更新验证未编辑字段不被旧 draft 覆盖。

### INT-06 · P2 · 评分阈值先保存、设置后保存，部分成功可能造成表单与服务端不一致（已确认顺序，错误情形待动态复现）

- 证据：评分页先 `saveThresholds.mutateAsync(thresholdEdit)` 后 `saveSettings.mutateAsync(draft)`（`SettingsPage.tsx:174–187`）；异常被统一 catch，仅显示 message（188–190）。权重和校验只验证总和 100 且 aiMax>0（`settings-panels.tsx:339–345`）。
- 触发步骤：改阈值和权重；让阈值保存成功、设置保存失败（例如第二个请求返回 500）。
- 实际/预期：阈值已持久化，权重未保存；异常提示“保存失败”，thresholdEdit 未清、用户可能再次提交。预期部分成功应明确标示“门槛已保存、评分设置失败”，重试只执行失败部分，且 refetch 后基线可见。
- 影响/根因：两个独立写请求无事务，UI 把部分成功概括为整次失败。建议服务端原子接口，或分阶段反馈与分别重试。
- 可执行回归：mock 第一次请求成功、第二次失败；检查 meta/settings 刷新、输入值、dirty、反馈文案；随后重试确认不会误报或覆盖阈值。

## 其他审查与误报排除

- **最小窗口及视觉**：结果记录每页页面/主容器 `scroll == client`、viewport 1024×680，矩阵全部 passed；导出页主操作 `scrolls: 2`（light/dark 两个主题）表示到达该目标需滚动，不等于被遮挡或不可用。建议确认主操作可见性是否符合产品规范；不是当前已确认缺陷。主题截图里假节点、地址和计数是 fixture 差异，不当作真实数据异常。
- **SSE 首帧串流线索部分排除、迟到回调待验**：服务端按 URL 指定任务订阅并支持 Last-Event-ID（`engine/internal/api/runs.go:673–689`），旧 SSE 响应不会自然变成另一 ID 的事件；但 `initial` 取 `focusedRun` 而未校验 `initial.id`，且 `onReconnect`/`catch` 可将旧 state spread 后写入闭包的 `forId`。所以不能声称所有旧状态路径都已隔离，见 INT-02 的动态回归。
- **INT-07 导出闭包不一致线索排除**：`draft` 每次 render 新建对象（`ExportPage.tsx:182–188`），`patch` 以 `{ ...draft, ...next }` 不可变替换 override（190）；点击处理器发起确认时，其 `confirmIfRealCredentials` 与后续 `await` 后的提交逻辑属于同一 render 闭包，期间后续 render 不会把该次 handler 的 draft 改成另一份对象。没有发现原地修改 draft 或同一次点击前后提交两份快照的路径，故排除 INT-07，不计入缺陷统计。仍可通过交互验收确认弹窗打开期间背景不可操作，但这不构成闭包错配证据。
- **订阅刷新/节点选择**：节点选择提交经 `submitNodeCheck` reservation 防重复，遇不确定结果明确提示先查运行记录（`NodesPage.tsx:74–110`）；订阅刷新 mutation 成功统一失效订阅、分页/全量节点、详情及 meta（`frontend/src/api/catalog.ts:165–175,234–239`），页面有禁用 pending 与反馈（`NodesPage.tsx:424–431,973–980`）。代码层未证实误选或刷新后旧列表问题；本轮截图没有覆盖真实刷新前后动态变化，因此保留为覆盖缺口。
- **导出确认**：占位关闭时确认前即有真实凭据预览/复制，确认后创建与下载分别传 `confirmRealCredentials`，代码文案明确列出预览、剪贴板及文件风险（`ExportPage.tsx:342–370,373–419`）；未确认取消路径是否无写请求的本轮 Electron 轨迹，现有注释不是运行证据。
- **确认框证据边界**：本轮 `results.json` 中订阅导入/编辑两弹窗记录 Tab 正反向圈定、Esc、恢复焦点、验证失败不写入且背景隐藏；这只能证明两个订阅弹窗的采样场景。日志明确 VoiceOver 未实测，不能将 Chromium AX 当作 VoiceOver 证据。

## 覆盖缺口与上线验收

- 尚缺：INT-01 的 A→B 真正并发/时序复现；RunsPage 两种确认框焦点、Esc 和焦点归还；SSE 断开后切换任务的迟到回调；RetryPersist 前端可操作闭环及 100 条淘汰边界；评分双写部分成功；恢复备份覆盖确认与重复提交保护；订阅刷新与节点集合变化。INT-07 导出闭包错配已排除，不再列验收缺口。
- **本轮修复验收：恢复备份**。目前选择 JSON 文件即调用 `restore.mutateAsync`（`SettingsPage.tsx:193–209`，输入 change 在 `settings-panels.tsx:476–489`），没有第二次覆盖确认，且 handler 未见 pending guard；按钮由 `ctx.disabled` 控制，不包含 `restore.isPending`（SettingsPage.tsx:144–146、CachePanel 输入约 476 行）。恢复会整份替换设置/门槛/定时任务，端点 query 会被剥离（`settings-panels.tsx:502–509`），必须列入本轮修复验收，不作为可忽略覆盖缺口。修复应在解析/校验文件并展示影响范围后再明确确认；确认前取消不发写请求；恢复在途时禁用文件选择和提交，忽略重复选择/重复提交；成功、校验失败、写入失败分别给可理解反馈，成功后清除旧草稿并刷新数据。
- 恢复回归步骤：选有效备份→确认前核对文件名及覆盖范围→取消并断言 restore 请求数为 0；重新选文件并确认→延迟后端响应，连续双击/重复 change，断言只发一个请求、输入与确认按钮均 disabled；分别注入成功、JSON/结构校验失败、服务端失败，断言对应反馈、draft 基线、端点 query 提示及定时任务计数准确；确认失败后可重试且不遗留 pending 状态。
- 视觉/操作目标验收建议：以当前隔离 Electron harness 对 1024×680 和 1280×800 双主题运行实际点击/键盘轨迹；分别记录可视性、命中 bbox、焦点序列、HTTP method/path/body、响应状态和运行 ID。所有并发与异常场景必须以 fixture/隔离数据复现，不能用截图静态推断。
- 上线结论：**NEEDS HUMAN / REVISE**。截图批次对页面尺寸和静态主目标有价值，但关键风险仍有待动态证实；在 INT-01、INT-03/04、INT-05/06 与恢复覆盖保护完成并通过隔离回归前，不签署交互专项通过。