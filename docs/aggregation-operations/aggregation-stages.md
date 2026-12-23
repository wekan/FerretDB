---
sidebar_position: 2
---

# Aggregation stages

Aggregation stages are a series of one or more processes in a pipeline that acts upon the returned result of the previous stage, starting with the input documents.

| Supported aggregation stages | Description                                                                                           |
| ---------------------------- | ----------------------------------------------------------------------------------------------------- |
| [`$changeStream`](#change-streams) | Observes committed document changes on supported collection and database scopes                                         |
| `$count`                     | Returns the count of all matched documents in a specified query                                       |
| [`$densify`](#densify)       | Generates documents for missing values in a numeric or date sequence                                 |
| [`$documents`](#documents)   | Supplies source documents to a collectionless pipeline                                               |
| [`$fill`](#fill)             | Populates null or missing values within each partition                                                 |
| [`$geoNear`](#geo-near)       | Orders points by distance from a specified location                                                  |
| [`$graphLookup`](#graph-lookup) | Traverses links in a collection recursively                                                          |
| `$group`                     | Groups documents based on specific value or expression and returns a single document for each group   |
| `$limit`                     | Limits specific documents and passes the rest to the next stage                                       |
| [`$lookup`](#lookup)         | Joins documents from another collection using field equality or a pipeline                            |
| `$match`                     | Acts as a `find` operation by only returning documents that match a specified query to the next stage |
| `$project`                   | Specifies the fields in a document to pass to the next stage in the pipeline                          |
| [`$sample`](#sorting-and-sampling) | Selects a random sample without replacement |
| `$skip`                      | Skips a specified `n` number of documents and passes the rest to the next stage                       |
| `$sort`                      | Sorts and returns all the documents based on a specified order                                        |
| `$unset`                     | Specifies the fields to be removed/excluded from a document                                           |
| `$unwind`                    | Deconstructs and returns a document for every element in an array field                               |


## Sorting and sampling

When FerretDB executes an aggregation `$sort` locally, it buffers documents
and compound keys separately. With `allowDiskUse: true`, each buffer can
spill independently after its estimated size exceeds 100 MiB. The merge
uses the same field directions, array keys and score metadata as the
in-memory sort. Add a unique final key such as `_id` for deterministic ties
across query plans. Backend sorts can have different resource limits.

`$sample` retains up to the requested number of documents in a reservoir.
The reservoir can spill when a new document or a larger replacement takes
it over 100 MiB. On disk, replacements append data and update the selected
offset. The final shuffle exchanges offsets. Superseded records occupy
temporary disk space until the cursor closes.

With `allowDiskUse: false`, exceeding a buffer limit returns a memory-limit
error. These rules also apply inside fusion branches.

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

## Legacy BSON undefined values

The following examples use three rows ordered by `_id` with values
`2`, BSON `undefined`, and `6`. The middle row contains the deprecated
BSON type 6. Some drivers convert JavaScript `undefined` to null or omit
the field, so use a driver that can write the BSON type explicitly.

| Operation | Result |
| --- | --- |
| `$min` and `$max` over the group or full window | `2` and `6` |
| `$minN` and `$maxN` with `n: 4` | `[2, 6]` and `[6, 2]` |
| `$firstN` and `$lastN` with `n: 4`, or `$push` | `[2, undefined, 6]` |
| `$fill` with `method: "locf"`, or window `$locf` | `[2, 2, 6]` |
| Linear fill at equally spaced positions | `[2, 4, 6]` |
| `$fill` with `value: 7` | `[2, 7, 6]` |
| Default `$unwind` | Two rows with values `2` and `6` |

For a window containing only the middle row, `$min` and `$max` return
null and the ranked array operators return empty arrays. With
`preserveNullAndEmptyArrays: true`, `$unwind` keeps the undefined field
and sets the requested array index to null.

### Group keys

With `_id: "$v"`, `$group` combines missing and null values into one
group. BSON undefined and the empty array each form a separate group.
Constant keys can also be BSON values such as Decimal128, MinKey,
MaxKey, Symbol or undefined.

Arrays in a group key evaluate field references and expressions for
each input document, including nested arrays. In this example the
first element is the value of `v` and the second is the string `"$v"`.

```javascript
db.items.aggregate([
  { $group: { _id: ["$v", { $literal: "$v" }], count: { $sum: 1 } } }
])
```

Wrap the entire array in `$literal` to keep all its elements unchanged.

FerretDB checks group key syntax before reading documents. A constant
such as `{ $size: 1 }` fails even on an empty collection. Expressions
that depend on a field run when a document reaches the group.

```javascript
db.orders.aggregate([
  { $group: {
    _id: { $size: { $ifNull: ["$items", "$backupItems"] } },
    orders: { $sum: 1 }
  } }
])
```

If `items` is an array, its length determines the group even if
`backupItems` is missing. If both fields are missing, `$size` raises
error 17124 when it processes that order.

### Missing values in computed documents

For an input document `{ _id: 1, items: [7] }`, the expression
`{ $arrayElemAt: ["$items", 5] }` returns a missing value. The table
uses `expr` for that expression. A missing field path behaves the same way.

| Expression | Result |
| --- | --- |
| `{ $group: { _id: { v: expr } } }` | `{ _id: { v: null } }` |
| `{ $group: { _id: { v: expr, n: "$_id" } } }` | `{ _id: { n: 1 } }` |
| `{ $group: { _id: { sub: { v: expr } } } }` | `{ _id: { sub: {} } }` |
| `{ $replaceRoot: { newRoot: { v: expr } } }` | `{}` |
| `{ $replaceWith: { v: [expr] } }` | `{ v: [null] }` |

Explicit nulls remain in the output. Arrays keep their element positions.

## Selection counts in buckets

For `$firstN`, `$lastN`, `$minN`, `$maxN`, `$topN` and `$bottomN`,
use a positive integer for `n`. The two stages check it at different times.

| Stage | Count expression | Behavior |
| --- | --- | --- |
| `$bucketAuto` | `"$min"` or another field reference | Error 4544714 before the first document |
| `$bucketAuto` | Constant string, fractional number or zero | Error 5787902, 5787903 or 5787908 respectively when a bucket forms |
| `$bucket` | Invalid constant such as zero | Error 7548606 even on an existing empty collection. An absent collection returns no rows |
| `$bucket` | Expression using the bucket key | Error 7548607 if the evaluated count is invalid for a populated bucket |

For example, this stage keeps up to two readings per automatic bucket.
The count folds to a constant while the input varies by document.

```javascript
{ $bucketAuto: {
  groupBy: "$value",
  buckets: 4,
  output: { samples: { $firstN: { input: "$value", n: { $add: [1, 1] } } } }
} }
```

### Error order and fractional counts

Both bucket stages evaluate constant expressions in `n` before `input`
or `output`, regardless of BSON field order. For example, with
`{ $firstN: { input: { $sqrt: -1 }, n: { $divide: [1, 0] } } }`,
the division error takes precedence. With `n: 0`, the square root
error occurs before the numeric count check. With `n: "$min"`,
`$bucketAuto` rejects the field reference first.

FerretDB follows MongoDB 8.0.40 and requires integral counts. Reference
tests found these differences in MongoDB 9.0.9 for constant counts in
`$group` and `$bucket`:

| Operators | MongoDB 9.0.9 observations |
| --- | --- |
| `$firstN`, `$lastN`, `$topN`, `$bottomN` | Double `1.9` and Decimal128 `1.2` selected one element. Double `2.1` and Decimal128 `1.5` failed. |
| `$minN`, `$maxN` | All four fractional counts failed. |

Both versions rejected these fractions in `$bucketAuto` and when
`$group` read the count from a group key. Use a positive integer
for portable results.

## Input order in `$bucketAuto`

The `groupBy` sort determines bucket membership and boundaries.
Within each bucket, `$first`, `$last`, `$firstN`, `$lastN`, `$push`,
`$concatArrays` and `$mergeObjects` use the order in which documents
entered the stage. Use a preceding `$sort` with a unique tie breaker
when the order matters. Ranked accumulators such as `$top` use their
own `sortBy`.

```javascript
db.readings.aggregate([
  { $sort: { _id: 1 } },
  { $bucketAuto: {
    groupBy: "$value",
    buckets: 2,
    output: {
      readings: { $push: "$value" },
      firstSeen: { $first: "$value" },
      lowest: { $min: "$value" }
    }
  } }
])
```

For values `[6, 3, 4, 1, 5, 2]` in ascending ID order, the lower bucket
contains `[3, 1, 2]`. Its first reading is 3 and its lowest is 1.
The upper bucket contains `[6, 4, 5]`.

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
- `linear` interpolates finite numbers by the distance between their sort
  values. It requires one numeric or date sort field with unique values within
  each partition. Gaps without observations on both sides become null.

Use either `partitionByFields` or `partitionBy` (an expression). Omit both to
use one partition. The `locf` method uses input order if `sortBy` is omitted.
Use a final `$sort` when the
result needs a particular order. The shared aggregation engine buffers the
input for partitioning and leaves stored documents as they were.

For example, `output: { "sensor.status": { method: "locf" } }` writes
inside `sensor`. Missing or scalar parents become objects. Numeric path
components name fields. When the path crosses an array, the expression
collects the matching values and writes the entire result into each element,
preserving nested arrays. For example, filling `a.b` with `{ value: 9 }`
on `{ a: [{ b: 5 }, 6] }` produces `{ a: [{ b: [5] }, { b: [5] }] }`.
The collected array is non-null, so the fallback does not run.

Method outputs run before value expressions. A parent path and its child
can appear in different groups. Within a group they conflict (error 40176
for values or 6307900 for methods).

Methods order partitions by key using the aggregation collation and group
missing keys with null. An array returned directly by `partitionBy` raises
error 14. An object key may contain an array. A stage with only `value`
outputs keeps input order and skips partitioning and sorting.

Use the `$linearFill` and `$locf` window operators to keep the source field
and write the result to a separate field.

```javascript
db.readings.aggregate([
  { $setWindowFields: {
    partitionBy: "$station",
    sortBy: { recordedAt: 1 },
    output: {
      interpolated: { $linearFill: "$value" },
      lastObserved: { $locf: "$value" }
    }
  } }
])
```

These operators supply their own window bounds. Leading missing values become
null. Trailing missing values stay null with `$linearFill` and take the last
observation with `$locf`.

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
Decimal128 depth limits must be non-negative whole numbers. Equivalent
numeric link values match across BSON numeric types in memory and on disk.
An array in `startWith` or `connectFromField` supplies multiple links.
A missing `startWith` result supplies no link. Explicit null and missing
values inside a `startWith` array expression match null foreign keys.
In dotted paths, `connectFromField` follows a canonical index such as `0`
through an array. Matching `connectToField` also checks document fields
named `0` within that array. A component such as `01` is a field name.
The traversal visits each matching document once, even when links converge
or form cycles. The query filter applies before following links, so
excluded documents cannot lead the search to other documents. The stage
validates `restrictSearchWithMatch` before reading the foreign collection.
This filter rejects the `$where` and `$text` query extensions.
Treat the result array as unordered.

FerretDB scans the foreign collection and starts with an in-memory lookup
index. When encoded documents and estimated index overhead exceed 100 MiB,
the index moves to a temporary file. This works with any storage
backend. Set `allowDiskUse: false` on the aggregate command to return an error
at that threshold. The server removes the temporary file when it closes the
cursor. The output document remains subject to the BSON size limit.

[MongoDB `$graphLookup` reference](https://www.mongodb.com/docs/manual/reference/operator/aggregation/graphlookup/)


## Geo near

A GeoJSON `near` point may omit `crs` or name `EPSG:4326` or
`urn:ogc:def:crs:OGC:1.3:CRS84`. Malformed declarations, unknown systems,
and MongoDB's strict-winding polygon CRS return error code 2.
A standalone GeoJSON Point may supply coordinates as an array or an ordered
document. Positions inside lines, polygon rings, and MultiPoints must be
arrays.
Legacy coordinate arrays and documents supplied as `near` require exactly
two numeric values. Stored legacy points may contain trailing values.
A GeoJSON origin requires a `2dsphere` index on the selected field.
When a `2d` index is present on a different field, set `key` to the
`2dsphere` field. Implicit field selection checks `2d` indexes first.
Hidden geospatial indexes also participate in implicit field selection. Set
`key` explicitly when a hidden index would select a different field.
A compound index contributes its first geospatial field to implicit selection.
A compound `2d` index has exactly one `2d` field, which must come first.
The `min` and `max` bounds accept Decimal128. The numeric `bits` option
truncates toward zero and must then be between 1 and 32.
It accepts `sparse: true`. Missing, null, and empty-array locations
are excluded from a `$geoNear` scan, even if other indexed fields exist.
Scalar locations and empty objects are also skipped. A `2d` index can
accept objects containing named coordinate pairs, but `$geoNear` skips
those objects. Store multiple locations in an array of coordinate pairs
to rank them and return the nearest original pair in `includeLocs`.
If custom `2d` bounds permit points outside valid longitude and latitude,
spherical queries skip those points. Planar queries still use them.
Planar axis-aligned points at a distance boundary are included even when
floating-point subtraction rounds their reported distance slightly past it.
Geospatial index types cannot be mixed with one another or with text or
hashed keys in the same index.
Without a hint, a non-leading geospatial field requires an indexable
predicate on the leading field, such as an equality or range comparison,
`$type`, `$mod`, `$all`, or a value comparison inside `$elemMatch`.
An object `$elemMatch` on an ancestor array can supply the predicate
when it matches the indexed child path. Each branch of a disjunction
must supply a predicate on the leading field.
An unhinted query cannot rely on `$expr` alone when the leading path
traverses an array in an indexed document. FerretDB checks current index
members before applying the query filter, including for dotted paths.
If no other predicate or index supplies a plan, both execution and
`queryPlanner` explain return error 291. When every unhinted plan depends
on `$expr` bounds, planning can scan the collection to check for arrays.
It does not evaluate the query or calculate distances during this check.
On SQLite, native PostgreSQL, MySQL, MariaDB and shared SQL storage,
a compound `2dsphere` index remembers when an indexed document contains
an array along the leading ordinary path. For a partial index,
only documents matching the partial filter contribute. For example, with
`partialFilterExpression: { active: true }`, an inactive document with an
array prefix and a location sets the flag when it becomes active. Making
it inactive again leaves the flag set.

The restriction survives updates, deletes, and restarts. Drop and recreate
the index to recalculate it. SQLite index formats 7 and 8 initialize history
from existing documents for ordinary and partial indexes respectively.
Upgrading from format 7 preserves ordinary index history.

Native PostgreSQL creates a small history table per affected index. When
opening an older database, FerretDB scans each affected collection under a
shared table lock to initialize missing history. Writes can wait for this
scan. Rolling back a write also rolls back its history change.

MySQL and MariaDB store the flag in the index catalog. Opening an older
database initializes missing flags from the collection under an exclusive
catalog lock. Writes that can set a new flag take the same lock and commit
the flag with the document. These backends also retain the collation of
new indexes for planning. Recreate indexes whose collation was lost on
older versions.

Shared SQL storage keeps the flag in the index definition. Startup checks
older definitions under the collection write lock and reads the documents
in batches. This can delay writes during the first upgrade. Subsequent
writes update the flag in the document transaction. Repeating the same
`createIndexes` request preserves the flag. Local tests cover Turso and
DuckDB.

Arrays removed before tracking began cannot be recovered. Other backends
use current documents only.

When the leading field is itself a `2dsphere` key, use spherical
`$geoWithin` or `$geoIntersects` on that field. Array equality and
planar shapes do not make a later geospatial key eligible.
A partial index with a default-winding `$geoWithin` Polygon or MultiPolygon
filter can be eligible when each query polygon fits within an index filter
component. Polygon holes affect containment. Shared boundaries may prevent
FerretDB from proving containment. A non-simple index collation does not
affect geometry containment under a simple query collation. If eligibility
requires comparing different polygons and either uses strict winding,
FerretDB returns error `7323500`, matching MongoDB 8.0. Identical filters
can still use the index. With simple query collation,
comparisons to strings, documents, or arrays on the leading field of a
non-simple index cannot supply that predicate. Every `$in` value must be
compatible, while `$all` can use a compatible member. Numeric comparisons,
`$type`, and regex predicates can still qualify.
A hint on a compound `2dsphere` index can produce an ordinary index scan
when no eligible predicate constrains its leading field. This includes
queries where only `$expr` constrains a currently multikey prefix. A
separate equality predicate on the same field can still provide bounds.
If the ordinary scan has no matching index members, it returns an empty
result. If that scan finds a matching indexed document, execution returns error `9911902`
because the document has no distance metadata. Planner-only explain can
succeed in this case. With a version-1 `2dsphere` index, a missing
geospatial field can still produce an index entry. Version-1 indexes
reject explicit null and empty-array locations. They accept legacy pairs
and GeoJSON Point, LineString, and Polygon. Multi-geometries and geometry
collections require a newer index version. Versions 2 and 3 omit
documents with no indexed geospatial location. Setting `sparse: true`
does not change these membership rules. `2dsphereIndexVersion` accepts
versions 1, 2, and 3. MongoDB 8.0 checks whether the numeric value represents a whole version
at double precision.

The command's collation applies to string comparisons in `$geoNear.query`
and to constant expressions for the origin and distance limits. For
`find` with `$near` or `$nearSphere`, it applies to the other predicates.
Distances and the original spelling of returned values stay unchanged.
A partial geospatial index whose filter compares strings requires a
matching collation and a query that implies the partial filter.

```javascript
const locale = { locale: "en", strength: 1, numericOrdering: true };
db.places.createIndex({ loc: "2dsphere" }, {
  collation: locale, partialFilterExpression: { status: { $gte: "open10" } }
});
db.places.aggregate([{ $geoNear: {
  near: { type: "Point", coordinates: [0, 0] },
  key: "loc", distanceField: "distance", spherical: true,
  query: { label: "ecole", status: { $gte: "OPEN10" } }
} }], { collation: locale });
```

This includes `École` with status `Open11` and excludes `ECOLE` with
status `open2` because the numeric suffix sorts before 10.

FerretDB validates `$geoNear.query` during planning, even for an empty
collection. If `key` is omitted, it first resolves the geospatial field
from the collection's indexes. Point shape and spherical coordinates are
validated after field selection. Query expression variables are resolved
after that step. An undefined variable returns error `17276` once the
geospatial field is known. A valid `$text` predicate cannot be combined
with `$geoNear`. An existing text index, including a hidden one, produces
error 2. A missing text index produces error 27.

With `allowDiskUse: true`, `$geoNear` spills matching documents and
distance keys to temporary files when either buffer exceeds its own
estimated 100 MiB limit. With `allowDiskUse: false`, exceeding a limit
returns a memory-limit error. Results with equal distances retain input
order. The distance multiplier affects the output field only.

Use `$geoNear` as the first stage to find nearby points. Create a geospatial
index on the location field:

```javascript
db.places.createIndex({ location: "2dsphere" })
db.places.aggregate([
  {
    $geoNear: {
      key: "location",
      near: { type: "Point", coordinates: [24.9384, 60.1699] },
      query: { open: true },
      maxDistance: 5000,
      distanceField: "proximity.meters",
      includeLocs: "proximity.location"
    }
  },
  { $limit: 10 }
])
```

GeoJSON uses longitude followed by latitude. A GeoJSON query point returns
meters. A legacy pair such as `[24.9384, 60.1699]` returns radians when
using spherical distance. A `2d` index uses planar coordinate units by
default. Set `spherical: true` to use radians with a `2d` index. Distance
bounds apply before `distanceMultiplier` scales the reported value.

Create a `2d` index with `min` and `max` to configure the coordinate range on
both axes. FerretDB checks existing locations when building the index and
checks the resulting document on inserts and updates, including upserts.
The same checks apply to `2dsphere` indexes. They validate legacy
longitude and latitude pairs and GeoJSON geometry, including locations
reached through a dotted path into an array of documents. Use GeoJSON
`MultiPoint` for several points at the indexed field itself. Missing, null,
and empty array locations are allowed. Invalid `2dsphere` locations return
error code `16755` when creating an index or writing a document.
Partial indexes check only documents that match their filter. The `$geoNear`
query point must also lie in the index range. Legacy pairs can be arrays or
embedded documents with the two coordinates in field order.

FerretDB stores and reports `bits` from 1 to 32, with a default of 26. The scan
computes distances from the original coordinates. Native geohash acceleration
and enforcement for writes made directly to the storage backend remain
pending.
[MongoDB location range](https://www.mongodb.com/docs/manual/core/indexes/index-types/geospatial/2d/create/define-location-range/)
[MongoDB location precision](https://www.mongodb.com/docs/manual/core/indexes/index-types/geospatial/2d/create/define-location-precision/)

A spherical index accepts GeoJSON points, lines, polygons, their multi-geometry
forms, and geometry collections. It measures the shortest spherical distance
to the geometry. A query point inside a polygon has distance zero. A query
point inside a hole is measured to the closest ring. Legacy coordinate pairs
and arrays of points also work. Missing, null, and empty indexed values are
skipped. The stage requires a visible geospatial index. Use `key` to select
the field when multiple indexes would otherwise match.

A partial index is eligible when FerretDB can prove that the `query`
satisfies its `partialFilterExpression`. For example, an index filtered on
`{ active: true, rating: { $gte: 5 } }` can serve the query
`{ active: true, rating: { $gt: 5 } }`. If the implication cannot be proven,
FerretDB looks for another eligible index. With simple collation, the check
handles common equality, range, membership, and existence predicates, including
conjunctions and disjunctions.

Use the aggregate command's `let` option to bind a query point or distance
bound once per command. `near`, `minDistance`, and `maxDistance` accept
constant expressions and references such as `$$origin`. The bindings also
apply to these options inside a `$unionWith` pipeline.

```javascript
db.places.aggregate([
  {
    $geoNear: {
      key: "location",
      near: "$$origin",
      maxDistance: { $multiply: ["$$radiusKm", 1000] },
      distanceField: "distanceMeters"
    }
  }
], {
  let: {
    origin: { type: "Point", coordinates: [24.9384, 60.1699] },
    radiusKm: 5
  }
})
```

FerretDB uses index metadata to select the field, then scans and sorts
matching documents in the aggregation engine. Native spatial index
acceleration remains pending. PostgreSQL and MySQL geospatial indexes created
before their metadata stored the key type need to be recreated for `$geoNear`
to recognize them.

[MongoDB `$geoNear` reference](https://www.mongodb.com/docs/manual/reference/operator/aggregation/geonear/)

### Proximity queries with `find`

Use `$near` or `$nearSphere` to return nearby documents in distance order.
A GeoJSON point requires a `2dsphere` index and uses meters for distance
bounds. A legacy coordinate pair with `$near` requires a `2d` index
and uses the units of the stored coordinates. A legacy `$near` array
can include the maximum distance as its third value. Legacy `$nearSphere`
uses radians. The legacy `$geoNear` query operator is an alias for `$near`.

```javascript
db.places.createIndex({ location: "2dsphere" })
db.places.find({
  active: true,
  location: {
    $near: {
      $geometry: { type: "Point", coordinates: [24.9384, 60.1699] },
      $maxDistance: 5000
    }
  }
}).limit(10)
```

You can also pass the GeoJSON Point directly. In this form, put the distance
bounds after `$near`. In a legacy coordinate array, an explicit
`$maxDistance` after `$near` overrides the third value.

```javascript
db.places.find({
  location: {
    $near: { type: "Point", coordinates: [24.9384, 60.1699] },
    $minDistance: 500,
    $maxDistance: 5000
  }
})
```

FerretDB checks index eligibility and computes distances in the query handler.
For an index such as `{ tenant: 1, location: "2dsphere" }`, include a tenant
equality predicate so the planner can use the leading index field. A partial
geospatial index is eligible when the query filter also satisfies the
index's partial filter.
An explicit sort reorders the matching documents. Use
`explain("executionStats")` for the result count and scan statistics.

## Lookup

Use a correlated `$lookup` when each document supplies its own search point
or distance bounds. Create a geospatial index on the foreign collection before
running the pipeline.

```javascript
db.places.createIndex({ location: "2dsphere" })
db.searches.aggregate([
  {
    $lookup: {
      from: "places",
      let: { origin: "$location", radius: "$radiusMeters" },
      pipeline: [
        {
          $geoNear: {
            near: "$$origin",
            maxDistance: "$$radius",
            distanceField: "distance"
          }
        },
        { $limit: 5 }
      ],
      as: "nearby"
    }
  }
])
```

A foreign pipeline can also start with an ordinary aggregation stage.
Use `$match: { $expr: { $gte: ["$available", "$$required"] } }`
with `let: { required: "$quantity" }` to compare a foreign field with
an outer document's quantity. Optional `localField` and `foreignField`
apply an equality join before the subpipeline. An empty pipeline returns
all foreign documents that pass the equality join, or the whole foreign
collection when the join fields are omitted.

Correlated bindings apply to expressions in `$match`, `$project`,
`$addFields`, `$set`, `$group`, `$replaceRoot`, `$replaceWith`, and
`$sortByCount`, as well as the `near`, `minDistance`, and `maxDistance`
options of `$geoNear`. For example, use
`$project: { available: 1, requested: "$$required" }` to return the foreign
document's available quantity alongside the quantity from the outer document.
`$fill` supports bindings in `partitionBy` and `output.<field>.value`.
`$setWindowFields` supports bindings in `partitionBy`, accumulator inputs,
and `$shift` output expressions. A `$shift` default must be constant. For example, an outer binding
named `required` can supply a fill value in
`{ $fill: { output: { requested: { value: "$$required" } } } }`.

A nested `$lookup` can read its own foreign collection and use variables
from its enclosing lookup. Inner `let` declarations can add variables or
shadow inherited names for the inner pipeline. For example, an outer lookup
can bind `required: "$quantity"`, then a nested lookup on a stock collection
can use `$match: { $expr: { $gte: ["$available", "$$required"] } }`.
Nested lookups also support the same first-stage `$geoNear` syntax.

A foreign pipeline can also run `$graphLookup` against another collection.
For example, bind `seeds: "$rootIds"` in the enclosing lookup and pass
`startWith: "$$seeds"` to the graph traversal. An array binding starts
the search from every array element. The enclosing aggregation's
`allowDiskUse` setting also applies to the traversal. Use ordinary query
syntax in `restrictSearchWithMatch`.

Use `$unionWith` inside a lookup to append results from an additional
collection. The short form takes a collection name. In the object form,
`{ $unionWith: { coll: "archived", pipeline: [...] } }`, the union pipeline
can use variables from the enclosing lookup. Results retain duplicates.
Use [`$documents`](#documents) to supply lookup or union input from an
expression without opening a foreign collection.
FerretDB loads the foreign collection into memory and runs the pipeline
for each outer document.

[MongoDB `$lookup` reference](https://www.mongodb.com/docs/manual/reference/operator/aggregation/lookup/)

## Documents

Start a database-level aggregation with `$documents` to supply rows directly.
The source expression must produce an array of documents.

```javascript
db.aggregate([
  { $documents: [{ sku: "tea", quantity: 3 }, { sku: "coffee", quantity: 6 }] },
  { $sort: { quantity: -1 } }
])
```

In a `$lookup` pipeline, omit `from` and place `$documents` first. The source
can use the lookup's `let` bindings. Optional `localField` and `foreignField`
match against the generated rows before later stages run. In a
`$unionWith` pipeline that starts with `$documents`, omit `coll`.

The source supports FerretDB's constant expression operators, command and
lookup bindings, and the command timestamp `$$NOW`. Its expression has no
current document.

[MongoDB `$documents` reference](https://www.mongodb.com/docs/manual/reference/operator/aggregation/documents/)

## Write results to a collection with $out

The input pipeline uses the aggregate command's collation. For example,
with numeric ordering enabled, a filter of `{ status: { $gte: "open10" } }`
excludes `open2`. The output retains the original BSON values.

Use `$out` as the final stage to write the pipeline results to a new
regular collection.

```javascript
db.orders.aggregate([
  { $match: { status: "shipped" } },
  { $out: "shippedOrders" }
])
```

Use `{ db: "reporting", coll: "shippedOrders" }` as the stage argument
to specify a destination database. The internal databases `admin`, `config`,
and `local` are unavailable as `$out` and `$merge` destinations. FerretDB
creates the destination even when no documents match. It publishes the
collection after all writes succeed and returns an empty cursor.

On SQLite, PostgreSQL, MySQL, MariaDB and shared SQL backends, `$out` can also
atomically replace an existing regular collection and preserve secondary
indexes from the destination. The replacement tests cover unique index failures
on MariaDB, DuckDB and Turso as well as successful publication. SQLite
and PostgreSQL also preserve change-stream image settings. Replacement
leaves the original collection in place if index validation fails or if the
destination's identity, options, or indexes change during the operation.
Regular collection replacement on the remaining backends is pending.

With SQLite, use the `timeseries` option to create a new destination
with bucket storage.

```javascript
db.readings.aggregate([
  { $out: { db: "reporting", coll: "readings", timeseries: { timeField: "time", metaField: "sensor" } } }
])
```

Each result needs a BSON date in the configured time field. A failed
write leaves a new destination and its bucket namespace unpublished.
For an existing SQLite time-series destination, omit `timeseries` to
inherit its bucketing options or supply matching options. Replacement
preserves collection retention and secondary indexes. If the default
meta/time index was dropped, replacement recreates it. A failed
replacement leaves the existing data and options in place.

## Merge results into a collection with $merge

Use `$merge` as the final stage to apply pipeline results to a regular
collection. The default matches by `_id`, merges fields into matched
documents, and inserts unmatched documents. For a different match key,
create a unique index containing exactly the fields named in `on`. The
order of fields in `on` can differ from the index key order. Dotted
keys traverse embedded documents, including numeric field names.
A path through an array fails as a missing join key. Aggregation and
explain reject malformed paths before looking for a destination index.

```javascript
db.summary.createIndex({ accountId: 1 }, { unique: true })
db.orders.aggregate([
  { $group: { _id: "$accountId", total: { $sum: "$amount" } } },
  { $project: { _id: 0, accountId: "$_id", total: 1 } },
  { $merge: { into: "summary", on: "accountId", whenMatched: "merge", whenNotMatched: "insert" } }
])
```

The `into` option also accepts a document containing `coll` and an
optional `db`. Supported matched modes include `merge`, `replace`,
`keepExisting`, `fail`, and an update pipeline. The pipeline can use
the incoming document as `$$new` or use explicit source variables from
`let`. With `whenNotMatched: "insert"`, `$$new` is available alongside
custom bindings. The source pipeline, `let` bindings, and matched pipeline share
one `$$NOW` value for the command. An error evaluating a source binding
leaves the pending batch unwritten. Unmatched modes include `insert`, `discard`, and `fail`.
Use valid combinations of these modes. The matched update pipeline
supports `$addFields`, `$set`, `$project`, `$unset`, `$replaceRoot`, and
`$replaceWith`. FerretDB checks these restrictions when it attempts a
write. An empty input does not run the update pipeline.

FerretDB reads the input before writing. It buffers inputs on disk by
default and uses up to 100 MiB of BSON input when disk use is disabled.
After a document-level write error, FerretDB attempts the remaining writes
in that batch and returns the batch error before starting the next batch.
Successful writes remain in the destination. Batch boundaries use an
estimate of BSON write size.

For locale-aware matching, use the same collation on the destination
unique index and the aggregation. A different strength or numeric
ordering can make the index ineligible and cause error 51183.

```javascript
const locale = { locale: "en", strength: 1, numericOrdering: true };
db.summary.createIndex({ account: 1 }, { unique: true, collation: locale });
db.orders.aggregate([
  { $match: { status: { $gte: "open10" } } },
  { $unset: "_id" },
  { $merge: {
      into: "summary", on: "account",
      let: { active: { $eq: ["$status", "OPEN10"] } },
      whenMatched: [{ $set: { active: "$$active" } }],
      whenNotMatched: "discard"
  } }
], { collation: locale });
```

An incoming `ecole` matches a stored `École`. The update above leaves the
stored spelling intact. FerretDB checks the result of a matched pipeline
against the original destination key and rejects key changes with error 66.
The command collation also applies to comparisons in `let` and the matched
pipeline.

## Explain a $merge target

When planning a pipeline ending in `$merge`, `explain` compares the
aggregation collation with the target index collation. Explicit locale
defaults and omitted defaults compare equally. For example, `fr_CA`
defaults to `backwards: true`, so specifying that value does not change
the comparison. See the [MongoDB 8.0 collation locale defaults](https://www.mongodb.com/docs/v8.0/reference/collation-locales-defaults/).

## Change streams

On SQLite and PostgreSQL, a watch keeps its collation for subsequent
`getMore` batches. Event predicates and computed fields use that locale,
including metadata filters checked when a required image is unavailable.
Resume tokens, collection names and document lookups keep their exact
identity. When reopening a stream, supply the same pipeline and collation
alongside the saved token.

```javascript
const pipeline = [
  { $match: { operationType: "insert", "fullDocument.name": "ecole" } },
  { $set: { early: { $lt: ["$fullDocument.key", "item10"] } } }
];
const options = { collation: { locale: "en", strength: 1, numericOrdering: true } };
const stream = db.items.watch(pipeline, options);
// After processing an event, save its original _id as the resume token.
// To resume, use db.items.watch(pipeline, { ...options, resumeAfter: token }).
```

This watch accepts both `École` and `ECOLE`. An event with key `Item2`
has `early: true`. If a matching event lacks a required image, FerretDB
reports error 47.

Planner explain validates the change stream options and watch namespace
without opening a cursor. On native journals, execution explain reads the
initial batch up to the journal position captured for the explain. It reports
`nJournalRecordsExamined` before event filtering and `nReturned` after
filtering. The source, filter, transformation, and large-event splitting
stages also report individual output counts and elapsed-time estimates.
The splitting stage counts fragments emitted in the measured batch. A zero
`cursor.batchSize` measures no events. A positive batch size limits the
number of output events after filtering. Execution explain does not wait for new
events or register a client cursor.

On SQLite and PostgreSQL, open a MongoDB-compatible change stream on a collection
using `watch()` or a pipeline that starts with `$changeStream`. The stage
delivers committed inserts, operator updates, replacements and deletes.
Use post-batch or event resume tokens to resume on a new connection. An
aggregate `cursor.batchSize: 0` opens the stream with a token and an empty
first batch. On subsequent `getMore` calls, a zero or omitted batch size
lets the BSON response budget limit the number of events. The `maxTimeMS`
await window limits waiting for new events. Once the batch has a result,
FerretDB can keep reading the backlog it already saw, up to the batch limits.
Use `$match` to filter events and `$project` or `$redact` to remove fields
from them. If a pipeline removes or modifies an event's `_id` resume token, the
stream closes with `ChangeStreamFatalError` and the
`NonResumableChangeStreamError` label.

On SQLite and PostgreSQL, use `db.watch()` to observe committed document mutations across
collections in one database. The stream can include collections created after
the watch opens. Resume tokens use a shared database position, so changes
across collections can be replayed in order after reconnecting.

```javascript
const stream = db.watch([
  { $match: { "ns.coll": { $in: ["orders", "inventory"] } } }
], { fullDocument: "updateLookup" })
```

With local SCRAM, a custom role needs both `find` and `changeStream`
at the scope of the watch. For example, the setup account can create
a role for an existing user that watches only the orders collection.

```javascript
const sales = db.getSiblingDB("sales")
sales.runCommand({
  createRole: "orderObserver",
  roles: [],
  privileges: [{
    resource: { db: "sales", collection: "orders" },
    actions: ["find", "changeStream"]
  }]
})
sales.runCommand({ grantRolesToUser: "observer", roles: ["orderObserver"] })
```

| Watch | Resource for both actions |
| --- | --- |
| Collection | `{ db: "sales", collection: "orders" }` |
| Database | `{ db: "sales", collection: "" }` |
| Deployment | `{ db: "", collection: "" }` on a role defined in `admin` |

A built-in read grant covering the watch also suffices. A pipeline
filter on `ns` does not reduce the required scope. FerretDB checks grants
when opening, explaining or resuming a watch and on every `getMore`.
A `getMore` already waiting for an event can still deliver its batch
after revocation. The next request fails with error 13. After
access is restored, a newly authenticated client can reopen the same
watch with `resumeAfter` and the last processed event token, provided
the event history is still retained.

Collection and database watches accept `allChangesForCluster: false` explicitly.
On SQLite and native PostgreSQL, `allChangesForCluster: true`
requires a collectionless
aggregate on `admin`. The MongoDB Node.js driver's `MongoClient.watch()`
sets these options automatically. For example, to follow writes to orders
in two databases, use a connected client.

```javascript
const pipeline = [{ $match: {
  "ns.db": { $in: ["east", "west"] }, "ns.coll": "orders"
} }]
const options = { fullDocument: "updateLookup" }
const stream = client.watch(pipeline, options)
const event = await stream.next()
// After processing the event, persist its BSON resume token.
const token = event._id
await stream.close()
const resumed = client.watch(pipeline, { ...options, resumeAfter: token })
```

The first deployment watch starts recording across existing and future
FerretDB databases in one SQLite instance or directory, or one physical PostgreSQL
database. The journal excludes
`admin`, `config`, `local` and `system.*` collections. It does not backfill
older database journals. An unfiltered stream receives `dropDatabase`
and continues through database recreation. Use the deployment token
with the same watch scope. Recording continues while clients disconnect.
The journal retains up to 10,000 events or approximately 64 MiB of
images, always keeping the latest event.

On file-backed SQLite, reserve one directory per deployment. The first deployment
watch creates `fdeploy.fdb` and serializes subsequent writes across files
through a shared clock. Protect the journal like the source data because
it contains documents from multiple databases. Stop writers and back up
the whole directory together, including WAL files. In WAL mode a power
failure can leave the journal and source files out of sync. Reconcile
against the source data before resuming after such a failure.

With SQLite `mode=memory`, the deployment journal belongs to one backend
instance. Clients can disconnect and resume while that instance runs.
Closing the backend discards both the documents and the journal. Two
instances using the same URI have separate histories. Updates buffer
matching documents before writing to release the only SQLite connection.
For large multi-document updates, allow memory for the matching documents.

Use a trusted PostgreSQL service role with access to all participating
schemas and permission to install journal tables and triggers. The
deployment journal in `"_ferretdb.deployment".changes` contains images
from multiple databases. Restrict its use to clients authorized to see
all of them. A pipeline filter selects events and provides no access
control.

The database watch initializes persistent journal storage when opened.
Collection and database watches have separate resume tokens. Database watches
report collection drops and renames within the database. Set
`showExpandedEvents: true` to also receive collection creates and additional
lifecycle metadata. The journal orders these events with document mutations,
so they can be replayed after reconnecting.

SQLite and native PostgreSQL include validator changes in expanded collection
and database watches. For example, open this watch before running `collMod`
on `orders` in another session.

```javascript
const changes = db.orders.watch(
  [{ $match: { operationType: "modify" } }],
  { showExpandedEvents: true }
)
const event = changes.next()
printjson(event.operationDescription)
printjson(event.stateBeforeChange.collectionOptions)
```

For index edits, `operationDescription.index` gives the index name and
changed options. `stateBeforeChange.indexOptions` holds previous values
for `hidden` and `expireAfterSeconds` when applicable. Both TTL values
use BSON int64. Adding a TTL to an ordinary index produces an empty
`indexOptions` document if no other option changes.

SQLite and native PostgreSQL also report `prepareUnique` transitions. Finalizing uniqueness
sets `operationDescription.index.unique` to `true` and leaves
`stateBeforeChange.indexOptions` empty unless another option changed.
Repeating an unchanged visibility or uniqueness setting produces a
`modify` event with an empty description and no `indexOptions`. Failed
commands and uniqueness dry runs emit no event.

For validation changes, `operationDescription` contains only the options
submitted to `collMod`. The previous settings and collection UUID appear in
`stateBeforeChange.collectionOptions`. Clearing a validator reports
`validator: {}`. Expanded `create` events include a nonempty validator and
explicit validation levels and actions. Resuming a stream replays the
settings recorded at commit time, even if later commands changed them.

Set `showExpandedEvents: true` on a collection or database watch to also
receive collection creation and index lifecycle events. On a collection
watch opened before creation, the `create` event precedes the first document
mutation. If images are enabled at creation, the event includes
`operationDescription.changeStreamPreAndPostImages`. A `createIndexes` event lists the indexes created by the batch in
`operationDescription.indexes`. A `dropIndexes` event lists one dropped
index. Repeated index creation requests that leave all indexes unchanged
produce no creation event. Expanded document mutation events include the collection
UUID recorded with the write, so replay after a rename, drop, or recreation
retains the original identity. Mutation records from before the UUID was
recorded omit that field.

A collection watch opened before its namespace exists receives `rename` and
`invalidate` if a collection is renamed into that namespace. Use
`startAfter` with the invalidate token to watch the renamed collection.

A same-database rename with `dropTarget: true` emits one database-level
`rename` event. An expanded watch reports the replaced collection UUID
in `operationDescription.dropTarget`. The source and target collection
watches each receive the rename followed by `invalidate`.

On SQLite and PostgreSQL, dropping a database emits a `drop` event for each collection,
followed by `dropDatabase` and `invalidate` on a database watch. A watch on
a dropped collection sees its own `drop` and `invalidate`. Earlier tokens
can replay the terminal events. Use `startAfter` with the database invalidate
token to watch the next incarnation of the database. Both backends keep the
bounded journal history internally and hide the dropped database from
`listDatabases` until a collection is recreated. A drop against a database
with only journal storage leaves its database watch open. A collection watch
opened before its collection exists stays open across a database drop and
can receive the first insert when that collection is eventually created.


```javascript
const stream = db.items.watch(
  [{ $match: { operationType: { $in: ["insert", "update", "replace"] } } }],
  { fullDocument: "updateLookup" }
)
const event = stream.next()
const token = event._id
stream.close()

const resumed = db.items.watch([], { startAfter: token })
```

`fullDocument: "updateLookup"` looks up the current document by key in the
collection named in the update event. After a rename, it returns `null` if
that name has no matching document. If a collection is recreated under the
old name, the lookup can return a matching document from that collection. To
require the original collection identity, set
`matchCollectionUUIDForUpdateLookup: true` in the raw `$changeStream` stage.
The lookup returns `null` if the collection UUID differs or the journal entry
predates UUID recording.
Use `fullDocument: "whenAvailable"` for its recorded post-image or
`fullDocumentBeforeChange: "whenAvailable"` for its recorded pre-image. On
SQLite and PostgreSQL, images come from the watch journal. The `create`
option `changeStreamPreAndPostImages` accepts and stores `{ enabled: true }`
or `{ enabled: false }`. `listCollections` exposes the option when enabled.
On SQLite and PostgreSQL, pre- and post-images are disabled by default.
Writes made without enabling the setting have no images for `whenAvailable` and `required`. Optional images return
`null`, while required images close the stream with `NoMatchingDocument`. A
`$match` can exclude an event before that check when predicates on
`_id` or `_id._data` (the resume token), `operationType`, `ns`, `ns.db`,
`ns.coll`, `documentKey`, `documentKey._id`, `clusterTime`, `wallTime`,
`collectionUUID`, or `updateDescription` already reject the event. For document changes,
`collectionUUID` is available with `showExpandedEvents: true`. This also applies
through `$project`, `$set`, `$addFields`, and `$unset` when those stages
preserve the matched field or copy it to a direct alias. Direct predicates
can also match fields within an embedded `documentKey._id`. The source path of an alias matters.
For example, after `{ $project: { key: "$documentKey" } }`, a filter on
`key._id.tenant.name` can exclude an event before image lookup. After
`{ $project: { key: "$documentKey._id" } }`, a filter on `key.tenant.name`
still requires the image because the projection reads a dotted path.

A direct alias can use `$operationType`, `$$ROOT.operationType` or
`$$CURRENT.operationType`. The output can be nested, as in
`{ $set: { "summary.kind": "$operationType" } }`. Copying the entire
event with `{ $set: { event: "$$ROOT" } }` does not enable early filtering
on `event.operationType`.

For example, these stages after `$changeStream` can exclude an update
before checking required images. FerretDB follows both aliases back to
`operationType` and checks that the predicate can cross each redaction.

```js
[
  { $redact: "$$KEEP" },
  { $project: { kind: "$$ROOT.operationType" } },
  { $redact: "$$KEEP" },
  { $set: { alias: "$$CURRENT.kind" } },
  { $match: { alias: "insert" } }
]
```

Every branch of an `$or` needs a condition that can cross the redactions.
For example, adding `{ alias: { $ne: "update" } }` as an alternative
prevents the early check. FerretDB follows MongoDB 8.0 for the following cases
when the required image is missing and a filter would exclude the update.

| Pipeline before the filter | FerretDB and MongoDB 8.0 | MongoDB 9.0 |
| --- | --- | --- |
| Copy a dotted input such as `$ns.db` | Error 47 | Skip |
| Replace the root with `$ns` or `$documentKey` | Error 47 | Skip |
| Compute a field with `$toUpper` on `$operationType` | Error 47 | Skip |
| Use a missing metadata field and an image field as bare operands of `$and` in `$expr` | Error 47 | Skip |
| Copy `$$ROOT.operationType` to `sub.kind` between two `$redact` stages | Skip | Error 47 |

Run `bash build.sh test-watch-images` from the repository root to compare
the required-image integration cases on both MongoDB versions. The command
requires Go, Docker and locally available `mongo:8.0` and `mongo:9.0` images.
Each temporary replica set uses a dynamically assigned localhost port.

Metadata-only `$expr` filters support standalone predicates, direct
comparisons, membership, and negation. Metadata-only `$cmp` also works as a comparison
operand. Comparisons and membership accept binary values such
as collection UUIDs, as well as explicit `$literal` and `$const` operands.

For example, the following stage can exclude updates before FerretDB
requests a required image, even if the collection has no images enabled.

```js
{ $match: { $expr: { $eq: [{ $toUpper: "$operationType" }, "INSERT"] } } }
```

The early check can follow nested string, regex, arithmetic, array, type
and conditional expressions over metadata, including direct projection
aliases and paths such as `$$ROOT.operationType`. An independent comparison
in `$and` can exclude an event even when another comparison reads an image.
A `$cond` that references an image in either branch stays after image lookup.
Events that pass the early check still raise error 47 if a required image
is missing.

Local variables in `$let`, `$map`, `$filter` and `$reduce` can participate
in the early check. For example, this stage keeps updates that removed
a field named `status`.

```js
{ $match: { $expr: {
  $let: {
    vars: { removed: { $ifNull: ["$updateDescription.removedFields", []] } },
    in: { $in: ["status", "$$removed"] }
  }
} } }
```

Variable declarations and array inputs use the enclosing scope. A binding
that reads `$fullDocument` or `$fullDocumentBeforeChange` requires image
lookup. Rebinding `CURRENT` also disables this optimization. Date expressions
can use event metadata, for example `{ $year: "$wallTime" }` or
`{ $dateToString: { date: "$wallTime", format: "%Y-%m-%d" } }`.

After `$redact`, metadata filters can still exclude an event using positive
scalar comparisons, `$type`, `$regex` with options, or `$in` with scalar
values and regular expressions. Scalar operands include MinKey, MaxKey,
Symbol, JavaScript, Code with Scope and DBPointer. For example,
`{ operationType: { $lt: MinKey() } }` rejects an update before image lookup,
while `{ operationType: { $gt: MinKey() } }` still requires the image.
Array size, existence tests, and literal array and document equality stay
after redaction. A membership list containing null stays
after redaction because redaction can remove the field. Paths containing a
component made entirely of digits also stay after redaction because array
positions can change. When conditions on the same metadata field are joined,
an eligible condition can reject the event early while the complete predicate
still runs after redaction. The early check can use scalar and regex members of
`$all`, eligible scalar or document predicates inside `$elemMatch`, and
`$mod` and bit-test predicates. Bit tests also work on BSON binary metadata.
A NOR can discard an event when an exact metadata branch matches and no intervening
redaction can remove the matched path.
Predicates that need an image still require it.
When a replacement changes the BSON type of a numerically equal `_id`,
the event's `documentKey._id` holds the original identifier. The
`fullDocument._id` holds the replacement value. SQLite and native PostgreSQL
16 cover this behavior, including resumption into a later update. When
`explain("executionStats")` replays the journal, a type predicate on
`documentKey._id` also sees the original type for the replacement event.

Use `collMod` to change the setting for future writes. Replayed events use
the setting captured when the write committed. With `showExpandedEvents: true`,
collection and database watches receive a `modify` event containing
`operationDescription.changeStreamPreAndPostImages`, including when the
command repeats the current setting. On SQLite and native PostgreSQL,
a [combined validation and image change](../reference/supported-commands.md#collection-validation)
produces one `modify` event. Its `operationDescription` includes the
requested validation options and image setting. When the same command
changes an index TTL, the event also includes `operationDescription.index`
with the index name and new `expireAfterSeconds`. Inspect
`stateBeforeChange.collectionOptions` for the previous settings.
Upgrading the server applies the default
to future writes. Previously recorded events keep their image eligibility.

```javascript
db.runCommand({
  collMod: "items",
  changeStreamPreAndPostImages: { enabled: true }
})
```
`resumeAfter` and `startAfter` both resume after a token from the same
collection incarnation. `startAtOperationTime` selects events at or after
a timestamp, such as a prior event's `clusterTime`. Use one starting option
per stream. Pass resume tokens back unchanged as documents. Missing or
non-string `_data`, empty data, and unparseable data are rejected before the
watch opens its journal.

Opening the first watch enables recording for the collection. When the
collection is absent, the watch reserves a persistent journal without
registering a collection. The first collection created under that name
activates the journal, so a resume token issued before creation can replay
its first write. Dropping and recreating the collection creates a new
identity.
Triggers persist mutation images in the same transaction as the write, so
a rollback leaves neither a document change nor an event. The journal
retains at most 10,000 events per collection and prunes old records at a
64 MiB recorded-data threshold. It survives a process restart. A token immediately
before the oldest retained event can still resume. If events after the token
have been pruned, the server returns `ChangeStreamHistoryLost` with the
`NonResumableChangeStreamError` label. Dropping a
watched collection or renaming it within the database emits the corresponding
event and then `invalidate`. The cursor closes even if the pipeline filters
out those events. Using an invalidate token with `resumeAfter` returns
`InvalidResumeToken`. Use `startAfter` with that token to watch the next
collection created under the original name. Earlier tokens can replay
the retired journal, including its terminal events. Each database retains
the eight most recently retired journals across collections and database
incarnations. The stream polls the
journal when waiting for a `getMore` batch.

The SQLite and PostgreSQL integration suites verify Go driver reconnect and
token replay for both collection and database watches. To run the PostgreSQL case against a dedicated test database:

```sh
TEST_POSTGRESQL_URL='postgresql://user:password@localhost/ferretdb_test' \
  ./build.sh test-one '^TestAggregateChangeStream' seq
```

The PostgreSQL role must own the collection tables so FerretDB can install the
recording triggers. Writes to a watched PostgreSQL collection serialize on
its journal to preserve event order. YugabyteDB change streams remain pending.

Add `{ $changeStreamSplitLargeEvent: {} }` as the final stage of a change-stream
pipeline to split events that exceed the BSON response budget. The stage takes
an empty document and can appear only once. Each fragment has its own
`_id` resume token and `splitEvent: { fragment, of }` metadata. Intermediate
tokens resume within the retained event. The final token resumes after it.
Use the same pipeline and image options when resuming. An `updateLookup`
that changes the fragment layout during a reconnect returns
`ChangeStreamHistoryLost`. Use `whenAvailable` to replay the recorded
post-image. An individual top-level field that exceeds the fragment budget
returns `BSONObjectTooLarge`. See the [MongoDB split event reference](https://www.mongodb.com/docs/manual/reference/operator/aggregation/changestreamsplitlargeevent/).

After a local change stream scans an event, its aggregate or `getMore` reply
includes `operationTime` at the top level, even when the pipeline filters out
that event. Use that timestamp as an inclusive `startAtOperationTime` on the
same collection or database watch while its history is retained. Use
`resumeAfter` with the resume token to continue after a particular event.
A cursor that has yet to scan an event omits `operationTime`.

SQLite and PostgreSQL assign one `clusterTime` to a new write across collection and
database watches in the same database. For example, if both watches were
recording an insert, you can reopen the collection watch with the database
event's `clusterTime` as `startAtOperationTime` to replay that insert.
The clock advances in the write transaction and survives a restart.
Resume tokens still identify positions in individual journals. Use them
only with the original watch scope. Entries recorded before the clock
upgrade retain their original timestamps.

SQLite clocks are local to each file until the first deployment watch.
PostgreSQL uses a single
clock across FerretDB databases in the same physical PostgreSQL database.
New writes to watched collections in different schemas receive ordered
timestamps. Older entries keep their original ordering within each journal.

The PostgreSQL role that enables change recording needs permission to
create the reserved schema `"_ferretdb.deployment"`. Keep its `change_clock`
table when backing up and restoring journals. Writers need schema usage
and read and update access to the clock. Each watched write locks the
clock row before updating journal heads. A long-running transaction can
delay writes to other watched collections across databases until it
commits or rolls back. Keep those transactions short.

For SQLite and PostgreSQL update events, explicit `$set` assignments of
whole documents or arrays appear as complete values in `updatedFields`,
including after resumption. Successful `$min` and `$max` replacements
of documents or arrays also report complete values. Dotted writes that
extend an existing array report explicitly written indexes and omit the
nulls automatically inserted to fill gaps. Array removals with `$pop`, `$pull`, and
`$pullAll` report the complete resulting array, even when removing only
a suffix. A `$rename` event reports the complete changed destination in
`updatedFields` and the old path in `removedFields`. A `$push` that inserts
at an explicit position within the old array or at its end, sorts the array,
or removes elements with `$slice` reports the complete resulting array.
`$addToSet` reports appended indexes on an existing array, including an
empty one. If it creates the field, it reports the whole array. A modifier
`$unset` targeting an array index records null at that position, leaving
the other indexes in place. For other cases, FerretDB compares the recorded images.
Array element edits and appends to a populated array use indexed paths in
`updatedFields`. If a shorter array retains its original prefix,
`truncatedArrays` reports its new length. If removal shifts the remaining
elements, `updatedFields` carries the resulting array.

Update pipelines use the BSON sizes of the before-and-after delta and its
replacement. An embedded object or array appears as a complete value if
its nested delta is at least as large. An array delta can include both
indexed edits and a new length. If the root delta including its metadata
is at least as large as the new document, the stream emits a `replace`
event with the new document in `fullDocument`. The journal retains the
update kind for this decision when a client resumes its stream.

For new writes, BSON double identity includes the NaN payload and the sign
of zero. An unchanged NaN produces no delta. Changing its payload or
changing the sign of a zero produces an update. Older stored values retain
the representation available in their existing records.

Use `showExpandedEvents: true` to include `disambiguatedPaths` on update
events. The document is empty when every reported path is unambiguous.
For a field name containing a dot or a nested field name that looks like an
array index, the path components distinguish numeric indexes from string keys.
See the [MongoDB update event reference](https://www.mongodb.com/docs/manual/reference/change-events/update/).

Run `bash build.sh test-watch-replica` to compare this behavior with
MongoDB 8 and 9. The command needs Docker and local `mongo:8.0` and
`mongo:9.0` images. It starts three replica members inside an isolated
container for each version, revokes a deployment watch privilege during
a pending request, checks the next request is denied, restores access
and steps down the primary. A new client resumes with the previous token
and verifies the insert made on the new primary.

The FerretDB regression in `TestCustomDiagnosticRoles/WatchPrivileges`
checks pending batches, revocation and resumption on SQLite and PostgreSQL.
The primary election runs only in the MongoDB reference test.

The Meteor reconnect regression can be run with `bash build.sh test-meteor`
using Python 3 and the Meteor CLI. The test defaults to SQLite. Set
`TEST_POSTGRESQL_URL` to a disposable PostgreSQL database to use that backend.
The test disconnects Meteor's MongoDB sockets and checks that writes made
during the outage reach an existing DDP subscription. Set `METEOR_BIN` if
the CLI is outside `PATH`.

See the [compatibility backlog](https://github.com/wekan/FerretDB/blob/main-v1/TODO.md#mongodb-compatibility)
and [MongoDB change stream documentation](https://www.mongodb.com/docs/manual/changestreams/).
