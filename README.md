# FerretDB v1 Fork by xet7

WeKan has been tested with MongoDB 3–9 across WeKan releases.

See the [database version test matrix](docs/understanding-ferretdb.md#database-version-test-matrix)
for the FerretDB v1 storage backends, version lines, and direct MongoDB
comparison servers covered by the WeKan checkout's Tests menu.

# Download

https://github.com/wekan/FerretDB/releases

Every platform has two binaries, each with a `<name>.sha256sum` beside it:

| Asset | Handlers |
| --- | --- |
| `ferretdb-<arch>`, `ferretdb-<arch>.exe` | all: SQLite, PostgreSQL, MySQL/MariaDB, SAP HANA |
| `ferretdb-sqlite-<arch>`, `ferretdb-sqlite-<arch>.exe` | SQLite only: smaller, and `--handler` defaults to `sqlite` |

The SQLite-only binary is built with
`-tags ferretdb_no_postgresql,ferretdb_no_mysql` (and without `ferretdb_hana`);
`./build.sh build-sqlite` makes the same one locally as `bin/ferretdb-sqlite`.

# Docker

Two images, both multi-arch and both defaulting to SQLite in `/state`:
`ferretdb` (every handler) and `ferretdb-sqlite` (the SQLite handler only, made
of the `ferretdb-sqlite-<arch>` binaries). Use `ferretdb-sqlite` unless you need
PostgreSQL, MySQL, MariaDB or SAP HANA.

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

# Oracle and SQL Server development builds

Build the experimental handlers with:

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

Point the URL at a dedicated test database before running these commands:

```sh
./build.sh test-oracle
./build.sh test-sqlserver
./build.sh test-oracle '^Test(InsertFind|UpdateCommentMethod|DeleteSimple)$'
```

The optional Go test regex also selects cases from the existing FerretDB
integration suite. Use `'.'` to include all integration tests.

# Roadmap

[ROADMAP](ROADMAP.md)
