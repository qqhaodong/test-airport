import fs from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { engineArtifactPath, engineDirName, normalizeTarget } from './target.mjs'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..')

/**
 * Intel 路径回归：取证脚本曾经用 `process.arch` 直接拼目录，得到 `darwin-x64`，
 * 而构建产物在 `darwin-amd64`，取证脚本因此找不到引擎。
 * 这里把「Node 架构名 → Go 命名」钉死，并检查所有入口都复用同一映射。
 */
describe('引擎产物路径：Node 架构名必须映射到 Go 命名', () => {
  it('Intel macOS 解析到 darwin-amd64，而不是 darwin-x64', () => {
    expect(engineDirName('darwin', 'x64')).toBe('darwin-amd64')
    expect(engineArtifactPath('/repo', 'darwin', 'x64')).toBe(
      path.join('/repo', 'build', 'engine', 'darwin-amd64', 'ipcheck-engine'),
    )
  })

  it('Apple Silicon 解析到 darwin-arm64', () => {
    expect(engineArtifactPath('/repo', 'darwin', 'arm64')).toBe(
      path.join('/repo', 'build', 'engine', 'darwin-arm64', 'ipcheck-engine'),
    )
  })

  it('Windows 带 .exe，ia32 映射到 386', () => {
    expect(engineArtifactPath('C:/repo', 'win32', 'ia32')).toBe(
      path.join('C:/repo', 'build', 'engine', 'win32-386', 'ipcheck-engine.exe'),
    )
  })

  it('IPCHECK_TARGET 的 x64 / amd64 两种写法落到同一目录', () => {
    expect(normalizeTarget('darwin-x64').dirName).toBe('darwin-amd64')
    expect(normalizeTarget('darwin-amd64').dirName).toBe('darwin-amd64')
  })
})

describe('取证入口不得自己拼 platform-arch', () => {
  const scriptFiles = fs
    .readdirSync(path.join(root, 'scripts'), { recursive: true })
    .map((entry) => String(entry))
    .filter((entry) => entry.endsWith('.mjs') && !entry.endsWith('.test.mjs'))
    // redgreen.mjs 把「历史缺陷补丁」当数据保存，其中本来就要写出缺陷写法；
    // 它属于取证数据，不是启动入口。
    .filter((entry) => !entry.endsWith(path.join('evidence', 'redgreen.mjs')))
    .map((entry) => path.posix.join('scripts', entry.replaceAll(path.sep, '/')))

  it('scripts/ 下没有任何脚本硬拼 `${process.platform}-${process.arch}`', () => {
    expect(scriptFiles.length).toBeGreaterThan(0)
    for (const relative of scriptFiles) {
      const source = fs.readFileSync(path.join(root, relative), 'utf8')
      expect(source, relative).not.toContain('${process.platform}-${process.arch}')
      expect(source, relative).not.toMatch(/arch === 'x64' \?/)
    }
  })

  it('恢复取证脚本通过共享映射解析引擎路径', () => {
    const source = fs.readFileSync(
      path.join(root, 'scripts/evidence/capture-m0gate-recovery.mjs'),
      'utf8',
    )
    expect(source).toContain("from '../lib/target.mjs'")
    expect(source).toContain('engineArtifactPath(root, process.platform, process.arch)')
  })
})
