package ippic

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"ipcheck/engine/internal/store"
)

// torListHours 的运行时消费点：名单年龄超过 ttl 才重新拉取；窗口内一律用缓存。
func TestEnsureListRespectsTTL(t *testing.T) {
	ctx := context.Background()
	var calls atomic.Int32
	svc := New(func(ctx context.Context) ([]string, error) {
		calls.Add(1)
		return []string{"198.51.100.7", "198.51.100.7", "not-an-ip", "203.0.113.9"}, nil
	}, filepath.Join(t.TempDir(), "tor-exit-list.json"))
	current := time.Now()
	svc.SetClock(func() time.Time { return current })

	list, stale, err := svc.EnsureList(ctx, 24*time.Hour)
	if err != nil || stale {
		t.Fatalf("首次拉取失败: %v stale=%v", err, stale)
	}
	// 去重 + 只留合法 IP：合成噪声（重复行、非 IP 行）不得进入名单。
	if len(list) != 2 || list[0] != "198.51.100.7" || list[1] != "203.0.113.9" {
		t.Fatalf("名单应去重且只留合法 IP，实际 %v", list)
	}
	if _, stale, err := svc.EnsureList(ctx, 24*time.Hour); err != nil || stale {
		t.Fatalf("窗口内读取失败: %v stale=%v", err, stale)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("名单窗口内不得重新拉取，实际拉取 %d 次", got)
	}
	current = current.Add(25 * time.Hour)
	if _, stale, err := svc.EnsureList(ctx, 24*time.Hour); err != nil || stale {
		t.Fatalf("过期后刷新失败: %v stale=%v", err, stale)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("名单超过 torListHours 后应重新拉取，实际 %d 次", got)
	}
}

// attempt3/rework2（官方审查 P1-b）：HTTP 200 返回 HTML/乱码等异常正文时，
// 过滤后合法 IP 为 0 → 必须按拉取失败拒绝，不得冒充「名单为空」
// （空名单会让后续画像全部写成未经证明的 TorExit=false）。
func TestEnsureListRejectsInvalidListBody(t *testing.T) {
	ctx := context.Background()
	serveHTML := true
	current := time.Now()
	svc := New(func(ctx context.Context) ([]string, error) {
		if serveHTML {
			return []string{"<html><body>502 Bad Gateway</body></html>", "", "  "}, nil
		}
		return []string{"198.51.100.7"}, nil
	}, "")
	svc.SetClock(func() time.Time { return current })
	list, stale, err := svc.EnsureList(ctx, time.Hour)
	if err == nil {
		t.Fatal("非空正文但零合法 IP 必须按拉取失败拒绝")
	}
	if list != nil {
		t.Fatalf("被拒绝的名单不得返回: %v", list)
	}
	if stale {
		t.Fatal("从未有过名单时 stale 应为 false（没有旧名单可沿用）")
	}
	// 拉到合法名单后再次遇到异常正文：保留旧名单 + stale=true。
	serveHTML = false
	if _, stale, err := svc.EnsureList(ctx, time.Hour); err != nil || stale {
		t.Fatalf("恢复拉取失败: %v stale=%v", err, stale)
	}
	current = current.Add(2 * time.Hour)
	serveHTML = true
	_, stale, err = svc.EnsureList(ctx, time.Hour)
	if err == nil || !stale {
		t.Fatalf("异常正文应在沿用旧名单的同时报告陈旧: stale=%v err=%v", stale, err)
	}
}

