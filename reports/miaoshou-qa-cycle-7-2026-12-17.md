# IPCheck QA Cycle 7：真实节点复验

日期：2026-12-17（+08:00）
执行角色：独立督责审查者（源码/Git 只读；授权消费订阅流量）
工作树：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`

## 结论

**本轮功能复验通过，发行门禁未完成。**本轮 API 检查的两轮 run 均按预期完成（3/3、2/2），SSE 断线续传连续无重复；补充复验已确认 QA app 来源指纹、主进程/renderer/engine 与当前 WIP 产物哈希一致，使用全新隔离 profile 启动并成功加载 `app://ipcheck/`，sidecar 路径位于隔离 bundle 内。历史任务事件重放与 run 归属也已闭环。上述结论仅覆盖本轮记录的 macOS 功能复验，不代表跨平台或发行批准。

- P0：0
- P1：0（本轮的构建来源、独立 profile 与历史任务隔离证据缺口已闭环）
- P2：0
- P3：0（未确认可归因于产品的功能 BUG；Hysteria2 超时按运行环境/节点路径观测处理）
- 发行门禁未完成：Windows 验收、代码签名/公证，以及 VoiceOver/NVDA 等真实读屏验证尚未完成。

## 隔离构建与 SHA-256

隔离 QA 根目录：`/tmp/qa-cycle7`；bundle：`/tmp/qa-cycle7/build/qa/IPCheck-qa-darwin-arm64.app`。

- `qa-manifest.json` 格式 `qa-source-v1`，source SHA-256：`0ee1a24372125ce17efc6a53dbee4cbb43014a2e6242a7dedac462e442491a2e`。
- engine：bundle 内 `Contents/Resources/engine/ipcheck-engine` 与 WIP `build/engine/darwin-arm64/ipcheck-engine` 均为 `e1bdec01bc32b0313c068f26d28feb3aba29ab85a6ea289ab898492fcad45b58`。
- 主进程：bundle 内 `Contents/Resources/app/dist/main/index.cjs` 与 WIP `desktop/dist/main/index.cjs` 均为 `965c507d63aef99938d5c575fddd339d9b4c708a5bb39f458215aa07d2678d40`。
- renderer：实际打包路径为 `Contents/Resources/frontend/index.html`，与 WIP `frontend/dist/index.html` 均为 `58d1ea36e4221bb88743bf58f949841ae938a1d0d41be13b5ba823f898ecf28f`。
- 妙手独立复算上述 engine、主进程与 renderer 哈希；qa-manifest 中对应条目与复算结果一致。bundle 的 renderer 不在 `app/dist/renderer/`，以 manifest 与实际 `frontend/index.html` 路径为准。

### 构建来源与隔离运行证据（已闭环）

- QA app 使用全新 profile：`/tmp/qa-cycle7/profile`。profile 中 `data/engine.json` 记录 sidecar PID `47370`、端口 `55264`；进程命令路径指向该隔离 bundle 内的 `ipcheck-engine`。profile 目录含独立数据库及 Chromium 启动状态文件。
- 用户补充的 CDP 页面证据：`app://ipcheck/` 成功加载。manifest 的 source 指纹与 bundle 产物哈希绑定，补齐先前无法确认的主进程/renderer 当前 WIP 来源问题。
- 以上闭环只说明 QA bundle 的构建来源与 profile 隔离，不替代 Windows、签名/公证或真实读屏发行门禁。

## 历史构建与 API 执行边界

- Cycle 7 原 API run 所用 sidecar：`build/qa-cycle-6/app/Contents/Resources/engine/ipcheck-engine`；本地复算 SHA-256 为 `6b61db4994e1e6ba526e30eafffdbaf2f9c7bdd496aebb5e08fdfaf4ee00b511`，大小 18,375,938 bytes。
- 原 API run 前发现 sidecar PID 35280 由宿主 Electron 托管，监听 127.0.0.1:18888 并持有 `profile-v2/data/ipcheck.db`；API meta 报告 2 subscriptions、79 nodes。为避免同库并发/终止宿主托管进程，使用该现存 API，未在本 shell 启动 18889 实例。
- 以上是原 API 执行记录；其后补充的独立 QA app 已在前节单独核验，不应混为同一个进程或 profile。

