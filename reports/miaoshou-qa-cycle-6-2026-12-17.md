# IPCheck QA Cycle 6：真实节点检查验收

日期：2026-12-17（+08:00）
执行角色：独立督责审查者（只读源码/Git；真实 Electron + 托管 Go 引擎验收）
工作树：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`

## 结论（verdict）

- **本轮以真实 Electron + 托管引擎完成 5 个真实节点、2 个串行 run 的检查，run 数 2/2、节点数 5/6，符合上限。**
- 但 **5 个节点全部 `unknown`，出口 IP 0/5 获取**：在当前系统网络（Clash TUN + Fake-IP）下，检查引擎的代理隧道未能取得可用出口，纯净度统一报「主出口接口未取到 IP：网络错误」。**这是环境边界导致的“无法判定”，不是可复现的产品回归**，因此本轮**不能给出产品 PASS**，也不把该环境结果计为产品 BUG。
- 订阅 A/B 的 URL 导入同样受该环境限制失败（引擎阶段 A 的 Fake-IP 守卫 + 固定 DoH 校验在本机不可达），随后**改用产品已支持的「粘贴内容」导入**完成了解析核对：A 60 节点 / 0 unsupported，B 19 节点，均与预期一致。
- **P0 0、P1 0、P2 0、P3 1（观察项，非 BUG）**。详见下文分级。

## 环境与宿主（先决事实）

1. **QA 包 sidecar 陈旧 → 已重建。**既有 QA 包 `build/qa/IPCheck-qa-darwin-arm64.app` 复制到隔离根 `build/qa-cycle-6/app/` 后（ditto 压平一层，engine 实际位于 `app/Contents/Resources/engine/ipcheck-engine`），其 sidecar SHA-256 为 `9e528a9d…f50`（12,491,170 bytes），是修复前旧构建。已用当前 WIP 源码在隔离 bundle 内重建：`cd engine && go build -trimpath -o <隔离 bundle>/Contents/Resources/engine/ipcheck-engine ./cmd/ipcheck-engine`（go1.26.2 darwin/arm64，exit 0），新 SHA-256 `12964b2e…b233`（18,375,474 bytes）。
2. 完整退出旧隔离 Electron 与其 sidecar（PID 67903/67908）后，沿用同一 app 与全新 profile `build/qa-cycle-6/profile-v2` 重启（PID 74085/74094），运行中 sidecar 经 `lsof` 显示打开同一路径、大小 18,375,474，磁盘复算哈希一致。**Cycle 6 结果全部来自新 engine；旧 QA 包导入的 A（64/11 unsupported/24 dup/29 skip）仅作对照，不计入本轮。**
3. 首检向导已「暂缓，稍后再说」。导入对话框实测默认态：请求配置默认「Clash 兼容」；「更新后自动检查」默认开启（`aria-checked=true`、class `is-on`）。本轮所有提交前均断言该开关关闭（`aria=false`、class `app-switch`），未产生计划外流量。

## 订阅导入（URL 受限 → 粘贴内容）

- **URL 导入在本机不可行（环境事实，非产品 BUG）**：本机默认 DNS 与 `dig @8.8.8.8/@223.5.5.5` 对订阅主机均返回 198.18.0.0/15 段 `<fake-ip>`；引擎阶段 A 命中 fake-ip 后要求独立 DoH 校验，而两个固定端点（`https://8.8.8.8/resolve`、`https://1.1.1.1/dns-query`）在本机 TLS 均 `UNEXPECTED_EOF_WHILE_READING` 不可达。system/direct 两种网络模式各试 1 次均失败，UI 原文为「检测到代理的虚拟 DNS 地址（Fake-IP）……本次校验没有通过，因此没有下载」「失败时弹窗保持打开，本次没有创建订阅」。只读源码核对：`netguard.go` 将 198.18.0.0/15 判为 fake-ip，`doh.go` 使用固定端点且 `Proxy: nil`，`download.go` 命中即 `CodeDNSVerifyFailed` 不放行拨号——行为与设计一致，且旧包因无该校验反而能下载，构成对照。
- **改用「粘贴内容」导入**：隔离 shell 用 curl 将 A/B 拉到 `/tmp`（0600、不打印内容）均 HTTP 200（A 33,568 B；B 7,380 B，base64 解码后 64/19 行分享链接）；临时文件收尾即删。导入对话框选「粘贴内容」页签分别提交，来源标记 `paste`。

| 订阅 | 源条数 | 导入 | 重复 | 跳过 | unsupported | API 核对 |
|---|---|---|---|---|---|---|
| A（Cycle6-A-paste） | 64 | 60 | 4 | 0 | **0** | nodeCount=60、kind=paste、autoCheck=false、urlPresent=false |
| B（Cycle6-B-paste） | 19 | 19 | 0 | 0 | 0 | nodeCount=19 |

A 的 4 条「解析问题」均为 duplicate（与本次内容前部重复）。**新 engine 相对旧包的关键差异得到验证：unsupported 由 11 归零、不再出现 29 条「跳过不支持项」。**

## 真实节点检查（Run A → Run B，串行）

范围均为「手动选择」（`select=manual`），勾选经脚本复核等于目标集合（Run B 另以 `scopeMatch=true` 断言 run 的 `nodeIds` 精确匹配）。

### Run A：`run_1797496667284601000_1`

