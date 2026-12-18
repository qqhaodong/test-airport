// Package export 把节点集合生成为可直接导入 mihomo / Clash Verge 的配置文件。
//
// 三条硬规则（AGENTS.md 与 PRD 5.1.6）：
//  1. **默认写占位凭据**；只有调用方显式声明要真实凭据时才写密码；
//  2. 落盘文件权限 0600、目录 0700，凭据不写日志、不回显在错误里；
//  3. 生成结果必须通过结构校验才算「校验通过」——校验通过才写导出记录。
//
// 校验分两层：真实 YAML 语法解析（gopkg.in/yaml.v3 的扫描器 + 解析器）与结构校验
// （proxies 段、每项必需字段、重复最终名称、端口与监听段的合法性）。
// 不调用 mihomo 二进制；「mihomo 语义校验」需要真实内核，缺失时如实报不可用。
package export

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"ipcheck/engine/internal/kernel"
	"ipcheck/engine/internal/nodeconfig"
)

// codexBeforeTempReopen 是测试注入点：在重新打开临时文件前调用。
// 仅用于确定性交错测试（例如替换临时路径为符号链接）。
// 生产代码中此函数为空操作。
var codexBeforeTempReopen = func(string) {}

// Template 是导出模板。
type Template string

const (
	// TemplateMinimal 是「精简配置」：推荐组 + AI/流媒体规则，日常直接用这一份。
	TemplateMinimal Template = "minimal"
	// TemplateProxies 是「仅代理节点」：只输出 proxies 段，便于合并进现有配置。
	TemplateProxies Template = "proxies"
	// TemplateFull 是「完整配置」：含故障转移组、DNS 与更多规则。
	TemplateFull Template = "full"
)

// ParseTemplate 校验模板取值；未知模板直接拒绝，不静默回落。
func ParseTemplate(raw string) (Template, error) {
	switch Template(raw) {
	case TemplateMinimal, TemplateProxies, TemplateFull:
		return Template(raw), nil
	default:
		return "", fmt.Errorf("模板必须是 minimal / proxies / full，实际 %q", raw)
	}
}

// Labels 返回模板的中文名（界面与导出历史共用）。
func (t Template) Label() string {
	switch t {
	case TemplateMinimal:
		return "精简配置"
	case TemplateProxies:
		return "仅代理节点"
	case TemplateFull:
		return "完整配置"
	default:
		return string(t)
	}
}

// PlaceholderPassword / PlaceholderUUID 是默认占位凭据：一眼能看出没填。
// 定义收拢在 kernel（统一生成器），这里只引用，保证导出与检查/分发同一套占位。
const (
	PlaceholderPassword = kernel.PlaceholderPassword
	PlaceholderUUID     = kernel.PlaceholderUUID
)

// DefaultMixedPort 是导出配置的默认监听端口（PRD：7890；被占用时界面提示改用 17890）。
const DefaultMixedPort = 7890

// Node 是导出所需的节点字段。Credential 不参与 JSON 序列化，避免误进接口。
type Node struct {
	ID         string
	Name       string
	Protocol   string
	Host       string
	Port       int
	TLS        bool
	Credential string
	// Runtime 是版本化规范运行配置（兼容设计 §7.2）：非空时该节点经统一生成器
	// kernel.ProxyEntry 渲染，WS/SNI/REALITY/端口跳跃等全部保留；
	// 为空时退回旧摘要路径（旧数据没有规范配置，不伪造参数）。
	Runtime *nodeconfig.RuntimeConfig
}

// Options 是一次导出的口径。
type Options struct {
	Template    Template
	Placeholder bool
	MixedPort   int
	Now         time.Time
}

// DefaultOptions 与 PRD 默认一致：精简配置 + 占位凭据 + 7890。
func DefaultOptions() Options {
	return Options{Template: TemplateMinimal, Placeholder: true, MixedPort: DefaultMixedPort, Now: time.Now()}
}

// MaxNodes 是单次导出上限（PRD：最多 500 个）。
const MaxNodes = 500

