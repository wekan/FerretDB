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
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// SetTimeSeriesRetention updates the collection's persisted retention interval.
func (r *Registry) SetTimeSeriesRetention(ctx context.Context, dbName, name string, seconds int64) error {
	return r.withTimeSeriesSettings(ctx, dbName, name, func(tx *fsql.Tx, c *Collection) error {
		c.Settings.TimeSeries.ExpireAfterSeconds = seconds
		q := fmt.Sprintf("UPDATE %q SET settings = ? WHERE name = ? AND table_name = ?", metadataTableName)
		_, err := tx.ExecContext(ctx, q, &c.Settings, c.Name, c.TableName)
		return err
	})
}

// SetTimeSeriesBucketing changes assignment rules without rebuilding existing
// buckets or their execution counters.
func (r *Registry) SetTimeSeriesBucketing(ctx context.Context, dbName, name string, opts backends.TimeSeriesOptions) error {
	return r.withTimeSeriesSettings(ctx, dbName, name, func(tx *fsql.Tx, c *Collection) error {
		current := c.Settings.TimeSeries
		if opts.BucketMaxSpanSeconds == 0 {
			return nil
		}
		if opts.BucketMaxSpanSeconds < current.BucketMaxSpanSeconds ||
			opts.EffectiveRoundingSeconds() < current.EffectiveRoundingSeconds() {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions, "Cannot decrease time-series bucket intervals")
		}
		if opts.Granularity == current.Granularity && opts.BucketMaxSpanSeconds == current.BucketMaxSpanSeconds &&
			opts.BucketRoundingSeconds == current.BucketRoundingSeconds {
			return nil
		}

		c.Settings.TimeSeries.Granularity = opts.Granularity
		c.Settings.TimeSeries.BucketMaxSpanSeconds = opts.BucketMaxSpanSeconds
		c.Settings.TimeSeries.BucketRoundingSeconds = opts.BucketRoundingSeconds
		next := c.Settings.TimeSeries
		if err := ensureTimeSeriesBucketAssignment(ctx, tx, c.TableName, next, true); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DROP INDEX IF EXISTS "+journalIdentifier(c.TableName+"__ferretdb_buckets")); err != nil {
			return err
		}
		if next.BucketRoundingSeconds == next.BucketMaxSpanSeconds {
			if err := createTimeSeriesBucketIndex(ctx, tx, c.TableName, newTimeSeriesBucketKeys(next)); err != nil {
				return err
			}
		}
		q := fmt.Sprintf("UPDATE %q SET settings = ? WHERE name = ? AND table_name = ?", metadataTableName)
		_, err := tx.ExecContext(ctx, q, &c.Settings, c.Name, c.TableName)
		return err
	})
}

// ExpireTimeSeries deletes expired measurements using the current committed
// retention settings. It shares a writer transaction with the settings check,
// so another server cannot change the interval between discovery and deletion.
func (r *Registry) ExpireTimeSeries(ctx context.Context, dbName, name string, now time.Time) (int32, error) {
	var deleted int32
	err := r.withTimeSeriesSettings(ctx, dbName, name, func(tx *fsql.Tx, c *Collection) error {
		if seconds := c.Settings.TimeSeries.ExpireAfterSeconds; seconds >= 0 {
			if err := expireTimeSeriesPolicy(ctx, tx, c, now, seconds, "", &deleted); err != nil {
				return err
			}
		}

		for _, index := range c.Settings.Indexes {
			if !index.TimeSeriesTTL || index.ExpireAfterSeconds == nil {
				continue
			}
			seconds := int64(*index.ExpireAfterSeconds)
			if all := c.Settings.TimeSeries.ExpireAfterSeconds; all >= 0 && seconds >= all {
				continue
			}
			filter := " AND " + timeSeriesTTLPredicate(index.PartialFilterExpression)
			if err := expireTimeSeriesPolicy(ctx, tx, c, now, seconds, filter, &deleted); err != nil {
				return err
			}
		}
		return nil
	})
	if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist) || errors.Is(err, backends.ErrTimeSeriesRequired) {
		return 0, nil
	}
	return deleted, err
}

