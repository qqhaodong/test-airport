// Package store 提供本机 SQLite 持久化：迁移、订阅与节点仓储。
//
// 约定：
//   - 只使用 modernc.org/sqlite（纯 Go，无 cgo），数据库文件权限 0600。
//   - 迁移只向上、幂等：schema_migrations 记录已应用版本，重复打开不会重放。
//   - 节点凭据单独一列保存，任何查询都不把它带进对外结构体，避免误进日志/界面。
package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"ipcheck/engine/internal/cron"
	"ipcheck/engine/internal/subscription"
)

// ErrNotFound 表示目标记录不存在。
var ErrNotFound = errors.New("store: not found")

// ErrSubscriptionStale 表示刷新操作基于的快照已过期（订阅在刷新期间被并发修改）。
// CAS 保护检测到 revision 不匹配时返回此错误，调用方应丢弃旧刷新结果。
var ErrSubscriptionStale = errors.New("store: subscription stale")

// IsSanitizedPlaceholder 检测展示脱敏地址：路径段 /***、或任意查询参数值在
// URL 解码后恰好为 ***。不检测子串（如 prefix***suffix 是合法令牌）、不检测
// Base64 形式（如 Kioq）。导出供导入校验复用，避免新建/导入/重放漏掉占位符。
func IsSanitizedPlaceholder(urlStr string) bool {
	u, err := url.Parse(urlStr)
	if err != nil {
		// 解析失败当作合法 URL，由后端其他校验处理
		return false
	}
	if u.Path == "/***" {
		return true
	}
	for _, values := range u.Query() {
		for _, value := range values {
			if value == "***" {
				return true
			}
		}
	}
	return false
}

// Subscription 是订阅的对外表示（不含任何凭据）。
type Subscription struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Kind            string     `json:"kind"`
	URL             string     `json:"url,omitempty"`
	Enabled         bool       `json:"enabled"`
	NodeCount       int        `json:"nodeCount"`
	LastError       string     `json:"lastError,omitempty"`
	CreatedAt       time.Time  `json:"createdAt"`
	UpdatedAt       time.Time  `json:"updatedAt"`
	LastRefreshedAt *time.Time `json:"lastRefreshedAt,omitempty"`
	// UpdateCron 是该订阅的自动更新频率（五段式 Cron）；空串表示只手动更新。
	UpdateCron string `json:"updateCron,omitempty"`
	// NextUpdateAt 是下一次自动拉取时间（按系统时区计算，落库可跨重启）。
	NextUpdateAt *time.Time `json:"nextUpdateAt,omitempty"`
	// AutoCheck 表示「更新后自动检查」（表30 关联体检「是/否」）。
	AutoCheck bool `json:"autoCheck"`
	// Revision 是并发控制版本号（ENG-01/ENG-02）：每次写入递增，
	// 刷新写回与定时推进据此判定快照是否过期。不对外暴露（小写不参与 JSON）。
	revision int
}

// Node 是节点的对外表示。凭据不在此结构中，只以 HasCredential 表示是否存在。
type Node struct {
	ID             string `json:"id"`
	SubscriptionID string `json:"subscriptionId"`
	Name           string `json:"name"`
	Protocol       string `json:"protocol"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Transport      string `json:"transport,omitempty"`
	TLS            bool   `json:"tls"`
	HasCredential  bool   `json:"hasCredential"`
	// Region 是从节点名推导出的地区代码（HK / JP / US…），空表示未知。
	// 为什么读时推导而不是落库：订阅只给节点名，地区本来就是名字的属性；
	// 存一份副本会在改名/重新导入后变旧。推导是纯函数，读时算既省迁移也不漂移。
	// 「按地区」检查范围只认这个字段：空地区不会被任何地区选中。
	Region    string    `json:"region,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`

	// RuntimeConfigVersion 是这条节点已落库的规范运行配置结构版本；
	// 0 表示没有规范配置（旧数据，或本次解析没有生成）。规范配置原文（含密码、
	// UUID、SNI、REALITY、WS 头）**不进这个结构**，见 NodeRuntimeConfig。
	RuntimeConfigVersion int `json:"runtimeConfigVersion"`
	// ConfigState 说明规范配置的完整度：
	//   canonical  —— 有版本化规范配置，执行参数完整；
	//   incomplete —— 本次解析未能生成完整配置（字段级问题已在解析问题里报告）；
	//   legacy     —— 旧版本写入的数据，从未有过规范配置。
	// 只有 canonical 可以被当作「参数完整」；另外两种都必须显式要求重新拉取。
	ConfigState string `json:"configState"`
	// ConfigChangedAt 是规范配置修订最近一次**真的变化**的时刻；nil 表示
	// 没有可比较的修订（旧数据）。它用来判断「已有检查结果是不是跑在旧参数上」。
	ConfigChangedAt *time.Time `json:"configChangedAt,omitempty"`
	// NeedsRefresh 明确要求刷新订阅或重新导入才能拿到完整执行参数。
	// 它不做任何推导：旧数据缺 SNI/REALITY/WS 就是缺，不拿 host 顶 SNI。
	NeedsRefresh bool `json:"needsRefresh"`
	// RefreshReason 是给界面的固定说明，只描述缺什么、该做什么，不含参数值。
	RefreshReason string `json:"refreshReason,omitempty"`

	// rowID 是 nodes 表的 rowid：只做排序兜底，不对外暴露（小写字段不参与 JSON）。
	rowID int64
}

// NodeRecord 是写入用的节点（含凭据），只在仓储内部流转。
type NodeRecord struct {
	Name        string
	Protocol    string
	Host        string
	Port        int
	Transport   string
	TLS         bool
	Credential  string
	Fingerprint string

	// RuntimeConfig 是版本化规范运行配置的 JSON（含密码、UUID、SNI、REALITY
	// 公钥、WS 头、端口跳跃等执行参数）。与 Credential 同级：只写入、只在
	// NodeRuntimeConfig 内部读出，不进入任何对外结构、日志或错误信息。
	RuntimeConfig []byte
	// RuntimeConfigVersion 是该 JSON 的结构版本；有配置时必须 >= 1。
	RuntimeConfigVersion int
	// RuntimeConfigState 可显式指定 canonical / incomplete；留空按是否带配置推导。
	// legacy 是迁移默认值，不允许写入——那等于把新数据伪装成旧数据。
	RuntimeConfigState string
	// ConfigRevision 是带版本的规范配置身份哈希；有配置时必须非空，
	// 它决定 ConfigChangedAt 是否推进（修订没变就不该让旧结果过期）。
	ConfigRevision string
}

// NodeFilter 是节点列表的筛选条件。
type NodeFilter struct {
	Query          string
	Protocol       string
	SubscriptionID string
	Limit          int
	Offset         int
}

// Store 持有数据库连接。
type Store struct {
	db   *sql.DB
	path string
}

type migration struct {
	version int
	stmts   []string
}

