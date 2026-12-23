---
sidebar_position: 3
description: Observability
---

# Observability

## Database profiling

With local SCRAM, use the setup account or an account with `dbAdmin`
on the application database or `dbAdminAnyDatabase` on `admin`.
A custom role with `enableProfiler` on `{ db: "reports", collection: "" }`
can run the `profile` commands below. Reading samples from `system.profile`
still requires the setup account or a database administration role.
Review those grants before upgrading. Profiling can reveal collection
names and activity patterns and adds a storage write for each sample.

```javascript
const reports = db.getSiblingDB("reports")
reports.runCommand({ profile: -1 })
reports.runCommand({ profile: 1, slowms: 100, sampleRate: 0.25 })
// Run the workload, then inspect the latest samples.
reports.getCollection("system.profile").find().sort({ $natural: -1 }).limit(10)
reports.runCommand({ profile: 0 })
```

The reply describes the previous settings. Level 0 disables profiling,
level 1 samples slow operations and level 2 captures every eligible
operation. Level -1 reports the settings. The level and filter belong
to the database. **Changing `slowms` or `sampleRate` affects all databases
on the server.** Defaults are 100 milliseconds and 1. Settings reset on
restart. Profile records remain in storage.

At level 1 a filter replaces the threshold and sampling rate. Level 2
ignores the filter. Disabling profiling preserves the filter until
explicitly cleared. A rejected filter leaves the previous settings intact.

```javascript
reports.runCommand({ profile: 1, filter: { op: "query", millis: { $gte: 50 } } })
reports.runCommand({ profile: 0, filter: "unset" })
```

To sample 10% of successful queries that examine more than ten
documents per returned result, compare the counters with `$expr`.
The positive `nreturned` condition excludes empty results.

```javascript
reports.runCommand({
  profile: 1,
  filter: {
    op: "query",
    errCode: { $exists: false },
    nreturned: { $gt: 0 },
    $expr: { $gt: ["$docsExamined", { $multiply: [10, "$nreturned"] }] },
    $sampleRate: 0.1
  }
})
// Run the workload, then disable profiling and remove the filter.
reports.runCommand({ profile: 0, filter: "unset" })
```

Filters accept equality, range, type, membership and array predicates,
including `$ne`, `$nin`, `$not`, `$exists`, `$size` and `$mod`. Combine them
with `$and`, `$or` and `$nor`. The filter operator `$sampleRate` accepts a
probability from 0 to 1 and applies only to this filter.

Use `$expr` for comparisons, Boolean logic, arithmetic, `$ifNull`,
`$isNumber`, `$type` and literals. Expressions see the redacted record.
Unknown top-level record fields return error 4910200. A known counter
can still be absent on individual operations. Persistent filters exclude JavaScript.

### Conditional profiler filters

Use `$switch` to apply different thresholds to reads and inserts. This
example captures reads that use two or more indexes and inserts of at
least 100 documents. The `$cond` guard prevents `$size` from running
when the plan has no `indexesUsed` array.

```javascript
reports.runCommand({
  profile: 1,
  filter: {
    $expr: {
      $switch: {
        branches: [
          {
            case: { $in: ["$op", ["query", "getmore"]] },
            then: {
              $cond: [
                { $isArray: "$indexesUsed" },
                { $gte: [{ $size: "$indexesUsed" }, 2] },
                false
              ]
            }
          },
          { case: { $eq: ["$op", "insert"] }, then: { $gte: ["$ninserted", 100] } }
        ],
        default: false
      }
    }
  }
})
// Run the workload, then disable profiling and remove the filter.
reports.runCommand({ profile: 0, filter: "unset" })
```

Both array and object forms of `$cond` work. FerretDB checks syntax and
field references in every branch before replacing the active filter.
It evaluates only the selected result. If evaluation fails for one
record, the profiler skips that record.

Other supported expressions include the following.

- Use `$first`, `$last`, `$arrayElemAt` and `$indexOfArray` for index lists.
- Use `$round`, `$trunc`, `$ceil` and `$floor` for numeric thresholds.
- Use `$concat`, `$strcasecmp`, `$toUpper` and `$toLower` for strings.
  Length, substring and search support bytes (`$strLenBytes`, `$substrBytes`,
  `$indexOfBytes`) and code points (`$strLenCP`, `$substrCP`, `$indexOfCP`).

### Dates, conversions and variables

To record large inserts outside business hours in Helsinki, extract the
local hour from the record timestamp. Convert the insert count to a long
and use zero when the operation has no insert count.

```javascript
reports.runCommand({
  profile: 1,
  filter: {
    $expr: {
      $let: {
        vars: {
          hour: { $hour: { date: "$$ROOT.ts", timezone: "Europe/Helsinki" } },
          count: { $convert: { input: "$$CURRENT.ninserted", to: "long", onNull: 0 } }
        },
        in: {
          $and: [
            { $gte: ["$$count", 100] },
            { $or: [{ $lt: ["$$hour", 8] }, { $gte: ["$$hour", 18] }] }
          ]
        }
      }
    }
  }
})
// Run the workload, then disable profiling and remove the filter.
reports.runCommand({ profile: 0, filter: "unset" })
```

- Date expressions include calendar and ISO week extraction, `$dateAdd`,
  `$dateSubtract`, `$dateDiff`, `$dateTrunc`, `$dateFromParts`, `$dateToParts`,
  `$dateFromString` and `$dateToString`.
- Use `$convert` with `onError` and `onNull` for fallback values. Shorthands
  include `$toBool`, `$toDate`, `$toDecimal`, `$toDouble`, `$toInt`, `$toLong`,
  `$toObjectId`, `$toString` and `$toUUID`.
- `$$ROOT` and `$$CURRENT` refer to the redacted record. Variables declared
  together in `$let.vars` can reference outer bindings. They become visible
  together in `in`. An undefined variable returns error 17276.
