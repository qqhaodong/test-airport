# IPCheck Desktop 开发文档（Electron + Go）

> 版本：v1.0（2026-11-04）
> 状态：开发基线
> 适用产品：IPCheck 节点体检台（macOS 12+ / Windows 10 22H2+）
> 关联文档：`PRD-IPCheck Desktop.md`、`01-需求分析/IPCheck跨平台技术方案.md`、`06-设计交付/stitch/`、`07-设计标准/`
> 一句话：**Electron 负责壳与窗口能力，React 负责 93 屏界面，Go 负责引擎与 mihomo 进程；三者只通过本地 HTTP + SSE 与 IPC 通信。**
>
> **范围（2026-11-04）**：只做 macOS + Windows；Linux 暂不做（D-03）。字体按 D-12 随包内置；Windows 不保留 macOS 交通灯（D-11）。

---

## 0. 怎么用这份文档

### 0.1 阅读顺序

新成员按这个顺序看，一天内能跑起来：

1. §1 技术栈 → §2 仓库结构 → §9 本地开发（先把环境跑通）；
2. §3 架构与进程模型 → §4 Go 引擎 → §5 Electron 壳 → §6 前端；
3. §7 接口契约 → §8 数据模型（写代码前必看）；
4. §10 测试 → §11 构建发布 → §13 里程碑。

### 0.2 文档优先级

出现冲突时，按以下顺序取信：

1. **行为与验收**：PRD（功能、文案、状态、验收口径）；
2. **视觉与交互**：`06-设计交付/stitch/` 的 93 张设计稿 + `07-设计标准/`；
3. **实现方式**：本文；
4. **架构决策背景**：`01-需求分析/IPCheck跨平台技术方案.md`。

发现文档与实现不一致时，改文档或改代码都可以，但不能两套口径并存；在 PR 里说明改的是哪一份。

### 0.3 约定

- 文中「必须」= 合并门槛；「建议」= 可偏离，但 PR 要写理由。
- 代码路径以仓库根为起点，例如 `engine/internal/api`。
- 所有示例只锁定接口与结构，不追求可复制运行；真实实现以代码为准。

---

## 1. 技术栈与版本基线

| 层 | 选型 | 版本策略 | 说明 |
| --- | --- | --- | --- |
| 桌面壳 | Electron | 锁定当前稳定大版本，跟随安全更新 | 主进程 TypeScript；不启用 Node in renderer |
| 运行时 | Node.js | 22 LTS | Electron 内置 Node，不额外安装 |
| 前端 | React + Vite + TypeScript | React 19.x、Vite 当前稳定版 | 函数组件 + hooks；严格模式 |
| 样式 | Tailwind CSS + CSS 变量 | 锁大版本 | 设计 token 单一来源；禁止 CDN |
| 组件基座 | Radix Primitives | 当前稳定版 | 无样式、可访问；不引入 AntD |
| 数据请求 | TanStack Query | v5 | 缓存、重试、失效；SSE 单独处理 |
| 图表 | ECharts | 5.x | 16 张图表规格；主题从 token 生成 |
| 引擎 | Go | 1.24+（CI 固定小版本） | 单二进制 sidecar；`CGO_ENABLED=0` |
| HTTP | `net/http` + chi | chi v5 | 轻量路由；中间件自写 |
| 数据库 | SQLite（modernc.org/sqlite） | 锁版本 | 纯 Go，无 CGO；WAL |
| 日志 | `log/slog` + lumberjack | 锁版本 | JSON 行日志；脱敏；轮转 |
| 定时 | robfig/cron v3 | 锁版本 | 本机时区；内置 `time/tzdata` |
| YAML | `gopkg.in/yaml.v3` | 锁版本 | 订阅解析与配置生成 |
| SOCKS | `golang.org/x/net/proxy` | 锁版本 | `socks5h`，远端 DNS |
| TLS 指纹 | uTLS（按需） | 锁版本 | 仅在被 403/挑战时启用 |
| 测试 | Go test / Vitest / Playwright | 随主栈 | E2E 驱动 Electron |
| 构建 | pnpm + electron-builder + go build | 锁版本 | 双平台矩阵 |
| CI | GitHub Actions | — | macOS / Windows |

版本升级规则：

- Go、Electron、SQLite 驱动每季度一次升级窗口；安全公告优先。
- 升级 PR 必须跑 `go test -race ./...`、前端单测、双平台打包冒烟。
- 不在功能 PR 里顺手升大版本。

---

## 2. 仓库结构

```
ipcheck/
├─ desktop/                     # Electron 壳（main + preload）
│  ├─ src/main/
│  │  ├─ index.ts               # 生命周期、单实例、窗口
│  │  ├─ engine.ts              # Go sidecar 拉起、握手、健康检查、回收
│  │  ├─ protocol.ts            # app:// 自定义协议
│  │  ├─ updater.ts             # 更新检查与安装
│  │  ├─ ipc.ts                 # IPC 白名单
│  │  └─ platform/              # 平台适配层（darwin / win32；linux 预留）
│  ├─ src/preload/index.ts      # contextBridge 暴露面
│  └─ build/                    # 图标、entitlements、NSIS 脚本
├─ frontend/                    # React 面板
│  ├─ public/fonts/             # SF Pro / SF Mono（D-12，随包内置）
│  ├─ src/app/                  # 路由、Provider、错误边界
│  ├─ src/pages/                # 7 个产品页 + 样张/开发画廊
│  ├─ src/components/           # 业务组件
│  ├─ src/styles/               # tokens.css、全局样式
│  ├─ src/api/                  # 客户端、SSE、Query keys
│  └─ src/charts/               # ECharts 封装与 16 张图
├─ packages/
│  ├─ ui/                       # 设计系统组件（可独立预览）
│  └─ contracts/                # OpenAPI + 生成的 TS 类型/客户端
├─ engine/                      # Go 引擎
│  ├─ cmd/ipcheck-engine/       # main
│  ├─ internal/
│  │  ├─ api/                   # HTTP / SSE / 鉴权 / 中间件
│  │  ├─ store/                 # SQLite、迁移、仓储
│  │  ├─ subscription/          # ss / vmess / trojan / hysteria2
│  │  ├─ mihomo/                # 进程、端口池、配置生成
│  │  ├─ checks/                # 出口 IP / AI / 流媒体 / 纯度 / 测速
│  │  ├─ scoring/               # 纯度与推荐
│  │  ├─ export/                # 配置生成与校验
│  │  ├─ scheduler/             # cron、订阅更新
│  │  ├─ task/                  # 队列、取消、事件
│  │  └─ platform/              # 进程组 / Job Object / 路径
│  ├─ testdata/                 # 夹具、golden、fake mihomo
│  └─ go.mod
├─ runtime/
│  └─ mihomo.lock.json          # 版本 + sha256
├─ scripts/
│  ├─ build_engine.mjs          # 交叉编译矩阵
│  ├─ fetch_mihomo.mjs          # 下载并校验
│  └─ gen_tokens.mjs            # design-system.json → tokens.css
├─ docs/adr/                    # 架构决策记录
├─ .github/workflows/           # CI
└─ package.json / pnpm-workspace.yaml
```

职责边界：

| 目录 | 只做 | 不做 |
| --- | --- | --- |
| `desktop` | 窗口、托盘、菜单、更新、进程看护、平台适配 | 业务检查、直接读写数据库 |
| `frontend` | 渲染、交互、表单校验、图表 | spawn 进程、读文件、持有真实密码 |
| `engine` | 业务、检查、mihomo、SQLite、导出、调度 | 窗口、托盘、更新 UI |
| `packages/ui` | 无业务的设计系统组件 | 请求 API、路由 |
| `packages/contracts` | 契约与生成物 | 手写业务逻辑 |

