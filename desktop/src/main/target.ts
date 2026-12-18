import { engineArtifactPath } from '../../../scripts/lib/target.mjs'

/**
 * 桌面壳查找引擎二进制的唯一入口。
 *
 * 目录规则来自 scripts/lib/target.mjs（与构建脚本共用）：
 * `<platform>-<goarch>`，例如 darwin-arm64、darwin-amd64。
 * Windows 上 Node 的 x64 也必须落到 amd64 目录，否则 Intel 机器会找不到产物。
 */
export function engineBinaryPath(root: string, platform: string, arch: string): string {
  return engineArtifactPath(root, platform, arch)
}
