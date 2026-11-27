import json
import re
from pathlib import Path

# Paths
ROOT = Path("06-设计交付/stitch")
ROOT.mkdir(parents=True, exist_ok=True)

# 1. Parse UI prompt table
with open("UI出图提示词-IPCheck Desktop.md", "r", encoding="utf-8") as f:
    text = f.read()

rows = re.findall(r'\|\s*(\d+)\s*\|\s*([^|]+)\s*\|\s*([^|]+)\s*\|\s*([^|]+)\s*\|\s*([^|]+)\s*\|', text)
table_data = {}
for r in rows:
    seq = int(r[0].strip())
    unit_str = r[1].strip()
    pid = r[2].strip()
    state = r[3].strip()
    table_data[seq] = {
        "seq": seq,
        "unit_raw": unit_str,
        "prompt_id": pid,
        "state_coverage": state
    }

# 2. Parse unit_index.tsv
units = []
with open(".workbuddy/scripts/unit_index.tsv", "r", encoding="utf-8") as f:
    for line in f:
        line = line.strip()
        if not line:
            continue
        parts = line.split("\t")
        if len(parts) >= 4:
            seq = int(parts[0])
            sec = parts[1].strip()
            title = parts[2].strip()
            shot = parts[3].strip()
            t_info = table_data.get(seq, {})
            units.append({
                "seq": seq,
                "section": sec,
                "title": title,
                "shot": shot,
                "prompt_id": t_info.get("prompt_id", f"P-{seq:02d}-{title}"),
                "state_coverage": t_info.get("state_coverage", "默认态")
            })

print(f"Loaded {len(units)} units")

