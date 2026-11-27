package purity

import "testing"

// 全部实测未命中：六维已测量、0 扣分、总分 100、评级极净、Limited=false。
func allMeasuredMiss() Input {
	return Input{
		IP:            "203.0.113.9",
		DatacenterASN: Measurement{Status: StatusMiss, Detail: "非机房 ASN"},
		ProxyVPN:      Measurement{Status: StatusMiss, Detail: "出口一致且无代理头泄漏"},
		DNSBL:         Measurement{Status: StatusMiss, Detail: "0 条命中"},
		TorExit:       Measurement{Status: StatusMiss, Detail: "未命中 Tor 名单"},
		Abuse:         Measurement{Status: StatusMiss, Detail: "0 条投诉"},
		RegCountry:    Measurement{Status: StatusMiss, Detail: "注册国一致"},
	}
}

func TestScoreStartsAt100WithNoDeduction(t *testing.T) {
	result := Score(allMeasuredMiss())
	if result.Score != 100 || result.FinalScore != 100 {
		t.Fatalf("100 起扣：全未命中应为 100，实际 score=%d final=%d", result.Score, result.FinalScore)
	}
	if !result.Available {
		t.Fatal("基础纯度实测干净应 Available=true")
	}
	if result.Limited {
		t.Fatal("六维全部已测量时不应再标有限口径")
	}
	if result.Rating != RatingLabelExtremeClean || result.RatingKey != RatingExtremeClean {
		t.Fatalf("100 分应评级极净: %s/%s", result.Rating, result.RatingKey)
	}
	if result.IPType != IPTypeResidential {
		t.Fatalf("ASN 实测非机房应为住宅 IP，实际 %s", result.IPType)
	}
}

// 六维扣分逐个钉值：机房 ASN −25、代理/VPN −30、DNSBL −8/条、Tor −20、
// 滥用 −15/条、注册国不一致 −10。
func TestScoreDeductionsPerDimension(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Input)
		want   int
	}{
		{"机房ASN单次扣25", func(in *Input) {
			in.DatacenterASN = Measurement{Status: StatusHit, Count: 1, Detail: "AS14061 数据中心"}
		}, 75},
		{"代理VPN单次扣30", func(in *Input) {
			in.ProxyVPN = Measurement{Status: StatusHit, Count: 1, Detail: "x-forwarded-for 泄漏"}
		}, 70},
		{"DNSBL一条扣8", func(in *Input) {
			in.DNSBL = Measurement{Status: StatusHit, Count: 1, Detail: "spamhaus"}
		}, 92},
		{"DNSBL三条扣24", func(in *Input) {
			in.DNSBL = Measurement{Status: StatusHit, Count: 3, Detail: "spamhaus+2"}
		}, 76},
		{"Tor单次扣20", func(in *Input) {
			in.TorExit = Measurement{Status: StatusHit, Count: 1, Detail: "命中 Tor 出口名单"}
		}, 80},
		{"滥用一条扣15", func(in *Input) {
			in.Abuse = Measurement{Status: StatusHit, Count: 1, Detail: "1 条投诉"}
		}, 85},
		{"滥用两条扣30", func(in *Input) {
			in.Abuse = Measurement{Status: StatusHit, Count: 2, Detail: "2 条投诉"}
		}, 70},
		{"注册国不一致扣10", func(in *Input) {
			in.RegCountry = Measurement{Status: StatusHit, Count: 1, Detail: "注册 US / 出口 NL"}
		}, 90},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			in := allMeasuredMiss()
			testCase.mutate(&in)
			result := Score(in)
			if result.Score != testCase.want {
				t.Fatalf("应为 %d，实际 %d（拆解 %+v）", testCase.want, result.Score, result.Breakdown)
			}
			if result.FinalScore != result.Score {
				t.Fatalf("最终得分必须与总分一致: %d vs %d", result.FinalScore, result.Score)
			}
			if len(result.Deductions) == 0 {
				t.Fatal("命中必须产生扣分说明")
			}
		})
	}
}

