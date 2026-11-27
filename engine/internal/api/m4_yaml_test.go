package api

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"ipcheck/engine/internal/store"
)

// 独立验收发现：节点名「@香港」在 minimal/full/proxies 三种模板里被裸写成
// `- name: @香港`，真实 YAML 解析器直接报错，节点列表与组引用同时失效。
// 这个测试从 HTTP 入口（预览 / 落盘 / 历史重建）复核同一条链路：
// 用真实 YAML 解析器读回，名称保持原值、组引用与节点名一一对应。
func TestExportSpecialCharacterNamesStayValidYAML(t *testing.T) {
	fixture := newM4Fixture(t)
	ctx := context.Background()

	sub, err := fixture.store.CreateSubscription(ctx, store.Subscription{Name: "特殊字符订阅", Kind: "paste", Enabled: true})
	if err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	records := []store.NodeRecord{
		{Name: "@香港", Protocol: "ss", Host: "127.0.0.1", Port: 8811, Credential: "aes-256-gcm:spec-1", Fingerprint: "fp-s1"},
		{Name: "香港 #2", Protocol: "ss", Host: "127.0.0.1", Port: 8812, Credential: "aes-256-gcm:spec-2", Fingerprint: "fp-s2"},
		{Name: `"香港"`, Protocol: "ss", Host: "127.0.0.1", Port: 8813, Credential: "aes-256-gcm:spec-3", Fingerprint: "fp-s3"},
		{Name: "香港", Protocol: "ss", Host: "127.0.0.1", Port: 8814, Credential: "aes-256-gcm:spec-4", Fingerprint: "fp-s4"},
		{Name: "香港", Protocol: "ss", Host: "127.0.0.1", Port: 8815, Credential: "aes-256-gcm:spec-5", Fingerprint: "fp-s5"},
		{Name: "true", Protocol: "trojan", Host: "127.0.0.1", Port: 8816, Credential: "spec-6", Fingerprint: "fp-s6"},
	}
	if _, _, err := fixture.store.ReplaceNodes(ctx, sub.ID, records); err != nil {
		t.Fatalf("写入特殊字符节点失败: %v", err)
	}
	all, err := fixture.store.ListNodes(ctx, store.NodeFilter{Limit: 50})
	if err != nil {
		t.Fatalf("读取节点失败: %v", err)
	}
	byPort := map[int]string{}
	for _, node := range all {
		if node.Port >= 8811 && node.Port <= 8816 {
			byPort[node.Port] = node.ID
		}
	}
	var ids []string
	for port := 8811; port <= 8816; port++ {
		id, ok := byPort[port]
		if !ok {
			t.Fatalf("缺少端口 %d 的节点", port)
		}
		ids = append(ids, id)
	}

	// 去重后的最终名称：`@香港`、`香港 #2`、`"香港"`、`香港`、`香港`（撞车 → #3）、`true`。
	wantNames := []string{"@香港", "香港 #2", `"香港"`, "香港", "香港 #3", "true"}

	for _, template := range []string{"minimal", "full", "proxies"} {
		template := template
		t.Run(template, func(t *testing.T) {
			draft := `{"draft":{"template":"` + template + `","nodeIds":["` +
				strings.Join(ids, `","`) + `"],"mixedPort":7890,"sortByScore":false}}`

			preview := jsonRequest(fixture.server, http.MethodPost, "/api/v1/exports/preview", draft)
			if preview.Code != http.StatusOK {
				t.Fatalf("预览应 200，实际 %d：%s", preview.Code, preview.Body.String())
			}
			payload := decodeBody[struct {
				Content    string `json:"content"`
				Valid      bool   `json:"valid"`
				Credential string `json:"credential"`
			}](t, preview)
			if !payload.Valid {
				t.Fatalf("预览必须通过真实 YAML 校验（valid 应为 true）")
			}
			if payload.Credential != "placeholder" {
				t.Fatalf("预览默认必须是占位凭据，实际 %q", payload.Credential)
			}

			// ① 真实 YAML 解析：名称逐字保持、且都是字符串标量。
			var doc yaml.Node
			if err := yaml.Unmarshal([]byte(payload.Content), &doc); err != nil {
				t.Fatalf("预览内容不是合法 YAML：%v\n%s", err, payload.Content)
			}
			parsed := yamlNodeNames(t, &doc)
			if strings.Join(parsed, "|") != strings.Join(wantNames, "|") {
				t.Fatalf("预览名称经 YAML 往返后不符：\nwant %v\n got %v\n%s", wantNames, parsed, payload.Content)
			}

			// ② 组引用必须与节点名一一对应。
			groups := yamlNodeGroups(t, &doc)
			switch template {
			case "proxies":
				if len(groups) != 0 {
					t.Fatalf("仅代理节点模板不应有 proxy-groups：%v", groups)
				}
			case "minimal":
				assertSameRefs(t, groups, "IPCheck", wantNames)
				assertSameRefs(t, groups, "直连", []string{"DIRECT"})
			case "full":
				assertSameRefs(t, groups, "IPCheck", wantNames)
				assertSameRefs(t, groups, "IPCheck-Auto", wantNames)
				assertSameRefs(t, groups, "直连", []string{"DIRECT"})
			}

			// ③ 凭据安全不变：预览里不能出现夹具真实密码。
			if strings.Contains(payload.Content, "spec-") {
				t.Fatal("预览默认不得出现真实凭据")
			}

			// ④ 落盘与历史重建：文件内容可被真实解析，且重建逐字一致。
			created := jsonRequest(fixture.server, http.MethodPost, "/api/v1/exports", draft)
			if created.Code != http.StatusCreated {
				t.Fatalf("生成应 201，实际 %d：%s", created.Code, created.Body.String())
			}
			saved := decodeBody[struct {
				Path    string `json:"path"`
				Content string `json:"content"`
				Record  struct {
					ID string `json:"id"`
				} `json:"record"`
			}](t, created)
			raw, err := os.ReadFile(saved.Path)
			if err != nil {
				t.Fatalf("读取落盘文件失败: %v", err)
			}
			info, err := os.Stat(saved.Path)
			if err != nil {
				t.Fatalf("读取文件属性失败: %v", err)
			}
			if info.Mode().Perm() != 0o600 {
				t.Fatalf("导出文件必须是 0600，实际 %o", info.Mode().Perm())
			}
			var fileDoc yaml.Node
			if err := yaml.Unmarshal(raw, &fileDoc); err != nil {
				t.Fatalf("落盘文件不是合法 YAML：%v\n%s", err, string(raw))
			}
			if strings.Join(yamlNodeNames(t, &fileDoc), "|") != strings.Join(wantNames, "|") {
				t.Fatalf("落盘文件名称不符：%v", yamlNodeNames(t, &fileDoc))
			}

			detail := doRequest(fixture.server, http.MethodGet, "/api/v1/exports/"+saved.Record.ID, "127.0.0.1:8787", testToken)
			if detail.Code != http.StatusOK {
				t.Fatalf("读取导出记录失败: %d", detail.Code)
			}
			rebuilt := decodeBody[struct {
				Content string `json:"content"`
			}](t, detail).Content
			if rebuilt != string(raw) {
				t.Fatalf("历史重建应与原文件逐字一致")
			}
		})
	}
}

