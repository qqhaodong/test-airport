# IPCheck Desktop Developer-0.1 合并版本独立上线前审查

审查日期：2026-12-12  
审查范围：当前主检出 `Developer-0.1`，基线 `35628cf767e309c0f486d1cbdfe2178514aeecc6`   
审查原则：只读审查；仅使用静态分析、仓库已有回归、普通合成数据和本地构建/QA；未读取真实订阅、令牌、用户数据库或账号配置，未扫描外部目标，未编写或运行利用代码。

## 结论摘要

**结论：暂缓正式对外上线；允许继续进行当前 macOS arm64 开发环境的内部 QA 和修复。**

当前版本的本地代码质量门禁和 macOS arm64 开发机验证结果良好，但还不能宣称已满足正式分发条件。已确认的主要阻塞包括：

1. 调度器的订阅自动刷新直接执行，不进入检查队列；这与源码公开承诺的“所有定时任务与手动检查共用同一个全局串行队列”不一致，可能使刷新写库/替换节点与检查并行。
2. 本轮没有 Windows 或 Intel macOS 实机运行、安装、升级/回退、跨账户权限和屏幕阅读器证据；Go 交叉编译只能证明目标代码可编译。
3. 本地 QA 包明确不签名、不公证、不上传、不发布；没有正式签名、公证、Gatekeeper/SmartScreen、安装器和分发产物证据。
4. 当前主前端 bundle 约 1.05 MB，构建给出超过 500 kB 的分包警告；没有本轮启动性能、内存、长历史或大节点集性能实测。
5. 调度、导出/分发、备份恢复和 UI 的正常/错误路径有大量单测覆盖，但缺少对应正式平台和真实安装环境的闭环证据。

## 检出与基线核对

以下结果来自本轮当前主检出，未沿用已中断的 `791d360` 会话：

| 项目 | 本轮结果 |
|---|---|
| 当前工作目录 | `/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1` |
| `git status --short --branch` | `## Developer-0.1...origin/Developer-0.1 [ahead 12]`；工作区干净 |
| `git rev-parse HEAD` | `35628cf767e309c0f486d1cbdfe2178514aeecc6` |
| `git rev-parse --show-toplevel` | 当前工作目录上述主检出 |
| 批准本地基线 | `35628cf767e309c0f486d1cbdfe2178514aeecc6`，与当前 `HEAD` 相同 |
| `git merge-base --is-ancestor baseline HEAD` | 退出码 `0` |
| `791d360` | 存在于当前仓库，为 `HEAD` 的父提交，不是本轮审查依据 |
| 合入提交数量 | `791d360..HEAD` 共 12 个提交 |
| 相对改动规模 | 70 个文件，约 `4303 insertions(+), 445 deletions(-)` |

本轮核对的 12 个提交：

`e1c1c5b`、`7d8f5ae`、`875e151`、`09c3ab5`、`9b414d5`、`cb19fd6`、`0d06bff`、`c4f4876`、`73ec0ea`、`428aeb4`、`10c675d0`、`35628cf`。

覆盖路径包括：Electron 主进程和资源定位、React/Ant Design 界面、共享 contracts、Go API/store/check/kernel/scheduler/subscription/export/backup、构建与 QA 脚本。

## 严重级别统计

| 级别 | 数量 | 说明 |
|---|---:|---|
| P0 | 0 | 本轮没有确认的普遍不可用、严重数据损失或实质安全漏洞 |
| P1 | 3 | 核心业务顺序一致性风险、正式平台/安装发布证据缺口、发布包体积与性能证据不足 |
| P2 | 4 | 主要体验、可访问性、跨平台运行验证和长历史/大数据集覆盖不足 |
| P3 | 3 | 低风险改进和工程维护项 |

**放行判断：不因 P0 为 0 自动放行。P1 中的发布证据和调度一致性仍是上线前必须关闭的条件。**

## 确认缺陷

### P1-001：订阅自动刷新没有进入承诺的全局串行队列

