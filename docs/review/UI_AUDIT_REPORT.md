# IPCheck 节点体检台 — UI/UX 设计总监深度审查与重构指南

- **审查对象**：`IPCheck 节点体检台`（`Developer-0.1` 分支 · v0.1.0）
- **审查日期**：2026-12-01
- **联合视角**：10 年工作经验 UI/UX 设计总监（`chinese-ui-ux-designer`）× 20 年经验资深前端架构师（`senior-vue-engineer`）
- **核心对标**：`design/design-system.snapshot.json`、Stitch 基准交付稿（`PM_V0.1/06-设计交付/stitch/DESIGN.md` & `07-设计图`）、Apple macOS Human Interface Guidelines (Sonoma / Sequoia Aqua)

---

## 0. 总监总评（Executive Summary）：为什么现在的 UI 看起来“乱得很”？

一句话结论：**当前产品的底层功能与数据严谨度达到了 90 分，但 UI 视觉呈现、信息密度控制与字体层级只有 55 分——它不是一个“被设计出来的 macOS 原生工具”，而是“一份把 PRD 验收条款和工程师自证注释全量贴在界面上的响应式网页”。**

经过对 `frontend/src/styles/global.css`（4,910 行）、`packages/ui/src/styles/tokens.css`、`packages/ui/src/styles/ui.css` 以及 7 大核心页面源码与 Stitch 原始设计稿的逐行比对，造成当前界面“乱、挤、没重点、像贴满便签的仪表盘”的 **五大根因** 如下：

| 排名 | 核心病灶 | 现象描述 | 代码根因定位 |
| :--- | :--- | :--- | :--- |
| **01** | **字体层级彻底坍塌（15px 一刀切）** | 页面里的按钮、表头、表格数据、节点名、接入点域名、协议胶囊、分页统计**全部一样大（15px）**，主次完全不分，表格行被迫折行、列宽爆炸。 | 历史迭代误将 macOS 印刷单位 `11pt` 按 Web `96dpi` 换算为 `14.67px`，在 `global.css:4018/4600/4872` 用 `:is(...)` 把 60+ 个类名强行锁死为 `font-size: 15px`。 |
| **02** | **四重“副标题与防御性自证”轰炸** | 用户一进页面，顶栏一句副标题、画布顶部一句说明、每个卡片标题下一句副标题、卡片底部还有带蓝竖线的开发注释（`.app-dev-note`），满屏都是“不做假数据 / 不静默跳过”。 | `AppShell.tsx:55`、`PageHeader.tsx:30`、`Card.tsx:32` 与各页面内联的 22+ 处 `.app-dev-note` / `.app-note-inline` 层层叠加。 |
| **03** | **壳层状态与全局动作三处冗余** | 仅“本地引擎已就绪 v0.1.0”这一条状态，在**右上角顶栏胶囊**、**左下角侧栏卡片**、**最底部 40px 状态栏**同时出现 3 次（概览页还多一张“本地引擎”大卡片，共 4 次）。 | `AppShell.tsx:69`（`EnginePill`）、`AppShell.tsx:108`（`.app-engine-card`）、`AppShell.tsx:148`（`.app-statusbar`）、`OverviewPage.tsx:907`。 |
| **04** | **窗口尺寸与网格密度脱节** | 15px 膨胀字号撞上 10 列高密度表格，导致 1280 宽度下不得不靠 `@media (max-width: 1279px)` 隐藏 4 列，后来又把默认窗口改成 `1360×860` 临时救火，缺乏一套自洽的标准尺寸契约。 | `desktop/src/main/index.ts:138`（`1360×860`）、`global.css:938`（`--app-table-cols`）、`global.css:989`（`max-width: 1279px` 砍列）。 |
| **05** | **配色语义混用与幽灵变量越界** | 同一页面内蓝色（`--color-accent`）既当可点按钮、又当只读进度条、还当注释左边框；6 组未定义 CSS 变量回退到亮色硬编码（`#fff`、`#2563eb`、`#d4d4d8`），在深色模式下直接破相。 | `global.css:1980-2830`（`--color-surface`、`--color-primary` 未在 `tokens.css` 定义）、`ui.css:35-40` 与 `global.css:554` 样式互搏。 |

---

## 1. 标准窗口尺寸规范（Standard Window Dimensions）

用户明确要求：**“找到一个标准尺寸，作为默认尺寸。”**

作为 macOS 桌面应用（Electron + Aqua HIG），窗口尺寸绝不能为了塞下被错误放大的 15px 字体而盲目撑大到 `1360×860`（在 13 寸 MacBook Air 1440×900 逻辑分辨率下，860px 高度加上 macOS 菜单栏与 Dock 会直接顶满甚至被系统强行夹取）。

### 1.1 标准尺寸选型论证

| 尺寸档位 | 推荐数值（外框 Bounds） | 适用硬件与设计依据 | 渲染区净画布（扣除 224px 侧栏 / 52px 顶栏） |
| :--- | :--- | :--- | :--- |
| **默认标准尺寸（Default）** | **`1280 × 800`** | **16:10 黄金桌面比例**。完整适配 13" / 14" / 16" MacBook 全系屏幕（留有优雅桌面呼吸边），也是 Apple HIG 与 Stitch 设计系统的基准画布。 | 净宽 **`1056px`**（减去左右 24px 内边距后，内容区轨道净宽 **`1008px`**），净高 **`748px`**（去掉冗余底栏后）。 |
| **最小紧凑尺寸（Min Size）** | **`1024 × 680`** | PRD 验收矩阵下限。支持分屏吸附与小屏设备，触发响应式双列折行与次要列折叠。 | 净宽 **`800px`**（内容轨道 **`752px`**），净高 **`628px`**。 |
| **宽屏上限约束（Max Canvas）** | **内容最大宽 `1320px`** | 27" 4K/5K 外接显示器全屏时，防止两列卡片或键值表被拉成跨越半米长的“面条行”。 | 超出 `1320px` 后 `.app-canvas` 居中留白。 |

