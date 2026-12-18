import { spawnSync } from 'node:child_process'
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, realpathSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { createHash } from 'node:crypto'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import jsdom from 'jsdom'
import { afterEach, describe, expect, it } from 'vitest'
import {
  assertNoticeText,
  buildQaManifest,
  fingerprintQaSources,
  hashQaArtifactFiles,
  listQaArtifactFiles,
  machoArchMatches,
  parseArchArgs,
  readSidecarBuildInfo,
  readTopLevelEntries,
  renderAmd64Plist,
  resolveAppVersion,
  resolveElectronDeployment,
  rewriteElectronPlist,
  setPlistString,
} from './qa_package_lib.mjs'

/**
 * Task 10 attempt2（Qoder revise P2/P3）：qa_package 的参数解析与 fail-closed
 * 校验必须是可测试的纯函数——此前 --arch 空格形式被静默当作 both、缓存架构
 * 不匹配会静默产出错架构 bundle、amd64 限制检查硬编码 true 自证。
 */

describe('parseArchArgs：--arch 空格与等号双形式，未知值拒绝', () => {
  it('等号形式解析单架构', () => {
    expect(parseArchArgs(['--arch=arm64'])).toBe('arm64')
    expect(parseArchArgs(['--arch=amd64'])).toBe('amd64')
    expect(parseArchArgs(['--arch=both'])).toBe('both')
  })

  it('空格形式解析单架构（此前被静默忽略）', () => {
    expect(parseArchArgs(['--arch', 'arm64'])).toBe('arm64')
    expect(parseArchArgs(['--arch', 'amd64'])).toBe('amd64')
  })

  it('无 --arch 时默认 both', () => {
    expect(parseArchArgs([])).toBe('both')
    expect(parseArchArgs(['--skip-smoke'])).toBe('both')
  })

  it('未知架构值必须报错，不能静默当 both', () => {
    expect(() => parseArchArgs(['--arch=x64'])).toThrow(/未知.*x64|arm64\|amd64\|both/)
    expect(() => parseArchArgs(['--arch', 'x86_64'])).toThrow()
  })

  it('--arch 后缺参数必须报错，不能静默当 both', () => {
    expect(() => parseArchArgs(['--arch'])).toThrow()
  })
})

describe('machoArchMatches：file(1) 输出与目标 Go 架构的 fail-closed 判定', () => {
  it('arm64 二进制匹配 darwin/arm64，不匹配 amd64', () => {
    expect(machoArchMatches('Mach-O 64-bit executable arm64', 'arm64')).toBe(true)
    expect(machoArchMatches('Mach-O 64-bit executable arm64', 'amd64')).toBe(false)
  })

  it('x86_64 二进制匹配 amd64，不匹配 arm64', () => {
    expect(machoArchMatches('Mach-O 64-bit executable x86_64', 'amd64')).toBe(true)
    expect(machoArchMatches('Mach-O 64-bit executable x86_64', 'arm64')).toBe(false)
  })

  it('无法判定（空输出/universal 之外的非预期文本）一律 false（fail-closed）', () => {
    expect(machoArchMatches('', 'arm64')).toBe(false)
    expect(machoArchMatches('data', 'amd64')).toBe(false)
  })
})

describe('assertNoticeText：amd64 限制检查必须读 RUNTIME-NOTICE 真实文本', () => {
  it('含 x64 运行时回退与未签名限制的 NOTICE 通过', () => {
    const text = [
      'x64 QA bundle 运行时限制',
      '把 darwin-x64 Electron 45.2.2 放到 Contents/Frameworks/Electron.app，',
      '或设置 IPCHECK_QA_ELECTRON 指向其可执行文件。',
      '本 bundle 未签名、未公证：Gatekeeper 可能拦截首次启动；不用于分发，仅用于本机 QA。',
    ].join('\n')
    expect(() => assertNoticeText(text)).not.toThrow()
    // 「仅用于本机 QA」的等价表述同样通过（与真实 RUNTIME-NOTICE 文本一致）。
    expect(() =>
      assertNoticeText(
        text.replace('不用于分发，仅用于本机 QA', '仅用于本机 QA'),
      ),
    ).not.toThrow()
  })

  it('缺回退说明或未签名声明的 NOTICE 必须报错（不再硬编码通过）', () => {
    expect(() => assertNoticeText('空空如也')).toThrow()
    expect(() => assertNoticeText('只有回退 IPCHECK_QA_ELECTRON 没有签名声明')).toThrow()
    expect(() => assertNoticeText('只有未签名声明，没有 IPCHECK_QA_ELECTRON 回退')).toThrow()
  })
})

/**
 * QA 包版本字段：desktop/package.json 的 version 是两架构应用顶层
 * CFBundleShortVersionString / CFBundleVersion 与 qa-manifest 的唯一来源。此前 arm64 的
 * 改写没有碰这两个字段（包里显示 Electron 的 45.2.2），常量另外硬编码在生成器里。
 *
 * 断言的是「解析出来的值」：plist 用 XML 解析器读，清单按 JSON 写出再读回，不拿同一份
 * 常量自比。
 */

/** Electron 45.2.2 运行时顶层 Info.plist 的全文（原文照录）：要改写的键、应保持原值的键与嵌套字典都在。 */
const ELECTRON_TOP_LEVEL_PLIST = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDisplayName</key>
	<string>Electron</string>
	<key>CFBundleExecutable</key>
	<string>Electron</string>
	<key>CFBundleIconFile</key>
	<string>electron.icns</string>
	<key>CFBundleIdentifier</key>
	<string>com.github.Electron</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleName</key>
	<string>Electron</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>45.2.2</string>
	<key>CFBundleVersion</key>
	<string>45.2.2</string>
	<key>DTCompiler</key>
	<string>com.apple.compilers.llvm.clang.1_0</string>
	<key>DTSDKBuild</key>
	<string>24F74</string>
	<key>DTSDKName</key>
	<string>macosx15.5</string>
	<key>DTXcode</key>
	<string>1640</string>
	<key>DTXcodeBuild</key>
	<string>16F6</string>
	<key>ElectronAsarIntegrity</key>
	<dict>
		<key>Resources/default_app.asar</key>
		<dict>
			<key>algorithm</key>
			<string>SHA256</string>
			<key>hash</key>
			<string>e6e13aba82feefcd857797ebf919a7611cae3b5664f0733548898ed3c48cad7d</string>
		</dict>
	</dict>
	<key>LSApplicationCategoryType</key>
	<string>public.app-category.developer-tools</string>
	<key>LSEnvironment</key>
	<dict>
		<key>MallocNanoZone</key>
		<string>0</string>
	</dict>
	<key>LSMinimumSystemVersion</key>
	<string>13.0</string>
	<key>NSAppTransportSecurity</key>
	<dict>
		<key>NSAllowsArbitraryLoads</key>
		<true/>
	</dict>
	<key>NSAudioCaptureUsageDescription</key>
	<string>This app needs access to audio capture</string>
	<key>NSBluetoothAlwaysUsageDescription</key>
	<string>This app needs access to Bluetooth</string>
	<key>NSBluetoothPeripheralUsageDescription</key>
	<string>This app needs access to Bluetooth</string>
	<key>NSCameraUsageDescription</key>
	<string>This app needs access to the camera</string>
	<key>NSHighResolutionCapable</key>
	<true/>
	<key>NSMainNibFile</key>
	<string>MainMenu</string>
	<key>NSMicrophoneUsageDescription</key>
	<string>This app needs access to the microphone</string>
	<key>NSPrefersDisplaySafeAreaCompatibilityMode</key>
	<false/>
	<key>NSPrincipalClass</key>
	<string>AtomApplication</string>
	<key>NSQuitAlwaysKeepsWindows</key>
	<false/>
	<key>NSRequiresAquaSystemAppearance</key>
	<false/>
	<key>NSSupportsAutomaticGraphicsSwitching</key>
	<true/>
