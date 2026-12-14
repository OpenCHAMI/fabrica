// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
//
// SPDX-License-Identifier: MIT

// Command ufab starts and stops a Fabrica service locally or in a container.
//
// It detects the service's storage backend (file, sqlite or postgres) and runs
// the service locally or with Docker or Podman Compose. PostgreSQL always runs
// in a container.
//
// The compose files are parameterised through environment variables that
// ufab supplies (and the user may override), notably UFAB_IMAGE and
// UFAB_POSTGRES_IMAGE to select images and UFAB_NAME to set container
// names.
//
// Usage:
//
//	ufab start [--local] [--engine auto|docker|podman] [--service PATH | --bin PATH] [--name NAME] [--port PORT] [--db file|sqlite|postgres]
//	ufab stop  [--service PATH | --bin PATH] [--name NAME] [--keep-volumes | --delete-data]
//	ufab sql   [--name NAME] [--db sqlite|postgres] "QUERY"
//
// When no binary path is given, ufab reads BINARY_NAME from the Makefile in
// the current directory and uses bin/$BINARY_NAME. When no name is given, the
// executable's base name is used as the name.
package main

import (
	"bufio"
	"embed"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

//go:embed Dockerfile.file Dockerfile.sqlite Dockerfile.postgres compose.file.yml compose.sqlite.yml compose.postgres.yml compose.local-postgres.yml
var assets embed.FS

const (
	servicePort   = "8080" // container-internal and default host service port
	defaultPgPort = "5433" // default host port for the postgres container
)

// dbKind identifies the detected (or chosen) storage backend.
type dbKind string

const (
	dbFile     dbKind = "file"
	dbSQLite   dbKind = "sqlite"
	dbPostgres dbKind = "postgres"
)

// options holds the parsed command-line options for a start/stop/sql invocation.
type options struct {
	serviceDir  string   // service source directory (--service)
	binPath     string   // explicit path to the service binary (--bin)
	name        string   // container / service name (--name)
	port        string   // host port to publish (--port)
	pgPort      string   // host port for postgres (--pg-port)
	autoPorts   bool     // pick free ports if preferred ones are taken (--auto-ports)
	dbForce     dbKind   // forced db backend (--db), empty means auto-detect
	keepVolumes bool     // keep the data volume on stop (--keep-volumes)
	deleteData  bool     // remove ufab-managed local data on stop
	local       bool     // run the service on the host
	engine      string   // auto, docker or podman
	verbose     bool     // print diagnostics (-v/--verbose)
	rest        []string // positional arguments (e.g. the sql query)
}

func main() {
	if err := useLegacyEnv(); err != nil {
		fatal(err)
	}
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	cmd := os.Args[1]
	switch cmd {
	case "start":
		opts, err := parseFlags(os.Args[2:])
		if err != nil {
			fatal(err)
		}
		if len(opts.rest) > 0 {
			fatal(fmt.Errorf("unexpected argument %q", opts.rest[0]))
		}
		if opts.deleteData || opts.keepVolumes {
			fatal(fmt.Errorf("--delete-data and --keep-volumes are only valid for stop"))
		}
		if err := runStart(opts); err != nil {
			fatal(err)
		}
	case "stop":
		opts, err := parseFlags(os.Args[2:])
		if err != nil {
			fatal(err)
		}
		if len(opts.rest) > 0 {
			fatal(fmt.Errorf("unexpected argument %q", opts.rest[0]))
		}
		if opts.local {
			fatal(fmt.Errorf("--local is only valid for start"))
		}
		if opts.deleteData && opts.keepVolumes {
			fatal(fmt.Errorf("--delete-data and --keep-volumes cannot be combined"))
		}
		if err := runStop(opts); err != nil {
			fatal(err)
		}
	case "sql":
		opts, err := parseFlags(os.Args[2:])
		if err != nil {
			fatal(err)
		}
		if len(opts.rest) == 0 {
			fatal(fmt.Errorf("sql requires a query argument, e.g. ufab sql \"select * from resources;\""))
		}
		if opts.local || opts.deleteData || opts.keepVolumes {
			fatal(fmt.Errorf("--local, --delete-data and --keep-volumes are not valid for sql"))
		}
		if err := runSQL(opts, strings.Join(opts.rest, " ")); err != nil {
			fatal(err)
		}
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "ufab: unknown command %q\n\n", cmd)
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `ufab - start and stop a Fabrica service locally or in a container

Usage:
  ufab start [flags]
  ufab stop  [flags]
  ufab sql   [flags] "QUERY"

Flags:
  --service PATH   Path to the service source directory (resolves bin/$BINARY_NAME
                   from PATH/Makefile)
  --bin PATH       Path to the service binary executable
  --name NAME      Container/service name (default: executable base name)
  --port PORT      Host port to publish (start only, default: 8080)
  --pg-port PORT   Host port for postgres (start only, default: 5433)
  --auto-ports     Prefer 8080/5433 but pick other free ports if they are taken
                   (start only; without this, in-use ports cause failure)
  --db KIND        Force storage backend: file, sqlite or postgres (default: auto-detect)
  --engine ENGINE  Container engine: auto, docker or podman (default: auto)
  --local          Run the service on the host (start only; postgres still uses a container)
  --keep-volumes   Preserve container data on stop (local data is kept by default)
  --delete-data    Delete ufab-managed local data (stop only; local data is kept by default)
  -v, --verbose    Print diagnostics (e.g. the sql target volume/network)

Commands:
  start   run the service locally or with a container engine and compose
  stop    stop the local service or tear its compose stack down
  sql     run a SQL query against the running service's database:
            sqlite   runs sqlite3 locally or in a container
            postgres runs psql in the postgres container
            (not available for file storage)

If neither --service nor --bin is given, the current directory is used as the
service directory: BINARY_NAME is read from ./Makefile and bin/$BINARY_NAME is
used. ufab auto-detects the storage type (file or ent) and the db driver from
the service's .fabrica.yaml. File storage services use ufab-managed data.
Local data is preserved on stop unless
--delete-data is supplied. Local SQLite queries require the sqlite3 executable.
Auto engine selection tries usable Docker first, then Podman.

Environment variables (override ufab's defaults):
  UFAB_NAME             Container/service name
  UFAB_IMAGE            Service image to run (set to skip building one)
  UFAB_POSTGRES_IMAGE   Postgres image (default: docker.io/library/postgres:16-alpine)
  UFAB_PG_USER          Postgres user (default: postgres)
  UFAB_PG_PASSWORD      Postgres password (default: postgres)
  UFAB_PG_PORT          Host port for postgres (default: 5433)
  UFAB_SQLITE_IMAGE     Image with sqlite3 for 'ufab sql' (default: docker.io/keinos/sqlite3:latest)
  UFAB_HOME             Directory for per-service compose state (default: ~/.ufab)

Legacy FABRUN_ variables are accepted when the corresponding UFAB_ variable is
unset or empty. Existing ~/.fabrun service state remains usable.
`)
}

