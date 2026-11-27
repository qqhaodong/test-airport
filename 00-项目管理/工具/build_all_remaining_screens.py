import os, json

OUTPUT_DIR = "06-设计交付/stitch/screens"
os.makedirs(OUTPUT_DIR, exist_ok=True)

# Common macOS Chrome template with 46px toolbar, authentic Apple HIG styling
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
    
    html = f'''<!DOCTYPE html>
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
  <!-- Standard macOS 46px Clean Titlebar -->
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

  <div class="flex flex-1 overflow-hidden">
    <!-- Sidebar -->
    <aside class="flex flex-col justify-between w-60 h-full p-3 bg-surface-container-low/70 border-r border-outline-variant shrink-0">
      <div class="flex flex-col gap-3">
        <div class="flex items-center gap-2.5 px-2 py-1">
          <div class="w-7 h-7 rounded-lg bg-primary flex items-center justify-center text-white shadow-xs">
            <span class="material-symbols-outlined text-[17px]">hub</span>
          </div>
          <div class="flex flex-col">
            <span class="text-xs font-bold text-on-surface tracking-tight">IPCheck</span>
            <span class="text-[10px] text-on-surface-variant font-mono">Telemetry v2.4</span>
          </div>
        </div>
        
        <nav class="flex flex-col gap-1">
          {nav_html}
        </nav>
      </div>
      
      <!-- Footer Kernel Status -->
      <div class="p-2 rounded-lg bg-white/60 border border-outline-variant/60 flex items-center justify-between text-xs">
        <div class="flex items-center gap-2">
          <span class="w-2 h-2 rounded-full bg-emerald-500 animate-pulse"></span>
          <div class="flex flex-col">
            <span class="text-[11px] font-medium text-on-surface">mihomo v1.19.2</span>
            <span class="text-[9px] text-on-surface-variant mono">127.0.0.1:19090</span>
          </div>
        </div>
        <span class="text-emerald-600 font-bold text-xs">✓</span>
      </div>
    </aside>

    <!-- Main Workspace -->
    <main class="flex-1 overflow-y-auto p-5 relative">
      {content_html}
      {fab_html}
    </main>
  </div>
</body>
</html>'''
    return html

print("Template initialized.")

# --- 1. New Run Sheet Modal ---
sheet_new_run = '''
<div class="relative h-full flex items-center justify-center">
  <div class="absolute inset-0 bg-black/25 backdrop-blur-[2px] z-40 flex items-center justify-center p-4">
    <div class="w-[520px] bg-white rounded-2xl shadow-2xl border border-outline-variant/80 overflow-hidden flex flex-col z-50">
      <div class="px-6 py-4 border-b border-outline-variant flex items-center justify-between bg-surface-container-low/30">
        <span class="text-sm font-bold text-on-surface">新建检查任务</span>
        <button class="w-6 h-6 rounded flex items-center justify-center text-on-surface-variant hover:bg-surface-container">✕</button>
      </div>

      <div class="p-6 flex flex-col gap-4 text-xs">
        <div class="flex flex-col gap-2">
          <label class="font-semibold text-on-surface">检查范围</label>
          <div class="grid grid-cols-3 gap-2">
            <label class="flex items-center gap-2 p-2.5 rounded-lg border border-primary bg-primary/5 cursor-pointer">
              <input type="radio" name="scope" checked class="text-primary">
              <div class="flex flex-col">
                <span class="font-medium text-on-surface">全部节点</span>
                <span class="text-[10px] text-on-surface-variant">共 62 个节点</span>
              </div>
            </label>
            <label class="flex items-center gap-2 p-2.5 rounded-lg border border-outline-variant hover:bg-surface-container-low cursor-pointer">
              <input type="radio" name="scope" class="text-primary">
              <div class="flex flex-col">
                <span class="font-medium text-on-surface">仅可用节点</span>
                <span class="text-[10px] text-on-surface-variant">共 58 个节点</span>
              </div>
            </label>
            <label class="flex items-center gap-2 p-2.5 rounded-lg border border-outline-variant hover:bg-surface-container-low cursor-pointer">
              <input type="radio" name="scope" class="text-primary">
              <div class="flex flex-col">
                <span class="font-medium text-on-surface">指定分组</span>
                <span class="text-[10px] text-on-surface-variant">主力亚太专线</span>
              </div>
            </label>
          </div>
        </div>

        <div class="flex flex-col gap-2">
          <label class="font-semibold text-on-surface">体检项目 (并发多路拨测)</label>
          <div class="flex flex-col gap-2 border border-outline-variant/70 rounded-xl p-3 bg-surface-container-low/30">
            <label class="flex items-center justify-between cursor-pointer">
              <span class="flex items-center gap-2"><input type="checkbox" checked class="rounded text-primary"><span>Google 基础连通性与 RTT 延迟</span></span>
              <span class="text-[10px] text-emerald-600 font-medium">必选基线</span>
            </label>
            <label class="flex items-center justify-between cursor-pointer">
              <span class="flex items-center gap-2"><input type="checkbox" checked class="rounded text-primary"><span>AI 服务矩阵可用性 (ChatGPT / Claude / Gemini)</span></span>
              <span class="text-[10px] text-primary font-medium">推荐开启</span>
            </label>
            <label class="flex items-center justify-between cursor-pointer">
              <span class="flex items-center gap-2"><input type="checkbox" checked class="rounded text-primary"><span>IP 纯净度与欺诈风险评估 (Scamalytics)</span></span>
              <span class="text-[10px] text-purple-600 font-medium">风控检测</span>
            </label>
            <label class="flex items-center justify-between cursor-pointer">
              <span class="flex items-center gap-2"><input type="checkbox" class="rounded text-primary"><span>实时测速带宽吞吐 (单节点下载 10MB)</span></span>
              <span class="text-[10px] text-amber-600 font-medium">耗费流量</span>
            </label>
          </div>
        </div>

        <div class="flex items-center justify-between pt-1">
          <div class="flex flex-col">
            <span class="font-medium text-on-surface">执行模式</span>
            <span class="text-[10px] text-on-surface-variant">增量检测仅重测超时与异常节点，全量模式覆盖所有节点</span>
          </div>
          <div class="flex items-center bg-surface-container-high/60 p-0.5 rounded-lg border border-outline-variant text-xs">
            <button class="px-3 py-1 rounded bg-white text-on-surface shadow-xs font-semibold">增量刷新</button>
            <button class="px-3 py-1 text-on-surface-variant hover:text-on-surface">全量重跑</button>
          </div>
        </div>
      </div>

      <div class="px-6 py-4 border-t border-outline-variant bg-surface-container-low/30 flex justify-end gap-2.5">
        <button class="px-4 py-1.5 rounded-lg border border-outline-variant text-xs font-medium text-on-surface hover:bg-surface-container">取消</button>
        <button class="px-4 py-1.5 rounded-lg bg-primary text-white text-xs font-medium hover:bg-primary/90 shadow-xs">开始体检 ⌘R</button>
      </div>
    </div>
  </div>
</div>
'''
with open(f"{OUTPUT_DIR}/11_sheet_new_run.html", "w", encoding="utf-8") as f:
    f.write(render_window("新建检查任务", "runs", sheet_new_run))

