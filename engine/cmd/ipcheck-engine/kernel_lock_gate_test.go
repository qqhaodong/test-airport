package main

import (
	"errors"
	"runtime"
	"testing"

	"ipcheck/engine/internal/kernel"
)

// 生产启动闸门：正式模式必须拒绝空摘要、非官方下载前缀与未登记平台；
// 开发模式允许不完整的锁（夹具只在 -dev + IPCHECK_TEST_KERNEL 下可用）。
func TestProductionKernelLockGate(t *testing.T) {
	t.Run("完整正式锁通过", func(t *testing.T) {
		if err := productionKernelLockGate(kernel.DefaultLock(), false, runtime.GOOS, runtime.GOARCH); err != nil {
			t.Fatalf("完整正式锁应通过生产闸门: %v", err)
		}
	})

	t.Run("空摘要拒绝启动", func(t *testing.T) {
		lock := kernel.DefaultLock()
		for i := range lock.Assets {
			lock.Assets[i].SHA256 = ""
			lock.Assets[i].BinarySHA256 = ""
		}
		err := productionKernelLockGate(lock, false, runtime.GOOS, runtime.GOARCH)
		if !errors.Is(err, kernel.ErrChecksumUnset) {
			t.Fatalf("期望 ErrChecksumUnset，实际 %v", err)
		}
	})

	t.Run("非官方下载前缀拒绝启动", func(t *testing.T) {
		lock := kernel.DefaultLock()
		lock.BaseURL = "http://127.0.0.1:18080"
		err := productionKernelLockGate(lock, false, runtime.GOOS, runtime.GOARCH)
		if !errors.Is(err, kernel.ErrNonOfficialBaseURL) {
			t.Fatalf("期望 ErrNonOfficialBaseURL，实际 %v", err)
		}
	})

	t.Run("未登记平台拒绝启动", func(t *testing.T) {
		err := productionKernelLockGate(kernel.DefaultLock(), false, "windows", "arm64")
		if !errors.Is(err, kernel.ErrAssetNotFound) {
			t.Fatalf("期望 ErrAssetNotFound，实际 %v", err)
		}
	})

	t.Run("开发模式允许不完整锁", func(t *testing.T) {
		lock := kernel.DefaultLock()
		for i := range lock.Assets {
			lock.Assets[i].SHA256 = ""
			lock.Assets[i].BinarySHA256 = ""
		}
		if err := productionKernelLockGate(lock, true, runtime.GOOS, runtime.GOARCH); err != nil {
			t.Fatalf("开发模式不应被生产闸门拦下: %v", err)
		}
	})
}
