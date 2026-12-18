# IPCheck QA Cycle 4 — 真实订阅链路验收

日期：2026-12-16  
执行角色：独立测试工程师（只读）  
快照：`qa-source-v1 5d2f2c461b0034bd063334ffd7699ae851ccad02c99f4d04cbeaba90cee4866c`，HEAD `419b9e9e22853d1b95117324bdb0984d0b9610c9`。  
本轮唯一新增仓库文件为本报告。使用隔离 `IPCHECK_USER_DATA` profile、托管引擎和隔离 packaged arm64 Electron；未读写真实用户配置。

## 脱敏声明

完整订阅 URL、查询参数、令牌、节点凭据、UUID、密码均未写入本报告或任何保留证据。报告中的来源统一记为 `<redacted>`。只用于一次性只读解析的订阅 A 临时正文已在验收后删除；所有 overlay helper 与临时测试文件也已删除。隔离 profile 中保留的数据仅限本轮隔离引擎数据库内的测试订阅，不用于发布或回写。

## 结论

**新增确认 BUG：1 项（P1）；新增确认交互逻辑缺陷：0 项。**  
“同一 URL 再次导入创建第二条订阅”经源码与既有测试交叉核对，属**设计允许**，不是 BUG。B 导入、A/B 手动刷新、编辑/停用/删除、节点长列表、导出序列化等未完成，列为剩余边界，不在本轮下结论。

| 分类 | P0 | P1 | P2 | P3 | 总计 |
| --- | ---: | ---: | ---: | ---: | ---: |
| 新确认 BUG | 0 | 1 | 0 | 0 | 1 |
| 新确认交互逻辑缺陷 | 0 | 0 | 0 | 0 | 0 |
| 待证据风险 | 0 | 0 | 3 | 0 | 3 |
| 发行门禁 | 0 | 2 | 1 | 0 | 3 |

## A 的真实 Electron UI 导入证据

入口：设置 → 订阅管理 → 导入订阅；`IPCHECK_ENGINE_EXTERNAL` 未设置，运行态 `engineMode=managed`、本地回环 API，隔离 profile 初始订阅数为 0。地址在自动化输入框中直接使用，未打印到终端；采集结果对来源地址脱敏。

首次导入 A 的结果（脱敏）：

- 源条目：64；导入：50；重复：3；跳过：11（账目封闭 64 = 50 + 3 + 11）。
- 协议分布：VLESS 49、Hysteria2 11、SS 1；落库覆盖节点：61。
- 源协议统计：VLESS 49、Hysteria2 12、SS 3。
- 解析问题：15 行展开提示；其中明确可见第 49–53 行为字段 `udp` 的 `unsupported_field`。提示汇总称：其余未展开问题中，7 行节点已入库但执行参数不完整，3 行被跳过。
- UI 将订阅来源显示为 `<redacted>`，未发现向响应/日志明文输出完整 URL 或 token 的证据。

上述是真实 UI + 托管引擎同次请求的统计；实时订阅内容可能变化，数值仅绑定本次运行，不外推为未来快照常量。

## “同一 URL 再次导入产生第二条订阅”：设计允许

复现：在同一隔离 profile、真实 UI 中对已存在的 `<redacted>` A 地址再次点击“导入订阅”，名称改为 `Cycle4-A-duplicate`，自动检查开关保持默认开启，点击“开始导入”。

实测：订阅总数由 1 变为 2，覆盖节点由 61 变为 122；第二次响应仍按该次源内容报告 64 条、导入 50、重复 3、跳过 11。第二次操作没有触发新的检查任务（托管引擎任务列表实测为 0）。

判定：**这不是 BUG，是设计允许的多订阅。**

依据：

- `engine/internal/api/subscription_idempotency_test.go:30-38` 的 `clientRequestId` 是请求级键；同键重放返回原响应，键不同则重新导入。
- `subscription_idempotency_test.go:226-274` 明确旧路径与带 `clientRequestId` 的新路径各创建一个订阅，并断言总订阅数为 2；同键重试才重放原响应。
- `engine/internal/api/subscription_accounting_test.go:100-139` 明确区分同一内容中的解析重复和跨订阅存储去重；去重指纹按订阅隔离。
- 因此 UI 的“导入订阅”是新建订阅动作，不提供“按 URL 全局唯一”契约；重复 URL 可被用户有意保存为不同配置/名称的订阅。已有 `requestId` 幂等只覆盖网络超时/并发导致的同一请求重放，不应改作 URL 全局去重。

## P1 BUG：无害默认参数导致 VLESS 配置缺失，且 WS path 差异可能被去重合并

### 复现

1. 在隔离 profile 中用真实 UI 导入 A；得到上述统计，UI 提示多条 `unsupported_field`。
2. 将 A 正文临时以受限权限放入 `/tmp`，通过 Go `-overlay` 注入 `/tmp` 测试调用现有 `subscription.ParsePayloadWithStats`；不修改仓库包，运行后删除临时文件。测试只输出聚合统计，不输出 URI、主机、路径值或凭据。
3. 同一方法可独立读取仓库解析器结果；源码定位至 [uri_runtime.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/subscription/uri_runtime.go) 与 [parser.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/subscription/parser.go)。

本次实测 A（与实时下载时刻绑定）：

```text
SourceCount=64
Complete=11
Incomplete=29
ParsedDuplicates=24
Failed=0
Issues=232
sourceKinds={vless:52, hysteria2:12}
field headerType=52
field pcs=52
field quicSecurity=52
field serviceName=52
```

