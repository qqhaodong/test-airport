package kernel

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type stopTestProcess struct {
	pid        int
	killCalls  int
	closeCalls int
	closeErr   error
}

func (p *stopTestProcess) PID() int    { return p.pid }
func (p *stopTestProcess) Wait() error { return nil }
func (p *stopTestProcess) Kill() error {
	p.killCalls++
	return nil
}
func (p *stopTestProcess) Close() error {
	p.closeCalls++
	if p.closeErr != nil {
		err := p.closeErr
		p.closeErr = nil
		return err
	}
	return nil
}

type stopTestJobOperations struct {
	mu             sync.Mutex
	groupCalls     int
	killGroupCalls int
	waitCalls      int
	closeCalls     int
	closeErr       error
	groupStarted   chan struct{}
	releaseGroup   chan struct{}
	closeCompleted chan struct{}
}

func (ops *stopTestJobOperations) GroupAlive(uintptr) (bool, error) {
	ops.mu.Lock()
	ops.groupCalls++
	ops.mu.Unlock()
	if ops.groupStarted != nil {
		select {
		case ops.groupStarted <- struct{}{}:
		default:
		}
		<-ops.releaseGroup
	}
	return false, nil
}

func (ops *stopTestJobOperations) KillGroup(uintptr, childProcess) error {
	ops.mu.Lock()
	ops.killGroupCalls++
	ops.mu.Unlock()
	return nil
}

func (ops *stopTestJobOperations) WaitExit(uintptr, time.Duration) error {
	ops.mu.Lock()
	ops.waitCalls++
	ops.mu.Unlock()
	return nil
}

func (ops *stopTestJobOperations) Close(uintptr) error {
	ops.mu.Lock()
	ops.closeCalls++
	err := ops.closeErr
	ops.closeErr = nil
	ops.mu.Unlock()
	if ops.closeCompleted != nil {
		select {
		case ops.closeCompleted <- struct{}{}:
		default:
		}
	}
	return err
}

func newStopTestProcess(process *stopTestProcess, jobs *stopTestJobOperations) *Process {
	done := make(chan struct{})
	close(done)
	return &Process{
		pid:       process.pid,
		process:   process,
		jobHandle: 0x5151,
		jobOps:    jobs,
		done:      done,
	}
}

func TestStopRetriesJobHandleCloseWithoutRepeatingProcessOperations(t *testing.T) {
	closeErr := errors.New("Job CloseHandle failed")
	process := &stopTestProcess{pid: 42}
	jobs := &stopTestJobOperations{closeErr: closeErr}
	managed := newStopTestProcess(process, jobs)

	if err := managed.Stop(context.Background(), 0); !errors.Is(err, closeErr) {
		t.Fatalf("first Stop error = %v, want %v", err, closeErr)
	}
	if managed.jobHandle == 0 {
		t.Fatal("failed Job close must retain the handle owner")
	}
	if process.closeCalls != 0 {
		t.Fatalf("process handle closed while Job handle remains owned: %d", process.closeCalls)
	}

	if err := managed.Stop(context.Background(), 0); err != nil {
		t.Fatalf("Stop retry: %v", err)
	}
	if managed.jobHandle != 0 || process.closeCalls != 1 {
		t.Fatalf("successful retry must close each remaining handle once: job=%x process closes=%d", managed.jobHandle, process.closeCalls)
	}
	if process.killCalls != 0 {
		t.Fatalf("confirmed-exited process was terminated %d times", process.killCalls)
	}
}

func TestStopRetriesProcessHandleCloseAfterJobCloseSucceeded(t *testing.T) {
	closeErr := errors.New("process CloseHandle failed")
	process := &stopTestProcess{pid: 43, closeErr: closeErr}
	jobs := &stopTestJobOperations{}
	managed := newStopTestProcess(process, jobs)

	if err := managed.Stop(context.Background(), 0); !errors.Is(err, closeErr) {
		t.Fatalf("first Stop error = %v, want %v", err, closeErr)
	}
	if managed.jobHandle != 0 {
		t.Fatalf("successfully closed Job handle was retained: %x", managed.jobHandle)
	}
	if process.closeCalls != 1 {
		t.Fatalf("first process close calls = %d, want 1", process.closeCalls)
	}

	if err := managed.Stop(context.Background(), 0); err != nil {
		t.Fatalf("Stop retry: %v", err)
	}
	if process.closeCalls != 2 || process.killCalls != 0 {
		t.Fatalf("process close retry repeated another lifecycle step: %+v", process)
	}
	if jobs.closeCalls != 1 {
		t.Fatalf("already-closed Job was closed %d times", jobs.closeCalls)
	}
}

func TestParentJobQueryCannotRaceJobClose(t *testing.T) {
	process := &stopTestProcess{pid: 44}
	jobs := &stopTestJobOperations{
		groupStarted:   make(chan struct{}, 1),
		releaseGroup:   make(chan struct{}),
		closeCompleted: make(chan struct{}, 1),
	}
	managed := newStopTestProcess(process, jobs)

	queryDone := make(chan error, 1)
	go func() {
		_, err := managed.groupAlive()
		queryDone <- err
	}()
	<-jobs.groupStarted

	closeDone := make(chan error, 1)
	go func() {
		closeDone <- managed.closeJobHandle()
	}()
	select {
	case <-jobs.closeCompleted:
		t.Fatal("Job handle closed while parent monitor was querying it")
	case <-time.After(20 * time.Millisecond):
	}

	close(jobs.releaseGroup)
	if err := <-queryDone; err != nil {
		t.Fatalf("parent monitor query: %v", err)
	}
	if err := <-closeDone; err != nil {
		t.Fatalf("close Job handle: %v", err)
	}
	if managed.jobHandle != 0 {
		t.Fatalf("closed Job handle was not cleared: %x", managed.jobHandle)
	}
}
