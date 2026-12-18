import { deflateSync } from 'node:zlib'

/**
 * 菜单栏图标：不依赖任何外部图片资源，按像素画出来再编码成 PNG。
 *
 * 为什么不用现成 PNG：仓库里放二进制图标没法在评审里逐像素核对，
 * 也没法在测试里断言「这是个 22×22 的模板图」。这里用纯函数生成，
 * macOS 侧再 `setTemplateImage(true)` 交给系统按明暗主题着色。
 */

const CRC_TABLE = (() => {
  const table = new Uint32Array(256)
  for (let index = 0; index < 256; index += 1) {
    let value = index
    for (let bit = 0; bit < 8; bit += 1) {
      value = value & 1 ? 0xedb88320 ^ (value >>> 1) : value >>> 1
    }
    table[index] = value >>> 0
  }
  return table
})()

function crc32(buffer: Buffer): number {
  let crc = 0xffffffff
  for (const byte of buffer) {
    crc = CRC_TABLE[(crc ^ byte) & 0xff]! ^ (crc >>> 8)
  }
  return (crc ^ 0xffffffff) >>> 0
}

function chunk(type: string, data: Buffer): Buffer {
  const length = Buffer.alloc(4)
  length.writeUInt32BE(data.length, 0)
  const typeBuffer = Buffer.from(type, 'ascii')
  const crc = Buffer.alloc(4)
  crc.writeUInt32BE(crc32(Buffer.concat([typeBuffer, data])), 0)
  return Buffer.concat([length, typeBuffer, data, crc])
}

function distanceToSegment(
  px: number,
  py: number,
  ax: number,
  ay: number,
  bx: number,
  by: number,
): number {
  const dx = bx - ax
  const dy = by - ay
  const lengthSquared = dx * dx + dy * dy
  if (lengthSquared === 0) return Math.hypot(px - ax, py - ay)
  const t = Math.max(0, Math.min(1, ((px - ax) * dx + (py - ay) * dy) / lengthSquared))
  return Math.hypot(px - (ax + t * dx), py - (ay + t * dy))
}

/**
 * 画一个「对勾」模板图：22 px 的菜单栏里，圆环加对勾会糊成一团，
 * 单笔对勾最清楚，也不需要深色/浅色两套（模板图只取 alpha，由系统着色）。
 * 返回 RGBA 像素，形状内 alpha = 255，其余 0。
 */
export function drawTrayGlyph(size = 22): Buffer {
  const pixels = Buffer.alloc(size * size * 4, 0)
  const strokeHalf = Math.max(1.1, size * 0.075)
  const check = [
    [size * 0.16, size * 0.52],
    [size * 0.42, size * 0.76],
    [size * 0.86, size * 0.26],
  ] as const

  for (let y = 0; y < size; y += 1) {
    for (let x = 0; x < size; x += 1) {
      const onCheck =
        distanceToSegment(x, y, check[0][0], check[0][1], check[1][0], check[1][1]) <= strokeHalf ||
        distanceToSegment(x, y, check[1][0], check[1][1], check[2][0], check[2][1]) <= strokeHalf
      if (!onCheck) continue
      const offset = (y * size + x) * 4
      pixels[offset] = 0
      pixels[offset + 1] = 0
      pixels[offset + 2] = 0
      pixels[offset + 3] = 255
    }
  }
  return pixels
}

/** 把 RGBA 像素编码成 PNG（8 位真彩 + Alpha）。 */
export function encodePng(size: number, pixels: Buffer): Buffer {
  const signature = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a])
  const ihdr = Buffer.alloc(13)
  ihdr.writeUInt32BE(size, 0)
  ihdr.writeUInt32BE(size, 4)
  ihdr[8] = 8 // bit depth
  ihdr[9] = 6 // color type: truecolor + alpha
  ihdr[10] = 0 // deflate
  ihdr[11] = 0 // adaptive filtering
  ihdr[12] = 0 // no interlace

  const stride = size * 4
  const raw = Buffer.alloc((stride + 1) * size)
  for (let y = 0; y < size; y += 1) {
    raw[y * (stride + 1)] = 0 // filter type: none
    pixels.copy(raw, y * (stride + 1) + 1, y * stride, (y + 1) * stride)
  }

  return Buffer.concat([
    signature,
    chunk('IHDR', ihdr),
    chunk('IDAT', deflateSync(raw, { level: 9 })),
    chunk('IEND', Buffer.alloc(0)),
  ])
}

/** 菜单栏图标 PNG（22×22，模板图）。 */
export function trayIconPng(size = 22): Buffer {
  return encodePng(size, drawTrayGlyph(size))
}
