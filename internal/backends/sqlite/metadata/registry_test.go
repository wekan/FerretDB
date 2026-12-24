// Copyright 2021 FerretDB Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package metadata

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/text/unicode/norm"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/state"
	"github.com/FerretDB/FerretDB/internal/util/testutil"
	"github.com/FerretDB/FerretDB/internal/util/testutil/teststress"
)

func mustCollectionGet(t *testing.T, ctx context.Context, r *Registry, dbName, collectionName string) *Collection {
	t.Helper()
	c, err := r.CollectionGet(ctx, dbName, collectionName)
	require.NoError(t, err)
	return c
}

func TestCollectionValidationSettings(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	uri := testutil.TestSQLiteURI(t, "")
	db := testutil.DatabaseName(t)
	original := backends.ValidationOptions{Validator: "{}", Level: "strict", Action: "error"}
	func() {
		r, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
		require.NoError(t, err)
		defer r.Close()
		created, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: db, Name: "orders", Validation: original})
		require.NoError(t, err)
		require.True(t, created)
		require.NoError(t, r.SetValidation(ctx, db, "orders", backends.ValidationOptions{Level: "moderate"}))
	}()
	reopened, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(reopened.Close)
	original.Level = "moderate"
	require.Equal(t, original, mustCollectionGet(t, ctx, reopened, db, "orders").Settings.Validation)
}

func TestTimeSeriesCollectionSettings(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	uri := testutil.TestSQLiteURI(t, "")
	r, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)

	dbName := testutil.DatabaseName(t)
	options := backends.TimeSeriesOptions{
		TimeField: "measuredAt", MetaField: "sensor", HasMetaField: true,
		BucketMaxSpanSeconds: 300, BucketRoundingSeconds: 300,
		ExpireAfterSeconds: 0,
	}
	func() {
		defer r.Close()
		created, err := r.CollectionCreate(ctx, &CollectionCreateParams{
			DBName: dbName, Name: "measurements", TimeSeries: options,
		})
		require.NoError(t, err)
		require.True(t, created)

		// Looking up a collection through implicit creation must preserve its options.
		created, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: "measurements"})
		require.NoError(t, err)
		require.False(t, created)
		collection := mustCollectionGet(t, ctx, r, dbName, "measurements")
		require.Equal(t, options, collection.Settings.TimeSeries)
		collection.Settings.TimeSeries.TimeField = "modified"
		require.Equal(t, options, mustCollectionGet(t, ctx, r, dbName, "measurements").Settings.TimeSeries)
	}()

	reopened, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(reopened.Close)
	require.Equal(t, options, mustCollectionGet(t, ctx, reopened, dbName, "measurements").Settings.TimeSeries)

	settings := Settings{TimeSeries: options}
	require.NoError(t, settings.Scan(`{"uuid":"legacy"}`))
	require.Equal(t, "legacy", settings.UUID)
	require.Zero(t, settings.TimeSeries)
	value, err := settings.Value()
	require.NoError(t, err)
	require.NotContains(t, value, "timeseries")
}

func TestTimeSeriesRetentionSharedCatalog(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	uri := testutil.TestSQLiteURI(t, "")
	sp, err := state.NewProvider("")
	require.NoError(t, err)

	writer, err := NewRegistry(uri, 10, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(writer.Close)
	dbName := testutil.DatabaseName(t)
	const name = "measurements"
	_, err = writer.CollectionCreate(ctx, &CollectionCreateParams{
		DBName: dbName, Name: name,
		TimeSeries: backends.TimeSeriesOptions{TimeField: "t", BucketMaxSpanSeconds: 60, ExpireAfterSeconds: 0},
	})
	require.NoError(t, err)

	collection := mustCollectionGet(t, ctx, writer, dbName, name)
	q := fmt.Sprintf("INSERT INTO %q (%s) VALUES (jsonb(?))", collection.TableName, DefaultColumn)
	_, err = writer.DatabaseGetExisting(ctx, dbName).ExecContext(ctx, q, `{"t":0}`)
	require.NoError(t, err)

	reader, err := NewRegistry(uri, 10, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(reader.Close)
	require.Zero(t, mustCollectionGet(t, ctx, reader, dbName, name).Settings.TimeSeries.ExpireAfterSeconds)

	require.NoError(t, writer.SetTimeSeriesRetention(ctx, dbName, name, -1))
	// The second registry still has a cached zero-second configuration.
	require.Zero(t, mustCollectionGet(t, ctx, reader, dbName, name).Settings.TimeSeries.ExpireAfterSeconds)
	deleted, err := reader.ExpireTimeSeries(ctx, dbName, name, time.Now())
	require.NoError(t, err)
	require.Zero(t, deleted)
	require.EqualValues(t, -1, mustCollectionGet(t, ctx, reader, dbName, name).Settings.TimeSeries.ExpireAfterSeconds)

	require.NoError(t, writer.SetTimeSeriesRetention(ctx, dbName, name, 30))
	list, err := reader.CollectionList(ctx, dbName)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.EqualValues(t, 30, list[0].Settings.TimeSeries.ExpireAfterSeconds)
	deleted, err = reader.ExpireTimeSeries(ctx, dbName, name, time.Now())
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)

}

func TestTimeSeriesBucketExpirationBeforeEpoch(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	uri := testutil.TestSQLiteURI(t, "")
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := NewRegistry(uri, 10, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)
	dbName := testutil.DatabaseName(t)
	const name = "measurements"
	_, err = r.CollectionCreate(ctx, &CollectionCreateParams{
		DBName: dbName, Name: name,
		TimeSeries: backends.TimeSeriesOptions{TimeField: "t", BucketRoundingSeconds: 1, BucketMaxSpanSeconds: 1, ExpireAfterSeconds: 0},
	})
	require.NoError(t, err)
	collection := mustCollectionGet(t, ctx, r, dbName, name)
	db := r.DatabaseGetExisting(ctx, dbName)
	q := fmt.Sprintf("INSERT INTO %q (%s) VALUES (jsonb(?)), (jsonb(?)), (jsonb(?))", collection.TableName, DefaultColumn)
	_, err = db.ExecContext(ctx, q, `{"t":-1001}`, `{"t":-1000}`, `{"t":-1}`)
	require.NoError(t, err)

	// Simulate a collection created before the internal bucket index existed.
	indexName := collection.TableName + "__ferretdb_buckets"
	_, err = db.ExecContext(ctx, "DROP INDEX "+journalIdentifier(indexName))
	require.NoError(t, err)

	deleted, err := r.ExpireTimeSeries(ctx, dbName, name, time.UnixMilli(-1000))
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted, "the newer row in the same negative window keeps that bucket")
	var indexCount int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE type = 'index' AND name = ?", indexName).Scan(&indexCount))
	require.Equal(t, 1, indexCount)

	deleted, err = r.ExpireTimeSeries(ctx, dbName, name, time.UnixMilli(-1))
	require.NoError(t, err)
	require.EqualValues(t, 2, deleted)
}

func TestTimeSeriesOverlappingBucketAssignment(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	uri := testutil.TestSQLiteURI(t, "")
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := NewRegistry(uri, 10, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)
	dbName := testutil.DatabaseName(t)
	const name = "measurements"
	_, err = r.CollectionCreate(ctx, &CollectionCreateParams{
		DBName: dbName, Name: name,
		TimeSeries: backends.TimeSeriesOptions{TimeField: "t", MetaField: "sensor", HasMetaField: true,
			Granularity: "seconds", BucketMaxSpanSeconds: 3600, ExpireAfterSeconds: 0},
	})
	require.NoError(t, err)
	collection := mustCollectionGet(t, ctx, r, dbName, name)
	db := r.DatabaseGetExisting(ctx, dbName)
	table := journalIdentifier(collection.TableName)
	insert := fmt.Sprintf("INSERT INTO %s (%s) VALUES (jsonb(?))", table, DefaultColumn)
	for _, doc := range []string{
		`{"t":70000,"sensor":"A"}`,
		`{"t":130000,"sensor":"A"}`,
		`{"t":3659000,"sensor":"A"}`,
		`{"t":3660000,"sensor":"A"}`,
		`{"t":30000,"sensor":"A"}`,
		`{"t":120000,"sensor":"B"}`,
		`{"t":-1,"sensor":"B"}`,
	} {
		_, err = db.ExecContext(ctx, insert, doc)
		require.NoError(t, err)
	}

	q := fmt.Sprintf("SELECT %s FROM %s ORDER BY %s", timeSeriesBucketStart, table, RecordIDColumn)
	rows, err := db.QueryContext(ctx, q)
	require.NoError(t, err)
	defer rows.Close()
	var starts []int64
	for rows.Next() {
		var start int64
		require.NoError(t, rows.Scan(&start))
		starts = append(starts, start)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []int64{60000, 60000, 60000, 3660000, 0, 120000, -60000}, starts)
	require.NoError(t, rows.Close())

	deleted, err := r.ExpireTimeSeries(ctx, dbName, name, time.UnixMilli(130000))
	require.NoError(t, err)
	require.EqualValues(t, 3, deleted)
	deleted, err = r.ExpireTimeSeries(ctx, dbName, name, time.UnixMilli(3659000))
	require.NoError(t, err)
	require.EqualValues(t, 3, deleted)
	deleted, err = r.ExpireTimeSeries(ctx, dbName, name, time.UnixMilli(3660000))
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)

	// A pre-upgrade collection has no bucket column, trigger, or index.
	for _, sql := range []string{
		"DROP TRIGGER " + journalIdentifier(collection.TableName+"__ferretdb_bucket_catalog_assign"),
		"DROP TRIGGER " + journalIdentifier(collection.TableName+"__ferretdb_bucket_catalog_delete"),
		"DROP TRIGGER " + journalIdentifier(collection.TableName+"__ferretdb_bucket_catalog_update"),
		"DROP INDEX " + journalIdentifier(collection.TableName+"__ferretdb_bucket_catalog_members"),
		"DROP TABLE " + timeSeriesBucketCatalog(collection.TableName),
		"DROP TRIGGER " + journalIdentifier(collection.TableName+timeSeriesBucketAssign),
		"DROP INDEX " + journalIdentifier(collection.TableName+"__ferretdb_bucket_members"),
		"ALTER TABLE " + table + " DROP COLUMN " + timeSeriesBucketID,
		"ALTER TABLE " + table + " DROP COLUMN " + timeSeriesBucketStart,
	} {
		_, err := db.ExecContext(ctx, sql)
		require.NoError(t, err)
	}
	_, err = db.ExecContext(ctx, insert, `{"t":60000,"sensor":"legacy"}`)
	require.NoError(t, err)
	deleted, err = r.ExpireTimeSeries(ctx, dbName, name, time.UnixMilli(120000))
	require.NoError(t, err)
	require.Zero(t, deleted, "legacy measurements keep their conservative grace period")
	deleted, err = r.ExpireTimeSeries(ctx, dbName, name, time.UnixMilli(3660000))
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)

}

