# 后续任务清单

本轮以 macOS 为主，完成后停止在当前环境继续适配 Windows。迁移项目后从本清单继续。

## 本轮 macOS 已处理

- Unix 孤儿清理现在对 `ps` 身份查询、`SIGTERM` 失败和退出等待失败采取 fail-closed，确认旧进程退出后才允许启动替代引擎。
- 自动恢复启动进行时，手动重试不会再排入第二个 launch。
- Electron `before-quit` 已抽出可测试的事件接线 seam，验证 `preventDefault`、协调器调用和成功退出回调。

## Windows 迁移后

### 阻断项

- 为 Windows 进程创建、stdio 句柄复制、属性列表、线程、Job、进程句柄的每个失败阶段提供可重试的资源所有者，并用可注入的 Windows API 测试验证所有权不会丢失。
- 修复 Windows 非 `*os.File` 输出 writer 的启动时 EOF 等待：当前 `Start` 创建子进程后立即等待输出 pipe EOF，长时间运行的子进程仍持有继承写句柄时会在两秒后被当作启动失败并终止。`kernel_regression_test.go` 的 `syncWriter` 用例会触发该路径。
- Windows 启动时将调用方环境变量合并进父进程环境；当前 Windows 路径只传入调用方提供的环境块，非空 `env` 会丢失 `PATH`、`SYSTEMROOT` 等已有变量。
- 修复并测试 Windows 父进程监视器在 Job 查询、关闭或持续出错时的取消、重试和最终退出路径。
- 将 Windows 启动失败的进程清理责任贯通到 listener。进程、Job 或 stdio 尚未清理时，保留 listener 工作目录、日志和端口。
- 在真实 Windows 环境验证 `PROC_THREAD_ATTRIBUTE_JOB_LIST = 0x0002000D`、子进程原子加入 Job、Job 终止后的进程退出、句柄并发清理、stdio 管道及 goroutine 退出。
- 在真实 Windows 环境验证孤儿清理的首次启动、手动重试和自动恢复入口，以及权限、查询和身份不匹配时禁止启动替代进程。
- 执行 Windows 生命周期、退出流程和进程树终止测试。amd64、386、arm64 交叉编译不能代替实机结果。

### 实机验收

- 记录 Windows 版本、架构、Node、pnpm 与 Go 版本。
- 运行 Windows 全量测试、race 检查、类型检查、桌面构建和 Electron 流程测试。
- 手动验证退出超时 banner、`canRetry`、日志入口及 stop 失败后的重试。
- 为每个实机缺陷记录复现步骤、日志、修复和复测结果。

## 后续 UI 架构批次

- 全局移除项目自研 `@ipcheck/ui`，相关界面使用 Ant Design。
- 保留 `antd` 与 `AntThemeProvider`，首检引导也使用 Ant Design 组件，不创建自定义替代组件。
- 完成依赖与引用盘点、迁移回归测试、主题和可访问性验证，并对同一冻结版本进行独立复核。

## 检查进度持久化

- Store 层的 `UpdateCheckRunProgress` 和并发检查点测试已提交，但 Runner 生产路径目前仍调用 `SaveCheckRun` 持久化状态与终态，没有调用该检查点方法。完成生产接线并验证中断恢复后，再把逐节点检查点列为已交付能力。
- 退出流程已有 `before-quit` 事件接线 seam 测试，真实 Electron 窗口、托盘保留和失败对话框运行验证仍待桌面集成环境补充。

## 本轮验证边界

- 本轮 macOS 验证包含 TypeScript 类型检查、Vitest、Go 全量测试、Go vet、变更文件 ESLint 和 Electron 桌面构建。
- Windows 专属实现及其实机行为列为迁移后工作。本轮未进行 Windows 交叉编译或实机测试。
- r4 隔离验证副本曾尝试 Windows amd64、386、arm64 构建，三种架构均因 `start_windows.go` 中未使用的 `golang.org/x/sys/windows` 导入而失败。该 r4 改动未并入主仓库。