func useLegacyEnv() error {
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || !strings.HasPrefix(key, "FABRUN_") {
			continue
		}
		newKey := "UFAB_" + strings.TrimPrefix(key, "FABRUN_")
		if os.Getenv(newKey) == "" {
			if err := os.Setenv(newKey, value); err != nil {
				return fmt.Errorf("setting %s from %s: %w", newKey, key, err)
			}
		}
	}
	return nil
}

// parseFlags parses the start/stop/sql flags. It accepts both "--flag value" and
// "--flag=value" forms, and collects any positional arguments into opts.rest.
func parseFlags(args []string) (options, error) {
	var opts options
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, val, hasEq := strings.Cut(arg, "=")

		next := func() (string, error) {
			if hasEq {
				return val, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("flag %s requires a value", name)
			}
			i++
			return args[i], nil
		}

		switch name {
		case "--service":
			v, err := next()
			if err != nil {
				return opts, err
			}
			opts.serviceDir = v
		case "--bin":
			v, err := next()
			if err != nil {
				return opts, err
			}
			opts.binPath = v
		case "--name":
			v, err := next()
			if err != nil {
				return opts, err
			}
			opts.name = v
		case "--port":
			v, err := next()
			if err != nil {
				return opts, err
			}
			opts.port = v
		case "--pg-port":
			v, err := next()
			if err != nil {
				return opts, err
			}
			opts.pgPort = v
		case "--db":
			v, err := next()
			if err != nil {
				return opts, err
			}
			switch dbKind(v) {
			case dbFile, dbSQLite, dbPostgres:
				opts.dbForce = dbKind(v)
			default:
				return opts, fmt.Errorf("invalid --db value %q (want file, sqlite or postgres)", v)
			}
		case "--engine":
			v, err := next()
			if err != nil {
				return opts, err
			}
			switch v {
			case "auto", "docker", "podman":
				opts.engine = v
			default:
				return opts, fmt.Errorf("invalid --engine value %q (want auto, docker or podman)", v)
			}
		case "--local":
			opts.local = true
		case "--delete-data":
			opts.deleteData = true
		case "--keep-volumes":
			opts.keepVolumes = true
		case "--auto-ports":
			opts.autoPorts = true
		case "-v", "--verbose":
			opts.verbose = true
		default:
			if strings.HasPrefix(arg, "-") {
				return opts, fmt.Errorf("unknown flag %q", arg)
			}
			opts.rest = append(opts.rest, arg)
		}
	}
	if opts.port == "" {
		opts.port = servicePort
	}
	return opts, nil
}

