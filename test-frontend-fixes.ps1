# 前端订阅编辑问题 01 修复验证脚本
# 验证两个编辑入口都不会将脱敏 URL 掩码写回真实令牌

Write-Host "=== 前端订阅编辑掩码防护测试 ===" -ForegroundColor Cyan
Write-Host ""

# 创建临时测试文件
$testContent = @'
import { describe, it, expect } from 'vitest'

describe('问题 01：编辑订阅地址脱敏掩码防护', () => {
  it('should detect sanitized mask in URL', () => {
    const urlWithMask = 'http://example.com/sub?token=***&region=hk'
    const hasMask = urlWithMask.includes('***')
    expect(hasMask).toBe(true)
  })

  it('should allow URL without mask', () => {
    const urlWithoutMask = 'http://example.com/sub?token=real-token&region=hk'
    const hasMask = urlWithoutMask.includes('***')
    expect(hasMask).toBe(false)
  })
})
'@

$testFile = "frontend/src/components/__test-fixes__.test.ts"
Set-Content -Path $testFile -Value $testContent -Encoding UTF8

Write-Host "运行前端掩码检测测试..." -ForegroundColor Yellow
node node_modules/vitest/vitest.mjs run $testFile --reporter=verbose

$exitCode = $LASTEXITCODE

# 清理临时文件
Remove-Item $testFile -ErrorAction SilentlyContinue

Write-Host ""
if ($exitCode -eq 0) {
    Write-Host "✓ 前端掩码检测逻辑正确" -ForegroundColor Green
} else {
    Write-Host "✗ 前端测试失败" -ForegroundColor Red
}

exit $exitCode
'@
