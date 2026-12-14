// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
//
// SPDX-License-Identifier: MIT

//go:build !linux && !windows

package main

import (
	"fmt"
	"os/exec"
)

func configureLocalProcess(cmd *exec.Cmd) error {
	return fmt.Errorf("local process management is supported on Linux and Windows only")
}

func processIdentity(pid int) (string, bool, error) {
	return "", false, fmt.Errorf("local process management is supported on Linux and Windows only")
}

func stopLocalProcess(pid int, identity string) error {
	return fmt.Errorf("local process management is supported on Linux and Windows only")
}
