<!--
Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC

SPDX-License-Identifier: MIT
-->

# Service integration tests

Each subdirectory generates a service from its resource definitions, runs it in
Docker with [fabrun](../../fabrun), and tests it over HTTP with Go tests written
with [testify](https://github.com/stretchr/testify).

| Directory | Example |
| --- | --- |
| [core](core) | Node ([03-fru-service](../../examples/03-fru-service) `FRUSpec`) and User ([12-storage-annotations](../../examples/12-storage-annotations) `UserSpec`, without annotations), generated with file, sqlite, and postgres storage and tested with one shared suite |
| [storage-annotations](storage-annotations) | [12-storage-annotations](../../examples/12-storage-annotations) `UserSpec` with storage annotations, tested with sqlite or postgres |

## Requirements

- Go, GNU make, and a POSIX shell (Linux, macOS, or Cygwin/MSYS on Windows)
- Docker with `docker compose` (used by fabrun to run the service)

## Running

From the fabrica repository root, run every service test suite:

```sh
make test-services
```

`make up` and `make test-only` can be repeated against the same generated
service; tests create uniquely named resources so they can be re-run while the
service is up.

Running `go test ./...` in this directory without `FABRICA_EXAMPLE_URL` set
skips the tests.

### core

[core](core) generates the same service three times,
into `build/<service>-<backend>/`, and runs one suite against each. Every step exists for
all backends and per backend (`file`, `sqlite`, `postgres`):

```sh
cd test/services/core
make test                 # test-file, test-sqlite, test-postgres (continues past failures)
make test-sqlite          # generate-sqlite + up-sqlite + test-only-sqlite + down-sqlite

make generate             # or generate-file / generate-sqlite / generate-postgres
make up                   # or up-<backend>; all three can run at once
make test-only            # or test-only-<backend>
make down                 # or down-<backend>
```

Ports: `PORT_file` (18082), `PORT_sqlite` (18083), `PORT_postgres` (18084), and
`PG_PORT` (15433) for the postgres database container. The sqlite server needs
cgo, so it is built with the host toolchain by default (a linux host with a C
compiler); set `BUILD_IN_DOCKER=1` to build it in a `golang:<ver>-bookworm`
container instead. The suite is grouped into service, CRUD, patch, status,
validation, and conditional-request (ETag/If-Match) tests; see the package doc
in `suite_test.go`.

### storage-annotations

[storage-annotations](storage-annotations) tests defaults, uniqueness,
immutability, and sensitive password storage. Annotation support is under
development, so these tests are expected to fail until that work lands.

```sh
cd test/services/storage-annotations
make test                 # generate + up + test-only + down
make test DB=postgres     # use postgres instead of sqlite

make generate
make up
make test-only
make down
```

The default service port is `PORT=18080`; `PG_PORT=15433` is used for
postgres. SQLite requires a Linux C toolchain; set `BUILD_IN_DOCKER=1` to
build its server in a container instead. Use the same `DB` and other settings
for each step when running them separately. `TEST_FLAGS` controls the Go test
arguments, and `NAME` overrides the fabrun container name.

## Adding a service test

Create a subdirectory with a `resource-defs/` directory of annotated `<Name>Spec`
files, a `Makefile` providing the `generate`, `up`, `test-only`, `down`, and
`test` targets (see `core/Makefile`), and a `_test.go` file. The
root `make test-services` target picks up any subdirectory that has
a `Makefile`.