var migrations = []migration{
	{
		version: 1,
		stmts: []string{
			`CREATE TABLE IF NOT EXISTS subscriptions (
				id TEXT PRIMARY KEY,
				name TEXT NOT NULL,
				kind TEXT NOT NULL,
				url TEXT NOT NULL DEFAULT '',
				enabled INTEGER NOT NULL DEFAULT 1,
				node_count INTEGER NOT NULL DEFAULT 0,
				last_error TEXT NOT NULL DEFAULT '',
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL,
				last_refreshed_at TEXT
			)`,
			`CREATE TABLE IF NOT EXISTS nodes (
				id TEXT PRIMARY KEY,
				subscription_id TEXT NOT NULL REFERENCES subscriptions(id) ON DELETE CASCADE,
				name TEXT NOT NULL,
				protocol TEXT NOT NULL,
				host TEXT NOT NULL,
				port INTEGER NOT NULL,
				transport TEXT NOT NULL DEFAULT '',
				tls INTEGER NOT NULL DEFAULT 0,
				credential TEXT NOT NULL DEFAULT '',
				fingerprint TEXT NOT NULL,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL,
				UNIQUE (subscription_id, fingerprint)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_nodes_subscription ON nodes(subscription_id)`,
			`CREATE INDEX IF NOT EXISTS idx_nodes_protocol ON nodes(protocol)`,
		},
	},
	{
		// v2：推荐门槛（全局唯一一份）、导出记录、分发拉取记录。
		version: 2,
		stmts: []string{
			`CREATE TABLE IF NOT EXISTS settings (
				key TEXT PRIMARY KEY,
				value TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
			`CREATE TABLE IF NOT EXISTS export_records (
				id TEXT PRIMARY KEY,
				created_at TEXT NOT NULL,
				template TEXT NOT NULL,
				node_count INTEGER NOT NULL,
				credential_mode TEXT NOT NULL,
				file_name TEXT NOT NULL,
				validated_at TEXT NOT NULL,
				node_ids TEXT NOT NULL DEFAULT '[]'
			)`,
			`CREATE INDEX IF NOT EXISTS idx_export_created ON export_records(created_at)`,
			`CREATE TABLE IF NOT EXISTS pull_records (
			id TEXT PRIMARY KEY,
			at TEXT NOT NULL,
			client TEXT NOT NULL,
			ip TEXT NOT NULL,
			template TEXT NOT NULL,
			status INTEGER NOT NULL,
			note TEXT NOT NULL
		)`,
			`CREATE INDEX IF NOT EXISTS idx_pull_at ON pull_records(at)`,
		},
	},
	{
		// v3（M4 attempt2 / rework1）：导出记录补齐「当时的口径」，让历史重建逐字可复现。
		// mixed_port / sort_by_score 是 review 指出的缺失字段；resolved_node_ids 固化
		// 实际写进 proxies 的节点顺序，避免重建时按「最近一次推荐分数」重新排序而漂移。
		// 三列都带默认值：v2 时期的历史记录自动回落到 7890 / 按综合分 / 空顺序，
		// 由 api 层按老口径处理，不伪造当时并不存在的参数。
		version: 3,
		stmts: []string{
			`ALTER TABLE export_records ADD COLUMN mixed_port INTEGER NOT NULL DEFAULT 7890`,
			`ALTER TABLE export_records ADD COLUMN sort_by_score INTEGER NOT NULL DEFAULT 1`,
			`ALTER TABLE export_records ADD COLUMN resolved_node_ids TEXT NOT NULL DEFAULT '[]'`,
		},
	},
	{
		// v4（M5）：定时任务持久化。
		//
		// 口径按 PRD 5.1.7（2）：执行频率是**五段式 Cron**（分 时 日 月 周），
		// 不是「每 N 分钟」，所以存 cron 原文而不是间隔；检查项与检查范围也必须落库，
		// 否则重启后触发出来的任务和用户配置的不是同一个。
		// next_run_at / last_* / misfire_merged 一并落库：调度是真实数据，
		// 重启后要能续跑、能说明「上次结果」和「合并了几次错过的触发」。
		version: 4,
		stmts: []string{
			`CREATE TABLE IF NOT EXISTS schedules (
				id TEXT PRIMARY KEY,
				name TEXT NOT NULL,
				enabled INTEGER NOT NULL DEFAULT 1,
				cron TEXT NOT NULL,
				check_items TEXT NOT NULL DEFAULT '[]',
				scope TEXT NOT NULL DEFAULT 'all',
				next_run_at TEXT NOT NULL,
				last_run_at TEXT,
				last_run_id TEXT,
				last_status TEXT,
				last_error TEXT,
				misfire_merged INTEGER NOT NULL DEFAULT 0,
				created_at TEXT NOT NULL,
				updated_at TEXT NOT NULL
			)`,
		},
	},
	{
		// v5（M5 attempt2）：待执行触发落库。
		//
		// v4 的队列只在内存里，而排队的同时已经把 next_run_at 推进并写库了：
		// 队列忙的时候重启进程，那次触发就彻底消失（既不在队列、也不会再被算作到期）。
		// pending_run_at 记「这条任务欠一次执行」，与 next_run_at 分两个字段表达两件事：
		// next_run_at 是下一次该跑的时刻，pending_run_at 是已经欠着还没跑。
		version: 5,
		stmts: []string{
			`ALTER TABLE schedules ADD COLUMN pending_run_at TEXT`,
		},
	},
	{
		// v6（托盘退出专项 attempt3 / rework2）：检查任务终态落库。
		//
		// 此前任务只在 Runner 内存（maxRetainedJobs=100），退出即丢——退出确认里
		// 「已完成的结果会保留」与真实行为不一致（重启实验 persisted=false）。
		// payload 保存完整 Job JSON（含逐节点结果），保证重启后读到的结构与
		// 内存任务完全一致；有界清理见 SaveCheckRun（只留最新 200 条）。
		version: 6,
		stmts: []string{
			`CREATE TABLE IF NOT EXISTS check_runs (
				id TEXT PRIMARY KEY,
				status TEXT NOT NULL,
				created_at TEXT NOT NULL,
				payload TEXT NOT NULL
			)`,
			`CREATE INDEX IF NOT EXISTS idx_check_runs_created ON check_runs(created_at)`,
		},
	},
	{
		// v7（设置调度与备份专项 attempt2 / rework1）：出口 IP 画像落库。
		//
		// 「IP 画像缓存有效期（ipCacheDays）」此前只被记录、没有运行时消费
		// （设置页如实标注 recordedOnly）。现在画像有了真实的消费路径：
		// 纯度检查完成后按出口 IP 落一条画像（是否命中 Tor 出口名单），
		// ipCacheDays 决定画像复用窗口——窗口内的后续检查直接复用已落库画像，
		// 跨重启依然生效。checked_at 用 UTC RFC3339Nano，与全库口径一致。
		version: 7,
		stmts: []string{
			`CREATE TABLE IF NOT EXISTS ip_profiles (
				ip TEXT PRIMARY KEY,
				tor_exit INTEGER NOT NULL DEFAULT 0,
				checked_at TEXT NOT NULL
			)`,
		},
	},
	{
		// v8（检查运行语义专项）：出口漂移基线。
		//
		// Word 5.2.2④ 要求「同一节点相邻两次检查」比对出口 IP。基线必须独立成表，
		// 而不是每次去解析 check_runs.payload 的 JSON：任务载荷是有界清理的
		// （只留最新 200 条），载荷里的 results 也不适合做「最近一次」查询。
		// 只记已完成检查的出口（run_id 指向来源任务），不存任何凭据。
		version: 8,
		stmts: []string{
			`CREATE TABLE IF NOT EXISTS node_exit_history (
				node_id TEXT NOT NULL,
				run_id TEXT NOT NULL,
				exit_ip TEXT NOT NULL,
				checked_at TEXT NOT NULL,
				PRIMARY KEY (node_id, run_id)
			)`,
			`CREATE INDEX IF NOT EXISTS idx_node_exit_lookup ON node_exit_history(node_id, checked_at DESC)`,
		},
	},
	{
		// v9（设置七页专项）：订阅自动更新调度。
		//
		// 表29 要求订阅列表显示更新频率/下次更新并支持「更新后自动检查」，
		// 表30 要求「订阅更新调度」与检查调度分两队列展示。此前订阅只有手动
		// 拉取，频率与下次时间无处可存——加三列把调度状态落库，跨重启仍在。
		version: 9,
		stmts: []string{
			`ALTER TABLE subscriptions ADD COLUMN update_cron TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE subscriptions ADD COLUMN next_update_at TEXT`,
			`ALTER TABLE subscriptions ADD COLUMN auto_check INTEGER NOT NULL DEFAULT 0`,
			`CREATE INDEX IF NOT EXISTS idx_subscriptions_next_update ON subscriptions(enabled, next_update_at)`,
		},
	},
	{
		// v10（调度并发专项 attempt4）：schedules 增加独立单调递增 version。
		//
		// v3 起 PATCH 的 CAS 用 updated_at 当凭据，但 updated_at 是业务时间戳，
		// 两次提交落在同一时钟粒度时凭据不变，CAS 会漏判并发提交。version 是
		// 纯递增计数器：每条写路径（含调度器 advance/trigger 与手动执行回写）
		// 都 +1，任何并发提交必然改变它。历史库经 ALTER TABLE 补列后从 0 起步，
		// 首次写回即进入 version 语义，无需数据迁移。
		version: 10,
		stmts: []string{
			`ALTER TABLE schedules ADD COLUMN version INTEGER NOT NULL DEFAULT 0`,
		},
	},
	{
		// v11（订阅兼容设计 B2 / §7.2-7.3）：节点规范运行配置与配置修订。
		//
		// 为什么另起私密列而不是塞进 credential：旧列只放得下一个「摘要凭据」
		// （ss 的 method:password、vmess/vless 的 uuid、trojan/hysteria2 的密码），
		// WS path 与 Host 头、SNI/ALPN、证书摘要与 client 指纹、REALITY 公钥与
		// short-id、Hysteria2 端口跳跃在旧结构里根本没有位置，生成内核配置时
		// 只能丢参数。规范配置是唯一完整的执行来源，与 credential 同级保护。
		//
		// 五个新列都带非空默认值，历史行经 ALTER 后自动落为
		// state='legacy'、version=0、json=''、revision=''、changed_at=NULL：
		// 这表示「这条旧数据没有规范配置」，而不是给它补一份假配置。旧数据已经
		// 丢掉的 SNI/REALITY/WS 参数无法从数据库推导恢复，只能靠刷新或重新导入。
		version: 11,
		stmts: []string{
			`ALTER TABLE nodes ADD COLUMN runtime_config_json TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE nodes ADD COLUMN runtime_config_version INTEGER NOT NULL DEFAULT 0`,
			`ALTER TABLE nodes ADD COLUMN runtime_config_state TEXT NOT NULL DEFAULT 'legacy'`,
			`ALTER TABLE nodes ADD COLUMN config_revision TEXT NOT NULL DEFAULT ''`,
			`ALTER TABLE nodes ADD COLUMN config_changed_at TEXT`,
		},
	},
	{
		// v12（首检请求幂等）：持久化检查创建请求键，以便超时重试跨引擎重启
		// 也能返回已经受理的任务，不再重复创建。
		version: 12,
		stmts: []string{
			`ALTER TABLE check_runs ADD COLUMN client_request_id TEXT NOT NULL DEFAULT ''`,
			`CREATE INDEX IF NOT EXISTS idx_check_runs_client_request_id ON check_runs(client_request_id)`,
		},
	},
	{
		version: 13,
		stmts: []string{`CREATE TABLE subscription_import_requests (
			request_id TEXT PRIMARY KEY,
			request_hash TEXT NOT NULL,
			response TEXT NOT NULL
		)`},
	},
	{
		// v14（订阅刷新并发专项）：subscriptions 增加 revision 列用于 CAS 保护。
		//
		// ENG-01/ENG-02 要求刷新写回与定时推进在并发修改时丢弃过期快照。
		// 与 schedules.version 同口径：每条写路径（刷新成功/失败、编辑、删除、推进）
		// 都递增 revision；历史库经 ALTER TABLE 补列后从 0 起步，首次写回即生效。
		version: 14,
		stmts: []string{
			`ALTER TABLE subscriptions ADD COLUMN revision INTEGER NOT NULL DEFAULT 0`,
		},
	},
}

// Open opens (creates if necessary) the database and applies migrations.
//
// Security model:
//  1. Ensure the database directory exists. A directory this call creates gets
//     an owner-only inheritable DACL (Windows) or 0700 (Unix); an existing
//     directory is used as is and its DACL is never modified, because that
//     would change permissions for unrelated files in the same directory.
//  2. Acquire the cross-process file lock on .lock (never deleted, survives
//     crashes).
//  3. If the database file does not exist, create it atomically with a secure
//     DACL/permissions.
//  4. If the database file exists, keep its contents and tighten only its DACL
//     (plus the WAL/SHM sidecars, when present) to owner-only. An existing file
//     is never deleted or rewritten, and a DACL that cannot be secured is the
//     only fatal case.
//  5. WAL/SHM files inherit the directory DACL on Windows or are created with
//     0600 on Unix.
//  6. Never silently delete or lose existing data.
//  7. All initialization (file creation, SQLite open, schema migration) happens
//     under the lock.
func Open(ctx context.Context, path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("store: 数据库路径不能为空")
	}

	// Ensure database directory exists and has secure permissions
	if err := ensureSecureDBDir(path); err != nil {
		return nil, fmt.Errorf("store: 准备数据库目录失败: %w", err)
	}

	// Use cross-process lock for the ENTIRE database initialization:
	// - Database file creation with secure ACL
	// - SQLite connection creation
	// - Schema migration
	// This ensures multiple processes can safely open the same database
	// and prevents race conditions during initial setup.
	// The lock file persists after unlock to prevent inode race.
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)", path)
	var db *sql.DB
	var s *Store

	if err := withDBLock(ctx, path, func() error {
		// Now that we hold the lock, safely create/check the database file
		// This eliminates the race between os.Stat and CreateFile.
		// An existing file's DACL is tightened in place when needed; contents are
		// never rewritten and an unfixable DACL is the only fatal case.
		if _, fileErr := ensureSecureDBFile(path); fileErr != nil {
			return fmt.Errorf("store: 准备数据库文件失败: %w", fileErr)
		}

		var err error
		db, err = sql.Open("sqlite", dsn)
		if err != nil {
			return fmt.Errorf("store: 打开数据库失败: %w", err)
		}
		db.SetMaxOpenConns(1)
		s = &Store{db: db, path: path}
		return s.migrate(ctx)
	}); err != nil {
		if db != nil {
			_ = db.Close()
		}
		return nil, err
	}

	// The database file was created or secured with the right permissions.
	// WAL/SHM files inherit the parent directory's DACL on Windows.
	// Since ensureSecureDBDir creates new directories with protected owner-only
	// inheritable DACL, new sidecars are born secure. For existing directories,
	// sidecars may inherit宽 ACL - this is a known limitation we cannot fully
	// eliminate without modifying existing directories (which would affect other
	// files). The database file itself is secured inline; sidecars rely on the
	// directory's inheritable ACL.
	return s, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Path returns the database file path (for logging data location, no credentials).
func (s *Store) Path() string { return s.path }

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		applied_at TEXT NOT NULL
	)`); err != nil {
		return fmt.Errorf("store: 初始化迁移表失败: %w", err)
	}
	applied := map[int]bool{}
	rows, err := s.db.QueryContext(ctx, `SELECT version FROM schema_migrations`)
	if err != nil {
		return fmt.Errorf("store: 读取迁移版本失败: %w", err)
	}
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			_ = rows.Close()
			return err
		}
		applied[v] = true
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()

	for _, m := range migrations {
		if applied[m.version] {
			continue
		}
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		for _, stmt := range m.stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				_ = tx.Rollback()
				return fmt.Errorf("store: 迁移 v%d 失败: %w", m.version, err)
			}
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
			m.version, nowText()); err != nil {
			_ = tx.Rollback()
			// 并发场景：如果插入失败是因为 UNIQUE 约束（另一个进程已完成此迁移），
			// 这是预期的无害错误，忽略它并继续。
			// SQLite 错误码 1555 = SQLITE_CONSTRAINT_PRIMARYKEY
			if strings.Contains(err.Error(), "UNIQUE constraint failed") ||
				strings.Contains(err.Error(), "1555") {
				// 另一个进程已完成此迁移，继续处理下一个
				continue
			}
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

func nowText() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func parseTime(value string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		return time.Time{}
	}
	return t
}

