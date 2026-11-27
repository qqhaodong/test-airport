// yamlcheck 是取证用的小工具：用**真实 YAML 解析器**（gopkg.in/yaml.v3）读取一份
// 导出配置，把 proxies 名称、每个 name 的标量标签、proxy-groups 的引用打印成 JSON。
//
// 它只被 scripts/evidence/capture-m4-smoke.mjs 调用，用来在证据里独立复核
// 「生成结果确实是合法 YAML、名称保持原值、组引用与节点名一一对应」；
// 不随应用发布（scripts/build_engine.mjs 只构建 ./cmd/ipcheck-engine）。
//
// 用法：go run ./cmd/yamlcheck <config.yaml>
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

type report struct {
	// Names 是 proxies 段按顺序解出的节点名。
	Names []string `json:"names"`
	// NameTags 是每个 name 标量的 YAML 标签：必须全是 "!!str"，
	// 出现 "!!bool" / "!!int" 说明名字被当成非字符串解析了。
	NameTags []string `json:"nameTags"`
	// Groups 是「组名 → 引用列表」。
	Groups map[string][]string `json:"groups"`
	// RuleCount / MixedPort 用于确认模板差异。
	RuleCount int `json:"ruleCount"`
	MixedPort int `json:"mixedPort"`
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "用法: yamlcheck <config.yaml>")
		os.Exit(2)
	}
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "读取文件失败: %v\n", err)
		os.Exit(1)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		// 只回显行列位置，不回显正文：配置文件里可能有真实凭据。
		fmt.Fprintf(os.Stderr, "YAML 解析失败: %v\n", err)
		os.Exit(1)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		fmt.Fprintln(os.Stderr, "YAML 顶层结构异常")
		os.Exit(1)
	}
	root := doc.Content[0]
	out := report{Groups: map[string][]string{}}

	if proxies := mappingValue(root, "proxies"); proxies != nil && proxies.Kind == yaml.SequenceNode {
		for index, item := range proxies.Content {
			name := mappingValue(item, "name")
			if name == nil {
				fmt.Fprintf(os.Stderr, "第 %d 个节点缺少 name\n", index+1)
				os.Exit(1)
			}
			out.Names = append(out.Names, name.Value)
			out.NameTags = append(out.NameTags, name.Tag)
		}
	}
	if groups := mappingValue(root, "proxy-groups"); groups != nil && groups.Kind == yaml.SequenceNode {
		for _, item := range groups.Content {
			name := mappingValue(item, "name")
			refs := mappingValue(item, "proxies")
			if name == nil || refs == nil || refs.Kind != yaml.SequenceNode {
				fmt.Fprintln(os.Stderr, "proxy-groups 结构不完整")
				os.Exit(1)
			}
			list := make([]string, 0, len(refs.Content))
			for _, ref := range refs.Content {
				list = append(list, ref.Value)
			}
			out.Groups[name.Value] = list
		}
	}
	if rules := mappingValue(root, "rules"); rules != nil && rules.Kind == yaml.SequenceNode {
		out.RuleCount = len(rules.Content)
	}
	if port := mappingValue(root, "mixed-port"); port != nil {
		out.MixedPort = atoi(port.Value)
	}

	encoded, err := json.Marshal(out)
	if err != nil {
		fmt.Fprintf(os.Stderr, "序列化结果失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(string(encoded))
}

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

func atoi(raw string) int {
	value := 0
	for _, r := range raw {
		if r < '0' || r > '9' {
			return 0
		}
		value = value*10 + int(r-'0')
	}
	return value
}
