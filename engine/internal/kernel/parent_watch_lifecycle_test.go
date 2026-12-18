package kernel

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestParentWatchContinuesAfterRootWaitUntilJobIsEmpty(t *testing.T) {
	rootDone := make(chan struct{})
	watchCtx, cancelWatch := context.WithCancel(context.Background())
	defer cancelWatch()

	var checks atomic.Int32
	jobEmpty := func() (bool, error) {
		switch checks.Add(1) {
		case 1:
			return false, nil
		case 2:
			return false, nil
		default:
			return true, nil
		}
	}
	watchExited := make(chan struct{})
	go func() {
		stopParentWatchAfterJobExit(watchCtx, rootDone, jobEmpty, cancelWatch)
		close(watchExited)
	}()

	close(rootDone)
	select {
	case <-watchExited:
	case <-time.After(time.Second):
		t.Fatal("watch should stop after the Job becomes empty")
	}
	if got := checks.Load(); got < 3 {
		t.Fatalf("job emptiness checks = %d, want root exit plus descendant checks", got)
	}
}

func TestParentWatchRetainsMonitoringWhenJobQueryFails(t *testing.T) {
	rootDone := make(chan struct{})
	watchCtx, cancelWatch := context.WithCancel(context.Background())
	defer cancelWatch()
	close(rootDone)
	queryErr := errors.New("Job query denied")
	checks := 0
	watchExited := make(chan struct{})
	go func() {
		stopParentWatchAfterJobExit(watchCtx, rootDone, func() (bool, error) {
			checks++
			if checks == 1 {
				return false, queryErr
			}
			return true, nil
		}, cancelWatch)
		close(watchExited)
	}()
	select {
	case <-watchExited:
	case <-time.After(time.Second):
		t.Fatal("watch should eventually stop after a successful empty query")
	}
	if checks < 2 {
		t.Fatalf("query failures must not be interpreted as an empty Job, checks=%d", checks)
	}
}
