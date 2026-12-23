---
sidebar_position: 1
---

# Configuration flags

FerretDB provides numerous configuration flags you can customize to suit your needs and environment.
You can always see the complete list by using `--help` flag.
To make user experience cloud native, every flag has its environment variable equivalent.
There is no configuration file.

:::info
Some default values are overridden in [our Docker image](../quickstart-guide/docker.md).
:::

<!-- Keep order in sync with the `--help` output -->

<!-- For <br /> -->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD033 -->

## General

| Flag              | Description                                                       | Environment Variable     | Default Value                  |
| ----------------- | ----------------------------------------------------------------- | ------------------------ | ------------------------------ |
| `-h`, `--help`    | Show context-sensitive help                                       |                          | false                          |
| `--version`       | Print version to stdout and exit                                  |                          | false                          |
| `--handler`       | Backend handler                                                   | `FERRETDB_HANDLER`       | `pg` (PostgreSQL)              |
| `--mode`          | [Operation mode](operation-modes.md)                              | `FERRETDB_MODE`          | `normal`                       |
| `--state-dir`     | Path to the FerretDB state directory<br />(set to `-` to disable) | `FERRETDB_STATE_DIR`     | `.`<br />(`/state` for Docker) |
| `--repl-set-name` | Replica set name<br />(should be set for OpLog to work correctly) | `FERRETDB_REPL_SET_NAME` | empty                          |

## Interfaces

| Flag                     | Description                                                                               | Environment Variable            | Default Value                                |
| ------------------------ | ----------------------------------------------------------------------------------------- | ------------------------------- | -------------------------------------------- |
| `--listen-addr`          | Listen TCP address                                                                        | `FERRETDB_LISTEN_ADDR`          | `127.0.0.1:27017`<br />(`:27017` for Docker) |
| `--listen-unix`          | Listen Unix domain socket path                                                            | `FERRETDB_LISTEN_UNIX`          |                                              |
| `--listen-tls`           | Listen TLS address (see [here](../security/tls-connections.md))                           | `FERRETDB_LISTEN_TLS`           |                                              |
| `--listen-tls-cert-file` | TLS cert file path                                                                        | `FERRETDB_LISTEN_TLS_CERT_FILE` |                                              |
| `--listen-tls-key-file`  | TLS key file path                                                                         | `FERRETDB_LISTEN_TLS_KEY_FILE`  |                                              |
| `--listen-tls-ca-file`   | TLS CA file path                                                                          | `FERRETDB_LISTEN_TLS_CA_FILE`   |                                              |
| `--proxy-addr`           | Proxy address                                                                             | `FERRETDB_PROXY_ADDR`           |                                              |
| `--proxy-tls-cert-file`  | Proxy TLS cert file path                                                                  | `FERRETDB_PROXY_TLS_CERT_FILE`  |                                              |
| `--proxy-tls-key-file`   | Proxy TLS key file path                                                                   | `FERRETDB_PROXY_TLS_KEY_FILE`   |                                              |
| `--proxy-tls-ca-file`    | Proxy TLS CA file path                                                                    | `FERRETDB_PROXY_TLS_CA_FILE`    |                                              |
| `--proxy-documentdb5`   | Translate MongoDB vector queries to Amazon DocumentDB 5.0 HNSW syntax                     | `FERRETDB_PROXY_DOCUMENTDB5`     | `false`                                      |
| `--proxy-documentdb8`   | Convert BSON query vectors to arrays for Amazon DocumentDB 8.0                             | `FERRETDB_PROXY_DOCUMENTDB8`     | `false`                                      |
| `--debug-addr`           | Listen address for HTTP handlers for metrics, profiling, etc<br />(set to `-` to disable) | `FERRETDB_DEBUG_ADDR`           | `127.0.0.1:8088`<br />(`:8088` for Docker)   |

## Backend handlers

<!-- Do not document alpha backends -->

### PostgreSQL

