# IPCheck 0.1.0 前端 UI 与用户场景补充审查

**审查日期：** 2026-12-02　　**关联：** [首轮独立审查](opencode-review-2026-12-02.md)　　**结论：** 七页可见与可点击覆盖已补齐；首检和导出反馈仍有应在发布前关闭的交互缺陷。

在 Windows 真正的 Electron 窗口中，从全新配置开始，用鼠标和键盘走完「一条订阅成功、一条失败 → 略过失败项 → 检查完成 → 进入系统」。未预置完成状态或强制关遮罩。进入系统后，通过侧栏和主题按钮取得 **七页 × 明暗 × 默认/最小窗共 28 张无遮挡截图**。节点搜索与详情、手动检查和报告、趋势选择、推荐到导出、设置页签等均有实际操作记录。业务数据和响应全部来自隔离夹具，实际操作的是当前 Electron 构建。

| 首轮问题 | 补审结果 |
| --- | --- |
| **04 · 截图被首检遮住** | **实机覆盖已补齐。** 28 个样本均从可命中的侧栏链接进入，目标页标题、当前导航、主题和页面截图一致；遮罩已退出。首轮的 `pnpm smoke` 自动门禁没有改动或重跑，仍不能替代此矩阵。 |
| **13 · 首检部分失败弹窗键盘焦点** | **实机确认。** 两次独立窗口均复现：正向 Tab 连续停在右上角关闭图标，反向 Tab 可到「略过失败项，继续检查」。Escape 关层后焦点落到 `body`。Chromium AX 树确认两个中文操作都存在，关闭按钮的可访问名为英文 `Close`。详见 UI-S01。 |
| **16 · 首检入口和提交前提示** | **实机确认。** 首次启动没有「稍后再说」，Escape 不退首检。部分导入成功时，点击文字明确的「略过失败项，继续检查」立即提交全部可用节点检查，未经过设计稿的范围/预计耗时确认屏；范围、检查项和关闭测速在提交后才完整显示。详见 UI-S02。 |

## 1. 发现及验收标准

优先级沿用首轮：P1 影响关键任务、结果可信度或键盘操作；P2 为有替代路径的可用性和呈现问题。本轮新增或复证 **4 项 P1、6 项 P2**，没有新增独立 P0。以下的 4xx/5xx、检查结果和 YAML 均为夹具输入，结论针对前端对这些状态的处理。

### UI-S01 · P1 · 部分导入失败弹窗的正向 Tab 卡在关闭图标

- **场景与复现：** 新用户在首检填两条合成链接，一条成功、一条返回 422。弹出「部分订阅没有导入成功」后，不点击弹窗内部，连续按三次 Tab。再按 Shift+Tab、Tab、Escape。另一隔离配置重复了同样场景。
- **证据：** [弹窗初始](opencode-ui-evidence-2026-12-02/focus-g07-partial-modal.png)｜[正向 Tab 回到关闭图标](opencode-ui-evidence-2026-12-02/focus-g08a-forward-focus-close.png)｜[Escape 后仍在导入页](opencode-ui-evidence-2026-12-02/focus-g09-partial-escape-closed.png)；[焦点与 AX 数据](opencode-ui-evidence-2026-12-02/focus-observations.json) 的 `guidePartialFocus`、`partialAx` 和 `guidePartialEscape`。弹窗自动焦点为 `Close`，三次正向 Tab 之后仍是 `Close`；反向可到继续按钮，从那里正向再回关闭按钮。关闭后等待动画仍在 `body`。外层 Tab 处理和独立 Modal 的交互值得对照 `frontend/src/components/first-run-guide.tsx:463`、`:1228`。
- **影响：** 键盘用户无法按通常顺序到达「重新编辑」，尝试继续或返工时可能误关闭对话框。英文关闭名影响中文读屏体验。本轮主链在记录键盘缺陷后用可见鼠标按钮继续。
- **建议与验收：** 只由顶层模态约束焦点，初始聚焦合适的非提交操作。正向与反向键盘均可遍历关闭、重新编辑、继续检查，Enter/Space 能激活当前动作；Escape 只关内层并归还给「下一步」或有意义的错误行。关闭控件有中文可访问名，外层表单不接受焦点。用 Chromium AX 和目标平台读屏各复验。

