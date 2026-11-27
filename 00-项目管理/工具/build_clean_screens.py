import os, json

OUTPUT_DIR = "06-设计交付/stitch/screens"
os.makedirs(OUTPUT_DIR, exist_ok=True)

# Common macOS Chrome template with 46px toolbar, authentic Apple HIG styling
def render_window(page_title, active_nav, content_html, right_actions_html="", fab_html=""):
    nav_items = [
        ("overview", "dashboard", "概览", "8974109901017248000"),
        ("nodes", "lan", "节点管理", ""),
        ("runs", "history", "检查任务", ""),
        ("trends", "trending_up", "趋势分析", ""),
        ("recommend", "stars", "节点推荐", ""),
        ("export", "ios_share", "配置导出", ""),
        ("settings", "settings", "设置", ""),
    ]
    
    nav_links = []
    for key, icon, label, _ in nav_items:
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

print("render_window template defined.")

# --- 1. Runs Page ---
runs_right = '''
<button class="flex items-center gap-1.5 px-2.5 py-1 rounded bg-white border border-outline-variant hover:bg-surface-container text-xs font-medium text-on-surface shadow-xs">
  <span class="material-symbols-outlined text-[15px] text-on-surface-variant">delete_sweep</span>
  <span>清空历史</span>
</button>
<button class="flex items-center gap-1.5 px-3 py-1 rounded bg-primary text-white hover:bg-primary/90 text-xs font-medium shadow-xs">
  <span class="material-symbols-outlined text-[15px]">add</span>
  <span>新建检查</span>
</button>
'''

runs_content = '''
<div class="flex flex-col gap-5 max-w-6xl mx-auto">
  <!-- Active Running Card -->
  <div class="bg-white p-4 squircle border border-outline-variant shadow-xs flex items-center justify-between">
    <div class="flex items-center gap-4">
      <div class="w-12 h-12 rounded-full border-4 border-primary border-t-transparent animate-spin flex items-center justify-center">
        <span class="text-xs font-bold text-primary mono">68%</span>
      </div>
      <div class="flex flex-col gap-0.5">
        <div class="flex items-center gap-2">
          <span class="text-sm font-semibold text-on-surface">正在执行全量检查任务 · #R-1043</span>
          <span class="px-2 py-0.5 rounded-full bg-blue-50 text-primary border border-blue-200 text-[10px] font-medium">全量刷新</span>
        </div>
        <span class="text-xs text-on-surface-variant">当前测试节点: <span class="font-medium text-on-surface">香港 03 BGP 专线</span> · 正在拨测 Anthropic Claude 严格地理限制</span>
        <span class="text-[11px] text-on-surface-variant mono">已用时: 01:14 · 预估剩余: 00:36 · 已完成 42/62 节点</span>
      </div>
    </div>
    <div class="flex items-center gap-2">
      <button class="px-3 py-1.5 rounded-lg border border-red-200 bg-red-50 text-red-600 hover:bg-red-100 text-xs font-medium transition-colors">中止任务</button>
    </div>
  </div>

  <!-- Run History Table -->
  <div class="bg-white rounded-xl border border-outline-variant shadow-xs overflow-hidden flex flex-col">
    <div class="px-4 py-3 border-b border-outline-variant flex items-center justify-between bg-surface-container-low/40">
      <span class="text-xs font-semibold text-on-surface">历史检查记录 (共 48 次运行)</span>
      <span class="text-xs text-on-surface-variant">保留近 30 天拨测指标快照</span>
    </div>
    
    <table class="w-full text-left text-xs">
      <thead class="bg-surface-container-low/60 text-on-surface-variant font-medium border-b border-outline-variant">
        <tr>
          <th class="py-2.5 px-4">任务编号</th>
          <th class="py-2.5 px-4">触发模式</th>
          <th class="py-2.5 px-4">检测范围</th>
          <th class="py-2.5 px-4">耗时</th>
          <th class="py-2.5 px-4">健康率 / 通过</th>
          <th class="py-2.5 px-4">执行时间</th>
          <th class="py-2.5 px-4 text-right">操作</th>
        </tr>
      </thead>
      <tbody class="divide-y divide-outline-variant/60">
        <tr class="hover:bg-surface-container-low/30 transition-colors">
          <td class="py-2.5 px-4 font-semibold text-primary mono">#R-1042</td>
          <td class="py-2.5 px-4"><span class="px-2 py-0.5 rounded bg-gray-100 text-gray-700 text-[11px]">定时任务</span></td>
          <td class="py-2.5 px-4 text-on-surface">全部节点 (62)</td>
          <td class="py-2.5 px-4 mono text-on-surface-variant">02:48</td>
          <td class="py-2.5 px-4"><span class="text-emerald-600 font-semibold mono">56/62</span> <span class="text-gray-400 text-[10px]">(90.3%)</span></td>
          <td class="py-2.5 px-4 text-on-surface-variant">今日 08:00</td>
          <td class="py-2.5 px-4 text-right"><button class="text-primary hover:underline font-medium">查看报告</button></td>
        </tr>
        <tr class="hover:bg-surface-container-low/30 transition-colors">
          <td class="py-2.5 px-4 font-semibold text-primary mono">#R-1041</td>
          <td class="py-2.5 px-4"><span class="px-2 py-0.5 rounded bg-blue-50 text-blue-700 text-[11px]">手动触发</span></td>
          <td class="py-2.5 px-4 text-on-surface">主力订阅 (38)</td>
          <td class="py-2.5 px-4 mono text-on-surface-variant">01:12</td>
          <td class="py-2.5 px-4"><span class="text-emerald-600 font-semibold mono">36/38</span> <span class="text-gray-400 text-[10px]">(94.7%)</span></td>
          <td class="py-2.5 px-4 text-on-surface-variant">昨日 21:15</td>
          <td class="py-2.5 px-4 text-right"><button class="text-primary hover:underline font-medium">查看报告</button></td>
        </tr>
        <tr class="hover:bg-surface-container-low/30 transition-colors">
          <td class="py-2.5 px-4 font-semibold text-primary mono">#R-1040</td>
          <td class="py-2.5 px-4"><span class="px-2 py-0.5 rounded bg-gray-100 text-gray-700 text-[11px]">增量更新</span></td>
          <td class="py-2.5 px-4 text-on-surface">异常重测 (6)</td>
          <td class="py-2.5 px-4 mono text-on-surface-variant">00:24</td>
          <td class="py-2.5 px-4"><span class="text-amber-600 font-semibold mono">4/6</span> <span class="text-gray-400 text-[10px]">(66.7%)</span></td>
          <td class="py-2.5 px-4 text-on-surface-variant">昨日 18:30</td>
          <td class="py-2.5 px-4 text-right"><button class="text-primary hover:underline font-medium">查看报告</button></td>
        </tr>
        <tr class="hover:bg-surface-container-low/30 transition-colors">
          <td class="py-2.5 px-4 font-semibold text-primary mono">#R-1039</td>
          <td class="py-2.5 px-4"><span class="px-2 py-0.5 rounded bg-gray-100 text-gray-700 text-[11px]">定时任务</span></td>
          <td class="py-2.5 px-4 text-on-surface">全部节点 (62)</td>
          <td class="py-2.5 px-4 mono text-on-surface-variant">02:51</td>
          <td class="py-2.5 px-4"><span class="text-emerald-600 font-semibold mono">55/62</span> <span class="text-gray-400 text-[10px]">(88.7%)</span></td>
          <td class="py-2.5 px-4 text-on-surface-variant">昨日 08:00</td>
          <td class="py-2.5 px-4 text-right"><button class="text-primary hover:underline font-medium">查看报告</button></td>
        </tr>
      </tbody>
    </table>
  </div>
</div>
'''

