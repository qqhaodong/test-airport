package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"ipcheck/engine/internal/check"
	"ipcheck/engine/internal/probe"
	"ipcheck/engine/internal/settings"
	"ipcheck/engine/internal/store"
)

// attempt3/rework2 证据闭合（官方审查）：重启端点测试此前只断言 Targets 字段，
// 未证明重启后的**实际请求**与**超时行为**。本测试补齐：保存 → 重启 →
// Load → applyEndpoints（与 executor.Configure 同路径）之后，用生产客户端
// 构造路径（probe.HTTPClient + 设置驱动的超时）对本地隔离端点发起真实请求：
//  1. 正常路径：ChatGPT 端点返回可判定 JSON → probe.Classify 真实命中判 ok，
//     且服务端命中计数 ≥ 1（请求真的发出去了）；
//  2. 超时路径：设置 requestTimeout=1s，慢端点睡 4s → 客户端必须**先**超时
//     （elapsed < 3s，远小于服务端 4s），证据如实为 unknown，不编造结论。
//
// 边界（如实记录）：本地端点是隔离的 httptest 服务器，不访问任何真实外部服务。
func TestRestartedSettingsDriveRealEndpointRequestAndTimeout(t *testing.T) {
	ctx := context.Background()
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/models":
			_, _ = w.Write([]byte(`{"object":"list","models":[{"slug":"gpt-4o","name":"GPT"}]}`))
		case "/slow":
			time.Sleep(4 * time.Second)
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	// 第一次启动：保存端点与请求超时。
	dbPath := filepath.Join(t.TempDir(), "ipcheck.db")
	first, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	saved := settings.Default()
	saved.Endpoints.ChatGPT = server.URL + "/models"
	saved.Endpoints.Gemini = server.URL + "/slow"
	saved.Run.RequestTimeout = 1
	if _, err := settings.Save(ctx, first, saved); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}

	// 重启：Load → applyEndpoints（main 装配 executor 的同一函数）。
	reopened, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("重启后打开数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	loaded, _, err := settings.Load(ctx, reopened)
	if err != nil {
		t.Fatalf("重启后读取设置失败: %v", err)
	}
	targets := applyEndpoints(check.DefaultTargets(), loaded)
	if targets.Timeout != time.Second {
		t.Fatalf("重启后请求超时应为保存的 1s，实际 %v", targets.Timeout)
	}

	// 生产客户端构造路径（真实探测同一构造：拨号器 + probe.HTTPClient + 设置超时）。
	dialer := probe.DialerFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		d.Timeout = time.Duration(loaded.Run.ConnectTimeout) * time.Second
		return d.DialContext(ctx, network, addr)
	})
	client := probe.HTTPClient(dialer, targets.Timeout)

	// 1) 正常路径：真实请求命中 + 生产判定规则给出 ok。
	evidence := probe.Classify(ctx, client, targets.AI["chatgpt"])
	if string(evidence.Status) != "ok" {
		t.Fatalf("重启后经保存端点的真实请求应判 ok，实际 %s（%s）", evidence.Status, evidence.Detail)
	}
	if hits.Load() < 1 {
		t.Fatal("服务端未收到请求：不能只验证配置形状，必须证明请求真实发出")
	}

	// 2) 超时路径：慢端点 4s >> 设置的 1s → 客户端必须先超时，证据为 unknown。
	started := time.Now()
	slow := probe.Classify(ctx, client, targets.AI["gemini"])
	elapsed := time.Since(started)
	if string(slow.Status) != "unknown" {
		t.Fatalf("超时应如实记 unknown（不编造结论），实际 %s（%s）", slow.Status, slow.Detail)
	}
	if elapsed >= 3*time.Second {
		t.Fatalf("客户端应按设置的 1s 超时先失败（服务端 4s），实际耗时 %v：超时设置未真实生效", elapsed)
	}
	if hits.Load() < 2 {
		t.Fatalf("慢端点应收到请求后被客户端超时中断，实际命中 %d", hits.Load())
	}
}
