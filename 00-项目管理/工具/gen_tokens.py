# -*- coding: utf-8 -*-
"""T3b：只生成 02-设计/令牌与资产/ 下的设计令牌-网页版.json（原型的 token 化已落盘）。"""
import pathlib, re, json, datetime

ROOT = pathlib.Path(__file__).resolve().parents[2]
t = (ROOT / '03-原型开发/ipcheck-panel.html').read_text(encoding='utf-8')

root_css = t[t.index(':root{'):t.index('  }', t.index(':root{'))]
vars_ = dict(re.findall(r'--([\w-]+):\s*([^;]+);', root_css))

def seg_of(start_marker, span=5200):
    i = t.index(start_marker)
    return t[i:i + span]

status = re.findall(r"([A-Z_]+): \{ text:'([^']+)', color:'([^']+)', icon:'([^']+)'", seg_of('const STATUS_META = {'))
tier = dict(re.findall(r"(\w+):\s*'(#[0-9a-fA-F]{3,6})'", seg_of('const TIER = {')))
series = [s.strip().strip("'") for s in re.search(r'const SERIES_SYMBOL = \[([^\]]+)\]', t).group(1).split(',')]
banners = re.findall(r"(network|address|canceled|readonly): \{ icon: '([^']+)', copy: '([^']+)'", seg_of('const BANNER_VARIANTS = {'))
empties = re.findall(r"(first|collection|searched|unchecked|nocandidate|noseries): \{ icon: '([^']+)', title: '([^']+)'", seg_of('const EMPTY_KINDS = {'))

tokens = {
 "$schema_note": "从 03-原型开发/ipcheck-panel.html 的 :root 与常量真实抽取，不是手抄副本；范本改了就要重新生成（脚本 00-项目管理/工具/gen_tokens.py）",
 "generated_at": datetime.datetime.now().astimezone().isoformat(timespec='seconds'),
 "source": "03-原型开发/ipcheck-panel.html",
 "color": {
   "primitives": {k: v for k, v in vars_.items() if k.startswith('c-')},
   "semantic_tier": tier,
   "rule": "质量分档跨图必须取同值（TIER 一处定义）；填充按钮走 --c-primary-strong，品牌蓝只用于强调与图表。"
           "语义色分两档：文字与单色图标一律用 -ink 墨值档（WCAG 1.4.3 需 4.5:1），"
           "图形填充（进度条、图表色块、状态点）保留亮档（1.4.11 需 3:1 且必须伴随同值文字）。",
   "measured_contrast": {
     "body_text": "16.1:1",
     "muted_text": "4.76:1 达 AA",
     "white_on_filled_button": "6.16:1 达 AA",
     "ink_on_white": {"primary": "6.16:1", "success": "5.59:1", "warning": "5.43:1", "error": "5.57:1", "cyan": "5.62:1", "purple": "10.10:1"},
     "bright_on_white_as_text": {"success": "2.27:1 不达标", "warning": "1.90:1 不达标", "cyan": "2.21:1 不达标", "error": "3.27:1 不达标", "primary": "4.10:1 不达标"},
     "focus_ring": "墨值蓝 6.16:1 达 AA（AntD 默认 #91caff 仅 1.74:1，不达标）",
     "input_border_resolved": "2026-11-01 拍板（review P5，access-2 清账）：填充底 #fafafa + 描边 #8c8c8c（3.36:1，达 1.4.11 的 3:1），hover #595959；纯填充底差（#f5f5f5 vs 白 1.08:1）无法独立达标，仅作辅助。焦点辨识由 c-focus-ring 承担"}
 },
 "typography": {
   "font_family": {k: v for k, v in vars_.items() if k.startswith('font-')},
   "size_px": sorted({int(v[:-2]) for k, v in vars_.items() if k.startswith('fs-') and v.endswith('px')}),
   "role_map": {"正文": 13, "辅助说明与表格次要列": 12, "标签单位脚注": 11, "卡片标题": 15, "指标数值": 28},
   "line_height": {k: v for k, v in vars_.items() if k.startswith('lh-')},
   "minimum_px": 11,
   "not_tokenized": "JSX 内联 fontSize（含 ECharts 轴与标签）仍有约 68 处字面值，实现时按 size_px 取最近档"
 },
 "spacing_px": sorted({int(v[:-2]) for k, v in vars_.items() if k.startswith('sp-')}),
 "layout_semantic": {k: v for k, v in vars_.items() if k.startswith('space-')},
 "radius_px": sorted({int(v[:-2]) for k, v in vars_.items() if k.startswith('r-') and v.endswith('px')}),
 "elevation": {k: v for k, v in vars_.items() if k.startswith('shadow-')},
 "motion": {k: v for k, v in vars_.items() if k.startswith('dur-') or k == 'ease'},
 "status_encoding": {
   "rule": "七态一律「形状 + 文字 + 颜色」三重编码，颜色不得是唯一手段（Q-18）",
   "map": {k: {"text": tx, "antd_color": col, "icon": ic} for k, tx, col, ic in status}
 },
 "series_encoding": {"symbol_order": series, "rule": "多系列必须有形状差异 + 末端直标，图例关闭"},
 "banner_variants": {k: {"icon": ic, "copy": cp} for k, ic, cp in banners},
 "empty_kinds": {k: {"icon": ic, "title": ti} for k, ic, ti in empties},
 "loading_tiers": {"lt_1s": "不提示", "1_3s": "Skeleton 保结构", "3_10s": "Skeleton + 进度与预估剩余", "gt_10s": "转错误呈现，给重试与取消"},
 "components_in_specimen": ["SkeletonBlock", "LoadingProgress", "GlobalBanner", "BannerStack", "ErrorPage",
                             "EmptyShell", "FirstRunOverlay", "FRPanel", "FirstRunEntry", "IMPORT_FAILS", "frEstimate", "UpdateBar", "ScreenLab"],
 "not_decided": ["暗色模式", "信息密度档位", "品牌强调色是否偏离 AntD 蓝", "是否引入 Web Font"],
 "decided_2026_11_01": {
   "input_border": "填充底 #fafafa + 描边 #8c8c8c（3.36:1 达 1.4.11），见 review/界面评审与优化方案-2026-11-01.md P5",
   "wcag_1_4_4": "文本放大 200% 改判「有意不达」：768 下限（Q-33）使 zoom 200% 等效视口减半后必然触发整页横向滚动（1440@200%→720px 内容锁 768，实测横向 48px）。与 1.4.10 同源，理由并入 Q-33 决策记录",
   "global_fab": "用户拍板保留 FAB（B 案避让契约，2026-11-01）：--space-fab-clearance:88px（内容末端留白 + scroll-padding-block-end 同值）；滚动中 FAB 退场（下滑+淡出，reduced-motion 只淡出），停止约 650ms 归位；归位后压内容时 opacity .35 弱化、hover/focus 恢复；z-index 60 低于 AntD 浮层。同屏 primary 由卡片/Tab 级按钮降 default 收敛"
 }
}
out = ROOT / '02-设计/令牌与资产'
out.mkdir(parents=True, exist_ok=True)
(out / '设计令牌-网页版.json').write_text(json.dumps(tokens, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
print('设计令牌-网页版.json 组数', len(tokens), '| 字号档', tokens['typography']['size_px'], '| 间距档', tokens['spacing_px'])
print('状态编码', len(tokens['status_encoding']['map']), '| 空态', len(tokens['empty_kinds']), '| 提示条', len(tokens['banner_variants']))
