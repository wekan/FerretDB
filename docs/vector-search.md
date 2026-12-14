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
