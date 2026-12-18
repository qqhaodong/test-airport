package subscription

import (
	"os"
	"testing"
)

// TestProbeInheritedFD 回归（Qoder 建议项）：os.NewFile 不做任何系统调用，
// fd 3/4 不存在时它仍返回非 nil 句柄——装配期必须探测一次，main.go 的
// 「桥不可用，system 模式显式不可用」分支才真正可达；同时不能把有效管道
// 误判为无效（否则 Electron 托管启动会整体失去系统代理解析能力）。
func TestProbeInheritedFD(t *testing.T) {
	request, response, err := os.Pipe()
	if err != nil {
		t.Fatalf("创建管道失败: %v", err)
	}
	t.Cleanup(func() { _ = response.Close() })

	if probeErr := probeInheritedFD(request, "请求"); probeErr != nil {
		t.Fatalf("有效管道应探测通过，实际 %v", probeErr)
	}

	// 已关闭的描述符：fstat 必然失败，装配期即应报错。
	if closeErr := request.Close(); closeErr != nil {
		t.Fatalf("关闭管道失败: %v", closeErr)
	}
	if probeErr := probeInheritedFD(request, "请求"); probeErr == nil {
		t.Fatal("已关闭的描述符必须探测失败")
	}

	// os.NewFile 极端情况下返回 nil（fd 为负）：同样必须报错而不是继续装配。
	if probeErr := probeInheritedFD(nil, "响应"); probeErr == nil {
		t.Fatal("nil 句柄必须探测失败")
	}
}
