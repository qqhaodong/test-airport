/**
 * Task 10 attempt2（Qoder revise P2/P3）：qa_package 的可测纯逻辑。
 * 从 scripts/qa_package.mjs 抽出，便于 vitest 覆盖（脚本本体有副作用，
 * 不适合被测试 import）。
 */

import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { lstatSync, readFileSync, readdirSync, realpathSync } from 'node:fs'
import path from 'node:path'

/** 合法的 --arch 取值。 */
export const ARCH_CHOICES = ['arm64', 'amd64', 'both']

/**
 * 解析 --arch 参数：等号与空格两种形式都显式支持；未知值或缺参数直接抛错，
 * 不再静默当作 both（此前 `--arch arm64` 会被忽略成 both，单架构打包意图落空）。
 */
export function parseArchArgs(argv) {
  for (let i = 0; i < argv.length; i += 1) {
    const arg = argv[i]
    if (arg === '--arch') {
      const value = argv[i + 1]
      if (value === undefined || value.startsWith('--')) {
        throw new Error('--arch 缺少参数：用法 --arch arm64|amd64|both')
      }
      if (!ARCH_CHOICES.includes(value)) {
        throw new Error(`未知的 --arch 值「${value}」：只支持 arm64|amd64|both`)
      }
      return value
    }
    if (arg.startsWith('--arch=')) {
      const value = arg.slice('--arch='.length)
      if (!ARCH_CHOICES.includes(value)) {
        throw new Error(`未知的 --arch 值「${value}」：只支持 arm64|amd64|both`)
      }
      return value
    }
  }
  return 'both'
}

/**
 * file(1) 输出与目标 Go 架构的 fail-closed 判定：
 * arm64 ↔ 输出含 "arm64"；amd64 ↔ 输出含 "x86_64"。
 * 无法判定（空输出/非 Mach-O 文本）一律 false——宁可停止打包，
 * 也不静默产出错架构 bundle。
 */
export function machoArchMatches(fileOutput, goArch) {
  if (typeof fileOutput !== 'string' || fileOutput === '') return false
  if (!fileOutput.includes('Mach-O')) return false
  if (goArch === 'arm64') return fileOutput.includes('arm64')
  if (goArch === 'amd64') return fileOutput.includes('x86_64')
  return false
}

/**
 * 校验 RUNTIME-NOTICE.txt 的真实文本：必须同时写明
 * ①x64 运行时回退方式（IPCHECK_QA_ELECTRON）；②未签名/不用于分发的限制。
 * 此前 amd64 限制检查硬编码 true 自证，现在必须读文件断言。
 */
export function assertNoticeText(notice) {
  if (typeof notice !== 'string' || !notice.includes('IPCHECK_QA_ELECTRON')) {
    throw new Error('RUNTIME-NOTICE.txt 缺少 x64 运行时回退说明（IPCHECK_QA_ELECTRON）')
  }
  if (!notice.includes('未签名')) {
    throw new Error('RUNTIME-NOTICE.txt 缺少未签名限制声明')
  }
  if (!/不用于分发|不可公开分发|仅用于本机 QA/.test(notice)) {
    throw new Error('RUNTIME-NOTICE.txt 缺少「不用于分发 / 仅用于本机 QA」声明')
  }
}

/**
 * QA 包的应用版本：`desktop/package.json` 的 `version` 是两架构应用顶层
 * `CFBundleShortVersionString` / `CFBundleVersion` 与 qa-manifest 的唯一来源。
 *
 * 只接受三段纯数字（macOS 对这两个字段的要求）。缺字段、不是字符串、带预发布 /
 * 构建后缀或段数不符一律抛错：宁可停止打包，也不产出标着别的版本的包。这里不扩展
 * 到预发布版编号规则。出错信息只带 version 本身的值，不回显文件其它内容。
 *
 * @param {string} packageJsonText desktop/package.json 的内容
 * @param {string} [source] 出错时指明来源
 * @returns {string}
 */
export function resolveAppVersion(packageJsonText, source = 'desktop/package.json') {
  let parsed
  try {
    parsed = JSON.parse(packageJsonText)
  } catch {
    throw new Error(`${source} 不是合法 JSON，读不到 version`)
  }
  const version = parsed !== null && typeof parsed === 'object' ? parsed.version : undefined
  if (typeof version !== 'string' || !/^\d+\.\d+\.\d+$/.test(version)) {
    throw new Error(
      `${source} 的 version 不可用：「${String(version)}」，期望三段纯数字（如 0.1.0）`,
    )
  }
  return version
}

