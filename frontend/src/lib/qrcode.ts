/**
 * 二维码编码器（Task 9：分发服务「订阅地址二维码」）。
 *
 * 纯 TypeScript 自实现，不引第三方依赖（frontend 无 QR 库）。实现范围刻意收窄：
 *   - Byte mode（UTF-8），版本 1–6，纠错级别 M——足够覆盖
 *     `http://192.168.x.x:port/sub/<32 位十六进制>.yaml` 的局域网订阅地址；
 *   - 版本 1–6 没有版本信息块，只有定位图案、时序图案、对齐图案与格式信息；
 *   - 掩码 0–7 全量评估（N1–N4 四条罚分），取罚分最低者，平局取更小编号；
 *   - 输出布尔矩阵与可直接内联的 SVG 字符串。
 *
 * 布局与 Reed–Solomon 细节遵循 ISO/IEC 18004（实现参照公开的
 * Project Nayuki QR-Generator 结构，逐模块等价改写为 TS）。
 */

/** GF(256) 乘法（本原多项式 0x11D）。 */
function gfMultiply(x: number, y: number): number {
  let z = 0
  for (let i = 7; i >= 0; i--) {
    z = (z << 1) ^ ((z >>> 7) * 0x11d)
    z ^= ((x >>> i) & 1) * y
  }
  return z & 0xff
}

/** Reed–Solomon 生成多项式系数（长度 = degree）。 */
function rsDivisor(degree: number): number[] {
  const result = new Array<number>(degree).fill(0)
  result[degree - 1] = 1
  let root = 1
  for (let i = 0; i < degree; i++) {
    for (let j = 0; j < result.length; j++) {
      result[j] = gfMultiply(result[j] ?? 0, root)
      if (j + 1 < result.length) result[j] = (result[j] ?? 0) ^ (result[j + 1] ?? 0)
    }
    root = gfMultiply(root, 0x02)
  }
  return result
}

/** Reed–Solomon 余数（ECC 码字）。 */
function rsRemainder(data: number[], divisor: number[]): number[] {
  const result = new Array<number>(divisor.length).fill(0)
  for (const byte of data) {
    const factor = byte ^ (result[0] ?? 0)
    result.copyWithin(0, 1)
    result[result.length - 1] = 0
    for (let i = 0; i < result.length; i++) {
      result[i] = (result[i] ?? 0) ^ gfMultiply(divisor[i] ?? 0, factor)
    }
  }
  return result
}

/**
 * 各版本（1–6）在纠错级别 M 下的块结构：
 * [块数, 每块总码字, 每块数据码字]。M 级在 1–6 全部整除，无短块。
 */
const BLOCKS_M: Array<[count: number, total: number, data: number]> = [
  [1, 26, 16],
  [1, 44, 28],
  [1, 70, 44],
  [2, 50, 32],
  [2, 67, 43],
  [4, 43, 27],
]

/** Byte mode 下各版本（1–6）M 级的字节容量。 */
const BYTE_CAPACITY_M = [14, 26, 42, 62, 84, 106]

/** 对齐图案中心坐标（版本 1 没有）。 */
function alignmentPositions(version: number, size: number): number[] {
  if (version === 1) return []
  const numAlign = Math.floor(version / 7) + 2
  const step =
    Math.floor((version * 4 + numAlign * 2 + 1) / (numAlign * 2 - 2)) * 2
  const result = [6]
  for (let pos = size - 7; result.length < numAlign; pos -= step) {
    result.splice(1, 0, pos)
  }
  return result
}

export interface QrMatrix {
  version: number
  size: number
  /** matrix[y][x]，true = 暗模块。 */
  matrix: boolean[][]
}

/**
 * 把字节序列编码成 QR 矩阵（纠错级别 M，自动选版本 1–6 与最优掩码）。
 * 超出容量时抛错（明确报错，不静默截断）。
 */