// resolveBinary determines the path to the service binary and the service
// directory (where .fabrica.yaml lives). It fails if the binary does not exist.
//
// --bin names the executable directly. --service names the service source
// directory, from whose Makefile BINARY_NAME is read and bin/$BINARY_NAME is
// used; a direct executable path is also accepted. With neither flag, the
// current directory is used as the service directory.
func resolveBinary(opts options) (binPath, serviceDir string, err error) {
	if opts.binPath != "" {
		if !fileExists(opts.binPath) {
			return "", "", fmt.Errorf("binary %q does not exist", opts.binPath)
		}
		return opts.binPath, configDirFor(opts.binPath), nil
	}

	dir := opts.serviceDir
	if dir == "" {
		dir = "."
	}

	// Accept a direct executable path passed to --service for convenience.
	if fileExists(dir) {
		return dir, configDirFor(dir), nil
	}
	if info, statErr := os.Stat(dir); statErr != nil || !info.IsDir() {
		return "", "", fmt.Errorf("service path %q does not exist", dir)
	}

	binaryName, err := binaryNameFromMakefile(filepath.Join(dir, "Makefile"))
	if err != nil {
		return "", "", err
	}
	binPath = filepath.Join(dir, "bin", binaryName)
	if !fileExists(binPath) {
		return "", "", fmt.Errorf("%s does not exist (run `make build` in %s first)", binPath, dir)
	}
	return binPath, dir, nil
}

// configDirFor returns the directory that holds the service's .fabrica.yaml for
// a given binary path. Service binaries live at <dir>/bin/<name>, so the
// grandparent directory is checked first, falling back to the current directory.
func configDirFor(binPath string) string {
	dir := filepath.Dir(filepath.Dir(binPath))
	if fileExists(filepath.Join(dir, ".fabrica.yaml")) {
		return dir
	}
	return "."
}

// resolveName returns the service/container name: --name if given, otherwise the
// base name of the binary.
func resolveName(opts options, binPath string) string {
	if opts.name != "" {
		return opts.name
	}
	if v := os.Getenv("UFAB_NAME"); v != "" {
		return v
	}
	return filepath.Base(binPath)
}

// binaryNameFromMakefile extracts BINARY_NAME=... from a Makefile.
func binaryNameFromMakefile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w (provide --bin instead)", path, err)
	}
	defer f.Close()

	re := regexp.MustCompile(`^\s*BINARY_NAME\s*[:?]?=\s*(.+?)\s*$`)
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		if m := re.FindStringSubmatch(scanner.Text()); m != nil {
			return strings.TrimSpace(m[1]), nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("BINARY_NAME not found in Makefile")
}

// detectDB determines the storage backend. An explicit --db wins. Otherwise it
// reads the service's .fabrica.yaml (features.storage): file storage selects the
// file backend (db_driver is ignored, as fabrica always writes one), and ent
// storage selects sqlite or postgres from db_driver. It defaults to sqlite when
// nothing can be determined.
func detectDB(opts options, serviceDir string) (dbKind, bool, error) {
	if opts.dbForce != "" {
		return opts.dbForce, opts.dbForce != dbFile, nil
	}

	storageType, driver := readFabricaStorage(filepath.Join(serviceDir, ".fabrica.yaml"))
	usesEnt := storageType == "ent"
	switch {
	case storageType == "file":
		return dbFile, false, nil
	case strings.HasPrefix(driver, "postgres"):
		return dbPostgres, usesEnt, nil
	case strings.HasPrefix(driver, "sqlite"):
		return dbSQLite, usesEnt, nil
	default:
		// No config found: assume sqlite, the simplest default.
		return dbSQLite, usesEnt, nil
	}
}

// readFabricaStorage parses .fabrica.yaml and returns the lower-cased
// features.storage.type and features.storage.db_driver values (empty if absent).
func readFabricaStorage(path string) (storageType, driver string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	var cfg struct {
		Features struct {
			Storage struct {
				Type     string `yaml:"type"`
				DBDriver string `yaml:"db_driver"`
			} `yaml:"storage"`
		} `yaml:"features"`
	}
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return "", ""
	}
	return strings.ToLower(strings.TrimSpace(cfg.Features.Storage.Type)),
		strings.ToLower(strings.TrimSpace(cfg.Features.Storage.DBDriver))
}

