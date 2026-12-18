# IPCheck QA Cycle 3 — 剩余 P1/P2 定向测试

日期：2026-12-16  
执行角色：独立测试工程师（只读）  
范围：指定 qa-source-v1 快照 `5d2f2c461b0034bd063334ffd7699ae851ccad02c99f4d04cbeaba90cee4866c`；HEAD `419b9e9e22853d1b95117324bdb0984d0b9610c9`。测试使用隔离 packaged QA bundle、独立 profile 与无敏感 fixture；未改源码、Git、既有报告或原有构建产物。Cycle 3 唯一仓库新增文件为本报告，临时脚本/证据放在 `build/qa-cycle-3/evidence/`。

## 结论

**本轮新增确认 BUG：0 项；新增确认交互逻辑缺陷：0 项。**

Cycle 3 实际补齐了托管引擎 LAN 正向端到端链路和 1100×680 全页矩阵。剪贴板原生成功/拒绝/底层失败反馈与真实宿主 SSE 断流重连仍未形成有效可判定样本，继续列为待证据风险，不按失败或通过推断。

| 分类 | P0 | P1 | P2 | P3 | 总计 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 新确认 BUG | 0 | 0 | 0 | 0 | 0 |
| 新确认交互逻辑缺陷 | 0 | 0 | 0 | 0 | 0 |
| 待证据风险 | 0 | 2 | 2 | 0 | 4 |
| 发行门禁 | 0 | 2 | 1 | 0 | 3 |

## 实测证据

### P1-门禁：托管 Electron LAN UI → 实际监听 → LAN GET（正向链路通过）

运行隔离 packaged app 时未设置 `IPCHECK_ENGINE_EXTERNAL`、`IPCHECK_ENGINE_URL` 或 `IPCHECK_TOKEN`；通过新的 `IPCHECK_USER_DATA` profile 启动真实 Electron 45.2.2 arm64 和随包 Go 引擎。握手记录 `engineMode=managed`、`dev=false`、engine PID 与 loopback API 端口；相关本地证据在 `build/qa-cycle-3/evidence/managed-smoke/`。

复现/观测步骤与结果：

1. 首次启动进入首检向导，点击“暂缓，稍后再说”，经产品导航打开 设置 → 安全；LAN 开关初始 `aria-checked=false`，状态“引擎当前仅本机监听”。
2. 点击 LAN switch 后出现“开启局域网访问？”确认框；确认并保存后开关为 true，页面显示“已保存，下次启动生效”。此时分发服务没有运行，因此没有把偏好状态误读成已监听。
3. 仅向隔离 engine API 导入一个 loopback `127.0.0.1` 测试节点（含 fixture-only 凭据标记），保存为占位导出草稿；未启动节点检查，也未访问外部节点。
4. 重启隔离 Electron 以应用偏好。设置安全页显示“引擎已生效（局域网监听）”。从配置导出 → 导出服务页启动真实分发服务，UI 状态为“运行中 · 192.168.31.37:18080”，监听范围与 URL 都是该局域网 IPv4。
5. 从本机 LAN IPv4 的订阅 URL 发起 GET：**HTTP 200**，657 bytes；内容含 `proxies:`、占位符 `<YOUR_PASSWORD>` 与测试节点名，不含真实用户数据。停止分发服务后重试同一 LAN 地址得到 `ECONNREFUSED`。

**限制/边界**：关闭偏好后的完整重启复验未成功完成。尝试启动第二个 Electron 时复用了旧 profile/单实例进程；CDP 请求 `ECONNREFUSED 127.0.0.1:60372`，所读取旧页面快照仍显示 LAN 生效，因此不把该快照作为“关闭后 loopback”的证据。正向开启与实际 LAN GET 已闭环；loopback 关闭态在 Cycle 2 的 Go socket 测试已通过，本轮没有新的相反证据。第二台物理设备未连接。

### P2：真实 Electron 1100×680 中间窄宽逐页矩阵（通过）

为避免改原脚本，复制 `scripts/evidence/capture-native-window-matrix.mjs` 到隔离目录，仅将尺寸设为 `1100×680`，将 `expectedPages` 改为 14，并把 helper/fixture/输出路径锚定至仓库现有资源与 `build/qa-cycle-3/evidence/`。首次两次尝试分别因副本相对导入路径、fixture 根路径报 `ERR_MODULE_NOT_FOUND` / `ENOENT`；修正隔离副本后执行：

```bash
IPCHECK_QA_ROOT="…/build/qa-cycle-2/qa-root" \
  node build/qa-cycle-3/evidence/capture-1100-matrix.mjs --packaged-qa --phase=matrix
```

结果：`build/native-window-matrix/run-pSnApd/results.json`，**14/14 PASS**（7 页面 × 浅/深主题），Electron 正常退出。独立摘要 `build/qa-cycle-3/evidence/window-summary.json`：尺寸均为 `1100×680`、横向溢出 0、主要操作未命中/禁用 0；每场景截图留有 SHA256。此次只跑 matrix；焦点依据仍为 Cycle 2 在 `1024×680` 的订阅导入/编辑 modal 2/2 PASS，不把它外推为 1100 尺寸的逐对话框焦点实测。

