import { existsSync, readFileSync } from 'node:fs'
import { createHash } from 'node:crypto'
import { inflateSync } from 'node:zlib'

/**
 * Smoke 测试的验证逻辑模块。
 *
 * 提供可复用的验证函数，供 smoke.mjs 和测试使用。
 * 确保测试覆盖的是实际运行的验证逻辑。
 */

/**
 * 计算 CRC-32 校验和
 */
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

/**
 * 验证 PNG 文件的完整性和可解码性。
 * 
 * 完整解码验证：
 * 1. PNG 文件签名
 * 2. IHDR 块（包括 CRC 校验）
 * 3. IDAT 块存在（包括 CRC 校验）
 * 4. IDAT 数据可解压缩（zlib 格式验证）
 * 5. IEND 块存在
 * 6. 图像尺寸非零且合理
 * 
 * @param {Buffer} buffer - PNG 文件内容
 * @returns {Object} { valid: boolean, error?: string, width?: number, height?: number }
 */
function validatePNG(buffer) {
  // 1. 验证 PNG 签名（8 字节）
  if (buffer.length < 8) {
    return { valid: false, error: '文件小于 8 字节，不是有效的 PNG' }
  }
  
  const pngSignature = [0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]
  for (let i = 0; i < 8; i++) {
    if (buffer[i] !== pngSignature[i]) {
      return { valid: false, error: `PNG 签名不正确（位置 ${i}）` }
    }
  }

  let offset = 8
  let foundIHDR = false
  let foundIDAT = false
  let foundIEND = false
  let width = 0
  let height = 0
  const idatChunks = []

  // 2. 解析所有块，验证 IHDR、IDAT、IEND
  while (offset < buffer.length) {
    // 读取块长度
    if (offset + 12 > buffer.length) {
      return { valid: false, error: `PNG 块头不完整（偏移 ${offset}）` }
    }

    const chunkLength = buffer.readUInt32BE(offset)
    const chunkType = buffer.toString('ascii', offset + 4, offset + 8)
    
    // 验证块完整性
    if (offset + 12 + chunkLength > buffer.length) {
      return { valid: false, error: `PNG 块 ${chunkType} 数据不完整` }
    }

    const chunkData = buffer.subarray(offset + 8, offset + 8 + chunkLength)
    const storedCRC = buffer.readUInt32BE(offset + 8 + chunkLength)

    // 验证 CRC
    const typeAndData = Buffer.concat([
      Buffer.from(chunkType, 'ascii'),
      chunkData
    ])
    const calculatedCRC = calculateCRC(typeAndData)
    if (calculatedCRC !== storedCRC) {
      return { valid: false, error: `PNG 块 ${chunkType} CRC 校验失败` }
    }

    // 处理不同类型的块
    if (chunkType === 'IHDR') {
      if (foundIHDR) {
        return { valid: false, error: 'PNG 包含多个 IHDR 块' }
      }
      if (chunkLength !== 13) {
        return { valid: false, error: `IHDR 块长度异常：期望 13，实际 ${chunkLength}` }
      }
      foundIHDR = true
      width = chunkData.readUInt32BE(0)
      height = chunkData.readUInt32BE(4)
      
      // 验证尺寸
      if (width === 0 || height === 0) {
        return { valid: false, error: `图像尺寸无效：${width}x${height}` }
      }
      if (width > 100000 || height > 100000) {
        return { valid: false, error: `图像尺寸异常：${width}x${height}` }
      }
    } else if (chunkType === 'IDAT') {
      foundIDAT = true
      idatChunks.push(chunkData)
    } else if (chunkType === 'IEND') {
      if (chunkLength !== 0) {
        return { valid: false, error: 'IEND 块应该没有数据' }
      }
      foundIEND = true
      break
    }

    offset += 12 + chunkLength
  }

  // 3. 验证必需的块都存在
  if (!foundIHDR) {
    return { valid: false, error: 'PNG 缺少 IHDR 块' }
  }
  if (!foundIDAT) {
    return { valid: false, error: 'PNG 缺少 IDAT 块' }
  }
  if (!foundIEND) {
    return { valid: false, error: 'PNG 缺少 IEND 块' }
  }

  // 4. 验证 IDAT 数据可解压缩（真正的解码验证）
  try {
    const compressedData = Buffer.concat(idatChunks)
    if (compressedData.length === 0) {
      return { valid: false, error: 'IDAT 块为空' }
    }
    
    // 尝试解压缩 IDAT 数据，验证 zlib 格式
    const decompressed = inflateSync(compressedData)
    
    // 验证解压后的数据大小合理
    // 每行至少 1 字节（过滤类型），每像素至少 1 字节
    const minSize = height
    if (decompressed.length < minSize) {
      return { valid: false, error: `解压后数据过小：${decompressed.length} 字节` }
    }
  } catch (error) {
    return { valid: false, error: `IDAT 数据解压缩失败：${error.message}` }
  }

  return { valid: true, width, height }
}

