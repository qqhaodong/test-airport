//go:build !windows

package platform

import (
	"time"
)

// CurrentProcessCreationTime 返回当前进程的启动时间（Unix 实现）。
// Unix 下没有可靠的进程创建时间 API，返回调用时的 time.Now()。
func CurrentProcessCreationTime() (time.Time, error) {
	return time.Now(), nil
}
