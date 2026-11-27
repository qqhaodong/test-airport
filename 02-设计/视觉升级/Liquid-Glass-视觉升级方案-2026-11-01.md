# IPCheck 视觉升级方案 — Liquid Glass（macOS 26/27）× 中文语境精修

- **方案对象**：`03-原型开发/ipcheck-macos.html`（8493 行，9 屏）
- **方案时间**：2026-11-01
- **设计基准**：macOS 26 "Tahoe" Liquid Glass + macOS 27 "Golden Gate" 修订（2026-09 生效的 HIG 变更）
- **硬约束**：不变更需求与交互——信息架构、九屏结构、全部用户流程、七态三重编码、已验收的无障碍基线**全部不动**
- **现状诊断依据**：第三轮评审实测截图（浅色概览 / 深色节点管理）+ 三轮探针数据

---

## 0. 一句话定位

**当前原型是"结构正确、材质缺席"的 macOS 应用**——窗口骨架、密度节奏、状态编码都对，但三层界面全部是不透明纯色，等于把 macOS 的皮贴在了 Web SaaS 的骨头上。本方案把"骨"换成 Liquid Glass 的三层材质模型，再做一轮中文排印精修，让它看起来是 2026 年的 Mac 原生应用，而不是 2019 年的 Dashboard。

---

## 1. 不变项（先划红线）

| 层 | 不动的 | 理由 |
| --- | --- | --- |
| 交互 | 九屏信息架构、全部流程、按钮位置与行为 | 方案前提 |
| 无障碍 | 墨值档令牌（正文 0.74 / 小字 0.78）、控件边界 3.36:1、十项验收判据 | 已验收基线，**所有新颜色必须复测不破线** |
| 编码 | 七态三重编码（形状+文字+颜色） | 已验收，降饱和只动色值不动结构 |
| 底色 | 窗口画布 `#F5F5F7` / 深色 `#1C1C1E` | 墨值档对比度是按这个底实算的，动底色=全部重算，收益不成比例 |
| 主色 | 系统蓝 `#007AFF`（深色 `#0A84FF`） | macOS 的交互逻辑是"跟随系统 accent"，系统蓝是最正确答案；品牌辨识度交给图标与启动画面 |

> 温润感的实现路径因此明确：**不靠换底色、不靠换主色，靠材质与状态色的饱和度治理。**

---

## 2. 核心改造：三层材质模型（Liquid Glass 的骨架）

Apple 的分层规则一句话：**玻璃只属于 chrome，内容层永远实色**——玻璃压在表格、文档、卡片上会摧毁可读性，这是 HIG 明文禁止的。落到本应用：

```
┌─────────────────────────────────────────────┐
│ Chrome 层（玻璃）                            │
│   侧栏 · 统一工具栏 · FAB · 弹层/抽屉        │
│   → 半透明 + backdrop blur + 边缘高光        │
├─────────────────────────────────────────────┤
│ Content 层（实色）                           │
│   卡片 · 表格 · 图表 · 表单                  │
│   → 不透明的 #FFFFFF / #26262A，靠阴影分层   │
├─────────────────────────────────────────────┤
│ Base 层（画布）                              │
│   #F5F5F7 / #1C1C1E，永恒不动               │
└─────────────────────────────────────────────┘
```

### 2.1 侧栏 —— 从"纯色块"到"贴边玻璃"（最大的一笔）

**现状**：不透明 `rgba(236,236,241,0.82)`，视觉上与内容区割裂，选中项是满宽纯蓝块。
**macOS 26 → 27 的规范变化**：26 引入浮动玻璃侧栏，**27 已回归贴边**（无悬浮留白），内容在侧栏下方折射；**选中行改用 semibold 文字，侧栏图标保留强调色**（不再整体变白）。

改造（对齐 27 方向）：

```css
/* v6 令牌块新增材质令牌 */
:root {
  --glass-sidebar: rgba(240, 240, 244, 0.72);
  --glass-sidebar-blur: 40px;          /* regular material 档 */
  --glass-sidebar-edge: inset 0 0 0 0.5px rgba(255,255,255,0.45); /* 玻璃上缘高光 */
  --glass-toolbar: rgba(245, 245, 247, 0.68);
}
html[data-theme="dark"] {
  --glass-sidebar: rgba(30, 30, 34, 0.72);
  --glass-toolbar: rgba(24, 24, 28, 0.68);
}

.sidebar {
  background: var(--glass-sidebar);
  -webkit-backdrop-filter: blur(var(--glass-sidebar-blur)) saturate(1.8);
  box-shadow: var(--glass-sidebar-edge);
}
```

选中行（macOS 27 语义）：

