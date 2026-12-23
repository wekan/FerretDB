# TODO

MongoDB compatibility and backend work planned for FerretDB v1. When an
item is done, it moves to
`## Upcoming FerretDB release` in [CHANGELOG.md](CHANGELOG.md).

Checked on 2026-11-25: licenses from each driver's repository, upkeep from its
newest push, and the platforms each test image publishes from its registry.

## MongoDB compatibility

- **BSON compatibility:** verify legacy BSON storage on remote shared SQL engines.
  SQLite, PostgreSQL, MySQL, MariaDB, Turso, and DuckDB are covered.
  Verify Symbol indexing on remote shared SQL engines.
  Verify legacy BSON undefined in remaining aggregation expressions
  beyond the documented group, window, fill and unwind cases. Check
  index bounds, membership, sparse uniqueness, sorting and hashed
  index maintenance on remote shared SQL engines.

- **Expression parity:** extend constant folding beyond the supported
  arithmetic, trigonometric, comparison, logical, string, type, size and conversion
  operators and the supported array, date extraction, arithmetic and conversion
  expressions.
  Constant string search and substring expressions fold before reading
  documents. Trim operators parse options in BSON order and fold input
  before characters. Hashed index key and vector similarity expressions defer
  operand evaluation until a document reaches the expression. Verify
  folding and error timing for remaining operators beyond the covered
  constant and dynamic regex operands, field-dependent `$group` keys and missing values in group keys and
  replacement documents, multi-input `$ifNull`, both forms of `$cond`,
  `$switch` branch validation and
  no-match errors, `$let` initializer and declaration validation,
  `$getField`, `$setField` and `$unsetField` option order
  and NUL handling, timestamp and numeric conversions to dates,
  `$dateAdd` and `$dateSubtract` operand order and calendar month ends,
  `$dateDiff` operand validation and time zone boundary counts,
  `$dateTrunc` option validation, weekly alignment and sub-day bins,
  `$dateFromParts` and `$dateToParts` calendar and ISO field validation,
  `$dateToString` formats and time zone defaults,
  date extraction argument forms, timestamp and ObjectId inputs,
  MongoDB 8.0 string conversions to double, and
  `$convert` fallback results and operand ordering.
  Verify additional accumulator merge and window edge cases beyond
  input ordering for `$bucketAuto` accumulators, count validation and
  initializer error ordering
  for the six selection accumulators in `$bucket` and `$bucketAuto`,
  minimum and maximum ties across numeric types,
  `$minN` and `$maxN` ties across numeric types and collated strings,
  percentile, set, array and object window input binding,
  derivative, integral, moving-average and covariance input binding,
  Decimal128 scaling and bound validation for `$minMaxScaler`,
  date-valued derivative endpoints, sliding standard deviation rounding
  and recovery after non-finite rows expire, covariance rounding
  for growing and sliding frames, ranked selection
  operand ordering and tied rows in groups and windows,
  evaluation of selection, array and set inputs in overlapping frames,
  numeric operand reuse in growing and whole-partition frames,
  growing median and percentile sample reuse, covariance frame membership,
  `$shift` option validation, folding and missing defaults,
  linear interpolation and carry-forward input binding,
  and the partition keys and dotted outputs covered for `$setWindowFields`
  and `$fill`. Document and range bounds cover constant
  expressions with command variables in top-level and nested pipelines,
  Decimal128 inputs and sort requirements.
  Verify collated compound multikey
  sorts on remote SQL services beyond the six local backends.
  Verify Decimal128 behavior in accumulators beyond the tested
  mixed numeric and sliding-window `$sum` and `$avg` cases,
  indexed queries and mixed numeric comparisons across storage backends.
  Verify MinKey and MaxKey storage on remote SQL backends.
  Endpoint selection, object/array conversions, and minimum and maximum
  folds follow the verified cases. Verify collated set comparisons on
  remote SQL engines, including nested array and document operands and
  prepared constants for `$setDifference`, `$setUnion` and `$setIntersection`.
  `$sortArray` parses its literal sort pattern before
  reading documents, validates options in query order, and compares complete
  array values. `$zip` validates operand syntax in query order and optimizes
  inputs before defaults. Verify remaining array-expression optimization
  cases beyond Decimal128 selection counts, `$map` and `$filter`
  operand and alias validation and
  `$reduce` parsing and folding order. Extend cross-backend execution
  tests to remote SQL engines beyond SQLite, PostgreSQL, MySQL, MariaDB,
  Turso, and DuckDB.
  Extend locale comparisons to remaining read commands. Verify collated
  key projections for multi-index unions and complex multikey predicates.
  Implement locale-specific collection defaults and index comparison semantics.
  Extend the single-member `$$CLUSTER_TIME` clock to durable replication
  positions when the backend exposes a shared deployment clock.
  Extend error 121 exception coverage to nested operands beyond
  TestExpressionBSONFailures, TestExpressionEncodingFailures,
  TestExpressionOptionFailures, TestExpressionValueFailures, TestExpressionIndexBounds,
  TestExpressionRangeBounds (including endpoint and step error ordering),
  TestExpressionBinaryFailures,
  TestExpressionConversionFailures,
  TestExpressionCalendarFailures,
  TestExpressionAutomaticClocks, TestExpressionClockFailures and
  TestExpressionDateDigits, TestExpressionISOWeekFailures and TestExpressionOrdinalDates.
  Check remaining query predicate details beyond the ten-value
  diagnostic samples covered by TestQueryValidationSamples.
  Verify validator races at remote SQL isolation levels and on
  backend-specific write paths outside local insert/update transactions.
  Extend local database grants to remaining built-ins and internal namespace privileges for backup and restore,
  remaining `dbAdmin` privileges such as plan cache management, `dbAdminAnyDatabase` support for `applyOps`,
  remaining `clusterAdmin` actions beyond application database and index statistics,
  remaining command authorization including cross-database renames, and concurrent
  role changes across server processes.

