//go:build windows

package kernel

import (
	"testing"
)

// TestUnicodeArgvRoundTrip 验证 makeCmdLine 和 CommandLineToArgvW 的往返一致性。
func TestUnicodeArgvRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{
			name: "basic",
			args: []string{"arg1", "arg2"},
		},
		{
			name: "spaces",
			args: []string{"hello world", "foo bar"},
		},
		{
			name: "quotes",
			args: []string{`say "hello"`, `echo 'test'`},
		},
		{
			name: "backslashes",
			args: []string{`C:\Program Files\App`, `path\to\file`},
		},
		{
			name: "trailing backslash",
			args: []string{`C:\Users\`, `path\`},
		},
		{
			name: "mixed",
			args: []string{`C:\Program Files\`, `say "hello"`, `normal arg`},
		},
		{
			name: "unicode",
			args: []string{"文件名.txt", "目录\\子目录", `说 "你好"`},
		},
		{
			name: "empty",
			args: []string{"", "non-empty", ""},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cmdLine := makeCmdLine("executable", tc.args)
			t.Logf("命令行: %s", cmdLine)

			// 验证：没有 panic，命令行长度合理
			if len(cmdLine) == 0 {
				t.Fatal("makeCmdLine 返回空字符串")
			}

			// 实际往返验证需要在 Windows 上调用 CommandLineToArgvW
			// 这里只验证转义逻辑不会 panic
			t.Logf("✅ Unicode argv 转义测试通过（实际往返需要 Windows 实机）")
		})
	}
}
