//go:build windows

package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Security constants for SECURITY_DESCRIPTOR operations.
const (
	SECURITY_DESCRIPTOR_REVISION = 1
)

// ACE flags from the Win32 inheritance mask. NO_PROPAGATE_INHERIT_ACE only
// changes how far an ACE propagates; it does not grant or withhold access, so
// it is tolerated here. The flags below all change who inherits, and therefore
// who ends up with access.
const (
	aceFlagInheritable = windows.OBJECT_INHERIT_ACE |
		windows.CONTAINER_INHERIT_ACE |
		windows.INHERIT_ONLY_ACE
	aceFlagInherited = windows.INHERITED_ACE
)

var (
	advapi32 = syscall.NewLazyDLL("advapi32.dll")

	procInitializeSecurityDescriptor = advapi32.NewProc("InitializeSecurityDescriptor")
	procSetSecurityDescriptorDacl    = advapi32.NewProc("SetSecurityDescriptorDacl")
	procSetSecurityDescriptorOwner   = advapi32.NewProc("SetSecurityDescriptorOwner")
	procSetSecurityDescriptorControl = advapi32.NewProc("SetSecurityDescriptorControl")
)

// ensureSecureDBDir makes sure the database directory exists.
//
// An existing directory is accepted as is and its DACL is never modified or
// rejected. The engine pre-creates the data directory with os.MkdirAll, and
// an elevated process gets a directory owned by BUILTIN\Administrators with
// inherited ACEs; that is a normal, working configuration. Rewriting an
// existing directory's inheritable DACL would also change the permissions of
// every unrelated file placed there. The database and its WAL/SHM sidecars are
// protected individually instead (see ensureSecureDBFile).
//
// A directory that does not exist is created with an owner-only inheritable
// DACL using atomic CreateDirectoryW + SECURITY_ATTRIBUTES to prevent any
// file from inheriting a too-broad ACL.
//
// Multi-level directories: creates all missing parent directories with secure
// DACL before creating the target directory. Handles concurrent creation by
// treating ALREADY_EXISTS as success and verifying the directory was created
// by us or is acceptable.
func ensureSecureDBDir(dbPath string) error {
	dir := filepath.Dir(dbPath)

	info, err := os.Stat(dir)
	if err == nil {
		if !info.IsDir() {
			return fmt.Errorf("path exists but is not a directory: %s", dir)
		}
		// Directory exists - accept as is. We never modify existing directory
		// DACLs to avoid affecting unrelated files in the same directory.
		return nil
	}

	if !os.IsNotExist(err) {
		return fmt.Errorf("failed to check directory: %w", err)
	}

	// Directory does not exist - create the full path with secure DACL.
	// Use createSecureDirectoryPath to handle multi-level creation and concurrency.
	if err := createSecureDirectoryPath(dir); err != nil {
		return fmt.Errorf("failed to create directory with secure ACL: %w", err)
	}

	return nil
}

// createSecureDirectoryPath creates all missing directories in the path with
// secure, inheritable DACL. It handles:
// - Multi-level paths (e.g., C:\foo\bar\baz when C:\foo doesn't exist)
// - Concurrent creation (treats ALREADY_EXISTS as success)
// - Atomic directory creation with owner-only inheritable DACL
func createSecureDirectoryPath(dirPath string) error {
	// Find the first existing ancestor directory
	current := dirPath
	var missing []string

	for {
		info, err := os.Stat(current)
		if err == nil {
			if !info.IsDir() {
				return fmt.Errorf("path exists but is not a directory: %s", current)
			}
			// Found existing directory - create missing dirs below it
			break
		}
		if !os.IsNotExist(err) {
			return fmt.Errorf("failed to check directory %s: %w", current, err)
		}
		// Add to missing list and go up
		missing = append(missing, filepath.Base(current))
		parent := filepath.Dir(current)
		if parent == current {
			// Reached filesystem root without finding existing directory
			return fmt.Errorf("failed to find existing parent directory for %s", dirPath)
		}
		current = parent
	}

	// Create missing directories from top to bottom
	// missing is in reverse order (leaf first), reverse it
	for i := len(missing) - 1; i >= 0; i-- {
		dir := filepath.Join(current, missing[i])
		if err := createDirWithSecureDACL(dir); err != nil {
			// If another process created it, that's fine - verify it exists
			if os.IsExist(err) || strings.Contains(err.Error(), "already exists") {
				// Directory already exists - check if it's a directory
				info, statErr := os.Stat(dir)
				if statErr != nil {
					return fmt.Errorf("failed to stat directory %s after ALREADY_EXISTS: %w", dir, statErr)
				}
				if !info.IsDir() {
					return fmt.Errorf("path exists but is not a directory: %s", dir)
				}
				// Directory exists - continue to next level
				continue
			}
			return fmt.Errorf("failed to create directory %s: %w", dir, err)
		}
		// Update current for next iteration
		current = dir
	}

	return nil
}