- Extend `profile` key counts to backend index intersections. Obtain
  branch assignments from storage when several ordinary index mappings
  remain possible after considering every reported scan.
  Handle MySQL choosing only the ordinary prefix index for a mixed union
  when a separate hash predicate can discard rows inside storage.
  Resolve multikey bounds for independent union groups that share
  array paths. Investigate collection-wide multikey path metadata for
  mixed scalar and array documents and cost-based range selection.
  Verify automatic hash plans on remote shared SQL services.
  Measure keys discarded by SQL filters when storage statistics permit.
  Investigate MongoDB interval boundary counts beyond logical hits for
  multi-bucket hash scans and disjoint collated ranges. With the
  TestProfileLocaleCollation fixture, the two-point lookup for ecole and
  Z has three matching tuples. MongoDB 8.0.40 reports four keys examined
  and two seeks when the index also contains the intermediate key other.
  Verify retention and multi-process append ordering on remote shared SQL
  engines and PostgreSQL-compatible services. Stress-test repeated profile
  recreation on remote shared SQL engines and PostgreSQL-compatible services.

- Improve find key reporting for planner choices among competing indexes,
  including skew beyond the document trial window.
  Verify key reporting on remote SQL engines.

- **Find planning:** SQLite, native PostgreSQL, MySQL, MariaDB and shared SQL storage
  honor names and ordered key
  patterns for ordinary visible B-tree indexes. They evaluate explicit bounds
  using BSON key comparisons and order ordinary hinted cursors by their first
  matching key when no sort is supplied. Large sorts spill to disk. SQLite,
  MySQL, and MariaDB can seek when both leading endpoints are strings,
  ObjectIDs, Booleans, dates, or timestamps of the same type. Shared plain
  string prefixes narrow the candidate range. Symbols share string bounds.
  Verify ordinary shared SQL index bounds and ordering on remote engines
  beyond Turso and DuckDB.
  Extend range seeks to other key types and backends. Extend numeric path validation, bounds, and
  hints to other backends and index types. SQLite supports ordinary sparse B-trees,
  including unique keys, explicit hints, and automatic selection for supported
  predicates that guarantee index membership, including eligible dotted paths.
  Native PostgreSQL supports ordinary sparse B-trees, including unique keys,
  and uses membership predicates for hinted reads and eligible filters. Extend
  PostgreSQL range seeks to remaining endpoint types.
  Extend sparse index support to the remaining backends. Verify automatic selection,
  hinted membership, and uniqueness on remote engines beyond the local Turso and DuckDB tests.
  PostgreSQL narrows bounded scans for numeric, Boolean,
  date, timestamp, string, and ObjectID endpoints before checking exact BSON keys.
  String and ObjectID intervals use exact storage endpoints under bytewise
  collations and the JSONB string band under other collations. Dotted null comparisons, including explicit array positions
  and nested negation, distinguish missing document branches from empty intermediate
  arrays. Verify non-Boolean existence query plans on hosted SQL services.
  Dotted existence checks use canonical array positions and literal field
  names, including under negation. Dotted ranges, equality, and membership use
  the same traversal, including embedded-document operands for equality and
  membership. Dotted regex uses the same traversal, including negation and options.
  Verify remaining positional query operators and mixed predicates. Extend compound parallel-array validation beyond ordinary
  SQLite, PostgreSQL, MySQL, MariaDB, and shared SQL indexes. Natural record order is verified on MySQL 8.4 and MariaDB
  12.3. Verify other MySQL-compatible engines and extend natural order to
  backends without record-order support.

