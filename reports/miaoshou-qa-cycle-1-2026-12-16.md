# IPCheck QA Cycle 1：当前 WIP 项目级测试

日期：2026-12-16  
执行角色：独立测试工程师（只读）  
结论：**未发现新的已确认 P0–P3 BUG；候选代码可继续验证，但正式发行门禁未关闭。**

## 1. 快照与工作树范围

| 项目 | 结果 |
|---|---|
| 工作区 | `/Users/quhao/Documents/Github/qqhaodong-test-airport/Developer-0.1` |
| HEAD | `419b9e9e22853d1b95117324bdb0984d0b9610c9`（与用户提供 `419b9e9` 一致） |
| HEAD tree | `6cc2a92be798474097c3ed53350ee3d12b6619eb` |
| qa-source-v1 | `5d2f2c461b0034bd063334ffd7699ae851ccad02c99f4d04cbeaba90cee4866c`；548 文件，missing=0，与用户提供快照一致 |
| WIP | 存在既有未提交修改；审查中未改动源码、Git、既有报告或版本控制的构建产物 |
| 新增文件 | 仅本报告；可执行冒烟产物位于隔离目录 `build/qa-cycle-1/` |

曾从错误 cwd 尝试 Go/Vitest 命令，前者提示找不到 Go module，后者找不到测试/样式文件。纠正为模块目录或仓库根后成功；不把这些路径错误登记为产品缺陷。`git diff --check` 通过。

## 2. 执行摘要

| 流程 | 执行结果 |
|---|---|
| 全量前端 Vitest | 84 files / 1154 tests 全通过 |
| 全量 Go 测试 | `cd engine && go test -count=1 ./...` 全通过；包含 API、store、scheduler、subscription 等模块 |
| 定向设置/订阅/引导焦点 | 4 files / 171 tests 全通过；设置 31、订阅 14、焦点 60、首检引导 66 |
| 导出页面 | 48 tests 全通过 |
| QA 包逻辑 | 107 tests 全通过 |
| smoke 文件隔离 | 20 tests 全通过 |
| arm64 Electron 打包与运行 | 真实启动已执行，7/7 检查通过 |
| Electron smoke 摘要 | 14 页；failures=0、CSP=0、consoleErrors=0；引擎 `ready`、restarts=0；退出码 0，未发现残留进程 |
| Windows/读屏 | 本轮未执行 Windows 实机、VoiceOver/NVDA；不以模拟测试替代 |

真实 Electron 烟测输出在 `build/qa-cycle-1/evidence/qa-arm64-overview.json`、`qa-arm64-launch.log` 及截图；该目录为本轮隔离输出。打包脚本重生成 `desktop/assets/icon.png`，其为已存在可重建资源；测试后 Git 状态未出现该文件变更。没有使用真实用户数据或外部订阅。

## 3. 分类与数量

| 分类 | P0 | P1 | P2 | P3 | 总数 |
|---|---:|---:|---:|---:|---:|
| 已确认 BUG | 0 | 0 | 0 | 0 | 0 |
| 交互逻辑缺陷 | 0 | 0 | 0 | 0 | 0 |
| 待证据风险 | 0 | 0 | 3 | 0 | 3 |
| 发行门禁 | 0 | 4 | 2 | 0 | 6 |

待证据风险是尚未覆盖的实际平台/集成证据，当前没有失败复现，不等同于已确认产品 BUG。

## 4. 本轮覆盖与实际复现路径

### 首次启动/引导、尺寸与焦点

- 执行 `frontend/src/components/first-run-guide.test.tsx`：首次启动弹出、引导等待、导入 URL/粘贴/文件、失败后草稿、暂缓后恢复、Escape 语义均在 DOM harness 中通过。
- 执行 `frontend/src/app/modal-close-focus.test.tsx`：60 项覆盖首检暂缓、延迟入口、用户移动焦点、鼠标/滚轮/键盘时不抢焦等场景，通过。
- 真实 Electron smoke 实际访问 14 个页面截图，7 个导航区均进入，无 console/CSP 错误。
- 窗口尺寸的单元矩阵在全量 Vitest 中通过；但本轮没有手动拖动原生 Electron 窗口到窄宽尺寸，也未逐项实测桌面布局裁切。因此不能据此宣称真实窄窗验收完成。