// 拉取失败时保留旧名单并如实报错，绝不拿「拉取失败」冒充「名单为空」。
func TestEnsureListKeepsStaleListOnFetchFailure(t *testing.T) {
	ctx := context.Background()
	fail := true
	svc := New(func(ctx context.Context) ([]string, error) {
		if fail {
			return nil, errors.New("网络不可用")
		}
		return []string{"198.51.100.7"}, nil
	}, "")
	current := time.Now()
	svc.SetClock(func() time.Time { return current })

	list, stale, err := svc.EnsureList(ctx, time.Hour)
	if err == nil || list != nil {
		t.Fatalf("从未有过名单且拉取失败应报错且不返回名单: %v %v", list, err)
	}
	if stale {
		t.Fatal("从未有过名单时 stale 应为 false")
	}
	fail = false
	if _, stale, err := svc.EnsureList(ctx, time.Hour); err != nil || stale {
		t.Fatalf("恢复拉取失败: %v stale=%v", err, stale)
	}
	fail = true
	current = current.Add(2 * time.Hour)
	list, stale, err = svc.EnsureList(ctx, time.Hour)
	if err == nil {
		t.Fatal("刷新失败必须如实报错")
	}
	if !stale {
		t.Fatal("刷新失败沿用旧名单时必须标记 stale=true")
	}
	if len(list) != 1 || list[0] != "198.51.100.7" {
		t.Fatalf("刷新失败应沿用旧名单，实际 %v", list)
	}
}

// 任务 tor-freshness（保守口径）：名单超过 torListHours 且刷新失败时，
// Tor 维度必须保持 unknown——不得用旧名单给出确定结论（无论该 IP 在不在
// 旧名单里），也不得复用画像缓存里的 TorExit 值（缓存画像可能基于早已过期
// 的名单）；unknown 状态绝不落库。刷新成功后才恢复 fresh 判定。
func TestProfileWithExpiredListAndFailedRefreshStaysUnknown(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	refreshFails := true
	current := time.Now()
	svc := New(func(ctx context.Context) ([]string, error) {
		if refreshFails {
			return nil, errors.New("网络不可用")
		}
		return []string{"198.51.100.7"}, nil
	}, "")
	svc.SetClock(func() time.Time { return current })

	// 先拉到一份新鲜名单并判定落库（用不在名单里的 IP 建名单，
	// 避免「命中 IP 已落库」干扰 unknown 期间的落库断言）。
	refreshFails = false
	seed, err := svc.Profile(ctx, st, "203.0.113.9", 7*24*time.Hour, time.Hour)
	if err != nil || seed.TorExit {
		t.Fatalf("建立新鲜名单失败: %+v err=%v", seed, err)
	}
	// 名单超过 torListHours 且刷新失败 → Tor 维度 unknown（报错），旧名单不得参与判定。
	current = current.Add(2 * time.Hour)
	refreshFails = true
	if profile, err := svc.Profile(ctx, st, "198.51.100.7", 7*24*time.Hour, time.Hour); err == nil {
		t.Fatalf("名单超期且刷新失败必须 unknown，不得用旧名单判定: %+v", profile)
	}
	// 该 IP 在旧名单里也不行——缓存画像同样不得充当确定结论。
	if profile, err := svc.Profile(ctx, st, "198.51.100.9", 7*24*time.Hour, time.Hour); err == nil {
		t.Fatalf("旧名单不在内也不得判「非 Tor」: %+v", profile)
	}
	// unknown 绝不落库：超期失败期间不产生任何「刚刚实测」的画像。
	for _, ip := range []string{"198.51.100.7", "198.51.100.9"} {
		if _, err := st.GetIPProfile(ctx, ip); err == nil {
			t.Fatalf("unknown 期间不得落库画像: %s", ip)
		}
	}
	// 缓存里已有的画像（建名单时落库）也不得被 unknown 刷新 CheckedAt。
	if cached, err := st.GetIPProfile(ctx, "203.0.113.9"); err != nil || !cached.CheckedAt.Equal(seed.CheckedAt) {
		t.Fatalf("unknown 期间不得刷新已有画像: %+v err=%v", cached, err)
	}
	// 刷新成功 → fresh 判定恢复并落库。
	refreshFails = false
	fresh, err := svc.Profile(ctx, st, "198.51.100.7", 7*24*time.Hour, 2*time.Hour)
	if err != nil || !fresh.TorExit || fresh.Cached {
		t.Fatalf("刷新成功后应恢复 fresh 判定: %+v err=%v", fresh, err)
	}
	saved, err := st.GetIPProfile(ctx, "198.51.100.7")
	if err != nil || !saved.TorExit {
		t.Fatalf("fresh 判定应落库: %+v err=%v", saved, err)
	}
}

