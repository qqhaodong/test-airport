#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""按 chain-protocol §九 更新链路面板：聚合 00-项目管理/上下文/*.json → 注入 dashboard-template.html。"""
import json, re, sys, datetime, pathlib

ROOT = pathlib.Path(__file__).resolve().parents[2]
TPL = pathlib.Path("/Users/quhao/.qoder-cn/plugins/cache/qoder-marketplace/product-design/0.5.10/_shared/dashboard-template.html")
ctx = ROOT / "00-项目管理/上下文"
if not TPL.exists():
    print("TEMPLATE-MISSING"); sys.exit(2)

SUMMARY = {
  "brief": "方向一页纸：自用收敛，关键假设与 5 维策略",
  "frame": "新平台方向锚点（机会点与人物）",
  "scope": "PRD 解读出的设计字段与缺口",
  "audit": "已上线体验走查（改版诊断）",
  "journey": "全生命周期旅程图与情绪曲线",
  "stories": "14 个用户故事 + 设计触点",
  "sitemap": "9 入口 IA 骨架与路由",
  "flow-web": "AntD 单文件交互范本（9 屏）",
  "edge": "6 类状态矩阵 + 4 条全局状态规格",
  "chart": "11 张图选型与规格（含墨值档）",
  "check": "10 类走查 30 条 findings 台账",
  "access": "WCAG 审计达成 A 级，AA 未清 2 条；壳层读屏已补验",
  "test": "可用性测试方案与结果",
  "metric": "度量蓝图（本项目按 Q-03 取消）",
  "qa": "实现还原度验收",
  "prd": "25 条 REQ / 150 条验收标准 / 33 条拍板",
  "pitch": "6 段式提案（5 个 Ask 全部拍完）",
  "retro": "上线后复盘",
  "extract": "设计系统 token 提取",
  "board": "视觉情绪板与方案选型",
}

data, order = {}, []
for f in sorted(ctx.glob("*.json")):
    if f.name.startswith("_"):
        continue
    try:
        d = json.loads(f.read_text(encoding="utf-8"))
    except Exception as e:
        print("SKIP", f.name, e); continue
    skill = d.get("skill", f.stem)
    summary = SUMMARY.get(skill)
    if not summary:
        summary = (str(d.get("project_name") or "")[:38]) or f"{skill} 已完成"
    data[skill] = {"done": True, "summary": summary, "fields": {}}
    order.append(skill)

state = {"project": "IPCheck 节点体检台",
         "generated_at": datetime.datetime.now().astimezone().isoformat(timespec="seconds"),
         "contexts": data}
dst = ROOT / "00-项目管理/dashboard.html"
tpl = TPL.read_text(encoding="utf-8")
inj = "/*__SPARK_STATE_INJECT__*/" + json.dumps(state, ensure_ascii=False)
out, n = re.subn(r"/\*__SPARK_STATE_INJECT__\*/null", lambda m: inj.replace("\\", "\\\\"), tpl, count=1)
if n == 0:
    out, n = re.subn(r"/\*__SPARK_STATE_INJECT__\*/[^;]*?;", lambda m: inj + ";", tpl, count=1)
# 模板里的「链路存储」卡片与说明文字沿用上游目录名，本项目整理后按实际结构改写
for old, new, cnt in [(">spark-output/</div>", ">00-项目管理/</div>", 1),
                      ("├── output/", "├── tools/", 1),
                      ("(HTML 产物)", "(生成脚本)", 1),
                      ("spark-output/dashboard.html", "00-项目管理/dashboard.html", 2),
                      ("spark-output/context/*.json", "00-项目管理/上下文/*.json", 2)]:
    if out.count(old) != cnt:
        print("模板存储卡片锚点未命中:", old, out.count(old)); sys.exit(3)
    out = out.replace(old, new)
dst.write_text(out, encoding="utf-8")
print("dashboard 已更新 · 完成节点 %d/%d" % (len(data), 27))
print("已链接上下文：", ", ".join(order))