- `$map`, `$filter` and `$reduce` can process arrays such as `$indexesUsed`.
  Filters with these operators or `$let` share a 10 ms deadline per record
  with any regular expressions. A timeout skips the record.

### System variables in profiler filters

Use `$ts` or `$$ROOT.ts` for the timestamp of a recorded operation.
FerretDB follows the behavior observed on MongoDB 8.0.29 standalone
and single-node replica set deployments.

| Reference | Result when the filter evaluates it |
| --- | --- |
| `$$ROOT`, `$$CURRENT` | The redacted profiler document |
| `$$REMOVE`, `$$SEARCH_META` and their subfields | A missing value, so `$ifNull` can supply a fallback |
| `$$NOW`, `$$CLUSTER_TIME`, `$$USER_ROLES`, `$$JS_SCOPE` | The profiler skips this record. The original operation keeps its result. |

The profiler accepts all of these names when installing the filter.
An unavailable variable in an unselected `$cond` branch has no effect.
Evaluating `{ $ifNull: ["$$NOW", true] }` skips the record before the
fallback can run. Unknown variable names still fail at installation,
even in unused branches. These rules apply only to profiler filters.

### Regular expressions in profiler filters

To capture reads of collections whose names begin with `orders`, use
a case-insensitive pattern on the collection name in `command.find`.

```javascript
reports.runCommand({
  profile: 1,
  filter: {
    "command.find": { $regex: "^orders", $options: "i" },
    ns: { $not: /_archive$/ }
  }
})
// Run the workload, then disable profiling and remove the filter.
reports.runCommand({ profile: 0, filter: "unset" })
```

Use a BSON regex directly, a `$regex` predicate with optional `$options`,
or regex literals inside `$not`, `$in`, `$nin` and `$all`. FerretDB compiles
the patterns when installing the filter. An invalid pattern leaves the
previous filter in place.

A profiler filter can contain up to 32 pattern occurrences with 4096
bytes total across patterns and options. Repeated patterns count toward
both limits but share compiled code. Filters containing patterns have
a 10 ms deadline per record. Each PCRE2 match also has a match limit of
100,000, a depth limit of 256 and a 1 MiB heap limit. If a limit interrupts
a match, FerretDB skips the profile record. The original operation keeps
its result. These limits apply only to profiler filters.

### Profile retention

FerretDB creates a capped `system.profile` collection with a 1 MiB size
target and a 4096-document limit. Disable profiling before dropping it.
To customize retention, use the setup account to create the collection
before first enabling profiling. FerretDB rejects an existing uncapped
collection.

After each successful profiling write, FerretDB removes the oldest
records until their combined BSON byte size fits within `size` and the
record count fits within `max`. Omitting `max` or setting it to zero
leaves only the byte limit. A single record larger than `size` is skipped
so existing records survive. Both write-time and periodic cleanup measure
BSON documents, including field names and metadata. SQL page allocation
and indexes can make the database file larger than this limit.

When several servers write to one capped collection, another writer can
replace a small record with a larger one while keeping the same count.
FerretDB checks the collection UUID, row count and oldest record ID before
reusing cached byte totals. A changed oldest record triggers a fresh BSON
size measurement.

SQLite, native PostgreSQL, MySQL and MariaDB check the latest stored
record ID inside each profile insert transaction. Each batch receives
increasing IDs even when two servers generate the same timestamp.
PostgreSQL serializes these inserts with a lock on the profile table.
MySQL and MariaDB lock the collection's catalog row. These locks apply
to the profile append and leave the visible BSON timestamp unchanged.
Shared SQL storage uses IDs generated by the database.

On SQLite, native PostgreSQL, MySQL, MariaDB and shared SQL storage,
the profiler checks the UUID of `system.profile` when appending records
and deleting old ones. If an administrator drops the collection after
the profiler reads its limits, that batch cannot recreate the collection.
Cleanup skips a replacement even if it reuses the same record IDs.
On SQLite, native PostgreSQL, MySQL and MariaDB, another server that
already has profiling enabled resumes recording with the replacement's
limits on its next successful catalog refresh. Records skipped during
the drop are lost. To stop profiling across a deployment, disable it
on each server before dropping the collection.

Inserts and cleanup are separate operations. Concurrent writes can
temporarily exceed a cap. A later successful cleanup reconciles the
collection. Cross-process append ordering has been verified on SQLite,
native PostgreSQL, MySQL and MariaDB.

For example, the following collection retains up to 10,000 records
within 4 MiB. Larger records cause earlier eviction.

```javascript
reports.createCollection("system.profile", { capped: true, size: 4194304, max: 10000 })
```

Each record includes `ts`, `ns`, `op`, `millis` and a command summary
with the command name, collection, database and applicable transaction
fields. Query bodies, documents, session IDs and credentials are omitted.

The profiler covers collection-level find, getMore, aggregate, count,
distinct, insert, update, delete and findAndModify commands. It skips
system collections. Recording is best effort. A busy backend or
a profiling write exceeding 250 ms can leave gaps. The profiler is
unsuitable for auditing.

### Transaction statements

To capture statements executed inside explicit transactions, filter on
`command.autocommit`. Run the following commands outside the transaction.

```javascript
reports.runCommand({ profile: 1, filter: { "command.autocommit": false } })
// Run the transaction and commit or abort it before reading the records.
reports.getCollection("system.profile").find(
  { "command.autocommit": false },
  { ts: 1, ns: 1, command: 1, nreturned: 1, ninserted: 1 }
).sort({ $natural: -1 })
reports.runCommand({ profile: 0, filter: "unset" })
```

The first statement carries `command.startTransaction: true`. Statements
also carry `command.txnNumber`, which can repeat across sessions.
FerretDB buffers up to 1 MiB of redacted BSON per transaction across
databases. Records that exceed the remaining space are skipped.
After commit or rollback, the profiler has 250 ms to write the buffered
records independently of the data changes. An aborted insert can therefore
show `ninserted: 1` even though the document is absent. Commit and abort
commands themselves have no collection-level record.

