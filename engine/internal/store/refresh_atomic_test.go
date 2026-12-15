package store

import (
	"context"
	"testing"
)

var refreshAtomicSnapshot = []NodeRecord{
	{Name: "A 改名", Protocol: "ss", Host: "a.example.com", Port: 9001, Fingerprint: "fp-a", Credential: "secret-a"},
	{Name: "D", Protocol: "trojan", Host: "d.example.com", Port: 443, TLS: true, Fingerprint: "fp-d", Credential: "secret-d"},
}

func assertRefreshAtomicUnchanged(t *testing.T, s *Store, subID string, ids map[string]string) {
	t.Helper()
	byHost := nodesByHost(t, s, subID)
	if len(byHost) != len(ids) {
		t.Fatalf("回滚后应仍是原来的 %d 个节点，实际 %d", len(ids), len(byHost))
	}
	for _, node := range byHost {
		if ids[node.Name] != node.ID || node.Port != 8388 {
			t.Fatalf("回滚后节点应保留原 ID、名称与端口，实际 %+v", node)
		}
	}
	sub, err := s.GetSubscription(context.Background(), subID)
	if err != nil {
		t.Fatalf("读取订阅失败: %v", err)
	}
	if sub.NodeCount != len(ids) || sub.LastError != "旧错误" || sub.LastRefreshedAt != nil {
		t.Fatalf("回滚后订阅不应被记为刷新成功，实际 %+v", sub)
	}
}

func TestRefreshSubscriptionNodesRollsBackWhenFinalizeFails(t *testing.T) {
	for _, testCase := range []struct {
		name    string
		trigger string
	}{
		{
			name: "标记成功失败",
			trigger: `CREATE TRIGGER fail_refresh_finalize BEFORE UPDATE OF last_error ON subscriptions
				WHEN NEW.last_error = '' BEGIN SELECT RAISE(ABORT, 'injected mark failure'); END`,
		},
		{
			name: "读回失败",
			trigger: `CREATE TRIGGER fail_refresh_finalize AFTER UPDATE OF last_refreshed_at ON subscriptions
				BEGIN UPDATE subscriptions SET node_count = 'x' WHERE id = NEW.id; END`,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			ctx := context.Background()
			s := openTestStore(t)
			sub, err := s.CreateSubscription(ctx, Subscription{Name: "原子刷新", Kind: "url", Enabled: true})
			if err != nil {
				t.Fatalf("创建订阅失败: %v", err)
			}
			ids := seedRefreshNodes(t, s, sub.ID, []NodeRecord{
				{Name: "A", Protocol: "ss", Host: "a.example.com", Port: 8388, Fingerprint: "fp-a", Credential: "secret-a"},
				{Name: "B", Protocol: "ss", Host: "b.example.com", Port: 8388, Fingerprint: "fp-b", Credential: "secret-b"},
			})
			snapshot, err := s.GetSubscription(ctx, sub.ID)
			if err != nil {
				t.Fatalf("读取订阅快照失败: %v", err)
			}
			if err := s.MarkRefreshFailed(ctx, sub.ID, "旧错误", snapshot); err != nil {
				t.Fatalf("记录失败刷新出错: %v", err)
			}
			if _, err := s.db.ExecContext(ctx, testCase.trigger); err != nil {
				t.Fatalf("注入失败触发器失败: %v", err)
			}

			// 重新读取快照（MarkRefreshFailed 递增了 revision）
			snapshot, err = s.GetSubscription(ctx, sub.ID)
			if err != nil {
				t.Fatalf("重新读取订阅快照失败: %v", err)
			}
			if _, _, err := s.RefreshSubscriptionNodes(ctx, sub.ID, refreshAtomicSnapshot, snapshot); err == nil {
				t.Fatal("写入失败必须返回错误")
			}
			assertRefreshAtomicUnchanged(t, s, sub.ID, ids)

			if _, err := s.db.ExecContext(ctx, `DROP TRIGGER IF EXISTS fail_refresh_finalize`); err != nil {
				t.Fatalf("移除失败触发器失败: %v", err)
			}
			// 再次读取快照用于成功路径
			snapshot, err = s.GetSubscription(ctx, sub.ID)
			if err != nil {
				t.Fatalf("再次读取订阅快照失败: %v", err)
			}
			result, updated, err := s.RefreshSubscriptionNodes(ctx, sub.ID, refreshAtomicSnapshot, snapshot)
			if err != nil {
				t.Fatalf("移除触发器后刷新应成功: %v", err)
			}
			if result.Inserted != 1 || result.Duplicated != 1 || result.Removed != 1 {
				t.Fatalf("差集计数不对: %+v", result)
			}
			if updated.ID != sub.ID || updated.NodeCount != 2 || updated.LastError != "" || updated.LastRefreshedAt == nil {
				t.Fatalf("读回的订阅应反映提交后的状态，实际 %+v", updated)
			}
			stored, err := s.GetSubscription(ctx, sub.ID)
			if err != nil || stored.NodeCount != 2 || stored.LastError != "" || stored.LastRefreshedAt == nil {
				t.Fatalf("提交后的订阅与读回不一致，实际 %+v（err=%v）", stored, err)
			}
		})
	}
}

func TestRefreshSubscriptionNodesRejectsEmptySnapshot(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	sub, err := s.CreateSubscription(ctx, Subscription{Name: "空快照", Kind: "url", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	ids := seedRefreshNodes(t, s, sub.ID, []NodeRecord{
		{Name: "A", Protocol: "ss", Host: "a.example.com", Port: 8388, Fingerprint: "fp-a", Credential: "secret-a"},
	})
	snapshot, err := s.GetSubscription(ctx, sub.ID)
	if err != nil {
		t.Fatalf("读取订阅快照失败: %v", err)
	}
	if err := s.MarkRefreshFailed(ctx, sub.ID, "旧错误", snapshot); err != nil {
		t.Fatalf("记录失败刷新出错: %v", err)
	}
	if _, _, err := s.RefreshSubscriptionNodes(ctx, sub.ID, nil, snapshot); err == nil {
		t.Fatal("空输入必须返回错误")
	}
	assertRefreshAtomicUnchanged(t, s, sub.ID, ids)
}