func TestScorePerItemCountingAccurate(t *testing.T) {
	in := allMeasuredMiss()
	in.DNSBL = Measurement{Status: StatusHit, Count: 3, Detail: "三个名单"}
	in.Abuse = Measurement{Status: StatusHit, Count: 2, Detail: "两条投诉"}
	result := Score(in)
	// 100 − 8×3 − 15×2 = 100 − 24 − 30 = 46
	if result.Score != 46 {
		t.Fatalf("逐条计数 100−24−30=46，实际 %d", result.Score)
	}
	var dnsbl, abuse *Item
	for i := range result.Breakdown {
		switch result.Breakdown[i].Key {
		case DimDNSBL:
			dnsbl = &result.Breakdown[i]
		case DimAbuse:
			abuse = &result.Breakdown[i]
		}
	}
	if dnsbl == nil || dnsbl.Count != 3 || dnsbl.UnitDeduct != 8 || dnsbl.Deducted != 24 {
		t.Fatalf("DNSBL 逐条拆解错误: %+v", dnsbl)
	}
	if abuse == nil || abuse.Count != 2 || abuse.UnitDeduct != 15 || abuse.Deducted != 30 {
		t.Fatalf("滥用投诉逐条拆解错误: %+v", abuse)
	}
}

// 100 起扣 + 0 下限：六维全命中（含大量逐条）扣到负也必须钳在 0。
func TestScoreFloorsAtZero(t *testing.T) {
	in := Input{
		IP:            "203.0.113.9",
		DatacenterASN: Measurement{Status: StatusHit, Count: 1},
		ProxyVPN:      Measurement{Status: StatusHit, Count: 1},
		DNSBL:         Measurement{Status: StatusHit, Count: 5},
		TorExit:       Measurement{Status: StatusHit, Count: 1},
		Abuse:         Measurement{Status: StatusHit, Count: 4},
		RegCountry:    Measurement{Status: StatusHit, Count: 1},
	}
	result := Score(in)
	// 25+30+8×5+20+15×4+10 = 185 → 下限 0
	if result.Score != 0 || result.FinalScore != 0 {
		t.Fatalf("扣穿后必须钳在 0，实际 %d/%d", result.Score, result.FinalScore)
	}
	if result.Rating != RatingLabelHighRisk {
		t.Fatalf("0 分应评级高风控，实际 %s", result.Rating)
	}
}

// 缺失数据进 unmeasured：不产生确定满分/扣除；未知与已测量可区分。
func TestUnmeasuredDimensionsProduceNoScoreNorDeduction(t *testing.T) {
	in := Input{
		IP:            "203.0.113.9",
		DatacenterASN: Unknown("数据源未配置"),
		ProxyVPN:      Measurement{Status: StatusMiss, Detail: "出口一致"},
		DNSBL:         Unknown("数据源未配置"),
		TorExit:       Unknown("名单未刷新"),
		Abuse:         Unknown("数据源未配置"),
		RegCountry:    Unknown("数据源未配置"),
	}
	result := Score(in)
	if result.Score != 100 {
		t.Fatalf("未测量维度不得扣分，应为 100，实际 %d", result.Score)
	}
	if !result.Limited {
		t.Fatal("存在未测量维度必须标记有限口径")
	}
	if len(result.Unmeasured) != 5 {
		t.Fatalf("未测量维度必须逐条列出，实际 %+v", result.Unmeasured)
	}
	for _, item := range result.Breakdown {
		if item.Measured && (item.Key == DimDNSBL || item.Key == DimTorExit || item.Key == DimDatacenterASN ||
			item.Key == DimAbuse || item.Key == DimRegCountry) {
			t.Fatalf("未测量维度不得记为已测量: %+v", item)
		}
		if !item.Measured && item.Deducted != 0 {
			t.Fatalf("未测量维度不得产生扣分: %+v", item)
		}
	}
	// 代理/VPN 已实测未命中 → 不在未测量清单里
	for _, label := range result.Unmeasured {
		if label == labelProxyVPN {
			t.Fatal("已测量的代理/VPN 维度不应留在未测量清单")
		}
	}
}