### Failed commands

A failed command can leave a record with `ok: 0`, the numeric `errCode`
and the wire error name in `errName`. A failed `getMore` includes the
requested `cursorid`. The client still receives the original message.
The profiler stores `[redacted]` in `errMsg` because messages can include
query values. A successful command with individual write errors, such as
a duplicate key in a batch, retains its write counters.

To capture only failed commands, use a level 1 filter and clear it
after investigating.

```javascript
reports.runCommand({ profile: 1, filter: { ok: 0 } })
reports.getCollection("system.profile").find({ errName: "BadValue" })
reports.runCommand({ profile: 0, filter: "unset" })
```

Authentication and authorization failures, missing cursors and invalid
namespaces are excluded. Early parse and type errors, such as a string
`limit` or an unknown pipeline stage, can also be absent. Errors during
expression evaluation can include partial read counts.

### Summarizing profiler records

To compare recorded activity by collection and operation, group the
samples and sort by cumulative time. The totals cover only the samples
still in the capped collection.

```javascript
const samples = reports.getCollection("system.profile")
samples.countDocuments({ op: "query" })
samples.aggregate([
  { $group: {
    _id: { collection: "$ns", operation: "$op" },
    samples: { $sum: 1 },
    totalMillis: { $sum: "$millis" }
  } },
  { $sort: { totalMillis: -1 } }
])
```

Local database administrators can filter, project, group, sort and count
profile records. A single level of `$facet` can combine summaries. Each
branch must use only the input records. Stages that read other collections,
open change streams or write results are excluded. FerretDB checks the
database grant again for each `getMore` request.

### Result statistics

Each record summarizes one command. Batched writes report totals across
the batch. The profiler omits document contents and generated upsert IDs.

| Command | Recorded fields |
| --- | --- |
| `insert` | `ninserted` |
| `update` | `nMatched` excludes upserts, `nModified` excludes unchanged matches, `nUpserted` counts new documents |
| `delete` | `ndeleted` |
| `findAndModify` | `ndeleted` for removal, otherwise `nMatched`, `nModified` and `nUpserted` |
| `find`, `aggregate`, `getMore` | `nreturned` counts documents in this batch, including zero for an empty batch |

For ordinary `find`, collection-level `aggregate`, `getMore` on those
cursors, `count` and `distinct`,
`docsExamined` counts candidate documents consumed by FerretDB before
it applies its own filters and skips. This matches `nCandidatesRead` in
FerretDB's execution statistics. A storage engine may filter rows internally
before returning candidates. A fast count that needs no documents reports zero.

For `update`, `delete` and `findAndModify`, `docsExamined` counts candidates
read to select write targets. Two statements that each scan the same five
documents report ten, even if the second update changes nothing.
`indexesUsed` combines the index names reported for those scans without
duplicates. Validation and index maintenance are outside this count.

In replica-set mode, a retry can reuse some statement results and execute
others. Only the newly executed scans contribute to `docsExamined`.
A fully cached reply omits the field. The update and delete result counts
still reflect the reply, including cached results.

Each cursor batch reports its own work. A sort can consume all documents
in the first batch. A document read ahead at the BSON size limit counts
toward the batch that fetched it, even if the next batch returns it.
For document queries, enable profiling before opening the cursor so the
source iterator can count candidates.

Tailable cursors count the documents read to locate the last delivered
record when polling resumes. An empty batch can therefore have a positive
`docsExamined`. With `awaitData`, the count includes all polls during that
`getMore`. Concurrent polls on the same tailable cursor run in sequence.

For a collection change stream, `docsExamined` and
`nJournalRecordsExamined` report the journal records examined by that
batch, including events excluded by the pipeline. For example, a match
that accepts one of two events reports two examined and one returned.
This measures journal activity and excludes any extra document lookups.

Aggregation counts input documents, including repeated reads and foreign
collections. For example, a pipeline that uses `$unionWith` to read the
same five documents twice and then runs `$count` examines ten documents
and returns one. A pipeline ending in `$out` can examine documents while
returning an empty batch. Writes to the destination do not add to the
input count.

For native pgvector HNSW searches, the count includes candidates examined
by the tenant filter, even when the filter rejects them. It excludes
internal graph traversal. To run the HNSW integration checks, enable the
`vector` extension in the PostgreSQL test database, set
`TEST_POSTGRESQL_URL` and `TEST_POSTGRESQL_VECTOR=1`, then run
`bash build.sh test`.

### Query plans

When the backend identifies an access path, `planSummary` describes the
collection scan (`COLLSCAN`) or the index key pattern, for example
`IXSCAN { priority: -1, createdAt: 1 }`. A `getMore` record carries the
originating cursor's source plan. A direct unfiltered `count` that uses
the backend count operation reports `RECORD_STORE_FAST_COUNT` and zero
keys examined. The summary describes the primary
input of an aggregation. It excludes foreign reads and later stages.

When a profiled aggregation finishes, its final `aggregate` or `getMore`
record includes `execStats`. Use `execStats.totalDocsExamined` and
`execStats.nReturned` for totals across all batches. An empty final batch
can have zero `docsExamined` even when the pipeline read many documents.
A cursor closed early has no final execution report.

The totals include foreign inputs such as `$lookup` and `$unionWith`.
`execStats.collectionScans` counts confirmed collection scans and
`execStats.indexesUsed` lists distinct reported index names across inputs.
Two collections using `_id_` contribute one name. Backends can omit plan
details, so an empty list alone cannot rule out index use.
To capture completed pipelines with multiple scans, use
`db.setProfilingLevel(1, {filter: {"execStats.collectionScans": {$gt: 1}}})`.

SQLite, PostgreSQL and MySQL-family storage use the database query plan.
Shared SQL storage reports the logical access path when FerretDB can
identify it, including direct document ID lookups. A missing summary
means the access path was unavailable for at least one query.

### Keys examined

