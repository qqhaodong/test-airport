//go:build windows

package kernel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// serialWriter wraps an io.Writer with a mutex for safe concurrent access
// when the same writer is used for both stdout and stderr (like os/exec does).
type serialWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (sw *serialWriter) Write(p []byte) (int, error) {
	sw.mu.Lock()
	defer sw.mu.Unlock()
	return sw.w.Write(p)
}

// interfacesEqual safely checks if two interface values are equal.
// Returns false if the values are not comparable (like os/exec does).
// This avoids panic when comparing interfaces with non-comparable dynamic types.
func interfacesEqual(a, b interface{}) bool {
	if a == nil || b == nil {
		return a == b
	}
	v1 := reflect.ValueOf(a)
	v2 := reflect.ValueOf(b)
	if v1.Type() != v2.Type() {
		return false
	}
	// Check if the type is comparable
	if !v1.Type().Comparable() {
		return false
	}
	return a == b
}

// copyResult tracks the outcome of a pipe copy goroutine.
type copyResult struct {
	reader *os.File
	done   chan error // nil on success, error on copy failure
}

// pipeCleanup separates immediate and deferred pipe cleanup phases.
type pipeCleanup struct {
	// immediate closes parent-side write ends so EOF can eventually occur.
	immediate func() error
	// deferred boundedly waits for copy goroutines with context budget and closes readers.
	deferred func(ctx context.Context) error
}

