#!/usr/bin/env node
/**
 * 首屏资源预算：检查 Vite 构建产物（默认 frontend/dist）里窗口启动时一定会下载并执行的 JS。
 *
 * 口径：
 *  - 起点只认 index.html 里真实出现的 <script src> 与 <link rel="modulepreload" href>；
 *  - 经 .vite/manifest.json 把这些文件对回 chunk，沿 `imports`（静态导入）递归、按文件去重，
 *    得到首屏的静态依赖闭包；`dynamicImports` 是按需加载，不算首屏；
 *  - 每个文件读真实字节；gzip 用 Node zlib.gzipSync 的默认级别（与 P1-003 基线同一测法）；
 *  - CSS 单独统计（index.html 的 stylesheet + 闭包内 chunk 的 css），不计入 JS 预算。
 * 另外列出每个动态入口按需加载时「还要额外下载的闭包」（扣掉首屏已有的部分）与全部产物合计；
 * 不拿最大单块冒充依赖闭包。
 *
 * 用法：node scripts/frontend_budget.mjs [--dist <目录>] [--json]
 * 退出码：0 通过；1 超出预算；2 产物缺失或对不上 manifest（无法给出可信结论）。
 */
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { gzipSync } from 'node:zlib'

/** 初始静态 JS 的工程预算（字节）。 */
export const BUDGET = Object.freeze({ rawBytes: 600_000, gzipBytes: 195_000 })

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const DEFAULT_DIST = path.join(ROOT, 'frontend', 'dist')
const MANIFEST = path.join('.vite', 'manifest.json')

export class BudgetInputError extends Error {}

function parseAttributes(tag) {
  const attributes = {}
  const pattern = /([^\s=/>]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+)))?/g
  // 跳过标签名本身
  const body = tag.replace(/^<\s*[a-z]+/i, '').replace(/\/?>$/, '')
  for (const match of body.matchAll(pattern)) {
    const name = match[1]?.toLowerCase()
    if (name) attributes[name] = match[2] ?? match[3] ?? match[4] ?? ''
  }
  return attributes
}

/** index.html 里的脚本、modulepreload 与样式表引用（原样的 URL）。 */
export function readHtmlReferences(html) {
  const scripts = []
  const modulePreloads = []
  const stylesheets = []
  for (const [tag] of html.matchAll(/<script\b[^>]*>/gi)) {
    const { src } = parseAttributes(tag)
    if (src) scripts.push(src)
  }
  for (const [tag] of html.matchAll(/<link\b[^>]*>/gi)) {
    const attributes = parseAttributes(tag)
    const rel = (attributes.rel ?? '').toLowerCase().split(/\s+/)
    if (!attributes.href) continue
    if (rel.includes('modulepreload')) modulePreloads.push(attributes.href)
    if (rel.includes('stylesheet')) stylesheets.push(attributes.href)
  }
  return { scripts, modulePreloads, stylesheets }
}