A confirmed collection scan contributes zero keys. For a confirmed
single-key `_id` lookup, `keysExamined` counts one logical index entry
for a hit and zero for a miss. A hit still counts when a later stage
discards the document. For example, `distinct` can examine one key and
return no values if the requested field is absent.

For `find`, `getMore`, `update`, `delete`, `findAndModify` and
aggregation sources using one ordinary secondary index, FerretDB
counts distinct matching BSON keys per document. Two documents with
the same key contribute two entries. A single document with
`tags: ["blue", "blue", "green"]` contributes two entries for
`{ tags: { $in: ["blue", "green"] } }` and one for `{ tags: "blue" }`.
These logical counts describe the candidates consumed before projection,
skip and limit. A blocking sort can consume all candidates in the first
batch even if it returns just one document.

SQLite, PostgreSQL, MySQL and MariaDB can merge results from multiple
ordinary indexes for a single `$or` query. When the storage plan confirms
a union and the branch assignments are unique, the profiler
counts distinct matching keys separately for each index. For example,
if two documents match `{ a: "blue" }`, two match `{ b: "red" }` and one
matches both, the union examines four keys and returns three documents.
Overlapping alternatives on the same index count a matching entry once.
SQLite can decode entire documents for this accounting even when the
projection needs fewer fields.

When two indexes start with the same field, FerretDB considers the
whole plan. Suppose the plan reports both `{ tenant: 1 }` and
`{ tenant: 1, color: 1 }` for this query.

```javascript
db.items.find({ $or: [
  { tenant: "west", color: "blue" },
  { tenant: "east" }
] })
```

Only the compound index covers both west predicates. The east branch
therefore accounts for the reported tenant-only scan. An east document
with two colors contributes one key to that scan. If the optimizer uses
only the compound index, that same document can contribute two keys.

This also applies to indexed aggregation and write inputs. When the
plan leaves a branch ambiguous or lacks usable bounds, the profiler
omits the union count. The optimizer can choose a collection
scan instead, which reports zero keys.

Supported scans include an unfiltered index traversal, explicit `min`
and `max` bounds with or without a filter, and scalar equalities,
`$in` lists or ranges on distinct top-level paths of a confirmed index. A range
can include a lower bound (`$gt` or `$gte`), an upper bound (`$lt` or
`$lte`) or both. The endpoints can appear in separate `$and` clauses.

For a scalar value, both endpoints must match. For an array such as
`scores: [1, 2, 2, 4, 5]`, the query
`{ scores: { $elemMatch: { $gte: 2, $lt: 5 } } }` examines two distinct
matching keys, 2 and 4. Without `$elemMatch`, different elements can
satisfy the comparisons. FerretDB uses the upper bound for that array
and counts three distinct keys, 1, 2 and 4. These counts describe the
logical bounds FerretDB uses. A database engine can visit additional
entries while executing its physical plan.

A top-level `$or` can combine intervals on the same index. For example,
with an index on `{ tenant: 1, score: 1 }`, the filter
`{ tenant: "east", $or: [{ score: { $lt: 3 } }, { score: 2 }] }`
counts each matching key in the east tenant once, including a score
of 2 that matches both branches. The equivalent nested filter
`{ $and: [{ tenant: "east" }, { $or: [{ score: { $lt: 3 } }, { score: 2 }] }] }`
uses the same counting rules. A nested union inside one branch inherits
only the conditions that apply to that branch.

Independent groups can also use one compound index. For example, with
the same tenant and score index, this query combines two tenant choices
with two overlapping score conditions.

```javascript
db.results.find({
  $and: [
    { $or: [{ tenant: "east" }, { tenant: "west" }] },
    { $or: [{ score: 2 }, { score: { $in: [2, 4] } }] }
  ]
}).hint({ tenant: 1, score: 1 })
```

A document with tenant `"east"` and scores `[2, 2, 4]` in the `score` field
contributes two distinct keys. Each batch reports the keys it reads.
For independent groups like these, the profiler combines scalar equality,
`$eq` and `$in` alternatives on each field into a single list. For example,
34 tenant choices and 34 score choices require two lists, so all 1,156
possible pairs can be measured without generating them individually.
When a branch constrains both tenant and score, the profiler keeps that
pair together to avoid counting keys from unrelated tenants.

For mixed ranges and compound alternatives, the profiler generates at
most 1,024 combinations per expansion pass, including intermediate
products. Above that limit, it can test groups directly on each
compound key, including groups that share scalar fields. Each branch
can constrain different positions, including fields after an omitted
leading or middle field.

When two groups constrain the same scalar field, the key must satisfy
both groups. For example, on an index over tenant and score, only the
west tenant qualifies here.

```javascript
db.results.find({
  $and: [
    { $or: [{ tenant: "east" }, { tenant: "west" }] },
    { $or: [{ tenant: "west" }, { tenant: "north" }] }
  ]
}).hint({ tenant: 1, score: 1 })
```

A document with `tenant: "west"` and `score: [2, 2, 4]` contributes two
keys. A document with `tenant: ["east", "north"]` and `score: 2` can match through
different array elements. When evaluating groups directly, the profiler
omits the count if a shared path crosses an array. This also applies
to dotted paths through arrays of documents.

A single object `$elemMatch` can bind sibling fields to one element.
For a confirmed scan on `{ "items.code": 1, "items.qty": 1 }`, the
profiler counts distinct pairs satisfying any of these branches.

```javascript
db.orders.find({
  $or: [
    { items: { $elemMatch: { code: "a", qty: 3 } } },
    { items: { $elemMatch: { code: "b", qty: 1 } } },
    { items: { $elemMatch: { code: "a", qty: { $gte: 2, $lt: 5 } } } }
  ]
}).hint({ "items.code": 1, "items.qty": 1 })
```