# Define categorized information and design directives for all 93 items
def get_unit_details(u):
    seq = u["seq"]
    title = u["title"]
    sec = u["section"]
    state = u["state_coverage"]
    shot = u["shot"]

    # Determine surface category
    if "弹窗" in title or "菜单" in title or "抽屉" in title or "确认" in title or "全屏预览" in title:
        if "抽屉" in title:
            surface_type = "抽屉 (Drawer / Inspector)"
        elif "菜单" in title:
            surface_type = "浮层 (Context Menu)"
        elif "全屏预览" in title:
            surface_type = "模态层 (Full-Screen Modal Viewer)"
        else:
            surface_type = "模态弹窗 (Modal Sheet / Dialog)"
    elif "首检引导" in title and "入口条" not in title and "样张" not in title:
        surface_type = "全屏遮罩向导 (Full-Window Modal Sheet)"
    elif "样张" in title:
        surface_type = "设计基线样张 (Design Specimen Surface)"
    elif "Tab" in state or "快速导出" in title or "导出服务" in title or "导出历史" in title or "设置-" in title or "模板与输出" in title or "节点选择" in title or "配置预览" in title or "控制区" in title or "客户端接入" in title or "拉取记录" in title:
        surface_type = "页面内嵌 Tab / 分区 (Tab View / Segmented Panel)"
    else:
        surface_type = "主工作台页面 (Level-1 / Level-2 Page)"

    # Layout & visual details based on PRD
    # 5.1.1 Overview & First-Run
    if sec.startswith("5.1.1"):
        if "概览" in title and "入口条" not in title:
            nav = "概览"
            layout = """- 统一顶部栏（52px，毛玻璃半透明）：窗口标题「概览 · 节点与服务实时体检大盘」，右侧放置外观分段控件（浅色/深色/自动）与内核状态胶囊「● 引擎空闲 / mihomo 127.0.0.1:19090」。
- 顶部可选常驻条：首检引导未完成入口条「首检引导未完成 步骤 2 / 3」（带「继续校准」「不再提示」操作）。
- 第一行 4 列 KPI 关键指标卡（Inset Grouped 容器，10px 圆角）：
  1. 「节点总数」：主数值「48」，单位「个节点」，脚注三态拆分色点「可用 39 · 异常 5 · 已跳过 4」，点击下钻到节点管理。
  2. 「AI 全可用节点」：主数值「19」，单位「个」，右侧角标「39% 占比」，点击带筛选下钻到节点管理。
  3. 「平均 Google 延迟」：主数值「134」，单位「ms」，脚注「较上次 -8ms · P95 248ms」，点击下钻到趋势分析。
  4. 「优质推荐节点」：主数值「14」，单位「个达标」，脚注「延迟 < 150 ms 且无封锁」，点击下钻到节点推荐。
- 第二行双图表分栏（7:5 比例）：
  - 左卡：「近 7 天平均延迟趋势 (ms)」平滑折线图，带区域渐变填充与今日高亮端点。
  - 右卡：「地区可用节点分布」水平条形图（中国香港 12、日本 11、新加坡 9、美国 8、中国台湾 5、英国 3）。
- 第三行 4 列「AI 与流媒体可用矩阵」卡片：
  - Google 全球（92% 可用率，平均 118ms · 稳定）、ChatGPT / Web（74% 可用率，平均 162ms · 受限 6）、Anthropic Claude（61% 可用率，平均 179ms · 受限 9）、Google Gemini（64% 可用率，平均 171ms · 受限 8）。
- 第四行双卡底部排列（5:7 比例）：
  - 左卡：「推荐节点 Top 3」列表（金银铜名次徽章 + 节点名 + 出口 IP/协议 + 综合分与延迟 +「查看全部」）。
  - 右卡：「最近检查运行记录」NSTableView（任务 #R-1042、手动触发、48节点、39/45通过、1m42s耗时、查看报告动作）。
- 右下角常驻悬浮胶囊按钮「＋ 新建检查」（遵循 88px 底部避让契约）。"""
            comp = """- 按钮：顶栏次按钮，卡内行级操作次按钮，右下角全局 Apple Blue 胶囊 FAB。
- 表格：34px 紧凑行高，斑马纹微弱交替，SF Mono 等宽数字排版。
- 图表：ECharts / Apple 风格高质感图表，role='img'，形状编码与墨值 AA 对比度。"""
            state_desc = "默认大盘就绪态，各项指标数据完整呈现，AI 矩阵卡高亮显示，折线图与条形图渲染完成。"

        elif "首检引导" in title and "入口条" not in title:
            nav = "概览"
            layout = """- 全窗毛玻璃背景遮罩（backdrop-filter blur 24px，暗色遮罩 40% 不透明度），底层主窗口完全置灰 (inert)。
- 居中 macOS 模态向导卡片（宽 680px，圆角 14px，柔和多层阴影）：
  - 头部：主标题「首次体检引导」+ 步骤指示「第 N / 3 步」+ 右上「跳过引导 (Esc)」次按钮。
  - 顶部 NSSegmentedControl 分段步骤条：[1. 导入订阅] → [2. 发起检查] → [3. 查看推荐]。
  - 卡片主体：依据当前步骤（导入 / 发起 / 推荐）展示对应的表单与进度视图。"""
            comp = """- 输入框：#FFFFFF / #1C1C1E 填充底，1px #8C8C8C 弱描边（3.36:1 对比度），聚焦展示 3px 系统焦点环。
- 步骤指示：清晰激活的高亮胶囊与对勾完成标记。
- 引导提示：简洁冷静的文案说明，明确声明本机处理不泄露密码。"""
            if "第1步-导入失败" in title:
                state_desc = "第一步异常态：订阅链接请求超时或返回非 200，就地报错红底提示条并提供「重试」与「改用本地文件」两条出路。"
            elif "第1步" in title:
                state_desc = "第一步默认态：大号链接输入框「粘贴订阅链接 (https://...)」+「开始导入」主按钮 + 备选「选本地 YAML」「粘贴节点内容」。"
            elif "第2步-检查中" in title:
                state_desc = "第二步进行态：卡内无缝切换为进度视图，显示当前测点、第 N / 共 M 个节点、进度条与「中止检查」按钮。"
            elif "第2步-内核不可用" in title:
                state_desc = "第二步降级态：检测到随包代理内核未通过校验，开始检查按钮禁用，显示警告提示与「去运行参数修复」出口。"
            elif "第2步" in title:
                state_desc = "第二步默认态：范围单选组（全部节点/按订阅/按地区）、检查项复选组（AI/流媒体/纯净度/测速不勾）、3 档代价预估与「开始检查」主按钮。"
            elif "第3步-0候选" in title:
                state_desc = "第三步空态：当前门槛下筛出 0 候选，显示空态卡片「当前门槛下没有可用节点」与主按钮「放宽门槛再看」。"
            else:
                state_desc = "第三步默认态：报出通过门槛总数，展示综合分前 3 推荐节点（名次、名称、出口 IP、Google 延迟、纯净分、综合分）与「看全部推荐」主按钮。"

        else: # 首检引导入口条
            nav = "概览"
            layout = """- 位于概览内容区最顶部，横向通栏 Inset 状态条（高 46px，圆角 8px，浅蓝柔和背景 rgba(0,122,255,0.08)）：
  - 左侧：信息图标 + 状态文字「首检引导未完成 步骤 2 / 3」+ 辅助说明文案。
  - 右侧：主操作按钮「继续校准」+ 次操作文字按钮「不再提示」+ 恢复路径提示。"""
            comp = "状态条样式：柔和边框，无刺眼报警色，按钮紧凑高度 28px。"
            state_desc = "引导未完成常驻入口态，展示当前停留在第 2 步的提示与直达恢复操作。"

    # 5.1.2 Node Management
    elif sec.startswith("5.1.2"):
        nav = "节点管理"
        if "节点管理" in title:
            layout = """- 顶部统一工具栏（52px）：标题「节点管理 · 分组总账」，右侧放置「订阅管理」「导入订阅」「检查所选 (N)」动作按钮。
- 顶部综合筛选区（42px）：
  - 搜索框（宽 260px，占位「搜索节点、IP 或域名」）。
  - 地区筛选下拉（全部地区 / 各地区 / 🏠 本地）。
  - 协议筛选下拉（全部协议 / SS / VMess / Trojan / Hysteria2）。
  - AI 状态筛选下拉（全部 / AI 全可用 / ChatGPT / Claude / Gemini / 含区域受限）。
  - 右侧过滤计数「共 48 个节点 · 2 个订阅」。
- 节点列表区（macOS Inset Grouped 表格）：
  - 订阅分组折叠栏（色点 + 订阅名 + 节点数标签 + 脱敏地址 + 更新时间 +「拉取」「检查本组」操作）。
  - 节点 NSTableView（34px 行高）：复选框、节点名与接入点（带国旗 emoji）、协议标签、出口 IP（橙色「漂移」角标）、Google 延迟、AI 三项徽标（GPT/CLD/GEM）、纯净分微型进度条、下载速度、三态映射状态标签、行尾「详情 ›」按钮。
- 底部批量操作条：勾选行后从底部滑出，显示「已选择 N 个节点」与「批量检查」「取消选择」。"""
            comp = """- 表格行：悬停微亮，行内标签严格遵循 7 态三重编码（形状图标 + 中文文案 + WCAG AA 墨值）。
- 抽屉与菜单联动：点击行或详情打开侧滑抽屉，右键弹出上下文菜单。"""
            if "空态" in title:
                state_desc = "节点管理空态：尚未导入任何订阅，表格区域替换为首次空态卡「还没有导入订阅」与「导入订阅」按钮。"
            else:
                state_desc = "节点列表默认就绪态，分组展示全部订阅节点，AI 徽标点亮，出口 IP 标记正常。"

        elif "节点详情" in title:
            layout = """- 右侧滑出抽屉面板（宽 540px，独立层级，带毛玻璃背板与 1px 左边线）：
  - 抽屉顶部（56px）：旗帜 + 节点名 + 协议标签，右上角「重新检查」按钮与关闭「×」。
  - 节点摘要行（5 行键值）：出口 IP（含「· 已漂移」注记）、接入点（服务:端口）、地区、所属订阅、最近检查时间。
  - NSSegmentedControl 四项分段 Tab：[服务状态] | [纯净度] | [延迟趋势] | [原始节点]。
  - Tab 容器主内容区：依据选中的 Tab 呈现专项检查报告。"""
            comp = """- 仪表盘与图表：纯净分圆环仪表盘（0-100分 + 评级文案）、14 天延迟折线图。
- 键值行：对齐整齐的 macOS Inset 列表行，标签 12px 弱灰，数值 13px SF Mono 等宽。"""
            if "服务状态" in title:
                state_desc = "服务状态 Tab 激活：分组展示 AI 与基础服务（Google/ChatGPT/Claude/Gemini）、流媒体地区级判定（Netflix/Disney+/YouTube）、网络下行测速与协议端口。"
            elif "纯净度" in title:
                state_desc = "纯净度 Tab 激活：顶部 0-100 纯净分仪表盘 + 评级「极净 / 干净 / 一般 / 高风控」+ IP 类型标签 + 6 维评分扣分明细拆解 + ASN/运营方/NAT/DNSBL 画像信息。"
            elif "延迟趋势" in title:
                state_desc = "延迟趋势 Tab 激活：近 14 天 Google 延迟折线图，下方给出出口 IP 变更说明（漂移检测与纯净度重算注记）。"
            else:
                state_desc = "原始节点 Tab 激活：只读代码块展示节点原始定义摘要（类型、服务器、端口、redacted 脱敏密码占位、UDP 支持），无编辑与明文凭据导出。"

        elif "右键菜单" in title:
            layout = """- 悬浮在节点表格行之上的 macOS 原生上下文菜单（宽 180px，圆角 8px，毛玻璃模糊与阴影）：
  - 菜单项 1：「查看详情」
  - 菜单项 2：「重新检查此节点」
  - 分隔线（1px 水平灰色细线）
  - 菜单项 3：「复制出口 IP」
  - 菜单项 4：「复制节点名」
  - 菜单项 5：「复制订阅地址」"""
            comp = "macOS 原生菜单高光选中项，13px 苹方字体，快捷响应。"
            state_desc = "右键菜单浮层激活态，悬停在高亮行上方，展示 5 项快捷操作与分隔线。"

        else: # 订阅导入弹窗
            layout = """- 居中模态弹窗（宽 640px，圆角 12px）：
  - 弹窗头部：主标题「导入订阅」（新建模式）或「编辑订阅」，右侧关闭按钮。
  - 公共表单区：订阅名称输入框（必填，占位「例如：CatNet 主订阅」）、更新频率下拉单选（默认每天 02:00）、更新后自动检查开关（默认开启）。
  - 导入方式 NSSegmentedControl 分段切换（新建模式）：[订阅链接] | [本地 YAML] | [粘贴内容]。
  - 底部操作栏：次按钮「取消」，主按钮「开始导入」；底部附带本地存储不泄露与覆盖规则说明。"""
            comp = """- 表单控件：macOS 风格白底/深灰底控件，带 1px 细边框与清晰聚焦环。
- 报错提示：校验未通过或导入失败时在输入框下方弹出红底带图标提示条。"""
            if "本地YAML" in title:
                state_desc = "本地 YAML Tab 激活：文件拖拽选择虚线区，支持 .yaml/.yml 文件，自动提取文件名填入订阅名称。"
            elif "粘贴内容" in title:
                state_desc = "粘贴内容 Tab 激活：多行 YAML 代码编辑器文本域，带占位示例与 proxies 校验说明。"
            else:
                state_desc = "订阅链接 Tab 激活：大号订阅 URL 输入框（带脱敏存储说明），开始导入按钮处于待命态。"

    # 5.1.3 Check Runs & Report
    elif sec.startswith("5.1.3"):
        nav = "检查任务"
        if "新建检查弹窗" in title:
            layout = """- 居中模态弹窗（宽 600px，圆角 12px）：
  - 头部：标题「新建检查任务」，右上关闭按钮。
  - 第一段 检查范围单选组：[全部节点] / [按订阅] / [按地区] / [手动选择]（默认全部节点；按条件联动展开下拉与多选框）。
  - 第二段 检查项复选组：[✓ AI 服务] / [✓ 流媒体] / [✓ 纯净度] / [☐ 测速]（默认前三项勾选，测速不勾）。
  - 测速展开区（勾选测速时）：流量代价警告条（「测速将额外产生约 X GB 流量...」）+ 单节点下载量下拉（10MB / 25MB / 50MB）。
  - 第三段 运行模式单选组：[增量（复用画像缓存）] / [全量刷新] / [离线重算]。
  - 底部操作栏：次按钮「取消」，大号主按钮「开始检查」；降级只读态下提示内核不可用并禁用。"""
            comp = "表单项行间距 16px，分组清晰，预估与警示信息突出。"
            state_desc = "新建检查弹窗默认态，选项就绪，代价预估随选项动态重算。"

        elif "单次检查报告" in title:
            layout = """- 单次检查报告二级下钻页面：
  - 顶栏：左侧返回按钮「‹ 返回任务列表」+ 主标题「检查报告 #R-1042」，右侧展示时间、耗时、范围、检查项摘要标签。
  - 第一行 6 张 KPI 指标卡：
    1. 可达率（百分比 + 状态色 + 计划/实际完成说明）
    2. 未通过节点数（计数 + 脚注已跳过数）
    3. AI 三项全可用数（计数 + 占比）
    4. 平均 Google 延迟（ms + P95 分位）
    5. 平均纯净分（分值 + 干净率）
    6. 平均下行速度（Mbps + 达标率 / 本次未测速提示）。
  - 第二行 服务与流媒体可用率卡片（Google/ChatGPT/Claude/Gemini/Netflix/Disney+/YouTube）。
  - 第三行 延迟分布柱状图与纯净度分档柱状图（保留坐标轴与分档图例）。
  - 第四行 地区可用率排行与「对比上次」同范围四格差值变化卡。
  - 第五行 未通过节点原因归组清单与节点明细表。"""
            comp = """- 节点明细表：顶部结果分段控件 [全部 N] | [通过 N] | [未通过 N] | [已跳过 N] + 关键词搜索框 + 分页器。
- 失败原因列：逐条指明明确人话原因（Google 连接超时 / TLS 证书链异常 / 429 限流 / DNS 超时）。"""
            if "节点明细" in title:
                state_desc = "报告明细滚动到底部节点明细表：展开展示逐节点出口 IP、延迟、AI 徽标、纯净分、速度与明确失败原因。"
            else:
                state_desc = "报告总览态：顶部 KPI 卡、服务矩阵、图表与对比卡全景展开呈现。"

        else: # 检查任务运行中 / 空闲
            layout = """- 顶部统一工具栏（52px）：标题「检查任务 · 运行队列与历史」，右侧引擎状态胶囊与外观切换器。
- 主内容区（上下结构）：
  - 上方卡片（条件切换）：
    - 运行中：「当前任务」卡（状态点「● 正在检查」、范围与检查项说明、大号进度百分比 64%、进度条、第 31/48 个节点、正在测节点「🇭🇰 香港 IEPL 03」、预计剩余 42 秒、滚动日志流水区、危险按钮「中止检查」）。
    - 空闲态：「引擎空闲」卡（标题「● 引擎空闲」、上次检查摘要、链接「查看报告」、主按钮「开始检查」）。
  - 下方卡片：「运行历史」NSTableView（任务编号、时间、触发方式、范围、检查项、通过率、耗时、行尾「查看报告」）。
- 右下角常驻悬浮「＋ 新建检查」胶囊按钮。"""
            comp = "进度条平滑动画，滚动日志等宽字体排版，空闲态沉稳收敛。"
            if "运行中" in title:
                state_desc = "检查任务进行态：当前任务卡展开，实时刷新当前测点与日志流水，顶栏引擎状态同步百分比。"
            else:
                state_desc = "检查任务空闲态：当前无运行任务，展示上次检查摘要与快速重新发起入口，历史表格记录丰富。"

    # 5.1.4 Trends Analysis
    elif sec.startswith("5.1.4"):
        nav = "趋势分析"
        layout = """- 顶部统一工具栏（52px）：标题「趋势分析 · 长期稳定性对比」，右侧时间范围 NSSegmentedControl 分段控件 [7 天] | [14 天] | [30 天]。
- 对比控制条（42px Inset 卡片）：多选下拉选择器「对比节点（最多 4 个）」，已选节点胶囊标签（带颜色与形状编码标识，超出 4 个截断提示）。
- 2×2 四图表栅格矩阵：
  1. 「Google 延迟趋势 (ms)」多线折线图（每节点一条曲线，形状端点标记，末端短名）。
  2. 「纯净分趋势」多线折线图（含当前评分门槛虚线参考标尺「门槛 70 分」）。
  3. 「下载速度对比 (Mbps)」横向柱状图（对比各节点均速，未测速标注灰色「未测速」）。
  4. 「可用性热力图」节点 × 日期矩阵（四档图例：不可用红 / 部分可用黄 / 可用绿 / 未检查灰边）。"""
        comp = "图表采用一致调色板，网格线使用 --c-chart-grid，支持多节点颜色互斥与图例联动悬停。"
        if "未选节点" in title:
            state_desc = "未选节点空态：对比选择器为空，图表区替换为空态说明「还没有选择节点」与「选择节点」出口，保留基础坐标轴外框。"
        else:
            state_desc = "趋势分析就绪态：已选择 3 个对比节点，四张图表完整呈现多日稳定性曲线与热力图格点。"

    # 5.1.5 Node Recommendations
    elif sec.startswith("5.1.5"):
        nav = "节点推荐"
        if "抽屉" in title:
            layout = """- 右侧滑出抽屉（宽 640px）：
  - 头部：主标题「导出精简配置」，右上角「复制」「下载」按钮。
  - 凭据安全警示栏：「配置含代理凭据，请妥善保管，勿上传到公开位置。」
  - 凭据保护开关行：「使用占位符代替真实密码」开关（默认开启）。
  - 配置预览代码块：macOS 代码编辑器形态（JetBrains/SF Mono 等宽字，行号），实时呈现该节点的完整精简 YAML。
  - 底部文件名提示「ipcheck-20261102-1830.yaml」。"""
            comp = "代码块深色/浅色高亮，占位凭据高亮标注，操作反馈清晰。"
            state_desc = "导出精简配置抽屉默认态：占位符保护开启，代码块完整预览，下载按钮就绪。"
        else:
            layout = """- 顶部统一工具栏（52px）：标题「节点推荐 · 门槛筛选与综合兑现」，右侧「调整门槛」按钮直接跳设置。
- 门槛说明条（Inset 细条）：文案「当前门槛：AI 可用 ≥ 2/3 · Google 延迟 ≤ 300 ms · 纯净分 ≥ 70 · 速度 ≥ 2 Mbps · 速度未测时权重按比例回填」。
- 「推荐 Top 3」并排三张精选卡片（Inset Grouped 卡，圆角 10px）：
  - 金银铜名次徽章 + 节点名（带国旗）+ 出口 IP · ASN。
  - 综合分大号排版（如 94 分）+ 4 维评分拆解进度条（AI 可用性 40 + 延迟表现 25 + 纯净度 25 + 下载速度 10）。
  - 四指标标签行（延迟、纯净分、AI 全通、速度）+ 次按钮「导出此节点配置」。
- 「全部候选节点」NSTableView：
  - 凡通过门槛的节点全部入选（不按地区去重），列为排名、节点（名/IP/ASN）、AI 徽标、延迟、纯净分、速度、综合分、行尾次按钮「导出」。"""
            comp = "主按钮严格收敛：整屏仅保留 1 个全局新建检查 FAB，卡内导出全部降级为 default 次按钮。"
            state_desc = "节点推荐默认就绪态：Top 3 卡片与全部候选表格数据充盈，拆解进度条清晰。"

    # 5.1.6 Configuration Export
    elif sec.startswith("5.1.6"):
        nav = "配置导出"
        if "快速导出" in title or sec.startswith("5.1.6（1）"):
            layout = """- 位于「配置导出」一级页面下激活的「快速导出」Tab：
- 上下三块式结构：
  1. 模板与输出区（Inset 卡）：
     - 模板单选组（精简配置 / 仅代理节点 / 完整配置，各带清晰定位说明）。
     - 凭据保护开关「使用占位符代替真实密码」（默认开启）。
     - mixed-port 提示与端口占用检测（默认 7890，冲突给改用 17890 出口）。
  2. 节点选择区（双栏穿梭布局）：
     - 左栏候选面板：按订阅/地区/协议分段切换、搜索框、筛选下拉、4 个快选预设按钮（全部通过门槛/AI全可用/延迟≤150ms/纯净分≥75，带计数）、分组勾选列表。
     - 右栏已选面板：「按综合分排序」开关、已选列表（显示序号、名称、延迟、综合分与单个「×」移除）、清空已选按钮。
  3. 配置预览区（卡片底部）：
     - 头部标签：文件名预览、模板标签、节点数标签、语法校验状态徽章（校验通过 · HH:mm:ss）。
     - 动作组：「校验」小按钮、「复制」小按钮、「下载」主按钮。
     - 配置预览代码块：实时同步草稿与选项的 YAML 结构。"""
            comp = "穿梭栏支持大批量选择与一键全选，代码块带语法着色与状态同步。"
            if "模板与输出" in title:
                state_desc = "聚焦模板与输出区：展示模板类型切换、凭据占位保护开关与端口安全说明。"
            elif "节点选择" in title:
                state_desc = "聚焦节点选择穿梭区：左栏候选分组勾选，右栏已选按综合分排序排布。"
            elif "配置预览" in title:
                state_desc = "聚焦配置预览区：校验状态徽标绿色通过，代码块展示生成配置，下载按钮就绪。"
            else:
                state_desc = "快速导出 Tab 完整视图：模板、双栏选择与配置预览三大模块同屏协同。"

        elif "导出服务" in title or sec.startswith("5.1.6（2）"):
            layout = """- 位于「配置导出」一级页面下激活的「导出服务」Tab：
- 三大功能板块：
  1. 分发服务控制区（Inset 卡片）：
     - 服务状态徽标「● 运行中 · 127.0.0.1:18080」与「停止服务 / 启动服务」按钮。
     - 订阅地址只读输入框 +「复制」按钮。
     - 分发令牌展示 +「重置」按钮（带二次确认）。
     - 监听端口（运行中只读，停止可编辑，范围 1024-65535）。
     - 局域网访问状态标签 + 快捷跳转「前往设置·安全」。
     - 右侧「扫码接入」二维码与移动端接入安全说明。
  2. 客户端接入指引区：
     - 分段选择（Clash Verge / Stash / Shadowrocket）。
     - 左侧分步配置说明，右侧动态联动当前订阅地址的代码示例。
  3. 拉取记录表（NSTableView）：
     - 区头标明「仅保留最近 30 天」，表格列为时间、客户端、来源 IP、模板、状态结果标签。"""
            comp = "服务启停状态动效明确，二维码清晰，拉取记录自动滚动更新。"
            if "控制区" in title:
                state_desc = "聚焦服务控制区：展示运行状态徽标、带令牌订阅 URL、端口配置与扫码接入二维码。"
            elif "客户端接入" in title:
                state_desc = "聚焦客户端指引区：切换至客户端配置教程，分段步骤与联动配置代码块完整。"
            elif "拉取记录" in title:
                state_desc = "聚焦拉取记录表：展示保留最近 30 天的客户端拉取请求流水、来源 IP 与状态标签。"
            else:
                state_desc = "导出服务 Tab 完整视图：服务控制、接入指引与拉取日志三区协同呈现。"

        elif "导出记录详情抽屉" in title:
            layout = """- 右侧滑出抽屉（宽 560px）：
  - 标题「导出记录 #EXP-1038」，右上「复制」「下载」按钮。
  - 双列描述列表：导出时间、使用模板、导出节点数、凭据口径（占位/真实）、文件名、校验结论。
  - 按该历史记录完全重建的配置预览代码块。"""
            comp = "只读历史快照展示，提供安全重生成与原样下载。"
            state_desc = "历史记录抽屉展开态：完整呈现历史配置快照与下载动作。"

        else: # 导出历史 Tab
            layout = """- 位于「配置导出」一级页面下激活的「导出历史」Tab：
- 导出历史记录表（NSTableView）：
  - 区头说明「导出历史 · 共 12 条 · 记录本机生成过校验通过的配置」。
  - 表格列：记录编号、时间戳、模板类型标签、节点数、凭据口径标签、校验通过状态、行内动作（「查看」打开抽屉 /「重新生成」）。"""
            comp = "表格行紧凑清晰，历史状态可追溯。"
            state_desc = "导出历史 Tab 激活态：展示历次生成并校验通过的配置流水列表。"

    # 5.1.7 Settings
    elif sec.startswith("5.1.7"):
        nav = "设置"
        if "新建定时任务弹窗" in title:
            layout = """- 居中模态弹窗（宽 560px，圆角 12px）：
  - 标题「新建定时任务」，右上关闭按钮。
  - 任务名称输入框（必填，默认「每日体检」）。
  - 执行频率下拉单选 + 自定义 Cron 五段式输入（预设：每天 09:00 / 每 6 小时 / 每周一 10:00）。
  - 检查项复选组：[✓ AI 服务] / [☐ 流媒体] / [✓ 纯净度] / [☐ 测速]。
  - 检查范围下拉单选：[全部节点] / [仅 AI 可用节点]。
  - 底部操作栏：次按钮「取消」，主按钮「创建」。"""
            comp = "Cron 校验提示清晰，表单控件贴合 macOS Aqua。"
            state_desc = "新建定时任务弹窗默认态：各表单项就绪，Cron 预设已选。"

        elif "定时任务右键菜单" in title:
            layout = """- 悬浮在定时任务行上的上下文菜单：
  - 菜单项 1：「立即执行」
  - 菜单项 2：「编辑任务」
  - 分隔线（1px 水平细线）
  - 菜单项 3：「删除任务」（红色危险项）。"""
            comp = "危险动作以红字区分，支持 Esc 键快速关闭。"
            state_desc = "定时任务操作菜单激活态：悬浮展示 3 项操作。"

        else:
            layout = """- 顶部统一工具栏（52px）：标题「设置 · 系统参数与调度维护」，右侧调度器状态徽标「守护循环活跃」。
- 顶部 7 项 NSSegmentedControl / macOS Inset Tab 栏：
  [订阅管理] | [定时任务] | [运行参数] | [检查端点] | [评分与推荐] | [缓存与数据] | [安全]
- Tab 下方主内容区（根据当前 Tab 激活展示对应表单/子页面）。"""
            comp = "表单统一采用 macOS Inset 容器，保存按钮置于卡片底部，反馈明确。"
            if "订阅管理" in title:
                state_desc = "订阅管理 Tab 激活：顶部 4 张订阅规模卡 +「更新任务」「新增订阅」按钮 + 订阅管理表格/卡片列表（脱敏地址、Cron频率、启停开关、更新/编辑/删除）。"
            elif "定时任务" in title:
                state_desc = "定时任务 Tab 激活：两队列切换（健康巡检队列 / 订阅更新队列）+「新建定时检查」主按钮 + 队列任务列表 + 互斥与休眠合并说明卡。"
            elif "运行参数" in title:
                state_desc = "运行参数 Tab 激活：两列配置表单（mihomo 路径、测试端口 17890、端口池起始 20001、并发数 12、超时时间）+「保存」按钮。"
            elif "检查端点" in title:
                state_desc = "检查端点 Tab 激活：端点配置表格（Google/ChatGPT/Claude/Gemini/测速自定义 URL 与判据说明）+「保存」「恢复默认」按钮。"
            elif "评分与推荐" in title:
                state_desc = "评分与推荐 Tab 激活：4 项推荐门槛输入 + 4 项综合分权重输入（AI 40/延迟 25/纯净 25/速度 10，带合计 100 实时校验）+「保存」按钮。"
            elif "缓存与数据" in title:
                state_desc = "缓存与数据 Tab 激活：4 张数据规模卡 + 画像缓存有效期 + 首检引导状态管理（重新打开引导/不再提示）+ 清理缓存与备份按钮。"
            elif "安全" in title:
                state_desc = "安全 Tab 激活：本地监听地址、局域网访问开关（带二次确认说明）、访问令牌修改与导出凭据保护提示。"
            else:
                state_desc = "设置首页默认态（订阅管理 Tab 首屏）。"

    # 5.3.1 Shell Surfaces
    elif sec.startswith("5.3.1"):
        nav = "原型演示"
        if "全屏预览" in title:
            layout = """- 全屏模态查看器层（覆盖整个设计视口，深色半透明遮罩）：
  - 顶部栏：标题「全屏预览 · 壳层结构」，右上角初始聚焦关闭按钮「关闭 (Esc)」。
  - 居中展示高分辨率放大的壳层样张窗口画布，支持无损细节缩放。"""
            comp = "焦点严格圈定在层内，支持键盘 Tab 循环与 Esc 退出。"
            state_desc = "全屏预览模态放大态：大图居中查看壳层细节。"

        elif "启动" in title or "被系统拦住" in title or "卡住" in title or "失败" in title:
            layout = """- macOS 启动窗口外壳（红黄绿三色圆点，标题「IPCheck 体检台 — 启动」）：
  - 居中卡片展示产品名「IPCheck 体检台」+ 启动推进列表：
    1. 本地环境就绪
    2. 代理内核就绪
    3. 面板就绪
  - 依据具体场景展示三段推進的进行态、成功对勾、失败红叉与说明文案。"""
            comp = "启动各阶段图标与进度清晰，读屏支持活动区状态播报。"
            if "正常启动" in title:
                state_desc = "正常启动样张：三段推进顺利完成，显示「启动完成」。"
            elif "被系统拦住" in title:
                state_desc = "系统拦截样张：上层示意 macOS Gatekeeper 拦截弹窗，下层产品卡给出隐私与安全性放行指引。"
            elif "卡住超10秒" in title:
                state_desc = "卡住超 10 秒样张：第一段等待超 10 秒，弹出「仍在尝试，已等 N 秒」提示与「重试」按钮。"
            elif "第一段失败" in title:
                state_desc = "第一段失败样张：失败即停，第 1 段报红并提供查看原因，后续段保持等待。"
            elif "内核校验失败" in title:
                state_desc = "内核校验失败样张：第 1 段完成，第 2 段代理内核校验不通过报红，提供修复引导。"
            elif "错误卡-本地服务" in title:
                state_desc = "本地服务错误卡样张：四段式人话结构（标题「本地服务未能启动」/ 原因 / 下一步「重试」/ 辅助入口打开日志）。"
            else:
                state_desc = "内核校验错误卡样张：标题「代理内核校验未通过」，提供重新检查与「仍然浏览数据」降级入口。"

        elif "托盘" in title or "退出确认" in title:
            layout = """- macOS 顶部系统菜单栏切片 + 托盘弹出菜单：
  - 菜单栏图标：IPCheck 状态小图标，右侧显示引擎状态。
  - 托盘菜单：首行状态行，随后三组操作（体检台/新建检查、分发服务/最近报告、检查更新/偏好设置/退出）。"""
            comp = "系统级原生菜单排布，高光选中，快捷键标注。"
            if "托盘-空闲" in title:
                state_desc = "托盘空闲态：状态行显示「引擎空闲」，各项功能入口处于就绪状态。"
            elif "托盘-正在检查" in title:
                state_desc = "托盘运行态：状态行显示「正在检查 37% · 第 18/49 个节点」，顶栏图标同步动态更新。"
            else:
                state_desc = "退出确认警示对话框：运行中有任务时点击退出弹出二次确认，提供「取消」「保留在托盘」「退出并中止」三项按钮。"

        else: # 壳层界面样张主页
            layout = """- 演示分组下的壳层界面样张主页：
  - 顶部分组选择器：[启动与系统拦截组] | [启动失败错误卡组] | [菜单栏与托盘组]。
  - 主视口：对应壳层组件的标准画布展示，附带验收要点与全屏预览入口。"""
            comp = "标准样张展示框，带尺度标注与验收对照要点。"
            state_desc = "壳层样张主屏：全景呈现五大壳层结构分类与切换控件。"

    # 5.3.2 State Specimens
    else:
        nav = "原型演示"
        layout = """- 演示分组下的状态样张主页：
- 分区展示全站状态设计基线：
  1. 加载态分级区（1-3s 骨架、3-10s 进度、>10s 转错误）。
  2. 顶部提示条区（4 变体 + 更新提示条）。
  3. 整屏错误页区（本地服务、内核校验、磁盘写满、更新回退、接口限流 5 大类）。
  4. 空态壳区（首次、筛空、搜不到、未检查、0 候选、未选节点 6 大子型）。
  5. 首检引导面板区（10 种状态演进对照）。
  6. 分屏状态对照区（5 态 × 场景矩阵）。"""
        comp = "组件标准化基线，所有状态统一使用 7 态三重编码与 WCAG AA 对比度。"
        if "骨架" in title:
            state_desc = "加载骨架样张：保留完成态结构的卡片骨架、表格骨架与图表坐标轴占位。"
        elif "进度" in title:
            state_desc = "加载进度样张：骨架之上叠加「正在读取…第 N / 共 M 个节点 · 预计剩余」进度条与提示。"
        elif "转错误" in title:
            state_desc = "超 10 秒转错误样张：停止等待，就地转换为四段式错误卡与重试出口。"
        elif "提示条-连接中断" in title:
            state_desc = "提示条连接中断变体：常驻蓝灰提示「连接中断，正在重连」，不可关闭，自动重连。"
        elif "提示条-地址变更" in title:
            state_desc = "提示条地址变更变体：提示「订阅地址已变更，请重新分发给客户端」+「复制新地址」+「×」。"
        elif "提示条-任务中止" in title:
            state_desc = "提示条任务中止变体：提示「任务已中止，结果不完整」+「重新发起」+「×」。"
        elif "提示条-降级只读" in title:
            state_desc = "提示条降级只读变体：常驻不可关「内核未通过校验，检测暂不可用（仍可浏览数据）」+「去运行参数修复」。"
        elif "更新提示条" in title:
            state_desc = "更新提示条样张：空闲时提示「发现新版本」+「查看更新内容」+「这次先不更新」。"
        elif "错误-本地服务" in title:
            state_desc = "整屏错误本地服务样张：标题「本地服务未能启动」，提供「重试」主按钮与「打开日志目录」。"
        elif "错误-内核校验" in title:
            state_desc = "整屏错误内核校验样张：标题「代理内核校验未通过」，提供重新检查与「仍然浏览数据」入口。"
        elif "错误-磁盘写满" in title:
            state_desc = "整屏错误磁盘写满样张：标题「磁盘空间不够，结果写不进去」，提供清理后「重试写入」与「仍然浏览数据」。"
        elif "错误-更新回退" in title:
            state_desc = "整屏错误更新回退样张：标题「刚才的更新没装好，已退回旧版本」，提供「继续使用旧版本」。"
        elif "错误-接口限流" in title:
            state_desc = "整屏错误接口限流样张：标题「免费查询接口今天被限了」，提供「去掉纯净度继续」与「看缓存说明」。"
        elif "空态-首次" in title:
            state_desc = "首次空态样张：标题「还没有导入订阅」，提供唯一主按钮「导入订阅」。"
        elif "空态-筛空" in title:
            state_desc = "筛空态样张：标题「没有符合条件的节点」，提供「清除筛选」按钮。"
        elif "空态-搜不到" in title:
            state_desc = "搜不到态样张：标题「没找到含『{关键词}』的节点」，提供「清空搜索」按钮。"
        elif "空态-未检查" in title:
            state_desc = "未检查空态样张：标题「这些节点还没检查过」，提供「发起第一次检查」按钮。"
        elif "空态-0候选" in title:
            state_desc = "0 候选空态样张：标题「当前门槛下没有可用节点」，提供「放宽门槛」按钮。"
        elif "空态-未选节点" in title:
            state_desc = "未选节点空态样张：标题「还没有选择节点」，提供「选择节点」按钮与坐标轴形态。"
        elif "首检引导面板" in title:
            state_desc = f"首检引导面板基线样张：锁定该状态（{state}）在卡片内的呈现与文案口径。"
        elif "分屏对照" in title:
            state_desc = "分屏状态对照矩阵样张：五态切换器对照各屏正常、加载中、无数据、失败、受限拒绝口径。"
        else:
            state_desc = "全局状态基线样张总览屏。"

    return {
        "nav": nav,
        "surface_type": surface_type,
        "layout": layout,
        "comp": comp,
        "state_desc": state_desc
    }

