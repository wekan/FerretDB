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

package stages

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	stdsort "sort"
	"strings"
	"time"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/handler/handlerparams"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

const maxDensifiedDocuments = 500_000

type densify struct {
	field           types.Path
	partitionFields []types.Path
	step            any
	dateStep        int64
	unit            string
	bounds          string
	lower, upper    any
}

func densifyError(message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, message, "$densify (stage)")
}

func newDensify(stage *types.Document) (aggregations.Stage, error) {
	spec, err := common.GetRequiredParam[*types.Document](stage, "$densify")
	if err != nil {
		return nil, err
	}
	for _, key := range spec.Keys() {
		switch key {
		case "field", "partitionByFields", "range":
		default:
			return nil, densifyError(fmt.Sprintf("Unknown $densify option %q", key))
		}
	}
	field, err := common.GetRequiredParam[string](spec, "field")
	if err != nil {
		return nil, err
	}
	d := new(densify)
	d.field, err = densifyPath(field)
	if err != nil {
		return nil, err
	}
	if spec.Has("partitionByFields") {
		fields, err := common.GetRequiredParam[*types.Array](spec, "partitionByFields")
		if err != nil {
			return nil, err
		}
		for i := 0; i < fields.Len(); i++ {
			value, _ := fields.Get(i)
			name, ok := value.(string)
			if !ok {
				return nil, densifyError("partitionByFields requires field names")
			}
			path, err := densifyPath(name)
			if err != nil {
				return nil, err
			}
			if name == field || strings.HasPrefix(name, field+".") || strings.HasPrefix(field, name+".") {
				return nil, densifyError("field and partitionByFields must not share a path prefix")
			}
			d.partitionFields = append(d.partitionFields, path)
		}
	}

	rangeDoc, err := common.GetRequiredParam[*types.Document](spec, "range")
	if err != nil {
		return nil, err
	}
	if err = d.parseRange(rangeDoc); err != nil {
		return nil, err
	}
	return d, nil
}

func densifyPath(name string) (types.Path, error) {
	path, err := types.NewPathFromString(name)
	if err != nil || name == "" || strings.HasPrefix(name, "$") {
		return path, densifyError("Invalid $densify field path")
	}
	return path, nil
}

func (d *densify) parseRange(spec *types.Document) error {
	for _, key := range spec.Keys() {
		switch key {
		case "step", "unit", "bounds":
		default:
			return densifyError(fmt.Sprintf("Unknown $densify range option %q", key))
		}
	}
	d.step, _ = spec.Get("step")
	if !validDensifyNumber(d.step) || types.CompareForAggregation(d.step, int32(0)) != types.Greater {
		return densifyError("range.step must be a positive finite number")
	}
	if spec.Has("unit") {
		var err error
		d.unit, err = common.GetRequiredParam[string](spec, "unit")
		if err != nil {
			return err
		}
		if utcDateUnitMillis[d.unit] == 0 && utcDateUnitMonths[d.unit] == 0 {
			return densifyError("Unknown $densify range.unit")
		}
		if decimal, ok := d.step.(types.Decimal128); ok {
			step, parseErr := operators.DecimalOperand(decimal)
			if parseErr != nil {
				return parseErr
			}
			d.dateStep, err = step.Int64()
		} else {
			d.dateStep, err = handlerparams.GetWholeNumberParam(d.step)
		}
		if err != nil || d.dateStep <= 0 {
			return densifyError("A date range requires a positive integer step")
		}
	}

	value, _ := spec.Get("bounds")
	switch bounds := value.(type) {
	case string:
		if bounds != "full" && bounds != "partition" {
			return densifyError("range.bounds must be full, partition or a pair of bounds")
		}
		if bounds == "partition" && len(d.partitionFields) == 0 {
			return densifyError("partition bounds require partitionByFields")
		}
		d.bounds = bounds
	case *types.Array:
		if bounds.Len() != 2 {
			return densifyError("Explicit bounds require exactly two values")
		}
		d.lower, _ = bounds.Get(0)
		d.upper, _ = bounds.Get(1)
		if !d.validValue(d.lower) || !d.validValue(d.upper) ||
			types.CompareForAggregation(d.lower, d.upper) == types.Greater {
			return densifyError("Explicit bounds must be ascending finite numbers or dates matching range.unit")
		}
		if d.unit == "" && (reflect.TypeOf(d.lower) != reflect.TypeOf(d.step) ||
			reflect.TypeOf(d.upper) != reflect.TypeOf(d.step)) {
			return densifyError("Numeric bounds and step must have the same BSON type")
		}
	default:
		return densifyError("range.bounds must be full, partition or a pair of bounds")
	}
	return nil
}

func validDensifyNumber(value any) bool {
	if decimal, ok := value.(types.Decimal128); ok {
		return !decimal.IsNaN() && decimal.IsInf() == 0
	}
	number, ok := toFloat64(value)
	return ok && !math.IsNaN(number) && !math.IsInf(number, 0)
}

func (d *densify) validValue(value any) bool {
	if d.unit != "" {
		_, ok := value.(time.Time)
		return ok
	}
	return validDensifyNumber(value)
}