// NewID 生成带前缀的短 ID（不依赖外部 uuid 包）。
func NewID(prefix string) string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "_" + hex.EncodeToString(buf)
}

// CreateSubscription 写入一条订阅。
func (s *Store) CreateSubscription(ctx context.Context, sub Subscription) (Subscription, error) {
	if sub.ID == "" {
		sub.ID = NewID("sub")
	}
	now := time.Now().UTC()
	sub.CreatedAt, sub.UpdatedAt = now, now
	_, err := s.db.ExecContext(ctx, `INSERT INTO subscriptions
		(id, name, kind, url, enabled, node_count, last_error, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 0, '', ?, ?)`,
		sub.ID, sub.Name, sub.Kind, sub.URL, boolToInt(sub.Enabled), nowText(), nowText())
	if err != nil {
		return Subscription{}, fmt.Errorf("store: 写入订阅失败: %w", err)
	}
	return sub, nil
}

// subscriptionColumns 是订阅表的读取列（含 v9 的调度三列、v14 的 revision）。
const subscriptionColumns = `id, name, kind, url, enabled, node_count, last_error,
	created_at, updated_at, last_refreshed_at, update_cron, next_update_at, auto_check, revision`

func scanSubscription(row rowScanner) (Subscription, error) {
	var sub Subscription
	var enabled, autoCheck int
	var created, updated string
	var refreshed, nextUpdate sql.NullString
	var updateCron sql.NullString
	if err := row.Scan(&sub.ID, &sub.Name, &sub.Kind, &sub.URL, &enabled, &sub.NodeCount,
		&sub.LastError, &created, &updated, &refreshed, &updateCron, &nextUpdate, &autoCheck, &sub.revision); err != nil {
		return Subscription{}, err
	}
	sub.Enabled = enabled == 1
	sub.AutoCheck = autoCheck == 1
	sub.UpdateCron = updateCron.String
	sub.CreatedAt, sub.UpdatedAt = parseTime(created), parseTime(updated)
	if refreshed.Valid {
		t := parseTime(refreshed.String)
		sub.LastRefreshedAt = &t
	}
	if nextUpdate.Valid {
		t := parseTime(nextUpdate.String)
		if !t.IsZero() {
			sub.NextUpdateAt = &t
		}
	}
	return sub, nil
}