# DNA constants
DNA_LIGHT = """[Design System DNA · macOS Native Light Aqua (Sonoma / Sequoia)]
- Platform & Paradigm: Native macOS Desktop Client (Apple Human Interface Guidelines / NavigationSplitView + 52px Unified Toolbar). Strictly NO web-admin styling.
- Canvas: 1920×1080 macOS Desktop Window (with macOS Traffic Lights #FF5F57, #FEBC2E, #28C840).
- Surfaces: Window Canvas #F5F5F7, Inset Grouped Cards #FFFFFF (10px radius, 1px border rgba(60,60,67,0.14), shadow 0 1px 2px rgba(0,0,0,0.04)).
- Left Vibrancy Sidebar (224px, 82% #ECECF1, 28px blur, 1px right border rgba(60,60,67,0.14)): App Icon + "IPCheck" + NSOutlineView items (32px height, 7px radius, Active System Blue #007AFF pill) + Bottom Kernel Status.
- Top Unified Toolbar (52px, 80% #F8F8FA, 24px blur, 1px bottom border): Window title + Segmented Appearance Switcher + Engine Capsule.
- Controls & Tables: NSTableView (34px compact rows, alternating tint), NSSegmentedControl sliding pills, Input fields #FFFFFF fill with 1px #8C8C8C border (3.36:1 contrast).
- Badges: 7-state Triple Encoding (Shape Icon + Chinese Label + WCAG AA Ink Color: OK #1A7431, Blocked #944F00, Timeout #C91B1B, TLS Fail #6B21A8, DNS Fail #00638A).
- FAB: Bottom-right capsule button ("＋ 新建检查", #1A8CFF -> #0061E0 gradient) with 5-rule scroll avoidance contract (88px bottom clearance)."""