// yamlNodeNames 从真实解析树里取 proxies 段的名称，并断言每个名称都是字符串标量。
func yamlNodeNames(t *testing.T, doc *yaml.Node) []string {
	t.Helper()
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		t.Fatalf("YAML 顶层结构异常：kind=%d", doc.Kind)
	}
	proxies := yamlMappingValue(doc.Content[0], "proxies")
	if proxies == nil || proxies.Kind != yaml.SequenceNode {
		t.Fatalf("proxies 段不是序列")
	}
	names := make([]string, 0, len(proxies.Content))
	for index, item := range proxies.Content {
		name := yamlMappingValue(item, "name")
		if name == nil {
			t.Fatalf("第 %d 个节点缺少 name", index+1)
		}
		if name.Tag != "!!str" {
			t.Fatalf("第 %d 个名称被解析成 %s，必须是字符串（%q）", index+1, name.Tag, name.Value)
		}
		names = append(names, name.Value)
	}
	return names
}

// yamlNodeGroups 从真实解析树里取「组名 → 引用列表」。
func yamlNodeGroups(t *testing.T, doc *yaml.Node) map[string][]string {
	t.Helper()
	groups := map[string][]string{}
	node := yamlMappingValue(doc.Content[0], "proxy-groups")
	if node == nil {
		return groups
	}
	if node.Kind != yaml.SequenceNode {
		t.Fatalf("proxy-groups 段不是序列")
	}
	for _, item := range node.Content {
		name := yamlMappingValue(item, "name")
		refs := yamlMappingValue(item, "proxies")
		if name == nil || refs == nil || refs.Kind != yaml.SequenceNode {
			t.Fatalf("组结构不完整：%+v", item)
		}
		list := make([]string, 0, len(refs.Content))
		for _, ref := range refs.Content {
			if ref.Tag != "!!str" {
				t.Fatalf("组 %q 的引用被解析成 %s，必须是字符串（%q）", name.Value, ref.Tag, ref.Value)
			}
			list = append(list, ref.Value)
		}
		groups[name.Value] = list
	}
	return groups
}

func yamlMappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for index := 0; index+1 < len(node.Content); index += 2 {
		if node.Content[index].Value == key {
			return node.Content[index+1]
		}
	}
	return nil
}

func assertSameRefs(t *testing.T, groups map[string][]string, group string, want []string) {
	t.Helper()
	refs, ok := groups[group]
	if !ok {
		t.Fatalf("缺少组 %q，实际 %v", group, groups)
	}
	if strings.Join(refs, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("组 %q 的引用与节点名不一致：\nwant %v\n got %v", group, want, refs)
	}
}
