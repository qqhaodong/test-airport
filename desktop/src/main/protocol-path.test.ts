import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { afterAll, beforeAll, describe, expect, it } from 'vitest'
import { resolveAssetPath, resolveRealAssetPath } from './protocol-path'

const fakeRoot = path.resolve('/tmp/ipcheck-frontend')

describe('app:// 静态资源解析', () => {
  it('根路径与前端路由回退 index.html', () => {
    expect(resolveAssetPath(fakeRoot, 'app://ipcheck/')).toBe(path.join(fakeRoot, 'index.html'))
    expect(resolveAssetPath(fakeRoot, '/overview')).toBe(path.join(fakeRoot, 'index.html'))
    expect(resolveAssetPath(fakeRoot, 'app://ipcheck/settings/security?tab=1')).toBe(
      path.join(fakeRoot, 'index.html'),
    )
  })

  it('带扩展名的资源映射到 dist 内对应文件', () => {
    expect(resolveAssetPath(fakeRoot, 'app://ipcheck/assets/index-abc.js')).toBe(
      path.join(fakeRoot, 'assets', 'index-abc.js'),
    )
    expect(resolveAssetPath(fakeRoot, '/assets/app.css')).toBe(
      path.join(fakeRoot, 'assets', 'app.css'),
    )
  })

  it('拒绝非 app 协议与空字节', () => {
    expect(resolveAssetPath(fakeRoot, 'https://example.com/app.js')).toBeNull()
    expect(resolveAssetPath(fakeRoot, 'app://ipcheck/assets/%00.js')).toBeNull()
    expect(resolveAssetPath(fakeRoot, 'app://ipcheck/%E0%A4%A')).toBeNull()
  })

  it('路径穿越无法越出 dist 根目录', () => {
    const attempts = [
      'app://ipcheck/../../etc/passwd',
      'app://ipcheck/%2e%2e/%2e%2e/etc/passwd',
      '/../package.json',
    ]
    for (const attempt of attempts) {
      const resolved = resolveAssetPath(fakeRoot, attempt)
      expect(resolved === null || resolved.startsWith(fakeRoot + path.sep)).toBe(true)
    }
  })
})

/**
 * 字符串前缀校验擋不住符号链接：dist 内一个指向 /etc 的链接在字面上仍在 root 内。
 * 这些用例用真实临时目录 + 真实 symlink 验证 realpath 二次校验。
 */
describe('符号链接逃逸', () => {
  let workRoot = ''
  let distRoot = ''
  let outsideFile = ''
  let linkedDist = ''

  beforeAll(() => {
    workRoot = fs.mkdtempSync(path.join(os.tmpdir(), 'ipcheck-symlink-'))
    distRoot = path.join(workRoot, 'dist')
    fs.mkdirSync(path.join(distRoot, 'assets'), { recursive: true })
    fs.writeFileSync(path.join(distRoot, 'index.html'), '<!doctype html><title>ok</title>')
    fs.writeFileSync(path.join(distRoot, 'assets', 'app.js'), 'console.log(1)')

    outsideFile = path.join(workRoot, 'secret.txt')
    fs.writeFileSync(outsideFile, 'TOP SECRET')
    fs.symlinkSync(outsideFile, path.join(distRoot, 'leak.txt'))
    fs.symlinkSync(workRoot, path.join(distRoot, 'escape-dir'))
    fs.symlinkSync(path.join(distRoot, 'assets'), path.join(distRoot, 'assets-link'))

    linkedDist = path.join(workRoot, 'dist-link')
    fs.symlinkSync(distRoot, linkedDist)
  })

  afterAll(() => {
    fs.rmSync(workRoot, { recursive: true, force: true })
  })

  it('dist 内的普通文件通过 realpath 校验', () => {
    const resolved = resolveAssetPath(distRoot, 'app://ipcheck/assets/app.js')
    expect(resolved).not.toBeNull()
    expect(resolveRealAssetPath(distRoot, resolved as string)).toBe(
      fs.realpathSync(path.join(distRoot, 'assets', 'app.js')),
    )
  })

  it('指向 dist 外的文件符号链接被拒绝', () => {
    const resolved = resolveAssetPath(distRoot, 'app://ipcheck/leak.txt')
    // 字符串层面看起来合法，这正是旧实现的漏洞
    expect(resolved).toBe(path.join(distRoot, 'leak.txt'))
    expect(resolveRealAssetPath(distRoot, resolved as string)).toBeNull()
  })

  it('指向 dist 外的目录符号链接被拒绝', () => {
    const resolved = resolveAssetPath(distRoot, 'app://ipcheck/escape-dir/secret.txt')
    expect(resolved).toBe(path.join(distRoot, 'escape-dir', 'secret.txt'))
    expect(resolveRealAssetPath(distRoot, resolved as string)).toBeNull()
  })

  it('指向 dist 内部的符号链接仍被允许', () => {
    const resolved = resolveAssetPath(distRoot, 'app://ipcheck/assets-link/app.js')
    expect(resolveRealAssetPath(distRoot, resolved as string)).toBe(
      fs.realpathSync(path.join(distRoot, 'assets', 'app.js')),
    )
  })

  it('dist 根本身是符号链接时，内部文件依然允许', () => {
    const resolved = resolveAssetPath(linkedDist, 'app://ipcheck/assets/app.js')
    expect(resolveRealAssetPath(linkedDist, resolved as string)).toBe(
      fs.realpathSync(path.join(distRoot, 'assets', 'app.js')),
    )
  })

  it('不存在的文件返回 null，不会把错误抛给协议处理', () => {
    const resolved = resolveAssetPath(distRoot, 'app://ipcheck/assets/missing.js')
    expect(resolveRealAssetPath(distRoot, resolved as string)).toBeNull()
  })
})
