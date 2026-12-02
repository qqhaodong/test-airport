#!/usr/bin/env node
import { execFileSync } from 'node:child_process'
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, rmSync } from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const assetsDir = path.join(root, 'desktop', 'assets')
const sourceSvg = path.join(assetsDir, 'icon.svg')
const publicDir = path.join(root, 'frontend', 'public')
const tempDir = mkdtempSync(path.join(os.tmpdir(), 'ipcheck-icons-'))
const iconsetDir = path.join(tempDir, 'IPCheck.iconset')

function run(command, args) {
  execFileSync(command, args, { stdio: 'inherit' })
}

function renderIcon(filename, size) {
  run('sips', [
    '-s',
    'format',
    'png',
    '-z',
    String(size),
    String(size),
    sourceSvg,
    '--out',
    path.join(iconsetDir, filename),
  ])
}

try {
  mkdirSync(iconsetDir, { recursive: true })
  mkdirSync(publicDir, { recursive: true })
  if (process.platform !== 'darwin') {
    if (!existsSync(path.join(assetsDir, 'icon.png'))) throw new Error('缺少 desktop/assets/icon.png')
    copyFileSync(sourceSvg, path.join(publicDir, 'icon.svg'))
  } else {
  renderIcon('icon_16x16.png', 16)
  renderIcon('icon_16x16@2x.png', 32)
  renderIcon('icon_32x32.png', 32)
  renderIcon('icon_32x32@2x.png', 64)
  renderIcon('icon_128x128.png', 128)
  renderIcon('icon_128x128@2x.png', 256)
  renderIcon('icon_256x256.png', 256)
  renderIcon('icon_256x256@2x.png', 512)
  renderIcon('icon_512x512.png', 512)
  renderIcon('icon_512x512@2x.png', 1024)

  run('iconutil', [
    '--convert',
    'icns',
    '--output',
    path.join(assetsDir, 'icon.icns'),
    iconsetDir,
  ])
  run('sips', ['-s', 'format', 'png', '-z', '512', '512', sourceSvg, '--out', path.join(assetsDir, 'icon.png')])
  copyFileSync(sourceSvg, path.join(publicDir, 'icon.svg'))
  }
} finally {
  rmSync(tempDir, { recursive: true, force: true })
}

console.log(process.platform === 'darwin' ? '应用图标已生成：PNG、ICNS、前端 favicon' : '使用现有 PNG 图标并更新前端 favicon')
