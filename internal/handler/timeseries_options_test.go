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
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

func TestParseTimeSeriesOptions(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		args []any
		want backends.TimeSeriesOptions
		code handlererrors.ErrorCode
	}{
		{
			name: "Default", args: []any{"timeField", "t"},
			want: backends.TimeSeriesOptions{TimeField: "t", Granularity: "seconds", BucketMaxSpanSeconds: 3600, ExpireAfterSeconds: -1},
		},
		{
			name: "Hours", args: []any{"timeField", "t", "metaField", "sensor", "granularity", "hours"},
			want: backends.TimeSeriesOptions{TimeField: "t", MetaField: "sensor", HasMetaField: true, Granularity: "hours", BucketMaxSpanSeconds: 2592000, ExpireAfterSeconds: -1},
		},
		{
			name: "CustomNumericConversion",
			args: []any{"timeField", "t", "bucketMaxSpanSeconds", float64(1.5), "bucketRoundingSeconds", int64(1)},
			want: backends.TimeSeriesOptions{TimeField: "t", BucketMaxSpanSeconds: 1, BucketRoundingSeconds: 1, ExpireAfterSeconds: -1},
		},
		{
			name: "EmptyTimeField", args: []any{"timeField", ""},
			want: backends.TimeSeriesOptions{Granularity: "seconds", BucketMaxSpanSeconds: 3600, ExpireAfterSeconds: -1},
		},
		{
			name: "EmptyMetadataField", args: []any{"timeField", "t", "metaField", ""},
			want: backends.TimeSeriesOptions{TimeField: "t", HasMetaField: true, Granularity: "seconds", BucketMaxSpanSeconds: 3600, ExpireAfterSeconds: -1},
		},
		{
			name: "GranularityWithDefaultSpan",
			args: []any{"timeField", "t", "granularity", "seconds", "bucketMaxSpanSeconds", int32(3600)},
			want: backends.TimeSeriesOptions{TimeField: "t", Granularity: "seconds", BucketMaxSpanSeconds: 3600, ExpireAfterSeconds: -1},
		},
		{
			name: "GranularityWithRounding",
			args: []any{"timeField", "t", "granularity", "seconds", "bucketRoundingSeconds", int32(60)},
			code: handlererrors.ErrInvalidOptions,
		},
		{name: "Missing", code: handlererrors.ErrMissingField},
		{name: "WrongType", args: []any{"timeField", int32(7)}, code: handlererrors.ErrTypeMismatch},
		{name: "Unknown", args: []any{"timeField", "t", "bad", true}, code: handlererrors.ErrFailedToParseInput},
		{name: "DottedTime", args: []any{"timeField", "a.b"}, code: handlererrors.ErrInvalidOptions},
		{name: "DuplicateFields", args: []any{"timeField", "t", "metaField", "t"}, code: handlererrors.ErrInvalidOptions},
		{name: "IDMetadata", args: []any{"timeField", "t", "metaField", "_id"}, code: handlererrors.ErrInvalidOptions},
		{name: "UnknownGranularity", args: []any{"timeField", "t", "granularity", "days"}, code: handlererrors.ErrBadValue},
		{name: "MissingRounding", args: []any{"timeField", "t", "bucketMaxSpanSeconds", int32(60)}, code: handlererrors.ErrInvalidOptions},
		{
			name: "DifferentBucketSizes",
			args: []any{"timeField", "t", "bucketMaxSpanSeconds", int32(60), "bucketRoundingSeconds", int32(61)},
			code: handlererrors.ErrInvalidOptions,
		},
		{
			name: "ZeroBucketSize",
			args: []any{"timeField", "t", "bucketMaxSpanSeconds", int32(0), "bucketRoundingSeconds", int32(0)},
			code: handlererrors.ErrBadValue,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseTimeSeriesOptions("create", must.NotFail(types.NewDocument(tc.args...)))
			if tc.code == 0 {
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
				return
			}

			var commandErr *handlererrors.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code())
		})
	}
}

func TestParseTimeSeriesExpiration(t *testing.T) {
	t.Parallel()
	now := time.Unix(1000, 0)
	for _, tc := range []struct {
		name  string
		value any
		want  int64
		code  handlererrors.ErrorCode
	}{
		{name: "Omitted", want: -1},
		{name: "Null", value: types.Null, want: -1},
		{name: "Zero", value: int32(0)},
		{name: "Fraction", value: 30.75, want: 30},
		{name: "AtLimit", value: int64(1000), want: 1000},
		{name: "Negative", value: int32(-1), code: handlererrors.ErrInvalidOptions},
		{name: "BeyondLimit", value: int64(1001), code: handlererrors.ErrInvalidOptions},
		{name: "Off", value: "off", code: handlererrors.ErrTypeMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseTimeSeriesExpiration("create", tc.value, now)
			if tc.code == 0 {
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
				return
			}
			var commandErr *handlererrors.CommandError
			require.ErrorAs(t, err, &commandErr)
			require.Equal(t, tc.code, commandErr.Code())
		})
	}
}
