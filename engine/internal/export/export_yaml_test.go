package export

import (
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// 本文件用**真实 YAML 解析器**（gopkg.in/yaml.v3：扫描器 + 解析器 + 标量解析）
// 复核导出结果，而不是再写一套「像 YAML 的正则」。独立验收发现的问题正是
// 手写扫描看不出来的：`- name: @香港` 在 YAML 里根本不是合法标量。

// yamlProxyView 是真实解析后的节点视图；用结构体解码可以同时验证字段类型。
type yamlProxyView struct {
	Name   string `yaml:"name"`
	Type   string `yaml:"type"`
	Server string `yaml:"server"`
	Port   int    `yaml:"port"`
}

type yamlGroupView struct {
	Name    string   `yaml:"name"`
	Type    string   `yaml:"type"`
	Proxies []string `yaml:"proxies"`
}

type yamlConfigView struct {
	MixedPort int             `yaml:"mixed-port"`
	Proxies   []yamlProxyView `yaml:"proxies"`
	Groups    []yamlGroupView `yaml:"proxy-groups"`
	Rules     []string        `yaml:"rules"`
}

// parseExportYAML 做一次真实解析；解析失败即测试失败（带原始正文，便于定位）。
func parseExportYAML(t *testing.T, content string) yamlConfigView {
	t.Helper()
	var parsed yamlConfigView
	if err := yaml.Unmarshal([]byte(content), &parsed); err != nil {
		t.Fatalf("生成的配置不是合法 YAML：%v\n--- 配置正文 ---\n%s", err, content)
	}
	return parsed
}

// yamlNameNode 取出 proxies 段每个 name 的原始标量节点。
//
// 只比较解码后的字符串不够：`true` / `123` 这类裸写标量会被 YAML 解析成 bool / int，
// 用字符串字段解码时可能被「宽容」地转换。这里直接看标签必须是 !!str。
func yamlNameNodes(t *testing.T, content string) []*yaml.Node {
	t.Helper()
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		t.Fatalf("生成的配置不是合法 YAML：%v\n--- 配置正文 ---\n%s", err, content)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		t.Fatalf("YAML 顶层不是单个文档节点：kind=%d", doc.Kind)
	}
	root := doc.Content[0]
	proxies := mappingValue(root, "proxies")
	if proxies == nil || proxies.Kind != yaml.SequenceNode {
		t.Fatalf("proxies 段不是序列：%+v", proxies)
	}
	nodes := make([]*yaml.Node, 0, len(proxies.Content))
	for index, item := range proxies.Content {
		name := mappingValue(item, "name")
		if name == nil {
			t.Fatalf("第 %d 个节点没有 name 字段", index+1)
		}
		nodes = append(nodes, name)
	}
	return nodes
}

