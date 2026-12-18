//go:build !windows && !darwin

package kernel

import "time"

// CleanupHandle is not used on Unix platforms.
// Process cleanup on Unix is synchronous and always completes.
type CleanupHandle struct{}

func (h *CleanupHandle) Wait(timeout time.Duration) error {
	return nil
}

func (h *CleanupHandle) IsComplete() bool {
	return true
}

func (h *CleanupHandle) PID() int {
	return 0
}
