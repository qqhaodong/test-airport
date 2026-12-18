//go:build windows

package kernel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsStartMergesEnvironment(t *testing.T) {
	t.Setenv("IPCHECK_ENV_INHERITED", "inherited")
	t.Setenv("IPCHECK_ENV_OVERRIDE", "parent")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	child, err := Start(executable, []string{"-test.run=^TestWindowsEnvironmentProbe$"}, []string{
		"IPCHECK_ENV_PROBE=1",
		"ipcheck_env_override=child",
	}, t.TempDir(), &output, &output)
	if err != nil {
		t.Fatalf("start child: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = child.Stop(ctx, 0)
	})
	select {
	case <-child.done:
	case <-time.After(10 * time.Second):
		t.Fatal("environment probe timed out")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := child.Stop(ctx, 0); err != nil {
		t.Fatalf("stop child: %v", err)
	}
	if child.err != nil {
		t.Fatalf("environment probe failed: %v\n%s", child.err, output.String())
	}
}

func TestWindowsEnvironmentProbe(t *testing.T) {
	if os.Getenv("IPCHECK_ENV_PROBE") != "1" {
		return
	}
	if got := os.Getenv("IPCHECK_ENV_INHERITED"); got != "inherited" {
		t.Errorf("inherited variable = %q", got)
	}
	if got := os.Getenv("IPCHECK_ENV_OVERRIDE"); got != "child" {
		t.Errorf("overridden variable = %q", got)
	}
	if os.Getenv("SystemRoot") == "" {
		t.Error("SystemRoot was not inherited")
	}
}

func TestWindowsRejectsEnvironmentNUL(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Start(executable, nil, []string{"BAD=value\x00suffix"}, t.TempDir(), nil, nil); err == nil {
		t.Fatal("environment entry containing NUL must fail")
	}
}

func TestStdHandleInheritanceAllowlist(t *testing.T) {
	extraFile, err := os.CreateTemp(t.TempDir(), "non-stdio-handle-*.txt")
	if err != nil {
		t.Fatalf("create extra file: %v", err)
	}
	defer extraFile.Close()
	if err := windows.SetHandleInformation(windows.Handle(extraFile.Fd()), windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		t.Fatalf("make extra handle inheritable for leak probe: %v", err)
	}
	var expectedFile windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(extraFile.Fd()), &expectedFile); err != nil {
		t.Fatalf("query extra handle identity: %v", err)
	}
	expectedIdentity := fmt.Sprintf("%d:%d:%d", expectedFile.VolumeSerialNumber, expectedFile.FileIndexHigh, expectedFile.FileIndexLow)

	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	args := []string{"-test.run=^TestWindowsHandleInheritanceProbe$"}
	env := []string{
		"IPCHECK_WINDOWS_HANDLE_PROBE=1",
		"IPCHECK_WINDOWS_HANDLE_TO_PROBE=" + strconv.FormatUint(uint64(extraFile.Fd()), 10),
		"IPCHECK_WINDOWS_HANDLE_IDENTITY=" + expectedIdentity,
	}
	child, err := Start(executable, args, env, t.TempDir(), io.Discard, io.Discard)
	if err != nil {
		t.Fatalf("start child handle probe: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = child.Stop(ctx, time.Second)
	}()

	select {
	case <-child.done:
	case <-time.After(10 * time.Second):
		t.Fatal("child handle probe timed out")
	}
	if child.err != nil {
		t.Fatalf("probe child exited with error: %v", child.err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := child.Stop(ctx, time.Second); err != nil {
		t.Fatalf("Stop child after probe: %v", err)
	}
}

// TestWindowsHandleInheritanceProbe is also run as a child process by
// TestStdHandleInheritanceAllowlist. It fails if a non-stdio parent handle was
// inherited by the child process.
func TestWindowsHandleInheritanceProbe(t *testing.T) {
	if os.Getenv("IPCHECK_WINDOWS_HANDLE_PROBE") != "1" {
		return
	}
	raw := os.Getenv("IPCHECK_WINDOWS_HANDLE_TO_PROBE")
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || value == 0 {
		t.Fatalf("invalid probe handle %q", raw)
	}
	current, err := windows.GetCurrentProcess()
	if err != nil {
		t.Fatalf("GetCurrentProcess: %v", err)
	}
	var duplicate windows.Handle
	err = windows.DuplicateHandle(current, windows.Handle(value), current, &duplicate, 0, false, windows.DUPLICATE_SAME_ACCESS)
	if err == nil {
		defer windows.CloseHandle(duplicate)
		var identity windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(duplicate, &identity); err != nil {
			t.Fatalf("query inherited-handle identity: %v", err)
		}
		got := fmt.Sprintf("%d:%d:%d", identity.VolumeSerialNumber, identity.FileIndexHigh, identity.FileIndexLow)
		if got == os.Getenv("IPCHECK_WINDOWS_HANDLE_IDENTITY") {
			t.Fatalf("unrelated inheritable parent file handle %x leaked to child", value)
		}
		return
	}
	if errors.Is(err, windows.ERROR_INVALID_HANDLE) {
		return
	}
	// Access denied or another query failure cannot prove the handle is absent.
	t.Fatalf("could not verify handle absence: %v", err)
}

func TestWindowsArgvRoundTripsThroughNativeParser(t *testing.T) {
	args := []string{
		"",
		"plain",
		"space separated",
		"tab\tseparated",
		`quote "inside"`,
		`one\\two`,
		`trailing slash\\`,
		"中文目录\\子目录",
		`带空格的路径\他说"你好"`,
	}
	commandLine := makeCmdLine(`C:\Program Files\IPCheck\engine.exe`, args)
	got, err := windows.DecomposeCommandLine(commandLine)
	if err != nil {
		t.Fatalf("CommandLineToArgvW parse: %v", err)
	}
	want := append([]string{`C:\Program Files\IPCheck\engine.exe`}, args...)
	if len(got) != len(want) {
		t.Fatalf("parsed argv length = %d, want %d: %#v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("argv[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}
