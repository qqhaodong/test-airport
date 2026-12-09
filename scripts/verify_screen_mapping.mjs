#!/usr/bin/env node
/**
 * 93 屏映射程序化覆盖校验。
 *
 * 校验对象：映射表的编号行。默认输入是仓库内的历史快照 `docs/screen-mapping-history/`
 * （来源与性质见该目录 README.md：历史快照，现版状态待复验），也可以用 `--mapping` /
 * `--manifest` 显式指定。默认输入按脚本自身位置定位，不依赖当前工作目录，也不依赖开发者
 * 机器上仓库以外的目录；两份快照必须与已核验的 SHA-256 逐字节一致，否则直接失败。
 *
 * 校验内容（Task B 加固后）：
 *   1. 每个编号行必须是**严格的 5 个数据列**（ID / 标题 / 状态 / 产品·页面 / 判定）：
 *      含首尾分隔符时 `line.split('|').length === 7`，且首尾两段必须只有空白。
 *      少一个中间分隔符会退化成 6 段——Task A 之前的实现只看首尾，会把缺列的行当正常行放过。
 *   2. 五个数据列都不得为空，缺失时失败信息带**行号 + 字段名 + 第几个数据列**。
 *   3. 编号行恰为 93 行，ID 01–93 连续、无重复、无缺号；
 *   4. 每行的标题与来源清单（manifest）中同序号屏的 title 逐项一致
 *      （manifest 是映射表的编号权威来源，title 相同才算对应）；
 *   5. 每行判定列非空（不允许出现「编号有了但没结论」的占位行）。
 *
 * 用法：node scripts/verify_screen_mapping.mjs [--mapping <映射表.md>] [--manifest <manifest.json>]
 * 退出码：0 = 全部通过；1 = 有失败项（逐条打印）。输入缺失、损坏、与已核验历史资料不一致
 * 或参数错误同样退出 1，不输出 PASS。
 *
 * `[mapping] PASS` 只表示映射与来源清单在结构上匹配，不代表现版 93 屏实现已通过。
 *
 * 可测试性：解析与校验逻辑都是纯函数（只吃文本，不碰文件/进程），
 * `scripts/verify_screen_mapping.test.mjs` 直接 import 复用；读写文件与 process.exit
 * 只在被直接执行时发生。
 */
import { createHash } from 'node:crypto'
import { readFileSync, realpathSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath, pathToFileURL } from 'node:url'

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')

/** 历史快照目录（默认输入），随项目交付；来源与性质见其中的 README.md。 */
export const HISTORY_DIR = path.join(ROOT, 'docs', 'screen-mapping-history')
export const MAPPING = path.join(HISTORY_DIR, 'stitch-screen-mapping.md')
export const MANIFEST = path.join(HISTORY_DIR, 'manifest.json')

/** 已核验的历史资料 SHA-256（Codex 2026-12-04 历史来源核验）。默认输入与它们不一致即失败。 */
export const HISTORICAL_SHA256 = Object.freeze({
  mapping: 'e135d53eb43ef4bd1300b3d496c0640caf99c42ee78fa177a4f6711ddcab84b1',
  manifest: '2d589b8a8aa729cf06565964f97ea38860ad1d2bf191a9bc7d34194796a8d6b8',
})

const DEFAULT_INPUTS = { mapping: MAPPING, manifest: MANIFEST }
const INPUT_LABELS = { mapping: '映射表', manifest: 'manifest 文件' }

const CLI_OPTIONS = { '--mapping': 'mapping', '--manifest': 'manifest' }
const USAGE =
  '用法：node scripts/verify_screen_mapping.mjs [--mapping <映射表.md>] [--manifest <manifest.json>]'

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

/**
 * 解析命令行：`--mapping <路径>`、`--manifest <路径>`（也接受 `--mapping=<路径>`）。
 * 未知参数、缺值、重复传参都抛错。
 */
export function parseCliArgs(argv) {
  const options = {}
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i]
    const equals = arg.indexOf('=')
    const name = equals === -1 ? arg : arg.slice(0, equals)
    // B1 返工：安全检查自有属性，不读取继承的 constructor/toString/__proto__
    if (!Object.hasOwn(CLI_OPTIONS, name)) {
      throw new Error(`未知参数「${arg}」。${USAGE}`)
    }
    const key = CLI_OPTIONS[name]
    if (key in options) throw new Error(`参数重复：${name}。${USAGE}`)
    const value = equals === -1 ? argv[i + 1] : arg.slice(equals + 1)
    if (value === undefined || value === '') throw new Error(`${name} 缺少文件路径。${USAGE}`)
    if (equals === -1) i += 1
    options[key] = value
  }
  return options
}

function sha256(bytes) {
  return createHash('sha256').update(bytes).digest('hex')
}

/** 把文件系统错误换成人能读的原因（带系统错误码）。 */
function describeFsError(error) {
  if (!error || typeof error !== 'object') return String(error)
  if (error.code === 'ENOENT') return '文件不存在（ENOENT）'
  if (error.code === 'EISDIR') return '是目录不是文件（EISDIR）'
  if (error.code === 'EACCES' || error.code === 'EPERM') return `没有读取权限（${error.code}）`
  return typeof error.code === 'string' ? `${error.code}：${error.message}` : error.message
}

