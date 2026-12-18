//go:build windows || darwin

package kernel

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// CleanupHandle represents ongoing cleanup of a failed process start.
// It allows the caller to wait for cleanup completion or continue holding
// ownership of resources (port, directory, logs) until cleanup succeeds.
//
// Cleanup continues in the background indefinitely until it succeeds.
// Resources must not be released until cleanup is confirmed complete.
type CleanupHandle struct {
	pid      int           // Process PID for logging
	done     chan struct{} // Closed when cleanup completes successfully
	mu       sync.Mutex
	complete bool
	lastErr  error
}

// newCleanupHandle creates a cleanup handle and starts background cleanup.
// The cleanup function will be retried indefinitely with exponential backoff
// until it succeeds.
func newCleanupHandle(pid int, cleanup func() error) *CleanupHandle {
	h := &CleanupHandle{
		pid:  pid,
		done: make(chan struct{}),
	}

	go func() {
		delay := 100 * time.Millisecond
		attempt := 1

		for {
			err := cleanup()
			if err == nil {
				// Success
				h.mu.Lock()
				h.complete = true
				h.mu.Unlock()
				close(h.done)
				return
			}

			// Log failures periodically
			if attempt == 1 || attempt%10 == 0 {
				fmt.Fprintf(os.Stderr, "[kernel] 清理重试 #%d 失败 (PID %d): %v\n", attempt, pid, err)
			}

			h.mu.Lock()
			h.lastErr = err
			h.mu.Unlock()

			// Exponential backoff
			time.Sleep(delay)
			if delay < 5*time.Second {
				delay *= 2
				if delay > 5*time.Second {
					delay = 5 * time.Second
				}
			}

			attempt++
		}
	}()

	return h
}

// Wait waits for cleanup to complete, up to the specified timeout.
// Returns nil if cleanup completed successfully.
// Returns error if timeout expires before cleanup completes.
func (h *CleanupHandle) Wait(timeout time.Duration) error {
	select {
	case <-h.done:
		return nil
	case <-time.After(timeout):
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.complete {
			return nil
		}
		return fmt.Errorf("清理未在 %v 内完成 (PID %d, 最后错误: %v)", timeout, h.pid, h.lastErr)
	}
}

// IsComplete returns true if cleanup has completed successfully.
func (h *CleanupHandle) IsComplete() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.complete
}

// PID returns the process PID being cleaned up.
func (h *CleanupHandle) PID() int {
	return h.pid
}