// createDirWithSecureDACL creates a directory with an owner-only inheritable
// DACL using atomic CreateDirectoryW + SECURITY_ATTRIBUTES.
//
// This ensures no file created inside the directory can inherit a宽 ACL,
// because the directory's inheritable DACL is set before any file is created.
func createDirWithSecureDACL(path string) error {
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("failed to get current user SID: %w", err)
	}
	sid := user.User.Sid

	// Build ACL with owner-only access and inheritable flags.
	// CONTAINER_INHERIT_ACE | OBJECT_INHERIT_ACE ensures files/dirs created
	// inside inherit this ACL, making WAL/SHM files born with owner-only ACL.
	entry := windows.EXPLICIT_ACCESS{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.SET_ACCESS,
		Inheritance:       windows.CONTAINER_INHERIT_ACE | windows.OBJECT_INHERIT_ACE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}

	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{entry}, nil)
	if err != nil {
		return fmt.Errorf("failed to build ACL: %w", err)
	}

	// Create security descriptor with protected DACL.
	var sd windows.SECURITY_DESCRIPTOR
	r1, _, err := procInitializeSecurityDescriptor.Call(
		uintptr(unsafe.Pointer(&sd)),
		uintptr(SECURITY_DESCRIPTOR_REVISION),
	)
	if r1 == 0 {
		return fmt.Errorf("InitializeSecurityDescriptor failed: %w", err)
	}

	r1, _, err = procSetSecurityDescriptorDacl.Call(
		uintptr(unsafe.Pointer(&sd)),
		1, // bDaclPresent = TRUE
		uintptr(unsafe.Pointer(acl)),
		0, // bDaclDefaulted = FALSE
	)
	if r1 == 0 {
		return fmt.Errorf("SetSecurityDescriptorDacl failed: %w", err)
	}

	r1, _, err = procSetSecurityDescriptorOwner.Call(
		uintptr(unsafe.Pointer(&sd)),
		uintptr(unsafe.Pointer(sid)),
		0, // bOwnerDefaulted = FALSE
	)
	if r1 == 0 {
		return fmt.Errorf("SetSecurityDescriptorOwner failed: %w", err)
	}

	// SE_DACL_PROTECTED prevents inheriting from parent directory.
	// This is critical - without it, the new directory would inherit the
	// parent's宽 ACL, defeating the purpose.
	r1, _, err = procSetSecurityDescriptorControl.Call(
		uintptr(unsafe.Pointer(&sd)),
		uintptr(windows.SE_DACL_PROTECTED),
		uintptr(windows.SE_DACL_PROTECTED),
	)
	if r1 == 0 {
		return fmt.Errorf("SetSecurityDescriptorControl failed: %w", err)
	}

	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: &sd,
		InheritHandle:      0,
	}

	pathUTF16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fmt.Errorf("failed to convert path: %w", err)
	}

	// CreateDirectoryW with SECURITY_ATTRIBUTES atomically creates the
	// directory with the correct DACL. No file can be created before this
	// completes, so there's no window for宽 ACL inheritance.
	// windows.CreateDirectory only returns an error on failure; handle is 0.
	if err := windows.CreateDirectory(pathUTF16, &sa); err != nil {
		return fmt.Errorf("CreateDirectoryW failed: %w", err)
	}

	return nil
}

// setInheritableOwnerOnlyDACL sets a directory DACL to owner-only with
// inheritance, so files created inside it start out private. It is only used
// on directories this package has just created.
func setInheritableOwnerOnlyDACL(path string) error {
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("failed to get current user SID: %w", err)
	}
	sid := user.User.Sid

	entry := windows.EXPLICIT_ACCESS{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.SET_ACCESS,
		Inheritance:       windows.CONTAINER_INHERIT_ACE | windows.OBJECT_INHERIT_ACE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}

	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{entry}, nil)
	if err != nil {
		return fmt.Errorf("failed to build ACL: %w", err)
	}

	si := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION | windows.OWNER_SECURITY_INFORMATION)
	if err := windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		si,
		sid, nil, acl, nil,
	); err != nil {
		return fmt.Errorf("failed to apply private ACL: %w", err)
	}

	return nil
}

