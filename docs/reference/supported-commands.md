---
sidebar_position: 1
description: This is a list of all supported commands in FerretDB
---

# Supported commands

<!--
Use ⚠️ for commands and arguments that are implemented with major limitations,
or (safely) ignored.
Use ❌ for commands and arguments that are not implemented at all.
-->

:::note This build (FerretDB v1, SQLite)

This is the FerretDB v1 (SQLite) fork. On top of upstream FerretDB v1.24.2 it adds,
among other things: a single-node replica-set handshake with automatic oplog
creation (`replSetInitiate`, `replSetGetStatus`, `replSetGetConfig`, replica-set
`hello`/`isMaster` fields) so MongoDB-wire clients can tail changes instead of
polling; the aggregation operators `$eq`, `$ne`, `$or`, `$ifNull`,
`$anyElementTrue`, `$objectToArray`, `$map` and the equality-join `$lookup` stage;
and the `throttle` self-throttling extension command (see the end of this page).
The authoritative, dated list is in the CHANGELOG; the ROADMAP has the full
comparison with upstream. FerretDB v1 (SQLite) is a general-purpose MongoDB 7
replacement, comparable to FerretDB v2 (PostgreSQL).

:::

## Query commands

| Command         | Argument                   | Status | Comments                                                  |
| --------------- | -------------------------- | ------ | --------------------------------------------------------- |
| `delete`        |                            | ✅     | Basic command is fully supported                          |
|                 | `deletes`                  | ✅     |                                                           |
|                 | `comment`                  | ⚠️     |                                                           |
|                 | `let`                      | ⚠️     | Unimplemented                                             |
|                 | `ordered`                  | ✅     |                                                           |
|                 | `writeConcern`             | 🟡     | See [CRUD write concern](#crud-write-concern) |
|                 | `q`                        | ✅     |                                                           |
|                 | `limit`                    | ✅     |                                                           |
|                 | `collation`                | 🟡     | Supports binary collation and [locale-aware deletes](#locale-aware-deletes).         |
|                 | `hint`                     | 🟡     | Supports [index names and key patterns](#index-hints-with-collation). |
| `find`          |                            | ✅     | Eligible literal `_id` lookups validate the sort specification and skip sort-key generation for a single match. |
|                 | `filter`                   | ✅     | Dotted null equality matches missing document branches, including queries through explicit array positions. A terminal position that selects an array compares it as a whole value. Empty intermediate arrays contribute no match. The same traversal applies to explicit equality, null-inclusive bounds, membership, and field-level `$not` containing any of those null comparisons. Dotted scalar, array, and embedded-document equality, membership, ranges, regex, and `$exists` use canonical array positions and literal numeric field names. [Proximity queries](../aggregation-operations/aggregation-stages.md#proximity-queries-with-find) support `$near`, `$nearSphere`, and the legacy `$geoNear` alias. FerretDB checks geospatial index eligibility and computes distances in the query handler. MySQL and MariaDB evaluate code-with-scope equality, inequality, and membership using the BSON matcher. |
|                 | `sort`                     | ✅     | `$natural: 1` and `$natural: -1` use storage order on SQLite document collections, PostgreSQL heap collections, MySQL and MariaDB collections with record IDs, shared SQL backends, and supported capped collections. Legacy MySQL and MariaDB tables receive record IDs during initialization when the connection can alter the tables. Shared SQL backends use their assigned record IDs. PostgreSQL heap order can change when rows are updated or moved. |
|                 | `projection`               | ✅     | Fields, dot notation, and the `$`, `$slice`, `$elemMatch` and `$meta` operators |
|                 | `hint`                     | ⚠️     | Supports `$natural` on collections with storage-order scans. SQLite, native PostgreSQL, MySQL, MariaDB, and shared SQL storage honor names and ordered key patterns for visible regular B-tree indexes with binary or [locale-aware comparisons](#index-hints-with-collation). Without an explicit `sort`, ordinary hinted cursors return documents in BSON index-key order. Large sorts use temporary storage. SQLite and shared SQL support [partial B-tree hints](#partial-index-reads-on-sqlite-and-shared-sql). SQLite, MySQL, MariaDB, and native PostgreSQL also accept visible hashed-index hints by name or key pattern for find. PostgreSQL chooses the physical access plan for the resulting SQL predicates. Hashed fields in explicit bounds take raw hash keys, such as the BSON long returned by `$toHashedIndexKey`. Numeric hash endpoints can use a physical range seek when their exact ceiling fits in a signed 64-bit integer and both endpoints fix any preceding fields to the same values. Native PostgreSQL also restricts reads to the indexed documents when a hint names a sparse B-tree or supplies its ordered key pattern. MySQL, MariaDB and shared SQL storage apply the same sparse membership test to hinted scans. Shared SQL storage applies ordinary, sparse and partial bounds to candidate documents before skip and limit. Backends without named and key-pattern hint support ignore those hints. Proximity queries validate explicit index names and key patterns against eligible geospatial indexes. They reject `$natural` hints. |
|                 | `skip`                     | ⚠️     |                                                           |
|                 | `limit`                    | ✅     |                                                           |
|                 | `batchSize`                | ✅     |                                                           |
|                 | `singleBatch`              | ✅     |                                                           |
|                 | `comment`                  | ⚠️     |                                                           |
|                 | `maxTimeMS`                | ✅     |                                                           |
|                 | `readConcern`              | ⚠️     | [Local reads](#read-concern) |
|                 | `max`                      | 🟡     | Exclusive upper bound for a hinted SQLite, native PostgreSQL, MySQL, MariaDB, or shared SQL B-tree index with binary or [locale-aware bounds](#locale-aware-index-bounds). Supply all index fields in key-pattern order. These backends check exact BSON bounds on candidate documents. With binary collation, a BSON Symbol can replace either or both string endpoints. Symbols and strings with identical text compare equally, including at the inclusive minimum and exclusive maximum. For binary indexes, SQLite, MySQL, and MariaDB can seek when both leading endpoints are strings, ObjectIDs, Booleans, dates, or timestamps of the same type. Shared unescaped string prefixes narrow the seek. Native PostgreSQL can seek on JSONB B-tree keys for finite numeric, Boolean, date, timestamp, string, and ObjectID endpoints. It also narrows compound scans whose two bounds share a leading MinKey or MaxKey. String and ObjectID bounds use the full JSONB string band when the database collation is locale-sensitive. String bounds containing a NUL also use that band. Exact BSON checks retain correct multikey and numeric comparison semantics. Empty arrays generate the BSON undefined index key. Ordinary cursors without an explicit `sort` order matches by each document’s first BSON key inside the range. Large sorts use temporary storage. |
|                 | `min`                      | 🟡     | Inclusive lower bound for a hinted SQLite, native PostgreSQL, MySQL, MariaDB, or shared SQL B-tree index with binary or [locale-aware bounds](#locale-aware-index-bounds). The hint is required even with an `_id` equality filter. Supply all index fields in key-pattern order. A numeric path component selects an existing array position, with literal child-field lookup when that position is absent. Use an explicit `sort` when result order matters. |
|                 | `returnKey`                | ⚠️     | Collection scans, ordinary and spatial keys                                             |
|                 | `showRecordId`             | ✅     |                                                           |
|                 | `tailable`                 | ✅     |                                                           |
|                 | `oplogReplay`              | ⚠️     | Ignored                                                   |
|                 | `noCursorTimeout`          | ✅     | Opts out of the ten-minute idle timeout for sessionless cursors. Active batches do not count as idle time. Session expiry or termination closes session-bound cursors. |
|                 | `awaitData`                | ✅     |                                                           |
|                 | `allowPartialResults`      | ❌     | Unimplemented                                             |
|                 | `collation`                | 🟡     | Supports binary collation and [locale-aware find comparisons](#locale-aware-find-comparisons).         |
|                 | `allowDiskUse`             | ⚠️     | Ignored                                                   |
|                 | `let`                      | ✅     | Command constants are available in `$expr` filters and computed projections. |
| `findAndModify` |                            | ✅     | Basic command is fully supported                          |
|                 | `query`                    | ✅     |                                                           |
|                 | `sort`                     | ✅     |                                                           |
|                 | `remove`                   | ✅     |                                                           |
|                 | `update`                   | ✅     |                                                           |
|                 | `new`                      | ✅     |                                                           |
|                 | `upsert`                   | ✅     |                                                           |
|                 | `bypassDocumentValidation` | ⚠️     | Checked for local SCRAM write privileges                   |
|                 | `writeConcern`             | 🟡     | See [CRUD write concern](#crud-write-concern) |
|                 | `maxTimeMS`                | ✅     |                                                           |
|                 | `collation`                | 🟡     | Supports binary collation and [locale-aware updates](#locale-aware-updates).         |
|                 | `arrayFilters`             | ❌     | Unimplemented                                             |
|                 | `hint`                     | 🟡     | Supports [index names and key patterns](#index-hints-with-collation). |
|                 | `comment`                  | ⚠️     |                                                           |
|                 | `let`                      | ⚠️     | Unimplemented                                             |
| `getMore`       |                            | ✅     | Requires the same logical session as the originating command. |
|                 | `batchSize`                | ✅     | Caps the number of documents. Batches target 16 MiB of BSON, including when no count is supplied. |
|                 | `maxTimeMS`                | ✅     | Sets the wait time for awaitable cursors. Ordinary cursors use the originating `find` or `aggregate` time budget across active batches. |
|                 | `comment`                  | ⚠️     | Unimplemented                                             |
| `insert`        |                            | ✅     | Basic command is fully supported                          |
|                 | `documents`                | ✅     |                                                           |
|                 | `ordered`                  | ✅     |                                                           |
|                 | `bypassDocumentValidation` | ⚠️     | Checked for local SCRAM write privileges                   |
|                 | `comment`                  | ⚠️     | Ignored                                                   |
|                 | `writeConcern`             | 🟡     | See [CRUD write concern](#crud-write-concern) |
| `update`        |                            | ✅     | Basic command is fully supported                          |
|                 | `updates`                  | ✅     |                                                           |
|                 | `ordered`                  | ⚠️     | Ignored                                                   |
|                 | `writeConcern`             | 🟡     | See [CRUD write concern](#crud-write-concern) |
|                 | `bypassDocumentValidation` | ⚠️     | Checked for local SCRAM write privileges                   |
|                 | `comment`                  | ⚠️     |                                                           |
|                 | `let`                      | ⚠️     | Unimplemented                                             |
|                 | `q`                        | ✅     |                                                           |
|                 | `u`                        | ⚠️     | [Issue](https://github.com/FerretDB/FerretDB/issues/2742) |
|                 | `c`                        | ⚠️     | Unimplemented                                             |
|                 | `upsert`                   | ✅     |                                                           |
|                 | `multi`                    | ✅     |                                                           |
|                 | `collation`                | 🟡     | Supports binary collation and [locale-aware updates](#locale-aware-updates).         |
|                 | `arrayFilters`             | ⚠️     | Unimplemented                                             |
|                 | `hint`                     | 🟡     | Supports [index names and key patterns](#index-hints-with-collation). |

### Embedded NUL in PostgreSQL

The PostgreSQL backend preserves U+0000 in BSON string values, including
string IDs, array elements, nested documents, Symbols, JavaScript,
Code with Scope and DBPointer namespaces. For example, these two IDs
identify different documents.

```js
db.samples.insertMany([
  { _id: "a\u0000b", labels: ["left\u0000right"] },
  { _id: "a\\u0000b", labels: ["literal escape"] }
])
db.samples.find({ labels: { $in: ["left\u0000right"] } })
```

The first ID contains a NUL byte. The second contains a literal backslash
followed by `u0000`. BSON field names still cannot contain NUL.

PostgreSQL JSONB cannot store a NUL in a string. FerretDB stores affected
values as a `$nul` object containing hexadecimal UTF-8 bytes and uses the
BSON schema to restore their type. Ordinary strings retain their existing
representation. No rewrite of existing rows is required. Upgrade all
readers before writing these values because older versions cannot decode
the new representation.

Hashed indexes use the original bytes. String range scans include encoded
values as candidates and check the bounds in BSON order. Dotted equality
and membership filters with NUL may require additional reads.

### Null and BSON undefined in indexed queries

`{ v: { $in: [null] } }` matches a missing field, an explicit null, or
an array containing null. It excludes BSON undefined (type 6), an empty
array, and an array containing only undefined. The same rule applies to
a nested field such as `"nested.v"`.

Use `{ v: { $type: "undefined" } }` to find legacy undefined values,
including array elements. Use `{ v: { $exists: false } }` to find only
documents where the field is absent.

An `$expr` filter uses aggregation comparisons. For example,
`{ $expr: { $in: ["$v", [null]] } }` matches an explicit null and skips
documents where `v` is absent. A missing operand compares equal to BSON
undefined and sorts before null in these comparisons.

### HANA DocStore index statistics

The `hana` backend reports process-local logical hash index probes through
`$indexStats`. The separate `hana-sql` backend uses [shared SQL statistics](#shared-sql-index-statistics).

```javascript
db.items.createIndex({ sku: 1 }, { name: "sku_1" })
db.items.find({ sku: { $in: ["A", "B"] } }).toArray()
db.items.aggregate([{ $indexStats: {} }, { $match: { name: "sku_1" } }])
```

A successful query that sends a scalar equality, `$eq` or supported `$in`
to DocStore counts once, even if it matches no documents. When several
visible hash indexes qualify, FerretDB credits the first by index name.
These counts measure eligible predicates. HANA's optimizer may use a
different physical plan. Range-only filters, untracked internal reads and
hidden indexes receive no credit. Logical text definitions appear with
zero hash probes.

Counts start at backend startup and reset on restart, index replacement
or an observed visibility change. The collection UUID and native index
object ID distinguish reused names. Tracking adds catalog reads before
eligible queries. If a tracking lookup fails, the document read can still
succeed without a count. Live DocStore verification is pending.

### Shared SQL index statistics

On shared SQL backends, including Turso and DuckDB, use the following
pipeline to inspect a collection’s logical index access counts.

```javascript
db.items.aggregate([
  { $indexStats: {} },
  { $project: { name: 1, accesses: 1 } },
  { $sort: { "accesses.ops": -1 } }
])
```

Each backend instance tracks its own queries. `accesses.ops` counts a
logical index at most once per query, even for repeated range bounds or
multiple branches of a hash union. Indexed write selectors count too.
Explain and internal TTL cleanup reads are excluded. SQL engines share
physical tables across collections, so these counts describe the paths
selected by FerretDB and can differ from physical SQL scan counts.

Direct string and ObjectId lookups count toward `_id_`. Numeric identity
comparisons can require a collection scan across BSON numeric types.
Ordinary equality and range probes sharing a leading field count toward
the shortest eligible visible index, breaking ties by name. Explicit hints,
sparse and partial membership scans, and hash lookups use the selected index.

`accesses.since` starts at backend startup for existing indexes or local
creation for new ones. Renames preserve counts. Recreating an index,
setting its TTL or changing its visibility resets its counter. A visibility
no-op preserves it. Restarting the instance resets all counts.

When several instances share a catalog, each counts only its own reads.
An instance detects another instance’s TTL and visibility edits or
same-name index replacements when it next reads the index definition.
A new collection UUID also separates the old and new `_id_` counters.
For these changes, `accesses.since` can reflect the time this instance
observed the change.

Automatic and hinted secondary index plans read the collection UUID and
index definitions in one SQL statement. If a peer renames a collection and
reuses its name before the first probe is counted, the probe follows the
UUID captured during planning. This records the logical plan. The document
read runs separately and can see later changes. Direct document-key probes
that bypass the index catalog still need a separate UUID lookup.

When another instance renames a collection within the database, counters
follow its UUID on the next indexed read or statistics request. If the old
name already points to a different UUID, FerretDB reads the database’s
collection list to locate the original collection. The replacement starts
with independent counts. Renaming over a target discards the target’s counts.

Existing definitions remain readable. To detect replacements reliably,
upgrade all writers so they store the internal index identity. Once a probe
or statistics request observes a replacement, a late probe using the old
definition cannot reset the replacement’s count. For a query using several
indexes, probes of unchanged indexes with matching identities still count.
A statistics request retries a conflicting catalog read up to twice.
Queries racing a catalog change can still go uncounted, particularly
when a writer omits index identities.

### Expression validation in read filters

The `find`, `count` and `distinct` commands and the aggregation stage
`$match` check `$expr` before scanning,
including inside `$and`, `$or` and `$nor`. The same checks apply to
`explain` with `queryPlanner` verbosity. An empty collection or a matching
earlier branch cannot hide an unknown variable, a malformed field path,
an invalid argument count or a constant division by zero.

For example, `{ $expr: { $gt: ["$qty"] } }` fails with 16020 because
`$gt` needs two operands. A field-dependent division such as
`{ $expr: { $divide: ["$total", "$qty"] } }` checks the divisor when
the expression runs on a document. Ordinary selector values and strings
inside `$literal` remain data.

### Expression validation in write filters

`update`, `delete` and both the update and remove forms of `findAndModify`
check `$expr` after binding command variables and before scanning. For
example, with `let: { divisor: 0 }`, a selector containing
`{ $expr: { $divide: [1, "$$divisor"] } }` fails with code 2 even if
an index rules out every document. A division that depends on a document
field runs only when the expression is evaluated.

For update and delete batches, inspect `writeErrors[].index` for the
zero-based statement position. Ordered batches stop at the first failure.
With `ordered: false`, valid statements can still run after a filter
error. `findAndModify` and single-statement `explain` report the error
directly on the command. Explain performs no writes.

### Field existence and sparse indexes

Use Boolean operands for `$exists`. A field containing `null`, `false` or
an empty array still exists. On a dotted path such as `"items.tag"`,
one array element with a `tag` field is enough. Use `"items.0.tag"`
to check the first element in an array of documents.

The matcher converts non-Boolean operands using BSON truth values.
Numeric zero, including Decimal128 zero, `null` and BSON undefined
select missing fields. Nonzero numbers, strings (including `""` and
`"false"`), arrays and documents select present fields. For example,
`{ "items.tag": { $exists: 1 } }` can use a sparse index on that path.
A query for missing fields alone cannot use that index to find documents
without entries.

Sparse index selection also recognizes `$type`, `$size`, `$mod` and
`$elemMatch` on an indexed field. The planner can follow a child field
through an array of documents. For example, this query requires an
index entry for `items.sku`.

```javascript
db.orders.createIndex({ "items.sku": 1 }, { sparse: true });
db.orders.find({ items: { $elemMatch: { sku: "A" } } }).explain("executionStats")
```

With `$or` inside `$elemMatch`, every branch must require an indexed
field. Replacing `{ sku: "A" }` with `{ sku: null }` allows an item with
no SKU, so the planner skips this index.

Inside `$elemMatch`, `"01"` is a literal name. A canonical number such
as `"1"` can also mean the second slot in a nested array. For example,
both documents below match `{ a: { $elemMatch: { "1": 2 } } }`.

```javascript
{ a: [{ "1": 2, tag: true }] }
{ a: [[0, 2]] }
```

Only the first document contributes a key to a sparse index on `a.1`.
FerretDB therefore skips that index for this query. Adding `tag: true`
inside the same `$elemMatch` requires a document and allows the index.
Adding `tag: null` still allows a missing field. For these ambiguous
paths, compare results with a MongoDB collection scan using
`.hint({ $natural: 1 })`. In tests with MongoDB 8.0.40 and 9.0.9,
automatic index selection could omit the nested array.

### Array and document range predicates

For an array bound, FerretDB compares the whole field array and each
direct child array in BSON order. For example, `{ v: [[1]] }` matches
both `{ v: { $lt: [2] } }` and `{ v: { $gt: [2] } }`. The child `[1]`
is less than `[2]`, while the outer array starts with an array, which
sorts after a number. The comparison does not recursively flatten
the field. A document bound compares complete documents, including
field order and the BSON types of their values.

### MinKey and MaxKey range predicates

The query operators `$gt`, `$gte`, `$lt` and `$lte` compare across BSON
types when the operand is MinKey or MaxKey. For example,
`{ v: { $gt: MinKey() } }` matches a missing field, null, an empty array
and even `[MinKey()]`. It excludes a field whose value is MinKey itself.
The array also matches `{ v: { $lte: MinKey() } }` because a direct element
equals the bound. MaxKey works symmetrically. Use `$exists: true` alongside
the range predicate when the field must be present.

### Locale-aware find comparisons

Use `collation` on `find` to compare and sort strings with
the locale tables used by FerretDB's collated indexes. For example,
the following query matches both `École` and `ECOLE`. Numeric ordering
places `item2` before `item10`.

```javascript
db.schools.find({ name: "ecole" }, { name: 1, label: 1 })
  .collation({ locale: "en", strength: 1, numericOrdering: true })
  .sort({ label: 1 })
```

FerretDB compares private copies and returns the original spelling.
It applies the locale before choosing an array's sort key. The same
rules apply to subsequent cursor batches and `explain` execution stats.
Locale-aware finds scan candidates and sort in the handler, which can
use more memory and CPU than binary comparisons. Explicit
`{ locale: "simple" }` retains normal binary index planning.

Supported predicates include equality, ranges, membership, logical
groups, `$exists`, `$size`, `$all`, `$elemMatch` and supported `$expr`
expressions. You can also combine a locale-aware comparison with `$type`,
`$mod`, `$bitsAllClear`, `$bitsAllSet`, `$bitsAnyClear`, `$bitsAnySet`,
`$geoWithin`, `$within` or `$geoIntersects`. These predicates inspect the
original BSON values. Type names and geometry keywords remain case-sensitive.
The query also accepts `$comment` and `$sampleRate`.

```javascript
db.schools.find({
  name: { $type: "string", $eq: "ecole" },
  flags: { $bitsAllSet: 5 },
  location: { $geoWithin: { $centerSphere: [[0, 0], 0.01] } }
}).collation({ locale: "en", strength: 1 })
```

This query accepts both `École` and `ECOLE` when bits 0 and 2 are set
and the point lies within 0.01 radians of the origin.

Combine `$expr` with field predicates at the query root or
inside `$and`, `$or` and `$nor`. For example, this filter matches an
`OPEN` school with label `Item2` and excludes one with label `Item20`.

```javascript
db.schools.find({
  status: "open",
  $expr: { $lt: ["$label", "Item10"] }
}).collation({ locale: "en", strength: 1, numericOrdering: true })
```

Find command `let` expressions and computed projections use the same
locale, including comparisons evaluated before the scan. Use the
[listed aggregation expressions](#locale-aware-grouping-and-ranking)
in computed fields. Array projections support `$slice`, `$elemMatch` and
positional `$`. For example, given `items: ["Item10", "Item2", "ITEM2"]`,
this query returns `items: ["Item2"]` and `lowest: "Item2"`.

```javascript
db.schools.find(
  { items: "item2" },
  { _id: 0, "items.$": 1, lowest: { $min: "$items" } }
).collation({ locale: "en", strength: 1, numericOrdering: true })
```

A computed projection such as
`db.orders.find({}, { "items.sample": { $rand: {} }, "items.codes": "$items.code" })`
draws a separate sample for each item. Every item receives the same list
of codes from the original order. Nested arrays keep their shape. An
empty array has no destinations, so document-dependent expressions for
its children do not run.

Use ordinary field sorts or a `textScore` sort with `$text`. Locale-aware
finds support `returnKey` and projections for `textScore`, `indexKey`,
`sortKey` and `recordId`. Custom `backwards` ordering remains unsupported. Locale tables can differ from MongoDB's ICU version.
The option applies to the individual command.

### Automatic selection of collated indexes

An unhinted `find` on an ordinary collection can use a visible B-tree
index with the same effective collation as the query. For example, the
following query can use both fields of the compound index.

```javascript
const rules = { locale: "en", strength: 1, numericOrdering: true };
db.schools.createIndex(
  { name: 1, label: 1 },
  { name: "by_label", collation: rules }
);
db.schools.find({ name: "ecole", label: { $gte: "item2" } })
  .collation(rules)
  .sort({ label: 1 })
  .explain("executionStats")
```

Look for `queryPlanner.collatedIndex` to see which index FerretDB selected.
The planner favors longer equality prefixes, compatible sorts, more
constrained fields, then shorter indexes and catalog order. It considers
string equality, `$eq`, string-only `$in`, range comparisons and matching
sorts on top-level fields and dotted paths. A sort can start after equality fields.

FerretDB checks expanded index keys before counting candidates and
rechecks the full filter on the original documents. Different elements
of an array can satisfy opposite ends of a range, so only one end narrows
the index scan. `executionStats.nCandidatesRead` counts documents passed
to the handler. The SQL engine can still scan additional rows, and the
handler applies explicit sorts.

For a compound index on `items.name` and `items.city`, predicates on the
two paths can match different array elements. FerretDB narrows the scan
using the first path and checks both on the document. Use
`{ items: { $elemMatch: { name: "ecole", city: "paris" } } }` to require
one item to match both conditions and allow both index keys to narrow
the scan.

A sparse index is eligible when the query requires an indexed field to
exist. A partial index is eligible when every match must satisfy the
partial filter. For example, with numeric ordering and strength 1,
`OPEN10` meets the following index condition and `OPEN2` does not.

```javascript
const order = { locale: "en", strength: 1, numericOrdering: true };
db.schools.createIndex({ label: 1 }, {
  name: "active",
  collation: order,
  partialFilterExpression: { state: { $gte: "open10" } }
});
db.schools.find({ label: "a", state: "OPEN10" }).collation(order)
  .explain("executionStats")
```

Omitting `state` or using `{ $in: ["OPEN2", "OPEN10"] }` prevents
automatic selection of this partial index. An explicit hint restricts
the scan to index members even if the query could match other documents.
Automatic selection skips hidden and specialized indexes, natural-order
scans, capped collections and time series. A query with no eligible index
retains its locale-aware comparisons.

### Index hints with collation

Use an index name or key pattern with `find`, `count`, `distinct`, supported
aggregation pipelines, `update`, `findAndModify` and `delete`. For example,
given an ordinary index on `district`, use the following query to select
its entries and compare school names using French rules.

```javascript
db.schools.find({ name: "ecole" })
  .hint({ district: 1 })
  .collation({ locale: "fr", strength: 1 })
```

The index determines which documents are candidates. FerretDB applies
locale comparisons to those candidates. A sparse index on `district`
can exclude schools missing that field, even when their names match.
This also affects writes. Preview a single write using `explain` with
`executionStats` before using a sparse hint.

For update and delete batches, put `hint` inside each statement alongside
`q`. A missing index on an existing collection returns error 2. An
unordered batch can continue with the next statement. Index support
depends on the backend. A locale-aware query can scan an ordinary index
without requiring an index built with that locale. For a range with string endpoints,
use a matching collated index.

### Locale-aware index bounds

Specify an index by name or key pattern. Use the same collation when
creating the index and when requesting a range on it.

```javascript
const locale = { locale: "en", strength: 1, numericOrdering: true };
db.schools.createIndex({ name: 1 }, { name: "localized", collation: locale });
db.schools.find({})
  .hint("localized")
  .collation(locale)
  .min({ name: "ecole2" })
  .max({ name: "ecole12" })
```

This includes `ECOLE2` and `École10` and excludes `École12`. The lower
endpoint is inclusive and the upper endpoint is exclusive in index order.
String, document and array bounds require matching index and query
collations. A mismatch returns error 51174. Equal or reversed endpoints
after comparison return 51175.

For compound indexes, supply every field in index order, respecting
descending directions. For arrays, the first qualifying index key
determines the document's position when no explicit sort is given.
FerretDB compares locale keys after reading index candidates, so a
collated range can scan more entries than a binary range. Results retain
the original BSON values. Explicit bounds still require a hint.

### Regex filters with collation

Regular expressions match the original text. Collation governs ordinary
comparisons, including those on the same field. For example, English
strength 1 makes both `École` and `ECOLE` equal to `ecole`, but only
`École` also matches the prefix in this query.

```javascript
db.schools.find({
  name: { $eq: "ecole", $regex: "^É" }
}).collation({ locale: "en", strength: 1 })
```

Use the regex option `i` for case-insensitive pattern matching. Regex
operands inside `$in`, `$nin`, `$not`, `$all` and `$elemMatch` follow the
same rule. The expressions `$regexMatch`, `$regexFind` and `$regexFindAll`
also use the original input, so match text and positions refer to the
stored string.

### Locale-aware tailable cursors

On a capped collection, use `tailable: true` and omit the sort or specify
`{ $natural: 1 }`. Field sorts and reverse traversal are unsupported because
the cursor resumes in insertion order. For example, on a capped `events`
collection, this command matches both `École` and `ECOLE`.

```javascript
const tail = db.runCommand({
  find: "events", tailable: true, awaitData: true,
  filter: { school: "ecole" },
  projection: { school: 1, second: { $eq: ["$label", "item2"] } },
  collation: { locale: "en", strength: 1 }
})
db.runCommand({
  getMore: tail.cursor.id, collection: "events", maxTimeMS: 1000
})
```

The cursor keeps the original collation for filtering and projection.
An empty batch with a nonzero cursor ID means the cursor can be polled
again. Omit `awaitData` for immediate polls and omit `maxTimeMS` on those
`getMore` calls. Close the cursor when finished.

### Locale-aware updates

Use the [find comparison rules](#locale-aware-find-comparisons) to select
documents for `updateOne`, `updateMany`, and `findAndModify`. For example,
when two matching schools have codes `item10` and `item2`, numeric ordering
selects `item2` first. The stored name keeps its original spelling.

```javascript
db.schools.findOneAndUpdate(
  { name: "ecole" },
  { $set: { reviewed: true } },
  {
    sort: { code: 1 },
    collation: { locale: "fr", strength: 1, numericOrdering: true },
    returnDocument: "after"
  }
)
```

The same sort and filter apply when removing a document with
`findAndModify`. An upsert checks for a locale match before inserting.
Use `explain` with `executionStats` on a single operation to preview its
counts without writing.

Each entry in an `update` batch has its own collation. The locale applies
to supported pipeline comparisons, positional matches, array filters,
`$min`, `$max`, `$addToSet`, `$pull`, `$pullAll` and `$push` sorting.
For example, adding `"ecole"` to a set containing `"École"` with the
French collation above leaves the existing value intact. Omit collation
for binary comparisons. Each update can specify its own [index hint](#index-hints-with-collation).

### Locale-aware deletes

Each delete in a batch can specify its own collation. A statement without
one uses binary comparisons. For example, preview how many documents match
both `école` and its case or accent variants before deleting them.

```javascript
const op = { q: { name: "école" }, limit: 0, collation: { locale: "fr", strength: 1 } };
db.runCommand({
  explain: { delete: "schools", deletes: [op] },
  verbosity: "executionStats"
}).executionStats.executionStages.nWouldDelete
```

To perform the deletion, run `db.schools.deleteMany(op.q, { collation: op.collation })`.
Use `limit: 1` in the preview for `deleteOne`. The preview does not reserve
the matches, so concurrent writes can change the result.

Non-simple collations use the [find comparison rules](#locale-aware-find-comparisons)
with or without an [index hint](#index-hints-with-collation). FerretDB applies the locale to
the selector, including `$expr`, and deletes the exact IDs selected.

### Locale-aware counts and distinct values

The same comparison rules apply to `count` and `distinct`
commands and their execution statistics. With the following options,
`École` and `ECOLE` both match `ecole`.

```javascript
const collation = { locale: "en", strength: 1, numericOrdering: true }
const query = { name: "ecole" }
db.schools.countDocuments(query, { collation })
db.runCommand({ distinct: "schools", key: "tags", query, collation })
```

Counts include each matching document once, then apply skip and limit.
Distinct reads expand the selected array and compare its elements using
locale keys. For example, `["Item10", "Item2", "item2"]` contributes two
values. FerretDB returns one original spelling per group and orders the
groups numerically in this example. Dotted paths, embedded documents
and nested arrays retain their BSON structure.

Locale-aware filters and distinct comparisons run in the handler.
Large distinct results require memory for both the original values
and comparison keys.

### Locale-aware grouping and ranking

Aggregation pipelines can use `$match`, `$sort`, `$skip`,
`$limit`, `$count`, `$group`, `$project`, `$set`, `$addFields`,
`$setWindowFields`, `$lookup`, `$graphLookup`, `$unionWith`, `$bucket`,
`$bucketAuto`, `$sortByCount`, `$facet`, `$densify`, `$fill`, `$unwind`,
`$unset`, `$replaceRoot`, `$replaceWith`, `$documents`, `$sample`, `$redact`,
`$score`, [`$geoNear`](../aggregation-operations/aggregation-stages.md#geo-near)
[`$search`, `$searchMeta`](../text-search.md#collation-and-search-scores),
[`$rankFusion`](../vector-search.md#combine-rankings-with-rankfusion),
[`$scoreFusion`](../vector-search.md#combine-scores-with-scorefusion)
and [`$vectorSearch`](../vector-search.md#locale-aware-vector-filters)
with a supported locale. The same rules apply to the pipeline generated by `countDocuments()`
and to input pipelines ending in `$out` or `$merge`.

```javascript
db.schools.aggregate([
  { $sort: { _id: 1 } },
  { $group: {
      _id: "$name",
      documents: { $sum: 1 },
      labels: { $addToSet: "$label" },
      lowest: { $minN: { input: "$label", n: 2 } }
  } },
  { $project: {
      documents: 1, lowest: 1,
      labels: { $sortArray: { input: "$labels", sortBy: 1 } }
  } }
], { collation: { locale: "en", strength: 1, numericOrdering: true } })
```

With names `École` and `ECOLE`, the result contains one group with
two documents. Its `_id` keeps the first spelling in input order.
The labels `Item2` and `Item10` sort in that order. Equivalent strings
collapse in `$addToSet` and the `$setUnion` accumulator, while `$push`
retains duplicates. Document and array group keys compare as complete
BSON values, including their nested strings.

In `$setWindowFields`, the locale applies to partition keys, sort order,
rank ties and window extrema. For example, with English strength 1 and
numeric ordering, partitioning by school puts `École` and `ECOLE` together.
Sorting that partition by label gives `Item2` and `item2` the same rank.
If those two rows precede `Item10`, its `$rank` is 3 and its `$denseRank`
is 2. Returned labels keep their original spelling.

Use field references, literal values or structures built from them.
Locale comparisons apply to `$min`, `$max` and the ranked accumulators.
Comparison expressions in projections, group inputs and window operands
support `$cmp`, `$eq`, `$ne`, `$gt`, `$gte`, `$lt` and `$lte`. The same
locale applies to `$min`, `$max`, `$in` and `$indexOfArray`. For example,
at English strength 1, `{ $indexOfArray: [["A", "a"], "A", 1] }` returns
1 because the search starts at the second element.

For a constant array and a document-dependent search, aggregation
`$in` and `$indexOfArray` prepare comparison keys once during folding.
Equal keys retain their original positions, so `$indexOfArray` returns the
first match at or after the start and before the exclusive end. The
original strings and nested values stay unchanged. Dynamic arrays and
expressions evaluated under a different collation use a linear search.

Set expressions use the same locale to remove duplicates, combine arrays
and check membership. This covers `$setUnion`, `$setIntersection`,
`$setDifference`, `$setEquals` and `$setIsSubset`. For example, with
English strength 1, `{ $setDifference: [["Blue", "Green"], ["BLUE"]] }`
returns `["Green"]`. Nested arrays and documents remain whole set elements.

For mixed constant and field-dependent operands, `$setUnion` and
`$setIntersection` reuse the constant array’s sorted keys. They preserve
the first matching value in evaluation order, including its BSON numeric
type and spelling.

For `$setEquals`, FerretDB prepares comparison keys for the first constant
array. For `$setIsSubset` and `$setDifference`, it prepares the right
operand when constant.
The keys are valid only under the collation used to prepare them. For
example, English strength 1 treats `["A", "a"]` as one distinct value.
Binary comparison treats the same array as two distinct values. If the
comparison rules change, FerretDB rebuilds the set from the original array.

Use these comparisons in `$cond`, `$switch`, `$ifNull`, `$and`, `$or`,
`$not`, `$allElementsTrue`, `$anyElementTrue`, `$let`, `$map`, `$filter`
and `$reduce`. For example, the following projection keeps the original
spelling of every matching tag, including duplicates.

```javascript
db.schools.aggregate([
  { $project: {
      tags: { $filter: {
        input: "$tags", cond: { $eq: ["$$this", "blue"] }
      } }
  } }
], { collation: { locale: "en", strength: 1 } })
```

Locale-aware reads accept FerretDB's registered built-in expressions in
supported stages, filters and projections, subject to the usual operator
and stage restrictions. Aggregation expressions can read `$meta` values
for `searchScore`, `textScore`, `vectorSearchScore`, `score` and `scoreDetails`. Locale comparisons
apply to `$score` expressions before normalization, and to `$redact`
decisions at each document level.

### Metadata and change stream collation

A command collation also applies to stages following `$collStats`,
`$indexStats`, `$listSearchIndexes`, `$currentOp`, `$listLocalSessions`
and `$listSessions`. Each source still requires backend support. For example,
`$indexStats` returns error 238 when the backend cannot track index usage.

Source options keep their exact meaning. For example,
`{ $listSearchIndexes: { name: "ecole" } }` selects that exact index name.
To match `École` too, list the indexes and then compare their names.

```javascript
db.items.aggregate([
  { $listSearchIndexes: {} },
  { $match: { name: "ecole" } }
], { collation: { locale: "en", strength: 1 } })
```

[Change stream filters](../aggregation-operations/aggregation-stages.md#change-streams)
retain the watch collation across batches on SQLite and PostgreSQL.

### JavaScript and collation

MongoDB expressions in `$function.args` use the operation locale. JavaScript
receives the original strings and uses JavaScript comparison rules. MongoDB
expressions that compare a returned string use the operation locale again.

```javascript
db.schools.aggregate([
  { $project: { checks: { $function: {
      body: "function(name, matches) { return [name, name === 'ecole', matches] }",
      args: ["$name", { $eq: ["$name", "ecole"] }],
      lang: "js"
  } } } }
], { collation: { locale: "en", strength: 1 } })
```

For `name: "École"`, the result is `checks: ["École", false, true]`.
Likewise, a find filter can combine locale-aware predicates with `$where`,
whose JavaScript sees the original document.

For a JavaScript `$accumulator` in `$group`, use a document key such as
`_id: { name: "$name" }` to expose `$name` to `initArgs`. The initializer
reads the group key. The `accumulateArgs` expressions read each input
document. Both sets of expressions use the command collation.

### Array and string search bounds

`$indexOfArray`, `$indexOfBytes` and `$indexOfCP` accept nonnegative whole
numbers through 2147483647 for both start and end. Decimal128 bounds
are checked exactly. For example, in mongosh,
`{ $indexOfArray: [["a", "a"], "a", NumberDecimal("1.00")] }` returns 1.
A start of `NumberDecimal("1.00000000000000000001")` fails even though
converting that value to a double would round it to 1.

FerretDB follows MongoDB 8 error codes. An invalid type, fractional
bound or value outside the signed 32-bit range raises 40096. A negative
integer within that range raises 40097. MongoDB 9.0.9 reported 9711600
for fractional `$indexOfArray` bounds in a validator. For a failed
`$expr` validator, inspect the nested exception in error 121. FerretDB
redacts binary subtype 8 even inside arrays and documents.

### String expressions and collation

String functions operate on the original text. For example, `École` has
five code points and six UTF-8 bytes. Searching for lowercase `e` with
`$indexOfCP` returns 4, while `$indexOfBytes` returns 5. The same exact
matching applies to `$split`, `$replaceOne` and `$replaceAll`.
`$strcasecmp` retains its ASCII case comparison.

Comparisons and grouping use the command locale on the resulting values.
For example, the following pipeline groups `" École "` and `"ECOLE"`
together when both documents have the same year.

```javascript
db.schools.aggregate([
  { $group: {
      _id: { $concat: [
        { $trim: { input: "$name" } }, "-", { $toString: "$year" }
      ] },
      count: { $sum: 1 }
  } }
], { collation: { locale: "en", strength: 1 } })
```

### Filling gaps in a series

`$densify`, `$fill` and `$setWindowFields` compare partition keys using the
command locale. For example, suppose site `École` has a reading of 10 at
tick 1 and site `ECOLE` has a reading of 30 at tick 3. English strength 1
treats those labels as one site. This pipeline creates tick 2 and fills
its reading with 20.

```javascript
db.readings.aggregate([
  { $densify: {
      field: "tick", partitionByFields: ["site"],
      range: { step: 1, bounds: "partition" }
  } },
  { $fill: {
      partitionByFields: ["site"], sortBy: { tick: 1 },
      output: { reading: { method: "linear" } }
  } },
  { $sort: { site: 1, tick: 1 } }
], { collation: { locale: "en", strength: 1 } })
```

Existing documents keep their spelling. Generated documents take partition
fields from the first document in the partition ordered by the densified
field. Linear interpolation requires distinct numeric or date positions
within each partition, including when collation combines labels.

### Locale-aware buckets and facets

Each `$facet` branch inherits the command locale. With numeric ordering,
`Item2` precedes `Item10`. The first range below includes `Item2` and
`ITEM2`. The second starts at `Item10`, and `Item20` goes to `Other`.

```javascript
db.schools.aggregate([
  { $facet: {
      ranges: [{ $bucket: {
        groupBy: "$label",
        boundaries: ["item2", "Item10", "Item20"],
        default: "Other"
      } }],
      automatic: [{ $bucketAuto: { groupBy: "$label", buckets: 4 } }],
      names: [{ $sortByCount: "$name" }]
  } }
], { collation: { locale: "en", strength: 1, numericOrdering: true } })
```

Boundaries must increase strictly under the locale. Equivalent boundaries
are invalid, as is a default of the same type inside the covered range.
Fixed buckets return the supplied lower boundary. Automatic buckets keep
equivalent keys together, which can produce fewer buckets than requested.

### Locale-aware joins

The command locale applies to scalar and array equality keys and to
supported stages inside `$lookup` and `$unionWith`. For example, the
following join matches `École` with `ECOLE` and keeps the original values
in the returned documents.

```javascript
db.schools.aggregate([
  { $lookup: {
      from: "classes",
      let: { school: "$name" },
      pipeline: [
        { $match: { $expr: { $eq: ["$schoolName", "$$school"] } } }
      ],
      as: "classes"
  } }
], { collation: { locale: "en", strength: 1 } })
```

A single `$match` can combine field predicates and supported `$expr`
comparisons, including inside the foreign pipeline.
FerretDB loads the foreign collection for a locale-aware
`$lookup`, so allow memory for the foreign documents as well as the results.

### Locale-aware graph traversal

`$graphLookup` applies the command locale to comparisons in `startWith`,
each link in the traversal and ordinary field comparisons in
`restrictSearchWithMatch`. For example, a link to `CAFE` reaches a vertex
named `Café` with the following settings.

```javascript
db.places.aggregate([
  { $graphLookup: {
      from: "places", startWith: "$next",
      connectFromField: "next", connectToField: "name",
      restrictSearchWithMatch: { status: "open" },
      depthField: "depth", as: "reachable"
  } }
], { collation: { locale: "en", strength: 1 }, allowDiskUse: true })
```

The traversal retains the original names and visits each matching vertex
once per input document, including when a cycle leads back to it.
Comparison keys count toward the graph memory limit. The on-disk index
uses the same keys when disk use is enabled. Regex predicates in
`restrictSearchWithMatch` match the original text.

### Update Operators

The following operators and modifiers are available in the `update` and `findAndModify` commands.

| Operator          | Modifier    | Status | Comments                                                 |
| ----------------- | ----------- | ------ | -------------------------------------------------------- |
| `$currentDate`    |             | ✅     |                                                          |
| `$inc`            |             | ✅     |                                                          |
| `$min`            |             | ✅     |                                                          |
| `$max`            |             | ✅     |                                                          |
| `$mul`            |             | ✅     |                                                          |
| `$rename`         |             | ✅     |                                                          |
| `$set`            |             | ✅     |                                                          |
| `$setOnInsert`    |             | ✅     |                                                          |
| `$unset`          |             | ✅     |                                                          |
| `$`               |             | ⚠️     | Updates the first matched element on SQLite and PostgreSQL, including selectors on fields of embedded array documents. |
| `$[]`             |             | ⚠️     | [Issue](https://github.com/FerretDB/FerretDB/issues/823) |
| `$[<identifier>]` |             | ⚠️     | [Issue](https://github.com/FerretDB/FerretDB/issues/824) |
| `$addToSet`       |             | ✅️    |                                                          |
| `$pop`            |             | ✅     |                                                          |
| `$pull`           |             | ✅     |                                                          |
| `$push`           |             | ✅️    |                                                          |
| `$pullAll`        |             | ✅️    |                                                          |
|                   | `$each`     | ✅️    |                                                          |
|                   | `$position` | ⚠️     | [Issue](https://github.com/FerretDB/FerretDB/issues/829) |
|                   | `$slice`    | ⚠️     | [Issue](https://github.com/FerretDB/FerretDB/issues/830) |
|                   | `$sort`     | ⚠️     | [Issue](https://github.com/FerretDB/FerretDB/issues/831) |
|                   | `$bit`      | ✅️    |                                                          |

Both `update` and `findAndModify` accept an aggregation pipeline as the
update value. Allowed stages are `$set`, `$addFields`, `$project`, `$unset`,
`$replaceRoot`, and `$replaceWith`. These stages use FerretDB's supported
aggregation expressions, including document references through `$$ROOT`
and `$$CURRENT`. Use command-level `let` for constant expressions and the
`c` field of an individual pipeline update for literal BSON constants.
Reference a variable as `$$name` in the pipeline or inside a selector's
`$expr`.

In a pipeline, `{ $set: { "profile.nickname": "$$REMOVE" } }` creates an
empty `profile` object if the parent is missing, null or scalar. Existing
objects keep their other fields. Use the update modifier
`{ $unset: { "profile.nickname": "" } }` to leave a missing parent absent.

When a destination path crosses an array, pipeline `$set` and `$addFields`
evaluate the expression for each destination element. Both dotted and
nested specifications read field references from the original stage input.

### Query documents with `$jsonSchema`

Use the same predicate in `find` or an aggregation `$match` stage. This
example selects orders with a positive integer quantity and a nonempty
array of distinct string tags.

```javascript
const order = {
  $jsonSchema: {
    required: ["qty", "tags"],
    properties: {
      qty: { bsonType: ["int", "long"], minimum: 1 },
      tags: {
        bsonType: "array",
        minItems: 1,
        uniqueItems: true,
        items: { type: "string" }
      }
    }
  }
}
db.orders.find(order)
db.orders.aggregate([{ $match: order }])
```

A query can combine a locale-aware field comparison with `$jsonSchema`.
The schema compares strings using binary equality, including inside
arrays and embedded documents. For example, `enum: ["École", "ecole"]`
contains two distinct values even at English strength 1. Repeating the
same spelling in an enum raises error 9.

```javascript
db.schools.find({
  name: "ecole",
  $jsonSchema: {
    required: ["tags"],
    properties: { tags: { bsonType: "array", uniqueItems: true } }
  }
}).collation({ locale: "en", strength: 1 })
```

This matches a school named `École` with tags `["a", "A"]` and excludes
one with tags `["a", "a"]`. The same rules apply to `$match` and update
filters. A subsequent `distinct` operation still uses its requested
collation to compare the values it returns.

Fields declared in `properties` are optional unless listed in `required`.
Use `bsonType` for BSON-specific types. A rule such as `minimum` only
constrains numeric values, so include a type check to exclude other values.

The matcher also supports property patterns, additional properties,
dependencies, object and array size limits, tuple items, additional items,
Unicode string length, regex patterns, numeric bounds, `multipleOf`,
`enum`, `allOf`, `anyOf`, `oneOf` and `not`. If you set
`additionalProperties: false`, account for the stored `_id` field.
Unknown keywords are rejected. This predicate filters existing documents.

For `multipleOf`, use a positive finite divisor. FerretDB rounds BSON
doubles to 15 significant decimal digits before testing divisibility.
For example, `0.3` passes `{ multipleOf: 0.1 }` and `0.31` fails.
BSON integers and Decimal128 values retain their full precision.
Use Decimal128 for values that need more than 15 significant decimal digits.

The rounding applies only to `multipleOf`. Numeric bounds compare the
stored values directly. A NaN value satisfies an inclusive minimum or
maximum only when the bound is also NaN. Exclusive bounds never match NaN.

For `enum` and `uniqueItems`, nested objects compare by field name and
value regardless of field order. Array order matters. Numerically equal
BSON numbers compare equal across numeric types. A repeated `enum` option
makes the schema invalid.

When a write violates `uniqueItems: true`, the failed rule in error 121
includes the original array in `consideredValue` and the first repeated
item in `duplicatedValue`. For example, `[1, 9, 9, 1]` reports the second
`9`. Its BSON type and any nested field order come from that occurrence.

### Collection validation

On ordinary collections, store a supported match predicate or `$jsonSchema`
with `create`. Use `collMod` to replace the predicate or change individual
options. The following example uses the `order` predicate above on a new collection.

```javascript
db.runCommand({
  create: "orders",
  validator: order,
  validationLevel: "strict",
  validationAction: "error"
})
db.runCommand({ collMod: "orders", validationLevel: "moderate" })
db.getCollectionInfos({ name: "orders" })[0].options
```

On SQLite and native PostgreSQL, one `collMod` can change validation and
change-stream images on an ordinary collection. Both settings commit in
one transaction. If either option is invalid, neither change takes effect.

```javascript
db.runCommand({
  collMod: "orders",
  validator: { qty: { $gt: 0 } },
  validationLevel: "strict",
  validationAction: "error",
  changeStreamPreAndPostImages: { enabled: true }
})
```

This example replaces the existing validator. Omit `validator` to keep
the current predicate while changing its enforcement.

SQLite and native PostgreSQL also accept an index TTL change in the same
command. MySQL, MariaDB and the shared SQL store support combining
TTL and validation. Omit `changeStreamPreAndPostImages` on these backends.
Requesting unsupported image settings rejects the whole command.

For example, given an existing single-field B-tree index on `expires`,
the following command sets its TTL to one hour and enables strict checks.

```javascript
db.runCommand({
  collMod: "orders",
  index: { keyPattern: { expires: 1 }, expireAfterSeconds: 3600 },
  validationLevel: "strict"
})
```

The reply includes `expireAfterSeconds_new` and, for an existing TTL
index, `expireAfterSeconds_old`. An invalid validator or missing index
leaves both the original expiration and collection settings intact.

By default, `strict` checks inserts and modified documents. The default
`error` action rejects failures with code 121. Use `moderate` to keep
checking inserts and updates to valid documents while allowing edits to
existing invalid documents. Use `off` to suspend checks, or `warn` to log
a warning and allow an invalid write. Changing the rule leaves existing
documents untouched. Set `validator: {}` to clear the predicate.

These checks apply to ordinary CRUD writes, upserts, `findAndModify`,
`$merge` and `$out`. A failed `$out` leaves the destination intact.
An authorized bypass applies to the current operation only. SQLite,
native PostgreSQL, MySQL, MariaDB and the shared SQL store persist validation settings.
Time-series collections do not support these options. SQLite and native
PostgreSQL also report validation changes on [expanded change streams](../aggregation-operations/aggregation-stages.md#change-streams).
When two FerretDB instances share a SQLite, PostgreSQL, MySQL or MariaDB database, a
committed `collMod` change to an existing validator or its settings is
visible to the next write check and `listCollections` outside a transaction.
This also applies when adding a validator to an existing collection.
On these backends and shared SQL storage, inserts and updates that pass
the initial check compare the rule with the one visible in the write
transaction. If another client installed a stricter rule before that
snapshot, a document that fails the new rule receives error 121. A change
to `moderate` uses the document before the update. Unchanged rules keep
the initial decision, including for `$sampleRate`. An operation already
rejected at the initial check does not retry if the rule is later relaxed.
An explicit transaction may still read its earlier snapshot. On native
PostgreSQL, an insert or update that encounters a collection catalog
row changed since that snapshot aborts the transaction with
`WriteConflict` (112) and the `TransientTransactionError` label. This
also rolls back earlier statements in other collections. Retry the
whole transaction. If the new validator rejects the document on retry,
the write returns 121. SQLite's default immediate transaction excludes
competing writers. A deferred SQLite transaction can instead report
a [stale snapshot conflict](#transaction-retries).

On rejection, error 121 includes `errInfo.failingDocumentId` when the
document has an `_id`. For a standalone `$jsonSchema` validator, inspect
`errInfo.details.schemaRulesNotSatisfied` for missing required fields,
nested property failures, type mismatches, numeric bounds, patterns,
enumerations and length or count constraints. For example, a missing
required field appears in `missingProperties` on the failed `required`
rule. Insert and update commands report errors in `writeErrors` with
the original operation index. Unordered updates continue after a rejection.

When several rules fail at the same schema level, FerretDB reports them
in MongoDB 8.0 keyword order regardless of the order in the BSON document.
For example, `multipleOf` comes before `maximum` and `minimum`, and
`additionalProperties` comes before `patternProperties`. The same ordering
applies inside nested schemas. Branch indexes still refer to positions in
the original branch arrays.

For `minItems` and `maxItems`, the failed rule includes the original array
and its `numberOfItems`. Each nested array counts as one item. For
`minProperties` and `maxProperties`, the rule reports `numberOfProperties`
and omits the object contents. String length failures include the string
in `consideredValue`. Numeric bounds include `exclusiveMinimum` or
`exclusiveMaximum` in `specifiedAs` only when the flag is true.

For `allOf`, `anyOf` and `oneOf`, inspect `schemasNotSatisfied` for the
zero-based indexes and details of failed branches. When several branches
match `oneOf`, `matchingSchemaIndexes` identifies those matches instead.
A failed `not` reports that its child matched.

A single `items` schema reports the first failing `itemIndex`. A tuple
schema lists failing positions in `details`. With `additionalItems: false`,
the error lists the extra values. With a schema for `additionalItems`,
the first failing index counts from the beginning of the original array.

For `dependencies`, each entry in `failingDependencies` identifies the
`conditionalProperty` that triggered the rule. A list dependency reports
`missingProperties`. A schema dependency reports nested `details` for the
containing object. A present field triggers its dependency even when null.

For `patternProperties`, each failing field and pattern pair appears in
`details` with `propertyName` and `regexMatched`. Fields covered by a
pattern or explicitly named in `properties` are exempt from
`additionalProperties`. If that setting is false, the error lists all
unexpected names in `additionalProperties`. If it is a schema, inspect
`failingProperty` and its nested `details` for the first failure.

For query validators, `errInfo.details` identifies the failed operator,
its `specifiedAs` predicate and the reason. Comparisons, `$in`, `$nin`,
`$type` and `$regex` can include `consideredValue` or `consideredValues`
for a dotted path or array. A missing field has no considered value.
For `$exists`, the reason indicates whether the path exists.

Each predicate reports at most ten considered values. If an eleventh
value exists, `consideredValuesTruncated` is true. The field is absent
for exactly ten values. A validator of `{ x: { $ne: 12 } }` rejects
an array containing the integers 0 through 14. Its error lists only
0 through 9 even though 12 caused the rejection. Type and geometry
diagnostics use the reported sample. Array predicates such as `$size`
count each whole array as one value, regardless of its length.

Regex predicates match strings and BSON symbols as text, including
array elements. A stored BSON regular expression matches by pattern and
options. For example, `{ x: /^al/i }` matches a symbol containing `Alpha`.
The same rules apply to regex operands of `$in`, `$nin` and `$not`.
When all reported candidates have incompatible types, validation error 121 lists
`["regex", "string", "symbol"]` in `expectedTypes`. A mixed array such as
`[2, "Beta"]` instead reports that the regular expression did not match.

An explicit index preserves a selected array as one value. For example,
when `{ "v.1": 9 }` rejects `{ v: [{ "1": [1, 2] }, [3], { "1": 4 }] }`,
`consideredValues` is `[1, 2, [3], 4]`. The numeric field name matches
inside both documents, and the array at index 1 stays intact. A component
like `01` only matches a field name.

For `$geoWithin` and `$geoIntersects`, the reason distinguishes a missing
field from a field with no valid geometry. If any reported candidate is a valid
geometry, the reason describes the spatial test that failed. For example,
a point outside a circle fails containment. A GeoJSON point appears as
one `consideredValue`, while a legacy coordinate pair such as `[5, 5]`
appears in `consideredValues`. Under `$not`, the nested details describe
the geometry match that caused rejection.

For `$size`, `$all` and `$elemMatch`, the reported value preserves the
whole array. For `$mod`, `$bitsAllSet`, `$bitsAnySet`, `$bitsAllClear`
and `$bitsAnyClear`, the reported values are the individual candidates.
If none has a compatible type, the error includes `expectedType` or
`expectedTypes`. Type errors report one distinct BSON type in
`consideredType` or several in `consideredTypes`. For example, an array
containing two integers and a string fails a boolean `$type` check with
`consideredTypes` equal to `["int", "string"]`.

Inspect `clausesNotSatisfied` for `$and`, implicit conjunctions and `$or`.
For example, if the second of three `$and` clauses fails, its entry has
`index: 1` and nested `details`. A rejected `$nor` reports matching clauses
in `clausesSatisfied`. A rejected `$not` describes its matching child.
Logical clauses may include a nested `$jsonSchema` validator.

Each operator in an implicit conjunction occupies one position in BSON
order. For example, in `{ qty: { $gte: 0, $lt: 3 }, active: true }`, the
`active` check has index 2. A regex and its `$options` occupy one position.
Inside an explicit `$or`, the entire example remains one branch with its
own nested clause indexes.

For `$expr`, `expressionResult` contains the original BSON result before
conversion to a boolean. For example, a validator of `{ $expr: "$qty" }`
reports zero for a zero quantity, null for an explicit null and omits the
result when the field is missing. An evaluation error has a reason and,
when available, nested command error details. For example, division by
zero inside `$nor` rejects the write and appears in `clausesSatisfied`
with its original clause index. Nested negation preserves the exception
without assigning a boolean `expressionResult`.

For an `$expr` validator that throws, the outer write error remains 121.
Read `errInfo.details.details` for the underlying command error's `code`,
`codeName` and `errmsg`. Division by zero returns `BadValue` (2).
Modulo by zero returns `Location16610` (16610) for integers and
`Location5733415` (5733415) for Decimal128. An invalid string passed to
`$toInt` returns `ConversionFailure` (241). For `$ln`, `$log10` and `$log`,
domain errors include the offending value. For example, a base of
Decimal128 `1.00` produces `Location28759` even if the argument is NaN.

When `$replaceOne`, `$replaceAll`, the trim operators, `$substrCP`,
`$zip`, `$reduce`, `$filter`, `$mergeObjects`, `$dateFromParts` or
`$dateFromString` reports an invalid operand value, the nested message
can include the rejected document or array. For example, passing an
object as `$replaceOne.input` yields `Location51746`. The message can
end with `found: {name: "hello", items: [1.2300, 1.23457, null]}`.
Here the first number is Decimal128 with its original scale and the
second is a double rounded to six significant digits.

FerretDB escapes special characters in string values. It redacts
binary subtypes 6 and 8 and binary payloads over 1,024 bytes, including
those nested in objects and arrays. Other binary values appear as
hexadecimal, for example `BinData(0, "00FF")`.

Invalid date formats, time zones, date bin sizes and binary conversion
formats also report the operand value when the type is invalid.
Trigonometric domain errors use code 50989 and include the accepted
interval. For example, `$asin` with Decimal128 `-2.000` reports
`cannot apply $asin to -2.000, value must be in [-1,1]`.

For string inputs, integer conversion distinguishes missing digits,
trailing characters and overflow. Decimal conversion also reports
underflow. ObjectId conversion checks for 24 bytes before reporting the
first invalid hexadecimal digit. FerretDB escapes quotes, backslashes
and control characters in these diagnostics. For invalid doubles it
uses MongoDB 8.0 wording. MongoDB 9.0 reports `Invalid number` where 8.0
reports `Did not consume any digits`.

Place `onError` on the conversion that can fail. The following validator
rejects an invalid quantity by returning false.

```javascript
{
  $expr: {
    $gt: [
      { $convert: { input: "$qty", to: "int", onError: 0, onNull: 0 } },
      0
    ]
  }
}
```

If `input` itself contains `{ $toInt: "$qty" }`, an invalid quantity
throws before the outer conversion runs. The write then reports the
nested conversion failure even if the outer `$convert` has `onError`.

For binary conversions, `onError` handles malformed input such as an
odd number of hex digits, invalid Base64 padding, an invalid UUID or a
binary value of the wrong length for a number. Without a fallback these
failures produce code 241. For example, the following expression returns
null when `$payload` contains `"abc"` because hex requires pairs of digits.

```javascript
{ $convert: { input: "$payload", to: "binData", format: "hex", onError: null } }
```

A missing required `format` (4341115), an unknown format (4341125),
an invalid subtype number (4341107) or an unknown `byteOrder` (9130002)
still raises an error with `onError` present. In a validator, check the
nested code inside write error 121. Numeric binary conversion and
`byteOrder` follow MongoDB 9.0.9 in the tested cases.

Conversion errors can contain the input. FerretDB escapes diagnostic
strings and redacts binary payloads of subtype 6 (encrypted), subtype 8
(sensitive) and binary payloads larger than 1024 bytes.

Validators evaluate field references against the document being written.
For example, with `{ $expr: { $size: "$items" } }`, an array containing
one item passes. An empty array yields an `expressionResult` of zero.
An integer, null or missing field produces `Location17124` with the
actual operand type in `errmsg`.

Nested exception details also distinguish invalid operands of array,
set, string and arithmetic operators. For example, `$arrayElemAt`
reports a nonnumeric index as 28690 and an index outside the signed
32-bit integer domain as 28691. For `$range`, codes 34443 through 34448
identify the invalid start, end or step. A zero step returns 34449.
At execution time, `$range` evaluates the start and end expressions from
left to right before validating either value. For example, with `zero: 0`,
`{ $range: ["bad", { $divide: [1, "$zero"] }] }` reports division by zero.
If the division is the step instead, the invalid start takes precedence.
Constant subexpressions can still fail during optimization before any
documents reach the operator.

`$range` reports invalid long and Decimal128 operands at their original
precision. The `$arrayElemAt` and `$slice` expressions display invalid
numeric bounds as doubles with up to six significant digits.

For date expressions, inspect `errInfo.details.details` for the
underlying code and message. For example, an integer passed to `$year`
produces 16006. In `$dateDiff`, code 5166307 identifies the invalid
`startDate` or `endDate` by name. A zero `$dateTrunc` bin size produces
5439018.

With `$dateFromString`, a timestamp such as `2024-01-02T03:04:05+02:00`
already supplies an offset. Omit `timezone` or remove the offset before
supplying `Europe/Helsinki`. Combining both produces `ConversionFailure`
(241). The message distinguishes a numeric offset from a zone such as
`Z` or `UTC`. Set `onError` to return a fallback value instead.

For `$sampleRate`, the result
is the original sampling decision. Diagnostics reuse these results and
omit expressions skipped by logical short-circuiting.

Diagnostics cover up to 16 nested levels and omit the details object
when it exceeds 64 KiB. Failed rules can include field values, so treat
error logs as potentially sensitive.

Insert and update commands also limit the combined size of validation
`errInfo` fields to 4 MiB or one quarter of the configured maximum BSON
document size, whichever is smaller. At most one quarter of that allowance
(1 MiB by default) goes to `details`. The limit applies across all internal
batches of one command. When a detailed explanation no longer fits, the
reply retains `failingDocumentId` if it fits.

FerretDB also checks the complete reply against the BSON size limit,
including upsert IDs, other write errors and session metadata. To fit
the reply it removes `details` first, then `errInfo`, then clears error
messages, starting with the last error at each step. Use the error code
and operation index to identify rejections. If the required fields alone
exceed the limit, the command returns error 10334. Writes may already have
succeeded, so check their outcome before retrying.

Outside a transaction, a duplicate key during an upsert produces a write
error with code 11000 at the original operation index. Earlier upsert IDs
and validation errors remain in the reply. Ordered updates stop at that
error and unordered updates continue.

### Random sampling predicate

Use `$sampleRate` in a query filter or aggregation `$match` stage to select
each eligible document with a numeric probability between 0 and 1, inclusive.

### Membership operands

`$in` and `$nin` take arrays. FerretDB validates every BSON regex in
the array before scanning documents, including on an empty collection.
Embedded documents can be matched literally, including DBRefs with
`$ref` and `$id`. FerretDB accepts embedded DBRefs with a string `$ref`
and an optional string `$db` on writes. A direct predicate such as
`{ owner: { $ref: "users", $id: 42 } }` matches the entire embedded document. Such predicates can select elements
for positional updates and supply values to upserts. An `$in` list
whose members all compare equal to the same literal supplies an equality
value to an upsert. A single-branch `$or` supplies its branch's equalities,
and a same-path disjunction supplies a value when all alternatives reduce
to one literal equality. BSON document field order matters. Replacement
upserts infer only the complete `_id` from the query. A predicate on an
`_id` subfield cannot supply a replacement document's identifier. Replacing a regular
field with a different BSON numeric type or array shape counts as a
modification. Embedded identifiers are compared as whole BSON values. A replacement can
persist a numerically equivalent `_id` with a different BSON type. FerretDB
locates the stored document using the original identifier. For example, after
replacing an Int32 identifier with Int64 of the same value, a new client can
query by the Int32 value and receive the Int64 identifier. The integration
suite checks this behavior on MySQL and MariaDB with a sparse unique index
on another field. An entry that starts with a query operator produces a parse error.

### Element matching on dotted paths

In query filters, `$elemMatch` on a path such as `items.0` can match
the array at index zero or an array under a document field named `0`.
A list of `$elemMatch` conditions inside `$all` evaluates each condition
independently. An empty `$all` never matches. Validation error 121 reports
that the expression always evaluates to false, even for a missing field.

Value-form `$elemMatch` compares each immediate element as one BSON value.
For example, `{ x: { $elemMatch: { $gte: 3, $lte: 6 } } }` rejects
`{ x: [[1, 9]] }`. With `{ x: [[1, 9], 4] }`, the matching element is
`4`, so the corresponding projection returns `{ x: [4] }` plus the default
`_id`. Use `{ x: { $elemMatch: { $elemMatch: { $gt: 5 } } } }` to search
inside the inner array. The same rules apply to collection validators.

On these paths, `$size` tests the selected array itself. `$mod` and bit
predicates can match elements in ordinary array fields, including fields
with numeric names. An array selected by an explicit index is tested as a
whole value. `$type` also tests terminal positional arrays as whole values.
For ordinary array fields, `$type` can match an element's type. A missing
path never matches the BSON null type. A `$type` list can mix aliases and
numeric codes, for example `{ $type: ["string", 16] }`. Every member is
validated before the query scans documents.

### Projection Operators

The following operators are available in the `find` command `projection` argument.

| Operator     | Status | Comments                                                  |
| ------------ | ------ | --------------------------------------------------------- |
| `$`          | ✅️    |                                                           |
| `$elemMatch` | ✅️    | The first matching element; the field is absent when none match |
| `$meta`      | ⚠️     | `recordId`, `sortKey`, `indexKey` and `textScore`                     |
| `$slice`     | ✅️    | `n`, `-n` and `[skip, n]`                                 |

All four are implemented once, in the handler above the backends, so every
backend answers them the same way.

Numeric `$slice` projections and `$meta` alone
return the whole document, with the array limited or the value added beside it.
`$elemMatch` names a field to keep, so it is an inclusion and cannot be mixed
with an exclusion.

A numeric `$slice` keeps the first N elements for a positive number or
the last N for a negative number. In `[skip, limit]`, a negative skip
counts from the end and the limit must be positive. Doubles truncate
toward zero. Decimal128 rounds to the nearest integer with ties to even.
Bounds are clamped to signed 32-bit integers and NaN becomes zero.

```javascript
db.orders.find({}, { "items.tags": { $slice: -2 } })
db.orders.find({}, { recent: { $slice: ["$history", -2] } })
```

The first query keeps the rest of each order and slices `tags` on each
direct document in `items`. An array nested directly inside `items` stays
unchanged. The second uses aggregation expression syntax and returns
`recent` and `_id`. When the numeric form does not match, FerretDB tries
the two- or three-argument expression form.

The table lists metadata availability by keyword.

| Keyword             | Status | Comments                                                        |
| ------------------- | ------ | --------------------------------------------------------------- |
| `recordId`          | ✅️    | The storage-level identity of the document                       |
| `textScore`         | ⚠️     | Text indexes weight distinct positive terms by their frequency within each indexed string and apply a bonus for whole-string matches. Versions 1 and 2 preserve accents in the indexed terms. A `$text` filter is required. |
| `indexKey`          | ⚠️     | Ordinary and spatial scans on backends with index bounds |
| `sortKey`           | ✅     | Find projections with an explicit field sort |
| `searchScore`       | ⚠️     | [Local BM25 text relevance and score overrides](../text-search.md) |
| `searchHighlights`  | ❌     | Atlas Search                                                     |
| `vectorSearchScore` | ❌     | Atlas Vector Search                                              |

Use `returnKey: true` in a find command to receive the index key for each
match. Use `$meta: "indexKey"` to include the key alongside projected
fields. For example, with an ascending index on `price` and a document
`{ _id: 7, price: [4, 2] }`, this query returns
`{ _id: 7, key: { price: 4 } }`.

```javascript
db.items.find({ price: 4 }, { _id: 1, key: { $meta: "indexKey" } })
  .hint({ price: 1 })
```

A collection scan omits the metadata field and returns an empty document
per match with `returnKey`. A direct literal `_id` lookup can also omit
metadata. With `returnKey`, ordinary projections are ignored and
requested sort keys are retained. Automatic selection considers leading
filter fields and compatible sorts. Use a hint for predictable key fields
when multiple indexes qualify.

For locale-aware finds, `returnKey` and `$meta: "indexKey"` reflect the
selected index's collation. A binary index returns the original string.
A collated index returns an opaque comparison key. Sort metadata uses
the query's collation. FerretDB's encoding can differ from MongoDB's ICU
keys. Keep the original field for display and avoid comparing key bytes
across servers or versions.

```javascript
const locale = { locale: "en", strength: 1 };
db.schools.createIndex({ name: 1 }, { name: "local", collation: locale });
db.schools.find({ name: "ecole" }, {
  name: 1, key: { $meta: "indexKey" }, order: { $meta: "sortKey" }
}).collation(locale).hint("local").sort({ name: 1 })
```

With scalar names `École` and `ecole`, the result preserves both spellings
and gives them equal index keys. For an indexed array, an equality bound
can select a matching element even when another element sorts first.

A hinted `2d` scan or planar `$geoWithin` query can return an eight-byte
BSON binary key (subtype 128). FerretDB computes the geohash in the handler
using the index's `min`, `max` and `bits` settings. It orders the keys and
skips documents without indexed points. This requires reading candidate
documents. For example, with a `{ point: "2d" }` index, run

```javascript
db.places.find(
  { point: { $geoWithin: { $box: [[0, 0], [4, 4]] } } },
  { _id: 1, key: { $meta: "indexKey" } }
)
```

Text searches and `$near` queries omit `indexKey` and return an empty
document per match with `returnKey`.

For a `2dsphere` index, key projections support legacy longitude-latitude
pairs and GeoJSON Points. A version 3 index returns a signed BSON Int64
S2 cell identifier. Versions 1 and 2 return a face path string at level 14 by default.
For example, the point `[0, 0]` produces `1152921504606846977` in version 3
and `"0f20000000000000"` in versions 1 and 2. Use a hint or an eligible
spherical `$geoWithin` or `$geoIntersects` filter.

For LineString, Polygon, MultiPoint, MultiLineString, MultiPolygon and
GeometryCollection, FerretDB computes a set of S2 cells covering the
geometry. Components of a multipart geometry share the cell budget.
A full hinted scan returns the first key in BSON order.

For `$geoIntersects`, FerretDB covers the query geometry separately from
the indexed geometry. It uses MongoDB's default query budget of 20 cells
at levels 0 through 23. The first indexed key in BSON order that overlaps
this covering can represent a cell outside the exact query shape. The
geometry filter still checks the document for an actual intersection.
Key projections were compared with MongoDB for Point, MultiPoint,
LineString and Polygon queries on version 2 and 3 indexes.

Use integer levels from 0 through 30 to control the size of covering cells.
Higher levels produce smaller cells. The coarsest level must be less than
or equal to the finest. Defaults are 2 through 16 for version 3 and 7
through 14 for versions 1 and 2. Version 3 always uses leaf cells for
individual points. Older versions use the finest configured level.

```js
db.routes.createIndex(
  { path: "2dsphere" },
  { name: "routeCells", coarsestIndexedLevel: 6, finestIndexedLevel: 8 }
)
db.routes.find({}).hint("routeCells").returnKey()
```

`listIndexes` reports explicitly configured levels. A large minimum level
can force a broad geometry to generate many cells. FerretDB stops key
generation if the covering grows beyond 100,000 cells. The index option
`maxCellsInCovering` is invalid.

A compound index such as `{ tenant: 1, start: "2dsphere", end: "2dsphere" }`
includes a document with either point. A missing location contributes
BSON null to the key. Versions 2 and 3 omit documents missing both
locations. Include a tenant condition when querying a location to make
the leading field available for automatic index selection.

Version 1 includes documents missing every location, even with
`sparse: true`. For example, a hinted scan of a version 1 index on
`{ p: "2dsphere" }` returns `{ p: null }` with `returnKey` for a document
without `p`. An explicit null or empty array is invalid in version 1.
Version 1 accepts coordinate pairs, Point, LineString and Polygon.
Multipart geometries and GeometryCollection require version 2 or later.

For array fields alongside spherical points, a full hinted scan returns
the first element in index order. An ascending key selects the smallest
element and a descending key selects the largest. An empty array contributes
BSON undefined. With a bounded spherical query, the selected element can
instead be the one matching the prefix condition. These choices affect
`returnKey` and `indexKey` projections and leave the stored array intact.

For partial spatial indexes, automatic selection requires a query that
implies the partial filter. For example, an index restricted to
`{ active: true }` can serve a region query that also requires
`active: true`. An explicit hint restricts results to indexed documents
even when the query omits that condition.

For a compound index `{ tenant: 1, price: 1 }`, a query on tenant 7
with `price: { $gte: 4 }` returns the key `{ tenant: 7, price: 4 }`
for prices `[2, 4, 6]`. With the same hint and only a price filter,
the scan starts at the first key, so the returned price can be 2.
Explicit `min` and `max` bounds select the scan interval independently
of the document filter.

Use `{ items: { $elemMatch: { sku: 1, price: 4 } } }` to bind both
parts of an index on `items.sku` and `items.price` to one array element.
Separate dotted predicates can match different elements. For a nested
array such as `groups.items`, put `$elemMatch` on `groups.items` to
combine bounds for `groups.items.sku` and `groups.items.price`.
An outer match on `groups` alone leaves the inner elements independent.

For example, the following query matches a western order with two
items of quantities 1 and 5. The first item satisfies `$lt` and the
second satisfies `$gte`. The indicated index returns the key for 5.
Putting `$elemMatch` on `items` inside the order instead requires one
item to satisfy both comparisons and excludes this order.

```javascript
db.runCommand({
  find: "orders",
  filter: { orders: { $elemMatch: {
    zone: "west", "items.qty": { $gte: 3, $lt: 5 }
  } } },
  hint: { "orders.items.qty": 1, "orders.zone": 1 },
  returnKey: true
})
```

Nesting two object matches also requires a single matching item. The
scan can have broader bounds. In the following query, the scan bounds
only the SKU. If the matching document has both `(1, 2)` and `(1, 4)`
in this ascending index, `returnKey` returns `(1, 2)`. The document must
still contain `(1, 4)` to pass the filter.

Replacing the SKU equality below with `sku: { $gte: 1, $lt: 3 }`
allows the nested scan to return a key with SKU 0 from a matching
document. The scan uses the upper endpoint. Putting the object
`$elemMatch` directly on `groups.items` binds both SKU endpoints
and the price.

```javascript
db.runCommand({
  find: "orders",
  filter: { groups: { $elemMatch: {
    items: { $elemMatch: { sku: 1, price: 4 } }
  } } },
  hint: { "groups.items.sku": 1, "groups.items.price": 1 },
  returnKey: true
})
```

Using `{ "groups.items": { $elemMatch: { sku: 1, price: 4 } } }`
as the filter binds both keys and returns `(1, 4)`.

For ordinary indexes sharing a leading field, `returnKey` and
`$meta: "indexKey"` favor the longest consecutive equality prefix.
For equal prefixes, FerretDB prefers an index that supplies the requested
sort, then one with another bounded field. If equally ranked compound
indexes have different fields, FerretDB estimates their scan costs.
A shorter index wins equal estimates, followed by the earlier catalog
entry when available. Explicit hints bypass estimation.

For example, given indexes on `{ tenant: 1, status: 1 }` and
`{ tenant: 1, status: 1, updated: 1 }`, the first query returns keys
with two fields. The second includes `updated` and scans in reverse.

```js
db.items.find({ tenant: 1, status: "open" }).returnKey()
db.items.find({ tenant: 1, status: "open" }).sort({ updated: -1 }).returnKey()
```

For example, consider indexes on `{ tenant: 1, status: 1 }` and
`{ tenant: 1, owner: 1 }`. When a query specifies all three fields by
equality, FerretDB estimates how many keys each scan would visit and
favors the smaller count. The trial stops at 101 shared matches or
10,000 candidates. The actual scan checks the entire filter.

An unbounded array suffix can add work even when two indexes share the
same equality prefix. For example, `tags: [1, 2, 2]` contributes two
distinct keys to `{ tenant: 1, tags: 1 }` for a tenant-only scan. Adding
`tags: 2` restricts the scan to one key. For each sampled document,
the planner checks the whole array. It removes duplicates in batches of
4,096 keys and uses a temporary SQLite file for large sets of distinct
keys. Equivalent BSON numbers count once even across batches. The file
is removed when counting finishes or the query is canceled. MongoDB can
choose another index when the sampled documents do not represent the
collection.

With an ascending price index and prices `[2, 4, 6]`, the filter
`{ $or: [{ price: 6 }, { price: 4 }] }` returns the key `{ price: 4 }`.
The scan visits matching keys in index order. This also works for a
compound price suffix after a tenant equality. If a branch leaves the
indexed field unrestricted, a hinted scan can return the first key
even when another element satisfied the filter.

For an unhinted find with an indexed `$or`, FerretDB can
scan different indexes for different branches. For example, with indexes
on `sku` and `barcode`, the following query returns each matching item
once, even when both branches match.

```javascript
db.items.find(
  { $or: [{ sku: 42 }, { barcode: "A42" }] },
  { _id: 1, key: { $meta: "indexKey" } }
)
```

Branches can include `$and` conditions and nested `$or` alternatives.
FerretDB also checks conditions outside the union against the combined
results. Each branch needs an eligible index.
Otherwise the query can fall back to a collection scan. The first matching
scan supplies the key. The cursor retains one BSON identifier per distinct
match until it closes. Use a hint to request a single index instead.

For multiple `$or` groups joined by `$and`, a fully indexed group can
supply keys even when another group has an unindexed branch. For example,
with separate indexes on `sku` and `barcode`, the second group below
supplies the keys even if neither status field is indexed.

```js
db.items.find({
  $and: [
    { $or: [{ active: true }, { pending: true }] },
    { $or: [{ sku: 42 }, { barcode: "A42" }] }
  ]
}).returnKey()
```

If several groups qualify for separate branch scans, FerretDB favors the
group with the lowest estimated key count. One trial reads up to 10,000 candidates
or stops after 101 documents match every candidate group. A document
matching two branches counts twice for the work estimate. A tie favors
the group with the alphabetically first field. Estimates can differ from
MongoDB when the distribution changes beyond the trial.

Within a group, scans follow index creation order. If a document matches
two branches, the earlier index supplies its key. Branches using the same
index retain query order. Older shared SQL catalogs without creation
sequence metadata use field order for those indexes. The actual cursor
checks all conditions and returns each matching document once, including
matches beyond the trial.

When a single index can provide the requested sort, the planner can
choose that index instead of combining scans. Otherwise FerretDB
removes duplicates before applying the sort, skip and limit. For example,
adding `.sort({ updated: -1 }).limit(10)` to the query above returns the
ten most recently updated matches. With separate scans, `indexKey`
identifies the matching branch key and `sortKey` contains the sort values.

When the estimated size of this identifier map would exceed 32 MiB,
FerretDB moves it to a private SQLite file in the server's temporary
directory. This threshold applies only to duplicate tracking. The cursor
uses the file across batches and removes it on close. Provide writable
temporary storage with enough free space for large queries. If FerretDB
cannot create or write the file, the query returns an error.

For example, `db.items.find({}, { _id: 1, key: { $meta: "sortKey" } }).sort({ price: 1, _id: -1 })`
returns `{ _id: 7, key: [2, 7] }` for a document with `_id: 7` and
`price: [4, 2]`. The key is always an array in sort field order. Missing
fields contribute BSON null and empty arrays contribute BSON undefined.
Omit `_id: 1` from this projection to keep the whole document alongside
the key. A missing sort or a `$natural` sort raises error 2.

In a `find` with a `$text` filter, a sort field with
`{ $meta: "textScore" }` orders results from highest to lowest score. Add
ordinary sort fields to break ties. The metadata sort field can be omitted
from the projection. In aggregation, a leading `$match` with `$text`
supplies `textScore` metadata to later `$sort`, `$project`, and `$set`
stages. A collection-backed `$unionWith` or `$lookup` pipeline can start
with a `$text` match and use the foreign collection's index and weights.
A later `$text` match returns error 17313. Starting a text search inside a
`$facet` branch returns error 40218. These rules also apply to planner-only
aggregate explain.

MySQL stores text-index keys, field weights, language settings, index version,
and visibility. Recreate an older MySQL index if `listIndexes` reports its
text fields as ordinary ascending keys. Legacy SAP HANA DocStore stores text
definitions separately from native hash indexes. Recreating an older index
whose text definition was discarded applies there as well.

A `$text` query returns `IndexNotFound` (27) if the collection does not exist
or if its SQLite, PostgreSQL, MySQL, shared SQL, or SAP HANA DocStore catalog
has no text index.
A hidden text index cannot serve a text query. If the only text index is
hidden, the query returns `NoQueryExecutionPlans` (291).

To temporarily disable text search without dropping the index, run these
commands separately. Use the index name from `db.articles.getIndexes()`.

```javascript
db.runCommand({ collMod: "articles", index: { name: "body_text", hidden: true } })
db.runCommand({ collMod: "articles", index: { name: "body_text", hidden: false } })
```

On SAP HANA DocStore this edits the text definition associated with the
collection UUID. For native hash indexes, FerretDB records hidden flags
by collection UUID and [index object ID](https://help.sap.com/docs/hana-cloud-database/sap-hana-cloud-sap-hana-database-sql-reference-guide/index-columns-system-view).
For example, use `db.runCommand({collMod: "items", index: {name: "sku_1", hidden: true}})`.
FerretDB reports the flag in `listIndexes` and excludes the index from
hint selection. HANA can still use the physical index internally.
Dropping and recreating an index gives it a new identity. Physical DDL
and flag updates are separate operations. If creating a hidden index
fails after physical creation, check `listIndexes` and retry the flag
with `collMod`.
Send the visibility change alone. Combining it with TTL, validation or
change stream image options returns an error. Live HANA verification is
pending. With a dedicated `FERRETDB_HANA_URL`, run `./build.sh unit`
to exercise the text and hash index lifecycles.

Text index versions are 1, 2, and 3, and field weights range from 1 to 99,999.
Versions 2 and 3 require a recognized default language and adjacent text keys
in a compound index. Paths listed only in `weights` are searchable and appear
in `listIndexes`. Adding `$**` to `weights` enables wildcard matching.
In versions 2 and 3, `language_override` must be a nonempty field name
without dots or a leading dollar sign. Weighted paths in these versions
cannot include empty components or components beginning with a dollar sign,
except for the wildcard `$**`. When creating an index or inserting or
updating documents, a present override in an indexed document scope must
be a supported language string. A non-string returns error 17261 and an
unrecognized language returns error 17262. Partial indexes validate only
matching documents.

A collection can have one text index, including a hidden one. Repeating the
same definition with explicit default weights and language settings is
idempotent. Changing the indexed fields or weights requires dropping the
index first.

A compound text index requires an equality predicate on every key that
precedes the text key. Literal equality, `$eq`, and a single non-regex
value in `$in` qualify, including predicates inside `$and`. Missing or
range-only prefix predicates return `NoQueryExecutionPlans` (291).
A partial text index also requires the query filter to imply the index's
partial filter. A missing or weaker predicate returns the same error.

A match filter accepts at most one `$text` clause. A `$text` clause inside
`$nor` or `$elemMatch` returns `BadValue` (2).

A `$text` query rejects explicit index hints, including hints naming the text
index and `$natural` hints. An empty hint document is accepted. A text
`find` also rejects a `$natural` sort.

In an indexed `$text` search, `-coffee-tea` excludes both terms, while
`- coffee` searches for coffee. Adjacent quoted phrases can carry the same
negation, as in `-"coffee tea"-"tea coffee"`.

Versions 1 and 2 fold ASCII case in terms and quoted phrases. They retain
underscores and non-ASCII punctuation inside tokens. The basic tokenizer treats apostrophes as separators
unless the resolved language is English.

Phrase matching reads an indexed string up to its first embedded NUL. Versions
2 and 3 also use only that prefix to extract indexed terms and compute scores.
Version 1 uses the field prefix to check case-sensitive and negated terms.
Case-insensitive phrase comparisons in versions 1 and 2 also stop at the
first NUL in the query phrase.

Version 1 text indexes apply the document language override only at the root.
Language names are case-sensitive. Unrecognized names select language `none`.
Legacy aliases such as `en` and `eng` stem terms and retain stop words.
Wildcard text indexes use the leaf field name for weight lookup in version 1
and the full dotted path in versions 2 and 3. Unweighted fields have weight 1.
Explicit version 1 text-index paths can index string elements in an array at
the terminal field or select an array element by position, as in
`sections.0.body`. Versions 2 and 3 instead traverse intermediate arrays of
embedded documents and interpret `0` as a document field name.

## Query Plan Cache Commands

| Command                 | Argument     | Status | Comments                                                  |
| ----------------------- | ------------ | ------ | --------------------------------------------------------- |
| `planCacheClear`        |              | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1502) |
|                         | `query`      | ⚠️     |                                                           |
|                         | `projection` | ⚠️     |                                                           |
|                         | `sort`       | ⚠️     |                                                           |
|                         | `comment`    | ⚠️     |                                                           |
| `planCacheClearFilters` |              | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1503) |
|                         | `query`      | ⚠️     |                                                           |
|                         | `sort`       | ⚠️     |                                                           |
|                         | `projection` | ⚠️     |                                                           |
|                         | `collation`  | ❌     | Unimplemented                                             |
|                         | `comment`    | ⚠️     |                                                           |
| `planCacheListFilters`  |              | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1504) |
|                         | `comment`    | ⚠️     |                                                           |
| `planCacheSetFilter`    |              | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1505) |
|                         | `query`      | ⚠️     |                                                           |
|                         | `sort`       | ⚠️     |                                                           |
|                         | `projection` | ⚠️     |                                                           |
|                         | `collation`  | ❌     | Unimplemented                                             |
|                         | `indexes`    | ⚠️     |                                                           |
|                         | `comment`    | ⚠️     |                                                           |

## Free Monitoring Commands

| Command                   | Argument            | Status | Comments                                                   |
| ------------------------- | ------------------- | ------ | ---------------------------------------------------------- |
| `setFreeMonitoring`       |                     | ✅     | [Telemetry reporting](../telemetry.md)                     |
|                           | `action: "enable"`  | ✅     | [`--telemetry=enable`](../telemetry.md#enable-telemetry)   |
|                           | `action: "disable"` | ✅     | [`--telemetry=disable`](../telemetry.md#disable-telemetry) |
| `getFreeMonitoringStatus` |                     | ✅     |                                                            |

## Database Operations

### User Management Commands

| Command                    | Argument                         | Status | Comments                                                  |
| -------------------------- | -------------------------------- | ------ | --------------------------------------------------------- |
| `createUser`               |                                  | ✅     |                                                           |
|                            | `pwd`                            | ⚠️     |                                                           |
|                            | `customData`                     | ✅     | Local user metadata                                       |
|                            | `roles`                          | ⚠️     | Local and cross-database data roles |
|                            | `digestPassword`                 | ⚠️     |                                                           |
|                            | `writeConcern`                   | ⚠️     |                                                           |
|                            | `authenticationRestrictions`     | ⚠️     | Local SCRAM clientSource and serverAddress rules          |
|                            | `mechanisms`                     | ⚠️     |                                                           |
|                            | `digestPassword`                 | ⚠️     |                                                           |
|                            | `comment`                        | ⚠️     |                                                           |
| `dropAllUsersFromDatabase` |                                  | ✅     |                                                           |
|                            | `writeConcern`                   | ⚠️     |                                                           |
|                            | `comment`                        | ⚠️     |                                                           |
| `dropUser`                 |                                  | ✅     |                                                           |
|                            | `writeConcern`                   | ⚠️     |                                                           |
|                            | `comment`                        | ⚠️     |                                                           |
| `grantRolesToUser`         |                                  | ⚠️     | Local and cross-database data roles |
|                            | `writeConcern`                   | ⚠️     |                                                           |
|                            | `comment`                        | ⚠️     |                                                           |
| `revokeRolesFromUser`      |                                  | ⚠️     | Local and cross-database data roles |
|                            | `roles`                          | ⚠️     | Local and cross-database data roles |
|                            | `writeConcern`                   | ⚠️     |                                                           |
|                            | `comment`                        | ⚠️     |                                                           |
| `updateUser`               |                                  | ✅     |                                                           |
|                            | `pwd`                            |        |                                                           |
|                            | `customData`                     | ✅     | Local user metadata                                       |
|                            | `roles`                          |        |                                                           |
|                            | `digestPassword`                 |        |                                                           |
|                            | `writeConcern`                   |        |                                                           |
|                            | `authenticationRestrictions`     | ⚠️     | Local SCRAM clientSource and serverAddress rules          |
|                            | `mechanisms`                     |        |                                                           |
|                            | `digestPassword`                 |        |                                                           |
|                            | `comment`                        |        |                                                           |
| `usersInfo`                |                                  | ✅     |                                                           |
|                            | `showCredentials`                | ✅     |                                                           |
|                            | `showCustomData`                 | ✅     | Local user metadata                                       |
|                            | `showPrivileges`                 | ⚠️     | Exact user selectors only                                 |
|                            | `showAuthenticationRestrictions` | ⚠️     | Exact user selectors only                                 |
|                            | `filter`                         | ⚠️     | Matches visible fields using local query operators        |
|                            | `comment`                        | ⚠️     |                                                           |

#### Local database roles

With `--test-enable-new-auth`, sign in as the configured setup user to manage
SCRAM-SHA-256 accounts. The setup account is trusted independently of its
role list. Keep its database and username reserved. SQL authentication is unchanged.

For example, give an existing user in `reports` permission to read source data
and write aggregation results into `archive` from mongosh.

```javascript
const reports = db.getSiblingDB("reports")
const output = { role: "readWrite", db: "archive" }
reports.runCommand({ updateUser: "analyst", roles: ["read"] })
reports.runCommand({ grantRolesToUser: "analyst", roles: [output] })
// After the export, remove only the destination grant.
reports.runCommand({ revokeRolesFromUser: "analyst", roles: [output] })
```

For access to ordinary collections across databases, use
`readAnyDatabase` or `readWriteAnyDatabase`. Both roles are defined on
`admin`. For example, to give the analyst cross-database read access
temporarily, run the following commands as the setup user.

```javascript
const allReports = { role: "readAnyDatabase", db: "admin" }
reports.runCommand({ grantRolesToUser: "analyst", roles: [allReports] })
// After the review, remove the cross-database grant.
reports.runCommand({ revokeRolesFromUser: "analyst", roles: [allReports] })
```

`readWriteAnyDatabase` inherits `readAnyDatabase` and allows writes on
supported user databases. Neither role grants data access to `local` or
`config`. Existing restrictions on `admin`, system collections and account
management still apply. A role defined on the wrong database returns
`RoleNotFound` (31).

For cross-user session diagnostics, see the
[cluster roles on admin](#session-listing-privileges).

A role string uses the account database. Use an object for another database.
`updateUser` replaces the role list when supplied. Repeating a grant or
revocation is safe. Inspect `connectionStatus.authInfo.authenticatedUserRoles`
on the user's connection or project `$$USER_ROLES.role` in a pipeline.

Local accounts can use `read` for queries and `readWrite` for queries and
writes, or use custom roles with [scoped writes](#scoped-writes) and
[scoped reads](#scoped-reads). Changes apply
to subsequent commands on existing connections. An empty list denies ordinary
data access. Review existing users before upgrading.

Local accounts with read access or `listSearchIndexes` can inspect search
indexes through `$listSearchIndexes`. Creating, updating or dropping text
and vector search indexes requires the corresponding scoped action,
write access or database administration access. FerretDB checks
these grants before looking up the collection or search index.

For `dataSize`, FerretDB checks the supplied namespace. For example,
`db.runCommand({ dataSize: "reports.daily" })` requires `find` on
`reports.daily` or read access to `reports`, even when issued from
another database. The local data roles do not grant `compact` or
`validate`. Use a scoped maintenance grant, a database administration
role or the setup account.

With local SCRAM, even `readWriteAnyDatabase` grants no server administration
rights. Free monitoring (`getFreeMonitoringStatus` and `setFreeMonitoring`)
requires the setup account.

To close only your own sessions, run
`db.getSiblingDB("admin").runCommand({ killSessions: [] })`. Session IDs
in this command are scoped to your account, including when you hold
`killAnySession`.

For cross-user session termination, use the setup account or a local
`hostManager` or `clusterAdmin` grant on `admin`. To end the sessions of
one user, specify both the username and authentication database.

```javascript
db.getSiblingDB("admin").runCommand({
  killAllSessions: [{ user: "analyst", db: "reports" }]
})
```

**An empty array in either cross-user command selects all sessions.**
In `killAllSessionsByPattern`, a `uid` selects the sessions of that user.
Without a `uid`, an `lsid` containing both `id` and `uid` selects one session.
A pattern without either selector matches all sessions. FerretDB checks
the entire array before closing any sessions.

Patterns containing `users` or `roles` require the additional
[`impersonate` privilege](https://www.mongodb.com/docs/manual/reference/command/killAllSessionsByPattern/).
Neither delegated role grants it. The setup account can supply these
audit fields, but FerretDB does not impersonate those identities or use
the fields as selectors.

For delegated server diagnostics, grant a [cluster role](#operation-cancellation)
and run the commands on `admin`. Replica set inspection requires a configured
replica set name. `getCmdLineOpts` returns the compatibility response with
an empty `parsed` document.

Run `renameCollection` on `admin` with both collection names qualified.
For example, a user with `readWrite` or `dbAdmin` on `reports` can run
`db.getSiblingDB("admin").runCommand({ renameCollection: "reports.draft", to: "reports.final" })`.
FerretDB checks the grant on `reports`. A custom role can grant
`renameCollectionSameDB` on the database. If the caller can read the
destination, they must also be able to read the source. This prevents
a rename from exposing documents under a readable name.

Without a database rename grant, the caller needs `find` and
`dropCollection` on the source plus `insert` and `createIndex` on
the destination. On backends supporting replacement, `dropTarget: true`
also requires `dropCollection` on the destination. Restricted accounts cannot rename across databases, rename
collections in `admin`, `config` or `local`, or use a `system.*` name at either end.

For restricted local accounts, FerretDB rejects reads from `system.*`
collections in `$lookup`, `$graphLookup` and `$unionWith` before execution.
The check covers `explain` and nested pipelines, including branches of
`$facet`, `$rankFusion` and `$scoreFusion` that may receive no input.
Documents in literal expressions do not count as stages.

These joins read from the same database. Each `getMore` checks the current
database-wide read grant or the `find` grants for all source collections.
After revocation, the cursor owner can still
release the cursor with `killCursors`.

Local SCRAM accounts with `hostManager` or `clusterAdmin` on `admin`
can also close another user's cursor with `killAnyCursor`. Run the
command against the cursor's original database and collection. Pass the
cursor ID as a 64-bit integer.

```javascript
db.getSiblingDB("reports").runCommand({
  killCursors: "daily",
  cursors: [NumberLong("123456789")]
})
```

Check `cursorsKilled` for the IDs closed. An incorrect namespace,
a different transaction or a missing grant returns the ID in
`cursorsNotFound`. FerretDB validates the complete list of IDs before
closing any cursor. The privilege does not authorize `getMore`.

Use `reports.runCommand({ rolesInfo: "read" })` to inspect a direct grant.
A selector can also be a `{ role, db }` document or an array mixing both
forms. Each role must be assigned to the caller or covered by `viewRole`
on its defining database. One unauthorized selector fails the entire request.
The setup user or a caller with `viewRole` can list local built-ins with
`reports.runCommand({ rolesInfo: 1, showBuiltinRoles: true })`. Without
`showBuiltinRoles`, the listing includes only custom roles defined on that database.

To compare role definitions with the privileges of an account, run these
commands as the setup user.

```javascript
reports.runCommand({ rolesInfo: "read", showPrivileges: true })
reports.runCommand({
  rolesInfo: ["read", output],
  showPrivileges: "asUserFragment",
  showAuthenticationRestrictions: true
})
reports.runCommand({ usersInfo: "analyst", showPrivileges: true })
```

The fragment combines actions for overlapping resources. It requires explicit
role selectors. Privilege and restriction details for `usersInfo` require
explicit user selectors. On the analyst's own connection, use
`reports.runCommand({ connectionStatus: 1, showPrivileges: true })` and inspect
`authInfo.authenticatedUserPrivileges`.

These reports describe MongoDB 8.0 built-in role definitions. Some listed
actions and resources, including `system.js`, are unavailable locally.
The setup account's implicit access is outside the grant list.
Built-in roles have no inherited authentication restrictions.

Coverage is partial. Administrative operations and system namespaces have
additional restrictions. Command and cursor authorization remains incomplete.
Do not use these checks as a tenant security boundary.

#### Session listing privileges

The local SCRAM roles `clusterManager`, `clusterMonitor` and `clusterAdmin`
grant `listSessions`. For session listing and replica set inspection without
cross-user operation listing, use `clusterManager`. The other two roles also
grant [`inprog`](#operation-cancellation). None grants application data
access or direct reads of `config.system.sessions`. Of these three roles,
only `clusterAdmin` can terminate another user's sessions.
As the setup user, grant the role to an existing account in `reports`.

```javascript
db.getSiblingDB("reports").runCommand({
  grantRolesToUser: "analyst",
  roles: [{ role: "clusterMonitor", db: "admin" }]
})
```

Sign in as the analyst. To list live sessions for one account, specify
both the username and its authentication database. To count all refreshed
sessions and sample up to three session IDs in one query, use the persistent catalog.

```javascript
db.getSiblingDB("admin").aggregate([
  { $listLocalSessions: { users: [{ user: "editor", db: "reports" }] } },
  { $project: { _id: 1, lastUse: 1 } }
])
db.getSiblingDB("config").getCollection("system.sessions").aggregate([
  { $listSessions: { allUsers: true } },
  { $facet: {
    totals: [{ $count: "sessions" }],
    examples: [{ $sample: { size: 3 } }, { $project: { "_id.id": 1 } }]
  } }
])
```

Both stages default to the caller's own sessions, including for monitors.
Local SCRAM users can list their own sessions without this grant.
Use either `users` or `allUsers: true`. FerretDB checks the grant again
on each `getMore`. Session listings on these protected namespaces support
filtering, projection, sorting, grouping, counting, `$sample`, `$redact`,
`$setWindowFields` and `$facet`. The same rules apply to `$currentOp`.
Each facet branch sees only the input visible to the caller. A join,
union, write, nested facet or new diagnostic source in any branch
disqualifies the entire pipeline from this grant.


#### Database administration

With local SCRAM, assign `dbAdmin` on an application database for
maintenance. For example, as the setup user, grant an existing account
in `staff` permission to maintain `reports`.

```javascript
const staff = db.getSiblingDB("staff")
const role = { role: "dbAdmin", db: "reports" }
staff.runCommand({ grantRolesToUser: "maintainer", roles: [role] })
db.getSiblingDB("reports").runCommand({ rolesInfo: "dbAdmin", showPrivileges: true })
```

The account can list collections and indexes, inspect statistics,
create and drop collections and indexes, manage search indexes,
rename collections within the database, and run `collMod`, `validate`
and `compact` where the backend supports them. **The role also allows
`dropDatabase`.** It grants no ordinary document reads, inserts,
updates, deletes or user administration. To remove the grant, run
`staff.runCommand({ revokeRolesFromUser: "maintainer", roles: [role] })`.
The next command checks the updated grants.

Use `{ role: "dbAdminAnyDatabase", db: "admin" }` for the same maintenance
permissions across application databases and unrestricted database
listing. Neither role permits maintenance in `admin`, `config`, `local`
or on `system.*` collections except for [database profiling](../configuration/observability.md#database-profiling).
On an application database these roles can configure the profiler, read
`system.profile` with `find`, `getMore`, `count`, `distinct` and
[read-only aggregation](../configuration/observability.md#summarizing-profiler-records), inspect its
statistics and indexes, and drop it after disabling profiling. Plan cache
management and `applyOps` are outside the supported subset. Both database
administrator roles can start pipelines with `$collStats` or
`$listSearchIndexes` in their authorized application databases.
For example, to inspect search index names without reading orders, run

```javascript
db.getSiblingDB("reports").orders.aggregate([
  { $listSearchIndexes: {} },
  { $project: { _id: 0, name: 1 } }
])
```

These grants allow transformations of the metadata. They do not authorize
a second document source or a write, including inside a facet.
`getMore` checks the current grant again. Use a monitoring role for
`$indexStats`.

#### Scoped maintenance

The setup account can create a custom role to validate and compact one
collection without granting permission to drop it or read documents.

```javascript
db.getSiblingDB("reports").runCommand({
  createRole: "dailyMaintenance",
  roles: [],
  privileges: [{
    resource: { db: "reports", collection: "daily" },
    actions: ["validate", "compact"]
  }]
})
```

Grant `collMod` separately to change collection options. Backend support
for these commands varies. Use a database resource such as
`{ db: "reports", collection: "" }` for `enableProfiler`,
`renameCollectionSameDB` or `dropDatabase`. A named collection grant
cannot authorize those database operations. **The `dropDatabase`
action permits deletion of the entire database.**

#### Scoped writes

A local SCRAM role can grant document writes on a single collection.
For example, the setup account can create a role for an import job
that inserts or updates reports without reading or deleting them.

```javascript
db.getSiblingDB("reports").runCommand({
  createRole: "dailyImporter",
  roles: [],
  privileges: [{
    resource: { db: "reports", collection: "daily" },
    actions: ["insert", "update"]
  }]
})
```

| Operation | Required actions on the collection |
| --- | --- |
| Insert | `insert` |
| Update | `update`, plus `insert` for an upsert |
| Delete | `remove` |
| `findAndModify` | `find` plus the actions for the requested update or deletion |
| `$out` | `insert` and `remove` on the destination |
| `$merge` | `update` unless `whenMatched` is `"fail"`, plus `insert` when `whenNotMatched` is `"insert"` (the default) |

FerretDB checks the entire update command before executing its first
statement. Even if every filter matches, one upsert requires `insert`.
Aggregation writes also require read access to every source collection.
Supported write explains require the same privileges as execution.
Revocations take effect on the next command on an open connection.

#### Validation bypass on writes

Local `readWrite` and `readWriteAnyDatabase` grants do not include `bypassDocumentValidation`.
Omit the option or set it to `false` on inserts, updates, deletes,
`findAndModify` and pipelines writing through `$out` or `$merge`.
Without a separate bypass or administration grant, requesting bypass returns Unauthorized
(code 13), including when wrapped in `explain`. Explaining a CRUD write
requires write access even when bypass is disabled.

Read-only pipelines may set the flag without a separate privilege.
The trusted setup account can request bypass for [collection validation](#collection-validation).
A local account needs write permission plus either `bypassDocumentValidation`
on the destination collection or administration access on its database. For example, `dbAdmin` on the source and `readWrite` on
the target cannot bypass validation on a cross-database `$merge`.
Granting `dbAdmin` on the target enables bypass for that write.

#### List accessible databases

Run `listDatabases` on `admin`. For example, an account with a local
`read` grant on `reports` can check whether that database exists.

```javascript
db.getSiblingDB("admin").runCommand({
  listDatabases: 1,
  authorizedDatabases: true,
  nameOnly: true,
  filter: { name: "reports" }
})
```

With `authorizedDatabases: true`, local SCRAM users see databases covered
by their grants. The setup account and cross-database roles can list
all databases by omitting the option or setting it to `false`. Other accounts
default to authorized databases and cannot request an unrestricted list. With
`nameOnly: true`, filters see only names. Otherwise, size totals include
only the databases in the filtered result.

A grant on one collection makes its database visible, even if that
collection has yet to be created. To list only the names and types of
collections covered by your grants, set both flags in this example.

```javascript
db.getSiblingDB("reports").runCommand({
  listCollections: 1,
  authorizedCollections: true,
  nameOnly: true
})
```

FerretDB checks grants before applying the collection filter. With only
a collection grant, omitting either flag returns error 13. A user with
no privileges in the database also receives error 13.

To grant metadata access without document reads, the setup account can
create a local SCRAM role with these privileges.

```javascript
db.getSiblingDB("reports").runCommand({
  createRole: "reportInspector",
  roles: [],
  privileges: [
    { resource: { db: "reports", collection: "daily" }, actions: ["listIndexes", "collStats"] },
    { resource: { db: "reports", collection: "" }, actions: ["dbStats"] }
  ]
})
```

This role can inspect indexes and collection statistics for `daily`
and database statistics for `reports`. The database grant also makes
all ordinary collection names visible with both flags above. Add
`listCollections` to the database resource to allow full listings with
collection options. Both `dbStats` and full `listCollections` require a
database resource with an empty collection name or a suitable built-in role.

#### Manage collections and indexes with a local role

Use the action names in the left column when creating or updating a
custom SCRAM role. Each grant applies to the named collection or to
ordinary collections in a database when the collection name is empty.

| Action | Command or first aggregation stage |
| --- | --- |
| `createCollection` | `create` |
| `dropCollection` | `drop` |
| `createIndex` | `createIndexes`, including implicit collection creation |
| `dropIndex` | `dropIndexes` |
| `createSearchIndexes` | `createSearchIndexes` |
| `updateSearchIndex` | `updateSearchIndex` |
| `dropSearchIndex` | `dropSearchIndex` |
| `listSearchIndexes` | `$listSearchIndexes` |
| `indexStats` | `$indexStats` |
| `collStats` | `collStats` or `$collStats` |

For example, the setup account can let an operator create and inspect
ordinary indexes on `reports.daily` without granting document reads,
index removal or search index management.

```javascript
db.getSiblingDB("reports").runCommand({
  createRole: "dailyIndexer",
  roles: [],
  privileges: [{
    resource: { db: "reports", collection: "daily" },
    actions: ["createIndex", "listIndexes", "indexStats"]
  }]
})
```

A metadata stage can be followed by transformations such as `$match`,
`$project` and `$limit`. The stage grant alone excludes additional
collection sources and writes. FerretDB checks the stage privilege
again on each `getMore`. Revoking it stops further batches unless
another role still authorizes the operation.

#### Inspect your own account

A local SCRAM user can request their own account by name in the authentication
database or by a qualified selector from another database. For example, sign
in as `analyst` with `authSource=reports` and run the following command.

```javascript
db.runCommand({
  usersInfo: { user: "analyst", db: "reports" },
  showPrivileges: true
})
```

Without `viewUser`, every selector must identify the authenticated
account. FerretDB checks every selector before applying a filter.

#### Delegate account and role inspection

The setup account can create a custom role for a reviewer on one database.

```javascript
const reports = db.getSiblingDB("reports")
reports.runCommand({
  createRole: "accessReviewer",
  roles: [],
  privileges: [{
    resource: { db: "reports", collection: "" },
    actions: ["viewUser", "viewRole"]
  }]
})
reports.runCommand({ grantRolesToUser: "reviewer", roles: ["accessReviewer"] })
```

As the reviewer, run these commands on `reports`.

```javascript
db.runCommand({ usersInfo: 1, showCustomData: false })
db.runCommand({ rolesInfo: 1, showBuiltinRoles: true })
```

Grant `viewUser` for account inspection or `viewRole` for role inspection.
Each requires a database resource with an empty collection name. Qualified
selectors use the database named in the selector. A grant on `reports`
does not authorize inspecting another database's accounts. Inspection grants alone cannot change users or roles.
Listing users with `forAllDBs: true` requires the setup account or
`viewUser` on `{ cluster: true }`. A cluster-only grant permits that
listing but does not authorize individual database selectors.

**Treat `viewUser` as sensitive.** Credentials are hidden by default.
Explicit `showCredentials: true` returns sensitive SCRAM data for selected
accounts. Keep that output out of logs.

#### Built-in account administration roles

With local SCRAM, the setup account can assign a built-in role to a
user in a different authentication database. For example, grant the
`staff` user `manager` account administration on `reports`.

```javascript
const staff = db.getSiblingDB("staff")
const accountAdmin = { role: "userAdmin", db: "reports" }
staff.runCommand({ grantRolesToUser: "manager", roles: [accountAdmin] })
```

| Role | Scope and access |
| --- | --- |
| `userAdmin` | Manage users and roles in one database. List authorized collection names. No ordinary document reads, writes or database statistics. |
| `dbOwner` | Combine the supported permissions of `userAdmin`, `readWrite` and `dbAdmin` in one database, including database deletion. |
| `userAdminAnyDatabase` | Defined on `admin`. Manage accounts across databases, list databases and inspect users with `forAllDBs: true`. No ordinary document reads or writes. |

**These roles can grant additional access to their holders.** Assign
them only to trusted administrators. For a single task, consider a
custom role with just the actions described below. To remove the example
grant, run `staff.runCommand({ revokeRolesFromUser: "manager", roles: [accountAdmin] })`.

Use incremental changes with database-local roles. Replacing a complete
role list requires cross-database revocation authority, which
`userAdminAnyDatabase` includes. Setup identity protections still apply.
FerretDB reports the supported account administration actions. Direct
access to internal user and role collections, authentication schema
upgrades and user cache invalidation remain unavailable to these roles.

#### Backup, restore and root roles

Assign these built-in roles with `db: "admin"`, including for accounts
that authenticate on an application database. For example, the setup
account can grant temporary export access to an existing account.

```javascript
const staff = db.getSiblingDB("staff")
const exportRole = { role: "backup", db: "admin" }
staff.runCommand({ grantRolesToUser: "exporter", roles: [exportRole] })
// Revoke the grant after the export.
staff.runCommand({ revokeRolesFromUser: "exporter", roles: [exportRole] })
```

| Role | Supported local SCRAM permissions |
| --- | --- |
| `backup` | Read ordinary application collections, list databases, collections and indexes, inspect collection statistics and search indexes, run `getParameter` and `serverStatus`. |
| `restore` | List collections, insert documents, bypass validation, create, modify and drop collections, create indexes, create and update search indexes, administer accounts and roles, and run `getParameter`. |
| `root` | Combine global data, database administration, user administration and supported cluster administration permissions. |

**Treat restore access as administrative.** The role can drop collections
and grant additional roles. It does not directly allow ordinary document
reads, updates or deletes. The backup role does not grant writes or
database statistics.

These grants cover FerretDB's supported commands. Internal database and
system collection restrictions and setup identity protections still apply
to `root`. The roles do not enable physical backup file access, UUID
restoration or oplog replay through `applyOps`. Inspect the current
permissions with `connectionStatus` and `showPrivileges: true`.

#### Delegate account changes

Use a database resource with an empty collection name. For example, the
setup account can let an existing user change their own password and
metadata in the database where they authenticate.

```javascript
const reports = db.getSiblingDB("reports")
reports.runCommand({
  createRole: "selfService",
  roles: [],
  privileges: [{
    resource: { db: "reports", collection: "" },
    actions: ["changeOwnPassword", "changeOwnCustomData"]
  }]
})
reports.runCommand({ grantRolesToUser: "analyst", roles: ["selfService"] })
```

As `analyst`, connect with `authSource=reports` and run
`db.getSiblingDB("reports").runCommand({ updateUser: "analyst", customData: { team: "ops" } })`.
Both the username and authentication database must match. FerretDB
checks all fields before applying a change.

| Action | Permission |
| --- | --- |
| `changeOwnPassword`, `changeOwnCustomData` | Change the corresponding field on your own account. |
| `changePassword`, `changeCustomData` | Change the corresponding field for users in the database. |
| `setAuthenticationRestriction` | Set or clear account address restrictions. Also required when specifying restrictions during creation. |
| `createUser` | Create an account. Assigning initial roles also requires `grantRole` for each role. |
| `dropUser` | Delete one account or run `dropAllUsersFromDatabase`. |
| `grantRole`, `revokeRole` | Add or remove roles with `grantRolesToUser` or `revokeRolesFromUser`. |

**Grant account administration carefully.** A password reset can give
access to another account. A caller with `grantRole` can assign roles
to themselves. FerretDB checks each role's defining database, even when
the user authenticates elsewhere. One unauthorized role rejects the
whole request.

Delegated administrators cannot change or delete the setup identity or
run `dropAllUsersFromDatabase` on its database. Replacing a user's
entire role list requires the broader privileges described below.

#### Delegate role changes

The setup account can allow a user to create empty role definitions on
one database. For example, run the following commands on `reports`.

```javascript
db.runCommand({
  createRole: "roleCreator",
  roles: [],
  privileges: [{
    resource: { db: "reports", collection: "" },
    actions: ["createRole"]
  }]
})
db.runCommand({ grantRolesToUser: "reviewer", roles: ["roleCreator"] })
```

Adding parents or privileges at creation also requires `grantRole`.
Setting address restrictions requires `setAuthenticationRestriction`
on the role's database. Use `dropRole` for deletion.

For incremental changes, FerretDB checks `grantRole` or `revokeRole`
on the database defining each parent role or the database targeted by
each privilege. Cluster privileges and privileges spanning databases
require the corresponding action on `admin`. FerretDB checks the whole
request before changing the role.

**Full replacement can revoke access across databases.** Delegated
`updateRole` and `updateUser` with a `roles` field require `revokeRole`
on `{ db: "", collection: "" }`, even for empty lists. New roles and
privileges still require `grantRole` in their respective scopes.
Only roles defined on `admin` can carry the cross-database grant.
Use incremental commands when an administrator manages just one database.

#### Local user metadata

The setup user can store a BSON document in `customData` with `createUser`
or replace it with `updateUser`. Omitting the field preserves the document.
Use `{}` to clear its contents. Metadata does not grant permissions.

```javascript
reports.runCommand({
  updateUser: "analyst",
  customData: { team: { name: "ops" }, tags: ["exports"] }
})
reports.runCommand({
  usersInfo: 1,
  filter: { "customData.team.name": "ops", "customData.tags": "exports" }
})
reports.runCommand({ usersInfo: "analyst", showCustomData: false })
```

The filter narrows the selected users using FerretDB's query matcher.
It runs after field selection, so hidden metadata and credentials cannot
satisfy equality tests. Use an exact user selector without a filter when
requesting privilege or authentication restriction details.

#### Local SCRAM address restrictions

Set `authenticationRestrictions` in `createUser` or `updateUser` to limit
new logins by client IP and the server IP that accepted the connection.
Replace the example addresses with your own before applying this rule.

```javascript
reports.runCommand({
  updateUser: "analyst",
  authenticationRestrictions: [
    { clientSource: ["192.0.2.0/24"], serverAddress: ["198.51.100.10"] },
    { clientSource: ["2001:db8:1::/64"] }
  ]
})
reports.runCommand({ usersInfo: "analyst", showAuthenticationRestrictions: true })
```

One rule must match in full. Each field accepts any listed IPv4 or IPv6
address or CIDR range. An empty field list matches no address. Set
`authenticationRestrictions: []` to remove all rules. Omitting the option
on update preserves the existing rules. FerretDB rejects malformed addresses
and empty rule documents before saving them.

Checks use the actual socket endpoints, so a proxy can change which address
FerretDB sees. Unix sockets have no matching IP address. Existing sessions
remain open after updates. Test a new connection before closing your
administrative session. These checks apply to local SCRAM accounts.
[Custom diagnostic roles](#custom-diagnostic-roles) can add address rules
to the user's own restrictions.

### Authentication Commands

| Command        | Argument | Status | Comments                                                  |
| -------------- | -------- | ------ | --------------------------------------------------------- |
| `authenticate` |          | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1731) |
| `getnonce`     |          | ❌     | Deprecated                                                |
| `logout`       |          | ✅     |                                                           |
| `saslStart`    |          | ✅     |                                                           |

### Custom diagnostic roles

With local SCRAM enabled, the configured setup account can define a
role on `admin` using any subset of the cluster actions in the
[diagnostic role table](#diagnostic-role-actions). For example, grant an
existing user access to other users' operations without granting session
listing, application data access or permission to interrupt operations.

```javascript
const admin = db.getSiblingDB("admin")
admin.runCommand({
  createRole: "operationObserver",
  roles: [],
  privileges: [{ resource: { cluster: true }, actions: ["inprog"] }]
})
db.getSiblingDB("reports").runCommand({
  grantRolesToUser: "analyst",
  roles: [{ role: "operationObserver", db: "admin" }]
})
admin.runCommand({ rolesInfo: "operationObserver", showPrivileges: true })
```

To change only session visibility, use the same privilege document
for grants and revocations. Repeating either command has no further
effect. Both commands preserve the existing `inprog` grant.

```javascript
const privileges = [{ resource: { cluster: true }, actions: ["listSessions"] }]
admin.runCommand({ grantPrivilegesToRole: "operationObserver", privileges })
admin.runCommand({ revokePrivilegesFromRole: "operationObserver", privileges })
```

Use `updateRole` to replace the entire privilege list. This example
keeps operation visibility and adds cross-user session listing.

```javascript
admin.runCommand({
  updateRole: "operationObserver",
  privileges: [{ resource: { cluster: true }, actions: ["inprog", "listSessions"] }]
})
```

Existing connections use the new privileges on their next command.
An empty privilege list clears direct actions and preserves inherited actions. Use
`admin.runCommand({ dropRole: "operationObserver" })` to remove assignments
and the role definition. Recreating the name does not restore assignments.
FerretDB stores these definitions in `admin.system.roles`. Role changes and
user updates are serialized within one server process. Removing assignments
and deleting a role are separate writes. If a drop fails, inspect the
remaining assignments before retrying.

#### Inheriting diagnostic and database roles

A custom role on `admin` can inherit other custom diagnostic roles and
the supported actions of `clusterMonitor`, `clusterManager`, `hostManager`
and `clusterAdmin`. Use `roles: []` for no parents. A string names a role
on `admin`. You can also use `{ role: "operationObserver", db: "admin" }`.

```javascript
admin.runCommand({
  createRole: "onCall",
  roles: ["operationObserver"],
  privileges: []
})
admin.runCommand({ grantRolesToRole: "onCall", roles: ["clusterMonitor"] })
admin.runCommand({ rolesInfo: "onCall", showPrivileges: true })
admin.runCommand({ revokeRolesFromRole: "onCall", roles: ["clusterMonitor"] })
```

The `roles` and `privileges` fields show direct grants. Check
`inheritedRoles` for all parents and `inheritedPrivileges` for the
combined actions. Revoking one parent preserves actions available
through another parent or a direct grant. Dropping a role removes its
links from other roles as well as users.

Use `updateRole` with just `roles` to replace the parents while keeping
direct actions. A missing parent fails with error 31. Direct and indirect
cycles fail with error 49.

A custom role on `admin` can also inherit supported built-in database
roles. Qualify each role with the database where it applies. For example,
the following commands let a user read two databases and write only to
`reports` through a nested role.

```javascript
admin.runCommand({
  createRole: "reportReader",
  roles: [
    { role: "read", db: "reports" },
    { role: "read", db: "archive" }
  ],
  privileges: []
})
admin.runCommand({
  createRole: "reportEditor",
  roles: ["reportReader", { role: "readWrite", db: "reports" }],
  privileges: []
})
db.getSiblingDB("reports").runCommand({
  grantRolesToUser: "analyst",
  roles: [{ role: "reportEditor", db: "admin" }]
})
```

Removing `readWrite@reports` from `reportEditor` leaves read access through
`reportReader`. Check `rolesInfo` with `showPrivileges: true` for the
combined permissions. A database role retains its original scope through
each level of inheritance. Direct namespace grants currently support
only [cursor cancellation](#scoped-cursor-cancellation).

#### Database-scoped custom roles

The setup account can create roles on an application database using
`privileges: []` and a list of existing roles on that same database.
String names resolve on the database where you issue the command.

```javascript
const reports = db.getSiblingDB("reports")
reports.runCommand({
  createRole: "reviewer",
  roles: ["read"],
  privileges: []
})
reports.runCommand({
  createRole: "leadReviewer",
  roles: ["reviewer", "dbAdmin"],
  privileges: []
})
reports.runCommand({ grantRolesToUser: "analyst", roles: ["reviewer"] })
reports.runCommand({ rolesInfo: "leadReviewer", showPrivileges: true })
```

To assign the same role to a user authenticated on another database,
run `grantRolesToUser` there and pass `{ role: "reviewer", db: "reports" }`
in the roles array. A role called `reviewer` on another database is
independent. Updating or dropping one leaves the other intact.

Only roles defined on `admin` may inherit across databases or receive
cluster privileges. Other databases reject those grants with error 49.
FerretDB rejects role definitions on `local` and `$external`. The same
address restrictions and inheritance checks apply to application roles.

#### Scoped reads

To let an existing local SCRAM user read one collection, run these
commands as the setup account.

```javascript
const reports = db.getSiblingDB("reports")
const dailyRead = {
  resource: { db: "reports", collection: "daily" },
  actions: ["find"]
}
reports.runCommand({ createRole: "dailyReader", roles: [], privileges: [dailyRead] })
reports.runCommand({ grantRolesToUser: "analyst", roles: ["dailyReader"] })
```

The analyst can run `find`, `count`, `distinct`, read-only aggregations
and supported read explains on `reports.daily`. A join with `products`
requires a second grant for `reports.products`, even inside a `$facet`
branch. Each `getMore` checks the current grants again. To revoke access
while the analyst is connected, run the following as the setup account.

```javascript
reports.runCommand({ revokePrivilegesFromRole: "dailyReader", privileges: [dailyRead] })
```

Other roles may still grant access. A scoped `find` grant alone excludes system
collections, change streams, diagnostic stages, full catalog listings and
writes including `$out` and `$merge`. To authorize a watch, also grant
[`changeStream` at the watch scope](../aggregation-operations/aggregation-stages.md#change-streams).

#### Scoped cursor cancellation

Use `killAnyCursor` on a collection resource to let an operator close
other users' cursors without granting read access. For example, run
these commands as the local SCRAM setup account for an existing user
on `reports`.

```javascript
const reports = db.getSiblingDB("reports")
const grant = {
  resource: { db: "reports", collection: "daily" },
  actions: ["killAnyCursor"]
}
reports.runCommand({ createRole: "cursorCloser", roles: [], privileges: [grant] })
reports.runCommand({ grantRolesToUser: "operator", roles: ["cursorCloser"] })
```

The operator can run `killCursors` on `reports.daily`. This grant
does not authorize `find`, `getMore`, or access across transaction
boundaries. To remove it, run the following as the setup account.

```javascript
reports.runCommand({ revokePrivilegesFromRole: "cursorCloser", privileges: [grant] })
```

An empty collection name covers ordinary collections in the specified
database. Only roles defined on `admin` may specify another database
or an empty database name. With an empty database name, a named collection
matches across databases. Leaving both fields empty covers ordinary
collections outside `local` and `config`. Wildcard collection names
exclude `system.` and `$` prefixes.

FerretDB requires the original cursor namespace and reports an unauthorized
cursor ID in `cursorsNotFound`. MongoDB 8 and 9 can return Unauthorized
(error 13) for the same denied request.

#### Restricting diagnostic roles by address

Use `authenticationRestrictions` on `createRole` or `updateRole` to
limit new SCRAM logins. The following example permits a connection
from either of two documentation networks. Replace the example ranges
with your actual client networks before applying it.

```javascript
admin.runCommand({
  updateRole: "operationObserver",
  authenticationRestrictions: [
    { clientSource: ["192.0.2.0/24"] },
    { clientSource: ["2001:db8::/32"] }
  ]
})
admin.runCommand({
  rolesInfo: "onCall",
  showAuthenticationRestrictions: true
})
```

A new connection must satisfy the user's own rules and each restricted
role, including parents of `onCall`. Within each group, one complete
rule must match. Incompatible groups prevent login even if another
role has no restrictions. Existing connections stay open.

Inspect `inheritedAuthenticationRestrictions` to see the separate rule
groups. Inherited host addresses appear as single-host CIDR ranges.
Omitting the option preserves a role's rules. Pass
`authenticationRestrictions: []` to remove that role's direct rules.
The user's rules and other roles' rules still apply.

#### Removing all roles defined on a database

Run `dropAllRolesFromDatabase` as the setup account or with `dropRole`
on the target database.
The target is the database that defines the roles. The command removes
assignments from users across **all** authentication databases and removes
matching parent links from other custom roles.

For example, `db.getSiblingDB("reports").runCommand({ dropAllRolesFromDatabase: 1 })`
revokes assignments such as `read@reports` and `readWrite@reports`.
It leaves built-in definitions available for reassignment and preserves
grants defined elsewhere. A user with `readAnyDatabase@admin` may still
have access to reports.

**Review grants before running this command on admin.** It also deletes
all custom roles defined on `admin`, including their parent links and
address restrictions. Removing a restriction may allow new logins.
The reply field `n` counts deleted custom definitions only. A zero count
can still mean that users lost built-in role assignments. Assignment
cleanup and definition deletion are separate writes.

### Role Management Commands

| Command                    | Argument                     | Status | Comments                                                  |
| -------------------------- | ---------------------------- | ------ | --------------------------------------------------------- |
| `createRole`               |                              | ⚠️     | Create a local SCRAM role |
|                            | `privileges`                 | ⚠️     | Cluster actions, scoped reads and writes, catalog management, account and role management, cursor cancellation |
|                            | `roles`                      | ⚠️     | Supported built-ins and custom roles |
|                            | `authenticationRestrictions` | ⚠️     | Local SCRAM address rules |
|                            | `writeConcern`               | ⚠️     |                                                           |
|                            | `comment`                    | ⚠️     |                                                           |
| `dropRole`                 |                              | ⚠️     | Remove a custom role and its assignments |
|                            | `writeConcern`               | ⚠️     |                                                           |
|                            | `comment`                    | ⚠️     |                                                           |
| `dropAllRolesFromDatabase` |                              | ⚠️     | [Local SCRAM roles and grants](#removing-all-roles-defined-on-a-database) |
|                            | `writeConcern`               | ⚠️     |                                                           |
|                            | `comment`                    | ⚠️     |                                                           |
| `grantPrivilegesToRole`    |                              | ⚠️     | Local custom roles |
|                            | `privileges`                 | ⚠️     | Cluster actions, scoped reads and writes, catalog management, account and role management, cursor cancellation |
|                            | `writeConcern`               | ⚠️     |                                                           |
|                            | `comment`                    | ⚠️     |                                                           |
| `grantRolesToRole`         |                              | ⚠️     | Local SCRAM roles |
|                            | `roles`                      | ⚠️     | Supported built-ins and custom roles |
|                            | `writeConcern`               | ⚠️     |                                                           |
|                            | `comment`                    | ⚠️     |                                                           |
| `invalidateUserCache`      |                              | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1533) |
| `revokePrivilegesFromRole` |                              | ⚠️     | Local custom roles |
|                            | `privileges`                 | ⚠️     | Cluster actions, scoped reads and writes, catalog management, account and role management, cursor cancellation |
|                            | `writeConcern`               | ⚠️     |                                                           |
|                            | `comment`                    | ⚠️     |                                                           |
| `revokeRolesFromRole`      |                              | ⚠️     | Local SCRAM roles |
|                            | `roles`                      | ⚠️     | Supported built-ins and custom roles |
|                            | `writeConcern`               | ⚠️     |                                                           |
|                            | `comment`                    | ⚠️     |                                                           |
| `rolesInfo`                |                              | ⚠️     | Built-in and custom roles                       |
|                            | `showPrivileges`             | ⚠️     | Boolean or asUserFragment for local roles                 |
|                            | `showAuthenticationRestrictions` | ⚠️  | Direct and inherited address rules                               |
|                            | `showBuiltinRoles`           | ✅     | Lists supported built-ins for rolesInfo: 1                |
|                            | `comment`                    | ⚠️     |                                                           |
| `updateRole`               |                              | ⚠️     | Replace parents, privileges or address rules |
|                            | `privileges`                 | ⚠️     | Cluster actions, scoped reads and writes, catalog management, account and role management, cursor cancellation |
|                            | `roles`                      | ⚠️     | Supported built-ins and custom roles |
|                            | `authenticationRestrictions` | ⚠️     | Local SCRAM address rules |
|                            | `writeConcern`               | ⚠️     |                                                           |
|                            | `comment`                    | ⚠️     |                                                           |

### Replication Commands

FerretDB v1 (SQLite) presents itself as a single-node, always-primary replica set
of one — enough for a MongoDB-wire client's oplog tailing (e.g. Meteor's OpLog
mode), not real multi-node replication or elections. See the CHANGELOG for details.

| Command             | Argument | Status | Comments                                                     |
| ------------------- | -------- | ------ | ------------------------------------------------------------ |
| `replSetInitiate`   |          | ✅     | Single-node RS; auto-creates the capped `local.oplog.rs`     |
| `replSetGetStatus`  |          | ✅     | Single-member primary status for `rs.status()`               |
| `replSetGetConfig`  |          | ✅     | Single-member config for `rs.conf()`                         |

### Reading grouped oplog entries

For collections with a stable UUID, a successful batch of inserts or deletes
outside a transaction can produce a command record in `local.oplog.rs`.
Tailers should read both direct entries for their namespace and entries
with `op: "c"`, `ns: "admin.$cmd"` and a matching `o.applyOps.ns`.
Process each matching element of `o.applyOps` in array order. Each element
includes the operation, source namespace, collection UUID (`ui`) and
document (`o`). Inserts also include the identifier in `o2`.

Inserts preserve input order. Deletes use groups of up to ten documents
and reverse selection order within each group. Large identifiers or
documents can cause smaller groups to fit the BSON size limit. A group
of one uses a direct entry. Collections without UUIDs keep direct entries.

### CRUD write concern

Outside transactions, `insert`, `update`, `delete` and `findAndModify` validate
`writeConcern` before writing. Use `{w: 1}` for local acknowledgment.
`{w: "majority"}` also acknowledges locally on a single member.
With `{w: 0}`, drivers can send an OP_MSG with `moreToCome`. FerretDB
executes the command without sending a reply on that connection.

A standalone server rejects `w: 2` and unknown named modes with error 2
before the write. In single-member replica set mode, the write can succeed
while the reply contains a `writeConcernError`. Check the result before
retrying an increment or another operation that could apply twice.

| Requested acknowledgment | Single-member error |
| --- | --- |
| 2 to 50 members | 100, UnsatisfiableWriteConcern |
| Unknown named mode | 79, UnknownReplWriteConcern |
| Unknown replica tag | 4, NoSuchKey |
| Expired negative timeout for an acknowledged local write | 64, WriteConcernFailed |

Numeric `w` values truncate toward zero and must then fall between 0 and
50. Unknown fields, malformed tags and simultaneous `j: true` and
`fsync: true` fail before execution. Durability follows the configured
backend. The flags do not change its flush policy. FerretDB does not
replicate writes or wait for remote members during a positive `wtimeout`.

### Catalog write concern

Outside transactions, `create`, `createIndexes`, `collMod`, `dropIndexes`,
`renameCollection`, `drop` and `dropDatabase` use the same
[write concern options](#crud-write-concern) as CRUD commands.
Malformed options fail before the catalog changes. For example, `w: 51`
returns error 9 and leaves the target collection intact.

On a single-member replica set, requesting `w: 2` can change the catalog
and return `writeConcernError` with code 100. Check the catalog before
retrying. When `dropDatabase` removes an existing database, an unsatisfied
acknowledgment is a command error even though the local drop has taken
effect. A missing database produces a write concern error instead.

### Retryable writes

With the legacy oplog enabled, `insert`, `update`, `delete` and
`findAndModify` requests carrying `lsid` and `txnNumber` outside a transaction
record the authenticated session and transaction number. Each successful
write gets a `stmtId`. Numbering starts at zero or the supplied `stmtId`.
Alternatively, provide an int32 `stmtIds` array with one ID per input
statement. Failed statements leave gaps in the sequence. Specifying both
forms returns error 72. A length mismatch returns 16 and incorrect types
return 14. Retryable updates with `multi: true` and deletes with `limit: 0`
return write error 72.

A grouped insert carries `multiOpType: 1` and a statement ID on each
operation in `o.applyOps`. Entries for the same session and transaction
number link through `prevOpTime` across requests. The first link has
timestamp zero and term -1.

To retry a write, reuse the authenticated session, transaction number and
statement IDs. Keep each ID attached to its original operation even when
resending just part of a batch. For example, after inserting statements
`[2, 4]`, submitting `[4, 6]` replays the result of statement 4 and executes
statement 6. The reply includes both in `n` and lists `[4]` in
`retriedStmtIds`. Updates retain modification counts and report upsert IDs
at their positions in the new batch. A repeated `findAndModify` returns the
original result with `retriedStmtId`. Failed statements, unmatched writes
and updates that changed nothing run again on retry.

FerretDB keeps the latest write history in memory for each active session.
Older transaction numbers return `TransactionTooOld` (225). Reusing an ID
for a different command or namespace returns 217. After 100,000 results
or 32 MiB of stored images and upsert documents, a request adding statements
to that number also returns 217. A server restart, session expiration or
switch to another process can allow a write to run again.

## Session Commands

Related [issue](https://github.com/FerretDB/FerretDB/issues/8).

Related [issue](https://github.com/FerretDB/FerretDB/issues/153).

SQLite and native PostgreSQL support transactions on ordinary collections.
Insert and update batches stop at the first write error inside a transaction,
even with `ordered: false`. For example, a duplicate key before an invalid
document returns 11000 at the duplicate's index. A validation failure first
returns 121 with the validation details when they fit. Both failures roll
back earlier statements in the transaction. A subsequent commit returns
`NoSuchTransaction` (251).

Transactional inserts write one document at a time to preserve error order.
Within one FerretDB server, `collMod` waits for the transaction to finish.
A transaction started after the change uses the new validator. This
serialization does not coordinate separate FerretDB processes.

With the legacy oplog enabled (`FERRETDB_REPL_SET_NAME`), the backend
determines which writes can be committed atomically.

- **Native PostgreSQL** writes user data and legacy `local.oplog.rs`
  entries on the same connection in one transaction. Other sessions see
  both after commit. A failed oplog append or an abort rolls back both.
  Tailing clients receive a notification after a successful commit.
  Each write transaction produces an `admin.$cmd` record with `o.applyOps`,
  `lsid` and `txnNumber`. Operations appear in statement order, including
  explicit collection creation, inserts, replacement-style updates and
  deletes. Read-only transactions produce no oplog records.

  Large transactions span multiple records. Earlier records carry
  `o.partialTxn: true`. The last carries the total operation count in
  `o.count`. Follow `prevOpTime` back to the first record, whose timestamp
  link is zero and term is -1. A namespace filter may omit records from
  other databases in the same transaction. Use the session ID and
  transaction number to retrieve the whole chain. If one operation cannot
  fit the BSON size limit with its metadata, the transaction rolls back.
- **SQLite** uses separate database files for user data and the oplog.
  Transactions with the oplog enabled are read-only. You can use `find`,
  `distinct` and supported read-only aggregations, fetch additional cursor
  batches, then commit or abort. Writes and collection creation return
  error 263. A rejected write aborts an active transaction.

Reads from a missing database return
empty results without creating storage. SQLite transactions stay within
one database. An insert, upsert or explicit collection creation can create
that database even after an empty read. Other sessions see the database
and its first collection together after commit. A write attempt can leave
an empty SQLite file on disk after rollback. The database stays hidden
across restarts and later writes can reuse the file.

Native PostgreSQL can include several FerretDB databases mapped to schemas
on the same PostgreSQL connection. Creating the first collection in a
missing database creates its schema and catalog inside the transaction.
All writes, new schemas and new collections commit or roll back together. Open cursors
stay bound to their original namespace.

For example, with the Node.js MongoDB driver and an already connected
`client`, use one session for both databases on native PostgreSQL.
The first inserts can create both `sales` and `shipping`.

```js
await client.withSession(async session => {
  await session.withTransaction(async () => {
    await client.db("sales").collection("orders").insertOne(
      { _id: "A101", status: "paid" }, { session }
    )
    await client.db("shipping").collection("queue").insertOne(
      { orderId: "A101" }, { session }
    )
  })
})
```

Within an existing database a missing collection acts like an empty input for reads, including
`distinct`, `countDocuments()` and `$lookup`. Deletes and updates without
upsert match nothing and leave the collection absent. On both backends, use
`create` inside the transaction or let an insert or upsert create an ordinary
collection. The transaction can immediately query the new collection.
Other sessions see the collection, its unique `_id` index and change events
after commit. Aborting discards them together.

Transactions can read capped collections with the default, `local` or
`majority` read concern. A transaction started with `snapshot` cannot
read a capped collection, even on a later command or through a nested
`$lookup` or `$graphLookup`. SQLite also allows reads from time-series
collections with any supported transaction read concern, including
`snapshot`. Writes to capped and time-series collections and direct
access to internal bucket collections remain unavailable in transactions.

Start a
transaction with the MongoDB driver's session API and use that session for
each operation.
Supported operations include `insert`, `update`, `delete`, `findAndModify`,
`distinct`, and `find` with ordinary cursors. Read-only aggregation supports
same-database `$lookup`, collectionless `$documents`, and driver methods such
as `countDocuments()`. Transactions reject stages such as `$changeStream`,
`$out`, `$merge`, and `$unionWith`, including in nested pipelines.
Use the same transaction to continue or close a cursor with `getMore` or
`killCursors`.
Cursor ownership includes the username, authentication database and,
for local SCRAM accounts, the account ID. Dropping and recreating a user
creates a new identity even with the same password. Inspecting or
interrupting the old account's operations then requires a cross-user grant. Revoking a database read grant blocks subsequent `getMore`
requests on the existing connection.

A replacement account or a same-named user from another database receives
`CursorNotFound` from `getMore`. For `killCursors`, the ID appears in
`cursorsNotFound` unless the caller has `killAnyCursor`. This also applies
to sessionless cursors and change streams.

Transaction cursors close when the transaction ends. Expiring a session
cancels its cursors and rolls back an open transaction. Reusing the logical
session ID does not restore those cursors. Setting `noCursorTimeout` does
not extend the lifetime of a session or its transaction. FerretDB rolls back
pending writes on abort, on an operation error, or when the session ends.

Ending a session during an active `find`, `aggregate`, `count` or `distinct`
signals cancellation and returns `Interrupted` (11601). This includes reads
that are still preparing their first batch. Reusing the logical session ID
starts a new session lifetime. A backend call that ignores cancellation
can delay the reply.

For writes outside a transaction, FerretDB watches the logical session
before waiting for the server's write lock. Queued and running writes keep
their session active until they finish. Explicitly ending the session interrupts
a queued insert, update, delete or `findAndModify` with code 11601.
The queued write cannot resume when the lock becomes available, even if
the client reuses the session ID. Cancellation also signals a running
write, including an update pipeline evaluating an expression. Changes
already committed outside a transaction can persist after interruption.

Cancellation stops subsequent statements even with `ordered: false`.
For example, if the first update commits and the session ends during the
second update's expression evaluation, the first change remains and
FerretDB skips the third update. A canceled bulk insert also skips the
fallback that retries individual documents. Check the stored results
before resubmitting a batch with non-idempotent operations such as `$inc`.

SQLite, PostgreSQL and MySQL check cancellation while encoding documents
and preparing delete keys. Shared SQL backends check between rows. SAP HANA
DocStore runs each storage batch of inserts, updates or deletes in a SQL
transaction and requests rollback on cancellation or a statement error.
Database and collection creation happen separately. A single client command
can span several storage batches, so an earlier batch may already be committed.
The DocStore transaction helper has local rollback coverage. To verify it
against a live server, set `FERRETDB_HANA_URL` and run `bash build.sh unit`.

If `killOp` interrupts a transaction’s active `getMore`, the client receives
`Interrupted` (11601). Ending the session with `killSessions` or `endSessions`
during the batch returns `CursorNotFound` (43). Both paths close the cursor
and discard pending writes. A canceled statement also triggers rollback
when its result was already buffered.

The transaction lifetime is one minute. Other mutation commands wait for the
active transaction to finish. Changes, including native
change-stream journal entries, become visible to other sessions on commit.
PostgreSQL uses repeatable-read isolation. Within a transaction, PostgreSQL
vector queries rank candidates from the transaction snapshot using FerretDB's
exact search path.

| Command                    | Argument       | Status | Comments                                                  |
| -------------------------- | -------------- | ------ | --------------------------------------------------------- |
| `abortTransaction`         |                | ⚠️     | Supported on SQLite and native PostgreSQL                  |
|                            | `txnNumber`    | ✅     |                                                           |
|                            | `writeConcern` | 🟡     | See [transaction write concern](#transaction-write-concern). |
|                            | `autocommit`   | ✅     | Must be `false`.                                           |
|                            | `comment`      | ⚠️     |                                                           |
| `commitTransaction`        |                | ⚠️     | Supported on SQLite and native PostgreSQL                  |
|                            | `txnNumber`    | ✅     |                                                           |
|                            | `writeConcern` | 🟡     | See [transaction write concern](#transaction-write-concern). |
|                            | `autocommit`   | ✅     | Must be `false`.                                           |
|                            | `comment`      | ⚠️     |                                                           |
| `endSessions`              |                | ⚠️     | Ends the selected sessions and closes their cursors. |
| `killAllSessions`          |                | ⚠️     | Closes cursors for the sessions selected for termination. |
| `killAllSessionsByPattern` |                | ⚠️     | Matches by `uid` or `lsid`. A pattern with neither selects all sessions. |
| `killSessions`             |                | ⚠️     | Terminates the selected sessions and closes their cursors. |
| `refreshSessions`          |                | ⚠️     | Refreshes local session activity and extends the session idle timeout. |
| `startSession`             |                | ⚠️     | Creates a local logical session with a 30-minute idle timeout. |

### Read concern

For `find`, `aggregate`, `distinct` and `count`, FerretDB validates the
read concern document before executing the query. Use `afterClusterTime`
with `local`, `majority` or `snapshot` for local session ordering. A level
alone does not provide replication guarantees. Unknown fields return
40415, duplicate fields return 40413, invalid level names return 2 and
conflicting options return 72.

The following restrictions apply outside transactions. Omit the level
or use `local` for catalog and statistics queries.

| Command | Read concern restriction |
| --- | --- |
| `listCollections`, `listDatabases`, `listIndexes`, `collStats`, `dbStats` | Only `local` is accepted. |
| `count` | `snapshot` is rejected. |
| `aggregate` with `$changeStream` | Omit the level or request `majority`. |
| `aggregate` with `$out` or `$merge` | `linearizable` is rejected before the target collection is modified. |

For `explain`, put `readConcern` and `maxTimeMS` on the outer command.
Only the outer concern controls the causal wait. In the nested `find`,
`count`, `distinct` or `aggregate`, the server checks the BSON type of
`readConcern` without applying its options. For these four commands,
`distinct` rejects an explicit null with error 14. The other three treat
it as omitted.

The optional `readConcern.provenance` field identifies the source of the
setting. FerretDB accepts `clientSupplied`, `implicitDefault`,
`customDefault` and `getLastErrorDefaults`. This metadata does not change
the level or configure a server default.

A historical snapshot (`level: "snapshot"` with `atClusterTime`) or a
replication wait (`afterOpTime`) returns `NotImplemented` (238) outside
transactions. FerretDB cannot satisfy either request from current data.

### Transaction read concern

Set read concern on the first statement using the driver's transaction
options. FerretDB accepts `local`, `majority` and `snapshot`. Each uses the
backend's transaction isolation. Selecting `majority` adds no replication
guarantee. Later commands, including commit and abort, must omit
`readConcern` or send an empty document. A rejected read concern on a
finish command leaves the transaction open until it expires or the client
finishes it with valid options.

FerretDB rejects `available`, `linearizable` and `afterOpTime` in a transaction.
Historical reads with `snapshot` and `atClusterTime` return
`OperationNotSupportedInTransaction` (263).

#### Local session ordering

Outside transactions, session replies for `insert`, `update`, `delete` and
`findAndModify` report the completed write's `operationTime`. Ordinary
`find`, `aggregate`, `count` and `distinct` reads accept
`readConcern.afterClusterTime` and report the server's local operation time.
A read after a completed write can proceed even while a later transaction
is open.

With `FERRETDB_REPL_SET_NAME` configured, the single member rejects an
`afterClusterTime` beyond its known clock with error 72. This applies to
ordinary reads and transaction starts. Use a timestamp returned by the
same server, such as a completed write's `operationTime`, a change stream
batch's `operationTime` or `$$CLUSTER_TIME`. A read may wait for an
in-flight mutation before opening its snapshot. The clock is local to
this server process.

In standalone mode a future timestamp waits for a local write or the wall
clock to reach it. Use `maxTimeMS` to bound the wait. An expired wait
returns code 50.

For `find` and `aggregate`, the initial causal wait and active cursor batches
share the original `maxTimeMS` budget. Time spent waiting for the client to
request another batch does not count. Ordinary session `getMore` replies
outside transactions include `operationTime`, including the final batch.
Change streams continue to use their journal timestamps.

For example, use the same causally consistent Node.js driver session for
both operations so the driver carries the timestamp.

```js
await client.withSession({ causalConsistency: true }, async session => {
  await orders.insertOne({ _id: "A100", status: "new" }, { session })
  return orders.findOne({ _id: "A100" }, { session, maxTimeMS: 2000 })
})
```

#### Ordering transactions

A successful `commitTransaction` returns a BSON timestamp in `operationTime`.
To read after that commit, pass its timestamp as `readConcern.afterClusterTime`
on the first statement of another transaction on the same FerretDB server.
Drivers can send this automatically, including when the first statement is
a write. The following example uses two MongoDB Node.js driver sessions.

```js
await writer.withTransaction(async () => {
  await orders.insertOne({ _id: "A101" }, { session: writer })
})
reader.advanceOperationTime(writer.operationTime)
await reader.withTransaction(async () => {
  return orders.findOne({ _id: "A101" }, { session: reader, maxTimeMS: 2000 })
})
```

The wait happens before the transaction takes the mutation lock or opens
its snapshot. Completed local writes advance the clock. When idle, the
clock reaches increment zero at each new second. A future timestamp cannot
advance the server clock. If `maxTimeMS` expires while waiting, the command
returns code 50 without opening a storage transaction.

Use timestamps from this running FerretDB instance. The clock is in memory
and cannot establish replication progress, ordering across restarts or
visibility on another server. Change stream resume tokens remain separate.

### Transaction write concern

Set write concern through the driver's transaction options. On the wire,
send it with `commitTransaction` or `abortTransaction`. A statement with
an explicit write concern such as `{w: 1}` fails with `InvalidOptions` (72).
An empty document, a recognized provenance alone or a zero timeout uses
the default. FerretDB parses the fields before checking whether the
statement may specify them. For example, `{w: false}` fails with code 9.
Malformed finish options leave the transaction open for another attempt.

On the wire, `commitTransaction` and `abortTransaction` accept `w: 0`,
although drivers may require acknowledged transactions. A local
acknowledgment accepts `w: 1` or `w: "majority"`. Numeric `j` and `fsync`
flags have the same effect as booleans. Aborting discards pending changes
without requesting a durable commit.

When checking `j: true` or `fsync: true`, FerretDB watches both the commit
request and the transaction lifetime. If cancellation is detected before
submission, FerretDB requests rollback even if the durability check returned
success. A session ending or timing out can discard its transaction history.

Once the backend receives the commit, cancellation alone cannot establish
whether it succeeded. Retrying the commit in the same live session returns
the recorded success or uncertain outcome without submitting a second
storage commit. Missing session history does not prove rollback.

In single-member replica set mode, an unsatisfied acknowledgment follows
the local commit or abort. For example, a commit with `w: 2` returns
`writeConcernError` 100 even though the data is visible. Retry the commit
with the same session and transaction number to check the outcome. Replaying
the transaction body could apply its changes twice. Unknown modes return
79 and unknown tags return 4. FerretDB reports an expired negative timeout
as error 64 on acknowledged finishes. Positive timeouts add no remote
replication wait. Without replica set mode, remote acknowledgment requests
fail with code 263 before finishing the transaction.

On native PostgreSQL with `fsync=on`, use `{writeConcern: {j: true}}` or
`{writeConcern: {fsync: true}}` on `commitTransaction` to require local
write-ahead log persistence. Request only one option. FerretDB raises
`synchronous_commit=off` to `local` for this transaction and preserves
stronger settings. A repeated commit can repeat the original guarantee.
It cannot add a durability request after a successful ordinary commit.

On disk-backed SQLite, `commitTransaction` accepts the same durability
requests in WAL and DELETE journal modes. SQLite requires the synchronization
level to be set before the transaction begins. FerretDB therefore uses
`synchronous=EXTRA` for all explicit multi-document transactions, even if the
client omits write concern at commit. This can increase commit latency.
The connection returns to its configured setting afterward. Ordinary
single-command writes keep their existing settings.

In-memory SQLite, other SQLite journal modes, and PostgreSQL with `fsync=off`
reject these commit durability requests with code 263. A rejected option leaves an open
transaction available for an explicit abort or a supported commit.

### Transaction retries

After a successful commit, repeating `commitTransaction` with the same
session, transaction number and write concern succeeds. Continuing the
transaction or calling `abortTransaction` returns `TransactionCommitted`
(code 256) without a retry label.

SQLite returns `WriteConflict` (112) with `TransientTransactionError`
when an explicit transaction encounters `SQLITE_BUSY` while starting,
writing or committing. This includes a deferred transaction whose WAL
snapshot became stale after another connection wrote to the database.
A reader in rollback journal mode can also block a commit. If the busy
timeout expires at commit, the SQLite driver rolls back the transaction.
Retry the whole transaction on a fresh snapshot. A longer busy timeout
can help with short lock waits, but cannot refresh a stale snapshot.

A SQLite capacity failure (`SQLITE_FULL`) during transaction preparation
can mean that a database page limit or available disk space was exhausted.
If a pre-commit hook fails with this error, FerretDB requests rollback and
returns `OutOfDiskSpace` (14031) without a retry label. A pre-commit I/O
error returns `OperationFailed` (96). Correct the storage problem before
starting a new transaction.

### Recovering a SQLite write transaction

File-backed SQLite stores the latest committed write transaction number
and requested durability for each user and session in a private table
inside the application database. The marker commits with the data. A
failure to save it rolls back the transaction. Read-only transactions,
writes that change no rows and in-memory databases have no persistent
commit marker.

If SQLite reports `SQLITE_FULL` or `SQLITE_IOERR` during commit, FerretDB
discards the file connection and checks for a matching marker. Because
`commitTransaction` is sent to `admin`, FerretDB checks active and retired
database files and uses the highest recorded number for that user and
session. A matching marker confirms success even after a restart. Retry
only the commit with the original session and transaction number. A retry
cannot retroactively request stronger durability.

If the live outcome remains uncertain, FerretDB returns `HostUnreachable`
(6) with `RetryableWriteError`. This can indicate a local storage problem.
After restoring storage, retry the commit. If the record is unavailable,
check application data before replaying any writes.

When a database has a commit table, `dropDatabase` removes its collections
and hides the database from `listDatabases`. FerretDB retains the file so
that commit retries can still find the original outcome. Confirming an
earlier commit never recreates the dropped collections. Session refresh
can expire old markers in hidden files.

A SQLite backup contains the commit history as of the snapshot. For
example, restoring a `VACUUM INTO` snapshot taken after transaction 7
cannot confirm transaction 8. Restore all database files from a consistent
point in time with the servers stopped. Reconcile later writes before
resuming the application.

Keep unrelated files and directories with the configured database extension
outside the data directory. If FerretDB cannot inspect the database files,
it rejects new transaction starts and rolls back pending writes at the
final check. Restore access before retrying. A missing file that was
already absent at startup cannot be detected from the directory alone.

FerretDB processes using the same SQLite directory and database filename
settings coordinate the final transaction number check through
`fcommit.fdb`. This file holds a SQLite lock during the check and commit.
Keep it in place while any server is running. Use a filesystem that
supports SQLite locking and upgrade all writers together. Two simultaneous
commits can contend even if they target different databases or sessions.
A busy lock returns `WriteConflict` (112). Retry the entire transaction
with a new number. If another server already committed the same or a
higher number for this user and session, the pending writes roll back
with `TransactionCommitted` (256) or `TransactionTooOld` (225), respectively.
Each write transaction still targets a single database file.

### PostgreSQL transaction conflicts

Native PostgreSQL can reject a transactional write, collection creation or commit because
another writer changed a row after the snapshot was taken or because
PostgreSQL detected a deadlock. FerretDB maps SQLSTATE `40001` and
`40P01` on these paths to `WriteConflict` (112) with the
`TransientTransactionError` label. Retry the whole transaction with a
fresh snapshot. Drivers can do this automatically with `withTransaction`.
Keep external effects such as sending email outside the retry callback.

This applies both to explicit `create` and to creating a collection
implicitly through `insert` or an upsert with `update` or `findAndModify`.
If a deadlock interrupts creation, the collection remains absent. Retry
the original operation as part of the new transaction.

A constraint can reject a commit even after the individual writes succeeded.
FerretDB maps SQLite commit-time constraint errors, PostgreSQL integrity
violations (SQLSTATE class `23`) and explicit PostgreSQL rollback responses
to `OperationFailed` (96) without a retry label. Check the underlying
constraint before starting another transaction. Repeating the commit for
the latest transaction in the same live session returns the same rejection
without sending another commit to storage. The reply omits driver details.

### Recovering a PostgreSQL commit

Native PostgreSQL records the latest committed transaction number for
each authenticated user and logical session in `"ferretdb.sessions".commits`.
The marker and the application changes commit together. An abort leaves
the previous marker intact. The backend role needs permission to create
the private schema and table on first use and to read and update them.
Even a read-only client transaction writes a marker.

If the commit reply is lost, FerretDB checks the marker. A matching
number confirms success, including after a FerretDB restart using the
same PostgreSQL database. Retry only `commitTransaction` with the original
session, user and transaction number. A retry cannot add a durability
guarantee that the original commit did not request. Aborting a recorded
commit returns `TransactionCommitted` (256). Starting another transaction
with its number also returns 256. Older numbers return `TransactionTooOld`
(225) when checked against the stored commit.

If a live commit remains uncertain, FerretDB returns `HostUnreachable`
(6) with `RetryableWriteError`. MongoDB drivers can then report
`UnknownTransactionCommitResult`. An absent record cannot prove rollback.
Session catalog refresh can remove old markers once the session is
inactive and the retention period has elapsed. After loss of both the
live history and the marker, a retry can return `NoSuchTransaction`.
Use a bounded retry policy and reconcile the write using an application
identifier if uncertainty persists. Replaying writes can duplicate data.

When a statement or finish command refers to a transaction that the session
records as successfully rolled back, FerretDB returns `NoSuchTransaction`
(code 251) with the `TransientTransactionError` label. A driver can retry the
whole transaction with a new transaction number. The original statement
error, such as a duplicate key, keeps its own error semantics.

A statement sent without `startTransaction` also receives this label if
the session has no transaction record or the statement names a newer
transaction number. The statement does not run or replace an active
transaction. An older number returns `TransactionTooOld` (225).

When a live session has a transaction or retryable write record,
`commitTransaction` and `abortTransaction` for a number above both records
return `NoSuchTransaction` with `TransientTransactionError`. Neither command
ends the existing transaction. In replica set mode, a retryable write with
a higher number rolls back an unfinished transaction on the same session
before acquiring write access. A subsequent commit or abort at or below
the retryable write number returns `TransactionTooOld`.

If both live and stored session history are missing, FerretDB omits the label on
commit and abort. It also omits it for a continuation after an
uncertain commit or failed rollback. In these cases a missing transaction
alone cannot confirm that writes were discarded.

## Aggregation pipelines

Related [issue](https://github.com/FerretDB/FerretDB/issues/1917).

| Command     | Argument | Status | Comments |
| ----------- | -------- | ------ | -------- |
| `aggregate` |          | ✅️    | Accepts explicit binary collation with `locale: "simple"`. Validates numeric strength, including Decimal128, before applying the binary locale. Explain validates collation for read pipelines and pipelines ending in a write stage. Ordinary collection source reads support named and key-pattern hints on SQLite and MySQL/MariaDB. See [locale-aware grouping and ranking](#locale-aware-grouping-and-ranking) for supported read pipelines. |
| `count`     |          | ✅     | Supports [locale-aware scans](#locale-aware-counts-and-distinct-values). Supports binary collation with `locale: "simple"` and named or key-pattern index hints on SQLite and MySQL/MariaDB. On SQLite, explicitly hinting a sparse index counts only indexed documents. Native PostgreSQL and shared SQL storage also honor recognized sparse hints for counts. The same rules apply to the aggregation used by driver `countDocuments` calls. |
| `distinct`  |          | ✅     | Supports binary and [locale-aware comparisons](#locale-aware-counts-and-distinct-values) with [index hints](#index-hints-with-collation). |

### Aggregation write concern

`aggregate` validates [write concern options](#crud-write-concern) before
executing the pipeline. For example, `{w: 51}` returns error 9 before
creating a destination. On a standalone server, `{w: 2}` fails with error 2
even for a read-only pipeline.

On a single-member replica set, read-only pipelines return their cursor
without a replication acknowledgment. For a terminal `$out` or `$merge`,
`{w: 2}` can return `writeConcernError` 100 after the destination has
changed. Check the destination before retrying a merge that increments
values. If a merge also hits a duplicate key, the reply can include
command error 11000 and a separate `writeConcernError` 100. Earlier
successful merge operations remain visible.

A successful write pipeline returns a closed cursor with an empty
first batch when the wire request expects a reply, including with `w: 0`.
An OP_MSG request with `moreToCome` receives no reply.

### Local merge batches

`$merge` groups writes up to the configured BSON document size (16 MiB
by default) or 100,000 operations. A row that brings a batch exactly to
the byte limit fits. The next row starts a new batch if it would exceed
the limit. The byte count depends on `whenMatched`.

| Mode | Bytes charged per source row |
| --- | --- |
| `replace` or `fail` | BSON size of the document |
| `merge` | BSON size of the document wrapped in `$set` |
| `keepExisting` | BSON size of the document wrapped in `$setOnInsert` |
| Update pipeline | Stage BSON sizes, seven bytes per stage plus seven for the array, and BSON for the per-row bindings, including implicit `$$new` when present |

The local estimate excludes the match filter and command-level variables.
For example, if the first row has no target match with
`whenNotMatched: "fail"` and the next violates a unique index, the
duplicate key error (11000) wins within one batch. If the second row
starts a new batch, processing stops with the missing match error
(13113) before the second write. Successful writes remain visible.

### Aggregation pipeline stages

| Stage                | Status | Comments                                                  |
| -------------------- | ------ | --------------------------------------------------------- |
| `$addFields`         | ✅     | Validates dotted output paths and nested assignments and rejects conflicting paths before evaluation. |
| `$bucket`            | ✅     | Supports ascending constant boundaries of one BSON type family, mixed BSON numeric types, and a constant default outside the boundary range when it has the same type family. |
| `$bucketAuto`        | ✅     | Supports Renard and IEC preferred-number series, `1-2-5`, and `POWERSOF2` granularity for nonnegative numeric values, including Decimal128. Preferred-number series use double-precision scaling for BSON doubles and integers. `POWERSOF2` rejects infinity and rounds the logarithm in double precision for BSON doubles and Decimal128, and uses exact bit arithmetic for integers. The bucket count accepts positive, whole numeric values in the signed 32-bit range. Equal group keys stay together, so the stage may return fewer buckets than requested. Invalid `$mergeObjects` accumulator inputs return error 8745900. |
| `$changeStream`      | 🟡     | [Collection, database and deployment watches](../aggregation-operations/aggregation-stages.md#change-streams) on SQLite and PostgreSQL support durable resume tokens, event filtering, and supported expanded events. SQLite and native PostgreSQL also support deployment watches with `allChangesForCluster: true` on `admin`. |
| `$collStats`         | ✅     | `storageStats.scale` uses a positive 32-bit factor |
| `$count`             | ✅    | Supported |
| `$currentOp`         | ⚠️     | First stage of a database-level pipeline on `admin`. Lists active operations for the current identity with command names, namespaces, and elapsed time. With the local `clusterMonitor` or `clusterAdmin` role, set `allUsers: true` to include other identities. Open transactions between statements appear as `type: "idleSession"` with `lsid`, transaction parameters, start and expiry times, and open, active and inactive durations in microseconds. Set `idleSessions: false` to omit them. Set `idleConnections: true` to include idle connections and `idleCursors: true` to include open cursors between batches. `connectionId` matches the ID returned by `hello`. |
| `$densify`           | ✅     | Supports numeric and date ranges, including Decimal128 bounds and steps. Explicit unpartitioned ranges can generate values on empty input. |
| `$documents`         | ✅     | First stage of a database-level aggregation or a collectionless `$lookup` or `$unionWith` pipeline. The expression must produce an array of documents. |
| `$facet`             | ✅     | Named branches include collection-backed `$lookup` and `$unionWith` stages. Inside a `$lookup` pipeline, branches inherit the lookup variables and use the supported scoped pipeline stages. |
| `$fill`              | ✅     | Supports last observation carried forward and linear interpolation, including Decimal128. Value expressions fill null or missing fields and can read method-filled fields. Object-valued partition keys distinguish missing fields from null. Value-only output preserves input order and validates sort patterns and partition expressions without evaluating them, following MongoDB 8.1 and later. MongoDB 8.0 can accept malformed options that it leaves unused. |
| `$geoNear`           | 🟡     | [Orders documents by distance](../aggregation-operations/aggregation-stages.md#geo-near) and supports distance bounds, output fields, and eligible `2d` and `2dsphere` indexes. Supports locale-aware query predicates and partial index selection. The query handler computes distances from backend records. Native spatial index execution is pending. |
| `$graphLookup`       | ✅     | Traverses a collection in the same database, with a disk-backed index when needed. Supports whole Decimal128 depth limits and mixed BSON numeric keys. |
| `$group`             | ⚠️    | Supported; accumulators limited to `$sum` and `$count` |
| `$indexStats`        | ⚠️     | [HANA DocStore](#hana-docstore-index-statistics) counts eligible hash probes. [Shared SQL](#shared-sql-index-statistics) counts logical accesses per backend instance. PostgreSQL reports native scans with `track_counts` enabled. After a TTL or visibility change, it reports scans relative to the published count at the edit and sets `accesses.since`. A later database-wide `pg_stat_reset()` starts a new reporting period at `pg_stat_database.stats_reset`. A selective reset can advance that same timestamp. When `last_idx_scan` predates the reset, FerretDB retains the baseline for that index across subsequent reads. Reuse the same [state directory](../configuration/flags.md) to retain observations across restarts. Check `$indexStats` before scanning again. If the timestamp is unavailable or already overwritten, several resets go unobserved, or a restart loses the local history, unrelated indexes may report their full native counts. Native scan reporting can lag behind query completion. SQLite reports process-local document query-plan counts from collection registration, including queries before the first `$indexStats` call. Indexes created in the current process report their creation time as `accesses.since`. Hinted document counts and indexed write selectors contribute to these counters. Multikey side-table lookups are attributed to the first eligible registered index on the leading field. The internal fetch of the matching document does not count as an `_id_` access. An explicit `_id` index selector still contributes to the `_id_` counter. Explain, TTL cleanup, and unhinted whole-collection fast counts leave them unchanged. MySQL reports Performance Schema `COUNT_FETCH` when table I/O instrumentation is enabled and the backend user can read its statistics. After a TTL edit with statistics available, it reports fetches relative to the count at the edit and returns `accesses.since`. |
| `$limit`             | ✅    | Supported |
| `$listLocalSessions` | ⚠️     | First stage of a database-level pipeline. Lists active in-memory sessions for the current identity. See [session listing privileges](#session-listing-privileges) for cross-user access. |
| `$listSearchIndexes` | ⚠️ | Lists local [text definitions with field mappings, language analyzers and custom analyzers](../text-search.md) and [vector](../vector-search.md) definitions. |
| `$listSessions`      | ⚠️     | SQLite, native PostgreSQL, MySQL, HANA DocStore, and the shared SQL backend (verified on DuckDB and Turso). HANA DocStore uses a private row table in the connection's current schema and requires permission to create and maintain it. Run as the first stage on `config.system.sessions`. Sessions become visible after the periodic catalog refresh, survive restart, and expire after the logical session timeout. See [session listing privileges](#session-listing-privileges) for caller and cross-user access. PostgreSQL and MySQL use the configured backend credentials to maintain the private catalog. MySQL stores it in the connection's default SQL database, with a private schema as the fallback. |
| `$lookup`            | ✅     | Equality joins and correlated pipelines with `let`, including inline `$documents` sources and lookups inside `$facet` branches. An expression equality match compares whole BSON values, while a field equality query can match an array element. |
| `$match`             | ✅     | Direct BSON undefined operands in comparisons and membership lists return BadValue. Use the `undefined` type alias to locate stored values. |
| `$merge`             | 🟡     | Writes to a regular collection using `_id` or an eligible unique index. Supports matched and unmatched modes and matched update pipelines. Reads input before writing. Completes the current batch after a document-level error and skips later batches. Supports locale-aware matching with a compatible unique index. |
| `$out`               | 🟡     | Writes pipeline results to a new regular collection. Supports string and database/collection targets. Publishes the collection after all writes succeed, including for an empty result. SQLite, PostgreSQL, MySQL, and shared SQL backends also replace existing regular targets atomically and preserve secondary indexes. Shared SQL replacement is verified on DuckDB and Turso. SQLite and PostgreSQL preserve image settings. SQLite also supports creating and replacing time-series targets. Explicit time-series options must match the existing target. Regular replacement on remaining backends is pending. |
| `$planCacheStats`    | ❌     | Not implemented |
| `$project`           | ✅     | Checks expression syntax, field paths, collisions and selection rules before evaluation. Input paths allow 199 components after the root, including in unused branches. Field-dependent expressions run only on input documents. Combines nested and dotted projection syntax, including partial `_id` projections and computed fields through arrays. |
| `$rankFusion`         | ✅     | Combines named ranked pipelines on one collection, using sorted, text search, vector search, or geospatial selections. Supports weights and score metadata. |
| `$redact`            | ✅     | `$$KEEP`, `$$PRUNE`, and `$$DESCEND`; nested objects and arrays; `$$ROOT` refers to the original document |
| `$replaceRoot`       | ✅     | Supported |
| `$replaceWith`       | ✅     | Supported |
| `$sample`            | ✅     | Samples without replacement using a reservoir. Size follows MongoDB 8.0 numeric conversion rules. |
| `$search`            | ⚠️     | [Local text with synonyms or fuzzy matching, phrase, equals and compound queries with boost, constant and function scores](../text-search.md) |
| `$searchMeta`        | ⚠️     | [Local text, phrase, equals and compound match counts](../text-search.md) |
| `$score`              | ✅     | Sets score metadata from a numeric expression, with optional sigmoid or min-max normalization, weighting, and score details. |
| `$scoreFusion`        | ✅     | Combines named scored pipelines from one collection with normalization, weights or a custom expression, and optional score details. |
| `$set`               | ✅     | Alias of `$addFields` with the same output path validation. |
| `$setWindowFields`   | ✅     | Supported |
| `$skip`              | ✅    | Supported |
| `$sort`              | ✅    | Dotted sort paths traverse arrays. Compound fields sharing an array use the same element. Parallel arrays and ambiguous numeric paths raise errors. Supports descending `score`, `vectorSearchScore`, and `textScore` metadata keys. Empty arrays and BSON undefined compare equally as sort keys. |
| `$sortByCount`       | ✅     | Supported |
| `$unionWith`         | ✅     | Supported |
| `$unset`             | ✅    | Uses exclusion projection rules for dotted paths, invalid names, and path collisions. |
| `$unwind`            | ✅    | Preserves sibling fields and supports dotted paths, `includeArrayIndex`, and `preserveNullAndEmptyArrays`. |

### Aggregation pipeline operators

FerretDB folds document-independent expressions such as `$round`, `$sin`,
`$type`, `$size`, `$convert`, `$arrayElemAt`, `$trim`, `$year`, `$dateDiff`,
`$dateFromString`, and the bitwise operators in supported projection and
pipeline expression slots. A constant evaluation error in a find projection can occur
before any document matches. `$replaceOne` and `$replaceAll` validate their
options before folding `input`, `find`, and `replacement` in that order. They
check the resulting operand types when a document reaches the expression.

**JavaScript values**

JavaScript in `$function`, `$accumulator` and `$where` receives BSON
dates as native JavaScript `Date` objects, including inside arrays and
documents. For example, this projection returns a BSON date one second
after `createdAt`.

```js
db.events.aggregate([
  { $project: { later: { $function: {
    body: "function(d) { return new Date(d.getTime() + 1000) }",
    args: ["$createdAt"],
    lang: "js"
  } } } }
])
```

In `find`, `$where` accepts a string or BSON JavaScript. For example,
`db.events.find({ $where: "return this.duration > 60" })` evaluates
the predicate with each candidate document as `this`. Syntax errors
surface even on an empty collection. A thrown exception requires a
candidate document.

In a local `$group`, FerretDB checks the `$accumulator` specification
before reading input and compiles each callback when first used.
An empty input produces no groups, so even a malformed `init` body
does not run or cause a syntax error. JavaScript syntax errors and
uncaught exceptions use code 139. BSON constructor errors keep their
own codes, such as 10448 for `ObjectId("bad")`.

The `$function` specification requires a constant string or BSON code
in `body`, an `args` expression and `lang: "js"`. For example, with
`values: [3, 4]`, this projection returns 7.

```js
db.items.aggregate([
  { $project: { total: { $function: {
    body: "function(a, b) { return a + b }",
    args: "$values",
    lang: "js"
  } } } }
])
```

FerretDB validates the specification and argument expression syntax even
when no documents match. When a document reaches the expression,
JavaScript compilation precedes argument evaluation. A missing, null or
non-array result for `args` raises error 31266. JavaScript syntax errors
and thrown exceptions raise error 139. These runtime errors do not occur
on empty input.

Ordinary JavaScript numbers return as BSON doubles, including whole
numbers. An invalid JavaScript date returns the Unix epoch. Top-level
`undefined` becomes null, while nested `undefined` retains its BSON type.
The JavaScript runtime provides the following BSON wrappers for
`$function`, `$where` and `$accumulator`. Returning a wrapper preserves
its BSON type, including in an array or nested document.

| Wrapper | Supported operations |
| --- | --- |
| `ObjectId` | Read `.str`, call `.equals(otherId)` or obtain a date with `.getTimestamp()`. |
| `BinData` | Construct from subtype and base64 text. Read `.type`, `.len`, `.hex()` and `.base64()`. |
| `Timestamp` | Read and update `.t` and `.i` or call `.getTime()` and `.getInc()`. |
| `NumberLong` | Use `.exactValueString` and `.compare(otherLong)` for signed 64-bit values. |
| `NumberDecimal` | Construct from decimal text and preserve the Decimal128 value on return. |
| `NumberInt` | Construct a BSON 32-bit integer explicitly. Ordinary int32 inputs arrive as JavaScript numbers. |

For example, `NumberLong("9007199254740993")` preserves an integer
that JavaScript number arithmetic rounds. Use strings for exact numeric
construction. Converting a long with `.toNumber()` can lose precision.
Code that previously compared an ObjectId or binary argument directly
to a hexadecimal string should use `.str` or `.hex()` respectively.

`NumberDecimal(NumberLong("9007199254740993"))` keeps every digit.
Passing a JavaScript number uses 15 significant digits for finite nonzero
values. Signed zero, NaN and infinities retain their special values.
Null, booleans and plain objects raise error 2.

Use `.tojson()` for shell text and `.toJSON()` for the value used by
`JSON.stringify()`. For example, `JSON.stringify(Timestamp(42, 7))`
returns `{"$timestamp":{"t":42,"i":7}}`. A `NumberInt` serializes as
a plain number.

**Parsing dates**

Without a format, `$dateFromString` uses the same parser as `$toDate` and
`$convert` to date. It recognizes ISO timestamps, compact dates such as
`20210102`, English dates such as `Jan 2, 2021`, ISO week dates such as
`2021-W01-2` and mail dates such as `Fri, 01 Jan 2021 00:00:00 GMT`.
Numeric dates depend on the separator. `01/02/2021` means January 2,
while `01-02-2021` means February 1. Use an explicit format when the
source uses a different convention.

Automatic parsing accepts compact timestamps such as `20210102T123456Z`,
lowercase `t` and `z`, and year-month dates such as `2024-02` (February 1).
Automatic parsing treats the three digits in `YYYY-DDD` as a January
day. For example, `2024-015T12:23Z` means January 15 at 12:23 UTC.
Only `001` through `031` are valid. Even in a leap year, `2024-060`
raises conversion error 241. This behavior applies to `$toDate`,
`$convert` to date and `$dateFromString` without a format.
Explicit `%Y-%j` parsing follows separate rules.

ISO week dates accept optional separators and default to Monday when the
weekday is omitted. For example, `2021W012T15:04:05.321+0530` means
January 5, 2021 at 09:34:05.321 UTC. Offsets such as `+05`, `+530` and
`+5:30` are supported. Use a period for fractional seconds. Invalid
weeks and offset minutes cause conversion error 241 unless handled by
`onError` in `$dateFromString` or `$convert`.

Use an uppercase `W` and two week digits from `01` through `53`.
When a validator rejects a malformed week such as `2024-W54-1`,
the nested conversion error reports unexpected characters at positions
4, 6 and 7. The parser reads the final `-1` as another time zone
and reports that conflict at position 8 after any clock errors.
These positions are zero-based.

Automatic colon-separated clocks accept one or two digits per field.
For example, `2024-01-02T1:2:3` means 01:02:03 UTC. Use two digits
per field and a period for fractional seconds. MongoDB 8 and 9 reject
`T1:2:3.4` while `T01:02:03.4` supplies 400 milliseconds.

Letters can be time zone abbreviations. For example, `2024-01-02T1:2:3x`
uses UTC−11 and resolves to 12:02:03 UTC. In `2024-01-02T12:34:xx`,
the parser reports an unexpected colon at byte 16 and an unknown zone
at byte 17. Use `onError` with `$dateFromString` or `$convert` to return
a fallback. Explicit `format` directives have separate field-width rules.

Automatic compact clocks have some surprising results in MongoDB 8 and 9.
For predictable minute precision, use `T12:34` or `T123400`. The table
shows how the shared parser interprets these inputs in UTC.

| Input | Result |
| --- | --- |
| `20240101123456` | January 1, 2024 at 12:34:56 |
| `20240101123456+0530` | January 1, 2024 at 07:04:56 |
| `202401011234Z` | January 1, 2024 at 12:33:50 |
| `202406152500` | June 15, 2500 at midnight |
| `202406151234562025` | June 15, 2025 at 12:34:56 |
| `20240101T12Z` | January 1, 2024 at 12:00:00 |
| `20240101T1234Z` | January 1, 2024 at 12:33:50 |
| `20240101T0000Z` | December 31, 2023 at 23:59:50 |
| `20240101T1234+02:00` | January 1, 2024 at 10:33:50 |
| `20240101T12345Z` | January 1, 2024 at 12:34:05 |
| `2024-01-01T12345` | Conversion error at the final digit |
| `2024-001T25000` | January 1, 5000 at 02:00:00 |
| `2024-01-01T236000` | January 1, 6000 at 23:00:00 |
| `2024031T010000` | January 31, 2024 at 01:00:00 |

A five-digit clock such as `T12345` can supply a single seconds digit
after `YYYYMMDD`. After a hyphenated calendar date, week date or ordinal
date, the parser reads `1234` and flags the extra `5`. If only the hour
fits, four remaining digits can replace the year. Invalid ordinal dates
retain clock diagnostics in validation errors. For example,
`2024-366T240000` reports the invalid time before the invalid date.

After an eight-digit date, `$toDate`, `$convert` and `$dateFromString`
recognize a four- or six-digit clock without a separator. A four-digit
token such as `2500` that cannot form a clock can replace the year.
A four-digit token after a six-digit clock can also replace the year,
even after a period. For example, `20240615123456.1234` uses year 1234.
Use `$dateFromString` with an explicit format such as `%Y%m%d%H%M%S`
when the input must follow a fixed layout.

Automatic conversion can interpret a shorter token as a clock when
the digits do not form a calendar date. For example, `202401` lacks a
date and `2024367` leaves an unexpected digit at byte 6 after the clock
`20:24:36`. A second calendar token also causes a conversion failure.
For `2024010120250101`, the parser reports a duplicate date at byte 8.
Offsets start at zero. In a collection validator, look for conversion
error 241 inside the details of write error 121.

Four-digit clocks resolve ten seconds before the indicated minute.
For fractional seconds use a colon-separated clock such as
`T12:34:56.123Z`. The compact form `T123456.123Z` raises error 241.
Seven-digit dates treat the last three digits as a day in January, so
`2024032` fails. Use an explicit `%Y-%j` format for zero-based day-of-year
input.

In an explicit `$dateFromString` format, `%H` accepts one or two digits.
Both `%M` and `%S` require exactly two. With `%Y-%m-%dT%H:%M:%S.%L`,
`2024-01-02T1:02:03.4` represents 01:02:03.400 UTC by default. A one-digit
minute or second triggers `onError` if supplied.

A nondigit prefix on a numeric calendar or clock field causes a conversion
error. The parser scans ahead for digits to report subsequent errors in
order. ISO week fields (`%G`, `%V`, `%u`) skip such prefixes, so
`x2024-x01-x2` with `%G-%V-%u` resolves to January 2, 2024. The ordinal
day `%j` must follow a parsed year `%Y`.

For a clock in `%H:%M:%S` format, the hour must be 00 through 23 and
minutes and seconds must be 00 through 59. For example, the following
expression returns `"invalid timestamp"` because the seconds field is 60.

```javascript
{ $dateFromString: {
    dateString: "2024-02-29T23:59:60Z",
    format: "%Y-%m-%dT%H:%M:%SZ",
    onError: "invalid timestamp"
} }
```

Without a fallback, the parser reports mismatched literal separators,
missing input or trailing data before invalid clock and calendar values.
For example, parsing `2024/02/30T24:00:00Z` with the format above reports
both slashes, the invalid hour and then the invalid day. The parser limits
the accumulated diagnostics to about 64 KiB.

For an impossible calendar day such as `2023-02-29`, automatic parsing
reports position 11 and explicit `format: "%Y-%m-%d"` reports position 10.
With an explicit calendar format, any trailing data is reported at the
first unconsumed character. For example, `2024-02-30T12:00:00Z` with that
format reports both the trailing `T` and the invalid day. In a collection
validator, an unhandled conversion failure inside `$expr` rejects the write
with code 121. The nested `details.details` document contains code 241,
the name `ConversionFailure` and the parser message.

Automatic parsing recognizes 144 case-insensitive time zone abbreviations
at the end of a date or time, including parenthesized forms such as
`(PST)`. These abbreviations have fixed offsets. For example,
`2021-07-01 12:00:00 PST` means 20:00 UTC even in July, while `PDT` means
19:00 UTC. Ambiguous names follow MongoDB 8.0.29. In particular, `IST`
means UTC+02:00. Use a numeric offset to avoid ambiguity.

For seasonal adjustments, leave the abbreviation out of the input and
set `timezone` to a region such as `America/Los_Angeles`. Combining an
embedded abbreviation with a region or nonzero offset causes conversion
error 241 or returns the configured `onError` value. An explicit `UTC`
or `+00:00` allows the embedded abbreviation.

In an ISO week format, omitted week and weekday default to week 1 and
Monday. For example,
`{ $dateFromString: { dateString: "2020-53-5", format: "%G-%V-%u" } }`
returns midnight UTC on January 1, 2021.

- Use `%Y-%m-%d` for calendar dates, `%d %b %Y` for 1 Jan 2021 or
  `%d %B %Y` for 1 January 2021. Parsing `%j` counts days from zero.
- Use `%H:%M:%S.%L` for time with fractional seconds, `%z` for an
  offset such as `+05:30` and `%Z` for signed minutes such as `+330`.
  Supply a named time zone only for input without an embedded zone.
- When daylight saving time skips a local time, parsing advances it by
  the clock change. When a local time occurs twice, parsing chooses the
  later instant. In `America/New_York`, `2021-11-07 01:30` becomes
  `2021-11-07T06:30:00Z`.
- `onNull` handles missing or null input. `onError` handles conversion
  failures such as February 29 in a non-leap year. Invalid format codes
  and unknown time zone options raise errors even with a fallback.

**Formatting dates**

`$dateToString` accepts BSON Dates, Timestamps and ObjectIds. For example,
`{ $dateToString: { date: "$_id", timezone: "+05:30", format: "%b %B %z %Z" } }`
returns `Jan January +0530 330` for an ObjectId created on January 1 at
midnight UTC. Use `%%` for a literal percent sign. An unknown format code
or trailing unpaired percent sign raises an error.

The default format ends in `Z` for UTC and zero numeric offsets. Other
named zones and nonzero offsets omit the suffix. A missing or null date
selects `onNull` (default null). With a valid date, a null format or
time zone returns null even when `onNull` is set.

**Extracting a date component**

`$year`, `$month`, `$dayOfMonth`, `$dayOfWeek`, `$dayOfYear`, `$hour`,
`$minute`, `$second`, `$millisecond`, `$week`, `$isoDayOfWeek`, `$isoWeek`
and `$isoWeekYear` accept a BSON Date, Timestamp or ObjectId expression.
Pass the expression directly or in a one-element array. To select a time
zone, use named arguments such as
`{ $year: { date: "$_id", timezone: "America/New_York" } }`.
For an ObjectId created at midnight UTC on January 1, 2021, this returns
2020. Omitting the zone uses UTC. A missing or null date returns null.
FerretDB checks constant time zones before scanning documents even when
the date comes from a field.

The regex operators `$regexMatch`, `$regexFind` and `$regexFindAll` require
an object. They check syntax in BSON field order, then optimize `input`,
`regex` and `options` in that order. A constant pattern with constant or
omitted options compiles before any document matches. Dynamic options
defer compilation until execution.

At execution, all three operators evaluate dynamic expressions in
`input`, `regex`, `options` order, even when the fields appear in another
order. They then check types in the same order before compiling the
pattern. For example, with `{ x: 0 }`, this projection reports division
by zero (code 2). The options expression fails before the operator
checks the numeric input and pattern. With no matching documents,
the dynamic expression never runs.

```javascript
{ $project: {
  result: { $regexFind: {
    options: { $divide: [1, "$x"] }, regex: "$x", input: "$x"
  } }
} }
```

After checking required options, `$let` parses all initializer expressions
before validating variable names and then parsing the body. This order
also applies when `in` appears before `vars` and no documents match.
An empty `$let.vars` allows its body to fold into the surrounding expression.
Nonempty `$let` expressions optimize binding initializers before the body, and
initializers read the enclosing variable scope. In projections, `$percentile.p`
must fold to a nonempty array of numbers between 0 and 1 before documents are
read, including when a surrounding operator defers evaluation or drops the branch.
Projection expressions evaluate `$median` and `$percentile` inputs per document.
Window accumulators optimize constant inputs before reading documents.
In projections, `$group` and `$setWindowFields`, both operators require
`input` and `method: "approximate"`. Only `$percentile` accepts and requires
`p`. A null input is valid, while a null method counts as missing.
For example, `{ $percentile: { input: "$latency", method: "approximate", p: [0.5, 0.95] } }`
requests the median and 95th percentile. Unknown fields (40415) and
incorrect method types (14) are checked in BSON order before missing
fields (40414). Duplicate fields return 40413.

Use each selection option once. If a BSON client sends repeated fields,
`$firstN`, `$lastN`, `$minN` and `$maxN` parse each operand in order and use
the last `input` and `n`. An earlier invalid expression can still fail parsing.

For these four array expressions, a Decimal128 count can reach the
signed 64-bit maximum. For example, the following projection returns
all three values without allocating space for the requested count.

```javascript
db.items.aggregate([
  { $project: { first: { $firstN: {
    input: [1, 2, 3], n: NumberDecimal("9223372036854775807")
  } } } }
])
```

FerretDB follows MongoDB 8.0.40 by comparing the rounded integer
and original decimal as doubles. A tiny fraction can disappear in
that comparison. Decimal128 positive overflow, infinity and NaN
produce 5787903. A double outside the signed 64-bit range produces
31109. Nonpositive counts produce 5787908. A field reference that
resolves to a missing value or null produces 5787902, with `MISSING`
or `null` in the message. Group initializers have separate rules.

For `$top`, `$bottom`, `$topN` and `$bottomN` accumulators, the last `output`
and applicable `n` win. MongoDB 8 uses the last `sortBy` in `$group` and
the first in `$setWindowFields`. FerretDB follows that distinction.
A client that constructs a JavaScript object can discard repeated keys
before sending the command.

For `$sum`, `$avg`, `$stdDevPop`, `$stdDevSamp`, `$median` and `$percentile` in
`$setWindowFields`, each output evaluates its input once per contributing
row in each partition. Frames that start at `"unbounded"` keep a running
total, deviation or percentile digest. For example, the following query draws a sample
only for an active reading. An inactive reading leaves the previous
total unchanged. A new sensor starts a fresh total.

```javascript
db.readings.aggregate([
  { $setWindowFields: {
    partitionBy: "$sensor",
    sortBy: { _id: 1 },
    output: {
      running: {
        $sum: { $cond: ["$active", { $rand: {} }, null] },
        window: { documents: ["unbounded", "current"] }
      }
    }
  } }
])
```

With no explicit frame, every row sees the same partition result.
A frame ending one row before the current row starts empty and never
evaluates the last input. An empty numeric frame returns zero for
`$sum` and null for the other three operators.

In `$setWindowFields`, the selection operators `$firstN`, `$lastN`,
`$minN`, `$maxN`, `$top`, `$bottom`, `$topN` and `$bottomN` reuse each
row's evaluated input or output across overlapping frames. The same
applies to `$push`, `$addToSet`, `$concatArrays` and `$setUnion`.
Each output field and partition has its own values. For example,
the second sample in one full two-row frame becomes the first sample
in the next frame.

```javascript
db.readings.aggregate([
  { $setWindowFields: {
    partitionBy: "$sensor",
    sortBy: { _id: 1 },
    output: {
      samples: {
        $push: { $rand: {} },
        window: { documents: [-1, "current"] }
      }
    }
  } }
])
```

FerretDB evaluates a row when it first enters a frame. For example,
with `documents: [1, 2]`, the first row never contributes an input.
The window still returns a result for that row. At the end of the
partition an empty frame produces an empty array for `$push`.

For document frames, `$derivative` validates the first and last sort
values in the frame and `$integral` validates each contributing sort
value. Both return null for an empty frame.

Following MongoDB 8.0.40, both covariance operators evaluate each pair when its row first enters
a frame and reuse it until the row leaves. Empty frames return null.

Moving averages, covariance, derivatives and integrals accept input expressions that use command
`let` variables or variables from a correlated `$lookup`. For example, this
pipeline scales each reading before calculating the statistics.

```js
db.readings.aggregate([
  { $setWindowFields: {
    sortBy: { time: 1 },
    output: {
      smoothed: { $expMovingAvg: {
        input: { $multiply: ["$reading", "$$factor"] }, N: 3
      } },
      covariance: { $covariancePop: [
        { $multiply: ["$reading", "$$factor"] }, "$reference"
      ] }
    }
  } }
], { let: { factor: 4 } })
```

For `$expMovingAvg`, specify a literal positive integer `N` or a literal
`alpha` strictly between 0 and 1. The operator requires `sortBy` and uses
an implicit window. Invalid weights raise error 9. Constant input errors
can occur even when the pipeline receives no documents.

For `$derivative` and `$integral`, sort by one field. Use a numeric sort
key without a unit or a date sort key with a literal time unit from
`millisecond` through `week`. The derivative requires explicit bounds.
This example calculates the change in delivery time, in milliseconds,
per second of measurement time. It also integrates a numeric reading
over the same interval.

```js
db.readings.aggregate([
  { $setWindowFields: {
    sortBy: { measuredAt: 1 },
    output: {
      deliveryRate: {
        $derivative: { input: "$deliveredAt", unit: "second" },
        window: { documents: [-1, "current"] }
      },
      area: {
        $integral: { input: "$reading", unit: "second" },
        window: { documents: [-1, "current"] }
      }
    }
  } }
])
```

Both timestamps in this example are BSON dates. A missing or null
derivative endpoint raises error 5624903. The integral accepts only
numeric readings.

| Operator                  | Status | Comments                                                  |
| ------------------------- | ------ | --------------------------------------------------------- |
| `$abs`                    | ✅     | Returns the absolute value. The minimum int32 input widens to int64. The minimum int64 input raises an overflow error. Supports Decimal128 and preserves its scale. |
| `$accumulator` | ⚠️ | Supports string JavaScript function bodies in `$group`, `$bucket`, and `$bucketAuto`. `$bucketAuto` requires constant `initArgs`. Each group runs locally in the embedded JavaScript engine. The executor uses one state per complete group. It requires a `merge` field but never compiles or calls that callback locally. |
| `$acos`                   | ✅     | Computes arccosine for inputs from -1 through 1. Decimal128 inputs return Decimal128. See [Decimal128 rounding](../aggregation-operations/aggregation-pipeline-and-commands.md#decimal128-inverse-trigonometric-functions). |
| `$acosh`                  | ✅     | Computes the inverse hyperbolic cosine for inputs of at least 1. See [Decimal128 rounding](../aggregation-operations/aggregation-pipeline-and-commands.md#decimal128-inverse-hyperbolic-rounding). |
| `$add` (arithmetic)       | ✅     | Folds leading constants. Adds numeric operands in order, promoting the running total to double when it encounters a double or overflows int64. A Decimal128 operand promotes the running total to Decimal128. |
| `$add` (date)             | ✅     | Adds numeric millisecond offsets to one date. Fractional offsets round in evaluation order. Decimal128 offsets round ties to even. Duplicate dates or a date overflow raise an error. |
| `$addToSet` | ✅ | Collects unique values in `$group` and `$setWindowFields`. Output order is unspecified. |
| `$allElementsTrue`        | ✅     | Requires an array (error 17040). An undefined element counts as false. Nested arrays count as true. |
| `$and`                    | ✅     | Constant false operands can determine the result after child expressions are optimized. Decimal128 zero is falsy. |
| `$anyElementTrue`         | ✅     | Requires an array (error 17041). An undefined element counts as false. Nested arrays count as true. |
| `$arrayElemAt`            | ✅     | Supported |
| `$arrayToObject`          | ✅     | [Key-value pairs](../aggregation-operations/aggregation-pipeline-and-commands.md#converting-pairs-to-a-document) must use a consistent format. Duplicate keys keep the last value. Mixed representations produce 40391 or 40396 depending on the first pair. A pair object with the wrong field count produces 40392. Two fields with incorrect names produce 40393 and include the offending object. |
| `$asin`                   | ✅     | Computes arcsine for inputs from -1 through 1. Decimal128 inputs return Decimal128. See [Decimal128 rounding](../aggregation-operations/aggregation-pipeline-and-commands.md#decimal128-inverse-trigonometric-functions). |
| `$asinh`                  | ✅     | Decimal128 inputs return Decimal128. See [tiny Decimal128 inputs](../aggregation-operations/aggregation-pipeline-and-commands.md#tiny-decimal128-inputs-to-asinh) for subnormal rounding and signed zero. |
| `$atan`                   | ✅     | Decimal128 inputs return Decimal128. See [Decimal128 rounding](../aggregation-operations/aggregation-pipeline-and-commands.md#decimal128-inverse-trigonometric-functions). |
| `$atan2`                  | ✅     | Computes the quadrant-aware arctangent of two numeric operands, supplied as y then x. Returns Decimal128 when either operand is Decimal128. See [Decimal128 rounding](../aggregation-operations/aggregation-pipeline-and-commands.md#decimal128-inverse-trigonometric-functions). |
| `$atanh`                  | ✅     | Computes the inverse hyperbolic tangent for inputs from -1 through 1. The endpoints return signed infinities. Decimal128 inputs return Decimal128. See [hyperbolic rounding](../aggregation-operations/aggregation-pipeline-and-commands.md#decimal128-hyperbolic-rounding). |
| `$avg`                    | ✅     | Averages numeric values with compensated summation and returns null when none are numeric. Returns Decimal128 when any numeric operand is Decimal128. |
| `$binarySize`             | ✅     | Returns null for null, missing, or BSON undefined inputs. Other inputs must be strings or binary data (error 51276). |
| `$bottom` | ✅ | Returns the last array element in sort order. Defaults to ascending whole-value comparison. |
| `$bottomN` | ✅ | Returns the last N array elements in sort order. Supports integral Decimal128 counts. |
| `$bitAnd`                  | ✅     | Combines constant BSON int and long operands. Evaluates field references in order before the constant group. |
| `$bitNot`                  | ✅     | BSON int and long operands |
| `$bitOr`                   | ✅     | Combines constant BSON int and long operands. Evaluates field references in order before the constant group. |
| `$bitXor`                  | ✅     | Combines constant BSON int and long operands. Evaluates field references in order before the constant group. |
| `$bsonSize`               | ✅     | Returns null for null, missing, or BSON undefined inputs. Other inputs must be documents. An array or scalar produces error 31393, including in the exception nested in validation error 121. |
| `$ceil`                   | ✅     | Rounds up. Integer inputs retain their original value and BSON type. Supports Decimal128 and rounds to an integral value toward positive infinity. |
| `$cmp`                    | ✅     | Compares whole BSON values in type order. Arrays compare element by element. |
| `$concat`                 | ✅     | Folds adjacent constants. Evaluates left to right. Stops at null, missing, or BSON undefined and returns null. Other non-string operands raise error 16702. |
| `$concatArrays`           | ✅     | Folds adjacent constant arrays in order. Null or missing operands return null. Other non-array operands raise error 28664. |
| `$cond`                   | ✅     | Accepts a three-element array or an object with exactly `if`, `then`, and `else`. FerretDB checks syntax in input order and folds constants in condition, true branch, then false branch order. Constant errors in either branch can fail a query with no matching documents. Per-document evaluation runs only the selected branch. |
| `$convert`                | ✅     | Supports Decimal128 targets and conversions from Decimal128 to numeric types, boolean, string, and date. Constant conversions fold before reading documents. Options are parsed in source order. As in MongoDB 8.3, constant folding visits `input`, `to`, `base`, `format`, `onError`, `onNull`, then `byteOrder`. Per-document evaluation visits `to`, `input`, `base`, `format`, then `byteOrder` and evaluates only the selected fallback. A selected fallback that resolves to a missing field or `$$REMOVE` omits the projected field and removes an existing field in `$set`. Explicit nulls remain present. Missing array elements become null. Invalid numeric, date, and ObjectId strings and integer overflow report error 241 unless handled by `onError`. Document-dependent conversions in `$project` evaluate on actual input. Converts arrays to and from binary vector subtype 9 with packed bits, INT8, or FLOAT32. FLOAT32 conversions honor `byteOrder`. Expanded vectors use MongoDB 8.3's default expression memory budget. The BSON size limit applies to returned aggregate documents. Array and object targets accept JSON strings with the matching root type. Duplicate fields keep their last value. String targets accept arrays and documents as compact JSON-style strings, and regular expressions and timestamps in display form. Target type codes accept exact Decimal128 integers. Unsupported conversions to valid BSON targets use `onError` when supplied. Supports `base` values 2, 8, 10, and 16 for string and numeric conversions. Supports binary subtype targets and the `uuid`, `hex`, `utf8`, `base64`, and `base64url` formats. Binary-to-binary conversion keeps the bytes and can change the subtype, as verified on MongoDB 8.0.29. MongoDB 8.3.18 rejects subtype changes. Binary subtypes accept exact 32-bit numeric integers, including Decimal128, and reject output subtypes 2, 6, and 7. Base64URL input accepts optional padding, and both Base64 input formats reject line breaks. Binary-to-string conversion also accepts `auto` and emits uppercase hexadecimal for `hex`. For a null or missing input, `onNull` also applies when the target is null. A non-null input and target require valid format and byte order options, including for non-binary conversions. Numeric binary conversion supports int, long, and double, with `byteOrder: "little"` by default or `"big"`. Binary inputs accept 1, 2, or 4 bytes for int, 1, 2, 4, or 8 for long, and 4 or 8 for double. |
| `$cos`                    | ✅     | Computes cosine in radians. Infinite arguments raise a domain error. Decimal128 inputs return Decimal128. See [Decimal128 angles](../aggregation-operations/aggregation-pipeline-and-commands.md#decimal128-angles). |
| `$cosh`                   | ✅     | Supports Decimal128 inputs and returns Decimal128 for them. See [hyperbolic rounding](../aggregation-operations/aggregation-pipeline-and-commands.md#decimal128-hyperbolic-rounding). |
| `$count`                  | ✅    | Supported |
| `$covariancePop` | ⚠️ | Computes population covariance in `$setWindowFields` document and range frames, including Decimal128 pairs. Running means and products use BSON arithmetic as pairs enter and leave the frame. Intermediate rounding can affect results for large, closely spaced numbers. |
| `$covarianceSamp` | ⚠️ | Computes sample covariance in `$setWindowFields` document and range frames, including Decimal128 pairs. Running means and products use BSON arithmetic as pairs enter and leave the frame. Intermediate rounding can affect results for large, closely spaced numbers. |
| `$createObjectId`         | ✅     | Accepts an empty object and generates a new BSON ObjectId each time it runs. |
| `$dateAdd`                | ✅     | Accepts a date, timestamp or ObjectId and an integral amount, including Decimal128. Calendar units use the requested time zone. Month, quarter and year arithmetic clamps to the last valid day. For a repeated local time, FerretDB uses the starting UTC offset when possible. A skipped time advances by the gap. Hours and smaller units measure elapsed time. |
| `$dateDiff`               | ✅     | Counts signed unit boundaries between dates, timestamps or ObjectIds. Weekly differences default to Sunday. Set `startOfWeek` to a weekday name or three-letter abbreviation, such as `"Mon"`. Calendar days follow local dates. Sub-day units account for UTC offset changes. Millisecond differences outside the signed 64-bit range return error 5166308. |
| `$dateFromParts`          | ✅     | Supply either `year` with calendar fields or `isoWeekYear` with ISO week fields. Both year forms accept 1 through 9999. Other parts can roll into adjacent units. Month, day, ISO week, ISO weekday, hour and minute must fit a signed 16-bit integer. Integral Decimal128 values are accepted. |
| `$dateFromString`         | ⚠️     | Explicit formats and common automatic formats |
| `$dateSubtract`           | ✅     | Uses the same calendar and elapsed-time rules as `$dateAdd`. Subtracting one month from March 31 returns February 28 or 29. Rejects an amount of −2⁶³ because its negation exceeds the signed 64-bit range. Both operators support the full signed BSON range for millisecond arithmetic. For larger units, MongoDB 8.0 rejects results below the first whole second and fractional results within that second. |
| `$dateToParts`            | ✅     | Extracts local calendar and clock fields from dates, timestamps and ObjectIds. Set `iso8601: true` to return `isoWeekYear`, `isoWeek` and `isoDayOfWeek` in place of calendar fields. The default time zone is UTC. |
| `$dateToString`           | ✅     | Supported |
| `$dateTrunc`              | ✅     | Accepts dates, timestamps and ObjectIds. Bins start at local midnight on January 1, 2000. Weekly bins use the first requested weekday on or after that date (Sunday by default). Sub-day bins measure elapsed time, so repeated hours remain distinct. Calendar bins follow local dates. `binSize` accepts positive whole numbers, including integral Decimal128 values. |
| `$dayOfMonth`             | ✅     | Supported |
| `$dayOfWeek`              | ✅     | Supported |
| `$dayOfYear`              | ✅     | Supported |
| `$degreesToRadians`       | ✅     | Supports Decimal128 inputs and returns Decimal128 for them. |
| `$denseRank`              | ✅     | In `$setWindowFields`. Requires one sort field and an empty argument object. Equal rank keys tie without gaps. Dotted rank inputs use aggregation field path traversal. |
| `$derivative`             | ✅️     | In `$setWindowFields`. Decimal128 sort keys and input values produce Decimal128 slopes. |
| `$deserializeEJSON`      | ✅     | Converts Extended JSON values and supported type wrappers to BSON, including `{"$undefined": true}`. Accepts an optional `onError` fallback. A dynamic fallback runs only on conversion failure. A constant error in the fallback can surface before scanning. |
| `$divide`                 | ✅     | Returns Decimal128 when either operand is Decimal128. A zero divisor raises an error. |
| `$documentNumber`         | ✅     | In `$setWindowFields`. Requires one sort field and an empty argument object. Counts rows from one, including tied rows. |
| `$eq`                     | ✅     | Added in FerretDB v1 |
| `$exp`                    | ✅     | Preserves Decimal128 results for decimal inputs. |
| `$expMovingAvg`           | ✅️     | Uses decimal arithmetic in `$setWindowFields`, accepts Decimal128 weights, and returns Decimal128 from the first contributing decimal input in each partition. |
| `$filter`                 | ✅     | Supports zero-based `$$IDX` and named `arrayIndexAs` bindings. The index name must differ from the element name, which defaults to `this`. Missing, null, and BSON undefined inputs return null. A null or undefined limit allows all matches. Other limits must be a positive signed 32-bit integer, including an integral Decimal128 value. Empty arrays skip runtime limit evaluation. After checking options and required operands, validates input syntax, aliases, condition and limit in that order, regardless of field order. |
| `$first` (accumulator)    | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1467) |
| `$first` (array operator) | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1454) |
| `$firstN`                 | ✅     | Returns the first elements in input order, including nulls. Accepts positive integer counts, including Decimal128. Evaluates operands when a document reaches the expression. |
| `$floor`                  | ✅     | Rounds down. Integer inputs retain their original value and BSON type. Supports Decimal128 and rounds to an integral value toward negative infinity. |
| `$function`               | ⚠️     | Supports JavaScript functions, bare expressions and statements with explicit returns. See JavaScript values above for BSON wrapper limitations. |
| `$getField`               | ✅     | Supports computed field names and preserves missing results in projections and `$type`. Validates syntax before reading documents and evaluates operands for each input document. |
| `$gt`                     | ✅     | Supported |
| `$gte`                    | ✅     | Supported |
| `$hash`                   | ✅     | Hashes a UTF-8 string or BSON binary payload with `md5`, `sha256`, or `xxh64`. Returns binary subtype 0. Null or missing input returns null. Checks input before evaluating the algorithm at runtime. Type errors include the offending value and distinguish missing from null. FerretDB redacts sensitive binary subtype 8 in diagnostics. |
| `$hexHash`                | ✅     | Returns the same digest as uppercase hexadecimal. Uses the same operand checks and diagnostics as `$hash`. |
| `$hour`                   | ✅     | Supported |
| `$ifNull`                 | ✅     | Accepts two or more operands. Returns the first input that is present and neither null nor undefined, or the final fallback if none qualifies. The optimizer skips constant null and undefined inputs and discards operands after a fixed fallback. Syntax and constant evaluation errors in discarded operands still surface before reading documents. |
| `$in`                     | ✅     | Supported |
| `$indexOfArray`           | ✅     | Returns the first matching position within the requested bounds, or -1. Accepts integral Decimal128 bounds. Constant arrays in find and aggregation projections are indexed once for document-dependent searches. |
| `$indexOfBytes`           | ✅     | Returns the first byte offset. The full match must fit in the requested byte range. Bounds must be nonnegative integral 32-bit values, including exact Decimal128 equivalents. |
| `$indexOfCP`              | ✅     | Returns the first code-point offset. The exclusive end bound limits where a match may start. Bounds must be nonnegative integral 32-bit values, including exact Decimal128 equivalents. Returns error 40095 for a continuation byte at an input code-point boundary. |
| `$integral`               | ✅️     | In `$setWindowFields`. Accepts Decimal128 sort keys and input values, returning Decimal128 while the frame contains a decimal trapezoid. With mixed inputs, each trapezoid uses BSON numeric promotion and the window total accumulates double and Decimal128 contributions separately. |
| `$isArray`                | ✅     | Supported |
| `$isNumber`               | ✅     | Recognizes BSON Decimal128 as numeric. |
| `$isoDayOfWeek`           | ✅     | Supported |
| `$isoWeek`                | ✅     | Supported |
| `$isoWeekYear`            | ✅     | Supported |
| `$last` (accumulator)     | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1467) |
| `$last` (array operator)  | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1454) |
| `$lastN`                  | ✅     | Returns the last elements in input order, including nulls. Accepts positive integer counts, including Decimal128. Evaluates operands when a document reaches the expression. |
| `$let`                    | ✅     | Supported |
| `$linearFill` | ✅ | Interpolates numeric readings between known values in `$setWindowFields`. Use one numeric or date sort key with unique values per partition. Like `$fill`, it computes the slope using BSON arithmetic, including Decimal128, NaN and infinity. Leading and trailing gaps stay null. |
| `$literal`                | ✅     | Supported |
| `$ln`                     | ✅     | Returns the natural logarithm. Zero and negative values raise an error. NaN propagates as a BSON double. Valid positive decimal inputs retain Decimal128 precision. |
| `$locf` | ✅ | Carries the last non-null value forward in `$setWindowFields`. Leading gaps stay null. Both `$locf` and `$linearFill` accept computed inputs with command or correlated `$lookup` variables and use implicit windows. |
| `$log`                    | ✅     | Computes a logarithm with a positive argument and a positive base other than one. Null or missing operands return null. NaN propagates as a BSON double when the other operand is valid. Valid positive decimal inputs retain Decimal128 precision. |
| `$log10`                  | ✅     | Returns the base-10 logarithm. Zero and negative values raise an error. NaN propagates as a BSON double. Valid positive decimal inputs retain Decimal128 precision. |
| `$lt`                     | ✅     | Supported |
| `$lte`                    | ✅     | Supported |
| `$ltrim`                  | ✅     | Trims the start using the same character and argument rules as `$trim`. |
| `$map`                    | ✅     | Supports zero-based `$$IDX` and named `arrayIndexAs` bindings. The index name must differ from the element name, which defaults to `this`. Missing, null, and BSON undefined inputs return null. An undefined element inside an array remains undefined when returned directly. Checks unknown options and required operands first, then validates the input expression, aliases and body in that order. Non-string aliases raise parse error 9. Optimizes the input before the body. |
| `$max`                    | ✅     | Traverses a single array operand. With several operands, field references precede grouped constants and the first tied value wins. |
| `$maxN`                   | ✅     | Returns the largest values in reverse BSON order and skips nulls. Emits retained ties in reverse input order. Accepts positive integer counts, including Decimal128. Evaluates operands when a document reaches the expression. |
| `$median` | ✅ | Returns the middle observation using `method: "approximate"`. [Calculation and accuracy](../aggregation-operations/aggregation-pipeline-and-commands.md#percentiles-and-medians) |
| `$mergeObjects`           | ✅     | Folds constant merges and evaluates document-dependent operands from left to right, including in `$expr` filters. Ignores null, missing, and BSON undefined operands and returns error 40400 for invalid inputs. The window form returns the same code in document and range frames, as in MongoDB 8.3. |
| `$meta`                   | ⚠️     | Supports `vectorSearchScore`, `score`, and `scoreDetails` in aggregation. |
| `$millisecond`            | ✅     | Supported |
| `$min`                    | ✅     | Traverses a single array operand. With several operands, field references precede grouped constants and the first tied value wins. |
| `$minMaxScaler` | ✅ | Scales numeric inputs within a window containing the current row. Supports Decimal128 and constant bounds. Equal readings return the lower bound with its BSON type. [Examples](../aggregation-operations/aggregation-pipeline-and-commands.md#normalize-values-with-minmaxscaler) |
| `$minN`                   | ✅     | Returns the smallest values in BSON order and skips nulls. Emits retained ties in input order. Accepts positive integer counts, including Decimal128. Evaluates operands when a document reaches the expression. |
| `$minute`                 | ✅     | Supported |
| `$mod`                    | ✅     | Returns the remainder using the widest input numeric type. A zero divisor or nonnumeric operand raises an error. Returns Decimal128 when either operand is Decimal128. |
| `$month`                  | ✅     | Supported |
| `$multiply`               | ✅     | Folds leading constants. Multiplies numeric operands, promoting to Decimal128 when encountered. An empty operand list returns one. Integer overflow promotes the result to double. |
| `$ne`                     | ✅     | Added in FerretDB v1 |
| `$not`                    | ✅     | Constant operands fold before reading documents. |
| `$objectToArray`          | ✅     | Returns null for null, missing, or BSON undefined inputs. Preserves undefined values inside objects. Other non-object inputs raise error 40390. |
| `$or`                     | ✅     | Constant true operands can determine the result after child expressions are optimized. |
| `$percentile` | ✅ | Accepts a constant array of probabilities, including command variables in windows. [Examples and accuracy](../aggregation-operations/aggregation-pipeline-and-commands.md#percentiles-and-medians) |
| `$pow`                    | ✅     | Raises a numeric base to a numeric exponent. Zero cannot have a negative exponent. Integer powers keep an exact integer result where representable, with double results for overflow. Preserves Decimal128 results when either operand is decimal. Rounds intermediate Decimal128 results for general fractional powers. See [Decimal128 power rounding](../aggregation-operations/aggregation-pipeline-and-commands.md#decimal128-power-rounding) for tested limits. |
| `$push`                   | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1467) |
| `$radiansToDegrees`       | ✅     | Supports Decimal128 inputs and returns Decimal128 for them. |
| `$rand`                   | ✅     | Takes an empty object or array and returns a fresh double in [0, 1) per evaluation. |
| `$range`                  | ✅     | Generates signed 32-bit integers up to the exclusive end. Evaluates field-dependent start, end and optional nonzero step for each document. |
| `$rank`                   | ✅     | In `$setWindowFields`. Requires one sort field and an empty argument object. Equal rank keys tie, with gaps after ties. Dotted rank inputs use aggregation field path traversal. |
| `$reduce`                 | ✅     | Supports `as`, `valueAs`, and zero-based `$$IDX` or `arrayIndexAs` bindings. Explicit aliases must be distinct. When an alias overlaps a default name, the index takes precedence over the accumulator, which takes precedence over the element. The three-option form checks operand syntax and unknown options in BSON field order before reporting missing operands. Extended alias forms validate the bindings before operand expressions. Optimizes the input, initial value, and body in that order, even when no documents reach the stage. A missing initial value or intermediate result remains missing across iterations. A missing final result omits the field in projections, removes it in `$set`, and becomes null in an array. |
| `$regexFind`              | ⚠️     | Returns a match, code-point index, and captures. All three aggregation regex expressions compile constant patterns and options before reading documents and reuse the compiled pattern during execution. Uses Go regular expressions where supported and falls back to PCRE2 for constructs such as lookaround and numbered and named backreferences. Word classes follow MongoDB 8.0. By default `\w` and `[[:word:]]` use ASCII even with option `i`. With `(*UCP)`, word characters are Unicode letters, numbers and underscore. For example, `(*UCP)\b\w+\b` matches `é_٢` in `‿é_٢`. Combining marks and other connector punctuation count as non-word characters. The explicit property `\p{Xwd}` uses this Unicode definition too. Option `i` leaves category tests such as `\p{Lu}` case-specific. Script properties include Unicode script extensions, so both `\p{Hiragana}` and `\p{Katakana}` match `ー`. After ten capturing groups, `\10` refers to capture ten. Without captures it matches a backspace. By default `\s` includes vertical tab and excludes nonbreaking space. Extended mode ignores unescaped vertical tabs outside character classes. Lookbehind requires a fixed length. `$` can match before a final newline, while `\z` requires the absolute end of the string. With multiline mode, `^` matches the start of the input and positions after internal newlines. Accepts the `i`, `m`, `s`, `x`, and `u` options. UTF-8 is enabled by default. Supports scoped inline `x` and `xx` switches. Inline `xx` also ignores unescaped spaces and tabs inside character classes. Supports inline comments, `(?^)` resets, inline no-auto-capture mode `(?n)`, and PCRE whitespace escapes `\h`, `\H`, `\v`, and `\V`. Also supports `\N` for non-newlines and code point escapes `\N{U+...}`, `\o{...}`, and `\cX`. |
| `$regexFindAll`           | ⚠️     | Returns nonoverlapping matches, including zero-width matches. Uses the same regex syntax and options as `$regexFind`. |
| `$regexMatch`             | ✅     | Uses the same regex syntax and options as `$regexFind`. |
| `$replaceAll`             | ✅     | Replaces all literal occurrences. An empty search inserts at byte boundaries as in MongoDB 8.0. Returns null when any operand is null or missing. |
| `$replaceOne`             | ✅     | Replaces the first literal occurrence. An empty search inserts at the beginning. Returns null when any operand is null or missing. |
| `$reverseArray`           | ✅     | Supported |
| `$round`                  | ✅     | Rounds integers and doubles to the requested decimal place, breaking ties toward the even result. The optional place is an integer from -20 through 100. Supports Decimal128 results and integral Decimal128 places. |
| `$rtrim`                  | ✅     | Trims the end using the same character and argument rules as `$trim`. |
| `$second`                 | ✅     | Supported |
| `$serializeEJSON`        | ✅     | Converts BSON values to Extended JSON wrappers, including `{"$undefined": true}`. Defaults to relaxed mode, matching MongoDB 8.3.0. Set `relaxed: false` for canonical output. An explicit `relaxed` expression must return a Boolean. Missing and null values produce distinct error messages even with `onError`. |
| `$setDifference`          | ✅     | [Set difference](../aggregation-operations/aggregation-pipeline-and-commands.md#set-difference) compares whole elements using the active collation and removes duplicates. |
| `$setEquals`              | ✅     | Constant operands are validated before execution and the first constant set is reused. Missing and null operands raise errors when evaluated. |
| `$setField`               | ✅     | Requires a constant field name. Missing values and `$$REMOVE` remove the key. A null or missing input returns null before evaluating the value expression. |
| `$setIntersection`        | ✅     | [Combines constant operands](../aggregation-operations/aggregation-pipeline-and-commands.md#set-union-and-intersection) before scanning documents, as does `$setUnion`. |
| `$setIsSubset`            | ✅     | Validates and prepares a constant right-hand set before execution. Missing and null operands raise errors when evaluated. |
| `$setUnion`               | ✅     | Deduplicates whole BSON values. Nested arrays are individual elements, including in the other set expressions. |
| `$shift` | ✅ | In `$setWindowFields`, use an integer `by` offset and an optional constant `default`. Missing fields and out-of-partition offsets use the default. Explicit null values stay null. FerretDB validates repeated BSON options in order and optimizes only the final `output` expression. |
| `$sigmoid`                | ✅     | Applies logistic scaling to one numeric expression. Returns Decimal128 for Decimal128 input and a double for other numbers. Null or missing input returns null. |
| `$sin`                    | ✅     | Computes sine in radians. Infinite arguments raise a domain error. Decimal128 inputs return Decimal128. See [Decimal128 angles](../aggregation-operations/aggregation-pipeline-and-commands.md#decimal128-angles). |
| `$sinh`                   | ✅     | Supports Decimal128 inputs and returns Decimal128 for them. See [hyperbolic rounding](../aggregation-operations/aggregation-pipeline-and-commands.md#decimal128-hyperbolic-rounding). |
| `$size`                   | ✅     | Supported |
| `$slice`                  | ✅     | [Array slices](../aggregation-operations/aggregation-pipeline-and-commands.md#array-slices) accept exact signed 32-bit positions and counts. The three-argument form requires a positive count. |
| `$sortArray`              | ✅     | Validates input syntax and literal sort patterns in option order before expression optimization. Sort directions accept numeric values including Decimal128. Array values are compared lexicographically. Dotted keys follow path components and can address explicit array indexes. This matches MongoDB 8.3. Earlier MongoDB versions prefer a literal dotted field name when one exists. |
| `$split`                  | ✅     | Constant operands are evaluated before reading documents. |
| `$sqrt`                   | ✅     | Returns the square root. Negative values raise an error. NaN propagates. Preserves Decimal128 results for decimal inputs. |
| `$stdDevPop`              | ✅     | Supports a single array expression or a list of scalar expressions. Nonnumeric values are ignored. Includes Decimal128 inputs using double arithmetic. Removable windows return null when a non-finite value is present. Left-unbounded windows use the group accumulator. A single finite number yields an int zero in removable windows and a double zero in left-unbounded windows. |
| `$stdDevSamp`             | ✅     | Supports a single array expression or a list of scalar expressions. Nonnumeric values are ignored. Includes Decimal128 inputs using double arithmetic. Removable windows return null when a non-finite value is present. Left-unbounded windows use the group accumulator. |
| `$strcasecmp`             | ✅     | Coerces supported operands to strings and compares bytes after folding ASCII letters. Null and missing operands become empty strings. |
| `$strLenBytes`            | ✅     | Constant operands are evaluated before reading documents. |
| `$strLenCP`               | ✅     | Constant operands are evaluated before reading documents. Counts non-continuation bytes, including when a string contains malformed UTF-8. |
| `$substr`                 | ✅     | Alias for `$substrBytes`. |
| `$substrBytes`            | ✅     | Coerces supported inputs to strings. Double bounds truncate toward zero. Decimal128 bounds round to the nearest integer with ties to even. A negative length takes the rest of the string. The start and end offsets cannot point to UTF-8 continuation bytes. |
| `$substrCP`               | ✅     | Coerces supported inputs to strings. Start and length must be nonnegative integral 32-bit values, including exact Decimal128 equivalents. Preserves input bytes and checks the code-point boundaries it traverses. |
| `$subtype`                | ✅     | Returns a BSON binary subtype as an int32. Null, missing and legacy BSON undefined inputs return null. Other non-binary inputs produce error 10389300 with the offending value. |
| `$subtract` (arithmetic)  | ✅     | Subtracts the second number from the first, returning Decimal128 if either operand is Decimal128. Integer overflow promotes the result to double. |
| `$subtract` (date)        | ✅     | Subtracts two dates to return an int64 millisecond difference, which wraps if out of range. Subtracting a rounded millisecond offset returns a date or raises an overflow error. Decimal128 offsets round ties to even. |
| `$sum` (accumulator)      | ✅     | Sums numeric operands with compensation for double inputs. Nonnumeric operands, including arrays, are ignored. Returns Decimal128 when any numeric operand is Decimal128. |
| `$sum` (operator)         | ✅     | Groups constants after field references. Sums numeric operands with compensation for double inputs. A single operand that evaluates to an array contributes its numeric elements. Returns Decimal128 when any numeric operand is Decimal128. |
| `$switch`                 | ✅     | Supported |
| `$tan`                    | ✅     | Computes tangent in radians. Infinite arguments raise a domain error. Decimal128 inputs return Decimal128. See [Decimal128 angles](../aggregation-operations/aggregation-pipeline-and-commands.md#decimal128-angles). |
| `$tanh`                   | ✅     | Decimal128 inputs return Decimal128. See [hyperbolic rounding](../aggregation-operations/aggregation-pipeline-and-commands.md#decimal128-hyperbolic-rounding). |
| `$toBool`                 | ✅     | Supported |
| `$toDate`                 | ✅     | BSON timestamps use unsigned epoch seconds and ignore the increment. Long, double and Decimal128 values represent milliseconds since the epoch. Fractional milliseconds truncate toward zero. BSON int32, nonfinite doubles and out-of-range doubles fail with code 241. Use `$convert` with `to: "date"` and `onError` to supply a fallback. |
| `$toDecimal`              | ✅     | Converts decimal strings, numbers, booleans, and dates to BSON Decimal128. Decimal strings truncate to 34 significant digits, and finite double inputs round to 15. NaN conversions retain the sign and canonical payload bits. Null and missing return null. |
| `$toDouble`               | ✅     | String conversions follow the tested MongoDB 8.0 behavior for signed zero, infinity, NaN payloads, and decimal exponents. Numeric separators, decimal subnormals, and nonzero values rounded to zero raise error 241 unless handled by `$convert.onError`. A leading `0x` fails, while signed or uppercase hexadecimal forms can parse, including exact hexadecimal subnormals. Also decodes little-endian BSON binary values of 4 or 8 bytes. Decimal128 NaNs retain the sign and representable canonical payload bits. A signaling Decimal128 NaN raises a conversion error. |
| `$toHashedIndexKey`       | ✅     | Computes a BSON long when the input document is evaluated. Operand errors are deferred until evaluation. Decimal128 fractional values round to the nearest integer, with ties to even. Missing input hashes as null. BSON undefined has its own hash, including when nested. |
| `$toInt`                  | ✅     | Also decodes little-endian BSON binary values of 1, 2, or 4 bytes. |
| `$toLong`                 | ✅     | Also decodes little-endian BSON binary values of 1, 2, 4, or 8 bytes. |
| `$toLower`                | ✅     | Coerces supported operands to strings and converts ASCII letters to lowercase. Other bytes are preserved. |
| `$toObjectId`             | ✅     | Supported |
| `$top` | ✅ | Returns the first array element in sort order. Defaults to ascending whole-value comparison. |
| `$topN` | ✅ | Returns the first N array elements in sort order. Supports integral Decimal128 counts. |
| `$toString`               | ✅     | Formats 16-byte subtype 4 UUIDs as UUID strings. Other binary values use Base64. Converts Decimal128 to decimal text, arrays and documents to compact JSON-style text, and regular expressions and timestamps to their display forms. Document field names are copied verbatim. |
| `$toUpper`                | ✅     | Coerces supported operands to strings and converts ASCII letters to uppercase. Other bytes are preserved. |
| `$toUUID`                 | ✅     | Converts a hyphenated UUID string to BSON binary subtype 4. Binary input keeps its bytes and uses subtype 4, following MongoDB 8.0. Null and missing return null. |
| `$trim`                   | ✅     | Trims both ends. Parses options in BSON order and folds `input` before `chars`. A constant expression in `chars` can fail during optimization even when `input` is null. With no custom `chars`, removes NUL and the MongoDB whitespace set, including U+00A0, U+1680, and U+2000 through U+200A. Custom `chars` replaces that set and accepts up to 4096 UTF-8 bytes. Larger values return error 12066800. Null or missing input, or an explicitly null or missing `chars` value, returns null. |
| `$trunc`                  | ✅     | Truncates integers and doubles toward zero at the requested decimal place. The optional place is an integer from -20 through 100. Supports Decimal128 results and integral Decimal128 places. |
| `$tsIncrement`            | ✅     | Returns the unsigned increment as a BSON long. Null, missing, and BSON undefined return null. |
| `$tsSecond`               | ✅     | Returns epoch seconds as a BSON long. Null, missing, and BSON undefined return null. |
| `$type`                   | ✅     | Reports BSON Decimal128 as `decimal`. |
| `$unsetField`             | ✅     | Removes an exact key specified by a constant field name. Input expressions are evaluated only for documents that reach the operator. |
| `$week`                   | ✅     | Supported |
| `$year`                   | ✅     | Supported |
| `$zip`                    | ✅     | Validates options and nested operand syntax in query order before optimization. Supports expression defaults for padding shorter arrays. Input expressions are optimized before default expressions regardless of option order. Array input types are checked per document. |

## Administration commands

PostgreSQL preserves text-index keys, field weights, the default language,
the language override field, and the text index version in `listIndexes`.
`$geoNear` uses that metadata when validating a conflicting `$text` filter.
When a backend supplies visible text-index metadata, `$text` matches the
declared fields, including dotted paths through arrays and wildcard keys.
Indexed searches use Snowball stemming for Danish, Dutch, English, Finnish,
French, German, Hungarian, Italian, Norwegian, Portuguese, Romanian, Russian,
Spanish, Swedish, and Turkish. Use a language name or its MongoDB two-letter
alias. The index's `default_language` defaults to English, the
`language_override` field selects the document language, and `$language`
selects the query language. Use `none` to keep stop words and skip stemming.
Stop-word lists come from PostgreSQL and can differ from MongoDB's lists.

Version 3 indexes match accent variants by default. Set
`$diacriticSensitive: true` to preserve accents. Earlier index versions
always preserve accents. Accent handling applies to terms and quoted phrases.
All positive phrases in an indexed query must match.

Find projections use the same fields and apply their configured weights to
term and phrase counts. Collections without available text-index metadata
retain document-wide matching. Native inverted-index execution and MongoDB's
full scoring formula remain pending.
For indexes created by older PostgreSQL-backed versions that stored text keys
as ordinary keys, drop and recreate the index with its original text specification.

### Sparse indexes on MySQL and MariaDB

New ordinary sparse indexes use a B-tree on a virtual column that records
whether any indexed root field exists. Explicit null counts as present.
For example, with `{ "a.x": 1, b: 1 }`, SQL can skip documents that lack
both `a` and `b`. FerretDB then checks nested fields and array elements
against the full BSON index definition. The SQL index contains both flag
values, so it takes space even for documents outside the sparse index.

Find can select a visible sparse index automatically when the filter
guarantees membership. An explicit hint restricts results to members.
New unique sparse indexes store a 32-byte fingerprint for each distinct
BSON key a document produces. For example, an indexed array `[6, 6, 7]`
stores two fingerprints. Another document containing either `6` or `7`
conflicts. Updating the array to `[8, 9]` releases the old keys in the
same transaction.

For single-key rows, MySQL and MariaDB can seek by fingerprint in the
membership index. For multikey rows, SQL searches the packed fingerprint
lists and returns matching candidates to FerretDB. This still requires
scanning those lists on the database server. FerretDB checks the full BSON
keys to resolve possible collisions. A query checks up to 1,024 incoming
fingerprints. Larger batches use additional queries under the same catalog
lock. Index creation checks all members.

Upgrade all writers before building these indexes. Older writers and
direct SQL updates can leave stale fingerprints and miss duplicates.
Existing membership-only indexes keep scanning members. Older single-key
fingerprint indexes still fetch every multikey row for BSON comparison.
Drop and recreate those indexes to enable multikey fingerprint filtering.

New sparse indexes support Unicode root names, including emoji, and
names containing quotes, backslashes or newlines. For names that require
JSON escaping, the generated column checks the list of root keys directly.

When FerretDB loads a collection catalog, it automatically builds missing
membership indexes for older sparse definitions. Allow time for an
`ALTER TABLE` per index on the first load. If the account cannot alter
the table, FerretDB logs a warning and continues with BSON scans. Grant
the required privileges and restart FerretDB to retry the upgrade.
Dropping an index also removes its virtual column.

### Hashed indexes

SQLite, PostgreSQL, MySQL and shared SQL storage can use hash candidates
for literal embedded documents, including operands of `$eq` and `$in`.
For example, the following query checks a complete document in BSON
field order.

```js
db.readings.createIndex({ sample: "hashed" })
db.readings.find({ sample: { z: 7.5, x: [{ n: NumberDecimal("7.5") }] } })
```

Equal doubles and decimals can produce different hashes. FerretDB checks
all combinations for up to four positions with alternate hashes and
applies the original BSON filter to the results. It skips this optimization
for document operands over 64 KiB, more than 256 visited values, unsupported
types or larger combinations. Arrays inside a document retain their order.
An array directly on the indexed path is still invalid. For the example
above, MongoDB 8.0.40 collection scans matched all four combinations of
double and Decimal128 values for direct equality, `$eq` and `$in`.

An unhinted query can use different hashed indexes for different `$or`
branches. For example, with indexes on `{ tenant: 1, email: "hashed" }`
and `{ tenant: 1, handle: "hashed" }`, both lookups use the tenant equality.

```javascript
db.users.find({
  tenant: "north",
  $or: [{ email: "alex@example.org" }, { handle: "alex" }]
})
```

A hashed branch can also share the query with an ordinary index.
For example, with `{ email: "hashed" }` and `{ tags: 1 }`, this query
matches both a scalar tag and an array containing a matching tag.

```javascript
db.users.find({
  $or: [{ email: "alex@example.org" }, { tags: { $in: ["staff", "editor"] } }]
})
```

The ordinary branch can use `_id` or the leading field of a
visible ordinary index without a sparse, partial or custom collation
definition. It accepts strings and ObjectIDs in direct equality, `$eq`
and `$in` when the backend can compare their stored representation safely.
Dotted ordinary keys such as `items.code` support embedded documents
and arrays. With indexes on `{ email: "hashed" }` and `{ "items.code": 1 }`,
the query below matches both `{ items: [{ code: "A" }] }` and
`{ items: { code: ["A", "B"] } }`.

```javascript
db.users.find({
  $or: [{ email: "alex@example.org" }, { "items.code": "A" }]
})
```

When a SQL path lookup stops at an array, the BSON matcher checks the
document. The ordinary branch can also use an explicit array position
for equality, `$in` or range comparisons. This query can combine indexes on
`{ "items.0.code": 1 }` and `{ tenant: "hashed" }`.

```js
db.orders.find({ $or: [{ "items.0.code": "A" }, { tenant: 7 }] })
```

For an array of items with a `code` field, only the first item counts.
For an object, the path can instead match a field named `"0"`. A document
matching both branches appears once.

Ordinary secondary indexes also accept BSON integers, doubles and
Decimal128 values. For example, `{ tags: { $in: ["staff", 42] } }` matches
an array containing `NumberDecimal("42.00")`. The BSON recheck preserves
integer precision. The `_id` branch also supports numeric equality and
membership. For example, with `{ email: "hashed" }`, this query includes
an `_id` stored as `NumberDecimal("42.00")`.

```javascript
db.users.find({
  $or: [{ _id: { $in: [42, "guest"] } }, { email: "alex@example.org" }]
})
```

Shared SQL keeps the original document keys. Each hashed index stores one
additional coverage entry per document and a numeric equality key for
numeric IDs. Index creation populates both for existing documents. After
an upgrade, documents without coverage remain candidates for BSON checks
until rewritten or the index is rebuilt.

Double and Decimal128 NaN, positive infinity and negative infinity work
as hashed values, compound prefixes and ordinary secondary values in
mixed-index queries. For example, `{ score: { $in: [NaN, Infinity] } }`
also matches Decimal128 NaN and positive infinity. NaN shares a hash
bucket with zero. The BSON comparison excludes zero, negative infinity
and the strings `"NaN"` and `"Infinity"` from this example.

An ordinary secondary index can also supply a numeric, date, string or ObjectID range
using `$gt`, `$gte`, `$lt` or `$lte`. For example, with indexes on
`{ email: "hashed" }` and `{ score: 1 }`, the following query returns
each matching user once.

```javascript
db.users.find({
  tenant: "north",
  $or: [{ email: "alex@example.org" }, { score: { $gt: 4, $lt: 5 } }]
})
```

The range matches both `4.5` and the array `[1, 8]`. Separate elements
can satisfy the two comparisons. Use `$elemMatch` to require both bounds
on one element. SQL includes endpoint candidates for the exact BSON
comparison. The planner also handles NaN, infinity and Decimal128 bounds
outside the finite double range. It keeps candidates for the exact BSON
check without binding a nonfinite SQL number.

For example, `{ score: { $gt: NumberDecimal("1E+6144") } }` matches
positive infinity. A strict comparison against NaN matches nothing.
Both `$gte` and `$lte` against NaN match double and Decimal128 NaN.

For example, with `{ email: "hashed" }` and `{ handle: 1 }`, the following
query combines a hashed lookup with a half-open string range.

```javascript
db.users.find({
  $or: [{ email: "alex@example.org" }, { handle: { $gte: "alex", $lt: "alf" } }]
})
```

String bounds use binary ordering. For ObjectID ranges, pass BSON
ObjectIDs as bounds. A string containing the same hexadecimal digits
does not match an ObjectID comparison. The BSON matcher checks the
full value even when shared SQL stores only a prefix of a long string.

SQLite, PostgreSQL and MySQL can combine up to 32 branches within 512
predicate parameters. Shared SQL allows up to 10 branches within
its 32-parameter budget. The planner also bounds expansion of nested
logical expressions. If any branch lacks a usable index lookup or the
query exceeds these limits, the planner skips the union. An explicit
hint restricts planning to the selected index. A document matching both
branches appears once. The original filter checks every candidate.

Hashed indexes reject arrays along **any** indexed path, including ordinary
keys before and after the hashed key. For `{ "tenant.id": 1, account: "hashed" }`,
an empty array at `tenant` or `tenant.id` fails an index build, insert or
update with code 16766. The error identifies the path containing the array.
An embedded document such as `account: { children: [1, 2] }` is valid
because the indexed path ends at the document.

SQLite, PostgreSQL, MySQL and shared SQL backends can plan compound
hashed lookups with Symbol, JavaScript, MinKey, MaxKey, DBPointer and
Code with Scope in fields before the hashed field. For example, with
`{ tenant: 1, account: "hashed" }`, the filter
`{ tenant: { $in: [MinKey(), MaxKey()] }, account: 42 }` selects both
sentinels. SQL may also select candidates with the same JSON representation.
Native SQL filters DBPointer and Code with Scope by BSON type. Shared SQL
can fall back to the hash bucket for Code with Scope. The BSON recheck
distinguishes JavaScript from strings and matches Symbols to equal strings.

SQLite and PostgreSQL support single-field and compound hashed indexes with one hashed key,
such as `{ "tenant": 1, "account.id": "hashed" }`. Hashed indexes must be
non-unique, and no indexed path may traverse or end in an array. Sparse or
partial definitions, custom collation, and automatic expiration remain
unsupported. PostgreSQL requires permission to create functions in the collection's
schema. Both backends can use the indexes for eligible scalar equality and
small scalar `$in` filters. Preceding compound keys support direct equality,
`$eq`, and small `$in` filters on strings, ObjectIDs, booleans, numbers,
dates, timestamps, binary values, or null. SQLite restricts string prefixes to values with matching JSON
serialization. A null
prefix also matches a missing field. Numeric prefixes retain candidates across BSON numeric types, including
Decimal128. The BSON filter checks candidates before returning results. Indexed predicates can come from separate or nested
`$and` clauses, or from small `$or` filters where every branch constrains the
required index keys. The hashed field supports Decimal128. Native PostgreSQL
also stores MinKey, MaxKey, Symbol, JavaScript, DBPointer, and Code with Scope
in hashed indexes. Symbol and string values with the same spelling share a hash.
PostgreSQL refreshes older hash functions when it loads a schema with hashed
indexes after upgrade. The connecting role needs permission to replace older
functions in that schema.

MySQL supports creating, listing, maintaining, and dropping single-field
and compound hashed indexes. Inserts and updates maintain hash keys in the
document transaction. Eligible scalar equality and small `$in` filters use
the hash column. Compound lookups can use preceding ObjectIDs, booleans, null,
numbers, dates, timestamps, binary values, or strings with a stable
generated-column representation. Numeric prefixes retain candidates across
BSON numeric types, including Decimal128. The BSON filter checks candidates
before returning results. Decimal128 and BSON undefined regressions pass
on MySQL 8.4.13 and MariaDB 12.3.4.
Set `TEST_MYSQL_URL` to a dedicated test server and run
`./build.sh test-one '^TestCommands(Compound)?HashedIndexes$' seq` to exercise
this lifecycle on either server.

The shared SQL catalog used by DuckDB, Turso, libSQL, Oracle, SQL Server,
Firebird, and SAP HANA SQL also stores single-field and compound hashed
indexes. Its query planner uses scalar equality, `$eq`, and small
`$in` filters on the hashed field, including in nested `$and` and eligible
`$or` filters. Shared SQL can automatically choose a compound hashed
index when every branch supplies the hashed key and all preceding keys.
A field can combine `$eq` or `$in` with additional conditions. For example,
the following query can use the same index for both tenants.

```js
db.items.createIndex({ tenant: 1, value: "hashed" })
db.items.find({ $or: [
  { tenant: "a", value: { $in: [7.1, 7.9], $gt: 7.5 } },
  { tenant: "b", value: { $eq: 9, $lte: 9 } }
] })
```

Shared SQL stores an additional key for the ordinary prefix and hashed
value together. This lets SQL exclude a document with tenant `"a"` and
value `9` even though both values appear in the query. FerretDB checks the
original BSON filter to enforce remaining conditions and discard hash
collisions. If a branch omits a required key and no outer condition
supplies it, automatic selection skips that compound lookup.

New index builds and document writes store combined keys for supported
scalar prefixes. Rows written by an older server use the hash-only
candidate check until the next startup or document rewrite. Nested `$and` and `$or` branches can use combined
keys when expansion fits the planner's work limit and the 32-parameter
SQL budget. Larger combinations fall back to the broader lookup.

Run the local catalog and wire tests on DuckDB and Turso with
`./build.sh test-sqlstore-local`. They cover Decimal128 and BSON undefined
hashed keys, mixed numeric queries with dotted compound prefixes, and
hashed-index find hints by name and key pattern. The shared SQL catalog
uses digest keys for equality and ordered hash keys for eligible numeric
ranges when the hash field leads or both bounds fix the same prefix. When opening an older catalog,
FerretDB checks for missing ordered and compound keys independently
before serving requests. It reads documents in pages of 64 under the
collection write lock. Each index upgrade commits as one transaction.
Allow extra startup time for large collections. If a page fails, the
transaction rolls back and startup reports the affected namespace.
Correct the reported problem before retrying. Completed entries are
skipped on restart. Unsupported prefix types retain hash-only lookup
and are marked as checked until the document changes. FerretDB checks
the full BSON interval before returning matches.

For ordinary indexes on shared SQL storage, use a visible index name or
ordered key pattern with the default collation. For example, given an
ascending index named `by_key` on `k`:

```js
db.items.find().hint("by_key").min({ k: "b" }).max({ k: "z" }).limit(2)
```

This includes `"b"` and excludes `"z"`. Symbols compare like strings.
Without an explicit sort, a document with `k: ["a", "c"]` sorts at
`"c"`, its first in-range key. FerretDB applies BSON bounds and ordering
after SQL candidate selection.

Shared SQL storage can narrow candidates for one-sided bounds, mixed
BSON types and numeric array positions. For example, on the same ascending
index, `min({ k: 10 }).max({ k: "b" })` includes numbers from 10 onward
and strings before `"b"`. Omitting `max` leaves the upper end open.
An explicit null endpoint is a BSON value. Missing fields generate null
keys and empty terminal arrays generate undefined keys.

The ordered keys for numbers, dates, strings (including Symbols), ObjectIDs,
Booleans and BSON timestamps also help filter `$gt`, `$gte`, `$lt` and `$lte` queries.
For array fields, different elements can satisfy separate filter conditions.
A hinted index interval requires a single key in the interval.

Strings use the first 16 bytes, padded with zeros for shorter values.
Numeric keys use binary64 buckets. Distinct values can share a bucket,
so SQL includes both endpoint buckets and FerretDB checks the original
BSON values. Rows written before the corresponding ordered keys were
available remain eligible for that check.

`explain` reports `IXSCAN` and the index name for this range lookup.
For embedded documents and nested arrays, the range key stores a 16-byte
prefix of the BSON comparison sequence. Document fields contribute their
value type, field name and value in document order. Array elements contribute
their type and value in array order. The prefix stops after a numeric value
because rounding can make two different numbers compare equal in SQL.
FerretDB checks full values and trailing compound index fields before
returning results. Older keys remain eligible until the row is rewritten.
An unbounded hint can still show a collection scan.
The local suite exercises these plans on Turso and DuckDB.

#### Unique B-tree indexes on SQLite and native PostgreSQL

New ordinary secondary unique indexes use BSON keys for enforcement.
A missing field and an explicit `null` occupy the same key. An array
such as `["x", "x", "y"]` reserves both `"x"` and `"y"` for its document.
A second document containing either value fails with error 11000.
Updating or deleting the owner releases the keys it no longer uses.

When opening a database, FerretDB automatically upgrades older SQL-only
ordinary secondary unique indexes on regular collections. The upgrade
scans existing documents and builds a BSON key table for each affected
index. It keeps an expression index for reads. The `_id` index retains
its existing enforcement.

Before upgrading, back up your database, stop other writers and allow
time and space for the scan and key tables. Check for documents that
share a missing or null key and for overlapping array elements. For
example, to find documents that share a missing or null `alias` in a
single-field unique index, run the following query with the old version.

```javascript
db.accounts.find({ alias: null }, { _id: 1, alias: 1 })
```

If the upgrade detects conflicting keys, opening the database fails
with `E11000`. The transaction rolls back for that collection and
preserves the original index. Other collections may already have
upgraded. Resolve conflicts on a pre-upgrade backup using the previous
version, then retry with the repaired data. Avoid running older writers
against an upgraded database.

#### Unique B-tree indexes on shared SQL

New ordinary unique indexes use the same BSON comparisons for direct
builds and staged conversion. For example, each tenant can reserve its
own set of aliases.

```javascript
db.accounts.createIndex({ tenant: 1, aliases: 1 }, { unique: true })
db.accounts.insertOne({ tenant: 7, aliases: ["sam", "sam", "lee"] })
db.accounts.insertOne({ tenant: 8, aliases: ["sam"] })
```

A second account in tenant 7 cannot claim either alias. Repeating an
alias within one document is allowed. A missing field and explicit null
reserve the same key in a non-sparse index. Equivalent numeric values
also conflict across BSON number types, including inside embedded documents.

#### Upgrading shared SQL scalar unique indexes

Older shared SQL releases stored a single scalar key per document.
These indexes retain their original comparison rules until upgraded.
Back up the collection and upgrade all writers first. Use the existing
index name from `db.accounts.getIndexes()`. For example, to check a
legacy unique index on tenant and aliases, run the following command.

```javascript
db.runCommand({
  collMod: "accounts",
  index: { name: "tenant_1_aliases_1", unique: true },
  dryRun: true
})
```

This FerretDB migration checks all documents, including missing keys,
using the stored filter and collation. A dry run leaves the constraint
unchanged. If error 359 reports conflicting IDs in `violations`, resolve
the duplicates and repeat the check. Large reports use the same
[report limit as staged conversion](#convert-an-existing-index-to-unique).

Once the check succeeds, run the command without `dryRun`.

```javascript
db.runCommand({
  collMod: "accounts",
  index: { name: "tenant_1_aliases_1", unique: true }
})
```

Both commands hold the collection write lock during their scans. The
second command repeats the check and replaces the keys in one transaction.
A conflict leaves the previous constraint in force. The index was already
unique, so the reply omits `unique_new`. No `prepareUnique` step is needed.
Repeating the command on an upgraded index leaves it unchanged.

#### Partial uniqueness on SQLite, native PostgreSQL, MySQL, MariaDB and shared SQL

To reserve an email address only among active accounts in the same tenant,
create a partial unique B-tree index on an ordinary collection.

```javascript
db.accounts.createIndex(
  { tenant: 1, email: 1 },
  { name: "active_email", unique: true, partialFilterExpression: { active: true } }
)
```

Existing conflicts among active accounts fail the build. Inactive accounts
can share an address. Activating an account checks its key immediately.
Deactivating it frees that key. The same filter limits conflict reports and
write checks during staged conversion. Omit `sparse`.

For example, setting `active` to true checks the tenant and email even if
neither field changed. On native PostgreSQL, the SQL
expression index still covers the collection. FerretDB maintains a separate
table of matching keys and serializes conflicting updates. Route all writes
through FerretDB to keep this table current. These backends
support [collated uniqueness](#collated-uniqueness-on-sqlite-native-postgresql-mysql-mariadb-and-shared-sql).

Older releases could enforce a partial unique index across the whole
collection. On shared SQL, use the [scalar index upgrade](#upgrading-shared-sql-scalar-unique-indexes)
to apply the filter. On SQLite and native PostgreSQL, upgrade all writers,
pause writes and recreate the index. Reissuing the same `createIndex`
command alone leaves the old constraint in place.

#### Partial index reads on SQLite and shared SQL

New B-tree indexes with a partial filter and simple comparison store only
matching rows in the physical index. SQLite and shared SQL can select a
visible partial index automatically when the query directly constrains
its leading key and FerretDB can prove that every match satisfies the
partial filter. For example, the following query can use `active_email`
without a hint. Omitting `active` would also match inactive accounts and
rules out automatic selection of this index.

```javascript
db.accounts.find({ tenant: 7, active: true }).explain("queryPlanner")
```

The planner compares document, array and BSON JavaScript bounds within
their respective types. For a partial index with
`{ scope: { $gte: [1] } }`, a query requiring `{ scope: { $gte: [2] } }`
qualifies. A lower bound of `[0]` would admit additional rows. When a
hinted `$geoNear` has no eligible index, both execution and explain
return error 291. With a matching locale, nested string values use
the operation’s collation while document field names retain byte order.

A partial filter can require a field to exist. Use `$exists: true` for
clarity. Truthy operands such as `1` work too. A filter that selects
missing fields with `$exists: false` or `$exists: 0` is rejected.

```javascript
db.accounts.createIndex({ tenant: 1 }, {
  name: "with_tags",
  partialFilterExpression: { tags: { $exists: true } }
});
db.accounts.find({ tenant: 7, tags: { $size: 2 } }).explain("queryPlanner")
```

The example qualifies because only an array can satisfy `$size`.
An `$in` list without null, `$elemMatch` and `$mod` also require a present
field. A direct `{ tags: { $ne: null } }` qualifies, while `{ tags: null }`
also matches missing fields. For a dotted path such as `items.tag`, a
document with `items: []` can satisfy `$ne: null` without containing
`items.tag`. FerretDB keeps that document eligible by skipping the
partial index unless another condition proves the path exists.

On shared SQL, upgrade all writers before creating partial indexes.
New indexes store matching keys and maintain membership on updates,
including during unique conversion. Older indexes without stored keys
evaluate the predicate while scanning documents. Rebuild them to use
stored membership. Shared SQL checks the key pattern and partial filter
again during execution. If another writer drops the index or replaces it
with a different filter, the original query still checks all candidates.
The local suite covers Turso and DuckDB.

An explicit `find` hint by name or unambiguous key pattern restricts the scan
to index members, even when the query would otherwise return more documents.
For example, with the index above, the first query returns all accounts for
the tenant. The second returns only its active accounts.

```javascript
db.accounts.find({ tenant: 7 })
db.accounts.find({ tenant: 7 }).hint("active_email")
```

The membership check also applies to older physical indexes that include all
rows. Use an explicit `active: true` filter when the result must exclude
inactive accounts regardless of the index selected.

#### Collated uniqueness on SQLite, native PostgreSQL, MySQL, MariaDB and shared SQL

To make usernames case-insensitive within each tenant while distinguishing
accents, use an English index with strength 2.

```javascript
db.accounts.createIndex(
  { tenant: 1, username: 1 },
  { name: "tenant_username", unique: true, collation: { locale: "en", strength: 2 } }
)
```

For one tenant, `Café` conflicts with `CAFÉ` and remains distinct from `Cafe`.
Strength 1 also ignores accents in English. Strength 3 (the default) retains
case distinctions. With `numericOrdering: true` at strengths 1–4, `user02`
conflicts with `user2`. The comparison applies to all string values in the key, including
a string tenant ID and strings inside arrays and embedded documents.
Field names retain their original spelling.

| English collation options | Effect on uniqueness |
| --- | --- |
| `strength: 1, caseLevel: true` | `Cafe` conflicts with `Café`. `CAFE` is distinct. |
| `strength: 3, alternate: "shifted", maxVariable: "space"` | `ab` conflicts with `a b`. `a-b` is distinct. |
| `strength: 4, alternate: "shifted"` | Shifted spaces and punctuation break ties. `ab`, `a b` and `a-b` are distinct. |
| `strength: 5` | Canonically equivalent strings still conflict. A final comparison of decomposed Unicode code points distinguishes `user02` from `user2` even with numeric ordering. |

At strengths 1 and 2, `caseLevel: true` adds a case comparison. For shifted
spaces with numeric ordering, a space separates numeric runs. At strength 3,
`v1 2` conflicts with `v1 02` and remains distinct from `v12`.

To enforce uniqueness only for accounts with a nickname, use a single-field
sparse index.

```javascript
db.accounts.createIndex(
  { nickname: 1 },
  { name: "optional_nickname", sparse: true, unique: true,
    collation: { locale: "en", strength: 2 } }
)
```

Many documents can omit `nickname`, but only one can store an explicit
`null`. Removing the field releases its key. A compound sparse B-tree indexes
a document when **any** key field is present. Adding a required tenant ID to
this example would therefore index accounts without nicknames too.

For a case-insensitive reservation that applies only to active accounts,
combine a partial filter and collation on the same index.

```javascript
db.accounts.createIndex(
  { tenant: 1, alias: 1 },
  { name: "active_alias", unique: true,
    partialFilterExpression: { state: "active", alias: { $type: "string" } },
    collation: { locale: "en", strength: 2 } }
)
```

The same locale applies to the filter and the indexed values. Both `ACTIVE`
and `active` qualify, so `Sam` and `sam` conflict within a tenant. Missing
and null aliases fail the type check. Changing the state to `inactive`
releases the alias. This works for direct builds and staged conversion.
These backends exclude collated partial indexes from automatic binary query
planning. Explicit partial index hints depend on backend membership support.

These backends use Go's `x/text/collate` data. Locale tailoring and Unicode versions
can differ from MongoDB's ICU implementation. Test application-specific
values before migration. This feature covers uniqueness on ordinary B-tree
indexes, including staged conversion. Query sorting and matching have
separate collation support. They support shifted punctuation handling
(the Thai default) and the `@collation=search` variant. Additional tested
locale rules include the following.

| Index collation | Example |
| --- | --- |
| `{ locale: "fi@collation=traditional", strength: 1 }` | `v` and `w` conflict. Standard Finnish keeps them distinct. |
| `{ locale: "de@collation=phonebook", strength: 1 }` | `Müller` conflicts with `Mueller`. With `caseLevel: true`, `Ä` matches `Ae` and differs from `AE`. |
| `{ locale: "de_AT@collation=phonebook", strength: 1 }` | `Müller` and `Mueller` are distinct. In range filters, `az` precedes `ä`, which precedes `b`. |
| `{ locale: "zh@collation=stroke", strength: 1 }` | Stroke order puts `二` between `一` and `三`. This is also the default for `zh_Hant`. |
| `{ locale: "zh_Hant@collation=pinyin", strength: 1 }` | Pinyin order puts `安` between `阿` and `八`. This is also the default for `zh`. |
| `{ locale: "ar", strength: 1 }` | `أب` matches `اب` and differs from `آب`. At strength 2, short vowel marks are ignored but hamza matters. |
| `{ locale: "ja", strength: 4 }` | `カナ` and `ｶﾅ` conflict. Hiragana `かな` is distinct at strength 4 and matches at strength 3. |

Use the default locale name when its ordering is already the one you need.
MongoDB and FerretDB reject the redundant spellings `zh@collation=pinyin`
and `zh_Hant@collation=stroke`. For Chinese partial index ranges, numbers
precede Han characters, which precede Latin letters, even after a shared
prefix. For example, `A二` falls between `A2` and `Aa`.

For mixed-script partial filters, the locale determines which letters fall
inside the range. With `{ locale: "ru", strength: 1 }`, the filter
`{ label: { $gte: "A3", $lt: "AA" } }` includes `AЯ`. The Cyrillic letter
sorts after the number and before the Latin letter at the second position.
The search variant `ru@collation=search` uses a different order.

| Locale examples | Letter groups in comparison order |
| --- | --- |
| `ja` | Latin, kana, Han, other letters |
| `ko` | Hangul, Han, other letters |
| `ru`, `uk`, `sr` | Cyrillic, other letters |
| `sr_Latn` | Latin, Cyrillic, other letters |
| `ar`, `fa`, `ur` | Arabic, other letters |
| `el` | Greek, other letters |
| `hi`, `mr`, `kok` | Devanagari, other Indic scripts, Latin |
| `bn`, `as` | Bengali, Devanagari, remaining Indic scripts, Latin |
| `gu`, `or`, `ta`, `te`, `kn`, `si` | Local script, Devanagari, remaining Indic scripts, Latin |
| `pa` | Gurmukhi, other Indic scripts, Arabic, Latin |
| `ml` | Malayalam, Latin, Devanagari, Arabic, Tamil, Kannada, Telugu, Bengali, Gurmukhi, Gujarati, Odia, Sinhala |

For Japanese indexes, the fullwidth prolonged sound mark `ー` takes the
preceding kana's vowel at strengths 1 and 2. For example, `カー` conflicts
with `カア`, and `コー` conflicts with `コオ` but remains distinct from
`コウ`. Strength 3 distinguishes `カー` from `カア`. The halfwidth mark
`ｰ` does not expand. These comparisons also determine membership in a
partial index with a string range filter.

Combining marks stay with their base letters. For example, primary-strength
Greek comparisons treat a decomposed accented alpha as Greek even after a
Latin prefix. These comparisons also apply to [locale-aware find sorts](#locale-aware-find-comparisons)
and [aggregation ranking](#locale-aware-grouping-and-ranking).

Other ICU variants are unsupported for unique indexes. On SQLite and shared SQL, revised locale
weights trigger a one-time rebuild of stored collation keys on upgrade.

Rebuild older unique indexes created with binary enforcement to apply their
stored locale options. Check for conflicts before replacing an existing index.

#### Upgrading native PostgreSQL collation data

Back up the collection and pause all writers before upgrading. Recreate
older binary-enforced unique indexes that specify a locale. Check the
data for new conflicts on a copy first. For example, two existing names
that differ only in case can prevent a strength 2 index from building.

FerretDB records the comparison format and Unicode data versions for new
collated unique and prepared indexes. On first access after a version
change, FerretDB rebuilds outdated keys from the original documents.
Allow time for a scan per affected index and enough disk space for both
sets of keys. Each collection stays locked against writes until its keys
and versions commit together.

A new duplicate in a finalized unique index causes error `E11000`.
Initialization fails and PostgreSQL rolls back all rebuilds for that
collection. Other collections may already have upgraded. Resolve conflicts
on a pre-upgrade backup with the previous version before retrying the
upgrade. Prepared indexes retain duplicate groups for inspection with
`collMod` and `dryRun: true`.

#### Upgrading shared SQL collation data

Shared SQL stores the comparison format and Unicode table versions with
locale-aware keys. Upgrade all writers together. Back up the database
first and allow time for a scan of each affected collection. At startup
FerretDB rebuilds outdated keys from the original documents under the
collection write lock. Each index rebuild runs in its own transaction.

If two keys become equal in a finalized unique index, the rebuild fails
and rolls back that index. Resolve the conflict with the previous version
on a backup before retrying. Prepared indexes retain existing conflicts
for inspection with `collMod`. For older binary-only unique indexes, use
the [scalar index upgrade](#upgrading-shared-sql-scalar-unique-indexes).

Use `./build.sh test-sqlstore-local` to run the locale, partial filter
and upgrade tests on Turso and DuckDB. Other shared SQL dialects still
need live verification.

#### Upgrading SQLite collation data

SQLite records the comparison key format and the Unicode, normalization,
case and CLDR table versions for each index that stores locale-dependent
keys or partial membership. On startup, a missing or changed marker triggers
a rebuild from the original documents. This includes prepared, unique,
sparse and partial indexes. Older binary-only unique indexes still require
the manual rebuild described above.

FerretDB now applies canonical decomposition before computing locale
weights. Newly recognized equivalents can collide even when the collator's
own tables predate the characters. For example, Unicode 17 normalizes
`U+105C9` to `U+105D2 U+0307`, while Unicode 15 treats them as distinct.
The key format change triggers a one-time rebuild even on systems already
using Unicode 17.

`./build.sh test` writes temporary SQLite databases with the Unicode 15
normalization tables and reopens them with the current build. Offline test
environments also need `golang.org/x/text@v0.25.0` in the Go module cache.
The older module is used only by the test writer.

Before upgrading, back up the database and stop writers using the old
version. Allow time and disk space to rebuild affected collections. Use the
same FerretDB version for all processes sharing the database.

Each collection upgrades in one transaction. If a new comparison makes two
existing keys equal in a finalized unique index, startup reports `E11000`
with the index and collection and rolls back that collection's changes.
Earlier collections may already have committed. Resolve the conflicting
values on a copy of the pre-upgrade backup using the previous version, then
retry the upgrade on the corrected copy. For an index in `prepareUnique`,
existing conflicts remain available for the `collMod` dry run below. New
conflicting writes are rejected.

#### Convert an existing index to unique

For an ordinary collection, start with a non-unique B-tree index. SQLite
supports compound, multikey, sparse and partial indexes for this operation.
For [collated uniqueness](#collated-uniqueness-on-sqlite-native-postgresql-mysql-mariadb-and-shared-sql), use a regular
B-tree with supported locale options. Use either the name or the complete
key pattern to select one index.

Native PostgreSQL supports ordinary, sparse and partial B-tree indexes
with supported collations, including compound and multikey indexes.
Preparation scans the collection
under a write lock and builds an auxiliary table of BSON keys. Keep all
writers on the upgraded version and write through FerretDB. PostgreSQL's
original index remains non-unique at the SQL level. FerretDB serializes
key checks across writers and keeps the auxiliary table until cancellation
or index removal.

Native PostgreSQL supports large document IDs during preparation, updates
and duplicate reporting. The default `_id_` index starts as a B-tree.
A write with a string ID longer than 2,048 bytes or a complex ID whose
internal JSON encoding exceeds 256 bytes can trigger a one-time change
to a PostgreSQL hash exclusion constraint. The conservative thresholds
leave space for JSONB overhead. The first such write needs an exclusive
table lock and space to rebuild the index and any unique key owner
indexes. A failed transaction rolls back the change.

The public `_id_` index keeps its name and uniqueness. PostgreSQL compares
the complete ID when hashes match. Equality lookups remain indexed.
Range queries and sorts on `_id` may need a scan or sort after conversion,
even if the large ID is later deleted. PostgreSQL's B-tree entry size
limit still applies to secondary indexes, including compound keys that
contain `_id`.

New ordinary PostgreSQL collections assign each document a persistent
record number at insertion. Updating a document or rewriting the table
leaves its position in a conflict group unchanged. Deleting and reinserting
a document assigns a new number.

Older tables acquire these numbers on first preparation, or when FerretDB
loads a collection that already has a prepared index. Allow time and disk
space for a one-time table rewrite under an exclusive lock. Existing rows
start in their physical order at migration. Original insertion order
cannot be recovered from earlier updates or rewrites.

MySQL and MariaDB support staged conversion of ordinary, compound,
multikey, sparse and partial B-trees with supported collations. Preparation
and finalization persist in the index catalog. A prepared index allows
an existing owner to keep a duplicate key. Leaving a partial filter
releases the key. Reentering the filter counts as a new claim.

New secondary indexes store each extracted text value in a virtual
`LONGTEXT` column. InnoDB indexes up to 255 characters per field.
Compound indexes share a 3,072-byte budget, reserving eight bytes for
each hashed field. Two values can share a prefix and still match
different queries or coexist in a unique index.

For new ordinary unique indexes and staged conversions, FerretDB locks
the collection catalog row and looks up stored fingerprints of BSON
keys. This includes partial and locale-aware indexes. A scalar key uses
an indexed 32-byte fingerprint. For arrays, SQL searches a packed list
of fingerprints. FerretDB compares the full BSON keys of candidates
before rejecting a duplicate. Array-heavy workloads can still scan many
rows. The SQL prefix index remains non-unique. Upgrade all writers
together and route writes through FerretDB so fingerprints stay current.

Creating or preparing an index may add two helper columns and an index
using a separate `ALTER TABLE`. FerretDB backfills existing documents
under the collection lock before enabling the lookup. Allow time and
space for that work. If the lookup cannot be installed, uniqueness
checks continue with a collection scan. Older converted indexes also
use scans until rebuilt. Dry runs and final conversion still check all
documents for existing duplicates.

Legacy generated `VARCHAR(255)` columns retain their limit while any
index references them. To upgrade a field, save the index definitions,
pause writes, drop all indexes using that field, then recreate them.
FerretDB widens the unused column when rebuilding the first index.
Verify the rebuilt indexes before resuming writes.

MySQL and MariaDB store the complete serialized `_id` in a virtual
`LONGTEXT` column and index the first 255 characters. The database enforces
uniqueness directly for IDs that fit in 255 characters, including JSON
quotes and escapes. For larger IDs, FerretDB locks the collection catalog
row and compares full IDs, so two long strings can share the same prefix.
Use FerretDB for all writes. Direct SQL inserts can bypass this check.
Allow enough space in `max_allowed_packet` for serialized documents and
query parameters. An update may send the same ID several times.

For a legacy collection with the previous 255-character ID column, the
first large-ID insert can require `ALTER TABLE` privileges and a table
rebuild. Perform that first insert outside a transaction. The schema
change commits separately and can remain even if the insert fails. The same
`ALTER TABLE` rebuilds FerretDB compound indexes that reference the
full legacy ID column. It preserves field order, sort directions and
prefix lengths on other fields. A unique compound index containing
`_id` remains unique because FerretDB enforces uniqueness of the full
ID. Its SQL prefix index allows distinct IDs with a common prefix.

If an unmanaged B-tree indexes the full legacy ID column, the upgrade
stops before changing the table. Review that index with your database
administrator and migrate it to an explicit ID prefix before retrying.
A unique prefix can reject distinct IDs. Test on a copy first.

Before converting an older partial index, check `listIndexes` for the
expected `partialFilterExpression`. Earlier versions could omit this
option on ordinary B-trees. Recreate affected indexes with the intended
filter. Recreate older binary-enforced indexes to apply locale rules.

Shared SQL storage supports this workflow for ordinary, sparse and partial
B-tree indexes with supported collations, including compound and multikey
keys. The local suite exercises Turso and DuckDB. Other shared
SQL dialects still need live verification.

On shared SQL, preparing an ordinary unfiltered index replaces its scalar lookup
entries with complete BSON tuples under the collection write lock.
Queries may scan more documents during preparation. After conversion,
new and updated rows also store leading-field lookup keys. Older rows
remain candidates until rewritten. Canceling preparation restores any
previous scalar lookups. Allow time
for a collection scan during preparation and cancellation. Upgrade all
writers before preparing an index so they enforce the new key format.

```javascript
db.accounts.createIndex({ tenant: 1, email: 1 }, { name: "tenant_email" })
db.runCommand({
  collMod: "accounts",
  index: { name: "tenant_email", prepareUnique: true }
})
db.runCommand({
  collMod: "accounts",
  index: { name: "tenant_email", unique: true },
  dryRun: true
})
```

Send `prepareUnique` separately from any other modification. On SQLite and native PostgreSQL, an
[expanded change stream](../aggregation-operations/aggregation-stages.md)
reports preparation and finalization as `modify` events.

Preparation rejects new conflicting keys with error 11000. You can still
update unrelated fields on existing duplicates. If the check returns
`CannotConvertIndexToUnique` (359), inspect each `violations[].ids` group,
correct the conflicting records and repeat the check. Reports group
conflicts in index key order. SQLite, native PostgreSQL, MySQL, MariaDB and shared SQL
list IDs within each group in record order.

Native PostgreSQL, MySQL, MariaDB and shared SQL sort candidate keys and IDs in memory up to an estimated
8 MiB. Larger checks use a temporary SQLite file on the FerretDB host,
including during dry runs. Allow space in the system temporary directory
for the candidate keys, IDs and sorting overhead. FerretDB removes the
file when the check finishes or is canceled.

These backends count BSON `_id` elements
toward an 8 MiB report limit. If the error says “Too many conflicting
documents”, the last group may be incomplete. The report includes the
first ID even if it alone exceeds the limit. A single ID in a group still
indicates a conflict. Resolve the visible conflicts and rerun the check
until it succeeds.

After the check succeeds, finalize the conversion in a separate command.

```javascript
db.runCommand({ collMod: "accounts", index: { name: "tenant_email", unique: true } })
```

To cancel before finalization, use `prepareUnique: false`. After conversion,
`unique: false` is invalid. On SQLite, preparation, cancellation and finalization
reset the index usage counter. Repeating the same setting or checking with
`dryRun: true` leaves the counter unchanged. SQLite maintains an additional
table of BSON keys for the lifetime of the constraint.

#### Collection commands

| Command                           | Argument / Option              | Property                  | Status | Comments                                                  |
| --------------------------------- | ------------------------------ | ------------------------- | ------ | --------------------------------------------------------- |
| `cloneCollectionAsCapped`         |                                |                           | ❌     |                                                           |
|                                   | `toCollection`                 |                           | ⚠️     |                                                           |
|                                   | `size`                         |                           | ⚠️     |                                                           |
|                                   | `writeConcern`                 |                           | ⚠️     |                                                           |
|                                   | `comment`                      |                           | ⚠️     |                                                           |
| `collMod`                         |                                |                           | ⚠️     | SQLite supports [time-series retention](../time-series.md#change-retention). SQLite, native PostgreSQL, MySQL, and the shared SQL backend support `index.expireAfterSeconds` on ordinary collections. Select an existing single-field B-tree index by name or key pattern to convert it to TTL or change its expiration. Partial filters continue to apply. The MySQL backend's TTL edits were verified on MySQL 8.4.13 and MariaDB 12.3.4. The command resets the index's `$indexStats` counters where supported. The shared SQL path was verified through the MongoDB endpoint on Turso and DuckDB. The `_id` index is excluded. Use the top-level `expireAfterSeconds` option for time-series collection retention. |
|                                   | `writeConcern`                 |                           | 🟡     | See [catalog write concern](#catalog-write-concern) |
|                                   | `index`                        |                           | ⚠️     |                                                           |
|                                   |                                | `keyPattern`              | ⚠️     |                                                           |
|                                   |                                | `name`                    | ⚠️     |                                                           |
|                                   |                                | `expireAfterSeconds`      | ⚠️     |                                                           |
|                                   |                                | `hidden`                  | ⚠️     | SAP HANA DocStore supports logical text and hash index visibility (live verification pending). Ordinary collections on SQLite, native PostgreSQL, MySQL (tested on MySQL 8.4.13 and MariaDB 13.1.2) and shared SQL (tested on Turso and DuckDB). For example, `db.runCommand({collMod: "items", index: {name: "sku_1", hidden: true}})`. Use `hidden: false` to restore visibility. A change returns `hidden_old` and `hidden_new` and resets that index’s `$indexStats` on SQLite, native PostgreSQL and instrumented MySQL. PostgreSQL uses the last published scan count as its baseline. MySQL uses Performance Schema fetch counts, which can increase more than once per query. Shared SQL and HANA DocStore reset logical counters for affected indexes. Repeating the same visibility alone preserves existing counters and omits both fields. The `_id` index cannot be hidden. |
|                                   |                                | `prepareUnique`           | ⚠️     | [Stage or cancel uniqueness on SQLite, native PostgreSQL, MySQL, MariaDB and shared SQL](#convert-an-existing-index-to-unique). |
|                                   |                                | `unique`                  | ⚠️     | Finalize a prepared SQLite, native PostgreSQL, MySQL, MariaDB or shared SQL index with `true`. |
|                                   | `dryRun`                       |                           | ⚠️     | Check a prepared SQLite, native PostgreSQL, MySQL, MariaDB or shared SQL index for duplicates with `index.unique: true`. Also checks [legacy shared SQL unique indexes](#upgrading-shared-sql-scalar-unique-indexes). |
|                                   | `validator`                    |                           | ⚠️     | Supported query predicates on ordinary collections        |
|                                   | `validationLevel`              |                           | ⚠️     | strict, moderate or off                                   |
|                                   | `validationAction`             |                           | ⚠️     | error or warn                                             |
|                                   | `viewOn` (Views)               |                           | ⚠️     |                                                           |
|                                   | `pipeline` (Views)             |                           | ⚠️     |                                                           |
|                                   | `cappedSize`                   |                           | ⚠️     |                                                           |
|                                   | `cappedMax`                    |                           | ⚠️     |                                                           |
|                                   | `changeStreamPreAndPostImages` |                           | ⚠️     |                                                           |
| `compact`                         |                                |                           | ✅     |                                                           |
|                                   | `force`                        |                           | ✅     |                                                           |
|                                   | `comment`                      |                           | ⚠️     |                                                           |
| `compactStructuredEncryptionData` |                                |                           | ❌     |                                                           |
|                                   | `compactionTokens`             |                           | ⚠️     |                                                           |
| `convertToCapped`                 |                                |                           | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/3457) |
|                                   | `size`                         |                           | ⚠️     |                                                           |
|                                   | `writeConcern`                 |                           | ⚠️     |                                                           |
|                                   | `comment`                      |                           | ⚠️     |                                                           |
| `create`                          |                                |                           | ✅     |                                                           |
|                                   | `capped`                       |                           | ✅️    |                                                           |
|                                   | `timeseries`                   |                           | ⚠️     | [SQLite support](../time-series.md)                      |
|                                   |                                | `timeField`               | ⚠️     | SQLite                                                   |
|                                   |                                | `metaField`               | ⚠️     | SQLite                                                   |
|                                   |                                | `granularity`             | ⚠️     | SQLite                                                   |
|                                   |                                | `bucketMaxSpanSeconds`    | ⚠️     | SQLite option metadata                                   |
|                                   |                                | `bucketRoundingSeconds`   | ⚠️     | SQLite option metadata                                   |
|                                   | `expireAfterSeconds`           |                           | ⚠️     | [SQLite time-series retention](../time-series.md)        |
|                                   | `clusteredIndex`               |                           | ⚠️     |                                                           |
|                                   | `changeStreamPreAndPostImages` |                           | ⚠️     |                                                           |
|                                   | `autoIndexId`                  |                           | ⚠️     | [Issue](https://github.com/FerretDB/FerretDB/issues/3922) |
|                                   | `size`                         |                           | ✅️    |                                                           |
|                                   | `max`                          |                           | ✅     |                                                           |
|                                   | `storageEngine`                |                           | ⚠️     | Ignored                                                   |
|                                   | `validator`                    |                           | ⚠️     | Supported query predicates on ordinary collections        |
|                                   | `validationLevel`              |                           | ⚠️     | strict, moderate or off                                   |
|                                   | `validationAction`             |                           | ⚠️     | error or warn                                             |
|                                   | `indexOptionDefaults`          |                           | ⚠️     | Ignored                                                   |
|                                   | `viewOn`                       |                           | ⚠️     | Unimplemented                                             |
|                                   | `pipeline`                     |                           | ⚠️     | Unimplemented                                             |
|                                   | `collation`                    |                           | 🟡     | Supports binary collation with `locale: "simple"`.                                             |
|                                   | `writeConcern`                 |                           | 🟡     | See [catalog write concern](#catalog-write-concern) |
|                                   | `encryptedFields`              |                           | ⚠️     |                                                           |
|                                   | `comment`                      |                           | ⚠️     | Ignored                                                   |
| `createSearchIndexes` | | | ⚠️ | Local [text](../text-search.md) and [vector](../vector-search.md) definitions. |
| `updateSearchIndex` | | | ⚠️ | Local [text](../text-search.md) and [vector](../vector-search.md) definitions. |
| `dropSearchIndex` | | | ⚠️ | Local [text](../text-search.md) and [vector](../vector-search.md) definitions. |
| `createIndexes`                   |                                |                           | ✅     | Ordinary SQLite, PostgreSQL, MySQL, and MariaDB B-tree indexes reject numeric path components that match both an array position and a field in one of the array’s child documents. Ordinary compound indexes also reject keys that would expand two separate arrays in one document. Shared SQL backends apply the same checks to ordinary indexes. Both checks run during index creation, inserts, and updates. SQLite also supports ordinary sparse B-tree indexes without collation or expiration. Unique sparse indexes reject duplicate BSON keys across documents during index creation, inserts, and updates. Repeated keys within one document are allowed. Named and key-pattern `find` hints restrict the scan to documents with at least one indexed field, including explicit nulls. Unhinted queries on SQLite and shared SQL storage can use sparse indexes when predicates guarantee at least one indexed field for every match. This covers top-level and dotted fields, including canonical array positions. Dotted equality, membership, range, positive regex, and existence checks also support sparse indexes on literal numeric field names with leading zeros when the predicate guarantees an index entry. Supported predicates include equality and membership with non-null scalar, array, or document operands, non-null scalar range bounds, top-level `$ne: null`, and `$exists: true`. Each branch of a disjunction must guarantee membership. Native PostgreSQL supports ordinary sparse B-tree indexes with or without uniqueness, including compound and multikey indexes. FerretDB checks unique BSON keys when building the index and when writing through the MongoDB endpoint. The planner can use the indexes when the filter guarantees index membership. On MySQL and MariaDB, eligible sparse indexes use indexed root-field membership and exact BSON checks. Shared SQL storage prefers the eligible visible sparse index with the fewest fields, breaking ties by index name. Exact document ID lookups take precedence. Check `executionStats.indexesUsed` in `explain` for the selected sparse index. Shared SQL storage records a fingerprint for each distinct sparse key in the equality table. Unique checks compare the complete BSON keys of documents in matching buckets. Recreate sparse indexes created by versions that omitted the sparse option from the catalog. |
|                                   | `indexes`                      |                           | ✅     |                                                           |
|                                   |                                | `key`                     | ✅     |                                                           |
|                                   |                                | `name`                    | ✅️    |                                                           |
|                                   |                                | `unique`                  | ✅     | [Shared SQL key comparisons and upgrades](#unique-b-tree-indexes-on-shared-sql) |
|                                   |                                | `partialFilterExpression` | ⚠️     | [Partial uniqueness on SQLite, native PostgreSQL, MySQL, MariaDB and shared SQL](#partial-uniqueness-on-sqlite-native-postgresql-mysql-mariadb-and-shared-sql) |
|                                   |                                | `sparse`                  | ⚠️     | Ordinary keys without expiration on SQLite, native PostgreSQL, MySQL, MariaDB and shared SQL, including [collated uniqueness](#collated-uniqueness-on-sqlite-native-postgresql-mysql-mariadb-and-shared-sql). |
|                                   |                                | `expireAfterSeconds`      | ⚠️     | Ordinary single-field TTL cleanup checks BSON date index keys, including multikey, dotted, and positional paths, and honors partial filters. SQLite, native PostgreSQL, MySQL, and the shared SQL backend recheck the current index policy and document inside the deletion transaction. The shared SQL path was verified through the MongoDB endpoint on Turso and DuckDB. Native PostgreSQL and the MySQL backend persist TTL settings for newly created indexes. Cleanup was verified on MySQL 8.4.13 and MariaDB 12.3.4. Earlier versions discarded the TTL setting on those backends. Time-series TTL supports metadata-only partial filters on SQLite. |
|                                   |                                | `hidden`                  | ⚠️     | SQLite, native PostgreSQL, MySQL and shared SQL keep hidden indexes updated and enforce uniqueness. Queries cannot hint hidden indexes. MySQL excludes them with `IGNORE INDEX` while allowing other indexes. Native PostgreSQL can use visible indexes on unrelated fields for queries and explain. For example, hiding an index on `status` still allows an index on `tenant` to narrow a query on both fields. Predicates on hidden key fields and their array roots stay outside the base scan. A visible index sharing those fields may still require a collection scan. When a hidden index exists and FerretDB selects no visible index, SQLite falls back to a table scan. |
|                                   |                                | `storageEngine`           | ❌     | Unimplemented                                             |
|                                   |                                | `weights`                 | ❌     | Unimplemented                                             |
|                                   |                                | `default_language`        | ❌     | Unimplemented                                             |
|                                   |                                | `language_override`       | ❌     | Unimplemented                                             |
|                                   |                                | `textIndexVersion`        | ❌     | Unimplemented                                             |
|                                   |                                | `2dsphereIndexVersion`    | ❌     | Unimplemented                                             |
|                                   |                                | `bits`                    | ❌     | Unimplemented                                             |
|                                   |                                | `min`                     | ❌     | Unimplemented                                             |
|                                   |                                | `max`                     | ❌     | Unimplemented                                             |
|                                   |                                | `bucketSize`              | ❌     | Unimplemented                                             |
|                                   |                                | `collation`               | 🟡     | Validates collation and applies binary comparison for the simple locale. Locale-specific options participate in index conflict checks. SQLite, native PostgreSQL, MySQL, MariaDB and shared SQL support [collated uniqueness](#collated-uniqueness-on-sqlite-native-postgresql-mysql-mariadb-and-shared-sql). Text, 2d, and default _id indexes require binary collation.                                             |
|                                   |                                | `wildcardProjection`      | ❌     | Unimplemented                                             |
|                                   | `writeConcern`                 |                           | 🟡     | See [catalog write concern](#catalog-write-concern) |
|                                   | `commitQuorum`                 |                           | ⚠️     |                                                           |
|                                   | `comment`                      |                           | ⚠️     |                                                           |
| `currentOp`                       |                                |                           | ✅     | Lists active operations visible to the caller in `inprog`.                  |
|                                   | `$ownOps`                      |                           | ⚠️     |                                                           |
|                                   | `$all`                         |                           | ⚠️     | Requires an array of literals and valid BSON regexes, or an array of `$elemMatch` conditions. Each condition can match a different array element. On dotted paths, literal and regex members are evaluated independently. A terminal array position is compared as one value. |
|                                   | `$bitsAllClear`, `$bitsAllSet`, `$bitsAnyClear`, `$bitsAnySet` | | ⚠️ | Supports binary values and masks as little-endian bit sequences with zero extension. Numeric fields use sign extension. Numeric masks must fit a non-negative signed 64-bit integer and individual positions must fit a non-negative signed 32-bit integer, including when written as Decimal128. |
|                                   | `comment`                      |                           | ⚠️     |                                                           |
| `drop`                            |                                |                           | ✅     |                                                           |
|                                   | `writeConcern`                 |                           | 🟡     | See [catalog write concern](#catalog-write-concern) |
|                                   | `comment`                      |                           | ⚠️     | Ignored                                                   |
| `dropDatabase`                    |                                |                           | ✅     |                                                           |
|                                   | `writeConcern`                 |                           | 🟡     | See [catalog write concern](#catalog-write-concern) |
|                                   | `comment`                      |                           | ⚠️     | Ignored                                                   |
| `dropConnections`                 |                                |                           | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1511) |
|                                   | `hostAndPort`                  |                           | ⚠️     |                                                           |
|                                   | `comment`                      |                           | ⚠️     |                                                           |
| `dropIndexes`                     |                                |                           | ✅     |                                                           |
|                                   | `index`                        |                           | ✅     |                                                           |
|                                   | `writeConcern`                 |                           | 🟡     | See [catalog write concern](#catalog-write-concern) |
|                                   | `comment`                      |                           | ⚠️     | Ignored                                                   |
| `filemd5`                         |                                |                           | ❌     |                                                           |
| `fsync`                           |                                |                           | ❌     |                                                           |
| `fsyncUnlock`                     |                                |                           | ❌     |                                                           |
|                                   | `lock`                         |                           | ⚠️     |                                                           |
|                                   | `comment`                      |                           | ⚠️     |                                                           |
| `getDefaultRWConcern`             |                                |                           | ✅     | Reports implicit local reads and single-backend write acknowledgement on `admin`. |
|                                   | `inMemory`                     |                           | ✅     | The defaults are fixed. |
|                                   | `comment`                      |                           | ⚠️     | Ignored                                                   |
| `getClusterParameter`             |                                |                           | ❌     |                                                           |
| `getParameter`                    |                                |                           | ❌     |                                                           |
|                                   | `comment`                      |                           | ⚠️     |                                                           |
| `killCursors`                     |                                |                           | ✅     |                                                           |
|                                   | `cursors`                      |                           | ✅     |                                                           |
|                                   | `comment`                      |                           | ⚠️     |                                                           |
| `killOp`                          |                                |                           | ⚠️     | Interrupts an active operation owned by the caller or covered by `killop`. See [Operation cancellation](#operation-cancellation). |
|                                   | `op`                           |                           | ⚠️     |                                                           |
|                                   | `comment`                      |                           | ⚠️     |                                                           |
| `listCollections`                 |                                |                           | ✅     |                                                           |
|                                   | `filter`                       |                           | ✅     |                                                           |
|                                   | `nameOnly`                     |                           | ✅     |                                                           |
|                                   | `authorizedCollections`        |                           | ⚠️     | Scoped names with `nameOnly: true` |
|                                   | `comment`                      |                           | ⚠️     |                                                           |
| `listDatabases`                   |                                |                           | ✅     |                                                           |
|                                   | `filter`                       |                           | ✅     |                                                           |
|                                   | `nameOnly`                     |                           | ✅     |                                                           |
|                                   | `authorizedDatabases`          |                           | ⚠️     | Uses local database and collection grants |
|                                   | `comment`                      |                           | ⚠️     | Ignored                                                   |
| `listIndexes`                     |                                |                           | ✅     | Reports effective locale options and omits binary collation. |
|                                   | `cursor.batchSize`             |                           | ⚠️     | Ignored                                                   |
|                                   | `comment`                      |                           | ⚠️     | Ignored                                                   |
| `logRotate`                       |                                |                           | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1959) |
|                                   | `<target>`                     |                           | ⚠️     |                                                           |
|                                   | `comment`                      |                           | ⚠️     |                                                           |
| `reIndex`                         |                                |                           | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1516) |
| `renameCollection`                |                                |                           | ✅     |                                                           |
|                                   | `to`                           |                           | ✅     | [Issue](https://github.com/FerretDB/FerretDB/issues/2563) |
|                                   | `dropTarget`                   |                           | ⚠️     | SQLite, PostgreSQL, MySQL, MariaDB and shared SQL backends support atomic namespace replacement within the same database. The source indexes replace the destination indexes. The MySQL backend cleans up detached tables after commit and retries pending cleanup on restart. |
|                                   | `writeConcern`                 |                           | 🟡     | See [catalog write concern](#catalog-write-concern) |
|                                   | `comment`                      |                           | ⚠️     | Ignored                                                   |
| `rotateCertificates`              |                                |                           | ❌     |                                                           |
| `setFeatureCompatibilityVersion`  |                                |                           | ❌     |                                                           |
| `setIndexCommitQuorum`            |                                |                           | ❌     |                                                           |
|                                   | `setIndexCommitQuorum`         |                           | ⚠️     |                                                           |
|                                   | `indexNames`                   |                           | ⚠️     |                                                           |
|                                   | `commitQuorum`                 |                           | ⚠️     |                                                           |
|                                   | `comment`                      |                           | ⚠️     |                                                           |
| `setParameter`                    |                                |                           | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1518) |
| `setDefaultRWConcern`             |                                |                           | ❌     |                                                           |
|                                   | `defaultReadConcern`           |                           | ⚠️     |                                                           |
|                                   | `defaultWriteConcern`          |                           | ⚠️     |                                                           |
|                                   | `writeConcern`                 |                           | ⚠️     |                                                           |
|                                   | `comment`                      |                           | ⚠️     |                                                           |
| `shutdown`                        |                                |                           | ❌     | [Issue](https://github.com/FerretDB/FerretDB/issues/1519) |
|                                   | `force`                        |                           | ⚠️     |                                                           |
|                                   | `timeoutSecs`                  |                           | ⚠️     |                                                           |
|                                   | `comment`                      |                           | ⚠️     |                                                           |

### Operation cancellation

Local SCRAM accounts can inspect their own operations with `$currentOp`
and interrupt them with `killOp`. For the legacy command, use
`db.adminCommand({ currentOp: 1, $ownOps: true })`.

<a id="diagnostic-role-actions"></a>

FerretDB supports these parts of [MongoDB’s built-in roles](https://www.mongodb.com/docs/manual/reference/built-in-roles/) on `admin`.

| Role | Supported actions | Cross-user access |
| --- | --- | --- |
| `clusterManager` | `getDefaultRWConcern`, `listSessions`, `replSetGetConfig`, `replSetGetStatus` | Inspect sessions, default concerns and replica set state. |
| `clusterMonitor` | All supported `clusterManager` actions plus `getCmdLineOpts`, `getLog`, `getParameter`, `hostInfo`, `inprog`, `listDatabases`, `serverStatus`, `collStats`, `dbStats`, `indexStats` | Inspect operations, server diagnostics, database names and application database statistics. |
| `hostManager` | `killAnyCursor`, `killAnySession`, `killop` | Close cursors, end sessions and interrupt operations. |
| `clusterAdmin` | All supported `clusterMonitor` and `hostManager` actions | Inspect and interrupt operations, close cursors and end sessions. |

**Upgrade note** — Existing `clusterMonitor` and `clusterAdmin` grants
allow `dbStats`, `collStats`, `$collStats` and `$indexStats` across
application databases, in addition to server diagnostics and filtered logs.
These grants can reveal collection names, sizes and index usage.
They do not grant ordinary document reads or `$listSearchIndexes` access. Existing `hostManager` and `clusterAdmin`
grants now allow closing other users' cursors and ending their sessions.
Review assignments before upgrading.
Use `connectionStatus` with `showPrivileges: true` to check the combined
actions on the current connection.

Grant only the actions needed. For example, use `clusterMonitor` for
read-only diagnostics. To combine diagnostics with operation cancellation
and cross-user session termination, the setup user can run the following
command.

```javascript
db.getSiblingDB("reports").runCommand({
  grantRolesToUser: "operator",
  roles: [{ role: "clusterAdmin", db: "admin" }]
})
```

These four local roles grant no application data access. FerretDB
implements only the listed actions of `clusterAdmin`. User management
still requires the setup account. Run [`getLog`](../configuration/observability.md#logging)
on `admin` to list log names, inspect startup warnings or read filtered
global events. Revoking the last monitoring grant removes access on the
next command, including on an existing connection.

The legacy `currentOp` command lists all users for a monitor unless
`$ownOps: true` is set. The aggregation stage defaults to the caller.
For example, a monitor can inspect active operations across users with
the following pipeline.

```javascript
db.getSiblingDB("admin").aggregate([
  { $currentOp: { allUsers: true, idleSessions: false } },
  { $match: { active: true } },
  { $project: { opid: 1, ns: 1, secs_running: 1 } }
])
```

The same `allUsers` selection applies to requested idle connections,
cursors and transactions. Revoking the monitor grant blocks subsequent
batches of a cross-user listing. Monitoring does not transfer cursor
ownership or permission to interrupt other users.

Run `$currentOp` on `admin` to find the `opid` of an active operation.
Use that ID with `killOp` on the same server. For example, in mongosh,
replace `123` with the ID you selected.

```javascript
const admin = db.getSiblingDB("admin")
admin.aggregate([{ $currentOp: {} }, { $match: { active: true } }]).toArray()
admin.runCommand({ killOp: 1, op: 123 })
```

Local operations check for cancellation at several points.

- **Preparation and explain** cover command `let`, system variables including
  `$$USER_ROLES`, constant folding, cached set sorting, constant array
  indexing for `$in` and `$indexOfArray`, `$bucket` boundaries and defaults, `$bucketAuto` initializer arguments
  and `$accumulator` function sources. Both planner and execution reports can
  stop while expanding nested `$unionWith` and `$documents` stages.
- **Pipeline execution** covers scans, sorting, correlated `$lookup` bindings,
  `$merge` source variables, recursive `$redact` decisions, custom `$scoreFusion`
  expressions and local `$expr` filters. Group, bucket and window accumulators
  check nested operands, ranking, duplicate scans, object merging, numeric
  reductions and percentiles. Window checks include partition keys, shifts,
  frames, calculus, scaling and statistics.
- **Expressions** include nested arithmetic, date, field, hash, vector similarity,
  array and set operations. Examples include `$map`, `$filter`, `$reduce`,
  `$sortArray`, `$range`, `$zip`, `$indexOfArray`, `$slice`, `$reverseArray`,
  `$setUnion`, `$setIntersection`, `$setDifference`, `$setEquals` and `$setIsSubset`.
  String checks cover case conversion, comparison, trimming, substring
  extraction, search, splitting and replacement.
- **JavaScript and regex** cover local `$where`, supported `$function` and
  `$accumulator` callbacks, regex filters, `$regexMatch`, `$regexFind` and
  `$regexFindAll`. PCRE2 may finish a match before detecting cancellation
  if it skips callouts or the pattern compiles only without them.

## Diagnostic commands

| Command              | Argument               | Status | Comments                         |
| -------------------- | ---------------------- | ------ | -------------------------------- |
| `buildInfo`          |                        | ✅     | Basic command is fully supported |
| `collStats`          |                        | ✅     | Basic command is fully supported |
|                      | `collStats`            | ✅     |                                  |
|                      | `scale`                | ✅     | Fractions truncate toward zero; oversized positive scales saturate at the maximum 32-bit integer |
|                      | `maxSize` (result)     | ✅     | Scaled capped collection limit, as BSON int32 or int64 |
| `connPoolStats`      |                        | ❌     | Unimplemented                    |
| `connectionStatus`   |                        | ✅     | Basic command is fully supported |
|                      | `showPrivileges`       | ⚠️     | Local and cross-database data grants   |
| `dataSize`           |                        | ✅     | Basic command is fully supported |
|                      | `keyPattern`           | ⚠️     | Unimplemented                    |
|                      | `min`                  | ⚠️     | Unimplemented                    |
|                      | `max`                  | ⚠️     | Unimplemented                    |
|                      | `estimate`             | ⚠️     | Ignored                          |
| `dbHash`             |                        | ❌     | Unimplemented                    |
|                      | `collection`           | ⚠️     |                                  |
| `dbStats`            |                        | ✅     | Basic command is fully supported |
|                      | `scale`                | ✅     | MongoDB 8.3 rules: truncate fractions and require a factor between 1 and 2^50 |
|                      | `freeStorage`          | ⚠️     | Unimplemented                    |
| `driverOIDTest`      |                        | ⚠️     | Unimplemented                    |
| `explain`            |                        | 🟡     | Returns planner information. For `count` and `distinct`, the planner uses the nested command's `query` filter. Execution modes report summary statistics for `find`, `count`, `distinct`, single-operation `delete` and `update`, `findAndModify`, and read-only aggregation, including collectionless pipelines with `aggregate: 1`. |
|                      | `verbosity`            | 🟡     | Validates `queryPlanner`, `executionStats`, and `allPlansExecution`. `queryPlanner` returns the plan. The other modes report returned documents and elapsed time for `find`. For `count` they report elapsed time, `nCounted`, and `nSkipped`. For `distinct`, `nReturned` counts the matching documents consumed by the distinct stage before values are deduplicated. `find`, `count`, and `distinct` also report `nCandidatesRead`, the number of documents delivered by the backend after pushdown and before residual filtering, skips, limits, or deduplication in FerretDB. The fast count path reports zero candidates because it reads a scalar count. SQLite, PostgreSQL, and MySQL report `indexesUsed` for document queries whose SQL plan was inspected, using registered index names and including index reads that return no candidates. Read-only collection aggregation reports success, final output count, and elapsed time. Include `cursor: {}` in the nested `aggregate` command. For a database-level aggregation starting with `$documents`, explain displays the logical `$queue`, `$project`, `$unwind`, and `$replaceRoot` source stages followed by the remaining stages. Inline `$unionWith` sources show the same logical expansion, including for skipped branches. Inline `$lookup` sources retain the submitted `$documents` stage. FerretDB reports a pipeline-wide execution summary and assigns inline source evaluation time to the projection. Read-only execution modes also report each submitted stage's output count and elapsed-time estimate. Counts include only documents consumed downstream by the executed pipeline. Each `$facet` branch and `$unionWith` subpipeline shows its own stage counts and time estimates. FerretDB includes per-stage statistics inside submitted `$lookup` subpipelines, summed across invocations for the outer documents consumed. For a full-source `$lookup`, `totalDocsExamined` counts the foreign documents loaded by the lookup. Simple equality joins on a top-level foreign field can push down a single batch of up to 256 distinct string, Boolean, or ObjectID keys, reporting `nCandidatesRead` and any available `indexesUsed`. Numeric equality joins batch BSON integers, doubles and Decimal128 keys using exact numeric values. Large integers retain all 64 bits. When an equal double has a different JSON spelling, both representations qualify for the BSON check. Decimal128 keys without an exact binary equivalent still match equal decimals with other scales. For example, `2`, `NumberLong("2")` and `NumberDecimal("2.00")` share one key. The BSON comparison checks all candidates, including arrays and encoded decimals. Local arrays and dotted paths contribute individual keys to the batch. If any key is unsupported or the batch exceeds the limit, the join falls back to a full read unless another eligible predicate applies. Equality lookups with a subpipeline can narrow each array read and reuse foreign candidates for up to 256 distinct string, Boolean, or ObjectID keys while evaluating the correlated subpipeline per outer document. A leading literal or correlated `$expr` equality match on a top-level foreign field can also use indexed reads. A leading `$match` with a single literal `$in` accepts 1–256 strings, Booleans, or ObjectIDs for this optimization. A leading single-field `$match` can also narrow reads for a literal numeric range, such as `{ price: { $gte: 2, $lt: 3 } }`. Use `$gt`, `$gte`, `$lt` or `$lte` with finite double or integer bounds. This optimization skips dotted fields, the special `ts` field and `$expr` comparisons. Array elements may satisfy different bounds. For correlated ranges, a leading `$match` such as `{ $expr: { $gte: ["$stock", "$$requested"] } }` can narrow integer, finite double and Decimal128 candidates on SQLite, PostgreSQL, MySQL and MariaDB. Use a single top-level field and a numeric variable in either order with `$gt`, `$gte`, `$lt` or `$lte`. The bound’s ceiling must fit a signed 64-bit integer. Bounds with the same integer condition can share one read. These backends widen the double interval to cover all bounds sharing a read. For example, `$gt` with 2.25 and 2.75 can share candidates but only the first comparison accepts 2.5. BSON type order also rules out strings and arrays below a numeric bound, or nulls above it. For Decimal128, the backend compares the original hexadecimal encoding against excluded ranges for each exponent from −34 through 18. It also checks sign and groups very small magnitudes where the integer bound permits. Unresolved encodings, extreme exponents, ties, missing fields and nonfinite values can reach the BSON evaluator. No storage migration is needed. Shared SQL storage can also narrow reads by BSON type and numeric value when an ordinary index starts with the foreign field. For example, create `{ stock: 1 }` on the foreign collection. Arrays, missing fields, and older entries without whole-value markers remain candidates. Rewriting a document or rebuilding its index adds the marker for eligible fields. The range includes adjacent numeric buckets to preserve fractional comparisons across shared reads. The SQL planner decides whether to seek or scan. FerretDB still evaluates the original pipeline for each outer document. A dotted `$lookup.as` path writes into nested documents, preserving sibling fields and replacing non-document parents. Equality joins treat missing local and foreign keys as null. Empty local arrays contribute no keys, and an entirely empty local key list uses null. In a dotted foreign path through an array, a document branch with a missing field contributes null. Intermediate empty arrays and scalar array elements contribute no keys. A nested array key on the local side can match a whole foreign array or an immediate array element by BSON value. Simple and pipeline-form equality joins traverse arrays of embedded documents along dotted local and foreign paths. Numeric local path segments use canonical array positions. Numeric foreign segments also match field names in documents within the array, and these joins read the full foreign source. An array selected directly by a terminal position is compared as a whole value. A scalar selected by an intermediate position contributes no key. SQLite, PostgreSQL, MySQL, MariaDB and shared SQL storage can narrow eligible dotted foreign equality joins and leading matches. For example, with `foreignField: "meta.parts.code"`, PostgreSQL and MySQL-family backends keep rows where either `meta` or `meta.parts` is an array. SQLite also keeps unresolved paths. Shared SQL storage uses eligible ordinary indexes on the dotted field. Legacy HANA DocStore binds string and ObjectId values for dotted equality and `$in` reads. It retains all numeric types for numeric keys, both Boolean values for Boolean keys, arrays and unresolved paths for the final comparison in Go. Unsupported paths fall back to a full read. Live DocStore verification is pending. Numeric path components, nonbinary collation and unsupported comparisons can require a full read. The original match still applies its own array and comparison semantics. It counts the prefetch once even for repeated correlated invocations or empty outer input. `collectionScans` is one for an existing foreign collection, including an empty one, and zero for a missing collection or inline source. The unfiltered prefetch reports zero `totalKeysExamined` and an empty `indexesUsed` list. `$unionWith` yields upstream documents first and starts the subpipeline only when downstream requests more. Explain leaves an unstarted subpipeline without stage execution counts. A skipped branch leaves its scoped foreign source and nested lookup collections unopened. Nested lookups prefetch their sources when the union branch starts. For terminal `$out` and `$merge`, execution modes measure the read pipeline and report zero returned documents for the write stage. Explain validates destination fields, `$out.timeseries` field types and ranges, merge keys, mode combinations, and stage syntax and variable scope in `whenMatched` pipelines, including nested `$lookup`, `$facet`, and `$unionWith` pipelines. Explicit `$merge.on` keys require a matching unique destination index, with the default `_id` key allowed for a new destination. The index check treats implicit and explicit locale defaults as equivalent. Explain validates MongoDB 8.0 collation locale IDs, option types and values, and combinations of strength, case options, and backwards comparisons before choosing a destination index. It checks the collation version against the MongoDB 8.0 ICU version. Single-operation write explains report `nWouldDelete` for `delete` or `nMatched`, `nWouldModify`, and `nWouldUpsert` for `update`. `findAndModify` reports the corresponding delete or update counters and whether it would return a document. As in MongoDB, `nWouldModify` includes matched no-ops. Change streams receive planner information. All aggregation explain modes validate command-level `let` constants, including for collectionless pipelines. Planner-only aggregation explain also checks for single-field stages with recognized names, validates stage variable references in their lexical scopes, and reports errors from folding deterministic expressions before reporting the plan. All aggregation explain modes check arguments to `$addFields`, `$count`, `$facet`, `$group`, `$limit`, `$lookup`, `$match`, `$project`, `$replaceRoot`, `$sample`, `$set`, `$setWindowFields`, `$skip`, `$sort`, `$unionWith`, `$unset`, and `$unwind`, including in nested lookup, facet, and union pipelines. For `$lookup` and `$unionWith`, a `$documents` source must be the first stage and requires omitting the collection option. Repeating `$documents` is invalid. An explicit empty collection name is invalid. `$lookup` rejects unknown options and requires a nonempty `as` field. When a pipeline-form lookup supplies either equality field, it must supply both `localField` and `foreignField` as nonempty strings. Explain rejects `$out` and `$merge` in `$lookup` and `$unionWith` subpipelines, including pipelines with inline `$documents` sources. `$geoNear` must be first in a top-level or `$unionWith` pipeline, including when a pipeline starts with `$documents`. Planner-only explain validates `$geoNear` options and checks eligible geospatial indexes after resolving command constants, both at the top level and in collection-backed `$unionWith` branches. During aggregation and execution-statistics explain, a `$unionWith` branch binds its geospatial indexes only when it starts. Correlated foreign pipelines read index metadata when their `$geoNear` runs, so a branch reached in a later cursor batch can see a newly created index. An explicit `key` selects the indexed field. Top-level `$geoNear` honors index-name and key-pattern hints. Use `key` to resolve ambiguity before applying the hint. Partial geospatial indexes count when resolving an implicit field. To use one, the `$geoNear.query` filter must satisfy the index filter. A following `$match` does not satisfy it. A partial index with a non-simple collation remains eligible for a simple-collation query when the implied partial filter does not compare strings. String aliases in `$type` tests do not require matching collations. Equivalent `$type` predicates can use numeric codes or list their aliases in a different order. Partial-index range checks compare finite Decimal128 bounds at full precision, including against integer and double bounds. They also order positive and negative infinity for both double and Decimal128 bounds. Boolean and binary bounds use their BSON ordering within the same type. Equality and inclusive NaN bounds can satisfy equivalent NaN partial filters across both numeric representations. A `$natural` hint cannot satisfy a `$geoNear` query. When a field has both `2d` and `2dsphere` indexes, coordinate constraints come from the selected index. An origin outside the selected `2d` index bounds fails during execution with error 16433. Planner-only explain can still return a plan. Legacy coordinate pairs require a truthy `spherical` value to use `2dsphere`. `$geoNear` treats zero and null as false and nonzero numbers and strings as true. `includeLocs` and `distanceField` require nonempty string paths and follow aggregation output field-path validation. Nested writes preserve document siblings and replace non-document parents. `includeLocs` is written after `distanceField`. `key` requires a string, `query` requires a document, and `near` requires a coordinate array or point document. Finite Decimal128 origin coordinates are accepted and converted to doubles for distance calculations. Stored `2d` and `2dsphere` point keys also accept finite Decimal128 coordinates. `includeLocs` preserves their BSON types. GeoJSON points and stored legacy arrays and documents use their first two values as coordinates. `includeLocs` preserves the full stored point, including trailing values. For a `MultiPoint`, it returns the entire geometry. The distance is measured to the nearest member. Distance bounds and multipliers accept Decimal128 and positive infinity. A minimum distance greater than the maximum returns no results. In a `$lookup` pipeline, a misplaced `$geoNear` reports an error when the foreign pipeline runs for an outer document. Backend scan counters and candidate-plan statistics are pending. |
|                      | `maxTimeMS`            | ✅     | Bounds planning and execution for the outer explain command. Use zero for no deadline. |
|                      | `comment`              | ⚠️     | Unimplemented                    |
| `features`           |                        | ❌     | Unimplemented                    |
| `getCmdLineOpts`     |                        | ✅     | Basic command is fully supported |
| `getLog`             |                        | ✅     | Supports `*`, `startupWarnings` and `global`. Local monitoring roles receive [filtered global messages](../configuration/observability.md#logging). |
| `hostInfo`           |                        | ✅     | Basic command is fully supported |
| `_isSelf`            |                        | ❌     | Unimplemented                    |
| `listCommands`       |                        | ✅     | Basic command is fully supported |
| `lockInfo`           |                        | ❌     | Unimplemented                    |
| `netstat`            |                        | ❌     | Unimplemented                    |
| `ping`               |                        | ✅     | Basic command is fully supported |
| `profile`            |                        | ⚠️     | [Levels, sampling, result statistics and filters](../configuration/observability.md#database-profiling) for collection operations outside explicit transactions. |
|                      | `slowms`               | ⚠️     |                                  |
|                      | `sampleRate`           | ⚠️     |                                  |
|                      | `filter`               | ⚠️     |                                  |
| `serverStatus`       |                        | ✅     | Basic command is fully supported |
| `shardConnPoolStats` |                        | ❌     | Unimplemented                    |
| `throttle`           |                        | ✅     | FerretDB v1 extension (see below)|
|                      | `slowDownMs`           | ✅     | Pause per command, 0–1000, def 5 |
|                      | `durationMs`           | ✅     | Window length, 0–300000, def 2000|
| `top`                |                        | ❌     | Unimplemented                    |
| `validate`           |                        | ✅     | Basic command is fully supported |
|                      | `full`                 | ⚠️     |                                  |
|                      | `repair`               | ⚠️     |                                  |
|                      | `metadata`             | ⚠️     |                                  |
|                      | `checkBSONConformance` | ⚠️     |                                  |
| `validateDBMetadata` |                        | ❌     | Unimplemented                    |
|                      | `apiParameters`        | ⚠️     |                                  |
|                      | `db`                   | ⚠️     |                                  |
|                      | `collections`          | ⚠️     |                                  |
| `whatsmyuri`         |                        | ✅     | Basic command is fully supported |

## FerretDB v1 extension commands

These commands are specific to this FerretDB v1 (SQLite) build and are not part of
the MongoDB command set.

### `throttle`

A self-throttle for host-CPU pressure. A client that shares the host with FerretDB
can call `throttle` to (1) learn how busy FerretDB is and (2) ask it to slow down
when the host CPU is high (a client cannot pause FerretDB's internal work from the
outside). While the throttle is active, every command sleeps `slowDownMs` before it
runs, which lowers FerretDB's CPU use and yields time to other software on the host.
The throttle **self-expires** after `durationMs`, so a crashed or disconnected client
can never leave FerretDB permanently slow. The throttle command itself and the cheap
health/handshake commands (`hello`/`isMaster`/`ping`) are never throttled.

A client can drive the loop by calling `throttle` repeatedly with an **increasing**
`slowDownMs` (e.g. doubling) while the host CPU stays high, and backing off once
enough CPU is free. `commandsProcessed` and `operationsSummary` let the client see
how busy FerretDB is and what it has been doing between calls.

**FerretDB also self-regulates.** A client that shares the host may be too starved of
CPU to measure the load or even send the request. So a background loop in FerretDB
samples the host's total CPU (from `/proc/stat`) every few seconds and, when it is too
high, adds its OWN increasing delay before each command until CPU returns below a
target — then backs off. The delay actually applied per command is the **max** of the
client-requested `slowDownMs` and FerretDB's self-regulated delay, so the two
cooperate and FerretDB never monopolizes the host even with no client. Self-regulation
is tunable with `FERRETDB_CPU_SELF_REGULATE` (default on), `FERRETDB_CPU_HIGH_PERCENT`,
`FERRETDB_CPU_TARGET_PERCENT`, `FERRETDB_CPU_SLOWDOWN_MS`, `FERRETDB_CPU_SLOWDOWN_MAX_MS`
and `FERRETDB_CPU_INTERVAL_MS`; it is a no-op where `/proc/stat` is unreadable.

Parameters (all optional):

| Field        | Type | Default | Range        | Meaning                                   |
| ------------ | ---- | ------- | ------------ | ----------------------------------------- |
| `slowDownMs` | int  | 5       | 0–1000       | Pause before each command while active    |
| `durationMs` | int  | 2000    | 0–300000     | How long the throttle stays active        |

Response fields:

| Field               | Meaning                                                        |
| ------------------- | -------------------------------------------------------------- |
| `commandsProcessed` | Running count of commands handled (an activity/"how busy" signal) |
| `operationsSummary` | The busiest commands so far, e.g. `find=12000, update=340, …`  |
| `throttled`         | Whether the client-requested throttle is currently active      |
| `slowDownMs`        | The client-requested pause (clamped) now in effect             |
| `durationMs`        | The requested window length                                    |
| `untilUnixNano`     | Deadline after which the client throttle self-expires          |
| `autoSlowDownMs`    | FerretDB's own self-regulated delay (independent of the client) |
| `hostCpuPercent`    | FerretDB's last measured host CPU%                             |

Example:

```js
db.runCommand({ throttle: 1, slowDownMs: 5, durationMs: 2000 })
// { ok: 1, commandsProcessed: 128374, throttled: true, slowDownMs: 5, ... }

db.runCommand({ throttle: 1, durationMs: 0 }) // resume full speed immediately
```
