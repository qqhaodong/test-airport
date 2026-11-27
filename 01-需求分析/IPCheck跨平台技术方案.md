# IPCheck Desktop 跨平台技术方案

> 版本：v1.0（2026-11-04）
> 状态：待评审（技术方案，不含产品实现代码）
> 适用产品：IPCheck 节点体检台（IPCheck Desktop）
> 上游文档：`PRD-IPCheck Desktop.md`、`01-需求分析/IP节点批量检测方案.md`（v12）、`07-设计标准/`
> 结论一句话：**壳用 Electron，面板按 06-设计交付重绘（React，不使用 AntD），引擎用 Go 以 sidecar 方式内置，mihomo 按平台分发二进制；本期只出 macOS dmg 与 Windows 按用户安装的 NSIS。**
>
> **范围更新（2026-11-04）**：本期只做 **macOS 12+ 与 Windows 10 22H2+**；Linux 暂不做（D-03），文中 Linux 段落仅作未来扩展参考，不纳入设计、开发、测试与发布验收。字体按 D-12 随包内置；Windows 不保留 macOS 交通灯（D-11）。

---

## 0. 文档说明

### 0.1 这份文档解决什么

现有产品是 macOS 单平台交付：壳层尚未定稿；引擎方案见《IP 节点批量检测方案 v12》（原 Python / FastAPI 基线），面板原型为 React + AntD。本文按「项目重做、UI 重绘、后端改用 Go」编写，原方案中的业务口径继续沿用，实现语言以本文与《开发文档》为准。

本文只锁定技术路线、进程模型、平台差异处理与交付链路；功能需求、页面结构、文案与验收口径仍以 PRD 为准。

### 0.2 与现有文档的关系

| 文档 | 关系 |
| --- | --- |
| `PRD-IPCheck Desktop.md` | 功能、交互、文案、无障碍口径不变；本文只改「运行在哪些系统、怎么装、怎么更新」 |
| `01-需求分析/IP节点批量检测方案.md` v12 | 引擎架构、API、数据模型、检查逻辑、评分与导出全部沿用；本文扩展其 §2 壳层、§9 技术栈、§10 里程碑、§11 风险 |
| `README.md` 与 Q-23 | README 中「不做 Linux 与 Windows 包」改为「macOS + Windows；Linux 暂缓」；Q-23「Windows 未列入任何版本」由本文取代；Q-23 附带的四条「架构不提死」约束继续有效 |
| `07-设计标准/` | 视觉 token、组件、文案口径不变；需新增 Windows 标题栏、托盘、字体内置三节设计补充（见 §12 前置） |
| `06-设计交付/stitch/` | 93 张 HTML/Tailwind 设计稿（明暗两态共 186 份）、`DESIGN.md` 与 `design-system.json` 是 UI 重绘的唯一视觉来源；本文按「项目重做、UI 重绘、原型不作代码基线」编写 |

### 0.3 范围变更声明

本文以一次明确的范围变更为前提：产品从 macOS 单平台扩展为 **macOS + Windows 双平台**；Linux 暂不做（D-03），不纳入本期设计、开发、测试与发布。该变更取代 Q-23 的「Windows 未列入任何版本」结论，建议在需求文档附录 A 增补一条 **Q-35（跨平台交付范围）** 记录决策，避免后续评审时两处口径冲突。

Q-23 留下的四条约束继续作为本文的设计红线：

1. 端口探测与顺延通用化，不写死单平台假设；
2. 平台差异集中在一个模块，不散落在业务代码里；
3. 子进程生命周期统一接口，双平台行为一致；
4. 更新清单不写死 `.dmg` 假设，按平台与架构生成。

### 0.4 读者与用法

- **研发**：按 §4 架构、§5 平台差异、§6–§8 交付链路实施；
- **设计**：按 §5.5、§5.6 补 Windows 标题栏与字体内置规格；
- **测试**：按 §11 矩阵与验收标准建用例；
- **产品 / 项目管理**：按 §12 里程碑、§13 风险、§14 待拍板推进决策。

---

## 1. 背景与目标

### 1.1 现状

| 项 | 现状 |
| --- | --- |
| 产品形态 | macOS 桌面应用（Apple Silicon 与 Intel 各一支安装包），v0.1 设计定稿，尚无安装包 |
| 引擎 | Go 1.24+，独立 sidecar，本地 HTTP + SSE，SQLite（modernc），单任务串行；原 Python / FastAPI 方案作为历史基线 |
| 面板 | 原型为 React 18 + Vite + TypeScript + Ant Design 5 + ECharts 5；设计交付明确禁止 AntD / Web Admin 风格，重建目标为 React + headless 组件 + 自定义 CSS 变量 + ECharts |
| 代理内核 | mihomo 独立测试实例，`listeners` 一节点一端口（端口段 20001+），不接管系统代理、不占用用户 7890 / 9090 |
| 安全口径 | 数据只存本机、不埋点、不需要账号；界面 / 报告 / 日志不出现明文密码；导出默认占位凭据 |
| 既有决策 | Q-23：Windows 未列入任何版本，但保留四条「架构不提死」约束 |

> **本文前提（2026-11-04 修订）**：项目重做，原型 HTML 只作交互与状态参考，不作为代码基线；UI 按 `06-设计交付/stitch/` 的 93 张设计稿（明暗两态共 186 份）重绘。

### 1.2 目标

| 编号 | 目标 | 衡量口径 |
| --- | --- | --- |
| G1 | 双平台功能对等（macOS + Windows） | 除平台能力差异（标题栏、托盘、快捷键）外，7 个产品页与检查链路在两平台一致；同一订阅、同一时点的结论口径一致；Linux 不在本期 |
| G2 | 安装即用 | 用户无需预装 Python / Node / Go / mihomo；Windows 按用户安装不要求管理员权限；macOS 拖入 Applications 即可运行 |
| G3 | 可持续交付 | 一条 CI 流水线产出 macOS / Windows 安装包、校验和与更新清单；签名 / 公证可验证；自动更新可用 |
| G4 | 设计还原 | 视觉 token 与交互基线一致；平台差异仅限标题栏、托盘与快捷键，不出现布局级偏差 |
| G5 | 安全承诺不变 | 不上传、不埋点、不碰系统代理、不写系统路由与 DNS；导出之外不落明文凭据 |

### 1.3 非目标

- 移动端（iOS / Android）、Web SaaS、浏览器扩展；
- Mac App Store、Microsoft Store、Snap、Flatpak（沙盒会限制子进程、本地端口与文件访问，与产品能力冲突）；
- TUN / TAP、系统代理接管、全局路由与 DNS 改写；
- 多用户、权限体系、云同步、账号登录；
- Windows Server、WSL、Windows ARM64（列为 P2，不进首版）；Linux 整体暂缓（D-03）；
- 引擎算法、评分口径、报告结构、页面信息架构的调整。

### 1.4 约束

| 编号 | 约束 | 来源 |
| --- | --- | --- |
| C1 | 引擎与界面分离，引擎可独立以 CLI 运行 | v12 设计原则 1 |
| C2 | 单任务串行、单机单用户 | v12 设计原则 2 |
| C3 | 数据只存本地，服务只绑定回环地址 | v12 设计原则 3 |
| C4 | 凭据不出面板，列表 / 报告 / 日志脱敏 | v12 设计原则 4 |
| C5 | 端口探测 + 顺延，不假设固定端口可用 | Q-23 ① |
| C6 | 平台差异集中在适配层 | Q-23 ② |
| C7 | 子进程生命周期统一接口 | Q-23 ③ |
| C8 | 更新清单按平台生成，不写死 `.dmg` | Q-23 ④ |
| C9 | 首版不要求管理员 / root 权限 | 本文新增（Windows 按用户安装，macOS 拖入 Applications） |
| C10 | 安装包内置全部运行时，不依赖用户环境 | 本文新增 |

---

## 2. 平台支持矩阵

### 2.1 支持级别

| 平台 | 版本基线 | 架构 | 安装形态 | 运行时依赖 | 级别 |
| --- | --- | --- | --- | --- | --- |
| macOS | 12 Monterey 及以上（建议 13+） | arm64、x64 | dmg（分架构）+ zip（更新用） | 无，Chromium 与 Go 引擎均内置 | Tier 1 |
| Windows | Windows 10 22H2（19045）及以上、Windows 11 | x64 | NSIS 按用户安装 + 便携 zip | 无，不依赖 WebView2 | Tier 1 |
| Linux | — | — | — | — | **本期不做（D-03）** |
| Windows ARM64 | — | — | — | — | P2，不承诺 |
| macOS 11 及以下 | — | — | — | — | 不承诺 |

> Linux 的发行版基线（Ubuntu 22.04 / 24.04、Debian 12/13、Fedora、AppImage/deb）保留在 §2.2 与后续章节，仅作未来扩展参考，不进入本期构建、CI、测试与验收。

### 2.2 基线说明

- **Windows 10 已结束支持**（2025-10-14）。产品仍支持 22H2 及以上存量设备，但下载页与文档需标注「Windows 10 已停止安全更新，建议升级 Windows 11」，避免用户误解为产品背书其安全性。
- **macOS 12 已停止安全更新**，保留支持是为了覆盖存量 Intel 设备；验收以 macOS 13/14/15 为主，12 只做启动与核心链路冒烟。
- **Linux 本期不做（D-03）**：Ubuntu / Debian / Fedora、AppImage / deb、Snap / Flatpak、Wayland 等均不纳入本期；未来重启 Linux 时，构建基线仍建议固定 Ubuntu 22.04（glibc 2.35），并重新评估 WebKit / 沙盒与包管理差异。

---

## 3. 技术选型

### 3.1 评估维度与权重

权重按本项目约束设定，不是通用桌面框架排名：

| 维度 | 权重 | 为什么这个权重 |
| --- | --- | --- |
| D1 交付风险与成熟度 | 25% | 小团队、首版要能发出去，踩坑成本高于架构优雅 |
| D2 渲染一致性与设计还原 | 20% | 设计交付是 93 张 HTML/Tailwind 稿，token、毛玻璃、1px hairline、34px 行高与 WCAG 口径已定，重绘时渲染差异会带来大量回归 |
| D3 双平台现实兼容性 | 15% | Windows 10 存量环境与 macOS 多版本是硬约束；Linux 本期不做，不参与评分 |
| D4 包体积与内存 | 10% | 桌面工具可接受 200MB 级安装包，敏感度中等 |
| D5 安全攻击面 | 10% | 本地工具，攻击面主要在本地面板与更新链路 |
| D6 签名 / 公证 / 自动更新 | 10% | 一次性成本高，但没有它产品发不出去 |
| D7 团队与长期维护成本 | 10% | 是否引入第二语言栈、是否要维护三套 UI |

