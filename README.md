# FerretDB v1 Fork by xet7

WeKan has been tested with MongoDB 3–9 across WeKan releases.

See the [database version test matrix](docs/understanding-ferretdb.md#database-version-test-matrix)
for the FerretDB v1 backends and versions that passed live WeKan query and index
checks, including the opt-in SAP HANA Express target and separate MongoDB comparisons.

# Download

https://github.com/wekan/FerretDB/releases

Every platform has two binaries, each with a `<name>.sha256sum` beside it:

| Asset | Handlers |
| --- | --- |
| `ferretdb-<arch>`, `ferretdb-<arch>.exe` | SQLite, PostgreSQL, MySQL/MariaDB, SAP HANA SQL and Document Store, Oracle, SQL Server, Firebird, libSQL Server, Turso Cloud |
| `ferretdb-sqlite-<arch>`, `ferretdb-sqlite-<arch>.exe` | SQLite only: smaller, and `--handler` defaults to `sqlite` |

The SQLite-only binary is built with
`-tags ferretdb_no_postgresql,ferretdb_no_mysql` (and without `ferretdb_hana`);
`./build.sh build-sqlite` makes the same one locally as `bin/ferretdb-sqlite`.

# Docker

Two images, both multi-arch and both defaulting to SQLite in `/state`:
`ferretdb` (every handler) and `ferretdb-sqlite` (the SQLite handler only, made
of the `ferretdb-sqlite-<arch>` binaries). Use the full image for the external
databases in the [version matrix](docs/understanding-ferretdb.md#database-version-test-matrix).

- [GitHub](https://ghcr.io/wekan/ferretdb-sqlite)
```
image: ghcr.io/wekan/ferretdb-sqlite:latest
```
- [Docker Hub](https://hub.docker.com/r/wekanteam/ferretdb-sqlite)
```
image: wekanteam/ferretdb-sqlite:latest
```
- [RedHat Quay.io](https://quay.io/wekan/ferretdb-sqlite)
```
image: quay.io/wekan/ferretdb-sqlite:latest
```

Every handler:

- [GitHub](https://ghcr.io/wekan/ferretdb)
```
image: ghcr.io/wekan/ferretdb:latest
```
- [Docker Hub](https://hub.docker.com/r/wekanteam/ferretdb)
```
image: wekanteam/ferretdb:latest
```
- [RedHat Quay.io](https://quay.io/wekan/ferretdb)
```
image: quay.io/wekan/ferretdb:latest
```

The Docker release workflow attempts Docker Hub, Quay.io and GHCR independently.
Each registry login has two attempts with a two-minute timeout per attempt. An
unavailable registry, invalid credentials or a failed push does not prevent the
remaining registries from receiving the version tag and `latest`. After all
attempts, the workflow reports how many images were published and fails if any
failed; images already published remain available. A release made before the
SQLite-only build has no `ferretdb-sqlite-<arch>` assets, so only `ferretdb` is
published for it. A repository's first push creates it with the registry's
default visibility (private on Quay.io and GHCR), so a new image name has to be
made public once after its first release.

# Local text search

See [text search](docs/text-search.md) for ranked queries, counts, and
combining text and vector results.

# Vector search

See [vector search](docs/vector-search.md) for exact ranking on local storage
backends, tenant filters and native approximate indexes on PostgreSQL with
pgvector and [MariaDB 11.7+](docs/vector-search.md#approximate-search-on-mariadb).

# Amazon DocumentDB 8.0

FerretDB v1 can proxy MongoDB wire traffic to an existing Amazon DocumentDB
8.0 cluster over verified TLS. See the [setup and compatibility guide](docs/amazon-documentdb.md)
for connection strings, Docker Compose, vector search and change-stream limits.

# SQLite time-series collections

See [time-series collections](docs/time-series.md) for collection creation and supported reads and writes.

# Azure Cosmos DB for MongoDB (RU)

See the [Cosmos DB connection guide](docs/azure-cosmos-db.md) for direct
Meteor and WeKan configuration and the generic FerretDB proxy option.
Live Cosmos DB verification is pending.

# Oracle and SQL Server development builds

The full binary and image include the experimental Oracle and SQL Server
handlers. To build a local binary that includes them, run:

```sh
./build.sh build-enterprise-sql
```

The command writes `bin/ferretdb-enterprise-sql`. Use `--handler=oracle --oracle-url="$FERRETDB_ORACLE_URL"` or
`--handler=sqlserver --sqlserver-url="$FERRETDB_SQLSERVER_URL"`. The Oracle URL
includes a pluggable database service, for example
`oracle://user:password@localhost:1521/FREEPDB1`. The SQL Server URL includes
the database, for example `sqlserver://user:password@localhost:1433?database=ferretdb`.
FerretDB creates its own tables in the connected schema. On Oracle, the user
needs tablespace quota and permission to create tables and sequences. On SQL
Server, grant permission to create tables in the user's default schema.

The storage URL is the SQL service account. To authenticate MongoDB clients,
enable `--test-enable-new-auth` and configure an initial SCRAM-SHA-256 user with
the `--setup-database`, `--setup-username`, and `--setup-password` options.
Keep this trusted account configured to manage local users. Assign
[`read`, `readWrite`, `readAnyDatabase` or `readWriteAnyDatabase` roles](docs/reference/supported-commands.md#local-database-roles)
before upgrading users with empty grants.
For maintenance, see [dbAdmin and dbAdminAnyDatabase](docs/reference/supported-commands.md#database-administration).
See [database profiling](docs/configuration/observability.md#database-profiling) for slow-operation sampling and filters.
For cross-user session listings,
see [the supported clusterMonitor privileges](docs/reference/supported-commands.md#session-listing-privileges).
See [operation monitoring and cancellation](docs/reference/supported-commands.md#operation-cancellation) for separate monitoring and interruption grants.
Authorization coverage is partial.
The setup account can create [custom diagnostic roles](docs/reference/supported-commands.md#custom-diagnostic-roles)
to grant operation or session visibility separately. Custom roles on `admin`
can also [inherit database roles](docs/reference/supported-commands.md#inheriting-diagnostic-and-database-roles)
for access to selected databases. Use [database-scoped custom roles](docs/reference/supported-commands.md#database-scoped-custom-roles)
to group existing roles within one application database.

You can also [restrict new SCRAM logins by IP address](docs/reference/supported-commands.md#local-scram-address-restrictions).
Do not rely on this experimental mode for tenant isolation.


Point the URL at a dedicated test database before running these commands:

```sh
./build.sh test-oracle
./build.sh test-sqlserver
./build.sh test-oracle '^Test(InsertFind|UpdateCommentMethod|DeleteSimple)$'
```

For Firebird, use `--handler=firebird --firebird-url="$FERRETDB_FIREBIRD_URL"`.
For example, use
`firebird://SYSDBA:PASSWORD@localhost:3050/var/lib/firebird/data/ferretdb.fdb`
with an existing dedicated database. `./build.sh test-firebird` runs the live
schema and wire tests. The official images tagged `3`, `4`, and `5` are in
the WeKan database matrix.

The optional Go test regex also selects cases from the existing FerretDB
integration suite. Use `'.'` to include all integration tests.

## SAP HANA Express

Use `--handler=hana-sql --hana-sql-url="$FERRETDB_HANA_SQL_URL"` with a
dedicated HANA schema. Grant the storage user permission to create tables and
indexes. FerretDB stores BSON in SQL tables and uses ordinary SQL indexes.
The `hana` handler continues to open existing Document Store collections
using `--hana-url`. The two handlers use separate storage layouts.

In a WeKan checkout, `./build.sh test-db sap-hana` starts the tested Docker
image and runs the WeKan query and index checks. This command accepts SAP's
license at container startup. To run the SQL and MongoDB-wire tests against an
existing test instance, set `FERRETDB_HANA_SQL_URL` and run:

```sh
./build.sh test-hana-sql '^Test(InsertFind|UpdateCommentMethod|DeleteSimple)$'
```

## Turso Database, DuckDB, libSQL Server and Turso Cloud

These experimental handlers use the shared BSON SQL storage schema.

| Handler | Binary | Storage connection flag |
| --- | --- | --- |
| `turso` | `./build.sh build-turso` → `bin/ferretdb-turso` | `--turso-url=/path/to/turso.db` |
| `duckdb` | `./build.sh build-duckdb` → `bin/ferretdb-duckdb` | `--duckdb-url=/path/to/duckdb.db` |
| `libsql` | Full binary | `--libsql-url=http://127.0.0.1:8080` |
| `turso-cloud` | Full binary | `--turso-cloud-url=libsql://DATABASE-ORG.turso.io` |

The Turso build uses a bundled native Rust library without CGO. DuckDB's
build requires CGO and a compatible C/C++ toolchain. The remote libSQL and
Turso Cloud handlers use Go networking and do not load a native engine.
Use a dedicated database or file for each FerretDB installation. These
handlers create their own tables and indexes. Use one FerretDB writer per
storage database or file.

Set `FERRETDB_TURSO_CLOUD_AUTH_TOKEN` for Turso Cloud. For an authenticated
self-hosted libSQL endpoint, set `FERRETDB_LIBSQL_AUTH_TOKEN`. Supply tokens
as environment variables. The [official libSQL Docker image](https://github.com/tursodatabase/libsql/blob/main/docs/DOCKER.md)
can be used for a local test.

In this FerretDB checkout, run `./build.sh test-sqlstore-local` for the
Turso and DuckDB storage tests and MongoDB wire tests for partial TTL cleanup
and `collMod`.

In the WeKan checkout, run `./build.sh test-db turso,duckdb,libsql` to test
both native builds and a temporary libSQL Docker instance. To test managed
Turso Cloud, set `FERRETDB_TURSO_CLOUD_URL` and
`FERRETDB_TURSO_CLOUD_AUTH_TOKEN` for a disposable database, then run
`./build.sh test-db turso-cloud`.

## IBM driver compatibility probes

The tools module has opt-in tests for pure-Go DRDA drivers against IBM Db2
Community Edition and Informix Developer Edition. They require a disposable
database where the test user can create and drop a table. Set the applicable
URL and run `./build.sh test-ibm-drivers`.

| URL variable | Driver | Official server image |
| --- | --- | --- |
| `FERRETDB_DB2_PROBE_URL` | `github.com/go-db2/go-db2` | `icr.io/db2_community/db2:latest` |
| `FERRETDB_DB2_DALIBO_PROBE_URL` | `gitlab.com/dalibo/go-drda` | `icr.io/db2_community/db2:latest` |
| `FERRETDB_INFORMIX_PROBE_URL` | `github.com/go-db2/go-db2` | `icr.io/informix/informix-developer-database:latest` |
| `FERRETDB_INFORMIX_DALIBO_PROBE_URL` | `gitlab.com/dalibo/go-drda` | `icr.io/informix/informix-developer-database:latest` |

Both drivers connected to Db2 12.1.6. The go-db2 probe could insert and read
small binary payloads, but larger inserts reported success without a readable
row. The Dalibo driver rejected table creation. On Informix 15.0.1, go-db2
could query the catalog but rejected bound writes, and the Dalibo driver
failed to decode the query reply. These tests are separate from the release
build and from the supported-backend matrix.

# Roadmap

[ROADMAP](ROADMAP.md)
