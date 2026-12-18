<!--
Code Review Report
审验日期 2026-12-02
审验对象 D:/test-airport/Developer-0.1 首批快照及取证期间的后续快照
裁决 问题 02、08 均未通过
-->

# IPCheck 首批修复独立复验 · 02、08

| 首轮编号 | 裁决 | 复验结果 |
| --- | --- | --- |
| **02 · P0 · Windows 导出、下载与备份** | **未通过** | Windows 常规保存恢复，三个接口都实测返回 `201`。权限核验存在假阳性，依赖继承的旧文件可能变得不可读，历史写入失败会留下含凭据的成品。普通账户实机对照、POSIX 运行时与 Windows 桌面闭环未验证。 |
| **08 · P1 · 导出顺序回归** | **未通过** | 首批快照复跑 40 轮，16 轮在三种模板的预览断言同时失败。取证期间更新的用例另测 **40/40 通过**。固定时间夹具验证了目录 API 与导出顺序，但现有回归仍未固定等时和非等时分支，界面分组顺序仍有契约差距。 |

**范围与环境**　Windows 11 x64（10.0.22631），Go `1.24.13 windows/amd64`，NTFS，审验进程使用管理员令牌。Go 用例在独立副本执行，使用临时 SQLite、合成节点和凭据、进程内 HTTP 请求。取证期间工作区的 `engine/internal/api/m4_yaml_test.go` 发生变化，两个副本在其余 14 个重点文件上的 SHA-256 一致。下面的结果标明所属快照。本会话的工作区写入仅此报告。[首轮报告](opencode-review-2026-12-02.md)

## 02 · Windows 常规保存通过，权限与失败边界未通过

