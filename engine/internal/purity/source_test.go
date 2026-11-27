package purity

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// 本文件的网络行为测试只访问 httptest 本地 fake 服务，不碰任何真实外部节点。

func TestHTTPSourceMeasuresHitAndMiss(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("ip") == "" {
			t.Errorf("请求必须携带出口 IP，实际 %q", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("ip") == "203.0.113.9" {
			_, _ = w.Write([]byte(`{"status":"hit","count":3,"detail":"spamhaus+2"}`))
		} else {
			_, _ = w.Write([]byte(`{"status":"miss","detail":"no listing"}`))
		}
	}))
	defer server.Close()

	source := NewHTTPSource(HTTPSourceConfig{URL: server.URL, Dimension: DimDNSBL})
	hit, err := source.Lookup(context.Background(), "203.0.113.9")
	if err != nil {
		t.Fatalf("本地 fake 命中不应报错: %v", err)
	}
	if hit.Status != StatusHit || hit.Count != 3 {
		t.Fatalf("命中应带 3 条，实际 %+v", hit)
	}
	miss, err := source.Lookup(context.Background(), "198.51.100.7")
	if err != nil || miss.Status != StatusMiss {
		t.Fatalf("实测未命中应为 miss: %+v err=%v", miss, err)
	}
}

// fail-closed：任何异常路径都必须落 unknown（经 Sources.FactsFor），绝不冒充 miss。
func TestSourcesFailClosedNeverFakesMiss(t *testing.T) {
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/500":
			w.WriteHeader(http.StatusInternalServerError)
		case "/badjson":
			_, _ = w.Write([]byte(`<html>not json</html>`))
		case "/nostatus":
			_, _ = w.Write([]byte(`{"detail":"忘了给 status"}`))
		case "/badstatus":
			_, _ = w.Write([]byte(`{"status":"maybe"}`))
		case "/hit-nocount":
			// 逐条计数维度命中却数不出条数 → 违约，必须按未测量。
			_, _ = w.Write([]byte(`{"status":"hit","detail":"命中但没条数"}`))
		case "/hit-zero":
			_, _ = w.Write([]byte(`{"status":"hit","count":0}`))
		case "/unknown":
			_, _ = w.Write([]byte(`{"status":"unknown","detail":"查不到"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer broken.Close()

	cases := []struct {
		name string
		path string
	}{
		{"HTTP 500", "/500"},
		{"非法 JSON", "/badjson"},
		{"缺 status", "/nostatus"},
		{"非法状态值", "/badstatus"},
		{"显式 unknown", "/unknown"},
		{"连接拒绝（端口未监听）", "http://127.0.0.1:1/dead"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			url := testCase.path
			if len(url) > 0 && url[0] == '/' {
				url = broken.URL + url
			}
			sources := Sources{
				DatacenterASN: NewHTTPSource(HTTPSourceConfig{URL: url, Dimension: DimDatacenterASN}),
				DNSBL:         NewHTTPSource(HTTPSourceConfig{URL: url, Dimension: DimDNSBL}),
				Abuse:         NewHTTPSource(HTTPSourceConfig{URL: url, Dimension: DimAbuse}),
				RegCountry:    NewHTTPSource(HTTPSourceConfig{URL: url, Dimension: DimRegCountry}),
			}
			facts := sources.FactsFor(context.Background(), "203.0.113.9")
			for name, measurement := range map[string]Measurement{
				"DatacenterASN": facts.DatacenterASN,
				"DNSBL":         facts.DNSBL,
				"Abuse":         facts.Abuse,
				"RegCountry":    facts.RegCountry,
			} {
				if measurement.Status != StatusUnknown {
					t.Fatalf("%s 异常路径必须 unknown（不得冒充未命中），实际 %+v", name, measurement)
				}
			}
		})
	}

	// 逐条计数维度：hit 数不出条数一律违约 → unknown；单次维度不需要条数。
	t.Run("逐条维度hit缺条数违约", func(t *testing.T) {
		for _, path := range []string{"/hit-nocount", "/hit-zero"} {
			url := broken.URL + path
			for _, dim := range []Dimension{DimDNSBL, DimAbuse} {
				source := NewHTTPSource(HTTPSourceConfig{URL: url, Dimension: dim})
				if _, err := source.Lookup(context.Background(), "203.0.113.9"); err == nil {
					t.Fatalf("%s %s 必须报错（fail-closed，不冒充 0 条）", dim, path)
				}
			}
			// 单次扣分维度不校验条数：hit 就是实测命中。
			single := NewHTTPSource(HTTPSourceConfig{URL: url, Dimension: DimDatacenterASN})
			got, err := single.Lookup(context.Background(), "203.0.113.9")
			if err != nil || got.Status != StatusHit {
				t.Fatalf("单次维度不校验条数，应命中: %+v err=%v", got, err)
			}
		}
	})
}

// 未配置（nil 源）与查询超时同样是 unknown。
func TestSourcesUnconfiguredAndTimeoutAreUnknown(t *testing.T) {
	sources := Sources{}
	facts := sources.FactsFor(context.Background(), "203.0.113.9")
	if facts.DNSBL.Status != StatusUnknown || facts.Abuse.Status != StatusUnknown ||
		facts.DatacenterASN.Status != StatusUnknown || facts.RegCountry.Status != StatusUnknown {
		t.Fatalf("未配置数据源必须全部 unknown: %+v", facts)
	}

	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(`{"status":"miss"}`))
	}))
	defer slow.Close()

	client := &http.Client{Timeout: 50 * time.Millisecond}
	sources = Sources{Abuse: NewHTTPSource(HTTPSourceConfig{URL: slow.URL, Dimension: DimAbuse, Client: client})}
	facts = sources.FactsFor(context.Background(), "203.0.113.9")
	if facts.Abuse.Status != StatusUnknown {
		t.Fatalf("超时必须 fail-closed 到 unknown，实际 %+v", facts.Abuse)
	}
}

// 多个维度独立 fail-closed：单源失败不影响其他维度出实测结论。
func TestSourcesFailClosedPerDimension(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"miss"}`))
	}))
	defer ok.Close()
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer broken.Close()

	sources := Sources{
		DatacenterASN: NewHTTPSource(HTTPSourceConfig{URL: ok.URL, Dimension: DimDatacenterASN}),
		DNSBL:         NewHTTPSource(HTTPSourceConfig{URL: broken.URL, Dimension: DimDNSBL}),
		Abuse:         NewHTTPSource(HTTPSourceConfig{URL: ok.URL, Dimension: DimAbuse}),
		RegCountry:    NewHTTPSource(HTTPSourceConfig{URL: ok.URL, Dimension: DimRegCountry}),
	}
	facts := sources.FactsFor(context.Background(), "203.0.113.9")
	if facts.DatacenterASN.Status != StatusMiss || facts.Abuse.Status != StatusMiss || facts.RegCountry.Status != StatusMiss {
		t.Fatalf("正常源必须给出实测 miss: %+v", facts)
	}
	if facts.DNSBL.Status != StatusUnknown {
		t.Fatalf("故障源必须 unknown 而不是 miss: %+v", facts.DNSBL)
	}
}