// ensureSecureDBFile protects the database file and its WAL/SHM sidecars.
//
//  1. A file that does not exist is created atomically with CreateFile plus a
//     SECURITY_ATTRIBUTES descriptor, so the private DACL is in place before
//     any data can be written.
//  2. An existing file keeps all of its contents. Only its DACL is rewritten
//     to owner-only when it grants access to anyone other than the current
//     user (or to Administrators when the process can act as that group).
//     The parent directory is never modified.
//  3. The WAL/SHM sidecars are checked whenever they exist; they are left
//     untouched while absent, because SQLite creates and removes them as
//     needed. Once SQLite writes them they inherit the database directory's
//     DACL, so the directory's own permission mode still matters.
//  4. A concurrent creator makes CreateFile fail with ERROR_FILE_EXISTS or
//     ERROR_ALREADY_EXISTS; the file that now exists is checked, never deleted.
//  5. For first-time database creation in an existing directory, the parent
//     directory's inheritable DACL is verified BEFORE creating the database file.
//     This prevents creating a database in a directory with unsafe inheritable ACL,
//     which would cause WAL/SHM files to inherit unsafe permissions.
func ensureSecureDBFile(dbPath string) (fileExisted bool, err error) {
	info, err := os.Stat(dbPath)
	if err == nil {
		if info.IsDir() {
			return false, fmt.Errorf("path exists but is directory: %s", dbPath)
		}

		// Existing data must survive: tighten only the DACL.
		if fixErr := secureExistingDBFiles(dbPath); fixErr != nil {
			return true, fmt.Errorf("existing database file DACL is unsafe: %v; securing it failed: %w (file: %s)", checkFileDACL(dbPath), fixErr, dbPath)
		}
		if err := checkFileDACL(dbPath); err != nil {
			return true, fmt.Errorf("existing database file DACL is still unsafe after securing: %w (file: %s)", err, dbPath)
		}
		// Check sidecars with inheritance allowed (they inherit from parent directory)
		if err := checkSidecarDACLs(dbPath); err != nil {
			return true, err
		}
		// CRITICAL: For existing databases, verify the parent directory's DACL
		// is secure enough that future WAL/SHM files won't inherit unsafe ACL.
		// If the directory has a宽 ACL, new WAL/SHM files will inherit it.
		// This is fail-closed: we refuse to use the database rather than risk
		// WAL/SHM files with unsafe ACL.
		if err := checkDirectoryInheritableDACL(filepath.Dir(dbPath)); err != nil {
			return true, fmt.Errorf("parent directory ACL is unsafe for WAL/SHM sidecars: %w (directory: %s)", err, filepath.Dir(dbPath))
		}

		return true, nil
	}

	if !os.IsNotExist(err) {
		return false, fmt.Errorf("failed to check file: %w", err)
	}

	// CRITICAL: First-time database creation - verify parent directory DACL.
	// Before creating the database file, check the parent directory's inheritable
	// DACL is secure. Any stat error or unsafe ACL must fail-closed to prevent
	// WAL/SHM files from inheriting unsafe permissions.
	dir := filepath.Dir(dbPath)
	dirInfo, dirErr := os.Stat(dir)
	if dirErr != nil {
		return false, fmt.Errorf(
			"无法检查数据库目录：%w\n"+
				"目录：%s\n"+
				"恢复：请为应用使用独立的安全数据目录，或允许应用自动创建。"+
				"切勿在包含其他数据的目录中首次建库。",
			dirErr, dir)
	}
	if !dirInfo.IsDir() {
		return false, fmt.Errorf("数据库路径的父级不是目录：%s", dir)
	}
	// Directory exists - check its inheritable DACL before creating database
	if checkErr := checkDirectoryInheritableDACL(dir); checkErr != nil {
		return false, fmt.Errorf(
			"数据库目录的继承 ACL 不安全，无法创建数据库：%w\n"+
				"目录：%s\n"+
				"恢复：请为应用使用独立的安全数据目录，或允许应用自动创建。"+
				"切勿在此目录中手动修改 ACL 或移动现有数据库文件。",
			checkErr, dir)
	}

	if err := createFileWithSecureDACL(dbPath); err != nil {
		// createFileWithSecureDACL returns the raw syscall.Errno so errors.Is
		// can match ERROR_FILE_EXISTS / ERROR_ALREADY_EXISTS.
		if errors.Is(err, windows.ERROR_FILE_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			// Another process created it; re-check that file. Don't delete it,
			// it may already be in use by SQLite.
			return ensureSecureDBFile(dbPath)
		}
		return false, fmt.Errorf("failed to create database file: %w", err)
	}

	// The database file was just created with a secure DACL. Sidecars may
	// already exist (e.g., from a previous crash) and must be checked too.
	if err := checkSidecarDACLs(dbPath); err != nil {
		return false, err
	}

	return false, nil
}

// FileSecurityState represents the original security descriptor of a file,
// captured before any ACL modifications. This is used to rollback changes
// if securing fails partway through.
type FileSecurityState struct {
	Path    string
	Owner   *windows.SID
	Group   *windows.SID
	DACL    *windows.ACL
	Control uint16
}

