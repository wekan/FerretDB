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
	"fmt"
	"strings"

	"github.com/FerretDB/FerretDB/internal/handler/common"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations"
	"github.com/FerretDB/FerretDB/internal/handler/common/aggregations/operators"
	"github.com/FerretDB/FerretDB/internal/handler/handlererrors"
	"github.com/FerretDB/FerretDB/internal/types"
	"github.com/FerretDB/FerretDB/internal/util/iterator"
)

type fill struct {
	partitionBy any
	sortBy      *types.Document
	methods     []fillOutput
	values      []fillOutput
	linear      bool
}

type fillOutput struct {
	path   types.Path
	method string
	value  any
}

func fillError(message string) error {
	return handlererrors.NewCommandErrorMsgWithArgument(handlererrors.ErrBadValue, message, "$fill (stage)")
}

func newFill(stage *types.Document) (aggregations.Stage, error) {
	spec, err := common.GetRequiredParam[*types.Document](stage, "$fill")
	if err != nil {
		return nil, err
	}
	for _, key := range spec.Keys() {
		switch key {
		case "partitionBy", "partitionByFields", "sortBy", "output":
		default:
			return nil, fillError(fmt.Sprintf("Unknown $fill option %q", key))
		}
	}
	f := new(fill)
	f.partitionBy, _ = spec.Get("partitionBy")
	if spec.Has("partitionByFields") {
		if f.partitionBy != nil {
			return nil, fillError("partitionBy and partitionByFields are mutually exclusive")
		}
		fields, err := common.GetRequiredParam[*types.Array](spec, "partitionByFields")
		if err != nil {
			return nil, err
		}
		key := types.MakeDocument(fields.Len())
		for i := 0; i < fields.Len(); i++ {
			value, _ := fields.Get(i)
			field, ok := value.(string)
			if !ok {
				return nil, fillError("partitionByFields requires field names")
			}
			path, err := fillPath(field)
			if err != nil {
				return nil, err
			}
			setFillPartitionField(key, path.Slice(), "$"+field)
		}
		f.partitionBy = key
	}

	output, err := common.GetRequiredParam[*types.Document](spec, "output")
	if err != nil {
		return nil, err
	}
	if spec.Has("sortBy") {
		sortBy, err := common.GetRequiredParam[*types.Document](spec, "sortBy")
		if err != nil {
			return nil, err
		}
		if fillUsesMethods(output) {
			f.sortBy, err = common.ValidateSortDocument(sortBy)
		} else {
			err = validateUnusedFillSort(sortBy)
		}
		if err != nil {
			return nil, err
		}
	}

	if output.Len() == 0 {
		return nil, fillError("output must contain at least one field")
	}
	// MongoDB applies methods as window outputs, then values as assignments.
	methods := addedFieldValidator{spec: output, leaves: make(map[string]struct{}), descendants: make(map[string]string)}
	values := addedFieldValidator{spec: output, leaves: make(map[string]struct{}), descendants: make(map[string]string)}
	for _, name := range output.Keys() {
		if code, msg := aggregations.FieldPathError(name); msg != "" {
			return nil, handlererrors.NewCommandErrorMsg(code, msg)
		}
		path, err := fillPath(name)
		if err != nil {
			return nil, err
		}
		options, err := common.GetRequiredParam[*types.Document](output, name)
		if err != nil {
			return nil, err
		}
		if options.Len() != 1 {
			return nil, fillError("Each output field requires exactly one value or method")
		}

		out := fillOutput{path: path}
		switch options.Command() {
		case "value":
			if code, msg := values.addLeaf(name); msg != "" {
				return nil, handlererrors.NewCommandErrorMsg(code, msg)
			}
			out.value, _ = options.Get("value")
			f.values = append(f.values, out)
		case "method":
			if _, msg := methods.addLeaf(name); msg != "" {
				return nil, handlererrors.NewCommandErrorMsg(6307900, "$setWindowFields 'output' specification contains two conflicting paths")
			}
			out.method, err = common.GetRequiredParam[string](options, "method")
			if err != nil {
				return nil, err
			}
			if out.method != "linear" && out.method != "locf" {
				return nil, fillError("method must be linear or locf")
			}
			if out.method == "linear" {
				if f.sortBy.Len() != 1 {
					return nil, fillError("linear fill requires exactly one sort field")
				}
				f.linear = true
			}
			f.methods = append(f.methods, out)
		default:
			return nil, fillError("Each output field requires a value or method")
		}
	}
	if len(f.methods) == 0 && spec.Has("partitionBy") {
		switch expr := f.partitionBy.(type) {
		case string:
			if !strings.HasPrefix(expr, "$") {
				return nil, fillError("partitionBy must be a field path or expression object")
			}
		case *types.Document:
		default:
			return nil, fillError("partitionBy must be a field path or expression object")
		}
		if err := validateFillPartitionExpression(f.partitionBy); err != nil {
			return nil, err
		}
	}
	return f, nil
}

