#!/usr/bin/env node
import { build } from 'esbuild'
import { mkdir } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const desktop = path.join(root, 'desktop')
const outdir = path.join(desktop, 'dist')

await mkdir(path.join(outdir, 'main'), { recursive: true })
await mkdir(path.join(outdir, 'preload'), { recursive: true })

const common = {
  bundle: true,
  platform: 'node',
  target: 'node22',
  format: 'cjs',
  sourcemap: false,
  logLevel: 'info',
  external: ['electron'],
  absWorkingDir: desktop,
}

await build({
  ...common,
  entryPoints: [path.join(desktop, 'src/main/index.ts')],
  outfile: path.join(outdir, 'main/index.cjs'),
})

await build({
  ...common,
  entryPoints: [path.join(desktop, 'src/preload/index.ts')],
  outfile: path.join(outdir, 'preload/index.cjs'),
})

console.log('desktop 已构建：dist/main/index.cjs, dist/preload/index.cjs')