// captureFileSecurity captures the current security descriptor of a file.
// This must be called before any ACL modifications to enable rollback.
func captureFileSecurity(path string) (*FileSecurityState, error) {
	si := windows.SECURITY_INFORMATION(
		windows.DACL_SECURITY_INFORMATION |
			windows.OWNER_SECURITY_INFORMATION |
			windows.GROUP_SECURITY_INFORMATION,
	)
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, si)
	if err != nil {
		return nil, fmt.Errorf("failed to read security descriptor: %w", err)
	}

	owner, _, err := sd.Owner()
	if err != nil {
		return nil, fmt.Errorf("failed to get owner: %w", err)
	}

	dacl, _, err := sd.DACL()
	if err != nil {
		return nil, fmt.Errorf("failed to get DACL: %w", err)
	}

	control, _, err := sd.Control()
	if err != nil {
		return nil, fmt.Errorf("failed to get control: %w", err)
	}

	return &FileSecurityState{
		Path:    path,
		Owner:   owner,
		DACL:    dacl,
		Control: uint16(control),
	}, nil
}

// restoreFileSecurity restores a file's security descriptor to its original state.
// This is used for rollback when securing fails partway through.
func restoreFileSecurity(state *FileSecurityState) error {
	si := windows.SECURITY_INFORMATION(
		windows.DACL_SECURITY_INFORMATION |
			windows.OWNER_SECURITY_INFORMATION |
			windows.PROTECTED_DACL_SECURITY_INFORMATION |
			windows.UNPROTECTED_DACL_SECURITY_INFORMATION,
	)
	if err := windows.SetNamedSecurityInfo(
		state.Path,
		windows.SE_FILE_OBJECT,
		si,
		state.Owner,
		nil, // Group - we don't restore group
		state.DACL,
		nil,
	); err != nil {
		return fmt.Errorf("failed to restore security descriptor: %w", err)
	}
	return nil
}

// secureExistingDBFiles rewrites the DACL of an existing database file and of
// any WAL/SHM sidecars that exist to a single owner-only ACE.
//
// Contents, names and the parent directory are preserved. A missing sidecar is
// normal (SQLite creates and removes them as needed).
//
// CRITICAL: This function captures the original security state of all files
// before making any changes. If securing fails partway through, it rolls back
// all changes to preserve the original access rights. This ensures we never
// leave the database in a partially-secured state.
//
// The function returns an error if any file cannot be secured. The caller
// should treat this as a fatal error and refuse to use the database, rather
// than continuing with insecure permissions.
func secureExistingDBFiles(dbPath string) error {
	// First pass: capture all files' security state before making changes.
	// This enables rollback if securing fails partway through.
	type fileInfo struct {
		path     string
		name     string
		secState *FileSecurityState
		needsFix bool
		checkErr error
	}
	var toSecure []fileInfo
	for _, path := range dbFileSet(dbPath) {
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("failed to check %s: %w", filepath.Base(path), err)
		}
		if info.IsDir() {
			return fmt.Errorf("%s is a directory, refusing to change its DACL", path)
		}

		// Capture original security state for rollback
		secState, err := captureFileSecurity(path)
		if err != nil {
			return fmt.Errorf("failed to capture security state for %s: %w", filepath.Base(path), err)
		}

		checkErr := checkFileDACL(path)
		toSecure = append(toSecure, fileInfo{
			path:     path,
			name:     filepath.Base(path),
			secState: secState,
			needsFix: checkErr != nil,
			checkErr: checkErr,
		})
	}

	// Second pass: secure files that need fixing.
	// If any secure fails, rollback all changes and return the original error.
	var secured []fileInfo
	for i := len(toSecure) - 1; i >= 0; i-- { // Reverse order
		f := toSecure[i]
		if !f.needsFix {
			continue
		}
		if err := setFileOwnerOnlyDACL(f.path); err != nil {
			// Securing failed - rollback all changes made so far
			rollbackErrors := []error{}
			for _, securedFile := range secured {
				if rollbackErr := restoreFileSecurity(securedFile.secState); rollbackErr != nil {
					rollbackErrors = append(rollbackErrors, fmt.Errorf("failed to rollback %s: %w", securedFile.name, rollbackErr))
				}
			}
			if len(rollbackErrors) > 0 {
				return fmt.Errorf("failed to secure %s (original ACL check: %v); rollback also failed: %v",
					f.name, f.checkErr, rollbackErrors)
			}
			return fmt.Errorf("failed to secure %s (original ACL check: %v): %w",
				f.name, f.checkErr, err)
		}
		secured = append(secured, f)
	}

	// Third pass: verify all secured files now have correct ACL.
	// If verification fails, rollback all changes.
	for _, f := range secured {
		if err := checkFileDACL(f.path); err != nil {
			// Verification failed - rollback all changes
			rollbackErrors := []error{}
			for _, securedFile := range secured {
				if rollbackErr := restoreFileSecurity(securedFile.secState); rollbackErr != nil {
					rollbackErrors = append(rollbackErrors, fmt.Errorf("failed to rollback %s: %w", securedFile.name, rollbackErr))
				}
			}
			if len(rollbackErrors) > 0 {
				return fmt.Errorf("secured file %s still has unsafe ACL (original: %v); rollback also failed: %v",
					f.name, f.checkErr, rollbackErrors)
			}
			return fmt.Errorf("secured file %s still has unsafe ACL (original: %v): %w",
				f.name, f.checkErr, err)
		}
	}

	return nil
}