- **Explain parity:** add physical storage scan counters and candidate-plan
  statistics for `find`, `count`, and `distinct`. Execution modes report
  candidates delivered by storage, after backend pushdown, and registered
  index names for executed SQLite, PostgreSQL, and MySQL document reads.
  Extend index usage reporting to the remaining backends and MySQL-compatible
  plan formats. Verify physical index seeks for correlated `$expr` ranges.
  Verify dotted foreign reads against a live legacy HANA DocStore server.
  Unfiltered prefetches report foreign document and collection scan counts
  once per lookup. Verify expanded inline source plans against later MongoDB
  versions and additional aggregation optimizations beyond constant folding.
  Verify remaining group and window option edge cases, and extend explain-time
  argument validation to other specialized stages. Verify remaining
  `$lookup` namespace forms and remaining nested stage restrictions. Verify
  `$geoNear` planner validation in specialized pipeline branches, remaining
  remaining coordinate and geometry edge cases,
  and additional
  index-selection cases involving non-simple query collation and remaining
  partial filter implications involving mixed collations and additional BSON
  types beyond numeric, Boolean, binary, array, document and JavaScript bounds.
  Verify planner output and add storage-level scan counters for dry-run
  writes across backends. Verify collation defaults against later MongoDB
  releases.
- **Regex parity:** verify remaining PCRE syntax and cross-version Unicode
  behavior, including differences between Unicode database versions for
  newly assigned characters and properties.
- **Geospatial parity:** add native spatial index execution and storage-layer
  enforcement of geospatial index keys. The command handler validates existing
  and written locations for `2d` and `2dsphere` indexes, including the
  `2dsphere` key extraction error code.
  Extend partial-filter implication and verify index-key edge cases.
  Match polygon containment on shared edges for partial indexes. MongoDB
  8.0 can use a partial index for a polygon that shares part of its boundary
  even when the current S2 containment check cannot prove inclusion.
  Verify containment across overlapping MultiPolygon components.
  Match candidate selection for spherical `$geoNear` on legacy `2d` indexes.
  MongoDB 8.0 can omit points across the antimeridian or near the poles
  even when their spherical distance is within the requested radius.
  Verify compound geospatial index eligibility for remaining leading-field
  predicates, multikey paths, and collations. Persist leading
  multikey history for compound geospatial indexes on remaining backends.
  SQLite, native PostgreSQL, MySQL, MariaDB and shared SQL storage retain it.
  Verify shared SQL history upgrades and rollback on remote engines beyond
  the local Turso and DuckDB tests.
  Verify remaining find proximity predicate syntax, option combinations, and
  planner details against MongoDB.
  Verify on live backends and against MongoDB.
