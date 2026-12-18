package platform

import (
	"context"
	"errors"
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
	called := make(chan error, 1)
	done := make(chan struct{})

	go func() {
		WatchParent(ctx, 5*time.Millisecond, func(err error) { called <- err })
		close(done)
	}()

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("WatchParent did not return after context cancel")
	}

	select {
	case err := <-called:
		t.Fatalf("onParentExit called after context cancel: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
}

type fakeParentObserver struct {
	exited    bool
	exitErr   error
	closeErr  error
	closeCall int
}

func (o *fakeParentObserver) Exited() (bool, error) { return o.exited, o.exitErr }
func (o *fakeParentObserver) Close() error {
	o.closeCall++
	return o.closeErr
}

func TestWatchParentWithObserverFailsClosedOnOpenAndQueryErrors(t *testing.T) {
	openErr := errors.New("parent access denied")
	var got []error
	watchParentWithObserver(context.Background(), time.Millisecond,
		func() (parentObserver, error) { return nil, openErr },
		func(err error) { got = append(got, err) })
	if len(got) != 1 || !errors.Is(got[0], openErr) {
		t.Fatalf("open failure callback = %#v, want %v", got, openErr)
	}

	queryErr := errors.New("parent query failed")
	observer := &fakeParentObserver{exitErr: queryErr}
	got = nil
	watchParentWithObserver(context.Background(), time.Millisecond,
		func() (parentObserver, error) { return observer, nil },
		func(err error) { got = append(got, err) })
	if len(got) != 1 || !errors.Is(got[0], queryErr) {
		t.Fatalf("query failure callback = %#v, want %v", got, queryErr)
	}
	if observer.closeCall != 1 {
		t.Fatalf("observer Close calls = %d, want 1", observer.closeCall)
	}
}

func TestWatchParentWithObserverDetectsParentExitAfterRootWasReparented(t *testing.T) {
	observer := &fakeParentObserver{exited: true}
	called := make(chan error, 1)
	watchParentWithObserver(context.Background(), time.Millisecond,
		func() (parentObserver, error) { return observer, nil },
		func(err error) { called <- err })
	if err := <-called; err != nil {
		t.Fatalf("parent exit should have nil cause, got %v", err)
	}
	if observer.closeCall != 1 {
		t.Fatalf("observer Close calls = %d, want 1", observer.closeCall)
	}
}

func TestWatchParentWithObserverReportsCloseFailure(t *testing.T) {
	closeErr := errors.New("close parent handle failed")
	observer := &fakeParentObserver{exited: true, closeErr: closeErr}
	var got []error
	watchParentWithObserver(context.Background(), time.Millisecond,
		func() (parentObserver, error) { return observer, nil },
		func(err error) { got = append(got, err) })
	if len(got) != 2 || got[0] != nil || !errors.Is(got[1], closeErr) {
		t.Fatalf("close failure callback = %#v, want %v", got, closeErr)
	}
	if observer.closeCall != 1 {
		t.Fatalf("observer Close calls = %d, want 1", observer.closeCall)
	}
}

func TestJoinParentCloseErrorPreservesSetupFailure(t *testing.T) {
	setupErr := errors.New("query parent identity failed")
	closeErr := errors.New("close parent handle failed")

	err := joinParentCloseError(setupErr, closeErr)
	if !errors.Is(err, setupErr) {
		t.Fatalf("parent setup error was lost: %v", err)
	}
	if !errors.Is(err, closeErr) {
		t.Fatalf("parent handle close error was lost: %v", err)
	}
}