func TestTimeSeriesBucketCountRollover(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		opts backends.TimeSeriesOptions
	}{
		{name: "Named", opts: backends.TimeSeriesOptions{Granularity: "seconds", BucketMaxSpanSeconds: 3600}},
		{name: "Fixed", opts: backends.TimeSeriesOptions{BucketMaxSpanSeconds: 60, BucketRoundingSeconds: 60}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Ctx(t)
			sp, err := state.NewProvider("")
			require.NoError(t, err)
			r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 10, testutil.Logger(t), sp)
			require.NoError(t, err)
			t.Cleanup(r.Close)
			dbName := testutil.DatabaseName(t)
			const name = "measurements"
			opts := tc.opts
			opts.TimeField = "t"
			_, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: name, TimeSeries: opts})
			require.NoError(t, err)
			collection := mustCollectionGet(t, ctx, r, dbName, name)
			db := r.DatabaseGetExisting(ctx, dbName)
			table := journalIdentifier(collection.TableName)

			insert := fmt.Sprintf(`WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n < %d)
				INSERT INTO %s (%s) SELECT jsonb_object('t', CASE WHEN n = %d THEN 2000 ELSE 1000 END) FROM seq`,
				timeSeriesBucketLimit+1, table, DefaultColumn, timeSeriesBucketLimit+1)
			_, err = db.ExecContext(ctx, insert)
			require.NoError(t, err)

			q := fmt.Sprintf("SELECT count(*), count(DISTINCT %s), count(DISTINCT %s) FROM %s",
				timeSeriesBucketID, timeSeriesBucketStart, table)
			var rows, buckets, starts int
			require.NoError(t, db.QueryRowContext(ctx, q).Scan(&rows, &buckets, &starts))
			require.Equal(t, timeSeriesBucketLimit+1, rows)
			require.Equal(t, 2, buckets)
			require.Equal(t, 1, starts)

			// Upgrade the old count-only catalog with a closed bucket already in it.
			catalog := timeSeriesBucketCatalog(collection.TableName)
			require.NoError(t, db.InTransaction(ctx, func(tx *fsql.Tx) error {
				for _, sql := range []string{
					"DROP TRIGGER " + journalIdentifier(collection.TableName+timeSeriesBucketAssign),
					"DROP TRIGGER " + journalIdentifier(collection.TableName+timeSeriesClosureTrigger),
					"ALTER TABLE " + timeSeriesBucketCounters(collection.TableName) + " DROP COLUMN closed_schema",
					"ALTER TABLE " + timeSeriesBucketCounters(collection.TableName) + " DROP COLUMN closed_size",
					"ALTER TABLE " + catalog + " RENAME COLUMN closure_reason TO closed_by_count",
					fmt.Sprintf("CREATE TRIGGER %s AFTER INSERT ON %s BEGIN SELECT 1; END",
						journalIdentifier(collection.TableName+timeSeriesPreviousCountAssign), table),
				} {
					if _, err := tx.ExecContext(ctx, sql); err != nil {
						return err
					}
				}
				return EnsureTimeSeriesBucketAssignment(ctx, tx, collection.TableName, collection.Settings.TimeSeries)
			}))
			var closed int
			require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM "+catalog+" WHERE closure_reason = 1").Scan(&closed))
			require.Equal(t, 1, closed)
			stats, err := r.TimeSeriesStats(ctx, dbName, name)
			require.NoError(t, err)
			require.EqualValues(t, 1, stats.ClosedDueToCount)

			deleted, err := r.ExpireTimeSeries(ctx, dbName, name, time.UnixMilli(1000))
			require.NoError(t, err)
			require.EqualValues(t, timeSeriesBucketLimit, deleted)
			deleted, err = r.ExpireTimeSeries(ctx, dbName, name, time.UnixMilli(2000))
			require.NoError(t, err)
			require.EqualValues(t, 1, deleted)
		})
	}
}

func TestTimeSeriesBucketByteRollover(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		bytes     int
		firstSize int
	}{
		{name: "TargetSize", bytes: 8000, firstSize: 15},
		{name: "MinimumCount", bytes: 16000, firstSize: 10},
		{name: "HardLimit", bytes: 3200000, firstSize: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Ctx(t)
			sp, err := state.NewProvider("")
			require.NoError(t, err)
			r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 10, testutil.Logger(t), sp)
			require.NoError(t, err)
			t.Cleanup(r.Close)
			dbName := testutil.DatabaseName(t)
			const name = "measurements"
			_, err = r.CollectionCreate(ctx, &CollectionCreateParams{
				DBName: dbName, Name: name,
				TimeSeries: backends.TimeSeriesOptions{TimeField: "t", BucketMaxSpanSeconds: 60, BucketRoundingSeconds: 60},
			})
			require.NoError(t, err)
			collection := mustCollectionGet(t, ctx, r, dbName, name)
			table := journalIdentifier(collection.TableName)
			db := r.DatabaseGetExisting(ctx, dbName)
			// A previous installation already has bucket membership columns.
			// Replacing its trigger must reuse those columns.
			if tc.name == "TargetSize" {
				_, err = db.ExecContext(ctx, "DROP TRIGGER "+journalIdentifier(collection.TableName+timeSeriesBucketAssign))
				require.NoError(t, err)
				prior := fmt.Sprintf("CREATE TRIGGER %s AFTER INSERT ON %s BEGIN SELECT 1; END",
					journalIdentifier(collection.TableName+"__ferretdb_bucket_assign_bytes"), table)
				_, err = db.ExecContext(ctx, prior)
				require.NoError(t, err)
				require.NoError(t, db.InTransaction(ctx, func(tx *fsql.Tx) error {
					return EnsureTimeSeriesBucketAssignment(ctx, tx, collection.TableName, collection.Settings.TimeSeries)
				}))
				var triggers int
				err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name = ?",
					collection.TableName+"__ferretdb_bucket_assign_bytes").Scan(&triggers)
				require.NoError(t, err)
				require.Zero(t, triggers)
			}

			q := fmt.Sprintf(`WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n < ?)
				INSERT INTO %s (%s) SELECT jsonb_object('t', CASE WHEN n = ? THEN 2000 ELSE 1000 END, 'payload', ?) FROM seq`,
				table, DefaultColumn)
			_, err = db.ExecContext(ctx, q, tc.firstSize+1, tc.firstSize+1, strings.Repeat("x", tc.bytes))
			require.NoError(t, err)

			q = fmt.Sprintf("SELECT count(DISTINCT %s), max(%s) FROM %s", timeSeriesBucketID, timeSeriesBucketID, table)
			var buckets int
			var lastBucket int64
			require.NoError(t, db.QueryRowContext(ctx, q).Scan(&buckets, &lastBucket))
			require.Equal(t, 2, buckets)
			var measurements int
			q = fmt.Sprintf("SELECT count(*) FROM %s WHERE %s = ?", table, timeSeriesBucketID)
			require.NoError(t, db.QueryRowContext(ctx, q, lastBucket).Scan(&measurements))
			require.Equal(t, 1, measurements)

			deleted, err := r.ExpireTimeSeries(ctx, dbName, name, time.UnixMilli(1000))
			require.NoError(t, err)
			require.EqualValues(t, tc.firstSize, deleted)
		})
	}
}

