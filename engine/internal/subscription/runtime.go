package subscription

import (
	"errors"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"ipcheck/engine/internal/nodeconfig"
)

// ConfigProblem 是「一条订阅条目无法映射为规范运行配置」的字段级问题。
// Line 为 YAML 键所在行或链接在正文中的行号；0 表示单条链接解析时不适用。
type ConfigProblem struct {
	nodeconfig.Diagnostic
	Line int
}

// ConfigError 汇总一条条目的全部字段级问题；错误文本只含字段名与规则，
// 不回显密码、UUID、公钥等参数值。
type ConfigError struct {
	Problems []ConfigProblem
}

func (e *ConfigError) Error() string {
	parts := make([]string, 0, len(e.Problems))
	for _, problem := range e.Problems {
		if problem.Field == "" {
			parts = append(parts, problem.Message)
			continue
		}
		parts = append(parts, "字段 "+problem.Field+"："+problem.Message)
	}
	return strings.Join(parts, "；")
}

// issueKind 把规范诊断代码映射到既有 Issue.Kind 词汇。
func issueKind(code string) string {
	switch code {
	case nodeconfig.CodeMissing:
		return "missing_field"
	case nodeconfig.CodeUnsupported:
		return "unsupported_field"
	case nodeconfig.CodeConflict:
		return "conflicting_field"
	case nodeconfig.CodeInvalid:
		return "invalid_field"
	default:
		return "malformed"
	}
}

func problemIssue(problem ConfigProblem, fallbackLine int) Issue {
	line := problem.Line
	if line == 0 {
		line = fallbackLine
	}
	reason := problem.Message
	if problem.Field != "" {
		reason = "字段 " + problem.Field + "：" + problem.Message
	}
	return Issue{Line: line, Field: problem.Field, Kind: issueKind(problem.Code), Reason: reason}
}

func diagnosticsToProblems(diags []nodeconfig.Diagnostic, line int) []ConfigProblem {
	problems := make([]ConfigProblem, 0, len(diags))
	for _, diag := range diags {
		problems = append(problems, ConfigProblem{Diagnostic: diag, Line: line})
	}
	return problems
}

// preparePayload 完成 BOM/空白处理与格式识别：YAML、链接列表或 base64 包裹的内容。
// 摘要解析（ParsePayload）与规范解析（ParsePayloadConfigs）共用同一入口。
func preparePayload(body []byte) (string, bool, error) {
	text := strings.TrimSpace(strings.TrimPrefix(string(body), utf8BOM))
	if text == "" {
		return "", false, &ParseError{Kind: "empty", Message: "订阅内容为空"}
	}
	if looksLikeClashYAML(text) {
		return text, true, nil
	}
	if !strings.Contains(text, "://") {
		decoded, err := decodeBase64Loose(text)
		if err != nil {
			return "", false, &ParseError{Kind: "malformed", Message: "内容既不是链接列表、YAML，也不是可解码的 base64"}
		}
		text = strings.TrimSpace(decoded)
		if looksLikeClashYAML(text) {
			return text, true, nil
		}
	}
	return text, false, nil
}

// ParseURIConfig 把一条分享链接解析为版本化规范配置。
//
// 与返回摘要 Node 的 ParseURI 不同，这里保留 WS 的 path/headers、TLS 的
// SNI/ALPN/指纹、REALITY 公钥与 short-id、Hysteria2 的端口集合等执行所需参数。
func ParseURIConfig(raw string) (nodeconfig.RuntimeConfig, error) {
	line := strings.TrimSpace(raw)
	if line == "" {
		return nodeconfig.RuntimeConfig{}, &ParseError{Kind: "empty", Message: "链接为空"}
	}
	scheme := strings.ToLower(line)
	if index := strings.Index(scheme, "://"); index > 0 {
		scheme = scheme[:index]
	} else {
		return nodeconfig.RuntimeConfig{}, &ParseError{Kind: "malformed", Message: "缺少协议前缀（应为 ss:// 等）"}
	}

	var (
		cfg      nodeconfig.RuntimeConfig
		problems []ConfigProblem
	)
	switch scheme {
	case "vless":
		cfg, problems = vlessConfigFromURI(line)
	case "hysteria2", "hy2":
		cfg, problems = hysteria2ConfigFromURI(line)
	case "ss":
		cfg, problems = shadowsocksConfigFromURI(line)
	case "vmess":
		cfg, problems = vmessConfigFromURI(line)
	case "trojan":
		cfg, problems = trojanConfigFromURI(line)
	case "socks5":
		cfg, problems = socks5ConfigFromURI(line)
	default:
		return nodeconfig.RuntimeConfig{}, &ParseError{
			Kind:    "unsupported_scheme",
			Message: "不支持的协议：" + sanitizeProtocolName(scheme),
		}
	}
	if len(problems) > 0 {
		return nodeconfig.RuntimeConfig{}, &ConfigError{Problems: problems}
	}

	cfg.Name = defaultName(cfg.Name, cfg.Server.Host, cfg.Server.Port)
	if diags := cfg.Normalize(); len(diags) > 0 {
		return nodeconfig.RuntimeConfig{}, &ConfigError{Problems: diagnosticsToProblems(diags, 0)}
	}
	return cfg, nil
}

