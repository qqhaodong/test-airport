# IPCheck 2026-12-15 最终上线前全面复审

## 1. 范围与证据边界

- 复审工作树：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`
- 基线 HEAD：`0a686489a9742eace5991c960db2d1b52ffdbac2`
- 用户提供的基线源指纹：`20f7d4fc…`
- 当前候选 qa-source-v1：`b4d8ea302359de55d0ecd3f5b17604e6af155e31f445756e6bdad2c4b19b74fd`
- 本次审查仅新增本报告；未修改源码、Git 或其他报告，未使用真实用户数据。
- `build/qa-review-20261215-UwwdQa7W/verification-summary.json` 在当前检出中不存在，无法核对该汇总文件及其引用证据；以下结论以当前工作树代码、测试文件和本轮定向测试为准。

初始状态核对：根目录 HEAD 仍为基线提交；候选修改均在未提交工作树中。`engine` 子目录同样位于 `0a686489`，存在候选修改和新增测试。审查开始时未发现本项目的 Go、Electron、Vite、pnpm 或测试进程；仅发现妙手/ZCode/Codex 等宿主进程。工作树另有多份未跟踪报告、候选新增测试及 `scripts/evidence/fixtures/__pycache__/`，均未被本次审查删除或修改。

## 2. Verdict

**最终结论：REVISE / NEEDS HUMAN；正式发行 NO-GO。**

当前候选的代码和定向自动化已经关闭了用户列明的大部分初始交互/设置问题，并对 ENG-01/02/03/04 增加了实现与测试保护；因此可以进入“发布候选阶段的冻结快照复验”。但当前证据不能支持正式上线批准：缺失用户指定的验证汇总 JSON，未提供候选安装包及哈希绑定，也没有真实 macOS 签名/公证、Intel x64、Windows 实机 ACL/WAL/SHM/lock、多进程强杀恢复、VoiceOver/NVDA 和干净目标机安装升级回退证据。

## 3. P0-P3 统计

统计按“代码问题/待证据风险/发行门禁”分开，不把证据缺口伪装成代码缺陷。

| 分类 | P0 | P1 | P2 | P3 | 合计 |
|---|---:|---:|---:|---:|---:|
| 当前代码已确认问题 | 0 | 0 | 0 | 0 | 0 |
| 待证据风险 | 0 | 0 | 4 | 0 | 4 |
| 已排除项 | 0 | 0 | 1 | 0 | 1 |
| 正式发行门禁 | 0 | 2 | 2 | 0 | 4 |

待证据风险：`EVD-01` 汇总证据缺失、`EVD-02` ENG-04 真实引擎退出顺序未验证、`EVD-03` 全部真实 UI/键盘/空错恢复状态未完成候选包复验、`EVD-04` Windows 首次建库与非 Windows 回归未完成实机证据。发行门禁：`RLS-001` 签名/公证/候选包链缺失，`RLS-002` Intel x64 目标证据缺失，`RLS-003` Windows 实机证据缺失，`RLS-004` VoiceOver/NVDA 读屏证据缺失。

## 4. 已确认关闭项

### 4.1 初始六项交互/设置问题

1. **Runs 取消目标错位：代码已关闭。**
   - 证据：[frontend/src/pages/RunsPage.tsx](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/RunsPage.tsx:384-431)。打开确认时冻结 `cancelTargetJob`，确认后只对冻结的 `target.id` 调用取消，并在最新任务已终态时拒绝操作。
   - 影响验收：A 进入确认、A 终态、B 接任时不会将确认动作改投 B；仍需真实 Electron 交错复验作为发布证据。

2. **Runs 自绘确认框焦点、Esc、归焦：代码与组件测试路径已关闭。**
   - 证据：[frontend/src/components/confirm-dialog.tsx](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/components/confirm-dialog.tsx:49-85,87-119)，包含初始焦点、焦点循环、Esc、`aria-modal` 和关闭归焦。
   - 仍缺：真实 Electron 与 VoiceOver/NVDA 的最终证据。

3. **设置跨页草稿误保存/重置：代码已按当前组修复。**
   - 证据：[frontend/src/pages/SettingsPage.tsx](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/SettingsPage.tsx:166-184,187-243)。重置只清理当前组，提交只以服务端基线合入当前组 payload。

4. **评分部分成功语义：代码已提供分阶段反馈。**
   - 证据：[frontend/src/pages/SettingsPage.tsx](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/SettingsPage.tsx:195-234)。门槛失败终止后续写入；门槛成功而权重失败时明确提示“门槛已保存”，避免误报为整体失败。
   - 注意：这不是跨请求事务；发布复验仍应核对重复提交、失败重试和 refetch 后状态。

5. **备份恢复未确认即 POST：代码已关闭。**
   - 证据：[frontend/src/pages/SettingsPage.tsx](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/SettingsPage.tsx:250-335)。文件先做大小、空文件、JSON 和影响范围解析，再通过确认框；`restore.isPending` 阻止重复提交。

6. **补写持久化无前端闭环：代码已关闭。**
   - 证据：[frontend/src/api/runs.ts](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/api/runs.ts:51-59) 提供 retry API；[frontend/src/pages/RunsPage.tsx](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/RunsPage.tsx:620-641,971-984,1237-1247) 对 `persistencePending` 显示告警和重试入口；后端 [engine/internal/api/runs.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/runs.go:656-673) 区分不可重试、重试中、引擎关闭和持久化未确认。

## 5. 引擎专项

### ENG-01：订阅刷新并发、来源快照和删除

**判断：代码保护已落地，定向测试通过；发布前仍需确认候选证据链。**

- 刷新开始捕获完整订阅快照：[engine/internal/api/subscriptions.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go:528-549)。
- 节点替换使用快照 CAS；并发修改时返回 `REFRESH_STALE`，丢弃旧响应：[engine/internal/api/subscriptions.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go:601-612)。
- 失败状态以 URL、enabled、revision 条件更新：[engine/internal/store/store.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store.go:1055-1074)。节点写入入口也带 guard：[engine/internal/store/store.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store.go:1077-1079)。
- 结论：当前候选已不支持旧报告中“按 ID 无条件写回”的基线结论；仍应在冻结候选上保留 URL/Profile/停用/删除四类屏障证据。

### ENG-02：Cron、启停与 next_update_at

**判断：代码保护和屏障测试已关闭旧竞态。**

- 刷新后重新读取订阅，并基于新快照计算下次时间：[engine/internal/scheduler/scheduler.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/scheduler/scheduler.go:233-285)。
- `SetSubscriptionNextUpdate` 以 enabled、Cron、旧 next 和 revision 做 CAS，条件不匹配静默丢弃：[engine/internal/store/store.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store.go:833-860)。
- 新增屏障测试覆盖 Cron 修改和停用：[engine/internal/scheduler/subscription_schedule_race_test.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/scheduler/subscription_schedule_race_test.go:57-180)。

### ENG-03：LAN 恢复同步

**判断：代码、运行态测试和失败可见性测试已关闭旧缺口。**

- 恢复事务成功后读取最终设置并调用 `applyDistributionSecurity`：[engine/internal/api/m5.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/m5.go:894-919)。
- 新增测试覆盖 LAN 开启、关闭、保持状态、未装配服务和应用失败：[engine/internal/api/restore_lan_sync_test.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/restore_lan_sync_test.go:14-220)。
- 失败不再静默，状态视图通过 `lanApplyError` 反馈；前端也展示该警告：[frontend/src/pages/SettingsPage.tsx](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/SettingsPage.tsx:334-347)。

### ENG-04：退出

**判断：Runner 层取消/等待保护已通过测试，但完整引擎退出顺序仍为待证据风险。**

- Scheduler Stop 最多等待 2 秒：[engine/internal/scheduler/scheduler.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/scheduler/scheduler.go:173-185)。该超时不能单独证明 Store 竞态已发生，也不能证明所有异常分支安全。
- 新增测试验证独占刷新被 Shutdown 取消、Shutdown 等待 release、关闭后拒绝新请求：[engine/internal/check/shutdown_pressure_test.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/check/shutdown_pressure_test.go:9-132)。
- 仍缺：真实引擎进程在阻塞刷新、Store 阻塞和 `serveErr` 异常分支中退出，记录 Scheduler、Runner、分发服务和 Store.Close 的实际顺序。

## 6. Runs、SSE、边界与持久化

- SSE 服务支持 `Last-Event-ID` 请求头/查询参数并从指定事件序号订阅：[engine/internal/api/runs.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/runs.go:675-718)。前端使用带授权的独立流实现，避免总时长超时：[frontend/src/api/runs.ts](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/api/runs.ts:17-23,168-180)。
- 当前 `handleListRuns` 使用 `ListCheckRuns(ctx, 0)`，代码注释明确 `0 = 不限`，没有旧的静默 100 条历史上限：[engine/internal/api/runs.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/runs.go:558-604)。
- 取消按 URL 中的目标 ID执行，并对不存在/非运行状态返回可判定错误：[engine/internal/api/runs.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/runs.go:642-654)。
- 补写持久化前端和后端闭环已见第 4.1 节。
- 当前前端定向测试覆盖 `runs.test.ts` 与 `runs-page.test.tsx`；包含 251 节点分页回归。未提供 100 条真实历史数据的候选包证据，建议冻结候选后补充 100/101 条历史、重启后查询和 SSE A→B→A 延迟回调测试。

## 7. 设置、空/错/恢复与 LAN 失败

代码已覆盖以下路径：备份文件大小/空文件/JSON 错误、确认取消、恢复重复提交保护、当前设置组提交、评分权重不合法、门槛/权重部分成功、LAN 恢复后监听范围同步和 LAN 应用失败反馈。对应代码见 [frontend/src/pages/SettingsPage.tsx](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/SettingsPage.tsx:187-351) 与 [engine/internal/api/m5.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/m5.go:275-316,861-920)。

本轮不能把这些代码路径等同为全部 UI 通过：缺失验证汇总 JSON，且没有重新执行真实 Electron 的全页面、键盘、空/错/恢复状态矩阵。因此这部分列为 `EVD-03/P2`，不是已确认代码缺陷。

## 8. Windows 首次建库 ACL 与非 Windows 回归

- Windows 代码对不存在的数据目录使用安全 DACL 创建路径：[engine/internal/store/store_acl_windows.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store_acl_windows.go:42-83,86-120)。
- 但既有目录明确“原样接受”，不修改也不拒绝其 DACL：[engine/internal/store/store_acl_windows.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store_acl_windows.go:42-70)。这需要真实 Windows 语义验收：Electron 托管和 Go 直启两种入口、首次建库和既有宽 ACL 目录、DB/WAL/SHM/lock 的 owner/DACL/ACE/protected 状态、多进程并发、强杀持锁后的恢复。
- 当前运行环境为 macOS arm64；无法证明 Windows 实机结果，也无法证明 Intel x64 行为。Windows 代码审查不能替代实机证据，列 `EVD-04/P2` 与 `RLS-003/P1`。
- 非 Windows 回归：本轮 `go test` 在 macOS engine 模块通过，但没有执行 Darwin 交叉编译产物验证，也没有候选安装包运行证据。

## 9. 定向验证结果

实际执行：

- `cd engine && go test ./internal/api ./internal/check ./internal/scheduler ./internal/store`：通过。结果：api 7.587s、check 33.256s、scheduler 3.692s、store 7.622s。
- `pnpm exec vitest run frontend/src/api/runs.test.ts frontend/src/pages/runs-page.test.tsx frontend/src/pages/settings-engine.test.tsx frontend/src/pages/settings-subscriptions.test.tsx`：通过，4 个测试文件、93 项测试通过，总耗时 4.56s。
- 初次在仓库根目录执行 Go 命令因不在 Go module 中失败；随后在 `engine` 模块目录正确重跑并通过。该失败不计为代码缺陷。
- 未执行全量 `pnpm test`、typecheck、build、真实 Electron、真实浏览器矩阵、Windows、签名、公证、Intel x64、VoiceOver/NVDA 或候选包安装升级回退。

## 10. 已排除项

- **导出闭包误报：排除。** 当前审查未发现导出确认/提交使用不同 draft 快照的代码路径；该项不计入缺陷。
- **旧 ENG-01/02/03 基线结论不能直接沿用：排除旧结论。** 当前候选已加入 CAS、修订保护、刷新后重读和 LAN 应用；旧报告基于 HEAD 的“待修复静态缺口”不代表当前工作树状态。

## 11. 正式发行门禁

1. **P1/RLS-001：签名、公证和候选产物链缺失。** 没有真实 `codesign`、公证、Gatekeeper、候选包哈希、干净 macOS 目标机安装/启动/升级/回退记录。工作区测试不能替代发行包验收。
2. **P1/RLS-002：Intel x64 缺失。** 当前环境为 Darwin arm64；没有 x64 构建、sidecar/kernel 兼容性和目标机启动证据。
3. **P1/RLS-003：Windows 实机缺失。** 没有首次建库 ACL、既有目录、DB/WAL/SHM/lock、多进程、强杀恢复及 Electron/Go 双入口的真实记录。
4. **P2/RLS-004：VoiceOver/NVDA 缺失。** DOM、jsdom、Chromium 或合成窗口测试不能替代 VoiceOver/NVDA 的读屏名称、焦点、状态和错误播报证据。
5. **P2/EVD-01：验证汇总缺失。** 当前检出找不到 `build/qa-review-20261215-UwwdQa7W/verification-summary.json`，无法核验其声明的截图、日志、哈希和覆盖数量是否绑定当前候选。

## 12. 最终验收判定

当前代码状态可以进入**修复后候选阶段**，理由是定向 Go/前端测试通过，初始六项已有实现闭环，ENG-01/02/03 有候选代码和屏障/运行态测试，Runs SSE/取消/补写/全量历史读取也有实现证据。

但当前不能进入**正式发行阶段**。在补齐并绑定同一冻结候选的验证汇总、全量 typecheck/build/test、真实 Electron UI/键盘矩阵、ENG-04 真实进程退出压力、Windows 实机 ACL 与恢复、Intel x64、macOS 签名公证、干净目标机安装升级回退和 VoiceOver/NVDA 证据前，发行结论必须保持 `NO-GO / NEEDS HUMAN`。
