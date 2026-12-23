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
	"fmt"
	"math"
	"strings"

	"github.com/FerretDB/FerretDB/internal/backends"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
)

// ValidatePartialFilter checks deterministic partial index operators. Time-series
// TTL indexes additionally restrict paths to the configured metadata field.
func ValidatePartialFilter(opts *backends.TimeSeriesOptions, filter *types.Document) error {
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
					if err := ValidatePartialFilter(opts, doc); err != nil {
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
				if opts != nil {
					switch op {
					case "$exists":
						// Time-series predicates are normalized before SQL evaluation.
						if operators.IsTruthy(arg) {
							continue
						}
					case "$type", "$all", "$in":
						if err := validateMatchPredicate(op, arg); err != nil {
							return err
						}
					}
				}
				switch op {
				case "$geoWithin", "$within":
					if err := ValidateGeoWithin(op, arg); err != nil {
						return err
					}
					continue
				case "$geoIntersects":
					if err := ValidateGeoIntersects(arg); err != nil {
						return err
					}
					continue
				case "$all":
					if values, ok := arg.(*types.Array); ok && opts != nil && values.Len() == 0 {
						return handlererrors.NewCommandErrorMsg(5916301,
							"Cannot translate an empty $all predicate to a time-series bucket filter")
					}
				}
				if !validPartialFilterOperator(op, arg) {
					return unsupportedTimeSeriesTTLOperator(op)
				}
			}
		}
	}
	return nil
}

func validPartialFilterOperator(op string, arg any) bool {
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