with open(f"{OUTPUT_DIR}/03_runs.html", "w", encoding="utf-8") as f:
    f.write(render_window("检查任务", "runs", runs_content, runs_right))

print("03_runs.html created.")

# --- 2. Trends Page ---
trends_right = '''
<div class="flex items-center bg-surface-container-high/60 p-0.5 rounded-lg border border-outline-variant text-[11px] font-medium">
  <button class="px-2.5 py-0.5 rounded bg-white text-on-surface shadow-xs font-semibold">7 天</button>
  <button class="px-2.5 py-0.5 text-on-surface-variant hover:text-on-surface">14 天</button>
  <button class="px-2.5 py-0.5 text-on-surface-variant hover:text-on-surface">30 天</button>
</div>
'''

trends_content = '''
<div class="flex flex-col gap-5 max-w-6xl mx-auto">
  <!-- 4 Summary KPI Cards -->
  <div class="grid grid-cols-1 md:grid-cols-4 gap-4">
    <div class="bg-white p-4 squircle border border-outline-variant shadow-xs flex flex-col gap-1">
      <span class="text-[11px] text-on-surface-variant font-medium">全网综合可用率</span>
      <div class="text-2xl font-bold tracking-tight text-on-surface mono">98.2%</div>
      <span class="text-[11px] text-emerald-600 font-medium">↑ 1.4% 环比上周提升</span>
    </div>
    <div class="bg-white p-4 squircle border border-outline-variant shadow-xs flex flex-col gap-1">
      <span class="text-[11px] text-on-surface-variant font-medium">全网 Google 延迟均值</span>
      <div class="text-2xl font-bold tracking-tight text-on-surface mono">118 <span class="text-xs font-normal text-on-surface-variant">ms</span></div>
      <span class="text-[11px] text-emerald-600 font-medium">↓ 7 ms P95: 232ms</span>
    </div>
    <div class="bg-white p-4 squircle border border-outline-variant shadow-xs flex flex-col gap-1">
      <span class="text-[11px] text-on-surface-variant font-medium">链路平均丢包率</span>
      <div class="text-2xl font-bold tracking-tight text-on-surface mono">0.8%</div>
      <span class="text-[11px] text-emerald-600 font-medium">稳定运行在低拥塞区间</span>
    </div>
    <div class="bg-white p-4 squircle border border-outline-variant shadow-xs flex flex-col gap-1">
      <span class="text-[11px] text-on-surface-variant font-medium">节点稳定性指数</span>
      <div class="text-2xl font-bold tracking-tight text-on-surface mono">94.6 <span class="text-xs font-normal text-on-surface-variant">分</span></div>
      <span class="text-[11px] text-blue-600 font-medium">42 节点达标优质准入</span>
    </div>
  </div>

  <!-- Trends Curve & Heatmap -->
  <div class="grid grid-cols-1 lg:grid-cols-2 gap-4">
    <div class="bg-white p-4 squircle border border-outline-variant shadow-xs flex flex-col gap-3">
      <div class="flex items-center justify-between">
        <span class="text-xs font-semibold text-on-surface">近 7 天多协议拨测延迟波动 (ms)</span>
        <div class="flex items-center gap-3 text-[10px]">
          <span class="flex items-center gap-1"><span class="w-2 h-0.5 bg-blue-500"></span>HTTP RTT</span>
          <span class="flex items-center gap-1"><span class="w-2 h-0.5 bg-emerald-500"></span>TCPing</span>
          <span class="flex items-center gap-1"><span class="w-2 h-0.5 bg-purple-500"></span>ICMP</span>
        </div>
      </div>
      <!-- SVG Simulated Clean Chart -->
      <div class="h-48 w-full flex items-end pt-4 pb-2 border-b border-outline-variant">
        <svg class="w-full h-full overflow-visible" viewBox="0 0 500 150">
          <path d="M 0 110 Q 70 80, 140 95 T 280 70 T 420 85 T 500 65" fill="none" stroke="#0071e3" stroke-width="2.5"></path>
          <path d="M 0 125 Q 70 100, 140 115 T 280 90 T 420 105 T 500 85" fill="none" stroke="#28cd41" stroke-width="2" stroke-dasharray="3,3"></path>
          <circle cx="500" cy="65" r="4" fill="#0071e3"></circle>
        </svg>
      </div>
      <div class="flex justify-between text-[10px] text-on-surface-variant mono">
        <span>04/28</span><span>04/29</span><span>04/30</span><span>05/01</span><span>05/02</span><span>05/03</span><span>今日 (118ms)</span>
      </div>
    </div>

    <div class="bg-white p-4 squircle border border-outline-variant shadow-xs flex flex-col gap-3">
      <div class="flex items-center justify-between">
        <span class="text-xs font-semibold text-on-surface">24 小时节点全景可用度热力阵列</span>
        <span class="text-[10px] text-on-surface-variant">深绿: 100% · 浅灰: 离线</span>
      </div>
      <!-- Heatmap Grid -->
      <div class="grid grid-cols-12 gap-1.5 h-48 content-center">
        <!-- 24 blocks simulated -->
        <div class="h-8 rounded bg-emerald-500/90 flex items-center justify-center text-[10px] text-white mono">00h</div>
        <div class="h-8 rounded bg-emerald-500/90 flex items-center justify-center text-[10px] text-white mono">02h</div>
        <div class="h-8 rounded bg-emerald-500/90 flex items-center justify-center text-[10px] text-white mono">04h</div>
        <div class="h-8 rounded bg-emerald-500/90 flex items-center justify-center text-[10px] text-white mono">06h</div>
        <div class="h-8 rounded bg-emerald-500/90 flex items-center justify-center text-[10px] text-white mono">08h</div>
        <div class="h-8 rounded bg-amber-500/80 flex items-center justify-center text-[10px] text-white mono">10h</div>
        <div class="h-8 rounded bg-emerald-500/90 flex items-center justify-center text-[10px] text-white mono">12h</div>
        <div class="h-8 rounded bg-emerald-500/90 flex items-center justify-center text-[10px] text-white mono">14h</div>
        <div class="h-8 rounded bg-emerald-500/90 flex items-center justify-center text-[10px] text-white mono">16h</div>
        <div class="h-8 rounded bg-amber-500/80 flex items-center justify-center text-[10px] text-white mono">18h</div>
        <div class="h-8 rounded bg-emerald-500/90 flex items-center justify-center text-[10px] text-white mono">20h</div>
        <div class="h-8 rounded bg-emerald-500 flex items-center justify-center text-[10px] text-white mono font-bold">22h</div>
      </div>
      <div class="text-[11px] text-on-surface-variant flex items-center justify-between">
        <span>高峰期轻微波动 (10h, 18h 亚太骨干拥塞)</span>
        <span class="text-emerald-600 font-medium">离岸稳定性良好</span>
      </div>
    </div>
  </div>
</div>
'''