func TestTimeSeriesBucketCatalogLifecycle(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	uri := testutil.TestSQLiteURI(t, "")
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	dbName := testutil.DatabaseName(t)
	const name = "measurements"

	var table, catalog, tableName string
	func() {
		r, err := NewRegistry(uri, 10, testutil.Logger(t), sp)
		require.NoError(t, err)
		defer r.Close()
		_, err = r.CollectionCreate(ctx, &CollectionCreateParams{
			DBName: dbName, Name: name,
			TimeSeries: backends.TimeSeriesOptions{TimeField: "t", MetaField: "sensor", HasMetaField: true, BucketMaxSpanSeconds: 60, BucketRoundingSeconds: 60},
		})
		require.NoError(t, err)
		collection := mustCollectionGet(t, ctx, r, dbName, name)
		tableName = collection.TableName
		table = journalIdentifier(tableName)
		catalog = timeSeriesBucketCatalog(collection.TableName)
		db := r.DatabaseGetExisting(ctx, dbName)
		q := fmt.Sprintf("INSERT INTO %s (%s) VALUES (jsonb(?)), (jsonb(?)), (jsonb(?))", table, DefaultColumn)
		_, err = db.ExecContext(ctx, q, `{"$s":{"p":{"t":{"t":"date"},"sensor":{"t":"string"}}},"t":1000,"sensor":"legacy"}`, `{"$s":{"p":{"t":{"t":"date"},"sensor":{"t":"string"}}},"t":2000,"sensor":"legacy"}`, `{"$s":{"p":{"t":{"t":"date"},"sensor":{"t":"string"}}},"t":3000,"sensor":"legacy"}`)
		require.NoError(t, err)
		require.NoError(t, db.InTransaction(ctx, func(tx *fsql.Tx) error {
			return RecordTimeSeriesInserts(ctx, tx, tableName, collection.Settings.TimeSeries, 0)
		}))
		// Simulate the earlier catalog and execution counter layouts.
		_, err = db.ExecContext(ctx, "DROP TRIGGER "+journalIdentifier(tableName+timeSeriesBucketAssign))
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, "DROP TRIGGER "+journalIdentifier(tableName+timeSeriesClosureTrigger))
		require.NoError(t, err)
		for _, column := range []string{"closed_count", "closed_schema", "closed_size", "closed_time_forward", "reopened", "archived_time_backward", "closed_reopening"} {
			_, err = db.ExecContext(ctx, "ALTER TABLE "+timeSeriesBucketCounters(tableName)+" DROP COLUMN "+column)
			require.NoError(t, err)
		}
		_, err = db.ExecContext(ctx, fmt.Sprintf("CREATE TRIGGER %s AFTER INSERT ON %s BEGIN SELECT 1; END",
			journalIdentifier(tableName+"__ferretdb_bucket_assign_catalog"), table))
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, fmt.Sprintf("UPDATE %s SET bytes = (SELECT sum(length(CAST(%s AS BLOB))) FROM %s)",
			catalog, DefaultColumn, table))
		require.NoError(t, err)
	}()

	r, err := NewRegistry(uri, 10, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)
	db := r.DatabaseGetExisting(ctx, dbName)
	collection := mustCollectionGet(t, ctx, r, dbName, name)
	require.NoError(t, db.InTransaction(ctx, func(tx *fsql.Tx) error {
		return EnsureTimeSeriesBucketAssignment(ctx, tx, tableName, collection.Settings.TimeSeries)
	}))
	check := func(wantCount, wantEarliest, wantLatest int64) {
		t.Helper()
		var count, earliest, latest, bytes, actualBytes, start int64
		q := "SELECT measurements, earliest, latest, bytes, start FROM " + catalog
		require.NoError(t, db.QueryRowContext(ctx, q).Scan(&count, &earliest, &latest, &bytes, &start))
		q = fmt.Sprintf(`SELECT sum(length(jsonb_remove(%s, '$.sensor', '$."$s".p.sensor'))) FROM %s`, DefaultColumn, table)
		require.NoError(t, db.QueryRowContext(ctx, q).Scan(&actualBytes))
		require.Equal(t, wantCount, count)
		require.Equal(t, wantEarliest, earliest)
		require.Equal(t, wantLatest, latest)
		require.Equal(t, actualBytes, bytes)
		require.Zero(t, start)
	}
	check(3, 1000, 3000)
	var fieldType string
	require.NoError(t, db.QueryRowContext(ctx, "SELECT value FROM "+catalog+", json_each(schema)").Scan(&fieldType))
	require.Equal(t, "date", fieldType)
	stats, err := r.TimeSeriesStats(ctx, dbName, name)
	require.NoError(t, err)
	require.EqualValues(t, 1, stats.Inserts)
	require.Zero(t, stats.Updates)
	require.Zero(t, stats.ClosedDueToCount)
	require.EqualValues(t, 3, stats.MeasurementsCommitted)

	// Upgrade the lookup counters without rebuilding the current catalog
	// or resetting earlier write statistics.
	for _, sql := range []string{
		"DROP TRIGGER " + journalIdentifier(tableName+timeSeriesBucketAssign),
		fmt.Sprintf("CREATE TRIGGER %s AFTER INSERT ON %s BEGIN SELECT 1; END",
			journalIdentifier(tableName+timeSeriesPreviousQueryAssign), table),
		"DROP TRIGGER " + journalIdentifier(tableName+timeSeriesClosureTrigger),
		"ALTER TABLE " + timeSeriesBucketCounters(tableName) + " DROP COLUMN fetched",
		"ALTER TABLE " + timeSeriesBucketCounters(tableName) + " DROP COLUMN queried",
		"ALTER TABLE " + timeSeriesBucketCounters(tableName) + " DROP COLUMN opened_metadata",
		"ALTER TABLE " + timeSeriesBucketCounters(tableName) + " DROP COLUMN kept_open_large",
		"ALTER TABLE " + catalog + " DROP COLUMN kept_open_large",
		"ALTER TABLE " + timeSeriesBucketCounters(tableName) + " DROP COLUMN converted_unsorted",
		"ALTER TABLE " + timeSeriesBucketCounters(tableName) + " DROP COLUMN batch_watermark",
		"ALTER TABLE " + catalog + " DROP COLUMN unsorted",
	} {
		_, err = db.ExecContext(ctx, sql)
		require.NoError(t, err)
	}
	stats, err = r.TimeSeriesStats(ctx, dbName, name)
	require.NoError(t, err)
	require.EqualValues(t, 3, stats.MeasurementsCommitted)
	require.Zero(t, stats.Fetched)
	require.Zero(t, stats.Queried)
	require.EqualValues(t, 1, stats.QueriesFailed)
	require.Zero(t, stats.OpenedDueToMetadata)
	require.Zero(t, stats.KeptOpenDueToLargeMeasurements)
	require.Zero(t, stats.ConvertedToUnsorted)
	check(3, 1000, 3000)

	// A catalog that already tracks closure reasons must be reused, not rebuilt.
	require.NoError(t, db.InTransaction(ctx, func(tx *fsql.Tx) error {
		for _, sql := range []string{
			"DROP TRIGGER " + journalIdentifier(tableName+timeSeriesBucketAssign),
			fmt.Sprintf("CREATE TRIGGER %s AFTER INSERT ON %s BEGIN SELECT 1; END",
				journalIdentifier(tableName+timeSeriesPreviousTimeAssign), table),
			"UPDATE " + catalog + " SET closure_reason = 4",
		} {
			if _, err := tx.ExecContext(ctx, sql); err != nil {
				return err
			}
		}
		return EnsureTimeSeriesBucketAssignment(ctx, tx, tableName, collection.Settings.TimeSeries)
	}))
	var reason int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT closure_reason FROM "+catalog).Scan(&reason))
	require.Equal(t, timeSeriesClosedByTimeForward, reason)

	_, err = db.ExecContext(ctx, fmt.Sprintf("DELETE FROM %s WHERE %s = 1", table, RecordIDColumn))
	require.NoError(t, err)
	check(2, 2000, 3000)

	q := fmt.Sprintf("UPDATE %s SET %s = jsonb(?) WHERE %s = 3", table, DefaultColumn, RecordIDColumn)
	_, err = db.ExecContext(ctx, q, `{"t":2500,"sensor":"expanded metadata"}`)
	require.NoError(t, err)
	check(2, 2000, 2500)

	deleted, err := r.ExpireTimeSeries(ctx, dbName, name, time.UnixMilli(2500))
	require.NoError(t, err)
	require.EqualValues(t, 2, deleted)
	var count int64
	require.NoError(t, db.QueryRowContext(ctx, "SELECT count(*) FROM "+catalog).Scan(&count))
	require.Zero(t, count)

	dropped, err := r.CollectionDrop(ctx, dbName, name)
	require.NoError(t, err)
	require.True(t, dropped)
	require.ErrorContains(t, db.QueryRowContext(ctx, "SELECT count(*) FROM "+catalog).Scan(&count), "no such table")
	require.ErrorContains(t, db.QueryRowContext(ctx, "SELECT count(*) FROM "+timeSeriesBucketCounters(tableName)).Scan(&count), "no such table")
}

func TestDiscoverCommittedDatabaseFiles(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	uri := testutil.TestSQLiteURI(t, "")
	r, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	require.Nil(t, r.DatabaseGetExisting(ctx, "external"))
	require.Empty(t, r.DatabaseList(ctx))
	openExternal := func(name string) *sql.DB {
		t.Helper()
		db, err := sql.Open("sqlite", filepath.Join(strings.TrimPrefix(uri, "file:"), name+".sqlite"))
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		return db
	}
	external := openExternal("external")
	_, err = external.ExecContext(ctx, "CREATE TABLE outside_table (id INTEGER)")
	require.NoError(t, err)
	require.Nil(t, r.DatabaseGetExisting(ctx, "external"))
	require.Empty(t, r.DatabaseList(ctx))
	_, err = r.DatabaseGetOrCreate(ctx, "external")
	require.ErrorContains(t, err, "not a registered database")
	var count int
	require.NoError(t, external.QueryRowContext(ctx, "SELECT count(*) FROM outside_table").Scan(&count))

	_, err = external.ExecContext(ctx, fmt.Sprintf("CREATE TABLE %q (name TEXT, table_name TEXT, settings TEXT)", metadataTableName))
	require.NoError(t, err)
	require.Equal(t, []string{"external"}, r.DatabaseList(ctx))
	require.NotNil(t, r.DatabaseGetExisting(ctx, "external"))
	_, err = r.DatabaseGetOrCreate(ctx, "external")
	require.NoError(t, err)
	require.NoError(t, external.QueryRowContext(ctx, "SELECT count(*) FROM outside_table").Scan(&count))
}

func TestDiscoverCommittedCollections(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	dbName := testutil.DatabaseName(t)
	db, err := r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	require.Nil(t, mustCollectionGet(t, ctx, r, dbName, "external_lookup"))

	register := func(name string) {
		t.Helper()
		physical := name + "_table"
		_, err = db.ExecContext(ctx, fmt.Sprintf("CREATE TABLE %q (%s BLOB NOT NULL) STRICT", physical, DefaultColumn))
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, fmt.Sprintf("INSERT INTO %q (name, table_name, settings) VALUES (?, ?, ?)", metadataTableName),
			name, physical, `{"storage":"jsonb"}`)
		require.NoError(t, err)
	}
	register("external_lookup")
	lookup := mustCollectionGet(t, ctx, r, dbName, "external_lookup")
	require.NotNil(t, lookup)
	require.Equal(t, "external_lookup_table", lookup.TableName)
	require.True(t, lookup.JSONB())
	lookup.TableName = "changed"
	require.Equal(t, "external_lookup_table", mustCollectionGet(t, ctx, r, dbName, "external_lookup").TableName)

	register("external_list")
	register("external_create")
	created, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: "external_create"})
	require.NoError(t, err)
	require.False(t, created)
	register("external_list_late")
	_, err = db.ExecContext(ctx, fmt.Sprintf("INSERT INTO %q (name, table_name, settings) VALUES (?, ?, ?)", metadataTableName),
		"missing_table", "absent", "{}")
	require.NoError(t, err)
	require.Nil(t, mustCollectionGet(t, ctx, r, dbName, "missing_table"))

	colls, err := r.CollectionList(ctx, dbName)
	require.NoError(t, err)
	require.Len(t, colls, 4)
	require.Equal(t, "external_create", colls[0].Name)
	require.Equal(t, "external_list", colls[1].Name)
	require.Equal(t, "external_list_late", colls[2].Name)
	require.Equal(t, "external_lookup", colls[3].Name)
}

func TestIndexUpgradeProgressFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "progress", "index-migration.json")
	t.Setenv("FERRETDB_INDEX_MIGRATION_STATUS_FILE", path)
	r := &Registry{l: testutil.Logger(t)}
	want := indexUpgradeProgress{
		Phase: "running", Database: "db", Collection: "cards", Index: "listId_1", Step: 2, Total: 20,
	}
	r.writeIndexUpgradeProgress(want)

	b, err := os.ReadFile(path)
	require.NoError(t, err)
	var got indexUpgradeProgress
	require.NoError(t, json.Unmarshal(b, &got))
	require.Equal(t, want.Phase, got.Phase)
	require.Equal(t, want.Collection, got.Collection)
	require.Equal(t, want.Index, got.Index)
	require.Equal(t, want.Step, got.Step)
	require.Equal(t, want.Total, got.Total)
	require.False(t, got.UpdatedAt.IsZero())
	info, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

// testCollection creates, tests, and drops a unique collection in the existing database.
func testCollection(t *testing.T, ctx context.Context, r *Registry, db *fsql.DB, dbName, collectionName string) {
	t.Helper()

	c := mustCollectionGet(t, ctx, r, dbName, collectionName)
	require.Nil(t, c)

	created, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
	require.NoError(t, err)
	require.True(t, created)

	created, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
	require.NoError(t, err)
	require.False(t, created)

	c = mustCollectionGet(t, ctx, r, dbName, collectionName)
	require.NotNil(t, c)
	require.Equal(t, collectionName, c.Name)

	list, err := r.CollectionList(ctx, dbName)
	require.NoError(t, err)
	require.Contains(t, list, c)

	q := fmt.Sprintf("INSERT INTO %q (%s) VALUES(jsonb(?))", c.TableName, DefaultColumn) // collections are JSONB (storage.go)
	doc := `{"$s": {"p": {"_id": {"t": "int"}}, "$k": ["_id"]}, "_id": 42}`
	_, err = db.ExecContext(ctx, q, doc)
	require.NoError(t, err)

	dropped, err := r.CollectionDrop(ctx, dbName, collectionName)
	require.NoError(t, err)
	require.True(t, dropped)

	dropped, err = r.CollectionDrop(ctx, dbName, collectionName)
	require.NoError(t, err)
	require.False(t, dropped)

	c = mustCollectionGet(t, ctx, r, dbName, collectionName)
	require.Nil(t, c)
}

func TestCreateDrop(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	dbName := testutil.DatabaseName(t)

	db, err := r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	require.NotNil(t, db)

	state := sp.Get()
	require.Equal(t, "SQLite", state.BackendName)
	require.Equal(t, "3.54.1", state.BackendVersion)

	collectionName := testutil.CollectionName(t)

	testCollection(t, ctx, r, db, dbName, collectionName)
}

