//go:build windows

package store

import (
	"context"
	"fmt"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Database file lock for cross-process coordination.
// This ensures only one process performs schema migration at a time,
// while allowing crash recovery (lock is released when process dies).

var (
	kernel32        = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx  = kernel32.NewProc("LockFileEx")
	procUnlockFileEx = kernel32.NewProc("UnlockFileEx")
)

const (
	LOCKFILE_EXCLUSIVE_LOCK = 0x00000002
	LOCKFILE_FAIL_IMMEDIATELY = 0x00000001
)

// acquireDBLock acquires an exclusive lock on the database file for migration.
// Returns a cleanup function that releases the lock.
// The lock is automatically released if the process crashes.
func acquireDBLock(dbPath string) (func() error, error) {
	lockPath := dbPath + ".lock"

	// Get current user SID for ACL
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("failed to get current user SID: %w", err)
	}
	sid := user.User.Sid

	// Build owner-only DACL for the lock file
	entry := windows.EXPLICIT_ACCESS{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.SET_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}

	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{entry}, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to build ACL: %w", err)
	}

	// Create SECURITY_DESCRIPTOR with protected owner-only DACL
	var sd windows.SECURITY_DESCRIPTOR
	r1, _, err := procInitializeSecurityDescriptor.Call(
		uintptr(unsafe.Pointer(&sd)),
		uintptr(SECURITY_DESCRIPTOR_REVISION),
	)
	if r1 == 0 {
		return nil, fmt.Errorf("InitializeSecurityDescriptor failed: %w", err)
	}

	r1, _, err = procSetSecurityDescriptorDacl.Call(
		uintptr(unsafe.Pointer(&sd)),
		1, // bDaclPresent = TRUE
		uintptr(unsafe.Pointer(acl)),
		0, // bDaclDefaulted = FALSE
	)
	if r1 == 0 {
		return nil, fmt.Errorf("SetSecurityDescriptorDacl failed: %w", err)
	}

	r1, _, err = procSetSecurityDescriptorOwner.Call(
		uintptr(unsafe.Pointer(&sd)),
		uintptr(unsafe.Pointer(sid)),
		0, // bOwnerDefaulted = FALSE
	)
	if r1 == 0 {
		return nil, fmt.Errorf("SetSecurityDescriptorOwner failed: %w", err)
	}

	// SE_DACL_PROTECTED prevents inheriting from parent directory
	r1, _, err = procSetSecurityDescriptorControl.Call(
		uintptr(unsafe.Pointer(&sd)),
		uintptr(windows.SE_DACL_PROTECTED),
		uintptr(windows.SE_DACL_PROTECTED),
	)
	if r1 == 0 {
		return nil, fmt.Errorf("SetSecurityDescriptorControl failed: %w", err)
	}

	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: &sd,
		InheritHandle:      0,
	}

	// Use CreateFileW with SECURITY_ATTRIBUTES to atomically create the file
	// with the correct ACL. This prevents any time window where the file
	// could have inherited a宽 ACL from the parent directory.
	pathUTF16, err := windows.UTF16PtrFromString(lockPath)
	if err != nil {
		return nil, fmt.Errorf("failed to convert lock path: %w", err)
	}

	handle, err := windows.CreateFile(
		pathUTF16,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0, // No sharing during creation to ensure atomic ACL setting
		&sa,
		windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		// CREATE_NEW failed - file may already exist, open it with shared access
		// to acquire the lock. The file should already have proper ACL from
		// a previous run, or we accept the inherited ACL for this existing file.
		handle, err = windows.CreateFile(
			pathUTF16,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			nil, // No security attributes - accept inherited
			windows.OPEN_EXISTING,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if err != nil {
			// SHARING_VIOLATION means another process is creating the file.
			// Return a specific error that withDBLock will retry.
			if err == windows.ERROR_SHARING_VIOLATION {
				return nil, fmt.Errorf("database lock file is being created by another process")
			}
			return nil, fmt.Errorf("failed to create/open lock file: %w", err)
		}
	}

	// Convert to Windows handle
	h := windows.Handle(handle)

	// Try to acquire exclusive lock with timeout
	overlapped := windows.Overlapped{}
	overlapped.HEvent = 0

	// Lock the entire file (we only need 1 byte)
	var bytesLocked uint32 = 1
	ret, _, err := procLockFileEx.Call(
		uintptr(h),
		LOCKFILE_EXCLUSIVE_LOCK|LOCKFILE_FAIL_IMMEDIATELY,
		0,
		uintptr(bytesLocked),
		0,
		uintptr(unsafe.Pointer(&overlapped)),
	)

	if ret == 0 {
		windows.CloseHandle(handle)
		// Lock failed - another process holds it
		return nil, fmt.Errorf("database is locked by another process")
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
			overlapped := windows.Overlapped{}
			overlapped.HEvent = 0
			ret, _, err := procUnlockFileEx.Call(
				uintptr(h),
				0,
				uintptr(bytesLocked),
				0,
				uintptr(unsafe.Pointer(&overlapped)),
			)
			if ret == 0 {
				unlockErr = fmt.Errorf("UnlockFileEx failed: %v", err)
			}
			// Close file handle - errors are logged but don't fail
			// because the lock is already released
			if closeErr := windows.CloseHandle(h); closeErr != nil {
				// Log but don't fail - lock is already released
				fmt.Fprintf(os.Stderr, "warning: failed to close lock file handle: %v\n", closeErr)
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
	maxRetries := 30 // 30 seconds total with exponential backoff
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

		// Lock failed - check if it's a retryable error
		// "database is locked by another process" means another process holds the lock
		// "database lock file is being created by another process" means another process
		// is creating the lock file (SHARING_VIOLATION during CREATE_NEW/OPEN_EXISTING)
		retryable := err.Error() == "database is locked by another process" ||
			err.Error() == "database lock file is being created by another process"
		if retryable {
			// Wait and retry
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

		// Other error - fail immediately
		return err
	}

	return fmt.Errorf("failed to acquire database lock after %d attempts", maxRetries)
}
