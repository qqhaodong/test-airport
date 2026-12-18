# IPCheck 持久化故障独立审验

**日期：** 2026-12-02  
**范围：** 业务续审问题 02「检查终态保存失败」与 03「历史读取错误」  
**结论：** 两项均在事故前完整 `snapshot-followup` 上以可重复故障注入实证。终态保存失败会让 SSE/内存报告显示 `done`，但重启后该记录变成无结果的 `interrupted`；历史查询失败会被多个真实 API 路由折叠成空列表或 `RUN_NOT_FOUND`。UI 契约回放复现了概览和趋势的空态，并验证历史恢复后显示恢复。工作区存在 Claude 并行修改的版本差异，以下结论严格限定于已核验基线及 UI 构建版本。

## 1. 隔离与版本

- **故障基线：** `C:\Users\Admin\AppData\Local\Temp\opencode\batch1-recheck-2026-12-02\snapshot-followup`，来自既有批次复验；创建时间记录为 2026-12-02 02:57。新建 `snapshot-engine` 临时副本，165 个文件路径与该基线一致，仅增加 `internal/api/persistence_fault_probe_test.go`。SQLite 数据库、损坏副本、恢复副本、Go 缓存及临时目录均位于 `C:\Users\Admin\AppData\Local\Temp\opencode\ipcheck-persistence-fault-review-261e8ae8a97647ac9222f493d9f0d33d`。
- **并行写入隔离：** 第一次从工作区直接复制的临时版本在 `store.go` 写入期间取得不一致源码，Go 编译阶段失败（字段/类型不匹配）；该目录及输出已弃用，不作为结果。按用户指示改用上述完整 `snapshot-followup` 重新建立逐文件一致的副本后，才执行故障测试。
- **关键 Go 源码 SHA-256：** 下表的基线值、隔离副本值一致。`api.go`、`runs.go`、`runner.go`、`store/runs.go` 的工作区值在最终核对时也一致。

| 文件 | Snapshot-followup / 隔离副本 SHA-256 | 工作区 SHA-256 | 对照 |
| --- | --- | --- | --- |
| `internal/api/api.go` | `76900E801DE5227C28A8A682FC53707F46DE8B686751A18D11BADBA8F54537DB` | 同左 | 一致 |
| `internal/api/runs.go` | `3E2DB7BB2EDA7FA9F58040DACBFDA5EDF04FBA29EC8B209D37501AF633E987FD` | 同左 | 一致 |
| `internal/check/runner.go` | `3576A47B76688B303B18442FF76551320F9F15409F47298DF1643156C234C552` | 同左 | 一致 |
| `internal/store/runs.go` | `0603B697C2EC4A19296432F803E2D9BB70FD45A64F6A9A42281CC34A45DD60FF` | 同左 | 一致 |
| `internal/api/m4.go` | `84B9A49C5452413E6BC41B0E35FB480DA2DCA74EDE0854ED159E5284F8C59F59` | `1384EDF1BB855823AC4FD1A2C077ACEE4791BE960D8A4F29B0710BF223AD4F50` | **不同** |
| `internal/store/store.go` | `AD8BF47E0B629E6CBB138A47B9771F329B39D07206E868A6D7517118B0556FB3` | `9EAC3BD20019C5C9B40136965DEADA70247D79F4350E5E4290B0728C16826DAF` | **不同** |

`internal/api/m4.go` 与 `internal/store/store.go` 在工作区的哈希与基线不同，且前者包含推荐接口、后者包含存储实现。故推荐接口的响应细节仅作为 snapshot-followup 结论；不能据此宣称 Claude 当前集成版本具有相同响应。问题 02/03 的核心路由和运行/历史状态代码哈希一致，但存储入口文件整体已不同，当前工作区没有在本轮重新执行完整编译或集成验证。`cmd/ipcheck-engine/main.go` 的隔离副本与最终工作区核验值均为 `66F45131561FEC5274C65067E01FAA4A853B9DA9FC7880CA2E7A934ECFF3BAB9`；它不在既有 follow-up 的 15 文件校验表中。探针使用 `Runner.SetOnStateChange` / `SetOnFinished` 模拟该文件中的持久化接线，并自行记录回调写入错误，不冒称启动完整 Go 进程。

