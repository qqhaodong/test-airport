# IPCheck UI 重构工作台任务规划

2026-12-01 · Developer-0.1 · 规划稿

**目标**　交付统一的 macOS 桌面壳、可读的七页工作区与可复验的关键操作链。标准默认外框为 1280 × 800，原生最小外框为 1024 × 680。

**架构**　Electron 管窗口与菜单，React 管界面与路由，现有 Go 引擎继续负责检查、报告、推荐、导出和本地数据。以共享 UI 令牌统一视觉，以真实窗口复测布局和操作。

**技术栈**　Electron、React、TypeScript、Vite、TanStack Query、Vitest、Go、SQLite。首检引导继续使用已接入的 Ant Design 组件。

**输入**　[UI 审查报告](../../review/UI_AUDIT_REPORT.md) · [技术架构方案](../../review/UI_REFACTOR_ARCHITECTURE.md)

> 工作台录入时以每项任务的编号写入 `plan_key`，标题写入 `title`，依赖写入 `depends_on`，文件范围写入 `allowed_paths`，步骤写入 `instructions`，验收项写入 `acceptance`。`project_id` 取实际核验的项目绑定。以下十项均为待执行计划。

## 1. 执行基线

- 从项目的真实工作区冻结基线，登记完整 HEAD、已跟踪差异、未跟踪文件与指纹。当前分支为 `Developer-0.1`，HEAD 为 `466babc`。已存在的首检、订阅编辑、节点分组、原生右键和样式改动均计入基线。文档随基线交接。
- 在没有冒号的真实路径下建立干净可复现的实施基线，核对基线差异清单再运行命令。当前路径 `pnpm exec vitest run …` 报 `ERR_PNPM_BAD_PATH_DIR`，直接调用 Vitest 报 `Cannot find module '/tests/setup.ts'`。登记的独立检查可由 `["pnpm","lint"]`、`["pnpm","typecheck"]`、`["pnpm","test:ui"]` 组成，时限以基线实测为准。正式工作台项目采用经核验的绑定、项目允许路径和检查配置。
- 数据样本使用隔离引擎、专用用户目录和项目外证据目录。每项提交报告写明命令、结果、证据路径和基线差异。进度按实际领取、提交、独立检查、Qoder CN 审查与 Codex 决策记录。
- 开始业务页前固定共享组件的接口和样式入口。使用独立页面样式进行开发，跨任务共用文件按本表依赖顺序修改和合并。每项优先更新直接相关的行为测试，再实现与复测。

## 2. 依赖与验收节点

| 批次 | 任务编号 | 启动条件 | 批次通过条件 |
| --- | --- | --- | --- |
| A · 基线 | UI-01 | 工作区与已有变化已核对 | 可复现源码、窗口与夹具记录，取证工具能识别失败。 |
| B · 公共底座 | UI-02 → UI-03 | UI-01 验收 | 令牌、壳层与首次窗口生效，七页能从统一入口打开。 |
| C · 七页改版 | UI-04 至 UI-09 | 从 UI-03 的通过结果开始。概览在报告路由与设置诊断落地后领取。 | 各页正常、空、失败和关键操作得到单独验收。共享文件先合并再开始依赖任务。 |
| D · 集成 | UI-10 | UI-05、UI-06、UI-07、UI-08 均通过 | 当前提交的真实窗口、键盘、证据、构建与回退点可复核。 |

工作分支按任务范围拆分。现有工作台单活约束下按依赖顺序领取。共享组件通过验收后，互不重叠的页面可以并行做只读评审。

## 3. 任务卡

### UI-01 · 冻结基线与修补窗口取证

**依赖**　无。

**允许路径**　`scripts/evidence/ui-review.mjs`、`scripts/evidence/ui-review.test.mjs`。

- [ ] 记录现有差异和原始画面，使用隔离数据取证。记录窗口外框、内容区、实际视口、最小尺寸、主题、夹具和实际加载的 CSS/JS 产物指纹。
- [ ] 为当前脚本增加可选尺寸与明暗矩阵、项目外输出及运行 ID 防覆盖。产品尺寸档保持应用的最小限制，更小尺寸使用明确标注的诊断档。
- [ ] 校验 Electron 查找适配桌面包实际依赖路径。将取不到页面/主题、夹具任务未完成、必需操作被遮挡与布局硬性溢出纳入失败判定。记录已知基线问题，保留可以失败退出的严格档。

