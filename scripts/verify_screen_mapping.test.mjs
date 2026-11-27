/**
 * Task B：Stitch 映射「列结构」校验的解析回归用例。
 *
 * 为什么需要这一组：Task A 之前 `verify_screen_mapping.mjs` 只看每行的首尾，
 * 中间少一个分隔符（5 个数据列退化成 4 个）时 `cells.at(-2)` 仍能拿到一个非空串，
 * 校验会静默通过——映射是正式验收记录，缺列必须当场失败并指出行号与字段。
 *
 * 这里直接 import 脚本导出的纯函数，不复制一份解析逻辑（避免两套实现漂移），
 * 另加一条 CLI 端到端用例，确认注册命令仍是 exit 0 + `[mapping] PASS`。
 */
import { spawnSync } from 'node:child_process'
import { mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import { describe, expect, it } from 'vitest'
import {
  COLUMNS,
  MAPPING,
  MANIFEST,
  isMappingRow,
  parseMappingRows,
  runMappingCheck,
  splitRow,
  validateMapping,
} from './verify_screen_mapping.mjs'

// Vitest 的 `import.meta.url` 不是 file: 协议，这里统一用 process.cwd()（= 仓库根）。
const ROOT = process.cwd()
const SCRIPT = path.join(ROOT, 'scripts', 'verify_screen_mapping.mjs')
const NEWLINE = '\n'

const doc = readFileSync(MAPPING, 'utf8')
const screens = JSON.parse(readFileSync(MANIFEST, 'utf8')).screens

/** 找到某个屏号所在行的下标（行号 = 下标 + 1）。 */
function lineIndexOf(id) {
  const index = doc.split('\n').findIndex((line) => isMappingRow(line) && splitRow(line)[1] === id)
  if (index < 0) throw new Error(`映射里找不到屏 ${id}`)
  return index
}

/** 把某行按 `from → to` 改写后返回整篇文档。 */
function mutateLine(id, from, to) {
  const lines = doc.split('\n')
  const index = lineIndexOf(id)
  const next = lines[index].replace(from, to)
  if (next === lines[index]) throw new Error(`改写未命中：${from}`)
  lines[index] = next
  return { text: lines.join('\n'), lineNo: index + 1 }
}

/** 把某行第 n 个数据列（0 起）清空，保持 5 列结构不变。 */
function emptyColumn(id, columnIndex) {
  const lines = doc.split('\n')
  const index = lineIndexOf(id)
  const cells = splitRow(lines[index])
  cells[columnIndex + 1] = ''
  lines[index] = `| ${cells.slice(1, -1).join(' | ')} |`
  return { text: lines.join('\n'), lineNo: index + 1 }
}

describe('Stitch 映射列结构校验（Task B）', () => {
  it('当前 01–93 映射全通过，且仍是 5 个数据列', () => {
    const { rows, byId, failures } = validateMapping(doc, screens)
    expect(failures).toEqual([])
    expect(rows).toHaveLength(93)
    expect([...byId.keys()].sort((a, b) => a - b)).toEqual(
      Array.from({ length: 93 }, (_, i) => i + 1),
    )
    for (const row of rows) {
      expect(
        COLUMNS.every((column) => row[column] !== ''),
        `屏 ${row.id} 有空列`,
      ).toBe(true)
    }
  })

  it('缺中间分隔符（5 列退化成 4 列）必须失败，并指出行号与字段', () => {
    // 删掉「状态」和「产品 / 页面」之间的分隔符：`| NN |` 还在，所以仍是编号行。
    const { text, lineNo } = mutateLine('03', ' | 全屏遮罩向导 / 默认态 | ', ' 全屏遮罩向导 / 默认态 | ')
    expect(splitRow(doc.split('\n')[lineNo - 1] ?? '')).toHaveLength(7)
    expect(splitRow(text.split('\n')[lineNo - 1] ?? '')).toHaveLength(6)

    const { rows, failures } = parseMappingRows(text)
    expect(failures).toHaveLength(1)
    expect(failures[0]).toContain(`第 ${lineNo} 行`)
    expect(failures[0]).toContain('分隔符')
    expect(failures[0]).toContain('实际 6 段')
    // 不静默放过：这一行不再进入 rows，屏 03 在整篇校验里因此还会报缺号。
    expect(rows.map((row) => row.id)).not.toContain(3)
    expect(validateMapping(text, screens).failures).toContain('缺号：屏 3')
  })

  it.each([
    ['标题', 1, '第 2 个数据列'],
    ['状态', 2, '第 3 个数据列'],
    ['产品 / 页面', 3, '第 4 个数据列'],
    ['判定', 4, '第 5 个数据列'],
  ])('必填字段「%s」为空必须失败并指出行号与字段', (label, columnIndex, columnHint) => {
    const { text, lineNo } = emptyColumn('03', columnIndex)
    const { failures } = parseMappingRows(text)
    expect(failures).toHaveLength(1)
    expect(failures[0]).toContain(`第 ${lineNo} 行`)
    expect(failures[0]).toContain(`字段「${label}」`)
    expect(failures[0]).toContain(columnHint)
    expect(failures[0]).toContain('为空')
  })

  it('ID 越界仍按原口径报「编号非法」', () => {
    const { text, lineNo } = mutateLine('03', '| 03 |', '| 00 |')
    const { failures } = parseMappingRows(text)
    expect(failures).toHaveLength(1)
    expect(failures[0]).toContain(`第 ${lineNo} 行编号非法`)
  })

  it('判定语义未被严格解析改动（抽样：屏 03 ✅、45 🟡 带缺口、44 ✅ 带限定语）', () => {
    const { rows } = parseMappingRows(doc)
    const byId = new Map(rows.map((row) => [row.id, row]))
    expect(byId.get(3)?.title).toBe('首检引导-第1步')
    expect(byId.get(3)?.verdict).toBe('✅')
    expect(byId.get(45)?.verdict).toContain('🟡')
    expect(byId.get(45)?.verdict).toContain('等价能力已实现，未做右键浮层')
    expect(byId.get(44)?.verdict).toContain('✅（以内嵌表单实现，非独立模态）')
    expect(byId.get(49)?.verdict).toContain('✅（诊断包仍缺）')
  })

  it('注册命令仍可用：node scripts/verify_screen_mapping.mjs 退出 0 且输出 PASS', () => {
    const result = spawnSync(process.execPath, [path.relative(ROOT, SCRIPT)], {
      cwd: ROOT,
      encoding: 'utf8',
    })
    expect(result.status).toBe(0)
    expect(result.stdout).toContain('[mapping] 编号行：93；覆盖 ID：93/93')
    expect(result.stdout).toContain('[mapping] PASS')
    expect(result.stderr).toBe('')
  })

  it('缺列时 runMappingCheck 返回 1 并打印行号与字段（错误路径）', () => {
    // 用 build/ 下的临时副本跑校验体，正文（docs/stitch-screen-mapping.md）一律不动。
    const lines = doc.split(NEWLINE)
    const index = lineIndexOf('03')
    lines[index] = lines[index].replace(' | 全屏遮罩向导 / 默认态 | ', ' 全屏遮罩向导 / 默认态 | ')
    const tmpMapping = path.join(ROOT, 'build', `tmp-mapping-broken-${process.pid}.md`)
    mkdirSync(path.dirname(tmpMapping), { recursive: true })
    writeFileSync(tmpMapping, lines.join(NEWLINE), 'utf8')

    const errors = []
    const originalLog = console.log
    const originalError = console.error
    console.log = () => {}
    console.error = (message) => errors.push(String(message))
    try {
      const result = runMappingCheck(tmpMapping, MANIFEST)
      expect(result.code).toBe(1)
      expect(result.failures.length).toBeGreaterThan(0)
    } finally {
      console.log = originalLog
      console.error = originalError
      rmSync(tmpMapping, { force: true })
    }
    expect(errors.some((entry) => entry.includes('字段「分隔符」'))).toBe(true)
    expect(errors.some((entry) => entry.includes(`第 ${index + 1} 行`))).toBe(true)
    expect(errors.some((entry) => entry.includes('项失败'))).toBe(true)
  })
})