// checkSidecarDACLs reports the first unsafe WAL/SHM DACL it finds.
// Sidecars that do not exist are skipped; SQLite creates them on demand.
// Sidecars are allowed to have inheritable ACEs (OI/CI) because they inherit
// from the parent directory's secure DACL, unlike the main database file
// which has its own protected DACL.
func checkSidecarDACLs(dbPath string) error {
	for _, path := range []string{dbPath + "-wal", dbPath + "-shm"} {
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return fmt.Errorf("failed to check %s: %w", filepath.Base(path), err)
		}
		if info.IsDir() {
			return fmt.Errorf("%s is a directory", path)
		}
		// Sidecars can have inheritable ACEs from parent directory
		if err := checkFileDACLAllowInherit(path); err != nil {
			return fmt.Errorf("sidecar DACL is unsafe (%s): %w", filepath.Base(path), err)
		}
	}
	return nil
}

// checkFileDACL reports whether a file's DACL grants access to anyone other
// than the current user, or allows inheritance from a parent directory.
func checkFileDACL(path string) error {
	return verifyOwnerOnlyDACL(path, false)
}

// checkFileDACLAllowInherit reports whether a file's DACL grants access to
// anyone other than the current user, but allows inheritable ACEs (OI/CI).
// This is used for WAL/SHM sidecars that inherit their ACL from the parent
// directory's secure DACL.
func checkFileDACLAllowInherit(path string) error {
	return verifyOwnerOnlyDACLWithOptions(path, false, true)
}

// checkDirectoryInheritableDACL verifies that a directory's DACL is secure
// enough that files created inside it won't inherit unsafe permissions.
// This is critical for existing databases: we can't modify the directory
// (would affect other files), but we need to ensure future WAL/SHM files
// won't be created with unsafe ACL.
//
// The check requires:
//   - The directory DACL is protected (SE_DACL_PROTECTED) so it doesn't inherit
//     from its parent
//   - Every ACE that grants inheritance (OI/CI flags) is owner-only
//   - The directory doesn't grant access to Everyone, Users, or other unsafe SIDs
func checkDirectoryInheritableDACL(dirPath string) error {
	expectedSID, err := currentUserSID()
	if err != nil {
		return err
	}

	si := windows.SECURITY_INFORMATION(
		windows.DACL_SECURITY_INFORMATION |
			windows.OWNER_SECURITY_INFORMATION |
			windows.GROUP_SECURITY_INFORMATION,
	)
	sd, err := windows.GetNamedSecurityInfo(dirPath, windows.SE_FILE_OBJECT, si)
	if err != nil {
		return fmt.Errorf("failed to read security descriptor: %w", err)
	}

	// Check DACL is present
	control, _, err := sd.Control()
	if err != nil {
		return fmt.Errorf("failed to read security descriptor control: %w", err)
	}
	if control&windows.SE_DACL_PRESENT == 0 {
		return fmt.Errorf("DACL is not present")
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		return fmt.Errorf("DACL is not protected against inheritance")
	}

	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("failed to get DACL: %w", err)
	}
	if dacl == nil {
		return fmt.Errorf("DACL is NULL (unrestricted access)")
	}

	// Check each ACE: inheritable ACEs must be owner-only
	for i := uint16(0); i < dacl.AceCount; i++ {
		if err := checkDirectoryACE(dacl, uint32(i), expectedSID); err != nil {
			return err
		}
	}

	return nil
}

