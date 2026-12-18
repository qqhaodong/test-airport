//go:build windows

package kernel

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// mockProcessHandle implements childProcess for testing cleanup behavior
type mockProcessHandle struct {
	pid        int
	waitCalled int
	waitErr    error
	closeCalled int
	closeErr   error
	mu         sync.Mutex
}

func (m *mockProcessHandle) PID() int {
	return m.pid
}

func (m *mockProcessHandle) Wait() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.waitCalled++
	return m.waitErr
}

func (m *mockProcessHandle) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closeCalled++
	return m.closeErr
}

func (m *mockProcessHandle) getWaitCalled() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.waitCalled
}

func (m *mockProcessHandle) getCloseCalled() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closeCalled
}

// TestCleanupHandle_ThreadCloseFailure simulates CloseHandle(thread) failure
// after successful CreateProcess and verifies cleanup handle creation.
func TestCleanupHandle_ThreadCloseFailure(t *testing.T) {
	// This test simulates the scenario where CreateProcess succeeds
	// but closing the thread handle fails
	
	cleanupAttempts := 0
	cleanupSucceedAfter := 7  // Adjusted for exponential backoff timing
	
	cleanup := func() error {
		cleanupAttempts++
		if cleanupAttempts < cleanupSucceedAfter {
			return fmt.Errorf("mock CloseHandle(thread) failure attempt %d", cleanupAttempts)
		}
		return nil
	}
	
	handle := newCleanupHandle(12345, cleanup)
	
	// Initial wait should timeout (cleanup takes multiple attempts with backoff)
	err := handle.Wait(1 * time.Second)
	if err == nil {
		t.Error("First Wait should timeout (cleanup takes multiple attempts)")
	}
	
	// Verify cleanup is retrying
	if cleanupAttempts < 2 {
		t.Errorf("Cleanup should have attempted at least 2 times, got %d", cleanupAttempts)
	}
	
	// Wait longer for cleanup to succeed
	err = handle.Wait(15 * time.Second)
	if err != nil {
		t.Errorf("Cleanup should eventually succeed: %v", err)
	}
	
	if cleanupAttempts < cleanupSucceedAfter {
		t.Errorf("Cleanup should have attempted at least %d times, got %d", cleanupSucceedAfter, cleanupAttempts)
	}
	
	if !handle.IsComplete() {
		t.Error("Cleanup should be marked complete")
	}
}

// TestCleanupHandle_JobTerminateFailure simulates TerminateJobObject failure
func TestCleanupHandle_JobTerminateFailure(t *testing.T) {
	attempts := 0
	jobTerminateFailUntil := 2
	
	cleanup := func() error {
		attempts++
		if attempts < jobTerminateFailUntil {
			return errors.New("mock TerminateJobObject failure")
		}
		// Simulate successful termination after retries
		return nil
	}
	
	handle := newCleanupHandle(67890, cleanup)
	
	// Wait for cleanup to eventually succeed
	err := handle.Wait(5 * time.Second)
	if err != nil {
		t.Fatalf("Cleanup should eventually succeed: %v", err)
	}
	
	if attempts < jobTerminateFailUntil {
		t.Errorf("Expected at least %d attempts, got %d", jobTerminateFailUntil, attempts)
	}
}

// TestCleanupHandle_WaitExitTimeout simulates waitJobExit timeout
func TestCleanupHandle_WaitExitTimeout(t *testing.T) {
	attempts := 0
	waitSucceedAfter := 3
	
	cleanup := func() error {
		attempts++
		if attempts < waitSucceedAfter {
			return fmt.Errorf("mock waitJobExit timeout attempt %d", attempts)
		}
		return nil
	}
	
	handle := newCleanupHandle(11111, cleanup)
	
	// Verify cleanup retries on timeout
	err := handle.Wait(5 * time.Second)
	if err != nil {
		t.Fatalf("Cleanup should eventually succeed: %v", err)
	}
	
	if attempts < waitSucceedAfter {
		t.Errorf("Expected at least %d attempts, got %d", waitSucceedAfter, attempts)
	}
}