---

## 3. 架构与进程模型

### 3.1 进程图

```
┌──────────────────────── Electron main（TypeScript）────────────────────────┐
│ 窗口 / 托盘 / 菜单 / 更新 / 单实例 / 平台适配 / 引擎看护 / app:// 协议       │
└───────────────┬───────────────────────────────────────────────┬────────────┘
                │ BrowserWindow（app://ipcheck）                  │ spawn + env
┌───────────────▼──────────────────────┐              ┌───────────▼──────────────┐
│ Renderer：React 面板（sandbox）       │  REST + SSE  │ Go 引擎（独立进程）       │
│ 7 页 + 93 屏状态，768–1440            │◀────────────▶│ API / 任务 / 检查 / SQLite │
└──────────────────────────────────────┘  Bearer 令牌 │ mihomo supervisor          │
                                                      └───────────┬──────────────┘
                                                                  │ SOCKS5h，一节点一端口
                                                      ┌───────────▼──────────────┐
                                                      │ mihomo 子进程池           │
                                                      └──────────────────────────┘
```

### 3.2 进程职责

| 进程 | 职责 | 权限 | 生命周期 |
| --- | --- | --- | --- |
| Electron main | 窗口、托盘、菜单、更新、引擎看护、单实例 | 普通用户 | 应用启动到退出 |
| Renderer | UI 渲染与交互，不启用 Node | Chromium 沙盒 | 随窗口 |
| Go 引擎 | 业务、检查、mihomo、SQLite、导出、调度 | 普通用户 | 由 main 拉起，随 main 退出 |
| mihomo | 每节点一个 listener | 普通用户 | 由引擎按任务拉起与回收 |

原则：**壳不做业务，引擎不感知壳，面板不直连 mihomo。**

### 3.3 启动时序

```mermaid
sequenceDiagram
  autonumber
  participant M as Electron main
  participant E as Go 引擎
  participant K as mihomo
  participant R as Renderer
  M->>M: 单实例锁 / 数据目录 / 清理孤儿进程
  M->>E: spawn（TOKEN / DATA_DIR / LOG_LEVEL）
  E->>E: 打开 SQLite、迁移 schema、监听 127.0.0.1:0
  E-->>M: 写 runtime/engine.json（pid / port / startedAt）
  M->>E: GET /healthz（Bearer TOKEN）
  E-->>M: 200 {"ok":true}
  M->>R: loadURL(app://ipcheck/index.html)
  R->>E: /api/v1/*（Bearer TOKEN）
  E->>K: 按需启动 listener（端口池）
  K-->>E: SOCKS5 就绪
  E-->>R: SSE 任务进度
```

失败映射：

| 失败 | 表现 | 处理 |
| --- | --- | --- |
| 引擎 8 秒未握手 | 「后台服务失败」四段页 | 展示日志路径、重试、退出 |
| `/healthz` 非 200 | 同上 | 杀掉进程，重试一次 |
| 引擎崩溃 | 提示条 + 任务标记中止 | 自动重启最多 3 次（10 分钟内），仍失败进错误页 |
| 内核校验失败 | 降级只读 | 沿用 PRD 口径，检测不可用、数据可浏览 |
| `app://` 加载失败 | 内置兜底页 | 重试 / 打开日志目录 |

### 3.4 退出与孤儿清理

- 正常退出：main 调 `POST /internal/shutdown` → 引擎取消任务、停止 mihomo（SIGTERM，3 秒后 SIGKILL）→ 关闭 HTTP → 退出。
- 关闭窗口：macOS 隐藏窗口；Windows 默认退出（D-07）；Linux 不在本期。
- main 崩溃：Windows `taskkill /T /F` 兜底；POSIX 引擎每 2 秒检查父进程，父进程消失后自行退出并清理 mihomo。
- 断电 / 强杀：启动时读 `runtime/engine.json`，校验 pid 对应可执行文件路径属于本安装目录，再清理；不按端口盲杀。
- 验收：双平台各 10 次「启动 → 跑检查 → 强杀壳 → 重启」，无残留 mihomo、无端口占用。

### 3.5 端口与鉴权

| 项 | 规则 |
| --- | --- |
| 引擎 API | 绑定 `127.0.0.1:0`，系统分配；端口写 `runtime/engine.json` |
| 令牌 | 32 字节随机，base64url；只经环境变量传入，不落盘 |
| 鉴权 | `/api/*`、`/internal/*` 要求 `Authorization: Bearer <token>`；`/healthz` 免鉴权 |
| Host 校验 | 只接受 `127.0.0.1:<port>` / `localhost:<port>`，防 DNS rebinding |
| CORS | 只允许 `app://ipcheck` 与开发态 `http://localhost:5173` |
| mihomo 端口 | 20001–20999，探测占用后顺延；不碰用户 7890 / 9090 |
| 分发服务 | 默认 8788，占用顺延；LAN 模式显式开启并强制令牌 |

---

## 4. Go 引擎

### 4.1 包结构与依赖方向

```
cmd/ipcheck-engine
  └─ internal/api        （HTTP/SSE，依赖 service 接口）
       └─ internal/task  （任务编排，依赖 checks / mihomo / store）
            ├─ internal/checks
            ├─ internal/mihomo
            ├─ internal/scoring
            ├─ internal/export
            └─ internal/store
```

规则：

- `api` 不直接依赖 `store` 的具体实现，依赖接口；便于 httptest。
- `checks` 不感知 HTTP 与 SQLite；输入是节点 + 客户端，输出是结果结构。
- `mihomo` 只负责进程与端口，不认识「检查项」。
- `platform` 只放平台差异；其他包不得出现 `runtime.GOOS` 分支。

### 4.2 入口与配置

```go
// engine/cmd/ipcheck-engine/main.go（节选）
func main() {
	var (
		dev     = flag.Bool("dev", false, "development mode")
		port    = flag.Int("port", 0, "listen port; 0 = auto")
		dataDir = flag.String("data-dir", "", "data directory")
	)
	flag.Parse()

	token := os.Getenv("IPCHECK_TOKEN")
	if token == "" && !*dev {
		log.Fatal("IPCHECK_TOKEN is required")
	}
	if *dataDir == "" {
		*dataDir = os.Getenv("IPCHECK_DATA_DIR")
	}

	st, err := store.Open(filepath.Join(*dataDir, "check.db"))
	if err != nil {
		log.Fatal(err)
	}
	defer st.Close()

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		log.Fatal(err)
	}
	defer ln.Close()

	writeHandshake(*dataDir, ln.Addr().(*net.TCPAddr).Port)
	srv := api.New(st, api.Options{Token: token, Version: version, Dev: *dev})
	if err := http.Serve(ln, srv); err != nil {
		log.Fatal(err)
	}
}
```

配置来源优先级：命令行 flag > 环境变量 > 默认值。环境变量表见附录 A。

### 4.3 HTTP API

