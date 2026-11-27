package recommend

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// round1 统一保留一位小数：四维分、综合分都按这个精度展示与比较。
func round1(value float64) float64 {
	return math.Round(value*10) / 10
}

// formatFloat 输出不带多余零的一位小数（2 → "2"，2.5 → "2.5"）。
func formatFloat(value float64) string {
	text := strconv.FormatFloat(value, 'f', 1, 64)
	return strings.TrimSuffix(text, ".0")
}

// joinText 把数字与文案拼成一句人话解释（避免到处 fmt.Sprintf 的格式串）。
func joinText(parts ...any) string {
	var builder strings.Builder
	for _, part := range parts {
		fmt.Fprint(&builder, part)
	}
	return builder.String()
}

func intText(value int) string { return strconv.Itoa(value) }