### UI-S02 · P1 · 首检无法暂缓；提交前没有确认范围与成本的环节

- **场景与复现：** 全新配置启动，按 Escape，再看页脚和背景导航。部分成功时点「略过失败项，继续检查」；单条成功场景点「下一步」。
- **证据：** [首次页脚](opencode-ui-evidence-2026-12-02/g01-fresh-guide.png)｜[Escape 后](opencode-ui-evidence-2026-12-02/g02-escape-stays.png)｜[继续检查前](opencode-ui-evidence-2026-12-02/g07-partial-modal.png)｜[提交后才显示默认范围](opencode-ui-evidence-2026-12-02/g10-guide-progress.png)。页脚仅「关闭窗口」「下一步」，背景导航为 `inert`。夹具轨迹显示继续前检查 POST 为 0，继续后为 1，范围 `all`、检查项 AI/流媒体/纯净度、测速 `false`、增量模式。单条成功也直接创建。PM `07-设计图/83_guide_panel_step1.png` 有取消，`86_guide_panel_scope.png` 在「开始体检」前显示范围和预计耗时；此处记录交互差异，未点击首检「关闭窗口」验证退出和重开行为。
- **影响：** 新用户不能先进入工作台了解工具；继续语义没有说明将覆盖所有可用节点，也来不及核对检查项目和预计等待。默认关闭测速降低了流量负担，不能代替事前告知。
- **建议与验收：** 由产品确认是否允许暂缓，采用暂缓时入口须在首检内可见、键盘可达，概览保留恢复入口；如保留强制引导，明确说明关闭和稍后恢复的后果。提交前显示本次范围、节点数、默认项目、测速开关及耗时/流量口径，清晰标明发起动作。只有确认发起后才创建一次检查；返回、重新编辑或暂缓不创建任务。

### UI-S03 · P1 · 首检显示完成，进入概览仍展示检查前的空数据

- **场景与复现：** 从空白配置完成引导，结果页显示检查 6 个、正常 4 个、可推荐 4 个。点「进入系统」，留在概览等待 2.2 秒；再点「刷新数据」。两次独立配置都观察到进入概览后先显示旧统计，第二次还实测了等待和刷新。
- **证据：** [步骤 3 成功统计](opencode-ui-evidence-2026-12-02/focus-g13-guide-result.png)｜[进入后等待仍未检测](opencode-ui-evidence-2026-12-02/focus-g15-overview-after-wait.png)｜[刷新后取得结果](opencode-ui-evidence-2026-12-02/focus-g16-overview-after-refresh.png)。`qa-run-1` 已收到 SSE `finished/done`；进入后概览仍把 6 个节点列为「未检测」，推荐和运行记录为空。手动刷新后显示 4 可用、2 异常和本次运行。
- **影响：** 首次拿到结论后立即看到相反状态，用户可能怀疑结果丢失或再跑一次任务。这里只证实当前合成链上的刷新缺口，不说明真实结果未落盘。
- **建议与验收：** 在首检终态推动概览的运行历史、最新结果及推荐查询更新，期间明确显示同步状态。首检完成→进入系统后，概览无需手动刷新即可出现同一运行和对应节点统计；如果读取失败，有可见重试而不是「等待首次检查」。

### UI-S04 · P1 · 最小窗的导出失败提示出现在操作位置之外

