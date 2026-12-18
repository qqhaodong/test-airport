# IPCheck 订阅 01、04、05 第二轮独立复验

2026-12-02，Windows x64，Node `v24.20.0`、Vitest `5.1.0`、Go `go1.24.13 windows/amd64`。编号沿用业务工作流续审。本轮从当前工作区重新取样，使用合成地址、令牌、UA 和节点。参见[上线准备工作台](release-workbench-2026-12-02.md)、[业务工作流续审](opencode-workflows-review-2026-12-02.md)及[上一轮独立复验](opencode-subscription-recheck-2026-12-02.md)。

| 事项 | 裁决 | 实测结果 |
| --- | --- | --- |
| 01 · P1 · 脱敏地址回写 | **功能定向通过，仓库回归未通过，暂不关闭** | 两个生产入口与两条 Go PATCH 分支各重复三次，均拒绝混合掩码并接受合法完整令牌。两条仓库设置页回归仍在旧选择器处失败。 |
| 04 · P2 · 订阅和 profile 更新事务 | **定向通过** | SQLite 故障注入、整行及 profile 回滚、解除故障后同一 PATCH 同时写入，连续三轮通过。 |
| 05 · P2 · 订阅删除清理 | **定向通过** | SQLite 故障注入、订阅及节点和 profile 回滚、解除故障后同一 DELETE 清理，连续三轮通过。 |

## 01 · 两个设置入口、PATCH 和刷新

