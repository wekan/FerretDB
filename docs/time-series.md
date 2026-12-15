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
- Set `expireAfterSeconds` on creation to enable automatic retention. The
  TTL monitor removes measurements by their internal record IDs, so a newer
  measurement with the same `_id` is preserved. SQLite currently adds the
  configured maximum bucket span to the retention interval because it stores
  individual measurements. Cleanup runs on the configured TTL interval.
- Physical bucket storage, MongoDB's `system.buckets` namespaces, and changing
  retention via `collMod` are pending.