### 1.2 为什么 `1280 × 800` 在修正字号后能完美装下 10 列节点表？

此前之所以在 `1280px` 下显得局促、不得不把窗口撑到 `1360×860`，纯粹是因为表头和单元格都被强行设成了 `15px`。当回归 macOS 标准字号（正文 `13px` / 辅助与等宽数据 `12px` / 表头与徽标 `11px`）后，在 **`1280 × 800`** 标准窗口下的 `1008px` 内容轨道内，10 列节点表可以做到 **零横向滚动、零截断、全列同屏展示**：

```text
1280px 窗口 -> 减去 224px 侧栏 -> 减去 2×24px 画布边距 -> 减去 2×16px 卡片内边距 = 976px 表格可用净宽
10 列黄金配比（总固定宽 596px + 9×8px 间距 = 668px，剩余 308px 全部交给节点名与出口 IP）：
[勾选 28px] [节点名 minmax(180px, 1.6fr)] [协议 56px] [出口IP minmax(120px, 1fr)] [Google 68px] [AI三项 84px] [纯净分 68px] [速度 68px] [状态 64px] [操作 72px]
```

### 1.3 代码落点建议（`desktop/src/main/index.ts:138-150`）

```ts
const STANDARD_WINDOW_WIDTH = 1280
const STANDARD_WINDOW_HEIGHT = 800
const MIN_WINDOW_WIDTH = 1024
const MIN_WINDOW_HEIGHT = 680

const width = Math.min(STANDARD_WINDOW_WIDTH, Math.max(MIN_WINDOW_WIDTH, workAreaSize.width - 64))
const height = Math.min(STANDARD_WINDOW_HEIGHT, Math.max(MIN_WINDOW_HEIGHT, workAreaSize.height - 64))
```

---

## 2. 字体格式与主次层级重构（Typography & Visual Hierarchy）

### 2.1 现状诊断：15px “大字报”是如何摧毁界面的？

在 macOS 原生规范与 `packages/ui/src/styles/tokens.css:54-62` 的原始定义中，Apple 采用的是 **`72 PPI` 逻辑点（`1pt = 1 CSS px`）**，即 macOS 标准正文 `13pt = 13px`，次级文本 `11pt = 11px`。

但在开发过程中（见 `global.css:79-105` 与 `:4520/:4797` 注释），曾发生过一次**严重的跨平台单位换算事故**：将 `11pt` 按 Windows/Web 印刷公式 `11 × 96 / 72 = 14.67px` 换算，进而用页面作用域选择器（`.app-page--t13-text` / `.app-page--t14-text` / `.app-page--t15-text`）将几乎所有元素一刀切写死为 `15px`：

1. **视觉完全扁平化**：在 `NodesPage.tsx:788-799` 中，第一行主节点名 `.app-node-name` 是 `15px`，第二行灰色接入点域名 `.app-node-endpoint`（`catnet-hk.kunlun04dns.com:28001`）**也是 `15px`**！两行一样大的字叠在一起，次行域名甚至比主节点名更长、更抢眼。
2. **徽标与胶囊巨型化**：`.app-ai-badge`（`GPT / CLD / GEM`）和 `.app-tag`（`SS / VMess / 漂移`）本该是精致的 `11px` 辅助标签，被强抬到 `15px` 后，3 枚 AI 徽标在 92px 列宽里放不下，被迫折成两行（两枚一行、第三枚掉到下一行），直接把表格行高撑得参差不齐。
3. **卡片标题与表格正文倒挂**：卡片标题 `.ui-card__title` 在作用域里被覆盖成 `15px`（`global.css:4010/4591/4862`），与卡片内部的表格文字、按钮文字完全同大，标题失去了统领卡片的视觉锚点作用。

### 2.2 重构后的 6 级字体与排版主次规范（macOS HIG + 中文屏显优化）

必须**废除 `.app-page--t13/14/15-text :is(...) { font-size: 15px }` 的粗暴一刀切**，恢复并严格执行以下 6 级主次阶梯：

