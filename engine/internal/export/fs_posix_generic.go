//go:build !windows && !linux && !darwin

package export

import (
	"fmt"
)

// atomicPublishPlatform 在非支持的 POSIX 平台上 fail closed：拒绝写入。
// 仅支持 Linux (renameat2 RENAME_NOREPLACE)、Darwin (renamex_np RENAME_EXCL)、Windows (MoveFileEx)。
// 其他 Unix 变体必须明确添加支持，不能静默退回有竞态的 link+Remove。
func atomicPublishPlatform(tempPath, finalPath string) error {
	return fmt.Errorf("当前平台 %s 不支持原子无覆盖发布操作，拒绝写入", "unix")
}