DNA_DARK = """[Design System DNA · macOS Native Dark Aqua (Sonoma / Sequoia)]
- Platform & Paradigm: Native macOS Desktop Client in Dark Appearance (Apple HIG Dark Aqua / NavigationSplitView + 52px Unified Toolbar). Strictly NO web-admin styling.
- Canvas: 1920×1080 macOS Desktop Window (with macOS Traffic Lights #FF5F57, #FEBC2E, #28C840).
- Surfaces: Window Canvas #1C1C1E, Card Surfaces #26262A (10px radius, 1px border rgba(255,255,255,0.12), shadow 0 1px 2px rgba(0,0,0,0.20)).
- Left Vibrancy Sidebar (224px, 82% #26262A, 28px blur, 1px right border rgba(255,255,255,0.10)): App Icon + "IPCheck" + NSOutlineView items (Active Dark Aqua #0066CC pill) + Bottom Kernel Status.
- Top Unified Toolbar (52px, 80% #202024, 24px blur, 1px bottom border): Window title + Segmented Appearance Switcher + Engine Capsule.
- Controls & Tables: Dark NSTableView (34px compact rows), Dark NSSegmentedControl pills, Input fields #1C1C1E fill with 1px #6E6E73 border (3.42:1 contrast).
- Badges: 7-state Triple Encoding with Dark Aqua WCAG AA Ink Colors (OK #4ADE80, Region Blocked #FBBF24, Timeout #FF7875, TLS Fail #D8B4FE, DNS Fail #67E8F9).
- FAB: Bottom-right capsule button ("＋ 新建检查", #2897FF -> #0066CC gradient) with 5-rule scroll avoidance contract (88px bottom clearance)."""