// TestCollectionCreateAdoptsOrphanTable is the regression test for orphan-table adoption:
// collectionCreate must ADOPT a physical table that exists on disk but whose
// metadata row is gone (an orphan left by an interrupted migration or a crash),
// instead of failing with `table "<db>.<coll>_<hash>" already exists`. That
// error, raised from an upsert's CreateCollection, surfaced as an
// unhandled rejection in the client's scheduler and crash-looped the server so its web
// port never stayed open.
func TestCollectionCreateAdoptsOrphanTable(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	dbName := testutil.DatabaseName(t)

	db, err := r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	require.NotNil(t, db)

	collectionName := testutil.CollectionName(t)

	// Create normally: physical table + metadata row + in-memory registration.
	created, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
	require.NoError(t, err)
	require.True(t, created)

	c := mustCollectionGet(t, ctx, r, dbName, collectionName)
	require.NotNil(t, c)
	tableName := c.TableName

	// Orphan the table: drop its metadata row and forget it in memory, but leave
	// the physical table on disk — exactly the desync that #6476 hit.
	_, err = db.ExecContext(ctx, fmt.Sprintf("DELETE FROM %q WHERE table_name = ?", metadataTableName), tableName)
	require.NoError(t, err)

	r.rw.Lock()
	delete(r.colls[dbName], collectionName)
	r.rw.Unlock()

	require.Nil(t, mustCollectionGet(t, ctx, r, dbName, collectionName), "collection must look absent after orphaning")

	// Re-creating it (as an upsert's CreateCollection does) must SUCCEED by
	// adopting the orphaned table, not error with "table already exists".
	created, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
	require.NoError(t, err, "collectionCreate must adopt an orphaned physical table, not fail on it")
	require.True(t, created)

	c = mustCollectionGet(t, ctx, r, dbName, collectionName)
	require.NotNil(t, c, "collection must be registered again")
	require.Equal(t, tableName, c.TableName, "must re-adopt the SAME deterministic table")

	// And the adopted collection must be usable (insert + read back).
	_, err = db.ExecContext(ctx, fmt.Sprintf("INSERT INTO %q (%s) VALUES (jsonb(?))", tableName, DefaultColumn), `{"_id":"x"}`)
	require.NoError(t, err)
}

// The capped oplog gets an expression index on its Timestamp value, and SQLite's
// planner USES it for the tail's {ts: {$gt: ?}} range — so an idle tail is an index
// range scan, not a full scan of the whole capped collection on every awaitData poll.
func TestOplogTsIndexUsedForTailRange(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	// The oplog ts index is created only for the capped local.oplog.rs.
	db, err := r.DatabaseGetOrCreate(ctx, "local")
	require.NoError(t, err)
	require.NotNil(t, db)

	created, err := r.CollectionCreate(ctx, &CollectionCreateParams{
		DBName: "local", Name: "oplog.rs", CappedSize: 16 * 1024 * 1024,
	})
	require.NoError(t, err)
	require.True(t, created)

	c := mustCollectionGet(t, ctx, r, "local", "oplog.rs")
	require.NotNil(t, c)
	tableName := c.TableName
	indexName := tableName + "_ts"

	// The ts expression index exists on the oplog table.
	var idxCount int
	err = db.QueryRowContext(ctx,
		`SELECT count(*) FROM sqlite_master WHERE type='index' AND tbl_name=? AND name=?`,
		tableName, indexName,
	).Scan(&idxCount)
	require.NoError(t, err)
	require.Equal(t, 1, idxCount, "the oplog ts expression index must be created")

	// The planner uses it for the range predicate query.go emits for {ts: {$gt: ?}}.
	q := fmt.Sprintf(
		`EXPLAIN QUERY PLAN SELECT %s FROM %q WHERE %s->>"ts" > ?`,
		DefaultColumn, tableName, DefaultColumn,
	)
	rows, err := db.QueryContext(ctx, q, 5)
	require.NoError(t, err)
	defer rows.Close()

	var usesIndex bool
	var plan string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notused, &detail))
		plan += detail + "\n"
		if strings.Contains(detail, indexName) {
			usesIndex = true
		}
	}
	require.NoError(t, rows.Err())
	require.True(t, usesIndex, "the planner must use the oplog ts index for the tail range; plan was:\n%s", plan)
}

// A `{field: {$in: [id, null]}}` filter (a board's card scope when no subtasks
// default board is set) pushes down as `(expr IN (?) OR expr IS NULL OR array-arm)`,
// and SQLite's planner uses the field's expression index for it (an OR-union of
// index lookups) — so such a query is an index search, not a full-table scan that
// pins CPU on every poll. Regression guard for the 10.22 "lists load but cards never
// do" fix.
func TestInWithNullUsesIndex(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	dbName := testutil.DatabaseName(t)
	db, err := r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)

	collectionName := testutil.CollectionName(t)
	_, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
	require.NoError(t, err)

	// The Mongo-level index the client declares on boardId (built as an expression index
	// on _ferretdb_sjson->"boardId", the same expression the WHERE references).
	require.NoError(t, r.indexesCreate(ctx, dbName, collectionName, []IndexInfo{{
		Name: "boardId",
		Key:  []IndexKeyPair{{Field: "boardId"}},
	}}))

	c := mustCollectionGet(t, ctx, r, dbName, collectionName)
	require.NotNil(t, c)
	tableName := c.TableName

	// The exact WHERE inCondition emits for {boardId: {$in: [id, null]}} (see
	// query_test.go InWithNullPushed): all three arms reference the indexed expression.
	e := fmt.Sprintf(`%s->"boardId"`, DefaultColumn)
	where := fmt.Sprintf(`(%[1]s IN (?) OR %[1]s = 'null' OR %[1]s IS NULL OR (%[1]s >= '[' AND %[1]s < '\'))`, e)
	q := fmt.Sprintf(`EXPLAIN QUERY PLAN SELECT %s FROM %q WHERE %s`, DefaultColumn, tableName, where)

	rows, err := db.QueryContext(ctx, q, `"B"`)
	require.NoError(t, err)
	defer rows.Close()

	var usesIndex bool
	var plan string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notused, &detail))
		plan += detail + "\n"
		if strings.Contains(detail, "USING INDEX") || strings.Contains(detail, "_boardId") {
			usesIndex = true
		}
	}
	require.NoError(t, rows.Err())
	require.True(t, usesIndex, "the $in-with-null WHERE must use the boardId index, not SCAN; plan was:\n%s", plan)
	require.NotContains(t, plan, "SCAN", "must not full-scan the table; plan was:\n%s", plan)
}

// A dotted-path equality (e.g. a Meteor-Files attachment lookup `{'meta.cardId': X}`)
// pushes down as the NESTED expression `col->"meta"->"cardId"`, which matches the
// nested expression index the registry builds for a dotted index key — so SQLite
// serves it as an index search, not a full-table scan on every poll (the card-open
// 42s / idle-CPU fix).
func TestDottedPathEqualityUsesIndex(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	dbName := testutil.DatabaseName(t)
	db, err := r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)

	collectionName := testutil.CollectionName(t)
	_, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
	require.NoError(t, err)

	// The nested index the client declares on the denormalized attachment key.
	require.NoError(t, r.indexesCreate(ctx, dbName, collectionName, []IndexInfo{{
		Name: "meta_cardId",
		Key:  []IndexKeyPair{{Field: "meta.cardId"}},
	}}))

	c := mustCollectionGet(t, ctx, r, dbName, collectionName)
	require.NotNil(t, c)
	tableName := c.TableName

	// The exact WHERE prepareWhereClause emits for {'meta.cardId': X} (see
	// query_test.go DottedPathEqualityPushed): the nested -> expression + array arm.
	e := fmt.Sprintf(`%s->"meta"->"cardId"`, DefaultColumn)
	where := fmt.Sprintf(`(%[1]s = ? OR (%[1]s >= '[' AND %[1]s < '\'))`, e)
	q := fmt.Sprintf(`EXPLAIN QUERY PLAN SELECT %s FROM %q WHERE %s`, DefaultColumn, tableName, where)

	rows, err := db.QueryContext(ctx, q, `"C"`)
	require.NoError(t, err)
	defer rows.Close()

	var usesIndex bool
	var plan string
	for rows.Next() {
		var id, parent, notused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &notused, &detail))
		plan += detail + "\n"
		if strings.Contains(detail, "USING INDEX") || strings.Contains(detail, "meta_cardId") {
			usesIndex = true
		}
	}
	require.NoError(t, rows.Err())
	require.True(t, usesIndex, "the dotted-path WHERE must use the nested meta.cardId index; plan was:\n%s", plan)
	require.NotContains(t, plan, "SCAN", "must not full-scan; plan was:\n%s", plan)
}

func TestCreateDropStress(t *testing.T) {
	// Otherwise, the test might fail with "database schema has changed".
	// That error code is SQLITE_SCHEMA (17).
	// See https://www.sqlite.org/rescode.html#schema and https://www.sqlite.org/compile.html#max_schema_retry
	const n = 50

	ctx := testutil.Ctx(t)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	for testName, params := range map[string]string{
		"dir":              "",
		"dir-immediate":    "?_txlock=immediate",
		"memory":           "?mode=memory",
		"memory-immediate": "?mode=memory&_txlock=immediate",
	} {
		t.Run(testName, func(t *testing.T) {
			uri := testutil.TestSQLiteURI(t, "") + params

			var r *Registry
			r, err = NewRegistry(uri, 100, testutil.Logger(t), sp)
			require.NoError(t, err)
			t.Cleanup(r.Close)

			dbName := "db"

			db, err := r.DatabaseGetOrCreate(ctx, dbName)
			require.NoError(t, err)
			require.NotNil(t, db)

			var i atomic.Int32

			teststress.StressN(t, n, func(ready chan<- struct{}, start <-chan struct{}) {
				collectionName := fmt.Sprintf("collection_%03d", i.Add(1))

				ready <- struct{}{}
				<-start

				testCollection(t, ctx, r, db, dbName, collectionName)
			})

			require.Equal(t, int32(n), i.Load())
		})
	}
}

func TestCreateSameStress(t *testing.T) {
	// Otherwise, the test might fail with "database schema has changed".
	// That error code is SQLITE_SCHEMA (17).
	// See https://www.sqlite.org/rescode.html#schema and https://www.sqlite.org/compile.html#max_schema_retry
	const n = 50

	ctx := testutil.Ctx(t)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	for testName, params := range map[string]string{
		"dir":              "",
		"dir-immediate":    "?_txlock=immediate",
		"memory":           "?mode=memory",
		"memory-immediate": "?mode=memory&_txlock=immediate",
	} {
		t.Run(testName, func(t *testing.T) {
			uri := testutil.TestSQLiteURI(t, "") + params

			var r *Registry
			r, err = NewRegistry(uri, 100, testutil.Logger(t), sp)
			require.NoError(t, err)
			t.Cleanup(r.Close)

			dbName := "db"

			db, err := r.DatabaseGetOrCreate(ctx, dbName)
			require.NoError(t, err)
			require.NotNil(t, db)

			collectionName := "collection"

			var i, createdTotal atomic.Int32

			teststress.StressN(t, n, func(ready chan<- struct{}, start <-chan struct{}) {
				id := i.Add(1)

				ready <- struct{}{}
				<-start

				created, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
				require.NoError(t, err)
				if created {
					createdTotal.Add(1)
				}

				created, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
				require.NoError(t, err)
				require.False(t, created)

				c := mustCollectionGet(t, ctx, r, dbName, collectionName)
				require.NotNil(t, c)
				require.Equal(t, collectionName, c.Name)

				list, err := r.CollectionList(ctx, dbName)
				require.NoError(t, err)
				require.Contains(t, list, c)

				q := fmt.Sprintf("INSERT INTO %q (%s) VALUES(jsonb(?))", c.TableName, DefaultColumn) // collections are JSONB (storage.go)
				doc := fmt.Sprintf(`{"$s": {"p": {"_id": {"t": "int"}}, "$k": ["_id"]}, "_id": %d}`, id)
				_, err = db.ExecContext(ctx, q, doc)
				require.NoError(t, err)
			})

			require.Equal(t, int32(n), i.Load())
			require.Equal(t, int32(1), createdTotal.Load())
		})
	}
}