- **场景与复现：** 在 1024 × 680 外框的深色窗口，从推荐卡导出第一个节点。保留占位凭据，切到「仅代理节点」，向下到「配置预览」，点击「生成并下载」。夹具固定返回 500，仍留在预览区观察，不先切页。
- **证据：** [操作后用户视野](opencode-ui-evidence-2026-12-02/u16-export-write-failure.png)｜[切到历史后可见顶部提示](opencode-ui-evidence-2026-12-02/u17-export-history-empty.png)。失败时主区纵向滚动位置为 1023 px，视野中只保留绿色「结构校验通过」和原按钮。失败信息在页顶蓝色「操作结果」中，切导出历史后方进入视野；列表仍为零。关联 `frontend/src/pages/ExportPage.tsx:309`、`:373`、`:658`。
- **影响：** 明确失败没有就近反馈，用户容易以为已保存或重复点击。此处复现的是前端反馈位置和语义，与首轮 Windows 写入权限失败的后端成因分开验收。
- **建议与验收：** 在生成/下载按钮附近呈现可见且可播报的失败状态，区分「预览校验通过」和「未保存」，保留草稿和可执行下一步。默认与最小窗在点击后无需滚回顶部即可看到错误，历史无伪记录；成功时说明已保存并可定位文件。

### UI-S05 · P2 · 趋势读取失败，无缓存时冒充空态，有缓存时无反馈

- **场景与复现：** 夹具已有完成结果，隔离配置从首次启动起令检查历史的 GET 返回 500，首检 POST 和 SSE 正常。完成首检后从侧栏打开趋势分析。解除故障并离开、重进；另在已看过趋势的窗口触发背景刷新失败。
- **证据：** [无缓存时的 500](opencode-ui-evidence-2026-12-02/cold-retry-t01-trends-cold-500.png)｜[恢复后返回同页](opencode-ui-evidence-2026-12-02/cold-retry-t02-trends-after-return.png)｜[有缓存时的 500](opencode-ui-evidence-2026-12-02/u25-trends-read-error.png)；[无缓存重现请求记录](opencode-ui-evidence-2026-12-02/cold-retry-observations.json)。无缓存时提示「还没有可对比的节点」并要求先跑检查，无读取错误或重试；已缓存时本轮仍看到旧图，但首屏没有刷新失败提示。关联 `frontend/src/pages/TrendsPage.tsx:53`、`:61`、`:170`。
- **影响：** 已有历史的用户可能误以为没有数据而重跑；已有图表的用户不知道数据未更新。
- **建议与验收：** 分别呈现加载、成功为空、读取失败和旧数据。无缓存的 500 给页内重试，不提示先检查；有旧图时显示上次有效数据及更新失败提示，恢复后同页更新。

### UI-S06 · P2 · 「新建检查」仅跳任务页，最小窗查看历史要先越过常驻表单

- **场景与复现：** 最小窗从概览点侧栏「新建检查」，再尝试找到之前的报告。任务页无 Sheet，先显示待检查节点表单和任务卡，历史位于首屏以下。向下到历史后「查看报告」可点，并能滚到报告；另在发起表单点全选与测速，提示 6 × 10 MB，再关闭测速并发起成功。
- **证据：** [最小窗任务首屏](opencode-ui-evidence-2026-12-02/m-minimum-dark-runs.png)｜[侧栏入口后的页面](opencode-ui-evidence-2026-12-02/u05-new-check-entry.png)｜[测速预算](opencode-ui-evidence-2026-12-02/u06-run-estimate.png)｜[历史报告](opencode-ui-evidence-2026-12-02/u08-report-open.png)。`/runs` 且无模态；最小窗主区可见高度 563 px，初始纵向内容 1085 px。对照 `PM_V0.1/07-设计图/03_runs.png` 和开发规划 UI-04，当前任务及历史优先级低于设计。
- **影响：** 查询历史和看进度比设计多一次滚动；「新建检查」与普通打开该页缺少可感知区分。构建仍能完成手动发起和报告阅读。
- **建议与验收：** 页面默认突出当前任务和历史，把新建配置收进明确入口。最小窗首屏可发现历史或直接入口；新建按钮打开可取消且不创建任务的配置层。打开报告后内容可见，关闭后返回原历史行和滚动位置；托盘、菜单和冷窗口另验。

