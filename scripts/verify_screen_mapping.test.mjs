/**
 * 93 屏映射校验的回归用例，分四组，彼此独立：
 *
 * 1. 纯解析（合成数据）：只用内存里生成的合成 93 行，证明解析器与校验器对五列、空字段、
 *    错误分隔符、越界、缺号、重复、标题不一致、manifest 屏数不符都会失败并指出行号与字段。
 *    合成数据只证明解析器，不是历史资料，也不是现版产品审查。
 * 2. 历史资料集成（绑定 SHA-256）：读仓库内的历史快照，每条用例先核对 SHA-256 与已核验值
 *    一致，再跑完整校验，并抽样 03/44/45/49 的原判定。
 * 3. 入口判定与命令行解析：纯函数。
 * 4. CLI 子进程：在非仓库 cwd 下用相对、绝对显式路径运行，覆盖成功与各失败分支。
 *
 * 文件顶层不读任何文件：导入时不会因缺输入而让整个文件无法收集。历史快照缺失或被改动时，
 * 第 2 组与以它为输入的 CLI 用例（它们要的就是真实历史文件）逐条失败并写明路径，
 * 其余用例照常运行，没有 skip。
 *
 * 为什么需要这一组：Task A 之前 `verify_screen_mapping.mjs` 只看每行的首尾，
 * 中间少一个分隔符（5 个数据列退化成 4 个）时 `cells.at(-2)` 仍能拿到一个非空串，
 * 校验会静默通过——映射是正式验收记录，缺列必须当场失败并指出行号与字段。
 *
 * 这里直接 import 脚本导出的纯函数，不复制一份解析逻辑（避免两套实现漂移），
 * 另加 CLI 端到端用例，确认注册命令仍是 exit 0 + `[mapping] PASS`。
 */
import { spawnSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import {
  copyFileSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  unlinkSync,
  writeFileSync,
} from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { afterEach, describe, expect, it } from 'vitest'
import {
  COLUMNS,
  HISTORY_DIR,
  HISTORICAL_SHA256,
  MAPPING,
  MANIFEST,
  isEntryMain,
  isMappingRow,
  parseCliArgs,
  parseMappingRows,
  runMappingCheck,
  splitRow,
  validateMapping,
} from './verify_screen_mapping.mjs'

// .mjs 在 Vitest 下 import.meta.url 是真实的 file: 地址，按测试文件自身位置定位仓库根，不依赖 cwd。
const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const SCRIPT = path.join(ROOT, 'scripts', 'verify_screen_mapping.mjs')
const HISTORY_RELATIVE = path.relative(ROOT, HISTORY_DIR)
const NEWLINE = '\n'
const SCREEN_COUNT = 93

const TEMP_PREFIX = 'ipcheck-mapping-'
const createdDirs = []

/** 临时目录的物理路径（macOS 上 tmpdir() 的 /var 是符号链接，统一用真实路径比较）。 */
function tempRoot() {
  return realpathSync(tmpdir())
}

/** 测试进程独占的临时目录（mkdtemp）；只有这里登记的目录会被清理。 */
function tempDir(label) {
  const dir = mkdtempSync(path.join(tempRoot(), `${TEMP_PREFIX}${label}-`))
  createdDirs.push(dir)
  return dir
}

afterEach(() => {
  for (const dir of createdDirs.splice(0)) {
    // 只清理本文件经 mkdtemp 建立的目录；前缀对不上就拒绝删除。
    if (!dir.startsWith(path.join(tempRoot(), TEMP_PREFIX))) {
      throw new Error(`拒绝清理不是本测试创建的目录：${dir}`)
    }
    rmSync(dir, { recursive: true, force: true })
    expect(existsSync(dir), `临时目录未清理：${dir}`).toBe(false)
  }
})

/** CLI 用例要求从非仓库 cwd 运行：临时目录若落在仓库里，这里直接失败。 */
function expectOutsideRepo(dir) {
  const relative = path.relative(realpathSync(ROOT), realpathSync(dir))
  const inside = relative === '' || (!relative.startsWith('..') && !path.isAbsolute(relative))
  expect(inside, `${dir} 不应位于仓库 ${ROOT} 内`).toBe(false)
}

function sha256(bytes) {
  return createHash('sha256').update(bytes).digest('hex')
}

// ---------- 合成数据（只证明解析器） ----------

const pad = (id) => String(id).padStart(2, '0')
const syntheticTitle = (id) => `合成屏 ${pad(id)}`

function syntheticRow(id) {
  return `| ${pad(id)} | ${syntheticTitle(id)} | 合成状态 | 合成页面 ${pad(id)} | ✅ |`
}

/** 93 行合成映射，列结构与真实映射表相同，内容全部是占位文字。 */
function syntheticDoc() {
  return [
    '# 合成映射（仅测试解析器）',
    '',
    '| ID | 标题 | 状态 | 产品 / 页面 | 判定 |',
    '| --- | --- | --- | --- | --- |',
    ...Array.from({ length: SCREEN_COUNT }, (_, i) => syntheticRow(i + 1)),
    '',
  ].join(NEWLINE)
}

/** 与合成映射逐项对应的 screens（只有校验用到的 title）。 */
function syntheticScreens() {
  return Array.from({ length: SCREEN_COUNT }, (_, i) => ({ seq: i + 1, id: pad(i + 1), title: syntheticTitle(i + 1) }))
}

/** 找到某个屏号所在行的下标（行号 = 下标 + 1）。 */
function rowIndexOf(doc, id) {
  const index = doc
    .split(NEWLINE)
    .findIndex((line) => isMappingRow(line) && splitRow(line)[1] === id)
  if (index < 0) throw new Error(`映射里找不到屏 ${id}`)
  return index
}

/** 把某行按 `from → to` 改写后返回整篇文档。 */
function rewriteRow(doc, id, from, to) {
  const lines = doc.split(NEWLINE)
  const index = rowIndexOf(doc, id)
  const next = lines[index].replace(from, to)
  if (next === lines[index]) throw new Error(`改写未命中：${from}`)
  lines[index] = next
  return { text: lines.join(NEWLINE), lineNo: index + 1 }
}

/** 删掉某屏所在行。 */
function withoutRow(doc, id) {
  const lines = doc.split(NEWLINE)
  const index = rowIndexOf(doc, id)
  lines.splice(index, 1)
  return { text: lines.join(NEWLINE), lineNo: index + 1 }
}

/** 把某行第 n 个数据列（0 起）清空，保持 5 列结构不变。 */
function emptyColumn(doc, id, columnIndex) {
  const lines = doc.split(NEWLINE)
  const index = rowIndexOf(doc, id)
  const cells = splitRow(lines[index])
  cells[columnIndex + 1] = ''
  lines[index] = `| ${cells.slice(1, -1).join(' | ')} |`
  return { text: lines.join(NEWLINE), lineNo: index + 1 }
}

/** 在静默 console 的情况下调用 runMappingCheck，收集 stdout / stderr。 */
function captureConsole(run) {
  const stdout = []
  const stderr = []
  const originalLog = console.log
  const originalError = console.error
  console.log = (message) => stdout.push(String(message))
  console.error = (message) => stderr.push(String(message))
  let result
  try {
    result = run()
  } finally {
    console.log = originalLog
    console.error = originalError
  }
  return { result, stdout, stderr }
}

// ---------- 历史快照 ----------

/** 读仓库内的历史快照字节，先核对与已核验的 SHA-256 一致。 */
function readHistorical(kind) {
  const file = kind === 'mapping' ? MAPPING : MANIFEST
  const bytes = readFileSync(file)
  expect(sha256(bytes), `${file} 应与已核验的历史资料（SHA-256）逐字节一致`).toBe(HISTORICAL_SHA256[kind])
  return bytes
}

/** 把历史快照原样复制到 `targetDir`，返回两个文件路径。 */
function copyHistoricalPair(targetDir) {
  mkdirSync(targetDir, { recursive: true })
  const mapping = path.join(targetDir, 'stitch-screen-mapping.md')
  const manifest = path.join(targetDir, 'manifest.json')
  writeFileSync(mapping, readHistorical('mapping'))
  writeFileSync(manifest, readHistorical('manifest'))
  return { mapping, manifest }
}

/** 在 `dir` 下写一对输入；manifest 可给对象或原始字符串（用来造损坏 JSON）。 */
function writePair(dir, { mapping, manifest }) {
  const mappingFile = path.join(dir, 'stitch-screen-mapping.md')
  const manifestFile = path.join(dir, 'manifest.json')
  writeFileSync(mappingFile, mapping)
  writeFileSync(manifestFile, typeof manifest === 'string' ? manifest : JSON.stringify(manifest))
  return { mapping: mappingFile, manifest: manifestFile }
}

// ---------- CLI ----------

/** 运行 CLI；`script` 默认是绝对路径，传相对路径时相对 `cwd` 解析。 */
function runCli(args, cwd, script = SCRIPT) {
  // 除「仓库根、不带参数」的注册命令外，CLI 用例都从非仓库 cwd 运行；cwd 落在仓库里即失败。
  if (realpathSync(cwd) !== realpathSync(ROOT)) expectOutsideRepo(cwd)
  return spawnSync(process.execPath, [script, ...args], { cwd, encoding: 'utf8' })
}

/** 从 stdout 取出 CLI 实际报告的输入路径与 SHA-256。 */
function printedInputs(stdout) {
  const entry = (label) => {
    const match = new RegExp(`^\\[mapping\\] ${label}：(.+?)（sha256 ([0-9a-f]{64})）$`, 'm').exec(stdout)
    if (!match) throw new Error(`stdout 里没有 ${label} 的路径与散列：${stdout}`)
    return { path: match[1], sha256: match[2] }
  }
  return { mapping: entry('mapping'), manifest: entry('manifest') }
}

/** 失败分支的共同断言：退出 1，输出里没有任何 PASS，也不是未捕获异常的堆栈。 */
function expectFailed(result) {
  expect(result.error).toBeUndefined()
  expect(result.status).toBe(1)
  expect(`${result.stdout}${result.stderr}`).not.toContain('PASS')
  expect(result.stderr).not.toMatch(/^\s+at /m)
}

describe('纯解析：合成 93 行（只证明解析器）', () => {
  it('合成 01–93 全通过，且每行仍是 5 个数据列', () => {
    const { rows, byId, failures } = validateMapping(syntheticDoc(), syntheticScreens())
    expect(failures).toEqual([])
    expect(rows).toHaveLength(SCREEN_COUNT)
    expect([...byId.keys()].sort((a, b) => a - b)).toEqual(
      Array.from({ length: SCREEN_COUNT }, (_, i) => i + 1),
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
    const doc = syntheticDoc()
    const { text, lineNo } = rewriteRow(doc, '03', ' | 合成状态 | ', ' 合成状态 | ')
    expect(splitRow(doc.split(NEWLINE)[lineNo - 1])).toHaveLength(7)
    expect(splitRow(text.split(NEWLINE)[lineNo - 1])).toHaveLength(6)

    const { rows, failures } = parseMappingRows(text)
    expect(failures).toHaveLength(1)
    expect(failures[0]).toContain(`第 ${lineNo} 行`)
    expect(failures[0]).toContain('字段「分隔符」')
    expect(failures[0]).toContain('实际 6 段')
    // 不静默放过：这一行不再进入 rows，屏 03 在整篇校验里因此还会报缺号。
    expect(rows.map((row) => row.id)).not.toContain(3)
    expect(validateMapping(text, syntheticScreens()).failures).toContain('缺号：屏 3')
  })

  it('多一个分隔符（5 列变 6 列）必须失败，并指出行号与实际段数', () => {
    const { text, lineNo } = rewriteRow(syntheticDoc(), '07', '| 合成状态 |', '| 合成状态 | 多出的一列 |')
    const { rows, failures } = parseMappingRows(text)
    expect(failures).toHaveLength(1)
    expect(failures[0]).toContain(`第 ${lineNo} 行`)
    expect(failures[0]).toContain('字段「分隔符」')
    expect(failures[0]).toContain('实际 8 段')
    expect(rows.map((row) => row.id)).not.toContain(7)
  })

  it('首尾分隔符外侧有内容必须失败，并指出行号', () => {
    const { text, lineNo } = rewriteRow(syntheticDoc(), '08', '| ✅ |', '| ✅ | 多余')
    const { failures } = parseMappingRows(text)
    expect(failures).toEqual([`第 ${lineNo} 行：字段「分隔符」——首尾分隔符两侧不应有内容`])
  })

  it.each([
    ['标题', 1, '第 2 个数据列'],
    ['状态', 2, '第 3 个数据列'],
    ['产品 / 页面', 3, '第 4 个数据列'],
    ['判定', 4, '第 5 个数据列'],
  ])('必填字段「%s」为空必须失败并指出行号与字段', (label, columnIndex, columnHint) => {
    const { text, lineNo } = emptyColumn(syntheticDoc(), '03', columnIndex)
    const { failures } = parseMappingRows(text)
    expect(failures).toHaveLength(1)
    expect(failures[0]).toContain(`第 ${lineNo} 行`)
    expect(failures[0]).toContain(`字段「${label}」`)
    expect(failures[0]).toContain(columnHint)
    expect(failures[0]).toContain('为空')
  })

  it('ID 列为空的行不算编号行：整篇校验以「缺号」失败，不会被放过', () => {
    const { text, lineNo } = emptyColumn(syntheticDoc(), '03', 0)
    expect(isMappingRow(text.split(NEWLINE)[lineNo - 1])).toBe(false)
    const { rows, failures } = validateMapping(text, syntheticScreens())
    expect(rows.map((row) => row.id)).not.toContain(3)
    expect(failures).toEqual(['缺号：屏 3'])
  })

  it.each([['00'], ['94']])('ID 越界（%s）仍按原口径报「编号非法」并带行号', (badId) => {
    const { text, lineNo } = rewriteRow(syntheticDoc(), '03', '| 03 |', `| ${badId} |`)
    const { failures } = parseMappingRows(text)
    expect(failures).toHaveLength(1)
    expect(failures[0]).toContain(`第 ${lineNo} 行编号非法`)
    expect(failures[0]).toContain(`"${badId}"`)
  })

  // 首屏、中间、末屏各删一次：缺号检查的循环两端也必须覆盖到。
  it.each([['01'], ['46'], ['93']])('缺号：删掉屏 %s 后报出缺的是哪一屏', (id) => {
    const { text } = withoutRow(syntheticDoc(), id)
    const { rows, failures } = validateMapping(text, syntheticScreens())
    expect(rows).toHaveLength(SCREEN_COUNT - 1)
    expect(failures).toEqual([`缺号：屏 ${Number(id)}`])
  })

  it('重复：同一屏号出现两次时报出两行的行号，被顶替的屏另报缺号', () => {
    const doc = syntheticDoc()
    const { text, lineNo } = rewriteRow(doc, '47', '| 47 |', '| 12 |')
    const firstLineNo = rowIndexOf(doc, '12') + 1
    const { failures } = validateMapping(text, syntheticScreens())
    expect(failures).toEqual([`屏 12 重复：第 ${firstLineNo} 行与第 ${lineNo} 行`, '缺号：屏 47'])
  })

  it('标题不一致：指出屏号与两侧标题', () => {
    const { text } = rewriteRow(syntheticDoc(), '21', '| 合成屏 21 |', '| 改过的标题 |')
    const { failures } = validateMapping(text, syntheticScreens())
    expect(failures).toEqual(['屏 21 标题不一致：映射「改过的标题」 vs manifest「合成屏 21」'])
  })

  it('manifest 屏数不对或 screens 不是数组时 runMappingCheck 返回 1', () => {
    const dir = tempDir('screens-')
    expectOutsideRepo(dir)
    const { mapping } = writePair(dir, { mapping: syntheticDoc(), manifest: { screens: syntheticScreens() } })
    const cases = [
      { name: '92 项', screens: syntheticScreens().slice(0, -1), actual: '92' },
      { name: '94 项', screens: [...syntheticScreens(), { id: '94', title: '多出的一屏' }], actual: '94' },
      { name: '空数组', screens: [], actual: '0' },
      { name: '没有 screens 字段', screens: undefined, actual: '非数组（undefined）' },
      { name: 'screens 是对象', screens: { length: 93 }, actual: '非数组（object）' },
    ]
    for (const testCase of cases) {
      const manifest = path.join(dir, `synthetic-manifest-${testCase.name}.json`)
      writeFileSync(manifest, JSON.stringify(testCase.screens === undefined ? {} : { screens: testCase.screens }))
      const { result, stdout, stderr } = captureConsole(() => runMappingCheck(mapping, manifest))
      expect(result.code, testCase.name).toBe(1)
      expect(result.failures, testCase.name).toEqual(['manifest 屏数不是 93'])
      expect(stderr.join(NEWLINE), testCase.name).toContain(
        `[mapping] manifest 应含 93 屏，实际 ${testCase.actual}`,
      )
      expect(stdout.join(NEWLINE), testCase.name).not.toContain('PASS')
    }
  })

  it('缺列时 runMappingCheck 返回 1 并打印行号与字段（错误路径）', () => {
    // 输入是测试自己的临时目录里的合成文件；仓库与历史快照一律不动。
    const dir = tempDir('broken-')
    expectOutsideRepo(dir)
    const lines = syntheticDoc().split(NEWLINE)
    const index = rowIndexOf(lines.join(NEWLINE), '03')
    lines[index] = lines[index].replace(' | 合成状态 | ', ' 合成状态 | ')
    const { mapping, manifest } = writePair(dir, {
      mapping: lines.join(NEWLINE),
      manifest: { screens: syntheticScreens() },
    })

    const { result, stderr } = captureConsole(() => runMappingCheck(mapping, manifest))
    expect(result.code).toBe(1)
    expect(result.failures.length).toBeGreaterThan(0)
    expect(stderr.some((entry) => entry.includes('字段「分隔符」'))).toBe(true)
    expect(stderr.some((entry) => entry.includes(`第 ${index + 1} 行`))).toBe(true)
    expect(stderr.some((entry) => entry.includes('项失败'))).toBe(true)
  })

  it('输入读不到时 runMappingCheck 返回 1、报告路径与原因，不抛未捕获异常', () => {
    const dir = tempDir('unreadable-')
    expectOutsideRepo(dir)
    const { mapping, manifest } = writePair(dir, {
      mapping: syntheticDoc(),
      manifest: '{ "screens": [ 不合法',
    })
    const missing = path.join(dir, 'absent.md')

    const missingMapping = captureConsole(() => runMappingCheck(missing, manifest))
    expect(missingMapping.result.code).toBe(1)
    expect(missingMapping.stderr.join(NEWLINE)).toContain(`映射表无法读取「${missing}」：文件不存在（ENOENT）`)

    expect(missingMapping.result.inputs).toEqual({})

    const brokenManifest = captureConsole(() => runMappingCheck(mapping, manifest))
    expect(brokenManifest.result.code).toBe(1)
    expect(brokenManifest.stderr.join(NEWLINE)).toContain(`FAIL  manifest 文件不是合法 JSON：「${manifest}」`)
    // 两个文件都已读到，只是 manifest 解析不了。
    expect(Object.keys(brokenManifest.result.inputs)).toEqual(['mapping', 'manifest'])
    expect(`${brokenManifest.stdout.join()}${brokenManifest.stderr.join()}`).not.toContain('PASS')

    const rootIsArray = path.join(dir, 'root-is-array.json')
    writeFileSync(rootIsArray, '[]')
    const notObject = captureConsole(() => runMappingCheck(mapping, rootIsArray))
    expect(notObject.result.code).toBe(1)
    expect(notObject.stderr.join(NEWLINE)).toContain(`FAIL  manifest 文件的根应是对象：「${rootIsArray}」实际是 数组`)
  })

  it('runMappingCheck 返回实际读取文件的 SHA-256，与独立计算一致；显式路径不绑定历史值', () => {
    const dir = tempDir('hash-')
    const { mapping, manifest } = writePair(dir, {
      mapping: syntheticDoc(),
      manifest: { screens: syntheticScreens() },
    })
    const { result, stdout } = captureConsole(() => runMappingCheck(mapping, manifest))
    expect(result.code).toBe(0)
    expect(result.inputs.mapping.path).toBe(mapping)
    expect(result.inputs.mapping.sha256).toBe(sha256(readFileSync(mapping)))
    expect(result.inputs.mapping.historical).toBe(false)
    expect(result.inputs.manifest.path).toBe(manifest)
    expect(result.inputs.manifest.sha256).toBe(sha256(readFileSync(manifest)))
    expect(result.inputs.manifest.historical).toBe(false)
    // 合成输入与历史散列不同也能通过：显式路径不做锁定，但范围说明必须写明不代表现版通过。
    expect(result.inputs.mapping.sha256).not.toBe(HISTORICAL_SHA256.mapping)
    expect(stdout.join(NEWLINE)).toContain('不代表现版 93 屏实现已通过')
    expect(stdout.join(NEWLINE)).not.toContain('历史快照')
  })
})

describe('历史资料集成（仓库内历史快照，绑定 SHA-256）', () => {
  // 在用例内部读取（不放 beforeAll）：快照缺失时失败落在具体用例上并带出路径，
  // 不会让整组被报成套件错误，其它组照常运行。
  function loadHistorical() {
    const mapping = readFileSync(MAPPING)
    const manifest = readFileSync(MANIFEST)
    return { mapping, manifest, doc: mapping.toString('utf8'), screens: JSON.parse(manifest.toString('utf8')).screens }
  }

  /** 结构结论只在字节与已核验历史资料一致时才成立：每条用例先过这一关。 */
  function expectBound(historical) {
    expect(sha256(historical.mapping), `映射快照被改动：${MAPPING}`).toBe(HISTORICAL_SHA256.mapping)
    expect(sha256(historical.manifest), `manifest 快照被改动：${MANIFEST}`).toBe(HISTORICAL_SHA256.manifest)
  }

  it('两份快照与已核验的历史资料逐字节一致（SHA-256）', () => {
    expectBound(loadHistorical())
  })

  it('历史 01–93 全通过，且仍是 5 个数据列', () => {
    const historical = loadHistorical()
    expectBound(historical)
    const { rows, byId, failures } = validateMapping(historical.doc, historical.screens)
    expect(failures).toEqual([])
    expect(rows).toHaveLength(SCREEN_COUNT)
    expect([...byId.keys()].sort((a, b) => a - b)).toEqual(
      Array.from({ length: SCREEN_COUNT }, (_, i) => i + 1),
    )
    for (const row of rows) {
      expect(
        COLUMNS.every((column) => row[column] !== ''),
        `屏 ${row.id} 有空列`,
      ).toBe(true)
    }
  })

  it('判定语义未被严格解析改动（抽样：屏 03 ✅、45 🟡 带缺口、44 ✅ 带限定语）', () => {
    // 这些是历史映射里的原判定记录，只证明解析器原样保留该列；不是本仓库现版的结论。
    const historical = loadHistorical()
    expectBound(historical)
    const { rows } = parseMappingRows(historical.doc)
    const byId = new Map(rows.map((row) => [row.id, row]))
    expect(byId.get(3)?.title).toBe('首检引导-第1步')
    expect(byId.get(3)?.verdict).toBe('✅')
    expect(byId.get(45)?.verdict).toContain('🟡')
    expect(byId.get(45)?.verdict).toContain('等价能力已实现，未做右键浮层')
    expect(byId.get(44)?.verdict).toContain('✅（以内嵌表单实现，非独立模态）')
    expect(byId.get(49)?.verdict).toContain('✅（诊断包仍缺）')
  })
})

describe('入口判定与命令行解析', () => {
  it('argv[1] 是本文件（含经符号链接）才算直接执行；其它情况一律 false', () => {
    const dir = tempDir('entry-')
    const link = path.join(dir, 'linked-scripts')
    symlinkSync(path.dirname(SCRIPT), link, process.platform === 'win32' ? 'junction' : 'dir')
    try {
      expect(isEntryMain(SCRIPT)).toBe(true)
      expect(isEntryMain(path.join(link, 'verify_screen_mapping.mjs'))).toBe(true)
      expect(isEntryMain(path.join(dir, 'absent.mjs'))).toBe(false)
      expect(isEntryMain(undefined)).toBe(false)
      expect(isEntryMain(SCRIPT, 'file:///elsewhere/verify_screen_mapping.mjs')).toBe(false)
    } finally {
      unlinkSync(link)
    }
  })

  it('显式路径与等号写法都能解析', () => {
    expect(parseCliArgs([])).toEqual({})
    expect(parseCliArgs(['--mapping', 'a.md', '--manifest', 'b.json'])).toEqual({
      mapping: 'a.md',
      manifest: 'b.json',
    })
    expect(parseCliArgs(['--manifest=b.json', '--mapping=a.md'])).toEqual({ mapping: 'a.md', manifest: 'b.json' })
  })

  it.each([
    [['--bogus'], '未知参数「--bogus」'],
    [['--mapping'], '--mapping 缺少文件路径'],
    [['--manifest='], '--manifest 缺少文件路径'],
    [['--mapping', 'a.md', '--mapping', 'b.md'], '参数重复：--mapping'],
  ])('参数 %j 报「%s」', (argv, reason) => {
    expect(() => parseCliArgs(argv)).toThrow(reason)
    expect(() => parseCliArgs(argv)).toThrow('用法：node scripts/verify_screen_mapping.mjs')
  })

  // B1 返工：原型链污染回归（旧码误接受继承属性 constructor/toString/__proto__）
  it.each([
    ['constructor'],
    ['toString'],
    ['__proto__'],
  ])('原型继承属性「%s」必须作为未知参数拒绝', (protoKey) => {
    expect(() => parseCliArgs([protoKey, 'ignored'])).toThrow('未知参数')
    expect(() => parseCliArgs([protoKey, 'ignored'])).toThrow('用法：node scripts/verify_screen_mapping.mjs')
  })
})

describe('CLI 子进程（非仓库 cwd，相对 / 绝对显式路径）', () => {
  it('注册命令仍可用：node scripts/verify_screen_mapping.mjs 退出 0 且输出 PASS', () => {
    const result = runCli([], ROOT, path.relative(ROOT, SCRIPT))
    expect(result.error).toBeUndefined()
    expect(result.status).toBe(0)
    expect(result.stdout).toContain('[mapping] 编号行：93；覆盖 ID：93/93')
    expect(result.stdout).toContain('[mapping] PASS')
    expect(result.stderr).toBe('')
    // 默认输入是历史快照：报出与已核验值一致的散列，并写明不代表现版通过。
    expect(printedInputs(result.stdout)).toEqual({
      mapping: { path: MAPPING, sha256: HISTORICAL_SHA256.mapping },
      manifest: { path: MANIFEST, sha256: HISTORICAL_SHA256.manifest },
    })
    expect(result.stdout).toContain('历史快照（现版状态待复验）')
    expect(result.stdout).toContain('结构 PASS 仅表示历史映射与来源清单匹配')
  })

  it('非仓库 cwd + 相对路径：真实历史文件按结构规则通过，输出与实际读取的文件、SHA 相符', () => {
    const dir = tempDir('cli-relative-')
    expectOutsideRepo(dir)
    copyHistoricalPair(path.join(dir, 'history'))
    const result = runCli(
      ['--mapping', './history/stitch-screen-mapping.md', '--manifest', 'history/manifest.json'],
      dir,
    )
    expect(result.status).toBe(0)
    expect(result.stdout).toContain('[mapping] 编号行：93；覆盖 ID：93/93')
    expect(result.stdout).toContain('[mapping] PASS')
    expect(result.stderr).toBe('')

    const printed = printedInputs(result.stdout)
    expect(realpathSync(printed.mapping.path)).toBe(realpathSync(path.join(dir, 'history', 'stitch-screen-mapping.md')))
    expect(realpathSync(printed.manifest.path)).toBe(realpathSync(path.join(dir, 'history', 'manifest.json')))
    expect(printed.mapping.sha256).toBe(sha256(readFileSync(path.join(dir, 'history', 'stitch-screen-mapping.md'))))
    expect(printed.manifest.sha256).toBe(sha256(readFileSync(path.join(dir, 'history', 'manifest.json'))))
    expect(printed.mapping.sha256).toBe(HISTORICAL_SHA256.mapping)
    expect(printed.manifest.sha256).toBe(HISTORICAL_SHA256.manifest)
    // 显式路径不称为历史快照，但同样写明范围。
    expect(result.stdout).toContain('不代表现版 93 屏实现已通过')
  })

  it('非仓库 cwd + 绝对路径（含 --manifest= 写法）同样通过', () => {
    const dir = tempDir('cli-absolute-')
    const elsewhere = path.join(dir, 'elsewhere')
    mkdirSync(elsewhere)
    const pair = copyHistoricalPair(path.join(dir, 'history'))
    const result = runCli([`--mapping=${pair.mapping}`, '--manifest', pair.manifest], elsewhere)
    expect(result.status).toBe(0)
    expect(result.stdout).toContain('[mapping] PASS')
    expect(result.stderr).toBe('')
    expect(printedInputs(result.stdout)).toEqual({
      mapping: { path: pair.mapping, sha256: HISTORICAL_SHA256.mapping },
      manifest: { path: pair.manifest, sha256: HISTORICAL_SHA256.manifest },
    })
  })

  it('缺 mapping：退出 1，报出缺失路径与原因，无 PASS', () => {
    const dir = tempDir('cli-no-mapping-')
    const { manifest } = copyHistoricalPair(path.join(dir, 'history'))
    const result = runCli(['--mapping', './absent.md', '--manifest', manifest], dir)
    expectFailed(result)
    expect(result.stdout).toBe('')
    expect(result.stderr).toContain(
      `FAIL  映射表无法读取「${path.join(dir, 'absent.md')}」：文件不存在（ENOENT）`,
    )
    expect(result.stderr).toContain(`相对路径按当前工作目录「${realpathSync(dir)}」解析`)
    expect(result.stderr).toContain('[mapping] 1 项失败')
  })

  it('缺 manifest：退出 1，报出缺失路径与原因，无 PASS', () => {
    const dir = tempDir('cli-no-manifest-')
    const { mapping } = copyHistoricalPair(path.join(dir, 'history'))
    const result = runCli(['--mapping', mapping, '--manifest', './absent.json'], dir)
    expectFailed(result)
    expect(result.stdout).toBe('')
    expect(result.stderr).toContain(
      `FAIL  manifest 文件无法读取「${path.join(dir, 'absent.json')}」：文件不存在（ENOENT）`,
    )
  })

  it('manifest JSON 损坏：退出 1，报出文件与解析原因，无 PASS', () => {
    const dir = tempDir('cli-bad-json-')
    const doc = readHistorical('mapping').toString('utf8')
    const raw = readHistorical('manifest').toString('utf8')
    const { mapping, manifest } = writePair(dir, {
      mapping: doc,
      manifest: `${raw.slice(0, Math.floor(raw.length / 2))}{"screens": [}`,
    })
    const result = runCli(['--mapping', mapping, '--manifest', manifest], dir)
    expectFailed(result)
    expect(result.stdout).toBe('')
    expect(result.stderr).toContain(`FAIL  manifest 文件不是合法 JSON：「${manifest}」`)
    expect(result.stderr).toContain('[mapping] 1 项失败')
  })

  it('标题冲突：退出 1，FAIL 行指出屏号与两侧标题，无 PASS', () => {
    const dir = tempDir('cli-title-')
    const doc = readHistorical('mapping').toString('utf8')
    const screens = JSON.parse(readHistorical('manifest').toString('utf8')).screens
    const { text } = rewriteRow(doc, '03', '| 首检引导-第1步 |', '| 改过的标题 |')
    const { mapping, manifest } = writePair(dir, { mapping: text, manifest: { screens } })
    const result = runCli(['--mapping', mapping, '--manifest', manifest], dir)
    expectFailed(result)
    expect(result.stdout).toContain('[mapping] 编号行：93；覆盖 ID：93/93')
    expect(result.stderr).toContain('FAIL  屏 3 标题不一致：映射「改过的标题」 vs manifest「首检引导-第1步」')
    expect(result.stderr).toContain('[mapping] 1 项失败')
  })

  it('字段冲突（判定列为空）：退出 1，FAIL 行指出行号与字段，无 PASS', () => {
    const dir = tempDir('cli-field-')
    const doc = readHistorical('mapping').toString('utf8')
    const screens = JSON.parse(readHistorical('manifest').toString('utf8')).screens
    const { text, lineNo } = emptyColumn(doc, '03', 4)
    const { mapping, manifest } = writePair(dir, { mapping: text, manifest: { screens } })
    const result = runCli(['--mapping', mapping, '--manifest', manifest], dir)
    expectFailed(result)
    expect(result.stderr).toContain(`FAIL  第 ${lineNo} 行：字段「判定」（第 5 个数据列）为空`)
    // 坏行不计入编号行，所以屏 3 同时报缺号——两项失败。
    expect(result.stderr).toContain('FAIL  缺号：屏 3')
    expect(result.stderr).toContain('[mapping] 2 项失败')
  })

  it('manifest 不是 93 项：退出 1，无 PASS', () => {
    const dir = tempDir('cli-screens-')
    const doc = readHistorical('mapping').toString('utf8')
    const screens = JSON.parse(readHistorical('manifest').toString('utf8')).screens.slice(0, -1)
    const { mapping, manifest } = writePair(dir, { mapping: doc, manifest: { screens } })
    const result = runCli(['--mapping', mapping, '--manifest', manifest], dir)
    expectFailed(result)
    expect(result.stderr).toContain('[mapping] manifest 应含 93 屏，实际 92')
  })

  it.each([
    [['--bogus', 'x.md'], '未知参数「--bogus」'],
    [['--mapping'], '--mapping 缺少文件路径'],
    // B1 返工：原型链污染回归（旧码误接受继承属性 constructor/toString/__proto__）
    [['constructor', 'ignored'], '未知参数「constructor」'],
    [['toString', 'ignored'], '未知参数「toString」'],
    [['__proto__', 'ignored'], '未知参数「__proto__」'],
  ])('参数错误 %j：退出 1 并给出用法，无 PASS', (argv, reason) => {
    const result = runCli(argv, tempDir('cli-usage-'))
    expectFailed(result)
    expect(result.stdout).toBe('')
    expect(result.stderr).toContain(`FAIL  ${reason}`)
    expect(result.stderr).toContain('用法：node scripts/verify_screen_mapping.mjs')
  })

  it('经符号链接路径调用时仍执行校验（不因入口判定失败而静默退 0）', () => {
    const dir = tempDir('cli-symlink-')
    const link = path.join(dir, 'repo-link')
    symlinkSync(ROOT, link, process.platform === 'win32' ? 'junction' : 'dir')
    try {
      // 仓外副本常经 /tmp 这类符号链接访问；旧判定在这里不跑校验、无输出、退出 0。
      const result = runCli([], dir, path.join('repo-link', 'scripts', 'verify_screen_mapping.mjs'))
      expect(result.status).toBe(0)
      expect(result.stdout).toContain('[mapping] PASS')
      expect(printedInputs(result.stdout)).toEqual({
        mapping: { path: MAPPING, sha256: HISTORICAL_SHA256.mapping },
        manifest: { path: MANIFEST, sha256: HISTORICAL_SHA256.manifest },
      })
    } finally {
      // 先摘掉指向仓库的链接，再由 afterEach 清理临时目录。
      unlinkSync(link)
    }
  })

  function makeSkeleton(dir, { withHistory = true } = {}) {
    const repo = path.join(dir, 'repo')
    const elsewhere = path.join(dir, 'elsewhere')
    mkdirSync(path.join(repo, 'scripts'), { recursive: true })
    mkdirSync(elsewhere, { recursive: true })
    copyFileSync(SCRIPT, path.join(repo, 'scripts', 'verify_screen_mapping.mjs'))
    const history = path.join(repo, HISTORY_RELATIVE)
    if (withHistory) copyHistoricalPair(history)
    return { repo, elsewhere, history, script: path.join('..', 'repo', 'scripts', 'verify_screen_mapping.mjs') }
  }

  it('只带脚本与历史快照的独立目录：不带参数即可复现，不依赖仓库外目录或当前目录', () => {
    const dir = tempDir('cli-skeleton-')
    expectOutsideRepo(dir)
    const skeleton = makeSkeleton(dir)
    const result = runCli([], skeleton.elsewhere, skeleton.script)
    expect(result.status).toBe(0)
    expect(result.stdout).toContain('[mapping] 编号行：93；覆盖 ID：93/93')
    expect(result.stdout).toContain('[mapping] PASS')
    expect(result.stderr).toBe('')
    expect(printedInputs(result.stdout)).toEqual({
      mapping: { path: path.join(skeleton.history, 'stitch-screen-mapping.md'), sha256: HISTORICAL_SHA256.mapping },
      manifest: { path: path.join(skeleton.history, 'manifest.json'), sha256: HISTORICAL_SHA256.manifest },
    })
    expect(result.stdout).toContain('历史快照（现版状态待复验）')
  })

  it('历史快照被改写一个字符：默认运行退出 1，报出实际与期望 SHA-256，无 PASS', () => {
    const dir = tempDir('cli-drift-')
    const skeleton = makeSkeleton(dir)
    const file = path.join(skeleton.history, 'stitch-screen-mapping.md')
    const doc = readFileSync(file, 'utf8')
    // 把屏 03 的历史判定 ✅ 改成 ❌：结构仍然合法，只有与已核验散列的比对能发现。
    const { text } = rewriteRow(doc, '03', '| ✅ |', '| ❌ |')
    expect(text).not.toBe(doc)
    writeFileSync(file, text)

    const result = runCli([], skeleton.elsewhere, skeleton.script)
    expectFailed(result)
    expect(result.stdout).toBe('')
    expect(result.stderr).toContain(
      `FAIL  映射表与已核验的历史资料不一致：「${file}」的 sha256 是 ${sha256(Buffer.from(text))}，期望 ${HISTORICAL_SHA256.mapping}`,
    )
    expect(result.stderr).toContain('历史快照不得改写')
  })

  it('历史快照缺失：默认运行退出 1，报出缺失路径与原因，不是未捕获异常', () => {
    const dir = tempDir('cli-no-history-')
    const skeleton = makeSkeleton(dir, { withHistory: false })
    const withoutBoth = runCli([], skeleton.elsewhere, skeleton.script)
    expectFailed(withoutBoth)
    expect(withoutBoth.stdout).toBe('')
    expect(withoutBoth.stderr).toContain(
      `FAIL  映射表无法读取「${path.join(skeleton.history, 'stitch-screen-mapping.md')}」：文件不存在（ENOENT）`,
    )
    expect(withoutBoth.stderr).toContain('默认输入是仓库内的历史快照')

    copyHistoricalPair(skeleton.history)
    rmSync(path.join(skeleton.history, 'manifest.json'))
    const withoutManifest = runCli([], skeleton.elsewhere, skeleton.script)
    expectFailed(withoutManifest)
    expect(withoutManifest.stderr).toContain(
      `FAIL  manifest 文件无法读取「${path.join(skeleton.history, 'manifest.json')}」：文件不存在（ENOENT）`,
    )
  })
})
