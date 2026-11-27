# 06-设计交付 · 当前 UI 基线

> **状态：当前有效（2026-11-04）**

本目录是跨平台重建的唯一 UI 来源：

- `stitch/screens/` 与 `stitch/screens-dark/`：93 个界面单元的浅色与深色设计稿，覆盖 7 个产品页、首检引导、抽屉、Sheet、右键菜单、托盘、壳层样张与状态矩阵。
- `stitch/DESIGN.md`：设计系统说明（macOS Aqua、52px 工具栏、34px 表格行、10px 卡片、1px hairline、7 态徽标）。
- `stitch/design-system.json`：颜色、字体、圆角、间距 token；`scripts/gen_tokens.mjs` 生成前端 CSS 变量。
- `stitch/manifest.json`、`stitch/uploaded_70_map.json`：屏与资产的映射记录。

使用规则：

1. 93 屏是设计稿，不是生产代码；实现按 `01-需求分析/IPCheck-Electron-Go-开发文档.md` §6 重建组件。
2. 设计稿里的 Tailwind CDN、Google Fonts、Material Symbols 仅用于预览；生产包必须本地化。
3. 视觉走查以本目录的 Stitch 设计稿、设计系统和 `07-设计图/`、`07-设计图-深色/` 为准；旧原型 `03-原型开发/` 不再作为实现基线。
4. 字体按 D-12 随包内置；Windows 标题栏按 D-11 使用系统控件。