// ListSubscriptions 按创建时间倒序列出订阅。
func (s *Store) ListSubscriptions(ctx context.Context) ([]Subscription, error) {
	return BackupReader{db: s.db}.ListSubscriptions(ctx)
}

func (s BackupReader) ListSubscriptions(ctx context.Context) ([]Subscription, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Subscription, 0, 8)
	for rows.Next() {
		sub, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// GetSubscription 读取单条订阅。
func (s *Store) GetSubscription(ctx context.Context, id string) (Subscription, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions WHERE id = ?`, id)
	sub, err := scanSubscription(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Subscription{}, ErrNotFound
	}
	if err != nil {
		return Subscription{}, err
	}
	return sub, nil
}

// UpdateSubscription 改名或启停；nil 表示不改。
func (s *Store) UpdateSubscription(ctx context.Context, id string, name *string, enabled *bool) (Subscription, error) {
	current, err := s.GetSubscription(ctx, id)
	if err != nil {
		return Subscription{}, err
	}
	if name != nil {
		current.Name = strings.TrimSpace(*name)
	}
	if enabled != nil {
		current.Enabled = *enabled
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE subscriptions SET name = ?, enabled = ?, updated_at = ?, revision = revision + 1 WHERE id = ?`,
		current.Name, boolToInt(current.Enabled), nowText(), id); err != nil {
		return Subscription{}, err
	}
	return s.GetSubscription(ctx, id)
}

// DeleteSubscription 删除订阅及其节点（外键级联）和关联的请求配置。
// 问题 05 修复：在同一个事务中删除订阅本体、节点和 subscription_profile:<id> 设置。
func (s *Store) DeleteSubscription(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: 开启删除事务失败: %w", err)
	}
	rollback := func(cause error) error {
		_ = tx.Rollback()
		return cause
	}

	// 1. 删除订阅（外键会级联删除节点）
	res, err := tx.ExecContext(ctx, `DELETE FROM subscriptions WHERE id = ?`, id)
	if err != nil {
		return rollback(err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return rollback(err)
	}
	if affected == 0 {
		return rollback(ErrNotFound)
	}

	// 2. 删除关联的请求配置（subscription_profile:<id>）
	profileKey := "subscription_profile:" + id
	_, err = tx.ExecContext(ctx, `DELETE FROM settings WHERE key = ?`, profileKey)
	if err != nil {
		return rollback(fmt.Errorf("store: 删除订阅请求配置失败: %w", err))
	}

	// 3. 提交事务
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: 提交删除事务失败: %w", err)
	}
	return nil
}

