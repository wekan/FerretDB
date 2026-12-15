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
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
	"github.com/FerretDB/FerretDB/internal/util/lazyerrors"
	"github.com/FerretDB/FerretDB/internal/util/must"
)

// sortArray represents `$sortArray` operator.
type sortArray struct {
	input   any
	pattern any
	fields  []fieldSort
	order   types.SortType
}

// newSortArray parses a literal sort pattern and the input expression.
func newSortArray(args ...any) (Operator, error) {
	spec, ok := args[0].(*types.Document)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSortArraySpecType,
			"$sortArray requires an object as an argument, found: "+handlerparams.AliasFromType(args[0]))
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
			o.input = value
		case "sortBy":
			o.pattern = value
			if fields, ok := value.(*types.Document); ok {
				o.fields, err = parseArraySortFields("$sortArray", fields)
				if err != nil {
					return nil, err
				}
			} else {
				order, numeric := arraySortDirection(value)
				if !numeric {
					return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSortArrayPatternType,
						"The $sort is invalid: use 1/-1 to sort the whole element, or {field:1/-1} to sort embedded fields")
				}
				if order != -1 && order != 1 {
					return nil, handlererrors.NewCommandErrorMsg(handlererrors.ErrSortArrayDirection, "The $sort element value must be either 1 or -1")
				}
				o.order = types.Ascending
				if order == -1 {
					o.order = types.Descending
				}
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
	input, err := evaluateExpression(o.input, doc)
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

	elems := make([]any, 0, arr.Len())

	iter := arr.Iterator()
	defer iter.Close()

	for {
		_, elem, err := iter.Next()
		if errors.Is(err, iterator.ErrIteratorDone) {
			break
		}

		if err != nil {
			return nil, lazyerrors.Error(err)
		}

		elems = append(elems, elem)
	}

	if o.fields != nil {
		sortByFields(elems, o.fields)
	} else {
		sort.SliceStable(elems, func(i, j int) bool {
			return compareArraySortValues(elems[i], elems[j], o.order) == types.Less
		})
	}

	res := types.MakeArray(len(elems))
	res.Append(elems...)

	return res, nil
}

// fieldSort holds a resolved field path and its sort order.
type fieldSort struct {
	key   string
	path  types.Path
	order types.SortType
}

// parseArraySortFields resolves the field and direction pairs used for array sorting.
func parseArraySortFields(name string, sortBy *types.Document) ([]fieldSort, error) {
	if name == "$sortArray" && sortBy.Len() == 0 {
		return nil, arraySortPatternError(name, "The sort pattern is empty when it should be a set of fields.")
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
		if name != "$sortArray" {
			whole, err := handlerparams.GetWholeNumberParam(value)
			n, numeric = float64(whole), err == nil
		}
		if !numeric || (n != 1 && n != -1) {
			message := "The sort element value must be either 1 or -1"
			if name != "$sortArray" {
				message = "The $sort element value must be either 1 or -1"
			}
			return nil, arraySortPatternError(name, message)
		}

		path, err := types.NewPathFromString(key)
		if err != nil {
			message := fmt.Sprintf("%s sort key is not valid: %s", name, key)
			if name == "$sortArray" {
				message = "The sort field cannot be empty"
				if key != "" {
					message = "The sort field is a dotted field but has an empty part: " + key
				}
			}
			return nil, arraySortPatternError(name, message)
		}

		order := types.Ascending
		if n == -1 {
			order = types.Descending
		}

		fields = append(fields, fieldSort{key: key, path: path, order: order})
	}

	return fields, nil
}

func arraySortPatternError(name, message string) error {
	if name == "$sortArray" {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrSortArrayInvalidPattern, "BadValue: "+message)
	}
	return newOperatorError(ErrArgsInvalidLen, name, message)
}

func sortByFields(elems []any, fields []fieldSort) {
	sort.SliceStable(elems, func(i, j int) bool {
		for _, f := range fields {
			a := arraySortFieldValue(elems[i], f.key)
			b := arraySortFieldValue(elems[j], f.key)

			switch compareArraySortValues(a, b, f.order) {
			case types.Less:
				return true
			case types.Greater:
				return false
			case types.Equal:
				continue
			}
		}

		return false
	})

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
		// Prefer a literal dotted field before interpreting dots as a path.
		// Iteration also keeps the first occurrence of a duplicate BSON key.
		iter := value.Iterator()
		defer iter.Close()
		var child any
		for range value.Len() {
			key, field, err := iter.Next()
			if err != nil {
				return nil
			}
			if key == path {
				return field
			}
			if nested && key == part && child == nil {
				child = field
			}
		}
		if child != nil {
			return lookupArraySortPath(child, tail)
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

// fieldValue resolves the value at path within elem, returning Null when elem is
// not a document or the path is missing.
func fieldValue(elem any, path types.Path) any {
	d, ok := elem.(*types.Document)
	if !ok {
		return types.Null
	}

	v, err := d.GetByPath(path)
	if err != nil {
		return types.Null
	}

	if v == nil {
		return types.Null
	}

	return v
}

// check interfaces
var (
	_ Operator = (*sortArray)(nil)
)
