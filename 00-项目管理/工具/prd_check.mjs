// PRD 结构与锚点校验（chart 修复后新增，可重复跑）
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const PROTO = path.join(ROOT, '03-原型开发/ipcheck-panel.html');
const OUT = path.join(ROOT, '01-需求分析/需求文档/ipcheck-desktop.md');

const doc = fs.readFileSync(OUT, 'utf8');
const protoLines = fs.readFileSync(PROTO, 'utf8').split('\n');
if (protoLines[protoLines.length - 1] === '') protoLines.pop(); // 行数与 wc -l 对齐，末尾空行不算一行
const N = protoLines.length;
const MAP = {};
protoLines.forEach((l, i) => {
  const m = /^(?:function|const)\s+([A-Za-z_$][\w$]*)/.exec(l);
  if (m && !(m[1] in MAP)) MAP[m[1]] = i + 1;
  const m2 = /^\s*\.([a-z][\w-]*)\{/.exec(l);
  if (m2 && !(m2[1] in MAP)) MAP[m2[1]] = i + 1;
});

const iss = [];

// 1. 占位符
if (/\{\{[A-Z_]+\}\}/.test(doc)) iss.push('未替换占位符 ' + doc.match(/\{\{[A-Z_]+\}\}/g).join(','));

// 2. 原型行号锚点（与 resync 脚本用同一个正则，避免口径分叉）
const pat = /(`(?:03-原型开发\/ipcheck-panel\.html)?):(\d{2,4})(?:-(\d{2,4}))?`/g;
let m, anchors = [];
while ((m = pat.exec(doc))) anchors.push([Number(m[2]), m[3] ? Number(m[3]) : null]);
anchors.forEach(([a, b]) => {
  if (a > N || (b && b > N)) iss.push(`锚点 :${a}-${b ?? ''} 超出原型行数 ${N}`);
  if (b && b < a) iss.push(`锚点 :${a}-${b} 起止倒置`);
});

// 3. 符号锚点：凡「`:行号`（`Symbol`」或「`Symbol`（`:行号`」形态，行号必须等于符号定义行
// 只认紧邻形态：`Symbol`（`:行号` 或 `Symbol`（`prototype/ipcheck-panel.html:行号`
const symPat = /`([A-Za-z_$][\w$]*)`（`(?:03-原型开发\/ipcheck-panel\.html)?:(\d{2,4})(-\d{2,4})?`/g;
let s, symChecked = 0, symBad = [];
const skip = new Set(['html', 'md', 'tsx', 'js', 'yaml', 'json', 'css', 'py', 'ShellPage', 'StatusTag']);
while ((s = symPat.exec(doc))) {
  const sym = s[1], ln = Number(s[2]);
  if (s[3]) continue; // 区间锚点覆盖多个符号，不做单点断言
  if (!sym || skip.has(sym) || !(sym in MAP)) continue;
  symChecked++;
  if (MAP[sym] !== ln) symBad.push(`${sym} 标 :${ln} 实际 ${MAP[sym]}`);
}
if (symBad.length) iss.push('符号锚点不符 ' + symBad.join('；'));

// 4. REQ / 优先级 / AC
const reqIds = [...doc.matchAll(/^### (REQ-\d+) /gm)].map(x => x[1]);
const bodyOf = id => {
  const i = doc.indexOf('### ' + id + ' ');
  const j = doc.indexOf('\n### ', i + 5);
  return doc.slice(i, j < 0 ? doc.length : j);
};
const prios = reqIds.map(id => (/优先级\*\*：(P\d)/.exec(bodyOf(id)) || [])[1] || null);
const noPrio = reqIds.filter((id, i) => !prios[i]);
if (noPrio.length) iss.push('缺优先级 ' + noPrio.join(','));
let acTotal = 0; const acFew = [];
for (const id of reqIds) {
  const body = bodyOf(id); const k = body.indexOf('**验收标准');
  if (k < 0) { acFew.push(id + '(0)'); continue; }
  let seg = body.slice(k); const nx = seg.indexOf('\n**', 5);
  if (nx > 0) seg = seg.slice(0, nx);
  const n = [...seg.matchAll(/^- (?:Given |边缘情况：|空状态：)/gm)].length;
  acTotal += n; if (n < 2) acFew.push(id + '(' + n + ')');
}
if (acFew.length) iss.push('AC 不足 2 条：' + acFew.join(','));

// 5. Q 编号与引用闭合
const qDef = new Set([...doc.matchAll(/^\| (Q-\d+) \|/gm)].map(x => x[1]));
const qRef = new Set([...doc.matchAll(/(?<!RE)Q-\d+/g)].map(x => x[0]));
const nums = [...qDef].map(x => Number(x.slice(2))).sort((a, b) => a - b);
const gaps = [];
for (let i = 1; i <= nums[nums.length - 1]; i++) if (!qDef.has('Q-' + String(i).padStart(2, '0'))) gaps.push(i);
const danglingQ = [...qRef].filter(x => !qDef.has(x));
const reqRef = new Set([...doc.matchAll(/REQ-\d+/g)].map(x => x[0]));
const danglingReq = [...reqRef].filter(x => !reqIds.includes(x));
if (gaps.length) iss.push('Q 缺号 ' + gaps.join(','));
if (danglingQ.length) iss.push('Q 引用未定义 ' + danglingQ.join(','));
if (danglingReq.length) iss.push('REQ 引用未定义 ' + danglingReq.join(','));

// 6. 表格列数
const ls = doc.split('\n');
for (let i = 0; i < ls.length - 1; i++) {
  if (!/^\|.*\|$/.test(ls[i].trim())) continue;
  if (!/^\|[\s:|-]+\|$/.test((ls[i + 1] || '').trim())) continue;
  const cells = x => x.trim().replace(/\\\|/g, '§').replace(/^\||\|$/g, '').split('|').length;
  const n = cells(ls[i]);
  for (let j = i + 2; j < ls.length && /^\|/.test(ls[j].trim()); j++)
    if (cells(ls[j]) !== n) iss.push(`表格 L${j + 1}: 期望 ${n} 列 实际 ${cells(ls[j])}`);
  i++;
}

// 7. 模糊词
const VAGUE = ['尽量', '大概', '通常', '合理', '适当', '等等', '酌情', '必要时', '尽可能', '明显更'];
const hit = VAGUE.map(w => (doc.match(new RegExp(w, 'g')) || []).length ? `${w}×${doc.match(new RegExp(w, 'g')).length}` : null).filter(Boolean);

console.log(JSON.stringify({
  protoLines: N, prdLines: ls[ls.length - 1] === '' ? ls.length - 1 : ls.length, anchors: anchors.length, symChecked,
  reqs: reqIds.length, p0: prios.filter(x => x === 'P0').length, p1: prios.filter(x => x === 'P1').length,
  p2: prios.filter(x => x === 'P2').length, ac: acTotal, q: qDef.size,
  vague: hit, issues: iss
}, null, 2));
process.exit(iss.length ? 1 : 0);