</dict>
</plist>
`

const APP_FIELDS = { name: 'IPCheck', identifier: 'dev.ipcheck.qa', executable: 'IPCheck' }

/** 真正的 XML 解析器：来自已声明的开发依赖 jsdom，不靠测试环境隐式注入的全局。 */
const { JSDOM } = jsdom
const { DOMParser } = new JSDOM('').window

/** 用 XML 解析器读顶层 dict 的 key → 值。生成的文本解析不了（根不是 plist）时直接让用例失败。 */
function parsePlist(text) {
  const root = new DOMParser().parseFromString(text, 'application/xml').documentElement
  if (!root || root.nodeName !== 'plist' || !root.querySelector(':scope > dict')) {
    throw new Error(`生成的 Info.plist 不是可解析的 plist（根元素：${root?.nodeName ?? '无'}）`)
  }
  const entries = {}
  for (const key of root.querySelectorAll(':scope > dict > key')) {
    const value = key.nextElementSibling
    entries[key.textContent] = value ? { type: value.tagName.toLowerCase(), text: value.textContent } : null
  }
  return entries
}

/** 从原文里截出一段嵌套字典，用来核对改写没有波及它。 */
function sliceOf(plist, fromKey, toKey) {
  const start = plist.indexOf(`<key>${fromKey}</key>`)
  const end = plist.indexOf(`<key>${toKey}</key>`)
  expect(start).toBeGreaterThan(-1)
  expect(end).toBeGreaterThan(start)
  return plist.slice(start, end)
}

describe('resolveAppVersion：desktop/package.json 的 version 是唯一来源', () => {
  const packageJson = (fields) => JSON.stringify({ name: '@ipcheck/desktop', ...fields, private: true })

  it('读出三段纯数字版本，数值开头与零开头一样', () => {
    expect(resolveAppVersion(packageJson({ version: '2.3.4' }))).toBe('2.3.4')
    expect(resolveAppVersion(packageJson({ version: '0.1.0' }))).toBe('0.1.0')
  })

  it.each([
    ['缺 version 字段', '{}'],
    ['version 不是字符串', '{"version":234}'],
    ['version 为空串', '{"version":""}'],
    ['只有两段', '{"version":"1.2"}'],
    ['四段', '{"version":"1.2.3.4"}'],
    ['带 v 前缀', '{"version":"v1.2.3"}'],
    ['预发布后缀', '{"version":"1.2.3-beta.1"}'],
    ['构建后缀', '{"version":"1.2.3+build.5"}'],
    ['前后空白', '{"version":" 1.2.3"}'],
    ['不是对象', '["1.2.3"]'],
    ['null', 'null'],
    ['不是 JSON', 'name: desktop'],
  ])('%s 必须明确失败，不能回退到硬编码版本', (_label, text) => {
    expect(() => resolveAppVersion(text)).toThrow(/version/)
  })

  it('出错信息只带 version 自己的值，不回显文件里的其它字段', () => {
    const sentinel = `synthetic-${Math.random().toString(36).slice(2)}`
    let message = ''
    try {
      resolveAppVersion(packageJson({ version: 'nope', description: sentinel }))
    } catch (error) {
      message = error.message
    }
    expect(message).toContain('desktop/package.json')
    expect(message).toContain('nope')
    expect(message).not.toContain(sentinel)
  })
})

describe('rewriteElectronPlist：arm64 应用顶层 Info.plist', () => {
  it('数值开头的版本 2.3.4 完整写入两个顶层版本字段，结果可解析', () => {
    const plist = parsePlist(rewriteElectronPlist(ELECTRON_TOP_LEVEL_PLIST, { ...APP_FIELDS, version: '2.3.4' }))
    expect(plist.CFBundleShortVersionString).toEqual({ type: 'string', text: '2.3.4' })
    expect(plist.CFBundleVersion).toEqual({ type: 'string', text: '2.3.4' })
  })

  it('运行时自己的版本号与标识不再出现在应用顶层', () => {
    const out = rewriteElectronPlist(ELECTRON_TOP_LEVEL_PLIST, { ...APP_FIELDS, version: '2.3.4' })
    expect(out).not.toContain('45.2.2')
    expect(out).not.toContain('com.github.Electron')
  })

  it('应用标识与启动入口保留；没点名的值与嵌套字典原样不动', () => {
    const out = rewriteElectronPlist(ELECTRON_TOP_LEVEL_PLIST, { ...APP_FIELDS, version: '2.3.4' })
    const plist = parsePlist(out)
    expect(plist.CFBundleIdentifier).toEqual({ type: 'string', text: 'dev.ipcheck.qa' })
    expect(plist.CFBundleExecutable).toEqual({ type: 'string', text: 'IPCheck' })
    expect(plist.CFBundleName).toEqual({ type: 'string', text: 'IPCheck' })
    expect(plist.CFBundleDisplayName).toEqual({ type: 'string', text: 'IPCheck' })
    expect(plist.CFBundleIconFile).toEqual({ type: 'string', text: 'icon.icns' })
    // 其余顶层键的值与原文逐个相同，类型（string / dict / true / false）也相同
    const before = parsePlist(ELECTRON_TOP_LEVEL_PLIST)
    const rewritten = ['CFBundleName', 'CFBundleDisplayName', 'CFBundleIdentifier', 'CFBundleExecutable', 'CFBundleIconFile', 'CFBundleShortVersionString', 'CFBundleVersion']
    expect(Object.keys(plist)).toEqual(Object.keys(before))
    for (const key of Object.keys(before).filter((k) => !rewritten.includes(k))) {
      expect(plist[key], key).toEqual(before[key])
    }
    // 嵌套字典原样（asar 完整性摘要、传输安全例外）
    expect(out).toContain(sliceOf(ELECTRON_TOP_LEVEL_PLIST, 'ElectronAsarIntegrity', 'LSApplicationCategoryType'))
    expect(out).toContain(sliceOf(ELECTRON_TOP_LEVEL_PLIST, 'NSAppTransportSecurity', 'NSAudioCaptureUsageDescription'))
  })

  it('解析器本身能把坏 XML 挡下来，否则上面的「可解析」是空话', () => {
    const broken = rewriteElectronPlist(ELECTRON_TOP_LEVEL_PLIST, { ...APP_FIELDS, version: '2.3.4' }).replace(
      '<key>CFBundleExecutable</key>\n\t<string>IPCheck</string>',
      '<key>CFBundleExecutable</key>\n\t<string>IPCheck</stro',
    )
    expect(broken).not.toBe(rewriteElectronPlist(ELECTRON_TOP_LEVEL_PLIST, { ...APP_FIELDS, version: '2.3.4' }))
    expect(() => parsePlist(broken)).toThrow(/不是可解析的 plist/)
  })

  it('要改写的字段缺失或重复时明确失败，而不是静默产出', () => {
    const missing = ELECTRON_TOP_LEVEL_PLIST.replace(
      /\t<key>CFBundleShortVersionString<\/key>\n\t<string>45\.2\.2<\/string>\n/,
      '',
    )
    expect(missing).not.toBe(ELECTRON_TOP_LEVEL_PLIST)
    expect(() => rewriteElectronPlist(missing, { ...APP_FIELDS, version: '2.3.4' })).toThrow(
      /CFBundleShortVersionString 应恰好出现一次，实际 0 次/,
    )
    const duplicated = ELECTRON_TOP_LEVEL_PLIST.replace(
      '</dict>\n</plist>',
      '\t<key>CFBundleVersion</key>\n\t<string>45.2.2</string>\n</dict>\n</plist>',
    )
    expect(() => rewriteElectronPlist(duplicated, { ...APP_FIELDS, version: '2.3.4' })).toThrow(
      /CFBundleVersion 应恰好出现一次，实际 2 次/,
    )
  })
})

describe('renderAmd64Plist：Intel 的模板读同一个来源', () => {
  it('两个顶层版本字段都是传入的版本，结果可解析', () => {
    const plist = parsePlist(renderAmd64Plist('2.3.4', '13.0'))
    expect(plist.CFBundleShortVersionString).toEqual({ type: 'string', text: '2.3.4' })
    expect(plist.CFBundleVersion).toEqual({ type: 'string', text: '2.3.4' })
  })

  it('保留 dev.ipcheck.qa、IPCheck 启动入口、APPL 并使用传入的系统版本', () => {
    const plist = parsePlist(renderAmd64Plist('2.3.4', '13.1'))
    expect(plist.CFBundleIdentifier).toEqual({ type: 'string', text: 'dev.ipcheck.qa' })
    expect(plist.CFBundleExecutable).toEqual({ type: 'string', text: 'IPCheck' })
    expect(plist.CFBundlePackageType).toEqual({ type: 'string', text: 'APPL' })
    expect(plist.LSMinimumSystemVersion).toEqual({ type: 'string', text: '13.1' })
    expect(plist.CFBundleIconFile).toEqual({ type: 'string', text: 'icon.icns' })
  })

  it('没有部署证据时不回退到固定最低版本', () => {
    expect(() => renderAmd64Plist('2.3.4')).toThrow(/macOS 最低版本/)
  })
})

describe('Electron 部署下限', () => {
  const buildOutput = (minimum, platform = 'MACOS') => `Load command 11
      cmd LC_BUILD_VERSION
  cmdsize 32
 platform ${platform}
    minos ${minimum}
      sdk 26.5
