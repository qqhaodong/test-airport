package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// IPProfile 是一个出口 IP 的画像：是否命中 Tor 出口名单、画像生成时间。
// 只存结论与时间，不存任何凭据或名单正文。
type IPProfile struct {
	IP        string    `json:"ip"`
	TorExit   bool      `json:"torExit"`
	CheckedAt time.Time `json:"checkedAt"`
}

// GetIPProfile 读取出口 IP 画像；没有就返回 ErrNotFound。
func (s *Store) GetIPProfile(ctx context.Context, ip string) (IPProfile, error) {
	var profile IPProfile
	var torExit int
	var checkedAt string
	err := s.db.QueryRowContext(ctx,
		`SELECT ip, tor_exit, checked_at FROM ip_profiles WHERE ip = ?`, ip).
		Scan(&profile.IP, &torExit, &checkedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return IPProfile{}, ErrNotFound
	}
	if err != nil {
		return IPProfile{}, fmt.Errorf("store: 读取 IP 画像失败: %w", err)
	}
	profile.TorExit = torExit == 1
	profile.CheckedAt = parseTime(checkedAt)
	return profile, nil
}

// UpsertIPProfile 写入（或刷新）出口 IP 画像。
func (s *Store) UpsertIPProfile(ctx context.Context, profile IPProfile) error {
	if profile.IP == "" {
		return errors.New("store: IP 画像缺少 IP")
	}
	if profile.CheckedAt.IsZero() {
		profile.CheckedAt = time.Now()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO ip_profiles (ip, tor_exit, checked_at) VALUES (?, ?, ?)
		 ON CONFLICT(ip) DO UPDATE SET tor_exit = excluded.tor_exit, checked_at = excluded.checked_at`,
		profile.IP, boolToInt(profile.TorExit), profile.CheckedAt.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("store: 写入 IP 画像失败: %w", err)
	}
	return nil
}