// 六维全部未测量：没有确定总分（Score=0 + Available=false + 无评级），
// 不产生确定满分/扣除。
func TestAllUnmeasuredHasNoDefiniteScore(t *testing.T) {
	result := Score(Input{IP: "203.0.113.9"})
	if result.Score != 0 || result.Available {
		t.Fatalf("全未测量不得给确定总分: %+v", result)
	}
	if result.RatingKey != RatingUnknown {
		t.Fatalf("全未测量不得给评级，实际 %s", result.Rating)
	}
	if len(result.Unmeasured) != 6 {
		t.Fatalf("六维都应列入未测量，实际 %+v", result.Unmeasured)
	}
	for _, item := range result.Breakdown {
		if item.Measured {
			t.Fatalf("全未测量时任何维度不得记为已测量: %+v", item)
		}
	}
}

// hit 却数不出条数（逐条维度）→ 按未测量处理：不虚扣、不冒充 0 条。
func TestPerItemHitWithoutCountIsUnmeasured(t *testing.T) {
	in := allMeasuredMiss()
	in.DNSBL = Measurement{Status: StatusHit, Detail: "命中但没给条数"}
	in.Abuse = Measurement{Status: StatusHit, Count: 0, Detail: "命中但条数为 0"}
	result := Score(in)
	if result.Score != 100 {
		t.Fatalf("无条数的 hit 不得扣分，应为 100，实际 %d", result.Score)
	}
	if len(result.Unmeasured) != 2 {
		t.Fatalf("两个违约维度都应进未测量: %+v", result.Unmeasured)
	}
}

// 评级分段：≥90 极净 / 70–89 干净 / 40–69 一般 / <40 高风控。
func TestRatingBands(t *testing.T) {
	cases := []struct {
		score      int
		wantLabel  string
		wantKey    string
	}{
		{100, RatingLabelExtremeClean, RatingExtremeClean},
		{90, RatingLabelExtremeClean, RatingExtremeClean},
		{89, RatingLabelClean, RatingClean},
		{70, RatingLabelClean, RatingClean},
		{69, RatingLabelFair, RatingFair},
		{40, RatingLabelFair, RatingFair},
		{39, RatingLabelHighRisk, RatingHighRisk},
		{0, RatingLabelHighRisk, RatingHighRisk},
	}
	for _, testCase := range cases {
		label, key := ratingFor(testCase.score)
		if label != testCase.wantLabel || key != testCase.wantKey {
			t.Fatalf("%d 分评级应为 %s/%s，实际 %s/%s", testCase.score, testCase.wantLabel, testCase.wantKey, label, key)
		}
	}
}

// IP 类型：本地·内网（不判住宅）优先；机房 ASN hit → 机房 IP；
// ASN miss → 住宅 IP；ASN 未测量 → 未知（不得冒充住宅）。
func TestIPTypeJudgement(t *testing.T) {
	local := Score(Input{IP: "192.168.1.10", DatacenterASN: Unknown("不判")})
	if local.IPType != IPTypeLocal || local.IPTypeLabel != IPTypeLabelLocal {
		t.Fatalf("私网出口应为本地·内网: %s/%s", local.IPType, local.IPTypeLabel)
	}

	datacenter := Score(Input{IP: "203.0.113.9", DatacenterASN: Measurement{Status: StatusHit, Count: 1}})
	if datacenter.IPType != IPTypeDatacenter || datacenter.IPTypeLabel != IPTypeLabelDatacenter {
		t.Fatalf("机房 ASN 命中应为机房 IP: %s/%s", datacenter.IPType, datacenter.IPTypeLabel)
	}

	unknown := Score(Input{IP: "203.0.113.9", DatacenterASN: Unknown("数据源未配置")})
	if unknown.IPType != IPTypeUnknown {
		t.Fatalf("ASN 未测量时不得冒充住宅/机房，实际 %s", unknown.IPType)
	}

	residential := Score(Input{IP: "203.0.113.9", DatacenterASN: Measurement{Status: StatusMiss}})
	if residential.IPType != IPTypeResidential {
		t.Fatalf("ASN 实测非机房应为住宅 IP，实际 %s", residential.IPType)
	}
}

