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
	"container/heap"
	"context"
	"fmt"
	"math"

	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/must"
	"github.com/FerretDB/FerretDB/internal/util/sortutil"
)

// arraySelection implements the expression forms of $firstN, $lastN, $minN and $maxN.
type arraySelection struct {
	name     string
	input, n any
}

func newArraySelection(validate func(any) error, name string) newOperatorFunc {
	return func(args ...any) (Operator, error) {
		input, n, err := parseArraySelection(validate, name, args...)
		if err != nil {
			return nil, err
		}
		return &arraySelection{name: name, input: input, n: n}, nil
	}
}

// ParseArraySelection parses the shared arguments of the N selection operators.
func ParseArraySelection(name string, args ...any) (input, n any, err error) {
	return parseArraySelection(func(v any) error { return validateUnfoldedExpression(context.Background(), v) }, name, args...)
}

func parseArraySelection(validate func(any) error, name string, args ...any) (input, n any, err error) {
	objectCode := handlererrors.ErrorCode(5787900)
	if name == "$firstN" || name == "$lastN" {
		objectCode = 5787801
	}
	if len(args) != 1 {
		return nil, nil, handlererrors.NewCommandErrorMsgWithArgument(objectCode, "specification must be an object", name)
	}
	spec, ok := args[0].(*types.Document)
	if !ok {
		return nil, nil, handlererrors.NewCommandErrorMsgWithArgument(objectCode, "specification must be an object", name)
	}
	iter := spec.Iterator()
	defer iter.Close()
	for range spec.Len() {
		key, arg, err := iter.Next()
		if err != nil {
			return nil, nil, err
		}
		switch key {
		case "input":
			input = arg
		case "n":
			n = arg
		default:
			return nil, nil, handlererrors.NewCommandErrorMsgWithArgument(5787901, "Unknown argument for 'n' operator: "+key, name)
		}
		// Validate every occurrence even when a later operand replaces it.
		if validate != nil {
			if err := validate(arg); err != nil {
				return nil, nil, err
			}
		}
	}
	if n == nil {
		return nil, nil, handlererrors.NewCommandErrorMsgWithArgument(5787906, "Missing value for 'n'", name)
	}
	if input == nil {
		return nil, nil, handlererrors.NewCommandErrorMsgWithArgument(5787907, "Missing value for 'input'", name)
	}
	return input, n, nil
}

// GroupSelectionCount checks Decimal128 group bounds without losing precision
// at the signed int64 limit or rounding away a fractional part.
func GroupSelectionCount(name string, raw any) (int64, error) {
	if d, ok := raw.(types.Decimal128); ok {
		number, err := DecimalOperand(d)
		if err != nil {
			return 0, err
		}
		n, err := number.Int64()
		if err != nil {
			return 0, err
		}
		raw = n
	}
	return ArraySelectionCount(name, raw)
}

// ArraySelectionCount validates the evaluated size without narrowing int64 counts.
func ArraySelectionCount(name string, rawN any) (int64, error) {
	invalid := func(code handlererrors.ErrorCode) error {
		return handlererrors.NewCommandErrorMsgWithArgument(code, "Value for 'n' must be of integral type, but found "+expressionDiagnostic(rawN), name)
	}
	var n int64
	var err error
	switch value := rawN.(type) {
	case int32:
		n = int64(value)
	case int64:
		n = value
	case float64:
		n, err = coerceNumericLong(value)
		if err != nil {
			return 0, err
		}
		if float64(n) != value {
			return 0, invalid(5787903)
		}
	case types.Decimal128:
		number, err := DecimalOperand(value)
		if err != nil {
			return 0, err
		}
		// Decimal128 counts convert directly to long. Checking the double
		// against int64 bounds first would reject MaxInt64, which rounds
		// up to 2^63 as a double.
		asDouble, err := number.Float64()
		if err != nil || math.IsInf(asDouble, 0) || math.IsNaN(asDouble) {
			return 0, invalid(5787903)
		}
		if _, err := decimalContext.RoundToIntegralValue(number, number); err != nil {
			return 0, err
		}
		n, err = number.Int64()
		if err != nil {
			// MongoDB uses the indefinite signed integer on decimal
			// overflow, then compares it to the original as a double.
			n = math.MinInt64
		}
		if float64(n) != asDouble {
			return 0, invalid(5787903)
		}
	default:
		return 0, invalid(5787902)
	}
	if n <= 0 {
		return 0, handlererrors.NewCommandErrorMsgWithArgument(5787908, fmt.Sprintf("'n' must be greater than 0, found %d", n), name)
	}
	return n, nil
}

