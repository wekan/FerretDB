# Time-series collections on SQLite

Create a time-series collection through the FerretDB MongoDB endpoint. Each
measurement needs a BSON date in the configured time field.

```javascript
db.createCollection("temperature", {
  timeseries: {
    timeField: "measuredAt",
    metaField: "sensor",
    granularity: "minutes"
  }
});

db.temperature.insertOne({
  measuredAt: new Date(),
  sensor: "roof",
  celsius: 18.5
});

db.temperature.find({ sensor: "roof", measuredAt: { $gte: ISODate("2026-01-01T00:00:00Z") } });
```

- `metaField` is optional. When supplied, SQLite creates a compound index on
  the metadata field followed by the time field.
- `listCollections` reports the time-series collection type and normalized
  options. Reissuing `create` with equivalent options succeeds.
- Measurements can share an `_id`. Single-document deletes remove one matching
  measurement. Updates require `updateMany` and may match and modify only
  the configured metadata field.
- Set `expireAfterSeconds` on creation to enable automatic retention. SQLite
  deletes a bucket's measurements after its newest measurement expires.
  Custom windows derive membership from metadata and time. Named granularities
  assign each new measurement to an eligible metadata bucket or open a bucket
  at the configured rounding boundary. A write that would exceed 1,000
  measurements closes the current bucket and opens a new one. The original
  bucket stays closed even if later deletes lower its count. Moving to a
  later time window closes the previous bucket when a new one is needed.
  Moving backward to an earlier window archives the active bucket when a new
  one is needed. A compatible measurement can reopen a bucket after either time
  rollover. Reopening closes the series' previous active bucket.
  A BSON type
  conflict at an existing field or array position also closes the bucket.
  Numeric BSON types share one category, and optional fields can be added or
  omitted. SQLite also closes buckets when another measurement would exceed
  the stored-byte limits. Once a bucket has ten measurements, SQLite
  applies a target of at most 125 KiB. At the start of each insert batch,
  it divides half the connection's configured page cache among the
  collection's active buckets, counting at least one bucket. For example,
  a 64 MiB cache and 512 active buckets give a 64 KiB target. The hard
  limit on adding measurements remains 12 MiB. These sizes use SQLite storage bytes and count the shared
  metadata once per bucket. Older measurements written before assignment was
  available keep the maximum-span grace period.
  Cleanup runs on the configured TTL interval.
- SQLite persists each assigned bucket's start, time bounds, measurement
  count, and measurement bytes excluding shared metadata. SQLite updates
  these summaries with each write and uses them for rollover and
  collection-wide expiration.
- Inspect assigned buckets with `db.getCollection("system.buckets.temperature").find()`.
  SQLite renders the bucket's control fields and version 1 uncompressed BSON
  columns from individual measurements. The `control.min` and `control.max`
  documents report bounds by nested field and array position.
  `listCollections` exposes the internal namespace with its time-series
  options. `countDocuments({})` on this
  namespace counts buckets. The same call on the logical collection counts
  measurements. Legacy measurements without a
  bucket ID are omitted from bucket reads. Physical bucket documents are pending.

A time-series collection keeps its original name for its lifetime.
`renameCollection` rejects renaming the logical collection and moving
collections into or out of a bucket namespace.

## Increase the bucket interval

SQLite accepts a wider named granularity or a wider pair of equal custom
intervals. Existing buckets keep their start times and measurements. Later
writes use the wider interval when selecting a bucket.

```javascript
db.runCommand({
  collMod: "temperature",
  timeseries: { bucketMaxSpanSeconds: 7200, bucketRoundingSeconds: 7200 }
});
```

To select a named interval, supply `timeseries: { granularity: "minutes" }`.
Run retention changes in a separate `collMod` command.

## Bucket storage statistics

On the logical time-series collection, the `collStats` command includes
`timeseries.bucketsNs`, `timeseries.bucketCount`, and, for nonempty
collections, `timeseries.avgBucketSize`. The `$collStats` stage returns
the same fields under `storageStats.timeseries`. The average uses SQLite
measurement bytes and counts shared metadata once per bucket. To count
measurements, use `countDocuments({})` on the logical collection.

