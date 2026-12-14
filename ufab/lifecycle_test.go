// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
//
// SPDX-License-Identifier: MIT

package main

import (
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("UFAB_TEST_HELPER") == "1" {
		base := strings.TrimSuffix(strings.ToLower(filepath.Base(os.Args[0])), ".exe")
		switch base {
		case "docker", "podman", "sqlite3":
			helperCommand(base)
		default:
			helperService()
		}
		return
	}
	os.Exit(m.Run())
}

func helperCommand(name string) {
	args := os.Args[1:]
	if path := os.Getenv("UFAB_TEST_AUDIT"); path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			os.Exit(10)
		}
		fmt.Fprintln(f, name+" "+strings.Join(args, " "))
		f.Close()
	}
	if name == "docker" && len(args) > 0 && args[0] == "info" && os.Getenv("UFAB_TEST_DOCKER_FAIL") == "1" {
		fmt.Fprintln(os.Stderr, "engine unavailable")
		os.Exit(1)
	}
	if name == "docker" && len(args) >= 2 && args[0] == "compose" && args[1] == "version" && os.Getenv("UFAB_TEST_DOCKER_COMPOSE_FAIL") == "1" {
		os.Exit(1)
	}
	if len(args) > 0 && args[0] == "ps" {
		if os.Getenv("UFAB_TEST_LIST_FAIL") == "1" {
			fmt.Fprintln(os.Stderr, "cannot list containers")
			os.Exit(1)
		}
		if os.Getenv("UFAB_TEST_LEGACY") == "1" {
			fmt.Println("legacy")
		}
	}
	if len(args) >= 2 && args[0] == "volume" && args[1] == "ls" && os.Getenv("UFAB_TEST_LEGACY") == "1" {
		fmt.Println("legacy_data")
	}
	if len(args) > 0 && args[0] == "inspect" {
		fmt.Println("true 0")
	} else if len(args) > 0 && args[0] == "context" {
		fmt.Println(`[{"Name":"default","Endpoints":{"docker":{"Host":"unix:///test.sock"}}}]`)
	} else if len(args) > 0 && args[0] == "system" {
		fmt.Println("[]")
	}
}

