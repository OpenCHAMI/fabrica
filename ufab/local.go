// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
//
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func startLocal(dir string, state *instanceState, binary, serviceDir string) error {
	binary, err := filepath.Abs(binary)
	if err != nil {
		return err
	}
	serviceDir, err = filepath.Abs(serviceDir)
	if err != nil {
		return err
	}
	cmd := exec.Command(binary)
	cmd.Dir = serviceDir
	if err := configureLocalProcess(cmd); err != nil {
		return err
	}

	args := []string{"serve", "--port", state.Port}
	switch state.DB {
	case dbFile, dbSQLite:
		dataDir := filepath.Join(dir, "data")
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			return fmt.Errorf("create local data directory: %w", err)
		}
		if state.DB == dbFile {
			args = append(args, "--data-dir", dataDir)
		} else {
			path := filepath.ToSlash(filepath.Join(dataDir, "service.db"))
			if !strings.HasPrefix(path, "/") {
				path = "/" + path
			}
			dsn := url.URL{Scheme: "file", Path: path, RawQuery: "_fk=1"}
			args = append(args, "--database-url", dsn.String())
		}
	case dbPostgres:
		if err := startLocalPostgres(dir, state); err != nil {
			return err
		}
		pg := url.URL{
			Scheme: "postgres",
			User:   url.UserPassword(envOr("UFAB_PG_USER", "postgres"), envOr("UFAB_PG_PASSWORD", "postgres")),
			Host:   net.JoinHostPort("127.0.0.1", state.PGPort),
			Path:   "/" + sanitizeDBName(state.Name),
		}
		pg.RawQuery = "sslmode=disable"
		args = append(args, "--database-url", pg.String())
	}
	cmd.Args = append([]string{binary}, args...)
	logPath := filepath.Join(dir, "service.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return localStartFailure(dir, state, fmt.Errorf("open service log: %w", err))
	}
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		if closeErr := logFile.Close(); closeErr != nil {
			return localStartFailure(dir, state, fmt.Errorf("start local service: %v; close log: %w", err, closeErr))
		}
		return localStartFailure(dir, state, fmt.Errorf("start local service: %w", err))
	}
	if err := logFile.Close(); err != nil {
		if stopErr := stopChild(cmd); stopErr != nil {
			return fmt.Errorf("close service log: %v; stop child: %w", err, stopErr)
		}
		return localStartFailure(dir, state, fmt.Errorf("close service log: %w", err))
	}
	pid := cmd.Process.Pid
	identity, running, err := processIdentity(pid)
	if err != nil || !running {
		cause := fmt.Errorf("local service exited during startup; inspect %s", logPath)
		if err != nil {
			cause = fmt.Errorf("inspect local service during startup: %w", err)
		}
		if stopErr := stopChild(cmd); stopErr != nil {
			return fmt.Errorf("%v; stop child: %w", cause, stopErr)
		}
		return localStartFailure(dir, state, cause)
	}
	state.PID, state.ProcessID = pid, identity
	if err := saveState(dir, state); err != nil {
		if stopErr := stopLocalProcess(pid, identity); stopErr != nil {
			return fmt.Errorf("save service state: %v; stop service PID %d manually: %w", err, pid, stopErr)
		}
		return localStartFailure(dir, state, fmt.Errorf("save service state: %w", err))
	}
	if err := cmd.Process.Release(); err != nil {
		if stopErr := stopLocalProcess(pid, identity); stopErr != nil {
			return fmt.Errorf("detach local service: %v; stopping service failed: %w", err, stopErr)
		}
		state.PID, state.ProcessID = 0, ""
		if saveErr := saveState(dir, state); saveErr != nil {
			return fmt.Errorf("detach local service: %v; update state: %w", err, saveErr)
		}
		return localStartFailure(dir, state, fmt.Errorf("detach local service: %w", err))
	}
	if err := waitForLocalService(state, 30*time.Second); err != nil {
		if stopErr := stopLocalProcess(state.PID, state.ProcessID); stopErr != nil {
			return fmt.Errorf("%v; stopping service failed: %w", err, stopErr)
		}
		state.PID, state.ProcessID = 0, ""
		if saveErr := saveState(dir, state); saveErr != nil {
			return fmt.Errorf("%v; update state: %w", err, saveErr)
		}
		return localStartFailure(dir, state, fmt.Errorf("%w; inspect %s", err, logPath))
	}
	fmt.Printf("ufab: started %s locally on port %s (PID %d, log %s)\n", state.Name, state.Port, state.PID, logPath)
	return nil
}

func stopChild(cmd *exec.Cmd) error {
	if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	var exitErr *exec.ExitError
	if err := cmd.Wait(); err != nil && !errors.As(err, &exitErr) {
		return err
	}
	return nil
}

func waitForLocalService(state *instanceState, timeout time.Duration) error {
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	url := "http://" + net.JoinHostPort("127.0.0.1", state.Port) + "/health"
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		identity, running, err := processIdentity(state.PID)
		if err != nil {
			return fmt.Errorf("inspect local service: %w", err)
		}
		if !running || identity != state.ProcessID {
			return fmt.Errorf("local service exited during startup")
		}
		resp, err := client.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
		}
		time.Sleep(250 * time.Millisecond)
	}
	return fmt.Errorf("local service did not become healthy within %s", timeout)
}