- **Native change stream parity:** SQLite and PostgreSQL support collection-level
  and database-wide document mutation streams with filtering and durable
  resumption, including collection watches opened before creation or a rename
  into the watched namespace.
  Database streams also record collection creation, same-database rename, and
  drop, along with index creation and removal. Both backends preserve terminal
  events across database drops. Cursor replies report their latest scanned
  operation time.
  Collection and database execution explain and required-image
  filters are verified on PostgreSQL 16. Add SQLite recovery after a
  crash between WAL commits to
  the source file and the deployment journal.
  Modifier `$set` retains whole-object and whole-array assignments. Array
  removal modifiers retain their whole-array changes and `$rename` retains
  its complete destination value. Positional, sorted, and truncating
  `$push` operations retain their whole-array changes. `$addToSet` reports
  appended element paths even when the existing array was empty. `$unset`
  keeps array positions and reports the null assignment. Modifier `$min`
  and `$max` retain complete replacements. Dotted writes that extend
  existing arrays report their explicitly written indexes. All-element and
  filtered positional updates support `$[]` and `$[identifier]`, including
  change descriptions for multiple matches and exact array equalities in
  upsert conjunctions. The original positional `$` resolves conjunctive
  predicates and same-path equality disjunctions. `$elemMatch` binds scalar
  comparisons and negations to one element and supports logical predicates
  on embedded documents. Its projection form returns the first matching
  element. Positional find projections and modifier updates use the
  query's array match index, including matches from other arrays. Find
  projection validation rejects conflicting paths and incompatible
  positional operators. Verify remaining match-expression cases. Pipeline updates use the supported
  aggregation expressions and image-derived deltas. Nested object specifications
  in `$set` and `$addFields` preserve sibling fields. Pipeline expressions
  include array selection
  with `$firstN`, `$lastN`, `$minN` and `$maxN`. Command-level `let` and
  per-update `c` are supported. Complete expression and change event parity
  for pipeline updates. Double identity preserves NaN payloads and signed
  zero for new writes. The local journals use BSON delta sizes to choose
  between nested deltas, complete values, and replacement events.
  Query `$all` supports independent `$elemMatch` members and
  handles missing branches and terminal array positions for literal and
  regex members on dotted paths. `$all`, `$in`, and `$nin` validate array
  operands and regex members before scanning. Membership filters accept
  literal DBRef documents and reject nested query operators. Direct equality
  also matches DBRef documents and supplies them to modifier upserts and
  positional updates. Membership lists with one distinct literal and same-path disjunctions
  that reduce to one equality can seed upserts. Replacement upserts infer
  only complete `_id` values. Verify replacement of numerically equivalent
  `_id` values on live HANA and remote shared SQL engines.
  SQLite and PostgreSQL also verify that the replacement change event keeps the original
  identifier in its key and can resume into a later update. Dotted `$elemMatch` also considers both
  explicit array positions and document fields with numeric names, as do
  `$size`, `$mod`, bit predicates, and `$type`. The latter keeps omitted
  branches distinct from BSON null.
  Time and update-description predicates use the metadata already
  present before image lookup, as do whole namespace, document keys and direct embedded key paths,
  resume token metadata, and collection UUID predicates. MongoDB 8.0 and FerretDB
  both retain the required-image error in the tested cases after root
  replacement and when a filter depends on a computed field.
  Extend atomic recording to the other backends and
  verify Meteor reconnects on supported hosted backends. Run the documented
  `./build.sh test-meteor` probe against a live Amazon DocumentDB 8.0 cluster.
  Verify vector plan replies for translated `explain` requests on live
  DocumentDB 5.0 and 8.0 clusters. Verify which vector score metadata, if any,
  the hosted engines expose before mapping MongoDB's `vectorSearchScore`.
  Verify translated vector index creation and index visibility on live
  clusters, including paginated listing. Evaluate search-index update and
  drop translation.
- **Hashed indexes:** SQLite maintains single-field and compound hashed
  indexes and uses them for eligible scalar equality and membership filters.
  Decimal128 keys use MongoDB rounding. Numeric candidates cover differing
  Decimal128 and double hashes. Compound hashed prefixes retain mixed numeric
  candidates, including dotted fields. Existing native PostgreSQL schemas refresh
  hash functions on first use after upgrading. The Decimal128 and undefined
  cases are verified on SQLite, native PostgreSQL, MySQL 8.4.13, MariaDB 12.3.4,
  DuckDB, and Turso. Verify the remaining hosted SQL dialects.
  SQLite, MySQL, MariaDB, and native PostgreSQL honor hashed-index find hints
  and explicit bounds. They can seek numeric endpoints on leading hash keys
  when the exact ceiling fits in a signed 64-bit integer, including when both
  endpoints fix the same ordinary prefix. The shared SQL catalog accepts hashed hints and applies exact
  BSON bounds, with exact numeric seeks on leading hash keys. Shared SQL
  startup backfills missing ordered keys for hashed indexes. Verify hosted SQL dialects.
  Expand prefix planning beyond supported scalar equality and membership,
  and implement maintenance and lookups on the remaining backend paths.
  MySQL builds and backfills native hashed indexes and maintains keys in the
  document write transaction. MySQL uses native hashes for eligible scalar
  equality and membership filters, including finite numeric, date, timestamp
  and binary compound prefixes. The lifecycle is verified on MySQL 8.4 and
  MariaDB 12.3. Verify other MySQL-compatible engines and extend query coverage.
  The shared SQL catalog supports hash-key maintenance and direct scalar
  lookups. Verify correlated compound lookups and startup backfill on
  hosted dialects. PostgreSQL uses
  hashed indexes for eligible scalar equality and membership, including
  numeric, date, timestamp and binary compound prefixes. Nested `$and`
  clauses can supply index keys. Bounded `$or` filters work when every branch
  supplies the required keys. Verify hashed and mixed index unions and nested
  numeric document equality on hosted SQL engines.