- **生产入口及请求。** 在 jsdom 渲染实际路由 `/settings/subscriptions` 和 `/settings/schedule`，从各自列表点击目标行「编辑」。两条入口均打开 `SubscriptionEditDialog`。实际组件、React Query mutation 与 API client 均参与运行，`fetch` 桩记录指定路径及序列化 JSON。两条路径中原脱敏地址均为只读文本，替换默认关闭，勾选后输入框为空。填入地址后取消勾选，再改名称、Cron 和请求配置并保存，恰好发出一个 PATCH，且 JSON 无 `url` 键。勾选后留空显示错误且不提交。显式输入完整地址后，对 PATCH 路径、完整字段、去除首尾空格后的 `url` 作严格比对。模拟 500 时输入保留，再保存发出相同 PATCH。证据见[订阅管理入口](../frontend/src/components/subscriptions-panel.tsx#L273)、[更新调度入口](../frontend/src/components/schedule-panel.tsx#L596)及[请求序列化](../frontend/src/api/catalog.ts#L69)。
- **解码判定。** 字面 `***`、全编码且十六进制大小写混用的 `%2a%2A%2a`、混合字面及编码的 `*%2a*`、重复键的第二个值为掩码、另一查询键的值为掩码，两个入口均给出掩码提示并产生零条 PATCH。完整 `prefix***suffix`、星号经百分号编码的等价完整令牌、单独的 `Kioq` 均发出精确的完整 URL。另以 `prefixKioq%2Babc` 验证合法片段与编码加号原样提交。也独立渲染了 `ImportSubscriptionDialog` 的 `editing` 分支，结果相同。该分支为附加组件覆盖，设置页的两个生产入口均走共享 `SubscriptionEditDialog`。三路每轮 30 项，其中两个生产入口各 10 项，独立进程三轮合计 90 项通过。证据见[生产弹窗校验](../frontend/src/components/subscription-edit-dialog.tsx#L19)和[导入组件校验](../frontend/src/components/import-subscription-dialog.tsx#L35)。
- **两条 Go PATCH 路径及回环刷新。** 无 profile 字段调用 `UpdateSubscriptionFull`，含 profile 字段调用 `UpdateSubscriptionWithSettings`。每轮两条路径各有 10 个子用例，共 60 次子用例执行全部通过。两条路径省略 `url` 时都原样保留 SQLite 中的完整旧地址，改名和 Cron 仍生效。四种完整令牌（`prefix***suffix`、其编码形式、独立 `Kioq`、`prefixKioq%2Babc`）均返回 200 并精确落库。成功后的 PATCH、列表、详情和刷新响应继续脱敏。先消费导入请求，再逐次检查回环上游新收到的请求 URI、解码令牌和 UA，分别验证原地址和替换地址的实际使用。前述五种掩码在两条路径均返回 `400 INVALID_URL` 和掩码提示，订阅整行及原 profile 均不变。证据见[PATCH 分支](../engine/internal/api/subscriptions.go#L413)及[Store 查询值校验](../engine/internal/store/store.go#L32)。
- **仓库回归仍红。** 原版 `settings-subscriptions.test.tsx:409` 和 `settings-engine.test.tsx:430` 均在 `getByLabelText('订阅地址')` 处报错，该字段改为只读文本后，原测试的保存和同步断言未执行。只在临时对照副本中把该选择器换成精确脱敏文本，保留其余断言，两条均通过。仓库原版前端定向结果为 73 通过、2 失败、退出 1。上一轮指出的弹窗 mock 测试以 `if ('patch' in callArgs)` 为条件才检查 payload，此次两份测试文件 SHA-256 与上一轮一致。本轮独立探针无条件核对在 `fetch` 捕获到的 PATCH，弥补了该断言缺口。证据见[订阅管理测试](../frontend/src/pages/settings-subscriptions.test.tsx#L409)、[调度测试](../frontend/src/pages/settings-engine.test.tsx#L430)和[上一轮断言对照](opencode-subscription-recheck-2026-12-02.md#断言有效性)。

## 04、05 · SQLite 故障与重试

- **04。** 在目标 `subscription_profile:<id>` 安装 `BEFORE INSERT` 和 `BEFORE UPDATE` 触发器，只有请求中的新 UA 已进入 profile 写入语句，且事务可见新名称、Cron、启停与自动检查字段时才触发 `RAISE(ABORT, ...)`。同一 PATCH 同时改名称、完整 URL、Cron、启停、自动检查和 profile。每轮准确返回 `500 STORE_ERROR`，回读的订阅整行（含派生调度字段和更新时间）与原 profile 的原始文本均不变。卸掉两个触发器后重放同一请求，返回 200，同时读回新订阅值与新 profile。证据见[订阅及 settings 事务](../engine/internal/store/store.go#L1261)。
- **05。** 在目标 profile 安装 `BEFORE DELETE` 触发器，只有本次事务中目标订阅和级联节点都已删除时才触发。每轮准确返回 `500 STORE_ERROR`，回读订阅、实际节点列表和原始 profile 均与故障前相等。卸掉触发器后同一 DELETE 返回 204，三者均查无记录。另一条订阅及其 profile 保留，重复删除返回 `404 NOT_FOUND`。这里验证的是当前记录的逻辑删除。证据见[订阅删除事务](../engine/internal/store/store.go#L604)。

## 命令、退出码及验证边界

运行目录为 `C:\Users\Admin\AppData\Local\Temp\opencode\subscription-recheck-2026-12-02-r2-b214`。前端在快照根运行，Go 在快照的 `engine/` 下运行。下面的 `go` 是 `D:\test-airport\Developer-0.1\.dev-data\tools\go\bin\go.exe`，运行设置为 `GOTOOLCHAIN=local`、`GOPROXY=off`、`GOSUMDB=off`。前端复用已安装依赖。

**独立前端探针。** 以下命令在三个独立进程运行，退出码依次为 `0、0、0`，每轮 30 通过、0 失败、0 跳过。原始输出在快照根的 `vitest-probe-r2-repeat-{1,2,3}.log`。

```powershell
node .\node_modules\vitest\vitest.mjs run --maxWorkers=2 --reporter=default frontend/src/pages/subscription-recheck.probe.test.tsx
```

**独立 Go 探针。** 退出 `0`，01、04、05 各运行三次，9 次顶层用例全部通过，无跳过。01 的每次执行都运行有、无 profile 两组，04、05 的每次执行都包含注入故障、回读和解除故障后的成功请求。

```powershell
go test -mod=readonly ./internal/api -run '^TestOpenCodeSubscription(URL01|Rollback04|Delete05)$' -count=3 -v
```

**仓库原版前端定向回归。** 退出 `1`，75 项中 73 通过、2 失败、0 跳过。两个弹窗集成文件分别为 9/9 和 8/8。

```powershell
node .\node_modules\vitest\vitest.mjs run --maxWorkers=2 --reporter=default `
  frontend/src/components/subscription-edit-dialog.integration.test.tsx `
  frontend/src/components/import-subscription-dialog.integration.test.tsx `
  frontend/src/components/import-subscription-dialog.test.tsx `
  frontend/src/components/subscription-edit-fix.test.tsx `
  frontend/src/pages/settings-subscriptions.test.tsx `
  frontend/src/pages/settings-engine.test.tsx
```

**仓库原版 Go API 定向回归。** 退出 `0`，6 项通过，0 跳过。

```powershell
go test -mod=readonly ./internal/api -run '^Test(Issue(01|04|05)_|SubscriptionResponsesAreSanitizedButRefreshKeepsToken$|ImportSavesRequestProfileAndRefreshReusesIt$)' -count=1 -v
```

**临时选择器对照。** 退出 `0`，2 项通过，36 项由 `-t` 过滤跳过。临时副本仅把两处 `getByLabelText('订阅地址')` 换成 `getByText(TEST_SUBSCRIPTION.url!, { exact: true })`。

```powershell
node .\node_modules\vitest\vitest.mjs run --maxWorkers=2 --reporter=default `
  frontend/src/pages/settings-subscriptions.readonly-control.test.tsx `
  frontend/src/pages/settings-engine.readonly-control.test.tsx `
  -t '更新频率是 Word 预设下拉|检查与订阅两条队列'
```

**快照取样及比对。** `robocopy <源目录> <快照目录> /E /R:0 /W:0 /NFL /NDL /NJH /NJS /NP` 复制五棵源码树，各返回 `1`（有文件复制），配置和模块清单用 `Copy-Item -LiteralPath` 复制。使用 `Get-FileHash -Algorithm SHA256` 逐文件核对源文件、快照和清单。测试前后共 287 个输入一致，核查脚本均退出 `0`。独立探针与对照文件写在外部临时目录。工作区交付为本报告。

**未覆盖。** Electron 原生窗口、真实桌面桥接及前端连接 Go 引擎的端到端联跑，真实外部订阅与系统代理，生产日志和其他凭据位置的脱敏，非查询串掩码与非标准或损坏 URL，定时触发和竞态，事务提交阶段的磁盘故障、重启或断电、历史遗留 profile 迁移、库文件物理擦除、全量 Vitest/Go 与 macOS。前端使用 jsdom 和合成 `fetch` 响应，后端使用真实 Go 路由、回环 HTTP 源和真实 SQLite 临时库。

## 源码 SHA-256

快照根 `source-sha256.txt` 记录全部 287 项，文件 SHA-256 为 `0CA191AB91FFCFC94A624B7D51A006C07186D494A3B23FF7231FAA9692B3B592`。以下为核心源码、仓库回归及独立探针。在原工作区找不到的两份探针路径相对于临时快照。

| 文件 | SHA-256 |
| --- | --- |
| `frontend/src/components/subscription-edit-dialog.tsx` | `84FFC91721813F9980C8096B8D394AB7F9856412F55F61C0AF072864509A1E83` |
| `frontend/src/components/import-subscription-dialog.tsx` | `3800B4A3CEB6DFB19DD15CCAC2B999BDBD151845AC9CD3AFBE8F86BC02BC5FD2` |
| `frontend/src/components/subscriptions-panel.tsx` | `A812100B302BBC730E7B5C2BAA7913360EC08AE7A8475769B5341773CF1D0CE0` |
| `frontend/src/components/schedule-panel.tsx` | `65F432B1D6EE9D1CD6F919F79E087A131BE1C9D84F19BCCBA2674B9AA271D7BC` |
| `frontend/src/pages/SettingsPage.tsx` | `38C8C99665ADB454FDEF19BE24A1CC50C921FB26F906F9B695716A0D1514BC2C` |
| `frontend/src/api/catalog.ts` | `D024B8C83E24326F39A51EECE5DF6DD82BE4E4E638FD3998427BEF08CABEA072` |
| `frontend/src/api/client.ts` | `9F6F9D8999F1A045E93BB7A40C165FF56BE891C69383256D86BD4E13E24889D4` |
| `frontend/src/test/api-mock.ts` | `A063CD996A3E524FA0BEC080578429410EAE77BEC16B3C2BCF2C33AE88151BDA` |
| `frontend/src/test/harness.tsx` | `C012E837F7A344B275D64B8E55E23C1FABF5E825C181CCC7517C72B0ED51AA1B` |
| `frontend/src/components/subscription-edit-dialog.integration.test.tsx` | `3CDF69C3EA790FD876E9A60B55330A97231488CAA37C5C2E4EE0E80951B5D359` |
| `frontend/src/components/import-subscription-dialog.integration.test.tsx` | `B9D871BA98C00DC3AAF184177FBE669408DBF005D33666622959B9BDF3491222` |
| `frontend/src/components/import-subscription-dialog.test.tsx` | `61C981EC8D6AB38EA7AEDBBFF9BC5358B6D285EA99717075B9EA62F1A48BECF8` |
| `frontend/src/components/subscription-edit-fix.test.tsx` | `E41C277C2E9F4C8AF437CAB455D4AA309D4E1F8222746BB9139F0D9168486980` |
| `frontend/src/pages/settings-subscriptions.test.tsx` | `E74BDEE52B0EAA1B2446860CA026E8F63B18F57411536FF95EB5CD2F76A5AAA6` |
| `frontend/src/pages/settings-engine.test.tsx` | `F667F6AA1ED243B388E4B56DD07073B564E9B74F7E0CCE70284B40675B954EC5` |
| `engine/internal/api/api.go` | `C5B1FF4964A0CD15D05FBDC440BB434739224A1CE89BD8837A9B17F1D6D87A3D` |
| `engine/internal/api/subscriptions.go` | `A88466510245A6E54DB8B87BCA3E7ADB366642020A6369FABC7F93D9C354E81E` |
| `engine/internal/api/subscription_fix_test.go` | `A38E6330CE68132E3B17AE1596CA38CCB94341EA611B20809692D23E8CA8FD81` |
| `engine/internal/api/subscription_profile_test.go` | `D8DEBA5B3D659D73E485A28F5CA89934718AD5DC767E964F147A5C740995ABF3` |
| `engine/internal/api/subscriptions_test.go` | `1450DA362FD4972C1BA4295D9937E17453638DE501428A1C55CFF0144F31EDA6` |
| `engine/internal/store/store.go` | `428E5DF8997F1C6DF40718A0FD9D43E74F954ED6D996E8423BB2862940766DA1` |
| `engine/go.mod` | `000F1BBEB2DB83242CED8AD0EDAE4E8D241C85708CB2123037ED28A43E969CCA` |
| `engine/go.sum` | `221D4DFFE53E63ACB3AB94334D0FE96F5A8B11561876B423B29B1DD2406F8F11` |
| `vitest.config.ts` | `E12E7685EA9C20727F82C285B69B4DF2503633880B972654D0C9E4D178AFA996` |
| `pnpm-lock.yaml` | `A06759B60EDA93DBA207706778A46B4B5E5609051CACA700DABB55D3023169FD` |
| `frontend/src/pages/subscription-recheck.probe.test.tsx` | `2F5A44D7D7811EC11672B5D48C03461384521B53C37A8CD95616DAD809B8C29C` |
| `engine/internal/api/subscription_recheck_probe_test.go` | `C04E640AD7FD95CBEB76CDD66F42300466A58573F7134F888B7BB63D19B2E044` |