**验收**　隔离夹具下得到有数据和空态样本、明暗截图及布局指标。故意缺失目标页或使断言失败时退出非零，同名运行产物得到保护。旧窗口尺寸与脚本偏差记录可供后续对照。

### UI-02 · 统一令牌、组件与样式归属

**依赖**　UI-01。

**允许路径**　`design/design-system.snapshot.json`、`scripts/gen_tokens.mjs`、`packages/ui/src`、`frontend/src/main.tsx`、`frontend/src/styles`、`frontend/src/app/providers.tsx`、`frontend/src/pages/overview-page.test.tsx`、`frontend/src/pages/runs-page.test.tsx`、`frontend/src/pages/export-page.test.tsx`、`frontend/src/pages/nodes-page.test.tsx`。

- [ ] 将架构规定的文字角色、间距、表面、色彩、对比度与控件状态收口到现有生成器和组件。用仓库快照重复生成并比对输出，检查未定义的颜色变量和深色浮层回退。
- [ ] 整理公共表格、浮层、图表和壳层样式的加载顺序，分阶段替换 Task 13/14/15 的整批覆盖。共享 `PageHeader` 提供可见动作与唯一语义 `h1`。统一按钮、卡片、标签和焦点，对首检主题桥同步映射。
- [ ] 保留已有测试覆盖的最小窗口、长文本、焦点、状态与空态行为。同步调整只匹配旧选择器、旧字号与断点写法的断言。

**验收**　样式生成可复现，主正文和状态为 15 CSS px，关键标题、正文与次级文本分层。深色菜单、抽屉、预览可读，浅深主题的焦点、状态和按钮通过实测对比度门槛。

### UI-03 · 原生窗口和应用壳

**依赖**　UI-02。

**允许路径**　`desktop/src/main/index.ts`、`desktop/src/main/window-size.ts`、`desktop/src/main/window-size.test.ts`、`desktop/src/main/startup-posture.test.ts`、`desktop/src/main/recovery-evidence.ts`、`frontend/src/app/AppShell.tsx`、`frontend/src/app/nav.ts`、`frontend/src/app/App.test.tsx`、`frontend/src/styles`、`frontend/src/components/first-run-guide.test.tsx`、`frontend/src/pages/nodes-page.test.tsx`、`frontend/src/pages/settings-subscriptions.test.tsx`。

- [ ] 提取 `resolveInitialWindowSize` 并验证标准、紧凑与小于最小尺寸的工作区。默认采用逻辑外框 1280 × 800，原生最小 1024 × 680，内容画布最大 1320 CSS px。
- [ ] 顶栏聚焦页名和页面动作，侧栏合并常驻引擎状态，移除重复底栏和副标题。保留首检整窗隔离、原生交通灯、重连/启动重试入口和跳到主要内容。
- [ ] 更新引擎恢复脚本及依赖旧顶栏胶囊的断言，继续验证状态切换、版本恢复、七项导航与键盘焦点。

**验收**　工作区容得下默认外框时，实际启动取得标准尺寸。最小窗可调且关键按键可达。引擎正常时只有一处常驻状态，异常可恢复，首检期间背景不可交互。现有原生输入右键菜单继续生效。

### UI-04 · 检查任务、Sheet 与报告导航

**依赖**　UI-03。

**允许路径**　`frontend/src/pages/RunsPage.tsx`、`frontend/src/pages/RunsPage.css`、`frontend/src/pages/runs-page.test.tsx`、`frontend/src/components/run-report.tsx`、`frontend/src/components/run-report.test.tsx`、`frontend/src/components/run-form-sheet.tsx`、`frontend/src/app/App.tsx`、`frontend/src/app/AppShell.tsx`、`frontend/src/app/App.test.tsx`、`desktop/src/main/index.ts`、`desktop/src/main/app-menu.ts`、`desktop/src/main/app-menu.test.ts`、`desktop/src/main/tray.ts`、`desktop/src/main/tray-status.ts`、`desktop/src/main/tray-status.test.ts`、`desktop/src/shared/ipc-contract.ts`、`desktop/src/shared/ipc-contract.test.ts`、`desktop/src/preload/index.test.ts`。

