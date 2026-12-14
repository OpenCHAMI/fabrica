// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
//
// SPDX-License-Identifier: MIT

//go:build linux

package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func configureLocalProcess(cmd *exec.Cmd) error {
	fd, err := unix.PidfdOpen(os.Getpid(), 0)
	if err != nil {
		return fmt.Errorf("local mode requires Linux pidfd support for safe process management: %w", err)
	}
	if err := unix.Close(fd); err != nil {
		return err
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return nil
}

func processIdentity(pid int) (string, bool, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if os.IsNotExist(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 {
		return "", false, fmt.Errorf("invalid process status for PID %d", pid)
	}
	fields := strings.Fields(string(data[end+1:]))
	if len(fields) <= 19 {
		return "", false, fmt.Errorf("incomplete process status for PID %d", pid)
	}
	if fields[0] == "Z" || fields[0] == "X" {
		return "", false, nil
	}
	if _, err := strconv.ParseUint(fields[19], 10, 64); err != nil {
		return "", false, fmt.Errorf("invalid process start time for PID %d: %w", pid, err)
	}
	bootID, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", false, fmt.Errorf("read boot identity: %w", err)
	}
	return strings.TrimSpace(string(bootID)) + ":" + fields[19], true, nil
}

func stopLocalProcess(pid int, identity string) error {
	fd, err := unix.PidfdOpen(pid, 0)
	if err == unix.ESRCH {
		return nil
	}
	if err != nil {
		return fmt.Errorf("open PID %d safely: %w", pid, err)
	}
	defer unix.Close(fd)
	current, running, err := processIdentity(pid)
	if err != nil {
		return err
	}
	if !running {
		return nil
	}
	if current != identity {
		return fmt.Errorf("PID %d no longer identifies the service; refusing to signal it", pid)
	}
	if err := unix.PidfdSendSignal(fd, unix.SIGTERM, nil, 0); err != nil && err != unix.ESRCH {
		return fmt.Errorf("stop PID %d: %w", pid, err)
	}
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	n, err := unix.Poll(fds, 10000)
	if err != nil {
		return fmt.Errorf("wait for PID %d: %w", pid, err)
	}
	if n == 0 {
		return fmt.Errorf("PID %d did not stop within 10 seconds", pid)
	}
	return nil
}