| 层级代号 | 角色定义 | 字号 / 行高 | 字重 (`font-weight`) | 字体族 (`font-family`) | 颜色 Token | 适用范围 |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **L1 · Display Metric** | 核心 KPI 大数字 | `26px` / `1.15` | `600 (Semibold)` | `--font-mono` (`tabular-nums`) | `--color-text-primary`（或语义墨色） | 概览 4 张 MetricCard 主数值、报告 6 项 KPI 主数值、推荐卡综合得分 |
| **L2 · Page / Sheet Title** | 窗口/抽屉/弹窗主标题 | `16px` / `1.25` | `600 (Semibold)` | `--font-display` | `--color-text-primary` | 顶栏当前页标题 `.app-titlebar__title`、抽屉标题 `.app-drawer__title`、Modal 标题 |
| **L3 · Card Title** | 卡片/区块主标题 | `14px` / `1.3` | `600 (Semibold)` | `--font-ui` | `--color-text-primary` | `.ui-card__title`、设置分组小标题 `.app-subhead`、抽屉分组标题 |
| **L4 · Primary Body** | 核心业务主文本 | `13px` / `1.45` | `500 (Medium)` 为主，`400` 为辅 | `--font-ui` | `--color-text-primary` | 侧栏导航、按钮文案、主节点名称 `.app-node-name`、表单项值、Banner 标题 |
| **L5 · Secondary / Telemetry** | 次级正文与表格遥测数据 | `12px` / `1.4` | `400 (Regular)` / 关键值 `600` | IP/延迟/端口用 `--font-mono` (`tabular-nums`)；说明用 `--font-ui` | 数据用 `--color-text-primary`；说明用 `--color-text-secondary` | 表格常规单元格（出口 IP、延迟、速度、时间）、表单标签 `.app-form-label`、卡片必要副标题 |
| **L6 · Caption / Badge** | 表头、徽标与次行附注 | `11px` / `1.35` | 表头/徽标 `600`；附注 `400` | `--font-ui` / 徽标用 `--font-mono` | `--color-text-secondary` / `--color-text-tertiary` | 表格列头 `.app-table__head`、状态胶囊 `.ui-status`、AI 徽标 `.app-ai-badge`、节点次行域名 `.app-node-endpoint`、KPI 脚注 |

### 2.3 字体格式（主次对比）的 4 条铁律

1. **“字号拉开 + 字重拉开 + 灰度拉开”三合一**：
   - 错误示范（现状）：主节点名 `15px / 600 / #1d1d1f` + 次行接入点 `15px / 400 / rgba(60,60,67,0.74)` —— 仅靠轻微字重和灰度，视觉上完全粘连。
   - 正确规范：主节点名 `13px / 600 / --color-text-primary` + 次行接入点 `11px / 400 / --font-mono / --color-text-tertiary` —— 字号差 2px、字体族区分（中文 UI vs 等宽域名）、明度差两档，一眼分清主次。
2. **凡数字必等宽（Tabular Numerals）**：
   - 所有 IP 地址、端口号、`ms` 延迟、`Mbps` 速率、百分比、评分、时间戳、任务 ID（`#R-1042`），必须强制挂载 `.mono`（`font-family: var(--font-mono); font-variant-numeric: tabular-nums;`），且**数值与单位做字号/颜色分离**（例如 `43` 用 `12px Semibold 主色`，后面的 `ms` 用 `11px Regular 次级色`）。
3. **表头永远比表体小一号、重一档**：
   - 表格列头 `.app-table__head` 固定为 `11px`、`font-weight: 600`、`color: var(--color-text-secondary)`，高度 `28px`；表体行 `.app-table__row` 固定为 `12px/13px`，单行高度 `36px`，双行（节点表）高度 `44px`。
4. **胶囊与徽标严禁换行**：
   - `.app-ai-badge` 恢复 `11px`、`padding: 2px 5px`，3 枚徽标（`GPT` `CLD` `GEM`）总宽仅 `~102px`，在单行内水平对齐排列，彻底消灭“两枚在第一行、一枚掉到第二行”的错位怪象。

---

## 3. 冗余副标题与“自证式”文案清理清单（Decluttering Copy & Subtitles）

用户一针见血地指出：**“没必要的副标题、字体格式分清主次什么的，也是要调整的。”**

当前界面最大的视觉噪音来源，是**四层标题/副标题嵌套**加上**随处可见的“工程师防御性免责声明”**。用户使用工具是为了看节点通不通，不是为了每翻一页都读一遍“本页不做演示数据、不伪造分数、来自 SQLite”。

### 3.1 全局结构级删减（立竿见影减少 35% 视觉噪音）

| 位置 | 当前代码与表现 | 审查裁决 | 调整方案 |
| :--- | :--- | :--- | :--- |
| **1. 顶栏副标题**<br>`AppShell.tsx:55`<br>`.app-titlebar__subtitle` | 顶栏左侧在页面名旁显示 `· 全部结论一屏读完`、`· 订阅与节点的唯一总账` 等口号式副标题。 | **全部删除** | 顶栏左侧只保留干净的 `16px Semibold` 页面主标题（如 `概览`、`节点管理`）。Stitch 原始设计稿（`01_overview.png`、`13_nodes_list.png`）顶栏从来没有这串副标题。 |
| **2. 画布顶部 PageHeader 长句**<br>`PageHeader.tsx:30`<br>`OverviewPage.tsx:663` 等 | 7 个一级页面的 `PageHeader` 都在画布第一行放了一句长达 30~40 字的“产品说明书”（如“打开应用先看全局：节点规模、AI 可用性、延迟与推荐结论。所有数字都来自本机真实数据。”）。 | **全部删除或收纳** | 1) 将页面级操作按钮（如“刷新数据”、“订阅管理 / 导入订阅”、“7天/14天/30天”）**上移至 52px 顶栏右侧**，或保留紧凑工具条；<br>2) 彻底移除 7 个页面顶部冗余的 `description` 长句，让核心 KPI 卡片与过滤栏直接贴顶展开，首屏垂直有效面积瞬间增加 `44px`。 |
| **3. 卡片副标题（`Card subtitle`）**<br>全站 28 处 `<Card subtitle="...">` | 几乎每张 `<Card>` 都硬塞了一句 `subtitle`，其中 70% 是对标题的同义反复或底层技术解释。 | **砍掉 75%，只留动态数据摘要** | **保留准则**：只有包含**动态统计/当前作用范围**的副标题才保留（并移至 Card Header 右侧作为 meta 标签）；所有解释“这张卡是什么/不做假数据”的静态副标题全部删除（详见 3.2 逐页清单）。 |
| **4. 蓝色竖线开发注释（`.app-dev-note`）**<br>全站 10+ 处 | 卡片底部频繁出现带 `2px solid var(--color-accent)` 蓝色左边框的段落，写着“分母是 total，已完成数是 completed”、“缺失的日期不补点”等开发口径。 | **降级或移入 `?` Tooltip** | 1) 取消刺眼的 `2px` 亮蓝左边框（它把页面最底部的注脚变成了视觉焦点！）；<br>2) 80% 的口径说明移入卡片标题旁的 `<IconInfo />` 悬浮提示（Tooltip）中，界面默认不露。 |