func helperService() {
	if os.Getenv("UFAB_TEST_SERVICE_FAIL") == "1" {
		os.Exit(1)
	}
	args := os.Args[1:]
	var port, dataDir, database string
	for i := 0; i+1 < len(args); i++ {
		switch args[i] {
		case "--port":
			port = args[i+1]
		case "--data-dir":
			dataDir = args[i+1]
		case "--database-url":
			database = args[i+1]
		}
	}
	if dataDir != "" {
		if err := os.WriteFile(filepath.Join(dataDir, "marker"), []byte("kept"), 0o600); err != nil {
			os.Exit(2)
		}
	}
	if strings.HasPrefix(database, "file:") {
		u, err := url.Parse(database)
		if err != nil {
			os.Exit(3)
		}
		path := u.Path
		if runtime.GOOS == "windows" && len(path) >= 3 && path[0] == '/' && path[2] == ':' {
			path = path[1:]
		}
		if err := os.WriteFile(filepath.FromSlash(path), []byte("sqlite"), 0o600); err != nil {
			os.Exit(4)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	if err := http.ListenAndServe(net.JoinHostPort("127.0.0.1", port), mux); err != nil {
		os.Exit(5)
	}
}

func testEnvironment(t *testing.T) (string, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("UFAB_HOME", home)
	t.Setenv("UFAB_NAME", "")
	t.Setenv("UFAB_IMAGE", "")
	t.Setenv("UFAB_TEST_HELPER", "1")
	t.Setenv("UFAB_TEST_DOCKER_FAIL", "")
	t.Setenv("UFAB_TEST_DOCKER_COMPOSE_FAIL", "")
	t.Setenv("UFAB_TEST_SERVICE_FAIL", "")
	t.Setenv("UFAB_TEST_LIST_FAIL", "")
	t.Setenv("UFAB_TEST_LEGACY", "")
	t.Setenv("DOCKER_HOST", "")
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("CONTAINER_HOST", "")
	t.Setenv("CONTAINER_CONNECTION", "")
	audit := filepath.Join(home, "commands.log")
	t.Setenv("UFAB_TEST_AUDIT", audit)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	toolDir := filepath.Join(home, "tools")
	if err := os.Mkdir(toolDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"docker", "podman", "sqlite3"} {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := copyFile(exe, filepath.Join(toolDir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", toolDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return exe, audit
}

func testPort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := fmt.Sprint(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()
	return port
}

func auditText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestEngineSelectionAndSavedConnection(t *testing.T) {
	_, _ = testEnvironment(t)
	engine, err := selectEngine("auto")
	if err != nil || engine.Name != "docker" {
		t.Fatalf("auto should prefer Docker: got %#v, %v", engine, err)
	}
	t.Setenv("UFAB_TEST_DOCKER_FAIL", "1")
	engine, err = selectEngine("auto")
	if err != nil || engine.Name != "podman" {
		t.Fatalf("auto engine: got %#v, %v", engine, err)
	}
	if _, err := selectEngine("docker"); err == nil {
		t.Fatal("explicit unavailable Docker should fail")
	}
	t.Setenv("UFAB_TEST_DOCKER_FAIL", "")
	t.Setenv("UFAB_TEST_DOCKER_COMPOSE_FAIL", "1")
	engine, err = selectEngine("auto")
	if err != nil || engine.Name != "podman" {
		t.Fatalf("Docker without compose: got %#v, %v", engine, err)
	}
	t.Setenv("UFAB_TEST_DOCKER_COMPOSE_FAIL", "")
	state := &instanceState{Engine: engine}
	chosen, err := engineForState(state, "auto")
	if err != nil || chosen.Name != "podman" {
		t.Fatalf("saved engine: got %#v, %v", chosen, err)
	}
	if _, err := engineForState(state, "docker"); err == nil {
		t.Fatal("a conflicting explicit engine should fail")
	}
	t.Setenv("CONTAINER_HOST", "changed")
	if _, err := engineForState(state, "auto"); err == nil {
		t.Fatal("changed connection should fail")
	}
}

func TestAutoEngineWithoutDocker(t *testing.T) {
	exe, _ := testEnvironment(t)
	dir := t.TempDir()
	name := "podman"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := copyFile(exe, filepath.Join(dir, name), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	engine, err := selectEngine("auto")
	if err != nil || engine.Name != "podman" {
		t.Fatalf("auto without Docker: got %#v, %v", engine, err)
	}
}

func TestEngineAndLocalFlags(t *testing.T) {
	opts, err := parseFlags([]string{"--local", "--engine=podman", "--delete-data"})
	if err != nil || !opts.local || opts.engine != "podman" || !opts.deleteData {
		t.Fatalf("parsed flags: got %#v, %v", opts, err)
	}
	if _, err := parseFlags([]string{"--engine", "invalid"}); err == nil {
		t.Fatal("expected invalid engine to be rejected")
	}
}

func TestPostgresPortsMustDiffer(t *testing.T) {
	port := testPort(t)
	opts := options{port: port, pgPort: port}
	if _, _, err := resolvePorts(opts, dbPostgres); err == nil {
		t.Fatal("expected an error for duplicate ports")
	}
	opts.autoPorts = true
	service, postgres, err := resolvePorts(opts, dbPostgres)
	if err != nil || service == postgres {
		t.Fatalf("auto ports: got service=%s postgres=%s error=%v", service, postgres, err)
	}
}

func TestLocalFileAndSQLiteLifecycle(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("local process management is not supported on this OS")
	}
	exe, audit := testEnvironment(t)
	for _, db := range []dbKind{dbFile, dbSQLite} {
		t.Run(string(db), func(t *testing.T) {
			name := "local-" + string(db)
			opts := options{name: name, binPath: exe, local: true, dbForce: db, port: testPort(t)}
			if db == dbFile {
				t.Setenv("PATH", t.TempDir())
			}
			deleted := false
			t.Cleanup(func() {
				if !deleted {
					if err := runStop(options{name: name, deleteData: true}); err != nil {
						t.Logf("cleanup: %v", err)
					}
				}
			})
			if err := runStart(opts); err != nil {
				t.Fatal(err)
			}
			dir, err := stateDir(name)
			if err != nil {
				t.Fatal(err)
			}
			if db == dbSQLite {
				if err := runSQL(options{name: name}, "select 1"); err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(auditText(t, audit), "sqlite3 ") {
					t.Fatal("local query did not use sqlite3")
				}
			}
			if err := runStop(options{name: name}); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "data")); err != nil {
				t.Fatalf("data should be preserved: %v", err)
			}
			opts.port = testPort(t)
			if err := runStart(opts); err != nil {
				t.Fatalf("restart with preserved data: %v", err)
			}
			if err := runStop(options{name: name, deleteData: true}); err != nil {
				t.Fatal(err)
			}
			deleted = true
			if _, err := os.Stat(filepath.Join(dir, "data")); !os.IsNotExist(err) {
				t.Fatalf("local data should be deleted: %v", err)
			}
		})
	}
}

func TestLocalPostgresPreservesVolumeAndEngine(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("local process management is not supported on this OS")
	}
	exe, audit := testEnvironment(t)
	t.Setenv("UFAB_TEST_DOCKER_FAIL", "1")
	t.Setenv("UFAB_PG_PASSWORD", "test-password-not-for-state")
	name := "local-postgres"
	opts := options{name: name, binPath: exe, local: true, dbForce: dbPostgres, port: testPort(t), pgPort: testPort(t)}
	deleted := false
	t.Cleanup(func() {
		if !deleted {
			if err := runStop(options{name: name, deleteData: true}); err != nil {
				t.Logf("cleanup: %v", err)
			}
		}
	})
	if err := runStart(opts); err != nil {
		t.Fatal(err)
	}
	dir, _ := stateDir(name)
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "test-password-not-for-state") {
		t.Fatal("service state contains postgres password")
	}
	t.Setenv("UFAB_TEST_DOCKER_FAIL", "")
	if err := runSQL(options{name: name}, "select 1"); err != nil {
		t.Fatal(err)
	}
	if err := runStop(options{name: name}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(auditText(t, audit), "down --volumes") {
		t.Fatal("normal local stop removed postgres data")
	}
	opts.port = testPort(t)
	if err := runStart(opts); err != nil {
		t.Fatalf("restart with preserved postgres volume: %v", err)
	}
	if err := runStop(options{name: name}); err != nil {
		t.Fatal(err)
	}
	if err := runStop(options{name: name, deleteData: true}); err != nil {
		t.Fatal(err)
	}
	deleted = true
	output := auditText(t, audit)
	if !strings.Contains(output, "podman exec -i local-postgres-postgres") ||
		!strings.Contains(output, "down --volumes") {
		t.Fatalf("expected podman SQL and explicit volume deletion:\n%s", output)
	}
	if strings.Count(output, "docker info") != 1 {
		t.Fatalf("restart should reuse the saved podman engine:\n%s", output)
	}
}

func TestStopRefusesReusedPID(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("local process management is not supported on this OS")
	}
	_, _ = testEnvironment(t)
	dir, err := stateDir("unrelated")
	if err != nil {
		t.Fatal(err)
	}
	state := &instanceState{Name: "unrelated", Mode: "local", DB: dbFile, PID: os.Getpid(), ProcessID: "different"}
	if err := saveState(dir, state); err != nil {
		t.Fatal(err)
	}
	if err := runStop(options{name: "unrelated", deleteData: true}); err == nil {
		t.Fatal("expected refusal to stop an unrelated process")
	}
}

func TestLocalStartupFailurePreservesData(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("local process management is not supported on this OS")
	}
	exe, _ := testEnvironment(t)
	t.Setenv("UFAB_TEST_SERVICE_FAIL", "1")
	name := "failed-local"
	err := runStart(options{name: name, binPath: exe, local: true, dbForce: dbFile, port: testPort(t)})
	if err == nil {
		t.Fatal("expected a local service startup failure")
	}
	dir, _ := stateDir(name)
	if _, err := os.Stat(filepath.Join(dir, "data")); err != nil {
		t.Fatalf("failed startup should preserve local data: %v", err)
	}
	if err := runStop(options{name: name, deleteData: true}); err != nil {
		t.Fatal(err)
	}
}

