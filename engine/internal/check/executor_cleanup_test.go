package check

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"ipcheck/engine/internal/probe"
)

type cleanupResultListener struct {
	endpoint Endpoint
	openErr  error
	cleanup  func() error
}

func (l cleanupResultListener) Open(context.Context, NodeRef) (Endpoint, func() error, error) {
	return l.endpoint, l.cleanup, l.openErr
}

func TestExecutorReportsCleanupFailureAfterRetrying(t *testing.T) {
	calls := 0
	cleanupErr := errors.New("process stop failed")
	recovered := make(chan struct{})
	executor := NewExecutor(cleanupResultListener{
		endpoint: Endpoint{Kind: "unknown"},
		cleanup: func() error {
			calls++
			if calls == 1 {
				return cleanupErr
			}
			close(recovered)
			return nil
		},
	}, Targets{})

	result := executor.Run(context.Background(), NodeRef{ID: "cleanup-error"}, FullOptions())
	if !strings.Contains(result.Error, "listener cleanup failed") || !strings.Contains(result.Error, cleanupErr.Error()) {
		t.Fatalf("cleanup error was not surfaced in result: %+v", result)
	}
	if result.Status != "error" {
		t.Fatalf("cleanup failure status = %q, want error", result.Status)
	}
	select {
	case <-recovered:
	case <-time.After(3 * time.Second):
		t.Fatal("cleanup owner did not retry after Run returned")
	}
	if calls != 2 {
		t.Fatalf("cleanup calls = %d, want first attempt plus successful retry", calls)
	}
}

func TestExecutorRetriesCleanupReturnedWithOpenError(t *testing.T) {
	openErr := errors.New("readiness failed")
	cleanupErr := errors.New("stop still failing")
	calls := 0
	recovered := make(chan struct{})
	executor := NewExecutor(cleanupResultListener{
		openErr: openErr,
		cleanup: func() error {
			calls++
			if calls > 1 {
				close(recovered)
				return nil
			}
			return cleanupErr
		},
	}, Targets{
		Latency: probe.Endpoint{Name: "unused", URL: "https://unused.invalid"},
	})

	result := executor.Run(context.Background(), NodeRef{ID: "open-error-cleanup"}, FullOptions())
	if !strings.Contains(result.Error, openErr.Error()) || !strings.Contains(result.Error, cleanupErr.Error()) {
		t.Fatalf("open and cleanup errors must both be reported: %+v", result)
	}
	select {
	case <-recovered:
	case <-time.After(3 * time.Second):
		t.Fatal("readiness-failure cleanup was not retried")
	}
}

func TestRetryListenerCleanupContinuesUntilCleanupSucceeds(t *testing.T) {
	// The former bounded contract stopped after five total calls. Cleanup
	// ownership is retained until success, so the sixth call must still happen.
	const failedAttempts = 5
	permanentErr := errors.New("cleanup remains unavailable")
	var calls atomic.Int32
	succeeded := make(chan struct{})
	delays := make(chan time.Duration, failedAttempts)

	err := retryListenerCleanupWithSleep(func() error {
		if calls.Add(1) <= failedAttempts {
			return permanentErr
		}
		close(succeeded)
		return nil
	}, func(delay time.Duration) {
		delays <- delay
		time.Sleep(time.Millisecond)
	})
	if !errors.Is(err, permanentErr) {
		t.Fatalf("initial cleanup error = %v, want %v", err, permanentErr)
	}

	select {
	case <-succeeded:
	case <-time.After(2 * time.Second):
		t.Fatalf("cleanup retry owner stopped before success; calls=%d", calls.Load())
	}
	if got := calls.Load(); got != failedAttempts+1 {
		t.Fatalf("cleanup calls = %d, want %d", got, failedAttempts+1)
	}
	for i, want := range []time.Duration{250 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second} {
		select {
		case got := <-delays:
			if got != want {
				t.Fatalf("cleanup backoff[%d] = %s, want %s", i, got, want)
			}
		default:
			t.Fatalf("missing cleanup backoff[%d]", i)
		}
	}
}