### 3.2 候选方案

**方案 A：Electron + 重绘 React 面板 + Go sidecar（已选）**

- 壳：Electron 稳定版（锁大版本，随安全更新升级），主进程 TypeScript。
- 界面：按 `06-设计交付/stitch/` 重建的 React 面板（headless 组件 + 自定义 CSS，不使用 AntD），通过自定义 `app://` 协议加载。
- 引擎：Go 单二进制（`CGO_ENABLED=0`）作为 sidecar，由主进程拉起；本地 HTTP + SSE。
- 优点：Chromium 1:1 承接 HTML/CSS 设计系统；双平台渲染一致；Go 引擎无运行时、启动快、并发与进程管理适合批量检查；打包、签名、公证、更新都有成熟路径。
- 代价：安装包约 100–150MB，空闲内存约 220–380MB；需要自己做 Electron 安全加固；UI 仍需按 93 屏重建。

**方案 B：Tauri 2 + 重绘 React 面板 + Go sidecar**

- 壳：Rust，前端按设计交付重建 React，后端仍用 Go sidecar。
- 优点：同样能承接 CSS 设计系统；壳体积小（约 10MB 级）、内存低、默认攻击面小；更新器带签名清单。
- 代价：若未来恢复 Linux，Tauri 依赖 WebKitGTK 4.1，Ubuntu 22.04、Fedora、Arch 的版本与 CSS 支持存在差异，像素级设计基线要按发行版回归；Windows LTSC 等镜像可能缺 WebView2，需要联网引导或内置离线安装器；壳层排障需要 Rust 能力。
- 体积优势被 sidecar 抵消：Go 引擎 + mihomo 约 35–50MB 是两种方案共同成本。

**方案 C：Flutter Desktop + Go sidecar**

- 优点：自绘渲染一致，双平台包体可控。
- 代价：93 屏 × 明暗两态、7 个产品页、16 张图表、20+ 组件要用 Dart 重建；CSS 设计语义（毛玻璃、1px hairline、tabular-nums）要翻译成 Flutter 渲染模型；ECharts 需替换；无障碍基线需重新验证。

**方案 D：Qt 6 / PySide6 + Go sidecar**

- 优点：Qt 跨平台成熟，原生控件与无障碍能力强；通过本地 HTTP 与 Go 引擎对接，引擎崩溃不拖垮界面。
- 代价：UI 全量重写，Web 设计令牌迁移到 QSS 成本高，图表需换 QtCharts；Go 引擎与 Qt 之间多一层进程通信。

**方案 E：三端原生（SwiftUI / WinUI / GTK）**

- 优点：平台观感最好、包体最小。
- 代价：三套 UI + 三套业务胶水；Linux 原生栈最弱；单人 / 小团队不可行。

### 3.3 对比矩阵

评分 1–10，分数越高越适合本项目；加权总分为百分制折算。

| 维度（权重） | A Electron | B Tauri 2 | C Flutter | D Qt / PySide6 | E 三端原生 |
| --- | --- | --- | --- | --- | --- |
| D1 交付风险（25%） | 9 | 7 | 5 | 4 | 2 |
| D2 渲染一致性（20%） | 10 | 7 | 8 | 6 | 6 |
| D3 双平台兼容（15%） | 9 | 7 | 7 | 8 | 3 |
| D4 体积与内存（10%） | 5 | 9 | 7 | 6 | 10 |
| D5 安全攻击面（10%） | 6 | 8 | 8 | 8 | 9 |
| D6 签名与更新（10%） | 9 | 8 | 7 | 6 | 8 |
| D7 团队成本（10%） | 9 | 6 | 4 | 4 | 1 |
| **加权总分** | **8.50** | **7.30** | **6.50** | **5.80** | **4.95** |

> 评分保留 Linux 退出前的评估口径（含团队成本与签名 / 更新权重）；Linux 退出后 Tauri 的 WebKitGTK 短板消失，敏感度见 §3.5 与 §3.7。本期已定 Electron，不再重新选型。

### 3.4 结论：选 Electron

不是因为它每一项都最好，而是因为它把本项目最大的三个不确定性——**设计还原、双平台渲染差异、签名更新链路**——都变成了已知问题：

1. **设计系统是 HTML/CSS 原生**：`06-设计交付/stitch/` 的 93 张设计稿本身就是 HTML + Tailwind + CSS 变量，`DESIGN.md` 里的毛玻璃、1px hairline、52px 工具栏、34px 行高、tabular-nums 都是 CSS 语义。Electron 用 Chromium 1:1 承接；换 Flutter / Qt / 原生，等于把这套设计系统翻译成另一套渲染模型，93 屏都要重新校准。注意：这里省的是「设计系统翻译」，不是「UI 工作量」——面板仍要按设计稿重建。
2. **渲染确定**：macOS 与 Windows 共用同一 Chromium；Windows 不依赖 WebView2 是否预装，macOS 不依赖 WKWebView 差异；设计走查可以用同一套 golden screenshot 口径。
3. **交付链路成熟**：electron-builder + electron-updater 覆盖 dmg / NSIS，公证、签名、差分更新都有现成路径。签名与更新是本项目最大的一次性成本，选成熟路径比省 60MB 更重要。

代价要明说：安装包更大、空闲内存更高、Electron 需要严格的安全配置（见 §10.2）。这三点在「单机单用户、本地工具」的场景下可接受。

### 3.5 备选与切换条件

保留 Tauri 2 作为备选。出现以下任一情况时重新评估：

- 安装包体积或内存成为用户投诉主因（例如下载转化明显低于预期）；
- 团队具备 Rust 维护能力，且愿意承担壳层长期升级；
- 需要更严格的进程隔离或更小的攻击面（例如未来做企业分发）。

Linux 退出本期范围后，Tauri 的 WebKitGTK 短板不再适用；若后续更重视体积 / 安全，可重新评估。但本期已定 Electron，不重新选型。

切换成本主要在壳层：约 2–3 人周重写主进程与平台适配层，加 1–2 人周双平台 UI 回归；引擎、API 不动，面板无论选哪种壳都要按设计交付重建，壳层切换不影响组件库。**不要**在首版同时维护两套壳。

### 3.6 为什么引擎独立于壳层

引擎承担订阅解析、mihomo 工厂、检查矩阵、评分、导出与调度，都是长任务、重 I/O、会拉起多个子进程的工作。把它放进 Electron main 或 renderer 都有问题：

- main 被阻塞：窗口无响应、托盘菜单卡死；
- renderer 有沙箱：不能 spawn 进程，也不该持有节点凭据；
- 任一检查 panic / 崩溃会连带整个应用退出，丢失任务状态。

因此引擎做成独立进程，通过本地 HTTP + SSE 与壳通信：

- **崩溃隔离**：引擎挂了，壳可以重启它，界面进入「后台服务失败」四段页；
- **CLI 可排障**：同一二进制支持 `doctor` / `run` / `export`，不依赖桌面环境；
- **语言自由**：壳是 TypeScript，引擎是 Go，各自用最合适的运行时；
- **进程树可控**：mihomo 由引擎拉起，退出时统一回收。

代价是多一个进程要管：用「随机端口 + 一次性令牌 + 握手文件 + 进程组 / Job Object」把它管住（见 §4.3、§4.4）。这比把引擎塞进壳里可靠得多。

### 3.7 敏感性分析：去掉团队成本、签名与更新

如果 D6（签名 / 更新）与 D7（团队成本）不参与比较，剩下的五个维度按 25 / 25 / 20 / 15 / 15 重新打分（主观评估，用于看相对差距，不是精确测量）：

| 维度（权重） | Electron | Tauri 2 | Flutter | Qt / PySide6 | 三端原生 |
| --- | --- | --- | --- | --- | --- |
| 运行时成熟度（25%） | 9 | 8 | 7 | 9 | 8 |
| 渲染一致性与设计还原（25%） | 10 | 7 | 8 | 6 | 6 |
| 双平台兼容与系统集成（20%） | 9 | 7 | 6 | 8 | 9 |
| 资源占用（15%） | 4 | 9 | 7 | 6 | 10 |
| 安全攻击面（15%） | 6 | 8 | 8 | 8 | 9 |
| **加权总分** | **8.05** | **7.70** | **7.20** | **7.45** | **8.15** |

这张表说明三件事：

1. **Electron 不再明显领先。** 三端原生在纯指标上与它基本打平，Tauri 只差 0.35 分；原结论里的 1.2 分差距，约一半来自团队成本与签名 / 更新。
2. **三端原生的高分有前提。** 它假设三套 UI 都能达到同一设计基线；本产品只有一套 Web 设计系统与一套 WCAG 口径，三端重建会把成本转成「跨平台行为漂移 + 三倍验收」，不是团队成本能解决的。因此实际落地要打折。
3. **真正的分水岭是 Linux。** Electron 自带 Chromium，跨发行版渲染一致；Tauri 用系统 WebKitGTK，要消除差异只能自带 WebKitGTK，包体优势被抵消。这不是团队能力问题，是运行时架构问题。

把渲染一致性权重提到 35%、资源降到 10%（更贴近本产品的硬约束）后，得分为 Electron 8.40、三端原生 7.85、Tauri 7.55、Flutter / Qt 7.30。结论回到 Electron。

**本节结论：**

- 对本产品，维持 Electron；理由只剩两条——设计还原（含无障碍）与 Linux 广泛兼容，这两条是产品要求，不是团队偏好；
- 若未来恢复 Linux、只保 Ubuntu 22.04+、且接受 WebKitGTK 带来的渲染回归，Tauri 2 是单代码库下的首选替代；
- 若产品允许 UI 重做、且追求每个平台的原生体验，三端原生最好；若只追求单代码库自绘一致，Flutter 次优，但需先验证中文输入法与桌面端无障碍。

### 3.8 设计交付驱动的重评估（UI 重绘前提）

前提：项目重做，原型 HTML 不作代码基线，UI 按 `06-设计交付/stitch/` 重绘。设计交付的实际形态：

- 93 个界面单元 × 明暗两态（186 份 HTML），覆盖 7 个产品页、首检引导、抽屉、Sheet、右键菜单、托盘、壳层样张与状态矩阵；
- `DESIGN.md` + `design-system.json`：52px 工具栏、224px 侧栏、34px 表格行、10px 卡片圆角、毛玻璃 blur、1px hairline、SF Pro / SF Mono、7 态徽标；
- 设计稿是 HTML + Tailwind + CSS 变量，不是 Figma 图层，也不是图片；并且明确写了「Strictly NO web-admin styling」，AntD 不进入新实现。

三个判断：