/** 把 HTML 里的同源 URL 换成 dist 内的相对路径；外部地址或越出 dist 的路径直接报错。 */
function urlToDistFile(distDir, url) {
  if (/^[a-z][a-z0-9+.-]*:/i.test(url) || url.startsWith('//')) {
    throw new BudgetInputError(`index.html 引用了外部地址 ${url}，无法计入本地产物`)
  }
  const pathname = decodeURIComponent(url.split(/[?#]/)[0] ?? '')
  const relative = path.posix.normalize(pathname.replace(/^\/+/, ''))
  const absolute = path.resolve(distDir, relative)
  if (relative.startsWith('..') || !absolute.startsWith(path.resolve(distDir) + path.sep)) {
    throw new BudgetInputError(`index.html 引用的 ${url} 不在产物目录内`)
  }
  return relative
}

function measure(distDir, files) {
  let rawBytes = 0
  let gzipBytes = 0
  const entries = []
  for (const file of [...files].sort()) {
    const absolute = path.join(distDir, file)
    if (!existsSync(absolute)) throw new BudgetInputError(`缺少产物文件 ${file}`)
    const buffer = readFileSync(absolute)
    const gzip = gzipSync(buffer).length
    rawBytes += buffer.length
    gzipBytes += gzip
    entries.push({ file, rawBytes: buffer.length, gzipBytes: gzip })
  }
  return { count: entries.length, rawBytes, gzipBytes, files: entries }
}

/** 从若干 manifest 键出发，沿静态 imports 收集 JS 与 CSS（按文件去重）。 */
function staticClosure(manifest, keys) {
  const visited = new Set()
  const js = new Set()
  const css = new Set()
  const pending = [...keys]
  while (pending.length > 0) {
    const key = pending.pop()
    if (visited.has(key)) continue
    visited.add(key)
    const chunk = manifest[key]
    if (!chunk) throw new BudgetInputError(`manifest 缺少静态导入 ${key}`)
    if (/\.m?js$/.test(chunk.file)) js.add(chunk.file)
    for (const file of chunk.css ?? []) css.add(file)
    pending.push(...(chunk.imports ?? []))
  }
  return { keys: visited, js, css }
}

function listFiles(dir, base = dir) {
  const files = []
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const absolute = path.join(dir, entry.name)
    if (entry.isDirectory()) files.push(...listFiles(absolute, base))
    else if (entry.isFile()) files.push(path.relative(base, absolute).split(path.sep).join('/'))
  }
  return files
}

export function analyzeDist(distDir) {
  const htmlPath = path.join(distDir, 'index.html')
  const manifestPath = path.join(distDir, MANIFEST)
  if (!existsSync(htmlPath)) throw new BudgetInputError(`缺少 ${htmlPath}；请先构建前端`)
  if (!existsSync(manifestPath)) {
    throw new BudgetInputError(`缺少 ${manifestPath}；构建需开启 build.manifest`)
  }
  const html = readFileSync(htmlPath, 'utf8')
  const manifest = JSON.parse(readFileSync(manifestPath, 'utf8'))
  const keyByFile = new Map(Object.entries(manifest).map(([key, chunk]) => [chunk.file, key]))
  const references = readHtmlReferences(html)

  const roots = []
  for (const url of [...references.scripts, ...references.modulePreloads]) {
    const file = urlToDistFile(distDir, url)
    const key = keyByFile.get(file)
    if (!key) throw new BudgetInputError(`index.html 引用的 ${file} 不在 manifest 里，无法计算静态闭包`)
    roots.push({ url, file, key })
  }
  if (roots.length === 0) throw new BudgetInputError('index.html 里没有任何脚本入口')

  const initial = staticClosure(manifest, roots.map((root) => root.key))
  const initialCss = new Set(initial.css)
  for (const url of references.stylesheets) initialCss.add(urlToDistFile(distDir, url))

  const dynamicEntries = Object.entries(manifest)
    .filter(([, chunk]) => chunk.isDynamicEntry)
    .map(([key, chunk]) => {
      const closure = staticClosure(manifest, [key])
      const extraJs = [...closure.js].filter((file) => !initial.js.has(file))
      const extraCss = [...closure.css].filter((file) => !initialCss.has(file))
      return {
        key,
        src: chunk.src ?? key,
        file: chunk.file,
        own: measure(distDir, [chunk.file]),
        extraJs: measure(distDir, extraJs),
        extraCss: measure(distDir, extraCss),
      }
    })
    .sort((a, b) => b.extraJs.gzipBytes - a.extraJs.gzipBytes)

  const guide = dynamicEntries.find((entry) => entry.src === 'src/components/guide-dialog.tsx')
  const firstRunJs = guide
    ? measure(distDir, new Set([...initial.js, ...staticClosure(manifest, [guide.key]).js]))
    : null

  const workspace = dynamicEntries.find((entry) => entry.src === 'src/app/App.tsx')
  const workspaceJs = workspace
    ? measure(distDir, new Set([...initial.js, ...staticClosure(manifest, [workspace.key]).js]))
    : null

  const everything = listFiles(distDir).filter((file) => !file.startsWith('.vite/'))
  return {
    distDir,
    roots,
    initialJs: measure(distDir, initial.js),
    initialCss: measure(distDir, initialCss),
    firstRunJs,
    workspaceJs,
    dynamicEntries,
    allJs: measure(distDir, everything.filter((file) => /\.m?js$/.test(file))),
    allCss: measure(distDir, everything.filter((file) => file.endsWith('.css'))),
    budget: BUDGET,
  }
}

export function budgetFailures(result) {
  const failures = []
  const groups = [
    ['初始静态 JS', result.initialJs],
    ['首次向导累计 JS', result.firstRunJs],
    ['工作台累计 JS', result.workspaceJs],
  ]
  for (const [label, group] of groups) {
    if (!group) continue
    if (group.rawBytes > result.budget.rawBytes) {
      failures.push(`${label} raw ${group.rawBytes} > ${result.budget.rawBytes}`)
    }
    if (group.gzipBytes > result.budget.gzipBytes) {
      failures.push(`${label} gzip ${group.gzipBytes} > ${result.budget.gzipBytes}`)
    }
  }
  return failures
}

const bytes = (value) => value.toLocaleString('en-US')
const sizes = (group) => `raw ${bytes(group.rawBytes)} B · gzip ${bytes(group.gzipBytes)} B`

function report(result, failures) {
  const lines = []
  lines.push(`首屏资源预算 · ${path.relative(process.cwd(), result.distDir) || '.'}`)
  lines.push(`起点：${result.roots.map((root) => root.file).join('、')}（index.html script / modulepreload）`)
  lines.push('')
  lines.push(`初始静态 JS（manifest 静态闭包，${result.initialJs.count} 个文件）：${sizes(result.initialJs)}`)
  lines.push(`  预算：raw ≤ ${bytes(result.budget.rawBytes)} B · gzip ≤ ${bytes(result.budget.gzipBytes)} B`)
  for (const file of result.initialJs.files) lines.push(`  ${file.file}  ${sizes(file)}`)
  lines.push(`初始 CSS（${result.initialCss.count} 个文件，不计入 JS 预算）：${sizes(result.initialCss)}`)
  if (result.firstRunJs) {
    lines.push(`首次向导累计 JS（初始静态 + guide-dialog 静态闭包，${result.firstRunJs.count} 个文件）：${sizes(result.firstRunJs)}`)
    lines.push(`  预算：raw ≤ ${bytes(result.budget.rawBytes)} B · gzip ≤ ${bytes(result.budget.gzipBytes)} B`)
  }
  if (result.workspaceJs) {
    lines.push(`工作台累计 JS（初始静态 + App.tsx 静态闭包，${result.workspaceJs.count} 个文件）：${sizes(result.workspaceJs)}`)
    lines.push(`  预算：raw ≤ ${bytes(result.budget.rawBytes)} B · gzip ≤ ${bytes(result.budget.gzipBytes)} B`)
  }
  lines.push('')
  lines.push(`动态入口（按需加载；额外 = 扣掉首屏已加载部分后还要下载的静态闭包），共 ${result.dynamicEntries.length} 个：`)
  for (const entry of result.dynamicEntries) {
    lines.push(`  ${entry.src} → ${entry.file}`)
    lines.push(`    本块 ${sizes(entry.own)}；额外 JS ${entry.extraJs.count} 个 ${sizes(entry.extraJs)}；额外 CSS ${entry.extraCss.count} 个 ${sizes(entry.extraCss)}`)
  }
  lines.push('')
  lines.push(`全部产物：JS ${result.allJs.count} 个 ${sizes(result.allJs)}；CSS ${result.allCss.count} 个 ${sizes(result.allCss)}`)
  lines.push('')
  lines.push(failures.length === 0 ? '结果：通过' : `结果：超出预算（${failures.join('；')}）`)
  return lines.join('\n')
}

export function main(argv, io = { log: console.log, error: console.error }) {
  let distDir = DEFAULT_DIST
  let asJson = false
  for (let index = 0; index < argv.length; index += 1) {
    const arg = argv[index]
    if (arg === '--json') asJson = true
    else if (arg === '--dist' && argv[index + 1]) distDir = path.resolve(argv[++index])
    else {
      io.error(`未知参数 ${arg}；用法：node scripts/frontend_budget.mjs [--dist <目录>] [--json]`)
      return 2
    }
  }
  let result
  try {
    if (!statSync(distDir, { throwIfNoEntry: false })?.isDirectory()) {
      throw new BudgetInputError(`产物目录不存在：${distDir}`)
    }
    result = analyzeDist(distDir)
  } catch (error) {
    if (!(error instanceof BudgetInputError) && !(error instanceof SyntaxError)) throw error
    io.error(`[budget] ${error.message}`)
    return 2
  }
  const failures = budgetFailures(result)
  io.log(asJson ? JSON.stringify({ ...result, failures }, null, 2) : report(result, failures))
  return failures.length === 0 ? 0 : 1
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  process.exitCode = main(process.argv.slice(2))
}