// 任务 tor-freshness：保守口径的时间推进全生命周期回归（成功 → 复用 →
// 到期刷新成功 → 到期刷新失败 → 恢复 → 重启），可控时钟推进，名单拉取
// 全程注入、不碰真实网络。核心口径：
//   - 7 天画像缓存不阻止 24 小时名单到期刷新（画像命中也要检查名单年龄）；
//   - 名单超期且刷新失败 → Tor 维度 unknown，直到刷新成功；
//   - 刷新成功可产生 fresh hit/miss。
func TestProfileTorFreshnessLifecycle(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	listPath := filepath.Join(t.TempDir(), "tor-exit-list.json")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}

	var failFetch atomic.Bool
	var calls atomic.Int32
	fetch := func(ctx context.Context) ([]string, error) {
		calls.Add(1)
		if failFetch.Load() {
			return nil, errors.New("网络不可用")
		}
		return []string{"198.51.100.7"}, nil
	}
	current := time.Now()
	svc := New(fetch, listPath)
	svc.SetClock(func() time.Time { return current })
	const ipTTL, listTTL = 7 * 24 * time.Hour, 24 * time.Hour

	// ① 成功：首拉名单 + fresh 判定落库。
	first, err := svc.Profile(ctx, st, "198.51.100.7", ipTTL, listTTL)
	if err != nil || !first.TorExit || first.Cached {
		t.Fatalf("① 首次判定应 fresh 命中: %+v err=%v", first, err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("① 首拉应发生一次，实际 %d", got)
	}

	// ② 名单窗口内 + 画像窗口内：复用缓存画像，不触发名单拉取。
	second, err := svc.Profile(ctx, st, "198.51.100.7", ipTTL, listTTL)
	if err != nil || !second.Cached || !second.TorExit {
		t.Fatalf("② 窗口内应复用画像: %+v err=%v", second, err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("② 名单未到期不得拉取，实际 %d 次", got)
	}

	// ③ 名单到期（推进 25h）、画像仍在 7 天窗口内：画像缓存**不得阻止**
	//    名单到期刷新——拉取必须发生；刷新成功 → 复用窗口内画像给出 fresh 结论。
	current = current.Add(25 * time.Hour)
	third, err := svc.Profile(ctx, st, "198.51.100.7", ipTTL, listTTL)
	if err != nil || !third.TorExit {
		t.Fatalf("③ 到期刷新成功后应给出 fresh 结论: %+v err=%v", third, err)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("③ 画像缓存命中也要触发名单到期刷新，实际拉取 %d 次", got)
	}

	// ④ 名单再次到期 + 刷新失败：即使画像缓存命中，Tor 维度也必须 unknown。
	current = current.Add(25 * time.Hour)
	failFetch.Store(true)
	if profile, err := svc.Profile(ctx, st, "198.51.100.7", ipTTL, listTTL); err == nil {
		t.Fatalf("④ 刷新失败必须 unknown，不得复用缓存画像: %+v", profile)
	}
	if got := calls.Load(); got != 3 {
		t.Fatalf("④ 失败那次也应尝试刷新，实际拉取 %d 次", got)
	}

	// ⑤ 恢复：再次尝试刷新成功 → fresh 判定恢复（画像窗口内复用 + 名单新鲜）。
	failFetch.Store(false)
	fresh, err := svc.Profile(ctx, st, "198.51.100.7", ipTTL, listTTL)
	if err != nil || !fresh.TorExit {
		t.Fatalf("⑤ 刷新成功后应恢复 fresh 结论: %+v err=%v", fresh, err)
	}
	if got := calls.Load(); got != 4 {
		t.Fatalf("⑤ 恢复应重新拉取名单，实际 %d 次", got)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}

	// ⑥ 重启：全新 Service + 重开的库。名单从磁盘恢复且仍在 24h 窗口内
	//    → 不拉取；画像窗口内 → 复用。随后名单超期 → 磁盘缓存同样不阻止刷新。
	reopened, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重启后打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	revived := New(fetch, listPath)
	revived.SetClock(func() time.Time { return current })
	restarted, err := revived.Profile(ctx, reopened, "198.51.100.7", ipTTL, listTTL)
	if err != nil || !restarted.TorExit || !restarted.Cached {
		t.Fatalf("⑥ 重启后应复用画像: %+v err=%v", restarted, err)
	}
	if got := calls.Load(); got != 4 {
		t.Fatalf("⑥ 重启后名单在窗口内不得拉取，实际 %d 次", got)
	}
	current = current.Add(25 * time.Hour)
	afterRestart, err := revived.Profile(ctx, reopened, "198.51.100.7", ipTTL, listTTL)
	if err != nil || !afterRestart.TorExit {
		t.Fatalf("⑥ 重启后名单到期应刷新并给出 fresh 结论: %+v err=%v", afterRestart, err)
	}
	if got := calls.Load(); got != 5 {
		t.Fatalf("⑥ 重启后名单到期必须重新拉取，实际 %d 次", got)
	}
}

// ipCacheDays 的运行时消费点：画像落在 ipTTL 窗口内直接复用（不重新判定），
// 窗口外按当前名单重新判定并刷新落库。
func TestProfileReusesWithinIPTTLAndRecomputesAfter(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	inList := true
	svc := New(func(ctx context.Context) ([]string, error) {
		if inList {
			return []string{"198.51.100.7"}, nil
		}
		return []string{"203.0.113.9"}, nil
	}, "")
	current := time.Now()
	svc.SetClock(func() time.Time { return current })

	first, err := svc.Profile(ctx, st, "198.51.100.7", 7*24*time.Hour, 24*time.Hour)
	if err != nil || !first.TorExit || first.Cached {
		t.Fatalf("首次判定应在名单中且非缓存: %+v err=%v", first, err)
	}

	// 名单变了（该 IP 已不在名单），但画像仍在 ipCacheDays 窗口内 → 复用旧画像。
	inList = false
	second, err := svc.Profile(ctx, st, "198.51.100.7", 7*24*time.Hour, 24*time.Hour)
	if err != nil || !second.TorExit || !second.Cached {
		t.Fatalf("窗口内应复用画像: %+v err=%v", second, err)
	}

	// 超过 ipCacheDays：按当前名单重新判定（该 IP 已不在），画像刷新。
	current = current.Add(8 * 24 * time.Hour)
	third, err := svc.Profile(ctx, st, "198.51.100.7", 7*24*time.Hour, 24*time.Hour)
	if err != nil || third.TorExit || third.Cached {
		t.Fatalf("窗口外应按当前名单重新判定: %+v err=%v", third, err)
	}
}

// 画像落 SQLite：跨重启（关库重开 + 全新 Service）窗口内依然复用，
// ipCacheDays 因此是「重启后仍生效」的设置。
func TestProfileSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	listPath := filepath.Join(t.TempDir(), "tor-exit-list.json")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	current := time.Now()
	svc := New(func(ctx context.Context) ([]string, error) { return []string{"198.51.100.7"}, nil }, listPath)
	svc.SetClock(func() time.Time { return current })
	if _, err := svc.Profile(ctx, st, "198.51.100.7", 7*24*time.Hour, 24*time.Hour); err != nil {
		t.Fatalf("首次判定失败: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}

	// 重启：全新连接 + 全新 Service（内存为空，名单从磁盘恢复）。
	reopened, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重启后打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	revived := New(func(ctx context.Context) ([]string, error) {
		t.Fatal("画像窗口内复用不应触发名单拉取")
		return nil, nil
	}, listPath)
	revived.SetClock(func() time.Time { return current })
	profile, err := revived.Profile(ctx, reopened, "198.51.100.7", 7*24*time.Hour, 24*time.Hour)
	if err != nil || !profile.TorExit || !profile.Cached {
		t.Fatalf("重启后应复用已落库画像: %+v err=%v", profile, err)
	}
}

// 连旧名单都没有且拉取失败：如实报错，绝不凭空判「不在名单」。
func TestProfileWithoutAnyListFails(t *testing.T) {
	ctx := context.Background()
	svc := New(func(ctx context.Context) ([]string, error) {
		return nil, errors.New("网络不可用")
	}, "")
	if _, err := svc.Profile(ctx, nil, "198.51.100.7", 7*24*time.Hour, 24*time.Hour); err == nil {
		t.Fatal("名单完全不可用时应报错而不是给出画像")
	}
}

// 任务 cache-integrity：磁盘缓存只有「真正含有效 IP 的名单」才能恢复为新鲜名单。
// 损坏 JSON、空 IPs、全非 IP、无任何有效 IP 的缓存文件都不得被 loadFromDisk
// 当作新鲜名单——否则 EnsureList 会在 TTL 窗口内直接返回空名单，Profile 会
// 落库未经证明的 TorExit=false 假画像。无效缓存一律触发重拉取。
func TestLoadFromDiskRejectsInvalidCaches(t *testing.T) {
	recent := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	cases := []struct {
		name string
		body string
	}{
		{"损坏JSON", `{"fetchedAt": "` + recent + `", "ips": [`},
		{"空IPs", `{"fetchedAt": "` + recent + `", "ips": []}`},
		{"全非IP", `{"fetchedAt": "` + recent + `", "ips": ["not-an-ip", "example.com", "", "  "]}`},
		{"无任何有效IP的混合", `{"fetchedAt": "` + recent + `", "ips": ["999.999.1.1", "tor.exit", "12.34"]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			listPath := filepath.Join(t.TempDir(), "tor-exit-list.json")
			if err := os.WriteFile(listPath, []byte(tc.body), 0o600); err != nil {
				t.Fatalf("写缓存夹具失败: %v", err)
			}
			current := time.Now()
			var calls atomic.Int32
			svc := New(func(ctx context.Context) ([]string, error) {
				calls.Add(1)
				return []string{"198.51.100.7", "198.51.100.7", "noise"}, nil
			}, listPath)
			svc.SetClock(func() time.Time { return current })

			list, stale, err := svc.EnsureList(ctx, 24*time.Hour)
			if err != nil || stale {
				t.Fatalf("无效缓存必须触发重拉取并成功: %v stale=%v", err, stale)
			}
			if len(list) != 1 || list[0] != "198.51.100.7" {
				t.Fatalf("重拉取后名单应为去重后的有效 IP，实际 %v", list)
			}
			if got := calls.Load(); got != 1 {
				t.Fatalf("无效缓存必须重新拉取，实际拉取 %d 次", got)
			}
		})
	}
}

// 无效缓存 + 重拉取失败：必须保持 unknown/error，绝不把空名单当新鲜名单、
// 绝不产出新鲜的 TorExit=false，更不得落库假画像。
func TestInvalidCacheWithFetchFailureStaysUnknown(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	listPath := filepath.Join(t.TempDir(), "tor-exit-list.json")
	bad := `{"fetchedAt": "` + time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano) + `", "ips": []}`
	if err := os.WriteFile(listPath, []byte(bad), 0o600); err != nil {
		t.Fatalf("写缓存夹具失败: %v", err)
	}
	svc := New(func(ctx context.Context) ([]string, error) {
		return nil, errors.New("网络不可用")
	}, listPath)
	current := time.Now()
	svc.SetClock(func() time.Time { return current })

	if _, err := svc.Profile(ctx, st, "198.51.100.7", 7*24*time.Hour, 24*time.Hour); err == nil {
		t.Fatal("无效缓存且拉取失败必须报错（unknown），不得给出画像")
	}
	if _, err := st.GetIPProfile(ctx, "198.51.100.7"); err == nil {
		t.Fatal("未知状态下绝不得落库画像（TorExit=false 假画像）")
	}
	if info := svc.ListInfo(); info.Count != 0 {
		t.Fatalf("无效缓存不得恢复出任何名单条目，实际 %d 条", info.Count)
	}
}

// 有效缓存语义保留：磁盘恢复走统一清洗（去重、只留合法 IP、保持顺序），
// 且 TTL 窗口内不重拉取；超 TTL 刷新失败时仍沿用磁盘名单并如实标 stale。
func TestValidCacheSemanticsPreserved(t *testing.T) {
	ctx := context.Background()
	listPath := filepath.Join(t.TempDir(), "tor-exit-list.json")
	body := `{"fetchedAt": "` + time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano) +
		`", "ips": ["203.0.113.9", "not-an-ip", "198.51.100.7", "198.51.100.7"]}`
	if err := os.WriteFile(listPath, []byte(body), 0o600); err != nil {
		t.Fatalf("写缓存夹具失败: %v", err)
	}
	current := time.Now()
	var calls atomic.Int32
	svc := New(func(ctx context.Context) ([]string, error) {
		calls.Add(1)
		return nil, errors.New("不应在 TTL 窗口内拉取")
	}, listPath)
	svc.SetClock(func() time.Time { return current })

	// TTL 窗口内：直接用磁盘缓存（清洗后），不重拉取。
	list, stale, err := svc.EnsureList(ctx, 24*time.Hour)
	if err != nil || stale {
		t.Fatalf("有效缓存应在窗口内恢复: %v stale=%v", err, stale)
	}
	if len(list) != 2 || list[0] != "203.0.113.9" || list[1] != "198.51.100.7" {
		t.Fatalf("磁盘恢复应清洗（去重+只留合法 IP）且保持顺序，实际 %v", list)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("TTL 窗口内不得重新拉取，实际拉取 %d 次", got)
	}

	// 超 TTL + 刷新失败：沿用磁盘名单，stale=true（陈旧语义不变）。
	current = current.Add(25 * time.Hour)
	list, stale, err = svc.EnsureList(ctx, 24*time.Hour)
	if err == nil || !stale {
		t.Fatalf("超 TTL 刷新失败应报错且标 stale: stale=%v err=%v", stale, err)
	}
	if len(list) != 2 || list[0] != "203.0.113.9" {
		t.Fatalf("陈旧语义应沿用磁盘名单，实际 %v", list)
	}
}

// 生产拉取器：只认 200 与非空正文；由本地 httptest 仿真名单接口验证。
func TestHTTPFetcherReadsOfficialListFormat(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("198.51.100.7\n\n203.0.113.9\n"))
	}))
	defer server.Close()
	lines, err := HTTPFetcher(server.URL, server.Client())(context.Background())
	if err != nil {
		t.Fatalf("拉取失败: %v", err)
	}
	if len(lines) != 3 {
		t.Fatalf("应读出 3 行原始内容，实际 %d", len(lines))
	}
}

// attempt3/rework2 P1-a 哨兵：生产口径 HTTPFetcher(url, nil) 的默认客户端
// 必须显式禁用环境代理。
//
// 两层证明：
//  1. 结构断言：defaultFetchClient().Transport.Proxy 必须是 nil（可判定）。
//     标准库 ProxyFromEnvironment 对回环地址永远绕过代理，httptest 目标都是
//     回环地址，纯行为测试区分不了「显式禁用」与「默认传输」，所以结构断言
//     是这里唯一 fail-closed 的证明。
//  2. 行为哨兵：设置 HTTP_PROXY/HTTPS_PROXY 指向一台真实本地代理后，
//     生产拉取仍成功且代理服务器零请求（管道整体不走代理的行为证据）。
func TestHTTPFetcherDefaultClientBypassesEnvironmentProxy(t *testing.T) {
	// 结构断言：显式 Proxy: nil。
	client := defaultFetchClient()
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("生产客户端应使用可配置的 *http.Transport，实际 %T", client.Transport)
	}
	if transport.Proxy != nil {
		t.Fatal("生产默认传输必须显式 Proxy: nil（禁止读 HTTP_PROXY/HTTPS_PROXY）")
	}

	// 行为哨兵：本地代理零请求，拉取仍成功。
	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("198.51.100.7\n"))
	}))
	defer target.Close()
	lines, err := HTTPFetcher(target.URL, nil)(context.Background())
	if err != nil {
		t.Fatalf("生产拉取不应受环境代理影响: %v", err)
	}
	if len(lines) != 1 || lines[0] != "198.51.100.7" {
		t.Fatalf("名单正文不符: %v", lines)
	}
	if got := proxyHits.Load(); got != 0 {
		t.Fatalf("本地代理哨兵收到 %d 次请求：生产拉取走了代理", got)
	}
}