统一前缀 `/api/v1`；请求/响应 JSON；错误统一信封。

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| GET | `/healthz` | 存活检查，免鉴权 |
| GET | `/api/v1/meta` | 版本、平台、引擎状态 |
| GET | `/api/v1/subscriptions` | 订阅列表 |
| POST | `/api/v1/subscriptions` | 导入链接 / YAML / 粘贴内容 |
| POST | `/api/v1/subscriptions/{id}/refresh` | 立即拉取并 diff |
| PATCH | `/api/v1/subscriptions/{id}` | 启停、改名、更新频率 |
| DELETE | `/api/v1/subscriptions/{id}` | 删除订阅与节点 |
| GET | `/api/v1/nodes` | 节点列表（筛选、分页、排序） |
| GET | `/api/v1/nodes/{id}` | 节点详情与历史 |
| POST | `/api/v1/tasks` | 新建检查任务 |
| GET | `/api/v1/tasks/{id}` | 任务状态与结果摘要 |
| POST | `/api/v1/tasks/{id}/abort` | 中止任务 |
| GET | `/api/v1/tasks/{id}/events` | SSE 进度与日志 |
| GET | `/api/v1/runs/{id}/report` | 单次检查报告 |
| GET | `/api/v1/trends` | 趋势数据 |
| GET | `/api/v1/recommendations` | 推荐列表与评分拆解 |
| POST | `/api/v1/exports` | 生成导出草稿 / 文件 |
| POST | `/api/v1/exports/validate` | `mihomo -t` 校验 |
| GET | `/api/v1/exports/{id}/download` | 下载配置 |
| GET | `/api/v1/distribution` | 分发服务状态 |
| POST | `/api/v1/distribution/start` | 启动 |
| POST | `/api/v1/distribution/stop` | 停止 |
| POST | `/api/v1/distribution/rotate-token` | 重置令牌 |
| GET | `/api/v1/settings` | 读取设置 |
| PUT | `/api/v1/settings` | 更新设置（部分合并） |
| POST | `/internal/shutdown` | 壳请求优雅退出 |

错误信封：

```json
{
  "error": {
    "code": "SUBSCRIPTION_PARSE_FAILED",
    "message": "第 12 行无法解析为 ss 节点",
    "details": { "line": 12 }
  }
}
```

- `code` 稳定、可枚举；UI 按 code 映射文案，不解析 message。
- 不返回堆栈、绝对路径、节点密码。
- 4xx 是请求问题，5xx 是引擎问题；任务级失败用 200 + 任务状态，不用 500。

### 4.4 SSE

事件格式：

```
event: task.progress
data: {"taskId":"t_01","phase":"ai","done":12,"total":49}

event: task.node
data: {"nodeId":"n_07","status":"ok","latencyMs":128}

event: task.log
data: {"level":"warn","message":"ip-api 限速，退避 2s"}

event: task.done
data: {"status":"completed","runId":"r_01"}

event: heartbeat
data: {"ts":1760000000}
```

规则：

- 每 15 秒发 heartbeat；客户端 30 秒无事件则重连。
- 断线重连带 `Last-Event-ID`；服务端补发最近 200 条事件（内存环形缓冲）。
- 不把令牌放 URL；前端用 fetch 流读取并设置 Header。
- 任务结束后服务端关闭流；客户端收到 `task.done` 后主动断开。

### 4.5 SQLite 与迁移

- 驱动：`modernc.org/sqlite`；DSN 加 `_pragma=journal_mode(WAL)`、`_pragma=busy_timeout(5000)`、`_pragma=foreign_keys(1)`。
- 写连接 `SetMaxOpenConns(1)`，避免 `SQLITE_BUSY`；读多时再加只读连接池（P1）。
- 迁移：`migrations/*.sql` 嵌入二进制，按 `PRAGMA user_version` 顺序执行；启动前 `VACUUM INTO` 备份。
- 失败：回滚到备份，进入只读模式，返回 `DB_MIGRATION_FAILED`。
- 不允许在业务代码里写 `ALTER TABLE`；迁移只走文件。

### 4.6 订阅解析

支持 `ss`、`vmess`、`trojan`、`hysteria2`；输入三种：订阅 URL、本地 YAML、粘贴内容。

流程：

1. 读取（URL 走 HTTP，超时 30s，最大 10MB；本地文件校验路径）；
2. 识别格式：Clash YAML / base64 订阅 / 明文 URI 列表；
3. 逐节点解析为内部结构 `Node{ID, Name, Protocol, Server, Port, Params}`；
4. 校验必填字段、端口范围、协议参数；
5. 去重（协议 + 服务器 + 端口 + 关键参数）；
6. 入库并按订阅分组；记录解析失败行号与原因。

错误码：`SUBSCRIPTION_FETCH_FAILED`、`SUBSCRIPTION_PARSE_FAILED`、`SUBSCRIPTION_EMPTY`、`SUBSCRIPTION_TOO_LARGE`。

测试要求：每种协议至少 3 个真实样本 + 3 个畸形样本；解析器加 fuzz。

### 4.7 mihomo supervisor

职责：给定一个节点，生成最小配置、分配端口、拉起 mihomo、等就绪、回收。

配置模板（只开 listener，不开 tun / dns / redir）：

```yaml
mixed-port: 0
allow-lan: false
mode: rule
log-level: warning
dns:
  enable: false
tun:
  enable: false
listeners:
  - name: node-<id>
    type: socks
    port: <port>
    listen: 127.0.0.1
    proxy: <proxy-name>
proxies:
  - name: <proxy-name>
    type: ss
    server: <host>
    port: <port>
    cipher: <cipher>
    password: <password>
rules:
  - MATCH,DIRECT
```

端口池：

```go
func (p *Pool) Acquire() (int, error) {
	for port := p.next; port <= p.max; port++ {
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			_ = ln.Close()
			p.next = port + 1
			return port, nil
		}
	}
	return 0, ErrNoPort
}
```

「探测后关闭、再交给 mihomo」存在极小竞态；启动失败时换下一个端口重试 3 次，不要复用失败端口。

进程：

```go
cmd := exec.CommandContext(ctx, mihomoPath, "-f", cfgPath, "-d", workDir)
cmd.SysProcAttr = platform.SysProcAttr() // POSIX: Setpgid；Windows: CREATE_NO_WINDOW
cmd.Stdout = logWriter
cmd.Stderr = logWriter
if err := cmd.Start(); err != nil {
	return fmt.Errorf("start mihomo: %w", err)
}
```

就绪判定：轮询 `net.DialTimeout("tcp", "127.0.0.1:<port>", 200ms)`，最多 3 秒；失败时附日志尾部 20 行。

回收：

- POSIX：`kill(-pgid, SIGTERM)`，3 秒后 `SIGKILL`。
- Windows：`taskkill /PID <pid> /T /F`；P1 接 Job Object。
- 每个任务结束、任务中止、引擎退出都要回收；启动时清理孤儿。

临时目录：`<data>/runtime/<taskID>/<nodeIndex>/`，配置文件名用 `node-01.yaml` 这类 ASCII 名，避免中文路径与空格。

### 4.8 检查流水线

单任务串行（产品约束），任务内按节点并发（默认 4，可配置），每个节点内按检查项顺序执行：

```
解析节点 → 启动 listener → 出口 IP → AI 矩阵 → 流媒体 → 纯净度 → 测速（可选）→ 回收 listener
```

| 检查项 | 输入 | 输出 | 超时 |
| --- | --- | --- | --- |
| 出口 IP | SOCKS5 客户端 | IP、ASN、国家、机房/代理标记 | 8s |
| AI 矩阵 | Google / ChatGPT / Claude / Gemini | 每项状态 + 延迟 + 证据 | 每项 10s |
| 流媒体 | Netflix / Disney+ / YouTube Premium | 地区可用性 | 每项 12s |
| 纯净度 | IP 画像 + DNSBL | 0–100 分与扣分项 | 15s |
| 测速 | 选定体积 10/25/50MB | 下行 Mbps | 60s |

状态机（与设计 7 态对齐）：

| 状态 | 判定 |
| --- | --- |
| `ok` | 请求成功且业务可用 |
| `region_blocked` | 明确的地区限制（如 451 / unsupported_country） |
| `risk_blocked` | 403 / 挑战页 / 代理标记 |
| `timeout` | 超时或连接重置 |
| `tls_failed` | 证书 / 握手错误 |
| `dns_failed` | 解析失败 |
| `skipped` | 未勾选、回环、主动跳过 |