```css
.source-row.is-selected {
  background: color-mix(in srgb, var(--c-primary) 14%, transparent); /* 淡主色玻璃感填充 */
  font-weight: 600;                /* semibold 文字 */
  color: var(--c-primary-ink);     /* 文字用主色 ink 档，不是纯白 */
}
.source-row.is-selected .row-ico { color: var(--c-primary); }  /* 图标保留色 */
```

**对比度守护**：选中行文字从"白压蓝"改为"primary-ink 压淡蓝底"，实算必须 ≥ 4.5:1（`#0051D5` 压 14% 蓝混合白底 ≈ 5.8:1，达标，实施时探针复测）。

### 2.2 统一工具栏 —— 加"滚动边缘效果"

macOS 26 的标志性细节：内容滚动到工具栏下方时被柔和虚化（scroll edge effect），代替生硬的 hairline 分隔线。

```css
.toolbar {
  background: var(--glass-toolbar);
  -webkit-backdrop-filter: blur(24px) saturate(1.6);
}
/* 滚动边缘：工具栏下缘 12px 渐隐遮罩 */
.toolbar::after {
  content: ''; position: absolute; left: 0; right: 0; bottom: -12px; height: 12px;
  background: linear-gradient(to bottom, var(--glass-toolbar), transparent);
  pointer-events: none;
}
```

### 2.3 卡片 —— 不上玻璃，上"海拔系统"

内容层保持实色（HIG 红线），精致感来自**两层阴影 + 同心圆角**（macOS 27 的 concentric corner 语义）：

```css
/* 现状：0 1px 2px rgba(0,0,0,0.04), 0 0 0 1px rgba(0,0,0,0.06) —— 过淡，卡片"飘"在画布上 */
.panel {
  box-shadow:
    0 0 0 0.5px rgba(0, 0, 0, 0.08),            /* 半像素描边 */
    0 1px 2px rgba(0, 0, 0, 0.04),
    0 4px 12px rgba(0, 0, 0, 0.05);              /* 第二层环境影 */
  border-radius: 10px;
}
html[data-theme="dark"] .panel {
  box-shadow:
    0 0 0 0.5px rgba(255, 255, 255, 0.10),
    0 2px 8px rgba(0, 0, 0, 0.35);
}
/* 卡片内嵌元素（如表格、按钮）圆角 = 外层 10px − 内边距 12px → 8px，同心 */
```

### 2.4 FAB —— 玻璃悬浮舱

FAB 是 chrome 层控件，升为玻璃材质，消除当前"实心蓝块突然砸在内容上"的突兀：

```css
.global-fab {
  background: var(--c-primary);
  -webkit-backdrop-filter: blur(20px) saturate(1.8);
  box-shadow: 0 0 0 0.5px rgba(255,255,255,0.25) inset,   /* 玻璃上缘光 */
              0 8px 24px rgba(0, 122, 255, 0.30),          /* 主色环境影（关键：影随色走） */
              0 2px 6px rgba(0, 0, 0, 0.10);
}
```

### 2.5 窗口失焦退隐

macOS 原生行为：窗口失焦时 chrome "visually recedes"。原型用 CSS 模拟：

```css
.window.is-inactive .sidebar,
.window.is-inactive .toolbar {
  filter: saturate(0.6) opacity(0.9);   /* 玻璃去饱和退后 */
}
```

（演示方式：状态样张页加一张"失焦窗口"样张，与应用真实失焦无关，原型内不抢焦点。）

---

## 3. 颜色治理：从"霓虹"到"雅致"（中国人审美的核心落点）

诊断里最重的两条：深色模式状态色"霓虹感"、每行 3-4 个高饱和胶囊"嘈杂"。中文界面的色彩审美偏好**和谐、克制、温润**——信息靠层级而非靠响度。三步走：

### 3.1 状态胶囊降饱和（七态色值微调，编码不动）

| 态 | 现值（浅/深 ink） | 调整后（浅/深 ink） | 说明 |
| --- | --- | --- | --- |
| OK | `#1A7431` / `#34D399` | `#1A7431` / `#34C08A` | 深色绿降一点蓝相，去荧光感 |
| Geo | `#944F00` / `#FBBF24` | `#944F00` / `#E8B430` | 深色琥珀压饱和 |
| Timeout | `#C91B1B` / `#F87171` | `#C91B1B` / `#F0716E` | 同上 |
| DNS | `#00638A` / `#38BDF8` | `#00638A` / `#5AB8E8` | 深色天蓝去电光感 |

**规则**：浅色档全部不动（已达 AA 且观感克制），只治深色档的高饱和；每改一个值跑一次深色探针，失败数必须保持 1/1 基线。

### 3.2 胶囊密度治理（表格行的"降噪"）

节点管理表每行：状态胶囊 ×1 + AI 徽标 ×3（描边胶囊）+ 纯净分三色条。视觉当量过载。改为：

