import path from 'node:path'
import { describe, expect, it } from 'vitest'
import {
  engineArtifactPath,
  engineDirName,
  normalizeTarget,
  toGoArch,
} from '../../../scripts/lib/target.mjs'
import { engineBinaryPath } from './target'

/**
 * 这些用例针对审查发现的真实缺陷：Node 的 `x64` 曾被直接当作 GOARCH 使用，
 * 并与 Electron 查找目录（`<platform>-<process.arch>`）不一致，
 * 导致 Intel Mac 上 `go build` 失败且产物目录与查找目录对不上。
 */
describe('架构映射（Node → Go）', () => {
  it('把 Intel 的 x64 映射为 amd64', () => {
    expect(toGoArch('x64')).toBe('amd64')
  })

  it('arm64 保持不变', () => {
    expect(toGoArch('arm64')).toBe('arm64')
  })

  it('已是 Go 命名时原样透传', () => {
    expect(toGoArch('amd64')).toBe('amd64')
    expect(toGoArch('386')).toBe('386')
  })

  it('未知架构直接报错，不静默降级', () => {
    expect(() => toGoArch('mips64')).toThrow(/不支持的 CPU 架构/)
  })

  it('目录名统一使用 Go 命名', () => {
    expect(engineDirName('darwin', 'x64')).toBe('darwin-amd64')
    expect(engineDirName('darwin', 'arm64')).toBe('darwin-arm64')
    expect(engineDirName('win32', 'x64')).toBe('win32-amd64')
  })

  it('IPCHECK_TARGET 同时接受 x64 与 amd64 两种写法', () => {
    expect(normalizeTarget('darwin-x64').dirName).toBe('darwin-amd64')
    expect(normalizeTarget('darwin-amd64').dirName).toBe('darwin-amd64')
    expect(normalizeTarget('darwin-arm64').dirName).toBe('darwin-arm64')
    expect(() => normalizeTarget('darwin')).toThrow(/格式应为/)
  })
})

describe('桌面壳查找路径与构建脚本产物路径一致', () => {
  const root = '/tmp/ipcheck-root'

  it('Intel macOS 查找 darwin-amd64/ipcheck-engine', () => {
    expect(engineBinaryPath(root, 'darwin', 'x64')).toBe(
      path.join(root, 'build', 'engine', 'darwin-amd64', 'ipcheck-engine'),
    )
  })

  it('Apple Silicon 查找 darwin-arm64/ipcheck-engine', () => {
    expect(engineBinaryPath(root, 'darwin', 'arm64')).toBe(
      path.join(root, 'build', 'engine', 'darwin-arm64', 'ipcheck-engine'),
    )
  })

  it('Windows 产物带 .exe 后缀', () => {
    expect(engineBinaryPath(root, 'win32', 'x64')).toBe(
      path.join(root, 'build', 'engine', 'win32-amd64', 'ipcheck-engine.exe'),
    )
  })

  it.each([
    ['darwin', 'x64'],
    ['darwin', 'arm64'],
    ['linux', 'x64'],
    ['win32', 'x64'],
  ])('平台 %s / 架构 %s 两侧路径完全相同', (platform, arch) => {
    expect(engineBinaryPath(root, platform, arch)).toBe(engineArtifactPath(root, platform, arch))
  })
})
