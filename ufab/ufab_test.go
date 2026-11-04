// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLegacyEnv(t *testing.T) {
	t.Setenv("FABRUN_NAME", "old-name")
	t.Setenv("UFAB_NAME", "")
	t.Setenv("FABRUN_IMAGE", "old-image")
	t.Setenv("UFAB_IMAGE", "new-image")
	if err := useLegacyEnv(); err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv("UFAB_NAME"); got != "old-name" {
		t.Fatalf("legacy name: got %q", got)
	}
	if got := os.Getenv("UFAB_IMAGE"); got != "new-image" {
		t.Fatalf("new image should take precedence: got %q", got)
	}
}

func TestLegacyComposeState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("UFAB_HOME", "")
	legacy := filepath.Join(home, ".fabrun", "service")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	compose := []byte("${FABRUN_POSTGRES_IMAGE}")
	if err := os.WriteFile(filepath.Join(legacy, "compose.yml"), compose, 0o644); err != nil {
		t.Fatal(err)
	}
	dir, err := stateDir("service")
	if err != nil || dir != legacy {
		t.Fatalf("legacy state: got %q, %v", dir, err)
	}
	if got := dbFromCompose(compose); got != dbPostgres {
		t.Fatalf("legacy postgres backend: got %q", got)
	}
	if got := dbFromCompose([]byte("${FABRUN_DATA_DIR}")); got != dbFile {
		t.Fatalf("legacy file backend: got %q", got)
	}
	env := strings.Join(composeEnv("service", "image", dbPostgres, "8080", "5433"), "\n")
	for _, entry := range []string{"FABRUN_NAME=service", "FABRUN_IMAGE=image", "FABRUN_PG_DB=service"} {
		if !strings.Contains("\n"+env+"\n", "\n"+entry+"\n") {
			t.Errorf("missing legacy compose variable %q", entry)
		}
	}

	current := filepath.Join(home, ".ufab", "service")
	if err := os.MkdirAll(current, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(current, "compose.yml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	dir, err = stateDir("service")
	if err != nil || dir != current {
		t.Fatalf("current state should take precedence: got %q, %v", dir, err)
	}
	custom := filepath.Join(home, "custom")
	t.Setenv("UFAB_HOME", custom)
	dir, err = stateDir("service")
	if err != nil || dir != filepath.Join(custom, "service") {
		t.Fatalf("custom state directory should take precedence: got %q, %v", dir, err)
	}
}
