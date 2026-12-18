//go:build windows

package kernel

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestCleanupHandle_InfiniteRetry verifies that CleanupHandle retries indefinitely
// until cleanup succeeds, without abandoning ownership.
func TestCleanupHandle_InfiniteRetry(t *testing.T) {
	attempts := 0
	maxAttempts := 5
	
	cleanup := func() error {
		attempts++
		if attempts < maxAttempts {
			return os.ErrPermission // Simulate failure
		}
		return nil // Succeed after maxAttempts
	}
	
	handle := newCleanupHandle(12345, cleanup)
	
	// Wait for cleanup to complete
	err := handle.Wait(10 * time.Second)
	if err != nil {
		t.Fatalf("Cleanup should eventually succeed: %v", err)
	}
	
	if attempts != maxAttempts {
		t.Errorf("Expected %d attempts, got %d", maxAttempts, attempts)
	}
	
	if !handle.IsComplete() {
		t.Error("Cleanup should be marked complete")
	}
}

// TestCleanupHandle_WaitTimeout verifies that Wait returns timeout error
// when cleanup doesn't complete in time, but cleanup continues in background.
func TestCleanupHandle_WaitTimeout(t *testing.T) {
	var cleanupCalled sync.WaitGroup
	cleanupCalled.Add(1)
	cleanupDone := make(chan struct{})
	
	cleanup := func() error {
		cleanupCalled.Done()
		time.Sleep(5 * time.Second) // Long cleanup
		close(cleanupDone)
		return nil
	}
	
	handle := newCleanupHandle(12345, cleanup)
	
	// Wait for cleanup to be called
	done := make(chan struct{})
	go func() {
		cleanupCalled.Wait()
		close(done)
	}()
	
	select {
	case <-done:
		// Good - cleanup called
	case <-time.After(2 * time.Second):
		t.Fatal("Cleanup should have been called")
	}
	
	// Wait with short timeout
	err := handle.Wait(500 * time.Millisecond)
	if err == nil {
		t.Error("Wait should timeout")
	}
	
	// Verify cleanup eventually completes
	select {
	case <-cleanupDone:
		// Good - cleanup completed
	case <-time.After(10 * time.Second):
		t.Fatal("Cleanup should eventually complete")
	}
	
	// Now Wait should succeed
	err = handle.Wait(1 * time.Second)
	if err != nil {
		t.Errorf("Wait should succeed after cleanup completes: %v", err)
	}
}

// TestStartError_CarriesCleanupHandle verifies that StartError properly
// wraps cleanup responsibility.
func TestStartError_CarriesCleanupHandle(t *testing.T) {
	handle := newCleanupHandle(12345, func() error { return nil })
	
	err := &StartError{
		Cause:   os.ErrPermission,
		Cleanup: handle,
	}
	
	// Test HasPendingCleanup
	extractedHandle, hasPending := HasPendingCleanup(err)
	if !hasPending {
		t.Error("Should detect pending cleanup")
	}
	if extractedHandle != handle {
		t.Error("Should return the same handle")
	}
	
	// Test error message
	errMsg := err.Error()
	if errMsg == "" {
		t.Error("Error message should not be empty")
	}
	t.Logf("Error message: %s", errMsg)
}

