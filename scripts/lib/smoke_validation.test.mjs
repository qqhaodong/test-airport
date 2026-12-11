import { describe, it, expect, afterEach } from 'vitest'
import { mkdtempSync, mkdirSync, writeFileSync, rmSync } from 'node:fs'
import { deflateSync } from 'node:zlib'
import { tmpdir } from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { resolveSmokePaths } from './smoke_paths.mjs'
import { verifySmokeResults } from './smoke_verify.mjs'

const __dirname = path.dirname(fileURLToPath(import.meta.url))
const root = path.resolve(__dirname, '../..')

const testDirs = []

afterEach(() => {
  for (const dir of testDirs) {
    rmSync(dir, { recursive: true, force: true })
  }
  testDirs.length = 0
})

function createTestDir(prefix = 'smoke-test') {
  const dir = mkdtempSync(path.join(tmpdir(), `${prefix}-`))
  testDirs.push(dir)
  return dir
}

function calculateCRC(buffer) {
  let crc = 0xFFFFFFFF
  for (let i = 0; i < buffer.length; i++) {
    crc = crc ^ buffer[i]
    for (let j = 0; j < 8; j++) {
      crc = (crc >>> 1) ^ ((crc & 1) ? 0xEDB88320 : 0)
    }
  }
  return (crc ^ 0xFFFFFFFF) >>> 0
}

function createPNGChunk(type, data) {
  const length = Buffer.alloc(4)
  length.writeUInt32BE(data.length, 0)
  const typeBuffer = Buffer.from(type, 'ascii')
  const crc = calculateCRC(Buffer.concat([typeBuffer, data]))
  const crcBuffer = Buffer.alloc(4)
  crcBuffer.writeUInt32BE(crc, 0)
  return Buffer.concat([length, typeBuffer, data, crcBuffer])
}

function createValidPNG(uniqueContent = '') {
  const signature = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])
  const width = 10 + uniqueContent.length
  const height = 10
  const ihdrData = Buffer.alloc(13)
  ihdrData.writeUInt32BE(width, 0)
  ihdrData.writeUInt32BE(height, 4)
  ihdrData.writeUInt8(8, 8)
  ihdrData.writeUInt8(2, 9)
  ihdrData.writeUInt8(0, 10)
  ihdrData.writeUInt8(0, 11)
  ihdrData.writeUInt8(0, 12)
  const ihdrChunk = createPNGChunk('IHDR', ihdrData)
  const rowData = Buffer.alloc(height * (1 + 3 * width))
  
  // 生成唯一的像素数据：基于 uniqueContent 的哈希
  const contentHash = Math.abs(uniqueContent.split('').reduce((acc, char) => {
    return ((acc << 5) - acc) + char.charCodeAt(0)
  }, 0))
  
  for (let y = 0; y < height; y++) {
    rowData.writeUInt8(0, y * (1 + 3 * width))
    for (let x = 0; x < width; x++) {
      const offset = y * (1 + 3 * width) + 1 + x * 3
      // 使用按位与确保值在 0-255 范围内
      const seed = contentHash + x + y * width
      rowData.writeUInt8((seed * 7) & 0xFF, offset)      // R
      rowData.writeUInt8((seed * 13) & 0xFF, offset + 1) // G
      rowData.writeUInt8((seed * 19) & 0xFF, offset + 2) // B
    }
  }
  
  const compressedData = deflateSync(rowData)
  const idatChunk = createPNGChunk('IDAT', compressedData)
  const iendChunk = createPNGChunk('IEND', Buffer.alloc(0))
  return Buffer.concat([signature, ihdrChunk, idatChunk, iendChunk])
}

function createTruncatedPNG() {
  return Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])
}

function createPNGWithOnlyIHDR() {
  const signature = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])
  const ihdrData = Buffer.alloc(13)
  ihdrData.writeUInt32BE(10, 0)
  ihdrData.writeUInt32BE(10, 4)
  ihdrData.writeUInt8(8, 8)
  ihdrData.writeUInt8(2, 9)
  ihdrData.writeUInt8(0, 10)
  ihdrData.writeUInt8(0, 11)
  ihdrData.writeUInt8(0, 12)
  const ihdrChunk = createPNGChunk('IHDR', ihdrData)
  return Buffer.concat([signature, ihdrChunk])
}

