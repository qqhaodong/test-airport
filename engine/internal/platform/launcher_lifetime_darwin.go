package platform

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// OpenLauncherLifetime opens the dedicated channel from the managed launcher.
// The launcher sends no data. Read becomes ready when the launcher closes it.
func OpenLauncherLifetime() (*os.File, error) {
	if os.Getenv("IPCHECK_LAUNCHER_LIFETIME") != "1" {
		return nil, nil
	}
	const fd = 5
	var state unix.Stat_t
	if err := unix.Fstat(fd, &state); err != nil {
		return nil, fmt.Errorf("open launcher lifetime channel: %w", err)
	}
	switch state.Mode & unix.S_IFMT {
	case unix.S_IFSOCK, unix.S_IFIFO:
	default:
		return nil, errors.New("launcher lifetime fd is neither a socket nor a pipe")
	}

	unix.CloseOnExec(fd)
	events := []unix.PollFd{{Fd: fd, Events: unix.POLLIN}}
	for {
		ready, err := unix.Poll(events, 0)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("poll launcher lifetime channel: %w", err)
		}
		if ready > 0 {
			return nil, errors.New("launcher lifetime channel closed or sent data before engine startup")
		}
		break
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		return nil, fmt.Errorf("configure launcher lifetime channel: %w", err)
	}
	return os.NewFile(fd, "launcher-lifetime"), nil
}
