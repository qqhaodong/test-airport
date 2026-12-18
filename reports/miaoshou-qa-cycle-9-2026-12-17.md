# IPCheck QA Cycle 9：LAN 关闭态与原生剪贴板三态

日期：2026-12-17  
角色：妙手独立只读复核/验收  
范围：仅 LAN 关闭态与原生剪贴板三态；本次为对 Codex 已执行证据的只读复核。未修改源码、未暂存/提交；只更新本报告。未执行命令、未启动 app/engine/fixture、未重跑产品测试。复核证据来自 `reports/codex-qa-cycle-9-supervision-2026-12-17.md` 与 `build/qa-cycle-9/` 下两个 JSON 及其脚本。

## Verdict

**可作为内部 QA 的限定证据；不能标记为正式上线通过。**Codex 监督记录、本轮 JSON、复跑日志及 fixture 源码支持 LAN 关闭重启/监听边界与 packaged Electron 原生剪贴板三态的行为结论；P3 fixture 缺口已修复并复跑关闭。LAN 脚本通过直接启动/停止 packaged bundle 内 engine 做重启，不是 app supervisor 管理路径，偏离用户指定的执行边界；剪贴板脚本则明确使用 packaged app + external fixture。证据内容可支持内部 QA，但 LAN 生命周期的 supervisor 覆盖仍需补齐后，才算严格符合原定执行约束。当前妙手仅做只读复核，未自行重现。

### P0-P3 摘要

| 等级 | 数量 | 结论 |
| --- | ---: | --- |
| P0 | 0 | 本轮证据未显示 P0；不构成全仓结论。 |
| P1 | 0 | LAN 关闭后 loopback 成功、LAN 连接拒绝；剪贴板成功及两种失败反馈均有证据。未发现本轮可判定 P1 产品缺陷。 |
| P2 | 1 | LAN 证据脚本直接管理 engine 进程而非 packaged app supervisor；功能结果有证据，但 supervisor 生命周期覆盖不成立，严格按原约束仍需补证。 |
| P3 | 0（已关闭） | 原合成 preview 缺 `credential`/`fileName`/`dataUpdatedAt` 导致 UI 误标“真实凭据”的 fixture 数据缺口已修复并复跑关闭；不再是未闭环项。Cycle 3 旧关闭态空标签文件仍不作为本轮证据。 |

## 快照与产物身份