`

  it('先读取 Electron 的 Mach-O 和 plist，再生成相同下限的 x64 模板', () => {
    const plist = setPlistString(ELECTRON_TOP_LEVEL_PLIST, 'LSMinimumSystemVersion', '13.10')
    const deployment = resolveElectronDeployment(plist, buildOutput('13.9'), buildOutput('13.10.0'))
    expect(deployment).toEqual({ minimumMacos: '13.10', minimumByBinary: { main: '13.9', framework: '13.10.0' } })
    expect(parsePlist(renderAmd64Plist('2.3.4', deployment.minimumMacos)).LSMinimumSystemVersion.text).toBe('13.10')
  })

  it('拒绝被错误下调的 plist、非 macOS Mach-O 与多个不明确的部署记录', () => {
    const plist = setPlistString(ELECTRON_TOP_LEVEL_PLIST, 'LSMinimumSystemVersion', '11.0')
    expect(() => resolveElectronDeployment(plist, buildOutput('13.0'), buildOutput('13.0'))).toThrow(/低于 Mach-O/)
    expect(() => resolveElectronDeployment(plist, buildOutput('13.0', 'IOS'), buildOutput('13.0'))).toThrow(/唯一确定/)
    expect(() => resolveElectronDeployment(plist, buildOutput('13.0') + buildOutput('14.0'), buildOutput('13.0'))).toThrow(/唯一确定/)
  })
})

describe('两架构顶层字段与 qa-manifest 来自同一次解析', () => {
  const SHARED_KEYS = ['CFBundleName', 'CFBundleDisplayName', 'CFBundleIdentifier', 'CFBundleExecutable', 'CFBundleIconFile', 'CFBundleShortVersionString', 'CFBundleVersion', 'CFBundlePackageType']

  it('version=2.3.4：arm64 / amd64 顶层版本字段与清单的 version 全部是这个值', () => {
    const version = resolveAppVersion('{"name":"@ipcheck/desktop","version":"2.3.4","private":true}')
    const arm = parsePlist(rewriteElectronPlist(ELECTRON_TOP_LEVEL_PLIST, { ...APP_FIELDS, version }))
    const amd = parsePlist(renderAmd64Plist(version, '13.0'))
    const fields = [arm.CFBundleShortVersionString, arm.CFBundleVersion, amd.CFBundleShortVersionString, amd.CFBundleVersion]
    expect(fields).toEqual([{ type: 'string', text: '2.3.4' }, { type: 'string', text: '2.3.4' }, { type: 'string', text: '2.3.4' }, { type: 'string', text: '2.3.4' }])
    const written = JSON.stringify(
      buildQaManifest({
        version,
        arch: 'amd64',
        runtime: { embedded: 'none' },
        keyFiles: [{ path: 'engine/ipcheck-engine', sha256: 'ab'.repeat(32) }],
        topLevelFiles: ['app', 'frontend'],
        builtAt: '2026-12-05T00:00:00.000Z',
      }),
    )
    expect(JSON.parse(written).version).toBe('2.3.4')
    expect(JSON.parse(written).arch).toBe('darwin-amd64')
  })

  it('两架构在共有的应用字段上取值一致', () => {
    const arm = parsePlist(rewriteElectronPlist(ELECTRON_TOP_LEVEL_PLIST, { ...APP_FIELDS, version: '2.3.4' }))
    const amd = parsePlist(renderAmd64Plist('2.3.4', '13.0'))
    for (const key of SHARED_KEYS) {
      expect(amd[key], key).toEqual(arm[key])
    }
  })

  it('清单保留未签名限制，并序列化产物、工具链和修订信息', () => {
    const keyFiles = [{ path: 'Contents/Resources/engine/ipcheck-engine', sha256: 'ab'.repeat(32) }]
    const evidence = {
      runtime: { embedded: true, minimumMacos: '13.0' },
      sidecar: { go: 'go1.26.2', settings: { GOOS: 'darwin', GOARCH: 'arm64' } },
      toolchain: { node: 'v22.22.3' },
      source: { capturePhase: 'packaging', sha256: 'cd'.repeat(32) },
      keyFiles,
      frontendFiles: [{ path: 'Contents/Resources/frontend/assets/Nodes-page.js' }],
      runtimeFiles: [{ path: 'Contents/MacOS/IPCheck' }],
      topLevelFiles: ['app', 'frontend', 'engine'],
    }
    const manifest = JSON.parse(JSON.stringify(buildQaManifest({
      version: '0.1.0', arch: 'arm64', ...evidence, builtAt: '2026-12-05T00:00:00.000Z',
    })))
    expect(manifest.schemaVersion).toBe(2)
    expect(manifest.task).toBe('Task 10 (macos-packaging-mapping) 本地 QA 安装产物')
    expect(manifest.signing).toContain('不用于分发')
    expect(manifest.composition.app).toEqual(['Contents/Resources/app/package.json', 'Contents/Resources/app/dist'])
    expect(manifest).toMatchObject(evidence)
    expect(manifest.arch).toBe('darwin-arm64')
  })
})

describe('QA 产物与工作区指纹', () => {
  const fixtures = []
  function fixture() {
    const root = mkdtempSync(path.join(tmpdir(), 'ipcheck-qa-fingerprint-'))
    fixtures.push(root)
    return root
  }

  function write(root, relative, bytes) {
    const file = path.join(root, relative)
    mkdirSync(path.dirname(file), { recursive: true })
    writeFileSync(file, bytes)
  }

  afterEach(() => {
    for (const dir of fixtures.splice(0)) rmSync(dir, { recursive: true, force: true })
  })

  it('覆盖动态分块、样式、入口、静态资源和点目录，并校验实际文件字节', () => {
    const root = fixture()
    const files = {
      'frontend/index.html': '<main>qa</main>',
      'frontend/assets/Routes-123.js': 'export const route = 2',
      'frontend/assets/index.css': 'body { color: navy }',
      'frontend/icon.svg': '<svg></svg>',
      'frontend/.vite/manifest.json': '{}',
    }
    for (const [relative, bytes] of Object.entries(files)) write(root, relative, bytes)
    expect(hashQaArtifactFiles(root, listQaArtifactFiles(root, 'frontend'))).toEqual(
      Object.entries(files).sort(([a], [b]) => a < b ? -1 : 1).map(([relative, bytes]) => ({
        path: relative,
        bytes: Buffer.byteLength(bytes),
        sha256: createHash('sha256').update(bytes).digest('hex'),
      })),
    )
    // 嵌入 Framework 常用包内 symlink，但同样指向另一根目录的链接不允许被读取。
    symlinkSync(path.join(root, 'frontend', 'index.html'), path.join(root, 'inside'))
    expect(hashQaArtifactFiles(root, ['inside'])[0].bytes).toBe(Buffer.byteLength(files['frontend/index.html']))
    symlinkSync(path.join(fixture(), 'outside'), path.join(root, 'frontend', 'outside'))
    expect(() => listQaArtifactFiles(root, 'frontend')).toThrow(/普通文件或目录/)
  })

  it('源码指纹覆盖当前可见的新增源码和缺失文件，隐私目录及证书文件不参与', () => {
    const root = fixture()
    const main = 'frontend/src/app/App.tsx'
    const added = 'engine/internal/check/exclusive.go'
    const removed = 'engine/internal/check/absent.go'
    const sameHead = [main, removed]
    write(root, main, 'export function App() {}')
    write(root, 'engine/internal/check/user-data/session.json', 'fixture')
    write(root, 'scripts/private-key.pem', 'fixture')
    const before = fingerprintQaSources(root, sameHead)
    const onlyExcludedChanges = fingerprintQaSources(root, [
      ...sameHead, 'engine/internal/check/user-data/session.json', 'scripts/private-key.pem', 'reports/local.json',
    ])
    expect(onlyExcludedChanges).toEqual(before)
    expect(before.files).toContainEqual({ path: removed, missing: true })
    write(root, added, 'package check')
    const withNewFile = fingerprintQaSources(root, [added, ...sameHead])
    expect(withNewFile.sha256).not.toBe(before.sha256)
    expect(withNewFile.sha256).toBe(createHash('sha256').update(JSON.stringify(withNewFile.files)).digest('hex'))
    write(root, main, 'export function App() { return null }')
    expect(fingerprintQaSources(root, [...sameHead, added]).sha256).not.toBe(withNewFile.sha256)
  })

  it('只记录 sidecar 实际 Go 版本与编译目标，排除本机路径与其他编译字段', () => {
    const info = readSidecarBuildInfo('/some/local/path/ipcheck-engine: go1.26.2\n' +
      '\tbuild\tGOOS=darwin\n\tbuild\tGOARCH=amd64\n\tbuild\tvcs.modified=true\n\tbuild\t-ldflags=some-other-field\n')
    expect(info).toEqual({ go: 'go1.26.2', settings: { GOOS: 'darwin', GOARCH: 'amd64', 'vcs.modified': 'true' } })
    expect(() => readSidecarBuildInfo('/some/other/binary: go1.26.2')).toThrow(/构建目标/)
  })
})

/**
 * 顶层 dict 的结构化改写。返工起因：旧实现拿正则在整份 XML 上找键，顶层缺键而嵌套 dict 里有
 * 同名键时会改嵌套的值并照常返回，顶层与嵌套同名时又误报重复。
 *
 * 这里的变体都在字符串层面构造（不借被测代码的解析器），结果用 jsdom 的 XML 解析器独立读回：
 * 顶层值、嵌套值，以及「除这 7 个顶层值外逐节点相同」。
 */

/** 真正的 XML 解析器；有解析错误就抛错，不让「可解析」成为空话。 */
function parseXml(text) {
  const document = new DOMParser().parseFromString(text, 'application/xml')
  const root = document.documentElement
  if (!root || root.nodeName === 'parsererror') {
    throw new Error(`不是可解析的 XML：${root?.textContent?.slice(0, 160) ?? '无根元素'}`)
  }
  return document
}

/** 解析树的规范形式：元素名、属性、全部子节点（含空白文本）；注释与声明不参与比较。 */
function canonicalNode(node) {
  if (node.nodeType === 3) return ['text', node.nodeValue]
  if (node.nodeType !== 1) return null
  return [
    node.tagName,
    Array.from(node.attributes, (attribute) => [attribute.name, attribute.value]),
    Array.from(node.childNodes, canonicalNode).filter((child) => child !== null),
  ]
}

/** 原文的解析树里只把顶层这几个值换掉——改写结果应当与它逐节点相同。 */
function expectedTree(plist, replacements) {
  const document = parseXml(plist)
  const keys = Array.from(document.documentElement.querySelectorAll(':scope > dict > key'))
  for (const [key, value] of replacements) {
    const keyElement = keys.find((candidate) => candidate.textContent === key)
    if (!keyElement || !keyElement.nextElementSibling) throw new Error(`原文顶层没有 ${key}`)
    keyElement.nextElementSibling.textContent = value
  }
  return canonicalNode(document.documentElement)
}

/** 嵌套 dict（不含顶层）里同名键的值。 */
function nestedValues(text, key) {
  const root = parseXml(text).documentElement
  const top = root.querySelector(':scope > dict')
  return Array.from(root.querySelectorAll('dict > key'))
    .filter((element) => element.textContent === key && element.parentElement !== top)
    .map((element) => element.nextElementSibling.textContent)
}

const REWRITTEN = [
  ['CFBundleName', 'IPCheck'],
  ['CFBundleDisplayName', 'IPCheck'],
  ['CFBundleIdentifier', 'dev.ipcheck.qa'],
  ['CFBundleExecutable', 'IPCheck'],
  ['CFBundleIconFile', 'icon.icns'],
  ['CFBundleShortVersionString', '2.3.4'],
  ['CFBundleVersion', '2.3.4'],
]
const FIELDS = { ...APP_FIELDS, version: '2.3.4' }

/** 真实模板里一个顶层条目的原文。顶层缩进恰是一个制表符，嵌套条目是两个以上，不会命中。 */
const topEntryPattern = (key) => new RegExp(`\\n\\t<key>${key}</key>\\n\\t<string>[^<]*</string>\\n`)
/** 与 Codex 探针相同的构造：在顶层 dict 末尾加一个带同名键的嵌套 dict。 */
const NESTED_SAME_NAME = (key) => `<key>NestedProbe</key><dict><key>${key}</key><string>nested-original</string></dict>`
const beforeClosingDict = (plist, extra) => plist.replace('</dict>\n</plist>', `${extra}\n</dict>\n</plist>`)

/** 最小合法 plist：`inner` 是顶层 dict 的内容。 */
function miniPlist(inner, { head = '<?xml version="1.0" encoding="UTF-8"?>', newline = '\n' } = {}) {
  return `${head}${newline}<plist version="1.0">${newline}<dict>${newline}${inner}${newline}</dict>${newline}</plist>${newline}`
}
const stringEntry = ([key, value], newline = '\n') => `\t<key>${key}</key>${newline}\t<string>${value}</string>${newline}`
const SEVEN_ORIGINAL = [
  ['CFBundleDisplayName', 'Electron'],
  ['CFBundleExecutable', 'Electron'],
  ['CFBundleIconFile', 'electron.icns'],
  ['CFBundleIdentifier', 'com.github.Electron'],
  ['CFBundleName', 'Electron'],
  ['CFBundleShortVersionString', '45.2.2'],
  ['CFBundleVersion', '45.2.2'],
]
/** 把最小 plist 里某个顶层条目换掉；替换串就是该条目的新原文。 */
const replaceEntry = (plist, key, replacement) => {
  const pattern = topEntryPattern(key)
  expect(pattern.test(plist)).toBe(true)
  return plist.replace(pattern, replacement)
}

describe('readTopLevelEntries：只列顶层 dict 的直接条目', () => {
  it('真实模板：31 个顶层键与 XML 解析器读到的一致，嵌套的 5 个键不在其中', () => {
    const entries = readTopLevelEntries(ELECTRON_TOP_LEVEL_PLIST)
    const parserKeys = Array.from(parseXml(ELECTRON_TOP_LEVEL_PLIST).documentElement.querySelectorAll(':scope > dict > key')).map((key) => key.textContent)
    expect(entries.map((entry) => entry.key)).toEqual(parserKeys)
    expect(entries).toHaveLength(31)
    for (const nested of ['Resources/default_app.asar', 'algorithm', 'hash', 'MallocNanoZone', 'NSAllowsArbitraryLoads']) {
      expect(entries.map((entry) => entry.key)).not.toContain(nested)
    }
    // 每个条目的区间正好框住它的值元素；string 的内容读回来与解析器一致。
    const parsed = parsePlist(ELECTRON_TOP_LEVEL_PLIST)
    for (const entry of entries) {
      const element = ELECTRON_TOP_LEVEL_PLIST.slice(entry.valueStart, entry.valueEnd)
      expect(element.startsWith(`<${entry.valueType}`)).toBe(true)
      expect(element.endsWith('>')).toBe(true)
      expect(entry.valueType).toBe(parsed[entry.key].type)
      if (entry.valueType === 'string') {
        expect(ELECTRON_TOP_LEVEL_PLIST.slice(entry.innerStart, entry.innerEnd)).toBe(parsed[entry.key].text)
      }
    }
  })

  it.each([
    ['截断（没有 </plist>）', (plist) => plist.replace('</plist>\n', ''), /顶层 <\/dict> 之后只能是 <\/plist>，实际 文件结束/],
    ['顶层 dict 没有结束标签', (plist) => plist.replace('\n</dict>\n</plist>', '\n</plist>'), /顶层 dict 里应是 <key>，实际 <\/plist>/],
    ['顶层的结束标签拼错', (plist) => plist.replace('</dict>\n</plist>', '</dct>\n</plist>'), /顶层 dict 里应是 <key>，实际 <\/dct>/],
    ['嵌套里的结束标签拼错', (plist) => plist.replace('cad7d</string>\n\t\t</dict>', 'cad7d</string>\n\t\t</array>'), /标签不配对：<dict> 对上了 <\/array>/],
    ['根元素不是 plist', (plist) => plist.replace(/<\/?plist( version="1.0")?>/g, (whole) => whole.startsWith('</') ? '</foo>' : '<foo>'), /根元素应是 <plist>，实际 <foo>/],
    ['plist 下不是 dict', (plist) => plist.replace('<plist version="1.0">\n<dict>', '<plist version="1.0">\n<array>').replace('</dict>\n</plist>', '</array>\n</plist>'), /应是单个 <dict>，实际 <array>/],
    ['plist 下有两个元素', (plist) => plist.replace('\n</dict>\n</plist>', '\n</dict>\n<dict/>\n</plist>'), /顶层 <\/dict> 之后只能是 <\/plist>，实际 <dict\/>/],
    ['</plist> 之后还有元素', (plist) => `${plist}<extra/>`, /<\/plist> 之后还有内容：<extra\/>/],
    ['条目之间有非空白文本', (plist) => plist.replace('\t<key>CFBundleName</key>', 'oops\n\t<key>CFBundleName</key>'), /元素之间有非空白内容/],
    ['key 后面没有值', (plist) => plist.replace('\t<key>CFBundleName</key>\n', '\t<key>CFBundleName</key>\n\t<key>CFBundlePackageType</key>\n'), /后面缺少值元素|应是 <key>/],
    ['注释没有结束', (plist) => plist.replace('<dict>\n', '<dict>\n<!-- never closed\n'), /注释没有结束/],
    ['DOCTYPE 带内部子集', (plist) => plist.replace('<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">', '<!DOCTYPE plist [ <!ELEMENT plist ANY> ]>'), /DOCTYPE/],
    ['键名里有无法识别的实体', (plist) => plist.replace('<key>CFBundlePackageType</key>', '<key>CFBundle&bogus;PackageType</key>'), /无法识别的实体「&bogus;/],
    ['键名里有裸露的 &', (plist) => plist.replace('<key>CFBundlePackageType</key>', '<key>CFBundle & PackageType</key>'), /裸露的 &/],
    ['键名里的字符引用落在代理区', (plist) => plist.replace('<key>CFBundlePackageType</key>', '<key>CFBundle&#xD800;PackageType</key>'), /非法字符引用「&#xD800;」/],
  ])('结构不合法时明确失败：%s', (_label, build, message) => {
    const broken = build(ELECTRON_TOP_LEVEL_PLIST)
    expect(broken).not.toBe(ELECTRON_TOP_LEVEL_PLIST)
    expect(() => readTopLevelEntries(broken)).toThrow(message)
    expect(() => rewriteElectronPlist(broken, FIELDS)).toThrow(message)
  })
})

describe('rewriteElectronPlist：只认顶层 dict，嵌套同名键不计数也不改动', () => {
  it.each(REWRITTEN)('%s：顶层缺失而嵌套有同名键时明确失败，不拿嵌套的键顶替', (key) => {
    const variant = beforeClosingDict(ELECTRON_TOP_LEVEL_PLIST.replace(topEntryPattern(key), '\n'), NESTED_SAME_NAME(key))
    expect(variant).not.toBe(ELECTRON_TOP_LEVEL_PLIST)
    expect(variant).toContain(`<key>${key}</key><string>nested-original</string>`)
    expect(() => rewriteElectronPlist(variant, FIELDS)).toThrow(new RegExp(`${key} 应恰好出现一次，实际 0 次`))
  })

  it.each(REWRITTEN)('%s：顶层类型错误而嵌套有同名 string 时明确失败', (key) => {
    const variant = beforeClosingDict(
      replaceEntry(ELECTRON_TOP_LEVEL_PLIST, key, `\n\t<key>${key}</key>\n\t<integer>7</integer>\n`),
      NESTED_SAME_NAME(key),
    )
    expect(() => rewriteElectronPlist(variant, FIELDS)).toThrow(new RegExp(`${key} 应是 <string>，实际 <integer>`))
  })

  it.each(REWRITTEN)('%s：顶层与嵌套同名时只改顶层，嵌套的值原样', (key, value) => {
    const variant = beforeClosingDict(ELECTRON_TOP_LEVEL_PLIST, NESTED_SAME_NAME(key))
    const out = rewriteElectronPlist(variant, FIELDS)
    expect(parsePlist(out)[key]).toEqual({ type: 'string', text: value })
    expect(nestedValues(out, key)).toEqual(['nested-original'])
    expect(out).toContain(NESTED_SAME_NAME(key))
    expect(canonicalNode(parseXml(out).documentElement)).toEqual(expectedTree(variant, REWRITTEN))
  })

  it.each(REWRITTEN)('%s：顶层重复时明确失败', (key) => {
    const variant = beforeClosingDict(ELECTRON_TOP_LEVEL_PLIST, `\t<key>${key}</key>\n\t<string>duplicate</string>`)
    expect(() => rewriteElectronPlist(variant, FIELDS)).toThrow(new RegExp(`${key} 应恰好出现一次，实际 2 次`))
  })

  it('Codex 的两个反例（CFBundleVersion）：缺顶层 + 嵌套同名 → 失败；顶层 + 嵌套同名 → 成功且嵌套保留', () => {
    const source = ELECTRON_TOP_LEVEL_PLIST
    const topVersion = /\s*<key>CFBundleVersion<\/key>\s*<string>[^<]*<\/string>/
    expect((source.match(/<key>CFBundleVersion<\/key>/g) ?? []).length).toBe(1)
    expect(topVersion.test(source)).toBe(true)
    const nested = NESTED_SAME_NAME('CFBundleVersion')

    const missingTop = source.replace(topVersion, '').replace('</dict>\n</plist>', `${nested}\n</dict>\n</plist>`)
    expect(() => rewriteElectronPlist(missingTop, FIELDS)).toThrow(/CFBundleVersion 应恰好出现一次，实际 0 次/)

    const both = source.replace('</dict>\n</plist>', `${nested}\n</dict>\n</plist>`)
    const out = rewriteElectronPlist(both, FIELDS)
    expect(parsePlist(out).CFBundleVersion).toEqual({ type: 'string', text: '2.3.4' })
    expect(nestedValues(out, 'CFBundleVersion')).toEqual(['nested-original'])
    expect(out).toContain(nested)
  })

  it('正常模板（带嵌套字典与无关字段）：除 7 个顶层值外逐节点、逐行不变', () => {
    const out = rewriteElectronPlist(ELECTRON_TOP_LEVEL_PLIST, FIELDS)
    expect(canonicalNode(parseXml(out).documentElement)).toEqual(expectedTree(ELECTRON_TOP_LEVEL_PLIST, REWRITTEN))
    const before = ELECTRON_TOP_LEVEL_PLIST.split('\n')
    const after = out.split('\n')
    expect(after).toHaveLength(before.length)
    const changed = before.flatMap((line, index) => (line === after[index] ? [] : [[line, after[index]]]))
    expect(changed).toHaveLength(7)
    for (const [oldLine, newLine] of changed) {
      expect(oldLine).toMatch(/^\t<string>[^<]*<\/string>$/)
      expect(REWRITTEN.map(([, value]) => `\t<string>${value}</string>`)).toContain(newLine)
    }
  })

  it('七个字段全部校验通过才开始替换：任何一个不合格都只报错、不出结果', () => {
    const iconMissing = ELECTRON_TOP_LEVEL_PLIST.replace(topEntryPattern('CFBundleIconFile'), '\n')
    expect(() => rewriteElectronPlist(iconMissing, FIELDS)).toThrow(/CFBundleIconFile 应恰好出现一次，实际 0 次/)
    // 最后一个字段（CFBundleVersion）出错时，前面的 CFBundleName 也不会被先改掉：函数只抛错，没有返回值。
    const versionBroken = replaceEntry(ELECTRON_TOP_LEVEL_PLIST, 'CFBundleVersion', `\n\t<key>CFBundleVersion</key>\n\t<dict/>\n`)
    let returned
    try {
      returned = rewriteElectronPlist(versionBroken, FIELDS)
    } catch (error) {
      expect(error.message).toMatch(/CFBundleVersion 应是 <string>，实际 <dict>/)
    }
    expect(returned).toBeUndefined()
  })

  it.each([
    ['<true/>', 'true'],
    ['<false/>', 'false'],
    ['<real>1.5</real>', 'real'],
    ['<date>2026-12-05T00:00:00Z</date>', 'date'],
    ['<data>AAAA</data>', 'data'],
    ['<array><string>45.2.2</string></array>', 'array'],
  ])('顶层值是 %s 而不是 <string> 时明确失败', (element, type) => {
    const variant = replaceEntry(ELECTRON_TOP_LEVEL_PLIST, 'CFBundleShortVersionString', `\n\t<key>CFBundleShortVersionString</key>\n\t${element}\n`)
    expect(() => rewriteElectronPlist(variant, FIELDS)).toThrow(new RegExp(`CFBundleShortVersionString 应是 <string>，实际 <${type}>`))
  })

  it('目标 <string> 里嵌了别的元素时明确失败', () => {
    const variant = replaceEntry(ELECTRON_TOP_LEVEL_PLIST, 'CFBundleName', `\n\t<key>CFBundleName</key>\n\t<string>Elect<dict/>ron</string>\n`)
    expect(() => rewriteElectronPlist(variant, FIELDS)).toThrow(/CFBundleName 的 <string> 里嵌了别的元素/)
  })
})

describe('rewriteElectronPlist：合法的写法差异不误伤，无关内容逐字节保留', () => {
  const base = () => miniPlist(SEVEN_ORIGINAL.map((entry) => stringEntry(entry)).join(''))

  it('条目之间有注释、换行是 CRLF：照常改写，注释与 CRLF 原样', () => {
    const inner = SEVEN_ORIGINAL.map(([key, value], index) => `${index === 3 ? '<!-- halfway -->\r\n' : ''}\t<key>${key}</key>\r\n\t<string>${value}</string>\r\n`).join('')
    const plist = miniPlist(inner, { newline: '\r\n' })
    const out = rewriteElectronPlist(plist, FIELDS)
    expect(out).toContain('<!-- halfway -->\r\n')
    expect(out.match(/\r\n/g)).toHaveLength(plist.match(/\r\n/g).length)
    expect(out).not.toMatch(/(^|[^\r])\n/)
    expect(parsePlist(out).CFBundleVersion).toEqual({ type: 'string', text: '2.3.4' })
  })

  it('键名用 XML 实体写（CFBundle&#78;ame）时照样认出，键名原文不动', () => {
    const plist = replaceEntry(base(), 'CFBundleName', `\n\t<key>CFBundle&#78;ame</key>\n\t<string>Electron</string>\n`)
    const out = rewriteElectronPlist(plist, FIELDS)
    expect(out).toContain('\t<key>CFBundle&#78;ame</key>\n\t<string>IPCheck</string>')
    expect(parsePlist(out).CFBundleName).toEqual({ type: 'string', text: 'IPCheck' })
    expect(canonicalNode(parseXml(out).documentElement)).toEqual(expectedTree(plist, REWRITTEN))
  })

  it('目标值是自闭合的 <string/> 时展开成完整写法', () => {
    const plist = replaceEntry(base(), 'CFBundleIconFile', `\n\t<key>CFBundleIconFile</key>\n\t<string/>\n`)
    const out = rewriteElectronPlist(plist, FIELDS)
    expect(out).toContain('\t<key>CFBundleIconFile</key>\n\t<string>icon.icns</string>')
    expect(parsePlist(out).CFBundleIconFile).toEqual({ type: 'string', text: 'icon.icns' })
    expect(canonicalNode(parseXml(out).documentElement)).toEqual(expectedTree(plist, REWRITTEN))
  })

  it('值里有 XML 特殊字符时转义写入，解析器读回原值', () => {
    const out = setPlistString(base(), 'CFBundleName', 'A&T <x>')
    expect(out).toContain('<key>CFBundleName</key>\n\t<string>A&amp;T &lt;x&gt;</string>')
    expect(parsePlist(out).CFBundleName).toEqual({ type: 'string', text: 'A&T <x>' })
    expect(rewriteElectronPlist(base(), { ...FIELDS, name: 'R&D' })).toContain('<string>R&amp;D</string>')
    expect(() => setPlistString(base(), 'CFBundleName', `bad${String.fromCharCode(1)}char`)).toThrow(/不是可用的字符串/)
  })

  it('嵌套 array / dict 里的同名键与无关字段原样', () => {
    const block = '\t<key>CFBundleDocumentTypes</key>\n\t<array>\n\t\t<dict>\n\t\t\t<key>CFBundleName</key>\n\t\t\t<string>nested-in-array</string>\n\t\t\t<key>CFBundleTypeName</key>\n\t\t\t<string>Document</string>\n\t\t\t<key>LSTypeIsPackage</key>\n\t\t\t<true/>\n\t\t</dict>\n\t</array>\n'
    const plist = miniPlist(`${block}${SEVEN_ORIGINAL.map((entry) => stringEntry(entry)).join('')}`)
    const out = rewriteElectronPlist(plist, FIELDS)
    expect(out).toContain(`<dict>\n${block}`)
    expect(nestedValues(out, 'CFBundleName')).toEqual(['nested-in-array'])
    expect(parsePlist(out).CFBundleName).toEqual({ type: 'string', text: 'IPCheck' })
    expect(canonicalNode(parseXml(out).documentElement)).toEqual(expectedTree(plist, REWRITTEN))
  })

  it('无关的 <string> 里有 CDATA 段（内含形似标签的文字）时原样', () => {
    const block = '\t<key>Notes</key>\n\t<string><![CDATA[raw <string>not-a-tag</string> & stuff]]></string>\n'
    const plist = miniPlist(`${block}${SEVEN_ORIGINAL.map((entry) => stringEntry(entry)).join('')}`)
    const out = rewriteElectronPlist(plist, FIELDS)
    expect(out).toContain(block)
    expect(parsePlist(out).Notes).toEqual(parsePlist(plist).Notes)
  })

  it('标签里有额外空白（<key >、<string\\t>）时照常，空白原样', () => {
    const plist = replaceEntry(base(), 'CFBundleName', `\n\t<key >CFBundleName</key >\n\t<string\t>Electron</string\n>\n`)
    const out = rewriteElectronPlist(plist, FIELDS)
    expect(out).toContain('\t<key >CFBundleName</key >\n\t<string\t>IPCheck</string\n>')
    expect(parsePlist(out).CFBundleName).toEqual({ type: 'string', text: 'IPCheck' })
  })

  it('文件开头有 BOM 时照常，BOM 原样', () => {
    const plist = `\uFEFF${base()}`
    const out = rewriteElectronPlist(plist, FIELDS)
    expect(out.startsWith('\uFEFF<?xml')).toBe(true)
    expect(canonicalNode(parseXml(out).documentElement)).toEqual(expectedTree(plist, REWRITTEN))
  })

  it('setPlistString 同样只认顶层：顶层缺失或重复时报错，不碰嵌套同名键', () => {
    const nested = beforeClosingDict(base(), NESTED_SAME_NAME('CFBundleName'))
    const out = setPlistString(nested, 'CFBundleName', 'Single')
    expect(parsePlist(out).CFBundleName).toEqual({ type: 'string', text: 'Single' })
    expect(nestedValues(out, 'CFBundleName')).toEqual(['nested-original'])
    expect(() => setPlistString(base().replace(topEntryPattern('CFBundleName'), '\n'), 'CFBundleName', 'x')).toThrow(/CFBundleName 应恰好出现一次，实际 0 次/)
    expect(() => setPlistString(beforeClosingDict(base(), '\t<key>CFBundleName</key>\n\t<string>dup</string>'), 'CFBundleName', 'x')).toThrow(/实际 2 次/)
  })
})