- **类别/证据级别**：确认缺陷；静态代码证据，未执行真实外部订阅刷新。
- **路径与行号**：`engine/internal/scheduler/scheduler.go:187-216,219-261`；`engine/internal/api/subscriptions.go:681-690`；`engine/cmd/ipcheck-engine/main.go:408-463`。
- **影响**：订阅自动刷新可以在 `Tick` 中直接调用 `RefreshSubscription`，而检查任务通过 `StartScheduledCheck` 进入 `Runner`。两者不是同一串行队列，刷新期间可能发生节点快照替换、订阅配置写入或联动检查启动，与手动/定时检查重叠，造成结果口径不一致、任务覆盖或用户看到刷新与检查顺序反转。
- **能核实的正常使用触发条件**：用户启用订阅自动更新，并且自动刷新时间与手动检查、定时检查或队列中的检查任务重合；或在刷新处理耗时期间从 UI 发起检查。
- **根因**：`scheduler.Tick` 先 `drain` 检查欠账，再直接执行 `tickSubscriptions`；`RefreshSubscription` 没有经过统一队列。代码注释还明确写有“订阅刷新不占检查探测队列”，与文件顶部“所有定时任务与手动检查共用同一个全局串行队列”互相矛盾。
- **修复建议**：明确产品口径后，把订阅刷新包装为同一全局队列的任务类型，或实现一个共享的串行执行器，统一记录排队、运行、失败和取消；若产品明确允许两者并行，则删除冲突注释并补充节点快照/版本 CAS、刷新与检查并行时的契约测试。
- **验收标准**：在合成 SQLite 和 fake refresh/check executor 下，分别验证“刷新先发生、检查后发生”“检查先发生、刷新排队”“取消/失败不丢下一项”“重启后欠账顺序保持”；运行中同时只能存在一个声明为互斥的业务操作，状态和历史能反映真实顺序。

### P1-002：正式发布证据缺失，当前 QA 产物明确不可分发

- **类别/证据级别**：环境/发布条件缺口；仓库脚本与本轮命令证据。
- **路径与行号**：`scripts/qa_package.mjs:3-32,180-209,314-365,500-521`；`scripts/qa_package_integration.mjs:113-215`；`package.json:21-24`。
- **影响**：本轮只能证明本机开发构建、结构 QA 和部分 smoke；不能证明用户可下载的 macOS/Windows 安装包可安装、首启、升级、回退、通过 Gatekeeper/SmartScreen、签名和公证可信。
- **能核实的正常使用触发条件**：用户拿到当前 QA `.app` 在全新机器或开启系统安全策略的机器上双击安装/首启；或正式发布要求 macOS arm64/x64、Windows x64 安装和升级。
- **根因**：`qa_package.mjs` 明确写明“不签名 / 不公证 / 不上传 / 不发布”；amd64 macOS QA 包不嵌 x64 Electron 运行时，真实启动依赖外部环境；仓库没有本轮可核验的正式安装器、证书、公证票据或 Windows 分发产物。
- **修复建议**：按支持矩阵建立 CI/发布流水线：macOS arm64/x64 独立构建和 `codesign`/notarization/Gatekeeper 验证；Windows x64 安装器、代码签名和 SmartScreen/干净安装验证；绑定提交、版本、产物 SHA-256、签名身份和验证日志。
- **验收标准**：每个承诺平台/架构都有可追溯安装包；全新用户目录首启成功；签名链、Team ID/证书、notarization ticket 或 Windows 签名验证成功；升级保留数据，回退不损坏数据库；失败时有可重试的用户路径。

### P1-003：主前端 bundle 偏大，缺少启动性能与资源上限证据

- **类别/证据级别**：静态风险；本轮构建确认大小，性能影响尚未实机量化。
- **路径与行号**：`frontend/vite.config.ts`；`scripts/build_desktop.mjs:20-41`；构建产物 `frontend/dist/assets/index-BuaEEd6R.js`。
- **影响**：当前 Vite 构建主 JS 为约 `1,046.10 kB`，gzip 约 `327.12 kB`，并触发超过 500 kB 的警告。冷启动、窗口首屏、低性能设备和升级后的资源解析时间可能增加，Electron 进程内存峰值也缺少预算验证。
- **能核实的正常使用触发条件**：首次安装后冷启动、低内存 Windows 机器、慢磁盘或多窗口/长历史数据场景。
- **根因**：应用页面与依赖集中进入单一主 chunk，未建立页面级 `import()`、bundle budget 或冷启动性能门禁。
- **修复建议**：按路由拆分 `overview/nodes/runs/trends/recommend/export/settings`，对 Ant Design 和图表依赖做按需加载；建立首屏资源大小、DOM ready、Electron ready-to-show、内存峰值和长列表渲染预算。
- **验收标准**：正式目标平台的冷启动和首屏指标达到产品预算；首屏只加载必要资源；构建在超预算时失败或明确告警；10k 节点/长历史滚动与筛选不卡顿。

## P2 主要体验与覆盖问题