func TestDropSameStress(t *testing.T) {
	// Otherwise, the test might fail with "database schema has changed".
	// That error code is SQLITE_SCHEMA (17).
	// See https://www.sqlite.org/rescode.html#schema and https://www.sqlite.org/compile.html#max_schema_retry
	const n = 50

	ctx := testutil.Ctx(t)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	for testName, params := range map[string]string{
		"dir":              "",
		"dir-immediate":    "?_txlock=immediate",
		"memory":           "?mode=memory",
		"memory-immediate": "?mode=memory&_txlock=immediate",
	} {
		t.Run(testName, func(t *testing.T) {
			uri := testutil.TestSQLiteURI(t, "") + params

			var r *Registry
			r, err = NewRegistry(uri, 100, testutil.Logger(t), sp)
			require.NoError(t, err)
			t.Cleanup(r.Close)

			dbName := "db"

			db, err := r.DatabaseGetOrCreate(ctx, dbName)
			require.NoError(t, err)
			require.NotNil(t, db)

			collectionName := "collection"

			created, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
			require.NoError(t, err)
			require.True(t, created)

			var droppedTotal atomic.Int32

			teststress.StressN(t, n, func(ready chan<- struct{}, start <-chan struct{}) {
				ready <- struct{}{}
				<-start

				dropped, err := r.CollectionDrop(ctx, dbName, collectionName)
				require.NoError(t, err)
				if dropped {
					droppedTotal.Add(1)
				}
			})

			require.Equal(t, int32(1), droppedTotal.Load())
		})
	}
}

func TestCreateDropSameStress(t *testing.T) {
	// Otherwise, the test might fail with "database schema has changed".
	// That error code is SQLITE_SCHEMA (17).
	// See https://www.sqlite.org/rescode.html#schema and https://www.sqlite.org/compile.html#max_schema_retry
	const n = 50

	ctx := testutil.Ctx(t)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	for testName, params := range map[string]string{
		"dir":              "",
		"dir-immediate":    "?_txlock=immediate",
		"memory":           "?mode=memory",
		"memory-immediate": "?mode=memory&_txlock=immediate",
	} {
		t.Run(testName, func(t *testing.T) {
			uri := testutil.TestSQLiteURI(t, "") + params

			var r *Registry
			r, err = NewRegistry(uri, 100, testutil.Logger(t), sp)
			require.NoError(t, err)
			t.Cleanup(r.Close)

			dbName := "db"

			db, err := r.DatabaseGetOrCreate(ctx, dbName)
			require.NoError(t, err)
			require.NotNil(t, db)

			collectionName := "collection"

			var i, createdTotal, droppedTotal atomic.Int32

			teststress.StressN(t, n, func(ready chan<- struct{}, start <-chan struct{}) {
				id := i.Add(1)

				ready <- struct{}{}
				<-start

				if id%2 == 0 {
					created, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: collectionName})
					require.NoError(t, err)
					if created {
						createdTotal.Add(1)
					}
				} else {
					dropped, err := r.CollectionDrop(ctx, dbName, collectionName)
					require.NoError(t, err)
					if dropped {
						droppedTotal.Add(1)
					}
				}
			})

			require.Equal(t, int32(n), i.Load())
			require.Less(t, int32(1), createdTotal.Load())
			require.Less(t, int32(1), droppedTotal.Load())
		})
	}
}

func TestIndexesCreateDrop(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	dbName := testutil.DatabaseName(t)

	db, err := r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	require.NotNil(t, db)

	collectionName := testutil.CollectionName(t)

	toCreate := []IndexInfo{{
		Name: "index_non_unique",
		Key: []IndexKeyPair{{
			Field:      "f1",
			Descending: false,
		}, {
			Field:      "f2",
			Descending: true,
		}},
	}, {
		Name: "covering_index",
		Key: []IndexKeyPair{{
			Field: "listId",
		}},
	}, {
		Name: "index_unique",
		Key: []IndexKeyPair{{
			Field:      "foo",
			Descending: false,
		}},
		Unique: true,
	}, {
		Name: "nested_index",
		Key: []IndexKeyPair{{
			Field:      "foo.bar.baz",
			Descending: false,
		}},
	}}

	err = r.IndexesCreate(ctx, dbName, collectionName, toCreate)
	require.NoError(t, err)

	collection := mustCollectionGet(t, ctx, r, dbName, collectionName)

	t.Run("CoveringDistinctIndex", func(t *testing.T) {
		indexName := collection.TableName + "_covering_index"
		row := db.QueryRowContext(ctx, "SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?", indexName)

		var sql string
		require.NoError(t, row.Scan(&sql))
		expected := fmt.Sprintf(
			`CREATE INDEX "%s" ON "%s" (_ferretdb_sjson->"listId", %s)`,
			indexName, collection.TableName, SchemaPathExpr("listId"),
		)
		require.Equal(t, expected, sql)

		planQ := fmt.Sprintf(
			`EXPLAIN QUERY PLAN SELECT %s, %s->"listId" FROM %q INDEXED BY %q`,
			SchemaPathExpr("listId"), DefaultColumn, collection.TableName, indexName,
		)
		planRows, err := db.QueryContext(ctx, planQ)
		require.NoError(t, err)
		defer planRows.Close()
		var detail string
		for planRows.Next() {
			var id, parent, unused int
			require.NoError(t, planRows.Scan(&id, &parent, &unused, &detail))
		}
		require.NoError(t, planRows.Err())
		require.Contains(t, detail, "USING COVERING INDEX "+indexName)

		_, err = db.ExecContext(ctx, fmt.Sprintf(`DROP INDEX %q`, indexName))
		require.NoError(t, err)
		legacy := fmt.Sprintf(
			`CREATE INDEX %q ON %q (%s->"listId")`, indexName, collection.TableName, DefaultColumn,
		)
		_, err = db.ExecContext(ctx, legacy)
		require.NoError(t, err)
		collection.Settings.IndexFormat = 0
		progress := &indexUpgradeProgress{Total: 2}
		require.NoError(t, r.upgradeIndexFormat(ctx, dbName, db, collection, progress))
		require.Equal(t, 2, progress.Step)

		row = db.QueryRowContext(ctx, "SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?", indexName)
		require.NoError(t, row.Scan(&sql))
		require.Equal(t, expected, sql, "legacy index must be rebuilt in the covering format")
		require.Equal(t, CurrentIndexFormat, collection.Settings.IndexFormat)
	})

	t.Run("NonUniqueIndex", func(t *testing.T) {
		indexName := collection.TableName + "_index_non_unique"
		q := fmt.Sprintf("SELECT sql FROM sqlite_master WHERE type = 'index' AND name = '%s'", indexName)
		row := db.QueryRowContext(ctx, q)

		var sql string
		require.NoError(t, row.Scan(&sql))

		expected := fmt.Sprintf(
			`CREATE INDEX "%s" ON "%s" (_ferretdb_sjson->"f1", _ferretdb_sjson->"f2" DESC, %s, %s)`,
			indexName, collection.TableName, SchemaPathExpr("f1"), SchemaPathExpr("f2"),
		)
		require.Equal(t, expected, sql)
	})

	t.Run("UniqueIndex", func(t *testing.T) {
		indexName := collection.TableName + "_index_unique"
		q := fmt.Sprintf("SELECT sql FROM sqlite_master WHERE type = 'index' AND name = '%s'", indexName)
		row := db.QueryRowContext(ctx, q)

		var sql string
		require.NoError(t, row.Scan(&sql))

		expected := fmt.Sprintf(
			`CREATE INDEX "%s" ON "%s" (_ferretdb_sjson->"foo")`,
			indexName, collection.TableName,
		)
		require.Equal(t, expected, sql)
	})

	t.Run("DefaultIndex", func(t *testing.T) {
		indexName := collection.TableName + "__id_"
		q := "SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?"
		row := db.QueryRowContext(ctx, q, indexName)

		var sql string
		require.NoError(t, row.Scan(&sql))

		expected := fmt.Sprintf(
			`CREATE UNIQUE INDEX "%s" ON "%s" (_ferretdb_sjson->"_id")`,
			indexName, collection.TableName,
		)
		require.Equal(t, expected, sql)
	})

	t.Run("NestedIndex", func(t *testing.T) {
		indexName := collection.TableName + "_nested_index"
		q := "SELECT sql FROM sqlite_master WHERE type = 'index' AND name = ?"
		row := db.QueryRowContext(ctx, q, indexName)

		var sql string
		require.NoError(t, row.Scan(&sql))

		expected := fmt.Sprintf(
			`CREATE INDEX "%s" ON "%s" (_ferretdb_sjson->"foo"->"bar"->"baz")`,
			indexName, collection.TableName,
		)
		require.Equal(t, expected, sql)
	})

	t.Run("CheckSettingsAfterCreation", func(t *testing.T) {
		err = r.initCollections(ctx, dbName, db)
		require.NoError(t, err)

		collection = mustCollectionGet(t, ctx, r, dbName, collectionName)
		require.Equal(t, 5, len(collection.Settings.Indexes))
	})

	t.Run("DropIndexes", func(t *testing.T) {
		toDrop := []string{"covering_index", "index_non_unique", "index_unique", "nested_index"}
		err = r.IndexesDrop(ctx, dbName, collectionName, toDrop)
		require.NoError(t, err)

		q := "SELECT count(*) FROM sqlite_master WHERE type = 'index' AND tbl_name = ?"
		row := db.QueryRowContext(ctx, q, collection.TableName)

		var count int
		require.NoError(t, row.Scan(&count))
		require.Equal(t, 1, count) // only default index
	})

	t.Run("CheckSettingsAfterDrop", func(t *testing.T) {
		err = r.initCollections(ctx, dbName, db)
		require.NoError(t, err)

		collection = mustCollectionGet(t, ctx, r, dbName, collectionName)
		require.Equal(t, 1, len(collection.Settings.Indexes))
	})
}

// CollectionList and DatabaseDrop racing, as integration's
// TestCommandsAdministrationServerStatusStress does through serverStatus: a
// list must never query a connection the drop has closed.
func TestCollectionListDropStress(t *testing.T) {
	ctx := testutil.Ctx(t)

	sp, err := state.NewProvider("")
	require.NoError(t, err)

	r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	var i atomic.Int32

	teststress.StressN(t, 40, func(ready chan<- struct{}, start <-chan struct{}) {
		n := i.Add(1)
		dbName := fmt.Sprintf("db_%03d", n)

		ready <- struct{}{}
		<-start

		for round := 0; round < 20; round++ {
			_, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: "c"})
			require.NoError(t, err)

			for _, name := range r.DatabaseList(ctx) {
				_, err = r.CollectionList(ctx, name)
				require.NoError(t, err, "CollectionList(%s)", name)

				_, err = r.CollectionRename(ctx, name, &backends.RenameCollectionParams{OldName: "absent", NewName: "renamed"})
				require.NoError(t, err, "CollectionRename(%s)", name)
			}

			r.DatabaseDrop(ctx, dbName)
		}
	})
}

