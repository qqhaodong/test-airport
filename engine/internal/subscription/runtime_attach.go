package subscription

// 摘要节点与规范运行配置的配对。
//
// 为什么在解析层配对而不是在落库前按「协议 + 地址 + 端口」倒推：一个订阅里
// 经常出现同一 host:port 的多个条目（不同 WS path / 不同 SNI / 不同 short-id），
// 靠摘要字段反查会把配置挂到错误的节点上。解析时逐条目同时产出摘要与规范配置，
// 才是一对一、可复现的配对。
//
// 配对失败（规范配置有问题）时只把 Config 留空：摘要节点仍然可用，落库时会
// 被标成「本次未生成完整参数」并要求重新导入，不在这里伪造默认值。

import (
	"gopkg.in/yaml.v3"
)

// attachURIConfig 用规范解析器为同一条链接补上执行配置。
// 摘要解析与规范解析各自独立成功才算配对成功：任何一侧失败都不猜。
// 配对成功后重算指纹：fingerprint 首次计算时 Config 还没挂上，只有这里
// 重算才能把规范 Identity（WS path/SNI/REALITY/端口集合）并入去重口径。
func attachURIConfig(node Node, raw string) Node {
	cfg, err := ParseURIConfig(raw)
	if err != nil {
		return node
	}
	node.Config = &cfg
	node.Fingerprint = fingerprint(node)
	return node
}

// attachClashConfig 用规范解析器为同一条 proxies 条目补上执行配置。
// 与 parseClashYAMLConfigs 共用 clashConfig，保证「存进库的配置」和
// 「解析层报告的字段级问题」出自同一套规则。配对失败时把字段级问题
// 作为 Issue 带回（带字段名与行号），调用方不再静默降级。
func attachClashConfig(node Node, entry *yaml.Node) (Node, []Issue) {
	cfg, problems := clashConfig(entry)
	if len(problems) > 0 {
		issues := make([]Issue, 0, len(problems))
		for _, problem := range problems {
			issues = append(issues, problemIssue(problem, entry.Line))
		}
		return node, issues
	}
	cfg.Name = defaultName(cfg.Name, cfg.Server.Host, cfg.Server.Port)
	if diags := cfg.Normalize(); len(diags) > 0 {
		return node, problemIssues(diagnosticsToProblems(diags, entry.Line))
	}
	node.Config = &cfg
	node.Fingerprint = fingerprint(node)
	return node, nil
}

// problemIssues 把 ConfigProblem 列表转成 Issue 列表。
func problemIssues(problems []ConfigProblem) []Issue {
	issues := make([]Issue, 0, len(problems))
	for _, problem := range problems {
		issues = append(issues, problemIssue(problem, 0))
	}
	return issues
}