- **Index statistics parity:** verify logical hash probe counters on live HANA
  DocStore and investigate native DocStore scan counts. Verify shared SQL counters on hosted dialects, including concurrent catalog
  edits. Extend tracking beyond logical query paths to physical execution.
  Align native SQL counter lifetimes and operation counts with MongoDB, including
  selective PostgreSQL resets when the index has already been scanned
  again before the first observation, when multiple resets occur between
  observations, or when `last_idx_scan` is unavailable.
  SQLite excludes explain and TTL cleanup reads from its counters.
  Unhinted whole-collection fast counts leave counters unchanged, and hinted
  document counts increment them.
- **Staged uniqueness:** extend conversion to HANA DocStore.
  Verify staged conversion and locale-aware index rebuilds on hosted
  shared SQL dialects.
- **Index visibility:**
  Verify text and hash index visibility on a live HANA DocStore server.
  Check physical query plan behavior and recovery across interrupted hash index DDL.
  Verify visibility on other MySQL-compatible engines.
  Verify visibility changes on hosted shared SQL dialects.
- **TTL indexes:** verify ordinary `collMod` TTL edits and atomic cleanup on
  the remaining SQL dialects. SQLite, native PostgreSQL, the MySQL
  backend, and the shared SQL backend recheck the document and index policy in
  the deletion transaction. The shared SQL path is verified on Turso and DuckDB.
  SQLite matches MongoDB's rejection of index-level TTL changes on time-series
  collections, which use collection-level retention for `collMod`.
- **Operation listing parity:** investigate interrupting PCRE2 matches when automatic callouts cannot
  be compiled or an engine optimization runs between callouts.
- **Session listing parity:** verify HANA DocStore and hosted shared SQL
  dialects.
  Sessionless cursors use a ten-minute idle timeout and honor `noCursorTimeout`.
- **Time-series collections:** add physical bucket storage,
  MongoDB-compatible columnar size accounting, and
  remaining partial TTL filter operators beyond positive existence tests
  and geospatial edge cases beyond
  GeometryCollection coordinate system handling. SQLite
  supports equality-only `$all`, spherical `$geoIntersects`, and the legacy
  `$within` alias on metadata.
  Spherical filters ignore extra GeoJSON ordinates, and `$geoIntersects`
  matches points on polygon edges and vertices. LineString parsing discards
  consecutive duplicate vertices. SQLite stores
  bucket summaries and counts shared metadata once for size-based rollover in
  fixed windows and named granularities. SQLite supports widening bucket
  intervals through `collMod` while keeping existing bucket identities.
  Bucket namespace reads and counts
  use the SQLite catalog, and the bucket control bounds include nested
  fields and array positions. SQLite also rolls over on incompatible BSON types
  and reports bucket storage, commits, count, size, schema, and forward-time
  closures, backward-time archival, and reopening of compatible buckets.
  SQLite uses the current index definitions for query-based reopening and
  can fetch archived buckets by ID independently. Reusing a compatible
  bucket already written in the same batch leaves the reopen counters alone.
  Reopened buckets with incompatible schemas record both transitions.
  SQLite reports active buckets and successful bucket fetches and queries
  on reopening, query misses for new series and earlier windows, and
  buckets opened for new metadata series.
  SQLite also counts buckets kept open below the minimum measurement count
  after exceeding the target size and buckets made unsorted by a later
  insert batch. Verify cache-based sizing and catalog memory thresholds
  against MongoDB.
  Verify remaining index and query behavior against MongoDB, and extend support
  beyond SQLite.
