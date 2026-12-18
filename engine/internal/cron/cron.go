// Package cron 解析五段式 Cron（分 时 日 月 周）并计算下一次执行时间。
//
// 只在标准语义范围内实现，不发明扩展语法：
//   - 段内支持 `*`、`a`、`a-b`、`*/n`、`a-b/n`、以及逗号列表组合；
//   - 周字段取 0–6（0 = 周日），同时接受 7 表示周日（crontab 惯例）；
//   - 「日」与「周」同时被限定时按 crontab 传统取「或」语义（任一满足即执行），
//     两者都是 `*` 时表示每天都执行；
//   - 时区由调用方传入：PRD 要求「按系统时区执行」，所以生产用 time.Local，
//     测试用固定 Location，避免机器时区改变结论。
//   - 夏令时（本任务明确策略，Word 未逐字定义）：跳时导致**不存在的本地时刻**
//     整次跳过，不挪到相邻小时（挪动后墙上时间不再匹配表达式）；回拨导致的
//     **重复小时**只取第一次出现（较早的 UTC 时刻），不重复触发。返回值的
//     当地时/分始终与表达式一致。
//
// Next 采用「按天跳、按小时跳」的推进方式，不做逐分钟暴力扫描：
// 一条一年才命中一次的表达式也能在微秒级算出下一次。
package cron

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Spec 是一条已解析的 Cron 表达式。
type Spec struct {
	expr    string
	minute  uint64
	hour    uint64
	dom     uint64
	month   uint64
	dow     uint64
	domStar bool
	dowStar bool
}

// String 返回原始表达式，便于界面回显（回显原文本而不是规范化后的形式，
// 用户改了什么就显示什么）。
func (s Spec) String() string { return s.expr }

// Parse 解析五段式表达式。
func Parse(expr string) (Spec, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return Spec{}, fmt.Errorf("Cron 需要是 5 个字段（分 时 日 月 周），例如 0 9 * * *，当前 %d 个", len(fields))
	}
	spec := Spec{expr: strings.Join(fields, " ")}
	var err error
	if spec.minute, err = parseField(fields[0], 0, 59, nil); err != nil {
		return Spec{}, fmt.Errorf("分钟字段不合法: %w", err)
	}
	if spec.hour, err = parseField(fields[1], 0, 23, nil); err != nil {
		return Spec{}, fmt.Errorf("小时字段不合法: %w", err)
	}
	if spec.dom, err = parseField(fields[2], 1, 31, nil); err != nil {
		return Spec{}, fmt.Errorf("日期字段不合法: %w", err)
	}
	if spec.month, err = parseField(fields[3], 1, 12, nil); err != nil {
		return Spec{}, fmt.Errorf("月份字段不合法: %w", err)
	}
	// 周字段允许 0–7，其中 7 视作 0（周日）。
	spec.dowStar = strings.TrimSpace(fields[4]) == "*"
	if spec.dow, err = parseField(fields[4], 0, 7, func(value int) int {
		if value == 7 {
			return 0
		}
		return value
	}); err != nil {
		return Spec{}, fmt.Errorf("星期字段不合法: %w", err)
	}
	spec.domStar = strings.TrimSpace(fields[2]) == "*"
	return spec, nil
}

// parseField 把一段解析成位图；normalize 用于把 7 折回 0 这类等价取值。
func parseField(field string, min, max int, normalize func(int) int) (uint64, error) {
	var bits uint64
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return 0, errors.New("存在空项")
		}
		step := 1
		if slash := strings.Index(part, "/"); slash >= 0 {
			rawStep := part[slash+1:]
			part = part[:slash]
			parsed, err := strconv.Atoi(rawStep)
			if err != nil || parsed <= 0 {
				return 0, fmt.Errorf("步长 %q 不是正整数", rawStep)
			}
			step = parsed
		}
		low, high := min, max
		switch {
		case part == "*" || part == "?":
			// 全范围
		case strings.Contains(part, "-"):
			pieces := strings.SplitN(part, "-", 2)
			parsedLow, err := strconv.Atoi(strings.TrimSpace(pieces[0]))
			if err != nil {
				return 0, fmt.Errorf("%q 不是数字", pieces[0])
			}
			parsedHigh, err := strconv.Atoi(strings.TrimSpace(pieces[1]))
			if err != nil {
				return 0, fmt.Errorf("%q 不是数字", pieces[1])
			}
			low, high = parsedLow, parsedHigh
		default:
			parsed, err := strconv.Atoi(part)
			if err != nil {
				return 0, fmt.Errorf("%q 不是数字", part)
			}
			low, high = parsed, parsed
		}
		if low < min || high > max {
			return 0, fmt.Errorf("取值 %d–%d 超出允许范围 %d–%d", low, high, min, max)
		}
		if low > high {
			return 0, fmt.Errorf("区间起点 %d 大于终点 %d", low, high)
		}
		for value := low; value <= high; value += step {
			bucket := value
			if normalize != nil {
				bucket = normalize(value)
			}
			if bucket < 0 || bucket > 63 {
				return 0, fmt.Errorf("取值 %d 超出内部位图范围", bucket)
			}
			bits |= 1 << uint(bucket)
		}
	}
	if bits == 0 {
		return 0, errors.New("没有任何有效取值")
	}
	return bits, nil
}

// maxSearchDays 是下次执行时间的搜索上限：闰年 2 月 29 日 + 周内组合，
// 1500 天足够覆盖任何合法表达式的下一次命中。
const maxSearchDays = 1500

