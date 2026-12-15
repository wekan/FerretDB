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
- Set `expireAfterSeconds` on creation to enable automatic retention. When
  `bucketMaxSpanSeconds` and `bucketRoundingSeconds` define a custom window,
  SQLite indexes bucket membership by time window and metadata and deletes
  the group after its newest measurement expires. The named granularities
  still use a maximum-span grace period. Cleanup runs on the configured TTL
  interval.
- SQLite continues to store measurement documents individually. Physical
  bucket documents and MongoDB's `system.buckets` namespaces are pending.

## Change retention

Run `collMod` to enable or change the interval on an existing time-series
collection. Use `"off"` to disable expiration.

```javascript
db.runCommand({ collMod: "temperature", expireAfterSeconds: 86400 });
db.runCommand({ collMod: "temperature", expireAfterSeconds: "off" });
```

Check the current interval in `options.expireAfterSeconds` from `listCollections`.
