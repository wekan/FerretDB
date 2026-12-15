---
sidebar_position: 2
---

# Aggregation stages

Aggregation stages are a series of one or more processes in a pipeline that acts upon the returned result of the previous stage, starting with the input documents.

| Supported aggregation stages | Description                                                                                           |
| ---------------------------- | ----------------------------------------------------------------------------------------------------- |
| `$count`                     | Returns the count of all matched documents in a specified query                                       |
| [`$densify`](#densify)       | Generates documents for missing values in a numeric or date sequence                                 |
| [`$fill`](#fill)             | Populates null or missing values within each partition                                                 |
| [`$graphLookup`](#graph-lookup) | Traverses links in a collection recursively                                                          |
| `$group`                     | Groups documents based on specific value or expression and returns a single document for each group   |
| `$limit`                     | Limits specific documents and passes the rest to the next stage                                       |
| `$match`                     | Acts as a `find` operation by only returning documents that match a specified query to the next stage |
| `$project`                   | Specifies the fields in a document to pass to the next stage in the pipeline                          |
| `$skip`                      | Skips a specified `n` number of documents and passes the rest to the next stage                       |
| `$sort`                      | Sorts and returns all the documents based on a specified order                                        |
| `$unset`                     | Specifies the fields to be removed/excluded from a document                                           |
| `$unwind`                    | Deconstructs and returns a document for every element in an array field                               |


## Densify

Use `$densify` to generate records for missing positions in numeric or date
sequences. The stage preserves the original documents and gives generated
documents the densified field and their partition fields.

```javascript
db.readings.aggregate([
  {
    $densify: {
      field: "recordedAt",
      partitionByFields: ["deviceId"],
      range: { step: 1, unit: "hour", bounds: "partition" }
    }
  },
  { $sort: { deviceId: 1, recordedAt: 1 } }
])
```

- `"partition"` uses each partition's own range and requires
  `partitionByFields`. `"full"` uses the full input range.
- Explicit `[lower, upper]` bounds include the lower bound and exclude the
  upper bound. Equal bounds generate no records. Ordered numeric bounds
  and their step must have the same BSON numeric type.
- Use a positive numeric step. Date sequences require a whole step and
  a time unit from `millisecond` through `year`. Calendar steps use UTC,
  with month, quarter and year steps clamping the day to the destination month.

Documents with missing or null sequence values pass through. The shared
aggregation engine buffers the input and allows up to 500,000 generated
documents per stage. Include a final `$sort` when result order matters.

[MongoDB `$densify` reference](https://www.mongodb.com/docs/manual/reference/operator/aggregation/densify/)

## Fill

Use `$fill` to populate null or missing fields in aggregation results. For
example, fill missing sensor readings within each device's sequence:

```javascript
db.readings.aggregate([
  {
    $fill: {
      partitionByFields: ["deviceId"],
      sortBy: { recordedAt: 1 },
      output: {
        temperature: { method: "linear" },
        status: { method: "locf" },
        retries: { value: 0 }
      }
    }
  },
  { $sort: { deviceId: 1, recordedAt: 1 } }
])
```

- `value` uses a literal or an aggregation expression evaluated against the
  input document.
- `locf` carries the last non-null value forward. Missing values before the
  first observation become null.
- `linear` interpolates finite numbers by their positions in the sorted
  partition. It requires a single sort field with unique values within
  each partition. Gaps without observations on both sides become null.

Use either `partitionByFields` or `partitionBy` (an expression). Omit both to
use one partition. Both methods require `sortBy`. Use a final `$sort` when the
result needs a particular order. The shared aggregation engine buffers the
input for partitioning and leaves stored documents as they were.

[MongoDB `$fill` reference](https://www.mongodb.com/docs/manual/reference/operator/aggregation/fill/)


## Graph lookup

Use `$graphLookup` to follow links across documents in another collection
in the same database. This example starts at each employee's manager and
follows active managers up the reporting chain:

```javascript
db.employees.aggregate([
  {
    $graphLookup: {
      from: "employees",
      startWith: "$managerId",
      connectFromField: "managerId",
      connectToField: "_id",
      as: "managementChain",
      maxDepth: 4,
      depthField: "hops",
      restrictSearchWithMatch: { active: true }
    }
  }
])
```

The first match has depth zero. Use `maxDepth: 0` for direct matches only.
An array in `startWith` or `connectFromField` supplies multiple links.
The traversal visits each matching document once, even when links converge
or form cycles. The query filter applies before following links, so
excluded documents cannot lead the search to other documents.
Treat the result array as unordered.

FerretDB scans the foreign collection and builds an in-memory lookup index.
The per-stage limit is 100 MiB of encoded foreign documents and estimated
index overhead. Large traversals that exceed this limit return an error.
The output document is also subject to the BSON size limit.

[MongoDB `$graphLookup` reference](https://www.mongodb.com/docs/manual/reference/operator/aggregation/graphlookup/)
