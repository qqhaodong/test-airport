package store

import (
	"context"
	"database/sql"
)

// ExecForTest 执行原始 SQL（仅用于测试，如故障注入 trigger）。
// 生产代码不应调用此方法；它只在测试中用于设置测试前提条件。
func (s *Store) ExecForTest(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return s.db.ExecContext(ctx, query, args...)
}

// QueryRowForTest 执行原始查询并返回单行（仅用于测试）。
func (s *Store) QueryRowForTest(ctx context.Context, query string, args ...any) *sql.Row {
	return s.db.QueryRowContext(ctx, query, args...)
}
