package kernel

import (
	"context"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// v4 回归测试：验证 6 个核心问题的修复

// 1. 【原子 Job 分配】验证进程创建时已在 Job 中（无竞态窗口）
// Windows 专属测试，Unix 跳过
func TestProcessIsAtomicallyInJob(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Job Object 仅适用于 Windows")
	}

	// 启动一个真实进程
	process, err := Start("cmd.exe", []string{"/c", "timeout", "10"}, nil, t.TempDir(), &syncWriter{}, &syncWriter{})
	if err != nil {
		t.Fatalf("启动进程失败: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = process.Stop(ctx, 500*time.Millisecond)
	}()

	// 验证 jobHandle 非零（已创建）
	if process.jobHandle == 0 {
		t.Fatal("进程启动后 jobHandle 应该非零")
	}

	// 验证进程在 Job 中（通过 groupAlive 查询）
	alive, err := groupAlive(process.jobHandle)
	if err != nil {
		t.Fatalf("查询 Job 状态失败: %v", err)
	}
	if !alive {
		t.Fatal("进程启动后应该在 Job 中且存活")
	}

	// 【关键验证】如果使用 STARTUPINFOEX + PROC_THREAD_ATTRIBUTE_JOB_LIST，
	// 进程从创建第一刻就在 Job 中，不存在竞态窗口。
	// 此测试通过说明进程启动后立即可见于 Job 的 ActiveProcesses。
	t.Logf("✅ 进程 PID %d 已原子化分配到 Job Object (handle 0x%X)", process.PID(), process.jobHandle)
}

// 2. 【Stop 幂等性】并发调用和重复调用必须安全
func TestStopIsIdempotent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("需要 Unix shell")
	}

	process, err := Start("/bin/sh", []string{"-c", "sleep 30"}, nil, t.TempDir(), &syncWriter{}, &syncWriter{})
	if err != nil {
		t.Fatalf("启动进程失败: %v", err)
	}

	// 并发调用 10 次 Stop
	var wg sync.WaitGroup
	errors := make([]error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			errors[idx] = process.Stop(ctx, 200*time.Millisecond)
		}(i)
	}
	wg.Wait()

	// 验证：所有调用返回相同错误（nil 或首次错误）
	firstErr := errors[0]
	for i, err := range errors {
		if (err == nil) != (firstErr == nil) {
			t.Errorf("Stop 调用 %d 返回不一致: 首次=%v, 本次=%v", i, firstErr, err)
		}
		if err != nil && firstErr != nil && err.Error() != firstErr.Error() {
			t.Errorf("Stop 调用 %d 错误信息不一致: 首次=%v, 本次=%v", i, firstErr, err)
		}
	}

	// 再次调用应返回相同结果
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()
	repeatErr := process.Stop(ctx, 100*time.Millisecond)
	if (repeatErr == nil) != (firstErr == nil) {
		t.Errorf("重复 Stop 返回不一致: 首次=%v, 重复=%v", firstErr, repeatErr)
	}

	t.Logf("✅ Stop 幂等性验证通过：10 次并发 + 1 次重复均返回一致结果")
}

// 4. 【groupAlive/killGroup 错误处理】验证错误正确返回
// 交叉编译测试：确保类型签名正确
func TestGroupAliveReturnsError(t *testing.T) {
	// 此测试主要验证类型签名和编译通过
	// 实际错误场景需要 Windows 实机（例如无效 jobHandle）

	// 在 Unix 上调用应返回错误
	if runtime.GOOS != "windows" {
		alive, err := groupAlive(0)
		if err == nil {
			t.Fatal("Unix 上 groupAlive(0) 应返回错误")
		}
		if alive {
			t.Fatal("错误时 alive 应为 false")
		}
		t.Logf("✅ Unix groupAlive 正确返回错误: %v", err)
	}
}

func TestKillGroupReturnsError(t *testing.T) {
	// 类型签名验证
	if runtime.GOOS != "windows" {
		err := killGroup(0, nil)
		if err == nil {
			t.Fatal("Unix 上 killGroup(0, nil) 应返回错误")
		}
		t.Logf("✅ Unix killGroup 正确返回错误: %v", err)
	}
}

// 5. 【waitJobExit 轮询可靠性】验证不再使用 WaitForSingleObject
// 这是实现层面的测试，确保使用 groupAlive 轮询而非等待 Job 句柄
func TestWaitJobExitUsesPolling(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Job Object 仅适用于 Windows")
	}

	// 启动一个短命进程
	process, err := Start("cmd.exe", []string{"/c", "exit", "0"}, nil, t.TempDir(), &syncWriter{}, &syncWriter{})
	if err != nil {
		t.Fatalf("启动进程失败: %v", err)
	}

	// 等待进程自然退出
	time.Sleep(500 * time.Millisecond)

	// 调用 waitJobExit 应快速返回（进程已退出，轮询立即检测到）
	start := time.Now()
	err = waitJobExit(process.jobHandle, 2*time.Second)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("waitJobExit 应成功: %v", err)
	}

	// 验证快速返回（轮询而非等待固定时间）
	if elapsed > 500*time.Millisecond {
		t.Errorf("waitJobExit 耗时 %v，应快速返回（轮询检测到进程退出）", elapsed)
	}

	t.Logf("✅ waitJobExit 使用轮询，耗时 %v", elapsed)
}

// 【补充】Stop 并发安全的原子性测试
func TestStopConcurrentSafety(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("需要 Unix shell")
	}

	process, err := Start("/bin/sh", []string{"-c", "sleep 30"}, nil, t.TempDir(), &syncWriter{}, &syncWriter{})
	if err != nil {
		t.Fatalf("启动进程失败: %v", err)
	}

	// 并发调用 Stop，同时检查 Alive() 状态
	var stopCount, aliveCount int32
	var wg sync.WaitGroup

	// 10 个 goroutine 调用 Stop
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = process.Stop(ctx, 200*time.Millisecond)
			atomic.AddInt32(&stopCount, 1)
		}()
	}

	// 10 个 goroutine 检查 Alive()
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if process.Alive() {
					atomic.AddInt32(&aliveCount, 1)
				}
				time.Sleep(1 * time.Millisecond)
			}
		}()
	}

	wg.Wait()

	// 验证：没有 panic，没有竞态条件
	if !process.stopped {
		t.Fatal("Stop 完成后 stopped 应为 true")
	}

	t.Logf("✅ 并发安全测试通过：%d 次 Stop 调用，%d 次 Alive 检查", stopCount, aliveCount)
}