### 3.2 逐页“冗余副标题 & 啰嗦文案”精准手术表

#### A. 概览页（`frontend/src/pages/OverviewPage.tsx`）
- **删** `PageHeader description`（`:663`）：`“打开应用先看全局：节点规模、AI 可用性、延迟与推荐结论。所有数字都来自本机真实数据。”` → **直接删除**。
- **改** `近 7 天平均延迟趋势` 卡片（`:753`）：`subtitle="按天的全量节点平均延迟（RTT ms）"` → 改为卡片右上角轻量标签 `RTT (ms)`，删除副标题行；删除卡片内 `:769` 的 `<p className="app-dev-note">当前 XXX ms</p>`（改为右上角主读数）。
- **改** `地区可用节点分布` 卡片（`:790`）：`subtitle="可用节点数前 6 的地区"` → 右上角显示 `Top 6 地区`；底部 `:829` `.app-dev-note` `“离岸骨干链路接入率...”` 简化为紧凑的一行底注 `接入率 XX%（可用 X / 总数 Y）`。
- **删** `Google 与 AI 服务可用矩阵` 卡片（`:843`）：`subtitle="Google / ChatGPT / Claude / Gemini"` → 下方列表第一列已经清清楚楚写着这四项名字，**副标题完全重复，直接删除**。
- **删/并** `本地引擎` 卡片（`:907`）：整张卡片与左下角侧栏引擎卡重复，且底部的 `.app-dev-note`（`:933` `“当前能力边界：订阅导入与节点管理...界面如实显示「—」。”`）完全是写给 QA 看的验收说明 → **整张卡片从概览页移除（或精简为顶栏 EnginePill 点击弹出的 Popover）**，将“Google 与 AI 服务可用矩阵”与“推荐节点 Top 3”并排置于第二行。
- **删** `推荐节点 Top 3` 卡片（`:944`）：`subtitle="按当前门槛筛出的综合分前三"` → **删除**。
- **删** `最近检查运行记录` 卡片（`:998`）：`subtitle="最近三次检查的通过率与耗时"` → **删除**。

#### B. 节点管理页（`frontend/src/pages/NodesPage.tsx`）
- **删** `PageHeader description`（`:439`）：`“订阅里的节点都在这本总账里：按来源分组，逐个看清接入点、出口与检查结论。”` → **直接删除**。
- **删** `全部节点` 外层 Card 的 `title` 与 `subtitle`（`:582-583`）：`title="全部节点" subtitle="列表字段全部来自本机数据库与检查结果；IP、延迟与 AI 状态要等检查跑完才会出现。"` → **极具破坏性的冗余**！参照 Stitch 基准稿 `13_nodes_list.png`，搜索过滤栏下方应直接是按订阅分组的表格卡片，不需要再用一个名叫“全部节点”的大白卡把所有分组包一层，更不需要解释“要等检查跑完才会出现”。

#### C. 检查任务页（`frontend/src/pages/RunsPage.tsx`）
- **删** `PageHeader description`（`:590`）：`“检查的发起、执行与追溯中心：跑到哪了、结果在哪看，都在这一页。”` → **直接删除**。
- **删** `待检查节点` 卡片副标题（`:654`）：`subtitle="节点全部来自本机数据库；没有节点就没有可检查的对象，不做演示数据。"` → **典型的工程师自证文案，直接删除**。
- **删** `当前任务` 卡片副标题（`:847`）：`subtitle="单任务串行 · 进度来自引擎的 SSE 事件流"` → 用户不需要知道什么是 `SSE 事件流`，**直接删除**。
- **删** `运行历史` 卡片副标题（`:994`）与底部 `.app-dev-note`（`:1159`）：`subtitle="历次检查的规模、结果与耗时；点一行看当时的证据。"` 及底部 `“中止的任务按实际完成的节点数记账：分母是 total，已完成数是 completed...”` → **全部删除**。

#### D. 趋势分析页（`frontend/src/pages/TrendsPage.tsx`）
- **删** `PageHeader description`（`:143`）：`“一个节点这几周稳不稳、IP 是不是被轮换，回看历史比看一次结果更可靠。”` → **删除**。
- **删** 4 张图表卡的技法副标题：
  - `Google 延迟趋势`（`:225`）：`subtitle="多线折线 · 末端标注节点短名"` → 用户看一眼就知道是折线图，**删除**。
  - `纯净分趋势`（`:242`）：`subtitle="按次评分 · 含当前门槛参考虚线"` + 底部 `.app-dev-note`（`:279`） → **删除副标题**，底部说明简化为一行 `11px` 灰色图注。
  - `下载速度对比`（`:285`）：`subtitle="横向条形图 · 未测速单独标注"` → **删除**。
  - `可用性热力图`（`:297`）：`subtitle="节点 × 日期 · 四档图例"` → **删除**。
  - 页面最底部 `.app-dev-note`（`:314` `“趋势全部聚合自本机真实检查历史：缺失的日期不补点...”`） → **删除**。
