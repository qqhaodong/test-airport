package cron

import (
	"testing"
	"time"
)

// 夏令时口径（本任务明确并固化；Word 5.1.7 只要求「按系统时区执行」，
// 并未逐字定义跳时与重复小时的处理）：
//   - **跳时（不存在的本地时刻）**：整次触发跳过，不挪到相邻小时。
//     挪到 01:30 / 03:30 后墙上时间已不匹配 Cron 表达式，等于偷偷改了用户的频率。
//   - **回拨重复小时（同一墙上时间出现两次）**：只取**第一次**（较早的 UTC
//     时刻，即仍在旧 UTC 偏移里的那次），且不会在同一次 Next 链里再触发第二次。
//   - 两者都保证返回时间的当地时/分与表达式一致，且结果与 Go time.Date
//     对歧义时刻的默认选择无关，确定可解释。

// 2026-03-08 是美国 2026 年夏令时开始日：本地 02:00 直接跳到 03:00，
// 02:00–02:59 这一小时不存在。
func TestNextSkipsNonexistentSpringForwardLocalTime(t *testing.T) {
	loc := mustLocation(t, "America/New_York")
	spec, err := Parse("30 2 * * *")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}

	after := time.Date(2026, 3, 8, 0, 0, 0, 0, loc)
	next, err := spec.Next(after, loc)
	if err != nil {
		t.Fatalf("计算下次执行失败: %v", err)
	}
	local := next.In(loc)
	if local.Year() != 2026 || local.Month() != time.March || local.Day() != 9 {
		t.Fatalf("跳时当天没有 02:30，应顺延到次日，实际 %s", local.Format(time.RFC3339))
	}
	if local.Hour() != 2 || local.Minute() != 30 {
		t.Fatalf("返回时间必须匹配表达式 02:30，实际 %02d:%02d（%s）",
			local.Hour(), local.Minute(), local.Format(time.RFC3339))
	}
	want := time.Date(2026, 3, 9, 2, 30, 0, 0, loc)
	if !next.Equal(want) {
		t.Fatalf("应为 %s，实际 %s", want, next)
	}

	// 从跳时之后的时刻继续算，也必须落到次日 02:30，而不是当天某个别的小时。
	afterGap := time.Date(2026, 3, 8, 3, 0, 0, 0, loc)
	nextAfterGap, err := spec.Next(afterGap, loc)
	if err != nil {
		t.Fatalf("跳时后计算失败: %v", err)
	}
	if !nextAfterGap.Equal(want) {
		t.Fatalf("跳时后应为 %s，实际 %s", want, nextAfterGap)
	}
}

// 2026-11-01 是回拨日：本地 01:00–01:59 出现两次（EDT -04:00 与 EST -05:00）。
func TestNextUsesFirstOccurrenceInRepeatedHour(t *testing.T) {
	loc := mustLocation(t, "America/New_York")
	spec, err := Parse("30 1 * * *")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}

	after := time.Date(2026, 11, 1, 0, 0, 0, 0, loc)
	next, err := spec.Next(after, loc)
	if err != nil {
		t.Fatalf("计算下次执行失败: %v", err)
	}
	local := next.In(loc)
	if local.Year() != 2026 || local.Month() != time.November || local.Day() != 1 ||
		local.Hour() != 1 || local.Minute() != 30 {
		t.Fatalf("重复小时应返回 11-01 01:30，实际 %s", local.Format(time.RFC3339))
	}
	_, offset := next.Zone()
	if offset != -4*3600 {
		t.Fatalf("重复小时应固定取第一次（EDT, UTC-04:00），实际 offset=%d 秒", offset)
	}

	// 只跑一次：Next 链里的下一次必须是次日，不能把同一墙上时间的第二次再跑一遍。
	second, err := spec.Next(next, loc)
	if err != nil {
		t.Fatalf("计算再下一次失败: %v", err)
	}
	wantSecond := time.Date(2026, 11, 2, 1, 30, 0, 0, loc)
	if !second.Equal(wantSecond) {
		t.Fatalf("重复小时不得触发两次，应为 %s，实际 %s", wantSecond, second)
	}
	_, secondOffset := second.Zone()
	if secondOffset != -5*3600 {
		t.Fatalf("次日应已回到 EST (UTC-05:00)，实际 offset=%d 秒", secondOffset)
	}
}

