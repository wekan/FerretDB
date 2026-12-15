---
sidebar_position: 2
---

# Aggregation stages

Aggregation stages are a series of one or more processes in a pipeline that acts upon the returned result of the previous stage, starting with the input documents.

| Supported aggregation stages | Description                                                                                           |
| ---------------------------- | ----------------------------------------------------------------------------------------------------- |
| `$count`                     | Returns the count of all matched documents in a specified query                                       |
| [`$fill`](#fill)             | Populates null or missing values within each partition                                                 |
| `$group`                     | Groups documents based on specific value or expression and returns a single document for each group   |
| `$limit`                     | Limits specific documents and passes the rest to the next stage                                       |
| `$match`                     | Acts as a `find` operation by only returning documents that match a specified query to the next stage |
| `$project`                   | Specifies the fields in a document to pass to the next stage in the pipeline                          |
| `$skip`                      | Skips a specified `n` number of documents and passes the rest to the next stage                       |
| `$sort`                      | Sorts and returns all the documents based on a specified order                                        |
| `$unset`                     | Specifies the fields to be removed/excluded from a document                                           |
| `$unwind`                    | Deconstructs and returns a document for every element in an array field                               |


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
