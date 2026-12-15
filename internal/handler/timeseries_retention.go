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

package handler

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// cleanupTimeSeriesCollection removes measurements by record ID. Until bucket
// membership is stored, retaining one maximum bucket span prevents expiring a
// measurement while another measurement in its possible bucket could be live.
func cleanupTimeSeriesCollection(
	ctx context.Context, coll backends.Collection, opts *backends.TimeSeriesOptions, now time.Time,
) (int32, error) {
	cutoff := time.Unix(now.Unix()-opts.ExpireAfterSeconds-opts.BucketMaxSpanSeconds, int64(now.Nanosecond())).UTC()
	filter := must.NotFail(types.NewDocument(opts.TimeField, must.NotFail(types.NewDocument("$lte", cutoff))))
	query, err := coll.Query(ctx, &backends.QueryParams{Filter: filter, DecodeFields: []string{opts.TimeField}})
	if err != nil {
		return 0, err
	}
	defer query.Iter.Close()

	if query.TimeSeries == nil || *query.TimeSeries != *opts {
		return 0, nil
	}

	var ids []int64
	for {
		_, doc, err := query.Iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}
		if err != nil {
			return 0, err
		}

		value, _ := doc.Get(opts.TimeField)
		if date, ok := value.(time.Time); ok && !date.After(cutoff) {
			ids = append(ids, doc.RecordID())
		}
	}
	query.Iter.Close()

	var deleted int32
	for batch := range slices.Chunk(ids, 1000) {
		res, err := coll.DeleteAll(ctx, &backends.DeleteAllParams{RecordIDs: batch})
		if err != nil {
			return deleted, err
		}
		deleted += res.Deleted
	}
	return deleted, nil
}