证据：`statusCode`、`latencyMs`、`errorClass`、`sampleCount`、`checkedAt`、`rawHash`。界面上的「原始状态与采样次数」直接来自证据，不允许只存一个布尔值。

取消：

- 每个任务一个 `context.Context`；中止时 `cancel()`；
- 所有 HTTP 请求 `NewRequestWithContext`；
- 任务中止后不再启动新节点，已完成的节点结果保留；
- 报告分母改用实际完成数（沿用 PRD 口径）。

缓存与限速：

- IP 画像按 IP 缓存 7 天；命中后不再调免费 API。
- 每个 API host 一个 token bucket；429 时指数退避（1s、2s、4s，最多 3 次）。
- 单任务单 worker；测速默认不勾选。

### 4.9 评分

- 纯净度：机房属性、代理特征、DNSBL、Tor、滥用投诉、注册国一致性；缺失维度跳过，不按 0 分。
- 综合分：AI 可用性、延迟、纯净度、速度四维加权；权重与门槛全局唯一，存 settings。
- 推荐：凡过门槛全部入选；Top 3 只作展示，不按地区去重。
- 边界：未测速时按剩余权重回填；无纯净度时不参与「干净率」分母；0 候选时 UI 给「放宽门槛」。

评分是纯函数，输入结果集 + 设置，输出分数与拆解；必须 golden test。

### 4.10 导出与分发

- 导出草稿：模板 + 凭据占位开关 + 已选节点 + 排序，四元组存库。
- 生成：YAML → `mihomo -t` 校验 → 写文件（0600 / ACL）→ 记录历史。
- 默认 `<PASSWORD>` 占位；关闭占位必须二次确认，并在 UI 明示「文件含真实密码」。
- 分发服务：单独端口 + 路径令牌；重置令牌后旧地址立即 401；LAN 模式显式开启，记录拉取日志（IP、时间、UA、状态码）。
- 导出与分发共用同一草稿，不各自维护一份。

### 4.11 调度

- 五段 cron；按本机时区计算；`time/tzdata` 嵌入二进制。
- 支持「检查任务」与「订阅更新」两类；下次运行时间在设置页展示。
- 休眠/唤醒：启动时检查错过的任务，只补跑一次，并在日志标记 `catch_up`。
- 订阅更新后 diff 节点：新增 / 删除 / 改名，触发概览提示，不自动改写导出草稿。

### 4.12 安全

- 令牌：32 字节随机；`subtle.ConstantTimeCompare`；不写日志。
- Host 校验 + CORS 白名单（见 §3.5）。
- SSRF：订阅 URL 只允许 `http` / `https`；重定向最多 3 次；响应最大 10MB；禁止 `file://`、`gopher://`。
- 命令执行：只用 `exec.Command` 参数数组，禁止 `sh -c`；mihomo 路径来自安装目录，不接受用户输入。
- 路径：导出、备份、临时目录必须在 data dir 下；文件名做白名单清洗。
- 日志脱敏：密码、订阅 token、分发令牌、`Authorization` 统一替换 `<REDACTED>`；诊断包导出前再扫描一次。
- SQLite 文件 0600（POSIX）；Windows 依赖用户级 ACL，含真实凭据的导出追加 `icacls`。
- 不修改系统代理、路由、DNS、防火墙。

### 4.13 CLI

同一二进制：

```bash
ipcheck-engine run --data-dir ./data --port 8787
ipcheck-engine import --file ./testdata/catnet.yaml
ipcheck-engine check --subscription 1 --nodes 5
ipcheck-engine recommend --run latest
ipcheck-engine export --draft 1 --out ./out/config.yaml
ipcheck-engine doctor
```

`doctor` 检查：数据目录可写、SQLite 可打开、mihomo 路径/版本/执行位、端口段可用、时区可解析、磁盘剩余空间。

---

## 5. Electron 壳

### 5.1 主进程模块

| 文件 | 职责 |
| --- | --- |
| `index.ts` | app 生命周期、单实例、窗口创建、退出编排 |
| `engine.ts` | spawn、握手、健康检查、重启策略、日志 |
| `protocol.ts` | `app://` 注册与静态文件服务 |
| `ipc.ts` | 白名单 IPC：配置、窗口控制、外链、目录、更新 |
| `platform/*` | 标题栏、托盘、通知、自启、进程树 |
| `updater.ts` | 检查、下载、安装、渠道 |

### 5.2 窗口

| 平台 | 方案 |
| --- | --- |
| macOS | `titleBarStyle: 'hiddenInset'`；自定义 52px 工具栏；原生红绿灯按设计稿定位 |
| Windows | `titleBarStyle: 'hidden'` + `titleBarOverlay`；**不画 macOS 交通灯**，使用系统最小化 / 最大化 / 关闭与 Snap Layouts |
| Linux | —（本期不做，D-03） |

窗口默认 1280×820，最小 768×560；启动时按当前显示器工作区收敛，避免 1366×768@125% 超出屏幕。

### 5.3 引擎看护

```ts
// desktop/src/main/engine.ts（节选）
const child = spawn(enginePath(), [], {
  env: {
    ...process.env,
    IPCHECK_TOKEN: token,
    IPCHECK_DATA_DIR: dataDir,
    IPCHECK_LOG_LEVEL: 'info',
  },
  stdio: ['ignore', 'pipe', 'pipe'],
  windowsHide: true,
  detached: process.platform !== 'win32',
})
```

- 握手：轮询 `runtime/engine.json`（50ms 一次，最多 8s）；校验 pid 与文件时间。
- 健康：`GET /healthz` + Bearer；连续 3 次失败视为不可用。
- 重启：崩溃后 1s / 2s / 4s 退避，10 分钟内最多 3 次；超过则展示错误页。
- 退出：先 `POST /internal/shutdown`，3 秒未退再杀进程树。
- 日志：stdout/stderr 写 `<logs>/engine.log`，按 10MB 轮转，保留 5 份。

### 5.4 Preload 暴露面

```ts
// desktop/src/preload/index.ts
contextBridge.exposeInMainWorld('ipcheck', {
  getConfig: () => ipcRenderer.invoke('app:config'),
  openExternal: (url: string) => ipcRenderer.invoke('app:openExternal', url),
  revealPath: (path: string) => ipcRenderer.invoke('app:revealPath', path),
  windowControl: (action: 'minimize' | 'maximize' | 'close') =>
    ipcRenderer.invoke('app:windowControl', action),
  onUpdate: (cb: (state: UpdateState) => void) => {
    const h = (_: unknown, s: UpdateState) => cb(s)
    ipcRenderer.on('app:update', h)
    return () => ipcRenderer.removeListener('app:update', h)
  },
})
```

`app:config` 返回 `{ apiBase, token, platform, version }`；令牌只存在内存，不写 localStorage。

### 5.5 `app://` 协议

- 注册：`protocol.registerSchemesAsPrivileged([{ scheme: 'app', privileges: { standard: true, secure: true, supportFetchAPI: true, corsEnabled: true } }])`。
- 处理：`protocol.handle('app', ...)`，只服务 `frontend/dist` 下的文件；路径归一化后必须仍在根目录内；未知路径回退 `index.html`（前端路由）。
- 不在生产环境加载 `http://` 页面；开发态才允许 `http://localhost:5173`。

### 5.6 系统集成

| 能力 | 实现 |
| --- | --- |
| 托盘 | macOS 菜单栏、Windows 系统托盘 |
| 通知 | macOS UNUserNotificationCenter、Windows Toast（先设 AppUserModelID） |
| 开机自启 | macOS / Windows `setLoginItemSettings` |
| 单实例 | `requestSingleInstanceLock`，第二次启动聚焦已有窗口 |
| 外链 | 系统浏览器；`will-navigate` 只允许 `app://ipcheck` |
| 在文件夹中显示 | `shell.showItemInFolder` |

