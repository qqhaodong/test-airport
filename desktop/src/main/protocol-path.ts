import fs from 'node:fs'
import path from 'node:path'

/**
 * 把 app:// 请求映射到 frontend/dist 内的文件。
 * - 无扩展名的路径回退 index.html（前端路由）
 * - 任何越出根目录的路径返回 null
 */
export function resolveAssetPath(root: string, requestUrl: string): string | null {
  let pathname: string
  try {
    if (requestUrl.includes('://')) {
      const parsed = new URL(requestUrl)
      if (parsed.protocol !== 'app:') return null
      pathname = parsed.pathname
    } else {
      pathname = requestUrl.split('?')[0] ?? '/'
    }
  } catch {
    return null
  }

  let decoded: string
  try {
    decoded = decodeURIComponent(pathname)
  } catch {
    return null
  }
  if (decoded.includes('\0')) return null

  const normalized = path.posix.normalize(decoded.startsWith('/') ? decoded : `/${decoded}`)
  const rootResolved = path.resolve(root)
  const relative = normalized.replace(/^\/+/, '')
  if (!relative) return path.join(rootResolved, 'index.html')

  const candidate = path.resolve(rootResolved, relative)
  if (candidate !== rootResolved && !candidate.startsWith(rootResolved + path.sep)) {
    return null
  }
  if (path.extname(candidate) === '') {
    return path.join(rootResolved, 'index.html')
  }
  return candidate
}

/**
 * 在字符串前缀校验之上再做一次 realpath 校验。
 *
 * `resolveAssetPath` 只比较字面路径，dist 内一个指向 `/etc/passwd` 的符号链接
 * 依然满足前缀条件；这里把 root 与目标都展开成真实路径后比较，
 * 符号链接逃逸（文件或目录）一律返回 null。文件不存在同样返回 null。
 */
export function resolveRealAssetPath(root: string, candidate: string): string | null {
  let realRoot: string
  let realCandidate: string
  try {
    realRoot = fs.realpathSync(root)
    realCandidate = fs.realpathSync(candidate)
  } catch {
    return null
  }
  if (realCandidate === realRoot) return null
  if (!realCandidate.startsWith(realRoot + path.sep)) return null
  return realCandidate
}