func runStart(opts options) error {
	binPath, serviceDir, err := resolveBinary(opts)
	if err != nil {
		return err
	}
	name := resolveName(opts, binPath)
	if sanitizeProject(name) == "" {
		return fmt.Errorf("invalid service name %q", name)
	}
	db, usesEnt, err := detectDB(opts, serviceDir)
	if err != nil {
		return err
	}

	fmt.Printf("ufab: service=%s binary=%s ent=%v db=%s\n", name, binPath, usesEnt, db)

	svcPort, pgPort, err := resolvePorts(opts, db)
	if err != nil {
		return err
	}

	dir, err := stateDir(name)
	if err != nil {
		return err
	}
	unlock, err := lockInstance(dir)
	if err != nil {
		return err
	}
	defer unlock()
	previous, err := loadState(dir, name)
	if err != nil {
		return err
	}
	mode := "container"
	if opts.local {
		mode = "local"
	}
	if previous != nil {
		if (previous.Mode == "local" && previous.PID != 0) ||
			(previous.Mode == "container" && !previous.Stopped) {
			return fmt.Errorf("%s already has service state; stop it before starting again", name)
		}
		if mode != previous.Mode || previous.DB != db {
			return fmt.Errorf("%s has preserved %s %s data; remove it before changing mode or database", name, previous.Mode, previous.DB)
		}
	} else if fileExists(filepath.Join(dir, "compose.yml")) {
		return fmt.Errorf("%s has existing compose state; stop it before starting again", name)
	} else if _, err := os.Lstat(filepath.Join(dir, "data")); err == nil {
		return fmt.Errorf("%s has local data without service state in %s; resolve it before starting", name, dir)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect existing local data: %w", err)
	}
	var engine *containerEngine
	if !opts.local || db == dbPostgres {
		if previous != nil && previous.Engine != nil {
			engine, err = engineForState(previous, opts.engine)
			if err == nil {
				err = engine.probe()
			}
		} else {
			engine, err = selectEngine(opts.engine)
		}
		if err != nil {
			return err
		}
		fmt.Printf("ufab: using %s\n", engine.Name)
	}
	state := &instanceState{Name: name, Mode: mode, DB: db, Engine: engine, Port: svcPort, PGPort: pgPort}
	if err := saveState(dir, state); err != nil {
		return err
	}
	if opts.local {
		return startLocal(dir, state, binPath, serviceDir)
	}
	image, err := ensureImage(engine, name, binPath, db)
	if err != nil {
		if previous != nil {
			if restoreErr := saveState(dir, previous); restoreErr != nil {
				return fmt.Errorf("%v; restore preserved state: %w", err, restoreErr)
			}
		} else if removeErr := os.Remove(filepath.Join(dir, "state.json")); removeErr != nil {
			return fmt.Errorf("%v; remove unused state: %w", err, removeErr)
		}
		return err
	}
	return composeUp(engine, name, image, db, svcPort, pgPort)
}

// resolvePorts determines the host service port and (for postgres) the host
// postgres port. With --auto-ports it searches for free ports starting at the
// preferred values; otherwise an in-use port is a hard error.
func resolvePorts(opts options, db dbKind) (svcPort, pgPort string, err error) {
	svcPort = opts.port
	if svcPort == "" {
		svcPort = envOr("UFAB_PORT", servicePort)
	}
	pgPort = opts.pgPort
	if pgPort == "" {
		pgPort = envOr("UFAB_PG_PORT", defaultPgPort)
	}

	if opts.autoPorts {
		svcPort, err = findFreePort(svcPort)
		if err != nil {
			return "", "", err
		}
		if db == dbPostgres {
			pgPort, err = findFreePort(pgPort)
			if err != nil {
				return "", "", err
			}
			if pgPort == svcPort {
				port, err := strconv.Atoi(pgPort)
				if err != nil {
					return "", "", err
				}
				port++
				if port > 65535 {
					port = 1024
				}
				pgPort, err = findFreePort(strconv.Itoa(port))
				if err != nil {
					return "", "", err
				}
			}
		}
		return svcPort, pgPort, nil
	}

	if db == dbPostgres && svcPort == pgPort {
		return "", "", fmt.Errorf("service and postgres ports must be different")
	}
	if !portAvailable(svcPort) {
		return "", "", fmt.Errorf("port %s is already in use (use --auto-ports to pick a free one)", svcPort)
	}
	if db == dbPostgres && !portAvailable(pgPort) {
		return "", "", fmt.Errorf("postgres port %s is already in use (use --auto-ports to pick a free one)", pgPort)
	}
	return svcPort, pgPort, nil
}

