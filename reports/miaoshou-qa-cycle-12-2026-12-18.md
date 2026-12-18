# QA Cycle 12：冻结 WIP 高风险回归审计

**日期：** 2026-12-18  
**Verdict：REVISE（存在已确认的真实凭据历史查看暴露面；Electron 端到端证据未完成）  
**审计模式：** 只读源码/Git；新增文件仅本报告及 `build/qa-cycle-12/` 内测试日志。未修改源码，未执行 commit/push/reset/checkout/stash/clean，未使用真实订阅或凭据，未启动 fd5 或 launchd 常驻服务。

## 范围与快照

- Git HEAD：`419b9e9e22853d1b95117324bdb0984d0b9610c9`
- 工作树已有大量 WIP 修改、未跟踪文件及一个已有删除项 `frontend/src/components/subscription-edit-fix.test.tsx`；全部保持原样。工作树状态不是干净快照，结论只针对本次读取到的文件内容，不外推为提交态/发布态结论。
- 用户提供的 Cycle 11 既有打包、窗口矩阵、全量 Go/前端测试结果不重复验收，也不视为本轮新执行证据。
- 当前可见的 `/tmp/ipcheck-qa-c11-smoke/build/qa/installed/IPCheck-qa-darwin-arm64.app` 包体不属于本轮产物。未取得其与当前 WIP 源码的一致性指纹，故不以其作为 Cycle 12 最终 Electron 被测对象。

## 本轮复验

| 命令/范围 | 实际 | 证据 |
|---|---|---|
| `go test ./internal/kernel ./internal/api ./internal/check ./internal/export ./cmd/ipcheck-engine -count=1`（cwd=`engine`） | PASS，5 个包全部通过 | [go-targeted.log](../build/qa-cycle-12/go-targeted.log) |
| `go test ./internal/api -run 'Test.*(Refresh\|Subscription\|Import\|Duplicate\|Empty\|Parse)' -count=1`（cwd=`engine`） | PASS | [subscription-targeted.log](../build/qa-cycle-12/subscription-targeted.log) |
| `pnpm exec vitest run src/pages/export-page.test.tsx src/pages/runs-page.test.tsx`（cwd=`frontend`） | PASS，89/89 | [vitest-ui.log](../build/qa-cycle-12/vitest-ui.log) |
| Electron 端到端取消 fixture | 未执行。`capture-m2-cancel.mjs` 生成物固定写入 `docs/evidence/m2/`，且会执行 `pnpm build:engine` 改变仓库构建产物；与允许写入范围冲突。其它可用 Electron 模式也未证实能按当前 WIP 使用合成 fake kernel 完成同一运行中取消场景。 | 代码/脚本只读检查，无运行证据 |

上述 Go/Vitest 是本轮真实执行。曾出现两次 cwd 路径失误：首次从 `engine` 目录再 `cd engine`，返回 1；随后以错误相对路径重跑也返回 1。最终均以正确 cwd 重跑通过。前述路径失误不计为产品测试失败，首次复跑日志保留在 `go-targeted.log` 被成功执行覆盖前的过程未单独保留；本报告仅引用最终有效运行日志。

## 发现

### P1：导出历史“查看”会显示真实凭据内容，查看动作无二次确认

**复现：** 使用一条 `credentialMode=real` 的导出历史记录，在导出页点击“查看”。前端 `HistoryTab.open` 直接调用 `getExportRecord(id)`，成功后把返回的 `data.content` 放进页面 `<pre>`；没有确认框或遮蔽步骤。后端 `handleGetExport` 根据记录的凭据口径重建配置并返回 `content`。本轮未使用真实凭据回放；结论来自当前源码控制流，非运行时真实凭据测试。

**预期：** 真实凭据历史内容在显示前应有明确告知/确认，或默认遮蔽凭据并由用户显式揭示；占位记录可保持直接查看。查看不应意外复制或写盘。

**实际：** 真实凭据记录与占位记录使用同一个“查看”按钮及 API 路径；前端在响应成功时直接渲染完整内容。重新生成动作有二次确认，但查看动作没有。后端此 GET 路由不写文件，但会把重建后的真实凭据正文返回给 renderer。

**影响：** 有权访问本机应用的使用者点击查看即可在 UI 中暴露历史真实密码/UUID；屏幕共享、旁观或未预期的操作可能造成凭据二次暴露。现有证据没有证明内容会被日志记录或额外持久化，不对此作推断。

