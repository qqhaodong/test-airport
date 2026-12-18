# IPCheck · 节点体检台

**中文** | [English](#english)

IPCheck（仓库名 `test-airport`）是一款本机运行的代理节点检测桌面应用。导入自己的订阅后，可以批量检查节点的 AI 服务可用性、流媒体地区可用性、出口 IP、网络延迟与 IP 纯净度，并把通过门槛的节点整理成可供代理客户端使用的配置。

当前代码版本为 **0.1.0**，支持 **macOS 13 及以上**，采用 Electron + React + Go + SQLite。检查使用独立的 mihomo 测试实例，不接管用户现有代理客户端，也不修改系统代理。

## 产品价值

- **把“感觉能用”变成可复核的结果**：同时呈现 AI、流媒体、延迟、出口 IP 和 IP 纯净度证据，不用逐个客户端手工试节点。
- **减少配置返工**：从筛选、评分到导出、本机订阅分发，形成一条可重复的节点整理流程。
- **本地优先，权限说明清楚**：订阅、节点、任务和设置保存在本机；日志和报告不输出订阅令牌或节点密码。
- **不把未知伪装成正常**：探测失败、证据不足或内核不可用时如实显示失败/未知，不用默认“成功”覆盖问题。
- **适合长期维护订阅**：支持刷新、定时任务、历史报告、趋势对比、备份恢复和可回看的检查记录。

## 功能

### 订阅与节点

- 通过订阅链接、本地文件或粘贴内容导入。
- 解析明文链接列表、Base64 订阅及 Clash / mihomo YAML（`proxies` 段）；支持 Shadowsocks、VMess、VLESS、Trojan、Hysteria2 常见配置。
- 协议或字段不受支持时给出行号/诊断，不因单条异常丢弃整份订阅。
- 刷新订阅、启用或停用、编辑和删除；支持自动更新频率、导入账目和解析问题查看。
- 按名称搜索，按协议、订阅、地区或 AI 可用状态筛选；按延迟、纯净分或速度排序。

### 检查、报告与趋势

- 选择手动节点、全部节点、订阅或地区作为检查范围。
- 检查 ChatGPT、Claude、Gemini，Netflix 与 YouTube Premium，并测量 Google 延迟和出口 IP。
- 可分别选择 AI、流媒体、纯净度和下载测速；测速支持 10 / 25 / 50 MB 测试量。
- 支持增量检查、全量刷新和离线缓存重算；任务提供实时进度、排队位置、取消操作和逐节点结果。
- 实时进度通过 SSE 推送，断线后按 `Last-Event-ID` 续传；终态结果未落库时明确标记“持久化待确认”，可重试补写。
- 保存检查历史和单次报告，查看范围、探测结果、证据、耗时和失败原因；趋势页按 7 / 14 / 30 天对比延迟、纯净分、速度和可用性。

### 推荐、导出与分发

- 根据 AI 可用数、延迟、纯净分和速度门槛筛选节点，并显示未入选原因。
- 展示 AI、延迟、纯净度、速度四项评分拆解；门槛和权重可在设置中调整。
- 将选择节点导出为精简配置、仅代理节点或完整配置；导出前预览并校验结构，保留导出历史。
- 真实凭据的查看和重新生成需要明确确认；占位凭据可直接查看，避免无意暴露密码/UUID。
- 可启动本机订阅分发服务供客户端拉取配置，查看拉取记录；局域网访问和真实凭据分发需要单独开启或确认。

### 设置与桌面操作

- 管理定时检查和订阅更新规则，设置检查范围、检查项和执行频率。
- 配置 mihomo 路径、测试端口、并发数、超时、检查端点、IP 画像缓存周期和评分规则。
- 支持数据备份、恢复、缓存清理、首次使用引导、浅色/深色/跟随系统外观。
- 菜单栏/托盘显示引擎和任务状态，可打开应用、新建检查、查看最近报告或偏好设置；退出时可取消检查或保留在托盘。

## 结果与隐私边界

- 检查结果表示节点对配置的探测端点所呈现的网络响应，不代表用户账号一定登录、拥有会员，或服务方未来仍允许访问。
- IP 纯净度基于机房 ASN、代理/VPN、DNSBL、Tor 出口、滥用记录和注册国一致性等可用证据；数据源缺失、查询失败或证据不足时显示未测量/未知，不把未知当成未命中。
- 订阅格式和协议参数有支持范围；不完整或不支持的执行参数会提示刷新或重新导入，不能保证任意 Clash 配置都可执行。
- 检查使用独立测试实例，不修改用户现有代理客户端配置。
- 订阅、节点、任务和设置保存在本机；应用不做账号同步或产品埋点。导入/更新订阅和执行检查时，会按功能访问相应订阅源及探测端点。
- 日志和报告不输出订阅令牌或节点密码；订阅 URL 的敏感参数会脱敏。导出默认使用占位凭据，写入或分发真实凭据需明确确认；备份不包含凭据或导出配置正文。

## 环境与开发

环境要求：macOS 13 或更高版本、Node.js 22 或更高版本、pnpm 9、Go 1.24。

macOS 图标资源由 `desktop/assets/icon.svg` 自动生成；生成 `.icns` 需要系统自带的 `sips` 和 `iconutil`。

```bash
pnpm install
pnpm dev
```

运行测试：

```bash
pnpm test
```

`pnpm test` 会运行前端/桌面端测试和 Go 引擎测试。macOS 打包和本地 QA 验收命令见 [`docs/RELEASE-ACCEPTANCE.md`](docs/RELEASE-ACCEPTANCE.md)，Clash（mihomo）归档和打包约定见 [`clash-kernel/`](clash-kernel/README.md)。

### Windows 预览

Windows x64 可进行开发启动和构建，使用仓库现有 PNG 图标，首次检查时下载并校验 Windows 版 mihomo。Windows 支持仍在适配：导出和备份已有 ACL 权限保护，数据库及临时配置文件通过安全目录创建；进程树清理及部分测试仍依赖 Unix/macOS 行为。请勿将 Windows 构建视为完整发布版。

## 发布状态

当前 `main` 是上线前 QA 候选源码。已发布的中文 Release 产物如标注为 **macOS arm64 · unsigned · QA**，表示它是未使用 Apple Developer ID 签名、未公证的本地 QA DMG，仅用于内部测试/手动放行安装，不代表 Gatekeeper 正常分发、Apple 公证或 Intel Mac/Windows 正式验收通过。正式分发前仍需完成签名、公证、目标平台实机验收和独立审核。

---

## English

IPCheck (repository name: `test-airport`) is a local-first macOS desktop application for verifying proxy subscription nodes. After importing a subscription, it batch-checks AI service availability, streaming-region availability, exit IP, network latency, and IP purity, then turns eligible nodes into configuration suitable for a proxy client.

Version **0.1.0** supports **macOS 13 and later** and is built with Electron, React, Go, and SQLite. Checks run in an isolated mihomo test instance; the app does not replace the user's proxy client or change system proxy settings.

## Value

- **Turn guesswork into inspectable evidence:** review AI, streaming, latency, exit-IP, and purity results together instead of manually trying nodes one by one.
- **Reduce configuration rework:** keep discovery, scoring, export, and local subscription distribution in one repeatable workflow.
- **Local-first privacy:** subscriptions, nodes, runs, and settings stay on the machine; logs and reports do not print subscription tokens or node passwords.
- **Do not disguise uncertainty as success:** failed probes, missing evidence, or an unavailable kernel are reported as failed/unknown rather than defaulting to a false “OK”.
- **Support long-lived subscriptions:** refresh, scheduling, run history, trend comparison, backup/restore, and reviewable reports are built in.

## Features

### Subscriptions and nodes

- Import from subscription URLs, local files, or pasted content.
- Parse plain link lists, Base64 subscriptions, and Clash/mihomo YAML `proxies` sections; supports common Shadowsocks, VMess, VLESS, Trojan, and Hysteria2 configurations.
- Unsupported fields/protocols produce diagnostics with source context instead of discarding the whole subscription.
- Refresh, enable/disable, edit, and delete subscriptions; configure automatic refresh and inspect import accounting and parse issues.
- Search by name; filter by protocol, subscription, region, or AI availability; sort by latency, purity score, or speed.

### Checks, reports, and trends

- Check manually selected nodes, all nodes, a subscription, or a region.
- Test ChatGPT, Claude, Gemini, Netflix, and YouTube Premium; measure Google latency and exit IP.
- Choose AI, streaming, purity, and speed checks independently; speed tests support 10/25/50 MB payloads.
- Incremental checks, full refresh, and offline cache recalculation; jobs expose live progress, queue position, cancellation, and per-node results.
- Live progress uses SSE with `Last-Event-ID` resume. If a terminal result cannot be persisted, the UI marks it as persistence-pending and offers retry.
- Store run history and single-run reports with scope, evidence, duration, and failure reasons. Trends compare latency, purity, speed, and availability over 7/14/30 days.

### Recommendations, export, and distribution

- Filter nodes by AI availability, latency, purity, and speed thresholds, with reasons for excluded nodes.
- Show AI, latency, purity, and speed score breakdowns; thresholds and weights are configurable.
- Export minimal, proxy-only, or full configurations with preview and structural validation; keep export history.
- Real-credential view/regeneration requires explicit confirmation; placeholder exports can be viewed directly, reducing accidental password/UUID exposure.
- Start a local subscription-distribution service and inspect pulls; LAN access and real-credential distribution require explicit opt-in/confirmation.

### Settings and desktop

- Manage scheduled checks and subscription refresh rules, including scope, checks, and cadence.
- Configure the mihomo path, test/listen ports, concurrency, timeouts, endpoints, IP-profile cache lifetime, and scoring.
- Back up/restore data, clear caches, use the first-run guide, and choose light/dark/system appearance.
- The menu bar/tray exposes engine and job status, recent reports, preferences, and quit behavior; quitting can cancel or preserve a running job in the tray.

## Boundaries and privacy

- Results describe responses from configured probe endpoints; they do not prove account login, membership, or future service availability.
- Purity uses available evidence such as hosting ASN, proxy/VPN signals, DNSBL, Tor exit data, abuse records, and registration-country consistency. Missing or failed evidence is shown as unmeasured/unknown, not as a negative result.
- Subscription formats and protocol parameters have a supported subset; unsupported runtime parameters require refresh/re-import and arbitrary Clash configurations are not guaranteed.
- Checks use an isolated test instance and do not modify the user's existing proxy-client configuration.
- Subscriptions, nodes, runs, and settings are stored locally; the app has no account sync or product analytics. It contacts subscription sources and probe endpoints only for the requested feature.
- Logs and reports redact subscription tokens and node passwords. Real credentials require explicit confirmation for export/distribution; backups exclude credential/export content.

## Development

Requirements: macOS 13+, Node.js 22+, pnpm 9, and Go 1.24.

```bash
pnpm install
pnpm dev
pnpm test
```

See [`docs/RELEASE-ACCEPTANCE.md`](docs/RELEASE-ACCEPTANCE.md) for macOS QA/release evidence and [`clash-kernel/`](clash-kernel/README.md) for the mihomo archive/packaging contract.

### Windows preview

Windows x64 supports development startup and builds using the repository's existing PNG icon and a downloaded/verified Windows mihomo binary on first use. Windows remains a preview: export/backup ACL protections and secure data directories exist, but process-tree cleanup and some tests still depend on Unix/macOS behavior. Do not treat Windows artifacts as a complete release.

## Release status

The `main` branch contains the current pre-release QA candidate. A Release asset marked **macOS arm64 · unsigned · QA** is an unsigned, non-notarized local QA DMG for internal testing or manual Gatekeeper override only. It is not evidence of an Apple-notarized distribution, Intel Mac support, Windows production support, or a production release approval. Signing, notarization, target-platform acceptance, and independent review remain required before public distribution.
