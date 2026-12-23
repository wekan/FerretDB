# Vector search

## FerretDB storage backends

Run a MongoDB-style `$vectorSearch` stage first in the collection's aggregation pipeline.

```javascript
db.items.aggregate([
  {
    $vectorSearch: {
      path: "embedding",
      queryVector: [0.2, 0.5, 0.8],
      exact: true,
      limit: 5,
      filter: { published: true }
    }
  },
  { $project: { embedding: 0 } }
])
```

FerretDB ranks matching embeddings in the shared aggregation engine,
independently of the storage engine or installed extensions. Exact ranking
scans every eligible document and retains up to `limit` matches per batch.
If the retained matches exceed an estimated 100 MiB, the ranker writes
the batch winners to temporary storage. The score sort can also spill
independently. FerretDB merges the batches, preserves input order for
equal scores and applies `limit` to the combined results. Temporary space
can exceed the size of the final results. Set `allowDiskUse: false` on
the aggregation to return a memory-limit error instead of spilling.

This applies to local ranking, including fusion branches. PostgreSQL and MariaDB
stream native HNSW candidates into the same ranker one document at a
time. Remote proxy queries use the remote server's limits.

Query and stored embeddings can be
numeric arrays or BSON binary subtype 9 with float32, int8, or packed-bit
elements. Embeddings must have the same size as the query vector, with 1 to
4,096 dimensions. Missing, invalid, and empty stored vectors are skipped.
Cosine search also skips vectors with zero magnitude. A filter applies
before ranking. Later pipeline stages operate on
the ranked results. See the [BSON vector specification](https://specifications.readthedocs.io/en/latest/bson-binary-vector/bson-binary-vector/).

To return the score, use `$meta` in an aggregation expression after
`$vectorSearch`. For example, append this stage to return only the document ID
and score.

```javascript
{ $project: { _id: 1, score: { $meta: "vectorSearchScore" } } }
```

The score is `(1 + cosineSimilarity) / 2` and ranges from 0 to 1.
It stays in aggregation metadata until the pipeline requests it.

Approximate requests using a PostgreSQL HNSW index can use native candidate
selection, including inside a PostgreSQL multi-document transaction. A
transaction's HNSW search sees its own writes and uses its snapshot. With
pgvector 0.8 or newer, iterative scanning can continue past invisible rows
until it finds enough candidates or reaches the scan budget. Exact requests
use exact ranking.

### Locale-aware vector filters

On FerretDB storage backends, set `collation` on the aggregation command.
The following filter accepts both `École` and `ECOLE`. The output keeps
the stored spelling.

```javascript
db.items.aggregate([
  { $vectorSearch: {
      path: "embedding",
      queryVector: [1, 0],
      exact: true,
      limit: 5,
      filter: { label: "ecole" }
  } },
  { $project: { label: 1, similarity: { $meta: "vectorSearchScore" } } }
], { collation: { locale: "en", strength: 1 } })
```

The locale affects string comparisons in the filter. Vector distances
and similarity scores use the same numerical calculations as a binary
query. A non-simple collation disables binary SQL prefiltering, including
in nested pipelines. PostgreSQL and MariaDB check the locale-aware filter
before counting a hit toward `numCandidates`.

### Named vector search indexes

Create and manage local definitions with `createSearchIndexes`,
`updateSearchIndex`, and `dropSearchIndex`. Use `$listSearchIndexes`
as the first stage of a collection pipeline to read the current definitions.

```javascript
db.runCommand({
  createSearchIndexes: "items",
  indexes: [{
    name: "items_embedding",
    type: "vectorSearch",
    definition: {
      fields: [
        { type: "vector", path: "embedding", numDimensions: 3, similarity: "euclidean" },
        { type: "filter", path: "tenantId" }
      ]
    }
  }]
})
db.items.aggregate([{ $listSearchIndexes: { name: "items_embedding" } }])
```

Set `index: "items_embedding"` in `$vectorSearch` to validate the vector path
and dimensions and use the definition's `cosine`, `dotProduct`, or `euclidean`
metric. Omitting `index` uses cosine similarity. The server persists definitions
in the storage backend and binds them to the collection UUID. Renaming a
collection within the same database preserves its search index definitions
and IDs. A collection created under the old name receives its own UUID and
starts with no search indexes. On SQLite, PostgreSQL, MySQL, and the shared SQL backends, `renameCollection` with
`dropTarget: true` discards the replaced collection’s indexes in the
same transaction and preserves the source’s indexes.

SQLite, PostgreSQL, and the shared SQL backends remove those records in
the same transaction that drops the collection and reject index writes for
a dropped incarnation. MySQL removes search index records in the collection
metadata transaction after dropping the table and rejects writes for a
dropped UUID.

Named indexes require a backend that supplies collection UUIDs. The legacy
HANA JSON DocStore backend derives a UUID from the schema, object ID,
collection ID, and creation time reported by its system catalog. It checks
index owners before and after recording them and attempts cleanup after a
collection drop. Its live rename, recreate, and cleanup test runs when
`FERRETDB_HANA_URL` is set for `build.sh unit`.

Definitions support one vector field and optional filter fields. SQLite,
PostgreSQL, MySQL, and shared SQL backends pass eligible prefilters for named
searches to the storage query
before ranking, including when a collection-backed `$unionWith` branch
starts with `$vectorSearch`. A vector-search branch streams its candidates
into the ranker. The storage query can use
an existing ordinary index on the filter field. For example, add an ordinary
index with `db.items.createIndex({ tenantId: 1 })` for the definition above.
On shared SQL backends, a declared `_id` filter using `$in` with at most
16 string or ObjectID values can use primary-key lookups.
For ordinary shared SQL indexes, string prefilters retain older rows
whose index entries lack BSON Symbol coverage. Rewriting the document or
rebuilding the index enables the storage prefilter for those rows.

Pushdown applies to declared fields using equality or a non-empty `$in`
over strings, booleans, and ObjectIDs. SQLite and PostgreSQL also accept 32-bit
integers for pushdown. Shared SQL backends also accept int64, double,
Decimal128, and BSON dates for indexed fields. Shared SQL can also push
`$gt`, `$gte`, `$lt`, and `$lte` comparisons on BSON numbers and dates.
Numeric ranges retain the full endpoint bucket in storage and compare the
original BSON values before scoring. Each bound can match a different array
element. Pushdown includes dotted paths such as `access.tenantId` whose
components are ordinary object labels. FerretDB can push eligible predicates
from nested `$and` clauses even when other clauses require BSON evaluation.
It selects at most one clause per path and leaves the contents of `$or` branches
for BSON evaluation. On shared SQL backends, indexed
numeric comparisons match equivalent values across the four BSON numeric types.
Older rows without the required numeric or date index coverage stay eligible
for BSON matching until the document is rewritten or the index is rebuilt.
Numeric `_id` predicates still use BSON comparison. Aggregation
`explain("executionStats")` reports `nCandidatesRead` for `$vectorSearch`,
which counts documents delivered to the ranker.
The storage query retains array candidates and FerretDB rechecks
the full prefilter before scoring. Positional paths stay in the BSON filter.
Local definitions support `quantization: "none"` and
default to `indexingMethod: "flat"`. See the [MongoDB search index command reference](https://www.mongodb.com/docs/manual/reference/command/createsearchindexes/).

### MySQL and MariaDB

Named vector searches support equality and `$in` prefilters on declared
top-level and dotted fields containing strings, booleans, ObjectIds, dates
and all four BSON numeric types. An array at an intermediate path stays
eligible for BSON traversal. Long mixed membership lists can fall back to
BSON evaluation.

Top-level and dotted numeric and date fields also support `$gt`, `$gte`, `$lt` and `$lte`.
For example, declare both `tenantId` and `metadata.published` as filter fields to use
`filter: { tenantId: "west", "metadata.published": { $gte: ISODate("2026-01-01") } }`.
Date comparisons use signed milliseconds. Numeric comparisons preserve
possible matches near double and Decimal128 boundaries. Bounds outside the
supported integer interval stay in the BSON filter. For a path such as
`limits.history.value`, an array at any level stays eligible. Different
elements can satisfy the two bounds of a range.
The same rules apply to a collection-backed `$unionWith` branch. Use
`nCandidatesRead` to check how many rows reached the exact ranker.

### Legacy SAP HANA DocStore

Named searches can narrow the documents sent to the exact ranker without
a secondary index. For example, with both paths declared as filter fields,
`filter: { tenantId: "west", "access.role": { $in: ["editor", "owner"] } }`
combines two conditions in the DocStore query. This also applies to a
collection-backed `$unionWith` branch starting with `$vectorSearch`.

DocStore binds string and ObjectId values and accepts up to 256 values
per `$in` for prefiltering. Numeric equality retains all numeric BSON types
and Boolean equality retains both Boolean values. Arrays and unresolved
paths remain candidates. Range conditions and unsupported paths stay in
the BSON filter. FerretDB checks the full filter before scoring, so candidate
counts can exceed the number of matching documents. Live DocStore verification
is pending. Set `FERRETDB_HANA_URL` when running `./build.sh unit` to check
candidate counts and compare named searches with unindexed searches.

### Concurrent updates and drops

On SQLite, PostgreSQL, MySQL, MariaDB and shared SQL storage, each
`updateSearchIndex` or `dropSearchIndex` checks the catalog revision it
read. If two servers rebuild the same revision, only one can publish it.
A delayed drop cannot remove a replacement created under the same name.
Updates preserve the public index ID. Dropping and recreating an index
assigns a new ID.

On `WriteConflict` (112), read `$listSearchIndexes` again. Check the ID
and current definition before deciding whether to retry. Upgrade every
server writing to the catalog before relying on this protection. Existing
indexes need no migration. Legacy HANA DocStore also checks revisions,
but concurrent writes still need verification on a live server.

### Checking and repairing a native vector index

For a named HNSW index, `$listSearchIndexes` checks the physical index
on PostgreSQL and MariaDB. MariaDB also checks the change queue and the
insert, update and delete triggers. A missing component produces
`status: "FAILED"` and `queryable: false`. These checks verify the presence
of the required objects. They cannot detect every missing vector or a
trigger whose contents have changed.

On MariaDB, a missing trigger can let a write bypass the queue. Approximate
queries then return an error to avoid stale results. Use `exact: true`
without `numCandidates` to search the source documents during repair.
To rebuild a named native index from the current collection, submit its
existing definition again. The public ID stays the same.

```javascript
const [index] = db.items.aggregate([
  { $listSearchIndexes: { name: "items_ann" } }
]).toArray()
if (index && !index.queryable) {
  db.runCommand({
    updateSearchIndex: "items",
    name: index.name,
    definition: index.latestDefinition
  })
}
db.items.aggregate([{ $listSearchIndexes: { name: "items_ann" } }])
```

Check for `READY` and `queryable: true` after rebuilding. Each explicit
native index update builds a replacement, even if the definition matches.
Allow space for both generations while the rebuild runs.

### Approximate search on MariaDB

Use the MySQL backend with [MariaDB Vector](https://mariadb.com/docs/server/reference/sql-structure/vectors/create-table-with-vectors)
on MariaDB 11.7 or later. The database user needs permission to create
and drop tables and triggers, and to read and write the index tables.
FerretDB requires a collection with its internal record ID column.
Create the collection first, then run these commands in a MongoDB shell.

```javascript
db.runCommand({
  createSearchIndexes: "items",
  indexes: [{
    name: "items_ann",
    type: "vectorSearch",
    definition: { fields: [
      { type: "vector", path: "embedding", numDimensions: 3,
        similarity: "cosine", indexingMethod: "hnsw" },
      { type: "filter", path: "tenantId" }
    ] }
  }]
})
db.items.aggregate([{ $vectorSearch: {
  index: "items_ann", path: "embedding", queryVector: [1, 0, 0],
  filter: { tenantId: "west" }, numCandidates: 100, limit: 5
} }])
```

Choose `cosine` or `euclidean` and 1 to 2,000 dimensions. Use a flat
index for `dotProduct`. FerretDB decodes numeric arrays and BSON subtype 9
embeddings and stores float32 vectors. It normalizes cosine inputs first.
Missing, malformed, wrong-sized and unrepresentable vectors are skipped,
as are zero vectors for cosine. The ranker scores the original BSON values.

Each named native index uses a separate vector table and a change queue.
Triggers store the latest document image or deletion marker for each
changed record in the same transaction as the write. Index creation
backfills existing documents. An approximate query applies queued changes
before reading neighbors. Allow disk space for queued documents per index
and extra latency on the first approximate read after a write burst.

Filtered searches examine up to 1,000 neighbors and count only matching
documents toward `numCandidates`. Selective filters may return fewer than
`limit` hits. For exhaustive search, replace `numCandidates` with
`exact: true`. Requests above 1,000 candidates use the exact ranker.
MySQL itself continues to support flat searches.

To test a dedicated MariaDB instance, set `TEST_MYSQL_URL` to its test
connection URI and run `TEST_MARIADB_VECTOR=1 bash build.sh unit`.
The flag requires native indexing to work. The storage test checks the
physical plan with `EXPLAIN`, rollback, concurrent inserts and cleanup.

### Approximate search on PostgreSQL

Run `CREATE EXTENSION vector` in the PostgreSQL database that stores FerretDB
data.
FerretDB's SQL role needs permission to create functions and indexes in
the schema holding the collection. Set `indexingMethod: "hnsw"` on the
vector field in a named search index definition and use `numCandidates`
in the query.

HNSW supports up to 2,000 dimensions and indexes numeric arrays
representable as float32 and BSON binary subtype 9 embeddings in float32,
int8, and packed-bit formats. FerretDB gets up to 1,000 candidates
from PostgreSQL and reranks them using the original vectors. Exact
requests, requests with more than 1,000 candidates, and non-cosine queries
with components outside the float32 range use the exact scan.
For a filtered approximate query, FerretDB checks the full MongoDB filter
before counting a vector toward `numCandidates`. The filtered query uses
a cursor that fetches up to 64 rows at a time. FerretDB decodes and ranks
accepted rows as they arrive. Reaching the candidate limit or encountering
a ranking error stops the scan. With pgvector 0.8 or
later it uses an iterative HNSW scan. Earlier versions search an initial
window of up to 1,000 candidates. Highly selective filters can return fewer
matches when the scan budget is exhausted. Use `exact: true` to rank every
matching vector.

Use `updateSearchIndex` with the same
definition to rebuild an older array-only HNSW index with binary support.

To run the native index and query regression, use a disposable PostgreSQL
server with pgvector available and enable `vector` in its test database
template. Then run:

```sh
TEST_POSTGRESQL_URL='postgresql://user:password@localhost/postgres' \
  TEST_POSTGRESQL_VECTOR=1 bash build.sh test-one '^Test(AggregateVectorSearchHNSW|TransactionVectorSearch)$' seq
```

See the [pgvector index documentation](https://github.com/pgvector/pgvector#hnsw).

### Comparing vector pairs in aggregation

Use `$similarityCosine`, `$similarityDotProduct`, or `$similarityEuclidean`
to compare equal-length arrays or BSON vectors directly. Array elements
can be numbers (including Decimal128) or booleans. For example,
`{ $similarityDotProduct: [[true, false], [2, 3]] }` returns 2 because
`true` contributes 1 and `false` contributes 0. Direct comparisons can
exceed 4,096 dimensions. Search index and query limits still apply to
`$vectorSearch`.

FerretDB validates the expression syntax when parsing the pipeline. It
evaluates both operands for each input document, then returns `null` if
either operand is missing or null. Otherwise it checks the vector lengths
before checking elements in the first and then the second vector. An empty
input stream skips these runtime checks.

```javascript
db.items.aggregate([
  {
    $project: {
      similarity: { $similarityCosine: ["$embedding", "$reference"] },
      distanceScore: {
        $similarityEuclidean: { vectors: ["$embedding", "$reference"], score: true }
      }
    }
  }
])
```

By default, the expressions return raw cosine similarity, dot product, or
Euclidean distance. Use `score: true` to return `(1 + value) / 2` for cosine and
dot product or `1 / (1 + distance)` for Euclidean distance. A dot-product score
can fall outside 0 to 1 if the vectors have magnitudes greater than one.
These expressions work without a search index.
[MongoDB similarity expression reference](https://www.mongodb.com/docs/manual/reference/operator/aggregation/similaritycosine/)

To scale a raw score with a logistic curve, use `$sigmoid`. For example,
`{ $set: { scaledScore: { $sigmoid: "$rawScore" } } }` maps a zero score to
`0.5` and approaches `0` and `1` for large negative and positive scores.
It accepts one numeric expression. Null or missing input returns null.

### Assign score metadata with `$score`

Use `$score` to attach a numeric result to each document as score
metadata. Use `$meta: "score"` to read it in a subsequent expression.
The default normalization is `none`. Use `sigmoid` for logistic scaling
or `minMaxScaler` to scale the scores across the stage's input.
`weight` defaults to 1 and can range from 0 to 1. The stage applies
the weight after normalization.

```javascript
db.items.aggregate([
  { $score: {
    score: "$rawScore", normalization: "sigmoid",
    weight: 0.75, scoreDetails: true
  } },
  { $set: { scaledScore: { $meta: "score" }, details: { $meta: "scoreDetails" } } }
])
```

Use `{ $sort: { relevance: { $meta: "score" }, _id: 1 } }` after `$score`
to rank documents without adding a score field. The metadata key sorts
in descending order. Here, `_id` breaks ties. Use `vectorSearchScore` in
the same sort syntax to order by the original vector score.

The optional details include the raw score and the final weighted score.
The `minMaxScaler` mode reads the entire input before emitting results
and returns zero when all input scores are equal.

### Combine rankings with `$rankFusion`

Put `$rankFusion` first in the collection pipeline. Each named input
pipeline selects documents from that collection and either contains a
`$sort` or starts with [`$search`](text-search.md), `$vectorSearch` or `$geoNear`. Each branch must
preserve the document fields. The stage merges results by `_id` and adds
`weight / (60 + rank)` for each branch that returned that document.
The default weight is 1. Equal scores sort by `_id`.

An aggregate collation applies to each supported input pipeline. Branch
sorting and rank ties use the same comparison rules. For example, with
`{ locale: "en", strength: 1, numericOrdering: true }`, a branch sorting
`A2`, `a02` and `A10` in ascending order assigns ranks 1, 1 and 3.
Fusion still identifies documents by their original `_id`. Every branch
must support the requested collation. A [search branch](text-search.md#collation-and-search-scores) retains
its analyzer settings and exact filters.

For tenant-scoped fusion, include the tenant predicate in each input
pipeline. This example uses a cosine vector index called `embeddings`
with `tenantId` configured as a filter field.

```javascript
db.items.aggregate([
  {
    $rankFusion: {
      input: {
        pipelines: {
          similar: [
            { $vectorSearch: {
              index: "embeddings", path: "embedding", queryVector,
              exact: true, limit: 20, filter: { tenantId }
            } }
          ],
          recent: [
            { $match: { tenantId } },
            { $sort: { updatedAt: -1 } },
            { $limit: 20 }
          ]
        }
      },
      combination: { weights: { similar: 2 } },
      scoreDetails: true
    }
  },
  { $project: {
    title: 1,
    score: { $meta: "score" },
    details: { $meta: "scoreDetails" }
  } },
  { $limit: 10 }
])
```

Supported branches use collection sorting, vector search, or geospatial
selection. Omit the `scoreDetails` projection when details are disabled.

### Combine scores with `$scoreFusion`

Put `$scoreFusion` first in the collection pipeline. Each branch preserves
document fields and provides score metadata through `$score`, [`$search`](text-search.md) or
`$vectorSearch`. The stage groups the results by `_id`, combines the
scores, and returns higher final scores first. Equal scores sort by `_id`.

The same collation rules apply to `$scoreFusion` branches, including
comparisons inside `$score` and `combination.expression`. For example,
`{ $cond: [{ $eq: ["$label", "ecole"] }, 3, 0] }` in a branch's
`$score.score` gives both `École` and `ECOLE` a score of 3 with English
strength 1. The combination expression uses branch score variables
such as `$$alpha` and has no access to the original document fields.

Select an input normalization of `none`, `sigmoid`, or `minMaxScaler`.
The default combination averages the weighted scores, counting an absent
branch as zero. The merge also floors negative branch scores at zero.
Sigmoid mode normalizes before applying weights. Min-max mode scales
each branch's weighted values.

```javascript
db.items.aggregate([
  {
    $scoreFusion: {
      input: {
        normalization: "sigmoid",
        pipelines: {
          relevance: [
            { $match: { tenantId } },
            { $score: { score: "$rawRelevance" } }
          ],
          freshness: [
            { $match: { tenantId } },
            { $score: { score: "$freshness" } }
          ]
        }
      },
      combination: { method: "avg", weights: { relevance: 2 } },
      scoreDetails: true
    }
  },
  { $project: {
    title: 1,
    score: { $meta: "score" },
    details: { $meta: "scoreDetails" }
  } },
  { $limit: 10 }
])
```

For a custom combination, use `method: "expression"` and reference the
normalized scores by branch name, such as
`expression: { $add: ["$$relevance", "$$freshness"] }`. Put any custom
weights inside that expression.

### Disk use in fusion pipelines

Both fusion stages buffer source documents, branch results and fused results.
Each buffer moves its documents and offset table to temporary files when
its estimated size exceeds 100 MiB. The estimate includes BSON document
sizes, score details and per-document overhead.

The stages also sort branch hits by `_id` and fused results by descending
score. Each sort writes batches of keys to disk when its estimated size
exceeds 100 MiB. FerretDB merges sorted batches in pairs, preserving branch
order for matching IDs and ascending `_id` order for equal final scores.
For `minMaxScaler`, FerretDB applies each branch's final bounds during the
merge, including to hits written before the bounds were known.

Inside a branch, `$vectorSearch` can spill batch winners and scores.
`$search` can spill synonym rules and alternatives, fuzzy expansions,
BM25 document frequencies, per-document match counters and score sorting.
`$geoNear` can spill matching documents and distance sorting. Equal scores or distances
retain branch input order. Branch [sorts and samples](aggregation-operations/aggregation-stages.md#sorting-and-sampling)
can also spill their buffers independently.

These limits apply separately to each buffer and sort. The current group
of hits for one ID and working data inside a branch can still use memory.
Pass `{ allowDiskUse: false }` to `aggregate()` to return a memory-limit
error instead of spilling. Close partially consumed cursors to release
their temporary files.

### Inspect fusion pipelines with explain

Run the aggregation with `db.items.explain("executionStats").aggregate(pipeline)`
to see the work done by each input branch. FerretDB reports
`nReturned` and `executionTimeMillisEstimate` beside each submitted stage
under the fusion stage's `input.pipelines` field. The fusion stage's own
`nReturned` measures how many fused results the next stage consumed.
Use the branch counters to see how much work ran before a downstream
`$limit`. When a fusion stage spills, its execution report includes
`usedDisk: true` and `spills`, the number of document buffers and initial
sorted batches written to disk. Intermediate merge passes do not add to this count.

## Tenant-scoped search in Meteor 3

For a shared collection on a FerretDB storage backend, store a `tenantId` on
each item and put the tenant predicate in `$vectorSearch.filter`. The stage
ranks only items belonging to that tenant. A later `$match` would let other
tenants' items occupy the top results before filtering.

Keep binary comparisons for string tenant identifiers. A locale that
ignores case or accents could make two distinct tenant IDs compare equal.
If labels need locale comparisons in the same pipeline, use a BSON ObjectId
for the tenant key and validate it against the authenticated membership.

This example uses three-dimensional embeddings. The server provisions
membership records in `tenantMemberships` and assigns `tenantId` when writing
items. Keep both fields under server control and load this method only on the
server. The client can select a tenant it belongs to.

```javascript
// server/tenant-vector-search.js
import { check } from 'meteor/check';
import { DDPRateLimiter } from 'meteor/ddp-rate-limiter';
import { Meteor } from 'meteor/meteor';
import { Mongo } from 'meteor/mongo';

const Items = new Mongo.Collection('vectorItems');
const Memberships = new Mongo.Collection('tenantMemberships');

Meteor.methods({
  async 'items.vectorSearch'(tenantId, queryVector) {
    check(tenantId, String);
    check(queryVector, [Number]);

    if (!this.userId) {
      throw new Meteor.Error('not-authorized');
    }
    if (!tenantId || queryVector.length !== 3 ||
        !queryVector.every(Number.isFinite) ||
        !queryVector.some(value => value !== 0)) {
      throw new Meteor.Error('invalid-argument', 'Provide a tenant and a finite nonzero 3D vector.');
    }

    const membership = await Memberships.findOneAsync(
      { tenantId, userId: this.userId },
      { fields: { _id: 1 } },
    );
    if (!membership) {
      throw new Meteor.Error('not-authorized');
    }

    return Items.rawCollection().aggregate([
      {
        $vectorSearch: {
          path: 'embedding',
          queryVector,
          exact: true,
          limit: 5,
          filter: { tenantId },
        },
      },
      { $project: { _id: 1, title: 1 } },
    ], { maxTimeMS: 2000, collation: { locale: 'simple' } }).toArray();
  },
});

DDPRateLimiter.addRule({
  type: 'method',
  name: 'items.vectorSearch',
  userId: userId => Boolean(userId),
}, 10, 10000);
```

Await `Meteor.callAsync('items.vectorSearch', selectedTenantId, [0.2, 0.5, 0.8])`
from the client and handle a rejected call in the UI.

### Tenant isolation with the Amazon DocumentDB proxy

DocumentDB 8.0's documented `$vectorSearch` parameters do not include
`filter`. The 5.0 translator rejects it explicitly. Use a collection and
cosine HNSW index per tenant so each search ranks a single tenant's items.
Provision the collections and indexes ahead of time, and store each
tenant's collection name as `vectorCollection` in its server-managed
membership records. Include `vectorCollection: 1` in the membership lookup's
projection. Keep the validation and authorization above, then replace the
aggregation with the following code inside the method.

```javascript
if (!membership.vectorCollection) {
  throw new Meteor.Error('search-unavailable');
}

return Items.rawDatabase().collection(membership.vectorCollection).aggregate([
  {
    $vectorSearch: {
      index: 'embedding_hnsw',
      path: 'embedding',
      queryVector,
      numCandidates: 40,
      limit: 5,
    },
  },
  { $project: { _id: 1, title: 1 } },
], { maxTimeMS: 2000 }).toArray();
```

Use the same index name on each tenant collection and route writes to that
collection using the same server-owned mapping.
[Amazon DocumentDB 8.0 vector search parameters](https://docs.aws.amazon.com/documentdb/latest/devguide/vectorSearch.html)

## Amazon DocumentDB

See [Amazon DocumentDB 8.0 setup](amazon-documentdb.md) for the proxy command,
TLS and connection settings.

- DocumentDB 8.0 accepts the supported MongoDB `$vectorSearch` fields directly.
  Create the corresponding HNSW vector index in DocumentDB. Use
  `--proxy-documentdb8` if clients send BSON subtype 9 query vectors.
  The proxy converts them to numeric arrays while retaining the native stage
  and its search options.
- For DocumentDB 5.0, add `--proxy-documentdb5`. FerretDB translates
  `$vectorSearch` to `$search.vectorSearch` for approximate cosine HNSW queries.
  It maps `queryVector` to `vector`, `limit` to `k` and `numCandidates` to
  `efSearch`. Create a cosine HNSW vector index on `path` first. The classic AWS
  stage selects by path and similarity, so it cannot use MongoDB's `index` name
  to disambiguate indexes. Use one matching index per path. The translator
  rejects prefilters and exact queries because the classic HNSW syntax cannot
  preserve their semantics. It requires `limit <= numCandidates <= 1000`
  and a finite, nonzero query vector with at most 2,000 dimensions. FerretDB
  converts BSON subtype 9 query vectors to numeric arrays for the classic stage.

Both proxy modes convert BSON subtype 9 in the `vector` field of an
explicit AWS `$search.vectorSearch` stage. This preserves the application's
distance metric and index-specific options, including IVFFlat `probes`.
The proxy leaves score metadata expressions unchanged.

Both proxy modes also apply their conversion when a client wraps the
aggregation in an `explain` command. FerretDB forwards the requested
verbosity and returns the upstream plan.

The proxy translates MongoDB `createSearchIndexes` definitions of type
`vectorSearch` to DocumentDB `createIndexes` with `vectorOptions`. Each
definition needs one vector field with 1 to 2,000 dimensions. The
translation defaults to HNSW. Explicit flat indexing, quantization,
and filter fields are rejected. The DocumentDB 5.0 proxy accepts
cosine for this translation. The 8.0 proxy also accepts Euclidean
distance and dot product.

A successful command returns `indexesCreated` with the created index
names. Start with `$listSearchIndexes` using either an empty document or
a `name` filter to discover vector indexes. FerretDB reads the AWS
`listIndexes` cursor and can apply `$match`, `$sort`, `$project`,
`$skip`, and `$limit` to the vector definitions before returning one batch.
These stages support simple collation.
Listings include names and field definitions. Atlas IDs and build status
are unavailable. Use AWS index commands to remove these indexes.
 [AWS vector search documentation](https://docs.aws.amazon.com/documentdb/latest/devguide/vector-search.html)
