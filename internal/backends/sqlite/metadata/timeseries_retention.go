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
	"errors"
	"fmt"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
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

// ExpireTimeSeries deletes expired measurements using the current committed
// retention settings. It shares a writer transaction with the settings check,
// so another server cannot change the interval between discovery and deletion.
func (r *Registry) ExpireTimeSeries(ctx context.Context, dbName, name string, now time.Time) (int32, error) {
	var deleted int32
	err := r.withTimeSeriesSettings(ctx, dbName, name, func(tx *fsql.Tx, c *Collection) error {
		opts := c.Settings.TimeSeries
		if opts.ExpireAfterSeconds < 0 {
			return nil
		}

		// In the absence of physical buckets, retain one full bucket span.
		cutoff := time.Unix(now.Unix()-opts.ExpireAfterSeconds-opts.BucketMaxSpanSeconds, int64(now.Nanosecond()))
		path := "$." + string(must.NotFail(json.Marshal(opts.TimeField)))
		field := DefaultColumn + "->>" + LabelLiteral(path)
		q := fmt.Sprintf("DELETE FROM %s WHERE typeof(%s) = 'integer' AND %s <= ?",
			journalIdentifier(c.TableName), field, field)
		res, err := tx.ExecContext(ctx, q, cutoff.UnixMilli())
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		deleted = int32(n)
		return err
	})
	if backends.ErrorCodeIs(err, backends.ErrorCodeCollectionDoesNotExist) || errors.Is(err, backends.ErrTimeSeriesRequired) {
		return 0, nil
	}
	return deleted, err
}

// withTimeSeriesSettings reloads the committed options and holds the SQLite
// writer lock while a retention operation acts on that collection.
func (r *Registry) withTimeSeriesSettings(
	ctx context.Context, dbName, name string, apply func(*fsql.Tx, *Collection) error,
) error {
	r.rw.Lock()
	defer r.rw.Unlock()

	db := r.DatabaseGetExisting(ctx, dbName)
	if db == nil {
		return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	c := &Collection{Name: name}
	err := db.InTransaction(ctx, func(tx *fsql.Tx) error {
		q := fmt.Sprintf("SELECT table_name, settings FROM %q WHERE name = ?", metadataTableName)
		if err := tx.QueryRowContext(ctx, q, name).Scan(&c.TableName, &c.Settings); err != nil {
			return err
		}
		if !c.TimeSeries() {
			return backends.ErrTimeSeriesRequired
		}
		return apply(tx, c)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return backends.NewError(backends.ErrorCodeCollectionDoesNotExist, nil)
	}
	if err != nil {
		return err
	}
	if r.colls[dbName] == nil {
		r.colls[dbName] = map[string]*Collection{}
	}
	r.colls[dbName][name] = c
	return nil
}