- **UI 版本：** 使用已有 Electron 45.2.2 及 `app://` 构建产物的副本，不执行构建。`desktop/dist/main/index.cjs` SHA-256 `7CED9FFA94CD96327432FA811C98A226CBCF5287C82111E9A3CE158B65402CCA`；`frontend/dist/index.html` SHA-256 `08EA5DAC21E3663EEE868DCB2ECD7D3CF3DD2C57F7B8B024ECC16CD186F0E6C1`；引用的 `index-BkqBHHOz.js` SHA-256 `B15C9C260E5C6D0142581E8063F642B7E373FB4AC606BB8B32B3289725A04E19`。这些产物时间为 01:01；工作区 `OverviewPage.tsx` 时间为 03:21，故界面结论只针对该预构建 bundle，不代表 Claude 当前改动后的页面源码。

## 2. 检查终态保存失败（续审 02）

**故障注入：** 在隔离 SQLite 上创建以下触发器拒绝终态 upsert；初始 `running` 行正常写入。检查由一个可控合成 executor 完成。HTTP 请求通过真实 `api.New` handler 监听随机 `127.0.0.1` 端口，使用实际 Bearer/Host 中间件，不是 `httptest.ResponseRecorder` 直接调用 handler。

```sql
CREATE TRIGGER reject_done_run_write
BEFORE UPDATE ON check_runs
WHEN NEW.status = 'done'
BEGIN SELECT RAISE(ABORT, 'injected terminal persistence failure'); END;
```

**实证：** 重复 10 轮，每轮都得到相同状态差异：

| 观察点 | 实际结果 |
| --- | --- |
| `POST /api/v1/runs` | `202 Accepted`，任务 ID 已分配，状态为 `running`。 |
| `GET /api/v1/runs/{id}/events` | HTTP `200 text/event-stream`；收到 `started`、`finished`，终态帧含 `status=done`。 |
| 完成后的 `GET /api/v1/runs/{id}` | HTTP `200`、`done`、`completed=1`、1 条结果。 |
| SQLite `check_runs` | 终态 upsert 被触发器拒绝；仍是此前的 `running` 行，payload 的 `results=[]`、`completed=0`。探针捕获了 SQLite 写入错误。 |
| 重启对账 | 调用生产使用的 `ReconcileInterruptedRuns`，改动 1 条；新 API/Runner 的历史列表返回 `interrupted`、`completed=0`、无结果。 |
| 原请求 ID 重试 | HTTP `202`，仍返回原 ID 和 `interrupted`；executor 调用数不增加。 |
| 原请求 ID、不同请求体重试 | 同样 HTTP `202` 返回原 `interrupted` 任务；探针更换了节点 ID 并打开测速，executor 仍未执行。 |
| 使用新请求 ID 重跑 | HTTP `202`，创建新 ID，最终 `done` 且持有 1 条结果。 |

**状态契约评估：** 当前 `done` 代表执行器完成，而不是“结果已可靠持久化”。`Runner.finish` 先发布内存 `finished` 事件，后调用终态保存回调；回调没有错误返回值。工作区与基线一致的 `main.go` 对保存错误只记日志。因此用户可先收到 SSE `done`，API 详情也显示结果，重启却只剩未完成中间快照。此为实测，不是推断。当前 API 没有独立的 `persistenceStatus`，也不将终态持久化失败反馈给创建任务的客户端。

**安全重试边界：** 同一幂等键重放可防止“响应丢失但服务端已受理”造成重复执行；因此不能把相同键的 `202` 解释为再次执行。本次实测显示，该键目前只按 ID 查找，没有把请求体摘要与 ID 绑定：键复用但请求体改变也会静默返回旧任务。安全约束应是：一次不可变的提交/传输重试沿用同一键；用户确认重新执行时必须产生新键，并把重跑关联至原任务（如 `retryOf`）以保留审计关系。若状态为 `interrupted`，UI 必须明确显示未完成的已保存进度与重新执行动作，不能仅提示“已受理”。同键异请求体应拒绝或要求新键。前端当前活动源码不在本轮基线审验范围，以上 UI 处理是契约要求，不是对当前 UI 实现的断言。

探针使用的原请求和变体为：

```json
{"clientRequestId":"probe-request-original","nodeIds":["probe-node-1"]}
{"clientRequestId":"probe-request-original","nodeIds":["different-node"],"speedTest":true}
{"clientRequestId":"probe-request-retry-2","nodeIds":["probe-node-1"]}
```

## 3. 历史读取错误（续审 03）

**故障注入：** 在隔离库预先保存一条完整 `done` 记录。先关闭 Store，待 SQLite WAL checkpoint 后复制一份完整恢复镜像；仅在故障库删除 `check_runs` 表，再以该故障库重开 Store。因此触发的是可重复的 SQL `no such table: check_runs`，不是仅把 Store 指针关闭，也没有损坏恢复镜像。

```sql
DROP TABLE check_runs;
```

**实证：** 同一临时数据库与恢复镜像，重复 10 轮：

