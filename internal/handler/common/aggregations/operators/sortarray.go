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

package operators

import (
	"context"
	"errors"

	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/sortutil"
)

// sortArray represents `$sortArray` operator.
type sortArray struct {
	input   any
	pattern any
	sort    arraySortPattern
}

type arraySortPattern struct {
	fields []fieldSort
	order  types.SortType
}

func parseArraySortPattern(value any) (arraySortPattern, error) {
	if fields, ok := value.(*types.Document); ok {
		parsed, err := parseArraySortFields(fields)
		return arraySortPattern{fields: parsed}, err
	}
	order, numeric := arraySortDirection(value)
	if !numeric {
		return arraySortPattern{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrSortArrayPatternType,
			"The $sort is invalid: use 1/-1 to sort the whole element, or {field:1/-1} to sort embedded fields")
	}
	switch order {
	case 1:
		return arraySortPattern{order: types.Ascending}, nil
	case -1:
		return arraySortPattern{order: types.Descending}, nil
	default:
		return arraySortPattern{}, handlererrors.NewCommandErrorMsg(handlererrors.ErrSortArrayDirection,
			"The $sort element value must be either 1 or -1")
	}
}

// newSortArray parses a literal sort pattern and the input expression.
func newSortArray(args ...any) (Operator, error) {
	return parseSortArray(args[0], nil)
}

func parseSortArray(arg any, validateInput func(any) error) (Operator, error) {
	spec, ok := arg.(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSortArraySpecType,
			"$sortArray requires an object as an argument, found: "+handlerparams.AliasFromType(arg))
	}

	o := new(sortArray)
	iter := spec.Iterator()
	defer iter.Close()
	for range spec.Len() {
		name, value, err := iter.Next()
		if err != nil {
			return nil, err
		}
		switch name {
		case "input":
			if validateInput != nil {
				if err := validateInput(value); err != nil {
					return nil, err
				}
			}
			o.input = value
		case "sortBy":
			o.pattern = value
			o.sort, err = parseArraySortPattern(value)
			if err != nil {
				return nil, err
			}
		default:
			return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSortArrayUnknownOption, "$sortArray found an unknown argument: "+name)
		}
	}
	if o.input == nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSortArrayMissingInput, "$sortArray requires 'input' to be specified")
	}
	if o.pattern == nil {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSortArrayMissingSortBy, "$sortArray requires 'sortBy' to be specified")
	}
	return o, nil
}

func sortArrayExpression(input, pattern any) *types.Document {
	spec := must.NotFail(types.NewDocument("input", input, "sortBy", pattern))
	return must.NotFail(types.NewDocument("$sortArray", spec))
}

func arraySortDirection(value any) (float64, bool) {
	switch value := value.(type) {
	case int32:
		return float64(value), true
	case int64:
		return float64(value), true
	case float64:
		return value, true
	case types.Decimal128:
		decimal, err := DecimalOperand(value)
		if err != nil {
			return 0, true
		}
		number, _ := decimal.Float64()
		return number, true
	default:
		return 0, false
	}
}

// Process implements Operator interface.
func (o *sortArray) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *sortArray) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	input, err := EvaluateExpressionContext(ctx, o.input, doc)
	if err != nil {
		return nil, err
	}

	if isNullValue(input) {
		return types.Null, nil
	}

	arr, ok := input.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSortArrayInputType,
			"The input argument to $sortArray must be an array, but was of type: "+handlerparams.AliasFromType(input))
	}
	if arr.Len() < 2 {
		return arr, nil
	}

	elems, err := sortedValues(ctx, arr, o.sort.compare)
	if err != nil {
		return nil, err
	}

	res := types.MakeArray(len(elems))
	res.Append(elems...)

	return res, nil
}

// fieldSort holds a resolved field path and its sort order.
type fieldSort struct {
	key   string
	order types.SortType
}

