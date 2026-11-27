// Package logsafe 在日志出口做**按值**脱敏。
//
// 为什么需要按值：M1 的红样本证明「按键名脱敏」只挡得住 token/password 这几个键，
// 只要有人把带令牌的 URL 记在 url 键下、或把凭据记在 credential 键下，秘密就会
// 直接落进日志。这里是出口处最后一道网：键名命中直接抹掉，值里出现订阅链接、
// 查询参数令牌或 Bearer 头也一并抹掉。
//
// 它不是加密，也不改变「不记录请求体/响应体」的上游约定；只是让误加的一行调试
// 日志不至于把凭据写进磁盘。
package logsafe

import (
	"log/slog"
	"regexp"
	"strings"
)

// redacted 是统一占位符；与 M1 日志里已有的写法保持一致。
const redacted = "<REDACTED>"

// secretKeys 命中即整值替换：这些键的语义就是秘密本身，保留任何片段都没有意义。
var secretKeys = map[string]struct{}{
	"token":         {},
	"access_token":  {},
	"authorization": {},
	"password":      {},
	"passwd":        {},
	"secret":        {},
	"credential":    {},
	"credentials":   {},
	"private_key":   {},
	"uuid":          {},
}

// valuePatterns 按值扫描。顺序有意义：先抹 URL 里的令牌，再抹整条代理链接。
var valuePatterns = []struct {
	pattern *regexp.Regexp
	replace string
}{
	// ?token=... / &access_token=... / &key=... 等查询参数
	{
		regexp.MustCompile(`(?i)([?&](?:token|access_token|api_key|apikey|key|password|passwd|auth|secret)=)[^&\s"'<>]+`),
		`${1}` + redacted,
	},
	// Authorization: Bearer xxx
	{
		regexp.MustCompile(`(?i)\b(bearer\s+)[A-Za-z0-9._~+/=\-]{4,}`),
		`${1}` + redacted,
	},
	// 订阅链接本体：scheme 保留，其余抹掉
	{
		regexp.MustCompile(`(?i)\b(ss|ssr|trojan|vmess|vless|hysteria2?|tuic)://[^\s"'<>]+`),
		`${1}://` + redacted,
	},
}

// RedactValue 抹掉字符串里的秘密片段。对已脱敏的内容幂等。
func RedactValue(value string) string {
	if value == "" {
		return value
	}
	result := value
	for _, item := range valuePatterns {
		result = item.pattern.ReplaceAllString(result, item.replace)
	}
	return result
}

// RedactAttr 是 slog.HandlerOptions.ReplaceAttr 的实现。
//
// 同时处理两类泄漏：键名就是秘密（整值替换），以及值里夹着秘密（按值替换）。
func RedactAttr(_ []string, attr slog.Attr) slog.Attr {
	key := strings.ToLower(attr.Key)
	if _, hit := secretKeys[key]; hit {
		return slog.String(attr.Key, redacted)
	}
	// LogValuer 与分组交给 slog 自己解析，避免在这里提前求值改变语义。
	if attr.Value.Kind() != slog.KindString {
		return attr
	}
	original := attr.Value.String()
	cleaned := RedactValue(original)
	if cleaned == original {
		return attr
	}
	return slog.String(attr.Key, cleaned)
}
