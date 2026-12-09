package main

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// fakeOrphanOps 是跨平台 fake，用于验证身份判定与同一 handle 终止编排。
type fakeOrphanOps struct {
	handle       processHandle
	openErr      error
	path         string
	pathErr      error
	created      time.Time
	timeErr      error
	normalize    func(string) (string, error)
	terminateErr error
	waitErr      error
	closeErr     error

	openCalls       int
	pathHandles     []processHandle
	timeHandles     []processHandle
	terminateCalls  int
	terminateHandle processHandle
	waitCalls       int
	waitHandle      processHandle
	closeHandles    []processHandle
}

func (f *fakeOrphanOps) Open(pid uint32) (processHandle, error) {
	f.openCalls++
	if f.openErr != nil {
		return 0, f.openErr
	}
	return f.handle, nil
}

func (f *fakeOrphanOps) ImagePath(h processHandle) (string, error) {
	f.pathHandles = append(f.pathHandles, h)
	return f.path, f.pathErr
}

func (f *fakeOrphanOps) CreationTime(h processHandle) (time.Time, error) {
	f.timeHandles = append(f.timeHandles, h)
	return f.created, f.timeErr
}

func (f *fakeOrphanOps) NormalizePath(p string) (string, error) {
	if f.normalize != nil {
		return f.normalize(p)
	}
	return p, nil
}

func (f *fakeOrphanOps) Terminate(h processHandle, code uint32) error {
	f.terminateCalls++
	f.terminateHandle = h
	return f.terminateErr
}

func (f *fakeOrphanOps) Wait(h processHandle) error {
	f.waitCalls++
	f.waitHandle = h
	return f.waitErr
}

func (f *fakeOrphanOps) Close(h processHandle) error {
	f.closeHandles = append(f.closeHandles, h)
	return f.closeErr
}

const testEnginePath = `C:\App\IPCheck\engine.exe`

var testStart = time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

func goodOps() *fakeOrphanOps {
	return &fakeOrphanOps{handle: processHandle(4242), path: testEnginePath, created: testStart}
}

func TestCleanupOrphan_InvalidInputs_NoTerminate(t *testing.T) {
	cases := []struct {
		name    string
		pid     int
		path    string
		started time.Time
		want    string
	}{
		{"pid zero", 0, testEnginePath, testStart, "invalid pid"},
		{"pid negative", -5, testEnginePath, testStart, "invalid pid"},
		{"empty path", 1234, "", testStart, "expected path"},
		{"zero time", 1234, testEnginePath, time.Time{}, "startedAt"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ops := goodOps()
			err := cleanupOrphanWithOps(ops, tc.pid, tc.path, tc.started)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
			if ops.openCalls != 0 || ops.terminateCalls != 0 {
				t.Fatalf("invalid input must not open/terminate: open=%d terminate=%d", ops.openCalls, ops.terminateCalls)
			}
		})
	}
}

func TestCleanupOrphan_MissingProcessIsAlreadyClean(t *testing.T) {
	ops := &fakeOrphanOps{
		handle:  processHandle(4242),
		openErr: ErrOrphanProcessMissing,
	}

	if err := cleanupOrphanWithOps(ops, 1234, testEnginePath, testStart); err != nil {
		t.Fatalf("missing process should mean no orphan remains, got %v", err)
	}
	if ops.terminateCalls != 0 || len(ops.closeHandles) != 0 {
		t.Fatalf("missing process must not be terminated or closed, ops=%+v", ops)
	}
}

func TestCleanupOrphan_QueryErrors_NoTerminate(t *testing.T) {
	cases := []struct {
		name   string
		mut    func(*fakeOrphanOps)
		want   string
		opened bool
	}{
		{"open denied", func(o *fakeOrphanOps) { o.openErr = errors.New("access denied") }, "open process", false},
		{"image path error", func(o *fakeOrphanOps) { o.pathErr = errors.New("boom") }, "query process image path", true},
		{"creation time error", func(o *fakeOrphanOps) { o.timeErr = errors.New("boom") }, "query process creation time", true},
		{"normalize error", func(o *fakeOrphanOps) {
			o.normalize = func(string) (string, error) { return "", errors.New("boom") }
		}, "normalize path", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ops := goodOps()
			tc.mut(ops)
			err := cleanupOrphanWithOps(ops, 1234, testEnginePath, testStart)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
			if ops.terminateCalls != 0 {
				t.Fatalf("query error must not terminate, calls=%d", ops.terminateCalls)
			}
			if tc.opened && len(ops.closeHandles) != 1 {
				t.Fatalf("opened handle must be closed exactly once, got %v", ops.closeHandles)
			}
		})
	}
}

