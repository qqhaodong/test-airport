//go:build windows

package kernel

import (
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// ProcessStartupInjector provides controlled injection points for testing
// process startup failure scenarios. This is a package-level seam that allows
// tests to inject failures at specific points in the process creation/cleanup path.
//
// IMPORTANT: This is for test instrumentation only. The injector is set via
// SetProcessStartupInjector and must be restored after each test.
//
// Thread Safety: All fields are protected by mutex for concurrent access
// from async cleanup goroutines.
type ProcessStartupInjector struct {
	mu sync.RWMutex

	// Thread close failure injection
	failCloseThreadHandle bool

	// Standard handles close failure injection
	failCloseStdHandles bool

	// Job terminate failure injection
	failTerminateJob bool

	// Job wait failure injection
	failWaitJobExit bool

	// Job close failure injection (when root exited)
	failCloseJobHandle bool

	// Process close failure injection
	failCloseProcessHandle bool

	// Parent pipe immediate close failure injection
	failPipeImmediateClose bool

	// Parent pipe deferred close failure injection
	failPipeDeferredClose bool

	// Track call counts for assertions
	callCounts map[string]int
}

// SetFailCloseThreadHandle sets thread close failure injection (thread-safe)
func (i *ProcessStartupInjector) SetFailCloseThreadHandle(v bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.failCloseThreadHandle = v
}

// GetFailCloseThreadHandle gets thread close failure injection state (thread-safe)
func (i *ProcessStartupInjector) GetFailCloseThreadHandle() bool {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.failCloseThreadHandle
}

// SetFailTerminateJob sets job terminate failure injection (thread-safe)
func (i *ProcessStartupInjector) SetFailTerminateJob(v bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.failTerminateJob = v
}

// GetFailTerminateJob gets job terminate failure injection state (thread-safe)
func (i *ProcessStartupInjector) GetFailTerminateJob() bool {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.failTerminateJob
}

// SetFailPipeImmediateClose sets pipe immediate close failure injection (thread-safe)
func (i *ProcessStartupInjector) SetFailPipeImmediateClose(v bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.failPipeImmediateClose = v
}

// GetFailPipeImmediateClose gets pipe immediate close failure injection state (thread-safe)
func (i *ProcessStartupInjector) GetFailPipeImmediateClose() bool {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.failPipeImmediateClose
}

// SetFailWaitJobExit sets job wait failure injection (thread-safe)
func (i *ProcessStartupInjector) SetFailWaitJobExit(v bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.failWaitJobExit = v
}

// GetFailWaitJobExit gets job wait failure injection state (thread-safe)
func (i *ProcessStartupInjector) GetFailWaitJobExit() bool {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.failWaitJobExit
}

// SetFailCloseJobHandle sets job handle close failure injection (thread-safe)
func (i *ProcessStartupInjector) SetFailCloseJobHandle(v bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.failCloseJobHandle = v
}

// GetFailCloseJobHandle gets job handle close failure injection state (thread-safe)
func (i *ProcessStartupInjector) GetFailCloseJobHandle() bool {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.failCloseJobHandle
}

// SetFailCloseProcessHandle sets process handle close failure injection (thread-safe)
func (i *ProcessStartupInjector) SetFailCloseProcessHandle(v bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.failCloseProcessHandle = v
}

// GetFailCloseProcessHandle gets process handle close failure injection state (thread-safe)
func (i *ProcessStartupInjector) GetFailCloseProcessHandle() bool {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.failCloseProcessHandle
}

// SetFailCloseStdHandles sets std handles close failure injection (thread-safe)
func (i *ProcessStartupInjector) SetFailCloseStdHandles(v bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.failCloseStdHandles = v
}

// GetFailCloseStdHandles gets std handles close failure injection state (thread-safe)
func (i *ProcessStartupInjector) GetFailCloseStdHandles() bool {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.failCloseStdHandles
}

// SetFailPipeDeferredClose sets pipe deferred close failure injection (thread-safe)
func (i *ProcessStartupInjector) SetFailPipeDeferredClose(v bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.failPipeDeferredClose = v
}

// GetFailPipeDeferredClose gets pipe deferred close failure injection state (thread-safe)
func (i *ProcessStartupInjector) GetFailPipeDeferredClose() bool {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.failPipeDeferredClose
}

var (
	// globalInjector is the package-level injection point
	globalInjector *ProcessStartupInjector
	injectorMu     sync.RWMutex
)

// SetProcessStartupInjector sets the global injection point for testing.
// Returns a function to restore the previous injector.
//
// Usage:
//
//	restore := SetProcessStartupInjector(injector)
//	defer restore()
func SetProcessStartupInjector(injector *ProcessStartupInjector) func() {
	injectorMu.Lock()
	defer injectorMu.Unlock()
	old := globalInjector
	globalInjector = injector
	return func() {
		injectorMu.Lock()
		defer injectorMu.Unlock()
		globalInjector = old
	}
}

// getInjector returns the current injector (may be nil)
func getInjector() *ProcessStartupInjector {
	injectorMu.RLock()
	defer injectorMu.RUnlock()
	return globalInjector
}

// recordCall tracks function calls for test assertions
func (i *ProcessStartupInjector) recordCall(name string) {
	if i == nil {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.callCounts == nil {
		i.callCounts = make(map[string]int)
	}
	i.callCounts[name]++
}

// GetCallCount returns the number of times a function was called
func (i *ProcessStartupInjector) GetCallCount(name string) int {
	if i == nil {
		return 0
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.callCounts[name]
}

// ResetCallCounts resets all call counters
func (i *ProcessStartupInjector) ResetCallCounts() {
	if i == nil {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	i.callCounts = make(map[string]int)
}

// NewProcessStartupInjector creates a new injector with all failures disabled
func NewProcessStartupInjector() *ProcessStartupInjector {
	return &ProcessStartupInjector{
		callCounts: make(map[string]int),
	}
}

// NewFailingProcessStartupInjector creates an injector with all failures enabled
func NewFailingProcessStartupInjector() *ProcessStartupInjector {
	i := &ProcessStartupInjector{
		callCounts: make(map[string]int),
	}
	i.SetFailCloseThreadHandle(true)
	i.SetFailCloseStdHandles(true)
	i.SetFailTerminateJob(true)
	i.SetFailWaitJobExit(true)
	i.SetFailCloseJobHandle(true)
	i.SetFailCloseProcessHandle(true)
	i.SetFailPipeImmediateClose(true)
	i.SetFailPipeDeferredClose(true)
	return i
}

// InjectedError represents an error injected by the test framework
type InjectedError struct {
	Operation string
	Cause     error
}

func (e *InjectedError) Error() string {
	return "injected failure: " + e.Operation + ": " + e.Cause.Error()
}

func (e *InjectedError) Unwrap() error {
	return e.Cause
}

// errInjectedFailure is a sentinel error for injected failures
var errInjectedFailure = errors.New("injected failure")

// InjectCloseThreadHandle wraps CloseHandle(thread) with failure injection.
// Returns the actual function or an injected failure.
func InjectCloseThreadHandle(actual func(windows.Handle) error) func(windows.Handle) error {
	return func(handle windows.Handle) error {
		if inj := getInjector(); inj != nil {
			inj.recordCall("CloseThreadHandle")
			if inj.GetFailCloseThreadHandle() {
				return &InjectedError{Operation: "CloseThreadHandle", Cause: errInjectedFailure}
			}
		}
		return actual(handle)
	}
}

// InjectCloseStdHandles wraps closeStdHandles with failure injection.
func InjectCloseStdHandles(actual func() error) func() error {
	return func() error {
		if inj := getInjector(); inj != nil {
			inj.recordCall("CloseStdHandles")
			if inj.GetFailCloseStdHandles() {
				return &InjectedError{Operation: "CloseStdHandles", Cause: errInjectedFailure}
			}
		}
		return actual()
	}
}

// InjectTerminateJob wraps TerminateJobObject with failure injection.
func InjectTerminateJob(actual func(windows.Handle, uint32) error) func(windows.Handle, uint32) error {
	return func(job windows.Handle, exitCode uint32) error {
		if inj := getInjector(); inj != nil {
			inj.recordCall("TerminateJobObject")
			if inj.GetFailTerminateJob() {
				return &InjectedError{Operation: "TerminateJobObject", Cause: errInjectedFailure}
			}
		}
		return actual(job, exitCode)
	}
}

// InjectWaitJobExit wraps waitJobExit with failure injection.
func InjectWaitJobExit(actual func(windows.Handle, time.Duration) error) func(windows.Handle, time.Duration) error {
	return func(job windows.Handle, timeout time.Duration) error {
		if inj := getInjector(); inj != nil {
			inj.recordCall("WaitJobExit")
			if inj.GetFailWaitJobExit() {
				return &InjectedError{Operation: "WaitJobExit", Cause: errInjectedFailure}
			}
		}
		return actual(job, timeout)
	}
}

// InjectCloseJobHandle wraps CloseHandle(job) with failure injection.
func InjectCloseJobHandle(actual func(windows.Handle) error) func(windows.Handle) error {
	return func(handle windows.Handle) error {
		if inj := getInjector(); inj != nil {
			inj.recordCall("CloseJobHandle")
			if inj.GetFailCloseJobHandle() {
				return &InjectedError{Operation: "CloseJobHandle", Cause: errInjectedFailure}
			}
		}
		return actual(handle)
	}
}

// InjectCloseProcessHandle wraps CloseHandle(process) with failure injection.
func InjectCloseProcessHandle(actual func(windows.Handle) error) func(windows.Handle) error {
	return func(handle windows.Handle) error {
		if inj := getInjector(); inj != nil {
			inj.recordCall("CloseProcessHandle")
			if inj.GetFailCloseProcessHandle() {
				return &InjectedError{Operation: "CloseProcessHandle", Cause: errInjectedFailure}
			}
		}
		return actual(handle)
	}
}

// InjectPipeImmediateClose wraps pipeCleanup.immediate() with failure injection.
func InjectPipeImmediateClose(actual func() error) func() error {
	return func() error {
		if inj := getInjector(); inj != nil {
			inj.recordCall("PipeImmediateClose")
			if inj.GetFailPipeImmediateClose() {
				return &InjectedError{Operation: "PipeImmediateClose", Cause: errInjectedFailure}
			}
		}
		return actual()
	}
}

// InjectPipeDeferredClose wraps pipeCleanup.deferred() with failure injection.
func InjectPipeDeferredClose(actual func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		if inj := getInjector(); inj != nil {
			inj.recordCall("PipeDeferredClose")
			if inj.GetFailPipeDeferredClose() {
				return &InjectedError{Operation: "PipeDeferredClose", Cause: errInjectedFailure}
			}
		}
		return actual(ctx)
	}
}
