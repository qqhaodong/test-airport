/**
 * Node 与 Go 的 CPU 架构命名映射（唯一事实来源）。
 *
 * - Node / Electron 用 `process.arch`：x64 / arm64 / ia32
 * - Go 用 `GOARCH`：amd64 / arm64 / 386
 *
 * 产物目录统一采用 Go 命名：`build/engine/<goos>-<goarch>/`，
 * 即 Intel macOS 为 `darwin-amd64`（而不是 `darwin-x64`），
 * 保证构建脚本输出目录与桌面壳查找目录完全一致。
 */
import path from 'node:path'

export const GO_ARCH_BY_NODE_ARCH = Object.freeze({
  x64: 'amd64',
  arm64: 'arm64',
  ia32: '386',
})

/** 已符合 Go 命名的架构，允许直接透传（便于 IPCHECK_TARGET=darwin-amd64）。 */
const GO_ARCH_NAMES = new Set(['amd64', 'arm64', '386', 'arm', 'riscv64'])

/**
 * Node 架构名转 Go 架构名；已是 Go 名称时原样返回。
 * @param {string} arch
 * @returns {string}
 */
export function toGoArch(arch) {
  const mapped = GO_ARCH_BY_NODE_ARCH[arch]
  if (mapped) return mapped
  if (GO_ARCH_NAMES.has(arch)) return arch
  throw new Error(
    `不支持的 CPU 架构：${arch}（支持 ${[...Object.keys(GO_ARCH_BY_NODE_ARCH), ...GO_ARCH_NAMES].join(' / ')}）`,
  )
}

/**
 * 引擎产物目录名，统一用 Go 命名。
 * @param {string} platform Node 的 process.platform
 * @param {string} arch Node 的 process.arch
 * @returns {string}
 */
export function engineDirName(platform, arch) {
  return `${platform}-${toGoArch(arch)}`
}

/**
 * 引擎可执行文件名（Windows 带 .exe）。
 * @param {string} platform
 * @returns {string}
 */
export function engineBinaryName(platform) {
  return platform === 'win32' ? 'ipcheck-engine.exe' : 'ipcheck-engine'
}

/**
 * 引擎产物绝对路径，构建脚本与桌面壳共用同一套规则。
 * @param {string} root 仓库根目录
 * @param {string} platform
 * @param {string} arch
 * @returns {string}
 */
export function engineArtifactPath(root, platform, arch) {
  return path.join(root, 'build', 'engine', engineDirName(platform, arch), engineBinaryName(platform))
}

/**
 * 解析 IPCHECK_TARGET（`<os>-<arch>`，arch 可用 x64 或 amd64）。
 * @param {string} target
 * @returns {{ platform: string, arch: string, goArch: string, dirName: string }}
 */
export function normalizeTarget(target) {
  const separator = target.indexOf('-')
  if (separator <= 0 || separator === target.length - 1) {
    throw new Error(`IPCHECK_TARGET 格式应为 <os>-<arch>，收到 ${target}`)
  }
  const platform = target.slice(0, separator)
  const arch = target.slice(separator + 1)
  const goArch = toGoArch(arch)
  if (!/^[a-z0-9]+$/.test(platform)) {
    throw new Error(`IPCHECK_TARGET 的 os 段不合法：${platform}`)
  }
  return { platform, arch, goArch, dirName: `${platform}-${goArch}` }
}
