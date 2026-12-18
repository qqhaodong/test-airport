// Package ippic 实现「IP 画像」的运行时消费：Tor 出口名单的获取/缓存与
// 单个出口 IP 的画像判定。
//
// 设置接线（attempt2 / rework1）：设置页「数据」Tab 的两项此前只被记录、
// 没有运行时消费（界面如实标注 recordedOnly，审查指出不能只验证保存回读）：
//   - **torListHours**：Tor 出口名单的刷新周期——名单缓存超过该时长才重新拉取；
//   - **ipCacheDays**：单出口 IP 画像的复用窗口——窗口内的检查直接复用已落库
//     画像，不重新判定；画像落 SQLite，跨重启依然生效。
//
// 消费路径：检查执行器在纯度检查拿到出口 IP 后查画像；命中 Tor 出口名单的
// 出口 IP 会把纯度证据改判 restricted（共享 Tor 出口不构成「纯净」）。
// 名单拉取经注入的 FetchFunc 完成，测试不碰真实网络。
package ippic

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"ipcheck/engine/internal/store"
)

// DefaultTorListURL 是 Tor 出口名单的官方来源（torbulkexitlist，每行一个 IPv4/IPv6）。
const DefaultTorListURL = "https://check.torproject.org/torbulkexitlist"

// FetchFunc 拉取出口名单，返回去重前的 IP 行。注入实现让测试不碰真实网络。
type FetchFunc func(ctx context.Context) ([]string, error)

// listFile 是名单缓存文件的磁盘形态。
type listFile struct {
	FetchedAt time.Time `json:"fetchedAt"`
	IPs       []string  `json:"ips"`
}

// Service 提供 Tor 名单维护与出口 IP 画像判定。
type Service struct {
	mu       sync.Mutex
	fetch    FetchFunc
	listPath string // 名单缓存文件（0600）；空串表示只用内存
	now      func() time.Time
	list     []string
	set      map[string]bool
	listAt   time.Time
}

// New 构造画像服务。listPath 为名单缓存文件路径；首次用到名单时从磁盘恢复。
func New(fetch FetchFunc, listPath string) *Service {
	return &Service{fetch: fetch, listPath: listPath, now: time.Now}
}

// SetClock 仅供测试注入时钟。
func (s *Service) SetClock(now func() time.Time) { s.now = now }

// TorListInfo 描述当前名单的状态（供测试与诊断，不含名单正文）。
type TorListInfo struct {
	FetchedAt time.Time
	Count     int
}

// EnsureList 返回当前 Tor 出口名单。attempt3/rework2 语义：
//
//   - 拉取到的正文**非空但不含任何合法 IP**（HTML 错误页、乱码等）→ 拒绝，
//     视为拉取失败——绝不把异常正文过滤成空名单再冒充「名单为空」（那会让
//     后续画像全部写成未经证明的 TorExit=false）；
//   - 刷新失败（网络错误或名单被拒）时保留旧名单，返回 stale=true 与错误——
//     旧名单仅供下次刷新恢复与诊断；任务 tor-freshness 口径下 Profile 不再
//     消费旧名单判定（超期未成功刷新 → Tor 维度 unknown），stale 只是
//     「名单陈旧」这一事实的如实报告；
//   - 名单年龄未超 ttl → 直接用缓存（torListHours 的消费点），stale=false。
func (s *Service) EnsureList(ctx context.Context, ttl time.Duration) ([]string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.set == nil {
		s.loadFromDisk()
	}
	if !s.listAt.IsZero() && ttl > 0 && s.now().Sub(s.listAt) < ttl {
		return s.list, false, nil
	}
	if s.fetch == nil {
		if s.listAt.IsZero() {
			return nil, false, errors.New("ippic: 未配置 Tor 名单拉取器")
		}
		return s.list, true, errors.New("ippic: 未配置 Tor 名单拉取器，现有名单已陈旧")
	}
	ips, err := s.fetch(ctx)
	if err == nil {
		// 名单校验：正文非空但一个合法 IP 都没有 → 拒绝（拉取失败），不用空名单覆盖。
		if cleaned := sanitizeList(ips); len(cleaned) == 0 {
			err = fmt.Errorf("ippic: 名单正文不含任何合法 IP（%d 行原文被拒绝）", len(ips))
		} else {
			set := make(map[string]bool, len(cleaned))
			for _, ip := range cleaned {
				set[ip] = true
			}
			s.list, s.set, s.listAt = cleaned, set, s.now()
			s.saveToDisk()
			return s.list, false, nil
		}
	}
	if s.listAt.IsZero() {
		return nil, false, fmt.Errorf("ippic: 拉取 Tor 出口名单失败: %w", err)
	}
	// 保留旧名单继续判定，但陈旧状态必须如实上交。
	return s.list, true, fmt.Errorf("ippic: 刷新 Tor 出口名单失败，沿用陈旧名单: %w", err)
}

