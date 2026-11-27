package check

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"ipcheck/engine/internal/probe"
)

// 三类会把「品牌名」当成服务可用证据的页面，外加一个 JSON 形状的登录页。
// 旧默认目标用 robots.txt / 品牌页命中品牌名就判 ok，这四种都必须不能是 ok。
var nonServicePageFixtures = map[string]struct {
	contentType string
	body        string
}{
	"品牌登录页": {
		"text/html; charset=utf-8",
		`<!doctype html><html><head><title>Sign in | ChatGPT · Netflix · YouTube</title></head>` +
			`<body>Sign in to continue. chatgpt claude gemini netflix youtube ` +
			`<a href="/auth/login">Log in</a></body></html>`,
	},
	"静态 robots.txt": {
		"text/plain; charset=utf-8",
		"User-agent: *\nDisallow: /\nSitemap: https://chatgpt.com/sitemap.xml\n" +
			"# chatgpt google gemini netflix youtube anthropic\n",
	},
	"地区限制页": {
		"text/html; charset=utf-8",
		`<!doctype html><html><body><h1>Netflix</h1>` +
			`This title is not available in your country. unsupported_country youtube gemini chatgpt` +
			`</body></html>`,
	},
	"JSON 登录页": {
		"application/json",
		`{"error":"sign in required","models":[],"chatgpt":true,"netflix":true}`,
	},
}

func localEndpoint(t *testing.T, page string, source probe.Endpoint) probe.Endpoint {
	t.Helper()
	fixture := nonServicePageFixtures[page]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", fixture.contentType)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(fixture.body))
	}))
	t.Cleanup(server.Close)
	source.URL = server.URL
	return source
}

// 默认目标逐项对四类反例页面分类：任何一项判 ok 都是误报。
func TestDefaultTargetsRejectNonServicePages(t *testing.T) {
	targets := DefaultTargets()
	client := &http.Client{Timeout: 2 * time.Second}
	for group, endpoints := range map[string]map[string]probe.Endpoint{
		"AI":        targets.AI,
		"Streaming": targets.Streaming,
	} {
		for name, endpoint := range endpoints {
			for page := range nonServicePageFixtures {
				t.Run(group+"/"+name+"/"+page, func(t *testing.T) {
					local := localEndpoint(t, page, endpoint)
					evidence := probe.Classify(context.Background(), client, local)
					if evidence.Status == probe.StatusOK {
						t.Fatalf("%s/%s 被 %s 误判为 ok：%+v", group, name, page, evidence)
					}
					if evidence.Status == probe.StatusUnknown || evidence.Status == probe.StatusRestricted ||
						evidence.Status == probe.StatusBlocked {
						return
					}
					t.Fatalf("%s/%s 对 %s 给出非法状态 %q", group, name, page, evidence.Status)
				})
			}
		}
	}
}