### UI-S07 · P2 · 关闭中止确认、节点详情或报告后，焦点未回触发位置

- **场景与复现：** 首检运行时点「中止检查」，在「继续检查」和「确认中止」间用 Tab 回环，Escape 关闭。另在节点列表开详情后 Escape，或打开历史报告后点关闭。再按 Tab 观察。
- **证据：** [中止确认内焦点](opencode-ui-evidence-2026-12-02/focus-g11-cancel-confirm.png)｜[Escape 后检查继续](opencode-ui-evidence-2026-12-02/focus-g12-cancel-escape-return.png)｜[详情关闭](opencode-ui-evidence-2026-12-02/focus-t03-drawer-escape-settled.png)｜[报告关闭](opencode-ui-evidence-2026-12-02/u09-report-closed.png)。`notes.guideCancelAfterTransition` 和节点详情复验在等待 400 ms 后仍读到 `BODY`；详情关闭后的下一次 Tab 命中「跳到主要内容」。报告关闭后也读到 `BODY`。鼠标停留或按钮外框看似高亮，不能替代活动焦点。中止弹层内部实测循环正常，Escape 不发送取消请求。
- **影响：** 键盘用户关闭后要重新寻找任务按钮或刚查看的节点/报告行。
- **建议与验收：** 保存触发元素，卸载弹层并恢复背景可交互后再归还焦点；触发元素已消失时用相关区域的合理回落点。关闭抽屉回「详情」、关闭中止确认回「中止检查」、关闭报告回相应「查看报告」。返回后继续 Tab 从原位置向下，不从文档首个控件重来。

### UI-S08 · P2 · 节点表的协议标签挤进出口 IP，窄窗需要横向读表

- **场景与复现：** 导入含 Hysteria2 和超长 IPv6/中文标题的合成节点，在默认和最小档查看节点表、表头和「详情」。
- **证据：** [默认浅色节点表](opencode-ui-evidence-2026-12-02/m-default-light-nodes.png)｜[最小深色节点表](opencode-ui-evidence-2026-12-02/m-minimum-dark-nodes.png)｜[详情的完整 IPv6](opencode-ui-evidence-2026-12-02/u02-nodes-detail.png)。默认表格客户区 990 px、滚动宽 1024 px；最小为 719 / 1024 px。两档截图中 `Hysteria2` 右边紧贴并侵入相邻出口 IP，窄窗初始看不到纯净分、速度和整体状态，右侧「详情」在初始位置可见并实点打开。
- **影响：** 协议和出口边界不清，容易把协议末尾与 IP 开头读在一起。窄档比较分数、速度和状态需要额外操作。
- **建议与验收：** 为最长常见协议保留实际宽度，或明确缩写且可读出完整值；列与列有可见分隔。标准窗十列可扫读，紧凑窗明确提示局部横滚或提供列和排序的等价入口；长名、完整 IPv6、三枚 AI 标记与固定操作列互不覆盖。

### UI-S09 · P2 · 概览推荐摘要在长中文名和 IPv6 同行时失去层次

- **场景与复现：** 让一个带长中文名、完整 IPv6 的合成节点进入 Top 3，在默认窗浅/深色打开概览。
- **证据：** [默认深色概览](opencode-ui-evidence-2026-12-02/m-default-dark-overview.png)｜[刷新后默认浅色概览](opencode-ui-evidence-2026-12-02/focus-g16-overview-after-refresh.png)。Top 3 的 IP 占据一整条中间轨道，名称被挤成窄列多行，右侧「综合」、分数及延迟换行。独立推荐页允许长名多行，分数仍有明确位置，未发现同类操作遮挡。
- **影响：** 概览用于快速比较，第一行会撑高卡片并把评分拆散，窄窗需要额外滚动才能扫完。
- **建议与验收：** 为分数与单位保留稳定宽度，接入信息作为次行或独立区域，长标题有限行数且有完整查看路径。使用同一夹具在两档与两主题重验，排行、名称、评分和延迟一次扫读能对应同一行。

