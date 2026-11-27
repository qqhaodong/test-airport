# IP 节点批量检测方案

> 目标文件：`/Users/quhao/Desktop/CatNet.yaml`（49 个 ss 节点，服务器为域名）
> 运行环境：macOS 本机 + 独立 mihomo 实例
> 数据源：仅免费接口
> 检查范围：Google / ChatGPT / Claude / Gemini + Netflix / Disney+ / YouTube Premium + IP 纯净度
> 版本：v1.0（2026-10-29）

---

## 1. 背景与目标

`CatNet.yaml` 的 49 个节点全部是域名形式（`catnet-hk.kunlun04dns.com`、`catnet-us.kunlun04dns.com` 等），端口 `28001–28048`，共用同一密码。因此：

- **"IP" 只能在测试时通过 API 现拿**，即每个节点的**出口 IP**；
- 出口 IP 会随节点轮换而变化，必须记录每次结果并检测漂移；
- 判断一个节点好不好，不能只看通不通，要看「AI 服务地区是否支持 + 延迟 + IP 是否被标记为机房/代理」。

本方案交付一个命令行工具，批量完成上述检查，并把出口 IP、IP 画像、历次结果**全部落盘**，下次可直接复用缓存的 IP 画像，只重测变化部分。

### 1.1 非目标

- 不做账号级解锁测试（Netflix/Disney+ 需登录 Cookie），只做**地区级可用性**；
- 不修改用户的 `CatNet.yaml`，不改动正在运行的 7890 端口实例；
- 不做代理协议本身的性能压测（带宽/丢包），只测握手与首字节延迟。

---

## 2. 关键假设与前置条件

| 项 | 说明 |
|---|---|
| 代理内核 | 需 **mihomo**（Clash.Meta），因为要用 `listeners` 做「一节点一端口」。原版 Clash Premium 不支持 |
| 安装 | `brew install mihomo`，二进制路径可配置 |
| 端口占用 | 测试实例用 `17890`（mixed）+ `19090`（controller），listener 从 `20001` 起顺延；启动前检测占用，冲突则自动后移 |
| YAML 兼容 | 若节点 `server` 本身是 IP（其他订阅文件），直接使用，不再解析出口 IP |
| 密码安全 | 测试配置含密码，写临时文件时权限 `600`，进程退出时 `finally` 删除 |
| 出口 IP 语义 | 通过代理请求 IP 探测接口得到的公网地址，未必等于 `server` 字段 |

---

## 3. 总体架构

```
CatNet.yaml
    │ ① 解析 proxies（name/type/server/port）+ 计算节点指纹
    ▼
节点清单 ──► ② 生成 mihomo 测试配置（listeners 一节点一端口）
    │              │
    │              ▼
    │        ③ 启动独立 mihomo 实例（17890/19090）
    │              │
    │              ▼
    │        ④ 本地 TCP 预探测（server:port 直连，剔除死节点）
    │              │
    │              ▼
    │        ⑤ 出口 IP 探测（经各节点端口，走 API）
    │              │
    │              ├──► cache/nodes.json       节点 → 出口 IP + 漂移历史
    │              ▼
    │        ⑥ IP 画像（ASN/国家/机房/VPN/黑名单）
    │              │
    │              ├──► cache/ip_profile.json  IP → 画像（TTL 7 天，跨轮复用）
    │              ▼
    │        ⑦ 并行检查
    │              ├── 服务矩阵：Google / ChatGPT / Claude / Gemini
    │              ├── 流媒体：Netflix / Disney+ / YouTube Premium
    │              └── 纯净度评分（IPPure 类，0–100）
    │              ▼
    │        ⑧ 报告（Markdown / CSV / HTML）+ SQLite 历史 + 两次 diff
    ▼
（不修改原文件）
```

---

## 4. 模块设计

### 4.1 配置解析与节点指纹

- 用 `PyYAML.safe_load` 读取，仅取 `proxies` 数组；`proxy-groups`、`rules`、`dns` 不参与解析。
- 字段抽取：`name`、`type`、`server`、`port`；对 `ss` 额外保留 `cipher`（生成测试配置时原样拷贝，不落库）。
- **节点指纹**：`node_id = sha1(f"{type}|{server}|{port}")[:12]`。
  用 `server:port` 而不是 `name` 做键——订阅更新时节点会改名（"香港 01 专线" → "香港 01"），但底层服务器端口一般不变，指纹稳定才能做历史对比。
- 跳过本地回环节点（如 `防失联 catnetfabu.com` → `127.0.0.1:80`），标记 `SKIPPED_LOCAL`。
- 输出：`[{node_id, name, type, server, port}]`。