// mappingValue 返回映射节点中 key 对应的值节点；不存在返回 nil。
func mappingValue(node *yaml.Node, key string) *yaml.Node {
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

// yamlGroupRefs 用真实解析结果返回「组名 → 引用列表」。
func yamlGroupRefs(t *testing.T, content string) map[string][]string {
	t.Helper()
	parsed := parseExportYAML(t, content)
	refs := make(map[string][]string, len(parsed.Groups))
	for _, group := range parsed.Groups {
		refs[group.Name] = group.Proxies
	}
	return refs
}

// specialNames 是本次正确性门要求覆盖的名称集合：@、特殊标点、编号、引号、
// 空白（含制表符与内嵌空格）以及会被 YAML 解析成非字符串的裸写标量。
func specialNames() []string {
	return []string{
		"@香港",       // 独立验收的原始反例
		"@",         // 只有一个保留字符
		"香港@01",     // @ 在中间
		`"香港"`,      // 名字本身带双引号
		`'香港'`,      // 名字本身带单引号
		"香港 #2",     // 名字带「空白 + 井号」编号
		"#香港",       // 名字以井号开头
		"Hong Kong", // 名字含空格
		"香港:01",     // 名字含冒号
		"- 香港",      // 名字以「- + 空格」开头
		"?香港",       // 名字以 ? 开头
		"*星号",       // 名字以 * 开头（别名指示符）
		"&锚点",       // 名字以 & 开头（锚点指示符）
		"!标签",       // 名字以 ! 开头（tag 指示符）
		"%百分号",      // 名字以 % 开头（指令指示符）
		"`反引号`",     // 反向引号在 YAML 里是保留字符
		"{花括号}",     // 流式映射指示符
		"[方括号]",     // 流式序列指示符
		",逗号",       // 名字以逗号开头
		"香港,01",     // 名字含逗号
		"true",      // 裸写会被解析成 bool
		"null",      // 裸写会被解析成 null
		"~",         // null 的另一种写法
		"yes",       // YAML 1.1 布尔
		"on",        // YAML 1.1 布尔
		"123",       // 裸写会被解析成 int
		"1.5",       // 裸写会被解析成 float
		"0x10",      // 十六进制整数
		"---",       // 文档分隔符
		"...",       // 文档结束符
		"香港\t01",    // 内嵌制表符
		"香港  01",    // 连续空格
		"香港\n01",    // 内嵌换行（必须转义，不能断行）
		" 香港 ",      // 首尾空白按既有规则折叠
		"香港 #2",     // 与前面的同名（碰撞续号）
		"香港",        // 与「 香港 」折叠后同名（碰撞续号）
	}
}

// TestBuildEmitsYAMLThatRealParserReadsBackForAllTemplates 是本次的主回归：
// 三种模板 + 特殊字符名称，用真实 YAML 解析器读回，名称必须保持原值、
// 每个名称都是字符串标量、组引用与节点名一一对应。
func TestBuildEmitsYAMLThatRealParserReadsBackForAllTemplates(t *testing.T) {
	for _, template := range []Template{TemplateMinimal, TemplateFull, TemplateProxies} {
		template := template
		t.Run(string(template), func(t *testing.T) {
			raw := specialNames()
			nodes := make([]Node, 0, len(raw))
			for index, name := range raw {
				nodes = append(nodes, Node{
					ID:         "n" + strconv.Itoa(index),
					Name:       name,
					Protocol:   "ss",
					Host:       "h" + strconv.Itoa(index) + ".example.com",
					Port:       10000 + index,
					Credential: "aes-256-gcm:p" + strconv.Itoa(index),
				})
			}
			options := fixedOptions()
			options.Template = template
			content, err := Build(nodes, options)
			if err != nil {
				t.Fatalf("生成失败: %v", err)
			}

			// ① 真实解析不报错。
			parsed := parseExportYAML(t, content)
			if len(parsed.Proxies) != len(nodes) {
				t.Fatalf("解析出的节点数不符：want %d got %d", len(nodes), len(parsed.Proxies))
			}

			// ② 名称逐一保持原值（与去重后的最终名称逐字相同）。
			want := uniqueNames(nodes)
			nameNodes := yamlNameNodes(t, content)
			if len(nameNodes) != len(want) {
				t.Fatalf("name 节点数不符：want %d got %d", len(want), len(nameNodes))
			}
			for index, node := range nameNodes {
				if node.Tag != "!!str" {
					t.Errorf("第 %d 个名称「%s」被 YAML 解析成 %s，必须保持字符串", index+1, node.Value, node.Tag)
				}
				if node.Value != want[index] {
					t.Errorf("第 %d 个名称经 YAML 往返后变化：want %q got %q", index+1, want[index], node.Value)
				}
				if parsed.Proxies[index].Name != want[index] {
					t.Errorf("第 %d 个节点解码名称不符：want %q got %q", index+1, want[index], parsed.Proxies[index].Name)
				}
			}

			// ③ 组引用必须与节点名一一对应（否则 mihomo 会报「组引用了不存在的节点」）。
			groups := yamlGroupRefs(t, content)
			switch template {
			case TemplateProxies:
				if len(groups) != 0 {
					t.Fatalf("仅代理节点模板不应有 proxy-groups，实际 %v", groups)
				}
			case TemplateMinimal:
				assertGroupRefs(t, groups, "IPCheck", want)
				if refs, ok := groups["直连"]; !ok || strings.Join(refs, "|") != "DIRECT" {
					t.Fatalf("直连组引用不符：%v", refs)
				}
			case TemplateFull:
				assertGroupRefs(t, groups, "IPCheck", want)
				assertGroupRefs(t, groups, "IPCheck-Auto", want)
				if refs, ok := groups["直连"]; !ok || strings.Join(refs, "|") != "DIRECT" {
					t.Fatalf("直连组引用不符：%v", refs)
				}
			}

			// ④ 生成结果必须同时通过产品自身的结构校验（真实 YAML 语法门在 Validate 内）。
			if err := Validate(content, template); err != nil {
				t.Fatalf("生成的配置应通过校验: %v\n%s", err, content)
			}

			// ⑤ 凭据口径不变：默认仍是占位符，不含夹具密码。
			if !strings.Contains(content, PlaceholderPassword) {
				t.Error("默认导出必须写占位凭据")
			}
		})
	}
}

func assertGroupRefs(t *testing.T, groups map[string][]string, group string, want []string) {
	t.Helper()
	refs, ok := groups[group]
	if !ok {
		t.Fatalf("缺少组 %q，实际组：%v", group, keysOf(groups))
	}
	if strings.Join(refs, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("组 %q 的引用与节点名不一致：\nwant %q\n got %q", group, want, refs)
	}
}

func keysOf(groups map[string][]string) []string {
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	return keys
}

// TestBuildYAMLScalarStaysStringForAmbiguousValues 单独盯住「裸写会被解析成
// bool / null / number」的名称：这些名字在 YAML 里必须仍然是字符串。
func TestBuildYAMLScalarStaysStringForAmbiguousValues(t *testing.T) {
	cases := map[string]string{
		"true": "布尔", "false": "布尔", "yes": "YAML 1.1 布尔", "no": "YAML 1.1 布尔",
		"on": "YAML 1.1 布尔", "off": "YAML 1.1 布尔",
		"null": "空值", "Null": "空值", "NULL": "空值", "~": "空值",
		"123": "整数", "-42": "负整数", "0x10": "十六进制", "0o17": "八进制",
		"1.5": "浮点", ".5": "浮点", "1e3": "科学计数", ".inf": "无穷", ".nan": "非数",
		"2026-11-05": "时间戳",
		"":           "空字符串",
	}
	for value, kind := range cases {
		quoted := yamlScalar(value)
		var node yaml.Node
		if err := yaml.Unmarshal([]byte("v: "+quoted+"\n"), &node); err != nil {
			t.Fatalf("%s值 %q 序列化后不是合法 YAML（%s）：%v", kind, value, quoted, err)
		}
		valueNode := mappingValue(node.Content[0], "v")
		if valueNode == nil {
			t.Fatalf("%s值 %q 解析后缺少 v 键", kind, value)
		}
		if valueNode.Tag != "!!str" {
			t.Errorf("%s值 %q 被解析成 %s（序列化结果 %q），必须是字符串", kind, value, valueNode.Tag, quoted)
		}
		if valueNode.Value != value {
			t.Errorf("%s值 %q 往返后变化：got %q（序列化结果 %q）", kind, value, valueNode.Value, quoted)
		}
	}
}

// TestValidateRejectsInvalidYAML 是「fail-closed」的兜底门：即使未来某处又写出
// 未加引号的保留字符，校验也必须拒绝，而不是把无效配置当成「校验通过」。
func TestValidateRejectsInvalidYAML(t *testing.T) {
	invalid := "mixed-port: 7890\nproxies:\n" +
		"  - name: @香港\n    type: ss\n    server: a\n    port: 1\n" +
		"rules:\n  - MATCH,DIRECT\n"
	err := Validate(invalid, TemplateMinimal)
	if err == nil {
		t.Fatal("`- name: @香港` 不是合法 YAML，校验必须拒绝")
	}
	if !strings.Contains(err.Error(), "YAML") {
		t.Fatalf("错误信息应指明 YAML 语法问题，实际 %v", err)
	}

	// 合法配置仍然必须通过，避免把门做成「一律拒绝」。
	valid := "mixed-port: 7890\nproxies:\n" +
		"  - name: \"@香港\"\n    type: ss\n    server: a\n    port: 1\n" +
		"rules:\n  - MATCH,DIRECT\n"
	if err := Validate(valid, TemplateMinimal); err != nil {
		t.Fatalf("引号包住的 @香港 是合法 YAML，应通过: %v", err)
	}
}
