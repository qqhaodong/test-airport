# IPCheck QA Cycle 10：订阅兼容与 Hysteria2 端口跳跃复验

日期：2026-12-18（+08:00）  
角色：妙手独立只读审查/验收  
工作树：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`（最新 WIP，只读源码/Git）  
授权写入：仅 `build/qa-cycle-10/` 与本报告；未改源码、未 commit/push/reset/checkout/stash/clean；未外传订阅凭据。  
时间盒：20 分钟收口，按用户指令停止扩展测试。

## Verdict

**内部 QA 可继续；不得标记正式上线通过。** 本轮未发现可归因于 IPCheck 产品的 P0/P1 兼容缺陷。US01 端口跳跃 Hy2 在 `https://www.gstatic.com/generate_204` 下经官方 mihomo v1.19.14/v1.19.35 均返回 204；产品生成配置的 US01/HK 真实网络复验也均返回 204；`api.ipify.org` 失败确认为目标站点差异，不作为产品缺陷。A 订阅 12 个 Hy2 中 11 个进入产品，差异由 1 条「连接参数完全相同的重复 Hy2」被合法去重解释，非字段丢失。9 个 Clash profile 最新结果已逐项审计；Andy163 0/39 记为**订阅侧失败/原因未定**，不归因产品。当前 WIP 产品 engine 的 A/B 导入、占位预览、mihomo 语法检查、US/HK 真实连通及 Hy2 产品检查链路（起内核、取出口、Google 204）已验证；US01 purity=restricted、HK purity=unknown 均受纯净度来源证据边界限制，不是 Hy2/UDP/端口跳跃缺陷。DNS 细节与发行门禁未验证。

---

## 1. 工具口径更正与内核级连通证据

### 已验证（内核/官方 mihomo 子进程证据，非产品 engine）

- **HK Hy2（无端口跳跃）**：`build/qa-cycle-10/clash-hy2-control.json`
  - v1.19.14：`curl 200`，1.841 s（目标 `api.ipify.org`）。
  - v1.19.35：`curl 200`，2.239 s。
- **US01 Hy2（带 `ports: 35000-39000`）**：`build/qa-cycle-10/clash-hy2-direct-gstatic.json`
  - v1.19.14：`204`，2.841 s；v1.19.35：`204`，2.383 s（目标 `https://www.gstatic.com/generate_204`）。
  - mihomo 日志出现 `Entering hop loop ...`，随后完成请求。
- **目标站点差异确认**：`build/qa-cycle-10/clash-hy2-api-control.json` 与 `build/clash-hy2-flag-test.json`
  - 同一 US01 节点经 mixed-port 访问 `api.ipify.org` 为 `000`（curl exit 35，`SSL_ERROR_SYSCALL`）；带/不带 `skip-cert-verify` 均为 `000`。
  - 同节点访问 `www.gstatic.com/generate_204` 为 `204`。

**结论**：`api.ipify.org` 的失败是该目标站点的可达性差异，不能推出「端口跳跃 Hy2 不可用」。`clash-hy2-port-hop-matrix.json` / `clash-hy2-port-hop-ip-matrix.json` 在 `api.ipify.org` 下的全 `000` 结果，应随口径更正作废，不得作为产品结论。US01 端口跳跃在对照目标下已打通。

### 已验证（当前 WIP 产品 engine）