export function encodeQR(text: string): QrMatrix {
  const bytes = Array.from(new TextEncoder().encode(text))
  let version = 0
  for (let v = 1; v <= 6; v++) {
    if (bytes.length <= (BYTE_CAPACITY_M[v - 1] ?? 0)) {
      version = v
      break
    }
  }
  if (version === 0) {
    throw new Error(
      `内容长度 ${bytes.length} 字节超过二维码容量（版本 6 · M 级上限 ${BYTE_CAPACITY_M[5] ?? 106} 字节）`,
    )
  }

  // 位流容量 = 全部数据码字（块数 × 每块数据码字），不是单块的：
  // v4+ 为多块版本，按单块截断会让交织区出现 0 填充、真机解码失败。
  const [blockCount = 1, , blockDataCap = 16] = BLOCKS_M[version - 1] ?? []
  const capacityBits = blockCount * blockDataCap * 8

  // ---- 位流：模式指示 0100 + 8 位字节数 + 数据 + 终止符 + 补齐 ----
  const bits: number[] = []
  const pushBits = (value: number, length: number) => {
    for (let i = length - 1; i >= 0; i--) bits.push((value >>> i) & 1)
  }
  pushBits(0b0100, 4)
  pushBits(bytes.length, 8)
  for (const byte of bytes) pushBits(byte, 8)
  // 终止符最多 4 位，满了就停
  for (let i = 0; i < 4 && bits.length < capacityBits; i++) bits.push(0)
  // 补到字节边界
  while (bits.length % 8 !== 0) bits.push(0)
  // 交替 0xEC / 0x11 填满数据码字
  for (let pad = 0; bits.length < capacityBits; pad++) {
    bits.push((pad % 2 === 0 ? 0xec : 0x11) >> 7 & 1)
    bits.push((pad % 2 === 0 ? 0xec : 0x11) >> 6 & 1)
    bits.push((pad % 2 === 0 ? 0xec : 0x11) >> 5 & 1)
    bits.push((pad % 2 === 0 ? 0xec : 0x11) >> 4 & 1)
    bits.push((pad % 2 === 0 ? 0xec : 0x11) >> 3 & 1)
    bits.push((pad % 2 === 0 ? 0xec : 0x11) >> 2 & 1)
    bits.push((pad % 2 === 0 ? 0xec : 0x11) >> 1 & 1)
    bits.push((pad % 2 === 0 ? 0xec : 0x11) & 1)
  }
  const dataCodewordBytes: number[] = []
  for (let i = 0; i < bits.length; i += 8) {
    let byte = 0
    for (let j = 0; j < 8; j++) byte = (byte << 1) | (bits[i + j] ?? 0)
    dataCodewordBytes.push(byte)
  }

  // ---- Reed–Solomon 纠错 + 分块交织（M 级在版本 1–6 全部整除，无短块） ----
  const [numBlocks = 1, blockTotal = 26, blockDataLen = 16] = BLOCKS_M[version - 1] ?? []
  const ecLen = blockTotal - blockDataLen
  const divisor = rsDivisor(ecLen)
  const blocks: number[][] = []
  for (let b = 0; b < numBlocks; b++) {
    blocks.push(dataCodewordBytes.slice(b * blockDataLen, (b + 1) * blockDataLen))
  }
  const eccs = blocks.map((block) => rsRemainder(block, divisor))
  const codewords: number[] = []
  for (let i = 0; i < blockDataLen; i++) {
    for (let b = 0; b < numBlocks; b++) codewords.push(blocks[b]?.[i] ?? 0)
  }
  for (let i = 0; i < ecLen; i++) {
    for (let b = 0; b < numBlocks; b++) codewords.push(eccs[b]?.[i] ?? 0)
  }

  const size = version * 4 + 17
  const candidates: QrMatrix[] = []
  for (let mask = 0; mask < 8; mask++) {
    candidates.push(buildMatrix(version, size, mask, codewords))
  }
  let best: QrMatrix | null = null
  let bestScore = Number.POSITIVE_INFINITY
  for (const candidate of candidates) {
    const score = penaltyScore(candidate.matrix)
    if (score < bestScore) {
      bestScore = score
      best = candidate
    }
  }
  if (!best) {
    throw new Error('二维码掩码评估失败：没有可用矩阵')
  }
  return best
}