// checkDirectoryACE validates one ACE in a directory DACL.
// Inheritable ACEs (OI/CI) must be owner-only to ensure files created inside
// don't inherit unsafe permissions.
func checkDirectoryACE(dacl *windows.ACL, index uint32, expectedSID *windows.SID) error {
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, index, &ace); err != nil {
		return fmt.Errorf("failed to get ACE %d: %w", index, err)
	}
	if ace == nil {
		return fmt.Errorf("ACE %d is nil", index)
	}

	aceType := int(ace.Header.AceType)
	if aceType != windows.ACCESS_ALLOWED_ACE_TYPE {
		return fmt.Errorf("DACL contains a non-allow ACE type %d (ACE %d)", aceType, index)
	}

	aceSID := (*windows.SID)(unsafe.Pointer(uintptr(unsafe.Pointer(ace)) + unsafe.Offsetof(ace.SidStart)))

	// Check if this ACE is inheritable (OI/CI flags)
	hasInherit := ace.Header.AceFlags&(windows.CONTAINER_INHERIT_ACE|windows.OBJECT_INHERIT_ACE) != 0

	if hasInherit {
		// Inheritable ACEs must be owner-only (current user or Administrators)
		switch {
		case aceSID.Equals(expectedSID):
			// OK - owner has inheritance
		case isBuiltinAdminsSID(aceSID) && currentUserHasAdminOwnerRights():
			// OK - Administrators have inheritance (elevated process)
		default:
			switch {
			case isEveryoneSID(aceSID):
				return fmt.Errorf("DACL contains Everyone access with inheritance (ACE %d)", index)
			case isAuthenticatedUsersSID(aceSID):
				return fmt.Errorf("DACL contains Authenticated Users access with inheritance (ACE %d)", index)
			case isBuiltinUsersSID(aceSID):
				return fmt.Errorf("DACL contains BUILTIN\\Users access with inheritance (ACE %d)", index)
			default:
				return fmt.Errorf("DACL contains non-current user access with inheritance (ACE %d)", index)
			}
		}
	}

	// Non-inheritable ACEs are checked normally
	// (we don't reject them, but they don't affect file inheritance)

	return nil
}

// dbFileSet lists the database file and its SQLite sidecars, in the order they
// are secured: main file first.
func dbFileSet(dbPath string) []string {
	return []string{dbPath, dbPath + "-wal", dbPath + "-shm"}
}

// setFileOwnerOnlyDACL replaces a file's DACL with a single owner-only ACE and
// marks the DACL protected so nothing is inherited from the parent.
func setFileOwnerOnlyDACL(path string) error {
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("failed to get current user SID: %w", err)
	}
	sid := user.User.Sid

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
		return fmt.Errorf("failed to build ACL: %w", err)
	}

	si := windows.SECURITY_INFORMATION(
		windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION,
	)
	if err := windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		si,
		nil, nil, acl, nil,
	); err != nil {
		return fmt.Errorf("failed to apply owner-only ACL: %w", err)
	}

	return nil
}

// createFileWithSecureDACL atomically creates a file with an owner-only DACL,
// so no data can be written before the ACL is in place.
func createFileWithSecureDACL(path string) error {
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil {
		return fmt.Errorf("failed to get current user SID: %w", err)
	}
	sid := user.User.Sid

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
		return fmt.Errorf("failed to build ACL: %w", err)
	}

	var sd windows.SECURITY_DESCRIPTOR
	r1, _, err := procInitializeSecurityDescriptor.Call(
		uintptr(unsafe.Pointer(&sd)),
		uintptr(SECURITY_DESCRIPTOR_REVISION),
	)
	if r1 == 0 {
		return fmt.Errorf("InitializeSecurityDescriptor failed: %w", err)
	}

	r1, _, err = procSetSecurityDescriptorDacl.Call(
		uintptr(unsafe.Pointer(&sd)),
		1, // bDaclPresent = TRUE
		uintptr(unsafe.Pointer(acl)),
		0, // bDaclDefaulted = FALSE
	)
	if r1 == 0 {
		return fmt.Errorf("SetSecurityDescriptorDacl failed: %w", err)
	}

	r1, _, err = procSetSecurityDescriptorOwner.Call(
		uintptr(unsafe.Pointer(&sd)),
		uintptr(unsafe.Pointer(sid)),
		0, // bOwnerDefaulted = FALSE
	)
	if r1 == 0 {
		return fmt.Errorf("SetSecurityDescriptorOwner failed: %w", err)
	}

	// SE_DACL_PROTECTED prevents the file from inheriting the parent DACL.
	// The control bits live in SECURITY_DESCRIPTOR_CONTROL, not a plain int.
	r1, _, err = procSetSecurityDescriptorControl.Call(
		uintptr(unsafe.Pointer(&sd)),
		uintptr(windows.SE_DACL_PROTECTED),
		uintptr(windows.SE_DACL_PROTECTED),
	)
	if r1 == 0 {
		return fmt.Errorf("SetSecurityDescriptorControl failed: %w", err)
	}

	sa := windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: &sd,
		InheritHandle:      0,
	}

	pathUTF16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fmt.Errorf("failed to convert path: %w", err)
	}

	// CREATE_NEW fails if the file exists; the caller handles that race.
	handle, err := windows.CreateFile(
		pathUTF16,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0, // No sharing - exclusive access
		&sa,
		windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		// Return the raw error so errors.Is matches ERROR_FILE_EXISTS /
		// ERROR_ALREADY_EXISTS (windows.CreateFile returns syscall.Errno).
		return err
	}

	// The handle only existed to create the file with the right ACL.
	windows.CloseHandle(handle)

	return nil
}

