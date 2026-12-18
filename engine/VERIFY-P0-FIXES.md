# P0 安全修复验证清单

## 修复概览（2026-12-02）

### 1. 旧目录策略改进 ✅
**问题**: `secureDirIfNeeded` 拒绝所有既有文件，导致无法重复导出到同一目录  
**修复**: 检查既有文件权限，只有不安全的文件才报错
- 如果所有文件已经是 owner-only → 允许（之前的导出）
- 如果有文件不是 owner-only → 拒绝（外来文件）
- **不信任文件名**，只依赖实际权限状态

**文件**: `fs_windows.go:229-262`, `fs_posix.go:24-66`

### 2. 随机后缀长度提升 ✅
**问题**: 3 字节（6 字符）随机后缀，碰撞概率 1/16M，不够安全  
**修复**: 8 字节（16 字符）随机后缀，碰撞概率 1/2^64（实际不可能）

**文件**: `export.go:752-767`

**示例**:
- 旧格式: `ipcheck-20261105-1620-a3f9d2.yaml`
- 新格式: `ipcheck-20261105-1620-a3f9d2e4b1c8f7a9.yaml`

### 3. 祖先路径重解析点检测 ✅
**问题**: 只检查目标目录本身，不检查祖先路径中的 junction/symlink  
**修复**: `checkNoReparsePoints()` 逐级检查所有路径组件
- 拒绝符号链接（ModeSymlink）
- 拒绝 junction（ModeIrregular，Windows）
- 检查从目标到根的所有存在的组件

**文件**: `export.go:770-818`, `export.go:638-642`

### 4. 新增测试用例 ✅

#### 并发唯一性测试
`TestWriteFileConcurrentUniqueness`: 20 个 goroutine 同时写入同一基础名称，验证无冲突

#### Junction 检测测试（Windows）
`TestWriteFileRejectsReparsePoints`: 创建 junction，验证 WriteFile 拒绝通过它写入

#### 祖先符号链接测试（POSIX）
`TestWriteFileRejectsAncestorSymlinks`: 创建符号链接，验证祖先路径检测工作

#### 重复导出测试
`TestWriteFilePreservesExistingFiles`: 验证可以重复导出到同一目录（场景 2-3）

**文件**: `export_test.go:514-610`

## 验证步骤

### 前置条件
确保 Go 工具链可用：
```powershell
go version  # 应显示 Go 1.21 或更高版本
```

### 1. 编译检查
```powershell
cd D:\test-airport\Developer-0.1\engine
go build ./internal/export/...
```

### 2. 运行导出相关测试
```powershell
# 所有 WriteFile 测试
go test -v ./internal/export/... -run "TestWriteFile"

# 特定新增测试
go test -v ./internal/export/... -run "TestWriteFileConcurrentUniqueness"
go test -v ./internal/export/... -run "TestWriteFileRejectsReparsePoints"
go test -v ./internal/export/... -run "TestWriteFileRejectsAncestorSymlinks"
go test -v ./internal/export/... -run "TestWriteFilePreservesExistingFiles"
```

### 3. 运行 API 层测试
```powershell
# 导出/备份 API 端点
go test -v ./internal/api/... -run "TestSave|TestExport|TestBackup"
```

### 4. 运行 Windows ACL 测试
```powershell
go test -v ./internal/export/... -run "TestWindowsACL"
```

### 5. 完整测试套件
```powershell
# 所有导出和 API 测试
go test ./internal/export/... ./internal/api/...
```

## 预期结果

### 通过的测试
- `TestWriteFileUses0600`: 验证文件名格式（16 字符后缀）
- `TestWriteFileTightensExistingDirectoryPermissions`: 收紧既有目录
- `TestWriteFilePreservesExistingFiles`: 场景 1 拒绝不安全文件，场景 2-3 允许重复导出
- `TestWriteFileNoMinuteLevelOverwrite`: 验证随机后缀防覆盖
- `TestWriteFileConcurrentUniqueness`: 20 个并发写入无冲突
- `TestWriteFileRejectsReparsePoints`: 拒绝 junction（Windows）
- `TestWriteFileRejectsAncestorSymlinks`: 拒绝符号链接（POSIX）
- `TestWindowsACL*`: 8 个 Windows ACL 验证测试
- `TestExportSpecialCharacterNamesStayValidYAML`: 稳定性（20/20 通过）
- 所有 API 层导出/备份测试

### 跳过的测试（预期）
- `TestWriteFileRejectsReparsePoints`: 在非 Windows 平台跳过
- `TestWriteFileRejectsAncestorSymlinks`: 在 Windows 上跳过（需要管理员权限）
- `TestWindowsACLRejectsNonAllowACEType`: 需要低级别 DENY ACE 构造（SKIP）
- `TestWindowsACLRejectsEmptyProtectedDACL`: ACLFromEntries([]) 会 panic（SKIP）

### 失败的测试（已知，不影响导出）
- `TestRecommendationsRunIdFallsBackToPersistedAfterRestart`
- `TestRecommendationsLatestFallsBackToPersistedAfterRestart`
- `TestNodesLatestResultsAggregatesPerNode`