print("11_sheet_new_run.html created.")

# --- 2. First-Run Guide Steps ---
def render_guide_modal(step_num, title, subtitle, body_html, footer_actions_html):
    step_indicator = f'''
    <div class="flex items-center gap-2 mb-4">
      <div class="flex items-center gap-1.5 text-xs font-semibold {'text-primary' if step_num >= 1 else 'text-gray-400'}">
        <span class="w-5 h-5 rounded-full {'bg-primary text-white' if step_num >= 1 else 'bg-gray-200 text-gray-500'} flex items-center justify-center text-[10px]">1</span>
        <span>导入订阅</span>
      </div>
      <div class="w-8 h-px bg-outline-variant"></div>
      <div class="flex items-center gap-1.5 text-xs font-semibold {'text-primary' if step_num >= 2 else 'text-gray-400'}">
        <span class="w-5 h-5 rounded-full {'bg-primary text-white' if step_num >= 2 else 'bg-gray-200 text-gray-500'} flex items-center justify-center text-[10px]">2</span>
        <span>全网体检</span>
      </div>
      <div class="w-8 h-px bg-outline-variant"></div>
      <div class="flex items-center gap-1.5 text-xs font-semibold {'text-primary' if step_num >= 3 else 'text-gray-400'}">
        <span class="w-5 h-5 rounded-full {'bg-primary text-white' if step_num >= 3 else 'bg-gray-200 text-gray-500'} flex items-center justify-center text-[10px]">3</span>
        <span>锁定主力与导出</span>
      </div>
    </div>
    '''
    
    return f'''
    <div class="relative h-full flex items-center justify-center">
      <div class="absolute inset-0 bg-black/30 backdrop-blur-sm z-40 flex items-center justify-center p-4">
        <div class="w-[620px] bg-white rounded-2xl shadow-2xl border border-outline-variant/80 overflow-hidden flex flex-col z-50">
          <div class="px-8 pt-6 pb-2">
            {step_indicator}
            <h2 class="text-base font-bold text-on-surface">{title}</h2>
            <p class="text-xs text-on-surface-variant mt-0.5">{subtitle}</p>
          </div>
          <div class="px-8 py-5 flex flex-col gap-4 text-xs">
            {body_html}
          </div>
          <div class="px-8 py-4 border-t border-outline-variant bg-surface-container-low/30 flex justify-between items-center">
            <button class="text-xs text-on-surface-variant hover:text-on-surface">跳过引导，稍后配置</button>
            <div class="flex items-center gap-2">
              {footer_actions_html}
            </div>
          </div>
        </div>
      </div>
    </div>
    '''