[PostgreSQL backend](../understanding-ferretdb.md#postgresql) can be enabled by
`--handler=pg` flag or `FERRETDB_HANDLER=pg` environment variable.

| Flag               | Description                     | Environment Variable      | Default Value                        |
| ------------------ | ------------------------------- | ------------------------- | ------------------------------------ |
| `--postgresql-url` | PostgreSQL URL for 'pg' handler | `FERRETDB_POSTGRESQL_URL` | `postgres://127.0.0.1:5432/ferretdb` |

FerretDB uses [pgx v5](https://github.com/jackc/pgx) library for connecting to PostgreSQL.
Supported URL parameters are documented there:

- https://pkg.go.dev/github.com/jackc/pgx/v5/pgconn#ParseConfig
- https://pkg.go.dev/github.com/jackc/pgx/v5#ParseConfig
- https://pkg.go.dev/github.com/jackc/pgx/v5/pgxpool#ParseConfig

Additionally:

- `pool_max_conns` parameter is set to 50 if it is unset in the URL;
- `application_name` is always set to "FerretDB";
- `timezone` is always set to "UTC".

### SQLite

[SQLite backend](../understanding-ferretdb.md#sqlite) can be enabled by
`--handler=sqlite` flag or `FERRETDB_HANDLER=sqlite` environment variable.

| Flag           | Description                                 | Environment Variable  | Default Value                                     |
| -------------- | ------------------------------------------- | --------------------- | ------------------------------------------------- |
| `--sqlite-url` | SQLite URI (directory) for 'sqlite' handler | `FERRETDB_SQLITE_URL` | `file:data/` `.`<br />(`file:/state/` for Docker) |

FerretDB uses [modernc.org/sqlite](https://gitlab.com/cznic/sqlite) library for accessing SQLite database files.

For an 8.3 shared SQLite file, build the optional CGo driver:

```sh
CGO_ENABLED=1 CGO_CFLAGS="-O2 -DSQLITE_ENABLE_8_3_NAMES=2" \
  go build -tags ferretdb_sqlite_short,sqlite_dbstat ./cmd/ferretdb
```

Use a directory URI such as `file:/data/?dbext=db&shortnames=1`. All clients
must use the same short WAL, SHM and journal naming policy. The binary still
uses the default driver for ordinary SQLite URIs.

Supported URL parameters are documented there:

- https://www.sqlite.org/uri.html
- https://pkg.go.dev/modernc.org/sqlite#Driver.Open
- https://www.sqlite.org/pragma.html

Additionally:

- `_pragma=auto_vacuum(none)` parameter is set if that PRAGMA is not present;
- `_pragma=busy_timeout(30000)` parameter is set if that PRAGMA is not present;
- `_pragma=journal_mode(wal)` parameter is set if that PRAGMA is not present;
- `_pragma=synchronous(normal)` parameter is set if that PRAGMA is not present;
- `_pragma=cache_size(-16384)` parameter is set if that PRAGMA is not present (16 MiB page cache per connection);
- `_pragma=mmap_size(134217728)` parameter is set if that PRAGMA is not present (128 MiB memory-mapped I/O);
- `_pragma=temp_store(memory)` parameter is set if that PRAGMA is not present.

Slow SQLite statements (at or above `FERRETDB_SLOW_QUERY_THRESHOLD`, default `1s`; set `0` to disable) are logged at WARN level.

One difference is that URI should point to the existing directory (with absolute or relative path), not to a single database file.
That allows FerretDB to work with multiple databases.

In-memory SQLite databases are fully supported.
In that case, the URI should still point to the existing directory (that will be unused).
For example: `file:./?mode=memory`.

## Miscellaneous

| Flag                     | Description                                                                     | Environment Variable            | Default Value    |
| ------------------------ | ------------------------------------------------------------------------------- | ------------------------------- | ---------------- |
| `--log-level`            | Log level: 'debug', 'info', 'warn', 'error'                                     | `FERRETDB_LOG_LEVEL`            | `info`           |
| `--[no-]log-uuid`        | Add instance UUID to all log messages                                           | `FERRETDB_LOG_UUID`             |                  |
| `--[no-]metrics-uuid`    | Add instance UUID to all metrics                                                | `FERRETDB_METRICS_UUID`         |                  |
| `--otel-traces-url`      | OpenTelemetry OTLP/HTTP traces endpoint URL (e.g. `http://host:4318/v1/traces`) | `FERRETDB_OTEL_TRACES_URL`      | empty (disabled) |
| `--test-enable-new-auth` | Enable new authentication mode                                                  | `FERRETDB_TEST_ENABLE_NEW_AUTH` | false            |
| `--setup-database`       | Setup database during backend initialization                                    | `FERRETDB_SETUP_DATABASE`       |                  |
| `--setup-username`       | Setup user during backend initialization                                        | `FERRETDB_SETUP_USERNAME`       |                  |
| `--setup-password`       | Setup user's password                                                           | `FERRETDB_SETUP_PASSWORD`       |                  |
| `--setup-timeout`        | Setup timeout                                                                   | `FERRETDB_SETUP_TIMEOUT`        | `30s`            |
| `--telemetry`            | Enable or disable [basic telemetry](../telemetry.md)                               | `FERRETDB_TELEMETRY`            | `undecided`      |

<!-- Do not document `--test-XXX` flags here -->

<!-- markdownlint-restore -->

## PostgreSQL index statistics after a restart

To retain observed `$indexStats` baselines, keep the same writable
`--state-dir` across restarts. In Docker, mount a persistent volume at
`/state`. Each instance should have its own state directory.

FerretDB stores a file per observed collection in `state.json.pg-scans/`.
The filename is the collection UUID. The file records PostgreSQL index
IDs, timestamps and scan offsets. A collection rename keeps the file.
Dropping the collection through that instance removes it.

With `--state-dir=-` observations stay in memory. An unreadable or damaged
file is ignored. A failed save leaves the current observations available
in memory. This feature requires no PostgreSQL write privileges for
`$indexStats`. A reset that occurred without a usable observation may
still affect the reported scan count.