/**
 * 验证 smoke 测试结果的完整性和正确性。
 *
 * @param {Object} options - 验证选项
 * @param {number} options.exitCode - Electron 进程退出码
 * @param {string} options.screenshot - 主截图路径
 * @param {string} options.reportPath - 报告 JSON 路径
 * @returns {Object} 验证结果 { success: boolean, error?: string, report?: Object }
 */
export function verifySmokeResults({ exitCode, screenshot, reportPath }) {
  // 1. 检查退出码
  if (exitCode !== 0) {
    return {
      success: false,
      error: `Electron 退出码 ${exitCode ?? 'null'}`,
    }
  }

  // 2. 本轮必须产出新文件（不回退旧报告）
  if (!existsSync(screenshot) || !existsSync(reportPath)) {
    return {
      success: false,
      error: `本轮未生成截图或报告\n期望截图：${screenshot}\n期望报告：${reportPath}`,
    }
  }

  // 3. 解析报告
  let report
  try {
    report = JSON.parse(readFileSync(reportPath, 'utf8'))
  } catch (error) {
    return {
      success: false,
      error: `报告解析失败：${error.message}`,
    }
  }

  // 4. 验证报告必要字段及类型
  if (!report || typeof report !== 'object') {
    return {
      success: false,
      error: '报告必须是对象',
    }
  }

  const requiredFields = {
    nav: 'array',
    heading: 'string',
    engineStatus: 'object',
    pages: 'array',
    failures: 'array',
    screenshots: 'object',
  }

  for (const [field, expectedType] of Object.entries(requiredFields)) {
    if (!(field in report)) {
      return {
        success: false,
        error: `报告缺少必要字段：${field}`,
        report,
      }
    }
    const actualType = Array.isArray(report[field]) ? 'array' : typeof report[field]
    if (actualType !== expectedType) {
      return {
        success: false,
        error: `报告字段 ${field} 类型错误：期望 ${expectedType}，实际 ${actualType}`,
        report,
      }
    }
  }

  // 5. 验证导航项：必须是准确的 7 个，且名称正确无重复
  const expectedNav = ['概览', '节点管理', '检查任务', '趋势分析', '节点推荐', '配置导出', '设置']
  if (report.nav.length !== 7) {
    return {
      success: false,
      error: `期望 7 个一级导航，实际 ${report.nav.length}`,
      report,
    }
  }

  // 检查导航项内容是否匹配（顺序和名称都要正确）
  for (let i = 0; i < expectedNav.length; i++) {
    if (report.nav[i] !== expectedNav[i]) {
      return {
        success: false,
        error: `导航项 ${i} 错误：期望 "${expectedNav[i]}"，实际 "${report.nav[i]}"`,
        report,
      }
    }
  }

  // 检查导航项是否有重复
  const navSet = new Set(report.nav)
  if (navSet.size !== report.nav.length) {
    return {
      success: false,
      error: `导航项存在重复`,
      report,
    }
  }

  // 6. 验证引擎状态
  if (!report.engineStatus || typeof report.engineStatus !== 'object') {
    return {
      success: false,
      error: `engineStatus 必须是对象`,
      report,
    }
  }
  if (report.engineStatus.status !== 'ready') {
    return {
      success: false,
      error: `引擎未就绪：${JSON.stringify(report.engineStatus)}`,
      report,
    }
  }

  // 7. 验证 pages 数组
  if (!Array.isArray(report.pages) || report.pages.length !== 14) {
    return {
      success: false,
      error: `期望 14 个页面截图（7页×2主题），实际 ${report.pages?.length ?? 0}`,
      report,
    }
  }

  // 8. 验证 failures 数组（必须存在且为空数组）
  if (!Array.isArray(report.failures)) {
    return {
      success: false,
      error: `failures 必须是数组`,
      report,
    }
  }
  if (report.failures.length > 0) {
    return {
      success: false,
      error: `检测到 ${report.failures.length} 个失败项：\n${report.failures.map(f => `  - ${f}`).join('\n')}`,
      report,
    }
  }

  // 9. 验证 screenshots 对象结构
  if (!report.screenshots || typeof report.screenshots !== 'object') {
    return {
      success: false,
      error: `screenshots 必须是对象`,
      report,
    }
  }
  if (!Array.isArray(report.screenshots.pages)) {
    return {
      success: false,
      error: `screenshots.pages 必须是数组`,
      report,
    }
  }
  if (report.screenshots.pages.length !== 14) {
    return {
      success: false,
      error: `期望 14 个页面截图路径，实际 ${report.screenshots.pages.length}`,
      report,
    }
  }

  // 10. 验证截图文件存在且是有效的 PNG（完整解码验证）
  const screenshots = [screenshot, ...report.screenshots.pages]
  for (const file of screenshots) {
    if (!existsSync(file)) {
      return {
        success: false,
        error: `截图文件不存在：${file}`,
        report,
      }
    }

    // 验证是有效的 PNG 文件（完整的结构和尺寸验证）
    try {
      const buffer = readFileSync(file)
      const result = validatePNG(buffer)
      if (!result.valid) {
        return {
          success: false,
          error: `PNG 验证失败：${file} - ${result.error}`,
          report,
        }
      }
      // 验证图像尺寸合理（至少 10x10 像素）
      if (result.width < 10 || result.height < 10) {
        return {
          success: false,
          error: `图像尺寸过小：${file} (${result.width}x${result.height})`,
          report,
        }
      }
    } catch (error) {
      return {
        success: false,
        error: `读取截图文件失败：${file} - ${error.message}`,
        report,
      }
    }
  }

  // 11. 验证 page.screenshot 与 screenshots.pages 的对应关系
  // 每个 page 对象的 screenshot 字段应该在 screenshots.pages 数组中
  for (const page of report.pages) {
    if (!page.screenshot || typeof page.screenshot !== 'string') {
      return {
        success: false,
        error: `页面 ${page.route} (${page.theme}) 缺少 screenshot 字段`,
        report,
      }
    }
    if (!report.screenshots.pages.includes(page.screenshot)) {
      return {
        success: false,
        error: `页面 ${page.route} (${page.theme}) 的 screenshot 路径不在 screenshots.pages 中：${page.screenshot}`,
        report,
      }
    }
  }
  // 反向验证：screenshots.pages 中的每个路径都应该在某个 page 对象中引用
  const pageScreenshotSet = new Set(report.pages.map(p => p.screenshot))
  for (const screenshotPath of report.screenshots.pages) {
    if (!pageScreenshotSet.has(screenshotPath)) {
      return {
        success: false,
        error: `screenshots.pages 中的路径未被任何 page 引用：${screenshotPath}`,
        report,
      }
    }
  }

  // 12. 验证页面截图哈希唯一性
  const pageScreenshots = report.screenshots.pages
  const hashes = new Map()
  for (const file of pageScreenshots) {
    const hash = createHash('sha256').update(readFileSync(file)).digest('hex')
    const duplicate = hashes.get(hash)
    if (duplicate) {
      return {
        success: false,
        error: `检测到重复页面截图：${file} 与 ${duplicate} 哈希相同 (${hash.slice(0, 16)}...)`,
        report,
      }
    }
    hashes.set(hash, file)
  }

  // 12. 验证页面状态：准确的 route/theme 对应的 heading 和 active
  const expectedRoutes = ['/overview', '/nodes', '/runs', '/trends', '/recommend', '/export', '/settings']
  const expectedHeadings = {
    '/overview': '概览',
    '/nodes': '节点管理',
    '/runs': '检查任务',
    '/trends': '趋势分析',
    '/recommend': '节点推荐',
    '/export': '配置导出',
    '/settings': '设置',
  }
  const expectedActive = {
    '/overview': '概览',
    '/nodes': '节点管理',
    '/runs': '检查任务',
    '/trends': '趋势分析',
    '/recommend': '节点推荐',
    '/export': '配置导出',
    '/settings': '设置',
  }
  const themes = ['light', 'dark']

  for (const theme of themes) {
    for (const route of expectedRoutes) {
      const page = report.pages.find(p => p.route === route && p.theme === theme)
      if (!page) {
        return {
          success: false,
          error: `缺少页面：${route} (${theme})`,
          report,
        }
      }
      
      // 验证 heading
      if (!page.heading || typeof page.heading !== 'string') {
        return {
          success: false,
          error: `页面 ${route} (${theme}) 缺少 h1 标题`,
          report,
        }
      }
      if (!page.heading.includes(expectedHeadings[route])) {
        return {
          success: false,
          error: `页面 ${route} (${theme}) heading 错误：期望包含 "${expectedHeadings[route]}"，实际 "${page.heading}"`,
          report,
        }
      }

      // 验证 active
      if (!page.active || typeof page.active !== 'string') {
        return {
          success: false,
          error: `页面 ${route} (${theme}) 导航未高亮`,
          report,
        }
      }
      if (!page.active.includes(expectedActive[route])) {
        return {
          success: false,
          error: `页面 ${route} (${theme}) active 错误：期望包含 "${expectedActive[route]}"，实际 "${page.active}"`,
          report,
        }
      }

      // 验证 theme
      if (page.theme !== theme) {
        return {
          success: false,
          error: `页面 ${route} 期望主题 ${theme}，实际 ${page.theme}`,
          report,
        }
      }

      // 验证 screenshot 存在
      if (!page.screenshot || typeof page.screenshot !== 'string') {
        return {
          success: false,
          error: `页面 ${route} (${theme}) 缺少 screenshot 字段`,
          report,
        }
      }
    }
  }

  // 所有验证通过
  return {
    success: true,
    report,
  }
}