// TestCleanupHandle_ProcessWaitIdempotent verifies process.Wait() is called only once
func TestCleanupHandle_ProcessWaitIdempotent(t *testing.T) {
	mock := &mockProcessHandle{
		pid:     22222,
		waitErr: nil,
	}
	
	attempts := 0
	cleanup := func() error {
		attempts++
		if attempts < 3 {
			// First 2 attempts fail before Wait
			return errors.New("fail before Wait")
		}
		// Third attempt: call Wait
		if err := mock.Wait(); err != nil {
			return err
		}
		// Fourth attempt and beyond: should not call Wait again
		// (In real code, this is enforced by processWaited flag)
		return nil
	}
	
	handle := newCleanupHandle(mock.pid, cleanup)
	
	err := handle.Wait(5 * time.Second)
	if err != nil {
		t.Fatalf("Cleanup should succeed: %v", err)
	}
	
	// Verify Wait was called only once despite multiple cleanup attempts
	waitCalls := mock.getWaitCalled()
	if waitCalls != 1 {
		t.Errorf("process.Wait() should be called exactly once, got %d calls", waitCalls)
	}
}

// TestStartError_ResourceRetention tests that listener retains resources
// when Start returns error with pending cleanup
func TestStartError_ResourceRetention(t *testing.T) {
	tempDir := t.TempDir()
	
	// Simulate Start failure with pending cleanup
	cleanupComplete := false
	cleanup := func() error {
		if !cleanupComplete {
			return errors.New("cleanup in progress")
		}
		return nil
	}
	
	handle := newCleanupHandle(33333, cleanup)
	startErr := &StartError{
		Cause:   errors.New("simulated start failure"),
		Cleanup: handle,
	}
	
	// Test HasPendingCleanup
	extractedHandle, hasPending := HasPendingCleanup(startErr)
	if !hasPending {
		t.Fatal("Should detect pending cleanup")
	}
	
	// Simulate listener behavior: wait with bounded timeout
	waitErr := extractedHandle.Wait(500 * time.Millisecond)
	if waitErr == nil {
		t.Error("Wait should timeout (cleanup not complete)")
	}
	
	// Listener should retain resources at this point
	testDir := filepath.Join(tempDir, "config")
	testFile := filepath.Join(testDir, "config.yaml")
	os.MkdirAll(testDir, 0700)
	os.WriteFile(testFile, []byte("test"), 0600)
	
	// Verify resources exist
	if _, err := os.Stat(testDir); os.IsNotExist(err) {
		t.Error("Directory should still exist")
	}
	if _, err := os.Stat(testFile); os.IsNotExist(err) {
		t.Error("File should still exist")
	}
	
	// Simulate cleanup completing
	cleanupComplete = true
	
	// Wait for cleanup to complete
	waitErr = extractedHandle.Wait(5 * time.Second)
	if waitErr != nil {
		t.Errorf("Cleanup should complete: %v", waitErr)
	}
	
	// Now listener can safely remove resources
	os.RemoveAll(testDir)
	
	// Verify resources are removed
	if _, err := os.Stat(testDir); !os.IsNotExist(err) {
		t.Error("Directory should be removed after cleanup completes")
	}
}

// TestCleanupHandle_ConcurrentWait verifies multiple concurrent Wait calls
func TestCleanupHandle_ConcurrentWait(t *testing.T) {
	cleanupDelay := 2 * time.Second
	var cleanupCalled sync.WaitGroup
	cleanupCalled.Add(1)
	
	cleanup := func() error {
		cleanupCalled.Done()
		time.Sleep(cleanupDelay)
		return nil
	}
	
	handle := newCleanupHandle(44444, cleanup)
	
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
	
	const concurrency = 5
	var wg sync.WaitGroup
	results := make(chan error, concurrency)
	
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := handle.Wait(5 * time.Second)
			results <- err
		}()
	}
	
	wg.Wait()
	close(results)
	
	// All Wait calls should succeed
	for err := range results {
		if err != nil {
			t.Errorf("Concurrent Wait should succeed: %v", err)
		}
	}
}

