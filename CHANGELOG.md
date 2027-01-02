# Changelog

<!-- markdownlint-disable MD024 MD034 -->

## [v1.148.0](https://github.com/wekan/FerretDB/releases/tag/v1.148.0) (2027-01-02)

### Fixed 🐛

- Let Go read the standard and daylight time zone names from the
  registry when RegLoadMUIStringW is absent. On XP create sockets
  without the newer no-inherit flag and clear inheritance before use
  by @xet7. Thanks to xet7.

- Fix the SQLite startup panic on Windows XP by using GetTickCount
  when GetTickCount64 is unavailable. Check the compiled fallback in
  the x86 and x64 binaries by @xet7. Thanks to xet7.

- Set both Windows executable version fields to 5.1 on x86 and 5.2 on
  x64 so the XP loader can start the full and SQLite builds. Fall back
  to older Winsock, directory and file APIs when newer ones are missing.
  Cross-build tests check both version fields and mandatory imports.
  On 32-bit Windows XP, both builds printed their versions. The
  SQLite build also started, answered a ping over TCP and shut down
  cleanly in testing by @xet7. Thanks to xet7.

## [v1.147.0](https://github.com/wekan/FerretDB/releases/tag/v1.147.0) (2027-01-02)

### Fixed 🐛

- Disable Go telemetry before the Windows compatibility test builds and
  checks both executables so the release source check passes by @xet7.
  Thanks to xet7.

- Derive the next release tag from CHANGELOG.md in menu 13 and GitHub
  Actions. Increase the v1 minor once, reset the patch to zero and keep
  the same tag for a prepared release by @xet7. Thanks to xet7.

- Keep the capped collection size limit as an int64 when formatting errors
  so 32-bit builds compile by @xet7. Thanks to xet7.

- Use older Windows APIs for completion ports, timers, error handling,
  system libraries and random bytes when newer calls are unavailable.
  The x86 and x64 distribution builds apply a temporary Go overlay.
  Windows XP startup remains unverified and the executable still uses
  Go's minimum Windows version by @xet7. Thanks to xet7.

## [v1.146.0](https://github.com/wekan/FerretDB/releases/tag/v1.146.0) (2026-12-31)

### Fixed 🐛

- Add the temporary signing keychain to the Mac runner's search list so
  codesign can find the imported identity. Restore the list on exit in both
  release workflows by @xet7. Thanks to xet7.

- Update golang.org/x/text in the standalone wire module to v0.39.0 for
  CVE-2026-56852 and check the minimum version across all Go modules by
  @xet7. Thanks to xet7.

- Sign and notarize both Mac architectures on Intel runners in the full and
  missing-asset release workflows after ARM64 runner shortages cancelled all
  four signing jobs for v1.145.0 by @xet7. Thanks to xet7.

### Other Changes 🤖

- Update golang.org/x/text in tools/golangci to v0.39.0 (#80) by @dependabot.
  Thanks to dependabot.

## [v1.145.0](https://github.com/wekan/FerretDB/releases/tag/v1.145.0) (2026-12-30)

### Fixed 🐛

- Sync the integration module with the main module after #79 so tests run
  with read-only Go module files by @xet7. Thanks to xet7.

### Other Changes 🤖

- Update pgx to v5.14.1 and puddle to v2.2.4 in both Go modules (#78, #79)
  by @dependabot. Thanks to dependabot.

- Update go-hdb to v1.24.0, firebirdsql to v0.9.26 and prometheus/common
  to v0.75.0 (#79) by @dependabot. Thanks to dependabot.

- Assign Dependabot pull requests to @xet7 by @xet7. Thanks to xet7.

## [v1.144.0](https://github.com/wekan/FerretDB/releases/tag/v1.144.0) (2026-12-28)

### Fixed 🐛

- Restore the heading that Release All reads before preparing the next
  version by @xet7. Thanks to xet7.

### Other Changes 🤖

- Sign and notarize the full and SQLite-only macOS binaries for Intel and
  Apple Silicon before publishing them by @xet7. Thanks to xet7.

- Offer Release All and Release All Missing in menu 6 alongside the existing
  Git commands in menu 1 on Unix and Windows by @xet7. Thanks to xet7.

- Link to the current WeKan database matrix and conformance guide on wekan.fi
  by @xet7. Thanks to xet7.

## [v1.143.0](https://github.com/wekan/FerretDB/releases/tag/v1.143.0) (2026-12-24)

- Bound the initial `$setDifference` sort buffer before adding operand
  lengths to prevent integer overflow. Larger inputs still produce the
  full difference in source order. Addresses CodeQL alerts #97 and #98.
  Thanks to xet7.

## [v1.142.0](https://github.com/wekan/FerretDB/releases/tag/v1.142.0) (2026-12-24)

- Restore lost sparse settings during SQLite unique index upgrades before
  checking existing keys. `FERRETDB_SQLITE_LEGACY_SPARSE_UNIQUE` accepts a
  JSON map of database.collection names to field lists. Only default
  ascending single-field legacy indexes qualify. Duplicate stored keys
  still fail the upgrade. Fixes wekan/wekan#7063. Thanks to SylcoDev and xet7 !

## [v1.141.0](https://github.com/wekan/FerretDB/releases/tag/v1.141.0) (2026-12-23)

- Reuse sorted constant keys for `$setUnion` and `$setIntersection`.
  Preserve the original spelling and BSON type when merging values
  that compare equal. Thanks to xet7.
- Prepare constant `$setDifference` exclusion keys once per collation.
  Preserve the order and original BSON values of the first surviving
  occurrences. Thanks to xet7.
- Reuse comparison keys for constant `$setEquals` and `$setIsSubset`
  operands only under the original collation. Rebuild from the complete
  array when a different collation distinguishes earlier duplicates.
  Thanks to xet7.
- Prepare constant arrays for aggregation `$in` and `$indexOfArray` with
  the operation’s collation. Reuse comparison keys across documents while
  preserving the first matching position within the requested bounds.
  Thanks to xet7.
- Match MongoDB’s `$range` error order in projections and collection
  validators. Evaluate both endpoints before checking their types and
  validate both before evaluating a dynamic step. Thanks to xet7.
- Add logical `$indexStats` counters for equality and membership probes
  on visible SAP HANA DocStore hash indexes. Include local tests and live
  lifecycle and aggregation checks in `build.sh`. Live verification is
  pending. Thanks to xet7.
- Read shared SQL collection UUIDs and index definitions together for
  automatic queries, hints and index listings. Keep the first probe with
  the original collection if a peer reuses its name during planning.
  Thanks to xet7.
- Protect shared SQL `$indexStats` counters from delayed queries after
  another instance replaces an index. Keep counting unchanged indexes
  in the same query and retry conflicting statistics reads. Thanks to xet7.
- Make NaN payload bounds and truncation explicit in numeric conversions
  and escape single quotes in binary diagnostics. Add regression tests for
  both cases by @xet7. Thanks to xet7.
- Preserve shared SQL `$indexStats` counts across collection renames by
  another instance, including reuse of the old name and replacement of a
  target collection. Thanks to xet7.
- Add a Setup menu and `git-pull` and `git-push` commands to `build.sh` and
  `build.bat` by @xet7. Thanks to xet7.
- Reset shared SQL `$indexStats` counters when another instance changes TTL
  or visibility, replaces an index under the same name or recreates the
  collection. Preserve counts for unaffected indexes and visibility no-ops.

- Add `$indexStats` to shared SQL storage, tested on Turso and DuckDB.
  Count logical index accesses per backend instance, including write
  selectors and mixed hash unions. Preserve counts across collection
  renames and reset affected indexes on TTL and visibility edits.

- PostgreSQL `$indexStats` now counts scans after a database-wide
  `pg_stat_reset()` without subtracting an obsolete `collMod` baseline.
  Use the server clock for TTL and visibility edits and preserve
  microsecond precision across catalog reads.
- Preserve PostgreSQL `$indexStats` counts and start times across selective
  resets when `last_idx_scan` still shows an earlier scan. Remember that
  observation for subsequent scans in the same registry.
- Restore observed PostgreSQL index scan baselines after a restart from
  the local state directory. Keep observations in memory when persistence
  is disabled or the history file cannot be written.

- Return error 31393 for non-document `$bsonSize` operands. Match MongoDB
  diagnostics for `$binarySize`, `$subtype` and malformed `$arrayToObject`
  pairs, including the exception inside document validation error 121.

- Distinguish missing and null options in `$serializeEJSON`, `$hash` and
  `$hexHash` errors. Include invalid argument values in digest type errors
  and redact sensitive binary data. Check operand order and nested error
  details in collection validators, including `$deserializeEJSON` fallbacks.

- Validate `$expr` in aggregation `$match` and its `$and`, `$or` and `$nor`
  branches before scanning and during explain. Report malformed operators
  and constant errors even on empty input. Defer field-dependent evaluation
  until a document reaches the expression.

- Validate `$expr` in bound filters for `update`, `delete`, `findAndModify`
  and their explain plans before scanning. Report invalid update and delete
  filters at their original batch indexes and continue unordered batches.

- Check `$expr` references, operator syntax and constant errors before
  scanning for `find`, `count`, `distinct` and their explain plans.
  Include branches of `$and`, `$or` and `$nor` even on empty collections.

- Validate expression field paths and variable suffixes before folding,
  including references in unselected branches. Count the root toward the
  path depth limit in aggregation and computed find projections. Include
  the stage name in path errors from `$project`, `$set` and `$addFields`.

- Validate `$project` syntax without executing expressions against a
  sample document. This prevents spurious type errors for fields named
  `key`, unused conditional branches and empty input. Reject a bare
  `$` field reference before folding can discard it.

- Evaluate field-dependent `$range` bounds on each projected document.
  Empty pipelines still report invalid constant expressions. Preserve
  long and Decimal128 values in `$range` diagnostics and match MongoDB
  formatting for nonfinite `$arrayElemAt` indexes.

- Support Decimal128 start and length arguments in `$substr`, `$substrBytes`
  and `$substrCP`. Byte bounds round to the nearest integer with ties to
  even. Code-point bounds require exact nonnegative 32-bit integers.

- Accept exact whole Decimal128 start and end bounds in `$indexOfArray`,
  `$indexOfBytes` and `$indexOfCP`. Preserve fractional precision when
  rejecting invalid bounds and format nested validation errors like
  MongoDB 8 while redacting sensitive binary values.

- Group constants after field references in multi-operand `$min`, `$max`
  and `$sum` expressions. Flatten nested multi-operand calls to the same
  operator while keeping single-operand array traversal. This fixes BSON
  types on numeric ties and rounding in mixed floating-point sums.

- Fold leading constants in `$add` and `$multiply` before reading documents.
  Keep later operands in order for floating-point arithmetic and date offsets.
- Combine constants across nested calls to the same `$bitAnd`, `$bitOr` or
  `$bitXor` operator. Evaluate field references in order before the constant
  group and return null at the first null or missing operand.

- Fold adjacent constants in `$concat` and `$concatArrays`, including nested
  calls, while preserving operand order and null handling. Defer isolated
  invalid operands in mixed expressions until a document reaches them.

- Fold constant operands together in `$setUnion` and `$setIntersection`,
  including nested calls to the same operator. Evaluate field-dependent
  operands in their original order before the combined constant. This
  affects null results, error timing and the BSON type retained on ties.

- Evaluate both `$setDifference` operands before null and type checks.
  Keep the first occurrence of each surviving value in left-array order,
  including its original BSON type and spelling under collation.

- Return null for legacy BSON undefined in `$subtype` expressions,
  including constant operands, stored fields and pipeline updates.

- Compare missing aggregation operands as BSON undefined, distinct from
  null, in equality, ordering, `$cmp`, `$in` and `$indexOfArray`. This
  also applies to `$expr` filters. Ordinary query predicates retain
  their existing null matching rules.

- Validate `$arrayToObject` pairs in input order. Reject mixed array and
  object formats, malformed pairs, non-string keys and embedded null
  bytes with MongoDB error codes. Duplicate keys keep their last value.

- Match aggregation `$slice` operand order and null propagation. Validate
  exact signed 32-bit positions and counts, including Decimal128, and
  return MongoDB error codes for invalid types, ranges and argument counts.

- Support dotted `$slice` projections through arrays of documents. Clamp
  numeric bounds before indexing, truncate doubles and round Decimal128
  ties to even. Recognize computed two- and three-argument `$slice`
  expressions in `find` projections.

- Evaluate computed `find` projections separately for each destination
  in nested arrays. Empty arrays skip document-dependent expressions
  and keep their shape. Field references still read the entire input.

- Evaluate dotted and nested `$set` and `$addFields` expressions at each
  destination in an array. Each element gets its own `$rand` sample.
  Empty arrays skip document-dependent expressions.

- Create parent objects for dotted `$set` and `$addFields` assignments
  whose value is missing or `$$REMOVE`, including inside nested arrays.
  Pipeline updates report newly created parents in change streams.

- Check `$derivative` sort keys at frame endpoints and evaluate `$integral`
  observations as they enter the frame. Invalid sort keys outside all
  document frames no longer fail the pipeline. Empty frames return null.

- Evaluate `$covariancePop` and `$covarianceSamp` pairs as they enter a
  document or range frame. Expressions on rows outside every frame can
  no longer cause the aggregation to fail.

- Keep one running digest per output and partition for growing
  `$median` and `$percentile` windows. Adding a row no longer resamples
  earlier `$rand` inputs. Rows beyond the frame remain unevaluated.
- Evaluate each numeric window input once per output and partition for
  `$sum`, `$avg`, `$stdDevPop` and `$stdDevSamp`. Growing frames reuse
  the running result and retain earlier `$rand` samples. Whole partitions
  and rows sharing a range boundary now return consistent results.

- Evaluate each contributing row once per output and partition for
  overlapping `$setWindowFields` selection, array and set frames. This
  keeps `$rand` values stable as rows move through the window. Rows
  outside every frame do not trigger input errors.

- Accept Decimal128 counts through 9223372036854775807 in the
  `$firstN`, `$lastN`, `$minN` and `$maxN` array expressions. Match
  MongoDB 8.0.40 errors for non-finite and overflowing decimal counts
  and distinguish missing counts from null in diagnostics.
- Report rejected operands in date, conversion, logarithm, trigonometry
  and rounding errors, including the nested details in validation
  error 121. Redact sensitive binary values in conversion options.

- Format rejected expression values in string, array and date errors
  using MongoDB 8.0 aggregation conventions. Preserve Decimal128 scale
  and nested field order in validation error 121. Redact sensitive,
  encrypted and oversized binary values inside arrays and documents.

- Match MongoDB 8.0.40 error ordering for dynamic `$regexMatch`,
  `$regexFind` and `$regexFindAll` operands. Evaluate input, pattern
  and options before checking their types. Preserve early compilation
  of constant patterns with constant options.

- Handle dotted ranges inside an outer `$elemMatch` when different
  inner array elements satisfy each endpoint. Keep both bounds on
  scalar paths. Use the same key selection for ordinary index ordering,
  key projections and profiler counts. Report `keysExamined` for
  measurable single-index queries that project index keys.

- Match MongoDB 8.0.40 range scans on ascending and descending indexes
  starting with a nested array quantity. Nested object `$elemMatch`
  scans use the upper bound while direct inner array matches use
  both endpoints. Keep both conditions in the document filter.

- Match MongoDB 8.0.40 index bounds for nested and dotted object
  `$elemMatch` queries, including compound indexes with outer and inner
  array fields. Use the scan bounds for `returnKey`, `$meta: "indexKey"`
  and profiler counts while applying the full document filter.

- Count distinct compound index entries for sibling fields inside
  one object `$elemMatch`. Preserve the element scope across overlapping
  `$or` branches, including queries evaluated in separate groups.

- Resolve overlapping ordinary index prefixes in profiler key counts
  when the complete union plan determines a unique assignment of
  branches to scans. Leave genuinely ambiguous counts unknown.

- Count keys for unions that share a leading field between ordinary and
  compound hashed indexes. Handle a single MySQL or MariaDB range scan
  serving both branches. Shared SQL uses the selected bounds for each
  branch before the handler applies remaining filters.

- Count mixed hashed and ordinary index unions in `keysExamined` across
  cursor batches. Include hash collisions, check compound prefixes and
  count repeated hits in one bucket once per document. Tested on SQLite,
  PostgreSQL, MySQL, MariaDB, Turso and DuckDB.

- Count logical keys across confirmed ordinary index unions for reads,
  aggregation sources and writes on SQLite, PostgreSQL, MySQL and MariaDB.
  MySQL and MariaDB can use indexed scalar `$or` branches even when the
  collection has no multikey side tables.

- Report per-batch `keysExamined` for `returnKey` and `$meta: "indexKey"`
  queries that scan multiple ordinary indexes for `$or`. Count distinct
  matching keys within each scan before removing duplicate documents.

- Check search index revisions during updates and drops on legacy HANA
  DocStore. Bind catalog IDs and revisions in the write predicate.
  Live HANA concurrency verification remains pending.

- Protect named text and vector indexes against stale updates and drops
  across FerretDB processes on SQLite, PostgreSQL, MySQL, MariaDB and
  shared SQL storage. Concurrent changes to the same revision return
  `WriteConflict` (112). Tested with two servers sharing MariaDB and
  separate backend instances on SQLite, PostgreSQL, MySQL, MariaDB,
  Turso and DuckDB.

- Report missing physical vector indexes in `$listSearchIndexes` on
  PostgreSQL and MariaDB. Reject approximate MariaDB reads when change
  capture is incomplete. Rebuild native storage with `updateSearchIndex`
  even when the definition is unchanged, retaining the public index ID.
  Verified MariaDB Vector on 11.7.2, 11.8.10 and 13.1.2.

- Support native MariaDB Vector indexes for named cosine and Euclidean
  searches through the MySQL backend. Backfill existing embeddings,
  track writes transactionally, filter neighbors before counting candidates,
  and remove physical storage on index or collection replacement and drop.
  See [MariaDB vector search](docs/vector-search.md#approximate-search-on-mariadb).

- Narrow dotted numeric and date ranges in named vector searches on MySQL
  and MariaDB. Keep intermediate and leaf arrays when separate elements
  can satisfy the lower and upper bounds.

- Narrow named vector searches on MySQL and MariaDB using numeric and date
  equality, `$in`, and top-level range filters. Preserve array matches,
  mixed numeric types, and Decimal128 values near range boundaries.

- Apply declared vector search filters in legacy HANA DocStore before
  ranking, including dotted fields and collection-backed `$unionWith`
  branches. Recheck the complete BSON filter before scoring.

- Narrow dotted `$lookup` equality and `$in` reads on legacy HANA DocStore.
  Keep arrays and compatible numeric types for the final BSON comparison.
  Run the live regression with `FERRETDB_HANA_URL` set.

## [v1.140.0](https://github.com/wekan/FerretDB/releases/tag/v1.140.0) (2026-12-23)

- Narrow dotted `$lookup` equality and membership reads on PostgreSQL,
  MySQL and MariaDB. Keep intermediate arrays for MongoDB path traversal
  and preserve equivalent BSON numeric values at the leaf.

- Filter Decimal128 candidates for correlated `$lookup` ranges on SQLite,
  PostgreSQL, MySQL and MariaDB without converting decimals to doubles.
  Existing data keeps its original encoding.

- Escape embedded quotes in composite conversions, preserve binary error
  formatting and clarify numeric bounds and SQLite range expressions.
- Disable Go telemetry before compiling the watch image tests.

## [v1.139.0](https://github.com/wekan/FerretDB/releases/tag/v1.139.0) (2026-12-23)

- Narrow correlated `$lookup` reads for finite doubles on SQLite,
  PostgreSQL, MySQL and MariaDB. Use BSON type order to exclude
  nonnumeric values that cannot match a numeric range.

- Use ordinary shared SQL indexes to narrow correlated `$lookup` ranges
  by BSON type and numeric value. Keep arrays, missing fields and older
  index entries eligible for exact comparisons.

- Narrow integer candidates for correlated `$lookup` comparisons on SQLite,
  PostgreSQL, MySQL and MariaDB. Reuse reads for equivalent integer bounds
  while evaluating each outer document’s original `$expr` against all
  remaining BSON types.

- Make the signed 64-bit bounds explicit when converting doubles to longs
  or dates (CodeQL alert #79). Test both limits and rejection of infinities
  and NaN values carrying an unsigned 64-bit payload.

- Extend numeric `$lookup` batches to the full signed 64-bit range and
  Decimal128 keys without exact double representations. Preserve alternate
  JSON spellings of equal numbers and decimal values inside arrays.

- Batch equivalent numeric `$lookup` keys across BSON integer, double and
  exactly representable Decimal128 values. Keep full reads for unsafe
  conversions. SQLite can use an index for numeric `$in` lists. SQLite,
  PostgreSQL and MySQL retain encoded decimals for exact BSON matching.

- Narrow foreign reads for leading literal numeric ranges in `$lookup`
  pipelines. PostgreSQL keeps arrays and string-encoded numbers for BSON
  comparison when filtering ordinary range queries.

- Narrow foreign `$lookup` reads for Boolean keys and arrays of strings,
  Booleans and ObjectIDs, including keys reached through dotted local paths.
  Reuse candidates for a leading literal `$in` in a foreign pipeline and
  retain full reads for unsupported key batches.

- Compare document, array and BSON JavaScript bounds when selecting
  partial indexes, including hinted `$geoNear` queries and explain.
  Apply locale rules to nested string values without changing the source
  filter. Array range queries now compare the whole array and each
  immediate array element of the requested BSON type.

- Preserve nested array matches for numeric child names inside
  `$elemMatch`. Sparse plans distinguish literal names such as `"01"`
  from possible array positions. SQLite, PostgreSQL and MySQL skip
  object-only SQL conditions for numeric positions so matching rows
  reach the BSON matcher.

- Select sparse indexes for `$elemMatch` on indexed arrays and their
  indexed child fields. Track relative paths through nested elements,
  conjunctions and disjunctions. Also recognize `$size`, `$type`, `$mod`
  and direct `$not: { $eq: null }` as evidence that a field exists.

- Accept truthy `$exists` operands in ordinary partial index filters and
  validate `$type`, `$in` and `$all` arguments at creation. SQLite and
  shared SQL can select these indexes for queries that require a present
  field, including `$size`, `$elemMatch`, `$mod` and direct `$ne: null`.
  Preserve matches through empty arrays by avoiding that inference for
  negated null comparisons on dotted paths.

- Fix non-Boolean `$exists` queries that could match every document.
  Apply BSON truth values to simple fields, dotted paths, array positions,
  negation and sparse index selection. Review update and delete filters
  using non-Boolean operands, especially the string `"false"`, which
  selects documents where the field exists.

- Support truthy `$exists` operands in SQLite time-series partial TTL
  indexes. The physical index and cleanup monitor check field presence
  on dotted metadata paths while `listIndexes` retains the supplied value.
  Reject malformed `$type`, `$in` and `$all` operands at index creation
  with MongoDB-compatible error codes.

- Report compact clock and ordinal date errors together in MongoDB
  order for both `YYYYDDD` and `YYYY-DDD`. Distinguish five-digit clocks
  following compact calendar dates from those following week, ordinal
  and hyphenated calendar dates. Cover trailing year tokens in automatic
  date conversion.

- Support automatic `YYYY-DDD` dates in `$dateFromString`, `$toDate` and
  `$convert`. Match MongoDB 8 and 9 for January days, UTC offsets and
  validation details when a date and its colon-separated clock both fail.

- Match MongoDB 8 and 9 validation diagnostics for malformed ISO week
  dates in `$toDate` and automatic `$dateFromString` parsing. Error 121
  now includes the character positions and ordered clock and time zone
  errors from the underlying conversion failure (241).

- Extend local SCRAM privileges for existing roles. `dbAdmin` and
  `dbAdminAnyDatabase` can run `$collStats` and `$listSearchIndexes`
  within their database scope. `clusterMonitor` and `clusterAdmin` can
  inspect database, collection and index statistics across application
  databases. Review these grants before upgrading.

- Limit query validator diagnostics to the first ten considered values
  per predicate. Mark truncated lists, derive type and geometry details
  from the sample and report expected types for empty arrays. Matching
  still checks values beyond the diagnostic limit.

- Distinguish invalid binary data from invalid `$convert` options in
  collection validators. Report hex, Base64, Base64URL, UUID, UTF-8 and
  numeric length errors. Redact encrypted, sensitive and oversized
  binary inputs from conversion diagnostics.

- Report missing digits, trailing characters and range errors for
  string conversions to int, long, double and decimal. Distinguish invalid
  ObjectId lengths from invalid hex digits. Check nested validator errors
  and `$convert` fallback scope while preserving escaped diagnostics.

- Accept single-digit hours, minutes and seconds in automatic date
  conversions. Report malformed clock fields and unexpected time zone
  identifiers at their original byte offsets in validation errors.
  Check conversions and `onError` results against MongoDB 8 and 9.

- Report incomplete compact dates, unexpected digits outside the
  seven-digit calendar range and repeated calendar tokens in automatic
  date conversions. Verify 24 nested conversion errors in collection
  validators against MongoDB 8 and 9.

- Parse compact clocks directly after eight-digit dates in `$toDate`,
  `$convert` and `$dateFromString`. Resolve ambiguous trailing years and
  preserve byte positions in conversion errors nested in validation failures.

- Track `$stdDevPop` and `$stdDevSamp` incrementally in sliding document
  and range windows. Match MongoDB rounding and BSON zero types as rows
  expire. Include standard deviation tests in the backend suites.

- Update sliding `$sum` and `$avg` as rows enter and leave document and
  range windows. Preserve Decimal128 scale, narrow integer sums and
  recover finite results when NaN or infinity leaves the frame.

- Preserve trailing zeros at Decimal128 precision when `$sum` and `$avg`
  combine decimals and doubles. Check exact BSON results in projections,
  groups and windows.

- Improve Decimal128 `$sin`, `$cos` and `$tan` rounding for tiny angles,
  large angles and inputs close to multiples of π/2. Check 90 exact
  reference results and require matching last digits in backend tests.

- Improve Decimal128 rounding for `$asin`, `$acos`, `$atan` and `$atan2`
  near the endpoints and for small ratios. Check 113 exact results
  against MongoDB 8 and 9.

- Improve Decimal128 `$asinh` and `$acosh` rounding near one and for
  large exponents. Check 55 additional results against MongoDB 8 and 9.

- Improve Decimal128 rounding for `$sinh`, `$cosh`, `$tanh` and `$atanh`.
  Preserve precision for tiny arguments and scale large exponentials
  before converting the result to Decimal128. Check 77 reference values
  and require exact last digits in the aggregation tests.

- Round tiny Decimal128 `$asinh` inputs through binary128, including
  subnormal values and signed underflow to zero. Test the transition
  between zero and the least positive binary128 value.

- Improve Decimal128 fractional `$pow` rounding near one and for very
  small results. Cover the logarithm algorithm transition, binary128
  intermediates and subnormal results with 70 MongoDB reference cases.

- Fold `n` before `input` or `output` in bucket selection accumulators,
  preserving error precedence in either BSON field order. Verify fractional
  counts against MongoDB 8 and 9 and retain MongoDB 8 integer checks.

- Reject nonconstant selection counts in `$bucketAuto` even with no
  input. Validate fixed `$bucket` counts using group error codes and
  distinguish absent collections from existing empty collections.

- Preserve pipeline order within each `$bucketAuto` bucket for `$first`,
  `$last`, `$firstN`, `$lastN`, `$push`, `$concatArrays` and `$mergeObjects`.
  Bucket boundaries still follow the grouping key.

- Omit missing computed fields in compound and nested `$group` keys,
  `$replaceRoot` and `$replaceWith`. Preserve explicit nulls and use null
  for missing array elements and single-field group keys.

- Defer field-dependent `$group` keys until an input document arrives.
  This prevents errors from unused `$ifNull` and `$cond` branches while
  preserving syntax checks and constant folding on empty collections.
- Evaluate expressions in array-valued `$group` keys, preserve literal
  arrays and accept Decimal128 and legacy BSON constants without a panic.
  Keep BSON undefined distinct from null and missing fields.
- Include arrays containing null in PostgreSQL, MySQL and MariaDB
  `$in: [null]` filters on plain and dotted paths. Cover indexed null
  and undefined queries before and after updates in the backend tests.

- Preserve embedded NUL bytes in PostgreSQL BSON strings, IDs, arrays,
  nested documents and legacy text types. Handle equality, membership,
  bounded scans and hashed keys. Upgrade all PostgreSQL readers before
  writing these values. See [storage details](docs/reference/supported-commands.md#embedded-nul-in-postgresql).
- Match MongoDB 9.0 display limits for strings, Symbols, JavaScript and
  binary values inside Code with Scope. Format extreme and nonfinite
  doubles, Decimal128, UUIDs, DBPointers and nested scopes in composite
  string conversions.
- Convert arrays and documents containing BSON Symbol, JavaScript,
  Code with Scope, DBPointer, MinKey, MaxKey and undefined to strings.
  Verify scalar Symbol conversions and string operator errors against
  MongoDB 8.0 and 9.0.
- Skip BSON undefined in group and window extrema, including `$minN`
  and `$maxN`. Treat it as a gap in `$fill`, `$locf` and `$linearFill`.
  Drop it in `$unwind` unless `preserveNullAndEmptyArrays` is enabled.
  Verify that `$firstN`, `$lastN` and `$push` retain undefined values.
- Match MongoDB 8.0 required-image behavior for dotted projection inputs
  and predicates on children of whole-object aliases. Document the
  differences with MongoDB 9.0 and compare both versions with
  `bash build.sh test-watch-images`.
- Follow nested output fields and explicit `$$ROOT` and `$$CURRENT`
  field aliases when filtering change streams before required image
  lookup. Cover repeated redaction, chained aliases and nested logical
  predicates on SQLite and PostgreSQL.
- Compare MinKey and MaxKey range bounds across BSON types in query
  filters, including missing fields, arrays and their direct elements.
  Allow change stream filters after `$redact` to reject events early
  using MinKey, MaxKey, Symbol, JavaScript, Code with Scope and DBPointer.
- Support change stream metadata filters using local variables in
  `$let`, `$map`, `$filter` and `$reduce` and date expressions such as
  `$year`, `$dateToString` and `$dateDiff`. Keep required image errors
  when a variable depends on the missing image.
- Filter change stream events before required image lookup errors using
  nested metadata expressions in `$expr`, including string, regex, type,
  conditional, array and arithmetic operators. Defer input-dependent
  expression errors until the field values are available.
- Verify that a pending deployment watch can finish its authorized batch
  after revocation and that the next request is denied. Test resumption
  on SQLite and PostgreSQL and add `bash build.sh test-watch-replica`
  for MongoDB 8 and 9 primary failover comparisons.

- Support scoped `changeStream` grants alongside `find` for local SCRAM
  collection, database and deployment watches. Recheck both permissions
  when explaining or resuming a watch and before each cursor batch.
  Test recovery of writes made between connections on SQLite and PostgreSQL.

- Support local SCRAM `backup`, `restore` and `root` roles on `admin`
  for application databases. Report their supported privileges, including
  inherited grants, and keep setup identity protections in place.

- Support local SCRAM `userAdmin`, `userAdminAnyDatabase` and `dbOwner`
  grants and report their account privileges. Allow all-database
  `usersInfo` listings with the cluster-level `viewUser` action.

- Support delegated creation and deletion of local SCRAM roles,
  incremental privilege and parent changes, and full role replacement
  with `updateRole` and `updateUser`. Check each grant's scope and
  require cross-database revocation authority for replacement.

- Support delegated local SCRAM account creation, deletion, password
  and metadata changes, address restrictions and incremental role
  assignments. Check self-service grants against the authenticated
  database and username, and protect the configured setup identity.

- Support database-scoped `viewUser` and `viewRole` on local SCRAM
  roles. Check every account and role selector against its defining
  database before filtering results. Match usernames and databases
  separately, including usernames containing dots.

- Support scoped `compact`, `validate` and `collMod` grants and database
  grants for `enableProfiler`, `dropDatabase` and `renameCollectionSameDB`.
  Check both namespaces on rename, including replacement permissions,
  and honor collection `find` grants for `dataSize`.

- Support scoped `insert`, `update`, `remove` and `bypassDocumentValidation`
  privileges for local SCRAM roles. Check upserts across the whole update
  batch, require read access for `findAndModify`, and check destination
  actions for `$out` and `$merge` during execution and explain.

- Support collection-scoped creation and removal of collections and
  indexes, plus search index creation, updates and removal on custom
  SCRAM roles. Check `indexStats`, `collStats` and `listSearchIndexes`
  for metadata pipelines and their subsequent cursor batches.

- Support `listIndexes`, `collStats`, `listCollections` and `dbStats` on
  local SCRAM roles. Include collection grants in authorized database
  listings and filter collection names by privilege when both
  `authorizedCollections` and `nameOnly` are true.

- Support scoped `find` privileges on custom SCRAM roles for document
  reads, counts, distinct values, read-only aggregations and read explains.
  Recheck access to every source collection, including nested joins,
  before returning another cursor batch.

- Support collection and database `killAnyCursor` privileges on custom
  SCRAM roles. Apply inherited grants and revocations to open cursors
  without authorizing document reads or crossing transaction boundaries.

- Define custom SCRAM roles on application databases and inherit local
  built-in or custom roles. Preserve database scope for grants, address
  restrictions, reporting and deletion. Only roles defined on `admin`
  can inherit across databases or grant cluster actions.

- Let custom roles on `admin` inherit supported built-in database roles
  across databases. Preserve grants with the same name on different
  databases and remove matching parent links on `dropAllRolesFromDatabase`.

- Support `dropAllRolesFromDatabase` for the local SCRAM setup account.
  Remove assignments to built-in and custom roles defined on the target
  database, retain built-in definitions and count only deleted custom roles.

- Enforce `clientSource` and `serverAddress` rules on custom diagnostic
  roles at local SCRAM login. Check each direct and inherited role
  alongside the user's own restrictions. Report role restriction groups
  through `usersInfo` and `rolesInfo`.

- Support nested diagnostic roles on `admin` with `grantRolesToRole`,
  `revokeRolesFromRole`, `createRole` and `updateRole`. Report direct and
  inherited privileges separately, reject cycles and remove parent links
  when a role is dropped.

- Support `grantPrivilegesToRole` and `revokePrivilegesFromRole` for
  custom diagnostic roles. Validate all actions before changing a role
  and preserve unrelated grants.

- Add local SCRAM `createRole`, `updateRole` and `dropRole` for direct
  cluster privileges on `admin`. Grant `inprog` and `listSessions`
  independently, inspect custom roles and effective privileges, and
  apply updates to existing connections on their next command.

- Select later tied rows for `$bottom` and `$bottomN` in sliding document
  and range windows. When a better candidate displaces a tied row in a
  group or growing window, `$bottomN` now drops the earliest tied row.

- Keep the latest tied values at the cutoff for sliding `$maxN` windows.
  Preserve the selected BSON numeric types and original string spellings
  under case-insensitive collation.

- Preserve the BSON type of tied `$min` and `$max` results in document and
  range windows. Sliding maxima take the last equal value. Reuse candidates
  as windows advance to avoid repeatedly evaluating overlapping rows.

- Support `default: "$$REMOVE"` in `$shift` to remove top-level and nested
  output fields when the target row or value is missing. Reject runtime
  variables in defaults with error 9 while allowing them in `output`.

- Resolve command variables in document and range window bounds inside
  `$lookup`, `$facet` and `$unionWith` during execution and explain.
  A shadowing `$lookup.let` variable makes the bound nonconstant (error 9).

- Support command-level `let` variables inside constant expressions for
  `$setWindowFields` document and range bounds. Validate variable references
  and apply the same bound checks during execution and query planning.

- Bind command and correlated lookup variables in window inputs for
  `$median`, `$percentile`, `$addToSet`, `$concatArrays`, `$setUnion` and
  `$mergeObjects`. Validate constant expressions on empty pipelines and
  accept command-level probability arrays for percentile windows.

- Support Decimal128 inputs and bounds in `$minMaxScaler` windows.
  Preserve the lower bound's BSON type for equal readings. Bind command
  and lookup variables, validate window bounds and report invalid
  expressions on empty pipelines.

- Match MongoDB 8 slope rounding, overflow and sort-key errors in
  `$fill` and `$linearFill`. Bind command and correlated lookup variables
  in `$linearFill` and `$locf` expressions and validate constant inputs
  even on empty pipelines.

- Support date-valued `$derivative` readings. Bind command and correlated
  lookup variables in `$derivative` and `$integral` inputs. Check constant
  inputs on empty pipelines and distinguish invalid units, sort keys and
  readings using MongoDB 8 error codes.

- Bind command and correlated lookup variables in `$expMovingAvg`,
  `$covariancePop` and `$covarianceSamp` inputs. Check moving-average
  weights before folding constant inputs, including on empty collections.

- Match MongoDB 8 intermediate rounding for `$covariancePop` and
  `$covarianceSamp` on integers and doubles in document and range windows.
  The running calculation also removes the array of exact partial sums
  previously stored for each partition.

- Handle repeated BSON `$shift` options without closing the connection.
  Validate offsets, defaults and output syntax before folding the final
  output expression. Preserve literal defaults that begin with `$`.

- Prevent repeated BSON options in selection expressions and accumulators
  from closing the client connection. Match MongoDB 8 operand selection
  and validation for `$firstN`, `$lastN`, `$minN`, `$maxN`, `$top`, `$bottom`,
  `$topN` and `$bottomN`, including repeated sort patterns in groups and windows.

- Match MongoDB 8 option validation for `$median` and `$percentile` in
  projections, groups and windows. Report missing, duplicate, unknown and
  mistyped fields separately and preserve stage-specific error codes for
  non-object arguments.

- Combine hashed lookups with ordinary indexes on explicit array
  positions such as `items.0.code` in `$or` queries. Equality, membership
  and range filters also match numeric object fields.

- Combine numeric `_id` equality and membership with hashed lookups in
  `$or` queries. Match equivalent BSON numbers while preserving large
  integer precision. Shared SQL retains older rows for BSON checks.

- Plan mixed hashed and ordinary index queries with NaN, infinity, and
  Decimal128 range bounds beyond the double range. Preserve array matches
  when separate elements satisfy the two endpoints.

- Combine hashed equality with string and ObjectID ranges in `$or` queries.
  Compare string bytes independently of SQL collation and JSON escaping.
  Recheck BSON types and full values for shared prefixes and array matches.

- Combine hashed equality with numeric and date ranges on ordinary
  secondary indexes in bounded `$or` queries. Preserve matches where
  separate array elements satisfy the lower and upper bounds.

- Combine hashed lookups with ordinary indexes on dotted paths in
  `$or` queries. Preserve equality and `$in` matches through arrays of
  embedded documents and arrays at the end of the indexed path.

- Plan hashed lookups for double and Decimal128 NaN and infinities,
  including compound prefixes and mixed-index `$or` branches. Recheck
  BSON equality to distinguish NaN from zero and similarly spelled strings.

- Support finite numeric equality and mixed `$in` lists on ordinary
  secondary indexes combined with hashed lookups in `$or` queries.
  Preserve matches across BSON numeric types and array elements.

- Combine hashed lookups with ordinary indexes or `_id` in bounded `$or`
  queries on SQLite, PostgreSQL, MySQL and shared SQL backends. Support
  string and ObjectID equality and membership, including array elements.

- Combine different hashed indexes for bounded `$or` queries on SQLite,
  PostgreSQL, MySQL and shared SQL backends. Preserve common predicates
  across branches and return overlapping matches once. Include automatic
  hash lookups in SQLite and PostgreSQL explain plans.

- Report the array path in PostgreSQL hashed index errors (16766), including
  existing schemas after restart. Verify compound index builds and writes
  against MongoDB 8.0.40.

- Plan compound hashed lookups with Symbol, JavaScript, MinKey, MaxKey,
  DBPointer and Code with Scope before the hashed field. Recheck BSON
  equality for mixed `$in` lists and colliding hash values.

- Use hashed indexes for bounded embedded-document equality and membership.
  Include alternate hashes for equal Decimal128 and double values inside
  documents and nested arrays, preserving field order and array positions.

- Backfill missing compound hashed index keys on shared SQL startup,
  including catalogs that already have ordered hash keys. Roll back a
  failed index upgrade and skip completed entries on restart.

- Preserve each branch's prefix and hash together when selecting shared
  SQL candidates for compound hashed indexes. Older rows without combined
  keys remain eligible for the full BSON check.

- Automatically select shared SQL compound hashed indexes for bounded
  `$or` branches. Use `$eq` and `$in` alongside additional field conditions
  for hash candidates on SQLite, PostgreSQL, MySQL and shared SQL storage.
  Recheck branch combinations and collisions against the full BSON filter.

- Archive and close least recently written SQLite time-series buckets when
  the estimated catalog working set exceeds its budget. Report both
  memory-threshold counters in `collStats` and `$collStats` and preserve
  direct and indexed reopening across insert batches.

- Adjust SQLite time-series bucket targets using the page cache budget and
  active bucket count. Report `numBucketsClosedDueToCachePressure` separately
  from ordinary size closures in `collStats` and `$collStats`.

- Support logical visibility for SAP HANA DocStore hash indexes through
  `createIndexes`, `collMod` and `listIndexes`. Scope hidden flags to the
  collection and physical index identities. Live HANA verification is pending.

- Automatically migrate existing ordinary SQL-only secondary unique
  indexes to BSON key enforcement on SQLite and native PostgreSQL.
  A conflict returns E11000 and rolls back that collection's upgrade.
  [Check for conflicts before upgrading](docs/reference/supported-commands.md#unique-b-tree-indexes-on-sqlite-and-native-postgresql).

- Enforce new ordinary secondary unique indexes on SQLite and native
  PostgreSQL using BSON keys. Missing fields conflict with explicit nulls
  and overlapping array elements conflict across documents.
- Fix shared SQL `$out` replacement of indexed collections by comparing
  matching catalog views. Verify `$out`, `renameCollection` with
  `dropTarget`, stale index detection and restart cleanup on MariaDB.

- Preserve Ukrainian word positions in synonym rules, queries and fields
  for `$search` and `$searchMeta`. Inflected forms can match the same
  replacement without increasing phrase distance or counting a match twice.

- Group Ukrainian dictionary forms by word in fuzzy `text` queries.
  Accept any matching lemma for each required word and use the strongest
  similarity per occurrence in both in-memory and disk-backed searches.

- Support nonzero `slop` with named synonyms in local `phrase` queries
  for `$search` and `$searchMeta`. Apply one distance allowance across
  all expanded words, including multiword replacements and transpositions.

- Support wildcard field paths in local `text` and `phrase` queries for
  `$search` and `$searchMeta`. Resolve nested strings through arrays,
  respect index mappings and avoid counting overlapping paths twice.

- Support `phrase` in local `$search`, `$searchMeta` and compound clauses.
  Match exact phrases, alternative queries, repeated words, slop and
  zero-slop synonyms. Keep Ukrainian lemmas at the same position in
  ordinary phrase and text queries.

- Add the `lucene.ukrainian` search analyzer with an embedded Morfologik
  dictionary, Ukrainian stopwords and spelling normalization. Index and
  query text use the same dictionary without an external service.

- Support short compact clocks in automatic date conversions. Match
  MongoDB's four-digit clock adjustment across midnight and UTC offsets,
  seven-digit January dates and validation errors for compact clock
  overflow, fractional suffixes and stray digits.

- Require two digits for minutes and seconds in explicit `$dateFromString`
  formats. Match numeric field diagnostics, handle ISO week field prefixes
  and require a year before the ordinal day. Preserve conversion failures
  in validators and route them through `onError` when supplied.

- Reject second 60 in formatted `$dateFromString` input and honor
  `onError`. Report invalid ISO clock fields, mismatched format literals
  and truncated input. Preserve the order of combined time and date
  errors in collection validator diagnostics.

- Preserve calendar parsing diagnostics through `$toDate`, `$convert` and
  nested expressions. Report invalid ISO calendar days, out-of-range
  month and day digits, and trailing data in formatted calendar dates
  in `$dateFromString` and document validation errors.

- Support booleans, Decimal128 components and more than 4,096 dimensions
  in `$similarityCosine`, `$similarityDotProduct` and `$similarityEuclidean`.
  Match MongoDB 9 argument validation and defer operand evaluation until
  a document reaches the expression.

- Support dotted `$fill` outputs through nested objects and arrays. Check
  conflicting paths separately for method and value outputs. Apply window
  partition ordering, collation and array key validation to fill methods.

- Write dotted `$setWindowFields` outputs into nested objects and arrays,
  preserve original input values for sibling outputs, and reject
  conflicting paths. Preserve nested arrays in computed assignments
  through `$set`, `$addFields` and `$project`.

- Support Decimal128 sort keys and fractional offsets in numeric range
  windows. Fold constant bounds for numeric and date ranges, validate
  exact signed 32-bit time offsets, and match MongoDB error codes for
  reversed bounds, invalid units, sort requirements and date overflow.

- Support constant expressions and exact Decimal128 offsets in document
  windows. Validate signed 32-bit limits, reversed bounds and required
  sorts. Match MongoDB at the minimum offset for sliding accumulators,
  calculus, covariance, median and percentile windows.

- Use the `$shift` default for missing output fields and out-of-partition
  offsets while preserving explicit nulls. Validate constant defaults,
  signed 32-bit offsets including Decimal128, and implicit window bounds.

- Group missing and null window partition keys together, reject array
  keys, and order partitions by collated BSON values. Validate constant
  keys before reading input and replace repeated partition scans with
  a stable sort.

- Apply collation only to sort key values in document sorts and ranked
  accumulators. Keep fields from the same array element together across
  mixed sort directions, numeric ordering, limited reads and index hints.

- Validate Decimal128 group counts exactly for `$firstN`, `$lastN`,
  `$minN`, `$maxN`, `$topN` and `$bottomN`. Accept the full positive
  int64 range and reject fractions lost in double conversion.

- Match group and window operand ordering for `$topN` and `$bottomN`.
  Preserve literal sort patterns, distinguish constant and dynamic count
  errors, and report missing and unknown options for all four top and
  bottom accumulators.

- Match MongoDB 8.0 operand optimization order for `$firstN`, `$lastN`,
  `$minN` and `$maxN` in groups and windows. Check constant group counts
  even on empty input and validate dynamic counts against each group key.

- Validate `$firstN`, `$lastN`, `$minN` and `$maxN` operands in BSON
  field order in projections, groups and windows. Report nested syntax
  errors before later unknown or missing options.

- Validate `$hash` and `$hexHash` options in BSON order and optimize
  `input` before `algorithm`, matching MongoDB even when no documents match.

- Match MongoDB's option validation and constant folding order for
  `$serializeEJSON` and `$deserializeEJSON`, including unused error
  fallbacks and pipelines that match no documents.

- Count distinct collated index tuples per document in profiler
  `keysExamined` totals. Handle bounded scans, overlapping predicates
  on one index and partial index membership across cursor batches.

- Support `returnKey` and index, sort and record ID metadata in locale-aware
  finds. Project the selected index's comparison keys for collated B-tree
  scans, including matching array elements and bounded scans.

- Allow `$jsonSchema` in locale-aware filters. Keep binary string equality
  for `enum` and `uniqueItems` while applying the requested locale to
  neighboring field comparisons and distinct results.

- Allow locale-aware filters to combine string comparisons with BSON
  type checks, modulo and bit tests, geospatial containment and intersection,
  `$comment` and `$sampleRate`. Preserve the original predicate operands.

- Preserve change stream collation across batches and apply it to
  required-image filters. Support locale-aware stages after collection
  and index statistics, search index listings, current operations and
  session listings.

- Allow `$function`, JavaScript `$accumulator` and `$where` with locale-aware
  queries. Apply collation to MongoDB expression arguments and comparisons
  around JavaScript calls while preserving the original values in JavaScript.

- Support locale-aware input pipelines for `$out` and `$merge`. Match
  destination keys using the command collation, check the unique index
  again at execution and preserve immutable keys in matched pipelines.

- Support collation alongside `$search`, `$searchMeta` and `$text` and
  expose search and text scores to locale-aware expressions. Preserve
  analyzer settings and exact search filters. Defer metadata access
  during group key and query expression validation until a document exists.

- Support locale-aware `$rankFusion` and `$scoreFusion` input pipelines.
  Use the branch sort collation for rank ties and apply the command
  collation to score comparisons and combination expressions.

- Apply command collation to `$geoNear` queries and constant expressions
  and to filters accompanying `$near` and `$nearSphere`. Check collation
  and partial index eligibility in both execution and explain.

- Apply aggregation collation to vector prefilters, including nested
  pipelines and PostgreSQL HNSW candidate selection. Support score and
  vector score metadata, `$score`, `$redact`, `$sample` and `$documents`
  in locale-aware pipelines.

- Extend automatic collated index selection to dotted paths, including
  sibling array predicates and shared `$elemMatch` conditions. Select
  sparse and partial indexes when the query proves membership. Check
  partial string bounds using the index locale and numeric ordering.

- Automatically select matching collated B-tree indexes for unhinted
  finds with top-level string predicates or compatible sorts. Filter
  compound and multikey entries before candidate accounting and report
  the selected index in `explain` as `queryPlanner.collatedIndex`.

- Support explicit collated B-tree index hints and locale-aware `find`
  bounds on SQLite, native PostgreSQL, MySQL, MariaDB and shared SQL
  stores. Compare compound and multikey entries in index order, preserve
  source values and validate endpoint collations in find and explain.

- Honor named and key-pattern hints on updates, deletes, `findAndModify`
  and `distinct`. Allow ordinary index hints with locale-aware finds,
  counts and supported aggregation pipelines. Preserve sparse index
  membership in execution and explain, and report missing write indexes
  per statement in batches.

- Apply per-statement collation to unhinted updates and their explain
  results, including pipeline comparisons, positional and filtered array
  updates, set membership, array sorting and `$min`/`$max`.
- Use the requested locale for unhinted `findAndModify` filters, sorting
  and updates, including removal and explain.

- Support per-statement collation for unhinted deletes. Single-delete
  explain reports how many documents the same selector and limit would
  delete without changing the collection.

- Compare partition keys with the aggregation locale in `$densify` and
  `$fill`. Apply the locale to fill expressions and allow `$unwind`,
  `$unset`, `$replaceRoot` and `$replaceWith` in locale-aware pipelines.

- Compare `$bucket` boundaries and defaults using the aggregation locale.
  Keep equivalent values together in `$bucketAuto` and `$sortByCount`,
  including inside `$facet` branches, and preserve original bucket labels.

- Allow built-in string, conversion, arithmetic and array expressions in
  locale-aware reads. Preserve original text and byte offsets during string
  operations and apply collation when comparing or grouping their results.
  Check aggregate command variables for unsupported expressions too.

- Support regex predicates alongside locale-aware comparisons in read
  filters and array projections. Match original text with the supplied
  regex options, including in `$regexMatch`, `$regexFind` and `$regexFindAll`.

- Support locale-aware tailable cursors on capped collections in forward
  natural order. Keep the find locale for filters and computed projections
  on subsequent `getMore` calls, with or without `awaitData`.

- Apply the find locale to computed projections, including constant
  expressions, nested fields and `_id`. Support `$slice`, `$elemMatch` and
  positional array projections while preserving original element values.

- Combine supported `$expr` comparisons with ordinary fields and nested
  logical predicates in locale-aware find, count, distinct and aggregation
  filters. Evaluate find command variables under the same locale.

- Apply the aggregation locale to `$graphLookup` start expressions,
  traversal keys and supported `restrictSearchWithMatch` filters.
  Preserve original documents in both memory and disk traversal.

- Apply the aggregation locale to equality and correlated `$lookup` joins,
  `$unionWith` pipelines and standalone `$expr` predicates in `$match`.
  Scan foreign documents so binary filters cannot discard equivalent keys.

- Use the aggregation locale for set equality, subset checks, union,
  intersection and difference. Allow comparisons inside conditional,
  logical and array expressions and `$let` bindings.

- Compare aggregation expression operands using the requested locale for
  `$cmp`, `$eq`, `$ne`, `$gt`, `$gte`, `$lt`, `$lte`, `$min`, `$max`,
  `$in` and `$indexOfArray`. Preserve original values and array positions.

- Apply aggregation collation to `$setWindowFields` partitions, sort order,
  rank ties and window minima and maxima while preserving original values.

- Group equivalent strings with the requested aggregation locale,
  including nested document and array keys. Preserve original values
  in set accumulators and ranked results. Support locale-aware array
  sorting and selection in `$project`, `$set` and `$addFields`.

- Support locale-aware filters in unhinted `count`, `distinct` and
  `countDocuments()` reads. Preserve original values during locale-aware
  distinct deduplication. Apply locale comparisons to aggregation
  matches and sorts in supported read pipelines.

- Support locale-aware comparisons and sorting for ordinary unhinted
  `find` scans, including numeric ordering, array sort keys, cursor
  continuation and execution statistics. Preserve profiler key counts
  for explicit binary collation.

- Preserve profiler key counts for projected finds and counting
  pipelines that omit index fields. SQLite retains compound key
  fields and checks partial index membership on complete documents.
  Use the actual decoded fields when measuring a storage plan.

- Count logical index keys for overlapping scalar predicates in
  conjunctive groups of unions, including products above the expansion
  limit. Omit ambiguous counts when separate groups can match different
  elements of a shared array path.

- Count logical keys for ordinary compound index scans when filters
  skip leading or middle fields. Check each union branch at its own
  index positions and include unconstrained fields when distinguishing
  array entries.

- Report profiler `keysExamined` for nested `$and` and `$or` products
  above the 1,024-combination expansion limit. Check independent groups
  against the same compound key and count overlapping hits once.

- Count logical keys examined in explicit `min` and `max` ranges on
  ordinary and hashed indexes even when a filter rejects indexed values.
  Evaluate the filter after scanning the interval so hash collisions
  and rejected keys count in the batch that examined them.
  Recognize MySQL JSON v2 range scans in the integration tests.

- Support hinted compound hash lookups across omitted prefix fields on
  SQLite, PostgreSQL, MySQL and MariaDB. Count confirmed logical index
  hits before collision checks and keep automatic selection limited to
  complete prefixes.

- Count shared SQL hash bucket lookups with missing or partially
  specified prefix fields when a hint selects the index. Recheck the
  supplied fields before counting collisions. Keep automatic hash
  selection limited to fully constrained prefixes.

- Count logical keys for confirmed hashed index scans with explicit
  `min` or `max` bounds. Check the full BSON tuple, including descending
  suffixes, and report each cursor batch separately.

- Select visible hash indexes automatically in shared SQL storage for
  fully constrained equality lookups. Report the selected index in
  `explain` and count logical hash hits in the profiler, including
  collisions and candidates rejected by later field checks.

- Count hash bucket hits before additional field checks inside nested
  `$and` clauses when the backend verifies those checks run after the
  lookup. Reject ambiguous repeated prefix or hash constraints.

- Count large compound index unions when some branches omit trailing
  fields. Apply each branch's own prefix to array keys and omit counts
  if combining branches would leave a gap in the index prefix.

- Count mixed ranges and paired field alternatives above the profiler
  expansion limit when independent groups cover a compound index prefix.
  Check each group against the same key and count overlapping hits once.

- Count independent groups of scalar equality, `$eq` and `$in` alternatives
  on a compound index without expanding every combination. Preserve
  per-batch key counts even when the product exceeds 1,024 combinations.

- Count logical keys across independent `$or` groups and branch-specific
  nested unions on one ordinary index. Deduplicate overlapping array keys
  within each cursor batch. Limit expansion to 1,024 generated combinations
  per expansion pass.

- Count overlapping intervals once when a single `$or` on an ordinary
  secondary index appears inside nested `$and` clauses. Apply shared
  prefix constraints to each branch without changing the query.

- Preserve ordinary secondary index counts for repeated conditions on
  a non-indexed field across `$and` branches. Check each condition for
  SQL filtering before reporting a count, regardless of branch order.

- Count ordinary secondary index hits before non-indexed conditions
  nested in `$and` when the backend verifies those checks run after
  storage reads. Preserve separate range endpoints and batch totals.

- Preserve profiler key counts for secondary index bounds and confirmed
  hash lookups when nested `$and` clauses include handler-only expressions,
  schema checks or comments. Keep duplicate hash constraints unmeasured.

- Count logical keys examined by automatic secondary index scans before
  handler-only field checks such as `$size`, including reads, aggregation
  and write batches. Cover automatic hash lookups on SQLite, PostgreSQL,
  MySQL and MariaDB and eligible shared SQL membership scans.

- Preserve profiler key counts when the handler applies a top-level
  expression or schema check after a lookup. Count hinted secondary
  and hashed index hits before additional field conditions when the
  backend confirms those conditions run after the storage read.

- Count the union of logical keys for `$or` branches on one ordinary
  secondary index. Apply shared compound prefix conditions to every
  branch and count overlapping entries only once per document.

- Count logical secondary index keys for two-sided ranges, including
  endpoints in separate `$and` clauses and ranges on distinct leading
  fields of a compound index. Respect `$elemMatch` when intersecting
  bounds on array elements.

- Count sparse and partial secondary index entries in the profiler.
  Distinguish missing fields from explicit nulls in sparse keys and
  check partial index membership before counting a document’s keys.

- Count ordinary secondary index entries for profiled updates, deletes,
  `findAndModify` and aggregation sources. Sum measured write statements
  and report pipeline totals on exhaustion. Omit totals when a source
  cannot be measured.

- Report `keysExamined` for `find` and `getMore` on a confirmed ordinary
  secondary index. Count distinct BSON keys per document for full scans,
  explicit bounds, scalar equality and membership prefixes, and a final
  one-sided range. Preserve zero for misses and omit uncertain counts.

- Resume profiling after another server recreates `system.profile` on
  SQLite and native PostgreSQL. Writers discover the replacement UUID
  and enforce its new limits without a server restart. Verified repeated
  recreation with active writers on SQLite, PostgreSQL, MySQL and MariaDB.

- Guard profiler appends and retention deletes with the UUID of
  `system.profile` on SQLite, PostgreSQL, MySQL, MariaDB and shared SQL
  storage. Pending writes cannot recreate a dropped collection or
  delete records from its replacement.

- Preserve profiler append order across servers using native PostgreSQL,
  MySQL and MariaDB. Serialize record ID assignment in the profile insert
  transaction so overlapping counters cannot evict the newest record.

- Recheck the oldest profiler record before reusing cached byte totals.
  Recount after a second writer appends and evicts records without
  changing the row count. Keep SQLite profile records in append order
  across processes even when timestamp counters overlap.

- Match MongoDB 8.0 profiler system variable behavior. Treat `$$SEARCH_META`
  and `$$REMOVE` as missing. Skip a record when its filter evaluates
  `$$NOW`, `$$CLUSTER_TIME`, `$$USER_ROLES` or `$$JS_SCOPE`. Unselected
  conditional branches leave the record eligible.

- Support dates, type conversions, `$let`, `$map`, `$filter` and `$reduce` in
  profiler expressions. Check variable scope and redacted record paths
  before installing a filter. Scoped filters share the 10 ms per-record
  deadline with regular expressions.

- Support `$cond`, `$switch`, array membership and access, rounding and
  string expressions in profiler filters. Validate field references in
  every branch and evaluate only the selected result on each record.

- Count logical profiler hits for null, binary and multi-value `$in`
  prefixes of compound hashed indexes. Include missing fields for null
  matches and distinguish binary subtypes with identical bytes.

- Count logical profiler hits for compound hashed indexes with numeric
  prefixes. Recheck BSON numeric equality across integer, double and
  Decimal128 representations before counting hash collisions.

- Report logical `keysExamined` for confirmed hashed `$in` lookups across
  multiple buckets. Count each matching index entry once, including
  collisions rejected by BSON comparison.

- Count profiler keys for compound hashed lookups with a fixed prefix and
  an unconstrained suffix. Exclude other prefixes from shared SQL counts
  while retaining hash collisions within the requested prefix.

- Count `keysExamined` for confirmed single-bucket hashed index lookups.
  Include collisions rejected by BSON comparisons and attribute keys to
  the cursor batch that read them.

- Report `keysExamined` for confirmed single-key `_id` lookups and
  mixed write batches. Include foreign reads in measured aggregation
  batches and report cumulative `execStats.totalKeysExamined` at exhaustion.

- Support regular expressions on profiler fields, including dotted paths,
  negation and array membership. Reuse compiled patterns across operations
  and bound matching time and backtracking.

- Compare profiler counters with `$expr`, sample matching operations with
  `$sampleRate` and support `$nor`, `$not`, `$ne`, `$nin`, `$exists: false`,
  `$mod` and `$size`. Reject unknown profile fields and malformed branches
  before replacing the active filter.

- Enforce both BSON byte and document limits on `system.profile`.
  Evict the oldest records first and skip individual records too large
  for the cap. Cover SQLite, PostgreSQL, MySQL, MariaDB, DuckDB and Turso.

- Profile collection statements in explicit transactions, including
  cursor continuations. Preserve redacted statement metrics after commit
  or rollback and support filtering by transaction flags and number.

- Include foreign reads in the final aggregation profiler record. The
  `execStats` document reports cumulative input and output counts, collection
  scans and distinct index names across batches. The primary collection
  keeps its own `planSummary`.

- Preserve the selected index patterns for profiled `$or` key projections
  across cursor batches. Report distinct scan plans in write batches in
  the order statements use them.

- Profile fast counts, collection scans and index key patterns with `planSummary`.
  Preserve the source plan for cursor batches and capture SQLite index
  usage after the first read, including write target scans.

- Profile command failures with filterable wire error codes and names.
  Redact error messages and retain the cursor ID for failed getMore batches.

- Count tailable cursor polls and change journal reads in profiler
  `docsExamined`. Serialize concurrent polls on each tailable cursor.

- Profile documents examined when selecting update, delete and
  `findAndModify` targets. Accumulate scans across batches of statements
  and exclude work already satisfied by retry history.

- Profile aggregation input documents per batch, including foreign reads
  and native pgvector HNSW candidates rejected by filters. Support
  `docsExamined` filters on aggregation records.

- Profile documents examined by ordinary find batches, count and distinct.
  Report index names when the storage backend supplies them. A batch that
  reads ahead at its byte limit counts the document once.

- Verify oldest-first profiler eviction at a custom document limit on
  SQLite and PostgreSQL. Test rejection of uncapped profile collections.

- Allow local database administrators to summarize `system.profile` with
  read-only aggregation pipelines and driver `countDocuments` calls.
  Check the grant again on each cursor batch.

- Profile `findAndModify` matches, modifications, upserts and removals.
  Unchanged matches count toward `nMatched` alone.

- Record write counts, cursor IDs, batch sizes and cursor exhaustion in
  `system.profile`. Level 1 filters can select operations by these fields.

- Add database profiling levels, slow operation sampling and per-database
  filters. Store operation timings in capped `system.profile` collections
  without query bodies. Review existing local `dbAdmin` and
  `dbAdminAnyDatabase` grants before upgrading. These roles can now
  configure profiling, inspect profile entries and drop disabled profiles.

- Support local SCRAM `dbAdmin` and `dbAdminAnyDatabase` grants for
  collection and index maintenance, statistics, validation, compaction
  and database removal. They grant no document reads or CRUD writes.
  Combined with write access, they allow validation bypass on the
  destination database, including for `$out` and `$merge`.

- Grant `getLog` on `admin` to local SCRAM `clusterMonitor` and
  `clusterAdmin` accounts. Review existing grants before upgrading.
  These users can see startup warnings, event timing, severity and
  selected server event names. Other global log messages are redacted.

- Abort explicit PostgreSQL transactions with `WriteConflict` (112) if
  another connection changed the collection catalog after the snapshot
  and before an insert or update. The conflict rolls back earlier writes.
  Retrying the transaction checks the committed validator.

- Recheck collection validation settings inside insert and update
  transactions on SQLite, native PostgreSQL, MySQL, MariaDB and shared
  SQL storage. A rule installed after the initial check can now reject
  the write. Preserve authorized bypass, moderate validation and the
  original decision for unchanged rules.

- Persist collection validators on MySQL and MariaDB. Apply `create` and
  `collMod` settings to write checks, expose them through `listCollections`
  and commit TTL and validator changes together. Preserve both capped
  collection limits when reading the catalog.

- Match MongoDB's `$dateFromString` conversion errors for empty input
  and conflicting time zones. Distinguish numeric offsets from named
  zones in error 121, including dates parsed with `%z`.

- Evaluate `$expr` validators against the actual document so valid field
  references pass and errors report the correct operand type. Match
  MongoDB's nested error 121 details for array, set, string and numeric
  failures, including `$range` arguments and `$arrayElemAt` indexes.

- Grant `killAnyCursor` to local SCRAM `hostManager` and `clusterAdmin`
  on `admin`. Review existing assignments before upgrading. These roles
  can now close other users' cursors within the original namespace and
  transaction scope. Cursor reads still require ownership.

- Grant `killAnySession` to local SCRAM `hostManager` and `clusterAdmin`
  on `admin`. Review existing assignments before upgrading because both
  roles can now end other users' sessions. Reject delegated session
  patterns containing audit identities without `impersonate`.

- Add local SCRAM `clusterManager` access to session listing, default
  concerns and replica set inspection. Existing `clusterMonitor` and
  `clusterAdmin` grants now include server diagnostics. Review these
  assignments before upgrading. Merge overlapping cluster privileges.

- Support the `admin.clusterAdmin` built-in role for local SCRAM
  operation and session listing, operation cancellation and database
  listing. Report the four supported actions in privilege queries.

- Let native PostgreSQL use visible indexes on unrelated fields while
  another index is hidden. Apply the same planning rules to reads and
  explain, including mixed `$and` and `$or` filters.

- Use persisted BSON key fingerprints to narrow uniqueness checks on
  MySQL and MariaDB for new ordinary unique indexes and staged
  conversions. Compare complete candidate keys and keep the scan
  fallback for older indexes.

- Fix MySQL and MariaDB error 1170 when upgrading legacy collections
  with compound indexes on `_id`. Rebuild affected indexes in the same
  table alteration and retain their names, field order and directions.

- Support long secondary keys on MySQL and MariaDB. Index bounded
  prefixes and compare full BSON keys for ordinary unique indexes,
  including compound and multikey indexes. Recreating indexes widens
  unused legacy generated columns.

- Support large document IDs on MySQL and MariaDB, including duplicate
  reports with an 8 MiB first ID. Check complete IDs under the collection
  lock when their indexed prefixes match. Normalize escaped IDs when
  updating and deleting documents.

- Support staged unique index conversion on MySQL and MariaDB, including
  `prepareUnique`, cancellation, dry runs and duplicate reports. Preserve
  partial filters on ordinary B-trees and enforce partial and locale-aware
  uniqueness on direct builds and converted indexes.

- Filter multikey candidates for sparse uniqueness on MySQL and MariaDB
  using a fingerprint for every distinct key. New indexes keep scalar
  lookups indexed and check packed array fingerprints in SQL before
  fetching documents for BSON comparison.

- Support large `_id` values on native PostgreSQL, including owners of
  prepared and unique keys and conflict reports with an 8 MiB first ID.
  Collections with large IDs switch to a hash exclusion constraint that
  checks full values for equality. Secondary B-tree size limits remain.

- Preserve document order within native PostgreSQL `collMod` conflict
  groups across updates and physical table rewrites. Older collections
  acquire stable record numbers when preparing a unique index or reopening
  a collection with an existing prepared index.

- Automatically rebuild versioned collation keys on native PostgreSQL
  when comparison rules change. A new unique constraint conflict rolls
  back the collection's rebuilds. Prepared indexes retain conflicts for
  inspection with `collMod`.

- Support locale-aware uniqueness on native PostgreSQL for direct builds
  and staged conversion of ordinary, sparse and partial B-tree indexes.
  Recreate older binary-enforced indexes to apply their stored locale.
- Enforce partial unique B-tree indexes on native PostgreSQL.
  Direct builds, staged conversion and competing updates check
  only matching documents. Recreate older partial unique indexes to remove
  their collection-wide constraint.

- Stage, cancel, check and finalize unique B-tree indexes on native
  PostgreSQL with `collMod`. Support ordinary and sparse multikey indexes
  with simple collation, serialize competing writes, and report successful
  changes on expanded change streams.

- Check legacy shared SQL unique indexes with `collMod` and `dryRun`.
  Run `collMod` with `index.unique: true` to recheck and upgrade in one
  transaction. Conflicts report the affected IDs and preserve the old
  constraint.

- Enforce BSON key uniqueness on new ordinary shared SQL indexes. Direct
  builds now check array elements, missing and null keys, and equivalent
  numeric values while preserving leading-field lookups. Rebuild legacy
  scalar unique indexes to adopt the new comparisons.

- Apply locale-aware uniqueness on shared SQL for direct builds and staged
  conversion, including sparse and partial B-tree indexes. Rebuild stored
  comparison keys on version changes and roll back a conflicting rebuild.
  Recreate older binary-only unique indexes to enable their stored locale.

- Automatically select visible partial B-tree indexes on shared SQL when
  the query constrains the leading key and implies the filter. Recheck
  the index definition at execution to avoid losing matches after a
  concurrent index replacement.

- Support explicit partial B-tree hints on shared SQL with simple collation.
  Apply membership before bounds, skip and limit. Older indexes without
  stored keys evaluate the filter during the scan.

- Enforce partial unique B-tree indexes on shared SQL with simple collation.
  Direct builds, staged conversion and updates check only matching records.
  Rebuild older partial unique indexes to replace collection-wide constraints.

- Bound the sort buffer for shared SQL unique index checks. Large sets of
  potential duplicates now use temporary storage and preserve index order
  and record order within each group.

## [v1.138.0](https://github.com/wekan/FerretDB/releases/tag/v1.138.0) (2026-12-21)

### Fixed 🐛

- Check native integer bounds for `$dateFromParts` hour and minute values, and
  escape untrusted field names and `$dateTrunc` bin sizes in error messages.
  Add coverage for quote escaping and NaN payload conversion by @xet7. Thanks
  to xet7.

## [v1.137.0](https://github.com/wekan/FerretDB/releases/tag/v1.137.0) (2026-12-21)

### Fixed 🐛

- Accept the top-level `readConcern` option on insert, update, delete and
  find-and-modify write commands instead of reporting it as an unknown field.
  This restores OAuth and OIDC pending-credential writes for MongoDB drivers
  that include read concerns on CRUD commands. Tests cover all four write
  command parameter parsers with the causal
  `readConcern.afterClusterTime` timestamp by @xet7. Thanks to Alishara and
  xet7.

## [v1.136.0](https://github.com/wekan/FerretDB/releases/tag/v1.136.0) (2026-12-17)

- Support `collMod` preparation, cancellation, dry runs and unique conversion
  on shared SQL for ordinary and sparse B-tree indexes. Report duplicate
  owners in index order. Test replacement, find-and-modify, upsert and
  multikey updates during preparation on SQLite, Turso and DuckDB.

- Compare Japanese prolonged vowels and apply Indic script priorities
  in SQLite unique indexes and partial filters. Rebuild persisted
  collation keys once on upgrade.

- Compare mixed-script SQLite index ranges using locale-specific script
  priorities, including Japanese, Korean, Arabic, Cyrillic and Greek.
  Preserve shared prefixes, combining marks and equivalent enclosed letters.
  Rebuild persisted collation keys once on upgrade.

- Support Austrian German phonebook, Chinese stroke and Traditional Chinese
  pinyin comparisons for SQLite unique indexes and partial filters. Compare
  Han before Latin letters in Chinese ranges, including after shared prefixes.
  Rebuild persisted collation keys once on upgrade.

- Wait up to one minute for the documentation artifact to appear before deploying GitHub Pages.

- Support German phonebook and traditional Finnish comparisons in SQLite
  collated indexes. Align Arabic hamza and vowel comparisons, Japanese
  fourth-level kana distinctions and case weights for letter expansions
  with MongoDB. Rebuild persisted collation keys on upgrade.

- Normalize SQLite index strings before computing locale weights so newer
  canonical equivalents compare equally. Rebuild affected keys once and
  test migration from Unicode 15 to 17 with actual SQLite databases.

- Version SQLite collation keys and partial index membership. Rebuild stale
  indexes at startup, retain prepared conflicts for review and roll back
  the collection upgrade when new comparisons violate finalized uniqueness.

- Support case levels, shifted spaces and strengths 4 and 5 for SQLite
  unique indexes and partial filter comparisons. Preserve numeric run
  boundaries across shifted spaces and canonical equivalence at strength 5.

- Apply the same collation to SQLite partial B-tree membership and unique
  keys. Check locale-aware comparisons during index creation, staged
  conversion and updates that enter or leave the filter.

- Support collated sparse B-tree indexes on SQLite during creation and
  staged unique conversion. Exclude documents missing every indexed path
  and check explicit nulls and locale-equivalent strings for conflicts.

- Compare SQLite unique B-tree keys by locale during direct creation,
  staged conversion and writes. Support strengths 1–3 and numeric ordering
  for compound keys, multikey arrays and embedded string values.

- Build physical partial B-tree indexes on SQLite. Honor `find` hints by
  name and key pattern, including bounded scans. Use partial indexes
  automatically when the query implies the filter and constrains the
  leading key. Reject unsupported partial predicates at index creation.

- Enforce SQLite partial unique B-tree indexes on matching documents during
  creation, staged `collMod` conversion and writes. Updates that leave the
  filter free their keys, and updates entering it check for conflicts.

- Include previous index and collection options in expanded `collMod`
  change events on SQLite and native PostgreSQL. Record TTL values as
  BSON int64 and replay no-op visibility changes. SQLite also reports
  staged uniqueness transitions and rejects combined `prepareUnique` edits.

- Return the conflicting IDs that fit within the 8 MiB BSON limit on
  SQLite `collMod` unique conversion errors. Order conflicts by index key
  direction and record order. Keep the first ID even if it exceeds the limit. Both dry runs and final conversion report error
  359 while conflicts remain.

- Support staged unique index conversion on ordinary SQLite collections.
  `collMod` with `prepareUnique` blocks new conflicts without rejecting
  existing duplicates. Check conflicts with `dryRun`, resolve the reported
  document IDs, then apply `unique: true`. Preserve prepared and converted
  constraints across restarts. Reset index usage on actual transitions.

- Add `collMod` visibility edits for SAP HANA DocStore text indexes by
  name or key pattern. Preserve text weights and language settings.
  Added local catalog tests and extended the optional live lifecycle test.
  Live HANA verification is pending.

- Support `collMod` index visibility on ordinary MySQL collections,
  including combined TTL edits. Exclude hidden indexes from query and
  explain plans while keeping other indexes usable. Reset the Performance
  Schema fetch baseline on visibility changes. Verified on MySQL 8.4.13
  and MariaDB 13.1.2.

- Support `collMod` visibility changes on ordinary native PostgreSQL
  collections. Update the index scan baseline and change journal in the
  same transaction as the catalog. Query and explain use a scan while
  any index is hidden. Uniqueness checks remain active.

- Support `collMod` visibility changes on ordinary shared SQL collections.
  Keep ordinary, sparse and hashed keys up to date while hidden and
  repair older catalogs that exposed hidden indexes to the planner.
  Verified on Turso and DuckDB.

- Support `collMod` index visibility on ordinary SQLite collections by name or
  key pattern, including atomic TTL changes. Exclude hidden indexes from
  query plans and hints while keeping uniqueness checks active. Reset
  `$indexStats` on visibility transitions and preserve counts on no-ops.

- Support `$facet`, `$sample`, `$redact` and `$setWindowFields` on local
  SCRAM session and operation listings. Check every facet branch before
  executing it and preserve the caller's visibility restrictions.

- Allow local SCRAM users with `clusterMonitor` on admin to inspect
  other users' operations through `inprog`. Support legacy `$ownOps`
  and recheck cross-user aggregation cursors on each batch. Grant
  cross-user interruption separately through `hostManager` and `killop`.

- Support the `listSessions` cluster privilege through the admin
  `clusterMonitor` role for local SCRAM accounts. Allow selected users
  or all users in `$listLocalSessions` and `$listSessions`, keep the
  default caller scope and recheck privileges for each cursor batch.

- Preserve SQLite commit history when dropping a database. Include hidden
  files in recovery and session expiry, and reject transactions when the
  commit history scan fails. Test reopening, recreation and recovery from
  an older SQLite snapshot.

- Coordinate file-backed SQLite transaction commits across FerretDB
  processes sharing the same database directory. Recheck session numbers
  under a SQLite lock before committing, roll back duplicate and stale
  writes across files and report lock contention as a write conflict.

- Recover file-backed SQLite write commits after a restart or session loss.
  Store the latest number and durability request in the same transaction
  as the changes. Check visible databases for stale and duplicate starts,
  roll back on marker failure and expire inactive session records.

- Recover native PostgreSQL commits after lost replies or loss of the
  in-memory session. Store the latest committed number and durability
  request per user and session in the same transaction as the writes.
  Reject stale or duplicate transaction starts and expire inactive
  records during session catalog refresh.

- Label commit and abort requests for a transaction number above the live
  session history with `TransientTransactionError`. Let a newer retryable
  write roll back an unfinished transaction on the same session before
  waiting for write access. Reject stale finish requests with
  `TransactionTooOld`.

- Return `NoSuchTransaction` (251) with `TransientTransactionError` on
  statements that continue an unrecorded transaction. Preserve the active
  transaction and keep uncertain commit outcomes separate.

- Discard affected file-backed SQLite connections after transaction
  completion reports a disk-full or I/O error. Test database integrity and
  subsequent writes after a journal failure, and preserve in-memory data
  when a transaction exceeds the page limit.

- Distinguish SQLite disk-full failures before commit from uncertain
  storage errors during commit. Return `OutOfDiskSpace` (14031) for a
  pre-commit capacity failure and preserve the result on a commit retry.
  Cover both SQLite drivers with page-limit and journal deletion failures.

- Report SQLite and PostgreSQL commit-time constraint rejections and
  explicit PostgreSQL commit rollbacks as `OperationFailed` (96) without
  retry labels. Remember the rejection for repeat commits in the same
  live session without exposing backend details.

- Cancel pending transaction durability checks when the request, session
  or transaction ends. Recheck cancellation before submitting the commit.
  Preserve the storage outcome for retries after submission. Verify a
  lost durable commit reply with a live PostgreSQL server.

- Wrap SAP HANA DocStore insert, update and delete batches in a SQL
  transaction. Check cancellation while preparing native SQL batches and
  processing shared SQL rows. Cover interrupted bulk deletes with TTL
  rechecks and rollback of earlier deletions.

- Stop canceled insert, update and delete batches before later statements,
  including unordered batches. Skip per-document retries of a failed bulk
  insert after cancellation and check buffered matches before updating.

- Cancel queued and running serialized writes when their logical session
  ends. Recheck the session after acquiring the write lock so a terminated
  request cannot resume when a competing transaction finishes. Keep the
  waiting session active while an idle transaction expires.

- Interrupt active `find`, `aggregate`, `count` and `distinct` reads when
  their logical session ends. Preserve error 11601 when cursor cleanup
  races with cancellation of the first batch.

- Match `killAllSessionsByPattern` by `uid` first and then `lsid`,
  independently of BSON field order. Validate `users` and `roles` without
  widening a targeted request. An empty pattern matches all sessions.

- Restrict `killAllSessions`, `killAllSessionsByPattern`, server diagnostics,
  replica set inspection and monitoring controls to the local SCRAM setup
  account. Data users retain `killSessions` for their own sessions.

- Require local SCRAM write grants for search index creation, updates and
  removal. Check read access to the namespace named by `dataSize`. Reserve
  `compact` and `validate` for the setup user under local authentication.

- Honor `renameCollectionSameDB` for local SCRAM users with `readWrite`
  or `readWriteAnyDatabase`. Check both namespaces before replacing a target.

- Check protected collections in local SCRAM aggregation sources and
  explain plans, including nested branches. Verify read revocation on
  open aggregation cursors.

- Bind cursors, operation diagnostics and interruption to the local SCRAM
  account ID. Recreating a user with the same name and authentication
  database no longer transfers ownership of existing cursors or operations.

- Support admin-scoped `readAnyDatabase` and `readWriteAnyDatabase`
  for local SCRAM accounts. Include inherited database listing privileges
  in role and user reports and apply revocations to existing connections.

- Stop transactional insert and update batches at the first write error,
  including unordered batches. Preserve the failing operation index and
  avoid retrying a failed insert inside the aborted transaction. Verify
  snapshot rollback and validator changes between transactions.

- Return double NaN for Decimal128 logarithms with a NaN operand and
  validate the other operand of `$log`. Include invalid values in domain
  errors and verify nested error 121 details for logarithms, `$sqrt`
  and `$abs`.

- Bind value-form `$elemMatch` comparisons to the selected array element
  in queries, projections and validators. Preserve nested arrays in error
  121 and explain why an empty `$all` never matches.

- Include `$geoWithin` and `$geoIntersects` diagnostics in validation
  error 121. Distinguish missing fields, invalid geometry and spatial
  mismatches, including matches rejected by `$not`.

- Match BSON symbols as text in regular expression queries and validators,
  including array elements. Report the expected BSON types in error 121
  when a regex has no compatible candidate.

- Return MongoDB error names in command replies and nested validation
  exceptions. Use `Location<number>` for unregistered assertion codes.
  Cover division, integer and decimal modulo, and conversion failures.

- Bound complete write replies including upsert IDs, mixed errors and
  session metadata. Preserve earlier results when an upsert encounters a
  duplicate key and continue unordered updates outside transactions.

- Count field operators in their enclosing implicit `$and` for error 121.
  Preserve nested logical array indexes and keep `$options` with `$regex`.

- Preserve explicitly indexed arrays in error 121 and report numeric
  document fields alongside array slots in traversal order.

- Preserve `$expr` evaluation errors in validation error 121 under `$nor`,
  including nested negations. Keep original clause indexes and omit skipped
  expressions.

- Report simultaneous `$jsonSchema` failures in MongoDB 8.0 keyword order,
  including nested constraints and overlapping property restrictions.

- Report array and property counts in validation error 121. Omit object
  contents from property count errors, give string length failures a
  specific reason and omit disabled exclusivity flags from numeric bounds.

- Include the first repeated array item in `uniqueItems` validation
  failures. Preserve the repeated value's BSON type and field order.
  Verify nested numeric equality and array ordering for `enum` and
  `uniqueItems`.

- Correct `$jsonSchema` numeric matching in queries and collection validators.
  Use 15 significant decimal digits for double operands of `multipleOf`,
  preserve integer and Decimal128 precision, and handle NaN range bounds.

- Combine index TTL changes and collection validation in one atomic
  `collMod` on SQLite, native PostgreSQL and the shared SQL store. SQLite
  and native PostgreSQL can also change the image policy and report all
  requested options in one expanded change-stream event.

- Change collection validation and change-stream image settings atomically
  in one `collMod` on SQLite and native PostgreSQL. Expanded streams report
  one `modify` event with the previous collection settings, including on resume.

- Bound validation error details across insert and update batches.
  Preserve operation indexes and error codes when dropping oversized
  details, and retain rejected document IDs while space remains.

- Include the original `$expr` and `$sampleRate` results in validation
  error 121. Distinguish missing results from BSON null and report
  expression evaluation failures without running the expression again.

- Include array, modulo and bitwise predicate failures in error 121.
  Report distinct BSON types for multikey type checks and distinguish
  incompatible values from a failed numeric or bitwise condition.

- Report query validator failures in error 121 for comparisons, membership,
  existence, type, regex and logical predicates. Include clause indexes,
  field values and nested `$jsonSchema` failures where available.

- Include failed property and schema dependencies, matching regular
  expressions, and unexpected field names in validation error 121 for
  `dependencies`, `patternProperties` and `additionalProperties`.

- Report failed schema branches and array positions in error 121 for
  `allOf`, `anyOf`, `oneOf`, `not`, `items` and `additionalItems`. Include
  matching branch indexes when several alternatives satisfy `oneOf`.

- Include the rejected document ID and common `$jsonSchema` failures in
  validation error 121. Preserve the failing operation index in update
  batches and continue unordered updates after a validation failure.

- Refresh collection validation rules shared by SQLite or native PostgreSQL
  instances. After one instance commits a `collMod` change, another can
  enforce and list the updated settings without restarting.

- Include validator settings in expanded SQLite and PostgreSQL change
  streams. Report the changed options and previous collection settings
  for validation changes made with `collMod`, including on resume.

- Persist ordinary collection validators for SQLite, PostgreSQL and the
  shared SQL store. Support `create`, `collMod`, `listCollections`, strict,
  moderate and off levels, error and warn actions, and authorized bypass.
  Check inserts, updates, upserts, `findAndModify`, `$merge` and staged
  `$out` writes. Return code 121 for rejected documents.

- Support `$jsonSchema` predicates in queries and aggregation `$match`.
  Check BSON types, nested properties, dependencies, arrays, strings,
  numeric bounds, enums and logical combinations. Validate malformed
  schemas before scanning for matches.

- Reject unauthorized `bypassDocumentValidation` requests for CRUD writes,
  `$out` and `$merge` under local SCRAM. Apply the same checks to explain
  requests and require write access for explained CRUD writes.

- Restrict local SCRAM database listings, size totals and statistics to
  granted databases. Require `admin` for `listDatabases` and skip statistics
  when filtering name-only results. Validate database and collection
  authorization options.

- Allow local SCRAM users to inspect their own account with `usersInfo`.
  Check every selector against the authenticated identity before filtering.
  Keep account listings and other users' records restricted to the setup user.

- Store and replace local user `customData` documents. Support
  `showCustomData` and apply `usersInfo` filters to visible fields after
  selecting accounts. Reject filtered privilege and restriction requests.

- Store per-user `clientSource` and `serverAddress` restrictions in
  `createUser` and `updateUser`. Check IPv4 and IPv6 addresses and CIDR
  ranges at local SCRAM login and expose rules on explicit `usersInfo`
  requests. Existing sessions stay connected.

- Report MongoDB 8.0 read and readWrite privilege metadata through
  `rolesInfo`, exact `usersInfo` queries and `connectionStatus`. Combine
  overlapping grants in `asUserFragment` and report empty inherited
  restriction lists. Local enforcement remains partial.

- Support `rolesInfo` for local read and readWrite roles. Account holders
  can inspect their own grants. The setup user can list supported built-ins
  and query roles across databases.

- Store local SCRAM read and readWrite grants, support grantRolesToUser and
  revokeRolesFromUser, and expose assignments in connectionStatus and
  `$$USER_ROLES`. Check database access for ordinary reads and writes and
  aggregation output destinations. Authorization is partial. Before upgrading
  with experimental authentication enabled, retain the trusted setup account
  and assign roles to users whose empty grants would now deny data access.

- Match MongoDB 8.0 local `$merge` batch sizes for replacements, inserts,
  modifier updates and matched pipelines. Count per-document bindings
  once and exclude the match filter and command variables.
- Report PostgreSQL unique-index conflicts during updates as duplicate
  key errors (11000). Within a merge batch these take precedence over a
  missing target match (13113).

- Validate aggregate write concerns before running the pipeline and
  report unsatisfied acknowledgments after local `$out` or `$merge` writes.
  Preserve both errors when a merge also fails on a duplicate key.
  Advance the local operation clock when publishing output or applying
  merge operations, including successful operations before a later failure.

- Parse transaction write concerns with the CRUD and catalog parser.
  Report single-member acknowledgment errors after commit or abort and
  preserve the local outcome on retry. Honor numeric commit durability
  flags and accept unacknowledged finish commands on the wire.

- Validate write concerns on collection, database and index changes.
  Report unsatisfied acknowledgments after local changes, including
  command errors for database drops. Accept driver read preferences
  when changing collection options or index expiration with collMod.

- Validate CRUD write concerns before mutation and report unsatisfied
  single-member acknowledgments in writeConcernError after execution.
  Suppress OP_MSG replies to unacknowledged writes so the next command
  on the same connection receives its own response.

- Replay successful retryable writes in active sessions with the legacy
  oplog enabled. Preserve findAndModify results, report retried statement
  IDs, link oplog entries across batches and return error 225 for stale
  transaction numbers. Report upsert indexes by input position.

- Release the findAndModify reader before updating or upserting on
  single-connection stores to avoid waiting on the same connection.

- Record authenticated retryable write sessions, transaction numbers and
  statement IDs in the legacy oplog. Link records within each request and
  preserve input statement numbers through partial batch failures.
  Validate statement options and reject retryable multi-updates and
  unrestricted deletes.

- Group native PostgreSQL transaction writes in applyOps records with
  collection UUIDs, authenticated session IDs and transaction numbers.
  Link large transactions using partialTxn, prevOpTime and a final count.
  All records become visible with the data at commit.

- Group nontransactional batch inserts and deletes in admin.$cmd applyOps
  records for collections with UUIDs. Include insert identifiers, split
  oversized batches and keep single operations as direct records.

- Commit native PostgreSQL transaction writes and legacy oplog records
  atomically across databases. Roll back on append errors and notify
  tailing clients after commit. SQLite keeps read-only transactions
  when the legacy oplog is enabled.
- Exercise the legacy oplog in the default test suite and match MongoDB
  field order for insert and delete records.

- Support read-only transactions with the legacy oplog enabled on SQLite
  and native PostgreSQL. Reject writes before they can change data.
- Reject future afterClusterTime values on the single-member replica set
  and recognize timestamps from writes, change streams and $$CLUSTER_TIME.
  Keep standalone causal waits and timeouts.

- Validate read concern provenance and apply the outer read concern to
  explain commands. Match nested BSON type checks and null handling for
  find, count, distinct and aggregate.

- Enforce read concern levels for count, catalog and statistics commands
  and pipelines that watch changes or write results. Reject duplicate fields
  in readConcern and afterOpTime with MongoDB error 40413.

- Validate read concern fields, levels, timestamps and conflicting options
  for find, aggregate, distinct, count and transaction starts. Reject
  unavailable historical and replication reads before accessing current data.

- Keep find and aggregate cursors alive between batches after a causal
  read with maxTimeMS. Deduct the initial wait from the execution budget
  and return operationTime on ordinary session getMore replies.

- Return operationTime for ordinary session reads and writes. Honor
  afterClusterTime on find, aggregate, count and distinct outside transactions.
  Support maxTimeMS on distinct and enforce deadlines during causal waits.

- Return a local operationTime after successful transaction commits on
  SQLite and native PostgreSQL. Wait for afterClusterTime before opening
  a transaction snapshot, including when a driver starts with a write.
  Honor maxTimeMS while waiting and leave other sessions free to commit.

- Report SQLite lock contention as WriteConflict (112) with
  TransientTransactionError when starting, writing or committing an
  explicit transaction. Drivers can restart on a fresh snapshot after
  a busy commit or a stale WAL snapshot.

- Preserve PostgreSQL write conflicts during transactional collection
  creation. An insert that hits a deadlock now returns the retryable
  error immediately. Live tests verify rollback and retry through
  create, insert, update with upsert and findAndModify with upsert.

- Return WriteConflict (112) with TransientTransactionError for native
  PostgreSQL serialization failures and deadlocks during transactional
  data writes and commit. Test automatic driver retries and lost commit
  replies against a live PostgreSQL server.

- Return TransactionCommitted (256) when a client continues or aborts a
  committed transaction. Repeating the commit still succeeds.
- Preserve an uncertain native PostgreSQL commit outcome when the connection
  fails while awaiting confirmation. Commit retries on the same live session
  return a retryable error without executing the transaction again.

- Read capped collections in SQLite and native PostgreSQL transactions
  with local or majority read concern. Apply snapshot restrictions to
  foreign collections in nested aggregation pipelines too. SQLite also
  supports transactional reads of time-series measurements.
- Fix PostgreSQL cursor failures when a pooled connection switches between
  capped and ordinary collections in successive transactions.

- Allow SQLite transactions to create a database with their first collection,
  including after a read of the missing database. Other sessions see the
  database only after commit. Aborted writes remain invisible across restarts.

- Read missing databases as empty in SQLite and native PostgreSQL
  transactions. SQLite keeps a file-free empty snapshot. PostgreSQL creates
  schemas and catalogs with the first collection inside the transaction
  and publishes them only after commit.

- Support transactions across existing FerretDB databases on one native
  PostgreSQL connection. Keep collection registrations separate by schema
  and publish them together after commit. Verify cursor continuation across
  database switches and rollback of all writes after a duplicate key.

- Support explicit collection creation, first inserts and upserts in a
  native PostgreSQL transaction within one existing database. Publish
  pending collection metadata only after commit. Verify rollback, unique
  indexes, change events and creation of two collections by upsert on
  PostgreSQL and SQLite.

- Create ordinary SQLite collections within an existing database transaction
  through `create`, insert or upsert. Keep new tables, metadata, indexes and
  change events private until commit and discard them on rollback.

- Support transactional reads, deletes and non-upserting updates against
  missing collections in an existing SQLite or PostgreSQL database. Avoid
  creating a collection on a no-match update. Accept transaction fields on
  `distinct` and verify that it sees uncommitted writes in the same session.

- Support `j: true` or `fsync: true` on disk-backed SQLite transaction
  commits in WAL and DELETE modes. Reserve a connection with
  `synchronous=EXTRA` for explicit transactions and restore its previous
  setting before returning it to the pool.

- Support `j: true` or `fsync: true` on native PostgreSQL transaction commits.
  Require server fsync and upgrade asynchronous commits to local WAL flush
  for the transaction. Reject stronger durability requests on commit retries
  when the original commit did not request that guarantee.

- Verify active transaction cursor interruption on PostgreSQL 16.10.
  Add an integration test for automatic session expiry on SQLite and
  PostgreSQL. It checks rollback, write lock release and cursor removal
  with `noCursorTimeout` enabled. The test shortens the session timeout
  without changing the server default.

- Recheck cancellation before accepting a buffered transaction result and
  roll back interrupted statements. Test active `getMore` interruption by
  `killOp`, `killSessions` and `endSessions`, including cursor cleanup,
  commit retry labels and release of the write lock.

- Check the authentication database alongside the username on `getMore`
  and `killCursors` for find, aggregation and change stream cursors.
  Verify session expiry cancels the cursor session and rolls back storage
  even if a client later reuses the same session ID.

- Validate transaction write concern before executing statements, commits
  and aborts. Reject statement-level overrides, unacknowledged writes and
  unsupported durability requests without finishing an active transaction.

- Validate transaction read concern before session checkout. Reject invalid
  levels, misplaced options and incompatible timestamps. Reject historical
  snapshots explicitly to avoid returning current data for a past timestamp.

- Return the `TransientTransactionError` label on `NoSuchTransaction` after
  a confirmed rollback. Keep ambiguous commit and rollback failures distinct
  from successful rollbacks.

- Match MongoDB 8.0 `$geoIntersects` handling of GeoJSON `GeometryCollection`
  by validating coordinate reference systems on individual members and
  ignoring the wrapper’s `crs` field in queries and stored values.

- Stop planner and execution report generation on cancellation, including
  nested `$unionWith` branches with inline `$documents`. Check cancellation
  during recursive system variable substitution and correlated pipeline
  constant folding.

- Honor operation cancellation during stage construction, including nested
  pipelines. Interrupt constant evaluation of `$bucket` boundaries and
  defaults, JavaScript `$accumulator` function sources and `$bucketAuto`
  initializer arguments.

- Interrupt regex matching in local query filters, array predicates and
  aggregation expressions. Check cancellation while reading input in Go's
  linear engine and at PCRE2 callouts during backtracking. Preserve UTF-8
  capture offsets and empty matches in `$regexFindAll`.

- Interrupt copying and stable sorting when preparing a constant
  `$indexOfArray` lookup. Check cancellation during string case conversion,
  comparison, code point scans, trimming, byte searches, splitting and
  replacement. Preserve matches that span search block boundaries.

- Interrupt aggregate pipeline and find projection preparation while
  substituting command variables, folding deterministic expressions,
  preparing percentile arguments and sorting cached set operands.
  Pass cancellation through DocumentDB index listing variable binding.

- Honor operation cancellation while evaluating command `let` variables,
  correlated `$lookup` bindings, `$merge` source variables, `$documents`,
  recursive `$redact` decisions and custom `$scoreFusion` expressions.
  Check cancellation during nested variable substitution and update pipeline
  binding.

- Preserve operation cancellation through nested arithmetic, math, bitwise,
  date, string, regex, field, BSON, hash and vector similarity operands.
  Check cancellation during numeric reductions, boolean array scans and
  regex result construction.

- Interrupt nested expressions in `$setWindowFields` partition keys, shifts,
  frame operands, derivatives, integrals, scaling, covariance and exponential
  moving averages. Propagate operand errors and distinguish missing fields
  from explicit nulls.

- Carry operation cancellation into nested accumulator operands in groups,
  buckets and windows. Interrupt duplicate checks in `$addToSet` and
  `$setUnion`, field copying in `$mergeObjects`, and percentile sample
  sorting and result generation.

- Propagate cancellation through local array construction, slicing, lookup,
  conversion, ranking and selection expressions. Check for interruption while
  scanning UTF-8 code points and while evaluating and ordering grouped
  `$firstN`, `$lastN`, `$minN`, `$maxN`, `$top`, `$bottom`, `$topN` and `$bottomN` results.

- Allow cancellation during local evaluation of `$sortArray`, `$setUnion`,
  `$setIntersection`, `$setDifference`, `$setEquals` and `$setIsSubset`.
  Merge sorted, distinct operands to avoid repeated membership scans.

- Include the caller’s idle multi-document transactions in `$currentOp`
  by default. Report the session ID, transaction number, expiry and time
  spent active and inactive. Set `idleSessions: false` to omit them.

- Spill per-document search match counters, including in fusion branches
  and all-term `$searchMeta` queries. Preserve BM25 score order and count
  distinct terms across fields. Reuse one temporary file per search stage.

- Spill relevant synonym rules and sorted alternatives in local search
  and fusion branches. Validate the entire source, select the longest
  matching inputs and count duplicate alternatives once.

- Spill fuzzy search expansions and BM25 document frequencies to disk
  in local search and fusion branches. Preserve per-term expansion limits,
  lexical tie breaks, score weighting and `$searchMeta` counts.

- Stream PostgreSQL HNSW candidates into the vector ranker for filtered
  and unfiltered queries. Stop reading on ranking errors and apply the
  candidate limit after filtering.

- Spill local `$vectorSearch` ranking batches and scores to disk, including
  inside fusion branches. Preserve equal-score input order and apply the
  global limit after merging. Honor `allowDiskUse` and report spills.

- Spill local aggregation `$sort` documents and compound keys, and spill
  `$sample` reservoirs with disk-backed replacement and shuffling. Honor
  `allowDiskUse` in fusion branches and report spills in execution statistics.

- Spill `$search` score sorting and `$geoNear` results and distance sorting
  to disk, including in fusion branches. Preserve input order for ties
  and honor `allowDiskUse`.

- Spill ranking keys and merge sorted batches for `$rankFusion` and
  `$scoreFusion`. Preserve score ties, branch order and min-max scaling.
  Store offsets on disk with spilled fusion and search documents.

- Preserve searchable text around incomplete HTML tags in `htmlStrip`.
  Recognize Unicode tag names, quoted angle brackets and script comments.
  Check all 54 Lucene malformed HTML examples in the search tests.

- Decode Lucene named and numeric HTML references in search `htmlStrip`,
  including UTF-16 surrogate pairs. Preserve unknown names and references
  missing a semicolon in the middle of a field.

- Align search `htmlStrip` token boundaries with Lucene for inline, block
  and custom elements. Preserve CDATA and ignored tag spelling. Exclude
  script and style bodies even when retaining their tags.

- Support all 1,242 Lucene ASCII folding mappings in custom search analyzers.
  Preserve separate combining marks and other characters outside the table.

- Add `lucene.thai` for local search with offline dictionary segmentation,
  Thai spelling and digit normalization, repetition and stopword filtering.

- Add `lucene.galician` and `lucene.sorani` search analyzers. Support
  Galician suffix exceptions, Sorani spelling variants and noun endings,
  and stopword filtering. Check both Lucene vocabularies in the test suite.

- Add `lucene.brazilian` and `lucene.persian` search analyzers. Support
  Brazilian Portuguese accent folding and stemming, Persian spelling
  variants, decimal digits, stopwords and suffix removal.

- Support `lucene.latvian` and `lucene.indonesian` search analyzers.
  Remove stopwords, restore Latvian consonants after stripping endings
  and handle Indonesian combinations of prefixes, suffixes and particles.

- Support `lucene.bulgarian` and `lucene.czech` in search indexes. Remove
  stopwords and match inflected forms using language-specific light
  stemming. Add Lucene examples and mixed-case search tests.

- Add `lucene.bengali` and `lucene.hindi` search analyzers with Indic
  character composition, decimal digit conversion, spelling normalization,
  stopword removal and light stemming.

- Support `lucene.catalan` and `lucene.lithuanian` search analyzers and
  custom Snowball filters for both languages. Handle Catalan elisions,
  middle dots and Lithuanian consonant changes.

- Enable `lucene.armenian` and `lucene.basque` in search indexes and
  support both languages in custom `snowballStemming` filters. Test
  case folding, stopword handling and inflected forms.

## [v1.135.0](https://github.com/wekan/FerretDB/releases/tag/v1.135.0) (2026-12-17)

- Add `lucene.greek` search with final sigma and vowel normalization,
  stopword removal and Greek stemming. Test noun, adjective and verb
  inflections and exceptions against Lucene examples.

- Add `lucene.cjk` for Chinese, Japanese and Korean search. Index overlapping
  character pairs and isolated characters, normalize width variants and
  remove common English stopwords. Cover ordered synonym phrases and
  boundaries between array elements.

- Add `lucene.arabic` and `lucene.irish` search analyzers with embedded
  stopwords. Support Arabic digit and letter normalization and light
  stemming, plus Irish elisions and initial mutations.

- Remove Romanian stopwords in the named `lucene.romanian` search
  analyzer and match both cedilla and comma-below spellings. Keep custom
  Snowball filters and ordinary text indexes independent.

- Support deployment change streams with SQLite `mode=memory`. Resume
  across client reconnects within a running instance and isolate journals
  between instances. Release the single connection before updates to
  prevent a read cursor from blocking its own write.

- Support deployment change streams on file-backed SQLite. Share a clock
  across databases after the first deployment watch and retain resume
  tokens across reconnects and restarts. Test concurrent writers, rollback,
  database recreation and lost history after journal pruning.

- Add PostgreSQL deployment change streams with `allChangesForCluster`
  on `admin`. Persist changes across database creation, drop, recreation
  and reconnect. Test rollback, restart, system database exclusions,
  resume tokens and update lookup across namespaces.
- Order PostgreSQL change timestamps across FerretDB databases hosted
  in one PostgreSQL database. Migrate existing trigger clocks without
  resetting journal positions. Test cross-database ordering after restart
  and migration from a clock ahead of wall time.
- Share PostgreSQL change timestamps across collection and database
  watches. Preserve resume token positions and old journal entries.
  Test cross-watch replay, commit ordering, restart, and BSON timestamp
  rollover during a multi-row insert on PostgreSQL 16.
- Share a persistent logical clock between SQLite collection and database
  change streams. A write visible in both journals has one `clusterTime`
  even when the journal positions differ. Keep existing resume tokens and
  upgrade legacy triggers. Test inclusive cross-watch replay, drop events,
  rollback, restart and archived history in the default test suite.

- Match MongoDB 8.0 word boundaries and classes under `(*UCP)` and
  preserve ASCII word and POSIX classes under case-insensitive matching.
  Add query and aggregation tests for Unicode categories, combining marks,
  connector punctuation, quoted directives and `\p{Xwd}`.
- Match MongoDB 8.0 regex behavior for Unicode script extensions,
  vertical tabs in `\s`, `\S` and extended mode, and numeric escapes
  such as `\10` with and without a tenth capture. Cover query filters,
  `$regexMatch`, `$regexFind` and `$regexFindAll` on local SQL backends.
- Check `find` predicates for `$where` syntax errors before scanning and
  accept BSON JavaScript and statement bodies. Compile `$accumulator`
  callbacks on first use. Report JavaScript failures as error 139 and
  preserve BSON constructor errors. Test empty and populated collections.
- Preserve exact integer wrapper values and signed zero in JavaScript
  `NumberDecimal`. Reject unsupported inputs and serialize binary and
  timestamp fields in MongoDB order. Add constructor and JSON tests.
- Preserve ObjectId, BinData, Timestamp, NumberLong and NumberDecimal
  values through JavaScript functions, predicates and accumulator state.
  Add BSON constructors including NumberInt, binary subtype and timestamp
  accessors, exact long comparisons and invalid-argument tests.

- Validate `$function` bodies, argument expressions and required language
  before reading input. Accept field references and expressions that
  produce argument arrays. Defer JavaScript compilation and argument
  evaluation until a document reaches the expression, with MongoDB
  error codes for syntax, execution and non-array results.

- Pass BSON dates to JavaScript as native Date objects and preserve
  nested dates, field order and undefined values on return. Serialize
  ordinary JavaScript numbers as BSON doubles. Accept bare expression
  bodies and statements with explicit returns in `$function`.

- Recognize 144 fixed time zone abbreviations in automatic date parsing
  for `$dateFromString`, `$toDate` and `$convert`. Match MongoDB 8.0.29
  offsets, including historical seconds, and reject conflicting zones.

- Extend automatic date parsing in `$dateFromString`, `$toDate` and
  `$convert` to compact timestamps, ISO week dates with times, year-month
  inputs and short numeric offsets. Reject invalid offset minutes and
  comma-separated fractional seconds in ISO timestamps.

- Count matching multikey entries across entire arrays during index
  selection, including distinct values after the first 4,096 entries.
  Deduplicate batches using BSON comparisons and spill large key sets
  to temporary SQLite storage.

- Count distinct matching multikey entries when comparing index scans
  for `returnKey` and `$meta: "indexKey"`. Consider array suffixes even
  with identical equality prefixes. Deduplicate BSON-equivalent values
  and keep the planning limit separate from cursor results.

- Estimate selectivity for equally ranked compound equality prefixes in
  `returnKey` and `$meta: "indexKey"` queries. Prefer the smaller match
  count, skip trials for identical prefixes and honor explicit hints.

- Rank competing compound indexes with the same leading field for
  `returnKey` and `$meta: "indexKey"` by equality prefix, sort coverage,
  remaining bounds, width and creation order. Keep explicit hints in
  control and test both creation orders on SQLite, Turso and DuckDB.

- Use index creation order for overlapping `$or` scans. Break ties between
  indexed groups by field name and count shared matches during planning
  so unrelated documents do not exhaust the first batch. Add coverage
  for reverse index creation and late matches to the SQLite, Turso and
  DuckDB test runs.

- Consider all mandatory `$or` groups in a find with `$and` when reporting
  `returnKey` and `$meta: "indexKey"`. Estimate branch work for competing
  indexed groups and recheck the complete filter after deduplication.

- Select `2dsphere` keys for `$geoIntersects` using the query's S2 covering.
  Verify projected keys for line, polygon and multipoint queries on version
  2 and 3 indexes against MongoDB 8.0.29.

- Include missing locations as null keys in version 1 `2dsphere` scans,
  including sparse and compound indexes. Verify `returnKey` and
  `$meta: "indexKey"` for coordinate pairs, points, lines and polygons.

- Validate and store `coarsestIndexedLevel` and `finestIndexedLevel` for
  `2dsphere` indexes. Report explicit levels in `listIndexes` and apply
  them to spherical key projections with `returnKey` and `$meta: "indexKey"`.

- Compute `2dsphere` keys for lines, polygons, multipart geometries and
  geometry collections. Select intersecting S2 cells for point
  `$geoIntersects` queries and preserve version-specific key formats.

- Report compound `2dsphere` keys with multiple point fields and array
  prefixes or suffixes. Include documents with at least one indexed
  point and use null for missing locations. Select array elements in
  index order and respect eligible prefix bounds.

- Report `2dsphere` point keys for legacy coordinates and GeoJSON Points,
  including version 1 and 2 face paths and signed version 3 S2 cell IDs.
  Check partial spatial index membership before extracting coordinates
  and require filter implication for automatic selection.

- Report planar `2d` keys for hinted find scans and planar `$geoWithin`
  queries. Encode coordinate bounds and precision in BSON binary geohashes,
  preserve compound suffixes and skip documents without points. Verify that
  text and `$near` queries omit index key metadata.

- Preserve find index keys across sorting, pagination and cursor batches
  for indexed `$or` unions. Support nested `$or` alternatives and `$and`
  conditions inside and around branches. Keep spilled key metadata
  available until projection finishes.

- Bound memory for duplicate tracking in indexed `$or` find projections.
  Move BSON identifiers and matching branch numbers to temporary SQLite
  storage above an estimated 32 MiB and remove it when the cursor closes.

- Run separate index scans for eligible compound and mixed-field
  `$or` branches in find key projections. Deduplicate matches by BSON
  `_id` across cursor batches and report the first matching scan's key.

- Select find index keys for same-field `$or` branches in index order,
  including compound suffixes after a bound prefix. Respect the path of
  `$elemMatch` when combining bounds on nested array fields.

- Use compound index bounds for find `returnKey` and `$meta: "indexKey"`
  projections and their scan order. Handle equality prefixes, ranges,
  `$and`, `$in`, shared array paths with `$elemMatch`, reversed suffix
  scans and explicit `min` or `max` intervals.

- Support find `returnKey` and `$meta: "indexKey"` for collection scans
  and ordinary index scans. Return compound and multikey values within
  explicit bounds and preserve requested sort metadata.

- Support `{ $meta: "sortKey" }` in sorted find projections, including
  compound array keys and point lookups. Honor explicit `_id` inclusion
  alongside metadata and array slices.

- Extend automatic date parsing in `$dateFromString`, `$toDate` and
  `$convert` to common numeric, English month, ISO week and mail date
  formats. Handle partial ISO week dates and resolve skipped and repeated
  local times in `$dateFromString`, including half-hour clock changes.

- Parse month names, ordinal days, ISO week dates, fractional seconds
  and signed offsets in `$dateFromString`. Validate options separately
  from conversion failures and return an error for invalid time zones
  instead of dereferencing a nil error.

- Format timestamps and ObjectIds with `$dateToString`. Add abbreviated
  and full month names, correct numeric minute offsets and local time
  defaults, and validate format strings and named options.

- Accept timestamps and ObjectIds in all 13 date extraction operators.
  Validate argument forms and constant time zones even on empty input.

- Validate calendar and ISO week fields in `$dateFromParts`. Accept
  integral Decimal128 parts, normalize large millisecond values and
  resolve skipped and repeated local times. Extract calendar and ISO
  fields from timestamps and ObjectIds with `$dateToParts`.

- Align `$dateTrunc` weekly bins to the first requested weekday on or
  after January 1, 2000. Keep repeated hours distinct across daylight-saving
  changes. Support timestamp and ObjectId inputs and integral Decimal128
  bin sizes. Reject invalid options and detect bin arithmetic overflow.

- Support `startOfWeek`, timestamp and ObjectId endpoints in `$dateDiff`.
  Count sub-day boundaries across UTC offset changes, detect millisecond
  overflow and validate constant options before scanning documents.

- Match MongoDB 8.0 calendar arithmetic across skipped and repeated
  local times in `$dateAdd` and `$dateSubtract`. Preserve the starting
  offset when possible and advance through gaps by their actual length.
  Check overflow at the lower BSON date boundary for non-millisecond units.

- Clamp `$dateAdd` and `$dateSubtract` to the last valid day of the
  destination month for month, quarter and year arithmetic. Preserve
  elapsed hours through daylight-saving changes and handle large offsets
  without nanosecond overflow. Accept timestamp and ObjectId starts and
  integral Decimal128 amounts. Match MongoDB 8.0 argument parsing,
  constant unit and time zone checks, and interval overflow errors.

- Require an object for `$regexMatch`, `$regexFind` and `$regexFindAll`.
  Check syntax in BSON field order and optimize input, pattern and
  options in MongoDB 8.0 order before compiling constant patterns.

- Match MongoDB 8.0 parsing and constant evaluation order for `$trim`,
  `$ltrim` and `$rtrim`. Check syntax in BSON field order, then optimize
  `input` before `chars`, even when no documents match.

- Match MongoDB 8.0 error order for `$let` in `$project` and `$set`.
  Check initializer syntax before variable names and body syntax,
  regardless of the order of `vars` and `in`.

- Match MongoDB 8.0 validation order for `$map` and `$filter`. After
  checking required options, validate input syntax before aliases and
  the body. Check the filter condition before the limit, even when
  no documents reach the stage.

- Validate `$reduce` operand syntax in BSON field order before reporting
  missing options. Preserve input, initial value and body order for
  constant evaluation in `$project` and `$set`.

- Keep large sparse unique writes on MySQL and MariaDB using indexed
  lookups by checking up to 1,024 fingerprints per query. Check multikey
  rows once per write batch.

- Narrow unique sparse index checks on MySQL and MariaDB with indexed
  BSON fingerprints for documents producing one key. Compare candidate
  keys in BSON and include multikey rows in the checks.
- Bound Decimal128 candidates for numeric equality on compound hashed
  index prefixes so MySQL and MariaDB can use both index columns.

- Automatically build missing sparse membership indexes when loading older
  MySQL and MariaDB catalogs. Keep BSON scans available when the table
  cannot be altered. Persist the hidden flag for ordinary indexes.

- Extend sparse membership indexes on MySQL and MariaDB to Unicode and
  escaped root field names. Preserve explicit nulls and update membership
  when a write adds or removes one of these fields.

- Use indexed root-field membership for new ordinary sparse indexes on
  MySQL and MariaDB. Narrow hinted reads, eligible automatic scans and
  transactional uniqueness checks before testing exact BSON keys.
  Preserve array candidates for numeric ranges outside the special `ts`
  path and missing fields for non-null `$ne` comparisons.

- Narrow shared SQL range scans within embedded documents and nested
  arrays using BSON comparison prefixes. Keep older rows eligible and
  resolve prefix ties with the full BSON index key.

- Narrow shared SQL index scans for one-sided bounds, mixed BSON types
  and numeric array positions. Preserve descending order, explicit null
  bounds and empty-array keys. Include older rows without ordered BSON
  keys until they are rewritten.

- Use ordered keys for string, Symbol, ObjectID, Boolean and BSON timestamp
  ranges in shared SQL filters and hinted reads. Check full strings after
  matching 16-byte prefixes and retain candidates from older catalogs.

- Narrow hinted shared SQL reads using ordered numeric and date keys
  when both leading bounds have the same BSON comparison type. Preserve
  older rows without ordered keys and check exact bounds after SQL
  filtering. Report eligible range lookups in explain and execution stats.

- Support ordinary find hints by name and key pattern on shared SQL storage.
  Apply inclusive `min` and exclusive `max` bounds in BSON key order.
  Without an explicit sort, order multikey documents by the first matching
  key before skip and limit. Verified on Turso and DuckDB.

- Use string range predicates for BSON Symbol bounds on hinted B-tree
  indexes in SQLite, native PostgreSQL, MySQL and MariaDB. Either endpoint
  can be a Symbol, including in descending scans and multikey queries.

- Support BSON Symbols and Decimal128 values in case conversion,
  case-insensitive comparison and substring expressions. Stop `$concat`
  at the first null, missing or undefined operand. Match MongoDB type
  errors 16702 for `$concat` and 51276 for `$binarySize`.

- Return null for BSON undefined inputs to `$binarySize` and `$objectToArray`.
  Preserve undefined values inside objects. Match MongoDB errors for
  non-object inputs to `$objectToArray` and non-array inputs to
  `$allElementsTrue` and `$anyElementTrue`. Check document-dependent array
  arguments only when a document reaches the projection.

- Reject embedded NUL bytes in `$setField` and `$unsetField` names with
  error 9534700. Validate nested expressions in option order for both
  operators and `$getField`, even when no documents match.

- Validate `$switch` options and branch expressions in BSON order. Report
  MongoDB error codes for invalid specifications and unmatched branches,
  including when the input document is exactly `{key: "value"}`.

- Support `$$USER_ROLES` for local connections without assigned roles in
  find, aggregation and pipeline writes. Return an empty array consistent
  with connection status. Reject references in command `let` initializers
  and legacy count and distinct expressions with error 51144.

- Preserve `$$SEARCH_META` across grouping, document replacement, counts
  and facets, including facets with zero hits. Reject references outside
  search scope before execution, even on empty collections. Keep lookup
  and union boundaries local to their pipeline.

- Support collection-backed equivalent and explicit synonyms in local
  `$search` and `$searchMeta`. Resolve multiword phrases within a string
  and reload selected mappings for each execution.

- Add 15 language analyzers to local text search, including Finnish, English
  and Turkish. Support `snowballStemming` and `porterStemming` token filters
  in custom analyzers without automatically dropping stopwords.

- Add HTML stripping, Latin ASCII folding and Unicode n-grams to custom
  search analyzers. Generate prefixes or substrings from whole fields or
  individual tokens, then run subsequent filters on each generated token.

- Support named custom search analyzers with ordered character mappings,
  standard, whitespace, keyword and regexSplit tokenizers, and lowercase,
  length and stopword filters. Validate definitions before catalog writes.

- Support multiple search field types on one path and named `multi`
  analyzers on string fields. Mix ordinary and alternate paths in text
  searches, including fuzzy queries and metadata counts.

- Support static and mixed dynamic text search mappings. Resolve nested
  fields and per-field analyzers for text and fuzzy queries. Respect
  mapped types for equality filters and numeric scoring paths.

- Persist named text search definitions alongside vector indexes. Support
  dynamic mappings and separate field and query analyzers for local scans.
  Resolve definitions for text searches, counts, unions and fusion branches.

- Rank local text hits with per-field BM25. Compute document frequencies
  and average field lengths per execution, reuse the fuzzy input spool,
  and keep exact count-only searches streaming.

- Support fuzzy text queries in local `$search` and `$searchMeta`. Match
  Unicode spelling variants with one or two edits, exact prefixes and
  per-term expansion limits. Reuse spill storage for the second pass.

- Support `score.function` in local searches. Combine relevance and numeric
  fields with arithmetic, base-10 logarithms and Gaussian decay. Keep matches
  with negative or undefined final function results at score zero.

- Support `score.constant` and `score.boost` on local `text`, `equals` and
  `compound` searches. Boost by a positive multiplier or a numeric field
  with an optional fallback. Keep zero-score matches in results and counts.

- Support nested `compound` and `equals` in local `$search` and `$searchMeta`.
  Apply filters before counting and ranking. Combine `must` and `should`
  scores and support `mustNot` exclusions and `minimumShouldMatch`.

- Add scan-based `$search.text` and `$searchMeta` with any/all term matching,
  count metadata through `$$SEARCH_META`, and `$meta: "searchScore"`.
  Support text branches in `$rankFusion` and `$scoreFusion` and spill matching
  documents when disk use is enabled. Scoring uses local term frequencies.

- Support `$$CLUSTER_TIME` in single-member replica-set mode. Share one BSON
  timestamp across a command's expression slots, nested pipelines, cursor
  batches, and multi-document writes. Use the same process-local clock for
  replica-set status. Report error 51144 when the variable is unavailable.

- Match MongoDB 8.3 validation order for `$map`, `$filter`, and `$reduce`.
  Check unknown options before missing operands and validate aliases
  afterward. Report parse error 9 for non-string variable names.

- Return null for BSON undefined input to `$map` and preserve undefined
  array elements. Keep missing `$reduce` accumulator values distinct from
  null across iterations, empty arrays, projections, and `$set`.

- Match MongoDB 8.3 `$convert` error ordering by optimizing `byteOrder` after
  `onError` and `onNull`. Verify `base` and `byteOrder` alongside the other
  options in find projections and aggregation pipelines.

- Preserve missing results from `$convert` fallbacks in projections and
  `$set`. Validate named arguments in source order, reject array wrappers,
  and optimize MongoDB 8.0 operands in a fixed order so constant errors
  surface consistently even without matching documents.

- Match MongoDB 8.0 string parsing in `$toDouble` and `$convert` for signed
  zero, NaN payloads, hexadecimal inputs, and underflow. Reject numeric
  separators and decimal subnormals and honor conversion fallbacks.

- Convert BSON timestamps to dates using their unsigned seconds component
  in `$toDate` and `$convert`. Reject BSON int32 and out-of-range double
  inputs with error 241 and honor `onError` for date conversion failures.

- Report conversion failure code 241 for invalid numeric, date, and ObjectId
  strings and integer overflow. Preserve explicit `$convert.onError` fallbacks.

- Validate both forms of `$cond` in find projections and aggregation pipelines.
  Report missing and unknown options in MongoDB's parsing order, distinguish
  a single-element array from an object, and fold constant expressions in
  `if`, `then`, `else` order while keeping per-document branch evaluation lazy.

- Simplify multi-input `$ifNull` expressions in find projections and aggregation
  pipelines. Preserve the final fallback, validate discarded expressions,
  and report MongoDB error 1257300 for fewer than two arguments before
  optimizing the operands.

- Automatically select visible sparse indexes in shared SQL storage when
  every match must have an index entry. Include dotted predicates and
  report the selected index in explain output. Fall back to the full
  candidate set if the index disappears or its key pattern changes.

- Support ordinary sparse indexes in shared SQL storage. Restrict hinted
  reads and counts to indexed documents, check BSON bounds, and enforce
  unique compound multikey constraints during builds and writes. Compare
  full BSON keys when fingerprints match.

- Persist multikey history for the leading ordinary field of compound
  `2dsphere` indexes in shared SQL storage, including partial indexes.
  Initialize existing definitions at startup and preserve the flag when
  creating the same index again. Verify rollback and upgrades on Turso
  and DuckDB.

- Persist multikey history for leading fields of ordinary and partial
  compound `2dsphere` indexes on MySQL and MariaDB. Backfill existing
  indexes and retain collation metadata for geospatial planning.
  Quote schema names so hyphenated database names work during setup and
  cleanup.

- Persist multikey history for leading ordinary fields of compound
  `2dsphere` indexes on native PostgreSQL, including partial indexes.
  Index builds and upgrades check existing data. Inserts and updates record
  array membership in the same transaction as the document.

- Persist leading multikey history for partial compound `2dsphere` indexes
  on SQLite. Only indexed documents matching the partial filter set the flag.
  Index format 8 initializes partial index history without resetting the
  history of ordinary indexes.

- Persist multikey history for the leading ordinary field of non-partial
  compound `2dsphere` indexes on SQLite. Updates and deletes retain the
  restriction on `$expr` bounds until index rebuild. SQLite index format 7
  initializes this history from existing documents during upgrade.

- Check multikey `$expr` bounds during `$geoNear` planner-only explain.
  Report error 291 when no unhinted plan remains. Accept an explicit
  hint that permits an ordinary scan without evaluating distances.

- Handle hinted compound `2dsphere` scans when a multikey prefix prevents
  `$expr` bounds. Return error 9911902 for matching index members and an
  empty result when the scan has no matches, regardless of document order.

- Reject unhinted `$geoNear` queries with error 291 when every eligible
  compound index depends on `$expr` bounds on a currently multikey leading
  path. Allow an independent predicate or another eligible index.

- Verify that MySQL and MariaDB retain a replacement's numerically equivalent
  64-bit identifier when a new client queries by the original 32-bit value.
  Check sparse unique key reuse and subsequent updates on the new connection.

- Support ordinary sparse indexes on MySQL and MariaDB using BSON index keys.
  Enforce uniqueness during index builds and writes, including the collision
  between an empty array and undefined. Sparse hints restrict returned documents
  to index members.

- Keep comparisons of legacy BSON values such as code with scope in the BSON
  matcher for MySQL and MariaDB, avoiding a connection-closing planner error.
  Verify legacy BSON storage and MinKey and MaxKey bounds on both servers.

- Narrow native PostgreSQL compound index scans whose two bounds share a
  leading MinKey or MaxKey. Check exact BSON types and trailing keys before
  returning matches. Verify legacy BSON storage and index behavior on PostgreSQL.

- Validate nested `$percentile.p` arguments before optimizing surrounding
  expressions, including in discarded branches and operators with deferred inputs.

- Validate and fold `$percentile.p` before reading projection input. Report
  distinct errors for nonconstant, empty, nonnumeric, and out-of-range values.
- Defer `$median` and `$percentile` input evaluation until a document reaches
  the expression. Preserve scalar NaN as a numeric result.

- Fold the body of an empty `$let` directly. Optimize nonempty binding
  initializers before the body, while preserving their enclosing scope.
- Match MongoDB's `$let` argument validation and error codes.

- Match MongoDB's optimization and error timing for `$replaceOne` and
  `$replaceAll` by validating options before folding operands and checking
  their types when a document reaches the expression.

- Push mixed BSON numeric ranges in vector search prefilters into ordinary shared
  SQL indexes. Recheck boundary buckets exactly before ranking vectors.

- Push BSON date ranges in vector search prefilters into ordinary shared SQL
  indexes. Preserve array matching and keep older rows eligible for BSON matching.

- Push BSON date equality and membership in vector search prefilters into
  ordinary shared SQL indexes. Preserve matches on rows whose index entries
  predate BSON date coverage.

- Verify required-image filters and journal execution statistics on native
  PostgreSQL 16. Test that replacement change-stream explain reports the
  original identifier's BSON type for metadata filtering.

- Verify numeric `_id` replacement and change-stream resumption on native
  PostgreSQL 16. Cover reuse of the old unique sparse index key after
  replacing a document's identifier with an equivalent BSON value.

- Keep the original BSON identifier in replacement change stream document
  keys when the new document changes the type of a numerically equal `_id`.

- Locate a replacement by the stored `_id` when the replacement supplies
  a numerically equal identifier with a different BSON type. Update shared
  SQL document keys and secondary index entries together.

- Persist replacement updates that change a BSON value's numeric type or
  array shape. Compare embedded `_id` values as whole values when checking
  immutability.

- Infer only a complete `_id` from the query when inserting a replacement
  upsert. Keep equality conflict checks for modifier and pipeline upserts.

- Seed upserts from single-branch `$or` filters and nested same-path
  disjunctions that reduce to one literal equality.

## [v1.134.0](https://github.com/wekan/FerretDB/releases/tag/v1.134.0) (2026-12-16)

- Seed upserts from `$in` lists whose repeated literals all compare equal,
  including equivalent BSON numeric values and identical DBRef documents.

- Use checked integer conversion for INT8 vector elements and `$mod` field
  values. Preserve truncation toward zero for fractional `$mod` inputs.
  By @xet7. Thanks to xet7.

- Preserve DBRef equality predicates when seeding an upsert or selecting
  an array element for a positional update. Seed literal singleton `$in`
  predicates as equalities.

- Match DBRef documents by direct equality in find queries and aggregation
  filters, including array members and dotted paths.

## [v1.133.0](https://github.com/wekan/FerretDB/releases/tag/v1.133.0) (2026-12-16)

- Store embedded DBRef documents and match them as literal values in
  `$in` and `$nin`. Reject nested query operators before scanning documents.

- Validate array operands and BSON regular expressions in `$in` and `$nin`
  before scanning documents, even when an earlier list member matches.

- Reject non-array `$all` operands and malformed regular expressions in
  `$all` lists before scanning documents.

## [v1.132.0](https://github.com/wekan/FerretDB/releases/tag/v1.132.0) (2026-12-16)

- Support mixed BSON type aliases and numeric codes in `$type` lists.
  Validate every member before matching documents and use the same type
  interpretation for partial-index eligibility.

- Escape quoted values in BSON and aggregation error messages. Check vector
  lengths before calculating allocation sizes and reject out-of-range doubles
  before converting to INT8. By @xet7. Thanks to xet7.

- Match dotted `$type` predicates across explicit array indexes and
  numeric document fields. Test terminal positional arrays as whole values
  and keep missing paths distinct from BSON null in type queries.

- Use MongoDB dotted-path traversal for `$size`, `$mod`, and bit-test
  predicates. Match modulo predicates on immediate elements of ordinary
  arrays while treating terminal positional arrays as whole values.

- Match dotted `$elemMatch` predicates against both explicit array positions
  and document fields with the same numeric name. This also applies to
  `$all` lists of element predicates and negated element matches.

## [v1.131.0](https://github.com/wekan/FerretDB/releases/tag/v1.131.0) (2026-12-16)

- Match literal and regex `$all` members independently on dotted paths.
  Preserve missing branches for null comparisons and compare terminal array
  positions as whole values.

- Check BSON integers and doubles in their original numeric types before
  converting them to signed 8-bit vector elements.

- Support lists of `$elemMatch` conditions inside `$all`, including on
  dotted paths. Reject lists mixing element conditions and literals before
  scanning documents.

- Accept integral Decimal128 bit masks and positions. Reject masks outside
  the non-negative signed 64-bit range and positions outside the
  non-negative signed 32-bit range with MongoDB-compatible error codes.

- Support binary fields in all four bit-test query predicates with numeric
  masks, binary masks, or explicit positions beyond 64 bits. Apply eligible
  bit tests before required change stream image checks after `$redact`.

- Support BSON regular expressions inside `$all` query predicates, including
  mixed regex and literal values and early change stream filtering after
  `$redact`.

- Use eligible `$all`, `$elemMatch`, and `$mod` metadata predicates after
  `$redact` to reject change stream events before required-image checks.

- Use eligible parts of a mixed change stream metadata predicate after
  `$redact` to reject events before required-image checks. Keep the complete
  predicate and negated filters for evaluation after redaction.

- Preserve required change stream image checks for predicates with numeric
  path components after `$redact`, matching MongoDB 8.0.

- Apply supported metadata type and regex predicates after `$redact` before
  checking for required change stream images. This includes regex options
  and scalar membership lists containing regex values.

- Defer `$toHashedIndexKey` operand evaluation until a document reaches the
  expression, matching MongoDB 8.0 for empty inputs and runtime errors.

- Support `$first` and `$last` as array expressions. Match MongoDB 8.0
  projection behavior for empty, null, and missing arrays, and fold constant
  operands before reading documents.

- Extend shared SQL indexed equality and vector membership filters to int64,
  double, and Decimal128 query values. Keep older index entries eligible
  for BSON filtering when they lack coverage for the requested numeric type.

- Use shared SQL indexes for int32 equality and membership vector prefilters.
  Equivalent BSON int64, double, and Decimal128 values share the same key.
  Rows with older index entries remain eligible for BSON filtering.

- Preserve BSON string and Symbol equality in shared SQL index prefilters,
  including named vector search. Rows whose legacy keys lack Symbol
  coverage remain candidates for BSON filtering.

- Use primary-key lookups for bounded `_id` membership filters on shared
  SQL backends, including named vector-search prefilters.

- Apply `$match`, `$sort`, `$project`, `$skip`, and `$limit` after
  `$listSearchIndexes` in the Amazon DocumentDB proxy.

- List Amazon DocumentDB vector indexes through `$listSearchIndexes`.
  Collect the upstream index cursor, filter out ordinary indexes, and
  return vector definitions in a single aggregate batch.

- Translate supported MongoDB `createSearchIndexes` vector definitions to
  Amazon DocumentDB HNSW `createIndexes` requests and return the index names.

- Convert BSON subtype 9 vectors in Amazon DocumentDB's classic
  `$search.vectorSearch` in either proxy mode while preserving the query options.

- Apply Amazon DocumentDB vector query conversion inside wire-protocol
  `explain` requests, for both the 5.0 and 8.0 proxy modes.

- Validate `$merge` update-stage restrictions when a write is attempted.
  Empty input can complete without executing the matched pipeline.

- Supply implicit `$$new` to insert-mode `$merge` update pipelines with
  custom source bindings. Reject `$merge` and `$out` destinations in
  the internal databases `admin`, `config`, and `local`.

- Atomically replace existing SQLite time-series collections with `$out`.
  Preserve retention and secondary indexes, inherit omitted bucketing
  options, and reject mismatched options or concurrent catalog changes.

- Write `$out` results to new SQLite time-series collections. Publish the
  collection and its bucket namespace together after validating and
  storing the measurements.

- Validate malformed `$merge.on` field paths before checking destination
  indexes in both aggregation and explain.

- Resolve dotted `$merge` join keys through embedded documents. Reject
  paths that cross an array, even when a component looks like a position.
  Verify matching and insertion using a compound unique index with a
  dotted field.

- Keep `$$NOW` consistent in `$merge` source stages, `let` bindings,
  and matched update pipelines. Resolve source variables before submitting
  a batch so a binding error leaves that batch unwritten.

- Complete the current `$merge` write batch after a document-level error.
  Return the batch error before starting the next batch.

- Execute terminal `$merge` pipelines into regular collections. Match by
  `_id` or eligible unique index fields, run matched update pipelines with
  source variables, and support the documented matched and unmatched modes.

- Extend atomic `$out` replacement to the shared SQL catalog. Check the
  locked destination and its indexes before replacing it. Verified on
  DuckDB and Turso.

- Extend atomic `$out` replacement to the MySQL backend. Preserve secondary
  indexes, reject destination catalog changes, and report unique-index
  violations before replacing the original collection.

- Extend atomic `$out` replacement to PostgreSQL, preserving secondary
  indexes and change-stream image settings and rejecting concurrent
  destination catalog changes.

- Replace existing regular SQLite collections atomically with `$out`,
  preserving secondary indexes and change-stream image settings. Abort if
  the destination metadata changed or the result violates a unique index.

- Run terminal `$out` pipelines into new regular collections. Publish the
  destination only after all documents have been written successfully.

- Validate terminal placement and destination options for `$out` and
  `$merge` in regular aggregation commands as well as explain.

- Keep eligible named vector-search prefilters in storage when other
  conjuncts require BSON evaluation, including nested conjunctions.

- Push eligible named vector-search prefilters into shared SQL storage,
  including Turso and DuckDB. Report candidates read by the vector ranker
  in aggregation execution statistics.

- Use PostgreSQL HNSW candidate scans inside multi-document transactions.
  Scans see the transaction's writes and discard their cursor and planner
  settings after each search. Enable iterative HNSW scans on pgvector 0.8
  and newer to keep looking past invisible rows, including aborted writes.

- Require a text search filter to imply the partial text index's filter.
  Report unavailable plans consistently in find, count, aggregation, and
  planner-only explain.

## [v1.130.0](https://github.com/wekan/FerretDB/releases/tag/v1.130.0) (2026-12-16)

- Validate version 2 and 3 text-index language override values when creating
  an index and when inserting or updating documents. Check nested objects
  reached by indexed paths and honor partial-index filters.

- Validate the language override field name and weighted paths when
  creating version 2 and 3 text indexes. Keep legacy version 1 rules.

- Include fields named only in text-index `weights` in text matching,
  scoring, and `listIndexes`. A `$**` weight enables wildcard text matching.

- Validate text-index versions and the supported weight range at creation.
  For versions 2 and 3, reject unknown default languages and non-adjacent
  text keys in compound indexes.

- Enforce one text index per collection. Accept retries with equivalent
  default options, and report conflicts when a request changes the indexed
  fields or text options.

- Reject explicit index hints for `$text` queries in `find`, `count`,
  aggregation, and explain. Reject `$natural` sorts on text finds.

- Reject match filters with multiple `$text` clauses or a `$text` clause
  inside `$nor` or `$elemMatch` before scanning documents.

- Persist legacy SAP HANA DocStore text-index definitions in a catalog
  keyed by collection identity. Text queries can use the stored keys,
  weights, language settings, version, and visibility.

- Return `IndexNotFound` for `$text` queries on missing collections or
  when a catalog that preserves text indexes reports none. Apply the same
  checks during planner-only explain.

- Persist MySQL text-index keys, field weights, default language, language
  override, index version, and visibility. Text queries can use the stored
  definition for indexed-field matching and scoring.

- Return `NoQueryExecutionPlans` when a collection's only text index is
  hidden.

- Validate the position of aggregation `$text` matches in execution and
  planner-only explain. They must start their pipeline, and a `$facet`
  branch cannot start a text search on its input.

- Bind a leading `$text` match in a collection-backed `$lookup` pipeline
  to the foreign collection's text index. Later stages in the pipeline can
  project its score into the joined results.

- Bind a collection-backed `$unionWith` branch to its collection's text
  index when the branch begins. A leading `$text` match uses that index's
  fields and weights and supplies `textScore` metadata within the branch.

- Carry text scores from a leading aggregation `$match` with `$text`.
  Later `$sort`, `$project`, and `$set` stages can read
  `$meta: "textScore"`, including after a projection removes the text fields.

- Support descending `$meta: "textScore"` sort keys in `find`, including
  compound sorts, limits, and projections that omit the score.

- Require point predicates on every field before the text key in compound
  text indexes. Accept literal equality, `$eq`, and single-value `$in`
  predicates, including clauses inside `$and`.

- Stop case-insensitive version 1 and 2 phrase comparisons at an embedded
  NUL in the query phrase. For version 1, check case-sensitive and negated
  terms against the field prefix before its first NUL.

- Stop indexed text phrase checks at the first embedded NUL in a field.
  Versions 2 and 3 also stop extracting score terms there.

- Fold only ASCII case in positive and negated quoted phrase checks on
  version 1 and 2 text indexes.

- Parse hyphens, whitespace, and adjacent quotes in indexed `$text`
  searches using MongoDB's negation and phrase boundaries.

- Use the basic tokenizer for version 1 and 2 text indexes, preserving
  underscores and non-ASCII punctuation within words and folding ASCII case.
  Apostrophes separate tokens unless the resolved language is English.

- Support explicit array positions such as `sections.0.body` in version 1
  text-index paths.

- Restrict explicit version 1 text-index paths to arrays of strings at the
  terminal field. Dotted paths no longer traverse arrays of embedded documents.

- Apply custom field weights to wildcard text scores. Version 1 text indexes
  look up a weight by the leaf field name, and versions 2 and 3 use the full
  dotted path.

- Resolve version 1 text-index language names case-sensitively. Support
  legacy aliases and the Porter stemmer, and retain stop words for aliases
  such as `en` and `eng`. Unrecognized query languages select `none`.

- Resolve version 1 text-index language overrides at the document root.
  Treat unrecognized root overrides as language `none`.

- Apply normalized find `textScore` scoring to version 1 text indexes,
  preserving their accent-sensitive indexed terms.

- Normalize find `textScore` projections for version 2 and 3 text indexes
  using per-string term frequency, index field weights, and the whole-string
  match bonus. Score each distinct positive query term, including terms in
  quoted phrases.

- Match accent variants by default in version 3 text indexes and honor
  `$diacriticSensitive` when matching terms, phrases, and negations.
  Earlier index versions preserve accents. Require each positive quoted
  phrase in indexed text queries.

## [v1.129.0](https://github.com/wekan/FerretDB/releases/tag/v1.129.0) (2026-12-16)

- Analyze indexed `$text` queries and document fields using Snowball stemming
  and language stop words. Honor the index's default language, per-document
  language overrides, and query language aliases. Language `none` keeps
  stop words and disables stemming. Scores use the analyzed terms.

- Scope `$text` matching to the fields of the collection's visible text index,
  including dotted paths and wildcard keys. Use the same fields and their
  configured weights for find `textScore` projections. Repair existing SQLite
  wildcard text index declarations and keep searchable fields in distinct
  reads.

- Preserve PostgreSQL text index keys and options in the collection catalog
  and `listIndexes`. `$geoNear` recognizes the text index when validating a
  conflicting `$text` expression. Ordinary B-tree hints reject text indexes.

- Reject doubles at or above 2^63 when converting whole numbers to signed
  64-bit integers. Share the range checks with date and arithmetic operators,
  check INT8 vector elements before encoding, and format integral doubles
  without narrowing them.

- Pin the wire module to `klauspost/compress` v1.20.5, synchronize integration
  dependencies, and exclude downloaded Go modules from release source checks.
  Skip the invalid v0.62.0 update for the separate fallback certificate module.

- Support MinKey, MaxKey, Symbol, JavaScript, DBPointer, and Code with Scope
  in native PostgreSQL hashed indexes. Existing schemas refresh their hash
  functions on load, preserving keys for previously supported values.
  PostgreSQL evaluates legacy BSON comparisons in the BSON matcher when SQL
  pushdown has no safe predicate.

- Support session transactions on native PostgreSQL with repeatable-read
  isolation. Ordinary find and aggregate cursors fetch batches through
  PostgreSQL cursors, leaving the transaction connection available for other
  operations. Commit publishes document changes and native journal entries
  together.

- Support read-only aggregation inside SQLite transactions, including
  same-database `$lookup`, collectionless `$documents`, and driver
  `countDocuments()`. Aggregate cursors can span multiple batches within the
  transaction. Reject restricted stages in nested pipelines and reject the
  legacy `count` command inside a transaction.

## [v1.128.0](https://github.com/wekan/FerretDB/releases/tag/v1.128.0) (2026-12-16)

- Allow ordinary SQLite find cursors to span multiple batches within a
  session transaction. Continuations require the originating transaction,
  and outstanding cursors close when it ends.

- Support MongoDB session transactions for ordinary SQLite collections in one
  database with the legacy oplog disabled. Supported reads see pending writes
  in their own session. Commit publishes writes and native change-stream
  journal entries together. Abort, transaction errors, and session
  termination roll back pending writes. A successful commit can be retried.

- Return a command parse error for duplicated top-level BSON fields while
  keeping the client connection open.

- Require a non-null `$out.timeseries.timeField` in explain, matching
  the time-series option validation in MongoDB 8.0.

- Allow rebinding `$$CURRENT` in aggregation expressions and command
  bindings while preserving variable name validation for other declarations.

- Validate change stream options and watch namespaces in `explain`,
  including invalid deployment-wide watch targets. Include submitted stream
  stages in explain output for every verbosity. Execution explain reports
  the journal records examined and events returned by the initial batch,
  plus per-stage output counts and elapsed-time estimates including the
  change stream source and large-event splitting. Explain enforces placement
  and option rules for both change stream stages. Planner-only explain
  validates the native resume token format. Conflicting resume options
  return MongoDB 8.0 error codes in the verified cases. Unknown change
  stream options return error 40415, and invalid image modes identify the
  field and supplied value.

- Return MongoDB conversion error 241 for direct string conversion of
  Symbol, Code, Code with Scope, and DBPointer. `$convert` supports an
  `onError` fallback for these values.

- Preserve legacy BSON DBPointer namespace and ObjectID values through
  the wire codec and native storage. Support `$type: "dbPointer"`, BSON
  ordering, and the Extended JSON `$dbPointer` wrapper. Legacy BSON
  storage and Extended JSON integration tests also pass on Turso and DuckDB.

- Preserve BSON Code with Scope through the wire codec and storage. Support
  `$type: "javascriptWithScope"` and the Extended JSON `$code` and
  `$scope` wrapper with recursively converted scope fields. Index hashing
  includes the source text and normalizes numeric values in the scope.

- Preserve BSON Code without scope through the wire codec and document
  storage. Support `$type: "javascript"` and the Extended JSON
  `$code` wrapper. Accept BSON Code as the function body of `$function`
  and in the `init`, `accumulate`, `merge`, and `finalize` options of
  `$accumulator`.

- Preserve deprecated BSON Symbol values through the wire codec and document
  storage. Support `$type: "symbol"`, string-equivalent BSON comparisons,
  and the Extended JSON `$symbol` wrapper. Hashed indexes use the same key
  for a Symbol and a string with identical text.

- Preserve BSON MinKey and MaxKey through the wire codec and document
  storage. Support BSON sort ordering, query and aggregation `$type`, and
  Extended JSON wrappers for both values. Verified on SQLite, Turso, and DuckDB.
  SQLite also honors MinKey and MaxKey in explicit B-tree query bounds.
  Hashed indexes can index both values using their BSON type ranks.
  Direct string conversion reports MongoDB error 241 for either value,
  and `$convert` can supply an `onError` fallback.

- Support `$near` and `$nearSphere` in `find`, with distance bounds,
  index eligibility checks, and execution-statistics explain. A single-clause
  `$or` can contain the proximity predicate. Legacy coordinate arrays
  accept an inline maximum distance as their third value. The legacy
  `$geoNear` query alias also works in `find`. A proximity query on a
  missing collection returns an empty cursor. A proximity operator with
  `$geometry` requires a GeoJSON Point. Distance bounds outside `$geometry`
  follow the proximity operator in BSON field order.

- Validate the shape and spherical coordinate range of a `$geoNear`
  origin after implicit field selection and before checking index
  eligibility, matching MongoDB's error order.

- Resolve `$geoNear.query` variables after implicit geospatial field
  selection, matching MongoDB's error order for undefined variables.

- Match MongoDB planning errors for `$text` inside `$geoNear.query`.
  Validate text options first and distinguish a missing text index from
  a conflict with an existing visible or hidden text index.

- Validate malformed `$geoNear.query` predicates before scanning documents,
  including on empty collections and in planner-only explain.

- Recognize spherical `$geoWithin` and `$geoIntersects` predicates on a
  leading `2dsphere` field when planning `$geoNear` on a later field in
  the same index.

- Return MongoDB error `7323500` when determining partial geospatial
  index eligibility requires comparing different polygons and either
  uses strict winding. Identical filters remain eligible.

- Allow default-winding polygon containment to qualify a collated partial
  index for a simple-collation `$geoNear` query. GeoJSON type and CRS
  strings do not use collation.

- Support default-winding MultiPolygon containment when checking partial
  geospatial index eligibility. Require every query component to fit
  inside an index filter component and respect polygon holes.

- Use a partial geospatial index when the query's default-winding
  GeoJSON polygon is proven to be inside the index filter's polygon.

- Accept document coordinates on standalone GeoJSON Points in `$geoNear`.
  Require array positions inside GeoJSON lines, polygon rings, and
  MultiPoints in geospatial queries and `2dsphere` index keys.

- Support GeoJSON line and polygon containment in spherical
  `$geoWithin.$centerSphere` queries, including multipart geometries
  and geometry collections. Check complete arcs and polygon interiors.

- Accept ordered documents as argument lists for `$geoWithin` box,
  circle, and legacy polygon shapes. Ignore trailing `$box` arguments.

- Accept legacy `$centerSphere` syntax in `$geoIntersects`, matching
  MongoDB 8.0's empty result when the circle is the last supplied shape.

- Accept legacy longitude-latitude pairs as `$geoIntersects.$geometry`
  and ignore `$uniqueDocs` before or after the geometry.

- Support the legacy `$uniqueDocs` option in geospatial containment filters.
  Match MongoDB's option ordering for `$geoWithin` and last-shape behavior
  for `$within`.

- Accept positive infinity as an unbounded radius for `$geoWithin`
  with `$center` or `$centerSphere`.

- Include axis-aligned points at the boundary of a planar `$geoWithin`
  circle even when subtracting the center rounds past its radius.

- Compare axis-aligned planar `$geoNear` points with the translated
  distance boundary before filtering. Keep the calculated distance in output.

- Skip points outside valid longitude and latitude in spherical
  `$geoNear` queries on a `2d` index, including when a document also has
  a valid point.

- Skip named objects of coordinate pairs in `$geoNear` on a `2d` index.
  Return the nearest original pair from an array of coordinate pairs.

- Match MongoDB `2d` key extraction during index creation and writes.
  Accept named coordinate pairs, skip scalar locations and empty objects,
  and preserve distinct errors for malformed and out-of-bounds coordinates.

- Accept Decimal128 bounds and fractional numeric `bits` for `2d` indexes.
  Truncate precision toward zero and match MongoDB error codes for
  nonnumeric options, out-of-range precision, and reversed or equal bounds.

- Accept and report explicit `sparse: true` on `2d` indexes, including
  compound indexes used by hinted `$geoNear` queries.

- Validate compound geospatial keys in `createIndexes`. Require a single
  leading `2d` field and reject mixed special index types.

- Validate `2dsphereIndexVersion` before storing it. Match MongoDB 8.0
  error codes for invalid type, fractional double, and unsupported version,
  and normalize accepted Decimal128 versions.

- Restrict version-1 `2dsphere` keys to legacy coordinate pairs and
  GeoJSON Point, LineString, and Polygon geometries during index creation
  and writes.

- Accept and report explicit `sparse: true` for `2dsphere` indexes.
  Geospatial membership follows the index version. Verify compound
  `$geoNear` hints on index versions 1, 2, and 3.

- Reject null and empty-array points in version-1 `2dsphere` indexes.
  Include documents with missing locations when a hinted version-1
  compound index scan would return them without `$geoNear` distance metadata.

- Match MongoDB 8.0 error `9911902` when a hinted compound
  `$geoNear` scan returns a matching index entry without distance metadata.

- Treat BSON documents and arrays as collation-sensitive leading index
  bounds for `$geoNear`. Check individual `$in` and `$all` operands
  when matching a collated compound index to a simple-collation query.

- Skip collation-sensitive leading-field comparisons when planning an
  unhinted `$geoNear` query with simple collation against a collated
  compound index.

- Recognize object `$elemMatch` predicates on indexed child paths when
  planning an unhinted `$geoNear` query with a compound index.

- Recognize value comparisons inside `$elemMatch` on a leading array field
  when planning an unhinted `$geoNear` query.

- Recognize `$type`, `$mod`, and `$all` predicates on the leading field
  of a compound index for unhinted `$geoNear` queries.

- Require an indexable leading-field predicate to use a non-leading
  `2dsphere` key in an unhinted `$geoNear` query.

- Resolve an implicit `$geoNear.key` from the first geospatial field of a
  compound index. Require the selected field to lead the index for queries
  without a filter or hint.

- Include hidden geospatial indexes when resolving an implicit `$geoNear.key`,
  then require a visible eligible index to execute the query.

- Resolve the implicit `$geoNear.key` from the `2d` index before checking
  whether the selected field has an index eligible for a GeoJSON origin.

- Validate GeoJSON coordinate reference systems on `$geoNear` origins.
  Accept EPSG:4326 and CRS84 and reject malformed, unknown, and strict-winding
  declarations with MongoDB error code 2.

- Return the full matching `MultiPoint` geometry from `$geoNear.includeLocs`,
  while calculating distance to its nearest member.

- Ignore trailing GeoJSON point ordinates in `$geoNear` distance calculations,
  while preserving the original coordinates in `includeLocs`.

- Accept trailing values in stored legacy geospatial points while using only
  the first two coordinates for indexing and spatial queries.

- Accept finite Decimal128 coordinates in stored `2d` and `2dsphere` point
  keys during index creation, writes, and `$geoNear` reads.

- Accept finite Decimal128 coordinates in `$geoNear` origins expressed as
  GeoJSON points or legacy coordinate pairs.

- Replace scalar and array parents when writing nested `$geoNear` output
  paths, while preserving sibling fields in existing documents.

- Use aggregation field-path validation for `$geoNear` output paths, including
  empty components, dollar-prefixed names, and embedded null bytes.

- Match MongoDB errors for unknown `$geoNear` options, invalid `key`, `query`,
  and `near` types, and empty output paths.

- Match MongoDB `$geoNear` distance-option errors and accept Decimal128 and
  positive infinity. A reversed distance range returns no results.

- Match MongoDB BSON truthiness for `$geoNear.spherical` and the error code
  for non-string `includeLocs` values.

- Recognize tighter Boolean and binary bounds when checking partial-index eligibility.
- Verify `$geoNear.query` NaN comparisons for scalar and array fields.

- Recognize equivalent inclusive NaN predicates across double and Decimal128
  when checking partial-index eligibility.

- Recognize positive and negative infinity in partial-index range comparisons
  for double and Decimal128 values.

- Compare finite Decimal128 bounds in partial-index eligibility, including
  mixed numeric types, without converting decimal values to doubles.

- Recognize equivalent `$type` predicates when checking partial geospatial
  index eligibility, including numeric codes and reordered type aliases.

- Treat `$type` aliases as collation-independent in partial geospatial index
  filters, including within logical clauses.

- Allow `$geoNear` to use a collated partial index when the simple-collation
  query implies a partial filter with no string operands.

- Resolve the implicit `$geoNear.key` before applying partial-index eligibility,
  matching MongoDB errors for ambiguous fields and ineligible partial indexes.

- Read geospatial index metadata when correlated foreign pipelines execute
  `$geoNear`, including `$unionWith` branches opened by a later cursor batch.

- Defer execution-time `$geoNear` index binding in `$unionWith` until the
  branch starts. A downstream limit can skip a branch with no eligible index.

- Report `$geoNear` origins outside the selected `2d` index bounds during
  execution with MongoDB error 16433.

- Validate `$geoNear` coordinates against the index selected after hinting,
  and require spherical mode for legacy coordinates on a `2dsphere` index.

- Reject `$natural` hints for top-level `$geoNear` in aggregation and explain.

- Honor index-name and key-pattern hints for top-level `$geoNear` in aggregation
  and explain, after resolving the geospatial field.

- Validate `$geoNear` options and foreign collection indexes in planner-only
  explain for `$unionWith` branches.

- Check geospatial index eligibility for top-level `$geoNear` in planner-only
  explain and match MongoDB errors for missing or ambiguous indexes.

- Validate top-level `$geoNear` options in planner-only explain and align
  error codes for malformed stage specifications with MongoDB.

- Match MongoDB error 40603 for misplaced top-level `$geoNear` stages in
  collection and collectionless aggregation and explain.

- Report misplaced `$geoNear` in a `$lookup` pipeline only when it runs for
  an outer document, matching MongoDB error 40603.

- Reject misplaced `$geoNear` stages in `$unionWith` pipelines with MongoDB
  error 40603 in aggregation and explain.

- Match MongoDB errors for misplaced and repeated `$documents` stages in
  `$lookup` and `$unionWith` pipelines.

- Reject `$out` and `$merge` inside `$lookup` and `$unionWith` with the
  corresponding MongoDB error in aggregation and explain.

- Match MongoDB errors for unknown `$lookup` options, empty output names,
  and missing or empty equality fields in aggregation and explain.

- Match MongoDB errors for empty collection names and conflicting or missing
  `$documents` sources in `$lookup` and `$unionWith`.

- Validate `$lookup` and `$unionWith` option types in all aggregation explain
  modes without opening foreign collections.

- Validate `$facet` branch structure and stage restrictions in all aggregation
  explain modes, using MongoDB error codes.

- Validate `$group` accumulator and `$setWindowFields` specifications in
  aggregation explain while preserving command and enclosing variables.

- Validate `$addFields`, `$match`, `$project`, `$replaceRoot`, and `$set`
  arguments in aggregation explain. Match MongoDB error codes for invalid
  `$replaceRoot` specifications.

- Validate `$count`, `$limit`, `$sample`, `$skip`, `$sort`, `$unset`, and
  `$unwind` arguments in all aggregation explain modes.

- Reject unrecognized aggregation stage names in explain, including within
  nested lookup, facet, and union pipelines.

- Reject empty and multi-field stage documents in aggregation explain plans,
  including nested lookup, facet, and union pipelines.

- Report constant-expression optimization errors in planner-only aggregation
  explain, before reading any documents.

- Validate aggregation stage variable references in planner-only explain,
  including nested pipeline scopes.

- Validate aggregate command `let` bindings in planner-only explain and reuse
  them for inline source plans.

- Persist logical sessions for `$listSessions` on the HANA DocStore backend.

- Add a persistent `$listSessions` catalog to the shared SQL backend.

- Persist logical sessions for `$listSessions` on MySQL using the configured
  backend connection.

- Persist logical sessions for `$listSessions` on native PostgreSQL using
  the configured backend role.

- Add `$listSessions` for SQLite using a periodically refreshed persistent
  logical session catalog.

- Allow `collMod` to increase SQLite time-series bucketing intervals
  without rebuilding existing buckets.

- Record a time-series bucket reopening and schema closure when SQLite
  finds an older bucket whose schema cannot accept the incoming measurement.

- Reuse SQLite time-series buckets already written in the current batch
  without treating them as reopened buckets.

- Require a suitable index for query-based reopening of SQLite time-series
  buckets. Archived buckets can still reopen by ID.

- Report when a later insert batch makes a previously ordered SQLite
  time-series bucket unsorted.

- Report SQLite time-series buckets kept open when large measurements
  exceed the target bucket size before the minimum measurement count.

- Accept the legacy `$within` spelling in queries and SQLite time-series
  partial TTL filters. Reject malformed regions before a query scan or TTL
  index creation.

- Ignore consecutive duplicate LineString positions in spherical geographic
  filters, including SQLite time-series partial TTL filters.

- Match points on spherical polygon edges and vertices in `$geoIntersects`
  filters, including SQLite time-series expiration predicates.

- Ignore extra GeoJSON ordinates in spherical filters. Reject malformed
  `$geoIntersects` queries before scanning or creating a partial TTL index.

- Evaluate spherical `$geoIntersects` predicates, including in SQLite
  time-series partial TTL filters.

- Support equality-only `$all` in SQLite time-series partial TTL filters,
  including dotted metadata paths through arrays.

- Report SQLite time-series buckets opened for new metadata series in
  collection statistics.

- Report SQLite time-series bucket query misses when a catalog lookup finds
  no bucket for a new series or an earlier time window.

- Report active SQLite time-series buckets in collection statistics. Count
  open buckets and buckets archived when an earlier window was needed.

- Report successful time-series bucket fetches and queries in SQLite
  collection statistics. Preserve earlier counters when upgrading.

- Evaluate metadata-only `$cmp` expressions, including nested comparisons,
  before reporting missing required change-stream images.

- Evaluate standalone boolean and metadata predicates in change-stream
  `$expr` filters before reporting a missing required image. Apply aggregation
  boolean coercion to `$expr` results, including missing fields.

- Evaluate explicit `$literal` and `$const` operands in change-stream metadata
  comparisons and membership before reporting missing required images.

- Evaluate binary literals in change-stream metadata comparisons and
  membership in `$expr` before reporting a missing required image.

- Evaluate direct filters on fields inside embedded change-stream document
  keys before reporting a missing required image.

- Consider resume token data and collection UUID filters before reporting a
  missing required change-stream image. Integration coverage includes UUID
  filters on standard and expanded streams.

- Evaluate whole change-stream namespace and document key predicates and
  resume token presence before reporting a missing required image.

- Use change-stream cluster timestamps, wall times, and update descriptions
  when evaluating metadata filters before a missing required-image error.
  Preserve the recorded wall time when decoding PostgreSQL journal rows.

- Extend required change-stream image filtering to metadata comparisons,
  membership and negation in `$expr`, and positive comparisons, membership
  and regex after `$redact`. Mixed NOR filters can discard events using exact
  metadata branches.

- Apply change-stream metadata equality in `$expr` and safe scalar
  equality after `$redact` before reporting a missing required image.

- Seek compound hashed index ranges when both endpoints fix the same
  ordinary prefix. Keep full tuple comparisons for bounds spanning prefixes.

- Seek leading hashed keys with fractional double and Decimal128 endpoints
  when their exact ceiling fits in a signed 64-bit integer. Keep equal upper
  hash keys in compound seeks so the remaining keys can decide membership.

- Backfill ordered keys for existing leading hashed indexes when opening a
  shared SQL catalog. The backfill resumes at missing keys and keeps the
  existing equality keys in place.

- Store ordered hash keys in the shared SQL catalog and use them for signed
  integer bounds on leading hashed fields. Older digest-only rows still
  participate in reads and acquire ordered keys when rewritten.

- Honor shared SQL hashed-index find hints and raw hash bounds. Test the
  catalog lookup and bounded reads on DuckDB and Turso.

- Honor native PostgreSQL hashed-index find hints and explicit raw hash
  bounds. Use the chosen index expression for eligible SQL equality and
  signed integer range predicates.

- Seek signed integer ranges on leading hash keys in SQLite, MySQL, and
  MariaDB for hinted find bounds. Continue checking the full BSON interval.

- Honor explicit find bounds on hinted hashed indexes in SQLite, MySQL, and
  MariaDB. Interpret endpoints in index-key order, with raw hash values in
  hashed fields and BSON values in ordinary compound prefixes.

- Honor visible hashed-index names and key patterns in MySQL and MariaDB
  find hints. Seek eligible equality filters and scan the hinted index for
  other filters.

- Honor visible hashed-index names and key patterns in SQLite find hints.
  Seek eligible equality filters and scan the hinted index for other filters.

- Run Decimal128 and BSON undefined hashed-index regressions on DuckDB and
  Turso through the local SQL test runner. Verify those cases on MySQL 8.4
  and MariaDB 12.3, including mixed numeric compound prefixes.

- Preserve matches across Decimal128, integer, and double values in ordinary
  prefixes of compound hashed indexes, including dotted prefixes.

- Refresh older native PostgreSQL hash functions when loading an existing
  schema with hashed indexes. Existing indexes can accept Decimal128 and
  BSON undefined after upgrade.

- Hash Decimal128 values with MongoDB rounding and overflow rules.
  Include both candidate hashes in mixed Decimal128 and double equality
  lookups when equal numbers can hash differently.

- Reject BSON undefined operands in match comparisons and membership
  lists before reading documents. Preserve undefined inside literal arrays,
  documents, and aggregation expressions.

- Hash BSON undefined, including nested occurrences, for
  `$toHashedIndexKey` and hashed index creation and maintenance.

- Treat empty arrays and BSON undefined as equal compound-sort keys so
  later sort fields break ties as in MongoDB.

- Use the same B-tree index key for BSON undefined and empty arrays in
  explicit bounds and sparse unique constraints.

- Match MongoDB nullish handling for BSON undefined in string, regular
  expression, timestamp, BSON size, and object merge expressions.

- Preserve legacy BSON undefined values in wire and SQL storage, including
  nested fields and arrays. Support the Extended JSON undefined wrapper and
  the BSON type alias. Treat undefined as nullish in `$ifNull` while keeping it
  distinct from null for equality queries, as in MongoDB 8.0 and later.

- Parse aggregation `$zip` input and default expressions in query option
  order before checking required inputs and padding rules.

- Validate aggregation `$sortArray` input syntax and sort patterns in query
  order before optimizing the input expression.

- Optimize aggregation `$zip` inputs before defaults, matching MongoDB
  error precedence regardless of the order of options in the query.

- Match MongoDB's option validation and operand optimization order for
  `$map`, `$filter`, and `$reduce`. Skip runtime `$filter` limit evaluation
  for empty arrays and accept positive integral limits within the signed
  32-bit range, including Decimal128 values.

- Defer operand evaluation in `$getField`, `$setField`, and `$unsetField`
  until a document reaches the expression. Validate syntax on empty input
  and skip `$setField` value evaluation when the input is null or missing.

- Fold constant `$and`, `$or`, and `$not` expressions in projections and
  aggregation pipelines. Preserve syntax and constant child errors when a
  decisive operand removes document-dependent work. Treat Decimal128 zero as
  false in aggregation boolean coercion.

- Run MongoDB wire regressions for Turso and DuckDB with
  `./build.sh test-sqlstore-local`, including partial TTL and `collMod`.

- Add ordinary `collMod` TTL edits and atomic expiration rechecks to the shared
  SQL backend. Verify Turso and DuckDB, including partial filters, stale
  candidates, and rollback when a recheck fails.

- Verify ordinary and partial TTL cleanup, TTL edits through `collMod`, and
  index access counter resets on MariaDB 12.3.4 using the MySQL backend. Skip
  a database that is dropped during catalog discovery so other databases
  remain available on startup.

- Add MySQL `collMod` TTL edits by index name or key pattern, including partial
  indexes. Reset the reported fetch count when Performance Schema statistics
  are available. The edit also works with instrumentation disabled.

- Persist ordinary TTL index options on the MySQL backend, including partial
  filters. Recheck the index policy and BSON documents under locks before
  deleting expired records.

- Add native PostgreSQL `collMod` TTL edits by index name or key pattern.
  Record a new usage baseline against PostgreSQL's native scan count. SQLite
  and native PostgreSQL can change the TTL of ordinary partial indexes.

- Persist ordinary TTL index options on native PostgreSQL. Recheck current
  documents and the committed TTL policy under locks before deleting expired
  documents.

- Recheck SQLite TTL candidates against the current document and index policy
  in the deletion transaction. A document updated to a future date or outside
  the partial filter survives cleanup.

- Expire ordinary TTL documents based on indexed BSON date keys, including
  multikey, dotted, and positional paths. Apply partial filters before expiration.
- Match MongoDB's error for index-level TTL changes on time-series collections.

- Add SQLite `collMod.index.expireAfterSeconds` for eligible single-field
  indexes, selected by name or key pattern. Persist the new TTL and reset
  the index's usage counters. TTL cleanup checks the committed index metadata
  before deleting documents.

- Exclude SQLite's internal multikey document fetches from the `_id_` usage
  counter. Explicit indexed `_id` selectors still count, including mixed
  multikey and `_id` branches of an `$or` query.

- Attribute SQLite multikey side-table lookups to the matching registered
  index in `$indexStats` and execution statistics.

- Exclude SQLite explain and TTL cleanup reads from `$indexStats` counters.
  Explain still reports the indexes used by its plan.

- Collect SQLite index usage from collection registration, so the first
  `$indexStats` request includes earlier indexed document queries. Newly created
  indexes start with their own counters.

- Support unique sparse B-tree indexes on native PostgreSQL, including compound
  and multikey indexes. Reject duplicate BSON keys across documents during index
  creation, inserts, and updates.

- Narrow PostgreSQL B-tree scans for string and ObjectID bounds. Bytewise
  database collations use the encoded endpoints. Other collations preserve
  the JSONB string band for exact BSON filtering.

- Use PostgreSQL JSONB B-tree ranges for numeric, Boolean, date, and timestamp
  bounds. Retain possible multikey and alternate numeric encodings for exact
  BSON comparison.

- Honor B-tree index key order and inclusive lower and exclusive upper bounds
  for native PostgreSQL hints, including sparse and multikey indexes.

- Build non-unique sparse B-tree indexes on native PostgreSQL, including compound
  and dotted keys. Apply sparse membership to explicit hints and eligible filters.

- Match dotted regex predicates, options, and negation through canonical array
  positions and literal numeric fields. A terminal array position does not
  match a regex against its individual elements.

- Match embedded-document equality and membership in array elements while
  preserving BSON field order. Dotted predicates honor explicit array positions,
  and SQLite can use eligible sparse indexes for document and array operands.

- Compare dotted range predicates through canonical array positions and literal
  numeric fields. Arrays selected by a terminal position use whole-array ordering.

- Use canonical array positions and literal numeric field names for dotted
  scalar and array equality and membership predicates. Compare arrays selected
  by a terminal position as whole values.

- Evaluate dotted `$exists` across array branches and explicit positions.
  Treat noncanonical numeric components as literal field names.

- Match dotted null predicates through explicit and nested array positions.
  Compare arrays selected by a terminal position as whole values for null-inclusive membership.

- Evaluate field-level `$not` around non-positional dotted null comparisons
  across the whole path, including conjunctions spanning multiple array branches.

- Match missing document branches in non-positional dotted null comparisons.
  Empty intermediate arrays contribute no match, and dotted `$ne: null`
  queries can still find documents with those arrays.

- Automatically select eligible SQLite sparse indexes for dotted predicates,
  including canonical array positions, when the filter guarantees an index entry.

- Select eligible SQLite sparse indexes for top-level scalar range comparisons
  with non-null bounds and for non-null checks using `$ne: null`. Keep array
  values and text-encoded numbers available for exact range comparison.

- Automatically use eligible SQLite sparse indexes when top-level equality,
  membership, or existence predicates guarantee a sparse index entry for each
  match. Handle conjunctions and disjunctions without dropping missing-field matches.

- Support unique sparse B-tree indexes on SQLite. Enforce BSON key uniqueness
  across documents during index creation, inserts, and updates, including
  compound and multikey indexes.

- Honor named and key-pattern index hints on SQLite and MySQL/MariaDB for
  count and aggregation source reads. On SQLite, a sparse hint counts only
  indexed documents, including in driver countDocuments calls.

- Support ordinary non-unique sparse B-tree indexes on SQLite, including
  compound and dotted keys, index metadata, and explicit find hints.
  Unhinted queries still consider documents that have no sparse index key.

- Reject parallel arrays and ambiguous numeric array fields on ordinary
  indexes in the shared SQL backends. Validate existing documents during
  backfill and validate new keys during inserts and updates.

- Reject parallel arrays and ambiguous numeric array fields when creating or
  writing ordinary MySQL and MariaDB B-tree indexes. Serialize index publication
  with document writes so new definitions are validated before they take effect.

- Reject parallel arrays and ambiguous numeric array fields when creating or
  writing ordinary PostgreSQL B-tree indexes. Serialize index creation with
  concurrent document writes.

- Reject parallel arrays when creating or writing ordinary compound SQLite
  B-tree indexes. Paths through the same array still share each array element.

- Use B-tree range seeks for string bounds on SQLite, MySQL, and MariaDB.
  A shared unescaped prefix narrows the scan while exact BSON comparisons
  preserve escaped string and multikey matches.

- Use MySQL and MariaDB B-tree range seeks for bounded finds when both leading
  endpoints are ObjectIDs, Booleans, dates, or timestamps of the same type.
  Preserve exact BSON bounds and matches through arrays.

- Use SQLite B-tree range seeks for bounded finds when both leading
  endpoints are ObjectIDs, Booleans, dates, or timestamps of the same type.
  Preserve exact BSON bounds and matches through arrays.

- Return unbounded hinted finds in BSON index-key order on SQLite, MySQL,
  and MariaDB when no explicit sort is supplied.

- Support inclusive `find.min` and exclusive `find.max` with visible MySQL
  and MariaDB B-tree index hints, including compound and multikey bounds,
  BSON index order, and `explain`.

- Honor named and ordered key-pattern `find` hints for visible MySQL and
  MariaDB B-tree indexes. Report the selected index in `explain`.

- Support forward and reverse `$natural` sort and hints on ordinary MySQL and
  MariaDB collections. Add record IDs to legacy tables when the connection
  can alter them, and report natural sort pushdown in `explain`. Verified on
  MySQL 8.4 and MariaDB 12.3.

- Honor forward and reverse `$natural` sort and hints on shared SQL
  backends and report the scan direction in `explain`.

- Support forward and reverse `$natural` sort and hints on PostgreSQL heap
  collections for `find` and `explain`.

- Reject ambiguous numeric array field names when creating ordinary SQLite
  B-tree indexes or writing documents covered by those indexes.

- Support numeric array positions and numeric document fields in bounded
  SQLite B-tree scans, including compound keys with a multikey sibling.

- Spill large bounded SQLite find sorts to private temporary storage and
  clean up the sort files when the cursor finishes or closes.

- Return unsorted bounded SQLite finds in BSON index-key order. A multikey
  document takes the position of its first index key within the bounds.

- Support inclusive `find.min` and exclusive `find.max` with a visible
  SQLite B-tree index hint, including compound bounds and `explain`.
  As in MongoDB 8.0, an explicit hint is required even with an `_id` equality filter.

- Honor named and key-pattern `find` hints for visible SQLite B-tree indexes
  and report the selected index in `explain`.

- Support `$natural` sort and hints on SQLite document collections and
  capped collections with record order, for `find` and `explain`.

- Bind cursors to their logical sessions. Reject `getMore` from a different
  session and close cursors when their session ends, is killed, or expires.

- Expire sessionless cursors after ten minutes of inactivity and support
  `find.noCursorTimeout` to opt out. Active batches pause idle expiration.

- Limit `find`, `aggregate`, and `getMore` cursor batches by BSON bytes.
  A document deferred to the next batch keeps its place in cursor order.

- Carry the `find` and `aggregate` execution-time budget across ordinary
  cursor batches. Time spent idle between batches does not reduce the budget.

- Honor operation cancellation in JavaScript `$accumulator` callbacks and
  in expressions that compute group and bucket keys.

- Interrupt JavaScript running in local `$where` filters and supported
  `$function` expression paths when an operation is canceled or times out.

- Honor operation cancellation in local query and aggregation `$expr`
  filters, including nested array work inside comparisons and logical clauses.

- Honor operation cancellation within `$map`, `$filter`, and `$reduce`
  expressions in aggregation `$project`, `$set`, and `$addFields`.

- Check operation cancellation during window numeric reductions and moving
  covariance, integral, percentile, and min-max scaling calculations.

- Check operation cancellation while building window partitions, walking range
  and fill coordinates, computing ranks and shifts, and scanning window frames.

- Preserve upstream BSON types in proxy requests in debug builds, including
  during DocumentDB vector rewrites. Return a command error for unsupported
  BSON in native requests.

- Spill document buffers to disk for `$rankFusion` and `$scoreFusion`,
  honoring `allowDiskUse` and reporting spills in execution statistics.

- Report execution statistics for each named input pipeline in
  `$rankFusion` and `$scoreFusion` explain results.

- Add `$scoreFusion` for combining scored selection pipelines using weighted
  averages or a custom expression, with normalization and score details.

- Allow aggregation `$sort` to order results by `score` or
  `vectorSearchScore` metadata in descending order.

- Add `$score` with optional sigmoid or min-max normalization, weighting,
  and score details metadata.

- Add `$rankFusion` for weighted reciprocal-rank fusion of sorted, vector
  search, and geospatial selections, with optional per-pipeline score details.

- Add `$sigmoid` for logistic scaling in aggregation and pipeline updates.

- Enforce MongoDB 8.3's 4096-byte limit on custom `chars` in `$trim`,
  `$ltrim`, and `$rtrim`.

- Add `$serializeEJSON` and `$deserializeEJSON` for Extended JSON conversion
  of BSON types supported by the native handler.

- Add `$createObjectId` to generate a fresh BSON ObjectId per evaluation
  and `$subtype` to read the subtype of BSON binary values in expressions.

- Add MongoDB 8.3 `$hash` and `$hexHash` aggregation expressions for UTF-8
  strings and BSON binary data using MD5, SHA-256, or XXH64.

- Allow the Meteor reconnect integration test to run against an Amazon
  DocumentDB endpoint through a local FerretDB TLS proxy.

- Add `--proxy-documentdb8` to convert BSON binary query vectors to numeric
  arrays while retaining the native Amazon DocumentDB 8.0 search stage.

- Convert BSON subtype 9 query vectors to numeric arrays for Amazon DocumentDB
  5.0 and validate the HNSW dimension limit before forwarding.

- Preserve unrelated BSON fields and pipeline stages during Amazon DocumentDB
  5.0 vector search translation, including BSON values unsupported by local storage.

- Continue filling a change-stream batch from its visible backlog when the
  `getMore` await window expires after a result is available.

- Use the BSON response budget for change-stream `getMore` when `batchSize`
  is zero or omitted.

- Support UUID-matched change-stream `updateLookup` on SQLite and PostgreSQL.
  This prevents lookups from reading a replacement collection with the same name.

- Include the recorded collection UUID in expanded insert, update, replace, and
  delete events on SQLite and PostgreSQL.

- Include enabled pre- and post-image options in expanded collection
  `create` events.

- Apply change-stream metadata filters before required-image errors through
  projections, direct field aliases, and unrelated field edits.

- Skip missing-required-image errors for events excluded by a leading
  change-stream match on operation type, namespace, or document key.

- Disable change-stream pre- and post-images by default on SQLite and PostgreSQL.
  Active journals adopt the new default for future writes when the server restarts.

- Emit expanded `modify` events when `collMod` sets change-stream image
  options on SQLite and PostgreSQL.

- Support toggling `changeStreamPreAndPostImages` with `collMod` on SQLite
  and PostgreSQL. Replayed events retain the image setting from their write.

- Honor explicitly disabled change-stream images in PostgreSQL collection and
  database watches, including journals created before the setting was enforced.

- Honor explicitly disabled change-stream images in SQLite collection and
  database watches. Return null for optional images and `NoMatchingDocument`
  for required images, while preserving update descriptions.

- Persist the collection image setting on SQLite and PostgreSQL and report
  enabled settings in `listCollections`, including after a rename.

- Validate `create.changeStreamPreAndPostImages` and its required boolean
  `enabled` field before creating a collection.

- Label expired change-stream history as `NonResumableChangeStreamError`.

- Validate malformed change-stream resume tokens before opening a journal and
  distinguish missing, incorrectly typed, empty, and unparseable token data.

- Return `InvalidResumeToken` when `resumeAfter` uses an invalidate event token.

- Return `ChangeStreamFatalError` with the `NonResumableChangeStreamError` label
  when a change-stream pipeline removes or changes the event resume token.

- Match MongoDB errors for invalid `$changeStreamSplitLargeEvent` arguments,
  use outside a change stream, and placement before the end of the pipeline.

- Support `$redact` in change-stream pipelines and return MongoDB error
  code 40602 when `$changeStream` appears after the first stage.

- Resolve change-stream `updateLookup` by collection name even after a rename.
  A document with the same key in a recreated collection can satisfy the lookup.

- Accept explicit `allChangesForCluster: false` on collection and database
  change streams and match MongoDB error codes for invalid watch scopes.

- Preserve change streams opened on absent rename destinations on SQLite and PostgreSQL.
  They receive the rename and invalidate events and can restart with `startAfter`.

- Match MongoDB rename replacement events on SQLite and PostgreSQL.
  Report the replaced collection UUID in expanded events and emit a
  single database-level rename. Both collection watches receive the
  rename before invalidation.

- Record detached MySQL rename targets in the namespace transaction
  and retry physical cleanup after restart. Reserve retired physical names
  so delayed cleanup cannot remove a replacement table.

- Support MySQL `renameCollection` with `dropTarget: true` by replacing
  the namespace and search index metadata in one transaction. Remove the
  detached physical table after commit.

- Support atomic `renameCollection` target replacement in the shared SQL
  backend and preserve the source’s documents and named vector indexes.

- Support atomic `renameCollection` with `dropTarget: true` on PostgreSQL,
  preserving the source’s native vector indexes and retiring the target’s
  change stream journal.

- Support atomic `renameCollection` with `dropTarget: true` on SQLite.
  Remove the replaced collection’s vector indexes and preserve the source’s
  identity and indexes.

- Fix MySQL collection renames to allow a free target and reject an
  occupied target under the registry lock.

- Verify that a same-database rename preserves named vector indexes
  and that a replacement at the old name has independent indexes.

- Clean up legacy HANA DocStore search index records after a collection
  drop and check the owner before and after writing new records.

- Remove shared SQL search index metadata in the collection drop transaction
  and reject index writes for dropped collection UUIDs.

- Remove MySQL search index records with the collection metadata and
  reject late writes targeting a dropped collection UUID.

- Remove PostgreSQL search index metadata in the collection drop
  transaction and reject late inserts for a dropped collection UUID.

- Remove SQLite search index catalog records in the collection drop
  transaction and reject late inserts for a dropped collection UUID.

- Derive stable collection UUIDs from the legacy HANA JSON DocStore
  catalog so named vector indexes can use collection-scoped metadata.

- Keep eligible MySQL vector prefilters in storage even when the same
  conjunction contains a numeric condition that needs BSON comparison.

- Accelerate eligible MySQL vector prefilters using ordinary storage
  predicates. Preserve BSON numeric matching by evaluating numeric
  prefilters in the shared scan.

- Push eligible nested `$and` vector prefilters into ordinary SQLite
  and PostgreSQL queries, including vector searches inside `$unionWith`.
  Verify filtering before the vector limit against both live backends,
  including native HNSW conjunctions on PostgreSQL with pgvector.

- Defer document-dependent `$mergeObjects` validation in aggregation
  `$expr` matches until a document reaches the filter.

- Defer array selection operands until a document reaches the expression.
  Fold constant `$mergeObjects` expressions without evaluating
  document-dependent merges against a sample document.

- Report MongoDB error 40400 for invalid `$mergeObjects` expressions
  and error 5911200 for invalid inputs in `$group` and `$bucket`.
  Invalid inputs in `$bucketAuto` return error 8745900. Verify
  error 40400 for document and range windows against MongoDB 8.3.
  Verify that expression evaluation and validation proceed from left to right.

- Reject locale-specific collations on text, planar geospatial, and
  default `_id` indexes. Preserve collation metadata on `2dsphere` indexes.

- Report effective locale defaults in `listIndexes`, including numeric
  strength and collation version. Omit explicit binary metadata from older indexes.

- Include effective collation in index conflict checks. Allow differently
  named indexes with the same keys and distinct collations.

- Validate index collation documents before storing locale metadata.
  Verify that hashed index creation accepts explicit binary collation.

- Accept explicit binary collation on collection creation. Validate and
  normalize binary collation on new indexes to the implicit default.

- Accept explicit binary collation on `update`, `delete`, and
  `findAndModify`, including write explains. Report invalid collation
  options per operation in update and delete batches.

- Accept explicit binary collation on `find`, `count`, and `distinct`
  and validate it in their explain commands.

- Accept explicit binary collation (`locale: "simple"`) on aggregation
  commands and validate collation specifications before executing the pipeline.
  Accept Decimal128 values for collation strength with numeric truncation.
  Validate collation in aggregation explain for read pipelines and write
  targets as well.

- Preserve MongoDB tie ordering and eviction for equal values in
  `$minN` and `$maxN`. Keep only the selected candidates in the ranking heap.

- Accept Decimal128 counts and match MongoDB validation codes for
  `$firstN`, `$lastN`, `$minN`, and `$maxN`. Require an object specification
  and validate the count before evaluating the input array.

- Match MongoDB Decimal128 fractional power rounding in tested extreme
  cases by rounding the leading exponential before applying its correction.
  Cover large results, subnormal results, overflow, and underflow. Verify
  exact rounding for the smallest positive Decimal128 input and for bases
  immediately above and below one.

- Preserve NaN signs and canonical payload bits during BSON double and
  Decimal128 conversions. Match MongoDB's handling of noncanonical
  payloads and signaling Decimal128 NaNs.

- Match Decimal128 rounding and result types for mixed numeric covariance
  windows. Update the means and covariance term as pairs enter and leave
  the frame, including when a Decimal128 intermediate outlasts its input.

- Match MongoDB's `$integral` rounding and Decimal128 exponent in mixed
  numeric windows. Compute trapezoids with BSON arithmetic and maintain a
  running total as segments enter and leave the frame.

- Reject an empty `sortBy` in `$top`, `$bottom`, `$topN`, and `$bottomN`
  accumulators with the MongoDB 8.3 error.

- Resolve dotted `$sortArray` keys by following each path component, as
  MongoDB 8.3 does. MongoDB 8.0 through 8.2 prefer a literal dotted field
  name when one exists.

- Match MongoDB 8.3 array ranking expressions `$top`, `$bottom`, `$topN`,
  and `$bottomN`. Default to ascending sort on complete BSON values, validate
  literal sort patterns before execution, and align null handling and count errors.

- Compare whole BSON values in `$sortArray`, including arrays used as sort
  keys. Prefer literal dotted keys and resolve explicit array indexes without
  implicitly traversing array elements.

- Validate literal `$sortArray` patterns before reading documents. Match
  MongoDB's option and operand error codes, accept Decimal128 directions, and
  preserve runtime input validation while folding expressions inside the input.

- Validate unused sort patterns in value-only `$fill` without executing
  them. Match MongoDB 8.3 sort syntax, including metadata sorts, numeric
  directions, and duplicate path rejection. Verify the difference from
  MongoDB 8.0, which accepts malformed unused sort and partition options.

- Match MongoDB's inclusion and exclusion rules in nested `$project`
  specifications. Validate projection mode before folding expressions, support
  Decimal128 selection flags, and apply the whole-field `_id` exception only
  to inclusion and exclusion flags.

- Validate `$unset` paths as an exclusion projection, matching MongoDB's
  error messages for invalid paths, positional syntax, and collisions.

- Support computed `$project` paths through arrays and nested arrays.
  Preserve sibling selections and evaluate expressions against the original
  input document for each projected element.

- Support partial `_id` projections in `$project`, including nested
  inclusion and exclusion syntax and computed `_id` subfields.

- Reject conflicting and duplicate `$project` paths with MongoDB collision
  errors. Apply nested inclusions, exclusions, and computed document fields
  alongside dotted projection paths.

- Validate `$project` paths and nested projection objects before folding
  expressions. Match MongoDB's errors for empty sub-projections and invalid
  paths while accepting permitted dollar-prefixed names and names ending in a
  literal dollar sign.

- Reject conflicting assignment paths, dotted keys in nested assignments,
  and malformed expression objects in `$set` and `$addFields` during validation.

- Match MongoDB's output field-path validation in `$set` and `$addFields`.
  Check dotted path components and report invalid paths before folding
  assignment expressions.

- Validate the constant right-hand operand of `$setIsSubset` before reading
  documents and reuse its prepared set during evaluation. Match MongoDB's
  operand evaluation order and error codes for invalid array operands.

- Validate constant `$setEquals` operands before reading documents. Reuse
  the first constant set, reject missing and null runtime operands, and stop
  evaluation after the first unequal set.

- Reuse compiled constant aggregation regular expressions across documents,
  including when evaluating the expression through lexical bindings.

- Validate constant patterns and options in `$regexMatch`, `$regexFind`, and
  `$regexFindAll` before reading documents. Match MongoDB's error codes for
  invalid flags, invalid patterns, and embedded null bytes. Evaluate
  document-dependent patterns and options when processing each document.

- Match MongoDB's `$bucketAuto` `POWERSOF2` rounding near powers of two.
  Use logarithmic rounding for doubles and Decimal128, exact bit arithmetic
  for integers, and reject infinity. Verify preferred-number rounding at the
  smallest subnormal double and at Decimal128 limits.

- Match MongoDB binary64 boundary rounding in `$bucketAuto` preferred-number
  series for BSON doubles and integers, including integers beyond exact double
  precision and boundaries that overflow to infinity.

- Support `$unwind` document options for array indexes and preservation of
  null, missing, and empty values. Stream unwound results and preserve
  sibling fields, including when the input has no `_id`.

- Resolve dotted references such as `$$NOW.field` to missing values in
  aggregation. Verify the command timestamp is shared by `$documents`,
  nested pipelines, and subsequent cursor batches.

- Bind aggregate command `let` constants in pipeline expressions,
  including filters, projections, groups, and nested branches. Preserve
  local `$lookup.let` shadowing and the bindings used by cursor batches.

- Validate aggregation variable scopes before constant folding. Undefined
  references are rejected in empty pipelines and nested lookup, facet,
  and union pipelines.

- Support MongoDB 8.3's zero-based `$$IDX` and `arrayIndexAs` bindings
  in `$map`, `$filter`, and `$reduce`. Support `as` and `valueAs` in
  `$reduce` and preserve lexical scope in nested expressions.

- Use MongoDB 8.3's default vector expansion memory budget. Check the
  serialized BSON size of aggregate results on the initial batch and
  subsequent cursor reads.

- Support MongoDB 8.3 conversion between BSON arrays and binary vector
  subtype 9, including packed bits, INT8, and FLOAT32 with byte ordering.

- Support MongoDB 8.3 conversion of JSON strings to BSON arrays and
  documents. Preserve field order, keep the last value for duplicate
  fields, and choose BSON numeric types from the JSON tokens.

- Support MongoDB 8.3 string conversion of BSON arrays, documents, regular
  expressions, and timestamps. Arrays and documents use compact JSON-style
  output with BSON-specific leaf values rendered as strings.

- Support MongoDB 8.3's `$convert.base` for bases 2, 8, 10, and 16 when
  converting between strings and numeric types. Verify numeric binary
  byte order against MongoDB 8.3.18 and document the version difference
  for binary subtype retagging.

- Defer document-dependent conversions in `$project` until input is read.
  Continue to validate `$convert` options and fold constant conversions
  even for pipelines with empty input.

- Accept exact Decimal128 BSON type codes in `$convert`. Report malformed
  targets as argument errors and route unsupported conversions to valid
  BSON targets through `onError`.

- Align `$convert` operand evaluation and format validation order with
  MongoDB, including `onNull` when the input and target are both null.

- Match MongoDB 8.0.29 binary subtype validation in `$convert`, including
  exact Decimal128 integers and rejection of output subtypes 2, 6, and 7.

- Match MongoDB Base64 decoding in `$convert`, including optional Base64URL
  padding, ignored unused bits, and rejection of line breaks.

- Match MongoDB's NaN insertion and removal when calculating sliding
  `$percentile` and `$median`. Use the grouped approximation for windows
  with an unbounded lower edge.

- Validate unused partition expressions in value-only `$fill` without
  evaluating their constant operands.

- Distinguish missing fields from explicit nulls in object-valued `$fill`
  partition keys. Resolve dotted partition fields through arrays.

- Preserve input order for value-only `$fill` stages and skip per-document evaluation
  of unused partition expressions.

- Preserve existing non-null fields in `$fill` value expressions, make
  method-filled fields visible to those expressions, and reject empty output.

- Generate explicit unpartitioned `$densify` ranges even when no input
  document has a numeric or date value.

- Preserve missing results from computed `$graphLookup.startWith`
  expressions so they do not match null foreign keys.

- Match MongoDB numeric array paths in `$graphLookup`, including nested
  arrays selected by index and regular-expression lookups.

- Validate `$graphLookup` traversal predicates before reading documents.
  Reject malformed predicates and unsupported query extensions even when
  the foreign collection is empty.

- Accept whole Decimal128 `$graphLookup` depth limits and match Decimal128
  traversal keys after spilling to disk.

- Require constant `initArgs` for JavaScript `$accumulator` in `$bucketAuto`,
  including when the input is empty.

- Support JavaScript `$accumulator` in `$group`, `$bucket`, and `$bucketAuto`
  with string function bodies, per-group state, and optional finalization.

- Evaluate constant `$bucket` boundaries and defaults, validate BSON type
  families, and sort the default bucket by its key.

- Match MongoDB `$bucketAuto` argument validation, accept whole Decimal128
  bucket counts in range, and produce the default count for empty output.

- Match MongoDB bucket sizes in `$bucketAuto` without granularity and
  compare array-valued group keys as whole BSON values.

- Support preferred-number and powers-of-two granularity in `$bucketAuto`.
  Preserve accumulator names when folding constant `$bucket` and
  `$bucketAuto` output operands.

- Support Decimal128 numeric bounds, values, and steps in `$densify`,
  including whole Decimal128 steps for date ranges.
- Accept NaN and infinite sort keys and readings in `$linearFill` and the
  `$fill` linear method, using BSON arithmetic for interpolation.
- Support Decimal128 sort keys and readings in `$linearFill` and the
  `$fill` linear method.
- Support Decimal128 sort keys and readings in windowed `$integral`,
  including decimal trapezoids in sliding frames.
- Support Decimal128 sort keys and input values in windowed `$derivative`.

## [v1.127.0](https://github.com/wekan/FerretDB/releases/tag/v1.127.0) (2026-12-15)

- Accept Decimal128 observations and percentile probabilities in `$median`
  and `$percentile`, with double results.

- Support Decimal128 `$sin`, `$cos`, and `$tan`, including angle reduction
  across the full Decimal128 input range.

- Support Decimal128 arcsine and arccosine in `$asin` and `$acos`.

- Support Decimal128 arctangent in `$atan` and mixed numeric `$atan2`.

- Support Decimal128 inputs and results in `$asinh` and `$acosh`.

- Support Decimal128 inputs and results in `$sinh` and `$cosh`.

- Support Decimal128 inputs and results in `$tanh` and `$atanh`.

- Support Decimal128 angle conversion in `$degreesToRadians` and
  `$radiansToDegrees`.

- Bind SQLite JSON paths as query parameters for `$elemMatch`. Check
  array counts and indexes before conversion, keep byte offsets in
  64-bit arithmetic, and extract the BSON timestamp increment explicitly.
  These changes address CodeQL reports 49 through 58.

- Include Decimal128 pairs in windowed population and sample covariance,
  preserving decimal precision in finite inputs and results.

### Fixed

- **Match standard deviation behavior across window frame types.**
  Left-unbounded windows use the group accumulator's double arithmetic.
  Removable population windows return an integer zero for one finite
  value and return null while any non-finite value is in the frame.
  by @xet7. Thanks to xet7.

### Added

- **Support Decimal128 exponential moving averages.**
  `$expMovingAvg` uses decimal arithmetic and accepts Decimal128
  inputs and weights. The result becomes Decimal128 when the
  partition first contributes a Decimal128 input.
  by @xet7. Thanks to xet7.

## [v1.126.0](https://github.com/wekan/FerretDB/releases/tag/v1.126.0) (2026-12-15)

### Fixed

- **Default omitted binary subtypes and retain exact Decimal128 quotient scale.**
  Binary conversions use subtype 0 when a target subtype is absent.
  Exact decimal division and averaging keep the preferred exponent
  without padding the result to 34 digits.
  by @xet7. Thanks to xet7.

### Added

- **Include Decimal128 in standard deviation calculations.**
  `$stdDevPop` and `$stdDevSamp` include decimals in group, window,
  and expression forms using double arithmetic. Windows containing
  non-finite numeric inputs return null.
  by @xet7. Thanks to xet7.

- **Preserve Decimal128 results in `$pow`.**
  Supports mixed decimal and non-decimal operands, integral and
  fractional exponents, and special values.
  by @xet7. Thanks to xet7.

- **Preserve Decimal128 in square roots, exponentials, and logarithms.**
  `$sqrt`, `$exp`, `$ln`, `$log10`, and `$log` use decimal
  arithmetic for decimal inputs and validate their mathematical domains.
  by @xet7. Thanks to xet7.

- **Support Decimal128 rounding and remainder expressions.**
  `$abs`, `$ceil`, `$floor`, `$round`, `$trunc`, and `$mod` keep
  decimal results. Decimal remainder uses exact coefficient arithmetic
  even when the intermediate quotient exceeds Decimal128 precision.
  by @xet7. Thanks to xet7.

- **Preserve Decimal128 results in `$sum` and `$avg`.**
  Grouped, windowed, and expression calculations combine decimal inputs
  with compensated integer and double totals at Decimal128 precision.
  by @xet7. Thanks to xet7.

- **Support Decimal128 in basic aggregation arithmetic.**
  `$add`, `$subtract`, `$multiply`, and `$divide` preserve Decimal128
  results. Decimal date offsets round to the nearest millisecond with
  ties to even.
  by @xet7. Thanks to xet7.

- **Convert BSON Decimal128 values in aggregation expressions.**
  `$toDecimal` and `$convert` accept strings, numbers, booleans, and dates.
  Decimal inputs can also convert to integers, doubles, booleans, and
  dates with MongoDB-compatible rounding and range errors.
  by @xet7. Thanks to xet7.

- **Store and return BSON Decimal128 values without losing precision.**
  Preserves all 128 bits through the wire and the storage format,
  including nested values. Supports decimal type inspection and
  conversion to strings.
  by @xet7. Thanks to xet7.

- **Validate `$zip` options before optimizing their operands.**
  Malformed options report their own errors even when a nested constant
  expression would fail. Constant operands fold before reading documents,
  while input arrays are type-checked during execution.
  by @xet7. Thanks to xet7.

- **Decode BSON binary values with `$toInt`, `$toLong`, and `$toDouble`.**
  The numeric shorthands use little-endian byte order and the same
  length checks as `$convert`.
  by @xet7. Thanks to xet7.

- **Convert numbers and BSON binary values with `$convert`.**
  Supports int, long, and double in both directions. The `byteOrder`
  option defaults to little endian and also accepts big endian.
  by @xet7. Thanks to xet7.

- **Convert binary input with `$toString`.**
  The shorthand and `$convert` with `format: "auto"` format 16-byte subtype 4
  UUIDs as UUID strings and encode other binary values as Base64.
  by @xet7. Thanks to xet7.

- **Support binary formats and subtype targets in `$convert`.**
  Convert strings and BSON binary values using UUID, hex, UTF-8, Base64,
  and Base64URL. Binary-to-string conversion also supports automatic
  format selection. Binary-to-binary conversion follows MongoDB 8.0.
  by @xet7. Thanks to xet7.

- **Support the `$toUUID` aggregation expression.**
  Converts canonical UUID strings to BSON binary subtype 4, folds
  constant inputs, and follows MongoDB 8.0 binary conversion behavior.
  by @xet7. Thanks to xet7.

- **Compare arrays selected by a numeric foreign lookup path as whole values.**
  A scalar selected by an intermediate array index contributes no key.
  Missing document fields along the remaining path still contribute null.
  by @xet7. Thanks to xet7.

- **Resolve numeric components in dotted lookup keys.**
  Local paths use canonical array positions. Foreign paths consider
  both the position and numeric field names in embedded documents.
  Numeric foreign paths use FerretDB matching over the full source.
  by @xet7. Thanks to xet7.

- **Match null when a local lookup path yields no keys.**
  Empty local arrays contribute no keys. If all branches yield no
  keys, the join uses null. A nested empty array remains an array key.
  by @xet7. Thanks to xet7.

- **Match null keys through missing document branches in dotted lookups.**
  Dotted foreign paths preserve missing document fields as null even
  when other branches contain values. An intermediate empty array
  or scalar array element contributes no key.
  by @xet7. Thanks to xet7.

- **Match nested array keys in equality lookups.**
  A nested local array can match an entire foreign array or an array
  element, including through dotted foreign paths.
  by @xet7. Thanks to xet7.

- **Write lookup results to dotted output paths.**
  Both forms of `$lookup` preserve sibling fields under existing
  documents and replace scalar or array parents with nested documents.
  by @xet7. Thanks to xet7.

- **Match missing keys as null in simple equality lookups.**
  Both forms of equality lookup match missing fields with explicit null
  and with other missing fields.
  by @xet7. Thanks to xet7.

- **Match dotted lookup keys through arrays of embedded documents.**
  Simple and pipeline-form equality joins traverse arrays on both sides
  and return each matching foreign document once.
  by @xet7. Thanks to xet7.

- **Use SQLite indexes for dotted foreign lookup fields.**
  Dotted equality joins and leading equality matches use the backend's
  candidate filter while retaining unresolved paths for residual matching.
  by @xet7. Thanks to xet7.

- **Use storage indexes for top-level foreign equality join keys.**
  Simple and pipeline-form `$lookup` narrow candidates for scalar string
  and ObjectID keys. Foreign array matches are preserved, and disabling
  pushdown retains a single full-source read.
  by @xet7. Thanks to xet7.

- **Push leading lookup equality matches on top-level foreign fields into storage.**
  Literal and correlated expression matches can use registered indexes.
  Array candidates still pass through the original match semantics.
  by @xet7. Thanks to xet7.

- **Push leading foreign `_id` matches into lookup storage reads.**
  Literal equality and correlated `$expr` equality on string or ObjectID
  values can use the foreign index. The subpipeline still runs its match.
  by @xet7. Thanks to xet7.

- **Use indexed foreign `_id` reads for equality lookups with subpipelines.**
  Cache candidates for up to 256 distinct string or ObjectID keys and
  evaluate the correlated pipeline separately for each outer document.
  by @xet7. Thanks to xet7.

- **Push bounded scalar `_id` lookups into foreign storage.**
  Simple equality joins batch up to 256 distinct string or ObjectID keys.
  Explain reports delivered candidates and available index names. Other
  lookup inputs retain the full-source path.
  by @xet7. Thanks to xet7.

- **Report MySQL indexes used by `find`, `count`, and `distinct` explain.**
  Execution explain reports registered index names from MySQL's selected
  keys, including hashed indexes and constant primary lookups.
  by @xet7. Thanks to xet7.

- **Report PostgreSQL indexes used by `find`, `count`, and `distinct` explain.**
  Execution explain reports registered index names from PostgreSQL's plan
  for the executed read, including bitmap index scans.
  by @xet7. Thanks to xet7.

- **Report SQLite indexes used by `find`, `count`, and `distinct` explain.**
  Execution explain reports registered index names from the SQL statement
  plan, including hashed indexes and reads that return no documents.
  by @xet7. Thanks to xet7.

- **Report candidates read by `find`, `count`, and `distinct` explain.**
  `nCandidatesRead` measures documents delivered by storage before the
  remaining query processing. A fast count reads zero candidate documents.
  by @xet7. Thanks to xet7.

- **Validate collation options in `$merge` explain.**
  Reject invalid option types, values, and combinations before checking
  indexes. Compare explicit default options and ICU versions consistently
  with implicit index collation defaults.
  by @xet7. Thanks to xet7.

- **Validate collation locale IDs in `$merge` explain.**
  Reject invalid locale names and types before choosing destination indexes,
  including when the destination does not exist.
  by @xet7. Thanks to xet7.

- **Expand inline `$unionWith` sources in explain.**
  Planner and skipped branches show the logical source stages. Executed
  branches measure source output, including repeated correlated invocations.
  Inline `$lookup` retains its submitted `$documents` stage.
  by @xet7. Thanks to xet7.

- **Expand the `$documents` source in collectionless aggregation explain.**
  Planner and execution modes show the queue, projection, unwind, and root
  replacement. Execution reports how many inline documents were consumed.
  by @xet7. Thanks to xet7.

- **Defer foreign reads in `$unionWith` branches.**
  Scoped union collections and nested lookup sources open only when the
  union branch is reached.
  by @xet7. Thanks to xet7.

- **Stream `$unionWith` and start subpipelines on demand.**
  A downstream limit can skip or stop reading a union branch. Explain
  reports subpipeline execution statistics only when the branch starts.
  by @xet7. Thanks to xet7.

- **Support `$facet` inside scoped `$lookup` pipelines.**
  Branches inherit lookup variables, bind their own foreign collections,
  and accumulate per-stage explain statistics across correlated invocations.
  by @xet7. Thanks to xet7.

- **Bind foreign collections inside `$facet` branches.**
  `$lookup` and `$unionWith` read their foreign collections in facet
  branches. Explain includes the foreign scan counts for branch lookups.
  by @xet7. Thanks to xet7.

- **Report foreign collection scans and index counters for `$lookup` explain.**
  An existing foreign collection is scanned once by the unfiltered prefetch.
  Empty collections count as scans and missing collections count as zero.
  The prefetch examines no MongoDB index keys.
  by @xet7. Thanks to xet7.

- **Report foreign documents examined by `$lookup` in explain.**
  `totalDocsExamined` counts documents loaded from the foreign collection,
  once per lookup stage, even when no outer input reaches that stage.
  by @xet7. Thanks to xet7.

- **Report execution statistics for `$lookup` subpipelines in explain.**
  Stage counters and elapsed-time estimates include repeated correlated
  invocations, including nested lookups and inline sources.
  by @xet7. Thanks to xet7.

- **Report execution statistics for `$unionWith` subpipelines in explain.**
  Collection-backed and inline subpipelines report their stage counts and
  elapsed-time estimates, including a leading `$documents` source.
  by @xet7. Thanks to xet7.

- **Report execution statistics for `$facet` branches in explain.**
  Each submitted branch stage reports its own output count and elapsed-time
  estimate. The outer `$facet` stage still reports its final output count.
  by @xet7. Thanks to xet7.

- **Report dry-run execution statistics for `findAndModify` explain.**
  Explain uses the normal sorted selection and reports the delete, update,
  or upsert counters and whether the operation would return a document.
  by @xet7. Thanks to xet7.

- **Report dry-run execution statistics for single-operation `update` explain.**
  Explain evaluates updates safely and reports matched, would-modify, and
  would-upsert counts. Like MongoDB, would-modify includes matched no-ops.
  by @xet7. Thanks to xet7.

- **Report dry-run execution statistics for single-operation `delete` explain.**
  Explain uses the normal delete selection path, honors the operation's
  filter and limit, and reports `nWouldDelete` without applying deletions.
  by @xet7. Thanks to xet7.

- **Report aggregation explain statistics for terminal `$out` and `$merge`.**
  Execution modes measure the stages before the write and leave the
  destination collection untouched.
  by @xet7. Thanks to xet7.

- **Report per-stage statistics for collection-backed aggregation explain.**
  Execution modes annotate the submitted stages with consumed output counts
  and elapsed-time estimates, including blocking stages and metadata sources.
  by @xet7. Thanks to xet7.

- **Report per-stage statistics for collectionless `$documents` explain.**
  Execution modes annotate the submitted stages with output counts and
  elapsed-time estimates from the actual pipeline.
  by @xet7. Thanks to xet7.

- **Explain collectionless aggregation.** Nested `aggregate: 1` commands
  show the submitted stages without consulting a collection planner.
  Execution modes report the final output count and elapsed time.
  by @xet7. Thanks to xet7.

- **Report execution statistics for read-only collection aggregation.**
  Explain runs the pipeline to completion and reports final output count
  and elapsed time. Pipelines containing write stages or change streams
  continue to receive planner information.
  by @xet7. Thanks to xet7.

- **Report execution statistics for `distinct` explain.** Execution modes
  report elapsed time and the number of matching documents consumed by the
  distinct stage. The command and explain share filtering and value extraction.
  by @xet7. Thanks to xet7.

- **Report execution statistics for `count` explain.** Execution modes
  report the count and skip totals in the count stage, along with elapsed
  time. Plain counts and explain share the count implementation.
  by @xet7. Thanks to xet7.

- **Report execution statistics for `find` explain.** Execution modes run
  the normal find pipeline and report success, returned document count, and
  elapsed execution time without opening a client cursor.
  by @xet7. Thanks to xet7.

### Fixed

- **Keep the collation reference in the aggregation documentation.**
  The release audit no longer flags a documentation link in the
  `$merge` planner. The source checks and collation rules are unchanged.
  by @xet7. Thanks to xet7.

- **Preserve nested array elements in aggregation set expressions.**
  Set operations distinguish arrays from their members while deduplicating
  equal whole arrays, including across BSON numeric types.
  by @xet7. Thanks to xet7.

- **Compare complete BSON arrays in aggregation expressions.**
  Comparison operators use BSON type order and compare arrays
  lexicographically. Expression `$in` checks whole values.
  by @xet7. Thanks to xet7.

- **Validate nested variable scopes in `$merge.whenMatched` explain.**
  Explain checks nested `$lookup`, `$facet`, and `$unionWith` pipelines, and
  limits `$lookup.let` declarations to the corresponding subpipeline.
  by @xet7. Thanks to xet7.

- **Honor the outer `explain.maxTimeMS` deadline.** The deadline covers
  backend planning and execution and returns `MaxTimeMSExpired` when it
  expires. Invalid values return MongoDB-compatible parse errors.
  by @xet7. Thanks to xet7.

- **Normalize locale defaults for `$merge` destination index checks.**
  Explain accepts matching collations that express the same options through
  omitted or explicit defaults, including locale-specific defaults.
  by @xet7. Thanks to xet7.

- **Validate `$out.timeseries` options during explain.** Explain checks
  required fields, BSON types, granularity, and bucket bounds. Cross-field
  checks that MongoDB applies when creating the destination remain deferred.
  by @xet7. Thanks to xet7.

- **Check the destination index for explicit `$merge.on` keys in explain.**
  Explain requires a matching unique index with the same keys, without a
  partial filter, and permits the default `_id` key on a new destination.
  The check reads metadata only.
  by @xet7. Thanks to xet7.

- **Validate `$merge.whenMatched` pipelines in explain.** Check stage
  syntax and variable declarations, including the default `$$new` and
  explicit `let` bindings, without evaluating the matched pipeline.
  by @xet7. Thanks to xet7.

- **Validate `$out` and `$merge` explain options.** Explain checks
  destination fields, merge keys, mode combinations, and reserved variables
  before evaluating the read pipeline.
  by @xet7. Thanks to xet7.

- **Validate `explain` verbosity.** Unknown mode names and invalid BSON
  types now return MongoDB-compatible errors. An omitted or null mode
  uses the default.
  by @xet7. Thanks to xet7.

- **Use `count.query` and `distinct.query` in explain plans.**
  Explain validates these requests with their command parsers and passes the
  query to the backend planner when pushdown is enabled.
  by @xet7. Thanks to xet7.

- **Match MongoDB's `$setField` and `$unsetField` validation.**
  Both require constant string keys and validate their options before reading
  documents. A missing `$setField` value removes the key, while BSON null
  remains an explicit value.
  by @xet7. Thanks to xet7.

- **Match MongoDB 8.0's `$getField` lookup behavior.** Evaluate computed
  field names, validate the option document, and preserve the distinction
  between missing results and null.
  by @xet7. Thanks to xet7.

- **Match MongoDB's `$zip` option validation and default expressions.**
  Invalid specifications produce errors before reading documents. Inputs
  are evaluated in order, and padding defaults can refer to fields or
  contain other expressions.
  by @xet7. Thanks to xet7.

- **Skip sort-key generation for exact `_id` finds.** Eligible literal
  identifier queries still validate the sort specification, then skip
  key generation when the filter returns at most one row. Other query
  shapes retain normal sorting.
  by @xet7. Thanks to xet7.

- **Keep compound sort fields correlated across arrays.** Find,
  aggregation sorting, and ranked selections choose compound keys from
  the same array element. Parallel arrays and ambiguous numeric paths
  report MongoDB-compatible command errors.
  by @xet7. Thanks to xet7.

- **Sort dotted paths through arrays.** Find and aggregation sorting
  select the minimum or maximum key from the path's array branches.
  Window ranking preserves the nested arrays produced by aggregation
  field paths when comparing ties.
  by @xet7. Thanks to xet7.

- **Rank window rows by their sort keys.** `$rank` and `$denseRank`
  tie rows with the same selected array sort key, including scalar and
  array values that sort together. The three rank functions require one
  sort field and reject arguments and explicit window bounds.
  by @xet7. Thanks to xet7.

- **Preserve mixed numeric precision in `$sum` and `$avg`.** Expressions,
  groups, and windows use compensated floating-point totals to retain
  small contributions during cancellation. Integer sums preserve BSON
  result types and widen as needed. Group accumulators stream their
  inputs, and `$sum` traverses an array returned by a single expression.
  by @xet7. Thanks to xet7.

- **Match MongoDB 8.0 subtraction, multiplication, and remainder.**
  Promote overflowing integer arithmetic to double, return one for an
  empty `$multiply`, and report MongoDB's `$mod` type error code.
  `$subtract` also accepts two dates or a date and a millisecond offset.
  by @xet7. Thanks to xet7.

- **Match MongoDB 8.0 trigonometric validation.** Check circular and
  inverse function domains, preserve NaN, and report argument-specific
  errors for `$atan2`. Angle conversions avoid intermediate overflow
  when their results fit in a double.
  by @xet7. Thanks to xet7.

- **Match MongoDB 8.0 unary arithmetic validation.** `$sqrt`, `$ln`,
  and `$log10` report domain errors while preserving NaN. `$abs`,
  `$ceil`, and `$floor` preserve integer precision. `$abs` widens the
  minimum int32 result and reports overflow for the minimum int64.
  by @xet7. Thanks to xet7.

- **Match MongoDB 8.0 logarithm and power behavior.** `$log` and
  `$pow` report operand-specific errors for invalid types and domains.
  `$pow` computes integer results exactly where representable and
  promotes results outside int64 to doubles.
  by @xet7. Thanks to xet7.

- **Match MongoDB 8.0 rounding for integers and doubles.** `$round` uses
  ties-to-even and `$trunc` rounds toward zero. Preserve integer precision,
  validate the place argument, and match the tested double quantization,
  signed zero, numeric promotion, and overflow behavior.
  by @xet7. Thanks to xet7.

- **Index constant arrays for `$indexOfArray`.** Prepare the array once
  for a find or aggregation projection and use binary search for each
  document-dependent lookup. Preserve original positions and choose the
  first equal element inside the requested bounds, including duplicates.
  Mixed numeric comparisons sort NaN before other numbers.
  by @xet7. Thanks to xet7.

- **Match MongoDB 8.0 trim behavior.** `$trim`, `$ltrim`, and `$rtrim`
  use MongoDB's default whitespace set, validate the argument object and
  custom character set, and trim custom characters by their original bytes.
  by @xet7. Thanks to xet7.

- **Match MongoDB 8.0 string case comparison.** `$strcasecmp` coerces
  supported operands to strings and folds ASCII letters before comparing
  bytes. Document-dependent case expressions validate operands as documents
  are read. `$toUpper` and `$toLower` preserve non-ASCII bytes.
  by @xet7. Thanks to xet7.

- **Match MongoDB 8.0 substring arguments.** `$substr`, `$substrBytes`,
  and `$substrCP` coerce supported inputs to strings and report MongoDB
  errors for invalid numeric bounds. Byte substrings reject offsets inside
  UTF-8 characters and accept fractional bounds by truncating toward zero.
  by @xet7. Thanks to xet7.

- **Match MongoDB 8.0 code-point operations on malformed UTF-8.**
  `$strLenCP` counts non-continuation bytes, `$indexOfCP` checks the
  full input for unexpected continuation bytes, and `$substrCP` preserves
  the original bytes and validates the boundaries it traverses.
  by @xet7. Thanks to xet7.

- **Match MongoDB 8.0 string search bounds.** `$indexOfBytes` and
  `$indexOfCP` validate search operands and bounds with the MongoDB error
  codes. Preserve the different end-bound rules for bytes and code points.
  by @xet7. Thanks to xet7.

- **Match MongoDB 8.0 string replacement behavior.** `$replaceOne` and
  `$replaceAll` return null for null or missing operands, report
  argument-specific errors, and defer operand type validation until a
  document is read. An empty `$replaceAll` search inserts at byte boundaries.
  by @xet7. Thanks to xet7.

- **Match MongoDB regex anchors around final newlines.** Query and
  aggregation regexes use PCRE2 anchor semantics, including matching `$`
  before a final newline and excluding a trailing empty line from multiline
  `^` matches. by @xet7. Thanks to xet7.

- **Match MongoDB's `$indexOfArray` operand validation and equality.** Validate
  constant array inputs before scanning, reject invalid bounds, and compare
  array elements without treating a nested array as a scalar match.
  by @xet7. Thanks to xet7.

- **Match MongoDB's projection timing for constant array expressions.** Fold
  supported array search, set, range, conversion, minimum and maximum
  expressions, and defer operators such as `$zip` until a document is read.
  Check the 100 MiB `$range` memory limit before allocating.
  by @xet7. Thanks to xet7.

- **Fold constant string searches and substrings before reading documents.**
  Match MongoDB's error timing for `$indexOfBytes`, `$indexOfCP`, `$substr`,
  `$substrBytes`, and `$substrCP` in projections.
  by @xet7. Thanks to xet7.

- **Report nested time-series bucket bounds.** SQLite merges minimum and
  maximum values by document field and array position in bucket control data.
  by @xet7. Thanks to xet7.

- **Count documents in SQLite time-series bucket namespaces.** Whole-namespace
  counts now read the bucket catalog and agree with `find()`.
  by @xet7. Thanks to xet7.

- **Count time-series metadata once per SQLite bucket.** Repeated metadata no
  longer causes early size rollover. Existing bucket summaries upgrade on
  the next insert or retention pass without changing bucket membership.
  by @xet7. Thanks to xet7.

- **Return MongoDB's geospatial key extraction error for invalid `2dsphere` locations.**
  Index creation and writes report error code 16755.
  by @xet7. Thanks to xet7.

### Added

- **Support dates in `$add`.** Accept one date and numeric millisecond
  offsets, round fractional offsets in evaluation order, and report
  duplicate dates and date overflow. Numeric `$add` now promotes its
  running total as MongoDB 8.0 does.
  by @xet7. Thanks to xet7.

- **Support regex lookaround and backreferences.** Query `$regex` and the
  aggregation regex expressions support lookahead, fixed-length lookbehind,
  and numbered and named backreferences through a PCRE2 fallback.
  by @xet7. Thanks to xet7.

- **Support more PCRE syntax in regex queries and aggregation.** Apply inline
  `(?n)` and `(?-n)` capture modes and recognize `\N`, `\N{U+...}`,
  `\o{...}`, and `\cX` character escapes.
  by @xet7. Thanks to xet7.

- **Archive SQLite time-series buckets on backward time rollover.** Compatible
  writes can reopen archived buckets and replace the series' active bucket.
  Collection statistics count both events.
  by @xet7. Thanks to xet7.

- **Track forward time-window rollover and reopening for SQLite time-series
  buckets.** Report `numBucketsClosedDueToTimeForward` and
  `numBucketsReopened` in collection statistics. Compatible late measurements
  can reuse a bucket closed by a forward rollover.
  by @xet7. Thanks to xet7.

- **Close SQLite time-series buckets on size and schema rollover.** Report
  closures in `numBucketsClosedDueToSize` and
  `numBucketsClosedDueToSchemaChange`. Existing count closures survive the upgrade.
  by @xet7. Thanks to xet7.

- **Close SQLite time-series buckets at their measurement limit.** A write
  that would exceed 1,000 measurements closes the bucket and increments
  `numBucketsClosedDueToCount`. Deleting measurements leaves the bucket closed.
  Storage statistics also work for collections without indexes.
  by @xet7. Thanks to xet7.

- **Report SQLite time-series bucket execution counters.** Count bucket inserts,
  bucket updates, and committed measurements in `collStats` and `$collStats`.
  Counter updates share the measurement transaction.
  by @xet7. Thanks to xet7.

- **Report SQLite time-series bucket statistics.** The `collStats` command
  and `$collStats` storage statistics report the bucket namespace, count,
  and average size.
  by @xet7. Thanks to xet7.

- **Use schema compatibility to assign SQLite time-series buckets.** Changing
  an existing field or array position to an incompatible BSON type excludes
  that bucket from assignment. The catalog upgrade preserves existing
  bucket memberships.
  by @xet7. Thanks to xet7.

- **Validate locations for `2dsphere` indexes.** Check existing documents
  during index creation, and validate inserts, updates and upserts that
  match the index filter.
  by @xet7. Thanks to xet7.

- **Validate GeoJSON polygon ring topology in `$geoWithin`.** Reject crossing
  rings, repeated nonconsecutive vertices, shared ring edges, and nested holes.
  by @xet7. Thanks to xet7.

- **Accept explicit default GeoJSON coordinate reference systems.** Support
  `EPSG:4326` and `urn:ogc:def:crs:OGC:1.3:CRS84` in spherical
  `$geoWithin` filters.
  by @xet7. Thanks to xet7.

- **Match stored GeoJSON GeometryCollections in `$geoWithin`.** Require every
  member to fit in the query region, including in SQLite time-series partial
  TTL filters.
  by @xet7. Thanks to xet7.

- **Support strict-winding GeoJSON polygons in `$geoWithin`.** Use MongoDB's
  strict-winding coordinate reference system for single-ring polygons to query
  regions larger than a hemisphere.
  by @xet7. Thanks to xet7.

- **Match stored GeoJSON polygons within spherical polygon regions.** Test
  full Polygon and MultiPolygon containment, including query holes, in
  queries and SQLite time-series partial TTL filters.
  by @xet7. Thanks to xet7.

- **Match GeoJSON lines within polygon regions.** Support LineString and
  MultiLineString values in spherical `$geoWithin` queries and SQLite
  time-series partial TTL filters.
  by @xet7. Thanks to xet7.

- **Match GeoJSON MultiPoint values in spherical `$geoWithin`.** Require every
  coordinate to be inside the region, including in SQLite time-series partial
  TTL filters.
  by @xet7. Thanks to xet7.

- **Match points within GeoJSON polygons.** Support Polygon and MultiPolygon
  regions, including holes, in queries and SQLite time-series partial TTL
  filters.
  by @xet7. Thanks to xet7.

- **Support spherical `$geoWithin` circles for points.** Use `$centerSphere`
  with coordinate pairs and GeoJSON Point values in queries and SQLite
  time-series partial TTL filters.
  by @xet7. Thanks to xet7.

- **Support planar `$geoWithin` polygons in filters.** Use `$polygon` in
  queries and SQLite time-series partial TTL filters.
  by @xet7. Thanks to xet7.

- **Support planar `$geoWithin` circles in filters.** Use `$center` in
  queries and SQLite time-series partial TTL filters.
  by @xet7. Thanks to xet7.

- **Support planar `$geoWithin` boxes in filters.** SQLite time-series
  partial TTL indexes can use a bounding box on metadata coordinates.
  by @xet7. Thanks to xet7.

- **Enforce time-series namespace rules during SQLite renames.** Reject
  renaming a logical time-series collection or moving a collection between
  ordinary and bucket namespaces.
  by @xet7. Thanks to xet7.

- **Validate SQLite time-series secondary index types.** Reject unique and
  text indexes, and require metadata keys for hashed and 2d indexes.
  by @xet7. Thanks to xet7.

- **Use persisted SQLite bucket totals when assigning measurements.** Check
  count and size limits directly from the bucket catalog during insertion.
  by @xet7. Thanks to xet7.

- **List SQLite time-series bucket namespaces.** Include the internal
  collection and its time-series options in `listCollections`.
  by @xet7. Thanks to xet7.

- **Read SQLite time-series buckets by namespace.** Query
  `system.buckets.<collection>` to inspect assigned buckets and their
  uncompressed measurement columns.
  by @xet7. Thanks to xet7.

- **Persist SQLite time-series bucket summaries.** Keep time bounds,
  measurement counts, and stored bytes current through mutations. Use the
  persisted summaries for collection-wide expiration.
  by @xet7. Thanks to xet7.

- **Support partial TTL indexes on SQLite time-series collections.** Use a
  metadata filter and a time key to set shorter retention for selected
  series, including collections without a general retention interval.
  by @xet7. Thanks to xet7.

- **Roll over SQLite time-series buckets by stored size.** Use a 125 KiB
  target after ten measurements and stop adding measurements to an existing
  bucket above 12 MiB.
  by @xet7. Thanks to xet7.

- **Roll over SQLite time-series buckets after 1,000 measurements.** Persist
  separate bucket IDs even when successive buckets share a rounded start.
  Apply retention to each bucket independently.
  by @xet7. Thanks to xet7.

- **Assign SQLite time-series buckets for named granularities.** Persist the
  rounded bucket start at insertion and expire measurements together once
  the newest measurement in the bucket expires.
  by @xet7. Thanks to xet7.

- **Expire SQLite time-series measurements by custom bucket.** Index
  membership by metadata and time window. Delete the group when its newest
  measurement expires, including buckets before the Unix epoch.
  by @xet7. Thanks to xet7.

- **Change SQLite time-series retention with `collMod`.** Enable, change, or
  disable expiration on an existing collection. SQLite checks the current
  retention setting and deletes expired measurements in one transaction.
  by @xet7. Thanks to xet7.

- **Enable SQLite time-series retention on creation.** The TTL monitor
  removes expired measurements by record ID and allows one maximum bucket
  span before expiration while measurements are stored individually.
  by @xet7. Thanks to xet7.

- **Create and query time-series collections on SQLite.** Report normalized
  collection options, enforce BSON date and metadata-only update rules,
  support duplicate measurement IDs, and create the default compound index
  when a metadata field is configured.
  by @xet7. Thanks to xet7.

- **Use date, timestamp and binary compound hash prefixes on MySQL and
  MariaDB.** Recheck BSON values after the index read to distinguish values
  that share a generated-column representation.
  by @xet7. Thanks to xet7.

- **Verify hashed indexes on MariaDB 12.3.** Use the MySQL driver's default
  authentication settings in live test fixtures, including native password
  authentication used by MariaDB. MySQL and MariaDB also use finite numeric
  compound prefixes while preserving BSON integer and double equality.
  by @xet7. Thanks to xet7.

- **Use MySQL hashed indexes for scalar equality.** Accelerate eligible
  equality and small `$in` filters, including compound prefixes with stable
  generated-column representations. Recheck BSON values after the index read
  and keep the catalog stable while the cursor is open.
  by @xet7. Thanks to xet7.

- **Build and maintain hashed indexes on MySQL.** Backfill BSON hash keys for
  single-field and compound indexes and maintain them atomically with document
  writes. Reject arrays along every indexed path during builds and writes.
  by @xet7. Thanks to xet7.

- **Use shared SQL hashed indexes inside logical filters.** Discover hashed
  equality conditions in nested `$and` and bounded `$or` branches, keeping
  every candidate when a disjunction does not constrain the hashed key.
  by @xet7. Thanks to xet7.

- **Maintain hashed indexes in the shared SQL catalog.** Store BSON hashed
  keys transactionally for single-field and compound indexes and use them
  for eligible scalar equality and small `$in` lookups. Reject arrays along
  every indexed path. Verified with embedded DuckDB and Turso.
  by @xet7. Thanks to xet7.

- **Use hashed lookups for eligible `$or` filters.** SQLite and PostgreSQL
  combine bounded equality alternatives when every branch constrains the
  required index keys, then apply the original BSON filter.
  by @xet7. Thanks to xet7.

- **Use hashed lookups for equality filters inside `$and`.** SQLite and
  PostgreSQL can combine leading keys and the hashed key from separate
  conjuncts. The BSON filter still checks all clauses.
  by @xet7. Thanks to xet7.

- **Use date, timestamp and binary compound hash prefixes.** SQLite and
  PostgreSQL use these BSON types for equality and small `$in` lookups
  while rechecking binary subtypes and other BSON types after the index read.
  by @xet7. Thanks to xet7.

- **Use finite numeric prefixes in compound PostgreSQL hashed lookups.**
  Preserve equality across BSON integers and doubles that have different
  JSON encodings.
  by @xet7. Thanks to xet7.

- **Use PostgreSQL hashed indexes for scalar equality.** Push eligible
  equality and small `$in` filters to native single-field and compound
  indexes, then recheck BSON values to discard hash collisions.
  by @xet7. Thanks to xet7.

- **Create and maintain hashed indexes on PostgreSQL.** Compute MongoDB BSON
  keys in a PostgreSQL expression index for single-field and compound
  definitions. Validate indexed paths during builds and writes.
  by @xet7. Thanks to xet7.

- **Use numeric prefixes in compound SQLite hashed lookups.** Preserve
  equality across finite BSON numeric types, including distinct stored
  spellings near the int64 boundary and signed zero.
  by @xet7. Thanks to xet7.

- **Match null prefixes in compound SQLite hashed indexes.** Use indexed
  lookups for explicit null and missing fields. SQLite `$in` pushdown now
  preserves documents containing explicit null.
  by @xet7. Thanks to xet7.

- **Support compound hashed indexes on SQLite.** Accept one hashed key
  alongside ascending or descending keys. Reject arrays on any indexed path
  and use both the compound prefix and the hash for eligible equality and
  small `$in` lookups.
  by @xet7. Thanks to xet7.

- **Use SQLite hashed indexes for scalar equality.** Accelerate direct
  equality, `$eq` and small scalar `$in` filters, then recheck BSON values
  to discard hash collisions.
  by @xet7. Thanks to xet7.

- **Create single-field hashed indexes on SQLite.** Persist hashed index
  definitions and maintain BSON hash keys on inserts and updates. Reject
  arrays along the indexed path during index builds and writes.
  by @xet7. Thanks to xet7.

- **Support `$toHashedIndexKey`.** Compute MongoDB-compatible BSON long hash
  keys for supported BSON values, including nested documents and arrays.
  Match MongoDB's numeric normalization and hash missing inputs as null.
  by @xet7. Thanks to xet7.

- **Evaluate bitwise aggregation expressions.** Support `$bitAnd`, `$bitOr`,
  `$bitXor` and `$bitNot` on BSON integers and longs, including mixed widths
  and null operands. Fold constant operands during projection and pipeline
  optimization while preserving evaluation order.
  by @xet7. Thanks to xet7.

- **Fold constant date conversions.** Optimize `$dateFromParts`,
  `$dateFromString`, `$dateToParts` and `$dateToString` when their operands
  are document-independent, including their optional fallback expressions.
  by @xet7. Thanks to xet7.

- **Fold constant date arithmetic.** Optimize `$dateAdd`, `$dateSubtract`,
  `$dateDiff` and `$dateTrunc` when their operands are document-independent.
  by @xet7. Thanks to xet7.

- **Fold constant date-part expressions.** Optimize date-part operators such
  as `$year`, `$hour` and `$isoWeekYear` with document-independent dates and
  timezones. Return `$isoWeekYear` as a BSON long to match MongoDB.
  by @xet7. Thanks to xet7.

- **Fold more constant string expressions.** Optimize `$concat`,
  `$strcasecmp`, `$trim`, `$ltrim` and `$rtrim` when their operands are
  document-independent.
  by @xet7. Thanks to xet7.

- **Fold constant array expressions.** Optimize `$arrayElemAt`, `$concatArrays`,
  `$reverseArray` and `$slice` with document-independent operands. Out-of-range
  `$arrayElemAt` results are missing in projections, including with field-dependent
  operands.
  by @xet7. Thanks to xet7.

- **Fold constant conversion expressions.** Optimize `$convert` and the
  supported conversion shortcuts when their operands are document-independent.
  Document-dependent fallback expressions are evaluated per document.
  by @xet7. Thanks to xet7.

- **Fold constant type and size expressions.** Optimize `$type`, `$isArray`,
  `$isNumber`, `$size`, `$binarySize` and `$bsonSize` when their operands
  are document-independent.
  by @xet7. Thanks to xet7.

- **Fold constant mathematical expressions.** Rounding, powers, logarithms,
  and trigonometric operators with constant operands are evaluated during
  projection and pipeline optimization. Errors in constant find projections
  surface even when the query matches no documents.
  by @xet7. Thanks to xet7.

- **Report MySQL index fetch counts with `$indexStats`.** Map Performance
  Schema table I/O counters to FerretDB index names and specifications.
  The stage requires enabled instrumentation and read access to the relevant
  Performance Schema tables.
  by @xet7. Thanks to xet7.

- **Report SQLite index usage with `$indexStats`.** The first call
  begins tracking planner-selected indexes for that collection's reads.
  Each executed read counts once per selected index. Dropped and recreated
  indexes start with fresh counters.
  by @xet7. Thanks to xet7.

- **Report PostgreSQL index usage with `$indexStats`.** Map PostgreSQL
  index scan counters back to their FerretDB index names and specifications.
  The stage requires PostgreSQL statistics collection to be enabled.
  by @xet7. Thanks to xet7.

- **List idle cursors with `$currentOp`.** Set `idleCursors: true` to
  include open cursors between batches. Results show the cursor ID,
  last access time, and batch and document counts. Cursors being read by
  `getMore` appear as active operations.
  by @xet7. Thanks to xet7.

- **List idle connections with `$currentOp`.** Set
  `idleConnections: true` to include open sockets waiting for commands.
  The connection ID stays stable across `hello`, active operations, and
  idle entries for that socket.
  by @xet7. Thanks to xet7.

- **Interrupt owned operations with `killOp`.** Use an operation ID from
  `$currentOp` to cancel an active command owned by the same identity.
  Interrupted requests return code 11601. Cursor contexts remain active
  across ordinary batch boundaries and are released when the cursor closes.
  by @xet7. Thanks to xet7.

- **List active operations with `$currentOp`.** Use the stage on the
  `admin` database to read active operations for the current identity.
  The legacy `currentOp` command uses the same operation registry. Results
  include command names and namespaces without exposing request bodies.
  by @xet7. Thanks to xet7.

- **List the current user's local logical sessions.** Use
  `$listLocalSessions` as the first stage of a database-level pipeline
  to read active session IDs and their last-use times.
  by @xet7. Thanks to xet7.

- **Sample documents with `$sampleRate`.** Use a probability between zero
  and one in query filters and aggregation `$match` stages. A rate of zero
  matches no documents, and one matches every eligible document.
  by @xet7. Thanks to xet7.

- **Support PCRE inline regex comments and option resets.** Query filters
  and aggregation regex expressions accept `(?# ... )` comments and
  `(?^)` resets, including scoped resets that re-enable selected options.
  by @xet7. Thanks to xet7.

- **Support PCRE whitespace escapes in regex patterns.** Use `\h` and
  `\v` for horizontal and vertical whitespace, or `\H` and `\V` for
  their complements. They work in query filters and aggregation regex
  expressions, including inside character classes.
  by @xet7. Thanks to xet7.

- **Support inline `xx` regex mode.** This mode also ignores unescaped
  spaces and tabs inside character classes. It can be scoped to a group
  and disabled with `(?-x)`.
  by @xet7. Thanks to xet7.

- **Support inline regex extended-mode switches.** Use `(?x)`, `(?-x)`,
  and their scoped forms in query filters and aggregation regex expressions.
  The enclosing mode is restored when a group ends.
  by @xet7. Thanks to xet7.

- **Support the extended regex option.** The `x` option in query filters
  and aggregation regex expressions ignores unescaped pattern whitespace
  and comments outside character classes and quoted literals.
  by @xet7. Thanks to xet7.

- **Find regex matches and capture groups in expressions.** Use
  `$regexFind` and `$regexFindAll` with the same Go regex engine as
  `$regexMatch`. Match indexes count Unicode code points and unmatched
  capture groups return null.
  by @xet7. Thanks to xet7.

- **Calculate standard deviation in expressions.** Use `$stdDevPop`
  and `$stdDevSamp` with a single array expression or a list of scalar
  expressions in computed projections and other expression contexts.
  by @xet7. Thanks to xet7.

- **Extract BSON timestamp components.** `$tsSecond` returns the epoch
  seconds and `$tsIncrement` returns the increment as BSON longs. Both
  expressions preserve the unsigned range of each component.
  by @xet7. Thanks to xet7.

- **Redact aggregation results with `$redact`.** Evaluate `$$KEEP`,
  `$$PRUNE`, and `$$DESCEND` against each visited object, including objects
  inside nested arrays. `$$ROOT` stays bound to the original document.
  by @xet7. Thanks to xet7.

- **Store and update nested BSON arrays.** Insert and replace documents with
  arrays inside arrays, and update elements by numeric paths or all-positional
  operators. Equality, membership, and projections work with nested arrays.
  by @xet7. Thanks to xet7.

- **Use `$$NOW` in write commands.** The `update`, `findAndModify`, and
  `delete` commands share one timestamp across `$expr` filters and update
  pipelines, including batched writes. The `delete` command also accepts
  command-level `let` bindings in its expression filters.
  by @xet7. Thanks to xet7.

- **Use `$$NOW` in aggregation pipelines.** The top-level pipeline and
  nested stages such as `$lookup`, `$unionWith`, and `$facet` share one
  BSON datetime through all cursor batches.
  by @xet7. Thanks to xet7.

- **Use `$$NOW` in find.** Filters and computed projections share one
  BSON datetime for the query, including subsequent cursor batches.
  by @xet7. Thanks to xet7.

- **Use command-level `let` in find.** Evaluate bindings once before
  reading documents and use them in both `$expr` filters and computed
  projections, including subsequent cursor batches.
  by @xet7. Thanks to xet7.

- **Write computed find projection fields at dotted paths.** Expressions can
  add fields to embedded documents and to each element of an array. A computed
  subfield can share a parent path with an ordinary included field.
  by @xet7. Thanks to xet7.

- **Use nested syntax in find projections.** Include or exclude embedded
  fields with projections such as `{profile: {name: 1}}`. This also applies
  to arrays of embedded documents and document-valued `_id` fields.
  by @xet7. Thanks to xet7.

- **Compute top-level fields in find projections.** Use supported aggregation
  expressions, field references and arrays in a find projection. Expressions
  can read input fields that the projection omits from the result.
  by @xet7. Thanks to xet7.

### Fixed 🐛

- **Honor cancellation during local query processing.** Stop reading pipeline
  input and discard interrupted sorts when an operation is canceled. Check
  cancellation during nested pipelines, group accumulation, lookup joins,
  partitioning, and windowed accumulation.
  by @xet7. Thanks to xet7.

- **Match MongoDB 8.0 `$sample` size handling.** Truncate fractional sizes,
  retain large BSON longs, and reject invalid options with matching error
  codes. Use reservoir sampling to retain at most the requested number of
  documents in memory.
  by @xet7. Thanks to xet7.

- **Validate `$rand` operands.** Accept empty objects and arrays, reject
  other operands with MongoDB-compatible error codes even on an empty
  result, and preserve independent random draws across cursor batches.
  by @xet7. Thanks to xet7.

- **Match zero-width iteration in `$regexFindAll`.** Include empty matches
  immediately after nonempty matches, keep the original context for anchors
  and boundaries, and stop once the next search would start at the end of input.
  by @xet7. Thanks to xet7.

- **Handle non-finite values in standard deviation windows.** Windowed
  `$stdDevPop` and `$stdDevSamp` return null while the frame contains NaN or
  infinity, and resume calculating finite results once those inputs leave.
  by @xet7. Thanks to xet7.

- **Match MongoDB validation for `$documents`.** Evaluate the source against
  an empty input document and report compatible errors for invalid sources,
  misplaced stages, and incompatible aggregate namespaces.
  by @xet7. Thanks to xet7.

- **Match MongoDB string coercion in `$toUpper` and `$toLower`.** Accept
  numeric, date, and timestamp operands, apply ASCII case conversion, and
  report unsupported constant types before reading documents.
  by @xet7. Thanks to xet7.

- **Report constant string expression errors on empty results.** Fold
  `$split`, `$strLenBytes`, and `$strLenCP` in aggregation expressions and
  find projections. Use MongoDB's error codes for invalid string operands,
  including missing string-length inputs.
  by @xet7. Thanks to xet7.

- **Preserve capped collection sizes above 2 GiB.** The `create` command
  keeps the requested byte limit up to 1 PiB. `collStats.maxSize`
  reports the scaled value as BSON int32 when it fits, or int64 otherwise.
  by @xet7. Thanks to xet7.

- **Match scale validation in `collStats` and `$collStats`.** Truncate
  fractions toward zero and reject values whose integer part is below one.
  Oversized positive scales saturate at the maximum 32-bit integer.
  by @xet7. Thanks to xet7.

- **Match MongoDB 8.3 scale validation in `dbStats`.** Truncate fractions
  and require a scale between 1 and 2^50. Valid scales can exceed 32 bits.
  Invalid numeric and nonnumeric values return the matching command error.
  by @xet7. Thanks to xet7.

- **Report constant arithmetic errors in aggregation pipelines.** Prepare
  supported constant expressions before processing input, including in
  `$facet` and `$unionWith`. A `$lookup` pipeline is prepared after an
  outer document reaches the stage and its variables are bound.
  by @xet7. Thanks to xet7.

- **Report constant arithmetic errors in find projections.** Evaluate supported
  constant arithmetic and comparisons when preparing the projection, so division
  or modulo by zero returns the MongoDB error even when no documents match.
  Arithmetic that reads document fields still runs against each matching document.
  by @xet7. Thanks to xet7.

- **Preserve missing results from conditional expressions.** If the
  selected `$cond` or `$switch` branch, or the `$ifNull` replacement,
  is missing, computed fields can be omitted and `$type` reports
  `missing`. Explicit nulls remain null.
  by @xet7. Thanks to xet7.

- **Preserve missing results from rebound variables.** Computed projections
  and field assignments can omit a missing result from `$let` while keeping
  explicit BSON nulls. `$type` reports `missing`, and expression arrays
  retain a null placeholder for a missing element.
  by @xet7. Thanks to xet7.

- **Resolve field paths against a rebound `$$CURRENT`.** Expressions such as
  `$number` and `$$CURRENT.number` use the local binding in a `$let` body
  or a `$map` or `$filter` body with `as: "CURRENT"`. Explicit
  `$$ROOT` references still read the original document.
  by @xet7. Thanks to xet7.

- **Validate variable scope in computed find projections.** Reject undefined
  variables and invalid field paths before returning a cursor. Inner
  `$let`, `$map`, `$filter`, and `$reduce` bodies can shadow an outer
  variable without changing the scope of their inputs and initializers.
  by @xet7. Thanks to xet7.

- **Reject invalid nested expressions in find projections.** Check nested
  operators and their argument counts when parsing the query, even when it
  matches no documents. Keep literal payloads intact, including singleton
  arrays, and recognize `$const` as an alias for `$literal`.
  by @xet7. Thanks to xet7.

- **Reject invalid find projection combinations.** Multiple positional
  paths, mixing positional projection with `$elemMatch`, and overlapping
  projection paths now return MongoDB's error codes. A literal field name
  ending in `$` can still be excluded.
  by @xet7. Thanks to xet7.

- **Use the query's array match index in positional updates.** The original
  positional `$` can use an index supplied by a different array, just
  like a positional find projection. Conflicts are detected after the
  index is resolved. SQLite and PostgreSQL record the resolved array
  paths in resumable change streams.
  by @xet7. Thanks to xet7.

- **Use query matches for positional find projections.** A `field.$`
  projection uses the index supplied by the query, including queries with
  conjunctions or `$elemMatch` and queries that match a different array.
  Missing and out-of-range match indexes return distinct MongoDB errors.
  by @xet7. Thanks to xet7.

- **Project the first scalar element that matches `$elemMatch`.** Find
  projections use the same matcher as queries and append matching fields
  after ordinary inclusions. Dotted `$elemMatch` projection paths return
  MongoDB's nested-field error.
  by @xet7. Thanks to xet7.

- **Evaluate `$elemMatch` against one array element.** Scalar conditions
  must all match the same element. Scalar negation and logical predicates
  on embedded documents also work in queries and positional updates.
  by @xet7. Thanks to xet7.

- **Resolve positional `$` from compound queries.** Conjunctions and
  same-path equality disjunctions can supply the matching array index.
  `$elemMatch` still binds all its conditions to one element. Separate
  range predicates on a dotted array path can match different elements.
  Negation-only
  and explicit-index predicates no longer pick an unrelated element.
  by @xet7. Thanks to xet7.

- **Infer array values for positional upserts from conjunctions.** An exact
  array equality inside `$and` or alongside other predicates can seed the
  inserted document. Repeated and overlapping equality paths fail instead
  of selecting one value.
  by @xet7. Thanks to xet7.

- **Preserve double identity in updates and change streams.** Unchanged NaN
  values no longer cause false updates. Changing a NaN payload or the sign
  of a zero is a BSON value change. SJSON stores those bits alongside its
  existing JSON values so they survive storage and change journal replay.
  by @xet7. Thanks to xet7.

- **Match MongoDB's compact change descriptions for update pipelines.**
  SQLite and PostgreSQL use BSON delta sizes to choose between nested
  changes, complete embedded values and `replace` events. Array deltas
  can report indexed edits alongside truncation, including after resumption.
  by @xet7. Thanks to xet7.

- **Preserve sibling fields in nested pipeline assignments.** In `$set`
  and `$addFields` stages, nested object specifications assign individual
  fields and expressions read the stage input. Objects returned by
  `$literal` still replace the field. Change streams describe the resulting
  nested writes and removals.
  by @xet7. Thanks to xet7.

- **Preserve modifier values and array indexes in change streams.** On SQLite
  and PostgreSQL, `$min` and `$max` report complete replacement values and
  dotted writes that extend arrays report the explicitly written indexes,
  including after resumption. Expanded events include `disambiguatedPaths`
  even when empty.
  by @xet7. Thanks to xet7.

- **Handle NaN and infinity in window calculus.** `$derivative` and
  `$integral` accept non-finite BSON doubles in input and numeric sort values.
  Sliding integrals recover once non-finite segments leave the frame.
  by @xet7. Thanks to xet7.

- **Keep matching array documents in PostgreSQL update queries.** Dotted
  selectors retain candidates that traverse an array of embedded documents,
  including selectors for positional `$` updates.
  by @xet7. Thanks to xet7.

### New Features 🎉

- **Update all or selected array elements.** Use `$[]` or
  `$[identifier]` with `arrayFilters` in modifier updates and
  `findAndModify`. Local change streams distinguish a single matched
  element, a single change among several matches, and a multi-element change.
  by @xet7. Thanks to xet7.

- **Normalize values with `$minMaxScaler`.** Scale a numeric expression over
  a partition, document window, or range window with the default or custom
  output bounds.
  by @xet7. Thanks to xet7.

- **Combine arrays across groups, buckets, and windows.** `$concatArrays`
  preserves input order and duplicates. `$setUnion` returns the distinct
  elements. Both support document and range windows.
  by @xet7. Thanks to xet7.

- **Collect distinct values and merge objects in windows.** `$addToSet`
  supports document and range windows. `$mergeObjects` supports expressions,
  grouped accumulation, and windows with an unbounded lower bound.
  by @xet7. Thanks to xet7.

- **Calculate percentiles and medians in aggregation.** `$percentile` and
  `$median` support array expressions, grouped accumulators, and document
  and range windows. Grouped calculations use a bounded t-digest for large
  samples. Expressions and windows select exact nearest ranks.
  by @xet7. Thanks to xet7.

- **Rank array values with `$top`, `$bottom`, `$topN` and `$bottomN`.**
  The MongoDB 8.3 expression forms work in aggregation and update
  pipelines, with whole-value or compound field ordering.
  by @xet7. Thanks to xet7.

- **Select ranked results with `$top`, `$bottom`, `$topN` and `$bottomN`.**
  The accumulators work in groups, buckets, and document or range windows.
  They accept a compound ranking sort and retain only the requested number
  of results per frame or group.
  by @xet7. Thanks to xet7.

- **Support moving averages and covariance in `$setWindowFields`.**
  `$expMovingAvg` accepts `N` or `alpha`. `$covariancePop` and
  `$covarianceSamp` work in document and range frames, ignore incomplete
  numeric pairs, and recover when non-finite observations leave a moving frame.
  by @xet7. Thanks to xet7.

- **Calculate rates and areas with `$derivative` and `$integral`.**
  Document and range windows can use a numeric sort axis or a date axis
  with fixed-duration units. Both operators preserve differences between
  large integer sort keys. `$integral` reuses partial sums across frames.
  by @xet7. Thanks to xet7.

- **Fill gaps with `$linearFill` and `$locf` in `$setWindowFields`.**
  The operators accept expressions and can write to a separate field.
  Linear interpolation uses the actual numeric or date sort values.
  `$fill` now uses the same calculation for unevenly spaced rows and can
  carry observations forward in input order when `sortBy` is omitted.
  by @xet7. Thanks to xet7.

- **Support numeric and date ranges in `$setWindowFields`.** Accumulators
  can use inclusive value bounds with a single ascending sort field. Time
  ranges accept calendar and fixed-duration units. A numeric zero includes
  equal sort keys at the edge, while `"current"` uses the current position.
  by @xet7. Thanks to xet7.

- **Use `$firstN`, `$lastN`, `$minN` and `$maxN` as accumulators.**
  They work in `$group`, `$bucket`, `$bucketAuto` and in document-based
  `$setWindowFields` windows. A group can derive `n` from its document key.
  Window outputs read the original input fields even when a sibling output
  overwrites them.
  by @xet7. Thanks to xet7.

- **Select array elements with `$firstN`, `$lastN`, `$minN` and `$maxN`.**
  The expression forms work in aggregation and update pipelines and accept
  an expression for the element count.
  by @xet7. Thanks to xet7.

- **Preserve array positions in updates and change streams.** A positional
  `$unset` writes null to the array slot. `$addToSet` reports newly added
  elements by index when the target array already exists, including when it
  was empty, and reports the whole array when it creates the field.
  by @xet7. Thanks to xet7.

- **Return operation times from local change stream cursors.** SQLite and
  PostgreSQL report the latest consumed journal timestamp in aggregate and
  `getMore` replies, even when the pipeline filters out that event. A
  timestamp can be reused with `startAtOperationTime` on the same watch
  scope while its history is retained. Journal timestamps remain ordered
  when the 32-bit increment wraps.
  by @xet7. Thanks to xet7.

- **Preserve renamed values in change stream update descriptions.**
  `$rename` reports the complete object or array written to an existing
  destination in `updatedFields` and the source path in `removedFields`.
  Positional, sorted and truncating `$push` updates retain the complete
  resulting array.
  by @xet7. Thanks to xet7.

- **Apply prefilters during PostgreSQL HNSW vector search.** The full MongoDB
  predicate runs before candidates count toward `numCandidates`, including
  in `$unionWith`. pgvector 0.8 and later can continue scanning the index
  for selective filters.
  by @xet7. Thanks to xet7.

- **Index BSON binary vectors with PostgreSQL HNSW.** Native approximate
  searches include float32, int8 and packed-bit subtype 9 embeddings.
  Rebuild existing array-only indexes with `updateSearchIndex` to include
  binary embeddings.
  by @xet7. Thanks to xet7.

- **Use PostgreSQL HNSW indexes for approximate vector searches.** Named
  `hnsw` definitions use pgvector for eligible requests, then rerank the
  candidates with FerretDB's scoring. Exact requests retain exact ranking.
  by @xet7. Thanks to xet7.

- **Push dotted vector search prefilters to storage.** SQLite and PostgreSQL
  can use eligible predicates on declared nested fields, including in
  `$unionWith` branches, while retaining candidates across arrays for exact
  matching.
  by @xet7. Thanks to xet7.

- **Stream vector candidates in `$unionWith` branches.** A collection-backed
  branch starting with `$vectorSearch` reads candidates directly into the
  ranker and uses eligible storage prefilters on SQLite and PostgreSQL.
  by @xet7. Thanks to xet7.

- **Push named vector search prefilters to SQLite and PostgreSQL.** Eligible
  equality and membership predicates can use ordinary collection indexes.
  FerretDB rechecks candidates before exact ranking.
  by @xet7. Thanks to xet7.

- **Bind variables in update commands.** `update` and `findAndModify` accept
  command-level `let` in pipeline expressions and `$expr` selectors. Individual
  pipeline updates can supply literal constants through `c`.
  by @xet7. Thanks to xet7.

- **Accept aggregation pipelines in update commands.** `update` and
  `findAndModify` apply the six update pipeline stages to each selected
  document using supported aggregation expressions. Pipeline updates retain
  `_id` and produce change-stream deltas on SQLite and PostgreSQL.
  by @xet7. Thanks to xet7.

- **Report whole-array changes for array removal modifiers.** SQLite and
  PostgreSQL report the resulting array in `updatedFields` after `$pop`,
  `$pull`, or `$pullAll`, including when the removed elements form a suffix.
  by @xet7. Thanks to xet7.

- **Preserve whole-value `$set` assignments in change streams.** SQLite and
  PostgreSQL report assigned documents and arrays as complete values in
  `updatedFields`, including on replay. Document comparison also detects
  changes to field names even when the values are equal.
  by @xet7. Thanks to xet7.

- **Report implicit read and write concerns.** The `getDefaultRWConcern`
  command reports local reads and single-backend write acknowledgement
  to clients that inspect the default read concern.
  by @xet7. Thanks to xet7.

- **Preserve change stream history across database drops.** SQLite and
  PostgreSQL emit collection drops, the database drop, and invalidation.
  Retain the terminal events for replay and accept `startAfter` on the next
  database incarnation. A drop against a namespace with only journal storage
  keeps the pending watches open.
  by @xet7. Thanks to xet7.

- **Report expanded lifecycle events on collection watches.** SQLite and
  PostgreSQL emit collection creation and index creation or removal events
  when `showExpandedEvents` is enabled.
  by @xet7. Thanks to xet7.

- **Close collection watches with `invalidate`.** SQLite and PostgreSQL emit
  the final drop or rename event and retain enough journal history to replay it
  or use `startAfter` for the next collection under the original name.
  by @xet7. Thanks to xet7.

- **Report index lifecycle events in database watches.** SQLite and PostgreSQL
  record committed index creation and removal for `showExpandedEvents`.
  Retrying a completed index creation produces no duplicate event.
  by @xet7. Thanks to xet7.

- **Report collection lifecycle events in database watches.** SQLite and
  PostgreSQL journal collection creates, same-database renames, and drops
  alongside document mutations. Creation events require `showExpandedEvents`.
  by @xet7. Thanks to xet7.

- **Open collection change streams before creation.** SQLite and PostgreSQL
  reserve a durable journal for the first collection incarnation, so an active
  or resumed watch can receive its first document mutation.
  by @xet7. Thanks to xet7.

- **Watch document changes across a PostgreSQL-backed database.** Resume from
  a shared commit-ordered journal that includes newly created collections.
  by @xet7. Thanks to xet7.

- **Watch document changes across a SQLite database.** Resume from one
  durable position across collections, including collections created after
  the watch opens.
  by @xet7. Thanks to xet7.

- **Supply aggregation input with `$documents`.** Use inline rows or an
  expression in database-level aggregation and collectionless lookup and
  union pipelines.
  by @xet7. Thanks to xet7.

- **Run `$unionWith` inside `$lookup` pipelines.** Append documents from
  another collection and use enclosing variables in its subpipeline.
  by @xet7. Thanks to xet7.

- **Run `$graphLookup` inside `$lookup` pipelines.** Traverse a separate foreign
  collection and use enclosing variables in the starting expression.
  by @xet7. Thanks to xet7.

- **Nest `$lookup` stages in foreign pipelines.** Inherit enclosing variables
  and bind each nested stage to its own foreign documents and geospatial indexes.
  by @xet7. Thanks to xet7.

- **Bind outer values in `$fill` and `$setWindowFields`.** Use correlated
  `$lookup` variables in partition, fill value, and window output expressions.
  by @xet7. Thanks to xet7.

- **Use correlated variables when shaping `$lookup` results.** Bind outer
  values in projection, field assignment, grouping, and root replacement.
  by @xet7. Thanks to xet7.

- **Run general `$lookup` pipelines.** Filter foreign documents with correlated
  `$match` expressions and combine a pipeline with an equality join.
  by @xet7. Thanks to xet7.

- **Run correlated geospatial lookups.** Use fields from each outer document
  to bind the search point and distance limits of a foreign `$geoNear` pipeline.
  by @xet7. Thanks to xet7.

- **Reject out-of-range writes to `2d` index fields.** Validate indexed
  points on insert, update, replace, and upsert, including writes through
  `findAndModify` and documents entering a partial index.
  by @xet7. Thanks to xet7.

- **Configure `2d` index bounds and precision.** Store and report `min`,
  `max`, and `bits`, validate existing coordinates when building the index,
  and apply the configured bounds in `$geoNear`.
  by @xet7. Thanks to xet7.

- **Select partial geospatial indexes for `$geoNear`.** Accept an index when
  the query implies its partial filter, and fall back to a complete index
  when available. by @xet7. Thanks to xet7.

- **Parameterize `$geoNear` with aggregate `let`.** Bind the query point and
  distance bounds to command constants, including in `$unionWith` pipelines.
  by @xet7. Thanks to xet7.

- **Search GeoJSON lines, polygons, and geometry collections with
  `$geoNear`.** Measure spherical edge distances and handle polygon
  interiors and holes. by @xet7. Thanks to xet7.

- **Manage named vector search definitions.** Create, list, update and drop
  persistent definitions. Use their dimensions and cosine, dot-product,
  or Euclidean metric in local `$vectorSearch` scans.
  by @xet7. Thanks to xet7.

- **Compare vector pairs in aggregation expressions.** Add
  `$similarityCosine`, `$similarityDotProduct`, and `$similarityEuclidean`
  for numeric arrays and BSON vectors, with optional score normalization.
  by @xet7. Thanks to xet7.

- **Read BSON vectors and expose vector search scores.** Accept float32,
  int8 and packed-bit BSON vectors in local searches and return normalized
  cosine scores through `$meta: "vectorSearchScore"`.
  by @xet7. Thanks to xet7.

- **Describe array changes in collection change streams.** Report indexed
  edits, appends, prefix truncations and ambiguous paths in update events.
  by @xet7. Thanks to xet7.

- **Split oversized change-stream events.** Use `$changeStreamSplitLargeEvent`
  to deliver top-level fields in numbered fragments with resume tokens.
  by @xet7. Thanks to xet7.

- **Spill large `$graphLookup` indexes to disk.** Traverse foreign collections
  that exceed the 100 MiB index budget on any storage backend, and honor
  `allowDiskUse: false`. by @xet7. Thanks to xet7.

- **Open collection change streams on PostgreSQL.** Record committed inserts,
  updates, replacements and deletes in the transaction that changes the
  document. Resume from retained history across connections.
  by @xet7. Thanks to xet7.

- **Open collection change streams on SQLite.** Deliver insert, update,
  replace and delete events with retained history, resume tokens and
  `getMore`. by @xet7. Thanks to xet7.

- **Add point proximity searches with `$geoNear`.** Accept planar and
  spherical indexes, rank by distance, and support query filters and distance
  bounds. by @xet7. Thanks to xet7.

- **Add the `$graphLookup` aggregation stage.** Traverse a collection
  breadth first with array links, depth limits and query filters.
  by @xet7. Thanks to xet7.

- **Add the `$densify` aggregation stage.** Generate missing numeric and date
  records with explicit, full or per-partition bounds. by @xet7. Thanks to xet7.

- **Add the `$fill` aggregation stage.** Fill missing or null values using
  expressions, the previous observation or linear interpolation within each
  partition. by @xet7. Thanks to xet7.

## [v1.125.0](https://github.com/wekan/FerretDB/releases/tag/v1.125.0) (2026-12-15)

### Other Changes 🤖

- **Test native Meteor reconnection against SQLite and PostgreSQL.** Keep a DDP subscription
  open while disconnecting its MongoDB connection, then verify that writes
  made during the outage reach the same subscription.
  by @xet7. Thanks to xet7.

- **Document Azure Cosmos DB for MongoDB connection options.** Cover direct
  WeKan connections, TLS proxy configuration and polling. by @xet7. Thanks to xet7.

## [v1.124.0](https://github.com/wekan/FerretDB/releases/tag/v1.124.0) (2026-12-15)

### Other Changes 🤖

- **Document Amazon DocumentDB 8.0 proxy setup and compatibility.** Cover TLS,
  WeKan Compose, vector search and local test coverage. by @xet7. Thanks to xet7.

## [v1.123.0](https://github.com/wekan/FerretDB/releases/tag/v1.123.0) (2026-12-15)

### New Features 🎉

- **Add Amazon DocumentDB proxy support and vector search.** Connect with the AWS CA bundle,
  translate MongoDB vector queries for DocumentDB 5.0, and run exact cosine search across
  FerretDB storage backends. by @xet7. Thanks to xet7.

### Other Changes 🤖

- **Document tenant-scoped vector search in Meteor.** Show membership checks,
  FerretDB prefiltering and DocumentDB collection isolation. by @xet7. Thanks to xet7.

## [v1.122.0](https://github.com/wekan/FerretDB/releases/tag/v1.122.0) (2026-12-14)

### Fixed 🐛

- [Build with Go 1.27.5 and x/net 0.64.0](https://github.com/wekan/FerretDB/commit/feb371292c597e229318ac0f3d41ec18a58323c3).
  The release pins and dependency floor tests track the patched versions. Thanks to xet7.

### New Features 🎉

- [Stop active builds before dispatching a release](https://github.com/wekan/FerretDB/commit/0e2286cd0d1bf6f8e9043fc2b4f296c82172d95a). Thanks to xet7.

- [Replace duplicate release builds and stop active builds](https://github.com/wekan/FerretDB/commit/e4d44fe48ef4db58e20a28cb306efa948f963568). Thanks to xet7.

## [v1.121.0](https://github.com/wekan/FerretDB/releases/tag/v1.121.0) (2026-12-09)

### Fixed 🐛

- **Fix the release preflight check for full portable binaries.** Verify
  the HANA and enterprise SQL build tags. by @xet7. Thanks to xet7.

## [v1.120.0](https://github.com/wekan/FerretDB/releases/tag/v1.120.0) (2026-12-09)

### New Features 🎉

- **Add Turso Database, DuckDB, libSQL Server and Turso Cloud handlers.**
  Both embedded engines use optional builds. The remote handlers are included
  in the full portable binary. Local Turso Database, DuckDB and libSQL Server
  matched SQLite in all 115 WeKan functional checks. The Turso Cloud handler
  passed a local HTTPS and bearer-token test. by @xet7. Thanks to xet7.

- **Add a SQL table handler for SAP HANA Express.** The `hana-sql` handler
  uses the pure-Go SAP driver and ordinary SQL indexes. It matched SQLite
  across all 115 WeKan query cases. The `hana` handler continues to use
  Document Store collections. by @xet7. Thanks to xet7.

- **Add a pure-Go Firebird backend** and test Firebird 3.0, 4.0, and 5.0
  with native SQL and MongoDB-wire tests. by @xet7. Thanks to xet7.

- **Include Oracle Database, SQL Server and Firebird in the full portable
  release binary and image.** The separate SQLite-only release assets remain
  available. by @xet7. Thanks to xet7.

- **Add Percona Server and YugabyteDB YSQL to the database test matrix.**
  The tests cover Percona Server 8.0 and 8.4, and YugabyteDB 2025.2 and
  2026.1. The PostgreSQL handler uses JSON text expressions for YugabyteDB
  indexes and preserves the JSONB filter for exact matches. by @xet7. Thanks to xet7.

- **Add a Tests submenu and database version matrix** for checking queries,
  measuring speed, and streaming build and test output into timestamped logs.
  by @xet7. Thanks to xet7.

- **Add opt-in pure-Go driver probes for IBM Db2 and Informix.** The probes
  test the official images and expose write compatibility failures.
  by @xet7. Thanks to xet7.

### Fixed 🐛

- **Resume Release All after an interrupted FerretDB release preparation.**
  Retry the unpublished version using its prepared notes. by @xet7. Thanks to xet7.

- **Explain the same indexed reads the MySQL backend executes.** Preserve
  the chosen key in MySQL plans and select compatible plan output for
  MariaDB, TiDB, and Dolt. by @xet7. Thanks to xet7.

- **Use compatible schema creation SQL on older Oracle Database releases**
  based on the version the server reports. by @xet7. Thanks to xet7.

### Documentation 📄

- **Document the database versions that passed live WeKan checks**, including
  the versions behind rolling Docker tags. by @xet7. Thanks to xet7.

## [v1.119.0](https://github.com/wekan/FerretDB/releases/tag/v1.119.0) (2026-12-09)

### Fixed 🐛

- **Disable usage telemetry and version-check requests in the Trivy build tool** (#69).
  by @xet7. Thanks to dependabot and xet7.
- **Align server and integration test dependency versions** after the updates
  in #71 and #72 so integration tests exercise the same dependencies as the server.
  by @xet7. Thanks to dependabot and xet7.

## [v1.118.0](https://github.com/wekan/FerretDB/releases/tag/v1.118.0) (2026-12-08)

### New Features 🎉

- **Add Oracle Database and Microsoft SQL Server storage backends** with
  transactional writes, unique indexes, and indexed equality and membership
  queries. Build them with `./build.sh build-enterprise-sql` and run live
  tests with `./build.sh test-oracle` and `./build.sh test-sqlserver`.
  by @xet7. Thanks to xet7.

## [v1.117.0](https://github.com/wekan/FerretDB/releases/tag/v1.117.0) (2026-12-02)

### Fixed 🐛

- **Remove the vulnerable ar reader from the Debian packaging tool**
  ([GHSA-8r27-mm5g-38ww](https://github.com/advisories/GHSA-8r27-mm5g-38ww)).
  nFPM uses a local copy of the archive writer for DEB packaging.
  by @xet7. Thanks to dependabot and xet7.

### Other Changes 🤖

- **Bump the all-in-one Docker image to PostgreSQL 19.0** (#66)
  by @dependabot. Thanks to dependabot.
- **Bump SAP go-hdb to 1.23.1, go-sql-driver/mysql to 1.11.0, and
  modernc.org/sqlite to 1.63.0** in the main module (#67)
  by @dependabot. Thanks to dependabot.
- **Bump the development and test images to MariaDB 13.1.2 and
  PostgreSQL 19.0** (#68) by @dependabot. Thanks to dependabot.
- **Sync the integration module with the updated database drivers**
  ([77194fc1](https://github.com/wekan/FerretDB/commit/77194fc11b0dd28a37778ef1d69487d6e13be1ac))
  so the integration tests can run with read-only module metadata.
  by @xet7. Thanks to xet7.

## [v1.116.0](https://github.com/wekan/FerretDB/releases/tag/v1.116.0) (2026-11-26)

### New Features 🎉

- **ferretdb is also mongosh, sh and bash**
  ([a87f3b232](https://github.com/wekan/FerretDB/commit/a87f3b232fd5659a9a45bf4bb1ecfe81c088543d)): the one static
  binary picks what to be from the name it is started as, BusyBox-style, or
  from its first argument (`ferretdb mongosh`, `ferretdb sh`). mongosh is the
  goja JavaScript engine and the Go driver: `--eval`, script files, an
  interactive prompt with history, the common `db`, collection and cursor
  methods, `rs.status()`, `show`/`use` and mongosh's output; with no address
  it connects to the server's own `FERRETDB_LISTEN_ADDR`. sh/bash is the
  mvdan.cc/sh interpreter with ls, cat, cp, mv, rm, mkdir, df, du, ps, env, id,
  date, grep, head, tail, wc and more built in; any other command is "not
  available in this image" (exit 127). No Node.js and no C library; Node.js
  modules (`require`) are not available. by @xet7. Thanks to xet7.
- **`docker exec -it <container> mongosh`, `sh` and `bash` work again**
  ([1ae1fc1d4](https://github.com/wekan/FerretDB/commit/1ae1fc1d481b60a429420aee0e4450e1ee80ca54)): in the
  distroless image `/usr/bin/mongosh`, `/bin/sh` and `/bin/bash` are links to
  `/ferretdb`; `--build-arg FERRETDB_SHELL=false` leaves the sh and bash links
  out. `tests/docker-runtime.py` and `integration/docker_release_test.sh` now
  refuse every program that is not `/ferretdb`, and still refuse Node.js, a C
  library and a C++ runtime. by @xet7. Thanks to xet7.

### Fixed 🐛

- **gorilla/websocket past GO-2026-6278**
  ([51b4b1cb0](https://github.com/wekan/FerretDB/commit/51b4b1cb0c37480561e70ada7f6509670c0f8fe5)): the Quay security
  scanner found v1.5.3, with a weak PRNG for the WebSocket mask key, through
  statsviz in the debug handler; the fix is only on gorilla/websocket's main
  branch, so both modules require its newest commit, and
  `tests/dependency-floors.py` keeps it there. by @xet7. Thanks to xet7.

## [v1.115.0](https://github.com/wekan/FerretDB/releases/tag/v1.115.0) (2026-11-25)

### Fixed 🐛

- **Docker images on distroless static, without mongosh**
  ([5dec96767](https://github.com/wekan/FerretDB/commit/5dec9676737995bf6df2b45f48a984803e7f255a)): every one of Artifact
  Hub's 42 findings in the image was in glibc, libstdc++, libgcc and libatomic,
  which were there only for the Node.js of a bundled mongosh; none has a Debian
  fix, and the static ferretdb binary uses none of them. The runtime is now
  `gcr.io/distroless/static-debian13`, with no C library, shell or package
  manager, and 386 gets the same Debian packages in scratch. mongosh is no
  longer in the image: run it from elsewhere against the published port. The
  `mongosh_version` input of `docker.yml` and `release-all.yml` is gone with it.
  by @xet7. Thanks to xet7.

## [v1.114.0](https://github.com/wekan/FerretDB/releases/tag/v1.114.0) (2026-11-25)

### Fixed 🐛

- **Docker images without OpenSSL**
  ([24c249dd8](https://github.com/wekan/FerretDB/commit/24c249dd86f02751bfb44efa5e98abf9346386b5)): Artifact Hub's
  scan listed two HIGH findings in `libssl3t64` (CVE-2026-107494 and
  CVE-2026-124709, OpenSSL QUIC, no Debian fix yet), which nothing in the image
  loads. The runtime is now `gcr.io/distroless/base-nossl-debian13`, with
  libstdc++, libgcc and libatomic for mongosh's Node.js copied from Debian's
  packages, and `tests/docker-runtime.py` refuses a base or package with libssl.
  by @xet7. Thanks to xet7.
- **`task env-up` uses the development compose file again**
  ([53642f1cb](https://github.com/wekan/FerretDB/commit/53642f1cbebd917210dbd7ad718643a0d4abed21)): it asked
  `docker-compose.yml`, which runs WeKan, for postgres, mysql and mongodb; the
  Taskfile names `docker-compose.dev.yml` now. by @xet7. Thanks to xet7.

### Other Changes 🤖

- **The mysql backend's tests against MariaDB 13.0.2 and TiDB v8.5.8**
  ([53642f1cb](https://github.com/wekan/FerretDB/commit/53642f1cbebd917210dbd7ad718643a0d4abed21)):
  `task test-integration-mariadb` and `task test-integration-tidb`, their
  services and `envtool setup`, checked by `tests/compat-databases.py`.
  `TODO.md` lists the other databases looked at. by @xet7. Thanks to xet7.
- **Sync the integration module with the main module after #63**
  ([d37483667](https://github.com/wekan/FerretDB/commit/d374836674c633a78ddfa7f93e210317dc6c85c3)): `go mod tidy` in
  `integration/`, which also records `mattn/go-sqlite3`. by @xet7. Thanks to
  xet7.
- **Bump go-sql-driver/mysql 1.10.2 and xdg-go/stringprep 1.0.5** in the main
  module (#63) by @dependabot. Thanks to dependabot.
- **Bump oapi-codegen 2.9.0, pkgsite 0.7.0, x/tools 0.53.0 and x/vuln 1.10.0**
  in the tools module (#64) by @dependabot. Thanks to dependabot.
- **Bump markdownlint-cli2 to v0.24.2 and mongo to 9.0.8** build dependencies
  images (#65) by @dependabot. Thanks to dependabot.

## [v1.113.0](https://github.com/wekan/FerretDB/releases/tag/v1.113.0) (2026-11-25)

### Fixed 🐛

- **Distroless Docker images**
  ([967f34415](https://github.com/wekan/FerretDB/commit/967f34415bb706eb95d12a4687dce080d9c63f54)): the `ferretdb` and
  `ferretdb-sqlite` images were `debian:trixie-slim`, and image scanners listed
  255 vulnerabilities in packages FerretDB does not use (util-linux, login,
  tar, coreutils, systemd libraries, sqlite and glibc). The runtime is now
  `gcr.io/distroless/cc-debian13`: glibc, libstdc++, CA certificates and tzdata,
  and no shell or package manager. 386, which distroless does not publish, gets
  the same packages from Debian in a `scratch` image. A static launcher replaces
  mongosh's shell script. The `ferretdb` user (uid and gid 1000) still owns
  `/state`. `tests/docker-runtime.py` checks the stages and the platforms. by
  @xet7. Thanks to xet7.

## [v1.112.0](https://github.com/wekan/FerretDB/releases/tag/v1.112.0) (2026-11-18)

### Fixed 🐛

- **Discover externally registered SQLite collections**
  ([7a8209d43](https://github.com/wekan/FerretDB/commit/7a8209d438c6cee167878e34ab71dd7aba36d323)): committed external SQLite
  collection registrations are discovered on lookup, listing and creation, and
  a physical table is preserved when another connection wins a registration
  race. by @xet7. Thanks to xet7.
- **Report SQLite collection discovery errors**
  ([dc8f21797](https://github.com/wekan/FerretDB/commit/dc8f217975baff18cc80df17be9ea40536ee3a47)): registry lookup failures
  are returned to collection operations and told apart from missing
  collections. Retrying after metadata repair discovers the collection. by
  @xet7. Thanks to xet7.
- **Discover SQLite database files registered after startup**
  ([2bbdc8c60](https://github.com/wekan/FerretDB/commit/2bbdc8c600e49e7b12092240a7808c2451c1be0d)): on lookup and listing. An
  occupied unregistered file is refused and preserved on failure. by @xet7.
  Thanks to xet7.
- **SQLite URI option `dbext=db`**
  ([41ff16c46](https://github.com/wekan/FerretDB/commit/41ff16c46f9ac7e85dbf0e1f835d918a379f0fef)): uses `.db` files with
  standard SQLite sidecars, and refuses ambiguous files and alternate recovery
  sidecars. by @xet7. Thanks to xet7.
- **Explicit short-sidecar mode**
  ([7d7f15e4a](https://github.com/wekan/FerretDB/commit/7d7f15e4ad320bd26dda98e1f4ff21867ef93c10)): requires `dbext=db` and a
  SQLite build with `SQLITE_ENABLE_8_3_NAMES=2` before opening files, and
  refuses incompatible sidecars and database names. by @xet7. Thanks to xet7.
- **Optional CGo SQLite driver for strict sidecars**
  ([9bcda0768](https://github.com/wekan/FerretDB/commit/9bcda07684f750668c21a833af40fa3aac960dec)): keeps the usual SQLite
  pragmas and duplicate-ID errors on the strict driver. by @xet7. Thanks to
  xet7.
- **The SQLite registry takes the database connection under its lock**
  ([e62d7fb6d](https://github.com/wekan/FerretDB/commit/e62d7fb6de70154e18262c826a1cf7c85b1625a6)): listing and renaming
  collections fetched the connection before taking the lock, and a concurrent
  database drop closed it in between, so `serverStatus` failed with "sql:
  database is closed". `TestCollectionListDropStress` reproduces the race and
  `TestRegistryTakesConnectionUnderLock` pins the order. The vet stage of
  `build.sh` also lists packages while the integration build writes its work
  directory under `tmp/go`. by @xet7. Thanks to xet7.

### Other Changes 🤖

- **Sync the integration module with the main module after #62**
  ([9cb1473ac](https://github.com/wekan/FerretDB/commit/9cb1473ac08abfe1439d4c3ab6a47c55289d017a)): `go mod tidy` in
  `integration/`. by @xet7. Thanks to xet7.
- **Bump go-hdb 1.22.1, pgx 5.13.0, prometheus/common 0.74.0 and x/crypto
  0.59.0** in the main module (#62) by @dependabot. Thanks to dependabot.
- **Bump nfpm from 2.48.0 to 2.49.0** in the tools module (#61) by
  @dependabot. Thanks to dependabot.
- **Bump markdownlint-cli2 to v0.24.1 and postgres to 18.7** build
  dependencies images (#60) by @dependabot. Thanks to dependabot.
- **Bump postgres from 18.6 to 18.7** in the FerretDB build image (#59) by
  @dependabot. Thanks to dependabot.

## [v1.111.0](https://github.com/wekan/FerretDB/releases/tag/v1.111.0) (2026-11-16)

### New Features 🎉

- **The positional `$` update operator**
  ([5d4327881](https://github.com/wekan/FerretDB/commit/5d4327881f9e729fbca29a0ff20759f5232e2e1f)): `{$set: {"items.$.n": 9}}`
  with a filter on `items` failed with "Cannot create field '$'". The `$` is now
  the index of the first element the query matched, per document, in
  `update`, `updateMany` and `findAndModify`; no matching element, two `$`, a
  dynamic `$rename` and an upsert are BadValue, as in MongoDB. by @xet7.
  Thanks to xet7.

## [v1.110.0](https://github.com/wekan/FerretDB/releases/tag/v1.110.0) (2026-11-14)

### Fixed 🐛

- **Go 1.27.4, compress 1.20.2 and x/net 0.62.0, and no module below a patched
  version**: govulncheck found three advisories that the released binary can
  reach - GO-2026-6859 in the net/http of Go 1.27.3, GO-2026-6865 in
  `klauspost/compress` 1.20.1, and GO-2026-6860 and GO-2026-6866 in
  `golang.org/x/net` 0.61.0 - and the tools module still had OpenTelemetry 1.45.0,
  below the 1.47.0 of WeKan's Dependabot alert #189. Go is now 1.27.4 everywhere a
  release picks it (both `go` directives, the Dockerfiles, `build.sh` and both
  release workflows), and compress, x/net and every OpenTelemetry module are at
  the patched versions in all three go.mod files, after which govulncheck reports
  nothing. `tests/dependency-floors.py` pins those floors and the Go version of
  every one of those places, with negative tests for the versions found. by
  @xet7. Thanks to xet7.

## [v1.109.0](https://github.com/wekan/FerretDB/releases/tag/v1.109.0) (2026-11-12)

### Fixed 🐛

- **The integration module follows the main module again**
  ([a937c4761](https://github.com/wekan/FerretDB/commit/a937c476a1be7ce20dc4060f80fd4c2cd404c80a)): v1.108.0 was tagged
  on a commit whose `integration/go.mod` and `go.sum` lagged the main module, so
  `tests/integration-module-sync.py` failed and the release job stopped before
  it built any binary - the v1.108.0 GitHub Release has none. `integration/`
  now records the main module's versions. by @xet7. Thanks to xet7.

### Other Changes 🤖

- **A release stops before it publishes anything when its source checks fail**
  ([64cd16f23](https://github.com/wekan/FerretDB/commit/64cd16f231bc56db1e71b754754efe4845986a3b)): the checks ran
  inside the build step, after the tag had been pushed and the GitHub Release
  created, which is how v1.108.0 got a release with no binaries. They now run
  first in `release-all.yml` and `release-all-missing.yml`. A run with an empty
  version on a branch past its tag is refused with what to run instead, rather
  than only "got: v1.108.0-2-g0c99dae2". `tests/release-version.sh` pins the
  order and the message. by @xet7. Thanks to xet7.

## [v1.108.0](https://github.com/wekan/FerretDB/releases/tag/v1.108.0) (2026-11-12)

### Fixed 🐛

- **`{field: {$eq: value}}` uses the SQL filter and the indexes**
  ([3d06e00be](https://github.com/wekan/FerretDB/commit/3d06e00bea47e1118a7fcae54672217cd3263b28)): only a plain
  equality was pushed down, so a client writing each equality as `$eq` read
  and decoded the whole collection for every lookup by `_id`. A string,
  ObjectID or boolean `$eq` now gets the same WHERE as `{field: value}`.
  by @xet7. Thanks to xet7.

- **A field named like one of SQLite's own columns is found by its value**
  ([e45515c15](https://github.com/wekan/FerretDB/commit/e45515c155860a3d12844bee4cff32c19e702cc4)): a label was written
  double-quoted, and SQLite reads a double-quoted name as a column first, so a
  filter on a field named `rowId`, `oid` or `_rowid_` read ROWID instead and
  matched nothing - the client's History completion receipts, queried by
  `rowId`, were never found. Those names are written as string literals now,
  every other name as before, so existing indexes keep serving their queries.
  by @xet7. Thanks to xet7.

- **A negation over an array of documents holds only for every element**
  ([9e211ce94](https://github.com/wekan/FerretDB/commit/9e211ce9468cf229ecaf2b7489d3178504fcb409)): `{"a.b": {$ne: x}}`
  matched a document with an element whose `b` was `x` as long as another
  element's was not, so an add-once update guarded by `$ne` pushed duplicates.
  `$ne`, `$nin` and `$not` now hold only for every value of the path, as in
  MongoDB; other operators still hold for any one. by @xet7. Thanks to xet7.

## [v1.107.0](https://github.com/wekan/FerretDB/releases/tag/v1.107.0) (2026-11-04)

### Fixed 🐛

- **The integration module follows the main module again**: the dependency bumps
  of #52 and #53 (go-hdb 1.20.2, pgx 5.12.0, puddle 2.2.3, prometheus/common
  0.73.1, modernc sqlite 1.61.1) updated only the main `go.mod`, so
  `tests/integration-module-sync.py` failed and the v1.106.0 release job stopped
  before it built any binary. `go mod tidy` in `integration/` brings its
  requirements up to the main module's. by @xet7. Thanks to xet7.

## [v1.106.0](https://github.com/wekan/FerretDB/releases/tag/v1.106.0) (2026-11-04)

### Fixed 🐛

- **SQLite: a membership test reads the array from the column, not from the text of
  `->`**: `{members: {$elemMatch: {userId: X}}}` was `json_type(col->"members")`
  and `json_each(col->"members")`. `->` renders the whole array as JSON text, and
  both functions then parse that text again - for every row, in every All Boards
  and Due Cards query. They now take the column and a path
  (`json_each(col, '$."members"')`), which SQLite walks in place, for a plain
  top-level field name; any other name keeps the old form. On 2,308 boards the
  visible-boards query went from 26.2 to 15.7 ms with the same rows, and in the
  WeKan speed test All Boards count went from 6.9 to 4.9 ms, All Boards page from
  5.9 to 3.9 ms and Due Cards from 54.5 to 43.9 ms; the answers of 12 queries (169)
  are identical. `TestElemMatchReadsTheColumnAndFindsTheSameRows` runs the old and
  the new form on documents with a string beside the objects, a field that is not
  an array, a missing one and a JSON null, and requires the same rows. by @xet7.
  Thanks to xet7.
- **MySQL: the metadata table's generated columns are VIRTUAL**: they were
  `STORED`, and TiDB refuses `ALTER TABLE ... ADD COLUMN ... STORED`, so FerretDB
  on it failed at its first database. The table has one row per collection, so
  MySQL and MariaDB lose nothing. `TestMetadataGeneratedColumnsAreVirtual` reads
  the statements and fails on a `STORED` one. With it the WeKan speed test runs on
  TiDB 7.5 (Apache-2.0, one process, its own storage) and gets the same answers
  as MongoDB. by @xet7. Thanks to xet7.
- **PostgreSQL: a table is analyzed once its indexes are created**: PostgreSQL
  gathers statistics for an expression index (`_jsonb->'field'`) only when the
  table is `ANALYZE`d, and autovacuum does that a minute or more after a bulk
  load. Until then the planner had no estimate, guessed one row for a query that
  returns 2,000, and chose a plan with no parallelism: a due cards query over
  15,377 cards took 400 ms, and 80 ms once the table was analyzed. Creating
  indexes now ends with an `ANALYZE` of the table (a failure is logged, never
  the caller's). `TestIndexesCreateAnalyzesTheTable` checks that the index has
  statistics when `createIndexes` returns, and fails without it. by @xet7.
  Thanks to xet7.

## [v1.105.0](https://github.com/wekan/FerretDB/releases/tag/v1.105.0) (2026-10-31)

### Fixed 🐛

- **`distinct` works when some documents do not have the fields it reads**:
  on SQLite, a `distinct` whose key or filter names a field that older
  documents never had failed with `sjson.UnmarshalFields: missing schema for
  key`. The pushdown builds each row with `json_object`, and for a document
  without the field both its schema and its value are SQL NULL, which became
  `"key":null` in the schema - a shape the decoders refused. A null schema
  with a null value now means the field is absent, as MongoDB treats it:
  `distinct` skips it and `{$nin: [null]}` excludes it, while an explicit
  `null` is still `null`. A database migrated from MongoDB 3 hit this on its
  first start, and a startup repair that needed the `distinct` could not run
  (wekan/wekan Sandstorm grain). `TestDistinctPushdownAbsentField` runs the
  generated SQL on SQLite and decodes the rows; `TestAbsentField` checks every
  decoder, and that anything else without a schema is still refused. by
  @xet7. Thanks to xet7.

## [v1.104.0](https://github.com/wekan/FerretDB/releases/tag/v1.104.0) (2026-10-30)

### Fixed 🐛

- **No MPTCP listener by default**: CVE-2026-98432 is a Linux kernel
  use-after-free in IPv4 TCP connection handling, shown to give remote code
  execution through an MPTCP listener, and since Go 1.24 every Linux listen
  socket of a Go program is MPTCP unless the program says otherwise. `go.mod`
  sets `godebug multipathtcp=0`, so every build has it off by default
  (`DefaultGODEBUG=multipathtcp=0` in `go version -m`), and
  `GODEBUG=multipathtcp=1` still turns it on. The real fix is a patched kernel.
  `tests/mptcp-off.py`, run by both release workflows, fails without the
  setting or when something turns MPTCP back on. by @xet7. Thanks to xet7.

## [v1.103.0](https://github.com/wekan/FerretDB/releases/tag/v1.103.0) (2026-10-28)

### Fixed 🐛

- **Go telemetry is off in the Dockerfiles, the Taskfile and the release
  workflows too**: v1.102.0 turned the Go toolchain's own telemetry off in
  `build.sh` only. `ENV GOTELEMETRY=off` in the Dockerfile does not do it, and
  the Dockerfiles under `build/ferretdb`, the Taskfile and the workflows'
  `setup-go` steps had nothing at all. Each golang build stage now runs `go
  telemetry off`, every Taskfile task that runs go depends on a
  `go-telemetry-off` task, and the workflows run it right after `setup-go`.
  `tests/go-telemetry-off.py` fails when something runs go without it, with a
  negative test for the environment variable alone. by @xet7. Thanks to xet7.

## [v1.102.0](https://github.com/wekan/FerretDB/releases/tag/v1.102.0) (2026-10-28)

### Fixed 🐛

- **go-jose 4.1.6 in the tools module**: go-jose/v4 4.1.4, required
  indirectly through golang.org/x/pkgsite, golang.org/x/perf and go-task,
  validated the RSA modulus and primes of a JWK without bounds, so a crafted
  key took cubic CPU time (Dependabot alert #55). It is only in the tools
  module, so the released binary does not change. `tests/dependency-floors.py`
  now checks every go.mod against the first patched version of each fixed
  advisory, with a negative test for the alerted version, in both release
  workflows. by @xet7. Thanks to xet7.
- **The Go toolchain's own telemetry is off**: `GOTELEMETRY=off` in the
  environment did not change it - `go env GOTELEMETRY` still said `local`, and
  every go command wrote counters under the user's config directory (nothing
  was uploaded). The mode is read only from the file `go telemetry off`
  writes, so `build.sh` runs it before any other go command. by @xet7. Thanks
  to xet7.
- **A SQLite unit test failed now and then**: `TestOrderedQueryNotUsed` left
  two query iterators open, and the debug build panics on one when the GC
  finalizes it, failing the whole package. It closes them. by @xet7. Thanks to
  xet7.

### Other Changes 🤖

- **Sync the integration module with the main module after #51**: go-hdb
  1.19.3 was in the main module only, so `tests/integration-module-sync.py`
  failed. The unit tests, vet, the SQLite integration suite, the telemetry
  audits and govulncheck (no reachable vulnerability) pass. by @xet7. Thanks to
  xet7.
- **Bump SAP go-hdb from 1.19.2 to 1.19.3** in the main module (#51) by
  @dependabot. Thanks to dependabot.
- **Bump oapi-codegen from 2.8.0 to 2.8.1** in the tools module (#50) by
  @dependabot. Thanks to dependabot.
- **Bump markdownlint-cli2 to v0.24.0, MySQL to 26.10.0 and Trivy to 0.76.1**
  build dependencies images (#49) by @dependabot. Thanks to dependabot.

## [v1.101.0](https://github.com/wekan/FerretDB/releases/tag/v1.101.0) (2026-10-25)

### New Features 🎉

- **SQLite stores documents as SQLite JSONB**: every filter, sort key, index
  and multikey trigger used to parse a document's JSON text again. New
  collections are stored in SQLite's binary JSONB, and an existing database is
  converted once when it is opened, table by table in a transaction - 204,212
  documents took 81 s; a table that fails stays text and keeps working.
  Documents are turned back into the same text in Go. On 61,507 cards, due cards
  went from 1,003 to 519 ms, All Boards from 95 to 42 ms and creating the 44
  indexes from 107 to 70 s; nothing got slower. After the conversion an older
  FerretDB cannot read the database. by @xet7. Thanks to xet7.
- **`$or` and `$elemMatch` answered in PostgreSQL and MySQL**: an `$or` whose
  every branch can be pushed down, and `{array: {$elemMatch: {field: value}}}`,
  are now conditions in the database (PostgreSQL through the array's GIN index)
  instead of reading every candidate for Go to filter. WeKan's due cards query
  went from 2,031 to 815 ms on PostgreSQL and from 1,957 to 750 ms on MySQL on
  61,507 cards. MariaDB, whose JSON is text that every JSON function parses
  again, keeps only what an index answers. by @xet7. Thanks to xet7.

### Fixed 🐛

- **A long `$in` ran for minutes on MySQL and MariaDB**: it was an OR of one
  `JSON_CONTAINS` per value, and 2,596 board ids over 20,000 cards made 52
  million comparisons. More than 32 strings are now one plain `IN`. by @xet7.
  Thanks to xet7.

## [v1.100.0](https://github.com/wekan/FerretDB/releases/tag/v1.100.0) (2026-10-25)

### New Features 🎉

- **SQLite sorts in the database**: a sorted query read, decoded and kept every
  matching document in Go to return a few - ten newest users, the first page of
  a list. SQLite now orders the row ids by a key that reproduces MongoDB's order
  for simple values, and documents are fetched a batch at a time in that order:
  the ten newest of 30,000 users allocate 2.6 MB instead of 264 MB in the same
  time, and the first batch of an unlimited sort comes 30% sooner. A document
  whose sort field holds an array, a document, NaN or an infinity comes first,
  and then everything is sorted in Go as before. by @xet7. Thanks to xet7.
- **PostgreSQL answers membership tests from a GIN index**: an index whose
  leading key is `ARRAY.FIELD` (`members.userId`) also gets a `jsonb_path_ops`
  GIN index of the array, and `{members: {$elemMatch: {userId: X}}}`, alone or
  in an `$or` of indexed branches, uses it instead of reading the whole table.
  by @xet7. Thanks to xet7.
- **Multikey side tables for MySQL and MariaDB**: as on SQLite, an index whose
  leading key is `ARRAY.FIELD` gets a side table of element values and `_id`s,
  kept current by triggers, so a membership test reads only the matching
  documents. MariaDB has no multi-valued indexes, so both use the same table.
  If the account may not create triggers (MySQL with binary logging and no
  SUPER), nothing is created and queries read the collection as before. by
  @xet7. Thanks to xet7.

### Fixed 🐛

- **MySQL and MariaDB reads did not use their indexes**: an equality or `$in`
  on an indexed field read the whole table - a card by `_id` took 3.4 s on
  MySQL and 18.7 s on MariaDB among 615,070. It now narrows through the index's
  generated column and takes 1.8 ms. Generated columns are `VIRTUAL`, so adding
  the 44 indexes of a 600,000-document database takes 157 s instead of 20
  minutes; an index of four or more fields indexes prefixes, so it fits the
  3,072-byte key limit; and a field path with a dash or a digit
  (`services.accounts-lockout.unlockTime`, `profile.emailBuffer.0`) no longer
  fails with "Invalid JSON path expression". Those indexes used to be missing.
  by @xet7. Thanks to xet7.
- **A top-level `$and` read the whole table on PostgreSQL, MySQL and MariaDB**:
  their pushdown skipped it, so a query that wraps its conditions - WeKan's due
  cards, `{$and: [{boardId: {$in: [...]}}, ...]}` - read every document. Each
  branch is now pushed down, as on SQLite. by @xet7. Thanks to xet7.
- **MySQL and MariaDB ran a membership subquery once per row under `$or`**: All
  Boards for a user with a starred board took 900 ms on MySQL and 5.7 s on
  MariaDB among 92,000 boards. An `$or` of `_id` sets is now one `UNION ALL`
  the database joins, and takes 6-7 ms. by @xet7. Thanks to xet7.
- **A new Quay repository refused the first push**: Docker publication pushed
  five of six images and stopped on `quay.io/wekan/ferretdb-sqlite` with "401
  UNAUTHORIZED", because a Quay robot account cannot create a repository. The
  error now says what to set up on quay.io. by @xet7. Thanks to xet7.
- **`release-all-missing.yml` stopped before building anything**: its
  self-tests inherited the job's `FERRETDB_DIST_SKIP_LIST`, so their fixture
  builds skipped every platform already on the release and the telemetry test
  failed; the tests now drop the job's build controls. by @xet7. Thanks to xet7.

## [v1.99.0](https://github.com/wekan/FerretDB/releases/tag/v1.99.0) (2026-10-24)

### New Features 🎉

- **`ferretdb-sqlite-<arch>` release binaries**: every platform now has a
  second binary beside `ferretdb-<arch>[.exe]`, `ferretdb-sqlite-<arch>[.exe]`,
  built with `-tags ferretdb_no_postgresql,ferretdb_no_mysql` and without
  `ferretdb_hana`, so the "sqlite" handler is the only one in it (no pgx,
  MySQL or go-hdb driver); linux/amd64 is 35.8 MB instead of 41.2 MB. Each has
  its own `.sha256sum`, and `ferretdb-<arch>` still has every handler.
  `release-all-missing.yml` checks the two separately, so it can add the
  SQLite-only binaries to a release made before them. `./build.sh
  build-sqlite` builds the same binary as `bin/ferretdb-sqlite`. by @xet7.
  Thanks to xet7.
- **`ferretdb-sqlite` Docker image**: `docker.yml` publishes
  `wekanteam/ferretdb-sqlite`, `quay.io/wekan/ferretdb-sqlite` and
  `ghcr.io/wekan/ferretdb-sqlite` beside the `ferretdb` images, multi-arch on
  the platforms its `ferretdb-sqlite-<arch>` binaries and mongosh exist for,
  from the same `Dockerfile.release` (`FERRETDB_ASSET` picks the binary). A
  release without those binaries publishes only `ferretdb`, with a warning; one
  image or registry failing does not stop the others. by @xet7. Thanks to
  xet7.
- **A build without PostgreSQL defaults to its own handler**: `--handler`
  defaulted to "postgresql" even in a build that leaves it out, so the
  SQLite-only binary refused to start without `--handler=sqlite`. The default
  is now "postgresql" when it is built in and otherwise the first handler the
  build has. by @xet7. Thanks to xet7.
- **`ferretdb_no_mysql` build tag**: the "mysql" handler and its
  `--mysql-url` flag can now be left out of a build, the same way
  `ferretdb_no_postgresql` and `ferretdb_no_sqlite` already leave out theirs.
  A client that only ever runs the "sqlite" handler can build with
  `-tags ferretdb_no_postgresql,ferretdb_no_mysql` (and without
  `ferretdb_hana`): the linux/amd64 binary goes from 41,009,312 to 35,569,824
  bytes. Default builds are unchanged. See wekan/wekan Sandstorm
  `Smaller-wekan-spk.md`. by @xet7. Thanks to xet7.
- **Multikey side tables for SQLite**: an index whose leading key is
  `ARRAY.FIELD` (`members.userId`) now has a side table of element values and
  `_id`s, kept current by triggers, so a membership test
  (`{members: {$elemMatch: {userId: X}}}`, alone or in an `$or` whose other
  branches name `_id`s) reads only the matching documents instead of parsing
  the array of nearly every row. Existing databases get the tables once when
  opened (index format 3). On wekan/wekan's database speed test (615,070
  cards, 92,306 boards), the All Boards count of an ordinary user went from 6.2
  s to 2 ms; for the busiest, a member of 6,399 boards, from 8 to 4.6 s - the
  rest is decoding and sorting those boards. by @xet7. Thanks to xet7.

### Fixed 🐛

- **MariaDB lost every update and delete by a string `_id`**: MariaDB 12.3
  compares two equal JSON strings as different, so `updateOne({_id: "a"})`
  matched nothing and was still reported as made. Updates and deletes now use
  the `_id` index's generated column with an exact comparison - on MySQL too,
  where each one used to read the whole table (an edit took 8.6 s on 600,000
  documents). New generated columns are `utf8mb4_bin`, so `_id` `"A"` and `"a"`
  are no longer a duplicate key. by @xet7. Thanks to xet7.

- **PostgreSQL answers equality and `$in` from the field's index**: the
  field name was a query parameter (`_jsonb->$1 @> $2`), which no expression
  index can match, so every query read the whole table - one document by `_id`
  took 1.3 s in a table of 600,000. The field is now a literal and the array
  case an index range. by @xet7. Thanks to xet7.

- **`$elemMatch` on SQLite failed or missed matches**: a document whose array
  held a string made every `$elemMatch` on that array fail with "malformed
  JSON", and a field named `key`, `value`, `type`, `id` or `path` was compared
  with `json_each`'s column of that name, losing real matches. by @xet7. Thanks
  to xet7.
- **The SQL guard checked SQLite with PostgreSQL rules**: SQLite pools are
  named after their database, so the dialect was never recognised; they now
  declare it. The guard accepts the one `;` that ends a single-statement SQLite
  trigger body and nothing more. by @xet7. Thanks to xet7.

### Other Changes 🤖

- **Faster decoding of stored documents**: a scanner splits a document into
  its raw values instead of `json.Unmarshal` into a map and again for every
  string and nested value, and the schema cache key is a keyed 128-bit hash
  instead of a SHA-256. A 2.2 kB document decodes in 20 µs instead of 65,
  three of its fields in 8 instead of 68. Only the canonical stored form takes
  the fast path; anything else is decoded, or refused, as before, and a fuzz
  test compares the two. by @xet7. Thanks to xet7.
- **Iterator leak tracking only in debug builds**: it captured a stack and set
  a finalizer for every document iterator, about an eighth of the CPU of a
  release build answering large queries. by @xet7. Thanks to xet7.
- **A whole-collection count is `SELECT COUNT(*)`**: `count` without a query
  and `countDocuments({})` no longer fetch and decode every document; the new
  `Collection.CountAll` is exact in every backend. by @xet7. Thanks to xet7.
- **SQLite index choice sees `$or`**: a field every branch of an `$or`
  constrains chooses the index, so a `boardId` lookup written as an `$or` no
  longer reads every row of a less selective index. by @xet7. Thanks to xet7.

## [v1.98.0](https://github.com/wekan/FerretDB/releases/tag/v1.98.0) (2026-10-22)

### Fixed 🐛

- **Build with Go 1.27.3**, which carries security fixes to `crypto/x509`, the
  package FerretDB's TLS listener and its client certificate checks use: the
  release workflows, `build.sh`, every Dockerfile and both `go.mod` files move
  from 1.27.2. by @xet7. Thanks to xet7.

### Other Changes 🤖

- **Update the Go modules**: `golang.org/x/crypto/x509roots/fallback` (the root
  certificates used when the system has none) to 2026-10-20,
  `modernc.org/sqlite` 1.60.1 → 1.61.0 (SQLite 3.53.4 → 3.54.1, so the three
  unit tests that pin SQLite's version and source id follow it), `goja`,
  `golang.org/x/exp`, and `golang.org/x/perf` in the tools module. Unit tests
  with `-tags=ferretdb_debug`, the telemetry test and `go vet` pass. by @xet7.
  Thanks to xet7.

## [v1.97.0](https://github.com/wekan/FerretDB/releases/tag/v1.97.0) (2026-10-22)

### Other Changes 🤖

- **Cancel workflow keeps stopping a release run**: `tests/release-upload.py`
  fails on a job on `always()`, which Cancel workflow does not stop, that is a
  reusable workflow or has no timeout of 60 minutes or less. Today only steps
  use `always()`, and no job does. by @xet7. Thanks to xet7.

## [v1.96.0](https://github.com/wekan/FerretDB/releases/tag/v1.96.0) (2026-10-20)

### Other Changes 🤖

- **Bump getkin/kin-openapi from 0.144.0 to 0.149.0**, with
  santhosh-tekuri/jsonschema from 6.0.2 to 6.0.3, in the tools module (#45)
  by @dependabot. Thanks to dependabot. Both are indirect dependencies of
  oapi-codegen, a tool this fork builds but generates nothing with, and neither
  is in the main or integration module, so the released binary does not change.
  All seventeen tool binaries build with `go generate`, `go vet` passes on the
  in-repo tools, and `go mod tidy` changes nothing further.

## [v1.95.0](https://github.com/wekan/FerretDB/releases/tag/v1.95.0) (2026-10-15)

### Other Changes 🤖

- **Ship the dependencies the tests run with.** The integration module links
  the main module's code with its own versions, so after #41 bumped
  prometheus/client_golang to 1.25.0 in the integration group alone, the
  integration tests ran with 1.25.0, procfs 0.22.0 and klauspost/compress
  1.20.1 while the released binary kept 1.24.1, 0.21.1 and 1.19.1; and
  montanaflynn/stats, which the binary links through the MongoDB driver, had
  drifted the same way (0.9.0 shipped, 0.12.7 tested). The main module now
  requires the same versions, and `tests/integration-module-sync.py` fails
  when a shared requirement differs in either direction, not only when the
  integration module lags. Build, vet, the unit tests, the SQLite integration
  suite and the release guards, telemetry audits included, pass by @xet7.
  Thanks to xet7.

- **Bump prometheus/client_golang from 1.24.1 to 1.25.0** in the integration
  module (#41) by @dependabot. Thanks to dependabot.

- **Regenerate the String() methods with stringer from golang.org/x/tools
  0.52.0.** After #43 `go generate ./...` rewrote seven `*_string.go` files: for
  an enum that does not start at zero, the new stringer indexes with a copy
  instead of shifting the receiver, so a value outside the enum prints as
  itself. The output is otherwise the same; committing it keeps the tree clean
  after code generation. Build and the unit tests pass by @xet7. Thanks to xet7.

- **Sync the integration module with the main module after #44.** #44 moved
  SAP go-hdb to 1.19.2, prometheus/common to 0.72.1, golang.org/x/crypto to
  0.58.0 and golang.org/x/sys to 0.49.0 (with x/net, x/sync and x/text) in the
  main module only, so `tests/integration-module-sync.py` failed and read-only
  builds in integration/ needed go.mod updates. `go mod tidy` brings it in line.
  Build (also with the HANA tag), vet, the unit tests, the SQLite integration
  suite, govulncheck and the release guards pass by @xet7. Thanks to xet7.

- **Bump SAP go-hdb from 1.19.0 to 1.19.2, prometheus/common from 0.72.0 to
  0.72.1, golang.org/x/crypto from 0.57.0 to 0.58.0 and golang.org/x/sys from
  0.48.0 to 0.49.0** in the main module (#44) by @dependabot. Thanks to
  dependabot.

- **Bump golang.org/x/pkgsite from 0.5.0 to 0.6.0, golang.org/x/tools from
  0.51.0 to 0.52.0 and golang.org/x/vuln from 1.8.0 to 1.9.0** in the tools
  module (#43) by @dependabot. Thanks to dependabot. All seventeen tool binaries
  build with `go generate`; govulncheck 1.9.0 finds no vulnerability the code
  reaches.

## [v1.94.0](https://github.com/wekan/FerretDB/releases/tag/v1.94.0) (2026-10-13)

### Fixed 🐛

- **Build with Go 1.27.2 and golang.org/x/net v0.60.0.** The Quay scan of
  the WeKan v12.38 image listed the `ferretdb` binary's Go 1.27.0 standard
  library (GO-2026-6599 to GO-2026-6617, fixed in 1.27.2) and x/net v0.59.0
  (GO-2026-6603, -6610, -6611, -6612, -6617, fixed in 0.60.0). `build.sh`, the
  Dockerfile, both release workflows and the `go` line of every module now
  require 1.27.2, and all three modules use x/net v0.60.0. govulncheck finds
  nothing the code reaches, by @xet7. Thanks to xet7.

- **The Docker image takes Debian's security updates.** Its final stage
  installed three packages on `debian:trixie-slim` but never upgraded the
  base image's own, so a fix Debian had already released stayed out until the
  base image was republished; the v12.38 scan found liblzma5 5.8.1-1+deb13u1
  with deb13u2 available. `Dockerfile.release` now runs `apt-get upgrade -y`,
  as the WeKan image does, by @xet7. Thanks to xet7.

## [v1.93.0](https://github.com/wekan/FerretDB/releases/tag/v1.93.0) (2026-10-12)

### Other Changes 🤖

- **Release All works with a GitHub CLI older than 2.48.** The release scripts
  read GitHub's lists with `gh api --paginate --slurp`, and an older `gh`
  stopped the release with "unknown flag: --slurp". The pages `--paginate`
  prints one after another are now read in turn; a truncated page is still an
  error, by @xet7. Thanks to xet7.

- **Release binaries and the Docker image are built without symbol tables and
  DWARF debug data.** `-ldflags "-s -w"` takes the amd64 binary from 57.7 MB to
  40.3 MB; it is in every WeKan bundle, image and snap. Panics still print full
  stack traces with function names, and the version still comes from the
  embedded build/version files, by @xet7. Thanks to xet7.

## [v1.92.0](https://github.com/wekan/FerretDB/releases/tag/v1.92.0) (2026-10-10)

### Fixed 🐛

- **Fix `$group` accumulators after the first, `$min`/`$max` of null, and
  capped `max` ([7fc21b45](https://github.com/wekan/FerretDB/commit/7fc21b45)).** Found by
  comparing the conformance catalogue with MongoDB 8 and 9: `$group` handed all
  its accumulators one iterator, so every accumulator after the first saw an
  empty group (`$min`/`$max` after `$avg` answered null, `$last` null and
  `$push` `[]` after `$first`); `$min` and `$max` took null as the smallest
  value instead of skipping it; and a capped collection kept more than `max`
  documents until the periodic cleanup ran. Each accumulator now gets its own
  iterator, null is skipped, and an insert trims a capped collection to `max`
  at once, by @xet7. Thanks to xet7.

## [v1.91.0](https://github.com/wekan/FerretDB/releases/tag/v1.91.0) (2026-10-10)

### Other Changes 🤖

- **Fix the Docker image job's first test step
  ([c2f7f5e8](https://github.com/wekan/FerretDB/commit/c2f7f5e8)).** The v1.90.0 run
  stopped with only "exit code 1": the Docker release guard still required
  `docker/setup-qemu-action`, which the job replaced with registering qemu from
  the binfmt image pulled through `build/ferretdb/pull-image.sh`. The guard now
  checks that pull and registration, and names a failing check, by @xet7.
  Thanks to xet7.

## [v1.90.0](https://github.com/wekan/FerretDB/releases/tag/v1.90.0) (2026-10-10)

### Other Changes 🤖

- **Pull the Docker image job's base images with retries and Docker Hub
  mirrors ([678ee35b](https://github.com/wekan/FerretDB/commit/678ee35b)).** The v1.89.0
  image run died before building anything on Docker Hub's anonymous pull limit.
  The job now logs in to Docker Hub for pulls when its secret is set, and pulls
  binfmt, BuildKit and the PowerPC check's Debian image through
  `build/ferretdb/pull-image.sh`, which retries and falls back to mirror.gcr.io
  and Amazon ECR Public; BuildKit takes mirror.gcr.io as its Docker Hub mirror
  for the `FROM` images. `tests/pull-image.py` covers each case with negative
  tests, by @xet7. Thanks to xet7.

## [v1.89.0](https://github.com/wekan/FerretDB/releases/tag/v1.89.0) (2026-10-10)

### Fixed 🐛

- **Push dotted-path filters such as `{'meta.cardId': {$in: [...]}}` down to
  SQLite, safely.** The handler removed every dotted key from the filter it
  passed to the backend unless the experimental nested pushdown was on, so
  each such `find` read and decoded the whole collection in Go: opening one
  large WeKan board (wekan/wekan#6745) ran 51 full scans of a 4,000-document
  attachments collection, 3.6 s of decoding. The SQLite pushdown of a dotted
  path is now a superset of MongoDB's match - every condition is ORed with
  `path IS NULL`, which keeps a document whose path runs through an array of
  documents, where the `->` chain yields NULL but MongoDB still matches - and
  that arm reads the same expression, so SQLite answers it from the dotted
  expression index (MULTI-INDEX OR). With that, the SQLite handler passes
  dotted keys to the backend by default; the other backends keep removing
  them. `TestQueryDottedPathThroughArray` pins that the array row stays a
  candidate and another value does not by @xet7. Thanks to xet7.

- **Decode only the filter's fields for counts.** `count`, and an aggregation
  that only counts (`$match`, `$skip`, `$limit`, then `$count` or a `$group`
  with a constant `_id` and `{$sum: <number>}` accumulators - what drivers
  send for `countDocuments`), decoded every candidate document completely,
  long text fields included, to read the few fields the filter names. They now
  decode just those fields and `_id`. A filter with `$expr`, `$where`,
  `$jsonSchema`, `$text` or `$function` reads fields its keys do not name, so
  it still decodes whole documents - and `find` with an inclusion projection,
  which already decoded only the projected, filter and sort fields, now does
  the same for such filters instead of missing the fields they read by @xet7.
  Thanks to xet7.

- **Show the SQL statement in `DEBUGSPEED` query logs.** The log named the
  filter and sort fields and the index, but not the `WHERE` and `ORDER BY`
  SQLite actually ran, which is what tells a full scan from an index search.
  The statement text holds only `?` placeholders, never a filter value, so the
  log stays shareable by @xet7. Thanks to xet7.

## [v1.88.0](https://github.com/wekan/FerretDB/releases/tag/v1.88.0) (2026-10-07)

### Other Changes 🤖

- **Attach each release binary as soon as it is built, and keep what finished
  when a release run is cancelled.** `release-all.yml` built all 25 platforms
  one after another and uploaded them in its last step, so nothing could be
  downloaded until every platform had compiled, and a cancelled run attached
  nothing at all. The release is now created before the build, and `build.sh`
  hands each binary that compiled and passed its telemetry audit to
  `build/ferretdb/publish-release-asset.sh`, which writes its `.sha256sum` and
  uploads both with `--clobber` and retries. `release-all-missing.yml` does the
  same for what it rebuilds. A catch-up step and the missing-asset check run
  with `always()` once the release exists, so a cancelled or failed run still
  attaches every binary that finished; a half-compiled or unaudited file is
  never attached. What is built, the versioning, tagging and Docker dispatch
  are unchanged. `tests/release-upload.py` pins the order, the retries, the
  cancel path, and that no unfinished file and no bulk upload come back by
  @xet7. Thanks to xet7.

- **Sync the integration module with the main module after the Dependabot
  bumps, and fail the release when it lags again.** The main-module bump
  moved OpenTelemetry to 1.47.0, SAP go-hdb to 1.19.0, modernc sqlite to
  1.60.1 and their indirect dependencies, but integration/go.mod kept the old
  versions, so read-only builds there stopped with "updates to go.mod needed" -
  the same drift as after the go-hdb 1.18.11 bump. `go mod tidy` brings it in
  line; `tests/integration-module-sync.py`, run by both release workflows,
  fails when any requirement shared with the main module is older in the
  integration module. Telemetry stays off by default after these bumps: the
  source and binary telemetry audits pass, the usage reporter stays locked
  disabled, and the OTLP trace exporter is still built only for an explicit
  `--otel-traces-url` by @xet7. Thanks to xet7.

- **Bump SAP go-hdb from 1.18.11 to 1.19.0, prometheus/common from 0.71.0 to
  0.72.0, OpenTelemetry from 1.46.0 to 1.47.0 and modernc sqlite from 1.59.0
  to 1.60.1** in the main module (#38) by @dependabot. Thanks to dependabot.

- **Bump OpenTelemetry from 1.46.0 to 1.47.0 and otelmongo from 0.71.0 to
  0.72.0** in the integration module (#37) by @dependabot. Thanks to
  dependabot.

- **Bump go-task from 3.53.1 to 3.54.0 and golang.org/x/tools from 0.50.0 to
  0.51.0** in the tools module (#39) by @dependabot. Thanks to dependabot.

- **Bump mongo from 8.3.11 to 9.0.2 and trivy from 0.74.0 to 0.75.0** in the
  build dependencies images (#40) by @dependabot. Thanks to dependabot.

## [v1.87.0](https://github.com/wekan/FerretDB/releases/tag/v1.87.0) (2026-10-03)

### Fixed 🐛

- **Record dropped collections and databases in the OpLog.** Only document
  writes were recorded, so a client replaying the OpLog - a point-in-time
  backup or a mirror - kept every document of a collection that had been
  dropped. A drop is now recorded as MongoDB records it, op `c` on `<db>.$cmd`
  with `{drop: <name>}` or `{dropDatabase: 1}`, and wakes waiting tails like
  any other record. A failed drop and anything in `local` are not recorded.
  Found while running WeKan's continuous backup against a FerretDB started
  with `--repl-set-name`, which Docker Compose now does by @xet7. Thanks to
  xet7.

## [v1.86.0](https://github.com/wekan/FerretDB/releases/tag/v1.86.0) (2026-09-30)

### Other Changes 🤖

- **Sync the integration module's go-hdb with the main module again.** The
  Dependabot bump below moved SAP go-hdb to 1.18.11 in the main module only,
  so every build rewrote the integration module's go.mod and go.sum, as after
  the previous bump. They match again; the integration module verifies and
  compiles in read-only module mode by @xet7. Thanks to xet7.

- **Bump SAP go-hdb from 1.18.9 to 1.18.11** in the main module (#35) by
  @dependabot. Thanks to dependabot.

- **Bump markdownlint-cli2 from v0.23.2 to v0.23.3** in the build dependencies
  image (#36) by @dependabot. Thanks to dependabot.

## [v1.85.0](https://github.com/wekan/FerretDB/releases/tag/v1.85.0) (2026-09-29)

### Fixed 🐛

- **Keep MySQL range queries from dropping large positive integers.** MySQL 9.7
  types some positive integers (1577934245000, not 2147483648) as `UNSIGNED
  INTEGER`, which the range pushdown's number guard did not list, so those
  documents vanished from `$gt`/`$lt` results. The guard now lists every JSON
  number type. The same cause made a date range answer no rows, which is why
  Date and Timestamp ranges were never pushed down on MySQL; they now are, in
  exact DECIMAL form. A new conformance case fails on the previous build and all
  110 cases agree on SQLite, PostgreSQL 18, MySQL 9.7 and MariaDB 12.3
  (wekan/wekan#6509) by @xet7. Thanks to xet7.

- **Let the OpLog tail use the capped-collection `ts` index.** The index expression
  and the pushed-down range did not match, so every awaitData poll scanned the
  whole table. MySQL and MariaDB now also receive the range in the index's
  DECIMAL form, with the bound cast too and a non-strict operator so rounding
  keeps it a superset; PostgreSQL gets the literal `'ts'` key, which a cached
  generic plan needs. EXPLAIN on live MySQL 9.7, MariaDB 12.3 and PostgreSQL 18
  shows index range scans with integer and double bounds by @xet7. Thanks to
  xet7.

- **Identify known dependency telemetry keyword false positives.** Report exact
  documented OpenTelemetry and tool dependency matches as informational rather
  than new warnings. New modules, versions, checksums and file locations remain
  unclassified, and source/binary risk checks remain active. Positive and
  negative offline tests verify classification and blocking risk findings
  by @xet7. Thanks to xet7.

### Other Changes 🤖

- **Sync the integration module's dependencies with the main module.** The
  integration module still recorded go-hdb 1.18.4, SQLite 1.58.0 and libc
  1.75.6 after the main module moved to 1.18.9, 1.59.0 and 1.75.7, so every
  build rewrote its go.mod and go.sum. They now match; the module verifies and
  builds by @xet7. Thanks to xet7.

## [v1.84.0](https://github.com/wekan/FerretDB/releases/tag/v1.84.0) (2026-09-23)

### Fixed 🐛

- **Fix Windows release source paths and allow scoped version links.** Use shell-relative source paths
  and support narrowly configured per-file version URL patterns. Offline
  positive and negative release/indicator tests pass; Windows builds and
  hosted publication were not run by @xet7. Thanks to xet7.

- **Accept valid GitHub SSH origins in release launchers.** Accept HTTPS and both SSH URL forms,
  with or without .git, while rejecting other repositories and hosts.
  Offline positive and negative tests and source audits pass; no hosted
  release was run by @xet7. Thanks to xet7.

### Other Changes 🤖

- **Add release menus with automated checks for shell and Windows.** Release All checks
  Upcoming notes, prepares the next v1 version, commits pending files and
  dispatches Actions after pushing. Release All Missing preserves the version,
  fills incomplete binary/checksum pairs and retries missing Docker publication.
  Dependency hash changes only warn; automated known-hash, suspicious-keyword
  and new-URL findings stop builds without requiring AI approval. Existing
  telemetry behavior and binary checks remain active. Offline launcher,
  indicator, version and Docker retry tests pass; hosted publication and native
  Windows execution were not run by @xet7. Thanks to xet7.

## [v1.83.0](https://github.com/wekan/FerretDB/releases/tag/v1.83.0) (2026-09-23)

### Fixed 🐛

- **Restore PowerPC Docker release builds.** Install `libatomic1` in the runtime
  image so the official PowerPC Node binary can load `libatomic.so.1`. Keep the
  matching Node version, JavaScript and mongosh smoke checks. Build the PowerPC
  image locally under emulation and verify container startup and a successful
  mongosh database ping by @xet7. Thanks to xet7.

- **Publish Docker images to available registries despite another registry's
  failure.** Isolate authentication and build/push attempts for Docker Hub,
  Quay.io and GHCR. Retry logins with a timeout and continue after unavailable
  registries or invalid credentials. Report partial failures after all attempts
  while retaining successful publications. Add mocked regression coverage for
  healthy, offline, transient and failed pushes, invalid credentials and release
  versions; retain telemetry checks before publication by @xet7. Thanks to xet7.

## [v1.82.0](https://github.com/wekan/FerretDB/releases/tag/v1.82.0) (2026-09-23)

### Fixed 🐛

- **Prevent file disclosure through documentation preview image URLs.** Fix
  CodeQL alerts #47 and #48 by selecting preloaded image bytes from an allowlist
  instead of opening request-derived filesystem paths. Reject traversal and
  unknown paths and exclude image symlinks and symlinked directories. Markdown
  pages still reload live; restart the preview after editing image assets.
  Five HTTP-handler regressions cover valid assets, encoded paths, traversal,
  symlink escapes and live page rendering. Run them before the Pages build;
  all tests and the 41-page static documentation build pass locally by @xet7.
  Thanks to xet7.

## [v1.81.0](https://github.com/wekan/FerretDB/releases/tag/v1.81.0) (2026-09-23)

### Other Changes 🤖

- **Keep telemetry removal enforced after dependency updates.** Review the merged
  go-hdb 1.18.9, SQLite 1.59.0 and matching libc 1.75.7 dependencies and refresh
  their source inventory. No default outbound usage reporter was found in the
  dependency changes. Dependency updates by @dependabot. Thanks to dependabot.

- **Run telemetry behavior checks on every local and release build.** Generate
  version metadata before running uncached no-network tests, including fresh
  release checkouts. Keep audited module resolution read-only and reject native
  telemetry signatures. Docker source builds enforce the same source, behavior
  and binary gates; the Docker release workflow rechecks downloaded FerretDB
  binaries. Positive and negative tests cover local, serial and parallel builds.
  SQLite backend, HANA unit and telemetry tests and a macOS ARM64 build passed;
  Docker images, live HANA and the complete platform matrix were not run locally
  by @xet7. Thanks to xet7.

## [v1.80.0](https://github.com/wekan/FerretDB/releases/tag/v1.80.0) (2026-09-23)

### Other Changes 🤖

- **Fail release builds when telemetry removal regresses.** Both release workflows
  review source and pinned dependency inventories, run the telemetry behavior
  tests and check each native binary. Local, serial and parallel builds propagate
  audit failures instead of treating them as unsupported targets. Remove the
  unused beacon URL default; preserve explicitly configured tracing and local
  logging. Native macOS ARM64 compilation, reporter tests and positive/negative
  gate and matrix tests pass. A fresh local macOS ARM64 build also passed
  SQLite startup and mongosh insert/read/update/delete checks, then served as
  the bundled database for a successful WeKan production HTTP startup. Source
  and native telemetry gates passed with no startup errors; hosted releases and
  other native platforms were not run by @xet7. Thanks to xet7.

- **Require Node.js 26 in the packaged mongosh runtime.** Release images and
  the PPC64LE runtime helper now reject an older Node.js major. The companion
  mongosh packages use npm 12.0.2; runtime helper tests pass. Platform images
  will be built by GitHub workflows by @xet7. Thanks to xet7.

## [v1.79.0](https://github.com/wekan/FerretDB/releases/tag/v1.79.0) (2026-09-17)

### Fixed 🐛

- **Keep oplog retries ordered and drain large write batches promptly.** A
  tailable cursor no longer rewinds its delivered-record checkpoint when a
  rescan times out, or advances it for a failed response batch. Query unread
  records before waiting for another notification, and seek from the checkpoint
  on SQLite. Read naturally ordered capped collections incrementally instead
  of sorting the entire log again for a newest-entry lookup. This addresses
  duplicate-insert callbacks and slow session resumes reproduced while
  investigating wekan/wekan#6701. Regression tests cover interrupted scans,
  failed batches, pending records without new writes, lazy natural-order reads,
  and SQLite checkpoint queries; cursor/handler/SQLite tests pass with the race
  detector. A browser test resumes an LDAP account before and after removing
  1,600 directory records. The reporter's database is still unconfirmed, so
  that issue remains open by @xet7. Thanks to Nissulya and xet7.


- **Vet failures now fail the test runner.** Check package discovery and both
  modules' vet results instead of discarding their errors. Keep scratch packages
  excluded, and still check the integration module when the main module fails.
  The shell regression exercises successful vet, failures in each module,
  failed package discovery and an empty package list, and is included in
  `test-all` before vet runs by @xet7. Thanks to xet7.

### Other Changes 🤖

- **Synchronize integration dependencies with the main module.** Record the
  transitive versions selected by the main module's dependency updates so the
  integration tests no longer rewrite their module files. Unit, vet and SQLite
  integration tests pass; SQLite, PostgreSQL, MySQL and MariaDB return identical
  results for all 103 query-conformance cases by @xet7. Thanks to xet7.

## [v1.78.0](https://github.com/wekan/FerretDB/releases/tag/v1.78.0) (2026-09-09)

### Fixed 🐛

- **Hardcoded SQLite version/source-id test pins are updated to 3.53.4.** The
  `modernc.org/sqlite` bump (1.57.0 → 1.58.0, from the earlier "ferretdb"
  dependabot group update) embeds a newer SQLite release (3.53.3 → 3.53.4),
  which three tests pinned by exact string: `TestDefaults` in
  `internal/backends/sqlite/metadata/pool/pool_test.go`
  (`sqlite_version()`/`sqlite_source_id()`), and the `BackendVersion` checks
  in `internal/backends/backend_test.go` and
  `internal/backends/sqlite/metadata/registry_test.go`. The dependency bump
  is the intended change; the guards are updated to match it by @xet7.
  Thanks to xet7.

## [v1.77.0](https://github.com/wekan/FerretDB/releases/tag/v1.77.0) (2026-09-09)

### Fixed 🐛

- **Storing an Infinity/-Infinity double no longer fails.** `mongorestore`
  restoring a wekan `cards` collection with a `sort: -Infinity` value failed
  one document with `invalid value: { "sort": -Inf } (infinity values are not
  allowed)`, even though real MongoDB stores +Inf/-Inf doubles without
  complaint. The root cause was one level down from that check: sjson (the
  JSON-based encoding documents are stored as) already special-cased NaN as
  the string `"NaN"` because Go's `encoding/json` cannot marshal NaN/Inf
  floats directly, but never did the same for Infinity, so
  `internal/types/document_validation.go` rejected it outright rather than
  hand the storage layer a value it could not round-trip.
  `internal/handler/sjson/double.go` now encodes ±Infinity as `"Infinity"`/
  `"-Infinity"` strings the same way, `internal/handler/sjson/sjson.go`'s
  single-value fast path decodes them back, and the document-validation
  rejection is removed now that storage supports it. The same restriction on
  a `$mul` that overflows to infinity
  (`internal/handler/common/update.go`) is removed for the same reason -
  real MongoDB allows that too. `TestDouble` in
  `internal/handler/sjson/double_test.go` and `TestDocumentValidateData` in
  `internal/types/document_validation_test.go` pin the round-trip and the
  now-valid documents; `TestInfinityDouble` and `TestUpdateProduceInfinity`
  in `integration/` (replacing the two cases removed from
  `TestDiffDocumentValidation` and the former `TestDiffUpdateProduceInfinity`,
  since infinity is not actually a difference from MongoDB) cover the
  insert/read/update round-trip against a live server by @xet7. Thanks to
  xet7.

- **The tools module no longer resolves a gRPC-Go with an xDS-server crash
  vulnerability.** Dependabot alert #47:
  [GHSA-2v4p-qf9q-27wj](https://github.com/advisories/GHSA-2v4p-qf9q-27wj) -
  a gRPC-Go server configured with `xds.NewGRPCServer()` crashes (High
  severity, Denial of Service) on a crafted request missing both the
  `:authority` and `Host` headers, affecting `google.golang.org/grpc` >=
  1.83.0, < 1.83.2. The root module and `integration/go.mod` were already on
  the patched 1.83.2 (PR #24, #25), but `tools/go.mod` - a separate module
  pulling grpc in indirectly through `golang.org/x/pkgsite` - was missed and
  stayed on the vulnerable 1.83.1. `go get google.golang.org/grpc@v1.83.2`
  followed by `go mod tidy` brings it to the patched version; `go mod
  verify` and `go list -m all` both succeed with the updated graph by
  @xet7. Thanks to xet7.

### Other Changes 🤖

- **The gRPC library receives a follow-up patch release.**
  [PR #24](https://github.com/wekan/FerretDB/pull/24) and
  [PR #25](https://github.com/wekan/FerretDB/pull/25) update
  `google.golang.org/grpc` from 1.83.1 to 1.83.2 in both the root module and
  `integration`. Module checksums verify and the affected packages build by
  @xet7. Thanks to dependabot and xet7.

- **Database-image and build-tooling dependencies are current.**
  [PR #26](https://github.com/wekan/FerretDB/pull/26) bumps the `mongo`
  image used by `build/deps` from 8.3.8 to 8.3.9, and
  [PR #27](https://github.com/wekan/FerretDB/pull/27) bumps the `golang`
  image used by `build/ferretdb` from 1.27.0 to 1.27.1 by @xet7. Thanks to
  dependabot and xet7.

- **Runtime dependencies in the "ferretdb" group are current.**
  [PR #28](https://github.com/wekan/FerretDB/pull/28) updates
  `github.com/SAP/go-hdb` (1.18.2 → 1.18.3), `github.com/go-sql-driver/mysql`
  (1.10.0 → 1.10.1), `github.com/prometheus/client_model` (0.6.2 → 0.6.3),
  `github.com/prometheus/common` (0.70.1 → 0.71.0), `golang.org/x/crypto`
  (0.55.0 → 0.56.0), `golang.org/x/sys` (0.47.0 → 0.48.0) and
  `modernc.org/sqlite` (1.57.0 → 1.58.0, pulling in newer
  `modernc.org/libc`/`modernc.org/memory`). The bump left `integration`'s
  `go.mod`/`go.sum` out of sync with the root module's new indirect-dependency
  versions, which failed `go build ./integration/...` with "updates to go.mod
  needed"; `go mod tidy` there brings it back in sync. Module checksums
  verify and a binary containing the SQLite, PostgreSQL, MySQL and HANA
  handlers builds successfully by @xet7. Thanks to dependabot and xet7.

## [v1.76.0](https://github.com/wekan/FerretDB/releases/tag/v1.76.0) (2026-09-08)

### Other Changes 🤖

- **Removed the Docker Hub/Quay.io registry-overview sync.**
  `DOCKERHUB_AUTH`/`QUAY_AUTH` are scoped for `docker login`/image push, and
  neither registry grants a push-scoped token the rights a
  repository-description write needs - wekan/wekan's `release-all.yml`
  already hit this in production (v11.62) with the identical step. The
  maintainer now updates both registries' overviews by hand, so the step -
  added two releases ago and never able to do more than warn on its own
  failure - is removed entirely rather than kept as a permission workaround,
  along with its `tests/docker-overview-sync.sh` by @xet7. Thanks to xet7.

## [v1.75.0](https://github.com/wekan/FerretDB/releases/tag/v1.75.0) (2026-09-08)

### Other Changes 🤖

- **Telemetry is removed completely, not just defaulted off.** Reporter.report()
  used to build a request and POST it elsewhere whenever
  telemetry state was enabled; only main.go leaving the reporter loop uncalled
  kept that from ever running, and initialState() could still be made to
  return an enabled+unlocked state through the `--telemetry` flag,
  `DO_NOT_TRACK`, or a previously saved state file. initialState() now always
  returns disabled+locked regardless of any of those inputs, reporter.go drops
  the request/response types, the HTTP client and makeRequest/report entirely,
  and `Reporter.Run()` is a no-op that only logs the fork's own notice - so
  even a future caller of `r.Run(ctx)` cannot reintroduce a network call. Every
  message that used to explain how to opt out of telemetry (the CLI flag help
  text, the startup warning banner in `getLog`) is replaced with a notice that
  this fork removes telemetry completely, since there is nothing left to opt
  out of; the flags themselves are kept, accepted and ignored for
  configuration compatibility with upstream FerretDB. `TestRunNeverCallsHome`
  points Reporter at a real, reachable test server and runs it to completion,
  then asserts the server was never called - proving removal rather than
  pinning "nobody calls Run" - and the state-matrix tests that used to assert
  telemetry COULD be turned on now assert it cannot, under the same inputs,
  by @xet7. Thanks to xet7. The companion
  [wekan/mongosh-patches](https://github.com/wekan/mongosh-patches) fork
  received the same treatment for mongosh's own telemetry in the same round of
  work: its `resolveToggleableAnalytics()` also returns the no-op analytics
  sink unconditionally, so mongosh - which WeKan bundles alongside this
  FerretDB build - phones home no more than FerretDB does. Checked separately,
  and confirmed to have no telemetry of its own to remove:
  [wekan/mongo-tools-patches](https://github.com/wekan/mongo-tools-patches),
  the third fork in this same family, which builds the MongoDB Database Tools
  WeKan ships.

## [v1.74.0](https://github.com/wekan/FerretDB/releases/tag/v1.74.0) (2026-09-08)

### New Features 🎉

- **Docker Hub and Quay.io repository overviews stay in sync with README.md.**
  Neither registry updates its long-form repository description on its own, so
  the overview page had drifted from what README.md actually documents. The
  `docker.yml` workflow now adds a step, after the multi-arch image push, that
  reads README.md and pushes it as the overview: to Docker Hub via its
  login-for-JWT-then-PATCH `full_description` API, and to Quay.io via its
  `PUT /api/v1/repository/{repo}` `description` API, reusing the same
  `DOCKERHUB_AUTH`/`QUAY_AUTH` secrets already decoded for `docker login`. GHCR
  needs no such call: a package linked to a GitHub repository already shows
  that repository's own README automatically. Each registry is synced
  independently, the same way the image push already tolerates one registry
  failing without blocking the others, and no token is ever echoed or logged.
  README.md's own Docker links were reformatted as a markdown list so they
  render correctly as the pushed overview. `tests/docker-overview-sync.sh`
  pins the new step's endpoints, request bodies and the no-plaintext-secrets
  rule by @xet7. Thanks to xet7.

### Fixed 🐛

- **Concurrent document modifiers preserve every acknowledged update.** Serialize
  mutation commands across connections for the entire query, modification and
  write, rather than only their final SQL replacement. Concurrent `$addToSet`
  and `$inc` operations no longer overwrite another client's changes, and a
  stale update cannot undo an account-disable change. Share the same boundary
  with namespace mutations, user writes and background TTL/capped cleanup;
  reads, handshakes and awaiting cursors continue independently. Queue waits
  honor connection-context cancellation. This is one server's mutation boundary,
  not cross-process transaction support. SQLite snapshot-controlled regressions
  cover concurrent updates, findAndModify, conditional filters, cleanup
  cancellation and failure release by @xet7. Thanks to xet7.

## [v1.73.0](https://github.com/wekan/FerretDB/releases/tag/v1.73.0) (2026-09-07)

### Fixed 🐛

- **Release numbering stays on FerretDB v1 and advances one minor at a time.**
  Use v1.100.0 after v1.99.0, then v1.101.0, without promoting this SQLite fork
  to FerretDB v2. Remove the inferred increment from prior release gaps, retain
  the .0 patch policy, and reject a mistaken non-v1 release heading before
  changing the changelog or creating a tag. All three release workflows validate
  explicit and resolved tags before building or downloading assets, including
  completion of missing release assets. Regression tests cover ordinary,
  three-digit and patch-reset versions by @xet7. Thanks to xet7.

- **PowerPC Docker images use a working, same-version MongoDB Shell runtime.**
  The packaged cross-built Node binary aborts during V8 initialization before
  executing JavaScript. Discover its version on the target architecture and
  download the official native PowerPC build with its published SHA-256 checksum
  and license. Reject version mismatches and retain JavaScript and mongosh smoke
  checks; regression tests cover version discovery and invalid checksums
  by @xet7. Thanks to xet7.

## [v1.72.0](https://github.com/wekan/FerretDB/releases/tag/v1.72.0) (2026-09-07)

### Fixed 🐛

- **Docker release builds select platforms supported by their runtime.** The
  previous bookworm image had no matching manifest for several requested CPUs,
  aborting builds for every registry. Use trixie with CA certificates and the
  C++ runtime required by bundled mongosh; select its seven supported runtime
  targets and explicitly report ARMv6, ARMv5 and Loong64 container omissions
  while retaining standalone binaries. Download shell packages only for present
  supported server assets, fail on missing matching packages, and smoke-test
  FerretDB, Node and mongosh on the target architecture before publication.
  Regression coverage exercises full, partial, missing-shell and empty releases
  by @xet7. Thanks to xet7.

## [v1.71.0](https://github.com/wekan/FerretDB/releases/tag/v1.71.0) (2026-09-07)

### New Features 🎉

- **Release builds include Android ARM64.** The same CGO-free embedded SQLite
  build used by the other portable binaries compiles for Android arm64, and
  release notes and regression coverage keep the new asset in the canonical
  target order by @xet7. Thanks to xet7.

## [v1.70.0](https://github.com/wekan/FerretDB/releases/tag/v1.70.0) (2026-09-07)

### New Features 🎉

- **Release builds cover every additional native OS/CPU combination supported
  by the embedded SQLite stack.** Compile probes with the release Go toolchain
  add FreeBSD 386, ARMv5, ARMv6 and ARMv7, NetBSD amd64, and OpenBSD amd64 and
  arm64 beside the existing Linux, Windows, macOS and FreeBSD targets. The same
  probes reject AIX, DragonFly, Illumos, MIPS, big-endian PowerPC, unsupported
  BSD architectures, Plan 9 and Solaris where modernc SQLite does not compile,
  so the release list represents buildable binaries rather than aspirational
  matrix entries by @xet7. Thanks to xet7.

- **Published multi-architecture FerretDB containers include MongoDB Shell.**
  The release workflow downloads architecture-matched packages and checksums
  directly from [wekan/mongosh-patches releases](https://github.com/wekan/mongosh-patches/releases),
  verifies every package before building, and exposes `mongosh` on `PATH` in
  each supported image. The release-all workflow can select an explicit shell
  release or default to the newest one. Static integration coverage verifies
  the repository, checksum and target-architecture wiring by @xet7. Thanks to
  xet7.

## [v1.69.0](https://github.com/wekan/FerretDB/releases/tag/v1.69.0) (2026-09-05)

### Fixed 🐛

- **New and changed passwords can no longer create weak SCRAM-SHA-1
  credentials.** `createUser` and password-bearing `updateUser` now default to
  SCRAM-SHA-256 and reject an explicit SCRAM-SHA-1 mechanism. The MD5 password
  preparation and its ineffective CodeQL suppression are removed completely,
  resolving CodeQL alert 46 (CWE-327, CWE-328 and CWE-916). Authentication can
  still read existing SCRAM-SHA-1 credentials, allowing operators to migrate
  legacy accounts by changing their passwords. Integration coverage verifies
  SHA-256 creation and updates and both SHA-1 rejection paths by @xet7. Thanks
  to GitHub CodeQL and xet7.

## [v1.68.0](https://github.com/wekan/FerretDB/releases/tag/v1.68.0) (2026-09-05)

### New Features 🎉

- **The FerretDB binary can verify an existing SQLite database without starting
  a network service.** `ferretdb check-sqlite <path>` opens the file read-only
  and immutable, runs `PRAGMA quick_check(1)`, prints `ok` only for a healthy
  database and returns a failing exit status for corruption, a missing file or
  a failed check. WeKan startup recovery can therefore use the exact SQLite
  implementation bundled with FerretDB on every supported CPU instead of
  depending on a separately installed CLI. The implementation and its tests are
  excluded from `ferretdb_no_sqlite` builds, which retain no SQLite driver
  dependency by @xet7. Thanks to xet7.

## [v1.67.0](https://github.com/wekan/FerretDB/releases/tag/v1.67.0) (2026-09-02)

### Fixed 🐛

- **The mandatory SCRAM-SHA-1 digest keeps its narrowly scoped CodeQL
  exception.** Alert 43 reappeared when the query-specific annotations were
  removed, confirming that they must remain on the exact MD5 operation reported
  by CodeQL. MongoDB's legacy protocol requires that password-preparation step
  before PBKDF2-SHA-1, so replacing it would break compatible credentials rather
  than strengthen them. Source coverage now prevents another removal or drift,
  MongoDB-generated vectors continue to test interoperability, and new
  deployments should use SCRAM-SHA-256 by @xet7.
  Thanks to GitHub CodeQL and xet7.

- **FerretDB v1 now supports the maintained wire library and Go 1.27.** The
  wire 0.1.7 migration replaces removed document iteration, message-section
  decoding and indented logging APIs while retaining MongoDB document
  sequences and IEEE-754 NaN values. The test-event decoder accepts Go 1.27's
  `OutputType` and `FailedBuild` fields without relaxing its rejection of
  unknown JSON fields, and an integer diagnostic uses its correct format verb.
  The complete unit, vet and SQLite/TLS integration pipeline passes with the
  new toolchain by @xet7. Thanks to xet7.

### Other Changes 🤖

- **The MongoDB v2 driver and tools gRPC library receive follow-up updates.**
  [PR #22](https://github.com/wekan/FerretDB/pull/22) updates gRPC in the tools
  module from 1.83.0 to 1.83.1, and
  [PR #23](https://github.com/wekan/FerretDB/pull/23) updates the indirect
  MongoDB v2 driver in the runtime module from 2.2.2 to 2.4.2. Module checksums
  verify and the complete unit, vet and SQLite/TLS integration pipeline passes
  by @xet7. Thanks to dependabot and xet7.

- **Runtime, integration, tooling and database-image dependencies are
  current.** [PR #18](https://github.com/wekan/FerretDB/pull/18),
  [PR #19](https://github.com/wekan/FerretDB/pull/19),
  [PR #20](https://github.com/wekan/FerretDB/pull/20) and
  [PR #21](https://github.com/wekan/FerretDB/pull/21) update OpenTelemetry,
  the SAP HANA driver, the wire library, test and development tools, Citus and
  MongoDB with their resolved indirect dependencies. Root, integration,
  release and container builds now consistently use Go 1.27.0. All module
  checksums verify, the tools tests pass with the race detector, and a binary
  containing the SQLite, PostgreSQL, MySQL and HANA handlers builds
  successfully by @xet7. Thanks to dependabot and xet7.

## [v1.66.0](https://github.com/wekan/FerretDB/releases/tag/v1.66.0) (2026-09-01)

### Fixed 🐛

- **Logical OR filters no longer lose matches when a dotted path crosses an
  array of documents.** SQLite's direct dotted JSON accessor follows nested
  documents but not MongoDB's implicit traversal through arrays, so pushing
  such an OR into SQL could discard a matching row before the authoritative Go
  filter saw it. OR filters containing dotted paths now remain in Go. Positive
  collection coverage reproduces a nested session-token lookup, while a
  negative query-builder test prevents the unsafe pushdown and the existing
  scalar OR test retains the optimized path by @xet7. Thanks to jeremy-arsia and
  xet7.

## [v1.65.0](https://github.com/wekan/FerretDB/releases/tag/v1.65.0) (2026-09-01)

### Fixed 🐛

- **Sorted queries with an effectively unlimited result limit no longer reserve
  memory for every possible result before reading the first document.** The
  bounded top-k heap now starts with a small capacity and grows only for rows
  that actually exist, preventing ordinary client queries from attempting a
  multi-gigabyte allocation and taking down the database. Positive coverage
  verifies correct ordering with the wire protocol's maximum default limit,
  while the existing finite-limit test retains bounded top-k behavior by
  @xet7. Thanks to jeremy-arsia, Heart1010 and xet7.

## [v1.64.0](https://github.com/wekan/FerretDB/releases/tag/v1.64.0) (2026-08-30)

### Fixed 🐛

- **`$pull` now treats a document operand as a condition on each array
  document.** It previously required exact document equality, so a condition
  such as `{_id: id}` could not remove an element that also contained a value.
  This left a client's deselected custom field attached and made it immediately
  reappear. Positive and negative unit tests cover matching one field in a
  wider document, while database compatibility tests compare matching and
  non-matching conditions with MongoDB by @xet7. Thanks to Heart1010 and xet7.

## [v1.63.0](https://github.com/wekan/FerretDB/releases/tag/v1.63.0) (2026-08-29)

### Fixed 🐛

- **A notified tailable cursor now returns its populated batch immediately.**
  `awaitData` previously filled the response after an OpLog write, looped, and
  waited for another notification before checking that batch. A lone insert
  could therefore remain invisible until a second write or the `getMore`
  timeout, leaving reactive clients one mutation behind. The filled-batch check
  now follows batch construction and precedes the next wait. Positive ordering
  coverage and a negative guard against the stale pre-query check pin the fix
  by @xet7. A restored large-dataset run confirms that board creation, reactive
  list updates and opening the new board now complete reliably; a small query
  delay remains but no longer blocks the workflow. Thanks to xet7.

- **Top-level `$exists` filters now run inside SQLite.** Missing fields map to
  SQL `NULL`, while an explicitly stored BSON null remains JSON `null`, so both
  `$exists: false` and `$exists: true` can be pushed down exactly while the
  Mongo-compatible filter remains authoritative. A startup existence probe on
  the restored 299,539-card collection previously decoded every full document
  for 20.6 seconds merely to return no match; its equivalent pushed-down scan
  completes in 20 milliseconds without building another index. Positive tests
  distinguish missing, explicit null and present false values; negative tests
  keep non-boolean `$exists` operands out of SQL by @xet7. Thanks to xet7.

- **Numeric corruption checks now create a private scalar access path when the
  checked field is already part of a declared index.** SQLite cannot seek a
  non-leading compound key, so a field-only `$type: "number"` plus negated
  finite-range check previously parsed every complete document. On the restored
  299,539-card collection, the representative `sort` check falls from 1.31
  seconds to 17 milliseconds after a 1.26-second one-time index build. The
  Mongo-visible index definition and query remain unchanged. Positive tests pin
  eligible non-leading fields; negative tests refuse undeclared and hidden
  fields, bounding private index creation to client-approved schema by @xet7.
  Thanks to xet7.

- **SQLite indexes now cover BSON-aware filtered `distinct` scans.** Their
  original value expressions remain the first physical keys, preserving normal
  equality/range lookup behavior and Mongo-visible definitions, while each
  top-level field's SJSON schema is appended as an internal key. The planner
  selects the narrowest index containing the distinct key and every decoded
  filter field, so SQLite can deduplicate values, BSON types and filter inputs
  without visiting every document row.
  Existing eligible indexes are rebuilt transactionally once at startup and a
  persisted format marker prevents repeat work; unique and dotted indexes
  remain unchanged. When `FERRETDB_INDEX_MIGRATION_STATUS_FILE` is set, startup
  also publishes the current database, collection and index plus completed and
  total step counts through an atomically replaced, owner-only JSON file. This
  lets a supervisor report real progress without parsing logs or exposing
  document values. On the restored 299,539-card `distinct(listId)`
  workload, SQLite reports a covering scan and forced result construction falls
  from 2.96 seconds to 45 milliseconds (about 98.5%). The compound format also
  makes the filtered `distinct(swimlaneId, archived)` SQL a covering scan that
  completes in 176 milliseconds; its live non-covering stage previously took
  about 12.2 seconds. Positive tests cover new and migrated single/compound
  indexes, covering query plans and smallest complete index selection; negative
  coverage retains the former SQL for unique and dotted indexes, and verifies
  progress fields and file permissions by @xet7.
  Thanks to xet7.

- **Large SQLite result sets now resolve their column layout once per query.**
  The iterator previously called `database/sql.Rows.Columns`, compared newly
  returned name slices and rebuilt a variadic scan destination for every row.
  A 299,539-card scan therefore repeated invariant result metadata work nearly
  300,000 times, and distinct scans repeated it for every returned key. The
  iterator now caches one of its three supported layouts on the first row and
  dispatches directly to the matching scan. Existing capped-record,
  document-only, distinct and full handler suites cover every layout and error
  propagation by @xet7. Thanks to xet7.

- **Building wide decoded documents no longer searches all fields already
  appended.** `Document.Set` now uses its existing key-count map to distinguish
  new fields from replacements, retaining replacement, frozen-document and
  duplicate-key behavior while making schema-ordered construction linear. The
  restored 299,539-card collection averages 31.3 fields per document. A
  representative 40-field SJSON benchmark improves median decode time by about
  8% without changing its 100 allocations or roughly 10.5 KB allocation size.
  Existing document mutation tests cover insertion, replacement, frozen and
  duplicate cases; the full type, handler and SQLite suites pass by @xet7.
  Thanks to xet7.

- **Nested SJSON documents and arrays no longer allocate streaming JSON
  decoders.** Complete-value unmarshalling preserves strict trailing-input and
  historical truncated-input errors while avoiding a reader, decoder and read
  buffer for every composite value recursively decoded from a result. The
  representative nested-card benchmark drops from 561 to 431 allocations and
  from about 44 KB to 31 KB per document, with median decode time improving
  from about 179 to 141 microseconds. Existing malformed-input tests and the
  SJSON, SQLite and command-handler suites cover compatibility by @xet7. Thanks
  to xet7.

- **Top-level SQLite `distinct` now constructs SJSON only after raw values are
  deduplicated.** The inner indexed scan collapses schema/value pairs, preserving
  BSON type distinctions and filter-field combinations, and the outer query
  wraps only those unique rows as minimal documents. SQLite's JSON subtype is
  explicitly restored across the subquery boundary so strings, objects and
  arrays are embedded rather than quoted. On the restored 299,539-card
  `distinct(listId)` workload, forced result construction drops from 3.60 to
  2.94 seconds while returning the same 41,875 values. SQL-shape and end-to-end
  tests cover the inner index/filter placement, JSON subtype, filtering,
  missing keys and duplicate collapsing by @xet7. Thanks to xet7.

- **Large `distinct` results no longer perform quadratic BSON
  deduplication.** The handler previously called linear `Array.Contains` for
  every value even after SQLite had already collapsed most duplicates, making
  45,640 unique IDs consume about 15–17 seconds of CPU. Values are now gathered,
  sorted once as already required by the command, and compacted by comparing
  adjacent BSON values; the field path is also parsed once per command instead
  of once per document. The representative 45,640-value compaction benchmark
  completes in about 5–18 milliseconds. Regression tests cover stable ordering,
  cross-width numeric equality and duplicate strings, nulls, documents and
  nested arrays by @xet7. Thanks to xet7.

- **Numeric `$type` checks combined with a negated range no longer decode whole
  SQLite collections.** The unchanged corruption-check selector
  `{sort: {$type: "number"}, $nor: [{sort: {$gte: low, $lte: high}}]}` now
  pushes its safe negated-range superset into SQLite. Finite numeric scalars and
  missing fields are pruned there, while string-encoded NaN and ambiguous
  strings, objects and arrays remain for the authoritative MongoDB-compatible
  Go filter. Across five restored ordered collections containing about 747,000
  documents, the check returns zero candidates in 1.9 seconds instead of
  spending about 30 seconds decoding every document. Positive tests retain NaN
  and array candidates and prune finite values; negative tests keep unsupported
  `$nor` shapes in Go by @xet7. Thanks to xet7.

- **Repeated full-document SJSON decoding reuses schemas and lighter scalar
  parsing.** A bounded, concurrency-safe SHA-256 LRU cache retains up to 4,096
  hot immutable schemas no larger than 32 KiB, preventing unbounded memory
  growth without periodically discarding every common shape. On a restored
  299,539-document collection containing 16,377 schema variants, the larger
  LRU reduced a full decode from 35.1 seconds to 17.2–19.0 seconds. Common
  strings, booleans, integers, dates, timestamps and doubles now use strict
  scalar parsing instead of allocating a streaming decoder for every value.
  Full documents use the direct JSON decoder and preallocate their ordered
  field storage. A representative nested-card benchmark drops allocations from
  1,021 to 561 and memory from about 90 KB to 44 KB per document while improving
  median throughput by about 29%; tests retain malformed-input rejection,
  schema validation and NaN behavior by @xet7. Thanks to xet7.

- **SQLite updates and deletes by `_id` now use the collection's unique
  expression index.** Their JSON path was semantically equivalent but
  syntactically different from the expression used to create the index, so
  SQLite performed a full collection scan for every write. The shared
  expression now matches byte-for-byte; a regression test pins it to the query
  builder's indexed form by @xet7. Thanks to xet7.

- **Inclusion projections no longer decode fields the query cannot observe.**
  SQLite still parses and filters the unchanged stored SJSON document, but its
  iterator now recursively decodes only projected top-level fields plus fields
  required by filters and sorts. For a top-level `distinct` key, SQLite now
  constructs minimal SJSON from only that key and its filter fields and applies
  `DISTINCT` before rows cross into Go. Duplicate values, unrelated large
  payloads and documents missing the key therefore never reach recursive
  decoding. When a declared index starts with the distinct key, SQLite is forced
  to stream that access path rather than sort an unindexed table scan; nested
  keys retain the bounded decoder fallback. Small projections
  such as `_id` likewise avoid full recursive collection scans. The decoder always
  retains `_id`, including when its inclusion is implicit or it is removed only
  by the final projection stage, preventing partial documents from terminating
  a client connection. Exclusion projections retain full decoding. Unit tests
  cover SQL distinct collapsing, filtering and missing-key behavior, distinct
  nested paths, both `_id` forms, nested query-field collection, missing fields,
  stored field order and skipped nested values by @xet7. Thanks to xet7.

- **DEBUGSPEED query shapes identify their originating command.** Slow SQLite
  diagnostics now distinguish `find`, `distinct`, `count` and `aggregate`
  without logging arguments or values, so two selectors with the same field
  names no longer lead performance work into the wrong handler. Existing
  privacy and small-query thresholds remain unchanged by @xet7. Thanks to xet7.

- **Tailable OpLog cursors wake on writes instead of polling SQLite.** The
  OpLog decorator now broadcasts each successful append to every `awaitData`
  waiter. Cursors retain that notification generation and wait before their
  next query, eliminating the remaining once-per-second idle scan without
  missing a write racing with a query. Startup also repairs the missing public
  timestamp index on OpLogs created by older versions. Updates are emitted as
  standard replacement entries rather than an invalid whole-document `$set`
  containing immutable `_id`, so clients can apply them directly without
  repeated fetches. Unit tests cover broadcast fan-out, renewal, new OpLog
  indexes and old OpLog index repair by @xet7. Thanks to xet7.

- **Positional projection follows predicates on fields inside array elements.**
  A projection such as `services.resume.loginTokens.$` now identifies its array
  element from a filter on `services.resume.loginTokens.hashedToken`, matching
  MongoDB instead of returning error 51246. Positive and no-match unit cases
  cover the nested predicate path by @xet7. Thanks to xet7.

- **Indexed equality and empty-set queries no longer decode whole SQLite
  collections.** Boolean predicates are now pushed into SQLite, an empty `$in`
  becomes an exact false SQL condition, and compatible single-field expression
  indexes are selected even when MongoDB array semantics require an additional
  fallback arm. Top-level `$and` wrappers now push their usable conjuncts down
  and select the same compound index as an equivalent flat selector. This keeps
  unmodified client queries such as active-record, board-membership and empty-ID
  lookups on their declared indexes. Unit tests cover each pushdown and
  index-selection path by @xet7. Thanks to xet7.

- **MongoDB 3.x index metadata restores no longer stop at the legacy `ns`
  option.** Modern `mongorestore` can forward that deprecated namespace field
  in `createIndexes`; FerretDB now ignores it as metadata instead of rejecting
  the remaining indexes after all documents have restored. An integration test
  creates and lists such an index, while a negative case proves unrelated
  unknown options still return `BadValue` by @xet7. Thanks to xet7.

### New Features 🎉

- **BSON restores preserve NaN double values.** FerretDB now accepts the
  MongoDB-valid IEEE-754 `NaN` value on the wire and stores it through a
  reversible JSON-safe SJSON representation.
  Previously `NaN` terminated only the client connection, causing a bulk restore
  to stop at the first affected batch even though the server stayed alive.
  Codec tests cover its round trip plus an invalid spelling, and integration
  tests cover insert/read round trips, updates and find-and-modify by @xet7.
  Thanks to xet7.

- **DEBUGSPEED captures connection failures without recording wire payloads.**
  Opt-in diagnostic runs now default to `info`, so their log contains listener
  lifecycle, connection warnings and errors, plus the existing bounded SQLite
  query-shape records. Debug-level request messages remain disabled because
  they can contain user data. A unit test pins the opt-in level by @xet7.
  Thanks to xet7.

- **Opt-in SQLite query-shape diagnostics identify expensive pushdown work.**
  With `DEBUGSPEED=true`, completed SQLite cursors whose SQL execution, SJSON
  decoding or candidate-row count crosses a bounded threshold log the database,
  collection, filter/sort field names, selected index, limit, candidate count
  and separate query/decode timings. Filter values and documents are never
  logged, while small indexed lookups remain silent so profiling does not become
  the workload. Positive and negative unit cases pin all three thresholds and
  the disabled path by @xet7. Thanks to xet7.

### Other Changes 🤖

- **The debug-command validation integration test follows the current typed
  parameter error.** It now pins both the rejected parameter and its expected
  string type instead of looking for the obsolete generic phrase `wrong type`,
  keeping the sequential all-tests workflow green without weakening the
  validation check by @xet7. Thanks to xet7.

## [v1.62.0](https://github.com/wekan/FerretDB/releases/tag/v1.62.0) (2026-08-25)

### Other Changes 🤖

- **The legacy SCRAM-SHA-1 CodeQL exception is anchored in both supported
  forms.** MongoDB mandates this MD5 password-preparation operation for
  protocol compatibility. The modern `codeql` annotation remains immediately
  above it, while the legacy `lgtm` annotation now shares the reported line as
  that syntax requires. A source regression prevents either annotation from
  drifting away from alert 43 by @xet7. Thanks to GitHub CodeQL and xet7.

## [v1.61.0](https://github.com/wekan/FerretDB/releases/tag/v1.61.0) (2026-08-25)

### Fixed 🐛

- **Aggregation result indexes are parsed directly at their BSON width.** The
  small-result path now uses a 32-bit `strconv` parse before constructing a
  BSON int32, rather than narrowing an architecture-dependent native integer;
  oversized synthetic indexes retain the existing int64 fallback. Native
  boundary tests, vet and 32-bit cross-compilation cover CodeQL alert 44 by
  @xet7. Thanks to GitHub CodeQL and xet7.

### Other Changes 🤖

- **Both supported CodeQL suppression forms mark the mandatory legacy digest.**
  MongoDB's SCRAM-SHA-1 protocol requires MD5 password preparation before its
  PBKDF2-SHA-1 derivation, so changing the digest would reject compatible
  credentials rather than improve their security. The source now carries both
  current `codeql` and legacy `lgtm` query-specific annotations immediately at
  the one digest operation reported as alert 43. MongoDB-generated test vectors
  still pass by @xet7. Thanks to GitHub CodeQL and xet7.

## [v1.60.0](https://github.com/wekan/FerretDB/releases/tag/v1.60.0) (2026-08-25)

### Fixed 🐛

- **Aggregation indexes and range values no longer narrow without a local
  bounds check.** Numeric `$convert` type codes are compared at their original
  int64 width, `$range` checks every result at the conversion boundary, and
  array and code-point indexes return int64 when a native index exceeds BSON's
  int32 range. Boundary regressions and 32-bit cross-compilation cover CodeQL
  alerts 11 and 38 through 42 by @xet7. Thanks to GitHub CodeQL and xet7.

### Other Changes 🤖

- **The protocol-required SCRAM-SHA-1 exception is attached to its only digest
  operation.** MongoDB's legacy mechanism still mandates MD5 password
  preparation, but the implementation now uses one direct digest instead of a
  streaming hash whose reported sink was separate from the documented CodeQL
  exception. SCRAM tests continue to cover the compatible result for alert 6
  by @xet7. Thanks to GitHub CodeQL and xet7.

## [v1.59.0](https://github.com/wekan/FerretDB/releases/tag/v1.59.0) (2026-08-25)

### Fixed 🐛

- **Readiness probes never write MongoDB passwords to logs.** Connection URIs
  are now redacted before both the initial debug message and the successful
  result, with invalid URIs replaced by a fixed diagnostic. Regression coverage
  proves that the password cannot appear in either representation, addressing
  CodeQL alerts 1 and 2 by @xet7. Thanks to GitHub CodeQL and xet7.

- **Aggregation operands remain fixed-width until bounds are validated.** Array
  element, slice, range and index operators now normalize attacker-controlled
  BSON integers before converting them to native indexes. Substring and date
  conversions use checked decimal parsing, and fractional `$convert` type codes
  are rejected instead of truncated. Extreme-value tests and 32-bit
  cross-compilation cover CodeQL alerts 7 through 11 and 31 through 37 by
  @xet7. Thanks to GitHub CodeQL and xet7.

- **GitHub tooling matches the complete hostname literally.** TODO, changelog
  and issue-client URL expressions now spell the dot in `github.com` as an
  explicit literal character, closing CodeQL alerts 3 through 5 without
  widening the accepted repository or issue syntax. The tools module also uses
  one `go-github` major version throughout, allowing its regression suites to
  compile and run again by @xet7. Thanks to GitHub CodeQL and xet7.

### Other Changes 🤖

- **The legacy SCRAM-SHA-1 compatibility derivation documents its required
  cryptographic exception.** MongoDB mandates an MD5 password-preparation step
  before salted PBKDF2-SHA-1 for this mechanism, so replacing it would invalidate
  existing credentials. CodeQL alert 6 is narrowly suppressed at that mandated
  operation, while the stronger supported SCRAM-SHA-256 mechanism remains the
  recommendation for new deployments by @xet7. Thanks to GitHub CodeQL and
  xet7.

## [v1.58.0](https://github.com/wekan/FerretDB/releases/tag/v1.58.0) (2026-08-25)

### Fixed 🐛

- **Numeric query arguments no longer wrap during native-integer conversions.**
  CodeQL alerts 12 through 30 identified unsafe conversions shared by date-part
  construction, array filtering, substring and string-index expressions, and
  BSON timestamp formatting. Query bounds now remain fixed-width until they are
  safely clamped, date parts reject values outside the native range, filter
  limits stay 64-bit, and timestamp components are formatted as their unsigned
  BSON values. Extreme-value, fractional-value and 32-bit regression tests cover
  the affected paths by @xet7. Thanks to GitHub CodeQL and xet7.

## [v1.57.0](https://github.com/wekan/FerretDB/releases/tag/v1.57.0) (2026-08-25)

### Fixed 🐛

- **SQLite honors the application's compound indexes for multi-field filters.**
  Mongo-compatible scalar equality also admits array candidates, and those OR
  arms could make SQLite choose an unrelated single-field index instead of the
  declared compound prefix. The SQLite backend now selects the longest matching
  declared prefix (preferring the narrowest index on a tie), while the existing
  in-Go filter remains authoritative for exact MongoDB semantics. Linked-card
  and parent-card discovery consequently use their respective
  `boardId`/`archived`/`type` and `boardId`/`archived`/`parentId` indexes by
  @xet7. Thanks to xet7.

- **Sorted limited queries retain only the requested result window.** A `find`
  with `sort`, `skip` and `limit` previously decoded and retained every matching
  document before sorting, even when the caller requested a small page. It now
  uses an exact BSON-order top-N heap capped at `skip + limit`, then applies the
  existing skip, limit and projection stages. Unlimited sorts retain their
  previous behavior, and mixed BSON types keep FerretDB's MongoDB-compatible
  comparator by @xet7. Thanks to xet7.

## [v1.56.0](https://github.com/wekan/FerretDB/releases/tag/v1.56.0) (2026-08-23)

### Fixed 🐛

- **SQLite unit expectations follow the embedded 3.53.3 engine.**
  The `modernc.org/sqlite` 1.57.0 update in
  [PR #3](https://github.com/wekan/FerretDB/pull/3) moved the embedded SQLite
  engine from 3.53.2 to 3.53.3, but backend-state, pool-version and source-ID
  assertions still expected the old engine. All four expectations now describe
  the binary actually built, and the complete `build.sh unit` stage passes by
  @xet7. Thanks to xet7.

- **FerretDB v1 builds against its compatible wire protocol library again.**
  The dependency batch in
  [PR #3](https://github.com/wekan/FerretDB/pull/3) updated
  `github.com/FerretDB/wire` from 0.0.8 to 0.1.7, but the newer library removed
  `Document.GetByIndex`, `OpMsg.RawSection0`, section metadata and
  `wire.CheckNaNs` that the v1 BSON and handler code still uses. Root and
  integration modules now retain wire 0.0.8 while keeping the compatible
  dependency updates. Module graphs are tidy, handler tests pass and the
  FerretDB binary builds by @xet7. Thanks to xet7.

- **The tools module no longer resolves a PKCS#12 decoder with an authentication
  bypass.** `software.sslmate.com/src/go-pkcs12` is updated from 0.7.1 to 0.7.2,
  fixing
  [GHSA-mpwr-8vm7-h73f](https://github.com/advisories/GHSA-mpwr-8vm7-h73f)
  ([GO-2026-5052](https://pkg.go.dev/vuln/GO-2026-5052)). Versions from 0.6.0
  through 0.7.1 could accept a PKCS#12 file encoded with the wrong password when
  a PBMAC1 key was excessively short. The dependency is pulled in through
  nfpm and go-msix. Module checksums verify, the dependency graph resolves only
  0.7.2, and the patched package tests pass by @xet7. Thanks to Pavol Žáčik,
  Alex Gaynor and xet7.

### Other Changes 🤖

- **Dependency installation records the complete checksum closure.**
  Running the dependency installer and full test suite populated previously
  missing transitive checksums in the root, integration and tools modules.
  Committing those verified sums keeps a fresh dependency download reproducible
  and prevents a successful test run from leaving all three modules dirty. All
  FerretDB unit, vet and SQLite integration stages pass by @xet7. Thanks to
  xet7.

- **GitHub Actions move to their current major releases.**
  [PR #1](https://github.com/wekan/FerretDB/pull/1) updates checkout, Go setup,
  Buildx setup, Pages configuration, Pages artifact upload and Pages deployment
  across the release, Docker, documentation and no-LFS workflows by @xet7.
  Thanks to xet7.

- **The FerretDB build containers use current Go and PostgreSQL images.**
  [PR #2](https://github.com/wekan/FerretDB/pull/2) moves the all-in-one,
  development and production Dockerfiles from Go 1.24.3 to 1.27.0, and the
  all-in-one runtime from PostgreSQL 16.9 to 18.6 by @xet7. Thanks to xet7.

- **The main FerretDB Go module receives ten compatible dependency updates.**
  [PR #3](https://github.com/wekan/FerretDB/pull/3) updates the SAP HANA
  driver, Kong, Prometheus, Testify, OpenTelemetry and SQLite modules, with their resolved indirect dependencies by @xet7. Thanks to xet7.

- **The tools module receives thirteen direct dependency updates.**
  [PR #4](https://github.com/wekan/FerretDB/pull/4) updates the GitHub helper,
  Task, nfpm, dependency graph, OpenAPI generator, consistency checks, internal
  Go helpers, GitHub Actions helper, Testify, pkgsite, Go tools, vulnerability
  tooling and gofumpt, with their resolved module graph by @xet7. Thanks to
  xet7.

- **The integration module receives five direct dependency updates.**
  [PR #5](https://github.com/wekan/FerretDB/pull/5) updates Prometheus, Testify,
  MongoDB OpenTelemetry instrumentation and the OpenTelemetry API and SDK, with
  their resolved indirect dependencies by @xet7. Thanks to xet7.

- **The build dependency images receive eleven updates.**
  [PR #6](https://github.com/wekan/FerretDB/pull/6) updates Citus, Prettier,
  textlint, Wrangler, Jaeger, the legacy Mongo shell, markdownlint, MongoDB,
  MySQL, PostgreSQL and Trivy images by @xet7. Thanks to xet7.

- **The tools module updates jsonparser from 1.1.2 to 1.6.1.**
  [PR #7](https://github.com/wekan/FerretDB/pull/7) refreshes the indirect JSON
  parser used by the tools dependency graph by @xet7. Thanks to xet7.

- **The tools module updates CIRCL from 1.6.3 to 1.6.5.**
  [PR #8](https://github.com/wekan/FerretDB/pull/8) refreshes the indirect
  Cloudflare cryptographic library used by the tools dependency graph by
  @xet7. Thanks to xet7.

- **The tools module updates go-billy from 5.9.0 to 5.9.1.**
  [PR #9](https://github.com/wekan/FerretDB/pull/9) refreshes the filesystem
  abstraction used by go-git in the tools dependency graph by @xet7. Thanks to
  xet7.

- **The tools module updates go-git from 5.19.1 to 5.19.2.**
  [PR #10](https://github.com/wekan/FerretDB/pull/10) refreshes the Git client
  used by release and maintenance tooling by @xet7. Thanks to xet7.

- **The lint tools update mapstructure from 2.2.1 to 2.4.0.**
  [PR #11](https://github.com/wekan/FerretDB/pull/11) refreshes the indirect
  configuration decoder used by golangci-lint by @xet7. Thanks to xet7.

- **The main module updates the MongoDB Go driver from 2.2.2 to 2.4.2.**
  [PR #12](https://github.com/wekan/FerretDB/pull/12) refreshes the driver used
  by FerretDB and its resolved indirect dependencies by @xet7. Thanks to xet7.

- **The tools module updates kin-openapi from 0.142.0 to 0.144.0.**
  [PR #13](https://github.com/wekan/FerretDB/pull/13) refreshes the OpenAPI
  implementation used by the tools dependency graph by @xet7. Thanks to xet7.

- **Non-interactive build.sh calls without a command fail instead of looping.**
  [PR #14](https://github.com/wekan/FerretDB/pull/14) detects whether standard
  input is a terminal before opening the menu. CodeQL autobuild and other
  unattended callers now receive an explanatory exit status 2 instead of an
  endless read loop by @xet7. Thanks to xet7.

## [v1.55.0](https://github.com/wekan/FerretDB/releases/tag/v1.55.0) (2026-08-23)

### Other Changes 🤖

- **The local test runner generates version metadata before unit packages load.**
  Unit tests imported `build/version` while `version.txt` still described an older
  checkout, so package initialization panicked before the tests could run even
  though vet and SQLite integration passed. `act_unit` now runs the same version
  generator used by local and release builds first. Standalone test logs also go
  to the parent WeKan checkout under `.tools/log`, matching runs driven by WeKan,
  instead of the removed sibling or repository `log` paths by . Thanks to
  xet7.

## [v1.54.0](https://github.com/wekan/FerretDB/releases/tag/v1.54.0) (2026-08-17)

### Fixed 🐛

- **SQLite pushes document-form `$elemMatch` selectors into `json_each`.** Safe
  equality and `$in` predicates are now evaluated inside one correlated
  `EXISTS`, preserving the rule that every condition must match the same array
  element. This lets membership selectors narrow rows in SQLite before the Go
  filter rechecks them, while unsupported, dotted or unsafe inner conditions
  remain entirely in Go. Unit tests cover equality, `$in`, booleans and refused
  operators; an end-to-end backend test proves values split across two elements
  do not match by @xet7. Thanks to xet7.

## [v1.53.0](https://github.com/wekan/FerretDB/releases/tag/v1.53.0) (2026-08-15)

### New Features 🎉

- **`$slice` and `$elemMatch` work in a projection, the same way on every
  backend.** A database-conformance run that asks each backend the same 100
  questions had two it could not answer anywhere: `find({}, {tags: {$slice: 1}})`
  and `find({}, {items: {$elemMatch: {k: "a"}}})` both came back with
  *projection expression ... is not supported*. It was the same answer from
  SQLite, PostgreSQL, MySQL and MariaDB because it was never a backend
  question - the find handler rejected EVERY document-valued projection before
  a backend was reached. They are implemented once, above the backends, so all
  four gained them together. `$slice` takes `n` for the first n elements, `-n`
  for the last n, or `[skip, n]` where a negative skip counts from the end; a
  field that is not an array comes back as it is. `$elemMatch` returns the FIRST
  element matching its condition and leaves the field out entirely when nothing
  matches. The distinction that decides whether the rest of a document survives
  is that `$slice` is neither an inclusion nor an exclusion - `{tags: {$slice: 1}}`
  alone returns the WHOLE document with that one array limited, while
  `$elemMatch` names a field to keep and cannot be mixed with an exclusion. An
  operator that is still not implemented, `$meta` among them, keeps failing
  exactly as it did rather than being quietly ignored, and the aggregation
  `$project` stage is untouched: it has its own projection with its own
  operators by @xet7. Thanks to xet7.

- **`$meta` answers `recordId` and `textScore`, and says why it cannot answer the
  rest.** With `$slice` and `$elemMatch` implemented, `$meta` was the last
  projection operator MongoDB has, and the last one that failed as *not
  supported*. `recordId` returns the storage-level identity every backend already
  carries on a document it returns. `textScore` is counted from this fork's own
  `$text` matching - how many times each positive term occurs as a whole word and
  each phrase as a substring - so a document matching a term more often scores
  above one matching it less, which is the property clients sort by; the VALUES
  will not equal MongoDB's, which scores against a real text index with stemming,
  field weights and length normalisation that nothing here has. Asking for a text
  score when the query carries no `$text` is refused the way MongoDB refuses it,
  rather than answered with a zero. `indexKey` and `sortKey` are not available to
  a projection, and `searchScore`, `searchHighlights` and `vectorSearchScore`
  belong to Atlas Search - each says which it is and why, so a keyword that is a
  gap is told apart from a keyword that is a typo. Like `$slice`, `$meta` is
  neither an inclusion nor an exclusion: it adds a field and leaves every other
  one alone by @xet7. Thanks to xet7.

- **The roadmap and the reference say what is supported now.**
  `docs/reference/supported-commands.md` had all three projection operators as
  ❌ against upstream issue links; they are ✅ / ⚠️ with a table of the `$meta`
  keywords beside them, and the `find` `projection` argument no longer says
  "basic projections with fields". `ROADMAP.md` gains a **Projection operators**
  block in the fork-work section and eight rows in the compatibility matrix, and
  its conformance paragraph no longer says two of the hundred cases go
  unanswered everywhere - it says why they did, which is that the refusal was
  never in a backend by @xet7. Thanks to xet7.

## [v1.52.0](https://github.com/wekan/FerretDB/releases/tag/v1.52.0) (2026-08-14)

### Other Changes 🤖

- **The integration module's own requirements follow the toolchain that was
  raised in v1.51.0.** That release moved the Go toolchain to 1.25.12 and
  `google.golang.org/grpc` to 1.82.1 in the module that ships, and raised the
  `go` line in `integration/go.mod` with it - but that module's own requirements
  were left where they were, so the test module still resolved `grpc` 1.82.0
  ([GHSA-hrxh-6v49-42gf](https://github.com/advisories/GHSA-hrxh-6v49-42gf)) and
  `golang.org/x/crypto` 0.53.0: the versions that release says it moved off,
  fetched again by every build of the tests. They are 1.82.1 and 0.55.0 now,
  with `x/net`, `x/sync`, `x/sys` and `x/text` following, and both `go.sum`
  files carry what that resolves to - so a clean checkout builds what this tree
  builds instead of resolving it again and leaving the lock files modified in
  every working copy. Nothing that ships changes: this module is the integration
  tests. `go mod verify` passes in both modules, `go build ./...` is clean in the
  integration one, and the SQLite integration suite passes by @xet7. Thanks to
  xet7.

## [v1.51.0](https://github.com/wekan/FerretDB/releases/tag/v1.51.0) (2026-08-14)

### Other Changes 🤖

- **The Go toolchain and gRPC are raised past their advisories.** A container
  scan of the published image reads what a Go binary was built with, and
  `ghcr.io/wekan/ferretdb:latest` reported three fixable findings: the Go
  1.25.11 standard library ([CVE-2026-39822](https://pkg.go.dev/vuln/GO-2026-5876),
  [CVE-2026-42505](https://pkg.go.dev/vuln/GO-2026-5877)), both fixed in 1.25.12,
  and `google.golang.org/grpc` 1.82.0
  ([GHSA-hrxh-6v49-42gf](https://github.com/advisories/GHSA-hrxh-6v49-42gf)),
  fixed in 1.82.1. The toolchain is pinned in six places that have to agree -
  `go.mod`, `integration/go.mod`, the `Dockerfile`, `build.sh` and `GO_VERSION`
  in both release workflows - and all six move together, or the image and a
  local build stop being the same build. `golang.org/x/crypto` goes
  to 0.55.0 with them; its fourth finding,
  [GO-2026-5932](https://pkg.go.dev/vuln/GO-2026-5932), has no fixed version and
  needs none here - it is `x/crypto/openpgp` being unmaintained, and nothing in
  this tree imports it (`pbkdf2` and the `x509roots/fallback` registration are
  what it uses). Builds and vets clean, and the unit suites pass - all but
  `internal/backends/postgresql/metadata`, which wants a PostgreSQL on
  127.0.0.1:5432 and was not run rather than being run and failing by @xet7.
  Thanks to xet7.

- **A collection name that is not a string stays an error, and a BSON symbol
  still does not decode.** MongoDB's
  [CVE-2026-18690](https://hellorecon.com/blog/cve-2026-18690-mongodb-symbol-type-authz-bypass)
  is an authorization bypass built out of one line: `parseNsFromCommand` returned
  the DATABASE namespace when the first element of a command was not a `String`,
  so a name sent as a BSON **symbol** (tag `0x0E`, a string in everything but its
  tag) was authorized against the database while execution read the symbol
  anyway and opened the real collection. FerretDB is not affected, for three
  independent reasons - the wire decoder refuses tag `0x0E` outright
  (`unsupported tag Symbol`), `GetRequiredParam[string]` returns an error rather
  than falling back to a narrower namespace, and there is no per-namespace
  authorization phase here to disagree with execution. The first two are code,
  and code changes, so a test now pins them by @xet7. Thanks to xet7.

## [v1.50.0](https://github.com/wekan/FerretDB/releases/tag/v1.50.0) (2026-08-12)

### Fixed 🐛

- **A leftover OpLog is no longer written to when no replica set is configured.**
  Whether a mutation gets copied into capped `local.oplog.rs`, and whether that
  collection may be created, were decided by two different questions, and after a
  reconfiguration they disagreed. The OpLog decorator asks only whether the
  collection EXISTS; `ensureOplog()` asks whether a replica-set name is set, and
  returns early without one — and `replSetInitiate` calls that same function, so
  a server started with no replica-set name can never create the collection
  itself. Start once WITH `--repl-set-name`, then take it away and restart, and
  every insert, update and delete went on being copied into the collection left
  behind, for as long as the deployment lived. Nothing could read those copies:
  with no replica-set name `hello` advertises no replica set, so a client's OpLog
  tailing cannot connect and falls back to poll-and-diff. It also cost a
  `ListCollections` on `local` per mutation, on top of the write. Reported on the
  SQLite backend: 3277 documents and 9 MiB of OpLog inside a 22 MiB `local.sqlite`,
  still growing by about ten documents a minute, with nothing tailing it. The two
  gates are now the same one — with no replica-set name the decorator is not
  installed at all, which also removes the per-mutation `ListCollections`.
  Stopping the writes is this server's decision to make; deleting somebody's
  collection is not, so an existing one is left on disk untouched and starts
  being used again as soon as a replica-set name is configured by @xet7.
  Thanks to xet7.

## [v1.49.0](https://github.com/wekan/FerretDB/releases/tag/v1.49.0) (2026-08-10)

### New Features 🎉

- **An armv6 binary is built, with `GOARM=6`, for Raspberry Pi 1 and Zero.**
  `armel` is `GOARM=5` and WOULD run on an ARMv6 board, which is exactly why it
  looks like a substitute and is not one: `GOARM=5` does floating point in
  software, while these boards have VFPv2 and `GOARM=6` uses it. `armel` stays
  where it belongs, on genuine ARMv5. The release asset order lists `armv6`
  beside `armhf`, and `docker.yml` maps it to the `linux/arm/v6` platform — the
  OCI variant that matches, next to `armhf`'s `linux/arm/v7` and `armel`'s
  `linux/arm/v5`. This is the FerretDB half of an ARMv6 bundle for the client;
  the part that was actually missing there is Node.js, which nobody publishes
  for ARMv6 any more, so the client's own Node.js patch repository gained an
  armv6 target in the same pass by @xet7. Thanks to xet7.

### Other Changes 🤖

- **The roadmap says what the build actually targets.** It claimed
  "cross-compile 9+ Linux arches without QEMU", which was true when it was
  written and is now
  both stale and vague. It lists the **seventeen** targets: ten Linux (`amd64`,
  `arm64`, `armhf` at `GOARM=7`, `armv6` at `GOARM=6`, `armel` at `GOARM=5`,
  `i386`, `ppc64le`, `s390x`, `riscv64`, `loong64`), three Windows, two macOS
  and two FreeBSD — and notes that the ten Linux ones are also the platforms of
  the `FROM scratch` multi-arch image, which is why that image reaches CPUs an
  image built on a Debian base cannot by @xet7. Thanks to xet7.

## [v1.48.0](https://github.com/wekan/FerretDB/releases/tag/v1.48.0) (2026-08-09)

### Fixed 🐛

- **A top-level `$or` is pushed down to SQL when every branch can be.** Every
  top-level `$`-key was skipped when building the WHERE clause, so a selector
  whose only SELECTIVE terms sit inside an `$or` produced a clause that narrowed
  nothing: SQLite returned the rows and every one was decoded and filtered in Go
  to return a handful. That is the shape of the client's "which boards may this
  user see" query, and the worst possible one for it — `archived = false` and
  `type = 'board'` push down and match nearly everything, while the membership
  clauses that actually select stayed in Go. On an instance with ten thousand
  boards where a user belongs to five, that decoded ten thousand documents to
  return five, on every board-list load. It is **all or nothing**, and that is
  the whole subtlety: every other pushdown NARROWS, so a condition that cannot
  be expressed is dropped and the Go filter removes the extra rows — but an OR
  that drops a branch REMOVES rows that match it, and the Go filter never sees
  them, so the query silently returns fewer documents than match. One unpushable
  branch therefore refuses the whole `$or`, as does a branch carrying a nested
  operator (`$and`, another `$or`) and an empty branch, which would match
  everything anyway. When every branch pushes down, ORing them is still a
  superset, because each branch's SQL is a superset of that branch's matches.
  Tested both ways: a table test pins the clause and the four cases that must
  NOT push down, and `TestQueryOrPushdown` proves end-to-end that both branches'
  matches come back — if either were dropped it fails — and that a document
  matching neither is excluded by @xet7. Thanks to xet7.

## [v1.47.0](https://github.com/wekan/FerretDB/releases/tag/v1.47.0) (2026-08-09)

### New Features 🎉

- **Operations the client never issues are marked, so the operator sees them
  tried.** This database is reached over a local socket by one application,
  whose driver is a Meteor 3 one. That makes a class of operations interesting
  by their mere presence: server-side JavaScript evaluation (`eval`, `$where`,
  `$function`, `$accumulator`, `mapReduce`), an aggregation writing its result
  into a collection (`$out`, `$merge`), dropping a database, and the commands
  that manage the server rather than the data (`shutdown`, `setParameter`,
  `logRotate`). The driver does not send any of them, so a request that does is
  either a bug or somebody who has reached the socket and is looking around, and
  both are worth telling the operator about. The new `internal/util/canary`
  refuses them with the ordinary *"operation not supported by this build"* — the
  same answer an unimplemented command gets — and appends `canary:<id>`, which
  the client reads off the error and records with the account and the address
  that sent it. Nothing in the message says anything was detected, so a probe
  cannot tell a watched operation from an unimplemented one and route around the
  watched ones; a test asserts the refusal contains none of *detect*, *record*,
  *log* or *alert*. The package **writes nothing** — no file, no table, no
  counter — so a caller hammering it in a loop costs one string comparison per
  request and this package no memory at all, which is what "FerretDB does not
  write to any database or file" means for canaries. Seven tests cover it,
  including that the ordinary vocabulary (`find`, `insert`, `aggregate`,
  `$match`, `$group`, `$lookup`) does NOT trip: a canary that fires on normal
  traffic is worse than no canary, because it buries the real ones by @xet7.
  Thanks to xet7.

- **The SQL guard's refusals reach the operator instead of a log file.** It
  already refused a statement carrying what only injection produces, and logged
  it at error level with a `SECURITY:` prefix — but a line in this process's log
  is not somewhere anybody looks, so an attack that reached a statement builder
  could go unnoticed for a month. Its error now carries the same
  `canary:db.sql-injection` marker, so the attempt is recorded where an operator
  will see it. A test pins that the marker the guard writes and the one the
  canary package parses are the same string; they are deliberately not shared in
  code, so that package keeps its standard-library-only shape by @xet7. Thanks
  to xet7.

### Other Changes 🤖

- **No source file names the application any more.** Five `.go` files carried
  it: the SQL guard's and `fsql`'s comments about where a refusal is surfaced,
  the SQLite pool's comment about a concurrent client, and two registry test
  comments about which indexes are declared. They say "the client" now. The two
  `wekan/wekan#6533` references became a bare `#6533`, and two test payloads
  that dropped a database by that name now drop `app`. This fork is a general
  MongoDB-compatible database; a reader of any file in it should not have to
  know which application prompted the change by @xet7. Thanks to xet7.

## [v1.46.0](https://github.com/wekan/FerretDB/releases/tag/v1.46.0) (2026-08-08)

### Fixed 🐛

- **Cloning the repository works again without a Git LFS budget.** A plain
  `git clone git@github.com:wekan/FerretDB` transferred all 37315 objects and
  then failed its checkout — `Smudge error: ... This repository exceeded its LFS
  budget` — leaving a clone with no working tree unless the caller knew to set
  `GIT_LFS_SKIP_SMUDGE=1`. The whole of that was ONE file: `.gitattributes` sent
  every `*.jpg`, `*.jpeg`, `*.png`, `*.webp` and `*.gif` through LFS, and the
  only image this fork carries is `docs/img/docs/aggregation-stages.jpg`, 150 KB
  of documentation picture that no build, test or WeKan use of the fork reads.
  Paying an LFS bill, and making every clone depend on that bill still being
  paid, to store 150 KB is the wrong trade for a fork that ships no docs site.
  The five patterns keep `-text`, so the images stay binary to Git and get no
  end-of-line conversion, but they no longer name a filter; the image itself is
  committed as an ordinary blob whose sha256 is the `0380eb1f...` oid the LFS
  pointer named, so the bytes are the same bytes. A clone now checks out with no
  LFS involvement at all by @xet7. Thanks to xet7.

### Other Changes 🤖

- **Its test logs go where WeKan's do, wherever this clone is kept.** This repo
  is cloned inside a WeKan checkout so that "check the newest test logs" is one
  directory for everything, and `build.sh` got there with `$ROOT/../../log` -
  correct while the clone sat at `wekan/FerretDB`. WeKan keeps its companion
  repos in `wekan/.tools/` now, and from `wekan/.tools/FerretDB` that same
  string means `wekan/log`: one level short of the `../log/` every other test
  run writes to, so a standalone `./build.sh test-all` would have scattered its
  logs somewhere nothing looks. It walks up until it recognises a WeKan checkout
  - a `.meteor` directory beside a `build.sh` - and then applies WeKan's own
  rule: `../log` next to the checkout when that is writable, otherwise `log/`
  inside it, which is what a Flatpak sandbox sharing only the repository gets.
  Outside a checkout the logs stay with this repo, in `tmp/log`, and
  `WEKAN_LOGDIR` still wins over all of it so a run driven by WeKan shares that
  run's directory. Verified against five layouts with the resolution logic
  extracted: the new `.tools` path, the old one, a non-writable parent, a clone
  outside any checkout, and `WEKAN_LOGDIR` set by @xet7. Thanks to xet7.

- **Git LFS cannot come back unnoticed.** The fix above is one `.gitattributes`
  line away from being undone, and the ways it comes back are all quiet: a merge
  from upstream, a `git lfs track`, an editor that runs `git lfs install` before
  pasting in an image. The commit that does it looks fine to its author and to
  CI — `actions/checkout` does not smudge LFS unless asked to, which is exactly
  why the release workflows kept building green while `git clone` was failing
  for everyone else — and the breakage surfaces in a stranger's clone days
  later. `.github/workflows/no-lfs.yml` runs `.github/scripts/no-lfs.sh` on
  every push and pull request, and it fails on three things: a tracked file that
  is an LFS pointer, a `.gitattributes` that routes a pattern through the lfs
  filter, and a committed `.lfsconfig`. The pointer check reads each tracked
  file's first line rather than running `git grep -I`, because a path whose
  `diff` attribute is unset counts as binary to grep and `-I` skips it — so the
  day someone writes the usual `*.png binary` macro, a grep-based guard stops
  looking at precisely the paths a pointer appears on. That is verified, not
  assumed: with `*.png binary` in place, `git grep -I` misses a pointer this
  check still finds. Only files of 1 KiB or less are opened, so the script and
  the workflow, which both quote the pointer's magic string, are not false
  positives by size rather than by an exception someone has to maintain. A
  commented-out `filter=lfs` line is inert and allowed; an untracked scratch
  file is not the repository's problem and is ignored. It runs locally too, as
  `./build.sh no-lfs` and as part of `./build.sh lint` and menu entry 8, by
  @xet7. Thanks to xet7.

## [v1.45.0](https://github.com/wekan/FerretDB/releases/tag/v1.45.0) (2026-08-04)

### Other Changes 🤖

- **A release can be completed without rebuilding it.** `release-all.yml`
  cross-compiles sixteen platforms one at a time — sequentially on purpose,
  because sixteen concurrent Go builds risk running the runner out of memory —
  and then uploads every binary with `--clobber`. When one platform was missing,
  an upload had failed, or a run was cancelled, the only way to get that one
  binary was to run the whole sequence again, replacing fifteen other platforms'
  bytes with identical bytes on the way. `release-all-missing.yml` beside it asks
  the release what it already carries and builds only the gap. It does not carry
  a second copy of the target list: it passes that list to the same
  `./build.sh dist-seq` the full release runs, as `FERRETDB_DIST_SKIP_LIST`, and
  `build.sh` skips those targets and reports them as `have`. A platform counts as
  present only when BOTH `ferretdb-<arch>[.exe]` and its `.sha256sum` are there,
  so a binary whose checksum upload failed is rebuilt rather than left half
  published; and because not every platform compiles, "missing" means "missing
  and buildable" — one that is absent and has no port is reported, not fatal.
  Nothing to build is a notice, not a failure. Verified against a seeded release
  with a stub compiler: of sixteen targets, two complete ones were kept, the one
  whose checksum was absent was rebuilt, the one that does not compile was
  reported, and the other thirteen were built by @xet7. Thanks to xet7.

## [v1.44.0](https://github.com/wekan/FerretDB/releases/tag/v1.44.0) (2026-08-03)

### Other Changes 🤖

- **`go vet` reports something readable again.** The stage produced 8472 lines
  and 8449 of them were the same finding: the `composites` analyzer flagging
  `bson.E{"key", value}`, which is a composite literal of an imported struct
  set positionally — and is also the documented way to write a BSON element,
  which is why the tests are made of them. A real finding was invisible in
  that, and a stage nobody can read is a stage nobody reads. `-composites=false`
  turns off that one analyzer and leaves every other one on; the same run then
  reports 15 lines. Two of those were real and are also fixed: `./...` was
  walking `tmp/`, this script's own scratch — `GOTMPDIR` is `tmp/go` and a
  module cache had ended up under `tmp/gopath` — so vet was reporting on the Go
  toolchain's own sources and on a dependency's copy in the module cache.
  `tmp/` is filtered out of the package list now by @xet7. Thanks to xet7.

- **A `.sha256sum` beside every released binary.** The release attached one
  `ferretdb-<arch>[.exe]` per platform and nothing to check a download against,
  so a consumer could not tell a truncated or tampered file from a good one —
  and WeKan's release build, which downloads these binaries into its bundles,
  verified its Node.js against a published checksum and had nothing to verify
  its database against. Every binary now gets a `ferretdb-<arch>.sha256sum` in
  the `<sum>  <file>` format `sha256sum -c` reads, one file per binary rather
  than one list for the release, because a consumer fetches only the platform it
  needs and should not have to pull a list covering fifteen others to check it.
  The release notes say so and show the three commands by @xet7. Thanks to xet7.

## [v1.43.0](https://github.com/wekan/FerretDB/releases/tag/v1.43.0) (2026-07-28)

### New Features 🎉

- The `$group` accumulators that answered `"$avg" is not implemented yet` are implemented: **`$avg`, `$min`, `$max`, `$first`, `$last`, `$push`, `$addToSet`, `$stdDevPop` and `$stdDevSamp`** — only `$sum` and `$count` existed before, on every backend. A WeKan conformance run (the same query catalogue against every v1 backend) is what found them. `$avg` counts only numeric values and answers a double, or Null for a group with nothing numeric — not zero, which would claim an average that does not exist. `$min`/`$max` use MongoDB's total ordering of BSON types and skip documents where the expression resolves to nothing, rather than treating them as smaller than everything. `$first`/`$last` take the value in the first/last document as it arrives. `$push` skips documents where the expression resolves to nothing (the array is shorter, it does not gain a null) and `$addToSet` compares with the query language's own equality, so 1 and 1.0 are one value. The deviations use Welford's method in one pass, which keeps the small differences that (sum of squares − square of sum) loses, and `$stdDevSamp` of a single sample is Null because that is undefined, not zero by @xet7. Thanks to xet7.

### Fixed 🐛

- **SQL injection through an index key, in the mysql backend.** A MongoDB index key is any field path the client likes, and it was spliced into two statements unescaped — `ADD COLUMN %s VARCHAR(255) GENERATED ALWAYS AS ((%s->'$.%s')) STORED` and `CREATE INDEX %s ON %s.%s (%s)` — so `createIndex({"a')) STORED, ADD COLUMN pwned VARCHAR(1) GENERATED ALWAYS AS (('x": 1})` wrote the client's own DDL. The **postgresql** backend already sanitised the same value, with a comment saying why; this one did not. It now goes through `metadata.SafeColumnName`, the replace-and-hash treatment table and index names get, so a hostile path can only become a column NAME, and the JSON path is a quoted literal. That closes a plain bug beside the hole: the index was built on `a.b`, a column that does not exist, so every dotted index key failed outright. Everywhere else was already safe — values are bound as parameters, database names are validated before any backend sees them, and collection and index names are sanitised where they are made by @xet7. Thanks to xet7.

- The guard above refused one legitimate statement, found by the first full test run: `collectionsStats` in the **sqlite** backend joined one ANALYZE per table into a single `ANALYZE "t1"; ANALYZE "t2";` string and executed that in one call — the only place in any backend that sent more than one statement at once, and a guard cannot tell that apart from an injected second statement, which is the whole point of refusing a `;`. 45 refusals, 11 failing integration tests (`collStats`, `dbStats`, `dataSize`, `$collStats`, `validate`, compact-capped). The statement changed rather than the rule: one ANALYZE per Exec, which keeps "one statement per call" absolute and costs one round trip per table on a stats refresh of a local file by @xet7. Thanks to xet7.

- Defence in depth for the next one: `internal/util/sqlguard` reads every finished statement in `fsql` — the one place all backends pass through — and REFUSES anything carrying a statement separator, a comment introducer, an unclosed quote or unbalanced parentheses outside a literal. Nothing FerretDB builds contains those; only injected data does. A refusal is logged at error level with a `SECURITY:` prefix and the statement, which is the only evidence such a thing happened (WeKan shows it in Admin Panel / Problems). The client's `$comment` is the one piece of text written into SQL rather than bound, so `sqlguard.SafeComment` neutralises every way out of the block — `*/`, `/*`, `--`, NUL, newlines — and bounds its length, replacing the ad-hoc `*/` replacement in two backends. Tested with the attacks themselves: hostile names checked property-wise, the guard against real statements as well as injected ones, and every escape from a comment block by @xet7. Thanks to xet7.

- **MariaDB has no JSON type, MySQL's collStats asked for a column list that is not SQL, DeleteAll could never delete, DROP INDEX was PostgreSQL's, a boolean matched nothing, and a date range returned no rows.** The third run of the query catalogue against a live MySQL 9.7 and MariaDB 12.3 got MySQL to answer like SQLite on everything but two cases and got MariaDB running at last; reading the paths those fixes had just made reachable found the rest. `CAST(? AS JSON)` is a syntax error on MariaDB — JSON is an alias for LONGTEXT there — so `JSON_EXTRACT(?, '$')` is used instead, which parses the bound string on MySQL and returns it unchanged on MariaDB. `DeleteAll`'s branch was inverted AND crossed: the ordinary delete-by-`_id` sized its placeholders by `params.IDs`, filled its arguments from the nil `params.RecordIDs`, and pointed the `WHERE` at the record-id column, while the record-id path produced `WHERE  IN ()` — it could never delete a document either way. `DROP INDEX <schema>.<index>` is PostgreSQL; MySQL drops an index FROM A TABLE. The `JSON_CONTAINS` candidate is the value's own sjson text now, because MySQL has no boolean and a Go `true` bound directly is `1`, which does not match the stored JSON `true` — `{archived: false}` would have pushed a filter matching nothing, which is worse than an error, since a pushdown that is too NARROW is silently wrong and the in-Go filter never sees the rows. For the same reason date and BSON-timestamp RANGES are no longer pushed down here at all: `{when: {$gte: <date>}}` answered with no documents where every other backend answered with two, so the two temporal types are left to the Go filter until a live EXPLAIN shows the expression MySQL needs. And the per-index-size query behind `collStats` had a trailing comma before `FROM` and `t.table_name IN ?`, and read the TABLE's total index size as the size of every index; the sizes come from `mysql.innodb_index_stats` now, falling back to listing index names with an unknown size when that table is not readable by @xet7. Thanks to xet7.

- **MariaDB could not create a collection, and MySQL still failed every equality, index creation and stats call.** A second conformance run against a live MySQL 9.7 and MariaDB 12.3 found four more, after the ones below took MySQL from 55 identical answers to 65 and from 44 errors to 33. `JSON_CONTAINS` wants a JSON DOCUMENT as its candidate and a bound parameter arrives as a string or a number, so `$eq`, `$ne` and `$in` all answered `Error 3146 (22032): Invalid data type for JSON data in argument 2 to function json_contains` — the candidate is `CAST(? AS JSON)` now. `createIndexes` on a field that already had an index answered `Error 1064`: the `ADD COLUMN` clauses were appended to one statement with the separating comma added BY POSITION, so a key whose generated column already existed left a trailing comma, and when every key was already extracted the statement was the bare `ALTER TABLE db.t`; the clauses are collected and joined, and the ALTER only runs when there is something to add. `collStats` and `dbStats` answered `Error 1054 (42S22): Unknown column 't.table_rows' in 'field list'`, because the statistics query wrote `t.*` without ever aliasing `information_schema.tables`, filtered on an `s.schema_name` that was never joined, and compared table names as IDENTIFIERS in an `IN` list where they are values. And MariaDB failed at the first insert with `Error 1064 ... near '>'$._id')) STORED'`: **MariaDB does not have MySQL's `->` and `->>` JSON operators**, so every place that used one — the `_id` expression, the metadata table's generated column, the OpLog `ts` index and the index generated columns — is `JSON_EXTRACT` / `JSON_UNQUOTE(JSON_EXTRACT(...))` now, which both engines understand by @xet7. Thanks to xet7.

- **SQLite answered `database is locked (5) (SQLITE_BUSY)` where the busy timeout could not help.** A WeKan instance with many concurrent users saw it out of `UpdateAll` under load, and a 30-second `busy_timeout` made no difference (wekan/wekan#6533). It could not: the driver's default is a DEFERRED transaction, which takes the write lock at its first WRITE, and if another connection has written since that transaction's read snapshot, SQLite fails it IMMEDIATELY and does NOT call the busy handler — waiting cannot refresh a snapshot that is already stale. The SQLite DSN now defaults to `_txlock=immediate`, so `BEGIN` itself asks for the write lock, which the busy handler DOES cover, and a contended writer waits its turn instead of failing. Only the two write paths (`InsertAll`, `UpdateAll`) open a transaction in this backend — reads are plain queries — so nothing is held back from readers under WAL, and an operator-supplied `_txlock` still wins by @xet7. Thanks to Nissulya and xet7.

- The **mysql** backend answered every FILTERED query with `Error 1064 (42000): You have an error in your SQL syntax`, and MariaDB could not open a database whose metadata table already existed. With the two blockers below fixed, a conformance run reached the backend for the first time and 44 of its 100 cases failed the same way: every pushed-down filter was built as `col->$.?`, which is not MySQL — the `->` operator takes a LITERAL JSON path, and a placeholder there is a syntax error — so any find, update or aggregation carrying a filter failed outright ($eq, $ne, $in, every range bound). The unit tests pinned the same broken string, so they passed while nothing worked. The path is bound through `JSON_EXTRACT(col, ?)` now, built as a QUOTED path member so that `$."a.b"` is the field literally named `a.b` and a quote or backslash inside a name cannot end the member early; the `$ne` type check compared against `col->'$.$s.p.?.t'`, where the `?` sits inside a string literal and was never a placeholder at all, and is `JSON_UNQUOTE(JSON_EXTRACT(col, ?)) = ?` with the type name bound. MariaDB then failed at its first insert with `Error 1050 (42S01): Table '_ferretdb_database_metadata' already exists`: `databaseGetOrCreate` created that table unconditionally, while the registry's view of which schemas are FerretDB databases is built once, at startup — so a database created by an earlier process, or one that startup scan missed, reached that path with everything already in place and every insert into it failed for as long as the process ran. It checks for the table and ADOPTS it now, reading the collections out of it by @xet7. Thanks to xet7.

- The **mysql** backend could not store anything at all, on either MySQL or MariaDB. A WeKan conformance run against a real MySQL 9.7 and MariaDB 12.3 found both. MySQL rejected every statement with `Error 1064 (42000): You have an error in your SQL syntax ... near '"conformance"."conformance_7d687332" (_ferretdb_sjson) VALUES (?)'`: the statements were built with Go's `%q` verb, correct in the PostgreSQL backend this code was modelled on and wrong here, because MySQL quotes identifiers with BACKTICKS and double quotes are string literals unless the session runs in `ANSI_QUOTES`. A `quoteIdent` helper now does it properly — an inner backtick doubled, as MySQL requires — and the five INSERT/SELECT/UPDATE/DELETE statements use it; the unit test that pinned the broken form now pins the working one, and the helper has its own. MariaDB failed earlier still, with `this user requires mysql native password authentication`: `parseURI` built a `mysql.Config` LITERAL, whose zero value has `AllowNativePasswords` false, so the driver refused any server asking for that handshake — which is every MariaDB with a default root account, while MySQL happened to work because it defaults to `caching_sha2_password`. It uses `mysql.NewConfig()` now, so the driver's documented defaults hold by @xet7. Thanks to xet7.

- `./build.sh build` produced a binary that could not start: `panic: commit.txt value "..." != vcs.revision value "..."`. Go stamps the VCS revision into the binary, and `build/version/version.go` panics in `init()` when it disagrees with the committed `build/version/commit.txt` — and those files are only refreshed by the generator, so EVERY commit made after the last refresh built a binary that panicked, whatever the change was. `act_dist` already regenerated them before cross-compiling, which is why the released binaries are fine and only the local build was broken; `act_build` does the same now by @xet7. Thanks to xet7.

### Other Changes 🤖

- Documentation caught up with the four changes above. `ROADMAP.md`: the fork-work section gained the `$group` accumulators, the injection fix and its statement guard, and the two bugs that stopped the **mysql** backend from storing anything; the parity table gained rows for the accumulators, for identifiers never carrying client data and for the guard; the aggregation matrix gained a row naming every accumulator and what is still missing (`$mergeObjects`, `$accumulator`, `$top`/`$bottom`, the `$*N` family). The compatibility matrix said MySQL "implements the full `Collection` interface", which was true and useless while it could not execute a single statement — it now says what changed, that **MariaDB runs on that same backend**, and that SAP HANA needs the `ferretdb_hana` build tag the releases carry. The verification boundary gained the other side of the evidence: WeKan's conformance harness runs one catalogue of 100 cases against every backend with an image for the machine, and **98 of 100 answered identically** on a live SQLite and a live PostgreSQL — not the integration suite, no `EXPLAIN`, but a real client against a real engine, and what found the missing accumulators and both MySQL/MariaDB blockers. `docs/main.md` no longer says only "MySQL and SAP HANA remain partial", and `README.md` documents the other three backends: the commands, the CREATE DATABASE right MySQL needs, the hana build tag, and WeKan's compose file for each by @xet7. Thanks to xet7.

- The released binaries now carry the **hana** handler. It sits behind the `ferretdb_hana` build tag, and neither the per-arch release build nor the local `build.sh` build passed that tag — so every published `ferretdb-<arch>` answered `--handler=hana` with "unknown handler", and a SAP HANA deployment could only be had by building FerretDB from source with the tag. Both builds pass `-tags ferretdb_hana` now; `go-hdb` is pure Go, so it cross-compiles under `CGO_ENABLED=0` like the rest and no target loses its binary. This is what lets wekan/wekan ship a `docker-compose-ferretdb-v1-sap-hana.yml` that downloads a release binary. The backend itself is unchanged and still experimental by @xet7. Thanks to xet7.

## [v1.42.0](https://github.com/wekan/FerretDB/releases/tag/v1.42.0) (2026-07-24)

### Fixed 🐛

- MariaDB support for the OpLog `ts` index in the **mysql** backend. The index was created with a MySQL 8.0.13 *functional key part* `CREATE INDEX ... ((CAST(_ferretdb_sjson->>'$.ts' AS DECIMAL(65,10))))`, which MariaDB does not support (no functional key parts) — so on MariaDB the `CREATE INDEX` parse-errored and the idle OpLog tail lost its index acceleration (best-effort, so collection creation still succeeded). `collectionCreate` now falls back, when the functional index fails, to the same generated-`STORED`-column workaround the regular indexes already use: it adds a `DECIMAL(65,10) GENERATED ALWAYS AS (CAST(...)) STORED` column and indexes that column, which MariaDB accepts, so the ts index EXISTS on both MySQL and MariaDB. Still best-effort and non-fatal (a failure of every form is logged with the exact SQL + error and the tail falls back to a sequential scan). Whether the optimizer actually USES the index for the `{ts:{$gt}}` tail — the pushdown expression must match the indexed expression — still needs `EXPLAIN` on a live MySQL and MariaDB by @xet7. Thanks to xet7.

### Other Changes 🤖

- Documentation: this fork's Docker images are now documented where people look for them, and both v1 backends are stated as working. `README.md` gained a "This fork's Docker images" section listing the three registries `.github/workflows/docker.yml` actually pushes to — Docker Hub `wekanteam/ferretdb`, Quay.io `quay.io/wekan/ferretdb` and GHCR `ghcr.io/wekan/ferretdb` — with browse links, a note that each push is independent so one registry being down does not block the others, what the `FROM scratch` `Dockerfile.release` image defaults to (SQLite handler, `/state`, telemetry disabled) and a `FERRETDB_HANDLER=postgresql` run command; the upstream all-in-one quickstart is kept and relabelled as upstream's. `docs/quickstart-guide/docker.md` gained the same fork-image section above the upstream images. `docs/main.md` and `ROADMAP.md` no longer describe the vanilla **postgresql** backend as untested: both the embedded **sqlite** backend (the CI target here) and vanilla **PostgreSQL** are confirmed working with a real Meteor 3 client (wekan/wekan#6509), so the compatibility matrix, the storage-backends note and the matrix preamble say confirmed-working instead of untested, while still stating that CI here runs SQLite and that this fork's new index options (text `weights`/`default_language`, `hidden`, `collation`, `partialFilterExpression`, `2dsphere`) are round-tripped only by the sqlite backend, and that MySQL and SAP HANA remain partial/experimental by @xet7. Thanks to xet7.

- MariaDB vs the `mysql` backend — assessment (see `ROADMAP.md`). MariaDB speaks the MySQL wire protocol and the backend does not gate on vendor/version, so the `mysql` backend runs against MariaDB through the same driver; every MariaDB-sensitive statement was reviewed: the `json` column, `->`/`->>`/`JSON_CONTAINS`/`JSON_TYPE`, the `GENERATED ... STORED` index workaround, `EXPLAIN FORMAT=JSON` (parsed by a generic JSON→Document converter, so MariaDB's different plan JSON is tolerated) and the `information_schema` queries all work on MariaDB 10.2+. The one concrete break — the functional OpLog ts index — is fixed above. Every pushdown is a superset with an exact in-Go re-filter, so results stay correct on MariaDB regardless of index choice or `JSON_TYPE` token differences; the remaining work is the same live-`EXPLAIN` index-usage verification as MySQL, not vendor-specific query rewrites by @xet7. Thanks to xet7.

- Release automation: removed the misleading "gh token is missing the 'workflow' scope — dispatch will 403" pre-check from `build.sh` `trigger_workflow`. It fired a false warning during the v1.41.0 release even though the dispatch then succeeded: `gh auth status` does not report the dispatch capability for a fine-grained PAT or a GitHub App token (both dispatch fine without the classic `workflow` scope), so pre-judging the scope is unreliable. The fatal "gh is not authenticated" preflight stays, and a real permission error is now explained only when the dispatch actually fails — the final error message covers both a classic PAT (needs the `workflow` scope, `gh auth refresh -h github.com -s workflow`) and a fine-grained PAT / app token (needs Actions: write) by @xet7. Thanks to xet7.

## [v1.41.0](https://github.com/wekan/FerretDB/releases/tag/v1.41.0) (2026-07-23)

### Other Changes 🤖

- Release automation: `build.sh` now dispatches the release workflow reliably instead of leaving you to click "Run workflow" in the Actions tab. `trigger_workflow` (used by `./build.sh release-ferretdb` and option 13) now resolves `OWNER/REPO` from the git remote and pins it with `gh workflow run -R`, so `gh` targets the right repo even when the repo is not auto-detected; runs an auth + scope preflight (`gh auth status`) that fails fast if `gh` is not authenticated and warns, with the exact `gh auth refresh -h github.com -s workflow` fix, when the token is missing the `workflow` scope (the usual silent 403 cause); retries the dispatch five times to ride out the few-second delay before GitHub registers a just-pushed new workflow; and falls back to the REST dispatch API (`gh api .../actions/workflows/<wf>/dispatches`) when the direct `gh workflow run` still does not take. The three FerretDB workflows already declare `on: workflow_dispatch` on the default branch, so the remaining requirement is only that `gh` is authenticated with the `workflow` scope by @xet7. Thanks to xet7.

## [v1.40.0](https://github.com/wekan/FerretDB/releases/tag/v1.40.0) (2026-07-23)

### Fixed 🐛

- Pushdown parity across backends: the **postgresql**, **mysql** and **hana** backends now push down numeric / date / BSON-Timestamp range filters (`$gt`/`$gte`/`$lt`/`$lte`), matching the **sqlite** backend. Previously all three dropped every range operator from the WHERE, so an idle OpLog tail's `{ts: {$gt: <last>}}` — and any range query — scanned the whole (capped) collection and range-filtered in Go on every awaitData poll (constant idle CPU). sjson stores int/double, a Date (as its Unix-millis) and a Timestamp (as its uint64) all as JSON numbers, so the bound pushes down as: postgresql `jsonb_typeof(_jsonb->'field') = 'number' AND (_jsonb->>'field')::numeric <op> $n` (the `jsonb_typeof` guard is required — PG's `::numeric` throws on a non-number); mysql `JSON_TYPE(_ferretdb_sjson->$.?) IN ('INTEGER','DOUBLE','DECIMAL') AND _ferretdb_sjson->$.? <op> ?`; hana `"field" <op> <number>` via `makeFilter` (best-effort DocStore comparison). All keep the pushed filter a SUPERSET — only number-typed docs are pre-filtered — and the in-Go filter re-applies the exact, type-bracketed comparison; a Timestamp above int64 is declined. Unit-tested in each backend's `query_test.go` (`RangeTimestampGt` / `RangeNumberLte` / `RangeStringBoundNotPushed`). Correctness and index usage on live PostgreSQL / MySQL / MariaDB / SAP HANA remain to be verified with the integration suite (this is the first step of bringing those backends to full Meteor parity with sqlite) by @xet7. Thanks to xet7.

- Pushdown parity, `$in`: the **postgresql**, **mysql** and **hana** backends now push down `{field: {$in: [...]}}`, matching the **sqlite** backend. It renders as an OR of per-element arms — one equality/containment arm per pushable element (postgresql `_jsonb->'field' @> $n`, mysql `JSON_CONTAINS(_ferretdb_sjson->$.?, ?, '$')`, hana `"field" = <value>`) plus, for a `null` element, a `field IS NULL OR field == null` arm that matches a missing-or-null field. Previously all three dropped `$in` from the WHERE, so a client filter like `{field: {$in: [id, null]}}` full-scanned the whole collection and filtered in Go on every poll. The pushed filter stays a SUPERSET — only safe elements are pushed and the whole `$in` is declined when any element is a nested doc/array/binary/regex/Timestamp — and the in-Go filter re-applies the exact `$in` in all cases. Unit-tested in each backend's `query_test.go` (`InPushed` / `InWithNullPushed`). Index usage on live PostgreSQL / MySQL / SAP HANA remains to be verified with the integration suite by @xet7. Thanks to xet7.

- Pushdown: a DOTTED-path field equality / `$in` (e.g. `{'meta.cardId': X}`) now pushes down as the nested `->` expression `col->"meta"->"cardId"` — which matches the nested expression index the registry already builds for a dotted index key — instead of being dropped from the WHERE. Previously `prepareWhereClause` skipped any key containing a `.`, so a client's dotted lookup (e.g. a Meteor-Files attachment find `{'meta.cardId': X}` when a card is opened) emitted no WHERE and full-scanned the whole collection with a per-row sjson decode on every poll — turning a small card into a ~40s open and keeping an idle poll-and-diff session's CPU high. Only scalar string/ObjectID equality and `$in` are pushed for a dotted path (their SQL references only the nested expression); ranges and `$regex` on a dotted path stay in the Go filter, and the Go filter remains authoritative in all cases (`internal/backends/sqlite/query.go`). Covered by `internal/backends/sqlite/query_test.go` (`DottedPathEqualityPushed` / `DottedPathInPushed` / `DottedPathRangeNotPushed`) and `internal/backends/sqlite/metadata/registry_test.go` (`TestDottedPathEqualityUsesIndex`, which asserts via `EXPLAIN QUERY PLAN` that the nested index is used and there is no SCAN) by @xet7. Thanks to xet7.

- OpLog `ts` index on the **postgresql**, **mysql** and **hana** backends, mirroring the
  **sqlite** backend: when the capped `local.oplog.rs` collection is created, a matching
  index on the `ts` value is created so an idle tail's `{ts: {$gt: <last>}}` cursor can
  resume with an index range scan instead of re-scanning the whole capped collection on
  every awaitData poll. postgresql builds a btree expression index
  `CREATE INDEX … (((_jsonb->>'ts')::numeric))` — the same expression the range pushdown
  emits, so it is actually used; mysql builds a functional index
  `((CAST(_ferretdb_sjson->>'$.ts' AS DECIMAL(65,10))))` (a JSON expression cannot be
  indexed directly), which needs a live `EXPLAIN` to confirm the pushdown expression
  matches it; hana attempts a DocStore index on `ts`, but its indexes are HASH (equality),
  so range acceleration must be confirmed on a live engine. Every index is created
  BEST-EFFORT and non-fatally: a failed `CREATE INDEX` is logged with the exact SQL and
  error (so a wrong syntax on a live engine is visible) and the tail simply falls back to a
  sequential scan — it never blocks collection creation. Index USABILITY on live
  PostgreSQL / MySQL / SAP HANA still needs `EXPLAIN` verification with the integration
  suite by @xet7. Thanks to xet7.

### Other Changes 🤖

- Docs: `ROADMAP.md` and `docs/pushdown.md` now describe the multi-backend Meteor-parity work — the range / `$in` pushdown now supported on the postgresql, mysql and hana backends (not only sqlite), the status matrix, and the live-`EXPLAIN` verification boundary that remains by @xet7. Thanks to xet7.

## [v1.39.0](https://github.com/wekan/FerretDB/releases/tag/v1.39.0) (2026-07-22)

### Fixed 🐛

- Pushdown: a `$in` filter that mixes pushdown-safe strings with a `null` now pushes down its safe subset instead of bailing out entirely. `{field: {$in: [id, null]}}` becomes `(expr IN (?) OR expr IS NULL OR <array-arm>)` — all three arms reference the field's expression index, so SQLite serves it as an OR-union of index lookups. A `null` `$in` element also matches a missing field, and both render as SQL NULL under `->`, so `expr IS NULL` is an exact, index-usable superset arm; the in-Go filter stays the authority. Previously the first non-string element (the `null`) made `inCondition` bail, so the whole WHERE was dropped and the entire collection was full-scanned and sjson-decoded on every poll — which, for a poll-and-diff client (e.g. a Meteor 3 driver) issuing `{boardId: {$in: [boardId, null]}}` card queries on a big board, meant the board's lists loaded but its cards never did (`internal/backends/sqlite/query.go`). Numbers, bools, unsafe strings and nested docs/arrays still leave the whole `$in` to the Go filter. Covered by `internal/backends/sqlite/query_test.go` (`InWithNullPushed` / `InOnlyNullPushed` / `InIdWithNullPushed` / `InNumberElementNotPushed`) and `internal/backends/sqlite/metadata/registry_test.go` (`TestInWithNullUsesIndex`, which asserts via `EXPLAIN QUERY PLAN` that the planner uses the index and does not SCAN) by @xet7. Thanks to xet7.

## [v1.38.0](https://github.com/wekan/FerretDB/releases/tag/v1.38.0) (2026-07-22)

### Fixed 🐛

- OpLog tail: push down and index the `{ts: {$gt: <last>}}` cursor filter, so an idle tail is an index range scan instead of decoding and scanning the whole capped collection on every awaitData poll. A BSON `Timestamp` is stored as its uint64 (a JSON number), so a `$gt`/`$gte` bound now pushes down as a numeric `->>` comparison (`internal/backends/sqlite/query.go`); previously `ts` was left entirely to the in-Go filter, so each awaitData poll re-decoded every document's sjson in Go — a residual CPU load that could peg the FerretDB process (300%+) while the client sat idle. The capped `local.oplog.rs` also gets a matching expression index on its Timestamp value (`internal/backends/sqlite/metadata/registry.go`), and `EXPLAIN QUERY PLAN` confirms the planner uses it for the tail range. This mainly helps a client that tails a capped collection with a `{ts: {$gt}}` cursor (e.g. a Meteor 3 driver tailing the OpLog) — wekan/wekan#6480. Covered by `internal/backends/sqlite/query_test.go` (`RangeTimestampPushed` / `RangeTimestampOverflowNotPushed`) and `internal/backends/sqlite/metadata/registry_test.go` (`TestOplogTsIndexUsedForTailRange`) by @xet7. Thanks to xet7.

### Other Changes 🤖

- Release automation: releasing is now one command that runs the whole chain. `build.sh` "Release FerretDB" (option 15 / `./build.sh release-ferretdb`) renames the `## Upcoming FerretDB release` heading to the next version (with the correct git-tag link), commits, tags `vX.Y.Z` and pushes, then triggers "Release via GitHub Actions" (`release-all.yml`, which builds every per-arch binary and publishes the GitHub Release), and `release-all.yml` in turn dispatches "Docker via GitHub Actions" (`docker.yml`, which builds and pushes the multi-arch image to Docker Hub, Quay.io and GHCR — no recompilation). `docker.yml` already listened for a published release, but a release created with the default `GITHUB_TOKEN` does not emit that event, so `release-all.yml` now dispatches it explicitly (via `workflow_dispatch`, passing the release version, plus the `actions: write` permission it needs) by @xet7. Thanks to xet7.

## [v1.37.0](https://github.com/wekan/FerretDB/releases/tag/v1.37.0) (2026-07-21)

### Fixed 🐛

- OpLog: keep tailable cursors OPEN on an empty first batch, so an idle tail is resumed with `getMore` instead of re-issuing `find` every ~100ms (wekan/wekan#6480). A tailable/awaitData `find` whose first batch was under-full — which for an idle tail is always (0 documents) — closed the cursor and returned `id: 0`, so a client tailing an otherwise-idle capped collection (e.g. a Meteor 3 driver tailing `local.oplog.rs`) had to re-issue `find` continuously, each time re-scanning the collection — a residual constant CPU load even after the v1.36.0 awaitData poll fix. Now only a Normal cursor (or an explicit `singleBatch`) is exhausted there; a tailable cursor stays registered with its non-zero id so the client resumes with `getMore`. This required fixing `Cursor.Reset` for the not-yet-consumed case (`lastRecordID == 0`, the empty-first-batch tail), which previously scanned the new iterator for record id 0, never found it, exhausted the iterator and errored — the very reason an empty tailable cursor could not be kept open before; it now iterates from the beginning in that case. Covered by `internal/clientconn/cursor/cursor_test.go` (`TestCursor/Tailable/ResetFromEmpty`) and a real-backend integration test `internal/handler/msg_find_test.go` (`TestFindTailableKeepsCursorOpenOnEmptyCapped`: a tailable find on an empty capped collection returns a non-zero cursor id, while a normal find is still exhausted) by @xet7. Thanks to bluetopaz1204, mueschel, crochu and xet7.

## [v1.36.0](https://github.com/wekan/FerretDB/releases/tag/v1.36.0) (2026-07-21)

### Fixed 🐛

- OpLog: stop `awaitData` busy-polling the tailed capped collection, which pinned FerretDB CPU (~140%) even with no clients connected (wekan/wekan#6498). A tailable+awaitData `getMore` with no new data re-ran the cursor's query every 10ms until its `maxTimeMS` budget elapsed. This backend has no server-side "new data" signal for a capped tailable cursor (unlike a real capped collection), so `awaitData` polls by re-running the query — at 10ms that is ~100 full scans/second. A client that keeps such a cursor open continuously with no other activity — e.g. a Meteor 3 driver tailing the capped operations log `local.oplog.rs` — therefore drove continuous high CPU even with no application clients and nothing else happening (this is a distinct cause from the OpLog bloat capped in v1.35.0: it is the tail's poll rate, not the OpLog size). `maxTimeMS` already defaults to 1000ms, so the await window was fine; only the poll interval was too aggressive. It now polls at a calmer 500ms by default (still well within the 1s await budget, so new-data latency stays low), bounded by the remaining `maxTimeMS` via `ctxutil.Sleep`, and tunable with `FERRETDB_TAILABLE_AWAIT_POLL_MS` (0/invalid falls back to the default, never a busy-loop) — cutting idle tail query load ~50x. New `tailableAwaitPollInterval` in `internal/handler/msg_getmore.go`, covered by `internal/handler/msg_getmore_test.go`: `TestTailableAwaitPollInterval` (default is calm and not the old 10ms; honours a custom value; and the negatives zero/negative/non-numeric/empty all fall back to the default and never to a busy-loop) by @xet7. Thanks to Alishara, bluetopaz1204, mueschel and xet7.

## [v1.35.0](https://github.com/wekan/FerretDB/releases/tag/v1.35.0) (2026-07-21)

### New Features 🎉

- SQLite backend: automatic corruption detection and bloat repair when a database file is opened (wekan/wekan#6492). Two non-destructive safety measures run for every persistent (non in-memory) SQLite database as it is opened, so a file can neither silently hide corruption nor keep growing: (1) a fast read-only `PRAGMA quick_check` DETECTS corruption and, when it reports anything but `ok`, logs it prominently at ERROR level naming the database — corruption cannot be repaired in place, so this reports it for the operator/client to recover (restore from a backup copy or re-migrate the text data; filesystem attachments are untouched); and (2) automatic BLOAT REPAIR — the file's `page_count`/`freelist_count` are checked and, when the file is at least ~1 MiB and a quarter or more of its pages are free, FerretDB `VACUUM`s it to rebuild the file compactly and return the free space (a churny collection such as the tailed `local.oplog.rs` leaves free pages that keep the file large and CPU high). Both are best-effort (any failure is logged, never blocks opening the database) and can be turned off with `FERRETDB_SQLITE_AUTO_REPAIR=false`. New `checkAndRepairSQLite`/`sqliteQuickCheck`/`sqliteBloated` in `internal/backends/sqlite/metadata/pool/opendb.go`, documented in `docs/reference/safety-and-recovery.md`, covered by `internal/backends/sqlite/metadata/pool/opendb_test.go`: `TestSqliteQuickCheckHealthy`, `TestSqliteBloatedAndVacuum` (a file with a large freelist is detected as bloated and VACUUM reclaims it), and the negatives `TestSqliteBloatedNegativeSmallDB` (a tiny database is never churned) and `TestCheckAndRepairSQLiteNoopWhenDisabledOrMemory` (skipped for in-memory databases and when disabled) by @xet7. Thanks to bluetopaz1204, mueschel and xet7.

### Fixed 🐛

- OpLog: cap `local.oplog.rs` much smaller (16 MiB, was 128 MiB) so the SQLite OpLog cannot bloat and drive high FerretDB CPU (wekan/wekan#6492). Meteor tails `local.oplog.rs` constantly, and on the SQLite backend every tail scans the collection's live rows while writers hold SQLite's file-level lock; a 128 MiB OpLog kept `local.sqlite` large and made those scans and lock holds expensive, so FerretDB CPU pegged at 300%+ even when idle (users confirmed that deleting `local.sqlite*` dropped CPU straight back to ~10%). Only a small sliding window of the most recent mutations is needed for tailing — a client that falls behind the window simply falls back to poll-and-diff, with no data loss — so `oplogCappedSizeBytes` (`internal/handler/handler.go`) is reduced to 16 MiB, keeping `local.sqlite` tiny and the tail cheap; the existing capped-collection cleanup (every minute) trims older entries down to this size. Covered by `internal/handler/msg_replset_test.go`: `TestOplogCappedSizeBounded` (positive: a real positive cap that is genuinely capped; negatives: below the old 128 MiB and never 0/unbounded), an integration test `TestEnsureOplogCreatesCappedOplog` that opens a real SQLite backend and asserts `ensureOplog` creates `local.oplog.rs` capped at exactly `oplogCappedSizeBytes`, and a negative `TestEnsureOplogNoopWithBackendButNoReplSet` (no replica-set name → no OpLog created) by @xet7. Thanks to bluetopaz1204, mueschel and xet7.

## [v1.34.0](https://github.com/wekan/FerretDB/releases/tag/v1.34.0) (2026-07-20)

### New Features 🎉

- Self-throttle command + autonomous CPU self-regulation (host-CPU governor). A client that shares the host with FerretDB (and cannot pause FerretDB's internal work from the outside) can call the custom `throttle` command to learn how busy FerretDB is and to ask it to slow down when the host CPU is high. The command returns `commandsProcessed` (a running count) and `operationsSummary` (the busiest commands, e.g. `find=12000, update=340, …` — what FerretDB has been doing), and enables a **self-expiring throttle**: while active, every command pauses `slowDownMs` (clamped `[0,1000]`, default 5) before it runs, for `durationMs` (clamped `[0,300000]`, default 2000). Because a client may itself be too CPU-starved to measure the load or send the request, **FerretDB also self-regulates on its own** (`internal/handler/selfregulate.go`): a background loop samples the host CPU from `/proc/stat` and, when it is too high, adds its own increasing delay before each command until CPU drops below a target, then backs off. The delay applied per command is `max(client slowDownMs, self-regulated delay)`; the response also reports `autoSlowDownMs` and `hostCpuPercent`. Applied in the command dispatch path (`internal/handler/commands.go`), skipping the throttle command and the cheap health/handshake commands (`hello`/`ismaster`/`ping`); the client throttle self-expires (max 5 min) so a crashed client can never leave FerretDB permanently slow. Self-regulation is tunable via `FERRETDB_CPU_*` env vars (default on; a no-op where `/proc/stat` is unreadable). New files `internal/handler/throttle.go`, `internal/handler/msg_throttle.go`, `internal/handler/selfregulate.go`; covered by `internal/handler/throttle_test.go` and `internal/handler/selfregulate_test.go` (throttle set/clamp/expiry, per-command counting + summary, effective-delay = max(client, self-regulated), the escalate/hold/back-off decision, and `/proc/stat` parsing) by @xet7. Thanks to xet7.

- Report FerretDB's own process CPU% in the `throttle` response (wekan/wekan#6480). Both the `throttle` command and the autonomous self-regulation loop measured only the **host-wide** CPU from `/proc/stat`, which hides the exact problem users reported: on a many-core host FerretDB can peg 2–3 cores (a `processCpuPercent` of 200–300) while the host-wide percentage stays moderate (e.g. 3 of 4 cores busy = 75%), so nothing ever crossed a host-wide threshold and the client's "Problems / CPU usage" panel showed nothing. The self-regulation loop now also samples FerretDB's own process CPU from `/proc/self/stat` (`utime`+`stime`, read from after the last `)` so a process name with spaces/parens parses correctly) and normalises it against the same host-jiffies delta and core count, so `processCpuPercent` is `100 == one full core` and may exceed 100 across cores. It is added to the `throttle` command response next to `hostCpuPercent`, letting a client attribute and surface high CPU to FerretDB regardless of core count. Covered by a new `TestProcSelfCPU` (monotonic process-jiffies read; safe no-op where `/proc/self/stat` is unreadable) and the updated `throttleStatus` tests by @xet7. Thanks to xet7.

### Other Changes 🤖

- De-brand the source code: FerretDB v1 (SQLite) is a general-purpose MongoDB 7 replacement usable by any MongoDB-wire client (e.g. Meteor 3 based software), not one specific application. Removed every "wekan" name from all `.go` files — the custom throttle command and its identifiers were renamed to the general `throttle` (`MsgThrottle`, `throttle{Set,Active,Apply,Status}`, files `throttle*.go`), and fork comments across the SQLite backend, handler, types and their tests were reworded to describe the general scenario (a Meteor 3 poll-and-diff workload, a MongoDB → FerretDB migration, the hottest `{field: value}` query, …). The fork's real distribution identity (repo URL, image names) is unchanged by @xet7. Thanks to xet7.
- Documentation: reconcile the `supported-commands` API reference with the fork's true state — verified operator-by-operator against the source of truth (`internal/handler/common/aggregations` `Operators`/`unsupportedOperators`/`Stages`/`unsupportedStages`/`Accumulators` maps and `internal/handler/commands.go`). Marked the fork-added aggregation operators/stages and the `replSetInitiate`/`replSetGetStatus`/`replSetGetConfig`/`currentOp` commands supported, downgraded registered compat-no-op session/transaction commands to ⚠️, and documented the `throttle` extension command by @xet7. Thanks to xet7.
- Documentation: convert the docs website from Docusaurus to a self-contained **static site** so it can be published as-is by GitHub Pages (no Docusaurus/Node/build server). The docs stay as plain Markdown in `docs/` and a small dependency-free generator (`docs/build.py`) renders one `.html` next to each `.md`, plus `index.html`, `style.css`, a navigation sidebar and `.nojekyll`. Removed the old `website/` (Docusaurus config, `src`, `static`, `blog`, `versioned_docs`, the render container) and repointed the `docs`/`docs-dev` Task targets, `docker-compose.dev.yml`, ignore files, `CODEOWNERS` and the release checklist at the new `docs/`. No rendered HTML is committed: the docs stay as Markdown and are rendered on demand — `python3 docs/build.py --serve` previews the site locally in memory (writes nothing), and `.github/workflows/pages.yml` renders and deploys it to GitHub Pages at push time (Settings -> Pages -> Source: GitHub Actions) so the HTML only ever exists in the deployed artifact by @xet7. Thanks to xet7.

## [v1.33.0](https://github.com/wekan/FerretDB/releases/tag/v1.33.0) (2026-07-19)

### New Features 🎉

- OpLog: make "run with an OpLog" the out-of-the-box behaviour so Meteor/WeKan can tail changes instead of poll-and-diff (wekan/wekan#6480, wekan/wekan#6481). With FerretDB there is no MongoDB replica-set OpLog, so Meteor observed every live query by re-running it on a timer, which pinned FerretDB above 100–390% CPU on busy boards. FerretDB v1 already wrote correctly-shaped `local.oplog.rs` entries and served tailable/`awaitData` cursors, but the OpLog was opt-in and manual (the capped collection had to be created by hand) and the replica-set handshake was incomplete, so WeKan defaulted to polling. This release closes the gap: (1) `ensureOplog` (`internal/handler/handler.go`) auto-creates the capped `local.oplog.rs` (128 MiB) at startup — and on `replSetInitiate` — whenever a replica-set name is configured (`FERRETDB_REPL_SET_NAME`), best-effort so a failure never blocks startup; (2) `hello`/`isMaster` now advertise the full single-node-primary identity (`me`, `primary`, `secondary:false`, `setVersion`) in addition to `setName`/`hosts`, which the MongoDB drivers' topology monitor (SDAM) requires before it will accept the server as the replica-set PRIMARY and open the OpLog connection; and (3) new `replSetGetStatus` and `replSetGetConfig` commands return a valid single-member status/config for `rs.status()`/`rs.conf()` and driver/tooling probes. FerretDB v1 presents a single-node, always-primary replica set of one — no real multi-node replication or election. Covered by `internal/handler/msg_replset_test.go` (positive + negative: hello RS fields present only when a set is configured, host normalisation, `replSetGetStatus`/`replSetGetConfig` primary docs, the not-a-replica-set error, and `ensureOplog` as a no-op without a set name) by @xet7. Thanks to uusijani, Nissulya and xet7.

### Fixed 🐛

- SQLite backend: cut FerretDB CPU and latency under WeKan by tuning the SQLite connection pragmas (wekan/wekan#6480). Users reported FerretDB sitting above 100% CPU with everything after the login screen extremely slow even on WeKan v10.02, after the earlier `busy_timeout`, filter-pushdown and connection-pool fixes. `setDefaultValues` (`internal/backends/sqlite/metadata/pool/uri.go`) now also applies these connection pragmas — as DEFAULTS, so an operator-supplied `_pragma` of the same name still wins: `synchronous(normal)`, which is crash-safe under WAL (no corruption; at worst the last committed transaction is lost on power loss) and removes an fsync per commit, the single biggest write-path win; `cache_size(-65536)` (64 MiB page cache per connection) and `mmap_size(268435456)` (256 MiB memory-mapped I/O), which keep WeKan's hot pages resident in RAM so the repeated reads Meteor's poll-and-diff issues stop hitting the disk and burning CPU (and shorten lock holds, reducing SQLITE_BUSY); and `temp_store(memory)` so sorts and temporary indexes stay in RAM. The `parseURI` table tests (`uri_test.go`, refactored around a shared `defaultPragmas` constant) and `TestDefaults` (`pool_test.go`) assert the applied `PRAGMA` values against a real database, and a new `TestSetDefaultValues` adds negative tests proving an operator-supplied pragma is never duplicated by a default by @xet7. Thanks to uusijani and xet7.

### Other Changes 🤖

- Documentation: expanded `ROADMAP.md` from a v1-vs-v2 compatibility matrix into a full reference for running WeKan on this fork. Added, in order: an introduction to what the fork does; where FerretDB info is visible inside WeKan (Admin Panel → Info Version-page rows — FerretDB version/commit, storage engine, Oplog enabled, Reactivity mode/order, DDP transport — plus Admin Panel → Problems → Speed/Tests and the `slow query` WARN in the server log); the complete `ferretdb` CLI options and their `FERRETDB_*` env vars; the SQLite pragma defaults and fork-specific settings; the full list of features and fixes added AFTER xet7 forked from upstream v1.24.2 (OpLog/replica-set handshake, SQLite pragmas + pool sizing + filter pushdown, slow-query logging, crash/migration robustness, aggregation/operator build-out, index options, session/transaction commands, telemetry lockdown, release tooling); and what upstream FerretDB v1.24.2 already provided before the fork. The existing compatibility matrix is kept as the detailed reference by @xet7. Thanks to xet7.
- Log slow SQLite statements at WARN (wekan/wekan#6480). FerretDB already timed every statement but only logged it at DEBUG, so a pathologically slow query left no trace in ordinary logs — exactly the "100% CPU, everything slow, nothing in the logs" situation from #6480. `internal/util/fsql` now emits a `slow query: <statement>` WARN line, carrying the elapsed time and the threshold, for any statement (in both `db.go` and `tx.go`, plain and in-transaction) at or above a threshold. The threshold defaults to 1s and is tunable with the `FERRETDB_SLOW_QUERY_THRESHOLD` environment variable (a Go duration such as `500ms` or `2s`; a value of `0` or less disables slow-query logging), so a performance problem that FerretDB cannot remediate automatically becomes an actionable, self-describing log line. Covered by `internal/util/fsql/slow_test.go`: threshold parsing (empty/valid/invalid/zero/negative) and that `logSlow` fires only at or above the threshold, is disabled at `<=0`, and does not panic on a nil logger by @xet7. Thanks to uusijani and xet7.

## [v1.32.0](https://github.com/wekan/FerretDB/releases/tag/v1.32.0) (2026-07-18)

### Fixed 🐛

- SQLite backend: raise the default `busy_timeout` from 10s to 30s (wekan/wekan#6480). Under a heavy concurrent write load — e.g. a large WeKan 6.09 → v1 migration inserting hundreds of thousands of cards/activities while users log in — a login's `UPDATE` (WeKan's `login` method → collection2 `updateDocument` → the SQLite backend `UpdateAll`, which wraps its writes in `InTransaction`/`BeginTx`) could not acquire the single SQLite write lock within 10s and failed with `SQLITE_BUSY` ("database is locked (5)"), so **Sign In did nothing** and the same error appeared in the log/login screen. The error code is plain `SQLITE_BUSY (5)`, not an un-retryable snapshot conflict, so the busy handler simply ran out of time; FerretDB deliberately relies on `busy_timeout` rather than explicit retry loops (see `internal/backends/sqlite/sqlite.go`), so it is now given more room (30s) to let a contended write through instead of aborting. An operator-supplied `busy_timeout` `_pragma` still wins, and `SetMaxOpenConns(0)` (unlimited) means the longer wait cannot starve the connection pool. Docs (`website/docs/configuration/flags.md`) and the tests — the `parseURI` table tests (`uri_test.go`) and the applied-`PRAGMA busy_timeout` assertion in `TestDefaults` (`pool_test.go`) — updated to match by @xet7. Thanks to uusijani and xet7.

### Other Changes 🤖

- `build.sh`: add a "Release FerretDB" menu option (option 15, also `./build.sh release-ferretdb`). It first asks whether the newest version was added to `CHANGELOG.md` and, if not, exits with a reminder to update it; otherwise it reads the new version straight from the top of `CHANGELOG.md` (the first `## [vX.Y.Z]` heading — no version prompt) and then commits everything, tags it with that version and pushes the branch and the tag — `git add --all` → `git commit -m "vX.Y.Z"` → `git push` → `git tag -a "vX.Y.Z"` → `git push origin "vX.Y.Z"` → `git push` — so cutting a release is a single guided menu step by @xet7. Thanks to xet7.

## [v1.31.0](https://github.com/wekan/FerretDB/releases/tag/v1.31.0) (2026-07-17)

### Fixed 🐛

- SQLite backend: `collectionCreate` now ADOPTS an orphaned physical table instead of crashing on it (wekan/wekan#6476). The table name is a deterministic hash of the collection name, and the collision check only looked at the IN-MEMORY metadata, so a table could exist on disk while its metadata row was gone — an orphan left by an interrupted MongoDB→FerretDB migration or a crash. `collectionCreate` then ran a plain `CREATE TABLE` (and `CREATE UNIQUE INDEX`) that failed with `table "<db>.<coll>_<hash>" already exists`, and on the index failure it rolled back and DROPPED the orphan (losing its data). Because this path runs from an upsert (`msg_update.go` `updateDocument` → `CreateCollection`), the error surfaced as an *unhandledRejection* in WeKan's SyncedCron, which exited the process — systemd then crash-looped WeKan (restart counter climbing to 99) so **its web port never stayed open** ("Wekan starts but doesn't open a listening port"). Both the table and its index are now created with `IF NOT EXISTS`, so an orphan is re-adopted (same collection, same deterministic table) and its metadata re-registered — startup self-heals instead of crashing by @xet7. Thanks to uusijani, a1bert01 and xet7.

- SQLite backend: push `$in` and `$regex` field filters down to SQLite, not just scalar equality (wekan/wekan#6467, wekan/wekan#6468 follow-up). WeKan's sidebar "Filter by label" (`{labelIds: {$in: [...]}}`) and "Filter by card title" (`{title: {$regex: text, $options: "i"}}`) were not pushed down, so every such filter did `SELECT _ferretdb_sjson FROM <table>` over the WHOLE collection and decoded + regex-matched every row's sjson in Go — minutes on a 53k-card board. `$in` now emits `expr IN (?, …)` (keeping the array-containment arm for non-`_id` fields, since Mongo `$in` also matches an array element), and a **literal** `$regex` emits `expr LIKE ?` so SQLite prunes non-matching rows itself. Superset semantics are preserved (the in-Go filter stays authoritative): `$in` is pushed only when EVERY element is a pushdown-safe string/ObjectID (dropping one would make `IN` a subset), and `$regex` only for a plain ASCII literal with no metacharacters/`LIKE` wildcards and no `x` option — because SQLite's `LIKE` folds case for ASCII only, a non-ASCII literal could MISS a case-insensitive match and drop a card, so those stay in Go. Ranges (`$gt`/`$lte`/…, whose JSON-text ordering is wrong for numbers/dates), `$ne` and non-literal/`$options:"x"` regexes are deliberately NOT pushed by @xet7. Thanks to xet7.

- SQLite backend: push numeric/date RANGE filters (`$gt`/`$gte`/`$lt`/`$lte`) down to SQLite (wekan/wekan#6467 follow-up; WeKan's "Filter by date"). These were the last common WeKan filter still full-scanning + decoding every card's sjson in Go. Ranges are pushed with the `->>` (SQL-value) accessor instead of `->` (JSON text): `->` compared lexically (`"10" < "9"`), which is why range was not pushed before, but `->>` extracts the value NUMERICALLY. sjson stores int32/int64, doubles and dates all as JSON numbers (a date as its Unix-millis), so `_ferretdb_sjson->>"dueAt" <= ?` with a millis bound is a correct, index-shaped comparison; `{$gte: A, $lte: B}` (WeKan's week filters) emits both arms ANDed. Superset semantics hold (the Go filter stays authoritative): a null/missing/string field yields `NULL`/non-numeric and is pruned — matching Mongo's type-bracketed `$lt`/`$gt` — and only NUMBER/DATE bounds are pushed (string ranges, with collation/serialization subtleties, stay in Go). Verified end-to-end against real storage (`TestQueryRangePushdownDates`): an in-range date is returned while later/null/missing dates are pruned by @xet7. Thanks to xet7.

### Other Changes 🤖

- Add an end-to-end Go test for the date range pushdown (`internal/backends/sqlite/collection_test.go`, `TestQueryRangePushdownDates`): it inserts documents with past/future/null/missing `dueAt`, then asserts the backend `Query` (which applies only the pushed WHERE) returns the in-range card and prunes the rest, and that `Explain` reports `FilterPushdown`. This proves `->>` reads sjson's millis-encoded date and compares it numerically — the assumption the range pushdown rests on by @xet7. Thanks to xet7.

- Add Go table tests, with negative cases, for the `$in`/`$regex` pushdown (`internal/backends/sqlite/query_test.go`): `$in` on `_id` (plain `IN`) and on a non-`_id` array field (`IN` + array arm), a literal `$regex` (incl. one with a space) as `LIKE`, and the negatives that must stay in Go — empty/`unsafe-element`/`unsafe-string` `$in`, metacharacter/non-ASCII/`x`-option `$regex`, and a `$lte` range. `pushdownSafeLiteralSubstring` gates the regex case (non-empty ASCII, no regex metacharacters, no `LIKE` wildcards, pushdown-safe). `go build`, `go vet` and the full `internal/backends/sqlite/...` suites pass with Go 1.25.11 by @xet7. Thanks to xet7.

- Add a Go regression test for the orphaned-table adoption (`internal/backends/sqlite/metadata/registry_test.go`, `TestCollectionCreateAdoptsOrphanTable`, wekan/wekan#6476): it creates a collection, orphans it (drops the metadata row and forgets it in memory while leaving the physical table + its `_id` index on disk), then asserts `CollectionCreate` succeeds by re-adopting the SAME deterministic table and that the collection is usable (insert round-trips) — where before it errored `table … already exists` and dropped the data. `go build`, `go vet` and the full `internal/backends/sqlite/...` suites pass with Go 1.25.11 by @xet7. Thanks to xet7.

## [v1.30.0](https://github.com/wekan/FerretDB/releases/tag/v1.30.0) (2026-07-17)

### Fixed 🐛

- SQLite backend: stop the connection pool from starving under WeKan's cursor load (wekan/wekan#6467, wekan/wekan#6469). The v1.28.0 CPU fix capped BOTH `MaxIdleConns` and `MaxOpenConns` at `2×GOMAXPROCS` (min 4, max 16). That was wrong for `MaxOpenConns`: Meteor keeps a server-side `find` cursor open between `getMore` round-trips, and in FerretDB each open cursor PINS one pooled connection for its entire lifetime. So a handful of parked Meteor cursors exhausted a 16-connection pool, and every other query — login-token lookups, board loads — then blocked waiting for a free connection. Operators saw boards take *minutes* to load and logins fail with *"Must be logged in"* even though CPU was back to normal (the #6468 pushdown had fixed that). `MaxOpenConns` is now left UNLIMITED so connection checkout never starves; SQLite still serialises writers itself, and the anti-thrash benefit is preserved by keeping only a small set of connections WARM via `MaxIdleConns` (still `2×GOMAXPROCS`, min 4, max 16) — which, together with the #6468 filter pushdown that turned WeKan's whole-collection scans into indexed lookups, is what actually keeps the pure-Go SQLite (modernc) allocator/WAL mutexes and the Go GC from thrashing. The in-memory backend is unchanged (still pinned to a single connection, as each in-memory connection is its own database) by @xet7. Thanks to xet7.

### Other Changes 🤖

- Add Go tests, with negative cases, for the connection-pool limits (`internal/backends/sqlite/metadata/pool/opendb_test.go`). The pool sizing was extracted into `idleConnLimit(gomaxprocs)` and `configurePool(db, memory)` so it is unit-testable. `TestIdleConnLimit` pins the warm-pool sizing (proportional to `GOMAXPROCS`, floor 4, cap 16, and — negative cases — a non-positive `GOMAXPROCS` never yields less than 4, which would deadlock every query). `TestConfigurePoolDoesNotStarveCheckout` is the #6467/#6469 regression guard: it asserts `MaxOpenConnections == 0` (unlimited) and, behaviourally, checks out 32 connections simultaneously (double the old cap) and requires every checkout to succeed — with the regressed cap of 16 the 17th would block until the deadline. `TestConfigurePoolMemoryIsSingleConn` keeps the in-memory single-connection contract. Verified with Go 1.25.11: `go build ./internal/...` and `go vet ./internal/backends/sqlite/...` are clean and the full `internal/backends/sqlite/metadata/pool` suite passes by @xet7. Thanks to xet7.

## [v1.29.0](https://github.com/wekan/FerretDB/releases/tag/v1.29.0) (2026-07-17)

### New Features 🎉

- Accept documents with literal dotted field names (`{"foo.bar": "baz"}`), like MongoDB 3.6+ (wekan/wekan#6473). `Document.ValidateData` rejected every document containing a `.` in any field key at any depth (*"invalid key: … (key must not contain '.' sign)"*), so during WeKan's MongoDB → FerretDB migration every such document — importers, CollectionFS-era metadata, third-party tools can all produce them — failed to insert and, because per-item migration errors are deliberately non-fatal, simply went missing. Dotted keys are now stored and round-tripped literally with MongoDB's own semantics: query and update paths still interpret `.` as a path separator, so a literal dotted key is not addressable by path (exactly as in MongoDB), and the other key rules (`$` prefix, duplicate keys, invalid UTF-8) still reject. Verified end-to-end against a live FerretDB on the SQLite backend with the mongodb driver: top-level and nested dotted keys insert and round-trip, `$set` of a subdocument containing a dotted key works, a dotted-path query does NOT match the literal key, and `$`-prefixed keys are still rejected by @xet7. Thanks to mueschel and xet7.

### Other Changes 🤖

- Update the document validation tests for the dotted-key change (wekan/wekan#6473): `internal/types/document_validation_test.go` now pins that top-level, nested and array-embedded dotted keys are VALID (with negative cases proving `$`-prefixed dotted keys and duplicate dotted keys still reject), and the `Insert`/`Update` dotted-key diff cases in `integration/diff_05_document_validation_test.go` — which documented the old rejection as a difference from MongoDB — are replaced by a `DottedKeysAccepted` group asserting both databases now behave the same: insert + literal round-trip, nested `$set`, and the dotted-path-query-does-not-match-literal-key negative case. `go build ./cmd/... ./internal/...`, `go vet`, and the `internal/types`, `internal/backends/sqlite/...` and `internal/handler/common` test suites pass by @xet7. Thanks to xet7.

- Add Go table tests, with negative cases, for the `$elemMatch` document/field form (`internal/handler/common/filter_elemmatch_test.go`) — the v1.27.0 fix that un-broke WeKan's board access check on the SQLite backend. Pins: the motivating query `{members: {$elemMatch: {userId: X, isActive: true}}}` matches only when the WHOLE sub-query holds on the SAME array element (satisfying it across two different elements must NOT match), single-field and nested-operator field forms, the operator form (`{$gt: value}`) unchanged, non-array/missing fields and non-document elements never match, and the error cases (`$elemMatch` needs an object; `$text` rejected; `$or` not implemented). Thanks to xet7.

## [v1.28.0](https://github.com/wekan/FerretDB/releases/tag/v1.28.0) (2026-07-16)

### New Features 🎉

- SQLite backend: push top-level string/ObjectID equality filters down to SQLite as WHERE clauses (wekan/wekan#6467, wekan/wekan#6468). Previously only a bare `{_id: X}` filter was pushed down, so essentially every real query — e.g. WeKan's `{boardId: X}` on 53k cards — did `SELECT _ferretdb_sjson FROM <table>` over the WHOLE collection and decoded every row's sjson in Go, on every Meteor poll. The WHERE expressions are built exactly like the expression indexes that `Registry.indexesCreate` creates (`_ferretdb_sjson->"field"`), so `_id` lookups now use the unique `_id` index and Mongo-level secondary indexes accelerate their fields. Superset semantics are preserved (the in-Go filter stays authoritative): array containment matches are kept via an index-friendly range arm, and string values whose Go-JSON and SQLite serializations could differ (`<`, `>`, `&`, control characters, U+2028/U+2029) are not pushed down by @xet7 in https://github.com/wekan/FerretDB/commit/ec485d075fd7f98f8cb97732c6379b3ead9fa436 . Thanks to xet7.
- SQLite backend: cap the per-database connection pool at `2×GOMAXPROCS` (min 4, max 16) instead of 100/100. Meteor opens ~100 sockets, and letting them all run concurrent SQLite scans thrashed the pure-Go SQLite (modernc) allocator/WAL mutexes and the Go GC — a reported 821k futex + 530k nanosleep syscalls per 30 s and 250–400% CPU with 1–2 real users (wekan/wekan#6467). Queueing excess queries in database/sql is far cheaper by @xet7 in https://github.com/wekan/FerretDB/commit/ec485d075fd7f98f8cb97732c6379b3ead9fa436 . Thanks to xet7.
- SQLite backend: `InsertAll` no longer takes the registry's GLOBAL write lock when the collection already exists — `CollectionCreate` write-locked the whole registry even as a no-op, so every small Meteor write (sessions, activities, login tokens) stalled all concurrent readers (wekan/wekan#6467) by @xet7 in https://github.com/wekan/FerretDB/commit/ec485d075fd7f98f8cb97732c6379b3ead9fa436 . Thanks to xet7.

### Other Changes 🤖

- Add Go table tests, with negative cases, for the SQLite filter pushdown (`internal/backends/sqlite/query_test.go`): `TestPushdownSafeString` pins which strings are pushdown-safe (Go-JSON and SQLite `->` must serialize them byte-identically — `<`, `>`, `&`, control characters and U+2028/U+2029 are not), and `TestPrepareWhereClause` pins the exact WHERE clauses and args for `_id` (plain equality, matching the unique `_id` expression index) and top-level equality filters including the array-containment range arm and compound filters, plus negative cases proving dotted paths, `$`-operators, non-string values and unsafe strings stay with the in-Go filter. Verified with Go 1.25.11: `go build ./cmd/... ./internal/...` and `go vet ./internal/backends/...` are clean, and the full `internal/backends/sqlite/...` test suites (sqlite, metadata, pool) pass with the pushdown/pool/lock changes in place by @xet7 in https://github.com/wekan/FerretDB/commit/64d70a0e21f498978b4ba79b84da5f7f8b89f561 . Thanks to xet7.
- Integration test setup: stop flooding the test output with endless `traces export: Post "http://127.0.0.1:4318/v1/traces": connection refused` lines when no OTel collector is running. The OTel trace exporter is optional tooling (FerretDB's task runner starts a collector in Docker; `build.sh` options 4–6 do not), but `integration/setup/startup.go` created it unconditionally and it retried forever. The setup now probes 127.0.0.1:4318 once with a 1 s TCP dial and skips the exporter with a single log line when nothing is listening; with a collector present, tracing works exactly as before by @xet7 in https://github.com/wekan/FerretDB/commit/8ca41b0a239e390fffeacc71c0336b1ad076dcb2 . Thanks to xet7.
- Integration test setup: `TestOtelComment` passes also without an OTel collector. Skipping the exporter (previous entry) left Go's global NO-OP tracer provider in place, whose spans carry all-zero trace/span IDs — and `TestOtelComment`, which builds a query comment from the span context, failed with *"invalid span context"*. When no collector is listening, the setup now installs a real SDK tracer provider WITHOUT an exporter (logged as `traces are recorded but not exported`): spans get valid trace/span IDs, nothing is sent anywhere, nothing retries. Verified with build.sh's own flags (`-target-backend=ferretdb-sqlite -target-tls`, no collector): `TestOtelComment` passes. `go.opentelemetry.io/otel/sdk` becomes a direct dependency of the integration module (it was already in the module graph, no version changes) by @xet7 in https://github.com/wekan/FerretDB/commit/98e3a3cc69a0cc93168425a2c386f6f7625e9094 . Thanks to xet7.

## [v1.27.0](https://github.com/wekan/FerretDB/releases/tag/v1.27.0) (2026-07-12)

### New Features 🎉

- Implement the document/field form of the `$elemMatch` query operator (`{arr: {$elemMatch: {field: value, ...}}}`): match array elements that are documents satisfying the WHOLE sub-query on the SAME element. Previously only the operator form (`{arr: {$elemMatch: {$gt: value}}}`) worked — a multi-field field-form expression was rejected with `unknown operator: <field>` (`BadValue`), and a single field fell through to operator parsing and failed the same way. This broke common queries such as WeKan's board access check `{members: {$elemMatch: {userId: X, isActive: true}}}`: on the SQLite backend the board list returned no boards and private boards could not be opened (they worked on MongoDB), because the query was rejected before it ever looked at the data. `filterFieldExprElemMatch` now detects the field form (any non-`$` key) and matches each document array element with `FilterDocument`, leaving the operator form unchanged by @xet7 in https://github.com/wekan/FerretDB/commit/ad4cc23a5c6a0d41bfd16e2c0a8515fbd3ce3bde . Thanks to xet7.

## [v1.26.0](https://github.com/wekan/FerretDB/releases/tag/v1.26.0) (2026-07-11)

### Other Changes 🤖

- Disable telemetry by default and reduce log noise for normal operation. The `--telemetry` flag now defaults to `disable` (was `undecided`, which would otherwise begin reporting to beacon.ferretdb.com after a delay), and the telemetry reporter loop is not started at all, so there is no phone-home and no periodic report/ping overhead. The default log level is now `error` (was `info`) for non-debug builds, so routine activity — listening, per-connection and per-command info — no longer produces log noise; raise it with `--log-level=warn|info|debug` only when diagnosing a problem by @xet7. Thanks to xet7.
- Update the Go toolchain from 1.25.0 to 1.25.11 so the released FerretDB binaries (and the Docker image) are compiled with a patched Go standard library. Quay.io's security scanner flagged 37 fixable `stdlib` advisories against the FerretDB binary bundled into the WeKan image (GO-2026-4601/4602/4603, GO-2026-4864/4865/4869/4870, GO-2026-4946/4947, GO-2026-5037/5038/5039 and others), all fixed in Go ≤ 1.25.11. Bumped the pin in `build.sh` (`GO_VERSION`), `.github/workflows/release-all.yml` (`GO_VERSION`), `Dockerfile` (`golang:1.25.11`) and the `go` directive in `go.mod`, so every build path — the local/CI `build.sh` cross-compile and the `docker.yml` image build — produces a binary with the patched stdlib by @xet7. Thanks to xet7.
- Attach each platform's FerretDB binary to the GitHub Release as an INDIVIDUAL asset (`ferretdb-<arch>` / `ferretdb-<arch>.exe`) instead of packing them all into a single `ferretdb.zip`. `build.sh` now cross-compiles into `./dist/` (menu options 11/12 and `./build.sh dist[-seq|-par]`, replacing the old `zip*` commands), `release-all.yml` uploads every `dist/ferretdb-*` asset separately, and `docker.yml` / `Dockerfile.release` download only the Linux `ferretdb-<arch>` assets they need. Every consumer (the WeKan `release-all.yml` bundle jobs, `docker-compose.yml`, the Sandstorm `build-deps.sh`) now downloads only the one binary for the platform it targets, e.g. `https://github.com/wekan/FerretDB/releases/latest/download/ferretdb-amd64`, rather than fetching and unzipping the whole multi-platform archive by @xet7. Thanks to xet7.
- Publish the FerretDB Docker image for every architecture that `ferretdb.zip` ships. The image build was QEMU-emulating the Go toolchain per target, which limited it to five arches (amd64, arm64, ppc64le, s390x, riscv64). Because FerretDB is pure Go with CGO disabled and the final image is `FROM scratch`, the build stage now runs natively on the build platform and cross-compiles (`GOOS`/`GOARCH`/`GOARM` taken from buildx's `TARGET*` args), so buildx emits every Linux architecture in the zip — `linux/amd64`, `linux/arm64`, `linux/arm/v7` (armhf), `linux/arm/v5` (armel), `linux/386` (i386), `linux/ppc64le`, `linux/s390x`, `linux/riscv64`, `linux/loong64` — without emulating the compiler by @xet7 in https://github.com/wekan/FerretDB/commit/fc316435821ec2c4fde962e29ec0099604ccc88b . Thanks to xet7.
- Split Docker publishing into a separate `docker.yml` workflow and remove the Docker job from `release-all.yml`. `docker.yml` builds the multi-arch image from the PREBUILT binaries in the newest (or a chosen) GitHub Release's `ferretdb.zip` — no recompilation and no QEMU — deriving the platform list from the Linux binaries actually present in the release and pushing `:<version>` and `:latest` to Docker Hub, Quay.io and GHCR (the same `DOCKERHUB_AUTH` / `QUAY_AUTH` / `GHCR_AUTH` secrets). Adds `Dockerfile.release`, which selects the prebuilt binary matching the target platform into a `FROM scratch` image, plus a per-Dockerfile `Dockerfile.release.dockerignore` so it does not disturb the source build's context. `release-all.yml` now only builds `ferretdb.zip` and publishes the Release by @xet7 in https://github.com/wekan/FerretDB/commit/1c6de77071b912759f0746c93d9e2de832c28fd7 . Thanks to xet7.
- Build the GitHub Release notes in `release-all.yml` from three parts: a fixed header line (`FerretDB v1 (SQLite) multi-platform binaries — ferretdb.zip. Built by release-all.yml from the wekan/FerretDB fork.`), then a `Platforms: ...` line listing every architecture present in `ferretdb.zip` (read from its `ferretdb/<arch>/` entries, in `build.sh`'s canonical order with any extras appended), then the `CHANGELOG.md` `## [<version>]` section for the release. `ferretdb.zip` is built before the notes are composed so the platform list reflects exactly what shipped by @xet7 in https://github.com/wekan/FerretDB/commit/549edcc62b00875e6b6681373efb61e6815462fd . Thanks to xet7.
- Harden `docker.yml`: push to Docker Hub, Quay.io and GHCR in separate `buildx` calls so one registry's failure (for example a Quay robot account that only has Read permission, which lets `docker login` succeed but returns 401 on the blob push) no longer aborts the pushes to the other registries; every push is reported in its own log group and the job still fails at the end if any of them failed, but the registries that succeeded are published. Also drop the non-Linux binaries (`win*`, `mac-*`, `freebsd-*`) and `README.md` from the extracted release before building so the Docker build context contains only the Linux binaries that are actually used (down from ~833 MB) by @xet7 in https://github.com/wekan/FerretDB/commit/252a10996bbf4e1bb3731341d61fd412d3406e72 . Thanks to xet7.
- Add a `build.sh` menu option 14 (and `./build.sh docker-release [version]`) that triggers the `docker.yml` workflow — building the multi-arch image from a release's prebuilt binaries and pushing to Docker Hub, Quay.io and GHCR — alongside the existing option 13 (`release-all.yml`). Both share a `trigger_workflow` helper that pushes the current branch and runs the workflow with `gh` by @xet7 in https://github.com/wekan/FerretDB/commit/a570a69626cd6faf4775bc8ea72b84469aed4763 . Thanks to xet7.

## [v1.25.0](https://github.com/wekan/FerretDB/releases/tag/v1.25.0) (2026-07-10)

### New Features 🎉

- Implement the `replSetInitiate` command as a compatibility no-op so that tools and drivers that bootstrap a replica set do not hard-fail: the command is accepted with or without a configuration document (`{replSetInitiate: 1}` or `{replSetInitiate: {_id: "rs0", members: [...]}}`) and returns `{ok: 1}`, echoing back the configuration `_id` (replica set name) when one is supplied. IMPORTANT: this does NOT set up real replication — FerretDB v1's oplog is tailing-only and must still be configured manually by creating a capped `local.oplog.rs` collection and setting the `FERRETDB_REPL_SET_NAME` environment variable; the command creates no oplog, elects no primary and does not change server topology by @xet7 in https://github.com/wekan/FerretDB/commit/ed98fa8eda6b4fad0a1f8de4ce7d6d7572a14a01 . Thanks to xet7.
- Implement the logical session and transaction command family as compatibility commands so MongoDB drivers (and Meteor) that rely on sessions and retryable writes work against the SQLite backend: `startSession` returns a session record with a freshly generated UUID, and `commitTransaction`, `abortTransaction`, `endSessions`, `refreshSessions`, `killSessions`, `killAllSessions` and `killAllSessionsByPattern` return `{ok: 1}`. The ordinary write commands (`insert`, `update`, `delete`, `findAndModify`) now also accept and ignore the retryable-write / session fields `autocommit`, `startTransaction`, `stmtId` and `stmtIds` in addition to the already-accepted `lsid` and `txnNumber`. IMPORTANT: these transaction commands are NO-OP compatibility commands — FerretDB v1 with the SQLite backend has no real multi-document transactions, every write auto-commits on its own, and the commands provide no atomicity or isolation across operations (`abortTransaction` does not roll back writes that already happened); logical sessions are accepted but carry no server-side state by @xet7 in https://github.com/wekan/FerretDB/commit/c229095a16dc18b840d1cd676c67b0c821bb80ba . Thanks to xet7.
- Track logical sessions in a real server-side session registry (ported and adapted from FerretDB v2's `internal/handler/session` package) instead of treating the session commands as pure no-ops: the handler now owns a `session.Registry` that creates and looks up sessions by `lsid`, groups them per user, records their created and last-used times, marks sessions as ended and prunes ended/expired sessions after the 30-minute `LogicalSessionTimeoutMinutes`. `startSession` registers a fresh session, `endSessions` marks the referenced sessions ended, `refreshSessions` bumps their last-used time (creating them implicitly if needed), and `killSessions`, `killAllSessions` and `killAllSessionsByPattern` remove the referenced sessions from the registry — all still returning `{ok: 1}`. The v2 cursor-association tracking is intentionally omitted because v1's cursor registry differs, so the port keeps the session lifecycle only. IMPORTANT: this only tracks session bookkeeping — multi-document transactions remain NO-OP compatibility commands, as FerretDB v1 with the SQLite backend auto-commits every write and provides no atomicity or isolation by @xet7 in https://github.com/wekan/FerretDB/commit/166770d28c574e0a772bf379a75710ed00c0294c . Thanks to xet7.
- Implement the `$setWindowFields` aggregation stage together with the window operators `$rank`, `$denseRank`, `$documentNumber` and `$shift` (rank/position, requiring `sortBy`) and the window accumulators `$sum`, `$avg`, `$min`, `$max`, `$count`, `$push`, `$first`, `$last`, `$stdDevPop` and `$stdDevSamp` (over the default full-partition window or an explicit `window: {documents: [lower, upper]}` with integer offsets and the `"unbounded"`/`"current"` keywords). The window operators `$derivative`, `$integral`, `$expMovingAvg`, `$covariancePop`, `$covarianceSamp`, `$linearFill`, `$locf`, `$minN`/`$maxN` and `range` windows are deferred and return a clear not-implemented error by @xet7 in https://github.com/wekan/FerretDB/commit/540de307697b74ed6f6dcb1ae0bffb499d039081 . Thanks to xet7.
- Implement the `$slice`, `$sort` and `$position` modifiers for the `$push` update operator (used by WeKan) by @xet7. Thanks to xet7.
- Implement the `$eq`, `$ne`, `$or`, `$ifNull`, `$anyElementTrue`, `$objectToArray` and `$map` aggregation expression operators used by WeKan by @xet7. Thanks to xet7.
- Implement the `$cmp`, `$gt`, `$gte`, `$lt`, `$lte`, `$and`, `$not`, `$cond`, `$switch` and `$allElementsTrue` aggregation expression operators by @xet7. Thanks to xet7.
- Implement the arithmetic aggregation expression operators `$add`, `$subtract`, `$multiply`, `$divide`, `$mod`, `$abs`, `$ceil`, `$floor`, `$trunc`, `$round`, `$pow`, `$sqrt`, `$exp`, `$ln`, `$log`, `$max`, `$min` and `$avg` by @xet7. Thanks to xet7.
- Implement the trigonometric, hyperbolic, angle-conversion and `$log10` aggregation expression operators `$sin`, `$cos`, `$tan`, `$asin`, `$acos`, `$atan`, `$atan2`, `$sinh`, `$cosh`, `$tanh`, `$asinh`, `$acosh`, `$atanh`, `$degreesToRadians`, `$radiansToDegrees` and `$log10` by @xet7 in https://github.com/wekan/FerretDB/commit/62a683ebcd2cb7b657fa66bdd41fe9640e57d7bf . Thanks to xet7.
- Implement the `$bsonSize` aggregation expression operator, which returns the size in bytes of the BSON encoding of a document (null for a null argument) by @xet7 in https://github.com/wekan/FerretDB/commit/84d798e69bcce8e355305d573a09a8b19df405b1 . Thanks to xet7.
- Implement the string aggregation expression operators `$concat`, `$toUpper`, `$toLower`, `$strLenCP`, `$strLenBytes`, `$strcasecmp`, `$substr`, `$substrCP`, `$substrBytes`, `$split`, `$trim`, `$ltrim`, `$rtrim`, `$indexOfCP`, `$indexOfBytes`, `$replaceOne`, `$replaceAll` and `$regexMatch` by @xet7. Thanks to xet7.
- Implement the array aggregation expression operators `$size`, `$arrayElemAt`, `$concatArrays`, `$isArray`, `$in`, `$reverseArray`, `$slice`, `$range`, `$indexOfArray`, `$arrayToObject`, `$filter`, `$reduce`, `$sortArray`, `$setUnion`, `$setIntersection`, `$setDifference`, `$setEquals`, `$setIsSubset` and `$zip` by @xet7. Thanks to xet7.
- Implement the type-conversion aggregation expression operators `$toString`, `$toInt`, `$toLong`, `$toDouble`, `$toBool`, `$toObjectId`, `$toDate`, `$convert`, `$isNumber`, `$literal`, `$let`, `$getField`, `$setField`, `$unsetField`, `$binarySize` and `$rand` by @xet7. Thanks to xet7.
- Implement the date aggregation expression operators `$year`, `$month`, `$dayOfMonth`, `$hour`, `$minute`, `$second`, `$millisecond`, `$dayOfWeek`, `$dayOfYear`, `$week`, `$isoDayOfWeek`, `$isoWeek`, `$isoWeekYear`, `$dateToString`, `$dateFromString`, `$dateToParts`, `$dateFromParts`, `$dateAdd`, `$dateSubtract`, `$dateDiff` and `$dateTrunc` by @xet7. Thanks to xet7.
- Implement the `$lookup` aggregation stage (basic equality-join form) used by WeKan by @xet7. Thanks to xet7.
- Implement the `$replaceRoot`, `$replaceWith`, `$sortByCount` and `$sample` aggregation stages by @xet7. Thanks to xet7.
- Implement the `$facet` aggregation stage (multi-sub-pipeline) by @xet7. Thanks to xet7.
- Implement the `$unionWith` aggregation stage (with optional sub-pipeline) by @xet7. Thanks to xet7.
- Implement the `$bucket` and `$bucketAuto` aggregation stages (the `$bucketAuto` `granularity` option is not yet supported) by @xet7. Thanks to xet7.
- Implement TTL indexes (`expireAfterSeconds` on createIndexes, reported by listIndexes, with a background reaper that deletes expired documents) by @xet7. Thanks to xet7.
- Implement the `$where` query operator, which evaluates a JavaScript expression or function against each document (with `this` bound to the document) using the embedded pure-Go goja JavaScript engine by @xet7 in https://github.com/wekan/FerretDB/commit/dd4dafe7ff21734a2308fb75691b2c9e330d2d69 . Thanks to xet7.
- Implement the `$function` aggregation expression operator (`{body, args, lang: "js"}`), which runs a user-supplied JavaScript function over the evaluated argument expressions using the embedded pure-Go goja JavaScript engine by @xet7 in https://github.com/wekan/FerretDB/commit/dd4dafe7ff21734a2308fb75691b2c9e330d2d69 . Thanks to xet7.
- Implement text indexes: `createIndexes` now accepts the `"text"` index key value and the `weights`, `default_language`, `language_override` and `textIndexVersion` options, storing them so the index is created and round-tripped through `listIndexes` (weights default to 1 per field). Note that this is a pragmatic implementation for compatibility: no real inverted/full-text index is built by @xet7 in https://github.com/wekan/FerretDB/commit/21ed80281959b7c074c6f12be3003e8557f0bac7 . Thanks to xet7.
- Implement the `$text` query operator with partial, self-contained semantics: it matches the `$search` terms directly against a document's string fields (recursing into sub-documents and arrays) and supports multi-term OR, case-insensitive whole-word matching, `$caseSensitive`, double-quoted phrases and leading `-` negation; `$language` and `$diacriticSensitive` are accepted and ignored. There is no stemming, no relevance scoring and no `$meta: "textScore"` projection by @xet7 in https://github.com/wekan/FerretDB/commit/21ed80281959b7c074c6f12be3003e8557f0bac7 . Thanks to xet7.
- Accept the `hidden`, `collation`, `partialFilterExpression` and `2dsphere` index options on `createIndexes`: `hidden` (bool), `collation` (document) and `partialFilterExpression` (document) are stored and round-tripped through `listIndexes`, and the `"2dsphere"` index key value together with `2dsphereIndexVersion` is accepted and reported (version defaulting to 3). These options are only accepted, stored and reported — FerretDB does not hide indexes from the query planner, does not apply locale-aware collation, does not restrict a partial index to matching documents and does not run geospatial queries. The remaining options (`storageEngine`, `bits`, `min`, `max`, `bucketSize`, `wildcardProjection`) still return not-implemented by @xet7 in https://github.com/wekan/FerretDB/commit/13e8f22896d52ad98c4c5fc2496ce19d068188aa . Thanks to xet7.

### Other Changes 🤖

- Add a `release-all.yml` GitHub Actions workflow that does a full FerretDB v1 release: it builds `ferretdb.zip` for every platform with `build.sh`, publishes a GitHub Release with it at https://github.com/wekan/FerretDB/releases, and builds + pushes a multi-arch FerretDB Docker image (amd64, arm64, ppc64le, s390x, riscv64) from the source Dockerfile to `wekanteam/ferretdb`, `quay.io/wekan/ferretdb` and `ghcr.io/wekan/ferretdb` — using the same `DOCKERHUB_AUTH` / `QUAY_AUTH` / `GHCR_AUTH` base64("user:token") secrets as wekan/wekan by @xet7 in https://github.com/wekan/FerretDB/commit/67262f0a02d94bcbe2a47bd6831b56ed7f3beb2f . `build.sh` gains option 13 / `./build.sh release [version]` to push the branch and trigger that workflow via `gh`, like wekan/wekan's `releases/release-all.sh`. Thanks to xet7.
- Add `build.sh` menu options 11 (**SEQUENTIAL**) and 12 (**PARALLEL**) — and the non-interactive `./build.sh zip` / `zip-seq` / `zip-par` commands — that cross-compile FerretDB v1 (SQLite backend, `CGO_ENABLED=0`, no QEMU) for every platform Go and `modernc.org/sqlite` support into a single `ferretdb.zip` with the layout `ferretdb/<arch>/ferretdb-<arch>` (`.exe` only on Windows, binaries already `chmod +x`) plus `ferretdb/README.md`; targets that do not compile are skipped, so the zip holds exactly what builds. The build was run and all 16 targets compiled: amd64, arm64, armhf, armel, i386, ppc64le, s390x, riscv64, loong64, win64, win-arm64, win32, mac-amd64, mac-arm64, freebsd-amd64, freebsd-arm64. Go's build scratch dir (`GOTMPDIR`) is placed on the repo disk so a parallel build does not fill a small `/tmp` tmpfs, and `.gitignore` ignores the produced `ferretdb.zip` by @xet7 in https://github.com/wekan/FerretDB/commit/05fa6ee1123071c63eee0cbec6a0c777b7eef276 . Thanks to xet7.
- Fix the SQLite backend unit tests after the `modernc.org/sqlite` bump: the embedded SQLite moved from 3.46.0 to 3.53.2, so update the expected `sqlite_version()` / `BackendVersion` (3.46.0 → 3.53.2) and `sqlite_source_id()` in `pool_test.go`, `registry_test.go` and `backend_test.go`, and run `build.sh` unit tests with `-tags=ferretdb_debug` (the tag `task test-unit` uses) so the debug-only assertions pass — e.g. `TestCheckError`, which asserts `debugbuild.Enabled` by @xet7 in https://github.com/wekan/FerretDB/commit/e566dee9b54a8558bc6b50343bdffa51189c0e4e . Thanks to xet7.
- Add an interactive `build.sh` helper for FerretDB v1 (SQLite): a menu-driven (and non-interactive `./build.sh <command>`) script to install dependencies, build the `ferretdb` binary with the SQLite handler, run FerretDB on the SQLite backend, run the in-process SQLite integration tests (with the required `-target-tls` flag), run unit tests, vet, build/run the Docker stack, and clean; it self-installs a local Go 1.25 toolchain under `./.goroot` when `go` is not on `PATH`. Integration tests can be run **sequentially** (`test-seq`, `-p 1 -parallel 1`) or in **parallel** (`test-par [N]` / `TEST_PARALLEL=N`, defaulting to the CPU count) by @xet7 in https://github.com/wekan/FerretDB/commit/adc3473d . Thanks to xet7.
- Add positive and negative integration tests for the `$pullAll` update operator, used by WeKan (already implemented upstream) by @xet7. Thanks to xet7.
- Add `docker-compose.yml` and `Dockerfile` so `docker compose up --build` builds FerretDB v1 (SQLite backend) and runs WeKan against it (no oplog, `METEOR_REACTIVITY_ORDER=polling`, attachments on filesystem); the previous FerretDB development compose is preserved as `docker-compose.dev.yml` by @xet7 in https://github.com/wekan/FerretDB/commit/ed7a4df1 . Thanks to xet7.
- Update all Go dependencies to their latest releases (grpc, protobuf, OpenTelemetry, `golang.org/x/{crypto,net,sys,text}`, `go.mongodb.org/mongo-driver`, testify and procfs) and bump the `go` directive from 1.24 to 1.25 by @xet7 in https://github.com/wekan/FerretDB/commit/7549f63d311e499c3136a9eac9efed874bccbf6a . Thanks to xet7.
- Update the SQLite backend driver `modernc.org/sqlite` v1.32.0 → v1.53.0 (and `modernc.org/libc` v1.55.3 → v1.74.0), which requires Go 1.25 by @xet7 in https://github.com/wekan/FerretDB/commit/7549f63d311e499c3136a9eac9efed874bccbf6a . Thanks to xet7.
- Keep `github.com/FerretDB/wire` pinned at v0.0.8, because newer releases change the internal BSON API (`GetByIndex`, `Sections`, `CheckNaNs`) used by this v1.24.2 codebase by @xet7 in https://github.com/wekan/FerretDB/commit/7549f63d311e499c3136a9eac9efed874bccbf6a . Thanks to xet7.

## [v1.24.2](https://github.com/FerretDB/FerretDB/releases/tag/v1.24.2) (2025-05-27)

## What's Changed

### Fixed Bugs 🐛

- Ignore `bypassEmptyTsReplacement` to simplify migrations by @chilagrow in https://github.com/FerretDB/FerretDB/pull/5163

### Other Changes 🤖

- Bump deps by @chilagrow in https://github.com/FerretDB/FerretDB/pull/5165
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/5184

[All commits](https://github.com/FerretDB/FerretDB/compare/v1.24.1...v1.24.2).

## [v1.24.1](https://github.com/FerretDB/FerretDB/releases/tag/v1.24.1) (2025-05-08)

### Fixed Bugs 🐛

- Fix stats for MySQL backend by @chuangjinglu in https://github.com/FerretDB/FerretDB/pull/4598

### Documentation 📄

- Add Cozystack to README by @tym83 in https://github.com/FerretDB/FerretDB/pull/4563
- Update Mermaid diagrams by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/4582
- Remove old docs and fix linking to the rest by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4654
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4678
- Update URLs for FerretDB v1 by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4677
- Reformat with settings from v2 by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4686

### Other Changes 🤖

- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4564
- Bump Go version by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4599
- Port tools from v2 by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4602
- Add separate CI job for defining Docker tags by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4607
- Update `definedockertag` logic and use it by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4603
- Update handling of all-in-one Docker images by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4608
- `pngcrush` images by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4623
- Add workaround for Trivy failures by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4631
- Bump Go by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4687
- Fix linters for v1 by @AlekSi in https://github.com/FerretDB/FerretDB/pull/5101
- Fix Docker tags for pre-release git tags by @AlekSi in https://github.com/FerretDB/FerretDB/pull/5100
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/5134

### New Contributors

- @tym83 made their first contribution in https://github.com/FerretDB/FerretDB/pull/4563
- @chuangjinglu made their first contribution in https://github.com/FerretDB/FerretDB/pull/4598

[All commits](https://github.com/FerretDB/FerretDB/compare/v1.24.0...v1.24.1).

## [v1.24.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.24.0) (2024-08-28)

### What's Changed

#### Embeddable package

As communicated in the previous release, this version renames the `SLogger` field to `Logger`,
finishing the migration from [`zap`](https://github.com/uber-go/zap) to [`slog`](https://pkg.go.dev/log/slog).

### Fixed Bugs 🐛

- Ignore Stable API fields by @Evengard in https://github.com/FerretDB/FerretDB/pull/4067
- Fix Docker's `HEALTHCHECK` in production image by @dasjoe in https://github.com/FerretDB/FerretDB/pull/4547
- Remove duplicate response field on `OP_QUERY` `hello` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4549
- Fix `OP_QUERY` `saslStart` and `saslContinue` for C# driver by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4550
- Fix `saslContinue` completing handshake too early by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4552

### Documentation 📄

- Fix Terser plugin build error by @nalgeon in https://github.com/FerretDB/FerretDB/pull/4506
- Enable zoom on images by @Fashander in https://github.com/FerretDB/FerretDB/pull/4508
- Add blog post on building a RESTful API with Deno by @Fashander in https://github.com/FerretDB/FerretDB/pull/4517
- Update missing image by @Fashander in https://github.com/FerretDB/FerretDB/pull/4522
- Fix broken links by @Fashander in https://github.com/FerretDB/FerretDB/pull/4525
- Fix critical typo in telemetry documentation by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4536
- Bump Docusaurus by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4544
- Added Elestio as one-click deploy option by @kaiwalyakoparkar in https://github.com/FerretDB/FerretDB/pull/4546
- Add docs for new authentication by @Fashander in https://github.com/FerretDB/FerretDB/pull/4557

### Other Changes 🤖

- Implement our own changelog generator by @vigneshsankariyer1234567890 in https://github.com/FerretDB/FerretDB/pull/4219
- Add open issues check in `checkdocs` by @kropidlowsky in https://github.com/FerretDB/FerretDB/pull/4258
- Prototype OTel context propagation by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/4483
- Cleanup logging by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4489
- Use `wire` and `wirebson` packages by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4490
- Alignment and Bugfixes for SAP HANA backend by @yonarw in https://github.com/FerretDB/FerretDB/pull/4491
- Port small things from v2 by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4495
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4496
- Remove `zap` remnants by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4497
- Update `listDatabases` integration test filter input by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4499
- Update duplicate field handling by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4500
- Convert BSON values of `wirebson` to `types` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4501
- Use `wireclient` package by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4502
- Fix log message by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4503
- Fix `checkdocs` Github cache on CI by @noisersup in https://github.com/FerretDB/FerretDB/pull/4509
- Document logging changes by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4510
- Fix CI for documentation preview by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4518
- Add `Taskfile` target to `pngcrush` all new images by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4519
- Remove fuzzing by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4520
- Use Go 1.22.6 by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4523
- Minor cleanup by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4535
- Use `wireclient` login function in integration test by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4538
- Remove `wireconn` tests for now by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4548
- Pass `GITHUB_TOKEN` to tools tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4558

### New Contributors

- @nalgeon made their first contribution in https://github.com/FerretDB/FerretDB/pull/4506
- @Evengard made their first contribution in https://github.com/FerretDB/FerretDB/pull/4067
- @dasjoe made their first contribution in https://github.com/FerretDB/FerretDB/pull/4547
- @kaiwalyakoparkar made their first contribution in https://github.com/FerretDB/FerretDB/pull/4546
- @vigneshsankariyer1234567890 made their first contribution in https://github.com/FerretDB/FerretDB/pull/4219

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/66?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.23.1...v1.24.0).

## [v1.23.1](https://github.com/FerretDB/FerretDB/releases/tag/v1.23.1) (2024-08-13)

### Fixed Bugs 🐛

- Fix building with `go build -trimpath` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4526

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/67?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.23.0...v1.23.1).

## [v1.23.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.23.0) (2024-07-25)

### What's Changed

#### Embeddable package

This release switches from the [`zap` logging package](https://github.com/uber-go/zap) to the standard [`slog`](https://pkg.go.dev/log/slog).
If the logger was configured by Go programs that import [`github.com/FerretDB/FerretDB/ferretdb` package](https://pkg.go.dev/github.com/FerretDB/FerretDB/ferretdb), they should configure the `SLogger` field instead.
Setting the old `Logger` field will make the program panic and make the issue immediately noticeable.

The next release will completely remove `zap` and rename `SLogger` to just `Logger`.

#### Initial OpenTelemetry tracing support

This release adds initial support for sending OpenTelemetry traces to the OTLP endpoint.
The set of spans and their attributes is not stable yet and will change over time.

All improvements in observability in this release (OpenTelemetry traces, Kubernetes probes, debug archive)
are documented [there](https://docs.ferretdb.io/configuration/observability/).

#### Experimental Systemd configuration in `.deb` and `.rpm` packages

This release adds initial unit files for `systemd` that auto-start FerretDB.
They are likely to change in the future in incompatible ways; for example, we may switch to using a non-root user.

### New Features 🎉

- Add Kubernetes liveness probe by @noisersup in https://github.com/FerretDB/FerretDB/pull/4378
- Add Kubernetes readiness probe by @noisersup in https://github.com/FerretDB/FerretDB/pull/4426
- Implement Docker healthcheck by @noisersup in https://github.com/FerretDB/FerretDB/pull/4364
- Add OpenTelemetry traces and spans by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4477
- Send OpenTelemetry traces and spans to OTLP endpoint by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4484
- Implement `/debug/archive` handler by @sachinpuranik in https://github.com/FerretDB/FerretDB/pull/3895
- Provide systemd unit file in `.deb` and `.rpm` packages by @noisersup in https://github.com/FerretDB/FerretDB/pull/4478

### Enhancements 🛠

- Improve support for named loggers by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4432

### Documentation 📄

- Document Kubernetes probes by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4424
- Refactor and document `/debug/archive` handler by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4485
- Document logging by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4436
- Add release blog post for FerretDB v1.22.0 by @Fashander in https://github.com/FerretDB/FerretDB/pull/4401
- Add blog post on running FerretDB and CloudNativePG on Kubernetes by @Fashander in https://github.com/FerretDB/FerretDB/pull/4377
- Add blogpost on "monitoring FerretDB performance using Coroot" by @Fashander in https://github.com/FerretDB/FerretDB/pull/4279
- Crush `.png` images by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4441
- Remove broken links by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4433

### Other Changes 🤖

- Replace deprecated syntax in Dockerfiles by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4397
- Update comments about interfaces by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4405
- Check database name for authentication by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4402
- Refactor runnables by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4404
- Add tests for `ctxutil.Sigterm` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4406
- Setup OpenTelemetry exporter for FerretDB by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/4380
- Extract `types` and `zap` code into separate files by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4408
- Bump Go and deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4416
- Implement Kubernetes startup probe by @noisersup in https://github.com/FerretDB/FerretDB/pull/4399
- Disable OTEL in tests where collection name might have non-UTF-8 symbols by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/4423
- Stop Otel exporter gracefully in `envtool` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4425
- Include `OpReply` error handling by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4420
- Test `authSource` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4407
- Return `connectionStatus` command `db` field by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4419
- Implement checkswitch to handle regular switches by @PaveenV in https://github.com/FerretDB/FerretDB/pull/4381
- Cleanup `checkswitch` handling by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4434
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4446
- Ignore `$readPreferences` for `insert` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4440
- Readiness probe cleanup by @noisersup in https://github.com/FerretDB/FerretDB/pull/4447
- Update linters configuration by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4451
- Add support for named `slog` loggers by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4435
- Increase setup timeout in tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4454
- Port pgx logger by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4450
- Handle `authSource` in low level driver by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4449
- Use single definition of order for `checkswitch` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4452
- Clarify the meaning of the passed context by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4455
- Remove `FuncCall` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4476
- Use `slog` in `clientconn` package by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4457
- Use `slog` in `postgresql` backend by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4466
- Use `slog` in `sqlite` backend by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4467
- Use `slog` in `mysql` and `hana` backends by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4463
- Use `slog` in `oplog` and `cursor` packages by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4471
- Use `slog` in `otel` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4474
- Use `slog` in `debug` package by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4473
- Use `slog` in integration tests by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4481
- Use `slog` in `main.go` and embedded `ferretdb` package by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4462
- Use `slog` in `fsql` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4464
- Use `slog` in handler by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4470
- Use `slog` in envtool by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4480
- Implement `slog.LogValuer` interface for `types` package by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4479
- Drop old dependency by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4486
- Cleanup logging by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4489

### New Contributors

- @PaveenV made their first contribution in https://github.com/FerretDB/FerretDB/pull/4381

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/65?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.22.0...v1.23.0).

## [v1.22.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.22.0) (2024-06-26)

### What's Changed

#### Docker images changes

Production Docker images now use a non-root user with UID 1000 and GID 1000.

### New Features 🎉

- Make maximum document size configurable by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4294
- Enable initial user setup for new authentication by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4310

### Fixed Bugs 🐛

- Fix TCP port for debug handler in Docker images by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4218
- Fix embedded package panic by @noisersup in https://github.com/FerretDB/FerretDB/pull/4278

### Enhancements 🛠

- Use non-privileged `scratch` for production Docker images by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/4211
- Improve error message for `state.json` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4251
- Sort new fields in lexicographic order during update by @wazir-ahmed in https://github.com/FerretDB/FerretDB/pull/4223

### Documentation 📄

- Add blog post for FerretDB v1.21 release by @Fashander in https://github.com/FerretDB/FerretDB/pull/4202
- Add blog post for Openziti by @Fashander in https://github.com/FerretDB/FerretDB/pull/4194
- Fix broken code blocks in documentation by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4239
- Add KubeDB blogpost on deploying FerretDB on Kubernetes by @Fashander in https://github.com/FerretDB/FerretDB/pull/4253
- Add blog post about deploying FerretDB on Taikun CloudWorks by @Fashander in https://github.com/FerretDB/FerretDB/pull/4297
- Update example in documentation by @nullniverse in https://github.com/FerretDB/FerretDB/pull/4305
- Add blog post on Adding MongoDB compatibility to Aiven for PostgreSQL by @Fashander in https://github.com/FerretDB/FerretDB/pull/4349
- Add `restart: on-failure` to all containers by @pravi in https://github.com/FerretDB/FerretDB/pull/4309

### Other Changes 🤖

- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4201
- Make our own low-level driver for testing by @noisersup in https://github.com/FerretDB/FerretDB/pull/4193
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4238
- Fix some comments by @deferdeter in https://github.com/FerretDB/FerretDB/pull/4237
- Add dummy setup flags by @b1ron in https://github.com/FerretDB/FerretDB/pull/4247
- Fix some comments by @dockercui in https://github.com/FerretDB/FerretDB/pull/4257
- Remove old BSON implementation by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4262
- Port BSON changes by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4263
- Move tools cache directory by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4265
- Use more shards on CI by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4266
- Bump Go to 1.22.3 and deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4272
- Update linters configuration by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4277
- Fix `env-data` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4289
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4302
- Port some changes from v2 by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4307
- Extract user creation and move to `backends` package by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4311
- Populate `env-data` for running `FerretDB` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4319
- Fix `task docker-local` command by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4363
- Add stub for the Docker healthcheck by @noisersup in https://github.com/FerretDB/FerretDB/pull/4355
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4375
- Remove `PLAIN` mechanism from new authentication by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4373
- Fix codecov CLI version by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4379
- Add `TestMain` to each integration test package by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4366
- Handle supported mechanisms in `hello` and `getParameters` commands by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4368
- Remove ambiguous comment by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4382
- Revert codecov version fix by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4383
- Fix typo in migration guide by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4384
- Port `wire` package changes by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4386
- Port `password` changes by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4388
- Include `SpeculativeAuthenticate` changes by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4390
- Fix `saslContinue` prematurely returning `done` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4391

### New Contributors

- @deferdeter made their first contribution in https://github.com/FerretDB/FerretDB/pull/4237
- @dockercui made their first contribution in https://github.com/FerretDB/FerretDB/pull/4257
- @nullniverse made their first contribution in https://github.com/FerretDB/FerretDB/pull/4305
- @pravi made their first contribution in https://github.com/FerretDB/FerretDB/pull/4309

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/64?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.21.0...v1.22.0).

## [v1.21.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.21.0) (2024-02-20)

### New Features 🎉

- Add experimental `SCRAM-SHA-1`/`SCRAM-SHA-256` authentication support by @henvic in https://github.com/FerretDB/FerretDB/pull/4078

### Fixed Bugs 🐛

- Reorganize and fix `update`/`upsert` logic by @wazir-ahmed in https://github.com/FerretDB/FerretDB/pull/4069

### Enhancements 🛠

- Improve capped collection cleanup by @wazir-ahmed in https://github.com/FerretDB/FerretDB/pull/4118
- Make batch sizes configurable by @kropidlowsky in https://github.com/FerretDB/FerretDB/pull/4149

### Documentation 📄

- Fix Codapi file error by @Fashander in https://github.com/FerretDB/FerretDB/pull/4077
- Add Tembo QA blog post by @Fashander in https://github.com/FerretDB/FerretDB/pull/4081
- Update correct image link by @Fashander in https://github.com/FerretDB/FerretDB/pull/4116
- Add Pulumi blog post by @Fashander in https://github.com/FerretDB/FerretDB/pull/4102
- Add Tembo to README by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4168
- Remove some closed issues from documentation by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4172

### Other Changes 🤖

- Use Go 1.22 and bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4094
- Add more fields to requests and responses by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/4096
- Revert SQLite version bump by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4106
- Refactor `bson2` package by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4105
- Use `bson2` package for wire queries and replies by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4108
- Make logger configurable in the embedded `ferretdb` package by @fadyat in https://github.com/FerretDB/FerretDB/pull/4028
- Fix `envtool run test` `-run` and `-skip` flags by @henvic in https://github.com/FerretDB/FerretDB/pull/4101
- Add MySQL backend collection by @adetunjii in https://github.com/FerretDB/FerretDB/pull/4083
- Ignore `maxTimeMS` argument in `count`, `insert`, `update`, `delete` by @farit2000 in https://github.com/FerretDB/FerretDB/pull/4121
- Use correct salt length by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4126
- Skip stuck tailable cursor test by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4131
- Enforce new authentication by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4075
- Replace `bson` with `bson2` in `wire` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4110
- Improve `OP_MSG` validity checks by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4135
- Support speculative authenticate by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4111
- Add MySQL backend by @adetunjii in https://github.com/FerretDB/FerretDB/pull/4137
- Fix `saslContinue` crashing due to not found authentication conversation by @henvic in https://github.com/FerretDB/FerretDB/pull/4129
- Cleanup TODO for speculative authenticate by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4143
- Fix MySQL collection stats by @adetunjii in https://github.com/FerretDB/FerretDB/pull/4145
- Use Go 1.22.1 by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4155
- Advertise SCRAM / SASL support in addition to PLAIN by @henvic in https://github.com/FerretDB/FerretDB/pull/4113
- Add linter to check truncate tag in blog posts by @sbshah97 in https://github.com/FerretDB/FerretDB/pull/4139
- Fix PLAIN mechanism authentication incorrectly working by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4163
- Improve `bson2` and `wire` logging by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4148
- Fix logging of deeply nested documents by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4167
- Support localhost exception by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4156
- Do not use the flow style in the diff output by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4170
- Do not use `fjson` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4175
- Remove `fjson` package by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4176
- Fix `speculativeAuthenticate` panic on empty database by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4178
- Move old `bson` package by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4177
- Rename `bson2` to `bson` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4179
- Move Docker build files by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4180
- Bump protobuf dependency to make CI happy by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4187
- Use authentication enabled docker for integration test by @chilagrow in https://github.com/FerretDB/FerretDB/pull/4160
- Bump `pgx` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4190

### New Contributors

- @farit2000 made their first contribution in https://github.com/FerretDB/FerretDB/pull/4121
- @sbshah97 made their first contribution in https://github.com/FerretDB/FerretDB/pull/4139

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/63?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.20.1...v1.21.0).

## [v1.20.1](https://github.com/FerretDB/FerretDB/releases/tag/v1.20.1) (2024-02-19)

### What's Changed

#### Docker images changes

~~Production Docker images now use a non-root user with UID 1000 and GID 1000.~~

That change was made in v1.20.0, reverted in v1.20.1, and will be re-introduced in a future release.

### Documentation 📄

- Add blog post on Ubicloud managed postgres by @Fashander in https://github.com/FerretDB/FerretDB/pull/4010
- Add release blog post for v1.19.0 by @Fashander in https://github.com/FerretDB/FerretDB/pull/4020
- Truncate release blog post by @Fashander in https://github.com/FerretDB/FerretDB/pull/4047
- Add blog post on Disaster Recovery for FerretDB with Elotl Nova by @Fashander in https://github.com/FerretDB/FerretDB/pull/4038
- Update Codapi by @Fashander in https://github.com/FerretDB/FerretDB/pull/4039
- Add blogpost on FerretDB stack on Tembo by @Fashander in https://github.com/FerretDB/FerretDB/pull/4037

### Other Changes 🤖

- Add tests for new SCRAM-SHA-256 authentication support by @henvic in https://github.com/FerretDB/FerretDB/pull/4012
- Add `TODO` comments for logging by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4015
- Add `bson2` helpers for conversions and logging by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4019
- Setup MySQL backend by @adetunjii in https://github.com/FerretDB/FerretDB/pull/4003
- Expose new authentication enabling flag by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4029
- Bump deps and speed-up `checkcomments` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4030
- Display `envtool run test` progress with run and/or skip flags by @fadyat in https://github.com/FerretDB/FerretDB/pull/3999
- Use Ubicloud for CI runners by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4027
- Implement `database.Stats` for MySQL backend by @adetunjii in https://github.com/FerretDB/FerretDB/pull/4034
- Minor cleanups by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4046
- Add experimental pushdown for dot notation by @noisersup in https://github.com/FerretDB/FerretDB/pull/4049
- Bump Go to 1.21.7 by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4059
- Add utility for hashing SCRAM-SHA-256 password by @henvic in https://github.com/FerretDB/FerretDB/pull/4031
- Use rootless `scratch` containers for production Docker images by @ahmethakanbesel in https://github.com/FerretDB/FerretDB/pull/4004
- Prepare query statements for MySQL by @adetunjii in https://github.com/FerretDB/FerretDB/pull/4064
- Implement `bson2.RawDocument` checking by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4076
- Add helper for decoding document sequences by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4080
- Add SCRAM-SHA-256 authentication support by @henvic in https://github.com/FerretDB/FerretDB/pull/3989
- Remove SCRAM-SHA-256 implementation TODO links by @henvic in https://github.com/FerretDB/FerretDB/pull/4086
- Update telemetry host by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4085

### New Contributors

- @ahmethakanbesel made their first contribution in https://github.com/FerretDB/FerretDB/pull/4004

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/62?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.19.0...v1.20.0).

## [v1.19.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.19.0) (2024-01-29)

### New Features 🎉

- Support creating an index on nested fields for SQLite by @fadyat in https://github.com/FerretDB/FerretDB/pull/3972

### Fixed Bugs 🐛

- Fix `maxTimeMS` for `getMore` command by @noisersup in https://github.com/FerretDB/FerretDB/pull/3919
- Fix `upsert` with `$setOnInsert` operator by @wazir-ahmed in https://github.com/FerretDB/FerretDB/pull/3931
- Fix validation process for creating duplicate `_id` index by @kropidlowsky in https://github.com/FerretDB/FerretDB/pull/3990

### Documentation 📄

- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3955
- Add documentation for oplog by @Fashander in https://github.com/FerretDB/FerretDB/pull/3960
- Fix search queries by @Fashander in https://github.com/FerretDB/FerretDB/pull/3976

### Other Changes 🤖

- Fix Taskfile.yml indentation by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3964
- Speed-up Docker builds by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3965
- Run more `maxTimeMS` tests by @noisersup in https://github.com/FerretDB/FerretDB/pull/3940
- Store passwords for PLAIN authentication mechanism by @henvic in https://github.com/FerretDB/FerretDB/pull/3928
- Use PBKDF2 for storing `PLAIN` passwords by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3970
- Shard extra CI configurations by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3946
- Small fixes and tweaks by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3971
- Implement `updateUser` command by @henvic in https://github.com/FerretDB/FerretDB/pull/3973
- Small assorted tweaks by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3979
- Add MySQL backend Registry by @adetunjii in https://github.com/FerretDB/FerretDB/pull/3967
- Add new BSON decoding package by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3905
- Refactor `bson2` encoding/decoding by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3987
- Use `usersInfo` for `createUser` and `dropUser` integration tests by @henvic in https://github.com/FerretDB/FerretDB/pull/3980
- Improve `bson2` fuzzing by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3988
- Update contributing documentation by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3994
- Use `ListCollection` with a filter by @sachinpuranik in https://github.com/FerretDB/FerretDB/pull/3995
- Add tests for MySQL registry by @adetunjii in https://github.com/FerretDB/FerretDB/pull/3993
- Prepare CI to having multiple main branches by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4002
- Ignore `$readPreference` field by @b1ron in https://github.com/FerretDB/FerretDB/pull/3996
- Hide `*types.Document` from `wire` struct fields by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4000
- Add deep `bson2` decoding by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3997
- Expose raw documents in the `wire` package by @AlekSi in https://github.com/FerretDB/FerretDB/pull/4011

### New Contributors

- @fadyat made their first contribution in https://github.com/FerretDB/FerretDB/pull/3972

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/61?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.18.0...v1.19.0).

## [v1.18.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.18.0) (2024-01-08)

### What's Changed

#### Capped collections

This release adds support for capped collections.
They can be created as usual using `create` command.
Both `max` (maximum number of documents) and `size` (maximum collection size in bytes) parameters are supported.

#### Tailable cursors

This release adds support for tailable cursors.
Both `tailable` and `awaitData` parameters are supported.

#### OpLog tailing

This release adds support for the basic OpLog functionality.
The main supported use case is Meteor's OpLog tailing.
Replication is not supported yet.

OpLog collection does not exist by default.
To enable OpLog functionality, create a capped collection `oplog.rs` in the `local` database.
Setting replica set name using [`--repl-set-name` flag / `FERRETDB_REPL_SET_NAME` environment variable](https://docs.ferretdb.io/configuration/flags/#general)
might also be needed.

### New Features 🎉

- Add support for tailable cursors by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3799
- Implement `awaitData` tailable cursors by @noisersup in https://github.com/FerretDB/FerretDB/pull/3900
- Implement and test OpLog for update operations by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3899
- Enable OpLog and tailable cursors by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3887
- Implement `createUser` command by @henvic in https://github.com/FerretDB/FerretDB/pull/3848
- Implement `dropUser` command by @henvic in https://github.com/FerretDB/FerretDB/pull/3866
- Implement `dropAllUsersFromDatabase` command by @henvic in https://github.com/FerretDB/FerretDB/pull/3867
- Implement `usersInfo` command by @henvic in https://github.com/FerretDB/FerretDB/pull/3897

### Enhancements 🛠

- Don't cleanup capped collections if there is nothing to cleanup by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3909
- Disallow `maxTimeMS` for non-awaitData cursors in `getMore` command by @noisersup in https://github.com/FerretDB/FerretDB/pull/3917
- Add the necessary for replica set fields to `ismaster` response by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3925

### Other Changes 🤖

- Add CI configuration for Citus by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3865
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3880
- Fix tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3871
- Add MySQL backend registry by @adetunjii in https://github.com/FerretDB/FerretDB/pull/3850
- Fix local MySQL setup by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3886
- Fix clean-up on `aggregate` errors by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3892
- Use `dropAllUsersFromDatabase` in tests by @henvic in https://github.com/FerretDB/FerretDB/pull/3891
- Add `awaitData` tests by @noisersup in https://github.com/FerretDB/FerretDB/pull/3872
- Add utilities for working with passwords by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3890
- Add support for `--skip` in `envtool tests run` by @KrishnaSindhur in https://github.com/FerretDB/FerretDB/pull/3805
- Small clean-ups by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3896
- Add basic SAP HANA backend by @yonarw in https://github.com/FerretDB/FerretDB/pull/3719
- Add integration tests for OpLog entries of insert and delete operations by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3862
- Add more cursor tests by @noisersup in https://github.com/FerretDB/FerretDB/pull/3893
- Refactor `ConnInfo` in preparation for new auth by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3901
- Add some small improvements to the linter that checks open issues by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3756
- Forbid `bson.E/D/M/A`, except integration tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3908
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3912
- Make `AssertEqual` helper handle duplicate keys by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3911
- Drop test users on cleanup by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3914
- Cleanup `awaitData` tailable cursor by @noisersup in https://github.com/FerretDB/FerretDB/pull/3915
- Cleanup a closed issue by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3924
- Ignore `sparse` index parameter for now by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3934
- Allow filtering by name in `ListDatabases` and `ListCollections` by @sachinpuranik in https://github.com/FerretDB/FerretDB/pull/3851
- Disallow native passwords for MySQL by @adetunjii in https://github.com/FerretDB/FerretDB/pull/3937
- Fix `awaitData` cursor panic by @noisersup in https://github.com/FerretDB/FerretDB/pull/3935
- Use `usersInfo` in `dropAllUsersFromDatabase` tests by @henvic in https://github.com/FerretDB/FerretDB/pull/3932
- Allow Native Passwords for testcase by @adetunjii in https://github.com/FerretDB/FerretDB/pull/3941

### New Contributors

- @yonarw made their first contribution in https://github.com/FerretDB/FerretDB/pull/3719
- @sachinpuranik made their first contribution in https://github.com/FerretDB/FerretDB/pull/3851

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/60?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.17.0...v1.18.0).

## [v1.17.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.17.0) (2023-12-18)

### New Features 🎉

- Allow building without PostgreSQL or SQLite backend by @anunayasri in https://github.com/FerretDB/FerretDB/pull/3803
- Allow sorting by `$natural` by @noisersup in https://github.com/FerretDB/FerretDB/pull/3822
- Disallow `$natural` in compound sort by @noisersup in https://github.com/FerretDB/FerretDB/pull/3832
- Generate collection UUIDs by @wazir-ahmed in https://github.com/FerretDB/FerretDB/pull/3791
- Support capped collection cleanup by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3831

### Fixed Bugs 🐛

- Fix `listDatabases` filtering when using `nameOnly` by @henvic in https://github.com/FerretDB/FerretDB/pull/3788

### Enhancements 🛠

- Improve `validate` diagnostic command by @b1ron in https://github.com/FerretDB/FerretDB/pull/3804
- Add fields to `listCollections.cursor` response by @henvic in https://github.com/FerretDB/FerretDB/pull/3809

### Documentation 📄

- Add new release FerretDB v1.16.0 blog post by @Fashander in https://github.com/FerretDB/FerretDB/pull/3808
- Change release blogpost image by @Fashander in https://github.com/FerretDB/FerretDB/pull/3825
- Enable versioning on documentation by @Fashander in https://github.com/FerretDB/FerretDB/pull/3821
- Add documentation for older versions by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3834

### Other Changes 🤖

- Support subdirectories for integration tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3810
- Move tests for tailbable cursors by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3811
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3817
- Refactor cursor creation by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3820
- Use single flag to disable all pushdowns by @noisersup in https://github.com/FerretDB/FerretDB/pull/3793
- Add tracing to `envtool tests run` by @hungaikev in https://github.com/FerretDB/FerretDB/pull/3695
- Extract `find` helper functions by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3826
- Fix tests for MongoDB with enabled replica set by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3807
- Ignore `$clusterTime` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3830
- Add MySQL backend metadata by @adetunjii in https://github.com/FerretDB/FerretDB/pull/3828
- Clean-up tests a bit by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3835
- Allow bypassing authentication by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3840
- Add tests for tailable cursors by @noisersup in https://github.com/FerretDB/FerretDB/pull/3833
- Add missing logging parameter by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3847
- Test cross-session cursors by @noisersup in https://github.com/FerretDB/FerretDB/pull/3849
- Use MongoDB 7 by @henvic in https://github.com/FerretDB/FerretDB/pull/3824
- Simplify tailable cursor tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3854
- Add `upsert` tests by @wazir-ahmed in https://github.com/FerretDB/FerretDB/pull/3864
- Add cursor tests by @noisersup in https://github.com/FerretDB/FerretDB/pull/3859

### New Contributors

- @wazir-ahmed made their first contribution in https://github.com/FerretDB/FerretDB/pull/3791
- @henvic made their first contribution in https://github.com/FerretDB/FerretDB/pull/3788
- @anunayasri made their first contribution in https://github.com/FerretDB/FerretDB/pull/3803
- @hungaikev made their first contribution in https://github.com/FerretDB/FerretDB/pull/3695

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/59?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.16.0...v1.17.0).

## [v1.16.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.16.0) (2023-12-04)

### Documentation 📄

- Clarify MongoDB version by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3653
- Add blogpost for release v1.15 by @Fashander in https://github.com/FerretDB/FerretDB/pull/3728
- Update domain name in docs by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3757
- Update Docusaurus to v3 by @Fashander in https://github.com/FerretDB/FerretDB/pull/3772
- Update domain name in more places by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3802

### Other Changes 🤖

- Cleanup pushdown terminology by @noisersup in https://github.com/FerretDB/FerretDB/pull/3691
- Make RecordID a signed value by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3740
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3747
- Add MySQL into the build system by @adetunjii in https://github.com/FerretDB/FerretDB/pull/3736
- Add MySQL backend to CI by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3751
- Remove common `handlers.Interface` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3753
- Remove unsafe pushdown by @noisersup in https://github.com/FerretDB/FerretDB/pull/3752
- Support `DeleteAll` for capped collections by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3718
- Add startup warning for debug builds by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3735
- Move `sqlite/*.go` to `internal/handler` by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3755
- Add TODOs about pushdowns by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3762
- Clean-up old code for multiple handlers by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3763
- Add TODOs by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3764
- Move some commands from `common` to the handler by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3766
- Add TODOs by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3771
- Allow `system.` prefix for collections for now by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3775
- Setup MySQL integration tests by @adetunjii in https://github.com/FerretDB/FerretDB/pull/3758
- Rename `commonerrors` and `commonparams` by @noisersup in https://github.com/FerretDB/FerretDB/pull/3779
- Add TLS support to proxy mode by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3783
- Provide sort to backend as the document by @noisersup in https://github.com/FerretDB/FerretDB/pull/3754
- Add stubs for authentication commands by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3776
- Move `getParameter` out of `common` package by @noisersup in https://github.com/FerretDB/FerretDB/pull/3789
- Remove `commoncommands` package by @noisersup in https://github.com/FerretDB/FerretDB/pull/3780
- Remove done TODOs by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3795
- Ignore `go-consistent` failures by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3794
- Log batches for `find`, `aggregate`, `getMore` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3800
- Set `GOARM` explicitly by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3796

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/58?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.15.0...v1.16.0).

## [v1.15.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.15.0) (2023-11-20)

### What's Changed

#### Artifacts naming scheme

Our release binaries and packages now include `linux` as a part of their file names.
That's a preparation for providing artifacts for other OSes.

### New Features 🎉

- Support `showRecordId` in `find` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3637
- Add JSON format for logging by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3689
- Add option to disable `--debug-addr` by @cosmastech in https://github.com/FerretDB/FerretDB/pull/3698

### Enhancements 🛠

- Allow usage without state dir by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3703
- Allow the usage of existing PostgreSQL schema by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3717
- Generate SQL queries with comments for find operations by @chumaumenze in https://github.com/FerretDB/FerretDB/pull/3697

### Documentation 📄

- Mention proxy flag in docs by @Fashander in https://github.com/FerretDB/FerretDB/pull/3673
- Update README.md to include Vultr by @mrusme in https://github.com/FerretDB/FerretDB/pull/3675
- Add blog post on FastNetMon by @Fashander in https://github.com/FerretDB/FerretDB/pull/3676
- Fix content error by @Fashander in https://github.com/FerretDB/FerretDB/pull/3694
- Add blogpost for "How to Package and Deploy FerretDB with Acorn" by @Fashander in https://github.com/FerretDB/FerretDB/pull/3679
- Enable interactivity on blogpost by @Fashander in https://github.com/FerretDB/FerretDB/pull/3659
- Fix Codapi error on blog post by @Fashander in https://github.com/FerretDB/FerretDB/pull/3721
- Add migration blog post by @Fashander in https://github.com/FerretDB/FerretDB/pull/3709

### Other Changes 🤖

- Make tests stable on CI by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3678
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3690
- Use separate PostgreSQL databases in tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3622
- Add test for tailable cursor with non-capped collection by @noisersup in https://github.com/FerretDB/FerretDB/pull/3677
- Use `-` in addition to the empty string by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3704
- Use the standard `*mongo.WriteError` type by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3705
- Fix tests for MongoDB with enabled replica set by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3604
- Handle panicking tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3711
- Make handler accept constructed backend by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3710
- Add issue tracking to checkcomments analyzer by @raeidish in https://github.com/FerretDB/FerretDB/pull/3632
- Add TODOs and fix URLs by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3723
- Move diff tests from dance to integration tests by @ksankeerth in https://github.com/FerretDB/FerretDB/pull/3525
- Small assorted tweaks by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3724

### New Contributors

- @mrusme made their first contribution in https://github.com/FerretDB/FerretDB/pull/3675
- @cosmastech made their first contribution in https://github.com/FerretDB/FerretDB/pull/3698
- @chumaumenze made their first contribution in https://github.com/FerretDB/FerretDB/pull/3697
- @ksankeerth made their first contribution in https://github.com/FerretDB/FerretDB/pull/3525

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/57?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.14.0...v1.15.0).

## [v1.14.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.14.0) (2023-11-07)

### What's Changed

#### Old PostgreSQL backend

As mentioned in the previous release changes, the old PostgreSQL backend code is completely removed.
PostgreSQL remains our main backend, just with a new code base.

### New Features 🎉

- Implement `compact` command by @adetunjii in https://github.com/FerretDB/FerretDB/pull/3559

### Enhancements 🛠

- Optimize detection of duplicate fields by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3645
- Optimize `insert` performance by batching by @princejha95 in https://github.com/FerretDB/FerretDB/pull/3621

### Documentation 📄

- Fix incorrect schema by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3635
- Add blogpost for FerretDB v1.13.0 by @Fashander in https://github.com/FerretDB/FerretDB/pull/3639
- Add Vultr blog post by @Fashander in https://github.com/FerretDB/FerretDB/pull/3646
- Update blog post on Ubuntu by @Fashander in https://github.com/FerretDB/FerretDB/pull/3658
- Add blog post on MongoDB sorting for scalar values by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3200

### Other Changes 🤖

- Disallow capped collection creation when disabled by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3636
- Run backend tests for SAP HANA by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3657
- Update `golangci-lint` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3651
- Remove `pgdb` from `envtool` by @ShatilKhan in https://github.com/FerretDB/FerretDB/pull/3586
- Remove old `pg` handler by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3661
- Add test for capped collection in `aggregate` `$collStats` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3643
- Enable `GOMAXPROCS` autotuning by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3105
- Add integration tests progress reporting by @rubiagatra in https://github.com/FerretDB/FerretDB/pull/3471
- Add timing information to `envtool` output by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3664
- Remove old SAP HANA handler by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3674
- Rename main_postgeresql to main_postgresql by @gen1us2k in https://github.com/FerretDB/FerretDB/pull/3668
- (WIP) Support `create` for capped collections by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3614
- (WIP) Support `InsertAll` and `FindAll` for capped collections by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3610

### New Contributors

- @ShatilKhan made their first contribution in https://github.com/FerretDB/FerretDB/pull/3586
- @rubiagatra made their first contribution in https://github.com/FerretDB/FerretDB/pull/3471
- @gen1us2k made their first contribution in https://github.com/FerretDB/FerretDB/pull/3668

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/56?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.13.0...v1.14.0).

## [v1.13.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.13.0) (2023-10-23)

### What's Changed

#### New PostgreSQL backend

The new PostgreSQL backend is now enabled by default.
You can still enable the old backend with `--postgresql-old` flag or `FERRETDB_POSTGRESQL_OLD=true` environment variable,
but it will be removed in the next release.

#### Default SQLite directory for Docker images

Our Docker images (but not binaries and `.deb` / `.rpm` packages) now use `/state` directory for the SQLite backend.
That directory is also a Docker volume, so data will be preserved after the container restart by default.

#### `arm/v7` packages

We now provide `linux/arm/v7` binaries, Docker images, and `.deb` / `.rpm` packages.

### New Features 🎉

- Implement pushdown for `aggregate` for PostgreSQL by @noisersup in https://github.com/FerretDB/FerretDB/pull/3607
- Implement sort pushdown for PostgreSQL by @noisersup in https://github.com/FerretDB/FerretDB/pull/3504
- Implement limit pushdown for PostgreSQL by @noisersup in https://github.com/FerretDB/FerretDB/pull/3580
- Implement `indexSizes` for `collStats` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3575
- Implement free storage in `collStats`, `dbStats` and `aggregate` `$collStats` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3594
- Add capped collection counts in `serverStatus` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3566
- Integrate Statsviz by @codenoid in https://github.com/FerretDB/FerretDB/pull/3591

### Fixed Bugs 🐛

- Fix invalid validation for `_id` field by @slavabobik in https://github.com/FerretDB/FerretDB/pull/3523
- Fix `explain` panic for non-existent collection on PostgreSQL by @noisersup in https://github.com/FerretDB/FerretDB/pull/3541

### Enhancements 🛠

- Add basic logging for PostgreSQL backend by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3560
- Report actual backend name by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3570
- Improve `/debug` page by @codenoid in https://github.com/FerretDB/FerretDB/pull/3592
- Add filter pushdown for `_id: <string>` for SQLite by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3599

### Documentation 📄

- Add release blog post for FerretDB v1.12 by @Fashander in https://github.com/FerretDB/FerretDB/pull/3555
- Crush images by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3561
- Change SQLite directory for Docker images by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3571
- Enable Mermaid diagrams in Docusaurus by @sid-js in https://github.com/FerretDB/FerretDB/pull/3532
- Enable linters to accept exclamation marks in headers by @chanon-mike in https://github.com/FerretDB/FerretDB/pull/3578
- Add SQLite info to glossary list by @pvinoda in https://github.com/FerretDB/FerretDB/pull/3593
- Add blog post on using Illa Cloud with FerretDB by @Fashander in https://github.com/FerretDB/FerretDB/pull/3516
- Add SQLite set up docs by @Fashander in https://github.com/FerretDB/FerretDB/pull/3568
- Add "How to Install FerretDB on Ubuntu" blog post by @Fashander in https://github.com/FerretDB/FerretDB/pull/2802
- Update ILLA blog post by @Fashander in https://github.com/FerretDB/FerretDB/pull/3620
- Add links to blog by @Fashander in https://github.com/FerretDB/FerretDB/pull/3623

### Other Changes 🤖

- Improve embedded package documentation by @princejha95 in https://github.com/FerretDB/FerretDB/pull/3537
- Use separate PostgreSQL databases in tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3553
- Make `collStats` calculate collection size accurately for `PostgreSQL` statistics by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3513
- Implement `Collection.Compact` for SQLite by @Akhil-2001 in https://github.com/FerretDB/FerretDB/pull/3536
- Use self-hosted runner for packages building by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3569
- Do not create databases during local setup by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3572
- Build `arm/v7` binaries by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3577
- Add more tests and fixes for `$collStats` aggregation stage by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3565
- Build `arm/v7` `.deb` and `.rpm` packages and binaries by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3576
- Add tests for insertion of documents with invalid `_id` fields by @slavabobik in https://github.com/FerretDB/FerretDB/pull/3579
- Add more data to output of `collStats` and `dbStats` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3538
- Update `dataSize` and `dbStats` integration tests by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3585
- Do not return stats in `Backend.ListDatabases` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3588
- Remove old TODOs by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3595
- Use stdlib's `slices` package by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3590
- Remove done TODO by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3596
- Check that linked issues are open by @KrishnaSindhur in https://github.com/FerretDB/FerretDB/pull/3277
- Make it easier to run old PG handler by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3598
- Implement `Collection.Compact` for PostgreSQL by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3603
- Do not skip invalid TODOs by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3597
- Unskip filter pushdown integration tests by @noisersup in https://github.com/FerretDB/FerretDB/pull/3605
- Call `ANALYZE` less often by @Aditya1404Sal in https://github.com/FerretDB/FerretDB/pull/3563
- Keep envtool's version always up-to-date by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3609
- Fix some tests for SQLite backend by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3617
- Do not create OpLog database/collection on a fly by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3625
- Make `listIndexes` return a sorted list by @codenoid in https://github.com/FerretDB/FerretDB/pull/3602

### New Contributors

- @Akhil-2001 made their first contribution in https://github.com/FerretDB/FerretDB/pull/3536
- @sid-js made their first contribution in https://github.com/FerretDB/FerretDB/pull/3532
- @codenoid made their first contribution in https://github.com/FerretDB/FerretDB/pull/3591
- @chanon-mike made their first contribution in https://github.com/FerretDB/FerretDB/pull/3578
- @pvinoda made their first contribution in https://github.com/FerretDB/FerretDB/pull/3593

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/55?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.12.1...v1.13.0).

## [v1.12.1](https://github.com/FerretDB/FerretDB/releases/tag/v1.12.1) (2023-10-10)

### What's Changed

#### New PostgreSQL backend

The new PostgreSQL backend is ready for testing.
Enable it with `--postgresql-new` flag or `FERRETDB_POSTGRESQL_NEW=true` environment variable.
The next FerretDB version will enable it by default.

#### Docker images changes

Production Docker images use `scratch` as a base Docker image.
The only file present in the image is a FerretDB binary (with root TLS certificates embedded).

#### `arm64` binaries

In addition to `linux/arm64` Docker images, we now provide `linux/arm64` binaries and `.deb` / `.rpm` packages.

### New Features 🎉

- Build `arm64` binaries and packages by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3477
- Implement metrics collection by @Mihai22125 in https://github.com/FerretDB/FerretDB/pull/3430
- Implement `RenameCollection` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3440
- Implement `InsertAll` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3419
- Implement `DeleteAll` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3441
- Implement `DropDatabase` and `Status` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3451
- Implement `UpdateAll` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3449
- Implement `ListCollections`, `CreateCollection` and `DropCollection` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3444
- Implement `explain` by @noisersup in https://github.com/FerretDB/FerretDB/pull/3465
- Implement `database.Stats` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3464
- Implement `collection.Stats` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3478
- Implement `CreateIndexes`, `DropIndexes`, `ListIndexes` by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3468
- Implement filter pushdown by @noisersup in https://github.com/FerretDB/FerretDB/pull/3482
- Add info about indexes to `dbStats` response by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3534

### Fixed Bugs 🐛

- Verify that client metadata not being mutated by @kropidlowsky in https://github.com/FerretDB/FerretDB/pull/3194
- Relax restrictions when \_id is not the first field in projection by @princejha95 in https://github.com/FerretDB/FerretDB/pull/3491
- Fix `_id` restriction in aggregation `$project` stage by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3508

### Enhancements 🛠

- Implement validation for `createIndexes` and `dropIndexes` commands for SQLite by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3373
- Use `Ping` for checking connection by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3519

### Documentation 📄

- Update Writing Guide by @Fashander in https://github.com/FerretDB/FerretDB/pull/3424
- Add blog post on Using MajorM as MongoDB GUI for FerretDB by @Fashander in https://github.com/FerretDB/FerretDB/pull/3387
- Add release blog post for FerretDB v1.11.0 by @Fashander in https://github.com/FerretDB/FerretDB/pull/3439
- Fix RSS feed issue with images by @Fashander in https://github.com/FerretDB/FerretDB/pull/3417
- Republish Hacktobest blog post by @Fashander in https://github.com/FerretDB/FerretDB/pull/3429
- Add blog post on Enmeshed by @Fashander in https://github.com/FerretDB/FerretDB/pull/3448
- Add `$project` and `$unset` to aggregation stages section by @Akhaled19 in https://github.com/FerretDB/FerretDB/pull/3450
- Add operation mode definition to Glossary by @rohitkbc in https://github.com/FerretDB/FerretDB/pull/3472
- Improve definitions for aggregation stages by @Fashander in https://github.com/FerretDB/FerretDB/pull/3499
- Add TODOs for capped collections by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3461
- Fix blog post formatting by @Fashander in https://github.com/FerretDB/FerretDB/pull/3515
- Fix typo in contributing documentation by @jrmanes in https://github.com/FerretDB/FerretDB/pull/3507
- Add mermaid diagrams by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3524
- Update documentation by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3530

### Other Changes 🤖

- Add CI configurations by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3423
- Fix CI configuration and add TODOs by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3436
- Add SAP HANA backend stub by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3433
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3437
- Remove extra function by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3447
- Fix fluky `TestRenameCollectionCompat` tests by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3438
- Mark pushdown results based on tested backend by @noisersup in https://github.com/FerretDB/FerretDB/pull/3446
- Run tests with `envtool tests run` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3453
- Remove unused expected failures by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3455
- Tweak SQLite backend tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3460
- Add tests for backends contract by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3456
- Speed-up Docker image building by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3470
- Fix running a subset of tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3479
- Add a workaround for Docker build failures by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3480
- Add stubs for `Collection.Compact` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3485
- Process collection name param using `collection` tag by @adetunjii in https://github.com/FerretDB/FerretDB/pull/3476
- Revive logic of lower cased key for collection name by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3494
- Add `RecordID` to `types.Document` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3495
- Extract `ReservedPrefix` constant by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3497
- Fix stress tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3502
- Fix concurrent Docker builds by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3503
- Store indexes metadata by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3434
- Tweak tests timeouts by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3514
- Bump Go version by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3510
- Disallow importing handlers code from backends by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3512
- Disable `auto_vacuum` for SQLite by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3496
- Fix index name generation by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3511
- Fix unit tests for indexes by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3531
- Make new PostgreSQL backend tests pass by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3522

### New Contributors

- @Mihai22125 made their first contribution in https://github.com/FerretDB/FerretDB/pull/3430
- @Akhaled19 made their first contribution in https://github.com/FerretDB/FerretDB/pull/3450
- @rohitkbc made their first contribution in https://github.com/FerretDB/FerretDB/pull/3472
- @princejha95 made their first contribution in https://github.com/FerretDB/FerretDB/pull/3491
- @jrmanes made their first contribution in https://github.com/FerretDB/FerretDB/pull/3507

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/54?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.11.0...v1.12.1).

## [v1.11.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.11.0) (2023-09-25)

### Fixed Bugs 🐛

- Fix `collStats` to return correct count of documents for `SQLite` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3363
- Fix metadata updates for `dropIndexes` by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3358

### Enhancements 🛠

- Return statistics of indexes for `collStats` and `dbStats` for SQLite backend by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3361

### Documentation 📄

- Improve blog format by @Fashander in https://github.com/FerretDB/FerretDB/pull/3359
- Add a blog post for v1.10 by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3346
- Add docs for migrating to MongoDB from FerretDB by @Fashander in https://github.com/FerretDB/FerretDB/pull/3374
- Mention SQLite in docs by @ptrfarkas in https://github.com/FerretDB/FerretDB/pull/3408

### Other Changes 🤖

- Add test for inserting different data types by @noisersup in https://github.com/FerretDB/FerretDB/pull/3345
- Recreate test directory by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3364
- Use consistent spelling by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3365
- Use filter and insert more documents in `BenchmarkReplaceSettingsDocument` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3343
- Replace deprecated Jaeger exporter by @adetunjii in https://github.com/FerretDB/FerretDB/pull/3368
- Remove the need to close `conninfo` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3376
- Add small tweaks by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3377
- Add CI configuration for SQLite without pushdown by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3381
- Enforce valid `types` usage by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3384
- Reorder codebase in SQLite registry by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3382
- Store `PostgreSQL` metadata by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3356
- Add `TODO`s by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3412
- Run new PostgreSQL backend tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3407
- Implement `Query` in new `PostgreSQL` backend by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3411

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/52?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.10.1...v1.11.0).

## [v1.10.1](https://github.com/FerretDB/FerretDB/releases/tag/v1.10.1) (2023-09-14)

### What's Changed

With this release, the SQLite backend support is officially out of beta,
on par with our PostgreSQL backend, and fully supported!

### New Features 🎉

- Implement `aggregate` for SQLite by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3256
- Implement `collStats` for SQLite by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3295
- Implement `createIndexes` for SQLite by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3304
- Implement `dbStats` for SQLite by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3270
- Implement `distinct` for SQLite by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3265
- Implement `dropIndexes` for SQLite by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3329
- Implement `explain` command for SQLite by @noisersup in https://github.com/FerretDB/FerretDB/pull/3264
- Implement `findAndModify` for SQLite by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3302
- Implement `getLog` for SQLite by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3279
- Implement `listDatabases` for SQLite by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3269
- Implement `listIndexes` for SQLite by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3301
- Implement `renameCollection` for SQLite by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3321
- Implement `serverStatus` and `dataSize` commands for SQLite by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3316
- Support `_id` implicit filter for `ObjectID` in SQLite by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3330
- Support `$bit` bitwise update operator by @adetunjii in https://github.com/FerretDB/FerretDB/pull/3266
- Support `ordered` `insert`s for SQLite by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3223

### Enhancements 🛠

- Make `delete`s atomic for SQLite by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3291
- Make `update`s atomic for SQLite by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3296
- Do not change `search_path` parameter by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3299

### Documentation 📄

- Cleanup `$bit` update operator by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3315
- Document how to test for compatibility by @b1ron in https://github.com/FerretDB/FerretDB/pull/3268
- Update blog writing guide documentation by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3209
- Update category links in writing guide by @Fashander in https://github.com/FerretDB/FerretDB/pull/3323
- Update deb.md - minor grammar correction by @athkishore in https://github.com/FerretDB/FerretDB/pull/3289
- Update the writing guide by @Fashander in https://github.com/FerretDB/FerretDB/pull/3311

### Other Changes 🤖

- Add ability to freeze `*types.Document` and `*types.Array` by @KrishnaSindhur in https://github.com/FerretDB/FerretDB/pull/3253
- Add backend decorators and OpLog stub by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3303
- Add backend interface for `collStats` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3294
- Add backend interface for `dbStats` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3267
- Add more tests by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3336
- Add new PostgreSQL backend stub by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3319
- Add tests for accessing aggregation variable `$$ROOT` field by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3254
- Add tests for validation bug by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3286
- Add transactions to `fsql` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3278
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3284
- Clean-up `*types.Timestamp` a bit by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3305
- Do not `ConsumeValues` in the `$group` aggregation stage by @adetunjii in https://github.com/FerretDB/FerretDB/pull/3344
- Expand architecture docs, add comments by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3288
- Fix params handling for `dropIndexes` implementation for SQLite by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3350
- Make registry return full collection info by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3292
- Remove `Database.Close` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3327
- Remove duplicated `$expr` tests by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3255
- Return correct response if unique index violation happened on SQLite backend by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3353
- Simplify and deprecate `commonerrors.WriteErrors` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3258
- Skip tests for `enable` `setFreeMonitoring` for MongoDB by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3318
- Tweak MongoDB initialization process by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3307
- Update TODO comments by @noisersup in https://github.com/FerretDB/FerretDB/pull/3262
- Use `pkgsite` instead of `godoc` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3326
- Use Go 1.21 by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3324

### New Contributors

- @athkishore made their first contribution in https://github.com/FerretDB/FerretDB/pull/3289

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/51?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.9.0...v1.10.1).

## [v1.9.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.9.0) (2023-08-28)

### Enhancements 🛠

- Add more metrics for `*sql.DB` by @slavabobik in https://github.com/FerretDB/FerretDB/pull/3230

### Documentation 📄

- Add blog post for FerretDB v1.8.0 by @Fashander in https://github.com/FerretDB/FerretDB/pull/3198
- Fix typos in documentation by @pratikmota in https://github.com/FerretDB/FerretDB/pull/3217
- Make the writing guide accessible but unlisted by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3221
- Add blogpost on Leafcloud by @Fashander in https://github.com/FerretDB/FerretDB/pull/3153
- Add Postgres Ibiza event blog post by @Fashander in https://github.com/FerretDB/FerretDB/pull/3210
- Add Civo Navigate event blog post by @Fashander in https://github.com/FerretDB/FerretDB/pull/3201

### Other Changes 🤖

- Configure repo settings with files by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3208
- Update `go-hdb` to v1.4.1 by @aenkya in https://github.com/FerretDB/FerretDB/pull/3213
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3215
- Add another stress test for SQLite by @noisersup in https://github.com/FerretDB/FerretDB/pull/3195
- Improve building with test coverage information by @durgakiran in https://github.com/FerretDB/FerretDB/pull/3059
- Fix concurrent SQLite tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3222
- Refactor aggregation operators by @noisersup in https://github.com/FerretDB/FerretDB/pull/3188
- Add stubs for `renameCollection` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3233
- Update issue links by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3234
- Add stubs for `explain` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3236
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3248
- Add linter for issue comments by @KrishnaSindhur in https://github.com/FerretDB/FerretDB/pull/3154
- Simplify `commonerrors` package by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3227
- Publish Docker images on quay.io by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3250
- Refactor aggregation accumulators by @noisersup in https://github.com/FerretDB/FerretDB/pull/3203
- Add new PostgreSQL backend stub by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3251
- Cleanup SQLite tests by @noisersup in https://github.com/FerretDB/FerretDB/pull/3246

### New Contributors

- @aenkya made their first contribution in https://github.com/FerretDB/FerretDB/pull/3213
- @pratikmota made their first contribution in https://github.com/FerretDB/FerretDB/pull/3217
- @durgakiran made their first contribution in https://github.com/FerretDB/FerretDB/pull/3059
- @slavabobik made their first contribution in https://github.com/FerretDB/FerretDB/pull/3230

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/50?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.8.0...v1.9.0).

## [v1.8.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.8.0) (2023-08-14)

### New Features 🎉

- Implement `$group` stage `_id` expression by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3138
- Implement `$expr` evaluation query operator by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3163

### Fixed Bugs 🐛

- Do not return immutable `_id` error from `findAndModify` for upserting same `_id` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3171

### Enhancements 🛠

- Cache SQLite tables metadata by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3124
- Use lock for SQLite metadata by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3146

### Other Changes 🤖

- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3142
- Improve MongoDB/FerretDB error checking in tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3143
- Expect some `aggregate` and `insert` tests to fail for SQLite by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3147
- Make administration command integration tests pass for SQLite by @noisersup in https://github.com/FerretDB/FerretDB/pull/3152
- Bump deps, including Go by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3160
- Make aggregate stats integration tests pass for SQLite by @noisersup in https://github.com/FerretDB/FerretDB/pull/3151
- Simplify tests a bit by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3149
- Make `distinct` and `explain` command integration tests pass for SQLite by @noisersup in https://github.com/FerretDB/FerretDB/pull/3159
- Use one implementation for finding path values by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3087
- Make aggregate documents compat tests pass for SQLite by @noisersup in https://github.com/FerretDB/FerretDB/pull/3150
- Make `query` integration tests pass for SQLite by @noisersup in https://github.com/FerretDB/FerretDB/pull/3182
- Make `findAndModify` integration tests pass for SQLite by @noisersup in https://github.com/FerretDB/FerretDB/pull/3173
- Make index integration tests pass for SQLite by @noisersup in https://github.com/FerretDB/FerretDB/pull/3185
- Add tests for `$$ROOT` aggregation expression variable by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3180
- Make `getMore` integration tests pass for SQLite by @noisersup in https://github.com/FerretDB/FerretDB/pull/3174
- Make `update` integration tests pass for SQLite by @noisersup in https://github.com/FerretDB/FerretDB/pull/3184
- Add tests for `$$ROOT` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3187

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/49?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.7.0...v1.8.0).

## [v1.7.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.7.0) (2023-07-31)

### New Features 🎉

- Implement `$sum` aggregation standard operator by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3063

### Fixed Bugs 🐛

- Fix `PLAIN` auth with C# driver by @b1ron in https://github.com/FerretDB/FerretDB/pull/3012

### Enhancements 🛠

- Add validating max nested document/array depth by @kropidlowsky in https://github.com/FerretDB/FerretDB/pull/2882
- Validate database and collection names for SQLite handler by @noisersup in https://github.com/FerretDB/FerretDB/pull/2868
- Add basic metrics, logging and tracing for SQLite by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3123
- Tweak and document SQLite URI parameters by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3128

### Documentation 📄

- Add blog post for FerretDB v1.6.0 by @Fashander in https://github.com/FerretDB/FerretDB/pull/3058
- Update changelog by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3072
- Update blog post for FerretDB v1.6.0 by @Fashander in https://github.com/FerretDB/FerretDB/pull/3073
- Tweak documentation and blog by @Fashander in https://github.com/FerretDB/FerretDB/pull/2992
- Add blog post on "Community matters: fireside chat with Artem Ervits, CockroachDB" by @Fashander in https://github.com/FerretDB/FerretDB/pull/3066
- Update Blog Post by @Fashander in https://github.com/FerretDB/FerretDB/pull/3086
- Update tags formatting in writing guide by @Fashander in https://github.com/FerretDB/FerretDB/pull/3097
- Add blog post on "Using Mingo with FerretDB" by @Fashander in https://github.com/FerretDB/FerretDB/pull/3074
- Simplify `checkdocs` linter by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3104
- Update MongoDB comparision blog post by @ptrfarkas in https://github.com/FerretDB/FerretDB/pull/3117
- Update MongoDB comparision blog post by @ptrfarkas in https://github.com/FerretDB/FerretDB/pull/3119
- Add blog post on Grafana Monitoring for FerretDB by @Fashander in https://github.com/FerretDB/FerretDB/pull/3106

### Other Changes 🤖

- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3064
- Mark some tests as failing for SQLite by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3051
- Improve sjson package fuzzing by @quasilyte in https://github.com/FerretDB/FerretDB/pull/3071
- Merges fuzztool into envtool by @Aditya1404Sal in https://github.com/FerretDB/FerretDB/pull/2645
- Do not import `commonerrors` in tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3081
- Remove dead code by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3093
- Allow to change SQLite URI in tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3092
- Replace test doubles with constants by @noisersup in https://github.com/FerretDB/FerretDB/pull/3024
- Improve `checkdocs` linter by @KrishnaSindhur in https://github.com/FerretDB/FerretDB/pull/3095
- Add daily progress principle to `PROCESS.md` by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/3098
- Support `_id` aggregation operators for `$group` stage by @noisersup in https://github.com/FerretDB/FerretDB/pull/3096
- Bump the tools group in /tools with 1 update by @dependabot in https://github.com/FerretDB/FerretDB/pull/3109
- Backport v1.6.1 fixes by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3107
- Support recursive operator calls for `$sum` aggregation accumulator by @noisersup in https://github.com/FerretDB/FerretDB/pull/3116

### New Contributors

- @Aditya1404Sal made their first contribution in https://github.com/FerretDB/FerretDB/pull/2645
- @KrishnaSindhur made their first contribution in https://github.com/FerretDB/FerretDB/pull/3095
- @ptrfarkas made their first contribution in https://github.com/FerretDB/FerretDB/pull/3117

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/47?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.6.1...v1.7.0).

## [v1.6.1](https://github.com/FerretDB/FerretDB/releases/tag/v1.6.1) (2023-07-26)

### Fixed Bugs 🐛

- Fix pushdown for `find` with `filter` and `limit` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3114

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/48?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.6.0...v1.6.1).

## [v1.6.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.6.0) (2023-07-17)

### New Features 🎉

- Implement `killCursors` command by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2939
- Implement `ping` command for SQLite by @noisersup in https://github.com/FerretDB/FerretDB/pull/2965
- Implement `getParameter` method for SQLite by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2985

### Fixed Bugs 🐛

- Ignore `lsid` field in all commands by @b1ron in https://github.com/FerretDB/FerretDB/pull/3010
- Allow `$set` operator to update `_id` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3009
- Apply pushdown for `limit` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2993
- Fix `update` with query operator for `upsert` option by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3028

### Enhancements 🛠

- Add integration tests for `maxTimeMS` in `find`, `aggregate` and `getMore` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2953
- Remove double decoding in unmarshalSingleValue by @quasilyte in https://github.com/FerretDB/FerretDB/pull/3018
- Ignore `count.fields` argument by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3048

### Documentation 📄

- Add blog post on FerretDB release v1.5.0 by @Fashander in https://github.com/FerretDB/FerretDB/pull/2958
- Mention SQLite in README.md by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2968
- Add blog post about using NoSQLBooster with FerretDB by @Fashander in https://github.com/FerretDB/FerretDB/pull/2962
- Update blog post image by @Fashander in https://github.com/FerretDB/FerretDB/pull/3029
- Add a note about setting the stable API version by @b1ron in https://github.com/FerretDB/FerretDB/pull/3035
- Add blog post on "How to run FerretDB on top of StackGres" by @Fashander in https://github.com/FerretDB/FerretDB/pull/2869
- Fix blog post formatting by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3047
- Update database naming restrictions by @b1ron in https://github.com/FerretDB/FerretDB/pull/3042

### Other Changes 🤖

- Move `find` and `aggregation` cursor integration tests to `getMore` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2952
- Make a copy of the `testing.TB` interface by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2987
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2998
- Remove Tigris from documentation and builds by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2999
- Remove Tigris code by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3001
- Remove Tigris from tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3002
- Crush PNG files to make them smaller by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3020
- Update issue URL by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3021
- Move `testutil.TB` to `testtb.TB` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3022
- Move `logout` to `commoncommands` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3019
- Make `task all` run only unit tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3023
- Update closed issue links by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3027
- Unskip `findAndModify` `$set` integration test for `_id` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3025
- Expect `renameCollection` tests failures by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3007
- Fix `killCursors` edge case by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3030
- Fix error checking in backend contracts by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3031
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3034
- Remove `Type()` interface from aggregation stage by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3045
- Remove fixed issue link and clean up integration test provider setup by @chilagrow in https://github.com/FerretDB/FerretDB/pull/3052
- Prepare v1.6.0 release by @AlekSi in https://github.com/FerretDB/FerretDB/pull/3056

### New Contributors

- @quasilyte made their first contribution in https://github.com/FerretDB/FerretDB/pull/3018

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/46?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.5.0...v1.6.0).

## [v1.5.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.5.0) (2023-07-03)

### What's Changed

This release provides beta-level support for the SQLite backend.
There is some missing functionality, but it is ready for early adopters.

This release provides improved cursor support, enabling commands like `find` and `aggregate` to return large data sets much more effectively.

Tigris data users: Please note that this is the last release of FerretDB which includes support for the Tigris backend.
Starting from FerretDB v1.6.0, Tigris will not be supported.
If you wish to use Tigris, please do not update FerretDB beyond v1.5.0.
This and earlier versions of FerretDB with Tigris support will still be available on GitHub.

### New Features 🎉

- Implement `count` for SQLite by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2865
- Enable cursor support for PostgreSQL and SQLite by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2864

### Enhancements 🛠

- Support `find` `singleBatch` and validate `getMore` parameters by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2855
- Support cursors for aggregation pipelines by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2861
- Fix collection name starting with dot validation by @noisersup in https://github.com/FerretDB/FerretDB/pull/2912
- Improve validation for `createIndexes` and `dropIndexes` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2884
- Use cursors in `find` command by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2933

### Documentation 📄

- Add blogpost on FerretDB v1.4.0 by @Fashander in https://github.com/FerretDB/FerretDB/pull/2858
- Add blog post on "Meet FerretDB at Percona University in Casablanca and Belgrade" by @Fashander in https://github.com/FerretDB/FerretDB/pull/2870
- Update supported commands by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2876
- Add blog post "FerretDB Demo: Launch and Test a Database in Minutes" by @Fashander in https://github.com/FerretDB/FerretDB/pull/2851
- Fix Github link for Dance repository by @Matthieu68857 in https://github.com/FerretDB/FerretDB/pull/2887
- Add blog post on "How to Configure FerretDB to work on Percona Distribution for PostgreSQL" by @Fashander in https://github.com/FerretDB/FerretDB/pull/2911
- Update incorrect blog post image by @Fashander in https://github.com/FerretDB/FerretDB/pull/2920
- Crush PNG images by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2931

### Other Changes 🤖

- Add more validation and tests for `$unset` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2853
- Make it easier to debug GitHub Actions by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2860
- Unify tests for indexes by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2866
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2875
- Fix fuzzing corpus collection by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2879
- Add basic tests for iterators by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2880
- Implement basic `insert` support for SAP HANA by @polyal in https://github.com/FerretDB/FerretDB/pull/2732
- Update contributing docs by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2828
- Improve `wire` and `sjson` fuzzing by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2883
- Add operators support for `$addFields` by @noisersup in https://github.com/FerretDB/FerretDB/pull/2850
- Unskip test that passes now by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2885
- Tweak contributing guidelines by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2886
- Add handler's metrics registration by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2895
- Clean-up some code and comments by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2904
- Fix cancellation signals propagation by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2908
- Bump deps, add permissions monitoring by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2930
- Fix integration tests after bumping deps by @noisersup in https://github.com/FerretDB/FerretDB/pull/2934
- Update benchmark to use cursors by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2932
- Set `minWireVersion` to 0 by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2937
- Test `getMore` integration test using one connection pool by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2878
- Add better metrics for connections by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2938
- Use cursors with iterator in `aggregate` command by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2929
- Implement proper response for `createIndexes` by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2936
- Re-implement `DELETE` for SQLite backend by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2907
- Validate database names for SQLite handler by @noisersup in https://github.com/FerretDB/FerretDB/pull/2924
- Add `insert` documents type validation by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2946
- Convert SQLite directory to URI by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2922
- Do not break fuzzing initialization by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2951

### New Contributors

- @Matthieu68857 made their first contribution in https://github.com/FerretDB/FerretDB/pull/2887

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/45?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.4.0...v1.5.0).

## [v1.4.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.4.0) (2023-06-19)

### New Features 🎉

- Implement `$type` aggregation operator by @noisersup in https://github.com/FerretDB/FerretDB/pull/2789
- Implement `$unset` aggregation pipeline stage by @shibasisp in https://github.com/FerretDB/FerretDB/pull/2676
- Implement simple `$addFields/$set` aggregation pipeline stages by @shibasisp in https://github.com/FerretDB/FerretDB/pull/2783
- Implement `createIndexes` for unique indexes by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2814

### Documentation 📄

- Add blog post for FerretDB v1.3.0 by @Fashander in https://github.com/FerretDB/FerretDB/pull/2791
- Add `release` tag to release blog post by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2792
- Add textlint rules for en dashes and em dashes by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2823
- Add Blog Post on Document Databases by @Fashander in https://github.com/FerretDB/FerretDB/pull/2204
- Add user documentation about unique index creation by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2856

### Other Changes 🤖

- Make `testutil.Logger` easier to use by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2790
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2798
- Refactor SQLite handler by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2731
- Merge test workflows to fix coverage calculation by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2801
- Improve `testDistinctCompat` by @noisersup in https://github.com/FerretDB/FerretDB/pull/2782
- Use iterator in `$sum` aggregation accumulator by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2799
- Bump Go to 1.20.5 by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2810
- Fix free monitoring tests for MongoDB 6.0.6 by @jeremyphua in https://github.com/FerretDB/FerretDB/pull/2784
- Bump MongoDB to 6.0.6 by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2727
- Bump MongoDB Go driver by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2817
- Implement `envtool tests shard` command by @kropidlowsky in https://github.com/FerretDB/FerretDB/pull/2773
- Check error message in non compat integration tests by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2806
- Shard integration tests by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2820
- Describe current test naming conventions in the contributing guidelines by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2821
- Add tests for `find`/`getMore` `batchSize` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2825
- Add more test cases for index validation by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2752
- Fix running single test with `task` by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2832
- Refactor `getWholeParamStrict` and `GetScaleParam` functions by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2831
- Prevent tests deadlock when backend is down by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2846
- Fix `unimplemented-non-default` tag usages by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2848
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2849
- Add more tests for `$set` and `$addFields` aggregation stages by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2844
- Improve benchmarks by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2833
- Handle `$type` aggregation operator errors properly by @noisersup in https://github.com/FerretDB/FerretDB/pull/2829

### New Contributors

- @shibasisp made their first contribution in https://github.com/FerretDB/FerretDB/pull/2676

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/44?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.3.0...v1.4.0).

## [v1.3.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.3.0) (2023-06-05)

### New Features 🎉

- Implement positional operator in projection by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2688
- Implement `logout` command by @kropidlowsky in https://github.com/FerretDB/FerretDB/pull/2639

### Fixed Bugs 🐛

- Fix reporting of updates availability by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2653
- Fix `.deb` and `.rpm` package versions by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2725
- Allow query to be type null in `distinct` command by @b1ron in https://github.com/FerretDB/FerretDB/pull/2658
- Fix path collisions for multiple update operators by @noisersup in https://github.com/FerretDB/FerretDB/pull/2713

### Enhancements 🛠

- Fix `_id` formatting in update error messages by @noisersup in https://github.com/FerretDB/FerretDB/pull/2711

### Documentation 📄

- Add release blog post for FerretDB version 1.2.0 by @Fashander in https://github.com/FerretDB/FerretDB/pull/2686
- Update `$project` in Supported Commands by @Fashander in https://github.com/FerretDB/FerretDB/pull/2710
- Add formatter for markdown tables by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2693
- Reformat and lint more documentation files by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2740
- Document aggregation operations by @Fashander in https://github.com/FerretDB/FerretDB/pull/2672
- Improve authentication documentation by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2737

### Other Changes 🤖

- Refactor `gitBinaryMaskParam` function by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2634
- Add `distinct` command errors test by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2687
- Clarify what's left in handling OP_MSG checksum by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2677
- Return a better error for authentication problems by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2703
- Aggregation operators refactor by @noisersup in https://github.com/FerretDB/FerretDB/pull/2664
- Implement `envtool version` command by @jeremyphua in https://github.com/FerretDB/FerretDB/pull/2714
- Make `go test -list=.` work by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2718
- Include Hana in integration tests by @polyal in https://github.com/FerretDB/FerretDB/pull/2715
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2702
- Add `logout` test for all backend by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2726
- Fix telemetry reporter logging by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2707
- Add supported aggregations to the `buildInfo` output by @kropidlowsky in https://github.com/FerretDB/FerretDB/pull/2716
- Add aggregation operator tests by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2724
- Add more consistency to table tests' field names by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2717
- Don't use `sjson.GetTypeOfValue` where it shouldn't be used by @noisersup in https://github.com/FerretDB/FerretDB/pull/2728
- Unify test file names by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2709
- Make `testFindAndModifyCompat` work with `compatTestCaseResultType` by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2739
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2745
- Call `ListSpecifications` driver's method in tests to check indexes by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2746
- Simplify `CountIterator` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2759
- Check for `nil` values in iterators explicitly by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2758
- Trigger GC to run finalizers by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2771
- Update `golangci-lint` config by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2772
- Remove the need to call `DeepCopy` in some places by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2774
- Clean-up `lazyerrors`, use them in more places by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2770
- Replace document slices with iterators by @noisersup in https://github.com/FerretDB/FerretDB/pull/2730
- Fix `findAndModify` tests for MongoDB 6.0.6 by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2779
- Implement a few command stubs by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2777
- Add more handler tests by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2769
- Remove `findAndModify` integration tests with `$` prefixed key for MongoDB 6.0.6 compatibility by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2785

### New Contributors

- @jeremyphua made their first contribution in https://github.com/FerretDB/FerretDB/pull/2714

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/42?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.2.1...v1.3.0).

## [v1.2.1](https://github.com/FerretDB/FerretDB/releases/tag/v1.2.1) (2023-05-24)

### Fixed Bugs 🐛

- Fix reporting of updates availability by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2653

### Other Changes 🤖

- Return a better error for authentication problems by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2703

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/43?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.2.0...v1.2.1).

## [v1.2.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.2.0) (2023-05-22)

### What's Changed

This release includes a highly experimental and unsupported SQLite backend.
It will be improved in future releases.

### Fixed Bugs 🐛

- Fix compatibility with C# driver by @b1ron in https://github.com/FerretDB/FerretDB/pull/2613
- Fix a bug with unset field sorting by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2638
- Return `int64` values for `dbStats` and `collStats` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2642
- Return command error from `findAndModify` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2646
- Fix index creation on nested fields by @wqhhust in https://github.com/FerretDB/FerretDB/pull/2637

### Enhancements 🛠

- Perform `insertMany` in a single transaction by @raeidish in https://github.com/FerretDB/FerretDB/pull/2532
- Relax PostgreSQL connection checks by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2602
- Cleanup `insert` command by @noisersup in https://github.com/FerretDB/FerretDB/pull/2609
- Support dot notation in projection by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2536

### Documentation 📄

- Add FerretDB v1.1.0 release blog post by @Fashander in https://github.com/FerretDB/FerretDB/pull/2594
- Update blog post image for 1.1.0 by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2601
- Add documentation for `.rpm` packages by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2604
- Fix a typo in a blog post by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2611
- Fix typo on RPM package file name by @christiano in https://github.com/FerretDB/FerretDB/pull/2628
- Update documentation formatting by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2640
- Add blog post on "Meteor and FerretDB" by @Fashander in https://github.com/FerretDB/FerretDB/pull/2654

### Other Changes 🤖

- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2592
- Remove `TODO` comment for closed issue by @adetunjii in https://github.com/FerretDB/FerretDB/pull/2573
- Add experimental integration test flag for pushdown sorting by @noisersup in https://github.com/FerretDB/FerretDB/pull/2595
- Extract handler parameters from corresponding structure by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2513
- Add `shell` subcommands (`mkdir`, `rmdir`) in `envtool` by @kropidlowsky in https://github.com/FerretDB/FerretDB/pull/2596
- Add basic postcondition checker for errors by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2607
- Add `sqlite` handler stub by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2608
- Make protocol-level crashes easier to understand by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2610
- Simplify `envtool shell` subcommands by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2614
- Cleanup old Docker images by @wqhhust in https://github.com/FerretDB/FerretDB/pull/2533
- Fix exponential backoff minimum duration by @noisersup in https://github.com/FerretDB/FerretDB/pull/2578
- Fix `count`'s `query` parameter by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2622
- Add a README.md file for assertions by @b1ron in https://github.com/FerretDB/FerretDB/pull/2569
- Use `ExtractParameters` in handlers by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2620
- Verify `OP_MSG` message checksum by @adetunjii in https://github.com/FerretDB/FerretDB/pull/2540
- Separate codebase for aggregation `$project` and query `projection` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2631
- Implement `envtool shell read` subcommand by @wqhhust in https://github.com/FerretDB/FerretDB/pull/2626
- Cleanup projection by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2641
- Add common backend interface prototype by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2619
- Add SQLite handler flags by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2651
- Add tests for aggregation expressions with dots in `$group` aggregation stage by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2636
- Implement some SQLite backend commands by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2655
- Fix tests to assert correct error by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2546
- Aggregation expression refactor by @noisersup in https://github.com/FerretDB/FerretDB/pull/2644
- Move common commands to `commoncommands` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2660
- Add basic observability into backend interfaces by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2661
- Implement metadata storage by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2656
- Add `Query` to the common backend interface by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2662
- Implement query request for SQLite backend by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2665
- Add test case for read in envtools by @wqhhust in https://github.com/FerretDB/FerretDB/pull/2657
- Run integration tests for `sqlite` handler by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2666
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2671
- Create SQLite directory if needed by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2673
- Implement SQLite `update` and `delete` commands by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2674

### New Contributors

- @adetunjii made their first contribution in https://github.com/FerretDB/FerretDB/pull/2573
- @christiano made their first contribution in https://github.com/FerretDB/FerretDB/pull/2628

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/41?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.1.0...v1.2.0).

## [v1.1.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.1.0) (2023-05-09)

### New Features 🎉

- Implement projection fields assignment by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2484
- Implement `$project` pipeline aggregation stage by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2383
- Handle `create` and `drop` commands in Hana handler by @polyal in https://github.com/FerretDB/FerretDB/pull/2458
- Implement `renameCollection` command by @b1ron in https://github.com/FerretDB/FerretDB/pull/2343

### Fixed Bugs 🐛

- Fix `findAndModify` for `$exists` query operator by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2385
- Fix `SchemaStats` to return correct data by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2426
- Fix `findAndModify` for `$set` operator setting `_id` by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2507
- Fix `update` for conflicting dot notation paths by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2521
- Fix `$` path errors for sort by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2534
- Fix empty projections panic by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2562
- Fix `runCommand`'s inserts of documents without `_id`s by @kropidlowsky in https://github.com/FerretDB/FerretDB/pull/2574

### Enhancements 🛠

- Validate `scale` param for `dbStats` and `collStats` correctly by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2418
- Allow database name contain uppercase characters by @syasyayas in https://github.com/FerretDB/FerretDB/pull/2504
- Add identifying Arch Linux version in `hostInfo` command by @kropidlowsky in https://github.com/FerretDB/FerretDB/pull/2525
- Handle absent `os-release` file by @kropidlowsky in https://github.com/FerretDB/FerretDB/pull/2541
- Improve handling of `os-release` files by @kropidlowsky in https://github.com/FerretDB/FerretDB/pull/2553

### Documentation 📄

- Document test script by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2353
- Use `draft` instead of `unlisted` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2372
- Make example docker compose file restart on failure by @noisersup in https://github.com/FerretDB/FerretDB/pull/2376
- Document how to get logs by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2355
- Update writing guide by @Fashander in https://github.com/FerretDB/FerretDB/pull/2373
- Add comments to our documentation workflow by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2390
- Add blogpost: Announcing FerretDB 1.0 GA - a truly Open Source MongoDB alternative by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2397
- Update documentation for index options by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2417
- Add query pushdown documentation by @noisersup in https://github.com/FerretDB/FerretDB/pull/2339
- Update README.md to link to SSPL by @cooljeanius in https://github.com/FerretDB/FerretDB/pull/2420
- Improve documentation for Docker by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2396
- Add more detailed PR guides in CONTRIBUTING.md by @AuruTus in https://github.com/FerretDB/FerretDB/pull/2435
- Remove a few double spaces by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2431
- Add image for a future blog post by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2453
- Add blogpost - Using FerretDB with Studio 3T by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2454
- Fix YAML indentation by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2455
- Update blog post on Using FerretDB with Studio3T by @Fashander in https://github.com/FerretDB/FerretDB/pull/2457
- Document `createIndexes`, `listIndexes`, and `dropIndexes` commands by @Fashander in https://github.com/FerretDB/FerretDB/pull/2488

### Other Changes 🤖

- Allow setting "package" variable with a testing flag by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2357
- Make it easier to use Docker-related Task targets by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2358
- Do not mark released binaries as dirty by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2371
- Make Docker Compose flags compatible by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2377
- Bump dependencies by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2367
- Fix version.txt generation for git tags by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2388
- Fix types order linter by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2391
- Cleanup deprecated errors by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2411
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2408
- Use parallel tests consistently by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2409
- Compress CI artifacts by @noisersup in https://github.com/FerretDB/FerretDB/pull/2424
- Use exponential backoff with jitter by @j0holo in https://github.com/FerretDB/FerretDB/pull/2419
- Add Mergify rules for blog posts by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2434
- Migrate to `pgx/v5` by @craigpastro in https://github.com/FerretDB/FerretDB/pull/2439
- Make it harder to misuse iterators by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2428
- Update PR template by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2441
- Rename testing flag by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2437
- Fix compilation on riscv64 by @afiskon in https://github.com/FerretDB/FerretDB/pull/2456
- Cleanup exponential backoff with jitter by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2443
- Add workaround for CockroachDB issue by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2464
- Implement blog posts previews by @noisersup in https://github.com/FerretDB/FerretDB/pull/2433
- Introduce integration benchmarks by @noisersup in https://github.com/FerretDB/FerretDB/pull/2381
- Add tests to findAndModify on `$exists` operator by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2422
- Bump deps by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2479
- Refactor aggregation by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2463
- Tweak documentation by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2452
- Fix query projection for top level fields by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2386
- Handle `envtool` panic on timeout by @syasyayas in https://github.com/FerretDB/FerretDB/pull/2499
- Enable debugging tracing of SQL queries by @craigpastro in https://github.com/FerretDB/FerretDB/pull/2467
- Update blog file names to match with slug by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2497
- Add benchmark for replacing large document by @noisersup in https://github.com/FerretDB/FerretDB/pull/2482
- Add more documentation-related items to definition of done by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2494
- Return unsupported operator error for `$` projection operator by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2512
- Use `update_available` from Beacon by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2496
- Use iterator in aggregation stages by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2480
- Increase timeout for tests by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2508
- Add `InsertMany` benchmark by @raeidish in https://github.com/FerretDB/FerretDB/pull/2518
- Add coveralls.io integration by @noisersup in https://github.com/FerretDB/FerretDB/pull/2483
- Add linter for checking blog posts by @raeidish in https://github.com/FerretDB/FerretDB/pull/2459
- Add a YAML formatter by @wqhhust in https://github.com/FerretDB/FerretDB/pull/2485
- Fix `collStats` for Tigris by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2520
- Small addition to YAML formatter usage by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2524
- Cleanup of blog post linter for slug by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2526
- Pushdown simplest sorting for `find` command by @noisersup in https://github.com/FerretDB/FerretDB/pull/2506
- Move `handlers/pg/pjson` to `handlers/sjson` by @craigpastro in https://github.com/FerretDB/FerretDB/pull/2531
- Check test database name length in compat test setup by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2527
- Document `not ready` issues label by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2544
- Remove version and name assertions in integration tests by @raeidish in https://github.com/FerretDB/FerretDB/pull/2552
- Add helpers for iterators and generators by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2542
- Do various small cleanups by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2561
- Pushdown simplest sorting for `aggregate` command by @noisersup in https://github.com/FerretDB/FerretDB/pull/2530
- Move handlers parameters to common by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2529
- Use our own Prettier Docker image by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2535
- Improve fuzzing with recorded seed data by @fenogentov in https://github.com/FerretDB/FerretDB/pull/2392
- Add proper CLI to `envtool` - `envtool setup` subcommand by @kropidlowsky in https://github.com/FerretDB/FerretDB/pull/2570
- Recover from more errors, close connection less often by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2564
- Tweak issue templates and contributing docs by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2572
- Refactor integration benchmarks by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2537
- Do panic in integration tests if connection can't be established by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2577
- Small refactoring by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2575
- Merge `no ci` label into `not ready` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2580

### New Contributors

- @cooljeanius made their first contribution in https://github.com/FerretDB/FerretDB/pull/2420
- @j0holo made their first contribution in https://github.com/FerretDB/FerretDB/pull/2419
- @AuruTus made their first contribution in https://github.com/FerretDB/FerretDB/pull/2435
- @craigpastro made their first contribution in https://github.com/FerretDB/FerretDB/pull/2439
- @afiskon made their first contribution in https://github.com/FerretDB/FerretDB/pull/2456
- @syasyayas made their first contribution in https://github.com/FerretDB/FerretDB/pull/2499
- @raeidish made their first contribution in https://github.com/FerretDB/FerretDB/pull/2518
- @polyal made their first contribution in https://github.com/FerretDB/FerretDB/pull/2458
- @wqhhust made their first contribution in https://github.com/FerretDB/FerretDB/pull/2485

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/40?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v1.0.0...v1.1.0).

## [v1.0.0](https://github.com/FerretDB/FerretDB/releases/tag/v1.0.0) (2023-04-03)

### What's Changed

We are delighted to announce the release of FerretDB 1.0 GA!

### New Features 🎉

- Support `$sum` accumulator of `$group` aggregation by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2292
- Implement `createIndexes` command by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2244
- Add basic `getMore` command by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2309
- Implement `dropIndexes` command by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2313
- Implement `$limit` aggregation pipeline stage by @noisersup in https://github.com/FerretDB/FerretDB/pull/2270
- Add partial support for `collStats`, `dbStats` and `dataSize` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2322
- Implement `$skip` aggregation pipeline stage by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2310
- Implement `$unwind` aggregation pipeline stage by @noisersup in https://github.com/FerretDB/FerretDB/pull/2294
- Support `count` and `storageStats` fields in `$collStats` aggregation pipeline stage by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2338

### Fixed Bugs 🐛

- Fix dot notation negative index errors by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2246
- Apply `skip` before `limit` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2351

### Documentation 📄

- Update supported command for `$sum` aggregation operator by @chilagrow in https://github.com/FerretDB/FerretDB/pull/2318
- Add supported shells and GUIs images by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2323
- Publish FerretDB v0.9.4 blog post by @Fashander in https://github.com/FerretDB/FerretDB/pull/2268
- Use dashes instead of underscores or spaces by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2329
- Update documentation sidebar by @Fashander in https://github.com/FerretDB/FerretDB/pull/2347
- Update FerretDB descriptions by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2281
- Improve flags documentation by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2331
- Describe supported fields for `$collStats` aggregation stage by @rumyantseva in https://github.com/FerretDB/FerretDB/pull/2352

### Other Changes 🤖

- Use iterators for `sort`, `limit`, `skip`, and `projection` by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2254
- Bump dependencies by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2307
- Improve resource tracking by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2319
- Add tests for `find`'s and `count`'s `skip` argument by @w84thesun in https://github.com/FerretDB/FerretDB/pull/2325
- Close iterator properly by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2333
- Improve large numbers initialization in test data by @noisersup in https://github.com/FerretDB/FerretDB/pull/2324
- Ignore `unique` index option for now by @AlekSi in https://github.com/FerretDB/FerretDB/pull/2350

[All closed issues and pull requests](https://github.com/FerretDB/FerretDB/milestone/39?closed=1).
[All commits](https://github.com/FerretDB/FerretDB/compare/v0.9.4...v1.0.0).

## Older Releases

See https://github.com/FerretDB/FerretDB/blob/v1.0.0/CHANGELOG.md.