- **删** 图表底部可见的 `<figcaption className="app-chart__summary">`（`charts.tsx:246/299/381`）：当前每张 SVG 图表下方都把给屏幕阅读器准备的 `aria-label` 全文（如 `“Google 延迟趋势折线图。香港 01：3 个点，42–58ms；日本 01：3 个点...”`）直接渲染成了可见段落！这导致图表卡下方塞了一大坨机械拼接的文字。**必须加上 `.sr-only` 仅对读屏暴露，视觉上只保留清爽的 `.app-chart-legend` 图例**。

#### E. 节点推荐页（`frontend/src/pages/RecommendPage.tsx`）
- **删** `PageHeader description`（`:90`）：`“检查结论的兑现页：十几个候选里该固定哪几个当主力，以及每个分数是怎么算出来的。”` → **删除**。
- **精简** `当前门槛` Banner（`:99-109`）：将原本占满三行、带大段解释的 Info Banner，浓缩为参考稿 `05_recommend.png` 中的**单行紧凑过滤信息条（高度 `38px`）**：左侧显示 `当前门槛：AI ≥ 2/3 · 延迟 ≤ 300ms · 纯净分 ≥ 70 · 速度 ≥ 2 Mbps`，右侧直接放 `14 个达标` 与 `[调整门槛]` 按钮。
- **删** `未入选节点` 卡片副标题（`:310`）：`subtitle="每个未通过门槛的节点都给具体原因，不做黑箱淘汰"` → **删除**。

#### F. 配置导出页（`frontend/src/pages/ExportPage.tsx`）与设置页（`frontend/src/pages/SettingsPage.tsx`）
- **删** `ExportPage` 与 `SettingsPage` 的 `PageHeader description`（`ExportPage.tsx:355`、`SettingsPage.tsx:281`）。
- **删** 设置页 5 个表单 Tab 卡片的啰嗦副标题（`SettingsPage.tsx:327/354/375/399/437`）以及每个 Panel 底部的长篇 `.app-dev-note`（如 `settings-panels.tsx:161/224/307/480` 中动辄 150 字的段落），提炼为控件下方不超过 20 字的 `11px` 行内提示（`InlineNote`）。

---

## 4. 界面布局与空间架构重排（Layout & Spatial Architecture）

### 4.1 壳层（AppShell）减负：消除“三头同报”与“双导航抢位”

当前 `AppShell.tsx` 的壳层同时存在 **4 个外框区**（52px 顶栏 + 224px 左栏 + 主画布 + 40px 底栏），把主画布包围得严严实实：

1. **移除底部 40px 状态条（`.app-statusbar`，`AppShell.tsx:148-159`）**：
   - 底栏左边是 `引擎已就绪 v0.1.0`，右边是 `数据只在本机 · 不上传、不埋点`。
   - 引擎状态在左下角侧栏底部已经常驻展示；隐私声明只需在首检引导或“设置 -> 安全/关于”里写一次，不需要占用全站每一个页面宝贵的 `40px` 垂直高度！
   - **收益**：移除 `.app-statusbar` 后，在 `1280 × 800` 标准窗口下，主画布垂直可视高度从 `708px` 直接提升至 **`748px`**，表格每屏可多展示 1~2 行数据。
2. **统一引擎状态展示位（三选一，只留一处）**：
   - **保留**：左侧边栏底部的轻量状态胶囊（如 Stitch 稿 `01_overview.png` 左下角的 `● 内核运行中 v1.19.2`，高度压缩至 `36px` 单行）。
   - **移除**：顶栏右侧的 `<EnginePill />` 与刷新图标按钮（`AppShell.tsx:61-69`）。顶栏右侧腾出来给当前页面的核心业务动作（如“新建检查”、“导入订阅”）和深浅色切换。
3. **侧栏“新建检查”按钮归位**：
   - 当前侧栏导航下方悬空挂了一个小号 `新建检查` 按钮（`AppShell.tsx:96-105`），既不贴顶也不贴底，且 `.app-sidebar__actions .app-button` 选择器写错了类名（实际组件类名是 `.ui-button`，导致 `width: 100%` 根本没生效！见 `global.css:3083`）。
   - **整改**：要么使用 `block` 属性沉底放在侧栏引擎状态上方，要么按 Stitch 原稿放在右上角顶栏作为全局主 CTA。

### 4.2 关键页面布局重构方案