# 3. Generate prompts for all 93 screens
screens_manifest = []

for u in units:
    seq = u["seq"]
    title = u["title"]
    sec = u["section"]
    shot = u["shot"]
    pid = u["prompt_id"]
    state_cov = u["state_coverage"]

    d = get_unit_details(u)

    prompt_light = f"""Design a high-fidelity macOS desktop application interface for "IPCheck Desktop" (IPCheck 节点体检台).

【段落 1：界面标识与材料指向】
- 界面单元名称：{title}
- 层级与编号：{sec}
- 界面形态：{d['surface_type']}
- 对应参考原型图：`03-原型开发/截图/{shot}`（仅作元素、字段与交互下限信息参考，不沿用草稿视觉）
- 关联需求文档：`PRD-IPCheck Desktop.md` §{sec}
- 提示词编号：{pid}

【段落 2：出图规格与风格锚点】
- 画布类型与目标尺寸：macOS 桌面应用窗口，视口 1920×1080，单端一套（macOS Sonoma / Sequoia Aqua Native）
- 界面文案语言：简体中文（严格保留同包材料 UI 文案与专业术语，数值与 IP 等使用 SF Mono 等宽字体）
- 风格锚点：沿用已确立的 macOS Aqua Native Light 设计系统规范（毛玻璃侧栏 + 52px 统一工具栏 + Inset Grouped 卡片 + NSTableView）

【段落 3：布局结构（重新设计）】
- 激活侧边导航项：「{d['nav']}」
{d['layout']}

【段落 4：组件与视觉呈现（重新设计）】
{d['comp']}
- 遵循 WCAG 2.2 AA 标准，文本与控件边界实算对比度达标，状态标签落实七态三重编码。

【段落 5：状态与变体（视觉）】
- 本图目标状态：{state_cov}
- 状态视觉呈现：{d['state_desc']}

【段落 6：沿用与约束】
- 硬性边界：不新增、不删除功能与入口，字段名称与控件语义严格照录需求文档，禁止自创字段或编造业务数字；
- 彻底抛弃低保真草稿占位，呈现生产级细腻 macOS 原生质感；
- 底部留足安全区，保留右下角胶囊悬浮按钮避让逻辑。"""

    prompt_dark = f"""Design a high-fidelity macOS desktop application interface in Dark Aqua for "IPCheck Desktop" (IPCheck 节点体检台).

【段落 1：界面标识与材料指向】
- 界面单元名称：{title}（深色外观模式）
- 层级与编号：{sec}
- 界面形态：{d['surface_type']}
- 对应参考原型图：`03-原型开发/截图/{shot}`（仅作元素、字段与交互下限信息参考，不沿用草稿视觉）
- 关联需求文档：`PRD-IPCheck Desktop.md` §{sec}
- 提示词编号：{pid}-Dark

【段落 2：出图规格与风格锚点】
- 画布类型与目标尺寸：macOS 桌面应用窗口，视口 1920×1080，深色外观（macOS Sequoia Dark Aqua）
- 界面文案语言：简体中文（保留同包材料 UI 文案与字段，数值与 IP 采用 SF Mono）
- 风格锚点：沿用 macOS Aqua Native Dark 设计系统（#1C1C1E 底色 + #26262A Inset 卡片 + #0066CC 强调色 + 低饱和度状态 Ink 墨值）

【段落 3：布局结构（重新设计）】
- 激活侧边导航项：「{d['nav']}」
{d['layout']}

【段落 4：组件与视觉呈现（重新设计）】
{d['comp']}
- 深色模式下控件与背景对比度需满足 WCAG AA（输入框 1px #6E6E73 边框，对比度 3.42:1）。

【段落 5：状态与变体（视觉）】
- 本图目标状态：{state_cov}（深色外观）
- 状态视觉呈现：{d['state_desc']}

【段落 6：沿用与约束】
- 硬性边界：不增删字段与入口，不改变控件类型与跳转，遵循同包需求文档；
- 界面呈现高级 macOS 深色毛玻璃质感，避免刺眼高反差纯黑。"""

    screens_manifest.append({
        "seq": seq,
        "id": f"{seq:02d}",
        "promptId": pid,
        "title": title,
        "section": sec,
        "surfaceType": d["surface_type"],
        "activeNav": d["nav"],
        "stateCoverage": state_cov,
        "screenshot": f"03-原型开发/截图/{shot}",
        "viewport": "1920x1080",
        "deviceType": "DESKTOP",
        "promptLight": prompt_light,
        "promptDark": prompt_dark
    })