# Step 1: Import
step1_body = '''
<div class="flex flex-col gap-3">
  <div class="flex flex-col gap-1.5">
    <label class="font-semibold text-on-surface">订阅链接地址 (URL)</label>
    <div class="relative">
      <input type="text" placeholder="https://airport.com/api/v1/subscribe?token=..." class="w-full px-3 py-2.5 rounded-lg border border-outline-variant text-xs font-mono focus:ring-1 focus:ring-primary focus:outline-none">
    </div>
    <span class="text-[11px] text-on-surface-variant">支持一键粘贴 Clash, Surge 或 Base64 格式订阅源。本地即时解析，不上传任何云端。</span>
  </div>
  
  <div class="p-3.5 rounded-xl bg-surface-container-low/60 border border-outline-variant flex items-center justify-between">
    <div class="flex items-center gap-2.5">
      <span class="material-symbols-outlined text-primary text-[20px]">upload_file</span>
      <div class="flex flex-col">
        <span class="font-medium text-on-surface">或者从本机导入本地 YAML 配置文件</span>
        <span class="text-[10px] text-on-surface-variant">支持直接解析 config.yaml 节点列表</span>
      </div>
    </div>
    <button class="px-3 py-1 rounded bg-white border border-outline-variant text-xs font-medium text-on-surface hover:bg-surface-container">选择文件...</button>
  </div>
</div>
'''
step1_foot = '<button class="px-5 py-1.5 rounded-lg bg-primary text-white text-xs font-medium hover:bg-primary/90 shadow-xs">解析并进入下一步 →</button>'
with open(f"{OUTPUT_DIR}/12_first_run_step1.html", "w", encoding="utf-8") as f:
    f.write(render_window("首次体检引导 · 步骤 1", "overview", render_guide_modal(1, "欢迎使用 IPCheck · 导入节点订阅", "第一步：接入您的机场或专线订阅源，建立网络节点拓扑基准", step1_body, step1_foot)))

# Step 2: Testing
step2_body = '''
<div class="flex flex-col items-center justify-center py-6 gap-4">
  <div class="relative w-20 h-20 flex items-center justify-center">
    <div class="w-full h-full rounded-full border-4 border-gray-100"></div>
    <div class="w-full h-full rounded-full border-4 border-primary border-t-transparent animate-spin absolute top-0 left-0"></div>
    <span class="text-sm font-bold text-primary mono">62%</span>
  </div>
  <div class="flex flex-col items-center gap-1 text-center">
    <span class="text-sm font-semibold text-on-surface">多维网络矩阵并发拨测中...</span>
    <span class="text-xs text-on-surface-variant">正在对已导入的 62 个节点进行 Google 连通性、ChatGPT/Claude 可用性与 IP 纯净度检测</span>
    <span class="text-[11px] text-gray-400 mono mt-1">当前测试: 日本 01 BGP 专线 (并发池 8 协程) · 已完成 38/62</span>
  </div>
</div>
'''
step2_foot = '<button class="px-4 py-1.5 rounded-lg border border-outline-variant text-xs font-medium text-on-surface hover:bg-surface-container">中止</button><button class="px-5 py-1.5 rounded-lg bg-primary text-white text-xs font-medium opacity-50 cursor-not-allowed">等待体检完成...</button>'
with open(f"{OUTPUT_DIR}/12_first_run_step2.html", "w", encoding="utf-8") as f:
    f.write(render_window("首次体检引导 · 步骤 2", "overview", render_guide_modal(2, "正在执行首次全网体检", "第二步：全自动并发链路健康度拨测，耗时约 1~2 分钟", step2_body, step2_foot)))

# Step 3: Recommendation & Done
step3_body = '''
<div class="flex flex-col gap-3">
  <div class="p-3.5 rounded-xl bg-emerald-50 border border-emerald-200 flex items-center justify-between">
    <div class="flex items-center gap-2.5">
      <span class="text-emerald-600 font-bold text-lg">✓</span>
      <div class="flex flex-col">
        <span class="font-semibold text-emerald-900">体检完成！已识别 58 个可用节点</span>
        <span class="text-[11px] text-emerald-700">已自动剔除 3 个离线节点与 1 个风控封锁节点，发现 14 个优质主力候选。</span>
      </div>
    </div>
    <span class="text-xs font-bold text-emerald-800 mono">通过率 93.5%</span>
  </div>

  <span class="font-semibold text-on-surface text-xs mt-1">推荐首选主力节点 Top 3</span>
  <div class="grid grid-cols-3 gap-2 text-xs">
    <div class="p-3 rounded-lg border-2 border-primary bg-primary/5 flex flex-col gap-1">
      <span class="font-bold text-primary">🇯🇵 日本 01 BGP (94分)</span>
      <span class="text-[10px] text-on-surface-variant">延迟 62ms · AI全通 · 住宅IP</span>
      <span class="text-[10px] text-emerald-600 font-medium">综合首选</span>
    </div>
    <div class="p-3 rounded-lg border border-outline-variant bg-white flex flex-col gap-1">
      <span class="font-semibold text-on-surface">🇸🇬 新加坡 02 极速 (92分)</span>
      <span class="text-[10px] text-on-surface-variant">延迟 78ms · 流媒体全解锁</span>
      <span class="text-[10px] text-blue-600 font-medium">高速备用</span>
    </div>
    <div class="p-3 rounded-lg border border-outline-variant bg-white flex flex-col gap-1">
      <span class="font-semibold text-on-surface">🇭🇰 香港 04 优化 (91分)</span>
      <span class="text-[10px] text-on-surface-variant">延迟 38ms · 亚太超低延时</span>
      <span class="text-[10px] text-gray-600 font-medium">低延时备用</span>
    </div>
  </div>
</div>
'''
step3_foot = '<button class="px-5 py-1.5 rounded-lg bg-primary text-white text-xs font-medium hover:bg-primary/90 shadow-xs">一键应用推荐并进入控制台 →</button>'
with open(f"{OUTPUT_DIR}/12_first_run_step3.html", "w", encoding="utf-8") as f:
    f.write(render_window("首次体检引导 · 步骤 3", "overview", render_guide_modal(3, "体检完成 · 锁定主力推荐", "第三步：基于加权评分算法为您挑选的高品质低延迟节点", step3_body, step3_foot)))

