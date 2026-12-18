# IPCheck QA Cycle 8 监督记录（Codex）

日期：2026-12-17（+08:00）
角色：Codex 统筹、独立复现与验收；ZCode 负责开发修复；妙手 Cycle 8 因模型/宿主生命周期限制未产出最终独立报告。
工作树：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`

## 结论

- **确认并修复 2 个 Hysteria2 P1 配置缺陷**：mihomo 只认 `sni` 而项目输出 `servername`；`hop-interval` 输出 `30s` 字符串而 mihomo 只接受整数秒。两项均由 ZCode 修复，Codex 独立复跑 `go test ./...`（20 个包）通过，完整日志：`build/qa-cycle-8/go-test-full.log`。
- **真实 Hy2 节点仍不可用，但不能归因于本次字段修复**：A 订阅 11 个 Hy2 节点全部带 SNI；本次环境下，独立 mihomo 对 US/HK/SG/SG3 四个地区分别用 `sni` 与 `servername` 对照，全部 5 秒内未建立可用链路。**原因未定**：节点侧、出口服务、宿主网络策略均未被排除；需在可用网络复验。
- **窗口矩阵 28/28 PASS**：`build/native-window-matrix/run-6Snx2n/results.json`。前两次 25/28、10/28 的 CDP 超时是系统 WindowServer/资源饥饿，不是已确认产品回归。
- **LAN 正向链路沿用 Cycle 3 证据**；LAN 关闭态重启与原生剪贴板三态本轮未完成，保留为未闭环证据。
- **发行门禁未完成**：Windows 实机验收、代码签名/公证、VoiceOver/NVDA 真实读屏仍未完成；不得把本轮结论当作正式上线通过。
- **妙手独立只读复核**：有条件同意，可作为内部 QA 记录，不可作为正式上线通过。两条异议已处理并获妙手确认关闭：补存全量 Go 测试日志；把 Hy2 失败因果降格为“原因未定”。

## 快照与指纹

### 修复前（pre-ZCode）

- HEAD：`419b9e9e22853d1b95117324bdb0984d0b9610c9`
- `git status --porcelain=v1` SHA-256：`6b932e618bbe56134fb136fbb0669c19e7ad262bad0f27c784a5b74517b1dba1`
- `git diff --binary` SHA-256：`a0cc14bc7120ca47e88c7d721a84729969d52192e7de8aa2cb2ac605ada0bbab`
- Cycle 7 QA bundle engine：`e1bdec01bc32b0313c068f26d28feb3aba29ab85a6ea289ab898492fcad45b58`
- 主进程：`965c507d63aef99938d5c575fddd339d9b4c708a5bb39f458215aa07d2678d40`
- renderer：`58d1ea36e4221bb88743bf58f949841ae938a1d0d41be13b5ba823f898ecf28f`
- 记录：`build/qa-cycle-8/pre-zcode-snapshot.txt`

### 修复后（post-ZCode）

- HEAD 不变；工作树含既有 WIP 与 ZCode 的 Hysteria2 修复。
- `git status --porcelain=v1` SHA-256：`e24e44c4de899b6fc0b74c7fb49dfd50662406ace02d09d350a070c52120e47b`
- `git diff --binary` SHA-256：`073d1fda9fb4b4cc61fc07854972b1a86bae3c5cb86d4ff864fb195f5b4acf4d`
- 当前隔离 app engine：`e1b82847f864599a5ecfe2743eb833f229749edfb0b785134175f8e915fd2c88`
- 记录：`build/qa-cycle-8/post-zcode-snapshot.txt`（20:51 时 `trackedFiles=49`；此后新增的 Codex/妙手报告使当前 `git status` 项数增加，属于预期变化，不改变该快照是历史时间点证据的定位）。

## 已确认缺陷与修复

### HYS-01 Hysteria2 SNI 字段名不兼容（P1，已修复）

- 修复前 engine 实际生成的配置：`servername: 1`、`sni: 0`。
- mihomo v1.19.14 `adapter/outbound/hysteria2.go` 的 `Hysteria2Option` 只有 `SNI string proxy:"sni,omitempty"`；`servername` 会被 `structure` 解码器静默忽略，SNI 回落到 `server`。
- 旧导出路径 `engine/internal/export/export.go` 对 Hysteria2 输出的是 `sni`，统一生成器属于回归。
- 修复：`proxyEntryYAML` 新增 `SNI yaml:"sni,omitempty"`；Hysteria2 分支写 `entry.SNI`，其他协议继续使用 `servername`。
- 回归测试：`engine/internal/kernel/proxyentry_test.go`、`engine/internal/export/export_runtime_test.go`、`engine/internal/api/api_runtime_e2e_test.go`。

### HYS-02 Hysteria2 `hop-interval` 类型不兼容（P1，已修复）

- mihomo v1.19.14 的 `HopInterval` 是 `int`；项目输出 `hop-interval: 30s` 时，`mihomo -t` 报 `cannot parse 'hop-interval' as int`，整个 proxy 配置失败。
- 当前 A 订阅 11 个 Hy2 节点实测 0 个带 `hop-interval`，所以本批节点未触发该解析失败；但端口跳跃订阅常见该字段，属于确定性配置兼容缺陷。
- 修复：`proxyEntryYAML.HopInterval` 改为 `int`；在 mihomo 生成边界把 `"30s"/"1m"/"1m30s"` 转为整数秒，非整秒返回明确错误；`CheckConfigSyntax` 对 Hysteria2 增加 `hop-interval` 必须为整数、不得出现 `servername`、`sni` 必须为字符串的 fail-closed 断言。
- 回归测试：9 个新增测试覆盖 `sni`、整数 hop、`500ms` 拒绝、`1m/2m/1m30s`、`BuildConfig` 统一生成器及自检拒绝坏配置。

## 真实订阅与节点

- A：下载 24,808 bytes，SHA-256 两次分别为 `2f9c5b7d…` 与 `5e7d2104…`（订阅内容在短时间内变化）。当前可复核导入为 49 源条、45 落库：VLESS 34、Hysteria2 11、4 条 duplicate；Cycle 7/早期轮次还观察到 60/64/79 等不同节点数，均属订阅内容变化，不能把某一轮节点总数当作稳定事实。
- B：下载 7,380 bytes，SHA-256 `f6cbaa06…`；当前导入 19 节点（VLESS 14、Trojan 5），未发现 Hysteria2，因此“B 至少 2 个 Hy2”在本轮不可满足，已记录边界。
- A 的 11 个 Hy2：11 个有 SNI，10 个有 `ports`，0 个有 `hop-interval`。
- 隔离 engine 单节点 run（US01 Hy2）：`status=unknown`，出口 IP 0 个来源（三个端点各约 5 秒网络错误），Google 5 秒网络错误，纯净度 0 来源、unknown；耗时约 28–34 秒。
- mihomo 对照：US01、HK HKT、SG、SG3 四个地区，`sni` 与 `servername` 两种写法全部在 5 秒内未建立可用链路。**原因未定**（节点侧/出口服务/宿主网络策略均未排除），不能单独判为产品 BUG，也不能证明真实 Hy2 已恢复可用。
- 证据：`build/qa-cycle-8/codex-hy2-summary.json`、`codex-hy2-generated.yaml`、`codex-hy2-generated-test.log`、`codex-hy2-matrix.json`、`codex-import-a.json`、`codex-import-b.json`。为避免真实凭据残留，`codex-hy2-generated.yaml`/`codex-hy2-fixed.yaml` 已在保留字段结构的前提下把 server/password/sni 等值脱敏为 `<redacted>`；本轮真实订阅数据库和含凭据的原始配置已删除。

## 验证结果

- `git diff --check`：通过。
- `gofmt -l` 对修改的 Go 文件：无输出。
- `cd engine && go test -count=1 ./internal/kernel ./internal/export ./internal/subscription ./internal/check ./internal/api`：全部通过。
- `cd engine && go test -count=1 ./...`：20 个包全部通过；完整输出 `build/qa-cycle-8/go-test-full.log`。
- 窗口矩阵：`build/native-window-matrix/run-6Snx2n/results.json`，28/28 PASS，appMode `arm64-qa-bundle`，checkout `419b9e9`。
- 未在本轮重跑：前端 `pnpm test`/`pnpm typecheck`/`pnpm lint`、`pnpm build`、`pnpm qa:integration`、`pnpm smoke`、`pnpm budget:frontend`；正式签名/公证/Windows 实机/真实读屏。

## 未闭环边界

1. LAN 关闭态端到端重启复验：Cycle 3 已证明开启 LAN 后本机 LAN IPv4 GET 200；关闭并完整重启后的 loopback/LAN 拒绝证据本轮未完成。
2. 原生剪贴板三态：成功、权限拒绝、底层失败在真实宿主仍未形成完整样本；Cycle 5 的单次尝试因宿主焦点限制被判“剪贴板不可用”，产品 catch 文案本身正确。
3. 真实 Hysteria2 拨号：本次环境下独立 mihomo 也未建立可用链路，原因未定；需要可正常建立 Hy2/UDP 的网络或节点，并结合网络层诊断才能给出产品可用性结论。
4. 发行门禁：Windows 实机、签名/公证、VoiceOver/NVDA 真实读屏；以及完整前端测试与打包链路。

## 需要用户决策

- 是否为下一轮提供可用的 Hy2/UDP 网络环境或更换可用节点，以完成真实链路复验。
- 是否继续把 LAN 关闭态与剪贴板三态作为下一轮阻塞项；还是接受当前证据边界，先推进 Windows/签名/读屏门禁。
- 当前只能标记为内部 QA，不可标记为正式上线通过。
