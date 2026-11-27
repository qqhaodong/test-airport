//go:build !windows

package kernel

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 审查意见的核心场景：Stop 只杀主进程是不够的。
//
// 这里用真实的 shell 造两种「派生子进程」的形态：
//  1. 主进程和子进程都忽略 SIGTERM —— 宽限期到必须整组 SIGKILL；
//  2. 主进程立刻退出，只留下一个忽略 SIGTERM 的子进程 —— 主进程没了，
//     组还在，Stop 依然要把它清掉（老实现一进来就 return nil，这里会失败）。

func writeScript(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-mihomo.sh")
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatalf("写入脚本失败: %v", err)
	}
	return path
}

func readPidFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil {
			text := strings.TrimSpace(string(data))
			if text != "" {
				pid, convErr := strconv.Atoi(text)
				if convErr == nil && pid > 0 {
					return pid
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等待子进程 pid 文件超时: %s", path)
	return 0
}

func TestStopKillsGrandchildIgnoringSigterm(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	script := writeScript(t, `#!/bin/sh
trap '' TERM
sleep 30 &
echo $! > "$1"
wait
`)
	process, err := Start(script, []string{pidFile}, nil, t.TempDir(), &syncWriter{}, &syncWriter{})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	childPid := readPidFile(t, pidFile)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := process.Stop(ctx, 150*time.Millisecond); err != nil {
		t.Fatalf("停止失败: %v", err)
	}
	if err := checkGone(process.PID()); err != nil {
		t.Fatalf("主进程未被回收: %v", err)
	}
	if err := checkGone(childPid); err != nil {
		t.Fatalf("忽略 SIGTERM 的子进程未被整组回收: %v", err)
	}
}

func TestStopCleansGroupAfterMainExited(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	script := writeScript(t, `#!/bin/sh
trap '' TERM
# 子进程把标准流接到 /dev/null，否则 sh 退出后 cmd.Wait 仍会等管道 EOF
sleep 30 >/dev/null 2>&1 &
echo $! > "$1"
exit 0
`)
	process, err := Start(script, []string{pidFile}, nil, t.TempDir(), &syncWriter{}, &syncWriter{})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	childPid := readPidFile(t, pidFile)

	// 等主进程自己退出：此后的组只剩子进程。
	deadline := time.Now().Add(3 * time.Second)
	for process.Alive() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if process.Alive() {
		t.Fatal("脚本应当已经自行退出")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := process.Stop(ctx, 150*time.Millisecond); err != nil {
		t.Fatalf("主进程已退出时 Stop 仍应成功: %v", err)
	}
	if err := checkGone(childPid); err != nil {
		t.Fatalf("主进程退出后遗漏了子进程: %v", err)
	}
}

// 取消信号必须让 Stop 立刻硬杀，而不是干等宽限期。
func TestStopHonoursContextCancel(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	script := writeScript(t, `#!/bin/sh
trap '' TERM
sleep 30 &
echo $! > "$1"
wait
`)
	process, err := Start(script, []string{pidFile}, nil, t.TempDir(), &syncWriter{}, &syncWriter{})
	if err != nil {
		t.Fatalf("启动失败: %v", err)
	}
	childPid := readPidFile(t, pidFile)

	ctx, cancel := context.WithCancel(context.Background())
	started := time.Now()
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	if err := process.Stop(ctx, 30*time.Second); err != nil {
		t.Fatalf("取消后 Stop 应尽快返回: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("取消后仍在等宽限期: %s", elapsed)
	}
	if err := checkGone(childPid); err != nil {
		t.Fatalf("取消后子进程未被回收: %v", err)
	}
}
