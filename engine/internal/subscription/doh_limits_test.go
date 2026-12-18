package subscription

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 阶段 A 返工（Qoder 阻断项 2）：acceptance 点名的三项 DoH 设计保证必须有
// 不依赖外网的确定性覆盖——响应体积 64 KiB 上限、CNAME 8 跳深度与循环检测、
// 拒绝重定向。全部走真实 DoH 路径（queryDoHEndpoint / Verify），只用 httptest
// 合成响应，不访问任何公开 DoH 服务，也不含任何订阅地址/凭据。

// dohAnswerEntry 构造 Answer 数组里的一条记录。
func dohAnswerEntry(name string, recordType, ttl int, data string) string {
	return fmt.Sprintf(`{"name":%q,"type":%d,"TTL":%d,"data":%q}`, name, recordType, ttl, data)
}

// dohAnswerBody 把若干记录拼成 Status=0 的 DoH JSON 响应。
func dohAnswerBody(entries ...string) string {
	return `{"Status":0,"Answer":[` + strings.Join(entries, ",") + `]}`
}

// serveDoHBody 起一个只回固定正文的回环 DoH 端点，返回 baseURL。
func serveDoHBody(t *testing.T, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/dns-json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server.URL + "/resolve"
}

// TestDoHResponseSizeLimit 覆盖 64 KiB 响应的内边界与外边界：
// 恰好 64 KiB（尾部空白是合法 JSON 空白）必须接受；64 KiB+1 字节必须拒绝。
func TestDoHResponseSizeLimit(t *testing.T) {
	valid := dohAnswerBody(dohAnswerEntry("example.com.", 1, 300, "93.184.216.34"))
	if len(valid) >= dohMaxResponseBytes {
		t.Fatalf("夹具本身超出上限，构造有误: %d", len(valid))
	}
	atLimit := valid + strings.Repeat(" ", dohMaxResponseBytes-len(valid))
	if len(atLimit) != dohMaxResponseBytes {
		t.Fatalf("边界夹具应恰好 %d 字节，实际 %d", dohMaxResponseBytes, len(atLimit))
	}
	overLimit := atLimit + " "

	t.Run("恰好 64 KiB 接受", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		answer, err := queryDoHEndpoint(ctx, dohEndpoint{baseURL: serveDoHBody(t, atLimit)}, "example.com", "A")
		if err != nil {
			t.Fatalf("恰好 %d 字节应接受，实际 %v", dohMaxResponseBytes, err)
		}
		if len(answer.ips) != 1 || answer.ips[0].String() != "93.184.216.34" {
			t.Fatalf("边界内应正常解析出 1 个地址，实际 %v", answer.ips)
		}
	})

	t.Run("超过 64 KiB 拒绝", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := queryDoHEndpoint(ctx, dohEndpoint{baseURL: serveDoHBody(t, overLimit)}, "example.com", "A")
		if !errors.Is(err, ErrDoHVerifyFailed) {
			t.Fatalf("%d 字节必须被拒绝（ErrDoHVerifyFailed），实际 %v", len(overLimit), err)
		}
		if isTransientDoHTransportError(err) {
			t.Fatalf("超限响应是端点不兼容，不能 Skip: %v", err)
		}
	})
}

// TestDoHCNAMEDepthLimit 覆盖 CNAME 8 跳的内边界（接受）与 9 跳的外边界（拒绝）。
func TestDoHCNAMEDepthLimit(t *testing.T) {
	chain := func(hops int) string {
		entries := make([]string, 0, hops+1)
		owner := "example.com"
		for i := 1; i <= hops; i++ {
			target := fmt.Sprintf("c%d.example.com", i)
			entries = append(entries, dohAnswerEntry(owner+".", 5, 300, target+"."))
			owner = target
		}
		entries = append(entries, dohAnswerEntry(owner+".", 1, 300, "93.184.216.34"))
		return dohAnswerBody(entries...)
	}

	t.Run("8 跳接受", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		answer, err := queryDoHEndpoint(ctx, dohEndpoint{baseURL: serveDoHBody(t, chain(dohMaxCNAMEHops))},
			"example.com", "A")
		if err != nil {
			t.Fatalf("%d 跳 CNAME 应接受，实际 %v", dohMaxCNAMEHops, err)
		}
		if len(answer.ips) != 1 {
			t.Fatalf("应解析出链尾的 A 记录，实际 %v", answer.ips)
		}
	})

	t.Run("9 跳拒绝", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := queryDoHEndpoint(ctx, dohEndpoint{baseURL: serveDoHBody(t, chain(dohMaxCNAMEHops+1))},
			"example.com", "A")
		if !errors.Is(err, ErrDoHVerifyFailed) {
			t.Fatalf("%d 跳 CNAME 必须被拒绝（ErrDoHVerifyFailed），实际 %v", dohMaxCNAMEHops+1, err)
		}
		if isTransientDoHTransportError(err) {
			t.Fatalf("超深 CNAME 是答案结构不合法，不能 Skip: %v", err)
		}
	})
}

// TestDoHCNAMELoopDetected 覆盖循环检测：初始查询名必须作为链头播种进 seen 集合，
// 否则 a→b→a（2 跳）与自环（1 跳）都只能靠 8 跳上限兜底，而这两个用例远未触顶。
// 每条答案都额外带一条可用的 A 记录，确保「拒绝」来自循环检测而不是地址分类。
func TestDoHCNAMELoopDetected(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			"两节点循环 a→b→a",
			dohAnswerBody(
				dohAnswerEntry("example.com.", 5, 300, "a.example.com."),
				dohAnswerEntry("a.example.com.", 5, 300, "example.com."),
				dohAnswerEntry("example.com.", 1, 300, "93.184.216.34"),
			),
		},
		{
			"自环 example.com→example.com",
			dohAnswerBody(
				dohAnswerEntry("example.com.", 5, 300, "example.com."),
				dohAnswerEntry("example.com.", 1, 300, "93.184.216.34"),
			),
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			baseURL := serveDoHBody(t, testCase.body)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			_, err := queryDoHEndpoint(ctx, dohEndpoint{baseURL: baseURL}, "example.com", "A")
			if !errors.Is(err, ErrDoHVerifyFailed) {
				t.Fatalf("CNAME 循环必须被拒绝（ErrDoHVerifyFailed），实际 %v", err)
			}
			if isTransientDoHTransportError(err) {
				t.Fatalf("CNAME 循环是答案结构不合法，不能 Skip: %v", err)
			}

			// 端到端：循环答案不得因附带可用 A 记录而被当作公网目标放行。
			originalPrimary, originalSecondary := dohPrimary, dohSecondary
			dohPrimary = dohEndpoint{baseURL: baseURL}
			dohSecondary = dohEndpoint{baseURL: baseURL}
			defer func() {
				dohPrimary = originalPrimary
				dohSecondary = originalSecondary
			}()
			if _, verifyErr := NewDoHVerifier().Verify(ctx, "example.com"); !errors.Is(verifyErr, ErrDoHVerifyFailed) {
				t.Fatalf("循环答案必须使校验失败，实际 %v", verifyErr)
			}
		})
	}
}
