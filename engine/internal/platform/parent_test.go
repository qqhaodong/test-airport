package platform

import (
	"context"
	"testing"
	"time"
)

func TestParentChanged(t *testing.T) {
	cases := []struct {
		name     string
		initial  int
		current  int
		expected bool
	}{
		{"same parent", 1200, 1200, false},
		{"parent exited", 1200, 1, true},
		{"reparented", 1200, 900, true},
		{"launched by init", 1, 1, false},
		{"invalid initial", 0, 1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParentChanged(tc.initial, tc.current); got != tc.expected {
				t.Fatalf("ParentChanged(%d, %d) = %v, want %v", tc.initial, tc.current, got, tc.expected)
			}
		})
	}
}

func TestWatchParentStopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	called := make(chan struct{}, 1)
	done := make(chan struct{})

	go func() {
		WatchParent(ctx, 5*time.Millisecond, func() { called <- struct{}{} })
		close(done)
	}()

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("WatchParent did not return after context cancel")
	}

	select {
	case <-called:
		t.Fatal("onParentExit called after context cancel")
	case <-time.After(30 * time.Millisecond):
	}
}