function createPNGWithCorruptedIDAT() {
  const signature = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])
  const ihdrData = Buffer.alloc(13)
  ihdrData.writeUInt32BE(10, 0)
  ihdrData.writeUInt32BE(10, 4)
  ihdrData.writeUInt8(8, 8)
  ihdrData.writeUInt8(2, 9)
  ihdrData.writeUInt8(0, 10)
  ihdrData.writeUInt8(0, 11)
  ihdrData.writeUInt8(0, 12)
  const ihdrChunk = createPNGChunk('IHDR', ihdrData)
  const corruptedData = Buffer.from('this is not valid zlib data')
  const idatChunk = createPNGChunk('IDAT', corruptedData)
  const iendChunk = createPNGChunk('IEND', Buffer.alloc(0))
  return Buffer.concat([signature, ihdrChunk, idatChunk, iendChunk])
}

function createPNGWithBadCRC() {
  const signature = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])
  const ihdrData = Buffer.alloc(13)
  ihdrData.writeUInt32BE(10, 0)
  ihdrData.writeUInt32BE(10, 4)
  ihdrData.writeUInt8(8, 8)
  ihdrData.writeUInt8(2, 9)
  ihdrData.writeUInt8(0, 10)
  ihdrData.writeUInt8(0, 11)
  ihdrData.writeUInt8(0, 12)
  const length = Buffer.alloc(4)
  length.writeUInt32BE(ihdrData.length, 0)
  const typeBuffer = Buffer.from('IHDR', 'ascii')
  const badCRC = Buffer.from([0xFF, 0xFF, 0xFF, 0xFF])
  const ihdrChunk = Buffer.concat([length, typeBuffer, ihdrData, badCRC])
  return Buffer.concat([signature, ihdrChunk])
}

describe('resolveSmokePaths', () => {
  it('should resolve default paths', () => {
    const paths = resolveSmokePaths({}, root)
    expect(paths.evidenceDir).toContain('build')
    expect(paths.evidenceDir).toContain('smoke-evidence')
    expect(paths.userData).toContain('build')
    expect(paths.userData).toContain('smoke-user-data')
  })
})

