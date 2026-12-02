# IPCheck 上线准备工作台

更新日期：2026-12-02（Asia/Shanghai）

## 协作与范围

- Codex 负责统筹、任务拆分、状态跟踪和最终证据核对。
- OpenCode 负责独立审查和复验；不修改产品代码。
- Claude Desktop 的 Claude Code 会话负责代码开发、维护及开发自测；不负责独立审查。
- 当前有效产品决策为 macOS 12+（arm64、x64）和 Windows 10 22H2+/11（x64）；Linux 暂不在本期。正式发布需要对应平台、架构、安装、升级和安全证据。
- 初始工作区已有未提交改动，保留原状，不执行 reset、clean、提交、推送或发布。审查执行 `pnpm build` 时重生成过 `packages/ui/src/styles/tokens.css` 和 favicon，构建前未记录指纹，不能推断其内容是否发生变化。

## 证据与状态

- 首轮报告：[OpenCode 首轮审查报告](opencode-review-2026-12-02.md)，登记 2 项 P0、11 项 P1、3 项 P2；结论为暂缓对外发布。
- 报告注明 Windows 构建、类型检查与 `go vet` 通过；lint、Vitest 和 Go 全套测试失败。以报告中的具体命令、结果、覆盖限制为准。
- 首轮没有完成七页真实可见 UI、完整用户业务链、双平台安装/签名、屏幕阅读器等验证；不得将路由或被遮罩截图当作页面验收通过。
- OpenCode 审查会话：`ses_dcd7a9db3ffeUsJO4vuRtz1cTL`。原模型上游间歇不可用，收尾使用已配置的 GPT-6.2 Sol。
- Claude Code 开发会话：`local_2cb029a1-eac1-4b79-9c91-64197374e393`，当前执行首批任务。
- [OpenCode UI 补充报告](opencode-ui-supplement-2026-12-02.md) 已完成：取得七页 × 两主题 × 两窗口的无遮挡实机证据，确认 UI-S01–S04 为发布前待修交互问题，另有 S05–S10 可用性问题。已启动 Claude 前端开发会话，限定首检、概览、节点表及测试，避开后端会话的契约和导出文件。该审查不能替代首批开发完成后的独立复验。
- Claude 已交付首批修改并称针对性测试通过；全量 Go 测试仍失败，跨账户访问、重解析点与并发路径仍有边界。OpenCode 独立复验会话 `ses_dcd2449d3ffesKX73gDSXdAx2o` 已启动，报告预定为 `reports/opencode-batch1-recheck-2026-12-02.md`。
- [首批独立复验报告](opencode-batch1-recheck-2026-12-02.md) 裁决 02、08 均未通过：排序测试重复 40 次有 16 次失败；受保护的空 DACL 和仅有 `READ_CONTROL` 的 DACL 被误标为 `owner-only`。已将两项实证问题退回 Claude 返工。
- 复验另发现历史入库失败可留存含合成凭据的成品、跨订阅界面与导出顺序可能不一致、预览/历史可见凭据与界面承诺不一致，以及 TypeScript 权限标签与 Windows 返回值不一致；需分派修复并复验。普通账户、多平台运行与路径竞态仍有未验证范围。
- 后端返工中 Claude 曾误覆盖 `engine/internal/export/export.go`。已从 OpenCode 事故前校验一致的 `snapshot-followup` 恢复完整文件；损坏版本另存 `reports/export-go-damaged-2026-12-02.txt`。恢复后 Codex 独立执行 Windows `go build ./internal/export ./internal/api`，退出 0。随后保存函数仍继续修改，P0 未关闭；旧目录 ACL、文件身份、覆盖与清理风险已再次退回 Claude。
- 前端开发会话 `local_30d92293-cb43-480f-9283-cfd87d4acda5` 负责 UI-S01、S02、S03、S08。Claude 初次汇报未运行测试，已要求从仓库根使用现有 Vitest 和类型检查，正在修复回归；完成后须由 OpenCode 在真实窗口复验。
- 续接进度：后端实际文件名与 API/历史不一致、延迟清理错误未传播、非原子防覆盖、句柄身份与旧目录兼容性问题已再次明确退回，后端会话已确认运行。前端该组三文件测试实际为 153 通过、7 失败，类型检查据开发会话报告退出 0；已要求继续修复并核实弹窗完整焦点范围、暂缓恢复和概览刷新，前端会话已确认运行。这两批均未通过独立复验。
- OpenCode 首轮会话已启动业务主链补充审查，覆盖订阅、检测取消恢复、结果与设置异常，要求隔离数据、只审验不改产品代码；预定报告 `reports/opencode-workflows-review-2026-12-02.md`。审查时避开 Claude 正在修改的补丁；结果产生后由 Codex 拆解、分派和追踪。
- [业务主链续审报告](opencode-workflows-review-2026-12-02.md) 已完成：2 项 P1、3 项 P2；部分定向回归通过，但未重跑完整 Electron 主链或故障注入。订阅掩码回写、编辑事务与删除遗留问题 01/04/05 已分派 Claude 会话 `local_dcedaf32-76a9-4231-9d53-2e15d63a8a43`，并限定避开其他会话正在编辑的文件；检查终态持久化和历史读取问题 02/03 待分派，须纳入独立复验。
- 前端最新开发汇报的三文件测试为 146 通过、14 失败，较先前 7 失败退步；Escape 后焦点落错位置在测试中可见，不能归因于测试时序而关闭问题。已要求 Claude 继续定位根因并修复。后端开发汇报已修改文件名一致性及清理错误传播，但原子防覆盖、路径身份和旧目录兼容性尚未完成，已继续分派；全量 API 有 3 个失败，原因尚未证实。
- UI-S04 最小窗口导出失败反馈已独立分派 Claude 会话 `local_e50c54fa-c2df-4401-b0d3-dc75586c9457`，限定 ExportPage 及其专属测试/样式，避免与其他开发会话并发覆盖。须复验失败就地提示、保留草稿和重试、成功定位、无伪历史及无凭据泄漏。
- Codex 检查首检在制代码时发现焦点处理风险：监听器仅挂在 footer，关闭按钮不在该范围；`button[type="primary"]` 与实际原生按钮属性可能不匹配，图标的可访问标签也不能证明选中可聚焦按钮。Claude 已收到具体反馈；手动设置测试焦点不能替代打开和关闭时的自动焦点断言。完成后 OpenCode 须以真实窗口和键盘独立验证。
- 订阅会话首次实际 Go 测试发现编译错误，正在修复；已提供项目内 `.dev-data/tools/go/bin/go.exe` 路径，要求真实测试而非只生成脚本。导出会话曾称找不到 Go 并结束、增加随机后缀代替不了原子防覆盖；已提供同一工具路径并退回原子发布、句柄与路径竞态、清理和旧文件访问验证。其 `VERIFY-P0-FIXES.md` / `FIXES-SUMMARY-2026-12-02.md` 为开发阶段自述，不能作为通过证据。
- 订阅前端在制 diff 仍把脱敏 URL 放进可编辑输入框，仅在含字面 `***` 时拒绝；这不能证明用户明确提供了完整替换地址。已要求只读展示现有脱敏地址、单独空白替换入口，并验证编码掩码、正常合法地址和两个入口。开发会话称定向问题 04/05 通过、01 失败，须核对实际日志及故障注入覆盖，尚未独立复验。
- UI-S04 开发会话报告精确测试 45 项中 36 通过、9 失败，退出 1；代码初稿硬编码 POSIX `0600` 且将 `role=region` 等同动态播报。已退回修复失败与实际权限文案、可播报语义和敏感错误信息，不能据阶段报告关闭。
- OpenCode 持久化故障探针的首份隔离副本出现 `store.go` 编译不一致，采样期间订阅会话正在修改该文件；已排队要求优先使用此前保存的 `snapshot-followup` 并核对受测文件哈希、注明基线与当前版本差异。此轮尚无故障注入结果。
- UI-S04 会话在返工时两次输出计划或工具 XML 后停止，未提供新测试结果；已再次要求直接使用编辑和命令工具完成修改，避免改共享 Banner。仍以 9 项失败为最新已知状态。
- 导出安全会话报告定向 export/API 测试通过但有四项跳过，全量 API 仍失败；其 O_EXCL 占位后 Rename、关闭重开身份核验及祖先路径检查均需独立验证。OpenCode 会话 `ses_dcd2449d3ffesKX73gDSXdAx2o` 已启动第二次复验，预定 `reports/opencode-export-recheck2-2026-12-02.md`；须检查固定同名竞争、占位替换、权限与旧文件、真实故障注入及跨平台边界，不以开发报告关闭 P0。
- Codex 独立重跑订阅定向 Go 测试，`TestIssue01_EditDialogDoesNotWriteBackSanitizedMask`、`TestIssue04_UpdateSubscriptionAndProfileAreTransactional`、`TestIssue05_DeleteSubscriptionCleansUpProfile` 均通过（`go test ./internal/api -run '^TestIssue(01|04|05)_' -count=1 -v`，退出 0）。但复核测试源码确认 04 仅验证成功流程，未注入存储失败；前端新增 6 项只是字符串/布尔逻辑测试，没有实际渲染两个对话框。另发现用任意子串 `Kioq` 作为 Base64 掩码检测会误拒合法 URL 值。已退回 Claude 补故障回滚和真实组件测试，并将掩码检测限定为准确规范化的占位参数。
- Codex 独立运行 `node node_modules/vitest/vitest.mjs run frontend/src/pages/export-page.test.tsx` 发现当前测试文件在 540 行存在多余 `})`，解析失败，退出 1；同时 diff 删除了原表 23 用例中多项候选分组/移除断言。已退回 UI-S04 会话恢复原断言并修复语法、播报和跨平台权限语义后重跑。当前最新结果仍未通过。
- OpenCode 复验报告 `reports/opencode-export-recheck2-2026-12-02.md` 已完成：在其哈希限定快照中，O_EXCL 目标占位被替换后，真实 `WriteFile` 的 `os.Rename` 仍会覆盖第三方普通文件；成功发布后的按路径延迟清理在临时路径被重占用时会删除后来文件。该报告是确定性替换序列，不等同于活动 `WriteFile` 内的并发注入，也不直接裁定当前工作区版本。已将 no-clobber 原子发布、发布后清理所有权和真实发布路径回归测试退回 Claude 导出会话 `local_2cb029a1-eac1-4b79-9c91-64197374e393`，等待真实 Windows 测试后再交 OpenCode 复验。
- 订阅会话 `local_dcedaf32-76a9-4231-9d53-2e15d63a8a43` 已收到返工任务：修正 `ImportSubscriptionDialog` 的真实 `editing` 入口测试，拦截两个组件的 mutation payload，补未替换不提交 URL、显式替换提交完整 URL、大小写不敏感编码掩码拒绝和合法 URL 通过；用有效请求配 SQLite trigger/等效故障注入证明 settings 写入失败时订阅字段与 profile 一起回滚。当前不接受阶段总结或 `FIXES-SUMMARY` 作为通过证据。
- 订阅定向验收最新复跑通过：`subscription-edit-dialog.integration.test.tsx` 9/9、`import-subscription-dialog.integration.test.tsx` 8/8；`go test ./internal/api -run '^TestIssue(01|04|05)_' -count=1 -v` 4/4 PASS、退出码 0。回滚测试安装并核验两个针对具体 profile key 的 SQLite trigger，PATCH 返回 HTTP 500（非 2xx），Store 直调错误包含 `injected profile write failure`，并强断言订阅 name/Cron/profile 保持原值。完整订阅业务链和全量 API 仍未验收。
- 导出会话已交付 `engine/NO-CLOBBER-ATOMIC-PUBLISH-2026-12-02.md`；Windows `./internal/export/... -run 'TestWriteFile'` 实际为 12 通过、2 跳过、0 失败、退出 0。OpenCode 第三轮独立审查确认 Windows 固定目标并发时恰好一个写入成功、其余 19 个返回冲突且最终文件匹配成功者；同时确认 POSIX `atomicPublish` 的 `link` 与按路径 `Remove` 间仍有竞态窗口，现有发布后重占用测试没有覆盖该窗口。`reports/opencode-export-recheck3-2026-12-02.md` 尚未写入；POSIX 风险继续阻止导出 P0 关闭和发布放行。