- [ ] 把发起检查表单放入受控 Sheet，公开 `/runs/new`。`/runs` 首屏突出当前任务与运行历史。保留原有检查范围、模式、测速、离线确认和真实排队反馈。用现有 `clientRequestId` 区分重试和新提交。
- [ ] 建立 `/runs/reports/latest` 及 `/runs/reports/:runId`。托盘、应用菜单、侧栏和历史入口按架构选路，修复窗口重建后的路由送达。独立维护活跃任务、草稿、报告选择和关闭后的焦点。
- [ ] 重排历史表与报告布局，保留取消、重跑、进度重连和证据明细。

**验收**　打开/取消 Sheet 的创建次数为零。重复提交同一意图只落一条任务。只读时可读报告并禁用写操作。托盘、应用菜单、鼠标、键盘均可达。直接打开历史 ID 能查看正确报告，找不到记录有明确反馈。历史详情不会切断当前进度。

### UI-05 · 概览重排与运行跳转

**依赖**　UI-04、UI-09。

**允许路径**　`frontend/src/pages/OverviewPage.tsx`、`frontend/src/pages/OverviewPage.css`、`frontend/src/pages/overview-page.test.tsx`、`frontend/src/components/overview-latency.tsx`。

- [ ] 按「四项 KPI → 延迟与地区分析 → 最近检查」重排。服务可用率并入延迟区，推荐前三并入右侧，集中诊断信息由设置承接。首检和真正影响操作的提示维持现有入口。
- [ ] 七天折线复用现有日期桶，保留无样本位置和零值语义。精简副标题与口径说明，保留真正影响解读的分母、时间与旧参数信息。
- [ ] 最近检查按对应 `runId` 直达报告。验证既有节点筛选和推荐跳转。

**验收**　标准尺寸下可快速扫到四指标、趋势与最近检查入口。数据稀疏时折线断开，空数据、失败和真实零值有各自口径。

### UI-06 · 节点管理表与详情

**依赖**　UI-03。

**允许路径**　`frontend/src/pages/NodesPage.tsx`、`frontend/src/pages/NodesPage.css`、`frontend/src/pages/nodes-page.test.tsx`、`frontend/src/components/node-detail-drawer.tsx`、`frontend/src/components/node-context-menu.tsx`。

- [ ] 搜索与筛选常驻，合并重复的批量动作。按订阅组织消除外层白卡套嵌，保持分组拉取、检查本组、筛选、计数及排序。
- [ ] 主节点名、次行接入点、AI 状态与详情动作各有明确样式。按实际表容器宽度管理列，紧凑档保留状态提醒与全部数据、排序的等价入口。
- [ ] 完成节点抽屉和右键菜单焦点、退出、靠边位置及主题回归。区分旧结果与参数不完整的恢复动作。

**验收**　1280 标准档十列可读，1024 紧凑档检查、详情与关闭动作可达。1279/1280 边界、长节点名、IPv6、三枚 AI 状态与双操作无覆盖，真实节点右键与原生输入右键分别可用。

### UI-07 · 趋势分析与节点推荐

**依赖**　UI-03。

**允许路径**　`frontend/src/pages/TrendsPage.tsx`、`frontend/src/pages/TrendsPage.css`、`frontend/src/pages/trends-page.test.tsx`、`frontend/src/pages/RecommendPage.tsx`、`frontend/src/pages/RecommendPage.css`、`frontend/src/pages/recommend-page.test.tsx`、`frontend/src/components/charts.tsx`、`frontend/src/components/charts.test.tsx`。

- [ ] 趋势页把时间范围和对比节点放到同一操作区，图表按容器宽度换列。收起重复的可见读屏全文，保留图例、可键盘访问的摘要、无样本状态与 7/14/30 天口径。
- [ ] 推荐页把动态门槛与「调整门槛」合为一处。前三张卡用 26 CSS px 综合分和紧凑四维摘要，六维纯净度折叠，保留上限、未测及旧参数提示。
- [ ] 保持全部候选、未入选原因和选中节点到导出草稿的链路，回归长节点名与键盘折叠。