A document with pairs `("a", 3)`, `("a", 3)` and `("b", 1)` contributes
two keys. The first pair matches two branches and appears twice, but
counts once. A document with `("a", 1)` and `("b", 3)` contributes zero.
Separate `$elemMatch` clauses can match different elements. The profiler
does not combine them into a single compound bound.

For an index on `orders.items.code` and `orders.items.qty`, an
`$elemMatch` on `orders.items` binds both fields. Nesting an `items`
match inside an `orders` match bounds only the leading code. A document
with `("a", 1)` and `("a", 3)` contributes two keys to this nested scan
when searching for code `"a"` and quantity 3. The dotted form examines
one key. Both filters require the matching pair in a single item.

If the index starts with `orders.zone` before the two item fields, a
single outer match on `zone`, `items.code` and `items.qty` can bound
the zone and code. The quantity is checked later. With a nested
`$elemMatch` on `items`, the scan bounds only the zone. These examples
follow MongoDB 8.0.40 with the indicated index order.

Consider an ascending index on `orders.items.qty`, `orders.zone` and
`orders.items.code`, in that order. One document has an eastern order
with quantity 3 and a western order with quantities 1, 3 and 5.
For the following filter, the profiler counts three distinct keys
with quantities below 5, including the eastern order. The document
matches only if the western order has a code `"b"` item in the range.

```javascript
{ orders: { $elemMatch: {
  zone: "west",
  items: { $elemMatch: { code: "b", qty: { $gte: 3, $lt: 5 } } }
} } }
```

With ascending quantity, the first key has quantity 1. Reversing
only the quantity direction gives the eastern key with quantity 3
first because the ascending zone breaks the tie. Both scans examine
three keys.

FerretDB uses the upper endpoint for this nested scan. The MongoDB
planner may choose different bounds for other indexes and data.

For example, consider an index on `{ tenant: 1, group: 1, score: 1 }`.
One group lists 35 allowed tenant and group pairs. Another lists 35
score intervals. The profiler checks the pair and score on the same
key without generating 1,225 branches. A key that satisfies two score
intervals still contributes one hit. A tenant from one pair and a group
from another pair do not qualify unless that combination is also listed.

For example, with `pairs` and `intervals` holding the two lists above,
the following query adds a single exception.

```javascript
db.results.find({
  $or: [
    { $and: [{ $or: pairs }, { $or: intervals }] },
    { tenant: "east", group: "a", score: 2 }
  ]
}).hint({ tenant: 1, group: 1, score: 1 })
```

If the east tenant's group a already includes score 2, the exception
adds no keys. Otherwise it contributes only matching keys for that
tenant and group. The profiler checks each distinct compound key
against the nested conditions before counting it.

For the same index, one group can select tenants while another accepts
either `{ group: "a" }` or `{ group: "b", score: 2 }`. The first branch
accepts every score for group a. The second counts only score 2 for
group b. If the index orders the fields as tenant, score, group,
the first branch skips score and still checks group.

For example, consider this query on that reordered index.

```javascript
db.results.find({ tenant: "east", group: "a" })
  .hint({ tenant: 1, score: 1, group: 1 })
```

A matching document with `score: [2, 2, 4]` contributes two keys.
The omitted score has no predicate, but it still distinguishes entries
in the full index. A document in group b contributes zero. The same
rule applies if only group is specified. The logical count does not
indicate whether the storage engine can seek past the omitted fields.

If a branch needs an unmeasured access path or the profiler cannot
resolve the bounds of all groups, it omits the combined count.
The query and its results are unchanged.

For a confirmed single-index plan, the profiler uses the fields
actually decoded by storage. A client projection can omit indexed
fields without losing the key count. For example, with the index
`{ tenant: 1, score: 1 }`, both queries below count two keys for a
single matching document with `score: [2, 2, 4]`.

```javascript
db.results.find({ tenant: "east" }, { _id: 0, tenant: 1 })
  .hint({ tenant: 1, score: 1 }).sort({ tenant: 1 })

db.results.aggregate([
  { $match: { tenant: "east" } },
  { $count: "documents" }
], { hint: { tenant: 1, score: 1 } })
```

The first query returns just the tenant. The second counts one
document. SQLite decodes the top-level fields needed for the index
in addition to the requested fields. For partial indexes it decodes
the full document to check membership, which can increase read costs
for large documents. Other backends that return full documents need
no additional decoding. The profiler still omits counts for unavailable
key data and unsupported predicates. An explicit `{ locale: "simple" }`
uses the same binary index counts as an omitted collation.

For a confirmed scan of a collated B-tree index, the profiler counts
distinct encoded tuples per document. For example, with English strength 1,
`{ k: ["École", "ecole", "Z"] }` contributes two keys to a full scan and
one key to an equality lookup for `ecole`. A second document containing
`ECOLE` contributes another key. Overlapping ranges in a single-index
union count a matching tuple once. Explicit `min` and `max` bounds use the
index locale before any residual filter runs.

The count covers logical matches. It can differ from a MongoDB execution
plan that includes additional index seeks. A confirmed collection scan
still reports zero keys. Shared SQL reports a logical index scan when
FerretDB expands and orders collated tuples in the handler. For a partial
index, the membership test uses the original BSON with the index locale.

For a sparse index on `v`, a document with `v: null` contributes one
key. A document without `v` contributes none. A compound sparse key
requires at least one indexed field to be present. For partial indexes,
the profiler checks the membership predicate against the decoded fields.
For example, with an index on `v` restricted to `{ active: true }`,
the query `{ v: "b", active: true }` can report the same key count as
a lookup of `"b"` within the index. For a projected read, the profiler needs
every field referenced by the partial filter, including fields in each
branch of `$and` or `$or`. It omits the count if any are unavailable.

A hint alone does not establish an index scan. For example, PostgreSQL
can apply BSON bounds after a collection scan and report zero keys.

For a confirmed hashed index range scan, supply the stored signed
64-bit hash in `min` or `max`. The lower endpoint is inclusive and the
upper endpoint is exclusive in index order. Either endpoint can stand
alone. FerretDB checks every component of the key before counting it.