### P2-001：跨平台运行和关键窗口行为仍未在目标平台实机确认

- **类别/证据级别**：环境/产品判断事项；本轮仅 macOS arm64 实机。
- **路径与行号**：`desktop/src/main/index.ts:126-153`；`desktop/src/main/engine.ts:232-316,543-594`；`engine/internal/kernel/start_darwin.go:27-106`；`engine/internal/kernel/start_windows.go`。
- **影响**：macOS arm64 smoke 和生命周期测试通过，但没有本轮 Windows 10/11 x64 或 Intel macOS x64 的真实窗口、标题栏、托盘、进程树、内核回收、文件权限、系统代理和安装行为证据。
- **能核实的正常使用触发条件**：在 Windows 使用最小窗口、系统托盘退出、引擎握手超时/重试、取消任务；在 Intel macOS 启动 x64 Electron 和 x64 sidecar。
- **根因**：本轮环境为 Darwin arm64；交叉编译只生成目标二进制，不提供目标系统运行时和 OS 行为证据。仓库 QA 脚本本身也记录 amd64 macOS 运行时依赖外置 Electron。
- **修复建议**：在真实 Windows 10 22H2+/11 x64、macOS arm64、macOS x64 取证；覆盖窗口尺寸、菜单、托盘、杀进程、内核子进程回收、普通用户权限和网络代理边界。
- **验收标准**：每个承诺平台都有成功、取消、崩溃、重启、退出后的无残留进程证据，并绑定构建产物 SHA-256。

### P2-002：屏幕阅读器与真实可访问性树未作为本轮发布证据

- **类别/证据级别**：环境/验证缺口；仓库组件测试覆盖了部分 ARIA/焦点语义，但没有本轮真实屏幕阅读器验证。
- **路径与行号**：`frontend/src/components/first-run-guide.tsx`；`frontend/src/components/node-context-menu.tsx`；`frontend/src/app/modal-close-focus.test.tsx`；`frontend/src/components/node-detail-drawer.a11y.test.tsx`。
- **影响**：键盘焦点、背景 `inert`、Escape 回焦和 modal 层有单测，但不能证明 VoiceOver/NVDA/Windows Narrator 下的朗读顺序、表格语义、图表替代文本、错误播报和主题对比度完整可用。
- **能核实的正常使用触发条件**：键盘/读屏用户完成首检、导入失败重试、导出真实凭据确认、打开节点详情和关闭嵌套弹层。
- **根因**：测试主要使用 jsdom/组件渲染断言，缺少目标平台辅助技术运行证据。
- **修复建议**：加入 macOS VoiceOver 与 Windows NVDA/Narrator 手工/自动化检查矩阵；记录可达性树、焦点轨迹、错误和状态 live region、图表文本摘要。
- **验收标准**：核心路径无键盘陷阱；每个 modal 打开/关闭焦点确定；错误/进度/成功状态被读屏播报；图表有等价文本；浅色/深色关键文本达到约定对比度。

### P2-003：长历史、大节点集和导出数据规模性能未验证

- **类别/证据级别**：静态/性能风险；代码有分页和全量读取修复，但本轮没有压力实测。
- **路径与行号**：`engine/internal/store/store.go:1232-1289`；`engine/internal/store/runs.go:103-131`；`frontend/src/pages/NodesPage.tsx`；`frontend/src/pages/runs-page.test.tsx`。
- **影响**：全量备份/调度故意读取完整节点快照，运行历史保留全量；在大数据量下可能增加 SQLite 事务时间、UI 传输量和内存峰值。
- **能核实的正常使用触发条件**：超过 500/1000 节点、长时间运行历史、多个订阅刷新和同时打开趋势/推荐/导出页面。
- **根因**：本轮测试验证了 250 节点分页等逻辑，但没有 10k 节点、长历史、并发刷新、导出和恢复的资源预算。
- **修复建议**：定义数据量预算；对 UI 历史、趋势、导出候选采用分页/分块；备份使用稳定快照和进度；记录 SQLite 查询、内存、渲染和响应时间。
- **验收标准**：目标数据量下 API/首屏/筛选/导出/备份恢复均在预算内，过程中 UI 不阻塞且可取消；超限有明确错误。

### P2-004：界面视觉矩阵和异常恢复本轮只做 smoke/组件覆盖，未完成完整无遮挡发布验收