- **Multi-document transaction parity:** add cross-database transactions on SQLite.
  Verify remaining aggregation stages and foreign namespaces against MongoDB,
  including joins across sharded collections and views.
  Match remaining MongoDB retry labels and transaction errors, including
  commit and abort after complete session history loss. Detect incomplete
  SQLite backup sets at startup. Verify PostgreSQL failover and recovery
  after commit marker expiry. Extend support to other backends.
  Verify failure recovery and driver-dependent transaction timeout
  responses against MongoDB. Implement backend journal and fsync overrides and
  replicated write acknowledgments with timeout handling.
  Verify session termination during backend-specific blocking calls,
  remote SQL batch rollback and crash recovery beyond the PostgreSQL
  lost durable commit reply test.
  Run the DocStore batch rollback test against a live SAP HANA instance.
  Implement audit impersonation for session termination metadata.
  Extend local session `afterClusterTime` waits to replicated and
  cross-process operation times. Implement historical snapshots for
  `atClusterTime` and replica operation waits for `afterOpTime`.
  Commit SQLite writes and legacy oplog entries atomically across files.
  Persist retryable statement results, findAndModify images and oplog links
  atomically with writes for recovery after restarts and across processes.
  Verify time-based batch
  boundaries for deletes and large insert splitting against MongoDB.
- **Text index parity:** add native inverted-index execution. Verify remaining
  phrase matching cases, legacy version 1 field traversal and scoring, and
  accent folding, stop-word lists, and tokenizer behavior against MongoDB.
  Verify recovery for older MySQL indexes stored as generic keys and verify
  SAP HANA DocStore text-index DDL and catalog lifecycle on a live server.
  Extend text-index metadata and missing-index errors to remaining backends.
  Verify remaining index creation and query restrictions, including
  indexed-field traversal beyond wildcard and dotted weight-only paths, and text-score propagation through
  additional aggregation stages and subpipelines, and result ordering.
- **Aggregation writes:** extend atomic `$out` replacement with
  destination options and indexes to additional backends, verify the
  shared SQL path on remote engines, and
  verify additional time-series replacement options and concurrent changes.
  Revalidate destination placement and
  indexes against concurrent writers in other server processes. Verify remaining dotted and compound key cases,
  collation, pipeline bindings, index write validation, and backend failure
  behavior.
- **Search:** implement physical inverted indexes. Verify synonym phrase distances
  and scores against Atlas. Verify wildcard path scores and mixed
  analyzer groups against Atlas. Verify stopword gaps,
  ambiguous Ukrainian dictionary entries and BM25 scoring against Atlas.
  Verify overlapping synonym rules and position gaps against Atlas.
- **Indexed vector search:** PostgreSQL supports filtered and unfiltered HNSW queries
  through pgvector. Ordinary prefilter pushdown retains eligible conjuncts
  alongside conditions evaluated in BSON. Shared SQL primary-key lookups
  cover bounded string and ObjectID membership on `_id`.
  Extend native ANN to other backends. Recover unreferenced MariaDB
  generations after a crash between physical DDL and catalog publication.
  Verify high write loads on MariaDB and concurrent catalog updates on
  remote shared SQL engines. Verify revision checks on live legacy HANA DocStore.
  Evaluate MySQL HeatWave
  separately because its native index interface differs. Verify vector
  prefilter candidate counts on live legacy HANA DocStore and indexed
  prefilters on remote shared SQL engines. Verify the legacy
  HANA catalog identity and named index lifecycle on a live server. Verify search catalog cleanup on remote shared SQL engines and legacy
  HANA DocStore. Verify lifecycle
  and ranking across backends. Exact nested conjunction ranking is covered
  on SQLite, PostgreSQL, MySQL, MariaDB, Turso, and DuckDB. PostgreSQL
  HNSW coverage includes conjunctions
  with a bounded candidate count and collection-backed union branches.
- **Collection rename:** extend atomic `dropTarget` replacement to the remaining backends.
  Verify replacement on remote shared SQL engines.