// parseArraySortFields resolves the field and direction pairs used for array sorting.
func parseArraySortFields(sortBy *types.Document) ([]fieldSort, error) {
	if sortBy.Len() == 0 {
		return nil, arraySortPatternError("The sort pattern is empty when it should be a set of fields.")
	}
	fields := make([]fieldSort, 0, sortBy.Len())

	iter := sortBy.Iterator()
	defer iter.Close()

	for {
		key, value, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}

		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		n, numeric := arraySortDirection(value)
		if !numeric || (n != 1 && n != -1) {
			return nil, arraySortPatternError("The sort element value must be either 1 or -1")
		}

		if _, err := types.NewPathFromString(key); err != nil {
			if key == "" {
				return nil, arraySortPatternError("The sort field cannot be empty")
			}
			return nil, arraySortPatternError("The sort field is a dotted field but has an empty part: " + key)
		}

		order := types.Ascending
		if n == -1 {
			order = types.Descending
		}

		fields = append(fields, fieldSort{key: key, order: order})
	}

	return fields, nil
}

func arraySortPatternError(message string) error {
	return handlererrors.NewCommandErrorMsg(handlererrors.ErrSortArrayInvalidPattern, "BadValue: "+message)
}

func (p arraySortPattern) compare(a, b any) types.CompareResult {
	if p.fields == nil {
		return compareArraySortValues(a, b, p.order)
	}
	for _, field := range p.fields {
		result := compareArraySortValues(arraySortFieldValue(a, field.key), arraySortFieldValue(b, field.key), field.order)
		if result != types.Equal {
			return result
		}
	}
	return types.Equal
}

func compareArraySortValues(first, second any, order types.SortType) types.CompareResult {
	if order == types.Descending {
		first, second = second, first
	}
	return types.CompareForAggregation(first, second)
}

func arraySortFieldValue(element any, path string) any {
	if _, ok := element.(*types.Document); !ok {
		return types.Null
	}
	if value := lookupArraySortPath(element, path); value != nil {
		return value
	}
	return types.Null
}

func lookupArraySortPath(value any, path string) any {
	part, tail, nested := strings.Cut(path, ".")
	switch value := value.(type) {
	case *types.Document:
		// Treat each dotted component as a separate field name, as MongoDB
		// 8.3 does. Iterate to keep the first occurrence of a duplicate key.
		iter := value.Iterator()
		defer iter.Close()
		for range value.Len() {
			key, field, err := iter.Next()
			if err != nil {
				return nil
			}
			if key == part {
				if !nested {
					return field
				}
				return lookupArraySortPath(field, tail)
			}
		}
	case *types.Array:
		// BSON array keys are canonical decimal indexes. A named field does
		// not implicitly project values from array elements.
		index, err := strconv.Atoi(part)
		if err != nil || index < 0 || strconv.Itoa(index) != part {
			return nil
		}
		child, err := value.Get(index)
		if err != nil {
			return nil
		}
		if !nested {
			return child
		}
		return lookupArraySortPath(child, tail)
	}
	return nil
}

// check interfaces
var (
	_ Operator = (*sortArray)(nil)
)

type collationEntry struct{ key, value any }

// sortedCollationEntries keeps the original elements alongside their keys
// so set merges and array sorts can retain the first representation on ties.
func sortedCollationEntries(ctx context.Context, arr *types.Array, collation aggregations.Collation, compare func(any, any) types.CompareResult) ([]collationEntry, error) {
	rows := make([]collationEntry, arr.Len())
	for i := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v := must.NotFail(arr.Get(i))
		rows[i] = collationEntry{collation.Key(v), v}
	}
	return sortutil.StableSortContext(ctx, rows, func(a, b collationEntry) int { return int(compare(a.key, b.key)) })
}

// sortedValues uses a stable merge sort so a canceled operation can stop
// even during the last merge. The source array may be shared or frozen.
func sortedValues(ctx context.Context, arr *types.Array, compare func(any, any) types.CompareResult) ([]any, error) {
	if collation := aggregations.ReadCollation(ctx); collation != nil {
		ordered, err := sortedCollationEntries(ctx, arr, collation, compare)
		if err != nil {
			return nil, err
		}
		values := make([]any, len(ordered))
		for i, row := range ordered {
			values[i] = row.value
		}
		return values, nil
	}
	values := make([]any, arr.Len())
	for i := range values {
		if i%256 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		v, err := arr.Get(i)
		if err != nil {
			return nil, err
		}
		values[i] = v
	}
	return sortutil.StableSortContext(ctx, values, func(a, b any) int { return int(compare(a, b)) })
}