func (d *densify) partitionKey(doc *types.Document) (any, error) {
	key := types.MakeDocument(len(d.partitionFields))
	for _, path := range d.partitionFields {
		value, err := doc.GetByPath(path)
		if err == nil {
			if err = key.SetByPath(path, value); err != nil {
				return nil, densifyError(err.Error())
			}
		}
	}
	return key, nil
}

func (d *densify) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	var docs, results []*types.Document
	var globalLower, globalUpper any
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		_, doc, err := iter.Next()
		if err != nil {
			if !errors.Is(err, iterator.ErrIteratorDone) {
				return nil, err
			}
			break
		}
		value, err := doc.GetByPath(d.field)
		if err != nil || value == types.Null {
			results = append(results, doc)
			continue
		}
		if !d.validValue(value) {
			return nil, densifyError("The densified field must contain finite numbers or dates matching range.unit")
		}
		if globalLower == nil || types.CompareForAggregation(value, globalLower) == types.Less {
			globalLower = value
		}
		if globalUpper == nil || types.CompareForAggregation(value, globalUpper) == types.Greater {
			globalUpper = value
		}
		docs = append(docs, doc)
	}

	partitions, err := partitionDocuments(ctx, docs, d.partitionKey)
	if err != nil {
		return nil, err
	}
	if len(partitions) == 0 && d.lower != nil && len(d.partitionFields) == 0 {
		// Explicit bounds provide both ends of the unpartitioned range,
		// even when there are no numeric or date documents.
		partitions = append(partitions, nil)
	}
	generated := 0
	for _, part := range partitions {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		stdsort.SliceStable(part, func(i, j int) bool {
			return types.CompareForAggregation(d.value(part[i]), d.value(part[j])) == types.Less
		})
		lower, upper := d.lower, d.upper
		switch d.bounds {
		case "full":
			lower, upper = globalLower, globalUpper
		case "partition":
			lower, upper = d.value(part[0]), d.value(part[len(part)-1])
		}
		results, err = d.generate(ctx, part, results, lower, upper, &generated)
		if err != nil {
			return nil, err
		}
	}
	result := iterator.Values(iterator.ForSlice(results))
	closer.Add(result)
	return result, nil
}

func (d *densify) value(doc *types.Document) any {
	value, _ := doc.GetByPath(d.field)
	return value
}

func (d *densify) generate(ctx context.Context, part, results []*types.Document, lower, upper any, generated *int) ([]*types.Document, error) {
	template := types.MakeDocument(0)
	if len(d.partitionFields) != 0 {
		key, err := d.partitionKey(part[0])
		if err != nil {
			return nil, err
		}
		template = key.(*types.Document)
	}
	index := 0
	for current := lower; current != nil; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cmp := types.CompareForAggregation(current, upper)
		if cmp == types.Greater || (cmp == types.Equal && d.bounds != "full") {
			break
		}
		for index < len(part) && types.CompareForAggregation(d.value(part[index]), current) == types.Less {
			results = append(results, part[index])
			index++
		}
		if index < len(part) && types.CompareForAggregation(d.value(part[index]), current) == types.Equal {
			results = append(results, part[index])
			current = d.value(part[index])
			index++
		} else {
			if *generated >= maxDensifiedDocuments {
				return nil, densifyError("$densify generated more than 500000 documents")
			}
			doc := template.DeepCopy()
			if err := doc.SetByPath(d.field, current); err != nil {
				return nil, densifyError(err.Error())
			}
			results = append(results, doc)
			*generated++
		}
		if cmp == types.Equal {
			break
		}
		next, err := d.increment(current)
		if err != nil {
			return nil, err
		}
		if next != nil && types.CompareForAggregation(next, current) != types.Greater {
			return nil, densifyError("range.step is too small to advance the current value")
		}
		current = next
	}
	return append(results, part[index:]...), nil
}

func (d *densify) increment(value any) (any, error) {
	if date, ok := value.(time.Time); ok {
		return d.incrementDate(date), nil
	}
	_, decimalValue := value.(types.Decimal128)
	_, decimalStep := d.step.(types.Decimal128)
	if decimalValue || decimalStep {
		next, err := windowArithmetic("$add", value, d.step)
		if err != nil {
			return nil, err
		}
		if decimal := next.(types.Decimal128); decimal.IsInf() > 0 {
			return nil, nil
		}
		return next, nil
	}
	switch step := d.step.(type) {
	case int32:
		if n, ok := value.(int32); ok {
			sum := int64(n) + int64(step)
			if sum <= math.MaxInt32 {
				return int32(sum), nil
			}
			return sum, nil
		}
		return incrementDensifyInteger(value, int64(step)), nil
	case int64:
		return incrementDensifyInteger(value, step), nil
	default:
		return incrementDensifyFloat(value, step.(float64)), nil
	}
}

func incrementDensifyInteger(value any, step int64) any {
	switch value := value.(type) {
	case int32:
		return incrementDensifyInteger(int64(value), step)
	case int64:
		if value <= math.MaxInt64-step {
			return value + step
		}
	}
	return incrementDensifyFloat(value, float64(step))
}

func incrementDensifyFloat(value any, step float64) any {
	number, _ := toFloat64(value)
	sum := number + step
	if math.IsInf(sum, 1) {
		return nil
	}
	return sum
}

func (d *densify) incrementDate(date time.Time) any {
	return addUTCDateUnits(date, d.dateStep, d.unit)
}

var _ aggregations.Stage = (*densify)(nil)