// startPlatform 是 Windows 专用的进程启动路径。
// 使用 STARTUPINFOEX + PROC_THREAD_ATTRIBUTE_JOB_LIST 原子创建进程并分配到 Job。
// 返回：创建时句柄 owner、Job 句柄、deferred stdio cleanup、error。
func startPlatform(binary string, args, env []string, dir string, stdout, stderr io.Writer, _ bool) (childProcess, uintptr, func() error, error) {
	// 需要将 io.Writer 转换为 *os.File（CreateProcessW 需要文件句柄）
	stdoutFile, stderrFile, pipeCleanup, err := writerToFile(stdout, stderr)
	if err != nil {
		return nil, 0, nil, fmt.Errorf("准备输出重定向失败: %w", err)
	}

	process, jobHandle, startErr := createProcessInJob(binary, args, env, dir, stdoutFile, stderrFile)
	if startErr != nil {
		// Process creation failed: clean up everything immediately with bounded wait
		immediateErr := pipeCleanup.immediate()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		deferredErr := pipeCleanup.deferred(ctx)
		
		// Check if underlying error has pending cleanup (from proc_windows.go)
		combinedCleanup := pipeCleanup.immediate // fallback
		_ = combinedCleanup // silence unused
		
		// If error contains StartError with CleanupHandle, combine with pipe cleanup
		if cleanupHandle, hasPending := HasPendingCleanup(startErr); hasPending {
			// Create combined cleanup: wait for underlying cleanup first, then pipe cleanup
			combinedCleanupFn := func() error {
				var combinedErr error
				// 1. Wait for underlying process cleanup (bounded)
				if waitErr := cleanupHandle.Wait(30 * time.Second); waitErr != nil {
					combinedErr = errors.Join(combinedErr, fmt.Errorf("wait for underlying process cleanup: %w", waitErr))
					return combinedErr // Cannot proceed if process still alive
				}
				// 2. Close parent write ends (idempotent)
				if err := pipeCleanup.immediate(); err != nil {
					combinedErr = errors.Join(combinedErr, fmt.Errorf("close parent write ends: %w", err))
				}
				// 3. Deferred pipe cleanup with context
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				if err := pipeCleanup.deferred(ctx); err != nil {
					combinedErr = errors.Join(combinedErr, fmt.Errorf("deferred pipe cleanup: %w", err))
				}
				return combinedErr
			}
			
			return nil, 0, nil, &StartError{
				Cause:   errors.Join(fmt.Errorf("启动内核失败: %w", startErr), immediateErr, deferredErr),
				Cleanup: newCleanupHandle(0, combinedCleanupFn),
			}
		}
		
		return nil, 0, nil, errors.Join(fmt.Errorf("启动内核失败: %w", startErr), immediateErr, deferredErr)
	}

	// Process created successfully: close write ends immediately so descendants can't prevent EOF
	immediateErr := pipeCleanup.immediate()
	if immediateErr == nil {
		// Return process with deferred cleanup to be called during Stop
		return process, uintptr(jobHandle), func() error {
			// Provide a reasonable default timeout for deferred cleanup if called without context
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			return pipeCleanup.deferred(ctx)
		}, nil
	}

	// Immediate cleanup failed: terminate the started process and clean up fully
	ownedJob := uintptr(jobHandle)
	var processWaited bool  // Track if process.Wait() was called (idempotent)

	cleanupStartedProcess := func() error {
		var cleanupErr error

		// 1. Try to close write ends again (might succeed on retry)
		if retryErr := pipeCleanup.immediate(); retryErr != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("retry close parent write ends: %w", retryErr))
		}

		// 2. Kill process group if job still owned
		if ownedJob != 0 {
			if err := killGroup(ownedJob, process); err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("terminate process Job after stdio cleanup failure: %w", err))
			}
		}

		// 3. Wait for job exit with bounded timeout
		jobExitSuccess := false
		if ownedJob != 0 {
			if err := waitJobExit(ownedJob, 2*time.Second); err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("wait for process Job after stdio cleanup failure: %w", err))
				// Job wait failed - keep ownedJob non-zero for retry, don't close handle yet
			} else {
				jobExitSuccess = true
			}
		}

		// 4. Wait for process exit (only if job wait succeeded, and only once)
		if jobExitSuccess && !processWaited {
			if err := process.Wait(); err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("wait for process after stdio cleanup failure: %w", err))
			}
			processWaited = true
		} else if !jobExitSuccess && ownedJob != 0 {
			// Job wait failed - skip process.Wait() to avoid blocking
			// Keep trying on next retry
		}

		// 5. Close job handle ONLY if wait succeeded
		if jobExitSuccess && ownedJob != 0 {
			closeJob := InjectCloseJobHandle(func(h windows.Handle) error {
				return windows.CloseHandle(h)
			})
			if err := closeJob(windows.Handle(ownedJob)); err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("close process Job handle: %w", err))
			} else {
				ownedJob = 0
			}
		}

		// 6. Close process handle only if job is closed
		if ownedJob == 0 {
			if err := process.Close(); err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("close process handle: %w", err))
			}
		}

		// 7. Deferred pipe cleanup
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := pipeCleanup.deferred(ctx); err != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("retry closing temporary stdio: %w", err))
		}

		return cleanupErr
	}
	
	// Attempt cleanup once synchronously
	cleanupErr := cleanupStartedProcess()
	if cleanupErr != nil {
		// Cleanup failed - create CleanupHandle for ongoing ownership
		handle := newCleanupHandle(process.PID(), cleanupStartedProcess)
		return nil, 0, nil, &StartError{
			Cause:   fmt.Errorf("启动内核后关闭父侧写端失败: %w", immediateErr),
			Cleanup: handle,
		}
	}
	
	// Cleanup succeeded immediately
	return nil, 0, nil, errors.Join(
		fmt.Errorf("启动内核后关闭父侧写端失败: %w", immediateErr),
		cleanupErr,
	)
}