// Tor 与代理/VPN 既有链路在新评分下保持原语义。
func TestTorAndProxySemanticsPreserved(t *testing.T) {
	okPlusHit := Score(Input{
		IP:       "203.0.113.9",
		ProxyVPN: Measurement{Status: StatusMiss},
		TorExit:  Measurement{Status: StatusHit, Count: 1, Detail: "出口 IP 命中 Tor 出口名单"},
	})
	if okPlusHit.Score != 80 {
		t.Fatalf("Tor 命中应 −20，实际 %d", okPlusHit.Score)
	}

	restrictedPlusHit := Score(Input{
		IP:       "203.0.113.9",
		ProxyVPN: Measurement{Status: StatusHit, Count: 1, Detail: "代理头泄漏"},
		TorExit:  Measurement{Status: StatusHit, Count: 1, Detail: "命中"},
	})
	if restrictedPlusHit.Score != 50 {
		t.Fatalf("restricted(−30)+Tor(−20) 应为 50，实际 %d", restrictedPlusHit.Score)
	}
	if restrictedPlusHit.Available {
		t.Fatal("受限（代理特征命中）不能算可用")
	}

	stale := Score(Input{
		IP:       "203.0.113.9",
		ProxyVPN: Measurement{Status: StatusMiss},
		TorExit:  Measurement{Status: StatusStaleHit, Count: 1, Detail: "基于陈旧名单"},
	})
	if stale.Score != 100 {
		t.Fatalf("陈旧名单判定不得扣分，实际 %d", stale.Score)
	}
	found := false
	for _, label := range stale.Unmeasured {
		if label == labelTorExit {
			found = true
		}
	}
	if !found {
		t.Fatalf("陈旧判定不算实测，Tor 应留在未测量清单: %+v", stale.Unmeasured)
	}
}

// 超大条数不得把扣分算成负数（复现：count=MaxInt、unit=8 → deducted=−8、
// 总分 108、评级「极净」）。扣分必须饱和在 [0,100]，总分恒在 [0,100]。
func TestScoreSaturatesHugeCounts(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	cases := []struct {
		name  string
		input Input
		key   string
	}{
		{
			name:  "dnsbl 超大条数",
			input: Input{ProxyVPN: Measurement{Status: StatusMiss}, DNSBL: Measurement{Status: StatusHit, Count: maxInt}},
			key:   DimDNSBL,
		},
		{
			name:  "滥用投诉超大条数",
			input: Input{ProxyVPN: Measurement{Status: StatusMiss}, Abuse: Measurement{Status: StatusHit, Count: int(^uint(0) / 15)}},
			key:   DimAbuse,
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			result := Score(testCase.input)
			if result.Score != 0 || result.FinalScore != 0 {
				t.Fatalf("超大风险条数必须扣到 0 分（不得溢出成高分），实际 %d/%d", result.Score, result.FinalScore)
			}
			if result.RatingKey != RatingHighRisk {
				t.Fatalf("0 分应为高风控，实际 %s", result.RatingKey)
			}
			if result.Score < 0 || result.Score > 100 {
				t.Fatalf("总分必须落在 [0,100]，实际 %d", result.Score)
			}
			for _, item := range result.Breakdown {
				if item.Key != testCase.key {
					continue
				}
				if item.Deducted <= 0 || item.Deducted > maxDeduction {
					t.Fatalf("单维扣分必须饱和在 (0,%d]，实际 %+v", maxDeduction, item)
				}
				if item.Deducted != maxDeduction {
					t.Fatalf("超大条数应扣满 %d，实际 %+v", maxDeduction, item)
				}
			}
		})
	}
}

// 扣分只减不增：任何组合都不该出现总分 > 100 或负扣分。
func TestScoreNeverExceedsHundred(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	inputs := []Input{
		{DNSBL: Measurement{Status: StatusHit, Count: maxInt}},
		{Abuse: Measurement{Status: StatusHit, Count: maxInt}},
		{DatacenterASN: Measurement{Status: StatusHit, Count: 1}, ProxyVPN: Measurement{Status: StatusHit, Count: 1},
			DNSBL: Measurement{Status: StatusHit, Count: maxInt}, TorExit: Measurement{Status: StatusHit, Count: 1},
			Abuse: Measurement{Status: StatusHit, Count: maxInt}, RegCountry: Measurement{Status: StatusHit, Count: 1}},
	}
	for index, input := range inputs {
		result := Score(input)
		if result.Score < 0 || result.Score > 100 || result.FinalScore != result.Score {
			t.Fatalf("第 %d 组总分越界: score=%d final=%d", index, result.Score, result.FinalScore)
		}
	}
}
