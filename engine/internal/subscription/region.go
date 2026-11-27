package subscription

import (
	"strings"
)

// RegionFromName 从节点名推导地区代码（Word 表14「按地区」范围的唯一数据来源）。
//
// 订阅链接只给节点名，没有结构化地区字段，所以只能从名字里读两处**明确**信息：
//  1. 旗帜 emoji（🇭🇰 → HK）：两个 regional indicator 字符就是两位国家代码，
//     这是节点命名里最常见的写法，也是歧义最小的；
//  2. 名字里的地区词或地区代码（香港 / Hong Kong / HK-01 / Tokyo / JP）。
//
// 推不出来就返回空串：空地区不会被任何「按地区」范围选中，也不冒充某个地区。
// 宁可让用户改用「全部节点 / 手动选择」，也不猜一个地区把范围悄悄改掉。
func RegionFromName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ""
	}
	if code := flagRegion(trimmed); code != "" {
		return code
	}
	upper := strings.ToUpper(trimmed)
	tokens := asciiTokens(upper)
	for _, entry := range regionAliases {
		for _, alias := range entry.Aliases {
			if isASCII(alias) {
				if matchASCIIToken(tokens, alias) {
					return entry.Code
				}
				continue
			}
			if strings.Contains(upper, alias) {
				return entry.Code
			}
		}
	}
	return ""
}

// regionEntry 是一个地区代码与它的名字别名。
type regionEntry struct {
	Code    string
	Aliases []string
}

// regionAliases 只收录常见地区；顺序影响歧义（先匹配到的算数），
// 长别名/短语放在代码前面，避免 "US" 抢走 "USA" 这类误判。
var regionAliases = []regionEntry{
	{"HK", []string{"HONG KONG", "HONGKONG", "香港", "深港", "HK"}},
	{"TW", []string{"TAIWAN", "台湾", "台灣", "台北", "TW"}},
	{"JP", []string{"JAPAN", "日本", "东京", "東京", "大阪", "TOKYO", "OSAKA", "JP"}},
	{"SG", []string{"SINGAPORE", "新加坡", "狮城", "獅城", "SG"}},
	{"US", []string{"UNITED STATES", "USA", "美国", "美國", "洛杉矶", "洛杉磯", "圣何塞", "聖何塞", "西雅图", "US"}},
	{"KR", []string{"KOREA", "韩国", "韓國", "首尔", "首爾", "KR"}},
	{"GB", []string{"UNITED KINGDOM", "英国", "英國", "伦敦", "倫敦", "UK", "GB"}},
	{"DE", []string{"GERMANY", "德国", "德國", "法兰克福", "法蘭克福", "DE"}},
	{"FR", []string{"FRANCE", "法国", "法國", "巴黎", "FR"}},
	{"NL", []string{"NETHERLANDS", "荷兰", "荷蘭", "阿姆斯特丹", "NL"}},
	{"CA", []string{"CANADA", "加拿大", "CA"}},
	{"AU", []string{"AUSTRALIA", "澳大利亚", "澳洲", "悉尼", "AU"}},
	{"IN", []string{"INDIA", "印度", "孟买", "孟買", "IN"}},
	{"RU", []string{"RUSSIA", "俄罗斯", "俄羅斯", "莫斯科", "RU"}},
	{"TR", []string{"TURKEY", "土耳其", "伊斯坦布尔", "TR"}},
	{"BR", []string{"BRAZIL", "巴西", "圣保罗", "BR"}},
	{"VN", []string{"VIETNAM", "越南", "VN"}},
	{"TH", []string{"THAILAND", "泰国", "泰國", "TH"}},
	{"MY", []string{"MALAYSIA", "马来西亚", "馬來西亞", "吉隆坡", "MY"}},
	{"PH", []string{"PHILIPPINES", "菲律宾", "菲律賓", "马尼拉", "PH"}},
	{"ID", []string{"INDONESIA", "印尼", "印度尼西亚", "雅加达", "ID"}},
	{"AE", []string{"UNITED ARAB EMIRATES", "阿联酋", "迪拜", "AE"}},
	{"CH", []string{"SWITZERLAND", "瑞士", "CH"}},
	{"SE", []string{"SWEDEN", "瑞典", "SE"}},
	{"ES", []string{"SPAIN", "西班牙", "ES"}},
	{"IT", []string{"ITALY", "意大利", "IT"}},
	{"PL", []string{"POLAND", "波兰", "波蘭", "PL"}},
	{"UA", []string{"UKRAINE", "乌克兰", "烏克蘭", "UA"}},
	{"AR", []string{"ARGENTINA", "阿根廷", "AR"}},
	{"ZA", []string{"SOUTH AFRICA", "南非", "ZA"}},
	{"MX", []string{"MEXICO", "墨西哥", "MX"}},
	{"CN", []string{"CHINA", "中国", "中國", "大陆", "大陸", "CN"}},
}

// flagRegion 读两个连续的 regional indicator 字符并换算成两位字母代码。
// 旗帜就是「国家代码的两个字母」拼成的 emoji，这里只是把它还原回去。
func flagRegion(name string) string {
	var letters []rune
	for _, r := range name {
		if r >= 0x1F1E6 && r <= 0x1F1FF {
			letters = append(letters, 'A'+rune(r-0x1F1E6))
			if len(letters) == 2 {
				return string(letters)
			}
			continue
		}
		if len(letters) > 0 {
			// 两个 indicator 中间被别的字符打断，不算旗帜。
			letters = nil
		}
	}
	return ""
}

// asciiTokens 把名字切成大写字母数字片段（按非字母数字分隔）。
// 用 token 匹配而不是子串匹配，是为了避免 "RUSSIA" 里命中 "US" 这种误判。
func asciiTokens(upper string) []string {
	tokens := make([]string, 0, 8)
	var builder strings.Builder
	flush := func() {
		if builder.Len() == 0 {
			return
		}
		tokens = append(tokens, builder.String())
		builder.Reset()
	}
	for _, r := range upper {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			builder.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	return tokens
}

// matchASCIIToken 匹配「完整 token」或「代码 + 纯数字编号」（HK01 / JP2）。
func matchASCIIToken(tokens []string, alias string) bool {
	for _, token := range tokens {
		if token == alias {
			return true
		}
		if !strings.HasPrefix(token, alias) || len(token) == len(alias) {
			continue
		}
		rest := token[len(alias):]
		digits := true
		for _, r := range rest {
			if r < '0' || r > '9' {
				digits = false
				break
			}
		}
		if digits {
			return true
		}
	}
	return false
}

// isASCII 判断别名是否只含 ASCII 字母（决定用 token 匹配还是子串匹配）。
func isASCII(value string) bool {
	for _, r := range value {
		if r > 127 {
			return false
		}
	}
	return true
}