- **类别/证据级别**：环境/验收缺口；本轮 `pnpm smoke` 通过，但不等于完整视觉验收。
- **路径与行号**：`scripts/smoke.mjs`；`frontend/src/pages/*`；`desktop/src/main/window-size.ts`。
- **影响**：smoke 记录 15 张截图、7 个导航项、引擎 ready、CSP 违规 0；它验证了启动和导航抽样，不能替代所有页面在浅色/深色、最小窗口、加载/空/错误/恢复态下的无遮挡视觉和交互验收。
- **能核实的正常使用触发条件**：最小窗口导出失败、节点表长中文名称、趋势无数据、订阅部分失败、引擎不可用、深色主题、窗口恢复和重新进入系统。
- **根因**：本轮没有重新运行完整的目标尺寸/主题/异常状态人工验收矩阵；仓库旧 QA 截图属于历史材料，未作为本轮通过证据。
- **修复建议**：以当前提交重新取证所有关键路由和状态；用像素/可访问性/键盘结果绑定当前产物和窗口尺寸。
- **验收标准**：每个页面的加载、空、错误、重试、成功状态均无遮挡；中文文案不截断关键动作；最小窗口无横向溢出；明暗主题和焦点可见。

## P3 低风险改进

### P3-001：构建环境版本与 `engines` 约束不完全一致

- **类别/证据级别**：静态工程风险；本轮环境事实。
- **路径与行号**：`package.json:7-10`；`engine/go.mod:3`。
- **影响**：项目声明 Node `>=22`、Go `1.24.0`，本轮实际为 Node `v22.22.3`、Go `go1.26.2`。当前门禁通过，但未来 Go/Node 行为或依赖变化可能造成可复现性差异。
- **触发条件**：不同开发者或 CI 使用其他 minor/patch 版本构建，特别是 SQLite、Vite/Rolldown、Go 标准库行为变化。
- **根因**：没有本轮可见的完整 toolchain pin、CI 镜像 digest 或构建 provenance。
- **修复建议**：固定 Node/pnpm/Go 版本，记录 runner 镜像和依赖锁文件校验；构建产物写入工具链版本。
- **验收标准**：CI 和本地构建输出带完整工具链身份；同一 commit 重复构建的关键文件可解释、差异可追踪。

### P3-002：调度/持久化错误日志与用户可见状态仍可进一步结构化

- **类别/证据级别**：静态改进项；未确认数据损失。
- **路径与行号**：`engine/cmd/ipcheck-engine/run_persistence.go:43-105`；`engine/cmd/ipcheck-engine/main.go:600-619`。
- **影响**：中间态持久化失败会记录日志并继续，启动对账失败也只告警。该策略避免阻塞引擎，但用户可能只看到内存中的完成状态，直到重启后才看到 `interrupted` 或缺少结果。
- **触发条件**：SQLite 短暂不可写、磁盘满、数据库锁竞争、进程退出与终态回调同时发生。
- **根因**：错误主要通过日志表达，UI 没有“结果尚未可靠落盘/需要重试”的显式状态。
- **修复建议**：将持久化质量加入运行状态/能力响应；终态落库失败时显示明确可重试状态，保留原始错误码而不泄漏路径或凭据。
- **验收标准**：注入 SQLite 写失败时，UI 不显示“已完成且可恢复”假象；修复存储后可重试补写；重启后的状态与用户可见提示一致。

### P3-003：凭据导出提示已修正，但应统一复制、预览、历史和分发文案的产品词汇

- **类别/证据级别**：静态体验改进；当前代码已明确提示真实凭据范围。
- **路径与行号**：`frontend/src/pages/ExportPage.tsx:339-420,498,758,1311-1453`；`engine/internal/backup/backup.go:82-95`。
- **影响**：当前页面已经说明真实凭据会出现在预览和剪贴板，并在分发页单独授权；不同入口仍有多个“占位/真实凭据/分发授权/历史重建”语句，用户可能难以理解范围和失效条件。
- **触发条件**：关闭占位、复制、仅下载预览、从历史重新生成、开启局域网分发并授权真实凭据。
- **根因**：多个页面各自维护说明文案，契约层只提供枚举和摘要，缺少统一的安全文案组件/文案测试表。
- **修复建议**：统一凭据状态、暴露面、失效时间和撤销动作的文案模型；为每种动作建立快照测试，保证中文提示不互相矛盾。
- **验收标准**：用户在每个真实凭据动作前都能看到准确的“会出现在哪里、如何撤销、何时失效”；报告、日志、备份仍不含明文凭据。

## 已验证的保护与正常行为

本轮没有发现 P0，但以下通过项应保持回归：

