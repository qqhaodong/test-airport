// Package handshake 负责 Electron 与 Go 引擎之间的启动握手文件。
//
// 握手文件只包含 pid、端口、启动时间、版本与 baseUrl，不包含任何令牌。
// 写入使用同目录临时文件 + rename，权限固定 0600，避免半写与越权读取。
package handshake

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// Info 是 runtime/engine.json 的内容。
type Info struct {
	PID              int       `json:"pid"`
	Port             int       `json:"port"`
	StartedAt        time.Time `json:"startedAt"`
	ProcessCreatedAt time.Time `json:"processCreatedAt"` // 进程真实创建时间（Windows 用 GetProcessTimes）
	Version          string    `json:"version"`
	BaseURL          string    `json:"baseUrl"`
}

// FileName 是握手文件名，放在数据目录根部。
const FileName = "engine.json"

// FilePath 返回握手文件路径。
func FilePath(dataDir string) string {
	return filepath.Join(dataDir, FileName)
}

// Write 原子写入握手文件。
func Write(dataDir string, info Info) error {
	if err := info.validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}

	payload, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal handshake: %w", err)
	}
	payload = append(payload, '\n')

	tmp, err := os.CreateTemp(dataDir, ".engine.json.tmp-*")
	if err != nil {
		return fmt.Errorf("create temp handshake: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}

	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("chmod temp handshake: %w", err)
	}
	if _, err := tmp.Write(payload); err != nil {
		cleanup()
		return fmt.Errorf("write temp handshake: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync temp handshake: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close temp handshake: %w", err)
	}
	if err := os.Rename(tmpName, FilePath(dataDir)); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("rename handshake: %w", err)
	}
	return nil
}

// Read 读取并校验握手文件。
func Read(dataDir string) (Info, error) {
	var info Info
	raw, err := os.ReadFile(FilePath(dataDir))
	if err != nil {
		return info, fmt.Errorf("read handshake: %w", err)
	}
	if len(raw) > 1<<20 {
		return info, errors.New("handshake file too large")
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return info, fmt.Errorf("decode handshake: %w", err)
	}
	if err := info.validate(); err != nil {
		return info, err
	}
	return info, nil
}

// Remove 删除握手文件；文件不存在时视为成功。
func Remove(dataDir string) error {
	err := os.Remove(FilePath(dataDir))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove handshake: %w", err)
	}
	return nil
}

func (i Info) validate() error {
	if i.PID <= 0 {
		return errors.New("handshake: pid must be positive")
	}
	if i.Port <= 0 || i.Port > 65535 {
		return errors.New("handshake: port out of range")
	}
	if i.StartedAt.IsZero() {
		return errors.New("handshake: startedAt is required")
	}
	if i.ProcessCreatedAt.IsZero() {
		return errors.New("handshake: processCreatedAt is required")
	}
	if i.Version == "" {
		return errors.New("handshake: version is required")
	}
	return nil
}