// UpdateSubscriptionSchedule 设置自动更新频率与「更新后自动检查」。
// updateCron 为空串表示只手动更新（下次时间清空）；非空时立刻算出下次时间并落库。
func (s *Store) UpdateSubscriptionSchedule(ctx context.Context, id string, updateCron *string, autoCheck *bool) (Subscription, error) {
	current, err := s.GetSubscription(ctx, id)
	if err != nil {
		return Subscription{}, err
	}
	if updateCron != nil {
		current.UpdateCron = strings.TrimSpace(*updateCron)
	}
	if autoCheck != nil {
		current.AutoCheck = *autoCheck
	}
	var nextValue any
	current.NextUpdateAt = nil
	if current.UpdateCron != "" {
		spec, parseErr := cron.Parse(current.UpdateCron)
		if parseErr != nil {
			return Subscription{}, fmt.Errorf("store: 订阅更新 Cron 不合法: %w", parseErr)
		}
		next, nextErr := spec.Next(time.Now(), time.Local)
		if nextErr != nil {
			return Subscription{}, fmt.Errorf("store: 计算下次订阅更新时间失败: %w", nextErr)
		}
		current.NextUpdateAt = &next
		nextValue = next.UTC().Format(time.RFC3339Nano)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE subscriptions
		SET update_cron = ?, next_update_at = ?, auto_check = ?, updated_at = ?, revision = revision + 1 WHERE id = ?`,
		current.UpdateCron, nextValue, boolToInt(current.AutoCheck), nowText(), id); err != nil {
		return Subscription{}, err
	}
	return s.GetSubscription(ctx, id)
}

// UpdateSubscriptionFull 一次事务式写入名称、启停、更新频率与关联体检。
//
// 为什么不让调用方分两次写：表28-36 的验收要求「失败时无部分写入」。频率非法
// 必须在写任何字段之前就报错，合法时五列在同一条 UPDATE 里落地。
func (s *Store) UpdateSubscriptionFull(ctx context.Context, id string, name *string, url *string, enabled *bool, updateCron *string, autoCheck *bool) (Subscription, error) {
	current, err := s.GetSubscription(ctx, id)
	if err != nil {
		return Subscription{}, err
	}
	if name != nil {
		current.Name = strings.TrimSpace(*name)
	}
	if url != nil {
		// 地址只在「订阅链接」类型上有意义；粘贴/文件订阅没有可编辑地址。
		if current.Kind != "url" {
			return Subscription{}, fmt.Errorf("store: 该订阅没有可更新的地址")
		}
		trimmed := strings.TrimSpace(*url)
		// 问题 01 防御：拒绝脱敏占位符地址，防止把响应中的 token=*** 写回数据库。
		// 检测规则：URL 解码后，任何查询参数值是否恰好为 ***
		// 允许：prefix***suffix、Kioq、%2B 等合法令牌
		if IsSanitizedPlaceholder(trimmed) {
			return Subscription{}, fmt.Errorf("store: 订阅地址不能包含脱敏占位符，请提供完整的真实地址")
		}
		current.URL = trimmed
	}
	if enabled != nil {
		current.Enabled = *enabled
	}
	if updateCron != nil {
		current.UpdateCron = strings.TrimSpace(*updateCron)
	}
	if autoCheck != nil {
		current.AutoCheck = *autoCheck
	}
	var nextValue any
	current.NextUpdateAt = nil
	if current.UpdateCron != "" {
		spec, parseErr := cron.Parse(current.UpdateCron)
		if parseErr != nil {
			return Subscription{}, fmt.Errorf("store: 订阅更新 Cron 不合法: %w", parseErr)
		}
		next, nextErr := spec.Next(time.Now(), time.Local)
		if nextErr != nil {
			return Subscription{}, fmt.Errorf("store: 计算下次订阅更新时间失败: %w", nextErr)
		}
		current.NextUpdateAt = &next
		nextValue = next.UTC().Format(time.RFC3339Nano)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE subscriptions
		SET name = ?, url = ?, enabled = ?, update_cron = ?, next_update_at = ?, auto_check = ?, updated_at = ?, revision = revision + 1
		WHERE id = ?`,
		current.Name, current.URL, boolToInt(current.Enabled), current.UpdateCron, nextValue,
		boolToInt(current.AutoCheck), nowText(), id); err != nil {
		return Subscription{}, err
	}
	return s.GetSubscription(ctx, id)
}

