# Local text search

Start the pipeline with `$search` for ranked documents or `$searchMeta` for
counts alone. FerretDB scans the collection in its local aggregation engine.
No index setup is needed. Omit `index` or use `"default"`. Proxy connections
depend on the upstream server's own search capabilities.

```javascript
const text = {
  path: ["title", "comments.body"],
  query: "release notes",
  matchCriteria: "all"
};

db.articles.aggregate([
  { $search: { text, count: { type: "total" } } },
  { $limit: 5 },
  { $project: {
    title: 1,
    relevance: { $meta: "searchScore" },
    matches: "$$SEARCH_META.count.total"
  } }
]);

db.articles.aggregate([{ $searchMeta: { text, count: { type: "total" } } }]);
```

The first query returns up to five hits containing both terms, which can
occur in different fields. The second returns one count document even when
there are no matches. The default count key is `lowerBound`. The scan computes
an exact count even above an optional positive lower-bound threshold.

**Counts include every match before later filters or limits.** For shared
collections, apply the tenant filter immediately after search, before limiting
or combining results. Compute tenant counts with `$count` after that filter.
Keep collection-wide search metadata out of tenant responses.

Both `path` and `query` accept a string or an array of strings. Dotted paths
traverse arrays. The analyzer lowercases runs of Unicode letters, numbers
and marks. The default `matchCriteria` is `"any"`. Stemming, synonyms, fuzzy
queries and custom analyzers are unavailable.

Each distinct matching term contributes the square root of its frequency.
FerretDB divides the sum by the square root of the total token count across
the selected fields. Higher scores come first and ties retain input order.
Scores can differ from Atlas Search. Matching documents can spill to disk
with `allowDiskUse: true`. Scores and offsets remain in memory.

Project metadata from hits before replacing or grouping documents.
A [fusion pipeline](vector-search.md) can use a text branch alongside a
vector branch in `$rankFusion` or `$scoreFusion`. Read the combined result
with `{ $meta: "score" }`. Individual search counts stay in their branch.