## 工作队列

### 续接记录（2026-12-02）

- 最新续接：后端 Claude 会话两次提前结束，只修改 `runs.go`，未交付测试。Codex 检查发现 `persistedJobs` 已改为双返回值，`runs.go:397`、`api.go:517`、`m4.go:159`、`m5.go:742` 仍按单值调用，当前源码存在编译阻断；已要求 Claude 优先修复所有调用并正确传播错误、执行编译，完成后仍须补齐业务 02/03 的故障注入与恢复测试及 OpenCode 复验。
- 原会话再次只搜索后退出，未完成编译修复；已转派空闲的 Claude 会话 `local_2cb029a1-eac1-4b79-9c91-64197374e393` 接手，要求修复全部调用并验证编译，Go 的绝对路径已作为排队消息补充。原后端会话当前空闲，避免并发修改同一后端文件。
- 导出页 Claude 汇报 44 项测试连续三次通过，但尚未由 Codex 对新版本独立复跑或由 OpenCode 验收。它用合成错误消息证明 UI 会显示原始敏感值；已要求该会话修复导出页错误展示并测试敏感值不出现，修复和复验均未完成。此结论目前仅针对受测导出页，其他页面的错误处理仍需审查。
- 订阅 OpenCode 阶段性复现混合字面和编码星号掩码可被保存、含连续星号的完整令牌被误拒；报告尚未落盘，待复验结束取得精确复现后再派开发，避免同时改写受测文件。
- OpenCode 订阅 01/04/05 独立复验已派发，会话 ses_dcae86054ffe8QJb6A290vvOIk，报告目标 reports/opencode-subscription-recheck-2026-12-02.md；尚在执行，不视为通过。
- Claude 首检会话 local_30d92293-cb43-480f-9283-cfd87d4acda5 正在处理 14 项失败；导出页会话 local_e50c54fa-c2df-4401-b0d3-dc75586c9457 正在补充失败、草稿保留、重试及路径断言。Codex 对此前版本独立复跑为 39 通过、1 失败（UI-04 找不到纯净分按钮，退出码 1），已排队反馈 Claude；该结果不能代表正在修改的版本。
- Claude 已补齐导出测试 fmt 导入。Codex 使用项目 Go、CGO_ENABLED=0 交叉编译含测试文件：linux/amd64、darwin/amd64、darwin/arm64 均退出 0；这不是对应平台的运行或实机验收。
- OpenCode 订阅复验阶段反馈：两个弹窗集成测试共 17 项通过，但两条设置页回归因查找旧的可编辑订阅地址控件失败，保存断言未执行；实际 PATCH 与两个入口仍在核实，最终结论以报告为准。
- 业务续审 02/03 已分派 Claude 会话 local_dcedaf32-76a9-4231-9d53-2e15d63a8a43：先处理终态持久化失败与历史读取错误的后端及契约，要求 SQLite 故障注入、恢复和重启验证；暂避其他会话修改的前端、订阅和导出文件。尚未交付或复验。
- OpenCode 导出第四轮因安全限制中断，完整报告未落盘；阶段观察尚待核实，导出 P0 未关闭。

