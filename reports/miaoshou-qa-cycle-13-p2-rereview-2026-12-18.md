# Cycle 13 P2 修复后独立复审

**日期：** 2026-12-18  
**Verdict：PASS（Cycle 13 P2 的 UI 恢复路径已关闭；另有 P3 文案准确性问题，建议更正）  
**范围：** 仅复审 mihomo 自定义路径恢复默认这一项，不复审其他 Cycle 13 缺陷。只读源码/Git；未改源码、旧报告，未 commit/push；仅新增本报告。

## 快照与变更范围

- 工作区：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`
- HEAD：`419b9e9e22853d1b95117324bdb0984d0b9610c9`
- `build/qa-cycle-13/snapshot-p2fix.json` 中 `diffSha256=daf8823509ea4dc6dd5acfef7cece9c0752607b96768177e62012b1599eb22a5`；复算 `git diff --binary HEAD | shasum -a 256` 一致。
- 相对 Cycle 13 快照新增的 WIP 改动限于 `frontend/src/components/settings-panels.tsx`、`frontend/src/pages/SettingsPage.tsx`、`frontend/src/pages/settings-engine.test.tsx`。工作区仍有其他既有 WIP；本报告只归因以上三个指定文件中的修复差异。

## P2 判定：关闭

`RunPanel` 在 mihomo 路径输入框旁新增“恢复默认路径”按钮。`SettingsPage` 将点击处理接到 `data.defaults.run.mihomoPath`，调用现有 `patch('run', ...)`，由运行参数组 dirty 状态与 `SaveBar` 管理；点击按钮不直接 PUT。用户随后通过原有“保存”动作提交整组设置，或通过原有“撤销修改”放弃草稿。新增测试以自定义路径为初态，断言按钮及可访问名称、点击后输入变为服务端默认值、dirty 后保存成功，且 PUT 中的 `run.mihomoPath` 为默认值。

因此，用户可以从 UI 清除误配并恢复当前平台服务端提供的默认路径；修复满足本项最小恢复要求。后端 fail-closed 未修改，未通过放松内核校验来实现恢复。判断限定于前端交互及 mock API 测试，不声称 packaged 内核已被实际运行或验证。

**证据位置：** `frontend/src/components/settings-panels.tsx:95-120`、`frontend/src/pages/SettingsPage.tsx:469-497`、`frontend/src/pages/settings-engine.test.tsx:159-209`。

## 发现

### P3：说明把空路径描述成启动时忽略，与设置校验/归一化行为不符

**实际文案：** `frontend/src/components/settings-panels.tsx:119` 写有“空的/不存在的路径由启动逻辑忽略并使用内置内核”。

**证据：** 后端 `engine/internal/settings/settings.go:99-104` 的 `Normalize` 会把空/纯空白 mihomo 路径补为 `Default().Run.MihomoPath`；`settings.go:243-247` 的 `validateMihomoPath` 又会拒绝空路径（错误为“mihomo 路径不能为空”）。因此空路径不是用户可保存的清除方式；空值保存不会原样持久化。不存在路径在引擎选择处的处理与空值不同，不能用“空的/不存在”合并表述。

**影响：** 用户可能误以为清空输入框即可切回内置内核，或无法理解为何空值保存被拒绝/被默认化。恢复按钮本身工作正常，故该文案问题不重新打开 P2。

**建议：** 将说明改为“存在但完整性校验失败的自定义路径会阻止检查。使用‘恢复默认路径’清除自定义路径并恢复默认值；不存在的路径会按启动逻辑回退到数据目录中的默认内核路径。”若产品对“内置内核”与数据目录默认内核另有精确定义，应采用设置/内核实现中的同一术语，避免把默认路径误称为包内 bundled kernel。

## 交互与回归检查

- 恢复按钮使用原生 `button type="button"`，可见文字与 `aria-label="恢复默认 mihomo 路径"` 一致，键盘可聚焦；输入框仍有 `aria-label="mihomo 路径"`。
- 按钮与输入框采用 flex 布局，输入框 `flex: 1`，按钮独立保留内容宽度；源码未见覆盖标签、把按钮放进输入框或移除现有禁用条件。
- `disabled={ctx.disabled}` 与其他设置控件一致，保存中/引擎未就绪时不可操作。
- 恢复回调使用服务端 defaults 而非硬编码路径，适配平台默认值；仅 patch 运行参数组，不直接 PUT，也不触碰其他设置组草稿。
- 指定测试断言“保存”后的 PUT 值，但没有专门断言“点恢复后不立即 PUT”以及“撤销修改恢复自定义值”；从回调只调用 `patch`、现有 SaveBar 接线可核对未发现绕过保存或草稿隔离回归。该项可作为后续测试增强，不阻止本次 P2 关闭。

## 验证结果

| 命令 | 结果 |
|---|---|
| `pnpm exec vitest run frontend/src/pages/settings-engine.test.tsx` | PASS：1 个文件，32/32 tests，通过；耗时 3.27s |
| `pnpm --dir frontend typecheck` | PASS：`tsc -p tsconfig.json --noEmit`，退出码 0 |
| `pnpm exec eslint frontend/src/components/settings-panels.tsx frontend/src/pages/SettingsPage.tsx frontend/src/pages/settings-engine.test.tsx --max-warnings=0` | PASS，退出码 0，无输出 |

## 剩余边界

本次没有启动真实 Electron 或 packaged 应用，没有运行内核归档安装，也没有覆盖 VoiceOver/真实辅助技术；不据此声明 packaged 路径切换、实际内核可用性或屏幕阅读体验通过。P2 的结论只表示用户可通过 UI 草稿与保存流程恢复服务端默认路径。总体建议：**P2 PASS；文案 P3 更正后更准确。**