// DueSubscriptions 返回到点应自动拉取的订阅（只认已启用且设了频率的）。
func (s *Store) DueSubscriptions(ctx context.Context, now time.Time) ([]Subscription, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+subscriptionColumns+`
		FROM subscriptions
		WHERE enabled = 1 AND update_cron <> '' AND next_update_at IS NOT NULL AND next_update_at <= ?
		ORDER BY next_update_at ASC`, now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Subscription, 0, 8)
	for rows.Next() {
		sub, scanErr := scanSubscription(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// SetSubscriptionNextUpdate 推进订阅的下一次自动更新时间（调度器用）。
// ENG-02 修复：使用 CAS 保护，只在 enabled、update_cron、next_update_at、revision
// 仍与调度器读取的快照一致时才推进；条件不匹配返回 nil（调度器丢弃过期推进）。
func (s *Store) SetSubscriptionNextUpdate(ctx context.Context, id string, next time.Time, guard Subscription) error {
	var guardNextStr string
	if guard.NextUpdateAt != nil {
		guardNextStr = guard.NextUpdateAt.UTC().Format(time.RFC3339Nano)
	}

	result, err := s.db.ExecContext(ctx, `UPDATE subscriptions
		SET next_update_at = ?, updated_at = ?, revision = revision + 1
		WHERE id = ? AND enabled = ? AND update_cron = ? AND revision = ?
		AND (CASE WHEN ? = '' THEN next_update_at IS NULL ELSE next_update_at = ? END)`,
		next.UTC().Format(time.RFC3339Nano), nowText(), id,
		boolToInt(guard.Enabled), guard.UpdateCron, guard.revision,
		guardNextStr, guardNextStr)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		// 条件不匹配：调度器的快照已过期（并发编辑或停用），静默丢弃推进
		return nil
	}
	return nil
}

// CountIPProfiles 返回 IP 画像缓存条数（表35 统计卡）。
func (s *Store) CountIPProfiles(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM ip_profiles`).Scan(&count)
	return count, err
}

// ClearIPProfiles 清空 IP 画像缓存，返回删除条数（表35「清理 IP 画像」）。
func (s *Store) ClearIPProfiles(ctx context.Context) (int64, error) {
	result, err := s.db.ExecContext(ctx, `DELETE FROM ip_profiles`)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// ReplaceNodesResult 是一次「按快照替换」的真实结果。
//
// Duplicated 的口径：该指纹在库里本来就有（被更新），或在同一份快照里重复出现
// （只保留第一条）。它与 Inserted/Removed 一起构成「刷新到底改了什么」，
// 界面文案与测试都按这三个数核对，不用自己再数一遍。
type ReplaceNodesResult struct {
	Inserted   int
	Duplicated int
	Removed    int
}

// ReplaceNodes 用一次导入的结果刷新订阅节点：同指纹视为重复节点，只保留一条。
// 返回新增数与重复数。已有节点保留 ID 与创建时间，避免界面选择状态丢失。
func (s *Store) ReplaceNodes(ctx context.Context, subscriptionID string, records []NodeRecord) (int, int, error) {
	result, err := s.ReplaceNodesDetailed(ctx, subscriptionID, records)
	return result.Inserted, result.Duplicated, err
}

// ReplaceNodesDetailed 按快照替换订阅节点：新增写进去、同指纹更新字段
// （保留 id 与 created_at）、快照里没有的删掉。整件事在一个事务里，任何一步
// 失败都整体回滚，不会留下「新节点进去了、旧节点没删掉」的半截状态。
//
// 为什么必须删：上游删掉的节点如果留在库里，会继续进新检查、推荐与导出——
// 用户看到的「节点列表」和订阅真实快照从此对不上，而且没有任何提示。
func (s *Store) ReplaceNodesDetailed(ctx context.Context, subscriptionID string, records []NodeRecord) (ReplaceNodesResult, error) {
	if len(records) == 0 {
		// 空输入一律不做删除：这是防御保护，**不是**「删光全部节点」的授权。
		// 真正的 0 节点判定在调用方——导入与刷新 handler 都必须先判 len(nodes)==0
		// 并返回 422 NO_NODES，再决定是否调用这里；走到这里多半是调用方误传，
		// 删库不可逆，宁可不动。
		return ReplaceNodesResult{}, nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ReplaceNodesResult{}, err
	}
	defer tx.Rollback()
	result, err := replaceNodesTx(ctx, tx, subscriptionID, records)
	if err != nil {
		return ReplaceNodesResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return ReplaceNodesResult{}, err
	}
	return result, nil
}

func replaceNodesTx(ctx context.Context, tx *sql.Tx, subscriptionID string, records []NodeRecord) (ReplaceNodesResult, error) {
	var before int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM nodes WHERE subscription_id = ?`, subscriptionID).Scan(&before); err != nil {
		_ = tx.Rollback()
		return ReplaceNodesResult{}, err
	}

	keep := make([]string, 0, len(records))
	seen := make(map[string]bool, len(records))
	duplicated := 0
	// 先取现有的配置修订：决定「这次写入要不要推进配置变更时刻」。
	// 放在 Go 里比较而不是 SQL CASE，是为了让语义只在一处、可被单测直接覆盖
	// （UPSERT 的 SET 表达式里旧值/新值可见性容易写出想当然的假设）。
	previous, err := existingConfigRevisions(ctx, tx, subscriptionID)
	if err != nil {
		_ = tx.Rollback()
		return ReplaceNodesResult{}, err
	}
	for _, rec := range records {
		if seen[rec.Fingerprint] {
			// 同一份快照里的重复指纹：只保留第一条，后面的不覆盖已写入的字段。
			duplicated++
			continue
		}
		seen[rec.Fingerprint] = true
		keep = append(keep, rec.Fingerprint)
		config, err := normalizeNodeConfig(rec)
		if err != nil {
			_ = tx.Rollback()
			return ReplaceNodesResult{}, err
		}
		now := nowText()
		// 修订没变（只是改名/重导入同一份参数）就沿用原来的变更时刻：
		// 否则每次刷新都会把跑得好的检查结果判成「过期」。没有配置的写入同样
		// 不伪造时间点。
		changedAt := previous[rec.Fingerprint].changedAt
		switch {
		case config.Revision == "":
		case previous[rec.Fingerprint].revision == config.Revision:
		default:
			changedAt = now
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO nodes
			(id, subscription_id, name, protocol, host, port, transport, tls, credential, fingerprint,
			 runtime_config_json, runtime_config_version, runtime_config_state, config_revision, config_changed_at,
			 created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (subscription_id, fingerprint) DO UPDATE SET
				name = excluded.name,
				protocol = excluded.protocol,
				host = excluded.host,
				port = excluded.port,
				transport = excluded.transport,
				tls = excluded.tls,
				credential = excluded.credential,
				runtime_config_json = excluded.runtime_config_json,
				runtime_config_version = excluded.runtime_config_version,
				runtime_config_state = excluded.runtime_config_state,
				config_revision = excluded.config_revision,
				config_changed_at = excluded.config_changed_at,
				updated_at = excluded.updated_at`,
			NewID("node"), subscriptionID, rec.Name, rec.Protocol, rec.Host, rec.Port,
			rec.Transport, boolToInt(rec.TLS), rec.Credential, rec.Fingerprint,
			// 空配置写成空字符串而不是 NULL：列是 NOT NULL，且「没有配置」与
			// 「配置是空串」在语义上就是同一件事。
			string(config.Payload), config.Version, config.State, config.Revision, changedAt,
			now, now); err != nil {
			_ = tx.Rollback()
			return ReplaceNodesResult{}, fmt.Errorf("store: 写入节点失败: %w", err)
		}
	}

	marks := make([]string, len(keep))
	for index := range marks {
		marks[index] = "?"
	}
	args := make([]any, 0, len(keep)+1)
	args = append(args, subscriptionID)
	for _, fingerprint := range keep {
		args = append(args, fingerprint)
	}
	deleteResult, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE subscription_id = ?
		AND fingerprint NOT IN (`+strings.Join(marks, ",")+`)`, args...)
	if err != nil {
		_ = tx.Rollback()
		return ReplaceNodesResult{}, fmt.Errorf("store: 移除已下线节点失败: %w", err)
	}
	removedRows, err := deleteResult.RowsAffected()
	if err != nil {
		_ = tx.Rollback()
		return ReplaceNodesResult{}, err
	}
	removed := int(removedRows)

	var after int
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM nodes WHERE subscription_id = ?`, subscriptionID).Scan(&after); err != nil {
		_ = tx.Rollback()
		return ReplaceNodesResult{}, err
	}
	// 新增数由「前后总数 + 移除数」推出，避免每行再查一次存在性。
	inserted := after - before + removed
	if inserted < 0 {
		inserted = 0
	}
	// 重复 = 库里本来就有（被更新） + 同一份快照里重复出现但只保留第一条的。
	matched := len(keep) - inserted
	if matched < 0 {
		matched = 0
	}
	duplicated += matched
	if _, err := tx.ExecContext(ctx, `UPDATE subscriptions SET node_count = (
			SELECT COUNT(*) FROM nodes WHERE subscription_id = ?
		), updated_at = ? WHERE id = ?`, subscriptionID, nowText(), subscriptionID); err != nil {
		_ = tx.Rollback()
		return ReplaceNodesResult{}, err
	}
	return ReplaceNodesResult{Inserted: inserted, Duplicated: duplicated, Removed: removed}, nil
}

// MarkRefreshed 记录一次成功刷新。
func (s *Store) MarkRefreshed(ctx context.Context, id string) error {
	now := nowText()
	_, err := s.db.ExecContext(ctx, `UPDATE subscriptions
		SET last_refreshed_at = ?, last_error = '', updated_at = ?, revision = revision + 1 WHERE id = ?`, now, now, id)
	return err
}

// MarkRefreshFailed 记录一次失败刷新（错误信息已脱敏）。
// ENG-01 修复：使用 CAS 保护，只在 URL、enabled、revision 仍与刷新开始时一致才写入；
// 条件不匹配返回 nil（刷新期间订阅已被编辑或删除，静默丢弃旧结果）。
func (s *Store) MarkRefreshFailed(ctx context.Context, id, message string, guard Subscription) error {
	result, err := s.db.ExecContext(ctx, `UPDATE subscriptions
		SET last_error = ?, updated_at = ?, revision = revision + 1
		WHERE id = ? AND url = ? AND enabled = ? AND revision = ?`,
		message, nowText(), id, guard.URL, boolToInt(guard.Enabled), guard.revision)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		// 条件不匹配：刷新期间订阅已被编辑或删除，旧失败状态已过期
		return ErrSubscriptionStale
	}
	return nil
}

func (s *Store) RefreshSubscriptionNodes(ctx context.Context, subscriptionID string, records []NodeRecord, guard Subscription) (ReplaceNodesResult, Subscription, error) {
	if len(records) == 0 {
		return ReplaceNodesResult{}, Subscription{}, errors.New("store: 刷新节点为空")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return ReplaceNodesResult{}, Subscription{}, err
	}
	defer tx.Rollback()

	// 先检查 CAS 条件：在替换节点前验证订阅状态，避免删除场景触发外键错误被误报为 STORE_ERROR
	var exists int
	err = tx.QueryRowContext(ctx, `SELECT 1 FROM subscriptions
		WHERE id = ? AND url = ? AND enabled = ? AND revision = ?`,
		subscriptionID, guard.URL, boolToInt(guard.Enabled), guard.revision).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return ReplaceNodesResult{}, Subscription{}, ErrSubscriptionStale
	}
	if err != nil {
		return ReplaceNodesResult{}, Subscription{}, fmt.Errorf("store: 检查订阅状态失败: %w", err)
	}

	result, err := replaceNodesTx(ctx, tx, subscriptionID, records)
	if err != nil {
		return ReplaceNodesResult{}, Subscription{}, err
	}
	now := nowText()
	markResult, err := tx.ExecContext(ctx, `UPDATE subscriptions
		SET last_refreshed_at = ?, last_error = '', updated_at = ?, revision = revision + 1
		WHERE id = ? AND url = ? AND enabled = ? AND revision = ?`,
		now, now, subscriptionID, guard.URL, boolToInt(guard.Enabled), guard.revision)
	if err != nil {
		return ReplaceNodesResult{}, Subscription{}, fmt.Errorf("store: 记录刷新成功失败: %w", err)
	}
	rows, err := markResult.RowsAffected()
	if err != nil {
		return ReplaceNodesResult{}, Subscription{}, err
	}
	if rows == 0 {
		return ReplaceNodesResult{}, Subscription{}, ErrSubscriptionStale
	}
	updated, err := scanSubscription(tx.QueryRowContext(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions WHERE id = ?`, subscriptionID))
	if errors.Is(err, sql.ErrNoRows) {
		return ReplaceNodesResult{}, Subscription{}, ErrNotFound
	}
	if err != nil {
		return ReplaceNodesResult{}, Subscription{}, fmt.Errorf("store: 读回订阅失败: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return ReplaceNodesResult{}, Subscription{}, fmt.Errorf("store: 提交刷新事务失败: %w", err)
	}
	return result, updated, nil
}

// CountNodes 统计全部节点数。
func (s *Store) CountNodes(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes`).Scan(&count)
	return count, err
}

// CountSubscriptions 统计订阅数。
func (s *Store) CountSubscriptions(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM subscriptions`).Scan(&count)
	return count, err
}