1. **设计的“母语”是 CSS。** Web 渲染（Electron / Tauri）迁移 token 最直接；Flutter / Qt / 原生要先把 CSS 语义翻译成另一套渲染模型，93 屏都要重新校准，毛玻璃、1px 线、等宽数字、34px 行高最容易漂。
2. **“重做”拿掉了 Electron 的代码复用优势，但没有拿掉渲染一致性优势。** 此时选 Electron 的理由是「设计系统保真 + 双平台一致」，不是「复用 React」；反过来说，如果选 Tauri，React 组件库同样可复用，差别只在 WebView 与壳层。
3. **设计交付只覆盖 macOS 外观。** Windows 的窗口控件、快捷键与托盘必须做平台适配（D-11：Windows 用系统控件，不画交通灯）；字体按 D-12 随包内置，双平台一致。这是设计任务，任何框架都绕不过。若坚持双平台同一套 Aqua 外观，Web 渲染最省；若要每个平台像原生，必须重绘平台层，原生双端才有意义。

| 目标 | 首选 | 次选 | 说明 |
| --- | --- | --- | --- |
| 双平台同一套 macOS Aqua 外观 | Electron | Tauri 2（macOS + Windows） | 设计稿是 HTML/CSS，Web 渲染保真最高；Electron 的 Chromium 一致性最好 |
| 每个平台原生外观 | 三端原生 | Qt / PySide6 | 需要 2 套设计系统，93 屏要按平台重画 |
| 单代码库 + 自绘 + 可重写设计系统 | Flutter | Qt / QML | 先验证中文 IME、无障碍、托盘与窗口材质 |
| 保留 Go 引擎 + 原生控件 | Qt / PySide6 | — | 图表与 CSS 设计令牌要整套重做，Qt 通过本地 HTTP 对接 Go |

**本节结论**：按这份设计交付开发，Electron 仍是首选；Tauri 是同一设计语言下的轻量替代，Linux 退出后其 WebKitGTK 短板不再适用，若更重视体积 / 安全可重新评估；Flutter / Qt / 原生不是「免费更好」，而是「换一套渲染模型重做同一套设计系统」，只有当你决定放弃 macOS Aqua 的统一外观时才成立。

### 3.9 后端选型：已确认 Go sidecar

**形态已定：独立 sidecar 进程，本地 HTTP + SSE。** 不嵌进 Electron main，不做系统服务，不做远程后端。理由：长任务与 mihomo 进程树需要崩溃隔离；CLI 可独立排障；不要求管理员 / root 权限；数据不出本机。

**语言已定：Go 1.24+。** 仓库在选型时只有引擎方案文档，没有引擎实现，所以这是 greenfield 选型，不是重写已有服务。

| 维度 | Go | Python / FastAPI | Node / TS | Rust |
| --- | --- | --- | --- | --- |
| 打包与分发 | 单二进制，`CGO_ENABLED=0` 可交叉编译；约 15–25MB | PyInstaller onedir；约 50–80MB | Node 内置，但原生模块需按 Electron ABI 重编 | 单二进制；约 15–25MB |
| 启动 / 内存 | <100ms / 30–60MB | 1–3s / 80–150MB | ~300ms / 80–120MB | <100ms / 20–50MB |
| 并发与取消 | goroutine + context，最适合批量检查 | asyncio 可用，受 GIL 与阻塞库影响 | event loop 可用，CPU 任务需 worker | tokio 最强，复杂度最高 |
| mihomo 子进程 | 进程组 / Job Object / 信号处理成熟 | 可用，平台差异代码多 | 可用，进程树管理一般 | 成熟 |
| TLS 指纹 / 反爬 | uTLS 可按浏览器指纹握手 | 需 curl_cffi 额外二进制 | 较弱 | 强 |
| YAML / HTML | yaml.v3 / goquery，够用 | 生态最全 | 好 | 中 |
| 开发速度 | 好 | 最好 | 好 | 慢 |
| 适用前提 | 产品化、跨平台交付 | 先验证检查逻辑 | 团队只写 TS | 团队 Rust 强 / 选 Tauri |

**决策：Go。** 五条理由：

1. 单二进制 + 纯 Go SQLite（modernc），双平台交叉编译；没有 Python 运行时，Windows 杀软误报面更小，安装包少 30–50MB。
2. 49 节点 × 多端点的检查是典型并发 I/O；goroutine + context 的超时、取消、中止比 Python 更干净。
3. mihomo 本身就是 Go；进程组、Job Object、端口池、listener 生命周期的处理与内核同源。
4. AI 服务可能看 TLS 指纹；Go 的 uTLS 比 Python 的 curl_cffi 更容易内嵌，不用再带一个二进制。
5. 启动 <100ms、内存 30–60MB，对 Electron 壳的总内存预算更友好；同一二进制可带 CLI（`run` / `import` / `recommend` / `export` / `doctor`），排障不依赖壳。

**为什么没有选 Python**：Python 能最快验证检查语义，但 PyInstaller 的包体、启动与 Windows 误报会一直跟到发布；先写 Python 再迁 Go 等于维护两套引擎。既然仓库里没有引擎实现，直接按 Go 落地更划算。

**不推荐 Node/TS 做引擎**：虽然能和 Electron 同语言，但 better-sqlite3 等原生模块要按 Electron ABI 重编，CPU 任务与进程树管理弱，引擎生命周期容易和壳绑死。

**不推荐 Rust**：技术上限最高，但 49 节点的检查不需要 Rust 级性能；开发速度与复杂度不划算。若最终选 Tauri，再考虑 Rust 引擎。

**保持不变的东西**：API 契约（REST + SSE）、SQLite schema、mihomo harness、检查口径、UI 都不随语言变；换语言只换实现。

**主要风险**：解析 / 检查语义重写（用 150 条验收标准 + golden fixtures 做契约测试）；TLS 指纹（先用 `net/http`，遇到 403 再上 uTLS）；SQLite 驱动（modernc 优先，性能不够再换 mattn）；团队 Go 并发评审。

> 决策记录：ADR-0002（Electron + Go）。§4–§6、§12 与附录已按 Go 同步；模块、接口与命令级细节见 [开发文档（Electron + Go）](IPCheck-Electron-Go-开发文档.md)。

---

## 4. 总体架构

### 4.1 架构图

```
┌──────────────────────────── Electron 壳（main，TypeScript）────────────────────────────┐
│ 窗口 / 托盘 / 菜单   平台适配层   单实例   自动更新   日志   进程看护（进程组 / Job）      │
└───────────────┬───────────────────────────────────────────────┬────────────────────────┘
                │ BrowserWindow 加载 app://ipcheck                │ spawn + 环境变量
┌───────────────▼──────────────────────┐              ┌───────────▼──────────────────────────┐
│ 渲染层：按设计交付重建的 React 面板   │  REST + SSE  │ 引擎 sidecar（语言选型见 §3.9）       │
│ 概览 / 节点 / 任务 / 趋势 / 推荐 /    │◀────────────▶│ 导入 / 队列 / 检查 / 评分 / 导出 /     │
│ 导出 / 设置（768–1440）               │  Bearer 令牌 │ 调度 / SQLite / 日志                  │
└──────────────────────────────────────┘              └───────────┬──────────────────────────┘
                                                                  │ SOCKS5h，一节点一端口
                                                      ┌───────────▼──────────────────────────┐
                                                      │ mihomo 子进程池（平台 / 架构对应二进制）│
                                                      └──────────────────────────────────────┘
```

### 4.2 进程模型

| 进程 | 职责 | 权限边界 | 生命周期 |
| --- | --- | --- | --- |
| Electron main | 窗口、托盘、菜单、更新、引擎与 mihomo 看护、单实例 | 普通用户权限，无管理员 | 随应用启动 / 退出 |
| Renderer | 只渲染 UI，不启用 Node、开启 sandbox 与 contextIsolation | Chromium 沙盒 | 随窗口 |
| 引擎 sidecar（Go） | 全部业务与检查逻辑，仅监听回环 | 普通用户权限 | 由 main 拉起，随 main 退出 |
| mihomo 实例 | 每个检查节点一个 listener，独立进程 | 普通用户权限，不监听公网 | 由引擎按任务拉起与回收 |

原则：**壳不做业务，引擎不感知壳，面板不直连 mihomo。** 三者只通过 HTTP + SSE 与环境变量握手。

### 4.3 启动时序

```mermaid
sequenceDiagram
  autonumber
  participant M as Electron main
  participant E as Go 引擎
  participant K as mihomo
  participant R as 渲染层
  M->>M: 单实例锁 / 解析数据目录 / 清理孤儿进程
  M->>E: spawn（TOKEN / DATA_DIR / 日志目录）
  E->>E: 绑定 127.0.0.1:0，打开 SQLite，校验 schema
  E-->>M: 写握手文件 engine.json（pid / port / startedAt）
  M->>E: GET /healthz（Bearer TOKEN）
  E-->>M: 200 OK
  M->>R: loadURL(app://ipcheck/index.html)
  R->>E: /api/*（Bearer TOKEN）
  E->>K: 按需启动测试实例（一节点一端口，端口探测 + 顺延）
  K-->>E: SOCKS5h 就绪
  E-->>R: SSE 进度与状态
```

关键设计：

- **端口由引擎绑定 `0` 后回写握手文件**，避免「壳先探测、再交给引擎」的竞态；壳最多等待 8 秒。
- **令牌由壳生成（32 字节随机），只通过环境变量传给引擎**，不落盘；渲染层通过 preload 的 IPC 获取，仅存在内存。
- **握手文件只含 pid / port / startedAt，不含令牌**，权限 0600，退出时删除。
- **启动失败映射到既有设计**：引擎超时 → 「后台服务失败」四段页；内核校验失败 → 降级只读；端口异常 → 同上并提供重试与日志路径。

### 4.4 退出与孤儿清理

| 场景 | 行为 |
| --- | --- |
| 用户退出（Cmd+Q / 菜单退出 / 托盘退出） | main 调引擎 `POST /internal/shutdown` → 引擎停止全部 mihomo（SIGTERM，3 秒后 SIGKILL）→ 关闭 HTTP → 进程退出 |
| 关闭窗口 | macOS：隐藏窗口，应用留在菜单栏；Windows / Linux：默认退出（可在设置中改为最小化到托盘，D-07） |
| main 崩溃 | Windows 用 `taskkill /T /F` 兜底（P1 引入 Job Object kill-on-job-close）；POSIX 由引擎每 2 秒检查父进程，父进程消失后自行退出并清理 mihomo |
| 断电 / 强杀 | 启动时扫描 `runtime/engine.json` 与 mihomo 端口段，校验可执行文件路径属于本安装目录后再清理，避免误杀同名进程 |
| 检查任务中退出 | 走同一 shutdown 路径；报告标记「已中止」，复用现有中止口径 |