describe('verifySmokeResults', () => {
  it('should fail with non-zero exit code', () => {
    const result = verifySmokeResults({
      exitCode: 1,
      screenshot: '/nonexistent',
      reportPath: '/nonexistent',
    })
    expect(result.success).toBe(false)
  })

  it('should fail when files do not exist', () => {
    const result = verifySmokeResults({
      exitCode: 0,
      screenshot: '/nonexistent.png',
      reportPath: '/nonexistent.json',
    })
    expect(result.success).toBe(false)
  })

  it('should fail with missing required fields', () => {
    const testDir = createTestDir()
    const screenshot = path.join(testDir, 'test.png')
    const reportPath = path.join(testDir, 'report.json')
    writeFileSync(screenshot, createValidPNG())
    writeFileSync(reportPath, JSON.stringify({ nav: [] }))
    const result = verifySmokeResults({ exitCode: 0, screenshot, reportPath })
    expect(result.success).toBe(false)
    expect(result.error).toContain('必要字段')
  })

  it('should fail with truncated PNG (signature only)', () => {
    const testDir = createTestDir()
    const screenshot = path.join(testDir, 'test.png')
    const reportPath = path.join(testDir, 'report.json')
    const pagesDir = path.join(testDir, 'pages')
    mkdirSync(pagesDir, { recursive: true })
    
    writeFileSync(screenshot, createTruncatedPNG())
    
    const routes = ['/overview', '/nodes', '/runs', '/trends', '/recommend', '/export', '/settings']
    const themes = ['light', 'dark']
    const pageScreenshots = []
    const pages = []
    
    for (const theme of themes) {
      for (const route of routes) {
        const p = path.join(pagesDir, `${route.slice(1)}-${theme}.png`)
        writeFileSync(p, createValidPNG(`${route}-${theme}`))
        pageScreenshots.push(p)
        pages.push({
          route,
          theme,
          heading: '概览',
          active: '概览',
          screenshot: p,
        })
      }
    }
    
    const report = {
      nav: ['概览', '节点管理', '检查任务', '趋势分析', '节点推荐', '配置导出', '设置'],
      heading: '概览',
      engineStatus: { status: 'ready' },
      pages,
      failures: [],
      screenshots: { overview: screenshot, pages: pageScreenshots },
    }
    writeFileSync(reportPath, JSON.stringify(report))
    
    const result = verifySmokeResults({ exitCode: 0, screenshot, reportPath })
    expect(result.success).toBe(false)
    expect(result.error).toContain('PNG')
  })

  it('should fail with PNG containing only IHDR', () => {
    const testDir = createTestDir()
    const screenshot = path.join(testDir, 'test.png')
    const reportPath = path.join(testDir, 'report.json')
    const pagesDir = path.join(testDir, 'pages')
    mkdirSync(pagesDir, { recursive: true })
    
    writeFileSync(screenshot, createPNGWithOnlyIHDR())
    
    const routes = ['/overview', '/nodes', '/runs', '/trends', '/recommend', '/export', '/settings']
    const themes = ['light', 'dark']
    const pageScreenshots = []
    const pages = []
    
    for (const theme of themes) {
      for (const route of routes) {
        const p = path.join(pagesDir, `${route.slice(1)}-${theme}.png`)
        writeFileSync(p, createValidPNG(`${route}-${theme}`))
        pageScreenshots.push(p)
        pages.push({
          route,
          theme,
          heading: '概览',
          active: '概览',
          screenshot: p,
        })
      }
    }
    
    const report = {
      nav: ['概览', '节点管理', '检查任务', '趋势分析', '节点推荐', '配置导出', '设置'],
      heading: '概览',
      engineStatus: { status: 'ready' },
      pages,
      failures: [],
      screenshots: { overview: screenshot, pages: pageScreenshots },
    }
    writeFileSync(reportPath, JSON.stringify(report))
    
    const result = verifySmokeResults({ exitCode: 0, screenshot, reportPath })
    expect(result.success).toBe(false)
  })

  it('should fail with corrupted IDAT data', () => {
    const testDir = createTestDir()
    const screenshot = path.join(testDir, 'test.png')
    const reportPath = path.join(testDir, 'report.json')
    const pagesDir = path.join(testDir, 'pages')
    mkdirSync(pagesDir, { recursive: true })
    
    writeFileSync(screenshot, createPNGWithCorruptedIDAT())
    
    const routes = ['/overview', '/nodes', '/runs', '/trends', '/recommend', '/export', '/settings']
    const themes = ['light', 'dark']
    const pageScreenshots = []
    const pages = []
    
    for (const theme of themes) {
      for (const route of routes) {
        const p = path.join(pagesDir, `${route.slice(1)}-${theme}.png`)
        writeFileSync(p, createValidPNG(`${route}-${theme}`))
        pageScreenshots.push(p)
        pages.push({
          route,
          theme,
          heading: '概览',
          active: '概览',
          screenshot: p,
        })
      }
    }
    
    const report = {
      nav: ['概览', '节点管理', '检查任务', '趋势分析', '节点推荐', '配置导出', '设置'],
      heading: '概览',
      engineStatus: { status: 'ready' },
      pages,
      failures: [],
      screenshots: { overview: screenshot, pages: pageScreenshots },
    }
    writeFileSync(reportPath, JSON.stringify(report))
    
    const result = verifySmokeResults({ exitCode: 0, screenshot, reportPath })
    expect(result.success).toBe(false)
    expect(result.error).toContain('解压缩失败')
  })

  it('should fail with bad CRC', () => {
    const testDir = createTestDir()
    const screenshot = path.join(testDir, 'test.png')
    const reportPath = path.join(testDir, 'report.json')
    const pagesDir = path.join(testDir, 'pages')
    mkdirSync(pagesDir, { recursive: true })
    
    writeFileSync(screenshot, createPNGWithBadCRC())
    
    const routes = ['/overview', '/nodes', '/runs', '/trends', '/recommend', '/export', '/settings']
    const themes = ['light', 'dark']
    const pageScreenshots = []
    const pages = []
    
    for (const theme of themes) {
      for (const route of routes) {
        const p = path.join(pagesDir, `${route.slice(1)}-${theme}.png`)
        writeFileSync(p, createValidPNG(`${route}-${theme}`))
        pageScreenshots.push(p)
        pages.push({
          route,
          theme,
          heading: '概览',
          active: '概览',
          screenshot: p,
        })
      }
    }
    
    const report = {
      nav: ['概览', '节点管理', '检查任务', '趋势分析', '节点推荐', '配置导出', '设置'],
      heading: '概览',
      engineStatus: { status: 'ready' },
      pages,
      failures: [],
      screenshots: { overview: screenshot, pages: pageScreenshots },
    }
    writeFileSync(reportPath, JSON.stringify(report))
    
    const result = verifySmokeResults({ exitCode: 0, screenshot, reportPath })
    expect(result.success).toBe(false)
    expect(result.error).toContain('CRC 校验失败')
  })

  it('should fail when page screenshot not in screenshots.pages', () => {
    const testDir = createTestDir()
    const screenshot = path.join(testDir, 'test.png')
    const reportPath = path.join(testDir, 'report.json')
    const pagesDir = path.join(testDir, 'pages')
    mkdirSync(pagesDir, { recursive: true })
    
    writeFileSync(screenshot, createValidPNG('main'))
    
    const routes = ['/overview', '/nodes', '/runs', '/trends', '/recommend', '/export', '/settings']
    const headings = {
      '/overview': '概览',
      '/nodes': '节点管理',
      '/runs': '检查任务',
      '/trends': '趋势分析',
      '/recommend': '节点推荐',
      '/export': '配置导出',
      '/settings': '设置',
    }
    const themes = ['light', 'dark']
    const pageScreenshots = []
    const pages = []
    
    for (const theme of themes) {
      for (const route of routes) {
        const p = path.join(pagesDir, `${route.slice(1)}-${theme}.png`)
        writeFileSync(p, createValidPNG(`${route}-${theme}`))
        pageScreenshots.push(p)
        pages.push({
          route,
          theme,
          heading: headings[route],
          active: headings[route],
          screenshot: p,
        })
      }
    }
    
    // 添加一个不在 screenshots.pages 中的页面
    pages[0].screenshot = path.join(pagesDir, 'nonexistent.png')
    
    const report = {
      nav: ['概览', '节点管理', '检查任务', '趋势分析', '节点推荐', '配置导出', '设置'],
      heading: '概览',
      engineStatus: { status: 'ready' },
      pages,
      failures: [],
      screenshots: { overview: screenshot, pages: pageScreenshots },
    }
    writeFileSync(reportPath, JSON.stringify(report))
    
    const result = verifySmokeResults({ exitCode: 0, screenshot, reportPath })
    expect(result.success).toBe(false)
    expect(result.error).toContain('screenshot 路径不在 screenshots.pages 中')
  })

  it('should pass with valid complete report', () => {
    const testDir = createTestDir()
    const screenshot = path.join(testDir, 'test.png')
    const reportPath = path.join(testDir, 'report.json')
    const pagesDir = path.join(testDir, 'pages')
    mkdirSync(pagesDir, { recursive: true })
    
    writeFileSync(screenshot, createValidPNG('main'))
    
    const routes = ['/overview', '/nodes', '/runs', '/trends', '/recommend', '/export', '/settings']
    const headings = {
      '/overview': '概览',
      '/nodes': '节点管理',
      '/runs': '检查任务',
      '/trends': '趋势分析',
      '/recommend': '节点推荐',
      '/export': '配置导出',
      '/settings': '设置',
    }
    const themes = ['light', 'dark']
    const pageScreenshots = []
    const pages = []
    
    for (const theme of themes) {
      for (const route of routes) {
        const p = path.join(pagesDir, `${route.slice(1)}-${theme}.png`)
        writeFileSync(p, createValidPNG(`${route}-${theme}`))
        pageScreenshots.push(p)
        pages.push({
          route,
          theme,
          heading: headings[route],
          active: headings[route],
          screenshot: p,
        })
      }
    }
    
    const report = {
      nav: ['概览', '节点管理', '检查任务', '趋势分析', '节点推荐', '配置导出', '设置'],
      heading: '概览',
      engineStatus: { status: 'ready' },
      pages,
      failures: [],
      screenshots: { overview: screenshot, pages: pageScreenshots },
    }
    writeFileSync(reportPath, JSON.stringify(report))
    
    const result = verifySmokeResults({ exitCode: 0, screenshot, reportPath })
    expect(result.success).toBe(true)
  })
})
