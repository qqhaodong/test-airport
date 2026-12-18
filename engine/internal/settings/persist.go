package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"ipcheck/engine/internal/store"
)

// storageKey 是设置文档在 settings 表里的键。
//
// 用「一个 JSON 文档」而不是「每个字段一行」：五组设置永远整体读写，
// 拆行会引入「只写成功一半」的中间态，恢复与备份也难保证原子性。
const storageKey = "settings.app"

// DocumentKey 暴露设置文档在 settings 表里的键名，供「一次事务写入多份数据」的
// 恢复流程复用；键名本身不是秘密，但仍只有 settings 包决定它。
const DocumentKey = storageKey

// documentVersion 是设置文档的版本；不认识就拒绝，不猜。
const documentVersion = 1

type document struct {
	Version   int       `json:"version"`
	UpdatedAt time.Time `json:"updatedAt"`
	Settings  Settings  `json:"settings"`
}

// Load 读出已保存的设置；从未保存过时返回 PRD 默认值（updatedAt 为零值）。
func Load(ctx context.Context, st *store.Store) (Settings, time.Time, error) {
	if st == nil {
		return Default(), time.Time{}, errors.New("settings: 缺少存储")
	}
	return LoadFrom(ctx, st)
}

// LoadFrom 从任意可读设置的存储里读出已保存的设置。
func LoadFrom(ctx context.Context, st interface {
	GetSetting(context.Context, string) (string, error)
}) (Settings, time.Time, error) {
	raw, err := st.GetSetting(ctx, storageKey)
	if errors.Is(err, store.ErrSettingNotFound) {
		return Default(), time.Time{}, nil
	}
	if err != nil {
		return Default(), time.Time{}, fmt.Errorf("settings: 读取设置失败: %w", err)
	}
	var doc document
	if err := json.Unmarshal([]byte(raw), &doc); err != nil {
		return Default(), time.Time{}, fmt.Errorf("settings: 已保存的设置不是合法 JSON: %w", err)
	}
	if doc.Version != documentVersion {
		return Default(), time.Time{}, fmt.Errorf("settings: 设置文档版本 %d 与当前支持的 %d 不一致", doc.Version, documentVersion)
	}
	return doc.Settings.Normalize(), doc.UpdatedAt, nil
}

// Save 校验并落库；校验失败不写任何东西，返回的错误可直接展示给用户。
//
// 顺序很重要：先 Validate 原始值，再 Normalize 后存储。
// 反过来的话 `Concurrency: 0` 会被 Normalize 补成 1，用户以为保存了 0 却看到 1。
func Save(ctx context.Context, st *store.Store, value Settings) (time.Time, error) {
	if st == nil {
		return time.Time{}, errors.New("settings: 缺少存储")
	}
	raw, err := Encode(value)
	if err != nil {
		return time.Time{}, err
	}
	if err := st.SetSetting(ctx, storageKey, raw); err != nil {
		return time.Time{}, err
	}
	return time.Now(), nil
}

// Encode 校验并把设置编成要落库的 JSON 文档，**不写库**。
//
// 备份恢复需要把「设置 + 门槛 + 定时任务」放进同一个事务：先在事务外把文档编好，
// 再交给 store 一次性写入，中途失败才能整体回滚。
func Encode(value Settings) (string, error) {
	if err := value.Validate(); err != nil {
		return "", err
	}
	normalized := value.Normalize()
	raw, err := json.Marshal(document{Version: documentVersion, UpdatedAt: time.Now(), Settings: normalized})
	if err != nil {
		return "", fmt.Errorf("settings: 序列化设置失败: %w", err)
	}
	return string(raw), nil
}