// Negative, by the shape: no Registry method that takes the lock may fetch the
// database connection before it, where a concurrent DatabaseDrop can close it.
func TestRegistryTakesConnectionUnderLock(t *testing.T) {
	t.Parallel()

	src, err := os.ReadFile("registry.go")
	require.NoError(t, err)

	funcs := strings.Split(string(src), "\nfunc ")
	for _, f := range funcs[1:] {
		name := f[:strings.Index(f, "(ctx")+1]
		if end := strings.Index(f, "\n}\n"); end > 0 {
			f = f[:end]
		}

		lock := strings.Index(f, "r.rw.Lock()")
		get := strings.Index(f, "r.DatabaseGetExisting(")
		if lock < 0 || get < 0 {
			continue
		}

		require.Less(t, lock, get, "%s fetches the connection before taking the lock", name)
	}
}

func TestChangeJournalImageDefaultUpgrade(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	uri := testutil.TestSQLiteURI(t, "")
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	const dbName, name = "image_default", "items"
	var table string

	func() {
		r, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
		require.NoError(t, err)
		defer r.Close()
		_, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: name})
		require.NoError(t, err)
		table = mustCollectionGet(t, ctx, r, dbName, name).TableName
		_, err = r.OpenChangeJournal(ctx, dbName, name)
		require.NoError(t, err)
		_, err = r.OpenDatabaseJournal(ctx, dbName)
		require.NoError(t, err)
		db := r.DatabaseGetExisting(ctx, dbName)
		rows, err := db.QueryContext(ctx, "SELECT name, sql FROM sqlite_schema WHERE type = 'trigger' AND tbl_name = ? AND instr(sql, 'IS NOT 1 THEN') > 0", table)
		require.NoError(t, err)
		triggers := map[string]string{}
		for rows.Next() {
			var trigger, definition string
			require.NoError(t, rows.Scan(&trigger, &definition))
			legacy := strings.ReplaceAll(definition, "IS NOT 1 THEN", "= 0 THEN")
			triggers[trigger] = strings.ReplaceAll(legacy, "settings->>'uuid'", "settings->>'unusedUUID'")
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())
		require.Len(t, triggers, 6)
		require.NoError(t, db.InTransaction(ctx, func(tx *fsql.Tx) error {
			for trigger, definition := range triggers {
				if _, err := tx.ExecContext(ctx, "DROP TRIGGER "+journalIdentifier(trigger)); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, definition); err != nil {
					return err
				}
			}
			return nil
		}))
	}()
	r, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)
	db := r.DatabaseGetExisting(ctx, dbName)
	_, err = db.ExecContext(ctx, fmt.Sprintf("INSERT INTO %s (%s) VALUES (jsonb(?))", journalIdentifier(table), DefaultColumn), `{"_id":"after upgrade"}`)
	require.NoError(t, err)
	collection, err := r.OpenChangeJournal(ctx, dbName, name)
	require.NoError(t, err)
	database, err := r.OpenDatabaseJournal(ctx, dbName)
	require.NoError(t, err)
	for _, journal := range []*ChangeJournal{collection, database} {
		page, err := journal.Read(ctx, 0, 10)
		require.NoError(t, err)
		require.Len(t, page.Records, 1)
		var record backends.ChangeRecord
		require.NoError(t, record.DecodeJournalOperation(page.Records[0].Operation))
		require.Equal(t, "insert", record.Operation)
		require.True(t, record.ImagesDisabled)
		require.Len(t, record.CollectionUUID.B, 16)
	}
}

func TestUpgradeNumericIndexChecks(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	dbName, name := testutil.DatabaseName(t), testutil.CollectionName(t)
	db, err := r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	index := IndexInfo{Name: "by_position", Key: []IndexKeyPair{{Field: "items.0"}}}
	compound := IndexInfo{Name: "by_position_and_other", Key: []IndexKeyPair{{Field: "items.0"}, {Field: "other"}}}
	require.NoError(t, r.IndexesCreate(ctx, dbName, name, []IndexInfo{index, compound}))
	c := mustCollectionGet(t, ctx, r, dbName, name)
	insertTrigger, updateTrigger := numericIndexTriggerNames(c.TableName, index.Name)
	for _, trigger := range []string{insertTrigger, updateTrigger} {
		_, err = db.ExecContext(ctx, "DROP TRIGGER "+trigger)
		require.NoError(t, err)
	}

	// Simulate the old numeric-only trigger on the compound index.
	oldInsert, _ := numericIndexTriggerNames(c.TableName, compound.Name)
	_, err = db.ExecContext(ctx, "DROP TRIGGER "+oldInsert)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, fmt.Sprintf("CREATE TRIGGER %s BEFORE INSERT ON %s BEGIN SELECT 1; END", oldInsert, journalIdentifier(c.TableName)))
	require.NoError(t, err)

	c.Settings.IndexFormat = 4
	require.NoError(t, r.upgradeIndexFormat(ctx, dbName, db, c, new(indexUpgradeProgress)))
	q := "SELECT count(*) FROM sqlite_master WHERE type = 'trigger' AND name IN (?, ?)"
	var n int
	require.NoError(t, db.QueryRowContext(ctx, q, c.TableName+"_"+index.Name+"__numeric_path_insert", c.TableName+"_"+index.Name+"__numeric_path_update").Scan(&n))
	require.Equal(t, 2, n)
	require.Equal(t, CurrentIndexFormat, c.Settings.IndexFormat)
	var triggerSQL string
	nameOfOldInsert := c.TableName + "_" + compound.Name + "__numeric_path_insert"
	require.NoError(t, db.QueryRowContext(ctx, "SELECT sql FROM sqlite_master WHERE type = 'trigger' AND name = ?", nameOfOldInsert).Scan(&triggerSQL))
	require.Contains(t, triggerSQL, "ferret_validate_compound_index_paths")
}

func TestWildcardTextIndexUpgrade(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	dbName, name := testutil.DatabaseName(t), testutil.CollectionName(t)
	db, err := r.DatabaseGetOrCreate(ctx, dbName)
	require.NoError(t, err)
	index := IndexInfo{Name: "wildcard_text", Key: []IndexKeyPair{{Field: "$**", Text: true}}}
	require.NoError(t, r.IndexesCreate(ctx, dbName, name, []IndexInfo{index}))
	c := mustCollectionGet(t, ctx, r, dbName, name)
	sqlName := journalIdentifier(c.TableName + "_" + index.Name)
	table := journalIdentifier(c.TableName)
	_, err = db.ExecContext(ctx, "DROP INDEX "+sqlName)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, fmt.Sprintf("CREATE INDEX %s ON %s (%s->'$**')", sqlName, table, DefaultColumn))
	require.NoError(t, err)

	c.Settings.IndexFormat = wildcardTextIndexFormat - 1
	require.NoError(t, r.upgradeIndexFormat(ctx, dbName, db, c, new(indexUpgradeProgress)))
	require.Equal(t, CurrentIndexFormat, c.Settings.IndexFormat)
	var ddl string
	require.NoError(t, db.QueryRowContext(ctx, "SELECT sql FROM sqlite_schema WHERE name = ?", c.TableName+"_"+index.Name).Scan(&ddl))
	require.NotContains(t, ddl, "$**")
	require.Contains(t, ddl, "(NULL)")
}

func TestCollectionRenameRejectsChangedTargetIndexes(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	const db, source, target = "db", "source", "target"
	for _, name := range []string{source, target} {
		_, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: db, Name: name})
		require.NoError(t, err)
	}
	before := mustCollectionGet(t, ctx, r, db, target)
	indexes, err := before.Settings.BackendIndexes()
	require.NoError(t, err)
	expected := &backends.RenameTargetSnapshot{
		Collection: backends.CollectionInfo{UUID: before.Settings.UUID},
		Indexes:    indexes,
	}
	require.NoError(t, r.IndexesCreate(ctx, db, target, []IndexInfo{{
		Name: "value_1", Key: []IndexKeyPair{{Field: "value"}},
	}}))

	renamed, err := r.CollectionRename(ctx, db, &backends.RenameCollectionParams{
		OldName: source, NewName: target, DropTarget: true, ExpectedTarget: expected,
	})
	require.ErrorIs(t, err, backends.ErrRenameTargetChanged)
	require.False(t, renamed)
	require.NotNil(t, mustCollectionGet(t, ctx, r, db, source))
	current := mustCollectionGet(t, ctx, r, db, target)
	require.Equal(t, expected.Collection.UUID, current.Settings.UUID)
	require.Len(t, current.Settings.Indexes, len(indexes)+1)
}

func TestPublishTimeSeriesRejectsOccupiedBucketNamespace(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	const db, staged, target = "db", "staged", "target"
	_, err = r.CollectionCreate(ctx, &CollectionCreateParams{
		DBName:     db,
		Name:       staged,
		TimeSeries: backends.TimeSeriesOptions{TimeField: "time", Granularity: "seconds", BucketMaxSpanSeconds: 3600, ExpireAfterSeconds: -1},
	})
	require.NoError(t, err)
	_, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: db, Name: "system.buckets." + target})
	require.NoError(t, err)

	published, err := r.CollectionRename(ctx, db, &backends.RenameCollectionParams{
		OldName: staged, NewName: target, PublishTimeSeries: true,
	})
	var commandErr *handlererrors.CommandError
	require.ErrorAs(t, err, &commandErr)
	require.Equal(t, handlererrors.ErrNamespaceExists, commandErr.Code())
	require.False(t, published)
	require.Nil(t, mustCollectionGet(t, ctx, r, db, target))
	require.NotNil(t, mustCollectionGet(t, ctx, r, db, "system.buckets."+target))
	require.True(t, mustCollectionGet(t, ctx, r, db, staged).TimeSeries())
}

func TestPublishTimeSeriesRejectsChangedRetention(t *testing.T) {
	t.Parallel()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)

	const db, staged, target = "db", "staged", "target"
	options := backends.TimeSeriesOptions{TimeField: "time", Granularity: "seconds", BucketMaxSpanSeconds: 3600, ExpireAfterSeconds: -1}
	for _, name := range []string{staged, target} {
		_, err := r.CollectionCreate(ctx, &CollectionCreateParams{DBName: db, Name: name, TimeSeries: options})
		require.NoError(t, err)
	}
	before := mustCollectionGet(t, ctx, r, db, target)
	indexes, err := before.Settings.BackendIndexes()
	require.NoError(t, err)
	expected := &backends.RenameTargetSnapshot{
		Collection: backends.CollectionInfo{UUID: before.Settings.UUID, TimeSeries: &options}, Indexes: indexes,
	}
	require.NoError(t, r.SetTimeSeriesRetention(ctx, db, target, 86400))
	published, err := r.CollectionRename(ctx, db, &backends.RenameCollectionParams{
		OldName: staged, NewName: target, PublishTimeSeries: true, DropTarget: true, ExpectedTarget: expected,
	})
	require.ErrorIs(t, err, backends.ErrRenameTargetChanged)
	require.False(t, published)
	current := mustCollectionGet(t, ctx, r, db, target)
	require.Equal(t, expected.Collection.UUID, current.Settings.UUID)
	require.EqualValues(t, 86400, current.Settings.TimeSeries.ExpireAfterSeconds)
	require.NotNil(t, mustCollectionGet(t, ctx, r, db, staged))
}