#### 1) 概览页（OverviewPage）：从“4 行 9 块碎片”收敛为“3 层黄金驾驶舱”
- **现状问题**：概览页垂直堆了 `PageHeader` + `FirstRunEntryBar` + `StaleBanner` + `4 张 KPI 卡` + `7天趋势 & 地区分布` + `AI 服务矩阵 & 本地引擎详情` + `推荐 Top3 & 最近运行记录`，一共 **7 层、10 张卡片**，且“近 7 天趋势”画成了水平进度条（`.app-dist`），与右边的“地区可用节点分布”长相一模一样，毫无趋势感。
- **重排方案（对齐 `01_overview.png`）**：
  - **第一层（核心指标，高 `88px`）**：4 张 `MetricCard` 等宽并排（节点总数 / AI 全可用节点 / 平均 Google 延迟 / 优质推荐节点）。脚注严格控制在单行 `11px` 以内（超长详细覆盖口径放 `title` 或悬浮气泡）。
  - **第二层（主视觉分析，高 `280px`，比例 `1.4fr : 1fr`）**：
    - 左卡：**近 7 天平均延迟趋势**（改用真正的轻量折线面积图 SVG，而非水平进度条）+ 下方内嵌 **Google / ChatGPT / Claude / Gemini 四项服务可用率紧凑条**；
    - 右卡：**地区可用节点分布（Top 6）** + **推荐节点 Top 3 紧凑榜单**（合并原第三行左卡，避免整页无限向下滚动）。
  - **第三层（底部通栏，高 `180px`）**：**最近检查运行记录（最近 3 次）**，5 列通栏展示，点击直达报告。
  - **彻底移除**概览页内的“本地引擎”大卡片（硬件/路径信息归入“设置 -> 运行参数”）。

#### 2) 节点管理页（NodesPage）：去掉套娃大卡，打造原生 `NSTableView` 质感
- **现状问题**：
  1. `<Card title="全部节点" subtitle="...">` 把整个节点列表套在一个大白卡里，白卡里面又有订阅分组头（`.app-table__group-head`），形成“卡中表、表中组”的笨重套娃；
  2. 节点单元格把“国旗 + 节点名 + 参数不完整标签 + 接入点域名”全塞在一个 `<span className="app-cell-ellipsis">` 里靠 `display: block` 换行，行高与对齐杂乱；
  3. 批量勾选后，页面顶部突然插入一条 `.app-batchbar`，同时下方“全部节点”卡片右上角又有一组 `检查所选（N） / 清除勾选` 按钮——**同一屏出现两组完全重复的批量操作按钮**！
- **重排方案（对齐 `13_nodes_list.png`）**：
  - **过滤工具栏（高 `44px`）**：左侧搜索框（`240px`）+ 订阅/地区/协议/AI状态 4 个紧凑下拉框（高 `28px`），右侧显示 `共 N 节点` 及主按钮 `检查所选 (N)`（消灭重复的 `.app-batchbar` 浮条，或让 batchbar 原位替换过滤栏右侧区域）。
  - **按订阅独立成卡（Grouped Inset Cards）**：去掉外层“全部节点”包装卡，每个订阅分组（如 `CatNet 主订阅`）自身是一张独立的圆角表格卡，分组之间留 `16px` 垂直间距，层次顿挫分明。

#### 3) 检查任务页（RunsPage）：收起常驻大表单，突出“当前进度 + 历史报告”
- **现状问题**：`RunsPage` 顶部常驻一张巨大的“待检查节点”卡片（含 264px 高的节点复选框列表 + 检查范围/检查项/运行模式/下载量表单），导致用户每次进“检查任务”页看进度或查历史报告，首屏一大半都被这张发起表单占满，必须向下滚动才能看到运行历史和报告。
- **重排方案（对齐 `03_runs.png` & `11_sheet_new_run.png`）**：
  - **方案 A（推荐，原生 Sheet 模式）**：将“新建检查”的配置表单（范围、检查项、运行模式、测速开关）收进点击右上角 `[+ 新建检查]` 弹出的 **Modal Sheet**，页面主画布首屏直接展示“当前运行中任务进度卡”与“运行历史表 / 单次检查报告”。
  - **方案 B（若需保留页内表单以兼容现有 E2E 测试）**：将“发起检查”卡片改造为**单行紧凑水平控制条**（范围下拉 + 检查项胶囊多选 + 运行模式下拉 + `[开始检查]` 按钮同排），仅当范围选择“手动选择”时才展开节点勾选抽屉/折叠面板，平时高度从 `380px` 压缩至 `64px`。

#### 4) 节点推荐页（RecommendPage）：Top 3 卡片做减法，六维纯净度移入折叠/弹层
- **现状问题**：推荐页的 Top 3 卡片（`RecommendPage.tsx:190-244`）在一张 `280px` 宽的窄卡里塞入了：排名+标题、IP+协议、综合分、**4 条维度进度条（每条还带一句话解释）**、4 枚属性胶囊、有限口径警告、**完整的 PurityBreakdown 六维扣分表（含 6 行明细 + 扣分原因列表 + 最终得分）**、以及底部的导出按钮！这导致每张 Top 3 卡片高达 **`580px`**，文字密密麻麻，完全失去了“Top 3 荣誉卡片”的精致感。
- **重排方案（对齐 `05_recommend.png`）**：
  - Top 3 卡片只展示：**排名徽章** + **节点名 & 出口 IP** + **`28px` 大号综合分** + **2×2 紧凑四维进度条（AI / 延迟 / 纯净度 / 速度，去掉每条下方的长句 detail）** + **核心标签胶囊** + **全宽主按钮 `[导出此节点配置]`**。
  - `<PurityBreakdown />` 六维详细扣分账单改为点击“纯净分”标签或“查看评分拆解”时**按需展开（Accordion / Popover）**，让 Top 3 卡片高度控制在优雅的 `260px` 以内。

---

## 5. 配色体系与视觉质感作为设计指导（Color System & Visual Polish）

### 5.1 立即修复的 6 个“幽灵 CSS 变量”（深色模式破相根源）