print("First-run guide 3 steps created.")

# --- 3. Node Details Drawer (4 Tabs) ---
def render_node_drawer(active_tab, tab_body_html):
    tabs = [
        ("service", "服务状态"),
        ("purity", "纯净度检测"),
        ("latency", "延迟走势"),
        ("raw", "原始配置"),
    ]
    tabs_html = "".join([
        f'<button class="flex-1 py-1 rounded {"bg-white text-on-surface shadow-xs font-semibold" if k == active_tab else "text-on-surface-variant hover:text-on-surface"}">{lbl}</button>'
        for k, lbl in tabs
    ])
    
    drawer = f'''
    <div class="relative h-full">
      <!-- Background Nodes Page Content Simulated -->
      <div class="p-4 bg-white squircle border border-outline-variant opacity-30 select-none pointer-events-none">
        <div class="h-8 w-48 bg-gray-200 rounded mb-4"></div>
        <div class="h-64 bg-gray-100 rounded"></div>
      </div>

      <!-- Slide-out Drawer Panel (500px) -->
      <div class="absolute inset-0 bg-black/15 backdrop-blur-[1px] flex justify-end z-40">
        <div class="w-[500px] h-full bg-white shadow-2xl border-l border-outline-variant flex flex-col justify-between">
          <!-- Drawer Header -->
          <div class="px-5 py-3 border-b border-outline-variant flex items-center justify-between bg-surface-container-low/40">
            <div class="flex items-center gap-2.5">
              <span class="text-xl">🇯🇵</span>
              <div class="flex flex-col">
                <div class="flex items-center gap-2">
                  <span class="text-sm font-bold text-on-surface">日本 01 BGP 专线</span>
                  <span class="px-1.5 py-0.2 rounded bg-emerald-50 text-emerald-700 text-[10px] font-semibold">健康</span>
                </div>
                <span class="text-[11px] text-on-surface-variant mono">153.120.44.82 · AS2514 NTT Communications</span>
              </div>
            </div>
            <button class="w-6 h-6 rounded flex items-center justify-center text-on-surface-variant hover:bg-surface-container-high">✕</button>
          </div>

          <!-- Drawer 4 Tabs Header -->
          <div class="px-5 pt-3 border-b border-outline-variant bg-surface-container-low/20">
            <div class="flex items-center bg-surface-container-high/60 p-0.5 rounded-lg border border-outline-variant text-xs font-medium">
              {tabs_html}
            </div>
          </div>

          <!-- Drawer Body Content -->
          <div class="flex-1 overflow-y-auto p-5 flex flex-col gap-4 text-xs">
            {tab_body_html}
          </div>

          <!-- Drawer Footer -->
          <div class="p-4 border-t border-outline-variant bg-surface-container-low/30 flex justify-between items-center">
            <span class="text-[11px] text-on-surface-variant">上次检测: 10 分钟前</span>
            <div class="flex items-center gap-2">
              <button class="px-3 py-1.5 rounded border border-outline-variant text-xs text-on-surface hover:bg-surface-container">立即重测</button>
              <button class="px-3 py-1.5 rounded bg-primary text-white text-xs font-medium hover:bg-primary/90">设为主力节点</button>
            </div>
          </div>
        </div>
      </div>
    </div>
    '''
    return drawer

# Tab 1: Service Status
service_tab_body = '''
<div class="flex flex-col gap-3">
  <span class="text-xs font-semibold text-on-surface">AI 与云端服务连通性诊断</span>
  <div class="grid grid-cols-2 gap-2.5">
    <div class="p-3 rounded-xl border border-outline-variant bg-surface-container-low/40 flex items-center justify-between">
      <div class="flex items-center gap-2">
        <span class="w-2 h-2 rounded-full bg-emerald-500"></span>
        <span class="font-medium">Google 全球</span>
      </div>
      <span class="mono font-semibold text-emerald-600">62 ms</span>
    </div>
    <div class="p-3 rounded-xl border border-outline-variant bg-surface-container-low/40 flex items-center justify-between">
      <div class="flex items-center gap-2">
        <span class="w-2 h-2 rounded-full bg-emerald-500"></span>
        <span class="font-medium">ChatGPT / Web</span>
      </div>
      <span class="mono font-semibold text-emerald-600">84 ms</span>
    </div>
    <div class="p-3 rounded-xl border border-outline-variant bg-surface-container-low/40 flex items-center justify-between">
      <div class="flex items-center gap-2">
        <span class="w-2 h-2 rounded-full bg-emerald-500"></span>
        <span class="font-medium">Claude (Strict Geo)</span>
      </div>
      <span class="mono font-semibold text-emerald-600">112 ms</span>
    </div>
    <div class="p-3 rounded-xl border border-outline-variant bg-surface-container-low/40 flex items-center justify-between">
      <div class="flex items-center gap-2">
        <span class="w-2 h-2 rounded-full bg-emerald-500"></span>
        <span class="font-medium">Google Gemini</span>
      </div>
      <span class="mono font-semibold text-emerald-600">68 ms</span>
    </div>
  </div>

  <span class="text-xs font-semibold text-on-surface mt-2">流媒体与内容平台原生解锁</span>
  <div class="flex flex-col gap-2 p-3 rounded-xl border border-outline-variant bg-surface-container-low/30">
    <div class="flex justify-between items-center"><span class="text-on-surface">Netflix 原生剧集</span><span class="text-emerald-600 font-semibold">完整解锁 (日本区)</span></div>
    <div class="flex justify-between items-center"><span class="text-on-surface">YouTube Premium</span><span class="text-emerald-600 font-semibold">原生日本 IP 无免翻送中</span></div>
    <div class="flex justify-between items-center"><span class="text-on-surface">Spotify / Disney+</span><span class="text-emerald-600 font-semibold">支持</span></div>
  </div>
</div>
'''
with open(f"{OUTPUT_DIR}/15_drawer_node_service.html", "w", encoding="utf-8") as f:
    f.write(render_window("节点详情 · 服务状态", "nodes", render_node_drawer("service", service_tab_body)))