func startLocalPostgres(dir string, state *instanceState) error {
	content, err := assets.ReadFile("compose.local-postgres.yml")
	if err != nil {
		return err
	}
	composeFile := filepath.Join(dir, "compose.yml")
	if err := writeStateFile(dir, "compose.yml", content, 0o600); err != nil {
		return err
	}
	env := composeEnv(state.Name, "", dbPostgres, state.Port, state.PGPort)
	project := sanitizeProject(state.Name)
	if err := state.Engine.compose(project, composeFile, env, "up", "-d"); err != nil {
		return localStartFailure(dir, state, fmt.Errorf("start postgres: %w", err))
	}
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		running, exitCode, err := containerState(state.Engine, state.Name+"-postgres")
		if err != nil {
			return localStartFailure(dir, state, fmt.Errorf("inspect postgres container: %w", err))
		}
		if !running {
			logs, logErr := containerLogs(state.Engine, state.Name+"-postgres")
			if logErr != nil {
				return localStartFailure(dir, state, fmt.Errorf("postgres container exited (code %d); retrieve logs: %w", exitCode, logErr))
			}
			return localStartFailure(dir, state, fmt.Errorf("postgres container exited (code %d); logs:\n%s", exitCode, logs))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cmd := exec.CommandContext(ctx, state.Engine.Path, "exec", state.Name+"-postgres",
			"pg_isready", "-U", envOr("UFAB_PG_USER", "postgres"), "-d", sanitizeDBName(state.Name))
		err = cmd.Run()
		cancel()
		if err == nil {
			return nil
		}
		time.Sleep(time.Second)
	}
	return localStartFailure(dir, state, fmt.Errorf("postgres did not become ready within 60 seconds"))
}

func localStartFailure(dir string, state *instanceState, cause error) error {
	if state.DB != dbPostgres || state.Engine == nil {
		return cause
	}
	composeFile := filepath.Join(dir, "compose.yml")
	if !fileExists(composeFile) {
		return cause
	}
	env := composeEnv(state.Name, "", dbPostgres, state.Port, state.PGPort)
	if err := state.Engine.compose(sanitizeProject(state.Name), composeFile, env, "down"); err != nil {
		return fmt.Errorf("%v; postgres cleanup failed: %w", cause, err)
	}
	return cause
}

func stopLocal(dir string, state *instanceState, opts options) error {
	if state.DB == dbPostgres {
		if _, err := engineForState(state, opts.engine); err != nil {
			return err
		}
	}
	if state.PID > 0 {
		if err := stopLocalProcess(state.PID, state.ProcessID); err != nil {
			return err
		}
		state.PID, state.ProcessID = 0, ""
		if err := saveState(dir, state); err != nil {
			return fmt.Errorf("update stopped service state: %w", err)
		}
	}
	composeFile := filepath.Join(dir, "compose.yml")
	if state.DB == dbPostgres && !fileExists(composeFile) {
		return fmt.Errorf("postgres compose state is missing from %s; cannot safely stop or remove its data", dir)
	}
	if state.DB == dbPostgres && fileExists(composeFile) {
		args := []string{"down"}
		if opts.deleteData {
			args = append(args, "--volumes")
		}
		env := composeEnv(state.Name, "", dbPostgres, state.Port, state.PGPort)
		if err := state.Engine.compose(sanitizeProject(state.Name), composeFile, env, args...); err != nil {
			return fmt.Errorf("stop postgres: %w", err)
		}
	}
	if opts.deleteData {
		if state.DB == dbFile || state.DB == dbSQLite {
			info, err := os.Lstat(dir)
			if err != nil {
				return fmt.Errorf("inspect local state directory: %w", err)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("refusing to delete data through symlinked state directory %s", dir)
			}
			if err := os.RemoveAll(filepath.Join(dir, "data")); err != nil {
				return fmt.Errorf("delete local data: %w", err)
			}
		}
		if err := removeStateFiles(dir); err != nil {
			return err
		}
		fmt.Printf("ufab: stopped %s and deleted its local data\n", state.Name)
	} else {
		fmt.Printf("ufab: stopped %s; local data was preserved\n", state.Name)
	}
	return nil
}

func sqlLocalSQLite(dir, query string, verbose bool) error {
	path := filepath.Join(dir, "data", "service.db")
	info, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("local SQLite database: %w", err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("local SQLite database %s is not a regular file", path)
	}
	executable, err := exec.LookPath("sqlite3")
	if err != nil {
		return fmt.Errorf("local SQLite queries require sqlite3 in PATH: %w", err)
	}
	args := []string{path, query}
	if verbose {
		fmt.Fprintf(os.Stderr, "+ %s\n", shellJoin(executable, args))
	}
	cmd := exec.Command(executable, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("local SQLite query failed: %w", err)
	}
	return nil
}
