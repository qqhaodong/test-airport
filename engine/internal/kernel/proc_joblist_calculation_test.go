package kernel

import (
	"testing"
)

// TestProcThreadAttributeJobListCalculation 验证 PROC_THREAD_ATTRIBUTE_JOB_LIST 的计算公式。
// 此测试不依赖 Windows 构建，可在 macOS/CI 运行。
//
// 根据 Microsoft SDK WinBase.h 的 ProcThreadAttributeValue 宏定义：
//
//	#define ProcThreadAttributeValue(Number, Thread, Input, Additive) \
//	    (((Number) & PROC_THREAD_ATTRIBUTE_NUMBER) | \
//	     ((Thread != FALSE) ? PROC_THREAD_ATTRIBUTE_THREAD : 0) | \
//	     ((Input != FALSE) ? PROC_THREAD_ATTRIBUTE_INPUT : 0) | \
//	     ((Additive != FALSE) ? PROC_THREAD_ATTRIBUTE_ADDITIVE : 0))
//
// 其中位标志为：
// - PROC_THREAD_ATTRIBUTE_NUMBER = 0x0000FFFF (低 16 位，属性编号)
// - PROC_THREAD_ATTRIBUTE_THREAD = 0x00010000 (bit 16)
// - PROC_THREAD_ATTRIBUTE_INPUT  = 0x00020000 (bit 17)
// - PROC_THREAD_ATTRIBUTE_ADDITIVE = 0x00040000 (bit 18)
//
// 对于 PROC_THREAD_ATTRIBUTE_JOB_LIST：
// ProcThreadAttributeValue(13, FALSE, TRUE, FALSE)
// = (13 & 0xFFFF) | 0x00020000
// = 0x0002000D (正确)
//
// Baseline r2 错误地使用了 0x0006000D，包含了 ADDITIVE 位 (0x00040000)。
func TestProcThreadAttributeJobListCalculation(t *testing.T) {
	// 位标志（从 SDK 头文件）
	const PROC_THREAD_ATTRIBUTE_NUMBER uint32 = 0x0000FFFF
	const PROC_THREAD_ATTRIBUTE_THREAD uint32 = 0x00010000   // bit 16
	const PROC_THREAD_ATTRIBUTE_INPUT uint32 = 0x00020000    // bit 17
	const PROC_THREAD_ATTRIBUTE_ADDITIVE uint32 = 0x00040000 // bit 18

	// 计算 ProcThreadAttributeValue(13, FALSE, TRUE, FALSE)
	const number uint32 = 13
	const thread = false
	const input = true
	const additive = false

	calculated := (number & PROC_THREAD_ATTRIBUTE_NUMBER)
	if thread {
		calculated |= PROC_THREAD_ATTRIBUTE_THREAD
	}
	if input {
		calculated |= PROC_THREAD_ATTRIBUTE_INPUT
	}
	if additive {
		calculated |= PROC_THREAD_ATTRIBUTE_ADDITIVE
	}

	const correctValue = 0x0002000D
	const baselineIncorrectValue = 0x0006000D

	t.Logf("计算结果: 0x%08X", calculated)
	t.Logf("正确值 (SDK): 0x%08X", correctValue)
	t.Logf("Baseline r2 错误值: 0x%08X", baselineIncorrectValue)

	if calculated != correctValue {
		t.Errorf("公式计算 = 0x%08X, want 0x%08X", calculated, correctValue)
	}
	if procThreadAttributeJobList != calculated {
		t.Errorf("Windows 创建路径使用的生产常量 = 0x%08X, want calculated SDK value 0x%08X", procThreadAttributeJobList, calculated)
	}

	// 验证位模式差异
	diff := uint32(baselineIncorrectValue ^ correctValue)
	t.Logf("位差异: 0x%08X", diff)

	// 0x0006000D vs 0x0002000D 的差异是 0x00040000 (ADDITIVE 位)
	expectedDiff := PROC_THREAD_ATTRIBUTE_ADDITIVE
	if diff != expectedDiff {
		t.Errorf("位差异 = 0x%08X, want 0x%08X (ADDITIVE)", diff, expectedDiff)
	}
}
