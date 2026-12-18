# IPCheck QA Cycle 5：P1 解析修复后的真实订阅复审

日期：2026-12-17  
审查角色：独立督责审查者（只读源码/Git；真实 Electron 隔离验收）  
工作树：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`  
分支：`Developer-0.1`

## 结论

- **本批 P1 解析修复：PASS（限本轮快照）。**
- **新增已确认 BUG：P0 0、P1 0、P2 0、P3 0。**
- Codex 给出的关键对照已独立复现：A 订阅实时内容统计为 `SourceCount=64 / Complete=60 / Incomplete=0 / ParsedDuplicates=4 / Failed=0`，节点 60（VLESS 49 + Hysteria2 11），issues 仅 4 条 duplicate、无 unsupported。
- B 订阅 19 条全部导入：VLESS 14 + Trojan 5，无跳过、无重复、无解析问题。
- 真实 Electron + 托管引擎下，通用配置导入 A、长列表、导出占位凭据/UDP/WS path、订阅改名/停用/启用/删除均已闭环；未发现新的产品缺陷。
- 仍有明确边界：原生剪贴板三态未闭环（本轮按指令仅尝试一次，UI 正确提示不可用）；真实宿主 SSE 断流/A→B→A 未执行；自建回环订阅 D 被产品安全策略拒绝。详见“未完成边界”。

## 快照与完整性

| 项 | 审前 | 审后 |
|---|---|---|
| HEAD | `419b9e9e22853d1b95117324bdb0984d0b9610c9` | 同左 |
| Git tree | `6cc2a92be798474097c3ed53350ee3d12b6619eb` | 同左 |
| qa-source-v1 | `52ae4389f93e9727d3c137e1f2f939e8f5b95e954687baded9066aacecc12ec7` | 同左 |
| 源码文件数 / missing | 549 / 0 | 549 / 0 |

审前 `git status --short --branch` 已记录：14 个 tracked 修改/删除、若干既有 untracked 报告/测试文件及 `__pycache__/`。审后复核仅新增本报告；未修改源码、未暂存、未提交。

### 过程偏差披露

会话早期为确认脚本能力执行了 `node scripts/qa_package.mjs --help`；该脚本不支持 `--help`，实际触发了一次打包并刷新既有 `build/qa` 与 smoke 证据。此后所有 Electron 验收均改用 `IPCHECK_QA_ROOT=/abs/build/qa-cycle-5`、`QA_EVIDENCE_DIR=... --arch arm64 --skip-smoke` 的隔离副本，未再触碰 `build/qa`。该偏差不改变源码/Git 指纹，但属于对既有构建产物的写入，如实记录。

## P1 修复复验

### Go 全量测试

```text
cd engine && go test -count=1 ./...
```

实际退出码 **0**；20 个包全部 `ok`（`cmd/yamlcheck` 无测试文件），包含 `internal/subscription`、`internal/api`、`internal/kernel`、`internal/export`、`internal/store` 等。

### 解析统计（overlay 只读探针）

- A 订阅（实时内容，通用分享链接形态）：`SourceCount=64`、`Complete=60`、`Incomplete=0`、`ParsedDuplicates=4`、`Failed=0`；节点 60 = VLESS 49 + Hysteria2 11；issues 仅 4 条 duplicate，无 unsupported。
- 修复前同口径：`Complete=11`、`Incomplete=29`、`ParsedDuplicates=24`，与本轮差异显著。
- 目标 WS path 抽查：`/pq/sg2`、`/pq/sg3`、`/pq/sg4`、`/pq/sg5`、`/pq/jp2`、`/pq/us2` 等不同 path 的节点均分别存在，不再被错误合并；A 中 52 条 VLESS 带无害默认字段仍可执行。
- B 订阅：源 19 条，导入 19、重复 0、跳过 0；协议分布 Trojan 5 + VLESS 14，解析问题“无”。

对应修复文件：[uri_runtime.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/subscription/uri_runtime.go)、[parser.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/subscription/parser.go)、[p1_compat_test.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/subscription/p1_compat_test.go)。

## UA / 上游内容形态差异（非缺陷定性）

同一 A 地址在两种导入形态下，上游返回内容不同，统计口径也不同：

| 导入形态 | UI 结果 | 节点/账目 |
|---|---|---|
| 默认 Clash 兼容 | 上游按 mihomo/Clash 语义返回 YAML 形态 | 旧口径：导入 50、重复 3、跳过 11；61 节点，含 11 条 incomplete 与 udp unsupported |
| 通用 | 上游返回分享链接形态 | 导入 60、重复 4、跳过 0；60 节点，与 overlay 修复后口径一致 |

结论：这是**订阅服务端按 UA/请求配置返回不同内容形态**导致的环境/配置事实，现有证据不足以判定为 P1/P2 产品 BUG，因此不计入 P0–P3。建议下一批补双形态回归矩阵，明确两种形态下 `udp/headerType/quicSecurity/serviceName/pcs` 的预期与失败口径。

## 真实 Electron 验收

环境：packaged arm64 QA app、真实托管 Go sidecar、全新隔离 profile、CDP 驱动；所有地址/token 仅在进程内存中使用，报告与证据统一脱敏。

### 节点页长列表

A+B+C 合计 379 节点期间：

- 分页每页 250，共 2 页（250 + 129）；计数行显示“共 379 个节点 · 3 个订阅”。
- 搜索唯一词命中 1；前缀词 `C5LONG` 命中 300，跨页为 250 + 50。
- 协议筛选：VLESS 363、Hysteria2 11、Trojan 5；订阅筛选：A 60、B 19、C 300。
- 行内可见协议标签与 `:443` 端口文本；过滤由服务端生效，`total` 与 `matched` 口径区分正确。

### 导出

- A+B（79 节点）与全量（379 节点）预览均 `valid=true`、凭据模式为 placeholder。
- A+B：VLESS 63 + Hysteria2 11 + Trojan 5；UUID 63 个全部为 `<YOUR_UUID>`，密码 16 个全部为 `<YOUR_PASSWORD>`；真实凭据泄漏 0；唯一 WS path 18，目标 path 各 1；jp≥2 = 4、us≥2 = 11；正文 SHA-256 `6faadeb91b8705791b2c0ce92ac6417be09fd501138c90bcc7b1e85108a28445`。
- 全量：VLESS 363 + Hysteria2 11 + Trojan 5；`udp: true` 100 条、`udp: false` 0 条；UUID 363 个全占位、密码 16 个全占位、泄漏 0；唯一 WS path 318，其中 C 组 300；正文 SHA-256 `ca8700eb200d3e1ec811ed1608e5942977d9a2b5984142a49982173ce18482a2`。
- 说明：A/B 正文不含 `udp` 参数，因此 UDP 序列化由合成 C 节点补证；导出链路 [proxyentry.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/kernel/proxyentry.go) 的 `udp,omitempty` 行为与预览一致。
- ExportPage UI 渲染的 A+B 内容与 API 预览哈希一致，徽标显示“结构校验通过 · 01:49:07”“占位凭据”；候选区为空态但不影响已有草稿预览。

### 订阅 CRUD

首轮已验证：B 改名成功（1247ms，提示文案正确）；URL 替换为无效测试地址后显式 source-url 校验成功（1250ms）；手动刷新 2120ms 失败并写入 `lastError=检测到代理虚拟 DNS，但无法完成公网目标校验`，节点保持 19；停用后删除 1543ms，全局节点降至 360。

收尾按新指令重新导入 B 复验（导入耗时 2901ms，19 条，Trojan 5 + VLESS 14）：

| 操作 | 耗时 | 结果 |
|---|---:|---|
| 仅改名称为 `QA C5 B renamed` | 586ms | 名称更新、保存提示正确、URL 保持不变、nodeCount 19、全局 379 |
| 停用 | 1247ms | `enabled=false`，nodeCount 19，全局仍 379 |
| 启用 | 1248ms | `enabled=true`，nodeCount 19，全局仍 379 |
| 删除 | 1974ms | 订阅消失，仅剩 A 60 + C 300，全局 360；节点页无 B 分组 |

停用/启用/删除的状态与节点清理均符合预期；A 完整保留。

### 剪贴板（单次尝试，未重试）

在导出页对占位凭据预览点击“复制”一次：按钮可用、页面 `document.hasFocus()=true`，但 UI 返回状态提示 **“剪贴板不可用，请手动选择预览内容复制”**。按指令未做第二次尝试，也未把该结果判为产品缺陷；列为宿主/权限边界。

## 未完成边界

1. **原生剪贴板三态未闭环**：成功、系统权限拒绝、底层失败未在真实宿主全部验证；本轮一次尝试被宿主判定为不可用，产品 catch 提示本身正确。
2. **真实宿主 SSE 断流/A→B→A 未执行**：B 已在删除验收中消耗；本轮不再新建临时订阅或额外检查任务，未把空事件或旧样本当作通过证据。
3. **自建回环订阅 D 导入被拒**：loopback/映射地址受产品安全策略限制，无法用于 UI 导入；已按收尾指令停止继续尝试。
4. Windows 实机、VoiceOver/NVDA、签名/公证等既有发行门禁不在本轮范围。

## 观察项（不定级、不计入 BUG）

- 停用订阅后其节点仍显示且计入全局节点数：当前 UI 同时显示“已停用”和 nodeCount，语义可解释为“停用更新但保留节点”；若无产品文档支撑，建议明确提示。
- 导出页无推荐候选时仍允许草稿预览：与代码注释“候选来自最近检查、草稿选择独立”一致，非缺陷。
- 同分钟不同草稿的预览 `fileName` 相同：实际落盘在 [export.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/export/export.go) 中追加随机后缀，不会互相覆盖；预览名仅为展示值。

## 建议下一批 ZCode 项

1. 增加 A 类订阅的双 UA 内容形态回归（Clash YAML 与通用分享链接），覆盖 `udp/headerType/quicSecurity/serviceName/pcs` 与解析统计口径。
2. 增加真实宿主剪贴板成功/拒绝/失败三态夹具；若确认为 Electron/焦点策略，补充主进程侧处理与测试。
3. 建立可控 loopback 的 SSE 断流→`Last-Event-ID` 重连→A→B→A 用例，验证不串任务、不重复/丢事件。
4. 明确停用订阅的节点展示与计数语义，必要时在 UI 提示“已停用但保留节点”。
5. 导出预览文件名标注为示例名，或同样带随机后缀，避免用户误判同名覆盖。

## 脱敏声明

本轮所有真实订阅地址、token、凭据均未写入报告、证据或日志，统一以 `<redacted>` 表示；隔离 profile、数据库、日志与临时脚本已清理，未复用旧 Cycle 3/4 profile，未触碰用户真实应用进程。
