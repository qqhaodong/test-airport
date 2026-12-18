# IPCheck QA Cycle 2 — RISK-01/02/03 定向关闭

日期：2026-12-16  
执行方式：只读测试；不改源码、Git、既有报告或构建产物；唯一新增本文件。测试使用隔离 QA root（`build/qa-cycle-2/qa-root/`）与临时证据目录，不使用真实用户数据。

## 快照与边界

| 项 | 值 |
| --- | --- |
| 指定源快照 | `qa-source-v1 5d2f2c461b0034bd063334ffd7699ae851ccad02c99f4d04cbeaba90cee4866c`（重新打包校验一致） |
| HEAD | `419b9e9e22853d1b95117324bdb0984d0b9610c9` |
| Electron | 45.2.2 arm64 packaged QA bundle（`app.isPackaged=true`、sandbox/contextIsolation/webSecurity 开、nodeIntegration 关） |
| 平台 | macOS（Darwin）；未做 Windows/实机读屏 |

## 结论

**新增确认 BUG / 交互缺陷：0 项。**

Cycle 1 的三项风险中，RISK-02 已获得较充分的定向证据；RISK-01 与 RISK-03 为**部分关闭**，仍有明确未覆盖门禁（见文末）。未发现任何新的 P0–P3 缺陷。

## 已取得证据

### RISK-01 真实 Electron 逐页布局与焦点（部分关闭）

命令（隔离打包产物）：

```bash
IPCHECK_QA_ROOT="…/build/qa-cycle-2/qa-root" node scripts/evidence/capture-native-window-matrix.mjs --packaged-qa --phase=matrix
```

- 结果 `build/native-window-matrix/run-y2OZob/results.json`：**28/28 PASS，0 failures**，Electron 正常退出（exitCode 0），fixture 停止。
- 覆盖：默认 `1280×800` 与最小允许 `1024×680`，浅/深两主题 × 7 个页面（overview/nodes/runs/trends/recommend/export/settings）。
- 每个场景记录 document/shell/main/page 的 `scrollWidth` 与 `clientWidth`；全部 `scroll ≤ client+1`，即**无横向溢出**。
- 主要操作（刷新数据 / 导入订阅 / 开始检查 / 时间范围 / 调整门槛 / 生成并下载 / 设置导入）在两种尺寸下均 `hit=true` 且 `enabled=true`；Export 在最小尺寸需纵向滚动 2 次到达，仍可达，不计缺陷。
- 截图逐张 SHA256 去重校验通过。

键盘焦点补充（同一隔离 app）：

```bash
IPCHECK_QA_ROOT="…/build/qa-cycle-2/qa-root" node scripts/evidence/capture-native-window-matrix.mjs --packaged-qa --phase=modal
```

- 结果 `build/native-window-matrix/run-WCJOyI/results.json`：订阅导入、编辑两个对话框 **2/2 PASS**，窗口 `1024×680`。
- 断言包含：初始焦点在 dialog 内、`aria-modal=true`；正向 Tab 与 Shift+Tab 各成闭环且不逃逸、不落入隐藏控件；本地文件模式能到达「选择文件」；Escape 关闭并把焦点归还原触发按钮；校验错误可见且经 Chromium AX 播报、背景 inert。

**残留边界（不是缺陷）**：现有矩阵脚本 `WINDOWS` 固定为 `[[1280,800],[1024,680]]`，**未覆盖第三种“中间窄宽”尺寸**（例如 1100×680），因此不能宣称“任意窄宽均无溢出”；Cycle 1 所述“原生窄窗逐页布局”仅在这两个官方契约尺寸上得到证实。VoiceOver/NVDA 实际播报与转子顺序未验证（本轮 AX 仅为 Chromium 语义）。

### RISK-02 loopback 慢刷新冲突 / SSE / 并发（基本关闭）

慢刷新屏障与旧响应覆盖（`engine/internal/api/subscription_refresh_race_test.go`）：

```bash
cd engine && go test -count=1 ./internal/api \
  -run 'TestRefreshRace|TestRefreshRaceHTTP409|TestConcurrentImportSameRequestIDCreatesOneSubscription'
# ok ipcheck/engine/internal/api 3.529s
```

覆盖：刷新请求被 barrier 暂停期间并发修改 URL / 停用 / 删除，断言旧响应不会覆盖新状态、不复活已删除订阅、不写回旧错误态；HTTP 409 stale sentinel；相同 RequestID 并发导入只创建一条订阅。

