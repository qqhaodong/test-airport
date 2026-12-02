# IPCheck Export 安全修复补丁说明

## 当前状态

由于意外覆盖了 export.go，需要恢复原始文件并仅应用针对性修复。

## 必需的关键修复（P0）

### 1. WriteFile 函数修复要点

**文件**: `internal/export/export.go`

**问题**:
- 路径操作 TOCTOU 窗口（secureFile → checkFileSecure → 重新打开）
- 分钟级同名覆盖
- 目录 ACL 副作用（Windows PROTECTED_DACL 影响既有文件）
- 失败清理不完整

**修复方案**:

```go
// 在 WriteFile 函数中：

1. 添加文件名唯一性：
   uniqueName := makeUniqueFileName(baseName) // 添加随机后缀

2. 检查目标文件不存在：
   if _, err := os.Lstat(finalPath); err == nil {
       return "", errors.New("目标文件已存在")
   }

3. 使用文件句柄而非路径：
   // 创建临时文件后，不要 Close()，直接在打开的句柄上操作
   temp, err := os.CreateTemp(dir, ".export-*")
   
   // 通过句柄设置权限（避免 TOCTOU）
   if err := secureFileByHandle(temp); err != nil { ... }
   if err := checkFileSecureByHandle(temp); err != nil { ... }
   
   // 写入内容（同一句柄）
   temp.WriteString(content)
   temp.Sync()
   temp.Close()

4. 目录权限条件性收紧：
   if err := secureDirIfNeeded(dir); err != nil { ... }
   // secureDirIfNeeded 仅在权限宽松时设置，避免反复设置 PROTECTED_DACL

5. 完整的失败清理：
   cleanupDone := false
   defer func() {
       if !cleanupDone {
           _ = temp.Close()
           if err := os.Remove(tempPath); err != nil && !os.IsNotExist(err) {
               // 记录清理失败（需要日志系统）
           }
       }
   }()
   
   // Rename 成功后标记
   if err := os.Rename(tempPath, finalPath); err != nil { ... }
   cleanupDone = true

6. 检测重解析点：
   if err := checkNoReparsePoints(dir); err != nil { ... }
```

### 2. 平台实现修复

**文件**: `internal/export/fs_windows.go`, `fs_posix.go`

**新增函数**:

```go
// Windows (fs_windows.go):
func secureFileByHandle(f *os.File) error {
    handle := windows.Handle(f.Fd())
    // 通过 SetSecurityInfo(handle, ...) 设置 ACL
}

func checkFileSecureByHandle(f *os.File) error {
    handle := windows.Handle(f.Fd())
    sd, err := windows.GetSecurityInfo(handle, ...)
    // 验证 DACL
}

func secureDirIfNeeded(dir string) error {
    if isDirSecure(dir) { return nil }
    return secureDir(dir)
}

func isDirSecure(dir string) bool {
    return verifyOwnerOnlyACL(dir) == nil
}

// POSIX (fs_posix.go):
func secureFileByHandle(f *os.File) error {
    fd := int(f.Fd())
    return syscall.Fchmod(fd, 0o600)
}

func checkFileSecureByHandle(f *os.File) error {
    info, err := f.Stat()
    if info.Mode().Perm() != 0o600 { return error }
}

func secureDirIfNeeded(dir string) error {
    info, err := os.Stat(dir)
    if info.Mode().Perm() == 0o700 { return nil }
    return os.Chmod(dir, 0o700)
}
```

### 3. API 层修复

**文件**: `internal/api/m4.go`

**历史写入失败清理** (第336-340行):

```go
record, err := s.store.CreateExportRecord(r.Context(), ...)
if err != nil {
    // path 现在包含随机后缀，不会误删既有文件
    if removeErr := os.Remove(path); removeErr != nil && !os.IsNotExist(removeErr) {
        // 记录清理失败（严重问题：遗留含凭据文件）
    }
    s.writeError(w, http.StatusInternalServerError, "STORE_ERROR", "写入导出记录失败", nil)
    return
}
```

## 测试用例要求

### 1. 既有目录兼容性测试

```go
func TestWriteFilePreservesExistingFiles(t *testing.T) {
    dir := t.TempDir()
    
    // 创建旧文件（依赖继承的权限）
    oldFile := filepath.Join(dir, "old-file.txt")
    os.WriteFile(oldFile, []byte("old"), 0666)
    
    // 写入新文件
    _, err := WriteFile(dir, "new-file.txt", "new content")
    if err != nil { t.Fatal(err) }
    
    // 验证旧文件仍可读
    data, err := os.ReadFile(oldFile)
    if err != nil { t.Fatal("旧文件不可读") }
    if string(data) != "old" { t.Fatal("旧文件内容改变") }
}
```

### 2. 分钟级并发测试

```go
func TestWriteFileConcurrentUniqueness(t *testing.T) {
    dir := t.TempDir()
    baseName := "export-2026-12-02-0251.yaml"
    
    // 并发写入同一基础名称
    done := make(chan string, 10)
    for i := 0; i < 10; i++ {
        go func() {
            path, err := WriteFile(dir, baseName, "content")
            if err != nil { t.Error(err) }
            done <- path
        }()
    }
    
    // 收集所有路径，验证唯一
    paths := make(map[string]bool)
    for i := 0; i < 10; i++ {
        paths[<-done] = true
    }
    if len(paths) != 10 { t.Fatal("文件名冲突") }
}
```

### 3. 失败清理测试

```go
func TestWriteFileCleanupOnFailure(t *testing.T) {
    dir := t.TempDir()
    
    // 注入失败：在 CreateExportRecord 前记录临时文件
    // 这需要修改代码注入点或使用 fs hook
    
    // 验证失败后无遗留临时文件
    entries, _ := os.ReadDir(dir)
    for _, entry := range entries {
        if strings.HasPrefix(entry.Name(), ".export-") {
            t.Fatal("遗留临时文件: " + entry.Name())
        }
    }
}
```

### 4. 重解析点检测测试

```go
func TestWriteFileRejectsReparsePoints(t *testing.T) {
    if runtime.GOOS != "windows" { t.Skip() }
    
    // 创建 junction（需要管理员权限）
    // 验证 WriteFile 拒绝通过 junction 写入
}
```

## 未验证项

1. 多用户环境下的 ACL 隔离（需第二个本地账户）
2. 网络共享路径的权限行为
3. 非提升令牌的普通用户权限
4. POSIX 平台的实际运行验证（已交叉编译）

## 恢复步骤

1. 从版本控制或备份恢复 `internal/export/export.go` 原始内容
2. 应用上述修复到 `WriteFile` 函数
3. 在 `fs_windows.go` 和 `fs_posix.go` 添加新函数
4. 运行完整测试套件验证
5. 添加新的回归测试用例

## 威胁边界说明

**已缓解**:
- TOCTOU 窗口（句柄操作）
- 分钟级覆盖（随机后缀）
- 失败清理不完整（defer + cleanupDone）
- 重解析点绕过（checkNoReparsePoints）

**部分缓解**:
- 既有目录兼容性（条件性目录权限收紧，但 Windows PROTECTED_DACL 副作用需进一步测试）

**未缓解（需外部环境）**:
- 特权管理员绕过（Administrators 组可访问）
- 本地特权提升后的访问
- 物理访问/冷启动攻击
- 内核级恶意软件

## 建议后续步骤

1. 恢复 export.go 并应用针对性修复
2. 完成所有回归测试
3. 在多用户 Windows 环境验证 ACL 隔离
4. 在 Linux/macOS 实机验证 POSIX 权限
5. 性能测试（随机数生成、句柄操作开销）