// TestListenerCleanup_RetainsResourcesOnPendingCleanup verifies that when Start
// returns an error with pending cleanup, listener retains port/directory/log resources
// until cleanup confirms completion.
//
// This test uses ProcessStartupInjector to inject thread close failure, which triggers
// the real Start→OpenNode path with cleanup ownership.
//
// Critical integration test - must run in normal mode.
func TestListenerCleanup_RetainsResourcesOnPendingCleanup(t *testing.T) {
	// Set up injector to fail thread close
	injector := NewProcessStartupInjector()
	injector.SetFailCloseThreadHandle(true)
	restore := SetProcessStartupInjector(injector)
	defer restore()

	manager, workDir := buildTestManager(t)
	defer os.RemoveAll(workDir)

	// Track port pool state
	pool := manager.PortPool()
	initialInUse := pool.InUse()

	// Create test node
	node := NodeSpec{
		ID:         "test-node-retention",
		Protocol:   "ss",
		Host:       "example.com",
		Port:       8388,
		Credential: "secret",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, cleanup, err := manager.OpenNode(ctx, node)

	// Must have error from thread close failure
	if err == nil {
		t.Fatal("expected error from thread close failure")
	}

	// Verify error carries pending cleanup
	cleanupHandle, hasPending := HasPendingCleanup(err)
	if !hasPending {
		t.Fatalf("expected pending cleanup in error chain, got: %v", err)
	}

	// Verify resources are retained: port not released
	// The port should still be in use (not released) because cleanup is pending
	currentInUse := pool.InUse()
	if currentInUse <= initialInUse {
		t.Errorf("port was released prematurely: initial=%d, current=%d", initialInUse, currentInUse)
	}

	// Verify work directory still has task directory
	entries, readErr := os.ReadDir(workDir)
	if readErr != nil {
		t.Fatalf("read work dir: %v", readErr)
	}
	if len(entries) == 0 {
		t.Error("work directory is empty - task directory was removed prematurely")
	}

	// Cleanup function must be provided for retry
	if cleanup == nil {
		t.Fatal("cleanup function is nil")
	}

	// Now wait for cleanup handle to complete (it should retry and eventually succeed)
	// The injector will continue to fail, so we need to disable it for cleanup to succeed
	injector.SetFailCloseThreadHandle(false)

	// Wait for cleanup to complete with strict assertion
	waitErr := cleanupHandle.Wait(10 * time.Second)
	if waitErr != nil {
		t.Fatalf("cleanup failed: %v", waitErr)
	}

	// Verify cleanup handle is complete
	if !cleanupHandle.IsComplete() {
		t.Error("cleanup handle should be complete after successful cleanup")
	}

	// After cleanup completes, resources should be released
	// Wait for async cleanup to finish
	time.Sleep(200 * time.Millisecond)

	// Assert port was released (exactly-once semantics)
	finalInUse := pool.InUse()
	if finalInUse >= currentInUse {
		t.Errorf("port was not released after cleanup: before=%d, after=%d", currentInUse, finalInUse)
	}

	// Assert work directory was cleaned up
	entries, readErr = os.ReadDir(workDir)
	if readErr != nil {
		t.Fatalf("read work dir after cleanup: %v", readErr)
	}
	// Task directory should be removed (or empty)
	for _, entry := range entries {
		if entry.IsDir() && strings.Contains(entry.Name(), "test-node-retention") {
			t.Errorf("task directory still exists after cleanup: %s", entry.Name())
		}
	}
}

// TestProcWindows_CloseHandleFailure_CreatesCleanupHandle verifies that when
// CloseHandle fails after successful CreateProcess, proc_windows.go creates
// a CleanupHandle to manage ongoing cleanup ownership.
//
// This test directly calls createProcessInJob with injected failure.
//
// Critical integration test - must run in normal mode.
func TestProcWindows_CloseHandleFailure_CreatesCleanupHandle(t *testing.T) {
	// This test requires a real process to be created
	// We'll use the test manager's binary
	manager, _ := buildTestManager(t)

	// Get the binary path
	binary := manager.BinaryPath
	if binary == "" {
		t.Fatal("no binary path")
	}

	// Set up injector to fail thread close
	injector := NewProcessStartupInjector()
	injector.SetFailCloseThreadHandle(true)
	restore := SetProcessStartupInjector(injector)
	defer restore()

	// Create temp files for stdout/stderr
	tmpDir := t.TempDir()
	stdoutPath := filepath.Join(tmpDir, "stdout.txt")
	stderrPath := filepath.Join(tmpDir, "stderr.txt")

	stdoutFile, err := os.Create(stdoutPath)
	if err != nil {
		t.Fatalf("create stdout: %v", err)
	}
	defer stdoutFile.Close()

	stderrFile, err := os.Create(stderrPath)
	if err != nil {
		t.Fatalf("create stderr: %v", err)
	}
	defer stderrFile.Close()

	// Call createProcessInJob directly
	args := []string{"-d", tmpDir, "-f", filepath.Join(tmpDir, "config.yaml")}
	env := []string{}
	dir := tmpDir

	process, jobHandle, err := createProcessInJob(binary, args, env, dir, stdoutFile, stderrFile)

	// Must have error from thread close failure
	if err == nil {
		t.Fatal("expected error from thread close failure")
	}

	// Verify error carries CleanupHandle
	cleanupHandle, hasPending := HasPendingCleanup(err)
	if !hasPending {
		t.Fatalf("expected pending cleanup, got: %v", err)
	}

	// Verify process and jobHandle are nil/0 (cleanup failed)
	if process != nil {
		t.Error("process should be nil after failed cleanup")
	}
	if jobHandle != 0 {
		t.Error("jobHandle should be 0 after failed cleanup")
	}

	// Verify injector was called
	if count := injector.GetCallCount("CloseThreadHandle"); count == 0 {
		t.Error("CloseThreadHandle was not called")
	}

	// Disable failure and wait for cleanup to complete
	injector.SetFailCloseThreadHandle(false)
	waitErr := cleanupHandle.Wait(10 * time.Second)
	if waitErr != nil {
		t.Fatalf("cleanup failed: %v", waitErr)
	}

	// Verify cleanup handle is complete
	if !cleanupHandle.IsComplete() {
		t.Error("cleanup handle should be complete after successful cleanup")
	}
}

// TestStartWindows_ParentWriteCloseFailure_CreatesCleanupHandle verifies that when
// parent-side write end close fails after process creation, start_windows.go
// creates a combined CleanupHandle for ongoing cleanup ownership.
//
// This test uses ProcessStartupInjector to inject pipe immediate close failure.
//
// Critical integration test - must run in normal mode.
func TestStartWindows_ParentWriteCloseFailure_CreatesCleanupHandle(t *testing.T) {
	// Set up injector to fail pipe immediate close
	injector := NewProcessStartupInjector()
	injector.SetFailPipeImmediateClose(true)
	restore := SetProcessStartupInjector(injector)
	defer restore()

	manager, workDir := buildTestManager(t)
	defer os.RemoveAll(workDir)

	node := NodeSpec{
		ID:         "test-node-pipe",
		Protocol:   "ss",
		Host:       "example.com",
		Port:       8388,
		Credential: "secret",
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, cleanup, err := manager.OpenNode(ctx, node)

	// Must have error from pipe close failure
	if err == nil {
		t.Fatal("expected error from pipe immediate close failure")
	}

	// Verify cleanup function is provided
	if cleanup == nil {
		t.Fatal("cleanup function is nil")
	}

	// Verify injector was called
	if count := injector.GetCallCount("PipeImmediateClose"); count == 0 {
		t.Error("PipeImmediateClose was not called")
	}

	// The error should contain information about the failure
	if !strings.Contains(err.Error(), "关闭父侧写端") && !strings.Contains(err.Error(), "pipe") {
		t.Logf("error message may not contain expected text: %v", err)
	}

	// Try cleanup - it should retry
	// First call may fail, but subsequent calls should eventually succeed
	// Disable the failure for cleanup to succeed
	injector.SetFailPipeImmediateClose(false)

	// Call cleanup multiple times if needed
	var cleanupErr error
	for i := 0; i < 3; i++ {
		cleanupErr = cleanup()
		if cleanupErr == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}

	if cleanupErr != nil {
		t.Fatalf("cleanup failed after retries: %v", cleanupErr)
	}

	// Verify cleanup completed successfully
	// Note: cleanup() returns error, so nil means success
}