func TestLegacyCleanupReportsEngineFailures(t *testing.T) {
	_, audit := testEnvironment(t)
	t.Setenv("UFAB_TEST_LIST_FAIL", "1")
	if err := runStop(options{name: "legacy"}); err == nil {
		t.Fatal("expected container listing failure")
	}
	t.Setenv("UFAB_TEST_LIST_FAIL", "")
	t.Setenv("UFAB_TEST_LEGACY", "1")
	if err := runStop(options{name: "legacy"}); err != nil {
		t.Fatal(err)
	}
	output := auditText(t, audit)
	if !strings.Contains(output, "docker rm -f legacy") || !strings.Contains(output, "docker volume rm legacy_data") {
		t.Fatalf("legacy cleanup did not remove matching resources:\n%s", output)
	}
}

func TestMissingComposeStateDoesNotReportSuccess(t *testing.T) {
	_, _ = testEnvironment(t)
	dir, err := stateDir("missing-compose")
	if err != nil {
		t.Fatal(err)
	}
	state := &instanceState{Name: "missing-compose", Mode: "container", DB: dbFile}
	if err := saveState(dir, state); err != nil {
		t.Fatal(err)
	}
	if err := runStop(options{name: state.Name}); err == nil {
		t.Fatal("expected an error for missing compose state")
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); err != nil {
		t.Fatalf("state must be preserved for recovery: %v", err)
	}
}

