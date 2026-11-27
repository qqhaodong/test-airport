#!/usr/bin/env node
/**
 * 从 openapi.yaml 生成路由表，避免 TS 客户端与 Go handler 的路径漂移。
 * M0 只生成方法/路径/operationId/鉴权标记；响应类型在 contracts/src/index.ts 手写并与 Go 测试对齐。
 */
import { mkdir, readFile, writeFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const specFile = path.join(root, 'packages/contracts/openapi.yaml')
const outFile = path.join(root, 'packages/contracts/src/generated/routes.ts')

const raw = await readFile(specFile, 'utf8')
const lines = raw.split('\n')

let inPaths = false
let current = null
const routes = []

for (const line of lines) {
  if (line === 'paths:') {
    inPaths = true
    continue
  }
  if (inPaths && /^[a-zA-Z]/.test(line)) {
    inPaths = false
  }
  if (!inPaths) continue

  const pathMatch = /^ {2}(\/\S+):\s*$/.exec(line)
  if (pathMatch) {
    current = { path: pathMatch[1], method: '', operationId: '', auth: true }
    routes.push(current)
    continue
  }

  const methodMatch = /^ {4}(get|post|put|patch|delete):\s*$/.exec(line)
  if (methodMatch && current) {
    current.method = methodMatch[1].toUpperCase()
    continue
  }

  const opMatch = /^ {6}operationId:\s*(\S+)\s*$/.exec(line)
  if (opMatch && current) {
    current.operationId = opMatch[1]
    continue
  }

  if (current && /^ {6}security:\s*\[\]\s*$/.test(line)) {
    current.auth = false
  }
}

if (routes.length === 0) {
  throw new Error('openapi.yaml 未解析出任何路由，请检查 paths 段格式')
}
for (const route of routes) {
  if (!route.method || !route.operationId) {
    throw new Error(`路由 ${route.path} 缺少 method 或 operationId`)
  }
}

const body = routes
  .map(
    (route) =>
      `  { method: '${route.method}', path: '${route.path}', operationId: '${route.operationId}', auth: ${route.auth} },`,
  )
  .join('\n')

const output = `/**
 * 由 scripts/gen_contracts.mjs 从 packages/contracts/openapi.yaml 生成。
 * 不要手改；改契约后运行 \`pnpm gen:contracts\`。
 */
export const API_ROUTES = [
${body}
] as const

export type ApiRoute = (typeof API_ROUTES)[number]
`

await mkdir(path.dirname(outFile), { recursive: true })
await writeFile(outFile, output, 'utf8')
console.log(`契约路由已生成：${path.relative(root, outFile)}（${routes.length} 条）`)
