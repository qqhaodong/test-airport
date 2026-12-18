import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { gzipSync } from 'node:zlib'
import { afterEach, describe, expect, it } from 'vitest'
import { BUDGET, analyzeDist, main } from './frontend_budget.mjs'

const created = []

afterEach(() => {
  for (const dir of created.splice(0)) rmSync(dir, { recursive: true, force: true })
})

/** 在临时目录里搭一份合成产物：index.html、.vite/manifest.json 与若干文件。 */
function makeDist({ html, manifest, files }) {
  const dir = mkdtempSync(path.join(os.tmpdir(), 'ipcheck-budget-test-'))
  created.push(dir)
  writeFileSync(path.join(dir, 'index.html'), html)
  if (manifest) {
    mkdirSync(path.join(dir, '.vite'), { recursive: true })
    writeFileSync(path.join(dir, '.vite', 'manifest.json'), JSON.stringify(manifest))
  }
  for (const [file, content] of Object.entries(files)) {
    mkdirSync(path.dirname(path.join(dir, file)), { recursive: true })
    writeFileSync(path.join(dir, file), content)
  }
  return dir
}

/** 可复现的高熵文本（xorshift32 → base64）：gzip 压不下去，用来撑 gzip 预算。 */
function noisyText(length) {
  let state = 0x9e3779b9
  const bytes = Buffer.alloc(Math.ceil((length * 3) / 4))
  for (let index = 0; index < bytes.length; index += 1) {
    state ^= state << 13
    state ^= state >>> 17
    state ^= state << 5
    bytes[index] = state & 0xff
  }
  return bytes.toString('base64').slice(0, length)
}

function quietIo() {
  const out = []
  const err = []
  return { io: { log: (line) => out.push(line), error: (line) => err.push(line) }, out, err }
}

const gz = (content) => gzipSync(Buffer.from(content)).length

const HTML = [
  '<script type="module" crossorigin src="/assets/entry.js"></script>',
  '<link rel="modulepreload" crossorigin href="/assets/vendor.js">',
  '<link rel="stylesheet" crossorigin href="/assets/entry.css">',
].join('\n')

const MANIFEST = {
  'index.html': {
    file: 'assets/entry.js',
    isEntry: true,
    imports: ['_shared.js', '_vendor.js'],
    dynamicImports: ['src/lazy.tsx'],
    css: ['assets/entry.css'],
  },
  '_shared.js': { file: 'assets/shared.js' },
  '_vendor.js': { file: 'assets/vendor.js', imports: ['_shared.js'] },
  'src/lazy.tsx': {
    file: 'assets/lazy.js',
    src: 'src/lazy.tsx',
    isDynamicEntry: true,
    imports: ['index.html', '_shared.js', '_lazy-dep.js'],
    css: ['assets/lazy.css'],
  },
  '_lazy-dep.js': { file: 'assets/lazy-dep.js' },
}

const FILES = {
  'assets/entry.js': 'e'.repeat(100),
  'assets/shared.js': 's'.repeat(50),
  'assets/vendor.js': 'v'.repeat(30),
  'assets/lazy.js': 'l'.repeat(40),
  'assets/lazy-dep.js': 'd'.repeat(20),
  'assets/entry.css': 'c'.repeat(10),
  'assets/lazy.css': 'x'.repeat(5),
}

