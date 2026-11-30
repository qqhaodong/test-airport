package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ErrImportRequestConflict 表示同一请求键被用于不同的导入参数。
var ErrImportRequestConflict = errors.New("store: import request id conflict")

type importQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func lookupImport(ctx context.Context, q importQueryer, key, hash string) ([]byte, error) {
	var savedHash, response string
	err := q.QueryRowContext(ctx, `SELECT request_hash, response FROM subscription_import_requests WHERE request_id = ?`, key).Scan(&savedHash, &response)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if savedHash != hash {
		return nil, ErrImportRequestConflict
	}
	if !json.Valid([]byte(response)) {
		return nil, errors.New("store: 导入请求响应损坏")
	}
	return []byte(response), nil
}

func (s *Store) FindSubscriptionImport(ctx context.Context, key, hash string) ([]byte, error) {
	return lookupImport(ctx, s.db, key, hash)
}

// CreateSubscriptionImport 把导入的订阅、节点、请求配置和可重放响应一并提交。
// 网络下载、解析均应在进入事务前完成；出错或请求取消时整笔回滚。
func (s *Store) CreateSubscriptionImport(ctx context.Context, key, hash string, sub Subscription, records []NodeRecord, profile string, response func(Subscription, []Node) ([]byte, error)) ([]byte, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if existing, err := lookupImport(ctx, tx, key, hash); err == nil {
		return existing, nil
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if len(records) == 0 {
		return nil, errors.New("store: 导入节点为空")
	}
	if sub.ID == "" {
		sub.ID = NewID("sub")
	}
	now := time.Now().UTC()
	sub.CreatedAt, sub.UpdatedAt = now, now
	_, err = tx.ExecContext(ctx, `INSERT INTO subscriptions
		(id, name, kind, url, enabled, node_count, last_error, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 0, '', ?, ?)`, sub.ID, sub.Name, sub.Kind, sub.URL, boolToInt(sub.Enabled), nowText(), nowText())
	if err != nil {
		return nil, err
	}
	if _, err = replaceNodesTx(ctx, tx, sub.ID, records); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)`, "subscription_profile:"+sub.ID, profile, nowText()); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE subscriptions SET last_refreshed_at = ?, last_error = '', updated_at = ? WHERE id = ?`, nowText(), nowText(), sub.ID); err != nil {
		return nil, err
	}
	updated, err := scanSubscription(tx.QueryRowContext(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions WHERE id = ?`, sub.ID))
	if err != nil {
		return nil, err
	}
	nodes, err := listNodesPage(ctx, tx, NodeFilter{SubscriptionID: sub.ID, Limit: 500})
	if err != nil {
		return nil, err
	}
	payload, err := response(updated, nodes)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO subscription_import_requests (request_id, request_hash, response) VALUES (?, ?, ?)`, key, hash, string(payload)); err != nil {
		return nil, fmt.Errorf("store: 保存导入请求失败: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return payload, nil
}
