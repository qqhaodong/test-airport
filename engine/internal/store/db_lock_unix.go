//go:build !windows

package store

import (
	"context"
	"fmt"
	"os"
	"sync"
	"syscall"
	"time"
)

// Database file lock for cross-process coordination (Unix).
// Uses flock() which is automatically released on process death.

// acquireDBLock acquires an exclusive lock on the database file for migration.
// Returns a cleanup function that releases the lock.
func acquireDBLock(dbPath string) (func() error, error) {
	lockPath := dbPath + ".lock"

	// Create lock file if it doesn't exist
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("failed to create lock file: %w", err)
	}

	// Acquire exclusive lock using flock
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if err == syscall.EWOULDBLOCK {
			return nil, fmt.Errorf("database is locked by another process")
		}
		return nil, fmt.Errorf("failed to acquire lock: %w", err)
	}

	// Lock acquired - return cleanup function
	// IMPORTANT: Do NOT delete the lock file after unlocking.
	// Deleting creates an inode race: another process may have opened the old
	// file, while new processes create a new file, causing lock splitting.
	// The lock file persists for the lifetime of the database.
	var unlockOnce sync.Once
	var unlockErr error

	cleanup := func() error {
		unlockOnce.Do(func() {
			// Unlock the file
			if err := syscall.Flock(int(f.Fd()), syscall.LOCK_UN); err != nil {
				unlockErr = fmt.Errorf("Flock(LOCK_UN) failed: %w", err)
			}
			// Close file handle
			if closeErr := f.Close(); closeErr != nil {
				fmt.Fprintf(os.Stderr, "warning: failed to close lock file: %v\n", closeErr)
			}
			// DO NOT remove lock file - see comment above
		})
		return unlockErr
	}

	return cleanup, nil
}

// withDBLock executes fn while holding the database lock.
// Retries with exponential backoff if lock is held by another process.
// The cleanup function's error is propagated if fn succeeds but unlock fails.
func withDBLock(ctx context.Context, dbPath string, fn func() error) error {
	maxRetries := 30
	delay := 100 * time.Millisecond

	for attempt := 0; attempt < maxRetries; attempt++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		unlock, err := acquireDBLock(dbPath)
		if err == nil {
			// Lock acquired - execute function
			fnErr := fn()
			// Always attempt to unlock, even if fn failed
			unlockErr := unlock()
			// Return fn error if it failed, otherwise return unlock error
			if fnErr != nil {
				return fnErr
			}
			return unlockErr
		}

		if err.Error() == "database is locked by another process" {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
			delay *= 2
			if delay > 5*time.Second {
				delay = 5 * time.Second
			}
			continue
		}

		return err
	}

	return fmt.Errorf("failed to acquire database lock after %d attempts", maxRetries)
}