// validateUnusedFillSort parses the sort pattern without preparing a sort
// executor. A value-only fill never reads sort keys or metadata.
func validateUnusedFillSort(spec *types.Document) error {
	paths := make(map[string]bool, spec.Len())
	iter := spec.Iterator()
	defer iter.Close()

	for range spec.Len() {
		path, value, err := iter.Next()
		if err != nil {
			return err
		}
		if metadata, ok := value.(*types.Document); ok {
			if err := validateFillSortMetadata(metadata); err != nil {
				return err
			}
			continue
		}
		if !windowStatisticsNumeric(value) {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrSortBadValue,
				fmt.Sprintf("Illegal key in $sort specification: %s: %s", path, types.FormatAnyValue(value)))
		}
		if !validFillSortDirection(value) {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrSortBadOrder,
				"$sort key ordering must be 1 (for ascending) or -1 (for descending)")
		}
		if code, message := aggregations.FieldPathError(path); message != "" {
			return handlererrors.NewCommandErrorMsg(code, message)
		}
		if paths[path] {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrSortDuplicatePath,
				fmt.Sprintf("$sort key must not contain duplicate keys (duplicate: '%s')", path))
		}
		paths[path] = true
	}

	return nil
}

func validFillSortDirection(value any) bool {
	if _, decimal := value.(types.Decimal128); decimal {
		// Decimal128 rounds ties to even, so the half-integer endpoints
		// round away from the only acceptable results, -1 and 1.
		return types.CompareForAggregation(value, 0.5) == types.Greater &&
			types.CompareForAggregation(value, 1.5) == types.Less ||
			types.CompareForAggregation(value, -1.5) == types.Greater &&
				types.CompareForAggregation(value, -0.5) == types.Less
	}
	// BSON doubles truncate toward zero during sort pattern parsing.
	return types.CompareForAggregation(value, int32(1)) != types.Less &&
		types.CompareForAggregation(value, int32(2)) == types.Less ||
		types.CompareForAggregation(value, int32(-1)) != types.Greater &&
			types.CompareForAggregation(value, int32(-2)) == types.Greater
}

func validateFillSortMetadata(spec *types.Document) error {
	if spec.Command() != "$meta" {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrSortUnsupportedExpression, "$meta is the only expression supported by $sort right now")
	}
	if spec.Len() != 1 {
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrFailedToParse, "Cannot have additional keys in a $meta sort specification")
	}
	raw, _ := spec.Get("$meta")
	name, _ := raw.(string)
	switch name {
	case "textScore", "randVal", "geoNearDistance", "searchScore", "vectorSearchScore", "score":
		return nil
	default:
		return handlererrors.NewCommandErrorMsg(handlererrors.ErrSortInvalidMetadata, "Illegal $meta sort: $meta: "+types.FormatAnyValue(raw))
	}
}

func fillUsesMethods(outputs *types.Document) bool {
	for _, name := range outputs.Keys() {
		value, _ := outputs.Get(name)
		if output, ok := value.(*types.Document); ok && output.Has("method") {
			return true
		}
	}
	return false
}

// validateFillPartitionExpression parses an unused partition without executing it.
func validateFillPartitionExpression(expr any) error {
	switch expr := expr.(type) {
	case *types.Document:
		if operators.IsOperator(expr) {
			if _, err := operators.NewOperator(expr); err != nil {
				return processGroupStageError(err)
			}
			if expr.Command() == "$literal" || expr.Command() == "$const" {
				return nil
			}
		}
		for _, name := range expr.Keys() {
			value, _ := expr.Get(name)
			if err := validateFillPartitionExpression(value); err != nil {
				return err
			}
		}
	case *types.Array:
		for i := 0; i < expr.Len(); i++ {
			value, _ := expr.Get(i)
			if err := validateFillPartitionExpression(value); err != nil {
				return err
			}
		}
	case string:
		// The pipeline variable pass handles scoped references.
		if strings.HasPrefix(expr, "$") && !strings.HasPrefix(expr, "$$") {
			if _, err := aggregations.NewExpression(expr, nil); err != nil {
				return processGroupStageError(err)
			}
		}
	}
	return nil
}