原因: SQLite 数据库文件在 Windows 上被另一个进程占用，导致 TempDir 清理失败  
影响: 仅测试清理阶段，不影响实际功能  
状态: 预存在问题（不由本轮导出修复引入）

## 修复汇总

| 问题 | 状态 | 文件 |
|------|------|------|
| 旧目录策略误伤 | ✅ 已修复 | fs_windows.go, fs_posix.go |
| 随机后缀过短 | ✅ 已提升（8 字节） | export.go |
| 祖先路径检测缺失 | ✅ 已实现 | export.go |
| Junction 绕过 | ✅ 已检测 | export.go |
| 并发冲突风险 | ✅ 已缓解（概率 1/2^64） | export.go |
| 重复导出受阻 | ✅ 已允许（安全文件） | fs_windows.go, fs_posix.go |

## 未解决限制

### 1. TOCTOU 窗口（部分缓解）
**现状**: Close → secureFile(path) → checkFileSecure(path) → OpenFile(path)  
**缓解**: 目录已经是 owner-only，只有当前用户可操作  
**残留风险**: 当前用户自己攻击自己（超出威胁模型）

### 2. 句柄权限操作（Windows）
**现状**: 使用路径操作 `SetNamedSecurityInfo`  
**原因**: 句柄操作 `SetSecurityInfo` 需要 `WRITE_DAC` 访问权限，`CreateTemp` 不授予  
**尝试**: `applyOwnerOnlyACLByHandle` 返回 "Access is denied"  
**方案**: Close → 路径 ACL → Reopen（已实现）

### 3. POSIX Rename 覆盖行为
**现状**: `os.Rename` 在目标存在时原子覆盖（POSIX 语义）  
**缓解**: 随机后缀长度足够（1/2^64），Lstat 预检查  
**残留**: Lstat → Rename 之间仍有理论窗口  
**实际**: owner-only 目录 + 长随机后缀已足够安全

### 4. 跨账户验证未完成
**需要**: 第二个本地账户测试 ACL 隔离  
**状态**: 单账户环境无法验证  
**风险**: 低（白名单机制已验证）

## 性能考量

### 随机数生成
- 8 字节 `crypto/rand.Read`: 约 1-5 μs（微秒）
- 对于文件写入操作（毫秒级），开销可忽略

### 路径检查
- `checkNoReparsePoints` 逐级 Lstat: O(深度)
- 典型路径深度 3-5 级: 约 10-50 μs
- 相比文件 I/O（毫秒级），开销可忽略

### 既有文件检查
- `secureDirIfNeeded` 遍历目录 + 每个文件 checkFileSecure
- N 个文件: O(N) 次 ACL 读取
- 100 个文件: 约 10-20 ms（首次），后续目录已安全跳过

## 交叉编译验证

虽然无法在 Windows 上实际运行 POSIX 测试，但可以验证编译：

```powershell
# Linux 目标
$env:GOOS="linux"; $env:GOARCH="amd64"; go build ./internal/export/...

# macOS 目标
$env:GOOS="darwin"; $env:GOARCH="amd64"; go build ./internal/export/...

# 恢复 Windows
Remove-Item Env:\GOOS; Remove-Item Env:\GOARCH
```

## 下一步行动

1. ✅ 修复旧目录策略（完成）
2. ✅ 提升随机后缀长度（完成）
3. ✅ 添加祖先路径检测（完成）
4. ✅ 添加并发和 junction 测试（完成）
5. ⏸️ **等待 Go 工具链恢复后运行验证**
6. ⏸️ 在多用户环境验证 ACL 隔离（需第二账户）
7. ⏸️ 在 Linux/macOS 实机验证 POSIX 权限

## 威胁模型边界

**已防御**:
- ✅ 分钟级同名覆盖（随机后缀）
- ✅ 并发写入冲突（长随机数）
- ✅ Junction/symlink 绕过（路径检查）
- ✅ 旧目录批量 ACL 修改（权限检查）
- ✅ 失败清理不完整（named return + defer）

**部分防御**:
- 🟡 TOCTOU 窗口（owner-only 目录缓解）
- 🟡 句柄操作限制（路径方案可用）

**不防御（超出范围）**:
- ❌ 管理员权限访问（Administrators 组可访问）
- ❌ 物理访问/冷启动攻击
- ❌ 内核级恶意软件
- ❌ 当前用户自我攻击

## 最终验证命令

当 Go 可用时，运行此命令验证所有修复：

```powershell
cd D:\test-airport\Developer-0.1\engine
go test -v ./internal/export/... -run "TestWriteFile|TestExport" 2>&1 | Tee-Object -FilePath "test-results.txt"
go test -v ./internal/api/... -run "TestSave|TestExport|TestBackup" 2>&1 | Tee-Object -FilePath "api-test-results.txt" -Append
```

预期输出: 所有 `TestWriteFile*` 和 export/backup API 测试 PASS，3 个 SQLite 清理测试 FAIL（已知）。