- **AI 徽标三枚 → 一枚**：`GPT · CLD · GEM` 三个描边胶囊合并为一个"AI 3/3"计数徽标（或三枚 6px 小圆点一行排列），悬停 tooltip 展开明细——**展示层降噪，信息不丢**；
- **状态胶囊做"主行制"**：表格内状态列保留胶囊（用户扫视的主锚点），其余列的彩色文字（延迟红黄绿）降为"数值 + 左侧 3px 色点"，彩色不再满行铺开。

### 3.3 图表轴与 tooltip

- 图表轴文字/网格线：轴标签从当前过淡灰改用已验收的 `--c-text-3`（4.79:1），网格线 `rgba(60,60,67,0.08)`；
- tooltip：黑色圆角气泡 → 玻璃白卡（`rgba(255,255,255,0.85)` + blur + 0.5px 描边），与浅色系统一致；深色对应用 `rgba(44,44,48,0.9)`。

---

## 4. 中文排印精修（"中国人审美"里最实的一条）

### 4.1 正字：显式声明苹方

现状字栈 `Inter, ...` 中文回退到系统字体，拉丁优先 Inter。**macOS 应用的原生逻辑是 SF Pro + 苹方**——Apple 为中英混排做过专门的基线配对，这是 Inter 给不了的：

```css
/* 现状 */
--font-ui: 'Inter', -apple-system, ...;
/* 改为：系统栈优先，Inter 仅作非 macOS 兜底 */
--font-ui: -apple-system, BlinkMacSystemFont, 'SF Pro Text', 'PingFang SC',
           'Inter', 'Helvetica Neue', sans-serif;
--font-mono: 'SF Mono', 'JetBrains Mono', ui-monospace, monospace;  /* 遥测数据 */
```

JetBrains Mono 换 SF Mono 的理由：SF Mono 与 SF/PingFang 同族设计，中英混排的 x 高度、基线更协调；JetBrains Mono 保留为非 macOS 兜底。

### 4.2 中文最小字号 11px → 12px

中文笔画密度高于拉丁字母，11px 中文是可读性下限以下（截图里"共 6 地区"等小字已现疲态）。**全局中文说明文字最小 12px**，10–11px 只保留给纯数字/拉丁（时间戳、单位、IP 端口）。实施时逐处核对，caption 墨值档（0.78）继续罩住所有 ≤12px 文字。

### 4.3 数字与中文的节奏

KPI 大数字用 `font-feature-settings: 'tnum'` 已有（保持），补充：大数字与中文单位之间 gap 从 6px → 8px，给中文小字多一口呼吸。

---

## 5. 组件级改造清单

| # | 组件 | 现状问题 | 改法 | macOS 依据 |
| --- | --- | --- | --- | --- |
| C1 | 主题切换分段控件 | Web 胶囊组观感 | 改 NSSegmentedControl 形：`border-radius: 6px` 外槽 + 滑块白片 + 0.5px 描边，去掉外发光 | 26 segmented control |
| C2 | 侧栏选中行 | 满宽纯蓝块 | 淡主色玻璃填充 + semibold + 图标保留色（§2.1） | 27 sidebar |
| C3 | 图标体系 | 线性/彩色/填充混用 | 全部统一单色线性（SF Symbols 风），彩色仅保留品牌地球标一处 | 26 monochrome icons |
| C4 | 地区分布国旗 | emoji 跨平台不可控 | 国旗 → `HK` `JP` `SG` 两位码文字徽章（mono 11px + 灰底描边） | 一致性 |
| C5 | 红绿灯 | 纯色点、hover 符号细节不足 | 保持现有 focus-visible 成果，hover 显形符号对齐原生（× − +，10px，字重 500） | NSWindow |
| C6 | 表格 hover | 深色下几乎不可见 | 浅色 `rgba(0,0,0,0.03)`（已有）→ 深色 `rgba(255,255,255,0.05)` 显式补上 | NSTableView |
| C7 | 弹层/抽屉 | 实色 | 玻璃材质（同侧栏令牌），内容区仍实色 | 26 popovers |
| C8 | 设置页表单 | — | 不动（已达标），仅随字栈与卡片阴影全局更新 | — |

---

## 6. 动效（克制，三处）

| 动效 | 规格 | 降级 |
| --- | --- | --- |
| 滚动边缘效果 | 工具栏下内容渐隐（§2.2），纯 CSS 无 JS | reduce-motion：关闭渐隐，恢复 hairline |
| 玻璃交互反馈 | 侧栏选中/FAB hover 时 `saturate(1.8→2.0)` + 150ms，模拟 specular 高光位移 | reduce-motion：只留色变 |
| 窗口失焦退隐 | §2.5，200ms ease | 无需（状态切换非动效） |

现有的 FAB 滚动退场、88px 安全区契约、rAF 节流实现**全部保留**——那是上轮拍板成果。