with open(f"{OUTPUT_DIR}/04_trends.html", "w", encoding="utf-8") as f:
    f.write(render_window("趋势分析", "trends", trends_content, trends_right))

print("04_trends.html created.")

# --- 3. Recommend Page ---
rec_right = '''
<button class="flex items-center gap-1.5 px-3 py-1 rounded bg-primary text-white hover:bg-primary/90 text-xs font-medium shadow-xs">
  <span class="material-symbols-outlined text-[15px]">auto_fix_high</span>
  <span>重新测算评分</span>
</button>
'''

rec_content = '''
<div class="flex gap-5 max-w-6xl mx-auto">
  <!-- Left Filter & Weights Panel (w-80) -->
  <div class="w-80 flex flex-col gap-4 shrink-0">
    <div class="bg-white p-4 squircle border border-outline-variant shadow-xs flex flex-col gap-4">
      <span class="text-xs font-semibold text-on-surface">准入硬性门槛</span>
      <div class="flex flex-col gap-2.5 text-xs text-on-surface">
        <label class="flex items-center justify-between cursor-pointer">
          <span>Google 延迟上限</span>
          <span class="px-2 py-0.5 rounded bg-surface-container-high mono text-[11px]">&lt; 150 ms</span>
        </label>
        <label class="flex items-center justify-between cursor-pointer">
          <span>AI 全功能全通</span>
          <input type="checkbox" checked class="rounded text-primary focus:ring-0">
        </label>
        <label class="flex items-center justify-between cursor-pointer">
          <span>Claude 严格地理准入</span>
          <input type="checkbox" checked class="rounded text-primary focus:ring-0">
        </label>
        <label class="flex items-center justify-between cursor-pointer">
          <span>原生 / 住宅 IP 优先</span>
          <input type="checkbox" checked class="rounded text-primary focus:ring-0">
        </label>
      </div>

      <div class="h-px bg-outline-variant"></div>

      <span class="text-xs font-semibold text-on-surface">加权评分算法权重</span>
      <div class="flex flex-col gap-3 text-xs">
        <div class="flex flex-col gap-1">
          <div class="flex justify-between text-on-surface-variant text-[11px]">
            <span>网络延迟权重</span><span class="mono font-semibold text-on-surface">40%</span>
          </div>
          <div class="h-1.5 rounded-full bg-gray-100 overflow-hidden"><div class="h-full bg-primary" style="width: 40%"></div></div>
        </div>
        <div class="flex flex-col gap-1">
          <div class="flex justify-between text-on-surface-variant text-[11px]">
            <span>历史稳定性 / 丢包</span><span class="mono font-semibold text-on-surface">30%</span>
          </div>
          <div class="h-1.5 rounded-full bg-gray-100 overflow-hidden"><div class="h-full bg-emerald-500" style="width: 30%"></div></div>
        </div>
        <div class="flex flex-col gap-1">
          <div class="flex justify-between text-on-surface-variant text-[11px]">
            <span>IP 纯净度 / 低风控</span><span class="mono font-semibold text-on-surface">30%</span>
          </div>
          <div class="h-1.5 rounded-full bg-gray-100 overflow-hidden"><div class="h-full bg-purple-500" style="width: 30%"></div></div>
        </div>
      </div>
    </div>
  </div>

  <!-- Right Recommendations Grid -->
  <div class="flex-1 flex flex-col gap-4">
    <div class="flex items-center justify-between">
      <span class="text-xs font-semibold text-on-surface">推荐主力候选节点 (共 14 个达标)</span>
      <span class="text-xs text-on-surface-variant">基于当前规则算法排序</span>
    </div>

    <div class="grid grid-cols-1 md:grid-cols-3 gap-3">
      <!-- Top 1 Card -->
      <div class="bg-white p-4 squircle border-2 border-primary/60 shadow-xs flex flex-col justify-between relative overflow-hidden">
        <div class="absolute top-0 right-0 bg-primary text-white text-[9px] font-bold px-2 py-0.5 rounded-bl">主力首选</div>
        <div class="flex flex-col gap-2">
          <div class="flex items-center gap-1.5">
            <span class="text-lg">🇯🇵</span>
            <span class="text-xs font-semibold text-on-surface">日本 01 BGP 专线</span>
          </div>
          <div class="flex items-baseline gap-1">
            <span class="text-2xl font-bold text-primary mono">94</span>
            <span class="text-xs text-on-surface-variant font-normal">分</span>
          </div>
          <div class="flex flex-wrap gap-1 text-[10px]">
            <span class="px-1.5 py-0.5 rounded bg-blue-50 text-blue-700 mono">62ms</span>
            <span class="px-1.5 py-0.5 rounded bg-emerald-50 text-emerald-700">住宅 IP</span>
            <span class="px-1.5 py-0.5 rounded bg-purple-50 text-purple-700">AI 全通</span>
          </div>
        </div>
        <button class="mt-3 w-full py-1 rounded bg-primary/10 hover:bg-primary/20 text-primary text-xs font-medium transition-colors">锁定为主选</button>
      </div>

      <!-- Top 2 Card -->
      <div class="bg-white p-4 squircle border border-outline-variant shadow-xs flex flex-col justify-between">
        <div class="flex flex-col gap-2">
          <div class="flex items-center gap-1.5">
            <span class="text-lg">🇸🇬</span>
            <span class="text-xs font-semibold text-on-surface">新加坡 02 极速专线</span>
          </div>
          <div class="flex items-baseline gap-1">
            <span class="text-2xl font-bold text-emerald-600 mono">92</span>
            <span class="text-xs text-on-surface-variant font-normal">分</span>
          </div>
          <div class="flex flex-wrap gap-1 text-[10px]">
            <span class="px-1.5 py-0.5 rounded bg-blue-50 text-blue-700 mono">78ms</span>
            <span class="px-1.5 py-0.5 rounded bg-emerald-50 text-emerald-700">流媒体解</span>
            <span class="px-1.5 py-0.5 rounded bg-purple-50 text-purple-700">AI 全通</span>
          </div>
        </div>
        <button class="mt-3 w-full py-1 rounded bg-surface-container-high hover:bg-surface-container-highest text-on-surface text-xs font-medium transition-colors">设为主力备用</button>
      </div>

      <!-- Top 3 Card -->
      <div class="bg-white p-4 squircle border border-outline-variant shadow-xs flex flex-col justify-between">
        <div class="flex flex-col gap-2">
          <div class="flex items-center gap-1.5">
            <span class="text-lg">🇭🇰</span>
            <span class="text-xs font-semibold text-on-surface">香港 04 优化链路</span>
          </div>
          <div class="flex items-baseline gap-1">
            <span class="text-2xl font-bold text-emerald-600 mono">91</span>
            <span class="text-xs text-on-surface-variant font-normal">分</span>
          </div>
          <div class="flex flex-wrap gap-1 text-[10px]">
            <span class="px-1.5 py-0.5 rounded bg-blue-50 text-blue-700 mono">38ms</span>
            <span class="px-1.5 py-0.5 rounded bg-emerald-50 text-emerald-700">极低延迟</span>
            <span class="px-1.5 py-0.5 rounded bg-gray-100 text-gray-700">双栈 BGP</span>
          </div>
        </div>
        <button class="mt-3 w-full py-1 rounded bg-surface-container-high hover:bg-surface-container-highest text-on-surface text-xs font-medium transition-colors">设为主力备用</button>
      </div>
    </div>
  </div>
</div>
'''