### UI-S10 · P2 · 达到四节点上限后，第五项仍像能点而无结果

- **场景与复现：** 趋势页有 6 个节点，初始勾选 4 个。切到「14 天」，点击第 5 个未选复选框；再将已选清空。
- **证据：** [四个已选](opencode-ui-evidence-2026-12-02/u10-trends-four-selected.png)｜[点击第五项后](opencode-ui-evidence-2026-12-02/u11-trends-fifth-click.png)｜[清空后的空态](opencode-ui-evidence-2026-12-02/u12-trends-unselected.png)。第五项命中且不是 disabled，选中数组保持 `[true,true,true,true,false,false]`；界面已有静态「最多 4 个」和 `4/4`，这次动作无新增反馈。清空后正确显示「未选节点」。
- **影响：** 用户分不清复选框未响应还是受到选择上限限制，尤其在键盘和读屏下。
- **建议与验收：** 达到上限后未选项明确禁用并说明需先取消一项，或拒绝时就地告知且播报。取消任一已选项后，第五项立即可选，范围与图表一起更新。

## 2. 七页矩阵和实际任务

**原生尺寸（DPR=1）：** 默认外框 1280 × 800、渲染区 1264 × 735；用 Electron 原生窗口方法改到应用的最小外框 1024 × 680，实际渲染区 1008 × 615。两个尺寸的外框和内容尺寸分别读取系统值，没有用浏览器模拟缩放。截图是渲染区，因此不评价系统标题栏和托盘。28 张正样本通过鼠标命中侧栏并确认路由、可见主标题和主题；主区 `scrollWidth == clientWidth`，宽表及 YAML 容器有局部滚动。主要动作按下面实点过的范围判定，截图中存在控件不等于已执行其写操作。

