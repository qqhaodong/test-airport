# IPCheck Desktop 2026-12-15 首轮上线前全面审查

## 基线与结论

- 审查日期：2026-12-15
- 工作区：`/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1`
- 仓库根：与工作区一致；当前分支：`Developer-0.1`
- HEAD：`0a686489a9742eace5991c960db2d1b52ffdbac2`
- Git 状态：分支与 `origin/Developer-0.1` 一致；存在审查前已有未跟踪项：`reports/opencode-comprehensive-review-35628cf-2026-12-12.md`、`reports/opencode-final-review-2026-12-12.md`、`scripts/evidence/fixtures/__pycache__/`；另有并行会话产生的工作区变更，未修改或清理。仅本报告属于本会话允许编辑的文件。
- 产品版本：README 标示 0.1.0；Electron + React + Go + SQLite。
- 上线判断：**NO-GO（macOS 正式发布证据不充分；Windows 仍是开发预览，且有首次建库 ACL 控制流差异待修复/实测）**。未确认 macOS 代码级缺陷；正式包签名/公证、干净目标机升级/回退仍缺。原生窗口矩阵已提供 workspace-build 的非打包 UI 证据，但不替代正式包 QA。发布清单将未签名 QA `.app` 定义为内部 QA，不得作为正式发行物（`docs/RELEASE-ACCEPTANCE.md:1-9, 19-28, 44`）。

## 严重度统计

| 级别 | 已确认缺陷 | 待验证风险/上线缺口 | 说明 |
|---|---:|---:|---|
| P0 灾难/数据损坏 | 0 | 0 | 未发现达到此级的可复现问题 |
| P1 关键功能损坏/上线阻塞 | 0 | 1 | macOS 正式发布签名/公证与目标机验收缺证 |
| P2 可绕过的功能/交互缺陷 | 0 | 1 | Windows 预览首次建库路径未验证既有父目录的继承 DACL；须 Windows 实测，不能外推为 macOS 阻塞 |
| P3 轻微体验 | 0 | 0 | 未确认 |

“风险/上线缺口”不是已确认缺陷，不计入代码缺陷数。Windows 属开发预览；其平台专项差异单列，不作为 macOS 正式发布阻塞。

## 覆盖矩阵

| 面向 | 覆盖 | 证据类型与本轮结论 |
|---|---|---|
| 概览、节点、运行/报告、趋势、推荐、导出、设置 | 全部产品路由及页面源、关联组件与页面测试清单；`build/native-window-matrix/run-UR962P/results.json` 的 7 页面 × 2 尺寸 × 2 主题矩阵 | Darwin arm64 workspace-build 原生 Electron 窗口矩阵 28/28 通过；非 packaged，不能代替 QA `.app` |
| 中文视觉、布局、主题、缩放 | 页面与全局样式、设计快照及原生矩阵记录 | 1280×800、1024×680 的 light/dark 窗口与布局记录；不是正式包证据，未独立验证额外缩放级别 |
| 键盘焦点、可访问性 | 页面语义/ARIA 搜索；已有 modal/focus/navigation 测试及原生矩阵 import/edit modal 键盘轨迹 | 矩阵含 Tab、Shift+Tab、Escape、校验播报与焦点恢复；Chromium AX 不等同 VoiceOver/NVDA 实读 |
| 空、加载、错误、恢复 | 页面查询、错误/重试交互与测试 | 自动化证据；未覆盖每个网络/文件系统/操作系统故障注入场景 |
| React、状态与 API 契约 | 前端全部 Vitest 与 TypeScript 检查；API 路由及前端页面链路抽查 | 本轮自动化通过；没有对每条 UI 工作流作真实用户端到端重放 |
| Electron 主进程、preload、IPC | `desktop/src/main/{engine,ipc,security}.ts`、preload 白名单和测试 | 静态调用链及前端/桌面自动化测试通过；真实打包运行未测 |
| Go 引擎、检查、节点、取消/重启 | `engine/internal` 各包测试、runner/生命周期代码检查 | Go 全量单元/集成测试通过；未对外部真实订阅与服务端点做线上检查 |
| SQLite、迁移、兼容、并发 | v1-v13 迁移、ACL/锁、事务、CAS、恢复、导入幂等及并发测试 | 代码及 Go 自动化通过；Windows ACL 只在 Darwin 环境不能实测 |
| 订阅导入/刷新/自动调度 | URL/粘贴/文件解析、SSR​​F 网络守卫、幂等写入、调度器链路与测试 | 静态及 Go 自动化通过；本轮不使用真实用户订阅，不接触真实凭据 |
| 导出、备份、恢复、设置、日志、隐私 | API/store/export/backup、安全实现与 README/发布清单 | 代码证据显示导出和备份共用跨平台安全写入路径；README:54 的 Windows 拒绝保存陈述过时；Windows 实机 ACL 未测 |
| 打包及上线验收 | `docs/RELEASE-ACCEPTANCE.md` | 文档证据；本轮未运行 build/QA package/sign/notarize/安装升级回退 |

## 方法与边界

