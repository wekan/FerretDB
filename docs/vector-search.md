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

FerretDB scans the collection and ranks matching embeddings by cosine similarity
in the shared aggregation engine. This works independently of the storage
engine or installed extensions. Ranking retains up to `limit` documents in
memory and scans every eligible document. Numeric arrays must have the same size
as the query vector, with 1 to 4,096 dimensions. Missing, invalid and
zero-length or zero-magnitude stored vectors are skipped. A filter applies
before ranking. Later pipeline stages operate on the ranked results.

An approximate request with `numCandidates` also uses exact ranking. The optional
`index` field is accepted for query compatibility and has no effect on ranking.
Atlas Search index management, BSON binary vectors, other similarity metrics and
`$meta: "vectorSearchScore"` are outside the local stage's supported features.

## Tenant-scoped search in Meteor 3

For a shared collection on a FerretDB storage backend, store a `tenantId` on
each item and put the tenant predicate in `$vectorSearch.filter`. The stage
ranks only items belonging to that tenant. A later `$match` would let other
tenants' items occupy the top results before filtering.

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
    ], { maxTimeMS: 2000 }).toArray();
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

Run FerretDB in proxy mode on a host with network access to the DocumentDB
cluster. Use the cluster endpoint and the AWS CA bundle to verify the upstream
TLS connection.

```sh
ferretdb --mode=proxy \
  --proxy-addr=CLUSTER_ENDPOINT:27017 \
  --proxy-tls-ca-file=/path/to/global-bundle.pem
```

Applications connect to the FerretDB listener with valid DocumentDB credentials.
Use `directConnection=true` to keep the driver on the proxy and
`retryWrites=false` for DocumentDB. Configure listener TLS separately if clients
connect over a network. The proxy uses one upstream connection per client
connection. Proxy mode does not start a local storage backend.

- DocumentDB 8.0 accepts the supported MongoDB `$vectorSearch` fields directly.
  Create the corresponding HNSW vector index in DocumentDB.
- For DocumentDB 5.0, add `--proxy-documentdb5`. FerretDB translates
  `$vectorSearch` to `$search.vectorSearch` for approximate cosine HNSW queries.
  It maps `queryVector` to `vector`, `limit` to `k` and `numCandidates` to
  `efSearch`. Create a cosine HNSW vector index on `path` first. The classic AWS
  stage selects by path and similarity, so it cannot use MongoDB's `index` name
  to disambiguate indexes. Use one matching index per path. The translator
  rejects prefilters and exact queries because the classic HNSW syntax cannot
  preserve their semantics. It requires `limit <= numCandidates <= 1000`.

Search indexes on AWS are managed with the DocumentDB `createIndexes` command
and its `vectorOptions` field. [AWS vector search documentation](https://docs.aws.amazon.com/documentdb/latest/devguide/vector-search.html)