// Build 生成配置文件正文。
//
// 节点顺序由调用方决定（按综合分降序或节点管理顺序），这里只保证「顺序即输出顺序」。
func Build(nodes []Node, opts Options) (string, error) {
	template, err := ParseTemplate(string(opts.Template))
	if err != nil {
		return "", err
	}
	if len(nodes) == 0 {
		return "", errors.New("请先选择要导出的节点")
	}
	if len(nodes) > MaxNodes {
		return "", fmt.Errorf("最多导出 %d 个，请减少选择", MaxNodes)
	}
	if opts.MixedPort == 0 {
		opts.MixedPort = DefaultMixedPort
	}
	if opts.MixedPort < 1024 || opts.MixedPort > 65535 {
		return "", fmt.Errorf("监听端口 %d 超出 1024–65535", opts.MixedPort)
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}

	names := uniqueNames(nodes)
	var lines []string
	lines = append(lines,
		"# 由 IPCheck 生成 · "+opts.Now.Format("2006-01-02 15:04")+" · 模板："+template.Label(),
	)
	if opts.Placeholder {
		lines = append(lines, "# 凭据：占位符（导入后请填入自己的密码/uuid，本文件不含真实凭据）")
	} else {
		lines = append(lines, "# 凭据：真实凭据 · 请勿外发该文件")
	}

	if template != TemplateProxies {
		lines = append(lines,
			"mixed-port: "+strconv.Itoa(opts.MixedPort),
			"allow-lan: false",
			"bind-address: 127.0.0.1",
			"mode: rule",
			"log-level: warning",
			"ipv6: false",
		)
	}

	lines = append(lines, "proxies:")
	for index, node := range nodes {
		entry, err := proxyLines(node, names[index], opts.Placeholder)
		if err != nil {
			return "", err
		}
		lines = append(lines, entry...)
	}

	switch template {
	case TemplateMinimal:
		lines = append(lines, groupLines(names, false)...)
		lines = append(lines, ruleLines(false)...)
	case TemplateFull:
		lines = append(lines, groupLines(names, true)...)
		lines = append(lines, dnsLines()...)
		lines = append(lines, ruleLines(true)...)
	}
	return strings.Join(lines, "\n") + "\n", nil
}

func proxyLines(node Node, name string, placeholder bool) ([]string, error) {
	if node.Runtime != nil {
		// 规范路径：与单节点体检共用同一个生成器，字段语义逐项一致。
		// 一致性守卫：摘要字段与规范配置描述的必须是同一个节点，
		// 否则是接线 bug，拒绝而不是静默输出一边。
		if node.Runtime.Protocol != nodeconfig.Protocol(node.Protocol) ||
			!strings.EqualFold(node.Runtime.Server.Host, node.Host) ||
			node.Runtime.Server.Port != node.Port {
			return nil, fmt.Errorf("节点「%s」的摘要字段与规范配置不一致", name)
		}
		return kernel.ProxyEntry(node.Runtime, name, placeholder)
	}
	lines := []string{
		"  - name: " + yamlScalar(name),
		"    type: " + node.Protocol,
		"    server: " + yamlScalar(node.Host),
		"    port: " + strconv.Itoa(node.Port),
	}
	switch node.Protocol {
	case "ss":
		cipher, password, ok := strings.Cut(node.Credential, ":")
		if !ok || cipher == "" || password == "" {
			return nil, fmt.Errorf("节点「%s」的 ss 凭据格式不是 cipher:password", name)
		}
		if placeholder {
			password = PlaceholderPassword
		}
		lines = append(lines,
			"    cipher: "+yamlScalar(cipher),
			"    password: "+yamlScalar(password),
		)
	case "trojan", "hysteria2":
		password := node.Credential
		if password == "" {
			return nil, fmt.Errorf("节点「%s」缺少密码", name)
		}
		if placeholder {
			password = PlaceholderPassword
		}
		lines = append(lines, "    password: "+yamlScalar(password))
		if node.Protocol == "hysteria2" && node.TLS {
			lines = append(lines, "    sni: "+yamlScalar(node.Host))
		}
	case "vmess":
		uuid := node.Credential
		if uuid == "" {
			return nil, fmt.Errorf("节点「%s」缺少 uuid", name)
		}
		if placeholder {
			uuid = PlaceholderUUID
		}
		lines = append(lines,
			"    uuid: "+yamlScalar(uuid),
			"    alterId: 0",
			"    cipher: auto",
		)
	default:
		return nil, fmt.Errorf("节点「%s」的协议 %s 暂不支持导出", name, node.Protocol)
	}
	if node.TLS && node.Protocol != "hysteria2" {
		lines = append(lines, "    tls: true")
	}
	return lines, nil
}