- 使用当前 WIP 重新构建的 `build/qa-cycle-10/ipcheck-engine`，在隔离 profile 导入 A/B。摘要 `build/qa-cycle-10/engine-verify-summary.json`：A sourceCount=49（Hy2=12/Vless=37），imported=45（Hy2=11/Vless=34），duplicated=4（行 2/3/4/24），skipped=0，accountingDegraded=false；B sourceCount=19、imported=19、duplicated=0、skipped=0。敏感 import 响应已删除。
- 产品 `/exports/preview` 占位凭据配置：`valid=true`、`credential=placeholder`、proxyCount=2；US01/HK 均 `sniPresent=true`、`servernamePresent=false`、`udpPresent=false`。US01 `port=35000`、`ports=35000-39000`；HK `port=443`、无 `ports`。生成配置通过官方 mihomo `-t`（`engine-generated-mihomo-test.log`）。配置与校验日志见 `engine-generated-hy2.yaml`、`engine-generated-mihomo-test.log`。
- 产品生成的 real-credential 配置在临时 0600 文件中执行网络复验，原始文件已清理，仅保留脱敏副本：US01→gstatic `204` / 3.112 s；HK→gstatic `204` / 2.231 s；preview `valid=true`、`credential=real`。摘要与脱敏配置见 `engine-real-network-summary.json`、`engine-real-us.redacted.yaml`、`engine-real-hk.redacted.yaml`。
- 产品检查链路复验（显式 `IPCHECK_TEST_KERNEL=1` 本地夹具内核）：`build/qa-cycle-10/engine-check-hy2-summary.json`。US01 与 HK Hy2 的 `run(checkItems=purity)` 均完成，无 listener/内核/凭据错误。US01：整体 `restricted`；`exitIp=ok`（1919 ms）、Google 204 `ok`（2021 ms）、purity `restricted`（两个来源出口不一致，详情已脱敏）。HK：整体 `unknown`；`exitIp=ok`（1235 ms）、Google 204 `ok`（496 ms）、purity `unknown`（仅 1 个来源）。这验证了 Hy2 产品检查链路实际启动内核、取得出口并完成 Google 204；restricted/unknown 仅反映纯净度证据不足/不一致，不是 Hy2、UDP 或端口跳跃缺陷。
- 因此产品 engine 的 A/B 导入、占位预览生成、mihomo 语法校验、US/HK 产品生成配置真实连通及 Hy2 产品检查链路均为**已验证**。DNS 字段/解析表现若未在上述证据中单独记录，不外推为已验证；Clash 对照证据仍与产品侧证据分开表述。

---

## 2. 九个 Clash profile 最新延迟审计

统计口径已修复：`build/clash-active-subscription-test.py` 将 `tested` 定义为尝试数（等于 `nodeCount`），另以 `returned` 记录 Clash API 返回的延迟条目数。重新生成的 `build/qa-cycle-10/clash-verge-subscription-summary.json` 显示 9/9 profile 均满足 `tested=nodeCount`；以下表格按该最新 summary 填列。`build/clash-verge-subscription-results.jsonl`（16 条记录）是历史原始记录，仍用于此前逐字段复核，不再作为本次修复后指标的来源。

| profile | group | nodeCount | tested | returned | ok | fail | byType（total/ok/fail） |
| --- | --- | ---: | ---: | ---: | ---: | ---: | --- |
| 赔钱机场 | ♻️自动选择 | 46 | 46 | 40 | 40 | 6 | Hysteria2 12/11/1；Vless 34/29/5 |
| 一元机场 | 自动选择 | 19 | 19 | 16 | 16 | 3 | Trojan 5/4/1；Vless 14/12/2 |
| 八戒 | 自动选择 | 12 | 12 | 12 | 12 | 0 | AnyTLS 3/3/0；Shadowsocks 9/9/0 |
| 魔戒.net | 自动选择 | 19 | 19 | 16 | 16 | 3 | AnyTLS 4/3/1；Hysteria2 3/3/0；Vmess 12/10/2 |
| Andy163 | 自动选择 | 39 | 39 | 1 | 0 | 39 | Vless 39/0/39 |
| 无限订阅 | GLOBAL | 4 | 4 | 6 | 4 | 0 | Hysteria2 1/1/0；Socks5 1/1/0；Trojan 1/1/0；Vless 1/1/0 |
| AnDy Gmail | 自动选择 | 39 | 39 | 39 | 39 | 0 | Vless 39/39/0 |
| CatNet | 自动选择 | 49 | 49 | 48 | 48 | 1 | Shadowsocks 49/48/1 |
| subscribe | 自动选择 | 19 | 19 | 16 | 16 | 3 | Trojan 5/4/1；Vless 14/12/2 |

### 异常项与归因

- **节点/订阅侧失败（非产品兼容问题）**：赔钱机场 6、一元机场 3、魔戒.net 3、CatNet 1、subscribe 3，均为具体协议节点的延迟失败；Clash Verge 为第三方客户端，其延迟结果不能作为 IPCheck 产品缺陷证据。跨轮波动明显（如赔钱机场 Hy2 第一轮 12/12、第二轮 11/12；八戒 10/12→12/12；魔戒 13/16→16/16），符合节点/网络波动特征。
- **Andy163 单独核查**：39 个纯 Vless 节点，`tested=39`、`returned=1`、`ok=0`、`fail=39`。QA 口径已区分尝试数与 Clash API 返回条目数；当前仍是**订阅侧失败/原因未定**（可能为订阅节点整体不可达或 API 仅返回一条结果），**不归因于产品**；与 Hy2/UDP 透传无关。
- **无限订阅计数口径**：修复后 `nodeCount=4`、`tested=4`、`returned=6`、`ok=4`、`fail=0`。原 `tested>nodeCount` 异常已由 QA 脚本修复并归一；多出的 2 条属于 Clash API 返回条目计数，**非产品缺陷，可关闭**。
- **产品兼容信号**：本轮唯一直接相关信号是 Hy2 识别与参数映射。A 订阅 12 个 Hy2 全部被 Clash 识别；US01 端口跳跃在内核级对照目标下可用。未见可归因产品的兼容缺陷。