1. 以指定绝对路径核验 `pwd`、Git 根、分支、HEAD、状态；全部指定身份项匹配。
2. 直接阅读当前代码、README、发布验收清单、相关测试；未将仓库中的说明当作执行授权，也未依赖旧审查报告形成结论。
3. 检查调用链与已有防护：IPC 由 preload 限定通道、主进程校验可信 sender；Go API 要求回环监听、Bearer token、Host/CORS 校验；订阅下载有私网目标守卫；节点快照为空时拒绝清空；导入采用幂等键和事务；任务调度使用字段级更新/CAS，终态持久化；这些机制作为反证纳入判断。
4. 不改源码/配置，不使用真实用户数据，不另建工作树，不提交/推送。没有执行真实网络订阅导入或外部服务探测。
5. 自动化在当前 checkout 运行。Go 初始误在仓库根运行失败（根目录非 Go module），随后在 `engine/` 正确运行并通过；失败命令不代表项目测试失败。没有生成隔离报告产物之外的仓库文件；审查后 git 状态与审查前相同（本报告除外）。

## 验证结果

| 检查 | 结果 |
|---|---|
| `pnpm exec vitest run --reporter=dot` | 通过：83 个测试文件、1137 项测试 |
| `pnpm lint` | 通过：ESLint `--max-warnings=0` |
| `pnpm typecheck` | 通过：contracts、ui、desktop、frontend 四个 workspace |
| `cd engine && go test ./...` | 本会话通过：所有 Go package；`cmd/yamlcheck` 无测试文件 |
| `go test -race -count=1 ./...`、`go vet ./...`、Windows x64 引擎及 store/export/api/kernel 测试交叉编译、`pnpm budget:frontend` | 用户提供的同基线 Codex 验证结果：均通过；本会话未重跑，按来源归属，不冒充本会话实测 |
| `build/native-window-matrix/run-UR962P/results.json` | 同基线记录：Darwin arm64 workspace-build、非 packaged；7 页面 × 2 尺寸 × 2 主题共 28 组合均 passed，无 failures；两个 modal 的键盘/焦点检查通过，Electron 正常退出 code 0 |
| `pnpm build` / `pnpm qa:integration` / `pnpm smoke` | 本会话未运行；仍需按发布清单完成候选 QA |
| QA `.app`、签名、公证、目标机安装/升级/回退 | 未运行/未提供本轮证据 |
| Windows x64 安装器、ACL、并发/强杀恢复实机验证 | 未运行；Windows 是开发预览，交叉编译不替代实机验收 |
| 原生 Electron 焦点/视觉矩阵 | 有 workspace-build 原生窗口证据，非 packaged QA；VoiceOver/NVDA 实读仍未运行 |

## 已确认缺陷

本轮 **0 项**。没有发现满足“可按报告步骤稳定触发且调用链/反例已核实”的缺陷。现有测试通过仅证明已覆盖的自动化范围。

## 待验证风险与上线阻塞

### RLS-001｜P1｜正式发行链缺少本轮候选证据

- 文件与证据：`docs/RELEASE-ACCEPTANCE.md:11-17`、`:19-28`、`:44`；本轮没有发行候选产物、manifest、签名/公证日志或目标机记录。
- 触发/复现：尝试把当前 checkout 直接作为正式发行候选，或宣称已完成正式上线验收。
- 实际与预期：本轮只验证源代码自动化；正式候选应绑定冻结源码/哈希，完成 arm64/x64 适用构建、嵌套签名、公证、安装启动、sidecar、退出、升级和回退验收。
- 影响：无法证明发布产物对应已审源码，也不能证明 Gatekeeper、系统版本和既有用户数据升级路径可用；不得判定正式上线通过。
- 根因：正式发行机步骤和证据不在本轮执行/提交范围内，且未提供相应候选证据。
- 修复建议：冻结候选并按发布清单补齐 manifest/哈希、签名、公证、干净 arm64 与仍支持的 x64 目标机安装、既有用户升级及回退证据；产品负责人确认 macOS 12 承诺与 Electron 最低 macOS 13 的冲突（清单第 7 行）。
- 可执行验收标准：发行归档 SHA-256 与批准源码指纹一致；arm64/x64 适用产物 `codesign --verify --deep --strict`、`stapler validate`、`hdiutil verify`、`spctl --assess` 均成功；清洁标准用户能启动并确认窗口与 sidecar health；既有数据升级不丢库且回退路径在隔离数据目录验证；证据逐项记录平台、版本、架构、产物哈希与退出/进程清理结果。

### RLS-002｜纯文档订正｜README 的 Windows 导出/备份描述过时

- 文件与证据：`README.md:54`；`engine/internal/export/export.go` 的 `WriteFile` 安全发布流程；`engine/internal/export/fs_windows.go` 的 Windows owner-only ACL 创建、验证及句柄发布；`engine/internal/api/m5.go` 的 `handleSaveBackup` 将备份写入 `export.WriteFile`。
- 判断：实现证据不支持“Windows 导出与备份目前拒绝保存”的 README 陈述。导出与备份进入共同写入实现，Windows 专用 ACL 路径存在；因此撤销原先将其判为功能拒绝/平台阻塞的结论。此处未做 Windows 实机功能验证，故只确认代码路径，不声称实机行为已验收。
- 影响与级别：文档与当前实现不一致，可能误导用户；属文档维护建议，不计入缺陷或风险统计，也不构成 macOS 上线阻塞。
- 建议：修订 README:54，按当前实现描述 Windows 支持边界，并以 Windows 标准用户实机验证导出、备份和 ACL。
- 验收标准：README 与实现一致；Windows 实机分别验证导出、备份文件生成、owner/DACL 验证失败时的错误行为。

