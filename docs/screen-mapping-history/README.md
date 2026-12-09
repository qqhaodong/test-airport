# 93 屏映射历史快照：来源说明

**性质：历史快照，现版状态待复验。**

本目录是 `scripts/verify_screen_mapping.mjs` 的默认输入。校验输出 `[mapping] PASS` 只说明映射表的 01–93 编号连续、无重复、无缺号，标题与来源清单逐项一致，判定列完整——也就是**历史映射与来源清单在结构上匹配**。

映射表「判定」列里的 ✅ / 🟡 / ❌ 是 2026-11-21 另一个代码库（`ipcheck-desktop`）当时的记录，不是本仓库现版 UI 的通过结论。本仓库的 93 屏实现、功能、视觉与无障碍状态，仍须按最终源码逐条复验；这里不改写、也不代表任何历史判定在本仓库的现版状态。

## 文件

| 文件 | SHA-256 | 大小 | 来源 |
| --- | --- | ---: | --- |
| `stitch-screen-mapping.md` | `e135d53eb43ef4bd1300b3d496c0640caf99c42ee78fa177a4f6711ddcab84b1` | 66552 字节 | `08-应用开发/ipcheck-desktop/docs/stitch-screen-mapping.md`（修改时间 2026-11-21 21:09；所在目录不受 git 跟踪） |
| `manifest.json` | `2d589b8a8aa729cf06565964f97ea38860ad1d2bf191a9bc7d34194796a8d6b8` | 534287 字节 | `06-设计交付/stitch/manifest.json`（修改时间 2026-11-04 01:37）；同一内容在 `PM_V0.1` 分支的提交 `4180f2b9d5952a651036b5c5e2ac5d7a86853465` 受跟踪 |

两个文件于 2026-12-05 按字节原样复制，未做任何改写。SHA-256 与 Codex 2026-12-04 的历史来源核验一致（发布台账 `IPCheck-release-ledger-20261204-13u2cx2w/mapping-source-20261204/REPORT.md`，位于仓库之外）。

`manifest.json` 自述为 `v1.0-macos-stitch-93screens`，共 93 屏，每屏带 `seq` / `id` / `title` 等字段与出图提示词。校验脚本只读取 `screens[].title`（按序号与映射表逐项比对）。

## 完整性

默认运行（不带参数）时，脚本先核对两份快照的 SHA-256 与上表一致；不一致就退出 1 并报出实际与期望的散列。历史资料如需更正，应另存新版本并更新来源说明，不要直接改写这两个文件。

手工核对：

```sh
shasum -a 256 docs/screen-mapping-history/stitch-screen-mapping.md docs/screen-mapping-history/manifest.json
node scripts/verify_screen_mapping.mjs
```

## 入仓前内容扫描

两份文件未发现订阅链接、token 或节点凭据。扫描命中的相关字样都是描述性文字：协议名（`vless` / `vmess` / `trojan` / `hysteria2`）、设计 token 与 `tokens.css`、API 路由 `/api/v1/subscriptions`、组件名 `import-subscription-dialog.tsx`、回环与任意地址字面量 `127.0.0.1` / `0.0.0.0`、界面文案占位符 `https://...`。唯一的完整网址是设计工具的项目链接 `https://stitch.withgoogle.com/projects/<id>`（`stitchProjectId` / `stitchProjectUrl`）。