SSE：

```bash
cd engine && go test -count=1 ./internal/api -run 'TestRunEvents'        # 通过
pnpm exec vitest run frontend/src/api/runs.test.ts                         # 12 passed (813ms)
```

- 服务端 `TestRunEventsStreamReplaysFinished` 验证结束后带 `Last-Event-ID` 重连可重放 started/finished；`TestRunEventsLastEventIDRejectsNegativeAndGarbage` 验证非法 cursor 处理与 header/query 优先级。
- 客户端 `frontend/src/api/runs.ts` 维护 last event id，EOF/网络错误/空闲超时后指数退避重连（上限 5 次、基础 1s、上限 10s、空闲 45s）；`useRunStream` 在订阅切换时避免旧任务状态泄漏；12 项 Vitest 全通过。

**残留边界**：以上均为 Go/Vitest 层与真实 loopback httptest，**未在真实 Electron 里由外部服务主动断网再恢复做端到端 A→B→A 观测**；请求序列的最终一致性已在屏障测试中断言，但“宿主网络抖动 → UI 恢复”的现场链路仍是门禁（非缺陷结论）。

### RISK-03 LAN 可达性 / 系统剪贴板（未关闭）

Go 分发服务真实 socket 集成测试：

```bash
cd engine && go test -count=1 ./internal/distribute -run \
  'TestListenScopeDefaultsToLoopback|TestLANAccessListensOnAllInterfaces|TestApplyLANAccessTogglesWithoutLosingToken|TestLANStatusURLUsesRealLANIPv4AndIsReachable'
# ok ipcheck/engine/internal/distribute 3.124s
```

已证实：默认仅监听 `127.0.0.1`；开启 LAN 后绑定真实局域网 IPv4（排除虚拟网卡），`status.URL` 用该地址且可直接拉取；运行中 `ApplyLANAccess(true/false)` 即时生效并保持令牌不变；同值应用 no-op。

**残留边界（关键门禁）**：

1. **真实 Electron 设置页 LAN 开关 → 引擎实际监听**的端到端未验证。当前隔离 app 以 `IPCHECK_ENGINE_EXTERNAL=1` + 回环 fake engine 启动，走的是外部引擎通道，无法驱动产品自带的分发服务；因此“界面状态与真实监听一致”只有 Go 服务层证据。
2. **第二台物理客户端**不可用，未做跨设备拉取。
3. **原生系统剪贴板三态反馈未在真实 Electron 核验**。代码路径存在（`frontend/src/pages/ExportPage.tsx`：配置全文复制与订阅地址复制均为 `navigator.clipboard.writeText(...)`，成功/异常分别给出提示），但静态阅读不构成宿主实测；成功、权限拒绝、底层失败三种结果与“不误报成功、不泄漏凭据”均未实测。自动化环境无法可靠注入剪贴板拒绝，故不重复尝试。

## 仍未覆盖门禁（分级）

- **P1**：真实 Electron 内 LAN 开关与监听范围一致性端到端验收（含设置保存后的 applied 状态与错误可见性）；需要托管引擎（非 external engine）运行入口。
- **P1**：原生系统剪贴板成功/拒绝/失败三态反馈（使用无敏感文本），验证不误报成功、失败时不泄漏凭据到界面。
- **P2**：真实 Electron 中间“窄宽”尺寸（如 1100×680）逐页布局矩阵；现有脚本仅 1280×800 与 1024×680。
- **P2**：真实宿主下 SSE 断线恢复 / A→B→A 的现场观测（当前为 Go+Vitest 层证据）。
- **P3**：第二物理客户端经 LAN 地址拉取。
- **发行门禁**：Windows 全量、VoiceOver/NVDA 实机读屏、签名与公证，本轮均未执行（与 Cycle 1 口径一致）。

## 建议的最小后续动作

1. 增加一个 1100×680 的窄宽场景到独立证据脚本（或在临时目录内扩展），补足 RISK-01 的尺寸连续性。
2. 用托管引擎启动真实 Electron，从设置安全页触发 LAN 开关，用本机 LAN IP 与另一进程/socket 核对监听范围与界面标签。
3. 以临时 profile + 无敏感占位文本驱动导出页复制，分别模拟剪贴板 resolve/reject，记录 UI 反馈与剪贴板内容。
4. 在真实宿主用可控 loopback 服务制造 SSE 断流，观察重连与任务状态归并。