| API 请求 | 故障库实际响应 | 恢复镜像实际响应 |
| --- | --- | --- |
| `GET /api/v1/runs` | `200 {"items":[],"total":0}`，数据库查询错误被静默转为空列表。 | `200`，原 `done` 历史 1 条。 |
| `GET /api/v1/runs/{existing-id}` | `404 RUN_NOT_FOUND`，已存在但无法读取被报成不存在。 | `200`，原报告和结果可读。 |
| `GET /api/v1/recommendations` | `200 hasRun=false`，退化为无检查历史。 | 指定 `runId` 查询 `200 hasRun=true`。 |
| `GET /api/v1/recommendations?runId={existing-id}` | `404 RUN_NOT_FOUND`。 | `200`，对应历史报告恢复。 |
| `GET /api/v1/nodes/latest-results` | `200 results={}`，不表明来源读取失败。 | `200`，合成节点最新结果恢复。 |

恢复验证读取的是故障前关闭 Store 后复制的 intact SQLite 镜像；没有把删表后的故障库伪装成已修复。结论适用于 snapshot-followup 的源码版本。由于工作区 `m4.go` 哈希不同，推荐 API 的两个响应只对该基线实测；`/runs`、详情与最新结果的结果则由哈希未变的 `runs.go`/`api.go` 路径实测。

## 4. 概览与趋势可见状态

此项为**契约回放的桌面观察**，不是 Go API 与 Electron 同一进程的端到端测试。UI 由前述真实 API 探针先取得的状态契约驱动：保留可读的 6 个合成节点，仅把运行历史、推荐和最新结果响应设为 Go 探针实测的空响应；再把同一夹具切换为三条合成历史，模拟数据库读取恢复。Electron 使用独立 `IPCHECK_USER_DATA`，API fixture 只监听随机回环端口；没有真实用户库、订阅或外部目标请求，运行记录 `errors=0`、`outboundBlocked=0`、退出码 0。

- **历史响应为空时，概览：** 实机显示节点总数 `6`、可用/异常 `0`、未检测 `6`；推荐区显示没有结果；运行历史为空。界面没有说明运行历史 API 的数据库读取曾失败。
- **同一响应时，趋势：** 显示“还没有可对比的节点”，并提示“导入节点并完成至少一次检查”，尽管夹具节点目录中已有 6 个节点。这是 `200 empty` 契约被渲染为空历史的可见结果。
- **夹具切回有历史后：** 点击概览“刷新数据”后出现 `qa-history-1..3`、非零统计和推荐；趋势重新进入有 6 个节点/每节点 3 条记录的图表状态。该步骤只证明同一预构建 bundle 能消费空/恢复响应，不证明当前 Claude 源码中的加载/重试状态。

截图和原始观察 JSON（全在临时目录）：

- `C:\Users\Admin\AppData\Local\Temp\opencode\ipcheck-persistence-fault-review-261e8ae8a97647ac9222f493d9f0d33d\ui-evidence\fault-retry3-fault-overview-empty-history.png`
- `C:\Users\Admin\AppData\Local\Temp\opencode\ipcheck-persistence-fault-review-261e8ae8a97647ac9222f493d9f0d33d\ui-evidence\fault-retry3-fault-trends-empty-history.png`
- `C:\Users\Admin\AppData\Local\Temp\opencode\ipcheck-persistence-fault-review-261e8ae8a97647ac9222f493d9f0d33d\ui-evidence\fault-retry3-fault-overview-after-recovery.png`
- `C:\Users\Admin\AppData\Local\Temp\opencode\ipcheck-persistence-fault-review-261e8ae8a97647ac9222f493d9f0d33d\ui-evidence\fault-retry3-fault-trends-after-recovery.png`
- `C:\Users\Admin\AppData\Local\Temp\opencode\ipcheck-persistence-fault-review-261e8ae8a97647ac9222f493d9f0d33d\ui-evidence\fault-retry3-observations.json`

观察 JSON SHA-256：`B05A82211EA7D9D8628E53500243C994A7F0E9CFEC91D0A8D46F70DDC8F5DAC8`。四张 PNG SHA-256 按上述顺序分别为 `DBABB4766A374604257C05A0ACDEEBEDDF3F30B210D64B4446081B548181B420`、`352B1B965E75FB574A25ACCF8C9CCBE0369FCDE8607CB9C802819049E0FB9AD8`、`24BA21098EEA55A81187FC380A3CC3F79A449C91F30DDA9F4724F130BDF6AD2F`、`CCA93E591EB44E94B2AB1A47C7BC51D537704B1E3CA0C034EBFF5ADACF20E0CB`。

