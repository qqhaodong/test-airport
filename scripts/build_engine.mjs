#!/usr/bin/env node
/**
 * 构建 Go 引擎二进制。
 *
 * 默认构建当前平台；也可用 IPCHECK_TARGET 交叉编译，例如：
 *   IPCHECK_TARGET=darwin-x64 pnpm build:engine      （x64 会规范化为 GOARCH=amd64）
 *   IPCHECK_TARGET=darwin-arm64 pnpm build:engine
 *
 * 输出：build/engine/<goos>-<goarch>/ipcheck-engine
 * 目录命名与 desktop 壳层的查找规则共用 scripts/lib/target.mjs，二者不会漂移。
 */
import { execFileSync } from 'node:child_process'
import { mkdirSync, readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { engineArtifactPath, normalizeTarget, toGoArch } from './lib/target.mjs'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const engineDir = path.join(root, 'engine')
const version = JSON.parse(readFileSync(path.join(root, 'package.json'), 'utf8')).version

const target = process.env.IPCHECK_TARGET
const resolved = target
  ? normalizeTarget(target)
  : { platform: process.platform, arch: process.arch, goArch: toGoArch(process.arch) }
const { platform: goos, goArch: goarch } = resolved

const binary = engineArtifactPath(root, goos, goarch)

// C1 构建闸门：正式版本锁必须完整（版本 + 每个资产的压缩/产物摘要 + 官方前缀）。
// 空摘要在这里就让构建失败，避免产出"启动后才发现没有可校验内核"的安装包。
// 用 -json 校验「该用例真的执行并通过」：否则用例被删/改名时 `go test -run`
// 会以 "no tests to run" 静默退出 0，闸门形同虚设。
let gateOutput = ''
try {
  gateOutput = execFileSync(
    'go',
    ['test', '-json', '-count=1', '-run', '^TestDefaultLockIsProductionReady$', './internal/kernel'],
    { cwd: engineDir, stdio: 'pipe', encoding: 'utf8', env: { ...process.env, GOOS: '', GOARCH: '' } },
  )
} catch (error) {
  process.stderr.write(`${error.stdout ?? ''}${error.stderr ?? ''}`)
  console.error('内核版本锁未通过构建闸门：请补齐官方版本与资产/产物摘要后再构建。')
  process.exit(1)
}
const gatePassed = gateOutput.split('\n').some((line) => {
  try {
    const event = JSON.parse(line)
    return event.Action === 'pass' && event.Test === 'TestDefaultLockIsProductionReady'
  } catch {
    return false
  }
})
if (!gatePassed) {
  process.stderr.write(gateOutput)
  console.error('内核版本锁构建闸门未真实执行：TestDefaultLockIsProductionReady 没有 pass 事件，拒绝构建。')
  process.exit(1)
}
console.log('内核版本锁构建闸门：PASS（版本与三个平台的压缩/产物摘要均已锁定）')

mkdirSync(path.dirname(binary), { recursive: true })

execFileSync(
  'go',
  [
    'build',
    '-trimpath',
    '-ldflags',
    `-s -w -X main.version=${version}`,
    '-o',
    binary,
    './cmd/ipcheck-engine',
  ],
  {
    cwd: engineDir,
    stdio: 'inherit',
    env: {
      ...process.env,
      CGO_ENABLED: '0',
      GOOS: goos === 'win32' ? 'windows' : goos,
      GOARCH: goarch,
    },
  },
)

const crossHint = goos === process.platform && goarch === toGoArch(process.arch) ? '' : '（交叉编译）'
console.log(
  `engine 已构建：${path.relative(root, binary)}（GOOS=${goos === 'win32' ? 'windows' : goos} GOARCH=${goarch} v${version}）${crossHint}`,
)