### 5.7 安全加固清单

- `contextIsolation: true`、`sandbox: true`、`nodeIntegration: false`、`webSecurity: true`。
- preload 只暴露白名单方法，不暴露 `ipcRenderer` 本体。
- CSP：

```
default-src 'self';
script-src 'self';
style-src 'self' 'unsafe-inline';
img-src 'self' data:;
font-src 'self';
connect-src http://127.0.0.1:*;
```

- 禁止远程脚本、远程字体、内联事件；生产包不含 source map。
- 权限请求默认 deny，仅通知按需放行。
- 外部链接白名单：`https://`；不打开 `file://`、`javascript:`。

---

## 6. 前端（React）

### 6.1 结构

```
frontend/src/
├─ app/            # Router、Providers、ErrorBoundary、AppShell
├─ pages/          # overview / nodes / runs / trends / recommend / export / settings
├─ components/     # 业务组件
├─ charts/         # ECharts 封装
├─ api/            # client、sse、queries
├─ styles/         # tokens.css、global.css
└─ dev/            # UI 画廊（仅开发态）
```

- 路由：`/overview`、`/nodes`、`/runs`、`/trends`、`/recommend`、`/export`、`/settings/:tab`。
- 开发态额外 `/dev/ui`：组件与状态画廊，不打包进生产路由（`import.meta.env.DEV`）。
- 状态：服务端数据用 TanStack Query；UI 局部状态用 `useState` / `useReducer`；全局只放配置、主题、任务订阅。
- 不在 React 里直接 `fetch`；统一走 `api/client.ts`。

### 6.2 设计 token

- 单一来源：`06-设计交付/stitch/design-system.json` + `07-设计标准/DESIGN.md`。
- 构建脚本 `scripts/gen_tokens.mjs` 生成 `frontend/src/styles/tokens.css`；组件只引用变量，不写十六进制。
- 明暗两态用 `[data-theme='light' | 'dark']`；默认跟随系统，可在设置覆盖。
- 颜色分两档：文本/图标用 `-ink` 墨值档，填充/状态点用亮色档；禁止混用。
- 字体按 D-12 **随应用内置**，双平台统一加载，不做平台替换：

```css
@font-face {
  font-family: "IPCheck Sans";
  src: url("/fonts/SF-Pro-Text-Regular.woff2") format("woff2");
  font-weight: 400;
  font-display: block;
}
@font-face {
  font-family: "IPCheck Mono";
  src: url("/fonts/SF-Mono-Regular.woff2") format("woff2");
  font-weight: 400;
  font-display: block;
}
:root {
  --font-ui: "IPCheck Sans", "PingFang SC", sans-serif;
  --font-mono: "IPCheck Mono", ui-monospace, monospace;
}
```

- 字体文件放 `frontend/public/fonts/`，构建后随 `app://` 加载；不引用 Google Fonts。
- **合规风险**：SF Pro / SF Mono 的 Apple 许可通常只允许在 Apple 品牌设备上使用；随 Windows 包分发前必须确认授权。未确认前不得对外发布（见决策记录与风险表）。
- 所有数字列 `font-variant-numeric: tabular-nums`。

### 6.3 组件清单

至少覆盖以下 20 个基础组件；全部来自设计稿，不自创风格：

| 组件 | 关键规格 |
| --- | --- |
| `AppShell` | 224px 侧栏 + 52px 工具栏 + 内容画布 |
| `Sidebar` | 7 项一级导航、32px 行高、选中胶囊 |
| `Toolbar` | 标题、外观切换、引擎状态胶囊 |
| `StatusBadge` | 7 态，图标 + 文案 + 墨值色，20px 高 |
| `DataTable` | 34px 行高、表头透明、行内 hover |
| `SegmentedControl` | 内凹轨道 + 滑动白胶囊 |
| `Card` | 10px 圆角、1px hairline、双层阴影 |
| `MetricCard` | 标签 / 数值 / 单位 / 脚注 |
| `Sheet` | 14px 圆角、整窗遮罩、`inert` 底层 |
| `Drawer` | 540–640px 右侧 Inspector |
| `ContextMenu` | 右键菜单、键盘可达 |
| `Banner` | 四变体：断线 / 地址变更 / 中止 / 只读 |
| `EmptyState` | 六种子型，文案不同 |
| `Skeleton` | 卡片 / 图表 / 表格三类 |
| `ErrorPage` | 四段结构：发生了什么 / 为什么 / 现在能做什么 / 技术细节 |
| `Wizard` | 首检引导三步，遮罩内完成 |
| `FAB` | 46px 胶囊，88px 滚动避让 |
| `FormField` | 28px 高、1px 边框、焦点环 |
| `Toggle` / `Checkbox` | 38×22 / 14×14 |
| `ChartFrame` | 标题、图例、文本替代、空态 |

### 6.4 93 屏落地

- 以 `06-设计交付/stitch/screens/` 为清单，建立 `screens.manifest.json`：屏 ID、路由、状态、明暗、组件、验收截图。
- 每屏至少覆盖：默认、加载、空、失败、受限（按 PRD）；不把异常态留给「以后补」。
- 视觉验收：Playwright 截图对比设计稿；允许字体差异，不允许布局溢出、换行、截断。
- 组件先于页面：`packages/ui` 完成后，页面只做组合与数据接线。

### 6.5 API 客户端与 SSE

```ts
// frontend/src/api/client.ts（节选）
let cfg: AppConfig | null = null

export async function api<T>(path: string, init: RequestInit = {}): Promise<T> {
  cfg ??= await window.ipcheck.getConfig()
  const res = await fetch(`${cfg.apiBase}${path}`, {
    ...init,
    headers: {
      ...init.headers,
      Authorization: `Bearer ${cfg.token}`,
      'Content-Type': 'application/json',
    },
  })
  if (!res.ok) throw await toApiError(res)
  return res.json() as Promise<T>
}
```

SSE 用 fetch 流解析，不用原生 `EventSource`（无法设置 Header）：

- 失败重连：1s / 2s / 4s，最多 5 次；页面隐藏时暂停。
- 事件按类型分发到 Query cache；进度事件 100ms 合并一次，避免高频重渲染。
- 任务结束后主动 `abort()` 流。

### 6.6 图表

- ECharts 5；统一封装 `ChartFrame`，禁止页面直接 `echarts.init`。
- 主题从 tokens 生成；明暗切换时 `setOption` 更新，不重建实例。
- 16 张图按 `02-设计/图表/图表规格.md`：热力图、分布、趋势、速度对比等。
- 每张图必须有文本替代（`role="img"` + 数据摘要），不能只靠颜色。
- 容器尺寸变化用 `ResizeObserver`；768 宽下不出现页面级横向滚动。

### 6.7 无障碍

- 目标：WCAG 2.1 A 已达成，AA 为发布目标；双平台复测。
- 焦点环可见；所有交互可键盘到达；模态 `focus trap` + Esc 关闭。
- 表单 label 关联；错误文案与字段 `aria-describedby`。
- 状态变化用 `aria-live="polite"`；任务进度不要每 100ms 播报，按 10% 或阶段播报。
- 图表有文本替代；颜色不作为唯一信息（7 态已有图标 + 文案）。
- CI 跑 axe；发布前人工 VoiceOver / NVDA / Orca 各一轮。

### 6.8 性能

- 路由级 code splitting；ECharts 按页懒加载。
- 表格 49 行不需要虚拟滚动；超过 200 行再引入。
- SSE 更新批处理；避免整页重渲染。
- 首屏目标：窗口可见 ≤4s；可交互 ≤6s；空闲内存（壳+引擎）≤400MB。

---

## 7. 接口契约

### 7.1 单一来源