- 创建 16:37:47.284，结束 16:38:42.170（54.9s），status=done，completed 3/3。
- 节点：🇸🇬新加坡02-0.1倍（VLESS，50.4s）、🇯🇵AWS日本01（VLESS，46.9s）、🇺🇸美国01-0.1倍（Hysteria2，54.9s）。

| 节点 | 协议/地区 | 状态 | 出口 IP | Google | 纯净度 | 失败文案摘要 |
|---|---|---|---|---|---|---|
| 🇸🇬新加坡02-0.1倍 | VLESS / SG | unknown | 未获取（`<redacted>` 空值） | 网络错误（5002ms，另见 204 证据不足） | 未知 | 「主出口接口未取到 IP：网络错误」 |
| 🇯🇵AWS日本01 | VLESS / JP | unknown | 未获取 | 网络错误 | 未知 | 同上；AI 项有 401/403 响应但证据不足 |
| 🇺🇸美国01-0.1倍 | Hysteria2 / US | unknown | 未获取 | 网络错误 | 未知 | 全部子项 ~5s 超时网络错误 |

### Run B：`run_1797497402010071000_7`

- 创建 16:50:02.010，结束约 16:50:42（40.1s），status=done，completed 2/2。
- 节点：🇭🇰香港 01（VLESS，33.4s）、🇺🇸美国 01（Trojan，40.1s）。

| 节点 | 协议/地区 | 状态 | 出口 IP | Google | 纯净度 | 失败文案摘要 |
|---|---|---|---|---|---|---|
| 🇭🇰香港 01 \| 高级专线 | VLESS / HK | unknown | 未获取 | 网络错误（5002ms） | 未知 | 「主出口接口未取到 IP：网络错误」 |
| 🇺🇸美国 01 \| 专线 | Trojan / US | unknown | 未获取 | 网络错误（5002ms） | 未知 | 同上 |

**出口 IP 国家**：0/5 获取，故无可报告的国家归属。评分变化：所有节点 status/purity=unknown，无通过门槛的可计算评分。单节点重试：未触发（每个节点仅执行 1 次）。

## SSE 与任务切换观察

- Run A 事件流（接入晚于创建 ~11s）：`started(id=2) → progress(3) → progress(4) → progress(5) → finished(6)`，共 5 块；**未见 id=1**——缺省订阅只发订阅后的新事件，已发出事件不回放。
- Run B 事件流：接入时该 run 剩余事件已发完，流随即 EOF（0 块）；Run A 完成后再订阅 A 亦为 0 块——**已结束的 run 不产生事件流**。
- UI 切换：点击运行历史「查看报告」查看 Run A（同页展开、路由不变），CDP Network 监听**未发现任何 event-stream 请求**——历史报告查看不建立 SSE。事件流只在运行中的任务视图消费。
- 观察结论：SSE 按 run id 隔离、无跨任务串扰迹象；增量续传依赖客户端带 `from`（本轮未做断线重连复现，列为证据缺口）。

## 推荐 / 导出抽查

- `/api/v1/recommendations`：count=0（hasRun/report 字段存在，无候选）。
- `/api/v1/exports/draft`：nodeIds=0、draft=null。
- `/api/v1/nodes/latest-results`：count=0。
- 与「5 节点全部 unknown、无通过项」一致，未发现异常候选。

## 问题分级

- **P0/P1/P2：0。**未形成可复现产品 BUG 样本。
- **P3（观察项，非 BUG）**：
  1. 已结束 run 的 `/api/v1/runs/{id}/events` 立即 EOF、缺省 `from` 不回放已发事件（Run A 丢失 id=1）。若产品期望“断线重连续传”，需前端显式携带 `from`；建议在文档/契约中明确该语义，避免实现方误解。
  2. 粘贴内容导入的订阅在 API 中 `requestProfile=clash`，但「粘贴内容」页签下并无请求配置选项（该字段对粘贴内容不起作用）。属默认值语义/一致性观察，不影响解析结果，建议下一批确认是否应置空或标注不适用。

## 证据与清理

- 隔离证据：`build/qa-cycle-6/evidence/`（`nodes.md` 节点清单、`run-A-result.json`/`run-B-result.json` 脱敏结果、`sse-A.log`/`sse-B.log`/`sse-A-afterB.log`、`control.mjs` 自动化脚本、`run-log.md` 执行日志）。隔离根被 `.gitignore` 忽略。
- Git：未修改 tracked 源码与历史；唯一新增/更新的仓库文件为本报告。审前既有 WIP 与未跟踪文件未触碰（以 `git status` 前后对比为准）。
- 进程：本轮自建 IPCheck/sidecar 与辅助监听脚本收尾时终止；未触碰系统 Clash Verge 进程。`/tmp` 订阅临时文件删除。
- 脱敏：订阅地址、token、完整出口 IP 与凭据一律 `<redacted>`；出口 IP 本轮全部未获取，无完整值可泄。

## 下一批 ZCode 建议

1. **契约明确化**：为 `GET /api/v1/runs/{id}/events` 补充 `from` 语义说明（从指定序号回放/仅新事件），并让前端在重连时携带最后序号；补齐“断线重连不丢事件”的测试。
2. **粘贴订阅字段语义**：确认 `requestProfile/networkMode` 对 kind=paste 的取值口径（建议置空或明确“不适用”），避免界面/API 出现误导性默认值。
3. **真实节点复验前提**：需在可正常建立代理隧道的网络环境（或授权临时调整系统代理）重跑本批 5 节点，才能对 AI/流媒体/纯净度与延迟给出产品判定；本报告的环境结论不可外推为产品 PASS。