// ParsePayloadConfigs 把整份订阅内容解析为规范运行配置。
//
// 与 ParsePayload 一样保留「单条失败不毁掉整份订阅」：每条无法映射的条目
// 产生一条或多条带行号的字段级 Issue，不静默降级为普通 TCP。
//
// 阶段 B1 只交付解析/规范化层：本函数尚未接入导入、存储、体检或导出链路。
// 旧 Node 摘要无法表达 WS path、REALITY、端口跳跃等执行参数，直接把 vless
// 写进旧链路只会生成锁定内核无法执行的节点；接线属于后续阶段，不能把
// 「能解析」说成「已可检查或已连通」。
func ParsePayloadConfigs(body []byte) ([]nodeconfig.RuntimeConfig, []Issue, error) {
	text, isYAML, err := preparePayload(body)
	if err != nil {
		return nil, nil, err
	}
	if isYAML {
		return parseClashYAMLConfigs(text)
	}

	lines := strings.Split(text, "\n")
	configs := make([]nodeconfig.RuntimeConfig, 0, len(lines))
	issues := make([]Issue, 0)
	seen := map[string]struct{}{}
	for index, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
			continue
		}
		cfg, entryErr := ParseURIConfig(trimmed)
		if entryErr != nil {
			issues = append(issues, issuesFromConfigError(entryErr, index+1)...)
			continue
		}
		identity, identityErr := cfg.Identity()
		if identityErr != nil {
			issues = append(issues, Issue{Line: index + 1, Kind: "malformed", Reason: "条目无法生成规范配置身份"})
			continue
		}
		if _, ok := seen[identity]; ok {
			issues = append(issues, Issue{Line: index + 1, Reason: "与前面的节点重复，已跳过", Kind: "duplicate"})
			continue
		}
		seen[identity] = struct{}{}
		configs = append(configs, cfg)
	}
	return configs, issues, nil
}

func issuesFromConfigError(err error, line int) []Issue {
	var configErr *ConfigError
	if errors.As(err, &configErr) {
		issues := make([]Issue, 0, len(configErr.Problems))
		for _, problem := range configErr.Problems {
			issues = append(issues, problemIssue(problem, line))
		}
		return issues
	}
	var parseErr *ParseError
	if errors.As(err, &parseErr) {
		return []Issue{{Line: line, Kind: parseErr.Kind, Reason: parseErr.Message}}
	}
	return []Issue{{Line: line, Kind: "malformed", Reason: "条目无法解析"}}
}

// uriConfigIssues 对一条链接重跑规范解析并取出字段级问题（带行号）。
//
// 只在摘要成功而规范配置未配对时调用：这些问题就是「为什么这条目落库
// 时只能是不完整」的原因（第一轮不支持的传输/TLS 模式/额外加密等），
// 必须按字段与行号如实报告，不能静默降级。
func uriConfigIssues(raw string, line int) []Issue {
	_, err := ParseURIConfig(raw)
	if err == nil {
		return nil
	}
	return issuesFromConfigError(err, line)
}

func parseClashYAMLConfigs(text string) ([]nodeconfig.RuntimeConfig, []Issue, error) {
	proxies, err := clashProxySequence(text)
	if err != nil {
		return nil, nil, err
	}
	configs := make([]nodeconfig.RuntimeConfig, 0, len(proxies.Content))
	issues := make([]Issue, 0)
	seen := map[string]struct{}{}
	for _, entry := range proxies.Content {
		if entry.Kind != yaml.MappingNode {
			issues = append(issues, Issue{Line: entry.Line, Reason: "节点条目应为键值结构", Kind: "malformed"})
			continue
		}
		cfg, problems := clashConfig(entry)
		if len(problems) > 0 {
			for _, problem := range problems {
				issues = append(issues, problemIssue(problem, entry.Line))
			}
			continue
		}
		cfg.Name = defaultName(cfg.Name, cfg.Server.Host, cfg.Server.Port)
		if diags := cfg.Normalize(); len(diags) > 0 {
			for _, problem := range diagnosticsToProblems(diags, entry.Line) {
				issues = append(issues, problemIssue(problem, entry.Line))
			}
			continue
		}
		identity, identityErr := cfg.Identity()
		if identityErr != nil {
			issues = append(issues, Issue{Line: entry.Line, Kind: "malformed", Reason: "条目无法生成规范配置身份"})
			continue
		}
		if _, ok := seen[identity]; ok {
			issues = append(issues, Issue{Line: entry.Line, Reason: "与前面的节点重复，已跳过", Kind: "duplicate"})
			continue
		}
		seen[identity] = struct{}{}
		configs = append(configs, cfg)
	}
	return configs, issues, nil
}

// sortedKeys 让字段级诊断按名称稳定排序，避免 map 迭代顺序影响输出。
func sortedKeys[T any](values map[string]T) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