After the first successful write, both statistics forms report
`numActiveBuckets`. It counts currently open buckets and buckets archived
when a write needed an earlier window or the catalog exceeded its memory
budget. Both forms also report
`numBucketInserts`, `numBucketUpdates`, `numCommits`,
`numMeasurementsCommitted`, `avgNumMeasurementsPerCommit`, and the closure
counters `numBucketsClosedDueToCount`, `numBucketsClosedDueToSize`, and
`numBucketsClosedDueToSchemaChange`, and `numBucketsClosedDueToTimeForward`.
`numBucketsArchivedDueToTimeBackward` counts archival when a write needs
an earlier window. `numBucketsReopened` and `numBucketsClosedDueToReopening`
record reopening a compatible bucket and closing the one it replaces.
A bucket already written in the same batch can be reused without a
reopen event. Reopening an older bucket whose schema conflicts with the
incoming measurement records a reopen and a schema closure. The measurement
is assigned to a compatible bucket.
`numBucketsFetched` counts reopening an archived bucket by its known ID.
`numBucketsQueried` counts reopening a time-closed bucket found by a catalog
query. Query-based reopening uses a visible ascending index starting with
the time field, or with the metadata and time fields in that order when a
metadata field is configured. A partial index cannot supply a bucket for
reopening. Archived buckets can still be fetched by ID.
`numBucketQueriesFailed` counts catalog misses for a new series or an earlier
time window when a suitable index definition exists. A hidden matching
index can still cause a lookup attempt. `numBucketsOpenedDueToMetadata` counts opening the
first bucket of a metadata series, including a series with missing metadata
and a series recreated after its buckets are deleted. New counters start at
zero when an existing catalog upgrades.
`numBucketsClosedDueToCachePressure` counts rollovers caused only by the
reduced target. A write exceeding the normal size limit counts under
`numBucketsClosedDueToSize` instead. Both `collStats` and the `$collStats`
stage report these counters. The [MongoDB bucket catalog](https://www.mongodb.com/docs/v8.0/reference/command/serverstatus/#mongodb-serverstatus-serverstatus.bucketCatalog)
uses storage engine cache information. SQLite's page cache budget is a
local approximation, so rollover points can differ.

SQLite also models the memory used by each collection's bucket catalog.
At the end of an insert batch it compares the estimated working set with
one eighth of the connection's configured page cache. Each open bucket
counts as 128 bytes plus its stored schema size. SQLite archives the least
recently written open buckets first, charging 32 bytes per archived identity.
If those identities alone exceed the budget, it closes the oldest ones.
The underlying measurements and summaries remain available.

- `numBucketsArchivedDueToMemoryThreshold` counts transitions to archived
  state. These buckets remain active and can reopen by ID.
- `numBucketsClosedDueToMemoryThreshold` counts archived identities removed
  from the active set. Reopening one in a later batch requires a usable
  index. A bucket can contribute to both counters in the same batch.

Both counters commit with the measurements. The byte estimates model
catalog entries and do not measure process memory.

`numBucketsKeptOpenDueToLargeMeasurements` counts a bucket once when it
first accepts a write past its target size under the minimum-count
exception. SQLite uses its own stored measurement sizes for this decision.
`numCompressedBucketsConvertedToUnsorted` counts a bucket once when a new
insert batch contains a timestamp earlier than one already committed in
that bucket. SQLite derives this count from its logical bucket timestamps.
Each successful insert batch counts one commit per affected bucket. SQLite
persists these counters across restarts. They track writes made after the
feature is enabled, and deleting measurements preserves the totals.

## Secondary indexes

SQLite time-series collections support ascending, descending, and 2dsphere
keys on measurement fields. Hashed and 2d keys require the metadata field
or one of its subfields. Unique and text indexes are rejected.

## Change retention

Run `collMod` to enable or change the interval on an existing time-series
collection. Use `"off"` to disable expiration.

```javascript
db.runCommand({ collMod: "temperature", expireAfterSeconds: 86400 });
db.runCommand({ collMod: "temperature", expireAfterSeconds: "off" });
```

Check the current interval in `options.expireAfterSeconds` from `listCollections`.


## Set a shorter retention interval for selected series

Create a partial TTL index with the time field as its only key and a filter on
the metadata field. This works even when collection-wide expiration is off.
If both apply, an earlier partial TTL deadline takes precedence.

```javascript
db.temperature.createIndex(
  { measuredAt: 1 },
  { expireAfterSeconds: 3600, partialFilterExpression: { sensor: "roof" } }
);
```

To expire measurements only when the sensor metadata contains a
`retire` field, use `partialFilterExpression: { "sensor.retire": { $exists: true } }`.
A present field with value `null` or `false` qualifies. A missing field
does not qualify. On a path through an array, one element containing the
field is enough. Use an equality filter if only `retire: true` should expire.

SQLite also accepts truthy operands such as `$exists: 1` or
`$exists: "yes"` and preserves them in `listIndexes`. A partial index
cannot select missing fields using `$exists: false`, `0` or `null`
(error 67). Invalid `$in` and `$all` operand shapes fail at creation
with error 2. An empty `$type` list returns error 9.

SQLite supports metadata equality, range, type, membership, existence, and
`$geoWithin` predicates, including `$and` and `$or` combinations. Use `$all`
with a nonempty list of equality values to require every value along a
metadata path. Use `$box`, `$center`, or `$polygon` for planar regions.
`$within` is a legacy alias for `$geoWithin`. The deprecated `$uniqueDocs`
option has no effect on results. With `$geoWithin` it must precede the
shape. With `$within` it can appear on either side, and the last shape
applies if several valid shapes are supplied. Invalid regions are rejected
when creating the index.

`$geoIntersects` accepts a legacy longitude-latitude pair as `$geometry`,
in either array or document form. A legacy query pair requires exactly two
numeric coordinates. The deprecated `$uniqueDocs` option is ignored
before or after the geometry. MongoDB 8.0 also accepts a legacy
`$centerSphere` in `$geoIntersects` and returns no matches when the
circle is the last shape. Use `$geoWithin` to match locations within a circle.

For a GeoJSON `GeometryCollection`, `$geoIntersects` ignores the wrapper’s
`crs` field. Each member must have a supported coordinate reference system
or omit `crs`. A malformed member invalidates the entire query geometry.
Stored collections with invalid members do not match. Nested geometry
collections are unsupported.

Use `$geoIntersects` with `$geometry` to expire a series whose metadata
geometry overlaps the query geometry. For example, a stored LineString
can cross a queried polygon even when both endpoints are outside it. A
point on an edge or vertex of the polygon also matches.
Point, LineString, and Polygon geometries, their multipart forms, and
non-nested GeometryCollection values are supported. A multipart geometry
can match through any component. Spherical filters use the first two
ordinates of a GeoJSON position. Invalid `$geoIntersects` query geometries
are rejected at index creation. Consecutive duplicate LineString positions
are ignored. A line must retain at least two positions.

For planar `$center`, points aligned with the center on either axis are
included at the circle boundary even if subtracting the center rounds
their distance slightly past the radius.

`$box`, `$center`, `$centerSphere`, and legacy `$polygon` accept
ordered documents as argument lists. Values are read in field order.
`$box` uses its first two arguments, while circle shapes require exactly
two and polygon vertices remain coordinate pairs.

Both `$center` and `$centerSphere` accept positive infinity as an unbounded
radius. `$centerSphere` still requires valid longitude and latitude.

Use `$centerSphere` for circular filters on longitude and latitude. Supply the
radius in radians. FerretDB matches legacy coordinate pairs and GeoJSON
points, lines, polygons, and multipart geometries. A line or polygon must
be entirely inside the circle, and every member of a geometry collection
must be inside.

`$geometry` also accepts GeoJSON Polygon and MultiPolygon regions for
Point and MultiPoint metadata with the default coordinate system. A
MultiPoint matches when every coordinate is inside the region. Polygon
holes exclude points from the filter. Rings must close without crossing
or repeating a nonconsecutive vertex. Holes must be inside the exterior
ring and may neither overlap nor nest.
Polygon and MultiPolygon regions also match GeoJSON LineString and
MultiLineString values when their segments stay inside the region.
Stored Polygon and MultiPolygon values also match when each area fits
inside a queried polygon component and avoids its holes.
A stored GeoJSON `GeometryCollection` matches when every member fits.
Use a nonempty `geometries` array of GeoJSON objects without nested collections.

You can also declare the default coordinate system explicitly. Set
`crs.type` to `"name"` and `crs.properties.name` to either `EPSG:4326`
or `urn:ogc:def:crs:OGC:1.3:CRS84`. Coordinates use longitude followed
by latitude with either spelling.

To query a region larger than a hemisphere, supply one ring in a GeoJSON
`Polygon` and set `crs` on the query geometry:

```javascript
crs: {
  type: "name",
  properties: { name: "urn:x-mongodb:crs:strictwinding:EPSG:4326" }
}
```

With this coordinate reference system, the interior lies to the left as you
traverse the ring. The default coordinate reference system selects the
smaller side of the ring.
