package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

// 本机联网状态（PRD 5.1.1（1）② / 5.1.3）：
// 只用于判断「勾了 AI 服务且本机离线时是否需要先确认」，因此三种状态都必须
// 原样透出，不能把 unknown 冒充成 online 或 offline。测试全部使用注入结果，
// 不访问公网、不读写系统网络设置。

func TestNetworkStatusReportsInjectedProbe(t *testing.T) {
	for _, state := range []string{NetworkStateOnline, NetworkStateOffline, NetworkStateUnknown} {
		state := state
		t.Run(state, func(t *testing.T) {
			checkedAt := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
			server := newTestServer(t, func(opts *Options) {
				opts.NetworkProbe = func(context.Context) NetworkStatus {
					return NetworkStatus{
						State:     state,
						Basis:     NetworkBasisLocalInterface,
						CheckedAt: checkedAt.Format(time.RFC3339),
					}
				}
			})

			recorder := doRequest(server, http.MethodGet, "/api/v1/network/status", "127.0.0.1:8787", testToken)
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body=%s)", recorder.Code, recorder.Body.String())
			}
			var got NetworkStatus
			if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if got.State != state {
				t.Fatalf("state = %q, want %q", got.State, state)
			}
			if got.Basis != NetworkBasisLocalInterface {
				t.Fatalf("basis = %q, want %q", got.Basis, NetworkBasisLocalInterface)
			}
			if got.CheckedAt != checkedAt.Format(time.RFC3339) {
				t.Fatalf("checkedAt = %q, want %q", got.CheckedAt, checkedAt.Format(time.RFC3339))
			}
		})
	}
}

func TestNetworkStatusFillsMissingFieldsWithoutGuessingState(t *testing.T) {
	server := newTestServer(t, func(opts *Options) {
		// 探针只给出状态：basis/checkedAt 由处理函数补齐，状态不被改写。
		opts.NetworkProbe = func(context.Context) NetworkStatus {
			return NetworkStatus{State: NetworkStateOffline}
		}
	})

	recorder := doRequest(server, http.MethodGet, "/api/v1/network/status", "127.0.0.1:8787", testToken)
	var got NetworkStatus
	if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.State != NetworkStateOffline {
		t.Fatalf("state = %q, want offline", got.State)
	}
	if got.Basis == "" {
		t.Fatal("basis 不能为空：界面据此区分「问不到」与「离线」")
	}
	if _, err := time.Parse(time.RFC3339Nano, got.CheckedAt); err != nil {
		t.Fatalf("checkedAt = %q 不是合法时间戳: %v", got.CheckedAt, err)
	}
}

func TestNetworkStatusRejectsUnknownStateValue(t *testing.T) {
	server := newTestServer(t, func(opts *Options) {
		opts.NetworkProbe = func(context.Context) NetworkStatus {
			return NetworkStatus{State: "definitely-offline"}
		}
	})

	recorder := doRequest(server, http.MethodGet, "/api/v1/network/status", "127.0.0.1:8787", testToken)
	var got NetworkStatus
	if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.State != NetworkStateUnknown {
		t.Fatalf("不认识的状态必须降级成 unknown，实际 %q", got.State)
	}
}

func TestNetworkStatusRequiresToken(t *testing.T) {
	server := newTestServer(t, nil)
	recorder := doRequest(server, http.MethodGet, "/api/v1/network/status", "127.0.0.1:8787", "")
	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", recorder.Code)
	}
}

// LocalNetworkProbe 是默认实现：只枚举本机接口，不发任何外部请求，因而不该
// 有可感知的耗时；返回值只能是三种状态之一，且必须带判定依据与时间戳。
func TestLocalNetworkProbeIsBoundedAndSelfDescribing(t *testing.T) {
	started := time.Now()
	status := LocalNetworkProbe(context.Background())
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("本地探测耗时 %v，超出有界预期（不能有网络等待）", elapsed)
	}

	switch status.State {
	case NetworkStateOnline, NetworkStateOffline, NetworkStateUnknown:
	default:
		t.Fatalf("状态 %q 不在三种口径内", status.State)
	}
	switch status.Basis {
	case NetworkBasisLocalInterface, NetworkBasisUnavailable:
	default:
		t.Fatalf("判定依据 %q 不可识别", status.Basis)
	}
	if _, err := time.Parse(time.RFC3339Nano, status.CheckedAt); err != nil {
		t.Fatalf("checkedAt = %q 不是合法时间戳: %v", status.CheckedAt, err)
	}
}
