package kernel

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

type childProcess interface {
	PID() int
	Wait() error
	Kill() error
	Close() error
}

type guardedChildProcess interface {
	stop(ctx context.Context, grace time.Duration) error
}

type processHandleOps interface {
	Wait(handle uintptr) error
	Terminate(handle uintptr) error
	Close(handle uintptr) error
}

type jobOperations interface {
	GroupAlive(handle uintptr) (bool, error)
	KillGroup(handle uintptr, process childProcess) error
	WaitExit(handle uintptr, timeout time.Duration) error
	Close(handle uintptr) error
}

func joinCleanupCloseError(primary error, operation string, closeErr error) error {
	if closeErr == nil {
		return primary
	}
	return errors.Join(primary, fmt.Errorf("%s: %w", operation, closeErr))
}

func closeOwnedResourcesAfterSetupFailure(cause error, cleanup func() error) (func() error, error) {
	if cleanup == nil {
		return nil, cause
	}
	return cleanup, joinCleanupCloseError(cause, "close owned resources after setup failure", cleanup())
}

// retainCleanupOwner attempts cleanup indefinitely in the background.
// Ownership is never abandoned - cleanup continues until it succeeds.
// This ensures resources are not released while the process may still be alive.
//
// Retries with exponential backoff (100ms to 5s), reporting failures periodically.
func retainCleanupOwner(cleanup func() error, report func(attempt int, err error)) {
	go func() {
		delay := 100 * time.Millisecond

		for attempt := 1; ; attempt++ {
			// Attempt cleanup
			if err := cleanup(); err == nil {
				// Success - ownership released
				return
			} else if report != nil {
				// Report failure (periodically to avoid spam)
				if attempt == 1 || attempt%10 == 0 {
					report(attempt, err)
				}
			}

			// Exponential backoff
			time.Sleep(delay)
			if delay < 5*time.Second {
				delay *= 2
				if delay > 5*time.Second {
					delay = 5 * time.Second
				}
			}
		}
	}()
}

// handleProcess owns the exact process handle returned by process creation.
// Wait, Kill, and Close all operate on this handle; none reopens the PID.
type handleProcess struct {
	pid    int
	handle uintptr
	ops    processHandleOps

	mu       sync.Mutex
	waitOnce sync.Once
	waited   bool
	waitErr  error
	closed   bool
}

func newHandleProcess(pid int, handle uintptr, ops processHandleOps) (*handleProcess, error) {
	if pid <= 0 {
		return nil, fmt.Errorf("kernel: invalid process PID %d", pid)
	}
	if handle == 0 {
		return nil, errors.New("kernel: invalid process handle")
	}
	if ops == nil {
		return nil, errors.New("kernel: nil process handle operations")
	}
	return &handleProcess{pid: pid, handle: handle, ops: ops}, nil
}

func (p *handleProcess) PID() int {
	return p.pid
}

func (p *handleProcess) Wait() error {
	p.waitOnce.Do(func() {
		p.mu.Lock()
		if p.closed {
			p.waitErr = errors.New("kernel: wait on closed process handle")
			p.waited = true
			p.mu.Unlock()
			return
		}
		handle := p.handle
		p.mu.Unlock()

		err := p.ops.Wait(handle)
		p.mu.Lock()
		p.waitErr = err
		p.waited = true
		p.mu.Unlock()
	})

	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waitErr
}

func (p *handleProcess) Kill() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("kernel: terminate on closed process handle")
	}
	return p.ops.Terminate(p.handle)
}

func (p *handleProcess) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	if !p.waited {
		return errors.New("kernel: cannot close process handle before Wait completes")
	}
	if err := p.ops.Close(p.handle); err != nil {
		return err
	}
	p.closed = true
	return nil
}

type listenerCleanup struct {
	mu sync.Mutex

	stop        func() error
	closeLog    func() error
	removeDir   func() error
	releasePort func() error

	stopped      bool
	logClosed    bool
	dirRemoved   bool
	portReleased bool
}

func stopParentWatchAfterJobExit(
	ctx context.Context,
	rootDone <-chan struct{},
	jobEmpty func() (bool, error),
	cancel context.CancelFunc,
) {
	select {
	case <-ctx.Done():
		return
	case <-rootDone:
	}

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		empty, err := jobEmpty()
		if err == nil && empty {
			cancel()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func newListenerCleanup(stop, closeLog, removeDir, releasePort func() error) *listenerCleanup {
	return &listenerCleanup{
		stop:        stop,
		closeLog:    closeLog,
		removeDir:   removeDir,
		releasePort: releasePort,
	}
}

func (c *listenerCleanup) Run() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if !c.stopped && c.stop != nil {
		if err := c.stop(); err != nil {
			return fmt.Errorf("stop listener process: %w", err)
		}
		c.stopped = true
	} else {
		c.stopped = true
	}

	var cleanupErr error
	if !c.logClosed {
		if c.closeLog != nil {
			if err := c.closeLog(); err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("close listener log: %w", err))
			} else {
				c.logClosed = true
			}
		} else {
			c.logClosed = true
		}
	}

	if !c.dirRemoved && c.removeDir != nil {
		if err := c.removeDir(); err != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("remove listener directory: %w", err))
		} else {
			c.dirRemoved = true
		}
	} else {
		c.dirRemoved = true
	}
	if !c.portReleased && c.releasePort != nil {
		if err := c.releasePort(); err != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("release listener port: %w", err))
		} else {
			c.portReleased = true
		}
	} else {
		c.portReleased = true
	}
	return cleanupErr
}