### P1-门禁：原生系统剪贴板三态反馈（未闭环）

真实 Electron 使用独立 profile，尝试用 CDP 把窗口置前并 `window.focus()`，再对纯标记 `IPCHECK-QA-CLIPBOARD-OK` 调用原生 `navigator.clipboard.writeText`。记录在 `build/qa-cycle-3/evidence/clip-host/native-write-focused.json`：

```json
{"write":false,"name":"NotAllowedError","message":"Failed to execute 'writeText' on 'Clipboard': Document is not focused.","focused":false}
```

未写入系统剪贴板；这是 renderer focus 门槛，不可据此认定系统权限拒绝或产品错误。尝试的第二个独立 profile 下，UI 首检向导最初挡住导出页；暂缓后页面打开，但隔离引擎 API 中虽已创建 fixture 节点且导出 draft 含节点，导出 UI 仍显示“候选 0 / 草稿为空”、复制按钮 disabled。自然 UI 预览需要已完成检查产生候选；为遵守不使用真实用户数据且不扩大到外部节点检查的约束，没有强行制造外网检查或篡改 React Query 状态。

现有页面测试 `frontend/src/pages/export-page.test.tsx:1136–1152` 验证 clipboard Promise resolve 时传入占位内容并显示成功反馈；`frontend/src/pages/ExportPage.tsx:389–401` 对 `writeText` reject 的代码反馈为“剪贴板不可用，请手动选择预览内容复制”。但本轮没有在真实宿主验证产品页面的成功、拒绝、底层失败三种反馈，也未从系统剪贴板回读确认正文。拒绝注入与失败注入未在有效预览/聚焦页面条件下执行；不得写作已通过。

### P2-门禁：真实宿主 SSE 断流重连 / A→B→A（未形成有效样本）

在托管 Electron profile 创建了一个全节点、仅一个 loopback fixture 节点的 AI-only 测试任务，API 返回 HTTP 202，状态 running。随后从 loopback API 按 `/api/v1/runs/{id}/events` 读取并尝试重新带 `Last-Event-ID` 连接；记录 `build/qa-cycle-3/evidence/clip-host/sse-reconnect.json` 中首连和重连均为 0 events，事件序列无法判定。紧接着 `GET /api/v1/runs/{id}` 返回 `RUN_NOT_FOUND`。托管引擎日志（`build/qa-cycle-3/evidence/managed-smoke/profile/logs/engine.log`）末尾显示 Electron 主进程发送 `/internal/shutdown`，引擎记录“活动检查任务已退出，内核进程组清理完成”。因此采样与 app 生命周期清理交叠，并非有效的断流重连轨迹；**不能据此报告丢事件/重复事件 BUG，也不能宣称宿主重连通过**。

Cycle 2 已取得的 Go `TestRunEvents*`、刷新 barrier race/并发幂等和前端 `runs.test.ts` 12/12 证据不在本轮重复登记为 Cycle 3 新结果；本轮额外复核 `pnpm exec vitest run frontend/src/api/runs.test.ts`，12/12 通过（789ms）。后续真实宿主验证需保持 Electron 与引擎存活，在客户端控制的 AbortController 下断开 SSE，而不是关闭 app/引擎；随后对同一 run 记录请求 cursor、事件 ID 序列、最终状态，并在 A→B→A 切换时确认旧 run 不串入新任务。

## 未关闭项与建议下一批 ZCode

### P1 — 剪贴板反馈宿主三态

- 在可聚焦的真实 Electron 窗口和有无敏感数据的 fixture 预览下，分别跑原生 clipboard resolve、真实权限拒绝、接口 reject/底层失败。
- 每次记录 `document.hasFocus()`、Promise 结果、剪贴板回读、页面反馈；确保失败不报成功，界面/日志不带凭据。
- 复现当前限制时使用 app 内实际点击与 macOS 前台焦点控制；不能仅用 CDP `window.focus()` 的结果代表用户焦点。

### P1 — LAN 关闭态端到端重启复验

- 为每轮使用不同、全新 userData profile，避免 macOS 单实例把第二次 launch 转发给旧进程。
- 在托管引擎状态下关闭偏好并保存，完整退出后重启；启动分发服务后验证设置 applied 标签、URL 回到 loopback、loopback GET 200、LAN IPv4 连接失败。
- 当前“开启态”实测已证明；物理第二客户端另行补测。

### P2 — SSE 宿主断流与 A→B→A

- 改用外部控制的 SSE reader 取消连接，不关 app；保持本地运行任务与引擎存活，通过 Last-Event-ID 重连。
- 对事件 ID 去重并按顺序比对前后事件、完成状态与 UI 当前任务；切换 run 时确保旧事件不会覆盖新 run。

### 发行门禁

Windows 全量、VoiceOver/NVDA 实机读屏与签名/公证未执行；不由 macOS Chromium AX 或模拟结果替代。
