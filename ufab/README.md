<!--
Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC

SPDX-License-Identifier: MIT
-->

# ufab

`ufab` runs a Fabrica service in containers or as a local process. Build it
with `make build-ufab` from the Fabrica repository root.

```sh
ufab start
ufab start --engine podman
ufab start --local --db sqlite
ufab start --local --db postgres --engine docker
ufab sql --name my-service 'select * from resources;'
ufab stop --name my-service
```

By default, ufab checks Docker first and then Podman if Docker or its Compose
provider is unavailable. `--engine docker` or `--engine podman` requires that
specific engine; `--engine auto` selects automatically. Podman requires a
working external Compose provider. No fallback occurs after startup begins.
The selected engine and connection are recorded so later `stop` and `sql`
operations do not accidentally use a different engine or connection. Restore
the original context and environment if they have changed. A restart with
preserved data uses the recorded engine and connection as well.

`--local` runs the service binary on the host. File and SQLite storage do not
need a container engine; PostgreSQL still runs in a container, with its port
bound to localhost. `--engine` has no effect for local file or SQLite services.
Local mode requires a host-compatible service binary and is
supported on Linux with pidfd support and on Windows. Local SQLite queries
require `sqlite3` in `PATH`. On Windows, stopping a local service terminates
the process; on Linux, ufab sends SIGTERM and reports a timeout if it does not
exit.

Local file and SQLite data lives under `UFAB_HOME/<project>/data`, where the
project name is derived from the service name; PostgreSQL
uses an engine-managed volume. Local data is **preserved** by `ufab stop`.
To remove ufab-managed local data, use:

```sh
ufab stop --name my-service --delete-data
```

For containerized services, `stop` continues to remove the volume by default;
use `--keep-volumes` to preserve it. `--delete-data` is only for local
services. Local service output is written to `UFAB_HOME/<service>/service.log`.
The default `UFAB_HOME` is `~/.ufab`. Existing legacy Docker Compose state and
`FABRUN_` environment variables remain supported.

For local PostgreSQL, the connection URL is passed as a service command-line
argument and may be visible to other users who can inspect processes. Avoid
using sensitive credentials on shared systems. Set `UFAB_PG_USER` and
`UFAB_PG_PASSWORD` to select the database credentials.

If a previous ufab operation was interrupted and left a `.lock` file in the
service state directory, remove that file only after confirming that no ufab
operation for that service is running.