func groupLines(names []string, full bool) []string {
	quoted := make([]string, 0, len(names)+1)
	for _, name := range names {
		quoted = append(quoted, yamlScalar(name))
	}
	lines := []string{
		"proxy-groups:",
		"  - name: IPCheck",
		"    type: select",
		"    proxies:",
	}
	for _, name := range quoted {
		lines = append(lines, "      - "+name)
	}
	if full {
		lines = append(lines,
			"  - name: IPCheck-Auto",
			"    type: fallback",
			"    url: http://www.gstatic.com/generate_204",
			"    interval: 300",
			"    proxies:",
		)
		for _, name := range quoted {
			lines = append(lines, "      - "+name)
		}
	}
	lines = append(lines, "  - name: 直连", "    type: select", "    proxies:", "      - DIRECT")
	return lines
}

func ruleLines(full bool) []string {
	rules := []string{
		"rules:",
		"  - DOMAIN-SUFFIX,openai.com,IPCheck",
		"  - DOMAIN-SUFFIX,anthropic.com,IPCheck",
		"  - DOMAIN-SUFFIX,googleapis.com,IPCheck",
		"  - DOMAIN-SUFFIX,netflix.com,IPCheck",
		"  - DOMAIN-SUFFIX,youtube.com,IPCheck",
	}
	target := "IPCheck"
	if full {
		target = "IPCheck-Auto"
	}
	rules = append(rules, "  - MATCH,"+target)
	return rules
}

func dnsLines() []string {
	return []string{
		"dns:",
		"  enable: true",
		"  ipv6: false",
		"  enhanced-mode: fake-ip",
		"  nameserver:",
		"    - 223.5.5.5",
		"    - 119.29.29.29",
	}
}

// uniqueNames 保证「最终名称」全局唯一（重名或重名构造都会让 mihomo 直接拒绝配置）。
//
// 旧实现只按 base 计数，于是 ["香港","香港","香港 #2"] 会在第 2、3 个节点上
// 各生成一个「香港 #2」——计数与真实占用是两件事。这里改成对**最终名**做集合判重：
// 撞车时识别原名末尾的 " #N" 续号（没有则从 #2 开始），逐个候选检查 used，
// 直到拿到一个真正空闲的名字，再把它记入 used。顺序即输出顺序，结果稳定可复现。
func uniqueNames(nodes []Node) []string {
	used := make(map[string]bool, len(nodes))
	names := make([]string, 0, len(nodes))
	for index, node := range nodes {
		base := strings.TrimSpace(node.Name)
		if base == "" {
			base = "节点 " + strconv.Itoa(index+1)
		}
		name := base
		if used[name] {
			stem, number := numberedStem(base)
			for candidate := number + 1; ; candidate++ {
				next := stem + " #" + strconv.Itoa(candidate)
				if !used[next] {
					name = next
					break
				}
			}
		}
		used[name] = true
		names = append(names, name)
	}
	return names
}

// numberedStem 拆出「基名 + 已有编号」，用于续号而不是重新从 2 数。
//
//	"香港"     -> ("香港", 1)   —— 下一次尝试 "香港 #2"
//	"香港 #2"  -> ("香港", 2)   —— 下一次尝试 "香港 #3"
//	"#2"       -> ("#2", 1)     —— 拆不出基名时整体当基名，避免生成空名字
func numberedStem(name string) (string, int) {
	trimmed := strings.TrimRight(name, " ")
	hash := strings.LastIndex(trimmed, "#")
	if hash <= 0 || hash == len(trimmed)-1 {
		return name, 1
	}
	digits := trimmed[hash+1:]
	for _, r := range digits {
		if r < '0' || r > '9' {
			return name, 1
		}
	}
	number, err := strconv.Atoi(digits)
	if err != nil || number < 1 {
		return name, 1
	}
	stem := strings.TrimSpace(trimmed[:hash])
	if stem == "" {
		return name, 1
	}
	return stem, number
}

// yamlScalar 输出安全的 YAML 标量：只有**确定**能被 YAML 读回成同一个字符串时
// 才裸写，其余一律用双引号。
//
// 历史缺陷（独立验收发现）：旧白名单把 `@` 当安全字符，于是节点名「@香港」被裸写成
// `- name: @香港`——`@` 与反引号（U+0060）是 YAML 的保留指示符，不能作为 plain 标量首字符，
// 真实解析器直接报 `found character that cannot start any token`。同类风险还有
// `#`（注释）、`:`（键分隔）、`*`/`&`/`!`（别名/锚点/tag）、`{`/`[`/`,`（流式集合）、
// 首字符 `-`/`?`、首尾空白，以及 true/null/123 这类会被解析成非字符串的裸写值。
//
// 因此判定改成保守白名单：首字符必须是字母或 `_` `/`，其余只能是字母、数字、
// 空格、`_ - . /`，且不能是布尔/null 词汇。白名单之外全部走 strconv.Quote——
// 它产生的 `\n`、`\t`、`\xNN`、`\uNNNN`、`\\`、`\"` 都在 YAML 双引号语法内，
// 所以引号形式对任意字节都成立（非法 UTF-8 除外，见下）。
func yamlScalar(value string) string {
	if value == "" {
		return `""`
	}
	if plainScalarSafe(value) {
		return value
	}
	return strconv.Quote(value)
}

