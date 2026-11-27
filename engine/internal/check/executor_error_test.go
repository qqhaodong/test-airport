package check

import (
	"context"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/kernel"
)

// TestExecutorPortExhaustionCarriesAdvice：端口池耗尽是**可操作**的失败。
//
// PRD 5.4 的表里 port_exhausted 的用户可见提示是「测试端口已用尽，请减少并发」。
// 只把底层包错误（kernel: 无法分配到可用回环端口）写进节点结果，用户既不知道
// 发生了什么，也不知道下一步做什么——所以这里同时要求：原因在、建议在。
func TestExecutorPortExhaustionCarriesAdvice(t *testing.T) {
	executor := NewExecutor(staticListener{err: kernel.ErrNoPort}, Targets{Timeout: time.Second})
	result := executor.Run(context.Background(), NodeRef{ID: "node-1", Name: "节点一"}, Options{AI: true})

	if result.Error == "" {
		t.Fatal("端口耗尽必须写进节点结果，不能当成正常节点")
	}
	if !strings.Contains(result.Error, "测试端口已用尽") {
		t.Fatalf("错误应说明端口耗尽，实际 %q", result.Error)
	}
	if !strings.Contains(result.Error, "设置 · 检查端口") {
		t.Fatalf("错误应给出可照做的下一步，实际 %q", result.Error)
	}
	if !strings.Contains(result.Error, "无法分配到可用回环端口") {
		t.Fatalf("底层原因不能被建议文案吃掉，实际 %q", result.Error)
	}
	if result.Status == "ok" {
		t.Fatalf("端口耗尽的节点不能判为 ok，实际 %q", result.Status)
	}
}

// TestExecutorKernelUnavailableKeepsRawReason：内核缺位的错误原样透出，
// 不被端口建议文案串味（两种失败的处置完全不同）。
func TestExecutorKernelUnavailableKeepsRawReason(t *testing.T) {
	executor := NewExecutor(staticListener{err: ErrKernelUnavailable}, Targets{Timeout: time.Second})
	result := executor.Run(context.Background(), NodeRef{ID: "node-1", Name: "节点一"}, Options{})

	if !strings.Contains(result.Error, ErrKernelUnavailable.Error()) {
		t.Fatalf("内核缺位应原样透出原因，实际 %q", result.Error)
	}
	if strings.Contains(result.Error, "端口") {
		t.Fatalf("内核缺位不能被写成端口问题，实际 %q", result.Error)
	}
}