Windows 首版用「HTTP shutdown + `taskkill /PID <pid> /T /F` 兜底」实现，P1 再引入 Job Object 原生模块彻底防孤儿；POSIX 用独立进程组 + `kill(-pgid, SIGTERM)`。

### 4.5 平台适配层

平台差异只允许出现在 `desktop/src/main/platform/`，业务代码不得出现 `process.platform === 'win32'` 分支。

```ts
// desktop/src/main/platform/index.ts
export interface PlatformAdapter {
  readonly id: 'darwin' | 'win32' | 'linux'
  paths(): AppPaths                       // data / cache / logs / exports
  applyWindowChrome(win: BrowserWindow): void
  installTray(model: TrayModel): TrayHandle
  notify(n: NotifyModel): void
  setAutoStart(enabled: boolean): Promise<boolean>
  revealPath(target: string): void
  openExternal(url: string): Promise<void>
  killTree(pid: number): Promise<void>    // 进程组 / Job / taskkill
}
```

| 能力 | macOS | Windows | Linux |
| --- | --- | --- | --- |
| 托盘 | 菜单栏 NSStatusItem | 系统托盘 NotifyIcon | StatusNotifierItem / AppIndicator |
| 通知 | UNUserNotificationCenter | Toast（需 AppUserModelID） | libnotify |
| 开机自启 | `setLoginItemSettings` | `setLoginItemSettings`（HKCU Run） | 写 `~/.config/autostart/*.desktop` |
| 单实例 | `requestSingleInstanceLock` | 同左 | 同左 |
| 关闭窗口 | 隐藏 | 退出（默认） | 退出（默认） |
| 在文件夹中显示 | `open -R` | `explorer /select,` | FileManager1 D-Bus，失败回退打开目录 |
| 默认浏览器 | `open` | `ShellExecute` | `xdg-open` |

### 4.6 与 v12 的差异清单

| 模块 | 现状 | 目标 | 量级 |
| --- | --- | --- | --- |
| 壳层 | macOS 壳未定稿 | Electron 双平台壳 + 适配层 | 大（新增） |
| 引擎入口 | 原 FastAPI 入口（历史） | Go：`cmd/ipcheck-engine`，读环境变量、绑 0 端口、写握手文件；同一二进制带 CLI | 小 |
| 本地 API | 无鉴权，固定 8787 | Bearer 令牌 + Host 校验 + CORS 白名单；`net/http` + chi | 小 |
| 静态资源 | 原 FastAPI 托管面板 | 前端构建产物走 `app://`，引擎只提供 `/api` 与 `/healthz` | 小 |
| mihomo 路径 | 假设单一平台 | 按 `resources/mihomo/` 解析，Windows 补 `.exe`，POSIX 校验执行位 | 小 |
| 面板 | 原型单文件（AntD） | 按 93 张设计稿重建组件库（React + headless 组件 + CSS 变量，弃用 AntD）；preload 注入 `apiBase` 与令牌；SSE 改 fetch 流 | 大（重建） |
| 设计系统 | 原型 HTML + 设计令牌 JSON | 20+ 基础组件、7 页布局、93 屏明暗两态、token 单源 | 大（新增） |
| 字体 / 标题栏 | macOS 口径 | 字体随包内置、Windows 标题栏覆盖层、macOS 原生红绿灯 | 中（含设计） |
| 打包 / 更新 | 无 | electron-builder 双平台 + 更新清单 + CI | 大（新增） |

---

## 5. 平台差异设计

### 5.1 数据目录与路径

| 用途 | macOS | Windows | Linux |
| --- | --- | --- | --- |
| 数据（SQLite / 报告 / 导出 / 备份） | `~/Library/Application Support/IPCheck/` | `%LOCALAPPDATA%\IPCheck\` | `$XDG_DATA_HOME/ipcheck` 或 `~/.local/share/ipcheck/` |
| 缓存 | `~/Library/Caches/com.ipcheck.desktop/` | `%LOCALAPPDATA%\IPCheck\cache\` | `$XDG_CACHE_HOME/ipcheck` 或 `~/.cache/ipcheck/` |
| 日志 | `~/Library/Logs/IPCheck/` | `%LOCALAPPDATA%\IPCheck\logs\` | `$XDG_STATE_HOME/ipcheck/logs` 或 `~/.local/state/ipcheck/logs` |
| 运行时握手 | `<data>/runtime/engine.json` | 同左 | 同左 |

约定：

- Windows **不用 `%APPDATA%`（Roaming）**：SQLite 与缓存不应参与漫游同步，避免 OneDrive / 域漫游造成锁冲突。
- 目录权限：POSIX 0700，数据库与导出文件 0600；Windows 依赖 `%LOCALAPPDATA%` 的用户级 ACL，导出含真实凭据时追加 `icacls` 收紧到当前用户。
- 路径解析只在适配层做一次，引擎只接受显式传入的 `IPCHECK_DATA_DIR`，不自己猜路径。

### 5.2 本地 API 端口与鉴权

- 引擎绑定 `127.0.0.1:0`，由系统分配空闲端口，写握手文件供壳读取；**不使用固定 8787**（8787 保留给开发模式与 CLI）。
- 每次启动生成 32 字节随机令牌，经环境变量传入引擎；所有 `/api/*` 与 `/internal/*` 要求 `Authorization: Bearer <token>`；`/healthz` 免鉴权但只返回 `{"ok":true}`，不泄露版本与路径。
- 增加 Host 校验，只接受 `127.0.0.1:<port>` 与 `localhost:<port>`，防 DNS rebinding；CORS 只允许 `app://ipcheck`（生产）与 `http://localhost:5173`（开发）。
- SSE 不能用浏览器原生 `EventSource` 设置请求头，改为 fetch 流式读取（或 `@microsoft/fetch-event-source`），令牌仍走 Header，不进 URL，避免被日志记录。
- 分发服务（F12）仍按既有设计单独端口、占用即顺延；启用 LAN 模式时显式提示「将创建局域网监听」，并强制令牌，不默认开启。

```go
// internal/api/middleware.go（节选）
func Guard(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		if !allowedHost(r.Host) { // 防 DNS rebinding
			http.Error(w, "bad host", http.StatusForbidden)
			return
		}
		auth := r.Header.Get("Authorization")
		if subtle.ConstantTimeCompare([]byte(auth), []byte("Bearer "+token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
```

### 5.3 子进程与信号

| 问题 | Windows | POSIX |
| --- | --- | --- |
| 启动隐藏控制台 | `windowsHide: true` + `CREATE_NO_WINDOW` | 不适用 |
| 结束进程树 | `child.kill()` 只杀直接子进程；用 `taskkill /PID /T /F` 兜底 | 独立进程组，`kill(-pgid, SIGTERM)`，3 秒后 `SIGKILL` |
| 信号语义 | 无 SIGTERM，等价于强制终止 | SIGTERM 可被捕获，用于优雅停止 mihomo |
| 退出钩子 | 引擎 HTTP shutdown + `taskkill /T` 兜底（P1 Job Object） | 引擎捕获 SIGTERM / SIGINT |
| 路径空格与中文 | 参数用数组传递，禁止 `shell: true`；配置写入 ASCII 短路径临时目录 | 同左 |

```ts
const child = spawn(enginePath, [], {
  env: {
    ...process.env,
    IPCHECK_TOKEN: token,
    IPCHECK_DATA_DIR: dataDir,
    PYTHONUTF8: '1',
    PYTHONIOENCODING: 'utf-8',
  },
  stdio: ['ignore', 'pipe', 'pipe'],
  windowsHide: true,
  detached: process.platform !== 'win32',   // POSIX：独立进程组，便于整组回收
})
```

Windows 控制台程序若用 `console=False` 打包，stdout 仍要重定向到日志文件，否则启动异常时无任何线索；引擎日志统一走文件 + 轮转，不依赖控制台。

### 5.4 系统集成

- **托盘 / 菜单栏**：菜单项与既有壳层样张一致（打开主窗口、新建检查、暂停定时任务、退出）。macOS 用菜单栏、Windows 用系统托盘；Linux 不在本期（未来若做，GNOME 需 AppIndicator 扩展，检测不到托盘时降级为关闭即退出）。
- **通知**：检查完成、更新可用、分发地址变更三类。Windows 必须先 `app.setAppUserModelId('com.ipcheck.desktop')`，否则 Toast 不显示；Linux 无通知守护进程时静默失败，不阻塞流程。
- **开机自启**：默认关闭；macOS / Windows 用 Electron API，Linux 写 `~/.config/autostart/ipcheck.desktop`，卸载时清理。
- **单实例**：第二次启动聚焦已有窗口；若未来支持 `ipcheck://` 深链，参数通过 `second-instance` 事件转交。
- **关闭行为**：macOS 遵循平台约定（关闭窗口不退出），Windows / Linux 默认关闭即退出；是否允许「最小化到托盘」由 D-07 拍板，首版不提供隐藏运行。

### 5.5 窗口与标题栏

| 平台 | 方案 | 说明 |
| --- | --- | --- |
| macOS | `titleBarStyle: 'hiddenInset'` + 自定义 52px 统一工具栏（设计交付口径） | 原生红绿灯；位置按 06-设计交付校准；拖拽区用 `-webkit-app-region: drag`，交互元素标 `no-drag` |
| Windows | `titleBarStyle: 'hidden'` + `titleBarOverlay` | **不保留 macOS 交通灯**；使用系统最小化 / 最大化 / 关闭与 Snap Layouts，只替换标题区背景与文字色；覆盖层高度与 52px 对齐 |
| Linux | — | 本期不做（D-03） |

> D-11 已定：Windows 不画 macOS 交通灯，使用系统窗口控件；macOS 保留原生红绿灯。两端都不自绘「仿 macOS」控件，避免平台习惯冲突与可访问性问题。

设计补充项（需在 M10 前交付）：

1. Windows 标题栏覆盖层的背景色、符号色、悬停态（对应设计令牌的浅色 / 深色两套）；
2. Windows 窗口控制按钮与标题的间距、最小宽度下的截断规则；
3. 最小窗口高度：按 1366×768 @125% 缩放实测，可用高度约 580 CSS px，需确认 768×560 是否可接受，否则调整内容区滚动策略。

### 5.6 字体、缩放与高 DPI

```css
/* D-12：字体随应用内置，双平台统一加载；不走 CDN、不做平台替换 */
@font-face {
  font-family: "IPCheck Sans";
  src: url("/fonts/SF-Pro-Text-Regular.woff2") format("woff2");
  font-weight: 400;
  font-display: block;
}
@font-face {
  font-family: "IPCheck Sans";
  src: url("/fonts/SF-Pro-Text-Semibold.woff2") format("woff2");
  font-weight: 600;
  font-display: block;
}
@font-face {
  font-family: "IPCheck Mono";
  src: url("/fonts/SF-Mono-Regular.woff2") format("woff2");
  font-weight: 400;
  font-display: block;
}
@font-face {
  font-family: "IPCheck Mono";
  src: url("/fonts/SF-Mono-Semibold.woff2") format("woff2");
  font-weight: 600;
  font-display: block;
}
:root {
  --font-ui: "IPCheck Sans", "PingFang SC", sans-serif;
  --font-mono: "IPCheck Mono", ui-monospace, monospace;
}
```

- 字体文件放 `frontend/public/fonts/`，构建后随 `app://` 一起加载；不下载 Web 字体、不引用 Google Fonts。
- **D-12 合规提示**：Apple 的 SF Pro / SF Mono 许可通常只允许在 Apple 品牌设备上使用，随 Windows 包分发可能超出许可范围。发布前必须取得授权或确认字体许可允许分发，否则不得对外发布（见 §13.1 R15 与 `00-项目管理/决策记录.md`）。
- 数字列启用 `font-variant-numeric: tabular-nums`；所有 IP、端口、延迟、分数用 `--font-mono`。
- 缩放矩阵：Windows 100% / 125% / 150% / 200%，macOS 1x / 2x；重点验证 1366×768@125% 与 1920×1080@150%。Linux 不在本期。
- Electron 不强制 `zoomFactor`，跟随系统 DPI；若发现某平台默认缩放导致布局溢出，按平台设置最小窗口尺寸，而不是全局缩放。

