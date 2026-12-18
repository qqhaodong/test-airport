package cron

import (
	"strings"
	"testing"
	"time"
)

func mustLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("加载时区 %s 失败: %v", name, err)
	}
	return loc
}

func TestParseAcceptsStandardFiveFieldForms(t *testing.T) {
	cases := []string{
		"0 9 * * *",
		"0 */6 * * *",
		"0 10 * * 1",
		"*/15 * * * *",
		"0 0 1,15 * *",
		"30 8-18/2 * * 1-5",
		"0 0 * * 7",
		"5,10,15 3 1 6 *",
	}
	for _, expr := range cases {
		t.Run(expr, func(t *testing.T) {
			if _, err := Parse(expr); err != nil {
				t.Fatalf("应解析成功，实际 %v", err)
			}
		})
	}
}

// 校验口径直接对齐 PRD：字段数不是 5 个就报那句话。
func TestParseRejectsNonFiveFieldExpressions(t *testing.T) {
	for _, expr := range []string{"", "0 9 * *", "0 9 * * * *", "每 6 小时"} {
		t.Run(expr, func(t *testing.T) {
			_, err := Parse(expr)
			if err == nil {
				t.Fatal("应被拒绝")
			}
			if expr == "" || len(splitFields(expr)) != 5 {
				if !contains(err.Error(), "5 个字段") {
					t.Fatalf("错误信息应说明需要 5 个字段，实际 %v", err)
				}
			}
		})
	}
}

func TestParseRejectsOutOfRangeValues(t *testing.T) {
	cases := []struct{ expr, want string }{
		{"60 * * * *", "分钟字段"},
		{"* 24 * * *", "小时字段"},
		{"* * 0 * *", "日期字段"},
		{"* * * 13 *", "月份字段"},
		{"* * * * 8", "星期字段"},
		{"*/0 * * * *", "步长"},
		{"5-1 * * * *", "区间起点"},
	}
	for _, testCase := range cases {
		t.Run(testCase.expr, func(t *testing.T) {
			_, err := Parse(testCase.expr)
			if err == nil {
				t.Fatal("应被拒绝")
			}
			if !contains(err.Error(), testCase.want) {
				t.Fatalf("错误信息应提到 %q，实际 %v", testCase.want, err)
			}
		})
	}
}

// 每周一 10:00 —— PRD 的预设之一，必须按「星期 + 时间」命中。
func TestNextWeeklyOnMonday(t *testing.T) {
	loc := mustLocation(t, "Asia/Shanghai")
	spec, err := Parse("0 10 * * 1")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	// 2026-11-05 是周四。
	after := time.Date(2026, 11, 5, 12, 0, 0, 0, loc)
	next, err := spec.Next(after, loc)
	if err != nil {
		t.Fatalf("计算下次执行失败: %v", err)
	}
	want := time.Date(2026, 11, 9, 10, 0, 0, 0, loc) // 下周一
	if !next.Equal(want) {
		t.Fatalf("应为 %s，实际 %s", want, next)
	}
	if next.Weekday() != time.Monday {
		t.Fatalf("应落在周一，实际 %s", next.Weekday())
	}
}

func TestNextDailyNineAndEverySixHours(t *testing.T) {
	loc := mustLocation(t, "Asia/Shanghai")
	daily, _ := Parse("0 9 * * *")
	after := time.Date(2026, 11, 5, 9, 0, 0, 0, loc) // 恰好整点：严格「之后」
	next, err := daily.Next(after, loc)
	if err != nil {
		t.Fatalf("计算失败: %v", err)
	}
	if want := time.Date(2026, 11, 6, 9, 0, 0, 0, loc); !next.Equal(want) {
		t.Fatalf("应为次日 09:00 %s，实际 %s", want, next)
	}

	everySix, _ := Parse("0 */6 * * *")
	next, err = everySix.Next(time.Date(2026, 11, 5, 7, 30, 0, 0, loc), loc)
	if err != nil {
		t.Fatalf("计算失败: %v", err)
	}
	if want := time.Date(2026, 11, 5, 12, 0, 0, 0, loc); !next.Equal(want) {
		t.Fatalf("应为当天 12:00 %s，实际 %s", want, next)
	}
}

