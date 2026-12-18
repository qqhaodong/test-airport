package kernel

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type recordingProcessHandleOps struct {
	waitHandle      uintptr
	terminateHandle uintptr
	closeHandle     uintptr
	waitCalls       int
	terminateCalls  int
	closeCalls      int
	waitErr         error
	terminateErr    error
	closeErr        error
}

func (o *recordingProcessHandleOps) Wait(handle uintptr) error {
	o.waitHandle = handle
	o.waitCalls++
	return o.waitErr
}

func (o *recordingProcessHandleOps) Terminate(handle uintptr) error {
	o.terminateHandle = handle
	o.terminateCalls++
	return o.terminateErr
}

func (o *recordingProcessHandleOps) Close(handle uintptr) error {
	o.closeHandle = handle
	o.closeCalls++
	return o.closeErr
}

func TestHandleProcessUsesCreationHandleForWaitTerminateAndClose(t *testing.T) {
	const (
		pid    = 42017
		handle = uintptr(0x5a5a)
	)
	ops := &recordingProcessHandleOps{}
	process, err := newHandleProcess(pid, handle, ops)
	if err != nil {
		t.Fatalf("newHandleProcess: %v", err)
	}

	if got := process.PID(); got != pid {
		t.Fatalf("PID() = %d, want %d", got, pid)
	}
	if err := process.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if err := process.Kill(); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if err := process.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := process.Close(); err != nil {
		t.Fatalf("repeated Close: %v", err)
	}

	if ops.waitHandle != handle || ops.terminateHandle != handle || ops.closeHandle != handle {
		t.Fatalf("operations did not use the creation handle %x: %+v", handle, ops)
	}
	if ops.waitCalls != 1 || ops.terminateCalls != 1 || ops.closeCalls != 1 {
		t.Fatalf("operations were not called once: %+v", ops)
	}
}

func TestHandleProcessWaitRunsOnceAndCloseFailureCanRetry(t *testing.T) {
	const handle = uintptr(0x6b6b)
	closeErr := errors.New("close failed")
	ops := &recordingProcessHandleOps{closeErr: closeErr}
	process, err := newHandleProcess(42018, handle, ops)
	if err != nil {
		t.Fatalf("newHandleProcess: %v", err)
	}

	if err := process.Wait(); err != nil {
		t.Fatalf("first Wait: %v", err)
	}
	if err := process.Wait(); err != nil {
		t.Fatalf("second Wait: %v", err)
	}
	if got := ops.waitHandle; got != handle {
		t.Fatalf("Wait used handle %x, want %x", got, handle)
	}

	if err := process.Close(); !errors.Is(err, closeErr) {
		t.Fatalf("Close error = %v, want %v", err, closeErr)
	}
	ops.closeErr = nil
	if err := process.Close(); err != nil {
		t.Fatalf("Close retry: %v", err)
	}
	if err := process.Close(); err != nil {
		t.Fatalf("repeated Close after success: %v", err)
	}

	if got := ops.closeHandle; got != handle {
		t.Fatalf("Close used handle %x, want %x", got, handle)
	}
	if ops.waitCalls != 1 || ops.terminateCalls != 0 || ops.closeCalls != 2 {
		t.Fatalf("Wait must run once and failed Close must be retried: %+v", ops)
	}
	if ops.waitHandle != handle || ops.closeHandle != handle {
		t.Fatalf("process operations did not retain the creation handle: %+v", ops)
	}
}

func TestCloseOwnedResourcesAfterSetupFailureRetainsRetryOwner(t *testing.T) {
	setupErr := errors.New("stdio setup failed")
	closeErr := errors.New("duplicate handle close failed")
	calls := 0

	retry, err := closeOwnedResourcesAfterSetupFailure(setupErr, func() error {
		calls++
		if calls == 1 {
			return closeErr
		}
		return nil
	})
	if !errors.Is(err, setupErr) || !errors.Is(err, closeErr) {
		t.Fatalf("setup and first close errors must both be returned: %v", err)
	}
	if retry == nil {
		t.Fatal("failed resource cleanup must retain a retry owner")
	}
	if err := retry(); err != nil {
		t.Fatalf("retry cleanup: %v", err)
	}
	if calls != 2 {
		t.Fatalf("cleanup calls = %d, want initial attempt plus retry", calls)
	}
}

func TestRetainCleanupOwnerRetriesUntilResourcesAreReleased(t *testing.T) {
	var attempts atomic.Int32
	cleaned := make(chan struct{})
	retainCleanupOwner(func() error {
		if attempts.Add(1) < 3 {
			return errors.New("transient close failure")
		}
		close(cleaned)
		return nil
	}, nil)

	select {
	case <-cleaned:
	case <-time.After(2 * time.Second):
		t.Fatal("cleanup owner did not retry until resources were released")
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("cleanup attempts = %d, want 3", got)
	}
}

func TestJoinCleanupCloseErrorPreservesPrimaryFailure(t *testing.T) {
	setupErr := errors.New("Job configuration failed")
	closeErr := errors.New("Job handle close failed")

	err := joinCleanupCloseError(setupErr, "CloseHandle(job)", closeErr)
	if !errors.Is(err, setupErr) {
		t.Fatalf("primary setup error was lost: %v", err)
	}
	if !errors.Is(err, closeErr) {
		t.Fatalf("resource close error was lost: %v", err)
	}
}