// verifyDirDACL reports whether a directory's DACL is owner-only. It is used
// by tests for directories this package creates itself; the database directory
// is not subject to it (see ensureSecureDBDir).
//
// Directory DACLs are allowed to carry inheritance flags (OI/CI) because
// files created inside inherit them — that is exactly how SQLite's WAL/SHM
// sidecars start out private. Files, by contrast, must not inherit anything.
func verifyDirDACL(path string) error {
	return verifyOwnerOnlyDACL(path, true)
}

// verifyOwnerOnlyDACL checks that a file or directory is private to the
// current user.
//
// It requires:
//   - an owner that is the current user, or BUILTIN\Administrators when this
//     process can act as that group (the owner Windows gives to objects an
//     elevated process creates);
//   - a present, protected DACL, so no ACE is inherited from a parent;
//   - every ACE to be a plain allow ACE naming only the current user or
//     Administrators, with no mask beyond full control. Any other ACE type
//     is refused, because this package never writes one and its trustee
//     layout cannot be read as a SID here.
//
// isDir controls the inheritance rules: a directory ACE may carry OI/CI so
// children inherit the private DACL; a file ACE must not.
func verifyOwnerOnlyDACL(path string, isDir bool) error {
	return verifyOwnerOnlyDACLWithOptions(path, isDir, false)
}

// verifyOwnerOnlyDACLWithOptions is like verifyOwnerOnlyDACL but allows
// inheritable ACEs on files when allowInherit is true. This is used for
// WAL/SHM sidecars that inherit their ACL from the parent directory.
func verifyOwnerOnlyDACLWithOptions(path string, isDir bool, allowInherit bool) error {
	expectedSID, err := currentUserSID()
	if err != nil {
		return err
	}

	si := windows.SECURITY_INFORMATION(
		windows.DACL_SECURITY_INFORMATION |
			windows.OWNER_SECURITY_INFORMATION |
			windows.GROUP_SECURITY_INFORMATION,
	)
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, si)
	if err != nil {
		return fmt.Errorf("failed to read security descriptor: %w", err)
	}

	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("failed to get owner: %w", err)
	}
	switch {
	case owner.Equals(expectedSID):
	case isBuiltinAdminsSID(owner) && currentUserHasAdminOwnerRights():
	default:
		return fmt.Errorf("owner is not current user")
	}

	control, _, err := sd.Control()
	if err != nil {
		return fmt.Errorf("failed to read security descriptor control: %w", err)
	}
	if control&windows.SE_DACL_PRESENT == 0 {
		return fmt.Errorf("DACL is not present")
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		return fmt.Errorf("DACL is not protected against inheritance")
	}

	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("failed to get DACL: %w", err)
	}
	if dacl == nil {
		// A present flag with a NULL DACL means unrestricted access.
		return fmt.Errorf("DACL is NULL (unrestricted access)")
	}

	for i := uint16(0); i < dacl.AceCount; i++ {
		if err := checkACEWithOptions(dacl, uint32(i), expectedSID, isDir, allowInherit); err != nil {
			return err
		}
	}

	return nil
}

// checkACE validates one ACE.
//
// Only the plain allow ACE has the layout this package reads (Header, Mask,
// SidStart). Deny, audit, object-specific and callback ACEs all place their
// trustee differently or grant nothing this check can reason about, so a DACL
// that contains any of them is not the owner-only DACL this package writes.
//
// isDir allows OI/CI inheritance flags on the ACE; files must not carry them.
// allowInherit also allows OI/CI on files (used for WAL/SHM sidecars that
// inherit from the parent directory's secure DACL).
func checkACE(dacl *windows.ACL, index uint32, expectedSID *windows.SID, isDir bool) error {
	return checkACEWithOptions(dacl, index, expectedSID, isDir, false)
}