func fillPath(field string) (types.Path, error) {
	path, err := types.NewPathFromString(field)
	if err != nil || field == "" || strings.HasPrefix(field, "$") {
		return path, fillError("Invalid $fill field path")
	}
	return path, nil
}

// setFillPartitionField builds the nested key expression for partitionByFields.
func setFillPartitionField(key *types.Document, path []string, expression string) {
	field := path[0]
	if len(path) == 1 {
		key.Set(field, expression)
		return
	}
	value, _ := key.Get(field)
	child, ok := value.(*types.Document)
	if !ok {
		child = types.MakeDocument(1)
		key.Set(field, child)
	}
	setFillPartitionField(child, path[1:], expression)
}

func fillField(doc *types.Document, path types.Path) any {
	value, err := doc.GetByPath(path)
	if err != nil {
		return types.Null
	}
	return value
}

func (f *fill) Process(ctx context.Context, iter types.DocumentsIterator, closer *iterator.MultiCloser) (types.DocumentsIterator, error) {
	var keyFor func(*types.Document) (any, error)
	if len(f.methods) != 0 {
		var err error
		keyFor, err = windowPartitionKey(ctx, f.partitionBy)
		if err != nil {
			return nil, err
		}
	}
	docs, err := iterator.ConsumeValues(iterator.WithContext(ctx, iter))
	if err != nil {
		return nil, err
	}
	results := docs
	if len(f.methods) != 0 {
		partitions, err := partitionWindowRows(ctx, docs, keyFor)
		if err != nil {
			return nil, err
		}
		filled, err := f.applyMethods(ctx, partitions)
		results = filled
		if err != nil {
			return nil, err
		}
	}
	if len(f.values) != 0 {
		for i, doc := range results {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			result := doc.DeepCopy()
			for _, output := range f.values {
				if err := output.applyValue(ctx, doc, result); err != nil {
					return nil, err
				}
			}
			results[i] = result
		}
	}
	result := iterator.Values(iterator.ForSlice(results))
	closer.Add(result)
	return result, nil
}

func (f *fill) applyMethods(ctx context.Context, partitions [][]*types.Document) ([]*types.Document, error) {
	var results []*types.Document
	for _, partition := range partitions {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if f.sortBy.Len() != 0 {
			if err := common.SortDocuments(ctx, partition, f.sortBy); err != nil {
				return nil, err
			}
		}
		var positions []linearFillPosition
		if f.linear {
			var err error
			positions, err = linearFillPositions(ctx, partition, f.sortBy.Command())
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, fillError(err.Error())
			}
		}

		start := len(results)
		for _, doc := range partition {
			results = append(results, doc.DeepCopy())
		}
		for _, output := range f.methods {
			if err := output.apply(ctx, partition, results[start:], positions); err != nil {
				return nil, err
			}
		}
	}
	return results, nil
}

func (o *fillOutput) applyValue(ctx context.Context, doc, result *types.Document) error {
	value, err := operators.EvaluateExpressionContext(ctx, "$"+o.path.String(), doc)
	if err != nil {
		return err
	}
	if value == types.Null {
		value, err = operators.EvaluateExpressionPreservingMissingContext(ctx, o.value, doc)
		if err != nil {
			return err
		}
	}
	common.SetAggregationField(result, o.path.Slice(), value)
	return nil
}

func (o *fillOutput) apply(ctx context.Context, partition, results []*types.Document, positions []linearFillPosition) error {
	values := make([]any, len(partition))
	expr := "$" + o.path.String()
	for i, doc := range partition {
		value, err := operators.EvaluateExpressionContext(ctx, expr, doc)
		if err != nil {
			return err
		}
		if o.method == "linear" && value != types.Null && !windowStatisticsNumeric(value) {
			return handlererrors.NewCommandErrorMsg(handlererrors.ErrTypeMismatch, "Value to be filled must be numeric or nullish")
		}
		values[i] = value
	}
	if o.method == "locf" {
		positions = nil
	}
	if err := fillSeries(ctx, values, positions); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fillError(err.Error())
	}
	for i, doc := range results {
		common.SetAggregationField(doc, o.path.Slice(), values[i])
	}
	return nil
}

var _ aggregations.Stage = (*fill)(nil)