func TestCleanupOrphan_PreservesCloseErrorAlongsideQueryError(t *testing.T) {
	queryErr := errors.New("image query failed")
	closeErr := errors.New("process handle close failed")
	ops := goodOps()
	ops.pathErr = queryErr
	ops.closeErr = closeErr

	err := cleanupOrphanWithOps(ops, 1234, testEnginePath, testStart)
	if !errors.Is(err, queryErr) {
		t.Fatalf("primary query error was lost: %v", err)
	}
	if !errors.Is(err, closeErr) {
		t.Fatalf("handle close error was suppressed: %v", err)
	}
	if ops.terminateCalls != 0 {
		t.Fatalf("query failure must not terminate, calls=%d", ops.terminateCalls)
	}
}

func TestCleanupOrphan_Mismatch_NoTerminate(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*fakeOrphanOps)
		want string
	}{
		{"path mismatch", func(o *fakeOrphanOps) { o.path = `C:\Evil\engine.exe` }, "path mismatch"},
		{"time mismatch", func(o *fakeOrphanOps) { o.created = testStart.Add(3 * time.Second) }, "creation time mismatch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ops := goodOps()
			tc.mut(ops)
			err := cleanupOrphanWithOps(ops, 1234, testEnginePath, testStart)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
			if ops.terminateCalls != 0 {
				t.Fatalf("mismatch must not terminate, calls=%d", ops.terminateCalls)
			}
		})
	}
}

func TestCleanupOrphan_Success_SameHandle(t *testing.T) {
	ops := goodOps()
	// 大小写差异由规范化处理（Windows 路径不区分大小写）
	ops.path = `c:\app\ipcheck\ENGINE.exe`
	if err := cleanupOrphanWithOps(ops, 1234, testEnginePath, testStart); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if ops.openCalls != 1 {
		t.Fatalf("must open exactly once, got %d", ops.openCalls)
	}
	if ops.terminateCalls != 1 || ops.terminateHandle != ops.handle {
		t.Fatalf("terminate must use opened handle %v, got %v (calls=%d)", ops.handle, ops.terminateHandle, ops.terminateCalls)
	}
	if ops.waitCalls != 1 || ops.waitHandle != ops.handle {
		t.Fatalf("wait must use opened handle %v, got %v (calls=%d)", ops.handle, ops.waitHandle, ops.waitCalls)
	}
	for _, h := range append(ops.pathHandles, ops.timeHandles...) {
		if h != ops.handle {
			t.Fatalf("queries must use opened handle %v, got %v", ops.handle, h)
		}
	}
	if len(ops.pathHandles) != 1 || len(ops.timeHandles) != 1 {
		t.Fatalf("expected one path and one time query, got %d/%d", len(ops.pathHandles), len(ops.timeHandles))
	}
	if len(ops.closeHandles) != 1 || ops.closeHandles[0] != ops.handle {
		t.Fatalf("handle must be closed once, got %v", ops.closeHandles)
	}
}

func TestCleanupOrphan_TerminateError_Propagated(t *testing.T) {
	ops := goodOps()
	ops.terminateErr = errors.New("denied")
	err := cleanupOrphanWithOps(ops, 1234, testEnginePath, testStart)
	if err == nil || !strings.Contains(err.Error(), "terminate") {
		t.Fatalf("want terminate error, got %v", err)
	}
}

func TestCleanupOrphan_WaitError_PropagatedAfterTerminate(t *testing.T) {
	ops := goodOps()
	ops.waitErr = errors.New("wait timed out")
	err := cleanupOrphanWithOps(ops, 1234, testEnginePath, testStart)
	if err == nil || !strings.Contains(err.Error(), "wait for terminated process") {
		t.Fatalf("want wait error, got %v", err)
	}
	if ops.terminateCalls != 1 || ops.waitCalls != 1 || ops.waitHandle != ops.terminateHandle {
		t.Fatalf("terminate and wait must share the validated handle: %+v", ops)
	}
}

func TestCleanupOrphan_CreationTimeSubsecondMismatch_NoTerminate(t *testing.T) {
	ops := goodOps()
	ops.created = testStart.Add(time.Millisecond)
	err := cleanupOrphanWithOps(ops, 1234, testEnginePath, testStart)
	if err == nil || !strings.Contains(err.Error(), "creation time mismatch") {
		t.Fatalf("want subsecond creation-time mismatch, got %v", err)
	}
	if ops.terminateCalls != 0 {
		t.Fatalf("subsecond mismatch must not terminate, calls=%d", ops.terminateCalls)
	}
}