### 5.7 权限与凭据

- **导出文件**：沿用「默认占位凭据」；关闭占位后写入真实密码，POSIX 设 0600，Windows 写后立即 `icacls` 去除继承、只授当前用户。
- **分发令牌 / 订阅地址**：可能含敏感信息，落盘时用 Electron `safeStorage` 加密（macOS Keychain、Windows DPAPI）；Linux 不在本期，未来接入 libsecret 时再补降级策略。
- **日志脱敏**：沿用既有规则，密码、订阅 token、分发令牌统一替换为 `<REDACTED>`；诊断包导出前再跑一遍正则扫描，命中即阻断导出并提示。
- **提权**：应用运行期不请求管理员 / root；Windows 按用户安装避免 UAC；Linux deb 由包管理器提权安装，运行期仍是普通用户。

### 5.8 网络与防火墙

- 默认只监听回环，不触发 Windows 防火墙弹窗；只有用户显式开启「分发服务 · 局域网模式」时才监听 `0.0.0.0`，此时：
  - Windows 首次会弹 Defender 防火墙授权，需在界面提前说明「允许后局域网设备才能拉取」；
  - macOS 15+ 可能弹本地网络权限，拒绝后仅本机可用；
  - Linux 由发行版防火墙策略决定，不自动改规则。
- 不创建、不修改任何防火墙规则、路由表、DNS 配置；不调用系统代理设置 API。
- mihomo 测试实例只开 `listeners`，不开 `tun`、`redir`、`dns` 劫持；配置生成后先用 `mihomo -t` 校验再启动。

### 5.9 「不碰系统代理」的实现边界

允许：

- 引擎通过 `golang.org/x/net/proxy` 建 SOCKS5 dialer，显式走某个 `socks5h://127.0.0.1:<port>`（远端 DNS）；
- 读取系统代理状态用于展示（只读）。

禁止：

- `networksetup -setwebproxy` / `-setsecurewebproxy`（macOS）；
- WinINET / `InternetSetOption` / 注册表 `ProxyEnable`（Windows）；
- `gsettings set org.gnome.system.proxy` / 环境变量写入用户 shell 配置（Linux）；
- 修改路由、DNS、防火墙、TUN 设备。

验收时在双平台各做一次「检查前后系统代理快照比对」，任何字段变化即判失败。

---

## 6. 运行时与内核

### 6.1 mihomo 多平台分发

| 平台 | 资产 | 说明 |
| --- | --- | --- |
| macOS arm64 | `mihomo-darwin-arm64` | 需与主应用一同签名、参与公证 |
| macOS x64 | `mihomo-darwin-amd64` | 同上 |
| Windows x64 | `mihomo-windows-amd64.exe` | 需签名，降低 SmartScreen 与杀软误报 |
| Linux x64 | `mihomo-linux-amd64` | 未来扩展，本期不打包 |

版本锁定用清单文件，CI 下载后校验，运行期启动前再校验一次：

```json
{
  "version": "vX.Y.Z",
  "assets": {
    "darwin-arm64": { "file": "mihomo-darwin-arm64", "sha256": "<64 hex>" },
    "darwin-amd64": { "file": "mihomo-darwin-amd64", "sha256": "<64 hex>" },
    "windows-amd64": { "file": "mihomo-windows-amd64.exe", "sha256": "<64 hex>" },
    "linux-amd64": { "file": "mihomo-linux-amd64", "sha256": "<64 hex>" }
  }
}
```

注意：

- **许可证**：mihomo 为 GPL-3.0，分发二进制需附许可证文本、版权声明与源码获取方式（写入「关于」页与安装目录 `LICENSES/`），不要只丢一个二进制。
- **执行位**：更新包解压后可能丢失 `+x`，首次启动检测并 `chmod 0755`（macOS 需要）；Linux 不在本期，未来 AppImage 内需确认权限不被压缩丢失。
- **签名顺序**：macOS 先签 mihomo 与引擎内的全部 Mach-O，再签 `.app`，最后公证；顺序错了公证必失败。

### 6.2 Go 引擎构建

- 构建命令：`CGO_ENABLED=0 GOOS=... GOARCH=... go build -trimpath -ldflags "-s -w -X main.version=$VERSION"`。
- 目标矩阵：darwin/arm64、darwin/amd64、windows/amd64、linux/amd64；Windows 产物加 `.exe`。
- 纯 Go SQLite（`modernc.org/sqlite`）避免 CGO；一旦引入 CGO，交叉编译需要对应工具链，CI 复杂度会上升。
- 目标：冷启动到 `/healthz` 200 ≤ 1 秒；单二进制 15–25MB。
- 产物放 `build/engine/<os>-<arch>/ipcheck-engine[.exe]`，由 electron-builder 以 `extraResources` 打入。
- `go vet`、`golangci-lint`、`go test -race` 在双平台 CI 跑；解析器加 fuzz。

### 6.3 macOS 签名与公证

- 证书：Developer ID Application（Apple Developer Program，约 99 美元/年）。
-  hardening：`hardenedRuntime: true`，entitlements 最小集：

```xml
<!-- desktop/build/entitlements.mac.plist（节选） -->
<key>com.apple.security.cs.allow-unsigned-executable-memory</key>
<true/>
<key>com.apple.security.cs.disable-library-validation</key>
<true/>
```

Go 静态二进制通常不需要这两个 entitlement；只有引入外部动态库或 JIT 时才评估放宽，能用更小集合就再收紧。提交前用 `codesign --verify --deep --strict` 与 `spctl -a -vv` 双重校验。

- 公证：`notarytool`（App Store Connect API Key 或 Apple ID + 专用密码），成功后 `stapler staple`，否则离线首启仍会被 Gatekeeper 拦。
- 嵌套签名：引擎目录内所有 `.so` / `.dylib` / 可执行文件逐个签，再签 `mihomo`，最后签 `.app`；不要用 `--deep` 代替正确顺序。
- 分架构出包：arm64 与 x64 各一支 dmg；是否合并 universal 由 D-05 决定（合并会接近双倍体积）。

### 6.4 Windows 签名与杀软

- 现状：2023 年 6 月起，代码签名证书要求硬件令牌 / HSM，传统 PFX 不再合规。可选：
  - Azure Trusted Signing（按量计费，个人主体有准入条件）；
  - OV / EV 证书 + 云 HSM 签名服务（约 200–600 美元/年，以服务商报价为准）。
- 签名对象：安装包、主程序、引擎 exe 与 dll、mihomo.exe。发布者名称必须双平台一致，便于积累 SmartScreen 信誉。
- SmartScreen：新证书仍有信誉积累期，首版可能提示「未知发布者」；不要教用户关闭 SmartScreen，提供 SHA256 与官方下载页说明。
- 杀软误报：Go 引擎 + mihomo 双二进制 + 代理类工具仍是高风险组合。措施：签名、保持版本号单调递增、向 Microsoft 与主流杀软提交误报样本；Go 静态二进制比 Python 打包误报面小，但 mihomo 仍可能被标记，需在已知问题清单给出「加入信任」指引。
- 安装形态：NSIS 按用户安装（`perMachine: false`），默认装到 `%LOCALAPPDATA%\Programs\IPCheck`，避免 UAC；卸载默认保留用户数据，提供勾选删除。

### 6.5 Linux 签名与校验

- Linux 无统一代码签名体系；提供 `SHA256SUMS`，可选 GPG 分离签名（`SHA256SUMS.asc`）。
- Linux 签名（AppImage / deb / rpm）不在本期；未来恢复 Linux 时再补 SHA256 + GPG 与仓库签名。
- 不做 Snap / Flatpak；若发行版商店要求沙盒，明确不支持。

---

## 7. 打包、安装与更新

### 7.1 双平台安装包

| 平台 | 产物 | 架构 | 预计体积（压缩后） | 安装位置 | 卸载 |
| --- | --- | --- | --- | --- | --- |
| macOS | `IPCheck-<ver>-mac-arm64.dmg`、`-mac-x64.dmg`；zip 供更新 | arm64 / x64 | 140–180MB | 拖入 `/Applications`（非管理员可放 `~/Applications`） | 拖入废纸篓；用户数据保留，设置内可清理 |
| Windows | `IPCheck-Setup-<ver>-x64.exe`；便携 zip 可选 | x64 | 130–170MB | `%LOCALAPPDATA%\Programs\IPCheck` | 控制面板卸载；默认保留 `%LOCALAPPDATA%\IPCheck` 数据 |
| Linux | — | — | — | — | 本期不产出（D-03） |

体积为估算，随 Electron、Go 引擎与 mihomo 版本浮动；发布前记录实测值，超过 220MB 触发一次体积复盘。

### 7.2 版本号与更新清单

- 语义化版本：`MAJOR.MINOR.PATCH`，与 `VERSION` 文件、安装包、更新清单、关于页四处一致；构建号用 CI 运行号，仅用于排障。
- 渠道：`stable` / `beta`；清单按平台与架构生成（`latest.yml`、`latest-mac.yml`），**清单里不出现写死的 `.dmg` 路径**，由更新器按平台与架构选择文件。Linux 清单（`latest-linux.yml`）本期不生成。
- 清单必须包含 `sha512` 与文件大小；更新器下载后校验，校验失败直接中止并提示手动下载。

