package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// maxExitHistoryPerNode 是每个节点保留的出口记录条数。
//
// 漂移判定只需要「上一次」，但保留一小段历史才能回答「什么时候开始漂的」
// （报告里的对比与人工排查都要用）。20 条足够覆盖一次集中排查，也不会无限增长。
const maxExitHistoryPerNode = 20

// NodeExit 是「某节点某次已完成检查的出口 IP」记录（Word 5.2.2④ 的比对基线）。
type NodeExit struct {
	NodeID    string    `json:"nodeId"`
	RunID     string    `json:"runId"`
	ExitIP    string    `json:"exitIp"`
	CheckedAt time.Time `json:"checkedAt"`
}

// RecordNodeExit 写入一条出口记录（同一任务重复写入按覆盖处理），并裁剪旧记录。
func (s *Store) RecordNodeExit(ctx context.Context, record NodeExit) error {
	if strings.TrimSpace(record.NodeID) == "" {
		return errors.New("store: 出口记录缺少节点 id")
	}
	if strings.TrimSpace(record.RunID) == "" {
		return errors.New("store: 出口记录缺少任务 id")
	}
	if strings.TrimSpace(record.ExitIP) == "" {
		return errors.New("store: 出口记录缺少出口 IP")
	}
	checkedAt := record.CheckedAt
	if checkedAt.IsZero() {
		checkedAt = time.Now()
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO node_exit_history (node_id, run_id, exit_ip, checked_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(node_id, run_id) DO UPDATE SET exit_ip = excluded.exit_ip, checked_at = excluded.checked_at`,
		record.NodeID, record.RunID, record.ExitIP, checkedAt.UTC().Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("store: 写入出口记录失败: %w", err)
	}
	// 有界：每个节点只留最近 maxExitHistoryPerNode 条。
	if _, err := s.db.ExecContext(ctx, `DELETE FROM node_exit_history
		WHERE node_id = ? AND run_id NOT IN (
			SELECT run_id FROM node_exit_history WHERE node_id = ?
			ORDER BY checked_at DESC, rowid DESC LIMIT ?
		)`, record.NodeID, record.NodeID, maxExitHistoryPerNode); err != nil {
		return fmt.Errorf("store: 裁剪出口记录失败: %w", err)
	}
	return nil
}

// LastNodeExit 返回该节点最近一次已完成检查的出口记录；没有记录时返回 ErrNotFound。
func (s *Store) LastNodeExit(ctx context.Context, nodeID string) (NodeExit, error) {
	rows, err := s.ListNodeExits(ctx, nodeID, 1)
	if err != nil {
		return NodeExit{}, err
	}
	if len(rows) == 0 {
		return NodeExit{}, ErrNotFound
	}
	return rows[0], nil
}

// ListNodeExits 按时间倒序返回该节点的出口记录（最多 limit 条）。
func (s *Store) ListNodeExits(ctx context.Context, nodeID string, limit int) ([]NodeExit, error) {
	if strings.TrimSpace(nodeID) == "" {
		return nil, errors.New("store: 查询出口记录缺少节点 id")
	}
	if limit <= 0 || limit > maxExitHistoryPerNode {
		limit = maxExitHistoryPerNode
	}
	rows, err := s.db.QueryContext(ctx, `SELECT node_id, run_id, exit_ip, checked_at
		FROM node_exit_history WHERE node_id = ?
		ORDER BY checked_at DESC, rowid DESC LIMIT ?`, nodeID, limit)
	if err != nil {
		return nil, fmt.Errorf("store: 读取出口记录失败: %w", err)
	}
	defer rows.Close()
	out := make([]NodeExit, 0, limit)
	for rows.Next() {
		var item NodeExit
		var checkedAt string
		if err := rows.Scan(&item.NodeID, &item.RunID, &item.ExitIP, &checkedAt); err != nil {
			return nil, err
		}
		item.CheckedAt = parseTime(checkedAt)
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return out, nil
		}
		return nil, err
	}
	return out, nil
}
