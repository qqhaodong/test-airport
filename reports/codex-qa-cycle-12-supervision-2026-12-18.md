# Codex QA Cycle 12 监督记录

**日期：** 2026-12-18  
**状态：** P1 已关闭；P2 与上线外部门槛仍未全部闭环  
**快照：** HEAD `419b9e9e22853d1b95117324bdb0984d0b9610c9` + 未提交 WIP

## 本轮新增

- ZCode 修复导出历史真实凭据“查看”无二次确认：真实记录先走 `useConfirmDialog`，取消不发详情 GET、不显示正文；确认后才请求；占位记录保持直接查看。
- Codex 复核实际 diff，未发现提前请求或取消路径泄漏。
- 妙手独立复审结论为 **PASS**，仅限前端交互防护与本轮复验范围；报告见 `reports/miaoshou-qa-cycle-12-p1-rereview-2026-12-18.md`。
- P2 外部 `mihomoPath` 评估：文件存在但清单/版本/摘要无效时保持 fail-closed，不静默回退 bundled archive；是否补充面向用户的修复指引仍待产品决策。

## 本轮证据

| 检查 | 结果 | 证据 |
|---|---|---|
| 导出页专项 Vitest | PASS，51/51 | 妙手独立复验；Codex 同命令复验通过 |
| 前端全量 Vitest | PASS，84 文件 / 1159 测试 | `build/qa-cycle-12/codex-vitest-full.log` |
| Go 全量测试 | PASS，20 个包（含缓存） | `build/qa-cycle-12/codex-go-full.log` |
| `pnpm typecheck` | PASS | `build/qa-cycle-12/codex-typecheck.log` |
| `pnpm lint` | PASS，0 warning | `build/qa-cycle-12/codex-lint.log` |

## 上线门槛

- **Apple 签名/公证：未闭环。** 本机 `security find-identity -v -p codesigning` 为 0 个有效身份；仓库只生成未签名 QA 包，正式签名/公证步骤见 `docs/RELEASE-ACCEPTANCE.md`，尚无自动化发行流水线。
- **VoiceOver：部分闭环。** 本机 VoiceOver 进程已启动，已有 onboarding/主导航焦点与可访问名称证据（`build/qa-cycle-12/voiceover-evidence.json`）；尚无语音转写或人工听读记录。
- **NVDA：未闭环。** 本机为 macOS，不能替代 Windows NVDA 实机；需要独立 Windows 运行环境。
- **macOS 版本：已决策。** 产品确认支持 macOS 13+，macOS 12 不再支持；Electron 45.2.2 的最低系统版本为 13.0，已写入 `README.md` 与 `docs/RELEASE-ACCEPTANCE.md`。
- **Windows：仍为开发预览。** 交叉编译和 staging 不等于 Windows 安装器、签名、NVDA 或实机验收。
- **真实 Electron 取消/失败 fixture：未闭环。** 本轮未新增该场景的打包 Electron 联合运行证据。

## 未签名安装边界

当前 QA 产物是 ad-hoc/linker-signed，未使用 Developer ID，`spctl` 与 `codesign --verify --deep --strict` 不能作为正式发行通过证据。用户自用或内部测试可以尝试在 Gatekeeper 中手动放行，必要时仅对可信产物移除 quarantine；但不同 macOS 版本、下载渠道和受管设备可能提示“无法验证”或“已损坏”，不能保证顺利安装。正式面向用户分发不应以手动绕过作为方案。当前本机无有效 codesigning identity，也未配置公证凭据。

## 当前结论

P1 安全暴露面已按最小修复关闭，相关自动化回归通过；但不能据此标记正式上线通过。正式发布仍需 Apple 签名/公证、目标平台实机证据、Windows/NVDA（若承诺 Windows）、VoiceOver 人工听读以及真实 Electron 取消/失败证据。
