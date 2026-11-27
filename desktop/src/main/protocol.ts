import { net, protocol } from 'electron'
import { statSync } from 'node:fs'
import { pathToFileURL } from 'node:url'
import { resolveAssetPath, resolveRealAssetPath } from './protocol-path'

let registered = false

/** 注册 app:// 协议：只服务 frontend/dist，未命中的文件返回 404，不加载远程页面。 */
export function registerAppProtocol(frontendRoot: string): void {
  if (registered) return
  registered = true

  protocol.handle('app', async (request) => {
    const notFound = () =>
      new Response('Not Found', {
        status: 404,
        headers: { 'content-type': 'text/plain; charset=utf-8' },
      })

    const literalPath = resolveAssetPath(frontendRoot, request.url)
    if (!literalPath) return notFound()

    // 二次校验：展开符号链接后仍必须落在 dist 内（realpath 同时覆盖「文件不存在」）。
    const filePath = resolveRealAssetPath(frontendRoot, literalPath)
    if (!filePath) return notFound()

    let isFile = false
    try {
      isFile = statSync(filePath).isFile()
    } catch {
      isFile = false
    }
    if (!isFile) return notFound()

    return net.fetch(pathToFileURL(filePath).toString())
  })
}