// sanitizeList 去重并只保留合法 IP 行。
func sanitizeList(ips []string) []string {
	cleaned := make([]string, 0, len(ips))
	seen := make(map[string]bool, len(ips))
	for _, line := range ips {
		ip := strings.TrimSpace(line)
		if ip == "" || seen[ip] || net.ParseIP(ip) == nil {
			continue
		}
		seen[ip] = true
		cleaned = append(cleaned, ip)
	}
	return cleaned
}

// ListInfo 返回当前名单状态；不触发拉取。
func (s *Service) ListInfo() TorListInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.set == nil {
		s.loadFromDisk()
	}
	return TorListInfo{FetchedAt: s.listAt, Count: len(s.list)}
}

// Profile 是一个出口 IP 的画像判定结果。
// Cached=true 表示来自 ipCacheDays 窗口内的复用——复用只在**名单确认新鲜**
// 的前提下发生（任务 tor-freshness）：名单超期未成功刷新时 Tor 维度必须
// unknown，缓存画像不得充当确定结论。
type Profile struct {
	IP        string
	TorExit   bool
	CheckedAt time.Time
	Cached    bool
}

// Profile 判定出口 IP 画像（任务 tor-freshness 保守口径）：
//
//  1. **名单新鲜度先于画像复用**：每次判定都先 EnsureList(listTTL)——即使
//     画像缓存命中，名单到期也要触发刷新（7 天画像缓存不阻止 24 小时名单
//     刷新周期，两者独立计时）；
//  2. 名单超期且刷新失败（或完全不可用）→ 返回错误：Tor 维度保持 unknown，
//     直到刷新成功。**不得用旧名单给出确定结论，也不得复用画像缓存里的
//     TorExit 值**（缓存画像可能基于早已过期的名单）；
//  3. 名单新鲜（窗口内缓存或刚刷新成功）→ 画像落在 ipTTL 窗口内则复用
//     （ipCacheDays 的运行时消费点，fresh hit/miss）；窗口外按当前名单判定
//     并落库（checked_at=now，可被后续窗口复用）。
func (s *Service) Profile(ctx context.Context, st *store.Store, exitIP string, ipTTL, listTTL time.Duration) (Profile, error) {
	return s.profile(ctx, st, exitIP, ipTTL, listTTL, false)
}

// ProfileMode 是运行模式接入点（Word 表14「全量刷新」）。
//
// force=true 与增量的差别只有两处，但两处都必须真的生效：
//  1. 名单 TTL 归零 → EnsureList 一定重新拉取（全量刷新要的就是「刷新名单」）；
//  2. 跳过画像缓存复用 → 即便 ipCacheDays 窗口内也按新名单重新判定并落库。
//
// 名单刷新失败仍是 fail-closed：返回错误，Tor 维度 unknown，不用旧名单硬判。
func (s *Service) ProfileMode(ctx context.Context, st *store.Store, exitIP string, ipTTL, listTTL time.Duration, force bool) (Profile, error) {
	return s.profile(ctx, st, exitIP, ipTTL, listTTL, force)
}

func (s *Service) profile(ctx context.Context, st *store.Store, exitIP string, ipTTL, listTTL time.Duration, force bool) (Profile, error) {
	if strings.TrimSpace(exitIP) == "" {
		return Profile{}, errors.New("ippic: 缺少出口 IP")
	}
	effectiveListTTL := listTTL
	if force {
		// ttl<=0 在 EnsureList 里的语义就是「不信任缓存、一定重新拉」。
		effectiveListTTL = 0
	}
	// 名单新鲜度先行：画像缓存命中也必须让到期的名单刷新发生。
	// EnsureList 报错（名单超期刷新失败 / 从未拉到名单）→ Tor 维度 unknown，
	// 旧名单与缓存画像都不得参与判定。
	list, _, listErr := s.EnsureList(ctx, effectiveListTTL)
	if listErr != nil {
		return Profile{}, listErr
	}
	if !force && st != nil {
		if cached, err := st.GetIPProfile(ctx, exitIP); err == nil && !cached.CheckedAt.IsZero() &&
			ipTTL > 0 && s.now().Sub(cached.CheckedAt) < ipTTL {
			return Profile{IP: exitIP, TorExit: cached.TorExit, CheckedAt: cached.CheckedAt, Cached: true}, nil
		}
		// ErrNotFound / 过期 / 读取失败：都走重新判定，不用猜。
	}
	return s.judge(ctx, st, exitIP, list)
}