# Tab 2: Purity
purity_tab_body = '''
<div class="flex flex-col gap-3">
  <div class="p-4 rounded-xl bg-emerald-50 border border-emerald-200 flex items-center justify-between">
    <div class="flex items-center gap-3">
      <div class="w-10 h-10 rounded-full bg-emerald-100 text-emerald-700 flex items-center justify-center font-bold text-sm">96</div>
      <div class="flex flex-col">
        <span class="font-bold text-emerald-900">纯净度极佳 · 住宅原生属性</span>
        <span class="text-[11px] text-emerald-700">Scamalytics 风险欺诈分仅为 0，未被任何安全联盟列入风控黑名单。</span>
      </div>
    </div>
  </div>

  <div class="flex flex-col gap-2 p-3 rounded-xl border border-outline-variant bg-surface-container-low/30">
    <div class="flex justify-between items-center"><span class="text-on-surface-variant">IP 属性类型</span><span class="font-medium text-on-surface">原生住宅宽带 (ISP Residential)</span></div>
    <div class="flex justify-between items-center"><span class="text-on-surface-variant">广播 / 原生</span><span class="font-medium text-emerald-600">原生非广播 (Native BGP)</span></div>
    <div class="flex justify-between items-center"><span class="text-on-surface-variant">Cloudflare 质询几率</span><span class="font-medium text-emerald-600">&lt; 0.5% (极低 Turnstile)</span></div>
    <div class="flex justify-between items-center"><span class="text-on-surface-variant">Google 验证码触发</span><span class="font-medium text-emerald-600">无 (No reCAPTCHA)</span></div>
  </div>
</div>
'''
with open(f"{OUTPUT_DIR}/16_drawer_node_purity.html", "w", encoding="utf-8") as f:
    f.write(render_window("节点详情 · 纯净度检测", "nodes", render_node_drawer("purity", purity_tab_body)))

# Tab 3: Latency Trend
latency_tab_body = '''
<div class="flex flex-col gap-3">
  <span class="text-xs font-semibold text-on-surface">近 24 小时延迟波动曲线 (ms)</span>
  <div class="h-44 w-full p-2 bg-surface-container-low/50 rounded-xl border border-outline-variant flex items-end">
    <svg class="w-full h-full overflow-visible" viewBox="0 0 400 120">
      <path d="M 0 65 Q 100 60, 200 68 T 400 62" fill="none" stroke="#28cd41" stroke-width="2.5"></path>
      <circle cx="400" cy="62" r="3.5" fill="#28cd41"></circle>
    </svg>
  </div>
  <div class="flex justify-between text-[10px] text-on-surface-variant mono">
    <span>-24h (60ms)</span><span>-18h (64ms)</span><span>-12h (68ms)</span><span>-6h (63ms)</span><span>当前 (62ms)</span>
  </div>

  <div class="p-3 rounded-xl border border-outline-variant bg-surface-container-low/30 flex justify-between items-center">
    <div class="flex flex-col"><span class="text-on-surface font-medium">抖动标准差 (Jitter)</span><span class="text-[10px] text-on-surface-variant">± 2.4 ms 极度平稳</span></div>
    <div class="flex flex-col text-right"><span class="text-on-surface font-medium">丢包率</span><span class="text-[10px] text-emerald-600 font-bold mono">0.0% (0/1000 pkt)</span></div>
  </div>
</div>
'''
with open(f"{OUTPUT_DIR}/17_drawer_node_latency.html", "w", encoding="utf-8") as f:
    f.write(render_window("节点详情 · 延迟走势", "nodes", render_node_drawer("latency", latency_tab_body)))

# Tab 4: Raw YAML
raw_tab_body = '''
<div class="flex flex-col gap-2">
  <div class="flex justify-between items-center">
    <span class="text-xs font-semibold text-on-surface">底层节点配置定义 (Clash / mihomo 格式)</span>
    <button class="px-2 py-0.5 rounded border border-outline-variant text-[10px] text-primary hover:bg-surface-container">复制 YAML</button>
  </div>
  <pre class="p-3.5 rounded-xl bg-gray-900 text-gray-200 font-mono text-[11px] leading-relaxed overflow-x-auto">
- name: "🇯🇵 日本 01 BGP 专线"
  type: ss
  server: 153.120.44.82
  port: 8443
  cipher: 2022-blake3-aes-128-gcm
  password: "kL9#mP2$vQ5!zX8@"
  udp: true
  tls: false
  skip-cert-verify: false
  network: tcp
  smux:
    enabled: true
    max-connections: 4
</pre>
</div>
'''
with open(f"{OUTPUT_DIR}/18_drawer_node_raw.html", "w", encoding="utf-8") as f:
    f.write(render_window("节点详情 · 原始配置", "nodes", render_node_drawer("raw", raw_tab_body)))