/**
 * 读一个输入文件并算 SHA-256。`explicitPath` 为 undefined 时用仓库内的历史快照，并要求其
 * SHA-256 与已核验值一致；显式路径按当前工作目录解析（与 readFileSync 的口径相同），
 * 只报告散列、不做锁定。
 */
function loadInput(kind, explicitPath) {
  const isDefault = explicitPath === undefined
  const file = isDefault ? DEFAULT_INPUTS[kind] : path.resolve(explicitPath)
  let bytes
  try {
    bytes = readFileSync(file)
  } catch (error) {
    const hint = isDefault
      ? '默认输入是仓库内的历史快照，按脚本位置定位；要校验其它文件请用 --mapping / --manifest 显式指定'
      : `相对路径按当前工作目录「${process.cwd()}」解析`
    throw new Error(`${INPUT_LABELS[kind]}无法读取「${file}」：${describeFsError(error)}。${hint}`)
  }
  const digest = sha256(bytes)
  if (isDefault && digest !== HISTORICAL_SHA256[kind]) {
    throw new Error(
      `${INPUT_LABELS[kind]}与已核验的历史资料不一致：「${file}」的 sha256 是 ${digest}，期望 ${
        HISTORICAL_SHA256[kind]
      }；历史快照不得改写`,
    )
  }
  return { path: file, sha256: digest, text: bytes.toString('utf8'), historical: isDefault }
}

/** 取 manifest 的 `screens`；不是合法 JSON 或根不是对象时报出路径与原因。 */
function readScreens(input) {
  let manifest
  try {
    manifest = JSON.parse(input.text)
  } catch (error) {
    throw new Error(`${INPUT_LABELS.manifest}不是合法 JSON：「${input.path}」：${error.message}`)
  }
  if (manifest === null || typeof manifest !== 'object' || Array.isArray(manifest)) {
    const actual = manifest === null ? 'null' : Array.isArray(manifest) ? '数组' : typeof manifest
    throw new Error(`${INPUT_LABELS.manifest}的根应是对象：「${input.path}」实际是 ${actual}`)
  }
  return manifest.screens
}

function reportFailure(reason) {
  console.error(`FAIL  ${reason}`)
  console.error('[mapping] 1 项失败')
}

function scopeLine(inputs) {
  if (inputs.mapping.historical && inputs.manifest.historical) {
    return '[mapping] 范围：默认输入是历史快照（现版状态待复验）；结构 PASS 仅表示历史映射与来源清单匹配'
  }
  return '[mapping] 范围：结构 PASS 仅表示所给映射与来源清单匹配，不代表现版 93 屏实现已通过'
}

/**
 * 读文件 + 校验，并把结果打到 stdout/stderr。不带参数用历史快照（绑定 SHA）；
 * 显式传两个路径则按所给文件校验。返回 `{ code, rows, failures, inputs }`。
 */
export function runMappingCheck(mappingPath, manifestPath) {
  const inputs = {}
  let screens
  try {
    inputs.mapping = loadInput('mapping', mappingPath)
    inputs.manifest = loadInput('manifest', manifestPath)
    screens = readScreens(inputs.manifest)
  } catch (error) {
    const reason = error instanceof Error ? error.message : String(error)
    reportFailure(reason)
    return { code: 1, rows: [], failures: [reason], inputs }
  }

  console.log(`[mapping] mapping：${inputs.mapping.path}（sha256 ${inputs.mapping.sha256}）`)
  console.log(`[mapping] manifest：${inputs.manifest.path}（sha256 ${inputs.manifest.sha256}）`)

  if (!Array.isArray(screens) || screens.length !== 93) {
    const actual = Array.isArray(screens) ? screens.length : `非数组（${typeof screens}）`
    console.error(`[mapping] manifest 应含 93 屏，实际 ${actual}`)
    return { code: 1, rows: [], failures: ['manifest 屏数不是 93'], inputs }
  }

  const { rows, byId, failures } = validateMapping(inputs.mapping.text, screens)
  console.log(`[mapping] 编号行：${rows.length}；覆盖 ID：${byId.size}/93`)
  if (failures.length > 0) {
    for (const failure of failures) console.error(`FAIL  ${failure}`)
    console.error(`[mapping] ${failures.length} 项失败`)
    return { code: 1, rows, failures, inputs }
  }
  console.log('[mapping] PASS：01–93 连续无重复无缺号，标题与 manifest 逐项一致，判定列完整')
  console.log(scopeLine(inputs))
  return { code: 0, rows, failures, inputs }
}

// 入口判定：argv[1] 经符号链接指向本文件时也必须成立（例如 /tmp → /private/tmp 下的仓外副本）。
// 旧写法直接比对 path.resolve(argv[1]) 与 import.meta.url，Node 只对后者解析符号链接，
// 结果是主流程不跑、静默退 0——看起来像通过。写法与 fault-inject-check.mjs 的 isEntryMain 相同。
export function isEntryMain(argv1 = process.argv[1], metaUrl = import.meta.url) {
  if (!argv1) return false
  try {
    return metaUrl === pathToFileURL(realpathSync(argv1)).href
  } catch {
    try {
      return metaUrl === pathToFileURL(path.resolve(argv1)).href
    } catch {
      return false
    }
  }
}

if (isEntryMain()) {
  let code
  try {
    const options = parseCliArgs(process.argv.slice(2))
    code = runMappingCheck(options.mapping, options.manifest).code
  } catch (error) {
    reportFailure(error instanceof Error ? error.message : String(error))
    code = 1
  }
  process.exit(code)
}