describe('frontend_budget：首屏静态闭包', () => {
  it('从 HTML script 与 modulepreload 出发、经 manifest 静态 imports 去重求闭包；动态入口另算额外闭包；CSS 另计', () => {
    const dist = makeDist({ html: HTML, manifest: MANIFEST, files: FILES })
    const result = analyzeDist(dist)

    expect(result.roots.map((root) => root.key)).toEqual(['index.html', '_vendor.js'])
    expect(result.initialJs.files.map((file) => file.file)).toEqual([
      'assets/entry.js',
      'assets/shared.js',
      'assets/vendor.js',
    ])
    expect(result.initialJs.rawBytes).toBe(180)
    expect(result.initialJs.gzipBytes).toBe(
      gz(FILES['assets/entry.js']) + gz(FILES['assets/shared.js']) + gz(FILES['assets/vendor.js']),
    )
    expect(result.initialCss.files.map((file) => file.file)).toEqual(['assets/entry.css'])

    expect(result.dynamicEntries).toHaveLength(1)
    const [lazy] = result.dynamicEntries
    expect(lazy.src).toBe('src/lazy.tsx')
    expect(lazy.own.rawBytes).toBe(40)
    // 首屏已有的 entry / shared 不重复计入；只剩按需块本身与它独有的依赖
    expect(lazy.extraJs.files.map((file) => file.file)).toEqual(['assets/lazy-dep.js', 'assets/lazy.js'])
    expect(lazy.extraJs.rawBytes).toBe(60)
    expect(lazy.extraCss.files.map((file) => file.file)).toEqual(['assets/lazy.css'])

    expect(result.allJs.count).toBe(5)
    expect(result.allJs.rawBytes).toBe(240)
    expect(result.allCss.rawBytes).toBe(15)

    // 无 guide-dialog 动态入口时，首次向导累计 JS 不存在
    expect(result.firstRunJs).toBeNull()
    expect(result.workspaceJs).toBeNull()

    const { io, out } = quietIo()
    expect(main(['--dist', dist, '--json'], io)).toBe(0)
    expect(JSON.parse(out.join('\n')).failures).toEqual([])
  })

  it('初始静态 JS raw 超预算：退出码 1，只报超出的那一项', () => {
    const dist = makeDist({
      html: '<script type="module" src="/assets/entry.js"></script>',
      manifest: { 'index.html': { file: 'assets/entry.js', isEntry: true } },
      files: { 'assets/entry.js': 'a'.repeat(BUDGET.rawBytes + 1) },
    })
    const { io, out } = quietIo()
    expect(main(['--dist', dist], io)).toBe(1)
    const text = out.join('\n')
    expect(text).toContain('超出预算')
    expect(text).toContain(`初始静态 JS raw ${BUDGET.rawBytes + 1} > ${BUDGET.rawBytes}`)
    expect(text).not.toContain('初始静态 JS gzip')
  })

  it('初始静态 JS gzip 超预算（raw 未超）：同样退出码 1', () => {
    const content = noisyText(400_000)
    expect(gz(content)).toBeGreaterThan(BUDGET.gzipBytes)
    const dist = makeDist({
      html: '<script type="module" src="/assets/entry.js"></script>',
      manifest: { 'index.html': { file: 'assets/entry.js', isEntry: true } },
      files: { 'assets/entry.js': content },
    })
    const { io, out } = quietIo()
    expect(main(['--dist', dist], io)).toBe(1)
    expect(out.join('\n')).toContain('初始静态 JS gzip')
    expect(out.join('\n')).not.toContain('初始静态 JS raw')
  })

  it.each([
    ['缺少 manifest', { html: HTML, manifest: null, files: FILES }],
    [
      'HTML 引用的脚本不在 manifest 里',
      { html: '<script type="module" src="/assets/other.js"></script>', manifest: MANIFEST, files: FILES },
    ],
    [
      'HTML 引用外部脚本',
      { html: '<script type="module" src="https://cdn.example.com/x.js"></script>', manifest: MANIFEST, files: FILES },
    ],
    [
      'manifest 里的静态导入缺条目',
      {
        html: '<script type="module" src="/assets/entry.js"></script>',
        manifest: { 'index.html': { file: 'assets/entry.js', isEntry: true, imports: ['_missing.js'] } },
        files: FILES,
      },
    ],
  ])('%s：退出码 2，不给出预算结论', (_name, fixture) => {
    const dist = makeDist(fixture)
    const { io, out, err } = quietIo()
    expect(main(['--dist', dist], io)).toBe(2)
    expect(out).toEqual([])
    expect(err.join('\n')).toMatch(/^\[budget\] /)
  })
})

