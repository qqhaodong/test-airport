# IPCheck 订阅 01、04、05 第三轮独立复验

2026-12-02，Windows x64，Node `v24.20.0`，Vitest `5.1.0`，Go `go1.24.13 windows/amd64`。按业务工作流续审编号裁决。复验使用从当前工作区取得的源码快照，以及合成地址、令牌、UA 和节点。[上线工作台](release-workbench-2026-12-02.md) · [业务工作流续审](opencode-workflows-review-2026-12-02.md) · [第二轮报告](opencode-subscription-recheck-2026-12-02-r2.md)

| 事项 | 裁决 | 证据 |
| --- | --- | --- |
| 01 · 脱敏地址回写 | **通过本轮定向验收，可关闭该项** | 两个设置入口的原生 `fetch` PATCH 各三次通过。两条 Go PATCH 路径均按解码值拒绝掩码，接受 `prefix***suffix` 和 `Kioq`，回环刷新使用完整地址。两条上轮失败的仓库回归已通过。 |
| 04 · 订阅与 profile 更新事务 | **通过本轮定向验收** | SQLite 触发故障、完整回滚和解除故障后的同一请求成功，共三轮通过。 |
| 05 · 删除订阅清理 profile | **通过本轮定向验收** | SQLite 触发故障、订阅和节点及 profile 完整回滚、解除故障后三者清理，共三轮通过。 |

## 01 · 设置入口、实际 PATCH 与回环刷新