- 工作树：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`
- HEAD：`419b9e9e22853d1b95117324bdb0984d0b9610c9`
- 当前 `git status --porcelain=v1` SHA-256：`56221c41f375ebdfefe04f6df589d42df506cea3a69e9acbd83060f4cf6d1781`
- 当前 `git diff --binary` SHA-256：`073d1fda9fb4b4cc61fc07854972b1a86bae3c5cb86d4ff864fb195f5b4acf4d`，与 Cycle 8 post-ZCode 记录的 diff 指纹相同；status 指纹不同，故不声称完整工作树快照相同。
- Cycle 8 隔离 packaged engine：`build/qa-cycle-8/app/Contents/Resources/engine/ipcheck-engine` SHA-256 `e1b82847f864599a5ecfe2743eb833f229749edfb0b785134175f8e915fd2c88`，与 Cycle 8 报告记录一致。
- 同包主进程 bundle SHA-256：`965c507d63aef99938d5c575fddd339d9b4c708a5bb39f458215aa07d2678d40`，preload SHA-256：`1d24e517faff4b5fa6eece65568487f2b20471a4291324abd0782e6b78786539`。Cycle 8 记录的主进程哈希匹配；renderer 资源本轮未被启动或用于本轮行为验收。
- 进程盘点未发现命令行包含 IPCheck、`ipcheck-engine`、native-window-matrix fixture 或 qa-cycle-8 的活动进程。未结束任何既有进程。

## LAN：关闭态保存、重启与监听边界

**复现/目标步骤**：LAN 开启并保存，启动分发服务；关闭 LAN 并保存，完整退出 engine 后以同一数据目录重启，再启动分发服务；分别验证 LAN 与 loopback 连通性。

**证据**：`build/qa-cycle-9/lan-close-state.sh`、`build/qa-cycle-9/lan-close-state.json`、监督记录。JSON 显示开启态 `lanAccessSaved=true`、`lanAccessApplied=false`、`listenScope=lan`、端口 18080、LAN GET 200；`lanAccessApplied=false` 是读取设置时分发服务尚未运行的状态。关闭并重启后 `lanAccessSaved=false`、`listenScope=loopback`、端口 18081、loopback GET 200、LAN GET 000、connect exit 7。Supervisor 记录解释关闭态端口 18081 是端口占用后的顺延，测试使用服务返回的实际 URL/端口。

**同意**：状态字段与连通结果相互支持 LAN 关闭偏好经重启保存、服务回落 loopback，LAN IPv4 连接被拒。开/关状态均有 HTTP/连接结果；LAN 关闭态行为可作为内部 QA 通过证据。

**异议/边界**：脚本第 22-24 行和 34-39 行直接启动、kill、wait packaged bundle 中的 engine 可执行文件；不是 packaged app supervisor 托管/退出，因此对“不要再独立启动 engine”的严格要求不合规。证据证明 engine 同一数据目录跨进程重启的后端持久化和监听行为，不证明 app supervisor 管理的完整生命周期。JSON 没有 UI 文案或 sidecar 路径字段；监督记录明确 UI 文案沿用 Cycle 3 正向证据而未重拍。因此这些 UI/lifecycle 字段不计入本轮实测。

**最小补证**：若验收口径要求 app supervisor，应另以 supervisor 管理的 packaged app 生命周期补跑同一状态切换；不需要据当前结果先改源码。若仅验收 engine 重启行为，现有结果足以支持内部 QA。

**状态**：LAN 功能行为 **PASS（限定为 engine 重启和网络边界）**；严格 supervisor 生命周期 **NEEDS HUMAN**。

## 剪贴板：原生三态

**复现/目标步骤**：packaged Electron + `scripts/evidence/fixtures/native-window-matrix-engine.py` 合成 fixture，无真实订阅凭据；CDP 授予剪贴板权限并将页面置前，进入配置导出页，确认预览非空，分别真实点击成功态及注入拒绝/底层失败态的复制按钮；成功后由主进程 clipboard API 回读并与预览 SHA-256 比对，恢复先前剪贴板。

**证据**：`build/qa-cycle-9/clipboard-check.mjs`、修复后的 `scripts/evidence/fixtures/a7-fake-engine.py`（及继承链）、`build/qa-cycle-9/clipboard-evidence.json`、`build/qa-cycle-9/clipboard-rerun.log`、监督记录。

**实际与结论**：成功态 `document.hasFocus=true`，页面包含“配置全文已复制到剪贴板”，主进程 `clipboard.readText()` 与预览相同，两个 SHA-256 均为 `c80702ba319a434f5bd5211397df99e3066c8403c539a8f1add1ab6273283271`。拒绝态注入 `NotAllowedError`，底层失败注入 `Error('QA clipboard failure')`；两者页面反馈均精确包含“剪贴板不可用，请手动选择预览内容复制”，且 `noSuccessLeak=true`。监督记录报告无未捕获异常；JSON 未记录 console 事件或每次的 `document.hasFocus`、Promise 结果，因此这两项不视作 JSON 独立证明。脚本在成功态回读后恢复先前系统剪贴板内容。

**同意**：上述 packaged Electron 原生剪贴板成功回读和两种错误反馈构成三态内部 QA 通过证据；不以 renderer 单元测试替代。

**fixture 修复与关闭**：`/api/v1/exports/preview` 原缺 `credential`/`fileName`/`dataUpdatedAt`，导致占位预览被标成“真实凭据”，是 fixture 数据缺口而非产品缺陷。现 `a7-fake-engine.py` 已补 `credential='placeholder'`、`fileName`、`dataUpdatedAt`；调用链 `native-window-matrix-engine.py → ui-review-engine.py → a7-fake-engine.py` 已确认继承到复跑所用夹具。复跑后 `clipboard-evidence.json` 的三段反馈均显示“占位凭据”，成功/拒绝/底层失败结果不变：成功态 SHA-256 仍一致、两种失败态文案与 `noSuccessLeak=true` 保持。**P3 已修复/关闭**；仍只证明合成 fixture 下的原生剪贴板三态，不证明真实订阅凭据复制。

**状态**：三态行为 **PASS（packaged Electron + 合成 fixture，修复后复跑）**；真实订阅凭据链路未测试。复跑退出码为 0 属 Codex 监督记录声明；`clipboard-rerun.log` 内容为复跑 JSON，本身不含退出码字段，故该项按监督记录采信，不视为日志独立证明。

## P0-P3、内部 QA 与范围声明

**P0：0。**本轮提供的有限证据未显示 P0，不代表全仓安全审计。  
**P1：0。**LAN 关闭后的 engine 重启监听边界和剪贴板三态均有支持性运行证据；真实 Hy2 链路仍未闭环，属于更广交付范围的未完成项，不是本轮两项验收失败。  
**P2：1。**LAN 脚本直接管理 engine 进程，未覆盖用户要求的 packaged app supervisor 生命周期。行为结果可用于内部 QA，但若内部验收也要求 supervisor 路径，则此部分需补证。  
**P3：0（原 1 项已关闭）。**fixture 缺 `credential`/`fileName`/`dataUpdatedAt` 导致的“真实凭据”误标已修复并复跑，证据显示“占位凭据”且三态仍通过；不再是未闭环项。Cycle 3 旧关闭态空标签文件仍不具备独立证据价值，但现有 Cycle 9 JSON 已补上关键网络字段。

**内部 QA 结论**：可作为内部 QA 的限定通过证据：LAN 的 engine 重启持久化及监听边界 PASS；剪贴板 packaged Electron 三态 PASS。不得据此宣称 supervisor 管理生命周期通过、真实凭据复制通过或正式上线通过。监督记录列出的真实 Hysteria2、Windows 实机、签名/公证、真实读屏及完整测试/打包链路仍在本报告范围之外。

本轮仅读取指定报告、JSON 与脚本并更新本报告；未执行命令、测试、构建、lint 或浏览器自动化，未启动 app/engine，未改源码或提交。此前记录的 Git/产物指纹来自首次审查时点，本次没有重新执行命令核对，因此不将其宣称为更新时点快照。
