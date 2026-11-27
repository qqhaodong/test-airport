package export

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func sampleNodes() []Node {
	return []Node{
		{ID: "n1", Name: "香港-01", Protocol: "ss", Host: "hk.example.com", Port: 8388, Credential: "aes-256-gcm:realpass1"},
		{ID: "n2", Name: "日本-01", Protocol: "trojan", Host: "jp.example.com", Port: 443, TLS: true, Credential: "realpass2"},
	}
}

func fixedOptions() Options {
	options := DefaultOptions()
	options.Now = time.Date(2026, 11, 5, 16, 20, 0, 0, time.Local)
	return options
}

// 默认必须写占位凭据：真实密码一个都不能出现在文件里。
func TestBuildDefaultsToPlaceholderCredentials(t *testing.T) {
	content, err := Build(sampleNodes(), fixedOptions())
	if err != nil {
		t.Fatalf("生成失败: %v", err)
	}
	if strings.Contains(content, "realpass1") || strings.Contains(content, "realpass2") {
		t.Fatalf("默认导出泄漏真实凭据:\n%s", content)
	}
	if !strings.Contains(content, "password: \""+PlaceholderPassword+"\"") {
		t.Fatalf("ss 密码应写占位符:\n%s", content)
	}
	if strings.Count(content, PlaceholderPassword) != 2 {
		t.Fatalf("两个节点都应使用占位凭据:\n%s", content)
	}
	if !strings.Contains(content, "凭据：占位符") {
		t.Fatal("文件头必须写明凭据口径")
	}
	if err := Validate(content, TemplateMinimal); err != nil {
		t.Fatalf("生成的配置应通过结构校验: %v", err)
	}
}

// 只有显式关闭占位开关才写真实凭据，并在文件头给出外发警示。
func TestBuildWritesRealCredentialsOnlyWhenAsked(t *testing.T) {
	options := fixedOptions()
	options.Placeholder = false
	content, err := Build(sampleNodes(), options)
	if err != nil {
		t.Fatalf("生成失败: %v", err)
	}
	if !strings.Contains(content, "realpass1") || !strings.Contains(content, "realpass2") {
		t.Fatalf("关闭占位后应写真实凭据:\n%s", content)
	}
	if !strings.Contains(content, "请勿外发该文件") {
		t.Fatal("真实凭据模式必须带外发警示")
	}
	if err := Validate(content, TemplateMinimal); err != nil {
		t.Fatalf("真实凭据配置同样要过校验: %v", err)
	}
}

func TestBuildTemplates(t *testing.T) {
	for _, template := range []Template{TemplateMinimal, TemplateProxies, TemplateFull} {
		options := fixedOptions()
		options.Template = template
		content, err := Build(sampleNodes(), options)
		if err != nil {
			t.Fatalf("模板 %s 生成失败: %v", template, err)
		}
		if err := Validate(content, template); err != nil {
			t.Fatalf("模板 %s 未过结构校验: %v\n%s", template, err, content)
		}
		hasPort := strings.Contains(content, "mixed-port: 7890")
		if template == TemplateProxies && hasPort {
			t.Fatal("仅代理节点模板不应带 mixed-port")
		}
		if template != TemplateProxies && !hasPort {
			t.Fatalf("模板 %s 应带 mixed-port:", template)
		}
		if template == TemplateFull && !strings.Contains(content, "IPCheck-Auto") {
			t.Fatal("完整配置应包含故障转移组")
		}
	}
}

func TestBuildRejectsBadInput(t *testing.T) {
	if _, err := Build(nil, fixedOptions()); err == nil {
		t.Fatal("未选节点必须拒绝生成")
	}
	options := fixedOptions()
	options.Template = "unknown"
	if _, err := Build(sampleNodes(), options); err == nil {
		t.Fatal("未知模板必须拒绝")
	}
	options = fixedOptions()
	options.MixedPort = 80
	if _, err := Build(sampleNodes(), options); err == nil {
		t.Fatal("非法端口必须拒绝")
	}
	tooMany := make([]Node, MaxNodes+1)
	for index := range tooMany {
		tooMany[index] = Node{Name: "n", Protocol: "ss", Host: "h", Port: 1, Credential: "aes-256-gcm:p"}
	}
	if _, err := Build(tooMany, fixedOptions()); err == nil {
		t.Fatal("超过 500 个必须拒绝")
	}
}