---

## 3. A/B 订阅导入解析复验

### 已验证（复用 Cycle 8 同源导入结果 + 本轮本地源脱敏复核）

数据来源：Cycle 8 的导入与本地源快照在脱敏行级复核后已清理（避免继续保留含真实订阅凭据的原始文件）；可复核的计数保留在本报告与 `build/qa-cycle-10/engine-verify-summary.json`。脱敏脚本 `build/qa-cycle-10/analyze-local-source.py` 仅输出 scheme、行号与规范化 URI 的 SHA-256 前缀，不输出地址/端口/密码。

| 项目 | A | B |
| --- | --- | --- |
| sourceKinds | hysteria2=12, vless=37（49） | trojan=5, vless=14（19） |
| parsedKinds | hysteria2=11, vless=34（45） | trojan=5, vless=14（19） |
| imported / duplicated / skipped | 45 / 4 / 0 | 19 / 0 / 0 |
| storedDuplicates / accountingDegraded | 0 / false | 0 / false |
| issues | 4 条 `duplicate`，行号 2、3、4、24 | 0 |
| 账目恒等 | 45+4+0=49，封闭 | 19+0+0=19，封闭 |

**12→11 的根因（已定位）**：本地源 A 共 49 条，其中 Hy2 12 条、Vless 37 条。脱敏重复组分析显示两组规范化重复：

- Vless：行 1、2、3、4 为一组，规范化 URI SHA-256 前缀 `b9a9923c2639`；
- Hysteria2：行 23、24 为一组，规范化 URI SHA-256 前缀 `d2c5ee290510`。

产品 `issues` 行号恰为 2、3、4、24（各重复组的非首行），协议分别为 Vless/Vless/Vless/Hysteria2。第 24 行 Hy2 与第 23 行**除展示名外连接参数完全一致**，命中 `engine/internal/subscription/parser.go:169-174` 与 `runtime.go:185/256` 的「重复优先」去重规则。因此：

- **A 的 12 个 Hy2 中 11 个进入产品是正确去重，不是字段丢失**；
- 旧快照 11 与 Clash 当前 12 的差异，是订阅源含 1 条重复 Hy2，Clash 按名称计为两个节点；
- 若两条 Hy2 仅名称不同但连接参数相同，去重合理；如后续出现「参数不同却被判重」，才构成产品缺陷，本轮证据不支持该情形。

**复验闭环**：Cycle 8 既有结果与本轮当前 WIP engine 隔离导入汇总 `build/qa-cycle-10/engine-verify-summary.json` 一致；本轮产品侧导入计数、重复行号及协议分布已再次验证。敏感 import 响应已删除，仅保留汇总。B 无重复、无错误/拒绝条目。

---

## 4. 当前 WIP 的 Hysteria2 UDP 语义：只读审查

审查对象（当前 WIP，只读）：`engine/internal/nodeconfig/runtime.go`、`engine/internal/subscription/clash_runtime.go`、`engine/internal/kernel/proxyentry.go`、`engine/internal/kernel/proxyentry_test.go`。

**当前实现（已核对）**：
1. `nodeconfig.Hysteria2Options` 不含 UDP 字段，仅保留密码、端口集合、hop-interval、混淆与带宽参数（`nodeconfig/runtime.go:127-139`）。Hysteria2 的 UDP 不进入规范运行模型，也不会进入 `RuntimeConfig.Identity`。
2. `clashHysteria2Config` 不解析、不保存 `udp`；`"udp"` 仅留在 known-field allowlist，注释说明 mihomo Hysteria2 的 UDP 被忽略且始终启用，不纳入运行语义/Identity（`clash_runtime.go:476-507`）。
3. `proxyFieldsFrom` 的 Hysteria2 分支不赋值、不输出 `udp`，注释说明原因（`proxyentry.go:327-359`，重点 :331-338）。其他协议的 UDP 处理保持独立，不受本结论影响。
4. `TestProxyEntryHysteria2Fields` 明确断言生成配置不得出现 `udp`（`proxyentry_test.go:144-197`，断言 :194-196）。