// plainScalarSafe 判断一个值能否不加引号直接写在 YAML 里。
//
// 保守到「宁可多加引号」：多加引号只是不好看，漏加引号会让整份配置解析失败。
func plainScalarSafe(value string) bool {
	// 非法 UTF-8 无法原样进入 YAML 流（YAML 要求 UTF-8），只能加引号让 strconv.Quote
	// 把坏字节转义掉；此时名称不再是原字节，属于已记录的边界。
	if !utf8.ValidString(value) {
		return false
	}
	// 首尾空白在 plain 标量里会被折叠掉，必须靠引号保住原值。
	if strings.TrimSpace(value) != value {
		return false
	}
	runes := []rune(value)
	switch first := runes[0]; {
	case unicode.IsLetter(first), first == '_', first == '/':
	default:
		// 数字/`.`/`-`/`~`/`@`/`#`/`*`/`&`/`!`/`?`/`%`/`` ` ``/`{`/`[`/`"`/`'` 开头一律加引号：
		// 这些要么是保留指示符，要么会被解析成数字/日期/null。
		return false
	}
	for _, r := range runes {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r):
		case r == ' ', r == '_', r == '-', r == '.', r == '/':
		default:
			return false
		}
	}
	// 这些词裸写会被 YAML 解析成 bool / null / 特殊浮点，而不是字符串。
	switch strings.ToLower(value) {
	case "true", "false", "yes", "no", "on", "off", "y", "n",
		"null", "nan", "inf":
		return false
	}
	return true
}

// parseNameValue 按 YAML 标量语义取出 `- name: xxx` 的名称。
//
// 只做判重需要的那部分语义，但必须做对，否则会把注释当成名称的一部分：
//   - 双引号：扫描到闭合引号（跳过反斜杠转义），用 strconv.Unquote 还原；引号后只允许空白或注释；
//   - 单引号：扫描到闭合引号（连续两个单引号表示一个单引号），同样只允许空白或注释；
//   - 其余是 plain 标量：在「空白 + #」处截断（# 前面没有空白则属于名称本身），去掉尾空白；
//     值以 # 开头表示整段只是注释，名称为空（由调用方按「缺少名称」拒绝）。
func parseNameValue(line string) (string, error) {
	raw := strings.TrimSpace(strings.TrimPrefix(line, "- name:"))
	if raw == "" {
		return "", nil
	}
	switch raw[0] {
	case '"':
		end := closingDoubleQuote(raw)
		if end < 0 {
			return "", errors.New("双引号没有闭合")
		}
		value, err := strconv.Unquote(raw[:end+1])
		if err != nil {
			return "", err
		}
		if err := ensureOnlyComment(raw[end+1:]); err != nil {
			return "", err
		}
		return value, nil
	case '\'':
		end := closingSingleQuote(raw)
		if end < 0 {
			return "", errors.New("单引号没有闭合")
		}
		if err := ensureOnlyComment(raw[end+1:]); err != nil {
			return "", err
		}
		return strings.ReplaceAll(raw[1:end], "''", "'"), nil
	default:
		return trimPlainComment(raw), nil
	}
}

// closingDoubleQuote 返回双引号标量的闭合位置；跳过 \" 之类的转义。
func closingDoubleQuote(raw string) int {
	for index := 1; index < len(raw); index++ {
		switch raw[index] {
		case '\\':
			index++ // 跳过被转义的字符
		case '"':
			return index
		}
	}
	return -1
}

// closingSingleQuote 返回单引号标量的闭合位置；连续两个单引号是单引号自身的转义。
func closingSingleQuote(raw string) int {
	for index := 1; index < len(raw); index++ {
		if raw[index] != '\'' {
			continue
		}
		if index+1 < len(raw) && raw[index+1] == '\'' {
			index++
			continue
		}
		return index
	}
	return -1
}