### 7.3 自动更新策略

| 项 | 策略 |
| --- | --- |
| 检查时机 | 启动后 30 秒一次，之后每 6 小时；设置页可手动检查 |
| 下载 | 后台静默下载，不阻塞检查任务；检查任务运行中不提示重启 |
| 安装 | Windows / macOS 下次退出时安装；Linux 不在本期 |
| 校验 | 更新包签名（macOS / Windows）+ 清单 sha512；任一失败即中止 |
| 灰度 | 先发 beta 渠道 24 小时，无阻断问题再更新 stable 清单 |
| 回滚 | 保留上一版本下载链接；连续两次启动失败时提示「回退到上一版本」并给安装包，不做静默降级 |
| Linux 更新 | 本期不做；未来 deb / rpm 走包管理器，AppImage 再评估应用内更新 |

更新服务用静态托管即可：对象存储 + CDN，目录按渠道与平台分层；GitHub Releases 只作为开发期分发，不作为国内用户主通道（下载速度不可控）。

### 7.4 发布操作手册

1. 冻结版本：更新 `VERSION`、`CHANGELOG.md`、需求差异说明；确认 Q-35 已记录。
2. 打 tag 触发 CI，双平台产物全部由 CI 构建，禁止本地出包。
3. 校验签名：macOS `spctl -a -vv`、`codesign --verify --deep --strict`；Windows `signtool verify /pa`；Linux 校验 `SHA256SUMS`。
4. 双平台冒烟（§11.3），任一失败停止发布。
5. 上传产物与清单到 beta 目录，发 beta 通知。
6. 24 小时后无阻断问题，切换 stable 清单；更新下载页与发布说明。
7. 归档产物、校验和、公证回执与 CI 日志链接。

---

## 8. CI/CD

### 8.1 流水线总览

```
push tag v* ──▶ 静态检查 / 单测（双平台）──▶ 构建前端 ──▶ 构建引擎（Go 交叉编译）
                                             │
                                             ├─▶ 下载并校验 mihomo
                                             ├─▶ electron-builder 打包
                                             ├─▶ 签名 / 公证
                                             ├─▶ 冒烟测试
                                             └─▶ 上传产物 + 清单 + SHA256
```

### 8.2 GitHub Actions 矩阵（示例）

```yaml
name: release
on:
  push:
    tags: ["v*"]

jobs:
  build:
    strategy:
      fail-fast: false
      matrix:
        include:
          - os: macos-15          # arm64；以当时可用的 Intel runner 标签为准
            target: mac-arm64
            goos: darwin
            goarch: arm64
          - os: macos-15-intel    # x64
            target: mac-x64
            goos: darwin
            goarch: amd64
          - os: windows-2022
            target: win-x64
            goos: windows
            goarch: amd64
    runs-on: ${{ matrix.os }}
    steps:
      - uses: actions/checkout@v4
      - uses: pnpm/action-setup@v4
      - uses: actions/setup-node@v4
        with:
          node-version: 22
          cache: pnpm
      - uses: actions/setup-go@v5
        with:
          go-version: "1.24.x"
          cache-dependency-path: engine/go.sum
      - run: pnpm install --frozen-lockfile
      - run: go test ./... -race
        working-directory: engine
      - run: pnpm --dir frontend build
      - run: |
          mkdir -p ../build/engine
          CGO_ENABLED=0 GOOS=${{ matrix.goos }} GOARCH=${{ matrix.goarch }} \
            go build -trimpath -ldflags "-s -w -X main.version=${{ github.ref_name }}" \
            -o ../build/engine/ipcheck-engine ./cmd/ipcheck-engine
        working-directory: engine
        shell: bash
      - run: node scripts/fetch_mihomo.mjs --target ${{ matrix.target }}
      - run: pnpm --dir desktop exec electron-builder --publish never
      # 签名 / 公证：按平台条件执行，密钥从 GitHub Environments 注入
```

### 8.3 产物命名与校验

- 统一命名：`IPCheck-<version>-<os>-<arch>.<ext>`，例如 `IPCheck-0.2.0-mac-arm64.dmg`、`IPCheck-0.2.0-win-x64.exe`。
- 每个产物旁生成 `.sha256`；所有产物汇总一份 `SHA256SUMS`，随发布页提供。
- 构建日志、公证回执、签名验证输出作为发布记录归档，便于事后审计。

### 8.4 密钥与证书管理

- Apple：App Store Connect API Key（`notarytool` 用），存 GitHub Environments secret，按 tag 保护。
- Windows：云 HSM 签名凭据（Azure Trusted Signing 或服务商），禁止把证书导成 PFX 放仓库。
- 更新清单签名密钥（若启用 Tauri 式签名清单）：离线保存，CI 只读。
- 所有密钥设置轮换周期与责任人；离职 / 换人时立即轮换。

### 8.5 dev / prod 差异

| 项 | 开发（dev） | 生产（prod） |
| --- | --- | --- |
| 界面加载 | Vite dev server `http://localhost:5173` | `app://ipcheck/index.html` |
| 引擎 | `go run ./cmd/ipcheck-engine --dev`，固定 8787 | 编译后的 sidecar，随机端口，令牌鉴权 |
| DevTools | 开启 | 关闭，禁用快捷键 |
| CSP | 放宽以支持 HMR | 严格：`default-src 'self'`，`connect-src http://127.0.0.1:*` |
| 签名 | 不签 | 全量签名 / 公证 |
| 更新 | 关闭 | 开启，按渠道 |
| 日志 | 控制台 + 文件 | 仅文件，轮转与脱敏 |
| 测试钩子 | 可用 | 编译期剔除 |

---

## 9. 数据、兼容与迁移

### 9.1 数据库与 schema

- 沿用 SQLite，WAL 模式；单引擎进程写入，避免多进程锁竞争。
- schema 版本用 `PRAGMA user_version` 管理；启动时若版本落后，先 `VACUUM INTO` 备份到 `backups/`，再执行迁移；迁移失败回滚并进入只读模式。
- 数据目录不允许放在网络盘 / 同步盘（OneDrive、iCloud Drive、NFS）；检测到路径位于同步目录时提示迁移。

### 9.2 从 v0.1（macOS）升级

v0.1 尚无安装包，理论上没有存量用户；若内测包已发出，按以下顺序处理：

1. 应用标识与数据目录保持不变（macOS 仍为 `~/Library/Application Support/IPCheck`）；
2. 首次启动检测旧 schema，自动备份后迁移；
3. 旧版导出目录与备份包保持可读，字段只增不减；
4. 若旧版壳层使用不同 appId，需在安装器中做一次数据目录迁移，避免「升级后数据消失」。

### 9.3 跨平台备份与恢复

- 备份包为 zip，内部路径统一使用 `/`，文件名 UTF-8；Windows 解压不得出现乱码。
- 备份内容：数据库、报告、导出草稿、设置；默认不含导出目录与真实凭据（沿用既有口径）。
- 恢复时校验 schema 版本与来源平台，跨平台恢复允许，但需提示「定时任务时区将按本机时区重算」。

### 9.4 时区、编码与路径

- 定时任务按本机时区计算，依赖 `tzdata`；Windows 必须随包内置，否则 `zoneinfo` 找不到 IANA 时区。
- 全链路 UTF-8：`PYTHONUTF8=1`、YAML 读取 `utf-8-sig`、子进程管道强制 UTF-8；禁止依赖 Windows 控制台代码页。
- 中文用户名、含空格路径、长路径（>260 字符）列入双平台冒烟；Windows 清单开启 `longPathAware`，临时配置写入短路径目录，避免 mihomo 启动失败。

---

## 10. 安全设计

### 10.1 本地 API

- 只绑回环；令牌每次启动轮换；Host 校验；CORS 白名单；不在 URL 放令牌。
- 分发服务 LAN 模式单独端口、单独令牌、可重置；默认关闭，开启时二次确认并展示当前网段。
- 错误响应不返回堆栈与绝对路径；详细错误只写本地日志。

### 10.2 Electron 加固清单

- `contextIsolation: true`、`sandbox: true`、`nodeIntegration: false`、`webSecurity: true`；
- preload 只暴露白名单方法（`getConfig`、`openExternal`、`revealPath`、`onUpdate`），不暴露 `ipcRenderer` 本体；
- `will-navigate` 只允许 `app://ipcheck`，`setWindowOpenHandler` 一律 deny，外链走系统浏览器；
- 禁用 `remote` 模块（新版已移除）、禁用 `webview`；
- 自定义协议注册为 `standard + secure + supportFetchAPI`，否则 `app://` 下 fetch 与 CORS 行为异常；
- 严格 CSP，禁止内联脚本与远程脚本；生产包不含 source map；
- 设计稿引用 Tailwind CDN、Google Fonts、Material Symbols；生产包必须全部本地化（构建期打包 CSS、字体、图标），CSP 禁止远程 style / font / script，否则离线首启白屏、CSP 失效、供应链不可控；
- 权限请求（摄像头、麦克风、通知、剪贴板）默认 deny，仅通知按需放行。

### 10.3 凭据与日志

- 界面、报告、日志、诊断包四处统一脱敏；日志写入前过滤，诊断包导出前再扫描一次。
- 导出真实凭据必须二次确认，文件权限收紧，导出历史只记录路径与时间，不记录内容。
- 订阅地址按敏感信息处理：展示截断、复制需确认、落盘加密（safeStorage）。

### 10.4 供应链

- 前端与 Go 依赖锁文件（`pnpm-lock.yaml`、`go.sum`），CI 使用 `--frozen-lockfile` / `go mod verify`；
- mihomo 版本与 sha256 锁定，升级需人工评审并跑完整检查回归；
- Electron 跟随安全更新，大版本升级单独排期；
- 生成 SBOM（CycloneDX）随发布归档，至少覆盖直接依赖；
- 开源合规：mihomo GPL-3.0 的许可证与源码获取方式随包提供。

### 10.5 更新链路

- 清单与安装包均走 HTTPS；签名校验失败即中止；
- 不接受降级包（除非用户手动安装旧版）；
- 更新器只下载清单中列出的文件名，禁止路径穿越；
- 更新失败保留旧版本可启动，不出现「更新一半打不开」。

### 10.6 威胁模型简表

| 威胁 | 影响 | 缓解 |
| --- | --- | --- |
| 本机其他程序调用本地 API | 读取检查结果、触发检查 | 随机令牌 + Host 校验 + 回环绑定 |
| 恶意订阅内容（超长、畸形 YAML、路径穿越） | 解析崩溃、写入任意路径 | 大小限制、schema 校验、导出路径白名单 |
| 更新包被替换 | 执行任意代码 | 签名校验 + HTTPS + 清单哈希 |
| 日志 / 诊断包泄露凭据 | 凭据外泄 | 双层脱敏 + 导出前扫描 |
| 诱导关闭 Gatekeeper / SmartScreen | 用户安装被篡改的包 | 官方文档不提供绕过指引，只提供校验和与签名验证方法 |

