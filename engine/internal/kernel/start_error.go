package kernel

import (
	"errors"
	"fmt"
)

// StartError wraps a start failure that may have ongoing cleanup.
// If Cleanup is non-nil, the caller must either wait for cleanup to complete
// or hold ownership of resources (port, directory, logs) until cleanup succeeds.
type StartError struct {
	Cause   error
	Cleanup *CleanupHandle // nil if cleanup completed or not needed
}

func (e *StartError) Error() string {
	if e.Cleanup != nil {
		return fmt.Sprintf("kernel start failed with pending cleanup (PID %d): %v", e.Cleanup.PID(), e.Cause)
	}
	return fmt.Sprintf("kernel start failed: %v", e.Cause)
}

func (e *StartError) Unwrap() error {
	return e.Cause
}

// HasPendingCleanup returns true if the error has ongoing cleanup.
// Uses errors.As to handle wrapped errors from %w and errors.Join.
func HasPendingCleanup(err error) (*CleanupHandle, bool) {
	var startErr *StartError
	if errors.As(err, &startErr) && startErr.Cleanup != nil {
		return startErr.Cleanup, true
	}
	return nil, false
}
