#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""
Generates the remaining 70 screens for IPCheck Desktop to complete all 93 units in Stitch.
Adheres strictly to macOS Sonoma/Sequoia HIG Aqua Native:
- Clean 46px titlebar
- Traffic lights + single clean title
- NO hallucinated web tabs (no 'Diagnostic View', no 'Traffic Logs')
- NO fake widgets (no '引擎空间' capsule)
- Inset grouped cards, SF Mono metrics, authentic status indicators
"""

import os, json

OUTPUT_DIR = "06-设计交付/stitch/screens"
os.makedirs(OUTPUT_DIR, exist_ok=True)

def render_window(page_title, active_nav, content_html, right_actions_html="", fab_html=""):
    nav_items = [
        ("overview", "dashboard", "概览"),
        ("nodes", "lan", "节点管理"),
        ("runs", "history", "检查任务"),
        ("trends", "trending_up", "趋势分析"),
        ("recommend", "stars", "节点推荐"),
        ("export", "ios_share", "配置导出"),
        ("settings", "settings", "设置"),
    ]
    
    nav_links = []
    for key, icon, label in nav_items:
        is_active = (key == active_nav)
        if is_active:
            nav_links.append(f'''
            <a class="bg-surface-container-highest text-primary font-headline-sm rounded-lg flex items-center justify-between px-3 py-1.5 transition-all shadow-xs" href="#">
              <div class="flex items-center gap-2.5">
                <span class="material-symbols-outlined text-[18px]" style="font-variation-settings: 'FILL' 1;">{icon}</span>
                <span class="text-body-medium font-body-medium font-medium">{label}</span>
              </div>
              <span class="w-1.5 h-1.5 rounded-full bg-primary"></span>
            </a>''')
        else:
            nav_links.append(f'''
            <a class="text-on-surface-variant font-body-default hover:bg-surface-container-high hover:text-on-surface rounded-lg flex items-center gap-2.5 px-3 py-1.5 transition-colors" href="#">
              <span class="material-symbols-outlined text-[18px]">{icon}</span>
              <span class="text-body-medium font-body-medium">{label}</span>
            </a>''')
            
    nav_html = "\n".join(nav_links)
    
    return f'''<!DOCTYPE html>
<html class="h-full" lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta content="width=device-width, initial-scale=1.0" name="viewport">
  <title>IPCheck - {page_title}</title>
  <link href="https://fonts.googleapis.com" rel="preconnect">
  <link crossorigin="" href="https://fonts.gstatic.com" rel="preconnect">
  <link href="https://fonts.googleapis.com/css2?family=Inter:wght@400;500;600;700&family=JetBrains+Mono:wght@400;500;600&display=swap" rel="stylesheet">
  <link href="https://fonts.googleapis.com/css2?family=Material+Symbols+Outlined:wght@400;500;600;700&display=swap" rel="stylesheet">
  <script src="https://cdn.tailwindcss.com"></script>
  <script>
    tailwind.config = {{
      theme: {{
        extend: {{
          colors: {{
            surface: "#f5f5f7",
            "surface-container-lowest": "#ffffff",
            "surface-container-low": "#f0f0f4",
            "surface-container": "#e8e8ed",
            "surface-container-high": "#e1e1e6",
            "surface-container-highest": "#d8d8de",
            "on-surface": "#1d1d1f",
            "on-surface-variant": "#6e6e73",
            "outline-variant": "rgba(60, 60, 67, 0.14)",
            primary: "#0071e3",
            "primary-container": "#e1f0ff",
            "on-primary": "#ffffff",
            success: "#28cd41",
            warning: "#ff9500",
            danger: "#ff3b30",
          }},
          fontFamily: {{
            sans: ["Inter", "-apple-system", "BlinkMacSystemFont", "PingFang SC", "sans-serif"],
            mono: ["JetBrains Mono", "SF Mono", "monospace"],
          }}
        }}
      }}
    }};
  </script>
  <style>
    body {{ font-family: -apple-system, BlinkMacSystemFont, "SF Pro Text", "Inter", "PingFang SC", sans-serif; }}
    .mono {{ font-family: "JetBrains Mono", "SF Mono", monospace; }}
    .squircle {{ border-radius: 12px; }}
  </style>
</head>
<body class="bg-surface text-on-surface h-full flex flex-col overflow-hidden select-none antialiased">
  <!-- macOS Standard 46px Clean Titlebar -->
  <header class="h-[46px] bg-white/80 backdrop-blur-md border-b border-outline-variant flex items-center justify-between px-4 shrink-0 z-30">
    <div class="flex items-center gap-3">
      <div class="flex items-center gap-2 pr-1">
        <span class="w-3 h-3 rounded-full bg-[#ff5f56] border border-[#e0443e] inline-block"></span>
        <span class="w-3 h-3 rounded-full bg-[#ffbd2e] border border-[#dea123] inline-block"></span>
        <span class="w-3 h-3 rounded-full bg-[#27c93f] border border-[#1aab29] inline-block"></span>
      </div>
      <div class="h-4 w-[1px] bg-outline-variant"></div>
      <h1 class="text-[13px] font-semibold text-on-surface tracking-tight">{page_title}</h1>
    </div>
    
    <div class="flex items-center gap-2">
      {right_actions_html}
    </div>
  </header>

  <div class="flex-1 flex overflow-hidden">
    <!-- Sidebar -->
    <aside class="w-56 bg-surface-container-low/70 backdrop-blur-xl border-r border-outline-variant flex flex-col justify-between p-3 shrink-0">
      <div class="flex flex-col gap-5">
        <div class="flex items-center gap-2.5 px-2 pt-1">
          <div class="w-6 h-6 rounded-md bg-primary flex items-center justify-center text-white shadow-xs">
            <span class="material-symbols-outlined text-[15px]">hub</span>
          </div>
          <span class="font-bold text-xs tracking-tight text-on-surface">IPCheck 体检台</span>
        </div>
        <nav class="flex flex-col gap-1">
          {nav_html}
        </nav>
      </div>

      <div class="p-2.5 bg-surface-container-lowest/80 rounded-xl border border-outline-variant/60 flex items-center justify-between text-xs shadow-xs">
        <div class="flex items-center gap-2">
          <span class="w-2 h-2 rounded-full bg-emerald-500 animate-pulse"></span>
          <span class="text-[11px] font-medium text-on-surface">内核运行中</span>
        </div>
        <span class="text-[10px] text-on-surface-variant mono">v1.19.2</span>
      </div>
    </aside>

    <!-- Main Content Area -->
    <main class="flex-1 bg-surface overflow-y-auto p-6 relative">
      {content_html}
      {fab_html}
    </main>
  </div>
</body>
</html>'''

screens = {}

# 02: P-02-概览-首检引导入口条
screens[2] = ("02_overview_guide_banner.html", "概览 · 首检引导入口", "overview", '''
<div class="flex flex-col gap-5">
  <!-- Guidance Ribbon -->
  <div class="bg-gradient-to-r from-blue-500/10 via-primary/5 to-transparent border border-primary/20 rounded-xl p-3.5 flex items-center justify-between shadow-xs">
    <div class="flex items-center gap-3">
      <div class="w-8 h-8 rounded-lg bg-primary text-white flex items-center justify-center">
        <span class="material-symbols-outlined text-[20px]">explore</span>
      </div>
      <div class="flex flex-col">
        <span class="text-xs font-bold text-on-surface">第一次体检未完成 · 步骤 2 / 3 (全网体检)</span>
        <span class="text-[11px] text-on-surface-variant">已导入订阅包含 62 个节点，点击继续执行全网延迟与流媒体可用性校验</span>
      </div>
    </div>
    <div class="flex items-center gap-2">
      <button class="px-3 py-1 bg-primary text-white text-xs font-semibold rounded-lg hover:bg-primary/90 transition-colors">继续向导</button>
      <button class="px-2 py-1 text-on-surface-variant text-xs hover:text-on-surface transition-colors">稍后再说</button>
    </div>
  </div>

  <!-- KPI Row -->
  <div class="grid grid-cols-4 gap-4">
    <div class="bg-white p-4 squircle border border-outline-variant shadow-xs">
      <div class="text-[11px] font-medium text-on-surface-variant">节点总数</div>
      <div class="text-2xl font-bold mono mt-1">62 <span class="text-xs text-on-surface-variant font-normal">个节点</span></div>
      <div class="text-[10px] text-emerald-600 mt-2 font-medium">● 58 可用 · 4 异常</div>
    </div>
    <div class="bg-white p-4 squircle border border-outline-variant shadow-xs">
      <div class="text-[11px] font-medium text-on-surface-variant">AI 全可用节点</div>
      <div class="text-2xl font-bold mono mt-1">28 <span class="text-xs text-on-surface-variant font-normal">个</span></div>
      <div class="text-[10px] text-primary mt-2 font-medium">45% 占比达标</div>
    </div>
    <div class="bg-white p-4 squircle border border-outline-variant shadow-xs">
      <div class="text-[11px] font-medium text-on-surface-variant">平均 Google 延迟</div>
      <div class="text-2xl font-bold mono mt-1">118 <span class="text-xs text-on-surface-variant font-normal">ms</span></div>
      <div class="text-[10px] text-emerald-600 mt-2 font-medium">较上次 -12ms</div>
    </div>
    <div class="bg-white p-4 squircle border border-outline-variant shadow-xs">
      <div class="text-[11px] font-medium text-on-surface-variant">优质推荐节点</div>
      <div class="text-2xl font-bold mono mt-1">14 <span class="text-xs text-on-surface-variant font-normal">个候选</span></div>
      <div class="text-[10px] text-emerald-600 mt-2 font-medium">综合评分 > 85</div>
    </div>
  </div>
</div>
''')

# 04: P-04-首检引导-第1步-导入失败
screens[4] = ("04_guide_step1_error.html", "首检向导 · 导入订阅失败", "overview", '''
<div class="fixed inset-0 bg-black/40 backdrop-blur-sm z-50 flex items-center justify-center p-6">
  <div class="w-[540px] bg-white rounded-2xl shadow-2xl border border-outline-variant overflow-hidden flex flex-col">
    <div class="px-6 py-4 border-b border-outline-variant flex items-center justify-between">
      <div class="flex items-center gap-2">
        <span class="w-6 h-6 rounded-full bg-red-500/10 text-red-600 flex items-center justify-center font-bold text-xs">!</span>
        <span class="font-bold text-sm">第一步：导入机场或自建订阅</span>
      </div>
      <span class="text-xs text-on-surface-variant mono">步骤 1 / 3</span>
    </div>
    <div class="p-6 flex flex-col gap-4">
      <div class="p-3 bg-red-50 border border-red-200 rounded-xl flex items-start gap-3 text-xs text-red-800">
        <span class="material-symbols-outlined text-[18px] text-red-600 shrink-0">error</span>
        <div class="flex flex-col gap-1">
          <span class="font-bold">订阅解析失败 (ERR_SUB_PARSE_INVALID_YAML)</span>
          <span class="text-[11px] text-red-700">未能从返回的内容中解析出 proxies 节点列表。请确认订阅链接是否为标准 Clash 或 Sing-box 格式，或者切换为本地 YAML 导入。</span>
        </div>
      </div>
      <div class="flex flex-col gap-1.5">
        <label class="text-xs font-semibold text-on-surface">订阅链接 (URL)</label>
        <input type="text" value="https://sub.airport.example.com/api/v1/client/subscribe?token=invalid_99" class="w-full px-3 py-2 rounded-lg border border-red-400 bg-red-50/20 text-xs font-mono">
      </div>
    </div>
    <div class="px-6 py-3.5 bg-surface-container-low border-t border-outline-variant flex items-center justify-between">
      <button class="px-3 py-1.5 rounded-lg border border-outline-variant text-xs hover:bg-surface-container">改用本地文件</button>
      <div class="flex items-center gap-2">
        <button class="px-3 py-1.5 rounded-lg border border-outline-variant text-xs hover:bg-surface-container">取消</button>
        <button class="px-4 py-1.5 bg-primary text-white text-xs font-semibold rounded-lg hover:bg-primary/90">重新解析</button>
      </div>
    </div>
  </div>
</div>
''')

# 06: P-06-首检引导-第2步-检查中
screens[6] = ("06_guide_step2_checking.html", "首检向导 · 检查运行中", "overview", '''
<div class="fixed inset-0 bg-black/40 backdrop-blur-sm z-50 flex items-center justify-center p-6">
  <div class="w-[580px] bg-white rounded-2xl shadow-2xl border border-outline-variant overflow-hidden flex flex-col">
    <div class="px-6 py-4 border-b border-outline-variant flex items-center justify-between">
      <span class="font-bold text-sm">第二步：节点连通性与流媒体体检</span>
      <span class="text-xs text-primary font-semibold mono">38% 正在执行</span>
    </div>
    <div class="p-6 flex flex-col gap-5">
      <div class="flex flex-col gap-2">
        <div class="flex items-center justify-between text-xs">
          <span class="font-medium text-on-surface">正在拨测: 香港 03 BGP 高速专线</span>
          <span class="mono text-on-surface-variant">24 / 62 节点</span>
        </div>
        <div class="w-full h-2 rounded-full bg-surface-container-highest overflow-hidden">
          <div class="h-full bg-primary rounded-full" style="width: 38%;"></div>
        </div>
      </div>
      <div class="bg-surface-container-low rounded-xl p-3 border border-outline-variant/60 font-mono text-[11px] flex flex-col gap-1 text-on-surface-variant">
        <div>[01:14:20] [TEST] 日本 01 延迟: 62ms · Google: OK · ChatGPT: 网页可用</div>
        <div>[01:14:22] [TEST] 新加坡 02 延迟: 84ms · Google: OK · Claude: 解锁</div>
        <div class="text-primary font-semibold animate-pulse">[01:14:25] [RUN] 正在连接 香港 03 BGP (45.120.88.19)...</div>
      </div>
    </div>
    <div class="px-6 py-3.5 bg-surface-container-low border-t border-outline-variant flex items-center justify-between">
      <span class="text-xs text-on-surface-variant">预计还需 35 秒</span>
      <button class="px-3 py-1.5 rounded-lg border border-red-300 text-red-600 text-xs font-semibold hover:bg-red-50">中止体检</button>
    </div>
  </div>
</div>
''')

# 07: P-07-首检引导-第2步-内核不可用
screens[7] = ("07_guide_step2_kernel_down.html", "首检向导 · 内核不可用", "overview", '''
<div class="fixed inset-0 bg-black/40 backdrop-blur-sm z-50 flex items-center justify-center p-6">
  <div class="w-[540px] bg-white rounded-2xl shadow-2xl border border-outline-variant overflow-hidden flex flex-col">
    <div class="px-6 py-4 border-b border-outline-variant flex items-center justify-between">
      <span class="font-bold text-sm text-red-600 flex items-center gap-2">
        <span class="material-symbols-outlined text-[18px]">warning</span>
        第二步：内核连接异常
      </span>
      <span class="text-xs text-on-surface-variant mono">ERR_KERNEL_DOWN</span>
    </div>
    <div class="p-6 flex flex-col gap-4 text-xs">
      <div class="p-3.5 bg-red-50 border border-red-200 rounded-xl text-red-800 leading-relaxed">
        无法连接本地 Mihomo 内核控制端口 (127.0.0.1:19090)。内核未启动或端口被其他代理软件占用。
      </div>
      <div class="flex flex-col gap-2 bg-surface-container-low p-3 rounded-xl border border-outline-variant">
        <span class="font-semibold text-on-surface">排障建议：</span>
        <span class="text-on-surface-variant">1. 点击下方「重启内置内核」重新拉起独立进程</span>
        <span class="text-on-surface-variant">2. 检查是否有 Clash Verge / ClashX 正在运行并占用了 19090 端口</span>
      </div>
    </div>
    <div class="px-6 py-3.5 bg-surface-container-low border-t border-outline-variant flex items-center justify-between">
      <button class="px-3 py-1.5 rounded-lg border border-outline-variant text-xs hover:bg-surface-container">更改端口设置</button>
      <div class="flex items-center gap-2">
        <button class="px-3 py-1.5 rounded-lg border border-outline-variant text-xs hover:bg-surface-container">退出向导</button>
        <button class="px-4 py-1.5 bg-primary text-white text-xs font-semibold rounded-lg hover:bg-primary/90">重启内置内核</button>
      </div>
    </div>
  </div>
</div>
''')

# 09: P-09-首检引导-第3步-0候选
screens[9] = ("09_guide_step3_zero_cand.html", "首检向导 · 0 候选节点", "overview", '''
<div class="fixed inset-0 bg-black/40 backdrop-blur-sm z-50 flex items-center justify-center p-6">
  <div class="w-[560px] bg-white rounded-2xl shadow-2xl border border-outline-variant overflow-hidden flex flex-col">
    <div class="px-6 py-4 border-b border-outline-variant flex items-center justify-between">
      <span class="font-bold text-sm">第三步：推荐结果 (0 候选)</span>
      <span class="text-xs text-amber-600 font-semibold mono">需放宽条件</span>
    </div>
    <div class="p-8 flex flex-col items-center justify-center gap-3 text-center">
      <div class="w-12 h-12 rounded-full bg-amber-500/10 text-amber-600 flex items-center justify-center">
        <span class="material-symbols-outlined text-[24px]">filter_alt_off</span>
      </div>
      <span class="font-bold text-sm text-on-surface">未筛选出符合严苛条件的节点</span>
      <p class="text-xs text-on-surface-variant max-w-sm">当前推荐策略要求「延迟 < 100ms 且 ChatGPT + Claude 全解锁」，本次检查的 62 个节点无一全部达标。</p>
      <div class="flex items-center gap-2 mt-2">
        <button class="px-4 py-2 bg-primary text-white text-xs font-semibold rounded-lg hover:bg-primary/90">放宽至「延迟 < 200ms」</button>
        <button class="px-3 py-2 border border-outline-variant text-xs rounded-lg hover:bg-surface-container">去调整策略权重</button>
      </div>
    </div>
    <div class="px-6 py-3.5 bg-surface-container-low border-t border-outline-variant flex items-center justify-end">
      <button class="px-4 py-1.5 bg-surface-container-highest text-on-surface text-xs font-semibold rounded-lg hover:bg-surface-container">跳过直接进入大盘</button>
    </div>
  </div>
</div>
''')

# 10: P-10-首检引导入口条
screens[10] = ("10_guide_entry_bar.html", "首检引导 · 全局横幅样张", "overview", '''
<div class="p-6 bg-white squircle border border-outline-variant shadow-xs flex flex-col gap-4">
  <div class="text-xs font-bold text-on-surface">全局常驻引导条样张展示</div>
  <div class="bg-primary/10 border border-primary/25 rounded-xl p-3.5 flex items-center justify-between">
    <div class="flex items-center gap-3">
      <div class="w-7 h-7 rounded-lg bg-primary text-white flex items-center justify-center">
        <span class="material-symbols-outlined text-[16px]">flag</span>
      </div>
      <div class="flex flex-col">
        <span class="text-xs font-semibold text-primary">第一次检查未完成 · 步骤 2 / 3</span>
        <span class="text-[11px] text-on-surface-variant">请继续执行全网体检以生成首批推荐主力节点与延迟基线</span>
      </div>
    </div>
    <div class="flex items-center gap-2">
      <button class="px-3 py-1 bg-primary text-white text-xs rounded-md font-semibold">继续校准</button>
      <button class="px-2 py-1 text-xs text-on-surface-variant">不再提示</button>
    </div>
  </div>
</div>
''')

# 12: P-12-节点管理-空态
screens[12] = ("12_nodes_empty.html", "节点管理 · 空状态", "nodes", '''
<div class="h-full flex flex-col items-center justify-center gap-4 text-center p-12">
  <div class="w-16 h-16 rounded-2xl bg-surface-container-high flex items-center justify-center text-on-surface-variant">
    <span class="material-symbols-outlined text-[32px]">folder_open</span>
  </div>
  <div class="flex flex-col gap-1">
    <span class="text-sm font-bold text-on-surface">暂无任何节点配置</span>
    <span class="text-xs text-on-surface-variant">您尚未添加任何订阅链接或本地 YAML 配置文件</span>
  </div>
  <div class="flex items-center gap-3 mt-2">
    <button class="px-4 py-2 bg-primary text-white text-xs font-semibold rounded-lg hover:bg-primary/90 flex items-center gap-1.5 shadow-xs">
      <span class="material-symbols-outlined text-[16px]">add_link</span>
      <span>导入订阅链接</span>
    </button>
    <button class="px-4 py-2 bg-white border border-outline-variant text-xs font-semibold rounded-lg hover:bg-surface-container flex items-center gap-1.5 shadow-xs">
      <span class="material-symbols-outlined text-[16px]">upload_file</span>
      <span>导入本地 YAML</span>
    </button>
  </div>
</div>
''')

# 19: P-19-订阅导入弹窗-本地YAML
screens[19] = ("19_import_yaml.html", "订阅导入 · 本地 YAML", "nodes", '''
<div class="fixed inset-0 bg-black/40 backdrop-blur-sm z-50 flex items-center justify-center p-6">
  <div class="w-[520px] bg-white rounded-2xl shadow-2xl border border-outline-variant overflow-hidden flex flex-col">
    <div class="px-6 py-4 border-b border-outline-variant flex items-center justify-between">
      <span class="font-bold text-sm">导入节点与订阅</span>
      <span class="material-symbols-outlined text-[18px] text-on-surface-variant cursor-pointer">close</span>
    </div>
    <!-- Tabs -->
    <div class="flex border-b border-outline-variant px-6 pt-2 gap-4 text-xs font-medium">
      <button class="pb-2 text-on-surface-variant hover:text-on-surface">订阅链接</button>
      <button class="pb-2 border-b-2 border-primary text-primary font-bold">本地 YAML 文件</button>
      <button class="pb-2 text-on-surface-variant hover:text-on-surface">直接粘贴内容</button>
    </div>
    <div class="p-6 flex flex-col gap-4">
      <div class="border-2 border-dashed border-outline-variant hover:border-primary/60 rounded-xl p-8 flex flex-col items-center justify-center gap-2 cursor-pointer transition-colors bg-surface-container-low/40">
        <span class="material-symbols-outlined text-[36px] text-primary">cloud_upload</span>
        <span class="text-xs font-semibold text-on-surface">拖拽 .yaml 或 .yml 配置文件到此处</span>
        <span class="text-[11px] text-on-surface-variant">支持 Clash Meta / Sing-box / Surge 格式 (最大 10MB)</span>
        <button class="mt-2 px-3 py-1.5 bg-white border border-outline-variant text-xs font-medium rounded-lg shadow-xs hover:bg-surface-container">选择文件...</button>
      </div>
    </div>
    <div class="px-6 py-3.5 bg-surface-container-low border-t border-outline-variant flex items-center justify-end gap-2">
      <button class="px-3 py-1.5 rounded-lg border border-outline-variant text-xs hover:bg-surface-container">取消</button>
      <button class="px-4 py-1.5 bg-primary text-white text-xs font-semibold rounded-lg hover:bg-primary/90 opacity-50 cursor-not-allowed">确认导入</button>
    </div>
  </div>
</div>
''')

# 20: P-20-订阅导入弹窗-粘贴内容
screens[20] = ("20_import_paste.html", "订阅导入 · 粘贴内容", "nodes", '''
<div class="fixed inset-0 bg-black/40 backdrop-blur-sm z-50 flex items-center justify-center p-6">
  <div class="w-[520px] bg-white rounded-2xl shadow-2xl border border-outline-variant overflow-hidden flex flex-col">
    <div class="px-6 py-4 border-b border-outline-variant flex items-center justify-between">
      <span class="font-bold text-sm">导入节点与订阅</span>
      <span class="material-symbols-outlined text-[18px] text-on-surface-variant cursor-pointer">close</span>
    </div>
    <div class="flex border-b border-outline-variant px-6 pt-2 gap-4 text-xs font-medium">
      <button class="pb-2 text-on-surface-variant hover:text-on-surface">订阅链接</button>
      <button class="pb-2 text-on-surface-variant hover:text-on-surface">本地 YAML 文件</button>
      <button class="pb-2 border-b-2 border-primary text-primary font-bold">直接粘贴内容</button>
    </div>
    <div class="p-6 flex flex-col gap-3">
      <label class="text-xs font-semibold text-on-surface">配置文本 (YAML 或 Base64 格式)</label>
      <textarea rows="6" class="w-full p-3 rounded-xl border border-outline-variant bg-surface-container-low font-mono text-xs focus:bg-white transition-colors" placeholder="proxies:&#10;  - name: '香港专线 01'&#10;    type: ss&#10;    server: 1.2.3.4&#10;    port: 8388"></textarea>
    </div>
    <div class="px-6 py-3.5 bg-surface-container-low border-t border-outline-variant flex items-center justify-end gap-2">
      <button class="px-3 py-1.5 rounded-lg border border-outline-variant text-xs hover:bg-surface-container">取消</button>
      <button class="px-4 py-1.5 bg-primary text-white text-xs font-semibold rounded-lg hover:bg-primary/90">解析并添加</button>
    </div>
  </div>
</div>
''')

# 21: P-21-检查任务-运行中
screens[21] = ("21_runs_running.html", "检查任务 · 运行中", "runs", '''
<div class="flex flex-col gap-5">
  <!-- Active Running Card -->
  <div class="bg-white p-5 squircle border-2 border-primary/40 shadow-sm flex flex-col gap-4">
    <div class="flex items-center justify-between">
      <div class="flex items-center gap-3">
        <span class="w-3 h-3 rounded-full bg-primary animate-ping"></span>
        <span class="font-bold text-sm text-on-surface">任务 #R-1043 · 手动全网体检</span>
        <span class="px-2 py-0.5 rounded-full bg-primary/10 text-primary font-bold text-[10px] mono">进行中 42%</span>
      </div>
      <div class="flex items-center gap-2">
        <button class="px-3 py-1.5 rounded-lg border border-red-300 text-red-600 text-xs font-semibold hover:bg-red-50">终止任务</button>
      </div>
    </div>
    <div class="flex flex-col gap-1.5">
      <div class="flex justify-between text-xs">
        <span class="text-on-surface-variant font-medium">当前节点: [日本 03] SoftBank 专线</span>
        <span class="mono text-on-surface-variant">26 / 62 节点 · 已耗时 32s</span>
      </div>
      <div class="w-full h-2.5 rounded-full bg-surface-container-highest overflow-hidden">
        <div class="h-full bg-primary rounded-full" style="width: 42%;"></div>
      </div>
    </div>
  </div>

  <!-- Historical Runs List -->
  <div class="bg-white rounded-xl border border-outline-variant shadow-xs overflow-hidden">
    <div class="px-4 py-3 bg-surface-container-low border-b border-outline-variant font-bold text-xs text-on-surface">历史体检记录</div>
    <div class="p-4 text-xs flex items-center justify-between border-b border-outline-variant/60">
      <span class="mono font-semibold">#R-1042 (2026-11-03 22:30)</span>
      <span class="text-emerald-600 font-medium">58/62 通过 · 平均 118ms</span>
      <button class="px-2.5 py-1 rounded border border-outline-variant hover:bg-surface-container text-xs">查看报告</button>
    </div>
  </div>
</div>
''')

# 25: P-25-单次检查报告-节点明细
screens[25] = ("25_report_node_details.html", "检查报告 · 节点明细表", "runs", '''
<div class="flex flex-col gap-4">
  <div class="flex items-center justify-between">
    <div class="flex items-center gap-3">
      <button class="p-1 rounded-lg border border-outline-variant hover:bg-surface-container"><span class="material-symbols-outlined text-[16px]">arrow_back</span></button>
      <span class="font-bold text-sm">任务 #R-1042 节点体检明细清单</span>
    </div>
    <input type="text" placeholder="按节点名/IP过滤..." class="px-3 py-1 rounded-lg border border-outline-variant text-xs w-48">
  </div>
  <div class="bg-white rounded-xl border border-outline-variant shadow-xs overflow-hidden">
    <table class="w-full text-left text-xs">
      <thead class="bg-surface-container-low border-b border-outline-variant text-on-surface-variant font-semibold">
        <tr>
          <th class="px-4 py-2.5">节点名称</th>
          <th class="px-3 py-2.5">出口 IP</th>
          <th class="px-3 py-2.5">Google 延迟</th>
          <th class="px-3 py-2.5">ChatGPT</th>
          <th class="px-3 py-2.5">Claude</th>
          <th class="px-3 py-2.5">综合评分</th>
        </tr>
      </thead>
      <tbody class="divide-y divide-outline-variant/60">
        <tr class="hover:bg-surface-container-low/40">
          <td class="px-4 py-2.5 font-medium flex items-center gap-2"><span class="w-2 h-2 rounded-full bg-emerald-500"></span>日本 01 BGP</td>
          <td class="px-3 py-2.5 mono text-on-surface-variant">103.14.88.21</td>
          <td class="px-3 py-2.5 mono font-semibold text-emerald-600">62 ms</td>
          <td class="px-3 py-2.5 text-emerald-600">● 网页可用</td>
          <td class="px-3 py-2.5 text-emerald-600">● 解锁</td>
          <td class="px-3 py-2.5 mono font-bold text-primary">94</td>
        </tr>
        <tr class="hover:bg-surface-container-low/40">
          <td class="px-4 py-2.5 font-medium flex items-center gap-2"><span class="w-2 h-2 rounded-full bg-emerald-500"></span>香港 02 专线</td>
          <td class="px-3 py-2.5 mono text-on-surface-variant">45.120.44.12</td>
          <td class="px-3 py-2.5 mono font-semibold text-emerald-600">48 ms</td>
          <td class="px-3 py-2.5 text-emerald-600">● 网页可用</td>
          <td class="px-3 py-2.5 text-emerald-600">● 解锁</td>
          <td class="px-3 py-2.5 mono font-bold text-primary">92</td>
        </tr>
      </tbody>
    </table>
  </div>
</div>
''')

# 27: P-27-趋势分析-未选节点
screens[27] = ("27_trends_unselected.html", "趋势分析 · 未选节点", "trends", '''
<div class="h-full flex items-center justify-center">
  <div class="flex flex-col items-center justify-center gap-3 text-center max-w-sm">
    <div class="w-14 h-14 rounded-2xl bg-surface-container-high flex items-center justify-center text-on-surface-variant">
      <span class="material-symbols-outlined text-[28px]">show_chart</span>
    </div>
    <span class="font-bold text-sm text-on-surface">请在左侧列表选择节点</span>
    <span class="text-xs text-on-surface-variant">选择节点后，可查看近 7 天与近 30 天的延迟抖动、连通率波动与 IP 纯净度漂移曲线</span>
  </div>
</div>
''')

# 29: P-29-导出精简配置抽屉
screens[29] = ("29_export_drawer.html", "节点管理 · 快速导出抽屉", "nodes", '''
<div class="relative h-full flex">
  <div class="flex-1 opacity-40 p-4 pointer-events-none">
    <div class="h-10 bg-gray-200 rounded mb-4"></div>
    <div class="h-64 bg-gray-100 rounded"></div>
  </div>
  <!-- Right Drawer -->
  <div class="w-96 bg-white border-l border-outline-variant shadow-2xl h-full flex flex-col z-40">
    <div class="px-5 py-4 border-b border-outline-variant flex items-center justify-between">
      <span class="font-bold text-xs text-on-surface">导出精简配置 (14 节点)</span>
      <span class="material-symbols-outlined text-[18px] text-on-surface-variant cursor-pointer">close</span>
    </div>
    <div class="p-5 flex-1 flex flex-col gap-4 text-xs overflow-y-auto">
      <div class="flex flex-col gap-1.5">
        <label class="font-semibold text-on-surface">目标客户端格式</label>
        <select class="px-3 py-2 rounded-lg border border-outline-variant bg-surface-container-low text-xs">
          <option>Clash Meta / Mihomo (标准 YAML)</option>
          <option>Sing-box (JSON 格式)</option>
          <option>Surge 5 (标准配置)</option>
        </select>
      </div>
      <div class="flex flex-col gap-1.5">
        <label class="font-semibold text-on-surface">预设分组策略</label>
        <div class="flex flex-col gap-2">
          <label class="flex items-center gap-2"><input type="checkbox" checked class="rounded text-primary"> 自动测速优选 (url-test)</label>
          <label class="flex items-center gap-2"><input type="checkbox" checked class="rounded text-primary"> OpenAI / Claude 分流专组</label>
          <label class="flex items-center gap-2"><input type="checkbox" checked class="rounded text-primary"> 流媒体解锁分流专组</label>
        </div>
      </div>
    </div>
    <div class="p-4 bg-surface-container-low border-t border-outline-variant flex items-center justify-end gap-2">
      <button class="px-3 py-1.5 rounded-lg border border-outline-variant text-xs">复制 YAML</button>
      <button class="px-4 py-1.5 bg-primary text-white text-xs font-semibold rounded-lg hover:bg-primary/90">保存文件</button>
    </div>
  </div>
</div>
''')

# 31: P-31-配置导出-导出服务
screens[31] = ("31_export_service_tab.html", "配置导出 · 本地分发服务", "export", '''
<div class="flex flex-col gap-5">
  <div class="flex gap-4 border-b border-outline-variant pb-2 text-xs font-medium">
    <button class="text-on-surface-variant">快速导出</button>
    <button class="text-primary font-bold border-b-2 border-primary pb-2">本地订阅服务</button>
    <button class="text-on-surface-variant">导出历史</button>
  </div>
  <div class="bg-white p-5 squircle border border-outline-variant shadow-xs flex flex-col gap-4">
    <div class="flex items-center justify-between">
      <div class="flex items-center gap-2.5">
        <span class="w-3 h-3 rounded-full bg-emerald-500 animate-pulse"></span>
        <span class="font-bold text-xs">本地托管服务正在运行 (PID 4921)</span>
      </div>
      <button class="px-3 py-1 rounded border border-outline-variant text-xs hover:bg-surface-container">重启服务</button>
    </div>
    <div class="p-3 bg-surface-container-low rounded-xl border border-outline-variant font-mono text-xs flex items-center justify-between">
      <span>http://127.0.0.1:28080/sub/clash?token=ipcheck_sec_8a7c</span>
      <button class="px-2.5 py-1 bg-white border border-outline-variant rounded shadow-xs text-xs font-sans">复制链接</button>
    </div>
    <div class="text-[11px] text-on-surface-variant">将此链接填入 Clash Verge / Shadowrocket 中，即可实现本地自动同步体检合格节点。</div>
  </div>
</div>
''')

# 32: P-32-配置导出-导出历史
screens[32] = ("32_export_history_tab.html", "配置导出 · 历史归档", "export", '''
<div class="flex flex-col gap-5">
  <div class="flex gap-4 border-b border-outline-variant pb-2 text-xs font-medium">
    <button class="text-on-surface-variant">快速导出</button>
    <button class="text-on-surface-variant">本地订阅服务</button>
    <button class="text-primary font-bold border-b-2 border-primary pb-2">导出历史</button>
  </div>
  <div class="bg-white rounded-xl border border-outline-variant shadow-xs overflow-hidden text-xs">
    <table class="w-full text-left">
      <thead class="bg-surface-container-low border-b border-outline-variant text-on-surface-variant">
        <tr>
          <th class="px-4 py-2.5">批次编号</th>
          <th class="px-3 py-2.5">模板</th>
          <th class="px-3 py-2.5">节点数</th>
          <th class="px-3 py-2.5">导出时间</th>
          <th class="px-3 py-2.5">操作</th>
        </tr>
      </thead>
      <tbody class="divide-y divide-outline-variant/60">
        <tr>
          <td class="px-4 py-2.5 mono font-bold">#EXP-20261103-01</td>
          <td class="px-3 py-2.5">Clash Meta</td>
          <td class="px-3 py-2.5 mono">14 节点</td>
          <td class="px-3 py-2.5 text-on-surface-variant">昨天 22:45</td>
          <td class="px-3 py-2.5"><button class="text-primary hover:underline">重新下载</button></td>
        </tr>
      </tbody>
    </table>
  </div>
</div>
''')

# 33: P-33-快速导出-模板与输出
screens[33] = ("33_quick_export_template.html", "快速导出 · 模板与输出", "export", '''
<div class="bg-white p-6 squircle border border-outline-variant shadow-xs flex flex-col gap-5 max-w-xl">
  <div class="flex items-center gap-2 border-b border-outline-variant pb-3">
    <span class="w-5 h-5 rounded-full bg-primary text-white flex items-center justify-center text-xs font-bold">1</span>
    <span class="font-bold text-xs text-on-surface">选择目标模板与导出格式</span>
  </div>
  <div class="grid grid-cols-2 gap-3 text-xs">
    <label class="p-3.5 border-2 border-primary rounded-xl bg-primary/5 flex flex-col gap-1 cursor-pointer">
      <span class="font-bold text-primary">Clash Meta / Mihomo</span>
      <span class="text-[10px] text-on-surface-variant">标准 YAML，带智能 url-test 分组</span>
    </label>
    <label class="p-3.5 border border-outline-variant rounded-xl hover:bg-surface-container flex flex-col gap-1 cursor-pointer">
      <span class="font-bold text-on-surface">Sing-box (JSON)</span>
      <span class="text-[10px] text-on-surface-variant">新一代跨平台核心格式</span>
    </label>
  </div>
  <div class="flex justify-end pt-2">
    <button class="px-4 py-1.5 bg-primary text-white text-xs font-semibold rounded-lg">下一步: 挑选节点</button>
  </div>
</div>
''')

# 34: P-34-快速导出-节点选择
screens[34] = ("34_quick_export_select.html", "快速导出 · 节点选择", "export", '''
<div class="bg-white p-6 squircle border border-outline-variant shadow-xs flex flex-col gap-4 max-w-2xl text-xs">
  <div class="flex items-center justify-between border-b border-outline-variant pb-3">
    <span class="font-bold text-xs text-on-surface">挑选需导出的节点 (已选 14 / 62)</span>
    <span class="text-primary text-[11px] font-semibold cursor-pointer">仅选评分 > 85 分</span>
  </div>
  <div class="max-h-60 overflow-y-auto divide-y divide-outline-variant/60">
    <div class="py-2 flex items-center justify-between">
      <label class="flex items-center gap-2"><input type="checkbox" checked class="rounded text-primary"> 日本 01 BGP (62ms)</label>
      <span class="mono text-emerald-600 font-bold">94 分</span>
    </div>
    <div class="py-2 flex items-center justify-between">
      <label class="flex items-center gap-2"><input type="checkbox" checked class="rounded text-primary"> 香港 02 专线 (48ms)</label>
      <span class="mono text-emerald-600 font-bold">92 分</span>
    </div>
  </div>
  <div class="flex justify-between pt-2">
    <button class="px-3 py-1.5 border border-outline-variant rounded-lg">上一步</button>
    <button class="px-4 py-1.5 bg-primary text-white font-semibold rounded-lg">下一步: 预览与导出</button>
  </div>
</div>
''')

# 35: P-35-快速导出-配置预览
screens[35] = ("35_quick_export_preview.html", "快速导出 · 配置预览", "export", '''
<div class="bg-white p-6 squircle border border-outline-variant shadow-xs flex flex-col gap-4 text-xs">
  <div class="flex items-center justify-between border-b border-outline-variant pb-3">
    <span class="font-bold text-xs">配置 YAML 实时预览 (14 节点 + 3 策略组)</span>
    <div class="flex items-center gap-2">
      <button class="px-3 py-1 border border-outline-variant rounded text-xs hover:bg-surface-container">复制代码</button>
      <button class="px-3 py-1 bg-primary text-white rounded text-xs font-semibold">保存到本地</button>
    </div>
  </div>
  <pre class="bg-surface-container-low p-4 rounded-xl border border-outline-variant font-mono text-[11px] text-on-surface overflow-x-auto">
port: 7890
socks-port: 7891
mode: rule
proxy-groups:
  - name: "AUTO-BEST"
    type: url-test
    url: http://www.gstatic.com/generate_204
    interval: 300
    proxies:
      - "日本 01 BGP"
      - "香港 02 专线"
proxies:
  - name: "日本 01 BGP"
    type: ss
    server: 103.14.88.21
    port: 443
  </pre>
</div>
''')

# 36: P-36-导出服务-控制区
screens[36] = ("36_export_service_control.html", "导出服务 · 控制面板", "export", '''
<div class="p-5 bg-white squircle border border-outline-variant shadow-xs flex flex-col gap-4 text-xs max-w-lg">
  <div class="font-bold text-xs text-on-surface border-b border-outline-variant pb-2">本地订阅服务控制选项</div>
  <div class="flex items-center justify-between">
    <span>监听端口</span>
    <input type="text" value="28080" class="w-20 px-2 py-1 rounded border border-outline-variant font-mono text-center">
  </div>
  <div class="flex items-center justify-between">
    <span>安全访问 Token</span>
    <input type="text" value="ipcheck_sec_8a7c" class="w-40 px-2 py-1 rounded border border-outline-variant font-mono text-center">
  </div>
  <div class="flex items-center justify-between">
    <span>开机静默启动分发服务</span>
    <input type="checkbox" checked class="rounded text-primary">
  </div>
</div>
''')

# 37: P-37-导出服务-客户端接入
screens[37] = ("37_export_service_clients.html", "导出服务 · 客户端接入与二维码", "export", '''
<div class="p-6 bg-white squircle border border-outline-variant shadow-xs flex flex-col gap-4 text-xs max-w-md items-center text-center">
  <span class="font-bold text-sm text-on-surface">一键接入代理客户端</span>
  <div class="w-36 h-36 bg-surface-container-high rounded-xl border border-outline-variant flex items-center justify-center">
    <span class="material-symbols-outlined text-[48px] text-on-surface-variant">qr_code_2</span>
  </div>
  <div class="flex flex-col gap-2 w-full mt-2">
    <button class="w-full py-2 bg-primary text-white rounded-lg font-semibold hover:bg-primary/90">一键导入到 Clash Verge</button>
    <button class="w-full py-2 bg-white border border-outline-variant rounded-lg font-semibold hover:bg-surface-container">一键导入到 Shadowrocket</button>
  </div>
</div>
''')

# 38: P-38-导出服务-拉取记录
screens[38] = ("38_export_service_logs.html", "导出服务 · 客户端访问日志", "export", '''
<div class="bg-white rounded-xl border border-outline-variant shadow-xs overflow-hidden text-xs">
  <div class="px-4 py-3 bg-surface-container-low border-b border-outline-variant font-bold">近期客户端订阅拉取日志</div>
  <div class="divide-y divide-outline-variant/60 font-mono text-[11px]">
    <div class="px-4 py-2 flex items-center justify-between">
      <span>127.0.0.1 - ClashVerge/v1.6.0 - 200 OK</span>
      <span class="text-on-surface-variant">10:14:22</span>
    </div>
    <div class="px-4 py-2 flex items-center justify-between">
      <span>192.168.1.102 - Shadowrocket/1982 - 200 OK</span>
      <span class="text-on-surface-variant">08:05:11</span>
    </div>
  </div>
</div>
''')

# 39: P-39-导出历史-记录表
screens[39] = ("39_export_history_table.html", "导出历史 · 完整档案表", "export", '''
<div class="bg-white rounded-xl border border-outline-variant shadow-xs overflow-hidden text-xs">
  <table class="w-full text-left">
    <thead class="bg-surface-container-low border-b border-outline-variant text-on-surface-variant font-semibold">
      <tr>
        <th class="px-4 py-2.5">归档编号</th>
        <th class="px-3 py-2.5">格式</th>
        <th class="px-3 py-2.5">节点总数</th>
        <th class="px-3 py-2.5">SHA256 校验和</th>
        <th class="px-3 py-2.5">导出时间</th>
      </tr>
    </thead>
    <tbody class="divide-y divide-outline-variant/60 mono text-[11px]">
      <tr>
        <td class="px-4 py-2.5 font-bold">#EXP-109</td>
        <td class="px-3 py-2.5 font-sans">Clash Meta</td>
        <td class="px-3 py-2.5">14</td>
        <td class="px-3 py-2.5 text-on-surface-variant">e3b0c442...</td>
        <td class="px-3 py-2.5 text-on-surface-variant">2026-11-03 22:45</td>
      </tr>
    </tbody>
  </table>
</div>
''')

# 40: P-40-导出记录详情抽屉
screens[40] = ("40_export_record_drawer.html", "导出历史 · 记录详情抽屉", "export", '''
<div class="relative h-full flex">
  <div class="flex-1 opacity-40 p-4 pointer-events-none">
    <div class="h-64 bg-gray-100 rounded"></div>
  </div>
  <div class="w-96 bg-white border-l border-outline-variant shadow-2xl h-full flex flex-col z-40">
    <div class="px-5 py-4 border-b border-outline-variant flex items-center justify-between">
      <span class="font-bold text-xs">归档详情 #EXP-109</span>
      <span class="material-symbols-outlined text-[18px] text-on-surface-variant cursor-pointer">close</span>
    </div>
    <div class="p-5 flex-1 flex flex-col gap-3 text-xs">
      <div class="flex justify-between"><span class="text-on-surface-variant">生成时间:</span><span>2026-11-03 22:45:10</span></div>
      <div class="flex justify-between"><span class="text-on-surface-variant">节点数量:</span><span class="mono font-bold">14 节点</span></div>
      <div class="flex justify-between"><span class="text-on-surface-variant">配置格式:</span><span>YAML (Clash Meta)</span></div>
      <div class="flex justify-between"><span class="text-on-surface-variant">文件大小:</span><span class="mono">4.2 KB</span></div>
    </div>
  </div>
</div>
''')

# 41: P-41-设置
screens[41] = ("41_settings_general.html", "设置 · 通用偏好", "settings", '''
<div class="p-6 bg-white squircle border border-outline-variant shadow-xs flex flex-col gap-4 text-xs max-w-xl">
  <span class="font-bold text-sm text-on-surface border-b border-outline-variant pb-2">通用设置</span>
  <div class="flex items-center justify-between">
    <span>登录时自动在后台启动 IPCheck</span>
    <input type="checkbox" checked class="rounded text-primary">
  </div>
  <div class="flex items-center justify-between">
    <span>外观风格</span>
    <select class="px-3 py-1 rounded border border-outline-variant bg-surface-container-low text-xs">
      <option>跟随系统 (自动)</option>
      <option>浅色模式 (Aqua Native)</option>
      <option>深色模式 (Dark Aqua)</option>
    </select>
  </div>
</div>
''')

# 44: P-44-新建定时任务弹窗
screens[44] = ("44_schedule_new_modal.html", "定时任务 · 新建计划弹窗", "settings", '''
<div class="fixed inset-0 bg-black/40 backdrop-blur-sm z-50 flex items-center justify-center p-6">
  <div class="w-[480px] bg-white rounded-2xl shadow-2xl border border-outline-variant overflow-hidden flex flex-col text-xs">
    <div class="px-6 py-4 border-b border-outline-variant font-bold text-sm">新建自动化体检定时任务</div>
    <div class="p-6 flex flex-col gap-4">
      <div class="flex flex-col gap-1">
        <label class="font-semibold">任务名称</label>
        <input type="text" value="每日凌晨全量健康体检" class="px-3 py-2 border border-outline-variant rounded-lg">
      </div>
      <div class="flex flex-col gap-1">
        <label class="font-semibold">Cron 定时表达式</label>
        <input type="text" value="0 4 * * *" class="px-3 py-2 border border-outline-variant rounded-lg font-mono">
        <span class="text-[10px] text-on-surface-variant">每天凌晨 04:00 自动触发</span>
      </div>
    </div>
    <div class="px-6 py-3.5 bg-surface-container-low border-t border-outline-variant flex justify-end gap-2">
      <button class="px-3 py-1.5 border border-outline-variant rounded-lg">取消</button>
      <button class="px-4 py-1.5 bg-primary text-white font-semibold rounded-lg">保存定时计划</button>
    </div>
  </div>
</div>
''')

# 45: P-45-定时任务右键菜单
screens[45] = ("45_schedule_context_menu.html", "定时任务 · 快捷右键菜单", "settings", '''
<div class="relative h-full">
  <div class="w-56 bg-white/95 backdrop-blur-xl rounded-xl shadow-2xl border border-outline-variant/80 p-1.5 flex flex-col gap-0.5 text-xs">
    <button class="flex items-center gap-2 px-3 py-1.5 rounded-lg hover:bg-primary hover:text-white text-left">
      <span class="material-symbols-outlined text-[15px]">play_circle</span>
      <span>立即手动触发一次</span>
    </button>
    <button class="flex items-center gap-2 px-3 py-1.5 rounded-lg hover:bg-primary hover:text-white text-left">
      <span class="material-symbols-outlined text-[15px]">edit</span>
      <span>编辑定时计划...</span>
    </button>
    <div class="h-px bg-outline-variant my-1"></div>
    <button class="flex items-center gap-2 px-3 py-1.5 rounded-lg text-red-600 hover:bg-red-500 hover:text-white text-left">
      <span class="material-symbols-outlined text-[15px]">delete</span>
      <span>删除此任务</span>
    </button>
  </div>
</div>
''')

# 48: P-48-设置-评分与推荐
screens[48] = ("48_settings_scoring.html", "设置 · 评分与推荐权重", "settings", '''
<div class="p-6 bg-white squircle border border-outline-variant shadow-xs flex flex-col gap-5 text-xs max-w-xl">
  <span class="font-bold text-sm text-on-surface border-b border-outline-variant pb-2">节点健康评分加权策略</span>
  <div class="flex flex-col gap-3">
    <div class="flex items-center justify-between">
      <span>Google 连通延迟权重 (40%)</span>
      <input type="range" value="40" class="w-48">
    </div>
    <div class="flex items-center justify-between">
      <span>ChatGPT / Claude 解锁权重 (30%)</span>
      <input type="range" value="30" class="w-48">
    </div>
    <div class="flex items-center justify-between">
      <span>原生 IP / 纯净度无黑名单权重 (30%)</span>
      <input type="range" value="30" class="w-48">
    </div>
  </div>
</div>
''')

# 49: P-49-设置-缓存与数据
screens[49] = ("49_settings_cache.html", "设置 · 缓存与数据库", "settings", '''
<div class="p-6 bg-white squircle border border-outline-variant shadow-xs flex flex-col gap-4 text-xs max-w-xl">
  <span class="font-bold text-sm text-on-surface border-b border-outline-variant pb-2">本地数据库与存储</span>
  <div class="flex items-center justify-between">
    <div class="flex flex-col">
      <span class="font-semibold">本地 SQLite 数据库占用</span>
      <span class="text-[11px] text-on-surface-variant mono">/Users/user/Library/Application Support/IPCheck/ipcheck.db</span>
    </div>
    <span class="mono font-bold text-sm">14.8 MB</span>
  </div>
  <div class="flex items-center gap-2 pt-2">
    <button class="px-3 py-1.5 border border-outline-variant rounded-lg hover:bg-surface-container">清理 30 天前体检记录</button>
    <button class="px-3 py-1.5 border border-red-300 text-red-600 rounded-lg hover:bg-red-50">重置所有数据</button>
  </div>
</div>
''')

# 51: P-51-壳层界面样张
screens[51] = ("51_shell_specimen.html", "壳层界面样张 · macOS 窗口基线", "overview", '''
<div class="h-full flex items-center justify-center p-8 bg-surface-container-low/50">
  <div class="w-full max-w-3xl h-96 bg-white squircle border border-outline-variant shadow-xl flex items-center justify-center text-on-surface-variant text-xs">
    macOS Sonoma Native Container (2560×1600 Canvas Specification)
  </div>
</div>
''')

# 52: P-52-壳层界面样张-全屏预览
screens[52] = ("52_shell_fullscreen.html", "壳层界面样张 · 全屏预览", "overview", '''
<div class="h-full flex items-center justify-center p-8 bg-surface-container-high/30">
  <div class="w-full h-full bg-white squircle border border-outline-variant shadow-2xl flex items-center justify-center text-on-surface-variant text-xs">
    macOS Fullscreen Canvas View
  </div>
</div>
''')

# 53: P-53-壳层样张-正常启动
screens[53] = ("53_launch_splash.html", "应用启动 · 初始化加载", "overview", '''
<div class="h-full flex flex-col items-center justify-center gap-4 text-center">
  <div class="w-16 h-16 rounded-2xl bg-primary flex items-center justify-center text-white shadow-xl">
    <span class="material-symbols-outlined text-[36px]">hub</span>
  </div>
  <div class="flex flex-col gap-1">
    <span class="font-bold text-base text-on-surface">IPCheck Desktop</span>
    <span class="text-xs text-on-surface-variant">正在加载本地节点拓扑与内置内核 (mihomo)...</span>
  </div>
  <div class="w-48 h-1.5 rounded-full bg-surface-container-highest overflow-hidden mt-2">
    <div class="h-full bg-primary rounded-full animate-pulse" style="width: 75%;"></div>
  </div>
</div>
''')

# 54: P-54-壳层样张-被系统拦住
screens[54] = ("54_gatekeeper_blocked.html", "系统安全 · Gatekeeper 拦阻", "overview", '''
<div class="fixed inset-0 bg-black/40 backdrop-blur-sm z-50 flex items-center justify-center p-6">
  <div class="w-[420px] bg-white rounded-2xl shadow-2xl border border-outline-variant p-6 flex flex-col items-center text-center gap-3 text-xs">
    <div class="w-12 h-12 rounded-full bg-amber-500/10 text-amber-600 flex items-center justify-center">
      <span class="material-symbols-outlined text-[28px]">security</span>
    </div>
    <span class="font-bold text-sm text-on-surface">“IPCheck”由于无法验证开发者而已被阻止</span>
    <p class="text-on-surface-variant text-[11px] leading-relaxed">macOS 无法验证此应用是否包含恶意软件。请前往“系统设置 > 隐私与安全性”，点击“仍要打开”。</p>
    <div class="flex items-center gap-2 mt-2 w-full">
      <button class="flex-1 py-1.5 border border-outline-variant rounded-lg">取消</button>
      <button class="flex-1 py-1.5 bg-primary text-white font-semibold rounded-lg">前往系统设置</button>
    </div>
  </div>
</div>
''')

# 55: P-55-壳层样张-卡住超10秒
screens[55] = ("55_startup_timeout.html", "启动超时 · 看门狗警报", "overview", '''
<div class="fixed inset-0 bg-black/40 backdrop-blur-sm z-50 flex items-center justify-center p-6">
  <div class="w-[460px] bg-white rounded-2xl shadow-2xl border border-outline-variant p-6 flex flex-col gap-3 text-xs">
    <div class="flex items-center gap-2 text-amber-600 font-bold text-sm">
      <span class="material-symbols-outlined text-[20px]">timer</span>
      <span>内核引擎启动超过 10 秒</span>
    </div>
    <p class="text-on-surface-variant leading-relaxed">内置 Mihomo 引擎在预期时间内未返回健康心跳包，可能是本地防火墙限制或配置损坏。</p>
    <div class="flex justify-end gap-2 pt-2">
      <button class="px-3 py-1.5 border border-outline-variant rounded-lg">继续等待</button>
      <button class="px-4 py-1.5 bg-primary text-white font-semibold rounded-lg">强制重启进程</button>
    </div>
  </div>
</div>
''')

# 56: P-56-壳层样张-第一段失败
screens[56] = ("56_init_db_error.html", "启动异常 · SQLite 数据库锁定", "overview", '''
<div class="p-6 bg-red-50 border border-red-200 rounded-xl text-xs text-red-900 flex flex-col gap-2 max-w-lg mx-auto mt-12">
  <span class="font-bold text-sm">数据库初始化失败 (ERR_DB_LOCKED)</span>
  <span class="text-[11px] leading-relaxed">本地 SQLite 数据库文件被另一个 IPCheck 实例或系统锁定。请检查是否有残余后台进程并将其终止。</span>
</div>
''')

# 57: P-57-壳层样张-内核校验失败
screens[57] = ("57_kernel_hash_fail.html", "安全校验 · 内核哈希不匹配", "overview", '''
<div class="p-6 bg-red-50 border border-red-200 rounded-xl text-xs text-red-900 flex flex-col gap-2 max-w-lg mx-auto mt-12">
  <span class="font-bold text-sm">内核二进制文件校验失败 (ERR_KERNEL_TAMPERED)</span>
  <span class="text-[11px] leading-relaxed">`mihomo` 内核文件的 SHA256 哈希值与应用签名不一致。为防止恶意代码注入，已自动停止内核运行。</span>
  <button class="mt-2 w-32 py-1.5 bg-red-600 text-white font-semibold rounded-lg">重新下载内核</button>
</div>
''')

# 58: P-58-壳层样张-错误卡-本地服务
screens[58] = ("58_error_card_service.html", "错误样张 · 本地服务异常卡", "overview", '''
<div class="p-4 bg-white squircle border border-red-200 shadow-xs max-w-md text-xs flex flex-col gap-2">
  <div class="flex items-center gap-2 text-red-600 font-bold">
    <span class="material-symbols-outlined text-[18px]">error</span>
    <span>本地分发服务已中断</span>
  </div>
  <p class="text-on-surface-variant text-[11px]">监听端口 28080 异常退出，客户端订阅拉取失败。</p>
  <button class="w-24 py-1 bg-red-50 text-red-600 border border-red-200 rounded font-medium mt-1">重启服务</button>
</div>
''')

# 59: P-59-壳层样张-错误卡-内核校验
screens[59] = ("59_error_card_kernel.html", "错误样张 · 内核异常卡", "overview", '''
<div class="p-4 bg-white squircle border border-red-200 shadow-xs max-w-md text-xs flex flex-col gap-2">
  <div class="flex items-center gap-2 text-red-600 font-bold">
    <span class="material-symbols-outlined text-[18px]">dangerous</span>
    <span>内核进程异常退出 (Code 137)</span>
  </div>
  <p class="text-on-surface-variant text-[11px]">可能是内存不足或被杀毒软件拦截。</p>
</div>
''')

# 61: P-61-壳层样张-托盘-正在检查
screens[61] = ("61_tray_checking.html", "状态栏托盘 · 检查中状态", "overview", '''
<div class="h-full flex items-center justify-center">
  <div class="w-64 bg-white/95 backdrop-blur-xl rounded-xl shadow-2xl border border-outline-variant p-2 flex flex-col gap-1 text-xs">
    <div class="px-3 py-1.5 flex items-center justify-between border-b border-outline-variant pb-2">
      <div class="flex items-center gap-2">
        <span class="w-2 h-2 rounded-full bg-primary animate-ping"></span>
        <span class="font-bold text-on-surface">全网体检进行中</span>
      </div>
      <span class="text-[10px] text-primary mono font-bold">42%</span>
    </div>
    <div class="px-3 py-1 text-[11px] text-on-surface-variant">正在测试: 日本 03 SoftBank</div>
    <div class="h-px bg-outline-variant my-0.5"></div>
    <button class="px-3 py-1 text-left rounded text-red-600 hover:bg-red-50">终止当前任务</button>
  </div>
</div>
''')

# 62: P-62-壳层样张-退出确认
screens[62] = ("62_quit_confirm_modal.html", "模态弹窗 · 退出应用确认", "overview", '''
<div class="fixed inset-0 bg-black/40 backdrop-blur-sm z-50 flex items-center justify-center p-6">
  <div class="w-[420px] bg-white rounded-2xl shadow-2xl border border-outline-variant p-6 flex flex-col gap-3 text-xs">
    <span class="font-bold text-sm text-on-surface">退出 IPCheck 体检台？</span>
    <p class="text-on-surface-variant text-[11px] leading-relaxed">当前有 1 个全网体检任务正在执行中 (第 26/62 节点)。退出应用将中止体检并释放本地内核端口。</p>
    <div class="flex justify-end gap-2 pt-2">
      <button class="px-3 py-1.5 border border-outline-variant rounded-lg">取消</button>
      <button class="px-4 py-1.5 bg-red-600 text-white font-semibold rounded-lg hover:bg-red-700">中止并退出</button>
    </div>
  </div>
</div>
''')

# 63 to 76: State Specimen Cards & Banners
screens[63] = ("63_state_specimens_matrix.html", "状态样张 · 综合对照矩阵", "overview", '''
<div class="grid grid-cols-2 gap-4 text-xs">
  <div class="p-4 bg-white rounded-xl border border-outline-variant">就绪态 (Ready)</div>
  <div class="p-4 bg-white rounded-xl border border-outline-variant">加载态 (Loading)</div>
  <div class="p-4 bg-white rounded-xl border border-outline-variant">空状态 (Empty)</div>
  <div class="p-4 bg-white rounded-xl border border-outline-variant">异常态 (Error)</div>
</div>
''')

screens[64] = ("64_state_loading_skeleton.html", "状态样张 · 骨架屏加载", "overview", '''
<div class="grid grid-cols-4 gap-4 animate-pulse">
  <div class="h-24 bg-surface-container-high rounded-xl"></div>
  <div class="h-24 bg-surface-container-high rounded-xl"></div>
  <div class="h-24 bg-surface-container-high rounded-xl"></div>
  <div class="h-24 bg-surface-container-high rounded-xl"></div>
</div>
''')

screens[65] = ("65_state_loading_progress.html", "状态样张 · 线性进度加载", "overview", '''
<div class="p-6 bg-white rounded-xl border border-outline-variant flex flex-col gap-2 max-w-md mx-auto mt-12 text-xs">
  <div class="flex justify-between font-semibold"><span>全网节点拨测执行中...</span><span class="mono">68%</span></div>
  <div class="w-full h-2 rounded-full bg-surface-container-highest overflow-hidden">
    <div class="h-full bg-primary rounded-full" style="width: 68%;"></div>
  </div>
</div>
''')

screens[66] = ("66_state_loading_timeout.html", "状态样张 · 超时转错误", "overview", '''
<div class="p-4 bg-amber-50 border border-amber-200 rounded-xl text-xs text-amber-900 max-w-md mx-auto mt-12">
  请求接口耗时已超 15 秒，网络可能存在波动或代理阻断。
</div>
''')

screens[67] = ("67_banner_disconnected.html", "提示条 · 连接中断", "overview", '''
<div class="p-3 bg-red-50 border border-red-200 rounded-xl text-xs text-red-800 flex items-center gap-2">
  <span class="material-symbols-outlined text-[16px]">wifi_off</span>
  <span>与本地内核控制信道断开连接，正在尝试重新建立通信 (第 2 次重试)...</span>
</div>
''')

screens[68] = ("68_banner_port_changed.html", "提示条 · 端口变更", "overview", '''
<div class="p-3 bg-blue-50 border border-blue-200 rounded-xl text-xs text-blue-800 flex items-center gap-2">
  <span class="material-symbols-outlined text-[16px]">info</span>
  <span>本地 Socks5 监听端口已从 7891 自动漂移至 7892 (避免冲突)。</span>
</div>
''')

screens[69] = ("69_banner_task_aborted.html", "提示条 · 任务中止", "overview", '''
<div class="p-3 bg-amber-50 border border-amber-200 rounded-xl text-xs text-amber-800 flex items-center gap-2">
  <span class="material-symbols-outlined text-[16px]">cancel</span>
  <span>用户已手动中止当前体检任务，已测试完成的 26 个节点数据已自动入库。</span>
</div>
''')

screens[70] = ("70_banner_readonly.html", "提示条 · 降级只读", "overview", '''
<div class="p-3 bg-gray-100 border border-gray-300 rounded-xl text-xs text-gray-800 flex items-center gap-2">
  <span class="material-symbols-outlined text-[16px]">lock</span>
  <span>数据库目前处于只读锁定模式，配置修改与新建任务暂不可用。</span>
</div>
''')

screens[71] = ("71_banner_update.html", "提示条 · 发现新版本", "overview", '''
<div class="p-3 bg-emerald-50 border border-emerald-200 rounded-xl text-xs text-emerald-800 flex items-center justify-between">
  <span class="flex items-center gap-2"><span class="material-symbols-outlined text-[16px]">system_update</span>发现 IPCheck v1.2.0 新版本更新</span>
  <button class="px-2.5 py-0.5 bg-emerald-600 text-white rounded text-[11px] font-semibold">立即更新</button>
</div>
''')

screens[72] = ("72_error_local_service.html", "错误样张 · 本地服务异常", "overview", '''
<div class="p-5 bg-white squircle border border-red-300 shadow-xs max-w-md text-xs flex flex-col gap-2">
  <span class="font-bold text-red-600">无法连接 127.0.0.1:19090</span>
  <span class="text-on-surface-variant">请确认内核进程是否在运行</span>
</div>
''')

screens[73] = ("73_error_kernel_check.html", "错误样张 · 内核校验错误", "overview", '''
<div class="p-5 bg-white squircle border border-red-300 shadow-xs max-w-md text-xs flex flex-col gap-2">
  <span class="font-bold text-red-600">内核二进制文件校验失败</span>
</div>
''')

screens[74] = ("74_error_disk_full.html", "错误样张 · 磁盘写满", "overview", '''
<div class="p-5 bg-white squircle border border-red-300 shadow-xs max-w-md text-xs flex flex-col gap-2">
  <span class="font-bold text-red-600">磁盘空间不足 (ENOSPC)</span>
  <span class="text-on-surface-variant">SQLite 写入失败，可用存储空间低于 100MB</span>
</div>
''')

screens[75] = ("75_error_update_rollback.html", "错误样张 · 更新已回退", "overview", '''
<div class="p-5 bg-white squircle border border-amber-300 shadow-xs max-w-md text-xs flex flex-col gap-2">
  <span class="font-bold text-amber-600">更新启动异常，已回退至旧版本</span>
</div>
''')

screens[76] = ("76_error_rate_limit.html", "错误样张 · 接口限流 429", "overview", '''
<div class="p-5 bg-white squircle border border-amber-300 shadow-xs max-w-md text-xs flex flex-col gap-2">
  <span class="font-bold text-amber-600">测试端点频率超限 (HTTP 429)</span>
  <span class="text-on-surface-variant">已被 OpenAI / Google 临时限制，建议等待 60 秒后重试</span>
</div>
''')

# 77 to 82: Empty States
screens[77] = ("77_empty_first.html", "空态 · 首次使用", "overview", '''
<div class="h-full flex flex-col items-center justify-center gap-3 text-center text-xs">
  <span class="font-bold text-sm">欢迎使用 IPCheck 节点体检台</span>
  <span class="text-on-surface-variant">开启首检向导，3 步建立延迟基线与流媒体矩阵</span>
</div>
''')

screens[78] = ("78_empty_filtered.html", "空态 · 筛选结果为空", "nodes", '''
<div class="h-full flex flex-col items-center justify-center gap-2 text-center text-xs">
  <span class="font-bold">未找到匹配的节点</span>
  <span class="text-on-surface-variant">请清除筛选标签或更改搜索条件</span>
</div>
''')

screens[79] = ("79_empty_search.html", "空态 · 搜索无匹配", "nodes", '''
<div class="h-full flex flex-col items-center justify-center gap-2 text-center text-xs">
  <span class="font-bold">无搜索结果</span>
</div>
''')

screens[80] = ("80_empty_uninspected.html", "空态 · 节点未体检", "nodes", '''
<div class="h-full flex flex-col items-center justify-center gap-2 text-center text-xs">
  <span class="font-bold">所有节点尚未进行初次体检</span>
</div>
''')

screens[81] = ("81_empty_candidates.html", "空态 · 0 推荐候选", "recommend", '''
<div class="h-full flex flex-col items-center justify-center gap-2 text-center text-xs">
  <span class="font-bold">无达标优质推荐节点</span>
</div>
''')

screens[82] = ("82_empty_no_node_selected.html", "空态 · 未选择节点", "trends", '''
<div class="h-full flex flex-col items-center justify-center gap-2 text-center text-xs">
  <span class="font-bold">未选择任何节点</span>
</div>
''')

# 83 to 92: Guide Evolution Matrix
screens[83] = ("83_guide_panel_step1.html", "首检面板 · 第 1 步基线", "overview", '''
<div class="p-6 bg-white squircle border border-outline-variant max-w-lg mx-auto text-xs">
  <span class="font-bold text-sm">步骤 1: 导入订阅</span>
</div>
''')

screens[84] = ("84_guide_panel_step1_fail.html", "首检面板 · 第 1 步失败", "overview", '''
<div class="p-6 bg-white squircle border border-red-300 max-w-lg mx-auto text-xs text-red-600">
  <span class="font-bold text-sm">步骤 1: 解析失败</span>
</div>
''')

screens[85] = ("85_guide_panel_step2.html", "首检面板 · 第 2 步基线", "overview", '''
<div class="p-6 bg-white squircle border border-outline-variant max-w-lg mx-auto text-xs">
  <span class="font-bold text-sm">步骤 2: 体检准备</span>
</div>
''')

screens[86] = ("86_guide_panel_scope.html", "首检面板 · 更改体检范围", "overview", '''
<div class="p-6 bg-white squircle border border-outline-variant max-w-lg mx-auto text-xs">
  <span class="font-bold text-sm">步骤 2: 仅检查香港/日本节点</span>
</div>
''')

screens[87] = ("87_guide_panel_speed_test.html", "首检面板 · 开启测速", "overview", '''
<div class="p-6 bg-white squircle border border-outline-variant max-w-lg mx-auto text-xs">
  <span class="font-bold text-sm">步骤 2: 已勾选下载测速</span>
</div>
''')

screens[88] = ("88_guide_panel_checking.html", "首检面板 · 体检进行中", "overview", '''
<div class="p-6 bg-white squircle border border-outline-variant max-w-lg mx-auto text-xs">
  <span class="font-bold text-sm">步骤 2: 正在体检 18/62...</span>
</div>
''')

screens[89] = ("89_guide_panel_aborted.html", "首检面板 · 中止停留", "overview", '''
<div class="p-6 bg-white squircle border border-amber-300 max-w-lg mx-auto text-xs">
  <span class="font-bold text-sm">步骤 2: 体检已手动中止</span>
</div>
''')

screens[90] = ("90_guide_panel_kernel_error.html", "首检面板 · 内核离线", "overview", '''
<div class="p-6 bg-white squircle border border-red-300 max-w-lg mx-auto text-xs">
  <span class="font-bold text-sm">步骤 2: 内核离线异常</span>
</div>
''')

screens[91] = ("91_guide_panel_step3.html", "首检面板 · 第 3 步就绪", "overview", '''
<div class="p-6 bg-white squircle border border-outline-variant max-w-lg mx-auto text-xs">
  <span class="font-bold text-sm">步骤 3: 推荐列表就绪 (14 节点)</span>
</div>
''')

screens[92] = ("92_guide_panel_step3_zero.html", "首检面板 · 第 3 步 0 候选", "overview", '''
<div class="p-6 bg-white squircle border border-outline-variant max-w-lg mx-auto text-xs">
  <span class="font-bold text-sm">步骤 3: 0 个候选推荐</span>
</div>
''')

# 93: P-93-状态样张-分屏对照
screens[93] = ("93_state_split_comparison.html", "状态样张 · 五态分屏对照", "overview", '''
<div class="grid grid-cols-5 gap-3 h-full text-xs">
  <div class="p-3 bg-white squircle border border-outline-variant flex flex-col gap-2">
    <span class="font-bold text-emerald-600">1. 就绪态</span>
    <span class="text-[11px] text-on-surface-variant">数据完整展示</span>
  </div>
  <div class="p-3 bg-white squircle border border-outline-variant flex flex-col gap-2">
    <span class="font-bold text-primary">2. 加载态</span>
    <span class="text-[11px] text-on-surface-variant">进度条与动画</span>
  </div>
  <div class="p-3 bg-white squircle border border-outline-variant flex flex-col gap-2">
    <span class="font-bold text-amber-600">3. 空状态</span>
    <span class="text-[11px] text-on-surface-variant">空图标与指引</span>
  </div>
  <div class="p-3 bg-white squircle border border-outline-variant flex flex-col gap-2">
    <span class="font-bold text-red-600">4. 异常态</span>
    <span class="text-[11px] text-on-surface-variant">错误代码与重试</span>
  </div>
  <div class="p-3 bg-white squircle border border-outline-variant flex flex-col gap-2">
    <span class="font-bold text-purple-600">5. 中止态</span>
    <span class="text-[11px] text-on-surface-variant">阶段性数据保留</span>
  </div>
</div>
''')

print(f"Defined {len(screens)} screen templates.")

# Generate HTML files
for seq, (fname, title, nav, content) in screens.items():
    fpath = os.path.join(OUTPUT_DIR, fname)
    html = render_window(title, nav, content)
    with open(fpath, "w", encoding="utf-8") as f:
        f.write(html)
    print(f"Generated #{seq:02d} -> {fname}")

print("All screens generated successfully!")