describe('frontend_budget：首次向导累计 JS', () => {
  const manifestWithGuide = {
    'index.html': {
      file: 'assets/entry.js',
      isEntry: true,
      imports: ['_shared.js'],
      dynamicImports: ['src/components/guide-dialog.tsx', 'src/lazy.tsx'],
    },
    '_shared.js': { file: 'assets/shared.js' },
    'src/lazy.tsx': { file: 'assets/lazy.js', src: 'src/lazy.tsx', isDynamicEntry: true },
    'src/components/guide-dialog.tsx': {
      file: 'assets/guide.js',
      src: 'src/components/guide-dialog.tsx',
      isDynamicEntry: true,
      imports: ['_shared.js', '_guide-dep.js'],
    },
    '_guide-dep.js': { file: 'assets/guide-dep.js', imports: ['_shared.js'] },
  }

  it('firstRunJs = 初始静态闭包 ∪ guide-dialog 静态闭包，按文件去重，并对照静态预算给出警告', () => {
    const dist = makeDist({
      html: '<script type="module" src="/assets/entry.js"></script>',
      manifest: manifestWithGuide,
      files: {
        'assets/entry.js': 'e'.repeat(100),
        'assets/shared.js': 's'.repeat(50),
        'assets/lazy.js': 'l'.repeat(40),
        'assets/guide.js': 'g'.repeat(30),
        'assets/guide-dep.js': 'd'.repeat(20),
      },
    })
    const result = analyzeDist(dist)

    expect(result.initialJs.files.map((f) => f.file)).toEqual(['assets/entry.js', 'assets/shared.js'])
    // guide-dep 又静态依赖 shared：shared 只计一次
    expect(result.firstRunJs.files.map((f) => f.file)).toEqual([
      'assets/entry.js',
      'assets/guide-dep.js',
      'assets/guide.js',
      'assets/shared.js',
    ])
    expect(result.firstRunJs.rawBytes).toBe(200)
    expect(result.firstRunJs.gzipBytes).toBe(
      gz('e'.repeat(100)) + gz('s'.repeat(50)) + gz('g'.repeat(30)) + gz('d'.repeat(20)),
    )
    // 合成产物远小于预算，首次向导累计 JS 在预算内
    expect(result.firstRunJs.rawBytes).toBe(200)

    const { io, out } = quietIo()
    expect(main(['--dist', dist, '--json'], io)).toBe(0)
    const parsed = JSON.parse(out.join('\n'))
    expect(parsed.firstRunJs.rawBytes).toBe(200)
    expect(parsed.failures).toEqual([])
  })

  it('首次向导累计 JS 超出静态预算时，退出码 1 并点名首次向导失败', () => {
    const big = 'g'.repeat(BUDGET.rawBytes)
    const dist = makeDist({
      html: '<script type="module" src="/assets/entry.js"></script>',
      manifest: manifestWithGuide,
      files: {
        'assets/entry.js': 'e'.repeat(100),
        'assets/shared.js': 's'.repeat(50),
        'assets/lazy.js': 'l'.repeat(40),
        'assets/guide.js': big,
        'assets/guide-dep.js': 'd'.repeat(20),
      },
    })
    const result = analyzeDist(dist)

    expect(result.firstRunJs.rawBytes).toBe(100 + 50 + 20 + big.length)
    expect(result.firstRunJs.rawBytes).toBeGreaterThan(BUDGET.rawBytes)

    const { io, out } = quietIo()
    expect(main(['--dist', dist, '--json'], io)).toBe(1)
    const parsed = JSON.parse(out.join('\n'))
    expect(parsed.failures.length).toBeGreaterThan(0)
    expect(parsed.failures.join('\n')).toContain('首次向导累计 JS raw')

    const human = quietIo()
    expect(main(['--dist', dist], human.io)).toBe(1)
    expect(human.out.join('\n')).toContain('首次向导累计 JS')
    expect(human.out.join('\n')).toContain('首次向导累计 JS raw')
  })

  it('动态入口 src/app/App.tsx 累计 JS 超出预算时退出码 1', () => {
    const manifestWithWorkspace = {
      'index.html': {
        file: 'assets/entry.js',
        isEntry: true,
        imports: ['_shared.js'],
        dynamicImports: ['src/app/App.tsx'],
      },
      '_shared.js': { file: 'assets/shared.js' },
      'src/app/App.tsx': {
        file: 'assets/app.js',
        src: 'src/app/App.tsx',
        isDynamicEntry: true,
        imports: ['_shared.js', '_app-dep.js'],
      },
      '_app-dep.js': { file: 'assets/app-dep.js', imports: ['_shared.js'] },
    }
    const big = 'a'.repeat(BUDGET.rawBytes)
    const dist = makeDist({
      html: '<script type="module" src="/assets/entry.js"></script>',
      manifest: manifestWithWorkspace,
      files: {
        'assets/entry.js': 'e'.repeat(100),
        'assets/shared.js': 's'.repeat(50),
        'assets/app.js': big,
        'assets/app-dep.js': 'd'.repeat(20),
      },
    })
    const { io, out } = quietIo()
    expect(main(['--dist', dist, '--json'], io)).toBe(1)
    const parsed = JSON.parse(out.join('\n'))
    expect(parsed.failures.join('\n')).toContain('工作台累计 JS raw')
  })
})
