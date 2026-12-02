#!/usr/bin/env node
/**
 * 从 Stitch 设计交付的 design-system.json 生成 CSS 变量。
 *
 * 单一取值来源：
 * - 颜色 / 圆角 / 字体：06-设计交付/stitch/design-system.json
 * - 表面材质、字号阶梯、控件尺寸：06-设计交付/stitch/DESIGN.md 与 07-设计标准
 *
 * 父项目资料只读；若在外部分支构建、父目录不存在，则回退到本仓库的快照。
 */
import { mkdir, readFile, writeFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const here = path.dirname(fileURLToPath(import.meta.url))
const root = path.resolve(here, '..')
const parentDesign = path.resolve(root, '../../06-设计交付/stitch/design-system.json')
const snapshot = path.join(root, 'design/design-system.snapshot.json')
const outFile = path.join(root, 'packages/ui/src/styles/tokens.css')

const sourcePath = process.env.IPCHECK_DESIGN_SYSTEM || parentDesign

async function loadDesignSystem() {
  for (const candidate of [sourcePath, snapshot]) {
    try {
      const raw = await readFile(candidate, 'utf8')
      return { data: JSON.parse(raw), used: candidate }
    } catch {
      // 尝试下一个来源
    }
  }
  throw new Error(
    '无法读取 design-system.json：父项目设计与本地快照都不存在。请设置 IPCHECK_DESIGN_SYSTEM 指向设计系统文件。',
  )
}

const { data, used } = await loadDesignSystem()
const colors = data?.theme?.colors ?? {}
const fonts = data?.theme?.fonts ?? {}

function pick(value, fallback) {
  return typeof value === 'string' && value.trim() !== '' ? value : fallback
}

const c = {
  primary: pick(colors.primary, '#007aff'),
  primaryAccessible: pick(colors.primaryAccessible, '#0071e3'),
  primaryDark: pick(colors.primaryDark, '#0066cc'),
  success: pick(colors.success, '#28cd41'),
  successDark: pick(colors.successDark, '#30d158'),
  warning: pick(colors.warning, '#ff9500'),
  warningDark: pick(colors.warningDark, '#ff9f0a'),
  error: pick(colors.error, '#ff3b30'),
  errorDark: pick(colors.errorDark, '#ff453a'),
  info: pick(colors.info, '#32ade6'),
  infoDark: pick(colors.infoDark, '#64d2ff'),
  borderLight: pick(colors.borderLight, '#8c8c8c'),
  borderDark: pick(colors.borderDark, '#6e6e73'),
  windowLight: pick(data?.theme?.backgroundColorLight, '#f5f5f7'),
  windowDark: pick(data?.theme?.backgroundColorDark, '#1c1c1e'),
  neutral: pick(data?.theme?.neutralColor, '#1c1c1e'),
}

const roundness = String(data?.theme?.roundness ?? 'ROUND_TEN').match(/\d+/)?.[0] ?? '10'

const css = `/*
 * 自动生成，请勿手改。
 * 生成命令：pnpm gen:tokens
 * 生成来源：${(path.relative(root, used) || used).split(path.sep).join('/')}
 * 设计系统：${data?.name ?? 'IPCheck macOS HIG Aqua System'}
 * 颜色与圆角来自 design-system.json；表面材质、字号、控件尺寸来自 DESIGN.md / 07-设计标准。
 */

:root {
  color-scheme: light;

  /* 表面 */
  --color-bg-window: ${c.windowLight};
  --color-bg-card: #ffffff;
  --color-bg-sidebar: rgba(236, 236, 241, 0.82);
  --color-bg-toolbar: rgba(248, 248, 250, 0.8);
  --color-bg-inset: #f0f0f4;
  --color-bg-inset-strong: #e8e8ed;
  --color-bg-hover: rgba(0, 0, 0, 0.045);
  --color-bg-selected: #e1e1e6;
  --color-bg-overlay: rgba(28, 28, 30, 0.28);

  /* 文本：-ink 档用于文字与图标，亮色档只用于填充与状态点 */
  --color-text-primary: #1d1d1f;
  --color-text-secondary: rgba(60, 60, 67, 0.74);
  --color-text-caption: rgba(60, 60, 67, 0.78);
  /* 三级文字压在 inset 底上也要 ≥4.5:1，所以比 HIG 默认值更实 */
  --color-text-tertiary: rgba(60, 60, 67, 0.76);
  --color-text-inverse: #ffffff;

  /* 描边 */
  --color-border-hairline: rgba(60, 60, 67, 0.14);
  --color-border-strong: rgba(60, 60, 67, 0.28);
  --color-border-control: ${c.borderLight};

  /* 品牌与语义色 */
  /* 品牌蓝只承担三件事：主操作按钮、当前导航、表单控件的激活态。
   * 浅色用 #0071e3：白字按钮与蓝字链接都 ≥4.5:1（原 #007aff 只有 4.02:1）。 */
  --color-accent: ${c.primaryAccessible};
  --color-accent-strong: #0061e0;
  --color-accent-soft: rgba(0, 122, 255, 0.1);
  --color-accent-contrast: #ffffff;
  --color-link: var(--color-accent);
  --focus-ink: var(--color-accent);
  --color-success: ${c.success};
  --color-warning: ${c.warning};
  --color-danger: ${c.error};
  --color-info: ${c.info};
  --color-focus-ring: rgba(0, 122, 255, 0.45);

  /* 7 态徽标墨值档（DESIGN.md §2） */
  --status-ok-ink: #1a7431;
  --status-warn-ink: #944f00;
  --status-error-ink: #c91b1b;
  --status-tls-ink: #6b21a8;
  --status-dns-ink: #00638a;
  --status-skip-ink: #515154;
  --status-ok-soft: rgba(40, 205, 65, 0.12);
  --status-warn-soft: rgba(255, 149, 0, 0.14);
  --status-error-soft: rgba(255, 59, 48, 0.12);
  --status-tls-soft: rgba(107, 33, 168, 0.1);
  --status-dns-soft: rgba(0, 99, 138, 0.1);
  --status-skip-soft: rgba(81, 81, 84, 0.1);

  /* 数据可视化：进度条与对比条按健康度着色，不再一律品牌蓝（品牌蓝留给可点击控件）。
   * 中性条用降饱和的蓝，与 --color-accent 的按钮蓝区分开。 */
  --data-good: var(--color-success);
  --data-fair: var(--color-warning);
  --data-poor: var(--color-danger);
  --data-neutral: color-mix(in srgb, var(--color-accent) 72%, var(--color-bg-inset-strong));

  /* 字体（D-12：发布前需内置授权字体，当前使用系统字体栈） */
  --font-ui: -apple-system, BlinkMacSystemFont, "SF Pro Text", "PingFang SC",
    "Helvetica Neue", "Microsoft YaHei", sans-serif;
  --font-display: "SF Pro Display", -apple-system, BlinkMacSystemFont, "PingFang SC",
    "Helvetica Neue", sans-serif;
  --font-mono: "SF Mono", "JetBrains Mono", ui-monospace, SFMono-Regular, Menlo, monospace;

  /* 字号阶梯（CSS px）：核心指标 / 页面标题 / 卡片标题 / 功能文本 / 辅助数据 / 表头·徽标·元数据。
   * 功能文本保持 15px 可读基线；标题靠字号与字重拉开，次级信息降到 13 / 12px。 */
  --text-metric: 26px;
  --text-section: 17px;
  --text-card-title: 16px;
  --text-body: 15px;
  --text-body-sm: 13px;
  --text-caption: 12px;
  --text-micro: 12px;
  --weight-regular: 400;
  --weight-medium: 500;
  --weight-semibold: 600;
  --weight-bold: 700;
  --leading-metric: 1.2;
  --leading-tight: 1.25;
  --leading-normal: 1.45;
  --leading-relaxed: 1.6;
  --tracking-tight: -0.01em;

  /* 间距 */
  --space-0: 0;
  --space-1: 4px;
  --space-2: 8px;
  --space-3: 12px;
  --space-4: 16px;
  --space-5: 24px;
  --space-6: 32px;
  --space-7: 40px;
  --space-8: 48px;

  /* 几何 */
  --radius-card: ${roundness}px;
  --radius-control: 8px;
  --radius-pill: 999px;
  --radius-sheet: 14px;
  --radius-inset: 6px;
  --control-height: 28px;
  --control-height-lg: 34px;
  --row-height: 34px;
  --table-head-height: 28px;
  --layout-sidebar: 224px;
  --layout-toolbar: 52px;
  --layout-traffic-light-gutter: 78px;
  --layout-content-pad: 24px;
  --layout-content-max: 1320px;
  --layout-fab-clearance: 88px;

  /* 阴影与层级 */
  --shadow-card: 0 1px 2px rgba(0, 0, 0, 0.04);
  --shadow-toolbar: 0 1px 0 rgba(0, 0, 0, 0.04);
  --shadow-sheet: 0 24px 64px rgba(0, 0, 0, 0.22), 0 2px 6px rgba(0, 0, 0, 0.08);
  --shadow-focus: 0 0 0 3px var(--color-focus-ring);
  --z-sidebar: 20;
  --z-toolbar: 30;
  --z-banner: 40;
  --z-overlay: 100;
  --z-sheet: 110;
  --z-toast: 200;

  /* 动效 */
  --motion-fast: 120ms;
  --motion-base: 180ms;
  --ease-standard: cubic-bezier(0.2, 0.7, 0.2, 1);
}

[data-theme='dark'] {
  color-scheme: dark;

  --color-bg-window: ${c.windowDark};
  --color-bg-card: #26262a;
  --color-bg-sidebar: rgba(38, 38, 42, 0.82);
  --color-bg-toolbar: rgba(32, 32, 36, 0.8);
  --color-bg-inset: #2c2c30;
  --color-bg-inset-strong: #34343a;
  --color-bg-hover: rgba(255, 255, 255, 0.06);
  --color-bg-selected: #3a3a3f;
  --color-bg-overlay: rgba(0, 0, 0, 0.48);

  --color-text-primary: rgba(255, 255, 255, 0.92);
  --color-text-secondary: rgba(235, 235, 245, 0.62);
  --color-text-caption: rgba(235, 235, 245, 0.72);
  --color-text-tertiary: rgba(235, 235, 245, 0.56);
  --color-text-inverse: #1c1c1e;

  --color-border-hairline: rgba(255, 255, 255, 0.12);
  --color-border-strong: rgba(255, 255, 255, 0.24);
  --color-border-control: ${c.borderDark};

  /* 深色下按钮底色与文字链接的亮度需求互斥：按钮保留 #0066cc（白字 5.57:1），
   * 链接 / 焦点环改走更亮的 --color-link / --focus-ink。 */
  --color-accent: ${c.primaryDark};
  --color-accent-strong: #2897ff;
  --color-link: #4aa8ff;
  --focus-ink: var(--color-accent-strong);
  --color-accent-soft: rgba(40, 151, 255, 0.16);
  --color-success: ${c.successDark};
  --color-warning: ${c.warningDark};
  --color-danger: ${c.errorDark};
  --color-info: ${c.infoDark};
  --color-focus-ring: rgba(40, 151, 255, 0.5);

  --status-ok-ink: #4ade80;
  --status-warn-ink: #fbbf24;
  --status-error-ink: #ff7875;
  --status-tls-ink: #d8b4fe;
  --status-dns-ink: #67e8f9;
  --status-skip-ink: #9ca3af;
  --status-ok-soft: rgba(74, 222, 128, 0.14);
  --status-warn-soft: rgba(251, 191, 36, 0.14);
  --status-error-soft: rgba(255, 120, 117, 0.14);
  --status-tls-soft: rgba(216, 180, 254, 0.14);
  --status-dns-soft: rgba(103, 232, 249, 0.14);
  --status-skip-soft: rgba(156, 163, 175, 0.14);

  --shadow-card: 0 1px 0 rgba(255, 255, 255, 0.04), 0 2px 8px rgba(0, 0, 0, 0.24);
  --shadow-toolbar: 0 1px 0 rgba(255, 255, 255, 0.06);
  --shadow-sheet: 0 28px 72px rgba(0, 0, 0, 0.55), 0 2px 8px rgba(0, 0, 0, 0.4);
}

/* 字体在发布版按 D-12 内置；当前构建使用系统字体栈，见 docs/implementation-progress.md 发布阻碍。 */
`

await mkdir(path.dirname(outFile), { recursive: true })
await writeFile(outFile, css, 'utf8')
console.log(`tokens.css 已生成：${path.relative(root, outFile)}（来源 ${path.relative(root, used)}）`)
console.log(`字体族：${fonts.titleFont ?? 'SF Pro Display'} / ${fonts.bodyFont ?? 'SF Pro Text'} / ${fonts.monoFont ?? 'SF Mono'}`)