with open(f"{OUTPUT_DIR}/05_recommend.html", "w", encoding="utf-8") as f:
    f.write(render_window("节点推荐", "recommend", rec_content, rec_right))

print("05_recommend.html created.")

# --- 4. Export Page ---
export_right = '''
<button class="flex items-center gap-1.5 px-3 py-1 rounded bg-primary text-white hover:bg-primary/90 text-xs font-medium shadow-xs">
  <span class="material-symbols-outlined text-[15px]">download</span>
  <span>生成并导出配置</span>
</button>
'''

export_content = '''
<div class="flex flex-col gap-5 max-w-5xl mx-auto">
  <!-- Target Client Segment -->
  <div class="flex items-center justify-between bg-white p-3 squircle border border-outline-variant shadow-xs">
    <div class="flex items-center gap-2">
      <span class="text-xs font-medium text-on-surface-variant">目标客户端内核:</span>
      <div class="flex items-center bg-surface-container-high/60 p-0.5 rounded-lg border border-outline-variant text-xs font-medium">
        <button class="px-3 py-1 rounded bg-white text-on-surface shadow-xs font-semibold">Clash Meta / Verge</button>
        <button class="px-3 py-1 text-on-surface-variant hover:text-on-surface">Shadowrocket</button>
        <button class="px-3 py-1 text-on-surface-variant hover:text-on-surface">Surge Mac / iOS</button>
        <button class="px-3 py-1 text-on-surface-variant hover:text-on-surface">Sing-box</button>
      </div>
    </div>
    <span class="text-[11px] text-on-surface-variant">适配 YAML 规则结构</span>
  </div>

  <!-- Lean Rules Strategy Card -->
  <div class="bg-white p-4 squircle border border-outline-variant shadow-xs flex flex-col gap-3">
    <span class="text-xs font-semibold text-on-surface">精简与过滤策略 (去粗取精)</span>
    <div class="grid grid-cols-1 md:grid-cols-2 gap-3 text-xs text-on-surface">
      <label class="flex items-center gap-2.5 p-2.5 rounded-lg border border-outline-variant hover:bg-surface-container-low/50 cursor-pointer">
        <input type="checkbox" checked class="rounded text-primary focus:ring-0">
        <div class="flex flex-col">
          <span class="font-medium">自动去重重复节点</span>
          <span class="text-[10px] text-on-surface-variant">基于出口真实 IP 与证书去重 (已消除 4 个冗余节点)</span>
        </div>
      </label>
      <label class="flex items-center gap-2.5 p-2.5 rounded-lg border border-outline-variant hover:bg-surface-container-low/50 cursor-pointer">
        <input type="checkbox" checked class="rounded text-primary focus:ring-0">
        <div class="flex flex-col">
          <span class="font-medium">自动剔除不可用与超时节点</span>
          <span class="text-[10px] text-on-surface-variant">已自动过滤 3 个握手失败与离线节点</span>
        </div>
      </label>
      <label class="flex items-center gap-2.5 p-2.5 rounded-lg border border-outline-variant hover:bg-surface-container-low/50 cursor-pointer">
        <input type="checkbox" checked class="rounded text-primary focus:ring-0">
        <div class="flex flex-col">
          <span class="font-medium">仅导出 Top 15 优质推荐节点</span>
          <span class="text-[10px] text-on-surface-variant">按当前算法加权评分由高到低裁切配置体积</span>
        </div>
      </label>
      <label class="flex items-center gap-2.5 p-2.5 rounded-lg border border-outline-variant hover:bg-surface-container-low/50 cursor-pointer">
        <input type="checkbox" checked class="rounded text-primary focus:ring-0">
        <div class="flex flex-col">
          <span class="font-medium">智能生成 AI / 流媒体专用策略组</span>
          <span class="text-[10px] text-on-surface-variant">生成 OpenAI、Claude、Netflix 等按地区分流</span>
        </div>
      </label>
    </div>
  </div>

  <!-- Dual Export Action Panels -->
  <div class="grid grid-cols-1 md:grid-cols-2 gap-4">
    <div class="bg-white p-4 squircle border border-outline-variant shadow-xs flex flex-col justify-between gap-3">
      <div class="flex flex-col gap-1">
        <div class="flex items-center gap-2">
          <span class="material-symbols-outlined text-primary text-[18px]">file_download</span>
          <span class="text-xs font-semibold text-on-surface">本地配置文件下载</span>
        </div>
        <span class="text-[11px] text-on-surface-variant">生成并下载独立轻量 YAML 配置文件到本机。</span>
        <div class="mt-2 p-2 rounded bg-surface-container-low/80 font-mono text-[10px] text-on-surface truncate">
          ~/Downloads/ipcheck-clash-lean-20261104.yaml
        </div>
      </div>
      <button class="w-full py-1.5 rounded bg-primary text-white text-xs font-medium hover:bg-primary/90 transition-colors shadow-xs">下载 YAML 配置文件</button>
    </div>

    <div class="bg-white p-4 squircle border border-outline-variant shadow-xs flex flex-col justify-between gap-3">
      <div class="flex flex-col gap-1">
        <div class="flex items-center gap-2">
          <span class="material-symbols-outlined text-emerald-600 text-[18px]">wifi_tethering</span>
          <span class="text-xs font-semibold text-on-surface">局域网轻量订阅托管服务</span>
        </div>
        <span class="text-[11px] text-on-surface-variant">在本地开启轻量 HTTP 托管服务，供手机或其他设备订阅。</span>
        <div class="mt-2 p-2 rounded bg-surface-container-low/80 font-mono text-[10px] text-on-surface truncate">
          http://192.168.1.100:19090/sub/lean-profile.yaml
        </div>
      </div>
      <div class="flex items-center gap-2">
        <button class="flex-1 py-1.5 rounded bg-surface-container-high hover:bg-surface-container-highest text-on-surface text-xs font-medium transition-colors">复制订阅链接</button>
        <button class="px-3 py-1.5 rounded bg-surface-container-high hover:bg-surface-container-highest text-on-surface text-xs font-medium transition-colors">显示二维码</button>
      </div>
    </div>
  </div>
</div>
'''

