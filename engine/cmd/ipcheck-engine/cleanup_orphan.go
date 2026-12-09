package main

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// processHandle 是平台无关的进程句柄表示；Windows 适配层将其映射为 windows.Handle。
type processHandle uintptr

// orphanProcessOps 抽象孤儿清理所需的进程操作。
// 所有查询与终止都必须作用于 Open 返回的同一个 handle，避免 PID 复用竞态。
type orphanProcessOps interface {
	Open(pid uint32) (processHandle, error)
	ImagePath(h processHandle) (string, error)
	CreationTime(h processHandle) (time.Time, error)
	NormalizePath(p string) (string, error)
	Terminate(h processHandle, code uint32) error
	Wait(h processHandle) error
	Close(h processHandle) error
}

var ErrOrphanProcessMissing = errors.New("cleanup-orphan: process does not exist")

// FILETIME has 100ns resolution; handshake JSON preserves fractional seconds.
const creationTimeTolerance = 100 * time.Nanosecond

const orphanExitCode uint32 = 1

// cleanupOrphanWithOps 在身份（PID + 规范化完整路径 + 创建时间）全部匹配时，
// 才使用同一 handle 终止进程；任何缺失、无效、查询失败或不匹配均 fail-closed 返回错误。
func cleanupOrphanWithOps(ops orphanProcessOps, pid int, expectedPath string, startedAt time.Time) (retErr error) {
	if ops == nil {
		return errors.New("cleanup-orphan: nil process ops")
	}
	if pid <= 0 || int64(pid) > math.MaxUint32 {
		return fmt.Errorf("cleanup-orphan: invalid pid %d", pid)
	}
	if strings.TrimSpace(expectedPath) == "" {
		return errors.New("cleanup-orphan: missing expected path")
	}
	if startedAt.IsZero() {
		return errors.New("cleanup-orphan: missing or invalid startedAt")
	}

	h, err := ops.Open(uint32(pid))
	if err != nil {
		if errors.Is(err, ErrOrphanProcessMissing) {
			return nil
		}
		return fmt.Errorf("cleanup-orphan: open process %d: %w", pid, err)
	}
	defer func() {
		if cerr := ops.Close(h); cerr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("cleanup-orphan: close handle: %w", cerr))
		}
	}()

	actualPath, err := ops.ImagePath(h)
	if err != nil {
		return fmt.Errorf("cleanup-orphan: query process image path: %w", err)
	}
	created, err := ops.CreationTime(h)
	if err != nil {
		return fmt.Errorf("cleanup-orphan: query process creation time: %w", err)
	}

	normActual, err := ops.NormalizePath(actualPath)
	if err != nil {
		return fmt.Errorf("cleanup-orphan: normalize path %q: %w", actualPath, err)
	}
	normExpected, err := ops.NormalizePath(expectedPath)
	if err != nil {
		return fmt.Errorf("cleanup-orphan: normalize path %q: %w", expectedPath, err)
	}
	if !strings.EqualFold(normActual, normExpected) {
		return fmt.Errorf("cleanup-orphan: path mismatch: actual %q, expected %q", normActual, normExpected)
	}
	if normActual == "" || normExpected == "" {
		return errors.New("cleanup-orphan: normalized process path is empty")
	}

	diff := created.UTC().Sub(startedAt.UTC())
	if diff < 0 {
		diff = -diff
	}
	if diff > creationTimeTolerance {
		return fmt.Errorf("cleanup-orphan: creation time mismatch: actual %s, expected %s",
			created.UTC().Format(time.RFC3339Nano), startedAt.UTC().Format(time.RFC3339Nano))
	}

	if err := ops.Terminate(h, orphanExitCode); err != nil {
		return fmt.Errorf("cleanup-orphan: terminate process %d: %w", pid, err)
	}
	if err := ops.Wait(h); err != nil {
		return fmt.Errorf("cleanup-orphan: wait for terminated process %d: %w", pid, err)
	}
	return nil
}
