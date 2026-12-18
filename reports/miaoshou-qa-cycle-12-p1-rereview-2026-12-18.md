# Cycle 12 P1 独立复审：导出历史真实凭据查看确认

**日期：** 2026-12-18  
**Verdict：PASS（Cycle 12 P1 已关闭，限前端交互防护与本轮复验范围）  
**复审范围：** 仅审查 `frontend/src/pages/ExportPage.tsx` 与 `frontend/src/pages/export-page.test.tsx` 中真实凭据历史记录查看确认逻辑；不复核 Cycle 12 其他发现。

## 快照与变更边界

- 工作区：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`
- HEAD：`419b9e9e22853d1b95117324bdb0984d0b9610c9`
- 工作树含多项既有 WIP；两个目标文件均有未提交修改。本次审查基于当前文件/diff，不把工作树改动归因于 HEAD，也不声称结论对应干净提交。
- 已查看指定文件实际 diff。`ExportPage.tsx` diff 还包含文件名唯一后缀提示的既有/并行改动；与本次 P1 无关，不作评价。
- 未修改源码、未暂存或清理文件、未 commit/push/reset/checkout/stash/clean；未使用真实凭据，也未外传数据。本报告为唯一新增文件。

## 实际差异与行为核验

在 `HistoryTab` 中新增 `handleOpen(record)`：当 `credentialMode === 'real'` 时调用 `useConfirmDialog().confirm`，确认文案明确指出会按历史记录重建配置并在界面显示真实密码/UUID。用户取消时在 `if (!confirmed) return` 结束处理，因此不会调用 `open.mutate`，也就不会发详情 GET。明确确认后才执行 `open.mutate(record.id)`。占位记录跳过确认，保留原有直接查看行为。

`useConfirmDialog` 的现有实现让取消、Escape、遮罩点击结算为 `false`；关闭时同步卸载对话框，然后 resolve Promise 并恢复焦点到触发控件。因 `handleOpen` 在确认 Promise 完成前不会调用 mutation，确认框关闭与详情请求的顺序明确为：确认结算并关闭 → Promise 续行 → 发 GET。实现没有提前取详情，也没有在取消路径展示正文。

新增测试覆盖：占位记录无确认直接 GET 并显示内容；真实记录取消不发 GET 且无内容区域；真实记录确认后发 GET 并显示详情。已有确认框测试还验证 Esc/取消后的触发焦点恢复，但并非针对本次历史查看按钮逐项断言。

## 证据命令与结果

| 命令 | 结果 |
|---|---|
| `git -C /Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1 rev-parse HEAD` | `419b9e9e22853d1b95117324bdb0984d0b9610c9` |
| `git -C /Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1 diff -- frontend/src/pages/ExportPage.tsx frontend/src/pages/export-page.test.tsx` | 已检查实际 diff；确认上述 guard、时序和三条新增用例 |
| `pnpm exec vitest run frontend/src/pages/export-page.test.tsx`（仓库根目录） | PASS：1 个文件，51/51 tests，通过；耗时 4.55s |
| `pnpm --dir /Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1/frontend typecheck` | PASS：`tsc -p tsconfig.json --noEmit`，退出码 0 |

有一次 typecheck 尝试使用相对 `--dir frontend`，当时 shell cwd 为 `engine`，因路径不存在而在启动阶段失败；随后绝对路径命令成功。该路径错误不是 typecheck 失败，不计作代码诊断。

## 判定与剩余边界

- **Cycle 12 P1：已关闭。** 真实凭据历史内容不会在点击“查看”时未经确认就请求/渲染；取消不发详情 GET，确认后才请求；占位记录保留直接查看路径。专项测试和 typecheck 均通过。
- **焦点与确认框：** 实现复用受控确认框，其焦点陷阱/初始聚焦/关闭回焦逻辑已源码检查；本次新增用例没有专门断言本历史按钮触发后的焦点归还、Shift+Tab/Escape/遮罩全部操作。现有共享确认框测试覆盖部分焦点与 Escape 行为。没有发现本次接线引入焦点回归的证据，但这不是 Electron/真实辅助技术验收。
- **安全边界：** 这是 renderer 的显式用户确认，不是权限隔离或后端授权。确认后 GET 仍会按历史记录重建并返回真实内容；具有应用内请求能力的其他代码路径仍需独立审查。未测试或主张后端拒绝未确认 GET。
- **未覆盖：** 未启动真实 Electron、未运行 VoiceOver/NVDA、未使用真实凭据；测试采用合成 fixture/mock API。结论仅限当前 WIP 前端行为，不代表 Electron、读屏或整体 Cycle 12 全部验收通过。