// judge 按给定名单判定并落库（不碰缓存复用与名单刷新）。
func (s *Service) judge(ctx context.Context, st *store.Store, exitIP string, list []string) (Profile, error) {
	profile := Profile{IP: exitIP, CheckedAt: s.now()}
	for _, item := range list {
		if item == exitIP {
			profile.TorExit = true
			break
		}
	}
	if st != nil {
		if err := st.UpsertIPProfile(ctx, store.IPProfile{
			IP: exitIP, TorExit: profile.TorExit, CheckedAt: profile.CheckedAt,
		}); err != nil {
			return profile, fmt.Errorf("ippic: 落库画像失败: %w", err)
		}
	}
	return profile, nil
}

// loadFromDisk 只恢复「真正有效」的名单缓存。任务 cache-integrity：
//   - JSON 损坏、IPs 为空、全为非 IP、或清洗后没有任何有效 IP → 一律不恢复，
//     视为无名单（触发重拉取）；绝不把无效缓存当成「新鲜空名单」——那会让
//     Profile 在 TTL 窗口内落库未经证明的 TorExit=false 假画像；
//   - FetchedAt 缺失（零值）同样不恢复：没有时间戳的名单无法证明年龄；
//   - 恢复的内容统一走 sanitizeList（去重、只留合法 IP、保持顺序），与
//     EnsureList 的拉取清洗口径一致。
func (s *Service) loadFromDisk() {
	if s.listPath == "" {
		return
	}
	raw, err := os.ReadFile(s.listPath)
	if err != nil {
		return // 还没有缓存文件：首次拉取后落盘
	}
	var cached listFile
	if err := json.Unmarshal(raw, &cached); err != nil {
		return
	}
	cleaned := sanitizeList(cached.IPs)
	if len(cleaned) == 0 || cached.FetchedAt.IsZero() {
		return
	}
	set := make(map[string]bool, len(cleaned))
	for _, ip := range cleaned {
		set[ip] = true
	}
	s.list, s.set, s.listAt = cleaned, set, cached.FetchedAt
}

func (s *Service) saveToDisk() {
	if s.listPath == "" {
		return
	}
	raw, err := json.Marshal(listFile{FetchedAt: s.listAt, IPs: s.list})
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(s.listPath), 0o700); err != nil {
		return
	}
	tmp := s.listPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, s.listPath)
}

// defaultFetchClient 是生产口径的名单拉取 HTTP 客户端。attempt3/rework2（P1）：
// Transport 显式 `Proxy: nil`——默认传输会读 HTTP_PROXY/HTTPS_PROXY 环境变量，
// 与「直连官方名单、不碰任何代理」的隔离约束不符（监督方 P1）。
// 独立成函数供哨兵测试直接断言（回环目标会被标准库无条件绕过代理，
// 纯行为测试无法区分「显式禁用」与「默认传输」，结构性断言是可判定的证明）。
func defaultFetchClient() *http.Client {
	return &http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{
			Proxy:                 nil, // 显式禁用环境代理：名单拉取永远直连
			DisableKeepAlives:     true,
			TLSHandshakeTimeout:   20 * time.Second,
			ResponseHeaderTimeout: 20 * time.Second,
		},
	}
}

// HTTPFetcher 返回生产用的名单拉取器。读失败/内容异常都报错；
// 空正文与非 IP 正文由 EnsureList 拒绝。
func HTTPFetcher(url string, client *http.Client) FetchFunc {
	return func(ctx context.Context) ([]string, error) {
		if client == nil {
			client = defaultFetchClient()
		}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		response, err := client.Do(request)
		if err != nil {
			return nil, err
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("ippic: 名单接口返回 HTTP %d", response.StatusCode)
		}
		var lines []string
		scanner := bufio.NewScanner(response.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			lines = append(lines, scanner.Text())
		}
		if err := scanner.Err(); err != nil {
			return nil, err
		}
		if len(lines) == 0 {
			return nil, errors.New("ippic: 名单接口返回空内容")
		}
		return lines, nil
	}
}