- **Replica sets and sharding:** implement actual multi-node topology,
  replication, elections and failover, then shard routing and distribution
  with integration tests for node and network failures.

## Licenses: permissive, no GPL

Permissive licenses - MIT, BSD, ISC, Apache-2.0 and the like - are used, and
can be combined and shipped together in one binary, each part under its own
license (Apache's license text and NOTICE kept). MPL-2.0 is fine as well: its
conditions cover only changes to its own files. GPL, AGPL and the like are not
used: GPL code would turn the license of the whole program into GPL. FerretDB
itself is Apache-2.0, as is the SAP HANA driver `github.com/SAP/go-hdb`.

- The MySQL driver stays `github.com/go-sql-driver/mysql` (MPL-2.0). The MIT
  `github.com/go-mysql-org/go-mysql` (maintained, pushed 2026-11-24) was looked
  at and not adopted, for what it costs: its `driver` package brings in
  `pingcap/log`, `pingcap/tidb/pkg/parser` and `coreos/go-semver`, TiDB's SQL
  parser makes an otherwise empty program 7 MB, and the DSN and error
  handling of the mysql backend would be rewritten. One small dependency
  would become four and a bigger binary. Revisit if its driver stops
  depending on them.

## Need a machine with Docker to run the tests

- **MariaDB and TiDB with the mysql backend** (`task env-up`, then
  `task test-integration-mariadb` and `task test-integration-tidb`). The
  services, their setup in `envtool` and the test tasks are there; the tests
  have not been run against them yet - this environment has no Docker. Fix
  what they find in `internal/backends/mysql`. Images: `mariadb` (amd64,
  arm64, ppc64le, s390x), `pingcap/tidb` (amd64, arm64).
- **PostgreSQL-compatible servers with the postgresql backend**, no new driver
  (`github.com/jackc/pgx/v5`, MIT): add services and test tasks like
  MariaDB's, and run the integration tests.
  - YugabyteDB, `yugabytedb/yugabyte` (amd64, arm64).
  - Citus: `build/deps/citus.Dockerfile` exists; a test task does not.
  - CockroachDB: PostgreSQL wire protocol, but its server is no longer open
    source (since 2024); test it only if WeKan users ask for it.

## New backends: a driver and an SQL dialect each

Each needs `internal/backends/<name>` with its metadata and pool, a build
tag `ferretdb_no_<name>` like the others, a service in
`docker-compose.dev.yml`, `envtool setup`, and a `test-integration-<name>`
task.

- **rqlite** (distributed SQLite over HTTP): `github.com/rqlite/gorqlite`
  (MIT, pushed 2026-10-20); image `rqlite/rqlite` (amd64, arm, arm64). SQLite's
  SQL, so most of `internal/backends/sqlite` can be shared.
- **libSQL server (sqld)**: `github.com/tursodatabase/libsql-client-go` (MIT,
  pure Go, pushed 2026-11-11); image `ghcr.io/tursodatabase/libsql-server`
  (amd64, arm64). SQLite's SQL, like rqlite.
- **Firebird**: `github.com/nakagami/firebirdsql` (MIT, pushed 2026-11-18);
  image `firebirdsql/firebird` (amd64, arm64). A dialect of its own.
- **Oracle Database Free**: `github.com/sijms/go-ora` (MIT, pure Go, pushed
  2026-10-07); image `gvenzl/oracle-free` (amd64, arm64). A dialect of its own.
- **Microsoft SQL Server**: `github.com/microsoft/go-mssqldb` (BSD-3-Clause,
  pushed 2026-11-24); image `mcr.microsoft.com/mssql/server` (the free
  Developer edition) is published for amd64 only, so its tests are run on an
  amd64 machine (an Ubuntu amd64 laptop), not on arm64. A dialect of its own.

## Not suitable

- ClickHouse (`ClickHouse/clickhouse-go`): an analytics column store, not a
  document store's backend (its Apache-2.0 driver would be fine to use).
- Spanner (`googleapis/go-sql-spanner`): a Google Cloud service; its emulator
  could be tested, but nobody runs WeKan on it.
- IBM Db2 (`ibmdb/go_ibm_db`): cgo and IBM's own CLI driver download.
- DuckDB (`duckdb/duckdb-go`): embedded, cgo, no server image to test against.
- `ziutek/mymysql`: not maintained (newest push 2024).