| 项目 | 结论 | 证据与风险 |
| --- | --- | --- |
| 正常落盘与普通主体隔离 | **通过（本机 NTFS 和模拟主体）** | 原先的权限位误拦截不再出现。生成、仅下载、备份的文件及目录均实测为受保护 DACL，只有当前进程用户 SID 的显式允许 ACE（`0x1f01ff`），文件可读。独立调用 Windows `AuthzAccessCheck`，用无组的无关合成 SID 检查真实描述符，读文件数据、列目录及 `WRITE_DAC` 均得 `5 / ACCESS_DENIED`，允许该 SID 的对照描述符得 `0`。实际对象所有者为 `Administrators`，其 SID 的 `WRITE_DAC` 得 `0`。账户隔离口径应说明特权主体边界。证据 `fs_windows.go:23–54`。 |
| DACL/ACE 核验与 `owner-only` | **未通过（实测）** | `VerifyModes` 拒绝 Everyone、额外 Network Service SID、实际 DENY ACE、明确取消保护的 DACL 和 NULL DACL。受保护的**零 ACE DACL**、**仅 SYSTEM、无当前用户 ACE**、以及**当前用户仅有 `READ_CONTROL`** 均返回两项 `owner-only`，而 `os.ReadFile` 均被拒绝。加入 SYSTEM 与 Administrators 的读取 ACE 也通过，Authz 对这两类 SID 的数据读取均得 `0`。实现只筛类型和 SID，未要求当前用户有效数据权限，也未校验 ACE 标志、掩码或所有者。现有非 ALLOW 测试 `t.Skip`，独立夹具已验证普通 DENY。文件上的 `INHERIT_ONLY` 夹具经 NTFS 读回成零 ACE，`INHERITED_ACE` 夹具读回标志为 `0`，因此受保护对象上实际保留这两种标志的情形仍未验证。证据 `fs.go:24–31`、`fs_windows.go:67–146`、`fs_windows_test.go:74–118,147–174,232–239`。 |
| 写前权限、重新打开与重解析点 | **正常调用顺序可确认，文件身份未通过** | 源码先收紧和核验目录，创建空临时文件，关闭句柄后按路径设置和核验文件 ACL，再以 `O_TRUNC` 按路径重开、写入及改名。安全设置实际调用 `SetNamedSecurityInfo`。核验与写入未绑定同一文件对象，路径可变时存在检查与使用之间的窗口，发布前也未绑定最终对象身份。临时 NTFS junction 的原生标志确认为重解析点，Go `Lstat` 显示 `ModeIrregular` 且无 `ModeSymlink`，通过 junction 父路径调用 `VerifyModes` 仍成功。该夹具仅验证路径属性与只读核验，写入期间的替换和具体影响未实测。现有 `TestWindowsACLWriteBeforeSecure` 只检查最终文件。证据 `export.go:632–693`、`fs_windows.go:45–51,157–173`、`fs_windows_test.go:122–145`。 |
| 失败清理与成功状态 | **部分通过，整体未通过** | 输出目录无法取得 `WRITE_DAC` 时，`WriteFile` 返回拒绝访问且目录保持空。常规改名冲突返回错误，冲突项仍在且无 `.export-*`。以同名普通文件阻挡目标目录时，生成、下载返回 `500 WRITE_FAILED`，备份返回 `500 BACKUP_WRITE_FAILED`，阻挡文件保持原样且导出历史不新增。用临时库触发器让历史插入失败，生成返回 `500 STORE_ERROR`，历史不增加，但最终 YAML 留在磁盘且包含合成凭据。源码另显示，仅下载的落盘后核验失败会返回 `500`，该分支无清理。生成及备份在改名后直接继续或回应，无等价最终核验。临时文件删除错误被丢弃，写入、同步、关闭及清理失败尚无逐点故障实证。证据 `export.go:655–693`、`m4.go:317–347,381–398`、`m5.go:851–865`。 |
| API、桌面契约与凭据 | **常规接口通过，契约未通过** | 生成和仅下载在明确要求真实模式时，未确认均为 `400 CONFIRM_REQUIRED`，确认后均为 `201` 且文件含匹配的合成凭据。默认生成占位。历史从 6 条变 7 条，只有成功生成新增记录。备份 `201` 的字节数与文件一致，合成节点凭据及仓库备份夹具的订阅令牌均未写入。仅下载的正常 ACL 和两个 `owner-only` 标签一致，生成与备份无权限字段。共享 TypeScript 响应类型仍限定 `0600/0700`，生成提示也固定 `0600`。另复证首轮 **05** 的边界，明确选择真实模式但未确认的预览 `200` 含合成凭据，确认写入的 API 正文及该历史详情也含凭据，与界面「只写进该文件」的承诺不符。确认保存的既有测试允许两个哨兵任一匹配且主要检查响应正文，权限仍依赖生产核验器。证据 `m4.go:256–284,300–347,365–398,438–464`、`m4_test.go:906–977`、`m5_test.go:447–524`、`packages/contracts/src/index.ts:839–857`、`frontend/src/pages/ExportPage.tsx:132–135,284–343`。 |
| POSIX 权限与其他运行环境 | **静态保留，运行未验证** | `!windows` 仍执行 `chmod` 并按 `Stat` 核验文件 `0600`、目录 `0700`，随后返回对应平台标签。公共写入流程存在上述按路径检查窗口。Linux amd64、macOS amd64/arm64 的导出测试二进制交叉编译均退出 `0`。Windows 代码在进程 SID 查询报错时返回错误，未注入该系统调用故障。未用第二个真实登录账户验证读、列目录和删除，也未验证非提升令牌、其他 Windows 文件系统或正式安装环境。本机没有可用的 POSIX 运行环境。证据 `fs_posix.go:1–50`、`fs_windows.go:13–28,92–96`、`export.go:632–693`。 |

**复现**　按文末命令运行 `independent`。探针在临时 NTFS 文件上读回原生 DACL 并分别设置权限夹具，记录核验标签与实际读取结果。随后在临时数据库建合成节点，调用生成、下载、备份、预览和历史接口，并对历史插入及输出目录注入独立失败。路径风险可对照 `FILESYSTEM junction` 记录与 `WriteFile` 的 `Close`、路径核验、重新打开及改名的行号。

**既有目录的兼容性未通过（实测）**　临时目录中的旧文件原来继承一条允许当前用户的 ACE，且可读。在同目录成功写出新的文件后，旧文件的 DACL 变成零 ACE，读取返回拒绝访问。恢复该夹具的权限后，读回正文相同。风险是新保存让依赖继承的旧产物无法再打开。仓库的既有目录用例先建空目录，第二次写入时已有产物已是受保护 DACL，未覆盖升级情形。证据 `engine/internal/export/fs_windows.go:30`、`:45`、`engine/internal/export/export.go:643`、`engine/internal/export/export_test.go:367` 和 `windows-independent.log` 的 `FILESYSTEM existing_child`。