- Electron `contextIsolation=true`、`sandbox=true`、`nodeIntegration=false`、`webSecurity=true`；导航、外部窗口和 webview 有边界控制。
- 主进程管理引擎的 graceful shutdown、SIGTERM/SIGKILL 兜底、退出确认和 recovery guard 有真实子进程测试。
- Darwin kernel guardian 使用独立 session/process group、owner pipe、kqueue 和退出状态回报；本轮 macOS arm64 Go 测试通过。
- 检查任务保存排队、运行和终态，逐节点 checkpoint 使用 CAS/顺序保护；启动时将未终态记录对账为 `interrupted`；本轮相关测试通过。
- 订阅 URL 展示脱敏、原始地址复制需要显式 endpoint；query key、URL credential、REALITY/ML-KEM、SOCKS5 和未知字段有 fail-closed 诊断测试。
- 导出默认占位凭据；真实凭据预览/复制/下载有明确二次确认；备份结构性排除节点凭据、订阅地址、分发令牌、导出正文和端点 query/userinfo 凭据。
- 导出文件采用安全目录/文件权限与临时文件发布；本轮只确认当前 macOS 路径测试通过，未将其扩展为 Windows/跨账户安全结论。
- 排程时间排序改为解析后的真实时间比较，防止 RFC3339 文本小数位导致的字典序错误；相关 Go 测试通过。

## 本轮命令、平台与结果

运行平台：macOS Darwin arm64，`Darwin 27.2.0 arm64`；Node `v22.22.3`；pnpm `9.15.4`；Go `go1.26.2 darwin/arm64`。

| 命令 | 结果 | 本轮含义 |
|---|---|---|
| `git status --short --branch` | 通过，干净，`ahead 12` | 当前主检出身份与工作区状态 |
| `git rev-parse HEAD` | `35628cf767e309c0f486d1cbdfe2178514aeecc6` | 绑定审查源码版本 |
| `git merge-base --is-ancestor 35628cf... HEAD` | 退出 `0` | 基线关系确认 |
| `git diff --check` | 通过 | 当前差异格式检查 |
| `pnpm lint` | 通过 | ESLint 零 warning/error |
| `pnpm typecheck` | 通过 | contracts/ui/desktop/frontend 全部通过 |
| `pnpm test:ui` | 通过，78 files / 1069 tests | Vitest UI/桌面/脚本回归 |
| `pnpm test` | 通过，78 files / 1069 tests + `go test ./...` | 完整 JS + Go 门禁 |
| `go test ./...` | 通过 | Go 全量包测试 |
| `pnpm build` | 通过 | contracts/ui/desktop/frontend/engine 构建；Vite 主 chunk 约 1.05 MB 并警告 |
| `pnpm qa:integration` | 16/16 通过 | 临时根打包、外置 Electron 资源、失败清理和正式目录不变 |
| `pnpm smoke` | 通过 | 15 张截图、7 导航项、引擎 ready、CSP violations 0、14 张页面哈希唯一 |
| `IPCHECK_TARGET=darwin-x64 pnpm build:engine` | 通过 | Darwin x64 Go 交叉编译；不是 x64 实机运行 |
| `IPCHECK_TARGET=win32-x64 pnpm build:engine` | 通过 | Windows x64 Go 交叉编译；不是 Windows 运行 |
| `IPCHECK_TARGET=linux-x64 pnpm build:engine` | 通过 | Linux x64 Go 交叉编译；Linux 不在本期正式支持结论内 |

没有运行外部目标扫描、真实订阅拉取、真实令牌/用户数据库访问、攻击复现或侵入性探测。

## 覆盖矩阵