// writerToFile 将 io.Writer 转换为 *os.File（用于 CreateProcessW 的句柄重定向）。
// 返回 immediate cleanup（关闭写端）和 deferred cleanup（等待 goroutine、关闭读端）。
func writerToFile(stdout, stderr io.Writer) (*os.File, *os.File, *pipeCleanup, error) {
	var stdoutFile, stderrFile *os.File
	var tempFiles []*os.File
	var copyResults []*copyResult

	// Detect shared writer and wrap with serialization (like os/exec)
	// Use interfacesEqual to avoid panic if the type is not comparable
	if stdout != nil && stderr != nil && interfacesEqual(stdout, stderr) {
		// Same writer instance: wrap it to serialize concurrent writes
		if _, isFile := stdout.(*os.File); !isFile {
			shared := &serialWriter{w: stdout}
			stdout = shared
			stderr = shared
		}
	}

	immediateCleanup := func() error {
		var cleanupErr error
		for i, f := range tempFiles {
			if f != nil {
				if err := f.Close(); err != nil {
					if errors.Is(err, os.ErrClosed) {
						tempFiles[i] = nil
					} else {
						cleanupErr = errors.Join(cleanupErr, fmt.Errorf("close temporary stdio file %d: %w", i, err))
					}
				} else {
					tempFiles[i] = nil
				}
			}
		}
		return cleanupErr
	}

	immediateCleanupWrapped := InjectPipeImmediateClose(immediateCleanup)

	deferredCleanup := func(ctx context.Context) error {
		var cleanupErr error
		var copyErrs []error

		// Wait for all copy goroutines with single context deadline
		for _, result := range copyResults {
			select {
			case copyErr := <-result.done:
				if copyErr != nil && !errors.Is(copyErr, io.EOF) {
					copyErrs = append(copyErrs, copyErr)
				}
			case <-ctx.Done():
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("stdio copy timeout: %w", ctx.Err()))
			}

			// Close reader immediately after copy finishes or timeout
			if result.reader != nil {
				if err := result.reader.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
					cleanupErr = errors.Join(cleanupErr, fmt.Errorf("close pipe reader: %w", err))
				}
			}
		}

		// Report copy errors (not discarded)
		for _, copyErr := range copyErrs {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("stdio copy: %w", copyErr))
		}

		return cleanupErr
	}

	deferredCleanupWrapped := InjectPipeDeferredClose(deferredCleanup)

	cleanup := &pipeCleanup{
		immediate: immediateCleanupWrapped,
		deferred:  deferredCleanupWrapped,
	}

	// 处理 stdout
	if stdout != nil {
		if f, ok := stdout.(*os.File); ok {
			stdoutFile = f
		} else {
			// 非文件类型：创建临时管道
			r, w, err := os.Pipe()
			if err != nil {
				immediateErr := immediateCleanup()
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				deferredErr := deferredCleanup(ctx)
				return nil, nil, cleanup, errors.Join(
					fmt.Errorf("创建 stdout 管道失败: %w", err), immediateErr, deferredErr)
			}
			stdoutFile = w
			tempFiles = append(tempFiles, w)

			result := &copyResult{
				reader: r,
				done:   make(chan error, 1),
			}
			copyResults = append(copyResults, result)

			// 启动 goroutine 转发数据
			// 注意：必须在 io.Copy 完成后立即关闭 reader，
			// 否则如果 writer 失败，子进程写入超过管道容量时会被阻塞
			go func() {
				_, err := io.Copy(stdout, r)
				// 立即关闭 reader，确保子进程不会被阻塞
				closeErr := r.Close()
				// 如果 io.Copy 失败，使用该错误；否则使用 close 错误
				if err != nil {
					result.done <- err
				} else if closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
					result.done <- closeErr
				} else {
					result.done <- nil
				}
				close(result.done)
			}()
		}
	}

	// 处理 stderr
	if stderr != nil {
		if f, ok := stderr.(*os.File); ok {
			stderrFile = f
		} else {
			r, w, err := os.Pipe()
			if err != nil {
				immediateErr := immediateCleanup()
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				deferredErr := deferredCleanup(ctx)
				return nil, nil, cleanup, errors.Join(
					fmt.Errorf("创建 stderr 管道失败: %w", err), immediateErr, deferredErr)
			}
			stderrFile = w
			tempFiles = append(tempFiles, w)

			result := &copyResult{
				reader: r,
				done:   make(chan error, 1),
			}
			copyResults = append(copyResults, result)

			go func() {
				_, err := io.Copy(stderr, r)
				// 立即关闭 reader，确保子进程不会被阻塞
				closeErr := r.Close()
				// 如果 io.Copy 失败，使用该错误；否则使用 close 错误
				if err != nil {
					result.done <- err
				} else if closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
					result.done <- closeErr
				} else {
					result.done <- nil
				}
				close(result.done)
			}()
		}
	}

	return stdoutFile, stderrFile, cleanup, nil
}