同一分钟内，生成和仅下载的实测落盘文件名相同，连续成功写入使用同一个路径。该现象对应首轮 **09**，本轮的历史逐字对照在每次生成后立即读取，并未把不同记录的文件当作各自独立的产物。证据 `export.go:617–619,690–693`、`m4.go:317–318,381–382`。

**关闭标准**

1. 明确允许主体及特权例外。受保护 DACL、预期所有者、当前用户的有效数据读写以及目录的必要访问都符合策略才出成功标签。用 NULL、零 ACE、缺当前用户、过小掩码、DENY、继承与仅继承 ACE、额外主体及权限获取失败作为反例。以两个隔离账户实查 Windows 10/11 上的普通用户读、写、列目录与删除，记录预期允许和拒绝结果。向已有目录写入新产物后的旧文件仍须可读，且权限符合迁移策略。
2. 在首字节写入前验证实际写入对象，直至发布保持文件与目录身份一致。受限测试验证目标及祖先路径中的链接、junction 和其他不支持的重解析点，覆盖核验至写入、写入至发布之间的路径变化。异常时不得向替代目标写入、覆盖原成品、发布半成品、遗留含凭据的临时文件或返回 `201`。对写入、同步、改名、最终核验及历史入库失败逐项强制触发并核对文件和历史状态。清理失败要有可验证处理与准确反馈。
3. 用合成数据完成 Windows 桌面三条保存路径及 macOS 实机回归。核对 HTTP 状态、响应字段、权限文案和实际文件 ACL 或 `stat` 的 `0600/0700`。验证取消或未确认无落盘，确认后写入精确对应的哨兵，仅下载始终不加历史，备份不含凭据及导出正文。预览、复制和历史的凭据可见性按同一确认契约验收。

## 08 · 后续用例复跑通过，排序契约仍未验收

- **产品契约**　关闭综合分排序后，`proxies` 沿用节点管理顺序。产品 UC-09 进一步要求与按订阅分组的已选列表逐项对齐。当前后端在关闭排序时按节点目录 API 的扁平规则排序，比较真实 `created_at`、名称、`rowid`。节点页把列表按订阅聚合，导出已选区从草稿 `nodeIds` 顺序分组。跨订阅时间交错时，两个界面列表和扁平 YAML 可能不同。固定等时夹具中，端口 `8813 8811 8814 8815 8812 8816` 是实测 API/YAML 顺序，按节点页分组逻辑展开会得到 `8813 8811 8812 8814 8815 8816`。后者为源码推断，桌面逐项对照未验证。证据 `PM_V0.1/01-需求分析/需求文档/PRD-IPCheck Desktop.md:783`、`PM_V0.1/deliverables/product-strategy/prd-ipcheck-desktop-2026-11-01.md:2143–2153`、`m4.go:514–533`、`store.go:1055–1065`、`store/m4.go:412–422`、`NodesPage.tsx:195–238`、`ExportPage.tsx:232–247`。
- **首批快照复现回归失败**　专项用例用按端口构造的请求，写入时逐行用 `time.Now()`。测试注释称时间递增，却将一次观察的排序设为常量。40 轮中通过 24 轮，失败 16 轮，三个子模板各 24 通过、16 失败。48 条失败都发生在首批副本 `snapshot/internal/api/m4_yaml_test.go:94` 的预览名称比较，出现至少五种 `got`，这些轮次未走到组引用、落盘和历史断言。证据为首批副本同文件第 28、58、93 行，以及 `engine/internal/store/store.go:466`、`:809`。
- **后续快照复跑通过，仍缺确定性覆盖**　更新后的用例用 `ListNodes` 的次序作预期，符合后端目录对照的目的，40 轮及 120 个子用例全通过。夹具仍未固定创建时间，只覆盖单订阅，未用端口或 ID 区分两个同名节点的次序。名称预期复制了生产的续号逻辑，共同错误可能被掩盖。既有 store 用例另有等时名称、亚毫秒及分页证据。证据 `engine/internal/api/m4_yaml_test.go:17`、`:54`、`:65`、`:86`、`:140`，`engine/internal/store/store_test.go:241`、`:280`、`:318`、`:351`。
- **独立固定夹具通过（后端）**　用两个合成订阅、反向请求 ID 和六个固定端口，分别固定同一时间与纳秒级不同时刻。等时得到 `8813 8811 8814 8815 8812 8816`，其中 `8814` 和 `8815` 同名，依写入顺序稳定排列。不同时得到 `8811 8812 8813 8814 8815 8816`，优先按时间。六组组合均核对节点 API、解析后的 YAML 名称和端口、组引用、落盘及历史逐字回读。历史使用保存的实际节点 ID 顺序，从当前数据重建。节点后续改名、删除等导致的内容漂移属首轮 **09**，本轮固定快照结果无法覆盖。证据 `m4.go:323–334,438–458,537–572`、`export.go:304–326`。

