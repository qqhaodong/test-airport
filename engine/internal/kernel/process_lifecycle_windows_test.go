//go:build windows

package kernel

import (
	"context"
	"io"
	"testing"
	"time"
)

func TestWindowsJobStopsDescendantsAfterRootExits(t *testing.T) {
	process, err := Start("cmd.exe", []string{
		"/c",
		`start "" /b ping -n 30 127.0.0.1 >NUL & exit /b 0`,
	}, nil, t.TempDir(), io.Discard, io.Discard)
	if err != nil {
		t.Fatalf("start cmd with descendant: %v", err)
	}
	select {
	case <-process.done:
	case <-time.After(10 * time.Second):
		t.Fatal("root command did not exit")
	}

	alive, err := groupAlive(process.jobHandle)
	if err != nil {
		t.Fatalf("query Job after root exit: %v", err)
	}
	if !alive {
		t.Fatal("descendant should remain in the Job after the root command exits")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := process.Stop(ctx, 0); err != nil {
		t.Fatalf("Stop should terminate Job descendants after root exit: %v", err)
	}
	if alive, err := groupAlive(process.jobHandle); err == nil && alive {
		t.Fatal("Job still reports active descendants after Stop")
	}
}