| 页面 | 默认窗 浅 / 深 | 最小窗 浅 / 深 | 已操作与观察 |
| --- | --- | --- | --- |
| 概览 | [浅](opencode-ui-evidence-2026-12-02/m-default-light-overview.png) / [深](opencode-ui-evidence-2026-12-02/m-default-dark-overview.png) | [浅](opencode-ui-evidence-2026-12-02/m-minimum-light-overview.png) / [深](opencode-ui-evidence-2026-12-02/m-minimum-dark-overview.png) | 实点刷新并见合成数据更新。默认四张 KPI 单行，最小两列；浅色默认样本记录首检刚完成后的旧空态，另有刷新后的 [浅色数据态](opencode-ui-evidence-2026-12-02/focus-g16-overview-after-refresh.png)。长文本问题见 UI-S09。 |
| 节点管理 | [浅](opencode-ui-evidence-2026-12-02/m-default-light-nodes.png) / [深](opencode-ui-evidence-2026-12-02/m-default-dark-nodes.png) | [浅](opencode-ui-evidence-2026-12-02/m-minimum-light-nodes.png) / [深](opencode-ui-evidence-2026-12-02/m-minimum-dark-nodes.png) | 实点搜索和「清空搜索」复原节点、点详情并 Escape、勾选使[批量动作](opencode-ui-evidence-2026-12-02/u04-nodes-selected.png)出现；未提交批量检查。接口 500 后[错误提示与重试](opencode-ui-evidence-2026-12-02/u23-nodes-read-error.png)可见，点重试后[节点表恢复](opencode-ui-evidence-2026-12-02/u24-nodes-retry-success.png)。 |
| 检查任务 | [浅](opencode-ui-evidence-2026-12-02/m-default-light-runs.png) / [深](opencode-ui-evidence-2026-12-02/m-default-dark-runs.png) | [浅](opencode-ui-evidence-2026-12-02/m-minimum-light-runs.png) / [深](opencode-ui-evidence-2026-12-02/m-minimum-dark-runs.png) | 全选 6 个、切换测速看到预算、关闭测速后真实按钮提交并收到合成 SSE 终态；打开同一单次报告再关闭。未点确认取消或提交第二个排队任务。 |
| 趋势分析 | [浅](opencode-ui-evidence-2026-12-02/m-default-light-trends.png) / [深](opencode-ui-evidence-2026-12-02/m-default-dark-trends.png) | [浅](opencode-ui-evidence-2026-12-02/m-minimum-light-trends.png) / [深](opencode-ui-evidence-2026-12-02/m-minimum-dark-trends.png) | 实点「14 天」、第五项和取消选择；最小窗图表变单列，显示正常图、未选空态和读取故障。没有逐条审计图表数据摘要或精度。 |
| 节点推荐 | [浅](opencode-ui-evidence-2026-12-02/m-default-light-recommend.png) / [深](opencode-ui-evidence-2026-12-02/m-default-dark-recommend.png) | [浅](opencode-ui-evidence-2026-12-02/m-minimum-light-recommend.png) / [深](opencode-ui-evidence-2026-12-02/m-minimum-dark-recommend.png) | 实点[展开纯净度明细](opencode-ui-evidence-2026-12-02/u13-recommend-evidence-expanded.png)及同卡「导出此节点配置」；最小窗前三变两列，单节点导出在首屏可达；未更改推荐门槛或执行评分回归。 |
| 配置导出 | [浅](opencode-ui-evidence-2026-12-02/m-default-light-export.png) / [深](opencode-ui-evidence-2026-12-02/m-default-dark-export.png) | [浅](opencode-ui-evidence-2026-12-02/m-minimum-light-export.png) / [深](opencode-ui-evidence-2026-12-02/m-minimum-dark-export.png) | 默认窗模板与预览并排，最小窗纵排。推荐跳转带入正确一项，切换模板时回显合成占位 YAML，生成遇到模拟 500。已点导出历史和分发页签；分发停留在[未启动](opencode-ui-evidence-2026-12-02/u18-export-service-idle.png)，未动剪贴板或文件。 |
| 设置 | [浅](opencode-ui-evidence-2026-12-02/m-default-light-settings.png) / [深](opencode-ui-evidence-2026-12-02/m-default-dark-settings.png) | [浅](opencode-ui-evidence-2026-12-02/m-minimum-light-settings.png) / [深](opencode-ui-evidence-2026-12-02/m-minimum-dark-settings.png) | 最小深色窗实点七页签。补证：[定时任务空态](opencode-ui-evidence-2026-12-02/focus-t04-schedule-empty.png)、[运行参数](opencode-ui-evidence-2026-12-02/focus-t05-runtime.png)、[检查端点](opencode-ui-evidence-2026-12-02/focus-t06-endpoints.png)、[评分与推荐](opencode-ui-evidence-2026-12-02/focus-t07-scoring.png)、[缓存](opencode-ui-evidence-2026-12-02/focus-t08-cache.png)、[安全](opencode-ui-evidence-2026-12-02/focus-t09-security.png)。首轮矩阵后的个别设置截图捕捉到路由变了但内容尚未切换，此处用等待内容标题的复验图。未提交设置或调度。 |

首检其他可见状态：空链接点「下一步」得到[就地校验](opencode-ui-evidence-2026-12-02/g03-empty-validation.png)；可点开[粘贴页签](opencode-ui-evidence-2026-12-02/g04-paste-tab.png)和[文件页签](opencode-ui-evidence-2026-12-02/g05-file-tab.png)；部分成功后有效条目保留，重复点「下一步」时夹具只收到失败项重试；点击继续后才创建一个检查。本轮未验证其他两种导入的提交，也未在最小窗和深色下重跑整套首检。

## 3. 执行、隔离与复验边界