| 批次 | 任务 | 状态 | 交付与复验 |
| --- | --- | --- | --- |
| 1 | 报告 02：Windows 导出、下载及备份安全落盘；相关 03/08 回归 | Windows 定向通过；POSIX 清理竞态返工中，待 OpenCode 复验 | no-clobber 必须是目标被替换后仍不覆盖；成功发布后不能按重占用的 tempPath 删除新文件；保留 ACL、旧文件保护、重解析点、清理传播和排序回归。 |
| 2 | 报告 03：全量测试、lint 和跨平台夹具 | 待分派 | 定位真实故障及平台差异，恢复有意义的质量门禁，不靠删除断言或无替代跳过制造绿灯。 |
| 3 | 报告 04、13、16：首检、七页可见性、可访问性与用户流程 | OpenCode 补充完成，Claude 前端修复中 | 已取得无遮挡矩阵；重点修复部分失败弹窗焦点、首检暂缓与提交前范围提示、进入概览后的结果刷新，以及窄窗节点表布局。 |
| 4 | 报告 05–07、09：凭据预览、订阅 URL 脱敏、分发授权和导出历史 | 订阅 01/04/05 开发及定向测试通过，待 OpenCode 复验；02/03、其余报告待分派 | 两个实际编辑入口和 mutation payload 已有组件集成覆盖；有效 Cron/请求配置加 SQLite trigger 的事务回滚测试通过。其余凭据预览、授权、历史恢复与完整流程仍未验收。 |
| 5 | 报告 10–12、14–15：进程与窗口、导航、推荐一致性、设置和趋势 | 待分派 | 对照实际平台与用户路径复现、修复、补测试与独立验收。 |
| 6 | 报告 01 和未覆盖项：双平台安装包、签名、升级回退、完整业务链、可访问性与性能 | 待分派 | 建立各平台/架构的可追溯构建和运行证据；外部证书、授权或缺失平台条件应明确记录，不得冒充通过。 |
| 7 | 全面复审 | 待执行 | 每批开发完成后由 OpenCode 复验；所有批次后重新完整审查，新增问题继续循环，直至发布条件逐条有证据支持。 |