// ---------- Info.plist 顶层 dict 的结构化读写 ----------
// 旧实现在整份 XML 文本上用正则找 `<key>K</key><string>…</string>`，不区分顶层 dict 与嵌套
// dict：顶层缺键而嵌套里有同名键时，会把嵌套的值改掉并照常返回；顶层与嵌套同名时又误报重复。
// 现在先按 XML 结构解析出**顶层 dict 的直接条目**，只对这些条目做唯一性与类型校验和替换，
// 嵌套内容与其它字节原样保留。值写入前做 XML 转义，写完再解析一遍核对。

/** XML 预定义实体。 */
const XML_ENTITIES = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'" }
const ENTITY_PATTERN = /&(#[0-9]+|#x[0-9a-fA-F]+|[A-Za-z][A-Za-z0-9]*);/g

/** XML 不允许的控制字符：字符码 0–31 里除制表（9）、换行（10）、回车（13）之外。 */
function hasXmlInvalidChar(value) {
  for (const char of value) {
    const code = char.codePointAt(0)
    if (code < 0x20 && code !== 0x09 && code !== 0x0a && code !== 0x0d) return true
  }
  return false
}

/**
 * 把 XML 文本切成标记。元素标签带名字与起止位置；其间的文本、注释、XML 声明、DOCTYPE、
 * CDATA 各成一种标记。认不出的 `<` 形态直接抛错，不做猜测性修复。
 */
function lexXml(xml) {
  const tokens = []
  let index = 0
  while (index < xml.length) {
    const lt = xml.indexOf('<', index)
    if (lt === -1) {
      tokens.push({ kind: 'text', start: index, end: xml.length, text: xml.slice(index) })
      break
    }
    if (lt > index) tokens.push({ kind: 'text', start: index, end: lt, text: xml.slice(index, lt) })
    index = lt
    const pushUntil = (marker, kind, label, from) => {
      const end = xml.indexOf(marker, from)
      if (end === -1) throw new Error(`Info.plist 的${label}没有结束（位置 ${index}）`)
      tokens.push({ kind, start: index, end: end + marker.length })
      return end + marker.length
    }
    if (xml.startsWith('<!--', index)) {
      index = pushUntil('-->', 'comment', '注释', index + 4)
    } else if (xml.startsWith('<?', index)) {
      index = pushUntil('?>', 'prolog', '处理指令', index + 2)
    } else if (xml.startsWith('<![CDATA[', index)) {
      index = pushUntil(']]>', 'cdata', 'CDATA 段', index + 9)
    } else if (/^<!doctype/i.test(xml.slice(index, index + 9))) {
      const end = xml.indexOf('>', index)
      if (end === -1 || xml.slice(index, end).includes('[')) {
        throw new Error('Info.plist 的 DOCTYPE 没有结束或带内部子集，无法可靠定位结构')
      }
      tokens.push({ kind: 'doctype', start: index, end: end + 1 })
      index = end + 1
    } else {
      const tag = /^(<\/?)([A-Za-z_][A-Za-z0-9_.:-]*)(?:\s+[A-Za-z_][A-Za-z0-9_.:-]*(?:\s*=\s*(?:"[^"]*"|'[^']*'))?)*\s*(\/?)>/.exec(
        xml.slice(index, index + 4096),
      )
      if (!tag) throw new Error(`无法识别 Info.plist 里的 XML 结构（位置 ${index}）`)
      tokens.push({
        kind: tag[3] ? 'empty' : tag[1] === '</' ? 'close' : 'open',
        name: tag[2],
        start: index,
        end: index + tag[0].length,
      })
      index += tag[0].length
    }
  }
  return tokens
}

function describeToken(token) {
  if (!token) return '文件结束'
  if (token.kind === 'text') return '文本'
  if (token.name) return token.kind === 'close' ? `</${token.name}>` : token.kind === 'empty' ? `<${token.name}/>` : `<${token.name}>`
  return { comment: '注释', prolog: '处理指令', doctype: 'DOCTYPE', cdata: 'CDATA 段' }[token.kind] ?? token.kind
}

/** 元素之间只允许空白、注释、XML 声明与 DOCTYPE。返回第一个元素标签的下标。 */
function skipFiller(tokens, index, where) {
  let i = index
  while (i < tokens.length) {
    const token = tokens[i]
    if (token.kind === 'comment' || token.kind === 'prolog' || token.kind === 'doctype') {
      i += 1
    } else if (token.kind === 'text' && /^[\s\uFEFF]*$/.test(token.text)) {
      i += 1
    } else if (token.kind === 'text' || token.kind === 'cdata') {
      throw new Error(`Info.plist 的元素之间有非空白内容（${where}，位置 ${token.start}）`)
    } else {
      break
    }
  }
  return i
}

/** 从值元素的起始标签找到它的结束标签，顺带核对嵌套标签的配对；返回结束标签的下标。 */
function matchElement(tokens, openIndex) {
  const open = tokens[openIndex]
  if (open.kind === 'empty') return openIndex
  const stack = [open.name]
  for (let i = openIndex + 1; i < tokens.length; i += 1) {
    const token = tokens[i]
    if (token.kind === 'open') {
      stack.push(token.name)
    } else if (token.kind === 'close') {
      const pending = stack.pop()
      if (pending !== token.name) {
        throw new Error(`Info.plist 的标签不配对：<${pending}> 对上了 </${token.name}>（位置 ${token.start}）`)
      }
      if (stack.length === 0) return i
    }
  }
  throw new Error(`Info.plist 不完整：<${open.name}> 没有结束标签`)
}

/** 解码元素文本里的 XML 实体。有解不了的实体或裸露的 `&` 就抛错，不带着不确定的键名往下走。 */
function decodeXmlText(text) {
  if (!text.includes('&')) return text
  if (text.replace(ENTITY_PATTERN, '').includes('&')) {
    throw new Error('Info.plist 的键名里有裸露的 &，不是合法 XML')
  }
  return text.replace(ENTITY_PATTERN, (whole, body) => {
    if (body.startsWith('#x') || body.startsWith('#X')) return codePoint(body.slice(2), 16, whole)
    if (body.startsWith('#')) return codePoint(body.slice(1), 10, whole)
    if (!Object.hasOwn(XML_ENTITIES, body)) throw new Error(`Info.plist 的键名里有无法识别的实体「${whole}」`)
    return XML_ENTITIES[body]
  })
}

function codePoint(digits, radix, whole) {
  const value = Number.parseInt(digits, radix)
  // 代理区与超出 Unicode 范围的码点不能出现在 XML 里。
  if (!/^[0-9a-fA-F]+$/.test(digits) || value > 0x10ffff || (value >= 0xd800 && value <= 0xdfff)) {
    throw new Error(`Info.plist 的键名里有非法字符引用「${whole}」`)
  }
  return String.fromCodePoint(value)
}

/** 写入 XML 文本前转义；含 XML 不允许的控制字符时抛错。 */
function escapeXmlText(value) {
  if (typeof value !== 'string' || hasXmlInvalidChar(value)) {
    throw new Error('写入 Info.plist 的值不是可用的字符串')
  }
  return value.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
}

/**
 * 解析 plist，返回**顶层 dict 的直接条目**：键名（已解码 XML 实体）、值元素类型，以及值在
 * 源文本里的位置区间。嵌套 dict / array 里的键不算条目。结构不是「plist → 单个 dict」，
 * 或条目不是「key + 一个值元素」时抛错。
 *
 * @param {string} plist
 * @returns {{ key: string, valueType: string, valueStart: number, valueEnd: number, innerStart: number, innerEnd: number, selfClosing: boolean, hasChildElements: boolean }[]}
 */
export function readTopLevelEntries(plist) {
  const tokens = lexXml(plist)
  let i = skipFiller(tokens, 0, '文件开头')
  const root = tokens[i]
  if (!root || root.kind !== 'open' || root.name !== 'plist') {
    throw new Error(`Info.plist 的根元素应是 <plist>，实际 ${describeToken(root)}`)
  }
  i = skipFiller(tokens, i + 1, '<plist> 内')
  const dict = tokens[i]
  if (!dict || dict.kind !== 'open' || dict.name !== 'dict') {
    throw new Error(`Info.plist 的 <plist> 下应是单个 <dict>，实际 ${describeToken(dict)}`)
  }

  const entries = []
  i += 1
  for (;;) {
    i = skipFiller(tokens, i, '顶层 dict 内')
    const token = tokens[i]
    if (!token) throw new Error('Info.plist 不完整：顶层 <dict> 没有结束标签')
    if (token.kind === 'close' && token.name === 'dict') {
      i += 1
      break
    }
    if (token.kind !== 'open' || token.name !== 'key') {
      throw new Error(`顶层 dict 里应是 <key>，实际 ${describeToken(token)}（位置 ${token.start}）`)
    }
    const keyText = tokens[i + 1]
    const keyClose = tokens[i + 2]
    if (!keyText || keyText.kind !== 'text' || !keyClose || keyClose.kind !== 'close' || keyClose.name !== 'key') {
      throw new Error(`顶层 <key>（位置 ${token.start}）不是「<key>文本</key>」的简单形式`)
    }
    i = skipFiller(tokens, i + 3, '顶层 key 之后')
    const valueOpen = tokens[i]
    if (!valueOpen || (valueOpen.kind !== 'open' && valueOpen.kind !== 'empty')) {
      throw new Error(`顶层的 <key>${keyText.text}</key> 后面缺少值元素`)
    }
    const valueClose = matchElement(tokens, i)
    entries.push({
      key: decodeXmlText(keyText.text),
      valueType: valueOpen.name,
      valueStart: valueOpen.start,
      valueEnd: tokens[valueClose].end,
      innerStart: valueOpen.end,
      innerEnd: tokens[valueClose].start,
      selfClosing: valueOpen.kind === 'empty',
      hasChildElements: tokens.slice(i + 1, valueClose).some((t) => t.kind === 'open' || t.kind === 'empty'),
    })
    i = valueClose + 1
  }

  i = skipFiller(tokens, i, '顶层 dict 之后')
  const close = tokens[i]
  if (!close || close.kind !== 'close' || close.name !== 'plist') {
    throw new Error(`顶层 </dict> 之后只能是 </plist>，实际 ${describeToken(close)}`)
  }
  i = skipFiller(tokens, i + 1, '</plist> 之后')
  if (i !== tokens.length) throw new Error(`</plist> 之后还有内容：${describeToken(tokens[i])}`)
  return entries
}

/** 顶层 dict 里某个键必须恰好一个，且值是不含子元素的 <string>；返回该条目。 */
function requireTopLevelString(entries, key) {
  const matches = entries.filter((entry) => entry.key === key)
  if (matches.length !== 1) {
    throw new Error(`Info.plist 顶层 dict 的 ${key} 应恰好出现一次，实际 ${matches.length} 次`)
  }
  const entry = matches[0]
  if (entry.valueType !== 'string') {
    throw new Error(`Info.plist 顶层 dict 的 ${key} 应是 <string>，实际 <${entry.valueType}>`)
  }
  if (entry.hasChildElements) {
    throw new Error(`Info.plist 顶层 dict 的 ${key} 的 <string> 里嵌了别的元素`)
  }
  return entry
}

/** 把一个条目的值换成 `value`：普通 <string> 只换首尾标签之间的内容，自闭合的 <string/> 展开成完整写法。 */
function replaceValue(plist, entry, value) {
  const escaped = escapeXmlText(value)
  if (entry.selfClosing) {
    return `${plist.slice(0, entry.valueStart)}<string>${escaped}</string>${plist.slice(entry.valueEnd)}`
  }
  return plist.slice(0, entry.innerStart) + escaped + plist.slice(entry.innerEnd)
}

/**
 * 把 plist **顶层 dict** 里某个 key 的字符串值整体换成 `value`。该 key 在顶层必须恰好出现一次
 * 且值是 <string>，否则抛错；嵌套 dict 里的同名键既不计数也不改动。传入的值会做 XML 转义。
 *
 * @param {string} plist
 * @param {string} key
 * @param {string} value
 * @returns {string}
 */
export function setPlistString(plist, key, value) {
  return replaceValue(plist, requireTopLevelString(readTopLevelEntries(plist), key), value)
}

export function readPlistString(plist, key) {
  const entry = requireTopLevelString(readTopLevelEntries(plist), key)
  return decodeXmlText(plist.slice(entry.innerStart, entry.innerEnd))
}

function requireMacosVersion(value) {
  if (typeof value !== 'string' || !/^\d+\.\d+(?:\.\d+)?$/.test(value)) {
    throw new Error('缺少有效的 macOS 最低版本')
  }
  return value
}

export function macosVersionAtLeast(value, minimum) {
  const actual = requireMacosVersion(value).split('.').map(Number)
  const required = requireMacosVersion(minimum).split('.').map(Number)
  for (let i = 0; i < 3; i += 1) {
    const difference = (actual[i] ?? 0) - (required[i] ?? 0)
    if (difference !== 0) return difference > 0
  }
  return true
}

/** 读取 vtool 针对单一架构输出的 macOS LC_BUILD_VERSION。 */
export function readMacosDeploymentTarget(output) {
  const matches = [...output.matchAll(/^[ \t]*platform[ \t]+MACOS[ \t]*\r?\n[ \t]*minos[ \t]+([\d.]+)[ \t]*\r?$/gm)]
  if (matches.length !== 1) throw new Error('无法从 Mach-O 唯一确定 macOS 部署下限')
  return requireMacosVersion(matches[0][1])
}

/** App 声明的系统下限至少与 Electron 主程序和 Framework 的要求一致。 */
export function resolveElectronDeployment(plist, mainBuild, frameworkBuild) {
  const minimumMacos = requireMacosVersion(readPlistString(plist, 'LSMinimumSystemVersion'))
  const minimumByBinary = {
    main: readMacosDeploymentTarget(mainBuild),
    framework: readMacosDeploymentTarget(frameworkBuild),
  }
  if (Object.values(minimumByBinary).some((value) => !macosVersionAtLeast(minimumMacos, value))) {
    throw new Error(`Electron Info.plist 的最低版本 ${minimumMacos} 低于 Mach-O 实际部署下限`)
  }
  return { minimumMacos, minimumByBinary }
}

/** 改写的应用字段（顶层 dict）。 */
const APP_PLIST_FIELDS = [
  ['CFBundleName', 'name'],
  ['CFBundleDisplayName', 'name'],
  ['CFBundleIdentifier', 'identifier'],
  ['CFBundleExecutable', 'executable'],
  ['CFBundleIconFile', 'iconFile'],
  ['CFBundleShortVersionString', 'version'],
  ['CFBundleVersion', 'version'],
]

/** 写完再读一遍：顶层键的顺序不变，改过的键读回新值，长度变化正好等于 7 个值元素的变化之和。 */
function verifyRewritten(out, plist, entries, targets) {
  const after = readTopLevelEntries(out)
  if (after.map((entry) => entry.key).join('\n') !== entries.map((entry) => entry.key).join('\n')) {
    throw new Error('改写后 Info.plist 顶层的键发生了变化')
  }
  let growth = 0
  for (const { entry, key, value } of targets) {
    const rewritten = after[entries.indexOf(entry)]
    const inner = out.slice(rewritten.innerStart, rewritten.innerEnd)
    if (rewritten.valueType !== 'string' || decodeXmlText(inner) !== value) {
      throw new Error(`改写后读回的 ${key} 与写入值不一致`)
    }
    // 普通的 <string> 只换了首尾标签之间的内容（标签本身原样）；自闭合的 <string/> 整个标签换成了完整写法。
    growth += entry.selfClosing
      ? inner.length + '<string></string>'.length - (entry.valueEnd - entry.valueStart)
      : inner.length - (entry.innerEnd - entry.innerStart)
  }
  if (out.length !== plist.length + growth) {
    throw new Error('改写改变了 7 个应用字段以外的内容')
  }
}

/**
 * arm64：改写 Electron 运行时**顶层** Info.plist 的 7 个应用字段。只动顶层 dict 的这几个键，
 * 嵌套 dict / array 与其余内容逐字节保持原样；框架与 helpers 自己的 Info.plist 不经过这里。
 *
 * 七个字段先全部校验，再统一替换：任何一个缺失、重复或不是 <string> 都抛错，不产出结果，
 * 也不会有改了一半的 plist。
 *
 * @param {string} plist 运行时顶层 Info.plist 的内容
 * @param {{ name: string, identifier: string, executable: string, version: string }} fields
 * @returns {string}
 */
export function rewriteElectronPlist(plist, { name, identifier, executable, version }) {
  const entries = readTopLevelEntries(plist)
  const values = { name, identifier, executable, iconFile: 'icon.icns', version }
  const targets = APP_PLIST_FIELDS.map(([key, field]) => ({
    entry: requireTopLevelString(entries, key),
    key,
    value: values[field],
  }))
  // 从后往前替换，前面的位置区间才不会错位。
  let out = plist
  for (const target of [...targets].sort((a, b) => b.entry.valueStart - a.entry.valueStart)) {
    out = replaceValue(out, target.entry, target.value)
  }
  verifyRewritten(out, plist, entries, targets)
  return out
}

/**
 * amd64：Info.plist 整个由模板生成，两个版本字段与 arm64 读同一个来源。
 *
 * @param {string} version
 * @param {string} minimumMacos 从当前 Electron 读取的参考下限
 * @returns {string}
 */
export function renderAmd64Plist(version, minimumMacos) {
  requireMacosVersion(minimumMacos)
  return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key>
	<string>IPCheck</string>
	<key>CFBundleDisplayName</key>
	<string>IPCheck</string>
	<key>CFBundleIdentifier</key>
	<string>dev.ipcheck.qa</string>
	<key>CFBundleVersion</key>
	<string>${version}</string>
	<key>CFBundleShortVersionString</key>
	<string>${version}</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleExecutable</key>
	<string>IPCheck</string>
	<key>CFBundleIconFile</key>
	<string>icon.icns</string>
	<key>LSMinimumSystemVersion</key>
	<string>${minimumMacos}</string>
</dict>
</plist>
`
}

function sha256(input) {
  return createHash('sha256').update(input).digest('hex')
}

function qaFilePath(root, relative) {
  if (relative.split('/').some((part) => part === '' || part === '.' || part === '..')) {
    throw new Error(`无效的 QA 相对路径：${relative}`)
  }
  return path.join(root, relative)
}

/** 只在指定树内枚举实际产物，连同动态分块和点目录一起排序取证。 */
export function listQaArtifactFiles(root, prefix) {
  const canonicalRoot = realpathSync(root)
  const directory = qaFilePath(canonicalRoot, prefix)
  if (!lstatSync(directory).isDirectory() || realpathSync(directory) !== directory) {
    throw new Error(`QA 资源目录必须是包内的实际目录：${prefix}`)
  }
  const files = []
  function visit(relative) {
    const absolute = path.join(canonicalRoot, relative)
    for (const name of readdirSync(absolute).sort()) {
      const entry = `${relative}/${name}`
      const stat = lstatSync(path.join(canonicalRoot, entry))
      if (stat.isDirectory()) visit(entry)
      else if (stat.isFile()) files.push(entry)
      else throw new Error(`QA 资源必须是普通文件或目录：${entry}`)
    }
  }
  visit(prefix)
  return files.sort()
}

/** 产物路径相对于传入的根目录，框架等内部符号链接必须仍指向根目录内。 */
export function hashQaArtifactFiles(root, paths) {
  const canonicalRoot = realpathSync(root)
  return [...new Set(paths)].sort().map((relative) => {
    const file = realpathSync(qaFilePath(canonicalRoot, relative))
    if (!file.startsWith(`${canonicalRoot}${path.sep}`) || !lstatSync(file).isFile()) {
      throw new Error(`QA 资源超出取证范围：${relative}`)
    }
    const bytes = readFileSync(file)
    return { path: relative, bytes: bytes.length, sha256: sha256(bytes) }
  })
}

// 只覆盖项目的构建/测试输入。Git 未忽略的新增源码会参与指纹，报告和本地数据不参与。
const QA_SOURCE_PATHS = [
  'package.json', 'pnpm-lock.yaml', 'pnpm-workspace.yaml', 'tsconfig.base.json',
  'tsconfig.scripts.json', 'eslint.config.mjs', 'vitest.config.ts',
  'design/design-system.snapshot.json',
  'desktop/assets/icon.svg', 'desktop/package.json', 'desktop/tsconfig.json', 'desktop/src',
  'frontend/index.html', 'frontend/package.json', 'frontend/tsconfig.json',
  'frontend/vite.config.ts', 'frontend/public', 'frontend/src', 'packages',
  'engine/go.mod', 'engine/go.sum', 'engine/cmd', 'engine/internal',
  'docs/evidence/m2/mihomo-v1.19.14-lock-verification.json', 'scripts', 'tests',
]
const GENERATED_QA_SOURCES = new Set(['frontend/public/icon.svg', 'packages/ui/src/styles/tokens.css'])
const QA_SOURCE_EXTENSION = /\.(?:go|js|ts|mjs|cjs|jsx|tsx|json|css|scss|html|svg|png|jpe?g|webp|ico|woff2?|yaml|yml|mod|sum|py)$/i
const QA_SOURCE_EXCLUDED = /(?:^|\/)(?:\.[^/]+|node_modules|dist|build|release|coverage|user[-_]?data|(?:smoke-)?user-data|credentials?|secrets?|private[-_]?keys?)(?:[./]|$)/i

export function fingerprintQaSources(root, candidatePaths) {
  const canonicalRoot = realpathSync(root)
  const files = [...new Set(candidatePaths)].sort()
    .filter((relative) => QA_SOURCE_PATHS.some((scope) => relative === scope || relative.startsWith(`${scope}/`)))
    .filter((relative) => !QA_SOURCE_EXCLUDED.test(relative) && QA_SOURCE_EXTENSION.test(relative) && !GENERATED_QA_SOURCES.has(relative))
    .map((relative) => {
      const file = qaFilePath(canonicalRoot, relative)
      const stat = lstatSync(file, { throwIfNoEntry: false })
      if (!stat) return { path: relative, missing: true }
      if (!stat.isFile() || realpathSync(file) !== file) {
        throw new Error(`QA 源码路径必须是工作区内的实际文件：${relative}`)
      }
      return { path: relative, sha256: sha256(readFileSync(file)) }
    })
  return { format: 'qa-source-v1', sha256: sha256(JSON.stringify(files)), files }
}

export function captureQaSourceEvidence(root) {
  const git = (...args) => execFileSync('git', args, { cwd: root, encoding: 'utf8' })
  const [head, tree] = git('rev-parse', 'HEAD', 'HEAD^{tree}').trim().split('\n')
  const candidates = git('ls-files', '-z', '--cached', '--others', '--exclude-standard', '--', ...QA_SOURCE_PATHS).split('\0')
  return { head, tree, ...fingerprintQaSources(root, candidates) }
}

/** 读取现有 sidecar 本身的 Go 构建信息，只保留版本、目标和 VCS 字段。 */
export function readSidecarBuildInfo(output) {
  const lines = output.trimEnd().split(/\r?\n/)
  const go = lines[0]?.match(/:\s+(go\S+)$/)?.[1]
  if (!go) throw new Error('无法从 sidecar 读取 Go 构建版本')
  const settings = Object.fromEntries(lines.flatMap((line) => {
    const match = line.match(/^\s+build\s+(GOOS|GOARCH|CGO_ENABLED|vcs\.revision|vcs\.time|vcs\.modified)=(\S+)$/)
    return match ? [[match[1], match[2]]] : []
  }))
  if (!settings.GOOS || !settings.GOARCH) throw new Error('sidecar 缺少可核对的构建目标')
  return { go, settings }
}

/** qa-manifest 的路径基准和证据边界由 schemaVersion 明确。 */
export function buildQaManifest({ version, arch, runtime, sidecar, toolchain, source, keyFiles, frontendFiles, runtimeFiles, topLevelFiles, builtAt }) {
  return {
    schemaVersion: 2,
    task: 'Task 10 (macos-packaging-mapping) 本地 QA 安装产物',
    version,
    arch: `darwin-${arch === 'amd64' ? 'amd64' : 'arm64'}`,
    builtAt,
    signing: 'unsigned: 本地 QA 产物不做 codesign / notarize，不用于分发',
    runtime,
    sidecar,
    toolchain,
    source,
    composition: {
      app: ['Contents/Resources/app/package.json', 'Contents/Resources/app/dist'],
      frontend: 'Contents/Resources/frontend (frontend/dist)',
    },
    keyFiles,
    frontendFiles,
    runtimeFiles,
    topLevelFiles,
  }
}
