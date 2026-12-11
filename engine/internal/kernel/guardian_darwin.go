package kernel

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	guardianOrphanGrace = 500 * time.Millisecond
	guardianPollPeriod  = 20 * time.Millisecond
	darwinZombie        = 5 // SZOMB from sys/proc.h.
)

// The same binary serves as the guardian, including when Start is called by a
// test binary. This entry point bypasses engine flags, sockets and handshake.
func init() {
	if len(os.Args) < 2 || os.Args[1] != kernelGuardianArg {
		return
	}
	if err := runKernelGuardian(os.Args[2:]); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "kernel guardian:", err)
		os.Exit(guardianReportedError)
	}
	os.Exit(0)
}

func runKernelGuardian(args []string) error {
	sid, err := unix.Getsid(0)
	if err != nil || sid != os.Getpid() || unix.Getpgrp() != sid || len(args) < 2 {
		return errors.New("missing isolated kernel session or executable")
	}
	for _, fd := range []int{3, 4} {
		var state unix.Stat_t
		if err := unix.Fstat(fd, &state); err != nil || state.Mode&unix.S_IFMT != unix.S_IFIFO {
			return errors.New("missing inherited guardian pipes")
		}
		unix.CloseOnExec(fd)
	}
	owner := os.NewFile(3, "kernel-owner")
	defer owner.Close()
	report := os.NewFile(4, "kernel-report")
	defer report.Close()
	if workDir := args[0]; workDir != "" {
		unix.CloseOnExec(5)
		ownedDir := os.NewFile(5, "kernel-work-directory")
		defer ownedDir.Close()
		info, err := ownedDir.Stat()
		if err != nil || !info.IsDir() {
			return errors.New("missing inherited kernel work directory")
		}
		defer removeOwnedKernelWorkDir(workDir, info)
	}

	// EOF can arrive before this binary is scheduled. Avoid starting a kernel in
	// that case. If the owner dies during exec, the same pipe drives cleanup.
	poll := []unix.PollFd{{Fd: 3, Events: unix.POLLIN}}
	for {
		events, err := unix.Poll(poll, 0)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil || events != 0 {
			return errors.New("kernel owner disconnected during startup")
		}
		break
	}

	queue, err := unix.Kqueue()
	if err != nil {
		return err
	}
	unix.CloseOnExec(queue)
	defer unix.Close(queue)

	cmd := exec.Command(args[1], args[2:]...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	pid := cmd.Process.Pid
	// Keep the child PID reserved until all members of its group stop, even if
	// the child exits first and leaves only descendants in its process group.
	exited, err := observeKernelExit(queue, pid)
	if err != nil {
		stopKernelGroup(pid, guardianKill, nil, false)
		_ = cmd.Wait()
		return err
	}
	controls := make(chan byte, 2)
	go readGuardianCommands(owner, controls)
	if err := binary.Write(report, binary.LittleEndian, uint32(pid)); err != nil {
		stopKernelGroup(pid, guardianTerminate, nil, true)
		_ = cmd.Wait()
		return err
	}

	select {
	case command, ok := <-controls:
		stopKernelGroup(pid, command, controls, !ok)
	case <-exited:
		stopKernelGroup(pid, guardianTerminate, controls, true)
	}
	state, err := cmd.Process.Wait()
	if err != nil {
		return err
	}
	return binary.Write(report, binary.LittleEndian, uint32(state.Sys().(syscall.WaitStatus)))
}

func removeOwnedKernelWorkDir(dir string, owned os.FileInfo) {
	current, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return
	}
	if err == nil && !os.SameFile(owned, current) {
		err = errors.New("kernel work directory changed identity")
	}
	if err == nil {
		err = os.RemoveAll(dir)
	}
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "kernel guardian: remove work directory:", err)
	}
}

func readGuardianCommands(owner *os.File, commands chan<- byte) {
	defer close(commands)
	var data [1]byte
	for {
		if _, err := io.ReadFull(owner, data[:]); err != nil {
			return
		}
		switch data[0] {
		case guardianTerminate, guardianKill:
			commands <- data[0]
		default:
			return
		}
	}
}

func observeKernelExit(queue, pid int) (<-chan struct{}, error) {
	done := make(chan struct{})
	change := []unix.Kevent_t{{
		Ident:  uint64(pid),
		Filter: unix.EVFILT_PROC,
		Flags:  unix.EV_ADD | unix.EV_ONESHOT,
		Fflags: unix.NOTE_EXIT,
	}}
	for {
		_, err := unix.Kevent(queue, change, nil, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if errors.Is(err, unix.ESRCH) {
			// An already exited, unreaped child cannot have a replacement PID.
			close(done)
			return done, nil
		}
		if err != nil {
			return nil, err
		}
		break
	}
	go func() {
		defer close(done)
		var event [1]unix.Kevent_t
		for {
			if _, err := unix.Kevent(queue, nil, event[:], nil); !errors.Is(err, unix.EINTR) {
				return
			}
		}
	}()
	return done, nil
}

func stopKernelGroup(pid int, command byte, controls <-chan byte, orphaned bool) {
	hardKill := command == guardianKill
	if !hardKill {
		_ = signalGroup(pid, syscall.SIGTERM)
	}
	var grace <-chan time.Time
	if orphaned {
		controls = nil
		grace = time.After(guardianOrphanGrace)
	}
	ticker := time.NewTicker(guardianPollPeriod)
	defer ticker.Stop()
	for {
		if hardKill {
			_ = signalGroup(pid, syscall.SIGKILL)
		}
		if emptyKernelGroup(pid) {
			return
		}
		select {
		case command, ok := <-controls:
			if !ok {
				controls = nil
				grace = time.After(guardianOrphanGrace)
			} else if command == guardianKill {
				hardKill = true
			}
		case <-grace:
			grace = nil
			hardKill = true
		case <-ticker.C:
		}
	}
}

func emptyKernelGroup(pid int) bool {
	members, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", pid)
	if err != nil {
		return false
	}
	for _, member := range members {
		if member.Proc.P_stat != darwinZombie {
			return false
		}
	}
	return true
}
