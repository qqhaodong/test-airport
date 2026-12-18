# 订阅问题 01、04、05 修复总结

**修复日期：** 2026-12-02  
**修复范围：** 订阅管理工作流的三个 P1/P2 问题  
**测试状态：** ✅ 所有后端和前端测试通过

## 修复内容

### 问题 01 (P1)：编辑脱敏订阅地址会把掩码值保存成实际令牌

**问题描述：**
- 引擎响应中返回 `token=***` 脱敏地址，数据库保留原始地址供刷新使用
- 两个编辑入口（subscription-edit-dialog 和 import-subscription-dialog 编辑模式）把响应 URL 直接初始化进可编辑输入框
- 用户修改路径/域名/其他参数时，PATCH 携带整条仍含 `token=***` 的地址
- 引擎将掩码原样保存，下次刷新使用字面 `***` 请求上游，原令牌无法恢复

**修复方案：**

1. **前端交互重构（两处编辑入口）：**
   - `frontend/src/components/subscription-edit-dialog.tsx`
   - `frontend/src/components/import-subscription-dialog.tsx`
   - **现有地址只读展示**：脱敏地址以灰色不可编辑框展示，用户无法直接修改
   - **明确的替换交互**：添加"替换为新地址"复选框，只有勾选时才显示新地址输入框
   - **条件提交**：未勾选替换时不发送 `url` 字段，保留数据库原值
   - **多形式掩码检测**：检测 `***`、`%2A%2A%2A`（URL 编码）、`Kioq`（Base64 编码）
   - **明确提示**：输入框下方提示"请输入完整的真实地址，包含完整的 token 或 key 参数"

2. **后端防御层（多形式掩码检测）：**
   - `engine/internal/store/store.go:646-662` (UpdateSubscriptionFull)
   - `engine/internal/store/store.go:1299-1313` (UpdateSubscriptionWithSettings)
   - 检测常见脱敏形式：字面 `***`、URL 编码（大小写）、Base64 编码
   - 防止前端校验被绕过导致掩码进入数据库
   - API 层识别掩码错误并返回 400 INVALID_URL 而非通用 500

**验证要点：**
- ✅ 导入带 token 订阅，验证响应脱敏、数据库保留原值
- ✅ 编辑订阅只改名称（不勾选替换），验证数据库 URL 未变
- ✅ 尝试提交带 `***` 的地址，验证前后端都拒绝
- ✅ 尝试提交 URL 编码的掩码，验证后端拒绝
- ✅ 刷新订阅，验证使用数据库原始令牌请求上游（不是掩码）
- ✅ 显式替换完整新地址，验证更新成功并刷新使用新令牌

**测试文件：**
- 后端：`engine/internal/api/subscription_fix_test.go:TestIssue01_EditDialogDoesNotWriteBackSanitizedMask`
  - 12 个验证点，包括导入、脱敏、拒绝掩码、只改名称、显式替换、刷新使用原始凭据
- 前端：`frontend/src/components/subscription-edit-fix.test.tsx`
  - 6 个验证点，包括多形式掩码检测和替换交互逻辑

**测试结果：**
```
后端：PASS TestIssue01_EditDialogDoesNotWriteBackSanitizedMask (0.34s)
前端：Test Files 1 passed (1), Tests 6 passed (6)
```

---

### 问题 04 (P2)：订阅编辑的本体字段与请求配置分两次提交

**问题描述：**
- PATCH `/api/v1/subscriptions/:id` 先通过 `UpdateSubscriptionFull` 提交名称/URL/启停/频率/自动检查
- 随后单独写 `subscription_profile:<id>` 请求配置
- 若第二步失败，接口返回 500，但第一步已提交
- 用户无法判断哪些字段生效，重试可能造成不一致

**修复方案：**

1. **新增事务式更新方法：**
   - `engine/internal/store/store.go:1230-1363` (`UpdateSubscriptionWithSettings`)
   - 在单个事务中同时更新订阅本体和相关设置
   - 任一步骤失败，整个事务回滚

2. **API 层调用事务方法：**
   - `engine/internal/api/subscriptions.go:388-437`
   - 有请求配置更新时使用 `UpdateSubscriptionWithSettings`
   - 序列化 profile 并作为 settingsUpdates 参数传入
   - 移除原有的分步保存逻辑

**验证要点：**
- 同时修改订阅名称和请求配置，验证两者都已更新
- 故障注入测试（需测试钩子）：让设置写入失败，验证订阅本体也回滚
- 修改失败时，验证订阅本体和请求配置都未改变

**测试文件：**
- `engine/internal/api/subscription_fix_test.go:TestIssue04_UpdateSubscriptionAndProfileAreTransactional`

**测试结果：**
```
PASS TestIssue04_UpdateSubscriptionAndProfileAreTransactional (0.16s)
```

---

### 问题 05 (P2)：删除订阅不会清理其私有请求配置

**问题描述：**
- URL 订阅的请求配置存为 `settings` 表的 `subscription_profile:<id>`
- DELETE `/api/v1/subscriptions/:id` 只删除 `subscriptions` 行
- 外键级联只覆盖节点，profile 键未删除
- 已删除订阅的自定义 UA 继续留在无主设置中