func TestValidateCatchesBrokenConfig(t *testing.T) {
	if err := Validate("", TemplateMinimal); err == nil {
		t.Fatal("空内容必须失败")
	}
	broken := "mixed-port: 7890\nproxies:\n  - name: a\n    type: ss\nrules:\n  - MATCH,DIRECT\n"
	err := Validate(broken, TemplateMinimal)
	if err == nil || !strings.Contains(err.Error(), "server") {
		t.Fatalf("缺少 server 必须报出来，实际 %v", err)
	}
	noRules := "mixed-port: 7890\nproxies:\n  - name: a\n    type: ss\n    server: h\n    port: 1\n"
	if err := Validate(noRules, TemplateMinimal); err == nil {
		t.Fatal("缺少 rules 必须失败")
	}
	if err := Validate(noRules, TemplateProxies); err != nil {
		t.Fatalf("仅代理节点模板不要求 rules: %v", err)
	}
}

// 重名节点必须自动改名：mihomo 对重名 proxies 是直接拒绝。
func TestBuildDeduplicatesNames(t *testing.T) {
	nodes := []Node{
		{Name: "香港", Protocol: "ss", Host: "a", Port: 1, Credential: "aes-256-gcm:p"},
		{Name: "香港", Protocol: "ss", Host: "b", Port: 1, Credential: "aes-256-gcm:p"},
	}
	content, err := Build(nodes, fixedOptions())
	if err != nil {
		t.Fatalf("生成失败: %v", err)
	}
	if !strings.Contains(content, "香港 #2") {
		t.Fatalf("重名节点没有自动改名:\n%s", content)
	}
}

// proxyNamesFromContent 从生成的 YAML 里读出 proxies 段的最终名称，用于断言「最终名称」唯一。
func proxyNamesFromContent(t *testing.T, content string) []string {
	t.Helper()
	var names []string
	inProxies := false
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case line == "proxies:":
			inProxies = true
		case line == "proxy-groups:" || line == "rules:":
			inProxies = false
		case inProxies && strings.HasPrefix(trimmed, "- name:"):
			raw := strings.TrimSpace(strings.TrimPrefix(trimmed, "- name:"))
			if strings.HasPrefix(raw, `"`) {
				unquoted, err := strconv.Unquote(raw)
				if err != nil {
					t.Fatalf("名称不是合法的引号字符串: %s", raw)
				}
				raw = unquoted
			}
			names = append(names, raw)
		}
	}
	return names
}

// 回归（v3 审查：名称碰撞）：旧 uniqueNames 只按 base 计数，不检查「最终名」是否已被占用，
// 于是 ["香港","香港","香港 #2"] 会产出两个「香港 #2」，mihomo 会直接拒绝加载。
func TestBuildKeepsFinalNamesGloballyUnique(t *testing.T) {
	cases := []struct {
		label string
		input []string
		want  []string
	}{
		{label: "原名含编号（审查原例）", input: []string{"香港", "香港", "香港 #2"}, want: []string{"香港", "香港 #2", "香港 #3"}},
		{label: "多层碰撞", input: []string{"香港", "香港", "香港 #2", "香港 #2"}, want: []string{"香港", "香港 #2", "香港 #3", "香港 #4"}},
		{label: "编号在前", input: []string{"香港 #2", "香港", "香港"}, want: []string{"香港 #2", "香港", "香港 #3"}},
		{label: "空白名与真实名撞车", input: []string{"", "  ", "节点 2"}, want: []string{"节点 1", "节点 2", "节点 2 #2"}},
		{label: "首尾空白折叠", input: []string{" 香港 ", "香港"}, want: []string{"香港", "香港 #2"}},
		{label: "纯空白名互撞", input: []string{"", "", ""}, want: []string{"节点 1", "节点 2", "节点 3"}},
		{label: "编号与原始名三层", input: []string{"香港 #2", "香港 #2", "香港", "香港 #2"}, want: []string{"香港 #2", "香港 #3", "香港", "香港 #4"}},
		{
			label: "名称本身含空白加井号（必须加引号才能往返）",
			input: []string{"Hong Kong # note", "Hong Kong # note"},
			want:  []string{"Hong Kong # note", "Hong Kong # note #2"},
		},
		{
			label: "原名就叫香港 #2 且不撞车",
			input: []string{"香港", "香港 #2"},
			want:  []string{"香港", "香港 #2"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			nodes := make([]Node, 0, len(tc.input))
			for index, raw := range tc.input {
				nodes = append(nodes, Node{
					ID:         "n" + strconv.Itoa(index),
					Name:       raw,
					Protocol:   "ss",
					Host:       "h" + strconv.Itoa(index),
					Port:       1000 + index,
					Credential: "aes-256-gcm:p",
				})
			}
			options := fixedOptions()
			options.Template = TemplateProxies // 只有 proxies 段，避免组名干扰名称统计
			content, err := Build(nodes, options)
			if err != nil {
				t.Fatalf("生成失败: %v", err)
			}
			names := proxyNamesFromContent(t, content)
			if len(names) != len(tc.input) {
				t.Fatalf("节点数不符：want %d got %d\n%s", len(tc.input), len(names), content)
			}
			if len(tc.want) > 0 {
				if strings.Join(names, "|") != strings.Join(tc.want, "|") {
					t.Fatalf("最终名称序列不符：\nwant %v\n got %v\n%s", tc.want, names, content)
				}
			}
			seen := map[string]int{}
			for index, name := range names {
				if strings.TrimSpace(name) == "" {
					t.Errorf("第 %d 个最终名称不得为空", index+1)
				}
				if previous, ok := seen[name]; ok {
					t.Errorf("最终名称重复：「%s」（第 %d 个与第 %d 个）\n%s", name, previous+1, index+1, content)
				}
				seen[name] = index
			}
			// 生成结果必须自洽：修好去重后，Validate 也应承认它是合法的。
			if err := Validate(content, options.Template); err != nil {
				t.Errorf("生成的配置应通过结构校验: %v", err)
			}
			// 稳定性：同样输入两次必须给出逐字一致的结果。
			again, err := Build(nodes, options)
			if err != nil {
				t.Fatalf("二次生成失败: %v", err)
			}
			if again != content {
				t.Error("同样输入两次生成的正文应完全一致")
			}
		})
	}
}