### 订阅 URL/文件/粘贴、刷新与生命周期

- 执行 `frontend/src/pages/settings-subscriptions.test.tsx`：空态入口、粘贴导入及行号问题、文件内容上传、非法 FTP 前端拒绝（POST=0）、停用 PATCH、删除确认与回空态、编辑配置保存等均通过。
- 首检导入测试覆盖三种方式、部分成功/失败条目与草稿保留。
- 全量 Go suite 包含 API 刷新、Store 与订阅解析测试并通过；本轮没有对外网订阅源发请求，也没有用真实订阅数据验证瞬时断网后恢复、同订阅并发覆盖及运行中的 URL 内容变化行为。

### 检查任务、排队、取消、SSE、历史与持久化

- 全量前端 suite 中 runs API、任务列表、取消竞态、分页（250 条）、pending 持久化补写重试均通过；其中本轮源码 WIP 的 retryPersist 回归包含 deferred 响应和 200/409/503 断言。
- 全量 Go API/store/scheduler suite 通过，运行使用 `-count=1`。
- 当前 smoke 的引擎状态 ready，截图 14 页。未在真实 Electron 上断网并恢复 SSE，也未制造真实并发队列满/强制终止以观察生产数据库恢复；这些保留为集成证据缺口。

### 设置、评分、备份恢复、LAN

- `settings-engine.test.tsx` 的跨页草稿隔离、仅当前组写回、撤销、评分阈值先成功而设置保存失败后的重试、阈值不重复提交等测试通过。
- 同文件的备份恢复取消（POST=0）/确认（POST=1）、超大/空/坏 JSON 拒绝、LAN 二次确认与服务端错误显式提示通过。
- 已保存 LAN 与真正 applied 状态区分的组件场景通过。但本轮未启用真实局域网监听或从第二台设备连接，故不作为网络暴露行为通过证据。

### 导出、剪贴板、凭据确认及长列表

- `export-page.test.tsx` 48 项通过；`nodes-page.test.tsx` 与 `runs-page.test.tsx` 的长列表分页在全量 suite 中通过。
- 全量 suite 中节点详情复制订阅地址及导出生成路径测试通过。
- harness/mock clipboard 断言不等同于 macOS 原生剪贴板服务；本轮未把真实凭据写入剪贴板或系统钥匙串。凭据确认不使用任何真实账号数据。

## 5. 待证据风险（P2）

### RISK-01：原生窄窗布局尚无本轮实测轨迹

- **状态**：待证据风险，非已确认缺陷。
- **已做**：窗口尺寸相关单测通过；arm64 Electron 以默认尺寸真实启动，14 页 smoke 成功。
- **未做**：真实 Electron 将窗口缩至最小宽度及窄屏尺寸后逐页浏览、键盘操作和截图对照。
- **最小后续动作**：在冻结快照下以真实 Electron 对默认/最小/窄宽窗口执行全导航，记录窗口尺寸、截图、横向溢出与焦点落点；出现实际溢出再转 BUG。
- **验收**：每个一级页面无不可达操作、无关键内容裁切/横向滚动失控，Tab 与 Shift+Tab 顺序可见且焦点不被遮挡。

### RISK-02：网络中断恢复与并发冲突缺少真实回环集成轨迹