| 范围 | 静态审查 | 本地回归/合成数据 | 本轮目标平台实机 | 发布证据 | 结论 |
|---|---|---|---|---|---|
| Electron 安全、IPC、窗口生命周期 | 已覆盖 | Vitest + smoke | macOS arm64 | 无签名包证据 | 本地通过，正式发布未完成 |
| React/Ant Design、中文文案、焦点、主题、窗口尺寸 | 已覆盖 | 组件/页面测试、smoke | macOS arm64 抽样 | 无读屏证据 | P2 覆盖缺口 |
| 首检、订阅与节点 | 已覆盖 | 页面/API/Go 合成测试 | 未完成完整真实链 | 无跨平台链路 | 本地逻辑通过，完整业务链需补证 |
| 任务生命周期、取消、历史、checkpoint、崩溃恢复 | 已覆盖 | Go/桌面真实子进程测试 | macOS arm64 | 无 Windows/Intel | 核心本地通过，跨平台缺证 |
| 推荐、趋势、导出、分发 | 已覆盖 | Vitest/Go/QA 集成 | 未完成真实跨平台 | 无正式发布包 | 调度顺序 P1，性能/视觉 P2 |
| 备份恢复、排程、时间顺序 | 已覆盖 | Go 全量测试 | macOS arm64 | 无升级/回退 | 本地通过，调度语义需修正/确认 |
| 订阅协议兼容、REALITY ML-KEM、SOCKS5 | 已覆盖 | Go 定向和全量测试 | 未做真实外部订阅 | 无生产服务证据 | 静态/合成通过，运行时兼容仍需目标验证 |
| 脱敏、凭据授权、日志/备份 | 已覆盖 | 合成凭据与契约测试 | 本轮未读真实数据 | 无正式安装权限证据 | 未发现 P0；跨平台权限需补 |
| Go 编译与测试 | 已覆盖 | `go test ./...` | macOS arm64 | 交叉编译三目标 | 本地通过，不等于平台运行 |
| 安装、签名、公证、SmartScreen/Gatekeeper | 已审阅脚本 | QA 集成只验证未签名包结构 | 未验证 | 缺失 | P1 发布阻塞 |

## 目标平台建议结论

- **macOS arm64**：可进入内部 QA；代码、Go 测试、Electron 生命周期和 smoke 在本机通过。正式上线前仍需签名、公证、Gatekeeper、干净安装、升级/回退和 VoiceOver 证据。
- **macOS x64/Intel**：仅有 Go 交叉编译和 QA 结构/启动器路径证据；不能放行真实分发。必须在 Intel Mac 或等价真实运行环境验证 Electron、sidecar、窗口、内核进程回收和签名。
- **Windows x64**：仅有 Go 交叉编译和静态/历史材料；本轮没有 Windows 实机运行、安装器、ACL/普通账户、托盘、标题栏、SmartScreen 或进程树证据。暂不放行。
- **Linux x64**：本轮交叉编译通过，但当前产品决策不在本期支持矩阵；不能把编译通过解释为 Linux 发布支持。

## ZCode 修复批次

### 批次 1：调度一致性与数据安全闭环，P1，优先上线阻塞

1. 统一检查与订阅刷新队列语义，或形成明确、经过产品批准的并行契约。
2. 补充刷新/检查交错、取消、重启、SQLite 锁竞争和失败回滚测试。
3. 注入终态持久化失败，验证 UI 不虚报完成、重启后可恢复/重试且历史状态一致。
4. 重新验证导出发布、备份恢复、权限和真实凭据授权在当前 `35628cf` 上的闭环。

### 批次 2：正式平台与发布证据，P1

1. 生成 macOS arm64/x64 正式包并完成签名、公证、Gatekeeper、安装、升级和回退。
2. 生成 Windows x64 正式安装包并完成代码签名、普通账户安装/运行、SmartScreen 和卸载/升级验证。
3. 每个产物记录提交、版本、工具链、架构、组件 SHA-256 和签名身份。

### 批次 3：性能和跨平台运行，P1/P2

1. 将主 bundle 拆分，设置首屏和 chunk budget。
2. 在三个承诺目标平台执行冷启动、窗口 ready、内存、10k 节点、长历史、导出/备份恢复基准。
3. 运行 macOS Darwin guardian、Windows 进程/ACL、Intel Electron 运行时的真实故障注入。

### 批次 4：UI、可访问性和异常状态，P2

1. 用当前提交重新取证浅色/深色、最小窗口、中文长文本、加载/空/错误/恢复、导出敏感提示。
2. 完成 VoiceOver、NVDA/Narrator 的核心路径键盘和可访问性树验收。
3. 对图表、表格、状态 live region、nested modal、焦点回归和错误重试补真实窗口证据。

### 批次 5：工程维护，P3

1. 固定 Node/pnpm/Go/CI toolchain 并输出 provenance。
2. 统一持久化失败的用户可见状态和可重试机制。
3. 统一真实凭据、备份、分发、历史重建的中文安全文案与契约快照。

## 最终放行条件

在 P1-001 的调度语义得到修复或明确产品批准、P1-002 的正式平台签名/安装证据完整、P1-003 的性能预算有数据、P2 的目标平台和可访问性缺口有可追溯证据前，**不建议把 Developer-0.1 标记为正式上线通过**。
