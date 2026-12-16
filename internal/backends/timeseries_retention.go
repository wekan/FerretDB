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

package backends

import (
	"context"
	"errors"
	"time"
)

// ErrTimeSeriesRequired indicates that the target is an ordinary collection.
var ErrTimeSeriesRequired = errors.New("time-series collection required")

// TimeSeriesRetentionDatabase is implemented by databases that manage time-series retention and bucketing.
type TimeSeriesRetentionDatabase interface {
	SetTimeSeriesRetention(ctx context.Context, name string, seconds int64) error
	SetTimeSeriesBucketing(ctx context.Context, name string, opts TimeSeriesOptions) error
	ExpireTimeSeries(ctx context.Context, name string, now time.Time) (int32, error)
}

func (dbc *databaseContract) SetTimeSeriesRetention(ctx context.Context, name string, seconds int64) error {
	if err := validateCollectionName(name); err != nil {
		return err
	}
	db, ok := dbc.db.(TimeSeriesRetentionDatabase)
	if !ok {
		return ErrTimeSeriesUnsupported
	}
	return db.SetTimeSeriesRetention(ctx, name, seconds)
}

func (dbc *databaseContract) SetTimeSeriesBucketing(ctx context.Context, name string, opts TimeSeriesOptions) error {
	if err := validateCollectionName(name); err != nil {
		return err
	}
	db, ok := dbc.db.(TimeSeriesRetentionDatabase)
	if !ok {
		return ErrTimeSeriesUnsupported
	}
	return db.SetTimeSeriesBucketing(ctx, name, opts)
}

func (dbc *databaseContract) ExpireTimeSeries(ctx context.Context, name string, now time.Time) (int32, error) {
	db, ok := dbc.db.(TimeSeriesRetentionDatabase)
	if !ok {
		return 0, ErrTimeSeriesUnsupported
	}
	return db.ExpireTimeSeries(ctx, name, now)
}