// 校验必须拒绝重复的最终名称：即使名字被引号包起来、与裸写形式是同一个名字也要判重。
func TestValidateRejectsDuplicateFinalNames(t *testing.T) {
	duplicate := "mixed-port: 7890\nproxies:\n" +
		"  - name: 香港\n    type: ss\n    server: a\n    port: 1\n" +
		"  - name: 香港\n    type: ss\n    server: b\n    port: 2\n" +
		"rules:\n  - MATCH,DIRECT\n"
	err := Validate(duplicate, TemplateMinimal)
	if err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("重复名称必须被拒绝，实际 %v", err)
	}

	quoted := "mixed-port: 7890\nproxies:\n" +
		"  - name: 香港\n    type: ss\n    server: a\n    port: 1\n" +
		"  - name: \"香港\"\n    type: ss\n    server: b\n    port: 2\n" +
		"rules:\n  - MATCH,DIRECT\n"
	if err := Validate(quoted, TemplateMinimal); err == nil {
		t.Fatal("引号与裸写的同名节点也必须判重")
	}

	// 生成器对含 # 的名称一定加引号（yamlScalar 把 # 当非安全字符），这才是「香港 #2」。
	unique := "mixed-port: 7890\nproxies:\n" +
		"  - name: 香港\n    type: ss\n    server: a\n    port: 1\n" +
		"  - name: \"香港 #2\"\n    type: ss\n    server: b\n    port: 2\n" +
		"rules:\n  - MATCH,DIRECT\n"
	if err := Validate(unique, TemplateMinimal); err != nil {
		t.Fatalf("名称不重复时必须通过: %v", err)
	}

	// 反过来的语义同样要守住：未加引号的 `香港 #2` 是「香港」+ 注释，与 `香港` 重名。
	unquotedNumbered := "mixed-port: 7890\nproxies:\n" +
		"  - name: 香港\n    type: ss\n    server: a\n    port: 1\n" +
		"  - name: 香港 #2\n    type: ss\n    server: b\n    port: 2\n" +
		"rules:\n  - MATCH,DIRECT\n"
	if err := Validate(unquotedNumbered, TemplateMinimal); err == nil {
		t.Fatal("未加引号的 `香港 #2` 在 YAML 里是「香港」+ 注释，必须与「香港」判重")
	}
}