### 4.2 测试代理工厂（核心）

复制原 YAML 的 `proxies` 与 `dns` 段（保留 `proxy-server-nameserver`，因为这些域名在国内可能被污染，需要原配置的 DoH 解析），生成测试配置：

```yaml
mixed-port: 17890
external-controller: 127.0.0.1:19090
log-level: warning
dns: { ...原样拷贝... }
proxies: [ ...原样拷贝... ]
listeners:
  - {name: t01, type: mixed, port: 20001, proxy: '🇭🇰 香港 01 专线'}
  - {name: t02, type: mixed, port: 20002, proxy: '🇭🇰 香港 02 专线'}
  # ... 每个可用节点一条
```

- `listeners[].proxy` 强制该端口走指定节点，**绕过 rules**，互不干扰，可并发。
- 启动后轮询 `GET http://127.0.0.1:19090/version` 直到就绪（超时 15s）。
- 所有请求用 `socks5h://127.0.0.1:200XX`（`h` = 远程 DNS，域名交给出口节点解析），避免本地 DNS 干扰。
- 实例生命周期由工具管理：`try/finally` 中 `terminate` + 删除临时配置。
- **兜底方案**（未安装 mihomo 时）：通过原实例的 `external-controller` 切换选择组，串行测试；报告标注"非并发模式"，且需用户确认不会打断当前上网。

### 4.3 出口 IP 探测与缓存

按优先级链式尝试，任一成功即停止：

| 顺序 | 端点 | 拿到什么 |
|---|---|---|
| 1 | `http://ip-api.com/json/?fields=status,country,countryCode,city,isp,org,as,asname,mobile,proxy,hosting,query` | 出口 IP + 国家 + ASN + 机房/代理标记（一次拿全，免费 45 次/分） |
| 2 | `https://www.cloudflare.com/cdn-cgi/trace` | `ip=`、`loc=`、`colo=`、`warp=` |
| 3 | `https://api.ipify.org?format=json` | 仅 IP |

- 超时 8s，失败重试 1 次；三项全失败记 `IP_UNKNOWN`，该节点仍继续测服务（用 trace 判定），纯净度跳过。
- 写入 `cache/nodes.json`，键为 `node_id`，并维护 `history`：本次 IP ≠ 上次 IP 时记为一次漂移，报告里高亮。

### 4.4 IP 画像与纯净度

**逐 IP 缓存**（`cache/ip_profile.json`，TTL 7 天）；同一 IP 被多个节点共享时只查一次。

#### 数据源（全部免费）

| 维度 | 接口 | 字段 / 判定 |
|---|---|---|
| 机房 / 移动网络 / 代理标记 | `ip-api.com/batch`（POST，≤100 IP/次，15 次/分） | `hosting`、`proxy`、`mobile`、`as`、`org` |
| VPN / Proxy / Tor / 滥用者 | `https://api.ipapi.is/?q={ip}` | `is_datacenter`、`is_vpn`、`is_proxy`、`is_tor`、`is_abuser`、`asn`、`location` |
| Tor 出口名单 | `https://check.torproject.org/torbulkexitlist` | 每日下载一次，缓存 `cache/tor_exits.txt` |
| DNSBL 黑名单 | `zen.spamhaus.org`、`bl.spamcop.net`、`dnsbl.dronebl.org` | 反向 IP + 域名做 A 查询，返回 `127.0.0.x` 即命中 |
| 国家一致性（原生性） | 上述三者交叉比对 | trace `loc` vs GeoIP `countryCode` vs ASN 注册国 |

#### DNSBL 注意

- Spamhaus 拒绝公共解析器：若返回 `127.255.255.252/254`，判定为**"查询被拒"**，绝不能算作被拉黑（否则 49 个节点全员误报）。
- 用系统解析器（`192.168.x.1` 或运营商 DNS）查询；DNSBL 查询本身不经过代理。
- 超时 3s，失败标 `DNSBL_UNAVAILABLE`，评分时该维度跳过而不是扣分。

#### 评分模型（0–100，IPPure 同量纲）

| 扣分项 | 分值 | 说明 |
|---|---|---|
| 基线 | 100 | |
| 机房 ASN（`hosting` / `is_datacenter`） | −45 | 机房 IP 被判风控的首要原因 |
| 代理 / VPN 标记（`proxy` / `is_vpn` / `is_proxy`） | −30 | 与上一项可叠加；代理标记是最重的信号 |
| Tor 出口 | −70 | 基本等于不可用 |
| 滥用记录（`is_abuser`） | −20 | |
| 每条 DNSBL 命中 | −10 | 最多 −30 |
| 国家不一致（`loc` ≠ GeoIP 国家） | −15 | 影响"原生 IP"判断 |

