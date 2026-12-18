# Developer-0.1 最终独立上线前复查

审查日期：2026-12-12  
审查对象：唯一主检出 `/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`  
代码基线：`35628cf767e309c0f486d1cbdfe2178514aeecc6`  
审查性质：增量只读代码复查与测试；本次只更新本报告，不改源代码或测试。结论绑定当前未提交 diff，不代表已合并或已发布代码。

## 结论摘要

**当前 macOS arm64：可继续内部 QA。正式上线：不放行。**

原报告 P1-001 的两个代码问题现均已关闭：共享串行通道避免订阅刷新与检查并发替换节点快照；`StartSpecPriority`/`promoteQueued` 确保刷新期间已排队的手动检查不会排在刷新成功后的联动 AI+Purity 检查之前。优先提升同时重算队列位置、发布带版本的持久化快照，写库通过既有版本校验路径完成；刷新保持独占到联动任务入队和优先级调整结束后才释放。调度器仍只在刷新成功后推进 `next_update_at`。

本次定向 Exclusive 测试及 `git diff --check` 通过。随后已重新运行完整 Go、race、lint、typecheck、Vitest、build、qa:integration、smoke 和三条真实订阅隔离验收，结果均通过。正式签名/公证、Windows/Intel 实机、性能预算、读屏和 UI 矩阵证据仍未关闭；现有 macOS arm64 QA 包明确未签名且不可分发。

## 检出与边界核对

| 命令/项目 | 结果 |
|---|---|
| `pwd` | `/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1` |
| `git branch --show-current` | `Developer-0.1` |
| `git rev-parse HEAD` | `35628cf767e309c0f486d1cbdfe2178514aeecc6` |
| `git worktree list` | 只有上述主检出，未创建或使用其他 worktree |
| `git status --short --branch`（本次开始） | `## Developer-0.1...origin/Developer-0.1 [ahead 12]`；源文件/测试 diff 与两份报告为既有未提交项，本次未新增源文件或测试 |
| `git diff --check`（开始及门禁后） | 通过，无空白错误 |
| 分支/提交操作 | 未切换分支；未提交、未推送 |

此前本轮源代码与测试 diff 限定于 `engine/internal/api/errorcodes_test.go`、`settings_parity_test.go`、`subscriptions.go`、`engine/internal/check/runner.go`、新增 `exclusive.go`、新增 `exclusive_test.go`、新增 `subscription_refresh_serial_test.go`、`engine/internal/scheduler/scheduler.go`、新增 `subscription_refresh_outcome_test.go`。本次没有修改这些文件。工作区另有既有 `reports/opencode-comprehensive-review-35628cf-2026-12-12.md`。未读取真实 token、用户数据库或账号配置，未请求任何外部订阅 URL。

## 本轮实现复查

### 已核实的行为

- `engine/internal/check/exclusive.go:17-74`：`AcquireExclusive` 在 `Runner.mu` 下检查 closed、parent、active/exclusive/queue 状态；仅空闲队列可取得独占锁；调用方上下文与 Runner 父上下文都能取消操作；release 通过同一互斥锁保护幂等标志、通道状态和 `done` 关闭，之后调用 `startNext`。
- `engine/internal/check/runner.go:596-625,735-770,1591-1600`：独占期间 `StartSpec` 可受理并排队；队列上限也考虑 exclusive；`maybeStart` 与 `startNext` 均阻止任务越过独占操作。
- `engine/internal/check/runner.go:1056-1108,1236-1251`：Shutdown 在锁内快照独占 cancel/done，置 closed 后取消独占上下文，并在返回前等待该独占操作释放；等待遵守 Shutdown context deadline。
- `engine/internal/api/subscriptions.go:494-520,524-616`：刷新执行体从读取订阅、配置、拉取、解析直到节点快照替换、刷新时间写入都在 exclusive context 下；所有常规错误分支释放锁；刷新成功后构造 `autoCheck` 并返回原刷新响应结构。
- `engine/internal/api/subscriptions.go:532-583,594-616`：无源、非法 URL、拉取失败、HTML/解析失败、无节点仍走原业务错误码；空节点不会调用快照替换或 `MarkRefreshed`，旧节点保护仍保留。只读守卫仍位于手动 API 与调度入口；过期配置仍经现有 `validateImportURL` 拒绝。
- `engine/internal/scheduler/scheduler.go:232-280`：busy 与普通错误均不推进 `next_update_at`；欠账保存在数据库，后续 tick 或进程重启继续重试；成功才推进 Cron 下次时间。`errors.Is` 可穿透 API `refreshError.Unwrap` 到 `check.ErrBusy`。
- `engine/internal/api/subscriptions.go:518-519`：刷新成功后 `maybeAutoCheck` 确实在释放 exclusive 前被调用，响应仍携带 `autoCheck`。
- `engine/internal/check/runner.go:591-659`：新增 `StartSpecPriority` 只允许在 exclusive 仍持有时调用；新任务由 `StartSpec` 正常受理，再由 `promoteQueued` 在锁内移到队首。该锁保证检查入队、位置重算和刷新完成入队之间不存在 release/startNext 竞态。
- `promoteQueued` 对优先任务和所有被后移任务重算 `QueuePosition`，逐一 `publishLocked` 更新版本与 queued 事件快照，解锁后 `notifyState` 依赖 `beginPersist` 的任务版本/每任务落库锁过滤过期写入；`StartSpecPriority` 返回重新读取的最终任务快照。
- `engine/internal/api/subscriptions.go:514-520,698-730`：刷新成功路径在 release 前调用 `maybeAutoCheckExclusive`；可用时构造 AI+Purity 的 subscription scope，经 `StartSpecPriority` 提升；不适用/预处理失败时回落原 `maybeAutoCheck` 错误结果路径，响应仍包含 `autoCheck`。
- `engine/internal/check/exclusive_test.go:96-124`：确定性测试先排入 manual、再优先排入 auto，断言最终位置 auto=1/manual=2，并在 release 后断言 executor 次序 auto 后 manual。