// NodeRef 是检查流水线需要的最小节点信息：**刻意不带凭据**，
// 凭据只在生成内核配置时按 id 单独取（见 KernelNode）。
type NodeRef struct {
	ID       string
	Name     string
	Protocol string
	Host     string
	Port     int
}

// nodeRefsBatchSize 是单次 IN 查询的 id 数。订阅关联体检会一次传入整份订阅的
// 节点（可超过 500 个），一次性拼出全部占位符会撞上 SQLite 的绑定变量上限；
// 分批查询后结果按入参顺序拼接，调用方拿到的仍是完整集合。
const nodeRefsBatchSize = 400

// NodeRefs 按 id 批量取检查用的节点引用；不存在的 id 直接跳过。
func (s *Store) NodeRefs(ctx context.Context, ids []string) ([]NodeRef, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	items := make([]NodeRef, 0, len(ids))
	for start := 0; start < len(ids); start += nodeRefsBatchSize {
		end := start + nodeRefsBatchSize
		if end > len(ids) {
			end = len(ids)
		}
		batch := ids[start:end]
		placeholders := make([]string, 0, len(batch))
		args := make([]any, 0, len(batch))
		for _, id := range batch {
			placeholders = append(placeholders, "?")
			args = append(args, id)
		}
		query := `SELECT id, name, protocol, host, port FROM nodes WHERE id IN (` +
			strings.Join(placeholders, ",") + `)`
		rows, err := s.db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var item NodeRef
			if err := rows.Scan(&item.ID, &item.Name, &item.Protocol, &item.Host, &item.Port); err != nil {
				_ = rows.Close()
				return nil, err
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	return items, nil
}

// queryer 是 *sql.DB 与 *sql.Tx 共有的查询能力：listNodesPage 两种都能用。
type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// BackupReader 是备份一致性快照里的只读读取器：db 是一个只读事务。
type BackupReader struct {
	db interface {
		queryer
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}
}

// WithBackupSnapshot 在单个只读事务里执行 read，保证跨表读取看到同一时点的数据。
func (s *Store) WithBackupSnapshot(ctx context.Context, read func(BackupReader) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := read(BackupReader{db: tx}); err != nil {
		return err
	}
	return tx.Commit()
}

// listNodesPage 按 filter 查询匹配节点，做全局稳定排序（解析后的时间 → 名称 →
// rowid）后按 offset/limit 切片。runner 传 *sql.DB 是独立查询（UI 分页口径）；
// 传 *sql.Tx 则运行在调用方的一致性快照里（ListAllNodes 的全量读取）。
func listNodesPage(ctx context.Context, runner queryer, filter NodeFilter) ([]Node, error) {
	limit := filter.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	out, err := querySortedNodes(ctx, runner, filter, nil)
	if err != nil {
		return nil, err
	}
	if offset > 0 {
		if offset >= len(out) {
			out = out[:0]
		} else {
			out = out[offset:]
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// querySortedNodes 查询匹配节点并做全局稳定排序（解析后的时间 → 名称 →
// rowid）。onBatch 在读到第 500 条时触发一次，供一致性快照测试注入并发写。
func querySortedNodes(ctx context.Context, runner queryer, filter NodeFilter, onBatch func()) ([]Node, error) {
	query := `SELECT n.id, n.subscription_id, n.name, n.protocol, n.host, n.port, n.transport, n.tls,
		n.credential <> '', n.created_at, n.updated_at, n.rowid,
		n.runtime_config_version, n.runtime_config_state, n.config_changed_at
		FROM nodes n LEFT JOIN subscriptions s ON s.id = n.subscription_id WHERE 1 = 1`
	args := []any{}
	if strings.TrimSpace(filter.Query) != "" {
		query += ` AND (n.name LIKE ? OR n.host LIKE ?)`
		like := "%" + strings.TrimSpace(filter.Query) + "%"
		args = append(args, like, like)
	}
	if filter.Protocol != "" && filter.Protocol != "all" {
		query += ` AND n.protocol = ?`
		args = append(args, filter.Protocol)
	}
	if filter.SubscriptionID != "" {
		query += ` AND n.subscription_id = ?`
		args = append(args, filter.SubscriptionID)
	}
	// created_at 存的是 RFC3339Nano **文本**，Format 会裁掉小数尾零：
	// "…00.1Z" 与 "…00.12Z" 按文本比较时后者更小，字典序与时间序不一致；
	// julianday 又只有毫秒精度，亚毫秒差（.100000001Z vs .100400000Z）会被折叠。
	// 因此**精确排序只能在 Go 侧做**（解析后的时间 → 名称 → rowid），而分页切片
	// 必须发生在全局排序**之后**——任何「先 LIMIT(limit+offset) 再排序」的窗口
	// 都会把边界行截掉且无法恢复（P2 返工点：同刻反插时 Offset=0 漏 a-node、
	// Offset=1 重复 b-node）。全量读取匹配行后排序切片的开销可忽略。
	rows, err := runner.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Node, 0, 500)
	for rows.Next() {
		var node Node
		var tls, hasCred int
		var created, updated string
		var configVersion int
		var configState string
		var configChanged sql.NullString
		if err := rows.Scan(&node.ID, &node.SubscriptionID, &node.Name, &node.Protocol, &node.Host,
			&node.Port, &node.Transport, &tls, &hasCred, &created, &updated, &node.rowID,
			&configVersion, &configState, &configChanged); err != nil {
			return nil, err
		}
		node.TLS = tls == 1
		node.HasCredential = hasCred == 1
		// 地区是节点名的属性，读时推导（见 Node.Region 注释）。
		node.Region = subscription.RegionFromName(node.Name)
		node.CreatedAt, node.UpdatedAt = parseTime(created), parseTime(updated)
		applyConfigSummary(&node, configVersion, configState, configChanged)
		out = append(out, node)
		if len(out) == 500 && onBatch != nil {
			onBatch()
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		left, right := out[i].CreatedAt, out[j].CreatedAt
		if !left.Equal(right) {
			return left.Before(right)
		}
		// 同一时刻保持旧契约：名称升序；同名（理论上的极端重复）再按写入顺序。
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].rowID < out[j].rowID
	})
	return out, nil
}

// ListNodes 按筛选条件列出节点（UI 分页口径：单次独立查询）。
func (s *Store) ListNodes(ctx context.Context, filter NodeFilter) ([]Node, error) {
	return listNodesPage(ctx, s.db, filter)
}

// ListNodesSnapshot 在同一事务内返回全部匹配节点与匹配总数。
func (s *Store) ListNodesSnapshot(ctx context.Context, filter NodeFilter) ([]Node, int, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	nodes, err := querySortedNodes(ctx, tx, filter, nil)
	if err != nil {
		return nil, 0, err
	}
	var total int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM nodes`).Scan(&total); err != nil {
		return nil, 0, err
	}
	if err := tx.Commit(); err != nil {
		return nil, 0, err
	}
	return nodes, total, nil
}

// GetNode 读取单个节点。
func (s *Store) GetNode(ctx context.Context, id string) (Node, error) {
	var node Node
	var tls, hasCred int
	var created, updated string
	var configVersion int
	var configState string
	var configChanged sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT id, subscription_id, name, protocol, host, port, transport, tls,
		credential <> '', created_at, updated_at, runtime_config_version, runtime_config_state, config_changed_at
		FROM nodes WHERE id = ?`, id).
		Scan(&node.ID, &node.SubscriptionID, &node.Name, &node.Protocol, &node.Host, &node.Port,
			&node.Transport, &tls, &hasCred, &created, &updated,
			&configVersion, &configState, &configChanged)
	if errors.Is(err, sql.ErrNoRows) {
		return Node{}, ErrNotFound
	}
	if err != nil {
		return Node{}, err
	}
	node.TLS = tls == 1
	node.HasCredential = hasCred == 1
	node.Region = subscription.RegionFromName(node.Name)
	node.CreatedAt, node.UpdatedAt = parseTime(created), parseTime(updated)
	applyConfigSummary(&node, configVersion, configState, configChanged)
	return node, nil
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// listAllNodesPageGap 是**测试专用**钩子：在两页之间触发一次，用于模拟页间的
// 真实并发修改（钩子里用第二个 Store 连接写库；WAL 下读快照不阻塞写）。
// 生产代码永远为 nil，零开销。
var listAllNodesPageGap func()

// ListAllNodes 返回**全部**节点（不分页钳制），供备份与调度等全量消费场景使用。
// 单条 SQLite SELECT 即为一致性快照，页间并发写不影响本次结果集。
func (s *Store) ListAllNodes(ctx context.Context) ([]Node, error) {
	return querySortedNodes(ctx, s.db, NodeFilter{}, listAllNodesPageGap)
}

func (s BackupReader) ListAllNodes(ctx context.Context) ([]Node, error) {
	return querySortedNodes(ctx, s.db, NodeFilter{}, nil)
}

// ListAllNodesForSubscription 返回某个订阅下的**全部**节点（不分页钳制）。
// 单条 SQLite SELECT 即为一致性快照。
func (s *Store) ListAllNodesForSubscription(ctx context.Context, subscriptionID string) ([]Node, error) {
	return querySortedNodes(ctx, s.db, NodeFilter{SubscriptionID: subscriptionID}, nil)
}

// NodeSecret 读取节点凭据，**仅供内核配置生成内部使用**。
//
// 它不经过任何 API 序列化：对外结构里只有 hasCredential。调用方必须保证
// 凭据只写进 0600 的临时配置文件，不写日志、不进错误信息。
func (s *Store) NodeSecret(ctx context.Context, id string) (string, error) {
	var credential string
	err := s.db.QueryRowContext(ctx, `SELECT credential FROM nodes WHERE id = ?`, id).Scan(&credential)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return credential, nil
}

// UpdateSubscriptionWithSettings 在单个事务中同时更新订阅本体和相关设置。
// 问题 04 修复：确保订阅字段与请求配置（settings 表中的 subscription_profile:<id>）
// 在同一个事务中提交，避免部分成功导致的不一致状态。
//
// settingsUpdates 是 key-value 对的映射，会在同一个事务中写入 settings 表。
// 如果订阅更新失败，设置也会回滚；如果设置写入失败，整个操作回滚。
func (s *Store) UpdateSubscriptionWithSettings(
	ctx context.Context,
	id string,
	name, url *string,
	enabled *bool,
	updateCron *string,
	autoCheck *bool,
	settingsUpdates map[string]string,
) (Subscription, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Subscription{}, fmt.Errorf("store: 开启更新事务失败: %w", err)
	}
	rollback := func(cause error) (Subscription, error) {
		_ = tx.Rollback()
		return Subscription{}, cause
	}

	// 1. 读取当前订阅
	var current Subscription
	var enabledInt, autoCheckInt int
	var cronValue, createdStr, updatedStr string
	var lastRefreshedStr, nextUpdateStr sql.NullString
	var lastError sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions WHERE id = ?`, id).
		Scan(&current.ID, &current.Name, &current.Kind, &current.URL, &enabledInt, &current.NodeCount,
			&lastError, &createdStr, &updatedStr, &lastRefreshedStr, &cronValue, &nextUpdateStr, &autoCheckInt, &current.revision)
	if errors.Is(err, sql.ErrNoRows) {
		return rollback(ErrNotFound)
	}
	if err != nil {
		return rollback(err)
	}
	current.Enabled = enabledInt == 1
	current.AutoCheck = autoCheckInt == 1
	current.UpdateCron = cronValue
	if lastError.Valid {
		current.LastError = lastError.String
	}
	current.CreatedAt = parseTime(createdStr)
	current.UpdatedAt = parseTime(updatedStr)
	if lastRefreshedStr.Valid {
		t := parseTime(lastRefreshedStr.String)
		current.LastRefreshedAt = &t
	}
	if nextUpdateStr.Valid {
		t := parseTime(nextUpdateStr.String)
		current.NextUpdateAt = &t
	}

	// 2. 应用修改
	if name != nil {
		current.Name = strings.TrimSpace(*name)
	}
	if url != nil {
		if current.Kind != "url" {
			return rollback(fmt.Errorf("store: 该订阅没有可更新的地址"))
		}
		trimmed := strings.TrimSpace(*url)
		// 问题 01 防御：拒绝脱敏占位符地址
		// 检测规则：URL 解码后，任何查询参数值是否恰好为 ***
		// 允许：prefix***suffix、Kioq、%2B 等合法令牌
		if IsSanitizedPlaceholder(trimmed) {
			return rollback(fmt.Errorf("store: 订阅地址不能包含脱敏占位符，请提供完整的真实地址"))
		}
		current.URL = trimmed
	}
	if enabled != nil {
		current.Enabled = *enabled
	}
	if updateCron != nil {
		current.UpdateCron = strings.TrimSpace(*updateCron)
	}
	if autoCheck != nil {
		current.AutoCheck = *autoCheck
	}

	// 3. 计算下次更新时间
	var nextValue any
	current.NextUpdateAt = nil
	if current.UpdateCron != "" {
		spec, parseErr := cron.Parse(current.UpdateCron)
		if parseErr != nil {
			return rollback(fmt.Errorf("store: 订阅更新 Cron 不合法: %w", parseErr))
		}
		next, nextErr := spec.Next(time.Now(), time.Local)
		if nextErr != nil {
			return rollback(fmt.Errorf("store: 计算下次订阅更新时间失败: %w", nextErr))
		}
		current.NextUpdateAt = &next
		nextValue = next.UTC().Format(time.RFC3339Nano)
	}

	// 4. 更新订阅本体
	_, err = tx.ExecContext(ctx, `UPDATE subscriptions
		SET name = ?, url = ?, enabled = ?, update_cron = ?, next_update_at = ?, auto_check = ?, updated_at = ?, revision = revision + 1
		WHERE id = ?`,
		current.Name, current.URL, boolToInt(current.Enabled), current.UpdateCron, nextValue,
		boolToInt(current.AutoCheck), nowText(), id)
	if err != nil {
		return rollback(err)
	}

	// 5. 更新关联设置
	for key, value := range settingsUpdates {
		if strings.TrimSpace(key) == "" {
			return rollback(errors.New("store: 设置键不能为空"))
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			key, value, nowText())
		if err != nil {
			return rollback(fmt.Errorf("store: 写入设置 %s 失败: %w", key, err))
		}
	}

	// 6. 提交事务
	if err := tx.Commit(); err != nil {
		return Subscription{}, fmt.Errorf("store: 提交更新事务失败: %w", err)
	}

	// 7. 重新读取并返回
	return s.GetSubscription(ctx, id)
}
