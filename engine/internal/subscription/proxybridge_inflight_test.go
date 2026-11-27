package subscription

import (
	"context"
	"encoding/json"
	"net/url"
	"testing"
	"time"
)

// 阶段 A 返工（Qoder 阻断项 3）：resolveProxy 底层调用没有取消能力——
// 调用方 2 秒超时后，底层 Promise 未 settle 时**持续占用** 16 上限；
// 迟到结果不交付，但 Promise settle（响应帧到达）或进程退出（EOF）才释放计数。

func mustBridgeURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("解析 URL 失败: %v", err)
	}
	return parsed
}

// pendingIDsSnapshot 返回当前 pending 的全部 id（测试观测用）。
func pendingIDsSnapshot(p *PipeProxyResolver) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	ids := make([]string, 0, len(p.pending))
	for id := range p.pending {
		ids = append(ids, id)
	}
	return ids
}

// waitPendingReleased 等待 pending 全部释放。
func waitPendingReleased(t *testing.T, p *PipeProxyResolver) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		p.mu.Lock()
		occupied := len(p.pending)
		p.mu.Unlock()
		if occupied == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("计数应已释放，仍占用 %d", occupied)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// deliverLateResponse 把迟到响应写给全部当前 pending id（模拟 Promise settle）。
func deliverLateResponse(responses *memPipe, p *PipeProxyResolver) {
	for _, id := range pendingIDsSnapshot(p) {
		frame, _ := json.Marshal(proxyResolveResponse{V: ProxyBridgeVersion, ID: id, Candidates: []ProxyCandidate{{Kind: ProxyDirect}}})
		_ = responses.WriteFrame(frame)
	}
}

// TestProxyBridgeTimeoutOccupiesSlotUntilSettle 是核心语义回归：
// 超时后计数保持占用；迟到响应（settle）到达后才释放，且不交付给已返回的调用方。
func TestProxyBridgeTimeoutOccupiesSlotUntilSettle(t *testing.T) {
	requests := newMemPipe()
	responses := newMemPipe()
	resolver := NewPipeProxyResolver(responses, requests)
	resolver.Start()

	// 第一个请求：无人应答 → 2 秒预算内超时。
	done := make(chan error, 1)
	go func() {
		_, err := resolver.ResolveProxy(context.Background(), mustBridgeURL(t, "https://sub.example/feed"))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("无响应应超时失败")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("超时未在预算内返回")
	}

	// 关键断言：超时后 pending 仍占用 1 个（底层调用未 settle）。
	if occupied := len(pendingIDsSnapshot(resolver)); occupied != 1 {
		t.Fatalf("超时后底层调用未 settle 应继续占用计数，实际占用 %d", occupied)
	}

	// 迟到响应到达：settle → 释放计数（不交付给已返回的调用方）。
	deliverLateResponse(responses, resolver)
	waitPendingReleased(t, resolver)

	// 释放后新请求可正常配对完成。
	go func() {
		for {
			frame, err := requests.ReadFrame()
			if err != nil {
				return
			}
			var request proxyResolveRequest
			if json.Unmarshal(frame, &request) != nil || request.ID == "" {
				continue
			}
			response, _ := json.Marshal(proxyResolveResponse{V: ProxyBridgeVersion, ID: request.ID, Candidates: []ProxyCandidate{{Kind: ProxyDirect}}})
			_ = responses.WriteFrame(response)
		}
	}()
	if _, err := resolver.ResolveProxy(context.Background(), mustBridgeURL(t, "https://sub.example/feed")); err != nil {
		t.Fatalf("释放后新请求应成功: %v", err)
	}
}

// TestProxyBridgeSixteenInFlightHardLimit 是上限回归：
// 16 个未 settle 请求持续占用——第 17 个立即失败；逐一 settle 后恢复。
func TestProxyBridgeSixteenInFlightHardLimit(t *testing.T) {
	requests := newMemPipe()
	responses := newMemPipe()
	resolver := NewPipeProxyResolver(responses, requests)
	resolver.Start()

	results := make(chan error, proxyBridgeMaxInFlight+2)
	for i := 0; i < proxyBridgeMaxInFlight; i++ {
		go func() {
			_, err := resolver.ResolveProxy(context.Background(), mustBridgeURL(t, "https://sub.example/feed"))
			results <- err
		}()
	}
	deadline := time.Now().Add(4 * time.Second)
	timedOut := 0
	for timedOut < proxyBridgeMaxInFlight && time.Now().Before(deadline) {
		select {
		case err := <-results:
			if err != nil {
				timedOut++
			}
		case <-time.After(100 * time.Millisecond):
		}
	}
	if timedOut != proxyBridgeMaxInFlight {
		t.Fatalf("16 个未应答请求应全部在预算内超时，实际 %d", timedOut)
	}

	// 全部超时但底层未 settle：计数仍占满。
	if occupied := len(pendingIDsSnapshot(resolver)); occupied != proxyBridgeMaxInFlight {
		t.Fatalf("超时未 settle 应占满 %d，实际 %d", proxyBridgeMaxInFlight, occupied)
	}

	// 第 17 个请求立即失败（在途上限），不等待。
	started := time.Now()
	_, err := resolver.ResolveProxy(context.Background(), mustBridgeURL(t, "https://sub.example/feed"))
	if err == nil {
		t.Fatal("在途占满时新请求应立即失败")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("在途占满时新请求应立即失败（不排队等预算），实际耗时 %v", elapsed)
	}

	// 迟到响应逐一 settle：计数释放后新请求恢复。
	deliverLateResponse(responses, resolver)
	waitPendingReleased(t, resolver)
	// 起应答者处理队列中积压的 16 个请求帧与后续新请求。
	go func() {
		for {
			frame, err := requests.ReadFrame()
			if err != nil {
				return
			}
			var request proxyResolveRequest
			if json.Unmarshal(frame, &request) != nil || request.ID == "" {
				continue
			}
			response, _ := json.Marshal(proxyResolveResponse{V: ProxyBridgeVersion, ID: request.ID, Candidates: []ProxyCandidate{{Kind: ProxyDirect}}})
			_ = responses.WriteFrame(response)
		}
	}()
	if _, err := resolver.ResolveProxy(context.Background(), mustBridgeURL(t, "https://sub.example/feed")); err != nil {
		t.Fatalf("释放后新请求应成功: %v", err)
	}
}