# 4. Save manifest.json
manifest = {
    "product": "IPCheck Desktop (IPCheck 节点体检台)",
    "version": "v1.0-macos-stitch-93screens",
    "createdAt": "2026-11-04T00:15:00+08:00",
    "summary": "全量覆盖 93 张界面单元的 Stitch 交付规范包（一级、二级、抽屉、弹窗、Tab 切换、常驻提示条、壳层与状态样张全覆盖）",
    "prdReference": "PRD-IPCheck Desktop.md (V1.0)",
    "prototypeReference": "03-原型开发/ipcheck-macos.html",
    "screenshotsDir": "03-原型开发/截图/",
    "designSystem": {
        "name": "IPCheck macOS HIG Aqua System",
        "base": "macOS Sonoma / Sequoia Human Interface Guidelines (Aqua)",
        "modes": ["Light Aqua", "Dark Aqua", "System Auto"],
        "fabContract": "5-rule scroll avoidance contract (88px bottom clearance)",
        "dnaLight": DNA_LIGHT,
        "dnaDark": DNA_DARK
    },
    "totalScreens": len(screens_manifest),
    "screens": screens_manifest
}

(ROOT / "manifest.json").write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

# 5. Save stitch-prompts.md
md_lines = [
    "# IPCheck Desktop · Google Stitch 重新设计全量 Prompt 手册（93 张核心界面 · 双模式）",
    "",
    "> **投递与交付基准**：本手册依据《需求文档 — IPCheck Desktop》（V1.0）、macOS 交互原型（`03-原型开发/ipcheck-macos.html`）与 93 张原型截图（`03-原型开发/截图/`）严密编译而成。不放过任何一级页面、二级页面、详情抽屉、模态弹窗、多步骤向导、Tabs 切换、右键菜单、常驻提示条、壳层样张与状态基线。共包含 93 组（186 份明暗双模式）严格符合「规范 A · 六段」标准的出图 Prompt。",
    "",
    "---",
    "",
    "## 一、设计系统 DNA 锚点（供 Stitch `create_design_system` 或首屏锚定使用）",
    "",
    "### 1.1 macOS Light Aqua（浅色模式基准）",
    "```text",
    DNA_LIGHT,
    "```",
    "",
    "### 1.2 macOS Dark Aqua（深色模式基准）",
    "```text",
    DNA_DARK,
    "```",
    "",
    "---",
    "",
    "## 二、93 界面单元清点与覆盖总账",
    "",
    "| 序号 | 提示词编号 | 界面单元名称 | 需求小节 | 界面类型 | 状态覆盖 | 参考截图 |",
    "| :--- | :--- | :--- | :--- | :--- | :--- | :--- |"
]

