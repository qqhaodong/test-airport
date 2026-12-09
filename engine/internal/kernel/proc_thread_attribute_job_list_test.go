package kernel

import "testing"

func TestProductionProcThreadAttributeJobListValue(t *testing.T) {
	if procThreadAttributeJobList != 0x0002000D {
		t.Fatalf("PROC_THREAD_ATTRIBUTE_JOB_LIST = %#08x, want %#08x", procThreadAttributeJobList, uint32(0x0002000D))
	}
}