// BoundedArrayCount limits an evaluated count to the available elements
// before converting to the platform's slice index type.
func BoundedArrayCount(n int64, available int) int {
	if n <= 0 {
		return 0
	}
	if n > math.MaxInt {
		return available
	}
	return min(int(n), available)
}

func (o *arraySelection) Process(doc *types.Document) (any, error) {
	return o.processWithContext(context.Background(), doc)
}

func (o *arraySelection) processWithContext(ctx context.Context, doc *types.Document) (any, error) {
	if doc == nil {
		return types.Null, nil // The group and $expr validators pass no input document.
	}

	rawN, err := EvaluateExpressionPreservingMissingContext(ctx, o.n, doc)
	if err != nil {
		return nil, err
	}
	n, err := ArraySelectionCount(o.name, rawN)
	if err != nil {
		return nil, err
	}

	value, err := EvaluateExpressionContext(ctx, o.input, doc)
	if err != nil {
		return nil, err
	}
	input, ok := value.(*types.Array)
	if !ok {
		return nil, handlererrors.NewCommandErrorMsgWithArgument(5788200, "Input must be an array", o.name)
	}

	count := BoundedArrayCount(n, input.Len())
	switch o.name {
	case "$firstN", "$lastN":
		start := 0
		if o.name == "$lastN" {
			start = input.Len() - count
		}
		res := types.MakeArray(count)
		for i := start; i < start+count; i++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			res.Append(must.NotFail(input.Get(i)))
		}
		return res, nil
	default:
		values := make([]any, 0, input.Len())
		for i := range input.Len() {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			value := must.NotFail(input.Get(i))
			if !isNullValue(value) {
				values = append(values, value)
			}
		}
		return RankArrayValuesContext(ctx, values, n, o.name == "$maxN")
	}
}

// RankArrayValues returns up to n non-null values in BSON order.
func RankArrayValues(values []any, n int64, largest bool) *types.Array {
	return must.NotFail(RankArrayValuesContext(context.Background(), values, n, largest))
}

// RankArrayValuesContext checks cancellation during selection and ordering.
func RankArrayValuesContext(ctx context.Context, values []any, n int64, largest bool) (*types.Array, error) {
	return rankArrayValues(ctx, values, n, largest, false)
}

// SlidingMaxN reads the last n entries from the frame's ordered multiset.
// Equal keys are ordered by insertion, so later entries displace earlier ties.
func SlidingMaxN(ctx context.Context, values []any, n int64) (*types.Array, error) {
	return rankArrayValues(ctx, values, n, true, true)
}

func rankArrayValues(ctx context.Context, values []any, n int64, largest, replaceEqual bool) (*types.Array, error) {
	count := BoundedArrayCount(n, len(values))
	collation := aggregations.ReadCollation(ctx)
	ranked := make(rankedArrayValues, 0, count)
	for index, value := range values {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		candidate := rankedArrayValue{key: collation.Key(value), value: value, index: index, largest: largest}
		if len(ranked) < count {
			heap.Push(&ranked, candidate)
		} else if count > 0 {
			order := types.CompareForAggregation(candidate.key, ranked[0].key)
			if (!largest && order == types.Less) || (largest && order == types.Greater) || (replaceEqual && order == types.Equal) {
				ranked[0] = candidate
				heap.Fix(&ranked, 0)
			}
		}
	}
	ordered, err := sortutil.StableSortContext(ctx, ranked, func(a, b rankedArrayValue) int { return b.compare(a) })
	if err != nil {
		return nil, err
	}
	res := types.MakeArray(count)
	for _, entry := range ordered {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		res.Append(entry.value)
	}
	return res, nil
}

type rankedArrayValue struct {
	key     any
	value   any
	index   int
	largest bool
}

// compare orders the least desirable retained values first. On equal values,
// the ascending multiset removes its last entry for $minN and first for $maxN.
func (a rankedArrayValue) compare(b rankedArrayValue) int {
	order := int(types.CompareForAggregation(a.key, b.key))
	if order == 0 {
		order = a.index - b.index
	}
	if a.largest {
		return order
	}
	return -order
}

type rankedArrayValues []rankedArrayValue

func (v rankedArrayValues) Len() int           { return len(v) }
func (v rankedArrayValues) Less(i, j int) bool { return v[i].compare(v[j]) < 0 }
func (v rankedArrayValues) Swap(i, j int)      { v[i], v[j] = v[j], v[i] }
func (v *rankedArrayValues) Push(value any)    { *v = append(*v, value.(rankedArrayValue)) }
func (v *rankedArrayValues) Pop() any {
	last := len(*v) - 1
	value := (*v)[last]
	(*v)[last] = rankedArrayValue{}
	*v = (*v)[:last]
	return value
}