**验收**　四项对比与长时间范围下图例可读，缺记录与未测明确可见。Top 3 无多处同层主按钮，展开可核对完整评分，导出仍带入正确节点。

### UI-08 · 配置导出与分发

**依赖**　UI-03。

**允许路径**　`frontend/src/pages/ExportPage.tsx`、`frontend/src/pages/ExportPage.css`、`frontend/src/pages/export-page.test.tsx`、`frontend/src/components/confirm-dialog.tsx`。

- [ ] 快速导出按模板、选节点和预览编排。宽窗双列，紧凑档纵向排列并保留主要生成动作。统一已选数量与状态反馈。
- [ ] 分发服务突出启停、当前地址和复制入口，二维码与接入说明就近呈现。压缩历史行内说明，保留记录查询、校验和重建。
- [ ] 验证真实凭据确认、分发授权、端口顺延、令牌重置和记录语义。复用共享确认层与焦点规则。

**验收**　深链覆盖旧草稿，筛选后已选清单仍完整。占位凭据默认生效，执行真实凭据动作前有明确确认。生成与仅下载预览分别保留各自历史语义。最小窗预览、确认和操作可达。

### UI-09 · 设置、订阅与首检一致性

**依赖**　UI-03。

**允许路径**　`frontend/src/pages/SettingsPage.tsx`、`frontend/src/pages/SettingsPage.css`、`frontend/src/pages/settings-engine.test.tsx`、`frontend/src/pages/settings-subscriptions.test.tsx`、`frontend/src/components/settings-panels.tsx`、`frontend/src/components/schedule-panel.tsx`、`frontend/src/components/subscriptions-panel.tsx`、`frontend/src/components/first-run-guide.tsx`、`frontend/src/components/first-run-guide.css`、`frontend/src/components/first-run-guide.test.tsx`、`frontend/src/components/import-subscription-dialog.tsx`、`frontend/src/components/import-subscription-dialog.test.tsx`、`frontend/src/components/subscription-edit-dialog.tsx`、`frontend/src/components/subscription-dialog.css`、`frontend/src/components/a11y-guidance.test.tsx`。

- [ ] 七个设置模块统一标题、表单标签、控件高度、保存区和错误反馈。引擎诊断归入运行参数，时区、下次执行、校验、待重启和恢复影响放在相应控件旁。
- [ ] 调整首检、单次导入与编辑的间距和文案。保留三种导入方式、逐项失败/重试、已有草稿、开始检查时机和共享网络请求配置。
- [ ] 回归调度、清理、备份恢复、安全与局域网确认，验证首检遮罩以及焦点归还。

**验收**　标准和最小窗都能到达七个设置模块。保存、取消、错误重试、待重启、危险确认与首检三步在浅色和深色下可用。

### UI-10 · 集成复测与交付

**依赖**　UI-05、UI-06、UI-07、UI-08。

**允许路径**　`scripts/evidence/a7-window-chain.mjs`、`scripts/evidence/ui-review.mjs`、`scripts/evidence/ui-review.test.mjs`、`frontend/src/styles`、`docs/review/UI_REFACTOR_ACCEPTANCE.md`。

- [ ] 从当前集成提交构建，使用真实指针和键盘打开 Sheet，走完检查、报告、推荐、导出以及设置链路。更新仍引用旧表单和底栏的证据选择器。
- [ ] 逐页检查 1024 × 680、1280 × 800、1440 × 900 的明暗档和最小窗缩放。记录加载来源、实际窗口尺寸、DOM 度量、截图与验收命令。按需清理已被替换的历史样式、选择器和重复规则。
- [ ] 核验原生菜单、托盘、冷窗重开、引擎掉线恢复与首检隔离。运行 `pnpm lint`、`pnpm typecheck`、`pnpm test`、`pnpm build`、`pnpm evidence:window-chain`。记录每条结果、失败归属和对应回退提交。

**验收**　七个主页面、首检与核心弹层各有当前构建的截图及交互记录。标准窗节点表十列可读，无全局横向溢出、重要操作遮挡或鼠标专属关键步骤。检查结果与权限语义通过回归，独立复验和审查对应同一提交。业务问题返工至原负责项。
