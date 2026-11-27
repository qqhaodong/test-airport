package subscription

import "testing"

// 地区是「按地区」检查范围的唯一数据来源，必须从节点名里稳定推导：
// 旗帜 emoji、地区代码 + 编号、英文/中文地区词都要认；推不出来就留空。
func TestRegionFromName(t *testing.T) {
	cases := []struct {
		name string
		want string
	}{
		{"🇭🇰 香港-01", "HK"},
		{"🇯🇵 Tokyo 01", "JP"},
		{"HK-01", "HK"},
		{"hk01", "HK"},
		{"JP02 大阪", "JP"},
		{"Singapore-02", "SG"},
		{"USA-East", "US"},
		{"US West", "US"},
		{"London-UK", "GB"},
		{"RUSSIA-Moscow", "RU"},
		{"美国 洛杉矶", "US"},
		{"未知节点", ""},
		{"", ""},
		{"节点-01", ""},
	}
	for _, testCase := range cases {
		if got := RegionFromName(testCase.name); got != testCase.want {
			t.Fatalf("RegionFromName(%q) = %q，期望 %q", testCase.name, got, testCase.want)
		}
	}
}

// 地区必须从解析结果一路带出来：订阅只有节点名，没有结构化地区字段。
func TestParseURICarriesRegion(t *testing.T) {
	node, err := ParseURI("ss://YWVzLTI1Ni1nY206cGFzcw==@hk.example.com:8388#%F0%9F%87%AD%F0%9F%87%B0%20%E9%A6%99%E6%B8%AF-01")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if node.Region != "HK" {
		t.Fatalf("带旗帜的节点名应解析出 HK，实际 %q（name=%q）", node.Region, node.Name)
	}
	if node.Name == "" {
		t.Fatalf("节点名不应为空")
	}
}

// 空地区不能被当成某个地区：它不参与任何按地区筛选。
func TestRegionFromNameNeverGuesses(t *testing.T) {
	for _, name := range []string{"relay-01", "edge-node", "line-A"} {
		if got := RegionFromName(name); got != "" {
			t.Fatalf("无地区信息的名字不得猜出地区：%q -> %q", name, got)
		}
	}
}