func TestGeoHistoryUpgrade(t *testing.T) {
	t.Parallel()
	t.Run("ordinary", func(t *testing.T) { testGeoHistoryUpgrade(t, geoHistoryFormat-1) })
	t.Run("partial", func(t *testing.T) { testGeoHistoryUpgrade(t, partialGeoHistoryFormat-1) })
}

func testGeoHistoryUpgrade(t *testing.T, format int) {
	ctx := testutil.Ctx(t)
	uri := testutil.TestSQLiteURI(t, "")
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	const dbName, name = "geo", "items"
	index := IndexInfo{Name: "geo_tag", Key: []IndexKeyPair{{Field: "tag.child"}, {Field: "point", Sphere2D: true}}}
	indexesToCreate := []IndexInfo{index}
	if format == geoHistoryFormat {
		filter, err := types.NewDocument("active", true)
		require.NoError(t, err)
		index.PartialFilterExpression, err = sjson.Marshal(filter)
		require.NoError(t, err)
		// Format 7 already has a history table for the ordinary index.
		indexesToCreate[0].Name = "ordinary"
		indexesToCreate = append(indexesToCreate, index)
	}
	open := func() *Registry {
		r, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
		require.NoError(t, err)
		return r
	}
	func() {
		r := open()
		defer r.Close()
		require.NoError(t, r.IndexesCreate(ctx, dbName, name, indexesToCreate))
		c := mustCollectionGet(t, ctx, r, dbName, name)
		db := r.DatabaseGetExisting(ctx, dbName)
		c.Settings.IndexFormat = format
		require.NoError(t, db.InTransaction(ctx, func(tx *fsql.Tx) error {
			if err := dropGeoHistory(ctx, tx, c.TableName, index); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "UPDATE "+journalIdentifier(metadataTableName)+" SET settings=? WHERE name=?", c.Settings, name)
			return err
		}))
		tag, err := types.NewArray("x")
		require.NoError(t, err)
		point, err := types.NewArray(int32(1), int32(2))
		require.NoError(t, err)
		doc, err := types.NewDocument("_id", "a", "tag", tag, "point", point, "active", true)
		require.NoError(t, err)
		data, err := sjson.Marshal(doc)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, fmt.Sprintf("INSERT INTO %s (%s) VALUES (jsonb(?))", journalIdentifier(c.TableName), DefaultColumn), string(data))
		require.NoError(t, err)
	}()
	func() {
		r := open()
		defer r.Close()
		c := mustCollectionGet(t, ctx, r, dbName, name)
		require.Equal(t, CurrentIndexFormat, c.Settings.IndexFormat)
		_, err := r.DatabaseGetExisting(ctx, dbName).ExecContext(ctx, "DELETE FROM "+journalIdentifier(c.TableName))
		require.NoError(t, err)
	}()
	r := open()
	defer r.Close()
	c := mustCollectionGet(t, ctx, r, dbName, name)
	indexes := make([]backends.IndexInfo, len(indexesToCreate))
	for i, created := range indexesToCreate {
		indexes[i].Name = created.Name
	}
	require.NoError(t, c.LoadGeoHistory(ctx, r.DatabaseGetExisting(ctx, dbName), indexes))
	for _, loaded := range indexes {
		require.True(t, loaded.GeoPrefixMultikey, loaded.Name)
	}
}

func TestCollationKeyUpgrade(t *testing.T) {
	for _, mode := range []string{"unique", "prepared", "partial", "sparse"} {
		t.Run(mode, func(t *testing.T) {
			ctx := testutil.Ctx(t)
			uri := testutil.TestSQLiteURI(t, "")
			sp, err := state.NewProvider("")
			require.NoError(t, err)
			const dbName, name = "locale", "items"
			open := func() *Registry {
				r, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
				require.NoError(t, err)
				return r
			}
			encode := func(fields ...any) []byte {
				doc, err := types.NewDocument(fields...)
				require.NoError(t, err)
				raw, err := sjson.Marshal(doc)
				require.NoError(t, err)
				return raw
			}
			r := open()
			defer func() { r.Close() }()
			index := IndexInfo{Name: "candidate", Key: []IndexKeyPair{{Field: "key"}}, Sparse: mode == "sparse", Unique: mode != "prepared", Collation: encode("locale", "en", "strength", int32(3))}
			if mode == "partial" {
				index.PartialFilterExpression = encode("state", "active")
			}
			require.NoError(t, r.IndexesCreate(ctx, dbName, name, []IndexInfo{index}))
			target := backends.IndexExpiration{Name: index.Name}
			if mode == "prepared" {
				enabled := true
				_, err = r.ModifyIndex(ctx, dbName, name, backends.IndexModification{IndexExpiration: target, PrepareUnique: &enabled})
				require.NoError(t, err)
			}
			c := mustCollectionGet(t, ctx, r, dbName, name)
			insert := func(id, key, state string) error {
				raw := encode("_id", id, "key", key, "state", state)
				_, err := r.DatabaseGetExisting(ctx, dbName).ExecContext(ctx, "INSERT INTO "+journalIdentifier(c.TableName)+" ("+DefaultColumn+") VALUES(jsonb(?))", string(raw))
				return err
			}
			require.NoError(t, insert("1", "Alice", "active"))
			require.NoError(t, insert("2", "ALICE", "ACTIVE"))
			// Simulate a change in comparison tables by requesting a weaker strength
			// in the catalog while leaving the old triggers and stored keys intact.
			idx := &c.Settings.Indexes[len(c.Settings.Indexes)-1]
			require.Equal(t, index.Name, idx.Name)
			require.NotEmpty(t, idx.CollationKeyVersion)
			require.False(t, staleCollationKeys(*idx))
			idx.Collation = encode("locale", "en", "strength", int32(2))
			idx.CollationKeyVersion = "older-tables"
			if mode == "partial" {
				idx.CollationKeyVersion = ""
			}
			db := r.DatabaseGetExisting(ctx, dbName)
			_, err = db.ExecContext(ctx, "UPDATE "+journalIdentifier(metadataTableName)+" SET settings=? WHERE name=?", c.Settings, name)
			require.NoError(t, err)
			storedIndex := func() IndexInfo {
				var settings Settings
				require.NoError(t, r.DatabaseGetExisting(ctx, dbName).QueryRowContext(ctx, "SELECT settings FROM "+journalIdentifier(metadataTableName)+" WHERE name=?", name).Scan(&settings))
				return settings.Indexes[len(settings.Indexes)-1]
			}
			if mode != "prepared" {
				err = r.upgradeIndexFormat(ctx, dbName, db, c, new(indexUpgradeProgress))
				require.ErrorContains(t, err, "candidate")
				require.ErrorContains(t, err, "E11000")
				require.Equal(t, idx.CollationKeyVersion, storedIndex().CollationKeyVersion)
				require.True(t, staleCollationKeys(c.Settings.Indexes[len(c.Settings.Indexes)-1]))
				// The old constraints must survive rollback. Remove the conflicting row
				// with the original writer, then retry by reopening the database.
				require.ErrorContains(t, insert("3", "Alice", "active"), "UNIQUE")
				_, err = db.ExecContext(ctx, "DELETE FROM "+journalIdentifier(c.TableName)+" WHERE "+DefaultColumn+"->>'_id'='2'")
				require.NoError(t, err)
			}
			r.Close()
			r = open()
			c = mustCollectionGet(t, ctx, r, dbName, name)
			idx = &c.Settings.Indexes[len(c.Settings.Indexes)-1]
			require.False(t, staleCollationKeys(*idx))
			require.Equal(t, idx.CollationKeyVersion, storedIndex().CollationKeyVersion)
			require.Equal(t, mode == "prepared", idx.PrepareUnique)
			require.ErrorContains(t, insert("4", "aLiCe", "ACTIVE"), "UNIQUE")
			if mode == "prepared" {
				old, err := r.ModifyIndex(ctx, dbName, name, backends.IndexModification{IndexExpiration: target, Unique: true, DryRun: true})
				require.NoError(t, err)
				require.Equal(t, 1, old.Violations.Len())
			}
			if mode == "partial" {
				require.NoError(t, insert("5", "alice", "inactive"))
			}
			progress := new(indexUpgradeProgress)
			require.NoError(t, r.upgradeIndexFormat(ctx, dbName, r.DatabaseGetExisting(ctx, dbName), c, progress))
			require.Zero(t, progress.Step)
		})
	}
}

// These canonical equivalents were added after Unicode 15. The writer
// and reader run in different Go test processes via build.sh.
const (
	unicodeSingle = "\U000105C9"
	unicodePair   = "\U000105D2\u0307"
)

func unicodeUpgradeURI(t *testing.T, name string) string {
	t.Helper()
	dir := os.Getenv("FERRETDB_UNICODE_TEST_DIR")
	if dir == "" {
		t.Skip("requires build.sh test cross-release fixture")
	}
	return "file:" + filepath.ToSlash(filepath.Join(dir, name)) + "/"
}

func insertUnicodeKey(t *testing.T, r *Registry, id, key string) error {
	t.Helper()
	ctx := testutil.Ctx(t)
	c := mustCollectionGet(t, ctx, r, "locale", "items")
	doc, err := types.NewDocument("_id", id, "key", key)
	require.NoError(t, err)
	raw, err := sjson.Marshal(doc)
	require.NoError(t, err)
	_, err = r.DatabaseGetExisting(ctx, "locale").ExecContext(ctx, "INSERT INTO "+journalIdentifier(c.TableName)+" ("+DefaultColumn+") VALUES(jsonb(?))", string(raw))
	return err
}

func TestUnicodeUpgradeWriter(t *testing.T) {
	for _, name := range []string{"single", "conflict", "prepared"} {
		uri := unicodeUpgradeURI(t, name)
		require.Equal(t, "15.0.0", norm.Version)
		require.NoError(t, os.Mkdir(filepath.Join(os.Getenv("FERRETDB_UNICODE_TEST_DIR"), name), 0o700))
		ctx := testutil.Ctx(t)
		sp, err := state.NewProvider("")
		require.NoError(t, err)
		r, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
		require.NoError(t, err)
		defer r.Close()
		spec, err := types.NewDocument("locale", "en", "strength", int32(5))
		require.NoError(t, err)
		raw, err := sjson.Marshal(spec)
		require.NoError(t, err)
		idx := IndexInfo{Name: "by_key", Key: []IndexKeyPair{{Field: "key"}}, Unique: name != "prepared", Collation: raw}
		require.NoError(t, r.IndexesCreate(ctx, "locale", "items", []IndexInfo{idx}))
		if !idx.Unique {
			enabled := true
			_, err = r.ModifyIndex(ctx, "locale", "items", backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: idx.Name}, PrepareUnique: &enabled})
			require.NoError(t, err)
		}
		require.NoError(t, insertUnicodeKey(t, r, "1", unicodeSingle))
		if name != "single" {
			require.NoError(t, insertUnicodeKey(t, r, "2", unicodePair))
		}
	}
}

