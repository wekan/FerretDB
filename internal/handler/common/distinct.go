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

package common

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/FerretDB/FerretDB/internal/handler/commonpath"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// DistinctParams contains `distinct` command parameters supported by at least one handler.
//
//nolint:vet // for readability
type DistinctParams struct {
	DB         string          `ferretdb:"$db"`
	Collection string          `ferretdb:"distinct,collection"`
	Key        string          `ferretdb:"key"`
	Filter     *types.Document `ferretdb:"-"`
	Comment    string          `ferretdb:"comment,opt"`

	Query any `ferretdb:"query,opt"`

	Collation any `ferretdb:"collation,opt"`

	MaxTimeMS        int64           `ferretdb:"maxTimeMS,opt,wholePositiveNumber"`
	ReadConcern      *types.Document `ferretdb:"readConcern,ignored"`
	LSID             any             `ferretdb:"lsid,ignored"`
	TxnNumber        int64           `ferretdb:"txnNumber,ignored"`
	StartTransaction bool            `ferretdb:"startTransaction,ignored"`
	Autocommit       bool            `ferretdb:"autocommit,ignored"`
	ClusterTime      any             `ferretdb:"$clusterTime,ignored"`
	ReadPreference   *types.Document `ferretdb:"$readPreference,ignored"`

	ApiVersion           string `ferretdb:"apiVersion,ignored"`
	ApiStrict            bool   `ferretdb:"apiStrict,ignored"`
	ApiDeprecationErrors bool   `ferretdb:"apiDeprecationErrors,ignored"`
}

// GetDistinctParams returns `distinct` command parameters.
func GetDistinctParams(document *types.Document, l *slog.Logger) (*DistinctParams, error) {
	var dp DistinctParams

	err := handlerparams.ExtractParams(document, "distinct", &dp, l)
	if err != nil {
		return nil, err
	}

	switch filter := dp.Query.(type) {
	case *types.Document:
		dp.Filter = filter
	case types.NullType, nil:
		dp.Filter = types.MakeDocument(0)
	default:
		return nil, handlererrors.NewCommandErrorMsgWithArgument(
			handlererrors.ErrTypeMismatch,
			fmt.Sprintf(
				"BSON field 'distinct.query' is the wrong type '%s', expected type 'object'",
				handlerparams.AliasFromType(dp.Query),
			),
			"distinct",
		)
	}

	if dp.Key == "" {
		return nil, handlererrors.NewCommandErrorMsg(
			handlererrors.ErrEmptyFieldPath,
			"FieldPath cannot be constructed with empty string",
		)
	}

	if err := ValidateMatchFilter(dp.Filter); err != nil {
		return nil, err
	}

	return &dp, nil
}

// FilterDistinctValues returns distinct values and the number of input documents it consumed.
//
// If the key is not found in the document, the document is ignored.
//
// If the key is found in the document, and the value is an array, each element of the array is added to the result.
// Otherwise, the value itself is added to the result.
func FilterDistinctValues(ctx context.Context, iter types.DocumentsIterator, key string) (*types.Array, int64, error) {
	values := types.MakeArray(0)
	path, err := types.NewPathFromString(key)
	if err != nil {
		return nil, 0, lazyerrors.Error(err)
	}

	defer iter.Close()

	var consumed int64
	for {
		_, doc, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}

		if err != nil {
			return nil, 0, lazyerrors.Error(err)
		}

		consumed++

		// distinct using dot notation returns the value by valid array index
		// or values for the given key in array's document
		vals, err := commonpath.FindValues(doc, path, &commonpath.FindValuesOpts{
			FindArrayIndex:     true,
			FindArrayDocuments: true,
		})
		if err != nil {
			return nil, 0, lazyerrors.Error(err)
		}

		for _, val := range vals {
			switch v := val.(type) {
			case *types.Array:
				for i := 0; i < v.Len(); i++ {
					el, err := v.Get(i)
					if err != nil {
						return nil, 0, lazyerrors.Error(err)
					}

					values.Append(el)
				}

			default:
				values.Append(v)
			}
		}
	}

	if transform, ok := ctx.Value(readCollationKey{}).(func(any) any); ok {
		result, err := collatedDistinctValues(ctx, values, transform)
		return result, consumed, err
	}
	return sortAndDeduplicateDistinctValues(values), consumed, nil
}

// sortAndDeduplicateDistinctValues replaces the former incremental
// Array.Contains pass. That pass compared every new value with all preceding
// values and made a large already-distinct result quadratic. Sorting is already
// required by the command; equal BSON values become adjacent and need one
// comparison each during the compaction pass.
func sortAndDeduplicateDistinctValues(values *types.Array) *types.Array {
	SortArray(values, types.Ascending)
	distinct := types.MakeArray(values.Len())

	var previous any
	for i := 0; i < values.Len(); i++ {
		value := must.NotFail(values.Get(i))
		if i == 0 || types.Compare(previous, value) != types.Equal {
			distinct.Append(value)
			previous = value
		}
	}

	return distinct
}

// Compare complete BSON values, including embedded documents and nested
// arrays. Keep the first original value from each equivalent group.
func collatedDistinctValues(ctx context.Context, values *types.Array, transform func(any) any) (*types.Array, error) {
	type entry struct{ key, value any }
	rows := make([]entry, values.Len())
	for i := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		value := must.NotFail(values.Get(i))
		key := value
		switch v := value.(type) {
		case *types.Document:
			key = v.DeepCopy()
		case *types.Array:
			key = v.DeepCopy()
		}
		rows[i] = entry{transform(key), value}
	}
	slices.SortStableFunc(rows, func(a, b entry) int { return int(types.CompareForAggregation(a.key, b.key)) })
	result := types.MakeArray(len(rows))
	for i, r := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if i == 0 || types.CompareForAggregation(rows[i-1].key, r.key) != types.Equal {
			result.Append(r.value)
		}
	}
	return result, nil
}
