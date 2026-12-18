# IPCheck 首审并发专项复核

- 复核日期：2026-12-15
- 目标快照：`0a686489a9742eace5991c960db2d1b52ffdbac2`
- 工作区：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`
- 复核边界：只读源码与现有测试；不触发真实网络、不使用真实用户数据、不修改源码、不执行 Git 写操作；范围限于本任务指定的四类并发时序。
- 证据口径：本报告为静态调用链审查。没有执行屏障竞态实验或测试，因此所有竞态结论均标为“待验证”，不冒称已动态复现。文件行号对应上述 HEAD。

## 结论

**Verdict：NEEDS HUMAN（并发行为尚未完成动态验收）**。静态证据显示订阅刷新写回及订阅定时推进均缺少来源/规则版本条件；备份恢复也未将已保存 LAN 偏好同步应用到运行中的分发服务。调度器退出则存在 Stop 等待上限，但引擎退出先执行 Runner Shutdown，后续 defer 再 Stop Scheduler；Runner 会取消并等待独占刷新，现有证据不足以认定 Store.Close 竞态成立。

| 严重度 | 已确认 | 待验证候选 | 合计 |
|---|---:|---:|---:|
| P0 | 0 | 0 | 0 |
| P1 | 0 | 3 | 3 |
| P2 | 0 | 0 | 0 |
| P3 | 0 | 0 | 0 |

“待验证候选”不等于已确认缺陷；动态屏障实验完成前，不应将其作为最终可触发缺陷计数或验收通过依据。

## ENG-01：慢刷新可能按旧来源快照写入订阅

- 严重度：P1，待验证
- 证据：订阅编辑 API 在 [subscriptions.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go:362) 接受 URL、启用状态及请求配置修改，写入点为 429–440；删除 API 在 459–470 直接删除。刷新先读取订阅及请求配置（529–549），等待下载/解析后以订阅 ID 写节点（601）；错误状态也只以 ID 更新（522–524、553–565、581）。[store.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store.go:1018) 的 `MarkRefreshFailed` 与 1025–1053 的 `RefreshSubscriptionNodes` 都没有比较来源 URL、Profile、启用状态或修订号。手动及定时刷新虽持有 Runner 独占通道（[subscriptions.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go:494)），订阅编辑/删除路径没有取得该通道。
- 触发步骤（待屏障实测）：启动本机 loopback 合成慢响应；对已有合成订阅发起刷新，待服务器确认请求到达后，通过 API 将 URL/Profile 改为另一组合或停用，再释放响应；分别检查节点集合、`last_error`、成功时间以及是否入队自动检查。另单独在下载等待期间删除该订阅，再释放响应。
- 静态实际行为：成功结果按订阅 ID 替换节点并清空错误；更新后自动检查使用写回时读出的 `updated` 对象（[subscriptions.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go:514)–519），其 AutoCheck 可能来自并发编辑后的数据库记录，而节点内容来自旧请求响应。下载失败时按 ID 写 `last_error`。删除后的成功事务与外键/缺行交互结果、联动检查是否实际发生，必须以本机实验确认。
- 预期：下载响应只允许提交到发起请求时的来源与配置仍匹配、且订阅仍满足刷新条件的记录；否则丢弃旧结果，不改变新配置的节点、错误状态或触发联动检查。删除后不得复活或关联触发检查。
- 影响：用户已切换来源或停用订阅时，旧源响应可能替换当前节点快照、清除/污染错误状态，或者基于新记录的 AutoCheck 设置触发检查；删除路径的实际影响未证实。
- 根因：刷新期间没有持久化版本/CAS 校验；独占队列只序列化检查与刷新，不串行化订阅编辑和删除。
- 修复建议：刷新开始时捕获来源、请求 Profile、启用态及单调修订号；成功和失败写入都在事务中以该快照作条件更新，影响行数为零则报告 stale/discarded；自动检查只在条件提交成功后使用同一提交结果触发。编辑和删除无需阻塞网络下载，但应递增修订号/删除令牌。
- 回归验收：使用 `httptest` barrier，逐项覆盖 URL 修改、Profile 修改、停用、删除；旧响应释放后断言新来源节点、last_error、last_refreshed_at 与 auto-check run 数不变；无并发控制组应能正常提交。全程仅 loopback。

## ENG-02：过期订阅快照可能覆盖新 Cron/停用后的下次更新时间

- 严重度：P1，待验证
- 证据：`tickSubscriptions` 从 `DueSubscriptions` 取一次快照，再调用刷新，最后计算并推进快照对应的时间（[scheduler.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/scheduler/scheduler.go:235)–275）。推进函数 [store.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/store.go:819)–824 按 ID 无条件更新 `next_update_at`，没有检验 enabled、Cron 或旧 next 值。对应订阅编辑可在 [subscriptions.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/subscriptions.go:362)–440 修改 Cron、启用状态及订阅字段。另有 Schedule（计划检查任务）专用的 guard/CAS（store.go:292–451），但那不是 Subscription 的更新路径，不能构成保护。
- 触发步骤（待屏障实测）：用合成 Store 固定时钟并创建到期订阅；让注入的刷新回调在 barrier 等待；Tick 取完 DueSubscriptions 快照后，经正常编辑 API 修改 Cron 或停用；释放 barrier，检查最终 `enabled`、`update_cron`、`next_update_at`。分别覆盖刷新成功及普通失败路径。
- 静态实际行为：刷新回调返回后，Tick 使用旧快照 Cron 算出的 `next`，对同一 ID 无条件写入；这会改写编辑操作写入的 `next_update_at`。`SetSubscriptionNextUpdate` 本身只改时间戳，不会复活 enabled，但停用后仍可能改变其下次更新时间字段。是否使新 Cron 下次运行时间发生用户可观察偏差需按具体时钟与 Cron 用屏障测试确认。
- 预期：并发规则变更后丢弃旧快照的推进结果；当前 Cron/启用状态及其 next 时间保持由编辑操作决定。
- 影响：新规则的到期时间可能被旧 Cron 覆盖；停用订阅也可能出现与停用时写入值不一致的 `next_update_at`。不推断其一定会触发停用订阅，因为 DueSubscriptions 仍按 enabled 筛选。
- 根因：订阅路径的推进 SQL 没有 CAS，而 Schedule 路径已有不同的字段级 CAS。
- 修复建议：为订阅更新推进增加 guard（ID、原 Cron、原 enabled、原 `next_update_at` 或 revision），仅在仍符合快照时更新；未匹配则静默丢弃旧推进结果。Cron 编辑、启停与推进共享同一 revision 语义。
- 回归验收：针对 Cron 编辑和停用分别用刷新 barrier 建立确定交错；断言旧 Tick 不改变编辑后的全部字段和 next 时间。再验证无并发时正常推进，以及队列忙时保留到期状态的现有行为不回归。

## ENG-03：备份恢复可能只更新 LAN 保存偏好，未切换运行监听

- 严重度：P1，待验证
- 证据：恢复处理器在 [m5.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/api/m5.go:861)–904 调用 `backup.Apply` 后直接构造设置视图并返回；此路径未见 `applyDistributionSecurity`。恢复事务 [restore.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/store/restore.go:30)–122 修改持久化设置和 schedules，不接触 distribution service。对照之下，常规设置 PUT 在 m5.go:275–316 保存后调用 `applyDistributionSecurity`；该函数经 `ApplyLANAccess` 应用偏好。视图在 m5.go:179–187 分别从数据库设置填 `LANAccessSaved`、从服务实时 Status 填 `LANAccessApplied`。服务 `ApplyLANAccess` 对运行中服务重启 listener 的实现位于 [service.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/distribute/service.go:166)。
- 触发步骤（待本机实测）：合成 store 保存 LANAccess 与备份设置互相相反的值；使用合成草稿在 loopback 启动分发 listener，确认当前 ListenScope；调用真实 API 恢复该备份，再检查响应中的 Saved/Applied、后续 GET 设置视图、服务 Status 和本机 listener 绑定地址。不要使用真实订阅令牌或用户数据。
- 静态实际行为：数据库中的 LAN 偏好会被恢复；已运行服务的内存偏好没有在该处理器中被显式更新，因此两者可能不一致。`buildSettingsView` 分字段展示保存值和运行时应用值，差异可见；实际监听是否仍维持旧地址以及服务重启/停止时的边界应由本机实验确认。
- 预期：恢复成功后，运行服务要么立即应用恢复后的 LAN 偏好并报告真实状态，要么明确停止/提示需重启；不应让恢复响应暗示设置已生效而运行态仍旧。
- 影响：LAN 开放/关闭偏好可能与实际监听范围暂时不同步，涉及监听暴露范围配置的一致性。
- 根因：备份恢复写入持久化设置，但没有复用设置 PUT 的运行时应用步骤。
- 修复建议：恢复事务成功后读取最终有效设置并调用同一 `applyDistributionSecurity`；应用失败时保留并返回可见错误，Saved/Applied 状态继续分别报告。确认恢复事务成功但 listener 切换失败时的产品语义。
- 回归验收：loopback 合成服务运行时恢复相反偏好的备份；断言响应和后续设置 GET 的 Saved/Applied、`LANApplyError` 与真实 `net.Listener` 绑定结果一致；再覆盖 listener 切换失败时错误可见且数据库恢复结果不被误报回滚。

## ENG-04：Scheduler Stop 超时与引擎退出顺序

- 严重度：未列缺陷；现有静态反证，动态退出压力验证未执行
- 证据：后台循环在 [scheduler.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/scheduler/scheduler.go:158)–169 以 `context.Background()` 同步执行 Tick；Stop 在 173–185 关闭循环并最多等待 2 秒。引擎在 main.go:463 注册 `defer schedulerService.Stop()`，该 defer 的注册晚于 Store.Close defer（main.go:209）及分发 Stop defer（255–259），因此 LIFO 时 Scheduler Stop 先执行，再停止分发，最后关闭 Store。信号退出路径先 `stopActiveRuns`，再关闭 HTTP server（main.go:538–559），随后函数返回触发上述 defer。Runner 的独占上下文派生自 Runner 父上下文，Shutdown 会取消并等待 release（[exclusive.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/check/exclusive.go:17)–74）；引擎 shutdown 时 `stopActiveRuns` 调用 `runner.Shutdown`（main.go:588–598）。
- 判断：Stop 的 2 秒超时确实不能保证 Scheduler goroutine 已结束；但在正常信号退出路径，Runner Shutdown 会取消在途订阅刷新并等待其释放独占通道，且 Scheduler Stop 在 Store.Close 前执行。因此现有证据不支持“正常退出时 Tick 必然越过 Store.Close 并写库”的结论。若 Runner Shutdown 超时，调用方会记录错误并 `appCancel()`（main.go:541–544），其父上下文会取消独占刷新；尚未通过长时间阻塞的 Store 调用压力实验验证所有错误/serve 异常分支。
- 既有保护：刷新被取消后仍受 `defer release()` 管理（subscriptions.go:494–510）；Runner Shutdown 为独占操作取消并等待，且独占关闭测试存在（[exclusive_test.go](/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/engine/internal/check/exclusive_test.go:204)–237）。
- 待验证项：测试 Scheduler Tick 正在阻塞刷新时发起关闭，确认 shutdown 取消请求、Tick 收尾后 Store 才关闭；同时覆盖刷新回调无视 context、Store 操作阻塞以及 `serveErr` 异常退出分支。不得据 Stop 2 秒超时单独认定为缺陷。

## 验收边界与证据缺口

- 本轮未执行测试、构建、真实浏览器或动态并发屏障实验；没有全量测试结论。
- ENG-01 至 ENG-03 的代码缺少保护有静态证据，但用户可触发的最终状态尚未以确定性交错实验确认，故均保持待验证，不能外推为 PASS 或已确认缺陷。
- ENG-04 已列明现存保护与未覆盖分支；“未发现已证实的退出写库竞态”不等于退出时序已全覆盖。
- 报告引用定位绑定到 HEAD `0a686489a9742eace5991c960db2d1b52ffdbac2`；本次未执行 Git 操作，也未生成其他报告或测试文件。