// expireTimeSeriesPolicy applies one collection or metadata-specific interval.
func expireTimeSeriesPolicy(
	ctx context.Context, tx *fsql.Tx, c *Collection, now time.Time, seconds int64, filter string, deleted *int32,
) error {
	opts := c.Settings.TimeSeries
	keys := newTimeSeriesBucketKeys(opts)
	cutoff := time.Unix(now.Unix()-seconds, int64(now.Nanosecond()))
	table := journalIdentifier(c.TableName)
	remove := func(q string, args ...any) error {
		res, err := tx.ExecContext(ctx, q, args...)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		*deleted += int32(n)
		return err
	}
	fixed := opts.BucketRoundingSeconds > 0 && opts.BucketRoundingSeconds == opts.BucketMaxSpanSeconds
	assigned := fixed || opts.Granularity != ""
	if assigned {
		if err := EnsureTimeSeriesBucketAssignment(ctx, tx, c.TableName, opts); err != nil {
			return err
		}
		var q string
		if filter == "" {
			q = fmt.Sprintf("DELETE FROM %s WHERE %s IN (SELECT id FROM %s WHERE latest <= ?)",
				table, timeSeriesBucketID, timeSeriesBucketCatalog(c.TableName))
		} else {
			current := keys
			current.partition = timeSeriesBucketID + keys.metadata
			q = expireBucketsSQL(table, current, filter+" AND "+timeSeriesBucketID+" IS NOT NULL", "")
		}
		if err := remove(q, cutoff.UnixMilli()); err != nil {
			return err
		}
	}

	// Rows without a bucket ID retain their pre-rollover expiration rules.
	if fixed {
		if err := createTimeSeriesBucketIndex(ctx, tx, c.TableName, keys); err != nil {
			return err
		}
		q := expireBucketsSQL(table, keys, filter+" AND "+timeSeriesBucketID+" IS NULL", "")
		return remove(q, cutoff.UnixMilli())
	}

	legacyCutoff := time.Unix(cutoff.Unix()-opts.BucketMaxSpanSeconds, int64(cutoff.Nanosecond()))
	if assigned {
		keys.partition = timeSeriesBucketStart + keys.metadata
		q := expireBucketsSQL(table, keys,
			filter+" AND "+timeSeriesBucketID+" IS NULL AND "+timeSeriesBucketStart+" IS NOT NULL",
			" OR ("+timeSeriesBucketStart+" IS NULL AND typeof("+keys.timestamp+") = 'integer' AND "+keys.timestamp+" <= ?"+filter+")")
		return remove(q, cutoff.UnixMilli(), legacyCutoff.UnixMilli())
	}

	q := fmt.Sprintf("DELETE FROM %[1]s WHERE typeof(%[2]s) = 'integer' AND %[2]s <= ?", table, keys.timestamp)
	return remove(q+filter, legacyCutoff.UnixMilli())
}

// timeSeriesBucketKeys defines the partition and clock used by the private
// SQLite bucket index. An ordinal avoids overflowing at the BSON date limits.
type timeSeriesBucketKeys struct {
	partition    string
	timestamp    string
	metadata     string
	metadataPath string
}

func newTimeSeriesBucketKeys(opts backends.TimeSeriesOptions) timeSeriesBucketKeys {
	path := LabelLiteral("$." + string(must.NotFail(json.Marshal(opts.TimeField))))
	timestamp := DefaultColumn + "->>" + path
	millis := opts.BucketMaxSpanSeconds * 1000
	ordinal := fmt.Sprintf("((%[1]s) / %[2]d - ((%[1]s) %% %[2]d < 0))", timestamp, millis)
	var metadata, metadataPath string
	if opts.HasMetaField {
		value, schema := timeSeriesMetadataExpressions(opts.MetaField)
		metadata = ", " + value + ", " + schema
		metadataPath = string(must.NotFail(json.Marshal(opts.MetaField)))
	}

	return timeSeriesBucketKeys{partition: ordinal + metadata, timestamp: timestamp, metadata: metadata, metadataPath: metadataPath}
}

func timeSeriesMetadataExpressions(field string) (string, string) {
	path := LabelLiteral("$." + string(must.NotFail(json.Marshal(field))))
	// The SJSON property schema distinguishes BSON values that share
	// a JSON representation. Missing metadata stays separate from null.
	return DefaultColumn + "->" + path, DefaultColumn + `->'$."$s"'->'p'->` + path
}

func expireBucketsSQL(table string, keys timeSeriesBucketKeys, filter, legacy string) string {
	return fmt.Sprintf(`DELETE FROM %[1]s WHERE %[2]s IN (
		SELECT record_id FROM (
			SELECT %[2]s AS record_id, max(%[3]s) OVER (PARTITION BY %[4]s) AS newest
			FROM %[1]s WHERE typeof(%[3]s) = 'integer'%[5]s
		) WHERE newest <= ?
	)%[6]s`, table, RecordIDColumn, keys.timestamp, keys.partition, filter, legacy)
}

func createTimeSeriesBucketIndex(ctx context.Context, tx *fsql.Tx, table string, keys timeSeriesBucketKeys) error {
	q := fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s, %s)",
		journalIdentifier(table+"__ferretdb_buckets"), journalIdentifier(table), keys.partition, keys.timestamp)
	_, err := tx.ExecContext(ctx, q)
	return err
}

// withTimeSeriesSettings restricts collection metadata transactions to time-series collections.
func (r *Registry) withTimeSeriesSettings(
	ctx context.Context, dbName, name string, apply func(*fsql.Tx, *Collection) error,
) error {
	return r.withCollectionSettings(ctx, dbName, name, func(tx *fsql.Tx, c *Collection) error {
		if !c.TimeSeries() {
			return backends.ErrTimeSeriesRequired
		}
		return apply(tx, c)
	})
}
