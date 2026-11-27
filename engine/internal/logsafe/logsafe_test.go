package logsafe

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

const (
	secretToken = "s3cr3t-token-8f1c"
	secretPass  = "aes-256-gcm:hunter2-pass"
)

func TestRedactValue(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "查询参数里的令牌",
			input: "https://sub.example.com/link?token=" + secretToken + "&flag=1",
			want:  "https://sub.example.com/link?token=<REDACTED>&flag=1",
		},
		{
			name:  "第二个查询参数令牌",
			input: "https://sub.example.com/link?flag=1&access_token=" + secretToken,
			want:  "https://sub.example.com/link?flag=1&access_token=<REDACTED>",
		},
		{
			name:  "Bearer 头",
			input: "Bearer " + secretToken,
			want:  "Bearer <REDACTED>",
		},
		{
			name:  "ss 链接",
			input: "ss://YWVzLTI1Ni1nY206" + secretPass + "@hk.example.com:8388#节点",
			want:  "ss://<REDACTED>",
		},
		{
			name:  "vmess 链接",
			input: "vmess://eyJ2IjoiMiIsInBzIjoi6aaZ5rivIn0=",
			want:  "vmess://<REDACTED>",
		},
		{
			name:  "普通地址不受影响",
			input: "http://127.0.0.1:8787/api/v1/nodes?limit=50",
			want:  "http://127.0.0.1:8787/api/v1/nodes?limit=50",
		},
		{
			name:  "已脱敏内容保持幂等",
			input: "https://sub.example.com/link?token=<REDACTED>",
			want:  "https://sub.example.com/link?token=<REDACTED>",
		},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			if got := RedactValue(item.input); got != item.want {
				t.Fatalf("RedactValue(%q) = %q, want %q", item.input, got, item.want)
			}
		})
	}
}

func TestRedactAttrMasksSecretKeys(t *testing.T) {
	for _, key := range []string{"token", "Authorization", "password", "credential", "uuid"} {
		attr := RedactAttr(nil, slog.String(key, secretToken))
		if attr.Value.String() != "<REDACTED>" {
			t.Fatalf("键 %q 未被抹掉，实际 %q", key, attr.Value.String())
		}
	}
}

// 端到端：把「M1 红样本里那两行调试日志」原样打进 handler，
// 输出里不能出现秘密——这正是按名脱敏挡不住、按值脱敏必须挡住的情形。
func TestHandlerOutputHasNoSecret(t *testing.T) {
	var buffer bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buffer, &slog.HandlerOptions{
		Level:       slog.LevelDebug,
		ReplaceAttr: RedactAttr,
	}))
	logger.Info("debug subscription url", "url", "http://127.0.0.1:9/ok?token="+secretToken)
	logger.Debug("debug node", "credential", secretPass)
	logger.Info("debug link", "link", "ss://YWVzLTI1Ni1nY206"+secretPass+"@hk.example.com:8388")
	logger.Info("normal", "path", "/api/v1/nodes", "status", 200)

	out := buffer.String()
	for _, secret := range []string{secretToken, secretPass, "YWVzLTI1Ni1nY206"} {
		if strings.Contains(out, secret) {
			t.Fatalf("日志泄漏了 %q：%s", secret, out)
		}
	}
	// 反证：日志本身不是空的，正常字段仍然可读
	var line struct {
		Msg  string `json:"msg"`
		Path string `json:"path"`
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &line); err != nil {
		t.Fatalf("最后一行不是 JSON：%v（%s）", err, lines[len(lines)-1])
	}
	if line.Path != "/api/v1/nodes" {
		t.Fatalf("正常字段被误伤：%+v", line)
	}
	if !strings.Contains(out, "token=<REDACTED>") {
		t.Fatalf("URL 里的令牌应被按值抹掉：%s", out)
	}
}