for s in screens_manifest:
    md_lines.append(f"| {s['seq']} | `{s['promptId']}` | **{s['title']}** | §{s['section']} | {s['surfaceType']} | {s['stateCoverage']} | `{Path(s['screenshot']).name}` |")

md_lines.append("")
md_lines.append("---")
md_lines.append("")
md_lines.append("## 三、逐屏 Stitch 生成 Prompt（93 单元 · 规范 A 六段标准）")
md_lines.append("")

for s in screens_manifest:
    md_lines.extend([
        f"### {s['id']} · {s['title']} (`{s['promptId']}`)",
        "",
        f"- **层级与小节**：`{s['section']}` · `{s['surfaceType']}` · 激活导航「{s['activeNav']}」",
        f"- **状态覆盖**：`{s['stateCoverage']}`",
        f"- **参考原型截图**：[`{s['screenshot']}`](../../{s['screenshot']})",
        "",
        "#### Light Aqua Prompt（浅色模式）",
        "```text",
        s["promptLight"],
        "```",
        "",
        "#### Dark Aqua Prompt（深色模式）",
        "```text",
        s["promptDark"],
        "```",
        "",
        "---",
        ""
    ])

(ROOT / "stitch-prompts.md").write_text("\n".join(md_lines), encoding="utf-8")

