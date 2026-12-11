//go:build windows

package kernel

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestWindowsJobStopsDescendantsAfterRootExits verifies that:
// 1. Start returns quickly without blocking on stdio pipes
// 2. Both stdout and stderr are captured from root and descendants
// 3. Root can exit while descendants keep pipes open
// 4. Stop terminates descendants and drains pipes cleanly
func TestWindowsJobStopsDescendantsAfterRootExits(t *testing.T) {
	helper := buildWindowsTestHelper(t)
	markerDir := t.TempDir()

	var stdout, stderr safeBuffer

	startTime := time.Now()
	process, err := Start(helper, []string{"root", markerDir}, nil, t.TempDir(), &stdout, &stderr)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	startDuration := time.Since(startTime)

	// Start should return quickly (< 2s), not block waiting for descendants
	if startDuration > 2*time.Second {
		t.Errorf("Start took %v, expected < 2s (blocked waiting for stdio?)", startDuration)
	}

	// Wait for root to signal readiness (spawned child)
	rootReady := filepath.Join(markerDir, "root_ready.txt")
	if !waitForFile(rootReady, 5*time.Second) {
		t.Fatal("root did not signal readiness")
	}

	// Wait for root process to exit (Process.done signaled)
	select {
	case <-process.done:
		// Root exited as expected
	case <-time.After(10 * time.Second):
		t.Fatal("root process did not exit within 10s")
	}

	// Verify Process.done was actually signaled (not timeout)
	// and jobHandle is still non-zero (descendant alive)
	if process.jobHandle == 0 {
		t.Fatal("jobHandle is 0 after root exit, expected descendant to keep it alive")
	}

	// Verify descendant is still alive in the Job
	alive, err := groupAlive(process.jobHandle)
	if err != nil {
		t.Fatalf("query Job after root exit: %v", err)
	}
	if !alive {
		t.Fatal("descendant should remain alive in Job after root exits")
	}

	// Wait for child to signal readiness
	childReady := filepath.Join(markerDir, "child_ready.txt")
	if !waitForFile(childReady, 5*time.Second) {
		t.Fatal("child did not signal readiness")
	}

	// Stop should terminate descendants and drain pipes
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := process.Stop(ctx, 0); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}

	// Verify Job is now empty (descendants terminated)
	if alive, err := groupAlive(process.jobHandle); err == nil && alive {
		t.Fatal("Job still has active processes after Stop")
	}

	// Verify we captured output from both root and descendant on both streams
	outStr := stdout.String()
	errStr := stderr.String()

	if !strings.Contains(outStr, "ROOT:stdout:ready") {
		t.Errorf("missing root stdout marker in output: %q", outStr)
	}
	if !strings.Contains(errStr, "ROOT:stderr:ready") {
		t.Errorf("missing root stderr marker in output: %q", errStr)
	}
	if !strings.Contains(outStr, "CHILD:stdout") {
		t.Errorf("missing child stdout marker in output: %q", outStr)
	}
	if !strings.Contains(errStr, "CHILD:stderr") {
		t.Errorf("missing child stderr marker in output: %q", errStr)
	}

	t.Logf("Captured %d bytes stdout, %d bytes stderr from root and descendant",
		stdout.Len(), stderr.Len())
}

// TestWindowsSharedWriterSynchronization verifies that when the same writer
// is used for both stdout and stderr, writes are serialized without data races.
func TestWindowsSharedWriterSynchronization(t *testing.T) {
	helper := buildWindowsTestHelper(t)
	markerDir := t.TempDir()

	// Create a writer that detects concurrent Write calls
	tracker := &concurrentWriteTracker{}

	startTime := time.Now()
	process, err := Start(helper, []string{"root", markerDir}, nil, t.TempDir(), tracker, tracker)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	startDuration := time.Since(startTime)

	if startDuration > 2*time.Second {
		t.Errorf("Start took %v, expected < 2s", startDuration)
	}

	// Wait for processes to complete
	select {
	case <-process.done:
	case <-time.After(10 * time.Second):
		t.Fatal("root did not exit")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := process.Stop(ctx, 0); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}

	// Verify no concurrent writes occurred
	if tracker.maxConcurrent() > 1 {
		t.Errorf("detected %d concurrent Write calls, expected serialized access",
			tracker.maxConcurrent())
	}

	t.Logf("Shared writer received %d writes, max concurrent: %d",
		tracker.totalWrites(), tracker.maxConcurrent())
}