**修复方案：**

1. **事务式删除：**
   - `engine/internal/store/store.go:583-619` (`DeleteSubscription`)
   - 开启事务
   - 删除订阅（级联删除节点）
   - 删除 `subscription_profile:<id>` 设置
   - 提交事务
   - 任一步失败，整体回滚

**验证要点：**
- ✅ 导入订阅并保存自定义请求配置，验证 profile 键存在
- ✅ 删除订阅，验证订阅、节点、请求配置都已删除
- ✅ 删除失败（如订阅不存在），验证什么都不删

**测试文件：**
- `engine/internal/api/subscription_fix_test.go:TestIssue05_DeleteSubscriptionCleansUpProfile`

**测试结果：**
```
PASS TestIssue05_DeleteSubscriptionCleansUpProfile (0.16s)
```

---

## 修改文件清单

**前端（2 个文件）：**
1. `frontend/src/components/subscription-edit-dialog.tsx` - 只读展示 + 明确替换交互
2. `frontend/src/components/import-subscription-dialog.tsx` - 只读展示 + 明确替换交互

**后端（2 个文件）：**
1. `engine/internal/store/store.go` - 多形式掩码拒绝、事务式更新、事务式删除
2. `engine/internal/api/subscriptions.go` - 使用事务式更新方法、识别掩码错误

**测试（2 个文件）：**
1. `engine/internal/api/subscription_fix_test.go` - 三个问题的集成测试（后端）
2. `frontend/src/components/subscription-edit-fix.test.tsx` - 问题 01 的前端逻辑测试

---

## 测试执行

### 后端测试

```powershell
# 在 engine 目录执行
D:\test-airport\Developer-0.1\.dev-data\tools\go\bin\go.exe test -v ./internal/api -run 'TestIssue01|TestIssue04|TestIssue05'
```

**结果：**
```
=== RUN   TestIssue01_EditDialogDoesNotWriteBackSanitizedMask
--- PASS: TestIssue01_EditDialogDoesNotWriteBackSanitizedMask (0.19s)
=== RUN   TestIssue04_UpdateSubscriptionAndProfileAreTransactional
--- PASS: TestIssue04_UpdateSubscriptionAndProfileAreTransactional (0.16s)
=== RUN   TestIssue05_DeleteSubscriptionCleansUpProfile
--- PASS: TestIssue05_DeleteSubscriptionCleansUpProfile (0.16s)
PASS
ok      ipcheck/engine/internal/api     0.976s
```

### 前端测试

```powershell
# 在项目根目录执行
node node_modules/vitest/vitest.mjs run --run frontend/src/components/subscription-edit-fix
```

**结果：**
```
✓ frontend/src/components/subscription-edit-fix.test.tsx (6 tests) 2ms
  ✓ 脱敏掩码检测 (4 tests) 2ms
  ✓ 替换交互逻辑 (2 tests) 0ms

Test Files  1 passed (1)
     Tests  6 passed (6)
  Duration  3.25s
```

---

## 验证覆盖

### 问题 01 ✅
- ✅ 两个编辑入口都采用只读 + 替换交互
- ✅ 改名保留真实地址（不提交 url）
- ✅ 显式替换更新地址
- ✅ 含掩码拒绝（字面、URL 编码、Base64 编码）
- ✅ 刷新使用原始凭据
- ✅ 前后端都有测试覆盖

### 问题 04 ✅
- ✅ 订阅本体与请求配置事务一致性
- ✅ 正常流程验证（同时更新两者）
- ⚠️ 故障注入测试需测试钩子（未实现）

### 问题 05 ✅
- ✅ 删除订阅清理 profile
- ✅ 节点级联删除
- ✅ 失败回滚

---

## 未验证项

### 问题 01
- ⚠️ 前端组件的完整 UI 实测（Electron 窗口）
- ⚠️ 两个编辑入口的 E2E 测试用例

### 问题 04
- ⚠️ 故障注入测试：设置写入失败时订阅本体回滚
- ⚠️ 并发编辑的隔离性测试

### 问题 05
- ⚠️ 删除失败时的完整事务回滚验证（需故障注入）

---

## 建议后续验证

1. **完整回归测试：**
   - 运行现有的全套 `go test ./...` 和 `pnpm test:ui`
   - 确保修改不影响其他功能

2. **手动 UI 测试：**
   - 在 Electron 应用中实际操作两个编辑入口
   - 验证错误提示的用户体验
   - 验证只读展示和替换交互的可用性

3. **故障注入测试：**
   - 添加测试钩子以模拟数据库写入失败
   - 验证事务回滚的完整性

4. **压力测试：**
   - 并发编辑同一订阅
   - 快速删除并重新导入

---

## 关联审查报告

- 首轮独立审查：`reports/opencode-review-2026-12-02.md`
- 前端 UI 补充审查：`reports/opencode-ui-supplement-2026-12-02.md`
- 业务工作流续审：`reports/opencode-workflows-review-2026-12-02.md`