---

## 7. 无障碍守护（本方案的验收线）

1. **每个新色值入令牌前后各跑一次 `probe.js` 浅色+深色**，失败数基线 1/1（唯一豁免项：禁用按钮）；
2. **Reduce Transparency 降级**：`@media (prefers-reduced-transparency: reduce)` 下玻璃层退为实色（`--glass-sidebar: #ECECF1`），对应 macOS 辅助功能行为；
3. 侧栏选中行新配色、状态色深色档调整、图表轴文字——这三处是对比度回归风险点，列入重点复测；
4. 十项验收判据全部保持，本轮不新增判据（视觉升级不引入新的可量化义务，除了：**中文最小字号 12px** 作为新增检查项）。

---

## 8. 落地顺序（建议一次冰冻、三批提交）

| 批次 | 内容 | 风险 | 预估 |
| --- | --- | --- | --- |
| ① 材质批 | §2 三层模型（侧栏/工具栏/卡片阴影/FAB/失焦）+ Reduce Transparency 降级 | 中（视觉变化最大，交互零变化） | 半天 |
| ② 颜色批 | §3 状态色降饱和 + 胶囊治理 + 图表轴/tooltip + 逐值探针 | 低（每值独立验证） | 半天 |
| ③ 排印批 | §4 字栈 + 最小字号 + C1-C8 组件清单 | 低（机械替换） | 半天 |

每批完成后跑全量探针（十项判据 + 中文 12px 新检查项），全绿再进下一批。三批完成即冻结基线，产出新版设计令牌 JSON 与 DESIGN.md 修订（材质章节从 Sonoma/Sequoia 表述更新为 Liquid Glass + 27 修订）。

---

## 9. 本方案不做的事（与"不变更交互"对齐的边界）

- 不换主色、不引入品牌渐变（系统 accent 逻辑优先）
- 不动信息密度与表格行高（当前密度对中国专业工具用户是正确选择，靠 §3.2 降噪而不是减信息）
- 不做 Dock 图标/菜单栏样张的真实化（属真实壳层范畴，原型保持示意图）
- 不上 `backdrop-filter` 的过场动画（Liquid Glass 的"液态"在真实系统由 GPU 渲染，Web 模拟只做静态材质 + 上述三处微动效，克制优先）

---

**方案产出**：UI Designer
**拍板结果**（2026-11-01 用户确认）：① 侧栏选中行改造——**执行**；② AI 徽标三合一——**不改**（保持三枚）；③ SF Mono 替换 JetBrains Mono——**执行**
**执行记录**（2026-11-01 同日落地，三批全部完成）：

| 批次 | 状态 | 关键落地 | 复测 |
| --- | --- | --- | --- |
| ① 材质 | ✅ | LG 材质层（主样式块尾部，唯一来源）：侧栏/工具栏玻璃 + 滚动边缘渐隐 + 选中行 macOS 27 语义 + 卡片海拔 + FAB 环境影 + 失焦退隐 + Reduce Transparency/Motion 双降级。落地修正：实际侧栏容器为 `ASIDE.sidebar`（`.app-sider` 为死代码）；2378/2919 两处历史 `!important` 与 2049 深色高特异性规则需以同等力度覆盖 | 探针 1/1 ✅ |
| ② 颜色 | ✅ | 深色四 ink 降饱和（success/warning/error/cyan）；Chart 组件 patch 扩展 markPoint 标注主题化（原硬编码黑底白字）；深色表格 hover 显式补上。调整项：AI 徽标保持三枚（拍板）；国旗 emoji 保留（macOS 专属应用渲染由系统保证，跨平台失控前提不成立）；ECharts 轴墨值实测已达 4.9:1 无需动 | 深色 1/1 ✅ |
| ③ 排印 | ✅ | v6 字栈切系统栈（SF Pro + 苹方显式配对，Inter 兜底）；SF Mono 优先（拍板）；11 条纯中文说明类提升 12px；分段控件 12px；KPI 数字-单位间距 8px | 四视口 0 溢出 ✅ |

**最终复测**（`/tmp/ipcheck-mac/lg4-*.json`）：对比度浅色 1 / 深色 1（均为禁用态豁免项）、0 运行时错误、768/1024/1440 三档 0 溢出、FAB 26px 恒定间隙——十项验收判据 + 中文 12px 新检查项全绿。
**文档同步**：`设计令牌-桌面原生.json` → v0.7-liquid-glass（新增 liquid_glass 段、深色降饱和记录、字栈更新）；`DESIGN.md` 品牌段/排印段/海拔段改写为 Liquid Glass 三层模型。
**基线冻结**：当前 8559 行版本为 Liquid Glass 视觉基线；改前备份 `/tmp/ipcheck-mac/backup-before-lg.html`。
