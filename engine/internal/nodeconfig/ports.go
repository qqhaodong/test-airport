package nodeconfig

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// PortRange 是闭区间端口范围；Start == End 表示单端口。
type PortRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// ParsePortSet 解析端口集合，支持 "443"、"20000-30000"、"1000:2000" 及逗号分隔组合。
// 解析后按起点排序并合并重叠/相邻区间；错误信息不回显输入值。
func ParsePortSet(value string) ([]PortRange, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil, fmt.Errorf("端口集合为空")
	}
	parts := strings.Split(trimmed, ",")
	ranges := make([]PortRange, 0, len(parts))
	for _, part := range parts {
		token := strings.TrimSpace(part)
		if token == "" {
			return nil, fmt.Errorf("端口集合含有空项")
		}
		startText, endText := token, token
		if strings.ContainsAny(token, "-:") {
			separator := "-"
			if !strings.Contains(token, "-") {
				separator = ":"
			}
			pieces := strings.Split(token, separator)
			if len(pieces) != 2 {
				return nil, fmt.Errorf("端口区间格式不正确")
			}
			startText = strings.TrimSpace(pieces[0])
			endText = strings.TrimSpace(pieces[1])
		}
		start, err := parsePort(startText)
		if err != nil {
			return nil, err
		}
		end, err := parsePort(endText)
		if err != nil {
			return nil, err
		}
		if start > end {
			return nil, fmt.Errorf("端口区间起点不能大于终点")
		}
		ranges = append(ranges, PortRange{Start: start, End: end})
	}
	return NormalizePortRanges(ranges)
}

// NormalizePortRanges 校验并合并端口区间；输入不被修改。
func NormalizePortRanges(ranges []PortRange) ([]PortRange, error) {
	if len(ranges) == 0 {
		return nil, nil
	}
	sorted := append([]PortRange(nil), ranges...)
	for _, item := range sorted {
		if item.Start < 1 || item.Start > 65535 || item.End < 1 || item.End > 65535 {
			return nil, fmt.Errorf("端口区间必须位于 1-65535")
		}
		if item.Start > item.End {
			return nil, fmt.Errorf("端口区间起点不能大于终点")
		}
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Start == sorted[j].Start {
			return sorted[i].End < sorted[j].End
		}
		return sorted[i].Start < sorted[j].Start
	})
	merged := make([]PortRange, 0, len(sorted))
	for _, item := range sorted {
		if len(merged) == 0 {
			merged = append(merged, item)
			continue
		}
		last := &merged[len(merged)-1]
		if item.Start <= last.End+1 {
			if item.End > last.End {
				last.End = item.End
			}
			continue
		}
		merged = append(merged, item)
	}
	return merged, nil
}

// EqualPortRanges 比较两个端口集合在规范化后是否等价。
func EqualPortRanges(left, right []PortRange) bool {
	if len(left) == 0 && len(right) == 0 {
		return true
	}
	normalizedLeft, err := NormalizePortRanges(left)
	if err != nil {
		return false
	}
	normalizedRight, err := NormalizePortRanges(right)
	if err != nil {
		return false
	}
	if len(normalizedLeft) != len(normalizedRight) {
		return false
	}
	for index := range normalizedLeft {
		if normalizedLeft[index] != normalizedRight[index] {
			return false
		}
	}
	return true
}

// FormatPortSet 输出规范端口串，如 "1000-2500,3000"。
func FormatPortSet(ranges []PortRange) string {
	normalized, err := NormalizePortRanges(ranges)
	if err != nil {
		return ""
	}
	parts := make([]string, 0, len(normalized))
	for _, item := range normalized {
		if item.Start == item.End {
			parts = append(parts, strconv.Itoa(item.Start))
			continue
		}
		parts = append(parts, fmt.Sprintf("%d-%d", item.Start, item.End))
	}
	return strings.Join(parts, ",")
}

func parsePort(value string) (int, error) {
	port, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("端口不是数字")
	}
	if port < 1 || port > 65535 {
		return 0, fmt.Errorf("端口必须位于 1-65535")
	}
	return port, nil
}