---

## 11. 测试与验收

### 11.1 测试分层

| 层 | 内容 | 运行环境 |
| --- | --- | --- |
| 单元测试 | 解析、评分、导出、端口池、路径与脱敏 | 双平台 CI |
| 引擎集成 | Go + SQLite + mihomo 工厂（CI 用桩二进制，发布前用真实节点回归） | 双平台 CI + 一台真机 |
| 壳层集成 | 启动握手、单实例、托盘、更新检查、退出清理 | 双平台 CI（macOS / Windows） |
| E2E | Playwright 驱动 Electron：导入 → 检查 → 报告 → 推荐 → 导出 | 双平台 CI |
| 打包冒烟 | 安装 → 首启 → 导入夹具 → 跑 3 节点 → 导出 → 退出 → 卸载 | 双平台真机 / VM |
| 无障碍 | axe-core 自动扫描 + VoiceOver / NVDA / Orca 人工走查 | 每版一次 |

mihomo 桩二进制：实现最小 SOCKS5 直连与固定出口 IP，用于 CI 断言「端口分配、并发、超时、清理」；不模拟真实节点质量。真实节点回归每周一次，覆盖 ss / vmess / trojan / hysteria2 各一个。

### 11.2 平台矩阵

| 平台 | 必测版本 | 架构 | 备注 |
| --- | --- | --- | --- |
| macOS | 13 / 14 / 15 | arm64 + x64 | 12 只做启动冒烟 |
| Windows | 10 22H2、11 当前版 | x64 | 含 125% / 150% 缩放、中文用户名、系统标题栏控件 |

> Linux（Ubuntu / Debian / Fedora）不在本期测试矩阵；未来恢复时再补 X11 / Wayland、AppImage / deb 与托盘场景。

### 11.3 打包冒烟清单

1. 安装 / 首次启动无管理员权限，无「未知发布者」以外的额外拦截；
2. 启动 8 秒内出窗口，引擎健康检查通过；杀进程后重启无孤儿 mihomo；
3. 导入夹具订阅，节点数与解析结果正确；
4. 跑 3 节点检查，进度、SSE 断线重连、中止均正常；
5. 导出配置通过 `mihomo -t`，默认占位凭据，权限正确；
6. 退出后无残留进程、无残留监听端口；
7. 系统代理快照前后一致；
8. 卸载后安装目录清理，用户数据按策略保留；
9. 自动更新从上一版本升级成功，数据与设置不丢；
10. 日志与诊断包不含明文密码 / 令牌。

### 11.4 验收标准

| 编号 | 标准 | 判定 |
| --- | --- | --- |
| A1 | 双平台安装包可安装、可启动，功能主链路可用 | 冒烟清单 1–6 全过 |
| A2 | 同一订阅、同一时点，双平台检查结果口径一致（允许网络波动） | 抽样 10 节点，状态分类一致率 ≥ 95% |
| A3 | 导出配置通过 `mihomo -t`，可直接启动 | 双平台各 3 次 |
| A4 | 退出后无残留进程与端口 | 双平台各 10 次 |
| A5 | 系统代理、路由、DNS 无变化 | 快照比对一致 |
| A6 | 自动更新从 N-1 升级成功，数据不丢 | 双平台各 1 次 |
| A7 | 签名 / 公证可验证 | `spctl` / `signtool` / `SHA256SUMS` 通过 |
| A8 | 无障碍无回归 | axe 无新增严重项，人工走查通过 |
| A9 | 设计还原 | 93 屏明暗两态按 06-设计交付逐屏对照；双平台 golden screenshot 差异仅限字体与标题栏 |
| A10 | 体积与启动 | 安装包 ≤ 220MB；冷启动到可交互 ≤ 6 秒 |

### 11.5 性能基线

| 指标 | 目标 | 备注 |
| --- | --- | --- |
| 冷启动到窗口可见 | ≤ 4 秒 | 不含引擎就绪 |
| 引擎 `/healthz` 就绪 | ≤ 1 秒 | Go 单二进制 |
| 空闲总内存 | ≤ 400MB | Electron + 引擎，不含检查中 mihomo |
| 检查中峰值内存 | ≤ 800MB | 49 节点、并发按 v12 |
| 49 节点检查耗时 | 与 macOS v0.1 基线偏差 ≤ 10% | 同网络、同订阅 |
| 安装包体积 | ≤ 220MB | 超过触发复盘 |

---

## 12. 实施计划

### 12.1 前置依赖（不占开发工时，但会卡发布）

| 事项 | 提前量 | 责任 |
| --- | --- | --- |
| Apple Developer Program 账号与 Developer ID 证书 | 1–2 周 | 产品 / 财务 |
| Windows 代码签名证书或 Azure Trusted Signing 准入 | 1–4 周 | 产品 / 财务 |
| 更新托管（对象存储 + CDN + 域名 + HTTPS） | 1 周 | 运维 |
| Windows / Linux 标题栏、托盘、字体设计补充 | 2–3 周 | 设计 |
| 双平台测试机 / 虚拟机（macOS 13 / 14 / 15、Windows 10 22H2 / 11） | 1 周 | 测试 |

### 12.2 里程碑

| 阶段 | 内容 | 退出标准 | 粗估 |
| --- | --- | --- | --- |
| M9 壳层与引擎骨架 | Electron 壳骨架、平台适配层、端口握手、令牌鉴权、`app://` 加载、进程回收；Go 引擎 HTTP/SSE、SQLite、mihomo supervisor、CLI | macOS 上壳 + 引擎 + 面板跑通全链路；`/healthz` ≤1s；退出无孤儿；单实例与失败页可用 | 3–4 人周 |
| M9b 引擎检查链路（与 M9a 并行） | 订阅解析、出口 IP、AI 矩阵、流媒体、纯净度、测速、评分、导出、调度；golden fixtures | 49 节点夹具跑通；150 条验收标准逐条映射；golden 测试通过 | 4–6 人周 |
| M9a 设计系统组件化（与 M9 并行） | 按 93 张设计稿重建 20+ 基础组件、7 页布局、明暗主题与 token 单源；逐屏对照 | 组件覆盖 93 屏所需状态；明暗两态无硬编码色值；768–1440 三档无溢出 | 3–4 人周 |
| M10 Windows 交付 | NSIS 按用户安装、系统标题栏、托盘、通知、自启、签名、中文路径与缩放适配 | Windows 10 / 11 冒烟清单全过；签名验证通过；无 UAC | 2–3 人周 |
| M12 更新与 CI | 双平台 CI 矩阵、更新清单与灰度、回滚指引、发布手册 | 一条 tag 产出 macOS / Windows 包；N-1 升级成功；发布手册演练一次 | 2–3 人周 |

> Linux 交付（AppImage / deb / 依赖声明 / Wayland）暂缓，D-03 已移出本期范围，不计入里程碑与工期。

单人顺序推进约 10–14 周（含设计系统重建）；两人并行（壳层 / 组件库分线，Windows 交付并行）约 6–8 周。以上为工程量粗估，排期另加 20–30% 缓冲，不含证书采购等待。

### 12.3 人员配置建议

- 全栈 1–2 人：壳层 + 引擎 sidecar + CI；
- 设计 0.2–0.5 人：平台适配设计补充与走查；
- 测试 0.5 人：双平台冒烟与回归；
- 产品 0.2 人：决策、证书与发布流程。

---

## 13. 风险与常见坑

### 13.1 风险表

| 编号 | 风险 | 概率 | 影响 | 缓解 |
| --- | --- | --- | --- | --- |
| R1 | Windows 杀软误报引擎 / 安装包 | 高 | 高 | 签名、提交误报、提供校验和与信任指引；Go 静态二进制误报面小于 Python 打包 |
| R2 | mihomo 被标记为风险工具 | 高 | 中 | 签名、发布者一致、说明用途、校验和；无法完全消除 |
| R3 | macOS 公证失败（嵌套二进制 / 权限） | 中 | 高 | M9 就打通签名流水线；逐文件签名；最小 entitlements；CI 预演 |
| R4 | ~~Linux 发行版碎片~~ | — | — | 本期不适用（D-03） |
| R5 | 字体 / 标题栏导致设计还原偏差 | 高 | 中 | 双平台 golden screenshot；Windows 系统控件与 macOS 红绿灯分别建基线；字体随包内置 |
| R6 | ~~GNOME 无托盘扩展~~ | — | — | 本期不适用（D-03） |
| R7 | 孤儿进程 / 端口占用 | 中 | 高 | 进程组、taskkill 兜底、启动清理、冒烟用例 |
| R8 | 自动更新失败或权限不足 | 中 | 中 | 按用户安装、签名校验、失败保留旧版、手动下载兜底 |
| R9 | 证书采购周期超预期 | 中 | 中 | 立项即启动采购；先用未签名内测包，不对外发布 |
| R10 | 国内更新下载慢 | 中 | 中 | 对象存储 + CDN；GitHub 仅作开发期通道 |
| R11 | ~~Ubuntu 24.04 用户命名空间限制~~ | — | — | 本期不适用（D-03） |
| R12 | Windows 10 已停止支持带来的安全质疑 | 低 | 中 | 明确支持边界与升级建议，不承诺系统级安全 |
| R13 | 中文用户名 / 长路径导致启动失败 | 中 | 中 | `longPathAware`、UTF-8、短路径临时目录、冒烟覆盖 |
| R14 | 双架构维护成本 | 中 | 低 | CI 矩阵自动化；是否合并 universal 由 D-05 决定 |
| R15 | **SF Pro / SF Mono 随包分发的授权风险** | 高 | 高 | 发布前取得授权或确认许可；否则仅 macOS 内置、Windows 改用可分发字体；法务签字后才能发版 |

### 13.2 常见坑速查