/** 组装一版矩阵：功能图案 + 格式信息（含掩码号）+ 数据放置 + 应用掩码。 */
function buildMatrix(version: number, size: number, mask: number, dataCw: number[]): QrMatrix {
  const modules: boolean[][] = Array.from({ length: size }, () => new Array<boolean>(size).fill(false))
  const isFunction: boolean[][] = Array.from({ length: size }, () => new Array<boolean>(size).fill(false))
  const setFunction = (x: number, y: number, dark: boolean) => {
    if (x < 0 || x >= size || y < 0 || y >= size) return
    const row = modules[y]
    const fnRow = isFunction[y]
    if (!row || !fnRow) return
    row[x] = dark
    fnRow[x] = true
  }

  // 时序图案
  for (let i = 0; i < size; i++) {
    setFunction(6, i, i % 2 === 0)
    setFunction(i, 6, i % 2 === 0)
  }
  // 三个定位图案（含分隔符）
  drawFinder(setFunction, 3, 3)
  drawFinder(setFunction, size - 4, 3)
  drawFinder(setFunction, 3, size - 4)
  // 对齐图案
  const aligns = alignmentPositions(version, size)
  for (let i = 0; i < aligns.length; i++) {
    for (let j = 0; j < aligns.length; j++) {
      if ((i === 0 && j === 0) || (i === 0 && j === aligns.length - 1) || (i === aligns.length - 1 && j === 0)) {
        continue // 与定位图案重叠的位置跳过
      }
      const cx = aligns[i]
      const cy = aligns[j]
      if (cx === undefined || cy === undefined) continue
      for (let dy = -2; dy <= 2; dy++) {
        for (let dx = -2; dx <= 2; dx++) {
          setFunction(cx + dx, cy + dy, Math.max(Math.abs(dx), Math.abs(dy)) !== 1)
        }
      }
    }
  }
  // 格式信息（M 级 formatBits = 0）与恒暗模块
  drawFormatBits(setFunction, size, mask)

  // 数据放置（之字形，避开功能模块）
  let bitIndex = 0
  const totalBits = dataCw.length * 8
  let placedCount = 0
  for (let right = size - 1; right >= 1; right -= 2) {
    if (right === 6) right = 5
    for (let vert = 0; vert < size; vert++) {
      for (let j = 0; j < 2; j++) {
        const x = right - j
        const upward = ((right + 1) & 2) === 0
        const y = upward ? size - 1 - vert : vert
        const row = modules[y]
        if (row && !(isFunction[y]?.[x] ?? false)) {
          if (bitIndex < totalBits) {
            row[x] = (((dataCw[bitIndex >>> 3] ?? 0) >>> (7 - (bitIndex & 7))) & 1) !== 0
            bitIndex++
          }
          placedCount++
        }
      }
    }
  }
  // 放置完整性：非功能模块必须恰好容纳全部码字 + 版本余量位，否则宁可报错
  // 也不产出解码器读不出的坏码。
  const remainderBits = version === 1 ? 0 : 7
  if (placedCount !== totalBits + remainderBits) {
    throw new Error(
      `二维码数据区尺寸异常（版本 ${version}）：可放置 ${placedCount} 模块，需要 ${totalBits + remainderBits}`,
    )
  }
  // 应用掩码（只翻转数据区）
  for (let y = 0; y < size; y++) {
    const row = modules[y]
    if (!row) continue
    for (let x = 0; x < size; x++) {
      if (!(isFunction[y]?.[x] ?? false) && maskBit(mask, x, y)) row[x] = !row[x]
    }
  }
  return { version, size, matrix: modules }
}

function drawFinder(
  setFunction: (x: number, y: number, dark: boolean) => void,
  cx: number,
  cy: number,
): void {
  for (let dy = -4; dy <= 4; dy++) {
    for (let dx = -4; dx <= 4; dx++) {
      const dist = Math.max(Math.abs(dx), Math.abs(dy))
      setFunction(cx + dx, cy + dy, dist !== 2 && dist !== 4)
    }
  }
}

function drawFormatBits(
  setFunction: (x: number, y: number, dark: boolean) => void,
  size: number,
  mask: number,
): void {
  const data = mask // M 级 formatBits = 0
  let rem = data
  for (let i = 0; i < 10; i++) rem = (rem << 1) ^ ((rem >>> 9) * 0x537)
  const bits = ((data << 10) | rem) ^ 0x5412
  const getBit = (value: number, i: number): boolean => ((value >>> i) & 1) !== 0
  // 第一份
  for (let i = 0; i <= 5; i++) setFunction(8, i, getBit(bits, i))
  setFunction(8, 7, getBit(bits, 6))
  setFunction(8, 8, getBit(bits, 7))
  setFunction(7, 8, getBit(bits, 8))
  for (let i = 9; i < 15; i++) setFunction(14 - i, 8, getBit(bits, i))
  // 第二份
  for (let i = 0; i < 8; i++) setFunction(size - 1 - i, 8, getBit(bits, i))
  for (let i = 8; i < 15; i++) setFunction(8, size - 15 + i, getBit(bits, i))
  setFunction(8, size - 8, true) // 恒暗模块
}