在 `frontend/src/styles/global.css` 的 M4（推荐/导出）与 f623（节点抽屉/右键菜单）段落中，使用了大量**从未在 `tokens.css` 中定义过的变量名**。在除概览/节点页之外的页面（或全局浮层）中，它们会直接回退到硬编码的浅色 Tailwind 颜色或失效透明，造成深色模式下出现刺眼的白底、浅灰边和荧光蓝：

| 违规未定义变量 | 出现位置（`global.css`） | 当前错误回退值 | 正确标准 Token 映射 |
| :--- | :--- | :--- | :--- |
| `var(--color-surface, #fff)` | `:2132`, `:2656`, `:2697`, `:2723` | `#fff`（深色下抽屉/菜单变纯白！） | `var(--color-bg-card)` |
| `var(--color-surface-raised)` | `:2000`, `:2142` | 无回退（代码块与评分轨背景透明！） | `var(--color-bg-inset-strong)`（轨）/ `var(--color-bg-inset)`（代码块） |
| `var(--color-surface-muted)` | `:2505`, `:2674`, `:2987` | `rgba(0,0,0,0.03)`（深色下看不见） | `var(--color-bg-hover)` 或 `var(--color-bg-inset)` |
| `var(--color-border, #d4d4d8)` | `:2130`, `:2140`, `:2503`, `:2623`, `:2654`, `:2724`, `:2749`, `:2792`, `:2828`, `:2978` | `#d4d4d8`（深色下出现亮灰粗边） | `var(--color-border-hairline)` |
| `var(--color-primary, #2563eb)` | `:2631`, `:2763`, `:2766`, `:2827` | `#2563eb`（脱离 Aqua 蓝体系） | `var(--color-accent)`（填充） / `var(--color-link)`（文字与细线） |
| `var(--color-text)` / `var(--color-text-muted)` | `:1993`, `:2013`, `:2018`, `:2044`, `:2072`, `:2082`, `:2114`, `:2143` | 无回退（继承父级，深浅色层级丢失） | `var(--color-text-primary)` / `var(--color-text-secondary)` |

### 5.2 色彩克制与语义解耦（告别“满屏乱闪的蓝与橙”）

1. **品牌蓝（`--color-accent`）只做三件事**：
   - 页面唯一的主操作按钮（`.ui-button--primary`）；
   - 侧栏当前激活导航项的图标与指示点（`.app-nav__item.is-active`）；
   - 表单控件的激活态（Checkbox / Switch 选中、Input Focus 环）。
2. **数据可视化与进度条按“健康度”着色，不再全用品牌蓝**：
   - 纯净分进度条（`.app-purity-bar > span`）、推荐四维进度条（`.app-dimension__fill`）、7 天延迟条（`.app-dist__bar > span`）目前全部涂成了 `--color-accent` 亮蓝色，导致用户分不清哪条是按钮、哪条是数据，也看不出分数好坏。
   - **配色指导**：
     - 优（纯净分 `≥ 70` / 延迟 `< 150ms`）→ 使用柔和翡翠绿 `var(--color-success)`；
     - 良/中（纯净分 `50–69` / 延迟 `150–300ms`）→ 使用琥珀橙 `var(--color-warning)`；
     - 差（纯净分 `< 50` / 延迟 `> 300ms`）→ 使用珊瑚红 `var(--color-danger)`；
     - 中性对比条（如地区节点数、下载速度）→ 使用低饱和度的 `color-mix(in srgb, var(--color-accent) 72%, var(--color-bg-inset-strong))`。
3. **表面材质（Surface Hierarchy）的 4 层景深纪律**：
   - **第 0 层（Window 底）**：`--color-bg-window`（浅 `#F5F5F7` / 深 `#1C1C1E`）。注意：去掉 `global.css:472` 中 `.app-main` 顶部的 `radial-gradient(1200px 480px at 50% -240px, var(--color-accent-soft), transparent 70%)` 蓝光晕——那是 Web 营销落地页的套路，会让 macOS 原生工具的灰底显得发脏。
   - **第 1 层（Sidebar / Toolbar 毛玻璃）**：`--color-bg-sidebar` / `--color-bg-toolbar` + `backdrop-filter: blur(24px) saturate(180%)` + `0.5px` 发丝分割线。
   - **第 2 层（Card 容器）**：`--color-bg-card`（浅 `#FFFFFF` / 深 `#26262A`），圆角统一 `10px`，边框 `0.5px solid var(--color-border-hairline)`，阴影收敛为极轻的原生卡片投影 `0 1px 2px rgba(0,0,0,0.03)`（砍掉原本 `0 6px 18px` 的重浮空阴影，避免多卡并列时阴影互相叠加显脏）。
   - **第 3 层（Inset 内嵌槽）**：`--color-bg-inset`（浅 `#F0F0F4` / 深 `#2C2C30`），**仅用于** SegmentedControl 滑轨、表头底色、代码块背景。**严禁在 Card 内部再套带边框的 Inset 子卡片**（如概览和设置页的 `.app-stat-card` / `.app-kpi` 应去掉外边框，改用纯净的留白或细分割线）。

---

## 6. 架构师协同审查：CSS 工程化清理路线（Senior Frontend Engineer Review）

从 20 年前端架构师视角审视，当前 UI “改一处乱三处”的工程根源在于 **样式架构失控**：

