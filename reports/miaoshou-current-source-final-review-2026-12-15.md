# IPCheck 当前源码最终同快照复审

日期：2026-12-15
工作区：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`

## 1. 结论

**Verdict：REVISE / NO-GO。**

当前源码未发现已确认的 P0 或 P1 代码缺陷；本轮定向 Go/前端测试通过，重点修复路径在当前工作树中均可见。但当前候选不能支持正式上线：旧验证汇总绑定的是 `b4d8ea…`，早于当前源码；没有针对当前快照重新生成的全量 build、race、vet、UI/native-window、QA package、安装包与发布证据；签名/公证、Intel x64、Windows 原生运行、VoiceOver/NVDA 仍是开放发行门禁。

因此不能继承旧汇总的 PASS，也不能给 APPROVE。最小修复/验收清单见第 11 节。

## 2. 快照与范围

### 2.1 审前与审后指纹

- HEAD（审前/审后）：`0a686489a9742eace5991c960db2d1b52ffdbac2`
- 用户提供的当前 qa-source-v1 审前源码指纹：`0527acf565aa2aa27bccc948ca09904128e0dc90c68124b07b03bce08f8bd3c3`
- 本任务期间未修改源码、未执行 Git 写操作；因此审后源码指纹仍为：`0527acf565aa2aa27bccc948ca09904128e0dc90c68124b07b03bce08f8bd3c3`
- 用户指出的 20:39 后变更在当前工作树中仍存在，至少涉及 `frontend/src/pages/RunsPage.tsx`、`frontend/src/pages/SettingsPage.tsx`、`engine/internal/api/subscriptions.go`、`engine/internal/scheduler/scheduler.go`、`engine/internal/store/store.go` 等。
- 当前关键文件 SHA-256 已在审查记录中读取；例如：
  - `frontend/src/pages/RunsPage.tsx`: `4d35fe60079dab802f38d23dd9493336340dbb802e70f03025037a62a572d4ab`
  - `frontend/src/pages/SettingsPage.tsx`: `3b6df224918c545d1f2cf105d80410424ead2a324ddb5ae49ba2d6011039d4a2`
  - `engine/internal/api/subscriptions.go`: `ff201d49e308d9760328371b965a51270ace41e36eafc1b8d94cd29cc3a9456f`
  - `engine/internal/scheduler/scheduler.go`: `8d134af92c7a5c02ac66d27b3082298a77b134518a7946b1144de4ab58eca5ed`
  - `engine/internal/store/store.go`: `79b405f1107878836260a32cef2a5ca23a57a89870391733c63f333418a8df71`

### 2.2 审前状态

- 主检出 HEAD 为 `0a686489`，工作树存在候选未提交修改。
- `engine` 工作树与主检出一致；存在 Go 源码修改及新增测试。
- 未发现项目自身 Electron、Go、Node/Vite、pnpm 或测试进程；宿主应用进程不计为项目运行进程。
- `git diff --check` 未报告空白错误。
- 本任务仅新增本报告，未修改源码、Git 或其他报告。

## 3. 旧验证汇总的覆盖面与失效边界

文件：`build/qa-review-20261215-UwwdQa7W/verification-summary.json`。

该文件现在存在，声明覆盖：

- 前端 1146 tests / 83 files
- `go test -race -count=1 ./...`
- `go vet ./...`
- TypeScript、ESLint、生产构建
- QA integration 16/16、smoke、frontend budget、QA package
- native window matrix 28/28 pages、2/2 modals
- 取消/焦点及设置/恢复回归
- upgrade/rollback
- Windows `GOOS=windows GOARCH=amd64 go test -c`

但该文件的 candidate source 是 `b4d8ea302359de55d0ecd3f5b17604e6af155e31f445756e6bdad2c4b19b74fd`，不是当前 `0527acf5…`。其时间为 `2026-12-15T12:39:15Z`，而当前源码在其后又修改了 Runs、Settings、subscriptions、scheduler、store 等关键文件。因此：

- 旧汇总可以证明曾经计划/覆盖过哪些检查；
- 旧汇总不能证明当前工作树的实现、截图、构建产物、包哈希或日志仍一致；
- 旧汇总中的 PASS 不纳入当前候选通过结论；
- 旧汇总自身仍列出发行阻断：unsigned/un-notarized、Intel 证据缺失、Windows native 证据缺失、VoiceOver 证据缺失。

## 4. P0-P3 统计

三类分别统计，彼此不合并；发行门禁仅计平台/发布阻断，不重复计入代码缺陷。

| 分类 | P0 | P1 | P2 | P3 | 合计 |
|---|---:|---:|---:|---:|---:|
| 已确认代码缺陷 | 0 | 1 | 0 | 0 | 1 |
| 待证据风险 | 0 | 1 | 5 | 1 | 7 |
| 发行门禁 | 0 | 1 | 4 | 0 | 5 |

**已确认代码缺陷：P1 1 项（BUG-ENG-STALE-01）。** 成功节点替换阶段的 stale CAS 错误被字符串匹配误分类为 `STORE_ERROR`，丢失 `errors.Is` 语义，调度器可能把 stale 当普通失败并推进 `next_update_at`。即使修复该项，当前候选仍因全量和真实平台发行证据不足而 NO-GO。

## 5. 重点代码复审

### 5.1 Runs 取消目标与确认框

**判断：实现基本关闭初始问题；存在 P1 待证据风险 `EVD-RUN-01`。**

证据：

- [RunsPage.tsx:384](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/RunsPage.tsx:384) 仅为 running/queued 任务建立取消目标。
- [RunsPage.tsx:393](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/RunsPage.tsx:393) 确认文案绑定目标 ID；确认后仍对冻结的 `target.id` 调用取消。
- [confirm-dialog.tsx:47](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/components/confirm-dialog.tsx:47) 实现初始焦点、Tab 圈定、Esc 取消和关闭归焦。

风险：确认等待期间若 SSE 已断开，`stream.job` 为空，前端无法在发请求前确认列表缓存中的同 ID 任务是否已终态，仍会调用服务端并依赖 409 返回。服务端目标 ID 没有错投风险，但候选包需验证断流、A 终态、B 接任、重复点击和 409 文案，确认不会出现错误状态或旧任务结果污染。

### 5.2 SSE、补写持久化与 100 条边界

**判断：代码路径已实现，定向测试通过；仍有 P2 同快照证据缺口 `EVD-RUN-02`。**

- [frontend/src/api/runs.ts:51](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/api/runs.ts:51) 提供 retry persistence API。
- [frontend/src/api/runs.ts:168](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/api/runs.ts:168) 支持 `lastEventId`、重连和空闲超时。
- `engine/internal/store/runs.go:103` 将 `limit <= 0` 定义为全量读取；后端当前列表入口使用 0，不存在静默 100 条上限。
- 当前前端定向测试明确覆盖 250 条历史和 251 节点分页。
- 补写状态在 Runs 页面有 `persistencePending` 告警及 retry 入口，后端路由在 `engine/internal/api/runs.go` 中存在。

仍需当前快照的真实 Electron/engine 复验：SSE 断线后 Last-Event-ID 重放、A→B→A 竞态、补写失败后重试/重启、100/101/250 条历史。

### 5.3 设置跨页草稿与评分部分成功

**判断：代码确认已覆盖要求，无当前确认缺陷。**

证据：

- [SettingsPage.tsx:166](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/SettingsPage.tsx:166) 重置只删除当前组草稿。
- [SettingsPage.tsx:187](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/SettingsPage.tsx:187) 提交只用服务端基线合入当前组。
- [SettingsPage.tsx:201](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/SettingsPage.tsx:201) 评分门槛和权重分步保存，并区分门槛成功/权重失败。

P2 风险：这是跨请求部分成功，不是事务；需同快照验证重复提交、刷新、网络失败、重试和服务端 refetch 后显示。

### 5.4 备份恢复、确认、焦点与 LAN 失败

**判断：代码确认有前置校验和确认门槛；同快照 UI 证据仍缺。**

- [SettingsPage.tsx:250](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/SettingsPage.tsx:250) 阻止重复恢复。
- [SettingsPage.tsx:255](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/SettingsPage.tsx:255) 校验 16 MB、空文件、读取失败和 JSON 解析失败。
- [SettingsPage.tsx:305](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/SettingsPage.tsx:305) 解析完成且用户确认后才调用 restore。
- [SettingsPage.tsx:339](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend/src/pages/SettingsPage.tsx:339) 显示 LAN 应用失败。

P2 待证据 `EVD-SET-01`：缺少当前快照的真实 Electron 页面矩阵、键盘轨迹、错误/空/恢复状态和焦点归还证据。

### 5.5 订阅刷新 stale/CAS

**判断：确认 P1 代码缺陷 `BUG-ENG-STALE-01`：成功节点替换阶段的 stale CAS 错误传播被破坏。**

调用链证据：

- Store 定义 `ErrSubscriptionStale = errors.New("store: subscription stale")`，成功替换 CAS 条件不匹配时直接返回该 sentinel：[engine/internal/store/store.go:30](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store.go:30)、[engine/internal/store/store.go:1108](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store.go:1108)。其错误文本不包含“已过期”或“并发修改”。
- API 成功刷新写回分支按 `strings.Contains(err.Error(), "已过期") || strings.Contains(err.Error(), "并发修改")` 判断 stale；匹配时创建的 `refreshError` 也没有 `cause`：[engine/internal/api/subscriptions.go:633](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go:633)。因此 `ErrSubscriptionStale` 会落入普通 `STORE_ERROR` 分支，转换为不带 cause 的 `refreshError`。
- `refreshError.Unwrap()` 只返回 `cause`：[engine/internal/api/subscriptions.go:473](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go:473)。`RefreshSubscription` 将包装错误直接返回：[engine/internal/api/subscriptions.go:773](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go:773)。
- Scheduler 只有在 `errors.Is(refreshErr, store.ErrSubscriptionStale)` 为真时才跳过 `next_update_at` 推进：[engine/internal/scheduler/scheduler.go:257](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/scheduler/scheduler.go:257)。当前 API 包装丢失 sentinel 后，该 stale 进入普通失败分支，随后执行刷新后重读订阅并计算/尝试推进 next 的逻辑（scheduler.go:265-290）。因此并发编辑后旧刷新虽未污染节点，但会错误地按普通失败消耗该次调度周期。

测试缺口：`TestRefreshRace_URLModified` 启动 `refreshDone <- server.RefreshSubscription(...)`，完成后只判断通道已结束，再验证新 URL、节点未污染和 `LastError` 不变；没有接收和断言 `refreshDone` 的 error 值。参见 [subscription_refresh_race_test.go:121](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscription_refresh_race_test.go:121)、[subscription_refresh_race_test.go:138](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscription_refresh_race_test.go:138)。其 `TestRefreshRace_FailureAfterEdit` 只覆盖失败状态记录 CAS 的另一路径，并未覆盖成功节点替换阶段 CAS。scheduler 的 stale 测试直接让回调返回 `store.ErrSubscriptionStale`，绕过 API 包装层，也不能发现本问题。

最小修复：成功写回分支使用 `errors.Is(err, store.ErrSubscriptionStale)`，创建 `REFRESH_STALE` 时设置 `cause: err`；其他存储错误仍映射 `STORE_ERROR`。不要用错误文本做类型/控制流判断。

验收标准：

1. 更新 `TestRefreshRace_URLModified`，接收返回错误并同时断言 `errors.Is(err, store.ErrSubscriptionStale)` 为 true（必要时断言 API HTTP 状态为 409、码为 `REFRESH_STALE`）。
2. 增加端到端 scheduler 测试：真实 API `RefreshSubscription` 回调在节点下载屏障期间发生 URL/Cron/启停并发修改；释放旧响应后确认 stale 可经 `errors.Is` 传播，且 `next_update_at` 不推进，后续 tick 可按新配置重试。
3. 定向运行 API 与 scheduler 测试，再运行 Go race 相关包；结果绑定修复后冻结快照。

另有 P2 待证据 `EVD-ENG-01`：修复后仍需在同一快照运行 URL/Profile/停用/删除并发矩阵，确认旧刷新结果不覆盖新配置。

### 5.6 Cron next_update_at、LAN 恢复、退出

**判断：实现和定向测试存在；完整发行证据不足。**

- `engine/internal/scheduler/scheduler.go` 当前在刷新后重新读取订阅，并以 CAS 更新 next update；新增 `subscription_schedule_race_test.go`。
- `engine/internal/api/m5.go` 当前恢复后读取最终设置并同步 `applyDistributionSecurity`，新增 `restore_lan_sync_test.go`，覆盖开启/关闭/保持/失败路径。
- `engine/internal/check/shutdown_pressure_test.go` 覆盖取消阻塞刷新、等待释放和关闭后拒绝新请求。

P2 待证据 `EVD-ENG-02`：真实独立 engine 进程的阻塞刷新、scheduler stop、serve error、Store.Close 顺序以及强杀持锁恢复未在当前快照运行。

## 6. 安全、隐私与发布风险

### 6.1 代码安全审查

除 `BUG-ENG-STALE-01` 外，本轮未确认新的 P0-P1 安全漏洞。恢复入口先解析文件并确认；Runs ID 通过 API 路径编码；导出页对真实凭据有明确确认提示，未见本轮重点变更引入日志泄露证据。

P3 `SEC-01`：导出页注释和提示明确真实凭据可能进入实时预览与剪贴板；这是已知高敏感操作风险，不是当前新增缺陷，但当前快照仍需确认无凭据进入报告、日志和 QA 产物。

### 6.2 Windows ACL

`engine/internal/store/store_acl_windows.go` 当前实现首次目录创建的安全 DACL 路径，并有 `store_acl_first_open_test.go`。但 macOS 不能证明 Windows 的 owner、DACL/ACE、protected 状态，以及 DB/WAL/SHM/lock 实际继承结果。

`RLS-WINDOWS-NATIVE/P2`：仅有 Windows cross-compile 或静态代码不能替代真实 Windows Electron 托管、Go 直启、首次建库、既有目录、多进程、强杀持锁恢复。

### 6.3 发布门禁

- `RLS-SIGN/P1`：没有当前快照候选包的有效 Developer ID 签名、公证和 Gatekeeper 证据。
- `RLS-INTEL/P2`：没有 Intel x64 Electron runtime、目标机启动和 sidecar 证据。
- `RLS-WINDOWS/P2`：没有 Windows 实机安装、ACL、运行时和恢复证据。
- `RLS-VOICEOVER/P2`：没有当前候选的 VoiceOver/NVDA 读屏名称、焦点、状态和错误播报记录。
- `EVD-FULL/P2`：当前源码之后未重新执行并绑定全量 typecheck、lint、build、race、vet、QA integration、smoke、QA package、native window matrix、安装升级回退；旧汇总不能代替这些检查。

## 7. 当前快照实际执行命令与结果

以下命令均在当前工作树执行，按顺序运行，未遇到临时失败，未发生重试：

1. `cd /Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine && go test -count=1 ./internal/api ./internal/check ./internal/scheduler ./internal/store`
   - 通过。
   - `api 7.386s`、`check 32.100s`、`scheduler 3.427s`、`store 7.428s`。
2. `cd /Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1 && pnpm exec vitest run frontend/src/api/runs.test.ts frontend/src/pages/runs-page.test.tsx frontend/src/pages/settings-engine.test.tsx frontend/src/pages/settings-subscriptions.test.tsx frontend/src/components/confirm-dialog.test.tsx`
   - 通过。
   - 实际匹配 4 个测试文件、93 项测试通过；`confirm-dialog.test.tsx` 不存在于当前路径，因此 Vitest 未将其计入测试文件。
   - 覆盖 Runs API 11、settings subscriptions 14、settings engine 31、RunsPage 37；包含 250 条历史和 251 节点分页回归。

未执行且不能宣称通过：全量 UI、typecheck、lint、build、Go race/vet、QA integration、smoke、QA package、native window matrix、真实 Electron、Windows 实机、签名/公证、Intel x64、VoiceOver/NVDA。

## 8. 已确认代码缺陷、待证据风险、已排除项

### 已确认代码缺陷

- P0：0
- P1：1：`BUG-ENG-STALE-01`，成功节点替换 CAS 返回 `ErrSubscriptionStale` 后被 API 字符串判定误分类为 `STORE_ERROR`，错误链不再满足 `errors.Is`；scheduler 随后可能推进 `next_update_at`。
- P2：0
- P3：0

### 待证据风险

- P1 `EVD-RUN-01`：SSE 断流期间取消确认目标与列表终态的真实交错复验缺失；当前代码会在无法由 stream 确认时依赖服务端 409。
- P2 `EVD-RUN-02`：SSE 重放、补写、重启、100/101/250 条历史的同快照证据缺失。
- P2 `EVD-SET-01`：设置跨页、评分部分成功、恢复确认/焦点/LAN 失败的真实 Electron 矩阵缺失。
- P2 `EVD-ENG-01`：订阅刷新 stale/CAS 与 Cron 竞态的同快照并发实证缺失。
- P2 `EVD-ENG-02`：真实 engine 退出顺序、强杀持锁恢复、LAN 运行态恢复缺失。
- P3 `SEC-01`：真实凭据预览/剪贴板的发布前隐私回归尚未绑定当前候选。

### 已排除项

- 旧报告中“当前不存在验证汇总”的判断已排除；当前文件确实存在，但它绑定旧候选。
- 旧汇总的 PASS 被排除为当前候选证据；其覆盖面被保留，结论不被继承。
- 当前定向测试中未发现 Runs 250 条历史、251 节点分页、SSE 解码或设置定向测试失败。
- 除 `BUG-ENG-STALE-01` 外，本轮未发现其他 P0/P1 代码级数据破坏、未授权恢复或明显凭据日志泄露缺陷。

## 9. 正式发行判定

**NO-GO。** 当前候选存在已确认的 P1 `BUG-ENG-STALE-01`，且正式发行还需要同一当前源码指纹绑定的构建、包、截图、日志和平台证据。修复代码缺陷并完成下述发行门禁前不得 APPROVE。尤其是：

1. 当前源码变更晚于旧验证汇总，旧产物无法认证当前源码。
2. 未完成当前快照的全量质量门禁与构建产物哈希绑定。
3. 未完成签名/公证和干净 macOS 安装启动验证。
4. 未完成 Intel x64 实机/运行时验证。
5. 未完成 Windows 实机 ACL、Electron/Go 双入口、多进程和强杀恢复验证。
6. 未完成 VoiceOver/NVDA 真实读屏验证。

## 10. 最小修复/验收清单

1. 修复 `BUG-ENG-STALE-01`：以 `errors.Is(err, store.ErrSubscriptionStale)` 识别成功替换 CAS 失败，并在 `refreshError` 上保留 `cause: err`；增加 API 返回 sentinel 断言和真实 scheduler 回调端到端不推进 `next_update_at` 的测试。修复后冻结工作树并重新计算 qa-source-v1 指纹；禁止测试期间继续改写关键文件。
2. 在该冻结快照重新运行并保存全量 `pnpm test:ui`、typecheck、lint、build、Go `-race -count=1 ./...`、vet、QA integration、smoke、QA package、native window matrix，并将所有产物哈希绑定该指纹。
3. 真实 Electron 复验取消确认断流/终态交错、SSE Last-Event-ID、补写重试/重启、设置跨页/部分成功/恢复确认、键盘焦点和空/错/恢复状态。
4. 用真实独立 engine 进程复验 ENG-01/02/03/04：刷新 stale/CAS、Cron next_update_at、LAN 恢复失败可见性、阻塞退出和强杀持锁恢复。
5. 在 Windows 实机分别验证 Electron 托管和 Go 直启默认 data 目录，逐项记录 DB/WAL/SHM/lock owner、DACL/ACE、protected 状态和恢复结果。
6. 生成 macOS signed/notarized 候选包，覆盖 arm64 与 Intel x64 目标证据，并在干净目标机完成安装、启动、升级、回退。
7. 对同一候选执行 VoiceOver 与 NVDA 读屏验收，记录 accessible name、焦点、checked 状态、错误播报和 Esc/Tab/Shift+Tab 行为。

在上述清单完成且无新的 P0-P3 代码缺陷前，保持 `REVISE / NO-GO`。
