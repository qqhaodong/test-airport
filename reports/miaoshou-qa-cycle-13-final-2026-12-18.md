# IPCheck QA Cycle 13 最终独立收口审计

**日期：** 2026-12-18  
**Verdict：PASS（无新增 P0-P3）**  
**审计范围：** 最终 WIP 快照下对设置页 P2 恢复路径、P1 凭据查看、运行队列/取消/失败呈现、订阅导入刷新、导出确认与可访问名称做快速独立复核；不重复判定此前已关闭的 Cycle 13 P1/P2/P3 项。

## 快照绑定与范围

- 工作区：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`
- HEAD：`419b9e9e22853d1b95117324bdb0984d0b9610c9`
- `build/qa-cycle-13/snapshot-final.json` 声明 `diffSha256=1675f25d9b5f24dac538077b2db93aaae535b4a4eacc68fb1df7125963e0b91a`；本轮复算 `git diff --binary HEAD | shasum -a 256` 一致。
- 产品源码相对 P3 快照未再变；新增 QA 取证脚本差异在 `scripts/evidence/capture-m2-cancel.mjs`（回环 URL 改用 paste、补 test-fixture manifest、按 queued 语义更新断言），fixture 辅助差异在 `scripts/evidence/fixtures/a7-fake-engine.py`。两者视为 QA 取证实现，不外推为产品行为变更。
- 工作树还有其他在途改动、证据目录和历史报告；本次均未改动。只新增本报告，未改源码/旧报告，未 commit。

## 独立复核结论

**无新增 P0-P3。** 快速源码差异审查和本轮窄回归未发现会重新打开已关闭项或引入新用户可见缺陷的证据。

- **设置页恢复路径：** 当前恢复按钮使用 `@ipcheck/ui` Button；从设置页通过 defaults 更新运行参数草稿，再走 dirty/save 流程。此前 P2 与 P3 复核已确认恢复默认交互及文案口径，本快照没有进一步产品变更。
- **真实凭据查看：** 真实凭据历史记录仍先展示确认框，取消不调用详情 GET，确认后才加载内容；占位记录仍直接查看。此前 Cycle 12 P1 已关闭，本轮未发现回归，判断限 UI/API mock。
- **运行队列、取消与失败：** 前端维持 queued 展示、取消前确认和终态错误反馈；结果持久化待补写状态可见，重试失败保留待补写状态并呈现服务端错误。API/检查定向测试覆盖 queued/cancel、终态及失败持久化路径；本轮 41 个 RunsPage 用例通过。
- **订阅导入/刷新：** 订阅表格有可访问名称与表格语义；刷新失败可见，禁用订阅保留节点提示；API 层对导入账目、刷新失败保留/竞态和非 Hy2 URI 覆盖有测试。本轮 Go API 与 subscription 包通过，前端订阅设置用例通过。未连接真实订阅。
- **导出确认：** 真实凭据记录查看需要确认；占位记录直接查看，取消确认不发详情 GET。下载文件名提示唯一后缀。前端 export 与 confirm-dialog 测试通过。
- **可访问名称：** 确认框提供 `alertdialog`、`aria-modal`、标题/描述关联、关闭后焦点恢复逻辑；恢复路径按钮有可见名称及 aria-label；订阅/导出/运行表格具备命名或语义角色。这里只能确认 DOM/源码与测试，不等同真实读屏验证。

## 本轮定向验证

| 验证 | 结果 |
|---|---|
| Vitest：`settings-engine.test.tsx`、`export-page.test.tsx`、`runs-page.test.tsx`、`settings-subscriptions.test.tsx`、`confirm-dialog.test.tsx` | PASS，5 个文件，141/141 tests |
| Go `-count=1`：`internal/api`、`internal/check`、`internal/subscription`、`internal/kernel`、`internal/export`（cwd=`engine`） | PASS，5 个包 |
| 全量构建 | 未运行；本轮只执行窄回归，未重复全量构建 |

## 外部边界与非结论

- 未以真实 **VoiceOver/NVDA** 读屏；DOM 可访问名称检查不能替代辅助技术实际听读和焦点操作验收。
- 未执行 **签名、公证或 Gatekeeper 分发验收**，不对发布签名状态作结论。
- 未在 **Windows 实机**运行；Windows 文件权限、进程/端口回收、系统对话框、Electron 打包行为均未由本轮验证。
- 本轮 renderer 使用合成 fixture/API mock，Go 包使用自动化测试；不代替真实 Electron shell + engine 的端到端运行、真实用户数据或线上网络订阅。
- macOS packaged arm64 的 Resources 内核归档实际定位/启动仍不在本轮窄收口范围内；本报告不据源码推断其运行时通过。

最终结论仅针对上述 SHA 绑定快照及审计范围：**无新增 P0-P3**。外部边界未验收项保持开放，不构成发布批准。