```javascript
const bucket = NumberLong("9174449368162552349")
db.results.find({})
  .hint({ tenant: 1, value: "hashed", rank: -1 })
  .min({ tenant: "east", value: bucket, rank: 2 })
  .max({ tenant: "east", value: bucket, rank: 0 })
  .batchSize(1)
```

With values 7.1 and 7.9 at ranks 1 and 2 in the east tenant, both
entries fall in this bucket. Descending rank order includes rank 2
and excludes rank 0. Each result batch examines one key. An empty
final batch examines zero. Change `find({})` to `find({ rank: 2 })` and
the first batch returns rank 2. The next batch examines rank 1 and
returns no documents. Both batches count one key each. Sparse and
partial indexes can leave the range count unavailable.

FerretDB also counts entries for a confirmed lookup in one or more
buckets of a hashed index. For a compound index such as
`{ tenant: 1, value: "hashed", rank: -1 }`, a query for
`{ tenant: "east", value: 7 }` counts only entries in that tenant’s
bucket. Leave trailing fields such as `rank` unconstrained. For automatic hash selection,
each field before the hash needs a direct equality, `$eq` or scalar
`$in` predicate. Supported values include strings, Booleans, ObjectIds, dates,
timestamps, integers, finite doubles, Decimal128, binary data and null.

For example, `{ tenant: { $in: ["east", "west", "east"] }, value: 7 }`
counts each matching index entry once. A null prefix matches both
explicit nulls and documents where that field is absent. Omitting the
prefix predicate leaves it unconstrained. Binary equality checks the
subtype and bytes, including for empty payloads.

FerretDB checks the prefix using BSON equality before counting logical
index entries. A tenant ID of `42` matches `NumberDecimal("42.00")`
and excludes `NumberDecimal("43")` even if SQL fetches both. A numeric
prefix can require a wider SQL index scan. For a Decimal128 operand,
MySQL can choose a table scan even with a hint. In that case the profiler
reports `COLLSCAN` and zero keys. Use the backend query plan to assess
physical scan costs.

The count includes candidates
that fail BSON equality after the lookup. For example, the values
`7.1`, `7.2` and `7.3` share the integer hash for `7`. With one document
per value, a hashed lookup for `7` can report `keysExamined: 3` and
`nreturned: 0`. Shared SQL storage reports this count for both
explicit hints and eligible automatic hash lookups.

The hashed field accepts direct equality, `$eq` and scalar `$in` lists
when the backend confirms a hash lookup. Repeated values and values
sharing a hash visit each matching entry once. For example, with
`7.1`, `7.9` and `9` in one tenant, `{ $in: [7.1, 9, 9, 8888] }`
examines three logical entries and returns two documents. MongoDB can
count additional keys while moving between index intervals. FerretDB
does not estimate those steps from SQL results.

For a confirmed union of a hashed index on `v` and an ordinary index on
`tag`, consider this query and three documents.

```javascript
// { v: 7.1, tag: "x" }, { v: 7.9, tag: "z" }, { v: 1, tag: "x" }
db.items.find({ $or: [{ v: 7.1 }, { tag: "x" }] }).batchSize(1)
```

The hash scan examines two entries because 7.1 and 7.9 share a bucket.
The tag scan examines two entries, including the first document again.
The cursor returns two documents. Summing `keysExamined` over `find` and
its `getMore` operations gives four. Repeated probes of the same bucket
on one index count a document once. Compound hashed indexes require
equality or membership bounds on every preceding field. FerretDB checks
those fields against the same branch as the hash operand.

An ordinary index on `tenant` and a compound index on
`{ tenant: 1, v: "hashed" }` share a prefix. In a union of
`{ tenant: "west", v: 7.1 }` and `{ tenant: "east" }`, only the west
branch probes a hash bucket. MySQL and MariaDB can use a single range
scan on the compound index for both branches. A matching entry on that
index counts once even if the branches overlap.

The shared SQL planner records the predicates used for each union scan.
For example, adding `active: true` to both branches leaves the count
unchanged when the handler checks `active` after reading the candidates.
This behavior is covered on Turso and DuckDB.

FerretDB counts index hits before it applies `$expr`, `$jsonSchema`
or `$where` conditions in the handler. For secondary index bounds and
confirmed hash lookups, this includes conditions nested inside `$and`.
For example, `{ v: "b", $and: [{ $expr: { $eq: ["$v", "x"] } }] }`
counts each matching `"b"` key even though the expression rejects every
result. An expression inside `$or` can change which keys qualify, so
FerretDB cannot simply ignore it when measuring the union.

A hinted lookup of `{ tenant: "east", value: 7.1, tags: { $size: 2 } }`
can examine two keys and return no documents if the east bucket holds
7.1 and 7.9 and neither document has two tags. The same count applies
when the application puts those conditions in separate `$and` branches.

```javascript
db.results.find({
  $and: [
    { tenant: "east" },
    { value: 7.1 },
    { $and: [{ tags: { $size: 2 } }] }
  ]
}).hint({ tenant: 1, value: "hashed", rank: -1 })
```

The profiler checks each prefix and hash field once. Repeating an
indexed constraint in another branch makes the count unavailable.
The handler still checks the complete original filter.

For automatic and hinted secondary index scans, FerretDB counts hits
before any extra field conditions that the backend confirms run after
the storage read. For example, an automatic lookup on `v` for
`{ v: "c", tags: { $size: 2 } }` examines one key if one document has
`v: "c"`, even when that document has no tags and the query returns
nothing. With an ordinary secondary index, writing the same query as
`{ v: "c", $and: [{ tags: { $size: 2 } }] }` preserves that count.
FerretDB keeps separate upper and lower bounds on indexed fields.
When several `$and` branches test the same non-indexed field, FerretDB
checks each condition separately. For example, with an index on `v`,
`{ v: "c", $and: [{ tags: { $size: 1 } }, { tags: { $size: 2 } }] }`
can examine a key even though no array satisfies both sizes. If SQL can
discard candidates for either condition, FerretDB omits the count.

