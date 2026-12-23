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
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/backends/sqlite/metadata/pool"
	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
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
	if err := common.ValidatePartialFilter(&opts, filter); err != nil {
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
	return common.ValidatePartialFilter(nil, filter)
}

func timeSeriesTTLPredicate(filter []byte) string {
	// Keep the stored filter for listIndexes. Use the same normalized
	// predicate for the physical index and the retention monitor.
	if doc, err := sjson.Unmarshal(filter); err == nil {
		if normalized, changed := normalizeTimeSeriesTTLFilter(doc); changed {
			filter = must.NotFail(sjson.Marshal(normalized))
		}
	}
	return fmt.Sprintf("%s(json(%s), %s) = 1", pool.PartialIndexFilter, DefaultColumn, LabelLiteral(string(filter)))
}

// normalizeTimeSeriesTTLFilter expands $all and converts validated truthy
// $exists arguments to the Boolean required for dotted traversal.
func normalizeTimeSeriesTTLFilter(filter *types.Document) (*types.Document, bool) {
	rest := types.MakeDocument(filter.Len())
	equalities := types.MakeArray(0)
	changed := false
	for _, key := range filter.Keys() {
		value := must.NotFail(filter.Get(key))
		if key == "$and" || key == "$or" {
			clauses := value.(*types.Array)
			normalized := types.MakeArray(clauses.Len())
			for i := range clauses.Len() {
				child, expanded := normalizeTimeSeriesTTLFilter(must.NotFail(clauses.Get(i)).(*types.Document))
				normalized.Append(child)
				changed = changed || expanded
			}
			rest.Set(key, normalized)
			continue
		}
		predicate, ok := value.(*types.Document)
		if ok && predicate.Has("$exists") {
			if arg, _ := predicate.Get("$exists"); arg != true {
				predicate = predicate.DeepCopy()
				predicate.Set("$exists", true)
				value = predicate
				changed = true
			}
		}
		if ok && predicate.Has("$all") {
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