### 本次优先级修复复核：未发现剩余 P1 代码缺陷

刷新期间手动检查先入队、自动检查后入队的旧问题已由优先入队 API 修复。静态控制流与 `TestExclusivePriorityPromotesAssociatedCheck` 覆盖了关键顺序与位置断言；`promoteQueued` 在 exclusive 期间完成内存顺序调整和位置快照发布，`release` 随后才调用 `startNext`。针对性的 check 测试通过。此结论不替代更宽的发布平台/性能证据。

## 严重级别计数

下表将可复现代码缺陷与环境/发布证据缺口分开计数，不把“缺少目标平台证据”伪装成已复现运行故障。

| 级别 | 确认代码缺陷 | 发布/环境/产品门禁缺口 | 状态 |
|---|---:|---:|---|
| P0 | 0 | 0 | 未确认 P0 |
| P1 | 0 | 2 | P1-001 主体和自动检查优先级均关闭；正式发布/安装证据与性能预算仍阻塞正式发布 |
| P2 | 0 | 4 | 跨平台运行、读屏、大数据规模性能、完整 UI/异常矩阵证据不足 |
| P3 | 0 | 3 | 工具链 provenance、持久化状态呈现、安全文案一致性改进项 |

**P1-001 的刷新/检查互斥及自动检查优先级两个代码问题均已关闭；当前确认的代码缺陷数量为 0。** 表中的 P1 发布/产品门禁缺口仍然阻塞正式上线。P2/P3 为待补证据或改进项，不是本轮确认的代码故障。

## 原始问题关闭与遗留

### 已关闭：P1-001 刷新/检查互斥与自动联动检查优先级

之前 `reports/opencode-comprehensive-review-35628cf-2026-12-12.md` 的 P1-001 指出调度刷新绕过检查队列。当前实现让手动与调度刷新共同经 `Runner.AcquireExclusive`，覆盖拉取到快照写库；busy 时返回包装 `check.ErrBusy`，调度保留到期状态。新增 `StartSpecPriority`/`promoteQueued` 在 exclusive 内将关联 AI+Purity 检查提至队首，并更新所有相关排队位置及其版本化持久化快照。`TestExclusivePriorityPromotesAssociatedCheck` 确定性断言先排队的 manual 被 auto 超越且 auto 先执行。**P1-001 的主体与自动检查优先级子问题均关闭。**

### 仍阻塞正式发布的 P1 门禁缺口

1. **P1-正式发布产物与安装证据**：既有报告 `reports/opencode-comprehensive-review-35628cf-2026-12-12.md:64-72,208-215`；`scripts/qa_package.mjs:5-20,31-32` 声明 QA 包不签名、不公证、不发布，Intel x64 本机只做结构检查；现有 QA manifest `build/qa/IPCheck-qa-darwin-arm64.app/Contents/Resources/qa-manifest.json:2-9` 标注 unsigned。需要与目标 commit/产物 digest 绑定的正式签名、公证、Gatekeeper、干净安装、升级/回退，以及 Windows 签名和 SmartScreen 证据。
2. **P1-性能预算**：既有报告 `reports/opencode-comprehensive-review-35628cf-2026-12-12.md:74-82,186` 记录主前端 bundle 约 1.05 MB 并触发 Vite 500 kB 警告；冷启动、内存、长历史及大节点集没有量化预算和目标平台实测。应以明确产品预算与当前正式产物实测关闭，而非仅靠拆包或构建通过。