**审查结论**：UDP 伪语义已回退，仅保留已知字段白名单；与「mihomo Hysteria2 UDP ignored, always enabled」的口径一致，不把无效配置位纳入 Identity 或输出配置。当前源码与产品生成配置均确认 `udp` 不进入运行语义且不输出，未发现产品缺陷。

**其他 Hysteria2 字段审查**：当前 `proxyentry.go` 仍将 SNI 映射到 `sni`（:337-338）、端口集合映射到 `ports`（:342-344）、hop-interval 转换为整数秒（:345-352），并保留 fingerprint/skip-cert-verify。语法检查拒绝 `servername` 与字符串 hop-interval（:437-453）。旧文件 `build/qa-cycle-8/codex-hy2-generated.yaml` 仍含 `servername`，与当前源码口径冲突；它是旧路径样本，不能代表当前 WIP 生成行为，建议标注以免误用（非当前源码缺陷）。

---

## 5. P0–P3

| 等级 | 数量 | 内容 |
| --- | ---: | --- |
| P0 | 0 | 本轮抽查未发现数据破坏、凭据外泄或发布阻断。 |
| P1 | 0 | 未发现可归因产品的兼容缺陷；Hy2 产品检查链路通过（起内核、取出口、Google 204）；US01 端口跳跃在 gstatic 下 204，`api.ipify` 失败为站点差异。 |
| P2 | 1 | Andy163 `tested=39`、`returned=1`、`ok=0`、`fail=39`：**订阅侧失败/原因未定**，需订阅方/环境排查；不归因产品。 |
| P3 | 0 | Hy2 产品检查链路通过；US01 purity=`restricted`、HK purity=`unknown` 仅为纯净度证据边界（出口来源不一致/仅单来源），**不是 Hy2/UDP/端口跳跃缺陷**。Hysteria2 UDP 伪语义已回退，仅保留 known-field allowlist；产品生成配置确认不输出 `udp`，未发现产品缺陷。 |
| P3 | 0 | 无新增 P3 产品风险；无限订阅旧 `tested>nodeCount` 统计异常已由 QA 脚本修复并归一（`tested=4`、`returned=6`、`ok=4`），**非产品缺陷，可关闭**。 |
| P3 | 1 | `build/qa-cycle-8/codex-hy2-generated.yaml` 使用旧 `servername` 口径，易误导，建议标注。 |
| P3 | 1 | 延迟测试单目标 `api.ipify.org` 易误判，建议固定 gstatic/ipify/ifconfig 多目标。 |

---

## 6. 已完成 / 未完成

**已完成（本轮）**
- 9 个 profile 最新结果逐项审计；QA 统计脚本已修复 `tested=nodeCount` 并新增 `returned`，最新 summary 9/9 均满足该口径。
- 当前 WIP 产品 engine 隔离导入 A/B、生成占位预览并通过官方 mihomo `-t`；产品生成的 US01/HK real-credential 脱敏配置对 gstatic 均返回 204。
- A/B 导入计数、协议分布、错误/拒绝条目复核；A 的 12→11 Hy2 根因定位到行 23/24 重复组及规范化 SHA 前缀。
- US/HK Hy2 内核级证据核实：HK 200；US01 端口跳跃 gstatic 204（两版本），`api.ipify` 差异确认。
- 当前 WIP Hysteria2 字段映射及 UDP 伪语义回退只读审查：UDP 仅保留 known-field allowlist，不进入运行语义/Identity、不输出配置；未发现产品缺陷。
- 产品 engine 在显式 `IPCHECK_TEST_KERNEL=1` 本地夹具内核下对 US01/HK Hy2 执行 `run(checkItems=purity)`：两者均完成，无 listener/内核/凭据错误；均取得出口并完成 Google 204。US01 purity=`restricted`（双来源出口不一致），HK purity=`unknown`（单来源）；属数据边界，不是 Hy2/UDP/端口跳跃缺陷。摘要：`build/qa-cycle-10/engine-check-hy2-summary.json`。
- 隔离 engine 可用性确认（healthz/meta `readonly=false`），本轮自建进程已停止，端口 19091/19092/19093 均已关闭。