function maskBit(mask: number, x: number, y: number): boolean {
  switch (mask) {
    case 0:
      return (x + y) % 2 === 0
    case 1:
      return y % 2 === 0
    case 2:
      return x % 3 === 0
    case 3:
      return (x + y) % 3 === 0
    case 4:
      return (Math.floor(x / 3) + Math.floor(y / 2)) % 2 === 0
    case 5:
      return ((x * y) % 2) + ((x * y) % 3) === 0
    case 6:
      return (((x * y) % 2) + ((x * y) % 3)) % 2 === 0
    default:
      return (((x + y) % 2) + ((x * y) % 3)) % 2 === 0
  }
}

/** 掩码评估罚分（N1–N4）。 */
function penaltyScore(matrix: boolean[][]): number {
  const size = matrix.length
  let result = 0

  const addHistory = (runLength: number, history: number[]) => {
    if (history[0] === 0) runLength += size // 给首段补白边
    history.copyWithin(0, 1)
    history[history.length - 1] = runLength
  }
  const countPatterns = (history: number[]): number => {
    const n = history[1] ?? 0
    const h = (i: number): number => history[i] ?? 0
    const core =
      n > 0 && h(2) === n && h(3) === n * 3 && h(4) === n && h(5) === n
    return (
      (core && h(0) >= n * 4 && h(6) >= n ? 1 : 0) +
      (core && h(6) >= n * 4 ? 1 : 0)
    )
  }
  const terminateAndCount = (dark: boolean, runLength: number, history: number[]): number => {
    let length = runLength
    if (dark) {
      addHistory(length, history)
      length = 0
    }
    length += size
    addHistory(length, history)
    return countPatterns(history)
  }

  // N1（行与列的连续同色段）与 N3（定位图案比例纹样）
  for (let axis = 0; axis < 2; axis++) {
    for (let i = 0; i < size; i++) {
      let runColor = false
      let runLength = 0
      const history = new Array<number>(7).fill(0)
      for (let j = 0; j < size; j++) {
        const cell = axis === 0 ? (matrix[i]?.[j] ?? false) : (matrix[j]?.[i] ?? false)
        if (cell === runColor) {
          runLength++
          if (runLength === 5) result += 3
          else if (runLength > 5) result += 1
        } else {
          addHistory(runLength, history)
          if (!runColor) result += countPatterns(history) * 40
          runColor = cell
          runLength = 1
        }
      }
      result += terminateAndCount(runColor, runLength, history) * 40
    }
  }
  // N2（2×2 同色块）
  for (let y = 0; y < size - 1; y++) {
    const row = matrix[y]
    const next = matrix[y + 1]
    if (!row || !next) continue
    for (let x = 0; x < size - 1; x++) {
      const cell = row[x]
      if (cell === row[x + 1] && cell === next[x] && cell === next[x + 1]) {
        result += 3
      }
    }
  }
  // N4（暗模块比例偏离 50%）
  let dark = 0
  for (const row of matrix) for (const cell of row) if (cell) dark++
  const total = size * size
  const k = Math.ceil((Math.abs(dark * 20 - total * 10) + total - 1) / total) - 1
  result += k * 10
  return result
}

/** 把矩阵渲染成 SVG 字符串（含 4 模块静区），供界面内联展示。 */
export function qrToSvg(qr: QrMatrix, options?: { moduleSize?: number; quietZone?: number }): string {
  const moduleSize = options?.moduleSize ?? 4
  const quietZone = options?.quietZone ?? 4
  const total = (qr.size + quietZone * 2) * moduleSize
  let path = ''
  for (let y = 0; y < qr.size; y++) {
    const row = qr.matrix[y]
    if (!row) continue
    for (let x = 0; x < qr.size; x++) {
      if (row[x]) {
        path += `M${(x + quietZone) * moduleSize} ${(y + quietZone) * moduleSize}h${moduleSize}v${moduleSize}h-${moduleSize}z`
      }
    }
  }
  return (
    `<svg xmlns="http://www.w3.org/2000/svg" width="${total}" height="${total}" ` +
    `viewBox="0 0 ${total} ${total}" shape-rendering="crispEdges">` +
    `<rect width="${total}" height="${total}" fill="#ffffff"/>` +
    `<path d="${path}" fill="#111111"/></svg>`
  )
}
