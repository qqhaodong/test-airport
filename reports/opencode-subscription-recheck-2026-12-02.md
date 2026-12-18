# IPCheck 订阅修复独立复验

复验日期 2026-12-02，Windows x64，Node `v24.20.0`，Vitest `5.1.0`，Go `go1.24.13 windows/amd64`。本报告中的 01、04、05 采用工作台分派的《业务工作流续审》编号。首次发布总审中同号事项及其独立发布闸门沿用各自记录。依据 [上线准备工作台](release-workbench-2026-12-02.md)、[首轮独立审查](opencode-review-2026-12-02.md)、[业务工作流续审](opencode-workflows-review-2026-12-02.md)。

| 事项 | 独立裁决 | 实测依据 |
| --- | --- | --- |
| 01 · P1 · 脱敏地址回写 | **不通过** | 两个生产入口的常规路径通过。混合字面和百分号编码的掩码仍能进入 PATCH、落库并使刷新用 `***`。合法完整令牌也可被误拒。两条原有设置页回归失败。 |
| 04 · P2 · 编辑事务 | **定向通过** | SQLite 阻断目标 profile 写入后，PATCH 返回 `500 STORE_ERROR`，订阅整行和原 profile 保持一致。撤除故障后同一请求返回 200，两者同时落库。 |
| 05 · P2 · 删除清理 | **定向通过** | SQLite 阻断目标 profile 删除后，DELETE 返回 `500 STORE_ERROR`，订阅、节点和 profile 全部保留。撤除故障后重试返回 204，三者全部清除，另一条订阅及其 profile 保留。 |

## 01 · 入口、请求和地址