## 未执行项与结果

- A/B 订阅：本次只读 meta 显示 2 subscriptions、79 nodes；使用现有订阅库，不重复下载/导入。目标节点 ID 与协议/地区匹配；完整 node ID 仅用于本报告定位，不包含地址、凭据或 IP。
- Run 1：`run_1797505708303973000_12`，2026-12-17 19:08:28.304 至 19:09:13.438 +08:00，done 3/3；顺序 SG VLESS、US Hysteria2、US Trojan。Hysteria2：总 status unknown，AI/streaming/Google 均网络错误（约 5 秒各探测），纯净度 unknown、0 个来源；Trojan：总 status unknown，AI/streaming/Google 网络错误（约 5 秒），纯净度 unknown、0 个来源；SG VLESS：总 status blocked，Google HTTP 204 成功（2320 ms），AI 中 Gemini HTTP 403 风控拒绝、ChatGPT HTTP 401 结构缺字段、Claude HTTP 403 后读取网络错误，Netflix 网络错误、YouTube HTTP 200 但证据不足；纯净度 unknown，仅 1 个出口来源。三个节点均有出口 IP 字段，但未记录其值及国家（响应无可用国家字段）。
- Run 2：`run_1797505753544139000_18`，19:09:13.544 至 19:09:58.680 +08:00，done 2/2；顺序 HK VLESS、HK Hysteria2。VLESS：总 status blocked，AI 三项均 HTTP 403 风控拒绝（约 1.5–2.8 秒）；Netflix HTTP 301 非结构化响应、YouTube HTTP 200 证据不足；Google HTTP 204 成功（1738 ms），纯净度 ok（3093 ms，两接口出口一致且无代理头泄漏）。Hysteria2：总 status unknown，AI/streaming 均约 5 秒网络错误；Google 约 5003 ms 网络错误，纯净度 unknown、0 个来源。两节点均有出口 IP 字段，未记录其值及国家。
- 两轮按时间串行完成，合计 5/5。Hysteria2 的所有检查均呈约 5 秒网络错误；当前结果属于该运行环境/节点路径观测，不能据此单独判为产品 BUG，也未证明 UDP 被系统性阻断。
- SSE：`app://ipcheck` CORS OPTIONS 返回 204，允许头包含 `Last-Event-ID`。Run 1 的全局事件 ID 为 13–17；首连读取 13、14、15 后主动断开，以 `Last-Event-ID: 15` 重连仅获 16、17，合并序列连续、无重复。早先以示例游标 3 重连会重放 13–17，因游标低于本 run 首事件，不作为缺陷证据。
- 历史任务隔离 API 复验（用户补充的重放结果）：Run 1 `run_1797505708303973000_12` 重放事件 13–17，所有事件 `job.id` 均等于该 run；Run 2 `run_1797505753544139000_18` 重放 19–22，所有事件 `job.id` 均等于该 run；再次重放 Run 1 仍为 13–17，未见跨任务事件。此组事件重放数据由用户提供，本轮本地没有对应导出文件可再次独立读取；按补充证据记为已闭环。
- 节点状态分类和外部端点响应不是产品 BUG 结论。整体功能复验通过；发行门禁仍未完成。

## 范围与清理

- 原 API run 仍是通过宿主 sidecar PID 35280、`127.0.0.1:18888` 与既有 `profile-v2/data` 完成；当时未按计划在同一 shell 启动 18889 实例，属于明确执行偏差。补充的独立 Electron 构建/profile 验证在 `/tmp/qa-cycle7` 另行完成，不覆盖或改写旧数据。
- 没有改动、暂存或重建源码/Git 内容。本轮只复算现存隔离 bundle 和 WIP 产物哈希，并更新本报告。
- 报告不记录 token、订阅 URL、完整 IP 或节点服务器地址。
- 审前工作树已有多处用户修改、删除及未跟踪报告/文件（包括 QA Cycle 1–6 报告）。本轮唯一跟踪文件变更为本报告；未清理、覆盖或删除其他既有变更，未改动被忽略的 QA 产物。
- 本次 API 调用未创建订阅临时文件；Node SSE 读取所用内存缓冲未落仓库。