// 回归（v1 审查）：名称提取必须是 YAML 语义，而不是把整行尾巴当名称。
// 未加引号的标量里「空白 + #」起注释，所以 `Hong Kong # note` 的名称就是 `Hong Kong`。
func TestValidateExtractsNamesPerYAMLScalarSemantics(t *testing.T) {
	// ① 注释不改变名称语义：同名必须判重。
	commented := "mixed-port: 7890\nproxies:\n" +
		"  - name: Hong Kong\n    type: ss\n    server: a\n    port: 1\n" +
		"  - name: Hong Kong # note\n    type: ss\n    server: b\n    port: 2\n" +
		"rules:\n  - MATCH,DIRECT\n"
	err := Validate(commented, TemplateMinimal)
	if err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("`Hong Kong # note` 与 `Hong Kong` 是同一个名称，必须判重，实际 %v", err)
	}

	// ② 引号后的注释只是注释，名称仍是引号里的值。
	quotedWithComment := "mixed-port: 7890\nproxies:\n" +
		"  - name: 香港\n    type: ss\n    server: a\n    port: 1\n" +
		"  - name: \"香港\" # 备注\n    type: ss\n    server: b\n    port: 2\n" +
		"rules:\n  - MATCH,DIRECT\n"
	if err := Validate(quotedWithComment, TemplateMinimal); err == nil {
		t.Fatal("引号后带注释的同名节点也必须判重")
	}

	// ③ 引号内的 # 不是注释：两个名称确实不同，必须通过。
	quotedHash := "mixed-port: 7890\nproxies:\n" +
		"  - name: 香港\n    type: ss\n    server: a\n    port: 1\n" +
		"  - name: \"香港 #2\"\n    type: ss\n    server: b\n    port: 2\n" +
		"rules:\n  - MATCH,DIRECT\n"
	if err := Validate(quotedHash, TemplateMinimal); err != nil {
		t.Fatalf("引号内的 # 不是注释，两个名称不同，应通过: %v", err)
	}

	// ④ # 前面没有空白时不是注释，它是名称的一部分。
	inline := "mixed-port: 7890\nproxies:\n" +
		"  - name: Hong#Kong\n    type: ss\n    server: a\n    port: 1\n" +
		"  - name: Hong\n    type: ss\n    server: b\n    port: 2\n" +
		"rules:\n  - MATCH,DIRECT\n"
	if err := Validate(inline, TemplateMinimal); err != nil {
		t.Fatalf("`Hong#Kong` 与 `Hong` 不同名，应通过: %v", err)
	}

	// ⑤ 整个值是注释 → 名称为空，必须拒绝（而不是把注释当名字）。
	emptyByComment := "mixed-port: 7890\nproxies:\n" +
		"  - name: # 这里没填\n    type: ss\n    server: a\n    port: 1\n" +
		"rules:\n  - MATCH,DIRECT\n"
	if err := Validate(emptyByComment, TemplateMinimal); err == nil {
		t.Fatal("名称整体是注释时应视为空名称并拒绝")
	}
}

func TestWriteFileUses0600(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "exports")
	path, err := WriteFile(dir, FileName(fixedOptions().Now), "proxies: []\n")
	if err != nil {
		t.Fatalf("落盘失败: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("读取文件失败: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("导出文件权限必须是 0600，实际 %o", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("读取目录失败: %v", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("导出目录权限必须是 0700，实际 %o", dirInfo.Mode().Perm())
	}
	if filepath.Base(path) != "ipcheck-20261105-1620.yaml" {
		t.Fatalf("文件名不符合 ipcheck-YYYYMMDD-HHmm.yaml: %s", path)
	}
	if _, err := WriteFile(dir, "../escape.yaml", "x"); err == nil {
		t.Fatal("路径穿越必须被拒绝")
	}
}

// 回归（review revise ②）：os.MkdirAll(dir, 0700) 对**已存在**的目录是 no-op，
// 既有的 0755 导出目录不会被收紧，等于 0700 边界形同虚设。
// 这个测试先证明问题：目录在写之前是 0755，写之后必须变成 0700。
func TestWriteFileTightensExistingDirectoryPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "exports")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("准备既有目录失败: %v", err)
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatalf("显式放宽目录权限失败: %v", err)
	}
	before, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("读取目录失败: %v", err)
	}
	if before.Mode().Perm() != 0o755 {
		t.Fatalf("前置条件不成立：既有目录应为 0755，实际 %o", before.Mode().Perm())
	}

	path, err := WriteFile(dir, FileName(fixedOptions().Now), "proxies: []\n")
	if err != nil {
		t.Fatalf("落盘失败: %v", err)
	}
	dirInfo, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("写入后读取目录失败: %v", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Errorf("既有 0755 导出目录必须被收紧到 0700，实际 %o", dirInfo.Mode().Perm())
	}
	fileInfo, err := os.Stat(path)
	if err != nil {
		t.Fatalf("读取导出文件失败: %v", err)
	}
	if fileInfo.Mode().Perm() != 0o600 {
		t.Errorf("收紧目录不应影响文件 0600，实际 %o", fileInfo.Mode().Perm())
	}

	// 第二次写入同一个目录也不能把权限放回去。
	if _, err := WriteFile(dir, "second.yaml", "proxies: []\n"); err != nil {
		t.Fatalf("第二次落盘失败: %v", err)
	}
	again, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("再次读取目录失败: %v", err)
	}
	if again.Mode().Perm() != 0o700 {
		t.Errorf("重复写入后目录仍须为 0700，实际 %o", again.Mode().Perm())
	}
}