- `packages/contracts/openapi.yaml` 是唯一契约；Go handler 与 TS 客户端都从它派生。
- TS 类型用 `openapi-typescript` 生成；请求用 `openapi-fetch` 或薄封装。
- Go 侧用 `kin-openapi` 做响应校验（测试环境），防止实现漂移。
- 改接口的 PR 必须同时改 OpenAPI、生成物、契约测试；CI 检查生成物是否最新。

### 7.2 版本与兼容

- 路径版本 `/api/v1`；新增字段向后兼容，删除/改语义升 v2。
- 枚举新增值视为兼容；客户端必须有 default 分支。
- 错误码只增不改；文案由前端映射。

### 7.3 请求约定

- `Content-Type: application/json`；时间为 RFC 3339（带时区）。
- ID 用字符串前缀：`sub_`、`node_`、`task_`、`run_`、`exp_`。
- 分页：`?page=1&pageSize=50`，响应含 `total`。
- 幂等：`POST /tasks` 带 `Idempotency-Key`，重复请求返回同一任务。
- 长任务一律异步：创建返回 202 + task，进度走 SSE。

### 7.4 错误码

| code | HTTP | 含义 |
| --- | --- | --- |
| `BAD_REQUEST` | 400 | 参数不合法 |
| `UNAUTHORIZED` | 401 | 令牌缺失/错误 |
| `FORBIDDEN_HOST` | 403 | Host 不在白名单 |
| `NOT_FOUND` | 404 | 资源不存在 |
| `TASK_RUNNING` | 409 | 已有任务在跑 |
| `SUBSCRIPTION_FETCH_FAILED` | 422 | 订阅拉取失败 |
| `SUBSCRIPTION_PARSE_FAILED` | 422 | 解析失败 |
| `MIHOMO_START_FAILED` | 500 | 内核启动失败 |
| `MIHOMO_VALIDATE_FAILED` | 422 | 配置校验失败 |
| `RATE_LIMITED` | 429 | 上游限速 |
| `DISK_FULL` | 507 | 磁盘不足 |
| `DB_MIGRATION_FAILED` | 500 | 迁移失败 |
| `INTERNAL` | 500 | 未分类错误 |

---

## 8. 数据模型

### 8.1 表

| 表 | 作用 | 关键字段 |
| --- | --- | --- |
| `subscriptions` | 订阅 | id, name, source_type, source, enabled, refresh_cron, last_fetched_at |
| `nodes` | 节点 | id, subscription_id, name, protocol, server, port, params_json, status, last_checked_at |
| `runs` | 检查任务 | id, scope_json, checks_json, mode, status, started_at, finished_at, stats_json |
| `node_results` | 单节点结果 | id, run_id, node_id, status, latency_ms, exit_ip, purity_score, ai_json, streaming_json, evidence_json |
| `ip_profiles` | IP 画像缓存 | ip, asn, org, country, is_proxy, is_hosting, dnsbl_json, fetched_at |
| `recommendations` | 推荐 | run_id, node_id, total_score, dims_json, threshold_json |
| `export_drafts` | 导出草稿 | id, name, template, placeholder_credentials, selected_nodes_json, sort |
| `exports` | 导出历史 | id, draft_id, path, sha256, validated, created_at |
| `schedules` | 定时任务 | id, kind, cron, enabled, timezone, next_run_at |
| `settings` | 设置 | key, value_json, updated_at |
| `distribution_pulls` | 分发拉取记录 | id, ip, ua, status_code, pulled_at |

### 8.2 DDL 节选

```sql
CREATE TABLE nodes (
  id TEXT PRIMARY KEY,
  subscription_id TEXT NOT NULL REFERENCES subscriptions(id) ON DELETE CASCADE,
  name TEXT NOT NULL,
  protocol TEXT NOT NULL,
  server TEXT NOT NULL,
  port INTEGER NOT NULL,
  params_json TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'unchecked',
  last_checked_at TEXT
);

CREATE INDEX idx_nodes_subscription ON nodes(subscription_id);
CREATE INDEX idx_node_results_run ON node_results(run_id, node_id);
CREATE INDEX idx_ip_profiles_fetched ON ip_profiles(fetched_at);
```

### 8.3 迁移与备份

- 迁移文件命名：`001_init.sql`、`002_add_distribution_pulls.sql`；只增不改。
- 启动迁移前：`VACUUM INTO '<data>/backups/pre-migrate-<version>.db'`。
- 备份包：数据库 + 报告 + 设置；默认不含导出目录与真实凭据。
- 恢复：校验 schema 版本与来源平台；跨平台恢复允许，定时任务按本机时区重算。

---

## 9. 本地开发

### 9.1 前置

- Node.js 22 LTS、pnpm 9+、Go 1.24+、Git；
- macOS：Xcode Command Line Tools；Windows：无需 Visual Studio（纯 Go + 预编译 Electron）；Linux 不在本期，不需要准备；
- 不需要 Python。

### 9.2 首次启动

```bash
corepack enable
pnpm install
(cd engine && go mod download)
node scripts/fetch_mihomo.mjs --target dev
pnpm dev
```

`pnpm dev` 并行启动：

1. `frontend`：Vite dev server（5173）；
2. `engine`：`go run ./cmd/ipcheck-engine --dev --port 8787`；
3. `desktop`：Electron，加载 `http://localhost:5173`。

开发态使用固定令牌 `dev-token`，数据目录 `.dev-data/`（已 gitignore）。

### 9.3 环境变量

| 变量 | 作用 | 默认 |
| --- | --- | --- |
| `IPCHECK_DEV` | 开发模式 | `0` |
| `IPCHECK_TOKEN` | API 令牌 | 生产必填；开发 `dev-token` |
| `IPCHECK_DATA_DIR` | 数据目录 | 平台默认路径 |
| `IPCHECK_LOG_LEVEL` | 日志级别 | `info` |
| `IPCHECK_MIHOMO_PATH` | mihomo 路径 | `runtime/mihomo/<os>-<arch>` |
| `IPCHECK_HTTP_TIMEOUT` | 单请求超时 | `10s` |
| `IPCHECK_MAX_NODE_CONCURRENCY` | 节点并发 | `4` |

### 9.4 夹具与桩

- 订阅夹具：`engine/testdata/subscriptions/sample.yaml`（覆盖 ss / vmess / trojan / hysteria2 与畸形样本）。
- fake mihomo：`engine/testdata/fake-mihomo`，实现最小 SOCKS5 直连，用于 CI 与本地无真实节点时跑通链路。
- AI / 流媒体：`httptest` 本地服务，按路径返回 200 / 403 / 451 / 超时。
- 真实节点回归：每周一次，手工触发，不進 CI。

### 9.5 调试

- Go：`dlv debug ./cmd/ipcheck-engine -- --dev --port 8787`；VS Code `launch.json` 连 2345。
- Electron：`electron --inspect=9229`；主进程断点用 VS Code attach。
- 渲染层：DevTools；React DevTools。
- 日志：`<data>/logs/engine.log`、`<logs>/desktop.log`；`ipcheck-engine doctor` 先跑一遍。
- 网络：引擎内记录每个请求的状态码、耗时、错误类；不要在 UI 里拼日志。

### 9.6 常见问题

| 现象 | 原因 | 处理 |
| --- | --- | --- |
| 8787 被占用 | 上次引擎没退 | `lsof -i :8787` / `netstat -ano` 后清理；开发态可换端口 |
| mihomo 启动失败 | 无执行位 / 路径错 / 配置非法 | `ipcheck-engine doctor`；`mihomo -t -f <cfg>` |
| 中文路径启动失败 | 临时配置路径含中文 | 配置写 `runtime/` 下 ASCII 子目录 |
| Windows 闪黑窗 | spawn 未隐藏 | `windowsHide: true` |
| macOS 拦截本地二进制 | 下载物带 quarantine | 开发构建不走下载；发布走签名公证 |
| Go 交叉编译产物跑不起来 | 开了 CGO | `CGO_ENABLED=0` |
| SSE 频繁断 | 代理/休眠/心跳缺失 | 检查 heartbeat 与重连；不要用原生 EventSource |

