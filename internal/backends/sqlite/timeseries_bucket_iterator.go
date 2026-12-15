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

package sqlite

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/fsql"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func (c *collection) queryTimeSeriesBuckets(ctx context.Context, source string) (*backends.QueryResult, error) {
	rows, meta, err := c.r.TimeSeriesBucketRows(ctx, c.dbName, source)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return &backends.QueryResult{Iter: newQueryIterator(ctx, nil, false)}, nil
	}

	iter := &timeSeriesBucketIterator{rows: rows, opts: meta.Settings.TimeSeries, collectionID: meta.Settings.UUID}
	return &backends.QueryResult{Iter: iterator.WithContext(ctx, iter)}, nil
}

func (c *collection) rejectTimeSeriesBucketWrite(ctx context.Context) error {
	source, ok := strings.CutPrefix(c.name, "system.buckets.")
	if !ok || source == "" {
		return nil
	}

	meta, err := c.r.CollectionGet(ctx, c.dbName, source)
	if err != nil {
		return err
	}
	if meta != nil && meta.TimeSeries() {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrIllegalOperation, "time-series bucket namespaces are read-only")
	}
	return nil
}

type timeSeriesBucketIterator struct {
	mu           sync.Mutex
	rows         *fsql.Rows
	opts         backends.TimeSeriesOptions
	collectionID string
	next         *timeSeriesBucketMeasurement
}

type timeSeriesBucketMeasurement struct {
	id, start int64
	doc       *types.Document
}

func (it *timeSeriesBucketIterator) read() (*timeSeriesBucketMeasurement, error) {
	if !it.rows.Next() {
		return nil, it.rows.Err()
	}
	var row timeSeriesBucketMeasurement
	var raw []byte
	if err := it.rows.Scan(&row.id, &row.start, &raw); err != nil {
		return nil, err
	}
	raw, err := storedJSON(raw)
	if err != nil {
		return nil, err
	}
	row.doc, err = sjson.Unmarshal(raw)
	return &row, err
}

func (it *timeSeriesBucketIterator) Next() (struct{}, *types.Document, error) {
	it.mu.Lock()
	defer it.mu.Unlock()

	var key struct{}
	if it.rows == nil {
		return key, nil, iterator.ErrIteratorDone
	}
	if it.next == nil {
		row, err := it.read()
		if err != nil {
			it.close()
			return key, nil, err
		}
		if row == nil {
			it.close()
			return key, nil, iterator.ErrIteratorDone
		}
		it.next = row
	}

	first := it.next
	measurements := []*types.Document{first.doc}
	for {
		row, err := it.read()
		if err != nil {
			it.close()
			return key, nil, err
		}
		it.next = row
		if row == nil {
			it.close()
			break
		}
		if row.id != first.id {
			break
		}
		measurements = append(measurements, row.doc)
	}

	return key, renderTimeSeriesBucket(it.opts, it.collectionID, first.id, first.start, measurements), nil
}

func (it *timeSeriesBucketIterator) close() {
	if it.rows != nil {
		_ = it.rows.Close()
		it.rows = nil
	}
}

func (it *timeSeriesBucketIterator) Close() {
	it.mu.Lock()
	defer it.mu.Unlock()
	it.close()
}

// renderTimeSeriesBucket emits a version 1 bucket with uncompressed columns.
func renderTimeSeriesBucket(
	opts backends.TimeSeriesOptions, collectionID string, id, start int64, measurements []*types.Document,
) *types.Document {
	startTime := time.UnixMilli(start).UTC()
	// Use a collection-scoped hash for the suffix so the public ID remains
	// stable across reads and distinct from a measurement's own identifier.
	digest := sha256.Sum256([]byte(collectionID + ":" + strconv.FormatInt(id, 10)))
	var objectID types.ObjectID
	binary.BigEndian.PutUint32(objectID[:4], uint32(startTime.Unix()))
	copy(objectID[4:], digest[:])
	bucket := must.NotFail(types.NewDocument("_id", objectID))
	data := must.NotFail(types.NewDocument())
	minimum := must.NotFail(types.NewDocument(opts.TimeField, startTime))
	maximum := must.NotFail(types.NewDocument())

	if opts.HasMetaField {
		value, _ := measurements[0].Get(opts.MetaField)
		if value != nil {
			bucket.Set("meta", value)
		}
	}
	for i, measurement := range measurements {
		position := strconv.Itoa(i)
		values := measurement.Values()
		for j, field := range measurement.Keys() {
			if opts.HasMetaField && field == opts.MetaField {
				continue
			}
			value := values[j]
			col, _ := data.Get(field)
			if col == nil {
				col = must.NotFail(types.NewDocument())
				data.Set(field, col)
			}
			col.(*types.Document).Set(position, value)

			if current, _ := minimum.Get(field); current == nil || types.CompareOrder(value, current, types.Ascending) == types.Less {
				minimum.Set(field, value)
			}
			if current, _ := maximum.Get(field); current == nil || types.CompareOrder(value, current, types.Ascending) == types.Greater {
				maximum.Set(field, value)
			}
		}
	}
	bucket.Set("control", must.NotFail(types.NewDocument(
		"version", int32(1), "min", minimum, "max", maximum, "count", int32(len(measurements)),
	)))
	bucket.Set("data", data)
	return bucket
}