func TestUnicodeUpgradeReader(t *testing.T) {
	for _, name := range []string{"single", "conflict", "prepared"} {
		uri := unicodeUpgradeURI(t, name)
		require.Equal(t, unicodePair, norm.NFD.String(unicodeSingle))
		sp, err := state.NewProvider("")
		require.NoError(t, err)
		r, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
		if name == "conflict" {
			require.ErrorContains(t, err, "E11000")
			require.ErrorContains(t, err, "by_key")
			continue
		}
		require.NoError(t, err)
		defer r.Close()
		require.ErrorContains(t, insertUnicodeKey(t, r, "3", unicodePair), "UNIQUE")
		if name == "prepared" {
			old, err := r.ModifyIndex(testutil.Ctx(t), "locale", "items", backends.IndexModification{IndexExpiration: backends.IndexExpiration{Name: "by_key"}, Unique: true, DryRun: true})
			require.NoError(t, err)
			require.Equal(t, 1, old.Violations.Len())
		}
	}
}

func TestLegacySecondaryUniqueUpgrade(t *testing.T) {
	ctx := testutil.Ctx(t)
	uri := testutil.TestSQLiteURI(t, "")
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	open := func() *Registry {
		r, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
		require.NoError(t, err)
		return r
	}
	const dbName, name = "legacy", "items"
	r := open()
	defer func() { r.Close() }()
	_, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: name})
	require.NoError(t, err)
	c := mustCollectionGet(t, ctx, r, dbName, name)
	index := IndexInfo{Name: "alias", Key: []IndexKeyPair{{Field: "alias"}}, Unique: true}
	db := r.DatabaseGetExisting(ctx, dbName)
	_, err = db.ExecContext(ctx, indexCreateSQL(c.TableName, index))
	require.NoError(t, err)
	c.Settings.Indexes = append(c.Settings.Indexes, index)
	_, err = db.ExecContext(ctx, "UPDATE "+journalIdentifier(metadataTableName)+" SET settings=? WHERE name=?", c.Settings, name)
	require.NoError(t, err)
	insert := func(id string, alias bool) error {
		doc, err := types.NewDocument("_id", id)
		require.NoError(t, err)
		if alias {
			doc.Set("alias", "same")
		}
		raw, err := sjson.Marshal(doc)
		require.NoError(t, err)
		_, err = r.DatabaseGetExisting(ctx, dbName).ExecContext(ctx, "INSERT INTO "+journalIdentifier(c.TableName)+" ("+DefaultColumn+") VALUES(jsonb(?))", string(raw))
		return err
	}
	require.NoError(t, insert("1", false))
	require.NoError(t, insert("2", false))
	require.NoError(t, insert("3", true))
	err = r.upgradeIndexFormat(ctx, dbName, db, c, new(indexUpgradeProgress))
	require.ErrorContains(t, err, "E11000")
	require.False(t, c.Settings.Indexes[len(c.Settings.Indexes)-1].ConvertedUnique)
	require.ErrorContains(t, insert("4", true), "UNIQUE")
	_, err = db.ExecContext(ctx, "DELETE FROM "+journalIdentifier(c.TableName)+" WHERE "+DefaultColumn+"->>'_id'='2'")
	require.NoError(t, err)
	for range 2 {
		r.Close()
		r = open()
		c = mustCollectionGet(t, ctx, r, dbName, name)
		require.True(t, c.Settings.Indexes[len(c.Settings.Indexes)-1].ConvertedUnique)
		require.ErrorContains(t, insert("4", false), "UNIQUE")
	}
}

func bucketPressureFixture(t *testing.T, cacheKiB *int) (func(string, int, bool) error, func() *backends.TimeSeriesBucketStats, func()) {
	t.Helper()
	ctx := testutil.Ctx(t)
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	r, err := NewRegistry(testutil.TestSQLiteURI(t, ""), 10, testutil.Logger(t), sp)
	require.NoError(t, err)
	t.Cleanup(r.Close)
	dbName := testutil.DatabaseName(t)
	const name = "samples"
	opts := backends.TimeSeriesOptions{TimeField: "t", MetaField: "sensor", HasMetaField: true, BucketMaxSpanSeconds: 60, BucketRoundingSeconds: 60}
	_, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: name, TimeSeries: opts})
	require.NoError(t, err)
	table := mustCollectionGet(t, ctx, r, dbName, name).TableName
	db := r.DatabaseGetExisting(ctx, dbName)
	insert := func(sensor string, n int, rollback bool) error {
		return db.InTransaction(ctx, func(tx *fsql.Tx) error {
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA cache_size=-%d", *cacheKiB)); err != nil {
				return err
			}
			mark, err := TimeSeriesInsertWatermark(ctx, tx, table)
			if err != nil {
				return err
			}
			q := fmt.Sprintf("INSERT INTO %s (%s) VALUES (jsonb(?))", journalIdentifier(table), DefaultColumn)
			for range n {
				doc, err := types.NewDocument("_id", types.NewObjectID(), "t", time.UnixMilli(1000).UTC(), "sensor", sensor, "payload", strings.Repeat("x", 1000))
				if err != nil {
					return err
				}
				raw, err := sjson.Marshal(doc)
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, q, string(raw)); err != nil {
					return err
				}
			}
			if err := RecordTimeSeriesInserts(ctx, tx, table, opts, mark); err != nil {
				return err
			}
			if rollback {
				return fmt.Errorf("rollback batch")
			}
			return nil
		})
	}

	stats := func() *backends.TimeSeriesBucketStats {
		t.Helper()
		result, err := r.TimeSeriesStats(ctx, dbName, name)
		require.NoError(t, err)
		return result
	}
	createIndex := func() {
		require.NoError(t, r.IndexesCreate(ctx, dbName, name, []IndexInfo{{Name: "sensor_time", Key: []IndexKeyPair{{Field: "sensor"}, {Field: "t"}}}}))
	}
	return insert, stats, createIndex
}

func TestTimeSeriesBucketMemoryThreshold(t *testing.T) {
	cache := 1
	insert, stats, createIndex := bucketPressureFixture(t, &cache)
	// A 128-byte budget holds four archived identities and no open schemas.
	for _, sensor := range []string{"a", "b", "c", "d"} {
		require.NoError(t, insert(sensor, 1, false))
	}
	require.ErrorContains(t, insert("e", 1, true), "rollback batch")
	before := stats()
	require.EqualValues(t, 4, before.ArchivedDueToMemoryThreshold)
	require.Zero(t, before.ClosedDueToMemoryThreshold)
	require.NoError(t, insert("e", 1, false))
	after := stats()
	require.EqualValues(t, 5, after.ArchivedDueToMemoryThreshold)
	require.EqualValues(t, 1, after.ClosedDueToMemoryThreshold)
	require.EqualValues(t, 4, after.Active)
	require.EqualValues(t, 5, after.Count)
	require.Zero(t, after.ClosedDueToTimeForward)
	require.Zero(t, after.ArchivedDueToTimeBackward)
	cache = 32
	require.NoError(t, insert("b", 1, false))
	require.EqualValues(t, 1, stats().Fetched)
	createIndex()
	require.NoError(t, insert("a", 1, false))
	reopened := stats()
	require.EqualValues(t, 5, reopened.Count)
	require.EqualValues(t, 5, reopened.Active)
	require.EqualValues(t, 2, reopened.Reopened)
	require.EqualValues(t, 1, reopened.Queried)
}

func TestTimeSeriesBucketCachePressure(t *testing.T) {
	cache := 32
	insert, readStats, _ := bucketPressureFixture(t, &cache)
	check := func(count, pressure int64) {
		stats := readStats()
		require.Equal(t, count, stats.Count)
		require.Equal(t, pressure, stats.ClosedDueToCachePressure)
		require.Zero(t, stats.ClosedDueToSize)
	}
	require.NoError(t, insert("a", 11, false))
	check(1, 0)
	require.NoError(t, insert("b", 1, false))
	check(2, 0)
	// Two active buckets halve the target to 8 KiB. Only a has ten samples.
	require.NoError(t, insert("b", 9, false))
	check(2, 0)
	require.ErrorContains(t, insert("a", 1, true), "rollback batch")
	check(2, 0)
	require.NoError(t, insert("a", 1, false))
	check(3, 1)
	require.NoError(t, insert("b", 1, false))
	check(4, 2)
}

func TestRestoreLegacySparseUnique(t *testing.T) {
	ctx := testutil.Ctx(t)
	uri := testutil.TestSQLiteURI(t, "")
	sp, err := state.NewProvider("")
	require.NoError(t, err)
	const dbName, name = "legacy", "items"
	const field = "entries.value"
	const option = "FERRETDB_SQLITE_LEGACY_SPARSE_UNIQUE"
	r, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
	require.NoError(t, err)
	defer func() { r.Close() }()
	_, err = r.CollectionCreate(ctx, &CollectionCreateParams{DBName: dbName, Name: name})
	require.NoError(t, err)
	c := mustCollectionGet(t, ctx, r, dbName, name)
	db := r.DatabaseGetExisting(ctx, dbName)
	index := IndexInfo{Name: field + "_1", Key: []IndexKeyPair{{Field: field}}, Unique: true}
	_, err = db.ExecContext(ctx, indexCreateSQL(c.TableName, index))
	require.NoError(t, err)
	c.Settings.Indexes = append(c.Settings.Indexes, index)
	_, err = db.ExecContext(ctx, "UPDATE "+journalIdentifier(metadataTableName)+" SET settings=? WHERE name=?", c.Settings, name)
	require.NoError(t, err)
	insert := func(id string, entries ...any) error {
		doc, err := types.NewDocument("_id", id)
		require.NoError(t, err)
		if entries != nil {
			arr, err := types.NewArray(entries...)
			require.NoError(t, err)
			doc.Set("entries", arr)
		}
		raw, err := sjson.Marshal(doc)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, "INSERT INTO "+journalIdentifier(c.TableName)+" ("+DefaultColumn+") VALUES(jsonb(?))", string(raw))
		return err
	}
	require.NoError(t, insert("1"))
	require.NoError(t, insert("2"))
	require.NoError(t, insert("3", []any{}...))
	require.NoError(t, insert("4", []any{}...))
	for _, config := range []string{"", `{"other.items":["entries.value"]}`, `{"legacy.items":["other"]}`} {
		t.Setenv(option, config)
		require.ErrorContains(t, r.upgradeIndexFormat(ctx, dbName, db, c, new(indexUpgradeProgress)), "E11000")
		require.False(t, c.Settings.Indexes[len(c.Settings.Indexes)-1].Sparse)
	}
	t.Setenv(option, `{"legacy.items":["entries.value"]}`)
	entry, err := types.NewDocument("value", "same")
	require.NoError(t, err)
	require.NoError(t, insert("5", entry))
	for range 2 {
		r.Close()
		reopened, err := NewRegistry(uri, 100, testutil.Logger(t), sp)
		require.NoError(t, err)
		r = reopened
		db = r.DatabaseGetExisting(ctx, dbName)
		c = mustCollectionGet(t, ctx, r, dbName, name)
		require.True(t, c.Settings.Indexes[len(c.Settings.Indexes)-1].Sparse)
		require.ErrorContains(t, insert("6", entry), "UNIQUE")
		t.Setenv(option, "")
	}
	require.NoError(t, insert("7"))
}