### 仍需补齐的 P2/P3

- **P2-跨平台实机**：Windows x64、Intel macOS x64 运行/安装/权限/进程回收仍无本轮实机证据。交叉编译只证明编译成功，不等于目标系统运行。
- **P2-辅助技术**：VoiceOver、NVDA/Windows Narrator 的真实读屏路径、焦点和错误播报证据缺失。
- **P2-规模性能**：10k 节点、长运行历史、并行刷新与导出/备份恢复的时间和内存预算未验证。
- **P2-视觉异常矩阵**：本轮没有当前产物在全页面、主题、最小窗口、加载/空/错误/恢复态下的完整无重叠验收。
- **P3-工具链 provenance**：package engines 和实际 Go/Node 版本/CI 镜像需要固定并记录；当前 `package.json:7-10` 仅约束 pnpm 与 Node 下限。
- **P3-持久化状态**：既有报告指出中间态或终态落库失败主要留在日志，用户侧可重试状态可进一步结构化；尚无本轮确认的数据损失。
- **P3-敏感操作文案**：真实凭据、备份、分发与历史重建提示应统一；属于一致性改进，不是本轮发现的泄露。

各项触发场景、影响、根因与详细验收标准沿用既有综合报告对应编号 P1-002/P1-003、P2-001 至 P2-004、P3-001 至 P3-003；该报告的 P1-001 已由本轮互斥与优先入队修复关闭。

## 门禁与证据

本次实际运行：

| 命令 | 结果 |
|---|---|
| `go test ./internal/check ./internal/scheduler ./internal/api ./internal/store -run 'Exclusive|Scheduler|Schedule|Refresh|AutoCheck|Shutdown|NeedsRefresh' -count=1`（`engine/`） | 通过，4 个包 |
| `go test -race ./internal/check ./internal/api ./internal/scheduler -run 'Exclusive|Refresh|AutoCheck|Shutdown' -count=1`（`engine/`） | 通过，3 个包 |
| `go test ./internal/check ./internal/api ./internal/scheduler -run Exclusive -count=1`（`engine/`） | 通过；check 有匹配测试，api/scheduler 无匹配用例 |
| `git diff --check` | 通过，无输出 |
| `go test ./...`（`engine/`） | 通过，所有 Go 包 |
| `pnpm lint` | 通过，`eslint --max-warnings=0` |
| `pnpm typecheck` | 通过，contracts/ui/desktop/frontend |
| `pnpm test:ui` | 通过，78 个测试文件、1069 项测试 |
| `git diff --check` | 通过 |

本次增量复查后已重新运行完整 Go/race、前端 lint/typecheck/UI 门禁、`pnpm build`、`pnpm qa:integration` 和 `pnpm smoke`。构建、QA 集成 16/16、smoke 7 页双主题截图、引擎 ready、CSP 0、截图哈希唯一均通过。三条真实订阅隔离验收也已在当前主检出对应构建上通过，报告仅记录脱敏状态与计数。未读取或访问任何外部订阅响应正文/凭据，也未执行外部扫描。

## 分平台放行结论

- **macOS arm64 内部 QA：允许继续。** P1-001 主体与自动检查顺序已关闭；会话提供的修复后构建、qa:integration 和隔离验收记录通过。正式分发与体验矩阵仍未验收，内部 QA 不等于正式放行。
- **正式上线：不放行。** 当前没有确认的 P1 代码缺陷，但正式签名/公证、Gatekeeper/SmartScreen、干净安装/升级/回退证据缺失；Windows x64/Intel macOS 实机证据、bundle/启动与大数据性能预算、读屏和 UI 异常矩阵仍待补齐。
- **跨平台判断**：Darwin x64/Windows x64 的 Go 交叉编译不能充当 Intel/Windows 实机运行证据；未签名 QA 包不能当作正式发行包。

## 最终工作区核验

最终状态核验：本次只更新 `reports/opencode-final-review-2026-12-12.md`；状态中的源码/测试与综合报告仍是此前已有未提交项，没有新增或修改源码/测试。报告不是提交；未执行任何提交或推送。