- **构建身份：** 沿用 `desktop/dist/main/index.cjs`、`desktop/dist/preload/index.cjs` 和 `frontend/dist/index.html` 引用的 `index-BkqBHHOz.js`、`index-C3_F-3Ce.css`。三个完成的运行均记录这些文件 SHA-256，结束后比对仍一致。Node `v24.20.0` 驱动 Windows x64 Electron `45.2.2`，浏览器打开 `app://ipcheck`，实际窗口 `sandbox` 配置为 `true`，未加 `--no-sandbox`。这只确认本次启动配置，不是沙盒安全审计。
- **用户数据和网络：** 每次新建独立临时 `IPCHECK_USER_DATA`，使用 `IPCHECK_ENGINE_EXTERNAL=1` 连接仅监听 `127.0.0.1` 的内存夹具；未启动工作区的 Go 引擎和 mihomo。`qa.invalid`、文档地址段、占位 YAML 和临时回环会话均为合成。夹具没有对外请求；渲染目标在调试连接后加了非预期请求拦截，记录 0 个拦截事件。`--no-proxy-server` 仅作用于本次 Electron 进程，未改系统代理。测试未读用真实订阅、真实凭据或现有用户数据。
- **操作方法：** 通过 CDP 送出鼠标、键盘和文本输入；点选前以可见性和中心命中确认，导航用产品侧栏，主题用界面按钮。DOM、活动焦点和 AX 只读。完整矩阵、焦点复验及无缓存故障复验均用产品步骤完成引导。曾有一次独立的趋势夹具启动尝试，在预置视图的重载阶段遇到 `ERR_ABORTED`、CDP 超时并退出，未产生截图或业务结论；后续新配置改走正常首检完成复验。
- **命令与结果：** 执行临时驱动 `node …/ipcheck-ui-supplement-drive.mjs`（完整矩阵）、`--targeted`（焦点、首检后概览、设置）和 `--cold-trends`（冷缓存错误复验）。完整矩阵 **67 张截图、36 个观察段**，[运行记录](opencode-ui-evidence-2026-12-02/observations.json)；焦点复验 **24 张、2 段**，[运行记录](opencode-ui-evidence-2026-12-02/focus-observations.json)；无缓存复验 **2 张、1 段**，[运行记录](opencode-ui-evidence-2026-12-02/cold-retry-observations.json)。观察段成功记录包括预期失败场景，不能读成产品全部通过。三次完成运行的监听区间均未捕获前端 console warning/error 或未捕获异常。完整矩阵的退出观测受调试器仍连接影响，未登记自然退出结果；后两次关闭调试连接后 Electron 退出码均为 0。一次驱动语法错误修正后才启动焦点复验；早期无截图的重载尝试见 [诊断记录](opencode-ui-evidence-2026-12-02/cold-observations.json)。本轮未运行 `build` 或生成任务，项目中的新增文件仅为本报告及取证目录。

## 4. 未覆盖与发布判断

- 未验证真实订阅下载、编码解析、本地文件选择器、粘贴提交、真实检测与队列调度、取消后的持久化、内核故障、真实文件权限/写入、分发、真实凭据边界或第三方客户端导入。设置页验证范围为可见和导航；未保存、删除、备份、恢复、启停分发或监听 LAN。首轮后端发布阻塞不因本轮结果而关闭。
- 未验证 macOS、不同 Windows 版本、200% 缩放、高 DPI、多屏、原生菜单/托盘、鼠标右键、自动跟随系统主题、所有页面的全程键盘操作、对比度数值或 NVDA/VoiceOver。Chromium AX 专查了部分导入弹窗，不构成全站无障碍合规结论。PM 设计对照抽查首检、节点表、任务页和导出预览，未覆盖全部 93 个样张。
- **发布判断：** 七页同构建、两档明暗的无遮挡证据已补上，可关闭首轮 04 的本次人工取证缺口；自动冒烟门禁仍待修。首轮 13、16 已有实机缺陷证据。优先关闭 UI-S01 至 UI-S04，并用同构建和隔离夹具回归；真实 Go、mihomo、安装及读屏继续按各自发布门槛验收。