即 52 条 VLESS 全部因四个字段产生 `unsupported_field`；其中 29 条摘要可用但 `Config=nil` 的条目计入 Incomplete，另有 24 条在生成摘要后被判为重复。Codex 先前独立读取得到 65/25，说明订阅内容会随下载时刻变化；本报告只采用本次 overlay 实测的 64/24，不将其当作稳定产品常量。

### 预期与实际

- **预期**：`headerType=none`、`quicSecurity=none`、`serviceName=`（空值）、`pcs=`（空值）等为协议默认/无害参数时，应等价忽略并继续生成可执行的 VLESS RuntimeConfig；同 `host:port + uuid` 但不同 WS `path` 的条目是不同连接语义，应分别保留。
- **实际**：当前 VLESS 白名单位于 `uri_runtime.go` 的 `vlessConfigFromURI`，仅接受 `encryption/security/sni/fp/alpn/flow/pbk/sid/support-x25519mlkem768/type/host/path/allowInsecure/insecure/pinnedPeerCertificateChainSha256`。上述四个字段即使为空或默认值也被 `unknownQueryProblems` 报 `unsupported_field`，随后 `ParseURI` 返回 `Config=nil`、`NeedsRefresh=true`。这类节点不能进入可执行/可导出的 canonical 集合。
- 同一 A 中有 `/pq/sg2../sg8`、`/pq/jp2../jp5`、`/pq/us2../us8` 等不同 WS path 的同 host:port+uuid 条目。仓库已有 `TestParsePayloadVLESSDedupByConnectionSemantics`（`vless_import_test.go:163-192`）明确要求只差 WS path 必须保留且指纹不同；但在这些条目因上述字段问题得到 `Config=nil` 时，`parser.go:142-182` 的去重发生在 Config 校验之后、`seen[node.Fingerprint]` 仅基于摘要层指纹。`ParseURI` 在配置解析失败时不把传输 `path` 纳入该指纹，导致不同 WS path 的条目被计为重复而丢弃。

### 影响

- A 中 52 条 VLESS 无一获得完整 canonical config；其中 29 条直接 incomplete，另有一部分在重复判定中丢失。节点页、检查任务与导出只能看到少量 Hysteria2/其他完整条目，真实可用 VLESS 容量严重缩水。
- 不同 WS path 的节点可能共享 `host:port+uuid` 摘要指纹而被误判重复，导致地区/入口节点缺失；用户无法从 UI 分辨这是源站问题还是本地解析/去重问题。
- 订阅内容每次下载会变化，用户刷新后节点数与可用性可能出现不可解释的跳变；旧完整节点若被不完整结果替换，会影响检查与导出连续性。

### 文件区域

- [uri_runtime.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/subscription/uri_runtime.go)：VLESS allowed 字段集合、未知 query 报错的实现。
- [parser.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/subscription/parser.go#L142-L182)：摘要成功后在 `node.Config == nil` 情形下仅按 `node.Fingerprint` 去重。
- [runtime.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/subscription/runtime.go#L215-L220)：`uriConfigIssues` 将规范配置失败映射为字段问题。
- 关联回归：[vless_import_test.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/subscription/vless_import_test.go#L163-L192) 已覆盖“不同 WS path 不可合并”，但未覆盖“Config=nil + 相同摘要 + 不同 path”的组合。

### 最小修复建议

1. 在 VLESS URI 解析中将 `headerType`、`quicSecurity`、`serviceName`、`pcs` 纳入已识别字段；仅当取值非默认/非空且确实改变执行语义时才报 unsupported，默认空值/`none` 应安全忽略。对其他新字段保持审慎，但不要把无害默认值升级为整条不可执行。
2. 调整去重顺序/身份：对摘要成功但 `Config==nil` 的条目，在 `seen` 前构造包含规范化传输摘要（至少 `type/network`、WS/gRPC path/serviceName 等连接语义字段）的去重键；或在 Config 失败后直接从原始 URI 提取传输摘要。不得继续只用 host:port+uuid。
3. 增加回归用例：52 条同结构 VLESS（含空默认字段）全部 Complete；同 host:port+uuid、不同 `/pq/*` path 在 Config=nil 条件下仍全部保留；UI 导入统计不再出现无意义的大批 incomplete/duplicate。
4. 验收：A 再导入后 VLESS 可执行节点数与源有效 VLESS 数一致（允许源站真实失效/畸形条目另行如实统计），导出预览不含 `ConfigState=incomplete` 节点，且不同 WS path 均有独立 fingerprint/节点记录。

## 未完成边界

- B 的 UI 导入、B 的统计与节点验收未执行。
- A/B 手动刷新耗时、节点变化、错误处理，以及刷新期间编辑/停用/删除的状态一致性未执行。
- 节点页长列表搜索/筛选/分页、协议标签/端口/名称展示、截断/空白未执行。
- A+B 合并导出的下载、协议序列化、占位凭据模式与真实凭据泄漏检查未执行。
- 真实检查任务未启动；没有消耗节点流量。剪贴板沿用 Cycle 3 的真实宿主焦点限制结论，不重复尝试。
- 第二台物理客户端、VoiceOver/NVDA、Windows 全量、签名/公证仍为发行门禁。

## 建议下一批 ZCode 项

1. 按上述最小修复处理 VLESS 默认字段与 Config=nil 去重键，先补三组定向回归测试。
2. 完成 B 导入与 A/B 合并导出，验证 UI 显示的节点数、可导出节点数与 `ConfigState` 一致。
3. 为解析器增加“实时订阅统计快照”诊断（SourceCount/Complete/Incomplete/ParsedDuplicates + 字段计数），仅输出聚合值，帮助解释内容波动而不泄露凭据。