Flat and nested conditions work with verified automatic hash lookups on
SQLite, PostgreSQL, MySQL, MariaDB and shared SQL storage. For example,
with the compound hash index above, inspect the automatic plan without
a hint.

```javascript
db.results.find({ tenant: "east", value: { $in: [7.1, 9] } }).explain()
```

Shared SQL prefers direct ID lookups and eligible sparse or partial
membership scans. Otherwise it can select a visible hash index when
equality or scalar `$in` conditions cover the hashed field and every
preceding field. Among eligible hash indexes it prefers fewer fields,
then sorts by index name. The profiler counts bucket hits after the
BSON prefix check and before remaining field checks.

A named lookup normally has room for 28 hash parameters, with four
other parameters reserved for the namespace and index identity.
Some numeric operands need two hashes. If the lookup exceeds that
budget or an automatic lookup lacks a prefix, the planner can still
narrow candidates internally without reporting a named hash scan.

An explicit hint can select a bucket even when the query omits some
or all prefix fields. This works on SQLite, PostgreSQL, MySQL, MariaDB
and shared SQL storage. For example, with an index on rank, tenant and hashed value,
this query checks every rank within the east tenant.

```javascript
db.results.find({ tenant: "east", value: 7.1 })
  .hint({ rank: 1, tenant: 1, value: "hashed" })
```

With 7.1 and 7.9 in the east tenant, the profiler counts two keys and
the query returns one document. Omitting `tenant` as well would search
all tenants. Setting `tenant: null` instead restricts the count to null
or missing tenants.

Shared SQL stores the hashed component separately. Native SQL engines
may scan the entire hinted index to locate matching buckets when the
first field is unconstrained. The logical count includes bucket hits
that pass any supplied prefix conditions. It excludes unrelated entries
visited during the physical scan. A collection scan reports zero index
keys even when the client supplied a hint.

For an ordinary shared SQL range scan,
supply the index hint and explicit `min` or `max` bounds. FerretDB counts
keys in the interval before applying the query filter, including
predicates on indexed fields. A wide interval with a selective filter
can therefore read many rows even when profiling is disabled.

If SQL can discard candidates before FerretDB sees
them, the count can be unavailable. Sparse and partial hashed indexes
also limit measurement. A write batch sums the measured keys of its executed
statements. For example, two updates that each find one document by an
indexed scalar equality contribute two keys. If a third statement has
an unmeasurable plan, the profiler omits the batch total. The count
describes the lookup before the write, excluding index maintenance.
Cursor batches charge each key to the batch that fetched
it, including when a result
is held for the next batch to stay within the BSON size limit.
The last aggregation record also reports `execStats.totalKeysExamined`
across batches and foreign reads when all sources can be measured.

FerretDB omits unavailable counts. For example, MySQL can optimize
away a missing ID without reporting the access path. A secondary index
name alone does not establish how many keys the engine examined.

```javascript
// Capture operations that examined at least one key.
reports.runCommand({ profile: 1, filter: { keysExamined: { $gt: 0 } } })
reports.items.findOne({ _id: "item-42" })
reports.runCommand({ profile: 0, filter: "unset" })
```

A single ordinary index scan with `returnKey` or `$meta: "indexKey"`
reports `keysExamined` under the same conditions as a regular find.
The count uses the source document before projection.

For a dotted range inside an outer `$elemMatch`, FerretDB checks each
source document for an array below the matched path. Scalar fields
retain both bounds. For an inner array, FerretDB uses the lower bound
when the range leads an ascending index and the next field constrains
a different child of the same matched object. Otherwise it uses the
upper bound. This deterministic choice matches the tested MongoDB
8.0.40 examples. MongoDB can choose another plan based on the data
and can use multikey information from other documents in the collection.

When `returnKey` or `$meta: "indexKey"` selects separate indexes for
`$or` branches, the profiler lists the selected indexes in scan order.
For example, `IXSCAN { a: 1 }, IXSCAN { b: 1 }` appears on the initial
query and each `getMore`, even when the first batch needs only index
`a_1`. The names in `indexesUsed` describe the whole logical plan.
Profiling can move index selection trials for later branches to the
initial query. The branch readers still open one at a time.

For these ordinary index scans, `keysExamined` counts the matching entries
consumed by each batch. With `{ $or: [{ a: 2 }, { b: 5 }] }`, a document
containing both values contributes one key to each scan. The cursor returns
that document once. A repeated value in an array contributes just one key
per distinct matching tuple in that scan. A later `getMore` can therefore
examine keys even when it returns no new documents. Index selection trials
are excluded.

For batched writes, FerretDB lists distinct plans in order of first use.
For example, an update by ID followed by an unfiltered update can report
`IXSCAN { _id: 1 }, COLLSCAN`.

To sample only collection scans, run

```javascript
reports.runCommand({ profile: 1, filter: { planSummary: "COLLSCAN" } })
```

When available, `indexesUsed` lists the registered indexes reported by the
backend for the initial query. Plan collection can add work, including a
SQL planning request, even if sampling or a filter later excludes the record.

To find single-result queries that examine at least 100 candidates, run

```javascript
reports.runCommand({
  profile: 1,
  filter: { op: "query", nreturned: 1, docsExamined: { $gte: 100 } }
})
```

A `findAndModify` record uses `op: "command"`. An unchanged match has
`nMatched: 1` and `nModified: 0`. Replaying a cached retryable reply omits
these counters because the server did not execute another write.

An open cursor has a `cursorid`. The last batch sets `cursorExhausted` to
`true`. A final `getMore` retains the requested cursor ID so you can group
batches. A query that finishes in one batch omits the ID.

To record only updates that matched documents without changing any of them,
use a level 1 filter. Clear it afterwards to restore threshold sampling.