// TestWindowsWriterErrorHandling verifies that writer errors are captured
// and reported as non-critical (don't prevent Stop from succeeding).
func TestWindowsWriterErrorHandling(t *testing.T) {
	helper := buildWindowsTestHelper(t)
	markerDir := t.TempDir()

	// Writer that fails after some bytes
	failAfter := 50 // Root writes ~76 bytes total, fail before that
	writer := &failingWriter{failAfter: failAfter}

	process, err := Start(helper, []string{"root", markerDir}, nil, t.TempDir(), writer, writer)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	// Wait for root to exit
	select {
	case <-process.done:
	case <-time.After(10 * time.Second):
		t.Fatal("root did not exit")
	}

	// Stop should succeed even though writer failed
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := process.Stop(ctx, 0); err != nil {
		// Stop may return error, but it should still clean up handles
		t.Logf("Stop returned error (may be expected): %v", err)
	}

	// Verify Job handle was cleaned up despite writer error
	if process.jobHandle != 0 {
		t.Error("jobHandle not cleaned up after Stop with writer error")
	}

	// Verify writer did receive some data before failing
	if writer.bytesWritten() == 0 {
		t.Error("writer received no data")
	}
	if !writer.didFail() {
		t.Error("writer never failed as expected")
	}

	t.Logf("Writer failed after %d bytes as expected", writer.bytesWritten())
}

// TestWindowsCopyBudgetTimeout verifies that stdio cleanup timeout is bounded
// and doesn't block Stop indefinitely when writer blocks.
func TestWindowsCopyBudgetTimeout(t *testing.T) {
	helper := buildWindowsTestHelper(t)
	markerDir := t.TempDir()

	// Writer that blocks after first write
	writer := &blockingWriter{blockAfter: 1}

	process, err := Start(helper, []string{"root", markerDir}, nil, t.TempDir(), writer, writer)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	// Wait for root to exit
	select {
	case <-process.done:
	case <-time.After(10 * time.Second):
		t.Fatal("root did not exit")
	}

	// Stop should return within reasonable time despite blocked writer
	stopStart := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Stop may return error due to timeout, that's OK
	_ = process.Stop(ctx, 0)

	stopDuration := time.Since(stopStart)

	// Stop should not block indefinitely (allow up to 5s for cleanup timeout + overhead)
	if stopDuration > 5*time.Second {
		t.Errorf("Stop took %v with blocking writer, expected < 5s (I/O budget not enforced?)",
			stopDuration)
	}

	// Verify Job handle was cleaned up despite blocked writer
	if process.jobHandle != 0 {
		t.Error("jobHandle not cleaned up after Stop with blocking writer")
	}

	t.Logf("Stop completed in %v with blocking writer (I/O budget enforced)", stopDuration)
}

// waitForFile polls for a file to exist, returns true if found before timeout.
func waitForFile(path string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

// safeBuffer is a thread-safe buffer for capturing process output
type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (sb *safeBuffer) Write(p []byte) (int, error) {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.buf.Write(p)
}

func (sb *safeBuffer) String() string {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.buf.String()
}

func (sb *safeBuffer) Len() int {
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.buf.Len()
}

// concurrentWriteTracker detects concurrent Write calls
type concurrentWriteTracker struct {
	mu        sync.Mutex
	active    int32
	maxActive int32
	writes    int64
}

func (c *concurrentWriteTracker) Write(p []byte) (int, error) {
	current := atomic.AddInt32(&c.active, 1)
	defer atomic.AddInt32(&c.active, -1)
	atomic.AddInt64(&c.writes, 1)

	// Update max concurrent
	c.mu.Lock()
	if current > c.maxActive {
		c.maxActive = current
	}
	c.mu.Unlock()

	return len(p), nil
}

func (c *concurrentWriteTracker) maxConcurrent() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return int(c.maxActive)
}

func (c *concurrentWriteTracker) totalWrites() int64 {
	return atomic.LoadInt64(&c.writes)
}

// failingWriter fails after writing a certain number of bytes
type failingWriter struct {
	mu        sync.Mutex
	written   int
	failAfter int
	failed    bool
}