// 全量刷新（Word 表14）的两个硬要求：强制重新拉名单、绕过 ipCacheDays 的画像缓存。
// 增量模式在同一时刻必须仍然复用缓存（否则「三种模式」只是界面文案）。
func TestProfileModeForceRefreshesListAndBypassesCache(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	var fetches atomic.Int32
	inList := true
	svc := New(func(ctx context.Context) ([]string, error) {
		fetches.Add(1)
		if inList {
			return []string{"198.51.100.7"}, nil
		}
		return []string{"203.0.113.9"}, nil
	}, filepath.Join(t.TempDir(), "tor-exit-list.json"))
	current := time.Now()
	svc.SetClock(func() time.Time { return current })

	first, err := svc.ProfileMode(ctx, st, "198.51.100.7", 7*24*time.Hour, 24*time.Hour, false)
	if err != nil || !first.TorExit || first.Cached {
		t.Fatalf("首次判定应为命中且非缓存: %+v err=%v", first, err)
	}
	if got := fetches.Load(); got != 1 {
		t.Fatalf("首次判定应拉一次名单，实际 %d 次", got)
	}

	// 增量：名单与画像都在窗口内，不重新拉也不重新判。
	incremental, err := svc.ProfileMode(ctx, st, "198.51.100.7", 7*24*time.Hour, 24*time.Hour, false)
	if err != nil || !incremental.Cached {
		t.Fatalf("增量模式应复用画像: %+v err=%v", incremental, err)
	}
	if got := fetches.Load(); got != 1 {
		t.Fatalf("增量模式不得重新拉名单，实际 %d 次", got)
	}

	// 全量刷新：名单已变 + 画像仍在窗口内，但强制模式必须重新拉并重新判。
	inList = false
	forced, err := svc.ProfileMode(ctx, st, "198.51.100.7", 7*24*time.Hour, 24*time.Hour, true)
	if err != nil {
		t.Fatalf("全量刷新判定失败: %v", err)
	}
	if got := fetches.Load(); got != 2 {
		t.Fatalf("全量刷新必须重新拉名单，实际 %d 次", got)
	}
	if forced.Cached {
		t.Fatalf("全量刷新不得复用画像缓存: %+v", forced)
	}
	if forced.TorExit {
		t.Fatalf("名单已不含该 IP，全量刷新后应判为未命中: %+v", forced)
	}
	// 重新判定要落库：下一次增量读到的必须是新结论。
	after, err := svc.ProfileMode(ctx, st, "198.51.100.7", 7*24*time.Hour, 24*time.Hour, false)
	if err != nil || after.TorExit || !after.Cached {
		t.Fatalf("全量刷新应刷新落库画像: %+v err=%v", after, err)
	}
}

// 全量刷新遇到名单刷新失败仍然 fail-closed：不用旧名单硬判。
func TestProfileModeForceFailsClosedWhenRefreshFails(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "ipcheck.db"))
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	fail := false
	svc := New(func(ctx context.Context) ([]string, error) {
		if fail {
			return nil, errors.New("网络不可达")
		}
		return []string{"198.51.100.7"}, nil
	}, "")
	if _, err := svc.ProfileMode(ctx, st, "198.51.100.7", 7*24*time.Hour, 24*time.Hour, false); err != nil {
		t.Fatalf("首次判定失败: %v", err)
	}
	fail = true
	if _, err := svc.ProfileMode(ctx, st, "198.51.100.7", 7*24*time.Hour, 24*time.Hour, true); err == nil {
		t.Fatalf("全量刷新拉取失败时必须报错（Tor 维度 unknown），不得用旧名单给确定结论")
	}
}
