//go:build !windows && !darwin

package kernel

import (
	"fmt"
	"io"
	"os"
	"os/exec"
)

// startPlatform 是 Unix 专用的进程启动路径。
// 使用标准 os/exec，进程组由 Setpgid 自动管理。
// 返回：进程控制器、进程组标识、deferred stdio cleanup（Unix 为 nil）、error。
func startPlatform(binary string, args, env []string, dir string, stdout, stderr io.Writer, _ bool) (childProcess, uintptr, func() error, error) {
	cmd := exec.Command(binary, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.SysProcAttr = sysProcAttr()

	if err := cmd.Start(); err != nil {
		return nil, 0, nil, fmt.Errorf("启动内核失败: %w", err)
	}

	jobHandle, err := postSpawnSetup(cmd.Process, 0)
	if err != nil {
		// 初始化失败：杀进程、等待回收、返回错误
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		return nil, 0, nil, fmt.Errorf("进程初始化失败: %w", err)
	}

	// Unix: os/exec manages stdio pipes automatically; no deferred cleanup needed
	return unixChildProcess{process: cmd.Process}, jobHandle, nil, nil
}

type unixChildProcess struct {
	process *os.Process
}

func (p unixChildProcess) PID() int {
	if p.process == nil {
		return 0
	}
	return p.process.Pid
}

func (p unixChildProcess) Wait() error {
	if p.process == nil {
		return fmt.Errorf("kernel: nil Unix process")
	}
	_, err := p.process.Wait()
	return err
}

func (p unixChildProcess) Kill() error {
	if p.process == nil {
		return fmt.Errorf("kernel: nil Unix process")
	}
	return p.process.Kill()
}

func (unixChildProcess) Close() error {
	return nil
}