// ensureImage returns a prebuilt image from UFAB_IMAGE when set, otherwise it
// builds one from the embedded Dockerfile.
func ensureImage(engine *containerEngine, name, binPath string, db dbKind) (string, error) {
	if img := os.Getenv("UFAB_IMAGE"); img != "" {
		fmt.Printf("ufab: using image %s (UFAB_IMAGE)\n", img)
		return img, nil
	}
	return buildImage(engine, name, binPath, db)
}

// buildImage writes the embedded Dockerfile and the service binary into a temp
// build context and builds the image, returning its tag.
func buildImage(engine *containerEngine, name, binPath string, db dbKind) (string, error) {
	image := "ufab-" + strings.ToLower(name) + ":latest"

	dockerfile := "Dockerfile." + string(db)
	dfContent, err := assets.ReadFile(dockerfile)
	if err != nil {
		return "", fmt.Errorf("reading embedded %s: %w", dockerfile, err)
	}

	ctxDir, err := os.MkdirTemp("", "ufab-build-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(ctxDir)

	if err := os.WriteFile(filepath.Join(ctxDir, "Dockerfile"), dfContent, 0o644); err != nil {
		return "", err
	}
	if err := copyFile(binPath, filepath.Join(ctxDir, "service"), 0o755); err != nil {
		return "", fmt.Errorf("copying binary into build context: %w", err)
	}

	fmt.Printf("ufab: building image %s\n", image)
	if err := engine.run("build", "-t", image, ctxDir); err != nil {
		return "", fmt.Errorf("%s build failed: %w", engine.Name, err)
	}
	return image, nil
}

// composeUp renders the embedded compose file for the backend and brings the
// stack up with `docker compose`. On any failure it tears down whatever it
// started.
func composeUp(engine *containerEngine, name, image string, db dbKind, port, pgPort string) error {
	composeFile, err := writeComposeFile(name, db)
	if err != nil {
		return err
	}
	project := sanitizeProject(name)
	env := composeEnv(name, image, db, port, pgPort)

	fmt.Printf("ufab: starting %s on port %s (%s compose)\n", name, port, engine.Name)
	if err := engine.compose(project, composeFile, env, "up", "-d"); err != nil {
		if cleanupErr := engine.compose(project, composeFile, env, "down"); cleanupErr != nil {
			return fmt.Errorf("%s compose up failed: %v; cleanup failed: %w", engine.Name, err, cleanupErr)
		}
		return fmt.Errorf("%s compose up failed: %w", engine.Name, err)
	}
	if err := verifyRunning(engine, name); err != nil {
		if cleanupErr := engine.compose(project, composeFile, env, "down"); cleanupErr != nil {
			return fmt.Errorf("%v; cleanup failed: %w", err, cleanupErr)
		}
		return err
	}
	fmt.Printf("ufab: started %s\n", name)
	if db == dbPostgres {
		printPostgresInfo(name, pgPort)
	}
	return nil
}

// printPostgresInfo prints the host-side postgres connection string so the user
// can connect with psql directly.
func printPostgresInfo(name, pgPort string) {
	user := envOr("UFAB_PG_USER", "postgres")
	pass := envOr("UFAB_PG_PASSWORD", "postgres")
	dbName := sanitizeDBName(name)
	pg := fmt.Sprintf("postgres://%s:%s@localhost:%s/%s?sslmode=disable", user, pass, pgPort, dbName)
	fmt.Printf("ufab: postgres published on localhost:%s\n", pgPort)
	fmt.Printf("  export PG=%q\n", pg)
	fmt.Printf("  psql \"$PG\" -c '\\dt'\n")
}

// writeComposeFile writes the embedded compose file for the backend into the
// service's state directory and returns its path.
func writeComposeFile(name string, db dbKind) (string, error) {
	src := "compose." + string(db) + ".yml"
	content, err := assets.ReadFile(src)
	if err != nil {
		return "", fmt.Errorf("reading embedded %s: %w", src, err)
	}
	dir, err := stateDir(name)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, "compose.yml")
	if err := writeStateFile(dir, "compose.yml", content, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// composeEnv builds the environment for a compose invocation. User-provided
// values (e.g. UFAB_POSTGRES_IMAGE) are preserved; ufab fills in the rest.
func composeEnv(name, image string, db dbKind, port, pgPort string) []string {
	m := map[string]string{}
	for _, kv := range os.Environ() {
		if i := strings.IndexByte(kv, '='); i >= 0 {
			m[kv[:i]] = kv[i+1:]
		}
	}
	m["UFAB_NAME"] = name
	m["UFAB_PROJECT"] = sanitizeProject(name)
	m["UFAB_IMAGE"] = image
	m["UFAB_PORT"] = port

	switch db {
	case dbFile:
		m["UFAB_DATA_DIR"] = "/data"
	case dbPostgres:
		if m["UFAB_POSTGRES_IMAGE"] == "" {
			m["UFAB_POSTGRES_IMAGE"] = "docker.io/library/postgres:16-alpine"
		}
		if m["UFAB_PG_USER"] == "" {
			m["UFAB_PG_USER"] = "postgres"
		}
		if m["UFAB_PG_PASSWORD"] == "" {
			m["UFAB_PG_PASSWORD"] = "postgres"
		}
		m["UFAB_PG_PORT"] = pgPort
		m["UFAB_PG_DB"] = sanitizeDBName(name)
		m["UFAB_DATABASE_URL"] = fmt.Sprintf("postgres://%s:%s@postgres:5432/%s?sslmode=disable",
			m["UFAB_PG_USER"], m["UFAB_PG_PASSWORD"], m["UFAB_PG_DB"])
	default:
		m["UFAB_DATABASE_URL"] = fmt.Sprintf("file:/data/%s.db?_fk=1", name)
	}

	// Previously saved compose files still interpolate the old variable names.
	for k, v := range m {
		if strings.HasPrefix(k, "UFAB_") {
			m["FABRUN_"+strings.TrimPrefix(k, "UFAB_")] = v
		}
	}
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	return out
}

// stateDir returns the per-service directory holding its compose file. It
// honours UFAB_HOME, defaulting to ~/.ufab.
func stateDir(name string) (string, error) {
	base := os.Getenv("UFAB_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".ufab")
		current := filepath.Join(base, sanitizeProject(name))
		if fileExists(filepath.Join(current, "state.json")) {
			return current, nil
		}
		if _, err := os.Stat(filepath.Join(current, "compose.yml")); err == nil {
			return current, nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
		legacy := filepath.Join(home, ".fabrun", sanitizeProject(name))
		if fileExists(filepath.Join(legacy, "state.json")) {
			return legacy, nil
		}
		if _, err := os.Stat(filepath.Join(legacy, "compose.yml")); err == nil {
			return legacy, nil
		} else if !os.IsNotExist(err) {
			return "", err
		}
	} else {
		absolute, err := filepath.Abs(base)
		if err != nil {
			return "", fmt.Errorf("resolve UFAB_HOME: %w", err)
		}
		base = absolute
	}
	return filepath.Join(base, sanitizeProject(name)), nil
}

// sanitizeProject converts a service name into a valid compose project name.
func sanitizeProject(name string) string {
	s := strings.ToLower(name)
	s = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			return r
		default:
			return '-'
		}
	}, s)
	return strings.TrimLeft(s, "_-")
}

