package store

import (
	"context"
	"testing"
	"time"
)

// 表29/30：订阅自动更新频率要能落库、算出下次时间，并在非法时整条拒绝。
func TestSubscriptionScheduleUpdateIsAtomic(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, err := s.CreateSubscription(ctx, Subscription{Name: "机场", Kind: "url", URL: "https://example.com/sub", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}

	cron := "0 */6 * * *"
	auto := true
	updated, err := s.UpdateSubscriptionFull(ctx, sub.ID, nil, nil, nil, &cron, &auto)
	if err != nil {
		t.Fatalf("设置更新频率失败: %v", err)
	}
	if updated.UpdateCron != cron || !updated.AutoCheck || updated.NextUpdateAt == nil {
		t.Fatalf("频率/关联体检/下次时间应落库，实际 %+v", updated)
	}
	if !updated.NextUpdateAt.After(time.Now()) {
		t.Fatalf("下次更新时间应在未来，实际 %v", updated.NextUpdateAt)
	}

	// 非法 Cron：五列一次性拒绝，任何字段都不得部分写入。
	// 参数顺序是 (ctx, id, name, url, enabled, updateCron, autoCheck)；
	// 之前把 name 传到了 url 位置，实际没测到「改名 + 非法 Cron」这条回归。
	name := "改名了"
	changedURL := "https://example.com/changed"
	disabled := false
	bad := "0 9 * *"
	noAuto := false
	if _, err := s.UpdateSubscriptionFull(ctx, sub.ID, &name, &changedURL, &disabled, &bad, &noAuto); err == nil {
		t.Fatalf("非法 Cron 必须报错")
	}
	after, err := s.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}
	if after.Name != "机场" {
		t.Fatalf("非法请求不得改掉名称，实际 name=%q", after.Name)
	}
	if after.URL != "https://example.com/sub" {
		t.Fatalf("非法请求不得改掉地址，实际 url=%q", after.URL)
	}
	if !after.Enabled {
		t.Fatalf("非法请求不得改掉启停，实际 enabled=%v", after.Enabled)
	}
	if after.UpdateCron != cron {
		t.Fatalf("非法请求不得改掉频率，实际 cron=%q", after.UpdateCron)
	}
	if !after.AutoCheck {
		t.Fatalf("非法请求不得改掉关联体检，实际 autoCheck=%v", after.AutoCheck)
	}
	if after.NextUpdateAt == nil || updated.NextUpdateAt == nil ||
		!after.NextUpdateAt.Equal(*updated.NextUpdateAt) {
		t.Fatalf("非法请求不得改掉下次更新时间，实际 %v（原 %v）", after.NextUpdateAt, updated.NextUpdateAt)
	}

	// 清空频率：下次时间必须一起清掉，否则界面会显示一个永远不会触发的旧时间。
	empty := ""
	cleared, err := s.UpdateSubscriptionFull(ctx, sub.ID, nil, nil, nil, &empty, nil)
	if err != nil {
		t.Fatalf("清空频率失败: %v", err)
	}
	if cleared.UpdateCron != "" || cleared.NextUpdateAt != nil {
		t.Fatalf("清空频率应同时清掉下次时间，实际 %+v", cleared)
	}
}

// 调度器到期查询只认「已启用 + 有频率 + 已到点」的订阅。
func TestDueSubscriptionsFiltersDisabledAndFuture(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	makeSub := func(name string, enabled bool) Subscription {
		t.Helper()
		sub, err := s.CreateSubscription(ctx, Subscription{Name: name, Kind: "url", URL: "https://example.com/" + name, Enabled: enabled})
		if err != nil {
			t.Fatalf("创建订阅失败: %v", err)
		}
		return sub
	}
	due := makeSub("due", true)
	cron := "0 9 * * *"
	if _, err := s.UpdateSubscriptionFull(ctx, due.ID, nil, nil, nil, &cron, nil); err != nil {
		t.Fatalf("设置频率失败: %v", err)
	}
	dueSnapshot, err := s.GetSubscription(ctx, due.ID)
	if err != nil {
		t.Fatalf("读取 due 快照失败: %v", err)
	}
	if err := s.SetSubscriptionNextUpdate(ctx, due.ID, time.Now().Add(-time.Hour), dueSnapshot); err != nil {
		t.Fatalf("设为已到点失败: %v", err)
	}
	future := makeSub("future", true)
	if _, err := s.UpdateSubscriptionFull(ctx, future.ID, nil, nil, nil, &cron, nil); err != nil {
		t.Fatalf("设置频率失败: %v", err)
	}
	disabled := makeSub("disabled", false)
	if _, err := s.UpdateSubscriptionFull(ctx, disabled.ID, nil, nil, nil, &cron, nil); err != nil {
		t.Fatalf("设置频率失败: %v", err)
	}
	disabledSnapshot, err := s.GetSubscription(ctx, disabled.ID)
	if err != nil {
		t.Fatalf("读取 disabled 快照失败: %v", err)
	}
	if err := s.SetSubscriptionNextUpdate(ctx, disabled.ID, time.Now().Add(-time.Hour), disabledSnapshot); err != nil {
		t.Fatalf("设为已到点失败: %v", err)
	}

	items, err := s.DueSubscriptions(ctx, time.Now())
	if err != nil {
		t.Fatalf("查询到期订阅失败: %v", err)
	}
	if len(items) != 1 || items[0].ID != due.ID {
		t.Fatalf("只应返回启用且到点的那一条，实际 %+v", items)
	}
}
