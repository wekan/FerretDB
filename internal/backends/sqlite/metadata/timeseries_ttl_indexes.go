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
	"fmt"
	"math"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/handler/sjson"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// prepareTimeSeriesIndex checks key types before any index is persisted.
func prepareTimeSeriesIndex(opts backends.TimeSeriesOptions, index *IndexInfo) error {
	if index.Unique {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions,
			"Unique indexes are not supported on time-series collections")
	}

	for _, key := range index.Key {
		if key.Text {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions,
				"Text indexes are not supported on time-series collections")
		}

		root, _, _ := strings.Cut(key.Field, ".")
		if (key.Hashed || key.Plane2D) && (!opts.HasMetaField || root != opts.MetaField) {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrCannotCreateIndex,
				"Indexes on measurement fields must be ascending, descending or 2dsphere")
		}
	}

	if index.ExpireAfterSeconds != nil {
		return prepareTimeSeriesTTLIndex(opts, index)
	}
	return nil
}

func prepareTimeSeriesTTLIndex(opts backends.TimeSeriesOptions, index *IndexInfo) error {
	if len(index.Key) != 1 || index.Key[0].Field != opts.TimeField {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions,
			"TTL indexes on non-time fields are not supported on time-series collections")
	}

	if index.PartialFilterExpression == nil {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions,
			"TTL indexes on time-series collections require a partialFilterExpression on the metaField")
	}
	filter, err := sjson.Unmarshal(index.PartialFilterExpression)
	if err != nil {
		return err
	}
	if err := validatePartialFilter(&opts, filter); err != nil {
		return err
	}

	key := &index.Key[0]
	if index.Unique || index.Collation != nil || key.Hashed || key.Text || key.Sphere2D || key.Plane2D {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrCannotCreateIndex,
			"time-series TTL indexes require a non-unique ascending or descending time key and simple collation")
	}

	key.DateScalar = true
	index.TimeSeriesTTL = true
	return nil
}

func validatePartialBTree(index IndexInfo) error {
	if len(index.PartialFilterExpression) == 0 {
		return nil
	}
	filter, err := sjson.Unmarshal(index.PartialFilterExpression)
	if err != nil {
		return err
	}
	return validatePartialFilter(nil, filter)
}

// validatePartialFilter checks deterministic partial index operators. Time-series
// TTL indexes additionally restrict paths to the configured metadata field.
func validatePartialFilter(opts *backends.TimeSeriesOptions, filter *types.Document) error {
	for _, key := range filter.Keys() {
		value, _ := filter.Get(key)
		if key == "$and" || key == "$or" {
			if clauses, ok := value.(*types.Array); ok && clauses.Len() > 0 {
				for i := 0; i < clauses.Len(); i++ {
					clause, _ := clauses.Get(i)
					doc, ok := clause.(*types.Document)
					if !ok {
						return unsupportedTimeSeriesTTLOperator(key)
					}
					if err := validatePartialFilter(opts, doc); err != nil {
						return err
					}
				}
				continue
			}
			return unsupportedTimeSeriesTTLOperator(key)
		}
		if strings.HasPrefix(key, "$") {
			return unsupportedTimeSeriesTTLOperator(key)
		}
		path, _, _ := strings.Cut(key, ".")
		if opts != nil && (!opts.HasMetaField || path != opts.MetaField) {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrInvalidOptions,
				"TTL indexes on time-series collections require a partialFilterExpression on the metaField")
		}
		if _, ok := value.(types.Regex); ok {
			return unsupportedTimeSeriesTTLOperator("$regex")
		}
		if predicate, ok := value.(*types.Document); ok {
			for _, op := range predicate.Keys() {
				if !strings.HasPrefix(op, "$") {
					continue
				}
				arg, _ := predicate.Get(op)
				switch op {
				case "$geoWithin", "$within":
					if err := common.ValidateGeoWithin(op, arg); err != nil {
						return err
					}
					continue
				case "$geoIntersects":
					if err := common.ValidateGeoIntersects(arg); err != nil {
						return err
					}
					continue
				case "$all":
					if values, ok := arg.(*types.Array); ok && opts != nil && values.Len() == 0 {
						return handlererrors.NewCommandErrorMsg(5916301,
							"Cannot translate an empty $all predicate to a time-series bucket filter")
					}
				}
				if !validTimeSeriesTTLOperator(op, arg) {
					return unsupportedTimeSeriesTTLOperator(op)
				}
			}
		}
	}
	return nil
}