with open(f"{OUTPUT_DIR}/06_export.html", "w", encoding="utf-8") as f:
    f.write(render_window("配置导出", "export", export_content, export_right))

print("06_export.html created.")

# --- 5. Settings Page ---
settings_right = '''
<button class="flex items-center gap-1.5 px-3 py-1 rounded bg-primary text-white hover:bg-primary/90 text-xs font-medium shadow-xs">
  <span class="material-symbols-outlined text-[15px]">save</span>
  <span>保存配置</span>
</button>
'''

settings_content = '''
<div class="flex flex-col gap-4 max-w-5xl mx-auto">
  <!-- Settings 7 Tabs Sub-Segment -->
  <div class="flex items-center justify-between bg-white px-3 py-2 squircle border border-outline-variant shadow-xs overflow-x-auto">
    <div class="flex items-center gap-1 text-xs">
      <button class="px-3 py-1 rounded-md bg-surface-container-highest text-primary font-semibold shadow-xs">订阅源管理</button>
      <button class="px-3 py-1 rounded-md text-on-surface-variant hover:text-on-surface">定时体检</button>
      <button class="px-3 py-1 rounded-md text-on-surface-variant hover:text-on-surface">内核参数</button>
      <button class="px-3 py-1 rounded-md text-on-surface-variant hover:text-on-surface">检查端点</button>
      <button class="px-3 py-1 rounded-md text-on-surface-variant hover:text-on-surface">评分与推荐</button>
      <button class="px-3 py-1 rounded-md text-on-surface-variant hover:text-on-surface">缓存与存储</button>
      <button class="px-3 py-1 rounded-md text-on-surface-variant hover:text-on-surface">安全与关于</button>
    </div>
    <div class="flex items-center gap-1.5 text-[11px] text-on-surface-variant mono">
      <span class="w-1.5 h-1.5 rounded-full bg-emerald-500"></span>
      APScheduler v3.10.4 活跃
    </div>
  </div>

  <!-- Subscription Sources List -->
  <div class="bg-white rounded-xl border border-outline-variant shadow-xs overflow-hidden flex flex-col">
    <div class="px-4 py-3 border-b border-outline-variant flex items-center justify-between bg-surface-container-low/40">
      <div class="flex items-center gap-2">
        <span class="text-xs font-semibold text-on-surface">已配置订阅源 (共 2 个订阅)</span>
        <span class="text-[11px] text-on-surface-variant">汇总 62 个解析节点</span>
      </div>
      <div class="flex items-center gap-2">
        <button class="px-2.5 py-1 rounded bg-white border border-outline-variant text-xs text-on-surface hover:bg-surface-container shadow-xs">全部刷新</button>
        <button class="px-2.5 py-1 rounded bg-primary text-white text-xs hover:bg-primary/90 shadow-xs">+ 添加订阅</button>
      </div>
    </div>

    <div class="divide-y divide-outline-variant/60 text-xs">
      <div class="p-4 flex items-center justify-between hover:bg-surface-container-low/20 transition-colors">
        <div class="flex items-center gap-3">
          <div class="w-8 h-8 rounded-lg bg-blue-100 text-primary flex items-center justify-center font-bold text-xs">A</div>
          <div class="flex flex-col gap-0.5">
            <div class="flex items-center gap-2">
              <span class="font-semibold text-on-surface">主力机场订阅 (亚太专线)</span>
              <span class="px-1.5 py-0.2 rounded bg-emerald-50 text-emerald-700 text-[10px]">自动更新</span>
            </div>
            <span class="text-[11px] text-on-surface-variant mono">https://sub.airport-alpha.io/api/v1/client/subscribe?token=...</span>
            <span class="text-[10px] text-gray-400">解析出 38 个可用节点 · 上次成功刷新: 12 分钟前 · 流量剩余 420 GB</span>
          </div>
        </div>
        <div class="flex items-center gap-2">
          <button class="px-2 py-1 rounded border border-outline-variant text-[11px] text-on-surface hover:bg-surface-container">立即刷新</button>
          <button class="px-2 py-1 rounded border border-outline-variant text-[11px] text-on-surface hover:bg-surface-container">编辑</button>
          <button class="px-2 py-1 rounded border border-red-200 text-[11px] text-red-600 hover:bg-red-50">移除</button>
        </div>
      </div>

      <div class="p-4 flex items-center justify-between hover:bg-surface-container-low/20 transition-colors">
        <div class="flex items-center gap-3">
          <div class="w-8 h-8 rounded-lg bg-purple-100 text-purple-700 flex items-center justify-center font-bold text-xs">B</div>
          <div class="flex flex-col gap-0.5">
            <div class="flex items-center gap-2">
              <span class="font-semibold text-on-surface">备用直连专线订阅</span>
              <span class="px-1.5 py-0.2 rounded bg-gray-100 text-gray-700 text-[10px]">手动刷新</span>
            </div>
            <span class="text-[11px] text-on-surface-variant mono">https://cdn.backup-network.net/clash/config.yaml</span>
            <span class="text-[10px] text-gray-400">解析出 24 个可用节点 · 上次成功刷新: 2 小时前</span>
          </div>
        </div>
        <div class="flex items-center gap-2">
          <button class="px-2 py-1 rounded border border-outline-variant text-[11px] text-on-surface hover:bg-surface-container">立即刷新</button>
          <button class="px-2 py-1 rounded border border-outline-variant text-[11px] text-on-surface hover:bg-surface-container">编辑</button>
          <button class="px-2 py-1 rounded border border-red-200 text-[11px] text-red-600 hover:bg-red-50">移除</button>
        </div>
      </div>
    </div>
  </div>
</div>
'''

