# WeKan on FerretDB — Compatibility Roadmap

This roadmap tracks what is needed to run [WeKan](https://github.com/wekan/wekan)
(Meteor 3 / MongoDB) on **FerretDB v1.24.2 with the SQLite backend** (this repo,
`main-v1` branch), and compares that against **FerretDB v2** (`main`, PostgreSQL +
DocumentDB).

**Current wire-library compatibility - keep `github.com/FerretDB/wire` at
0.0.8 for this v1 fork.** Version 0.1.7 is a substantial API redesign for newer
FerretDB code, not a drop-in dependency update. The current v1 BSON and message
handlers compile and preserve their protocol behavior with 0.0.8.

| Area | wire 0.0.8 | wire 0.1.7 |
|---|---|---|
| Minimum Go | Go 1.22 | Go 1.24 |
| BSON driver integration | Internal BSON implementation | Adds MongoDB driver v1 and v2 conversion support |
| Document indexing | `GetByIndex(i)` | Removed; callers use the `All()` iterator |
| OP_MSG sections | Public `OpMsgSection` with kind, identifier and documents | Internal `opMsgSection`; public per-section metadata is removed |
| Section access | `RawSection0()` and `Sections() []OpMsgSection` | `Section0Raw()` and a combined `Sections()` result |
| OP_QUERY | `Query()` returns a document | `Query()` returns a document and an error |
| NaN validation | Configurable with `wire.CheckNaNs` | The public setting is removed |
| Decoding | Primarily one decoding path | Separate raw, shallow and deep decoding APIs |
| BSON utilities | Basic access and iteration | Adds copying, JSON conversion, equality, sorting and richer logging |
| Message sizing | Primarily marshal-oriented | Adds explicit `Size()` methods |
| Tests | Original protocol and BSON tests | Expanded BSON, fuzz and FerretDB v1/v2 test support |

FerretDB v1 currently depends on four interfaces removed or changed in 0.1.7:
`Document.GetByIndex`, `OpMsg.RawSection0`, public OP_MSG section metadata and
`wire.CheckNaNs`. It also expects the old single-result `OpQuery.Query()`
signature. Some calls can be migrated mechanically - for example,
`GetByIndex` to `All()` - but the OP_MSG change is architectural: this fork
uses each section identifier to attach its document sequence to the command
document, and 0.1.7 no longer exposes those sections in that form.

A future 0.1.7 upgrade therefore requires a coordinated rewrite of the v1
message-handling layer, including positive, malformed-message and
document-sequence regression tests. Until that migration exists, dependency
updates must retain 0.0.8 in both the root and integration modules. Pinning
0.0.8 does not roll back the other maintained FerretDB dependencies.

Everything is consolidated into the single **[Compatibility matrix](#compatibility-matrix)**
below: every capability, by category, with whether WeKan uses it, the status in v1
and v2, what is missing, and which tests cover it. The v1 and v2 columns were
validated against the actual code on the `main-v1` and `main` branches (see
[Validation notes](#validation-notes)).

**Assumptions**

- WeKan **attachments are stored on the filesystem** (`WRITABLE_PATH`, storage
  strategy `fs`), not in the database — so **GridFS is out of scope**. GridFS is
  only exercised if an admin explicitly selects the `gridfs` backend or migrates
  legacy CollectionFS data. See WeKan `models/attachments.server.js`,
  `models/lib/fileStoreStrategy.js`, `server/lib/mongoStartup.js` (startup notice:
  *"Attachments and avatars are stored ON DISK under WRITABLE_PATH, NOT in MongoDB"*).
- Core CRUD (`insert`, `find`, `count`, `update` with `$set`, `findOneAndUpdate`)
  has already been **verified working** against this FerretDB v1.24.2 SQLite build
  with the MongoDB wire driver.

---

## Contents

1. [Introduction — what this fork does](#introduction--what-this-fork-does)
2. [Where FerretDB info is visible in WeKan](#where-ferretdb-info-is-visible-in-wekan)
3. [FerretDB CLI options](#ferretdb-cli-options)
4. [FerretDB settings (SQLite pragmas + environment variables)](#ferretdb-settings-sqlite-pragmas--environment-variables)
5. [Features & fixes added AFTER xet7 forked FerretDB](#features--fixes-added-after-xet7-forked-ferretdb)
6. [Features & fixes already present BEFORE the fork](#features--fixes-already-present-before-the-fork)
7. [Backend parity for Meteor (PostgreSQL / MySQL / MariaDB / SAP HANA)](#backend-parity-for-meteor-postgresql--mysql--mariadb--sap-hana)
8. [Compatibility matrix](#compatibility-matrix) — the detailed capability-by-capability reference

---

## Introduction — what this fork does

**wekan/FerretDB** (this repo, `main-v1` branch) is a fork of **upstream FerretDB
v1.24.2** whose job is to let [WeKan](https://github.com/wekan/wekan) — a Meteor 3
app written against MongoDB — run on a single, embedded, **zero-dependency**
database. FerretDB is a Go server that speaks the **MongoDB wire protocol** and
translates it to a real storage backend; this fork ships and tests the **SQLite
backend**, so WeKan gets a "MongoDB" that is just one file on disk
(`WRITABLE_PATH/files/db/`), with no separate `mongod` process, replica set, or
tuning to run.

On top of upstream v1.24.2 the fork adds the pieces WeKan actually needs and the
performance/robustness fixes that surfaced running a real WeKan workload:
a completed **OpLog + single-node replica-set handshake** (so Meteor tails
changes instead of poll-and-diff), **SQLite performance pragmas + connection-pool
sizing + filter pushdown**, **slow-query logging**, crash/migration robustness,
a large **aggregation / query-operator build-out**, richer **index options**,
**session/transaction compatibility commands**, **telemetry lockdown**, and the
fork's own build/release/Docker tooling. Every WeKan platform that defaults to
FerretDB — the **Snap**, **Sandstorm**, the **Docker** image/compose, and the
prebuilt **bundle** (`releases/ferretdb/start-wekan.sh` / `.bat`) — launches this
binary with `--repl-set-name=rs0` and points WeKan at it, with polling kept as an
automatic fallback.

This document is both a **roadmap** (the compatibility matrix at the end tracks
v1-vs-v2 capability status) and a **reference**: where to see FerretDB info inside
WeKan, the CLI options and settings, and exactly what the fork changed.

---

## Where FerretDB info is visible in WeKan

**Admin Panel → Info (Version page)** — WeKan's `getStatistics()` method
([`server/statistics.js`](https://github.com/wekan/wekan/blob/main/server/statistics.js))
runs `buildInfo` / `serverStatus` against the database and Meteor internals and
renders this table
([`client/components/settings/informationBody.jade`](https://github.com/wekan/wekan/blob/main/client/components/settings/informationBody.jade)):

| Row | For FerretDB it shows |
|---|---|
| Database type | `FerretDB` (detected from `buildInfo.ferretdbVersion`/`ferretdb`) |
| MongoDB compatible version | the MongoDB wire version FerretDB reports (~5.0 / FCV 7.0) |
| Database commit | `buildInfo.gitVersion` |
| **FerretDB version** | e.g. `v1.24.2-<n>-g<sha>` (fork build), from `buildInfo.ferretdbVersion` |
| **FerretDB commit** | the fork's git commit |
| MongoDB storage engine | `SQLite` (the embedded backend) |
| **MongoDB Oplog enabled** | `true` when Meteor has a live oplog handle, else `false` |
| **Reactivity mode** | the driver actually LIVE now: `oplog` / `changeStreams` / `polling` |
| **Reactivity order** | the configured `METEOR_REACTIVITY_ORDER` (what was requested) |
| **DDP transport** | the configured `DDP_TRANSPORT` |

Read together, **Reactivity mode** (live) next to **Reactivity order** (requested)
tell you whether OpLog actually came up or fell back to polling.

**Admin Panel → Problems → Speed / Tests** — WeKan's event-log subsystem
([`models/eventLog.js`](https://github.com/wekan/wekan/blob/main/models/eventLog.js))
records performance and self-check problems (including slow HTTP requests and
database errors FerretDB reports back to WeKan) into the existing WeKan database
and surfaces per-area counts with an acknowledge button.

**FerretDB server logs** — FerretDB logs to its process output (Snap:
`journalctl` for the `wekan.ferretdb` service; Docker: `docker logs`; Sandstorm:
the grain log; bundle: the terminal). The fork defaults the log level to **error**
(quiet) but always emits a `slow query: <statement>` **WARN** line for any SQL
statement at or above `FERRETDB_SLOW_QUERY_THRESHOLD` (default 1s) — the single
most useful signal for "everything is slow" investigations.

---

## FerretDB CLI options

The `ferretdb` binary uses Kong with `kong.DefaultEnvars("FERRETDB")`, so almost
every flag `--foo-bar` also reads the environment variable `FERRETDB_FOO_BAR`.
Defined in [`cmd/ferretdb/main.go`](cmd/ferretdb/main.go). Commands: `run`
(default, runs the server) and `ping` (ping a running instance).

**General**

| Flag | Env var | Default | Purpose |
|---|---|---|---|
| `--handler` | `FERRETDB_HANDLER` | `postgresql` (WeKan uses `sqlite`) | Storage backend handler |
| `--mode` | `FERRETDB_MODE` | `normal` | Operation mode |
| `--state-dir` | `FERRETDB_STATE_DIR` | `.` | Directory holding `state.json` (instance UUID); `-` disables |
| `--repl-set-name` | `FERRETDB_REPL_SET_NAME` | `""` | **Replica-set name — enables the OpLog + replica-set handshake** (WeKan sets `rs0`) |
| `--version` | (n/a) | — | Print version and exit |

**Backend URL (one per handler)**

| Flag | Env var | Default | Purpose |
|---|---|---|---|
| `--sqlite-url` | `FERRETDB_SQLITE_URL` | `file:data/` | SQLite data **directory** URI (`file:`; must end with `/`) |
| `--postgresql-url` | `FERRETDB_POSTGRESQL_URL` | `postgres://127.0.0.1:5432/ferretdb` | PostgreSQL URL |
| `--mysql-url` | `FERRETDB_MYSQL_URL` | `mysql://127.0.0.1:3306/ferretdb` | MySQL URL (beta) |
| `--hana-url` | `FERRETDB_HANA_URL` | — | SAP HANA URL (experimental) |

**Listen / network**

| Flag | Env var | Default | Purpose |
|---|---|---|---|
| `--listen-addr` | `FERRETDB_LISTEN_ADDR` | `127.0.0.1:27017` | Listen TCP address |
| `--listen-unix` | `FERRETDB_LISTEN_UNIX` | `""` | Listen Unix-socket path |
| `--listen-tls` | `FERRETDB_LISTEN_TLS` | `""` | Listen TLS address |
| `--listen-tls-cert-file` / `--listen-tls-key-file` / `--listen-tls-ca-file` | `FERRETDB_LISTEN_TLS_*` | `""` | TLS cert / key / CA files |
| `--proxy-addr`, `--proxy-tls-*` | `FERRETDB_PROXY_*` | `""` | Proxy address + TLS (proxy/diff modes) |

**Logging / telemetry / debug**

| Flag | Env var | Default | Purpose |
|---|---|---|---|
| `--log-level` | `FERRETDB_LOG_LEVEL` | **`error`** (fork default; upstream `info`) | `DEBUG`/`INFO`/`WARN`/`ERROR` |
| `--log-format` | `FERRETDB_LOG_FORMAT` | `console` | `console`/`text`/`json` |
| `--log-uuid` / `--no-log-uuid` | `FERRETDB_LOG_UUID` | `false` | Add instance UUID to log lines |
| `--telemetry` | `FERRETDB_TELEMETRY` | **`disable`** (fork default; reporter never started) | Basic telemetry on/off |
| `--debug-addr` | `FERRETDB_DEBUG_ADDR` | `127.0.0.1:8088` | HTTP metrics/profiling/probes; `-` disables |
| `--metrics-uuid` / `--no-metrics-uuid` | `FERRETDB_METRICS_UUID` | `false` | Add instance UUID to metrics |
| `--otel-traces-url` | `FERRETDB_OTEL_TRACES_URL` | `""` | OpenTelemetry OTLP/HTTP traces endpoint |

**Setup / auth** (`--setup-database` requires `--test-enable-new-auth`, and
`--setup-database`+`--setup-username` must be used together):
`--setup-database`, `--setup-username`, `--setup-password`, `--setup-timeout`
(`30s`) — env `FERRETDB_SETUP_*`.

**Experimental / test** (`FERRETDB_TEST_*`): `--test-enable-new-auth`,
`--test-disable-pushdown`, `--test-enable-nested-pushdown`,
`--test-capped-cleanup-interval` (`1m`), `--test-capped-cleanup-percentage`
(`10`), `--test-batch-size` (`100`), `--test-max-bson-object-size-mi-b` (`16`),
`--test-records-dir`, and the `--test-telemetry-*` group.

---

## FerretDB settings (SQLite pragmas + environment variables)

**SQLite connection pragmas** — the fork applies these as DEFAULTS in
[`internal/backends/sqlite/metadata/pool/uri.go`](internal/backends/sqlite/metadata/pool/uri.go)
(`setDefaultValues`). Each is skipped if the operator already supplied a `_pragma`
of the same name in `--sqlite-url` — an operator setting always wins.

| Pragma | Value | Why |
|---|---|---|
| `busy_timeout` | `30000` (30 s) | Wait up to 30 s for a write lock instead of failing with `SQLITE_BUSY` (raised from upstream 10 s to survive heavy write load / big migrations) — #6480 |
| `journal_mode` | `wal` | Write-Ahead Logging → concurrent readers + one writer |
| `synchronous` | `normal` | Crash-safe under WAL; removes one `fsync` per commit (biggest write win) — #6480 |
| `cache_size` | `-65536` | 64 MiB page cache per connection (KiB, negative) — hot pages stay in RAM — #6480 |
| `mmap_size` | `268435456` | 256 MiB memory-mapped I/O — reads served from RAM — #6480 |
| `temp_store` | `memory` | Sorts / temp indexes in RAM |
| `auto_vacuum` | `none` | Disabled (upstream TODO #3612) |

**Environment variables specific to the fork / to how WeKan runs it**

| Env var | Default | Controls |
|---|---|---|
| `FERRETDB_REPL_SET_NAME` | `""` | Replica-set name; **set it (WeKan uses `rs0`) to auto-create `local.oplog.rs` and enable OpLog tailing** |
| `FERRETDB_SLOW_QUERY_THRESHOLD` | `1s` | Log any SQL statement at/above this at WARN (`500ms`, `2s`, …); `0`/negative disables — fork addition (#6480), read in `internal/util/fsql/slow.go` |
| `FERRETDB_TELEMETRY` / `DO_NOT_TRACK` | telemetry `disable` | Telemetry is off by default and the reporter loop is never started |
| `FERRETDB_STATE_DIR` | `.` | Where `state.json` lives (Sandstorm points it at writable `/var`) |

**On the WeKan side**, the OpLog is turned on per platform by
`WEKAN_FERRETDB_OPLOG` (default `true`; set `false` to force polling only) and
`WEKAN_FERRETDB_REPL_SET` (default `rs0`); WeKan then exports
`MONGO_OPLOG_URL=mongodb://<host>/local?replicaSet=rs0` and
`METEOR_REACTIVITY_ORDER=oplog,polling` (OpLog preferred, polling fallback).

---

## Features & fixes added AFTER xet7 forked FerretDB

Fork point: **upstream FerretDB v1.24.2** (2025-05-27). Every CHANGELOG section
from **v1.25.0** through the top **"Upcoming"** section is fork work by xet7 for
WeKan (entries reference `wekan/wekan#NNNN`); the module path stays
`github.com/FerretDB/FerretDB` and `wire` is pinned at v0.0.8 to match the
v1.24.2 BSON API.

**OpLog / replica set (so Meteor tails changes instead of polling)** — #6480, #6481
- `ensureOplog`: auto-create the capped `local.oplog.rs` (128 MiB) at startup and
  on `replSetInitiate` when `FERRETDB_REPL_SET_NAME` is set; makes "run with an
  OpLog" the default.
- `hello`/`isMaster` advertise the full single-node-primary identity (`me`,
  `primary`, `secondary:false`, `setVersion`) so the driver's SDAM accepts the
  server as PRIMARY.
- New `replSetGetStatus` and `replSetGetConfig` commands (valid single-member
  status/config); `replSetInitiate` compatibility no-op (also runs `ensureOplog`).

**Self-throttle command + autonomous CPU self-regulation (host-CPU governor)**
- New custom `throttle` command: a client that shares the host can ask FerretDB how
  busy it is (`commandsProcessed`, plus an `operationsSummary` of the busiest
  commands) and to slow down when the host CPU is high — for a self-expiring window it
  pauses `slowDownMs` before each command. Applied in the command dispatch path,
  skipping the throttle command and health/handshake commands.
- **FerretDB also self-regulates on its own** (`internal/handler/selfregulate.go`): a
  background loop samples the host CPU from `/proc/stat` and, when it is too high,
  adds its own increasing delay before each command until CPU drops below a target,
  then backs off — so FerretDB never monopolizes the host even if the client is too
  starved to ask. The per-command delay applied is `max(client slowDownMs, self-
  regulated delay)`. Tunable via `FERRETDB_CPU_*` env vars; a no-op where `/proc/stat`
  is unreadable. Not a MongoDB command; general (any MongoDB-wire client can use it).
  See `internal/handler/throttle.go`.

**SQLite performance / stability** — #6467, #6469, #6480
- Raise `busy_timeout` 10 s → 30 s (fixes `SQLITE_BUSY` on Sign In).
- Connection pragmas as defaults: `synchronous(normal)`, `cache_size(-65536)`,
  `mmap_size(256 MiB)`, `temp_store(memory)`.
- Stop capping `MaxOpenConns` (parked Meteor cursors each pin a connection);
  cap the per-DB pool at 2×GOMAXPROCS (min 4, max 16) instead of 100/100 to stop
  modernc-SQLite/GC thrashing; keep `MaxIdleConns` warm.
- `InsertAll` no longer takes the registry global write lock when the collection
  already exists.

**SQLite filter pushdown** — #6467, #6468
- Push top-level string/ObjectID equality (not just bare `{_id:X}`), `$in`, literal
  `$regex`→`LIKE` (superset-safe, ASCII-only gating), and numeric/date range
  `$gt`/`$gte`/`$lt`/`$lte` down into SQL `WHERE` (WeKan search + "Filter by date").

**Slow-query logging** — #6480
- `internal/util/fsql` emits a `slow query: <statement>` WARN with elapsed time +
  threshold; tunable via `FERRETDB_SLOW_QUERY_THRESHOLD` (`0` disables).

**Crash / migration robustness**
- `collectionCreate` ADOPTS an orphaned physical table (`CREATE ... IF NOT
  EXISTS`) instead of crashing/dropping data (fixes a systemd crash-loop) — #6476.
- Accept documents with literal dotted field names (`{"foo.bar":"baz"}`) like
  MongoDB 3.6+ so migration no longer silently drops such docs — #6473.

**Query operators**
- `$elemMatch` document/field form (fixed WeKan board-access returning no boards).
- `$where` (embedded pure-Go goja JS engine); `$text` (partial self-contained
  semantics: term/OR/phrase/negation, no stemming, no text index).

**Projection operators** — found by the conformance harness, which had two of its
100 cases that no backend could answer
- `$slice` (`n`, `-n`, `[skip, n]`) and `$elemMatch` (the first matching element,
  and the field absent when none match). Neither was a backend gap: the find
  handler refused EVERY document-valued projection before a backend was reached,
  which is why all four agreed about a limitation none of them had. Implemented
  once, above the backends, so all four gained them together.
- `$meta`, with `recordId` (the storage identity every backend already carries on
  a returned document) and `textScore` (counted from this fork's own `$text`
  matching, so the order agrees with MongoDB's and the values do not; refused, as
  MongoDB refuses it, when the query carries no `$text`). `indexKey`, `sortKey`
  and the three Atlas Search keywords say which they are and why, rather than
  failing as a typo would.
- `$slice` and `$meta` are neither an inclusion nor an exclusion, so on their own
  they return the whole document with the array limited or the value beside it;
  `$elemMatch` is an inclusion. An operator that is still not implemented keeps
  its old error rather than being silently ignored, and the aggregation
  `$project` stage is untouched — it has its own projection with its own
  operators.

**Aggregation build-out** (v1.25.0)
- Stages: `$setWindowFields` (rank/position + window accumulators), `$lookup`
  (equality join), `$replaceRoot`/`$replaceWith`, `$sortByCount`, `$sample`,
  `$facet`, `$unionWith`, `$bucket`, `$bucketAuto`.
- Expression operators across comparison/boolean/conditional, arithmetic,
  trig/log, string, array, type-conversion, date, `$bsonSize`, and `$function`
  (server-side JS).

**`$group` accumulators** — `$avg`, `$min`, `$max`, `$first`, `$last`, `$push`,
`$addToSet`, `$stdDevPop`, `$stdDevSamp`. Only `$sum` and `$count` existed; every
other accumulator answered `"$avg" is not implemented yet` on EVERY backend. Found
by WeKan's conformance run — one query catalogue against every v1 backend — not by
reading the code, which is why it had survived. MongoDB's own edge semantics are
kept: `$avg` of nothing numeric is Null rather than zero, `$min`/`$max` skip
documents where the field is absent instead of treating them as smallest, `$push`
skips them too, `$addToSet` compares with the query language's equality so 1 and
1.0 are one value, and `$stdDevSamp` of a single sample is Null because that is
undefined.

**SQL injection and a statement guard** — an index key is a field path the client
chooses, and the `mysql` backend spliced it into `ADD COLUMN … GENERATED ALWAYS AS
…` and `CREATE INDEX` unescaped, so `createIndex` could write the client's own DDL.
It goes through `metadata.SafeColumnName` now (replace-and-hash, so it can only be
a name) and the JSON path is a quoted literal — which also fixed dotted index keys,
which had been failing outright. `internal/util/sqlguard` then reads every finished
statement in `fsql`, the one place all backends pass through, and refuses anything
carrying a statement separator, a comment introducer, an unclosed quote or
unbalanced parentheses outside a literal; a refusal is logged with a `SECURITY:`
prefix, which WeKan surfaces in Admin Panel / Problems. `sqlguard.SafeComment`
neutralises the client's `$comment`, the one piece of text written into SQL rather
than bound.

**mysql backend, made able to store anything at all** — it quoted identifiers with
double quotes (correct in the postgresql backend it was modelled on, and a string
literal to MySQL), so every INSERT/SELECT/UPDATE/DELETE was rejected with
`Error 1064`; and it built a `mysql.Config` literal, whose zero value refuses the
native password handshake, so MariaDB could not connect at all.

**Update operators** — `$push` modifiers `$slice`/`$sort`/`$position`; `$pullAll`
tests.

**Indexes** (v1.25.0, SQLite backend) — TTL (`expireAfterSeconds` + background
reaper); text index option storage (`weights`/`default_language`/… round-tripped,
no real inverted index); accept/store/round-trip `hidden`, `collation`,
`partialFilterExpression`, `2dsphere` (reported, not enforced).

**Sessions / transactions** (v1.25.0) — the session/transaction command family as
compatibility commands + a real server-side session registry (30-min timeout)
ported from v2. No real multi-document transactions (every SQLite write
auto-commits).

**Telemetry / logging lockdown** (v1.26.0) — `--telemetry` defaults to `disable`,
reporter loop never started (no phone-home); default log level lowered to `error`.

**Build / release / packaging** — Go toolchain pinned & patched (stdlib CVEs);
modernc SQLite bumped (embedded SQLite 3.46.0 → 3.53.2); interactive `build.sh`
menu (build/run/test/vet/docker/release); `release-all.yml` + split `docker.yml`
multi-arch publishing (Docker Hub/Quay/GHCR); per-arch `ferretdb-<arch>` binary
assets; **twenty-four** cross-compiled targets without QEMU — ten Linux (`amd64`,
`arm64`, `armhf` GOARM=7, `armv6` GOARM=6 for Raspberry Pi 1 and Zero, `armel`
GOARM=5, `i386`, `ppc64le`, `s390x`, `riscv64`, `loong64`), three Windows
(`win64`, `win-arm64`, `win32`), two macOS, six FreeBSD (`amd64`, `i386`,
three ARM generations and `arm64`), NetBSD amd64, OpenBSD amd64/arm64 and
Android arm64 — of
which the ten Linux ones also become platforms of the `FROM scratch` multi-arch image; a
`docker-compose.yml` running WeKan on FerretDB SQLite.

---

## Features & fixes already present BEFORE the fork

These upstream **FerretDB v1.24.2** capabilities WeKan relies on shipped before
the fork (see the [compatibility matrix](#compatibility-matrix) for per-feature
detail):

- **MongoDB wire-protocol compatibility layer in Go** — reports MongoDB ~5.0
  (FCV 7.0); `hello`/`isMaster`, `saslStart`/`saslContinue` auth, Stable API.
- **Pluggable storage backends** — see the [database version test matrix](docs/understanding-ferretdb.md#database-version-test-matrix)
  for the backends and versions that passed live WeKan checks in this fork.
- **Core CRUD + cursors** — `find`/`insert`/`update`/`delete`,
  `findAndModify`/`findOneAndUpdate` (`$inc`, `upsert`, `returnDocument`),
  `count`, `distinct`, `getMore`, `killCursors`, `rawCollection()`.
- **Update operators** — `$set`/`$unset`/`$inc`/`$push`/`$pull`/`$addToSet`/
  `$rename`/`$pop`/`$mul`/`$min`/`$max`/`$currentDate`/`$bit`/`$each`/
  `$setOnInsert`/`$pullAll`.
- **Query filter operators** — the full comparison/element/array/logical set incl.
  `$regex` with `$options:'i'` and `$not:{$regex}` (WeKan's entire search),
  `$expr`, all four `$bits*`.
- **Base aggregation pipeline** — `$match`/`$group`/`$project`/`$sort`/`$limit`/
  `$skip`/`$unwind`/`$addFields`/`$set`/`$unset`/`$count`/`$collStats`.
- **Indexes** — single/compound/unique (incl. compound-unique); `sparse` accepted.
- **Capped collections + tailable/`awaitData` cursors** on SQLite — the mechanism
  the fork's default-OpLog feature builds on.
- **Base OpLog tailing collection** — the `backends/decorators/oplog` layer wrote
  correctly-shaped `local.oplog.rs` entries pre-fork, but it was opt-in/manual and
  the replica-set handshake was incomplete (the fork completed & automated it).
- **Admin/diagnostic commands** — `serverStatus`, `buildInfo`, `ping`, `collStats`,
  `dbStats`, `listCollections`/`listDatabases`/`listIndexes`, `create`, `drop`,
  `compact`, `getParameter`.
- **Observability infra** — OpenTelemetry tracing, K8s liveness/readiness probes,
  `slog` logging.

---

## Legend

**WeKan** — does WeKan depend on this feature?
`✅` uses it · `⚙️` admin/metrics only (off the hot path) · `—` not used by WeKan.

**v1 (main-v1)** / **v2 (main)** — implementation status:

- `✅` full — implemented and verifiable in that branch's own source/tests.
- `⚠️` partial / compatibility-only — see the note in the cell.
- `❌` not implemented — confirmed absent from that branch.
- `✅ᴰ` (**v2 only**) — **delegated to DocumentDB.** v2 forwards the query/pipeline to
  the PostgreSQL DocumentDB extension untouched (`internal/handler/msg_aggregate.go`
  parses no stages), so the feature is **not present in FerretDB/main's own code** and
  its real status is determined by DocumentDB, not verifiable from this repo. Treated
  as "generally works via DocumentDB" but not source-confirmed here.
- `—` n/a.

Notes in the **v1** column name the covering integration test (in `integration/`)
where one exists. Unless stated otherwise, **v1 feature rows are exercised on the
SQLite backend** in this stack; the Go compatibility layer is backend-independent, and
**both SQLite and vanilla PostgreSQL are confirmed working with WeKan** (see
[wekan/wekan#6509](https://github.com/wekan/wekan/issues/6509)) — SQLite is what CI runs
here and PostgreSQL was verified by running WeKan against it. The [live query and index checks](docs/understanding-ferretdb.md#database-version-test-matrix)
cover more backends. Source paths in `v1` cells are relative to this repo; WeKan sources link to
`github.com/wekan/wekan`.

---

## Backend parity for Meteor (PostgreSQL / MySQL / MariaDB / SAP HANA)

Everything above is validated against the **SQLite** backend, which carries all the
WeKan/Meteor-specific fork work. This section tracks bringing the fork's other v1
backends — **PostgreSQL**, **MySQL** (and **MariaDB**, which speaks the MySQL wire
protocol and runs through the `mysql` backend), and **SAP HANA** — to the same level
of Meteor support.

**Headline: the reactivity machinery is already backend-agnostic.** The OpLog,
capped-collection, replica-set/`hello` handshake and tailable+`awaitData` cursor code
lives in `internal/handler/` and `internal/backends/decorators/oplog/`, wraps whatever
backend is configured, and every backend implements the primitives it needs (capped
tables with a `RecordID` column, `$natural`/RecordID ordering, `Stats`, `Compact`). So
Meteor can **tail `local.oplog.rs` on PostgreSQL/MySQL/HANA today** once the backend is
running with a replica-set name — the same registration path forwards `ReplSetName` for
every backend (`internal/handler/registry/*.go`). The genuine gaps are **query
pushdown breadth**, **indexes**, and the **launcher/operations**, not reactivity
correctness. (This is unlike upstream **FerretDB v2**, which has no OpLog at all.)

### Parity status

| Item | sqlite | postgresql | mysql / MariaDB | hana |
| --- | --- | --- | --- | --- |
| Scalar/`$eq`/`$ne`/`$regex`(literal) pushdown | ✅ | ✅ (native `@>`) | ✅ | ✅ (best-effort) |
| **Numeric/date/Timestamp range** `$gt/$gte/$lt/$lte` | ✅ | ✅ **(added)** | ✅ **(added)** | ✅ **(added, best-effort)** |
| **`$in`** (incl. an `[id, null]` element) | ✅ | ✅ **(added)** | ✅ **(added)** | ✅ **(added, best-effort)** |
| Dotted-path equality/`$in` uses the nested index | ✅ | native (JSONB path) | ⬜ TODO | ⬜ TODO |
| OpLog `ts` index for the tail | ✅ | ✅ **(added)** ⚠️ | ✅ **(added, incl. MariaDB)** ⚠️ | ✅ **(added, best-effort)** ⚠️ |
| Declared Mongo index → usable engine index for the hot query | ✅ (expr index) | ⚠️ verify (`@>` needs GIN; equality vs `=`) | ⚠️ verify | ⚠️ verify |
| `$group` accumulators (`$avg`/`$min`/`$max`/`$first`/`$last`/`$push`/`$addToSet`/`$stdDev*`) | ✅ **(added)** | ✅ **(added)** | ✅ **(added)** | ✅ **(added)** |
| Identifiers quoted; client data never spliced into SQL | ✅ | ✅ | ✅ **(fixed)** | ✅ |
| Every statement checked before execution (`sqlguard`) | ✅ **(added)** | ✅ **(added)** | ✅ **(added)** | n/a (no SQL builder) |
| Corruption/bloat auto-repair on open | ✅ | n/a (PG WAL/autovacuum) | n/a | n/a |
| Runs in the WeKan snap | ✅ (`--handler=sqlite`) | ⬜ launcher (external DB) | ⬜ launcher (external DB) | ⬜ launcher (external DB) |

✅ done · **(added)** = added by this fork work · ⚠️ = implemented but needs live-engine
`EXPLAIN` verification · ⬜ = not yet.

### What is done

The range (`$gt/$gte/$lt/$lte`) and `$in` filter pushdown has been added to the
`postgresql`, `mysql` and `hana` backends, matching `sqlite`. Each is a **superset**
(the in-Go filter re-applies the exact, type-bracketed comparison) and type-guarded so a
non-number value cannot crash a strict numeric cast:

- postgresql — `jsonb_typeof(_jsonb->'f') = 'number' AND (_jsonb->>'f')::numeric <op> $n`;
  `$in` as `_jsonb->'f' @> $` arms + `(x IS NULL OR x = 'null'::jsonb)`.
- mysql — `JSON_TYPE(...) IN ('INTEGER','DOUBLE','DECIMAL') AND ...`; `$in` as
  `JSON_CONTAINS(...)` arms + a null-or-missing arm.
- hana — numeric comparison via `makeFilter` (best-effort DocStore); `$in` as `=` arms
  + an `IS NULL` arm.

Covered by each backend's `internal/backends/<engine>/query_test.go`
(`RangeTimestampGt` / `RangeNumberLte` / `RangeStringBoundNotPushed` / `InPushed` /
`InWithNullPushed`).

The **OpLog `ts` index** on `local.oplog.rs` is now created (best-effort, non-fatal)
when the capped collection is created, in every backend's `metadata/registry.go`
`collectionCreate` (hana in `database.go` `CreateCollection`): postgresql a btree
expression index `(((_jsonb->>'ts')::numeric))`; mysql a functional index
`((CAST(_ferretdb_sjson->>'$.ts' AS DECIMAL(65,10))))` with a **MariaDB fallback** to a
`STORED` generated column on that CAST plus a plain index on the column (MariaDB has no
functional key parts); hana a DocStore index on `ts`. A failed `CREATE INDEX` is logged
with the exact SQL and error and the tail falls back to a sequential scan.

### What is next

1. **Confirm the OpLog `ts` index (and a declared Mongo index) is actually USED** —
   `EXPLAIN (ANALYZE)` on each live engine. The index now EXISTS on every backend, but
   the optimizer uses it only when `query.go`'s range pushdown expression MATCHES the
   indexed expression: today the mysql pushdown compares `col->'$.ts'` (raw JSON) while
   the index is on `CAST(col->>'$.ts' AS DECIMAL)`, so the pushdown likely needs to emit
   the same CAST for the index to bind; on PostgreSQL a declared-index `@>` containment
   needs a GIN index, or the equality must switch to `=` against the existing expression
   index. This alignment is the remaining step and cannot be settled without a live
   `EXPLAIN`.
2. **Launcher** — gate `snap-src/bin/ferretdb-control` to run `--handler=postgresql`
   (or `mysql`) against an **external** database via `FERRETDB_POSTGRESQL_URL` /
   `FERRETDB_MYSQL_URL`, with the SQLite-file steps (rotating backup, reset-oplog,
   corruption pre-open restore) scoped to `sqlite` and PG/MySQL equivalents
   (`pg_dump` / `mysqldump`) where wanted.

### MariaDB vs the `mysql` backend — assessment

MariaDB speaks the MySQL wire protocol, so the `mysql` backend runs against it through
the same `go-sql-driver/mysql` driver, and the backend does **not** gate or reject on
vendor/version (`openDB` only records `SELECT version()`). Reviewing every
MariaDB-sensitive statement the backend emits:

- **Works on MariaDB (10.2+):** the document column `CREATE TABLE (col json)` (MariaDB
  aliases `JSON`→`LONGTEXT` + a `JSON_VALID` check); the JSON accessors `->`, `->>'$.p'`,
  `JSON_CONTAINS`, `JSON_TYPE`; the regular-index workaround `VARCHAR(255) GENERATED
  ALWAYS AS ((expr)) STORED` + index (MariaDB supports `STORED` generated columns and
  indexing them); `EXPLAIN FORMAT=JSON` — the parser (`unmarshalExplain`) is a generic
  JSON→Document conversion with no MySQL-specific keys, so MariaDB's different plan JSON
  is tolerated, not rejected; and the `information_schema` catalog queries.
- **Was the one concrete break, now fixed:** the OpLog `ts` index used a MySQL-8.0.13
  *functional key part* `CREATE INDEX ... ((CAST(...)))`, which **MariaDB does not
  support** — it parsed-errored, so on MariaDB the tail lost its index acceleration
  (best-effort, so collection creation still succeeded). The mysql backend now falls back
  to the generated-`STORED`-column + column-index form, which MariaDB accepts, so the
  index EXISTS on both engines.
- **Correctness is preserved regardless:** every pushdown is a superset with an exact
  in-Go re-filter, so even where an engine difference makes a predicate less selective (or
  the index is not chosen), results stay correct — MariaDB never returns wrong data, only
  potentially a slower scan.
- **Left to verify on a live MariaDB (`EXPLAIN`):** whether the generated-column ts index
  is actually chosen for the `{ts:{$gt}}` tail (same pushdown-alignment question as MySQL,
  item 1 above); and whether MariaDB's `JSON_TYPE` returns the same `INTEGER`/`DOUBLE`/
  `DECIMAL` tokens the range guard tests for (a mismatch only reduces selectivity, never
  correctness).

Conclusion: the `mysql` backend is safe to point at MariaDB today (no hard block,
correctness intact); the remaining work is the same live-`EXPLAIN` index-usage
verification as MySQL, not vendor-specific query rewrites.

### Verification boundary

The SQLite backend is fully verified in-repo (its tests run against a real SQLite,
including `EXPLAIN QUERY PLAN` index-usage assertions). The PostgreSQL, MySQL, MariaDB
and HANA changes above are **compile- and unit-tested (WHERE-string generation) only**;
their correctness against the real engine's JSON semantics and their index usage must be
confirmed with the FerretDB **integration test suite against a live engine** before
release. HANA is explicitly best-effort.

Since 2026-07 there is one more source of evidence, from the other side: WeKan runs a
**conformance harness** — one catalogue of 100 cases covering every query, update and
aggregation operator this fork implements — against every backend that has a Docker
image for the machine it runs on, and compares the answers
([`./build.sh` → Tests → All databases](https://github.com/wekan/wekan/blob/main/docs/Databases/FerretDB/1/Conformance.md)).
On a live SQLite, PostgreSQL, MySQL and MariaDB, **98 of 100 answered identically**;
the two that did not were the `$slice` and `$elemMatch` projections, which none of
them implemented — and which is exactly the point, because it was never a backend
question: the find handler refused every document-valued projection before a
backend was reached, so all four agreed about a limitation none of them had. Both
are implemented now, in that same shared place, together with `$meta`, so the next
run should read 100.
That is not the integration suite and does not replace it — it does not look at
`EXPLAIN` at all — but it is a real client against a real engine, and it is what found
the missing `$group` accumulators and both MySQL/MariaDB blockers.

---

## Compatibility matrix

| Capability | WeKan | v1 (`main-v1`) | v2 (`main`) |
|---|:--:|---|---|
| **— Storage backends / databases —** | | | |
| SQLite (embedded, single file) | ✅ (this stack) | ✅ **complete, confirmed working with WeKan and the CI target**: full CRUD, single/compound/unique + capped collections, and the **only** backend that persists & round-trips this fork's new index options (text `weights`/`default_language`, `hidden`, `collation`, `partialFilterExpression`, `2dsphere`) via `sqlite/metadata` + `sqlite/collection.go`. All `integration/` tests run here | ❌ no `internal/backends` |
| PostgreSQL (vanilla, no extension) | ✅ (works) | ✅ complete & mature (`internal/backends/postgresql`: full CRUD, indexes, capped) and **confirmed working with WeKan** ([wekan/wekan#6509](https://github.com/wekan/wekan/issues/6509)); CI here still runs SQLite, and this fork's new index options (text `weights`/`default_language`, `hidden`, `collation`, `partialFilterExpression`, `2dsphere`) are round-tripped only by the SQLite backend | ❌ requires the DocumentDB extension |
| PostgreSQL + DocumentDB extension | — | ❌ | ✅ the only engine (`internal/documentdb/`) |
| MySQL / MariaDB | — | ⚠️ experimental (`internal/backends/mysql`): implements the full `Collection` interface (CRUD/indexes/stats/compact). It could not store anything at all until it quoted identifiers as MySQL does and kept the driver's defaults (2026-07); **MariaDB runs on this same backend**, with a generated-column fallback for the OpLog `ts` index it cannot build as a functional key part. New index options not threaded. See [live query and index checks](docs/understanding-ferretdb.md#database-version-test-matrix) for passing versions | ❌ |
| SAP HANA | — | ⚠️ experimental (`internal/backends/hana`): CRUD as string-built SQL keyed on `_id`, `Compact` is a no-op, column-mode collections "not supported yet", no `metadata`/`insert.go`; new index options not threaded. The handler is behind the `ferretdb_hana` build tag — the released binaries carry it since 2026-07, a binary built elsewhere without the tag answers `--handler=hana` with "unknown handler" | ❌ |
| Embeddable / no external DB server | ✅ | ✅ (SQLite in-process) | ❌ (needs PostgreSQL) |
| MongoDB wire target | — | ~5.0 (reports FCV 7.0) | 5.0+ |
| **— CRUD & cursors —** | | | |
| `find` / `insert` / `update` / `delete` | ✅ | ✅ `msg_find.go` / `msg_insert.go` / `msg_update.go` / `msg_delete.go` | ✅ (compatibility.md) |
| `findAndModify`, `findOneAndUpdate` (`$inc` counters, `upsert`, `returnDocument`) | ✅ [`models/counters.js`](https://github.com/wekan/wekan/blob/main/models/counters.js) | ✅ `msg_findandmodify.go` — **verified** | ✅ |
| `updateOne` `$setOnInsert` + `upsert` (race-safe card numbering) | ✅ [`models/boards.js`](https://github.com/wekan/wekan/blob/main/models/boards.js) | ✅ | ✅ |
| `count`, `distinct`, `getMore`, `killCursors` | ✅ | ✅ | ✅ |
| `rawCollection()` (node-mongodb driver) | ✅ | ✅ | ✅ |
| `bulkWrite` | — | ⚠️ (per-op via driver) | ❌ not implemented yet |
| **— Update operators —** | | | |
| `$set` `$unset` `$inc` `$push` `$pull` `$addToSet` `$rename` `$pop` `$mul` `$min` `$max` `$currentDate` `$bit` | ✅ (`$set`/`$unset`/`$push`/`$pull`/`$addToSet`/`$inc`/`$rename`) | ✅ all present (`common/update.go`) | ✅ᴰ |
| `$each` + `$slice` / `$sort` / `$position` push-modifiers | ✅ | ✅ `update_array_operators.go` · `update_push_modifiers_test.go` | ✅ᴰ |
| `$setOnInsert` | ✅ | ✅ | ✅ᴰ |
| `$pullAll` | ✅ [`server/models/integrations.js`](https://github.com/wekan/wekan/blob/main/server/models/integrations.js) | ✅ `update_pullall_test.go` | ✅ᴰ |
| **— Query filter operators —** | | | |
| `$eq` `$ne` `$gt` `$gte` `$lt` `$lte` `$in` `$nin` `$exists` `$type` `$size` `$all` `$elemMatch` `$mod` `$bits*` | ✅ (`$in`/`$gte`/`$ne`/`$exists`/`$size`) | ✅ `filter.go` (all four `$bits*`) | ✅ᴰ |
| `$regex` incl. `$options:'i'`, `$not:{$regex}` (**WeKan's entire search**) | ✅ [`client/lib/filter.js`](https://github.com/wekan/wekan/blob/main/client/lib/filter.js) | ✅ `filterFieldRegex` | ✅ᴰ |
| `$and` `$or` `$nor` `$not` | ✅ (`$or`/`$not`) | ✅ | ✅ᴰ |
| `$expr` | — | ✅ `filterExprOperator` | ✅ᴰ |
| `$where` (server-side JavaScript) | — | ✅ via embedded goja engine; `this` bound to doc, expression or function form (`filterWhereOperator`) · `query_where_test.go` | ❌ no JS engine in DocumentDB; zero refs in v2 |
| `$text` | — | ⚠️ partial (`filterTextOperator`): matches `$search` terms against the doc's string fields (recurses into sub-docs/arrays); multi-term OR, case-insensitive whole-word, `$caseSensitive`, quoted phrases, leading `-` negation. No stemming and it does not consult the text index; `$meta:"textScore"` IS produced now, counted from this same matching · `query_text_test.go` | ✅ᴰ (full-text-search guides) |
| geospatial (`$near` / `$geoWithin` / `2dsphere` query) | — | ❌ | ✅ᴰ (DocumentDB; not sourced in FerretDB/main) |
| **— Projection operators (`find`) —** | | | |
| Nested inclusion and exclusion syntax | — | ✅ | |
| Computed fields at top-level and dotted paths using supported aggregation expressions | — | ✅ | |
| fields, dot notation, `_id` inclusion/exclusion | ✅ | ✅ `common/projection.go` | ✅ᴰ |
| `$` (positional) | — | ✅ `includeProjection` / `getPositionalProjection` | ✅ᴰ |
| `$slice` (`n`, `-n`, `[skip, n]`) | — | ✅ `projection_operators.go` — neither an inclusion nor an exclusion, so on its own it returns the whole document with that array limited · `projection_operators_test.go` | ✅ᴰ |
| `$elemMatch` | — | ✅ the FIRST matching element, and the field absent when none match; an inclusion, so it cannot be mixed with an exclusion · `projection_operators_test.go` | ✅ᴰ |
| `$meta: "recordId"` | — | ✅ the storage-level identity every backend carries on a returned document | ✅ᴰ |
| `$meta: "textScore"` | — | ⚠️ counted from this fork's own `$text` matching (term/phrase occurrences), so the ORDER agrees with MongoDB's but the VALUES do not; refused, as MongoDB refuses it, when the query has no `$text` | ✅ᴰ |
| `$meta: "indexKey"` / `"sortKey"` | — | ❌ the index a query used and its sort keys are not available to the projection | ⚠️ |
| `$meta: "searchScore"` / `"searchHighlights"` / `"vectorSearchScore"` | — | ❌ Atlas Search and Atlas Vector Search | ❌ |
| **— Aggregation stages —** | | | |
| `$match` `$group` `$project` `$sort` `$limit` `$skip` `$unwind` `$addFields` `$set` `$unset` `$count` `$collStats` | ⚙️ [`models/server/metrics.js`](https://github.com/wekan/wekan/blob/main/models/server/metrics.js) | ✅ `stages/…` (map + `init()`-injected) | ✅ᴰ |
| `$lookup` | ⚙️ (Prometheus "top boards") | ⚠️ basic equality-join only; `pipeline`/`let` sub-form `ErrNotImplemented` · `aggregate_lookup_test.go` | ✅ᴰ (form coverage DocumentDB-determined) |
| `$replaceRoot` `$replaceWith` `$sortByCount` `$sample` `$facet` `$unionWith` | — | ✅ (`$facet`/`$bucket`/`$unionWith` `init()`-injected) · `aggregate_stages_extra_test.go`, `aggregate_facet_test.go`, `aggregate_unionwith_test.go` | ✅ᴰ |
| `$bucket` `$bucketAuto` | — | ⚠️ (`$bucketAuto` `granularity` `ErrNotImplemented`) · `aggregate_bucket_test.go` | ✅ᴰ |
| `$setWindowFields` | — | ⚠️ stage + window ops (see window rows) · `aggregate_setwindowfields_test.go` | ✅ᴰ |
| `$group` **accumulators** `$sum` `$count` `$avg` `$min` `$max` `$first` `$last` `$push` `$addToSet` `$stdDevPop` `$stdDevSamp` | ⚙️ (board/card statistics) | ✅ — `$sum`/`$count` from upstream, the rest **added by this fork** (`operators/accumulators/`); `$mergeObjects`, `$top`, `$bottom`, and the corresponding `N` accumulators are also available. The custom `$accumulator` remains unimplemented | ✅ᴰ |
| `$graphLookup` `$merge` `$out` `$geoNear` | — | ❌ `ErrNotImplemented` (in `unsupportedStages`) | ✅ᴰ |
| `$changeStream` (stage) | — | ❌ `ErrNotImplemented` | ❌ only in `internal/mongoerrors`; no handler |
| **— Aggregation expression operators —** | | | |
| WeKan-used: `$map` `$objectToArray` `$ifNull` `$anyElementTrue` `$eq` `$ne` `$or` | ⚙️ [`server/models/attachmentStorageSettings.js`](https://github.com/wekan/wekan/blob/main/server/models/attachmentStorageSettings.js) | ✅ `aggregate_expr_operators_test.go` | ✅ᴰ |
| Comparison/boolean/conditional: `$cmp` `$gt…$lte` `$and` `$not` `$cond` `$switch` `$allElementsTrue` | — | ✅ `aggregate_expr_bool_test.go` | ✅ᴰ |
| Arithmetic: `$add` `$subtract` `$multiply` `$divide` `$mod` `$abs` `$ceil` `$floor` `$trunc` `$round` `$pow` `$sqrt` `$exp` `$ln` `$log` `$max` `$min` `$avg` | — | ✅ `aggregate_expr_arithmetic_test.go` | ✅ᴰ |
| String: `$concat` `$toUpper` `$toLower` `$strLen*` `$substr*` `$split` `$trim*` `$indexOf*` `$replaceOne` `$replaceAll` `$regexMatch` | — | ✅ `aggregate_expr_string_test.go` | ✅ᴰ |
| Array: `$size` `$arrayElemAt` `$concatArrays` `$isArray` `$in` `$reverseArray` `$slice` `$range` `$indexOfArray` `$arrayToObject` `$filter` `$reduce` `$sortArray` `$set*` `$zip` | — | ✅ `aggregate_expr_array_test.go` | ✅ᴰ |
| Type-conversion: `$toString` `$toInt` `$toLong` `$toDouble` `$toBool` `$toObjectId` `$toDate` `$convert` `$isNumber` `$literal` `$let` `$getField` `$setField` `$unsetField` `$binarySize` `$rand` | — | ✅ `aggregate_expr_convert_test.go` | ✅ᴰ |
| Date: `$year`…`$millisecond` `$isoWeek*` `$dateToString` `$dateFromString` `$dateTo/FromParts` `$dateAdd` `$dateSubtract` `$dateDiff` `$dateTrunc` | — | ✅ `aggregate_expr_date_test.go` | ✅ᴰ |
| Trig / hyperbolic / angle / `$log10`: `$sin` `$cos` `$tan` `$asin` `$acos` `$atan` `$atan2` `$sinh` `$cosh` `$tanh` `$asinh` `$acosh` `$atanh` `$degreesToRadians` `$radiansToDegrees` `$log10` | — | ✅ (return `double`) · `aggregate_expr_trig_test.go` | ✅ᴰ |
| `$bsonSize` | — | ✅ (BSON byte size as `int32`; `null`→`null`; type error otherwise) · `aggregate_expr_bsonsize_test.go` | ✅ᴰ |
| `$function` (server-side JavaScript, `{body,args,lang:"js"}`) | — | ✅ via embedded goja engine (`operators/function.go`) · `aggregate_expr_function_test.go` | ❌ no JS engine in DocumentDB; zero refs in v2 |
| `$toDecimal` | — | ❌ v1's `internal/types` has **no `Decimal128` type** | ✅ᴰ |
| `$meta` | — | ❌ needs per-query metadata plumbing v1 does not produce | ✅ᴰ |
| **— Window operators (inside `$setWindowFields`) —** | | | |
| `$rank` `$denseRank` `$documentNumber` `$shift` (require `sortBy`) | — | ✅ · `aggregate_setwindowfields_test.go` | ✅ᴰ |
| Window accumulators `$sum` `$avg` `$min` `$max` `$count` `$push` `$first` `$last` `$stdDevPop` `$stdDevSamp` (full-partition or `window:{documents:[l,u]}`) | — | ✅ · `aggregate_setwindowfields_test.go` | ✅ᴰ |
| `$derivative` `$integral` `$expMovingAvg` `$covariancePop` `$covarianceSamp` `$linearFill` `$locf` `$minN`/`$maxN`, `range` windows | — | ❌ deferred (return not-implemented) | ✅ᴰ |
| **— Indexes —** | | | |
| Single-field, compound, unique (incl. compound-unique) | ✅ [`server/lib/mongoStartup.js`](https://github.com/wekan/wekan/blob/main/server/lib/mongoStartup.js) | ✅ `msg_createindexes.go` | ✅ (`createIndexes` supported) |
| `sparse` | — | ⚠️ accepted, silently ignored (*"to make Meteor apps work"*) | ✅ᴰ |
| `expireAfterSeconds` (**TTL**) | — | ✅ createIndexes + listIndexes + background reaper (`handler.go runTTLCleanup`) | ✅ (`ttl-indexes` guide) |
| **text** (`"text"` key, `weights` / `default_language` / `language_override` / `textIndexVersion`) | — | ⚠️ **SQLite only**: accepted, stored & round-tripped via listIndexes; **no real inverted index** (see `$text`). On PostgreSQL/MySQL/HANA the option is accepted by the handler but not persisted/reported · `query_text_test.go` | ✅ᴰ (full-text-search guides) |
| `hidden` | — | ⚠️ **SQLite only**: accepted/stored/reported (not hidden from the planner); other backends accept but don't round-trip · `createindexes_options_test.go` | ✅ᴰ |
| `collation` | — | ⚠️ **SQLite only**: accepted/stored/reported (no locale-aware collation); other backends accept but don't round-trip · `createindexes_options_test.go` | ✅ᴰ |
| `partialFilterExpression` | — | ⚠️ **SQLite only**: accepted/stored/reported (index not restricted to matching docs); other backends accept but don't round-trip · `createindexes_options_test.go` | ✅ᴰ |
| `2dsphere` (`"2dsphere"` key + `2dsphereIndexVersion`) | — | ⚠️ **SQLite only**: accepted/stored/reported (no geospatial queries); other backends accept but don't round-trip · `createindexes_options_test.go` | ✅ᴰ |
| `storageEngine` `bits` `min` `max` `bucketSize` `wildcardProjection` | — | ❌ `ErrNotImplemented` | ✅ᴰ |
| **— Reactivity (Meteor pub/sub) —** | | | |
| `polling` (poll-and-diff) — primary supported path | ✅ [`start-wekan.sh`](https://github.com/wekan/wekan/blob/main/start-wekan.sh) | ✅ (~2000 ms latency; no oplog dependency) | ✅ |
| Capped collections + tailable / awaitData cursors | ⚙️ | ✅ SQLite backend (`msg_find.go`, `msg_getmore.go`) | ⚠️ᴰ (DocumentDB; not sourced here) |
| MongoDB oplog tailing (`local.oplog.rs` i/u/d) | ⚙️ (Admin Panel introspection only) | ⚠️ tailing-only via `backends/decorators/oplog/`; capped oplog created manually + `FERRETDB_REPL_SET_NAME` | ❌ no Mongo oplog (uses Postgres WAL) |
| Change streams (`$changeStream` / `watch`) | — | ❌ ([#1415](https://github.com/FerretDB/FerretDB/issues/1415)) → use `METEOR_REACTIVITY_ORDER=polling` | ❌ no `watch`/change-stream handler in v2 |
| Real replication / elected primary | — | ❌ (`replSetInitiate` is a no-op) | ⚠️ PostgreSQL WAL streaming replication — **not** a MongoDB replica set / oplog |
| **— Sessions / transactions —** | | | |
| `startSession` | — | ✅ tracked in a session registry adapted from v2: returns a session record with a generated UUID and registers it server-side (`msg_startsession.go`, `internal/handler/session`) · `sessions_transactions_test.go`, `session_registry_test.go` | ✅ logical session record only (`msg_startsession.go`) |
| `commitTransaction` / `abortTransaction` | — | ⚠️ compat no-op `{ok:1}`; **no** atomicity/isolation · `sessions_transactions_test.go` | ❌ "Not implemented yet" (compatibility.md; #1548/#1547) |
| `endSessions` `refreshSessions` `killSessions` `killAllSessions` `killAllSessionsByPattern` | — | ✅ tracked in a session registry adapted from v2: actually end / refresh / remove sessions from the registry, still returning `{ok:1}` (`msg_endsessions.go`, `internal/handler/session`) · `session_registry_test.go` | ✅ᴰ (session-mgmt commands) |
| Retryable-write / session fields (`lsid` `txnNumber` `autocommit` `startTransaction` `stmtId` `stmtIds`) | — | ⚠️ accepted & ignored on insert/update/delete/findAndModify · `sessions_transactions_test.go` | ⚠️ not evidenced in v2 |
| Real multi-document transactions (atomicity/isolation) | — | ❌ every write auto-commits (SQLite) | ❌ commit/abort unimplemented (#1548/#1547) |
| **— Admin / diagnostic —** | | | |
| `serverStatus` `buildInfo` `hello`/`ismaster` `ping` `collStats` `dbStats` | ✅ | ✅ | ✅ |
| `listCollections` `listDatabases` `listIndexes` `createIndexes` `dropIndexes` `create` `drop` `compact` | ✅ | ✅ | ✅ |
| `getParameter` | ✅ [`meteorMongoIntegration.js`](https://github.com/wekan/wekan/blob/main/models/lib/meteorMongoIntegration.js) | ✅ `msg_getparameter.go` (verified, `TestCommandsAdministrationGetParameter`) | ✅ |
| `replSetInitiate` | — | ✅ single-node RS; echoes config `_id` and runs `ensureOplog` to auto-create `local.oplog.rs` (`msg_replsetinitiate.go`) · `msg_replset_test.go` | ❌ not registered; TODO in `msg_hello.go` (#3936) |
| `replSetGetStatus` `replSetGetConfig` | ⚙️ (GridFS admin tooling; skippable with `fs`) | ✅ registered in `commands.go`; single-member status/config (`msg_replsetgetstatus.go`, `msg_replsetgetconfig.go`) · `msg_replset_test.go` | ❌ not registered |
| `throttle` (FerretDB v1 extension) | — | ✅ self-throttle for host-CPU pressure (`throttle.go`, `msg_throttle.go`) · `throttle_test.go` | ❌ not present |
| **— Not required by WeKan —** | | | |
| GridFS storage / commands | — (attachments on filesystem) | ⚠️ driver convention over `fs.files`/`fs.chunks` CRUD | ✅ (same driver convention) |
| `mapReduce` | — | ❌ not registered | ❌ not registered (no handler) |

**Backends note — what actually differs per v1 backend (SQLite / PostgreSQL / MySQL /
SAP HANA).** v1 splits into two layers, and only one of them is backend-specific:

- **Handler layer** (`internal/handler/…`, `internal/handler/common/…`) — *all* of the
  query filter operators, aggregation stages, aggregation expression operators, window
  operators, `$where`/`$function`/`$text`, the session/transaction/`replSetInitiate`
  compatibility commands, index-option **parsing/validation**, and the TTL reaper
  (`handler.go runTTLCleanup`, which deletes via the backend's `DeleteAll`). This layer
  runs in Go on documents *after* the backend returns them, so it is **backend-
  independent**: every non-storage matrix row above behaves identically on SQLite,
  PostgreSQL, MySQL and HANA. SQLite is what CI runs here and PostgreSQL is confirmed
  working with WeKan; the code path is shared across all four.
- **Storage layer** (`internal/backends/{sqlite,postgresql,mysql,hana}`) — raw CRUD,
  cursors, capped collections, and index **persistence**. This is where the backends
  differ:
  - **SQLite** — complete; the reference/tested target; the **only** backend wired to
    persist & round-trip this fork's new index options (text `weights`/`default_language`,
    `hidden`, `collation`, `partialFilterExpression`, `2dsphere`).
  - **PostgreSQL (vanilla)** — complete and mature, and **confirmed working with WeKan**
    ([wekan/wekan#6509](https://github.com/wekan/wekan/issues/6509)); not covered by CI
    here, and **not** wired for the new index-option round-tripping.
  - **MySQL** — beta/partial: full interface, usable CRUD, but not production-hardened
    and not wired for the new index options.
  - **SAP HANA** — experimental: string-built SQL keyed on `_id`, `Compact` no-op,
    column-mode collections unimplemented, no `metadata`/`insert.go`; not wired for the
    new index options.

  So the index-option rows marked "**SQLite only**" above are the main per-backend
  divergence introduced by this fork; the `createIndexes` call still *succeeds* on the
  other backends (a plain index is created), it just doesn't store/report the extra
  option. Everything else in the matrix is either backend-independent (handler layer)
  or basic CRUD that all four backends provide (SQLite/PostgreSQL fully, MySQL beta,
  HANA experimental).

**v2 delegation note (why so many `✅ᴰ`).** v2 is a thin proxy: `msg_aggregate.go`
forwards the pipeline to DocumentDB without parsing stages, and query operators are
likewise executed by the DocumentDB PostgreSQL extension. So for aggregation stages,
expression operators, most query operators and the richer index options, **the real
support lives in DocumentDB and cannot be sourced from FerretDB/main** — hence `✅ᴰ`
("delegated; generally works via DocumentDB, not verified here") rather than a plain
`✅`. What *is* code-confirmed as **missing in v2** is listed as `❌`: server-side
JavaScript (`$where`, `$function`), change streams, real multi-document transactions
(`commitTransaction`/`abortTransaction`), `replSetInitiate`, `replSetGetStatus` and
`mapReduce`.

---

## Validation notes

Both feature columns were checked against the branches' real code (2026-07):

- **v1 (`main-v1`)** — verified from the registration maps and handlers: the
  aggregation `Stages` map plus `init()`-injected `$facet`/`$bucket`/`$bucketAuto`/
  `$unionWith`; the `Operators` / `unsupportedOperators` maps; `filter.go`'s operator
  cases (incl. `$where`, `$text`); the update-operator set; `msg_createindexes.go`
  option handling; and `commands.go`. Notes: `replSetGetStatus` and
  `replSetGetConfig` **are** now implemented in v1 (`✅`, single-member) and
  registered in `commands.go`; `$where` is a genuine goja implementation (`✅`,
  matching `$function`).
- **v1 per-backend** — checked `internal/backends/{sqlite,postgresql,mysql,hana}`. All
  four implement the same `backends.Collection` interface, so the handler layer (every
  non-storage matrix row) works on any of them. The fork's new index options
  (`TextOptions`/`Hidden`/`Collation`/`PartialFilterExpression`/`Sphere2D` on
  `backends.IndexInfo`) are referenced **only** in `sqlite/` (2 files); PostgreSQL,
  MySQL and HANA have **0** references, so those options are SQLite-only for
  storage/round-trip. SQLite and PostgreSQL are complete backends; MySQL is beta; HANA
  is experimental (column-mode collections unsupported, `Compact` no-op, no
  `metadata`/`insert.go`).
- **v2 (`main`)** — verified that there is **no `internal/backends`** (only
  `internal/documentdb/`), that `msg_aggregate.go` forwards pipelines untouched, and
  from v2's own `website/docs/migration/compatibility.md`. Corrections applied vs. an
  earlier draft that over-credited v2: `$where`, `$function`, `$changeStream`, change
  streams, `replSetInitiate`, `replSetGetStatus` and `mapReduce` are **not implemented
  in v2** (`❌`); `commitTransaction`/`abortTransaction` are explicitly "Not
  implemented yet" so **real multi-document transactions are `❌`** (only `startSession`
  session-bookkeeping works); and v2's replication is **PostgreSQL WAL streaming, not a
  MongoDB replica set/oplog** (`⚠️`). Everything DocumentDB executes on v2's behalf is
  marked `✅ᴰ` because it is not verifiable from FerretDB/main's source.

---

## Bottom line

WeKan's **core functionality runs on FerretDB v1.24.2 SQLite** with
`METEOR_REACTIVITY_ORDER=polling` and filesystem attachments — no blocking gaps for
boards/cards/lists/CRUD/search. The admin-only aggregation gaps (Prometheus
`/metrics` "top boards" via `$lookup`; attachment-stats via `$map`/`$objectToArray`/
`$ifNull`/`$anyElementTrue`/`$eq`/`$ne`/`$or`) are closed and tested.

The one real gap for WeKan is **low-latency reactivity**: change streams are
unsupported in v1 ([#1415](https://github.com/FerretDB/FerretDB/issues/1415)); use
`METEOR_REACTIVITY_ORDER=polling`, or set up basic oplog tailing manually. A
configuration choice, not a blocker.

Beyond WeKan's needs, this branch also adds broad MongoDB compatibility (trigonometry,
`$bsonSize`, `$where`/`$function` server-side JS, `$setWindowFields`, text/`hidden`/
`collation`/`partialFilterExpression`/`2dsphere` index options, session/transaction
compat commands, `replSetInitiate`) — see the matrix for exact full/partial status.
Notably, several of these (server-side JS, session/transaction *commands*,
`replSetInitiate`) exist in **v1 but not in v2** — as compatibility shims — while v2
leads on everything DocumentDB implements natively.

A ready-to-run stack is provided in `docker-compose.yml` (+ `Dockerfile`):
`docker compose up --build` builds FerretDB v1 (SQLite) and runs WeKan against it.
For local development, `./build.sh` offers a menu (and non-interactive commands) to
install dependencies, build/run FerretDB on SQLite, and run the integration tests
sequentially or in parallel.

---

## FerretDB v1 vs v2 — why the matrix differs

The two FerretDB lines have fundamentally different architectures, which is why they
support different databases:

- **v1** (`main-v1`, module `github.com/FerretDB/FerretDB`) implements the
  MongoDB-compatibility layer **itself, in Go** (`internal/handler/…` parses and
  executes commands; `internal/handler/common/aggregations/…` implements operators and
  stages), on top of a **pluggable storage layer** (`internal/backends/{sqlite,
  postgresql, mysql, hana}`). Compatibility is *partial* but portable — any backend a
  Go driver can talk to. This branch has greatly expanded that Go layer.
- **v2** (`main`, module `github.com/FerretDB/FerretDB/v2`) is a **thin proxy** that
  translates the MongoDB wire protocol to SQL and delegates all compatibility to
  **PostgreSQL + the [DocumentDB extension](https://github.com/documentdb/documentdb)**
  (`internal/documentdb/…`). There is **no `internal/backends`** — PostgreSQL (with the
  extension) is the only engine. Aggregation/operator coverage is *far broader* because
  DocumentDB does the heavy lifting, but a number of MongoDB features are still not
  implemented in the v2 proxy itself (server-side JavaScript, multi-document
  transactions, change streams, replica-set admin commands, `mapReduce`).

**Takeaway:** v1 is the only line that runs on **SQLite / MySQL / SAP HANA / vanilla
PostgreSQL** and is embeddable; v2 has **broader aggregation/query compatibility** via
DocumentDB (text/geo, the full operator set), but **multi-document transactions and
change streams are not yet implemented** in either line, and only v1 carries the
server-side-JS and session/replica-set *compatibility shims*.

---

## Merging FerretDB v1 and v2

Goal: one FerretDB that keeps v2's completeness **and** v1's reach (SQLite,
vanilla PostgreSQL, MySQL, SAP HANA, embeddable). The obstacle is that v2's
compatibility lives inside a **PostgreSQL C extension (DocumentDB)** that cannot
run inside SQLite or the other backends, while v1's compatibility lives in **Go**
and is portable but incomplete. So a merge cannot simply "use DocumentDB
everywhere"; it must make the compatibility engine **pluggable**.

### Proposal: a pluggable compatibility "engine" behind a shared frontend

Adopt v2 as the base module and reintroduce v1's portability as a selectable
engine, sharing everything above the engine boundary.

1. **Shared wire frontend + conformance suite.** Factor the parts that are
   engine-independent — `clientconn`, wire parsing, command dispatch, error
   mapping (v1 `internal/handler/*`, v2 `internal/mongoerrors`) — into a common
   frontend used by every engine. Make the existing `integration/` compat test
   suite the **single conformance suite** every engine must run in CI; each
   engine's failing tests become its published gap list.

2. **`Engine` strategy interface.** Define one interface (roughly `RunCommand` /
   CRUD / aggregate / index ops) with two implementations:
   - **`documentdb`** — v2's current path (PostgreSQL + DocumentDB): broad features.
   - **`go`** — v1's Go compatibility layer (`internal/handler/common/…`, now with
     this branch's expanded operators, stages, window functions, text/index options
     and session/transaction compat) over `internal/backends/{sqlite, postgresql,
     mysql, hana}`: portable, partial.

3. **Engine/back-end selection from the connection target.** Choose the engine
   from a scheme or env var, e.g. `FERRETDB_ENGINE` or the URL:
   `sqlite:file:/state/` and `mysql://…` → `go` engine; a plain
   `postgres://…` → `go` engine (vanilla Postgres, no extension); a
   `postgres://…?documentdb=on` → `documentdb` engine (full features). This lets a
   single binary serve an embedded SQLite dev instance *and* a
   DocumentDB-backed production instance.

4. **Capability negotiation.** Because engines differ, report per-engine
   capabilities through `buildInfo`/`hello`/`getParameter` (e.g. `transactions`,
   `changeStreams`, `textSearch`) so clients adapt — exactly how WeKan already
   chooses `METEOR_REACTIVITY_ORDER=polling` when change streams are absent. The
   `go` engine advertises the reduced set; `documentdb` advertises the broader set.

5. **Incremental convergence.** Close `go`-engine gaps (the `⚠️`/`❌` v1 cells in the
   matrix) against the shared conformance suite so SQLite/MySQL/Hana parity approaches
   DocumentDB. Features impractical to reimplement portably in Go — real multi-document
   **transactions**, **change streams**, **text/geo search** — are surfaced as
   available/unavailable per engine via capability flags rather than silently failing
   (note: multi-document transactions and change streams are currently missing in
   *both* lines). v1's partial **MySQL** and **SAP HANA** backends are carried forward
   under the `go` engine and completed as needed.

### Alternatives considered

- **Port DocumentDB to SQLite ("DocumentDB-lite").** Reimplement DocumentDB's BSON
  operators as SQLite loadable extension functions (or in Go over SQLite). This
  would give SQLite near-v2 fidelity from one implementation, but it is essentially
  rebuilding DocumentDB — very large, and duplicated maintenance. Not recommended
  short-term; revisit only if the `go` engine's gap list proves too costly to
  maintain.
- **Keep two separate products.** Simplest, but perpetuates divergence and means
  SQLite users never benefit from v2's work. The shared frontend + conformance
  suite (step 1) is worth doing even if full engine-pluggability is deferred.

**Recommended path:** steps 1–4 first (shared frontend, `Engine` interface with
`documentdb` + `go`, target-based selection, capability negotiation), then step 5
(convergence) as an ongoing effort. This yields a single FerretDB that supports
SQLite, vanilla PostgreSQL, MySQL and SAP HANA via the `go` engine, and broad
MongoDB compatibility via the `documentdb` engine — the WeKan-on-SQLite stack in
this branch becomes the `go`-engine reference deployment.
