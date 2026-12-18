package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/ippic"
	"ipcheck/engine/internal/settings"
	"ipcheck/engine/internal/store"
)

// 设置调度与备份专项：设置持久化重启后必须真实生效。
//
// 既有覆盖（本测试不重复）：api 层 TestSettingsEndpointPersistsAcrossRestart
// 证明设置跨重启还在库里；TestScoringWeightsChangeRecommendationTotal 证明评分
// 权重进入推荐口径；internal/check 的 Configure 系列测试证明任务开始时会重读目标。
// 本测试补上链条最后一环：重启后从库里 Load 出的设置，经 applyEndpoints（main.go
// 装配 executor.Configure 用的同一函数）映射成真实探测目标——端点与超时逐项生效。
//
// 边界（如实记录）：缓存有效期（IPCacheDays/TorListHours）与安全（LANAccess 保存
// 即拒绝）由 settings 校验测试覆盖；本测试不断言内核缓存 TTL 的运行时真值。
func TestSavedSettingsShapeRealRunTargetsAfterRestart(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")

	// 第一次启动：保存一套与默认不同的端点与超时。
	first, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	saved := settings.Default()
	saved.Endpoints.Google = "https://restart-a.example/generate_204"
	saved.Endpoints.ChatGPT = "https://restart-b.example/models"
	saved.Endpoints.Claude = "https://restart-c.example/organizations"
	saved.Endpoints.Gemini = "https://restart-d.example/v1beta/models"
	saved.Endpoints.SpeedTest = "https://restart-e.example/down"
	saved.Run.RequestTimeout = 45
	saved.Run.ConnectTimeout = 9
	if _, err := settings.Save(ctx, first, saved); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}

	// 模拟重启：重新打开库，再走 Load → applyEndpoints（与 executor.Configure 同路径）。
	reopened, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重启后打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	loaded, _, err := settings.Load(ctx, reopened)
	if err != nil {
		t.Fatalf("重启后读取设置失败: %v", err)
	}
	if loaded.Endpoints.Google != saved.Endpoints.Google || loaded.Run.RequestTimeout != 45 {
		t.Fatalf("重启后应读到保存的设置，实际端点 %q 超时 %d", loaded.Endpoints.Google, loaded.Run.RequestTimeout)
	}

	targets := applyEndpoints(check.DefaultTargets(), loaded)
	if targets.AI["chatgpt"].URL != "https://restart-b.example/models" {
		t.Fatalf("ChatGPT 端点应为保存值，实际 %q", targets.AI["chatgpt"].URL)
	}
	if targets.AI["claude"].URL != "https://restart-c.example/organizations" {
		t.Fatalf("Claude 端点应为保存值，实际 %q", targets.AI["claude"].URL)
	}
	if targets.AI["gemini"].URL != "https://restart-d.example/v1beta/models" {
		t.Fatalf("Gemini 端点应为保存值，实际 %q", targets.AI["gemini"].URL)
	}
	if targets.Latency.URL != "https://restart-a.example/generate_204" {
		t.Fatalf("延迟端点应为保存值，实际 %q", targets.Latency.URL)
	}
	if targets.Speed != "https://restart-e.example/down" {
		t.Fatalf("测速端点应为保存值，实际 %q", targets.Speed)
	}
	if targets.Timeout != 45*time.Second {
		t.Fatalf("请求超时应为保存的 45s，实际 %v", targets.Timeout)
	}
	if targets.DialTimeout != 9*time.Second {
		t.Fatalf("连接超时应为保存的 9s，实际 %v", targets.DialTimeout)
	}

	// 判定口径不能被端点换掉：Markers 仍由代码保证（applyEndpoints 只换 URL）。
	if len(targets.AI["chatgpt"].Markers) == 0 {
		t.Fatal("换端点不得清空判定规则：AI 探针的 Markers 必须保留")
	}
}

// attempt2/rework1：ipCacheDays 的运行时消费——画像复用窗口由「当前设置」决定，
// 画像落库跨重启生效；设置保存后下一次判定即按新窗口执行。
// torListHours 的消费（名单刷新周期）由 internal/ippic 的 EnsureList TTL 测试覆盖；
// 本测试补齐「设置 → 重启 → adapter → 真实判定」这一段。
func TestIPProfileAdapterUsesSavedSettingsAfterRestart(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")

	// 第一次启动：ipCacheDays=365 天（长窗口）。
	first, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	saved := settings.Default()
	saved.Data.IPCacheDays = 365
	if _, err := settings.Save(ctx, first, saved); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}

	// 重启：重新打开库；名单内容可控（注入拉取器，不碰真实网络）。
	reopened, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重启后打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	inList := true
	svc := ippic.New(func(ctx context.Context) ([]string, error) {
		if inList {
			return []string{"198.51.100.7"}, nil
		}
		return []string{"203.0.113.9"}, nil
	}, "")
	adapter := ipProfileAdapter{svc: svc, st: reopened, load: func() settings.Settings {
		current, _, err := settings.Load(ctx, reopened)
		if err != nil {
			t.Fatalf("读取设置失败: %v", err)
		}
		return current
	}}

	// 种画像：2 天前判定为 Tor 出口（当时名单里有它）。
	if err := reopened.UpsertIPProfile(ctx, store.IPProfile{
		IP: "198.51.100.7", TorExit: true, CheckedAt: time.Now().Add(-48 * time.Hour),
	}); err != nil {
		t.Fatalf("种画像失败: %v", err)
	}
	// 名单现在已不含该 IP；ipCacheDays=365 → 窗口内复用画像 → 仍判命中。
	inList = false
	verdict := adapter.ProfileFor(ctx, "198.51.100.7")
	if verdict.Status != check.TorHit {
		t.Fatalf("长窗口内应复用画像（设置驱动），实际 %+v", verdict)
	}

	// 设置改为 1 天并保存：下一次判定立即按新窗口执行（48 小时 > 1 天 → 窗口外），
	// 按当前名单重新判定 → 不再命中。
	updated := settings.Default()
	updated.Data.IPCacheDays = 1
	if _, err := settings.Save(ctx, reopened, updated); err != nil {
		t.Fatalf("保存新设置失败: %v", err)
	}
	verdict = adapter.ProfileFor(ctx, "198.51.100.7")
	if verdict.Status != check.TorMiss {
		t.Fatalf("窗口改为 1 天后应按当前名单重新判定（不命中），实际 %+v", verdict)
	}
}