// verifyRunning gives a freshly started container a moment to settle and fails
// (dumping its logs) if it has already exited.
func verifyRunning(engine *containerEngine, name string) error {
	deadline := time.Now().Add(3 * time.Second)
	for {
		running, exitCode, err := containerState(engine, name)
		if err != nil {
			return fmt.Errorf("could not inspect container %s: %w", name, err)
		}
		if !running {
			logs, logErr := containerLogs(engine, name)
			if logErr != nil {
				return fmt.Errorf("container %s exited (code %d); retrieve logs: %w", name, exitCode, logErr)
			}
			return fmt.Errorf("container %s exited (code %d) right after start; logs:\n%s", name, exitCode, logs)
		}
		if time.Now().After(deadline) {
			return nil
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// containerState reports whether a container is running and its last exit code.
func containerState(engine *containerEngine, name string) (running bool, exitCode int, err error) {
	out, err := exec.Command(engine.Path, "inspect",
		"-f", "{{.State.Running}} {{.State.ExitCode}}", name).Output()
	if err != nil {
		return false, 0, err
	}
	_, scanErr := fmt.Sscanf(strings.TrimSpace(string(out)), "%t %d", &running, &exitCode)
	if scanErr != nil {
		return false, 0, scanErr
	}
	return running, exitCode, nil
}

// containerLogs returns the tail of a container's logs for diagnostics.
func containerLogs(engine *containerEngine, name string) (string, error) {
	out, err := exec.Command(engine.Path, "logs", "--tail", "50", name).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s logs failed: %w: %s", engine.Name, err, strings.TrimSpace(string(out)))
	}
	return strings.TrimRight(string(out), "\n"), nil
}

func runStop(opts options) error {
	// For stop, a binary is not strictly required; fall back to Makefile/bin
	// only when neither --name nor --bin is provided.
	name, err := serviceName(opts)
	if err != nil {
		return err
	}

	project := sanitizeProject(name)
	dir, err := stateDir(name)
	if err != nil {
		return err
	}
	unlock, err := lockInstance(dir)
	if err != nil {
		return err
	}
	defer unlock()
	state, err := loadState(dir, name)
	if err != nil {
		return err
	}
	if opts.deleteData && (state == nil || state.Mode != "local") {
		return fmt.Errorf("--delete-data is only valid for a locally run service")
	}
	if state != nil && state.Mode == "local" {
		return stopLocal(dir, state, opts)
	}
	composeFile := filepath.Join(dir, "compose.yml")

	if fileExists(composeFile) {
		engine, err := engineForState(state, opts.engine)
		if err != nil {
			return err
		}
		// Detect the backend from the stored compose file so compose can
		// interpolate every variable without warnings.
		data, err := os.ReadFile(composeFile)
		if err != nil {
			return fmt.Errorf("read compose state: %w", err)
		}
		db := dbFromCompose(data)
		image := os.Getenv("UFAB_IMAGE")
		if image == "" {
			image = "ufab-" + strings.ToLower(name) + ":latest"
		}
		port, pgPort := servicePort, defaultPgPort
		if state != nil {
			port, pgPort = state.Port, state.PGPort
		}
		env := composeEnv(name, image, db, port, pgPort)

		args := []string{"down"}
		if !opts.keepVolumes {
			args = append(args, "--volumes")
		}
		fmt.Printf("ufab: stopping %s (%s compose down)\n", name, engine.Name)
		if err := engine.compose(project, composeFile, env, args...); err != nil {
			return fmt.Errorf("%s compose down failed: %w", engine.Name, err)
		}
		if opts.keepVolumes {
			if state == nil {
				state = &instanceState{Name: name, Mode: "container", DB: db, Engine: engine, Port: port, PGPort: pgPort}
			}
			state.Stopped = true
			if err := saveState(dir, state); err != nil {
				return fmt.Errorf("save preserved volume state: %w", err)
			}
			fmt.Printf("ufab: stopped %s; volumes were preserved\n", name)
			return nil
		}
	} else if state != nil {
		return fmt.Errorf("compose state is missing from %s; refusing to assume the service is stopped", dir)
	} else {
		engine, err := engineForState(nil, opts.engine)
		if err != nil {
			return err
		}
		if err := removeLegacyResources(engine, name, project, opts.keepVolumes); err != nil {
			return err
		}
		if opts.keepVolumes {
			fmt.Fprintln(os.Stderr, "ufab: warning: no saved state was available to record the engine for the preserved volume")
		}
	}
	if err := removeStateFiles(dir); err != nil {
		return err
	}

	if opts.keepVolumes {
		fmt.Printf("ufab: kept volumes\n")
	}
	fmt.Printf("ufab: stopped %s\n", name)
	return nil
}

// serviceName resolves the service/container name the same way start does:
// --name, then UFAB_NAME, then the service binary's base name.
func serviceName(opts options) (string, error) {
	if opts.name != "" {
		if sanitizeProject(opts.name) == "" {
			return "", fmt.Errorf("invalid service name %q", opts.name)
		}
		return opts.name, nil
	}
	if v := os.Getenv("UFAB_NAME"); v != "" {
		if sanitizeProject(v) == "" {
			return "", fmt.Errorf("invalid service name %q", v)
		}
		return v, nil
	}
	binPath, _, err := resolveBinary(opts)
	if err != nil {
		return "", err
	}
	return filepath.Base(binPath), nil
}

// runSQL runs a single SQL query against the running service's database. It
// resolves the service name and backend exactly like start, then dispatches to
// the sqlite or postgres path.
func runSQL(opts options, query string) error {
	name, err := serviceName(opts)
	if err != nil {
		return err
	}
	dir, err := stateDir(name)
	if err != nil {
		return err
	}
	unlock, err := lockInstance(dir)
	if err != nil {
		return err
	}
	defer unlock()
	state, err := loadState(dir, name)
	if err != nil {
		return err
	}
	db := detectRunningDB(opts, name)
	if state != nil {
		if opts.dbForce != "" && opts.dbForce != state.DB {
			return fmt.Errorf("requested database %s does not match saved database %s", opts.dbForce, state.DB)
		}
		db = state.DB
		if state.Mode == "local" && db == dbSQLite {
			return sqlLocalSQLite(dir, query, opts.verbose)
		}
	}
	if db == dbFile {
		return fmt.Errorf("%s uses file storage, which has no SQL database", name)
	}
	engine, err := engineForState(state, opts.engine)
	if err != nil {
		return err
	}
	project := sanitizeProject(name)

	switch db {
	case dbPostgres:
		return sqlPostgres(engine, name, query, opts.verbose)
	}
	return sqlSQLite(engine, name, project, query, opts.verbose)
}

// dbFromCompose identifies the backend of a rendered (stored) compose file.
func dbFromCompose(data []byte) dbKind {
	s := string(data)
	switch {
	case strings.Contains(s, "UFAB_POSTGRES_IMAGE"), strings.Contains(s, "FABRUN_POSTGRES_IMAGE"):
		return dbPostgres
	case strings.Contains(s, "UFAB_DATA_DIR"), strings.Contains(s, "FABRUN_DATA_DIR"):
		return dbFile
	default:
		return dbSQLite
	}
}

// detectRunningDB determines the backend to query. An explicit --db wins; then
// the stored compose file (authoritative for what is actually running); then the
// service's .fabrica.yaml; defaulting to sqlite.
func detectRunningDB(opts options, name string) dbKind {
	if opts.dbForce != "" {
		return opts.dbForce
	}
	if dir, err := stateDir(name); err == nil {
		if data, err := os.ReadFile(filepath.Join(dir, "compose.yml")); err == nil {
			return dbFromCompose(data)
		}
	}
	if _, serviceDir, err := resolveBinary(opts); err == nil {
		if db, _, err := detectDB(opts, serviceDir); err == nil {
			return db
		}
	}
	return dbSQLite
}

// sqlSQLite runs sqlite3 in a throwaway container that mounts the service's data
// volume, pointing at the same db file the service uses.
func sqlSQLite(engine *containerEngine, name, project, query string, verbose bool) error {
	volume := project + "_data"
	dbFile := fmt.Sprintf("/data/%s.db", name)
	image := envOr("UFAB_SQLITE_IMAGE", "docker.io/keinos/sqlite3:latest")
	args := []string{"run", "--rm", "-i",
		"-v", volume + ":/data",
		"--entrypoint", "sqlite3",
		image, dbFile, query}
	if verbose {
		fmt.Fprintf(os.Stderr, "ufab: sqlite query on %s (volume %s)\n", dbFile, volume)
		fmt.Fprintf(os.Stderr, "+ %s\n", shellJoin(engine.Name, args))
	}
	return engine.run(args...)
}

// sqlPostgres runs psql in the existing postgres container.
func sqlPostgres(engine *containerEngine, name, query string, verbose bool) error {
	args := []string{"exec", "-i", name + "-postgres", "sh", "-c",
		`PGPASSWORD="$POSTGRES_PASSWORD" exec psql -h 127.0.0.1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -c "$1"`, "ufab", query}
	if verbose {
		fmt.Fprintf(os.Stderr, "ufab: postgres query in %s-postgres\n", name)
		fmt.Fprintf(os.Stderr, "+ %s\n", shellJoin(engine.Name, args))
	}
	return engine.run(args...)
}

// shellJoin renders a command and its arguments as a single copy-pasteable
// shell line, quoting any argument that needs it.
func shellJoin(name string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, shellQuote(name))
	for _, a := range args {
		parts = append(parts, shellQuote(a))
	}
	return strings.Join(parts, " ")
}

// shellQuote single-quotes a string for POSIX shells when it contains anything
// outside a safe unquoted set.
func shellQuote(s string) string {
	if s == "" {
		return "''"
	}
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			strings.ContainsRune("@%_-+=:,./", r) {
			continue
		}
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	return s
}

// ---- small utilities ----

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// envOr returns the environment value for key, or def when it is unset/empty.
func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// portAvailable reports whether a TCP port can be bound on IPv4. Published
// docker ports bind the IPv4 wildcard, so this reliably detects conflicts.
func portAvailable(port string) bool {
	ln, err := net.Listen("tcp4", "0.0.0.0:"+port)
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// findFreePort returns the first available port at or above start.
func findFreePort(start string) (string, error) {
	n, err := strconv.Atoi(start)
	if err != nil {
		return "", fmt.Errorf("invalid port %q", start)
	}
	for p := n; p <= n+1000 && p <= 65535; p++ {
		if portAvailable(strconv.Itoa(p)) {
			return strconv.Itoa(p), nil
		}
	}
	return "", fmt.Errorf("no free port found at or above %d", n)
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, in, mode)
}

// sanitizeDBName converts a service name into a valid postgres identifier.
func sanitizeDBName(name string) string {
	s := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		default:
			return '_'
		}
	}, name)
	if s == "" || (s[0] >= '0' && s[0] <= '9') {
		s = "db_" + s
	}
	return strings.ToLower(s)
}

func fatal(err error) {
	fmt.Fprintf(os.Stderr, "ufab: %v\n", err)
	os.Exit(1)
}
