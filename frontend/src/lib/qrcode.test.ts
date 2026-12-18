import { createHash } from 'node:crypto'
import { describe, expect, it } from 'vitest'
import { encodeQR } from './qrcode'

/**
 * Task 9：分发服务二维码（纯前端编码，不引第三方依赖）。
 * 结构断言覆盖：确定性、版本尺寸、三个定位图案、时序图案、常暗模块；
 * 订阅地址形态（约 65 字节）必须能编进版本 1–6。
 */

function finderIsIntact(matrix: boolean[][], row: number, col: number): boolean {
  // 7×7 定位图案：外圈全暗、中间环全亮、中心 3×3 全暗
  for (let dr = 0; dr < 7; dr++) {
    const line = matrix[row + dr] ?? []
    for (let dc = 0; dc < 7; dc++) {
      const ring = Math.max(Math.abs(dr - 3), Math.abs(dc - 3))
      const dark = line[col + dc] ?? false
      if (ring <= 1 && !dark) return false
      if (ring === 2 && dark) return false
      if (ring === 3 && !dark) return false
    }
  }
  return true
}

describe('qrcode（Task 9 分发二维码）', () => {
  it('同输入同输出（确定性）', () => {
    const value = 'http://127.0.0.1:18080/sub/0123456789abcdef0123456789abcdef.yaml'
    const first = encodeQR(value)
    const second = encodeQR(value)
    expect(first.matrix).toEqual(second.matrix)
    expect(first.size).toBe(second.size)
  })

  it('短文本落在版本 1（21×21），定位图案、时序图案与常暗模块就位', () => {
    const qr = encodeQR('HELLO WORLD')
    expect(qr.version).toBe(1)
    expect(qr.size).toBe(21)

    // 三个角上的 7×7 定位图案
    expect(finderIsIntact(qr.matrix, 0, 0)).toBe(true)
    expect(finderIsIntact(qr.matrix, 0, qr.size - 7)).toBe(true)
    expect(finderIsIntact(qr.matrix, qr.size - 7, 0)).toBe(true)

    // 时序图案：第 6 行 / 第 6 列在两个定位图案之间黑白交替（偶数位暗）
    for (let i = 8; i < qr.size - 8; i++) {
      expect(qr.matrix[6]?.[i] ?? false).toBe(i % 2 === 0)
      expect(qr.matrix[i]?.[6] ?? false).toBe(i % 2 === 0)
    }

    // 常暗模块：(4V+9, 8) 恒为暗
    expect(qr.matrix[qr.size - 8]?.[8] ?? false).toBe(true)

    // 两份格式信息必须编码同 15 位（ISO 18004 布局自洽，能抓住转置类错误）
    const firstCopy = (i: number): boolean =>
      i <= 5
        ? qr.matrix[i]?.[8] ?? false
        : i === 6
          ? qr.matrix[7]?.[8] ?? false
          : i === 7
            ? qr.matrix[8]?.[8] ?? false
            : i === 8
              ? qr.matrix[8]?.[7] ?? false
              : qr.matrix[8]?.[14 - i] ?? false
    const secondCopy = (i: number): boolean =>
      i < 8
        ? qr.matrix[8]?.[qr.size - 1 - i] ?? false
        : qr.matrix[qr.size - 15 + i]?.[8] ?? false
    for (let i = 0; i < 15; i++) {
      expect(secondCopy(i)).toBe(firstCopy(i))
    }
  })

  it('局域网订阅地址形态（约 65 字节）能编码，尺寸在版本 1–6 内', () => {
    const url = 'http://192.168.100.100:18080/sub/0123456789abcdef0123456789abcdef.yaml'
    const qr = encodeQR(url)
    expect(qr.size).toBeGreaterThanOrEqual(21)
    expect(qr.size).toBeLessThanOrEqual(41)
    expect(qr.version).toBeGreaterThanOrEqual(1)
    expect(qr.version).toBeLessThanOrEqual(6)
    expect(finderIsIntact(qr.matrix, 0, 0)).toBe(true)
    expect(qr.matrix[qr.size - 8]?.[8] ?? false).toBe(true)
  })

  it('内容超出版本 6 容量时明确报错，不静默截断', () => {
    expect(() => encodeQR('x'.repeat(120))).toThrow(/容量/)
  })

  it('多块版本（v4/v5/v6）黄金基准：矩阵与参考实现逐模块一致（回归：数据码字按块数展开）', () => {
    // 期望值由 node-qrcode（独立参考实现）对同内容（纯小写字母强制 byte mode）、
    // 同纠错级别 M 生成。该用例守住「多块版本的位流必须填满
    // numBlocks × blockDataLen 个数据码字」：曾经的缺陷是按单块容量截断位流，
    // 导致 v4+ 交级行出现 0 填充、真机（CoreImage）解码失败。
    // v4 = 2 块交织，v5 = 2 块（填充边界），v6 = 4 块交织。
    const golden: Array<{ text: string; version: number; sha256: string }> = [
      {
        text: 'a'.repeat(60),
        version: 4,
        sha256: 'f531f562da4b502bb4e016e13780419a644f70f7c33dddf530ffb7154ed986b9',
      },
      {
        text: 'a'.repeat(75),
        version: 5,
        sha256: '1a51e8bfce3106e4bf3a6a3a56bc43665ee0e5ba677ac0f323c826472f1ccd71',
      },
      {
        text: 'a'.repeat(100),
        version: 6,
        sha256: '438f8261c08532719bba9527757eca7343342ad15bb0803d3d06f4f597167360',
      },
    ]
    for (const { text, version, sha256 } of golden) {
      const qr = encodeQR(text)
      expect(qr.version).toBe(version)
      const rows = qr.matrix.map((row) => row.map((cell) => (cell ? '1' : '0')).join(''))
      expect(createHash('sha256').update(rows.join('\n')).digest('hex')).toBe(sha256)
    }
  })
})