# 6. Save DESIGN.md
design_md_content = """# DESIGN.md - IPCheck Desktop macOS Aqua Native Design System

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
"""
(ROOT / "DESIGN.md").write_text(design_md_content, encoding="utf-8")

# 7. Save design-system.json
design_system_json = {
    "name": "IPCheck macOS HIG Aqua System",
    "theme": {
        "primaryColor": "#007aff",
        "neutralColor": "#1c1c1e",
        "backgroundColorLight": "#f5f5f7",
        "backgroundColorDark": "#1c1c1e",
        "roundness": "ROUND_TEN",
        "spacingScale": 1,
        "fonts": {
            "titleFont": "SF Pro Display",
            "bodyFont": "SF Pro Text",
            "monoFont": "SF Mono"
        },
        "colors": {
            "primary": "#007aff",
            "primaryDark": "#0066cc",
            "success": "#28cd41",
            "successDark": "#30d158",
            "warning": "#ff9500",
            "warningDark": "#ff9f0a",
            "error": "#ff3b30",
            "errorDark": "#ff453a",
            "info": "#32ade6",
            "infoDark": "#64d2ff",
            "borderLight": "#8c8c8c",
            "borderDark": "#6e6e73"
        }
    }
}
(ROOT / "design-system.json").write_text(json.dumps(design_system_json, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

# 8. Save sync_stitch.py
sync_script = """#!/usr/bin/env python3
# -*- coding: utf-8 -*-
\"\"\"
Stitch Synchronization Client
Connects to Google Stitch MCP server (https://stitch.googleapis.com/mcp)
to automate project creation, design system creation, and screen generation.
\"\"\"

import os
import sys
import json
import urllib.request
import urllib.error
from pathlib import Path

MANIFEST_FILE = Path(__file__).parent / "manifest.json"
DESIGN_MD_FILE = Path(__file__).parent / "DESIGN.md"

STITCH_MCP_URL = os.environ.get("STITCH_HOST", "https://stitch.googleapis.com/mcp")

def get_auth_headers():
    api_key = os.environ.get("STITCH_API_KEY")
    if api_key:
        return {"Content-Type": "application/json", "X-Goog-Api-Key": api_key}
    
    # Try oauth token
    token = os.environ.get("STITCH_ACCESS_TOKEN")
    if not token:
        # Check gemini jetski token
        token_file = Path(os.path.expanduser("~/.gemini/jetski-standalone-oauth-token"))
        if token_file.exists():
            try:
                data = json.loads(token_file.read_text())
                token = data.get("token", {}).get("access_token")
            except Exception:
                pass
    
    if not token:
        print("[!] No authentication found. Please set STITCH_API_KEY or STITCH_ACCESS_TOKEN.")
        sys.exit(1)
        
    headers = {
        "Content-Type": "application/json",
        "Authorization": f"Bearer {token}"
    }
    project_id = os.environ.get("STITCH_PROJECT_ID") or os.environ.get("GOOGLE_CLOUD_PROJECT")
    if project_id:
        headers["X-Goog-User-Project"] = project_id
    return headers

def call_stitch_tool(name, args):
    headers = get_auth_headers()
    payload = {
        "jsonrpc": "2.0",
        "id": 1,
        "method": "tools/call",
        "params": {
            "name": name,
            "arguments": args
        }
    }
    req = urllib.request.Request(STITCH_MCP_URL, data=json.dumps(payload).encode("utf-8"), headers=headers)
    try:
        with urllib.request.urlopen(req) as resp:
            return json.loads(resp.read().decode("utf-8"))
    except urllib.error.HTTPError as e:
        err_msg = e.read().decode("utf-8")
        print(f"[!] HTTP Error {e.code}: {err_msg}")
        return {"isError": True, "error": err_msg}
    except Exception as e:
        print(f"[!] Error: {e}")
        return {"isError": True, "error": str(e)}

def main():
    print("=" * 60)
    print(" IPCheck Desktop · Stitch MCP Project Sync Tool")
    print("=" * 60)
    
    if not MANIFEST_FILE.exists():
        print(f"[!] Manifest file not found: {MANIFEST_FILE}")
        sys.exit(1)
        
    manifest = json.loads(MANIFEST_FILE.read_text(encoding="utf-8"))
    screens = manifest.get("screens", [])
    print(f"[*] Loaded {len(screens)} screens from manifest.")
    
    print("\\n1. Creating Stitch Project: 'IPCheck Desktop'...")
    res = call_stitch_tool("create_project", {"title": "IPCheck Desktop (节点体检台)"})
    print("Response:", json.dumps(res, indent=2, ensure_ascii=False))
    
    if res.get("isError"):
        print("\\n[!] Project creation failed. If Stitch API is disabled on your GCP project,")
        print("    please enable stitch.googleapis.com or provide an API Key via STITCH_API_KEY.")
        sys.exit(1)
        
    project_name = res.get("result", {}).get("name")
    print(f"[✓] Project created: {project_name}")
    
    # Upload DESIGN.md
    if DESIGN_MD_FILE.exists():
        print("\\n2. Uploading DESIGN.md to project...")
        design_content = DESIGN_MD_FILE.read_text(encoding="utf-8")
        res_ds = call_stitch_tool("upload_design_md", {"project": project_name, "content": design_content})
        print("[✓] Design System uploaded:", res_ds)
        
    print(f"\\n3. Ready to generate {len(screens)} screens. Execute screen-by-screen in Stitch.")

if __name__ == "__main__":
    main()
"""
(ROOT / "sync_stitch.py").write_text(sync_script, encoding="utf-8")
(ROOT / "sync_stitch.py").chmod(0o755)

print(f"Successfully generated all deliverables under {ROOT}:")
print(f"  - {ROOT / 'manifest.json'} ({len(screens_manifest)} screens)")
print(f"  - {ROOT / 'stitch-prompts.md'} ({len(md_lines)} lines)")
print(f"  - {ROOT / 'DESIGN.md'}")
print(f"  - {ROOT / 'design-system.json'}")
print(f"  - {ROOT / 'sync_stitch.py'}")
