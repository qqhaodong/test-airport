#!/usr/bin/env node
/**
 * 93 屏映射程序化覆盖校验。
 *
 * 校验对象：docs/stitch-screen-mapping.md 的映射表编号行。
 * 校验内容（Task B 加固后）：
 *   1. 每个编号行必须是**严格的 5 个数据列**（ID / 标题 / 状态 / 产品·页面 / 判定）：
 *      含首尾分隔符时 `line.split('|').length === 7`，且首尾两段必须只有空白。
 *      少一个中间分隔符会退化成 6 段——Task A 之前的实现只看首尾，会把缺列的行当正常行放过。
 *   2. 五个数据列都不得为空，缺失时失败信息带**行号 + 字段名 + 第几个数据列**。
 *   3. 编号行恰为 93 行，ID 01–93 连续、无重复、无缺号；
 *   4. 每行的标题与 `06-设计交付/stitch/manifest.json` 中同序号屏的 title
 *      逐项一致（manifest 是映射表的编号权威来源，title 相同才算对应）；
 *   5. 每行判定列非空（不允许出现「编号有了但没结论」的占位行）。
 *
 * 用法：node scripts/verify_screen_mapping.mjs
 * 退出码：0 = 全部通过；1 = 有失败项（逐条打印）。
 *
 * 可测试性：解析与校验逻辑都是纯函数（只吃文本，不碰文件/进程），
 * `scripts/verify_screen_mapping.test.mjs` 直接 import 复用；读写文件与 process.exit
 * 只在被直接执行时发生。
 */
import { readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')

export const MAPPING = path.join(ROOT, 'docs', 'stitch-screen-mapping.md')
export const MANIFEST = path.resolve(ROOT, '..', '..', '06-设计交付', 'stitch', 'manifest.json')

/** 映射行的 5 个数据列，顺序即列序（第 1–5 个数据列）。 */
export const COLUMNS = ['id', 'title', 'state', 'product', 'verdict']

/** 报错用的中文列名（与映射表表头一致）。 */
export const COLUMN_LABELS = {
  id: 'ID',
  title: '标题',
  state: '状态',
  product: '产品 / 页面',
  verdict: '判定',
  separator: '分隔符',
}

const EDGE_CELL = 0
const DATA_OFFSET = 1
const EXPECTED_CELLS = COLUMNS.length + 2

/** 只取「| NN | ...」形态的编号行（排除表头/分隔行/汇总表里的非映射行）。 */
export function isMappingRow(line) {
  return /^\| \d{2} \|/.test(line.trim())
}

/** 把一行拆成含首尾空段的数组（`split('|')` 的可读包装）。 */
export function splitRow(line) {
  return line.split('|').map((cell) => cell.trim())
}

function fail(lineNo, field, detail) {
  return `第 ${lineNo} 行：字段「${COLUMN_LABELS[field] ?? field}」${
    field === 'separator' ? '' : `（第 ${COLUMNS.indexOf(field) + 1} 个数据列）`
  }${detail}`
}

/**
 * 纯解析：把文档切成映射行，逐行校验列结构与字段非空。
 * 返回 `{ rows, failures }`——`rows` 只含结构完整的行（带 id 数值），
 * `failures` 是「第 N 行 + 字段」的可读失败串。
 */
export function parseMappingRows(doc) {
  const rows = []
  const failures = []

  doc.split('\n').forEach((line, index) => {
    const lineNo = index + 1
    if (!isMappingRow(line)) return

    const cells = splitRow(line)
    if (cells.length !== EXPECTED_CELLS) {
      failures.push(
        fail(
          lineNo,
          'separator',
          `——数据行应有 ${COLUMNS.length} 个数据列（含首尾分隔符共 ${EXPECTED_CELLS} 段），实际 ${cells.length} 段，疑似缺少中间分隔符`,
        ),
      )
      return
    }
    if (cells[EDGE_CELL] !== '' || cells[cells.length - 1] !== '') {
      failures.push(fail(lineNo, 'separator', '——首尾分隔符两侧不应有内容'))
      return
    }

    const values = {}
    for (let i = 0; i < COLUMNS.length; i += 1) {
      const column = COLUMNS[i]
      values[column] = cells[i + DATA_OFFSET] ?? ''
    }

    let broken = false
    for (const column of COLUMNS) {
      if (!values[column]) {
        failures.push(fail(lineNo, column, '为空'))
        broken = true
      }
    }

    const id = Number(values.id)
    if (values.id && (!Number.isInteger(id) || id < 1 || id > 93)) {
      failures.push(`第 ${lineNo} 行编号非法: "${values.id}"`)
      broken = true
    }
    if (broken) return

    // `...values` 里的 id 是原文（'01' 这类补零串），这里用数值 id 覆盖，供编号连续性判断。
    rows.push({ ...values, lineNo, id })
  })

  return { rows, failures }
}

/**
 * 纯校验：结构 + 编号连续唯一 + 与 manifest 标题逐项一致 + 判定非空。
 * `screens` 是 manifest.json 的 `screens` 数组（按序号排列）。
 */
export function validateMapping(doc, screens) {
  const { rows, failures } = parseMappingRows(doc)
  const byId = new Map()

  for (const row of rows) {
    if (byId.has(row.id)) {
      failures.push(`屏 ${row.id} 重复：第 ${byId.get(row.id)} 行与第 ${row.lineNo} 行`)
      continue
    }
    byId.set(row.id, row.lineNo)

    const expect = screens[row.id - 1]
    if (!expect) {
      failures.push(`屏 ${row.id}：manifest 中不存在对应序号`)
    } else if (expect.title !== row.title) {
      failures.push(`屏 ${row.id} 标题不一致：映射「${row.title}」 vs manifest「${expect.title}」`)
    }
  }

  for (let id = 1; id <= 93; id += 1) {
    if (!byId.has(id)) failures.push(`缺号：屏 ${id}`)
  }

  return { rows, byId, failures }
}

/** 读文件 + 校验，并把结果打到 stdout/stderr（CLI 语义与加固前逐字一致）。 */
export function runMappingCheck(mappingPath = MAPPING, manifestPath = MANIFEST) {
  const doc = readFileSync(mappingPath, 'utf8')
  const manifest = JSON.parse(readFileSync(manifestPath, 'utf8'))
  const screens = manifest.screens
  if (!Array.isArray(screens) || screens.length !== 93) {
    console.error(`[mapping] manifest 应含 93 屏，实际 ${screens?.length}`)
    return { code: 1, rows: [], failures: ['manifest 屏数不是 93'] }
  }

  const { rows, byId, failures } = validateMapping(doc, screens)
  console.log(`[mapping] 编号行：${rows.length}；覆盖 ID：${byId.size}/93`)
  if (failures.length > 0) {
    for (const failure of failures) console.error(`FAIL  ${failure}`)
    console.error(`[mapping] ${failures.length} 项失败`)
    return { code: 1, rows, failures }
  }
  console.log('[mapping] PASS：01–93 连续无重复无缺号，标题与 manifest 逐项一致，判定列完整')
  return { code: 0, rows, failures }
}

const invokedDirectly =
  process.argv[1] !== undefined && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)

if (invokedDirectly) {
  process.exit(runMappingCheck().code)
}