- 下限 0，上限 100。
- 等级：`≥90 极净 / 70–89 干净 / 40–69 一般 / <40 高风控`。
- 附加标签（不影响分数）：`mobile`/`broadband` 标"住宅类型"，这类 IP 在 AI 服务上通常更稳。
- **流媒体可用性不计入纯净度分**，单列展示，避免两个概念混在一起。

### 4.5 服务可用性矩阵

每项采样 **3 次取中位数**，记录延迟与抖动；判定分状态而不是布尔。

| 服务 | 探测端点 | 判定规则 |
|---|---|---|
| 基础连通 | `https://www.cloudflare.com/cdn-cgi/trace` | 200 且含 `ip=` → 通 |
| Google | `https://www.gstatic.com/generate_204` | 204 → `OK`；TTFB 作为延迟基准 |
| ChatGPT | `https://api.openai.com/v1/models` | 401 → `OK`（网络通，未带 key）；403 且 body 含 `unsupported_country` → `REGION_BLOCKED` |
| ChatGPT（辅助） | `https://chatgpt.com/cdn-cgi/trace` | 200 且 `loc` 可取 → 补充地区信息 |
| Claude | `https://api.anthropic.com/v1/messages`（GET） | 401 → `OK`；403 → `REGION_BLOCKED` |
| Claude（辅助） | `https://claude.ai/` | 200 → 页面可用；403 → 区域受限 |
| Gemini | `https://generativelanguage.googleapis.com/$discovery/rest?version=v1beta` | 200 → API 可达 |
| Gemini（辅助） | `https://gemini.google.com/app` | 200 → 产品可用；跳转 faq/403 → `REGION_BLOCKED` |

**统一状态枚举**：

| 状态 | 含义 |
|---|---|
| `OK` | 可用 |
| `REGION_BLOCKED` | 网络通，服务按地区拒绝（HK 节点在三家 AI 服务上大概率如此） |
| `BLOCKED` | Cloudflare 风控/机器人检测拒绝，`BLOCKED(?)` 表示需人工复核 |
| `TIMEOUT` | 连接或读超时 |
| `TLS_FAIL` | TLS 握手失败（中间人/证书劫持） |
| `DNS_FAIL` | 域名解析失败 |

请求头统一伪装常规浏览器（固定 `UA`、`Accept`、`Accept-Language`），减少无意义 403。

> 关键价值：HK 节点延迟可能只有 30ms，但 ChatGPT/Claude/Gemini 全是 `REGION_BLOCKED`。只看 ping 会误判，这份矩阵才是选节点依据。

### 4.6 流媒体检测（地区级）

不登录、不带 Cookie，只判断"该 IP 所在地区是否支持"，结果标注"地区级"。

| 服务 | 探测端点 | 判定 |
|---|---|---|
| Netflix 地区 | `https://www.netflix.com/title/81215567` | 200 且 HTML 含 `"requestCountry":{"id":"XX"` → 取地区；302 → `/not-available` → 不可用 |
| Netflix 解锁度 | 自制剧 `81215567` + 非自制剧 `70143836` 各请求一次 | 两者均 200 → `全解锁(疑似)`；仅自制 200 → `仅自制`；均失败 → `不可用` |
| Disney+ | `https://www.disneyplus.com/` | 302 → `/unavailable` → 不可用；否则从落地页取地区 |
| YouTube Premium | `https://www.youtube.com/premium` | 200 且页面含 `YouTube Premium` 文案 → 支持；否则不支持 |
| YouTube 地区 | `https://www.youtube.com/` | 解析 `"GL":"XX"` 得地区 |

- 所有判定规则上线前用已知节点校准一次，常量集中放在 `checks/streaming.py` 顶部，便于调整。
- 端点若改版，状态降级为 `UNKNOWN` 而不是报错中断。

### 4.7 报告与历史

**三种产物**：

1. **Markdown**（默认，人看）：按国家分组，按综合分排序；
2. **CSV**（Excel 排序筛选）；
3. **HTML**（单页，颜色标记状态，可分享）。

**报告列**：

