package kernel

import (
	"errors"
	"testing"
)

func TestListenerCleanupRetainsResourcesUntilStopCanBeRetried(t *testing.T) {
	stopErr := errors.New("stop failed")
	stopCalls, closeLogCalls, removeDirCalls, releasePortCalls := 0, 0, 0, 0
	cleanup := newListenerCleanup(
		func() error {
			stopCalls++
			if stopCalls == 1 {
				return stopErr
			}
			return nil
		},
		func() error { closeLogCalls++; return nil },
		func() error { removeDirCalls++; return nil },
		func() error { releasePortCalls++; return nil },
	)

	if err := cleanup.Run(); !errors.Is(err, stopErr) {
		t.Fatalf("first cleanup error = %v, want %v", err, stopErr)
	}
	if closeLogCalls != 0 || removeDirCalls != 0 || releasePortCalls != 0 {
		t.Fatalf("resources were released while process stop failed: log=%d dir=%d port=%d",
			closeLogCalls, removeDirCalls, releasePortCalls)
	}

	if err := cleanup.Run(); err != nil {
		t.Fatalf("cleanup retry: %v", err)
	}
	if err := cleanup.Run(); err != nil {
		t.Fatalf("cleanup after completion: %v", err)
	}
	if stopCalls != 2 || closeLogCalls != 1 || removeDirCalls != 1 || releasePortCalls != 1 {
		t.Fatalf("cleanup steps were not safely retried exactly once: stop=%d log=%d dir=%d port=%d",
			stopCalls, closeLogCalls, removeDirCalls, releasePortCalls)
	}
}

func TestListenerCleanupReportsCloseAndDirectoryErrorsIndependently(t *testing.T) {
	closeErr := errors.New("log close failed")
	removeErr := errors.New("directory removal failed")
	closeLogCalls, removeDirCalls, releasePortCalls := 0, 0, 0
	removeFails, closeFails := true, true
	cleanup := newListenerCleanup(
		func() error { return nil },
		func() error {
			closeLogCalls++
			if closeFails {
				closeFails = false
				return closeErr
			}
			return nil
		},
		func() error {
			removeDirCalls++
			if removeFails {
				return removeErr
			}
			return nil
		},
		func() error { releasePortCalls++; return nil },
	)

	firstErr := cleanup.Run()
	if !errors.Is(firstErr, closeErr) || !errors.Is(firstErr, removeErr) {
		t.Fatalf("cleanup error = %v, want both close and directory failures", firstErr)
	}
	if releasePortCalls != 1 {
		t.Fatalf("port should be released after process stop, even when directory removal fails; calls=%d", releasePortCalls)
	}

	removeFails = false
	secondErr := cleanup.Run()
	if secondErr != nil {
		t.Fatalf("cleanup retry should succeed after transient errors, got %v", secondErr)
	}
	if err := cleanup.Run(); err != nil {
		t.Fatalf("completed cleanup must stay successful, got %v", err)
	}
	if closeLogCalls != 2 || removeDirCalls != 2 || releasePortCalls != 1 {
		t.Fatalf("cleanup retry repeated a completed step: log=%d dir=%d port=%d",
			closeLogCalls, removeDirCalls, releasePortCalls)
	}
}