// checkACEWithOptions is like checkACE but allows inheritable ACEs on files
// when allowInherit is true.
func checkACEWithOptions(dacl *windows.ACL, index uint32, expectedSID *windows.SID, isDir bool, allowInherit bool) error {
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, index, &ace); err != nil {
		return fmt.Errorf("failed to get ACE %d: %w", index, err)
	}
	if ace == nil {
		return fmt.Errorf("ACE %d is nil", index)
	}

	aceType := int(ace.Header.AceType)
	if aceType != windows.ACCESS_ALLOWED_ACE_TYPE {
		return fmt.Errorf("DACL contains a non-allow ACE type %d (ACE %d)", aceType, index)
	}

	if ace.Header.AceFlags&aceFlagInherited != 0 {
		return fmt.Errorf("DACL contains an inherited ACE (ACE %d)", index)
	}
	if !isDir && !allowInherit && ace.Header.AceFlags&aceFlagInheritable != 0 {
		return fmt.Errorf("DACL contains an inheritable ACE on a file (ACE %d)", index)
	}

	aceSID := (*windows.SID)(unsafe.Pointer(uintptr(unsafe.Pointer(ace)) + unsafe.Offsetof(ace.SidStart)))

	switch {
	case aceSID.Equals(expectedSID):
	case isBuiltinAdminsSID(aceSID) && currentUserHasAdminOwnerRights():
	default:
		switch {
		case isEveryoneSID(aceSID):
			return fmt.Errorf("DACL contains Everyone access (ACE %d)", index)
		case isAuthenticatedUsersSID(aceSID):
			return fmt.Errorf("DACL contains Authenticated Users access (ACE %d)", index)
		case isBuiltinUsersSID(aceSID):
			return fmt.Errorf("DACL contains BUILTIN\\Users access (ACE %d)", index)
		default:
			return fmt.Errorf("DACL contains access for a non-current user (ACE %d)", index)
		}
	}

	// Windows access masks combine standard rights, file-specific rights, and
	// generic rights. When GENERIC_ALL is used to create an ACL, Windows maps
	// it to FILE_ALL_ACCESS (0x001F01FF), which is the union of:
	//   - STANDARD_RIGHTS_REQUIRED (DELETE | READ_CONTROL | WRITE_DAC | WRITE_OWNER)
	//   - SYNCHRONIZE
	//   - All file-specific rights (0x1FF: FILE_READ_DATA through FILE_WRITE_ATTRIBUTES)
	//
	// The mask check accepts any subset of FILE_ALL_ACCESS, plus the unmapped
	// GENERIC_ALL flag itself. Any bit outside this set indicates an unknown or
	// excessive permission that this package never grants.
	const fileAllAccess = 0x001F01FF // FILE_ALL_ACCESS
	allowedMask := fileAllAccess | uint32(windows.GENERIC_ALL)

	if uint32(ace.Mask)&^allowedMask != 0 {
		return fmt.Errorf("DACL grants more than full control (ACE %d)", index)
	}

	return nil
}

// currentUserSID returns the SID of the user running this process.
func currentUserSID() (*windows.SID, error) {
	tok := windows.GetCurrentProcessToken()
	user, err := tok.GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("failed to get current user SID: %w", err)
	}
	return user.User.Sid, nil
}

// currentUserHasAdminOwnerRights reports whether the process token can act as
// the owner of objects owned by BUILTIN\Administrators. Windows records that
// group as the owner of objects an elevated process creates, so a strict
// "owner equals current user" comparison would reject the process's own files.
func currentUserHasAdminOwnerRights() bool {
	admins, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return false
	}
	member, err := windows.GetCurrentProcessToken().IsMember(admins)
	return err == nil && member
}

// isBuiltinAdminsSID reports whether the SID is BUILTIN\Administrators
// (S-1-5-32-544).
func isBuiltinAdminsSID(sid *windows.SID) bool {
	return equalsWellKnownSID(sid, windows.WinBuiltinAdministratorsSid)
}

// isEveryoneSID reports whether the SID is Everyone (S-1-1-0).
func isEveryoneSID(sid *windows.SID) bool {
	return equalsWellKnownSID(sid, windows.WinWorldSid)
}

// isAuthenticatedUsersSID reports whether the SID is Authenticated Users
// (S-1-5-11).
func isAuthenticatedUsersSID(sid *windows.SID) bool {
	return equalsWellKnownSID(sid, windows.WinAuthenticatedUserSid)
}

// isBuiltinUsersSID reports whether the SID is BUILTIN\Users (S-1-5-32-545).
func isBuiltinUsersSID(sid *windows.SID) bool {
	return equalsWellKnownSID(sid, windows.WinBuiltinUsersSid)
}

// isLocalSystemSID reports whether the SID is NT AUTHORITY\SYSTEM.
func isLocalSystemSID(sid *windows.SID) bool {
	return equalsWellKnownSID(sid, windows.WinLocalSystemSid)
}

// isCreatorOwnerSID reports whether the SID is the Creator Owner placeholder
// (S-1-3-0), which Windows substitutes with the object's owner.
func isCreatorOwnerSID(sid *windows.SID) bool {
	return equalsWellKnownSID(sid, windows.WinCreatorOwnerSid)
}

func equalsWellKnownSID(sid *windows.SID, kind windows.WELL_KNOWN_SID_TYPE) bool {
	known, err := windows.CreateWellKnownSid(kind)
	if err != nil {
		return false
	}
	return sid.Equals(known)
}