| 节点 | 出口 IP | 地区 | ASN | Google | ChatGPT | Claude | Gemini | Netflix | Disney+ | YT Premium | 纯净分 | 等级 | IP 漂移 |
|---|---|---|---|---|---|---|---|---|---|---|---|---|---|
| 🇺🇸 美国 01 专线 | 203.0.113.7 | US | AS15169 | 182ms | OK 210ms | OK 240ms | OK 260ms | 全解锁 | 支持 | 支持 | 72 | 干净 | 否 |
| 🇭🇰 香港 01 专线 | 198.51.100.2 | HK | AS9293 | 35ms | REGION_BLOCKED | REGION_BLOCKED | REGION_BLOCKED | 全解锁 | 不支持 | 支持 | 38 | 高风控 | 是 ↑ |

**SQLite 历史**（`data/check.db`）：

```sql
CREATE TABLE runs (
  id            INTEGER PRIMARY KEY,
  started_at    TEXT NOT NULL,
  finished_at   TEXT,
  config_file   TEXT,
  node_count    INTEGER,
  mode          TEXT              -- full / cached
);

CREATE TABLE node_results (
  run_id        INTEGER REFERENCES runs(id),
  node_id       TEXT NOT NULL,
  node_name     TEXT,
  server        TEXT,
  port          INTEGER,
  exit_ip       TEXT,
  ip_changed    INTEGER,          -- 0/1
  google_ms     INTEGER,
  google_status TEXT,
  chatgpt_status TEXT, chatgpt_ms INTEGER,
  claude_status  TEXT, claude_ms  INTEGER,
  gemini_status  TEXT, gemini_ms  INTEGER,
  netflix_status TEXT,
  disney_status  TEXT,
  ytpremium_status TEXT,
  asn           TEXT,
  as_org        TEXT,
  country       TEXT,
  ip_type       TEXT,             -- datacenter / mobile / broadband
  is_vpn        INTEGER,
  is_proxy      INTEGER,
  is_tor        INTEGER,
  dnsbl_hits    TEXT,             -- 逗号分隔
  purity_score  INTEGER,
  purity_grade  TEXT,
  error         TEXT,
  PRIMARY KEY (run_id, node_id)
);
```

`ipcheck diff --since <日期>` 输出：新增可用、掉出可用、延迟恶化 >30%、IP 漂移、纯净分下降 ≥10 的节点。

---

## 5. 本地缓存（"下次批量检查"的核心）

| 文件 | 内容 | TTL | 复用方式 |
|---|---|---|---|
| `cache/nodes.json` | 节点指纹 → 出口 IP、地区、首次/最近发现时间、漂移历史 | 无（每次都刷新 IP） | 对比漂移；离线模式直接读 |
| `cache/ip_profile.json` | IP → ASN/国家/机房/VPN/Tor/滥用/DNSBL | 7 天 | 命中即跳过所有画像 API 调用 |
| `cache/tor_exits.txt` | Tor 出口 IP 集合 | 24 小时 | 每日自动更新 |
| `data/check.db` | 每次 run 的完整结果 | 永久 | diff、趋势 |
| `reports/*.md|csv|html` | 报告快照 | 永久 | 归档 |

**三种运行模式**：

| 模式 | 行为 | 适用场景 |
|---|---|---|
| `ipcheck run`（默认） | 重新探出口 IP（1 次请求/节点，很便宜），IP 画像命中缓存 | 日常批量检查 |
| `ipcheck run --cached` | 完全不联网，用缓存 IP + 画像重算报告 | 想省额度、离线复盘 |
| `ipcheck run --refresh` | 强制刷新 IP 与全部画像 | 订阅更新、怀疑数据过期 |

**复用判定**：画像缓存以 IP 为键，因此即使节点 IP 变了，旧画像仍保留；新 IP 才发起查询。这既满足"地址保存到本地方便下次检查"，又避免用过期数据下结论。

---

## 6. 并发、限速与容错

| 项 | 策略 |
|---|---|
| 节点并发 | 12 个 worker（信号量） |
| 单节点内 | 服务项并发，同一项 3 次采样串行 |
| 总请求量 | 49 节点 × 约 20 请求 ≈ 1000 次，预计 **2–3 分钟** |
| ip-api 批量 | 全部 IP 合并成 1–2 次批量请求，令牌桶 1 次/4s |
| ipapi.is | 串行，1 次/秒 |
| DNSBL | 本地解析，20 次/秒上限 |
| 超时 | 连接 5s，请求 8s；失败重试 1 次（指数退避 0.5s） |
| 单节点失败 | 捕获异常写入 `error`，不影响整批 |
| mihomo 崩溃 | 检测进程存活，重启一次；再失败则降级为串行模式 |

---

## 7. 安全