// 非 DST 对照：普通日期与无夏令时时区必须照常返回 02:30。
func TestNextNonDSTControlStillMatchesExpression(t *testing.T) {
	spec, err := Parse("30 2 * * *")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	ny := mustLocation(t, "America/New_York")
	afterNY := time.Date(2026, 3, 7, 0, 0, 0, 0, ny)
	nextNY, err := spec.Next(afterNY, ny)
	if err != nil {
		t.Fatalf("跳时前一天计算失败: %v", err)
	}
	wantNY := time.Date(2026, 3, 7, 2, 30, 0, 0, ny)
	if !nextNY.Equal(wantNY) {
		t.Fatalf("非跳时日应为 %s，实际 %s", wantNY, nextNY)
	}

	shanghai := mustLocation(t, "Asia/Shanghai") // 无夏令时
	afterCN := time.Date(2026, 3, 8, 0, 0, 0, 0, shanghai)
	nextCN, err := spec.Next(afterCN, shanghai)
	if err != nil {
		t.Fatalf("无夏令时时区计算失败: %v", err)
	}
	wantCN := time.Date(2026, 3, 8, 2, 30, 0, 0, shanghai)
	if !nextCN.Equal(wantCN) {
		t.Fatalf("无夏令时时区应为 %s，实际 %s", wantCN, nextCN)
	}
}

// 智利 2026-09-05 24:00 进入夏令时：09-06 00:00 这一小时在本地不存在。
// 旧实现用本地 time.Date 推进日游标，不存在的午夜被归一化回退到前一日
// 23:00，叠加「每天从游标小时起扫」导致整个搜索永久卡死（1500 天无命中），
// 调度器随即将任务永久停用。回归锁定：缺口前后各时刻都必须落到缺口后
// 第一个真实存在的 00:00，且缺口不影响非午夜表达式的推进。
func TestNextSkipsMidnightDSTGapSantiago(t *testing.T) {
	loc := mustLocation(t, "America/Santiago")
	spec, err := Parse("0 0 * * *")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	cases := []struct {
		name  string
		after time.Time
		want  time.Time
	}{
		{"缺口前一晚", time.Date(2026, 9, 5, 1, 0, 0, 0, loc), time.Date(2026, 9, 7, 0, 0, 0, 0, loc)},
		{"缺口前零点刚过", time.Date(2026, 9, 5, 0, 31, 0, 0, loc), time.Date(2026, 9, 7, 0, 0, 0, 0, loc)},
		{"缺口日白天", time.Date(2026, 9, 6, 2, 0, 0, 0, loc), time.Date(2026, 9, 7, 0, 0, 0, 0, loc)},
		{"缺口后正常推进", time.Date(2026, 9, 7, 2, 0, 0, 0, loc), time.Date(2026, 9, 8, 0, 0, 0, 0, loc)},
	}
	for _, tc := range cases {
		next, err := spec.Next(tc.after, loc)
		if err != nil {
			t.Fatalf("%s：计算失败: %v", tc.name, err)
		}
		if !next.Equal(tc.want) {
			t.Fatalf("%s：got=%s want=%s", tc.name, next, tc.want)
		}
		local := next.In(loc)
		if local.Hour() != 0 || local.Minute() != 0 {
			t.Fatalf("%s：返回值必须匹配表达式 00:00，实际 %s", tc.name, local.Format(time.RFC3339))
		}
	}

	// 对照：非午夜表达式跨缺口照常命中（缺口只消灭 00:00–00:59）。
	hourly, err := Parse("0 12 * * *")
	if err != nil {
		t.Fatalf("解析对照表达式失败: %v", err)
	}
	next, err := hourly.Next(time.Date(2026, 9, 5, 13, 0, 0, 0, loc), loc)
	if err != nil {
		t.Fatalf("对照表达式计算失败: %v", err)
	}
	if want := time.Date(2026, 9, 6, 12, 0, 0, 0, loc); !next.Equal(want) {
		t.Fatalf("非午夜表达式跨缺口应正常命中：got=%s want=%s", next, want)
	}
}
