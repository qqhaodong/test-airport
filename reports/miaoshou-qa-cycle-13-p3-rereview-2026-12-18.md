# Cycle 13 P3 文案修正后独立复核

**日期：** 2026-12-18  
**Verdict：PASS（P3 文案问题已关闭）  
**范围：** 仅复核 mihomo 路径说明文案与恢复默认按钮组件，不扩展 Cycle 13 其他审计范围。只读源码/Git；唯一新增文件为本报告，未改源码或旧报告，未 commit。

## 快照与实际差异

- 工作区：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`
- HEAD：`419b9e9e22853d1b95117324bdb0984d0b9610c9`
- `build/qa-cycle-13/snapshot-p3fix.json` 声明 `diffSha256=ed999f0e2562de9ba54d10454aa242f757a064e09fc7633020c1f69798a6039c`；复算 `git diff --binary HEAD | shasum -a 256` 完全一致。
- 相对前一 P2 修复快照，实际产品修改仍仅在 `frontend/src/components/settings-panels.tsx`；`SettingsPage.tsx` 无新增差异，设置测试只增加对新文案的断言。工作树保留其他既有 WIP，本报告结论仅绑定以上指纹。
- 实际新文案为：`路径存在但完整性校验失败会阻止检查；使用"恢复默认路径"清除误配。不存在的路径会按启动逻辑使用数据目录中的默认内核路径。`
- 恢复按钮现使用 `@ipcheck/ui` 的 `Button size="sm" variant="ghost"`，保留 `disabled={ctx.disabled}`、可见文字“恢复默认路径”和 `aria-label="恢复默认 mihomo 路径"`。

## 文案与后端口径

P3 已关闭。后端 `engine/internal/settings/settings.go:99-104` 的 `Normalize` 会把空/纯空白值补成 `Default().Run.MihomoPath`；`settings.go:243-247` 的 `validateMihomoPath` 拒绝空路径。因此新文案没有再声称空路径可清除/会被忽略，明确引导使用“恢复默认路径”按钮。

不存在路径的行为也与文案相符：引擎装配只把存在且非目录的自定义路径选为 `BinaryPath`；否则采用 `dataDir/bin/mihomo`（Windows 为 `mihomo.exe`）作为默认内核路径。此处“数据目录中的默认内核路径”比此前“内置内核”表述准确，不暗示一定从 app Resources 中直接运行内核。

## 验证

执行一次：`pnpm exec vitest run frontend/src/pages/settings-engine.test.tsx`

结果 PASS：1 个测试文件、32/32 tests 通过，耗时 3.36s。测试新增了完整说明文本断言；该运行环境为 Vitest，不是 Electron/屏幕阅读器。

## 剩余边界

本次未运行 typecheck/lint（本轮只要求指定 Vitest），未启动真实 Electron 或 packaged app，也未做 VoiceOver 听读。按钮交互仍由前一轮确认：它通过既有 draft patch 和保存栏提交默认值；本轮只验证实际 diff 未破坏按钮 API/可访问名称及文案语义。结论仅表示指定 P3 文案问题关闭，不外推为 packaged 内核或辅助技术验收通过。
