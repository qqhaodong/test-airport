package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// 阶段 A 合成回归：代理解析能力通道（Go 侧客户端）。
// 全部用内存管道夹具，不连接任何真实服务。

type memPipe struct {
	mu     sync.Mutex
	queue  [][]byte
	notify chan struct{}
	closed bool
}

func newMemPipe() *memPipe {
	return &memPipe{notify: make(chan struct{}, 1)}
}

func (m *memPipe) WriteFrame(frame []byte) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("管道已关闭")
	}
	m.queue = append(m.queue, append([]byte(nil), frame...))
	m.mu.Unlock()
	select {
	case m.notify <- struct{}{}:
	default:
	}
	return nil
}

func (m *memPipe) ReadFrame() ([]byte, error) {
	for {
		m.mu.Lock()
		if len(m.queue) > 0 {
			frame := m.queue[0]
			m.queue = m.queue[1:]
			m.mu.Unlock()
			return frame, nil
		}
		if m.closed {
			m.mu.Unlock()
			return nil, errors.New("管道已关闭")
		}
		m.mu.Unlock()
		select {
		case <-m.notify:
		case <-time.After(5 * time.Second):
			return nil, errors.New("读取帧超时")
		}
	}
}

// failingReader 模拟 EOF（对端进程退出/通道死亡）。
type failingReader struct{}

func (failingReader) ReadFrame() ([]byte, error) {
	return nil, errors.New("EOF")
}

func mustURLForBridge(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("解析 URL 失败: %v", err)
	}
	return parsed
}

func TestProxyBridgePairsResponsesByID(t *testing.T) {
	requests := newMemPipe()
	responses := newMemPipe()
	resolver := NewPipeProxyResolver(responses, requests)
	resolver.Start()

	// 模拟 Electron 侧：读请求帧、回响应。
	go func() {
		frame, err := requests.ReadFrame()
		if err != nil {
			return
		}
		var request proxyResolveRequest
		if json.Unmarshal(frame, &request) != nil {
			return
		}
		response, _ := json.Marshal(proxyResolveResponse{
			V:          ProxyBridgeVersion,
			ID:         request.ID,
			Candidates: []ProxyCandidate{{Kind: ProxyHTTP, Host: "192.168.1.10", Port: 7890}},
		})
		_ = responses.WriteFrame(response)
	}()

	candidates, err := resolver.ResolveProxy(context.Background(), mustURLForBridge(t, "https://sub.example/feed"))
	if err != nil {
		t.Fatalf("配对响应应成功: %v", err)
	}
	if len(candidates) != 1 || candidates[0].Kind != ProxyHTTP {
		t.Fatalf("候选不对: %+v", candidates)
	}
}

func TestProxyBridgeTimeoutDropsLateResponses(t *testing.T) {
	requests := newMemPipe()
	responses := newMemPipe()
	resolver := NewPipeProxyResolver(responses, requests)
	resolver.Start()

	// 无响应：2 秒预算内超时（不修改预算，验证真实预算存在）。
	started := time.Now()
	_, err := resolver.ResolveProxy(context.Background(), mustURLForBridge(t, "https://sub.example/feed"))
	if err == nil {
		t.Fatal("无响应应在预算内超时")
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("解析预算应约 2 秒，实际 %v", elapsed)
	}
	// 迟到响应不崩溃：写一个 id 不存在的帧，随后通道仍可关闭清理。
	frame, _ := json.Marshal(proxyResolveResponse{V: ProxyBridgeVersion, ID: "r-gone", Candidates: []ProxyCandidate{{Kind: ProxyDirect}}})
	_ = responses.WriteFrame(frame)
}

func TestProxyBridgeErrorFrame(t *testing.T) {
	requests := newMemPipe()
	responses := newMemPipe()
	resolver := NewPipeProxyResolver(responses, requests)
	resolver.Start()

	go func() {
		frame, err := requests.ReadFrame()
		if err != nil {
			return
		}
		var request proxyResolveRequest
		if json.Unmarshal(frame, &request) != nil {
			return
		}
		response, _ := json.Marshal(proxyResolveResponse{V: ProxyBridgeVersion, ID: request.ID, Error: "合成解析失败"})
		_ = responses.WriteFrame(response)
	}()

	_, err := resolver.ResolveProxy(context.Background(), mustURLForBridge(t, "https://sub.example/feed"))
	if err == nil || !strings.Contains(err.Error(), "合成解析失败") {
		t.Fatalf("错误帧应透传: %v", err)
	}
}

func TestProxyBridgeEOFEndsPendingRequests(t *testing.T) {
	// 读端立即 EOF（对端死亡）：在途请求必须结束而不是挂起。
	requests := newMemPipe()
	resolver := NewPipeProxyResolver(failingReader{}, requests)
	resolver.Start()

	done := make(chan error, 1)
	go func() {
		_, err := resolver.ResolveProxy(context.Background(), mustURLForBridge(t, "https://sub.example/feed"))
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("EOF 后解析应失败")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("EOF 后在途请求未结束")
	}
	// 通道死亡后新请求立即失败，不挂起。
	if _, err := resolver.ResolveProxy(context.Background(), mustURLForBridge(t, "https://sub.example/feed")); err == nil {
		t.Fatal("通道关闭后应立即失败")
	}
}

func TestProxyBridgeFrameContainsOnlyParseData(t *testing.T) {
	requests := newMemPipe()
	responses := newMemPipe()
	resolver := NewPipeProxyResolver(responses, requests)
	resolver.Start()

	go func() {
		frame, err := requests.ReadFrame()
		if err != nil {
			return
		}
		var request proxyResolveRequest
		if json.Unmarshal(frame, &request) != nil {
			return
		}
		// 请求帧只允许 v/id/url/deadline 四个字段（不提供任意命令或通用转发）。
		var keys map[string]any
		if json.Unmarshal(frame, &keys) != nil {
			return
		}
		for key := range keys {
			switch key {
			case "v", "id", "url", "deadline":
			default:
				t.Errorf("请求帧出现未声明字段 %q", key)
			}
		}
		response, _ := json.Marshal(proxyResolveResponse{V: ProxyBridgeVersion, ID: request.ID, Candidates: []ProxyCandidate{{Kind: ProxyDirect}}})
		_ = responses.WriteFrame(response)
	}()

	if _, err := resolver.ResolveProxy(context.Background(), mustURLForBridge(t, "https://sub.example/feed")); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
}
