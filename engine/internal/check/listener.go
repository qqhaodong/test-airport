package check

import (
	"context"
	"fmt"

	"ipcheck/engine/internal/kernel"
	"ipcheck/engine/internal/nodeconfig"
)

// RuntimeStateCanonical 与 store.ConfigStateCanonical 是同一个状态词汇。
// check 不反向依赖 store，用常量+契约测试保持两侧一致：只有 canonical 状态
// 的规范配置才会注入内核，其余状态（incomplete/legacy/缺失）一律回退旧摘要
// 路径，绝不伪造执行参数。
const RuntimeStateCanonical = "canonical"

// NodeRuntime 是 RuntimeProvider 返回的中性视图：check 不 import store，
// 由装配层把 store.NodeRuntimeConfigRecord 转成本结构。
type NodeRuntime struct {
	Config *nodeconfig.RuntimeConfig
	State  string
}

// RuntimeProvider 读取节点的规范运行配置及其状态。
// found=false 表示节点没有规范配置记录（旧数据），调用方回退摘要凭据路径。
type RuntimeProvider interface {
	NodeRuntime(ctx context.Context, id string) (NodeRuntime, bool, error)
}

// SecretProvider 读取节点凭据。实现方（store）必须只返回本机数据库里的值，
// 不经过任何 API 序列化。
type SecretProvider interface {
	NodeSecret(ctx context.Context, id string) (string, error)
}

// KernelListener 把 kernel.Manager 接成 check.Listener。
//
// 这一层存在的原因：`check` 不该知道 mihomo 怎么配、怎么装；`kernel` 也不该
// 依赖 `check` 的类型。两边各用一个自己的结构体，在中间做一次显式转换。
//
// 内核缺失（未安装 / 锁里没有官方摘要 / 平台不支持）时，Open 返回的是**真实错误**，
// 由执行器写进节点结果；不允许退化成"没有结果也算通"。
type KernelListener struct {
	Manager *kernel.Manager
	Secrets SecretProvider
	// Runtimes 提供规范运行配置（可选）：注入后 canonical 状态的节点走
	// 统一生成器（保留 WS/SNI/REALITY/端口跳跃），其余节点仍走 Secrets 的
	// 旧摘要路径。为 nil 时全部节点走旧路径（生产装配未接线前的行为不变）。
	Runtimes RuntimeProvider
	// RebuildPorts 在每次任务开始时按当前设置重建内核端口池（可选）。
	// 由装配层注入，check 包因此不需要知道设置存在哪儿。
	RebuildPorts func()
}

// PreparePorts 满足 PortPreparer；未注入时什么也不做（沿用启动时的池）。
func (l KernelListener) PreparePorts() {
	if l.RebuildPorts != nil {
		l.RebuildPorts()
	}
}

// Open 为节点拉起独占内核并返回回环端点。
// cleanup 返回错误表示清理失败（进程未停止、日志未关闭等），调用方可记录并重试。
func (l KernelListener) Open(ctx context.Context, node NodeRef) (Endpoint, func() error, error) {
	if l.Manager == nil {
		return Endpoint{}, func() error { return nil }, ErrKernelUnavailable
	}
	credential := ""
	var config *nodeconfig.RuntimeConfig
	if l.Runtimes != nil {
		nodeRuntime, found, err := l.Runtimes.NodeRuntime(ctx, node.ID)
		if err != nil {
			// 读不到就如实报错：配置内容不进错误信息（可能含凭据）。
			// 与 OpenNode 失败一致包装 ErrKernelUnavailable，调用方统一可判。
			return Endpoint{}, func() error { return nil }, fmt.Errorf("%w: 读取节点运行配置失败: %w", ErrKernelUnavailable, err)
		}
		if found && nodeRuntime.State == RuntimeStateCanonical && nodeRuntime.Config != nil {
			config = nodeRuntime.Config
		}
	}
	if config == nil {
		// 旧摘要路径：只有没有可用规范配置时才取摘要凭据。
		if l.Secrets != nil {
			value, err := l.Secrets.NodeSecret(ctx, node.ID)
			if err != nil {
				// 凭据不在错误信息里回显：错误会被写进节点结果、进日志、进响应。
				return Endpoint{}, func() error { return nil }, fmt.Errorf("check: 读取节点凭据失败: %w", err)
			}
			credential = value
		}
	}
	endpoint, cleanup, err := l.Manager.OpenNode(ctx, kernel.NodeSpec{
		ID:         node.ID,
		Name:       node.Name,
		Protocol:   node.Protocol,
		Host:       node.Host,
		Port:       node.Port,
		Credential: credential,
		Config:     config,
	})
	if err != nil {
		// 双 %w：调用方既能 errors.Is(ErrKernelUnavailable)，也能识别底层 kernel 错误。
		return Endpoint{}, cleanup, fmt.Errorf("%w: %w", ErrKernelUnavailable, err)
	}
	return Endpoint{Kind: endpoint.Kind, Addr: endpoint.Addr}, cleanup, nil
}