/**
 * 生成器入口顺序：版本校验在 generate_icons.mjs 之前。
 * 在测试独占的临时目录里搭一份最小布局来运行真正的 qa_package.mjs（脚本原样复制）；图标生成
 * 换成一个只落标记文件的替身，用来观察那一步有没有被执行——真正的 generate_icons.mjs、
 * Electron 运行时、引擎与任何既有产物都不会被碰到。
 */
describe('qa_package.mjs 入口：版本校验在生成图标之前', () => {
  const SCRIPTS_DIR = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
  const TEMP_PREFIX = 'ipcheck-qa-entry-'
  const createdDirs = []
  const sentinelPlist = '<plist><dict><key>Sentinel</key><string>previous-bundle</string></dict></plist>\n'

  function layout(version) {
    const dir = mkdtempSync(path.join(realpathSync(tmpdir()), `${TEMP_PREFIX}-`))
    createdDirs.push(dir)
    mkdirSync(path.join(dir, 'scripts', 'lib'), { recursive: true })
    mkdirSync(path.join(dir, 'desktop'), { recursive: true })
    const bundle = path.join(dir, 'build', 'qa', 'IPCheck-qa-darwin-arm64.app', 'Contents')
    mkdirSync(bundle, { recursive: true })
    copyFileSync(path.join(SCRIPTS_DIR, 'qa_package.mjs'), path.join(dir, 'scripts', 'qa_package.mjs'))
    copyFileSync(path.join(SCRIPTS_DIR, 'stage_clash_kernel.mjs'), path.join(dir, 'scripts', 'stage_clash_kernel.mjs'))
    copyFileSync(path.join(SCRIPTS_DIR, 'lib', 'qa_package_lib.mjs'), path.join(dir, 'scripts', 'lib', 'qa_package_lib.mjs'))
    writeFileSync(path.join(dir, 'desktop', 'package.json'), JSON.stringify({ name: '@ipcheck/desktop', version, private: true }))
    writeFileSync(path.join(bundle, 'Info.plist'), sentinelPlist)
    return { dir, bundlePlist: path.join(bundle, 'Info.plist') }
  }

  /** 替身图标脚本：只写一个标记文件。通过环境变量拿到标记路径。 */
  function installIconProbe(dir) {
    const marker = path.join(dir, 'icons-step-ran')
    writeFileSync(
      path.join(dir, 'scripts', 'generate_icons.mjs'),
      "import { writeFileSync } from 'node:fs'\nwriteFileSync(process.env.IPCHECK_TEST_ICON_MARKER, 'ran')\n",
    )
    return marker
  }

  function run(dir, marker) {
    const env = { ...process.env, IPCHECK_TEST_ICON_MARKER: marker }
    delete env.IPCHECK_QA_ROOT
    return spawnSync(process.execPath, [path.join(dir, 'scripts', 'qa_package.mjs'), '--arch', 'arm64', '--skip-smoke'], {
      cwd: dir,
      encoding: 'utf8',
      env,
    })
  }

  afterEach(() => {
    for (const dir of createdDirs.splice(0)) {
      // 只清理本文件经 mkdtemp 建立的目录；前缀对不上就拒绝删除。
      if (!dir.startsWith(path.join(realpathSync(tmpdir()), TEMP_PREFIX))) {
        throw new Error(`拒绝清理不是本测试创建的目录：${dir}`)
      }
      rmSync(dir, { recursive: true, force: true })
      expect(existsSync(dir)).toBe(false)
    }
  })

  it.each([
    ['1.2.3-beta.1'],
    ['1.2'],
  ])('版本 %s 不可用：退出 1，图标步骤没有执行，既有 bundle 原样', (version) => {
    const { dir, bundlePlist } = layout(version)
    const marker = installIconProbe(dir)
    const result = run(dir, marker)
    expect(result.status).toBe(1)
    expect(result.stderr).toContain('版本校验失败，停止打包')
    expect(result.stderr).toContain(version)
    expect(result.stdout).not.toContain('应用版本：')
    expect(existsSync(marker)).toBe(false)
    expect(readFileSync(bundlePlist, 'utf8')).toBe(sentinelPlist)
    expect(readdirSync(path.join(dir, 'build', 'qa')).filter((name) => name.startsWith('.staging-'))).toEqual([])
  })

  it('缺 version 字段：同样在图标步骤之前失败', () => {
    const { dir, bundlePlist } = layout(undefined)
    const marker = installIconProbe(dir)
    const result = run(dir, marker)
    expect(result.status).toBe(1)
    expect(result.stderr).toContain('版本校验失败')
    expect(existsSync(marker)).toBe(false)
    expect(readFileSync(bundlePlist, 'utf8')).toBe(sentinelPlist)
  })

  it('版本可用时才走到图标步骤：标记文件出现，版本行先打印；之后因缺少构建产物退出 1，bundle 原样', () => {
    const { dir, bundlePlist } = layout('2.3.4')
    const marker = installIconProbe(dir)
    const result = run(dir, marker)
    expect(result.status).toBe(1)
    expect(result.stdout.indexOf('[qa] 应用版本：2.3.4（来自 desktop/package.json）')).toBeGreaterThan(-1)
    expect(result.stderr).toContain('缺少构建产物')
    expect(existsSync(marker)).toBe(true)
    expect(readFileSync(bundlePlist, 'utf8')).toBe(sentinelPlist)
    expect(readdirSync(path.join(dir, 'build', 'qa')).filter((name) => name.startsWith('.staging-'))).toEqual([])
  })
})