// MapSource 夹具：查不到的 IP 报错（→ unknown），绝不冒充 miss。
func TestMapSourceFixture(t *testing.T) {
	source := MapSource{
		"203.0.113.9": {Status: StatusHit, Count: 2, Detail: "2 条投诉"},
	}
	got, err := source.Lookup(context.Background(), "203.0.113.9")
	if err != nil || got.Count != 2 {
		t.Fatalf("夹具命中应返回 2 条: %+v err=%v", got, err)
	}
	if _, err := source.Lookup(context.Background(), "198.51.100.7"); err == nil {
		t.Fatal("夹具缺失键必须报错（fail-closed），不得返回 miss")
	}
}

// 响应体必须是**单个** JSON 文档：垃圾尾缀与「两个 JSON 拼在一起」都不能被
// 当成「实测未命中」——那会把畸形响应直接变成有结论的清白证明。
func TestHTTPSourceRejectsTrailingContent(t *testing.T) {
	bodies := map[string]string{
		"垃圾尾缀":   `{"status":"miss"}garbage`,
		"第二个JSON": `{"status":"miss"}{"status":"hit","count":1}`,
		"尾随逗号":   `{"status":"miss"},`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()

			sources := Sources{DNSBL: NewHTTPSource(HTTPSourceConfig{URL: server.URL, Dimension: DimDNSBL})}
			facts := sources.FactsFor(context.Background(), "198.51.100.7")
			if facts.DNSBL.Status != StatusUnknown {
				t.Fatalf("畸形响应必须按未测量处理，实际 %+v（body=%q）", facts.DNSBL, body)
			}
			// 关键：不能凭空造出一个「已测量的未命中」。
			scored := Score(Input{DNSBL: facts.DNSBL})
			if scored.Measured || scored.RatingKey != RatingUnknown {
				t.Fatalf("畸形响应不得产生确定评分，实际 %+v", scored)
			}
		})
	}
}

// 合法 JSON 但带尾随空白仍然有效（不能把正常响应误判成畸形）。
func TestHTTPSourceAcceptsTrailingWhitespace(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{\"status\":\"miss\"}\n\t  "))
	}))
	defer server.Close()

	source := NewHTTPSource(HTTPSourceConfig{URL: server.URL, Dimension: DimDNSBL})
	measured, err := source.Lookup(context.Background(), "198.51.100.7")
	if err != nil || measured.Status != StatusMiss {
		t.Fatalf("尾随空白是合法 JSON，应判 miss: %+v err=%v", measured, err)
	}
}

// 条数不可信（超上限）按未测量处理：不虚扣，也不冒充未命中。
func TestHTTPSourceRejectsUnbelievableCount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"hit","count":1000001}`))
	}))
	defer server.Close()

	sources := Sources{DNSBL: NewHTTPSource(HTTPSourceConfig{URL: server.URL, Dimension: DimDNSBL})}
	facts := sources.FactsFor(context.Background(), "198.51.100.7")
	if facts.DNSBL.Status != StatusUnknown {
		t.Fatalf("超过上限的条数必须按未测量处理，实际 %+v", facts.DNSBL)
	}
	if scored := Score(Input{ProxyVPN: Measurement{Status: StatusMiss}, DNSBL: facts.DNSBL}); scored.Score != 100 {
		t.Fatalf("未测量维度不得扣分，应为 100，实际 %d", scored.Score)
	}
}

// 上限内的正常条数照常计分（3 条 → −24），避免把真实数据误判成违约。
func TestHTTPSourceAcceptsLargeButSaneCount(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"hit","count":12}`))
	}))
	defer server.Close()

	facts := (Sources{DNSBL: NewHTTPSource(HTTPSourceConfig{URL: server.URL, Dimension: DimDNSBL})}).
		FactsFor(context.Background(), "198.51.100.7")
	if facts.DNSBL.Status != StatusHit || facts.DNSBL.Count != 12 {
		t.Fatalf("上限内条数应原样接受，实际 %+v", facts.DNSBL)
	}
	if scored := Score(Input{ProxyVPN: Measurement{Status: StatusMiss}, DNSBL: facts.DNSBL}); scored.Score != 4 {
		t.Fatalf("12 条 × 8 = 96，应得 4 分，实际 %d", scored.Score)
	}
}