print("Node details 4 tabs created.")

# --- 4. Settings Sub-Tabs ---
def render_settings_tab(active_tab, body_html):
    tabs = [
        ("subs", "订阅源管理"),
        ("schedule", "定时体检"),
        ("runtime", "内核参数"),
        ("endpoints", "检查端点"),
        ("scoring", "评分与推荐"),
        ("storage", "缓存与存储"),
        ("about", "安全与关于"),
    ]
    tabs_html = "".join([
        f'<button class="px-3 py-1 rounded-md {"bg-surface-container-highest text-primary font-semibold shadow-xs" if k == active_tab else "text-on-surface-variant hover:text-on-surface"}">{lbl}</button>'
        for k, lbl in tabs
    ])
    
    content = f'''
    <div class="flex flex-col gap-4 max-w-5xl mx-auto">
      <div class="flex items-center justify-between bg-white px-3 py-2 squircle border border-outline-variant shadow-xs overflow-x-auto">
        <div class="flex items-center gap-1 text-xs">
          {tabs_html}
        </div>
        <div class="flex items-center gap-1.5 text-[11px] text-on-surface-variant mono">
          <span class="w-1.5 h-1.5 rounded-full bg-emerald-500"></span>
          APScheduler 守护中
        </div>
      </div>
      {body_html}
    </div>
    '''
    return content

# Settings - Schedule Tab
schedule_body = '''
<div class="bg-white rounded-xl border border-outline-variant shadow-xs p-5 flex flex-col gap-4 text-xs">
  <div class="flex items-center justify-between">
    <div class="flex flex-col gap-0.5">
      <span class="font-semibold text-on-surface text-sm">定时自动化体检计划</span>
      <span class="text-on-surface-variant text-[11px]">在后台周期性自动化运行链路与 AI 状态拨测</span>
    </div>
    <button class="px-3 py-1.5 rounded bg-primary text-white text-xs font-medium hover:bg-primary/90">+ 新增定时任务</button>
  </div>

  <div class="divide-y divide-outline-variant/60">
    <div class="py-3 flex items-center justify-between">
      <div class="flex items-center gap-3">
        <input type="checkbox" checked class="rounded text-primary focus:ring-0">
        <div class="flex flex-col">
          <span class="font-medium text-on-surface">每日早间全量体检 (08:00)</span>
          <span class="text-[11px] text-on-surface-variant mono">Cron: 0 8 * * * · 全部 62 节点 · 增量刷新模式</span>
        </div>
      </div>
      <div class="flex items-center gap-2">
        <span class="text-emerald-600 font-medium text-[11px]">下次执行: 明日 08:00</span>
        <button class="px-2 py-1 rounded border border-outline-variant text-[11px] hover:bg-surface-container">立即执行</button>
      </div>
    </div>
    <div class="py-3 flex items-center justify-between">
      <div class="flex items-center gap-3">
        <input type="checkbox" checked class="rounded text-primary focus:ring-0">
        <div class="flex flex-col">
          <span class="font-medium text-on-surface">日间高频增量心跳 (每 2 小时)</span>
          <span class="text-[11px] text-on-surface-variant mono">Interval: 120m · 仅检测超时与异常节点 (约 6 台)</span>
        </div>
      </div>
      <div class="flex items-center gap-2">
        <span class="text-blue-600 font-medium text-[11px]">下次执行: 1 小时 18 分钟后</span>
        <button class="px-2 py-1 rounded border border-outline-variant text-[11px] hover:bg-surface-container">立即执行</button>
      </div>
    </div>
  </div>
</div>
'''
with open(f"{OUTPUT_DIR}/19_settings_schedule.html", "w", encoding="utf-8") as f:
    f.write(render_window("设置 · 定时体检", "settings", render_settings_tab("schedule", schedule_body)))

# Settings - Runtime Tab
runtime_body = '''
<div class="bg-white rounded-xl border border-outline-variant shadow-xs p-5 flex flex-col gap-4 text-xs">
  <div class="flex flex-col gap-0.5">
    <span class="font-semibold text-on-surface text-sm">本地 mihomo 内核与守护参数</span>
    <span class="text-on-surface-variant text-[11px]">管理本机检测代理引擎、端口与外部控制密钥</span>
  </div>

  <div class="grid grid-cols-2 gap-4">
    <div class="flex flex-col gap-1.5">
      <label class="font-medium text-on-surface">内核可执行文件路径</label>
      <input type="text" value="/usr/local/bin/mihomo" class="px-3 py-2 rounded-lg border border-outline-variant text-xs font-mono">
    </div>
    <div class="flex flex-col gap-1.5">
      <label class="font-medium text-on-surface">外部控制端口 (RESTful API)</label>
      <input type="text" value="127.0.0.1:19090" class="px-3 py-2 rounded-lg border border-outline-variant text-xs font-mono">
    </div>
    <div class="flex flex-col gap-1.5">
      <label class="font-medium text-on-surface">本地混合代理监听端口 (Mixed Port)</label>
      <input type="text" value="7890" class="px-3 py-2 rounded-lg border border-outline-variant text-xs font-mono">
    </div>
    <div class="flex flex-col gap-1.5">
      <label class="font-medium text-on-surface">API Secret 通信密钥</label>
      <input type="password" value="************************" class="px-3 py-2 rounded-lg border border-outline-variant text-xs font-mono">
    </div>
  </div>

  <div class="p-3 rounded-lg bg-emerald-50 border border-emerald-200 flex items-center justify-between">
    <div class="flex items-center gap-2">
      <span class="text-emerald-600 font-bold">✓</span>
      <span class="text-emerald-900 font-medium">mihomo 内核健康校验通过 (v1.19.2-alpha linux/amd64 compat)</span>
    </div>
    <button class="px-3 py-1 rounded bg-white border border-emerald-300 text-emerald-800 text-xs font-medium hover:bg-emerald-100">重试连接探测</button>
  </div>
</div>
'''
with open(f"{OUTPUT_DIR}/20_settings_runtime.html", "w", encoding="utf-8") as f:
    f.write(render_window("设置 · 内核参数", "settings", render_settings_tab("runtime", runtime_body)))

