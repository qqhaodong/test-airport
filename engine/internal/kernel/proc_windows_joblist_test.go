//go:build windows

package kernel

import (
	"testing"
)

// TestProcThreadAttributeJobListValue 验证 PROC_THREAD_ATTRIBUTE_JOB_LIST 常量值。
// 根据 Microsoft SDK WinBase.h，正确值应该是 0x0002000D，而不是 0x0006000D。
// 参考：https://github.com/microsoft/win32metadata/blob/main/generation/WinSDK/RecompiledIdlHeaders/um/WinBase.h
func TestProcThreadAttributeJobListValue(t *testing.T) {
	// ProcThreadAttributeValue(13, FALSE, TRUE, FALSE) = 0x0002000D
	// 计算公式：(Number & 0x0000FFFF) | ((Additive & 1) << 30) | ((Thread & 1) << 29) | ((Input & 1) << 31)
	// Number=13, Additive=0 (FALSE), Thread=1 (TRUE), Input=0 (FALSE)
	// = 13 | (0 << 30) | (1 << 29) | (0 << 31)
	// = 0x0D | 0x20000000
	// = 0x2000000D
	const expectedValue = 0x0002000D

	if PROC_THREAD_ATTRIBUTE_JOB_LIST != expectedValue {
		t.Errorf("PROC_THREAD_ATTRIBUTE_JOB_LIST = 0x%08X, want 0x%08X (SDK 定义)",
			PROC_THREAD_ATTRIBUTE_JOB_LIST, expectedValue)
	}
}