func TestStartRefusesUntrackedLocalData(t *testing.T) {
	exe, _ := testEnvironment(t)
	name := "orphan-data"
	dir, err := stateDir(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o700); err != nil {
		t.Fatal(err)
	}
	err = runStart(options{name: name, binPath: exe, local: true, dbForce: dbFile, port: testPort(t)})
	if err == nil {
		t.Fatal("expected an error for untracked local data")
	}
	if _, err := os.Stat(filepath.Join(dir, "data")); err != nil {
		t.Fatalf("untracked data must be preserved: %v", err)
	}
}

func TestContainerUsesSavedEngine(t *testing.T) {
	exe, audit := testEnvironment(t)
	t.Setenv("UFAB_TEST_DOCKER_FAIL", "1")
	t.Setenv("UFAB_IMAGE", "test-image")
	name := "container-test"
	opts := options{name: name, binPath: exe, dbForce: dbFile, port: testPort(t)}
	started := false
	t.Cleanup(func() {
		if started {
			if err := runStop(options{name: name}); err != nil {
				t.Logf("cleanup: %v", err)
			}
		}
	})
	if err := runStart(opts); err != nil {
		t.Fatal(err)
	}
	started = true
	t.Setenv("UFAB_TEST_DOCKER_FAIL", "")
	if err := runStop(options{name: name, keepVolumes: true}); err != nil {
		t.Fatal(err)
	}
	opts.port = testPort(t)
	if err := runStart(opts); err != nil {
		t.Fatalf("restart with preserved container volume: %v", err)
	}
	if err := runStop(options{name: name}); err != nil {
		t.Fatal(err)
	}
	started = false
	output := auditText(t, audit)
	if !strings.Contains(output, "podman compose ") ||
		!strings.Contains(output, "down --volumes") {
		t.Fatalf("expected podman compose and volume cleanup:\n%s", output)
	}
	if strings.Count(output, "docker info") != 1 {
		t.Fatalf("restart should reuse the saved podman engine:\n%s", output)
	}
}