- 临时 mihomo 配置 `chmod 600`，退出即删；不写入报告、不写日志。
- 报告与数据库不存储 `password`、`cipher` 等凭据字段。
- 所有检查走代理，DNSBL 与 Tor 名单走直连（本地解析），不泄露节点信息给第三方。
- 不主动访问需要登录的接口，不携带任何账号凭据。

---

## 8. CLI 设计

```bash
# 全量检查，输出 Markdown + CSV
ipcheck run --config ~/Desktop/CatNet.yaml

# 只测美国和香港节点
ipcheck run --config ~/Desktop/CatNet.yaml --only US,HK

# 强制刷新所有缓存
ipcheck run --config ~/Desktop/CatNet.yaml --refresh

# 离线复盘（只用缓存，不联网）
ipcheck run --cached

# 查看缓存里的节点与 IP
ipcheck list

# 与昨天对比
ipcheck diff --since 2026-10-28

# 定时任务（可选）
ipcheck install-cron --at 09:00
```

产物目录：

```
ipcheck/
├─ ipcheck/                 # 源码
├─ config.yaml              # 默认配置（端点、阈值、权重、并发）
├─ cache/
├─ data/check.db
└─ reports/2026-10-29_2130.md|csv|html
```

---

## 9. 技术栈

| 用途 | 选择 | 理由 |
|---|---|---|
| 语言 | Python 3.11+ | DNSBL/异步/报表生态成熟，改规则快 |
| HTTP | `httpx[socks]` | 原生 SOCKS5h 支持，异步 |
| YAML | `PyYAML` | 标准 |
| 终端输出 | `rich` | 进度条与表格 |
| 存储 | JSON + SQLite（标准库） | 零部署 |
| DNSBL | `dnspython` | 可指定解析器 |
| 代理内核 | mihomo | `listeners` 一节点一端口 |

依赖仅 4 个第三方包，不引入数据库服务。

---

## 10. 实施计划与验收

| 阶段 | 内容 | 验收标准 |
|---|---|---|
| M1 | 解析 YAML、生成 mihomo 测试配置、启动/回收实例、TCP 预探测、出口 IP 探测、`nodes.json`、CLI 骨架 | 49 个有效节点全部拿到出口 IP 并落盘；不干扰 7890 实例 |
| M2 | 服务矩阵四家 + 状态分类 + 三次采样 | 报告正确区分 `REGION_BLOCKED` 与 `TIMEOUT`；HK 节点应显示区域受限 |
| M3 | IP 画像 + 纯净度评分 + 缓存 TTL | 每个 IP 有 0–100 分与等级；第二次运行命中缓存、API 调用显著减少 |
| M4 | 流媒体三项 + 三格式报告 + SQLite + `diff` | 报告含全部列；两次运行可对比出变化 |
| M5 | 定时任务 + HTML 报告打磨 | 每日 9 点自动出报告 |

---

## 11. 已知风险与限制

| 风险 | 影响 | 缓解 |
|---|---|---|
| Cloudflare 机器人检测 | ChatGPT/Claude 可能对正常可用节点返回 403 | 固定浏览器头；只把 `unsupported_country` 判为区域封锁，其余标 `BLOCKED(?)` |
| 免费 API 限速 | ip-api 45 次/分、批量 15 次/分 | 批量请求 + 7 天 IP 画像缓存 |
| Spamhaus 拒绝公共 DNS | 误判为被拉黑 | 识别 `127.255.255.x` 为"查询被拒"，该维度跳过 |
| 流媒体页面改版 | 判定失效 | 规则集中配置，失败降级 `UNKNOWN` 不中断 |
| 无 Cookie 检测 | 只能判断地区，不能判断账号能否播放 | 报告明确标注"地区级"，不夸大为"解锁" |
| 节点域名解析失败 | 无法建连 | 复用原 YAML 的 `proxy-server-nameserver`；测试实例 DNS 失败时回退系统解析 |
| 密码泄露 | 凭据外泄 | 临时文件 600、退出删除、报告不含凭据 |
| mihomo 版本差异 | `listeners` 字段不支持 | 启动前校验版本，失败降级串行模式并提示 |

---

## 12. 后续可扩展

- 增加 Hysteria2 / Trojan 节点解析（当前仅需 ss）；
- 增加测速（下载 10MB 文件算带宽）——与纯净度分开，避免拖慢批量检查；
- 增加 Web 面板（单页 HTML 读取 SQLite 生成趋势图）；
- 增加"节点推荐"：按 `AI 可用 + 延迟 < 300ms + 纯净分 ≥ 70` 自动排出前三名，并可直接生成精简 Clash 配置。