**复现**　按文末命令运行 `repeat` 检查首批快照，`repeat-current` 检查后续快照。运行 `independent` 对照两个固定时间分支及 `minimal`、`full`、`proxies`。界面验收可用跨订阅交错时间的同一夹具，关闭综合分排序并逐项比较节点管理、已选列表、预览和保存后的 YAML。

**关闭标准**　明确定义跨订阅按展开分组还是扁平目录排序，使实际界面与 YAML 一致。用固定时间分别覆盖同刻异名、同刻同名、不同时刻（含逆插入顺序和亚毫秒）、跨订阅及乱序请求。三模板均比较节点身份及顺序、字符串类型、去重后的实际名称、组引用、预览、落盘和历史。用独立的固定预期校验去重与同刻兜底，确保排序若改成传入顺序或丢掉同刻兜底时稳定报错。按本轮复跑规模验证至少 40 轮无失败。

## 执行结果与证据

以下命令入口在独立临时目录。脚本使用 Go `-mod=readonly`，模块代理关闭，测试缓存及临时文件指向该目录。首批副本为 `snapshot/`，后续副本为 `snapshot-followup/`，独立探针在 `snapshot/auditprobe/`。

```powershell
$evidence = Join-Path $env:LOCALAPPDATA 'Temp\opencode\batch1-recheck-2026-12-02'
& (Join-Path $evidence 'run-evidence.ps1') targeted
& (Join-Path $evidence 'run-evidence.ps1') repeat
& (Join-Path $evidence 'run-evidence.ps1') repeat-current
& (Join-Path $evidence 'run-evidence.ps1') independent
& (Join-Path $evidence 'run-evidence.ps1') cross-compile
```

| 执行项 | 确切结果 | 证据文件（相对临时目录） |
| --- | --- | --- |
| `go test -mod=readonly -json -count=1 -run <定向表达式> ./internal/export ./internal/api ./internal/store ./internal/backup` | **退出 0**。四包通过，顶层用例合计 **23 通过、0 失败、1 跳过**。其中 `export` 7 通过 1 跳过，`api` 10 通过，`store` 5 通过，`backup` 1 通过。三种 YAML 子模板及两个分页子用例均通过本次单跑。 | `windows-targeted-utf8.jsonl` |
| 同一条 `go test -mod=readonly -json -count=40 -run '^TestExportSpecialCharacterNamesStayValidYAML$' ./internal/api`，首批与后续副本分别运行 | **首批退出 1**，顶层 **24 通过、16 失败**，子用例 **72 通过、48 失败**，均失败于预览顺序断言。**后续退出 0**，顶层 **40 通过、0 失败**，子用例 **120 通过、0 失败**。 | `windows-yaml-repeat.jsonl`、`windows-yaml-repeat-current.jsonl` |
| `go run -mod=readonly ./auditprobe` | **退出 0**。探针完成并记录预期的正向行为及反例，包括 ACL 假阳性、继承 ACE 被移除、路径属性、三个保存接口、历史写失败和六组固定排序。 | `windows-independent.log` |
| 三个目标的 `go test -mod=readonly -c -o <临时文件> ./internal/export` | **各退出 0**。`linux/amd64`、`darwin/amd64`、`darwin/arm64` 仅编译。 | `posix-cross-compile.log` |
| 15 个重点文件 SHA-256 比对 | 初次比对工作区与首批副本 **15 一致**。取证期间 `m4_yaml_test.go` 变化，SHA-256 从 `925A7D0F…` 变为 `0B18F8AE…`，其余 **14 一致**。 | `snapshot-sha256.csv`、`snapshot-followup-sha256.csv` |
