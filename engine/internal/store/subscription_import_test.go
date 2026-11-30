package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

func TestSubscriptionImportRollsBackSubscriptionAndNodesOnFailure(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sub := Subscription{Name: "test", Kind: "paste", Enabled: true}
	valid := NodeRecord{Name: "a", Protocol: "ss", Host: "example.com", Port: 443, Fingerprint: "a"}
	invalid := NodeRecord{Name: "b", Protocol: "ss", Host: "example.com", Port: 443, Fingerprint: "b", RuntimeConfig: []byte(`invalid`)}
	makeResponse := func(Subscription, []Node) ([]byte, error) { return []byte(`{"ok":true}`), nil }
	if _, err = s.CreateSubscriptionImport(ctx, "key", "hash", sub, []NodeRecord{valid, invalid}, `{}`, makeResponse); err == nil {
		t.Fatal("非法节点应使整笔导入失败")
	}
	if count, err := s.CountSubscriptions(ctx); err != nil || count != 0 {
		t.Fatalf("订阅应回滚：count=%d err=%v", count, err)
	}
	if count, err := s.CountNodes(ctx); err != nil || count != 0 {
		t.Fatalf("节点应回滚：count=%d err=%v", count, err)
	}
	if _, err := s.FindSubscriptionImport(ctx, "key", "hash"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("失败不得留下完成记录：%v", err)
	}
	if _, err = s.CreateSubscriptionImport(ctx, "key", "hash", sub, []NodeRecord{valid}, `{}`, makeResponse); err != nil {
		t.Fatalf("失败后同键重试应成功：%v", err)
	}
}

func TestCorruptImportResponseDoesNotAppearMissing(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.db.ExecContext(ctx, `INSERT INTO subscription_import_requests (request_id, request_hash, response) VALUES (?, ?, ?)`, "key", "hash", "{"); err != nil {
		t.Fatal(err)
	}
	_, err = s.FindSubscriptionImport(ctx, "key", "hash")
	if err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("损坏的历史响应必须作为错误而不是未找到：%v", err)
	}
}