// 时区必须由调用方决定：同一表达式在两个时区算出的绝对时刻不同，
// 但「当地 09:00」这一点必须一致。
func TestNextFollowsSuppliedLocation(t *testing.T) {
	spec, _ := Parse("0 9 * * *")
	after := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)

	shanghai := mustLocation(t, "Asia/Shanghai")
	nextCN, err := spec.Next(after, shanghai)
	if err != nil {
		t.Fatalf("计算失败: %v", err)
	}
	if hour, minute := nextCN.In(shanghai).Hour(), nextCN.In(shanghai).Minute(); hour != 9 || minute != 0 {
		t.Fatalf("上海时区应落在 09:00，实际 %02d:%02d", hour, minute)
	}

	newYork := mustLocation(t, "America/New_York")
	nextUS, err := spec.Next(after, newYork)
	if err != nil {
		t.Fatalf("计算失败: %v", err)
	}
	if hour := nextUS.In(newYork).Hour(); hour != 9 {
		t.Fatalf("纽约时区应落在当地 09:00，实际 %d 点", hour)
	}
	if nextCN.Equal(nextUS) {
		t.Fatal("不同时区的同一表达式不应算出同一个绝对时刻")
	}
}

// 日与周同时限定取「或」：1 号或周一都触发。
func TestNextDayOfMonthOrWeekday(t *testing.T) {
	loc := mustLocation(t, "UTC")
	spec, err := Parse("0 8 1 * 1")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	// 2026-11-05 周四 → 最近的命中是 2026-11-09（周一），早于 12-01。
	next, err := spec.Next(time.Date(2026, 11, 5, 0, 0, 0, 0, loc), loc)
	if err != nil {
		t.Fatalf("计算失败: %v", err)
	}
	if want := time.Date(2026, 11, 9, 8, 0, 0, 0, loc); !next.Equal(want) {
		t.Fatalf("应为 %s，实际 %s", want, next)
	}
}

// 只限日期时不能被「周字段是 *」带成每天：4 月 1 日是唯一的命中。
func TestNextDayOfMonthOnly(t *testing.T) {
	loc := mustLocation(t, "UTC")
	spec, err := Parse("0 3 1 * *")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	next, err := spec.Next(time.Date(2026, 4, 2, 0, 0, 0, 0, loc), loc)
	if err != nil {
		t.Fatalf("计算失败: %v", err)
	}
	if want := time.Date(2026, 5, 1, 3, 0, 0, 0, loc); !next.Equal(want) {
		t.Fatalf("应为 %s，实际 %s", want, next)
	}
}

// 闰年 2 月 29 日：跨年也要能算出来，不能因为当年没有就报「无解」。
func TestNextLeapDayCrossesYears(t *testing.T) {
	loc := mustLocation(t, "UTC")
	spec, err := Parse("0 0 29 2 *")
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	next, err := spec.Next(time.Date(2026, 3, 1, 0, 0, 0, 0, loc), loc)
	if err != nil {
		t.Fatalf("计算失败: %v", err)
	}
	if want := time.Date(2028, 2, 29, 0, 0, 0, 0, loc); !next.Equal(want) {
		t.Fatalf("应为 %s，实际 %s", want, next)
	}
}

func TestNextIsStrictlyAfterInput(t *testing.T) {
	loc := mustLocation(t, "UTC")
	spec, _ := Parse("* * * * *")
	at := time.Date(2026, 11, 5, 10, 30, 0, 0, loc)
	next, err := spec.Next(at, loc)
	if err != nil {
		t.Fatalf("计算失败: %v", err)
	}
	if !next.After(at) {
		t.Fatalf("下次执行必须严格晚于输入，实际 %s", next)
	}
	if want := at.Add(time.Minute); !next.Equal(want) {
		t.Fatalf("每分钟表达式应给出下一分钟，实际 %s", next)
	}
}

func TestNextHandlesSecondsAndSubMinuteInput(t *testing.T) {
	loc := mustLocation(t, "UTC")
	spec, _ := Parse("0 9 * * *")
	at := time.Date(2026, 11, 5, 9, 0, 30, 0, loc) // 09:00:30，已过 09:00
	next, err := spec.Next(at, loc)
	if err != nil {
		t.Fatalf("计算失败: %v", err)
	}
	if want := time.Date(2026, 11, 6, 9, 0, 0, 0, loc); !next.Equal(want) {
		t.Fatalf("应为次日 09:00，实际 %s", next)
	}
}

func splitFields(expr string) []string { return strings.Fields(expr) }

func contains(haystack, needle string) bool { return strings.Contains(haystack, needle) }
