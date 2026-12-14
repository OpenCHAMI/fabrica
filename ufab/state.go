// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
//
// SPDX-License-Identifier: MIT

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type instanceState struct {
	Name      string           `json:"name"`
	Mode      string           `json:"mode"`
	DB        dbKind           `json:"db"`
	Engine    *containerEngine `json:"engine,omitempty"`
	Port      string           `json:"port"`
	PGPort    string           `json:"pg_port,omitempty"`
	PID       int              `json:"pid,omitempty"`
	ProcessID string           `json:"process_identity,omitempty"`
	Stopped   bool             `json:"stopped,omitempty"`
}

func loadState(dir, name string) (*instanceState, error) {
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read service state: %w", err)
	}
	var state instanceState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("invalid service state: %w", err)
	}
	if state.Name != name || (state.Mode != "local" && state.Mode != "container") ||
		(state.DB != dbFile && state.DB != dbSQLite && state.DB != dbPostgres) ||
		state.PID < 0 || (state.PID > 0 && state.ProcessID == "") {
		return nil, fmt.Errorf("service state in %s does not match %q", dir, name)
	}
	return &state, nil
}

func removeStateFiles(dir string) error {
	for _, name := range []string{"compose.yml", "state.json"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove %s: %w", name, err)
		}
	}
	return nil
}

func saveState(dir string, state *instanceState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	return writeStateFile(dir, "state.json", append(data, '\n'), 0o600)
}

func writeStateFile(dir, name string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".ufab-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer func() {
		if err := os.Remove(tmp); err != nil && !os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "ufab: remove temporary state file: %v\n", err)
		}
	}()
	if err := file.Chmod(mode); err != nil {
		if closeErr := file.Close(); closeErr != nil {
			return fmt.Errorf("set state file permissions: %v; close file: %w", err, closeErr)
		}
		return err
	}
	if _, err := file.Write(data); err != nil {
		if closeErr := file.Close(); closeErr != nil {
			return fmt.Errorf("write state file: %v; close file: %w", err, closeErr)
		}
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return fmt.Errorf("save %s: %w", name, err)
	}
	return nil
}

func lockInstance(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, ".lock")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lock service state %s (remove a stale lock only after confirming no ufab operation is running): %w", path, err)
	}
	if err := file.Close(); err != nil {
		if removeErr := os.Remove(path); removeErr != nil {
			return nil, fmt.Errorf("close service lock: %v; remove lock: %w", err, removeErr)
		}
		return nil, err
	}
	return func() {
		if err := os.Remove(path); err != nil {
			fmt.Fprintf(os.Stderr, "ufab: remove service lock: %v\n", err)
		}
	}, nil
}
