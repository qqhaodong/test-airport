package kernel

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	kernelGuardianArg     = "--kernel-guardian"
	guardianReportedError = 70
	guardianStartTimeout  = 5 * time.Second
	guardianStopTimeout   = 2 * time.Second
	guardianTerminate     = 'T'
	guardianKill          = 'K'
)

func startPlatform(executable string, args, env []string, dir string, stdout, stderr io.Writer, ownsWorkDir bool) (childProcess, uintptr, func() error, error) {
	// Resolve as exec.Command did on the direct path, before changing directories.
	kernelCmd := exec.Command(executable, args...)
	if kernelCmd.Err != nil {
		return nil, 0, nil, kernelCmd.Err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, 0, nil, err
	}
	var workDir string
	var workDirFD *os.File
	if ownsWorkDir {
		workDir, err = filepath.Abs(dir)
		if err != nil {
			return nil, 0, nil, err
		}
		workDirFD, err = os.Open(workDir)
		if err != nil {
			return nil, 0, nil, err
		}
		defer workDirFD.Close()
	}
	owner, control, err := os.Pipe()
	if err != nil {
		return nil, 0, nil, err
	}
	defer owner.Close()
	ready, startup, err := os.Pipe()
	if err != nil {
		_ = control.Close()
		return nil, 0, nil, err
	}
	defer startup.Close()
	if err := ready.SetReadDeadline(time.Now().Add(guardianStartTimeout)); err != nil {
		_ = ready.Close()
		_ = control.Close()
		return nil, 0, nil, err
	}

	cmd := exec.Command(self, append([]string{kernelGuardianArg, workDir, kernelCmd.Path}, args...)...)
	cmd.Dir = dir
	cmd.Env = slices.DeleteFunc(append(os.Environ(), env...), func(entry string) bool {
		return strings.HasPrefix(entry, "IPCHECK_TOKEN=")
	})
	cmd.ExtraFiles = []*os.File{owner, startup}
	if workDirFD != nil {
		cmd.ExtraFiles = append(cmd.ExtraFiles, workDirFD)
	}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.WaitDelay = guardianStopTimeout
	if err := cmd.Start(); err != nil {
		_ = ready.Close()
		_ = control.Close()
		return nil, 0, nil, fmt.Errorf("启动内核守卫失败: %w", err)
	}
	_ = startup.Close()
	var pid uint32
	startErr := binary.Read(ready, binary.LittleEndian, &pid)
	child := &darwinChildProcess{pid: int(pid), control: control, done: make(chan struct{})}
	go child.reap(cmd, ready, startErr == nil)
	if startErr != nil {
		_ = control.Close()
		cause := fmt.Errorf("内核启动握手失败: %w", startErr)
		select {
		case <-child.done:
			if child.cleanupErr == nil {
				return nil, 0, nil, cause
			}
		case <-time.After(guardianStopTimeout):
		}
		cleanup := newCleanupHandle(cmd.Process.Pid, func() error {
			<-child.done
			return child.cleanupErr
		})
		return nil, 0, nil, &StartError{Cause: cause, Cleanup: cleanup}
	}
	return child, 0, nil, nil
}

type darwinChildProcess struct {
	pid        int
	control    *os.File
	done       chan struct{}
	waitErr    error
	cleanupErr error
}

func (p *darwinChildProcess) reap(cmd *exec.Cmd, report *os.File, started bool) {
	defer close(p.done)
	defer p.control.Close()
	defer report.Close()
	p.waitErr = cmd.Wait()
	switch cmd.ProcessState.ExitCode() {
	case 0:
		if !started {
			return
		}
		// The guardian has exited and no child inherits the report pipe.
		if err := report.SetReadDeadline(time.Time{}); err != nil {
			p.waitErr = errors.Join(p.waitErr, err)
			return
		}
		var raw uint32
		if err := binary.Read(report, binary.LittleEndian, &raw); err != nil {
			p.waitErr = errors.Join(p.waitErr, fmt.Errorf("读取内核退出状态: %w", err))
			return
		}
		state := syscall.WaitStatus(raw)
		if state.Signaled() {
			p.waitErr = errors.Join(p.waitErr, fmt.Errorf("内核进程被信号 %s 终止", state.Signal()))
		} else if state.ExitStatus() != 0 {
			p.waitErr = errors.Join(p.waitErr, fmt.Errorf("内核进程退出码 %d", state.ExitStatus()))
		}
	case guardianReportedError:
		// This status still confirms that no kernel group members remain.
	default:
		p.cleanupErr = fmt.Errorf("kernel: 内核守卫意外退出: %w", p.waitErr)
	}
}

func (p *darwinChildProcess) PID() int { return p.pid }

func (p *darwinChildProcess) Wait() error {
	<-p.done
	return p.waitErr
}

func (p *darwinChildProcess) Close() error { return nil }

func (p *darwinChildProcess) Kill() error {
	return p.send(guardianKill)
}

func (p *darwinChildProcess) send(command byte) error {
	_, err := p.control.Write([]byte{command})
	if errors.Is(err, os.ErrClosed) || errors.Is(err, syscall.EPIPE) {
		// The guardian can finish between any two commands. Wait for its result.
		return nil
	}
	return err
}

func (p *darwinChildProcess) stop(ctx context.Context, grace time.Duration) error {
	select {
	case <-p.done:
		return p.cleanupErr
	default:
	}
	if err := p.send(guardianTerminate); err != nil {
		return err
	}
	timer := time.NewTimer(grace)
	defer timer.Stop()
	select {
	case <-p.done:
		return p.cleanupErr
	case <-ctx.Done():
	case <-timer.C:
	}
	if err := p.Kill(); err != nil {
		return err
	}
	select {
	case <-p.done:
		return p.cleanupErr
	case <-time.After(guardianStopTimeout):
		return errors.New("kernel: 内核守卫尚未确认进程组退出")
	}
}