- **两个生产入口。** jsdom 分别渲染 `/settings/subscriptions` 的订阅管理表，以及 `/settings/schedule` 的订阅更新调度列表，再点击目标行的「编辑」。二者分别从 `SubscriptionsPanel`、`SchedulePanel` 打开同一个 `SubscriptionEditDialog`。独立探针另通过 `editing` 属性渲染并操作了 `ImportSubscriptionDialog` 的编辑分支。当前两个生产调用点只用该组件做导入，未找到生产代码给它传 `editing`。证据见 [SettingsPage.tsx](../frontend/src/pages/SettingsPage.tsx#L304)、[subscriptions-panel.tsx](../frontend/src/components/subscriptions-panel.tsx#L273)、[schedule-panel.tsx](../frontend/src/components/schedule-panel.tsx#L596)、[import-subscription-dialog.tsx](../frontend/src/components/import-subscription-dialog.tsx#L164)、[NodesPage.tsx](../frontend/src/pages/NodesPage.tsx#L951)。
- **常规交互及 payload 实测。** 三个渲染路径都把 `token=***` 显示为普通不可编辑文本，替换默认关闭，打开后地址框为空。填入新地址再取消勾选，随后修改名称、Cron、网络模式和自定义 UA 保存，实际 `useUpdateSubscription → apiRequest → fetch` 为目标 ID 发出恰好一个 PATCH。桩在 `fetch` 边界捕获 JSON，逐字段比对 `name`、`enabled`、`updateCron`、`autoCheck`、`networkMode`、`requestProfile`、`customUA`，其中没有 `url` 键。空地址、字面 `***`、全百分号编码且大小写混合的 `%2a%2A%2a` 均显示对应错误并产生零条 PATCH。显式替换为含合法 `Kioq` 片段及 `%2B` 的完整 URL 后，捕获的 PATCH 精确包含经首尾去空白的 URL。模拟 500 时输入保留，再保存发送相同 JSON。证据见临时快照中的 `frontend/src/pages/subscription-recheck.probe.test.tsx` 及 [catalog.ts](../frontend/src/api/catalog.ts#L198)。
- **引擎常规路径实测。** PATCH 改名、Cron、请求配置时省略 `url`，SQLite 中完整原地址保持不变。探针先消费导入请求，然后逐条核对后续回环刷新实际发出的路径、查询参数及 User-Agent。显式替换后，以有 profile 字段和无 profile 字段分别走两条 Store 写入路径，完整新地址均精确落库，随后的刷新向夹具发送完整新令牌和已保存 UA。列表、详情和刷新响应仍遮蔽该合成令牌。字面和全编码掩码，两条 PATCH 路径均返回 `400 INVALID_URL`，完整存储地址不变。证据见临时快照中的 `engine/internal/api/subscription_recheck_probe_test.go` 与 [subscriptions.go](../engine/internal/api/subscriptions.go#L349)。
- **漏拒掩码，可再次破坏订阅。** 合成 `token=*%2a*` 解码后就是 `***`。两个生产入口及导入组件编辑分支均发出了携带该地址的 PATCH。后端有无 profile 的两条路径均返回 200，数据库保留混合编码的完整串，下一次独立捕获的回环请求中，夹具解析出的令牌确为 `***`。回环夹具对令牌不鉴权，本轮观察的是已落库的错误令牌及发出的请求。需要真实令牌的订阅源会因此收到错误值。原因是四处都只在整串搜索字面 `***` 或连续 `%2A%2A%2A`，没有对参数进行规范化后比较。证据见 [subscription-edit-dialog.tsx](../frontend/src/components/subscription-edit-dialog.tsx#L119)、[import-subscription-dialog.tsx](../frontend/src/components/import-subscription-dialog.tsx#L217)、[store.go](../engine/internal/store/store.go#L674)、[store.go](../engine/internal/store/store.go#L1304)。
- **误拒完整令牌。** `token=prefix***suffix` 在同一回环夹具上可通过实际导入，夹具收到完整值。相同地址经两个生产编辑入口及导入组件编辑分支均被拦住。直接走两个 PATCH 分支还会收到 `400 INVALID_URL`。这与工作台要求的精确判定规范化占位参数的口径不符。证据见同一独立前端、Go 探针。
- **生产回归测试有两条失败。** 原版 `settings-subscriptions.test.tsx:409` 和 `settings-engine.test.tsx:430` 都调用 `getByLabelText('订阅地址')`，DOM 中地址已经改为文本，测试提前退出。仅在临时副本中将该选择器改为断言精确的脱敏文本后，两条测试原有的后续断言都通过，其中调度测试仍严格比对 PATCH，订阅管理测试仍比对 Cron 和同步反馈。证据见 [settings-subscriptions.test.tsx](../frontend/src/pages/settings-subscriptions.test.tsx#L409)、[settings-engine.test.tsx](../frontend/src/pages/settings-engine.test.tsx#L430)。

## 04 和 05 · 存储故障证据

- **04 更新失败回滚。** 用真实 SQLite，在目标 `subscription_profile:<id>` 安装 `BEFORE INSERT/UPDATE` 触发器。触发条件限定为新 UA，且同一连接已能查到新名称、启停、自动检查和 Cron。这使故障位于订阅行更新之后。PATCH 同时修改名称、URL、启停、Cron、自动检查、网络模式和 UA，实测 `500 STORE_ERROR`。随后完整比较订阅行，包括派生的下次执行时间和更新时间，并逐字比较原始 profile。两者均与故障前相等。撤除触发器后提交完全相同的有效请求，实测 200，读取确认订阅字段与 profile 都已更新。独立用例重复三次全部通过。证据见 [subscriptions.go](../engine/internal/api/subscriptions.go#L413)、[store.go](../engine/internal/store/store.go#L1338)。
- **05 删除失败回滚及成功清理。** 对目标 profile 安装 `BEFORE DELETE` 触发器，仅在本次事务中目标订阅行已删除时阻断。API 返回 `500 STORE_ERROR`，故障前后的完整订阅行、实际节点列表和原始 profile 均相等。撤除触发器后重试返回 204，订阅 `ErrNotFound`、节点列表为空、profile `ErrSettingNotFound`。另一条订阅和它的 profile 保留，重复删除返回 `404 NOT_FOUND`。独立用例重复三次全部通过。证据见 [subscriptions.go](../engine/internal/api/subscriptions.go#L446)、[store.go](../engine/internal/store/store.go#L583)。

## 断言有效性

| 仓库证据 | 断言检查 |
| --- | --- |
| 两个弹窗集成测试 9 + 8 项 | 确实渲染组件，字面、全编码掩码用例断言错误提示及不调用 mutation。三个正向请求断言均包在 `'patch' in callArgs` 分支内，缺少 `patch` 时直接跳过。将临时测试副本的 spy 固定接收 `{ wrongShape: true }`，17 项仍全部通过，实证这些断言不能锁定 payload 结构。独立探针在 `fetch` 边界无条件比较实际请求。见 [subscription-edit-dialog.integration.test.tsx](../frontend/src/components/subscription-edit-dialog.integration.test.tsx#L120)、[import-subscription-dialog.integration.test.tsx](../frontend/src/components/import-subscription-dialog.integration.test.tsx#L106)。 |
| `subscription-edit-fix.test.tsx` 的 6 项 | 内联重算字符串和布尔值，不调用产品代码。含 `Kioq` 的用例只证明示例字符串包含该子串，不能证明当前产品会拒绝或接受任何地址。见 [subscription-edit-fix.test.tsx](../frontend/src/components/subscription-edit-fix.test.tsx#L7)。 |
| Go 原有 01 | 第一次刷新使用 `wasRequestedWithToken` 对包括导入在内的历史求命中，导入已可满足该断言。地址保留只查令牌子串，失败状态也没有严格验证 `400 INVALID_URL`。独立探针消费导入请求，再按次检查路径、查询值及 UA，并精确比较存储地址及状态码。见 [subscription_fix_test.go](../engine/internal/api/subscription_fix_test.go#L40)。 |
| Go 原有 04 | 成功用例只能证明两份数据最终都更新。失败用例确实安装两个 SQLite 触发器，Store 直调日志出现 `injected profile write failure`。但它容许任意 `>=400`，API 故障与 Store 错误不在同一次调用，并把原 profile JSON 误当作 Store 直调的 URL 参数。独立探针要求准确状态、触发器的事务内先决条件、整行回读及同一有效请求恢复。见 [subscription_fix_test.go](../engine/internal/api/subscription_fix_test.go#L260)。 |
| Go 原有 05 | 先确认有节点和自定义 UA，再严格验证 DELETE 204 及三项删除结果。这些成功分支断言有效。profile 删除失败时的回滚由本轮独立探针验证。见 [subscription_fix_test.go](../engine/internal/api/subscription_fix_test.go#L460)。 |

## 命令与退出码

测试均在 `C:\Users\Admin\AppData\Local\Temp\opencode\subscription-recheck-2026-12-02-a8f1` 的只用于审验的源码副本执行。表中 `go` 指原工作区 `.dev-data\tools\go\bin\go.exe`，工作目录为副本的 `engine/`。Go 设 `GOTOOLCHAIN=local`、`GOPROXY=off`、`GOSUMDB=off`，使用已安装依赖。`vitest` 指副本根执行 `node .\node_modules\vitest\vitest.mjs`，复用已安装依赖，测试缓存留在副本。

| 命令 | 退出码 | 实际结果 |
| --- | ---: | --- |
| `vitest run --maxWorkers=2 --reporter=default frontend/src/components/subscription-edit-dialog.integration.test.tsx frontend/src/components/import-subscription-dialog.integration.test.tsx frontend/src/components/import-subscription-dialog.test.tsx frontend/src/components/subscription-edit-fix.test.tsx frontend/src/pages/settings-subscriptions.test.tsx frontend/src/pages/settings-engine.test.tsx` | 1 | 73 通过、2 失败、0 跳过。两个弹窗集成文件分别为 9/9 和 8/8。两条失败定位到旧地址控件选择器。 |
| `vitest run --maxWorkers=2 --reporter=verbose frontend/src/pages/subscription-recheck.probe.test.tsx` | 1 | 6 通过、6 失败、0 跳过。每个渲染路径各有 2 条通过及 2 条失败，失败为掩码漏拒和合法令牌误拒。 |
| `vitest run --maxWorkers=2 --reporter=default frontend/src/components/subscription-edit-dialog.assertion-control.test.tsx frontend/src/components/import-subscription-dialog.assertion-control.test.tsx` | 0 | 17 通过、0 跳过。错误参数形状被现有测试接受，用作断言反证。 |
| `vitest run --maxWorkers=2 --reporter=default frontend/src/pages/settings-subscriptions.readonly-control.test.tsx frontend/src/pages/settings-engine.readonly-control.test.tsx -t '更新频率是 Word 预设下拉\|检查与订阅两条队列'` | 0 | 2 通过、36 被 `-t` 筛掉。仅临时副本修正旧选择器。 |
| `go test -mod=readonly ./internal/api -run '^Test(Issue(01\|04\|05)_\|SubscriptionResponsesAreSanitizedButRefreshKeepsToken$\|ImportSavesRequestProfileAndRefreshReusesIt$\|RefreshDropsVanishedNodesFromChecksAndExport$\|FailedRefreshLeavesNodesAndHistoryIntact$)' -count=1 -v` | 0 | 8 通过、0 跳过，包含开发定向 4 项。 |
| `go test -mod=readonly ./internal/store -run '^(TestDeleteSubscriptionCascadesNodes\|TestSubscriptionImportRollsBackSubscriptionAndNodesOnFailure\|TestDueSubscriptionsFiltersDisabledAndFuture)$' -count=1 -v` | 0 | 3 通过、0 跳过。 |
| `go test -mod=readonly ./internal/api -run '^TestOpenCodeSubscription' -count=1 -v` | 1（两次） | 初跑把 Cron 和 autoCheck 错放入导入请求，3 条均停在夹具初始化的 `400 INVALID_BODY`。纠正临时夹具后重跑，04、05 通过，01 的有／无 profile 分支各在混合掩码、完整星号令牌两项失败。重跑 0 跳过。 |
| `go test -mod=readonly ./internal/api -run '^TestOpenCodeSubscription(Rollback04\|Delete05)$' -count=3 -v` | 0 | 6 次执行全部通过，0 跳过，逐次核验故障和撤除故障后的重试。 |
| `Get-FileHash` 逐文件比对清单、快照和工作区 | 0 / 1 | 建快照时 287 个输入与工作区一致，退出 0。结束核查发现实时工作区文件与快照有差异，完整漂移检查退出 1。受测快照文件漂移为零，订阅核心文件仍与下表一致。 |

- **实际执行**　前端使用合成响应及 `fetch` 桩，Go 走实际路由、SQLite 临时库和合成回环 HTTP 源，测试 Logger 指向 `io.Discard`。错误响应、脱敏视图和订阅故障注入的覆盖见上文。
- **跳过**　选择器对照运行中 36 项被 `-t` 筛掉。其余定向命令的已选用例没有报告运行时跳过。
- **未覆盖**　业务运行日志、Electron 原生窗口及 IPC、真实外部订阅与系统代理、mihomo、重启和断电后的持久性、并发编辑或删除、历史孤儿 profile 的迁移清理、全量 Vitest 和 Go、macOS。

工作区仅写本报告，临时探针和断言对照副本位于外部临时目录。

## SHA-256 与快照边界

完整的 287 项内容清单位于临时快照的 `source-sha256.txt`，清单 SHA-256 为 `16A5EE68C5572784F5B64B15248F4478B34882334C310A42278E399E798BEF33`。结束核查观察到实时工作区的 `engine/internal/api/runs.go`、`frontend/src/components/first-run-guide.test.tsx`、`frontend/src/components/first-run-guide.tsx`、`frontend/src/pages/export-page.test.tsx`、`frontend/src/pages/ExportPage.tsx` 与最初副本发生漂移，故运行结论绑定快照。以下列出核心受测文件及独立探针。探针路径均相对临时快照，其余路径对应工作区文件。

| 文件 | SHA-256 |
| --- | --- |
| `frontend/src/components/subscription-edit-dialog.tsx` | `FC554433E68CA502482B7C6B4F001110EA2A0430EE2A2F42CC648E1014BAD687` |
| `frontend/src/components/import-subscription-dialog.tsx` | `F450ED499E7A8EF3A7E4BCC906CFB0C76A77092E08B08CF629AD171DE7CDB778` |
| `frontend/src/components/subscriptions-panel.tsx` | `A812100B302BBC730E7B5C2BAA7913360EC08AE7A8475769B5341773CF1D0CE0` |
| `frontend/src/components/schedule-panel.tsx` | `65F432B1D6EE9D1CD6F919F79E087A131BE1C9D84F19BCCBA2674B9AA271D7BC` |
| `frontend/src/pages/SettingsPage.tsx` | `38C8C99665ADB454FDEF19BE24A1CC50C921FB26F906F9B695716A0D1514BC2C` |
| `frontend/src/api/catalog.ts` | `D024B8C83E24326F39A51EECE5DF6DD82BE4E4E638FD3998427BEF08CABEA072` |
| `frontend/src/api/client.ts` | `9F6F9D8999F1A045E93BB7A40C165FF56BE891C69383256D86BD4E13E24889D4` |
| `frontend/src/components/subscription-edit-dialog.integration.test.tsx` | `3CDF69C3EA790FD876E9A60B55330A97231488CAA37C5C2E4EE0E80951B5D359` |
| `frontend/src/components/import-subscription-dialog.integration.test.tsx` | `B9D871BA98C00DC3AAF184177FBE669408DBF005D33666622959B9BDF3491222` |
| `frontend/src/components/import-subscription-dialog.test.tsx` | `61C981EC8D6AB38EA7AEDBBFF9BC5358B6D285EA99717075B9EA62F1A48BECF8` |
| `frontend/src/components/subscription-edit-fix.test.tsx` | `E41C277C2E9F4C8AF437CAB455D4AA309D4E1F8222746BB9139F0D9168486980` |
| `frontend/src/pages/settings-subscriptions.test.tsx` | `E74BDEE52B0EAA1B2446860CA026E8F63B18F57411536FF95EB5CD2F76A5AAA6` |
| `frontend/src/pages/settings-engine.test.tsx` | `F667F6AA1ED243B388E4B56DD07073B564E9B74F7E0CCE70284B40675B954EC5` |
| `frontend/src/test/api-mock.ts` | `A063CD996A3E524FA0BEC080578429410EAE77BEC16B3C2BCF2C33AE88151BDA` |
| `frontend/src/test/harness.tsx` | `C012E837F7A344B275D64B8E55E23C1FABF5E825C181CCC7517C72B0ED51AA1B` |
| `vitest.config.ts` | `E12E7685EA9C20727F82C285B69B4DF2503633880B972654D0C9E4D178AFA996` |
| `engine/internal/api/subscriptions.go` | `A88466510245A6E54DB8B87BCA3E7ADB366642020A6369FABC7F93D9C354E81E` |
| `engine/internal/api/subscription_fix_test.go` | `A38E6330CE68132E3B17AE1596CA38CCB94341EA611B20809692D23E8CA8FD81` |
| `engine/internal/api/subscriptions_test.go` | `1450DA362FD4972C1BA4295D9937E17453638DE501428A1C55CFF0144F31EDA6` |
| `engine/internal/api/subscription_profile_test.go` | `D8DEBA5B3D659D73E485A28F5CA89934718AD5DC767E964F147A5C740995ABF3` |
| `engine/internal/api/subscription_refresh_diff_test.go` | `6E6EC451697517F77BC92928D9DCAF1D7E6E2A61451CDF05C710F41F36ED1110` |
| `engine/internal/api/api_test.go` | `3EDE5AAE5E26A0C041819CE507CE01E3604F3B9DA01B3D37A376571ADF027CCA` |
| `engine/internal/store/store.go` | `424223E6BE7EEB9B883DB1B631B7B698D5060419CA91757F32BFBB6D21A2676F` |
| `engine/internal/store/store_test.go` | `2954DBC5B15B4411BF2E2D0B5B9B70FA2D4717F4FD30DC5EB01D6DF65AF67EEC` |
| `engine/go.mod` | `000F1BBEB2DB83242CED8AD0EDAE4E8D241C85708CB2123037ED28A43E969CCA` |
| `engine/go.sum` | `221D4DFFE53E63ACB3AB94334D0FE96F5A8B11561876B423B29B1DD2406F8F11` |
| `frontend/src/pages/subscription-recheck.probe.test.tsx` | `5B23F91A92673A5C39FC3DF6179CBDAEFF2F2C73FD3D852AB5594E69EBDF639F` |
| `engine/internal/api/subscription_recheck_probe_test.go` | `E5EE7AD6AF7E7A9272B8058A817432E9752750F5408CA6DFEB412EF967AA1F79` |
| `frontend/src/components/subscription-edit-dialog.assertion-control.test.tsx` | `1A812B59E6B8792FC2C340752712B36BF5C75FFE06BA3F01A2480B6908D0DDF7` |
| `frontend/src/components/import-subscription-dialog.assertion-control.test.tsx` | `F0C793738C59DE9B1FCD1947D0722312EEA487BE76BECAB126B32B485522491B` |
| `frontend/src/pages/settings-subscriptions.readonly-control.test.tsx` | `5ED8474B69607144AC2A10CF618F6C3090102811D992E93EFF1500F454D79C63` |
| `frontend/src/pages/settings-engine.readonly-control.test.tsx` | `8895BFB292A928336792E8BD076C8A7B3C233C49542049FB6564BCA1A32E0101` |