**文件：** [ExportPage.tsx](../frontend/src/pages/ExportPage.tsx#L1348)；[m4.go](../engine/internal/api/m4.go#L439)。

**最小修复：** 真实口径记录点击查看时先展示与重新生成相当的敏感信息确认，再取回/显示内容；更稳妥方案为默认遮蔽密码、UUID、混淆凭据，提供本地显式揭示控件。不要把真实正文加入日志或历史列表响应。

**验收：** 新增 UI/API 测试：占位记录可直接查看；真实记录未确认时不发送详情请求或不展示正文，确认后只在内容区域显示；关闭后清除打开态；日志与普通列表响应不含合成秘密。用仅合成凭据的真实 Electron fixture 再验证展示和清除行为。

### P2：设置中的外部 mihomo 路径优先于 bundled archive，误填可使所有检查失败且没有明显修复指引证据

**复现/预期/实际：** `main.go` 优先读取 `IPCHECK_MIHOMO_BINARY`，其次读取设置 `run.mihomoPath`；若设置路径存在且不是目录，就选为 `kernel.Manager.BinaryPath`。packaged bundled archive 被配置为安装来源，但只有目标二进制缺失时才进入安装路径。对已存在但未获官方 manifest/摘要验证的外部二进制，`EnsureBinary` 会拒绝，不能假设会自动回退 bundled archive。设置页目前为普通路径输入框，`settings-engine.test.tsx` 只证明自定义路径会被保存；本轮没有验证错误状态是否能提示用户清除/修正路径，也没有在真实 packaged Electron 中复现。

**影响：** 用户将路径填为一个存在但无效/未受信任的文件时，检查可能继续失败；这与“文件不存在则回落”的情形不同，且用户可能误以为 bundled kernel 会自动接管。实际用户影响及具体 UI 文案仍是证据缺口，不将其扩大为所有误配都无法检查。

**文件：** [main.go](../engine/cmd/ipcheck-engine/main.go#L265)；[listener.go](../engine/internal/kernel/listener.go)；[settings-panels.tsx](../frontend/src/components/settings-panels.tsx#L95)。

**最小修复：** 设置页校验路径/manifest，并给出清除自定义路径回到 bundled kernel 的明确操作；若外部路径无效，产品需明确选择 fail-closed 或安全回退策略并说明原因，不能静默降级。

**验收：** packaged 合成环境分别覆盖空路径、路径不存在、目录、存在但无有效 manifest、有效受信任外部内核及 archive 缺失；断言真实错误文案、回退/拒绝策略和网络 fail-closed 行为。该矩阵须在真实 Electron packaged app 和纯 Go 测试之间分别报告。

### P2：要求的真实 Electron 运行中取消/失败呈现证据未完成

**复现/预期/实际：** `capture-m2-cancel.mjs` 会构建生产 Go engine，以本机 fake mihomo 和本地订阅 fixture 创建真实 running task，通过真实 HTTP cancel、SSE 与终态核验取消及 listener 清理；它不启动 Electron，也固定写入 `docs/evidence/m2/`。本轮要求的是 Electron + fixture，并且只允许向 `build/qa-cycle-12` 与报告写入，所以没有运行该脚本，也没有声称 Electron 行为 PASS。`runs-page.test.tsx` 的取消确认/真实失败文案 UI 测试属于 Vitest/HTTP mock，不等价于 Electron 集成。

**影响：** 当前有 Go 测试与 renderer 组件测试证据，缺少 Electron 壳、实际托管引擎、真实 IPC/SSE cache 交互及取消后进程/端口/runtime 清理的联合证据。因此“取消后无残留、失败不会显示成功”不能在本轮按用户要求判定闭环。

**文件：** [capture-m2-cancel.mjs](../scripts/evidence/capture-m2-cancel.mjs#L252)；[index.ts](../desktop/src/main/index.ts#L97)；[runs-page.test.tsx](../frontend/src/pages/runs-page.test.tsx#L240)。

**最小修复/验收：** 为该场景提供显式输出目录参数并让所有构建/临时数据落在隔离目录；以与本轮源码绑定的 packaged Electron 启动，在 fake kernel + loopback subscription fixture 下确认 running、取消、SSE/GET canceled 终态、失败节点不显示成功、pid/端口/runtime 清零，再仅关闭本轮创建的进程。没有此执行证据前维持 NEEDS HUMAN/未验收。

## 已验证且不构成发现的路径

- **订阅导入/刷新：** 本轮定向 API Go 测试通过。空快照测试明确覆盖 Clash 空 `proxies` 与全行无法解析：期望 422 `NO_NODES`、记录 `lastError`、不改 `node_count`/节点表/`lastRefreshedAt`、不触发自动检查；订阅错误分类测试覆盖 HTTP/HTML/证书/代理等结构化错误。另有 `subscription_accounting_test.go`、refresh diff/atomic/race 测试被本轮宽定向 API 测试命令覆盖。证据边界：没有单独运行真实 Electron 刷新失败 UI/React Query cache 的 fixture 流程；不以测试源存在代替 UI 运行证据。非 Hy2 路径由订阅测试套件覆盖，但本轮未逐项摘录各子测试运行日志。
- **检查取消与失败 UI：** Go `check` 定向包通过；`TestCancelStopsRunningJob` 验证取消终态、已完成结果保留及可再启动。Runs UI 专项测试中有取消前确认和缺内核失败文案回归；Vitest 89/89 通过。其环境为 renderer 测试桩，不等于真实 Electron 运行证据。
- **导出凭据：** API 生成/保存路径要求 `confirmRealCredentials=true`；文件写入后核验平台权限。导出 UI 专项测试 48 项通过。未使用真实凭据；未单独重放真实凭据历史内容，也没有运行时日志/渲染器快照审查，因此以上确认仅覆盖生成/保存防护，不覆盖历史“查看”风险。
- **kernel archive：** 只读源码显示 packaged 布局固定使用 `Resources/clash-kernel/<asset>`，本地归档失败不回退网络；dev 布局仍允许网络下载。Cycle 11 已有证据不重复计为本轮运行。设置路径优先级发现见上。

## 证据边界与最终状态

本轮已完成指定范围的源码/Git只读审查及 Go/Vitest 定向复验；新增证据日志均位于 `build/qa-cycle-12/`。没有运行全量前端 1156 项、没有运行 Electron、没有使用真实订阅凭据、没有验证系统读屏、没有对用户提供的旧 `.app` 做源码一致性指纹匹配。报告结论只代表当前读取的 WIP 状态和上述定向测试，不代表发布、Windows 实机、Electron 或上线验收通过。
