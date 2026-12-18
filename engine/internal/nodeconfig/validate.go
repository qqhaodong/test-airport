package nodeconfig

import (
	"fmt"
	"strconv"
	"strings"
)

// validUUID 接受 8-4-4-4-12 或 32 位十六进制；锁定内核不接受其他形式。
func validUUID(value string) bool {
	text := strings.TrimSpace(value)
	if len(text) == 32 {
		return allHex(text)
	}
	if len(text) != 36 {
		return false
	}
	if text[8] != '-' || text[13] != '-' || text[18] != '-' || text[23] != '-' {
		return false
	}
	compact := strings.ReplaceAll(text, "-", "")
	return len(compact) == 32 && allHex(compact)
}

func allHex(value string) bool {
	for _, char := range value {
		switch {
		case char >= '0' && char <= '9':
		case char >= 'a' && char <= 'f':
		case char >= 'A' && char <= 'F':
		default:
			return false
		}
	}
	return true
}

func parsePositiveInt(value string) (int, error) {
	number, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return 0, fmt.Errorf("不是整数")
	}
	if number < 0 {
		return 0, fmt.Errorf("不能为负数")
	}
	return number, nil
}