func validTimeSeriesTTLOperator(op string, arg any) bool {
	switch op {
	case "$eq", "$gt", "$gte", "$lt", "$lte":
		return true
	case "$exists":
		return arg == true
	case "$in", "$all":
		array, ok := arg.(*types.Array)
		if !ok {
			return false
		}
		for i := 0; i < array.Len(); i++ {
			value, _ := array.Get(i)
			switch value := value.(type) {
			case types.Regex:
				return false
			case *types.Document:
				if op == "$all" && value.Has("$elemMatch") {
					return false
				}
			}
		}
		return true
	case "$type":
		if array, ok := arg.(*types.Array); ok {
			for i := 0; i < array.Len(); i++ {
				value, _ := array.Get(i)
				if !validTimeSeriesTTLType(value) {
					return false
				}
			}
			return array.Len() > 0
		}
		return validTimeSeriesTTLType(arg)
	default:
		return false
	}
}

func validTimeSeriesTTLType(value any) bool {
	if alias, ok := value.(string); ok {
		_, err := handlerparams.ParseTypeCode(alias)
		return err == nil
	}
	n, err := handlerparams.GetWholeNumberParam(value)
	if err != nil || n < math.MinInt32 || n > math.MaxInt32 {
		return false
	}
	_, err = handlerparams.NewTypeCode(int32(n))
	return err == nil
}

func unsupportedTimeSeriesTTLOperator(op string) error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrCannotCreateIndex,
		fmt.Sprintf("Expression not supported in partial index: %s", op))
}

func timeSeriesTTLPredicate(filter []byte) string {
	// Keep the stored filter for listIndexes. Only the SQL predicate needs
	// the equality form, which lets dotted paths match different array elements.
	if doc, err := sjson.Unmarshal(filter); err == nil {
		if normalized, changed := normalizeTimeSeriesTTLAll(doc); changed {
			filter = must.NotFail(sjson.Marshal(normalized))
		}
	}
	return fmt.Sprintf("%s(json(%s), %s) = 1", pool.PartialIndexFilter, DefaultColumn, LabelLiteral(string(filter)))
}

// normalizeTimeSeriesTTLAll expands each validated $all into independent
// equality predicates while preserving the original logical grouping.
func normalizeTimeSeriesTTLAll(filter *types.Document) (*types.Document, bool) {
	rest := types.MakeDocument(filter.Len())
	equalities := types.MakeArray(0)
	changed := false
	for _, key := range filter.Keys() {
		value := must.NotFail(filter.Get(key))
		if key == "$and" || key == "$or" {
			clauses := value.(*types.Array)
			normalized := types.MakeArray(clauses.Len())
			for i := range clauses.Len() {
				child, expanded := normalizeTimeSeriesTTLAll(must.NotFail(clauses.Get(i)).(*types.Document))
				normalized.Append(child)
				changed = changed || expanded
			}
			rest.Set(key, normalized)
			continue
		}
		if predicate, ok := value.(*types.Document); ok && predicate.Has("$all") {
			changed = true
			predicate = predicate.DeepCopy()
			values := predicate.Remove("$all").(*types.Array)
			for i := range values.Len() {
				equality := must.NotFail(types.NewDocument("$eq", must.NotFail(values.Get(i))))
				equalities.Append(must.NotFail(types.NewDocument(key, equality)))
			}
			if predicate.Len() == 0 {
				continue
			}
			value = predicate
		}
		rest.Set(key, value)
	}
	if equalities.Len() == 0 {
		return rest, changed
	}
	if rest.Len() != 0 {
		equalities.Append(rest)
	}
	return must.NotFail(types.NewDocument("$and", equalities)), true
}