**未完成 / 未验证**
- 产品生成配置的 DNS 字段/解析表现未由本轮新增材料单独证明，不外推为已验证。
- Andy163 失败根因——原因未定。
- 发行门禁（Windows 实机、签名/公证、真实读屏、全量测试/打包）仍不在本轮范围。

## 7. 内部 QA 结论

**可以继续内部 QA**：产品 engine 的 A/B 导入、占位预览、mihomo 语法检查、US/HK 真实连通及 Hy2 检查链路（起内核、取出口、Google 204）已验证。US01 purity=`restricted`、HK purity=`unknown` 是纯净度来源证据边界，不是 Hy2/UDP/端口跳跃缺陷。QA 统计脚本已将 `tested` 归一为尝试数（`nodeCount`）并新增 `returned`；无限订阅口径修复关闭。仍需固定多目标测试口径，并澄清 Andy163 失败根因。DNS 细节及正式发行门禁仍未闭环。不得据此宣称正式上线获准。

## 8. 证据与指纹

- `build/clash-active-subscription-test.py`（QA 统计口径：`tested=nodeCount` 表示尝试数，`returned` 表示 Clash API 返回延迟条目数）；`build/qa-cycle-10/clash-verge-subscription-summary.json`（修复后汇总，9/9 `tested=nodeCount`；无限订阅 4/6/4、Andy163 39/1/0，依次为 tested/returned/ok；其他 profile 的 `returned` 数值以该 summary 为准）；`build/clash-verge-subscription-results.jsonl`（16 条历史原始记录，用于此前逐字段复核）。
- Clash/mihomo 对照：`build/qa-cycle-10/clash-hy2-control.json`（HK 200）；`clash-hy2-direct-gstatic.json`（US01 204）；`clash-hy2-api-control.json`、`build/clash-hy2-flag-test.json`（ipify 差异）。
- Cycle 8 导入与本地源脱敏复核：原始 import/源快照已清理；计数见本报告与 `build/qa-cycle-10/engine-verify-summary.json`，脱敏分析脚本保留在 `build/qa-cycle-10/analyze-local-source.py`。
- Cycle 8 隔离 engine：`build/qa-cycle-8/app/Contents/Resources/engine/ipcheck-engine` SHA-256 `e1b82847f864599a5ecfe2743eb833f229749edfb0b785134175f8e915fd2c88`；启动日志 `build/qa-cycle-10/engine-c10.log`（pid 1593，已退出）。
- **本轮补充的当前 WIP 产品 engine 证据**：
  - 导入汇总：`build/qa-cycle-10/engine-verify-summary.json`（敏感 import 响应已删除）。
  - 占位预览配置及 mihomo 语法检查：`build/qa-cycle-10/engine-generated-hy2.yaml`、`build/qa-cycle-10/engine-generated-mihomo-test.log`。
  - 产品生成配置真实网络结果及脱敏 YAML：`build/qa-cycle-10/engine-real-network-summary.json`、`build/qa-cycle-10/engine-real-us.redacted.yaml`、`build/qa-cycle-10/engine-real-hk.redacted.yaml`。
  - Hy2 产品 `run(checkItems=purity)` 检查摘要（原始 IP 已脱敏；使用显式 `IPCHECK_TEST_KERNEL=1` 本地夹具内核）：`build/qa-cycle-10/engine-check-hy2-summary.json`。
- 报告不记录 token、订阅 URL、服务器地址、UUID/密码或完整节点清单。

## 9. 清理声明

此前用于 healthz/meta 检查和产品复验的 engine 实例均已终止，19091–19095 端口均已关闭；本轮隔离数据目录（含数据库中的真实订阅凭据）已删除。证据用到的敏感 real-credential 配置与 import 响应文件已清理，仅保留脱敏摘要/副本；报告不记录 token、订阅 URL、服务器地址、UUID/密码。未触碰他人进程/端口，未修改源码或提交；报告结论仅覆盖所列证据，不替代发行门禁。

## 10. 本轮补充证据路径

- `build/qa-cycle-10/engine-verify-summary.json`
- `build/qa-cycle-10/engine-generated-hy2.yaml`
- `build/qa-cycle-10/engine-generated-mihomo-test.log`
- `build/qa-cycle-10/engine-real-network-summary.json`
- `build/qa-cycle-10/engine-real-us.redacted.yaml`
- `build/qa-cycle-10/engine-real-hk.redacted.yaml`
- `build/qa-cycle-10/engine-check-hy2-summary.json`