// Next 返回 after 之后（不含 after）的下一次执行时间，按 loc 解释表达式。
// 找不到时返回零值与错误——宁可报错，也不返回一个假的「下次时间」。
//
// 日推进刻意不用本地 time.Date 构造游标：午夜型夏令时（如圣地亚哥 2026-09-06
// 00:00）会把不存在的 00:00 归一化回退到前一日 23:00，旧实现因此把日游标弹回
// 同一天，而小时循环又每天从游标小时起扫，整个搜索永久卡死。现在用纯整数
// 日历在 UTC 里推进（UTC 没有缺口，日界永不回退），只有第一天受 after 的
// 时/分下界约束，之后每天都从 00:00 起扫。
func (s Spec) Next(after time.Time, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.Local
	}
	start := after.In(loc).Truncate(time.Minute).Add(time.Minute)
	year, month, day := start.Date()
	for dayIndex := 0; dayIndex < maxSearchDays; dayIndex++ {
		if s.month&(1<<uint(month)) == 0 {
			// 整月不匹配：直接跳到下个月 1 日。
			year, month, day = time.Date(year, month, 1, 12, 0, 0, 0, time.UTC).AddDate(0, 1, 0).Date()
			continue
		}
		anchor := time.Date(year, month, day, 12, 0, 0, 0, loc)
		if !s.dayMatches(anchor) {
			year, month, day = time.Date(year, month, day, 12, 0, 0, 0, time.UTC).AddDate(0, 0, 1).Date()
			continue
		}
		startHour := 0
		if dayIndex == 0 {
			startHour = start.Hour()
		}
		for hour := startHour; hour < 24; hour++ {
			if s.hour&(1<<uint(hour)) == 0 {
				continue
			}
			firstMinute := 0
			if dayIndex == 0 && hour == start.Hour() {
				firstMinute = start.Minute()
			}
			for minute := firstMinute; minute < 60; minute++ {
				if s.minute&(1<<uint(minute)) == 0 {
					continue
				}
				instants := resolveLocalInstants(year, month, day, hour, minute, loc)
				if len(instants) == 0 {
					// 夏令时跳时：这个本地时刻根本不存在。整次触发跳过，
					// 继续找表达式的下一个命中点，绝不挪到别的小时冒充命中。
					continue
				}
				// 回拨重复小时可能有两次：固定取第一次（较早的 UTC 时刻）。
				candidate := instants[0]
				if !candidate.After(after) {
					continue
				}
				return candidate, nil
			}
		}
		year, month, day = time.Date(year, month, day, 12, 0, 0, 0, time.UTC).AddDate(0, 0, 1).Date()
	}
	return time.Time{}, fmt.Errorf("表达式 %q 在 %d 天内没有可执行时间", s.expr, maxSearchDays)
}

// resolveLocalInstants 返回某个本地墙上时间在 loc 下**真实存在**的 UTC 时刻，
// 按绝对时刻升序。结果可能为空（跳时不存在的时刻，例如纽约 2026-03-08 02:30），
// 也可能有两个（回拨重复小时，例如纽约 2026-11-01 01:30 的 EDT 与 EST 两次）。
//
// 为什么不用 time.Date 一把梭：Go 对**不存在**的本地时刻会静默归一化到别的
// 小时（02:30 → 01:30），对**歧义**时刻会任选一个偏移且不承诺选哪个。前者会让
// 返回值不再匹配 Cron 表达式，后者让行为依赖运行时实现。这里显式枚举附近的
// UTC 偏移并逐个验证「构造出的时刻在该时区读回来确实等于目标墙上时间」，
// 从而把跳时/重复小时变成确定、可解释、可测试的策略。
func resolveLocalInstants(year int, month time.Month, day, hour, minute int, loc *time.Location) []time.Time {
	wallUTC := time.Date(year, month, day, hour, minute, 0, 0, time.UTC)
	_, centre := time.Date(year, month, day, hour, minute, 0, 0, loc).Zone()
	seen := map[int64]bool{}
	instants := make([]time.Time, 0, 2)
	// 以 time.Date 给出的偏移为中心，覆盖常见夏令时切换（含 ±30/45 分钟的
	// 偏移时区与 2 小时的历史切换）：±3 小时、15 分钟粒度。
	for delta := -3 * 3600; delta <= 3*3600; delta += 900 {
		offset := centre + delta
		instant := wallUTC.Add(-time.Duration(offset) * time.Second)
		local := instant.In(loc)
		if local.Year() != year || local.Month() != month || local.Day() != day ||
			local.Hour() != hour || local.Minute() != minute {
			continue
		}
		_, actual := local.Zone()
		if actual != offset {
			continue
		}
		key := instant.Unix()
		if seen[key] {
			continue
		}
		seen[key] = true
		instants = append(instants, local)
	}
	sort.Slice(instants, func(i, j int) bool { return instants[i].Before(instants[j]) })
	return instants
}

// dayMatches 按 crontab 语义判断日期是否匹配：
// 日与周都被限定时取「或」，只限定一个时按那一个判定。
func (s Spec) dayMatches(at time.Time) bool {
	domHit := s.dom&(1<<uint(at.Day())) != 0
	dowHit := s.dow&(1<<uint(at.Weekday())) != 0
	switch {
	case s.domStar && s.dowStar:
		return true
	case s.domStar:
		return dowHit
	case s.dowStar:
		return domHit
	default:
		return domHit || dowHit
	}
}