// ensureOnlyComment 校验引号闭合之后只剩空白或注释。
func ensureOnlyComment(rest string) error {
	trimmed := strings.TrimSpace(rest)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return nil
	}
	return fmt.Errorf("名称后面有多余内容 %q", trimmed)
}

// trimPlainComment 按 YAML 规则截掉 plain 标量后面的注释：只有「空白 + #」才开始注释。
func trimPlainComment(raw string) string {
	if strings.HasPrefix(raw, "#") {
		return ""
	}
	for index := 1; index < len(raw); index++ {
		if raw[index] == '#' && (raw[index-1] == ' ' || raw[index-1] == '\t') {
			return strings.TrimRight(raw[:index], " \t")
		}
	}
	return raw
}

// validateYAMLSyntax 用真实 YAML 解析器确认正文可被解析。
//
// 这是「导出结果必须合法」的兜底门：手写扫描看不出 `- name: @香港` 这种问题，
// 真实扫描器可以。错误信息只带行列号，不带正文，避免真实凭据经错误详情泄漏。
func validateYAMLSyntax(content string) error {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		return fmt.Errorf("YAML 语法无效：%w", err)
	}
	return nil
}

// Validate 做真实 YAML 语法校验与结构校验；通过才算「校验通过」并允许写导出记录。
func Validate(content string, template Template) error {
	if strings.TrimSpace(content) == "" {
		return errors.New("配置内容为空")
	}
	if err := validateYAMLSyntax(content); err != nil {
		return err
	}
	lines := strings.Split(content, "\n")
	var (
		inProxies bool
		entries   int
		current   map[string]bool
		hasRules  bool
		hasMixed  bool
		// namesSeen 记录每个最终名称第一次出现的节点序号：重复名称会被 mihomo 拒绝加载。
		namesSeen = map[string]int{}
	)
	flush := func() error {
		if current == nil {
			return nil
		}
		for _, required := range []string{"name", "type", "server", "port"} {
			if !current[required] {
				return fmt.Errorf("第 %d 个节点缺少 %s 字段", entries, required)
			}
		}
		current = nil
		return nil
	}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case line == "proxies:":
			// 只认顶格的 proxies 段：proxy-groups 里同名的 "proxies:" 不能重开段。
			inProxies = true
			continue
		case inProxies && strings.HasPrefix(trimmed, "- name:"):
			if err := flush(); err != nil {
				return err
			}
			entries++
			name, err := parseNameValue(trimmed)
			if err != nil {
				return fmt.Errorf("第 %d 个节点的名称无法解析: %w", entries, err)
			}
			if name == "" {
				return fmt.Errorf("第 %d 个节点缺少名称", entries)
			}
			if previous, ok := namesSeen[name]; ok {
				return fmt.Errorf("第 %d 个节点与第 %d 个节点名称重复：「%s」", previous, entries, name)
			}
			namesSeen[name] = entries
			current = map[string]bool{
				"name":   true,
				"type":   strings.Contains(trimmed, "type:"),
				"server": false,
				"port":   false,
			}
			// 类型也可能写在后续缩进行，交给下面统一扫描。
			continue
		case inProxies && (line == "proxy-groups:" || line == "rules:"):
			// 先结束 proxies 段，再处理键值：否则 "proxy-groups:" 会被当成节点字段。
			inProxies = false
		case inProxies && current != nil && strings.Contains(trimmed, ":"):
			key, _, _ := strings.Cut(trimmed, ":")
			// 只有缩进 4 空格的键属于当前节点；组内 "- name:" 由上面的分支处理。
			if !strings.HasPrefix(trimmed, "- ") {
				current[strings.TrimSpace(key)] = true
			}
			continue
		}
		if line == "rules:" {
			hasRules = true
		}
		if strings.HasPrefix(trimmed, "mixed-port:") {
			hasMixed = true
		}
	}
	if err := flush(); err != nil {
		return err
	}
	if entries == 0 {
		return errors.New("proxies 段没有任何节点")
	}
	// 「仅代理节点」模板不要求 mixed-port / rules；其余模板必须有。
	if template != TemplateProxies {
		if !hasRules {
			return errors.New("缺少 rules 段")
		}
		if !hasMixed {
			return errors.New("缺少 mixed-port")
		}
	}
	return nil
}

// FileName 生成导出文件名：ipcheck-YYYYMMDD-HHmm.yaml。
func FileName(now time.Time) string {
	return "ipcheck-" + now.Format("20060102-1504") + ".yaml"
}