1. **`global.css` 单文件膨胀至 4,910 行，存在“四层套娃覆盖”**：
   - 第 1 层：`packages/ui/src/styles/tokens.css`（182 行，生成文件）+ `ui.css`（811 行）；
   - 第 2 层：`global.css` 前 3,490 行的基础布局与 M1–M5 增量补丁；
   - 第 3 层：`global.css:79-135` 与 `:3493-3715` 的 Task 12 / Task 16R / P2 全局覆盖；
   - 第 4 层：`global.css:3717-4910` 的 `.app-page--t15-text`、`.app-page--t14-text`、`.app-page--t13-text` 三个页面级巨型 `:is(...)` 覆盖块（超过 1,200 行！）。
2. **源码级正则测试锁死了历史补丁（重构时必须同步更新）**：
   - `frontend/src/pages/overview-page.test.tsx:1803-1940`、`runs-page.test.tsx:931-990`、`export-page.test.tsx:1225-1470` 中，直接用 `readFileSync('frontend/src/styles/global.css')` 和正则表达式断言了 `.app-page--t13-text` / `t14` / `t15` 的存在及 `font-size: 15px`。
   - **工程建议**：在执行本次 UI 美化与字号重构时，必须将这三处测试中的“15px 源码字符串断言”同步更新为新的设计系统 Token 契约断言，从而彻底卸下历史包袱，将 `global.css` 从 4,910 行精简回 1,800 行以内的干净架构。
3. **Ant Design 与自研 `@ipcheck/ui` 混用边界**：
   - 目前 `first-run-guide.tsx` 引入了 `antd` 的 `Steps / Tabs / Alert / Button / Input`，而主界面使用 `@ipcheck/ui`。应保持“主界面 100% 纯净 `@ipcheck/ui` Aqua 组件、不向主界面扩散 `antd` 组件”的架构纪律，避免两套组件库的边距和动效打架。

---

## 7. 分阶段落地执行清单（Actionable Roadmap）

为确保重构过程零回归、可验证，建议按以下 **3 个原子批次（Phases）** 推进代码落地：

### Phase 1：立规矩 — 定锚标准窗口、修复幽灵颜色、建立 6 级字体阶梯（最高优先级）
- [ ] **1.1 锁定标准窗口尺寸**：修改 `desktop/src/main/index.ts:138-150`，将默认窗口定为 **`1280 × 800`**（最小 `1024 × 680`），画布最大宽 `--layout-content-max: 1320px`。
- [ ] **1.2 清理幽灵颜色变量**：在 `global.css` 顶层补齐或直接替换 `--color-surface`、`--color-surface-raised`、`--color-surface-muted`、`--color-border`、`--color-primary`、`--color-text`、`--color-text-muted` 7 个幽灵变量，消除 `.app-main` 顶部蓝光晕，收敛 `--shadow-card`。
- [ ] **1.3 废除 15px 一刀切，落地 6 级字号主次**：
  - 将基准字号恢复为 macOS 黄金阶梯：`--text-metric: 26px`、`--text-section: 16px`、`--text-card-title: 14px`、`--text-body: 13px`、`--text-body-sm: 12px`、`--text-caption: 11px`、`--text-micro: 11px`；
  - 移除 `.app-page--t13/14/15-text` 下把表头、徽标、次行域名、按钮全部拉平为 `15px` 的 `:is(...)` 覆盖块，同步更新 `overview-page.test.tsx`、`runs-page.test.tsx`、`export-page.test.tsx` 中的 CSS 源码断言。

### Phase 2：做减法 — 砍掉冗余壳层、副标题与自证式开发注释
- [ ] **2.1 壳层瘦身（`AppShell.tsx`）**：
  - 移除底部 40px `.app-statusbar`；
  - 移除顶栏 `.app-titlebar__subtitle` 副标题与重复的 `<EnginePill />`，引擎状态统一由侧栏左下角精致状态卡承载；
  - 修复 `.app-sidebar__actions` 内按钮宽度样式。
- [ ] **2.2 页面与卡片文案减负（7 大页面）**：
  - 移除全部 7 个页面 `PageHeader` 的长句 `description`，将右侧 `actions` 与顶部紧凑对齐；
  - 按 **第 3.2 节清单** 清理 20+ 处同义反复的 `<Card subtitle="..." />` 与刺眼的蓝线 `.app-dev-note`；
  - 为 `charts.tsx` 中的 `<figcaption className="app-chart__summary">` 加上 `.sr-only`，消除图表下方的机械文本堆砌。

### Phase 3：精重排 — 核心页面布局与表格密度优化
- [ ] **3.1 概览页（`OverviewPage.tsx`）**：移除冗余的“本地引擎”大卡片，将“服务可用矩阵”与“推荐节点 Top 3”并排，恢复首屏三层清爽驾驶舱结构。
- [ ] **3.2 节点管理页（`NodesPage.tsx`）**：去掉最外层“全部节点”套娃 Card，按订阅分组独立成卡；合并重复的批量操作条；在 `1280 × 800` 标准窗口下恢复 10 列完整同屏展示（无需在 1279px 砍掉 4 列），节点名（`13px Semibold`）与次行接入点（`11px Mono Tertiary`）主次分明，3 枚 AI 徽标单行对齐。
- [ ] **3.3 节点推荐与检查任务页（`RecommendPage.tsx` / `RunsPage.tsx`）**：将推荐页 Top 3 卡片内的六维 `<PurityBreakdown />` 改为默认折叠/点击展开；将推荐门槛 Banner 压为单行信息条；将检查任务页的“发起检查”区域收敛为紧凑水平工具条或弹窗。