---

## 10. 测试

### 10.1 分层

| 层 | 工具 | 覆盖 |
| --- | --- | --- |
| Go 单元 | `go test` | 解析、评分、导出、端口池、脱敏、错误码 |
| Go 集成 | `httptest` + 临时 SQLite | API、任务、SSE、mihomo 桩 |
| Go 模糊 | `go test -fuzz` | 订阅解析、YAML |
| 前端单元 | Vitest + Testing Library | 组件、hooks、格式化 |
| 前端可访问性 | axe-core | 页面与关键组件 |
| E2E | Playwright Electron | 导入 → 检查 → 报告 → 推荐 → 导出 → 退出 |
| 视觉回归 | Playwright 截图 | 93 屏 × 明暗 × 双平台 |
| 性能 | 基准脚本 | 启动、检查耗时、内存 |

### 10.2 Go 测试要求

- 解析器：每种协议正样本 / 畸形样本 / 边界样本；fuzz 至少 30 秒无 crash。
- 评分：golden 文件，输入固定结果集，输出分数与拆解逐字段比对。
- 端口池：并发 100 次 Acquire，无重复；占满时返回 `ErrNoPort`。
- 进程：启动失败、启动超时、强杀、退出清理；用 fake mihomo 断言无孤儿。
- API：令牌缺失 / 错误 / Host 伪造 / CORS 预检；SSE 断线补发。
- 竞态：`go test -race ./...` 必须绿。

### 10.3 E2E 场景

1. 首次启动 → 三步引导 → 导入夹具 → 跑 3 节点 → 推荐 → 导出；
2. 任务中止 → 报告分母为实际完成数；
3. 引擎崩溃 → 壳提示 → 自动重启 → 任务可重新发起；
4. 断线 → 提示条 → 恢复后重连；
5. 内核校验失败 → 降级只读 → 数据可浏览；
6. 退出 → 无残留进程 / 端口。

### 10.4 视觉回归

- 基线：`06-设计交付/stitch/screens/` 的 93 屏；每屏明暗两态。
- 双平台分别建基线；字体差异允许 1–2px 行高偏差，布局溢出/截断直接失败。
- 阈值：像素差异 ≤0.1%；动态区域（时间、随机 IP）做遮罩。
- 新增页面/状态必须同时提基线，否则 CI 失败。

### 10.5 CI 门槛

- `gofmt -l`、`go vet`、`golangci-lint`、`go test -race`；
- `pnpm lint`、`pnpm typecheck`、Vitest；
- OpenAPI 生成物无 drift；
- 双平台打包 + 冒烟；
- 视觉回归（可 nightly，合并前至少跑主路径）。

---

## 11. 构建与发布

### 11.1 Go 交叉编译

```bash
# engine/（Linux 不在本期，不构建 linux）
for target in "darwin arm64" "darwin amd64" "windows amd64"; do
  set -- $target
  ext=""
  [ "$1" = "windows" ] && ext=".exe"
  CGO_ENABLED=0 GOOS=$1 GOARCH=$2 go build -trimpath \
    -ldflags "-s -w -X main.version=$VERSION" \
    -o "../build/engine/$1-$2/ipcheck-engine$ext" ./cmd/ipcheck-engine
done
```

- 只用 `CGO_ENABLED=0`；引入 CGO 需单独评审。
- 版本注入 `main.version`；`--version` 输出与 `VERSION` 一致。
- 产物校验 `shasum -a 256`，随安装包提供。

### 11.2 Electron 打包

```yaml
# electron-builder 关键项
extraResources:
  - from: "build/engine"
    to: "engine"
  - from: "build/mihomo"
    to: "mihomo"
mac:
  target: [dmg, zip]
  hardenedRuntime: true
win:
  target: [nsis]
nsis:
  oneClick: true
  perMachine: false
```

- 引擎与 mihomo 都打进 `resources/`；运行时用 `process.resourcesPath` 解析。
- macOS 逐文件签名（引擎、mihomo、所有 Mach-O）；Windows 签 exe/dll；Linux 不在本期。
- 自动更新按平台生成清单，不写死 `.dmg`。

### 11.3 产物

| 平台 | 产物 |
| --- | --- |
| macOS | `IPCheck-<ver>-mac-arm64.dmg`、`-mac-x64.dmg`、zip |
| Windows | `IPCheck-Setup-<ver>-x64.exe` |

Linux 产物（AppImage / deb）本期不产出（D-03）。

每个产物配 `.sha256`；发布页提供 `SHA256SUMS`。

### 11.4 发布检查

1. `VERSION`、`CHANGELOG.md` 更新；
2. tag 触发 CI，双平台产物全部由 CI 出；
3. `spctl` / `signtool` / `SHA256SUMS` 校验；
4. 双平台冒烟（§10.3）；
5. beta 渠道 24 小时；
6. stable 清单切换 + 发布说明；
7. 归档日志、回执、校验和。

---

## 12. 编码规范

### 12.1 Go

- `gofmt` + `go vet` + `golangci-lint`；CI 不绿不合并。
- 错误用 `%w` 包装；对外错误映射到稳定 code；不把底层错误直接吐给 UI。
- `context.Context` 作为第一个参数；所有网络/进程调用必须可取消。
- 不在库代码里 `panic`；`main` 只做装配。
- 接口定义在消费方；不要为「可能复用」提前抽象。
- 日志用 `slog`，字段带 `task_id` / `node_id`；禁止打印密码、令牌、完整订阅 URL。
- 表驱动测试；解析器加 fuzz；并发代码必须跑 `-race`。

### 12.2 TypeScript / React

- `strict: true`；禁止 `any`，边界用 zod 校验。
- 组件只通过 props 通信；不直接读全局单例。
- 样式只用 token 变量；禁止散落十六进制色值。
- 可访问性属性与组件同写，不后补；交互元素必须是 `button` / `a`，不用 `div onClick`。
- 测试 id 用 `data-testid`，不拿文案当选择器（文案会改）。

### 12.3 契约与 Git

- OpenAPI 先行；接口变更 PR 必须含契约、生成物、测试。
- Conventional Commits：`feat:`、`fix:`、`refactor:`、`docs:`、`test:`、`chore:`。
- PR 模板：改了什么、怎么验证、截图（UI）、风险、回滚。
- 不提交密钥、证书、真实订阅、节点密码；`.dev-data/`、`build/`、`release/` 进 gitignore。
- 架构决策写 `docs/adr/NNNN-title.md`，一页说清背景、选项、结论、代价。

---

## 13. 里程碑与任务拆解

### 13.1 里程碑

| 阶段 | 交付 | 验收 | 粗估 |
| --- | --- | --- | --- |
| M0 脚手架 | monorepo、CI、lint、OpenAPI 骨架、Electron 空窗、Go `/healthz` | 双平台 CI 绿；`pnpm dev` 一条命令起三进程 | 1 周 |
| M1 引擎骨架 | API/SSE、鉴权、SQLite/迁移、mihomo supervisor、CLI、doctor | 桩节点跑通「启动监听 → 出口 IP → 回收」；`/healthz` ≤1s | 2–3 周 |
| M2 检查链路 | 解析、AI、流媒体、纯度、测速、评分、导出、调度 | 49 节点夹具跑通；150 条验收标准映射；golden 通过 | 4–6 周 |
| M3 设计系统与壳 | tokens、20+ 组件、93 屏明暗、Electron 壳、托盘、`app://` | 组件画廊通过走查；主路径双平台可点 | 3–4 周 |
| M4 联调 | SSE、任务中止、错误态、报告、推荐、导出 | 6 条 E2E 全过；无残留进程 | 2 周 |
| M5 打包 | 双平台安装包、签名、更新清单、冒烟 | 安装即用；N-1 升级成功 | 2 周 |
| M6 加固 | 安全、性能、无障碍、视觉回归 | A11y 无新增严重项；内存/启动达标 | 1–2 周 |