with open(f"{OUTPUT_DIR}/07_settings.html", "w", encoding="utf-8") as f:
    f.write(render_window("设置", "settings", settings_content, settings_right))

print("07_settings.html created.")

# --- 6. Drawer Report Screen ---
drawer_report_content = f'''
<div class="relative h-full">
  {runs_content}

  <!-- Slide-out Drawer Overlay & Panel (480px) -->
  <div class="absolute inset-0 bg-black/15 backdrop-blur-[1px] flex justify-end z-40">
    <div class="w-[480px] h-full bg-white shadow-2xl border-l border-outline-variant flex flex-col justify-between">
      <!-- Drawer Header -->
      <div class="px-5 py-3 border-b border-outline-variant flex items-center justify-between bg-surface-container-low/40">
        <div class="flex items-center gap-2">
          <span class="text-sm font-bold text-on-surface">任务报告 #R-1042</span>
          <span class="px-2 py-0.5 rounded bg-emerald-50 text-emerald-700 text-[10px] font-semibold">执行完成</span>
        </div>
        <button class="w-6 h-6 rounded flex items-center justify-center text-on-surface-variant hover:bg-surface-container-high">✕</button>
      </div>

      <!-- Drawer Body -->
      <div class="flex-1 overflow-y-auto p-5 flex flex-col gap-4 text-xs">
        <!-- KPI summary row -->
        <div class="grid grid-cols-4 gap-2 p-3 rounded-lg bg-surface-container-low/60 border border-outline-variant">
          <div><span class="text-[10px] text-on-surface-variant">总检测</span><div class="font-bold text-base mono">62</div></div>
          <div><span class="text-[10px] text-emerald-600">正常通过</span><div class="font-bold text-base text-emerald-600 mono">56</div></div>
          <div><span class="text-[10px] text-amber-600">异常受限</span><div class="font-bold text-base text-amber-600 mono">3</div></div>
          <div><span class="text-[10px] text-gray-400">跳过/离线</span><div class="font-bold text-base text-gray-500 mono">3</div></div>
        </div>

        <span class="font-semibold text-on-surface text-xs">异常诊断节点归因</span>
        <div class="flex flex-col gap-2">
          <div class="p-2.5 rounded-lg border border-red-200 bg-red-50/50 flex flex-col gap-1">
            <div class="flex justify-between items-center">
              <span class="font-medium text-red-900">美国 02 备用直连</span>
              <span class="text-[10px] text-red-600 mono font-bold">403 Forbidden</span>
            </div>
            <span class="text-[11px] text-red-700">Anthropic Claude 地理位置受限封锁，Cloudflare 风控标记。</span>
          </div>
          <div class="p-2.5 rounded-lg border border-amber-200 bg-amber-50/50 flex flex-col gap-1">
            <div class="flex justify-between items-center">
              <span class="font-medium text-amber-900">德国 01 普通节点</span>
              <span class="text-[10px] text-amber-600 mono font-bold">Timeout 10000ms</span>
            </div>
            <span class="text-[11px] text-amber-700">TCP 握手超时，远端链路发生拥塞中断。</span>
          </div>
        </div>

        <span class="font-semibold text-on-surface text-xs">拨测内核审计日志</span>
        <div class="p-3 rounded-lg bg-gray-900 text-gray-200 font-mono text-[10px] flex flex-col gap-1 h-44 overflow-y-auto">
          <div class="text-gray-400">[08:00:01] Task #R-1042 worker pool spawned (concurrency=8)</div>
          <div>[08:00:03] Node 'JP-01' HTTP RTT test OK (latency=62ms, status=204)</div>
          <div>[08:00:05] Node 'HK-04' OpenAI TLS handshake completed (tls=1.3, rtt=38ms)</div>
          <div class="text-amber-400">[08:00:12] Node 'US-02' Claude strict endpoint returned HTTP 403</div>
          <div class="text-red-400">[08:00:18] Node 'DE-01' dial tcp 185.22.14.8:443 i/o timeout</div>
          <div class="text-emerald-400">[08:02:48] Task completed in 168.4s. 56 passed, 3 failed, 3 skipped.</div>
        </div>
      </div>

      <!-- Drawer Footer -->
      <div class="p-4 border-t border-outline-variant bg-surface-container-low/30 flex justify-between">
        <button class="px-3 py-1.5 rounded border border-outline-variant text-xs text-on-surface hover:bg-surface-container">导出日志报告</button>
        <button class="px-3 py-1.5 rounded bg-primary text-white text-xs font-medium hover:bg-primary/90">重新测算这 3 个异常节点</button>
      </div>
    </div>
  </div>
</div>
'''

