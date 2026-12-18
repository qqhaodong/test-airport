package check

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"ipcheck/engine/internal/purity"
)

// 设置调度与备份专项 attempt3/rework2：Tor 判定改为结构化 TorVerdict。
//
// 官方审查口径：不把 Tor 命中混进「代理特征泄漏」——纯度 ok 只证明
// 基础纯度（出口一致 + 无代理头泄漏），Tor 结论必须作为独立结构
// （NodeResult.TorExit）上送推荐层，四种事实（hit/miss/stale/unknown）
// 分别携带，推荐层分别处理。
type stubProfiler struct {
	verdict TorVerdict
	called  int
}

func (s *stubProfiler) ProfileFor(ctx context.Context, exitIP string) TorVerdict {
	s.called++
	return s.verdict
}

func newPurityExecutor(t *testing.T, profiler IPProfiler) *ListenerExecutor {
	t.Helper()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ip":
			_, _ = w.Write([]byte(`{"ip":"198.51.100.7"}`))
		case "/ip2":
			_, _ = w.Write([]byte(`{"ip":"198.51.100.7"}`))
		case "/headers":
			_, _ = w.Write([]byte(`{"headers":{"Host":"target","User-Agent":"ipcheck"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(target.Close)
	executor := NewExecutor(staticListener{endpoint: Endpoint{Kind: "http", Addr: newLocalProxy(t)}}, Targets{
		ExitIP:          target.URL + "/ip",
		ExitIPSecondary: target.URL + "/ip2",
		HeaderEcho:      target.URL + "/headers",
		Timeout:         2 * time.Second,
	})
	executor.IPProfile = profiler
	return executor
}

// 命中：纯度证据保持 ok（基础纯度没变），Tor 结论作为独立结构上送。
func TestPurityKeepsOKAndAttachesTorHitVerdict(t *testing.T) {
	profiler := &stubProfiler{verdict: TorVerdict{Status: TorHit, Detail: "命中"}}
	executor := newPurityExecutor(t, profiler)
	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{Purity: true})
	if result.Purity == nil {
		t.Fatal("纯度证据缺失")
	}
	if result.Purity.Status != "ok" {
		t.Fatalf("基础纯度 ok 不得被 Tor 命中改写（改判属推荐层职责），实际 %s（%s）",
			result.Purity.Status, result.Purity.Detail)
	}
	if result.TorExit == nil || result.TorExit.Status != TorHit {
		t.Fatalf("Tor 命中应以 TorExit 结构上送，实际 %+v", result.TorExit)
	}
	if profiler.called != 1 {
		t.Fatalf("画像应被消费 1 次，实际 %d", profiler.called)
	}
}

// 未命中：同样以结构上送，纯度保持 ok。
func TestPurityAttachesTorMissVerdict(t *testing.T) {
	profiler := &stubProfiler{verdict: TorVerdict{Status: TorMiss, Detail: "未命中"}}
	executor := newPurityExecutor(t, profiler)
	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{Purity: true})
	if result.Purity == nil || result.Purity.Status != "ok" {
		t.Fatalf("未命中名单时纯度应保持 ok: %+v", result.Purity)
	}
	if result.TorExit == nil || result.TorExit.Status != TorMiss {
		t.Fatalf("未命中应以 TorExit 结构上送，实际 %+v", result.TorExit)
	}
}

// 画像不可用：adapter 已把错误折叠成 TorUnknown；执行器原样上送 unknown，
// 不猜结论，纯度保持原证据。
func TestPurityAttachesUnknownVerdictWhenProfileUnavailable(t *testing.T) {
	profiler := &stubProfiler{verdict: TorVerdict{Status: TorUnknown, Detail: "画像不可用"}}
	executor := newPurityExecutor(t, profiler)
	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{Purity: true})
	if result.Purity == nil || result.Purity.Status != "ok" {
		t.Fatalf("画像不可用时必须保持原证据，不得猜结论: %+v", result.Purity)
	}
	if result.TorExit == nil || result.TorExit.Status != TorUnknown {
		t.Fatalf("画像不可用应以 unknown 上送（推荐层据此保持未测量），实际 %+v", result.TorExit)
	}
}

// 陈旧名单：结构原样透传（stale-hit/stale-miss），推荐层据此不扣分并如实说明。
func TestPurityAttachesStaleVerdicts(t *testing.T) {
	for _, status := range []string{TorStaleHit, TorStaleMiss} {
		profiler := &stubProfiler{verdict: TorVerdict{Status: status, Detail: "陈旧名单"}}
		executor := newPurityExecutor(t, profiler)
		result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{Purity: true})
		if result.TorExit == nil || result.TorExit.Status != status {
			t.Fatalf("陈旧判定应原样上送 %s，实际 %+v", status, result.TorExit)
		}
	}
}

// 六维外部数据源（Word 表9）：执行器只负责采集事实，评分交给 purity 包。
//
// 三个必须钉住的行为：
//  1. 已配置且返回 hit 的维度原样上送（DNSBL 逐条计数 count 不能丢）；
//  2. 查询失败（HTTP 500）与未配置的维度一律 unknown——绝不冒充「未命中」；
//  3. 没开启纯度检查时不发任何外部请求（PurityFacts 保持 nil）。
//
// 网络只访问本地 httptest 服务，不触达任何真实外部节点。
func TestExecutorCollectsPurityFactsFailClosed(t *testing.T) {
	measured := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/asn":
			_, _ = w.Write([]byte(`{"status":"hit","count":1,"detail":"AS15169 机房段"}`))
		case "/dnsbl":
			_, _ = w.Write([]byte(`{"status":"hit","count":3,"detail":"命中 3 条名单"}`))
		case "/boom":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(measured.Close)

	executor := newPurityExecutor(t, nil)
	executor.PuritySources = purity.Sources{
		DatacenterASN: purity.NewHTTPSource(purity.HTTPSourceConfig{
			URL: measured.URL + "/asn", Dimension: purity.DimDatacenterASN,
		}),
		DNSBL: purity.NewHTTPSource(purity.HTTPSourceConfig{
			URL: measured.URL + "/dnsbl", Dimension: purity.DimDNSBL,
		}),
		Abuse: purity.NewHTTPSource(purity.HTTPSourceConfig{
			URL: measured.URL + "/boom", Dimension: purity.DimAbuse,
		}),
		// RegCountry 故意不配置：未配置必须是「未测量」而不是「未命中」。
	}

	result := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{Purity: true})
	if result.PurityFacts == nil {
		t.Fatal("开启纯度检查时必须上送外部维度事实，否则评分层无法区分未测量")
	}
	facts := *result.PurityFacts
	if facts.DatacenterASN.Status != purity.StatusHit {
		t.Fatalf("机房 ASN 命中应原样上送，实际 %+v", facts.DatacenterASN)
	}
	if facts.DNSBL.Status != purity.StatusHit || facts.DNSBL.Count != 3 {
		t.Fatalf("DNSBL 逐条计数不能丢，实际 %+v", facts.DNSBL)
	}
	if facts.Abuse.Status != purity.StatusUnknown {
		t.Fatalf("数据源 HTTP 500 必须按未测量处理，不得落 miss: %+v", facts.Abuse)
	}
	if facts.RegCountry.Status != purity.StatusUnknown {
		t.Fatalf("未配置的数据源必须按未测量处理，不得落 miss: %+v", facts.RegCountry)
	}
	for name, fact := range map[string]purity.Measurement{
		"datacenterAsn": facts.DatacenterASN,
		"dnsbl":         facts.DNSBL,
		"abuse":         facts.Abuse,
		"regCountry":    facts.RegCountry,
	} {
		if fact.Status == purity.StatusMiss && fact.Detail == "" {
			t.Fatalf("%s 的未命中必须来自实测并带说明，实际 %+v", name, fact)
		}
	}

	// 未开启纯度检查：一次外部请求都不该发生。
	off := executor.Run(context.Background(), NodeRef{ID: "n1", Protocol: "ss"}, Options{})
	if off.PurityFacts != nil {
		t.Fatalf("未开启纯度检查时不得采集外部维度: %+v", off.PurityFacts)
	}
}
