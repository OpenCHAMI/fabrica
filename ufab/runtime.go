// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
//
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type containerEngine struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Fingerprint string `json:"fingerprint"`
}

func selectEngine(requested string) (*containerEngine, error) {
	names := []string{"docker", "podman"}
	if requested != "" && requested != "auto" {
		names = []string{requested}
	}
	var failures []string
	for _, name := range names {
		path, err := exec.LookPath(name)
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		path, err = filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("resolve %s executable: %w", name, err)
		}
		engine := &containerEngine{Name: name, Path: path}
		if err := engine.probe(); err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		engine.Fingerprint, err = engine.fingerprint()
		if err != nil {
			failures = append(failures, fmt.Sprintf("%s: %v", name, err))
			continue
		}
		return engine, nil
	}
	return nil, fmt.Errorf("no usable container engine: %s", strings.Join(failures, "; "))
}

func (e *containerEngine) probe() error {
	for _, args := range [][]string{{"info"}, {"compose", "version"}} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		output, err := exec.CommandContext(ctx, e.Path, args...).CombinedOutput()
		cancel()
		if err != nil {
			return fmt.Errorf("%s failed: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(output)))
		}
	}
	return nil
}

func (e *containerEngine) fingerprint() (string, error) {
	var connection string
	if e.Name == "docker" && (os.Getenv("DOCKER_CONTEXT") != "" || os.Getenv("DOCKER_HOST") == "") {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		args := []string{"context", "inspect"}
		if name := os.Getenv("DOCKER_CONTEXT"); name != "" {
			args = append(args, name)
		}
		output, err := exec.CommandContext(ctx, e.Path, args...).Output()
		cancel()
		if err != nil {
			return "", fmt.Errorf("identify Docker context: %w", err)
		}
		connection = strings.TrimSpace(string(output))
	} else if e.Name == "podman" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		output, err := exec.CommandContext(ctx, e.Path, "system", "connection", "list", "--format", "json").Output()
		cancel()
		if err != nil {
			return "", fmt.Errorf("identify Podman connection: %w", err)
		}
		connection = strings.TrimSpace(string(output))
	}
	value := strings.Join([]string{
		e.Name, e.Path, connection, os.Getenv("DOCKER_HOST"), os.Getenv("DOCKER_CONTEXT"),
		os.Getenv("DOCKER_CONFIG"), os.Getenv("DOCKER_TLS_VERIFY"), os.Getenv("DOCKER_CERT_PATH"),
		os.Getenv("CONTAINER_HOST"), os.Getenv("CONTAINER_CONNECTION"),
		os.Getenv("PODMAN_COMPOSE_PROVIDER"), os.Getenv("CONTAINERS_CONF"),
		os.Getenv("CONTAINERS_STORAGE_CONF"), os.Getenv("XDG_RUNTIME_DIR"),
		os.Getenv("XDG_CONFIG_HOME"), os.Getenv("HOME"), os.Getenv("USERPROFILE"),
	}, "\x00")
	hash := sha256.Sum256([]byte(value))
	return hex.EncodeToString(hash[:]), nil
}

func (e *containerEngine) checkConnection() error {
	if e == nil || (e.Name != "docker" && e.Name != "podman") || e.Path == "" {
		return fmt.Errorf("invalid saved container engine")
	}
	fingerprint, err := e.fingerprint()
	if err != nil {
		return err
	}
	if fingerprint != e.Fingerprint {
		return fmt.Errorf("%s connection has changed since start; restore the original engine context and environment", e.Name)
	}
	return nil
}

func engineForState(state *instanceState, requested string) (*containerEngine, error) {
	if state == nil {
		if requested == "" || requested == "auto" {
			requested = "docker"
		}
		return selectEngine(requested)
	}
	if state.Engine == nil {
		return nil, fmt.Errorf("service state has no container engine")
	}
	if requested != "" && requested != "auto" && requested != state.Engine.Name {
		return nil, fmt.Errorf("service uses %s, not %s", state.Engine.Name, requested)
	}
	if err := state.Engine.checkConnection(); err != nil {
		return nil, err
	}
	return state.Engine, nil
}

func (e *containerEngine) run(args ...string) error {
	cmd := exec.Command(e.Path, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func (e *containerEngine) compose(project, composeFile string, env []string, args ...string) error {
	full := append([]string{"compose", "-p", project, "-f", composeFile}, args...)
	cmd := exec.Command(e.Path, full...)
	cmd.Env = env
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func (e *containerEngine) listNames(args ...string) (map[string]bool, error) {
	output, err := exec.Command(e.Path, args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s %s failed: %w: %s", e.Name, strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	names := make(map[string]bool)
	for _, line := range strings.Split(string(output), "\n") {
		if name := strings.TrimSpace(line); name != "" {
			names[name] = true
		}
	}
	return names, nil
}

func removeLegacyResources(engine *containerEngine, name, project string, keepVolumes bool) error {
	containers, err := engine.listNames("ps", "-a", "--format", "{{.Names}}")
	if err != nil {
		return err
	}
	volumes := map[string]bool{}
	if !keepVolumes {
		volumes, err = engine.listNames("volume", "ls", "--format", "{{.Name}}")
		if err != nil {
			return err
		}
	}
	found := false
	for _, container := range []string{name, name + "-postgres"} {
		if containers[container] {
			found = true
			if err := engine.run("rm", "-f", container); err != nil {
				return fmt.Errorf("remove container %s: %w", container, err)
			}
		}
	}
	if volume := project + "_data"; volumes[volume] {
		found = true
		if err := engine.run("volume", "rm", volume); err != nil {
			return fmt.Errorf("remove volume %s: %w", volume, err)
		}
	}
	if !found {
		return fmt.Errorf("no saved state or matching containers or removable volumes found for %s", name)
	}
	return nil
}