// WriteFile 把配置写到 dir/name，访问控制限于当前用户（目录：仅当前用户；文件：仅当前用户）。
// 先写临时文件再 rename，避免半写文件被客户端读到。
//
// 权限策略由平台实现决定：
//   - POSIX（macOS/Linux）：chmod 0700（目录）/ 0600（文件），Stat 核验 mode bits；
//   - Windows：通过 NTFS ACL 设置「仅当前用户」私有 DACL，读回 ACL 核验，
//     os.Chmod/Mode().Perm() 在 Windows 上不能反映 NTFS ACL，故不用来判断。
//
// os.MkdirAll 对已存在的目录是 no-op，因此这里在创建后明确收紧访问控制，
// 核验不过直接报错而不是带着过宽权限继续写。
func WriteFile(dir, name, content string) (finalPath string, err error) {
	return writeFileWithPublisher(dir, name, content, nil)
}

// hasParentDirComponent 检查路径中是否包含 .. 组件（作为完整路径组件，不是子字符串）。
// 这避免误判普通文件名如 "v1..2"。
func hasParentDirComponent(path string) bool {
	// 拆分路径为组件
	parts := strings.Split(filepath.ToSlash(path), "/")
	for _, part := range parts {
		if part == ".." {
			return true
		}
	}
	return false
}

