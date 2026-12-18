package platform

import (
	"context"
	"errors"
	"fmt"
	"time"
)

func joinParentCloseError(primary, closeErr error) error {
	if closeErr == nil {
		return primary
	}
	return errors.Join(primary, fmt.Errorf("CloseHandle(parent): %w", closeErr))
}

type parentObserver interface {
	Exited() (bool, error)
	Close() error
}

type parentObserverFactory func() (parentObserver, error)

func watchParentWithObserver(ctx context.Context, interval time.Duration, open parentObserverFactory, onParentExit func(error)) {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	if ctx.Err() != nil {
		return
	}
	observer, err := open()
	if err != nil {
		onParentExit(err)
		return
	}
	if observer == nil {
		onParentExit(errors.New("platform: parent observer is nil"))
		return
	}
	defer func() {
		if err := observer.Close(); err != nil {
			onParentExit(err)
		}
	}()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			exited, err := observer.Exited()
			if err != nil {
				onParentExit(err)
				return
			}
			if exited {
				onParentExit(nil)
				return
			}
		}
	}
}