| 现象 | 原因 | 处理 |
| --- | --- | --- |
| Windows 装到 Program Files 后数据库写入失败 | 目录无写权限 | 按用户安装到 `%LOCALAPPDATA%`，禁止 `perMachine` |
| macOS 提示「已损坏，应移到废纸篓」 | 未公证或未 staple | 修签名与公证流程；不教用户 `xattr -cr` |
| 启动时黑窗一闪 | spawn 未隐藏控制台 | `windowsHide: true` |
| 退出后 mihomo 残留 | 只杀了直接子进程 | 进程组 / `taskkill /T`；启动时清理孤儿 |
| 更新后白屏 | 静态资源路径或协议缓存 | 资源版本化；`app://` 路径用相对根；更新后清缓存 |
| 中文路径下 mihomo 启动失败 | 参数编码 / 引号处理 | 参数数组传递；配置写 ASCII 短路径；UTF-8 环境变量 |
| 字体加载失败 / 回退到系统字体 | 字体文件未随包或路径错 | 构建期校验 `fonts/` 完整性；启动时检查 `document.fonts` |
| 高 DPI 下窗口超出屏幕 | 最小尺寸按 CSS px 固定 | 启动时按工作区约束；确认最小高度 |
| Windows 防火墙弹窗 | 监听了 `0.0.0.0` | 默认回环；LAN 模式显式提示后再监听 |
| Go 交叉编译产物在目标机无法启动 | 开了 CGO，链接了构建机库 | 保持 `CGO_ENABLED=0`；必须用 CGO 时改为目标平台原生构建 |
| 公证通过但 Gatekeeper 仍拦 | 未 staple 或签名不完整 | `stapler staple`；`spctl` 复验 |
| macOS 自动更新失败 | 缺 zip 目标或未签名 | 同时出 dmg 与 zip；确保签名一致 |
| 定时任务在 Windows 不触发 | 时区数据缺失或 cron 解析错 | 引擎嵌入 `time/tzdata`；启动时校验时区与下次运行时间 |
| 设计稿离线打开白屏 | 设计 HTML 依赖 Tailwind CDN / Google Fonts / Material Symbols | 生产包本地化构建；CSP 禁止远程资源 |

---

## 14. 待拍板事项

| 编号 | 事项 | 建议 | 影响 |
| --- | --- | --- | --- |
| D-01 | 壳层最终选型 | **已定：Electron** | 全部后续工作 |
| D-02 | Windows 签名方式与预算 | Azure Trusted Signing 优先，OV 备选 | 发布门槛、成本 |
| D-03 | Linux 官方支持范围 | **已定：本期不做（D-03）**，不纳入设计、开发、测试、发布 | 本期范围收缩 |
| D-04 | 更新托管 | 对象存储 + CDN，GitHub 仅开发期 | 国内下载体验 |
| D-05 | macOS 是否出 universal 单包 | 首版分架构，暂不合并 | 包体、构建复杂度 |
| D-06 | Windows ARM64 / Linux ARM64 | 首版不做，P2 评估；Linux 整体暂缓 | 覆盖面 |
| D-07 | 关闭窗口行为与托盘默认 | macOS 隐藏、Windows 退出；不提供隐藏运行 | 交互与支持成本 |
| D-08 | 是否提供 Flatpak | 不做（Linux 本期不做） | 沙盒与子进程冲突 |
| D-09 | 安装包 / 内存上限是否进验收 | 安装包 ≤ 220MB、空闲 ≤ 400MB | 选型复核触发条件 |
| D-10 | 订阅地址是否加密存储 | 首版 safeStorage；Linux 不在本期，未来再接 libsecret | 安全与兼容 |
| D-11 | Windows / Linux 标题栏形态 | **已定：不保留 macOS 交通灯**；Windows 用系统控件，macOS 用原生红绿灯 | 视觉基线与组件实现 |
| D-12 | 非 Apple 平台的字体替代 | **已定：不替代**；SF Pro / SF Mono 随应用内置，`@font-face` 直接引用；发布前确认授权 | 设计还原、合规 |
| D-13 | 后端语言 | **已定：Go 1.24+ sidecar**，详见 §3.9 与开发文档 | 引擎实现、打包、CI |

建议同步在需求文档附录 A 增补 **Q-35（跨平台范围）**，并把 D-01–D-13 作为 Q-36 起的候选决策记录，避免技术方案与产品决策两套编号。

---

## 附录 A：目录结构建议

```
ipcheck/
├─ desktop/                        # 新增：Electron 壳
│  ├─ src/main/
│  │  ├─ index.ts                  # 应用入口、单实例、窗口
│  │  ├─ engine.ts                 # sidecar 拉起、握手、健康检查、回收
│  │  ├─ protocol.ts               # app:// 自定义协议
│  │  ├─ updater.ts                # 更新检查与安装
│  │  └─ platform/
│  │     ├─ index.ts               # 适配层接口与工厂
│  │     ├─ darwin.ts
│  │     ├─ win32.ts
│  │     └─ linux.ts
│  ├─ src/preload/index.ts         # 白名单 IPC
│  └─ build/                       # 图标、entitlements、NSIS 脚本
├─ engine/                         # Go 引擎（独立 sidecar）
│  ├─ cmd/ipcheck-engine/main.go   # 入口：flags/env、监听 0 端口、写握手文件
│  ├─ internal/
│  │  ├─ api/                      # HTTP / SSE / 鉴权 / 中间件
│  │  ├─ store/                    # SQLite、迁移、仓储
│  │  ├─ subscription/             # ss / vmess / trojan / hysteria2 解析
│  │  ├─ mihomo/                   # 进程、端口池、配置生成
│  │  ├─ checks/                   # 出口 IP / AI / 流媒体 / 纯净度 / 测速
│  │  ├─ scoring/                  # 纯净度与推荐
│  │  ├─ export/                   # 配置生成与校验
│  │  ├─ scheduler/                # cron、订阅更新
│  │  ├─ task/                     # 队列、取消、SSE 事件
│  │  └─ platform/                 # 进程组 / Job Object / 路径
│  ├─ testdata/                    # 夹具与 golden 文件
│  └─ go.mod
├─ frontend/                       # 按 06-设计交付重建的 React 面板（headless + CSS 变量，不用 AntD）
├─ runtime/
│  └─ mihomo.lock.json             # 版本与 sha256 锁定
├─ scripts/
│  ├─ build_engine.mjs
│  └─ fetch_mihomo.mjs
├─ packaging/
│  └─ entitlements.mac.plist
└─ .github/workflows/release.yml
```

## 附录 B：关键接口与配置片段

### B.1 启动握手（Electron main 节选）

```ts
// desktop/src/main/engine.ts（节选）
async function startEngine(): Promise<EngineInfo> {
  const token = randomBytes(32).toString('base64url')
  const child = spawn(enginePath(), [], {
    env: { ...process.env, IPCHECK_TOKEN: token, IPCHECK_DATA_DIR: dataDir(), IPCHECK_LOG_LEVEL: 'info' },
    stdio: ['ignore', 'pipe', 'pipe'],
    windowsHide: true,
    detached: process.platform !== 'win32',
  })

  const info = await waitForHandshake(8000)          // 读 runtime/engine.json
  const ok = await waitForHealth(info.port, token, 8000)
  if (!ok) throw new EngineStartError('health check timeout')
  return { ...info, token, child }
}
```

### B.2 引擎入口（Go 节选）

```go
// engine/cmd/ipcheck-engine/main.go（节选）
func main() {
	token := os.Getenv("IPCHECK_TOKEN")
	dataDir := os.Getenv("IPCHECK_DATA_DIR")

	st, err := store.Open(filepath.Join(dataDir, "check.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	ln, err := net.Listen("tcp", "127.0.0.1:0") // 端口交给系统分配
	if err != nil {
		log.Fatal(err)
	}
	defer ln.Close()

	writeHandshake(dataDir, ln.Addr().(*net.TCPAddr).Port) // pid / port / startedAt，0600
	srv := api.New(st, api.Options{Token: token, Version: version})
	if err := http.Serve(ln, srv); err != nil {
		log.Fatal(err)
	}
}
```

### B.3 electron-builder 配置节选

```yaml
appId: com.ipcheck.desktop
productName: IPCheck
directories:
  output: release
  buildResources: desktop/build
files:
  - "desktop/dist/**"
  - "desktop/package.json"
extraResources:
  - from: "build/engine"
    to: "engine"
  - from: "build/mihomo"
    to: "mihomo"
mac:
  target:
    - target: dmg
      arch: [arm64, x64]
    - target: zip          # 自动更新必需
      arch: [arm64, x64]
  hardenedRuntime: true
  entitlements: desktop/build/entitlements.mac.plist
win:
  target:
    - target: nsis
      arch: [x64]
nsis:
  oneClick: true
  perMachine: false        # 按用户安装，避免 UAC
```

### B.4 Go 引擎构建

```bash
# engine/
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -trimpath \
  -ldflags "-s -w -X main.version=$VERSION" \
  -o ../build/engine/ipcheck-engine ./cmd/ipcheck-engine

# Windows 产物加 .exe；Linux 不在本期
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath \
  -ldflags "-s -w -X main.version=$VERSION" \
  -o ../build/engine/ipcheck-engine.exe ./cmd/ipcheck-engine
```

### B.5 平台适配层接口

```ts
export interface AppPaths {
  data: string
  cache: string
  logs: string
  exports: string
}

export interface PlatformAdapter {
  readonly id: 'darwin' | 'win32' | 'linux'
  paths(): AppPaths
  applyWindowChrome(win: BrowserWindow): void
  installTray(model: TrayModel): TrayHandle
  notify(n: NotifyModel): void
  setAutoStart(enabled: boolean): Promise<boolean>
  revealPath(target: string): void
  openExternal(url: string): Promise<void>
  killTree(pid: number): Promise<void>
}
```

## 附录 C：常用命令

```bash
# 开发
pnpm --dir frontend dev
(cd engine && go run ./cmd/ipcheck-engine --dev --port 8787)
pnpm --dir desktop dev

# 测试与构建
(cd engine && go test ./... -race)
node scripts/build_engine.mjs --target mac-arm64
node scripts/fetch_mihomo.mjs --target mac-arm64
pnpm --dir desktop exec electron-builder --mac --arm64
pnpm --dir desktop exec electron-builder --win --x64

# 校验
codesign --verify --deep --strict --verbose=2 "release/mac-arm64/IPCheck.app"
spctl -a -vv "release/mac-arm64/IPCheck.app"
signtool verify /pa "release/IPCheck-Setup-x.x.x-x64.exe"
shasum -a 256 release/*
```

## 附录 D：文档同步清单

| 文档 | 需要的改动 | 时机 |
| --- | --- | --- |
| `README.md` | 「不做 Linux 与 Windows 包」改为 macOS + Windows 双平台；Linux 标注暂缓 | 评审通过后 |
| `PRD-IPCheck Desktop.md` | §4.1 运行形态、附录 A 增补 Q-35；功能口径不变 | 评审通过后 |
| `01-需求分析/IP节点批量检测方案.md` | 不再使用，仅保留历史；不再同步 | 已执行 |
| `07-设计标准/` | 新增 Windows 标题栏、托盘、字体内置三节 | M10 前 |
| `00-项目管理/已知问题清单.md` | 增加杀软误报、字体内置授权、Windows 标题栏三条 | M10 前 |
| `CHANGELOG.md` | 跨平台版本作为独立 minor 记录 | 首个跨平台版本发布时 |