- 在 jsdom 中分别打开 `/settings/subscriptions` 和 `/settings/schedule`，点击目标行「编辑」。两个入口使用真实路由、组件、React Query mutation 和 API client，提交经 Node 原生 `fetch` 进入本机回环 HTTP 夹具。夹具记录实际收到的路径及 JSON。每个入口重复三次，每次收到三个预期 PATCH。仅改 Cron 的 JSON 完全省略 `url`。选择替换后，`prefix***suffix` 和单独的 `Kioq` 各发送一次完整 `url`，输入首尾空白被去除。`*%2a*` 和 `%2a%2A%2a` 显示掩码提示，夹具没有收到对应 PATCH。探针还验证了原脱敏地址为只读文本、替换初始关闭、勾选后输入框为空，以及合法提交成功后弹窗关闭。[订阅管理入口](../frontend/src/components/subscriptions-panel.tsx#L273) · [更新调度入口](../frontend/src/components/schedule-panel.tsx#L596) · [PATCH 序列化](../frontend/src/api/catalog.ts#L69)
- 扩展前端探针在 `fetch` 边界使用合成桩，包含两个生产入口和 `ImportSubscriptionDialog` 的 `editing` 分支。每轮 30 项，三个独立进程均通过。对比完整 PATCH 路径和 JSON，覆盖未选择或取消替换、空地址、模拟 500 后保留原输入并提交相同请求、字面或编码掩码、重复键的第二值与其他查询键上的掩码，以及合法星号、`Kioq` 和编码加号。`ImportSubscriptionDialog` 的直接编辑分支只计为组件覆盖。[生产弹窗校验](../frontend/src/components/subscription-edit-dialog.tsx#L19) · [导入组件校验](../frontend/src/components/import-subscription-dialog.tsx#L35)
- Go API 按请求是否带 profile 字段分别调用 `UpdateSubscriptionFull` 和 `UpdateSubscriptionWithSettings`。每条分支每轮有 10 个子用例，三轮共 60 次执行通过。省略 `url` 后原始地址精确保留。四种完整令牌通过 PATCH 200 并原样落库，分别为 `prefix***suffix`、其百分号编码形式、`Kioq`、`prefixKioq%2Babc`。先消费导入请求，再验证每次刷新中新捕获的 URI、查询值和 UA。PATCH、列表、详情和刷新响应继续脱敏。字面、编码大小写混用、字面与编码混用、重复查询键第二个值及另一查询键的五类掩码都返回 `400 INVALID_URL`，订阅整行与 profile 均保持原值。[PATCH 分支](../engine/internal/api/subscriptions.go#L413) · [Store 解码校验](../engine/internal/store/store.go#L32)

## 仓库回归与断言

- 两条上轮失败的**编辑**用例已经将 `getByLabelText('订阅地址')` 换成精确匹配脱敏文本的 `getByText`。订阅管理用例仍验证 PATCH 次数、Cron 值和保存同步提示。更新调度用例仍比较完整 PATCH JSON。原版文件现在分别通过 14/14 和 24/24。唯一余下的同名 `getByLabelText('订阅地址')` 用于**新建导入**对话框的可编辑地址字段，其非法协议用例也通过。[订阅管理回归](../frontend/src/pages/settings-subscriptions.test.tsx#L409) · [更新调度回归](../frontend/src/pages/settings-engine.test.tsx#L431) · [新建导入测试](../frontend/src/pages/settings-subscriptions.test.tsx#L260)
- 仓库订阅相关四个测试文件分别通过 9、8、14、6 项，和两页合计 75/75。两份弹窗集成测试与第二轮哈希相同，其 mock payload 检查仍受参数形状条件约束。独立探针无条件比较实际路径与完整序列化 JSON，原生 `fetch` 探针另核对收到的 HTTP 请求。[前轮断言核查](opencode-subscription-recheck-2026-12-02.md#断言有效性)

## 04、05 · SQLite 故障与解除后重试

- **04 更新回滚。** 在目标 profile 键安装 `BEFORE INSERT` 和 `BEFORE UPDATE` 触发器。触发条件同时要求命中合成新 UA，且事务内已可见新的订阅名称、Cron、启用状态和自动检查状态。每轮 PATCH 返回 `500 STORE_ERROR`，随后读取的订阅整行（含地址、派生调度字段和更新时间）与故障前一致，原始 profile 逐字不变。移除触发器后的同一请求返回 `200`，订阅和 profile 同时读回新值。[Store 更新事务](../engine/internal/store/store.go#L1261)
- **05 删除回滚与清理。** 目标 profile 的 `BEFORE DELETE` 触发器仅在本次事务中已看不到订阅行和级联节点时阻断删除。每轮 DELETE 返回 `500 STORE_ERROR`，订阅、实际节点列表和原始 profile 回读一致。移除触发器后的同一请求返回 `204`，三者均查不到。另一条订阅及其 profile 保留，重复删除返回 `404 NOT_FOUND`。[Store 删除事务](../engine/internal/store/store.go#L604)

## 命令与退出码

测试目录为 `C:\Users\Admin\AppData\Local\Temp\opencode\subscription-recheck-2026-12-02-r3-2a3d`。前端从快照根运行，沿用已有依赖。Go 从快照的 `engine/` 运行，使用 `D:\test-airport\Developer-0.1\.dev-data\tools\go\bin\go.exe`。运行设置 `GOTOOLCHAIN=local`、`GOPROXY=off`、`GOSUMDB=off`。表中日志文件均相对于快照根。

| 测试 | 退出码 | 结果与原始日志 |
| --- | --- | --- |
| 仓库设置页及订阅 Vitest | `0` | 6 个文件，75 通过，0 失败，0 跳过。`vitest-repository-r3.log` |
| 原生 `fetch` 回环 HTTP 独立探针 | `0, 0` | 初跑与修正临时用例名后的复跑均为 6/6。最终日志逐项列出两个路由和各三轮。`vitest-native-fetch-r3.log` |
| 扩展前端独立探针 | `0, 0, 0` | 三次独立进程各 30/30，0 跳过。`vitest-probe-r3-repeat-{1,2,3}.log` |
| 仓库 Go API 定向回归 | `0` | 6 通过，0 跳过。`go-repository-r3.log` |
| Go API/SQLite 独立探针 | `0` | 3 项各执行三次，9 次顶层用例全过。01 的两条分支子用例共 60 次通过，0 跳过。`go-probe-r3.log` |
| 快照取样及复核 | `0, 0` | 五棵源码树以 `robocopy /E /R:0 /W:0 /NFL /NDL /NJH /NJS /NP` 复制，各返回 `1`（有文件复制）。根配置和模块清单用 `Copy-Item -LiteralPath` 复制。`Get-FileHash -Algorithm SHA256` 核对 287 项，取样与收尾均为零漂移。 |

```powershell
node .\node_modules\vitest\vitest.mjs run --maxWorkers=2 --reporter=default `
  frontend/src/pages/settings-subscriptions.test.tsx `
  frontend/src/pages/settings-engine.test.tsx `
  frontend/src/components/subscription-edit-dialog.integration.test.tsx `
  frontend/src/components/import-subscription-dialog.integration.test.tsx `
  frontend/src/components/import-subscription-dialog.test.tsx `
  frontend/src/components/subscription-edit-fix.test.tsx

node .\node_modules\vitest\vitest.mjs run --maxWorkers=2 --reporter=verbose frontend/src/pages/subscription-recheck-native-fetch.probe.test.tsx
node .\node_modules\vitest\vitest.mjs run --maxWorkers=2 --reporter=default frontend/src/pages/subscription-recheck.probe.test.tsx

go test -mod=readonly ./internal/api -run '^Test(Issue(01|04|05)_|SubscriptionResponsesAreSanitizedButRefreshKeepsToken$|ImportSavesRequestProfileAndRefreshReusesIt$)' -count=1 -v
go test -mod=readonly ./internal/api -run '^TestOpenCodeSubscription(URL01|Rollback04|Delete05)$' -count=3 -v
```

## 未覆盖范围

前端使用 jsdom 和测试桥接配置，原生 `fetch` 连接回环 HTTP 夹具。Go 侧使用真实路由、SQLite 临时库和独立回环订阅源。未覆盖 Electron 原生窗口及真实 IPC、从前端直连 Go 引擎的整条桌面链路、真实外部订阅与系统代理、生产日志和查询串之外的凭据脱敏、损坏 URL、定时触发与并发编辑、断电或提交阶段 I/O 故障、历史孤儿 profile 迁移、库文件物理擦除、全量测试及 macOS。已执行的定向用例没有跳过项。

## 源码 SHA-256

快照根的 `source-sha256.txt` 记录 287 项，清单 SHA-256 为 `3A8E6DC34BF6EA7E55B611544D13DAC12DEC1FEC542AF06664BD130F88ACCBFA`。与第二轮清单比对，287 项中只有两份设置页测试的哈希发生变化。核心文件和探针指纹如下。三份探针及原始日志保存在外部临时快照。

| 文件 | SHA-256 |
| --- | --- |
| `frontend/src/pages/settings-subscriptions.test.tsx` | `35D390C48281EEED29006A23CEC6BE3E5475D93426CEBD8EBC450682D1FD2595` |
| `frontend/src/pages/settings-engine.test.tsx` | `D63A3845D00E70CFAF82B8B4790526DEC22E958ACA0CD57058C8D43A09095D2B` |
| `frontend/src/pages/SettingsPage.tsx` | `38C8C99665ADB454FDEF19BE24A1CC50C921FB26F906F9B695716A0D1514BC2C` |
| `frontend/src/components/subscriptions-panel.tsx` | `A812100B302BBC730E7B5C2BAA7913360EC08AE7A8475769B5341773CF1D0CE0` |
| `frontend/src/components/schedule-panel.tsx` | `65F432B1D6EE9D1CD6F919F79E087A131BE1C9D84F19BCCBA2674B9AA271D7BC` |
| `frontend/src/components/subscription-edit-dialog.tsx` | `84FFC91721813F9980C8096B8D394AB7F9856412F55F61C0AF072864509A1E83` |
| `frontend/src/components/import-subscription-dialog.tsx` | `3800B4A3CEB6DFB19DD15CCAC2B999BDBD151845AC9CD3AFBE8F86BC02BC5FD2` |
| `frontend/src/api/catalog.ts` | `D024B8C83E24326F39A51EECE5DF6DD82BE4E4E638FD3998427BEF08CABEA072` |
| `frontend/src/api/client.ts` | `9F6F9D8999F1A045E93BB7A40C165FF56BE891C69383256D86BD4E13E24889D4` |
| `frontend/src/components/subscription-edit-dialog.integration.test.tsx` | `3CDF69C3EA790FD876E9A60B55330A97231488CAA37C5C2E4EE0E80951B5D359` |
| `frontend/src/components/import-subscription-dialog.integration.test.tsx` | `B9D871BA98C00DC3AAF184177FBE669408DBF005D33666622959B9BDF3491222` |
| `frontend/src/components/import-subscription-dialog.test.tsx` | `61C981EC8D6AB38EA7AEDBBFF9BC5358B6D285EA99717075B9EA62F1A48BECF8` |
| `frontend/src/components/subscription-edit-fix.test.tsx` | `E41C277C2E9F4C8AF437CAB455D4AA309D4E1F8222746BB9139F0D9168486980` |
| `frontend/src/test/api-mock.ts` | `A063CD996A3E524FA0BEC080578429410EAE77BEC16B3C2BCF2C33AE88151BDA` |
| `frontend/src/test/harness.tsx` | `C012E837F7A344B275D64B8E55E23C1FABF5E825C181CCC7517C72B0ED51AA1B` |
| `engine/internal/api/api.go` | `C5B1FF4964A0CD15D05FBDC440BB434739224A1CE89BD8837A9B17F1D6D87A3D` |
| `engine/internal/api/subscriptions.go` | `A88466510245A6E54DB8B87BCA3E7ADB366642020A6369FABC7F93D9C354E81E` |
| `engine/internal/store/store.go` | `428E5DF8997F1C6DF40718A0FD9D43E74F954ED6D996E8423BB2862940766DA1` |
| `engine/internal/api/subscription_fix_test.go` | `A38E6330CE68132E3B17AE1596CA38CCB94341EA611B20809692D23E8CA8FD81` |
| `engine/internal/api/subscription_profile_test.go` | `D8DEBA5B3D659D73E485A28F5CA89934718AD5DC767E964F147A5C740995ABF3` |
| `engine/internal/api/subscriptions_test.go` | `1450DA362FD4972C1BA4295D9937E17453638DE501428A1C55CFF0144F31EDA6` |
| `engine/internal/api/api_test.go` | `3EDE5AAE5E26A0C041819CE507CE01E3604F3B9DA01B3D37A376571ADF027CCA` |
| `engine/go.mod` | `000F1BBEB2DB83242CED8AD0EDAE4E8D241C85708CB2123037ED28A43E969CCA` |
| `engine/go.sum` | `221D4DFFE53E63ACB3AB94334D0FE96F5A8B11561876B423B29B1DD2406F8F11` |
| `vitest.config.ts` | `E12E7685EA9C20727F82C285B69B4DF2503633880B972654D0C9E4D178AFA996` |
| `pnpm-lock.yaml` | `A06759B60EDA93DBA207706778A46B4B5E5609051CACA700DABB55D3023169FD` |
| `frontend/src/pages/subscription-recheck-native-fetch.probe.test.tsx` | `E7C7E884C61FE2567B0E489D6435546598F22B2F19904E9583407AB914A1C38A` |
| `frontend/src/pages/subscription-recheck.probe.test.tsx` | `2F5A44D7D7811EC11672B5D48C03461384521B53C37A8CD95616DAD809B8C29C` |
| `engine/internal/api/subscription_recheck_probe_test.go` | `C04E640AD7FD95CBEB76CDD66F42300466A58573F7134F888B7BB63D19B2E044` |