- **状态**：待证据风险，非已确认缺陷。
- **已做**：组件/API mock 覆盖订阅导入/编辑/停用/删除与错误态；Go 刷新竞态及 API/store 测试通过。
- **未做**：本轮没有通过本地回环服务在真实 Electron 中执行慢响应刷新、刷新中编辑、连接中断恢复和两个调用者并发更新。
- **最小后续动作**：用固定 fixture 启动 loopback fake engine/source，按屏障控制响应顺序，运行 A 刷新开始→B 编辑/停用/删除→A 返回，以及断开→恢复两组场景；记录请求序列和最终持久状态。
- **验收**：旧快照不得覆盖较新的用户编辑；冲突有明确反馈且保留用户数据；恢复后只产生一次有效刷新，不重复导入节点。

### RISK-03：LAN 实际监听及系统剪贴板未做宿主集成验证

- **状态**：待证据风险，非已确认缺陷。
- **已做**：LAN 开关确认、API 拒绝展示、保存偏好与 applied 状态的区分；剪贴板 API 组件 mock 测试通过。
- **未做**：真实 Electron 的本机/局域网 socket 监听边界、第二客户端访问、系统剪贴板成功与拒绝/权限异常路径。
- **最小后续动作**：使用无凭据专用数据启动本地实例，检查监听地址及 loopback/第二客户端访问；另以无敏感文本验证原生剪贴板写入、失败反馈与焦点返回。
- **验收**：LAN 关闭时仅 loopback 可达；打开后界面状态与真实监听一致；剪贴板失败有可感知反馈、不误报成功且不泄漏凭据。

## 6. 发行门禁

| 级别 | 门禁 | 本轮状态 |
|---|---|---|
| P1 | Windows 实机 Store ACL、WAL/SHM owner/DACL、并发首开、强杀恢复 | 未执行；平台证据缺口 |
| P1 | 安装/升级/回退、签名与公证 | 未执行；发行门禁未关闭 |
| P1 | 原生 Electron 窗口缩放/窄宽全页轨迹与窗口生命周期 | 仅默认尺寸 smoke；未完成完整场景 |
| P1 | 真实网络中断恢复与 SSE reconnect、长队列压力 | mock/单测通过；真实端到端未完成 |
| P2 | VoiceOver/NVDA 真机读屏及播报次序 | 未执行 |
| P2 | 第二台设备 LAN 访问、原生系统剪贴板与权限异常 | 未执行 |

## 7. 建议下一批 Zcode 修复/验证项

本轮没有足够证据提出产品代码修复项。建议下一批先补齐可复核测试证据，而非对未复现行为直接改代码：

1. 加入带屏障的 loopback 集成 fixture，覆盖订阅刷新与编辑/删除/停用冲突、断网恢复和重复导入防护。
2. 对默认尺寸与最小尺寸分别跑真实 Electron 全页面交互，收集可比较截图和焦点轨迹。
3. 将 LAN 状态与真实 socket 可达性、原生剪贴板写入与失败反馈绑定到宿主集成测试。
4. 在 Windows 和 VoiceOver/NVDA 设备上补齐平台门禁证据。

## 8. 本轮命令与结果

- `pnpm exec vitest run`：84 files、1154 tests 全通过。
- `cd engine && go test -count=1 ./...`：全部 Go packages 通过。
- 仓库根定向 Vitest：设置/订阅/导出/焦点/首检合计 219 项通过（设置 31、订阅 14、导出 48、焦点 60、首检 66）。
- `scripts/lib/qa_package_lib.test.mjs`：107 项通过。
- `scripts/lib/smoke-isolation.test.mjs`：20 项通过。
- 隔离 arm64 Electron QA 包与 smoke：7/7 通过；实际 14 页、failures=0、CSP=0、consoleErrors=0，engine ready，退出码 0，无残留进程。
- `git diff --check`：通过。
- 审后 `git status --short --untracked-files=all`：保留用户原有 WIP/既有报告/`.pyc` 缓存；本轮唯一新增报告为本文件，隔离打包文件位于 `build/qa-cycle-1/`，源码差异无新增。

**最终判定：本轮测试覆盖项通过，未发现新的已确认 BUG；无 P0–P3 修复项。可继续候选验证，不等于正式发行批准。**