```javascript
reports.runCommand({ profile: 1, filter: { nMatched: { $gt: 0 }, nModified: 0, nUpserted: 0 } })
reports.runCommand({ profile: 0, filter: "unset" })
```

## Logging

FerretDB writes structured logs to the standard error (`stderr`) stream.
The `getLog` command reads the last 1024 entries from memory.
With local SCRAM, use the setup account or grant `clusterMonitor` or
`clusterAdmin` on `admin`. Review the other [cluster privileges](../reference/supported-commands.md#session-listing-privileges)
before granting either role.

```javascript
const admin = db.getSiblingDB("admin")
admin.runCommand({ getLog: "*" })
admin.runCommand({ getLog: "startupWarnings" })
admin.runCommand({ getLog: "global" })
```

The first command lists available logs. The second reports startup
warnings. The third returns the recent global log. Delegated users see
timestamps, severity and fixed event names for selected connection,
authentication, validation and database events. Other messages appear
as `[redacted]`, including request dumps. This filtering affects only
the delegated response. The setup account can still read original
message text, and `stderr` output is unchanged.

:::note

<!-- https://github.com/FerretDB/FerretDB/issues/3421 -->

Structured log format is not stable yet; field names and formatting of values might change in minor releases.
:::

FerretDB provides the following log formats:

<!-- https://github.com/FerretDB/FerretDB/issues/4438 -->

- `console` is a human-readable format with optional colors;
- `text` is machine-readable [logfmt](https://brandur.org/logfmt)-like format
  (powered by [Go's `slog.TextHandler`](https://pkg.go.dev/log/slog#TextHandler));
- `json` if machine-readable JSON format
  (powered by [Go's `slog.JSONHandler`](https://pkg.go.dev/log/slog#JSONHandler)).

There are four logging levels:

<!-- https://github.com/FerretDB/FerretDB/issues/4439 -->

- `error` is used for errors that can't be handled gracefully
  and typically result in client connection being closed;
- `warn` is used for errors that can be handled gracefully
  and typically result in an error being returned to the client (without closing the connection);
- `info` is used for various information messages;
- `debug` should only be used for debugging.

The default level is `info`, except for [debug builds](https://pkg.go.dev/github.com/FerretDB/FerretDB/build/version#hdr-Debug_builds) that default to `debug`.

:::caution
`debug`-level messages include complete query and response bodies, full error messages, authentication credentials,
and other sensitive information.

Since logs are often retained by the infrastructure
(and FerretDB itself makes recent entries available via the `getLog` command),
that poses a security risk.
Additionally, writing out a significantly larger number of log messages affects FerretDB performance.
For those reasons, the `debug` level should not be enabled in production environments.
:::

The format and level can be adjusted by [configuration flags](flags.md#miscellaneous).

### Docker logs

If Docker was launched with [our quick local setup with Docker Compose](../quickstart-guide/docker.md#postgresql-setup-with-docker-compose),
the following command can be used to fetch the logs.

```sh
docker compose logs ferretdb
```

Otherwise, you can check a list of running Docker containers with `docker ps`
and get logs with `docker logs`:

```sh
$ docker ps
CONTAINER ID   IMAGE                       COMMAND                  CREATED              STATUS          PORTS                                           NAMES
13db4c8800d3   postgres                    "docker-entrypoint.s…"   About a minute ago   Up 59 seconds   5432/tcp                                        my-postgres
44fe6f4c3527   ghcr.io/ferretdb/ferretdb   "/ferretdb"              About a minute ago   Up 59 seconds   8088/tcp, 27018/tcp, 0.0.0.0:27017->27017/tcp   my-ferretdb

$ docker logs my-ferretdb
```

## OpenTelemetry traces

FerretDB can be configured to send OpenTelemetry traces to the specified HTTP/OTLP URL (e.g. `http://host:4318/v1/traces`).
It can be changed with [`--otel-traces-url` flag](flags.md#miscellaneous).

:::note

<!-- https://github.com/FerretDB/FerretDB/issues/3422 -->

Trace format is not stable yet; attribute names and values might change in minor releases.
:::

## Debug handler

FerretDB exposes various HTTP endpoints with the debug handler on `http://127.0.0.1:8088/debug/` by default.
The host and port can be changed with [`--debug-addr` flag](flags.md#interfaces).

### Archive

FerretDB serves a zip archive with debugging information on the `/debug/archive` endpoint.
Information in the archive helps us debug performance and compatibility problems.

:::caution
Please do not publish the whole archive in our [public community places](/#community), as it contains sensitive information.
:::

### Metrics

FerretDB exposes metrics in Prometheus format on the `/debug/metrics` endpoint.
There is no need to use an external exporter.

:::note

<!-- https://github.com/FerretDB/FerretDB/issues/3420 -->

The set of metrics is not stable yet; metric and label names and value formatting might change in minor releases.
:::

### Probes

FerretDB exposes the following probes that can be used for
[Kubernetes health checks](https://kubernetes.io/docs/tasks/configure-pod-container/configure-liveness-readiness-startup-probes/)
and similar use cases.
They return HTTP code 2xx if a probe is successful and 5xx otherwise.
The response body is always empty, but additional information may be present in logs.

- `/debug/livez` is a liveness probe.
  It succeeds if FerretDB is ready to accept new connections from MongoDB protocol clients.
  It does not check if the connection with the backend can be established or authenticated.
  An error response or timeout indicates (after a small initial startup delay) a serious problem.
  Generally, FerretDB should be restarted in that case.
  Additionally, the error is returned during the FerretDB shutdown while it waits for established connections to be closed.
- `/debug/readyz` is a readiness probe.
  It succeeds if the liveness probe succeeds.
  Additionally, if [new authentication](../security/authentication.md) is enabled and setup credentials are provided,
  it checks that connection with the backend can be established and authenticated
  by sending MongoDB `ping` command to FerretDB.
  An error response or timeout indicates a problem with the backend or configuration.