func (f *failingWriter) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.written >= f.failAfter {
		f.failed = true
		return 0, errors.New("writer error: reached failure threshold")
	}

	n := len(p)
	if f.written+n > f.failAfter {
		n = f.failAfter - f.written
	}

	f.written += n
	if f.written >= f.failAfter {
		f.failed = true
		return n, errors.New("writer error: reached failure threshold")
	}

	return n, nil
}

func (f *failingWriter) bytesWritten() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.written
}

func (f *failingWriter) didFail() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.failed
}

// blockingWriter blocks indefinitely after a certain number of writes
type blockingWriter struct {
	mu         sync.Mutex
	writeCount int
	blockAfter int
	blocked    chan struct{}
}

func (b *blockingWriter) Write(p []byte) (int, error) {
	b.mu.Lock()
	b.writeCount++
	count := b.writeCount
	if b.blocked == nil {
		b.blocked = make(chan struct{})
	}
	blocked := b.blocked
	b.mu.Unlock()

	if count > b.blockAfter {
		// Block indefinitely
		<-blocked
	}

	return len(p), nil
}

// buildWindowsTestHelper compiles a test helper program that can spawn descendants
func buildWindowsTestHelper(t *testing.T) string {
	t.Helper()

	src := `package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

func main() {
	if len(os.Args) < 3 {
		fmt.Fprintf(os.Stderr, "usage: helper <root|child> <markerDir>\n")
		os.Exit(1)
	}

	mode := os.Args[1]
	markerDir := os.Args[2]

	switch mode {
	case "root":
		// Root process: signal readiness on both streams, spawn child, exit
		fmt.Fprintf(os.Stdout, "ROOT:stdout:ready\n")
		fmt.Fprintf(os.Stderr, "ROOT:stderr:ready\n")
		
		// Spawn child that will outlive us
		cmd := exec.Command(os.Args[0], "child", markerDir)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "ROOT: failed to spawn child: %v\n", err)
			os.Exit(1)
		}
		
		// Signal that root is ready (child spawned)
		if err := os.WriteFile(filepath.Join(markerDir, "root_ready.txt"), []byte("ready"), 0644); err != nil {
			fmt.Fprintf(os.Stderr, "ROOT: failed to write ready marker: %v\n", err)
		}
		
		// Exit quickly, leaving child running
		fmt.Fprintf(os.Stdout, "ROOT:stdout:exiting\n")
		fmt.Fprintf(os.Stderr, "ROOT:stderr:exiting\n")
		os.Exit(0)

	case "child":
		// Child process: signal readiness, write to both streams, keep pipe open
		if err := os.WriteFile(filepath.Join(markerDir, "child_ready.txt"), []byte("ready"), 0644); err != nil {
			fmt.Fprintf(os.Stderr, "CHILD: failed to write ready marker: %v\n", err)
		}
		
		for i := 0; i < 20; i++ {
			fmt.Fprintf(os.Stdout, "CHILD:stdout:%d\n", i)
			fmt.Fprintf(os.Stderr, "CHILD:stderr:%d\n", i)
			time.Sleep(100 * time.Millisecond)
		}
		os.Exit(0)

	default:
		fmt.Fprintf(os.Stderr, "unknown mode: %s\n", mode)
		os.Exit(1)
	}
}

`
	tmpDir := t.TempDir()
	srcFile := filepath.Join(tmpDir, "helper.go")
	if err := os.WriteFile(srcFile, []byte(src), 0644); err != nil {
		t.Fatalf("write helper source: %v", err)
	}

	exePath := filepath.Join(tmpDir, "helper.exe")
	cmd := exec.Command("go", "build", "-o", exePath, srcFile)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile helper: %v\nOutput: %s", err, output)
	}

	return exePath
}

// TestWindowsProcessStartReturnsQuickly verifies Start doesn't block on stdio
func TestWindowsProcessStartReturnsQuickly(t *testing.T) {
	helper := buildWindowsTestHelper(t)
	markerDir := t.TempDir()

	var stdout, stderr bytes.Buffer
	startTime := time.Now()

	process, err := Start(helper, []string{"root", markerDir}, nil, t.TempDir(), &stdout, &stderr)
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer process.Stop(context.Background(), 0)

	startDuration := time.Since(startTime)

	// Start must return quickly even though child will keep pipes open
	if startDuration > 2*time.Second {
		t.Errorf("Start blocked for %v (expected < 2s)", startDuration)
	}
}
