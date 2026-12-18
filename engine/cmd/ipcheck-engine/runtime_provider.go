package main

// 生产装配层：把 store 中的版本化规范运行配置接成 check.RuntimeProvider
// （订阅兼容设计 §7.2，任务「订阅兼容补缺 1：生产体检接入规范 RuntimeConfig」）。
//
// 三条纪律：
//   - canonical 记录必须反序列化、规范化，且 JSON 内版本与存储列版本一致、
//     Identity 与 config_revision 一致；任何损坏或不一致都 fail closed，
//     绝不回退到摘要凭据（KernelListener.Open 对错误不做 fallback）。
//   - legacy / incomplete / 缺失记录按既有兼容语义返回 found=false，由
//     KernelListener 走旧摘要路径；不伪造、不推导缺失的执行参数。
//   - 错误信息只带节点 ID 与字段名，绝不回显配置内容——值里可能含密码、
//     UUID 或公钥，错误会进日志、节点结果与 API 响应。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/nodeconfig"
	"ipcheck/engine/internal/store"
)

// storeRuntimeProvider 实现 check.RuntimeProvider。每次检查实时从 store 读
// 节点的规范运行配置：这份原文与凭据同级，只在内核配置生成内部短暂流转，
// 不在装配层缓存，避免拉长「配置已更新但内核还拿旧参数」的一致性窗口。
type storeRuntimeProvider struct {
	store *store.Store
}

// NodeRuntime 满足 check.RuntimeProvider。
//
// 返回 found=false 的**仅有的三种情况**（既有兼容语义，走旧摘要路径）：
//   - store 里没有这条节点（ErrNotFound，缺失）；
//   - 显式且干净的 legacy 记录：payload 空、version==0、revision 空；
//   - 显式且干净的 incomplete 记录：payload 空、version==0、revision 空。
//
// 其余一切情况要么返回合法配置，要么返回 error（fail closed，调用方不得
// 回退摘要凭据）：
//   - store 读取本身失败；
//   - canonical 记录缺字段（payload 空 / version<1 / revision 空）、损坏、
//     版本不一致或与修订标识不一致；
//   - legacy / incomplete 携带 payload、version 或 revision 的矛盾组合
//     （半截写入或被篡改——既不能当旧数据用，更不能把配置当真）；
//   - 未知的规范配置状态（包括空状态）。
func (p storeRuntimeProvider) NodeRuntime(ctx context.Context, id string) (check.NodeRuntime, bool, error) {
	record, err := p.store.NodeRuntimeConfig(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return check.NodeRuntime{}, false, nil
	}
	if err != nil {
		return check.NodeRuntime{}, false, fmt.Errorf("读取节点 %s 的运行配置失败: %w", id, err)
	}
	switch record.State {
	case store.ConfigStateCanonical:
		// canonical 必须字段完整；缺任何一项都是损坏状态，fail closed。
		// 这些检查必须在 Normalize 之前完成：Normalize 会把 version 0 补成
		// 当前版本，提前放行会让「版本为 0 的半截数据」伪装成合法配置。
		if len(record.Payload) == 0 {
			return check.NodeRuntime{}, false, errors.New("canonical 记录缺少配置原文")
		}
		if record.Version < 1 {
			return check.NodeRuntime{}, false, errors.New("canonical 记录缺少结构版本")
		}
		if strings.TrimSpace(record.Revision) == "" {
			return check.NodeRuntime{}, false, errors.New("canonical 记录缺少修订标识")
		}
		config, err := canonicalRuntimeFromRecord(record)
		if err != nil {
			return check.NodeRuntime{}, false, fmt.Errorf("节点 %s 的规范运行配置校验失败: %w", id, err)
		}
		return check.NodeRuntime{Config: config, State: check.RuntimeStateCanonical}, true, nil
	case store.ConfigStateLegacy, store.ConfigStateIncomplete:
		// 只有「干净」的旧数据/不完整记录才允许走兼容路径：任何携带配置
		// 原文、版本或修订标识的组合都是矛盾状态——既不能当旧数据（参数
		// 可能就在 payload 里），更不能把 payload 当 canonical 用（没有经过
		// 修订校验），一律 fail closed。
		if len(record.Payload) != 0 {
			return check.NodeRuntime{}, false, fmt.Errorf("%s 记录携带配置原文", record.State)
		}
		if record.Version != 0 {
			return check.NodeRuntime{}, false, fmt.Errorf("%s 记录携带结构版本", record.State)
		}
		if strings.TrimSpace(record.Revision) != "" {
			return check.NodeRuntime{}, false, fmt.Errorf("%s 记录携带修订标识", record.State)
		}
		return check.NodeRuntime{}, false, nil
	default:
		return check.NodeRuntime{}, false, fmt.Errorf("未知的规范配置状态 %q", record.State)
	}
}

// canonicalRuntimeFromRecord 反序列化并校验一条 canonical 记录。
//
// 调用前已由 NodeRuntime 保证：payload 非空、record.Version>=1、revision 非空。
// 本函数继续校验：
//  1. JSON 反序列化——半截/损坏数据在这里被拒绝；
//  2. JSON 内 version 必须与存储列 runtime_config_version 一致（两者都 >=1，
//     因此 Normalize 的「补默认版本」不会掩盖任何非法输入）；
//  3. Normalize 必须无诊断——canonical 记录在写入前已规范化，这里出现
//     字段级诊断说明数据被改动过或版本不兼容；
//  4. Identity 必须与 config_revision 一致——修订标识是写入时的配置身份，
//     不一致说明配置与修订不是同一份（半截写入或被篡改）。
//
// 任何一步失败都返回错误：宁可让该节点的检查失败，也不静默丢参数，
// 更不能改用摘要凭据（那会把 WS/REALITY/端口跳跃等参数全部丢掉）。
func canonicalRuntimeFromRecord(record store.NodeRuntimeConfigRecord) (*nodeconfig.RuntimeConfig, error) {
	var config nodeconfig.RuntimeConfig
	if err := json.Unmarshal(record.Payload, &config); err != nil {
		return nil, errors.New("规范配置不是合法的结构化 JSON")
	}
	if config.Version != record.Version {
		return nil, fmt.Errorf("配置版本 %d 与存储版本 %d 不一致", config.Version, record.Version)
	}
	normalized := config.Clone()
	if diags := normalized.Normalize(); len(diags) > 0 {
		fields := make([]string, 0, len(diags))
		for _, diag := range diags {
			fields = append(fields, diag.Field)
		}
		return nil, fmt.Errorf("规范配置未通过校验: %s", strings.Join(fields, "、"))
	}
	identity, err := normalized.Identity()
	if err != nil {
		return nil, errors.New("规范配置无法计算身份")
	}
	if identity != record.Revision {
		return nil, errors.New("规范配置与存储的修订标识不一致")
	}
	return &normalized, nil
}
