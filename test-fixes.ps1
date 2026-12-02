# 问题 01、04、05 修复验证脚本
# 本脚本运行针对三个订阅问题的测试

Write-Host "=== 运行订阅问题修复测试 ===" -ForegroundColor Cyan
Write-Host ""

Set-Location engine

Write-Host "1. 测试问题 01：编辑订阅时拒绝脱敏掩码回写" -ForegroundColor Yellow
go test -v ./internal/api -run TestIssue01_EditDialogDoesNotWriteBackSanitizedMask
$test01 = $LASTEXITCODE

Write-Host ""
Write-Host "2. 测试问题 04：订阅编辑与请求配置事务一致性" -ForegroundColor Yellow
go test -v ./internal/api -run TestIssue04_UpdateSubscriptionAndProfileAreTransactional
$test04 = $LASTEXITCODE

Write-Host ""
Write-Host "3. 测试问题 05：删除订阅清理请求配置" -ForegroundColor Yellow
go test -v ./internal/api -run TestIssue05_DeleteSubscriptionCleansUpProfile
$test05 = $LASTEXITCODE

Write-Host ""
Write-Host "=== 测试结果汇总 ===" -ForegroundColor Cyan
Write-Host "问题 01: $(if ($test01 -eq 0) { '[通过]' } else { '[失败]' })"
Write-Host "问题 04: $(if ($test04 -eq 0) { '[通过]' } else { '[失败]' })"
Write-Host "问题 05: $(if ($test05 -eq 0) { '[通过]' } else { '[失败]' })"

if ($test01 -eq 0 -and $test04 -eq 0 -and $test05 -eq 0) {
    Write-Host ""
    Write-Host "✓ 所有测试通过" -ForegroundColor Green
    exit 0
} else {
    Write-Host ""
    Write-Host "✗ 部分测试失败" -ForegroundColor Red
    exit 1
}
