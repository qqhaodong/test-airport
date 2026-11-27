# DESIGN.md - IPCheck Desktop macOS Aqua Native Design System

## 1. System Overview
- **Name**: IPCheck macOS HIG Aqua System
- **Platform**: Native macOS Desktop Application (macOS Sonoma / Sequoia Aqua)
- **Paradigm**: NavigationSplitView (Left Vibrancy Sidebar 224px) + 52px Unified Toolbar + Inset Grouped Content Canvas.
- **Strict Prohibition**: No Ant Design web admin patterns, no dark navy web sidebars, no underline tabs, no web breadcrumbs.

## 2. Color Palette & WCAG AA Contrast Ratios
### Light Appearance
- Window Background: `#F5F5F7`
- Inset Card Surface: `#FFFFFF`
- Sidebar Background: `rgba(236, 236, 241, 0.82)` with 28px backdrop blur
- Unified Toolbar: `rgba(248, 248, 250, 0.80)` with 24px backdrop blur
- Primary Action: `#007AFF` (Gradient `#1A8CFF` -> `#0061E0`)
- Primary Text: `#1D1D1F` (13.6:1 contrast)
- Secondary Text: `rgba(60, 60, 67, 0.74)` (4.79:1 contrast, WCAG AA pass)
- Caption / Subtext: `rgba(60, 60, 67, 0.78)` (5.34:1 contrast)
- Controls & Input Border: `#8C8C8C` (3.36:1 contrast against `#FFFFFF`, WCAG 1.4.11 pass)
- Hairline Dividers: `rgba(60, 60, 67, 0.14)`

### Dark Appearance
- Window Background: `#1C1C1E`
- Inset Card Surface: `#26262A`
- Sidebar Background: `rgba(38, 38, 42, 0.82)` with 28px backdrop blur
- Unified Toolbar: `rgba(32, 32, 36, 0.80)` with 24px backdrop blur
- Primary Action: `#0066CC` (Gradient `#2897FF` -> `#0066CC`)
- Primary Text: `rgba(255, 255, 255, 0.92)` (12.8:1 contrast)
- Secondary Text: `rgba(235, 235, 245, 0.62)` (6.26:1 contrast)
- Controls & Input Border: `#6E6E73` (3.42:1 contrast against `#1C1C1E`)
- Hairline Dividers: `rgba(255, 255, 255, 0.12)`

### 7-State Triple Encoding Badges (Icon + Chinese Label + Ink Color)
1. OK / Normal: Green Circle `●` + 「正常」+ Light `#1A7431` / Dark `#4ADE80`
2. Region Blocked: Warning Triangle `▲` + 「区域受限」+ Light `#944F00` / Dark `#FBBF24`
3. Risk / Filtered: Shield Alert `✦` + 「风控/拦截」+ Light `#944F00` / Dark `#FBBF24`
4. Timeout: Red Octagon `■` + 「超时」+ Light `#C91B1B` / Dark `#FF7875`
5. TLS Handshake Fail: Purple Diamond `◆` + 「TLS 失败」+ Light `#6B21A8` / Dark `#D8B4FE`
6. DNS Resolution Fail: Blue Hexagon `⬡` + 「DNS 失败」+ Light `#00638A` / Dark `#67E8F9`
7. Skipped / Unchecked: Grey Ring `○` + 「跳过/未测」+ Light `#515154` / Dark `#9CA3AF`

## 3. Typography
- Standard Font Stack: SF Pro Text, SF Pro Display, PingFang SC (苹方)
- Monospace Metrics Stack: SF Mono, JetBrains Mono (used for all IPs, ports, latencies, P95, scores, and config previews)
- Hierarchy:
  - Window Title: 13px Semibold
  - Section Header: 15px Semibold
  - Card Title: 14px Semibold
  - Body Text: 13px Regular
  - Captions / Meta: 11px Medium
  - Numbers & Metrics: 12px / 13px SF Mono tabular-nums

## 4. Components & Elevation
- NSSegmentedControl: Sliding white pill on #F2F2F7 track (Light) or Dark pill #484850 on translucent track.
- NSTableView: 34px compact rows, subtle alternating row tint, no heavy web borders.
- Modal Sheets: Centered 12px-14px corner radius cards over vibrancy backdrop blur.
- Drawers / Inspectors: 540px-640px right panel sliding out with 1px hairline border.
- Floating Capsule Button (#global-fab): Bottom-right pill (46px height, 999px radius) with 88px bottom clearance contract.