// writeFileWithPublisher 是 WriteFile 的通用实现，允许注入自定义发布函数（用于测试）。
// publisher(tempPath, finalPath, expectedID) 负责原子发布；若目标已存在应失败。
// expectedID: 期望的文件身份标识，publisher 应在 rename/move 前验证，防止发布替换对象。
func writeFileWithPublisher(dir, name, content string, publisher func(tempPath, finalPath string, expectedID FileIdentity) error) (finalPath string, err error) {
	// 安全检查：拒绝包含 .. 组件的路径（以组件为单位，不是子字符串）。
	// 防止攻击者通过 symlink/.. 路径遍历绕过符号链接检查。
	// 必须在 filepath.Abs 之前检查，因为 Abs 会清理 ..。
	if hasParentDirComponent(dir) {
		return "", fmt.Errorf("路径不能包含 .. 组件（安全限制，防止符号链接绕过）: %s", dir)
	}

	// 规范化路径：统一处理绝对路径和系统别名（Darwin: /var, /tmp, /etc）。
	// 后续所有操作都使用规范化路径，确保检查和操作的路径一致。
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("转换为绝对路径失败: %w", err)
	}
	normalizedDir, err := normalizeSystemAlias(absDir)
	if err != nil {
		return "", fmt.Errorf("规范化路径失败: %w", err)
	}

	// 创建目录前先检查已存在的祖先路径（fail early，避免在恶意符号链接内创建子目录）。
	if err := checkNoReparsePoints(normalizedDir); err != nil {
		return "", err
	}

	// 使用规范化路径创建目录。
	if err := os.MkdirAll(normalizedDir, 0o700); err != nil {
		return "", fmt.Errorf("创建导出目录失败: %w", err)
	}

	// 创建后再次检查完整路径，确保新创建的组件也不包含符号链接（防御性深度）。
	if err := checkNoReparsePoints(normalizedDir); err != nil {
		return "", err
	}

	linkInfo, err := os.Lstat(normalizedDir)
	if err != nil {
		return "", fmt.Errorf("核验导出目录失败: %w", err)
	}
	if linkInfo.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("导出目录不能是符号链接: %s", normalizedDir)
	}
	// Windows: 拒绝 junction（os.ModeIrregular）。
	if linkInfo.Mode()&os.ModeIrregular != 0 {
		return "", fmt.Errorf("导出目录不能是 junction 或重解析点: %s", normalizedDir)
	}
	// 条件性收紧目录访问控制：仅在权限宽松时设置。
	// 如果目录包含权限不安全的既有文件，报错而不是批量修改它们的 ACL。
	if err := secureDirIfNeeded(normalizedDir); err != nil {
		return "", err
	}
	// 核验目录访问控制确实已经收紧。
	if err := checkDirSecure(normalizedDir); err != nil {
		return "", err
	}
	if strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") {
		return "", fmt.Errorf("非法文件名 %q", name)
	}

	// 生成唯一文件名：原名称（精确到分钟）+ 16 字符随机后缀。
	uniqueName, err := makeUniqueFileName(name)
	if err != nil {
		return "", err
	}
	finalPath = filepath.Join(normalizedDir, uniqueName)

	// 创建临时文件（使用规范化路径）。
	// Windows: 使用 CreateFile 显式请求 WRITE_DAC 权限以通过句柄设置 ACL。
	// POSIX: 使用 os.CreateTemp，返回的句柄可直接通过 fchmod 设置权限。
	temp, err := createSecureTempFile(normalizedDir)
	if err != nil {
		return "", fmt.Errorf("创建临时导出文件失败: %w", err)
	}
	tempPath := temp.Name()

	// 保存文件身份信息（从句柄获取，用于失败清理时验证）。
	fileIDBefore, err := getFileIdentityByHandle(temp)
	if err != nil {
		_ = temp.Close()
		return "", fmt.Errorf("读取临时文件身份失败: %w", err)
	}

	// 确保所有失败路径都清理临时文件。
	// 清理前验证文件身份，避免删除被替换的其他对象（残余风险：验证与删除之间的窗口）。
	cleanupDone := false
	defer func() {
		if !cleanupDone {
			_ = temp.Close()
			// 验证文件身份后才删除，避免删除替换对象
			currentID, idErr := getFileIdentity(tempPath)
			if idErr != nil {
				// getFileIdentity 失败
				if os.IsNotExist(idErr) {
					// 文件不存在，视为已清理，不报错
				} else {
					// 其他错误（EACCES, EIO 等），应该报告
					if err != nil {
						err = fmt.Errorf("%w（且清理时验证文件身份失败: %v）", err, idErr)
					} else {
						err = fmt.Errorf("清理时验证文件身份失败: %w", idErr)
					}
				}
			} else {
				// getFileIdentity 成功，检查身份
				if currentID == fileIDBefore {
					// 身份一致，安全删除
					// 使用测试钩子（如果设置）或实际的os.Remove
					var removeErr error
					if testRemoveHook != nil {
						removeErr = testRemoveHook(tempPath)
					} else {
						removeErr = os.Remove(tempPath)
					}
					if removeErr != nil && !os.IsNotExist(removeErr) {
						if err != nil {
							err = fmt.Errorf("%w（清理临时文件失败: %v）", err, removeErr)
						} else {
							err = fmt.Errorf("清理临时文件失败: %v", removeErr)
						}
					}
				} else {
					// 身份不同，不删除，避免误删替换对象
					if err != nil {
						err = fmt.Errorf("%w（临时文件已被替换，拒绝清理以保护其他对象）", err)
					} else {
						err = fmt.Errorf("临时文件已被替换，拒绝清理以保护其他对象")
					}
				}
			}
		}
	}()

	// 安全关键：通过句柄设置访问控制，避免关闭/重开窗口。
	// Unix/POSIX: 使用 fchmod 设置权限。
	// Windows: 使用 SetSecurityInfo 设置 ACL（所有者有权限，不需要显式 WRITE_DAC）。
	if err := secureFileByHandle(temp); err != nil {
		return "", fmt.Errorf("设置文件访问控制失败: %w", err)
	}

	// 通过句柄核验访问控制，失败则不写入敏感内容（防御性深度）。
	if err := checkFileSecureByHandle(temp); err != nil {
		return "", fmt.Errorf("临时文件访问控制核验失败: %w", err)
	}

	// 测试钩子：在写入前触发（用于故障注入测试）
	if testBeforeWriteHook != nil {
		if err := testBeforeWriteHook(); err != nil {
			// 模拟写入失败，尝试截断
			_ = temp.Truncate(0)
			_ = temp.Sync()
			return "", fmt.Errorf("写入导出文件失败: %w", err)
		}
	}

	// 写入内容（文件已受保护，使用创建时的同一句柄）。
	if _, err := temp.WriteString(content); err != nil {
		// 写入失败，尝试通过句柄截断已写入的内容
		_ = temp.Truncate(0)
		_ = temp.Sync()
		return "", fmt.Errorf("写入导出文件失败: %w", err)
	}

	// 测试钩子：在同步前触发（用于故障注入测试）
	if testBeforeSyncHook != nil {
		if err := testBeforeSyncHook(); err != nil {
			// 模拟同步失败，尝试截断
			_ = temp.Truncate(0)
			return "", fmt.Errorf("同步导出文件失败: %w", err)
		}
	}

	// 同步到磁盘
	if err := temp.Sync(); err != nil {
		// Sync 失败，尝试截断（但可能无效）
		_ = temp.Truncate(0)
		return "", fmt.Errorf("同步导出文件失败: %w", err)
	}

	// 发布和关闭文件
	if publisher == nil {
		// 生产代码：使用平台特定的 publishAndCloseFile
		// - Windows: 通过句柄 rename（SetFileInformationByHandle），真正的 fd 绑定，无 TOCTOU 窗口
		// - POSIX: Close + 路径 rename（带 Lstat 验证），仍有微秒级 TOCTOU 窗口
		if err := publishAndCloseFile(temp, tempPath, finalPath, fileIDBefore); err != nil {
			return "", fmt.Errorf("发布文件失败: %w", err)
		}
	} else {
		// 测试代码：使用传入的 publisher（兼容现有测试注入）
		// 测试钩子：在关闭前触发（用于故障注入测试）
		if testBeforeCloseHook != nil {
			if err := testBeforeCloseHook(); err != nil {
				return "", fmt.Errorf("关闭导出文件失败: %w", err)
			}
		}
		if err := temp.Close(); err != nil {
			return "", fmt.Errorf("关闭导出文件失败: %w", err)
		}
		if err := publisher(tempPath, finalPath, fileIDBefore); err != nil {
			return "", fmt.Errorf("原子发布失败: %w", err)
		}
	}

	// 发布成功：立即禁用延迟清理（tempPath 已不存在或已移动）。
	cleanupDone = true

	// 转换返回路径为别名形式（兼容 API 响应和桌面 IPC revealPath）。
	// 内部使用规范化路径确保安全，但返回时转换回用户输入的别名形式。
	finalPath = denormalizeSystemAlias(finalPath, absDir)

	return finalPath, nil
}