单人顺序约 10–14 周；两人并行（引擎 / 界面分线）约 6–8 周；另加 20–30% 缓冲。Linux 不在本期，未计入工期。

### 13.2 并行拆解

| 轨道 | 负责 | 依赖 |
| --- | --- | --- |
| 引擎 | 解析、检查、mihomo、评分、导出、调度 | 契约、夹具 |
| 壳 | 窗口、托盘、引擎看护、协议、更新 | 引擎健康接口 |
| 设计系统 | tokens、组件、93 屏 | 设计交付 |
| 联调/测试 | E2E、视觉回归、冒烟 | 三条轨道产出 |

周节奏：周一对齐契约与阻塞；周三中期演示；周五合并 + 回归。跨轨道接口变更必须提前一天在 `#ipcheck-dev` 说明。

---

## 14. 风险与待决

### 14.1 风险

| 风险 | 影响 | 缓解 |
| --- | --- | --- |
| 订阅协议差异 | 解析失败/节点不可用 | 真实样本 + fuzz；失败给行号与原因 |
| Cloudflare / TLS 指纹 | AI 检查误判 | 浏览器头 + uTLS 兜底；状态区分「区域受限」与「风控」 |
| mihomo 端口竞态/孤儿 | 检查失败、残留进程 | 探测 + 重试；进程组/Job；启动清理 |
| 纯 Go SQLite 性能 | 历史查询变慢 | WAL + 单写连接；必要时换 mattn（CGO） |
| 设计还原偏差 | 93 屏走查不过 | token 单源 + 视觉回归 + 双平台基线 |
| 字体授权（D-12） | Windows 包被法务拦截 / 下架 | 发布前取得授权或确认许可；否则 Windows 改用可分发字体 |
| Windows 杀软 | 安装/启动被拦 | 签名、提交误报、发布说明；Go 比 Python 误报面小，但 mihomo 仍可能被标记 |
| SSE 断线 | 进度丢失 | heartbeat + Last-Event-ID 补发 + 重连 |
| 时区/cron | 定时任务不触发 | 内置 tzdata；启动补跑一次 |
| 视觉基线维护成本 | 93×2×3 截图 | 只对主路径合并前跑，全量 nightly |

### 14.2 决策与待办

| 编号 | 事项 | 状态 / 影响 |
| --- | --- | --- |
| D-11 | 标题栏：不保留 macOS 交通灯 | **已定**；Windows 系统控件，macOS 原生红绿灯 |
| D-12 | SF Pro / SF Mono 随包内置 | **已定**；发布前确认 Apple 字体授权 |
| D-03 | Linux 官方支持范围 | **已定：本期不做**；测试矩阵只保留 macOS / Windows |
| D-02 | Windows 签名方式 | 待定；发布门槛 |
| D-04 | 更新托管 | 待定；下载体验 |

### 14.3 ADR

- `ADR-0001` 壳层选 Electron（理由：设计系统是 HTML/CSS + 双平台 Chromium 一致性）。
- `ADR-0002` 引擎选 Go sidecar（理由：单二进制、并发、mihomo 同源、uTLS）。
- `ADR-0003` `app://` + Bearer 令牌（理由：不加载远程页面、令牌不进 URL）。
- `ADR-0004` SQLite + modernc（理由：无 CGO、交叉编译简单）。
- `ADR-0005` React + headless 组件，不用 AntD（理由：设计交付明确禁止 Web Admin 风格）。
- `ADR-0006` OpenAPI 作为契约单一来源（理由：Go/TS 双端防漂移）。

---

## 附录 A：环境变量

| 变量 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `IPCHECK_DEV` | bool | false | 开发模式；放宽 CORS，固定令牌 |
| `IPCHECK_TOKEN` | string | — | 生产必填；开发 `dev-token` |
| `IPCHECK_DATA_DIR` | path | 平台默认 | 数据目录 |
| `IPCHECK_LOG_LEVEL` | string | info | debug / info / warn / error |
| `IPCHECK_MIHOMO_PATH` | path | 内置 | 覆盖 mihomo 路径 |
| `IPCHECK_HTTP_TIMEOUT` | duration | 10s | 单请求超时 |
| `IPCHECK_MAX_NODE_CONCURRENCY` | int | 4 | 节点并发 |
| `IPCHECK_PORT` | int | 0 | 仅开发/CLI 固定端口 |

## 附录 B：API 示例

创建任务：

```http
POST /api/v1/tasks
Authorization: Bearer <token>
Content-Type: application/json
Idempotency-Key: 3f6c2b1e

{
  "subscriptionIds": ["sub_01"],
  "nodeIds": [],
  "checks": ["exit_ip", "ai", "streaming", "purity"],
  "mode": "incremental",
  "speedTest": null
}
```

响应：

```json
{
  "id": "task_01",
  "status": "queued",
  "total": 49,
  "createdAt": "2026-11-04T02:20:00+08:00"
}
```

错误：

```json
{
  "error": {
    "code": "TASK_RUNNING",
    "message": "已有检查任务在运行",
    "details": { "taskId": "task_00" }
  }
}
```

## 附录 C：DDL 节选

```sql
CREATE TABLE runs (
  id TEXT PRIMARY KEY,
  scope_json TEXT NOT NULL,
  checks_json TEXT NOT NULL,
  mode TEXT NOT NULL,
  status TEXT NOT NULL,
  started_at TEXT,
  finished_at TEXT,
  stats_json TEXT
);

CREATE TABLE node_results (
  id TEXT PRIMARY KEY,
  run_id TEXT NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  node_id TEXT NOT NULL REFERENCES nodes(id),
  status TEXT NOT NULL,
  latency_ms INTEGER,
  exit_ip TEXT,
  purity_score INTEGER,
  ai_json TEXT,
  streaming_json TEXT,
  evidence_json TEXT
);

CREATE TABLE settings (
  key TEXT PRIMARY KEY,
  value_json TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
```

## 附录 D：常用命令

```bash
# 开发
pnpm dev
(cd engine && go run ./cmd/ipcheck-engine --dev --port 8787)
pnpm --dir frontend dev

# 测试
(cd engine && go test ./... -race)
(cd engine && go test -fuzz=FuzzParseSubscription -fuzztime=30s)
pnpm test
pnpm e2e

# 构建
node scripts/build_engine.mjs --target mac-arm64
node scripts/fetch_mihomo.mjs --target mac-arm64
pnpm --dir desktop exec electron-builder --mac --arm64

# 排障
(cd engine && go run ./cmd/ipcheck-engine doctor)
lsof -i :8787
```

## 附录 E：提交前检查

- [ ] `gofmt` / `go vet` / `golangci-lint` 通过
- [ ] `go test -race ./...` 通过
- [ ] `pnpm lint` / `pnpm typecheck` / `pnpm test` 通过
- [ ] OpenAPI 生成物已更新，无 drift
- [ ] 新增 UI 有明暗两态与 768 宽截图
- [ ] 新增状态有加载 / 空 / 失败兜底
- [ ] 日志无密码、令牌、完整订阅 URL
- [ ] 退出后无残留进程 / 端口
- [ ] PR 描述含验证步骤与风险