// 正向对照：只有服务自己的结构化 JSON（含全部服务字段与特征）才能判 ok。
// YouTube Premium 不走结构化接口（见 TestYouTubeEvidenceSupportsPremiumClaim）。
func TestDefaultTargetsAcceptStructuredServiceEvidence(t *testing.T) {
	body := `{"models":[{"slug":"gpt-4","name":"models/gemini-1.5"}],` +
		`"uuid":"org-1","name":"organization","video":{"id":81215567},"title":"Example",` +
		`"service":"chatgpt claude gemini netflix"}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()
	client := &http.Client{Timeout: 2 * time.Second}

	targets := DefaultTargets()
	for group, endpoints := range map[string]map[string]probe.Endpoint{
		"AI":        targets.AI,
		"Streaming": {"netflix": targets.Streaming["netflix"]},
	} {
		for name, endpoint := range endpoints {
			t.Run(group+"/"+name, func(t *testing.T) {
				endpoint.URL = server.URL
				evidence := probe.Classify(context.Background(), client, endpoint)
				if evidence.Status != probe.StatusOK {
					t.Fatalf("结构化服务证据应判 ok，实际 %+v", evidence)
				}
			})
		}
	}
}

// YouTube Premium 的证据矩阵（审查 P1）：
// 元数据（oEmbed provider_name/title）不证明视频可播放、Premium 或地区可用，
// 任何"只有元数据、或元数据 + video unavailable 错误"的响应都不得判 ok。
func TestYouTubeEvidenceSupportsPremiumClaim(t *testing.T) {
	youtube := DefaultTargets().Streaming["youtube"]
	client := &http.Client{Timeout: 2 * time.Second}
	serve := func(t *testing.T, contentType, body string) probe.Endpoint {
		t.Helper()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", contentType)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(server.Close)
		youtube.URL = server.URL
		return youtube
	}

	t.Run("Premium 页可用性声明才支撑可用结论", func(t *testing.T) {
		local := serve(t, "text/html; charset=utf-8",
			`<!doctype html><html><head><title>YouTube Premium</title></head><body>`+
				`<h1>YouTube Premium</h1><p>YouTube Premium is available in your country.</p></body></html>`)
		evidence := probe.Classify(context.Background(), client, local)
		if evidence.Status != probe.StatusOK {
			t.Fatalf("Premium 可用性声明应判 ok，实际 %+v", evidence)
		}
	})

	t.Run("oEmbed 元数据不证明可用，证据不足应 unknown", func(t *testing.T) {
		local := serve(t, "application/json",
			`{"provider_name":"YouTube","title":"Me at the zoo","type":"video","version":"1.0"}`)
		evidence := probe.Classify(context.Background(), client, local)
		if evidence.Status == probe.StatusOK {
			t.Fatalf("元数据不得判 ok（不证明视频可播放/Premium/地区可用）：%+v", evidence)
		}
		if evidence.Status != probe.StatusUnknown {
			t.Fatalf("元数据属于证据不足，应 unknown，实际 %+v", evidence)
		}
	})

	t.Run("元数据加 video unavailable 错误不得判 ok", func(t *testing.T) {
		// 审查点名的反例：带 provider_name/title 且含 video unavailable 错误的 JSON。
		local := serve(t, "application/json",
			`{"provider_name":"YouTube","title":"Me at the zoo","type":"video",`+
				`"error":{"code":400,"message":"Video unavailable"}}`)
		evidence := probe.Classify(context.Background(), client, local)
		if evidence.Status == probe.StatusOK {
			t.Fatalf("元数据 + video unavailable 错误不得判 ok：%+v", evidence)
		}
		if evidence.Status != probe.StatusUnknown {
			t.Fatalf("含 video unavailable 反证应 unknown，实际 %+v", evidence)
		}
	})

	t.Run("可用性声明与 video unavailable 并存时反证否决", func(t *testing.T) {
		local := serve(t, "application/json",
			`{"page":"YouTube Premium is available in your country.","detail":"Video unavailable"}`)
		evidence := probe.Classify(context.Background(), client, local)
		if evidence.Status != probe.StatusUnknown {
			t.Fatalf("反证（video unavailable）必须否决可用结论，实际 %+v", evidence)
		}
	})

	t.Run("Premium 不可用声明判 restricted", func(t *testing.T) {
		local := serve(t, "text/html; charset=utf-8",
			`<!doctype html><html><head><title>YouTube Premium</title></head><body>`+
				`<p>YouTube Premium is not available in your country.</p></body></html>`)
		evidence := probe.Classify(context.Background(), client, local)
		if evidence.Status != probe.StatusRestricted {
			t.Fatalf("Premium 不可用声明应判 restricted，实际 %+v", evidence)
		}
	})
}

// 默认目标不允许再退回 robots.txt / 品牌页那种"命中品牌名即 ok"的配置；
// 且证据必须支撑各项目的展示结论：结构化服务用 JSON 字段 + 全量特征证据，
// YouTube Premium 用 Premium 页自身的可用性声明（结论语句，不是品牌名匹配）。
func TestDefaultTargetsNoLongerUseWeakBrandEvidence(t *testing.T) {
	targets := DefaultTargets()
	structured := map[string]probe.Endpoint{
		"chatgpt": targets.AI["chatgpt"],
		"claude":  targets.AI["claude"],
		"gemini":  targets.AI["gemini"],
		"netflix": targets.Streaming["netflix"],
	}
	for name, endpoint := range structured {
		if !endpoint.RequireJSON {
			t.Errorf("%s 必须要求结构化 JSON 证据", name)
		}
		if len(endpoint.OKJSONFields) == 0 || len(endpoint.OKBodyAll) == 0 {
			t.Errorf("%s 缺少服务字段/全量特征", name)
		}
		if len(endpoint.RejectBody) == 0 {
			t.Errorf("%s 缺少登录/robots/地区限制反证", name)
		}
		if strings.Contains(endpoint.URL, "robots.txt") {
			t.Errorf("%s 仍在用 robots.txt 作为可用性目标", name)
		}
		if len(endpoint.OKBody) > 0 {
			t.Errorf("%s 仍在用「命中任意一个品牌名」的弱正向证据", name)
		}
	}

	youtube := targets.Streaming["youtube"]
	if strings.Contains(youtube.URL, "oembed") || strings.Contains(youtube.URL, "robots.txt") {
		t.Errorf("youtube 仍指向元数据/静态页目标：%s", youtube.URL)
	}
	if len(youtube.OKBody) > 0 {
		t.Error("youtube 仍在用「命中任意一个品牌名」的弱正向证据")
	}
	if len(youtube.RejectBody) == 0 {
		t.Error("youtube 缺少 video unavailable 等反证")
	}
	// 正向证据必须是 Premium 可用性声明本身，元数据字段不算。
	if !containsAllStrings(youtube.OKBodyAll, []string{"premium is available in your country"}) {
		t.Errorf("youtube 正向证据必须包含 Premium 可用性声明，实际 %v", youtube.OKBodyAll)
	}
	for _, token := range youtube.OKJSONFields {
		if token == "provider_name" || token == "title" {
			t.Errorf("youtube 不得再用元数据字段 %q 作为可用性证据", token)
		}
	}
}

func containsAllStrings(haystack, needles []string) bool {
	for _, needle := range needles {
		found := false
		for _, item := range haystack {
			if item == needle {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