# Settings - Endpoints Tab
endpoints_body = '''
<div class="bg-white rounded-xl border border-outline-variant shadow-xs p-5 flex flex-col gap-4 text-xs">
  <div class="flex flex-col gap-0.5">
    <span class="font-semibold text-on-surface text-sm">检测端点与超时配置</span>
    <span class="text-on-surface-variant text-[11px]">配置针对各项网络服务拨测的 URL 与预设超时阈值</span>
  </div>

  <div class="flex flex-col gap-3">
    <div class="flex items-center justify-between p-3 rounded-lg border border-outline-variant bg-surface-container-low/30">
      <div class="flex flex-col gap-0.5">
        <span class="font-medium text-on-surface">Google Connectivity Check (连通性基准)</span>
        <span class="font-mono text-[10px] text-on-surface-variant">http://www.google.com/generate_204</span>
      </div>
      <div class="flex items-center gap-2">
        <span class="text-[11px] text-on-surface-variant">超时:</span>
        <input type="text" value="3000ms" class="w-16 px-2 py-1 rounded border border-outline-variant font-mono text-center">
      </div>
    </div>

    <div class="flex items-center justify-between p-3 rounded-lg border border-outline-variant bg-surface-container-low/30">
      <div class="flex flex-col gap-0.5">
        <span class="font-medium text-on-surface">OpenAI / ChatGPT 严格连通端点</span>
        <span class="font-mono text-[10px] text-on-surface-variant">https://chatgpt.com/cdn-cgi/trace</span>
      </div>
      <div class="flex items-center gap-2">
        <span class="text-[11px] text-on-surface-variant">超时:</span>
        <input type="text" value="5000ms" class="w-16 px-2 py-1 rounded border border-outline-variant font-mono text-center">
      </div>
    </div>

    <div class="flex items-center justify-between p-3 rounded-lg border border-outline-variant bg-surface-container-low/30">
      <div class="flex flex-col gap-0.5">
        <span class="font-medium text-on-surface">Anthropic Claude Strict Geo-Gate 端点</span>
        <span class="font-mono text-[10px] text-on-surface-variant">https://claude.ai/api/auth/current_account</span>
      </div>
      <div class="flex items-center gap-2">
        <span class="text-[11px] text-on-surface-variant">超时:</span>
        <input type="text" value="5000ms" class="w-16 px-2 py-1 rounded border border-outline-variant font-mono text-center">
      </div>
    </div>
  </div>
</div>
'''
with open(f"{OUTPUT_DIR}/21_settings_endpoints.html", "w", encoding="utf-8") as f:
    f.write(render_window("设置 · 检查端点", "settings", render_settings_tab("endpoints", endpoints_body)))

# Settings - Security & About Tab
about_body = '''
<div class="bg-white rounded-xl border border-outline-variant shadow-xs p-5 flex flex-col gap-4 text-xs">
  <div class="flex items-center gap-3">
    <div class="w-12 h-12 rounded-xl bg-primary flex items-center justify-center text-white text-2xl font-bold shadow-xs">
      <span class="material-symbols-outlined text-[28px]">hub</span>
    </div>
    <div class="flex flex-col">
      <span class="text-base font-bold text-on-surface">IPCheck Desktop for macOS</span>
      <span class="text-[11px] text-on-surface-variant mono">Version 1.0.0 (Build 20261104.1) · Aqua Native</span>
    </div>
  </div>

  <div class="h-px bg-outline-variant"></div>

  <div class="flex flex-col gap-2">
    <span class="font-semibold text-on-surface">本地隐私与数据主权协议</span>
    <p class="text-on-surface-variant text-[11px] leading-relaxed">
      IPCheck 承诺 100% 运行在用户本地工作区环境中。所有节点拨测数据、订阅链接、IP 历史指标以及加权配置文件均保存在本机 SQLite 数据库中，绝不设立中心化数据收集服务器，不上传任何节点明细。
    </p>
  </div>

  <div class="flex items-center justify-between pt-2">
    <span class="text-on-surface-variant text-[11px]">当前版本已是最新版 (已开启自动静默更新检查)</span>
    <div class="flex items-center gap-2">
      <button class="px-3 py-1.5 rounded border border-outline-variant text-xs hover:bg-surface-container">检查更新</button>
      <button class="px-3 py-1.5 rounded border border-outline-variant text-xs hover:bg-surface-container">开源许可证 (MIT)</button>
    </div>
  </div>
</div>
'''
with open(f"{OUTPUT_DIR}/24_settings_about.html", "w", encoding="utf-8") as f:
    f.write(render_window("设置 · 安全与关于", "settings", render_settings_tab("about", about_body)))