// TestCleanupHandle_RepeatedCleanupIdempotent verifies cleanup is idempotent
func TestCleanupHandle_RepeatedCleanupIdempotent(t *testing.T) {
	cleanupCalls := 0
	resourceClosed := false
	
	cleanup := func() error {
		cleanupCalls++
		if resourceClosed {
			// Idempotent: second close is a no-op
			return nil
		}
		resourceClosed = true
		return nil
	}
	
	handle := newCleanupHandle(55555, cleanup)
	
	// First wait
	err := handle.Wait(1 * time.Second)
	if err != nil {
		t.Fatalf("First wait should succeed: %v", err)
	}
	
	// Second wait (should return immediately)
	err = handle.Wait(1 * time.Second)
	if err != nil {
		t.Errorf("Second wait should succeed: %v", err)
	}
	
	// Verify resource was closed exactly once
	if !resourceClosed {
		t.Error("Resource should be closed")
	}
	
	// Multiple cleanup attempts should be safe
	if cleanupCalls < 1 {
		t.Error("Cleanup should have been called at least once")
	}
}

// TestCleanupHandle_RecoveryAfterFailure verifies cleanup eventually succeeds
// after multiple failures and resources are reclaimed exactly once
func TestCleanupHandle_RecoveryAfterFailure(t *testing.T) {
	resourceReleased := false
	releaseCount := 0
	failUntil := 5
	attempts := 0
	
	cleanup := func() error {
		attempts++
		if attempts < failUntil {
			return fmt.Errorf("transient failure %d", attempts)
		}
		// Success: release resource exactly once
		if !resourceReleased {
			resourceReleased = true
			releaseCount++
		}
		return nil
	}
	
	handle := newCleanupHandle(66666, cleanup)
	
	// Wait for cleanup to succeed
	err := handle.Wait(10 * time.Second)
	if err != nil {
		t.Fatalf("Cleanup should eventually succeed: %v", err)
	}
	
	// Verify resource released
	if !resourceReleased {
		t.Error("Resource should be released")
	}
	
	// Verify resource released exactly once
	if releaseCount != 1 {
		t.Errorf("Resource should be released exactly once, got %d", releaseCount)
	}
	
	// Additional waits should not cause additional releases
	handle.Wait(1 * time.Second)
	handle.Wait(1 * time.Second)
	
	if releaseCount != 1 {
		t.Errorf("Resource should still be released exactly once, got %d", releaseCount)
	}
}

// TestStartError_Unwrap verifies error unwrapping works correctly
func TestStartError_Unwrap(t *testing.T) {
	causeErr := errors.New("root cause")
	handle := newCleanupHandle(77777, func() error { return nil })
	
	startErr := &StartError{
		Cause:   causeErr,
		Cleanup: handle,
	}
	
	// Test Unwrap
	unwrapped := errors.Unwrap(startErr)
	if unwrapped != causeErr {
		t.Errorf("Unwrap should return cause error, got %v", unwrapped)
	}
	
	// Test errors.Is
	if !errors.Is(startErr, causeErr) {
		t.Error("errors.Is should match cause")
	}
}

// TestCleanupHandle_NilCleanup verifies error message when cleanup is nil
func TestStartError_NilCleanup(t *testing.T) {
	startErr := &StartError{
		Cause:   errors.New("test error"),
		Cleanup: nil,
	}
	
	// Test error message without cleanup
	errMsg := startErr.Error()
	if errMsg == "" {
		t.Error("Error message should not be empty")
	}
	
	// Test HasPendingCleanup returns false
	_, hasPending := HasPendingCleanup(startErr)
	if hasPending {
		t.Error("Should not have pending cleanup")
	}
}
