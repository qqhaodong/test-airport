//go:build !windows

package main

import (
	"errors"
	"time"
)

// cleanupOrphan 在非 Windows 平台不支持。
func cleanupOrphan(pid int, expectedPath string, startedAt time.Time) error {
	return errors.New("cleanup-orphan is only supported on Windows")
}
