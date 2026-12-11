package kernel

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestGuardianReportsKernelExitWithoutRemovingCallerDirectory(t *testing.T) {
	dir := t.TempDir()
	process, err := Start("/bin/sh", []string{"-c", "exit 7"}, nil, dir, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-process.done:
	case <-time.After(3 * time.Second):
		t.Fatal("guardian did not reap exited kernel")
	}
	if process.err == nil || !strings.Contains(process.err.Error(), "内核进程退出码 7") {
		t.Fatalf("kernel exit code was lost: %v", process.err)
	}
	if err := process.Stop(context.Background(), time.Second); err != nil {
		t.Fatalf("kernel exit should not cause cleanup to fail: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("caller-owned working directory changed: %v", err)
	}
}

func TestGuardianPreservesReplacementDirectory(t *testing.T) {
	workDir := filepath.Join(t.TempDir(), "listener")
	if err := os.Mkdir(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	process, err := startKernelProcess("/bin/sleep", []string{"30"}, nil, workDir, nil, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = process.Stop(context.Background(), 0) }()
	if err := os.Rename(workDir, workDir+"-previous"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := process.Stop(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(workDir); err != nil {
		t.Fatalf("guardian removed a different directory: %v", err)
	}
}

func TestGuardianLeavesSameExecutableInAnotherSessionRunning(t *testing.T) {
	unrelated := exec.Command("/bin/sleep", "30")
	unrelated.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := unrelated.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = unrelated.Process.Kill()
		_ = unrelated.Wait()
	}()
	process, err := Start("/bin/sleep", []string{"30"}, nil, t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Stop(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
	if err := unrelated.Process.Signal(syscall.Signal(0)); err != nil {
		t.Fatalf("unrelated process was stopped: %v", err)
	}
}