// makeUniqueFileName 在原名称基础上添加 16 字符随机后缀，确保唯一性。
// 使用 8 字节随机数（16 字符十六进制），碰撞概率约 1/2^64（实际不可能）。
// 输入: "ipcheck-export-2026-12-02-0251.yaml"
// 输出: "ipcheck-export-2026-12-02-0251-a3f9d2e4b1c8f7a9.yaml"
func makeUniqueFileName(baseName string) (string, error) {
	ext := filepath.Ext(baseName)
	nameWithoutExt := strings.TrimSuffix(baseName, ext)

	var randomBytes [8]byte
	if _, err := rand.Read(randomBytes[:]); err != nil {
		return "", fmt.Errorf("生成随机文件名失败: %w", err)
	}
	suffix := hex.EncodeToString(randomBytes[:])

	return nameWithoutExt + "-" + suffix + ext, nil
}

// checkNoReparsePoints 检查路径中所有组件，拒绝符号链接或重解析点。
// 在 Windows 上检测 junction（ModeIrregular），在所有平台检测符号链接（ModeSymlink）。
// 在 Darwin (macOS) 上，系统根级别名（/var、/tmp、/etc）被规范化到其物理路径后再检查。
func checkNoReparsePoints(path string) error {
	// 转换为绝对路径（统一处理）。
	absPath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("转换为绝对路径失败: %w", err)
	}

	// 规范化系统别名（仅 Darwin；其他平台返回原路径）。
	// 这允许在 macOS 系统临时目录（/var/folders/...）中安全写入，
	// 因为 /var 是指向 /private/var 的受信系统符号链接。
	normalizedPath, err := normalizeSystemAlias(absPath)
	if err != nil {
		return fmt.Errorf("规范化系统路径失败: %w", err)
	}

	// 从目标路径向上检查，直到根目录或卷标。
	current := normalizedPath
	for {
		parent := filepath.Dir(current)
		// 已到根目录或卷标（parent == current，如 "D:\" 或 "/"），停止。
		if parent == current {
			break
		}

		info, err := os.Lstat(current)
		if err != nil {
			if os.IsNotExist(err) {
				// 组件不存在，继续检查父级。
				current = parent
				continue
			}
			return fmt.Errorf("检查路径组件 %s 失败: %w", current, err)
		}

		// 检查符号链接。
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("路径 %s 包含符号链接: %s", normalizedPath, current)
		}

		// 检查 junction 或其他重解析点（Windows）。
		// 注意：不检查根目录本身，因为驱动器卷标可能有 ModeIrregular。
		if info.Mode()&os.ModeIrregular != 0 {
			return fmt.Errorf("路径 %s 包含 junction 或重解析点: %s", normalizedPath, current)
		}

		// 移动到父目录。
		current = parent
	}

	return nil
}

// CredentialMode 返回凭据口径的枚举值（记录与界面共用）。
func CredentialMode(placeholder bool) string {
	if placeholder {
		return "placeholder"
	}
	return "real"
}
