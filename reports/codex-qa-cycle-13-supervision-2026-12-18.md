# Codex QA Cycle 13 监督记录

**日期：** 2026-12-18  
**最终快照：** HEAD `419b9e9e22853d1b95117324bdb0984d0b9610c9` + WIP，`build/qa-cycle-13/snapshot-final.json` 的 `diffSha256=1675f25d9b5f24dac538077b2db93aaae535b4a4eacc68fb1df7125963e0b91a`  
**结论：** 本轮无新增 P0-P3；外部发布边界仍未闭环，未标记正式上线通过。

## 本轮修复与复审

- Cycle 13 发现 P2：存在但无有效 manifest 的自定义 `run.mihomoPath` 会阻断 bundled archive，设置页没有清除/恢复入口。ZCode 只改前端，在运行参数页增加“恢复默认路径”按钮和服务端 `defaults.run.mihomoPath` 恢复流程；后端 fail-closed 未改。
- 妙手复审 P2：PASS；同时指出说明文案把“空路径”误写成可由启动逻辑忽略，属于 P3。
- ZCode 修正 P3 文案，改用 `@ipcheck/ui` 的 `Button`；妙手 P3 复审 PASS。
- 最终独立收口报告：`reports/miaoshou-qa-cycle-13-final-2026-12-18.md`，结论为 **无新增 P0-P3**。

## 本轮证据

| 检查 | 结果 | 证据 |
|---|---|---|
| 最终独立窄回归（Miaoshou） | PASS：5 个 Vitest 文件 141/141；Go 5 个包 | `reports/miaoshou-qa-cycle-13-final-2026-12-18.md` |
| 前端全量 Vitest | PASS：84 文件 / 1160 测试 | `build/qa-cycle-13/final-vitest-full.log` |
| Go 全量测试 | PASS：20 个包 | `build/qa-cycle-13/final-go-full.log` |
| `pnpm build` | PASS：前端、桌面、Go sidecar 均构建完成 | `build/qa-cycle-13/final-build.log` |
| arm64 QA 打包 + 安装/启动冒烟 | PASS：7/7 | `build/qa-cycle-13/final-qa-package.log` |
| 最新 packaged 窗口矩阵 | PASS：28/28 + 订阅弹窗 2/2 | `build/native-window-matrix/run-rIYlFU/results.json` |
| `pnpm qa:integration` | PASS：16/16 | `build/qa-cycle-13/final-qa-integration.log` |
| `pnpm budget:frontend` | PASS | `build/qa-cycle-13/final-frontend-budget.log` |
| `pnpm lint` / `git diff --check` | PASS | `build/qa-cycle-13/final-lint-after-scripts.log` |
| 真实引擎运行中取消（fake mihomo、paste 夹具、queued 语义） | PASS：27/27 | `build/qa-cycle-13/final-m2-cancel-retry5.log`、`docs/evidence/m2/m2-cancel.json` |

## 取证边界

- `pnpm evidence:m5-tray` 两次均为 106/108。失败仅为脚本首个运行窗口内采样到一帧且任务仍未到终态；脚本未注入 fake kernel，真实引擎在准备内核，未证明产品取消或进度失败。因此没有把这两项伪判为产品 BUG，也没有把该脚本结果记作 PASS。
- 本轮已把 `capture-m2-cancel.mjs` 从回环订阅 URL 改为 paste 夹具，补充 test-fixture manifest，并按当前 `queued` 队列语义更新断言；这是 QA 取证脚本修正，不改变产品安全策略。
- 真实 Electron 托盘/原生弹窗证据存在，但本机 `AXIsProcessTrusted=false`，无法合成真实按钮点击；M5 取证中“取消/退出清理”通过了可验证部分，不能说成完整人工交互验收。
- VoiceOver 进程在本机运行，已有焦点/可访问名称证据（`build/qa-cycle-12/voiceover-evidence.json`），但没有语音听读或转写，不能替代真实辅助技术验收。
- 本机 `security find-identity -v -p codesigning` 仍为 0 个有效身份；签名、公证、Gatekeeper 正常分发未完成。macOS 13+ 已按产品决策写入 `README.md` 和 `docs/RELEASE-ACCEPTANCE.md`。

## 最终状态

最终快照的独立复审没有新增 P0-P3；P1/P2/P3 修复均已独立关闭或有明确证据边界。正式发布仍需用户/外部提供 Apple 签名与公证身份、真实 VoiceOver/NVDA 验收环境、Windows 实机验收（如承诺 Windows），并完成签名后的 Gatekeeper/安装/退出链路验收。当前所有改动仍是未提交 WIP，未执行 commit/push/reset/checkout/stash/clean。