## 执行约定

1. 每项任务写明问题编号、实际修改、开发自测结果、OpenCode 复验结论、剩余风险和证据路径。
2. 不把“源码可构建”“测试进程结束”或模型文字声称当作测试通过；检查原始输出、代码和运行行为。
3. 复现与安全测试使用隔离用户数据和合成凭据，避免覆盖真实用户数据。
4. 任何未经验证的需求保持未完成；报告中的静态推断先复现或核实，再确定修复方案。
5. 上线放行前逐条核对首轮报告、后续报告、产品平台决策和正式发布证据。不能因当前机器不具备 macOS 或签名条件而将其标记为完成。

## 2026-12-02 续接记录

- OpenCode 订阅 01/04/05 独立复验报告已完成并核对 SHA-256：`74187F2DD25561918256040BA9A31E9C4ACF9069E451EB36DD2C8DE8F4937267`。01 仍不通过：混合字面/百分号编码掩码可经两条 Go PATCH 分支落库并在回环刷新变成字面 `***`；完整合法令牌 `prefix***suffix` 在编辑时被误拒；两条旧地址控件选择器回归失败。04、05 仅 Windows 定向通过，各重复 3 次；测试范围限制和未覆盖项以报告为准。
- Claude Desktop 开发会话 `local_dcedaf32-76a9-4231-9d53-2e15d63a8a43` 已接收 01 返工任务。首轮仅改动两个前端组件和 API 错误包装，Codex 检查发现 `engine/internal/store/store.go` 两处仍按整串 `***` 拒绝，不能关闭问题；已再次要求统一按 URL 参数解码后“参数值恰好等于 `***`”判断，并补齐两条 PATCH 分支、两个生产入口和测试断言。
- 在 01 完成前不安排 OpenCode 复验；Claude 必须先报告真实命令与退出码，再由 OpenCode 在当前工作区独立复验，报告绑定复验时的源码指纹。
- Codex 独立验证返工后的当前源码：`pnpm exec vitest run frontend/src/components/subscription-edit-dialog.integration.test.tsx frontend/src/components/import-subscription-dialog.integration.test.tsx frontend/src/components/subscription-edit-fix.test.tsx` 为 23/23 通过；`go test ./internal/api -run 'TestIssue01|Test.*Subscription' -count=1` 退出码 0；`go test ./internal/api -run '^$'` 退出码 0。`go test ./internal/store` 仍被无关的 Windows 数据库权限 666 与句柄清理锁定失败阻断，不能当作全包通过。
- 已启动 OpenCode 当前源码独立复验，目标报告 `reports/opencode-subscription-recheck-2026-12-02-r2.md`；在报告落盘前 01/04/05 均保持未验收。
- OpenCode 第二轮报告已落盘并核对 SHA-256：`03A58D0E3B6475D7492E4FA2C305732FF0AEC110A3778B5B22E3AC943C0AB0FE`。01 的两个生产入口、两条 Go PATCH 分支、掩码解码拒绝、合法 `prefix***suffix`/`Kioq`、回环刷新三轮均通过；04、05 的 SQLite 故障回滚与解除故障后成功各三轮通过。01 仍暂不关闭，因为仓库原版 `settings-subscriptions.test.tsx` 和 `settings-engine.test.tsx` 各有一条旧的 `getByLabelText('订阅地址')` 选择器失败，导致定向回归 73 通过、2 失败、退出码 1；临时只读文本选择器对照 2/2 通过。报告完整记录了命令、退出码、SHA-256 和未覆盖范围。
- OpenCode 复验过程未将产品改动作为交付；当前工作区继续保留并行 Claude 的未提交改动和报告文件。下一项开发任务是由 Claude 只修复上述两条仓库回归选择器并补上有效断言，随后 Codex 定向复跑，再由 OpenCode 复验收口。
- Claude 已在 `frontend/src/pages/settings-subscriptions.test.tsx:409` 和 `frontend/src/pages/settings-engine.test.tsx:430` 将旧的 `getByLabelText('订阅地址')` 改为精确只读脱敏文本选择器，保留后续保存、同步和 payload 断言。Codex 独立复跑五个订阅测试文件为 5 个文件、61/61 通过；Go API 定向测试退出码 0；`git diff --check` 无新增错误。等待 OpenCode 第三轮复验后再关闭 01。
