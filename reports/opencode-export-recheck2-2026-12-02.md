# Export Atomic-Publish Race Recheck

**Date:** 2026-12-02  
**Result:** Confirmed path-based replacement of an existing regular destination on the reviewed Windows baseline. A separate cleanup sequence confirms that path-based deferred removal can remove a newly created entry at the old temporary pathname. The latter timing was modeled deterministically, not injected into a live `WriteFile` call.

## Scope and Snapshot Integrity

This recheck used the recorded baseline `C:\Users\Admin\AppData\Local\Temp\opencode\batch1-recheck-2026-12-02\snapshot-followup` and its manifest `C:\Users\Admin\AppData\Local\Temp\opencode\batch1-recheck-2026-12-02\snapshot-followup-sha256.csv`. All 16 listed FollowupSHA256 values matched the files in that snapshot. The manifest records `internal/api/m4_yaml_test.go` as the only changed file between the initial and follow-up snapshots; the export implementation files are unchanged.

The isolated review copy is `C:\Users\Admin\AppData\Local\Temp\opencode\batch1-recheck-2026-12-02\tmp\recheck2-snapshot`. It contains one additional temporary test, `internal/export/race_recheck_test.go`; the baseline snapshot was not edited. The copied `internal/export/export.go` still hashes to `C98F5CFC7FCC0C7C09326B90F4AB93167419F83603A9A6094698C26FCD79E6F4`.

The active workspace `store.go` was not opened or copied. The `store.go` digest `AD8BF47E0B629E6CBB138A47B9771F329B39D07206E868A6D7517118B0556FB3` appears in the supplied snapshot manifest only. This report's conclusions concern the recorded snapshot, not the concurrently changing workspace version.

## Code Path

In the snapshot, `internal/export/export.go:655-690` creates a random `.export-*` staging file with `os.CreateTemp`, registers `defer os.Remove(tempPath)`, applies and verifies permissions, reopens the staging path, writes and syncs the content, then calls `os.Rename(tempPath, path)`.

`CreateTemp`'s exclusive creation protects the temporary name during its creation. The final destination is not reserved with `O_EXCL`, and the implementation does not compare a destination file identity before publication. The O_EXCL placeholder used below is therefore a deterministic model of a replaced reservation, not a production step at the final path.

The Go 1.24.13 source used for this run documents that `os.Rename` replaces an existing non-directory destination (`src/os/file.go:414-420`). Its Windows implementation calls `MoveFileEx` with `MOVEFILE_REPLACE_EXISTING` (`src/internal/syscall/windows/syscall_windows.go:344,352-361`).

## Confirmed

**Existing target replacement.** `TestRecheckOExclReservationDoesNotProtectReplacedTarget` in the isolated copy performed this sequence:

1. Create `published.yaml` using `O_CREATE|O_EXCL` and write `o-excl-placeholder`.
2. Remove that pathname and create a replacement containing `third-party-target`.
3. Call the snapshot's real `export.WriteFile` with the same destination name. This exercises its actual temporary-file and `os.Rename` publication path.
4. Read back the destination.

The test logged `target_before_rename="third-party-target" target_after_rename="published-export"` and passed. Thus an O_EXCL reservation of a pathname does not prevent a later path-based Rename from replacing a different regular file at that name. The snapshot's `WriteFile` also replaces an already-existing regular output by design of its current Rename call, regardless of whether an attacker is involved. `FileName` uses minute precision (`export.go:617-619`), so repeated exports that reuse the same generated name can hit this behavior.

**Deferred cleanup by pathname.** `TestRecheckDeferredPathCleanupCanRemoveRecreatedTempEntry` renamed a staging file, created a new file at the original staging pathname, and then invoked the same `os.Remove(tempPath)` cleanup registered by `WriteFile`. The new entry was gone afterward while the published target remained. This confirms the path-based cleanup primitive can remove a different file if that pathname is reoccupied before cleanup runs.

**Validation run.** From the isolated copy, `go test -mod=readonly -count=1 -v ./internal/export` passed on Windows. Both recheck tests passed. The existing `TestWindowsACLRejectsNonAllowACEType` remained skipped as in the snapshot; the other export tests passed. `internal/export` also cross-compiled successfully for `linux/amd64`, `darwin/amd64`, and `darwin/arm64`; these were compile checks only.

## Not Established

- The O_EXCL destination replacement test completes the third-party substitution before entering `WriteFile`; it proves the publication behavior when the target has been swapped, but does not inject a concurrent actor at an instruction boundary inside a live `WriteFile` call.
- The cleanup test explicitly schedules a new file at the random staging pathname between Rename and the deferred cleanup call. It proves the pathname operation's effect, but does not measure whether a separate process can win that short interval during ordinary execution.
- The run used Windows 11 build 22631, NTFS, Go 1.24.13 `windows/amd64`, and an administrator token. It did not test whether a distinct non-administrator Windows identity can write to or replace entries in a directory after the snapshot's owner-only ACL setup. It therefore does not establish cross-account exploitability.
- POSIX behavior was not runtime-tested in this run. Go documents replacement of an existing non-directory destination, and the snapshot cross-compiled, but no Linux or macOS execution was performed here.
- Open destination handles, read-only/ACL-protected destinations, reparse points, non-NTFS filesystems, and process-crash timing were not exercised.
- Whether overwriting a prior export is a product defect depends on the intended contract. The current snapshot implements overwrite semantics; this report establishes that behavior and its race implications, not the desired product policy.

## Version Boundary and Evidence

Environment: Windows 11 x64 build 22631, NTFS, elevated administrator token; Go `go1.24.13 windows/amd64`. Snapshot provenance is the supplied SHA-256 manifest rather than a Git commit ID. Relevant snapshot digests: `internal/export/export.go` `C98F5CFC7FCC0C7C09326B90F4AB93167419F83603A9A6094698C26FCD79E6F4`; `internal/export/fs_windows.go` `14BD3250C1D93CDD6163BBDAB6045BB98CC192CFACAF203793BBB27BC6ABACF0`; `internal/export/fs_posix.go` `B7986741E65159E3D4D5FD33BDB34C8F98BA3244023978D8DE509E3AC0658711`.

The one-off reproduction source is retained only in the isolated copy at `C:\Users\Admin\AppData\Local\Temp\opencode\batch1-recheck-2026-12-02\tmp\recheck2-snapshot\internal\export\race_recheck_test.go`. No product source file in the workspace was modified.

## Remediation Guidance (No Product Edits Made)

First decide whether publishing to an existing export name is intended. If the required contract is no-clobber, a prior existence check or O_EXCL reservation alone is insufficient; use a platform-specific atomic no-replace publication primitive and treat an existing destination as a conflict. For cleanup, only remove the staging path on pre-publication failure, and disable that cleanup immediately after a successful Rename so a post-rename pathname replacement cannot be deleted by the defer. Add regression coverage for an existing regular destination, replacement after any reservation, and reoccupation of the staging pathname before cleanup.