# --- 5. Context Menu & Tray ---
# Node Context Menu
context_menu_content = '''
<div class="relative h-full">
  <!-- Dimmed Nodes Table Background -->
  <div class="p-4 bg-white squircle border border-outline-variant opacity-40 select-none pointer-events-none">
    <div class="h-8 bg-gray-200 rounded mb-4"></div>
    <div class="h-72 bg-gray-100 rounded"></div>
  </div>

  <!-- Native Context Menu Floating Layer -->
  <div class="absolute top-28 left-64 w-52 bg-white/95 backdrop-blur-xl rounded-xl shadow-2xl border border-outline-variant/80 p-1.5 flex flex-col gap-0.5 text-xs z-50">
    <button class="flex items-center gap-2 px-3 py-1.5 rounded-lg text-on-surface hover:bg-primary hover:text-white transition-colors text-left">
      <span class="material-symbols-outlined text-[15px]">play_circle</span>
      <span>立即重测此节点</span>
    </button>
    <button class="flex items-center gap-2 px-3 py-1.5 rounded-lg text-on-surface hover:bg-primary hover:text-white transition-colors text-left">
      <span class="material-symbols-outlined text-[15px]">info</span>
      <span>查看完整体检详情</span>
    </button>
    <button class="flex items-center gap-2 px-3 py-1.5 rounded-lg text-on-surface hover:bg-primary hover:text-white transition-colors text-left">
      <span class="material-symbols-outlined text-[15px]">star</span>
      <span>锁定为推荐主力</span>
    </button>
    <div class="h-px bg-outline-variant my-1"></div>
    <button class="flex items-center gap-2 px-3 py-1.5 rounded-lg text-on-surface hover:bg-primary hover:text-white transition-colors text-left">
      <span class="material-symbols-outlined text-[15px]">content_copy</span>
      <span>复制节点 YAML</span>
    </button>
    <button class="flex items-center gap-2 px-3 py-1.5 rounded-lg text-on-surface hover:bg-primary hover:text-white transition-colors text-left">
      <span class="material-symbols-outlined text-[15px]">edit</span>
      <span>编辑节点别名</span>
    </button>
    <div class="h-px bg-outline-variant my-1"></div>
    <button class="flex items-center gap-2 px-3 py-1.5 rounded-lg text-red-600 hover:bg-red-500 hover:text-white transition-colors text-left">
      <span class="material-symbols-outlined text-[15px]">block</span>
      <span>屏蔽 / 加入黑名单</span>
    </button>
  </div>
</div>
'''
with open(f"{OUTPUT_DIR}/25_node_context_menu.html", "w", encoding="utf-8") as f:
    f.write(render_window("节点管理 · 右键快捷菜单", "nodes", context_menu_content))

# Tray Menu & Exit Alert
tray_menu_content = '''
<div class="relative h-full flex flex-col items-center justify-center gap-6">
  <!-- macOS Menu Bar Item Simulated -->
  <div class="w-full max-w-sm bg-white/95 backdrop-blur-xl rounded-xl shadow-2xl border border-outline-variant/80 p-2 flex flex-col gap-1 text-xs">
    <div class="px-3 py-1.5 flex items-center justify-between border-b border-outline-variant pb-2">
      <div class="flex items-center gap-2">
        <span class="w-2 h-2 rounded-full bg-emerald-500"></span>
        <span class="font-bold text-on-surface">IPCheck 守护中</span>
      </div>
      <span class="text-[10px] text-on-surface-variant mono">58 可用 / 62</span>
    </div>
    <button class="flex items-center justify-between px-3 py-1.5 rounded text-on-surface hover:bg-primary hover:text-white">
      <span>立即执行全网体检</span>
      <span class="text-[10px] opacity-70">⌘R</span>
    </button>
    <button class="flex items-center justify-between px-3 py-1.5 rounded text-on-surface hover:bg-primary hover:text-white">
      <span>当前主力: 日本 01 BGP (62ms)</span>
      <span class="text-[10px] opacity-70">点击切换</span>
    </button>
    <div class="h-px bg-outline-variant my-0.5"></div>
    <button class="flex items-center justify-between px-3 py-1.5 rounded text-on-surface hover:bg-primary hover:text-white">
      <span>打开控制台主窗口</span>
      <span class="text-[10px] opacity-70">⌘O</span>
    </button>
    <button class="flex items-center justify-between px-3 py-1.5 rounded text-on-surface hover:bg-primary hover:text-white">
      <span>首选项设置...</span>
      <span class="text-[10px] opacity-70">⌘,</span>
    </button>
    <div class="h-px bg-outline-variant my-0.5"></div>
    <button class="flex items-center justify-between px-3 py-1.5 rounded text-red-600 hover:bg-red-500 hover:text-white">
      <span>退出 IPCheck</span>
      <span class="text-[10px] opacity-70">⌘Q</span>
    </button>
  </div>
</div>
'''
with open(f"{OUTPUT_DIR}/26_tray_menu.html", "w", encoding="utf-8") as f:
    f.write(render_window("状态栏托盘菜单", "overview", tray_menu_content))

print("All remaining screens built successfully!")