with open(f"{OUTPUT_DIR}/08_drawer_report.html", "w", encoding="utf-8") as f:
    f.write(render_window("检查报告详情", "runs", drawer_report_content, runs_right))

# --- 7. Modal Sheet: Import Subscription ---
sheet_import_content = '''
<div class="relative h-full flex items-center justify-center">
  <!-- Modal Backdrop -->
  <div class="absolute inset-0 bg-black/25 backdrop-blur-[2px] z-40 flex items-center justify-center p-4">
    <div class="w-[560px] bg-white rounded-2xl shadow-2xl border border-outline-variant/80 overflow-hidden flex flex-col z-50">
      <!-- Sheet Header -->
      <div class="px-6 py-4 border-b border-outline-variant flex items-center justify-between bg-surface-container-low/30">
        <span class="text-sm font-bold text-on-surface">导入节点订阅</span>
        <button class="w-6 h-6 rounded flex items-center justify-center text-on-surface-variant hover:bg-surface-container">✕</button>
      </div>

      <!-- Sheet Tabs Segment -->
      <div class="px-6 pt-4">
        <div class="flex items-center bg-surface-container-high/60 p-0.5 rounded-lg border border-outline-variant text-xs font-medium">
          <button class="flex-1 py-1 rounded bg-white text-on-surface shadow-xs font-semibold">订阅链接 URL</button>
          <button class="flex-1 py-1 text-on-surface-variant hover:text-on-surface">本地 YAML 文件</button>
          <button class="flex-1 py-1 text-on-surface-variant hover:text-on-surface">剪贴板文本导入</button>
        </div>
      </div>

      <!-- Sheet Form Body -->
      <div class="p-6 flex flex-col gap-4 text-xs">
        <div class="flex flex-col gap-1.5">
          <label class="font-medium text-on-surface">订阅分组名称</label>
          <input type="text" value="主力亚太直连专线" class="px-3 py-2 rounded-lg border border-outline-variant text-xs focus:ring-1 focus:ring-primary focus:outline-none">
        </div>

        <div class="flex flex-col gap-1.5">
          <label class="font-medium text-on-surface">订阅链接地址 (URL)</label>
          <input type="text" value="https://sub.airport-direct.net/api/v1/client/subscribe?token=7f9a8b1c3d" class="px-3 py-2 rounded-lg border border-outline-variant text-xs font-mono focus:ring-1 focus:ring-primary focus:outline-none">
          <span class="text-[10px] text-on-surface-variant">支持 Clash, Surge, V2Ray 及 Base64 格式订阅源</span>
        </div>

        <div class="flex items-center justify-between pt-2">
          <label class="flex items-center gap-2 cursor-pointer">
            <input type="checkbox" checked class="rounded text-primary focus:ring-0">
            <span class="font-medium text-on-surface">自动开启周期同步 (每日更新)</span>
          </label>
          <label class="flex items-center gap-2 cursor-pointer">
            <input type="checkbox" checked class="rounded text-primary focus:ring-0">
            <span class="font-medium text-on-surface">导入完成后立即执行首次连通体检</span>
          </label>
        </div>
      </div>

      <!-- Sheet Footer Actions -->
      <div class="px-6 py-4 border-t border-outline-variant bg-surface-container-low/30 flex justify-end gap-2.5">
        <button class="px-4 py-1.5 rounded-lg border border-outline-variant text-xs font-medium text-on-surface hover:bg-surface-container">取消</button>
        <button class="px-4 py-1.5 rounded-lg bg-primary text-white text-xs font-medium hover:bg-primary/90 shadow-xs">解析并导入订阅</button>
      </div>
    </div>
  </div>
</div>
'''

with open(f"{OUTPUT_DIR}/10_sheet_import.html", "w", encoding="utf-8") as f:
    f.write(render_window("订阅导入", "nodes", sheet_import_content))

print("08_drawer_report.html and 10_sheet_import.html created.")
