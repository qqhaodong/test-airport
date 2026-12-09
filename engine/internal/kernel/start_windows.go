//go:build windows

package kernel

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

// startPlatform 是 Windows 专用的进程启动路径。
// 使用 STARTUPINFOEX + PROC_THREAD_ATTRIBUTE_JOB_LIST 原子创建进程并分配到 Job。
// 返回：创建时句柄 owner、Job 句柄、error。
func startPlatform(binary string, args, env []string, dir string, stdout, stderr io.Writer) (childProcess, uintptr, error) {
	// 需要将 io.Writer 转换为 *os.File（CreateProcessW 需要文件句柄）
	stdoutFile, stderrFile, cleanup, err := writerToFile(stdout, stderr)
	if err != nil {
		return nil, 0, fmt.Errorf("准备输出重定向失败: %w", err)
	}

	process, jobHandle, startErr := createProcessInJob(binary, args, env, dir, stdoutFile, stderrFile)
	stdioErr := cleanup()
	if startErr != nil {
		return nil, 0, errors.Join(fmt.Errorf("启动内核失败: %w", startErr), stdioErr)
	}
	if stdioErr == nil {
		return process, uintptr(jobHandle), nil
	}

	ownedJob := uintptr(jobHandle)
	cleanupStartedProcess := func() error {
		var cleanupErr error
		if ownedJob != 0 {
			if err := killGroup(ownedJob, process); err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("terminate process Job after stdio cleanup failure: %w", err))
			}
			if err := waitJobExit(ownedJob, 2*time.Second); err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("wait for process Job after stdio cleanup failure: %w", err))
			}
		}
		if err := process.Wait(); err != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("wait for process after stdio cleanup failure: %w", err))
		}
		if ownedJob != 0 {
			if err := windows.CloseHandle(windows.Handle(ownedJob)); err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("close process Job after stdio cleanup failure: %w", err))
			} else {
				ownedJob = 0
			}
		}
		if ownedJob == 0 {
			if err := process.Close(); err != nil {
				cleanupErr = errors.Join(cleanupErr, fmt.Errorf("close process after stdio cleanup failure: %w", err))
			}
		}
		if err := cleanup(); err != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("retry closing temporary stdio: %w", err))
		}
		return cleanupErr
	}
	cleanupErr := cleanupStartedProcess()
	if cleanupErr != nil {
		retryStartupCleanup(cleanupStartedProcess)
	}
	return nil, 0, errors.Join(
		fmt.Errorf("启动内核后清理临时输出管道失败: %w", stdioErr),
		cleanupErr,
	)
}

// writerToFile 将 io.Writer 转换为 *os.File（用于 CreateProcessW 的句柄重定向）。
// cleanup 返回每个临时句柄的关闭错误，并等待输出转发 goroutine 结束。
func writerToFile(stdout, stderr io.Writer) (*os.File, *os.File, func() error, error) {
	var stdoutFile, stderrFile *os.File
	var tempFiles []*os.File
	var readers []*os.File
	var copyDone []chan struct{}

	cleanup := func() error {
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
		for _, done := range copyDone {
			select {
			case <-done:
			case <-time.After(2 * time.Second):
				cleanupErr = errors.Join(cleanupErr, errors.New("stdio copy goroutine did not stop after pipe closure"))
			}
		}
		for i, reader := range readers {
			if reader != nil {
				if err := reader.Close(); err != nil {
					if errors.Is(err, os.ErrClosed) {
						readers[i] = nil
					} else {
						cleanupErr = errors.Join(cleanupErr, fmt.Errorf("close temporary stdio reader %d: %w", i, err))
					}
				} else {
					readers[i] = nil
				}
			}
		}
		return cleanupErr
	}

	// 处理 stdout
	if stdout != nil {
		if f, ok := stdout.(*os.File); ok {
			stdoutFile = f
		} else {
			// 非文件类型：创建临时管道
			r, w, err := os.Pipe()
			if err != nil {
				return nil, nil, cleanup, errors.Join(fmt.Errorf("创建 stdout 管道失败: %w", err), cleanup())
			}
			stdoutFile = w
			tempFiles = append(tempFiles, w)
			readers = append(readers, r)
			done := make(chan struct{})
			copyDone = append(copyDone, done)

			// 启动 goroutine 转发数据
			go func() {
				defer close(done)
				_, _ = io.Copy(stdout, r)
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
				return nil, nil, cleanup, errors.Join(fmt.Errorf("创建 stderr 管道失败: %w", err), cleanup())
			}
			stderrFile = w
			tempFiles = append(tempFiles, w)
			readers = append(readers, r)
			done := make(chan struct{})
			copyDone = append(copyDone, done)

			go func() {
				defer close(done)
				_, _ = io.Copy(stderr, r)
			}()
		}
	}

	return stdoutFile, stderrFile, cleanup, nil
}