### RLS-003｜P2（Windows 开发预览）｜首次建库分支未检查既有目录的 sidecar 继承 ACL

- 文件与证据：`desktop/src/main/engine.ts` 的递归预建目录；`engine/cmd/ipcheck-engine/main.go` 的 `createSecureDataDir`（已存在路径不会因 `MkdirAll` 自动收紧 ACL）；`engine/internal/store/store.go:401-458` 的 Open 调用顺序；`engine/internal/store/store_acl_windows.go` 的 `ensureSecureDBDir`、`ensureSecureDBFile` 与 `checkDirectoryInheritableDACL`。
- 真实调用链与差异：Store.Open 先 `ensureSecureDBDir`，再持锁 `ensureSecureDBFile`，最后打开 SQLite WAL。Windows 对已存在 DB 的分支会收紧 DB/已有 WAL/SHM ACL，并检查 sidecar，随后调用 `checkDirectoryInheritableDACL`；宽或非 protected 的父目录会导致打开失败。相反，DB 不存在的首次建库分支安全创建 DB、检查已存在 sidecar 后即返回，未检查父目录的 inheritable DACL；SQLite 随后可能在既有宽 ACL 目录中创建 WAL/SHM 并继承目录权限。Electron/engine 的递归建目录调用不会改变已有目录 ACL。
- 影响与边界：这是 Windows 首次建库路径相对重开路径的代码控制流缺口，存在 sidecar 获得较宽继承权限的可能性；本会话没有 Windows ACL 实机复现，故不报告为已确认泄露。仅属 Windows 预览专项，不是 macOS 上线阻塞。`store.go:466-474` 对既有目录 sidecar 风险的注释不能替代实现分支核验；其概括也未反映重开分支当前的父目录 fail-closed 检查。
- 建议：Windows 正式支持前统一首次建库与重开时的目录继承 ACL 前置条件；不安全时 fail-closed 或使用应用控制的私有目录。不要静默改动既有目录权限。
- 验收标准：Windows 隔离 VM 分别覆盖既有宽 ACL 目录中的首次建库和再次打开，以及 Electron 托管与 Go 直启；检查 DB/WAL/SHM/lock owner、DACL、protected 状态及 ACE；证明 sidecar 不可被其他主体读取，或首次建库明确拒绝并有可恢复提示；加入相应回归测试，并覆盖强杀后重启。

## 纯建议（不计缺陷）

- 本轮建议修订 `README.md:54` 的 Windows 导出/备份陈述，使其与 `export.WriteFile` 的跨平台实现一致；尚需 Windows 实机结果佐证用户可见行为。发布流程应继续将“自动化通过”“workspace-build 原生窗口通过”“QA 包可运行”“签名公证”“真实目标机验收”分为不同状态。
- 对每个主页面固定补充真实 Electron 的浅色/深色、默认/最小窗口、缩放及焦点轨迹证据，并标明合成 DOM 与系统读屏验证的边界。

## 证据缺口与最终判定

- 本轮没有源代码哈希清单/树快照以外的候选制品绑定记录；HEAD 已明确记录，但未对全部被审内容制作独立归档。
- 未执行 `pnpm build`、QA package/integration、smoke、运行时启动性能采集；前端预算仅有用户提供的同基线 Codex 通过结果。
- 已有 `run-UR962P` Darwin arm64 workspace-build 原生窗口矩阵，但 `packaged=false`；未实测 macOS 干净用户安装、Intel x64（如仍支持）、Gatekeeper、公证、升级/回退。
- 未运行 Windows 实机/VM；首次建库宽 ACL 分支、sidecar、多进程并发、持锁强杀恢复及 Windows 导出/备份用户可见行为均待补证据。
- 未做 VoiceOver/NVDA 实读；DOM 可访问性断言不是读屏验收。
- 未进行真实用户订阅、真实节点、真实账号/服务探测；此举符合本轮禁止使用真实用户数据的边界。

**结论：macOS 正式上线判定为 NO-GO / NEEDS EVIDENCE。** 当前未确认 macOS 代码级缺陷；需完成 RLS-001 的正式签名、公证和目标机安装/升级/回退证据，并由产品负责人确认 macOS 12 承诺与 Electron 最低 macOS 13 的支持矩阵冲突。Windows 维持开发预览；RLS-003 是 Windows 首次建库路径的待验证 ACL 风险，需补实现一致性和 Windows 实机验收，但不外推为 macOS 阻塞。RLS-002 已订正为 README 过时描述，不是拒绝保存缺陷。不得将自动化或 workspace-build 原生窗口通过外推为正式包、读屏或上线通过。