## 5. 复现命令与结果

基线：Windows x64、Go `go1.24.13`；`GOPROXY=off`、`GOSUMDB=off`、`GOENV=off`、`GOWORK=off`、`GOTOOLCHAIN=local`、`-mod=readonly`；Go build cache、GOTMPDIR 和 DB 均置于本次临时目录。以下命令在 `snapshot-engine/` 执行：

```powershell
Set-Location 'C:\Users\Admin\AppData\Local\Temp\opencode\ipcheck-persistence-fault-review-261e8ae8a97647ac9222f493d9f0d33d\snapshot-engine'
$env:GOCACHE = 'C:\Users\Admin\AppData\Local\Temp\opencode\ipcheck-persistence-fault-review-261e8ae8a97647ac9222f493d9f0d33d\gocache'
$env:GOTMPDIR = 'C:\Users\Admin\AppData\Local\Temp\opencode\ipcheck-persistence-fault-review-261e8ae8a97647ac9222f493d9f0d33d\gotmp'
$env:GOPROXY = 'off'
$env:GOSUMDB = 'off'
$env:GOENV = 'off'
$env:GOWORK = 'off'
$env:GOTOOLCHAIN = 'local'
& 'D:\test-airport\Developer-0.1\.dev-data\tools\go\bin\go.exe' test -mod=readonly -v ./internal/api -run '^TestPersistenceFaultProbe' -count=10
```

**结果：** 退出 0，20 次测试执行全部通过（两个故障场景各 10 次）。可复核完整输出：`C:\Users\Admin\AppData\Local\Temp\opencode\ipcheck-persistence-fault-review-261e8ae8a97647ac9222f493d9f0d33d\evidence\go-fault-probes-count10-final.log`，SHA-256 `554A38C2C8A17258AF5DE7350647DB70A9F44E81752CC974598BFD42893B239C`。新增测试仅存在于隔离 `snapshot-engine/internal/api/persistence_fault_probe_test.go`，SHA-256 `05E5D78F72FA615D8C65349278C53CF020B6B50DF79FD37A29C1A1320E7DA8E8`。

Electron 契约回放命令在临时快照根目录执行；该脚本驱动的是已有构建，不调用 build：

```powershell
Set-Location 'C:\Users\Admin\AppData\Local\Temp\opencode\ipcheck-persistence-fault-review-261e8ae8a97647ac9222f493d9f0d33d'
$env:IPCHECK_ELECTRON_PATH = 'D:\test-airport\Developer-0.1\desktop\node_modules\electron\dist\electron.exe'
node audit-tools\ipcheck-ui-supplement-drive.mjs --seeded --fault-ui --guide-only
```

**结果：** 退出码 0，4 张截图、1 个观察段、0 个前端异常、0 个被阻断的外部请求。初次 Electron 试跑因在初始页面 `loadURL` 完成前重载而出现 `ERR_ABORTED`，未计作产品结果；隔离驱动改为等 `document.readyState=complete` 后执行，最终运行通过。SQLite 首次恢复探针也曾在关闭 WAL Store 前复制主文件，导致恢复镜像缺数据；调整为 Store 关闭后复制，再按上述 10 轮最终命令验证通过。两项均为探针时序修正，不作为产品缺陷。

## 6. 结论与边界

1. 续审 02 得到强实证：`finished/done` 与结果持久化不是一个原子契约。恢复该契约前，界面可能展示用户无法在重启后取回的完整结果。
2. 续审 03 得到强实证：`check_runs` 查询故障会返回正常 HTTP 状态的空历史或 `RUN_NOT_FOUND`；旧 UI bundle 因而把存储错误渲染成未检测/无历史，而不是读取失败。刷新 API 后历史可见，但无错误态时用户不知道何时该重试或等待。
3. 同一幂等键必须只用于不确定结果的同一提交重放；有意重跑需新键。该键目前没有请求体绑定，改变 body 仍返回旧任务，是附加实测边界。建议持久化状态与执行状态分开表达；只有 durable terminal 才可作为可恢复报告，保存失败应显式返回/推送持久化失败并保留可重试快照。历史读取要区分 `not found` 与存储错误；空数据只能在确定读取成功时表示。
4. 未测物理磁盘满、SQLITE_BUSY/IOERR、掉电写撕裂、多个进程并发、完整 `cmd/ipcheck-engine` 进程重启、真实检查内核。推荐接口的基线响应受工作区 `m4.go` 哈希差异限制；概览当前源码受旧预构建 bundle 限制。未运行全量测试/构建，没有对工作区产品源码做探针或改动；本轮唯一工作区新增文件是本报告。
